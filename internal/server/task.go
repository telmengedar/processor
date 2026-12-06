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
func handleTaskRuns(operator *process.Operator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !taskAuth(w, r, operator) {
			return
		}
		var request process.TaskRequest
		if !taskDecode(w, r, &request, 8192) {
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
