package process_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server"
	"github.com/telmengedar/processor/internal/workflow"
)

const noAnswerBody = `{"process":"Gangolf Chat","arguments":{"message":"hello","persona":90}}`

type recordStore struct {
	mu     sync.Mutex
	writes []workflow.RunWrite
}

func (s *recordStore) WriteProcessRun(_ context.Context, run workflow.RunWrite) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes = append(s.writes, run)
	return int64(len(s.writes)), nil
}

func (s *recordStore) CompleteProcessRun(context.Context, int64, workflow.RunWrite) error { return nil }

func (s *recordStore) ListProcessRuns(context.Context, workflow.RunQuery) (workflow.RunPage, error) {
	return workflow.RunPage{}, nil
}

func serve(t *testing.T, m completion.Model) (int, []byte, process.Response) {
	t.Helper()
	g, _ := authored(t, gangolfChat("knowledge"))
	h := server.NewHandlerWithRuns(context.Background(), &loop.Turn{}, nil, &process.Engine{Graph: g, Model: m})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/process-runs", strings.NewReader(noAnswerBody)))
	var response process.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return rec.Code, rec.Body.Bytes(), response
}

func emptyReply(reasoning, finish string) modelFunc {
	temperature := 0.2
	return func(context.Context, completion.Request) (completion.Result, error) {
		return completion.Result{Text: " \n", FinishReason: finish, Reasoning: reasoning, Temperature: &temperature}, nil
	}
}

func TestAJudgementEndingWithoutAnAnswerFailsAsNoAnswerNamingTheEvidence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reasoning, finish, message string
		bytes                            int
	}{
		{"with reasoning", "think", "stop", "model ended its turn without an answer (finish stop, reasoning 5 bytes)", 5},
		{"without reasoning", "", "stop", "model ended its turn without an answer (finish stop, reasoning 0 bytes)", 0},
		{"other finish reason", "think", "eos", "model ended its turn without an answer (finish eos, reasoning 5 bytes)", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, _, r := serve(t, emptyReply(tc.reasoning, tc.finish))
			if status != http.StatusUnprocessableEntity || r.Status != "failed" || r.Error == nil {
				t.Fatalf("scenario did not fail the run: status=%d %+v", status, r)
			}
			if r.Error.Code != "no_answer" || r.Error.Message != tc.message {
				t.Fatalf("error = %+v, want no_answer %q", r.Error, tc.message)
			}
			last := r.Trace[len(r.Trace)-1]
			if last.Key != "assess_situation" || last.Outcome != "failed" || last.FinishReason != tc.finish || last.ReasoningBytes == nil || *last.ReasoningBytes != tc.bytes || last.Temperature == nil || *last.Temperature != 0.2 {
				t.Fatalf("trace entry = %+v", last)
			}
		})
	}
}

func TestMalformedRepliesKeepTheirInvalidDecisionMessages(t *testing.T) {
	t.Parallel()
	read := completion.Call{ID: "c1", Name: "read_node", Arguments: json.RawMessage(`{"id":90}`)}
	anonymous := read
	anonymous.ID = ""
	for _, tc := range []struct {
		name    string
		result  completion.Result
		message string
	}{
		{"length", completion.Result{Text: "partial", FinishReason: "length"}, "truncated or multiple tool decisions"},
		{"length with blank text", completion.Result{FinishReason: "length", Reasoning: "think"}, "truncated or multiple tool decisions"},
		{"multiple calls", completion.Result{Calls: []completion.Call{read, read}}, "truncated or multiple tool decisions"},
		{"call without id", completion.Result{Calls: []completion.Call{anonymous}}, "tool call has no identity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, _, r := serve(t, modelFunc(func(context.Context, completion.Request) (completion.Result, error) { return tc.result, nil }))
			if status != http.StatusUnprocessableEntity || r.Error == nil {
				t.Fatalf("scenario did not fail the run: status=%d %+v", status, r)
			}
			if r.Error.Code != "invalid_decision" || r.Error.Message != tc.message {
				t.Fatalf("error = %+v, want invalid_decision %q", r.Error, tc.message)
			}
		})
	}
}

