package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

type callerHTTPStore struct {
	nodes map[int64]process.RegistryNode
	edges []process.Edge
}

func (s *callerHTTPStore) OperatorRealm() string                            { return "fixture" }
func (s *callerHTTPStore) OperatorPrincipal(context.Context) (int64, error) { return 7, nil }
func (s *callerHTTPStore) OperatorNode(_ context.Context, id int64) (process.RegistryNode, bool, error) {
	n, ok := s.nodes[id]
	return n, ok, nil
}
func (s *callerHTTPStore) Node(_ context.Context, id int64, _ loop.Filter) (loop.Anchor, bool, error) {
	n, ok := s.nodes[id]
	return n.Anchor, ok, nil
}
func (s *callerHTTPStore) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return nil, fmt.Errorf("no recall")
}
func (s *callerHTTPStore) FindNodes(context.Context, string, string) ([]loop.Anchor, error) {
	return nil, nil
}
func (s *callerHTTPStore) Links(_ context.Context, id int64) ([]process.Edge, error) {
	rows := []process.Edge{}
	for _, e := range s.edges {
		if e.Source == id || e.Target == id {
			rows = append(rows, e)
		}
	}
	return rows, nil
}
func (s *callerHTTPStore) CreateProcessNode(ctx context.Context, kind, name string) (int64, error) {
	return s.CreateTaskNode(ctx, kind, name, 1, 0)
}
func (s *callerHTTPStore) CreateTaskNode(_ context.Context, kind, name string, root int64, access int) (int64, error) {
	id := int64(len(s.nodes) + 1)
	s.nodes[id] = process.RegistryNode{Anchor: loop.Anchor{ID: id, Type: kind, Name: name, RootNodeID: root}, OwnerID: 7, Access: access}
	return id, nil
}
func (s *callerHTTPStore) SetProcessContent(_ context.Context, id int64, body string) error {
	n := s.nodes[id]
	n.Content = body
	s.nodes[id] = n
	return nil
}
func (s *callerHTTPStore) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	return s.SetProcessContent(ctx, id, body)
}
func (s *callerHTTPStore) LinkProcessNodes(_ context.Context, e process.Edge) error {
	s.edges = append(s.edges, e)
	return nil
}
func (s *callerHTTPStore) SetTaskStatus(context.Context, int64, string) error { return nil }
func (s *callerHTTPStore) FindCapabilities(context.Context, string, int64, []string, int) ([]process.RegistryNode, error) {
	return nil, nil
}
func (s *callerHTTPStore) NamedRecords(context.Context, string, string, int64, string) ([]process.RegistryNode, error) {
	return nil, nil
}
func (s *callerHTTPStore) TaskRecords(context.Context, string, int64, int64, int, ...string) ([]process.RegistryNode, error) {
	return nil, nil
}

func (s *callerHTTPStore) ToolRegistrations(context.Context, int64) ([]process.RegistryNode, error) {
	return nil, nil
}

type callerHTTPModel struct{}

func (callerHTTPModel) Complete(context.Context, completion.Request) (completion.Result, error) {
	return completion.Result{}, fmt.Errorf("no completions")
}

func callerHTTPFixture(t *testing.T) *process.Operator {
	t.Helper()
	return callerHTTPFixtureWith(t, func(*process.OperatorProfile) {}, process.OutboundCredentials{})
}

func callerHTTPFixtureWith(t *testing.T, change func(*process.OperatorProfile), credentials process.OutboundCredentials) *process.Operator {
	t.Helper()
	o, _ := callerHTTPOperator(t, 3, callerHTTPModel{}, change, credentials)
	return o
}

