package process

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const shortWindow = 12500 * time.Millisecond

func TestTeamsApprovalSendsOnlyOnBoundDecision(t *testing.T) {
	set := func(object, key string, value any) func(map[string]any) {
		return func(view map[string]any) { view[object].(map[string]any)[key] = value }
	}
	type row struct {
		answer, state string
		change        func(map[string]any)
		delay         time.Duration
	}
	inBubbles(t, map[string]row{
		"yes":                      {answer: "yes", state: "sent"},
		"no":                       {answer: "no", state: "denied"},
		"another word":             {answer: "Yes", state: "test_passed"},
		"another hash":             {answer: "yes", state: "test_passed", change: func(v map[string]any) { v["registrationHash"] = Hash("another") }},
		"changed registration":     {answer: "yes", state: "test_passed", change: set("registration", "recordHash", Hash("another"))},
		"widened registration":     {answer: "yes", state: "test_passed", change: set("registration", "extra", "value")},
		"card only registered":     {answer: "yes", state: "test_passed", change: set("send", "state", "registered")},
		"card outcome unknown":     {answer: "yes", state: "test_passed", change: set("send", "state", "unknown")},
		"ineligible":               {answer: "yes", state: "test_passed", change: set("eligibility", "valid", false)},
		"no eligibility":           {answer: "yes", state: "test_passed", change: func(v map[string]any) { delete(v, "eligibility") }},
		"no send":                  {answer: "yes", state: "test_passed", change: func(v map[string]any) { delete(v, "send") }},
		"answered past the window": {answer: "yes", state: "expired", delay: time.Second},
	}, func(t *testing.T, row row) {
		bridge := newFakeBridge(t, row.answer)
		bridge.change = row.change
		bridge.onRead = func(http.ResponseWriter, int, map[string]any) bool {
			time.Sleep(row.delay)
			return false
		}
		setup := teamsSetup(t, bridge)
		controller, _ := teamsController(t, bridge, setup)
		if row.delay > 0 {
			controller.duration = shortWindow
		}
		pending := startCheck(t, controller)
		event := concluded(t, controller, pending.TaskID)
		if len(bridge.received(http.MethodGet)) == 0 || event.Outbound.State != row.state {
			t.Fatalf("reads=%d outbound=%+v error=%v", len(bridge.received(http.MethodGet)), event.Outbound, event.Error)
		}
		if row.state != "sent" {
			if setup.real.connected() != 0 || len(noteStatuses(setup.store)) != 0 || event.Outcome != "needs_authority" || event.Error != nil {
				t.Fatalf("real=%d event=%+v", setup.real.connected(), event.TaskResponse)
			}
			return
		}
		sent := setup.real.requests()
		if len(sent) != 1 || sent[0].body != setup.receiver.requests()[0].body || event.Outcome != "answered" || event.Outbound.ReceiptID != "receipt-1" {
			t.Fatalf("real=%+v event=%+v", sent, event.TaskResponse)
		}
		var note outboundNote
		var evidence struct {
			RegistrationHash string `json:"registrationHash"`
			Decision         struct {
				DecisionRef string         `json:"decisionRef"`
				Answer      string         `json:"answer"`
				ReceivedAt  int64          `json:"receivedAt"`
				Native      map[string]any `json:"native"`
			} `json:"decision"`
		}
		if err := decode(setup.store.nodes[event.Outbound.NoteID].Content, &note); err != nil {
			t.Fatal(err)
		}
		if err := decode(string(note.Evidence), &evidence); err != nil {
			t.Fatal(err)
		}
		if evidence.RegistrationHash == "" || evidence.Decision.DecisionRef != "decision-1" || evidence.Decision.Answer != "yes" || evidence.Decision.Native["clickActivityId"] != "click-1" || note.ApprovalID != pending.Approval.ApprovalID {
			t.Fatalf("note=%+v evidence=%s", note, note.Evidence)
		}
		raw, _ := json.Marshal([]TaskEvent{pending, event})
		seen := string(raw)
		for _, n := range setup.store.nodes {
			seen += n.Name + n.Content
		}
		if strings.Contains(seen, "bridge-credential") {
			t.Fatal("the bridge credential leaked")
		}
	})
}

