//go:build integration

package process

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
)

func generatedAskBlueprint() Blueprint {
	b := generatedFixtureBlueprint()
	b.Inputs["clarifications"] = Declaration{Type: "object"}
	b.Entry = "question"
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "question", Type: "process-step", Name: "question", Body: Step{Version: 2, Key: "question", Kind: "judgement", Input: map[string]any{"task": argument("task"), "parameters": argument("parameters"), "clarifications": argument("clarifications")}, Exports: map[string]any{"selection": selectedResult(), "capability": observed("capability")}}}, DraftNode{Symbol: "question_prompt", Type: "process-prompt-template", Name: "question_prompt", Body: "Ask which destination unit the caller wants before converting the supplied value."}, DraftNode{Symbol: "ask", Type: "process-tool", Name: "ask", Body: AskTool()}, DraftNode{Symbol: "dispatch_tool", Type: "process-tool", Name: "dispatch_tool", Body: Tool{Version: 2, Name: "execute_selected_tool", Description: "Execute offered tool", Builtin: "execute_selected_tool", Schema: objectSchema(map[string]Schema{"selection": unrestrictedObject(), "capability": {Type: "string"}}, "selection", "capability")}}, DraftNode{Symbol: "dispatch", Type: "process-step", Name: "dispatch", Body: Step{Version: 2, Key: "dispatch", Kind: "action", Input: map[string]any{"selection": carried("selection"), "capability": carried("capability")}, Exports: map[string]any{"round": observed("capability")}}})
	b.Edges = append(b.Edges, DraftEdge{From: "question_prompt", To: "question", Role: "prompt"}, DraftEdge{From: "ask", To: "question", Role: "tool"}, DraftEdge{From: "dispatch_tool", To: "dispatch", Role: "tool"}, DraftEdge{From: "question", To: "dispatch", Default: true}, DraftEdge{From: "dispatch", To: "summarize", Default: true})
	step := b.Nodes[0].Body.(map[string]any)
	step["input"] = map[string]any{"task": argument("task"), "parameters": argument("parameters"), "clarifications": argument("clarifications")}
	step["context"] = []any{map[string]any{"key": "ask_round", "value": carried("round"), "toolResult": true, "required": true}}
	return b
}

func callerFixture(t *testing.T, override func(completion.Request) (completion.Result, bool)) (*Operator, *operatorFixtureStore, *int) {
	t.Helper()
	o, store, calls := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
		if override != nil {
			if value, ok := override(r); ok {
				return value, true
			}
		}
		if len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
			return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Convert supplied values", Examples: []string{}, Parameters: map[string]string{"task": "Instruction", "parameters": "Caller data", "clarifications": "Accepted caller answers"}, Blueprint: ptrBlueprint(generatedAskBlueprint())}), true
		}
		if len(r.Tools) > 0 && r.Tools[0].Name == "ask" {
			raw, _ := json.Marshal(map[string]any{"question": "Which destination unit should I use?"})
			return completion.Result{Calls: []completion.Call{{ID: "original-ask-call", Name: "ask", Arguments: raw}}}, true
		}
		return completion.Result{}, false
	})
	p := o.Profile
	roots := []int64{}
	for _, name := range []string{"definitions", "registry", "control", "data", "docs"} {
		id, _ := store.CreateTaskNode(context.Background(), name, name, 0, 0)
		roots = append(roots, id)
	}
	p.DefinitionRoot = roots[0]
	p.RegistryRoot = roots[1]
	p.ControlRoot = roots[2]
	p.DataRoots = []int64{roots[3]}
	p.DocumentationRoot = roots[4]
	p.Catalogue = append(p.Catalogue, AskTool(), Tool{Version: 2, Name: "execute_selected_tool", Description: "Execute offered tool", Builtin: "execute_selected_tool", Schema: objectSchema(map[string]Schema{"selection": unrestrictedObject(), "capability": {Type: "string"}}, "selection", "capability")})
	p.Documentation = nil
	tools, _ := json.Marshal(p.Catalogue)
	for role, body := range map[string]string{"authoring": "Explicit contract3 fixture: task,parameters,clarifications; native caller ask is data, never approval.", "tools": string(tools)} {
		id, _ := store.CreateTaskNode(context.Background(), "documentation", role, p.DocumentationRoot, 0)
		_ = store.SetProcessContent(context.Background(), id, body)
		p.Documentation = append(p.Documentation, HandbookBinding{Role: role, ID: id, SHA256: Hash(body)})
	}
	manifest := HandbookManifest{ContractVersion: 3, Implementation: "fixture contract3", Sources: []ArtifactOrigin{{Authority: "fixture", ID: 1, SHA256: Hash("contract3")}}}
	for _, doc := range p.Documentation {
		limit := 8192
		if doc.Role == "tools" {
			limit = 4096
		}
		manifest.Members = append(manifest.Members, HandbookMember{Role: doc.Role, Source: ArtifactOrigin{Authority: "fixture", ID: doc.ID, SHA256: doc.SHA256}, MaxBytes: limit})
	}
	raw, _ := json.Marshal(manifest)
	id, _ := store.CreateTaskNode(context.Background(), "documentation", "manifest", p.DocumentationRoot, 0)
	_ = store.SetProcessContent(context.Background(), id, string(raw))
	p.LocalManifest = Member{ID: id, SHA256: Hash(string(raw))}
	p.SourceRelease = ArtifactOrigin{Authority: "fixture", ID: 1, SHA256: p.LocalManifest.SHA256}
	owner := &Operator{Store: store, Profile: p, contractVersion: 3}
	for i, b := range []Blueprint{OperatorBlueprintV3(p.Thinking), GeneratorBlueprintV3(p.Thinking)} {
		publication, err := Import(context.Background(), &taskPublisher{operator: owner, allocated: map[int64]bool{}}, b)
		if err != nil {
			t.Fatal(err)
		}
		pin := Member{ID: publication.ProcessID, SHA256: Hash(store.nodes[publication.ProcessID].Content)}
		if i == 0 {
			p.Operator = pin
		} else {
			p.Generator = pin
		}
	}
	o, err := NewOperator(context.Background(), o.Engine, store, p, "fixture-credential", OutboundCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	return o, store, calls
}

