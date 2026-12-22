//go:build integration

package process

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

type feedbackDisplayStore struct {
	*operatorFixtureStore
	positiveLookups int
}

type positiveFaultStore struct {
	*operatorFixtureStore
	positiveID                            int64
	lookupError, metadataError, linkError bool
	forceEmpty                            bool
	duplicates                            bool
}

func (s *positiveFaultStore) TaskRecords(ctx context.Context, kind string, root, target int64, count int, names ...string) ([]RegistryNode, error) {
	if kind == "process-feedback" && len(names) == 1 && names[0] == positiveName {
		if s.lookupError {
			return nil, fmt.Errorf("positive lookup failed")
		}
		if s.forceEmpty {
			return []RegistryNode{}, nil
		}
		n := s.owners[s.positiveID]
		n.Anchor = s.nodes[s.positiveID]
		return []RegistryNode{n}, nil
	}
	rows, err := s.operatorFixtureStore.TaskRecords(ctx, kind, root, target, count, names...)
	if s.duplicates && kind == "process-feedback" && len(names) == 0 && len(rows) > 0 {
		return []RegistryNode{rows[0], rows[0], rows[0]}, nil
	}
	return rows, err
}

func (s *positiveFaultStore) OperatorNode(ctx context.Context, id int64) (RegistryNode, bool, error) {
	if s.metadataError && id == s.positiveID {
		return RegistryNode{}, false, fmt.Errorf("positive metadata unavailable")
	}
	return s.operatorFixtureStore.OperatorNode(ctx, id)
}

func (s *positiveFaultStore) Links(ctx context.Context, id int64) ([]Edge, error) {
	if s.linkError && id == s.positiveID {
		return nil, fmt.Errorf("positive links unavailable")
	}
	return s.operatorFixtureStore.Links(ctx, id)
}

func positiveFixture(t *testing.T) (*Operator, *positiveFaultStore, Capability) {
	t.Helper()
	o, base, _ := operatorFixture(t, nil)
	first := o.Run(context.Background(), TaskRequest{Task: "Summarize", Parameters: map[string]any{}})
	if first.Outcome != "answered" {
		t.Fatal(first)
	}
	caps, err := activeCapabilities(t, o)
	if err != nil || len(caps) != 1 {
		t.Fatal(caps, err)
	}
	accepted := true
	if err = o.Feedback(context.Background(), FeedbackRequest{RunID: first.RunID, Accepted: &accepted, Comment: "Useful summary"}); err != nil {
		t.Fatal(err)
	}
	store := &positiveFaultStore{operatorFixtureStore: base}
	for id, n := range base.owners {
		if n.Type == "process-feedback" && n.Name == positiveName {
			store.positiveID = id
		}
	}
	if store.positiveID == 0 {
		t.Fatal("positive fixture absent")
	}
	o.Store = store
	return o, store, caps[0]
}

func TestPositiveExperienceRejectsUncertainOrForeignEvidence(t *testing.T) {
	for _, mode := range []string{"lookup", "metadata", "links", "owner", "public", "root", "name", "empty", "malformed", "realm", "principal", "descriptor", "hash", "process", "process_hash", "rejected", "record_version", "unlinked", "long_comment"} {
		t.Run(mode, func(t *testing.T) {
			o, store, _ := positiveFixture(t)
			id := store.positiveID
			n := store.nodes[id]
			owner := store.owners[id]
			var evidence processFeedback
			if decode(n.Content, &evidence) != nil {
				t.Fatal("feedback fixture")
			}
			switch mode {
			case "lookup":
				store.lookupError = true
			case "metadata":
				store.metadataError = true
			case "links":
				store.linkError = true
			case "owner":
				owner.OwnerID++
			case "public":
				owner.Access = 1
			case "root":
				n.RootNodeID++
			case "name":
				n.Name = "Untrusted feedback"
			case "empty":
				n.Content = ""
			case "malformed":
				n.Content = "{}"
			case "realm":
				evidence.Realm = "foreign"
			case "principal":
				evidence.Principal++
			case "descriptor":
				evidence.Descriptor.ID++
			case "hash":
				evidence.Descriptor.SHA256 = Hash("different descriptor")
			case "process":
				evidence.Process.ID++
			case "process_hash":
				evidence.Process.Hash = Hash("different process")
			case "rejected":
				evidence.Accepted = false
			case "record_version":
				evidence.Version++
			case "unlinked":
				edges := []Edge{}
				for _, e := range store.edges {
					if e.Source != id && e.Target != id {
						edges = append(edges, e)
					}
				}
				store.edges = edges
			case "long_comment":
				for i := 0; i < 1025; i++ {
					evidence.Comment += "x"
				}
			}
			if mode == "realm" || mode == "principal" || mode == "descriptor" || mode == "hash" || mode == "process" || mode == "process_hash" || mode == "rejected" || mode == "record_version" || mode == "long_comment" {
				raw, _ := json.Marshal(evidence)
				n.Content = string(raw)
			}
			store.nodes[id] = n
			store.owners[id] = owner
			before := store.creates
			if active, err := activeCapabilities(t, o); err == nil || len(active) != 0 || store.creates != before {
				t.Fatalf("invalid positive evidence became trusted: %s active=%+v error=%v", mode, active, err)
			}
		})
	}
}