func TestTeamsApprovalUnavailableNeverSends(t *testing.T) {
	status := func(code int, body string) func(http.ResponseWriter, int, map[string]any) bool {
		return func(w http.ResponseWriter, _ int, view map[string]any) bool {
			w.WriteHeader(code)
			if body != "" {
				_, _ = w.Write([]byte(body))
			} else {
				_ = json.NewEncoder(w).Encode(view)
			}
			return true
		}
	}
	dropped := func(w http.ResponseWriter, _ int, _ map[string]any) bool {
		if connection, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = connection.Close()
		}
		return true
	}
	redirected := func(code int) func(http.ResponseWriter, int, map[string]any) bool {
		return func(w http.ResponseWriter, _ int, _ map[string]any) bool {
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(code)
			return true
		}
	}
	padded := func(w http.ResponseWriter, _ int, view map[string]any) bool {
		view["finalCardJson"] = strings.Repeat("x", 64<<10)
		_ = json.NewEncoder(w).Encode(view)
		return true
	}
	type row struct {
		register, read   func(http.ResponseWriter, int, map[string]any) bool
		down             bool
		credential       string
		registers, reads int
		state            string
	}
	unregistered := func(registers int, register func(http.ResponseWriter, int, map[string]any) bool) row {
		return row{register: register, registers: registers, state: "test_passed"}
	}
	unread := func(read func(http.ResponseWriter, int, map[string]any) bool) row {
		return row{read: read, registers: 1, reads: 1, state: "expired"}
	}
	inBubbles(t, map[string]row{
		"bridge down":                      {down: true, state: "test_passed"},
		"refused credential":               {credential: "other-credential", registers: 1, state: "test_passed"},
		"forbidden registration":           unregistered(1, status(http.StatusForbidden, "")),
		"conflicting registration":         unregistered(1, status(http.StatusConflict, "")),
		"failing registration":             unregistered(2, status(http.StatusInternalServerError, "")),
		"dropped registration":             unregistered(2, dropped),
		"malformed registration":           unregistered(1, status(http.StatusOK, `{"registrationHash":`)),
		"registration answer without hash": unregistered(1, status(http.StatusOK, `{}`)),
		"oversize registration answer":     unregistered(1, padded),
		"redirected registration":          unregistered(1, redirected(http.StatusTemporaryRedirect)),
		"redirected read":                  unread(redirected(http.StatusFound)),
		"forbidden read":                   unread(status(http.StatusForbidden, "")),
		"conflicting read":                 unread(status(http.StatusConflict, "")),
		"failing read":                     unread(status(http.StatusInternalServerError, "")),
		"dropped read":                     unread(dropped),
		"malformed read":                   unread(status(http.StatusOK, `{"decision":{"answer":"yes"}`)),
		"repeated key in read":             unread(status(http.StatusOK, `{"decision":{"answer":"no","answer":"yes"}}`)),
	}, func(t *testing.T, row row) {
		bridge := newFakeBridge(t, "yes")
		bridge.onRegister, bridge.onRead = row.register, row.read
		setup := teamsSetup(t, bridge)
		if row.credential != "" {
			setup.bridgeToken = row.credential
		}
		controller, operator := teamsController(t, bridge, setup)
		controller.duration = shortWindow
		if row.down {
			operator.channel.(*teamsApprover).client.Transport.(*http.Transport).DialTLSContext = func(context.Context, string, string) (net.Conn, error) {
				return nil, syscall.ECONNREFUSED
			}
		}
		started := beginCheck(t, controller)
		if shown := started.Approval != nil; shown != (row.reads > 0) {
			t.Fatalf("approval shown=%v event=%+v", shown, started.TaskResponse)
		}
		event := concluded(t, controller, started.TaskID)
		if row.reads == 0 && (event.Outbound.ApprovalID != "" || event.Outbound.ExpiresAt != nil) {
			t.Fatalf("an unregistered request is named: %+v", event.Outbound)
		}
		if slices.ContainsFunc(bridge.received(http.MethodGet), func(c bridgeCall) bool { return !strings.HasPrefix(c.path, "/i1/teams/approval-requests/") }) || slices.ContainsFunc(bridge.received(http.MethodPost), func(c bridgeCall) bool { return c.path != "/i1/teams/approval-requests" }) {
			t.Fatal("a redirect was followed")
		}
		if len(bridge.received(http.MethodPost)) != row.registers || len(bridge.received(http.MethodGet)) < row.reads {
			t.Fatalf("registrations=%d reads=%d", len(bridge.received(http.MethodPost)), len(bridge.received(http.MethodGet)))
		}
		if len(setup.receiver.requests()) != 1 || setup.real.connected() != 0 || event.Outbound.State != row.state || event.Outcome != "needs_authority" || event.Error != nil || len(noteStatuses(setup.store)) != 0 {
			t.Fatalf("real=%d event=%+v outbound=%+v", setup.real.connected(), event.TaskResponse, event.Outbound)
		}
	})
}

