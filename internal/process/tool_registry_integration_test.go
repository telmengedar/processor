//go:build integration

package process

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
)

func registerSort(t *testing.T, o *Operator) ToolReceipt {
	t.Helper()
	receipt, err := RegisterTool(context.Background(), o.Store, o.Profile, ToolRegistration{Tool: registeredSortTool(), Source: registeredSortSource})
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func plantRegistration(t *testing.T, store *operatorFixtureStore, o *Operator, tool Tool, source, status string) (record, code int64) {
	t.Helper()
	ctx := context.Background()
	root := o.Profile.RegistryRoot
	code, _ = store.CreateTaskNode(ctx, toolCodeType, tool.Name, root, 0)
	_ = store.SetProcessContent(ctx, code, source)
	body, _ := json.Marshal(toolRecord{Tool: tool, Code: Member{ID: code, SHA256: Hash(source)}})
	record, _ = store.CreateTaskNode(ctx, registrationType, tool.Name, root, 0)
	_ = store.SetProcessContent(ctx, record, string(body))
	_ = store.LinkProcessNodes(ctx, Edge{Source: record, Target: code, LinkType: "None"})
	if status != "" {
		_ = store.SetTaskStatus(ctx, record, status)
	}
	return record, code
}

func readRegistry(t *testing.T, o *Operator) toolRegistry {
	t.Helper()
	registry, err := o.readToolRegistry(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func nodesOfType(store *operatorFixtureStore, kind string) int {
	count := 0
	for _, n := range store.owners {
		if n.Type == kind {
			count++
		}
	}
	return count
}

type readbackFaultStore struct {
	*operatorFixtureStore
	hidden int64
}

func (s *readbackFaultStore) SetTaskStatus(ctx context.Context, id int64, status string) error {
	err := s.operatorFixtureStore.SetTaskStatus(ctx, id, status)
	s.hidden = id
	return err
}

func (s *readbackFaultStore) OperatorNode(ctx context.Context, id int64) (RegistryNode, bool, error) {
	if s.hidden == id {
		s.hidden = 0
		return RegistryNode{}, false, fmt.Errorf("readback unavailable")
	}
	return s.operatorFixtureStore.OperatorNode(ctx, id)
}

type nodeFaultStore struct {
	*operatorFixtureStore
	id int64
}

func (s *nodeFaultStore) OperatorNode(ctx context.Context, id int64) (RegistryNode, bool, error) {
	if id == s.id {
		return RegistryNode{}, false, fmt.Errorf("node read unavailable")
	}
	return s.operatorFixtureStore.OperatorNode(ctx, id)
}

func TestRegisterToolProtocol(t *testing.T) {
	t.Parallel()
	o, store, _ := operatorFixture(t, nil)
	receipt := registerSort(t, o)
	code, record := store.owners[receipt.CodeID], store.owners[receipt.RegistrationID]
	if store.nodes[receipt.CodeID].Content != registeredSortSource {
		t.Fatalf("code node is not the raw submitted source: %q", store.nodes[receipt.CodeID].Content)
	}
	for _, n := range []RegistryNode{code, record} {
		if n.RootNodeID != o.Profile.RegistryRoot || n.OwnerID != 7 || n.Access != 0 {
			t.Fatalf("node is not private under the registry root: %+v", n)
		}
	}
	if code.Type != toolCodeType || record.Type != registrationType || record.Status != "active" || receipt.Status != "active" || receipt.CodeSHA256 != Hash(registeredSortSource) {
		t.Fatalf("unexpected registration %+v code=%+v record=%+v", receipt, code, record)
	}
	var body toolRecord
	if decode(store.nodes[receipt.RegistrationID].Content, &body) != nil || body.Code != (Member{ID: receipt.CodeID, SHA256: Hash(registeredSortSource)}) || body.Tool.Name != "unique_sort" {
		t.Fatalf("record does not pin the code: %s", store.nodes[receipt.RegistrationID].Content)
	}
	linked := false
	for _, edge := range store.edges {
		linked = linked || edge.Source == receipt.RegistrationID && edge.Target == receipt.CodeID
	}
	if !linked {
		t.Fatal("record is not linked to its code node")
	}
	if registry := readRegistry(t, o); len(registry.eligible()) != 1 {
		t.Fatalf("registration is not eligible: %+v", registry)
	}
}

func TestRegisterToolRefusesInvalidInputAndTakenNamesBeforeAnyWrite(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		change func(*Tool, *string)
	}{
		{"blank source", func(_ *Tool, source *string) { *source = " \n" }},
		{"non-UTF-8 source", func(_ *Tool, source *string) { *source = "def run(a): return '\xff'" }},
		{"catalogue name", func(tool *Tool, _ *string) { tool.Name = "select" }},
		{"invalid name", func(tool *Tool, _ *string) { tool.Name = "two words" }},
		{"blank description", func(tool *Tool, _ *string) { tool.Description = " " }},
		{"version 1", func(tool *Tool, _ *string) { tool.Version = 1 }},
		{"non-object schema", func(tool *Tool, _ *string) { tool.Schema = Schema{Type: "string"} }},
		{"builtin", func(tool *Tool, _ *string) { tool.Builtin = "select" }},
		{"code", func(tool *Tool, _ *string) { tool.Code = 9 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store, _ := operatorFixture(t, nil)
			tool, source := registeredSortTool(), registeredSortSource
			test.change(&tool, &source)
			creates := store.creates
			_, err := RegisterTool(context.Background(), o.Store, o.Profile, ToolRegistration{Tool: tool, Source: source})
			if asError(err, "").Code != "invalid_registration" || store.creates != creates {
				t.Fatalf("registration was not refused before any write: %v", err)
			}
		})
	}
	t.Run("taken name", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		registerSort(t, o)
		if !readRegistry(t, o).carries("unique_sort") {
			t.Fatal("the name is not carried by a candidate")
		}
		creates := store.creates
		_, err := RegisterTool(context.Background(), o.Store, o.Profile, ToolRegistration{Tool: registeredSortTool(), Source: "def run(args):\n return 1"})
		if asError(err, "").Code != "invalid_registration" || store.creates != creates {
			t.Fatalf("a duplicate name was registered: %v", err)
		}
	})
	t.Run("name shared by two candidates", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		plantRegistration(t, store, o, registeredSortTool(), "def run(args):\n return 1", "active")
		plantRegistration(t, store, o, registeredSortTool(), "def run(args):\n return 2", "active")
		registry := readRegistry(t, o)
		if !registry.carries("unique_sort") || len(registry.eligible()) != 0 {
			t.Fatalf("the duplicate pair is not ambiguous: %+v", registry)
		}
		creates := store.creates
		_, err := RegisterTool(context.Background(), o.Store, o.Profile, ToolRegistration{Tool: registeredSortTool(), Source: registeredSortSource})
		if asError(err, "").Code != "invalid_registration" || store.creates != creates {
			t.Fatalf("a third duplicate was registered: %v", err)
		}
	})
}

