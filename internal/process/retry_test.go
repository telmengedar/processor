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
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ollama"
	"github.com/telmengedar/processor/internal/process"
)

func retryBlueprint(policy any) process.Blueprint {
	b := samplingBlueprint([]samplingStep{{temperature: 0.0, penalty: -2.0}})
	step := draftBody(&b, "s0")
	step["thinking"] = "xhigh"
	if policy != nil {
		step["noAnswerRetry"] = policy
	}
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "pick", Type: "process-tool", Name: "pick", Body: process.Tool{Version: 2, Name: "pick", Description: "Pick a value", Builtin: "select", Schema: process.Schema{Type: "object", Properties: map[string]process.Schema{"value": {Type: "string"}}, Required: []string{"value"}}}})
	b.Edges = append(b.Edges, process.DraftEdge{From: "pick", To: "s0", Role: "tool"})
	return b
}

func runRetry(t *testing.T, b process.Blueprint, m completion.Model) process.Response {
	t.Helper()
	g, p := authored(t, b)
	return (&process.Engine{Graph: g, Model: m}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})
}

func TestNoAnswerRetryOverridesOnlyRetryCallsAndSumsUsage(t *testing.T) {
	for _, tc := range []struct {
		name, field          string
		override             any
		temperature, penalty float64
		thinking             completion.Thinking
	}{
		{"temperature", "temperature", 0.3, 0.3, -2, completion.NamedThinking("xhigh")},
		{"penalty", "frequencyPenalty", 2.5, 0, 2.5, completion.NamedThinking("xhigh")},
		{"effort", "thinking", "medium", 0, -2, completion.NamedThinking("medium")},
		{"off", "thinking", false, 0, -2, completion.BoolThinking(false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent []completion.Request
			m := modelFunc(func(_ context.Context, r completion.Request) (completion.Result, error) {
				sent = append(sent, r)
				result := completion.Result{Temperature: r.Temperature, FrequencyPenalty: r.FrequencyPenalty, Thinking: r.Thinking, FinishReason: "stop", Usage: &loop.Usage{InTokens: len(sent) * 2, OutTokens: len(sent) * 3}}
				if len(sent) == 1 {
					result.Reasoning = "abcabcabcabcabc"
				} else {
					result.Text = "answer"
					result.Reasoning = "last-reasoning-marker"
				}
				return result, nil
			})
			r := runRetry(t, retryBlueprint(map[string]any{"attempts": 1, tc.field: tc.override}), m)
			if r.Error != nil || r.Status != "completed" || len(sent) != 2 || len(r.Trace) != 2 {
				t.Fatalf("scenario failed: calls=%d response=%+v", len(sent), r)
			}
			if len(sent[0].Tools) != 1 || len(sent[0].Messages) == 0 || *sent[0].Temperature != 0 || *sent[0].FrequencyPenalty != -2 || sent[0].Thinking != completion.NamedThinking("xhigh") {
				t.Fatalf("first call changed: %+v", sent[0])
			}
			if !reflect.DeepEqual(sent[0].Messages, sent[1].Messages) || !reflect.DeepEqual(sent[0].Tools, sent[1].Tools) || sent[0].MaxTokens != sent[1].MaxTokens {
				t.Fatal("retry changed messages/tools/token setting")
			}
			if *sent[1].Temperature != tc.temperature || *sent[1].FrequencyPenalty != tc.penalty || sent[1].Thinking != tc.thinking {
				t.Fatalf("retry settings: %+v", sent[1])
			}
			trace := r.Trace[0]
			if len(trace.Attempts) != 2 || trace.Usage == nil || *trace.Usage != (loop.Usage{InTokens: 6, OutTokens: 9}) {
				t.Fatalf("attempts/usage: %+v", trace)
			}
			first, last := trace.Attempts[0], trace.Attempts[1]
			if first.Outcome != "no_answer" || first.ReasoningRepeat == nil || first.ReasoningRepeat.Unit != 3 || first.ReasoningRepeat.Count != 5 || first.ReasoningBytes == nil || *first.ReasoningBytes != 15 || first.Thinking != sent[0].Thinking || first.Usage.InTokens != 2 {
				t.Fatalf("first attempt: %+v", first)
			}
			if last.Outcome != "completed" || last.ReasoningRepeat != nil || last.FinishReason != "stop" || last.ReasoningBytes == nil || *last.ReasoningBytes != 21 || last.Thinking != tc.thinking || *last.Temperature != tc.temperature || *last.FrequencyPenalty != tc.penalty || last.Usage.InTokens != 4 || trace.ReasoningRepeat != nil {
				t.Fatalf("retry diagnostics: %+v", last)
			}
			raw, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "abcabcabcabcabc") || strings.Contains(string(raw), "last-reasoning-marker") {
				t.Fatalf("reasoning retained: %s", raw)
			}
		})
	}
}

