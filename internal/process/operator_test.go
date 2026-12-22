package process

func generatedFixtureBlueprint() Blueprint {
	return Blueprint{Version: 2, Name: "Document summary", Entry: "summarize", Inputs: map[string]Declaration{"task": {Type: "string"}, "parameters": {Type: "object"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: "summarize", Type: "process-step", Name: "summarize", Body: map[string]any{"version": 2, "key": "summarize", "kind": "judgement", "input": map[string]any{"task": argument("task"), "parameters": argument("parameters")}, "exports": map[string]any{"answer": observed("reply")}}},
		{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Summarize only the supplied document. Task: {{context.input.task}}"},
		{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"answer": carried("answer")}}},
	}, Edges: []DraftEdge{{From: "prompt", To: "summarize", Role: "prompt"}, {From: "summarize", To: "finish", Default: true}}}
}
