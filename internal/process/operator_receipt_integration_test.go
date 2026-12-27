//go:build integration

package process

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
)

const raisingSource = "def run(args):\n raise ValueError('secret-tool-output')"

func generating(blueprints ...Blueprint) func(completion.Request) (completion.Result, bool) {
	next := 0
	return func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) == 0 || r.Tools[0].Name != "workflow_submission" {
			return completion.Result{}, false
		}
		b := blueprints[min(next, len(blueprints)-1)]
		next++
		return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Summarize a supplied document", Examples: []string{}, Parameters: map[string]string{}, Blueprint: &b}), true
	}
}

func exporting(path string) Blueprint {
	b := generatedFixtureBlueprint()
	b.Nodes[0].Body.(map[string]any)["exports"] = map[string]any{"answer": observed(path)}
	return b
}

func raisingTool() Tool {
	tool := registeredSortTool()
	tool.Name = "raising_tool"
	return tool
}

func readingFrom(input any) Blueprint {
	b := generatedFixtureBlueprint()
	b.Nodes[0].Body.(map[string]any)["input"].(map[string]any)["task"] = input
	return b
}

func prompting(text string) Blueprint {
	b := generatedFixtureBlueprint()
	b.Nodes[1].Body = text
	return b
}

func approve(t *testing.T, o *Operator, store *operatorFixtureStore, sources ...string) {
	t.Helper()
	for _, source := range sources {
		id, err := store.CreateTaskNode(context.Background(), "process-step-code", "approved", o.Profile.DefinitionRoot, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err = store.SetProcessContent(context.Background(), id, source); err != nil {
			t.Fatal(err)
		}
		o.Profile.Snippets = append(o.Profile.Snippets, Member{ID: id, SHA256: Hash(source)})
	}
}

func handled(source, handler string) Blueprint {
	b := codingBlueprint(source)
	b.Exception = "handler"
	b.Nodes = append(b.Nodes,
		DraftNode{Symbol: "handler_code", Type: "process-step-code", Name: "handler_code", Body: handler},
		DraftNode{Symbol: "handler", Type: "process-step", Name: "handler", Body: Step{Version: 2, Key: "handler", Kind: "code", Input: map[string]any{}}})
	b.Edges = append(b.Edges, DraftEdge{From: "handler_code", To: "handler", Role: "code"})
	return b
}

func entries(failures []taskFailure) string {
	named := []string{}
	for _, failed := range failures {
		named = append(named, strings.TrimSpace(failed.Stage+" "+failed.Code+" "+failed.Step))
	}
	return strings.Join(named, ", ")
}

func codingBlueprint(source string) Blueprint {
	b := generatedFixtureBlueprint()
	b.MaxVisits, b.Entry = 1, "prepare"
	b.Nodes = append(b.Nodes,
		DraftNode{Symbol: "prepare_code", Type: "process-step-code", Name: "prepare_code", Body: source},
		DraftNode{Symbol: "prepare", Type: "process-step", Name: "prepare", Body: Step{Version: 2, Key: "prepare", Kind: "code", Input: map[string]any{}}})
	b.Edges = append(b.Edges, DraftEdge{From: "prepare_code", To: "prepare", Role: "code"}, DraftEdge{From: "prepare", To: "summarize", Name: "next"})
	return b
}

func taskRuns(store *operatorFixtureStore) int {
	count := 0
	for _, node := range store.nodes {
		if node.Type == "task-run" {
			count++
		}
	}
	return count
}

func storedReceiptOf(t *testing.T, store *operatorFixtureStore, id int64) (taskReceipt, string) {
	t.Helper()
	body := store.nodes[id].Content
	var receipt taskReceipt
	if id <= 0 || decode(body, &receipt) != nil {
		t.Fatalf("no readable receipt %d: %q", id, body)
	}
	return receipt, body
}

func runReceipt(t *testing.T, o *Operator, store *operatorFixtureStore) (TaskResponse, taskReceipt, string) {
	t.Helper()
	result := o.Run(context.Background(), TaskRequest{Task: "Summarize the document", Parameters: map[string]any{}})
	receipt, body := storedReceiptOf(t, store, result.RunID)
	return result, receipt, body
}

func TestReceiptKeepsChildFailureReason(t *testing.T) {
	t.Parallel()
	refused := generatedFixtureBlueprint()
	refused.Nodes = append(refused.Nodes, DraftNode{Symbol: "arbitrary", Type: "process-step-code", Name: "arbitrary", Body: "import os"})
	for _, test := range []struct {
		name      string
		override  func(completion.Request) (completion.Result, bool)
		stage     string
		code      string
		message   string
		step      string
		processed bool
	}{
		{"binding through a non-object", generating(exporting("reply.nothing")), "execution", "invalid_binding", "binding is not an object from result: reply.nothing", "summarize", true},
		{"missing transport", generating(readingFrom(carried("carried.value"))), "publication", "invalid_proposal", "a step reads a transport path that a step leading to it does not export (the entry step starts with none): carried.value", "summarize", false},
		{"missing argument", generating(readingFrom(argument("parameters.document.title"))), "execution", "invalid_binding", "binding path missing from argument: parameters.document.title", "summarize", true},
		{"long path", generating(exporting("reply." + strings.Repeat("a", 2000))), "execution", "invalid_binding", "binding is not an object from result: reply." + strings.Repeat("a", 468), "summarize", true},
		{"missing template value", generating(prompting("Summarize {{context.input.nothing}}")), "execution", "invalid_template", "binding path missing from template data: input.nothing", "summarize", true},
		{"tool error", generating(registeredToolBlueprint("sorter", raisingTool())), "execution", "invalid_binding", "binding path missing from result: value", "sort", true},
		{"invalid output", generating(exporting("")), "execution", "invalid_output", "output does not satisfy process declaration", "finish", true},
		{"refused draft", generating(refused), "publication", "invalid_proposal", "generated Python source is not an approved snippet", "", false},
		{"failed generator", func(r completion.Request) (completion.Result, bool) {
			return completion.Result{}, len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission"
		}, "generation", "no_answer", "model ended its turn without an answer (finish , reasoning 0 bytes)", "propose", true},
		{"oversize result", func(r completion.Request) (completion.Result, bool) {
			return completion.Result{Text: strings.Repeat("x", 9000)}, len(r.Tools) == 0
		}, "execution", "context_bound", "child result exceeds bounded operator transport", "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store, _ := operatorFixture(t, test.override)
			plantRegistration(t, store, o, raisingTool(), raisingSource, "active")
			result, receipt, _ := runReceipt(t, o, store)
			if result.Outcome != "failed" || len(receipt.Failures) == 0 {
				t.Fatalf("the failure did not happen or was not kept: %+v %+v", result, receipt.Failures)
			}
			first := receipt.Failures[0]
			if first.Stage != test.stage || first.Code != test.code || first.Message != test.message || first.Step != test.step {
				t.Fatalf("wrong reason: %+v", first)
			}
			if test.processed != (first.Process != nil && first.Process.ID > 0 && len(first.Process.Hash) == 64) {
				t.Fatalf("wrong process: %+v", first.Process)
			}
		})
	}
}

