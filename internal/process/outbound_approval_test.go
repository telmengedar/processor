package process

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/telmengedar/processor/internal/completion"
)

const adaRecord = `{"name":"Ada"}`

func startTask(t *testing.T, controller *TaskController) TaskEvent {
	t.Helper()
	event, err := controller.Start(context.Background(), TaskRequest{Task: "Append my note", Parameters: map[string]any{"name": "Ada"}})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func bootController(t *testing.T, setup outboundSetup) (*TaskController, *Operator) {
	t.Helper()
	operator, err := setup.boot()
	if err != nil {
		t.Fatal(err)
	}
	return NewTaskController(context.Background(), operator), operator
}

func awaitingTask(t *testing.T, controller *TaskController) TaskEvent {
	t.Helper()
	event := startTask(t, controller)
	if event.Outcome != "awaiting_approval" || event.Approval == nil {
		t.Fatalf("event=%+v error=%v", event.TaskResponse, event.Error)
	}
	return event
}

func finished(t *testing.T, controller *TaskController, id string) TaskEvent {
	t.Helper()
	finishCallerTask(t, controller, id)
	event, err := controller.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func decided(t *testing.T, controller *TaskController, pending TaskEvent, decision string) TaskEvent {
	t.Helper()
	if err := controller.Decide(pending.TaskID, ApprovalDecision{ApprovalID: pending.Approval.ApprovalID, Decision: decision}); err != nil {
		t.Fatal(err)
	}
	return finished(t, controller, pending.TaskID)
}

func noteStatuses(store *operatorFixtureStore) []string {
	statuses := []string{}
	for _, n := range store.owners {
		if n.Type == outboundNoteType {
			statuses = append(statuses, n.Status)
		}
	}
	return statuses
}

func errorCode(event TaskEvent) string {
	if event.Error == nil {
		return ""
	}
	return event.Error.Code
}

func TestOutboundApprovedRecordIsSentOnceIdentically(t *testing.T) {
	test, real := newTestReceiver(t, nil), newTestReceiver(t, nil)
	setup := approvedSetup(t, test, real, answers, 2)
	controller, operator := bootController(t, setup)
	pending := awaitingTask(t, controller)
	request := *pending.Approval
	if real.connected() != 0 || len(test.requests()) != 1 {
		t.Fatalf("before the decision: real=%d test=%d", real.connected(), len(test.requests()))
	}
	unhashed := request
	unhashed.RequestHash = ""
	if request.TaskID != pending.TaskID || request.RequestHash != hashJSON(unhashed) || request.ProfileHash != hashJSON(operator.Profile) || string(request.Record) != adaRecord || request.RecordHash != Hash(adaRecord) {
		t.Fatalf("request=%+v", request)
	}
	if request.Process.ID <= 0 || pending.Process == nil || *pending.Process != request.Process || request.Test.URL != test.URL+"/records" || request.Test.Isolation != "throwaway fixture sink" || request.Real != (OutboundRealTarget{URL: real.URL + "/records", Purpose: "the real notes"}) {
		t.Fatalf("request=%+v", request)
	}
	receipt := request.Test.Receipt
	if receipt.OperationKey != "test-"+request.EffectID || receipt.ReceiptID != "receipt-1" || receipt.RecordHash != Hash(adaRecord) || receipt.Status != "appended" || !request.ExpiresAt.Equal(receipt.CompletedAt.Add(300*time.Second)) {
		t.Fatalf("receipt=%+v expires=%s", receipt, request.ExpiresAt)
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(request.ApprovalID) || pending.Outbound.State != "awaiting_approval" || pending.Outbound.ApprovalID != request.ApprovalID {
		t.Fatalf("outbound=%+v", pending.Outbound)
	}
	event := decided(t, controller, pending, "approve")
	sent, tested := real.requests(), test.requests()
	if len(sent) != 1 || len(tested) != 1 || sent[0].body != adaRecord || tested[0].body != sent[0].body {
		t.Fatalf("test=%+v real=%+v", tested, sent)
	}
	header := sent[0].header
	if header.Get("Authorization") != "Bearer real-credential" || header.Get("Processor-Operation-Key") != "real-"+request.EffectID || header.Get("Processor-Record-Sha256") != Hash(adaRecord) {
		t.Fatalf("header=%v", header)
	}
	outbound := event.Outbound
	if event.Outcome != "answered" || event.Error != nil || event.Answer != "done" || event.Approval != nil || outbound.State != "sent" || outbound.ReceiptID != "receipt-1" || outbound.TestReceiptID != "receipt-1" || outbound.NoteID <= 0 || outbound.OperationKey != "real-"+request.EffectID || !outbound.ExpiresAt.Equal(request.ExpiresAt) {
		t.Fatalf("event=%+v outbound=%+v error=%v", event.TaskResponse, outbound, event.Error)
	}
	var note outboundNote
	stored := setup.store.owners[outbound.NoteID]
	if err := decode(setup.store.nodes[outbound.NoteID].Content, &note); err != nil {
		t.Fatal(err)
	}
	if stored.Status != "sent" || stored.Access != 0 || setup.store.nodes[outbound.NoteID].RootNodeID != operator.Profile.ControlRoot || string(note.Record) != adaRecord || note.OperationKey != outbound.OperationKey || note.ApprovalID != request.ApprovalID || note.Target != request.Real || note.Test.ReceiptID != "receipt-1" || note.Process != request.Process || note.DecidedAt.IsZero() {
		t.Fatalf("status=%q note=%+v", stored.Status, note)
	}
	if kept := storedReceipt(t, setup.store, event.RunID); kept.Outbound == nil || kept.Outbound.State != "sent" || kept.Outbound.ReceiptID != "receipt-1" {
		t.Fatalf("receipt=%+v", kept)
	}
}

func TestOutboundApprovalExpiresBeforeTheTaskDeadline(t *testing.T) {
	setup := approvedSetup(t, newTestReceiver(t, nil), newTestReceiver(t, nil), answers, 1)
	controller, _ := bootController(t, setup)
	controller.duration = 30 * time.Second
	pending := awaitingTask(t, controller)
	if want := controller.task.deadline.Add(-10 * time.Second); !pending.Approval.ExpiresAt.Equal(want) {
		t.Fatalf("expires=%s want=%s", pending.Approval.ExpiresAt, want)
	}
	decided(t, controller, pending, "deny")
}

func TestOutboundWithoutApprovalNeverContactsRealTarget(t *testing.T) {
	for _, mode := range []struct {
		name, outcome, state, code string
		duration                   time.Duration
		act                        func(*testing.T, *TaskController, TaskEvent)
	}{
		{"denied", "needs_authority", "denied", "", time.Minute, func(t *testing.T, c *TaskController, e TaskEvent) {
			decided(t, c, e, "deny")
		}},
		{"expired", "needs_authority", "expired", "", 10*time.Second + 250*time.Millisecond, func(t *testing.T, c *TaskController, e TaskEvent) {
			finishCallerTask(t, c, e.TaskID)
			if _, err := c.Approval(e.TaskID); err == nil || asError(err, "").Code != "approval_expired" {
				t.Fatalf("read after expiry: %v", err)
			}
			if err := c.Decide(e.TaskID, ApprovalDecision{ApprovalID: e.Approval.ApprovalID, Decision: "approve"}); err == nil || asError(err, "").Code != "approval_expired" {
				t.Fatalf("decision after expiry: %v", err)
			}
		}},
		{"cancelled", "failed", "test_passed", "caller_cancelled", time.Minute, func(t *testing.T, c *TaskController, e TaskEvent) {
			if _, err := c.Cancel(e.TaskID); err != nil {
				t.Fatal(err)
			}
			if err := c.Decide(e.TaskID, ApprovalDecision{ApprovalID: e.Approval.ApprovalID, Decision: "approve"}); err == nil || asError(err, "").Code != "approval_unavailable" {
				t.Fatalf("decision after cancel: %v", err)
			}
		}},
		{"answered as a question", "needs_authority", "denied", "", time.Minute, func(t *testing.T, c *TaskController, e TaskEvent) {
			if _, err := c.Input(context.Background(), e.TaskID, CallerAnswer{InputID: e.Approval.ApprovalID, Answer: "approve"}); err == nil || asError(err, "").Code != "input_consumed" {
				t.Fatalf("an input decided: %v", err)
			}
			if err := c.Decide(e.TaskID, ApprovalDecision{ApprovalID: "another", Decision: "approve"}); err == nil || asError(err, "").Code != "approval_unavailable" {
				t.Fatalf("another id decided: %v", err)
			}
			if err := c.Decide(e.TaskID, ApprovalDecision{ApprovalID: e.Approval.ApprovalID, Decision: "yes"}); err == nil || asError(err, "").Code != "invalid_request" {
				t.Fatalf("another word decided: %v", err)
			}
			if still, err := c.Get(e.TaskID); err != nil || still.Outcome != "awaiting_approval" {
				t.Fatalf("event=%+v err=%v", still.TaskResponse, err)
			}
			decided(t, c, e, "deny")
			if err := c.Decide(e.TaskID, ApprovalDecision{ApprovalID: e.Approval.ApprovalID, Decision: "approve"}); err == nil || asError(err, "").Code != "approval_unavailable" {
				t.Fatalf("a second decision: %v", err)
			}
		}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			test, real := newTestReceiver(t, nil), newTestReceiver(t, nil)
			setup := approvedSetup(t, test, real, answers, 1)
			controller, operator := bootController(t, setup)
			controller.duration = mode.duration
			pending := awaitingTask(t, controller)
			if operator.ApproverAuthorized("Bearer fixture-credential") || !operator.ApproverAuthorized("Bearer approver-credential") {
				t.Fatal("the operator credential can approve")
			}
			mode.act(t, controller, pending)
			event := finished(t, controller, pending.TaskID)
			if real.connected() != 0 || len(test.requests()) != 1 {
				t.Fatalf("real=%d test=%d", real.connected(), len(test.requests()))
			}
			if event.Outcome != mode.outcome || errorCode(event) != mode.code || event.Outbound.State != mode.state || event.Approval != nil || event.Usage.Generations != 1 || event.Usage.Executions != 1 {
				t.Fatalf("event=%+v outbound=%+v error=%v", event.TaskResponse, event.Outbound, event.Error)
			}
			if statuses := capabilityStatuses(setup.store); !slices.Equal(statuses, []string{"active"}) || len(noteStatuses(setup.store)) != 0 {
				t.Fatalf("capabilities=%v notes=%v", statuses, noteStatuses(setup.store))
			}
		})
	}
}

func TestApproverCredentialIsSeparate(t *testing.T) {
	test, real := newTestReceiver(t, nil), newTestReceiver(t, nil)
	if _, err := approvedSetup(t, test, real, answers, 1).boot(); err != nil {
		t.Fatal("control profile refused", err)
	}
	target := func(change func(*OutboundRealTarget)) func(*outboundSetup) {
		return func(s *outboundSetup) { change(s.profile.Outbound.Real) }
	}
	for _, row := range []struct {
		name   string
		change func(*outboundSetup)
	}{
		{"approver is operator", func(s *outboundSetup) { s.approver = "fixture-credential" }},
		{"approver is test", func(s *outboundSetup) { s.approver = s.token }},
		{"approver is real", func(s *outboundSetup) { s.approver = s.realToken }},
		{"real is operator", func(s *outboundSetup) { s.realToken = "fixture-credential" }},
		{"real is test", func(s *outboundSetup) { s.realToken = s.token }},
		{"no approver", func(s *outboundSetup) { s.approver = "" }},
		{"no real credential", func(s *outboundSetup) { s.realToken = "" }},
		{"padded approver", func(s *outboundSetup) { s.approver = "approver-credential " }},
		{"control character in real credential", func(s *outboundSetup) { s.realToken = "real\ncredential" }},
		{"approver without real target", func(s *outboundSetup) { s.profile.Outbound.Real, s.realToken = nil, "" }},
		{"real credential without real target", func(s *outboundSetup) { s.profile.Outbound.Real, s.approver = nil, "" }},
		{"same address", func(s *outboundSetup) { s.profile.Outbound.Real.URL = s.profile.Outbound.Test.URL }},
		{"plain http", target(func(o *OutboundRealTarget) { o.URL = "http://127.0.0.1/records" })},
		{"query", target(func(o *OutboundRealTarget) { o.URL = "https://real.invalid/records?key=1" })},
		{"blank purpose", target(func(o *OutboundRealTarget) { o.Purpose = " " })},
		{"long purpose", target(func(o *OutboundRealTarget) { o.Purpose = strings.Repeat("x", 257) })},
	} {
		t.Run(row.name, func(t *testing.T) {
			setup := approvedSetup(t, test, real, answers, 1)
			row.change(&setup)
			if _, err := setup.boot(); err == nil || asError(err, "").Code != "invalid_operator_config" {
				t.Fatalf("admitted: %v", err)
			}
		})
	}
}

func TestOutboundDecisionRaceHasOneWinner(t *testing.T) {
	for round := range 12 {
		synctest.Test(t, func(t *testing.T) {
			test, real := newMemoryReceiver(t, "https://test.invalid"), newMemoryReceiver(t, "https://real.invalid")
			setup := approvedSetup(t, test, real, answers, 1)
			controller, _ := bootController(t, setup)
			controller.duration = 10*time.Second + 100*time.Millisecond
			pending := awaitingTask(t, controller)
			if round%3 == 0 {
				time.Sleep(time.Until(pending.Approval.ExpiresAt))
			}
			var approved, denied error
			var race sync.WaitGroup
			race.Go(func() {
				approved = controller.Decide(pending.TaskID, ApprovalDecision{ApprovalID: pending.Approval.ApprovalID, Decision: "approve"})
			})
			race.Go(func() {
				denied = controller.Decide(pending.TaskID, ApprovalDecision{ApprovalID: pending.Approval.ApprovalID, Decision: "deny"})
			})
			if round%3 == 1 {
				race.Go(func() { _, _ = controller.Cancel(pending.TaskID) })
			}
			race.Wait()
			event := finished(t, controller, pending.TaskID)
			state := event.Outbound.State
			if approved == nil && denied == nil {
				t.Fatalf("round %d: two decisions", round)
			}
			if (state == "sent") != (len(real.requests()) == 1) || len(real.requests()) > 1 {
				t.Fatalf("round %d: state=%s sends=%d", round, state, len(real.requests()))
			}
			if state == "sent" && approved != nil || state == "denied" && denied != nil || state == "expired" && (approved == nil || denied == nil) {
				t.Fatalf("round %d: state=%s approve=%v deny=%v", round, state, approved, denied)
			}
		})
	}
}

type noteFaultStore struct {
	*operatorFixtureStore
	mode    string
	lookups *int
	noted   *bool
	cancel  func()
}

func (s noteFaultStore) NamedRecords(ctx context.Context, kind, name string, root int64, status string) ([]RegistryNode, error) {
	*s.lookups++
	if s.mode == "earlier lookup" || s.mode == "confirming lookup" && *s.lookups == 2 {
		return nil, errors.New("lookup down")
	}
	rows, err := s.operatorFixtureStore.NamedRecords(ctx, kind, name, root, status)
	if s.mode == "second open note" && *s.lookups == 2 {
		rows = append(rows, RegistryNode{Status: status})
	}
	return rows, err
}

func (s noteFaultStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	if kind == outboundNoteType {
		if s.mode == "create" {
			return 0, errors.New("create down")
		}
		*s.noted = true
	}
	return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
}

func (s noteFaultStore) SetProcessContent(ctx context.Context, id int64, body string) error {
	if s.mode == "content" && s.owners[id].Type == outboundNoteType {
		return errors.New("content down")
	}
	return s.operatorFixtureStore.SetProcessContent(ctx, id, body)
}

func (s noteFaultStore) LinkProcessNodes(ctx context.Context, edge Edge) error {
	if s.mode == "link" && s.owners[edge.Source].Type == outboundNoteType {
		return errors.New("link down")
	}
	return s.operatorFixtureStore.LinkProcessNodes(ctx, edge)
}

func (s noteFaultStore) SetTaskStatus(ctx context.Context, id int64, status string) error {
	if s.mode == "status" && status == "sending" || s.mode == "marking sent" && status == "sent" {
		return errors.New("status down")
	}
	if s.mode == "status ignored" && status == "sending" {
		return nil
	}
	if s.mode == "cancelled while noting" && status == "sending" {
		s.cancel()
	}
	return s.operatorFixtureStore.SetTaskStatus(ctx, id, status)
}

func TestOutboundNoteConfirmedBeforeSend(t *testing.T) {
	for _, row := range []struct {
		mode, state, code string
		sends             int
	}{
		{"none", "sent", "", 1},
		{"create", "blocked", "registry_unavailable", 0},
		{"content", "blocked", "registry_unavailable", 0},
		{"link", "blocked", "registry_unavailable", 0},
		{"status", "blocked", "registry_unavailable", 0},
		{"confirming lookup", "blocked", "registry_unavailable", 0},
		{"status ignored", "blocked", "outbound_blocked", 0},
		{"second open note", "blocked", "outbound_blocked", 0},
		{"cancelled while noting", "blocked", "caller_cancelled", 0},
		{"marking sent", "sent", "", 1},
	} {
		t.Run(row.mode, func(t *testing.T) {
			var setup outboundSetup
			var open []string
			real := newTestReceiver(t, func(w http.ResponseWriter, r *http.Request, _ string) {
				open = noteStatuses(setup.store)
				acknowledge(w, r, nil)
			})
			setup = approvedSetup(t, newTestReceiver(t, nil), real, answers, 1)
			controller, operator := bootController(t, setup)
			noted, lookups := false, 0
			var id string
			operator.Store = noteFaultStore{operatorFixtureStore: setup.store, mode: row.mode, lookups: &lookups, noted: &noted, cancel: func() { _, _ = controller.Cancel(id) }}
			pending := awaitingTask(t, controller)
			id = pending.TaskID
			event := decided(t, controller, pending, "approve")
			if real.connected() != row.sends || event.Outbound.State != row.state || errorCode(event) != row.code {
				t.Fatalf("real=%d outbound=%+v error=%v", real.connected(), event.Outbound, event.Error)
			}
			if row.sends == 1 && !slices.Equal(open, []string{"sending"}) {
				t.Fatalf("the receiver was contacted with notes %v", open)
			}
			partial := row.state == "blocked" && noted || row.mode == "marking sent"
			if ids, _ := event.Repair["repairIds"].([]any); partial != (len(ids) == 1) {
				t.Fatalf("partial=%v repair=%v", partial, event.Repair)
			}
			if row.mode == "marking sent" && (event.Outcome != "answered" || !slices.Equal(noteStatuses(setup.store), []string{"sending"})) {
				t.Fatalf("outcome=%s notes=%v", event.Outcome, noteStatuses(setup.store))
			}
		})
	}
	t.Run("earlier lookup", func(t *testing.T) {
		test, real := newTestReceiver(t, nil), newTestReceiver(t, nil)
		setup := approvedSetup(t, test, real, answers, 1)
		controller, operator := bootController(t, setup)
		noted, lookups := false, 0
		operator.Store = noteFaultStore{operatorFixtureStore: setup.store, mode: "earlier lookup", lookups: &lookups, noted: &noted}
		event := startTask(t, controller)
		if event.Outcome != "failed" || errorCode(event) != "registry_unavailable" || event.Outbound.State != "blocked" || test.connected() != 0 || real.connected() != 0 {
			t.Fatalf("event=%+v error=%v test=%d real=%d", event.TaskResponse, event.Error, test.connected(), real.connected())
		}
	})
}

func dropping(t *testing.T) *testReceiver {
	return newTestReceiver(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		if connection, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = connection.Close()
		}
	})
}