func TestNoAnswerRetryStopsAtItsAttemptsOrTheDefinitionBudget(t *testing.T) {
	for _, tc := range []struct {
		name          string
		policy        any
		budget, calls int
		code          string
	}{
		{"absent", nil, 8, 1, "no_answer"},
		{"spent", map[string]any{"attempts": 3, "temperature": 0.3}, 8, 4, "no_answer"},
		{"budget mid retry", map[string]any{"attempts": 3, "temperature": 0.3}, 2, 2, "judgement_limit"},
		{"budget before retry", map[string]any{"attempts": 3, "temperature": 0.3}, 1, 1, "judgement_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := retryBlueprint(tc.policy)
			b.MaxJudgements = tc.budget
			calls := 0
			r := runRetry(t, b, modelFunc(func(_ context.Context, in completion.Request) (completion.Result, error) {
				calls++
				return completion.Result{FinishReason: "stop", Thinking: in.Thinking, Temperature: in.Temperature}, nil
			}))
			if calls != tc.calls || r.Error == nil || r.Error.Code != tc.code || len(r.Trace) != 1 {
				t.Fatalf("calls=%d response=%+v", calls, r)
			}
			wantAttempts := tc.calls
			if wantAttempts == 1 {
				wantAttempts = 0
			}
			if len(r.Trace[0].Attempts) != wantAttempts || r.Trace[0].Usage != nil {
				t.Fatalf("trace=%+v", r.Trace[0])
			}
			for _, attempt := range r.Trace[0].Attempts {
				if attempt.Outcome != "no_answer" {
					t.Fatalf("attempt=%+v", attempt)
				}
			}
		})
	}
}

func TestNoAnswerRetryNeverRetriesOtherFailuresOrSuccessfulReplies(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result completion.Result
		err    error
		code   string
	}{
		{"success", completion.Result{Text: "answer"}, nil, ""},
		{"length", completion.Result{FinishReason: "length"}, nil, "invalid_decision"},
		{"multiple", completion.Result{Calls: []completion.Call{{ID: "1"}, {ID: "2"}}}, nil, "invalid_decision"},
		{"tool input", completion.Result{Calls: []completion.Call{{ID: "1", Name: "pick", Arguments: json.RawMessage(`{"value":9}`)}}}, nil, "tool_input"},
		{"transport", completion.Result{}, fmt.Errorf("transport"), "model_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			r := runRetry(t, retryBlueprint(map[string]any{"attempts": 1000, "thinking": "medium"}), modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
				calls++
				return tc.result, tc.err
			}))
			if calls != 1 || len(r.Trace) == 0 {
				t.Fatalf("calls=%d response=%+v", calls, r)
			}
			if tc.code == "" {
				if r.Error != nil || r.Status != "completed" {
					t.Fatalf("response=%+v", r)
				}
			} else if r.Error == nil || r.Error.Code != tc.code {
				t.Fatalf("response=%+v", r)
			}
			if len(r.Trace[0].Attempts) != 0 {
				t.Fatalf("one call acquired attempts: %+v", r.Trace[0])
			}
		})
	}
}

func TestNoAnswerRetryRecordsTransportFailureAfterAnEmptyReply(t *testing.T) {
	calls := 0
	r := runRetry(t, retryBlueprint(map[string]any{"attempts": 3, "thinking": "medium"}), modelFunc(func(_ context.Context, in completion.Request) (completion.Result, error) {
		calls++
		if calls == 1 {
			return completion.Result{FinishReason: "stop", Thinking: in.Thinking, Usage: &loop.Usage{InTokens: 2}}, nil
		}
		return completion.Result{}, fmt.Errorf("failure")
	}))
	if calls != 2 || r.Error == nil || r.Error.Code != "model_unavailable" || len(r.Trace) != 1 || len(r.Trace[0].Attempts) != 2 {
		t.Fatalf("response=%+v calls=%d", r, calls)
	}
	trace := r.Trace[0]
	last := trace.Attempts[1]
	if last.Outcome != "model_unavailable" || last.ReasoningBytes != nil || last.Temperature != nil || !last.Thinking.IsZero() || trace.ReasoningBytes != nil || trace.Usage.InTokens != 2 {
		t.Fatalf("invented response evidence or lost usage: %+v", trace)
	}
}