func TestUnreadableDraftIsNeverPublishedOrRun(t *testing.T) {
	t.Parallel()
	summarizing := generatedFixtureBlueprint()
	summarizing.Inputs["clarifications"] = Declaration{Type: "object"}
	for _, test := range []struct {
		name  string
		draft Blueprint
	}{{"draft with a model step", summarizing}, {"draft that sends a record", outboundLeaf(1)}} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			raw, err := json.Marshal(test.draft)
			if err != nil {
				t.Fatal(err)
			}
			at := strings.Index(string(raw), "}},{")
			if at < 0 {
				t.Fatalf("no nested object to leave open: %s", raw)
			}
			unreadable := string(raw[:at]) + string(raw[at+1:])
			if json.Valid([]byte(unreadable)) {
				t.Fatalf("still readable: %s", unreadable)
			}
			receiver := newTestReceiver(t, nil)
			generations, leafCalls := 0, 0
			base, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
				if len(r.Tools) == 0 {
					leafCalls++
					return completion.Result{}, false
				}
				if r.Tools[0].Name != "workflow_submission" {
					return completion.Result{}, false
				}
				generations++
				return taskSubmission("workflow_submission", map[string]any{"outcome": "propose", "explanation": "", "taskClass": "Handle a supplied note", "applicability": "", "exclusions": "", "examples": []string{}, "parameters": map[string]string{}, "blueprint": unreadable}), true
			})
			profile := base.Profile
			profile.Catalogue = []Tool{outboundTestTool()}
			profile.Outbound = &OutboundProfile{Test: OutboundTarget{URL: receiver.URL, Isolation: "throwaway fixture sink"}}
			releaseHandbook(t, store, &profile, 3, "grounding-v1")
			operator, err := NewOperator(context.Background(), base.Engine, store, profile, "fixture-credential", OutboundCredentials{Test: "receiver-credential"})
			if err != nil {
				t.Fatal(err)
			}
			receiver.trustedBy(operator.sender)
			definitions := func() (processes, steps int) {
				for _, node := range store.nodes {
					switch node.Type {
					case "process":
						processes++
					case "process-step":
						steps++
					}
				}
				return processes, steps
			}
			processes, steps := definitions()
			event, err := NewTaskController(context.Background(), operator).Start(context.Background(), TaskRequest{Task: "Handle my note", Parameters: map[string]any{"name": "Ada"}})
			if err != nil {
				t.Fatal(err)
			}
			receipt, _ := storedReceiptOf(t, store, event.RunID)
			if generations != 2 || event.Outcome != "failed" {
				t.Errorf("generations=%d event=%+v error=%v", generations, event.TaskResponse, event.Error)
			}
			if got := entries(receipt.Failures); got != "generation tool_input propose, generation tool_input propose" {
				t.Errorf("failures=%s", got)
			}
			if after, afterSteps := definitions(); after != processes || afterSteps != steps || len(descriptorStatuses(store)) != 0 {
				t.Errorf("processes=%d->%d steps=%d->%d descriptors=%v", processes, after, steps, afterSteps, descriptorStatuses(store))
			}
			if event.Usage.Executions != 0 || leafCalls != 0 {
				t.Errorf("executions=%d leaf calls=%d", event.Usage.Executions, leafCalls)
			}
			if sent := receiver.requests(); len(sent) != 0 {
				t.Errorf("the test target received %d requests", len(sent))
			}
		})
	}
}