func TestOutboundUnknownIsNotRepeatedAcrossTasksAndRestart(t *testing.T) {
	test, real := newTestReceiver(t, nil), dropping(t)
	setup := approvedSetup(t, test, real, answers, 1)
	controller, _ := bootController(t, setup)
	first := decided(t, controller, awaitingTask(t, controller), "approve")
	if first.Outcome != "failed" || errorCode(first) != "outbound_unknown" || first.Outbound.State != "unknown" || first.Outbound.ReceiptID != "" || first.Outbound.NoteID <= 0 || !strings.HasPrefix(first.Outbound.OperationKey, "real-") || len(real.requests()) != 1 {
		t.Fatalf("event=%+v outbound=%+v", first.TaskResponse, first.Outbound)
	}
	if statuses := capabilityStatuses(setup.store); !slices.Equal(statuses, []string{"active"}) || !slices.Equal(noteStatuses(setup.store), []string{"sending"}) {
		t.Fatalf("capabilities=%v notes=%v", statuses, noteStatuses(setup.store))
	}
	restarted, _ := bootController(t, setup)
	for name, next := range map[string]*TaskController{"new task": controller, "new controller": restarted} {
		event := startTask(t, next)
		if event.Outcome != "failed" || errorCode(event) != "outbound_blocked" || event.Outbound.State != "blocked" || event.Outbound.NoteID != first.Outbound.NoteID {
			t.Fatalf("%s: event=%+v outbound=%+v", name, event.TaskResponse, event.Outbound)
		}
		if len(test.requests()) != 1 || real.connected() != 1 {
			t.Fatalf("%s: test=%d real=%d", name, len(test.requests()), real.connected())
		}
	}
	other, err := restarted.Start(context.Background(), TaskRequest{Task: "Append my note", Parameters: map[string]any{"name": "Grace"}})
	if err != nil || other.Outcome != "awaiting_approval" {
		t.Fatalf("another record: %+v %v", other.TaskResponse, err)
	}
	decided(t, restarted, other, "deny")
	if err = setup.store.SetTaskStatus(context.Background(), first.Outbound.NoteID, "resolved"); err != nil {
		t.Fatal(err)
	}
	decided(t, restarted, awaitingTask(t, restarted), "deny")
}