func callerHTTPOperator(t *testing.T, contract int, model completion.Model, change func(*process.OperatorProfile), credentials process.OutboundCredentials) (*process.Operator, *callerHTTPStore) {
	t.Helper()
	s := &callerHTTPStore{nodes: map[int64]process.RegistryNode{}}
	for i := 0; i < 5; i++ {
		_, _ = s.CreateTaskNode(context.Background(), "project", "root", 0, 0)
	}
	p := process.OperatorProfile{Realm: "fixture", PrincipalID: 7, DefinitionRoot: 1, RegistryRoot: 2, ControlRoot: 3, DocumentationRoot: 4, DataRoots: []int64{5}, Model: "fixture", Thinking: completion.NamedThinking("medium"), Catalogue: []process.Tool{process.AskTool()}}
	blueprints := []string{"operator-ask", "generator-ask"}
	if contract == 2 {
		p.Catalogue = []process.Tool{{Version: 2, Name: "select", Description: "Submit typed data", Builtin: "select", Schema: process.Schema{Type: "object"}}}
		blueprints = []string{"operator", "generator"}
	}
	for i, name := range blueprints {
		b := blueprintFixture(t, name)
		pub, err := process.Import(context.Background(), s, b)
		if err != nil {
			t.Fatal(err)
		}
		pin := process.Member{ID: pub.ProcessID, SHA256: process.Hash(s.nodes[pub.ProcessID].Content)}
		if i == 0 {
			p.Operator = pin
		} else {
			p.Generator = pin
		}
	}
	change(&p)
	tools, _ := json.Marshal(p.Catalogue)
	manifest := process.HandbookManifest{ContractVersion: contract, Implementation: "fixture", Sources: []process.ArtifactOrigin{{Authority: "fixture", ID: 1, SHA256: process.Hash("fixture")}}}
	for role, body := range map[string]string{"authoring": "Explicit contract3 fixture", "tools": string(tools)} {
		id, _ := s.CreateTaskNode(context.Background(), "documentation", role, 4, 0)
		_ = s.SetProcessContent(context.Background(), id, body)
		p.Documentation = append(p.Documentation, process.HandbookBinding{Role: role, ID: id, SHA256: process.Hash(body)})
		max := 8192
		if role == "tools" {
			max = 4096
		}
		manifest.Members = append(manifest.Members, process.HandbookMember{Role: role, Source: process.ArtifactOrigin{Authority: "fixture", ID: id, SHA256: process.Hash(body)}, MaxBytes: max})
	}
	body, _ := json.Marshal(manifest)
	id, _ := s.CreateTaskNode(context.Background(), "documentation", "manifest", 4, 0)
	_ = s.SetProcessContent(context.Background(), id, string(body))
	p.LocalManifest = process.Member{ID: id, SHA256: process.Hash(string(body))}
	p.SourceRelease = process.ArtifactOrigin{Authority: "fixture", ID: 1, SHA256: p.LocalManifest.SHA256}
	o, err := process.NewOperator(context.Background(), &process.Engine{Graph: s, Model: model}, s, p, "fixture-caller", credentials)
	if err != nil {
		t.Fatal(err)
	}
	return o, s
}

type callerHTTPController struct {
	calls int
	code  string
}

func (c *callerHTTPController) event() (process.TaskEvent, error) {
	c.calls++
	if c.code != "" {
		return process.TaskEvent{}, &process.Error{Code: c.code, Message: "fixture"}
	}
	return process.TaskEvent{TaskResponse: process.TaskResponse{Outcome: "awaiting_input", Model: "fixture", Thinking: completion.NamedThinking("medium")}, TaskID: "logical", Input: &process.CallerInput{InputID: "challenge", Question: "Which unit?", ExpiresAt: time.Now().Add(time.Minute)}}, nil
}
func (c *callerHTTPController) Start(context.Context, process.TaskRequest) (process.TaskEvent, error) {
	return c.event()
}
func (c *callerHTTPController) StartDetached(process.TaskRequest) (process.TaskEvent, error) {
	return c.event()
}
func (c *callerHTTPController) Get(string) (process.TaskEvent, error) { return c.event() }
func (c *callerHTTPController) Input(context.Context, string, process.CallerAnswer) (process.TaskEvent, error) {
	return c.event()
}
func (c *callerHTTPController) Cancel(string) (process.TaskEvent, error) { return c.event() }
func (c *callerHTTPController) Approval(string) (process.ApprovalRequest, error) {
	_, err := c.event()
	return process.ApprovalRequest{ApprovalID: "approval"}, err
}
func (c *callerHTTPController) Decide(string, process.ApprovalDecision) error {
	_, err := c.event()
	return err
}

