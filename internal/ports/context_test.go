package ports

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/condense"
	"github.com/telmengedar/processor/internal/loop"
)

func TestLoadedModelAndCondenseProfilesSendIndependentContextTokens(t *testing.T) {
	var models []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model   string                     `json:"model"`
			Options map[string]json.RawMessage `json:"options"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.URL.Path == "/api/show" {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		models = append(models, body.Model)
		want := map[string]string{"qwen4:35b-a3b-q4_K_M": "65536", "fill": "32768", "other": "131072"}[body.Model]
		if string(body.Options["num_ctx"]) != want {
			t.Errorf("%s context=%s want %s", body.Model, body.Options["num_ctx"], want)
		}
		_, _ = fmt.Fprintf(w, `{"model":%q,"message":{"content":"answer"},"done_reason":"stop"}`, body.Model)
	}))
	defer upstream.Close()
	for key, value := range map[string]string{
		"PROCESSOR_MODEL_PROTOCOL": "ollama", "PROCESSOR_MODEL_URL": upstream.URL,
		"PROCESSOR_MODEL_ID": "qwen4:35b-a3b-q4_K_M", "PROCESSOR_MODEL_KEY": "fixture",
		"PROCESSOR_MODEL_TEMPERATURE": "0.2", "PROCESSOR_MODEL_TOP_P": "0.9",
		"PROCESSOR_CONDENSE_MODEL_PROTOCOL": "ollama", "PROCESSOR_CONDENSE_MODEL_URL": upstream.URL,
		"PROCESSOR_CONDENSE_MODEL_ID": "fill", "PROCESSOR_CONDENSE_MODEL_KEY": "fixture",
		"PROCESSOR_CONDENSE_MODEL_TEMPERATURE": "0.3", "PROCESSOR_CONDENSE_MODEL_TOP_P": "0.8",
		"PROCESSOR_OLLAMA_CONTEXT_TOKENS": `{"qwen4:35b-a3b-q4_K_M":65536,"fill":32768,"other":131072}`,
	} {
		t.Setenv(key, value)
	}
	cfg, err := boot.LoadModel()
	if err != nil {
		t.Fatal(err)
	}
	model, err := Model(cfg, loop.Sampling{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	client := model.(completion.Model)
	if _, err := client.Complete(context.Background(), completion.Request{}); err != nil {
		t.Fatal(err)
	}
	selector := model.(interface {
		SelectModel(context.Context, string) (completion.Model, error)
	})
	for _, id := range []string{"other", "missing"} {
		selected, err := selector.SelectModel(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := selected.Complete(context.Background(), completion.Request{}); err != nil {
			t.Fatal(err)
		}
	}
	condensing, configured, err := boot.LoadCondenseModel()
	if err != nil || !configured {
		t.Fatalf("load condense: %v, %v", configured, err)
	}
	for _, dedicated := range []bool{true, false} {
		fillCfg, fallback := FillModel(condensing, dedicated, cfg)
		if fallback == dedicated {
			t.Fatal("fill profile selection changed")
		}
		fill, err := fillModel(fillCfg, loop.Sampling{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fill.Condense(context.Background(), "fixture", 0); err != nil {
			t.Fatal(err)
		}
		selected := fill.(interface {
			WithModel(string) condense.ModelPort
		}).WithModel("other")
		if _, err := selected.Condense(context.Background(), "fixture", 0); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(models, []string{"qwen4:35b-a3b-q4_K_M", "other", "missing", "fill", "other", "qwen4:35b-a3b-q4_K_M", "other"}) {
		t.Fatalf("profile calls=%v", models)
	}
}

func TestOpenAIProfilesIgnoreOllamaContextTokensOnTheWire(t *testing.T) {
	chats := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		chats++
		if r.URL.Path != "/chat/completions" || body["num_ctx"] != nil || body["options"] != nil {
			t.Errorf("Ollama options leaked into OpenAI: %v", body)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"answer"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	cfg := boot.ModelConfig{Protocol: boot.ProtocolOpenAICompat, URL: upstream.URL, ID: "m", ContextTokens: map[string]int{"m": 65536}}
	model, err := Model(cfg, loop.Sampling{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := model.(completion.Model).Complete(context.Background(), completion.Request{}); err != nil {
		t.Fatal(err)
	}
	fill, err := fillModel(cfg, loop.Sampling{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fill.Condense(context.Background(), "fixture", 0); err != nil {
		t.Fatal(err)
	}
	if chats != 2 {
		t.Fatalf("calls=%d, want 2", chats)
	}
}

func TestOllamaPortRejectsInvalidProgrammaticContextTokens(t *testing.T) {
	cfg := boot.ModelConfig{Protocol: boot.ProtocolOllama, URL: "http://unused.invalid", ID: "m", ContextTokens: map[string]int{"m": -1}}
	if _, err := Model(cfg, loop.Sampling{}, 0); err == nil {
		t.Fatal("model port accepted invalid context")
	}
	if _, err := fillModel(cfg, loop.Sampling{}); err == nil {
		t.Fatal("fill port accepted invalid context")
	}
}
