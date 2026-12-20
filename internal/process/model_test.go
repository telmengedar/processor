package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ollama"
	"github.com/telmengedar/processor/internal/openaicompat"
	"github.com/telmengedar/processor/internal/process"
)

func modelBlueprint() process.Blueprint {
	b := thinkingBlueprint()
	for i := range 5 {
		delete(draftBody(&b, fmt.Sprint("j", i)), "thinking")
	}
	return b
}

func TestNativeModelSelectionRoundTripAndInvalidAuthoredFields(t *testing.T) {
	b := modelBlueprint()
	draftBody(&b, "j1")["model"] = "exact:Case"
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var printed process.Blueprint
	if err = json.Unmarshal(raw, &printed); err != nil {
		t.Fatal(err)
	}
	g, p := authored(t, printed)
	snapshot, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"j0", "j1"} {
		raw, err := json.Marshal(snapshot.Steps[p.Members[key]])
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err = json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		want := ""
		if key == "j1" {
			want = `"exact:Case"`
		}
		if string(fields["model"]) != want {
			t.Fatalf("stored %s model=%s", key, fields["model"])
		}
	}
	for _, value := range []any{nil, "", " padded", "padded ", "bad\nname", true, 1, []any{}, map[string]any{}} {
		bad := modelBlueprint()
		draftBody(&bad, "j1")["model"] = value
		target := newGraph()
		_, err := process.Import(context.Background(), target, bad)
		if err == nil || len(target.publications) != 0 || len(target.nodes) != 1 {
			t.Fatalf("invalid authored %v escaped staging: %v", value, err)
		}
	}
	for _, key := range []string{"recall_context", "return_draft"} {
		bad := v2Blueprint(t)
		draftBody(&bad, key)["model"] = "selected"
		target := newGraph()
		if _, err := process.Import(context.Background(), target, bad); err == nil || len(target.publications) != 0 {
			t.Fatalf("model on %s escaped staging", key)
		}
	}
	bad := gangolfChat("knowledge")
	draftBody(&bad, "assess_situation")["model"] = "selected"
	target := newGraph()
	if _, err := process.Import(context.Background(), target, bad); err == nil || len(target.publications) != 0 {
		t.Fatal("v1 authored model escaped staging")
	}
}

func TestNativeModelSelectionPrecedencePreservesWireAndDefaults(t *testing.T) {
	b := modelBlueprint()
	for _, key := range []string{"j1", "j3"} {
		draftBody(&b, key)["model"] = "step"
	}
	g, p := authored(t, b)
	var shows, chats []string
	temperature, topP := .2, .9
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("authentication changed")
		}
		var fields map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
			t.Error(err)
		}
		var model string
		_ = json.Unmarshal(fields["model"], &model)
		if r.URL.Path == "/base/api/show" {
			shows = append(shows, model)
			io.WriteString(w, `{}`)
			return
		}
		if r.URL.Path != "/base/api/chat" || string(fields["options"]) != `{"temperature":0.2,"top_p":0.9}` || string(fields["think"]) != "false" || string(fields["stream"]) != "true" || fields["tools"] != nil {
			t.Errorf("wire settings changed: %s %v", r.URL.Path, fields)
		}
		var messages []completion.Message
		_ = json.Unmarshal(fields["messages"], &messages)
		if len(messages) != 2 || messages[0].Role != "system" || messages[1].Role != "user" || messages[0].Content != fmt.Sprint("task-j", len(chats)%5) {
			t.Errorf("messages changed: %+v", messages)
		}
		chats = append(chats, model)
		io.WriteString(w, `{"message":{"content":"ok"},"done_reason":"stop"}`)
	}))
	defer srv.Close()
	engine := &process.Engine{Graph: g, Model: ollama.NewClient(srv.URL+"/base", "configured", "fixture-key", loop.Sampling{Temperature: &temperature, TopP: &topP}, srv.Client())}
	for _, selected := range []*string{new("run"), nil} {
		result := engine.Run(context.Background(), process.Request{ProcessID: p.ProcessID, Model: selected, Arguments: map[string]any{"message": "message"}})
		if result.Error != nil || len(result.Trace) != 6 || result.Output["reply"] != "done" {
			t.Fatalf("run failed: %+v", result)
		}
		for i, row := range result.Trace {
			if i == 5 {
				if row.Model != "" || row.ModelSource != "" {
					t.Fatal("return acquired model trace")
				}
				continue
			}
			want, source := "configured", "configured"
			if selected != nil {
				want, source = "run", "run"
			}
			if i == 1 || i == 3 {
				want, source = "step", "step"
			}
			if row.Model != want || row.ModelSource != source || row.Provider == nil || row.Provider.Adapter != "ollama" {
				t.Fatalf("trace model changed: %+v", row)
			}
		}
	}
	if !reflect.DeepEqual(shows, []string{"run", "step", "step"}) || !reflect.DeepEqual(chats, []string{"run", "step", "run", "step", "run", "configured", "step", "configured", "step", "configured"}) {
		t.Fatalf("shows=%v chats=%v", shows, chats)
	}
}

