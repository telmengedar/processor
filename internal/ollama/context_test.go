package ollama

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func TestExactModelContextTokensReachEveryChatSerializer(t *testing.T) {
	for _, configured := range []bool{false, true} {
		t.Run(fmt.Sprint(configured), func(t *testing.T) {
			var chats int
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/show" {
					_, _ = w.Write([]byte(`{}`))
					return
				}
				var request struct {
					Model   string                     `json:"model"`
					Options map[string]json.RawMessage `json:"options"`
					NumCtx  json.RawMessage            `json:"num_ctx"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				chats++
				if r.URL.Path != "/api/chat" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer fixture-key" || request.NumCtx != nil {
					t.Errorf("chat transport changed: %s %s", r.Method, r.URL.Path)
				}
				want := ""
				if configured {
					want = map[string]string{"qwen4:Case": "65536", "other": "131072"}[request.Model]
				}
				if string(request.Options["num_ctx"]) != want {
					t.Errorf("model %q num_ctx=%s, want %q", request.Model, request.Options["num_ctx"], want)
				}
				_, _ = w.Write([]byte(`{"model":"fixture","message":{"content":"answer"},"done_reason":"stop"}`))
			}))
			defer upstream.Close()
			base := NewClient(upstream.URL, "qwen4:Case", "fixture-key", loop.Sampling{}, upstream.Client())
			counts := map[string]int{}
			if configured {
				counts = map[string]int{"qwen4:Case": 65536, "other": 131072}
			}
			client, err := base.WithContextTokens(counts)
			if err != nil {
				t.Fatal(err)
			}
			counts["qwen4:Case"] = 1
			for _, modelID := range []string{"qwen4:Case", "other", "missing", "qwen4:case", "qwen4:Case"} {
				selected, err := client.SelectModel(context.Background(), modelID)
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range []*Client{selected.(*Client), client.WithModel(modelID).(*Client)} {
					for _, input := range []loop.JudgeInput{{}, {Offered: allTools}, {StructuredAllowedActions: []string{"answer"}}, {NoteDecisionOutput: true}} {
						if _, err := c.Judge(context.Background(), input); err != nil {
							t.Fatal(err)
						}
					}
					if _, err := c.Complete(context.Background(), completion.Request{}); err != nil {
						t.Fatal(err)
					}
					if _, err := c.Complete(context.Background(), completion.Request{
						Messages: []completion.Message{{Role: "user", Content: "request"}, {Role: "tool", ToolName: "pick", CallID: "1", Content: "value"}},
						Tools:    []completion.Tool{{Name: "pick", Parameters: json.RawMessage(`{"type":"object"}`)}},
					}); err != nil {
						t.Fatal(err)
					}
					if _, err := c.Condense(context.Background(), "fixture", 0); err != nil {
						t.Fatal(err)
					}
					if _, err := c.Derive(context.Background(), "fixture", 0, false); err != nil {
						t.Fatal(err)
					}
				}
			}
			if chats != 80 {
				t.Fatalf("chat coverage=%d, want 80", chats)
			}
			if base.contextTokens != nil {
				t.Fatal("registry mutated the original client")
			}
		})
	}
}

func TestConcurrentSelectedClientsKeepTheirOwnContextTokens(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/show" {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		var body struct {
			Model   string                     `json:"model"`
			Options map[string]json.RawMessage `json:"options"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		want := map[string]string{"a": "65536", "b": "32768"}[body.Model]
		if string(body.Options["num_ctx"]) != want {
			t.Errorf("concurrent %s context=%s want %s", body.Model, body.Options["num_ctx"], want)
		}
		_, _ = w.Write([]byte(doneResponse))
	}))
	defer upstream.Close()
	client, err := NewClient(upstream.URL, "a", "", loop.Sampling{}, upstream.Client()).WithContextTokens(map[string]int{"a": 65536, "b": 32768})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		for _, id := range []string{"a", "b", "missing"} {
			wg.Go(func() {
				selected, err := client.SelectModel(context.Background(), id)
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := selected.Complete(context.Background(), completion.Request{}); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	if client.ModelID() != "a" {
		t.Fatal("selection changed the configured model")
	}
}

func TestInvalidProgrammaticContextRegistryStopsBeforeHTTP(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	defer upstream.Close()
	client := NewClient(upstream.URL, "m", "", loop.Sampling{}, upstream.Client())
	for _, counts := range []map[string]int{{"": 1}, {" m": 1}, {"m\n": 1}, {"m": 0}, {"m": -1}} {
		selected, err := client.WithContextTokens(counts)
		if err == nil || selected != nil {
			t.Fatalf("invalid registry accepted: %v", counts)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid registry made %d HTTP calls", calls)
	}
}
