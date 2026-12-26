package process

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func judgementBlueprint(maxJudgements int) Blueprint {
	return Blueprint{Version: 2, Name: "unreadable limits", Entry: "judge", MaxJudgements: maxJudgements, Inputs: map[string]Declaration{"task": {Type: "string"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: "judge", Type: "process-step", Name: "judge", Body: Step{Version: 2, Key: "judge", Kind: "judgement"}},
		{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Answer"},
		{Symbol: "end", Type: "process-step", Name: "end", Body: Step{Version: 2, Key: "end", Kind: "return", Output: map[string]any{"answer": "done"}}},
	}, Edges: []DraftEdge{{From: "prompt", To: "judge", Role: "prompt"}, {From: "judge", To: "end", Default: true}}}
}

func actionsAroundJudgement() Blueprint {
	b := judgementBlueprint(0)
	b.Entry = "before"
	for _, key := range []string{"before", "after"} {
		b.Nodes = append(b.Nodes,
			DraftNode{Symbol: key + "_tool", Type: "process-tool", Name: key + "_tool", Body: Tool{Version: 2, Name: key + "_tool", Description: "look up", Builtin: "recall", Schema: objectSchema(map[string]Schema{"query": {Type: "string"}}, "query")}},
			DraftNode{Symbol: key, Type: "process-step", Name: key, Body: Step{Version: 2, Key: key, Kind: "action", Input: map[string]any{"query": key}, Exports: map[string]any{}}})
		b.Edges = append(b.Edges, DraftEdge{From: key + "_tool", To: key, Role: "tool"})
	}
	b.Edges = []DraftEdge{{From: "prompt", To: "judge", Role: "prompt"}, {From: "before_tool", To: "before", Role: "tool"}, {From: "after_tool", To: "after", Role: "tool"}, {From: "before", To: "judge", Default: true}, {From: "judge", To: "after", Default: true}, {From: "after", To: "end", Default: true}}
	return b
}

type queryGraph struct {
	*draftGraph
	queries []string
}

func (g *queryGraph) Recall(_ context.Context, r loop.RecallRequest) ([]loop.Candidate, error) {
	g.queries = append(g.queries, r.Queries...)
	return []loop.Candidate{}, nil
}

func unreadableFirst(failures int, calls *int) completionModel {
	return func(context.Context, completion.Request) (completion.Result, error) {
		*calls++
		if *calls <= failures {
			return completion.Result{}, completion.ErrModelReplyUnreadable
		}
		return completion.Result{Text: "answer", FinishReason: "stop"}, nil
	}
}

func TestRepeatRunsNoActionTwice(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		failures int
		queries  []string
		status   string
	}{
		{"recovers", 1, []string{"before", "after"}, "completed"},
		{"both replies unreadable", 2, []string{"before"}, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := &queryGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}}
			p, err := Import(context.Background(), g, actionsAroundJudgement())
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			r := (&Engine{Graph: g, Model: unreadableFirst(tc.failures, &calls)}).Run(context.Background(), Request{ProcessID: p.ProcessID, Arguments: map[string]any{"task": "task"}})
			if calls != 2 || r.Status != tc.status {
				t.Fatalf("calls=%d response=%+v", calls, r)
			}
			if !slices.Equal(g.queries, tc.queries) {
				t.Fatalf("actions run = %v, want %v", g.queries, tc.queries)
			}
		})
	}
	t.Run("one outbound send", func(t *testing.T) {
		t.Parallel()
		receiver := newTestReceiver(t, nil)
		setup := newOutboundSetup(t, receiver, 3, 1)
		inner, unread := setup.engine.Model, 0
		setup.engine.Model = completionModel(func(ctx context.Context, r completion.Request) (completion.Result, error) {
			if r.Tools[0].Name == "choice_submission" && unread == 0 {
				unread++
				return completion.Result{}, completion.ErrModelReplyUnreadable
			}
			return inner.Complete(ctx, r)
		})
		operator, err := setup.boot()
		if err != nil {
			t.Fatal(err)
		}
		event, err := NewTaskController(context.Background(), operator).Start(context.Background(), TaskRequest{Task: "Append my note", Parameters: map[string]any{"name": "Ada"}})
		if err != nil {
			t.Fatal(err)
		}
		if unread != 1 || event.Outcome != "needs_authority" || event.Usage.Generations != 1 || event.Usage.Executions != 1 || event.Usage.ModelCalls != *setup.calls+1 {
			t.Fatalf("event=%+v calls=%d", event.TaskResponse, *setup.calls)
		}
		if len(receiver.requests()) != 1 || len(capabilityStatuses(setup.store)) != 1 {
			t.Fatalf("sends=%d capabilities=%v", len(receiver.requests()), capabilityStatuses(setup.store))
		}
	})
}

func TestUnreadableRepeatStaysWithinTheLimits(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, ctx context.Context, maxJudgements, taskCalls int, m completionModel) (Response, *TaskUsage) {
		t.Helper()
		g := &draftGraph{nodes: map[int64]loop.Anchor{}}
		p, err := Import(context.Background(), g, judgementBlueprint(maxJudgements))
		if err != nil {
			t.Fatal(err)
		}
		usage := &TaskUsage{ModelCalls: taskCalls}
		scope := &taskScope{pin: Member{ID: p.ProcessID, SHA256: Hash(g.nodes[p.ProcessID].Content)}, operator: &Operator{}, budget: usage}
		return (&Engine{Graph: g, Model: m, scope: scope}).Run(ctx, Request{ProcessID: p.ProcessID, Arguments: map[string]any{"task": "task"}}), usage
	}
	for _, tc := range []struct {
		name                     string
		maxJudgements, taskCalls int
		calls                    int
		code                     string
	}{
		{"last judgement spent", 1, 0, 1, "invalid_decision"},
		{"last task call spent", 4, 15, 1, "task_budget"},
		{"room for the repeat", 2, 14, 2, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			r, usage := run(t, context.Background(), tc.maxJudgements, tc.taskCalls, unreadableFirst(1, &calls))
			if calls != tc.calls || usage.ModelCalls != tc.taskCalls+tc.calls {
				t.Fatalf("calls=%d usage=%+v response=%+v", calls, usage, r)
			}
			if (tc.code == "") != (r.Error == nil) || r.Error != nil && r.Error.Code != tc.code {
				t.Fatalf("response=%+v", r)
			}
		})
	}
	t.Run("cancelled after the first reply", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		calls := 0
		r, usage := run(t, ctx, 4, 0, func(context.Context, completion.Request) (completion.Result, error) {
			calls++
			cancel()
			return completion.Result{}, completion.ErrModelReplyUnreadable
		})
		if calls != 1 || usage.ModelCalls != 1 || r.Error == nil || r.Error.Code != "process_cancelled" {
			t.Fatalf("calls=%d usage=%+v response=%+v", calls, usage, r)
		}
	})
	t.Run("deadline reached during the first reply", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			calls := 0
			r, usage := run(t, ctx, 4, 0, func(ctx context.Context, _ completion.Request) (completion.Result, error) {
				calls++
				<-ctx.Done()
				return completion.Result{}, completion.ErrModelReplyUnreadable
			})
			if calls != 1 || usage.ModelCalls != 1 || r.Error == nil || r.Error.Code != "process_cancelled" {
				t.Fatalf("calls=%d usage=%+v response=%+v", calls, usage, r)
			}
		})
	})
}
