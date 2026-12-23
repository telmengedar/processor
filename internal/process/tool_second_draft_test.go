//go:build integration

package process

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
)

const (
	contractCall = "tool_contract_submission"
	sourceCall   = "tool_source_submission"
)

type draftScript struct {
	submission     toolSubmission
	specify, write []completion.Result
	requests       []completion.Request
}

func (d *draftScript) reply(r completion.Request) (completion.Result, bool) {
	queue := &d.specify
	switch offeredTool(r) {
	case "workflow_submission":
		return taskSubmission("workflow_submission", gapProposal()), true
	case contractCall:
	case sourceCall:
		queue = &d.write
	default:
		return completion.Result{}, false
	}
	d.requests = append(d.requests, r)
	if len(*queue) == 0 {
		return authored(r, d.submission)
	}
	next := (*queue)[0]
	*queue = (*queue)[1:]
	return next, true
}

func (d *draftScript) calls() []string {
	offered := []string{}
	for _, r := range d.requests {
		offered = append(offered, offeredTool(r))
	}
	return offered
}

func contractArguments(a algorithm) map[string]any {
	return map[string]any{"outcome": "tool", "reason": "", "specification": jsonValue(a.contract()), "tests": a.cases}
}

func withoutKey(a algorithm, key string) completion.Result {
	arguments := contractArguments(a)
	delete(arguments, key)
	return taskSubmission(contractCall, arguments)
}

func flattened(a algorithm) completion.Result {
	arguments := contractArguments(a)
	arguments["specification"] = jsonValue(a.contract().Schema)
	return taskSubmission(contractCall, arguments)
}

func sent(result completion.Result) string {
	return string(result.Calls[0].Arguments)
}

func gapDraft(t *testing.T, script *draftScript) (toolAttempt, *operatorFixtureStore) {
	t.Helper()
	o, store := toolFixture(t, script.reply)
	publishGap(t, context.Background(), newTaskScope(o), gapProposal())
	return oneAttempt(t, store), store
}

func TestRejectedSubmissionIsExplainedToASecondDraftWhichRegisters(t *testing.T) {
	t.Parallel()
	for _, a := range []algorithm{runLength(), digitSum()} {
		for _, test := range []struct {
			name, violation string
			first           completion.Result
		}{
			{"missing tests", "required property missing: tests", withoutKey(a, "tests")},
			{"missing outcome", "required property missing: outcome", withoutKey(a, "outcome")},
			{"flattened contract", "property specification: unknown property: ", flattened(a)},
		} {
			t.Run(a.name+" "+test.name, func(t *testing.T) {
				t.Parallel()
				script := &draftScript{submission: a.submission(), specify: []completion.Result{test.first}}
				attempt, store := gapDraft(t, script)
				if attempt.Outcome != "qualified" || store.owners[nodeOf(t, store, registrationType)].Status != "active" {
					t.Fatalf("the second draft did not register: %+v", attempt)
				}
				refused := attempt.RefusedDraft
				if refused == nil || refused.Step != "specify" || refused.Reason != "tool_input" || !strings.HasPrefix(refused.Violation, test.violation) || string(refused.Submission) != sent(test.first) {
					t.Fatalf("the first draft was not explained: %+v", refused)
				}
				if !slices.Equal(script.calls(), []string{contractCall, contractCall, sourceCall}) {
					t.Fatalf("calls %v", script.calls())
				}
				if first := renderedOf(script.requests[0]); strings.Contains(first, `"refused"`) {
					t.Fatalf("the first draft was told of a refusal: %s", first)
				}
				if second := renderedOf(script.requests[1]); !strings.Contains(second, `"refused":"`+refused.Violation+`"`) {
					t.Fatalf("the second draft was not told what was wrong: %s", second)
				}
			})
		}
	}
}

func TestFlattenedContractIsRejectedBeforeAnySourceIsWritten(t *testing.T) {
	t.Parallel()
	a := runLength()
	script := &draftScript{submission: a.submission(), specify: []completion.Result{flattened(a), flattened(a)}}
	attempt, _ := gapDraft(t, script)
	if attempt.Step != "specify" || !slices.Equal(script.calls(), []string{contractCall, contractCall}) {
		t.Fatalf("source was asked for a flattened contract: %v %+v", script.calls(), attempt)
	}
}