func TestReceiptKeepsRefusedRecheck(t *testing.T) {
	t.Parallel()
	o, store, _ := operatorFixture(t, generating(registeredToolBlueprint("sorter", registeredSortTool())))
	registration := registerSort(t, o)
	first, _, _ := runReceipt(t, o, store)
	if first.Outcome != "answered" {
		t.Fatalf("the process to be refused never ran: %+v", first)
	}
	if _, err := RetireTool(context.Background(), o.Store, o.Profile, registration.RegistrationID); err != nil {
		t.Fatal(err)
	}
	_, receipt, _ := runReceipt(t, o, store)
	if len(receipt.Failures) == 0 {
		t.Fatal("refusal not kept")
	}
	refused := receipt.Failures[0]
	if refused.Stage != "execution" || refused.Code != "scope_denied" || refused.Process == nil || *refused.Process != *first.Process || receipt.Process != nil || receipt.CodeTools != nil {
		t.Fatalf("wrong refusal: %+v receipt=%+v", refused, receipt)
	}
}

func TestReceiptNamesProcessOfFailedPublication(t *testing.T) {
	t.Parallel()
	o, store, _ := operatorFixture(t, nil)
	store.fail = "status"
	_, receipt, body := runReceipt(t, o, store)
	if len(receipt.Failures) == 0 {
		t.Fatal("publication did not fail")
	}
	if got := entries(receipt.Failures); got != "publication registry_unavailable" {
		t.Fatalf("one failed publication gave %q", got)
	}
	failed := receipt.Failures[0]
	if failed.Process == nil || failed.Process.ID <= 0 || failed.Process.Hash != Hash(store.nodes[failed.Process.ID].Content) {
		t.Fatalf("failures=%+v", receipt.Failures)
	}
	if strings.Contains(body, "fixture lifecycle failure") {
		t.Fatalf("store error text reached the receipt: %s", body)
	}
}

func TestTaskReceiptNamesExecutedCodeTools(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		tool    Tool
		source  string
		outcome string
		answer  string
		sandbox string
	}{
		{"completed", registeredSortTool(), registeredSortSource, "completed", "answered", "landlock"},
		{"raised", raisingTool(), raisingSource, "script_failed", "failed", "landlock"},
		{"completed sealed", registeredSortTool(), registeredSortSource, "completed", "answered", "sealed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store, _ := operatorFixture(t, generating(registeredToolBlueprint("sorter", test.tool)))
			plantRegistration(t, store, o, test.tool, test.source, "active")
			o.Engine.Python.Sandbox = test.sandbox
			result, receipt, body := runReceipt(t, o, store)
			if !strings.Contains(body, `"sandbox":"`+test.sandbox+`"`) {
				t.Fatalf("the receipt does not name the sandbox: %s", body)
			}
			if result.Outcome != test.answer || len(receipt.CodeTools) != 1 || receipt.CodeTools[0] != (taskCodeTool{Hash: Hash(test.source), Sandbox: test.sandbox, Outcome: test.outcome}) {
				t.Fatalf("result=%+v tools=%+v", result, receipt.CodeTools)
			}
			if strings.Contains(body, "secret-tool-output") || strings.Contains(body, "a,aa,bb") {
				t.Fatalf("tool output reached the receipt: %s", body)
			}
		})
	}
}

func TestTaskReceiptNamesOnlyTheReportedExecution(t *testing.T) {
	t.Parallel()
	o, store, _ := operatorFixture(t, generating(registeredToolBlueprint("sorter", raisingTool()), registeredToolBlueprint("sorter", registeredSortTool())))
	registerSort(t, o)
	plantRegistration(t, store, o, raisingTool(), raisingSource, "active")
	result, receipt, _ := runReceipt(t, o, store)
	if result.Outcome != "answered" || result.Usage.Executions != 2 || len(receipt.Failures) != 1 {
		t.Fatalf("two executions did not happen: %+v %+v", result, receipt.Failures)
	}
	if len(receipt.CodeTools) != 1 || receipt.CodeTools[0].Hash != Hash(registeredSortSource) || *receipt.Process != *result.Process {
		t.Fatalf("receipt=%+v", receipt)
	}
}

func TestTaskReceiptOmitsCodeToolsWhenNoneRan(t *testing.T) {
	t.Parallel()
	o, store, _ := operatorFixture(t, nil)
	result, receipt, body := runReceipt(t, o, store)
	if result.Outcome != "answered" || receipt.Process == nil || *receipt.Process != *result.Process || !receipt.Generated {
		t.Fatalf("no child ran: %+v %+v", result, receipt)
	}
	if receipt.DescriptorHash != Hash(store.nodes[receipt.DescriptorID].Content) || !hasRecordLink(store.edges, result.RunID, receipt.DescriptorID) {
		t.Fatalf("receipt does not name the executed revision: %+v", receipt)
	}
	if _, reused, _ := runReceipt(t, o, store); reused.Generated || reused.DescriptorID != receipt.DescriptorID {
		t.Fatalf("reuse reported as generated: %+v", reused)
	}
	if strings.Contains(body, `"codeTools"`) || strings.Contains(body, `"failures"`) {
		t.Fatalf("successful receipt changed shape: %s", body)
	}
}

