//go:build integration

package process

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
)

type withdrawalRun struct {
	o           *Operator
	store       *operatorFixtureStore
	controller  *TaskController
	applied     algorithm
	draft       Blueprint
	submission  toolSubmission
	gap         bool
	offered     bool
	generations int
}

func newWithdrawalRun(t *testing.T, override func(completion.Request) (completion.Result, bool)) *withdrawalRun {
	t.Helper()
	r := &withdrawalRun{}
	r.o, r.store = toolFixture(t, func(request completion.Request) (completion.Result, bool) {
		if override != nil {
			if result, handled := override(request); handled {
				return result, true
			}
		}
		if offeredTool(request) != "workflow_submission" {
			return authored(request, r.submission)
		}
		if r.gap {
			return taskSubmission("workflow_submission", gapProposal()), true
		}
		r.generations++
		r.offered = strings.Contains(renderedOf(request), r.applied.contract().Description)
		if r.generations > 1 {
			proposal := gapProposal()
			proposal.Outcome = "needs_authority"
			return taskSubmission("workflow_submission", proposal), true
		}
		return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: r.applied.task, Examples: []string{}, Parameters: map[string]string{}, Blueprint: ptrBlueprint(r.draft)}), true
	})
	r.controller = NewTaskController(context.Background(), r.o)
	return r
}

func (r *withdrawalRun) start(t *testing.T, a algorithm) TaskEvent {
	t.Helper()
	event, err := r.controller.Start(context.Background(), TaskRequest{Task: a.task, Parameters: map[string]any{a.parameter: a.value}})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func (r *withdrawalRun) generate(t *testing.T, a algorithm, submission toolSubmission) int64 {
	t.Helper()
	before := map[int64]bool{}
	for id := range r.store.owners {
		before[id] = true
	}
	r.gap, r.submission = true, submission
	event := r.start(t, a)
	r.gap = false
	for id, n := range r.store.owners {
		if !before[id] && n.Type == registrationType && n.Status == "active" {
			return id
		}
	}
	t.Fatalf("no tool was generated: %+v %+v", event, attemptsOf(t, r.store))
	return 0
}

func (r *withdrawalRun) use(t *testing.T, a algorithm) (TaskEvent, taskReceipt) {
	t.Helper()
	event, receipt := r.run(t, a, a.workflow())
	if len(receipt.CodeTools) != 1 || receipt.CodeTools[0].Hash != Hash(a.source) {
		t.Fatalf("the tool did not run: %+v %+v", event, receipt)
	}
	return event, receipt
}

func (r *withdrawalRun) run(t *testing.T, a algorithm, draft Blueprint) (TaskEvent, taskReceipt) {
	t.Helper()
	r.applied, r.draft, r.generations = a, draft, 0
	event := r.start(t, a)
	receipt, _ := storedReceiptOf(t, r.store, event.RunID)
	return event, receipt
}

func (r *withdrawalRun) useBoth(t *testing.T, first, second algorithm) int64 {
	t.Helper()
	event, receipt := r.run(t, first, chained(first, second))
	sandbox := r.o.Engine.Python.Status()
	want := []taskCodeTool{{Hash: Hash(first.source), Sandbox: sandbox, Outcome: "completed"}, {Hash: Hash(second.source), Sandbox: sandbox, Outcome: "script_failed"}}
	if !slices.Equal(receipt.CodeTools, want) {
		t.Fatalf("both tools did not run: %+v", receipt.CodeTools)
	}
	return event.RunID
}

func chained(first, second algorithm) Blueprint {
	b := first.workflow()
	step := Step{Version: 2, Key: "again", Kind: "action", Input: map[string]any{second.parameter: argument("parameters." + first.parameter)}, Exports: map[string]any{"answer": observed("value")}}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "other", Type: "process-tool", Name: second.name, Body: second.contract()}, DraftNode{Symbol: "again", Type: "process-step", Name: "again", Body: step})
	b.Edges = []DraftEdge{{From: "tool", To: "apply", Role: "tool"}, {From: "other", To: "again", Role: "tool"}, {From: "apply", To: "again", Default: true}, {From: "again", To: "finish", Default: true}}
	return b
}

