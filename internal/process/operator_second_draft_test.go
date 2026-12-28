package process

import (
	"context"
	"testing"
)

func summarizing(change func(map[string]any)) Blueprint {
	b := generatedFixtureBlueprint()
	change(b.Nodes[0].Body.(map[string]any))
	return b
}

func enteringAtReturn() Blueprint {
	b := generatedFixtureBlueprint()
	finish := b.Nodes[2].Body.(Step)
	finish.Key = "done"
	b.Nodes[2].Body, b.Entry = finish, "finish"
	return b
}

func binding(field string) Blueprint {
	return summarizing(func(step map[string]any) {
		unchecked := map[string]any{"source": "argument", "path": "task..secret key"}
		if field == "context" {
			step["context"] = []any{map[string]any{"key": "extra", "value": unchecked}}
			return
		}
		step[field] = map[string]any{"extra": unchecked}
	})
}

func TestUnreachableStepRefusalNamesEntry(t *testing.T) {
	t.Parallel()
	err := Validate(context.Background(), enteringAtReturn())
	where, located := LocationOf(err)
	refused := asError(err, "")
	if refused.Code != "invalid_definition" || refused.Message != "unreachable member step: the entry step does not lead to it: done" {
		t.Fatalf("refusal=%+v", refused)
	}
	if !located || where.Symbol != "summarize" {
		t.Fatalf("location=%+v", where)
	}
}

func TestExternalFailureSeparatesOutageAndBudgetFromTheProcessOwnFault(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"model_unavailable", "model_rate_limited", "model_budget_refused", "model_context_exceeded", "model_refused", "graph_unavailable", "script_sandbox_unavailable", "task_budget"} {
		if !externalFailure(code, nil) {
			t.Errorf("%s counts against the process", code)
		}
	}
	for _, code := range []string{"invalid_binding", "invalid_output", "no_answer", "visit_limit", "judgement_limit", "dispatch_limit", "script_failed", "script_timeout"} {
		if externalFailure(code, []taskCodeTool{{Outcome: "script_failed"}, {Outcome: "script_timeout"}}) {
			t.Errorf("%s does not count against the process", code)
		}
	}
}
