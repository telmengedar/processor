package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

type workflowGraph struct {
	nodes  map[int64]loop.Anchor
	edges  []process.Edge
	calls  int
	failOn int64
	rows   workflow.ProcessPage
	err    error
	query  workflow.ProcessQuery
}

func newWorkflowGraph() *workflowGraph { return &workflowGraph{nodes: map[int64]loop.Anchor{}} }

func (g *workflowGraph) Node(_ context.Context, id int64, _ loop.Filter) (loop.Anchor, bool, error) {
	g.calls++
	if id == g.failOn {
		return loop.Anchor{}, false, errors.New("outage")
	}
	n, ok := g.nodes[id]
	return n, ok, nil
}
func (g *workflowGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	g.calls++
	return nil, nil
}
func (g *workflowGraph) FindNodes(context.Context, string, string) ([]loop.Anchor, error) {
	g.calls++
	return nil, nil
}
func (g *workflowGraph) Links(_ context.Context, id int64) ([]process.Edge, error) {
	g.calls++
	r := []process.Edge{}
	for _, e := range g.edges {
		if e.Source == id || e.Target == id {
			r = append(r, e)
		}
	}
	return r, nil
}
func (g *workflowGraph) CreateProcessNode(_ context.Context, t, n string) (int64, error) {
	id := int64(len(g.nodes) + 100)
	g.nodes[id] = loop.Anchor{ID: id, Type: t, Name: n}
	return id, nil
}
func (g *workflowGraph) SetProcessContent(_ context.Context, id int64, body string) error {
	n := g.nodes[id]
	n.Content = body
	g.nodes[id] = n
	return nil
}
func (g *workflowGraph) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	return g.SetProcessContent(ctx, id, body)
}
func (g *workflowGraph) LinkProcessNodes(_ context.Context, e process.Edge) error {
	g.edges = append(g.edges, e)
	return nil
}
func (g *workflowGraph) ListProcesses(_ context.Context, q workflow.ProcessQuery) (workflow.ProcessPage, error) {
	g.calls++
	g.query = q
	return g.rows, g.err
}

const workflowToken = "fixture-workflow-credential"

func workflowHandler(g *workflowGraph, token string) http.Handler {
	wf := NewWorkflow(token, &workflow.Reader{Graph: g, Lister: g}, nil)
	return NewHandlerWithWorkflow(context.Background(), &loop.Turn{}, wf)
}

func workflowGet(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		request.Header.Set("Authorization", token)
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	return response
}

func errorCode(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var envelope errorEnvelope
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("not an error envelope: %s", response.Body.String())
	}
	return envelope.Error.Code
}

func publishedWorkflow(t *testing.T, g *workflowGraph) process.Publication {
	t.Helper()
	p, err := process.Import(context.Background(), g, process.WorkflowRetryExample())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

var workflowPaths = []struct{ method, path string }{
	{"GET", "/workflow/catalogue"}, {"GET", "/workflow/processes"}, {"GET", "/workflow/processes/101"},
	{"POST", "/workflow/processes"}, {"GET", "/workflow/other"}, {"DELETE", "/workflow/catalogue"},
}

func TestWorkflowRoutesFailClosedWhenUnconfigured(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	publishedWorkflow(t, g)
	handlers := map[string]http.Handler{
		"empty token": workflowHandler(g, ""),
		"no workflow": NewHandlerWithContext(context.Background(), &loop.Turn{}),
		"plain":       NewHandler(&loop.Turn{}),
	}
	for name, h := range handlers {
		for _, route := range workflowPaths {
			for _, header := range []string{"", "Bearer " + workflowToken, "Bearer "} {
				response := workflowGet(h, route.method, route.path, header, "not JSON")
				if response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "workflow_api_unavailable" {
					t.Errorf("%s %s %s with %q: %d %s", name, route.method, route.path, header, response.Code, response.Body.String())
				}
			}
		}
	}
	if g.calls != 0 {
		t.Fatalf("unconfigured routes reached the graph %d times", g.calls)
	}
}

func TestWorkflowRoutesRejectWrongCredentialBeforeDecodingOrGraphAccess(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	publishedWorkflow(t, g)
	h := workflowHandler(g, workflowToken)
	for _, route := range workflowPaths {
		for _, header := range []string{"", "Bearer wrong", "Bearer " + workflowToken + " ", "Bearer", "Basic " + workflowToken, workflowToken, "bearer " + workflowToken} {
			response := workflowGet(h, route.method, route.path, header, "not JSON")
			if response.Code != http.StatusUnauthorized || errorCode(t, response) != "unauthorized" || response.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("%s %s with %q: %d %s", route.method, route.path, header, response.Code, response.Body.String())
			}
		}
	}
	if g.calls != 0 {
		t.Fatalf("rejected requests reached the graph %d times", g.calls)
	}
}

func TestWorkflowRoutesServeAValidCredentialAndRefuseUnknownRoutes(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	h := workflowHandler(g, workflowToken)
	response := workflowGet(h, "GET", "/workflow/catalogue", "Bearer "+workflowToken, "")
	var catalogue workflow.Catalogue
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &catalogue) != nil || catalogue.Limits.Members != process.MaxMembers || len(catalogue.BuiltinTools) == 0 || g.calls != 0 {
		t.Fatalf("catalogue: %d %s calls=%d", response.Code, response.Body.String(), g.calls)
	}
	for _, route := range []struct{ method, path string }{{"GET", "/workflow/other"}, {"POST", "/workflow/catalogue"}, {"GET", "/workflow/processes/1/extra"}} {
		response := workflowGet(h, route.method, route.path, "Bearer "+workflowToken, "")
		if response.Code != http.StatusNotFound || errorCode(t, response) != "not_found" {
			t.Errorf("%s %s: %d %s", route.method, route.path, response.Code, response.Body.String())
		}
	}
}

