package process_test

import (
	"os"

	"github.com/telmengedar/processor/internal/process"
)

func gangolfChat(personaType string) process.Blueprint {
	prompt := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			panic(err)
		}
		return string(data)
	}
	reference := func(source, path string) map[string]any { return map[string]any{"source": source, "path": path} }
	memberRef := func(symbol string) map[string]any { return map[string]any{"nodeRef": symbol} }
	nodes := []process.DraftNode{}
	add := func(symbol, nodeType string, body any) {
		nodes = append(nodes, process.DraftNode{Symbol: symbol, Type: nodeType, Name: symbol, Body: body})
	}
	object := process.Schema{Type: "object", AdditionalProperties: true}
	add("select", "process-tool", process.Tool{Version: 1, Name: "select", Description: "Select explicitly supplied data.", Schema: object, Builtin: "select"})
	add("read", "process-tool", process.Tool{Version: 1, Name: "read_node", Description: "Read one memory node by positive integer ID.", Schema: process.Schema{Type: "object", Properties: map[string]process.Schema{"id": {Type: "integer"}}, Required: []string{"id"}}, Builtin: "read_node"})
	add("recall", "process-tool", process.Tool{Version: 1, Name: "recall", Description: "Find relevant memory using a short query.", Schema: process.Schema{Type: "object", Properties: map[string]process.Schema{"query": {Type: "string"}, "filter": {Type: "object", AdditionalProperties: true}}, Required: []string{"query"}}, Builtin: "recall"})
	add("dispatch", "process-tool", process.Tool{Version: 1, Name: "execute_selected_tool", Description: "Execute the preceding judgement's validated tool selection.", Schema: object, Builtin: "execute_selected_tool"})
	action := func(key, tool string, input any) {
		add(key, "process-step", map[string]any{"version": 1, "key": key, "kind": "action", "tool": memberRef(tool), "input": input})
	}
	action("load_message", "select", map[string]any{"text": reference("input", "message")})
	action("load_persona", "read", map[string]any{"id": reference("input", "persona")})
	action("recall_context", "recall", map[string]any{"query": reference("state", "load_message.text")})
	add("assess_situation", "process-step", map[string]any{"version": 1, "key": "assess_situation", "kind": "judgement", "prompt": prompt("testdata/assessment-v1.md"), "input": reference("state", "load_message"), "context": []any{map[string]any{"key": "memory", "value": reference("state", "recall_context"), "required": false}, map[string]any{"key": "latest_result", "value": reference("state", "refresh_context"), "required": false, "toolResult": true}}, "tools": []any{memberRef("read"), memberRef("recall")}})
	action("execute_tool", "dispatch", reference("state", "assess_situation"))
	action("refresh_context", "select", reference("state", "execute_tool"))
	add("compose_response", "process-step", map[string]any{"version": 1, "key": "compose_response", "kind": "judgement", "prompt": prompt("testdata/response-v1.md"), "input": reference("state", "load_message"), "context": []any{map[string]any{"key": "persona", "value": reference("state", "load_persona.value.content"), "required": true}, map[string]any{"key": "assessment", "value": reference("state", "assess_situation.reply"), "required": true}}})
	add("reply", "process-step", process.Step{Version: 1, Key: "reply", Kind: "return", Output: map[string]any{"reply": reference("state", "compose_response.reply")}})
	edges := []process.DraftEdge{{From: "load_message", To: "load_persona", Default: true}, {From: "load_persona", To: "recall_context", Default: true}, {From: "recall_context", To: "assess_situation", Default: true}, {From: "assess_situation", To: "execute_tool", When: &process.Predicate{Path: "kind", Equals: "tool"}}, {From: "execute_tool", To: "refresh_context", Default: true}, {From: "refresh_context", To: "assess_situation", Default: true}, {From: "assess_situation", To: "compose_response", When: &process.Predicate{Path: "kind", Equals: "reply"}}, {From: "compose_response", To: "reply", When: &process.Predicate{Path: "kind", Equals: "reply"}}}
	return process.Blueprint{Name: "Gangolf Chat", Entry: "load_message", Inputs: map[string]process.Declaration{"message": {Type: "string"}, "persona": {Type: "nodeRef", NodeType: personaType}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}, Nodes: nodes, Edges: edges}
}
