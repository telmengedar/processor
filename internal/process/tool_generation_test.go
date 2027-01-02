//go:build integration

package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
)

func TestGapGeneratesToolAndNextRequestUsesIt(t *testing.T) {
	t.Parallel()
	for _, a := range []algorithm{runLength(), digitSum()} {
		t.Run(a.name, func(t *testing.T) {
			t.Parallel()
			generated, offered := false, false
			o, store := toolFixture(t, func(r completion.Request) (completion.Result, bool) {
				if offeredTool(r) == "workflow_submission" {
					if !generated {
						return taskSubmission("workflow_submission", gapProposal()), true
					}
					offered = offered || strings.Contains(renderedOf(r), a.contract().Description)
					return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: a.task, Examples: []string{}, Parameters: map[string]string{}, Blueprint: ptrBlueprint(a.workflow())}), true
				}
				return authored(r, a.submission())
			})
			request := TaskRequest{Task: a.task, Parameters: map[string]any{a.parameter: a.value}}
			c := NewTaskController(context.Background(), o)
			first, err := c.Start(context.Background(), request)
			if err != nil || first.Outcome != "missing_capability" || first.Repair != nil {
				t.Fatalf("request 1: %v %+v", err, first)
			}
			attempt, registration := oneAttempt(t, store), nodeOf(t, store, registrationType)
			record := nodeOf(t, store, toolAttemptType)
			if attempt.Outcome != "qualified" || store.owners[registration].Status != "active" || !linked(store, record, nodeOf(t, store, "capability-gap")) || !linked(store, record, registration) {
				t.Fatalf("the tool was not registered with its evidence: %+v status=%s", attempt, store.owners[registration].Status)
			}
			generated = true
			second, err := c.Start(context.Background(), request)
			if err != nil || second.Outcome != "answered" || second.Answer != a.want || !offered {
				t.Fatalf("request 2: %v %+v offered=%v", err, second, offered)
			}
			receipt, _ := storedReceiptOf(t, store, second.RunID)
			if !reflect.DeepEqual(receipt.CodeTools, []taskCodeTool{{Hash: Hash(a.source), Sandbox: o.Engine.Python.Status(), Outcome: "completed"}}) {
				t.Fatalf("request 2 did not run the generated tool: %+v", receipt.CodeTools)
			}
			brokenToolPhase(t, o)
			third, err := c.Start(context.Background(), request)
			if err != nil || third.Outcome == "answered" || third.Answer != "" || third.Usage.Executions == 0 {
				t.Fatalf("an answer without the sandbox: %v %+v", err, third)
			}
		})
	}
}

func TestToolGenerationEntersOnlyOnMissingCapabilityGap(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		outcome string
		pinned  bool
		entered bool
	}{
		{"missing capability with a pin", "missing_capability", true, true},
		{"needs authority with a pin", "needs_authority", true, false},
		{"missing capability without a pin", "missing_capability", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			authoringCalls := 0
			override := func(r completion.Request) (completion.Result, bool) {
				if offeredTool(r) == "tool_contract_submission" {
					authoringCalls++
				}
				return authored(r, toolSubmission{Outcome: "declined", Reason: "needs judgement"})
			}
			o, store := toolFixture(t, override)
			if !test.pinned {
				o.Profile.ToolGenerator = Member{}
			}
			scope := newTaskScope(o)
			proposal := gapProposal()
			proposal.Outcome = test.outcome
			publishGap(t, context.Background(), scope, proposal)
			entered := authoringCalls == 1 && len(attemptsOf(t, store)) == 1
			if entered != test.entered || !test.entered && (authoringCalls != 0 || len(attemptsOf(t, store)) != 0) || scope.repair != nil {
				t.Fatalf("calls=%d attempts=%d repair=%v", authoringCalls, len(attemptsOf(t, store)), scope.repair)
			}
		})
	}
}

func TestGapFromAdmissionRefusalGeneratesTool(t *testing.T) {
	t.Parallel()
	a := runLength()
	o, store := toolFixture(t, func(r completion.Request) (completion.Result, bool) { return authored(r, a.submission()) })
	proposal := Proposal{Outcome: "propose", TaskClass: a.task, Examples: []string{}, Parameters: map[string]string{}, Blueprint: ptrBlueprint(a.workflow())}
	value, err := newTaskScope(o).publish(context.Background(), map[string]any{"action": "publish", "proposal": jsonValue(proposal)})
	gap, _ := value.(map[string]any)
	if err != nil || gap["outcome"] != "missing_capability" {
		t.Fatalf("the unknown tool was not a gap: %v %+v", err, value)
	}
	if attempt := oneAttempt(t, store); attempt.Outcome != "qualified" {
		t.Fatalf("no tool was generated: %+v", attempt)
	}
}

func TestDeclinedGapRegistersNothing(t *testing.T) {
	t.Parallel()
	o, store := toolFixture(t, authoring(toolSubmission{Outcome: "declined", Reason: "needs judgement"}))
	scope := newTaskScope(o)
	publishGap(t, context.Background(), scope, gapProposal())
	attempt := oneAttempt(t, store)
	if attempt.Outcome != "declined" || attempt.Reason != "needs judgement" || attempt.Submission != nil || scope.repair != nil {
		t.Fatalf("unexpected record %+v repair=%v", attempt, scope.repair)
	}
	if nodesOfType(store, registrationType)+nodesOfType(store, toolCodeType) != 0 || scope.budget.ModelCalls != 1 {
		t.Fatalf("a declined gap wrote registry nodes or asked for source: calls=%d", scope.budget.ModelCalls)
	}
}

func TestDeclineReasonIsCut(t *testing.T) {
	t.Parallel()
	o, store := toolFixture(t, authoring(toolSubmission{Outcome: "declined", Reason: strings.Repeat("r", declineBound+1)}))
	publishGap(t, context.Background(), newTaskScope(o), gapProposal())
	if attempt := oneAttempt(t, store); attempt.Outcome != "declined" || attempt.Reason != strings.Repeat("r", declineBound) {
		t.Fatalf("outcome %q with a reason of %d bytes", attempt.Outcome, len(attempt.Reason))
	}
}

