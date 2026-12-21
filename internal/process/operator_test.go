package process

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"slices"
	"strings"
	"testing"
)

type operatorFixtureStore struct {
	draftGraph
	owners                           map[int64]RegistryNode
	reads, writes, searches, creates int
	statusWrites                     int
	fail                             string
}

func (s *operatorFixtureStore) OperatorRealm() string                            { return "http://fixture" }
func (s *operatorFixtureStore) OperatorPrincipal(context.Context) (int64, error) { return 7, nil }
func (s *operatorFixtureStore) OperatorNode(_ context.Context, id int64) (RegistryNode, bool, error) {
	s.reads++
	n, ok := s.owners[id]
	if ok {
		n.Anchor = s.nodes[id]
	}
	return n, ok, nil
}
func (s *operatorFixtureStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	s.creates++
	if s.fail == "create" {
		return 0, fmt.Errorf("fixture create failure")
	}
	id, err := s.draftGraph.CreateProcessNode(ctx, kind, name)
	n := s.nodes[id]
	n.RootNodeID = root
	s.nodes[id] = n
	s.owners[id] = RegistryNode{Anchor: n, OwnerID: 7, Access: access}
	return id, err
}
func (s *operatorFixtureStore) SetProcessContent(ctx context.Context, id int64, body string) error {
	s.writes++
	if s.fail == "content" {
		return fmt.Errorf("fixture content failure")
	}
	return s.draftGraph.SetProcessContent(ctx, id, body)
}
func (s *operatorFixtureStore) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	return s.SetProcessContent(ctx, id, body)
}
func (s *operatorFixtureStore) LinkProcessNodes(ctx context.Context, e Edge) error {
	if s.fail == "link" {
		return fmt.Errorf("fixture link failure")
	}
	return s.draftGraph.LinkProcessNodes(ctx, e)
}
func (s *operatorFixtureStore) SetTaskStatus(_ context.Context, id int64, status string) error {
	s.statusWrites++
	if s.fail == "status" {
		return fmt.Errorf("fixture lifecycle failure")
	}
	n := s.owners[id]
	n.Status = status
	s.owners[id] = n
	return nil
}
func (s *operatorFixtureStore) FindCapabilities(_ context.Context, query string, root int64, status []string, count int) ([]RegistryNode, error) {
	s.searches++
	rows := []RegistryNode{}
	for id, n := range s.owners {
		if n.Type == "process-capability" && n.RootNodeID == root && slices.Contains(status, n.Status) {
			n.Anchor = s.nodes[id]
			rows = append(rows, n)
		}
	}
	if len(rows) > count {
		rows = rows[:count]
	}
	return rows, nil
}

func (s *operatorFixtureStore) TaskRecords(_ context.Context, kind string, root, target int64, count int, names ...string) ([]RegistryNode, error) {
	rows := []RegistryNode{}
	for id, n := range s.owners {
		if n.Type != kind || n.RootNodeID != root || len(names) > 0 && n.Name != names[0] {
			continue
		}
		linked := false
		for _, edge := range s.edges {
			if edge.Source == id && edge.Target == target || edge.Target == id && edge.Source == target {
				linked = true
			}
		}
		if linked {
			n.Anchor = s.nodes[id]
			rows = append(rows, n)
		}
	}
	if len(rows) > count {
		rows = rows[:count]
	}
	return rows, nil
}

func (s *operatorFixtureStore) ToolRegistrations(_ context.Context, root int64) ([]RegistryNode, error) {
	if s.fail == "registrations" {
		return nil, fmt.Errorf("fixture registry failure")
	}
	rows := []RegistryNode{}
	for id, n := range s.owners {
		if n.Type == registrationType && n.RootNodeID == root {
			n.Anchor = s.nodes[id]
			rows = append(rows, n)
		}
	}
	slices.SortFunc(rows, func(a, b RegistryNode) int { return int(a.ID - b.ID) })
	return rows, nil
}