func TestTeamsApprovalSurvivesOneFailedExchange(t *testing.T) {
	firstDropped := func(w http.ResponseWriter, attempt int, _ map[string]any) bool {
		if attempt > 1 {
			return false
		}
		if connection, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = connection.Close()
		}
		return true
	}
	type row struct {
		register, read   func(http.ResponseWriter, int, map[string]any) bool
		registers, reads int
	}
	inParallel(t, map[string]row{
		"registration repeated with the same id": {register: firstDropped, registers: 2, reads: 1},
		"read again after a failed read":         {read: firstDropped, registers: 1, reads: 2},
	}, func(t *testing.T, row row) {
		bridge := newFakeBridge(t, "yes")
		bridge.onRegister, bridge.onRead = row.register, row.read
		setup := teamsSetup(t, bridge)
		controller, _ := teamsController(t, bridge, setup)
		event := concluded(t, controller, startCheck(t, controller).TaskID)
		posts := bridge.received(http.MethodPost)
		if len(posts) != row.registers || len(bridge.received(http.MethodGet)) != row.reads || event.Outbound.State != "sent" || len(setup.real.requests()) != 1 {
			t.Fatalf("registrations=%d reads=%d outbound=%+v", len(posts), len(bridge.received(http.MethodGet)), event.Outbound)
		}
		if string(posts[0].body) != string(posts[len(posts)-1].body) {
			t.Fatalf("the repeat differs: %s", posts[len(posts)-1].body)
		}
	})
}

func TestTeamsApprovalCancelledWhileWaitingNeverSends(t *testing.T) {
	bridge := newFakeBridge(t, "")
	setup := teamsSetup(t, bridge)
	controller, _ := teamsController(t, bridge, setup)
	pending := startCheck(t, controller)
	for deadline := time.Now().Add(4 * time.Second); len(bridge.received(http.MethodGet)) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the request was never read")
		}
	}
	if _, err := controller.Cancel(pending.TaskID); err != nil {
		t.Fatal(err)
	}
	event := concluded(t, controller, pending.TaskID)
	if errorCode(event) != "caller_cancelled" || event.Outbound.State != "test_passed" || setup.real.connected() != 0 {
		t.Fatalf("event=%+v outbound=%+v", event.TaskResponse, event.Outbound)
	}
}