func TestEvidenceFailureReceiptNamesProcessAndCodeTools(t *testing.T) {
	t.Parallel()
	b := registeredToolBlueprint("sorter", registeredSortTool())
	b.Inputs["clarifications"] = Declaration{Type: "object"}
	again := b.Nodes[1].Body.(Step)
	again.Key, again.Input = "again", map[string]any{"items": []any{strings.Repeat("x", 5000)}}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "again", Type: "process-step", Name: "again", Body: again})
	b.Edges = []DraftEdge{{From: "sorter", To: "sort", Role: "tool"}, {From: "sorter", To: "again", Role: "tool"}, {From: "sort", To: "again", Default: true}, {From: "again", To: "finish", Default: true}}
	o, store, _ := groundingFixture(t, generating(b))
	registerSort(t, o)
	event := groundedTask(t, o)
	receipt, _ := storedReceiptOf(t, store, event.RunID)
	if event.Error == nil || event.Error.Code != "evidence_bound" || event.Process != nil {
		t.Fatalf("evidence capture did not fail as before: %+v", event)
	}
	if receipt.Process == nil || len(receipt.CodeTools) != 2 || receipt.CodeTools[0].Hash != Hash(registeredSortSource) {
		t.Fatalf("receipt=%+v", receipt)
	}
	if !receipt.Generated || receipt.DescriptorHash != Hash(store.nodes[receipt.DescriptorID].Content) || !hasRecordLink(store.edges, event.RunID, receipt.DescriptorID) {
		t.Fatalf("receipt does not name the executed revision: %+v", receipt)
	}
	if len(receipt.Failures) != 1 {
		t.Fatalf("one failed execution gave %d entries: %+v", len(receipt.Failures), receipt.Failures)
	}
	failed := receipt.Failures[0]
	if failed.Stage != "execution" || failed.Code != "evidence_bound" || failed.Step != "again" || failed.Process == nil || *failed.Process != *receipt.Process {
		t.Fatalf("failed=%+v", failed)
	}
	rejected := false
	if err := o.Feedback(context.Background(), FeedbackRequest{RunID: event.RunID, Accepted: &rejected}); err != nil {
		t.Fatalf("feedback on a receipt with failures and tools: %v", err)
	}
}

type deadlineStore struct {
	*operatorFixtureStore
	release      chan struct{}
	writeContext chan context.Context
}

func (s *deadlineStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	if kind == "task-run" {
		s.writeContext <- ctx
		<-s.release
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
}

func (s *deadlineStore) OperatorNode(ctx context.Context, id int64) (RegistryNode, bool, error) {
	if err := ctx.Err(); err != nil {
		return RegistryNode{}, false, err
	}
	return s.operatorFixtureStore.OperatorNode(ctx, id)
}

func (s *deadlineStore) SetProcessContent(ctx context.Context, id int64, body string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.operatorFixtureStore.SetProcessContent(ctx, id, body)
}

func (s *deadlineStore) LinkProcessNodes(ctx context.Context, edge Edge) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.operatorFixtureStore.LinkProcessNodes(ctx, edge)
}

func TestReceiptSurvivesTaskDeadlineAndCancel(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		code string
		stop func(*testing.T, *TaskController, string)
	}{
		{"task_expired", func(t *testing.T, c *TaskController, id string) {
			task, err := c.lookup(id)
			if err != nil {
				t.Fatal(err)
			}
			task.mu.Lock()
			task.deadline = time.Now().Add(-time.Second)
			task.mu.Unlock()
			if _, err = c.Get(id); err != nil {
				t.Fatal(err)
			}
		}},
		{"caller_cancelled", func(t *testing.T, c *TaskController, id string) {
			if _, err := c.Cancel(id); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.code, func(t *testing.T) {
			t.Parallel()
			o, base, _ := callerFixture(t, generating(func() Blueprint {
				b := generatedFixtureBlueprint()
				b.Inputs["clarifications"] = Declaration{Type: "object"}
				return b
			}()))
			store := &deadlineStore{operatorFixtureStore: base, release: make(chan struct{}), writeContext: make(chan context.Context, 1)}
			o.Store = store
			scripted := o.Engine.Model
			childRunning := make(chan struct{})
			o.Engine.Model = completionModel(func(ctx context.Context, r completion.Request) (completion.Result, error) {
				if len(r.Tools) > 0 {
					return scripted.Complete(ctx, r)
				}
				close(childRunning)
				<-ctx.Done()
				return completion.Result{}, ctx.Err()
			})
			c := NewTaskController(context.Background(), o)
			answered := make(chan TaskEvent, 1)
			go func() {
				event, _ := c.Start(context.Background(), TaskRequest{Task: "Summarize the document"})
				answered <- event
			}()
			<-childRunning
			c.mu.Lock()
			id := c.task.id
			c.mu.Unlock()
			test.stop(t, c, id)

			var event TaskEvent
			select {
			case event = <-answered:
			case <-time.After(2 * time.Second):
				t.Fatal("caller waited for the receipt write")
			}
			if event.Error == nil || event.Error.Code != test.code {
				t.Fatalf("event=%+v", event)
			}
			ctx := <-store.writeContext
			if until, bounded := ctx.Deadline(); ctx.Err() != nil || !bounded || time.Until(until) > 75*time.Second || time.Until(until) < 74*time.Second {
				t.Fatalf("receipt write is not on its own bounded time: %v %v", ctx.Err(), until)
			}
			if _, err := c.Start(context.Background(), TaskRequest{Task: "Another"}); err == nil || asError(err, "").Code != "task_busy" {
				t.Fatalf("slot freed before the receipt was written: %v", err)
			}
			close(store.release)
			finishCallerTask(t, c, id)
			final, _ := c.Get(id)
			receipt, _ := storedReceiptOf(t, base, final.RunID)
			if receipt.Outcome != "failed" || receipt.Process == nil || len(receipt.Failures) != 1 {
				t.Fatalf("receipt=%+v", receipt)
			}
			ended := receipt.Failures[0]
			if ended.Stage != "execution" || ended.Code != test.code || ended.Step != "summarize" || ended.Process == nil || *ended.Process != *receipt.Process {
				t.Fatalf("ended=%+v", ended)
			}
		})
	}
}