func TestSecondRejectionIsFinal(t *testing.T) {
	t.Parallel()
	a := runLength()
	first, second := withoutKey(a, "tests"), taskSubmission(sourceCall, map[string]any{})
	script := &draftScript{submission: a.submission(), specify: []completion.Result{first}, write: []completion.Result{second}}
	attempt, store := gapDraft(t, script)
	if !slices.Equal(script.calls(), []string{contractCall, contractCall, sourceCall}) {
		t.Fatalf("calls %v", script.calls())
	}
	if attempt.Outcome != "failed" || attempt.Reason != "tool_input" || attempt.Step != "write" || attempt.Violation != "required property missing: code" || string(attempt.Submission) != `{}` {
		t.Fatalf("unexpected second draft %+v %s", attempt, attempt.Submission)
	}
	refused := attempt.RefusedDraft
	if refused == nil || refused.Step != "specify" || refused.Violation != "required property missing: tests" || string(refused.Submission) != sent(first) {
		t.Fatalf("unexpected first draft %+v", refused)
	}
	if nodesOfType(store, registrationType)+nodesOfType(store, toolCodeType) != 0 {
		t.Fatal("a twice rejected generation reached the registry")
	}
}

func TestSecondDraftNeverSeesTheRejectedSubmission(t *testing.T) {
	t.Parallel()
	a := runLength()
	rejected := taskSubmission(sourceCall, map[string]any{"code": "def run(args):\n return 'REJECTEDSOURCE'", "notes": "x"})
	script := &draftScript{submission: a.submission(), write: []completion.Result{rejected}}
	attempt, _ := gapDraft(t, script)
	if attempt.RefusedDraft == nil || !strings.Contains(string(attempt.RefusedDraft.Submission), "REJECTEDSOURCE") {
		t.Fatalf("the rejected source was not recorded: %+v", attempt)
	}
	if !slices.Equal(script.calls(), []string{contractCall, sourceCall, contractCall, sourceCall}) {
		t.Fatalf("calls %v", script.calls())
	}
	for _, later := range script.requests[2:] {
		if rendered := renderedOf(later); strings.Contains(rendered, "REJECTEDSOURCE") {
			t.Fatalf("the rejected submission reached a later message: %s", rendered)
		}
	}
}

func TestOnlyARejectedSubmissionGetsASecondDraft(t *testing.T) {
	t.Parallel()
	a := runLength()
	failing := a.submission()
	failing.Source = "def run(args):\n return 'no'"
	unlisted := a.submission()
	unlisted.Contract = &Tool{Version: 2, Name: "select", Description: "Taken.", Schema: a.contract().Schema}
	for _, test := range []struct {
		name, outcome, reason, step string
		submission                  toolSubmission
		specify                     []completion.Result
		broken                      bool
	}{
		{name: "no answer", outcome: "failed", reason: "no_answer", step: "specify", submission: a.submission(), specify: []completion.Result{{}}},
		{name: "text reply", outcome: "failed", reason: "invalid_binding", step: "specify", submission: a.submission(), specify: []completion.Result{{Text: "I cannot say."}}},
		{name: "transport failure", outcome: "failed", reason: "model_unavailable", step: "specify", submission: a.submission(), broken: true},
		{name: "invalid contract", outcome: "failed", reason: "contract is not listable or names a catalogue tool", submission: unlisted},
		{name: "failing case", outcome: "failed", reason: "result differs from the expected result", submission: failing},
		{name: "decline", outcome: "declined", reason: "no", submission: toolSubmission{Outcome: "declined", Reason: "no"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			script := &draftScript{submission: test.submission, specify: test.specify}
			o, store := toolFixture(t, script.reply)
			asked := 0
			inner := o.Engine.Model
			o.Engine.Model = completionModel(func(ctx context.Context, r completion.Request) (completion.Result, error) {
				if offeredTool(r) == contractCall {
					asked++
					if test.broken {
						return completion.Result{}, fmt.Errorf("fixture model failure")
					}
				}
				return inner.Complete(ctx, r)
			})
			publishGap(t, context.Background(), newTaskScope(o), gapProposal())
			attempt := oneAttempt(t, store)
			if attempt.Outcome != test.outcome || attempt.Reason != test.reason || attempt.Step != test.step || attempt.Violation != "" || attempt.RefusedDraft != nil || asked != 1 {
				t.Fatalf("unexpected record %+v asked=%d", attempt, asked)
			}
		})
	}
}

