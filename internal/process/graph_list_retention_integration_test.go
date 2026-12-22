//go:build integration

package process

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func TestNativeListingRetainedAcrossJudgements(t *testing.T) {
	p := sandboxPython(t)
	budget := 262144
	g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Count: 10}}
	var expected []string
	for i := 0; i < 10; i++ {
		text := fmt.Sprintf("fact%d:", i) + strings.Repeat(string(rune('a'+i)), 4000)
		expected = append(expected, text)
		g.result.Nodes = append(g.result.Nodes, GraphListNode{ID: int64(i + 1), Type: "fact", Content: text})
	}
	before, _ := json.Marshal(g.result)
	if len(before) <= MaxContextBytes {
		t.Fatal("fixture too small")
	}
	b := budgetForwardBlueprint(&budget, "", false)
	b.Nodes = b.Nodes[:3]
	b.Edges = b.Edges[:1]
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Judge this bounded chunk."})
	previous := "list"
	for i := 0; i < 2; i++ {
		key := fmt.Sprintf("judge%d", i)
		code := key + "code"
		b.Nodes = append(b.Nodes, DraftNode{Symbol: key, Type: "process-step", Name: key, Body: Step{Version: 2, Key: key, Kind: "judgement", Input: map[string]any{"listing": budgetBinding("transport", "listing")}, Exports: map[string]any{"listing": budgetBinding("transport", "listing")}}}, DraftNode{Symbol: code, Type: "process-step-code", Name: code, Body: fmt.Sprintf("def execute(c):\n listing=c.pop('listing')\n c['chunk']=[n.content for n in listing.nodes[%d:%d]]\n return {'mode':'continue'}\ndef traversal(c): return None", i*5, (i+1)*5)})
		b.Edges = append(b.Edges, DraftEdge{From: previous, To: key, Default: true}, DraftEdge{From: code, To: key, Role: "code"}, DraftEdge{From: "prompt", To: key, Role: "prompt"})
		previous = key
	}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"summary": budgetBinding("transport", "listing")}}})
	b.Edges = append(b.Edges, DraftEdge{From: previous, To: "done", Default: true})
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	calls := 0
	model := completionModel(func(_ context.Context, req completion.Request) (completion.Result, error) {
		calls++
		wire, _ := json.Marshal(req.Messages)
		var data struct {
			Input struct {
				Chunk []string `json:"chunk"`
			} `json:"input"`
		}
		if err := json.Unmarshal([]byte(req.Messages[1].Content), &data); err != nil {
			t.Fatal(err)
		}
		if len(data.Input.Chunk) != 5 || len(wire) > MaxContextBytes || strings.Contains(string(wire), "listing") {
			t.Fatalf("unexpected model data bytes=%d", len(wire))
		}
		seen = append(seen, data.Input.Chunk...)
		t.Logf("chunk=%d serializedMessages=%d", calls, len(wire))
		return completion.Result{Text: "ok"}, nil
	})
	snapshot, err := Load(context.Background(), g, Request{ProcessID: pub.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	scope := &taskScope{pin: Member{ID: pub.ProcessID, SHA256: snapshot.Hash}, budget: &TaskUsage{}, operator: &Operator{}}
	response := (&Engine{Graph: g, Python: p, Model: model, scope: scope}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	after, _ := json.Marshal(response.Output["summary"])
	var a, z any
	_ = json.Unmarshal(before, &a)
	_ = json.Unmarshal(after, &z)
	if response.Error != nil || response.Status != "completed" || calls != 2 || g.reads != 1 || !reflect.DeepEqual(seen, expected) || !reflect.DeepEqual(a, z) {
		t.Fatalf("response=%+v calls=%d reads=%d coverage=%t retained=%t", response, calls, g.reads, reflect.DeepEqual(seen, expected), reflect.DeepEqual(a, z))
	}
	skeleton, err := retainedModelBytes(map[string]any{"listing": &graphListPayload{data: jsonValue(g.result), origin: &graphListOrigin{budget: budget}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("retainedListing=%d retainedSkeleton=%d", len(before), skeleton)
}
