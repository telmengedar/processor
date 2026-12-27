package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/divoid"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

func boundedBlueprint(builtin string) process.Blueprint {
	return process.Blueprint{Version: 2, Name: "Bounded fixture", Entry: "lookup", Inputs: map[string]process.Declaration{"input": {Type: "object"}}, Outputs: map[string]process.Declaration{"result": {Type: "object"}}, Nodes: []process.DraftNode{
		{Symbol: "tool", Type: "process-tool", Name: "lookup", Body: process.Tool{Version: 2, Name: "lookup", Description: "Recall fixture memory.", Builtin: builtin, Schema: process.Schema{Type: "object", AdditionalProperties: true}}},
		{Symbol: "lookup", Type: "process-step", Name: "lookup", Body: map[string]any{"version": 2, "key": "lookup", "kind": "action", "input": binding("argument", "input"), "exports": map[string]any{"result": binding("result", "")}}},
		{Symbol: "done", Type: "process-step", Name: "done", Body: map[string]any{"version": 2, "key": "done", "kind": "return", "output": map[string]any{"result": binding("transport", "result")}}},
	}, Edges: []process.DraftEdge{{From: "tool", To: "lookup", Role: "tool"}, {From: "lookup", To: "done", Default: true}}}
}

func boundedRun(t *testing.T, rows []loop.Candidate, args map[string]any, graphError error) (*boundedRecallGraph, process.Response, map[string]any) {
	t.Helper()
	g, p := authored(t, boundedBlueprint("recall_bounded"))
	bg := &boundedRecallGraph{graph: g, rows: rows, err: graphError}
	r := (&process.Engine{Graph: bg}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"input": args}})
	if r.Status != "completed" {
		t.Fatalf("fixture did not return tool observation: %+v", r)
	}
	raw := mustJSON(t, r.Output["result"])
	var out map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&out); err != nil {
		t.Fatal(err)
	}
	return bg, r, out
}

