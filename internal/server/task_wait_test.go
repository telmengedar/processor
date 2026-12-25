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

type heldModel struct {
	started chan struct{}
	ended   chan error
	release chan struct{}
}

func (m heldModel) Complete(ctx context.Context, _ completion.Request) (completion.Result, error) {
	m.started <- struct{}{}
	select {
	case <-ctx.Done():
		m.ended <- ctx.Err()
		return completion.Result{}, ctx.Err()
	case <-m.release:
		return completion.Result{}, fmt.Errorf("released without a completion")
	}
}

type taskReply struct {
	TaskID  string `json:"taskId"`
	RunID   int64  `json:"runId"`
	Outcome string `json:"outcome"`
	Error   *struct {
		Code string `json:"code"`
	} `json:"error"`
}

type taskWaitEnv struct {
	handler http.Handler
	model   heldModel
	store   *callerHTTPStore
}

func newTaskWaitEnv(t *testing.T, contract int) taskWaitEnv {
	t.Helper()
	model := heldModel{started: make(chan struct{}, 16), ended: make(chan error, 16), release: make(chan struct{})}
	o, store := callerHTTPOperator(t, contract, model, func(*process.OperatorProfile) {}, process.OutboundCredentials{})
	service, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	return taskWaitEnv{handler: NewHandlerWithRuns(service, &loop.Turn{}, nil, &process.Engine{Operator: o}), model: model, store: store}
}

func (e taskWaitEnv) send(method, path, body string) <-chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer fixture-caller")
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		done <- rec
	}()
	return done
}

func awaited[T any](t *testing.T, values <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for " + what)
		panic(what)
	}
}

func taskReplyOf(t *testing.T, rec *httptest.ResponseRecorder) taskReply {
	t.Helper()
	var reply taskReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err, rec.Body)
	}
	return reply
}

const taskBody = `{"task":"Convert value","parameters":{}}`

func TestTaskStartWaitsByDefault(t *testing.T) {
	for _, query := range []string{"", "?wait=true", "?wait=1", "?wait="} {
		t.Run(query, func(t *testing.T) {
			e := newTaskWaitEnv(t, 3)
			replies := e.send("POST", "/task-runs"+query, taskBody)
			awaited(t, e.model.started, "the model call")
			select {
			case rec := <-replies:
				t.Fatal("replied while the task ran", rec.Code, rec.Body)
			case <-time.After(100 * time.Millisecond):
			}
			close(e.model.release)
			rec := awaited(t, replies, "the final reply")
			reply := taskReplyOf(t, rec)
			if rec.Code != 422 || reply.Outcome != "failed" || reply.TaskID == "" || reply.RunID <= 0 || reply.Error == nil {
				t.Fatal("not the final reply", rec.Code, rec.Body)
			}
		})
	}
}

func TestTaskStartWithoutWaitingRepliesWhileTheTaskRuns(t *testing.T) {
	for _, query := range []string{"?wait=false", "?wait=0"} {
		t.Run(query, func(t *testing.T) {
			e := newTaskWaitEnv(t, 3)
			rec := awaited(t, e.send("POST", "/task-runs"+query, taskBody), "the start reply")
			started := taskReplyOf(t, rec)
			if rec.Code != 202 || started.Outcome != "running" || started.TaskID == "" {
				t.Fatal("start reply", rec.Code, rec.Body)
			}
			awaited(t, e.model.started, "the model call")
			rec = awaited(t, e.send("GET", "/task-runs/"+started.TaskID, ""), "the poll")
			polled := taskReplyOf(t, rec)
			if rec.Code != 202 || polled.Outcome != "running" || polled.TaskID != started.TaskID || len(e.model.ended) != 0 {
				t.Fatal("poll of the running task", rec.Code, rec.Body)
			}
		})
	}
}