func TestToolGenerationFailureKeepsMissingCapability(t *testing.T) {
	t.Parallel()
	a := runLength()
	failing := a.submission()
	failing.Source = "def run(args):\n return 'no'"
	for _, test := range []struct {
		name     string
		override func(completion.Request) (completion.Result, bool)
		broken   bool
		taken    bool
		reason   string
	}{
		{name: "no submission", override: func(r completion.Request) (completion.Result, bool) {
			return completion.Result{Text: "I cannot say."}, offeredTool(r) == "tool_contract_submission"
		}, reason: "invalid_binding"},
		{name: "generator error", broken: true, reason: "model_unavailable"},
		{name: "failing case", override: authoring(failing), reason: "result differs from the expected result"},
		{name: "taken name", override: authoring(a.submission()), taken: true, reason: "tool name is already registered"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store := toolFixture(t, func(r completion.Request) (completion.Result, bool) {
				if test.override == nil {
					return completion.Result{}, false
				}
				return test.override(r)
			})
			if test.broken {
				inner := o.Engine.Model
				o.Engine.Model = completionModel(func(ctx context.Context, r completion.Request) (completion.Result, error) {
					if offeredTool(r) == "tool_contract_submission" {
						return completion.Result{}, fmt.Errorf("fixture model failure")
					}
					return inner.Complete(ctx, r)
				})
			}
			if test.taken {
				plantRegistration(t, store, o, a.contract(), a.source, "active")
			}
			registrations := nodesOfType(store, registrationType)
			scope := newTaskScope(o)
			publishGap(t, context.Background(), scope, gapProposal())
			attempt := oneAttempt(t, store)
			if attempt.Outcome != "failed" || attempt.Reason != test.reason || scope.repair != nil {
				t.Fatalf("unexpected record %+v repair=%v", attempt, scope.repair)
			}
			if nodesOfType(store, registrationType) != registrations || len(scope.failures) != 0 || len(scope.lastFailure) != 0 {
				t.Fatalf("the failure leaked into the registry or the operator: %+v", scope.failures)
			}
		})
	}
}

func TestToolQualificationRefusesDisagreeingCases(t *testing.T) {
	t.Parallel()
	integers := objectSchema(map[string]Schema{"n": {Type: "integer"}}, "n")
	contract := Tool{Version: 2, Name: "twice", Description: "Doubles.", Schema: integers}
	argumentsOf := func(n string) map[string]any { return map[string]any{"n": json.Number(n)} }
	for _, test := range []struct {
		name, source, reason string
		second               any
		index                int
	}{
		{"wrong value", "def run(args):\n return args['n'] * 2", "result differs from the expected result", json.Number("5"), 1},
		{"sandbox error", "def run(args):\n if args['n'] == 2: raise ValueError()\n return args['n'] * 2", "script_failed", json.Number("4"), 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			submission := toolSubmission{Outcome: "tool", Contract: &contract, Source: test.source, Cases: []toolCase{{Arguments: argumentsOf("1"), Expected: stated(json.Number("2"))}, {Arguments: argumentsOf("2"), Expected: stated(test.second)}}}
			o, store := toolFixture(t, authoring(submission))
			publishGap(t, context.Background(), newTaskScope(o), gapProposal())
			attempt := oneAttempt(t, store)
			if attempt.Outcome != "failed" || attempt.Reason != test.reason || attempt.Case == nil || *attempt.Case != test.index || attempt.Submission == nil || nodesOfType(store, registrationType) != 0 {
				t.Fatalf("unexpected record %+v", attempt)
			}
		})
	}
}

func TestToolQualificationComparesResultsByValue(t *testing.T) {
	t.Parallel()
	contract := Tool{Version: 2, Name: "by_value", Description: "Computes from n.", Schema: objectSchema(map[string]Schema{"n": {Type: "integer"}}, "n")}
	for _, test := range []struct {
		name, returns, first, second string
		equal                        bool
	}{
		{"integral float for an integer", "args['n'] * 16.0", `16`, `32`, true},
		{"integer for a decimal spelling", "args['n'] * 2", `2.0`, `4.0`, true},
		{"exponent for plain digits", "args['n'] * 1e20", `100000000000000000000`, `200000000000000000000`, true},
		{"numbers inside arrays and objects", "{'m': [args['n'] * 1.0, {'low': -args['n']}]}", `{"m":[1,{"low":-1.0}]}`, `{"m":[2,{"low":-2.0}]}`, true},
		{"adjacent large integers as two results", "9007199254740991 + args['n']", `9007199254740992`, `9007199254740993`, true},
		{"adjacent large integers", "[1, 9007199254740993][args['n'] - 1]", `1`, `9007199254740992`, false},
		{"decimals a float would merge", "[1, 2.5][args['n'] - 1]", `1`, `2.5000000000000001`, false},
		{"a different number deep inside", "{'m': [args['n'], 3]}", `{"m":[1,3]}`, `{"m":[2,4]}`, false},
		{"an additional member", "{'m': args['n'], **({'x': 0} if args['n'] == 2 else {})}", `{"m":1}`, `{"m":2}`, false},
		{"an additional element", "[0] * (2 * args['n'] - 1)", `[0]`, `[0,0]`, false},
		{"a string for a number", "args['n']", `1`, `"2"`, false},
		{"a boolean for a number", "args['n'] == 2", `false`, `1`, false},
		{"an opposite sign", "args['n']", `1`, `-2`, false},
		{"a null member expected but missing", "{'m': args['n']}", `{"m":1}`, `{"m":2,"x":null}`, false},
		{"a null member under another name", "{'m': args['n'], **({'y': None} if args['n'] == 2 else {})}", `{"m":1}`, `{"m":2,"x":null}`, false},
		{"elements in another order", "[args['n'], 3]", `[1,3]`, `[3,2]`, false},
		{"a returned string for a number", "1 if args['n'] == 1 else '2'", `1`, `2`, false},
		{"a returned number for a boolean", "1 if args['n'] == 2 else False", `false`, `true`, false},
		{"a returned number for a null", "[args['n']] * args['n']", `[1]`, `[null,null]`, false},
		{"a returned null for a number", "[1] if args['n'] == 1 else [None, None]", `[1]`, `[2,2]`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			submission := toolSubmission{Outcome: "tool", Contract: &contract, Source: "def run(args):\n return " + test.returns, Cases: []toolCase{
				{Arguments: map[string]any{"n": 1}, Expected: json.RawMessage(test.first)},
				{Arguments: map[string]any{"n": 2}, Expected: json.RawMessage(test.second)},
			}}
			o, store := toolFixture(t, authoring(submission))
			publishGap(t, context.Background(), newTaskScope(o), gapProposal())
			attempt := oneAttempt(t, store)
			if test.equal {
				if attempt.Outcome != "qualified" || nodesOfType(store, registrationType) != 1 {
					t.Fatalf("equal values were refused: %+v", attempt)
				}
				return
			}
			if attempt.Reason != "result differs from the expected result" || attempt.Case == nil || *attempt.Case != 1 || nodesOfType(store, registrationType) != 0 {
				t.Fatalf("unexpected record %+v", attempt)
			}
		})
	}
}