func generatedFixtureBlueprint() Blueprint {
	return Blueprint{Version: 2, Name: "Document summary", Entry: "summarize", Inputs: map[string]Declaration{"task": {Type: "string"}, "parameters": {Type: "object"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: "summarize", Type: "process-step", Name: "summarize", Body: map[string]any{"version": 2, "key": "summarize", "kind": "judgement", "input": map[string]any{"task": argument("task"), "parameters": argument("parameters")}, "exports": map[string]any{"answer": observed("reply")}}},
		{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Summarize only the supplied document. Task: {{context.input.task}}"},
		{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"answer": carried("answer")}}},
	}, Edges: []DraftEdge{{From: "prompt", To: "summarize", Role: "prompt"}, {From: "summarize", To: "finish", Default: true}}}
}

func taskSubmission(name string, args any) completion.Result {
	raw, _ := json.Marshal(args)
	return completion.Result{Calls: []completion.Call{{ID: "submission", Name: name, Arguments: raw}}, Usage: &loop.Usage{InTokens: 4, OutTokens: 2}}
}

func operatorFixture(t *testing.T, override func(completion.Request) (completion.Result, bool)) (*Operator, *operatorFixtureStore, *int) {
	t.Helper()
	store := &operatorFixtureStore{draftGraph: draftGraph{nodes: map[int64]loop.Anchor{}}, owners: map[int64]RegistryNode{}}
	roots := []int64{}
	for _, kind := range []string{"definitions", "registry", "control", "data"} {
		id, err := store.CreateTaskNode(context.Background(), kind, kind, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, id)
	}
	doc, _ := store.CreateTaskNode(context.Background(), "documentation", "Approved test handbook", roots[0], 0)
	_ = store.SetProcessContent(context.Background(), doc, "Fixture contract: use v2 task:string/parameters:object, answer:string; prompt references point inward; only the configured tools are available.")
	profile := OperatorProfile{Realm: store.OperatorRealm(), PrincipalID: 7, DefinitionRoot: roots[0], RegistryRoot: roots[1], ControlRoot: roots[2], DataRoots: []int64{roots[3]}, Model: "fixture", Thinking: completion.NamedThinking("medium"), DocumentationRoot: roots[0], Documentation: []HandbookBinding{{Role: "authoring", ID: doc, SHA256: Hash(store.nodes[doc].Content)}}, Catalogue: []Tool{{Version: 2, Name: "select", Description: "Submit typed data", Builtin: "select", Schema: unrestrictedObject()}}}
	toolsDoc, _ := store.CreateTaskNode(context.Background(), "documentation", "Approved machine catalogue", roots[0], 0)
	catalogueBody, _ := json.Marshal(profile.Catalogue)
	_ = store.SetProcessContent(context.Background(), toolsDoc, string(catalogueBody))
	profile.Documentation = append(profile.Documentation, HandbookBinding{Role: "tools", ID: toolsDoc, SHA256: Hash(string(catalogueBody))})
	manifest := HandbookManifest{ContractVersion: 2, Implementation: "fixture contract2", Sources: []ArtifactOrigin{{Authority: "https://source.example", ID: 800, SHA256: Hash("qualified source")}}, Members: []HandbookMember{{Role: "authoring", Source: ArtifactOrigin{Authority: "https://source.example", ID: 801, SHA256: Hash(store.nodes[doc].Content)}, MaxBytes: 8192}, {Role: "tools", Source: ArtifactOrigin{Authority: "https://source.example", ID: 802, SHA256: Hash(string(catalogueBody))}, MaxBytes: 4096}}}
	manifestID, _ := store.CreateTaskNode(context.Background(), "documentation", "Approved release", roots[0], 0)
	manifestBody, _ := json.Marshal(manifest)
	_ = store.SetProcessContent(context.Background(), manifestID, string(manifestBody))
	profile.LocalManifest = Member{ID: manifestID, SHA256: Hash(string(manifestBody))}
	profile.SourceRelease = ArtifactOrigin{Authority: "https://source.example", ID: 803, SHA256: profile.LocalManifest.SHA256}

	owner := &Operator{Store: store, Profile: profile}
	for i, b := range []Blueprint{OperatorBlueprint(profile.Thinking), GeneratorBlueprint(profile.Thinking)} {
		publisher := &taskPublisher{operator: owner, allocated: map[int64]bool{}}
		pub, err := Import(context.Background(), publisher, b)
		if err != nil {
			t.Fatal("authored system artifact", err)
		}
		pin := Member{ID: pub.ProcessID, SHA256: Hash(store.nodes[pub.ProcessID].Content)}
		if i == 0 {
			profile.Operator = pin
		} else {
			profile.Generator = pin
		}
	}
	calls := 0
	model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
		calls++
		if hashJSON(r.Thinking) != hashJSON(profile.Thinking) {
			t.Fatal("profile thinking not applied")
		}
		if override != nil {
			if result, handled := override(r); handled {
				return result, nil
			}
		}
		if len(r.Tools) == 0 {
			return completion.Result{Text: "A short faithful summary.", Usage: &loop.Usage{InTokens: 5, OutTokens: 3}}, nil
		}
		switch r.Tools[0].Name {
		case "query_submission":
			return taskSubmission("query_submission", map[string]any{"query": "summarize a supplied document"}), nil
		case "choice_submission":
			var descriptor int64
			for id, n := range store.owners {
				if n.Type == "process-capability" && n.Status == "active" {
					descriptor = id
				}
			}
			decision := "generate"
			if descriptor > 0 {
				decision = "reuse"
			}
			return taskSubmission("choice_submission", map[string]any{"decision": decision, "descriptorId": descriptor, "question": ""}), nil
		case "workflow_submission":
			return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Summarize a supplied document", Applicability: "A document is supplied inline", Exclusions: "No external fetching", Examples: []string{"Summarize this document"}, Parameters: map[string]string{}, Blueprint: ptrBlueprint(generatedFixtureBlueprint())}), nil
		case "assessment_submission":
			return taskSubmission("assessment_submission", map[string]any{"accepted": true, "explanation": "The answer matches the supplied document."}), nil
		}
		return completion.Result{}, fmt.Errorf("unexpected tool %s", r.Tools[0].Name)
	})
	engine := &Engine{Graph: store, Model: model, Python: sandboxPython(t)}
	operator, err := NewOperator(context.Background(), engine, store, profile, "fixture-credential")
	if err != nil {
		t.Fatal(err)
	}
	return operator, store, &calls
}
func ptrBlueprint(b Blueprint) *Blueprint { return &b }

