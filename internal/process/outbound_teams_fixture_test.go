package process

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type bridgeCall struct {
	method, path, authorization string
	body                        []byte
	at                          time.Time
}

type fakeBridge struct {
	*httptest.Server
	mu         sync.Mutex
	calls      []bridgeCall
	stored     map[string]map[string]any
	answer     string
	change     func(view map[string]any)
	onRegister func(w http.ResponseWriter, attempt int, view map[string]any) bool
	onRead     func(w http.ResponseWriter, read int, view map[string]any) bool
}

func newFakeBridge(t *testing.T, answer string) *fakeBridge {
	t.Helper()
	bridge := &fakeBridge{stored: map[string]map[string]any{}, answer: answer}
	bridge.Server = httptest.NewTestServer(t, http.HandlerFunc(bridge.serve))
	bridge.Client()
	bridge.URL = "https://bridge.invalid"
	return bridge
}

func (b *fakeBridge) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	b.mu.Lock()
	b.calls = append(b.calls, bridgeCall{method: r.Method, path: r.URL.Path, authorization: r.Header.Get("Authorization"), body: body, at: time.Now()})
	attempt := 0
	for _, call := range b.calls {
		if call.method == r.Method {
			attempt++
		}
	}
	b.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer bridge-credential" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/i1/teams/approval-requests" {
		if reason := bridgeRefusal(body, time.Now().Unix()); reason != "" {
			http.Error(w, reason, http.StatusBadRequest)
			return
		}
		var registration map[string]any
		_ = decode(string(body), &registration)
		id := registration["approvalId"].(string)
		b.mu.Lock()
		prior, known := b.stored[id]
		if !known {
			b.stored[id] = registration
		}
		b.mu.Unlock()
		if known && hashJSON(prior) != hashJSON(registration) {
			w.WriteHeader(http.StatusConflict)
			return
		}
		view := bridgeView(registration, "registered", "")
		if b.onRegister == nil || !b.onRegister(w, attempt, view) {
			_ = json.NewEncoder(w).Encode(view)
		}
		return
	}
	id, found := strings.CutPrefix(r.URL.Path, "/i1/teams/approval-requests/")
	b.mu.Lock()
	registration, known := b.stored[id]
	b.mu.Unlock()
	if r.Method != http.MethodGet || !found || !known {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var copied map[string]any
	raw, _ := json.Marshal(registration)
	_ = decode(string(raw), &copied)
	view := bridgeView(copied, "sent", b.answer)
	if b.change != nil {
		b.change(view)
	}
	if b.onRead == nil || !b.onRead(w, attempt, view) {
		_ = json.NewEncoder(w).Encode(view)
	}
}

func (b *fakeBridge) received(method string) []bridgeCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(b.calls), func(c bridgeCall) bool { return c.method != method })
}

func bridgeView(registration map[string]any, state, answer string) map[string]any {
	raw, _ := json.Marshal(registration)
	view := map[string]any{
		"registration":     registration,
		"registrationHash": Hash(string(raw)),
		"finalCardJson":    "{}",
		"cardHash":         Hash("{}"),
		"send":             map[string]any{"state": state, "sendId": "send-1", "outboundActivityId": "activity-1", "acceptedAt": time.Now().Unix()},
		"eligibility":      map[string]any{"valid": true, "checkedAt": time.Now().Unix(), "reason": "eligible"},
		"decision":         nil,
	}
	if answer != "" {
		view["decision"] = map[string]any{"decisionRef": "decision-1", "answer": answer, "receivedAt": time.Now().Unix(), "native": map[string]any{"clickActivityId": "click-1"}}
	}
	return view
}

var (
	bridgeID      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	bridgeHash    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	bridgeInteger = regexp.MustCompile(`^[0-9]+$`)
)

