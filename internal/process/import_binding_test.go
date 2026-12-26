package process

import (
	"context"
	"errors"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
)

type bindingGraph struct {
	*draftGraph
	allocations int
	boundWrites int
	commits     int
	reads       int
	drift       bool
	uncertain   bool
	uncertainAt int
}

func (g *bindingGraph) CreateProcessNode(ctx context.Context, kind, name string) (int64, error) {
	g.allocations++
	id, err := g.draftGraph.CreateProcessNode(ctx, kind, name)
	if g.uncertain && (g.uncertainAt == 0 || g.allocations == g.uncertainAt) {
		return id, errors.New("lost allocation receipt")
	}
	return id, err
}
func (g *bindingGraph) SetProcessContent(ctx context.Context, id int64, body string) error {
	if id == 99 {
		g.boundWrites++
	}
	if g.nodes[id].Type == "process" {
		g.commits++
	}
	return g.draftGraph.SetProcessContent(ctx, id, body)
}
func (g *bindingGraph) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	return g.SetProcessContent(ctx, id, body)
}
func (g *bindingGraph) Node(ctx context.Context, id int64, f loop.Filter) (loop.Anchor, bool, error) {
	n, found, err := g.draftGraph.Node(ctx, id, f)
	if id == 99 {
		g.reads++
		if g.drift && g.reads > 1 {
			n.Content += " changed"
		}
	}
	return n, found, err
}
func bindingFixture() (*bindingGraph, Blueprint, ExistingMember) {
	root := loop.Anchor{ID: 99, Type: "memory-root", Name: "Neutral memory", Content: "immutable neutral data"}
	b := Blueprint{Version: 2, Name: "Neutral process", Entry: "done", Inputs: map[string]Declaration{"request": {Type: "object"}}, Outputs: map[string]Declaration{"reply": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: "memory", Type: root.Type, Name: root.Name, Body: root.Content},
		{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"reply": "neutral"}}},
	}}
	return &bindingGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{99: root}}}, b, ExistingMember{Symbol: "memory", ID: 99, SHA256: Hash(root.Content)}
}

func TestExistingMemberReuse(t *testing.T) {
	ctx := context.Background()
	g, b, binding := bindingFixture()
	for _, name := range []string{"Neutral setup", "Unrelated calculation"} {
		b.Name = name
		publication, err := Import(ctx, g, b, binding)
		if err != nil {
			t.Fatal(err)
		}
		if publication.Members["memory"] != 99 || publication.Hold || g.boundWrites != 0 {
			t.Fatal("existing immutable member was not reused", publication)
		}
		snapshot, err := Load(ctx, g, Request{ProcessID: publication.ProcessID})
		if err != nil || snapshot.Hashes[99] != binding.SHA256 {
			t.Fatal("bound definition not loadable", err)
		}
	}
	if g.allocations != 4 || g.commits != 2 || len(g.edges) != 0 || g.reads < 4 {
		t.Fatal("publication touched bound identity or skipped rechecks")
	}
}

func TestExistingMemberRejectsBeforeAllocation(t *testing.T) {
	tests := map[string]func(*bindingGraph, *Blueprint, *[]ExistingMember){
		"wrong-id":       func(_ *bindingGraph, _ *Blueprint, b *[]ExistingMember) { (*b)[0].ID = 100 },
		"nonpositive-id": func(_ *bindingGraph, _ *Blueprint, b *[]ExistingMember) { (*b)[0].ID = 0 },
		"wrong-hash":     func(_ *bindingGraph, _ *Blueprint, b *[]ExistingMember) { (*b)[0].SHA256 = Hash("wrong") },
		"wrong-type": func(g *bindingGraph, _ *Blueprint, _ *[]ExistingMember) {
			n := g.nodes[99]
			n.Type = "knowledge"
			g.nodes[99] = n
		},
		"wrong-name": func(g *bindingGraph, _ *Blueprint, _ *[]ExistingMember) {
			n := g.nodes[99]
			n.Name = "other"
			g.nodes[99] = n
		},
		"wrong-body": func(g *bindingGraph, _ *Blueprint, _ *[]ExistingMember) {
			n := g.nodes[99]
			n.Content = "other"
			g.nodes[99] = n
		},
		"artifact-body":     func(_ *bindingGraph, b *Blueprint, _ *[]ExistingMember) { b.Nodes[0].Body = "different artifact" },
		"undeclared":        func(_ *bindingGraph, _ *Blueprint, b *[]ExistingMember) { (*b)[0].Symbol = "missing" },
		"duplicate-binding": func(_ *bindingGraph, _ *Blueprint, b *[]ExistingMember) { *b = append(*b, (*b)[0]) },
		"duplicate-symbol":  func(_ *bindingGraph, b *Blueprint, _ *[]ExistingMember) { b.Nodes = append(b.Nodes, b.Nodes[0]) },
		"forbidden-link": func(_ *bindingGraph, b *Blueprint, _ *[]ExistingMember) {
			b.Edges = []DraftEdge{{From: "memory", To: "done", Default: true}}
		},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			g, b, binding := bindingFixture()
			bindings := []ExistingMember{binding}
			change(g, &b, &bindings)
			if _, err := Import(context.Background(), g, b, bindings...); err == nil {
				t.Fatal("invalid binding accepted")
			}
			if g.allocations != 0 || g.boundWrites != 0 || g.commits != 0 || len(g.edges) != 0 {
				t.Fatal("rejection occurred after mutation")
			}
		})
	}
}

