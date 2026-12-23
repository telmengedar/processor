//go:build integration

package process

import (
	"context"
	"encoding/json"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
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

func TestOperatorQueryNoAnswerIsRetriedWithinTheTask(t *testing.T) {
	empty := completion.Result{FinishReason: "stop", Usage: &loop.Usage{InTokens: 1000, OutTokens: 2000}}
	run := func(t *testing.T, silent int) (TaskEvent, []*float64, int) {
		temperatures := []*float64{}
		o, _, calls := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
			if len(r.Tools) == 0 || r.Tools[0].Name != "query_submission" {
				return completion.Result{}, false
			}
			temperatures = append(temperatures, r.Temperature)
			return empty, len(temperatures) <= silent
		})
		return groundedTask(t, o), temperatures, *calls
	}
	t.Run("second_reply_recovers", func(t *testing.T) {
		clean, _, _ := run(t, 0)
		event, temperatures, calls := run(t, 1)
		if len(temperatures) != 2 || temperatures[0] != nil || temperatures[1] == nil || *temperatures[1] != 0.2 {
			sent, _ := json.Marshal(temperatures)
			t.Fatalf("query temperatures: %s", sent)
		}
		if clean.Outcome != "answered" || event.Outcome != "answered" || event.Answer != groundedDraft {
			t.Fatalf("clean=%+v retried=%+v", clean, event)
		}
		if event.Usage.ModelCalls != calls || calls != clean.Usage.ModelCalls+1 || event.Usage.InTokens != clean.Usage.InTokens+empty.Usage.InTokens || event.Usage.OutTokens != clean.Usage.OutTokens+empty.Usage.OutTokens {
			t.Fatalf("calls=%d clean=%+v retried=%+v", calls, clean.Usage, event.Usage)
		}
	})
	t.Run("both_replies_empty", func(t *testing.T) {
		event, temperatures, calls := run(t, 2)
		if len(temperatures) != 2 || calls != 2 || event.Usage.ModelCalls != 2 {
			t.Fatalf("queries=%d calls=%d event=%+v", len(temperatures), calls, event)
		}
		if event.Outcome != "failed" || event.Error == nil || event.Error.Code != "no_answer" {
			t.Fatalf("event=%+v error=%+v", event, event.Error)
		}
		if event.Usage.InTokens != 2*empty.Usage.InTokens || event.Usage.OutTokens != 2*empty.Usage.OutTokens {
			t.Fatalf("usage=%+v", event.Usage)
		}
	})
}

func TestOperatorAssessmentSendsItsFrequencyPenaltyOnTheFirstCallAndTheRetry(t *testing.T) {
	penalties, others := []*float64{}, 0
	o, _, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) == 0 || r.Tools[0].Name != "assessment_submission" {
			if r.FrequencyPenalty != nil {
				others++
			}
			return completion.Result{}, false
		}
		penalties = append(penalties, r.FrequencyPenalty)
		return completion.Result{FinishReason: "stop"}, len(penalties) == 1
	})
	event := groundedTask(t, o)
	if len(penalties) != 2 || penalties[0] == nil || *penalties[0] != 0.3 || penalties[1] == nil || *penalties[1] != 0.3 || others != 0 {
		sent, _ := json.Marshal(penalties)
		t.Fatalf("assessment penalties: %s, other calls with a penalty: %d, event=%+v", sent, others, event)
	}
}

func TestOperatorAssessmentNoAnswerIsRetriedWithoutRunningTheWorkflowAgain(t *testing.T) {
	empty := completion.Result{FinishReason: "stop", Usage: &loop.Usage{InTokens: 1000, OutTokens: 2000}}
	run := func(t *testing.T, silent int) (TaskEvent, []*float64, int, int) {
		temperatures, leaves := []*float64{}, 0
		o, _, calls := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
			if len(r.Tools) == 0 {
				leaves++
				return completion.Result{}, false
			}
			if r.Tools[0].Name != "assessment_submission" {
				return completion.Result{}, false
			}
			temperatures = append(temperatures, r.Temperature)
			return empty, len(temperatures) <= silent
		})
		return groundedTask(t, o), temperatures, leaves, *calls
	}
	t.Run("second_reply_recovers", func(t *testing.T) {
		clean, _, cleanLeaves, _ := run(t, 0)
		event, temperatures, leaves, calls := run(t, 1)
		if len(temperatures) != 2 || temperatures[0] != nil || temperatures[1] == nil || *temperatures[1] != 0.2 {
			sent, _ := json.Marshal(temperatures)
			t.Fatalf("assessment temperatures: %s", sent)
		}
		if clean.Outcome != "answered" || event.Outcome != "answered" || event.Answer != groundedDraft {
			t.Fatalf("clean=%+v retried=%+v", clean, event)
		}
		if cleanLeaves != 1 || leaves != 1 || event.Usage.Executions != 1 {
			t.Fatalf("workflow ran again: cleanLeaves=%d leaves=%d usage=%+v", cleanLeaves, leaves, event.Usage)
		}
		if event.Usage.ModelCalls != calls || calls != clean.Usage.ModelCalls+1 || event.Usage.InTokens != clean.Usage.InTokens+empty.Usage.InTokens || event.Usage.OutTokens != clean.Usage.OutTokens+empty.Usage.OutTokens {
			t.Fatalf("calls=%d clean=%+v retried=%+v", calls, clean.Usage, event.Usage)
		}
	})
	t.Run("both_replies_empty", func(t *testing.T) {
		event, temperatures, leaves, calls := run(t, 2)
		if len(temperatures) != 2 || leaves != 1 || event.Usage.Executions != 1 || event.Usage.ModelCalls != calls {
			t.Fatalf("assessments=%d leaves=%d calls=%d event=%+v", len(temperatures), leaves, calls, event)
		}
		if event.Outcome != "failed" || event.Error == nil || event.Error.Code != "no_answer" || event.Answer != "" {
			t.Fatalf("event=%+v error=%+v", event, event.Error)
		}
	})
}
