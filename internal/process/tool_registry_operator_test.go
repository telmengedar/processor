//go:build integration

package process

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const otherSortSource = "def run(args):\n return 'other'"

func registeredToolBlueprint(toolSymbol string, tool Tool) Blueprint {
	return Blueprint{Version: 2, Name: "Sorted list", Entry: "sort", Inputs: map[string]Declaration{"task": {Type: "string"}, "parameters": {Type: "object"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: toolSymbol, Type: "process-tool", Name: "sorter", Body: tool},
		{Symbol: "sort", Type: "process-step", Name: "sort", Body: Step{Version: 2, Key: "sort", Kind: "action", Input: map[string]any{"items": []any{"bb", "a", "bb", "aa"}}, Exports: map[string]any{"answer": observed("value")}}},
		{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"answer": carried("answer")}}},
	}, Edges: []DraftEdge{{From: toolSymbol, To: "sort", Role: "tool"}, {From: "sort", To: "finish", Default: true}}}
}

func publishBlueprint(scope *taskScope, b Blueprint) (Capability, map[string]any, error) {
	proposal := Proposal{Outcome: "propose", TaskClass: "Sort distinct values", Examples: []string{}, Parameters: map[string]string{}, Blueprint: &b}
	value, err := scope.publish(context.Background(), map[string]any{"action": "publish", "proposal": jsonValue(proposal)})
	receipt, _ := value.(map[string]any)
	if err != nil {
		return Capability{}, receipt, err
	}
	capability, _ := receipt["capability"].(Capability)
	return capability, receipt, nil
}

func publishRegisteredSort(t *testing.T, o *Operator) Capability {
	t.Helper()
	capability, receipt, err := publishBlueprint(newTaskScope(o), registeredToolBlueprint("sorter", registeredSortTool()))
	if err != nil {
		t.Fatalf("%v %+v", err, receipt)
	}
	return capability
}

func callPublished(o *Operator, capability Capability) (*taskScope, map[string]any, error) {
	scope := newTaskScope(o)
	scope.published[capability.DescriptorID] = capability
	value, err := scope.call(context.Background(), map[string]any{"descriptorId": capability.DescriptorID})
	result, _ := value.(map[string]any)
	return scope, result, err
}

func requireCallRuns(t *testing.T, o *Operator, capability Capability) {
	t.Helper()
	scope, result, err := callPublished(o, capability)
	output, _ := result["output"].(map[string]any)
	if err != nil || output["answer"] != "a,aa,bb" || scope.budget.Dispatches != 1 {
		t.Fatalf("the registered tool did not run: %v %+v dispatches=%d", err, result, scope.budget.Dispatches)
	}
}

func requireCallRefused(t *testing.T, o *Operator, capability Capability, code string) {
	t.Helper()
	scope, _, err := callPublished(o, capability)
	if asError(err, "").Code != code || scope.budget.Dispatches != 0 {
		t.Fatalf("the call was not refused with %s before any dispatch: %v dispatches=%d", code, err, scope.budget.Dispatches)
	}
}