func TestPositiveEvidenceIsDeduplicatedAndSampleFlagsCannotConfirm(t *testing.T) {
	o, store, _ := positiveFixture(t)
	store.duplicates = true
	active, err := activeCapabilities(t, o)
	if err != nil || len(active) != 1 || len(active[0].Feedback) != 1 || !active[0].Feedback[0].Accepted {
		t.Fatal("same record was displayed repeatedly", active, err)
	}
	store.forceEmpty = true
	active, err = activeCapabilities(t, o)
	if err != nil || len(active) != 1 {
		t.Fatal(active, err)
	}
	for _, f := range active[0].Feedback {
		if f.Accepted {
			t.Fatal("ordinary sample fabricated confirmed experience")
		}
	}
}

func TestPositiveExperienceRequiresOriginatingRunIdentity(t *testing.T) {
	for _, mode := range []string{"omitted", "zero", "null", "negative"} {
		t.Run(mode, func(t *testing.T) {
			o, store, _ := positiveFixture(t)
			node := store.nodes[store.positiveID]
			var body map[string]any
			if json.Unmarshal([]byte(node.Content), &body) != nil {
				t.Fatal("positive fixture")
			}
			switch mode {
			case "omitted":
				delete(body, "runId")
			case "zero":
				body["runId"] = 0
			case "null":
				body["runId"] = nil
			case "negative":
				body["runId"] = -1
			}
			raw, _ := json.Marshal(body)
			node.Content = string(raw)
			store.nodes[node.ID] = node
			before := store.creates
			active, err := activeCapabilities(t, o)
			if err == nil || asError(err, "").Code != "registry_unavailable" || len(active) != 0 || store.creates != before {
				t.Fatalf("positive experience lacks originating run identity: %s active=%+v error=%v", mode, active, err)
			}
		})
	}
}

func TestNegativeStillWinsAfterPositive(t *testing.T) {
	o, store, cap := positiveFixture(t)
	scope := newTaskScope(o)
	if _, err := scope.find(context.Background(), map[string]any{"query": "summarize"}); err != nil {
		t.Fatal(err)
	}
	store.fail = "status"
	if _, err := o.recordRejection(context.Background(), cap, "Controlled exact-revision rejection", 0); err != nil {
		t.Fatal(err)
	}
	if err := o.changeStatus(context.Background(), cap.DescriptorID, "failed"); err == nil {
		t.Fatal("status failure fixture was not reached")
	}
	store.fail = ""
	if _, err := scope.call(context.Background(), map[string]any{"descriptorId": cap.DescriptorID}); err == nil {
		t.Fatal("positive experience bypassed immediate rejection")
	}
	rows, err := newTaskScope(o).find(context.Background(), map[string]any{"query": "summarize"})
	if err != nil {
		t.Fatal(err)
	}
	result := rows.(map[string]any)
	if len(result["active"].([]Capability)) != 0 || len(result["negative"].([]Capability)) != 1 {
		t.Fatal("positive experience restored eligibility", result)
	}
	negative := result["negative"].([]Capability)[0]
	if len(negative.Feedback) == 0 || !negative.Feedback[0].Accepted {
		t.Fatal("positive control missing from rejected revision display")
	}
}

func (s *feedbackDisplayStore) TaskRecords(ctx context.Context, kind string, root, target int64, count int, names ...string) ([]RegistryNode, error) {
	if kind == "process-feedback" && len(names) == 1 && names[0] == "Task feedback" {
		s.positiveLookups++
	}
	rows, err := s.operatorFixtureStore.TaskRecords(ctx, kind, root, target, 1000, names...)
	slices.SortFunc(rows, func(a, b RegistryNode) int {
		if a.ID > b.ID {
			return -1
		}
		if a.ID < b.ID {
			return 1
		}
		return 0
	})
	if len(rows) > count {
		rows = rows[:count]
	}
	return rows, err
}

func TestPositiveExperienceHasStableBoundedVisibility(t *testing.T) {
	o, base, _ := operatorFixture(t, nil)
	first := o.Run(context.Background(), TaskRequest{Task: "Summarize", Parameters: map[string]any{}})
	if first.Outcome != "answered" {
		t.Fatal(first)
	}
	caps, err := activeCapabilities(t, o)
	if err != nil || len(caps) != 1 {
		t.Fatal(caps, err)
	}
	cap := caps[0]
	accepted := true
	if err := o.Feedback(context.Background(), FeedbackRequest{RunID: first.RunID, Accepted: &accepted, Comment: "An older accepted experience"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := o.writeRecord(context.Background(), "process-feedback", "Display-only observation", o.Profile.ControlRoot, o.feedbackBinding(cap, false, fmt.Sprintf("Observation %d", i), first.RunID), []int64{cap.DescriptorID}); err != nil {
			t.Fatal(err)
		}
	}
	store := &feedbackDisplayStore{operatorFixtureStore: base}
	o.Store = store
	before := base.nodes[cap.DescriptorID].Content
	marker, confirmed, err := o.publicationProof(context.Background(), cap)
	if err != nil || !confirmed {
		t.Fatal(err)
	}
	active, err := activeCapabilities(t, o)
	if err != nil || len(active) != 1 {
		t.Fatal(active, err)
	}
	if store.positiveLookups != 1 || len(active[0].Feedback) != 3 || !active[0].Feedback[0].Accepted || active[0].Feedback[0].Comment != "An older accepted experience" {
		t.Fatalf("valid older acceptance was omitted: lookups=%d feedback=%+v", store.positiveLookups, active[0].Feedback)
	}
	after, confirmed, err := o.publicationProof(context.Background(), cap)
	if err != nil || !confirmed || marker != after || base.nodes[cap.DescriptorID].Content != before {
		t.Fatal("display evidence changed immutable revision", err)
	}
}