func TestNoAnswerRetryValidationAndRoundTrip(t *testing.T) {
	for _, version := range []int{1, 2} {
		blueprint := func(policy any) process.Blueprint {
			if version == 2 {
				return retryBlueprint(policy)
			}
			b := process.GangolfChat("knowledge")
			draftBody(&b, "assess_situation")["noAnswerRetry"] = policy
			return b
		}
		for _, policy := range []any{map[string]any{"attempts": 1000, "temperature": 4.5}, map[string]any{"attempts": 1, "frequencyPenalty": -20.0}, map[string]any{"attempts": 1, "thinking": false}, map[string]any{"attempts": 1, "thinking": "medium"}} {
			g, p := authored(t, blueprint(policy))
			snapshot, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
			if err != nil {
				t.Fatal(err)
			}
			exported, _, err := process.Export(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			g2, p2 := authored(t, exported)
			copy, err := process.Load(context.Background(), g2, process.Request{ProcessID: p2.ProcessID})
			if err != nil {
				t.Fatal(err)
			}
			key := "s0"
			if version == 1 {
				key = "assess_situation"
			}
			var a, b *process.RetryPolicy
			for _, s := range snapshot.Steps {
				if s.Key == key {
					a = s.NoAnswerRetry
				}
			}
			for _, s := range copy.Steps {
				if s.Key == key {
					b = s.NoAnswerRetry
				}
			}
			if a == nil || !reflect.DeepEqual(a, b) {
				t.Fatalf("retry lost in v%d roundtrip: %+v %+v", version, a, b)
			}
		}
		for _, policy := range []any{nil, "retry", []any{}, map[string]any{}, map[string]any{"attempts": 1}, map[string]any{"attempts": 0, "temperature": 0.3}, map[string]any{"attempts": -1, "thinking": "medium"}, map[string]any{"attempts": 1.5, "thinking": "medium"}, map[string]any{"attempts": "1", "thinking": "medium"}, map[string]any{"attempts": 1, "temperature": -1}, map[string]any{"attempts": 1, "temperature": "hot"}, map[string]any{"attempts": 1, "frequencyPenalty": true}, map[string]any{"attempts": 1, "thinking": nil},
			map[string]any{"attempts": 1, "thinking": "medium", "temperature": nil}, map[string]any{"attempts": 1, "thinking": "medium", "frequencyPenalty": nil}, map[string]any{"attempts": 1, "frequencyPenalty": json.Number("1e999")}, map[string]any{"attempts": 1, "thinking": " medium"}, map[string]any{"attempts": 1, "thinking": "medium", "model": "other"}} {
			b := blueprint(policy)
			if version == 2 && policy == nil {
				draftBody(&b, "s0")["noAnswerRetry"] = nil
			}
			g := newGraph()
			_, err := process.Import(context.Background(), g, b)
			if err == nil || len(g.publications) != 0 {
				t.Fatalf("v%d invalid policy %+v escaped: %v", version, policy, err)
			}
			where, ok := process.LocationOf(err)
			if !ok || where.Field != "noAnswerRetry" {
				t.Fatalf("v%d policy %+v did not name noAnswerRetry: %v %+v", version, policy, err, where)
			}
		}
	}
	for _, key := range []string{"recall_context", "return_draft"} {
		b := v2Blueprint(t)
		draftBody(&b, key)["noAnswerRetry"] = map[string]any{"attempts": 1, "thinking": "medium"}
		if err := process.Validate(context.Background(), b); err == nil {
			t.Fatalf("policy on %s accepted", key)
		}
	}
}

func TestNoAnswerRetrySendsXhighThenMediumAndReportsTheEffectiveCalls(t *testing.T) {
	var thinking []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/show" {
			io.WriteString(w, `{"thinking":{"values":["xhigh","medium"],"default":"xhigh"}}`)
			return
		}
		var body struct {
			Think   string             `json:"think"`
			Options map[string]float64 `json:"options"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		thinking = append(thinking, body.Think)
		if body.Options["temperature"] != 0 || body.Options["frequency_penalty"] != -2 {
			t.Errorf("sampling changed: %+v", body.Options)
		}
		if len(thinking) == 1 {
			io.WriteString(w, `{"message":{"content":"","thinking":"abcabcabcabcabc"},"done_reason":"stop","prompt_eval_count":2,"eval_count":3}`)
		} else {
			io.WriteString(w, `{"message":{"content":"answer","thinking":"retry-success-private-reasoning"},"done_reason":"stop","prompt_eval_count":5,"eval_count":7}`)
		}
	}))
	defer srv.Close()
	b := retryBlueprint(map[string]any{"attempts": 1, "thinking": "medium"})
	b.MaxJudgements = 2
	r := runRetry(t, b, ollama.NewClient(srv.URL, "same-model", "", loop.Sampling{}, srv.Client()))
	if r.Error != nil || r.Status != "completed" || len(r.Trace) != 2 || !reflect.DeepEqual(thinking, []string{"xhigh", "medium"}) || len(r.Trace[0].Attempts) != 2 {
		t.Fatalf("thinking=%v response=%+v", thinking, r)
	}
	first, last := r.Trace[0].Attempts[0], r.Trace[0].Attempts[1]
	if first.Thinking != completion.NamedThinking("xhigh") || last.Thinking != completion.NamedThinking("medium") || first.FinishReason != "stop" || last.FinishReason != "stop" || *first.ReasoningBytes != 15 || *last.ReasoningBytes != 31 || *r.Trace[0].Usage != (loop.Usage{InTokens: 7, OutTokens: 10}) {
		t.Fatalf("trace=%+v", r.Trace[0])
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Trace []map[string]json.RawMessage `json:"trace"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Trace) != 2 {
		t.Fatalf("serialized trace has %d entries, want 2", len(wire.Trace))
	}
	attempts, present := wire.Trace[0]["attempts"]
	if !present {
		t.Fatalf("canonical attempts missing from judgement trace: %s", raw)
	}
	var got, want any
	if err := json.Unmarshal(attempts, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`[
		{"temperature":0,"frequencyPenalty":-2,"thinking":"xhigh","usage":{"inTokens":2,"outTokens":3},"finishReason":"stop","reasoningBytes":15,"outcome":"no_answer","reasoningRepeat":{"unit":3,"count":5}},
		{"temperature":0,"frequencyPenalty":-2,"thinking":"medium","usage":{"inTokens":5,"outTokens":7},"finishReason":"stop","reasoningBytes":31,"outcome":"completed"}
	]`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("serialized attempts lost ordered call diagnostics: %s", attempts)
	}
	var usage map[string]int
	if err := json.Unmarshal(wire.Trace[0]["usage"], &usage); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(usage, map[string]int{"inTokens": 7, "outTokens": 10}) {
		t.Fatalf("serialized usage does not sum both calls: %v", usage)
	}
	if _, present := wire.Trace[1]["attempts"]; present {
		t.Fatalf("return step acquired attempts: %s", raw)
	}
	if strings.Contains(string(raw), "abcabcabcabcabc") || strings.Contains(string(raw), "retry-success-private-reasoning") {
		t.Fatalf("reasoning retained in serialized response: %s", raw)
	}
}