func TestExistingRoutesBehaveTheSameWithAndWithoutTheWorkflowCredential(t *testing.T) {
	t.Parallel()
	with := workflowHandler(newWorkflowGraph(), workflowToken)
	without := NewHandler(&loop.Turn{})
	for _, route := range []struct{ method, path, body string }{{"GET", "/health", ""}, {"POST", "/process-runs", `{"processId":1,"arguments":{}}`}, {"POST", "/runs", "not JSON"}, {"POST", "/task-runs", "{}"}} {
		a, b := workflowGet(with, route.method, route.path, "", route.body), workflowGet(without, route.method, route.path, "", route.body)
		if a.Code != b.Code || a.Body.String() != b.Body.String() || a.Header().Get("Content-Type") != b.Header().Get("Content-Type") {
			t.Errorf("%s %s differs: %d %q vs %d %q", route.method, route.path, a.Code, a.Body.String(), b.Code, b.Body.String())
		}
		if a.Code == http.StatusUnauthorized && route.path != "/task-runs" {
			t.Errorf("%s was gated by the workflow credential", route.path)
		}
	}
}

func TestWorkflowProcessListPassesFiltersAndBoundsPages(t *testing.T) {
	t.Parallel()
	next := 60
	g := newWorkflowGraph()
	g.rows = workflow.ProcessPage{Rows: []workflow.ProcessRow{{ID: 9, Name: "Nine", Created: "2026-12-01T10:00:00"}}, Continue: &next}
	h := workflowHandler(g, workflowToken)
	response := workflowGet(h, "GET", "/workflow/processes", "Bearer "+workflowToken, "")
	var list workflow.ProcessList
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &list) != nil || len(list.Processes) != 1 || list.Processes[0].ID != 9 || list.Continue == nil || *list.Continue != 60 || g.query.Count != 50 || g.query.Continue != 0 {
		t.Fatalf("default list: %d %s %+v", response.Code, response.Body.String(), g.query)
	}
	response = workflowGet(h, "GET", "/workflow/processes?prefix=Gang&count=7&continue=20", "Bearer "+workflowToken, "")
	if response.Code != http.StatusOK || g.query.Prefix != "Gang" || g.query.Count != 7 || g.query.Continue != 20 {
		t.Fatalf("filters: %d %+v", response.Code, g.query)
	}
	response = workflowGet(h, "GET", "/workflow/processes?name=Exact&count=200", "Bearer "+workflowToken, "")
	if response.Code != http.StatusOK || g.query.Name != "Exact" || g.query.Count != 200 {
		t.Fatalf("exact name: %d %+v", response.Code, g.query)
	}
	calls := g.calls
	for _, query := range []string{"count=0", "count=201", "count=abc", "continue=-1", "continue=x", "name=a&prefix=b"} {
		response := workflowGet(h, "GET", "/workflow/processes?"+query, "Bearer "+workflowToken, "")
		if response.Code != http.StatusBadRequest || errorCode(t, response) != codeInvalidRequest {
			t.Errorf("%s: %d %s", query, response.Code, response.Body.String())
		}
	}
	if g.calls != calls {
		t.Fatal("rejected queries reached the graph")
	}
	g.err = errors.New("outage")
	response = workflowGet(h, "GET", "/workflow/processes", "Bearer "+workflowToken, "")
	if response.Code != http.StatusBadGateway || errorCode(t, response) != codeGraphUnavailable {
		t.Fatalf("outage: %d %s", response.Code, response.Body.String())
	}
}

func TestWorkflowProcessReadReportsBlueprintIntegrityAndFailures(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	p := publishedWorkflow(t, g)
	h := workflowHandler(g, workflowToken)
	path := func(id int64) string { return "/workflow/processes/" + strconv.FormatInt(id, 10) }
	response := workflowGet(h, "GET", path(p.ProcessID), "Bearer "+workflowToken, "")
	var revision workflow.Revision
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &revision) != nil || revision.Integrity.Status != "loadable" || revision.Blueprint == nil || revision.Provenance["attempt"].Node != p.Members["attempt"] {
		t.Fatalf("loadable: %d %s", response.Code, response.Body.String())
	}
	for _, id := range []string{"abc", "0", "-3", "1.5"} {
		response := workflowGet(h, "GET", "/workflow/processes/"+id, "Bearer "+workflowToken, "")
		if response.Code != http.StatusBadRequest || errorCode(t, response) != codeInvalidRequest {
			t.Errorf("id %s: %d %s", id, response.Code, response.Body.String())
		}
	}
	response = workflowGet(h, "GET", path(424242), "Bearer "+workflowToken, "")
	if response.Code != http.StatusNotFound || errorCode(t, response) != "not_found" {
		t.Fatalf("missing: %d %s", response.Code, response.Body.String())
	}
	g.failOn = p.ProcessID
	response = workflowGet(h, "GET", path(p.ProcessID), "Bearer "+workflowToken, "")
	if response.Code != http.StatusBadGateway || errorCode(t, response) != codeGraphUnavailable {
		t.Fatalf("outage read as %d %s", response.Code, response.Body.String())
	}
	g.failOn = 0
	attempt := g.nodes[p.Members["attempt"]]
	attempt.Content += " "
	g.nodes[attempt.ID] = attempt
	response = workflowGet(h, "GET", path(p.ProcessID), "Bearer "+workflowToken, "")
	revision = workflow.Revision{}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &revision) != nil || revision.Integrity.Code != "definition_changed" || revision.Blueprint != nil || len(revision.Members) == 0 {
		t.Fatalf("tampered: %d %s", response.Code, response.Body.String())
	}
}
