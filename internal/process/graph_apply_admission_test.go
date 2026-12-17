package process_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func graphApplyBlueprint() process.Blueprint {
	return process.Blueprint{Version: 2, Name: "Graph apply fixture", Entry: "apply", Inputs: map[string]process.Declaration{"plan": {Type: "object"}}, Outputs: map[string]process.Declaration{"report": {Type: "object"}}, Nodes: []process.DraftNode{
		{Symbol: "root", Type: "knowledge", Name: "root", Body: "synthetic"},
		{Symbol: "writer", Type: "process-tool", Name: "writer", Body: map[string]any{"version": 2, "name": "graphApply", "description": "Apply synthetic plan.", "builtin": "graphApply", "schema": process.Schema{Type: "object", AdditionalProperties: true}, "graphWrite": map[string]any{"root": symbolic("root"), "types": []string{"fact"}}}},
		{Symbol: "apply", Type: "process-step", Name: "apply", Body: process.Step{Version: 2, Key: "apply", Kind: "action", Input: map[string]any{"plan": binding("argument", "plan")}, Exports: map[string]any{"report": binding("result", "value")}}},
		{Symbol: "done", Type: "process-step", Name: "done", Body: process.Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"report": binding("transport", "report")}}},
	}, Edges: []process.DraftEdge{{From: "writer", To: "apply", Role: "tool"}, {From: "apply", To: "done", Default: true}}}
}

func TestGraphApplyAuthoredDefinitionCompatibility(t *testing.T) {
	for _, mode := range []string{"valid", "missing", "emptyTypes", "duplicateTypes", "badRoot", "otherBuiltin", "memory"} {
		t.Run(mode, func(t *testing.T) {
			b := graphApplyBlueprint()
			body := b.Nodes[1].Body.(map[string]any)
			scope := body["graphWrite"].(map[string]any)
			switch mode {
			case "missing":
				delete(body, "graphWrite")
			case "emptyTypes":
				scope["types"] = []string{}
			case "duplicateTypes":
				scope["types"] = []string{"fact", "fact"}
			case "badRoot":
				scope["root"] = 999
			case "otherBuiltin":
				body["builtin"] = "select"
			case "memory":
				body["memory"] = map[string]any{"root": symbolic("root"), "anchor": symbolic("root"), "type": "fact"}
			}
			err := process.Validate(context.Background(), b)
			if (err == nil) != (mode == "valid") {
				t.Fatalf("mode=%s err=%v", mode, err)
			}
		})
	}
}

type graphApplyRunGraph struct {
	*graph
	calls  int
	status string
}

func (g *graphApplyRunGraph) ApplyGraph(_ context.Context, s process.GraphWriteScope, p process.GraphPlan) process.GraphApplyReport {
	g.calls++
	return process.GraphApplyReport{Status: g.status, Resolved: map[string]int64{"fact": 100}, Affected: []process.GraphIdentity{{Root: s.Root, Type: "fact", Key: "fact 1"}}}
}

func TestGraphApplyExecutionReturnsIssuedReport(t *testing.T) {
	for _, status := range []string{"COMPLETED", "UNKNOWN"} {
		t.Run(status, func(t *testing.T) {
			g := &graphApplyRunGraph{graph: newGraph(), status: status}
			b := graphApplyBlueprint()
			publication, err := process.Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			response := (&process.Engine{Graph: g}).Run(context.Background(), process.Request{ProcessID: publication.ProcessID, Arguments: map[string]any{"plan": map[string]any{"nodes": []any{map[string]any{"ref": "fact", "type": "fact", "key": "fact 1", "name": "fact 1"}}}}})
			if response.Error != nil || response.Status != "completed" || g.calls != 1 {
				t.Fatalf("%+v calls=%d", response, g.calls)
			}
			raw, err := json.Marshal(response.Output)
			if err != nil {
				t.Fatal(err)
			}
			var output struct {
				Report process.GraphApplyReport `json:"report"`
			}
			if json.Unmarshal(raw, &output) != nil || output.Report.Status != status || output.Report.Affected[0].Key != "fact 1" {
				t.Fatalf("%s", raw)
			}
		})
	}
}

func TestGraphApplyJudgementAdmissionDenied(t *testing.T) {
	b := graphApplyBlueprint()
	step := b.Nodes[2].Body.(process.Step)
	step.Kind = "judgement"
	b.Nodes[2].Body = step
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Synthetic prompt"})
	b.Edges = append(b.Edges, process.DraftEdge{From: "prompt", To: "apply", Role: "prompt"})
	err := process.Validate(context.Background(), b)
	if err == nil || !strings.Contains(err.Error(), "deterministic action only") {
		t.Fatalf("wrong refusal: %v", err)
	}
	tool := b.Nodes[1].Body.(map[string]any)
	tool["builtin"] = "select"
	delete(tool, "graphWrite")
	if err := process.Validate(context.Background(), b); err != nil {
		t.Fatalf("judgement fixture has another admission failure: %v", err)
	}
}
