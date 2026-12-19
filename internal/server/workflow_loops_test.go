package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"github.com/telmengedar/processor/internal/server/workflowapi"
	"github.com/telmengedar/processor/internal/workflow"
)

const loopsRoot = 900

type loopsGraph struct {
	*workflowGraph
	failContent bool
	failList    bool
}

func (g *loopsGraph) CreateRootedNode(ctx context.Context, root int64, nodeType, name string) (int64, error) {
	id, _ := g.CreateProcessNode(ctx, nodeType, name)
	n := g.nodes[id]
	n.RootNodeID = root
	g.nodes[id] = n
	return id, nil
}

func (g *loopsGraph) SetProcessContent(ctx context.Context, id int64, body string) error {
	if g.failContent {
		return errors.New("outage")
	}
	return g.workflowGraph.SetProcessContent(ctx, id, body)
}

func (g *loopsGraph) ListProcesses(ctx context.Context, q workflow.ProcessQuery) (workflow.ProcessPage, error) {
	if len(q.IDs) == 0 {
		return g.workflowGraph.ListProcesses(ctx, q)
	}
	var page workflow.ProcessPage
	for _, id := range slices.Backward(slices.Sorted(slices.Values(q.IDs))) {
		if n, ok := g.nodes[id]; ok && n.Type == "process" {
			page.Rows = append(page.Rows, workflow.ProcessRow{ID: id, Name: n.Name})
		}
	}
	return page, nil
}

func (g *loopsGraph) RenameNode(_ context.Context, id int64, name string) error {
	n := g.nodes[id]
	n.Name = name
	g.nodes[id] = n
	return nil
}

func (g *loopsGraph) DiscardNode(_ context.Context, id int64) error {
	delete(g.nodes, id)
	return nil
}

func (g *loopsGraph) ListLoops(_ context.Context, q workflow.LoopQuery) (workflow.LoopPage, error) {
	if g.failList {
		return workflow.LoopPage{}, errors.New("outage")
	}
	var rows []workflow.LoopRow
	for _, n := range g.nodes {
		if n.Type == workflow.LoopNodeType && n.RootNodeID == q.Root && (q.Name == "" || n.Name == q.Name) {
			rows = append(rows, workflow.LoopRow{ID: n.ID, Name: n.Name, Content: n.Content})
		}
	}
	slices.SortFunc(rows, func(a, b workflow.LoopRow) int { return int(b.ID - a.ID) })
	return workflow.LoopPage{Rows: rows[:min(len(rows), q.Count)]}, nil
}

func loopsHandler(g *loopsGraph, operatorRoots ...int64) http.Handler {
	reader := &workflow.Reader{Graph: g, Lister: g, OperatorRoots: operatorRoots}
	mux := http.NewServeMux()
	mux.Handle("/workflow/", workflowapi.New(workflowToken, reader, nil, workflow.NewLoops(g, reader, loopsRoot), nil))
	return mux
}

func loopCall(h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	encoded, _ := json.Marshal(body)
	if text, isText := body.(string); isText {
		encoded = []byte(text)
	}
	return workflowGet(h, method, path, "Bearer "+workflowToken, string(encoded))
}

type errorDetails struct {
	Error struct {
		Code    string
		Message string
		Details struct {
			Current   int64
			Allocated []int64
		}
	}
}

func errorOf(t *testing.T, response *httptest.ResponseRecorder) errorDetails {
	t.Helper()
	var decoded errorDetails
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil || decoded.Error.Code == "" {
		t.Fatalf("not an error envelope: %d %s", response.Code, response.Body.String())
	}
	return decoded
}

func createdLoop(t *testing.T, h http.Handler, name string) workflow.Published {
	t.Helper()
	response := loopCall(h, "POST", "/workflow/loops", map[string]any{"name": name, "description": "d", "blueprint": blueprintFixture(t, "workflow-retry")})
	var created workflow.Published
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &created) != nil || created.Revision == nil {
		t.Fatalf("create: %d %s", response.Code, response.Body.String())
	}
	return created
}

