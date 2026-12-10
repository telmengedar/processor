package process

import (
	"context"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func TestNoAnswerRetryChargesTheSharedOperatorBudgetForEveryCall(t *testing.T) {
	for _, initial := range []int{14, 15} {
		g := &draftGraph{nodes: map[int64]loop.Anchor{}}
		b := Blueprint{Version: 2, Name: "retry budget", Entry: "judge", Inputs: map[string]Declaration{"task": {Type: "string"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}, Nodes: []DraftNode{
			{Symbol: "judge", Type: "process-step", Name: "judge", Body: Step{Version: 2, Key: "judge", Kind: "judgement", NoAnswerRetry: &RetryPolicy{Attempts: 1, Thinking: completion.NamedThinking("medium")}}},
			{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Answer"},
			{Symbol: "end", Type: "process-step", Name: "end", Body: Step{Version: 2, Key: "end", Kind: "return", Output: map[string]any{"answer": "done"}}},
		}, Edges: []DraftEdge{{From: "prompt", To: "judge", Role: "prompt"}, {From: "judge", To: "end", Default: true}}}
		p, err := Import(context.Background(), g, b)
		if err != nil {
			t.Fatal(err)
		}
		usage := &TaskUsage{ModelCalls: initial}
		scope := &taskScope{pin: Member{ID: p.ProcessID, SHA256: Hash(g.nodes[p.ProcessID].Content)}, operator: &Operator{}, budget: usage}
		calls := 0
		m := completionModel(func(context.Context, completion.Request) (completion.Result, error) {
			calls++
			result := completion.Result{FinishReason: "stop", Usage: &loop.Usage{InTokens: 2, OutTokens: 3}}
			if calls == 2 {
				result.Text = "answer"
			}
			return result, nil
		})
		r := (&Engine{Graph: g, Model: m, scope: scope}).Run(context.Background(), Request{ProcessID: p.ProcessID, Arguments: map[string]any{"task": "task"}})
		if calls != 16-initial || usage.ModelCalls != 16 || usage.InTokens != calls*2 || usage.OutTokens != calls*3 {
			t.Fatalf("initial=%d calls=%d usage=%+v response=%+v", initial, calls, usage, r)
		}
		if initial == 14 {
			if r.Error != nil || r.Status != "completed" {
				t.Fatalf("response=%+v", r)
			}
		} else if r.Error == nil || r.Error.Code != "task_budget" {
			t.Fatalf("response=%+v", r)
		}
	}
}
