package process_test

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
	"github.com/telmengedar/processor/internal/ollama"
	"github.com/telmengedar/processor/internal/openaicompat"
	"github.com/telmengedar/processor/internal/process"
)

type samplingStep struct {
	temperature, penalty any
}

var samplingSteps = []samplingStep{{}, {temperature: 0.3}, {temperature: 0.0}, {penalty: 0.3}, {temperature: 5.0, penalty: -2.0}, {penalty: 2.5}}

func samplingBlueprint(steps []samplingStep) process.Blueprint {
	b := process.Blueprint{Version: 2, Name: "sampling test", Entry: "s0", Inputs: map[string]process.Declaration{"message": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}}
	for i, s := range steps {
		key, prompt := fmt.Sprint("s", i), fmt.Sprint("p", i)
		body := map[string]any{"version": 2, "kind": "judgement", "key": key}
		if s.temperature != nil {
			body["temperature"] = s.temperature
		}
		if s.penalty != nil {
			body["frequencyPenalty"] = s.penalty
		}
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: key, Type: "process-step", Name: key, Body: body}, process.DraftNode{Symbol: prompt, Type: "process-prompt-template", Name: prompt, Body: "task-" + key})
		b.Edges = append(b.Edges, process.DraftEdge{From: prompt, To: key, Role: "prompt"})
		if i > 0 {
			b.Edges = append(b.Edges, process.DraftEdge{From: fmt.Sprint("s", i-1), To: key, Default: true})
		}
	}
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "end", Type: "process-step", Name: "end", Body: process.Step{Version: 2, Key: "end", Kind: "return", Output: map[string]any{"reply": "done"}}})
	b.Edges = append(b.Edges, process.DraftEdge{From: fmt.Sprint("s", len(steps)-1), To: "end", Default: true})
	return b
}

func floatOf(v any) *float64 {
	if v == nil {
		return nil
	}
	f := v.(float64)
	return &f
}

func TestJudgementStepSamplingReachesTheRequestAndTheTrace(t *testing.T) {
	g, p := authored(t, samplingBlueprint(samplingSteps))
	var sent []completion.Request
	m := modelFunc(func(_ context.Context, r completion.Request) (completion.Result, error) {
		sent = append(sent, r)
		return completion.Result{Text: "ok", Temperature: r.Temperature, FrequencyPenalty: r.FrequencyPenalty}, nil
	})
	r := (&process.Engine{Graph: g, Model: m}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})
	if r.Error != nil || len(sent) != len(samplingSteps) {
		t.Fatalf("run did not make every call: %+v calls=%d", r, len(sent))
	}
	for i, s := range samplingSteps {
		if !reflect.DeepEqual(sent[i].Temperature, floatOf(s.temperature)) || !reflect.DeepEqual(sent[i].FrequencyPenalty, floatOf(s.penalty)) {
			t.Errorf("step %d sent temperature %v penalty %v, want %v and %v", i, sent[i].Temperature, sent[i].FrequencyPenalty, s.temperature, s.penalty)
		}
		visit := r.Trace[i]
		if !reflect.DeepEqual(visit.Temperature, floatOf(s.temperature)) || !reflect.DeepEqual(visit.FrequencyPenalty, floatOf(s.penalty)) {
			t.Errorf("step %d trace records %v and %v, want %v and %v", i, visit.Temperature, visit.FrequencyPenalty, s.temperature, s.penalty)
		}
	}
}

func TestTraceRecordsWhatTheAdapterPutOnTheWire(t *testing.T) {
	g, p := authored(t, samplingBlueprint(samplingSteps[:2]))
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		io.WriteString(w, `{"message":{"content":"ok"},"done_reason":"stop"}`)
	}))
	defer srv.Close()
	temperature := 0.2
	e := &process.Engine{Graph: g, Model: ollama.NewClient(srv.URL, "m", "", loop.Sampling{Temperature: &temperature}, srv.Client())}
	r := e.Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})
	if r.Error != nil || len(bodies) != 2 {
		t.Fatalf("run failed: %+v bodies=%d", r, len(bodies))
	}
	if first := r.Trace[0]; first.Temperature == nil || *first.Temperature != 0.2 || first.FrequencyPenalty != nil || !strings.Contains(bodies[0], `"temperature":0.2`) || strings.Contains(bodies[0], "frequency_penalty") {
		t.Errorf("a step without sampling must show the deployment temperature and no penalty: %+v wire=%s", first, bodies[0])
	}
	if second := r.Trace[1]; second.Temperature == nil || *second.Temperature != 0.3 || !strings.Contains(bodies[1], `"temperature":0.3`) {
		t.Errorf("a step temperature must replace the deployment's on the wire and the trace: %+v wire=%s", second, bodies[1])
	}
	printed, _ := json.Marshal(r.Trace[0])
	if strings.Contains(string(printed), "frequencyPenalty") {
		t.Errorf("an unsent penalty must not appear in the trace: %s", printed)
	}
}