func loopPath(id int64, rest string) string {
	return "/workflow/loops/" + strconv.FormatInt(id, 10) + rest
}

func TestLoopRoutesAnswerLoopsUnavailableWithoutAWorkflowRootAfterTheCredentialPasses(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	h := workflowHandler(g, workflowToken)
	for _, route := range workflowPaths {
		if len(route.path) < len("/workflow/loops") || route.path[:len("/workflow/loops")] != "/workflow/loops" {
			continue
		}
		response := loopCall(h, route.method, route.path, `{}`)
		if response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "loops_unavailable" {
			t.Errorf("%s %s: %d %s", route.method, route.path, response.Code, response.Body.String())
		}
	}
	if g.calls != 0 {
		t.Fatalf("%d graph reads", g.calls)
	}
}

func TestLoopCreationAnswers201WithTheLoopRevisionMembersAndWarningsAndTheLoopReadsBack(t *testing.T) {
	t.Parallel()
	h := loopsHandler(&loopsGraph{workflowGraph: newWorkflowGraph()})
	created := createdLoop(t, h, "Chat")
	if created.Loop.Name != "Chat" || created.Loop.Current.ID != created.Revision.ID || len(created.Members) != len(blueprintFixture(t, "workflow-retry").Nodes) || created.Warnings == nil {
		t.Fatalf("%+v", created)
	}
	var read workflow.LoopView
	response := loopCall(h, "GET", loopPath(created.Loop.ID, ""), "")
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &read) != nil || read.Current.ID != created.Revision.ID || read.Integrity.Status != "loadable" || len(read.History) != 1 {
		t.Fatalf("get: %d %s", response.Code, response.Body.String())
	}
	var list workflow.LoopList
	response = loopCall(h, "GET", "/workflow/loops?count=5", "")
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &list) != nil || len(list.Loops) != 1 || list.Loops[0].ID != created.Loop.ID || list.Loops[0].Revisions != 1 {
		t.Fatalf("list: %d %s", response.Code, response.Body.String())
	}
}

func TestPublishingAnswers201ThenAStaleBaseAnswers409WithTheCurrentRevisionInTheEnvelope(t *testing.T) {
	t.Parallel()
	h := loopsHandler(&loopsGraph{workflowGraph: newWorkflowGraph()})
	created := createdLoop(t, h, "Chat")
	base := created.Revision.ID
	request := map[string]any{"baseRevision": base, "blueprint": blueprintFixture(t, "workflow-retry"), "note": "n"}
	var next workflow.Published
	response := loopCall(h, "POST", loopPath(created.Loop.ID, "/revisions"), request)
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &next) != nil || next.Loop.Current.ID != next.Revision.ID || len(next.Loop.History) != 2 {
		t.Fatalf("publish: %d %s", response.Code, response.Body.String())
	}
	stale := loopCall(h, "POST", loopPath(created.Loop.ID, "/revisions"), request)
	got := errorOf(t, stale)
	if stale.Code != http.StatusConflict || got.Error.Code != "revision_conflict" || got.Error.Details.Current != next.Revision.ID {
		t.Fatalf("stale: %d %s", stale.Code, stale.Body.String())
	}
}

func TestAnInvalidBlueprintAnswers422WithTheValidationResult(t *testing.T) {
	t.Parallel()
	h := loopsHandler(&loopsGraph{workflowGraph: newWorkflowGraph()})
	created := createdLoop(t, h, "Chat")
	old := blueprintFixture(t, "workflow-retry")
	old.Version = 1
	response := loopCall(h, "POST", loopPath(created.Loop.ID, "/revisions"), map[string]any{"baseRevision": created.Revision.ID, "blueprint": old})
	var validation workflow.Validation
	if response.Code != http.StatusUnprocessableEntity || json.Unmarshal(response.Body.Bytes(), &validation) != nil || validation.Valid || validation.Error == nil || validation.Error.Code != workflow.UnsupportedVersion {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
	response = loopCall(h, "POST", "/workflow/loops", map[string]any{"name": "Other", "blueprint": old})
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("create: %d %s", response.Code, response.Body.String())
	}
}