func TestRegisterToolInterruptionsLeaveConvergentState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("code content not written", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		store.fail = "content"
		receipt, err := RegisterTool(ctx, o.Store, o.Profile, ToolRegistration{Tool: registeredSortTool(), Source: registeredSortSource})
		if err == nil || receipt.CodeID <= 0 || receipt.RegistrationID != 0 || nodesOfType(store, toolCodeType) != 1 {
			t.Fatalf("the interruption was not reached: %+v %v", receipt, err)
		}
		if len(readRegistry(t, o).records) != 0 {
			t.Fatal("an orphan code node became visible")
		}
		store.fail = ""
		registerSort(t, o)
		if registry := readRegistry(t, o); len(registry.eligible()) != 1 || nodesOfType(store, toolCodeType) != 2 {
			t.Fatalf("resend did not converge: %+v", registry)
		}
	})
	t.Run("record link not confirmed", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		store.fail = "link"
		receipt, err := RegisterTool(ctx, o.Store, o.Profile, ToolRegistration{Tool: registeredSortTool(), Source: registeredSortSource})
		if err == nil || receipt.RegistrationID <= 0 || receipt.Status != "" {
			t.Fatalf("the interruption was not reached: %+v %v", receipt, err)
		}
		if registry := readRegistry(t, o); len(registry.records) != 1 || len(registry.candidates) != 0 {
			t.Fatalf("a status-less orphan is visible as a candidate: %+v", registry)
		}
		store.fail = ""
		registerSort(t, o)
		if _, err = RetireTool(ctx, o.Store, o.Profile, receipt.RegistrationID); err != nil || store.owners[receipt.RegistrationID].Status != "retired" {
			t.Fatalf("the orphan could not be retired: %v", err)
		}
		if len(readRegistry(t, o).eligible()) != 1 {
			t.Fatal("resend did not converge")
		}
	})
	t.Run("status landed but readback failed", func(t *testing.T) {
		t.Parallel()
		o, base, _ := operatorFixture(t, nil)
		store := &readbackFaultStore{operatorFixtureStore: base}
		o.Store = store
		receipt, err := RegisterTool(ctx, store, o.Profile, ToolRegistration{Tool: registeredSortTool(), Source: registeredSortSource})
		if err == nil || receipt.Status != "unknown" || base.owners[receipt.RegistrationID].Status != "active" {
			t.Fatalf("the interruption was not reached: %+v %v", receipt, err)
		}
		creates := base.creates
		if _, err = RegisterTool(ctx, store, o.Profile, ToolRegistration{Tool: registeredSortTool(), Source: registeredSortSource}); asError(err, "").Code != "invalid_registration" || base.creates != creates {
			t.Fatalf("resend added a duplicate: %v", err)
		}
	})
	t.Run("status write lost", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		store.fail = "status"
		receipt, err := RegisterTool(ctx, o.Store, o.Profile, ToolRegistration{Tool: registeredSortTool(), Source: registeredSortSource})
		if err == nil || receipt.Status != "unknown" || store.owners[receipt.RegistrationID].Status != "" {
			t.Fatalf("the interruption was not reached: %+v %v", receipt, err)
		}
		store.fail = ""
		second := registerSort(t, o)
		if _, err = RetireTool(ctx, o.Store, o.Profile, receipt.RegistrationID); err != nil {
			t.Fatal(err)
		}
		eligible := readRegistry(t, o).eligible()
		if len(eligible) != 1 || eligible[0].id != second.RegistrationID {
			t.Fatalf("resend did not converge: %+v", eligible)
		}
	})
}