func TestV1JudgementStepTakesSampling(t *testing.T) {
	b := process.GangolfChat("knowledge")
	draftBody(&b, "assess_situation")["temperature"] = 0.4
	draftBody(&b, "assess_situation")["frequencyPenalty"] = 0.3
	g, p := authored(t, b)
	var sent []completion.Request
	m := modelFunc(func(_ context.Context, r completion.Request) (completion.Result, error) {
		sent = append(sent, r)
		return completion.Result{Text: "ok", FinishReason: "stop"}, nil
	})
	r := (&process.Engine{Graph: g, Model: m}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message", "persona": 90}})
	if r.Error != nil || len(sent) != 2 {
		t.Fatalf("run failed: %+v", r)
	}
	if !reflect.DeepEqual(sent[0].Temperature, floatOf(0.4)) || !reflect.DeepEqual(sent[0].FrequencyPenalty, floatOf(0.3)) || sent[1].Temperature != nil || sent[1].FrequencyPenalty != nil {
		t.Fatalf("v1 sampling leaked or was lost: %+v %+v", sent[0], sent[1])
	}
}

func TestSamplingFieldsAreValidatedOnImport(t *testing.T) {
	for _, field := range []string{"temperature", "frequencyPenalty"} {
		for _, value := range []any{"hot", true, []any{}, map[string]any{}} {
			bad := samplingBlueprint(samplingSteps[:1])
			draftBody(&bad, "s0")[field] = value
			g := newGraph()
			if _, err := process.Import(context.Background(), g, bad); err == nil || len(g.publications) != 0 {
				t.Errorf("%s %v escaped staging: %v", field, value, err)
			}
		}
	}
	negative := samplingBlueprint(samplingSteps[:1])
	draftBody(&negative, "s0")["temperature"] = -0.1
	g := newGraph()
	if _, err := process.Import(context.Background(), g, negative); err == nil || !strings.Contains(err.Error(), "temperature") || len(g.publications) != 0 {
		t.Errorf("a negative temperature escaped staging or the refusal does not name the key: %v", err)
	}
	for _, field := range []string{"temperature", "frequencyPenalty"} {
		for _, key := range []string{"recall_context", "return_draft"} {
			bad := v2Blueprint(t)
			if _, err := process.Import(context.Background(), newGraph(), bad); err != nil {
				t.Fatalf("invalid control fixture: %v", err)
			}
			draftBody(&bad, key)[field] = 0.3
			g := newGraph()
			if _, err := process.Import(context.Background(), g, bad); err == nil || !strings.Contains(err.Error(), "judgement") || len(g.publications) != 0 {
				t.Errorf("%s on %s escaped staging: %v", field, key, err)
			}
		}
		v1 := process.GangolfChat("knowledge")
		draftBody(&v1, "load_message")[field] = 0.3
		g := newGraph()
		if _, err := process.Import(context.Background(), g, v1); err == nil || len(g.publications) != 0 {
			t.Errorf("%s on a v1 action escaped staging: %v", field, err)
		}
	}
}

func TestSamplingSurvivesStorageAndExport(t *testing.T) {
	g, p := authored(t, samplingBlueprint(samplingSteps))
	snapshot, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})
	if err != nil {
		t.Fatal(err)
	}
	exported, _, err := process.Export(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range samplingSteps {
		key := fmt.Sprint("s", i)
		var body map[string]any
		for _, node := range exported.Nodes {
			if node.Symbol == key {
				raw, _ := json.Marshal(node.Body)
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Fatal(err)
				}
			}
		}
		if !reflect.DeepEqual(body["temperature"], s.temperature) || !reflect.DeepEqual(body["frequencyPenalty"], s.penalty) {
			t.Errorf("%s exported temperature %v and penalty %v, want %v and %v", key, body["temperature"], body["frequencyPenalty"], s.temperature, s.penalty)
		}
	}
	if _, err := process.Import(context.Background(), newGraph(), exported); err != nil {
		t.Fatalf("export does not import again: %v", err)
	}
}

