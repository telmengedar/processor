package process

import (
	"encoding/json"
	"github.com/telmengedar/processor/internal/completion"
)

// FeedbackConsolidation assembles authored P5 with REV10 exact customer-label reads.
func FeedbackConsolidation() Blueprint {
	bind := func(source, path string) any { return map[string]any{"source": source, "path": path} }
	carried := func(path string) any { return bind("transport", path) }
	root := map[string]any{"nodeRef": "data_root"}
	const maxJudgements = 256
	b := Blueprint{Version: 2, Name: "Insight consolidation", Entry: "customer", MaxVisits: 4096, MaxJudgements: maxJudgements, MaxDispatches: 1024, Inputs: map[string]Declaration{"customerId": {Type: "integer"}}, Outputs: map[string]Declaration{"receipt": {Type: "object"}}}
	add := func(symbol, kind string, body any) {
		b.Nodes = append(b.Nodes, DraftNode{Symbol: symbol, Type: kind, Name: symbol, Body: body})
	}
	add("data_root", "memory-root", "Feedback memory (mamgo)")
	b.Nodes[0].Name = "Feedback memory (mamgo)"
	source := feedbackConsolidationSource()
	edge := func(from, to string) { b.Edges = append(b.Edges, DraftEdge{From: from, To: to, Default: true}) }
	named := func(from, to, name string) { b.Edges = append(b.Edges, DraftEdge{From: from, To: to, Name: name}) }
	add("consolidation_code", "process-step-code", source+"\ndef execute(c): return eval(c.pop('_entry'))\ndef traversal(c): return c.get('route')")
	code := func(key, entry string) {
		for i, node := range b.Nodes {
			if node.Symbol == key {
				step := node.Body.(Step)
				in := step.Input.(map[string]any)
				in["_entry"] = entry
				step.Input = in
				b.Nodes[i].Body = step
			}
		}
		b.Edges = append(b.Edges, DraftEdge{From: "consolidation_code", To: key, Role: "code"})
	}

	datasets := []string{"customer", "reference", "customerFacts", "jobFacts", "campaignFacts", "customerFeedback", "jobFeedback", "campaignFeedback", "jobs", "insights"}
	passthrough := func() map[string]any {
		m := map[string]any{}
		for _, key := range datasets {
			m[key] = carried(key)
		}
		return m
	}
	input := func() map[string]any {
		m := passthrough()
		m["customerId"] = bind("argument", "customerId")

		m["maxJudgements"] = maxJudgements
		m["maxVisits"] = 4096
		m["maxDispatches"] = 1024
		m["state"] = carried("state")
		return m
	}
	step := func(key, kind string, in any, exports any) {
		add(key, "process-step", Step{Version: 2, Key: key, Kind: kind, Input: in, Exports: exports})
	}
	add("reader", "process-tool", map[string]any{"version": 2, "name": "read_feedback", "description": "Complete bounded mechanical read", "builtin": "graphList", "schema": Schema{Type: "object", AdditionalProperties: true}, "graphRead": map[string]any{"root": root, "maxNodes": 5000, "resultBytes": 1048576}})
	add("feedback_reader", "process-tool", map[string]any{"version": 2, "name": "read_committed_feedback", "description": "Bounded committed feedback evidence", "builtin": "graphList", "schema": Schema{Type: "object", AdditionalProperties: true}, "graphRead": map[string]any{"root": root, "maxNodes": 740, "resultBytes": 1048576}})
	add("writer", "process-tool", map[string]any{"version": 2, "name": "write_insights", "description": "Settle one complete scope", "builtin": "graphApply", "schema": Schema{Type: "object", AdditionalProperties: true}, "graphWrite": map[string]any{"root": root, "types": []string{"insight", "insight-basis", "customer", "fact"}}})
	add("customer_reader", "process-tool", map[string]any{"version": 2, "name": "read_customer", "description": "Exact customer identity", "builtin": "graphList", "schema": Schema{Type: "object", AdditionalProperties: true}, "graphRead": map[string]any{"root": root, "maxNodes": 1, "resultBytes": 32768}})
	step("customer", "action", map[string]any{"customerId": bind("argument", "customerId")}, map[string]any{"customer": bind("result", "")})
	add("customer_code", "process-step-code", "import json\ndef execute(c):\n i=c.pop('customerId')\n c['query']={'type':'customer','path':'[type:customer,name:'+json.dumps('Customer '+str(i),ensure_ascii=False)+'|'+json.dumps('Customer '+str(i)+' — %',ensure_ascii=False)+']'}\n return {'mode':'continue'}")
	b.Edges = append(b.Edges, DraftEdge{From: "customer_code", To: "customer", Role: "code"}, DraftEdge{From: "customer_reader", To: "customer", Role: "tool"})
	step("customer_check", "code", map[string]any{"customerId": bind("argument", "customerId"), "customer": carried("customer")}, map[string]any{"customer": carried("customer")})
	code("customer_check", "p5_customer(c)")
	edge("customer", "customer_check")
	named("customer_check", "reference", "found")
	named("customer_check", "not_found", "not_found")
	add("not_found", "process-step", Step{Version: 2, Key: "not_found", Kind: "return", Output: map[string]any{"receipt": map[string]any{"status": "completed", "customer": "not-found", "llmCalls": 0}}})
	suffix := []string{"", "/[type:fact]", "/[type:job]/[type:fact]", "/[type:campaign]/[type:fact]", "/[type:fact]/[type:feedback]", "/[type:job]/[type:fact]/[type:feedback]", "/[type:campaign]/[type:fact]/[type:feedback]", "/[type:job]/[type:fact]/[type:job]", "/[type:insight]"}
	for i, key := range datasets[1:] {
		i++
		exports := map[string]any{key: bind("result", "")}
		for _, prior := range datasets[:i] {
			exports[prior] = carried(prior)
		}
		step(key, "action", map[string]any{"customerId": bind("argument", "customerId")}, exports)
		hook := "def execute(c):\n customer_id=c.pop('customerId')\n"
		if i == 1 {
			hook += " c['query']={'type':'location-reference','name':'Location reference'}\n"
		} else {
			kind := "fact"
			if key == "customerFeedback" || key == "jobFeedback" || key == "campaignFeedback" {
				kind = "feedback"
			}
			if key == "jobs" {
				kind = "job"
			}
			if key == "insights" {
				kind = "insight"
			}
			hook += " seed='[type:customer,name:'+json.dumps('Customer '+str(customer_id),ensure_ascii=False)+'|'+json.dumps('Customer '+str(customer_id)+' — %',ensure_ascii=False)+']'\n c['query']={'type':'" + kind + "','path':seed+" + jsonString(suffix[i-1]) + "}\n"
		}
		hook += " return {'mode':'continue'}"
		add(key+"_code", "process-step-code", hookWithJSON(hook))
		reader := "reader"
		if key == "customerFeedback" || key == "jobFeedback" || key == "campaignFeedback" {
			reader = "feedback_reader"
		}
		b.Edges = append(b.Edges, DraftEdge{From: key + "_code", To: key, Role: "code"}, DraftEdge{From: reader, To: key, Role: "tool"})
		if i > 1 {
			edge(datasets[i-1], key)
		}
	}
	exports := passthrough()
	exports["state"] = bind("result", "")
	first := input()
	delete(first, "state")
	step("prepare", "code", first, exports)
	code("prepare", "p5_prepare(c)")
	edge("insights", "prepare")
	next := passthrough()
	next["state"] = bind("local", "state")
	step("next", "code", input(), next)
	code("next", "p5_route(c)")
	edge("prepare", "next")
	named("prepare", "capacity", "capacity")
	add("capacity", "process-step", Step{Version: 2, Key: "capacity", Kind: "return", Output: map[string]any{"receipt": carried("state")}})
	named("next", "relabel", "relabel")
	relabelExports := passthrough()
	relabelExports["state"] = carried("state")
	relabelExports["pending"] = bind("result", "")
	step("relabel", "code", input(), relabelExports)
	code("relabel", "p5_relabel_summary(c)")
	relabelOut := passthrough()
	relabelOut["state"] = carried("pending")
	relabelOut["report"] = bind("result", "")
	step("relabel_apply", "action", input(), relabelOut)
	code("relabel_apply", "p5_relabel(c)")
	b.Edges = append(b.Edges, DraftEdge{From: "writer", To: "relabel_apply", Role: "tool"})
	edge("relabel", "relabel_apply")
	edge("relabel_apply", "applied")
	for _, kind := range []string{"chunk", "merge"} {
		named("next", kind, kind)
		var schema any
		if err := json.Unmarshal([]byte(exampleText("artifacts/feedback-consolidate-"+kind+"-schema.json")), &schema); err != nil {
			panic(err)
		}
		instructions := exampleText("artifacts/feedback-consolidate-"+kind+".md") + "\n\n" + exampleText("artifacts/feedback-consolidate-repair.md")
		for _, repair := range []bool{false, true} {
			key := kind
			if repair {
				key = "repair_" + kind
			}
			out := passthrough()
			out["state"] = carried("state")
			out["reply"] = bind("result", "")
			step(key, "judgement", input(), out)
			current := b.Nodes[len(b.Nodes)-1].Body.(Step)
			current.Thinking = completion.NamedThinking("medium")
			current.Context = []ContextItem{{Key: "outputSchema", Value: schema, Required: true}}
			prompt := instructions
			if repair {
				prompt = instructions
				current.Context = append(current.Context, ContextItem{Key: "validationErrors", Value: carried("state.errors"), Required: true})
			}
			b.Nodes[len(b.Nodes)-1].Body = current
			add(key+"_prompt", "process-prompt-template", prompt)
			b.Edges = append(b.Edges, DraftEdge{From: key + "_prompt", To: key, Role: "prompt"})
			code(key, "p5_judge(c)")
			check := key + "_check"
			in := input()
			in["reply"] = carried("reply")
			step(check, "code", in, next)
			code(check, "p5_checked(c)")
			edge(key, check)
			named(check, "next", "next")
			if !repair {
				named(check, "repair_"+kind, "repair")
			}
			named(check, "settle", "apply")
		}
	}
	for _, cleanup := range []bool{false, true} {
		key := "settle"
		apply := "apply"

		if cleanup {
			key = "cleanup"
			apply = "cleanup_apply"

			named("next", key, "cleanup")
		}
		out := passthrough()
		out["state"] = carried("state")
		out["pending"] = bind("result", "")
		step(key, "code", input(), out)
		if cleanup {
			code(key, "p5_cleanup_prepare(c)")
		} else {
			code(key, "p5_write_prepare(c)")
		}
		out = passthrough()
		out["state"] = carried("pending")
		out["report"] = bind("result", "")
		applyInput := input()
		applyInput["state"] = carried("pending")
		step(apply, "action", applyInput, out)
		if cleanup {
			code(apply, "p5_write_apply(c)")
		} else {
			code(apply, "p5_write_apply(c)")
		}
		b.Edges = append(b.Edges, DraftEdge{From: "writer", To: apply, Role: "tool"})
		edge(key, apply)
		if cleanup {
			edge(apply, "write_confirm")
		} else {
			edge(apply, "write_confirm")
		}
	}
	writeOut := passthrough()
	writeOut["state"] = bind("local", "state")
	writeOut["report"] = carried("report")
	step("write_confirm", "code", map[string]any{"state": carried("state"), "report": carried("report")}, writeOut)
	code("write_confirm", "p5_write_confirm(c)")
	named("write_confirm", "write_again", "more")
	named("write_confirm", "write_done", "done")
	named("write_confirm", "finish", "cleanup_done")
	named("write_confirm", "unknown", "unknown")
	add("unknown", "process-step", Step{Version: 2, Key: "unknown", Kind: "return", Output: map[string]any{"receipt": map[string]any{"status": "unknown", "llmCalls": carried("state.calls"), "scopes": carried("state.scopes")}}})
	again := passthrough()
	again["state"] = carried("state")
	again["pending"] = carried("state")
	step("write_again", "code", map[string]any{}, again)
	code("write_again", "{'mode':'result','value':None}")
	edge("write_again", "apply")
	doneOut := passthrough()
	doneOut["state"] = bind("result", "")
	step("write_done", "code", input(), doneOut)
	code("write_done", "p5_summary(c)")
	edge("write_done", "next")
	step("applied", "code", map[string]any{"report": carried("report")}, func() map[string]any { m := passthrough(); m["state"] = carried("state"); return m }())
	code("applied", "p5_require_applied(c)")
	edge("applied", "next")
	named("applied", "unknown", "unknown")
	step("finish", "code", map[string]any{"state": carried("state"), "report": carried("report")}, map[string]any{"receipt": bind("result", "")})
	code("finish", "p5_receipt(c)")
	edge("finish", "done")
	add("done", "process-step", Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"receipt": carried("receipt")}})
	return b
}

