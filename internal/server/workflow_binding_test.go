package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

const sharedRoot = 5

func rootedBlueprint(t *testing.T) process.Blueprint {
	t.Helper()
	b := blueprintFixture(t, "workflow-retry")
	b.Nodes = append(b.Nodes,
		process.DraftNode{Symbol: "data_root", Type: "memory-root", Name: "Neutral memory", Body: "neutral memory"},
		process.DraftNode{Symbol: "writer", Type: "process-tool", Name: "writer", Body: map[string]any{"version": 2, "name": "graphApply", "description": "Apply a neutral plan.", "builtin": "graphApply", "schema": map[string]any{"type": "object", "additionalProperties": true}, "graphWrite": map[string]any{"root": map[string]any{"nodeRef": "data_root"}, "types": []string{"fact"}}}},
	)
	return b
}

func graphWithSharedRoot() *loopsGraph {
	g := &loopsGraph{workflowGraph: newWorkflowGraph()}
	g.nodes[sharedRoot] = loop.Anchor{ID: sharedRoot, Type: "memory-root", Name: "Neutral memory", Content: "neutral memory"}
	return g
}

func publishedOver(t *testing.T, h http.Handler, path string, body any) workflow.Published {
	t.Helper()
	response := loopCall(h, "POST", path, body)
	var published workflow.Published
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &published) != nil || published.Revision == nil {
		t.Fatalf("publish %s: %d %s", path, response.Code, response.Body.String())
	}
	return published
}

func requireSharedRoot(t *testing.T, g *loopsGraph, published workflow.Published) {
	t.Helper()
	if published.Members["data_root"] != sharedRoot {
		t.Fatalf("data_root answered %d, want %d", published.Members["data_root"], sharedRoot)
	}
	var tool struct{ GraphWrite struct{ Root int64 } }
	if err := json.Unmarshal([]byte(g.nodes[published.Members["writer"]].Content), &tool); err != nil || tool.GraphWrite.Root != sharedRoot {
		t.Fatalf("the stored tool writes under %d: %v", tool.GraphWrite.Root, err)
	}
	roots := 0
	for _, n := range g.nodes {
		if n.Type == "memory-root" {
			roots++
		}
	}
	if roots != 1 {
		t.Fatalf("%d memory roots in the graph", roots)
	}
}

func TestTwoLoopsPublishedWithoutABindingGetTheirOwnMemberNodes(t *testing.T) {
	t.Parallel()
	g := graphWithSharedRoot()
	h := loopsHandler(g)
	first := publishedOver(t, h, "/workflow/loops", map[string]any{"name": "First", "blueprint": rootedBlueprint(t)})
	second := publishedOver(t, h, "/workflow/loops", map[string]any{"name": "Second", "blueprint": rootedBlueprint(t)})
	a, b := first.Members["data_root"], second.Members["data_root"]
	if a == b || a == sharedRoot || b == sharedRoot || g.nodes[a].Type != "memory-root" || g.nodes[b].Type != "memory-root" {
		t.Fatalf("member nodes %d and %d", a, b)
	}
}

func TestALoopPublishedWithABindingUsesTheExistingNode(t *testing.T) {
	t.Parallel()
	g := graphWithSharedRoot()
	h := loopsHandler(g)
	before := g.nodes[sharedRoot]
	for _, name := range []string{"First", "Second"} {
		created := publishedOver(t, h, "/workflow/loops", map[string]any{"name": name, "blueprint": rootedBlueprint(t), "binding": map[string]any{"symbol": "data_root", "id": sharedRoot}})
		requireSharedRoot(t, g, created)
		if created.Loop.Integrity.Status != "loadable" {
			t.Fatalf("%s: %+v", name, created.Loop.Integrity)
		}
	}
	if g.nodes[sharedRoot] != before {
		t.Fatalf("the bound node changed: %+v", g.nodes[sharedRoot])
	}
}

func TestARevisionPublishedWithABindingUsesTheExistingNode(t *testing.T) {
	t.Parallel()
	g := graphWithSharedRoot()
	h := loopsHandler(g)
	created := publishedOver(t, h, "/workflow/loops", map[string]any{"name": "Chat", "blueprint": rootedBlueprint(t), "binding": map[string]any{"symbol": "data_root", "id": sharedRoot}})
	before := g.nodes[sharedRoot]
	published := publishedOver(t, h, loopPath(created.Loop.ID, "/revisions"), map[string]any{"baseRevision": created.Revision.ID, "blueprint": rootedBlueprint(t), "binding": map[string]any{"symbol": "data_root", "id": sharedRoot}})
	requireSharedRoot(t, g, published)
	if published.Loop.Current.ID == created.Revision.ID || g.nodes[sharedRoot] != before {
		t.Fatalf("current %d, bound node %+v", published.Loop.Current.ID, g.nodes[sharedRoot])
	}
}

func TestALoopPublishedWithABindingOnAToolUsesTheExistingNode(t *testing.T) {
	t.Parallel()
	g := graphWithSharedRoot()
	h := loopsHandler(g)
	b := rootedBlueprint(t)
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "reader", Type: "process-tool", Name: "reader", Body: map[string]any{"version": 2, "name": "read_node", "description": "Read a neutral node.", "builtin": "read_node", "schema": map[string]any{"type": "object"}}})
	first := publishedOver(t, h, "/workflow/loops", map[string]any{"name": "First", "blueprint": b})
	stored := g.nodes[first.Members["reader"]]
	second := publishedOver(t, h, "/workflow/loops", map[string]any{"name": "Second", "blueprint": b, "binding": map[string]any{"symbol": "reader", "id": stored.ID}})
	if stored.Content == "" || second.Members["reader"] != stored.ID || g.nodes[stored.ID] != stored || second.Loop.Integrity.Status != "loadable" {
		t.Fatalf("reader %d, want %d holding %q: %+v", second.Members["reader"], stored.ID, stored.Content, second.Loop.Integrity)
	}
}

