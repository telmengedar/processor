//go:build integration

package process

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
)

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

func TestCodeToolIsolationDenials(t *testing.T) {
	p := sandboxPython(t)
	p.Sandbox = SandboxLandlock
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