func TestSamplingAndNoAnswerDiagnosticsSurviveTheAdapterAndEngine(t *testing.T) {
	for _, adapter := range []struct {
		name     string
		response string
		model    func(string, *http.Client) completion.Model
	}{
		{"ollama", `{"message":{"content":"","thinking":"abcabcabcabcabc"},"done_reason":"stop"}`, func(url string, client *http.Client) completion.Model {
			return ollama.NewClient(url, "m", "", loop.Sampling{}, client)
		}},
		{"openaicompat", `{"choices":[{"message":{"content":null,"reasoning":"abcabcabcabcabc"},"finish_reason":"stop"}]}`, func(url string, client *http.Client) completion.Model {
			return openaicompat.NewClient(url, "m", "", loop.Sampling{}, client)
		}},
	} {
		t.Run(adapter.name, func(t *testing.T) {
			g, p := authored(t, samplingBlueprint([]samplingStep{{temperature: 0.3, penalty: -2.0}}))
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				io.WriteString(w, adapter.response)
			}))
			defer srv.Close()
			r := (&process.Engine{Graph: g, Model: adapter.model(srv.URL, srv.Client())}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})
			if calls != 1 || r.Error == nil || r.Error.Code != "no_answer" || len(r.Trace) != 1 {
				t.Fatalf("scenario did not end without an answer after one call: calls=%d response=%+v", calls, r)
			}
			entry := r.Trace[0]
			if entry.Temperature == nil || *entry.Temperature != 0.3 || entry.FrequencyPenalty == nil || *entry.FrequencyPenalty != -2 {
				t.Fatalf("sampling lost: %+v", entry)
			}
			if entry.FinishReason != "stop" || entry.ReasoningBytes == nil || *entry.ReasoningBytes != 15 || entry.ReasoningRepeat == nil || entry.ReasoningRepeat.Unit != 3 || entry.ReasoningRepeat.Count != 5 {
				t.Fatalf("diagnostics lost: %+v", entry)
			}
			raw, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "abcabcabcabcabc") {
				t.Fatalf("reasoning text escaped: %s", raw)
			}
		})
	}
}

func TestSamplingExplicitNullIsRejectedBeforePublication(t *testing.T) {
	for _, version := range []int{1, 2} {
		for _, kind := range []string{"action", "judgement", "return"} {
			for _, field := range []string{"temperature", "frequencyPenalty"} {
				t.Run(fmt.Sprintf("v%d/%s/%s", version, kind, field), func(t *testing.T) {
					b := process.GangolfChat("knowledge")
					if version == 2 {
						b = v2Blueprint(t)
					}
					var host map[string]any
					for i, node := range b.Nodes {
						if node.Type != "process-step" {
							continue
						}
						raw, err := json.Marshal(node.Body)
						if err != nil {
							t.Fatal(err)
						}
						var body map[string]any
						if err := json.Unmarshal(raw, &body); err != nil {
							t.Fatal(err)
						}
						if body["kind"] == kind {
							host = body
							b.Nodes[i].Body = body
							break
						}
					}
					if host == nil {
						t.Fatalf("fixture has no %s step", kind)
					}
					if err := process.Validate(context.Background(), b); err != nil {
						t.Fatalf("unmodified fixture refused: %v", err)
					}
					host[field] = nil
					g := newGraph()
					_, err := process.Import(context.Background(), g, b)
					var failure *process.Error
					if !errors.As(err, &failure) || failure.Code != "invalid_definition" {
						t.Fatalf("explicit null accepted or wrong outcome: %v", err)
					}
					where, located := process.LocationOf(err)
					if !located || where.Field != field || !strings.Contains(failure.Message, field) {
						t.Fatalf("invalid key not identified: error=%v location=%+v", err, where)
					}
					if len(g.publications) != 0 {
						t.Fatalf("refused definition was published: %v", g.publications)
					}
				})
			}
		}
	}
}

func TestRunResponseSerializesCanonicalSamplingKeysAndKeepsZero(t *testing.T) {
	temperature, penalty := 0.0, 0.375
	status, raw, response := serve(t, modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		return completion.Result{Text: "answer", FinishReason: "stop", Temperature: &temperature, FrequencyPenalty: &penalty}, nil
	}))
	if status != http.StatusOK || response.Status != "completed" {
		t.Fatalf("run did not complete: status=%d response=%+v", status, response)
	}
	var wire struct {
		Trace []map[string]json.RawMessage `json:"trace"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	judgements := 0
	for _, entry := range wire.Trace {
		var kind string
		if err := json.Unmarshal(entry["kind"], &kind); err != nil {
			t.Fatal(err)
		}
		if _, wrong := entry["frequency_penalty"]; wrong {
			t.Fatalf("provider spelling escaped into run trace: %s", raw)
		}
		if kind != "judgement" {
			if _, present := entry["frequencyPenalty"]; present {
				t.Fatalf("non-judgement has penalty: %s", raw)
			}
			if _, present := entry["temperature"]; present {
				t.Fatalf("non-judgement has temperature: %s", raw)
			}
			continue
		}
		judgements++
		for key, want := range map[string]float64{"temperature": 0, "frequencyPenalty": 0.375} {
			value, present := entry[key]
			if !present {
				t.Fatalf("canonical %s missing from judgement trace: %s", key, raw)
			}
			var got float64
			if err := json.Unmarshal(value, &got); err != nil || got != want {
				t.Fatalf("%s=%s, want %v: %v", key, value, want, err)
			}
		}
	}
	if judgements != 2 {
		t.Fatalf("scenario did not serialize both judgements: %d body=%s", judgements, raw)
	}
}