func TestMaterialsListsEligibleRegistrations(t *testing.T) {
	t.Parallel()
	o, store, _ := operatorFixture(t, nil)
	registerSort(t, o)
	retired := registeredSortTool()
	retired.Name = "retired_tool"
	plantRegistration(t, store, o, retired, registeredSortSource, "retired")
	drifted := registeredSortTool()
	drifted.Name = "drifted_tool"
	_, code := plantRegistration(t, store, o, drifted, registeredSortSource, "active")
	n := store.nodes[code]
	n.Content = "changed"
	store.nodes[code] = n
	for _, source := range []string{"def run(args):\n return 1", "def run(args):\n return 2"} {
		twin := registeredSortTool()
		twin.Name = "twin_tool"
		plantRegistration(t, store, o, twin, source, "active")
	}
	record, _ := store.CreateTaskNode(context.Background(), registrationType, "garbage", o.Profile.RegistryRoot, 0)
	_ = store.SetProcessContent(context.Background(), record, "not json")
	_ = store.SetTaskStatus(context.Background(), record, "active")
	materials, err := o.materials(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	catalogue, _ := materials["catalogue"].([]Tool)
	if len(catalogue) != 2 || hashJSON(catalogue[0]) != hashJSON(o.Profile.Catalogue[0]) || hashJSON(catalogue[1]) != hashJSON(registeredSortTool()) {
		t.Fatalf("the catalogue is not the release catalogue followed by exactly the eligible registration: %+v", catalogue)
	}
	if len(readRegistry(t, o).records) != 5 {
		t.Fatal("the ineligible records were not part of the scenario")
	}
}

func TestMaterialsChecksTheReleaseCatalogueBeforeTheRegistry(t *testing.T) {
	t.Parallel()
	o, store, _ := operatorFixture(t, nil)
	for _, binding := range o.Profile.Documentation {
		if binding.Role == "tools" {
			n := store.nodes[binding.ID]
			n.Content = "[]"
			store.nodes[binding.ID] = n
		}
	}
	store.fail = "registrations"
	if _, err := o.materials(context.Background()); asError(err, "").Code != "invalid_operator_config" {
		t.Fatalf("the registry was read before the release equality check: %v", err)
	}
}

func TestAdmitSubstitutesRegisteredCode(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("inserts the registered bytes under a fresh symbol and names the code identity", func(t *testing.T) {
		t.Parallel()
		o, _, _ := operatorFixture(t, nil)
		registerSort(t, o)
		admitted, tools, err := o.admit(ctx, registeredToolBlueprint("toolcode1", registeredSortTool()))
		if err != nil {
			t.Fatal(err)
		}
		inserted := admitted.Nodes[len(admitted.Nodes)-1]
		binding := admitted.Nodes[0].Body.(map[string]any)["code"]
		if inserted.Type != toolCodeType || inserted.Body != registeredSortSource || inserted.Symbol != "toolcode2" || inserted.Name != "unique_sort" || len(admitted.Nodes) != 4 {
			t.Fatalf("unexpected inserted node: %+v", inserted)
		}
		if reference, _ := binding.(map[string]any); reference["nodeRef"] != "toolcode2" || len(tools) != 1 || tools[0] != "python:"+Hash(registeredSortSource) {
			t.Fatalf("unexpected binding %v or identity %v", binding, tools)
		}
	})
	t.Run("does not charge the inserted bytes to the draft bound", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		large := registeredSortSource + "\n#" + strings.Repeat("x", 20<<10)
		plantRegistration(t, store, o, registeredSortTool(), large, "active")
		admitted, _, err := o.admit(ctx, registeredToolBlueprint("sorter", registeredSortTool()))
		if err != nil || admitted.Nodes[len(admitted.Nodes)-1].Body != large {
			t.Fatalf("a registered source over the draft bound was refused: %v", err)
		}
	})
	t.Run("admits a narrower schema than the registered one", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		wide := registeredSortTool()
		wide.Schema.AdditionalProperties = true
		plantRegistration(t, store, o, wide, registeredSortSource, "active")
		if _, _, err := o.admit(ctx, registeredToolBlueprint("sorter", registeredSortTool())); err != nil {
			t.Fatalf("a narrower schema was refused: %v", err)
		}
		wider := registeredToolBlueprint("sorter", wide)
		wider.Nodes[0].Body = wide
		if _, _, err := o.admit(ctx, wider); err != nil {
			t.Fatalf("an identical schema was refused: %v", err)
		}
	})
	t.Run("publishes, loads and passes the re-check, and the process runs the tool", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		receipt := registerSort(t, o)
		capability := publishRegisteredSort(t, o)
		if len(capability.Tools) != 1 || capability.Tools[0] != "python:"+receipt.CodeSHA256 {
			t.Fatalf("unexpected descriptor tools %v", capability.Tools)
		}
		snapshot, err := Load(ctx, operatorGraph{operator: o}, Request{ProcessID: capability.Process.ID})
		if err != nil {
			t.Fatal(err)
		}
		if retired, err := o.recheck(ctx, snapshot); retired || err != nil {
			t.Fatalf("the published process fails the re-check: %v", err)
		}
		inserted := 0
		for _, n := range snapshot.Nodes {
			if n.Type == toolCodeType && n.Content == registeredSortSource && n.RootNodeID == o.Profile.DefinitionRoot {
				inserted++
			}
		}
		if inserted != 1 || nodesOfType(store, toolCodeType) != 2 {
			t.Fatalf("the code was not inserted as a definition member: %d", inserted)
		}
		requireCallRuns(t, o, capability)
	})
	for _, test := range []struct {
		name   string
		code   string
		change func(*testing.T, *Operator, *operatorFixtureStore, *Blueprint, ToolReceipt)
	}{
		{"carrying a code number", "invalid_proposal", func(_ *testing.T, _ *Operator, _ *operatorFixtureStore, b *Blueprint, _ ToolReceipt) {
			b.Nodes[0].Body = map[string]any{"version": 2, "name": "unique_sort", "description": "d", "schema": registeredSortTool().Schema, "code": 5}
		}},
		{"carrying a code reference", "invalid_proposal", func(_ *testing.T, _ *Operator, _ *operatorFixtureStore, b *Blueprint, _ ToolReceipt) {
			b.Nodes[0].Body = map[string]any{"version": 2, "name": "unique_sort", "description": "d", "schema": registeredSortTool().Schema, "code": map[string]any{"nodeRef": "own"}}
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "own", Type: toolCodeType, Name: "own", Body: "def run(args):\n return 1"})
		}},
		{"a code node without a tool", "invalid_proposal", func(_ *testing.T, _ *Operator, _ *operatorFixtureStore, b *Blueprint, _ ToolReceipt) {
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "own", Type: toolCodeType, Name: "own", Body: "def run(args):\n return 1"})
		}},
		{"an unknown name", "missing_capability", func(_ *testing.T, _ *Operator, _ *operatorFixtureStore, b *Blueprint, _ ToolReceipt) {
			tool := registeredSortTool()
			tool.Name = "unknown_tool"
			b.Nodes[0].Body = tool
		}},
		{"a wider schema", "missing_capability", func(_ *testing.T, _ *Operator, _ *operatorFixtureStore, b *Blueprint, _ ToolReceipt) {
			tool := registeredSortTool()
			tool.Schema.AdditionalProperties = true
			b.Nodes[0].Body = tool
		}},
		{"a retired registration", "missing_capability", func(t *testing.T, o *Operator, _ *operatorFixtureStore, _ *Blueprint, receipt ToolReceipt) {
			if _, err := RetireTool(ctx, o.Store, o.Profile, receipt.RegistrationID); err != nil {
				t.Fatal(err)
			}
		}},
		{"an ambiguous name", "missing_capability", func(t *testing.T, o *Operator, s *operatorFixtureStore, _ *Blueprint, _ ToolReceipt) {
			plantRegistration(t, s, o, registeredSortTool(), "def run(args):\n return 1", "active")
		}},
	} {
		t.Run("refuses "+test.name, func(t *testing.T) {
			t.Parallel()
			o, store, _ := operatorFixture(t, nil)
			receipt := registerSort(t, o)
			b := registeredToolBlueprint("sorter", registeredSortTool())
			test.change(t, o, store, &b, receipt)
			creates := store.creates
			_, _, err := o.admit(ctx, b)
			if asError(err, "").Code != test.code || store.creates != creates {
				t.Fatalf("expected %s before any write: %v", test.code, err)
			}
		})
	}
	t.Run("records a gap for an unknown name", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		if nodesOfType(store, "capability-gap") != 0 {
			t.Fatal("a gap existed before the proposal")
		}
		tool := registeredSortTool()
		tool.Name = "unknown_tool"
		_, receipt, err := publishBlueprint(newTaskScope(o), registeredToolBlueprint("sorter", tool))
		if err != nil || receipt["outcome"] != "missing_capability" || nodesOfType(store, "capability-gap") != 1 {
			t.Fatalf("the unmet tool was not recorded as a gap: %v %+v", err, receipt)
		}
	})
}