func TestNativeModelSelectionRequestValidationAndNullCompatibility(t *testing.T) {
	g, p := authored(t, modelBlueprint())
	calls := 0
	model := modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{Text: "ok"}, nil
	})
	for _, value := range []string{`""`, `" padded"`, `"bad\nname"`, `true`, `1`, `[]`, `{}`} {
		status, result := request(t, g, model, fmt.Sprintf(`{"processId":%d,"arguments":{"message":"message"},"model":%s}`, p.ProcessID, value))
		if status != 400 || result.Error == nil || calls != 0 {
			t.Fatalf("invalid request %s status=%d result=%+v calls=%d", value, status, result, calls)
		}
	}
	status, result := request(t, g, model, fmt.Sprintf(`{"processId":%d,"arguments":{"message":"message"},"model":null}`, p.ProcessID))
	if status != 200 || result.Error != nil || calls != 5 {
		t.Fatalf("null changed omitted behavior: %d %+v calls=%d", status, result, calls)
	}
	result = (&process.Engine{Graph: g, Model: model}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Model: new("invalid\tmodel"), Arguments: map[string]any{"message": "message"}})
	if result.Error == nil || result.Error.Code != "invalid_request" || calls != 5 {
		t.Fatalf("programmatic invalid model accepted: %+v", result)
	}
}

func TestNativeModelSelectionPreflightStopsBeforeActionsAndChat(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       string
	}{
		{"missing", `{"error":"secret-provider-body"}`, 404, "invalid_model"},
		{"unavailable", `secret-provider-body`, 503, "model_unavailable"},
		{"malformed", `no-json`, 200, "model_unavailable"},
		{"array", `[]`, 200, "model_unavailable"},
		{"null", `null`, 200, "model_unavailable"},
		{"oversize", strings.Repeat(" ", 1<<20) + `{}`, 200, "model_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := checkedBlueprint(t)
			draftBody(&b, "repair_response")["model"] = "missing"
			g, p := authored(t, b)
			shows, chats := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/chat" {
					chats++
					t.Error("chat before preflight success")
				}
				shows++
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			status, result := request(t, g, ollama.NewClient(srv.URL, "configured", "", loop.Sampling{}, srv.Client()), fmt.Sprintf(`{"processId":%d,"arguments":{"message":"message","persona":90}}`, p.ProcessID))
			wantStatus := 502
			if tc.want == "invalid_model" {
				wantStatus = 400
			}
			if shows != 1 || chats != 0 || g.recalls != 0 || status != wantStatus || result.Error == nil || result.Error.Code != tc.want || len(result.Trace) != 0 || result.Output != nil || strings.Contains(fmt.Sprint(result), "secret-provider-body") {
				t.Fatalf("preflight boundary failed: status=%d shows=%d chats=%d recalls=%d %+v", status, shows, chats, g.recalls, result)
			}
		})
	}
	b := modelBlueprint()
	g, p := authored(t, b)
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { posts++; t.Error("unsupported adapter reached HTTP") }))
	defer srv.Close()
	status, result := request(t, g, openaicompat.NewClient(srv.URL, "configured", "", loop.Sampling{}, srv.Client()), fmt.Sprintf(`{"processId":%d,"arguments":{"message":"message"},"model":"override"}`, p.ProcessID))
	if status != 400 || result.Error == nil || result.Error.Code != "invalid_model" || posts != 0 || len(result.Trace) != 0 {
		t.Fatalf("unsupported adapter selected: %d %+v", status, result)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result = (&process.Engine{Graph: g, Model: ollama.NewClient(srv.URL, "configured", "", loop.Sampling{}, srv.Client())}).Run(ctx, process.Request{ProcessID: p.ProcessID, Model: new("selected"), Arguments: map[string]any{"message": "message"}})
	if result.Error == nil || result.Error.Code != "process_cancelled" || posts != 0 || len(result.Trace) != 0 {
		t.Fatalf("cancelled preflight escaped: %+v", result)
	}
}