func TestOperatorUnknownPublishRunReuse(t *testing.T) {
	operator, store, calls := operatorFixture(t, nil)
	first := operator.Run(context.Background(), TaskRequest{Task: "Summarize the document", Parameters: map[string]any{"text": "A public fixture document."}})
	if first.Outcome != "answered" || !first.Generated || first.Process == nil || first.RunID <= 0 || first.Usage.ModelCalls != 5 || *calls != 5 {
		t.Fatalf("first=%+v calls=%d", first, *calls)
	}
	creates := store.creates
	second := operator.Run(context.Background(), TaskRequest{Task: "Give me the gist of this text", Parameters: map[string]any{"text": "A differently worded fixture."}})
	if second.Outcome != "answered" || second.Generated || second.Process == nil || *second.Process != *first.Process || second.Usage.ModelCalls != 3 || *calls != 8 || store.creates != creates+1 {
		t.Fatalf("reuse=%+v calls=%d creates=%d", second, *calls, store.creates-creates)
	}
	if first.Usage.Generations != 1 || second.Usage.Generations != 0 || second.Usage.Runs != 2 {
		t.Fatalf("budget counters first=%+v second=%+v", first.Usage, second.Usage)
	}
	t.Logf("first calls=%d elapsed=%dms; reuse calls=%d elapsed=%dms; exactProcess=%d", first.Usage.ModelCalls, first.ElapsedMS, second.Usage.ModelCalls, second.ElapsedMS, first.Process.ID)
	accepted := false
	if err := operator.Feedback(context.Background(), FeedbackRequest{RunID: first.RunID, Accepted: &accepted, Comment: "Not the requested summary"}); err != nil {
		t.Fatal(err)
	}
	third := operator.Run(context.Background(), TaskRequest{Task: "Summarize another document", Parameters: map[string]any{}})
	if !third.Generated || third.Process == nil || third.Process.ID == first.Process.ID {
		t.Fatalf("negative feedback did not stop reuse: %+v", third)
	}
}

