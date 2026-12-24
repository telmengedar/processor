package process

import (
	"maps"
	"os"
	"slices"

	"github.com/telmengedar/processor/internal/completion"
)

func operatorControl(name string) string {
	raw, err := os.ReadFile("testdata/operator/" + name)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func unrestrictedObject() Schema { return Schema{Type: "object", AdditionalProperties: true} }
func observed(path string) any   { return map[string]any{"source": "result", "path": path} }
func localValue(path string) any { return map[string]any{"source": "local", "path": path} }

func selectedResult() any {
	return map[string]any{"kind": observed("kind"), "toolId": observed("toolId"), "args": observed("args")}
}

func OperatorBlueprint(thinking completion.Thinking) Blueprint {
	return operatorBlueprint(thinking, false)
}
func OperatorBlueprintV3(thinking completion.Thinking) Blueprint {
	return operatorBlueprint(thinking, true)
}
func OperatorBlueprintGrounded(thinking completion.Thinking) Blueprint {
	return operatorBlueprint(thinking, true, true)
}
func operatorBlueprint(thinking completion.Thinking, caller bool, grounding ...bool) Blueprint {
	grounded := len(grounding) > 0 && grounding[0]
	b := Blueprint{Version: 2, Name: "Task operator", Entry: "query", Inputs: map[string]Declaration{"task": {Type: "string"}, "parameters": {Type: "object"}}, Outputs: map[string]Declaration{"outcome": {Type: "string"}, "answer": {Type: "string"}, "explanation": {Type: "string"}}}
	if caller {
		b.Inputs["clarifications"] = Declaration{Type: "object"}
	}
	node := func(symbol, kind string, body any) {
		b.Nodes = append(b.Nodes, DraftNode{Symbol: symbol, Type: kind, Name: symbol, Body: body})
	}
	edge := func(from, to string) { b.Edges = append(b.Edges, DraftEdge{From: from, To: to, Default: true}) }
	ref := func(from, to, role string) { b.Edges = append(b.Edges, DraftEdge{From: from, To: to, Role: role}) }
	tool := func(symbol, builtin string, schema Schema) {
		node(symbol, "process-tool", Tool{Version: 2, Name: symbol, Description: symbol, Schema: schema, Builtin: builtin})
	}
	tool("query_submission", "select", objectSchema(map[string]Schema{"query": {Type: "string"}}, "query"))
	tool("choice_submission", "select", objectSchema(map[string]Schema{"decision": {Type: "string"}, "descriptorId": {Type: "integer"}, "question": {Type: "string"}}, "decision", "descriptorId", "question"))
	assessmentSchema := objectSchema(map[string]Schema{"accepted": {Type: "boolean"}, "explanation": {Type: "string"}}, "accepted", "explanation")
	if grounded {
		assessmentSchema = groundingSchema()
	}
	tool("assessment_submission", "select", assessmentSchema)
	tool("dispatch", "execute_selected_tool", objectSchema(map[string]Schema{"selection": unrestrictedObject(), "capability": {Type: "string"}}, "selection", "capability"))
	tool("find", "find_process", objectSchema(map[string]Schema{"query": {Type: "string"}}, "query"))
	tool("publish", "publish_process", objectSchema(map[string]Schema{"action": {Type: "string"}, "proposal": unrestrictedObject(), "descriptorId": {Type: "integer"}, "reason": {Type: "string"}}, "action"))
	tool("call", "call_process", objectSchema(map[string]Schema{"generator": {Type: "boolean"}, "descriptorId": {Type: "integer"}}))
	controlFile := "control.py"
	if caller {
		controlFile = "control3.py"
		if grounded {
			controlFile = "control_grounded.py"
		}
	}
	node("control", "process-step-code", operatorControl(controlFile))
	baseInput := map[string]any{"task": argument("task"), "parameters": argument("parameters")}
	if caller {
		baseInput["clarifications"] = argument("clarifications")
	}
	judgement := func(key, submission string, input any, exports any) {
		step := Step{Version: 2, Key: key, Kind: "judgement", Thinking: thinking, Input: input, Exports: exports}
		if grounded && (key == "query" || key == "assess") {
			step.NoAnswerRetry = &RetryPolicy{Attempts: 1, Temperature: new(0.2)}
		}
		if grounded && key == "assess" {
			step.FrequencyPenalty = new(0.3)
		}
		node(key, "process-step", step)
		node(key+"_prompt", "process-prompt-template", "Placeholder instruction for "+key+"_prompt.")
		ref(key+"_prompt", key, "prompt")
		ref(submission, key, "tool")
	}
	action := func(key, toolSymbol string, input, exports any) {
		node(key, "process-step", Step{Version: 2, Key: key, Kind: "action", Input: input, Exports: exports})
		ref(toolSymbol, key, "tool")
	}
	selection := map[string]any{"selection": selectedResult(), "capability": observed("capability")}
	dispatchInput := map[string]any{"selection": carried("selection"), "capability": carried("capability")}
	judgement("query", "query_submission", baseInput, selection)
	action("query_dispatch", "dispatch", dispatchInput, map[string]any{"query": observed("observation.query")})
	action("discover", "find", map[string]any{"query": carried("query")}, map[string]any{"candidates": observed("")})
	chooserInput := map[string]any{"task": argument("task"), "parameters": argument("parameters"), "candidates": carried("candidates")}
	if caller {
		chooserInput["clarifications"] = argument("clarifications")
	}
	judgement("choose", "choice_submission", chooserInput, selection)
	action("choice_dispatch", "dispatch", dispatchInput, map[string]any{"value": observed("observation")})
	state := func(source func(string) any) map[string]any {
		m := map[string]any{}
		for _, key := range []string{"descriptorId", "generated", "attempt", "answer", "outcome", "explanation"} {
			m[key] = source(key)
		}
		if grounded {
			m["evidence"] = source("evidence")
			m["execution"] = source("execution")
		}
		return m
	}
	control := func(key, stage string, input map[string]any) {
		input["stage"] = stage
		exports := state(localValue)
		exports["proposal"] = localValue("proposal")
		node(key, "process-step", Step{Version: 2, Key: key, Kind: "code", Input: input, Exports: exports})
		ref("control", key, "code")
	}
	control("choice_route", "choice", map[string]any{"value": carried("value")})
	genExports := state(carried)
	genExports["value"] = observed("")
	action("generate", "call", map[string]any{"generator": true}, genExports)
	genInput := state(carried)
	genInput["value"] = carried("value")
	control("generation_route", "generation", genInput)
	retryInput := state(carried)
	retryInput["value"] = map[string]any{}
	control("retry_generation", "retry", retryInput)
	pubExports := state(carried)
	pubExports["value"] = observed("")
	action("publish_draft", "publish", map[string]any{"action": "publish", "proposal": carried("proposal")}, pubExports)
	pubInput := state(carried)
	pubInput["value"] = carried("value")
	control("publication_route", "publication", pubInput)
	callExports := state(carried)
	callExports["value"] = observed("")
	action("run_child", "call", map[string]any{"descriptorId": carried("descriptorId")}, callExports)
	callInput := state(carried)
	callInput["value"] = carried("value")
	control("child_route", "call", callInput)
	assessmentInput := map[string]any{"task": argument("task"), "parameters": argument("parameters"), "answer": carried("answer")}
	if caller {
		assessmentInput["clarifications"] = argument("clarifications")
	}
	if grounded {
		assessmentInput["evidence"] = carried("evidence")
	}
	assessExports := state(carried)
	assessExports["selection"] = selectedResult()
	assessExports["capability"] = observed("capability")
	judgement("assess", "assessment_submission", assessmentInput, assessExports)
	assessDispatchExports := state(carried)
	assessDispatchExports["value"] = observed("observation")
	action("assessment_dispatch", "dispatch", dispatchInput, assessDispatchExports)
	assessInput := state(carried)
	assessInput["value"] = carried("value")
	control("assessment_route", "assessment", assessInput)
	action("reject_revision", "publish", map[string]any{"action": "reject", "descriptorId": carried("descriptorId"), "reason": carried("explanation")}, state(carried))
	node("finish", "process-step", Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"outcome": carried("outcome"), "answer": carried("answer"), "explanation": carried("explanation")}})
	for _, pair := range [][2]string{{"query", "query_dispatch"}, {"query_dispatch", "discover"}, {"discover", "choose"}, {"choose", "choice_dispatch"}, {"choice_dispatch", "choice_route"}, {"generate", "generation_route"}, {"publish_draft", "publication_route"}, {"run_child", "child_route"}, {"assess", "assessment_dispatch"}, {"assessment_dispatch", "assessment_route"}, {"reject_revision", "generate"}} {
		edge(pair[0], pair[1])
	}
	routes := map[string]map[string]string{"choice_route": {"call": "run_child", "generate": "generate", "finish": "finish"}, "generation_route": {"publish": "publish_draft", "generate": "retry_generation", "finish": "finish"}, "retry_generation": {"generate": "generate"}, "publication_route": {"call": "run_child", "generate": "generate", "finish": "finish"}, "child_route": {"assess": "assess", "generate": "generate", "finish": "finish"}, "assessment_route": {"reject": "reject_revision", "finish": "finish"}}
	for _, from := range slices.Sorted(maps.Keys(routes)) {
		targets := routes[from]
		for _, name := range slices.Sorted(maps.Keys(targets)) {
			to := targets[name]
			b.Edges = append(b.Edges, DraftEdge{From: from, To: to, Name: name})
		}
	}
	if grounded {
		for i, e := range b.Edges {
			if e.From == "reject_revision" && e.To == "generate" {
				b.Edges[i].To = "rejection_route"
			}
		}
		rejectionInput := state(carried)
		rejectionInput["value"] = map[string]any{}
		control("rejection_route", "rejection", rejectionInput)
		b.Edges = append(b.Edges, DraftEdge{From: "rejection_route", To: "generate", Name: "generate"}, DraftEdge{From: "rejection_route", To: "finish", Name: "finish"})
	}
	if caller {
		b.Nodes = append(b.Nodes, DraftNode{Symbol: "ask_tool", Type: "process-tool", Name: "ask", Body: AskTool()}, DraftNode{Symbol: "ask_caller", Type: "process-step", Name: "ask_caller", Body: Step{Version: 2, Key: "ask_caller", Kind: "action", Input: map[string]any{"question": carried("explanation")}, Exports: map[string]any{}}})
		b.Edges = append(b.Edges, DraftEdge{From: "ask_tool", To: "ask_caller", Role: "tool"}, DraftEdge{From: "ask_caller", To: "query", Default: true})
		for _, from := range []string{"choice_route", "publication_route", "child_route"} {
			b.Edges = append(b.Edges, DraftEdge{From: from, To: "ask_caller", Name: "ask"})
		}
	}
	return b
}