func (r *withdrawalRun) feedback(run int64, accepted bool) error {
	return r.o.Feedback(context.Background(), FeedbackRequest{RunID: run, Accepted: &accepted})
}

func nestedArguments(submission toolSubmission, depth int) toolSubmission {
	nest := []any{0}
	for range depth - 1 {
		nest = []any{nest}
	}
	contract := *submission.Contract
	contract.Schema = unrestrictedObject()
	submission.Contract = &contract
	cases := []toolCase{}
	for _, c := range submission.Cases {
		arguments := map[string]any{"nest": nest}
		for key, value := range c.Arguments {
			arguments[key] = value
		}
		cases = append(cases, toolCase{Arguments: arguments, Expected: c.Expected})
	}
	submission.Cases = cases
	return submission
}

func TestNegativeFeedbackRetiresGeneratedToolThatRan(t *testing.T) {
	t.Parallel()
	a := runLength()
	r := newWithdrawalRun(t, nil)
	registration := r.generate(t, a, a.submission())
	event, _ := r.use(t, a)
	if event.Outcome != "answered" || !r.offered {
		t.Fatalf("the generated tool was not used: %+v offered=%v", event, r.offered)
	}
	if err := r.feedback(event.RunID, true); err != nil || r.store.owners[registration].Status != "active" {
		t.Fatalf("positive feedback: %v status=%s", err, r.store.owners[registration].Status)
	}
	if err := r.feedback(event.RunID, false); err != nil {
		t.Fatal(err)
	}
	if status := r.store.owners[registration].Status; status != "retired" {
		t.Fatalf("status=%s", status)
	}
	r.generations, r.offered = 0, true
	r.start(t, a)
	if r.generations == 0 || r.offered {
		t.Fatalf("generations=%d offered=%v", r.generations, r.offered)
	}
}

func TestNegativeFeedbackRetiresToolWhoseAttemptRecordIsNotStrictlyReadable(t *testing.T) {
	t.Parallel()
	a := runLength()
	r := newWithdrawalRun(t, nil)
	registration := r.generate(t, a, nestedArguments(a.submission(), 60))
	if readable := attemptsOf(t, r.store); len(readable) != 0 {
		t.Fatalf("the record decodes strictly: %+v", readable)
	}
	event, _ := r.use(t, a)
	if err := r.feedback(event.RunID, false); err != nil || r.store.owners[registration].Status != "retired" {
		t.Fatalf("%v status=%s", err, r.store.owners[registration].Status)
	}
}

func TestNegativeFeedbackRetiresToolWhoseOutputExceededTheEvidenceBound(t *testing.T) {
	t.Parallel()
	a := runLength()
	a.source = "def run(args):\n return args['text'] * 1000"
	a.cases = []toolCase{{Arguments: map[string]any{"text": "x"}, Expected: stated(strings.Repeat("x", 1000))}, {Arguments: map[string]any{"text": "yz"}, Expected: stated(strings.Repeat("yz", 1000))}}
	r := newWithdrawalRun(t, nil)
	registration := r.generate(t, a, a.submission())
	event, _ := r.use(t, a)
	if event.Error == nil || event.Error.Code != "evidence_bound" {
		t.Fatalf("the output stayed within the bound: %+v", event)
	}
	if err := r.feedback(event.RunID, false); err != nil || r.store.owners[registration].Status != "retired" {
		t.Fatalf("%v status=%s", err, r.store.owners[registration].Status)
	}
}

