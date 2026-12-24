//go:build integration

package process

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

type lifecycleFaultStore struct {
	*operatorFixtureStore
	mode              string
	statusCommitted   bool
	activeObserved    bool
	failMetaID        int64
	knownID           int64
	markerID          int64
	markerWrites      int
	markerReadsFailed int
	events            []string
}

func (s *lifecycleFaultStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	id, err := s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
	s.knownID = id
	if kind == "process-publication" {
		s.markerID = id
		s.events = append(s.events, "marker_allocate")
		if s.mode == "marker_allocation" {
			return id, fmt.Errorf("allocation acknowledgment lost")
		}
	}
	if s.mode == "allocation_readback" {
		s.failMetaID = id
	}
	return id, err
}
func (s *lifecycleFaultStore) SetTaskStatus(ctx context.Context, id int64, status string) error {
	err := s.operatorFixtureStore.SetTaskStatus(ctx, id, status)
	if err == nil && status == "active" {
		s.statusCommitted = true
		s.events = append(s.events, "active_write")
		if s.mode == "active_readback" {
			s.failMetaID = id
		}
	}
	return err
}
func (s *lifecycleFaultStore) OperatorNode(ctx context.Context, id int64) (RegistryNode, bool, error) {
	if s.failMetaID == id {
		s.failMetaID = 0
		return RegistryNode{}, false, fmt.Errorf("metadata readback unavailable")
	}
	node, ok, err := s.operatorFixtureStore.OperatorNode(ctx, id)
	if ok && node.Type == "process-capability" && node.Status == "active" {
		s.activeObserved = true
		s.events = append(s.events, "active_read")
	}
	if ok && node.Type == "process-publication" && node.Content != "" && (s.mode == "marker_unknown" || s.mode == "marker_reads_unavailable") {
		if s.mode == "marker_reads_unavailable" || s.markerReadsFailed == 0 {
			s.markerReadsFailed++
			return RegistryNode{}, false, fmt.Errorf("marker read unavailable")
		}
	}
	return node, ok, err
}
func (s *lifecycleFaultStore) SetProcessContent(ctx context.Context, id int64, body string) error {
	kind := s.nodes[id].Type
	if kind == "process" && s.mode == "root_write" {
		return fmt.Errorf("root write stopped")
	}
	if kind == "process-capability" && s.mode == "descriptor_write" {
		return fmt.Errorf("descriptor write stopped")
	}
	if kind == "process-publication" {
		s.markerWrites++
		s.events = append(s.events, "marker_body")
		if !s.activeObserved || !hasRecordLink(s.edges, id, publicationDescriptor(body)) {
			return fmt.Errorf("marker body was written before prerequisites")
		}
		if s.mode == "marker_body_reject" {
			return fmt.Errorf("marker body rejected before persistence")
		}
		err := s.operatorFixtureStore.SetProcessContent(ctx, id, body)
		if s.mode == "marker_unknown" {
			return fmt.Errorf("marker committed but acknowledgment lost")
		}
		return err
	}
	return s.operatorFixtureStore.SetProcessContent(ctx, id, body)
}
func (s *lifecycleFaultStore) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	return s.SetProcessContent(ctx, id, body)
}
func (s *lifecycleFaultStore) LinkProcessNodes(ctx context.Context, e Edge) error {
	if s.nodes[e.Source].Type == "process-publication" {
		s.events = append(s.events, "marker_link")
		if s.mode == "marker_link" {
			return fmt.Errorf("marker link stopped")
		}
	}
	return s.operatorFixtureStore.LinkProcessNodes(ctx, e)
}
func publicationDescriptor(body string) int64 {
	var marker publicationMarker
	_ = json.Unmarshal([]byte(body), &marker)
	return marker.Descriptor.ID
}
func newTaskScope(o *Operator) *taskScope {
	return &taskScope{pin: o.Profile.Operator, operator: o, budget: &TaskUsage{}, request: TaskRequest{Task: "Summarize", Parameters: map[string]any{}}, lastFailure: map[string]any{}, drafts: map[string]bool{}, offered: map[int64]Capability{}, published: map[int64]Capability{}}
}
func publishLifecycle(t *testing.T, o *Operator) (Capability, map[string]any, error) {
	t.Helper()
	scope := newTaskScope(o)
	proposal := Proposal{Outcome: "propose", TaskClass: "A bounded summary", Examples: []string{}, Parameters: map[string]string{}, Blueprint: ptrBlueprint(generatedFixtureBlueprint())}
	value, err := scope.publish(context.Background(), map[string]any{"action": "publish", "proposal": jsonValue(proposal)})
	receipt, _ := value.(map[string]any)
	if err != nil {
		return Capability{}, receipt, err
	}
	return receipt["capability"].(Capability), receipt, nil
}
func restartOperator(t *testing.T, o *Operator) *Operator {
	t.Helper()
	fresh, err := NewOperator(context.Background(), o.Engine, o.Store, o.Profile, "fixture-credential", OutboundCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	return fresh
}
func activeCapabilities(t *testing.T, o *Operator) ([]Capability, error) {
	t.Helper()
	rows, err := newTaskScope(o).find(context.Background(), map[string]any{"query": "summarize"})
	if err != nil {
		return nil, err
	}
	return rows.(map[string]any)["active"].([]Capability), nil
}

func TestActivationStatusCommittedReadbackFailureStaysIneligible(t *testing.T) {
	o, base, calls := operatorFixture(t, nil)
	store := &lifecycleFaultStore{operatorFixtureStore: base, mode: "active_readback"}
	o.Store = store
	_, repair, err := publishLifecycle(t, o)
	if err == nil || !store.statusCommitted || store.markerID != 0 || repair["phase"] != "active_status" {
		t.Fatalf("status fault not reached: %v %+v", err, repair)
	}
	fresh := restartOperator(t, o)
	for _, instance := range []*Operator{o, fresh} {
		rows, err := activeCapabilities(t, instance)
		if err != nil || len(rows) != 0 {
			t.Fatalf("unconfirmed revision eligible after restart: %+v %v", rows, err)
		}
	}
	if *calls != 0 {
		t.Fatal("publication/restart performed inference")
	}
}

func TestPublicationCrashBoundaries(t *testing.T) {
	for _, mode := range []string{"root_write", "descriptor_write", "active_readback", "marker_allocation", "marker_link", "marker_body_reject"} {
		t.Run(mode, func(t *testing.T) {
			o, base, calls := operatorFixture(t, nil)
			store := &lifecycleFaultStore{operatorFixtureStore: base, mode: mode}
			o.Store = store
			_, repair, err := publishLifecycle(t, o)
			if err == nil || len(repair["repairIds"].([]int64)) == 0 {
				t.Fatalf("crash boundary not observed: %v %+v", err, repair)
			}
			store.mode = ""
			rows, readErr := activeCapabilities(t, restartOperator(t, o))
			if readErr == nil && len(rows) != 0 {
				t.Fatalf("partial marker became eligible: %+v", rows)
			}
			if *calls != 0 {
				t.Fatal("partial publication performed inference")
			}
		})
	}
}

func TestPublicationMarkerUnknownCommit(t *testing.T) {
	o, base, calls := operatorFixture(t, nil)
	store := &lifecycleFaultStore{operatorFixtureStore: base, mode: "marker_unknown"}
	o.Store = store
	_, repair, err := publishLifecycle(t, o)
	if err == nil || asError(err, "").Code != "publication_unknown" || store.markerWrites != 1 || store.markerReadsFailed != 1 {
		t.Fatalf("unknown commit was not retained: %v %+v", err, repair)
	}
	if repair["marker"].(Member).ID != store.markerID {
		t.Fatal("known marker ID lost")
	}
	store.mode = ""
	active, err := activeCapabilities(t, restartOperator(t, o))
	if err != nil || len(active) != 1 {
		t.Fatalf("persisted complete marker did not reconcile: %+v %v", active, err)
	}
	if store.markerWrites != 1 || *calls != 0 {
		t.Fatal("reconciliation rewrote publication or claimed task execution")
	}
}

func TestPublicationConfirmedMarkerNormalAndRestartReuse(t *testing.T) {
	o, base, _ := operatorFixture(t, nil)
	store := &lifecycleFaultStore{operatorFixtureStore: base}
	o.Store = store
	cap, receipt, err := publishLifecycle(t, o)
	if err != nil {
		t.Fatal(err)
	}
	if receipt["publication"].(Member).ID != store.markerID || store.markerWrites != 1 || slices.Index(store.events, "marker_link") >= slices.Index(store.events, "marker_body") || slices.Index(store.events, "active_read") >= slices.Index(store.events, "marker_body") {
		t.Fatal("body-last order not observed", store.events)
	}
	fresh := restartOperator(t, o)
	scope := newTaskScope(fresh)
	if _, err = scope.find(context.Background(), map[string]any{"query": "summarize"}); err != nil {
		t.Fatal(err)
	}
	before := base.creates
	value, err := scope.call(context.Background(), map[string]any{"descriptorId": cap.DescriptorID})
	if err != nil || value.(map[string]any)["status"] != "completed" || base.creates != before {
		t.Fatalf("confirmed restart reuse failed: %+v %v", value, err)
	}
}

func TestUnconfirmedAllocationRetainsKnownButUnauthorizedRepairID(t *testing.T) {
	o, base, _ := operatorFixture(t, nil)
	store := &lifecycleFaultStore{operatorFixtureStore: base, mode: "allocation_readback"}
	o.Store = store
	_, repair, err := publishLifecycle(t, o)
	if err == nil || store.knownID <= 0 || !slices.Contains(repair["repairIds"].([]int64), store.knownID) || !slices.Contains(repair["unverifiedIds"].([]int64), store.knownID) {
		t.Fatalf("known unverified allocation lost: %+v %v", repair, err)
	}
	if base.nodes[store.knownID].Content != "" {
		t.Fatal("unconfirmed allocation was written")
	}
}

func TestPublicationMarkerPartialReadFailsClosed(t *testing.T) {
	o, store, calls := operatorFixture(t, nil)
	cap, _, err := publishLifecycle(t, o)
	if err != nil {
		t.Fatal(err)
	}
	records, err := store.TaskRecords(context.Background(), "process-publication", o.Profile.ControlRoot, cap.DescriptorID, 2)
	if err != nil || len(records) != 1 {
		t.Fatal("positive publication control missing", err)
	}
	id := records[0].ID
	original := store.nodes[id]
	metadata := store.owners[id]
	edges := append([]Edge{}, store.edges...)
	cases := []struct {
		name   string
		change func()
	}{
		{"empty", func() { n := store.nodes[id]; n.Content = ""; store.nodes[id] = n }},
		{"torn", func() { n := store.nodes[id]; n.Content = "{"; store.nodes[id] = n }},
		{"realm", func() {
			var m publicationMarker
			_ = json.Unmarshal([]byte(original.Content), &m)
			m.Realm = "foreign"
			raw, _ := json.Marshal(m)
			n := original
			n.Content = string(raw)
			store.nodes[id] = n
		}},
		{"principal", func() {
			var m publicationMarker
			_ = json.Unmarshal([]byte(original.Content), &m)
			m.Principal++
			raw, _ := json.Marshal(m)
			n := original
			n.Content = string(raw)
			store.nodes[id] = n
		}},
		{"descriptor", func() {
			var m publicationMarker
			_ = json.Unmarshal([]byte(original.Content), &m)
			m.Descriptor.ID++
			raw, _ := json.Marshal(m)
			n := original
			n.Content = string(raw)
			store.nodes[id] = n
		}},
		{"process", func() {
			var m publicationMarker
			_ = json.Unmarshal([]byte(original.Content), &m)
			m.Process.SHA256 = Hash("changed")
			raw, _ := json.Marshal(m)
			n := original
			n.Content = string(raw)
			store.nodes[id] = n
		}},
		{"catalogue", func() {
			var m publicationMarker
			_ = json.Unmarshal([]byte(original.Content), &m)
			m.CatalogueHash = Hash("changed")
			raw, _ := json.Marshal(m)
			n := original
			n.Content = string(raw)
			store.nodes[id] = n
		}},
		{"generator", func() {
			var m publicationMarker
			_ = json.Unmarshal([]byte(original.Content), &m)
			m.Generator.ID++
			raw, _ := json.Marshal(m)
			n := original
			n.Content = string(raw)
			store.nodes[id] = n
		}},
		{"owner", func() { n := store.owners[id]; n.OwnerID++; store.owners[id] = n }},
		{"public", func() { n := store.owners[id]; n.Access = 3; store.owners[id] = n }},
		{"foreign root", func() { n := store.nodes[id]; n.RootNodeID = 999; store.nodes[id] = n }},
		{"link", func() { store.edges = nil }},
		{"duplicate", func() {
			other, _ := store.CreateTaskNode(context.Background(), "process-publication", "Process publication", o.Profile.ControlRoot, 0)
			_ = store.SetProcessContent(context.Background(), other, original.Content)
			_ = store.LinkProcessNodes(context.Background(), Edge{Source: other, Target: cap.DescriptorID, LinkType: "None"})
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if _, ok, err := o.publicationProof(context.Background(), cap); err != nil || !ok {
				t.Fatal("valid marker control missing", err)
			}
			before := *calls
			count := len(store.nodes)
			test.change()
			_, ok, err := o.publicationProof(context.Background(), cap)
			if err == nil && ok {
				t.Fatal("invalid marker granted eligibility")
			}
			scope := newTaskScope(o)
			scope.published[cap.DescriptorID] = cap
			if _, err = scope.call(context.Background(), map[string]any{"descriptorId": cap.DescriptorID}); err == nil || *calls != before {
				t.Fatal("same-task path bypassed fresh proof", err)
			}
			store.nodes[id] = original
			store.owners[id] = metadata
			store.edges = append([]Edge{}, edges...)
			for extra := range store.nodes {
				if extra > int64(count) {
					delete(store.nodes, extra)
					delete(store.owners, extra)
				}
			}
		})
	}
}

func TestStickyNegativeFeedbackBlocksDiscoveryAndImmediateCallAfterRestart(t *testing.T) {
	o, store, calls := operatorFixture(t, nil)
	first := o.Run(context.Background(), TaskRequest{Task: "Summarize", Parameters: map[string]any{}})
	if first.Outcome != "answered" {
		t.Fatal(first)
	}
	scope := newTaskScope(o)
	rows, err := scope.find(context.Background(), map[string]any{"query": "summarize"})
	if err != nil {
		t.Fatal(err)
	}
	active := rows.(map[string]any)["active"].([]Capability)
	if len(active) != 1 {
		t.Fatal("positive control missing")
	}
	marker, ok, err := o.publicationProof(context.Background(), active[0])
	if err != nil || !ok {
		t.Fatal(err)
	}
	positive := true
	if err = o.Feedback(context.Background(), FeedbackRequest{RunID: first.RunID, Accepted: &positive, Comment: "Useful"}); err != nil {
		t.Fatal(err)
	}
	if _, err = scope.call(context.Background(), map[string]any{"descriptorId": active[0].DescriptorID}); err != nil {
		t.Fatal("positive feedback invalidated offered immutable revision", err)
	}
	unchanged, ok, err := o.publicationProof(context.Background(), active[0])
	if err != nil || !ok || unchanged != marker {
		t.Fatal("positive feedback mutated publication proof", err)
	}
	store.fail = "status"
	negative := false
	if err = o.Feedback(context.Background(), FeedbackRequest{RunID: first.RunID, Accepted: &negative, Comment: "Wrong answer"}); err == nil {
		t.Fatal("status failure not reached")
	}
	store.fail = ""
	for i := 0; i < 5; i++ {
		if err = o.Feedback(context.Background(), FeedbackRequest{RunID: first.RunID, Accepted: &positive, Comment: "Later positive"}); err != nil {
			t.Fatal(err)
		}
	}
	before := *calls
	if _, err = scope.call(context.Background(), map[string]any{"descriptorId": active[0].DescriptorID}); err == nil || *calls != before {
		t.Fatal("offered child ran after negative feedback")
	}
	for _, instance := range []*Operator{o, restartOperator(t, o)} {
		eligible, err := activeCapabilities(t, instance)
		if err != nil || len(eligible) != 0 {
			t.Fatalf("sticky rejection lost behind positives/restart: %+v %v", eligible, err)
		}
	}
}

func TestUncertainPublicationStopsGenerationAndPreservesRepairReceipt(t *testing.T) {
	o, base, calls := operatorFixture(t, nil)
	store := &lifecycleFaultStore{operatorFixtureStore: base, mode: "active_readback"}
	o.Store = store
	response := o.Run(context.Background(), TaskRequest{Task: "Summarize", Parameters: map[string]any{}})
	if response.Outcome != "failed" || response.Error == nil || response.Repair == nil || response.Repair["phase"] != "active_status" || response.Usage.Generations != 1 || response.Usage.Executions != 0 || *calls != 3 {
		t.Fatalf("uncertainty was retried or repair IDs lost: %+v calls%d", response, *calls)
	}
	ids, ok := response.Repair["repairIds"].([]int64)
	if !ok || len(ids) == 0 {
		t.Fatal("known IDs not surfaced")
	}
	node := base.nodes[response.RunID]
	var receipt taskReceipt
	if decode(node.Content, &receipt) != nil || receipt.Repair == nil {
		t.Fatal("repair receipt not persisted for owner")
	}
}

func TestUnverifiedAllocationNeverGrantsWriteAuthority(t *testing.T) {
	o, base, _ := operatorFixture(t, nil)
	store := &lifecycleFaultStore{operatorFixtureStore: base, mode: "allocation_readback"}
	o.Store = store
	publisher := &taskPublisher{operator: o, allocated: map[int64]bool{}}
	id, err := publisher.CreateProcessNode(context.Background(), "process", "unconfirmed")
	if err == nil || id <= 0 || publisher.allocated[id] {
		t.Fatal("unconfirmed allocation was trusted")
	}
	if _, known := publisher.allocated[id]; !known {
		t.Fatal("unconfirmed allocation ID was lost")
	}
	before := base.writes
	if err = publisher.SetProcessContent(context.Background(), id, "overwrite"); err == nil || base.writes != before {
		t.Fatal("unverified repair ID authorized a write")
	}
}

type rejectionLookupErrorStore struct{ *operatorFixtureStore }

func (s *rejectionLookupErrorStore) TaskRecords(ctx context.Context, kind string, root, target int64, count int, names ...string) ([]RegistryNode, error) {
	if kind == "process-feedback" && len(names) == 1 && names[0] == rejectionName {
		return nil, fmt.Errorf("control evidence envelope is malformed")
	}
	return s.operatorFixtureStore.TaskRecords(ctx, kind, root, target, count, names...)
}
func TestMalformedEvidenceAdapterErrorCannotHideStickyNegative(t *testing.T) {
	o, store, calls := operatorFixture(t, nil)
	result := o.Run(context.Background(), TaskRequest{Task: "Summarize", Parameters: map[string]any{}})
	if result.Outcome != "answered" {
		t.Fatal(result)
	}
	scope := newTaskScope(o)
	if _, err := scope.find(context.Background(), map[string]any{"query": "summarize"}); err != nil {
		t.Fatal("positive offered control missing", err)
	}
	var descriptor int64
	for id := range scope.offered {
		descriptor = id
	}
	store.fail = "status"
	accepted := false
	if err := o.Feedback(context.Background(), FeedbackRequest{RunID: result.RunID, Accepted: &accepted, Comment: "Rejected"}); err == nil {
		t.Fatal("durable rejection/status fault not reached")
	}
	store.fail = ""
	o.Store = &rejectionLookupErrorStore{operatorFixtureStore: store}
	before := *calls
	if _, err := newTaskScope(o).find(context.Background(), map[string]any{"query": "summarize"}); err == nil {
		t.Fatal("malformed adapter evidence became absence")
	}
	if _, err := scope.call(context.Background(), map[string]any{"descriptorId": descriptor}); err == nil || *calls != before {
		t.Fatal("malformed evidence enabled child execution")
	}
}
