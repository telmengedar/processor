package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

const uniqueSortSource = "def run(args):\n return sorted(set(args['items']))"

func codeToolNodes(source string) []DraftNode {
	return []DraftNode{
		{Symbol: "tool_source", Type: "process-tool-code", Name: "tool source", Body: source},
		{Symbol: "sorter", Type: "process-tool", Name: "sorter", Body: map[string]any{"version": 2, "name": "unique_sort", "description": "Sort distinct text values.", "schema": Schema{Type: "object", AdditionalProperties: true}, "code": map[string]any{"nodeRef": "tool_source"}}},
	}
}

func observationReturn() DraftNode {
	return DraftNode{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"observation": map[string]any{"source": "transport", "path": "observation"}}}}
}

func codeToolActionBlueprint(source string, input map[string]any) Blueprint {
	nodes := append(codeToolNodes(source),
		DraftNode{Symbol: "sort", Type: "process-step", Name: "sort", Body: Step{Version: 2, Key: "sort", Kind: "action", Input: input, Exports: map[string]any{"observation": map[string]any{"source": "result", "path": ""}}}},
		observationReturn())
	return Blueprint{Version: 2, Name: "Code tool action", Entry: "sort", Inputs: map[string]Declaration{"seed": {Type: "string"}}, Outputs: map[string]Declaration{"observation": {Type: "object"}}, Nodes: nodes,
		Edges: []DraftEdge{{From: "sorter", To: "sort", Role: "tool"}, {From: "sort", To: "finish", Default: true}}}
}

func runCodeTool(t *testing.T, p Python, b Blueprint, model completion.Model) Response {
	t.Helper()
	g, pub := publishWorkflow(t, b)
	return (&Engine{Graph: g, Python: p, Model: model}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"seed": "v"}})
}

func observationOf(t *testing.T, r Response) map[string]any {
	t.Helper()
	if r.Status != "completed" {
		t.Fatalf("run did not complete: %+v", r)
	}
	observation, ok := r.Output["observation"].(map[string]any)
	if !ok {
		t.Fatalf("no observation in %+v", r.Output)
	}
	return observation
}

func observedCode(t *testing.T, observation map[string]any) string {
	t.Helper()
	failure, ok := observation["error"].(*Error)
	if observation["ok"] != false || !ok {
		t.Fatalf("observation is not a failure: %+v", observation)
	}
	return failure.Code
}

func sortInput() map[string]any {
	return map[string]any{"items": []any{"bb", "a", "bb", "aa"}}
}

func toolPhases(r Response, step string) []ScriptPhase {
	for _, trace := range r.Trace {
		if trace.Key == step {
			return trace.Script
		}
	}
	return nil
}

func TestCodeToolNoSandboxNoExecution(t *testing.T) {
	t.Parallel()
	sentinel := filepath.Join(t.TempDir(), "sentinel")
	source := fmt.Sprintf("def run(args):\n open(%q, 'w').write('executed')\n return 1", sentinel)
	unavailable := Python{scriptExecutable: filepath.Join(t.TempDir(), "missing-python"), scriptLibraries: []string{}}
	r := runCodeTool(t, unavailable, codeToolActionBlueprint(source, sortInput()), nil)
	observation := observationOf(t, r)
	if code := observedCode(t, observation); code != "script_sandbox_unavailable" {
		t.Fatalf("observation code %q: %+v", code, observation)
	}
	phases := toolPhases(r, "sort")
	if len(phases) != 1 || phases[0].Phase != "tool" || phases[0].Outcome != "script_sandbox_unavailable" {
		t.Fatalf("the dispatch did not reach the sandbox: %+v", phases)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("the source ran without a sandbox: %v", err)
	}
}

func importRefusal(t *testing.T, b Blueprint) *Error {
	t.Helper()
	_, err := Import(context.Background(), &draftGraph{nodes: map[int64]loop.Anchor{}}, b)
	var refusal *Error
	if !errors.As(err, &refusal) {
		t.Fatalf("definition was not refused: %v", err)
	}
	return refusal
}

