// Package wire is the only way a workflow route can answer: a declared body shape or an error from a closed code list.
package wire

import (
	"encoding/json"
	"net/http"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

// Code is one of the closed list of error codes; its zero value is unset and answers as an internal error.
type Code struct{ index uint8 }

var codeNames = [...]string{"", "workflow_api_unavailable", "unauthorized", "not_found", "invalid_request", "graph_unavailable", "export_failed", "runs_unavailable", "internal_error"}

var (
	// APIUnavailable answers every route while no credential is configured.
	APIUnavailable = Code{1}
	// Unauthorized answers a missing or wrong credential.
	Unauthorized = Code{2}
	// NotFound answers an unknown route, process or run.
	NotFound = Code{3}
	// InvalidRequest answers a request that cannot be read.
	InvalidRequest = Code{4}
	// GraphUnavailable answers a graph that could not be read.
	GraphUnavailable = Code{5}
	// ExportFailed answers a revision the loader accepted but the exporter could not represent.
	ExportFailed = Code{6}
	// RunsUnavailable answers a run route while run recording is not configured.
	RunsUnavailable = Code{7}

	internalError = Code{8}
)

// RunStarted is the body of a started run.
type RunStarted struct {
	RunID    string           `json:"runId"`
	Response process.Response `json:"response"`
}

// Body lists every shape a workflow route may answer with.
type Body interface {
	workflow.Catalogue | workflow.ProcessList | workflow.Revision | workflow.RunList | workflow.RunRecord | workflow.Validation | RunStarted
}

// Reply is a status and an encoded body; only OK and Fail make one.
type Reply struct {
	status int
	body   []byte
}

// Status is the HTTP status of the reply.
func (r Reply) Status() int { return r.status }

// Body is the encoded response body.
func (r Reply) Body() []byte { return r.body }

// OK answers status with a declared body shape.
func OK[B Body](status int, body B) Reply { return Reply{status, encode(body)} }

// Fail answers status with the error envelope of code and message; an unset code answers 500 internal_error whatever the status.
func Fail(status int, code Code, message string) Reply {
	if code.index == 0 {
		status, code, message = http.StatusInternalServerError, internalError, "a handler produced no error code"
	}
	return Reply{status, encode(envelope{errorBody{codeNames[code.index], message}})}
}

type envelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func encode(v any) []byte {
	body, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return append(body, '\n')
}
