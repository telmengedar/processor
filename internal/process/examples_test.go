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

func WorkflowRetryExample() Blueprint {
	bind := func(source, path string) any { return map[string]any{"source": source, "path": path} }
	counter := map[string]any{"failures": bind("transport", "failures")}
	carry := map[string]any{"failures": bind("local", "failures")}
	code := func(symbol, source string) DraftNode {
		return DraftNode{Symbol: symbol, Type: "process-step-code", Name: symbol, Body: source}
	}
	step := func(symbol string, input, exports any) DraftNode {
		return DraftNode{Symbol: symbol, Type: "process-step", Name: symbol, Body: Step{Version: 2, Key: symbol, Kind: "code", Input: input, Exports: exports}}
	}
	return Blueprint{Version: 2, Name: "Counted workflow retry", Entry: "initialize", Inputs: map[string]Declaration{"failures": {Type: "integer"}}, Outputs: map[string]Declaration{"failures": {Type: "integer"}}, Nodes: []DraftNode{
		step("initialize", map[string]any{"failures": bind("argument", "failures")}, carry),
		step("attempt", counter, carry), step("check", counter, carry), step("retry", counter, carry),
		code("pass_code", "def execute(context): return {'mode':'result','value':None}"),
		code("check_code", "def execute(context):\n context.failures += 1\n return {'mode':'result','value':{'failed':True}}\ndef traversal(context):\n return 'retry' if context.failures < 5 else 'exit'"),
		{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 2, Key: "finish", Kind: "return", Output: counter}},
	}, Edges: []DraftEdge{
		{From: "pass_code", To: "initialize", Role: "code"}, {From: "pass_code", To: "attempt", Role: "code"}, {From: "pass_code", To: "retry", Role: "code"}, {From: "check_code", To: "check", Role: "code"},
		{From: "initialize", To: "attempt", Default: true}, {From: "attempt", To: "check", Default: true}, {From: "check", To: "retry", Name: "retry"}, {From: "retry", To: "attempt", Default: true}, {From: "check", To: "finish", Name: "exit"},
	}}
}

func WorkflowExceptionExample() Blueprint {
	b := WorkflowRetryExample()
	b.Name = "Counted workflow visit limit"
	b.MaxVisits = 3
	b.Exception = "limit"
	b.Outputs = map[string]Declaration{"limit": {Type: "object"}}
	for i := range b.Nodes {
		if b.Nodes[i].Symbol == "finish" {
			b.Nodes[i].Body = Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"limit": map[string]any{}}}
		}
	}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "limit", Type: "process-step", Name: "limit", Body: Step{Version: 2, Key: "limit", Kind: "return", Output: map[string]any{"limit": map[string]any{"source": "exception", "path": ""}}}})
	return b
}
