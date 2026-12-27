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
	"github.com/telmengedar/processor/internal/server/workflowapi"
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

func (g *workflowGraph) FirstLinked(_ context.Context, nodeType string, linked int64) (workflow.LinkedNode, bool, error) {
	g.calls++
	var found workflow.LinkedNode
	var ok bool
	for _, e := range g.edges {
		other := int64(0)
		switch linked {
		case e.Source:
			other = e.Target
		case e.Target:
			other = e.Source
		}
		if other != 0 && g.nodes[other].Type == nodeType && (!ok || other < found.ID) {
			found, ok = workflow.LinkedNode{ID: other, Content: g.nodes[other].Content}, true
		}
	}
	return found, ok, nil
}

const workflowToken = "fixture-workflow-credential"

func composed(g *workflowGraph, token string, runs *workflow.Runs, turn *loop.Turn, engines ...*process.Engine) http.Handler {
	engine := &process.Engine{Graph: g}
	if len(engines) > 0 {
		engine = engines[0]
	}
	mux := http.NewServeMux()
	mux.Handle("/workflow/", workflowapi.New(token, &workflow.Reader{Graph: g, Lister: g}, runs, nil, engine))
	mux.Handle("/", NewHandlerWithRuns(context.Background(), turn, runs, engines...))
	return mux
}

