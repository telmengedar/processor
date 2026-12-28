package process

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/loop"
)

func startOutboundTask(t *testing.T, receiver *testReceiver, sends int, name string) (TaskEvent, outboundSetup, *TaskController) {
	t.Helper()
	setup := newOutboundSetup(t, receiver, 3, sends)
	operator, err := setup.boot()
	if err != nil {
		t.Fatal(err)
	}
	controller := NewTaskController(context.Background(), operator)
	event, err := controller.Start(context.Background(), TaskRequest{Task: "Append my note", Parameters: map[string]any{"name": name}})
	if err != nil {
		t.Fatal(err)
	}
	return event, setup, controller
}

func storedContents(store *operatorFixtureStore, kind string) []string {
	contents := []string{}
	for _, n := range store.nodes {
		if n.Type == kind {
			contents = append(contents, n.Content)
		}
	}
	return contents
}

func capabilityStatuses(store *operatorFixtureStore) []string {
	statuses := []string{}
	for _, n := range store.owners {
		if n.Type == "process-capability" {
			statuses = append(statuses, n.Status)
		}
	}
	return statuses
}

func storedReceipt(t *testing.T, store *operatorFixtureStore, id int64) taskReceipt {
	t.Helper()
	var receipt taskReceipt
	if err := decode(store.nodes[id].Content, &receipt); err != nil {
		t.Fatal(err)
	}
	return receipt
}

func TestOutboundRecordTestsOnceThenNeedsAuthority(t *testing.T) {
	receiver := newTestReceiver(t, nil)
	event, setup, _ := startOutboundTask(t, receiver, 2, "Ada")
	got := receiver.requests()
	if len(got) != 1 || got[0].body != `{"name":"Ada"}` {
		t.Fatalf("the test receiver did not get the exact record once: %+v", got)
	}
	header := got[0].header
	if header.Get("Authorization") != "Bearer receiver-credential" || header.Get("Content-Type") != "application/json" || header.Get("Processor-Record-Sha256") != Hash(`{"name":"Ada"}`) || !strings.HasPrefix(header.Get("Processor-Operation-Key"), "test-") || header.Get("Idempotency-Key") != "" {
		t.Fatalf("headers=%v", header)
	}
	want := OutboundState{State: "test_passed", RecordHash: Hash(`{"name":"Ada"}`), TestReceiptID: "receipt-1"}
	if event.Outcome != "needs_authority" || event.Error != nil || event.Answer != "" || event.Explanation == "" || event.Outbound == nil || *event.Outbound != want || event.Process == nil || !event.Generated {
		t.Fatalf("event=%+v outbound=%+v", event.TaskResponse, event.Outbound)
	}
	if event.Usage.Generations != 1 || event.Usage.Executions != 1 || *setup.calls != 2 {
		t.Fatalf("work followed the test send: %+v calls=%d", event.Usage, *setup.calls)
	}
	receipt := storedReceipt(t, setup.store, event.RunID)
	if receipt.Outcome != "needs_authority" || receipt.Outbound == nil || *receipt.Outbound != want || len(receipt.Failures) != 0 {
		t.Fatalf("receipt=%+v", receipt)
	}
	descriptors := storedContents(setup.store, "process-capability")
	if statuses := capabilityStatuses(setup.store); !slices.Equal(statuses, []string{"active"}) || len(descriptors) != 1 || !strings.Contains(descriptors[0], `"effects":["outbound"]`) {
		t.Fatalf("statuses=%v descriptors=%v", statuses, descriptors)
	}
}