func TestToolQualificationRequiresTwoDistinctExpectedResults(t *testing.T) {
	t.Parallel()
	a := runLength()
	for name, cases := range map[string][]toolCase{
		"no case":   {},
		"one case":  a.cases[:1],
		"same pair": {a.cases[0], a.cases[0]},
		"one number spelled twice": {
			{Arguments: a.cases[0].Arguments, Expected: json.RawMessage(`32`)},
			{Arguments: a.cases[1].Arguments, Expected: json.RawMessage(`32.0`)},
		},
		"one nested value spelled twice": {
			{Arguments: a.cases[0].Arguments, Expected: json.RawMessage(`{"m":[100]}`)},
			{Arguments: a.cases[1].Arguments, Expected: json.RawMessage(`{"m":[1e2]}`)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			submission := a.submission()
			submission.Cases = cases
			o, store := toolFixture(t, authoring(submission))
			publishGap(t, context.Background(), newTaskScope(o), gapProposal())
			if attempt := oneAttempt(t, store); attempt.Reason != "fewer than two different expected results" || nodesOfType(store, registrationType) != 0 {
				t.Fatalf("unexpected record %+v", attempt)
			}
		})
	}
}

func TestCaseWithoutExpectedResultNeverQualifies(t *testing.T) {
	t.Parallel()
	contract := Tool{Version: 2, Name: "only_two", Description: "Returns two for two.", Schema: objectSchema(map[string]Schema{"n": {Type: "integer"}}, "n")}
	for _, test := range []struct {
		name            string
		first           json.RawMessage
		outcome, reason string
		registrations   int
	}{
		{"absent", nil, "failed", "case states no expected result", 0},
		{"explicit null", stated(nil), "qualified", "", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			submission := toolSubmission{Outcome: "tool", Contract: &contract, Source: "def run(args):\n if args['n'] == 2:\n  return 2", Cases: []toolCase{{Arguments: map[string]any{"n": 1}, Expected: test.first}, {Arguments: map[string]any{"n": 2}, Expected: stated(2)}}}
			o, store := toolFixture(t, authoring(submission))
			publishGap(t, context.Background(), newTaskScope(o), gapProposal())
			attempt := oneAttempt(t, store)
			if attempt.Outcome != test.outcome || attempt.Reason != test.reason || (attempt.Case != nil) != (test.registrations == 0) || attempt.Case != nil && *attempt.Case != 0 {
				t.Fatalf("unexpected record %+v", attempt)
			}
			if nodesOfType(store, registrationType) != test.registrations || strings.Contains(string(attempt.Submission), `"expected":null`) != (test.first != nil) {
				t.Fatalf("registrations %d, evidence %s", nodesOfType(store, registrationType), attempt.Submission)
			}
		})
	}
}

func TestNameRegisteredDuringGenerationIsRefused(t *testing.T) {
	t.Parallel()
	a := runLength()
	var o *Operator
	var store *operatorFixtureStore
	var administrators int64
	o, store = toolFixture(t, func(r completion.Request) (completion.Result, bool) {
		if offeredTool(r) == "tool_source_submission" {
			administrators, _ = plantRegistration(t, store, o, a.contract(), a.source, "active")
		}
		return authored(r, a.submission())
	})
	publishGap(t, context.Background(), newTaskScope(o), gapProposal())
	attempt := oneAttempt(t, store)
	if administrators == 0 || attempt.Outcome != "failed" || attempt.Reason != "tool name is already registered" || len(attempt.Submission) == 0 {
		t.Fatalf("unexpected record %+v", attempt)
	}
	if offered := readRegistry(t, o).eligible(); len(offered) != 1 || offered[0].id != administrators {
		t.Fatalf("the administrator's tool is not the one offered: %+v", offered)
	}
}

