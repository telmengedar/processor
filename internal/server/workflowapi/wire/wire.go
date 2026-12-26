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

var codeNames = [...]string{"", "workflow_api_unavailable", "unauthorized", "not_found", "invalid_request", "graph_unavailable", "export_failed", "runs_unavailable", "loops_unavailable", "loop_name_taken", "revision_conflict", "operator_managed", "publication_incomplete", "publication_unverified", "revision_in_loop", "internal_error", "script_sandbox_unavailable"}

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
	// LoopsUnavailable answers a loop route while no workflow root is configured.
	LoopsUnavailable = Code{8}
	// LoopNameTaken answers a loop name another loop already carries.
	LoopNameTaken = Code{9}
	// RevisionConflict answers a write based on a revision that is no longer the loop's current one.
	RevisionConflict = Code{10}
	// OperatorManaged answers an attempt to adopt a revision that belongs to the task operator.
	OperatorManaged = Code{11}
	// PublicationIncomplete answers a publication that stopped before it was acknowledged; the loop is unchanged unless its final write landed unanswered, in which case a retry on the old base answers revision_conflict with the loop's current revision.
	PublicationIncomplete = Code{12}
	// PublicationUnverified answers a published revision the loader did not accept; the loop is unchanged.
	PublicationUnverified = Code{13}

	// RevisionInLoop answers an attempt to adopt a revision that another loop already lists in its history.
	RevisionInLoop = Code{14}

	internalError = Code{15}

	// SandboxUnavailable answers a publication that needs Python on a host where the sandbox does not start.
	SandboxUnavailable = Code{16}
)

// RunStarted is the body of a started run.
type RunStarted struct {
	RunID    string           `json:"runId"`
	Response process.Response `json:"response"`
}

// RunStopping is the body of a cancel that reached a run this service is executing.
type RunStopping struct {
	RunID  string `json:"runId"`
	Status string `json:"status"`
}

// Body lists every shape a workflow route may answer with.
type Body interface {
	workflow.Catalogue | workflow.ProcessList | workflow.Revision | workflow.RunList | workflow.RunRecord | workflow.Validation | workflow.LoopList | workflow.LoopView | workflow.Published | workflow.Layout | RunStarted | RunStopping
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

// Details are the structured facts an error may carry beside its message.
type Details struct {
	Current   int64   `json:"current,omitempty"`
	Loop      int64   `json:"loop,omitempty"`
	Allocated []int64 `json:"allocated,omitempty"`
}

// Fail answers status with the error envelope of code and message; an unset code answers 500 internal_error whatever the status.
func Fail(status int, code Code, message string) Reply {
	return FailWith(status, code, message, Details{})
}

// FailWith answers like Fail and adds details when any are set.
func FailWith(status int, code Code, message string, details Details) Reply {
	if code.index == 0 {
		status, code, message, details = http.StatusInternalServerError, internalError, "a handler produced no error code", Details{}
	}
	return Reply{status, encode(envelope{errorBody{Code: codeNames[code.index], Message: message, Details: present(details)}})}
}

func present(d Details) *Details {
	if d.Current == 0 && d.Loop == 0 && len(d.Allocated) == 0 {
		return nil
	}
	return &d
}

type envelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Details *Details `json:"details,omitempty"`
}

func encode(v any) []byte {
	body, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return append(body, '\n')
}