func TestOutboundFailureKeepsProcessAvailable(t *testing.T) {
	receiver := newTestReceiver(t, func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(http.StatusInternalServerError) })
	event, setup, _ := startOutboundTask(t, receiver, 2, "Ada")
	if len(receiver.requests()) != 1 {
		t.Fatalf("requests=%d", len(receiver.requests()))
	}
	want := OutboundState{State: "test_failed", RecordHash: Hash(`{"name":"Ada"}`)}
	if event.Outcome != "failed" || event.Error == nil || event.Error.Code != "outbound_test_failed" || event.Outbound == nil || *event.Outbound != want || event.Usage.Generations != 1 || event.Usage.Executions != 1 {
		t.Fatalf("event=%+v", event.TaskResponse)
	}
	receipt := storedReceipt(t, setup.store, event.RunID)
	if receipt.Outbound == nil || *receipt.Outbound != want || len(receipt.Failures) != 1 || receipt.Failures[0].Code != "outbound_test_failed" {
		t.Fatalf("receipt=%+v", receipt)
	}
	if statuses := capabilityStatuses(setup.store); !slices.Equal(statuses, []string{"active"}) || len(storedContents(setup.store, "process-feedback")) != 0 {
		t.Fatalf("a receiver failure counted against the process: %v", statuses)
	}
}

type gatedReceiptStore struct {
	*operatorFixtureStore
	reached, release chan struct{}
}

func (s gatedReceiptStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	if kind == "task-run" {
		close(s.reached)
		<-s.release
	}
	return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
}

func TestOutboundStateIsReadableBeforeTheWorkerReturns(t *testing.T) {
	receiver := newTestReceiver(t, nil)
	setup := newOutboundSetup(t, receiver, 3, 1)
	operator, err := setup.boot()
	if err != nil {
		t.Fatal(err)
	}
	gate := gatedReceiptStore{operatorFixtureStore: setup.store, reached: make(chan struct{}), release: make(chan struct{})}
	operator.Store = gate
	controller := NewTaskController(context.Background(), operator)
	finished := make(chan TaskEvent, 1)
	go func() {
		event, _ := controller.Start(context.Background(), TaskRequest{Task: "Append my note", Parameters: map[string]any{"name": "Ada"}})
		finished <- event
	}()
	select {
	case <-gate.reached:
	case <-time.After(3 * time.Second):
		t.Fatal("the worker did not reach its receipt")
	}
	live, err := controller.Get(controller.task.id)
	close(gate.release)
	<-finished
	if err != nil || live.Outcome != "running" || live.Outbound == nil || live.Outbound.State != "test_passed" {
		t.Fatalf("live=%+v err=%v", live.TaskResponse, err)
	}
}