func TestAStoppedPublicationAnswers502WithTheIdsItLeftBehind(t *testing.T) {
	t.Parallel()
	g := &loopsGraph{workflowGraph: newWorkflowGraph()}
	h := loopsHandler(g)
	created := createdLoop(t, h, "Chat")
	g.failContent = true
	response := loopCall(h, "POST", loopPath(created.Loop.ID, "/revisions"), map[string]any{"baseRevision": created.Revision.ID, "blueprint": blueprintFixture(t, "workflow-retry")})
	got := errorOf(t, response)
	if response.Code != http.StatusBadGateway || got.Error.Code != "publication_incomplete" || len(got.Error.Details.Allocated) == 0 {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
}

func TestLoopNamesAndOperatorRevisionsAnswer409(t *testing.T) {
	t.Parallel()
	g := &loopsGraph{workflowGraph: newWorkflowGraph()}
	h := loopsHandler(g, 77)
	createdLoop(t, h, "Chat")
	response := loopCall(h, "POST", "/workflow/loops", map[string]any{"name": "Chat", "blueprint": blueprintFixture(t, "workflow-retry")})
	if response.Code != http.StatusConflict || errorOf(t, response).Error.Code != "loop_name_taken" {
		t.Fatalf("name: %d %s", response.Code, response.Body.String())
	}
	existing := publishedWorkflow(t, g.workflowGraph)
	root := g.nodes[existing.ProcessID]
	root.RootNodeID = 77
	g.nodes[existing.ProcessID] = root
	response = loopCall(h, "POST", "/workflow/loops", map[string]any{"name": "Adopt", "adopt": existing.ProcessID})
	if response.Code != http.StatusConflict || errorOf(t, response).Error.Code != "operator_managed" {
		t.Fatalf("operator: %d %s", response.Code, response.Body.String())
	}
}

func TestAdoptionPatchAndRollbackAnswerTheLoop(t *testing.T) {
	t.Parallel()
	g := &loopsGraph{workflowGraph: newWorkflowGraph()}
	h := loopsHandler(g)
	existing := publishedWorkflow(t, g.workflowGraph)
	var adopted workflow.Published
	response := loopCall(h, "POST", "/workflow/loops", map[string]any{"name": "Adopted", "adopt": existing.ProcessID})
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &adopted) != nil || adopted.Loop.Current.ID != existing.ProcessID || adopted.Members != nil {
		t.Fatalf("adopt: %d %s", response.Code, response.Body.String())
	}
	var view workflow.LoopView
	response = loopCall(h, "PATCH", loopPath(adopted.Loop.ID, ""), map[string]any{"name": "Renamed", "description": "x"})
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &view) != nil || view.Name != "Renamed" || view.Description != "x" {
		t.Fatalf("patch: %d %s", response.Code, response.Body.String())
	}
	var next workflow.Published
	response = loopCall(h, "POST", loopPath(adopted.Loop.ID, "/revisions"), map[string]any{"baseRevision": existing.ProcessID, "blueprint": blueprintFixture(t, "workflow-retry")})
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &next) != nil {
		t.Fatalf("publish: %d %s", response.Code, response.Body.String())
	}
	response = loopCall(h, "PUT", loopPath(adopted.Loop.ID, "/current"), map[string]any{"revisionId": existing.ProcessID, "baseRevision": next.Revision.ID})
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &view) != nil || view.Current.ID != existing.ProcessID {
		t.Fatalf("rollback: %d %s", response.Code, response.Body.String())
	}
	response = loopCall(h, "PUT", loopPath(adopted.Loop.ID, "/current"), map[string]any{"revisionId": 12345, "baseRevision": existing.ProcessID})
	if response.Code != http.StatusUnprocessableEntity || errorOf(t, response).Error.Code != "invalid_request" {
		t.Fatalf("foreign: %d %s", response.Code, response.Body.String())
	}
}