func TestReceiptNamesDeadlineOutsideAnyChild(t *testing.T) {
	t.Parallel()
	o, base, _ := callerFixture(t, nil)
	reached := make(chan struct{})
	o.Engine.Model = completionModel(func(ctx context.Context, _ completion.Request) (completion.Result, error) {
		close(reached)
		<-ctx.Done()
		return completion.Result{}, ctx.Err()
	})
	c := NewTaskController(context.Background(), o)
	go func() { _, _ = c.Start(context.Background(), TaskRequest{Task: "Summarize the document"}) }()
	<-reached
	c.mu.Lock()
	id := c.task.id
	c.mu.Unlock()
	if _, err := c.Cancel(id); err != nil {
		t.Fatal(err)
	}
	finishCallerTask(t, c, id)
	final, _ := c.Get(id)
	receipt, _ := storedReceiptOf(t, base, final.RunID)
	if len(receipt.Failures) != 1 || receipt.Failures[0].Stage != "control" || receipt.Failures[0].Code != "caller_cancelled" || receipt.Failures[0].Step != "query" {
		t.Fatalf("failures=%+v", receipt.Failures)
	}
}

type markerStore struct {
	*operatorFixtureStore
	marker int64
	read   func()
}

func (s *markerStore) OperatorNode(ctx context.Context, id int64) (RegistryNode, bool, error) {
	if id == s.marker && s.read != nil {
		s.read()
	}
	return s.operatorFixtureStore.OperatorNode(ctx, id)
}

func TestReceiptStatesStopAfterControlFinished(t *testing.T) {
	t.Parallel()
	silent := true
	propose := generating(func() Blueprint {
		b := generatedFixtureBlueprint()
		b.Inputs["clarifications"] = Declaration{Type: "object"}
		return b
	}())
	o, base, _ := callerFixture(t, func(r completion.Request) (completion.Result, bool) {
		if silent && len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
			silent = false
			return completion.Result{}, true
		}
		return propose(r)
	})
	marker, err := base.CreateTaskNode(context.Background(), "marker", "marker", o.Profile.DefinitionRoot, 0)
	if err != nil {
		t.Fatal(err)
	}
	control := OperatorBlueprintV3(o.Profile.Thinking)
	control.Outputs["marker"] = Declaration{Type: "nodeRef", NodeType: "marker"}
	for i, node := range control.Nodes {
		if step, ok := node.Body.(Step); ok && node.Symbol == "finish" {
			step.Output.(map[string]any)["marker"] = marker
			control.Nodes[i].Body = step
		}
	}
	publication, err := Import(context.Background(), &taskPublisher{operator: o, allocated: map[int64]bool{}}, control)
	if err != nil {
		t.Fatal(err)
	}
	o.Profile.Operator = Member{ID: publication.ProcessID, SHA256: Hash(base.nodes[publication.ProcessID].Content)}
	store := &markerStore{operatorFixtureStore: base, marker: marker}
	o.Store = store
	c := NewTaskController(context.Background(), o)
	stopped := make(chan string, 1)
	store.read = func() {
		c.mu.Lock()
		id := c.task.id
		c.mu.Unlock()
		if _, err := c.Cancel(id); err != nil {
			t.Error(err)
		}
		stopped <- id
	}
	if _, err = c.Start(context.Background(), TaskRequest{Task: "Summarize the document"}); err != nil {
		t.Fatal(err)
	}
	var id string
	select {
	case id = <-stopped:
	default:
		t.Fatal("control never reached its output")
	}
	finishCallerTask(t, c, id)
	final, _ := c.Get(id)
	receipt, _ := storedReceiptOf(t, base, final.RunID)
	if receipt.Outcome != "failed" || receipt.Process == nil {
		t.Fatalf("receipt=%+v", receipt)
	}
	if got := entries(receipt.Failures); got != "generation no_answer propose, control caller_cancelled" {
		t.Fatalf("got %q", got)
	}
}

