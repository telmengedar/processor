// Package runhttp holds what the process-run route and the workflow run route share.
package runhttp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/telmengedar/processor/internal/process"
)

const (
	// Bound is the deadline one run is given unless its engine carries another.
	Bound = 10 * time.Minute
	// MaxBodyBytes is the largest request body the server reads.
	MaxBodyBytes = 1 << 20
	// ContentType is the content type of every JSON response.
	ContentType = "application/json; charset=utf-8"
	// RequestMessage is the message of a run request that cannot be read.
	RequestMessage = "expected process selector and arguments object"
)

// ParseRequest reads one strict process request from body.
func ParseRequest(body io.Reader) (process.Request, bool) {
	d := json.NewDecoder(body)
	d.DisallowUnknownFields()
	d.UseNumber()
	var request process.Request
	if d.Decode(&request) != nil || d.Decode(new(any)) != io.EOF || request.Arguments == nil {
		return process.Request{}, false
	}
	return request, true
}

// Run runs request on engine within the engine's run bound, or Bound where it carries none.
func Run(parent context.Context, engine *process.Engine, request process.Request) process.Response {
	ctx, cancel := context.WithTimeout(parent, boundOf(engine))
	defer cancel()
	return engine.Run(ctx, request)
}

func boundOf(engine *process.Engine) time.Duration {
	if engine.RunBound > 0 {
		return engine.RunBound
	}
	return Bound
}

// Status is the HTTP status that answers response.
func Status(response process.Response) int {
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