func TestUndecodableToolSubmissionIsKeptAsEvidence(t *testing.T) {
	t.Parallel()
	a := runLength()
	contract := jsonValue(a.contract()).(map[string]any)
	extended := maps.Clone(contract)
	extended["flavour"] = "sweet"
	for _, test := range []struct {
		name, reason, violation, kept string
		contract                      map[string]any
		cases                         []any
	}{
		{"unknown contract field", "tool_input", "property specification: unknown property: flavour", `"flavour":"sweet"`, extended, []any{}},
		{"misspelled case key", "invalid_submission", "", `"expect":"q1"`, contract, []any{map[string]any{"arguments": map[string]any{"text": "q"}, "expect": "q1"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store := toolFixture(t, func(r completion.Request) (completion.Result, bool) {
				if offeredTool(r) == "tool_contract_submission" {
					return taskSubmission("tool_contract_submission", map[string]any{"outcome": "tool", "reason": "", "specification": test.contract, "tests": test.cases}), true
				}
				return authored(r, a.submission())
			})
			publishGap(t, context.Background(), newTaskScope(o), gapProposal())
			attempt := oneAttempt(t, store)
			if attempt.Outcome != "failed" || attempt.Reason != test.reason || attempt.Violation != test.violation || !strings.Contains(string(attempt.Submission), test.kept) || nodesOfType(store, registrationType) != 0 {
				t.Fatalf("unexpected record %+v %s", attempt, attempt.Submission)
			}
		})
	}
}

func TestSubmissionWithoutContractIsRefused(t *testing.T) {
	t.Parallel()
	o, store, _ := groundingFixture(t, authoring(runLength().submission()))
	b := ToolGeneratorBlueprintV3(o.Profile.Thinking)
	for i, node := range b.Nodes {
		if node.Symbol == "finish" {
			step := node.Body.(Step)
			step.Output = map[string]any{"submission": map[string]any{"outcome": "tool", "contract": nil, "code": carried("code")}}
			b.Nodes[i].Body = step
		}
	}
	o, err := pinToolGenerator(t, o, store, b)
	if err != nil {
		t.Fatal(err)
	}
	publishGap(t, context.Background(), newTaskScope(o), gapProposal())
	attempt := oneAttempt(t, store)
	if attempt.Reason != "contract is not listable or names a catalogue tool" || !strings.Contains(string(attempt.Submission), `"contract":null`) {
		t.Fatalf("unexpected record %+v %s", attempt, attempt.Submission)
	}
}

type registryReadStore struct {
	*operatorFixtureStore
	failAt, reads int
	blocked       bool
}

func (s *registryReadStore) ToolRegistrations(ctx context.Context, root int64) ([]RegistryNode, error) {
	s.reads++
	if s.reads != s.failAt {
		return s.operatorFixtureStore.ToolRegistrations(ctx, root)
	}
	if s.blocked {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return nil, errInjected
}

func TestFailedRegistryReadIsRecordedWithItsCause(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name       string
		failAt     int
		blocked    bool
		reason     string
		calls      int
		submission bool
	}{
		{"before the generator", 1, false, "registry_unavailable", 0, false},
		{"after the generator", 2, false, "registry_unavailable", 1, true},
		{"window closes before the generator", 1, true, windowClosed, 0, false},
		{"window closes after the generator", 2, true, windowClosed, 1, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			o, store := toolFixture(t, func(r completion.Request) (completion.Result, bool) {
				if offeredTool(r) == "tool_contract_submission" {
					calls++
				}
				return authored(r, runLength().submission())
			})
			o.Store = &registryReadStore{operatorFixtureStore: store, failAt: test.failAt, blocked: test.blocked}
			scope := newTaskScope(o)
			publishGap(t, deadlineIn(t, 600*time.Millisecond), scope, gapProposal())
			attempt := oneAttempt(t, store)
			if attempt.Outcome != "failed" || attempt.Reason != test.reason || calls != test.calls || (len(attempt.Submission) > 0) != test.submission || scope.repair != nil {
				t.Fatalf("unexpected record %+v calls=%d note=%v", attempt, calls, scope.repair)
			}
		})
	}
}

type expiringStore struct {
	*operatorFixtureStore
	stall bool
}

func (s expiringStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
}

func (s expiringStore) OperatorNode(ctx context.Context, id int64) (RegistryNode, bool, error) {
	if ctx.Err() != nil {
		return RegistryNode{}, false, ctx.Err()
	}
	n, ok, err := s.operatorFixtureStore.OperatorNode(ctx, id)
	if s.stall && n.Type == registrationType && n.Content != "" {
		<-ctx.Done()
	}
	return n, ok, err
}

func TestAttemptRecordIsWrittenAfterTheWindowClosed(t *testing.T) {
	t.Parallel()
	o, store := toolFixture(t, authoring(runLength().submission()))
	o.Store = expiringStore{operatorFixtureStore: store, stall: true}
	scope := newTaskScope(o)
	publishGap(t, deadlineIn(t, 900*time.Millisecond), scope, gapProposal())
	attempt := oneAttempt(t, store)
	reason, ids := noteOf(scope.repair)
	want := []int64{nodeOf(t, store, toolCodeType), nodeOf(t, store, registrationType), nodeOf(t, store, toolAttemptType)}
	if attempt.Outcome != "qualified" || reason != "the tool registration was not confirmed" || !slices.Equal(ids, want) || store.owners[want[1]].Status != "" {
		t.Fatalf("record %+v note %q %v want %v", attempt, reason, ids, want)
	}
}

func TestFailedGapWriteStartsNoGeneration(t *testing.T) {
	t.Parallel()
	calls := 0
	o, store := toolFixture(t, func(r completion.Request) (completion.Result, bool) {
		if offeredTool(r) == "tool_contract_submission" {
			calls++
		}
		return authored(r, runLength().submission())
	})
	o.Store = faultOnKind{store, "content", "capability-gap", false}
	_, err := newTaskScope(o).publish(context.Background(), map[string]any{"action": "publish", "proposal": jsonValue(gapProposal())})
	if err == nil || nodesOfType(store, "capability-gap") != 1 {
		t.Fatalf("the gap write did not fail: %v", err)
	}
	if calls != 0 || len(attemptsOf(t, store)) != 0 {
		t.Fatalf("generation ran without a gap: calls=%d", calls)
	}
}

func TestToolQualificationRefusesUnusableSubmissionBeforeAnyRun(t *testing.T) {
	t.Parallel()
	a := runLength()
	for _, test := range []struct {
		name, reason string
		change       func(*toolSubmission)
	}{
		{"catalogue name", "contract is not listable or names a catalogue tool", func(s *toolSubmission) { s.Contract.Name = "select" }},
		{"blank source", "source is invalid", func(s *toolSubmission) { s.Source = " \n" }},
		{"arguments outside the schema", "case arguments do not satisfy the contract", func(s *toolSubmission) {
			s.Cases = []toolCase{a.cases[0], {Arguments: map[string]any{"other": "x"}, Expected: stated("x")}}
		}},
		{"unknown outcome", "invalid_submission", func(s *toolSubmission) { s.Outcome = "maybe" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			submission := a.submission()
			submission.Cases = slices.Clone(a.cases)
			test.change(&submission)
			o, store := toolFixture(t, authoring(submission))
			shimmedPython(t, o, "raise SystemExit('nothing may run')")
			publishGap(t, context.Background(), newTaskScope(o), gapProposal())
			if attempt := oneAttempt(t, store); attempt.Outcome != "failed" || attempt.Reason != test.reason || nodesOfType(store, registrationType) != 0 {
				t.Fatalf("unexpected record %+v", attempt)
			}
		})
	}
}