func TestRetiredRegistrationRefusedAtCall(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o, store, _ := operatorFixture(t, nil)
	receipt := registerSort(t, o)
	capability := publishRegisteredSort(t, o)
	requireCallRuns(t, o, capability)
	if _, err := RetireTool(ctx, o.Store, o.Profile, receipt.RegistrationID); err != nil {
		t.Fatal(err)
	}
	if nodesOfType(store, "process-feedback") != 0 || store.owners[capability.DescriptorID].Status != "active" {
		t.Fatal("the descriptor was demoted before the refused call")
	}
	scope, _, err := callPublished(o, capability)
	if asError(err, "").Code != "scope_denied" || scope.budget.Dispatches != 0 || scope.budget.Executions != 1 {
		t.Fatalf("the retired tool was not refused at re-check: %v %+v", err, *scope.budget)
	}
	if nodesOfType(store, "process-feedback") != 1 || store.owners[capability.DescriptorID].Status != "failed" {
		t.Fatalf("the descriptor was not demoted with one rejection record: %d %s", nodesOfType(store, "process-feedback"), store.owners[capability.DescriptorID].Status)
	}
	requireCallRefused(t, o, capability, "registry_unavailable")
	if nodesOfType(store, "process-feedback") != 1 {
		t.Fatal("a second refused call wrote another rejection")
	}
	found, err := newTaskScope(o).find(ctx, map[string]any{"query": "sort"})
	if err != nil {
		t.Fatal(err)
	}
	groups := found.(map[string]any)
	negative, active := groups["negative"].([]Capability), groups["active"].([]Capability)
	if len(negative) != 1 || negative[0].DescriptorID != capability.DescriptorID || len(active) != 0 {
		t.Fatalf("the demoted descriptor is still offered: %+v", groups)
	}
	if _, _, err = o.admit(ctx, registeredToolBlueprint("sorter", registeredSortTool())); asError(err, "").Code != "missing_capability" {
		t.Fatalf("a new admission named the retired tool: %v", err)
	}
}