func TestV2RecallBoundedInputValidationBeforeGraph(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{"query":"q"}`, `{"query":"q","maxBytes":null}`, `{"query":"q","maxBytes":"256"}`, `{"query":"q","maxBytes":true}`, `{"query":"q","maxBytes":256.1}`, `{"query":"q","maxBytes":1e999999999}`, `{"query":"q","maxBytes":1e-999999999}`, `{"query":"q","maxBytes":256.00000000000000001}`, `{"query":"q","maxBytes":255}`, `{"query":"q","maxBytes":-1}`, `{"query":"q","maxBytes":256,"unknown":1}`, `{"maxBytes":256}`, `{"query":" ","maxBytes":256}`, `{"query":"q","maxBytes":256,"filter":null}`, `{"query":"q","maxBytes":256,"filter":{}}`, `{"query":"q","maxBytes":256,"filter":{"count":1}}`, `{"query":"q","maxBytes":256,"filter":{"type":[]}}`,
	} {
		t.Run(raw, func(t *testing.T) {
			var args map[string]any
			decoder := json.NewDecoder(strings.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(&args); err != nil {
				t.Fatal(err)
			}
			g, r, out := boundedRun(t, nil, args, nil)
			if out["ok"] != false || g.recalls != 0 || len(r.Trace) != 2 || r.Trace[0].Error == nil || r.Trace[0].Error.Code != "tool_input" {
				t.Fatalf("invalid args dispatched: %+v calls=%d", r, g.recalls)
			}
		})
	}
	for _, value := range []json.Number{"256", "256.0", "2.56e2", "32768", "32769", "1048576", "1e30"} {
		g, _, out := boundedRun(t, nil, map[string]any{"query": "q", "maxBytes": value}, nil)
		if out["ok"] != true || g.recalls != 1 {
			t.Fatalf("valid integral bound rejected: %v", out)
		}
	}
}

func TestV2RecallBoundedWholeCandidatesAndEnvelopeBytes(t *testing.T) {
	t.Parallel()
	rows := []loop.Candidate{{ID: 1001, Type: "memory", Name: "完整", Content: "é🦊\"\\<>&", Substance: "separate", Similarity: .87, RootNodeID: 8, DirectSubjectID: 9, Created: true, Read: true, Sources: []loop.Source{{Rank: 2}}}}
	_, _, full := boundedRun(t, rows, map[string]any{"query": "q", "maxBytes": 32768}, nil)
	encoded, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	for _, delta := range []int{0, -1} {
		budget := len(encoded) + delta
		for {
			full["admission"].(map[string]any)["maxBytes"] = json.Number(fmt.Sprint(budget))
			encoded = mustJSON(t, full)
			next := len(encoded) + delta
			if next == budget {
				break
			}
			budget = next
		}
		_, _, out := boundedRun(t, rows, map[string]any{"query": "q", "maxBytes": budget}, nil)
		actual, err := json.Marshal(out)
		if err != nil || len(actual) > budget {
			t.Fatalf("budget exceeded: %d > %d err=%v", len(actual), budget, err)
		}
		admitted := out["value"].([]any)
		if delta == 0 && (len(admitted) != 1 || !reflect.DeepEqual(jsonNormalized(t, admitted), jsonNormalized(t, rows))) {
			t.Fatalf("exact-bound identity changed: %v", out)
		}
		if delta < 0 && len(admitted) != 0 {
			t.Fatalf("one byte over admitted: %v", out)
		}
	}
}

func jsonNormalized(t *testing.T, value any) any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var result any
	if err = json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestV2RecallBoundedSkipOversizedContinue(t *testing.T) {
	t.Parallel()
	rows := []loop.Candidate{{ID: 999999, Content: strings.Repeat("large", 10000)}}
	for i := 0; i < 8; i++ {
		rows = append(rows, loop.Candidate{ID: int64(100 + i), Content: "small", Similarity: float64(8-i) / 10})
	}
	g, _, out := boundedRun(t, rows, map[string]any{"query": "q", "maxBytes": 4096, "filter": map[string]any{"rootNodeId": []any{"900"}, "type": "fixture"}}, nil)
	admitted := out["value"].([]any)
	if len(admitted) != 8 || len(extractIDs(admitted)) != 8 || !reflect.DeepEqual(jsonNormalized(t, admitted), jsonNormalized(t, rows[1:])) {
		t.Fatalf("ranked whole rows changed: %v", out)
	}
	if g.request.Limit != 6 || !reflect.DeepEqual(g.request.Queries, []string{"q"}) || !reflect.DeepEqual(g.request.Filter, loop.Filter{"rootNodeId": {"900"}, "type": {"fixture"}}) {
		t.Fatalf("recall changed: %+v", g.request)
	}
	counts := out["admission"].(map[string]any)
	if counts["returned"] != json.Number("9") || counts["admitted"] != json.Number("8") || counts["excludedForBytes"] != json.Number("1") || len(counts) != 4 {
		t.Fatalf("wrong admission: %v", counts)
	}
	wire, _ := json.Marshal(out)
	if strings.Contains(string(wire), "999999") || strings.Contains(string(wire), "large") {
		t.Fatal("excluded data leaked")
	}
}

func extractIDs(rows []any) []any {
	ids := []any{}
	for _, r := range rows {
		ids = append(ids, r.(map[string]any)["ID"])
	}
	return ids
}

func TestV2RecallBoundedEmptyVersusAllExcluded(t *testing.T) {
	t.Parallel()
	for _, rows := range [][]loop.Candidate{nil, {}, {{ID: 91, Content: strings.Repeat("x", 400)}}} {
		_, _, out := boundedRun(t, rows, map[string]any{"query": "q", "maxBytes": 256}, nil)
		if value, ok := out["value"].([]any); !ok || len(value) != 0 {
			t.Fatalf("empty value not array: %v", out)
		}
		counts := out["admission"].(map[string]any)
		if counts["returned"] != json.Number(fmt.Sprint(len(rows))) || counts["excludedForBytes"] != counts["returned"] {
			t.Fatalf("empty/excluded conflated: %v", out)
		}
	}
	raw, err := json.Marshal(map[string]any{"ok": true, "value": []loop.Candidate{}, "admission": map[string]any{"returned": int64(math.MaxInt64), "admitted": int64(math.MaxInt64), "excludedForBytes": int64(math.MaxInt64), "maxBytes": 32768}})
	if err != nil || len(raw) > 256 {
		t.Fatalf("empty envelope exceeds minimum: %d %v", len(raw), err)
	}
}

func TestV2RecallBoundedErrorsAndCancellation(t *testing.T) {
	t.Parallel()
	for _, err := range []error{errors.New("private-body-must-not-leak"), context.Canceled} {
		g, r, out := boundedRun(t, []loop.Candidate{{ID: 91}}, map[string]any{"query": "q", "maxBytes": 512}, err)
		if out["ok"] != false || g.recalls != 1 || r.Trace[0].Error.Code != "tool_failed" || out["value"] != nil || out["admission"] != nil || strings.Contains(string(mustJSON(t, out)), "private-body") {
			t.Fatalf("graph error leaked success: %v", out)
		}
	}
	_, r, out := boundedRun(t, []loop.Candidate{{ID: 91, Similarity: math.Inf(1)}}, map[string]any{"query": "q", "maxBytes": 512}, nil)
	if out["ok"] != false || r.Trace[0].Error.Code != "tool_failed" {
		t.Fatalf("nonfinite candidate succeeded: %v", out)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestV2RecallBoundedImportExportAndLegacyRecallUnchanged(t *testing.T) {
	t.Parallel()
	b := boundedBlueprint("recall_bounded")
	encoded := mustJSON(t, b)
	var decoded process.Blueprint
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	g, p := authored(t, decoded)
	loaded, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
	if err != nil || loaded.Tools[p.Members["tool"]].Builtin != "recall_bounded" {
		t.Fatalf("builtin did not roundtrip: %v", err)
	}
	g, p = authored(t, boundedBlueprint("recall"))
	rows := []loop.Candidate{{ID: 91, Content: strings.Repeat("x", 1000)}}
	bg := &boundedRecallGraph{graph: g, rows: rows}
	r := (&process.Engine{Graph: bg}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"input": map[string]any{"query": "q", "maxBytes": 256, "ignored": "legacy"}}})
	if r.Status != "completed" || bg.request.Limit != 6 || bg.recalls != 1 {
		t.Fatalf("legacy execution changed: %+v", r)
	}
	out := r.Output["result"].(map[string]any)
	if out["admission"] != nil || !reflect.DeepEqual(jsonNormalized(t, out["value"]), jsonNormalized(t, rows)) {
		t.Fatal("legacy result changed")
	}
}

func TestV2RecallBoundedTransportAndJudgementBudget(t *testing.T) {
	t.Parallel()
	for _, padding := range []int{0, 17000, 33000} {
		b := boundedBlueprint("recall_bounded")
		lookup := draftBody(&b, "lookup")
		lookup["exports"].(map[string]any)["padding"] = strings.Repeat("p", padding)
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "prompt", Type: "process-prompt-template", Name: "inspect", Body: "Inspect whole memories."}, process.DraftNode{Symbol: "inspect", Type: "process-step", Name: "inspect", Body: process.Step{Version: 2, Key: "inspect", Kind: "judgement", Context: []process.ContextItem{{Key: "memories", Value: binding("transport", "result.value"), Required: true}, {Key: "padding", Value: binding("transport", "padding"), Required: true}}, Exports: map[string]any{"result": binding("transport", "result")}}})
		b.Edges[1].To = "inspect"
		b.Edges = append(b.Edges, process.DraftEdge{From: "prompt", To: "inspect", Role: "prompt"}, process.DraftEdge{From: "inspect", To: "done", Default: true})
		g, p := authored(t, b)
		rows := []loop.Candidate{{ID: 91, Content: "useful-complete-memory"}, {ID: 92, Content: strings.Repeat("oversized", 10000)}}
		bg := &boundedRecallGraph{graph: g, rows: rows}
		calls := 0
		model := modelFunc(func(_ context.Context, request completion.Request) (completion.Result, error) {
			calls++
			var data map[string]any
			if err := json.Unmarshal([]byte(request.Messages[1].Content), &data); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(jsonNormalized(t, data["memories"]), jsonNormalized(t, rows[:1])) {
				t.Fatalf("selected memory changed: %v", data)
			}
			return completion.Result{Text: "observed"}, nil
		})
		r := (&process.Engine{Graph: bg, Model: model, ContextBytes: 32 << 10}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"input": map[string]any{"query": "q", "maxBytes": 4096}}})
		if padding == 0 {
			if r.Status != "completed" || calls != 1 || !r.Trace[1].Context[0].Included || r.Trace[1].Context[0].Hash != process.Hash(string(mustJSON(t, rows[:1]))) {
				t.Fatalf("bounded memory not usable: %+v calls=%d", r, calls)
			}
		} else {
			want := "context_bound"
			if padding == 33000 {
				want = "transport_bound"
			}
			if r.Error == nil || r.Error.Code != want || calls != 0 {
				t.Fatalf("guard bypass: padding=%d %+v calls=%d", padding, r, calls)
			}
		}
	}
}

func TestV2RecallBoundedActualAdapterRequestParity(t *testing.T) {
	t.Parallel()
	g, p := authored(t, boundedBlueprint("recall_bounded"))
	calls := 0
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/api/nodes" || q.Get("query") != "synthetic q" || q.Get("count") != "6" || q.Get("fields") != "id,type,name,similarity,content,substance" || q.Get("type") != "memory" || q.Get("excludeName") != "processor-run%" || len(q) != 5 {
			t.Errorf("adapter changed: %s %s", r.Method, r.URL)
		}
		_, _ = w.Write([]byte(`{"result":[{"id":91,"type":"memory","name":"seed","similarity":0.87,"content":"complete body","substance":"separate"}]}`))
	}))
	defer fake.Close()
	adapter := divoid.NewClient(fake.URL, "synthetic-key", fake.Client(), nil)
	bg := &boundedRecallAdapterGraph{graph: g, adapter: adapter}
	r := (&process.Engine{Graph: bg}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"input": map[string]any{"query": "synthetic q", "maxBytes": 4096, "filter": map[string]any{"type": "memory"}}}})
	if r.Status != "completed" || calls != 1 {
		t.Fatalf("adapter execution failed: %+v calls=%d", r, calls)
	}
	result := jsonNormalized(t, r.Output["result"]).(map[string]any)
	row := result["value"].([]any)[0].(map[string]any)
	if row["Content"] != "complete body" || row["Substance"] != "separate" || row["ID"] != float64(91) || row["Similarity"] != .87 || row["RootNodeID"] != float64(0) || row["Sources"] != nil {
		t.Fatalf("adapter provenance changed: %v", row)
	}
}

func TestV2RecallBoundedV1BuiltinRejectedBeforePublication(t *testing.T) {
	t.Parallel()
	b := gangolfChat("knowledge")
	control := newGraph()
	if _, err := process.Import(context.Background(), control, b); err != nil || len(control.nodes) <= 1 {
		t.Fatalf("lawful v1 control did not import: err=%v nodes=%d", err, len(control.nodes))
	}
	changed := 0
	for i := range b.Nodes {
		tool, ok := b.Nodes[i].Body.(process.Tool)
		if ok && tool.Builtin == "recall" {
			tool.Builtin = "recall_bounded"
			b.Nodes[i].Body = tool
			changed++
		}
	}
	if changed != 1 {
		t.Fatalf("changed %d recall tools, want exactly one", changed)
	}
	target := newGraph()
	_, err := process.Import(context.Background(), target, b)
	var failure *process.Error
	if !errors.As(err, &failure) || failure.Code != "invalid_definition" || failure.Message != "bounded recall requires v2" || len(target.nodes) != 1 || target.recalls != 0 || len(target.publications) != 0 || len(target.edges) != 0 {
		t.Fatalf("bounded v1 builtin was not rejected before effects: err=%v nodes=%d recalls=%d publications=%d edges=%d", err, len(target.nodes), target.recalls, len(target.publications), len(target.edges))
	}
}

func TestV2RecallBoundedTakesABudgetAboveThirtyTwoKiB(t *testing.T) {
	t.Parallel()
	rows := []loop.Candidate{{ID: 1001, Type: "memory", Content: strings.Repeat("x", 20000)}}
	for _, budget := range []json.Number{"32769", "65536", "1e30", "9223372036854775808"} {
		g, _, out := boundedRun(t, rows, map[string]any{"query": "q", "maxBytes": budget}, nil)
		admission, _ := out["admission"].(map[string]any)
		if out["ok"] != true || g.recalls != 1 || admission["admitted"] != json.Number("1") {
			t.Fatalf("budget %s: %v", budget, out)
		}
	}
}