func TestOutboundCancelDuringTheTestKeepsItsState(t *testing.T) {
	release := make(chan struct{})
	receiver := newTestReceiver(t, func(_ http.ResponseWriter, r *http.Request, _ string) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	t.Cleanup(func() { close(release) })
	setup := newOutboundSetup(t, receiver, 3, 1)
	operator, err := setup.boot()
	if err != nil {
		t.Fatal(err)
	}
	controller := NewTaskController(context.Background(), operator)
	finished := make(chan TaskEvent, 1)
	go func() {
		event, _ := controller.Start(context.Background(), TaskRequest{Task: "Append my note", Parameters: map[string]any{"name": "Ada"}})
		finished <- event
	}()
	select {
	case <-receiver.seen:
	case <-time.After(3 * time.Second):
		t.Fatal("no test send")
	}
	id := controller.task.id
	if _, err = controller.Cancel(id); err != nil {
		t.Fatal(err)
	}
	<-finished
	finishCallerTask(t, controller, id)
	event, err := controller.Get(id)
	if err != nil || event.Outcome != "failed" || event.Error == nil || event.Error.Code != "caller_cancelled" || event.Outbound == nil || event.Outbound.State != "test_failed" || len(receiver.requests()) != 1 {
		t.Fatalf("event=%+v err=%v", event.TaskResponse, err)
	}
}

func TestOutboundRecordBoundIsCheckedBeforeTheSend(t *testing.T) {
	const framing = len(`{"name":""}`)
	for _, test := range []struct {
		name     string
		bytes    int
		requests int
	}{{"at the bound", 4096, 1}, {"above the bound", 4097, 0}} {
		t.Run(test.name, func(t *testing.T) {
			receiver := newTestReceiver(t, nil)
			event, _, _ := startOutboundTask(t, receiver, 1, strings.Repeat("a", test.bytes-framing))
			if len(receiver.requests()) != test.requests || (event.Outbound != nil) != (test.requests == 1) || event.Usage.Executions != 1 {
				t.Fatalf("requests=%d event=%+v", len(receiver.requests()), event.TaskResponse)
			}
		})
	}
}

func TestOutboundRecordRejectsInvalidAcknowledgement(t *testing.T) {
	other := newTestReceiver(t, nil)
	changed := func(change func(map[string]any)) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) { acknowledge(w, r, change) }
	}
	raw := func(format func(string) string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			body, _ := json.Marshal(acknowledgement(r))
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, format(string(body)))
		}
	}
	for _, test := range []struct {
		name   string
		answer func(http.ResponseWriter, *http.Request)
		passes bool
	}{
		{"acknowledged", changed(nil), true},
		{"receipt at the bound", changed(func(a map[string]any) { a["receiptId"] = strings.Repeat("r", 128) }), true},
		{"answer at the bound", raw(func(body string) string { return body + strings.Repeat(" ", 2048-len(body)) }), true},
		{"status 200", func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(acknowledgement(r)) }, false},
		{"redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL, http.StatusFound)
		}, false},
		{"wrong key", changed(func(a map[string]any) { a["operationKey"] = "other" }), false},
		{"wrong hash", changed(func(a map[string]any) { a["recordHash"] = Hash("other") }), false},
		{"wrong status word", changed(func(a map[string]any) { a["status"] = "queued" }), false},
		{"extra field", changed(func(a map[string]any) { a["note"] = "x" }), false},
		{"missing status", changed(func(a map[string]any) { delete(a, "status") }), false},
		{"other spelling", changed(func(a map[string]any) { a["ReceiptID"] = a["receiptId"]; delete(a, "receiptId") }), false},
		{"empty receipt", changed(func(a map[string]any) { a["receiptId"] = "" }), false},
		{"numeric receipt", changed(func(a map[string]any) { a["receiptId"] = 7 }), false},
		{"receipt above the bound", changed(func(a map[string]any) { a["receiptId"] = strings.Repeat("r", 129) }), false},
		{"duplicate key", raw(func(body string) string { return `{"status":"appended",` + body[1:] }), false},
		{"trailing value", raw(func(body string) string { return body + "{}" }), false},
		{"oversize", raw(func(body string) string { return body + strings.Repeat(" ", 2049-len(body)) }), false},
		{"cut", func(w http.ResponseWriter, r *http.Request) {
			body, _ := json.Marshal(acknowledgement(r))
			w.Header().Set("Content-Length", "1000")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write(body)
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			receiver := newTestReceiver(t, func(w http.ResponseWriter, r *http.Request, _ string) { test.answer(w, r) })
			sender := receiver.trustedBy(newOutboundSender(receiver.URL, "receiver-credential"))
			receipt, sent := sender.send(context.Background(), "test-key", []byte(`{}`))
			if sent != test.passes || (receipt != "") != test.passes || len(receiver.requests()) != 1 {
				t.Fatalf("sent=%v receipt=%q requests=%d", sent, receipt, len(receiver.requests()))
			}
		})
	}
	if len(other.requests()) != 0 {
		t.Fatal("a redirect was followed")
	}
}

func TestOutboundRecordTransportIsSingleAttempt(t *testing.T) {
	drop := false
	receiver := newTestReceiver(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		if !drop {
			acknowledge(w, r, nil)
			return
		}
		connection, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = connection.Close()
		}
	})
	sender := receiver.trustedBy(newOutboundSender(receiver.URL, "receiver-credential"))
	if _, sent := sender.send(context.Background(), "test-first", []byte(`{}`)); !sent {
		t.Fatal("control send failed")
	}
	drop = true
	_, sent := sender.send(context.Background(), "test-second", []byte(`{}`))
	got := receiver.requests()
	if sent || len(got) != 2 || got[0].remote == got[1].remote {
		t.Fatalf("sent=%v requests=%+v", sent, got)
	}
}

