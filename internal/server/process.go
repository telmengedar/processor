package server

import (
	"net/http"
	"time"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/runhttp"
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
		response := runhttp.Run(r.Context(), engine, request)
		elapsed := time.Since(started)
		writeProcessResponse(w, runhttp.Status(response), response)
		runs.Record(workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaProcessRuns, Started: started, Elapsed: elapsed, Request: request, Response: response})
	}
}

func writeProcessUnavailable(w http.ResponseWriter) {
	writeProcessResponse(w, http.StatusServiceUnavailable, process.Response{Status: "failed", Trace: []process.Trace{}, Error: &process.Error{Code: "process_unavailable", Message: "process engine is not configured"}})
}

func writeProcessResponse(w http.ResponseWriter, status int, response process.Response) {
	writeBody(w, status, response)
}

func decodeProcessRequest(w http.ResponseWriter, r *http.Request) (process.Request, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	request, ok := runhttp.ParseRequest(r.Body)
	if !ok {
		writeError(w, http.StatusBadRequest, codeInvalidRequest, runhttp.RequestMessage)
	}
	return request, ok
}
