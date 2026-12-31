package workflowapi

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/runhttp"
	"github.com/telmengedar/processor/internal/server/workflowapi/wire"
	"github.com/telmengedar/processor/internal/workflow"
)

const (
	defaultRunPage = 20
	maxRunPage     = 100
)

func (a *api) startRun(r *http.Request) wire.Reply {
	if a.engine == nil {
		return wire.OK(http.StatusServiceUnavailable, wire.RunStarted{Response: process.Response{Status: "failed", Trace: []process.Trace{}, Error: &process.Error{Code: "process_unavailable", Message: "process engine is not configured"}}})
	}
	if a.runs == nil {
		return runsUnavailable()
	}
	request, ok := runhttp.ParseRequest(r.Body)
	if !ok {
		return wire.Fail(http.StatusBadRequest, wire.InvalidRequest, runhttp.RequestMessage)
	}
	id := workflow.NewRunID()
	ctx, done := runhttp.Supervise(r.Context(), a.runs, id)
	defer done()
	run, err := a.runs.Start(runhttp.Lifetime(r.Context()), workflow.Finished{RunID: id, Via: workflow.ViaWorkflow, Started: time.Now(), Request: request})
	if err != nil {
		return wire.Fail(http.StatusBadGateway, wire.GraphUnavailable, "the run was not started because its record could not be written")
	}
	defer a.runs.Release(run)
	begun := time.Now()
	run.Response = runhttp.Run(completion.WithCorrelation(ctx, run.RunID), a.engine, request)
	run.Elapsed = time.Since(begun)
	done()
	a.runs.Record(run)
	return wire.OK(runhttp.Status(run.Response), wire.RunStarted{RunID: run.RunID, Response: run.Response})
}

func (a *api) cancelRun(r *http.Request) wire.Reply {
	if a.runs == nil {
		return runsUnavailable()
	}
	id := r.PathValue("runId")
	if a.runs.Stop(id, runhttp.ErrCancelled) {
		return wire.OK(http.StatusAccepted, wire.RunStopping{RunID: id, Status: workflow.StatusRunning})
	}
	return a.run(r)
}

func runsUnavailable() wire.Reply {
	return wire.Fail(http.StatusServiceUnavailable, wire.RunsUnavailable, "run recording is not configured")
}

func runFailure(err error) wire.Reply {
	if errors.Is(err, workflow.ErrRunNotFound) {
		return wire.Fail(http.StatusNotFound, wire.NotFound, "the run was not found")
	}
	return wire.Fail(http.StatusBadGateway, wire.GraphUnavailable, err.Error())
}

func (a *api) listRuns(r *http.Request) wire.Reply {
	if a.runs == nil {
		return runsUnavailable()
	}
	filter, ok := runFilter(r.URL.Query())
	if !ok {
		return wire.Fail(http.StatusBadRequest, wire.InvalidRequest, "count must be 1 to 100, continue a non-negative cursor, process a positive id, status completed, failed, running, interrupted or unknown, and from and to RFC 3339 times")
	}
	list, err := a.runs.List(r.Context(), filter)
	if err != nil {
		return runFailure(err)
	}
	return wire.OK(http.StatusOK, list)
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
	ok = ok && slices.Contains([]string{"", "completed", "failed", workflow.StatusRunning, workflow.StatusInterrupted, workflow.StatusUnknown}, filter.Status)
	return filter, ok && validTime(filter.From) && validTime(filter.To)
}

func validTime(value string) bool {
	if value == "" {
		return true
	}
	_, err := time.Parse(time.RFC3339, value)
	return err == nil
}

func (a *api) run(r *http.Request) wire.Reply {
	if a.runs == nil {
		return runsUnavailable()
	}
	record, err := a.runs.Get(r.Context(), r.PathValue("runId"))
	if err != nil {
		return runFailure(err)
	}
	return wire.OK(http.StatusOK, record)
}
