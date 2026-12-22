//go:build integration

package process

import (
	"context"
	"github.com/telmengedar/processor/internal/completion"
	"testing"
)

func TestOperatorGenerationSubmissionRetryUsesNamedBridge(t *testing.T) {
	for _, alwaysInvalid := range []bool{false, true} {
		name := "second_submission_recovers"
		if alwaysInvalid {
			name = "both_submissions_fail_bounded"
		}
		t.Run(name, func(t *testing.T) {
			submissions := 0
			operator, store, calls := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
				if len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
					submissions++
					if submissions == 1 || alwaysInvalid {
						return completion.Result{Text: "No valid workflow submission"}, true
					}
				}
				return completion.Result{}, false
			})
			result := operator.Run(context.Background(), TaskRequest{Task: "Summarize supplied text", Parameters: map[string]any{"text": "A synthetic document."}})
			if submissions != 2 || result.Usage.Generations != 2 || result.Usage.ModelCalls != *calls {
				t.Fatalf("retry did not reach exactly two actual submissions: submissions=%d calls=%d result=%+v", submissions, *calls, result)
			}
			if alwaysInvalid {
				if result.Outcome != "failed" || result.Usage.Executions != 0 || *calls != 4 {
					t.Fatalf("invalid proposals not bounded: %+v calls=%d", result, *calls)
				}
				for _, n := range store.owners {
					if n.Type == "process-capability" {
						t.Fatal("invalid generator output was published")
					}
				}
			} else if result.Outcome != "answered" || result.Usage.Executions != 1 || *calls != 6 {
				t.Fatalf("valid second submission did not recover: %+v calls=%d", result, *calls)
			}
		})
	}
}