func TestOutboundAcknowledgedRecordMayBeSentAgain(t *testing.T) {
	real := newTestReceiver(t, nil)
	setup := approvedSetup(t, newTestReceiver(t, nil), real, answers, 1)
	controller, _ := bootController(t, setup)
	for range 2 {
		if event := decided(t, controller, awaitingTask(t, controller), "approve"); event.Outbound.State != "sent" {
			t.Fatalf("outbound=%+v", event.Outbound)
		}
	}
	if len(real.requests()) != 2 {
		t.Fatal(len(real.requests()))
	}
}

func TestOutboundCancelDuringSendKeepsResult(t *testing.T) {
	release := make(chan struct{})
	real := newTestReceiver(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		<-release
		acknowledge(w, r, nil)
	})
	setup := approvedSetup(t, newTestReceiver(t, nil), real, answers, 1)
	controller, _ := bootController(t, setup)
	pending := awaitingTask(t, controller)
	if err := controller.Decide(pending.TaskID, ApprovalDecision{ApprovalID: pending.Approval.ApprovalID, Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-real.seen:
	case <-time.After(3 * time.Second):
		t.Fatal("no real send")
	}
	cancelled, err := controller.Cancel(pending.TaskID)
	close(release)
	if err != nil || cancelled.Outbound.State != "sending" {
		t.Fatalf("outbound=%+v err=%v", cancelled.Outbound, err)
	}
	event := finished(t, controller, pending.TaskID)
	if errorCode(event) != "caller_cancelled" || event.Outbound.State != "sent" || event.Outbound.ReceiptID != "receipt-1" || len(real.requests()) != 1 || !slices.Equal(noteStatuses(setup.store), []string{"sent"}) {
		t.Fatalf("event=%+v outbound=%+v notes=%v", event.TaskResponse, event.Outbound, noteStatuses(setup.store))
	}
}

