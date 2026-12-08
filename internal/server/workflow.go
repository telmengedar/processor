package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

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

func (wf *Workflow) gate(next http.HandlerFunc) http.HandlerFunc {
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
		next(w, r)
	}
}

func writeWorkflowFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, workflow.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "the process was not found")
	case errors.Is(err, workflow.ErrGraphUnavailable):
		writeError(w, http.StatusBadGateway, codeGraphUnavailable, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "export_failed", "the revision could not be exported")
	}
}

func handleWorkflowNotFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "no such workflow route")
}

func handleWorkflowCatalogue(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, workflow.NewCatalogue())
}

func (wf *Workflow) handleProcesses(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	query := workflow.ProcessQuery{Name: values.Get("name"), Prefix: values.Get("prefix")}
	var countOK, cursorOK bool
	query.Count, countOK = intParam(values, "count", defaultWorkflowPage)
	query.Continue, cursorOK = intParam(values, "continue", 0)
	if !countOK || !cursorOK || query.Count < 1 || query.Count > maxWorkflowPage || query.Continue < 0 || query.Name != "" && query.Prefix != "" {
		writeError(w, http.StatusBadRequest, codeInvalidRequest, "count must be 1 to 200, continue a non-negative cursor, and name and prefix exclusive")
		return
	}
	list, err := wf.reader.List(r.Context(), query)
	if err != nil {
		writeWorkflowFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func intParam(values url.Values, key string, fallback int) (int, bool) {
	if !values.Has(key) {
		return fallback, true
	}
	n, err := strconv.Atoi(values.Get(key))
	return n, err == nil
}

func (wf *Workflow) handleProcess(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, codeInvalidRequest, "process id must be a positive integer")
		return
	}
	revision, err := wf.reader.Revision(r.Context(), id)
	if err != nil {
		writeWorkflowFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, revision)
}
