package server

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

const (
	defaultRunPage = 20
	maxRunPage     = 100
)

type runStarted struct {
	RunID    string           `json:"runId"`
	Response process.Response `json:"response"`
}

func (wf *Workflow) handleRunStart(engine *process.Engine) workflowAction {
	return func(r *http.Request) workflowReply {
		if engine == nil {
			return replyWith(http.StatusServiceUnavailable, runStarted{Response: process.Response{Status: "failed", Trace: []process.Trace{}, Error: &process.Error{Code: "process_unavailable", Message: "process engine is not configured"}}})
		}
		if wf.recorder() == nil {
			return runsUnavailable()
		}
		request, ok := parseProcessRequest(r.Body)
		if !ok {
			return failWith(http.StatusBadRequest, codeInvalidRequest, messageProcessRequest)
		}
		id := workflow.NewRunID()
		started := time.Now()
		response := runProcess(r.Context(), engine, request)
		elapsed := time.Since(started)
		wf.runs.Record(workflow.Finished{RunID: id, Via: workflow.ViaWorkflow, Started: started, Elapsed: elapsed, Request: request, Response: response})
		return replyWith(processStatus(response), runStarted{RunID: id, Response: response})
	}
}

func runsUnavailable() workflowReply {
	return failWith(http.StatusServiceUnavailable, "runs_unavailable", "run recording is not configured")
}

func runFailure(err error) workflowReply {
	if errors.Is(err, workflow.ErrRunNotFound) {
		return failWith(http.StatusNotFound, "not_found", "the run was not found")
	}
	return failWith(http.StatusBadGateway, codeGraphUnavailable, err.Error())
}

func (wf *Workflow) handleRunList(r *http.Request) workflowReply {
	if wf.recorder() == nil {
		return runsUnavailable()
	}
	filter, ok := runFilter(r.URL.Query())
	if !ok {
		return failWith(http.StatusBadRequest, codeInvalidRequest, "count must be 1 to 100, continue a non-negative cursor, process a positive id, status completed, failed or unknown, and from and to RFC 3339 times")
	}
	list, err := wf.runs.List(r.Context(), filter)
	if err != nil {
		return runFailure(err)
	}
	return replyWith(http.StatusOK, list)
}
func runFilter(values url.Values) (workflow.RunFilter, bool) {
	filter := workflow.RunFilter{Status: values.Get("status"), From: values.Get("from"), To: values.Get("to")}
	var countOK, cursorOK, processOK bool
	var processID int
	filter.Count, countOK = intParam(values, "count", defaultRunPage)
	filter.Continue, cursorOK = intParam(values, "continue", 0)
	processID, processOK = intParam(values, "process", 0)
	filter.Process = int64(processID)
	ok := countOK && cursorOK && processOK && filter.Count >= 1 && filter.Count <= maxRunPage && filter.Continue >= 0 && filter.Process >= 0
	ok = ok && (!values.Has("process") || filter.Process > 0)
	ok = ok && (filter.Status == "" || filter.Status == "completed" || filter.Status == "failed" || filter.Status == workflow.StatusUnknown)
	return filter, ok && validTime(filter.From) && validTime(filter.To)
}

func validTime(value string) bool {
	if value == "" {
		return true
	}
	_, err := time.Parse(time.RFC3339, value)
	return err == nil
}

func (wf *Workflow) handleRun(r *http.Request) workflowReply {
	if wf.recorder() == nil {
		return runsUnavailable()
	}
	record, err := wf.runs.Get(r.Context(), r.PathValue("runId"))
	if err != nil {
		return runFailure(err)
	}
	return replyWith(http.StatusOK, record)
}
