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

func (wf *Workflow) handleRunStart(engine *process.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if engine == nil {
			writeJSON(w, http.StatusServiceUnavailable, runStarted{Response: process.Response{Status: "failed", Trace: []process.Trace{}, Error: &process.Error{Code: "process_unavailable", Message: "process engine is not configured"}}})
			return
		}
		if wf.recorder() == nil {
			writeRunsUnavailable(w)
			return
		}
		request, ok := decodeProcessRequest(w, r)
		if !ok {
			return
		}
		id := workflow.NewRunID()
		started := time.Now()
		response := runProcess(r.Context(), engine, request)
		elapsed := time.Since(started)
		writeJSON(w, processStatus(response), runStarted{RunID: id, Response: response})
		wf.runs.Record(workflow.Finished{RunID: id, Via: workflow.ViaWorkflow, Started: started, Elapsed: elapsed, Request: request, Response: response})
	}
}

func writeRunsUnavailable(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "runs_unavailable", "run recording is not configured")
}

func writeRunFailure(w http.ResponseWriter, err error) {
	if errors.Is(err, workflow.ErrRunNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "the run was not found")
		return
	}
	writeError(w, http.StatusBadGateway, codeGraphUnavailable, err.Error())
}

func (wf *Workflow) handleRunList(w http.ResponseWriter, r *http.Request) {
	if wf.recorder() == nil {
		writeRunsUnavailable(w)
		return
	}
	filter, ok := runFilter(r.URL.Query())
	if !ok {
		writeError(w, http.StatusBadRequest, codeInvalidRequest, "count must be 1 to 100, continue a non-negative cursor, process a positive id, status completed or failed, and from and to RFC 3339 times")
		return
	}
	list, err := wf.runs.List(r.Context(), filter)
	if err != nil {
		writeRunFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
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
	ok = ok && (filter.Status == "" || filter.Status == "completed" || filter.Status == "failed")
	return filter, ok && validTime(filter.From) && validTime(filter.To)
}

func validTime(value string) bool {
	if value == "" {
		return true
	}
	_, err := time.Parse(time.RFC3339, value)
	return err == nil
}

func (wf *Workflow) handleRun(w http.ResponseWriter, r *http.Request) {
	if wf.recorder() == nil {
		writeRunsUnavailable(w)
		return
	}
	record, err := wf.runs.Get(r.Context(), r.PathValue("runId"))
	if err != nil {
		writeRunFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, record)
}
