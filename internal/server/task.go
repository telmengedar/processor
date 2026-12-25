package server

import (
	"context"
	"encoding/json"
	"github.com/telmengedar/processor/internal/process"
	"io"
	"net/http"
)

func writeTaskError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", jsonContentType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(process.TaskResponse{Outcome: "failed", Error: &process.Error{Code: code, Message: message}})
}

func taskAuth(w http.ResponseWriter, r *http.Request, operator *process.Operator) bool {
	if operator == nil {
		writeTaskError(w, http.StatusServiceUnavailable, "operator_unavailable", "task operator is not configured")
		return false
	}
	if !operator.Authorized(r.Header.Get("Authorization")) {
		writeTaskError(w, http.StatusUnauthorized, "unauthorized", "operator credential required")
		return false
	}
	return true
}
func taskDecode(w http.ResponseWriter, r *http.Request, target any, max int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, max)
	body, err := io.ReadAll(r.Body)
	if err != nil || process.DecodeOperatorJSON(body, target) != nil {
		writeTaskError(w, http.StatusBadRequest, "invalid_request", "expected closed task request")
		return false
	}
	return true
}

type taskContinuations interface {
	Start(context.Context, process.TaskRequest) (process.TaskEvent, error)
	StartDetached(process.TaskRequest) (process.TaskEvent, error)
	Get(string) (process.TaskEvent, error)
	Input(context.Context, string, process.CallerAnswer) (process.TaskEvent, error)
	Cancel(string) (process.TaskEvent, error)
	Approval(string) (process.ApprovalRequest, error)
	Decide(string, process.ApprovalDecision) error
}

func handleTaskRunsWithController(operator *process.Operator, controller taskContinuations) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !taskAuth(w, r, operator) {
			return
		}
		wait, err := queryFlag(r, "wait", true)
		if err != nil {
			writeTaskError(w, http.StatusBadRequest, "invalid_request", "wait must be a boolean")
			return
		}
		var request process.TaskRequest
		if !taskDecode(w, r, &request, 8192) {
			return
		}
		if operator.CallerEnabled() {
			if controller == nil {
				writeTaskError(w, 503, "caller_unavailable", "task continuation unavailable")
				return
			}
			var event process.TaskEvent
			if wait {
				event, err = controller.Start(r.Context(), request)
			} else {
				event, err = controller.StartDetached(request)
			}
			writeTaskEvent(w, r, event, err)
			return
		}
		if !wait {
			writeTaskError(w, http.StatusServiceUnavailable, "caller_unavailable", "task continuation unavailable")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), RunBound)
		defer cancel()
		response := operator.Run(ctx, request)
		status := http.StatusOK
		if response.Error != nil {
			status = http.StatusUnprocessableEntity
			if response.Error.Code == "invalid_request" {
				status = http.StatusBadRequest
			}
		}
		w.Header().Set("Content-Type", jsonContentType)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(response)
	}
}

func writeContinuationError(w http.ResponseWriter, err error) {
	code := "process_cancelled"
	if typed, ok := err.(*process.Error); ok {
		code = typed.Code
	}
	status := 422
	switch code {
	case "invalid_request":
		status = 400
	case "task_busy", "input_consumed", "approval_unavailable":
		status = 409
	case "continuation_unavailable":
		status = 404
	case "task_expired", "approval_expired":
		status = 410
	}
	writeTaskError(w, status, code, "task operation could not complete")
}

func writeTaskEvent(w http.ResponseWriter, r *http.Request, event process.TaskEvent, err error) {
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		writeContinuationError(w, err)
		return
	}
	status := 200
	if event.Outcome == "running" || event.Outcome == "awaiting_input" || event.Outcome == "awaiting_approval" {
		status = 202
	} else if event.Error != nil {
		status = 422
		if event.Error.Code == "task_expired" {
			status = 410
		} else if event.Error.Code == "invalid_request" {
			status = 400
		}
	}
	w.Header().Set("Content-Type", jsonContentType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(event)
}

func taskController(w http.ResponseWriter, r *http.Request, o *process.Operator, c taskContinuations) bool {
	if !taskAuth(w, r, o) {
		return false
	}
	if c == nil {
		writeTaskError(w, 404, "continuation_unavailable", "logical task unavailable")
		return false
	}
	return true
}
func handleTaskState(o *process.Operator, c taskContinuations) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !taskController(w, r, o, c) {
			return
		}
		event, err := c.Get(r.PathValue("taskId"))
		writeTaskEvent(w, r, event, err)
	}
}
func handleTaskInput(o *process.Operator, c taskContinuations) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !taskController(w, r, o, c) {
			return
		}
		var input process.CallerAnswer
		if !taskDecode(w, r, &input, 8192) {
			return
		}
		event, err := c.Input(r.Context(), r.PathValue("taskId"), input)
		writeTaskEvent(w, r, event, err)
	}
}
func handleTaskCancel(o *process.Operator, c taskContinuations) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !taskController(w, r, o, c) {
			return
		}
		event, err := c.Cancel(r.PathValue("taskId"))
		writeTaskEvent(w, r, event, err)
	}
}
func approvalController(w http.ResponseWriter, r *http.Request, o *process.Operator, c taskContinuations) bool {
	if o == nil {
		writeTaskError(w, http.StatusServiceUnavailable, "operator_unavailable", "task operator is not configured")
		return false
	}
	if !o.ApproverAuthorized(r.Header.Get("Authorization")) {
		writeTaskError(w, http.StatusUnauthorized, "unauthorized", "approver credential required")
		return false
	}
	if c == nil {
		writeTaskError(w, 404, "continuation_unavailable", "logical task unavailable")
		return false
	}
	return true
}
func handleTaskApproval(o *process.Operator, c taskContinuations) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !approvalController(w, r, o, c) {
			return
		}
		request, err := c.Approval(r.PathValue("taskId"))
		if err != nil {
			writeContinuationError(w, err)
			return
		}
		w.Header().Set("Content-Type", jsonContentType)
		_ = json.NewEncoder(w).Encode(request)
	}
}
func handleTaskDecision(o *process.Operator, c taskContinuations) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !approvalController(w, r, o, c) {
			return
		}
		var decision process.ApprovalDecision
		if !taskDecode(w, r, &decision, 2048) {
			return
		}
		if err := c.Decide(r.PathValue("taskId"), decision); err != nil {
			writeContinuationError(w, err)
			return
		}
		w.Header().Set("Content-Type", jsonContentType)
		_ = json.NewEncoder(w).Encode(decision)
	}
}
func handleTaskFeedback(operator *process.Operator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !taskAuth(w, r, operator) {
			return
		}
		var request process.FeedbackRequest
		if !taskDecode(w, r, &request, 2048) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), RunBound)
		defer cancel()
		if err := operator.Feedback(ctx, request); err != nil {
			writeTaskError(w, http.StatusUnprocessableEntity, "feedback_failed", "feedback could not be confirmed")
			return
		}
		w.Header().Set("Content-Type", jsonContentType)
		_ = json.NewEncoder(w).Encode(map[string]bool{"recorded": true})
	}
}
