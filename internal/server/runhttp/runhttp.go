// Package runhttp holds the HTTP handling of runs: what the run routes share and the gate of the run entry.
package runhttp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/telmengedar/processor/internal/process"
)

const (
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

// ErrShutdown is the cause a run's context carries when the server's drain grace expired with the run still in flight.
var ErrShutdown = errors.New("service shutting down")

// Run runs request on engine, within the engine's run bound where the deployment set one and under no deadline of the product's otherwise; a run cut by shutdown or stopped by its supervision answers with the error of that reason.
func Run(parent context.Context, engine *process.Engine, request process.Request) process.Response {
	ctx := parent
	if engine.RunBound > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(parent, engine.RunBound)
		defer cancel()
	}
	return answerStop(parent, engine.Run(ctx, request))
}

func answerStop(parent context.Context, response process.Response) process.Response {
	if response.Error == nil {
		return response
	}
	switch cause := context.Cause(parent); {
	case errors.Is(cause, ErrShutdown):
		response.Error = &process.Error{Code: "shutdown", Message: "the service shut down before the run finished"}
	case errors.Is(cause, ErrCancelled), errors.Is(cause, errCallerlessBound), errors.Is(cause, errNoPlace):
		response.Error = &process.Error{Code: "process_cancelled", Message: cause.Error()}
	}
	return response
}

// Gate serves next for a request admitted allows, and answers any other as a request for "/" on a connection that closes without waiting for its body.
func Gate(admitted func(*http.Request) bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !admitted(r) {
			w.Header().Set("Connection", "close")
			_ = http.NewResponseController(w).SetReadDeadline(time.Now())
			r = r.Clone(r.Context())
			r.RequestURI, r.URL.Path, r.URL.RawPath = "/", "/", ""
		}
		next.ServeHTTP(w, r)
	})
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
	case "model_budget_refused", "model_rate_limited":
		return http.StatusTooManyRequests
	case "shutdown":
		return http.StatusServiceUnavailable
	case "process_cancelled":
		return http.StatusGatewayTimeout
	}
	return http.StatusUnprocessableEntity
}
