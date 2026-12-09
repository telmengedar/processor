package main

import "github.com/telmengedar/processor/internal/process"

func formsShowcase() process.Blueprint {
	bind := func(source, path string) map[string]any { return map[string]any{"source": source, "path": path} }
	return process.Blueprint{
		Version: 2,
		Name:    "Forms showcase",
		Entry:   "clarify",
		Inputs:  map[string]process.Declaration{"text": {Type: "string"}},
		Outputs: map[string]process.Declaration{"saved": {Type: "object"}},
		Nodes: []process.DraftNode{
			{Symbol: "notes_root", Type: "memory-root", Name: "notes_root", Body: "The root every remembered note is stored under."},
			{Symbol: "notes_anchor", Type: "memory-anchor", Name: "notes_anchor", Body: "The node a remembered note is attached to."},
			{Symbol: "ask_tool", Type: "process-tool", Name: "ask_tool", Body: process.AskTool()},
			{Symbol: "remember_tool", Type: "process-tool", Name: "remember_tool", Body: map[string]any{
				"version": 2, "name": "remember", "description": "Store a short note in memory.",
				"schema":  process.Schema{Type: "object", Properties: map[string]process.Schema{"text": {Type: "string"}}, Required: []string{"text"}},
				"builtin": "memorize", "memory": map[string]any{"root": map[string]any{"nodeRef": "notes_root"}, "anchor": map[string]any{"nodeRef": "notes_anchor"}, "type": "fixture-note"},
			}},
			{Symbol: "pass_code", Type: "process-step-code", Name: "pass_code", Body: "def execute(context): return {'mode':'result','value':None}"},
			{Symbol: "clarify", Type: "process-step", Name: "clarify", Body: process.Step{Version: 2, Key: "clarify", Kind: "action", Input: map[string]any{"question": bind("argument", "text")}, Exports: map[string]any{"answer": bind("result", "value")}}},
			{Symbol: "remember", Type: "process-step", Name: "remember", Body: process.Step{Version: 2, Key: "remember", Kind: "action", Input: map[string]any{"text": bind("argument", "text")}, Exports: map[string]any{"saved": bind("receipt", "latest")}}},
			{Symbol: "tidy", Type: "process-step", Name: "tidy", Body: process.Step{Version: 2, Key: "tidy", Kind: "code", Input: map[string]any{"saved": bind("transport", "saved")}, Exports: map[string]any{"saved": bind("local", "saved")}}},
			{Symbol: "finish", Type: "process-step", Name: "finish", Body: process.Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"saved": bind("transport", "saved")}}},
		},
		Edges: []process.DraftEdge{
			{From: "ask_tool", To: "clarify", Role: "tool"}, {From: "remember_tool", To: "remember", Role: "tool"}, {From: "pass_code", To: "tidy", Role: "code"},
			{From: "clarify", To: "remember", Default: true}, {From: "remember", To: "tidy", Default: true}, {From: "tidy", To: "finish", Default: true},
		},
	}
}