func TestExistingMemberForbidsOtherwiseValidReferenceEdge(t *testing.T) {
	g, b, binding := bindingFixture()
	n := g.nodes[99]
	n.Type = "process-prompt-template"
	g.nodes[99] = n
	b.Nodes[0].Type = n.Type
	b.Nodes[1].Body = Step{Version: 2, Key: "done", Kind: "judgement", Exports: map[string]any{"reply": map[string]any{"source": "result", "path": "reply"}}}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"reply": map[string]any{"source": "transport", "path": "reply"}}}})
	b.Edges = []DraftEdge{{From: "memory", To: "done", Role: "prompt"}, {From: "done", To: "finish", Default: true}}
	if err := Validate(context.Background(), b); err != nil {
		t.Fatal("edge fixture must be independently valid", err)
	}
	if _, err := Import(context.Background(), g, b, binding); err == nil || g.allocations != 0 || len(g.edges) != 0 {
		t.Fatal("binding allowed link mutation", err)
	}
}

func TestExistingMemberDriftAndUncertainAllocationHold(t *testing.T) {
	for _, uncertain := range []bool{false, true} {
		t.Run(map[bool]string{false: "drift", true: "lost-allocation"}[uncertain], func(t *testing.T) {
			g, b, binding := bindingFixture()
			g.drift = !uncertain
			g.uncertain = uncertain
			p, err := Import(context.Background(), g, b, binding)
			if err == nil || !p.Hold || p.UncertainAllocation != uncertain || p.ProcessID <= 0 || g.allocations == 0 {
				t.Fatal("partial result was not held", p, err)
			}
			if g.boundWrites != 0 || g.commits != 0 {
				t.Fatal("drift committed a root or mutated existing member")
			}
		})
	}
}

func TestExistingMemberUnboundCompatibility(t *testing.T) {
	g, b, _ := bindingFixture()
	p, err := Import(context.Background(), g, b)
	if err != nil || p.Hold || p.Members["memory"] == 99 || g.allocations != 3 {
		t.Fatal("unbound allocation changed", p, err)
	}
}

func TestExistingMemberLostMemberAllocationRetainsPartialIDs(t *testing.T) {
	g, b, binding := bindingFixture()
	g.uncertain = true
	g.uncertainAt = 2
	p, err := Import(context.Background(), g, b, binding)
	if err == nil || !p.Hold || !p.UncertainAllocation || p.ProcessID <= 0 || p.Members["memory"] != 99 || p.Members["done"] <= 0 || g.allocations != 2 || g.commits != 0 {
		t.Fatal("partial allocated identities lost or allocation retried", p, err)
	}
}

func TestDeclaredContentIsWhatPublishingStoresForDataStepAndToolMembers(t *testing.T) {
	g, b, _ := bindingFixture()
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "reader", Type: "process-tool", Name: "reader", Body: Tool{Version: 2, Name: "read_node", Description: "Read a neutral node.", Builtin: "read_node", Schema: Schema{Type: "object"}}})
	published, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range b.Nodes {
		content, declared := DeclaredContent(b, member)
		if stored := g.nodes[published.Members[member.Symbol]].Content; !declared || content != stored {
			t.Fatalf("%s: %q declared %v, stored %q", member.Symbol, content, declared, stored)
		}
	}
}
