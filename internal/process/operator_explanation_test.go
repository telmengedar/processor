//go:build integration

package process

import (
	"context"
	"errors"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
)

const (
	missingExplanation   = "The ability to do this is missing, so there is no answer."
	authorityExplanation = "Doing this needs an authority that has not been granted, so there is no answer."
	inputExplanation     = "More input is needed before this can be answered."
	failedExplanation    = "The task failed, so there is no confirmed result."
	privateGapReason     = "No catalogue tool reads private staff code 4826."
)

type receiptHookStore struct {
	*operatorFixtureStore
	hook func() error
}

func (s receiptHookStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	if kind == "task-run" {
		if err := s.hook(); err != nil {
			return 0, err
		}
	}
	return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
}

func gapModel(outcome string) func(completion.Request) (completion.Result, bool) {
	return func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
			return taskSubmission("workflow_submission", Proposal{Outcome: outcome, Explanation: privateGapReason, Examples: []string{}, Parameters: map[string]string{}}), true
		}
		return completion.Result{}, false
	}
}

func finishedCallerEvent(t *testing.T, c *TaskController) TaskEvent {
	t.Helper()
	event, err := c.Start(context.Background(), TaskRequest{Task: "Compute an edit distance"})
	if err != nil {
		t.Fatal(err)
	}
	finishCallerTask(t, c, event.TaskID)
	event, err = c.Get(event.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func TestGroundingExplanationNamesGapOutcomeWithoutTheGapReason(t *testing.T) {
	for _, tc := range []struct{ outcome, want string }{
		{"missing_capability", missingExplanation},
		{"needs_authority", authorityExplanation},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			o, _, _ := groundingFixture(t, gapModel(tc.outcome))
			event := finishedCallerEvent(t, NewTaskController(context.Background(), o))
			if event.Outcome != tc.outcome || event.Explanation != tc.want || event.Answer != "" {
				t.Fatalf("%+v", event)
			}
		})
	}
}

func TestGroundingExplanationNamesNeededInputWithoutTheModelQuestion(t *testing.T) {
	o, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "choice_submission" {
			return taskSubmission("choice_submission", map[string]any{"decision": "needs_input", "descriptorId": 0, "question": "Is the staff code 4826?"}), true
		}
		return completion.Result{}, false
	})
	b := OperatorBlueprintGrounded(o.Profile.Thinking)
	for i, edge := range b.Edges {
		if edge.From == "choice_route" && edge.Name == "ask" {
			b.Edges[i].To = "asked"
		}
	}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "asked", Type: "process-step", Name: "asked", Body: Step{Version: 2, Key: "asked", Kind: "return", Output: map[string]any{"outcome": carried("outcome"), "answer": carried("answer"), "explanation": carried("explanation")}}})
	publication, err := Import(context.Background(), &taskPublisher{operator: o, allocated: map[int64]bool{}}, b)
	if err != nil {
		t.Fatal(err)
	}
	profile := o.Profile
	profile.Operator = Member{ID: publication.ProcessID, SHA256: Hash(store.nodes[publication.ProcessID].Content)}
	finishing, err := NewOperator(context.Background(), o.Engine, store, profile, "fixture-credential", OutboundCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	event := finishedCallerEvent(t, NewTaskController(context.Background(), finishing))
	if event.Outcome != "needs_input" || event.Explanation != inputExplanation {
		t.Fatalf("%+v", event)
	}
}

func TestGroundingExplanationNamesFailureOfUnverifiedAnswer(t *testing.T) {
	assessments := 0
	o, _, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "assessment_submission" {
			assessments++
			return taskSubmission("assessment_submission", map[string]any{"accepted": true, "grounded": false, "explanation": privateGapReason}), true
		}
		return completion.Result{}, false
	})
	event := finishedCallerEvent(t, NewTaskController(context.Background(), o))
	if assessments != 1 || event.Outcome != "failed" || event.Explanation != failedExplanation || event.Answer != "" {
		t.Fatalf("assessments=%d %+v", assessments, event)
	}
}

func TestGroundingExplanationFollowsOutcomeWhenReceiptWriteFails(t *testing.T) {
	o, store, _ := groundingFixture(t, gapModel("missing_capability"))
	writes := 0
	o.Store = receiptHookStore{operatorFixtureStore: store, hook: func() error {
		writes++
		return errors.New("receipt store down")
	}}
	event := finishedCallerEvent(t, NewTaskController(context.Background(), o))
	if writes != 1 || event.Outcome != "failed" || event.Explanation != failedExplanation {
		t.Fatalf("writes=%d %+v", writes, event)
	}
}

func TestGroundingExplanationFollowsOutcomeWhenServiceStopsDuringReceipt(t *testing.T) {
	o, store, _ := groundingFixture(t, gapModel("missing_capability"))
	service, stop := context.WithCancel(context.Background())
	defer stop()
	writes := 0
	o.Store = receiptHookStore{operatorFixtureStore: store, hook: func() error {
		writes++
		stop()
		return nil
	}}
	event := finishedCallerEvent(t, NewTaskController(service, o))
	if writes != 1 || event.Outcome != "failed" || event.Error == nil || event.Error.Code != "service_stopped" || event.Explanation != failedExplanation {
		t.Fatalf("writes=%d %+v", writes, event)
	}
}

func TestGroundingExplanationNamesFailureOfCancelledTask(t *testing.T) {
	o, _, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
			b := generatedAskBlueprint()
			return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Ask then draft", Examples: []string{}, Parameters: map[string]string{"task": "instruction"}, Blueprint: &b}), true
		}
		return completion.Result{}, false
	})
	c := NewTaskController(context.Background(), o)
	asked, err := c.Start(context.Background(), TaskRequest{Task: "Convert a value"})
	if err != nil || asked.Outcome != "awaiting_input" || asked.Explanation != "" {
		t.Fatal(err, asked)
	}
	cancelled, err := c.Cancel(asked.TaskID)
	if err != nil || cancelled.Outcome != "failed" || cancelled.Explanation != failedExplanation {
		t.Fatal(err, cancelled)
	}
	finishCallerTask(t, c, asked.TaskID)
	final, err := c.Get(asked.TaskID)
	if err != nil || final.Outcome != "failed" || final.Explanation != failedExplanation {
		t.Fatal(err, final)
	}
}

func TestUngroundedCallerKeepsOperatorExplanation(t *testing.T) {
	o, _, _ := callerFixture(t, gapModel("missing_capability"))
	event := finishedCallerEvent(t, NewTaskController(context.Background(), o))
	if event.Outcome != "missing_capability" || event.Explanation != privateGapReason {
		t.Fatalf("%+v", event)
	}
}
