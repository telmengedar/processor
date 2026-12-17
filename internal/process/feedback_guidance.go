package process

// FeedbackGuidance builds the read-only customer feedback lookup process.
func FeedbackGuidance() Blueprint {
	bind := func(source, path string) any { return map[string]any{"source": source, "path": path} }
	common := exampleText("artifacts/feedback-common.py") + "\n" + exampleText("artifacts/feedback-scopes.py") + "\n" + exampleText("artifacts/feedback-guidance.py")
	b := Blueprint{Version: 2, Name: "feedback-guidance", Entry: "reference", Inputs: map[string]Declaration{"question": {Type: "object"}}, Outputs: map[string]Declaration{"answer": {Type: "object"}}}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "data_root", Type: "memory-root", Name: "Feedback memory (mamgo)", Body: "Feedback memory (mamgo)"})
	for _, tool := range []struct {
		name string
		max  int
	}{{"reference_reader", 1}, {"insight_reader", 9}} {
		b.Nodes = append(b.Nodes, DraftNode{Symbol: tool.name, Type: "process-tool", Name: tool.name, Body: map[string]any{"version": 2, "name": tool.name, "description": "Read exact feedback guidance rows.", "builtin": "graphList", "schema": Schema{Type: "object", AdditionalProperties: true}, "graphRead": map[string]any{"root": map[string]any{"nodeRef": "data_root"}, "maxNodes": tool.max, "resultBytes": 65536}}})
	}
	add := func(key string, step Step) {
		b.Nodes = append(b.Nodes, DraftNode{Symbol: key, Type: "process-step", Name: key, Body: step})
	}
	code := func(key, source string) {
		symbol := key + "_code"
		b.Nodes = append(b.Nodes, DraftNode{Symbol: symbol, Type: "process-step-code", Name: symbol, Body: source})
		b.Edges = append(b.Edges, DraftEdge{From: symbol, To: key, Role: "code"})
	}
	add("reference", Step{Version: 2, Key: "reference", Kind: "action", Input: map[string]any{"query": map[string]any{"type": "location-reference", "name": "Location reference"}}, Exports: map[string]any{"listing": bind("result", "")}})
	add("chain", Step{Version: 2, Key: "chain", Kind: "code", Input: map[string]any{"listing": bind("transport", "listing"), "question": bind("argument", "question")}, Exports: map[string]any{"prepared": bind("result", "")}})
	code("chain", common+"\ndef execute(c):\n listing=c.pop('listing')\n question=c.pop('question')\n return {'mode':'result','value':guidance_query(question,listing)}")
	add("insights", Step{Version: 2, Key: "insights", Kind: "action", Input: map[string]any{"query": bind("transport", "prepared.query")}, Exports: map[string]any{"scopes": bind("transport", "prepared.scopes"), "listing": bind("result", "")}})
	add("select", Step{Version: 2, Key: "select", Kind: "code", Input: map[string]any{"listing": bind("transport", "listing"), "scopes": bind("transport", "scopes")}, Exports: map[string]any{"answer": bind("result", "")}})
	code("select", common+"\ndef execute(c):\n listing=c.pop('listing')\n scopes=c.pop('scopes')\n return {'mode':'result','value':guidance_answer(scopes,listing)}")
	add("done", Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"answer": bind("transport", "answer")}})
	b.Edges = append(b.Edges, DraftEdge{From: "reference_reader", To: "reference", Role: "tool"}, DraftEdge{From: "insight_reader", To: "insights", Role: "tool"})
	for _, pair := range [][2]string{{"reference", "chain"}, {"chain", "insights"}, {"insights", "select"}, {"select", "done"}} {
		b.Edges = append(b.Edges, DraftEdge{From: pair[0], To: pair[1], Default: true})
	}
	return b
}
