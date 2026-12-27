package workflowapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/workflowapi/wire"
	"github.com/telmengedar/processor/internal/workflow"
)

const (
	defaultProcessPage = 50
	maxProcessPage     = 200
)

func failure(err error) wire.Reply {
	switch {
	case errors.Is(err, workflow.ErrLoopNotFound):
		return wire.Fail(http.StatusNotFound, wire.NotFound, "the loop was not found")
	case errors.Is(err, workflow.ErrNotFound):
		return wire.Fail(http.StatusNotFound, wire.NotFound, "the process was not found")
	case errors.Is(err, workflow.ErrGraphUnavailable):
		return wire.Fail(http.StatusBadGateway, wire.GraphUnavailable, err.Error())
	default:
		return wire.Fail(http.StatusInternalServerError, wire.ExportFailed, "the revision could not be exported")
	}
}

func unknownRoute(*http.Request) wire.Reply {
	return wire.Fail(http.StatusNotFound, wire.NotFound, "no such workflow route")
}

func (a *api) catalogue(*http.Request) wire.Reply {
	served := workflow.NewCatalogue()
	if a.engine.ContextBytes > 0 {
		served.Limits.ContextBytes = a.engine.ContextBytes
	}
	return wire.OK(http.StatusOK, served)
}

func (a *api) processes(r *http.Request) wire.Reply {
	values := r.URL.Query()
	query := workflow.ProcessQuery{Name: values.Get("name"), Prefix: values.Get("prefix")}
	var countOK, cursorOK bool
	query.Count, countOK = intParam(values, "count", defaultProcessPage)
	query.Continue, cursorOK = intParam(values, "continue", 0)
	loopID, loopOK := intParam(values, "loop", 0)
	query.Loop = int64(loopID)
	if !countOK || !cursorOK || query.Count < 1 || query.Count > maxProcessPage || query.Continue < 0 || query.Name != "" && query.Prefix != "" {
		return wire.Fail(http.StatusBadRequest, wire.InvalidRequest, "count must be 1 to 200, continue a non-negative cursor, and name and prefix exclusive")
	}
	if !loopOK || values.Has("loop") && query.Loop < 1 {
		return wire.Fail(http.StatusBadRequest, wire.InvalidRequest, "loop must be a positive loop id")
	}
	list, err := a.reader.List(r.Context(), query)
	if err != nil {
		return failure(err)
	}
	return wire.OK(http.StatusOK, list)
}

func intParam(values url.Values, key string, fallback int) (int, bool) {
	if !values.Has(key) {
		return fallback, true
	}
	n, err := strconv.Atoi(values.Get(key))
	return n, err == nil
}

func processID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func (a *api) process(r *http.Request) wire.Reply {
	id, ok := processID(r)
	if !ok {
		return wire.Fail(http.StatusBadRequest, wire.InvalidRequest, "process id must be a positive integer")
	}
	revision, err := a.reader.Revision(r.Context(), id)
	if err != nil {
		return failure(err)
	}
	return wire.OK(http.StatusOK, revision)
}

func decodeBody(r *http.Request, into any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	d.UseNumber()
	return d.Decode(into) == nil && d.Decode(new(any)) == io.EOF
}

func validate(r *http.Request) wire.Reply {
	var blueprint process.Blueprint
	if !decodeBody(r, &blueprint) {
		return wire.Fail(http.StatusBadRequest, wire.InvalidRequest, "expected a blueprint")
	}
	return wire.OK(http.StatusOK, workflow.Validate(r.Context(), blueprint))
}