func TestNativeSelectedModelThinkingUsesExactSelectedMetadata(t *testing.T) {
	for _, supported := range []bool{false, true} {
		t.Run(fmt.Sprint(supported), func(t *testing.T) {
			b := modelBlueprint()
			draftBody(&b, "j0")["thinking"] = "medium"
			g, p := authored(t, b)
			var shows []string
			chats := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model string          `json:"model"`
					Think json.RawMessage `json:"think"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.Model != "selected" {
					t.Error("configured-model capability leaked")
				}
				if r.URL.Path == "/api/show" {
					shows = append(shows, body.Model)
					if supported {
						io.WriteString(w, `{"thinking":{"values":[false,"medium"],"default":false}}`)
					} else {
						io.WriteString(w, `{"thinking":{"values":[false],"default":false}}`)
					}
					return
				}
				if chats == 0 && string(body.Think) != `"medium"` || chats > 0 && string(body.Think) != "false" {
					t.Error("thinking selector leaked")
				}
				chats++
				io.WriteString(w, `{"message":{"content":"ok"},"done":true}`)
			}))
			defer srv.Close()
			result := (&process.Engine{Graph: g, Model: ollama.NewClient(srv.URL, "configured", "", loop.Sampling{}, srv.Client())}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Model: new("selected"), Arguments: map[string]any{"message": "message"}})
			if !reflect.DeepEqual(shows, []string{"selected", "selected"}) {
				t.Fatalf("metadata requests=%v", shows)
			}
			if supported {
				if result.Error != nil || chats != 5 {
					t.Fatalf("supported selected model failed: %+v calls=%d", result, chats)
				}
			} else if result.Error == nil || result.Error.Code != "model_unavailable" || chats != 0 || len(result.Trace) != 1 || result.Trace[0].Model != "selected" || result.Trace[0].ModelSource != "run" || result.Trace[0].Provider != nil {
				t.Fatalf("unsupported thinking reached chat: %+v calls=%d", result, chats)
			}
		})
	}
}

func TestNativeModelSelectionRepairUsesOwnModel(t *testing.T) {
	b := checkedBlueprint(t)
	draftBody(&b, "compose_response")["model"] = "compose"
	draftBody(&b, "repair_response")["model"] = "repair"
	g, p := authored(t, b)
	var chats []string
	texts := []string{"assessment", "draft", "repair needed", "repaired", "ACCEPT"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/show" {
			io.WriteString(w, `{}`)
			return
		}
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		chats = append(chats, body.Model)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]any{"content": texts[len(chats)-1]}, "done": true})
	}))
	defer srv.Close()
	result := (&process.Engine{Graph: g, Model: ollama.NewClient(srv.URL, "configured", "", loop.Sampling{}, srv.Client())}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Model: new("run"), Arguments: map[string]any{"message": "message", "persona": 90}})
	if result.Error != nil || !strings.Contains(fmt.Sprint(result.Output), "repaired") || !reflect.DeepEqual(chats, []string{"run", "compose", "run", "repair", "run"}) {
		t.Fatalf("repair selected wrong model: %+v %v", result, chats)
	}
}

func TestNativeModelSelectionConcurrentRequestsKeepConfiguredClient(t *testing.T) {
	g, p := authored(t, modelBlueprint())
	var mu sync.Mutex
	chats := map[string]int{}
	shows := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/api/show" {
			shows[body.Model]++
			io.WriteString(w, `{}`)
			return
		}
		chats[body.Model]++
		io.WriteString(w, `{"message":{"content":"ok"},"done":true}`)
	}))
	defer srv.Close()
	client := ollama.NewClient(srv.URL, "configured", "", loop.Sampling{}, srv.Client())
	engine := &process.Engine{Graph: g, Model: client}
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			var selected *string
			want := "configured"
			if i%3 != 0 {
				want = fmt.Sprint("model-", i%3)
				selected = &want
			}
			result := engine.Run(context.Background(), process.Request{ProcessID: p.ProcessID, Model: selected, Arguments: map[string]any{"message": "message"}})
			if result.Error != nil || len(result.Trace) != 6 {
				t.Errorf("concurrent run failed: %+v", result)
				return
			}
			for _, row := range result.Trace[:5] {
				if row.Model != want {
					t.Errorf("concurrent model leaked: %+v want=%s", row, want)
				}
			}
		})
	}
	wg.Wait()
	if client.ModelID() != "configured" || !reflect.DeepEqual(chats, map[string]int{"configured": 20, "model-1": 20, "model-2": 20}) || !reflect.DeepEqual(shows, map[string]int{"model-1": 4, "model-2": 4}) {
		t.Fatalf("shared client mutated: model=%s chats=%v shows=%v", client.ModelID(), chats, shows)
	}
}

func TestNativeModelSelectionToolRoundUsesCurrentJudgementModel(t *testing.T) {
	b := v2Blueprint(t)
	draftBody(&b, "assess_situation")["model"] = "selection"
	draftBody(&b, "assess_again")["model"] = "continuation"
	g, p := authored(t, b)
	g.nodes[91] = loop.Anchor{ID: 91, Type: "thought", Content: "observed-result"}
	var chats []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/show" {
			io.WriteString(w, `{}`)
			return
		}
		var body struct {
			Model    string            `json:"model"`
			Messages []json.RawMessage `json:"messages"`
			Tools    []json.RawMessage `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		chats = append(chats, body.Model)
		if len(chats) == 1 {
			if len(body.Tools) != 2 {
				t.Error("offered tools changed")
			}
			io.WriteString(w, `{"message":{"tool_calls":[{"id":"tool-call","function":{"name":"read_node","arguments":{"id":91}}}]},"done":true}`)
			return
		}
		if len(chats) == 2 && (len(body.Messages) != 4 || !strings.Contains(string(body.Messages[3]), "observed-result") || !strings.Contains(string(body.Messages[3]), "tool-call")) {
			t.Error("tool round messages changed")
		}
		io.WriteString(w, `{"message":{"content":"ACCEPT"},"done":true}`)
	}))
	defer srv.Close()
	result := (&process.Engine{Graph: g, Model: ollama.NewClient(srv.URL, "configured", "", loop.Sampling{}, srv.Client())}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Model: new("run"), Arguments: map[string]any{"message": "message", "persona": 90}})
	if result.Error != nil || !reflect.DeepEqual(chats, []string{"selection", "continuation", "run", "run"}) {
		t.Fatalf("tool round model selection failed: %+v chats=%v", result, chats)
	}
}