func TestAskResumesSameNativeDispatch(t *testing.T) {
	var observedRound bool
	o, store, calls := callerFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) == 0 {
			if len(r.Messages) != 4 || len(r.Messages[2].Calls) != 1 || r.Messages[2].Calls[0].ID != "original-ask-call" || r.Messages[3].CallID != "original-ask-call" || !strings.Contains(r.Messages[3].Content, "Fahrenheit") {
				t.Fatal("native original tool round was not preserved")
			}
			var input struct {
				Input struct {
					Parameters     map[string]any `json:"parameters"`
					Clarifications struct {
						Turns []map[string]string `json:"turns"`
					} `json:"clarifications"`
				} `json:"input"`
			}
			if json.Unmarshal([]byte(r.Messages[1].Content), &input) != nil || len(input.Input.Clarifications.Turns) != 1 || input.Input.Parameters["approval"] != true || input.Input.Clarifications.Turns[0]["answer"] != "Fahrenheit" {
				t.Fatal("original data/explicit clarifications changed")
			}
			observedRound = true
			return completion.Result{Text: "50 degrees Fahrenheit."}, true
		}
		return completion.Result{}, false
	})
	c := NewTaskController(context.Background(), o)
	event, err := c.Start(context.Background(), TaskRequest{Task: "Convert ten degrees Celsius", Parameters: map[string]any{"value": 10, "approval": true}})
	if err != nil || event.Outcome != "awaiting_input" || event.Input == nil || event.TaskID == "" || event.RunID != 0 || event.Process == nil || !event.Generated || *calls != 4 || event.Usage.ModelCalls != 4 || event.Usage.Executions != 1 {
		t.Fatal("ask did not pause actual child once", err, event.Outcome, *calls, event.Usage)
	}
	inputID := event.Input.InputID
	if _, err = c.Start(context.Background(), TaskRequest{Task: "Other task"}); err == nil || asError(err, "").Code != "task_busy" {
		t.Fatal("second active task admitted")
	}
	if _, err = c.Input(context.Background(), event.TaskID, CallerAnswer{InputID: "wrong", Answer: "Fahrenheit"}); err == nil {
		t.Fatal("wrong challenge accepted")
	}
	result, err := c.Input(context.Background(), event.TaskID, CallerAnswer{InputID: inputID, Answer: "Fahrenheit"})
	if err != nil || result.Outcome != "answered" || result.TaskID != event.TaskID || result.RunID <= 0 || result.Process == nil || *result.Process != *event.Process || *calls != 6 || result.Usage.Generations != 1 || result.Usage.Executions != 1 || result.Usage.Runs != 3 || !observedRound {
		t.Fatal("same worker/counters did not complete", err, result.Outcome, *calls, result.Usage)
	}
	var receipt taskReceipt
	if decode(store.nodes[result.RunID].Content, &receipt) != nil || receipt.RunID != result.TaskID {
		t.Fatal("logical identity did not bind final receipt")
	}
	if _, err = c.Input(context.Background(), event.TaskID, CallerAnswer{InputID: inputID, Answer: "Replay"}); err == nil {
		t.Fatal("consumed input replayed")
	}
	before := *calls
	cached, err := c.Get(result.TaskID)
	if err != nil || cached.Answer != result.Answer || *calls != before {
		t.Fatal("poll reran completed work")
	}
}

