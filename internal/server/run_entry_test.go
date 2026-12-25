package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/workflowapi"
	"github.com/telmengedar/processor/internal/workflow"
)

var runIDField = regexp.MustCompile(`"runId":"[0-9a-f]{32}"`)

type readProbe struct {
	io.Reader
	read bool
}

func (p *readProbe) Read(b []byte) (int, error) {
	p.read = true
	return p.Reader.Read(b)
}

func entryFixture(t *testing.T) (*workflowGraph, *runStore, *workflow.Runs, int64) {
	t.Helper()
	g := newWorkflowGraph()
	id := echoProcess(t, g)
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	return g, store, runs, id
}

func TestTheRunEntryRefusesEveryRouteWithoutTheToken(t *testing.T) {
	t.Parallel()
	g, store, runs, id := entryFixture(t)
	entry := workflowapi.NewRunEntry(workflowToken, runs, &process.Engine{Graph: g})
	start := `{"processId":` + strconv.FormatInt(id, 10) + `,"arguments":{"text":"x"}}`
	calls := g.calls

	paths := []string{"/workflow/runs", "/workflow/runs/" + workflow.NewRunID(), "/workflow/loops", "/workflow/catalogue", "/", "/ui/", "/ui/session", "/health", "/process-runs", "/nothing"}
	headers := []string{"", "Bearer wrong", "Bearer", "Bearer ", workflowToken, "bearer " + workflowToken, "Basic " + workflowToken, "Bearer  " + workflowToken}
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions} {
		for _, path := range paths {
			for _, header := range headers {
				body := &readProbe{Reader: strings.NewReader(start)}
				request := httptest.NewRequest(method, path, body)
				request.Host = "localhost:8080"
				request.Header.Set("Origin", "http://localhost:8080")
				request.Header.Set("X-Forwarded-Host", "localhost:8080")
				request.Header.Set("Authorization", header)
				got := httptest.NewRecorder()
				entry.ServeHTTP(got, request)
				if got.Code != http.StatusUnauthorized || got.Header().Get("WWW-Authenticate") != "Bearer" || errorCode(t, got) != "unauthorized" {
					t.Fatalf("%s %s with %q: %d %s", method, path, header, got.Code, got.Body.String())
				}
				if body.read {
					t.Fatalf("%s %s with %q: the body of a refused request was read", method, path, header)
				}
			}
		}
	}
	if g.calls != calls || len(store.queries) != 0 || runs.Stats().Enqueued != 0 {
		t.Fatalf("a refused request reached the graph (%d calls), the run store (%d queries) or the recorder", g.calls-calls, len(store.queries))
	}

	body := &readProbe{Reader: strings.NewReader(start)}
	request := httptest.NewRequest(http.MethodPost, "/workflow/runs", body)
	request.Header.Set("Authorization", "Bearer "+workflowToken)
	got := httptest.NewRecorder()
	entry.ServeHTTP(got, request)
	if got.Code != http.StatusOK || !body.read || g.calls == calls || runs.Stats().Enqueued != 1 {
		t.Fatalf("scenario broken: the same request with the token answered %d %s", got.Code, got.Body.String())
	}
}