func TestOutboundSentTaskMayNotCallAnotherProcess(t *testing.T) {
	real := newTestReceiver(t, nil)
	setup := approvedSetup(t, newTestReceiver(t, nil), real, goesOn, 1)
	controller, _ := bootController(t, setup)
	event := decided(t, controller, awaitingTask(t, controller), "approve")
	if event.Outcome != "failed" || errorCode(event) != "outbound_used" || event.Outbound.State != "sent" || event.Usage.Generations != 1 || event.Usage.Executions != 1 || len(real.requests()) != 1 {
		t.Fatalf("event=%+v outbound=%+v error=%v", event.TaskResponse, event.Outbound, event.Error)
	}
	if statuses := capabilityStatuses(setup.store); !slices.Equal(statuses, []string{"active"}) {
		t.Fatalf("statuses=%v", statuses)
	}
}

func TestOutboundSentTaskMayNotPublish(t *testing.T) {
	scope := &taskScope{outbound: &OutboundState{State: "sent"}}
	_, err := scope.publish(context.Background(), map[string]any{"action": "publish", "proposal": map[string]any{}})
	if err == nil || asError(err, "").Code != "outbound_used" || scope.controlError == nil {
		t.Fatalf("err=%v control=%v", err, scope.controlError)
	}
}

func TestOutboundResultSurvivesGroundingFailure(t *testing.T) {
	for _, reject := range []bool{false, true} {
		real := newTestReceiver(t, nil)
		setup := approvedSetup(t, newTestReceiver(t, nil), real, assesses, 1)
		*setup.reject = reject
		var assessed string
		inner := setup.engine.Model
		setup.engine.Model = completionModel(func(ctx context.Context, r completion.Request) (completion.Result, error) {
			if len(r.Tools) > 0 && r.Tools[0].Name == "assessment_submission" {
				raw, _ := json.Marshal(r.Messages)
				assessed = string(raw)
			}
			return inner.Complete(ctx, r)
		})
		controller, _ := bootController(t, setup)
		event := decided(t, controller, awaitingTask(t, controller), "approve")
		if !strings.Contains(assessed, `outbound_record`) || !strings.Contains(assessed, `receiptId`) || !strings.Contains(assessed, `receipt-1`) {
			t.Fatalf("the send is not in the evidence: %s", assessed)
		}
		outcome, code, answer := "answered", "", "done"
		if reject {
			outcome, code, answer = "failed", "outbound_used", ""
		}
		if event.Outcome != outcome || errorCode(event) != code || event.Answer != answer || event.Outbound.State != "sent" || event.Outbound.ReceiptID != "receipt-1" || len(real.requests()) != 1 || event.Usage.Generations != 1 {
			t.Fatalf("reject=%v event=%+v outbound=%+v error=%v", reject, event.TaskResponse, event.Outbound, event.Error)
		}
	}
}