func TestAskAnswerRaceAndCancellation(t *testing.T) {
	o, store, calls := callerFixture(t, nil)
	c := NewTaskController(context.Background(), o)
	event, err := c.Start(context.Background(), TaskRequest{Task: "Convert value"})
	if err != nil || event.Input == nil {
		t.Fatal("task did not reach caller wait", err, event.Outcome)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.Input(context.Background(), event.TaskID, CallerAnswer{InputID: event.Input.InputID, Answer: "Fahrenheit"})
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		if err == nil {
			wins++
		} else if asError(err, "").Code != "input_consumed" {
			t.Fatal(err)
		}
	}
	if wins != 1 || *calls != 6 {
		t.Fatal("racing answer caused repeated work", wins, *calls)
	}
	event, err = c.Start(context.Background(), TaskRequest{Task: "Convert again"})
	if err != nil {
		t.Fatal(err)
	}
	if event.Input == nil {
		t.Fatal("second task did not ask")
	}
	_, err = c.Cancel(event.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	finishCallerTask(t, c, event.TaskID)
	for _, n := range store.owners {
		if n.Type == "process-feedback" {
			t.Fatal("caller cancellation rejected workflow")
		}
		if n.Type == "process-capability" && n.Status != "active" {
			t.Fatal("caller cancellation changed lifecycle")
		}
	}
	if _, err = c.Input(context.Background(), event.TaskID, CallerAnswer{InputID: event.Input.InputID, Answer: "Late"}); err == nil {
		t.Fatal("cancelled task revived")
	}
}

func TestAskDeadlineDisconnectAndVolatileLifetime(t *testing.T) {
	o, _, calls := callerFixture(t, nil)
	service, stop := context.WithCancel(context.Background())
	defer stop()
	c := NewTaskController(service, o)
	request, cancel := context.WithCancel(context.Background())
	started := make(chan TaskEvent, 1)
	go func() { event, _ := c.Start(request, TaskRequest{Task: "Convert value"}); started <- event }()
	var id string
	deadline := time.After(2 * time.Second)
	for id == "" {
		c.mu.Lock()
		if c.task != nil {
			id = c.task.id
		}
		c.mu.Unlock()
		select {
		case <-deadline:
			t.Fatal("task not admitted")
		default:
		}
	}
	cancel()
	<-started
	var event TaskEvent
	for {
		event, _ = c.Get(id)
		if event.Input != nil {
			break
		}
		select {
		case <-deadline:
			t.Fatal("HTTP disconnect cancelled worker")
		default:
		}
	}
	if *calls != 4 {
		t.Fatal("wrong pre-answer work", *calls)
	}
	invalid := []string{"", strings.Repeat("a", 4097), string([]byte{255})}
	for _, answer := range invalid {
		if _, err := c.Input(context.Background(), id, CallerAnswer{InputID: event.Input.InputID, Answer: answer}); err == nil {
			t.Fatal("invalid answer accepted")
		}
	}
	still, _ := c.Get(id)
	if still.Input == nil || still.Input.InputID != event.Input.InputID {
		t.Fatal("invalid answer consumed challenge")
	}
	task, _ := c.lookup(id)
	task.mu.Lock()
	task.deadline = time.Now().Add(-time.Second)
	task.mu.Unlock()
	if _, err := c.Input(context.Background(), id, CallerAnswer{InputID: event.Input.InputID, Answer: "Late"}); err == nil || asError(err, "").Code != "task_expired" {
		t.Fatal("late input revived expired task", err)
	}
	finishCallerTask(t, c, id)
	expired, _ := c.Get(id)
	if expired.Error == nil || expired.Error.Code != "task_expired" {
		t.Fatal("known expiry forgotten")
	}
	if _, err := NewTaskController(service, o).Get(id); err == nil {
		t.Fatal("volatile task survived a fresh controller")
	}
	c.duration = time.Minute
	next, err := c.Start(context.Background(), TaskRequest{Task: "Convert another"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Get(id); err == nil {
		t.Fatal("old terminal cache not evicted")
	}
	stop()
	finishCallerTask(t, c, next.TaskID)
	stopped, _ := c.Get(next.TaskID)
	if stopped.Error == nil || stopped.Error.Code != "service_stopped" {
		t.Fatal("service shutdown did not stop pending worker")
	}
}

func TestAskRootClarificationContinuesSameFrame(t *testing.T) {
	choices := 0
	o, _, calls := callerFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "choice_submission" {
			choices++
			if choices == 1 {
				return taskSubmission("choice_submission", map[string]any{"decision": "needs_input", "descriptorId": 0, "question": "Which destination unit?"}), true
			}
			if !strings.Contains(r.Messages[1].Content, "Fahrenheit") {
				t.Fatal("root chooser lost accepted clarification")
			}
			return taskSubmission("choice_submission", map[string]any{"decision": "generate", "descriptorId": 0, "question": ""}), true
		}
		if len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
			b := generatedFixtureBlueprint()
			b.Inputs["clarifications"] = Declaration{Type: "object"}
			return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Convert clarified values", Examples: []string{}, Parameters: map[string]string{}, Blueprint: &b}), true
		}
		return completion.Result{}, false
	})
	c := NewTaskController(context.Background(), o)
	event, err := c.Start(context.Background(), TaskRequest{Task: "Convert value"})
	if err != nil || event.Input == nil || *calls != 2 || event.Usage.Runs != 1 {
		t.Fatal("root ambiguity did not ask before generation", err, event.Outcome)
	}
	result, err := c.Input(context.Background(), event.TaskID, CallerAnswer{InputID: event.Input.InputID, Answer: "Fahrenheit"})
	if err != nil || result.Outcome != "answered" || choices != 2 || *calls != 7 || result.Usage.Runs != 3 || result.Usage.Generations != 1 {
		t.Fatal("root traversal restarted or lost clarification", err, result.Outcome, *calls, result.Usage)
	}
}