func TestReceiptKeepsOutcomeOfAStopDuringItsWrite(t *testing.T) {
	t.Parallel()
	o, base, _ := callerFixture(t, generating(func() Blueprint {
		b := generatedFixtureBlueprint()
		b.Inputs["clarifications"] = Declaration{Type: "object"}
		return b
	}()))
	store := &deadlineStore{operatorFixtureStore: base, release: make(chan struct{}), writeContext: make(chan context.Context, 1)}
	o.Store = store
	c := NewTaskController(context.Background(), o)
	answered := make(chan TaskEvent, 1)
	go func() {
		event, _ := c.Start(context.Background(), TaskRequest{Task: "Summarize the document"})
		answered <- event
	}()
	<-store.writeContext
	c.mu.Lock()
	id := c.task.id
	c.mu.Unlock()
	if _, err := c.Cancel(id); err != nil {
		t.Fatal(err)
	}
	var event TaskEvent
	select {
	case event = <-answered:
	case <-time.After(2 * time.Second):
		t.Fatal("caller waited for the receipt write")
	}
	if event.Error == nil || event.Error.Code != "caller_cancelled" {
		t.Fatalf("event=%+v", event)
	}
	close(store.release)
	finishCallerTask(t, c, id)
	final, _ := c.Get(id)
	receipt, _ := storedReceiptOf(t, base, final.RunID)
	if receipt.Outcome != "answered" || receipt.Failures != nil || taskRuns(base) != 1 {
		t.Fatalf("runs=%d receipt=%+v", taskRuns(base), receipt)
	}
}

type hangingStore struct {
	*operatorFixtureStore
	expire context.CancelFunc
}

func (s *hangingStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	if kind != "task-run" {
		return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
	}
	s.expire()
	<-ctx.Done()
	return 0, ctx.Err()
}

func TestSynchronousTaskAnswersAtDeadline(t *testing.T) {
	t.Parallel()
	o, base, _ := operatorFixture(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	o.Store = &hangingStore{operatorFixtureStore: base, expire: cancel}
	answered := make(chan TaskResponse, 1)
	go func() { answered <- o.Run(ctx, TaskRequest{Task: "Summarize the document"}) }()
	select {
	case result := <-answered:
		if ctx.Err() == nil || result.Outcome != "failed" || result.RunID != 0 || taskRuns(base) != 0 {
			t.Fatalf("result=%+v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("answer held past the deadline by the receipt write")
	}
}

func TestReceiptNamesControlFailure(t *testing.T) {
	t.Parallel()
	silent := func(tool string) func(completion.Request) bool {
		return func(r completion.Request) bool { return len(r.Tools) > 0 && r.Tools[0].Name == tool }
	}
	for _, test := range []struct {
		name   string
		silent func(completion.Request) bool
		drop   bool
		want   []string
	}{
		{"alone", silent("query_submission"), false, []string{"control query"}},
		{"after a recovered failure of the same kind", silent("assessment_submission"), true, []string{"generation propose", "control assess"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dropped := !test.drop
			o, store, _ := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
				if !dropped && silent("workflow_submission")(r) {
					dropped = true
					return completion.Result{}, true
				}
				return completion.Result{}, test.silent(r)
			})
			_, receipt, _ := runReceipt(t, o, store)
			got := []string{}
			for _, failed := range receipt.Failures {
				if failed.Code != "no_answer" || failed.Message != receipt.Failures[0].Message {
					t.Fatalf("failures=%+v", receipt.Failures)
				}
				got = append(got, failed.Stage+" "+failed.Step)
			}
			if strings.Join(got, ",") != strings.Join(test.want, ",") {
				t.Fatalf("got %v want %v", got, test.want)
			}
		})
	}
}

func TestReceiptKeepsRefusedCapability(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		tool    Tool
		code    string
		message string
	}{
		{"unknown tool", raisingTool(), "missing_capability", "tool is not in the inbound catalogue"},
		{"critical write", Tool{Version: 2, Name: "memorize", Description: "Write memory", Builtin: "memorize", Schema: unrestrictedObject()}, "needs_authority", "critical writes require a qualified authority route"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store, _ := operatorFixture(t, generating(registeredToolBlueprint("sorter", test.tool)))
			result, receipt, _ := runReceipt(t, o, store)
			if result.Outcome != test.code || len(receipt.Failures) != 1 {
				t.Fatalf("result=%+v failures=%+v", result, receipt.Failures)
			}
			if refused := receipt.Failures[0]; refused.Stage != "publication" || refused.Code != test.code || refused.Message != test.message {
				t.Fatalf("refused=%+v", refused)
			}
		})
	}
}

func TestReceiptOmitsInvalidParameterKey(t *testing.T) {
	t.Parallel()
	bound := readingFrom(argument("parameters.secret key"))
	for _, test := range []struct {
		name     string
		proposal Proposal
		message  string
	}{
		{"parameters list", Proposal{Parameters: map[string]string{"parameters.secret key": "Value"}, Blueprint: ptrBlueprint(generatedFixtureBlueprint())}, "a key in the proposal's `parameters` list is not a valid path"},
		{"argument binding", Proposal{Parameters: map[string]string{}, Blueprint: &bound}, "an argument binding in the blueprint is not a valid path"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store, _ := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
				proposal := test.proposal
				proposal.Outcome, proposal.TaskClass, proposal.Examples = "propose", "Summarize a supplied document", []string{}
				return taskSubmission("workflow_submission", proposal), len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission"
			})
			_, receipt, body := runReceipt(t, o, store)
			if len(receipt.Failures) == 0 || receipt.Failures[0].Stage != "publication" || receipt.Failures[0].Message != test.message {
				t.Fatalf("failures=%+v", receipt.Failures)
			}
			if strings.Contains(body, "secret key") {
				t.Fatalf("unchecked key reached the receipt: %s", body)
			}
		})
	}
}

