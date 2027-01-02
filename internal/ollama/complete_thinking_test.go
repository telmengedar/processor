package ollama

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

type thinkingTransport func(*http.Request) (*http.Response, error)

func (f thinkingTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type thinkingReadError struct{}

func (thinkingReadError) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func (thinkingReadError) Close() error             { return nil }

func TestOllamaCompleteThinkingTransportFailureBeforeChat(t *testing.T) {
	for _, readFailure := range []bool{false, true} {
		calls := 0
		client := &http.Client{Transport: thinkingTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Path != "/api/show" {
				t.Error("chat after failed metadata")
			}
			if readFailure {
				return &http.Response{StatusCode: 200, Body: thinkingReadError{}, Header: make(http.Header)}, nil
			}
			return nil, errors.New("offline transport failure")
		})}
		_, err := NewClient("http://provider.invalid", "model", "", loop.Sampling{}, client).Complete(context.Background(), completion.Request{Thinking: completion.BoolThinking(true)})
		if err == nil || calls != 1 {
			t.Fatalf("metadata failure err=%v calls=%d", err, calls)
		}
	}
}

func TestComplete_ThinkingCapabilityReadAnswersNonSuccessStatus_NamesTheStatus(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		calls := 0
		client := &http.Client{Transport: thinkingTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Path != "/api/show" {
				t.Error("chat after refused metadata")
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{}`)), Header: make(http.Header)}, nil
		})}
		_, err := NewClient("http://provider.invalid", "model", "", loop.Sampling{}, client).Complete(context.Background(), completion.Request{Thinking: completion.BoolThinking(true)})
		var answered *completion.StatusError
		if !errors.As(err, &answered) || answered.Status != status || calls != 1 {
			t.Fatalf("status %d: err=%v calls=%d", status, err, calls)
		}
	}
}

func TestOllamaCompleteThinkingCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name, descriptor, think string
		selector                completion.Thinking
		fail                    bool
	}{
		{"omitted", `null`, `false`, completion.Thinking{}, false},
		{"off", `{"values":[false,true],"default":true}`, `false`, completion.BoolThinking(false), false},
		{"on default off", `{"values":[false,true],"default":false}`, `true`, completion.BoolThinking(true), false},
		{"medium", `{"values":[false,"low","medium","xhigh"],"default":"medium"}`, `"medium"`, completion.NamedThinking("medium"), false},
		{"xhigh", `{"values":[false,"medium","xhigh"],"default":"medium"}`, `"xhigh"`, completion.NamedThinking("xhigh"), false},
		{"provider-specific name", `{"values":[false,"budgeted"],"default":"budgeted"}`, `"budgeted"`, completion.NamedThinking("budgeted"), false},
		{"provider-specific case mismatch", `{"values":[false,"budgeted"],"default":"budgeted"}`, ``, completion.NamedThinking("Budgeted"), true},
		{"unadvertised on", `{"values":[false,"medium"],"default":"medium"}`, ``, completion.BoolThinking(true), true},
		{"unadvertised high", `{"values":[false,"medium"],"default":"medium"}`, ``, completion.NamedThinking("high"), true},
		{"string false", `{"values":[false,true],"default":true}`, ``, completion.NamedThinking("false"), true},
		{"unadvertised off", `{"values":["low","high"],"default":"high"}`, ``, completion.BoolThinking(false), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			var chat map[string]json.RawMessage
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fake-key" {
					t.Error("method/auth changed")
				}
				if r.URL.Path == "/base/api/show" {
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, map[string]any{"model": "configured-model"}) {
						t.Errorf("show payload: %v %v", body, err)
					}
					fmt.Fprintf(w, `{"thinking":%s,"unrelated":"ignored"}`, tc.descriptor)
					return
				}
				if r.URL.Path != "/base/api/chat" {
					t.Error("wrong configured endpoint")
				}
				if err := json.NewDecoder(r.Body).Decode(&chat); err != nil {
					t.Error(err)
				}
				io.WriteString(w, `{"message":{"content":"ok"},"done_reason":"stop"}`)
			}))
			defer srv.Close()
			messages := []completion.Message{{Role: "system", Content: "task"}, {Role: "user", Content: "values"}}
			c := NewClient(srv.URL+"/base", "configured-model", "fake-key", loop.Sampling{Temperature: floatPtr(.2)}, srv.Client())
			result, err := c.Complete(context.Background(), completion.Request{Messages: messages, Thinking: tc.selector, MaxTokens: 42})
			if tc.fail {
				if err == nil || !reflect.DeepEqual(paths, []string{"/base/api/show"}) || chat != nil {
					t.Fatalf("failure boundary err=%v paths=%v chat=%v", err, paths, chat)
				}
				return
			}
			wantPaths := []string{"/base/api/show", "/base/api/chat"}
			if tc.selector.IsZero() {
				wantPaths = wantPaths[1:]
			}
			if err != nil || result.Text != "ok" || !reflect.DeepEqual(paths, wantPaths) {
				t.Fatalf("completion err=%v result=%+v paths=%v", err, result, paths)
			}
			reported, marshalErr := json.Marshal(result.Thinking)
			if marshalErr != nil || result.Thinking.IsZero() || string(reported) != tc.think {
				t.Fatalf("reported thinking %s differs from wire %s: %v", reported, tc.think, marshalErr)
			}
			wantMessages, _ := json.Marshal(messages)
			if string(chat["think"]) != tc.think || string(chat["model"]) != `"configured-model"` || string(chat["stream"]) != "true" || string(chat["messages"]) != string(wantMessages) || string(chat["options"]) != `{"num_predict":42,"temperature":0.2}` || chat["tools"] != nil {
				t.Fatalf("wire changed: %v", chat)
			}
		})
	}
}

func TestOllamaCompleteThinkingFailureBeforeChat(t *testing.T) {
	for _, body := range []string{`{}`, `{"thinking":null}`, `{"thinking":[]}`, `{"thinking":{}}`, `{"thinking":{"values":[],"default":false}}`, `{"thinking":{"values":[false,false],"default":false}}`, `{"thinking":{"values":[false,7],"default":false}}`, `{"thinking":{"values":[false,null],"default":false}}`, `{"thinking":{"values":[false],"default":true}}`, `{"thinking":{"values":[false],"default":null}}`, `{"thinking":{"values":[false," medium"],"default":false}}`, `broken`, strings.Repeat("x", (1<<20)+1)} {
		t.Run(fmt.Sprint(len(body))+body[:min(30, len(body))], func(t *testing.T) {
			show, chat := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/show" {
					show++
					io.WriteString(w, body)
				} else {
					chat++
					io.WriteString(w, `{}`)
				}
			}))
			defer srv.Close()
			_, err := NewClient(srv.URL, "model", "", loop.Sampling{}, srv.Client()).Complete(context.Background(), completion.Request{Thinking: completion.BoolThinking(false)})
			if err == nil || show != 1 || chat != 0 {
				t.Fatalf("err=%v show=%d chat=%d", err, show, chat)
			}
		})
	}
	for _, status := range []int{404, 500} {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(status) }))
		_, err := NewClient(srv.URL, "model", "", loop.Sampling{}, srv.Client()).Complete(context.Background(), completion.Request{Thinking: completion.BoolThinking(true)})
		srv.Close()
		if err == nil || calls != 1 {
			t.Fatalf("status=%d calls=%d err=%v", status, calls, err)
		}
	}
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewClient(srv.URL, "model", "", loop.Sampling{}, srv.Client()).Complete(ctx, completion.Request{Thinking: completion.BoolThinking(true)})
	if err == nil || calls != 0 {
		t.Fatalf("cancelled call err=%v calls=%d", err, calls)
	}
	_, err = NewClient(srv.URL, "model", "", loop.Sampling{}, srv.Client()).Complete(context.Background(), completion.Request{Thinking: completion.NamedThinking(" bad ")})
	if err == nil || calls != 0 {
		t.Fatalf("invalid constructed selector err=%v calls=%d", err, calls)
	}
}

func TestSelectModelInvalidIdentifierStopsBeforeHTTP(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; t.Error("invalid model reached metadata") }))
	defer server.Close()
	client := NewClient(server.URL, "configured", "", loop.Sampling{}, server.Client())
	for _, name := range []string{"", " padded", "bad\nname"} {
		selected, err := client.SelectModel(context.Background(), name)
		if err == nil || selected != nil || calls != 0 || client.ModelID() != "configured" {
			t.Fatalf("invalid identifier selected: %q err=%v", name, err)
		}
	}
}