func TestAskOrdinaryProcessHasNoCallerPort(t *testing.T) {
	o, store, calls := callerFixture(t, nil)
	b := generatedAskBlueprint()
	publication, err := Import(context.Background(), &taskPublisher{operator: o, allocated: map[int64]bool{}}, b)
	if err != nil {
		t.Fatal(err)
	}
	before := store.creates
	result := o.Engine.Run(context.Background(), Request{ProcessID: publication.ProcessID, Arguments: map[string]any{"task": "Convert", "parameters": map[string]any{}, "clarifications": map[string]any{"turns": []any{}}}})
	if result.Error == nil || result.Error.Code != "caller_unavailable" || *calls != 0 || store.creates != before {
		t.Fatal("ordinary invocation acquired caller port", result.Error, *calls)
	}
}

func TestAskCumulativeLimitsAndFreshChallenges(t *testing.T) {
	questions := 0
	o, _, calls := callerFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "choice_submission" {
			questions++
			return taskSubmission("choice_submission", map[string]any{"decision": "needs_input", "descriptorId": 0, "question": strings.Repeat("q", questions)}), true
		}
		return completion.Result{}, false
	})
	c := NewTaskController(context.Background(), o)
	event, err := c.Start(context.Background(), TaskRequest{Task: "Clarify"})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	answered := 0
	for event.Input != nil && answered < 4 {
		if seen[event.Input.InputID] || event.Usage.ModelCalls != 2*(answered+1) {
			t.Fatal("challenge/counters reset across continuation", event.Outcome, event.Usage)
		}
		seen[event.Input.InputID] = true
		event, err = c.Input(context.Background(), event.TaskID, CallerAnswer{InputID: event.Input.InputID, Answer: "Clarification"})
		if err != nil {
			t.Fatal(err)
		}
		answered++
	}
	if event.Error == nil || event.Error.Code != "dispatch_limit" || answered != 2 || *calls != 6 || event.Usage.Runs != 1 || event.Usage.ModelCalls != 6 || event.Usage.Dispatches != DefaultMaxDispatches || event.Usage.Visits < 15 {
		t.Fatal("answers manufactured a fresh engine allowance", event.Outcome, event.Usage, *calls)
	}

}