func TestOutboundSenderRefusesAnUntrustedCertificate(t *testing.T) {
	receiver := newTestReceiver(t, nil)
	sender := newOutboundSender(receiver.URL, "receiver-credential")
	if _, sent := sender.send(context.Background(), "test-key", []byte(`{}`)); sent || len(receiver.requests()) != 0 {
		t.Fatalf("sent=%v requests=%d", sent, len(receiver.requests()))
	}
}

func TestOutboundOperationKeyDiffersBetweenSends(t *testing.T) {
	receiver := newTestReceiver(t, nil)
	startOutboundTask(t, receiver, 1, "Ada")
	startOutboundTask(t, receiver, 1, "Ada")
	got := receiver.requests()
	if len(got) != 2 || got[0].header.Get("Processor-Operation-Key") == got[1].header.Get("Processor-Operation-Key") {
		t.Fatalf("requests=%+v", got)
	}
}

func TestOutboundSendIsBoundedToTenSeconds(t *testing.T) {
	sender := newOutboundSender("https://receiver.invalid", "receiver-credential")
	var left time.Duration
	sender.client.Transport = profileTransport(func(r *http.Request) (*http.Response, error) {
		if deadline, ok := r.Context().Deadline(); ok {
			left = time.Until(deadline)
		}
		return nil, errors.New("no answer")
	})
	if _, sent := sender.send(context.Background(), "test-key", []byte(`{}`)); sent || left <= 9*time.Second || left > 10*time.Second {
		t.Fatalf("sent=%v left=%s", sent, left)
	}
}

func TestOutboundSenderUsesNoProxyAndHTTP1Only(t *testing.T) {
	transport := newOutboundSender("https://receiver.invalid", "receiver-credential").client.Transport.(*http.Transport)
	if transport.Proxy != nil || !transport.Protocols.HTTP1() || transport.Protocols.HTTP2() || transport.Protocols.UnencryptedHTTP2() {
		t.Fatalf("proxy set=%v protocols=%s", transport.Proxy != nil, transport.Protocols)
	}
}

type failingReceiptStore struct{ *operatorFixtureStore }

func (s failingReceiptStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	if kind == "task-run" {
		return 0, errors.New("receipt store down")
	}
	return s.operatorFixtureStore.CreateTaskNode(ctx, kind, name, root, access)
}

func TestOutboundFailedReceiptDoesNotClaimMissingAuthority(t *testing.T) {
	receiver := newTestReceiver(t, nil)
	setup := newOutboundSetup(t, receiver, 3, 1)
	operator, err := setup.boot()
	if err != nil {
		t.Fatal(err)
	}
	operator.Store = failingReceiptStore{setup.store}
	event, err := NewTaskController(context.Background(), operator).Start(context.Background(), TaskRequest{Task: "Append my note", Parameters: map[string]any{"name": "Ada"}})
	if err != nil || event.Outbound == nil || event.Outbound.State != "test_passed" {
		t.Fatalf("event=%+v err=%v", event.TaskResponse, err)
	}
	if event.Outcome != "failed" || event.Explanation != "" {
		t.Fatalf("event=%+v", event.TaskResponse)
	}
}