func jsonString(value string) string   { b, _ := json.Marshal(value); return string(b) }
func hookWithJSON(value string) string { return "import json\n" + value }

func feedbackConsolidationSource() string {
	var chunkSchema, mergeSchema any
	if err := json.Unmarshal([]byte(exampleText("artifacts/feedback-consolidate-chunk-schema.json")), &chunkSchema); err != nil {
		panic(err)
	}
	if err := json.Unmarshal([]byte(exampleText("artifacts/feedback-consolidate-merge-schema.json")), &mergeSchema); err != nil {
		panic(err)
	}
	contract := map[string]any{"chunk": exampleText("artifacts/feedback-consolidate-chunk.md") + "\n\n" + exampleText("artifacts/feedback-consolidate-repair.md"), "merge": exampleText("artifacts/feedback-consolidate-merge.md") + "\n\n" + exampleText("artifacts/feedback-consolidate-repair.md"), "repair": exampleText("artifacts/feedback-consolidate-repair.md"), "chunkSchema": chunkSchema, "mergeSchema": mergeSchema}
	encoded, _ := json.Marshal(contract)
	return exampleText("artifacts/feedback-common.py") + "\n" + exampleText("artifacts/feedback-scopes.py") + "\n" + exampleText("artifacts/feedback-consolidation.py") + "\nP5_CONTRACT=json.loads(" + jsonString(string(encoded)) + ")\n"
}