func TestOperatorMissingCapabilityIsRecorded(t *testing.T) {
	operator, store, _ := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
			return taskSubmission("workflow_submission", Proposal{Outcome: "missing_capability", Explanation: "No email delivery tool exists.", Examples: []string{}, Parameters: map[string]string{}}), true
		}
		return completion.Result{}, false
	})
	result := operator.Run(context.Background(), TaskRequest{Task: "Email this document", Parameters: map[string]any{}})
	if result.Outcome != "missing_capability" || result.Answer != "" || result.Process != nil {
		t.Fatalf("%+v", result)
	}
	gaps := 0
	for _, n := range store.nodes {
		if n.Type == "capability-gap" {
			gaps++
		}
	}
	if gaps != 1 {
		t.Fatalf("gap was not recorded: %d", gaps)
	}
}

func TestOperatorAmbiguousNeedsInput(t *testing.T) {
	operator, _, _ := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "choice_submission" {
			return taskSubmission("choice_submission", map[string]any{"decision": "needs_input", "descriptorId": 0, "question": "Which document should be evaluated?"}), true
		}
		return completion.Result{}, false
	})
	result := operator.Run(context.Background(), TaskRequest{Task: "Evaluate it", Parameters: map[string]any{}})
	if result.Outcome != "needs_input" || !strings.Contains(result.Explanation, "Which document") || result.Usage.Executions != 0 || result.Usage.Generations != 0 {
		t.Fatalf("%+v", result)
	}
}

func TestGeneratedBlueprintAdmission(t *testing.T) {
	operator, store, _ := operatorFixture(t, nil)
	for _, test := range []struct {
		name   string
		change func(*Blueprint)
	}{
		{"model", func(b *Blueprint) { b.Nodes[0].Body.(map[string]any)["model"] = "other" }},
		{"thinking", func(b *Blueprint) { b.Nodes[0].Body.(map[string]any)["thinking"] = false }},
		{"arbitrary code", func(b *Blueprint) {
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "arbitrary", Type: "process-step-code", Name: "arbitrary", Body: "import os"})
		}},
		{"foreign data", func(b *Blueprint) {
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "foreign", Type: "knowledge", Name: "foreign", Body: "private"})
		}},
		{"privilege", func(b *Blueprint) {
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "tool", Type: "process-tool", Name: "publish", Body: Tool{Version: 2, Name: "publish", Description: "publish", Builtin: "publish_process", Schema: unrestrictedObject()}})
		}},
		{"critical", func(b *Blueprint) {
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "tool", Type: "process-tool", Name: "memorize", Body: Tool{Version: 2, Name: "memorize", Description: "write", Builtin: "memorize", Schema: unrestrictedObject(), Memory: &MemoryTarget{Root: 77, Anchor: 78, Type: "knowledge"}}})
		}},
		{"invalid graph", func(b *Blueprint) { b.Edges = nil }},
		{"size", func(b *Blueprint) { b.Name = strings.Repeat("x", 17<<10) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := store.creates
			b := generatedFixtureBlueprint()
			test.change(&b)
			_, _, err := operator.admit(context.Background(), b)
			if err == nil || store.creates != before {
				t.Fatalf("invalid proposal wrote graph: %v", err)
			}
		})
	}
}

func TestGeneratedBlueprintAdmissionRefusesRetiredPythonToolFieldAsInvalidProposal(t *testing.T) {
	operator, store, _ := operatorFixture(t, nil)
	if _, _, err := operator.admit(context.Background(), generatedFixtureBlueprint()); err != nil {
		t.Fatalf("control blueprint was not admitted: %v", err)
	}
	b := generatedFixtureBlueprint()
	tool := map[string]any{"version": 2, "name": "select", "description": "select", "schema": unrestrictedObject(), "builtin": "select", "python": "print('{}')"}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "tool", Type: "process-tool", Name: "select", Body: tool})
	before := store.creates
	_, _, err := operator.admit(context.Background(), b)
	if err == nil || asError(err, "").Code != "invalid_proposal" || store.creates != before {
		t.Fatalf("generated python tool field was not refused as invalid_proposal before any write: %v", err)
	}
}

