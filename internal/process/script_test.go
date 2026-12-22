package process

import (
	"context"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"strings"
	"testing"
)

func publishWorkflow(t *testing.T, b Blueprint) (*draftGraph, Publication) {
	t.Helper()
	g := &draftGraph{nodes: map[int64]loop.Anchor{}}
	p, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	return g, p
}

type completionModel func(context.Context, completion.Request) (completion.Result, error)

func (f completionModel) Complete(ctx context.Context, r completion.Request) (completion.Result, error) {
	return f(ctx, r)
}

func terminalWorkflow(source string) Blueprint {
	return Blueprint{Version: 2, Name: "terminal", Entry: "run", Inputs: map[string]Declaration{"seed": {Type: "integer"}}, Outputs: map[string]Declaration{"value": {Type: "integer"}}, Nodes: []DraftNode{
		{Symbol: "run", Type: "process-step", Name: "run", Body: Step{Version: 2, Key: "run", Kind: "code", Input: map[string]any{"seed": map[string]any{"source": "argument", "path": "seed"}}, Exports: map[string]any{"value": map[string]any{"source": "local", "path": "result"}}}},
		{Symbol: "code", Type: "process-step-code", Name: "code", Body: source},
	}, Edges: []DraftEdge{{From: "code", To: "run", Role: "code"}}}
}

func TestScriptPublicationValidation(t *testing.T) {
	cases := []struct {
		name   string
		change func(*Blueprint)
	}{
		{"missing code", func(b *Blueprint) { b.Edges = nil }},
		{"duplicate code", func(b *Blueprint) {
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "code2", Type: "process-step-code", Name: "code2", Body: "pass"})
			b.Edges = append(b.Edges, DraftEdge{From: "code2", To: "run", Role: "code"})
		}},
		{"reserved result", func(b *Blueprint) {
			step := b.Nodes[0].Body.(Step)
			step.Input = map[string]any{"result": 1}
			b.Nodes[0].Body = step
		}},
		{"local input", func(b *Blueprint) {
			step := b.Nodes[0].Body.(Step)
			step.Input = map[string]any{"source": "local", "path": "x"}
			b.Nodes[0].Body = step
		}},
		{"exception input", func(b *Blueprint) {
			step := b.Nodes[0].Body.(Step)
			step.Input = map[string]any{"source": "exception", "path": ""}
			b.Nodes[0].Body = step
		}},
		{"visit lower", func(b *Blueprint) { b.MaxVisits = -1 }},
		{"judgements lower", func(b *Blueprint) { b.MaxJudgements = -1 }},
		{"dispatches lower", func(b *Blueprint) { b.MaxDispatches = -1 }},
		{"return code", func(b *Blueprint) {
			step := b.Nodes[0].Body.(Step)
			step.Kind = "return"
			step.Input = nil
			step.Exports = nil
			step.Output = map[string]any{"value": 1}
			b.Nodes[0].Body = step
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			b := terminalWorkflow("pass")
			test.change(&b)
			g := &draftGraph{nodes: map[int64]loop.Anchor{}}
			_, err := Import(context.Background(), g, b)
			if err == nil || len(g.nodes) != 0 {
				t.Fatalf("invalid publication caused writes: %v nodes=%d", err, len(g.nodes))
			}
		})
	}
}

func TestScriptPublicationIntegrity(t *testing.T) {
	for _, part := range []string{"code", "reference", "name"} {
		t.Run(part, func(t *testing.T) {
			g, pub := publishWorkflow(t, WorkflowRetryExample())
			switch part {
			case "code":
				id := pub.Members["check_code"]
				node := g.nodes[id]
				node.Content += "\n"
				g.nodes[id] = node
			case "reference":
				for i, e := range g.edges {
					if e.Source == pub.Members["check_code"] {
						g.edges[i].Source = pub.Members["pass_code"]
					}
				}
			case "name":
				for i, e := range g.edges {
					if strings.Contains(e.Context, "retry\"") {
						g.edges[i].Context = strings.ReplaceAll(e.Context, "retry", "again")
					}
				}
			}
			_, err := Load(context.Background(), g, Request{ProcessID: pub.ProcessID})
			if err == nil || asError(err, "").Code != "definition_changed" {
				t.Fatal(err)
			}
		})
	}
}