func TestNegativeFeedbackKeepsAdministratorTool(t *testing.T) {
	t.Parallel()
	a := runLength()
	r := newWithdrawalRun(t, nil)
	generated := r.generate(t, a, a.submission())
	contract := a.contract()
	contract.Name = "administrator_run_length"
	administrator, err := RegisterTool(context.Background(), r.o.Store, r.o.Profile, ToolRegistration{Tool: contract, Source: a.source})
	if err != nil {
		t.Fatal(err)
	}
	event, _ := r.use(t, a)
	if err = r.feedback(event.RunID, false); err != nil {
		t.Fatal(err)
	}
	if r.store.owners[administrator.RegistrationID].Status != "active" || r.store.owners[generated].Status != "retired" {
		t.Fatalf("administrator=%s generated=%s", r.store.owners[administrator.RegistrationID].Status, r.store.owners[generated].Status)
	}
}

func TestNegativeFeedbackKeepsGeneratedToolThatDidNotRun(t *testing.T) {
	t.Parallel()
	a, other := runLength(), digitSum()
	r := newWithdrawalRun(t, nil)
	ran := r.generate(t, a, a.submission())
	idle := r.generate(t, other, other.submission())
	event, _ := r.use(t, a)
	if err := r.feedback(event.RunID, false); err != nil {
		t.Fatal(err)
	}
	if r.store.owners[ran].Status != "retired" || r.store.owners[idle].Status != "active" {
		t.Fatalf("ran=%s idle=%s", r.store.owners[ran].Status, r.store.owners[idle].Status)
	}
}

func TestNegativeFeedbackRetiresEveryGeneratedToolTheReceiptNames(t *testing.T) {
	t.Parallel()
	a, other, idle := runLength(), digitSum(), runLength()
	idle.name, idle.source = "idle_run_length", a.source+"\n"
	r := newWithdrawalRun(t, nil)
	contract := a.contract()
	contract.Name = "administrator_run_length"
	administrator, err := RegisterTool(context.Background(), r.o.Store, r.o.Profile, ToolRegistration{Tool: contract, Source: a.source})
	if err != nil {
		t.Fatal(err)
	}
	unused := r.generate(t, idle, idle.submission())
	first := r.generate(t, a, a.submission())
	twin := a
	twin.name = "twin_run_length"
	same := r.generate(t, twin, twin.submission())
	second := r.generate(t, other, other.submission())
	if err = r.feedback(r.useBoth(t, a, other), false); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]int64{"completed": first, "same source": same, "no value": second} {
		if status := r.store.owners[id].Status; status != "retired" {
			t.Errorf("%s: status=%s", name, status)
		}
	}
	for name, id := range map[string]int64{"administrator": administrator.RegistrationID, "did not run": unused} {
		if status := r.store.owners[id].Status; status != "active" {
			t.Errorf("%s: status=%s", name, status)
		}
	}
}

type withdrawalFaultStore struct {
	*operatorFixtureStore
	registration, code int64
	fault              string
}

func (s *withdrawalFaultStore) OperatorNode(ctx context.Context, id int64) (RegistryNode, bool, error) {
	if s.fault == "code read" && id == s.code {
		return RegistryNode{}, false, fmt.Errorf("fixture code read failure")
	}
	return s.operatorFixtureStore.OperatorNode(ctx, id)
}

func (s *withdrawalFaultStore) TaskRecords(ctx context.Context, kind string, root, target int64, count int, names ...string) ([]RegistryNode, error) {
	if s.fault == "attempt lookup" && kind == toolAttemptType {
		return nil, fmt.Errorf("fixture lookup failure")
	}
	return s.operatorFixtureStore.TaskRecords(ctx, kind, root, target, count, names...)
}

func (s *withdrawalFaultStore) SetTaskStatus(ctx context.Context, id int64, status string) error {
	if s.fault == "status write" && id == s.registration {
		return fmt.Errorf("fixture status failure")
	}
	return s.operatorFixtureStore.SetTaskStatus(ctx, id, status)
}

func registeredCode(t *testing.T, store *operatorFixtureStore, registration int64) int64 {
	t.Helper()
	var record toolRecord
	if err := decode(store.nodes[registration].Content, &record); err != nil {
		t.Fatal(err)
	}
	return record.Code.ID
}