func TestLoadCodeToolShape(t *testing.T) {
	t.Parallel()
	if _, err := Import(context.Background(), &draftGraph{nodes: map[int64]loop.Anchor{}}, codeToolActionBlueprint(uniqueSortSource, sortInput())); err != nil {
		t.Fatalf("control code tool did not import: %v", err)
	}
	for _, c := range []struct {
		name, field string
		change      func(*Blueprint)
	}{
		{"builtin and code", "code", func(b *Blueprint) { b.Nodes[1].Body.(map[string]any)["builtin"] = "select" }},
		{"memory and code", "code", func(b *Blueprint) {
			b.Nodes[1].Body.(map[string]any)["memory"] = map[string]any{"root": memberRef("tool_source"), "anchor": memberRef("tool_source"), "type": "fixture"}
		}},
		{"graphRead and code", "code", func(b *Blueprint) {
			b.Nodes[1].Body.(map[string]any)["graphRead"] = map[string]any{"root": memberRef("tool_source"), "maxNodes": 1}
		}},
		{"graphWrite and code", "code", func(b *Blueprint) {
			b.Nodes[1].Body.(map[string]any)["graphWrite"] = map[string]any{"root": memberRef("tool_source"), "types": []string{"fixture"}}
		}},
		{"code naming a non-member", "code", func(b *Blueprint) { b.Nodes[1].Body.(map[string]any)["code"] = 4242 }},
		{"code naming a step member", "code", func(b *Blueprint) { b.Nodes[1].Body.(map[string]any)["code"] = memberRef("sort") }},
		{"code naming a step source member", "code", func(b *Blueprint) { b.Nodes[0].Type = "process-step-code" }},
		{"blank source", "", func(b *Blueprint) { b.Nodes[0].Body = "  \n" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			b := codeToolActionBlueprint(uniqueSortSource, sortInput())
			c.change(&b)
			refusal := importRefusal(t, b)
			if where, _ := refusal.Location(); refusal.Code != "invalid_definition" || where.Field != c.field {
				t.Fatalf("refused as %s at field %q, want invalid_definition at %q: %v", refusal.Code, where.Field, c.field, refusal)
			}
		})
	}
	t.Run("code on version 1", func(t *testing.T) {
		t.Parallel()
		b := SelectExample()
		b.Nodes[0].Body = map[string]any{"version": 1, "name": "passthrough", "description": "Pass supplied text through.", "schema": Schema{Type: "object", AdditionalProperties: true}, "code": memberRef("transform")}
		refusal := importRefusal(t, b)
		if where, _ := refusal.Location(); refusal.Code != "invalid_definition" || where.Field != "code" {
			t.Fatalf("refused as %s at field %q: %v", refusal.Code, where.Field, refusal)
		}
	})
	t.Run("tool source member in a version 1 definition", func(t *testing.T) {
		t.Parallel()
		load := func(withSource bool) error {
			g := &draftGraph{nodes: map[int64]loop.Anchor{}}
			step := `{"version":1,"key":"done","kind":"return","output":{"y":{"source":"input","path":"x"}}}`
			d := Definition{Version: 1, Entry: 2, Inputs: map[string]Declaration{"x": {Type: "string"}}, Outputs: map[string]Declaration{"y": {Type: "string"}}, Members: []Member{{ID: 2, SHA256: Hash(step)}}, TransitionsSHA256: TransitionHash(nil)}
			g.nodes[2] = loop.Anchor{ID: 2, Type: "process-step", Name: "done", Content: step}
			if withSource {
				d.Members = append(d.Members, Member{ID: 3, SHA256: Hash(uniqueSortSource)})
				g.nodes[3] = loop.Anchor{ID: 3, Type: "process-tool-code", Name: "source", Content: uniqueSortSource}
			}
			root, _ := json.Marshal(d)
			g.nodes[1] = loop.Anchor{ID: 1, Type: "process", Name: "v1", Content: string(root)}
			_, err := Load(context.Background(), g, Request{ProcessID: 1})
			return err
		}
		if err := load(false); err != nil {
			t.Fatalf("control version 1 definition did not load: %v", err)
		}
		var refusal *Error
		if err := load(true); !errors.As(err, &refusal) || refusal.Code != "invalid_definition" {
			t.Fatalf("a tool source member in version 1 was not refused: %v", err)
		}
	})
}
