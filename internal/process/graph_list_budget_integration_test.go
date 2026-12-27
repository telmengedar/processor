//go:build integration

package process

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func TestGraphListAuthoredBudgetReachesDeterministicConsumer(t *testing.T) {
	p := sandboxPython(t)
	budget := 256 << 10
	g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{}, Count: 10}}
	text := ""
	for i := 0; i < 10; i++ {
		content := strings.Repeat("x", 10000)
		g.result.Nodes = append(g.result.Nodes, GraphListNode{ID: int64(i + 1), Type: "fact", Name: "row", Content: content})
		text += content
	}
	g.result.Nodes[9].Name = "final row"
	serialized, err := json.Marshal(g.result)
	if err != nil {
		t.Fatal(err)
	}
	if len(serialized) <= boundaryBytes || len(serialized) >= budget {
		t.Fatal("fixture did not exceed ordinary budget within authored allowance")
	}
	t.Logf("compactResultBytes=%d authoredResultBytes=%d boundaryBytes=%d count=%d", len(serialized), budget, boundaryBytes, g.result.Count)
	pub, err := Import(context.Background(), g, budgetBlueprint(&budget))
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	model := completionModel(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{}, nil
	})
	result := (&Engine{Graph: g, Python: p, Model: model}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	raw, _ := json.Marshal(result.Output)
	var output struct {
		Summary struct {
			Count int    `json:"count"`
			Hash  string `json:"hash"`
			Last  string `json:"last"`
		} `json:"summary"`
	}
	_ = json.Unmarshal(raw, &output)
	if result.Status != "completed" || result.Error != nil || output.Summary.Count != 10 || output.Summary.Hash != Hash(text) || output.Summary.Last != "final row" || calls != 0 || g.reads != 1 {
		t.Fatalf("pipeline %+v output=%s calls=%d reads=%d", result, raw, calls, g.reads)
	}
}

func TestGraphListPayloadForgeryAndScriptCopy(t *testing.T) {
	p := sandboxPython(t)
	budget := 262144
	for _, mode := range []string{"ordinary argument", "script copy"} {
		t.Run(mode, func(t *testing.T) {
			g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 40000)}}, Count: 1}}
			b := budgetBlueprint(&budget)
			if mode == "script copy" {
				b.Nodes[4].Body = "def execute(c):\n listing=c.pop('listing')\n return {'mode':'result','value':listing}\ndef traversal(c): return None"
			} else {
				b.Inputs["forged"] = Declaration{Type: "object"}
				step := b.Nodes[2].Body.(Step)
				step.Exports = map[string]any{"listing": budgetBinding("argument", "forged")}
				b.Nodes[2].Body = step
			}
			pub, err := Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			args := map[string]any{"query": map[string]any{"type": "fact"}}
			if mode == "ordinary argument" {
				args["forged"] = map[string]any{"data": jsonValue(g.result), "origin": "listing", "budget": budget}
			}
			response := (&Engine{Graph: g, Python: p, ContextBytes: boundaryBytes}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: args})
			if response.Status == "completed" || response.Error == nil || response.Error.Code != "transport_bound" || response.Output != nil {
				t.Fatalf("unissued JSON gained budget %+v", response)
			}
		})
	}
}