func TestNegativeFeedbackResendCompletesInterruptedWithdrawal(t *testing.T) {
	t.Parallel()
	for _, fault := range []string{"registry listing", "code read", "attempt lookup", "status write"} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			a := runLength()
			r := newWithdrawalRun(t, nil)
			registration := r.generate(t, a, a.submission())
			event, receipt := r.use(t, a)
			faulty := &withdrawalFaultStore{operatorFixtureStore: r.store, registration: registration, code: registeredCode(t, r.store, registration), fault: fault}
			r.o.Store = faulty
			if fault == "registry listing" {
				r.store.fail = "registrations"
			}
			if err := r.feedback(event.RunID, false); err == nil {
				t.Fatal("the failed withdrawal was not returned")
			}
			if r.store.owners[receipt.DescriptorID].Status != "failed" || r.store.owners[registration].Status != "active" {
				t.Fatalf("process=%s tool=%s", r.store.owners[receipt.DescriptorID].Status, r.store.owners[registration].Status)
			}
			faulty.fault, r.store.fail = "", ""
			if err := r.feedback(event.RunID, false); err != nil || r.store.owners[registration].Status != "retired" {
				t.Fatalf("%v status=%s", err, r.store.owners[registration].Status)
			}
		})
	}
}

func TestNegativeFeedbackResendRetiresTheToolLeftAfterAPartialWithdrawal(t *testing.T) {
	t.Parallel()
	a, other := runLength(), digitSum()
	r := newWithdrawalRun(t, nil)
	first := r.generate(t, a, a.submission())
	second := r.generate(t, other, other.submission())
	run := r.useBoth(t, a, other)
	faulty := &withdrawalFaultStore{operatorFixtureStore: r.store, registration: second, fault: "status write"}
	r.o.Store = faulty
	if err := r.feedback(run, false); err == nil {
		t.Fatal("the failed withdrawal was not returned")
	}
	if r.store.owners[first].Status != "retired" || r.store.owners[second].Status != "active" {
		t.Fatalf("first=%s second=%s", r.store.owners[first].Status, r.store.owners[second].Status)
	}
	faulty.fault = ""
	if err := r.feedback(run, false); err != nil || r.store.owners[second].Status != "retired" {
		t.Fatalf("%v second=%s", err, r.store.owners[second].Status)
	}
}

func TestNegativeFeedbackWithoutCodeToolsDoesNotReadTheRegistry(t *testing.T) {
	t.Parallel()
	o, store, _ := operatorFixture(t, nil)
	result, receipt, _ := runReceipt(t, o, store)
	if result.Outcome != "answered" || len(receipt.CodeTools) != 0 {
		t.Fatalf("%+v %+v", result, receipt)
	}
	store.fail = "registrations"
	rejected := false
	if err := o.Feedback(context.Background(), FeedbackRequest{RunID: result.RunID, Accepted: &rejected}); err != nil {
		t.Fatal(err)
	}
}

func TestGroundingRejectionKeepsTheTool(t *testing.T) {
	t.Parallel()
	a := runLength()
	r := newWithdrawalRun(t, func(request completion.Request) (completion.Result, bool) {
		if offeredTool(request) != "assessment_submission" {
			return completion.Result{}, false
		}
		return taskSubmission("assessment_submission", map[string]any{"accepted": false, "grounded": false, "explanation": "Unsupported."}), true
	})
	registration := r.generate(t, a, a.submission())
	event, receipt := r.use(t, a)
	if event.Outcome == "answered" || r.store.owners[receipt.DescriptorID].Status != "failed" {
		t.Fatalf("the assessor did not reject: %+v process=%s", event, r.store.owners[receipt.DescriptorID].Status)
	}
	if status := r.store.owners[registration].Status; status != "active" {
		t.Fatalf("status=%s", status)
	}
}
