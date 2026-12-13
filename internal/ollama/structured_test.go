package ollama

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func TestExplicitSelectCarrierProviderWire(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"],"additionalProperties":false}`)
	messages := []completion.Message{{Role: "system", Content: "unchanged system"}, {Role: "user", Content: "unchanged user"}}
	temp, top, penalty := .2, .8, .1
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid request")
		}
		if r.URL.Path != "/api/chat" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("route/auth changed")
		}
		var sentMessages []completion.Message
		json.Unmarshal(body["messages"], &sentMessages)
		if !reflect.DeepEqual(sentMessages, messages) || string(body["model"]) != `"q4"` || string(body["stream"]) != "false" || string(body["think"]) != "false" || string(body["options"]) != `{"num_ctx":65536,"num_predict":123,"temperature":0.2,"top_p":0.8,"frequency_penalty":0.1}` {
			t.Error("request preservation failed")
		}
		if calls == 1 {
			if string(body["format"]) != string(schema) || body["tools"] != nil || body["tool_choice"] != nil {
				t.Error("wrong constrained carrier")
			}
			io.WriteString(w, `{"done":true,"done_reason":"stop","message":{"role":"assistant","content":"{\"value\":\"accepted\"}"},"prompt_eval_count":3,"eval_count":4}`)
		} else {
			if body["format"] != nil || body["tools"] == nil {
				t.Error("schema leaked")
			}
			io.WriteString(w, `{"message":{"content":"{\"value\":\"ordinary\"}"}}`)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "q4", "fixture-key", loop.Sampling{TopP: &top}, srv.Client())
	c.contextTokens = map[string]int{"q4": 65536}
	req := completion.Request{Messages: messages, Tools: []completion.Tool{{Name: "selected", Parameters: schema}}, ResponseSchema: schema, MaxTokens: 123, Temperature: &temp, FrequencyPenalty: &penalty}
	result, err := c.Complete(context.Background(), req)
	if err != nil || string(result.Structured) != `{"value":"accepted"}` || result.Text != "" || len(result.Calls) != 0 || result.Usage == nil || result.Usage.InTokens != 3 || result.Usage.OutTokens != 4 {
		t.Fatalf("structured result=%+v err=%v", result, err)
	}
	req.ResponseSchema = nil
	ordinary, err := c.Complete(context.Background(), req)
	if err != nil || ordinary.Structured != nil || ordinary.Text != `{"value":"ordinary"}` || calls != 2 {
		t.Fatalf("ordinary result=%+v err=%v calls%d", ordinary, err, calls)
	}
}

