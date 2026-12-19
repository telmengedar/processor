package process

func reference(source, path string) map[string]any {
	return map[string]any{"source": source, "path": path}
}

func memberRef(symbol string) map[string]any { return map[string]any{"nodeRef": symbol} }

func PythonExample() Blueprint {
	return Blueprint{Name: "Python transformation", Entry: "transform", Inputs: map[string]Declaration{"text": {Type: "string"}}, Outputs: map[string]Declaration{"reply": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: "uppercase", Type: "process-tool", Name: "Uppercase", Body: Tool{Version: 1, Name: "uppercase", Description: "Uppercase supplied text.", Schema: Schema{Type: "object", Properties: map[string]Schema{"text": {Type: "string"}}, Required: []string{"text"}}, Python: "import json,sys\nvalue=json.load(sys.stdin)\njson.dump({'reply':value['text'].upper()},sys.stdout)"}},
		{Symbol: "transform", Type: "process-step", Name: "Transform", Body: map[string]any{"version": 1, "key": "transform", "kind": "action", "tool": memberRef("uppercase"), "input": map[string]any{"text": reference("input", "text")}}},
		{Symbol: "return_reply", Type: "process-step", Name: "Return", Body: Step{Version: 1, Key: "return_reply", Kind: "return", Output: map[string]any{"reply": reference("state", "transform.value.reply")}}},
	}, Edges: []DraftEdge{{From: "transform", To: "return_reply", Default: true}}}
}