func TestOutboundStateNamesNoSecret(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	seen := []string{}
	for _, real := range []*testReceiver{newTestReceiver(t, nil), dropping(t)} {
		setup := approvedSetup(t, newTestReceiver(t, nil), real, answers, 1)
		controller, _ := bootController(t, setup)
		pending := awaitingTask(t, controller)
		event := decided(t, controller, pending, "approve")
		raw, _ := json.Marshal([]TaskEvent{pending, event})
		seen = append(seen, string(raw))
		for _, n := range setup.store.nodes {
			seen = append(seen, n.Name, n.Content)
		}
	}
	all := strings.Join(seen, "\n") + log.String()
	if !strings.Contains(log.String(), "outbound attempt") || !strings.Contains(all, `"state":"unknown"`) {
		t.Fatal("the flows did not reach the log and the answer")
	}
	for _, secret := range []string{"fixture-credential", "receiver-credential", "real-credential", "approver-credential"} {
		if strings.Contains(all, secret) {
			t.Fatal("a credential leaked: " + secret)
		}
	}
}

func TestOutboundRecordUsesProfileSchema(t *testing.T) {
	tool := Tool{Version: 2, Name: "record_reading", Description: "Record one reading", Builtin: "outbound_record", Schema: objectSchema(map[string]Schema{"sensor": {Type: "string"}, "values": {Type: "array", Items: &Schema{Type: "integer"}}}, "sensor", "values")}
	leaf := outboundLeafFor(tool, map[string]any{"sensor": argument("parameters.sensor"), "values": argument("parameters.values")}, 1)
	for name, row := range map[string]struct {
		values any
		body   string
	}{
		"matching":     {[]any{3, 4}, `{"sensor":"a1","values":[3,4]}`},
		"not matching": {"three", ""},
	} {
		t.Run(name, func(t *testing.T) {
			test, real := newTestReceiver(t, nil), newTestReceiver(t, nil)
			setup := newOutboundSetupFor(t, test, 3, answers, tool, leaf)
			setup.withReal(real)
			controller, _ := bootController(t, setup)
			event, err := controller.Start(context.Background(), TaskRequest{Task: "Record a reading", Parameters: map[string]any{"sensor": "a1", "values": row.values}})
			if err != nil {
				t.Fatal(err)
			}
			if row.body == "" {
				if test.connected() != 0 || real.connected() != 0 || event.Outbound != nil {
					t.Fatalf("a record outside the schema was sent: %+v", event.TaskResponse)
				}
				return
			}
			event = decided(t, controller, event, "approve")
			if event.Outbound.State != "sent" || len(real.requests()) != 1 || real.requests()[0].body != row.body || test.requests()[0].body != row.body {
				t.Fatalf("outbound=%+v real=%+v", event.Outbound, real.requests())
			}
		})
	}
}

