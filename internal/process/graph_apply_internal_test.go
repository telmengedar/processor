package process

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
)

type graphApplyFake struct {
	calls  int
	status string
}

func (g *graphApplyFake) Node(context.Context, int64, loop.Filter) (loop.Anchor, bool, error) {
	return loop.Anchor{}, false, nil
}
func (g *graphApplyFake) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return nil, nil
}
func (g *graphApplyFake) FindNodes(context.Context, string, string) ([]loop.Anchor, error) {
	return nil, nil
}
func (g *graphApplyFake) Links(context.Context, int64) ([]Edge, error) { return nil, nil }
func (g *graphApplyFake) ApplyGraph(_ context.Context, s GraphWriteScope, p GraphPlan) GraphApplyReport {
	g.calls++
	return GraphApplyReport{Status: g.status, Affected: []GraphIdentity{{Root: s.Root, Type: p.Nodes[0].Type, Key: p.Nodes[0].Key}}}
}

func TestGraphApplyUnknownReceiptCannotConfirmOrReset(t *testing.T) {
	g := &graphApplyFake{status: "UNKNOWN"}
	engine := Engine{Graph: g}
	r := &transportRuntime{}
	tool := Tool{Builtin: "graphApply", GraphWrite: &GraphWriteScope{Root: 7, Types: []string{"fact"}}}
	args := map[string]any{"plan": map[string]any{"nodes": []any{map[string]any{"ref": "fact", "type": "fact", "key": "fact 1", "name": "fact 1", "content": "synthetic"}}}}
	result := engine.toolV2(context.Background(), tool, args, r, nil).(map[string]any)
	receipt, ok := result["value"].(*graphApplyReceipt)
	if !ok || result["ok"] != false || receipt.Status != "UNKNOWN" || !r.graphUnresolved || g.calls != 1 {
		t.Fatalf("%+v", result)
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	var wire GraphApplyReport
	if json.Unmarshal(raw, &wire) != nil || wire.Status != "UNKNOWN" || len(wire.Affected) != 1 || wire.Affected[0].Root != 7 || wire.Affected[0].Key != "fact 1" {
		t.Fatalf("%s", raw)
	}
	forged := map[string]any{"status": "COMPLETED", "affected": []any{}}
	copied, err := copyTransport(forged, new([]*receiptHandle))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := copied.(*graphApplyReceipt); ok {
		t.Fatal("forged receipt obtained authority")
	}
	g.status = "COMPLETED"
	blocked := engine.toolV2(context.Background(), tool, args, r, nil).(map[string]any)
	if blocked["ok"] != false || g.calls != 1 || !r.graphUnresolved {
		t.Fatalf("replayed unresolved write: %+v calls=%d", blocked, g.calls)
	}
}

func TestGraphApplyStrictPlan(t *testing.T) {
	g := &graphApplyFake{status: "COMPLETED"}
	engine := Engine{Graph: g}
	tool := Tool{Builtin: "graphApply", GraphWrite: &GraphWriteScope{Root: 7, Types: []string{"fact"}}}
	for _, plan := range []any{nil, map[string]any{"root": 8}, map[string]any{"nodes": []any{map[string]any{"ref": "a", "type": "other", "key": "a", "name": "a"}}}} {
		result := engine.toolV2(context.Background(), tool, map[string]any{"plan": plan}, &transportRuntime{}, nil).(map[string]any)
		if result["ok"] != false || g.calls != 0 {
			t.Fatalf("invalid plan reached writer: %+v", result)
		}
	}
}

func TestGraphApplyPlanConflictsBeforeWriter(t *testing.T) {
	scope := GraphWriteScope{Root: 7, Types: []string{"fact"}}
	base := func() GraphPlan {
		return GraphPlan{Nodes: []GraphNode{{Ref: "a", Type: "fact", Key: "a", Name: "a"}, {Ref: "b", Type: "fact", Key: "b", Name: "b"}}}
	}
	for _, mode := range []string{"duplicate", "foreignType", "self", "pair", "markerDelete", "unknownRef", "replacementSlot", "removedEnsure"} {
		t.Run(mode, func(t *testing.T) {
			p := base()
			edge := GraphEdge{Source: "a", Target: "b", Context: "about", LinkType: "Unidirectional"}
			switch mode {
			case "duplicate":
				p.Nodes[1].Key = "a"
			case "foreignType":
				p.Nodes[0].Type = "foreign"
			case "self":
				edge.Target = "a"
				p.EnsureEdges = []GraphEdge{edge}
			case "pair":
				p.EnsureEdges = []GraphEdge{edge, {Source: "b", Target: "a", Context: "other", LinkType: "Unidirectional"}}
			case "markerDelete":
				p.Markers = []GraphMarker{{Ref: "a", Content: "final"}}
				p.DeleteNodes = []GraphDeletion{{Ref: "a", IfNoOutgoingContext: "support"}}
			case "unknownRef":
				edge.Target = "missing"
				p.EnsureEdges = []GraphEdge{edge}
			case "replacementSlot":
				p.ReplaceEdges = []GraphReplacement{{Source: "a", Context: "about"}, {Source: "a", Context: "about"}}
			case "removedEnsure":
				p.EnsureEdges = []GraphEdge{edge}
				p.RemoveEdges = []GraphEdge{edge}
			}
			if p.Validate(scope) == nil {
				t.Fatalf("conflict accepted: %+v", p)
			}
		})
	}
	var p GraphPlan
	if decode(`{"replaceEdges":[{"source":"a","context":"about"}]}`, &p) == nil {
		t.Fatal("missing target silently cleared a relation")
	}
}

func TestGraphApplyGeneratedPublicationNeedsAuthority(t *testing.T) {
	operator, store, _ := operatorFixture(t, nil)
	b := generatedFixtureBlueprint()
	before := store.creates
	writer := Tool{Version: 2, Name: "writer", Description: "write", Builtin: "graphApply", Schema: unrestrictedObject()}
	operator.Profile.Catalogue = append(operator.Profile.Catalogue, writer)
	body := map[string]any{"version": 2, "name": "writer", "description": "write", "builtin": "graphApply", "schema": unrestrictedObject(), "graphWrite": map[string]any{"root": int64(2), "types": []string{"fact"}}}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "writer", Type: "process-tool", Name: "writer", Body: body})
	if err := Validate(context.Background(), b); err != nil {
		t.Fatalf("authored fixture invalid independently of authority: %v", err)
	}
	_, _, err := operator.admit(context.Background(), b)
	if err == nil || !strings.Contains(err.Error(), "authority") || store.creates != before {
		t.Fatalf("%v creates=%d", err, store.creates-before)
	}
}

func TestGraphApplyFailedDoesNotLatch(t *testing.T) {
	g := &graphApplyFake{status: "FAILED"}
	e := Engine{Graph: g}
	r := &transportRuntime{}
	tool := Tool{Builtin: "graphApply", GraphWrite: &GraphWriteScope{Root: 7, Types: []string{"fact"}}}
	args := map[string]any{"plan": map[string]any{"nodes": []any{map[string]any{"ref": "a", "type": "fact", "key": "a", "name": "a"}}}}
	e.toolV2(context.Background(), tool, args, r, nil)
	g.status = "COMPLETED"
	result := e.toolV2(context.Background(), tool, args, r, nil).(map[string]any)
	if r.graphUnresolved || g.calls != 2 || result["ok"] != true {
		t.Fatalf("%+v calls=%d", result, g.calls)
	}
}