func TestRecheckNonFinalRefusalDoesNotDemote(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, test := range []struct {
		name   string
		damage func(*testing.T, *Operator, *operatorFixtureStore, ToolReceipt) func()
	}{
		{"ambiguous name", func(t *testing.T, o *Operator, s *operatorFixtureStore, _ ToolReceipt) func() {
			twin, _ := plantRegistration(t, s, o, registeredSortTool(), "def run(args):\n return 1", "active")
			return func() {
				if _, err := RetireTool(ctx, o.Store, o.Profile, twin); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"drifted code node", func(_ *testing.T, _ *Operator, s *operatorFixtureStore, receipt ToolReceipt) func() {
			n := s.nodes[receipt.CodeID]
			n.Content = "def run(args):\n return 'changed'"
			s.nodes[receipt.CodeID] = n
			return func() {
				n.Content = registeredSortSource
				s.nodes[receipt.CodeID] = n
			}
		}},
		{"lost record", func(_ *testing.T, _ *Operator, s *operatorFixtureStore, receipt ToolReceipt) func() {
			lost := s.owners[receipt.RegistrationID]
			delete(s.owners, receipt.RegistrationID)
			return func() { s.owners[receipt.RegistrationID] = lost }
		}},
		{"status-less record", func(_ *testing.T, _ *Operator, s *operatorFixtureStore, receipt ToolReceipt) func() {
			n := s.owners[receipt.RegistrationID]
			n.Status = ""
			s.owners[receipt.RegistrationID] = n
			return func() {
				n.Status = "active"
				s.owners[receipt.RegistrationID] = n
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store, _ := operatorFixture(t, nil)
			receipt := registerSort(t, o)
			capability := publishRegisteredSort(t, o)
			requireCallRuns(t, o, capability)
			restore := test.damage(t, o, store, receipt)
			writes := store.statusWrites
			requireCallRefused(t, o, capability, "scope_denied")
			if nodesOfType(store, "process-feedback") != 0 || store.statusWrites != writes || store.owners[capability.DescriptorID].Status != "active" {
				t.Fatal("a repairable state demoted the descriptor")
			}
			restore()
			requireCallRuns(t, o, capability)
		})
	}
}

func TestRecheckHashesTheCodeAndTheContractAgainstTheRegistry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, test := range []struct {
		name    string
		tool    func(*Tool)
		extra   []DraftNode
		source  string
		refused bool
	}{
		{name: "the registered contract and bytes"},
		{name: "another name", tool: func(tool *Tool) { tool.Name = "other_sort" }, refused: true},
		{name: "a wider schema", tool: func(tool *Tool) { tool.Schema.AdditionalProperties = true }, refused: true},
		{name: "other bytes", source: "def run(args):\n return 'unregistered'", refused: true},
		{name: "the bytes of another registered tool", source: otherSortSource, refused: true},
		{name: "an unpinned code member", extra: []DraftNode{{Symbol: "spare", Type: toolCodeType, Name: "spare", Body: "def run(args):\n return 'spare'"}}, refused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, _, _ := operatorFixture(t, nil)
			registerSort(t, o)
			other := registeredSortTool()
			other.Name = "other_sort"
			if _, err := RegisterTool(ctx, o.Store, o.Profile, ToolRegistration{Tool: other, Source: otherSortSource}); err != nil {
				t.Fatal(err)
			}
			tool, source := registeredSortTool(), registeredSortSource
			if test.tool != nil {
				test.tool(&tool)
			}
			if test.source != "" {
				source = test.source
			}
			b := registeredToolBlueprint("sorter", tool)
			b.Nodes[0].Body = map[string]any{"version": 2, "name": tool.Name, "description": tool.Description, "schema": tool.Schema, "code": map[string]any{"nodeRef": "source"}}
			b.Nodes = append(append(b.Nodes, DraftNode{Symbol: "source", Type: toolCodeType, Name: "source", Body: source}), test.extra...)
			publisher := &taskPublisher{operator: o, allocated: map[int64]bool{}}
			publication, err := Import(ctx, publisher, b)
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := Load(ctx, operatorGraph{operator: o}, Request{ProcessID: publication.ProcessID})
			if err != nil {
				t.Fatal(err)
			}
			retired, err := o.recheck(ctx, snapshot)
			if test.refused != (err != nil) || retired || err != nil && asError(err, "").Code != "scope_denied" {
				t.Fatalf("unexpected re-check result retired=%v err=%v", retired, err)
			}
		})
	}
}

func TestRegistryReadErrorFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o, store, _ := operatorFixture(t, nil)
	registerSort(t, o)
	capability := publishRegisteredSort(t, o)
	requireCallRuns(t, o, capability)
	snapshot, err := Load(ctx, operatorGraph{operator: o}, Request{ProcessID: capability.Process.ID})
	if err != nil {
		t.Fatal(err)
	}
	store.fail = "registrations"
	if _, err = o.materials(ctx); asError(err, "").Code != "registry_unavailable" {
		t.Fatalf("materials survived a registry read error: %v", err)
	}
	if _, _, err = o.admit(ctx, generatedFixtureBlueprint()); err != nil {
		t.Fatalf("a builtin-only draft read the registry: %v", err)
	}
	gaps := nodesOfType(store, "capability-gap")
	if _, _, err = publishBlueprint(newTaskScope(o), registeredToolBlueprint("sorter", registeredSortTool())); asError(err, "").Code != "registry_unavailable" || nodesOfType(store, "capability-gap") != gaps {
		t.Fatalf("admit did not fail closed without a gap: %v", err)
	}
	if retired, err := o.recheck(ctx, snapshot); retired || asError(err, "").Code != "registry_unavailable" {
		t.Fatalf("re-check treated a read error as an answer: retired=%v err=%v", retired, err)
	}
	writes := store.statusWrites
	requireCallRefused(t, o, capability, "registry_unavailable")
	if nodesOfType(store, "process-feedback") != 0 || store.statusWrites != writes {
		t.Fatal("a read error demoted the descriptor")
	}
	store.fail = ""
	requireCallRuns(t, o, capability)
}

