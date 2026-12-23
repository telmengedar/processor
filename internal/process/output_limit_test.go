package process_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ollama"
	"github.com/telmengedar/processor/internal/openaicompat"
	"github.com/telmengedar/processor/internal/openaiprofile"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server"
	"github.com/telmengedar/processor/internal/workflow"
)

func limitedBlueprint(limit, policy any) process.Blueprint {
	b := retryBlueprint(policy)
	if limit != nil {
		draftBody(&b, "s0")["maxOutputTokens"] = limit
	}
	return b
}

func answering(result completion.Result, sent *[]completion.Request) modelFunc {
	return func(_ context.Context, r completion.Request) (completion.Result, error) {
		*sent = append(*sent, r)
		return result, nil
	}
}

func TestCutOffCallWithDeclaredLimitIsOutputLimit(t *testing.T) {
	t.Parallel()
	complete := completion.Call{ID: "c1", Name: "pick", Arguments: json.RawMessage(`{"value":"x"}`)}
	for _, tc := range []struct {
		name    string
		result  completion.Result
		message string
	}{
		{"thinking only", completion.Result{Reasoning: "think"}, "model call was cut off at the output limit of 700 tokens (reasoning 5 bytes)"},
		{"partial text", completion.Result{Text: "partial"}, "model call was cut off at the output limit of 700 tokens (reasoning 0 bytes)"},
		{"complete looking tool call", completion.Result{Calls: []completion.Call{complete}}, "model call was cut off at the output limit of 700 tokens (reasoning 0 bytes)"},
		{"two tool calls", completion.Result{Calls: []completion.Call{complete, complete}}, "model call was cut off at the output limit of 700 tokens (reasoning 0 bytes)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var sent []completion.Request
			tc.result.FinishReason, tc.result.Usage = "length", &loop.Usage{InTokens: 5, OutTokens: 700}
			r := runRetry(t, limitedBlueprint(700, nil), answering(tc.result, &sent))
			if len(sent) != 1 || r.Status != "failed" || r.Error == nil || len(r.Trace) != 1 {
				t.Fatalf("scenario did not fail on its one call: calls=%d %+v", len(sent), r)
			}
			if r.Error.Code != "output_limit" || r.Error.Message != tc.message {
				t.Fatalf("error = %+v", r.Error)
			}
			step := r.Trace[0]
			if step.Outcome != "failed" || step.Edge != nil || step.FinishReason != "length" || step.Usage == nil || *step.Usage != (loop.Usage{InTokens: 5, OutTokens: 700}) {
				t.Fatalf("trace = %+v", step)
			}
		})
	}
	for _, tc := range []struct {
		name, field, chat, reply string
		model                    func(string, *http.Client) completion.Model
	}{
		{"ollama wire", `"num_predict":700`, "/api/chat", `{"message":{"content":"","thinking":"abc"},"done_reason":"length","done":true}`,
			func(url string, c *http.Client) completion.Model {
				return ollama.NewClient(url, "m", "", loop.Sampling{}, c)
			}},
		{"openai wire", `"max_tokens":700`, "/chat/completions", `{"choices":[{"message":{"content":"","reasoning":"abc"},"finish_reason":"length"}]}`,
			func(url string, c *http.Client) completion.Model {
				return openaicompat.NewClient(url, "m", "", loop.Sampling{}, c)
			}},
		{"profiled openai wire", `"max_tokens":700`, "/chat/completions", `{"choices":[{"message":{"content":"","reasoning":"abc"},"finish_reason":"length"}]}`,
			func(url string, c *http.Client) completion.Model {
				profile, err := openaiprofile.Parse(`{"version":1,"auth":"none"}`)
				if err != nil {
					t.Fatal(err)
				}
				client, err := openaicompat.NewClient(url, "m", "", loop.Sampling{}, c).WithProfile(profile)
				if err != nil {
					t.Fatal(err)
				}
				return client
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var body []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if !strings.HasSuffix(r.URL.Path, tc.chat) {
					_, _ = io.WriteString(w, `{}`)
					return
				}
				body, _ = io.ReadAll(r.Body)
				_, _ = io.WriteString(w, tc.reply)
			}))
			defer srv.Close()
			b := limitedBlueprint(700, nil)
			delete(draftBody(&b, "s0"), "thinking")
			r := runRetry(t, b, tc.model(srv.URL, srv.Client()))
			if !bytes.Contains(body, []byte(tc.field)) {
				t.Fatalf("the limit was not on the wire: %s", body)
			}
			if r.Error == nil || r.Error.Code != "output_limit" || r.Error.Message != "model call was cut off at the output limit of 700 tokens (reasoning 3 bytes)" {
				t.Fatalf("response = %+v", r)
			}
		})
	}
}

func TestLengthStopWithoutDeclaredLimitStaysInvalidDecision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		policy any
	}{
		{"without retry policy", nil},
		{"with retry policy", map[string]any{"attempts": 3, "temperature": 0.3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var sent []completion.Request
			r := runRetry(t, limitedBlueprint(nil, tc.policy), answering(completion.Result{FinishReason: "length", Reasoning: "think"}, &sent))
			if len(sent) != 1 || sent[0].MaxTokens != 0 || r.Error == nil {
				t.Fatalf("calls=%d response=%+v", len(sent), r)
			}
			if r.Error.Code != "invalid_decision" || r.Error.Message != "truncated or multiple tool decisions" {
				t.Fatalf("error = %+v", r.Error)
			}
		})
	}
}

