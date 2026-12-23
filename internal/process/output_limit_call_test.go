package process

import (
	"context"
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func boundedChain(limit int, retry *RetryPolicy) Blueprint {
	step := Step{Version: 2, Key: "first", Kind: "judgement", NoAnswerRetry: retry}
	if limit > 0 {
		step.MaxOutputTokens = &limit
	}
	return Blueprint{Version: 2, Name: "bounded chain", Entry: "first", Inputs: map[string]Declaration{"task": {Type: "string"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: "first", Type: "process-step", Name: "first", Body: step},
		{Symbol: "second", Type: "process-step", Name: "second", Body: Step{Version: 2, Key: "second", Kind: "judgement"}},
		{Symbol: "first_prompt", Type: "process-prompt-template", Name: "first_prompt", Body: "Answer"},
		{Symbol: "second_prompt", Type: "process-prompt-template", Name: "second_prompt", Body: "Answer again"},
		{Symbol: "end", Type: "process-step", Name: "end", Body: Step{Version: 2, Key: "end", Kind: "return", Output: map[string]any{"answer": "done"}}},
	}, Edges: []DraftEdge{{From: "first_prompt", To: "first", Role: "prompt"}, {From: "second_prompt", To: "second", Role: "prompt"}, {From: "first", To: "second", Default: true}, {From: "second", To: "end", Default: true}}}
}

func runBounded(t *testing.T, b Blueprint, wrap func(completion.Model) completion.Model, replies ...completion.Result) ([]completion.Request, *TaskUsage, Response) {
	t.Helper()
	g := &draftGraph{nodes: map[int64]loop.Anchor{}}
	p, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	var sent []completion.Request
	var model completion.Model = completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
		sent = append(sent, r)
		reply := completion.Result{Text: "answer", FinishReason: "stop"}
		if len(replies) >= len(sent) {
			reply = replies[len(sent)-1]
		}
		reply.Usage = &loop.Usage{InTokens: 2, OutTokens: 3}
		return reply, nil
	})
	usage := &TaskUsage{}
	scope := &taskScope{pin: Member{ID: p.ProcessID, SHA256: Hash(g.nodes[p.ProcessID].Content)}, operator: &Operator{}, budget: usage}
	response := (&Engine{Graph: g, Model: wrap(model), scope: scope}).Run(context.Background(), Request{ProcessID: p.ProcessID, Arguments: map[string]any{"task": "task"}})
	return sent, usage, response
}

func unwrapped(m completion.Model) completion.Model { return m }

func limitsOf(sent []completion.Request) []int {
	limits := []int{}
	for _, r := range sent {
		limits = append(limits, r.MaxTokens)
	}
	return limits
}

func TestDeclaredOutputLimitReachesEveryCallOfTheStep(t *testing.T) {
	t.Parallel()
	temperature := 0.3
	for _, tc := range []struct {
		name  string
		limit int
		wrap  func(completion.Model) completion.Model
		want  []int
	}{
		{"declared", 700, unwrapped, []int{700, 700, 700, 0}},
		{"through a task model", 700, func(m completion.Model) completion.Model {
			return taskModel{Model: m, profile: OperatorProfile{Thinking: completion.NamedThinking("medium")}}
		}, []int{700, 700, 700, 0}},
		{"not declared", 0, unwrapped, []int{0, 0, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			empty := completion.Result{FinishReason: "stop"}
			sent, _, r := runBounded(t, boundedChain(tc.limit, &RetryPolicy{Attempts: 2, Temperature: &temperature}), tc.wrap, empty, empty)
			if r.Status != "completed" || !slices.Equal(limitsOf(sent), tc.want) {
				t.Fatalf("limits %v want %v: %+v", limitsOf(sent), tc.want, r)
			}
		})
	}
}

func TestOutputLimitIsRepeatedByTheRetryPolicy(t *testing.T) {
	t.Parallel()
	temperature := 0.3
	cut := completion.Result{FinishReason: "length"}
	for _, tc := range []struct {
		name     string
		retry    *RetryPolicy
		replies  []completion.Result
		calls    int
		status   string
		code     string
		outcomes []string
	}{
		{"cut off then good", &RetryPolicy{Attempts: 2, Temperature: &temperature}, []completion.Result{cut}, 3, "completed", "", []string{"output_limit", "completed"}},
		{"always cut off", &RetryPolicy{Attempts: 2, Temperature: &temperature}, []completion.Result{cut, cut, cut, cut}, 3, "failed", "output_limit", []string{"output_limit", "output_limit", "output_limit"}},
		{"empty then cut off", &RetryPolicy{Attempts: 1, Temperature: &temperature}, []completion.Result{{FinishReason: "stop"}, cut}, 2, "failed", "output_limit", []string{"no_answer", "output_limit"}},
		{"without a policy", nil, []completion.Result{cut}, 1, "failed", "output_limit", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sent, usage, r := runBounded(t, boundedChain(700, tc.retry), unwrapped, tc.replies...)
			if len(sent) != tc.calls || r.Status != tc.status || (r.Error == nil) != (tc.code == "") || r.Error != nil && r.Error.Code != tc.code {
				t.Fatalf("calls=%d response=%+v", len(sent), r)
			}
			if usage.ModelCalls != tc.calls || usage.InTokens != 2*tc.calls || usage.OutTokens != 3*tc.calls {
				t.Fatalf("usage=%+v", *usage)
			}
			outcomes := []string{}
			for _, attempt := range r.Trace[0].Attempts {
				outcomes = append(outcomes, attempt.Outcome)
			}
			if !slices.Equal(outcomes, tc.outcomes) {
				t.Fatalf("outcomes %v want %v", outcomes, tc.outcomes)
			}
		})
	}
}
