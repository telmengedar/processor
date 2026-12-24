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
	s := &callerHTTPStore{nodes: map[int64]process.RegistryNode{}}
	for i := 0; i < 5; i++ {
		_, _ = s.CreateTaskNode(context.Background(), "project", "root", 0, 0)
	}
	p := process.OperatorProfile{Realm: "fixture", PrincipalID: 7, DefinitionRoot: 1, RegistryRoot: 2, ControlRoot: 3, DocumentationRoot: 4, DataRoots: []int64{5}, Model: "fixture", Thinking: completion.NamedThinking("medium"), Catalogue: []process.Tool{process.AskTool()}}
	for i, b := range []process.Blueprint{blueprintFixture(t, "operator-ask"), blueprintFixture(t, "generator-ask")} {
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
	tools, _ := json.Marshal(p.Catalogue)
	manifest := process.HandbookManifest{ContractVersion: 3, Implementation: "fixture", Sources: []process.ArtifactOrigin{{Authority: "fixture", ID: 1, SHA256: process.Hash("fixture")}}}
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
	o, err := process.NewOperator(context.Background(), &process.Engine{Graph: s, Model: callerHTTPModel{}}, s, p, "fixture-caller", "")
	if err != nil {
		t.Fatal(err)
	}
	return o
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
func (c *callerHTTPController) Get(string) (process.TaskEvent, error) { return c.event() }
func (c *callerHTTPController) Input(context.Context, string, process.CallerAnswer) (process.TaskEvent, error) {
	return c.event()
}
func (c *callerHTTPController) Cancel(string) (process.TaskEvent, error) { return c.event() }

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
	for code, status := range map[string]int{"": 202, "task_busy": 409, "input_consumed": 409, "continuation_unavailable": 404, "task_expired": 410} {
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