func TestAskHTTPAuthorityClosedInputAndStatus(t *testing.T) {
	o := callerHTTPFixture(t)
	c := &callerHTTPController{}
	handlers := []http.HandlerFunc{handleTaskRunsWithController(o, c), handleTaskState(o, c), handleTaskInput(o, c), handleTaskCancel(o, c)}
	for _, h := range handlers {
		req := httptest.NewRequest("POST", "/task-runs/logical/input", strings.NewReader("bad JSON"))
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != 401 || c.calls != 0 {
			t.Fatal("unauthenticated continuation reached controller")
		}
	}
	for _, body := range []string{`{"inputId":"challenge","answer":"yes","principal":7}`, `{"inputId":"one","inputId":"two","answer":"yes"}`} {
		req := httptest.NewRequest("POST", "/task-runs/logical/input", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer fixture-caller")
		rec := httptest.NewRecorder()
		handleTaskInput(o, c)(rec, req)
		if rec.Code != 400 || c.calls != 0 {
			t.Fatal("input admitted authority or duplicate key")
		}
	}
	for code, status := range map[string]int{"": 202, "approval_unavailable": 409, "approval_expired": 410, "task_busy": 409, "input_consumed": 409, "continuation_unavailable": 404, "task_expired": 410} {
		c.code = code
		req := httptest.NewRequest("GET", "/task-runs/logical", nil)
		req.Header.Set("Authorization", "Bearer fixture-caller")
		req.SetPathValue("taskId", "logical")
		rec := httptest.NewRecorder()
		handleTaskState(o, c)(rec, req)
		if rec.Code != status {
			t.Fatal("wrong continuation HTTP status", code, rec.Code)
		}
	}
	router := NewHandlerWithRuns(context.Background(), &loop.Turn{}, nil, &process.Engine{Operator: o})
	for _, method := range []string{"GET", "DELETE", "POST"} {
		path := "/task-runs/unavailable"
		if method == "POST" {
			path += "/input"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(`{"inputId":"x","answer":"yes"}`))
		req.Header.Set("Authorization", "Bearer fixture-caller")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 404 {
			t.Fatal("new route failed unavailable-ID boundary", method, rec.Code)
		}
	}
}

func TestApprovalRoutesAcceptOnlyTheApproverCredential(t *testing.T) {
	o := callerHTTPFixtureWith(t, func(p *process.OperatorProfile) {
		p.Catalogue = append(p.Catalogue, process.Tool{Version: 2, Name: "append_note", Description: "Append one note", Builtin: "outbound_record", Schema: process.Schema{Type: "object"}})
		p.Outbound = &process.OutboundProfile{Test: process.OutboundTarget{URL: "https://test.invalid", Isolation: "sink"}, Real: &process.OutboundRealTarget{URL: "https://real.invalid", Purpose: "notes"}}
	}, process.OutboundCredentials{Test: "fixture-test", Real: "fixture-real", Approver: "fixture-approver"})
	c := &callerHTTPController{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /task-runs/{taskId}/approval", handleTaskApproval(o, c))
	mux.HandleFunc("POST /task-runs/{taskId}/approval", handleTaskDecision(o, c))
	mux.HandleFunc("POST /task-runs", handleTaskRunsWithController(o, c))
	mux.HandleFunc("GET /task-runs/{taskId}", handleTaskState(o, c))
	mux.HandleFunc("POST /task-runs/{taskId}/input", handleTaskInput(o, c))
	mux.HandleFunc("DELETE /task-runs/{taskId}", handleTaskCancel(o, c))
	mux.HandleFunc("POST /task-feedback", handleTaskFeedback(o))
	serve := func(method, path, credential, body string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+credential)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}
	for _, method := range []string{"GET", "POST"} {
		for _, credential := range []string{"fixture-caller", "fixture-test", "fixture-real", ""} {
			if code := serve(method, "/task-runs/logical/approval", credential, "bad JSON"); code != 401 || c.calls != 0 {
				t.Fatalf("%s with %q: status=%d calls=%d", method, credential, code, c.calls)
			}
		}
	}
	for _, route := range [][2]string{{"POST", "/task-runs"}, {"GET", "/task-runs/logical"}, {"POST", "/task-runs/logical/input"}, {"DELETE", "/task-runs/logical"}, {"POST", "/task-feedback"}} {
		if code := serve(route[0], route[1], "fixture-approver", "{}"); code != 401 || c.calls != 0 {
			t.Fatalf("approver on %v: status=%d calls=%d", route, code, c.calls)
		}
	}
	for _, body := range []string{`{"approvalId":"a","decision":"approve","by":"me"}`, `{"approvalId":"a","approvalId":"b","decision":"approve"}`} {
		if code := serve("POST", "/task-runs/logical/approval", "fixture-approver", body); code != 400 || c.calls != 0 {
			t.Fatalf("body %s: status=%d calls=%d", body, code, c.calls)
		}
	}
	for code, status := range map[string]int{"": 200, "continuation_unavailable": 404, "approval_unavailable": 409, "approval_expired": 410, "invalid_request": 400} {
		c.code = code
		get := serve("GET", "/task-runs/logical/approval", "fixture-approver", "")
		post := serve("POST", "/task-runs/logical/approval", "fixture-approver", `{"approvalId":"a","decision":"approve"}`)
		if get != status || post != status {
			t.Fatalf("%q: get=%d post=%d want=%d", code, get, post, status)
		}
	}
	router := NewHandlerWithRuns(context.Background(), &loop.Turn{}, nil, &process.Engine{Operator: o})
	for _, method := range []string{"GET", "POST"} {
		req := httptest.NewRequest(method, "/task-runs/unknown/approval", strings.NewReader(`{"approvalId":"a","decision":"approve"}`))
		req.Header.Set("Authorization", "Bearer fixture-approver")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 404 || !strings.Contains(rec.Body.String(), "continuation_unavailable") {
			t.Fatalf("%s on the router: %d %s", method, rec.Code, rec.Body)
		}
	}
}

func TestWriteTaskEventAnswersAwaitingApprovalWith202(t *testing.T) {
	rec := httptest.NewRecorder()
	writeTaskEvent(rec, httptest.NewRequest("GET", "/task-runs/logical", nil), process.TaskEvent{TaskResponse: process.TaskResponse{Outcome: "awaiting_approval"}}, nil)
	if rec.Code != 202 {
		t.Fatal(rec.Code)
	}
}