func TestExplicitSelectCarrierProviderEnvelope(t *testing.T) {
	valid := `{"done":true,"done_reason":"stop","message":{"role":"assistant","content":"{}"}}`
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"valid", valid, 200, nil},
		{"missingDone", `{"message":{"role":"assistant","content":"{}"}}`, 200, completion.ErrInvalidStructuredResponse},
		{"notDone", `{"done":false,"message":{"role":"assistant","content":"{}"}}`, 200, completion.ErrInvalidStructuredResponse},
		{"wrongDone", `{"done":"true","message":{"role":"assistant","content":"{}"}}`, 200, completion.ErrInvalidStructuredResponse},
		{"wrongRole", strings.Replace(valid, "assistant", "user", 1), 200, completion.ErrInvalidStructuredResponse},
		{"contentObject", strings.Replace(valid, `"content":"{}"`, `"content":{}`, 1), 200, completion.ErrInvalidStructuredResponse},
		{"nullContent", strings.Replace(valid, `"content":"{}"`, `"content":null`, 1), 200, completion.ErrInvalidStructuredResponse},
		{"missingContent", `{"done":true,"message":{"role":"assistant"}}`, 200, completion.ErrInvalidStructuredResponse},
		{"toolCall", `{"done":true,"message":{"role":"assistant","content":"{}","tool_calls":[{}]}}`, 200, completion.ErrInvalidStructuredResponse},
		{"length", strings.Replace(valid, "stop", "length", 1), 200, completion.ErrInvalidStructuredResponse},
		{"duplicateEnvelope", strings.Replace(valid, `"done":true`, `"done":false,"done":true`, 1), 200, completion.ErrInvalidStructuredResponse},
		{"duplicateContent", strings.Replace(valid, `"content":"{}"`, `"content":"private-value","content":"{}"`, 1), 200, completion.ErrInvalidStructuredResponse},
		{"trailing", valid + " {}", 200, completion.ErrInvalidStructuredResponse},
		{"partial", `{"private-value":`, 200, completion.ErrInvalidStructuredResponse},
		{"utf8", string([]byte{'{', '"', 255, '"', ':', '0', '}'}), 200, completion.ErrInvalidStructuredResponse},
		{"providerError", `{"error":"private-value"}`, 200, nil},
		{"status", "private-value", 400, nil},
		{"oversize", strings.Repeat("x", (1<<20)+1), 200, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body map[string]json.RawMessage
				json.NewDecoder(r.Body).Decode(&body)
				if body["format"] == nil || body["tools"] != nil {
					t.Error("not constrained request")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			result, err := NewClient(srv.URL, "q4", "", loop.Sampling{}, srv.Client()).Complete(context.Background(), completion.Request{ResponseSchema: json.RawMessage(`{"type":"object"}`)})
			if calls != 1 {
				t.Fatalf("hidden requests%d", calls)
			}
			if tc.name == "valid" {
				if err != nil || string(result.Structured) != "{}" {
					t.Fatalf("valid rejected %v", err)
				}
				return
			}
			if err == nil || strings.Contains(err.Error(), "private-value") {
				t.Fatalf("failure/private leak %v", err)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("wrong boundary %v", err)
			}
			if tc.want == nil && errors.Is(err, completion.ErrInvalidStructuredResponse) {
				t.Fatalf("provider failure changed to validation: %v", err)
			}
		})
	}
}

func TestExplicitSelectCarrierKnownCloud(t *testing.T) {
	for _, tc := range []struct {
		name, base, metadata, remote string
		unsupported                  bool
	}{
		{"configured", "https://ollama.com/api", "", "", true},
		{"configuredCasePort", "https://OLLAMA.COM:443/api", "", "", true},
		{"selectedMetadata", "", `{"remote_host":"https://ollama.com:443","remote_model":"model"}`, "", true},
		{"returnedRemote", "", "", "https://ollama.com", true},
		{"genericRemote", "", `{"remote_host":"https://other.invalid"}`, "https://other.invalid", false},
		{"substringNotCloud", "", `{"remote_host":"https://ollama.com.example.invalid"}`, "https://ollama.com.example.invalid", false},
		{"noMetadata", "", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chats, shows := 0, 0
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/show" {
					shows++
					io.WriteString(w, tc.metadata)
					return
				}
				chats++
				json.NewEncoder(w).Encode(map[string]any{"done": true, "done_reason": "stop", "remote_host": tc.remote, "message": map[string]any{"role": "assistant", "content": "{}"}})
			})
			client := &http.Client{Transport: thinkingTransport(func(r *http.Request) (*http.Response, error) {
				recorder := httptest.NewRecorder()
				handler.ServeHTTP(recorder, r)
				return recorder.Result(), nil
			})}
			base := "http://fixture.invalid"
			if tc.base != "" {
				base = tc.base
			}
			configured := NewClient(base, "q3", "", loop.Sampling{}, client)
			var model completion.Model = configured
			if tc.metadata != "" {
				selected, err := configured.SelectModel(context.Background(), "q4")
				if err != nil {
					t.Fatal(err)
				}
				model = selected
			}
			result, err := model.Complete(context.Background(), completion.Request{ResponseSchema: json.RawMessage(`{"type":"object"}`)})
			if tc.unsupported {
				if !errors.Is(err, completion.ErrUnsupportedResponseSchema) || result.Structured != nil {
					t.Fatalf("known cloud not refused: %+v %v", result, err)
				}
			} else if err != nil || string(result.Structured) != "{}" {
				t.Fatalf("generic remote treated as cloud: %v", err)
			}
			wantChats := 1
			if tc.base != "" || tc.name == "selectedMetadata" {
				wantChats = 0
			}
			if chats != wantChats || shows > 1 {
				t.Fatalf("unexpected probes/chats %d/%d", shows, chats)
			}
			{
				ordinary, err := model.Complete(context.Background(), completion.Request{})
				if err != nil || ordinary.Text != "{}" || ordinary.Structured != nil {
					t.Fatalf("ordinary cloud path changed: %+v %v", ordinary, err)
				}
			}
		})
	}
}

