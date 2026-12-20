package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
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

func codeToolSelectedBlueprint(source string) Blueprint {
	selection := map[string]any{"kind": map[string]any{"source": "result", "path": "kind"}, "toolId": map[string]any{"source": "result", "path": "toolId"}, "args": map[string]any{"source": "result", "path": "args"}}
	carried := func(path string) any { return map[string]any{"source": "transport", "path": path} }
	nodes := append(codeToolNodes(source),
		DraftNode{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Pick."},
		DraftNode{Symbol: "dispatch_tool", Type: "process-tool", Name: "dispatch_tool", Body: Tool{Version: 2, Name: "dispatch", Description: "Dispatch.", Builtin: "execute_selected_tool", Schema: Schema{Type: "object", Properties: map[string]Schema{"selection": {Type: "object", AdditionalProperties: true}, "capability": {Type: "string"}}, Required: []string{"selection", "capability"}}}},
		DraftNode{Symbol: "pick", Type: "process-step", Name: "pick", Body: Step{Version: 2, Key: "pick", Kind: "judgement", Input: map[string]any{}, Exports: map[string]any{"selection": selection, "capability": map[string]any{"source": "result", "path": "capability"}}}},
		DraftNode{Symbol: "run", Type: "process-step", Name: "run", Body: Step{Version: 2, Key: "run", Kind: "action", Input: map[string]any{"selection": carried("selection"), "capability": carried("capability")}, Exports: map[string]any{"observation": map[string]any{"source": "result", "path": "observation"}}}},
		observationReturn())
	return Blueprint{Version: 2, Name: "Code tool selected", Entry: "pick", Inputs: map[string]Declaration{"seed": {Type: "string"}}, Outputs: map[string]Declaration{"observation": {Type: "object"}}, Nodes: nodes,
		Edges: []DraftEdge{{From: "prompt", To: "pick", Role: "prompt"}, {From: "sorter", To: "pick", Role: "tool"}, {From: "dispatch_tool", To: "run", Role: "tool"}, {From: "pick", To: "run", Default: true}, {From: "run", To: "finish", Default: true}}}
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

func TestCodeToolActionPathRunsInSandbox(t *testing.T) {
	p := sandboxPython(t)
	r := runCodeTool(t, p, codeToolActionBlueprint(uniqueSortSource, sortInput()), nil)
	observation := observationOf(t, r)
	if observation["ok"] != true || !reflect.DeepEqual(observation["value"], []any{"a", "aa", "bb"}) {
		t.Fatalf("unexpected observation: %+v", observation)
	}
	phases := toolPhases(r, "sort")
	if len(phases) != 1 || phases[0].Phase != "tool" || phases[0].Hash != Hash(uniqueSortSource) || phases[0].Outcome != "completed" {
		t.Fatalf("unexpected script trace: %+v", phases)
	}
}

func TestCodeToolSelectedPathRunsInSandbox(t *testing.T) {
	p := sandboxPython(t)
	model := completionModel(func(context.Context, completion.Request) (completion.Result, error) {
		return completion.Result{Calls: []completion.Call{{ID: "call", Name: "unique_sort", Arguments: json.RawMessage(`{"items":["bb","a","bb","aa"]}`)}}}, nil
	})
	r := runCodeTool(t, p, codeToolSelectedBlueprint(uniqueSortSource), model)
	observation := observationOf(t, r)
	if observation["ok"] != true || !reflect.DeepEqual(observation["value"], []any{"a", "aa", "bb"}) {
		t.Fatalf("unexpected observation: %+v", observation)
	}
	phases := toolPhases(r, "run")
	if len(phases) != 1 || phases[0].Phase != "tool" || phases[0].Hash != Hash(uniqueSortSource) || phases[0].Outcome != "completed" {
		t.Fatalf("unexpected script trace: %+v", phases)
	}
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

func TestCodeToolIsolationDenials(t *testing.T) {
	p := sandboxPython(t)
	sentinel := filepath.Join(t.TempDir(), "sentinel")
	if err := os.WriteFile(sentinel, []byte("public-test-sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	socket, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	port := socket.Addr().(*net.TCPAddr).Port
	denied := fmt.Sprintf("import socket,os\ndef run(args):\n denied=[]\n for f in [lambda:open(%q).read(),lambda:socket.create_connection(('127.0.0.1',%d),.2),lambda:open('/usr/bin/written','w'),lambda:os.fork()]:\n  try:f();denied.append(False)\n  except OSError:denied.append(True)\n return denied", sentinel, port)
	observation := observationOf(t, runCodeTool(t, p, codeToolActionBlueprint(denied, sortInput()), nil))
	values, ok := observation["value"].([]any)
	if observation["ok"] != true || !ok || len(values) != 4 {
		t.Fatalf("the denial probe did not run: %+v", observation)
	}
	for _, value := range values {
		if value != true {
			t.Fatalf("sandbox escape: %+v", observation)
		}
	}
	for name, source := range map[string]string{
		"read":  fmt.Sprintf("def run(args):\n return open(%q).read()", sentinel),
		"write": "def run(args):\n open('/usr/bin/written', 'w')\n return 1",
		"fork":  "import os\ndef run(args):\n os.fork()\n return 1",
	} {
		if code := observedCode(t, observationOf(t, runCodeTool(t, p, codeToolActionBlueprint(source, sortInput()), nil))); code != "script_failed" {
			t.Errorf("%s denial surfaced as %q", name, code)
		}
	}
}

func TestCodeToolProtocol(t *testing.T) {
	p := sandboxPython(t)
	for name, source := range map[string]string{
		"missing run":                   "x = 1",
		"non-JSON value":                "def run(args):\n return {1, 2}",
		"exception":                     "def run(args):\n raise ValueError('boom')",
		"non-finite":                    "def run(args):\n return float('nan')",
		"syntax error":                  "def run(args) return",
		"forged reply without value":    "import os, sys\nprint('{\"other\":1}')\nsys.stdout.flush()\nos._exit(0)",
		"forged reply with extra field": "import os, sys\nprint('{\"value\":1,\"other\":2}')\nsys.stdout.flush()\nos._exit(0)",
		"output after the reply":        "import atexit\natexit.register(lambda: print('{\"late\":1}'))\ndef run(args):\n return 1",
	} {
		t.Run(name, func(t *testing.T) {
			if code := observedCode(t, observationOf(t, runCodeTool(t, p, codeToolActionBlueprint(source, sortInput()), nil))); code != "script_failed" {
				t.Fatalf("surfaced as %q", code)
			}
		})
	}
	t.Run("argument named result", func(t *testing.T) {
		r := runCodeTool(t, p, codeToolActionBlueprint("def run(args):\n return args['result']", map[string]any{"result": "kept"}), nil)
		observation := observationOf(t, r)
		if observation["ok"] != true || observation["value"] != "kept" {
			t.Fatalf("a tool argument named result was not passed through: %+v", observation)
		}
	})
	t.Run("a reply followed by no further output", func(t *testing.T) {
		observation := observationOf(t, runCodeTool(t, p, codeToolActionBlueprint("def run(args):\n return 1", sortInput()), nil))
		if observation["ok"] != true || fmt.Sprint(observation["value"]) != "1" {
			t.Fatalf("a clean reply was not an ok observation: %+v", observation)
		}
	})
	t.Run("null value", func(t *testing.T) {
		observation := observationOf(t, runCodeTool(t, p, codeToolActionBlueprint("def run(args):\n return None", sortInput()), nil))
		if value, present := observation["value"]; observation["ok"] != true || !present || value != nil {
			t.Fatalf("a null return was not an ok observation: %+v", observation)
		}
	})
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