func TestSecondDraftRunsOnlyWithinRemainingTaskBudget(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		used func(*TaskUsage)
		runs bool
	}{
		{"runs at the need", func(u *TaskUsage) { u.Runs = 3 }, true},
		{"runs below", func(u *TaskUsage) { u.Runs = 4 }, false},
		{"model calls at the need", func(u *TaskUsage) { u.ModelCalls = 10 }, true},
		{"model calls below", func(u *TaskUsage) { u.ModelCalls = 11 }, false},
		{"dispatches at the need", func(u *TaskUsage) { u.Dispatches = 26 }, true},
		{"dispatches below", func(u *TaskUsage) { u.Dispatches = 27 }, false},
		{"visits at the need", func(u *TaskUsage) { u.Visits = 53 }, true},
		{"visits below", func(u *TaskUsage) { u.Visits = 54 }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			script := &draftScript{submission: runLength().submission(), write: []completion.Result{taskSubmission(sourceCall, map[string]any{})}}
			o, store := toolFixture(t, script.reply)
			scope := newTaskScope(o)
			test.used(scope.budget)
			publishGap(t, context.Background(), scope, gapProposal())
			attempt := oneAttempt(t, store)
			if test.runs && (attempt.Outcome != "qualified" || attempt.RefusedDraft == nil) {
				t.Fatalf("the second draft did not run: %+v", attempt)
			}
			if !test.runs && (attempt.Outcome != "failed" || attempt.Reason != "tool_input" || attempt.Step != "write" || attempt.Violation != "required property missing: code" || attempt.RefusedDraft != nil || len(script.requests) != 2 || scope.repair != nil) {
				t.Fatalf("the first rejection is not the record: %+v calls=%v note=%v", attempt, script.calls(), scope.repair)
			}
		})
	}
}

func TestSecondDraftStaysInsideTheWindow(t *testing.T) {
	t.Parallel()
	a := runLength()
	rejected := withoutKey(a, "tests")
	for _, test := range []struct {
		name    string
		slowAt  int
		asked   int
		refused bool
	}{
		{"closed before the second draft", 1, 1, false},
		{"closed during the second draft", 2, 2, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			script := &draftScript{submission: a.submission(), specify: []completion.Result{rejected}}
			o, store := toolFixture(t, script.reply)
			o.Store = expiringStore{operatorFixtureStore: store}
			asked := 0
			inner := o.Engine.Model
			o.Engine.Model = completionModel(func(ctx context.Context, r completion.Request) (completion.Result, error) {
				if offeredTool(r) != contractCall {
					return inner.Complete(ctx, r)
				}
				asked++
				if asked != test.slowAt {
					return inner.Complete(ctx, r)
				}
				<-ctx.Done()
				if asked == 1 {
					return inner.Complete(context.WithoutCancel(ctx), r)
				}
				return completion.Result{}, ctx.Err()
			})
			ctx := deadlineIn(t, 2*time.Second)
			response, err := NewTaskController(ctx, o).Start(context.Background(), TaskRequest{Task: a.task, Parameters: map[string]any{}})
			if err != nil || response.Outcome != "missing_capability" || response.Repair != nil || ctx.Err() != nil {
				t.Fatalf("%v %+v %v", err, response, ctx.Err())
			}
			if receipt, _ := storedReceiptOf(t, store, response.RunID); receipt.Outcome != "missing_capability" {
				t.Fatalf("receipt %+v", receipt)
			}
			attempt := oneAttempt(t, store)
			if attempt.Reason != windowClosed || attempt.Step != "specify" || asked != test.asked || (attempt.RefusedDraft != nil) != test.refused {
				t.Fatalf("unexpected record %+v asked=%d", attempt, asked)
			}
			first := &attempt
			if test.refused {
				first = attempt.RefusedDraft
			}
			if first.Violation != "required property missing: tests" || string(first.Submission) != sent(rejected) {
				t.Fatalf("the first rejection was not recorded: %+v", first)
			}
		})
	}
}

func TestAttemptRecordDropsTheRefusedSubmissionFirst(t *testing.T) {
	t.Parallel()
	a := runLength()
	rejected := func(bytes int) completion.Result {
		return taskSubmission(contractCall, map[string]any{"outcome": "tool", "reason": strings.Repeat("r", bytes), "specification": map[string]any{}})
	}
	for _, test := range []struct {
		name          string
		specify       []completion.Result
		outcome       string
		refused, kept bool
	}{
		{"both fit", []completion.Result{rejected(4 << 10), rejected(4 << 10)}, "failed", true, true},
		{"only one fits", []completion.Result{rejected(9 << 10), rejected(9 << 10)}, "failed", false, true},
		{"neither fits", []completion.Result{rejected(17 << 10), rejected(17 << 10)}, "failed", false, false},
		{"qualified fits alone", []completion.Result{rejected(recordBound - 100)}, "qualified", false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			attempt, _ := gapDraft(t, &draftScript{submission: a.submission(), specify: test.specify})
			refused := attempt.RefusedDraft
			if attempt.Outcome != test.outcome || refused == nil || refused.Step != "specify" || refused.Violation != "required property missing: tests" {
				t.Fatalf("unexpected record %+v", attempt)
			}
			if test.outcome == "failed" && (attempt.Step != "specify" || attempt.Violation != "required property missing: tests") {
				t.Fatalf("the second draft lost its step or violation: %+v", attempt)
			}
			if (refused.Submission != nil) != test.refused || (attempt.Submission != nil) != test.kept {
				t.Fatalf("refused %d bytes, own %d bytes", len(refused.Submission), len(attempt.Submission))
			}
		})
	}
}