func TestNativeModelSelectionShadowedDefaultAndReturnOnlySkipPreflight(t *testing.T) {
	for _, judgement := range []bool{false, true} {
		b := process.Blueprint{Version: 2, Name: "return only", Entry: "end", Inputs: map[string]process.Declaration{"message": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}, Nodes: []process.DraftNode{{Symbol: "end", Type: "process-step", Name: "end", Body: process.Step{Version: 2, Key: "end", Kind: "return", Output: map[string]any{"reply": "done"}}}}}
		if judgement {
			b = modelBlueprint()
			for i := range 5 {
				draftBody(&b, fmt.Sprint("j", i))["model"] = "step"
			}
		}
		g, p := authored(t, b)
		shows, chats := 0, 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Model != "step" {
				t.Error("shadowed run default looked up")
			}
			if r.URL.Path == "/api/show" {
				shows++
				io.WriteString(w, `{}`)
				return
			}
			chats++
			io.WriteString(w, `{"message":{"content":"ok"},"done":true}`)
		}))
		result := (&process.Engine{Graph: g, Model: ollama.NewClient(srv.URL, "configured", "", loop.Sampling{}, srv.Client())}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Model: new("shadowed"), Arguments: map[string]any{"message": "message"}})
		srv.Close()
		if result.Error != nil || judgement && (shows != 1 || chats != 5) || !judgement && (shows != 0 || chats != 0) {
			t.Fatalf("unused selection was preflighted: %+v shows=%d chats=%d", result, shows, chats)
		}
	}
}

func TestNativeModelSelectionFailedChatHasAttemptTraceWithoutFallback(t *testing.T) {
	g, p := authored(t, modelBlueprint())
	chats := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/show" {
			io.WriteString(w, `{}`)
			return
		}
		chats++
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model != "selected" {
			t.Error("fallback chat attempted")
		}
		w.WriteHeader(500)
		io.WriteString(w, "synthetic-secret-provider-body")
	}))
	defer srv.Close()
	result := (&process.Engine{Graph: g, Model: ollama.NewClient(srv.URL, "configured", "synthetic-secret-key", loop.Sampling{}, srv.Client())}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Model: new("selected"), Arguments: map[string]any{"message": "message"}})
	raw, _ := json.Marshal(result)
	if result.Error == nil || result.Error.Code != "model_unavailable" || chats != 1 || len(result.Trace) != 1 || result.Trace[0].Model != "selected" || result.Trace[0].ModelSource != "run" || result.Trace[0].Provider != nil || result.Trace[0].Outcome != "failed" || strings.Contains(string(raw), "synthetic-secret") {
		t.Fatalf("failed attempt trace wrong: %+v chats=%d", result, chats)
	}
}

func TestNativeModelSelectionRunDefaultSupportsV1WithoutAuthoredOverride(t *testing.T) {
	g, p := authored(t, gangolfChat("knowledge"))
	shows, chats := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model != "selected" {
			t.Error("v1 run default lost")
		}
		if r.URL.Path == "/api/show" {
			shows++
			io.WriteString(w, `{}`)
			return
		}
		chats++
		io.WriteString(w, `{"message":{"content":"reply"},"done":true}`)
	}))
	defer srv.Close()
	result := (&process.Engine{Graph: g, Model: ollama.NewClient(srv.URL, "configured", "", loop.Sampling{}, srv.Client())}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Model: new("selected"), Arguments: map[string]any{"message": "message", "persona": 90}})
	if result.Error != nil || shows != 1 || chats != 2 || result.Output["reply"] != "reply" {
		t.Fatalf("v1 invocation default failed: %+v shows=%d chats=%d", result, shows, chats)
	}
}