func TestNoAnswerRetryOverridesDoNotLeakIntoTheNextStep(t *testing.T) {
	b := samplingBlueprint([]samplingStep{{}, {}})
	for _, key := range []string{"s0", "s1"} {
		step := draftBody(&b, key)
		step["thinking"] = "xhigh"
		step["noAnswerRetry"] = map[string]any{"attempts": 1, "thinking": "medium"}
	}
	var sent []completion.Thinking
	r := runRetry(t, b, modelFunc(func(_ context.Context, in completion.Request) (completion.Result, error) {
		sent = append(sent, in.Thinking)
		result := completion.Result{Thinking: in.Thinking, FinishReason: "stop"}
		if len(sent)%2 == 0 {
			result.Text = "answer"
		}
		return result, nil
	}))
	if r.Error != nil || !reflect.DeepEqual(sent, []completion.Thinking{completion.NamedThinking("xhigh"), completion.NamedThinking("medium"), completion.NamedThinking("xhigh"), completion.NamedThinking("medium")}) {
		t.Fatalf("thinking=%v response=%+v", sent, r)
	}
	for _, entry := range r.Trace {
		if entry.Kind == "judgement" && len(entry.Attempts) != 2 {
			t.Fatalf("lost attempts: %+v", entry)
		}
	}
}

func TestV1NoAnswerRetryRunsOnlyInsideTheConfiguredStep(t *testing.T) {
	b := process.GangolfChat("knowledge")
	draftBody(&b, "assess_situation")["noAnswerRetry"] = map[string]any{"attempts": 1, "thinking": "medium"}
	var sent []completion.Thinking
	g, p := authored(t, b)
	sent = nil
	m := modelFunc(func(_ context.Context, in completion.Request) (completion.Result, error) {
		sent = append(sent, in.Thinking)
		result := completion.Result{Thinking: in.Thinking, FinishReason: "stop"}
		if len(sent) > 1 {
			result.Text = "answer"
		}
		return result, nil
	})
	r := (&process.Engine{Graph: g, Model: m}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message", "persona": 90}})
	if r.Error != nil || len(sent) != 3 || !sent[0].IsZero() || sent[1] != completion.NamedThinking("medium") || !sent[2].IsZero() {
		t.Fatalf("v1 thinking=%v response=%+v", sent, r)
	}
}

func TestNoAnswerRetryHonorsCancellationBeforeTheNextCall(t *testing.T) {
	b := retryBlueprint(map[string]any{"attempts": 1000, "thinking": "medium"})
	g, p := authored(t, b)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	m := modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		cancel()
		return completion.Result{FinishReason: "stop"}, nil
	})
	r := (&process.Engine{Graph: g, Model: m}).Run(ctx, process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})
	if calls != 1 || r.Error == nil || r.Error.Code != "process_cancelled" || len(r.Trace) != 1 || len(r.Trace[0].Attempts) != 0 {
		t.Fatalf("calls=%d response=%+v", calls, r)
	}
}