func TestOutboundCancelAfterAPassedTestDoesNotClaimMissingAuthority(t *testing.T) {
	receiver := newTestReceiver(t, nil)
	setup := newOutboundSetup(t, receiver, 3, 1)
	operator, err := setup.boot()
	if err != nil {
		t.Fatal(err)
	}
	gate := gatedReceiptStore{operatorFixtureStore: setup.store, reached: make(chan struct{}), release: make(chan struct{})}
	operator.Store = gate
	controller := NewTaskController(context.Background(), operator)
	finished := make(chan TaskEvent, 1)
	go func() {
		event, _ := controller.Start(context.Background(), TaskRequest{Task: "Append my note", Parameters: map[string]any{"name": "Ada"}})
		finished <- event
	}()
	select {
	case <-gate.reached:
	case <-time.After(3 * time.Second):
		t.Fatal("the worker did not reach its receipt")
	}
	id := controller.task.id
	_, err = controller.Cancel(id)
	close(gate.release)
	<-finished
	if err != nil {
		t.Fatal(err)
	}
	finishCallerTask(t, controller, id)
	event, err := controller.Get(id)
	if err != nil || event.Outbound == nil || event.Outbound.State != "test_passed" || event.Error == nil || event.Error.Code != "caller_cancelled" {
		t.Fatalf("event=%+v err=%v", event.TaskResponse, err)
	}
	if event.Outcome != "failed" || event.Explanation != "" {
		t.Fatalf("event=%+v", event.TaskResponse)
	}
}

func TestOutboundProfileAdmission(t *testing.T) {
	receiver := newTestReceiver(t, nil)
	if _, err := newOutboundSetup(t, receiver, 3, 1).boot(); err != nil {
		t.Fatal("control profile refused", err)
	}
	target := func(change func(*OutboundTarget)) func(*outboundSetup) {
		return func(s *outboundSetup) { change(&s.profile.Outbound.Test) }
	}
	catalogue := func(tools ...Tool) func(*outboundSetup) {
		return func(s *outboundSetup) {
			s.profile.Catalogue = tools
			releaseHandbook(t, s.store, &s.profile, s.contract, "")
		}
	}
	schema := func(changed Schema) func(*outboundSetup) {
		tool := outboundTestTool()
		tool.Schema = changed
		return catalogue(tool)
	}
	second := outboundTestTool()
	second.Name = "append_other"
	open := objectSchema(map[string]Schema{"name": {Type: "string"}})
	open.AdditionalProperties = true
	for _, test := range []struct {
		name     string
		contract int
		change   func(*outboundSetup)
	}{
		{"tool without section", 3, func(s *outboundSetup) { s.profile.Outbound, s.token = nil, "" }},
		{"section without tool", 3, catalogue(AskTool())},
		{"two outbound tools", 3, catalogue(outboundTestTool(), second)},
		{"open schema", 3, schema(open)},
		{"nested open schema", 3, schema(objectSchema(map[string]Schema{"inner": open}))},
		{"open item schema", 3, schema(objectSchema(map[string]Schema{"list": {Type: "array", Items: &open}}))},
		{"scalar schema", 3, schema(Schema{Type: "string"})},
		{"no caller contract", 2, func(*outboundSetup) {}},
		{"no credential", 3, func(s *outboundSetup) { s.token = "" }},
		{"padded credential", 3, func(s *outboundSetup) { s.token = "receiver-credential " }},
		{"operator credential", 3, func(s *outboundSetup) { s.token = "fixture-credential" }},
		{"plain http", 3, target(func(o *OutboundTarget) { o.URL = "http://127.0.0.1/records" })},
		{"no host", 3, target(func(o *OutboundTarget) { o.URL = "https:///records" })},
		{"user info", 3, target(func(o *OutboundTarget) { o.URL = "https://user@sink.invalid/records" })},
		{"query", 3, target(func(o *OutboundTarget) { o.URL = "https://sink.invalid/records?key=1" })},
		{"fragment", 3, target(func(o *OutboundTarget) { o.URL = "https://sink.invalid/records#part" })},
		{"port without host", 3, target(func(o *OutboundTarget) { o.URL = "https://:443/records" })},
		{"port zero", 3, target(func(o *OutboundTarget) { o.URL = "https://sink.invalid:0/records" })},
		{"port above the range", 3, target(func(o *OutboundTarget) { o.URL = "https://sink.invalid:99999/records" })},
		{"credential with newline", 3, func(s *outboundSetup) { s.token = "receiver\ncredential" }},
		{"blank isolation", 3, target(func(o *OutboundTarget) { o.Isolation = " " })},
		{"long isolation", 3, target(func(o *OutboundTarget) { o.Isolation = strings.Repeat("x", 257) })},
	} {
		t.Run(test.name, func(t *testing.T) {
			setup := newOutboundSetup(t, receiver, test.contract, 1)
			test.change(&setup)
			if _, err := setup.boot(); err == nil || asError(err, "").Code != "invalid_operator_config" {
				t.Fatalf("admitted: %v", err)
			}
		})
	}
	var profile OperatorProfile
	accepted := `{"outbound":{"test":{"url":"https://sink.invalid","isolation":"sink"},"real":{"url":"https://real.invalid","purpose":"orders"}}}`
	if err := DecodeOperatorJSON([]byte(accepted), &profile); err != nil {
		t.Fatal("control section refused", err)
	}
	unknown := `{"outbound":{"test":{"url":"https://sink.invalid","isolation":"sink"},"real":{"url":"https://real.invalid","purpose":"orders","token":"x"}}}`
	if err := DecodeOperatorJSON([]byte(unknown), &profile); err == nil {
		t.Fatal("an unknown field was accepted")
	}
}