func TestRetireTool(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, test := range []struct {
		name  string
		setup func(*testing.T, *Operator, *operatorFixtureStore) int64
	}{
		{"active", func(t *testing.T, o *Operator, _ *operatorFixtureStore) int64 {
			return registerSort(t, o).RegistrationID
		}},
		{"failed", func(t *testing.T, o *Operator, s *operatorFixtureStore) int64 {
			record, _ := plantRegistration(t, s, o, registeredSortTool(), registeredSortSource, "failed")
			return record
		}},
		{"status-less orphan with content", func(t *testing.T, o *Operator, s *operatorFixtureStore) int64 {
			record, _ := plantRegistration(t, s, o, registeredSortTool(), registeredSortSource, "")
			return record
		}},
		{"ambiguous duplicate", func(t *testing.T, o *Operator, s *operatorFixtureStore) int64 {
			plantRegistration(t, s, o, registeredSortTool(), "def run(args):\n return 1", "active")
			record, _ := plantRegistration(t, s, o, registeredSortTool(), "def run(args):\n return 2", "active")
			if len(readRegistry(t, o).eligible()) != 0 {
				t.Fatal("the duplicate is not ambiguous")
			}
			return record
		}},
		{"hash-drifted", func(t *testing.T, o *Operator, s *operatorFixtureStore) int64 {
			record, code := plantRegistration(t, s, o, registeredSortTool(), registeredSortSource, "active")
			n := s.nodes[code]
			n.Content = "def run(args):\n return 'changed'"
			s.nodes[code] = n
			if len(readRegistry(t, o).candidates) != 0 {
				t.Fatal("the record did not drift")
			}
			return record
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store, _ := operatorFixture(t, nil)
			id := test.setup(t, o, store)
			receipt, err := RetireTool(ctx, o.Store, o.Profile, id)
			if err != nil || receipt.Status != "retired" || receipt.RegistrationID != id || store.owners[id].Status != "retired" {
				t.Fatalf("retire failed: %+v %v", receipt, err)
			}
		})
	}
	t.Run("already retired writes nothing", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		id := registerSort(t, o).RegistrationID
		if _, err := RetireTool(ctx, o.Store, o.Profile, id); err != nil {
			t.Fatal(err)
		}
		writes := store.statusWrites
		receipt, err := RetireTool(ctx, o.Store, o.Profile, id)
		if err != nil || receipt.Status != "retired" || store.statusWrites != writes {
			t.Fatalf("second retire wrote or failed: %+v %v", receipt, err)
		}
	})
	t.Run("status landed but readback failed", func(t *testing.T) {
		t.Parallel()
		o, base, _ := operatorFixture(t, nil)
		id := registerSort(t, o).RegistrationID
		store := &readbackFaultStore{operatorFixtureStore: base}
		o.Store = store
		receipt, err := RetireTool(ctx, store, o.Profile, id)
		if err == nil || receipt.Status != "unknown" || base.owners[id].Status != "retired" {
			t.Fatalf("the interruption was not reached: %+v %v", receipt, err)
		}
		writes := base.statusWrites
		if receipt, err = RetireTool(ctx, store, o.Profile, id); err != nil || receipt.Status != "retired" || base.statusWrites != writes {
			t.Fatalf("running retire again did not converge: %+v %v", receipt, err)
		}
	})
	for _, test := range []struct {
		name  string
		setup func(*Operator, *operatorFixtureStore) int64
	}{
		{"other type", func(o *Operator, s *operatorFixtureStore) int64 {
			id, _ := s.CreateTaskNode(ctx, "process-capability", "x", o.Profile.RegistryRoot, 0)
			return id
		}},
		{"other root", func(o *Operator, s *operatorFixtureStore) int64 {
			record, _ := plantRegistration(t, s, o, registeredSortTool(), registeredSortSource, "active")
			n := s.nodes[record]
			n.RootNodeID = o.Profile.ControlRoot
			s.nodes[record] = n
			return record
		}},
		{"not private", func(o *Operator, s *operatorFixtureStore) int64 {
			record, _ := plantRegistration(t, s, o, registeredSortTool(), registeredSortSource, "active")
			n := s.owners[record]
			n.Access = 1
			s.owners[record] = n
			return record
		}},
		{"not owned", func(o *Operator, s *operatorFixtureStore) int64 {
			record, _ := plantRegistration(t, s, o, registeredSortTool(), registeredSortSource, "active")
			n := s.owners[record]
			n.OwnerID = 9
			s.owners[record] = n
			return record
		}},
		{"orphan without content", func(o *Operator, s *operatorFixtureStore) int64 {
			id, _ := s.CreateTaskNode(ctx, registrationType, "unique_sort", o.Profile.RegistryRoot, 0)
			return id
		}},
		{"malformed content", func(o *Operator, s *operatorFixtureStore) int64 {
			id, _ := s.CreateTaskNode(ctx, registrationType, "unique_sort", o.Profile.RegistryRoot, 0)
			_ = s.SetProcessContent(ctx, id, `{"tool":{"version":2,"builtin":"select"},"code":{"id":1,"sha256":"x"}}`)
			return id
		}},
		{"unknown id", func(*Operator, *operatorFixtureStore) int64 { return 9999 }},
	} {
		t.Run("refuses "+test.name, func(t *testing.T) {
			t.Parallel()
			o, store, _ := operatorFixture(t, nil)
			id := test.setup(o, store)
			before, writes := store.owners[id].Status, store.statusWrites
			_, err := RetireTool(ctx, o.Store, o.Profile, id)
			if asError(err, "").Code != "invalid_registration" || store.owners[id].Status != before || store.statusWrites != writes {
				t.Fatalf("retire accepted a node that is not a valid record: %v", err)
			}
		})
	}
}