func TestOversizedToolSubmissionWritesNoRegistryNode(t *testing.T) {
	t.Parallel()
	a := runLength()
	submission := a.submission()
	submission.Cases = []toolCase{{Arguments: map[string]any{"text": strings.Repeat("a", 6<<10)}, Expected: stated("a6144")}, {Arguments: map[string]any{"text": strings.Repeat("b", 6<<10)}, Expected: stated("b6144")}}
	submission.Source += "\n#" + strings.Repeat("x", 5<<10)
	o, store := toolFixture(t, authoring(submission))
	publishGap(t, context.Background(), newTaskScope(o), gapProposal())
	attempt := oneAttempt(t, store)
	if attempt.Outcome != "failed" || attempt.Reason != "submission exceeds the record bound" || attempt.Submission != nil {
		t.Fatalf("unexpected record %+v", attempt)
	}
	if nodesOfType(store, registrationType)+nodesOfType(store, toolCodeType) != 0 {
		t.Fatal("an oversized submission reached the registry")
	}
}

func TestExpectedValuesNeverReachTheSandbox(t *testing.T) {
	t.Parallel()
	a := runLength()
	o, store := toolFixture(t, authoring(a.submission()))
	log := t.TempDir() + "/inputs"
	shimmedPython(t, o, fmt.Sprintf("open(%q,'ab').write(raw+b'\\n')", log))
	publishGap(t, context.Background(), newTaskScope(o), gapProposal())
	if attempt := oneAttempt(t, store); attempt.Outcome != "qualified" {
		t.Fatalf("the cases did not run: %+v", attempt)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	inputs := string(raw)
	if strings.Count(inputs, `"phase":"tool"`) != len(a.cases) || !strings.Contains(inputs, `"text":"xxy"`) {
		t.Fatalf("the shim did not see the case runs: %s", inputs)
	}
	for _, c := range a.cases {
		if strings.Contains(inputs, strings.Trim(string(c.Expected), `"`)) {
			t.Fatalf("expected value %s reached the sandbox", c.Expected)
		}
	}
}

func TestSourceJudgementDoesNotReceiveCases(t *testing.T) {
	t.Parallel()
	a := runLength()
	var specify, write string
	registered := digitSum()
	o, store := toolFixture(t, func(r completion.Request) (completion.Result, bool) {
		switch offeredTool(r) {
		case "tool_contract_submission":
			specify = renderedOf(r)
		case "tool_source_submission":
			write = renderedOf(r)
		}
		return authored(r, a.submission())
	})
	plantRegistration(t, store, o, registered.contract(), registered.source, "active")
	publishGap(t, context.Background(), newTaskScope(o), gapProposal())
	if !strings.Contains(specify, registered.contract().Description) {
		t.Fatalf("the first judgement did not receive the registered tool: %s", specify)
	}
	if !strings.Contains(specify, "No available tool computes this.") || !strings.Contains(specify, `"contracts"`) || !strings.Contains(specify, `"select"`) {
		t.Fatalf("the first judgement did not receive the gap and the catalogue: %s", specify)
	}
	if !strings.Contains(write, a.contract().Description) {
		t.Fatalf("the source judgement did not receive the contract: %s", write)
	}
	for _, c := range a.cases {
		if strings.Contains(write, strings.Trim(string(c.Expected), `"`)) || strings.Contains(write, c.Arguments["text"].(string)) || strings.Contains(write, "cases") {
			t.Fatalf("the source judgement saw a case: %s", write)
		}
	}
}

func TestToolGenerationRunsOnlyWithinRemainingTaskBudget(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		used func(*TaskUsage)
		runs bool
		bare bool
	}{
		{"default visits at the need", func(u *TaskUsage) { u.Visits = 30 }, true, true},
		{"default visits below", func(u *TaskUsage) { u.Visits = 31 }, false, true},
		{"default model calls below", func(u *TaskUsage) { u.ModelCalls = 9 }, false, true},
		{"default dispatches below", func(u *TaskUsage) { u.Dispatches = 17 }, false, true},
		{"runs at the need", func(u *TaskUsage) { u.Runs = 4 }, true, false},
		{"runs below", func(u *TaskUsage) { u.Runs = 5 }, false, false},
		{"model calls at the need", func(u *TaskUsage) { u.ModelCalls = 12 }, true, false},
		{"model calls below", func(u *TaskUsage) { u.ModelCalls = 13 }, false, false},
		{"dispatches at the need", func(u *TaskUsage) { u.Dispatches = 28 }, true, false},
		{"dispatches below", func(u *TaskUsage) { u.Dispatches = 29 }, false, false},
		{"visits at the need", func(u *TaskUsage) { u.Visits = 56 }, true, false},
		{"visits below", func(u *TaskUsage) { u.Visits = 57 }, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store := toolFixture(t, authoring(runLength().submission()))
			if test.bare {
				b := ToolGeneratorBlueprintV3(o.Profile.Thinking)
				b.MaxVisits, b.MaxJudgements, b.MaxDispatches = 0, 0, 0
				var err error
				if o, err = pinToolGenerator(t, o, store, b); err != nil {
					t.Fatal(err)
				}
			}
			scope := newTaskScope(o)
			test.used(scope.budget)
			before := *scope.budget
			publishGap(t, context.Background(), scope, gapProposal())
			attempt := oneAttempt(t, store)
			if test.runs && attempt.Outcome != "qualified" {
				t.Fatalf("the generator did not run: %+v", attempt)
			}
			if !test.runs && (attempt.Outcome != "skipped" || *scope.budget != before || scope.repair != nil) {
				t.Fatalf("not skipped: %+v usage=%+v", attempt, *scope.budget)
			}
		})
	}
}