func GeneratorBlueprint(thinking completion.Thinking) Blueprint {
	return generatorBlueprint(thinking, false)
}
func GeneratorBlueprintV3(thinking completion.Thinking) Blueprint {
	return generatorBlueprint(thinking, true)
}
func generatorBlueprint(thinking completion.Thinking, caller bool) Blueprint {
	submission := Tool{Version: 2, Name: "workflow_submission", Description: "Submit a workflow proposal or honest capability gap", Builtin: "select", Schema: objectSchema(map[string]Schema{"outcome": {Type: "string"}, "explanation": {Type: "string"}, "taskClass": {Type: "string"}, "applicability": {Type: "string"}, "exclusions": {Type: "string"}, "examples": {Type: "array", Items: &Schema{Type: "string"}}, "parameters": unrestrictedObject(), "blueprint": unrestrictedObject()}, "outcome", "explanation", "taskClass", "applicability", "exclusions", "examples", "parameters")}
	b := Blueprint{Version: 2, Name: "Task workflow generator", Entry: "propose", Inputs: map[string]Declaration{"task": {Type: "string"}, "parameters": {Type: "object"}, "materials": {Type: "object"}, "failure": {Type: "object"}}, Outputs: map[string]Declaration{"proposal": {Type: "object"}}, Nodes: []DraftNode{
		{Symbol: "propose", Type: "process-step", Name: "propose", Body: Step{Version: 2, Key: "propose", Kind: "judgement", Thinking: thinking, Input: map[string]any{"task": argument("task"), "parameters": argument("parameters"), "materials": argument("materials"), "failure": argument("failure")}, Exports: map[string]any{"selection": selectedResult(), "capability": observed("capability")}}},
		{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Placeholder instruction for prompt."},
		{Symbol: "submission", Type: "process-tool", Name: "submission", Body: submission},
		{Symbol: "dispatch_tool", Type: "process-tool", Name: "dispatch", Body: Tool{Version: 2, Name: "execute_selected_tool", Description: "Execute the selected submission", Builtin: "execute_selected_tool", Schema: objectSchema(map[string]Schema{"selection": unrestrictedObject(), "capability": {Type: "string"}}, "selection", "capability")}},
		{Symbol: "dispatch", Type: "process-step", Name: "dispatch", Body: Step{Version: 2, Key: "dispatch", Kind: "action", Input: map[string]any{"selection": carried("selection"), "capability": carried("capability")}, Exports: map[string]any{"proposal": observed("observation")}}},
		{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"proposal": carried("proposal")}}},
	}, Edges: []DraftEdge{{From: "prompt", To: "propose", Role: "prompt"}, {From: "submission", To: "propose", Role: "tool"}, {From: "dispatch_tool", To: "dispatch", Role: "tool"}, {From: "propose", To: "dispatch", Default: true}, {From: "dispatch", To: "finish", Default: true}}}
	if caller {
		b.Inputs["clarifications"] = Declaration{Type: "object"}
		step := b.Nodes[0].Body.(Step)
		step.Input.(map[string]any)["clarifications"] = argument("clarifications")
		b.Nodes[0].Body = step
	}
	return b
}

