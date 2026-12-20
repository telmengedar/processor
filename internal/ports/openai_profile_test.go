package ports

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/openaiprofile"
)

func TestOpenAIProfileFillIsolationAndEveryPort(t *testing.T) {
	counts := []int{0, 0}
	configs := make([]boot.ModelConfig, 2)
	for i, label := range []string{"judge", "fill"} {
		p, err := openaiprofile.Parse(`{"version":1,"auth":"none","metadata":{"label":"` + label + `"},"correlationKey":"call","reasoningEffort":"requested"}`)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			counts[i]++
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("bad request")
				return
			}
			meta := body["metadata"].(map[string]any)
			if meta["label"] != label || meta["call"] == "" || body["reasoning_effort"] != "requested" || body["stream"] != false || body["stream_options"] != nil || r.Header.Get("Authorization") != "" {
				t.Error("profile wiring/isolation lost")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"model":"configured","choices":[{"finish_reason":"stop","message":{"content":"ok"}}]}`))
		}))
		defer srv.Close()
		configs[i] = boot.ModelConfig{Protocol: boot.ProtocolOpenAICompat, URL: srv.URL, ID: "opaque", OpenAIProfile: p}
	}
	ctx := context.Background()
	m, err := Model(configs[0], loop.Sampling{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.(completion.Model).Complete(ctx, completion.Request{}); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Judge(ctx, loop.JudgeInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Derive(ctx, "prompt", 1, false); err != nil {
		t.Fatal(err)
	}
	fallback, fromJudgement := FillModel(boot.ModelConfig{}, false, configs[0])
	if !fromJudgement || fallback.OpenAIProfile != configs[0].OpenAIProfile {
		t.Fatal("fallback dropped profile")
	}
	fill, err := fillModel(fallback, loop.Sampling{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fill.Condense(ctx, "prompt", 1); err != nil {
		t.Fatal(err)
	}
	explicit, inherited := FillModel(configs[1], true, configs[0])
	if inherited {
		t.Fatal("explicit fill inherited")
	}
	fill, err = fillModel(explicit, loop.Sampling{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fill.Condense(ctx, "prompt", 1); err != nil {
		t.Fatal(err)
	}
	if counts[0] != 4 || counts[1] != 1 {
		t.Fatalf("wrong endpoints %v", counts)
	}
	for _, cfg := range configs {
		var logged bytes.Buffer
		if err := StateModelThinking(slog.New(slog.NewTextHandler(&logged, nil)), "fill", cfg); err != nil {
			t.Fatal(err)
		}
		s := logged.String()
		if !strings.Contains(s, "unqualified") || strings.Contains(s, "suppressed") || strings.Contains(s, "off by default") || strings.Contains(s, "requested") || strings.Contains(s, "http") {
			t.Fatal("dishonest/private boot log")
		}
	}
}