type requestLog struct {
	*operatorFixtureStore
	requests []string
}

func (s *requestLog) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	s.requests = append(s.requests, "create "+kind)
	return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
}
func (s *requestLog) OperatorNode(ctx context.Context, id int64) (RegistryNode, bool, error) {
	s.requests = append(s.requests, "read")
	return s.operatorFixtureStore.OperatorNode(ctx, id)
}
func (s *requestLog) SetProcessContent(ctx context.Context, id int64, body string) error {
	s.requests = append(s.requests, "write")
	return s.operatorFixtureStore.SetProcessContent(ctx, id, body)
}
func (s *requestLog) ToolRegistrations(ctx context.Context, root int64) ([]RegistryNode, error) {
	s.requests = append(s.requests, "registrations")
	return s.operatorFixtureStore.ToolRegistrations(ctx, root)
}

func TestGapNearTaskDeadlineAddsNoStoreRequest(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, pinned bool, left time.Duration) (*taskScope, []string, int) {
		calls := 0
		o, store := toolFixture(t, func(r completion.Request) (completion.Result, bool) {
			if offeredTool(r) == "tool_contract_submission" {
				calls++
			}
			return authored(r, toolSubmission{Outcome: "declined", Reason: "no"})
		})
		if !pinned {
			o.Profile.ToolGenerator = Member{}
		}
		log := &requestLog{operatorFixtureStore: store}
		o.Store = log
		scope := newTaskScope(o)
		publishGap(t, deadlineIn(t, left), scope, gapProposal())
		return scope, log.requests, calls
	}
	t.Run("inside the last three minutes", func(t *testing.T) {
		t.Parallel()
		_, without, _ := run(t, false, -time.Second)
		scope, with, calls := run(t, true, -time.Second)
		reason, ids := noteOf(scope.repair)
		if !slices.Equal(with, without) || calls != 0 || reason != "less than 3 minutes remain before the task deadline" || ids != nil {
			t.Fatalf("requests %v want %v calls=%d note=%q %v", with, without, calls, reason, ids)
		}
	})
	t.Run("just over three minutes", func(t *testing.T) {
		t.Parallel()
		scope, _, calls := run(t, true, 30*time.Second)
		if calls != 1 || scope.repair != nil {
			t.Fatalf("the generator did not start: calls=%d note=%v", calls, scope.repair)
		}
	})
}

type slowSourceStore struct{ *operatorFixtureStore }

func (s slowSourceStore) SetProcessTextContent(ctx context.Context, _ int64, _ string) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestToolGenerationWindowClosesBeforeTheTaskDeadline(t *testing.T) {
	t.Parallel()
	const window = 2500 * time.Millisecond
	a := runLength()
	slow := a.submission()
	slow.Source = "import time\ndef run(args):\n time.sleep(0.4)\n return args['text']"
	slow.Cases = nil
	for i := range 40 {
		text := strings.Repeat("z", i+1)
		slow.Cases = append(slow.Cases, toolCase{Arguments: map[string]any{"text": text}, Expected: stated(text)})
	}
	for _, test := range []struct {
		name            string
		submission      toolSubmission
		slowModel       bool
		slowStore       bool
		outcome, reason string
	}{
		{name: "slow generator", submission: a.submission(), slowModel: true, outcome: "failed", reason: windowClosed},
		{name: "many slow cases", submission: slow, outcome: "failed", reason: windowClosed},
		{name: "slow registry writes", submission: a.submission(), slowStore: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store := toolFixture(t, authoring(test.submission))
			o.Store = expiringStore{operatorFixtureStore: store}
			if test.slowModel {
				inner := o.Engine.Model
				o.Engine.Model = completionModel(func(ctx context.Context, r completion.Request) (completion.Result, error) {
					if offeredTool(r) == "tool_contract_submission" {
						<-ctx.Done()
						return completion.Result{}, ctx.Err()
					}
					return inner.Complete(ctx, r)
				})
			}
			if test.slowStore {
				o.Store = slowSourceStore{store}
			}
			ctx := deadlineIn(t, window)
			response, err := NewTaskController(ctx, o).Start(context.Background(), TaskRequest{Task: a.task, Parameters: map[string]any{}})
			if err != nil || response.Outcome != "missing_capability" || ctx.Err() != nil {
				t.Fatalf("%v %+v %v", err, response, ctx.Err())
			}
			receipt, _ := storedReceiptOf(t, store, response.RunID)
			if receipt.Outcome != "missing_capability" {
				t.Fatalf("receipt %+v", receipt)
			}
			if !test.slowStore {
				if attempt := oneAttempt(t, store); attempt.Outcome != test.outcome || attempt.Reason != test.reason || response.Repair != nil {
					t.Fatalf("unexpected record %+v note=%v", attempt, response.Repair)
				}
				return
			}
			want := hashJSON(map[string]any{"phase": "tool_generation", "reason": "the tool registration was not confirmed", "repairIds": []int64{nodeOf(t, store, toolCodeType)}})
			if hashJSON(response.Repair) != want || hashJSON(receipt.Repair) != want {
				t.Fatalf("note=%v receipt=%v", response.Repair, receipt.Repair)
			}
		})
	}
}

type afterGapStore struct {
	*operatorFixtureStore
	failAt, seen int
	sticky       bool
	written      int64
	armed        bool
}

var errInjected = fmt.Errorf("injected store failure")