func TestExplicitSelectCarrierOrdinaryRemoteMetadataUnchanged(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		io.WriteString(w, `{"remote_host":{"private":"value"},"message":{"content":"ordinary"}}`)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "q3", "", loop.Sampling{}, srv.Client())
	ordinary, err := c.Complete(context.Background(), completion.Request{})
	if err != nil || ordinary.Text != "ordinary" || ordinary.Structured != nil {
		t.Fatalf("ordinary unknown field tightened: %+v %v", ordinary, err)
	}
	_, err = c.Complete(context.Background(), completion.Request{ResponseSchema: json.RawMessage(`{"type":"object"}`)})
	if !errors.Is(err, completion.ErrInvalidStructuredResponse) || calls != 2 {
		t.Fatalf("declared envelope not checked: %v calls%d", err, calls)
	}
}

func TestExplicitSelectCarrierAmbiguousEnvelope(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"done", `{"done":false,"Done":true,"message":{"role":"assistant","content":"{}"}}`},
		{"role", `{"done":true,"message":{"role":"user","Role":"assistant","content":"{}"}}`},
		{"content", `{"done":true,"message":{"role":"assistant","content":"private-sentinel","Content":"{}"}}`},
		{"message", `{"done":true,"message":{"role":"user","content":"private-sentinel"},"Message":{"role":"assistant","content":"{}"}}`},
		{"error", `{"done":true,"error":"private-sentinel","Error":"","message":{"role":"assistant","content":"{}"}}`},
		{"doneReason", `{"done":true,"done_reason":"length","Done_Reason":"stop","message":{"role":"assistant","content":"{}"}}`},
		{"remoteHost", `{"done":true,"remote_host":"https://ollama.com","Remote_Host":"","message":{"role":"assistant","content":"{}"}}`},
		{"toolCalls", `{"done":true,"message":{"role":"assistant","content":"{}","tool_calls":[{}],"Tool_Calls":[]}}`},

		{"doneReversed", `{"Done":false,"done":true,"message":{"role":"assistant","content":"{}"}}`},
		{"roleReversed", `{"done":true,"message":{"Role":"user","role":"assistant","content":"{}"}}`},
		{"contentReversed", `{"done":true,"message":{"Content":"private-sentinel","content":"{}","role":"assistant"}}`},
		{"messageReversed", `{"done":true,"Message":{"role":"user","content":"private-sentinel"},"message":{"role":"assistant","content":"{}"}}`},
		{"errorReversed", `{"done":true,"Error":"private-sentinel","error":"","message":{"role":"assistant","content":"{}"}}`},
		{"reasonReversed", `{"done":true,"Done_Reason":"length","done_reason":"stop","message":{"role":"assistant","content":"{}"}}`},
		{"remoteReversed", `{"done":true,"Remote_Host":"https://ollama.com","remote_host":"","message":{"role":"assistant","content":"{}"}}`},
		{"callsReversed", `{"done":true,"message":{"role":"assistant","content":"{}","Tool_Calls":[{}],"tool_calls":[]}}`},
		{"doneAliasOnly", `{"Done":true,"message":{"role":"assistant","content":"{}"}}`},
		{"messageAliasOnly", `{"done":true,"MESSAGE":{"role":"assistant","content":"{}"}}`},
		{"roleAliasOnly", `{"done":true,"message":{"ROLE":"assistant","content":"{}"}}`},
		{"contentAliasOnly", `{"done":true,"message":{"role":"assistant","CONTENT":"{}"}}`},
		{"errorAliasOnly", `{"done":true,"ERROR":"","message":{"role":"assistant","content":"{}"}}`},
		{"reasonAliasOnly", `{"done":true,"DONE_REASON":"stop","message":{"role":"assistant","content":"{}"}}`},
		{"remoteAliasOnly", `{"done":true,"REMOTE_HOST":"","message":{"role":"assistant","content":"{}"}}`},
		{"callsAliasOnly", `{"done":true,"message":{"role":"assistant","content":"{}","TOOL_CALLS":[]}}`},
		{"nullError", `{"done":true,"error":null,"message":{"role":"assistant","content":"{}"}}`},
		{"nullReason", `{"done":true,"done_reason":null,"message":{"role":"assistant","content":"{}"}}`},
		{"nullRemote", `{"done":true,"remote_host":null,"message":{"role":"assistant","content":"{}"}}`},
		{"nullCalls", `{"done":true,"message":{"role":"assistant","content":"{}","tool_calls":null}}`},
		{"wrongError", `{"done":true,"error":false,"message":{"role":"assistant","content":"{}"}}`},
		{"wrongReason", `{"done":true,"done_reason":[],"message":{"role":"assistant","content":"{}"}}`},
		{"wrongRemote", `{"done":true,"remote_host":{},"message":{"role":"assistant","content":"{}"}}`},
		{"wrongCalls", `{"done":true,"message":{"role":"assistant","content":"{}","tool_calls":{}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := structuredContent([]byte(tc.raw))
			if !errors.Is(err, completion.ErrInvalidStructuredResponse) || got != nil {
				t.Fatalf("ambiguous or wrong-type envelope accepted: error=%v", err)
			}
			if strings.Contains(err.Error(), "private-sentinel") {
				t.Fatal("private value leaked")
			}
		})
	}
}

func TestExplicitSelectCarrierCanonicalEnvelope(t *testing.T) {
	for _, raw := range []string{
		`{"done":true,"message":{"role":"assistant","content":"{}"}}`,
		` { "done" : true, "error" : "", "done_reason" : "stop", "remote_host" : "", "message" : { "role" : "assistant", "content" : "{}", "tool_calls" : [] } } `,
		`{"done":true,"provider_metric":1,"message":{"role":"assistant","content":"{}","other_metric":"unchanged"}}`,
	} {
		got, err := structuredContent([]byte(raw))
		if err != nil || string(got) != "{}" {
			t.Fatalf("canonical envelope rejected: %v", err)
		}
	}
}

func TestExplicitSelectCarrierOrdinaryAliasesUnchanged(t *testing.T) {
	for _, raw := range []string{
		`{"done":false,"Done":true,"message":{"role":"assistant","content":"{}"}}`,
		`{"done":true,"message":{"role":"user","Role":"assistant","content":"{}"}}`,
		`{"done":true,"message":{"role":"assistant","content":"private-sentinel","Content":"{}"}}`,
	} {
		calls := 0
		client := &http.Client{Transport: thinkingTransport(func(*http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(raw)), Header: make(http.Header)}, nil
		})}
		result, err := NewClient("http://fixture.invalid", "q4", "", loop.Sampling{}, client).Complete(context.Background(), completion.Request{})
		if err != nil || result.Text != "{}" || result.Structured != nil || calls != 1 {
			t.Fatalf("ordinary alias behavior changed: err=%v calls=%d", err, calls)
		}
	}
}