func TestTeamsApprovalIsShownOnlyOnceRegistered(t *testing.T) {
	bridge := newFakeBridge(t, "")
	registering, release := make(chan struct{}), make(chan struct{})
	answerRegistration := sync.OnceFunc(func() { close(release) })
	t.Cleanup(answerRegistration)
	bridge.onRegister = func(http.ResponseWriter, int, map[string]any) bool {
		close(registering)
		<-release
		return false
	}
	setup := teamsSetup(t, bridge)
	controller, _ := teamsController(t, bridge, setup)
	started := make(chan TaskEvent, 1)
	go func() { started <- beginCheck(t, controller) }()
	<-registering
	controller.mu.Lock()
	id := controller.task.id
	controller.mu.Unlock()
	held, err := controller.Get(id)
	if err != nil || held.Outcome != "running" || held.Approval != nil || held.Outbound != nil {
		t.Fatalf("during registration: event=%+v approval=%+v err=%v", held.TaskResponse, held.Approval, err)
	}
	answerRegistration()
	shown := <-started
	if shown.Outcome != "awaiting_approval" || shown.Approval == nil || shown.Outbound.ApprovalID != shown.Approval.ApprovalID {
		t.Fatalf("after registration: event=%+v", shown.TaskResponse)
	}
	if _, err = controller.Cancel(id); err != nil {
		t.Fatal(err)
	}
	concluded(t, controller, id)
}

type cancellingApprover struct {
	cancel func()
	opened chan struct{}
}

func (a cancellingApprover) decide(_ context.Context, _ ApprovalRequest, open func()) (string, json.RawMessage) {
	a.cancel()
	open()
	close(a.opened)
	return decisionApprove, nil
}

func TestTeamsApprovalStoppedTaskIsNotReopened(t *testing.T) {
	bridge := newFakeBridge(t, "")
	setup := teamsSetup(t, bridge)
	controller, operator := teamsController(t, bridge, setup)
	opened := make(chan struct{})
	operator.channel = cancellingApprover{opened: opened, cancel: func() {
		controller.mu.Lock()
		id := controller.task.id
		controller.mu.Unlock()
		if _, err := controller.Cancel(id); err != nil {
			t.Error(err)
		}
	}}
	started := beginCheck(t, controller)
	<-opened
	event := concluded(t, controller, started.TaskID)
	if started.Approval != nil || event.Approval != nil || errorCode(event) != "caller_cancelled" || event.Outbound.ApprovalID != "" || setup.real.connected() != 0 {
		t.Fatalf("started=%+v event=%+v outbound=%+v", started.TaskResponse, event.TaskResponse, event.Outbound)
	}
}

func TestTeamsApprovalLogsNoCredential(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	for _, refused := range []bool{true, false} {
		bridge := newFakeBridge(t, "maybe")
		if refused {
			bridge.onRegister = func(w http.ResponseWriter, _ int, _ map[string]any) bool {
				w.WriteHeader(http.StatusForbidden)
				return true
			}
		}
		setup := teamsSetup(t, bridge)
		controller, _ := teamsController(t, bridge, setup)
		concluded(t, controller, beginCheck(t, controller).TaskID)
	}
	for _, line := range []string{"approval registration failed", "approval decision not accepted"} {
		if !strings.Contains(log.String(), line) {
			t.Fatalf("%q was not logged: %s", line, log.String())
		}
	}
	if strings.Contains(log.String(), "bridge-credential") {
		t.Fatalf("the bridge credential is in the log: %s", log.String())
	}
}

func TestTeamsApprovalBoundsEachBridgeCall(t *testing.T) {
	approver := newTeamsApprover(OutboundTeams{URL: "https://bridge.invalid"}, "realm", "bridge-credential")
	left := []time.Duration{}
	approver.client.Transport = profileTransport(func(r *http.Request) (*http.Response, error) {
		if deadline, ok := r.Context().Deadline(); ok {
			left = append(left, time.Until(deadline))
		}
		return nil, errors.New("no answer")
	})
	approver.decide(context.Background(), ApprovalRequest{Record: json.RawMessage(`{}`)}, func() {})
	if len(left) != 2 || slices.Min(left) <= 9*time.Second || slices.Max(left) > 10*time.Second {
		t.Fatalf("bounds=%v", left)
	}
}