func bridgeRefusal(body []byte, now int64) string {
	if len(body) > 24*1024 {
		return "body size"
	}
	var root map[string]any
	if decode(string(body), &root) != nil {
		return "not one object with unique keys"
	}
	closed := func(value any, keys ...string) (map[string]any, bool) {
		object, ok := value.(map[string]any)
		if !ok || len(object) != len(keys) {
			return nil, false
		}
		for _, key := range keys {
			if _, present := object[key]; !present {
				return nil, false
			}
		}
		return object, true
	}
	if _, ok := closed(root, "version", "approvalId", "effectId", "realmId", "taskId", "requestHash", "presentationHash", "intentHash", "codeHash", "profileHash", "adapterRevision", "targetBindingHash", "testBindingHash", "realTarget", "testTarget", "recordJson", "recordHash", "test", "approverBindingId", "approverBindingRevision", "expiresAt"); !ok {
		return "registration fields"
	}
	realTarget, realOK := closed(root["realTarget"], "method", "url", "purpose")
	testTarget, testTargetOK := closed(root["testTarget"], "method", "url", "isolationLabel")
	test, testOK := closed(root["test"], "operationKey", "httpStatus", "result", "receiptJson", "receiptHash", "completedAt")
	if !realOK || !testTargetOK || !testOK {
		return "nested fields"
	}
	text := func(value any, bound int) bool {
		s, ok := value.(string)
		return ok && strings.TrimSpace(s) != "" && len(s) <= bound
	}
	number := func(value any) (int64, bool) {
		n, ok := value.(json.Number)
		if !ok || !bridgeInteger.MatchString(n.String()) {
			return 0, false
		}
		i, err := n.Int64()
		return i, err == nil
	}
	version, versionOK := number(root["version"])
	expires, expiresOK := number(root["expiresAt"])
	status, statusOK := number(test["httpStatus"])
	completed, completedOK := number(test["completedAt"])
	if !versionOK || version != 1 || !expiresOK || !statusOK || status != 201 || !completedOK {
		return "integers"
	}
	if realTarget["method"] != "POST" || testTarget["method"] != "POST" || test["result"] != "passed" {
		return "constants"
	}
	if completed > now || expires <= now || expires > now+300 || completed < expires-300 {
		return "times"
	}
	for _, id := range []any{root["approvalId"], root["effectId"]} {
		if s, ok := id.(string); !ok || !bridgeID.MatchString(s) {
			return "ids"
		}
	}
	for _, value := range []any{root["realmId"], root["taskId"], root["adapterRevision"], root["approverBindingId"], root["approverBindingRevision"], test["operationKey"]} {
		if !text(value, 128) {
			return "identifiers"
		}
	}
	for _, value := range []any{root["requestHash"], root["presentationHash"], root["intentHash"], root["codeHash"], root["profileHash"], root["targetBindingHash"], root["testBindingHash"], root["recordHash"], test["receiptHash"]} {
		if s, ok := value.(string); !ok || !bridgeHash.MatchString(s) {
			return "hashes"
		}
	}
	for _, value := range []any{realTarget["url"], testTarget["url"]} {
		if !text(value, 2048) {
			return "urls"
		}
		u, err := url.Parse(value.(string))
		if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "urls"
		}
	}
	if !text(realTarget["purpose"], 256) || !text(testTarget["isolationLabel"], 256) || !text(root["recordJson"], 4096) || !text(test["receiptJson"], 2048) {
		return "text bounds"
	}
	recordJSON, receiptJSON := root["recordJson"].(string), test["receiptJson"].(string)
	if Hash(recordJSON) != root["recordHash"] || Hash(receiptJSON) != test["receiptHash"] {
		return "content hashes"
	}
	var record, receipt map[string]any
	if decode(recordJSON, &record) != nil || decode(receiptJSON, &receipt) != nil {
		return "embedded objects"
	}
	if _, ok := closed(record, "kind", "text"); !ok || record["kind"] != "controlled-effect-check" {
		return "record form"
	}
	if s, ok := record["text"].(string); !ok || len(s) > 2048 {
		return "record text"
	}
	if _, ok := closed(receipt, "operationKey", "recordHash", "receiptId", "status"); !ok || receipt["operationKey"] != test["operationKey"] || receipt["recordHash"] != root["recordHash"] || receipt["status"] != "appended" || !text(receipt["receiptId"], 128) {
		return "receipt"
	}
	return ""
}

const checkText = `bridge check <b> & "quoted"`

func checkTool() Tool {
	return Tool{Version: 2, Name: "append_check", Description: "Append one check", Builtin: "outbound_record", Schema: objectSchema(map[string]Schema{"kind": {Type: "string"}, "text": {Type: "string"}}, "kind", "text")}
}

func teamsSetup(t *testing.T, bridge *fakeBridge) outboundSetup {
	t.Helper()
	leaf := outboundLeafFor(checkTool(), map[string]any{"kind": argument("parameters.kind"), "text": argument("parameters.text")}, 1)
	setup := newOutboundSetupFor(t, newMemoryReceiver(t, "https://test.invalid"), 3, answers, checkTool(), leaf)
	setup.withReal(newMemoryReceiver(t, "https://real.invalid"))
	setup.approver, setup.bridgeToken = "", "bridge-credential"
	setup.profile.Outbound.Teams = &OutboundTeams{URL: bridge.URL, ApproverBindingID: "approver-fixture", ApproverBindingRevision: "v1"}
	return setup
}

func teamsController(t *testing.T, bridge *fakeBridge, setup outboundSetup) (*TaskController, *Operator) {
	t.Helper()
	controller, operator := bootController(t, setup)
	reach(operator.channel.(*teamsApprover).client, bridge.Server)
	return controller, operator
}

func beginCheck(t *testing.T, controller *TaskController) TaskEvent {
	t.Helper()
	event, err := controller.Start(context.Background(), TaskRequest{Task: "Append my check", Parameters: map[string]any{"kind": "controlled-effect-check", "text": checkText}})
	if err != nil {
		t.Error(err)
	}
	return event
}

func startCheck(t *testing.T, controller *TaskController) TaskEvent {
	t.Helper()
	event := beginCheck(t, controller)
	if event.Outcome != "awaiting_approval" || event.Approval == nil {
		t.Fatalf("event=%+v error=%v", event.TaskResponse, event.Error)
	}
	return event
}

func concluded(t *testing.T, controller *TaskController, id string) TaskEvent {
	t.Helper()
	deadline := time.After(8 * time.Second)
	for {
		task, err := controller.lookup(id)
		if err != nil {
			t.Fatal(err)
		}
		task.mu.Lock()
		done, changed := task.done, task.changed
		task.mu.Unlock()
		if done {
			event, err := controller.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			return event
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("task %s did not end", id)
		}
	}
}

func inParallel[R any](t *testing.T, rows map[string]R, run func(*testing.T, R)) {
	t.Helper()
	var all sync.WaitGroup
	for name, row := range rows {
		all.Go(func() { t.Run(name, func(t *testing.T) { run(t, row) }) })
	}
	all.Wait()
}

func inBubbles[R any](t *testing.T, rows map[string]R, run func(*testing.T, R)) {
	t.Helper()
	inParallel(t, rows, func(t *testing.T, row R) {
		synctest.Test(t, func(t *testing.T) { run(t, row) })
	})
}
