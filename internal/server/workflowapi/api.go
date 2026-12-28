// Package workflowapi serves the authenticated /workflow/* routes and cannot answer with anything the wire package does not declare.
package workflowapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/runhttp"
	"github.com/telmengedar/processor/internal/server/workflowapi/wire"
	"github.com/telmengedar/processor/internal/workflow"
)

type api struct {
	trusted    func(*http.Request) bool
	configured bool
	digest     [32]byte
	reader     *workflow.Reader
	runs       *workflow.Runs
	loops      *workflow.Loops
	engine     *process.Engine
}

type action func(*http.Request) wire.Reply

// New serves every /workflow/ route behind token, recording runs through runs and serving loops through loops when they are not nil; an empty token leaves every route unavailable.
func New(token string, reader *workflow.Reader, runs *workflow.Runs, loops *workflow.Loops, engine *process.Engine) http.Handler {
	a := &api{configured: token != "", digest: sha256.Sum256([]byte(token)), reader: reader, runs: runs, loops: loops, engine: engine}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /workflow/catalogue", a.serve(a.catalogue))
	mux.HandleFunc("GET /workflow/processes", a.serve(a.processes))
	mux.HandleFunc("GET /workflow/processes/{id}", a.serve(a.process))
	mux.HandleFunc("PUT /workflow/processes/{id}/layout", a.serve(a.layout))
	mux.HandleFunc("POST /workflow/validate", a.serve(validate))
	mux.HandleFunc("GET /workflow/loops", a.serve(a.listLoops))
	mux.HandleFunc("POST /workflow/loops", a.serve(a.createLoop))
	mux.HandleFunc("GET /workflow/loops/{id}", a.serve(a.loop))
	mux.HandleFunc("PATCH /workflow/loops/{id}", a.serve(a.patchLoop))
	mux.HandleFunc("POST /workflow/loops/{id}/revisions", a.serve(a.publishRevision))
	mux.HandleFunc("PUT /workflow/loops/{id}/current", a.serve(a.setCurrent))
	a.handleRuns(mux)
	mux.HandleFunc("/workflow/", a.serve(unknownRoute))
	return &routes{Handler: mux, owner: a}
}

// NewRunEntry serves the run routes alone, on an instance of its own that only the token opens.
func NewRunEntry(token string, runs *workflow.Runs, engine *process.Engine) http.Handler {
	a := &api{configured: token != "", digest: sha256.Sum256([]byte(token)), runs: runs, engine: engine}
	mux := http.NewServeMux()
	a.handleRuns(mux)
	mux.HandleFunc("/", a.serve(unknownRoute))
	return runhttp.Gate(a.authorised, mux)
}

func (a *api) handleRuns(mux *http.ServeMux) {
	mux.HandleFunc("POST /workflow/runs", a.serve(a.startRun))
	mux.HandleFunc("GET /workflow/runs", a.serve(a.listRuns))
	mux.HandleFunc("GET /workflow/runs/{runId}", a.serve(a.run))
	mux.HandleFunc("DELETE /workflow/runs/{runId}", a.serve(a.cancelRun))
}

func (a *api) serve(next action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var out wire.Reply
		switch {
		case !a.configured:
			out = wire.Fail(http.StatusServiceUnavailable, wire.APIUnavailable, "workflow API is not configured")
		case !a.authorised(r):
			w.Header().Set("WWW-Authenticate", "Bearer")
			out = wire.Fail(http.StatusUnauthorized, wire.Unauthorized, "workflow credential required")
		default:
			r.Body = http.MaxBytesReader(w, r.Body, runhttp.MaxBodyBytes)
			out = next(r)
		}
		w.Header().Set("Content-Type", runhttp.ContentType)
		w.WriteHeader(out.Status())
		_, _ = w.Write(out.Body())
	}
}

func (a *api) authorised(r *http.Request) bool {
	if a.trusted != nil && a.trusted(r) {
		return true
	}
	header := r.Header.Get("Authorization")
	given := sha256.Sum256([]byte(strings.TrimPrefix(header, "Bearer ")))
	return strings.HasPrefix(header, "Bearer ") && subtle.ConstantTimeCompare(given[:], a.digest[:]) == 1
}

// WithTrustedAuth installs a startup-only trusted request proof.
func WithTrustedAuth(next http.Handler, proof func(*http.Request) bool) http.Handler {
	if r, ok := next.(*routes); ok {
		r.owner.trusted = proof
	}
	return next
}

type routes struct {
	http.Handler
	owner *api
}