func TestReceiptStepAndToolsOfAChildStoppedBetweenSteps(t *testing.T) {
	t.Parallel()
	const source = "def execute(c):\n return {'mode':'result','value':{}}\ndef traversal(c):\n return 'next'\n"
	for _, test := range []struct{ name, handler string }{
		{"no exception step", ""},
		{"exception step fails", "def execute(c):\n raise ValueError('no')\n"},
		{"exception step returns too much", "def execute(c):\n return {'mode':'result','value':{'answer':'x'*9000}}\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			b, sources := codingBlueprint(source), []string{source}
			if test.handler != "" {
				b, sources = handled(source, test.handler), append(sources, test.handler)
			}
			o, store, _ := operatorFixture(t, generating(b))
			approve(t, o, store, sources...)
			_, receipt, _ := runReceipt(t, o, store)
			if got := entries(receipt.Failures); got != "execution visit_limit, publication invalid_proposal" || receipt.CodeTools != nil {
				t.Fatalf("got %q tools=%+v", got, receipt.CodeTools)
			}
		})
	}
}

type unrecordedGapStore struct{ *operatorFixtureStore }

func (s unrecordedGapStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	if kind == "capability-gap" {
		return 0, errors.New("fixture gap failure")
	}
	return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
}

func TestReceiptKeepsOneEntryPerFailedOperation(t *testing.T) {
	t.Parallel()
	refused := generatedFixtureBlueprint()
	refused.Nodes = append(refused.Nodes, DraftNode{Symbol: "arbitrary", Type: "process-step-code", Name: "arbitrary", Body: "import os"})
	t.Run("refused capability whose gap record is lost", func(t *testing.T) {
		t.Parallel()
		o, base, _ := operatorFixture(t, generating(registeredToolBlueprint("sorter", raisingTool())))
		o.Store = unrecordedGapStore{base}
		_, receipt, _ := runReceipt(t, o, base)
		if got := entries(receipt.Failures); got != "publication missing_capability, publication invalid_proposal" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("refused publication after a failed generation", func(t *testing.T) {
		t.Parallel()
		silent := true
		propose := generating(refused)
		o, store, _ := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
			if silent && len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
				silent = false
				return completion.Result{}, true
			}
			return propose(r)
		})
		_, receipt, _ := runReceipt(t, o, store)
		if got := entries(receipt.Failures); got != "generation no_answer propose, publication invalid_proposal" {
			t.Fatalf("got %q", got)
		}
	})
}

type lostGapStore struct {
	*operatorFixtureStore
	gap int64
}

func (s *lostGapStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	id, err := s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
	if kind == "capability-gap" {
		s.gap = id
	}
	return id, err
}

func (s *lostGapStore) OperatorNode(ctx context.Context, id int64) (RegistryNode, bool, error) {
	if id == s.gap {
		return RegistryNode{}, false, errors.New("fixture readback failure")
	}
	return s.operatorFixtureStore.OperatorNode(ctx, id)
}

type unconfirmedWithdrawalStore struct{ *operatorFixtureStore }

func (s unconfirmedWithdrawalStore) SetTaskStatus(ctx context.Context, id int64, status string) error {
	if status == "failed" {
		return nil
	}
	return s.operatorFixtureStore.SetTaskStatus(ctx, id, status)
}

type cancellingWithdrawalStore struct {
	*operatorFixtureStore
	cancel func()
}

func (s cancellingWithdrawalStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	if kind == "process-feedback" {
		s.cancel()
	}
	return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
}

func clarified(b Blueprint) Blueprint {
	b.Inputs["clarifications"] = Declaration{Type: "object"}
	return b
}

