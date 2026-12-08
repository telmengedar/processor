package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

const (
	defaultWorkflowPage = 50
	maxWorkflowPage     = 200
)

// Workflow is the authenticated workflow-graph API; the zero value serves nothing.
type Workflow struct {
	configured bool
	digest     [32]byte
	reader     *workflow.Reader
	runs       *workflow.Runs
}

// NewWorkflow configures the workflow API behind token, recording runs through runs when it is not nil; an empty token leaves every route unavailable.
func NewWorkflow(token string, reader *workflow.Reader, runs *workflow.Runs) *Workflow {
	return &Workflow{configured: token != "", digest: sha256.Sum256([]byte(token)), reader: reader, runs: runs}
}

func (wf *Workflow) recorder() *workflow.Runs {
	if wf == nil {
		return nil
	}
	return wf.runs
}

type workflowAction func(*http.Request) workflowReply

type workflowReply struct {
	status  int
	body    sealedBody
	code    string
	message string
}

type sealedBody interface{ sealedBody() any }

type sealed[B workflowBody] struct{ value B }

func (s sealed[B]) sealedBody() any { return s.value }

func (wf *Workflow) route(next workflowAction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if wf == nil || !wf.configured {
			writeError(w, http.StatusServiceUnavailable, "workflow_api_unavailable", "workflow API is not configured")
			return
		}
		header := r.Header.Get("Authorization")
		given := sha256.Sum256([]byte(strings.TrimPrefix(header, "Bearer ")))
		if !strings.HasPrefix(header, "Bearer ") || subtle.ConstantTimeCompare(given[:], wf.digest[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "unauthorized", "workflow credential required")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
		reply := next(r)
		if reply.body != nil {
			writeBody(w, reply.status, reply.body.sealedBody())
			return
		}
		writeError(w, reply.status, reply.code, reply.message)
	}
}

type workflowBody interface {
	workflow.Catalogue | workflow.ProcessList | workflow.Revision | workflow.RunList | workflow.RunRecord | workflow.Validation | runStarted
}

func replyWith[B workflowBody](status int, body B) workflowReply {
	return workflowReply{status: status, body: sealed[B]{body}}
}

func failWith(status int, code, message string) workflowReply {
	return workflowReply{status: status, code: code, message: message}
}

func workflowFailure(err error) workflowReply {
	switch {
	case errors.Is(err, workflow.ErrNotFound):
		return failWith(http.StatusNotFound, "not_found", "the process was not found")
	case errors.Is(err, workflow.ErrGraphUnavailable):
		return failWith(http.StatusBadGateway, codeGraphUnavailable, err.Error())
	default:
		return failWith(http.StatusInternalServerError, "export_failed", "the revision could not be exported")
	}
}

func handleWorkflowNotFound(*http.Request) workflowReply {
	return failWith(http.StatusNotFound, "not_found", "no such workflow route")
}

func handleWorkflowCatalogue(*http.Request) workflowReply {
	return replyWith(http.StatusOK, workflow.NewCatalogue())
}

func (wf *Workflow) handleProcesses(r *http.Request) workflowReply {
	values := r.URL.Query()
	query := workflow.ProcessQuery{Name: values.Get("name"), Prefix: values.Get("prefix")}
	var countOK, cursorOK bool
	query.Count, countOK = intParam(values, "count", defaultWorkflowPage)
	query.Continue, cursorOK = intParam(values, "continue", 0)
	if !countOK || !cursorOK || query.Count < 1 || query.Count > maxWorkflowPage || query.Continue < 0 || query.Name != "" && query.Prefix != "" {
		return failWith(http.StatusBadRequest, codeInvalidRequest, "count must be 1 to 200, continue a non-negative cursor, and name and prefix exclusive")
	}
	list, err := wf.reader.List(r.Context(), query)
	if err != nil {
		return workflowFailure(err)
	}
	return replyWith(http.StatusOK, list)
}

func intParam(values url.Values, key string, fallback int) (int, bool) {
	if !values.Has(key) {
		return fallback, true
	}
	n, err := strconv.Atoi(values.Get(key))
	return n, err == nil
}

func (wf *Workflow) handleProcess(r *http.Request) workflowReply {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return failWith(http.StatusBadRequest, codeInvalidRequest, "process id must be a positive integer")
	}
	revision, err := wf.reader.Revision(r.Context(), id)
	if err != nil {
		return workflowFailure(err)
	}
	return replyWith(http.StatusOK, revision)
}

func handleWorkflowValidate(r *http.Request) workflowReply {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	d.UseNumber()
	var blueprint process.Blueprint
	if d.Decode(&blueprint) != nil || d.Decode(new(any)) != io.EOF {
		return failWith(http.StatusBadRequest, codeInvalidRequest, "expected a blueprint")
	}
	return replyWith(http.StatusOK, workflow.Validate(r.Context(), blueprint))
}