func TestRegistrationEligibilityLayers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("a shared name makes neither eligible until one is retired", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		first, _ := plantRegistration(t, store, o, registeredSortTool(), "def run(args):\n return 1", "active")
		second, _ := plantRegistration(t, store, o, registeredSortTool(), "def run(args):\n return 2", "active")
		registry := readRegistry(t, o)
		if len(registry.candidates) != 2 || len(registry.eligible()) != 0 {
			t.Fatalf("the pair is not ambiguous: %+v", registry)
		}
		if _, err := RetireTool(ctx, o.Store, o.Profile, first); err != nil {
			t.Fatal(err)
		}
		eligible := readRegistry(t, o).eligible()
		if len(eligible) != 1 || eligible[0].id != second {
			t.Fatalf("the survivor did not become eligible: %+v", eligible)
		}
	})
	t.Run("records that are not candidates do not block a name", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		plantRegistration(t, store, o, registeredSortTool(), "def run(args):\n return 1", "failed")
		_, drifted := plantRegistration(t, store, o, registeredSortTool(), "def run(args):\n return 2", "active")
		n := store.nodes[drifted]
		n.Content = "def run(args):\n return 3"
		store.nodes[drifted] = n
		_, hidden := plantRegistration(t, store, o, registeredSortTool(), "def run(args):\n return 4", "active")
		owner := store.owners[hidden]
		owner.Access = 1
		store.owners[hidden] = owner
		plantRegistration(t, store, o, registeredSortTool(), "def run(args):\n return 5", "")
		registry := readRegistry(t, o)
		if len(registry.records) != 4 || registry.carries("unique_sort") {
			t.Fatalf("a non-candidate carries the name: %+v", registry)
		}
		registerSort(t, o)
		if len(readRegistry(t, o).eligible()) != 1 {
			t.Fatal("the name stayed blocked")
		}
	})
	t.Run("a catalogue name or an invalid contract is no candidate", func(t *testing.T) {
		t.Parallel()
		o, store, _ := operatorFixture(t, nil)
		tool := registeredSortTool()
		tool.Name = "select"
		plantRegistration(t, store, o, tool, registeredSortSource, "active")
		blank := registeredSortTool()
		blank.Description = ""
		plantRegistration(t, store, o, blank, registeredSortSource, "active")
		plantRegistration(t, store, o, registeredSortTool(), " ", "active")
		registry := readRegistry(t, o)
		if len(registry.records) != 3 || len(registry.candidates) != 0 {
			t.Fatalf("an ineligible record became a candidate: %+v", registry)
		}
	})
	t.Run("a code node read error is an error and a missing node is a skip", func(t *testing.T) {
		t.Parallel()
		o, base, _ := operatorFixture(t, nil)
		_, code := plantRegistration(t, base, o, registeredSortTool(), registeredSortSource, "active")
		if len(readRegistry(t, o).candidates) != 1 {
			t.Fatal("positive control missing")
		}
		o.Store = &nodeFaultStore{operatorFixtureStore: base, id: code}
		if _, err := o.readToolRegistry(ctx); asError(err, "").Code != "registry_unavailable" {
			t.Fatalf("a failed code read was treated as no registration: %v", err)
		}
		o.Store = base
		delete(base.owners, code)
		if registry := readRegistry(t, o); len(registry.records) != 1 || len(registry.candidates) != 0 {
			t.Fatalf("a missing code node was not skipped: %+v", registry)
		}
	})
}

type altersWriteStore struct{ *operatorFixtureStore }

func (s altersWriteStore) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	return s.operatorFixtureStore.SetProcessTextContent(ctx, id, body+"#")
}

func TestRegisterToolRefusesCodeThatReadsBackDifferently(t *testing.T) {
	t.Parallel()
	o, base, _ := operatorFixture(t, nil)
	store := altersWriteStore{base}
	receipt, err := RegisterTool(context.Background(), store, o.Profile, ToolRegistration{Tool: registeredSortTool(), Source: registeredSortSource})
	if receipt.CodeID <= 0 || base.nodes[receipt.CodeID].Content != registeredSortSource+"#" {
		t.Fatalf("the store did not alter the write: %+v", receipt)
	}
	if asError(err, "").Code != "registry_unavailable" || receipt.RegistrationID != 0 || nodesOfType(base, registrationType) != 0 {
		t.Fatalf("a record was written over code that differs from the submission: %+v %v", receipt, err)
	}
}