func TestARefusedBindingWritesNothing(t *testing.T) {
	t.Parallel()
	const (
		malformed  = "expected a binding with a symbol and a positive id, only beside a blueprint"
		mismatch   = "existing member binding does not match the reviewed artifact"
		unpinnable = "existing member pin is unavailable or changed"
	)
	binding := func(symbol string, id int64) map[string]any { return map[string]any{"symbol": symbol, "id": id} }
	cases := map[string]struct {
		binding any
		arrange func(*loopsGraph)
		status  int
		code    string
		message string
	}{
		"empty binding": {binding: map[string]any{}, status: 400, code: "invalid_request", message: malformed},
		"no symbol":     {binding: map[string]any{"id": sharedRoot}, status: 400, code: "invalid_request", message: malformed},
		"no id":         {binding: map[string]any{"symbol": "data_root"}, status: 400, code: "invalid_request", message: malformed},
		"negative id":   {binding: binding("data_root", -1), status: 400, code: "invalid_request", message: malformed},
		"undeclared":    {binding: binding("missing", sharedRoot), status: 422, code: "invalid_request", message: mismatch},
		"not a symbol":  {binding: binding("no symbol", sharedRoot), status: 422, code: "invalid_request", message: mismatch},
		"member with edges": {binding: binding("pass_code", sharedRoot), arrange: func(g *loopsGraph) {
			for _, n := range rootedBlueprint(t).Nodes {
				if n.Symbol == "pass_code" {
					g.nodes[sharedRoot] = loop.Anchor{ID: sharedRoot, Type: n.Type, Name: n.Name, Content: n.Body.(string)}
				}
			}
		}, status: 422, code: "invalid_request", message: mismatch},
		"missing node": {binding: binding("data_root", 6), status: 422, code: "invalid_request", message: unpinnable},
		"different type": {binding: binding("data_root", sharedRoot), arrange: func(g *loopsGraph) {
			n := g.nodes[sharedRoot]
			n.Type = "knowledge"
			g.nodes[sharedRoot] = n
		}, status: 422, code: "invalid_request", message: unpinnable},
		"different name": {binding: binding("data_root", sharedRoot), arrange: func(g *loopsGraph) {
			n := g.nodes[sharedRoot]
			n.Name = "Other memory"
			g.nodes[sharedRoot] = n
		}, status: 422, code: "invalid_request", message: unpinnable},
		"different content": {binding: binding("data_root", sharedRoot), arrange: func(g *loopsGraph) {
			n := g.nodes[sharedRoot]
			n.Content = "other memory"
			g.nodes[sharedRoot] = n
		}, status: 422, code: "invalid_request", message: unpinnable},
		"graph unreachable": {binding: binding("data_root", sharedRoot), arrange: func(g *loopsGraph) { g.failOn = sharedRoot }, status: 502, code: "graph_unavailable", message: "the graph could not be read"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			g := graphWithSharedRoot()
			h := loopsHandler(g)
			existing := publishedOver(t, h, "/workflow/loops", map[string]any{"name": "Chat", "blueprint": rootedBlueprint(t)})
			if c.arrange != nil {
				c.arrange(g)
			}
			nodes, edges := maps.Clone(g.nodes), slices.Clone(g.edges)
			for path, body := range map[string]map[string]any{
				"/workflow/loops":                        {"name": "Other", "blueprint": rootedBlueprint(t), "binding": c.binding},
				loopPath(existing.Loop.ID, "/revisions"): {"baseRevision": existing.Revision.ID, "blueprint": rootedBlueprint(t), "binding": c.binding},
			} {
				response := loopCall(h, "POST", path, body)
				answer := errorOf(t, response).Error
				if response.Code != c.status || answer.Code != c.code || answer.Message != c.message || len(answer.Details.Allocated) != 0 {
					t.Errorf("%s: %d %s", path, response.Code, response.Body.String())
				}
				if !maps.Equal(g.nodes, nodes) || !slices.Equal(g.edges, edges) {
					t.Errorf("%s: the graph changed", path)
				}
			}
		})
	}
}

func TestABindingTogetherWithAdoptIsRefused(t *testing.T) {
	t.Parallel()
	g := graphWithSharedRoot()
	h := loopsHandler(g)
	revision, err := process.Import(t.Context(), g, rootedBlueprint(t))
	if err != nil {
		t.Fatal(err)
	}
	nodes := maps.Clone(g.nodes)
	request := map[string]any{"name": "Adopted", "adopt": revision.ProcessID, "binding": map[string]any{"symbol": "data_root", "id": sharedRoot}}
	response := loopCall(h, "POST", "/workflow/loops", request)
	if response.Code != http.StatusBadRequest || errorOf(t, response).Error.Code != "invalid_request" || !maps.Equal(g.nodes, nodes) {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
	delete(request, "binding")
	if response := loopCall(h, "POST", "/workflow/loops", request); response.Code != http.StatusCreated {
		t.Fatalf("the adoption alone: %d %s", response.Code, response.Body.String())
	}
}