func TestOperatorScopeCannotBeForged(t *testing.T) {
	operator, store, _ := operatorFixture(t, nil)
	before := store.creates
	r := operator.Engine.Run(context.Background(), Request{ProcessID: operator.Profile.Operator.ID, Arguments: map[string]any{"task": "summarize", "parameters": map[string]any{}}})
	if r.Status != "completed" || r.Output["outcome"] != "failed" || store.creates != before {
		t.Fatalf("direct selector gained operator privilege: %+v writes=%d", r, store.creates-before)
	}
	denied := 0
	for _, visit := range r.Trace {
		if visit.Key == "discover" || visit.Key == "generate" {
			if visit.Error == nil || visit.Error.Code != "tool_not_allowed" {
				t.Fatalf("ordinary run reached privileged control: %+v", visit)
			}
			denied++
		}
	}
	if denied != 3 {
		t.Fatalf("expected discovery and both bounded generator calls denied, got %d", denied)
	}
	scope := &taskScope{pin: operator.Profile.Generator, operator: operator, budget: &TaskUsage{}, depth: 1, snapshot: &Snapshot{ID: operator.Profile.Operator.ID, Hash: operator.Profile.Operator.SHA256}}
	engine := *operator.Engine
	engine.scope = scope
	value := engine.operatorTool(context.Background(), Tool{Builtin: "publish_process"}, map[string]any{"action": "publish"}, 1).(map[string]any)
	if value["ok"] != false || store.creates != before {
		t.Fatal("child forged scope", value)
	}
}

func TestOperatorNamespaceIsolation(t *testing.T) {
	operator, store, _ := operatorFixture(t, nil)
	foreign, _ := store.CreateTaskNode(context.Background(), "knowledge", "foreign", 999, 0)
	_ = store.SetProcessContent(context.Background(), foreign, "foreign fixture")
	if _, ok, err := (operatorGraph{operator: operator, data: true}).Node(context.Background(), foreign, nil); err == nil || ok {
		t.Fatal("foreign node read")
	}
	for _, filter := range []loop.Filter{{"rootNodeId": {"999"}}, {"path": {"[id:999]"}}, {"linkedto": {"999"}}} {
		if _, err := (operatorGraph{operator: operator, data: true}).Recall(context.Background(), loop.RecallRequest{Queries: []string{"text"}, Limit: 6, Filter: filter}); err == nil {
			t.Fatal("scope filter widened")
		}
	}
	publisher := &taskPublisher{operator: operator, allocated: map[int64]bool{}}
	if err := publisher.SetProcessContent(context.Background(), foreign, "overwrite"); err == nil {
		t.Fatal("foreign write")
	}
	own, _ := publisher.CreateProcessNode(context.Background(), "process-step", "new")
	if err := publisher.LinkProcessNodes(context.Background(), Edge{Source: own, Target: foreign}); err == nil {
		t.Fatal("foreign link")
	}
	accepted := false
	if err := operator.Feedback(context.Background(), FeedbackRequest{RunID: foreign, Accepted: &accepted}); err == nil {
		t.Fatal("foreign feedback")
	}
}

func TestPublicationPartialNeverEligible(t *testing.T) {
	for _, mode := range []string{"content", "link", "status"} {
		t.Run(mode, func(t *testing.T) {
			operator, store, _ := operatorFixture(t, nil)
			store.fail = mode
			scope := &taskScope{operator: operator, drafts: map[string]bool{}, published: map[int64]Capability{}}
			proposal := Proposal{Outcome: "propose", TaskClass: "A bounded summary", Examples: []string{}, Parameters: map[string]string{}, Blueprint: ptrBlueprint(generatedFixtureBlueprint())}
			value, err := scope.publish(context.Background(), map[string]any{"action": "publish", "proposal": jsonValue(proposal)})
			if err == nil || len(scope.published) != 0 {
				t.Fatalf("partial accepted: %v %+v", err, value)
			}
			for _, n := range store.owners {
				if n.Type == "process-capability" && n.Status == "active" {
					t.Fatal("partial publication became eligible")
				}
			}
		})
	}
}

