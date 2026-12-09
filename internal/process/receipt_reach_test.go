package process_test

import (
	"context"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
)

type reachStep struct {
	key     string
	write   string
	exports map[string]any
}

func reachBlueprint(steps []reachStep, output map[string]any) process.Blueprint {
	base := memoryBlueprint()
	b := process.Blueprint{Version: 2, Name: "Receipt reach fixture", Entry: steps[0].key, Inputs: map[string]process.Declaration{"text": {Type: "string"}}, Outputs: map[string]process.Declaration{"hash": {Type: "string"}}}
	for _, node := range base.Nodes {
		if node.Symbol == "root" || node.Symbol == "anchor" || node.Symbol == "memory" {
			b.Nodes = append(b.Nodes, node)
		}
	}
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "pass_template", Type: "process-prompt-template", Name: "pass", Body: "Pass."})
	previous := ""
	for _, s := range steps {
		step := process.Step{Version: 2, Key: s.key, Kind: "judgement", Exports: s.exports}
		if s.write != "" {
			step.Kind = "action"
			step.Input = map[string]any{"text": s.write}
			b.Edges = append(b.Edges, process.DraftEdge{From: "memory", To: s.key, Role: "tool"})
		} else {
			b.Edges = append(b.Edges, process.DraftEdge{From: "pass_template", To: s.key, Role: "prompt"})
		}
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: s.key, Type: "process-step", Name: s.key, Body: step})
		if previous != "" {
			b.Edges = append(b.Edges, process.DraftEdge{From: previous, To: s.key, Default: true})
		}
		previous = s.key
	}
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "done", Type: "process-step", Name: "done", Body: process.Step{Version: 2, Key: "done", Kind: "return", Output: output}})
	b.Edges = append(b.Edges, process.DraftEdge{From: previous, To: "done", Default: true})
	return b
}

func runReach(t *testing.T, b process.Blueprint) (process.Response, int) {
	t.Helper()
	g := &memoryGraph{graph: newGraph()}
	p, err := process.Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	m := modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		return completion.Result{Text: "reply"}, nil
	})
	return (&process.Engine{Graph: g, Model: m}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"text": "unused"}}), g.writes
}

func TestReceiptLatestReach(t *testing.T) {
	t.Parallel()
	latest := map[string]any{"hash": binding("receipt", "latest.contentHash")}
	forward := func(from string) map[string]any { return map[string]any{"saved": binding(from, "latest")} }
	cases := []struct {
		name   string
		steps  []reachStep
		output map[string]any
		hash   string
		writes int
	}{
		{"a step sees its own write in its exports", []reachStep{{key: "w1", write: "one", exports: map[string]any{"saved": binding("receipt", "latest")}}}, map[string]any{"hash": binding("transport", "saved.contentHash")}, "one", 1},
		{"the step after a write sees it", []reachStep{{key: "w1", write: "one", exports: map[string]any{}}}, latest, "one", 1},
		{"a write two steps back is gone unless forwarded", []reachStep{{key: "w1", write: "one", exports: map[string]any{}}, {key: "p1", exports: map[string]any{}}}, latest, "", 1},
		{"a forwarded receipt reaches the step after the forwarder", []reachStep{{key: "w1", write: "one", exports: forward("receipt")}, {key: "p1", exports: map[string]any{"kept": binding("transport", "saved")}}}, latest, "one", 1},
		{"a forwarded receipt comes after the step's own write", []reachStep{{key: "w1", write: "one", exports: forward("receipt")}, {key: "w2", write: "two", exports: map[string]any{"kept": binding("transport", "saved")}}}, latest, "one", 2},
		{"a step's own write outranks the receipts it received", []reachStep{{key: "w1", write: "one", exports: forward("receipt")}, {key: "w2", write: "two", exports: map[string]any{"saved": binding("receipt", "latest")}}}, map[string]any{"hash": binding("transport", "saved.contentHash")}, "two", 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, writes := runReach(t, reachBlueprint(c.steps, c.output))
			if writes != c.writes {
				t.Fatalf("scenario did not happen: writes=%d want %d: %+v", writes, c.writes, r)
			}
			if c.hash == "" {
				if r.Status == "completed" || r.Error == nil || r.Error.Code != "invalid_binding" {
					t.Fatalf("receipt reached a step it must not reach: %+v", r)
				}
				return
			}
			if r.Status != "completed" || r.Output["hash"] != process.Hash(c.hash) {
				t.Fatalf("latest receipt is not the write of %q: %+v", c.hash, r)
			}
		})
	}
}
