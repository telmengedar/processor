package process_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ollama"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

const (
	unreadableText    = "expected element type <function> but have <parameter>"
	unreadableMessage = "the model server could not read the model's tool call"
)

type chatServer struct {
	client   *ollama.Client
	mu       sync.Mutex
	requests [][]byte
}

func newChatServer(t *testing.T, replies ...http.HandlerFunc) *chatServer {
	t.Helper()
	s := &chatServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.requests = append(s.requests, body)
		n := len(s.requests)
		s.mu.Unlock()
		replies[min(n, len(replies))-1](w, r)
	}))
	t.Cleanup(srv.Close)
	s.client = ollama.NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()).WithSilenceBound(200 * time.Millisecond)
	return s
}

func (s *chatServer) sent() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func wireReply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func unreadable500(text string) http.HandlerFunc {
	return wireReply(http.StatusInternalServerError, `{"error":"`+text+`"}`)
}

func unreadableInStream(text string) http.HandlerFunc {
	return wireReply(http.StatusOK, `{"message":{"content":"partial"}}`+"\n"+`{"error":"`+text+`"}`+"\n")
}

var goodReply = wireReply(http.StatusOK, `{"message":{"content":"answer"},"done_reason":"stop"}`)

func twoStepBlueprint() process.Blueprint {
	return samplingBlueprint([]samplingStep{{temperature: 0.0}})
}

func outcomes(attempts []process.Attempt) []string {
	result := []string{}
	for _, a := range attempts {
		result = append(result, a.Outcome)
	}
	return result
}

func TestUnavailableModelIsCalledOnce(t *testing.T) {
	t.Parallel()
	const silent = "the endpoint was silent: nothing was received for 200ms, the longest silence allowed"
	for _, tc := range []struct {
		name    string
		reply   http.HandlerFunc
		message string
	}{
		{"runner stopped", wireReply(500, `{"error":"model runner has unexpectedly stopped"}`), "step completion failed: model server answered status 500"},
		{"runner error in the stream", wireReply(200, `{"error":"an error was encountered while running the model"}`), "step completion failed"},
		{"crash text quoting a beginning", wireReply(500, `{"error":"model runner has unexpectedly stopped: `+unreadableText+`"}`), "step completion failed: model server answered status 500"},
		{"500 without JSON", wireReply(500, unreadableText), "step completion failed: model server answered status 500"},
		{"503 with a matching text", wireReply(503, `{"error":"`+unreadableText+`"}`), "step completion failed: model server answered status 503"},
		{"bare EOF", wireReply(200, `{"error":"EOF"}`), "step completion failed"},
		{"incomplete stream", wireReply(200, `{"message":{"content":"partial"}}`), "step completion failed"},
		{"broken connection", func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.(*net.TCPConn).SetLinger(0)
				_ = conn.Close()
			}
		}, "step completion failed"},
		{"silence", func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}, silent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := newChatServer(t, tc.reply)
			status, _, r := serve(t, server.client)
			if len(server.sent()) != 1 {
				t.Fatalf("requests = %d, response=%+v", len(server.sent()), r)
			}
			if status != http.StatusBadGateway || r.Error == nil || r.Error.Code != "model_unavailable" || r.Error.Message != tc.message {
				t.Fatalf("status=%d error=%+v", status, r.Error)
			}
		})
	}
}

func TestUnreadableReplyIsRepeatedOnce(t *testing.T) {
	t.Parallel()
	for name, broken := range map[string]http.HandlerFunc{
		"status 500":   unreadable500(unreadableText),
		"stream entry": unreadableInStream("XML syntax error on line 2: unexpected EOF"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := newChatServer(t, broken, goodReply)
			r := runRetry(t, twoStepBlueprint(), server.client)
			sent := server.sent()
			if r.Error != nil || r.Status != "completed" || len(sent) != 2 {
				t.Fatalf("requests=%d response=%+v", len(sent), r)
			}
			if !bytes.Equal(sent[0], sent[1]) {
				t.Fatalf("the repeat changed the request:\n%s\n%s", sent[0], sent[1])
			}
			if got := outcomes(r.Trace[0].Attempts); !slices.Equal(got, []string{"invalid_decision", "completed"}) {
				t.Fatalf("attempts = %v", got)
			}
		})
	}
	t.Run("each step visit has its own repeat", func(t *testing.T) {
		t.Parallel()
		g, _ := authored(t, gangolfChat("knowledge"))
		calls := 0
		m := modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
			calls++
			switch calls {
			case 1, 3:
				return completion.Result{}, completion.ErrModelReplyUnreadable
			case 2:
				return completion.Result{Calls: []completion.Call{{ID: "c1", Name: "read_node", Arguments: json.RawMessage(`{"id":90}`)}}, FinishReason: "tool_calls"}, nil
			}
			return completion.Result{Text: "answer", FinishReason: "stop"}, nil
		})
		status, r := request(t, g, m, `{"process":"Gangolf Chat","arguments":{"message":"hello","persona":90}}`)
		if status != http.StatusOK || r.Status != "completed" || calls != 5 {
			t.Fatalf("status=%d calls=%d response=%+v", status, calls, r)
		}
		repeated := []string{}
		for _, entry := range r.Trace {
			if len(entry.Attempts) > 0 {
				repeated = append(repeated, entry.Key)
			}
		}
		if !slices.Equal(repeated, []string{"assess_situation", "assess_situation"}) {
			t.Fatalf("repeated visits = %v", repeated)
		}
	})
}