func TestEveryJudgementTraceCarriesFinishReasonReasoningSizeAndTemperature(t *testing.T) {
	t.Parallel()
	temperature := 0.4
	calls := 0
	m := modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{Text: "answer", FinishReason: "stop", Reasoning: strings.Repeat("ab", calls), Temperature: &temperature}, nil
	})
	status, _, r := serve(t, m)
	if status != http.StatusOK || r.Status != "completed" || calls != 2 {
		t.Fatalf("scenario did not complete with two judgements: status=%d calls=%d %+v", status, calls, r)
	}
	judgements := 0
	for _, entry := range r.Trace {
		if entry.Kind != "judgement" {
			if entry.FinishReason != "" || entry.ReasoningBytes != nil || entry.Temperature != nil || entry.ReasoningRepeat != nil {
				t.Errorf("%s step carries call diagnostics: %+v", entry.Key, entry)
			}
			continue
		}
		judgements++
		if entry.FinishReason != "stop" || entry.ReasoningBytes == nil || *entry.ReasoningBytes != 2*judgements || entry.Temperature == nil || *entry.Temperature != 0.4 || entry.ReasoningRepeat != nil {
			t.Errorf("judgement %d trace = %+v", judgements, entry)
		}
	}
	if judgements != 2 {
		t.Fatalf("judgement entries = %d", judgements)
	}
}

