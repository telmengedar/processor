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

func TestFeedbackLargeListingCompactStateAndNativeForward(t *testing.T) {
	python := sandboxPython(t)
	budget := 1 << 20
	g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{}, Count: 400}}
	for i := 0; i < 400; i++ {
		g.result.Nodes = append(g.result.Nodes, GraphListNode{ID: int64(i + 1), Type: "fact", Name: fmt.Sprintf("Fact Job %d | demand | skills: synthetic", i), Content: strings.Repeat("x", 550)})
	}
	raw, _ := json.Marshal(g.result)
	if len(raw) <= 64<<10 || len(raw) > budget {
		t.Fatal("wrong capacity fixture")
	}
	b := budgetBlueprint(&budget)
	b.Nodes[1].Body.(map[string]any)["graphRead"].(map[string]any)["maxNodes"] = 5000
	step := b.Nodes[3].Body.(Step)
	step.Exports = map[string]any{"summary": budgetBinding("local", "result"), "original": budgetBinding("transport", "listing")}
	b.Nodes[3].Body = step
	b.Nodes[4].Body = "def execute(c):\n rows=c.pop('listing')\n return {'mode':'result','value':{'count':rows.count,'last':rows.nodes[-1].id,'worksetBytes':len(__import__('json').dumps([{'id':n.id,'key':n.name} for n in rows.nodes],separators=(',',':')).encode()),'modelProjectionBytes':len(__import__('json').dumps([n.content for n in rows.nodes],separators=(',',':')).encode())}}\ndef traversal(c): return None"
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"summary": budgetBinding("transport", "summary"), "original": budgetBinding("transport", "original")}}})
	b.Outputs["original"] = Declaration{Type: "object"}
	b.Edges = append(b.Edges, DraftEdge{From: "consume", To: "done", Default: true})
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	response := (&Engine{Graph: g, Python: python}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	if response.Status != "completed" || response.Error != nil {
		t.Fatalf("pipeline %+v", response)
	}
	if !reflect.DeepEqual(jsonValue(response.Output["original"]), jsonValue(g.result)) {
		t.Fatal("original native listing changed")
	}
	summary := jsonValue(response.Output["summary"]).(map[string]any)
	if fmt.Sprint(summary["count"]) != "400" || fmt.Sprint(summary["last"]) != "400" {
		t.Fatal(summary)
	}
	t.Logf("listingRows=400 compactResultBytes=%d authoredBudget=%d summary=%v", len(raw), budget, summary)
}

func TestFeedbackLargeScopeProjectionKeepsExistingBounds(t *testing.T) {
	python := sandboxPython(t)
	for _, count := range []int{60, 400} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			budget := 1 << 20
			g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{}, Count: count}}
			for i := 0; i < count; i++ {
				g.result.Nodes = append(g.result.Nodes, GraphListNode{ID: int64(i + 1), Type: "fact", Content: strings.Repeat("x", 550)})
			}
			b := budgetBlueprint(&budget)
			b.Nodes[1].Body.(map[string]any)["graphRead"].(map[string]any)["maxNodes"] = 5000
			b.Nodes[4].Body = "def execute(c):\n rows=c.pop('listing')\n return {'mode':'result','value':{'facts':[n.content for n in rows.nodes]}}\ndef traversal(c): return None"
			pub, err := Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			response := (&Engine{Graph: g, Python: python}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
			want := "transport_bound"
			if count == 400 {
				want = "script_output_bound"
			}
			if response.Status == "completed" || response.Error == nil || response.Error.Code != want || len(response.Output) != 0 {
				t.Fatalf("projection count=%d response=%+v", count, response)
			}
			raw, _ := json.Marshal(g.result)
			t.Logf("rows=%d listingBytes=%d projectionFailure=%s noPartial=true", count, len(raw), want)
		})
	}
}

func TestFeedbackLargeCustomerProjectionRefusedBeforeModel(t *testing.T) {
	budget := 1 << 20
	contents := []string{}
	for i := 0; i < 400; i++ {
		contents = append(contents, strings.Repeat("x", 550))
	}
	projection, err := json.Marshal(contents)
	if err != nil {
		t.Fatal(err)
	}
	if len(projection) != 221201 {
		t.Fatal(len(projection))
	}
	g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: string(projection)}}, Count: 1}}
	b := budgetForwardBlueprint(&budget, "", false)
	b.Nodes[1].Body.(map[string]any)["graphRead"].(map[string]any)["maxNodes"] = 5000
	step := b.Nodes[2].Body.(Step)
	step.Exports = map[string]any{"listing": budgetBinding("result", "value")}
	b.Nodes[2].Body = step
	b.Nodes[3].Body = Step{Version: 2, Key: "consume", Kind: "judgement", Input: map[string]any{"facts": budgetBinding("transport", "listing")}}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Synthetic scope {{context.input.facts}}"}, DraftNode{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"summary": map[string]any{"done": true}}}})
	b.Edges = append(b.Edges, DraftEdge{From: "prompt", To: "consume", Role: "prompt"}, DraftEdge{From: "consume", To: "done", Default: true})
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	model := completionModel(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{}, nil
	})
	response := (&Engine{Graph: g, Model: model}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	if response.Error == nil || response.Error.Code != "context_bound" || calls != 0 || response.Output != nil || g.reads != 1 {
		t.Fatalf("projection reached model %+v calls=%d", response, calls)
	}
	t.Logf("projectionBytes=%d contextBytes=%d failure=%s fakeModelCalls=%d", len(projection), MaxContextBytes, response.Error.Code, calls)
}