func (s *afterGapStore) fails() bool {
	if !s.armed {
		return false
	}
	s.seen++
	return s.seen == s.failAt || s.sticky && s.seen > s.failAt
}
func (s *afterGapStore) OperatorNode(ctx context.Context, id int64) (RegistryNode, bool, error) {
	if s.fails() {
		return RegistryNode{}, false, errInjected
	}
	n, ok, err := s.operatorFixtureStore.OperatorNode(ctx, id)
	s.armed = s.armed || id == s.written
	return n, ok, err
}
func (s *afterGapStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	if s.fails() {
		return 0, errInjected
	}
	return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
}
func (s *afterGapStore) SetProcessContent(ctx context.Context, id int64, body string) error {
	if s.fails() {
		return errInjected
	}
	if s.owners[id].Type == "capability-gap" {
		s.written = id
	}
	return s.operatorFixtureStore.SetProcessContent(ctx, id, body)
}
func (s *afterGapStore) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	if s.fails() {
		return errInjected
	}
	return s.operatorFixtureStore.SetProcessTextContent(ctx, id, body)
}
func (s *afterGapStore) LinkProcessNodes(ctx context.Context, edge Edge) error {
	if s.fails() {
		return errInjected
	}
	return s.operatorFixtureStore.LinkProcessNodes(ctx, edge)
}
func (s *afterGapStore) SetTaskStatus(ctx context.Context, id int64, status string) error {
	if s.fails() {
		return errInjected
	}
	return s.operatorFixtureStore.SetTaskStatus(ctx, id, status)
}
func (s *afterGapStore) ToolRegistrations(ctx context.Context, root int64) ([]RegistryNode, error) {
	if s.fails() {
		return nil, errInjected
	}
	return s.operatorFixtureStore.ToolRegistrations(ctx, root)
}
func (s *afterGapStore) Links(ctx context.Context, id int64) ([]Edge, error) {
	if s.fails() {
		return nil, errInjected
	}
	return s.operatorFixtureStore.Links(ctx, id)
}

func TestStoreFailureAfterGapKeepsOutcomeAndIsVisible(t *testing.T) {
	t.Parallel()
	a := runLength()
	failing := a.submission()
	failing.Source = "def run(args):\n return 'no'"
	for _, test := range []struct {
		outcome    string
		submission toolSubmission
		runs       int
		minimum    int
	}{
		{"skipped", a.submission(), taskRunLimit, 4},
		{"declined", toolSubmission{Outcome: "declined", Reason: "no"}, 0, 10},
		{"failed", failing, 0, 10},
		{"qualified", a.submission(), 0, 20},
	} {
		t.Run(test.outcome, func(t *testing.T) {
			t.Parallel()
			o, store := toolFixture(t, authoring(test.submission))
			nodes, owners, edges := maps.Clone(store.nodes), maps.Clone(store.owners), slices.Clone(store.edges)
			for _, sticky := range []bool{false, true} {
				for failAt := 1; ; failAt++ {
					store.nodes, store.owners, store.edges = maps.Clone(nodes), maps.Clone(owners), slices.Clone(edges)
					faulty := &afterGapStore{operatorFixtureStore: store, failAt: failAt, sticky: sticky}
					o.Store = faulty
					scope := newTaskScope(o)
					scope.budget.Runs = test.runs
					publishGap(t, context.Background(), scope, gapProposal())
					reason, _ := noteOf(scope.repair)
					attempts := attemptsOf(t, store)
					if reason == "" {
						if len(attempts) != 1 || !linked(store, nodeOf(t, store, toolAttemptType), nodeOf(t, store, "capability-gap")) {
							t.Fatalf("sticky=%v request %d left neither a record nor a note: %+v", sticky, failAt, attempts)
						}
						if attempts[0].Outcome == "qualified" && store.owners[nodeOf(t, store, registrationType)].Status != "active" {
							t.Fatalf("sticky=%v request %d: activation unconfirmed without a note", sticky, failAt)
						}
					}
					if faulty.seen < failAt {
						if reason != "" || len(attempts) != 1 || attempts[0].Outcome != test.outcome || faulty.seen < test.minimum {
							t.Fatalf("control sweep: %d requests, note %q, %+v", faulty.seen, reason, attempts)
						}
						break
					}
				}
			}
			o.Store = store
			store.nodes, store.owners, store.edges = maps.Clone(nodes), maps.Clone(owners), slices.Clone(edges)
			o.Profile.ToolGenerator = Member{}
			scope := newTaskScope(o)
			publishGap(t, context.Background(), scope, gapProposal())
			if scope.repair != nil || len(attemptsOf(t, store)) != 0 {
				t.Fatal("generation off left a record or a note")
			}
		})
	}
}

type faultOnKind struct {
	*operatorFixtureStore
	operation, kind string
	applied         bool
}

func (s faultOnKind) hits(operation string, id int64) bool {
	return s.operation == operation && s.owners[id].Type == s.kind
}
func (s faultOnKind) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	if s.operation == "create" && kind == s.kind {
		return 0, errInjected
	}
	return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
}
func (s faultOnKind) SetProcessContent(ctx context.Context, id int64, body string) error {
	if s.hits("content", id) {
		return errInjected
	}
	return s.operatorFixtureStore.SetProcessContent(ctx, id, body)
}
func (s faultOnKind) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	return s.SetProcessContent(ctx, id, body)
}
func (s faultOnKind) LinkProcessNodes(ctx context.Context, edge Edge) error {
	if s.hits("link", edge.Source) {
		return errInjected
	}
	return s.operatorFixtureStore.LinkProcessNodes(ctx, edge)
}
func (s faultOnKind) SetTaskStatus(ctx context.Context, id int64, status string) error {
	if !s.hits("status", id) {
		return s.operatorFixtureStore.SetTaskStatus(ctx, id, status)
	}
	if s.applied {
		if err := s.operatorFixtureStore.SetTaskStatus(ctx, id, status); err != nil {
			return err
		}
	}
	return errInjected
}