func TestCallerCancelsARunningTaskByItsStartReply(t *testing.T) {
	e := newTaskWaitEnv(t, 3)
	started := taskReplyOf(t, awaited(t, e.send("POST", "/task-runs?wait=false", taskBody), "the start reply"))
	awaited(t, e.model.started, "the model call")

	rec := awaited(t, e.send("DELETE", "/task-runs/"+started.TaskID, ""), "the cancel reply")
	cancelled := taskReplyOf(t, rec)
	if rec.Code != 422 || cancelled.Outcome != "failed" || cancelled.Error == nil || cancelled.Error.Code != "caller_cancelled" {
		t.Fatal("cancel reply", rec.Code, rec.Body)
	}
	if err := awaited(t, e.model.ended, "the model call to end"); err != context.Canceled {
		t.Fatal("model call ended with", err)
	}

	var final taskReply
	for deadline := time.Now().Add(5 * time.Second); final.RunID == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no receipt")
		}
		final = taskReplyOf(t, awaited(t, e.send("GET", "/task-runs/"+started.TaskID, ""), "the poll"))
	}
	var receipt struct {
		RunID    string `json:"runId"`
		Outcome  string `json:"outcome"`
		Failures []struct {
			Code string `json:"code"`
		} `json:"failures"`
	}
	if err := json.Unmarshal([]byte(e.store.nodes[final.RunID].Content), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.RunID != started.TaskID || receipt.Outcome != "failed" || len(receipt.Failures) != 1 || receipt.Failures[0].Code != "caller_cancelled" {
		t.Fatal("receipt", receipt)
	}

	rec = awaited(t, e.send("POST", "/task-runs?wait=false", taskBody), "the next start")
	if next := taskReplyOf(t, rec); rec.Code != 202 || next.TaskID == "" || next.TaskID == started.TaskID {
		t.Fatal("slot not free", rec.Code, rec.Body)
	}
}

func TestTaskStartRefusesAnInvalidWait(t *testing.T) {
	o := callerHTTPFixture(t)
	for _, tc := range []struct {
		query, credential, body, code string
		status                        int
	}{
		{"?wait=maybe", "fixture-caller", taskBody, "invalid_request", 400},
		{"?wait=maybe", "fixture-caller", "not JSON", "invalid_request", 400},
		{"?wait=maybe", "untrusted", taskBody, "unauthorized", 401},
	} {
		controller := &callerHTTPController{}
		req := httptest.NewRequest("POST", "/task-runs"+tc.query, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+tc.credential)
		rec := httptest.NewRecorder()
		handleTaskRunsWithController(o, controller)(rec, req)
		reply := taskReplyOf(t, rec)
		if rec.Code != tc.status || reply.Error == nil || reply.Error.Code != tc.code || controller.calls != 0 {
			t.Fatal(tc.credential, tc.body, rec.Code, rec.Body, controller.calls)
		}
		if tc.status == 400 && !strings.Contains(rec.Body.String(), "wait must be a boolean") {
			t.Fatal("refused for another reason", rec.Body)
		}
	}
}

func TestTaskStartWithoutWaitingNeedsACallerProfile(t *testing.T) {
	e := newTaskWaitEnv(t, 2)
	nodes := len(e.store.nodes)
	rec := awaited(t, e.send("POST", "/task-runs?wait=false", taskBody), "the refusal")
	reply := taskReplyOf(t, rec)
	if rec.Code != 503 || reply.Error == nil || reply.Error.Code != "caller_unavailable" {
		t.Fatal("refusal", rec.Code, rec.Body)
	}
	if len(e.model.started) != 0 || len(e.store.nodes) != nodes {
		t.Fatal("the operator ran", len(e.model.started), len(e.store.nodes)-nodes)
	}

	close(e.model.release)
	awaited(t, e.send("POST", "/task-runs", taskBody), "the waiting run")
	if len(e.model.started) == 0 {
		t.Fatal("the fixture never reaches the model")
	}
}