func TestAskQuestionAndLogBoundsDoNotConsumeInput(t *testing.T) {
	o, _, _ := callerFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "choice_submission" {
			return taskSubmission("choice_submission", map[string]any{"decision": "needs_input", "descriptorId": 0, "question": strings.Repeat("q", 2048)}), true
		}
		return completion.Result{}, false
	})
	c := NewTaskController(context.Background(), o)
	event, err := c.Start(context.Background(), TaskRequest{Task: "Clarify"})
	if err != nil || event.Input == nil {
		t.Fatal(err)
	}
	event, err = c.Input(context.Background(), event.TaskID, CallerAnswer{InputID: event.Input.InputID, Answer: strings.Repeat("a", 4096)})
	if err != nil || event.Input == nil {
		t.Fatal("first bounded log pair failed", err)
	}
	inputID := event.Input.InputID
	if _, err = c.Input(context.Background(), event.TaskID, CallerAnswer{InputID: inputID, Answer: "a"}); err == nil || asError(err, "").Code != "invalid_request" {
		t.Fatal("oversized clarification log accepted", err)
	}
	pending, _ := c.Get(event.TaskID)
	if pending.Input == nil || pending.Input.InputID != inputID {
		t.Fatal("log overflow consumed pending challenge")
	}
	_, _ = c.Cancel(event.TaskID)
	finishCallerTask(t, c, event.TaskID)
	port := &callerTask{}
	for _, question := range []string{"", strings.Repeat("x", 2049), string([]byte{255})} {
		if _, err := port.ask(context.Background(), question, &TaskUsage{}); err == nil {
			t.Fatal("invalid question admitted")
		}
	}
}

func TestAskActualR3ReleaseExampleAndRenderedContext(t *testing.T) {
	guide, err := os.ReadFile("testdata/handbook-r3/authoring.txt")
	if err != nil {
		t.Fatal(err)
	}
	tools, err := os.ReadFile("testdata/handbook-r3/tools.json")
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile("testdata/handbook-r3/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if Hash(string(guide)) != "1e8cfb7be32e9ff96c6f3dec75bc568975a933a771caefe146ef9f3910fe94ed" || Hash(string(tools)) != "1ea9127ae97096f314b081cc4bb82e53530fad06df4b62cb11bdff43e4343ff2" || Hash(string(manifest)) != "c873e7affad3c909046c716a139cdd7cb040eac20226573e6afd13cff6c2668a" {
		t.Fatal("candidate R3 bytes changed")
	}
	start := strings.Index(string(guide), `{"version":2`)
	if start < 0 {
		t.Fatal("complete R3 example missing")
	}
	var blueprint Blueprint
	if json.NewDecoder(strings.NewReader(string(guide[start:]))).Decode(&blueprint) != nil {
		t.Fatal("R3 example JSON")
	}
	providerBytes := 0
	o, store, calls := callerFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
			if !strings.Contains(r.Messages[1].Content, "GENERATOR") || !strings.Contains(r.Messages[1].Content, "clarifications") {
				t.Fatal("actual role context missing")
			}
			raw, _ := json.Marshal(r)
			providerBytes = len(raw)
			return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Draft for clarified audience", Examples: []string{}, Parameters: map[string]string{"task": "Task", "parameters.notes": "Notes", "clarifications": "Accepted clarification"}, Blueprint: &blueprint}), true
		}
		return completion.Result{}, false
	})
	p := o.Profile
	p.Catalogue = nil
	if decode(string(tools), &p.Catalogue) != nil {
		t.Fatal("R3 catalogue")
	}
	p.Documentation = nil
	for role, body := range map[string][]byte{"authoring": guide, "tools": tools, "manifest": manifest} {
		id, _ := store.CreateTaskNode(context.Background(), "documentation", role, p.DocumentationRoot, 0)
		_ = store.SetProcessContent(context.Background(), id, string(body))
		if role == "manifest" {
			p.LocalManifest = Member{ID: id, SHA256: Hash(string(body))}
		} else {
			p.Documentation = append(p.Documentation, HandbookBinding{Role: role, ID: id, SHA256: Hash(string(body))})
		}
	}
	p.SourceRelease = ArtifactOrigin{Authority: "divoid-shared-online", ID: 39289, SHA256: Hash(string(manifest))}
	o, err = NewOperator(context.Background(), o.Engine, store, p, "fixture-credential", OutboundCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	c := NewTaskController(context.Background(), o)
	event, err := c.Start(context.Background(), TaskRequest{Task: strings.Repeat("x", 3900), Parameters: map[string]any{"notes": strings.Repeat("y", 3900)}})
	if err != nil || event.Input == nil || providerBytes == 0 || providerBytes > MaxContextBytes || *calls != 4 {
		t.Fatal("actual native R3 role/example did not reach ask", err, event.Outcome, providerBytes, *calls)
	}
	result, err := c.Input(context.Background(), event.TaskID, CallerAnswer{InputID: event.Input.InputID, Answer: "public"})
	if err != nil || result.Outcome != "answered" || *calls != 6 {
		t.Fatal("actual R3 example did not resume", err, result.Outcome, *calls)
	}
	t.Logf("guide=%d tools=%d provider-request=%d calls=%d", len(guide), len(tools), providerBytes, *calls)
}

