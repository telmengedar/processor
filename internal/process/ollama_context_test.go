package process_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ports"
	"github.com/telmengedar/processor/internal/process"
)

func contextConfiguredModel(t *testing.T, url, counts string) completion.Model {
	t.Helper()
	for key, value := range map[string]string{
		"PROCESSOR_MODEL_PROTOCOL": "ollama", "PROCESSOR_MODEL_URL": url,
		"PROCESSOR_MODEL_ID": "configured", "PROCESSOR_MODEL_KEY": "fixture-key",
		"PROCESSOR_MODEL_TEMPERATURE": "0.2", "PROCESSOR_MODEL_TOP_P": "0.9",
		"PROCESSOR_OLLAMA_CONTEXT_TOKENS": counts,
	} {
		t.Setenv(key, value)
	}
	cfg, err := boot.LoadModel()
	if err != nil {
		t.Fatal(err)
	}
	model, err := ports.Model(cfg, loop.Sampling{Temperature: cfg.Temperature, TopP: cfg.TopP}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return model.(completion.Model)
}

func TestLoadedModelContextsFollowNativeStepRunDefaultAndAuthoredRetry(t *testing.T) {
	b := samplingBlueprint([]samplingStep{{}, {}, {}})
	draftBody(&b, "s0")["model"] = "qwen4:35b-a3b-q4_K_M"
	draftBody(&b, "s0")["noAnswerRetry"] = map[string]any{"attempts": 1, "temperature": 0.1}
	draftBody(&b, "s2")["model"] = "missing"
	g, p := authored(t, b)
	var chats []string
	qwenCalls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model   string                     `json:"model"`
			Options map[string]json.RawMessage `json:"options"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.URL.Path == "/api/show" {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		if r.URL.Path != "/api/chat" || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("provider transport changed")
		}
		chats = append(chats, body.Model)
		want := map[string]string{"qwen4:35b-a3b-q4_K_M": "65536", "run": "131072", "configured": "8192"}[body.Model]
		if string(body.Options["num_ctx"]) != want {
			t.Errorf("%s context=%s want %s", body.Model, body.Options["num_ctx"], want)
		}
		if body.Model == "qwen4:35b-a3b-q4_K_M" {
			qwenCalls++
			if qwenCalls%2 == 1 {
				_, _ = io.WriteString(w, `{"message":{"content":""},"done_reason":"stop"}`)
				return
			}
			if string(body.Options["temperature"]) != "0.1" {
				t.Error("authored retry not exercised")
			}
		}
		_, _ = io.WriteString(w, `{"message":{"content":"answer"},"done_reason":"stop"}`)
	}))
	defer upstream.Close()
	model := contextConfiguredModel(t, upstream.URL, `{"qwen4:35b-a3b-q4_K_M":65536,"run":131072,"configured":8192}`)
	for _, selected := range []*string{new("run"), nil} {
		r := (&process.Engine{Graph: g, Model: model}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Model: selected, Arguments: map[string]any{"message": "fixture"}})
		if r.Error != nil || r.Status != "completed" || len(r.Trace[0].Attempts) != 2 || r.Trace[0].Attempts[0].Outcome != "no_answer" || r.Trace[0].Attempts[1].Outcome != "completed" {
			t.Fatalf("native retry failed: %+v", r)
		}
	}
	want := []string{"qwen4:35b-a3b-q4_K_M", "qwen4:35b-a3b-q4_K_M", "run", "missing", "qwen4:35b-a3b-q4_K_M", "qwen4:35b-a3b-q4_K_M", "configured", "missing"}
	if !reflect.DeepEqual(chats, want) {
		t.Fatalf("native model calls=%v want %v", chats, want)
	}
}

func TestLoadedModelContextSurvivesNativeToolsAndContinuationSelection(t *testing.T) {
	b := v2Blueprint(t)
	draftBody(&b, "assess_situation")["model"] = "selection"
	draftBody(&b, "assess_again")["model"] = "continuation"
	g, p := authored(t, b)
	g.nodes[91] = loop.Anchor{ID: 91, Type: "thought", Content: "observed-result"}
	var chats []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/show" {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		var body struct {
			Model    string                     `json:"model"`
			Messages []json.RawMessage          `json:"messages"`
			Tools    []json.RawMessage          `json:"tools"`
			Options  map[string]json.RawMessage `json:"options"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		chats = append(chats, body.Model)
		want := map[string]string{"selection": "65536", "continuation": "32768", "run": "131072"}[body.Model]
		if string(body.Options["num_ctx"]) != want {
			t.Errorf("tool call %s num_ctx=%s want %s", body.Model, body.Options["num_ctx"], want)
		}
		if len(chats) == 1 {
			if len(body.Tools) != 2 {
				t.Error("expected offered tools")
			}
			_, _ = io.WriteString(w, `{"message":{"tool_calls":[{"id":"tool-call","function":{"name":"read_node","arguments":{"id":91}}}]},"done":true}`)
			return
		}
		if len(chats) == 2 && (len(body.Messages) != 4 || !strings.Contains(string(body.Messages[3]), "observed-result")) {
			t.Error("tool continuation not exercised")
		}
		_, _ = io.WriteString(w, `{"message":{"content":"ACCEPT"},"done":true}`)
	}))
	defer upstream.Close()
	model := contextConfiguredModel(t, upstream.URL, `{"selection":65536,"continuation":32768,"run":131072}`)
	r := (&process.Engine{Graph: g, Model: model}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Model: new("run"), Arguments: map[string]any{"message": "fixture", "persona": 90}})
	if r.Error != nil || !reflect.DeepEqual(chats, []string{"selection", "continuation", "run", "run"}) {
		t.Fatalf("native tool run failed: %+v chats=%v", r, chats)
	}
}