func workflowHandler(g *workflowGraph, token string) http.Handler {
	return composed(g, token, nil, &loop.Turn{})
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
	p, err := process.Import(context.Background(), g, blueprintFixture(t, "workflow-retry"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

var workflowPaths = []struct{ method, path string }{
	{"GET", "/workflow/catalogue"}, {"GET", "/workflow/processes"}, {"GET", "/workflow/processes/101"}, {"PUT", "/workflow/processes/101/layout"},
	{"POST", "/workflow/processes"}, {"GET", "/workflow/loops"}, {"POST", "/workflow/loops"}, {"GET", "/workflow/loops/1"}, {"PATCH", "/workflow/loops/1"},
	{"POST", "/workflow/loops/1/revisions"}, {"PUT", "/workflow/loops/1/current"}, {"POST", "/workflow/validate"}, {"GET", "/workflow/validate"}, {"GET", "/workflow/other"}, {"DELETE", "/workflow/catalogue"},
}

func TestWorkflowRoutesFailClosedWhenUnconfigured(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	publishedWorkflow(t, g)
	handlers := map[string]http.Handler{
		"empty token": workflowHandler(g, ""),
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

func TestTheLegacyHandlerAloneKnowsNoWorkflowRoute(t *testing.T) {
	t.Parallel()
	h := NewHandlerWithRuns(context.Background(), &loop.Turn{}, nil)
	for _, route := range workflowPaths {
		response := workflowGet(h, route.method, route.path, "Bearer "+workflowToken, "not JSON")
		if response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), "workflow") {
			t.Errorf("%s %s: %d %s", route.method, route.path, response.Code, response.Body.String())
		}
	}
	if len(workflowPaths) == 0 {
		t.Fatal("scenario broken: no workflow paths")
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
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &catalogue) != nil || catalogue.Defaults.MaxVisits != process.DefaultMaxVisits || len(catalogue.BuiltinTools) == 0 || g.calls != 0 {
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
	without := NewHandlerWithRuns(context.Background(), &loop.Turn{}, nil)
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

func validateBody(t *testing.T, b process.Blueprint) string {
	t.Helper()
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestWorkflowValidateAnswersTheVerdictAndTouchesNoGraph(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	h := workflowHandler(g, workflowToken)
	bearer := "Bearer " + workflowToken

	valid := workflowGet(h, "POST", "/workflow/validate", bearer, validateBody(t, blueprintFixture(t, "workflow-retry")))
	var verdict workflow.Validation
	if valid.Code != http.StatusOK || json.Unmarshal(valid.Body.Bytes(), &verdict) != nil || !verdict.Valid || verdict.Error != nil {
		t.Fatalf("valid: %d %s", valid.Code, valid.Body.String())
	}
	if !strings.Contains(valid.Body.String(), `"lint":[]`) || !strings.Contains(valid.Body.String(), `"warnings":[]`) {
		t.Fatalf("empty findings are not arrays: %s", valid.Body.String())
	}

	broken := blueprintFixture(t, "workflow-retry")
	broken.Edges = append(broken.Edges, process.DraftEdge{From: broken.Entry, To: broken.Entry, Default: true})
	invalid := workflowGet(h, "POST", "/workflow/validate", bearer, validateBody(t, broken))
	verdict = workflow.Validation{}
	if invalid.Code != http.StatusOK || json.Unmarshal(invalid.Body.Bytes(), &verdict) != nil || verdict.Valid || verdict.Error == nil || verdict.Error.Code != "invalid_definition" {
		t.Fatalf("invalid: %d %s", invalid.Code, invalid.Body.String())
	}
	if len(verdict.Lint) != 1 || verdict.Lint[0].Code != "self_edge" || verdict.Lint[0].Symbol != broken.Entry {
		t.Fatalf("lint %+v", verdict.Lint)
	}

	if g.calls != 0 || len(g.nodes) != 0 || len(g.edges) != 0 {
		t.Fatalf("validation reached the graph: %d reads, %d nodes, %d edges", g.calls, len(g.nodes), len(g.edges))
	}
}

func TestWorkflowValidateRejectsAMalformedRequestWithTheEnvelope(t *testing.T) {
	t.Parallel()
	h := workflowHandler(newWorkflowGraph(), workflowToken)
	bearer := "Bearer " + workflowToken
	valid := validateBody(t, blueprintFixture(t, "workflow-retry"))
	described := strings.Replace(valid, `{`, `{"description":"whole process text",`, 1)
	for name, body := range map[string]string{
		"not json":                      "not JSON",
		"empty":                         "",
		"an array":                      "[]",
		"a field the blueprint lacks":   described,
		"trailing document":             valid + valid,
		"larger than the request bound": `{"name":"` + strings.Repeat("x", maxRequestBodyBytes) + `"}`,
	} {
		got := workflowGet(h, "POST", "/workflow/validate", bearer, body)
		if got.Code != http.StatusBadRequest || errorCode(t, got) != codeInvalidRequest {
			t.Errorf("%s: %d %.200s", name, got.Code, got.Body.String())
		}
	}
	if described == valid {
		t.Fatal("scenario broken: the unknown field was not injected")
	}
}

func TestWorkflowErrorsCarryTheirOwnMessages(t *testing.T) {
	t.Parallel()
	bearer := "Bearer " + workflowToken
	h := workflowHandler(newWorkflowGraph(), workflowToken)
	runs := workflow.NewRuns(&runStore{}, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	withRuns := runsHandler(newWorkflowGraph(), runs)
	failing := workflow.NewRuns(&runStore{listErr: errors.New("store down")}, 77, nil)
	t.Cleanup(func() { failing.Close(context.Background()) })
	outage := newWorkflowGraph()
	outage.err = errors.New("outage")
	cases := []struct {
		name    string
		h       http.Handler
		method  string
		path    string
		token   string
		body    string
		code    int
		message string
	}{
		{"unconfigured", workflowHandler(newWorkflowGraph(), ""), "GET", "/workflow/catalogue", bearer, "", 503, "workflow API is not configured"},
		{"wrong credential", h, "GET", "/workflow/catalogue", "Bearer wrong", "", 401, "workflow credential required"},
		{"unknown route", h, "GET", "/workflow/other", bearer, "", 404, "no such workflow route"},
		{"bad process id", h, "GET", "/workflow/processes/0", bearer, "", 400, "process id must be a positive integer"},
		{"missing process", h, "GET", "/workflow/processes/999", bearer, "", 404, "the process was not found"},
		{"bad page", h, "GET", "/workflow/processes?count=0", bearer, "", 400, "count must be 1 to 200, continue a non-negative cursor, and name and prefix exclusive"},
		{"bad blueprint", h, "POST", "/workflow/validate", bearer, "not JSON", 400, "expected a blueprint"},
		{"runs not configured", h, "GET", "/workflow/runs", bearer, "", 503, "run recording is not configured"},
		{"missing run", withRuns, "GET", "/workflow/runs/" + workflow.NewRunID(), bearer, "", 404, "the run was not found"},
		{"process list outage", workflowHandler(outage, workflowToken), "GET", "/workflow/processes", bearer, "", 502, "the graph could not be read"},
		{"run list outage", runsHandler(newWorkflowGraph(), failing), "GET", "/workflow/runs", bearer, "", 502, "the graph could not be read"},
		{"bad run body", withRuns, "POST", "/workflow/runs", bearer, "not JSON", 400, "expected process selector and arguments object"},
		{"bad run filter", withRuns, "GET", "/workflow/runs?count=0", bearer, "", 400, "count must be 1 to 100, continue a non-negative cursor, process a positive id, status completed, failed, running, interrupted or unknown, and from and to RFC 3339 times"},
	}
	for _, c := range cases {
		got := workflowGet(c.h, c.method, c.path, c.token, c.body)
		if got.Code != c.code || errorMessage(t, got) != c.message {
			t.Errorf("%s: %d %q, want %d %q", c.name, got.Code, errorMessage(t, got), c.code, c.message)
		}
	}
}