func TestOutboundBootRefusesTheRealAddressInAnotherSpelling(t *testing.T) {
	test, real := newTestReceiver(t, nil), newTestReceiver(t, nil)
	boot := func(testURL, realURL string) error {
		setup := approvedSetup(t, test, real, answers, 1)
		setup.profile.Outbound.Test.URL, setup.profile.Outbound.Real.URL = testURL, realURL
		_, err := setup.boot()
		return err
	}
	for _, pair := range [][2]string{
		{"https://sink.invalid/records", "HTTPS://sink.invalid/records"},
		{"https://sink.invalid/records", "https://SINK.Invalid/records"},
		{"https://sink.invalid/records", "https://sink.invalid./records"},
		{"https://sink.invalid/records", "https://sink.invalid:443/records"},
		{"https://sink.invalid/records", "https://sink.invalid:0443/records"},
		{"https://sink.invalid/records", "https://sink.invalid:/records"},
		{"https://sink.invalid", "https://sink.invalid/"},
		{"https://sink.invalid/records", "https://sink.invalid/%72ecords"},
		{"https://sink.invalid/records", "https://sink.invalid/a/../records"},
		{"https://sink.invalid/records", "https://sink.invalid/%2e/records"},
		{"https://sink.invalid/a%2Fb", "https://sink.invalid/a%2fb"},
		{"https://[::1]/records", "https://[0:0:0:0:0:0:0:1]/records"},
	} {
		if err := boot(pair[0], pair[1]); err == nil || asError(err, "").Code != "invalid_operator_config" {
			t.Errorf("%s and %s were admitted as two addresses: %v", pair[0], pair[1], err)
		}
	}
	for _, pair := range [][2]string{
		{"https://sink.invalid/records", "https://sink.invalid/records/"},
		{"https://sink.invalid/records", "https://sink.invalid/Records"},
		{"https://sink.invalid/records", "https://sink.invalid//records"},
		{"https://sink.invalid/records", "https://sink.invalid:8443/records"},
		{"https://sink.invalid/a/b", "https://sink.invalid/a%2Fb"},
	} {
		if err := boot(pair[0], pair[1]); err != nil {
			t.Errorf("%s and %s were refused: %v", pair[0], pair[1], err)
		}
	}
	for _, address := range []string{"https://s\u00efnk.invalid/records", "https://s%C3%AFnk.invalid/records"} {
		if err := boot("https://sink.invalid/records", address); err == nil {
			t.Errorf("a host outside ASCII was admitted: %s", address)
		}
	}
}

