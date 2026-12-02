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
	"sync/atomic"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ollama"
	"github.com/telmengedar/processor/internal/process"
)

func thinkingBlueprint() process.Blueprint {
	b := process.Blueprint{Version: 2, Name: "thinking test", Entry: "j0", Inputs: map[string]process.Declaration{"message": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}}
	selectors := []any{nil, false, true, "medium", "xhigh"}
	for i, value := range selectors {
		key, prompt := fmt.Sprint("j", i), fmt.Sprint("p", i)
		body := map[string]any{"version": 2, "kind": "judgement", "key": key}
		if i > 0 {
			body["thinking"] = value
		}
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: key, Type: "process-step", Name: key, Body: body}, process.DraftNode{Symbol: prompt, Type: "process-prompt-template", Name: prompt, Body: "task-" + key})
		b.Edges = append(b.Edges, process.DraftEdge{From: prompt, To: key, Role: "prompt"})
		if i > 0 {
			b.Edges = append(b.Edges, process.DraftEdge{From: fmt.Sprint("j", i-1), To: key, Default: true})
		}
	}
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "end", Type: "process-step", Name: "end", Body: process.Step{Version: 2, Key: "end", Kind: "return", Output: map[string]any{"reply": "done"}}})
	b.Edges = append(b.Edges, process.DraftEdge{From: "j4", To: "end", Default: true})
	return b
}

func TestV2ThinkingImportRoundTrip(t *testing.T) {
	b := thinkingBlueprint()
	printed, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var decoded process.Blueprint
	if err := json.Unmarshal(printed, &decoded); err != nil {
		t.Fatal(err)
	}
	g, p := authored(t, decoded)
	snapshot, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})
	if err != nil {
		t.Fatal(err)
	}
	wants := []string{"", `false`, `true`, `"medium"`, `"xhigh"`}
	for i, want := range wants {
		key := fmt.Sprint("j", i)
		step := snapshot.Steps[p.Members[key]]
		// Reserializing a resolved Step retains control presence and exact type.
		raw, err := json.Marshal(step)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		var stored map[string]json.RawMessage
		if err := json.Unmarshal([]byte(g.nodes[p.Members[key]].Content), &stored); err != nil {
			t.Fatal(err)
		}
		if string(fields["thinking"]) != want || string(stored["thinking"]) != want {
			t.Fatalf("%s: reserialized=%s stored=%s want=%s", key, fields["thinking"], stored["thinking"], want)
		}
	}
	for _, value := range []any{nil, 0, []any{}, map[string]any{}, "", " medium", "medium "} {
		bad := thinkingBlueprint()
		draftBody(&bad, "j1")["thinking"] = value
		g := newGraph()
		if _, err := process.Import(context.Background(), g, bad); err == nil || len(g.publications) != 0 || len(g.nodes) != 1 {
			t.Fatalf("invalid selector %v escaped staging: %v", value, err)
		}
	}
	for _, kind := range []string{"action", "return"} {
		bad := v2Blueprint(t)
		key := "recall_context"
		if kind == "return" {
			key = "return_draft"
		}
		// Both untouched fixtures are valid; only the new field is added.
		if _, err := process.Import(context.Background(), newGraph(), bad); err != nil {
			t.Fatalf("invalid control fixture: %v", err)
		}
		draftBody(&bad, key)["thinking"] = false
		g := newGraph()
		if _, err := process.Import(context.Background(), g, bad); err == nil || len(g.publications) != 0 {
			t.Fatalf("thinking on %s escaped staging", kind)
		}
	}
	// Existing v1 workflows cannot gain this capability through a false field.
	bad := process.GangolfChat("knowledge")
	draftBody(&bad, "assess_situation")["thinking"] = false
	g = newGraph()
	if _, err := process.Import(context.Background(), g, bad); err == nil || len(g.publications) != 0 {
		t.Fatal("v1 thinking escaped staging")
	}
}

func TestV2ThinkingStepIsolationNativeWire(t *testing.T) {
	g, p := authored(t, thinkingBlueprint())
	var wire []string
	show := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/show" {
			show++
			io.WriteString(w, `{"thinking":{"values":[false,true,"medium","xhigh"],"default":false}}`)
			return
		}
		var body struct {
			Think    json.RawMessage      `json:"think"`
			Messages []completion.Message `json:"messages"`
			Model    string               `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Model != "one-model" || len(body.Messages) != 2 || body.Messages[0].Role != "system" || body.Messages[0].Content != fmt.Sprint("task-j", len(wire)%5) || body.Messages[1].Role != "user" {
			t.Errorf("unexpected native request: %+v", body)
		}
		wire = append(wire, string(body.Think))
		io.WriteString(w, `{"message":{"content":"ok"},"done_reason":"stop"}`)
	}))
	defer srv.Close()
	e := &process.Engine{Graph: g, Model: ollama.NewClient(srv.URL, "one-model", "", loop.Sampling{}, srv.Client())}
	for range 2 {
		r := e.Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})
		if r.Error != nil || r.Output["reply"] != "done" || len(r.Trace) != 6 {
			t.Fatalf("execution failed: %+v", r)
		}
	}
	want := []string{"false", "false", "true", `"medium"`, `"xhigh"`}
	if !reflect.DeepEqual(wire, append(append([]string{}, want...), want...)) || show != 8 {
		t.Fatalf("wire=%v show=%d", wire, show)
	}
}

func TestV2ThinkingConcurrentEngineIsolation(t *testing.T) {
	g, p := authored(t, thinkingBlueprint())
	want := map[string]completion.Thinking{"task-j0": {}, "task-j1": completion.BoolThinking(false), "task-j2": completion.BoolThinking(true), "task-j3": completion.NamedThinking("medium"), "task-j4": completion.NamedThinking("xhigh")}
	var calls atomic.Int32
	e := &process.Engine{Graph: g, Model: modelFunc(func(_ context.Context, r completion.Request) (completion.Result, error) {
		calls.Add(1)
		if r.Thinking != want[r.Messages[0].Content] {
			t.Errorf("step selector leaked: %+v", r)
		}
		return completion.Result{Text: "ok"}, nil
	})}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			r := e.Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})
			if r.Error != nil || r.Output["reply"] != "done" {
				t.Errorf("run failed: %+v", r)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 30 {
		t.Fatalf("calls=%d", calls.Load())
	}
}

func TestV2ThinkingRepairUsesOwnSelector(t *testing.T) {
	b := checkedBlueprint(t)
	selectors := map[string]any{"assess_situation": true, "compose_response": false, "check_draft": "medium", "repair_response": "xhigh"}
	for key, value := range selectors {
		draftBody(&b, key)["thinking"] = value
	}
	g, p := authored(t, b)
	wants := []completion.Thinking{completion.BoolThinking(true), completion.BoolThinking(false), completion.NamedThinking("medium"), completion.NamedThinking("xhigh"), {}}
	texts := []string{"assessment", "draft", "repair needed", "repaired", "ACCEPT"}
	calls := 0
	m := modelFunc(func(_ context.Context, r completion.Request) (completion.Result, error) {
		if calls >= len(wants) || r.Thinking != wants[calls] {
			t.Fatalf("repair selector leaked at %d: %+v", calls, r.Thinking)
		}
		text := texts[calls]
		calls++
		return completion.Result{Text: text}, nil
	})
	r := (&process.Engine{Graph: g, Model: m}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message", "persona": 90}})
	if r.Error != nil || calls != 5 || !strings.Contains(fmt.Sprint(r.Output), "repaired") {
		t.Fatalf("repair did not occur: %+v calls=%d", r, calls)
	}
}