func TestAskAssessmentUsesAcceptedClarifications(t *testing.T) {
	var assessment map[string]any
	o, _, calls := callerFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) == 0 {
			return completion.Result{Text: "Public workshop announcement."}, true
		}
		if r.Tools[0].Name == "assessment_submission" {
			var envelope struct {
				Input map[string]any `json:"input"`
			}
			if err := json.Unmarshal([]byte(r.Messages[1].Content), &envelope); err != nil {
				t.Fatal(err)
			}
			assessment = envelope.Input
			return taskSubmission("assessment_submission", map[string]any{"accepted": true, "explanation": "Matches the accepted audience."}), true
		}
		return completion.Result{}, false
	})
	c := NewTaskController(context.Background(), o)
	waiting, err := c.Start(context.Background(), TaskRequest{Task: "Draft for the audience I select", Parameters: map[string]any{"notes": "Public workshop; staff briefing"}})
	if err != nil || waiting.Input == nil {
		t.Fatal("missing ask", err, waiting.Outcome)
	}
	final, err := c.Input(context.Background(), waiting.TaskID, CallerAnswer{InputID: waiting.Input.InputID, Answer: "Public visitors"})
	if err != nil || final.Outcome != "answered" || *calls != 6 || final.Process == nil || *final.Process != *waiting.Process {
		t.Fatal("continuation failed", err, final)
	}
	clarifications, ok := assessment["clarifications"].(map[string]any)
	if !ok {
		t.Fatal("assessment omitted accepted caller clarifications", assessment)
	}
	turns, ok := clarifications["turns"].([]any)
	if !ok || len(turns) != 1 || turns[0].(map[string]any)["answer"] != "Public visitors" {
		t.Fatal("assessment lost accepted answer", clarifications)
	}
	if assessment["task"] != "Draft for the audience I select" || assessment["parameters"].(map[string]any)["notes"] != "Public workshop; staff briefing" {
		t.Fatal("assessment rewrote original request", assessment)
	}
}

func TestWaitReturnsAtOnceWhenNoTaskWasEverStarted(t *testing.T) {
	o, _, _ := callerFixture(t, nil)
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	if err := NewTaskController(context.Background(), o).Wait(ended); err != nil {
		t.Fatal(err)
	}
}

func TestWaitHoldsAPausedTaskUntilTheStoppedServiceHasStoredItsReceipt(t *testing.T) {
	o, store, _ := callerFixture(t, nil)
	service, stop := context.WithCancel(context.Background())
	defer stop()
	c := NewTaskController(service, o)
	event, err := c.Start(context.Background(), TaskRequest{Task: "Convert ten degrees Celsius"})
	if err != nil || event.Outcome != "awaiting_input" {
		t.Fatal("the task did not pause", err, event.Outcome)
	}
	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.Wait(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("a running task was not waited for", err)
	}
	stop()
	if err := c.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	finished, err := c.Get(event.TaskID)
	if err != nil || finished.RunID <= 0 {
		t.Fatal("no receipt when the wait ended", err, finished.RunID)
	}
	var receipt taskReceipt
	if decode(store.nodes[finished.RunID].Content, &receipt) != nil || receipt.RunID != event.TaskID {
		t.Fatal("the stored receipt is not the stopped task's")
	}
}
