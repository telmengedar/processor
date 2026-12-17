package process_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func graphListBlueprint() process.Blueprint {
	b := graphApplyBlueprint()
	b.Name = "Graph listing"
	body := b.Nodes[1].Body.(map[string]any)
	delete(body, "graphWrite")
	body["builtin"] = "graphList"
	body["name"] = "graphList"
	body["graphRead"] = map[string]any{"root": symbolic("root"), "maxNodes": 1000}
	return b
}

func TestGraphListAdmissionCompatibility(t *testing.T) {
	for _, mode := range []string{"valid", "missing", "root", "max", "other", "write", "judgement"} {
		t.Run(mode, func(t *testing.T) {
			b := graphListBlueprint()
			body := b.Nodes[1].Body.(map[string]any)
			scope := body["graphRead"].(map[string]any)
			switch mode {
			case "missing":
				delete(body, "graphRead")
			case "root":
				scope["root"] = 999
			case "max":
				scope["maxNodes"] = 0
			case "other":
				body["builtin"] = "select"
			case "write":
				body["graphWrite"] = map[string]any{"root": symbolic("root"), "types": []string{"fact"}}
			case "judgement":
				step := b.Nodes[2].Body.(process.Step)
				step.Kind = "judgement"
				b.Nodes[2].Body = step
				b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Synthetic prompt"})
				b.Edges = append(b.Edges, process.DraftEdge{From: "prompt", To: "apply", Role: "prompt"})
			}
			err := process.Validate(context.Background(), b)
			if (err == nil) != (mode == "valid") {
				t.Fatalf("%s: %v", mode, err)
			}
			if mode == "judgement" {
				if !strings.Contains(err.Error(), "graphList is deterministic action only") {
					t.Fatalf("wrong gate: %v", err)
				}
				body["builtin"] = "select"
				delete(body, "graphRead")
				if err := process.Validate(context.Background(), b); err != nil {
					t.Fatalf("otherwise-invalid judgement: %v", err)
				}
			}
		})
	}
}

type listRuntimeGraph struct {
	*graph
	calls int
}

func (g *listRuntimeGraph) ListGraph(context.Context, process.GraphReadScope, process.GraphListQuery) (process.GraphListResult, error) {
	g.calls++
	return process.GraphListResult{Nodes: []process.GraphListNode{}, Count: 0}, nil
}

func TestGraphListRuntimeArgumentSetBeforeReader(t *testing.T) {
	for _, mode := range []string{"valid", "zero", "extra"} {
		t.Run(mode, func(t *testing.T) {
			g := &listRuntimeGraph{graph: newGraph()}
			b := graphListBlueprint()
			b.Inputs = map[string]process.Declaration{"fixture": {Type: "string"}}
			args := map[string]any{"query": map[string]any{"type": "fact"}}
			if mode == "zero" {
				args = map[string]any{}
			}
			if mode == "extra" {
				args["extra"] = true
			}
			step := b.Nodes[2].Body.(process.Step)
			step.Input = args
			step.Exports = map[string]any{"report": binding("result", "")}
			b.Nodes[2].Body = step
			published, err := process.Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			response := (&process.Engine{Graph: g}).Run(context.Background(), process.Request{ProcessID: published.ProcessID, Arguments: map[string]any{"fixture": "synthetic"}})
			if response.Error != nil || response.Status != "completed" {
				t.Fatalf("fixture did not return visible tool result: %+v", response)
			}
			raw, err := json.Marshal(response.Output)
			if err != nil {
				t.Fatal(err)
			}
			var output struct {
				Report struct {
					OK    bool           `json:"ok"`
					Error *process.Error `json:"error"`
				} `json:"report"`
			}
			if err := json.Unmarshal(raw, &output); err != nil {
				t.Fatal(err)
			}
			if mode == "valid" {
				if !output.Report.OK || g.calls != 1 {
					t.Fatalf("valid control: %s calls=%d", raw, g.calls)
				}
			} else if output.Report.OK || output.Report.Error == nil || output.Report.Error.Code != "scope" || g.calls != 0 {
				t.Fatalf("argument set reached reader or wrong boundary: %s calls=%d", raw, g.calls)
			}
		})
	}
}