func TestOutboundBlockHoldsForAnotherSpellingOfTheRealAddress(t *testing.T) {
	test, real := newTestReceiver(t, nil), dropping(t)
	setup := approvedSetup(t, test, real, answers, 1)
	controller, _ := bootController(t, setup)
	first := decided(t, controller, awaitingTask(t, controller), "approve")
	if first.Outbound.State != "unknown" || real.connected() != 1 {
		t.Fatalf("outbound=%+v real=%d", first.Outbound, real.connected())
	}
	host := strings.TrimPrefix(real.URL, "https://")
	for _, address := range []string{"HTTPS://" + host + "/records", real.URL + "/%72ecords", real.URL + "/x/../records"} {
		setup.profile.Outbound.Real.URL = address
		restarted, _ := bootController(t, setup)
		event := startTask(t, restarted)
		if event.Outbound.State != "blocked" || event.Outbound.NoteID != first.Outbound.NoteID || real.connected() != 1 {
			t.Fatalf("%s: event=%+v outbound=%+v real=%d", address, event.TaskResponse, event.Outbound, real.connected())
		}
	}
}

func TestOutboundClosedRequestIsNotShownAsAwaitingApproval(t *testing.T) {
	for name, stop := range map[string]func(*testing.T, *TaskController, string, context.CancelFunc) TaskEvent{
		"cancelled": func(t *testing.T, c *TaskController, id string, _ context.CancelFunc) TaskEvent {
			event, err := c.Cancel(id)
			if err != nil {
				t.Fatal(err)
			}
			return event
		},
		"service stopped": func(_ *testing.T, c *TaskController, _ string, stopService context.CancelFunc) TaskEvent {
			c.task.mu.Lock()
			defer c.task.mu.Unlock()
			stopService()
			c.task.expireLocked()
			return c.task.snapshotLocked()
		},
	} {
		t.Run(name, func(t *testing.T) {
			setup := approvedSetup(t, newTestReceiver(t, nil), newTestReceiver(t, nil), answers, 1)
			operator, err := setup.boot()
			if err != nil {
				t.Fatal(err)
			}
			service, stopService := context.WithCancel(context.Background())
			defer stopService()
			controller := NewTaskController(service, operator)
			pending := awaitingTask(t, controller)
			answer := stop(t, controller, pending.TaskID, stopService)
			later := finished(t, controller, pending.TaskID)
			if answer.Outcome != "failed" || answer.Approval != nil || answer.Outbound.State != "test_passed" || later.Outbound.State != answer.Outbound.State {
				t.Fatalf("answer=%+v later=%+v", answer.Outbound, later.Outbound)
			}
		})
	}
}