func TestGeneratedToolPublicationInterruptions(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, operation, kind string
		applied               bool
		noted                 []string
		attempts              int
		status                string
		declined              bool
	}{
		{"declined record not filled", "content", toolAttemptType, false, []string{toolAttemptType}, 0, "none", true},
		{"code node not created", "create", toolCodeType, false, nil, 0, "none", false},
		{"code node not filled", "content", toolCodeType, false, []string{toolCodeType}, 0, "none", false},
		{"registration not created", "create", registrationType, false, []string{toolCodeType}, 0, "none", false},
		{"registration not linked", "link", registrationType, false, []string{toolCodeType, registrationType}, 0, "", false},
		{"attempt record not filled", "content", toolAttemptType, false, []string{toolCodeType, registrationType, toolAttemptType}, 0, "", false},
		{"activation refused", "status", registrationType, false, []string{toolCodeType, registrationType, toolAttemptType}, 1, "", false},
		{"activation unknown", "status", registrationType, true, []string{toolCodeType, registrationType, toolAttemptType}, 1, "active", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			submission, want := runLength().submission(), "the tool registration was not confirmed"
			if test.declined {
				submission, want = toolSubmission{Outcome: "declined", Reason: "no"}, "the attempt record was not confirmed"
			}
			o, store := toolFixture(t, authoring(submission))
			o.Store = faultOnKind{store, test.operation, test.kind, test.applied}
			scope := newTaskScope(o)
			publishGap(t, context.Background(), scope, gapProposal())
			reason, ids := noteOf(scope.repair)
			named := []int64(nil)
			for _, kind := range test.noted {
				named = append(named, nodeOf(t, store, kind))
			}
			if reason != want || !slices.Equal(ids, named) {
				t.Fatalf("note %q %v want %q %v", reason, ids, want, named)
			}
			status := "none"
			for _, n := range store.owners {
				if n.Type == registrationType {
					status = n.Status
				}
			}
			if status != test.status || len(attemptsOf(t, store)) != test.attempts {
				t.Fatalf("status %q attempts %d", status, len(attemptsOf(t, store)))
			}
		})
	}
}

func TestToolGeneratorPinRole(t *testing.T) {
	t.Parallel()
	o, store, _ := groundingFixture(t, nil)
	changed := func(change func(*Blueprint)) Blueprint {
		b := ToolGeneratorBlueprintV3(o.Profile.Thinking)
		change(&b)
		return b
	}
	builtin := func(tool Tool) Blueprint {
		return changed(func(b *Blueprint) {
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "extra", Type: "process-tool", Name: "extra", Body: tool})
			b.Edges = append(b.Edges, DraftEdge{From: "extra", To: "specify", Role: "tool"})
		})
	}
	finder := Tool{Version: 2, Name: "find", Description: "find", Builtin: "find_process", Schema: objectSchema(map[string]Schema{"query": {Type: "string"}}, "query")}
	if _, err := pinToolGenerator(t, o, store, changed(func(*Blueprint) {})); err != nil {
		t.Fatalf("the unchanged generator was refused: %v", err)
	}
	for name, b := range map[string]Blueprint{
		"the operator's builtin": builtin(finder),
		"the caller builtin":     builtin(AskTool()),
		"a data builtin":         builtin(Tool{Version: 2, Name: "other", Description: "other", Builtin: "read_node", Schema: unrestrictedObject()}),
		"a model override": changed(func(b *Blueprint) {
			for i, node := range b.Nodes {
				if node.Symbol == "write" {
					step := node.Body.(Step)
					step.Model = "other"
					b.Nodes[i].Body = step
				}
			}
		}),
		"another input":  changed(func(b *Blueprint) { b.Inputs["materials"] = Declaration{Type: "object"} }),
		"another output": changed(func(b *Blueprint) { b.Outputs = map[string]Declaration{"proposal": {Type: "object"}}; renameOutput(b) }),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := pinToolGenerator(t, o, store, b); asError(err, "").Code != "invalid_operator_config" {
				t.Fatalf("admitted: %v", err)
			}
		})
	}
	profile := o.Profile
	profile.ToolGenerator = Member{ID: o.Profile.Generator.ID}
	if _, err := NewOperator(context.Background(), o.Engine, store, profile, "fixture-credential", OutboundCredentials{}); asError(err, "").Code != "invalid_operator_config" {
		t.Fatalf("a partial pin was admitted: %v", err)
	}
	profile.ToolGenerator = Member{SHA256: o.Profile.Generator.SHA256}
	if _, err := NewOperator(context.Background(), o.Engine, store, profile, "fixture-credential", OutboundCredentials{}); asError(err, "").Code != "invalid_operator_config" {
		t.Fatalf("a pin without an id was admitted: %v", err)
	}
}

func TestToolGeneratorPinMayLieOutsideTheDefinitionRoot(t *testing.T) {
	t.Parallel()
	o, store := toolFixture(t, nil)
	pin := o.Profile.ToolGenerator
	moved := store.nodes[pin.ID]
	moved.RootNodeID = o.Profile.DefinitionRoot + 1000
	store.nodes[pin.ID] = moved
	held := store.owners[pin.ID]
	held.RootNodeID = moved.RootNodeID
	store.owners[pin.ID] = held
	if _, err := NewOperator(context.Background(), o.Engine, store, o.Profile, "fixture-credential", OutboundCredentials{}); err != nil {
		t.Fatalf("the pinned generator was not shared: %v", err)
	}
}

func renameOutput(b *Blueprint) {
	for i, node := range b.Nodes {
		if step, ok := node.Body.(Step); ok && step.Kind == "return" {
			step.Output = map[string]any{"proposal": step.Output.(map[string]any)["submission"]}
			b.Nodes[i].Body = step
		}
	}
}

func TestGenerateTool_ModelCallFails_RecordsAStatusOnlyWhereOneWasAnswered(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		failed   error
		recorded string
	}{
		{"status answered", &completion.StatusError{Status: 403}, `"modelStatus":403`},
		{"no status answered", errors.New("connection refused"), ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store := toolFixture(t, authoring(toolSubmission{Outcome: "declined", Reason: "needs judgement"}))
			answering := o.Engine.Model
			o.Engine.Model = completionModel(func(ctx context.Context, r completion.Request) (completion.Result, error) {
				if offeredTool(r) == "tool_contract_submission" {
					return completion.Result{}, test.failed
				}
				return answering.Complete(ctx, r)
			})
			publishGap(t, context.Background(), newTaskScope(o), gapProposal())
			if attempt := oneAttempt(t, store); attempt.Outcome != "failed" || attempt.Reason != "model_unavailable" {
				t.Fatalf("unexpected record %+v", attempt)
			}
			record := store.nodes[nodeOf(t, store, toolAttemptType)].Content
			if test.recorded == "" && strings.Contains(record, "modelStatus") || !strings.Contains(record, test.recorded) {
				t.Fatalf("record = %s", record)
			}
		})
	}
}