func TestACallWithoutATemperatureLeavesItAbsentFromTheTrace(t *testing.T) {
	t.Parallel()
	_, body, r := serve(t, modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		return completion.Result{Text: "", FinishReason: "stop"}, nil
	}))
	if r.Error == nil || r.Error.Code != "no_answer" {
		t.Fatalf("scenario did not end without an answer: %+v", r.Error)
	}
	var wire struct {
		Trace []map[string]any `json:"trace"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	last := wire.Trace[len(wire.Trace)-1]
	if _, present := last["temperature"]; present {
		t.Errorf("temperature present on a call that sent none: %v", last)
	}
	if size, present := last["reasoningBytes"]; !present || size != float64(0) {
		t.Errorf("reasoningBytes = %v, present = %v, want 0", size, present)
	}
}

func TestNoAnswerReportsTheRepeatAtTheTailOfTheReasoningWithoutItsText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reasoning string
		want            *process.Repeat
	}{
		{"three byte unit", "preamble" + strings.Repeat("R? ", 40), &process.Repeat{Unit: 3, Count: 40}},
		{"single byte unit", "preamble" + strings.Repeat("-", 9), &process.Repeat{Unit: 1, Count: 9}},
		{"long unit", "preamble" + strings.Repeat("the same sentence again. ", 6), &process.Repeat{Unit: 25, Count: 6}},
		{"too few repeats", "preamble" + strings.Repeat("R? ", 4), nil},
		{"repeat not at the end", strings.Repeat("R? ", 40) + "closing thought", nil},
		{"no repeat", "a plain chain of thought", nil},
		{"empty", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, r := serve(t, emptyReply(tc.reasoning, "stop"))
			if r.Error == nil || r.Error.Code != "no_answer" {
				t.Fatalf("scenario did not end without an answer: %+v", r.Error)
			}
			got := r.Trace[len(r.Trace)-1].ReasoningRepeat
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Fatalf("reasoningRepeat = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestReasoningTextReachesNeitherTheResponseTheRunRecordTheErrorNorTheLog(t *testing.T) {
	t.Parallel()
	const marker = "REASONING-MARKER-8f3a"
	for _, tc := range []struct {
		name  string
		model modelFunc
		fails bool
	}{
		{"no answer", emptyReply("thinking about "+marker, "stop"), true},
		{"answer after reasoning", func(context.Context, completion.Request) (completion.Result, error) {
			return completion.Result{Text: "answer", FinishReason: "stop", Reasoning: "thinking about " + marker}, nil
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body, r := serve(t, tc.model)
			if tc.fails != (status == http.StatusUnprocessableEntity) {
				t.Fatalf("scenario outcome wrong: status=%d %+v", status, r)
			}
			if len(r.Trace) == 0 || r.Trace[len(r.Trace)-1].ReasoningBytes == nil && tc.fails {
				t.Fatalf("scenario ran no judgement: %+v", r.Trace)
			}
			store := &recordStore{}
			var logs bytes.Buffer
			runs := workflow.NewRuns(store, 1, slog.New(slog.NewTextHandler(&logs, nil)))
			runs.Record(workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaWorkflow, Request: process.Request{Arguments: map[string]any{"message": "hello"}}, Response: r})
			runs.Close(context.Background())
			if len(store.writes) != 1 {
				t.Fatalf("scenario broken: %d records written", len(store.writes))
			}
			surfaces := map[string]string{"http body": string(body), "run record": string(store.writes[0].Content), "log": logs.String()}
			if r.Error != nil {
				surfaces["error message"] = r.Error.Message
			}
			for name, text := range surfaces {
				if strings.Contains(text, marker) {
					t.Errorf("reasoning text reached the %s: %s", name, text)
				}
			}
		})
	}
}

func distinctUnit(bytes int) string {
	var unit strings.Builder
	for i := 0; unit.Len() < bytes; i++ {
		unit.WriteString(fmt.Sprintf("%03d,", i))
	}
	return unit.String()[:bytes]
}

func TestTailRepeatEdgesAreReportedExactly(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reasoning string
		want            *process.Repeat
	}{
		{"exactly five repeats and nothing else", strings.Repeat("ab ", 5), &process.Repeat{Unit: 3, Count: 5}},
		{"five repeats after a preamble", "preamble" + strings.Repeat("ab ", 5), &process.Repeat{Unit: 3, Count: 5}},
		{"four repeats and nothing else", strings.Repeat("ab ", 4), nil},
		{"largest unit", "preamble" + strings.Repeat(distinctUnit(256), 5), &process.Repeat{Unit: 256, Count: 5}},
		{"largest unit and nothing else", strings.Repeat(distinctUnit(256), 6), &process.Repeat{Unit: 256, Count: 6}},
		{"unit one byte over the largest", "preamble" + strings.Repeat(distinctUnit(257), 5), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, r := serve(t, emptyReply(tc.reasoning, "stop"))
			if r.Error == nil || r.Error.Code != "no_answer" {
				t.Fatalf("scenario did not end without an answer: %+v", r.Error)
			}
			got := r.Trace[len(r.Trace)-1].ReasoningRepeat
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Fatalf("reasoningRepeat = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestReasoningRepeatIsReportedOnlyForNoAnswer(t *testing.T) {
	t.Parallel()
	repeating := "preamble" + strings.Repeat("R? ", 40)
	read := completion.Call{ID: "c1", Name: "read_node", Arguments: json.RawMessage(`{"id":90}`)}
	for _, tc := range []struct {
		name   string
		result completion.Result
		code   string
	}{
		{"answer", completion.Result{Text: "answer", FinishReason: "stop", Reasoning: repeating}, ""},
		{"length", completion.Result{FinishReason: "length", Reasoning: repeating}, "invalid_decision"},
		{"multiple calls", completion.Result{Calls: []completion.Call{read, read}, Reasoning: repeating}, "invalid_decision"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, r := serve(t, modelFunc(func(context.Context, completion.Request) (completion.Result, error) { return tc.result, nil }))
			if (tc.code == "") != (r.Error == nil) || (r.Error != nil && r.Error.Code != tc.code) {
				t.Fatalf("scenario outcome wrong: %+v", r.Error)
			}
			judged := 0
			for _, entry := range r.Trace {
				if entry.Kind != "judgement" {
					continue
				}
				judged++
				if entry.ReasoningBytes == nil || *entry.ReasoningBytes != len(repeating) || entry.ReasoningRepeat != nil {
					t.Errorf("judgement trace = %+v", entry)
				}
			}
			if judged == 0 {
				t.Fatal("scenario ran no judgement")
			}
		})
	}
}

func TestNonJudgementEntriesLeaveTheCallDiagnosticsOffTheWire(t *testing.T) {
	t.Parallel()
	temperature := 0.4
	_, body, r := serve(t, modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		return completion.Result{Text: "answer", FinishReason: "stop", Reasoning: "think", Temperature: &temperature}, nil
	}))
	if r.Status != "completed" {
		t.Fatalf("scenario did not complete: %+v", r)
	}
	var wire struct {
		Trace []map[string]any `json:"trace"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	judgements, others := 0, 0
	for _, entry := range wire.Trace {
		_, bytes := entry["reasoningBytes"]
		_, finish := entry["finishReason"]
		_, temp := entry["temperature"]
		_, repeat := entry["reasoningRepeat"]
		if entry["kind"] == "judgement" {
			judgements++
			if !bytes || !finish || !temp || repeat {
				t.Errorf("judgement entry keys wrong: %v", entry)
			}
			continue
		}
		others++
		if bytes || finish || temp || repeat {
			t.Errorf("%v entry carries call diagnostics: %v", entry["kind"], entry)
		}
	}
	if judgements == 0 || others == 0 {
		t.Fatalf("scenario lacked both entry kinds: %d judgements, %d others", judgements, others)
	}
}