func TestRejectedArgumentsStayOutOfResponsesAndReceipts(t *testing.T) {
	t.Parallel()
	a := runLength()
	rejected := taskSubmission(contractCall, map[string]any{"outcome": "SECRETVALUE", "reason": "", "specification": map[string]any{"SECRETKEY": 1}, "tests": []any{}})
	script := &draftScript{submission: a.submission(), specify: []completion.Result{rejected, rejected, rejected}}
	o, store := toolFixture(t, script.reply)
	response, err := NewTaskController(context.Background(), o).Start(context.Background(), TaskRequest{Task: a.task, Parameters: map[string]any{}})
	if err != nil || response.Outcome != "missing_capability" {
		t.Fatalf("%v %+v", err, response)
	}
	attempt := oneAttempt(t, store)
	if attempt.RefusedDraft == nil || attempt.Violation != "property specification: unknown property: SECRETKEY" || !strings.Contains(string(attempt.Submission), "SECRETVALUE") {
		t.Fatalf("the rejection did not happen: %+v", attempt)
	}
	child := *o.Engine
	child.Graph = operatorGraph{operator: o}
	processed := child.Run(context.Background(), Request{ProcessID: o.Profile.ToolGenerator.ID, Arguments: map[string]any{"task": a.task, "parameters": map[string]any{}, "clarifications": map[string]any{}, "gap": map[string]any{}}})
	if processed.Error == nil || processed.Error.Code != "tool_input" || processed.Error.Message != "model tool arguments do not satisfy schema" || len(processed.Trace) != 1 {
		t.Fatalf("the process run was not rejected: %+v", processed.Error)
	}
	_, receipt := storedReceiptOf(t, store, response.RunID)
	for name, value := range map[string]any{"process response": processed, "task response": response, "receipt": receipt} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "SECRET") {
			t.Fatalf("%s holds the rejected arguments: %s", name, raw)
		}
	}
}

func TestUnparsableArgumentsAreKeptAsText(t *testing.T) {
	t.Parallel()
	const broken = `{"outcome": "tool", "specification"`
	rejected := completion.Result{Calls: []completion.Call{{ID: "submission", Name: contractCall, Arguments: json.RawMessage(broken)}}}
	attempt, _ := gapDraft(t, &draftScript{specify: []completion.Result{rejected, rejected}})
	var kept, refused string
	if attempt.RefusedDraft == nil || json.Unmarshal(attempt.Submission, &kept) != nil || json.Unmarshal(attempt.RefusedDraft.Submission, &refused) != nil {
		t.Fatalf("the arguments were not recorded as text: %+v", attempt)
	}
	if kept != broken || refused != broken || attempt.Violation == "" || attempt.Step != "specify" {
		t.Fatalf("kept %q and %q: %+v", kept, refused, attempt)
	}
}

func TestNullArgumentsAreRefusedAsNotAnObject(t *testing.T) {
	t.Parallel()
	rejected := completion.Result{Calls: []completion.Call{{ID: "submission", Name: contractCall, Arguments: json.RawMessage(`null`)}}}
	attempt, _ := gapDraft(t, &draftScript{specify: []completion.Result{rejected, rejected}})
	if attempt.Reason != "tool_input" || attempt.Violation != "expected object" || string(attempt.Submission) != "null" {
		t.Fatalf("unexpected record %+v %s", attempt, attempt.Submission)
	}
}

func TestLongViolationIsCutToTheFailureBound(t *testing.T) {
	t.Parallel()
	rejected := taskSubmission(contractCall, map[string]any{"outcome": "tool", "reason": "", "specification": map[string]any{strings.Repeat("k", 5000): 1}, "tests": []any{}})
	attempt, _ := gapDraft(t, &draftScript{specify: []completion.Result{rejected, rejected}})
	want := ("property specification: unknown property: " + strings.Repeat("k", 5000))[:512]
	if attempt.RefusedDraft == nil || attempt.RefusedDraft.Violation != want || attempt.Violation != want {
		t.Fatalf("the violation was not cut: %d bytes, refused %+v", len(attempt.Violation), attempt.RefusedDraft != nil)
	}
}