func TestMalformedLoopRequestsAnswer400AndMissingLoopsAnswer404(t *testing.T) {
	t.Parallel()
	g := &loopsGraph{workflowGraph: newWorkflowGraph()}
	h := loopsHandler(g)
	blueprint := blueprintFixture(t, "workflow-retry")
	cases := []struct {
		name, method, path string
		body               any
		status             int
		code               string
	}{
		{"create without a name", "POST", "/workflow/loops", map[string]any{"blueprint": blueprint}, 400, "invalid_request"},
		{"create with both", "POST", "/workflow/loops", map[string]any{"name": "x", "blueprint": blueprint, "adopt": 5}, 400, "invalid_request"},
		{"create with neither", "POST", "/workflow/loops", map[string]any{"name": "x"}, 400, "invalid_request"},
		{"create adopting zero", "POST", "/workflow/loops", map[string]any{"name": "x", "adopt": 0}, 400, "invalid_request"},
		{"create with an unknown field", "POST", "/workflow/loops", map[string]any{"name": "x", "adopt": 5, "extra": 1}, 400, "invalid_request"},
		{"create not json", "POST", "/workflow/loops", "nope", 400, "invalid_request"},
		{"patch nothing", "PATCH", "/workflow/loops/1", map[string]any{}, 400, "invalid_request"},
		{"patch a blank name", "PATCH", "/workflow/loops/1", map[string]any{"name": " "}, 400, "invalid_request"},
		{"publish without a base", "POST", "/workflow/loops/1/revisions", map[string]any{"blueprint": blueprint}, 400, "invalid_request"},
		{"current without a base", "PUT", "/workflow/loops/1/current", map[string]any{"revisionId": 3}, 400, "invalid_request"},
		{"current with a trailing document", "PUT", "/workflow/loops/1/current", `{"revisionId":3,"baseRevision":3} {}`, 400, "invalid_request"},
		{"loop id not a number", "GET", "/workflow/loops/x", "", 400, "invalid_request"},
		{"loop id zero", "PATCH", "/workflow/loops/0", map[string]any{"description": "d"}, 400, "invalid_request"},
		{"list count zero", "GET", "/workflow/loops?count=0", "", 400, "invalid_request"},
		{"list count over the page", "GET", "/workflow/loops?count=201", "", 400, "invalid_request"},
		{"list cursor negative", "GET", "/workflow/loops?continue=-1", "", 400, "invalid_request"},
		{"missing loop", "GET", "/workflow/loops/77", "", 404, "not_found"},
		{"publish to a missing loop", "POST", "/workflow/loops/77/revisions", map[string]any{"baseRevision": 3, "blueprint": blueprint}, 404, "not_found"},
		{"adopt a missing process", "POST", "/workflow/loops", map[string]any{"name": "x", "adopt": 77}, 404, "not_found"},
	}
	for _, c := range cases {
		response := loopCall(h, c.method, c.path, c.body)
		if response.Code != c.status || errorOf(t, response).Error.Code != c.code {
			t.Errorf("%s: %d %s", c.name, response.Code, response.Body.String())
		}
	}
}

func TestAGraphOutageWhileListingLoopsAnswers502(t *testing.T) {
	t.Parallel()
	g := &loopsGraph{workflowGraph: newWorkflowGraph(), failList: true}
	response := loopCall(loopsHandler(g), "GET", "/workflow/loops", "")
	if response.Code != http.StatusBadGateway || errorOf(t, response).Error.Code != "graph_unavailable" {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
}
