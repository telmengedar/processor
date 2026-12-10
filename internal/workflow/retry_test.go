package workflow_test

import (
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/workflow"
)

func TestNoAnswerRetryGreedyWarningsAreAdvisoryAndCompareEveryOverride(t *testing.T) {
	for _, tc := range []struct {
		name        string
		temperature any
		thinking    any
		penalty     any
		override    map[string]any
		warn        bool
	}{
		{"zero same", 0, "xhigh", -2, map[string]any{"temperature": 0}, true},
		{"omitted default", nil, "xhigh", -2, map[string]any{"temperature": 0}, true},
		{"new temperature", 0, "xhigh", -2, map[string]any{"temperature": 0.3}, false},
		{"nonzero first", 0.2, "xhigh", -2, map[string]any{"temperature": 0}, false},
		{"changed effort", 0, "xhigh", -2, map[string]any{"thinking": "medium"}, false},
		{"same effort", 0, "xhigh", -2, map[string]any{"thinking": "xhigh"}, true},
		{"changed penalty", 0, "xhigh", -2, map[string]any{"frequencyPenalty": 0.3}, false},
		{"same penalty", 0, "xhigh", -2, map[string]any{"frequencyPenalty": -2}, true},
		{"unknown temperature", nil, "xhigh", -2, map[string]any{"thinking": "xhigh"}, false},
		{"omitted thinking sends off", 0, nil, -2, map[string]any{"thinking": false}, true},
		{"nonzero same", 0.3, "xhigh", -2, map[string]any{"thinking": "xhigh"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := baseBlueprint(2, "judgement")
			step := body(&b, "s")
			if tc.temperature != nil {
				step["temperature"] = tc.temperature
			}
			if tc.thinking != nil {
				step["thinking"] = tc.thinking
			}
			step["frequencyPenalty"] = tc.penalty
			policy := map[string]any{"attempts": 1}
			for k, v := range tc.override {
				policy[k] = v
			}
			step["noAnswerRetry"] = policy
			got := validate(b)
			if !got.Valid || got.Error != nil {
				t.Fatalf("valid retry refused: %+v", got)
			}
			found := slices.ContainsFunc(got.Warnings, func(f workflow.Finding) bool { return f.Symbol == "s" && f.Code == "greedy_retry" })
			if found != tc.warn {
				t.Fatalf("warning=%v want %v: %+v", found, tc.warn, got)
			}
		})
	}
}

func TestInvalidNoAnswerRetryIsLocatedAtThePolicy(t *testing.T) {
	b := baseBlueprint(2, "judgement")
	body(&b, "s")["noAnswerRetry"] = map[string]any{"attempts": 1}
	got := validate(b)
	if got.Valid || got.Error == nil || got.Error.Code != "invalid_definition" || got.Location == nil || got.Location.Symbol != "s" || got.Location.Field != "noAnswerRetry" {
		t.Fatalf("invalid policy not located: %+v", got)
	}
}