func TestOutputLimitFieldValidationAndRoundTrip(t *testing.T) {
	t.Parallel()
	for _, version := range []int{1, 2} {
		key, blueprint := "s0", func(limit any) process.Blueprint { return limitedBlueprint(limit, nil) }
		if version == 1 {
			key, blueprint = "assess_situation", func(limit any) process.Blueprint {
				b := gangolfChat("knowledge")
				draftBody(&b, "assess_situation")["maxOutputTokens"] = limit
				return b
			}
		}
		for _, limit := range []int{1, 3000, 1 << 40} {
			g, p := authored(t, blueprint(limit))
			snapshot, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
			if err != nil {
				t.Fatalf("v%d limit %d refused: %v", version, limit, err)
			}
			exported, _, err := process.Export(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			g2, p2 := authored(t, exported)
			again, err := process.Load(context.Background(), g2, process.Request{ProcessID: p2.ProcessID})
			if err != nil {
				t.Fatal(err)
			}
			for _, loaded := range []*process.Snapshot{snapshot, again} {
				var got *int
				for _, step := range loaded.Steps {
					if step.Key == key {
						got = step.MaxOutputTokens
					}
				}
				if got == nil || *got != limit {
					t.Fatalf("v%d limit %d read back as %v", version, limit, got)
				}
			}
		}
		for _, limit := range []any{0, -1, 1.5, nil, "3000", true, []any{}, map[string]any{}, json.Number("1e999")} {
			b := blueprint(limit)
			if version == 2 && limit == nil {
				draftBody(&b, "s0")["maxOutputTokens"] = nil
			}
			g := newGraph()
			_, err := process.Import(context.Background(), g, b)
			refusedAtTheLimit(t, g, err, fmt.Sprintf("v%d limit %#v", version, limit))
		}
		for _, spelling := range []string{"MaxOutputTokens", "maxoutputtokens", "MAXOUTPUTTOKENS"} {
			spelled := func(limit any) process.Blueprint {
				b := blueprint(1)
				delete(draftBody(&b, key), "maxOutputTokens")
				draftBody(&b, key)[spelling] = limit
				return b
			}
			g, p := authored(t, spelled(9))
			snapshot, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
			if err != nil {
				t.Fatalf("v%d %s is not an accepted spelling: %v", version, spelling, err)
			}
			read := 0
			for _, step := range snapshot.Steps {
				if step.Key == key && step.MaxOutputTokens != nil {
					read = *step.MaxOutputTokens
				}
			}
			if read != 9 {
				t.Fatalf("v%d %s was not read as the limit: %d", version, spelling, read)
			}
			refused := newGraph()
			_, err = process.Import(context.Background(), refused, spelled(nil))
			refusedAtTheLimit(t, refused, err, fmt.Sprintf("v%d null %s", version, spelling))
		}
	}
	others := map[string]process.Blueprint{"v2 action": v2Blueprint(t), "v2 return": v2Blueprint(t), "v1 action": gangolfChat("knowledge")}
	keys := map[string]string{"v2 action": "recall_context", "v2 return": "return_draft", "v1 action": "load_message"}
	for name, b := range others {
		draftBody(&b, keys[name])["maxOutputTokens"] = 100
		g := newGraph()
		_, err := process.Import(context.Background(), g, b)
		refusedAtTheLimit(t, g, err, name)
	}
}

func refusedAtTheLimit(t *testing.T, g *graph, err error, input string) {
	t.Helper()
	if err == nil || len(g.publications) != 0 {
		t.Fatalf("%s escaped: %v", input, err)
	}
	var refusal *process.Error
	where, ok := process.LocationOf(err)
	if !errors.As(err, &refusal) || refusal.Code != "invalid_definition" || !ok || where.Field != "maxOutputTokens" {
		t.Fatalf("%s was not refused as invalid_definition at the field: %v %+v", input, err, where)
	}
}

func TestOutputLimitMessageCarriesNoGeneratedText(t *testing.T) {
	t.Parallel()
	const marker = "GENERATED-MARKER-4b1c"
	b := gangolfChat("knowledge")
	draftBody(&b, "assess_situation")["maxOutputTokens"] = 700
	g, _ := authored(t, b)
	calls := 0
	m := modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{Text: "text " + marker, Reasoning: "thinking " + marker, FinishReason: "length",
			Calls: []completion.Call{{ID: marker, Name: marker, Arguments: json.RawMessage(`{"a":"` + marker + `"}`)}}}, nil
	})
	rec := httptest.NewRecorder()
	server.NewHandlerWithRuns(context.Background(), &loop.Turn{}, nil, &process.Engine{Graph: g, Model: m}).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/process-runs", strings.NewReader(noAnswerBody)))
	var r process.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || r.Error == nil || r.Error.Code != "output_limit" || len(r.Trace) == 0 {
		t.Fatalf("scenario did not cut a call off: calls=%d %+v", calls, r)
	}
	store := &recordStore{}
	var logs bytes.Buffer
	runs := workflow.NewRuns(store, 1, slog.New(slog.NewTextHandler(&logs, nil)))
	runs.Record(workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaWorkflow, Request: process.Request{Arguments: map[string]any{"message": "hello"}}, Response: r})
	runs.Close(context.Background())
	if len(store.writes) != 1 {
		t.Fatalf("scenario broken: %d records written", len(store.writes))
	}
	trace, _ := json.Marshal(r.Trace)
	surfaces := map[string]string{"http body": rec.Body.String(), "trace": string(trace), "run record": string(store.writes[0].Content), "log": logs.String(), "error message": r.Error.Message}
	for name, text := range surfaces {
		if strings.Contains(text, marker) {
			t.Errorf("generated text reached the %s: %s", name, text)
		}
	}
}
