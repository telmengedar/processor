package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

func twoRecalled(g *graph) *boundedRecallGraph {
	return &boundedRecallGraph{graph: g, rows: []loop.Candidate{{ID: 93, Content: "second-sentinel"}, {ID: 91, Content: "memory-sentinel"}}}
}

func recalledByKey(trace []process.Trace) map[string][]int64 {
	recalled := map[string][]int64{}
	for _, row := range trace {
		if row.Recalled != nil {
			recalled[row.Key] = row.Recalled
		}
	}
	return recalled
}

func TestTraceListsRecalledIDsOnActionAndSelectedToolRecallRows(t *testing.T) {
	t.Parallel()
	for name, fixture := range map[string]struct {
		blueprint func(*testing.T) process.Blueprint
		process   string
	}{
		"version 1": {func(*testing.T) process.Blueprint { return gangolfChat("knowledge") }, "Gangolf Chat"},
		"version 2": {v2Blueprint, "Gangolf Chat v2"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, _ := authored(t, fixture.blueprint(t))
			calls := 0
			m := modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
				calls++
				if calls == 1 {
					return completion.Result{Calls: []completion.Call{{ID: "c", Name: "recall", Arguments: json.RawMessage(`{"query":"more"}`)}}, FinishReason: "tool_calls"}, nil
				}
				return completion.Result{Text: "ACCEPT", FinishReason: "stop"}, nil
			})
			r := (&process.Engine{Graph: twoRecalled(g), Model: m}).Run(context.Background(), process.Request{Process: fixture.process, Arguments: map[string]any{"message": "hi", "persona": 90}})
			if r.Status != "completed" {
				t.Fatalf("run did not complete: %+v", r)
			}
			want := map[string][]int64{"recall_context": {93, 91}, "execute_tool": {93, 91}}
			if got := recalledByKey(r.Trace); !reflect.DeepEqual(got, want) {
				t.Fatalf("recalled ids = %v, want %v", got, want)
			}
		})
	}
}

func TestTraceKeepsRecalledIDsWhenTheRunEndsBadlyAfterTheRecall(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]struct {
		model func(context.CancelFunc) (completion.Result, error)
		code  string
	}{
		"model failure": {func(context.CancelFunc) (completion.Result, error) {
			return completion.Result{}, errors.New("down")
		}, "model_unavailable"},
		"cancellation": {func(cancel context.CancelFunc) (completion.Result, error) {
			cancel()
			return completion.Result{Calls: []completion.Call{{ID: "c", Name: "read_node", Arguments: json.RawMessage(`{"id":90}`)}}, FinishReason: "tool_calls"}, nil
		}, "process_cancelled"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, _ := authored(t, gangolfChat("knowledge"))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			m := modelFunc(func(context.Context, completion.Request) (completion.Result, error) { return end.model(cancel) })
			r := (&process.Engine{Graph: twoRecalled(g), Model: m}).Run(ctx, process.Request{Process: "Gangolf Chat", Arguments: map[string]any{"message": "hi", "persona": 90}})
			if r.Status != "failed" || r.Error == nil || r.Error.Code != end.code {
				t.Fatalf("run did not end as %s: %+v", end.code, r)
			}
			want := map[string][]int64{"recall_context": {93, 91}}
			if got := recalledByKey(r.Trace); !reflect.DeepEqual(got, want) {
				t.Fatalf("recalled ids = %v, want %v", got, want)
			}
		})
	}
}

func TestTraceKeepsRecalledIDsWhenTheRecallRowItselfFails(t *testing.T) {
	t.Parallel()
	b := gangolfChat("knowledge")
	for i, edge := range b.Edges {
		if edge.From == "recall_context" {
			b.Edges[i] = process.DraftEdge{From: "recall_context", To: "assess_situation", When: &process.Predicate{Path: "ok", Equals: false}}
		}
	}
	g, _ := authored(t, b)
	r := (&process.Engine{Graph: twoRecalled(g)}).Run(context.Background(), process.Request{Process: "Gangolf Chat", Arguments: map[string]any{"message": "hi", "persona": 90}})
	if r.Error == nil || r.Error.Code != "invalid_transition" {
		t.Fatalf("recall row did not fail on its transition: %+v", r)
	}
	if row := r.Trace[len(r.Trace)-1]; row.Key != "recall_context" || row.Outcome != "failed" || !slices.Equal(row.Recalled, []int64{93, 91}) {
		t.Fatalf("failed recall row lost its ids: %+v", row)
	}
}

func TestTraceRecalledIDsAreOnlyWhatBoundedRecallReturned(t *testing.T) {
	t.Parallel()
	rows := []loop.Candidate{{ID: 1001, Content: strings.Repeat("large", 1000)}, {ID: 1002, Content: "small"}}
	for name, tc := range map[string]struct {
		rows []loop.Candidate
		err  error
		want string
	}{
		"oversized row left out": {rows: rows, want: `"recalled":[1002]`},
		"nothing found":          {want: `"recalled":[]`},
		"recall failed":          {rows: rows, err: errors.New("down")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, r, _ := boundedRun(t, tc.rows, map[string]any{"query": "q", "maxBytes": 1024}, tc.err)
			if g.recalls != 1 {
				t.Fatalf("recall ran %d times", g.recalls)
			}
			first, second := string(mustJSON(t, r.Trace[0])), string(mustJSON(t, r.Trace[1]))
			if tc.want == "" && strings.Contains(first, `"recalled"`) || !strings.Contains(first, tc.want) {
				t.Fatalf("recall row = %s, want %q", first, tc.want)
			}
			if strings.Contains(second, `"recalled"`) {
				t.Fatalf("row without recall changed: %s", second)
			}
		})
	}
}