func TestChildBudgetIsShared(t *testing.T) {
	operator, _, _ := operatorFixture(t, nil)
	scope := &taskScope{budget: &TaskUsage{}, operator: operator}
	for _, test := range []struct {
		kind  string
		limit int
	}{{"run", 5}, {"visit", 64}, {"model", 16}, {"dispatch", 32}, {"generation", 2}, {"execution", 2}, {"exception", 5}} {
		for i := 0; i < test.limit; i++ {
			if err := scope.charge(context.Background(), test.kind); err != nil {
				t.Fatalf("%s counter failed before limit: %v", test.kind, err)
			}
		}
		if err := scope.charge(context.Background(), test.kind); err == nil {
			t.Fatalf("%s limit reset", test.kind)
		}
	}
	child := &taskScope{budget: scope.budget, operator: operator, depth: 1}
	if _, err := child.call(context.Background(), map[string]any{"generator": true}); err == nil {
		t.Fatal("child depth reset")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := child.charge(ctx, "model"); err == nil || asError(err, "").Code != "process_cancelled" {
		t.Fatal("child ignored original cancellation", err)
	}
}

func TestOperatorOneRepairUsesSharedActualCounters(t *testing.T) {
	generations, assessments := 0, 0
	operator, _, _ := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) == 0 {
			return completion.Result{}, false
		}
		switch r.Tools[0].Name {
		case "workflow_submission":
			generations++
			b := generatedFixtureBlueprint()
			b.Name = fmt.Sprintf("Summary attempt%d", generations)
			return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Summarize text", Examples: []string{}, Parameters: map[string]string{}, Blueprint: &b}), true
		case "assessment_submission":
			assessments++
			return taskSubmission("assessment_submission", map[string]any{"accepted": assessments == 2, "explanation": "Observed semantic fit"}), true
		}
		return completion.Result{}, false
	})
	result := operator.Run(context.Background(), TaskRequest{Task: "Summarize text", Parameters: map[string]any{}})
	if result.Outcome != "answered" || result.Usage.Generations != 2 || result.Usage.Executions != 2 || result.Usage.Runs != 5 || result.Usage.ModelCalls != 8 || result.Usage.Dispatches > 32 || result.Usage.Visits > 64 {
		t.Fatalf("repair counters/disposition: %+v", result)
	}
}

func TestHandbookReleaseBindingsFailClosed(t *testing.T) {
	for _, change := range []func(*Operator){
		func(o *Operator) { o.Profile.SourceRelease.Authority = "" },
		func(o *Operator) { o.Profile.LocalManifest.ID = 34997 },
		func(o *Operator) { o.Profile.Documentation[0].Role = "tools" },
		func(o *Operator) { o.Profile.Documentation[0].SHA256 = Hash("changed") },
		func(o *Operator) { o.Profile.DocumentationRoot = 999 },
	} {
		operator, store, _ := operatorFixture(t, nil)
		before := store.creates
		change(operator)
		if _, err := operator.materials(context.Background()); err == nil || store.creates != before {
			t.Fatal("bad release admitted or wrote graph", err)
		}
	}
}