func TestReceiptKeepsTheFailureThatEndedTheControl(t *testing.T) {
	t.Parallel()
	t.Run("refused capability whose gap record is not read back", func(t *testing.T) {
		t.Parallel()
		o, base, _ := groundingFixture(t, generating(clarified(registeredToolBlueprint("sorter", raisingTool()))))
		o.Store = &lostGapStore{operatorFixtureStore: base}
		event := groundedTask(t, o)
		receipt, _ := storedReceiptOf(t, base, event.RunID)
		if event.Error == nil || event.Error.Code != "registry_unavailable" {
			t.Fatalf("event=%+v", event)
		}
		if got := entries(receipt.Failures); got != "publication missing_capability, control registry_unavailable publish_draft" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("oversize output of a child that had already failed", func(t *testing.T) {
		t.Parallel()
		const source = "def execute(c):\n return {'mode':'result','value':{}}\ndef traversal(c):\n return 'next'\n"
		const handler = "def execute(c):\n return {'mode':'result','value':{'answer':'x'*9000}}\n"
		o, store, _ := groundingFixture(t, generating(clarified(handled(source, handler))))
		approve(t, o, store, source, handler)
		event := groundedTask(t, o)
		receipt, _ := storedReceiptOf(t, store, event.RunID)
		if event.Error == nil || event.Error.Code != "context_bound" {
			t.Fatalf("event=%+v", event)
		}
		if got := entries(receipt.Failures); got != "execution visit_limit, control context_bound run_child" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("unconfirmed withdrawal of a failed child", func(t *testing.T) {
		t.Parallel()
		o, base, _ := operatorFixture(t, generating(exporting("reply.nothing")))
		o.Store = unconfirmedWithdrawalStore{base}
		result, receipt, _ := runReceipt(t, o, base)
		if result.Error == nil || result.Error.Code != "registry_unavailable" {
			t.Fatalf("result=%+v", result)
		}
		if got := entries(receipt.Failures); got != "execution invalid_binding summarize, control registry_unavailable run_child" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("stop while a failed child is withdrawn", func(t *testing.T) {
		t.Parallel()
		o, base, _ := callerFixture(t, generating(clarified(exporting("reply.nothing"))))
		c := NewTaskController(context.Background(), o)
		stopped := make(chan string, 1)
		o.Store = cancellingWithdrawalStore{base, func() {
			c.mu.Lock()
			id := c.task.id
			c.mu.Unlock()
			if _, err := c.Cancel(id); err != nil {
				t.Error(err)
			}
			stopped <- id
		}}
		if _, err := c.Start(context.Background(), TaskRequest{Task: "Summarize the document"}); err != nil {
			t.Fatal(err)
		}
		var id string
		select {
		case id = <-stopped:
		default:
			t.Fatal("withdrawal never started")
		}
		finishCallerTask(t, c, id)
		final, _ := c.Get(id)
		receipt, _ := storedReceiptOf(t, base, final.RunID)
		if got := entries(receipt.Failures); got != "execution invalid_binding summarize, control caller_cancelled" {
			t.Fatalf("got %q", got)
		}
	})
}

func TestReceiptRecordsOnlyTheOperationThatFailed(t *testing.T) {
	t.Parallel()
	o, _, _ := operatorFixture(t, nil)
	snapshot, err := Load(context.Background(), operatorGraph{operator: o}, Request{ProcessID: o.Profile.Operator.ID})
	if err != nil {
		t.Fatal(err)
	}
	scope := newTaskScope(o)
	scope.snapshot = snapshot
	engine := *o.Engine
	engine.scope = scope
	step := func(key string) int64 {
		for id, step := range snapshot.Steps {
			if step.Key == key {
				return id
			}
		}
		t.Fatalf("no step %s", key)
		return 0
	}
	refused := engine.operatorTool(context.Background(), Tool{Builtin: "call_process"}, map[string]any{"descriptorId": 999}, step("run_child")).(map[string]any)
	discovery := engine.operatorTool(context.Background(), Tool{Builtin: "find_process"}, map[string]any{}, step("discover")).(map[string]any)
	if refused["ok"] != false || discovery["ok"] != false || asError(discovery["error"].(*Error), "").Code != "tool_input" {
		t.Fatalf("both calls must fail: %+v %+v", refused, discovery)
	}
	if got := entries(scope.failures); got != "execution scope_denied" {
		t.Fatalf("got %q", got)
	}
}

type unrecordedRejectionStore struct{ *operatorFixtureStore }

func (s unrecordedRejectionStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	if kind == "process-feedback" {
		return 0, errors.New("fixture feedback failure")
	}
	return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
}

func TestReceiptKeepsOneEntryWhenWithdrawalFails(t *testing.T) {
	t.Parallel()
	o, base, _ := operatorFixture(t, generating(exporting("reply.nothing")))
	o.Store = unrecordedRejectionStore{base}
	_, receipt, _ := runReceipt(t, o, base)
	executions := []taskFailure{}
	for _, failed := range receipt.Failures {
		if failed.Stage == "execution" {
			executions = append(executions, failed)
		}
	}
	if len(executions) != 1 || executions[0].Message != "binding is not an object from result: reply.nothing" || executions[0].Step != "summarize" {
		t.Fatalf("failures=%+v", receipt.Failures)
	}
}

func TestLongFailureMessageKeepsReceipt(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		entries int
		message string
		kept    int
	}{
		{"within the record bound stays whole", 2, strings.Repeat("x", 7000), 7000},
		{"over the record bound is cut to 512", 4, strings.Repeat("x", 5000), 512},
		{"many escaped messages still fit", 32, strings.Repeat("<", 512), 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store, _ := operatorFixture(t, nil)
			receipt := taskReceipt{RunID: "long"}
			for range test.entries {
				receipt.Failures = append(receipt.Failures, taskFailure{Stage: "publication", Code: "invalid_proposal", Message: test.message, Step: strings.Repeat("s", 600)})
			}
			id, err := o.writeReceipt(context.Background(), receipt, 0)
			if err != nil {
				t.Fatal(err)
			}
			stored, body := storedReceiptOf(t, store, id)
			if len(body) > 16384 || len(stored.Failures) != test.entries {
				t.Fatalf("bytes=%d failures=%d", len(body), len(stored.Failures))
			}
			last := stored.Failures[test.entries-1]
			if last.Code != "invalid_proposal" || test.kept > 0 && len(last.Message) != test.kept || test.kept == 512 && len(last.Step) != 512 || last.Message == "" {
				t.Fatalf("message=%d step=%d", len(last.Message), len(last.Step))
			}
		})
	}
}