func TestTheRunEntryServesOnlyTheRunRoutes(t *testing.T) {
	t.Parallel()
	g, store, runs, id := entryFixture(t)
	entry := workflowapi.NewRunEntry(workflowToken, runs, &process.Engine{Graph: g})
	bearer := "Bearer " + workflowToken
	calls := g.calls
	process := "/workflow/processes/" + strconv.FormatInt(id, 10)
	runID := workflow.NewRunID()

	all := []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions}
	cases := map[string][]string{
		"/workflow/runs":          {http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions},
		"/workflow/runs/" + runID: {http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions},
	}
	for _, path := range []string{
		"/workflow/", "/workflow", "/workflow/catalogue", "/workflow/processes", process, process + "/layout", "/workflow/validate",
		"/workflow/loops", "/workflow/loops/1", "/workflow/loops/1/revisions", "/workflow/loops/1/current",
		"/workflow/runs/", "/workflow/runs/" + runID + "/x",
		"/ui", "/ui/", "/ui/session", "/ui/index.html", "/health", "/runs", "/process-runs", "/task-runs", "/task-runs/7", "/task-runs/7/input", "/task-feedback", "/", "/anything-else",
		"/workflow/../process-runs", "//process-runs", "/Process-Runs", "/workflow%2F..%2Fprocess-runs", "/./process-runs", "/x/../process-runs", "/%70rocess-runs", "/Health", "/RUNS",
		"/task-runs//7", "/task-runs/7/../../process-runs", "/ui/../process-runs", "/ui/../../process-runs",
		"/workflow%2Fruns", "/Workflow/runs", "/workflow/Runs", "/workflow/runs/../loops", "/workflow/runs/%2E%2E/loops", "/workflow//catalogue",
	} {
		cases[path] = all
	}
	for path, methods := range cases {
		for _, method := range methods {
			got := workflowGet(entry, method, path, bearer, "{}")
			if location := got.Header().Get("Location"); location != "" && got.Code >= 300 && got.Code < 400 {
				got = workflowGet(entry, method, location, bearer, "{}")
			}
			if got.Code != http.StatusNotFound || errorCode(t, got) != "not_found" {
				t.Errorf("%s %s: %d %s", method, path, got.Code, got.Body.String())
			}
		}
	}
	if g.calls != calls || len(store.queries) != 0 || runs.Stats().Enqueued != 0 {
		t.Fatal("a route outside the run routes reached the graph, the run store or the recorder")
	}
}

func TestTheRunEntryAnswersLikeTheFullAPI(t *testing.T) {
	t.Parallel()
	g, store, runs, id := entryFixture(t)
	engine := &process.Engine{Graph: g}
	full := composed(g, workflowToken, runs, &loop.Turn{}, engine)
	entry := workflowapi.NewRunEntry(workflowToken, runs, engine)
	bearer := "Bearer " + workflowToken
	same := func(method, path, body string, status int) {
		t.Helper()
		onFull, onEntry := workflowGet(full, method, path, bearer, body), workflowGet(entry, method, path, bearer, body)
		normalise := func(s string) string { return runIDField.ReplaceAllString(normalised(s), `"runId":"x"`) }
		if onFull.Code != status || onEntry.Code != status {
			t.Errorf("%s %s %s: %d on the full API, %d on the entry, want %d", method, path, body, onFull.Code, onEntry.Code, status)
		}
		if normalise(onEntry.Body.String()) != normalise(onFull.Body.String()) || onEntry.Header().Get("Content-Type") != onFull.Header().Get("Content-Type") {
			t.Errorf("%s %s %s: %s on the entry, %s on the full API", method, path, body, onEntry.Body.String(), onFull.Body.String())
		}
	}

	same(http.MethodPost, "/workflow/runs", `{"processId":`+strconv.FormatInt(id, 10)+`,"arguments":{"text":"hello"}}`, http.StatusOK)
	same(http.MethodPost, "/workflow/runs", `{"processId":424242,"arguments":{}}`, http.StatusBadRequest)
	same(http.MethodPost, "/workflow/runs", `not JSON`, http.StatusBadRequest)
	runs.Close(context.Background())
	if got := len(store.written()); got != 4 {
		t.Fatalf("scenario broken: %d records written for two runs on each surface, want 4", got)
	}

	recorded := workflow.NewRunID()
	store.page = workflow.RunPage{Rows: []workflow.RunRow{{Name: "run-" + recorded, Status: "completed", Content: recordBody(t, recorded, "completed", workflow.ViaWorkflow, id, "")}}}
	same(http.MethodGet, "/workflow/runs", "", http.StatusOK)
	same(http.MethodGet, "/workflow/runs?count=0", "", http.StatusBadRequest)
	same(http.MethodGet, "/workflow/runs/"+recorded, "", http.StatusOK)
	same(http.MethodGet, "/workflow/runs/"+workflow.NewRunID(), "", http.StatusNotFound)
}