func TestTaskRenderedContextCountsToolSchemasBeforeProvider(t *testing.T) {
	operator, store, calls := operatorFixture(t, nil)
	id := operator.Profile.Operator.ID
	var definition Definition
	if err := decode(store.nodes[id].Content, &definition); err != nil {
		t.Fatal(err)
	}
	var toolID int64
	for _, member := range definition.Members {
		node := store.nodes[member.ID]
		if node.Type == "process-tool" && strings.Contains(node.Content, `"query_submission"`) {
			toolID = member.ID
			var tool Tool
			if err := decode(node.Content, &tool); err != nil {
				t.Fatal(err)
			}
			tool.Description = strings.Repeat("x", MaxContextBytes)
			raw, _ := json.Marshal(tool)
			node.Content = string(raw)
			store.nodes[member.ID] = node
		}
	}
	if toolID == 0 {
		t.Fatal("query tool scenario not located")
	}
	for i := range definition.Members {
		if definition.Members[i].ID == toolID {
			definition.Members[i].SHA256 = Hash(store.nodes[toolID].Content)
		}
	}
	raw, _ := json.Marshal(definition)
	root := store.nodes[id]
	root.Content = string(raw)
	store.nodes[id] = root
	operator.Profile.Operator.SHA256 = Hash(root.Content)
	before := *calls
	response := operator.Run(context.Background(), TaskRequest{Task: "Summarize", Parameters: map[string]any{}})
	if response.Error == nil || response.Error.Code != "context_bound" || *calls != before || response.Usage.ModelCalls != 0 {
		t.Fatalf("oversized schema reached provider: %+v calls%d", response, *calls-before)
	}
}

func TestOperatorWaitingForWriterHonorsCancellation(t *testing.T) {
	operator, store, _ := operatorFixture(t, nil)
	operator.gate <- struct{}{}
	before := store.creates
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	response := operator.Run(ctx, TaskRequest{Task: "Summarize", Parameters: map[string]any{}})
	if response.Error == nil || response.Error.Code != "process_cancelled" || store.creates != before {
		t.Fatalf("cancelled waiter performed work: %+v", response)
	}
	<-operator.gate
}

func TestPositiveFeedbackIsOfferedAndOnlyExactRevisionCanBeRejected(t *testing.T) {
	operator, store, _ := operatorFixture(t, nil)
	response := operator.Run(context.Background(), TaskRequest{Task: "Summarize", Parameters: map[string]any{}})
	if response.Outcome != "answered" {
		t.Fatal(response)
	}
	accepted := true
	if err := operator.Feedback(context.Background(), FeedbackRequest{RunID: response.RunID, Accepted: &accepted, Comment: "Useful summary"}); err != nil {
		t.Fatal(err)
	}
	scope := &taskScope{operator: operator, offered: map[int64]Capability{}, published: map[int64]Capability{}}
	rows, err := scope.find(context.Background(), map[string]any{"query": "summarize"})
	if err != nil {
		t.Fatal(err)
	}
	active := rows.(map[string]any)["active"].([]Capability)
	if len(active) != 1 || len(active[0].Feedback) != 1 || !active[0].Feedback[0].Accepted {
		t.Fatalf("feedback was not offered: %+v", active)
	}
	before := store.creates
	if _, err = scope.publish(context.Background(), map[string]any{"action": "reject", "descriptorId": active[0].DescriptorID, "reason": "forged assessment"}); err == nil || store.creates != before {
		t.Fatal("a discovered prior revision acquired same-task assessment authority")
	}
}

func TestOperatorAuthenticationAndRunReceiptRevisionBinding(t *testing.T) {
	operator, store, _ := operatorFixture(t, nil)
	if !operator.Authorized("Bearer fixture-credential") || operator.Authorized("Bearer unrelated") || operator.Authorized("fixture-credential") {
		t.Fatal("configured credential authentication failed")
	}
	result := operator.Run(context.Background(), TaskRequest{Task: "Summarize", Parameters: map[string]any{}})
	if result.Outcome != "answered" {
		t.Fatal(result)
	}
	node := store.nodes[result.RunID]
	var receipt taskReceipt
	if err := decode(node.Content, &receipt); err != nil {
		t.Fatal(err)
	}
	receipt.Process = &Identity{ID: 999, Name: "other", Hash: Hash("foreign")}
	raw, _ := json.Marshal(receipt)
	node.Content = string(raw)
	store.nodes[result.RunID] = node
	accepted := false
	before := store.creates
	if err := operator.Feedback(context.Background(), FeedbackRequest{RunID: result.RunID, Accepted: &accepted}); err == nil || store.creates != before {
		t.Fatal("feedback mutated a different revision")
	}
}
