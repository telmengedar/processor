//go:build integration

package process

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
)

func TestOutboundRecordStopsTheAuthoredOperator(t *testing.T) {
	for _, mode := range []struct {
		name, assessment string
		fixture          func(*testing.T, func(completion.Request) (completion.Result, bool)) (*Operator, *operatorFixtureStore, *int)
	}{{"ungrounded", "", callerFixture}, {"grounded", "grounding-v1", groundingFixture}} {
		for _, test := range []struct {
			name, outcome, state string
			status               int
		}{{"acknowledged", "needs_authority", "test_passed", http.StatusCreated}, {"refused", "failed", "test_failed", http.StatusForbidden}} {
			t.Run(mode.name+" "+test.name, func(t *testing.T) {
				receiver := newTestReceiver(t, func(w http.ResponseWriter, r *http.Request, _ string) {
					if test.status != http.StatusCreated {
						w.WriteHeader(test.status)
						return
					}
					acknowledge(w, r, nil)
				})
				generations := 0
				base, store, _ := mode.fixture(t, func(r completion.Request) (completion.Result, bool) {
					if len(r.Tools) == 0 || r.Tools[0].Name != "workflow_submission" {
						return completion.Result{}, false
					}
					generations++
					leaf := outboundLeaf(1)
					return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Append a note", Examples: []string{}, Parameters: map[string]string{}, Blueprint: &leaf}), true
				})
				profile := base.Profile
				profile.Catalogue = []Tool{outboundTestTool()}
				profile.Outbound = &OutboundProfile{Test: OutboundTarget{URL: receiver.URL, Isolation: "throwaway fixture sink"}}
				releaseHandbook(t, store, &profile, 3, mode.assessment)
				operator, err := NewOperator(context.Background(), base.Engine, store, profile, "fixture-credential", OutboundCredentials{Test: "receiver-credential"})
				if err != nil {
					t.Fatal(err)
				}
				receiver.trustedBy(operator.sender)
				event, err := NewTaskController(context.Background(), operator).Start(context.Background(), TaskRequest{Task: "Append my note", Parameters: map[string]any{"name": "Ada"}})
				if err != nil {
					t.Fatal(err)
				}
				if event.Outcome != test.outcome || event.Outbound == nil || event.Outbound.State != test.state || event.Answer != "" || len(receiver.requests()) != 1 || generations != 1 || event.Usage.Executions != 1 {
					t.Fatalf("event=%+v error=%v requests=%d generations=%d", event.TaskResponse, event.Error, len(receiver.requests()), generations)
				}
				if statuses := capabilityStatuses(store); !slices.Equal(statuses, []string{"active"}) {
					t.Fatalf("statuses=%v", statuses)
				}
			})
		}
	}
}

func TestOutboundDraftWithLostValueSendsNothing(t *testing.T) {
	t.Parallel()
	receiver := newTestReceiver(t, nil)
	drafts := []Blueprint{outboundLosingValue(), outboundLeaf(1)}
	sentBeforeDraft := []int{}
	base, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) == 0 || r.Tools[0].Name != "workflow_submission" {
			return completion.Result{}, false
		}
		leaf := drafts[min(len(sentBeforeDraft), len(drafts)-1)]
		sentBeforeDraft = append(sentBeforeDraft, len(receiver.requests()))
		return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Append a note", Examples: []string{}, Parameters: map[string]string{}, Blueprint: &leaf}), true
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
	event, err := NewTaskController(context.Background(), operator).Start(context.Background(), TaskRequest{Task: "Append my note", Parameters: map[string]any{"name": "Ada"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sentBeforeDraft, []int{0, 0}) || len(receiver.requests()) != 1 || event.Outbound == nil || event.Outbound.State != "test_passed" {
		t.Fatalf("sent before drafts=%v requests=%d event=%+v error=%v", sentBeforeDraft, len(receiver.requests()), event.TaskResponse, event.Error)
	}
}