func TestTeamsRegistrationMatchesBridgeContract(t *testing.T) {
	bridge := newFakeBridge(t, "no")
	setup := teamsSetup(t, bridge)
	setup.profile.Outbound.Teams.URL += "/"
	controller, operator := teamsController(t, bridge, setup)
	pending := startCheck(t, controller)
	concluded(t, controller, pending.TaskID)
	posts, reads := bridge.received(http.MethodPost), bridge.received(http.MethodGet)
	if len(posts) != 1 || len(reads) != 1 {
		t.Fatalf("registrations=%d reads=%d", len(posts), len(reads))
	}
	request := *pending.Approval
	if posts[0].path != "/i1/teams/approval-requests" || reads[0].path != "/i1/teams/approval-requests/"+request.ApprovalID || posts[0].authorization != "Bearer bridge-credential" || reads[0].authorization != "Bearer bridge-credential" {
		t.Fatalf("post=%+v read=%+v", posts[0], reads[0])
	}
	if waited := reads[0].at.Sub(posts[0].at); waited < 1900*time.Millisecond || waited > 3*time.Second {
		t.Fatalf("first read after %s", waited)
	}
	if reason := bridgeRefusal(posts[0].body, time.Now().Unix()); reason != "" {
		t.Fatalf("the bridge refuses the %s: %s", reason, posts[0].body)
	}
	var sent struct {
		Version                                    int
		ApprovalID, EffectID, RealmID, TaskID      string
		RequestHash, PresentationHash, IntentHash  string
		CodeHash, ProfileHash, AdapterRevision     string
		TargetBindingHash, TestBindingHash         string
		RecordJSON, RecordHash                     string
		ApproverBindingID, ApproverBindingRevision string
		ExpiresAt                                  int64
		RealTarget                                 struct{ Method, URL, Purpose string }
		TestTarget                                 struct{ Method, URL, IsolationLabel string }
		Test                                       struct {
			OperationKey, Result, ReceiptJSON, ReceiptHash string
			HTTPStatus                                     int
			CompletedAt                                    int64
		}
	}
	if err := json.Unmarshal(posts[0].body, &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Version != 1 || sent.ApprovalID != request.ApprovalID || sent.EffectID != request.EffectID || sent.RealmID != operator.Profile.Realm || sent.TaskID != pending.TaskID || sent.AdapterRevision != "processor-teams-v1" {
		t.Fatalf("identity: %s", posts[0].body)
	}
	if sent.RequestHash != request.RequestHash || sent.PresentationHash != request.RequestHash || sent.IntentHash != request.RequestHash || sent.CodeHash != request.Process.Hash || sent.ProfileHash != hashJSON(operator.Profile) {
		t.Fatalf("hashes: %s", posts[0].body)
	}
	if sent.TargetBindingHash != Hash(`{"url":"`+setup.real.URL+`/records","purpose":"the real notes"}`) || sent.TestBindingHash != Hash(`{"url":"`+setup.receiver.URL+`/records","isolation":"throwaway fixture sink"}`) {
		t.Fatalf("bindings: %s", posts[0].body)
	}
	if sent.RecordJSON != setup.receiver.requests()[0].body || sent.RecordHash != Hash(sent.RecordJSON) {
		t.Fatalf("record: %q", sent.RecordJSON)
	}
	if sent.RealTarget.URL != setup.real.URL+"/records" || sent.RealTarget.Purpose != "the real notes" || sent.TestTarget.URL != setup.receiver.URL+"/records" || sent.TestTarget.IsolationLabel != "throwaway fixture sink" || sent.ApproverBindingID != "approver-fixture" || sent.ApproverBindingRevision != "v1" {
		t.Fatalf("targets: %s", posts[0].body)
	}
	receipt := `{"operationKey":"test-` + request.EffectID + `","receiptId":"receipt-1","recordHash":"` + sent.RecordHash + `","status":"appended"}`
	if sent.Test.OperationKey != "test-"+request.EffectID || sent.Test.ReceiptJSON != receipt || sent.Test.ReceiptHash != Hash(receipt) || sent.Test.CompletedAt != request.Test.Receipt.CompletedAt.Unix() || sent.ExpiresAt != request.ExpiresAt.Unix() || sent.ExpiresAt-sent.Test.CompletedAt != 300 {
		t.Fatalf("test evidence: %s", posts[0].body)
	}
}

type realmStore struct {
	*operatorFixtureStore
	realm string
}

func (s realmStore) OperatorRealm() string { return s.realm }

func TestApproverSelectionAtBoot(t *testing.T) {
	bridge := newFakeBridge(t, "")
	_, operator := teamsController(t, bridge, teamsSetup(t, bridge))
	if operator.ApproverAuthorized("Bearer approver-credential") || operator.ApproverAuthorized("Bearer bridge-credential") || operator.ApproverAuthorized("Bearer ") {
		t.Fatal("the approval routes stay open beside Teams")
	}
	section := func(change func(*OutboundTeams)) func(*outboundSetup) {
		return func(s *outboundSetup) { change(s.profile.Outbound.Teams) }
	}
	rows := map[string]func(*outboundSetup){
		"both approvers":                    func(s *outboundSetup) { s.approver = "approver-credential" },
		"no approver":                       func(s *outboundSetup) { s.profile.Outbound.Teams, s.bridgeToken = nil, "" },
		"section without credential":        func(s *outboundSetup) { s.bridgeToken = "" },
		"credential without section":        func(s *outboundSetup) { s.profile.Outbound.Teams, s.approver = nil, "approver-credential" },
		"section without real target":       func(s *outboundSetup) { s.profile.Outbound.Real, s.realToken = nil, "" },
		"bridge credential is the operator": func(s *outboundSetup) { s.bridgeToken = "fixture-credential" },
		"bridge credential is test":         func(s *outboundSetup) { s.bridgeToken = s.token },
		"bridge credential is real":         func(s *outboundSetup) { s.bridgeToken = s.realToken },
		"padded bridge credential":          func(s *outboundSetup) { s.bridgeToken = "bridge-credential " },
		"plain http bridge":                 section(func(b *OutboundTeams) { b.URL = "http://bridge.invalid" }),
		"bridge address with a query":       section(func(b *OutboundTeams) { b.URL = "https://bridge.invalid?key=1" }),
		"blank approver binding":            section(func(b *OutboundTeams) { b.ApproverBindingID = " " }),
		"long approver binding revision":    section(func(b *OutboundTeams) { b.ApproverBindingRevision = strings.Repeat("x", 129) }),
	}
	for _, name := range slices.Sorted(maps.Keys(rows)) {
		setup := teamsSetup(t, bridge)
		rows[name](&setup)
		if _, err := setup.boot(); err == nil || asError(err, "").Code != "invalid_operator_config" {
			t.Errorf("%s: admitted: %v", name, err)
		}
	}
	for length, admitted := range map[int]bool{128: true, 129: false} {
		setup := teamsSetup(t, bridge)
		store := realmStore{operatorFixtureStore: setup.store, realm: strings.Repeat("r", length)}
		setup.profile.Realm = store.realm
		_, err := NewOperator(context.Background(), setup.engine, store, setup.profile, "fixture-credential", OutboundCredentials{Test: setup.token, Real: setup.realToken, Teams: setup.bridgeToken})
		if (err == nil) != admitted {
			t.Errorf("realm of %d bytes: %v", length, err)
		}
	}
	setup := teamsSetup(t, bridge)
	setup.profile.Outbound.Teams, setup.bridgeToken, setup.approver = nil, "", "approver-credential"
	operator, err := setup.boot()
	if err != nil || operator.channel != nil || !operator.ApproverAuthorized("Bearer approver-credential") {
		t.Fatalf("the approver credential alone: %v", err)
	}
}