func TestTwoUnreadableRepliesEndAsInvalidDecision(t *testing.T) {
	t.Parallel()
	const marker = "SERVER-TEXT-MARKER-7b2e"
	for name, broken := range map[string]http.HandlerFunc{
		"status 500":   unreadable500(unreadableText + " " + marker),
		"stream entry": unreadableInStream(unreadableText + " " + marker),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := newChatServer(t, broken)
			status, body, r := serve(t, server.client)
			if len(server.sent()) != 2 {
				t.Fatalf("requests = %d, response=%+v", len(server.sent()), r)
			}
			if status != http.StatusUnprocessableEntity || r.Error == nil || r.Error.Code != "invalid_decision" || r.Error.Message != unreadableMessage {
				t.Fatalf("status=%d error=%+v", status, r.Error)
			}
			last := r.Trace[len(r.Trace)-1]
			if got := outcomes(last.Attempts); !slices.Equal(got, []string{"invalid_decision", "invalid_decision"}) {
				t.Fatalf("attempts = %v", got)
			}
			store := &recordStore{}
			var logs bytes.Buffer
			runs := workflow.NewRuns(store, 1, slog.New(slog.NewTextHandler(&logs, nil)))
			runs.Record(workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaWorkflow, Request: process.Request{Arguments: map[string]any{"message": "hello"}}, Response: r})
			runs.Close(context.Background())
			if len(store.writes) != 1 {
				t.Fatalf("scenario broken: %d records written", len(store.writes))
			}
			for surface, text := range map[string]string{"response": string(body), "run record": string(store.writes[0].Content), "log": logs.String()} {
				if strings.Contains(text, marker) {
					t.Errorf("server text reached the %s: %s", surface, text)
				}
			}
		})
	}
}

func TestUnreadableThenUnavailableKeepsTheOutage(t *testing.T) {
	t.Parallel()
	server := newChatServer(t, unreadable500(unreadableText), wireReply(http.StatusServiceUnavailable, `{"error":"overloaded"}`), goodReply)
	status, _, r := serve(t, server.client)
	if len(server.sent()) != 2 {
		t.Fatalf("requests = %d, response=%+v", len(server.sent()), r)
	}
	if status != http.StatusBadGateway || r.Error == nil || r.Error.Code != "model_unavailable" || r.Error.Message != "step completion failed: model server answered status 503" {
		t.Fatalf("status=%d error=%+v", status, r.Error)
	}
	if got := outcomes(r.Trace[len(r.Trace)-1].Attempts); !slices.Equal(got, []string{"invalid_decision", "model_unavailable"}) {
		t.Fatalf("attempts = %v", got)
	}
}

func TestUnreadableRepeatIsSeparateFromNoAnswerRetry(t *testing.T) {
	t.Parallel()
	const (
		unread = "unreadable"
		empty  = "empty"
		good   = "good"
	)
	for _, tc := range []struct {
		name         string
		replies      []string
		temperatures []float64
		attempts     []string
		code         string
	}{
		{"authored attempt survives the repeat", []string{unread, empty, good}, []float64{0, 0, 0.3}, []string{"invalid_decision", "no_answer", "completed"}, ""},
		{"a retry call is repeated with its own settings", []string{empty, unread, good}, []float64{0, 0.3, 0.3}, []string{"no_answer", "invalid_decision", "completed"}, ""},
		{"the repeat does not add authored attempts", []string{unread, empty, empty, good}, []float64{0, 0, 0.3}, []string{"invalid_decision", "no_answer", "no_answer"}, "no_answer"},
		{"a second unreadable reply ends the step", []string{unread, empty, unread, good}, []float64{0, 0, 0.3}, []string{"invalid_decision", "no_answer", "invalid_decision"}, "invalid_decision"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			temperatures := []float64{}
			m := modelFunc(func(_ context.Context, in completion.Request) (completion.Result, error) {
				temperatures = append(temperatures, *in.Temperature)
				switch tc.replies[len(temperatures)-1] {
				case unread:
					return completion.Result{}, completion.ErrModelReplyUnreadable
				case empty:
					return completion.Result{FinishReason: "stop"}, nil
				}
				return completion.Result{Text: "answer", FinishReason: "stop"}, nil
			})
			r := runRetry(t, retryBlueprint(map[string]any{"attempts": 1, "temperature": 0.3}), m)
			if !slices.Equal(temperatures, tc.temperatures) {
				t.Fatalf("temperatures = %v", temperatures)
			}
			if got := outcomes(r.Trace[0].Attempts); !slices.Equal(got, tc.attempts) {
				t.Fatalf("attempts = %v", got)
			}
			if (tc.code == "") != (r.Error == nil) || r.Error != nil && r.Error.Code != tc.code {
				t.Fatalf("response=%+v", r)
			}
		})
	}
}