func TestOutboundEffectLabelKeepsOldDescriptors(t *testing.T) {
	for _, test := range []struct {
		tools, want []string
	}{
		{[]string{"select"}, []string{"inbound"}},
		{[]string{"read_node", "select"}, []string{"inbound", "scoped_memory_read"}},
		{[]string{"outbound_record"}, []string{"outbound"}},
		{[]string{"outbound_record", "recall_bounded"}, []string{"outbound", "scoped_memory_read"}},
	} {
		if got := effectsForTools(test.tools); !slices.Equal(got, test.want) {
			t.Fatal(test.tools, got)
		}
	}
}

func TestProcessRunsRefusesOutboundRecord(t *testing.T) {
	receiver := newTestReceiver(t, nil)
	setup := newOutboundSetup(t, receiver, 3, 1)
	operator, err := setup.boot()
	if err != nil {
		t.Fatal(err)
	}
	publication, err := Import(context.Background(), setup.store, outboundLeaf(1))
	if err != nil {
		t.Fatal(err)
	}
	response := operator.Engine.Run(context.Background(), Request{ProcessID: publication.ProcessID, Arguments: map[string]any{"task": "append", "parameters": map[string]any{"name": "Ada"}, "clarifications": map[string]any{}}})
	if response.Error == nil || response.Error.Code != "caller_unavailable" || len(response.Trace) != 0 {
		t.Fatalf("response=%+v", response)
	}
	engine := *operator.Engine
	engine.caller = &callerTask{}
	engine.scope = &taskScope{operator: operator, depth: 0}
	value := engine.toolV2(context.Background(), outboundTestTool(), map[string]any{"name": "Ada"}, &transportRuntime{}, nil, nil).(map[string]any)
	if value["ok"] != false || value["error"].(*Error).Code != "tool_not_allowed" || len(receiver.requests()) != 0 {
		t.Fatalf("value=%+v requests=%d", value, len(receiver.requests()))
	}
}

func TestLoadRefusesOutboundRecordInVersionOne(t *testing.T) {
	store := &draftGraph{nodes: map[int64]loop.Anchor{}}
	tool := outboundTestTool()
	tool.Version = 1
	b := Blueprint{Version: 1, Name: "v1", Entry: "send", Inputs: map[string]Declaration{"task": {Type: "string"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: "tool", Type: "process-tool", Name: "tool", Body: tool},
		{Symbol: "send", Type: "process-step", Name: "send", Body: map[string]any{"version": 1, "key": "send", "kind": "action", "tool": map[string]any{"nodeRef": "tool"}, "input": map[string]any{}}},
		{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 1, Key: "finish", Kind: "return", Output: map[string]any{"answer": "done"}}},
	}, Edges: []DraftEdge{{From: "send", To: "finish", Default: true}}}
	_, err := Import(context.Background(), store, b)
	if err == nil || !strings.Contains(err.Error(), "outbound record requires v2") {
		t.Fatalf("err=%v", err)
	}
}
