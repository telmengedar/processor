package process_test

import (
	"context"
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func TestRunFailsOnTheReturnOutputsThatValidateFlagsAndCompletesWhenNoneIsFlagged(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		output map[string]any
		lint   string
		status string
	}{
		{"matching", map[string]any{"text": "x"}, "", "completed"},
		{"undeclared", map[string]any{"text": "x", "other": "y"}, "undeclared_output", "failed"},
		{"omitted", map[string]any{}, "missing_output", "failed"},
		{"renamed", map[string]any{"other": "x"}, "undeclared_output", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := process.Blueprint{
				Version: 2, Name: "Output lint", Entry: "end",
				Inputs:  map[string]process.Declaration{"message": {Type: "string"}},
				Outputs: map[string]process.Declaration{"text": {Type: "string"}},
				Nodes: []process.DraftNode{{Symbol: "end", Type: "process-step", Name: "end",
					Body: process.Step{Version: 2, Key: "end", Kind: "return", Output: tc.output}}},
			}
			verdict := workflow.Validate(context.Background(), b)
			if !verdict.Valid {
				t.Fatalf("scenario broken, validation refuses the draft: %+v", verdict.Error)
			}
			codes := []string{}
			for _, finding := range verdict.Lint {
				codes = append(codes, finding.Code)
			}
			if tc.lint == "" && len(codes) != 0 || tc.lint != "" && !slices.Contains(codes, tc.lint) {
				t.Fatalf("lint %v, want %q", codes, tc.lint)
			}
			g, p := authored(t, b)
			r := (&process.Engine{Graph: g}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "hi"}})
			if r.Status != tc.status || tc.status == "failed" && (r.Error == nil || r.Error.Code != "invalid_output") {
				t.Fatalf("run %s %+v, want %s", r.Status, r.Error, tc.status)
			}
		})
	}
}