func ToolGeneratorBlueprintV3(thinking completion.Thinking) Blueprint {
	contract := Tool{Version: 2, Name: "tool_contract_submission", Description: "Decline the gap or submit a tool specification with exact tests", Builtin: "select", Schema: objectSchema(map[string]Schema{"outcome": {Type: "string"}, "reason": {Type: "string"}, "specification": objectSchema(map[string]Schema{"version": {Type: "integer"}, "name": {Type: "string"}, "description": {Type: "string"}, "schema": unrestrictedObject()}), "tests": {Type: "array", Items: &Schema{Type: "object", AdditionalProperties: true}}}, "outcome", "reason", "specification", "tests")}
	source := Tool{Version: 2, Name: "tool_source_submission", Description: "Submit the Python source of the contract", Builtin: "select", Schema: objectSchema(map[string]Schema{"code": {Type: "string"}}, "code")}
	b := Blueprint{Version: 2, Name: "Task tool generator", Entry: "specify", MaxVisits: 6, MaxJudgements: 4, MaxDispatches: 4, Inputs: map[string]Declaration{"task": {Type: "string"}, "parameters": {Type: "object"}, "clarifications": {Type: "object"}, "gap": {Type: "object"}}, Outputs: map[string]Declaration{"submission": {Type: "object"}}}
	repeatTemperature := 0.2
	node := func(symbol, kind string, body any) {
		b.Nodes = append(b.Nodes, DraftNode{Symbol: symbol, Type: kind, Name: symbol, Body: body})
	}
	ref := func(from, to, role string) { b.Edges = append(b.Edges, DraftEdge{From: from, To: to, Role: role}) }
	held := func(exports map[string]any) map[string]any {
		for _, key := range []string{"outcome", "reason", "contract", "cases"} {
			exports[key] = carried(key)
		}
		return exports
	}
	judgement := func(key, submission string, input, exports map[string]any, limit int, retry *RetryPolicy) {
		exports["selection"], exports["capability"] = selectedResult(), observed("capability")
		node(key, "process-step", Step{Version: 2, Key: key, Kind: "judgement", Thinking: thinking, Input: input, Exports: exports, MaxOutputTokens: &limit, NoAnswerRetry: retry})
		node(key+"_prompt", "process-prompt-template", "Placeholder instruction for "+key+"_prompt.")
		ref(key+"_prompt", key, "prompt")
		ref(submission, key, "tool")
	}
	dispatch := func(key string, exports map[string]any) {
		node(key, "process-step", Step{Version: 2, Key: key, Kind: "action", Input: map[string]any{"selection": carried("selection"), "capability": carried("capability")}, Exports: exports})
		ref("dispatch", key, "tool")
	}
	node("tool_contract_submission", "process-tool", contract)
	node("tool_source_submission", "process-tool", source)
	node("dispatch", "process-tool", Tool{Version: 2, Name: "execute_selected_tool", Description: "Execute the selected submission", Builtin: "execute_selected_tool", Schema: objectSchema(map[string]Schema{"selection": unrestrictedObject(), "capability": {Type: "string"}}, "selection", "capability")})
	judgement("specify", "tool_contract_submission", map[string]any{"task": argument("task"), "parameters": argument("parameters"), "clarifications": argument("clarifications"), "gap": argument("gap")}, map[string]any{}, 10000, nil)
	dispatch("specify_dispatch", map[string]any{"outcome": observed("observation.outcome"), "reason": observed("observation.reason"), "contract": observed("observation.specification"), "cases": observed("observation.tests")})
	judgement("write", "tool_source_submission", map[string]any{"contract": carried("contract")}, held(map[string]any{}), 3000, &RetryPolicy{Attempts: 2, Temperature: &repeatTemperature})
	dispatch("write_dispatch", held(map[string]any{"code": observed("observation.code")}))
	node("declined", "process-step", Step{Version: 2, Key: "declined", Kind: "return", Output: map[string]any{"submission": map[string]any{"outcome": carried("outcome"), "reason": carried("reason")}}})
	node("finish", "process-step", Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"submission": held(map[string]any{"code": carried("code")})}})
	b.Edges = append(b.Edges,
		DraftEdge{From: "specify", To: "specify_dispatch", Default: true},
		DraftEdge{From: "specify_dispatch", To: "declined", When: &Predicate{Path: "observation.outcome", Equals: "declined"}},
		DraftEdge{From: "specify_dispatch", To: "write", Default: true},
		DraftEdge{From: "write", To: "write_dispatch", Default: true},
		DraftEdge{From: "write_dispatch", To: "finish", Default: true})
	return b
}
