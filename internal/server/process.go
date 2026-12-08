package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func handleProcessRuns(engine *process.Engine, runs *workflow.Runs) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if engine == nil {
			writeProcessUnavailable(w)
			return
		}
		request, ok := decodeProcessRequest(w, r)
		if !ok {
			return
		}
		started := time.Now()
		response := runProcess(r.Context(), engine, request)
		elapsed := time.Since(started)
		writeProcessResponse(w, processStatus(response), response)
		runs.Record(workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaProcessRuns, Started: started, Elapsed: elapsed, Request: request, Response: response})
	}
}

func writeProcessUnavailable(w http.ResponseWriter) {
	writeProcessResponse(w, http.StatusServiceUnavailable, process.Response{Status: "failed", Trace: []process.Trace{}, Error: &process.Error{Code: "process_unavailable", Message: "process engine is not configured"}})
}

func writeProcessResponse(w http.ResponseWriter, status int, response process.Response) {
	writeBody(w, status, response)
}

const messageProcessRequest = "expected process selector and arguments object"

func decodeProcessRequest(w http.ResponseWriter, r *http.Request) (process.Request, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	request, ok := parseProcessRequest(r.Body)
	if !ok {
		writeError(w, http.StatusBadRequest, codeInvalidRequest, messageProcessRequest)
	}
	return request, ok
}

func parseProcessRequest(body io.Reader) (process.Request, bool) {
	d := json.NewDecoder(body)
	d.DisallowUnknownFields()
	d.UseNumber()
	var request process.Request
	if d.Decode(&request) != nil || d.Decode(new(any)) != io.EOF || request.Arguments == nil {
		return process.Request{}, false
	}
	return request, true
}

func runProcess(parent context.Context, engine *process.Engine, request process.Request) process.Response {
	ctx, cancel := context.WithTimeout(parent, RunBound)
	defer cancel()
	return engine.Run(ctx, request)
}

func processStatus(response process.Response) int {
	if response.Error == nil {
		return http.StatusOK
	}
	switch response.Error.Code {
	case "invalid_model", "invalid_request", "invalid_arguments", "invalid_definition", "definition_changed", "process_not_unique":
		return http.StatusBadRequest
	case "graph_unavailable", "model_unavailable":
		return http.StatusBadGateway
	case "process_cancelled":
		return http.StatusGatewayTimeout
	}
	return http.StatusUnprocessableEntity
}