func TestRegistryDoesNotInvalidateDescriptors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o, store, _ := operatorFixture(t, nil)
	registerSort(t, o)
	registered := publishRegisteredSort(t, o)
	builtin, _, err := publishLifecycle(t, o)
	if err != nil {
		t.Fatal(err)
	}
	catalogue := hashJSON(o.Profile.Catalogue)
	contents := map[int64]string{registered.DescriptorID: store.nodes[registered.DescriptorID].Content, builtin.DescriptorID: store.nodes[builtin.DescriptorID].Content}
	other := registeredSortTool()
	other.Name = "other_sort"
	added, err := RegisterTool(ctx, o.Store, o.Profile, ToolRegistration{Tool: other, Source: "def run(args):\n return 1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = o.materials(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = RetireTool(ctx, o.Store, o.Profile, added.RegistrationID); err != nil {
		t.Fatal(err)
	}
	if hashJSON(o.Profile.Catalogue) != catalogue {
		t.Fatal("the release catalogue changed")
	}
	for id, content := range contents {
		node := store.owners[id]
		node.Anchor = store.nodes[id]
		fresh, err := o.capability(node)
		if store.nodes[id].Content != content || err != nil || fresh.CatalogueHash != catalogue || store.owners[id].Status != "active" {
			t.Fatalf("descriptor %d was invalidated: %v", id, err)
		}
	}
	requireCallRuns(t, o, registered)
}

type secondListingFaultStore struct {
	*operatorFixtureStore
	listings int
}

func (s *secondListingFaultStore) ToolRegistrations(ctx context.Context, root int64) ([]RegistryNode, error) {
	s.listings++
	if s.listings == 2 {
		return nil, fmt.Errorf("fixture registry failure")
	}
	return s.operatorFixtureStore.ToolRegistrations(ctx, root)
}

func TestPublishFailsClosedWhenTheRegistryFailsAtRecheck(t *testing.T) {
	t.Parallel()
	o, base, _ := operatorFixture(t, nil)
	registerSort(t, o)
	store := &secondListingFaultStore{operatorFixtureStore: base}
	o.Store = store
	_, repair, err := publishBlueprint(newTaskScope(o), registeredToolBlueprint("sorter", registeredSortTool()))
	if store.listings != 2 || nodesOfType(base, toolCodeType) != 2 {
		t.Fatalf("admission did not pass before the re-check read: listings=%d", store.listings)
	}
	if asError(err, "").Code != "registry_unavailable" || repair["phase"] != "definition_admission" || nodesOfType(base, "process-capability") != 0 {
		t.Fatalf("publication did not fail closed at re-check: %v %+v", err, repair)
	}
}
