package process

import (
	"context"
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

const (
	unexportedRead = "a step reads a transport path that a step leading to it does not export (the entry step starts with none): "
	notARound      = "toolResult needs a transport path exported from result.capability of an execute_selected_tool step; leave toolResult out for a plain value"
	noSuchField    = "a judgement result has no field at the exported path: "
	approvedSource = "def execute(c):\n return {'mode':'result','value':{}}\n"
)

func wiredDraft(entry string, members []DraftNode, edges ...DraftEdge) Blueprint {
	b := Blueprint{Version: 2, Name: "Wired draft", Entry: entry, Inputs: map[string]Declaration{"task": {Type: "string"}, "parameters": {Type: "object"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Answer."})
	for _, tool := range wiredCatalogue() {
		if slices.ContainsFunc(edges, func(edge DraftEdge) bool { return edge.From == tool.Name }) {
			b.Nodes = append(b.Nodes, DraftNode{Symbol: tool.Name, Type: "process-tool", Name: tool.Name, Body: tool})
		}
	}
	b.Nodes = append(b.Nodes, members...)
	b.Edges = edges
	return b
}

func judging(key string, exports map[string]any, context ...ContextItem) DraftNode {
	return DraftNode{Symbol: key, Type: "process-step", Name: key, Body: Step{Version: 2, Key: key, Kind: "judgement", Exports: exports, Context: context}}
}

func acting(key string, input, exports map[string]any) DraftNode {
	return DraftNode{Symbol: key, Type: "process-step", Name: key, Body: Step{Version: 2, Key: key, Kind: "action", Input: input, Exports: exports}}
}

func returning(answer any) DraftNode {
	return DraftNode{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"answer": answer}}}
}

func then(from, to string) DraftEdge    { return DraftEdge{From: from, To: to, Default: true} }
func prompted(step string) DraftEdge    { return DraftEdge{From: "prompt", To: step, Role: "prompt"} }
func using(tool, step string) DraftEdge { return DraftEdge{From: tool, To: step, Role: "tool"} }
func roundItem(path string) ContextItem {
	return ContextItem{Key: "round", Value: carried(path), Required: true, ToolResult: true}
}

func choosing(exports map[string]any) []DraftNode {
	exports["selection"], exports["capability"] = selectedResult(), observed("capability")
	return []DraftNode{judging("choose", exports), acting("run_choice", map[string]any{"selection": carried("selection"), "capability": carried("capability")}, map[string]any{"round": observed("capability"), "found": observed("observation")})}
}

func chosen(after []DraftNode, edges ...DraftEdge) Blueprint {
	return wiredDraft("choose", append(choosing(map[string]any{}), after...), append([]DraftEdge{prompted("choose"), using("echo", "choose"), using("run", "run_choice"), then("choose", "run_choice")}, edges...)...)
}

func lostValue() Blueprint {
	return wiredDraft("write", []DraftNode{
		judging("write", map[string]any{"answer": observed("reply")}),
		judging("keep", map[string]any{"result": observed("reply")}),
		returning(carried("answer")),
	}, prompted("write"), prompted("keep"), then("write", "keep"), then("keep", "finish"))
}

func plainToolResult() Blueprint {
	return wiredDraft("write", []DraftNode{
		judging("write", map[string]any{"value": observed("reply")}),
		judging("answer", map[string]any{"answer": observed("reply")}, roundItem("value")),
		returning(carried("answer")),
	}, prompted("write"), prompted("answer"), then("write", "answer"), then("answer", "finish"))
}

func unknownField() Blueprint {
	return wiredDraft("summarize", []DraftNode{
		judging("summarize", map[string]any{"answer": observed("text")}),
		returning(carried("answer")),
	}, prompted("summarize"), then("summarize", "finish"))
}

var routes = []string{"first", "second", "third"}

func fanned(from string, broken int, input, good, bad map[string]any, join DraftNode) ([]DraftNode, []DraftEdge) {
	nodes, edges := []DraftNode{}, []DraftEdge{}
	for i, route := range routes {
		exports := good
		if i == broken {
			exports = bad
		}
		nodes = append(nodes, acting(route, input, exports))
		out := DraftEdge{From: from, To: route, When: &Predicate{Path: "text", Equals: route}}
		if i == len(routes)-1 {
			out = then(from, route)
		}
		edges = append(edges, out, using("echo", route), then(route, join.Symbol))
	}
	return append(nodes, join), edges
}

func missingOnRoute(broken int) Blueprint {
	nodes, edges := fanned("route", broken, map[string]any{"text": carried("text")}, map[string]any{"text": observed("text")}, map[string]any{}, returning(carried("text")))
	return wiredDraft("route", append([]DraftNode{acting("route", map[string]any{"text": argument("task")}, map[string]any{"text": observed("text")})}, nodes...), append(edges, using("echo", "route"))...)
}

func plainOnRoute(broken int) Blueprint {
	join := judging("answer", map[string]any{"answer": observed("reply")}, roundItem("kept"))
	nodes, edges := fanned("run_choice", broken, map[string]any{"held": carried("round")}, map[string]any{"kept": observed("held")}, map[string]any{"kept": "plain"}, join)
	return chosen(append(nodes, returning(carried("answer"))), append(edges, prompted("answer"), then("answer", "finish"))...)
}

func backEdgeOnly() Blueprint {
	return wiredDraft("first", []DraftNode{
		acting("first", map[string]any{"at": carried("at")}, map[string]any{"at": observed("at")}),
		acting("second", map[string]any{"at": carried("at")}, map[string]any{"at": observed("at")}),
		acting("third", map[string]any{"at": carried("at")}, map[string]any{"at": observed("at")}),
		returning(carried("at")),
	}, using("echo", "first"), using("echo", "second"), using("echo", "third"), then("first", "second"), then("second", "third"), then("third", "first"), DraftEdge{From: "second", To: "finish", When: &Predicate{Path: "at", Equals: "done"}})
}

func templated(role, text string, context ContextItem) Blueprint {
	members := []DraftNode{judging("answer", map[string]any{"answer": observed("reply")}, context), returning(carried("answer")),
		{Symbol: "templated", Type: "process-prompt-template", Name: "templated", Body: text}}
	edges := []DraftEdge{{From: "templated", To: "answer", Role: role}, then("answer", "finish")}
	if role != "prompt" {
		edges = append(edges, prompted("answer"))
	}
	return wiredDraft("answer", members, edges...)
}

func coding(key string, input, exports map[string]any) DraftNode {
	return DraftNode{Symbol: key, Type: "process-step", Name: key, Body: Step{Version: 2, Key: key, Kind: "code", Input: input, Exports: exports}}
}

func withCode(entry, step string, members []DraftNode, edges ...DraftEdge) Blueprint {
	source := DraftNode{Symbol: "source", Type: "process-step-code", Name: "source", Body: approvedSource}
	return wiredDraft(entry, append([]DraftNode{source}, members...), append([]DraftEdge{{From: "source", To: step, Role: "code"}}, edges...)...)
}

func plainAfterRouteWithCode() Blueprint {
	return withCode("write", "coded", []DraftNode{
		judging("write", map[string]any{"text": observed("reply")}),
		coding("coded", map[string]any{}, map[string]any{"kept": localValue("kept")}),
		acting("plain", map[string]any{}, map[string]any{"kept": "plain"}),
		judging("answer", map[string]any{"answer": observed("reply")}, roundItem("kept")),
		returning(carried("answer")),
	}, prompted("write"), prompted("answer"), using("echo", "plain"),
		DraftEdge{From: "write", To: "coded", When: &Predicate{Path: "reply", Equals: "code"}}, then("write", "plain"),
		DraftEdge{From: "coded", To: "answer", Name: "next"}, then("plain", "answer"), then("answer", "finish"))
}

func admitting(t *testing.T) *Operator {
	t.Helper()
	store := &operatorFixtureStore{draftGraph: draftGraph{nodes: map[int64]loop.Anchor{}}, owners: map[int64]RegistryNode{}}
	id, err := store.CreateTaskNode(context.Background(), "process-step-code", "approved", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SetProcessContent(context.Background(), id, approvedSource); err != nil {
		t.Fatal(err)
	}
	return &Operator{Store: store, Profile: OperatorProfile{Thinking: completion.NamedThinking("medium"), Catalogue: wiredCatalogue(), Snippets: []Member{{ID: id, SHA256: Hash(approvedSource)}}}}
}

func wiredCatalogue() []Tool {
	catalogue := []Tool{}
	for _, tool := range [][2]string{{"echo", "select"}, {"run", "execute_selected_tool"}, {"read", "read_node"}} {
		catalogue = append(catalogue, Tool{Version: 2, Name: tool[0], Description: tool[0], Schema: unrestrictedObject(), Builtin: tool[1]})
	}
	return catalogue
}

func TestAdmitRefusesAStepThatCannotGetItsData(t *testing.T) {
	t.Parallel()
	answer := func(context ...ContextItem) []DraftNode {
		return []DraftNode{judging("answer", map[string]any{"answer": observed("reply")}, context...), returning(carried("answer"))}
	}
	answered := []DraftEdge{prompted("answer"), then("run_choice", "answer"), then("answer", "finish")}
	promptUsed := chosen(append(answer(ContextItem{Key: "note", Value: carried("gone")}), DraftNode{Symbol: "note_prompt", Type: "process-prompt-template", Name: "note_prompt", Body: "Use {{context.note}}."}), DraftEdge{From: "note_prompt", To: "answer", Role: "userPrompt"}, prompted("answer"), then("run_choice", "answer"), then("answer", "finish"))
	for _, test := range []struct {
		name    string
		draft   Blueprint
		step    string
		message string
	}{
		{"output reads a value the step before did not export", lostValue(), "finish", unexportedRead + "answer"},
		{"input of the entry step reads the empty transport", wiredDraft("first", []DraftNode{acting("first", map[string]any{"text": carried("seed")}, map[string]any{"answer": observed("text")}), returning(carried("answer"))}, using("echo", "first"), then("first", "finish")), "first", unexportedRead + "seed"},
		{"exports pass on a value that is not there", wiredDraft("write", []DraftNode{judging("write", map[string]any{"answer": carried("gone")}), returning(carried("answer"))}, prompted("write"), then("write", "finish")), "write", unexportedRead + "gone"},
		{"required context reads a missing value", chosen(answer(ContextItem{Key: "note", Value: carried("gone"), Required: true}), answered...), "answer", unexportedRead + "gone"},
		{"context used by a prompt reads a missing value", promptUsed, "answer", unexportedRead + "gone"},
		{"path goes past an exported literal", wiredDraft("write", []DraftNode{judging("write", map[string]any{"answer": "fixed"}), returning(carried("answer.text"))}, prompted("write"), then("write", "finish")), "finish", unexportedRead + "answer.text"},
		{"plain value marked as a tool result", plainToolResult(), "answer", notARound},
		{"result of an action marked as a tool result", wiredDraft("fetch", append([]DraftNode{acting("fetch", map[string]any{"id": argument("parameters.id")}, map[string]any{"value": observed("value")})}, answer(roundItem("value"))...), using("read", "fetch"), prompted("answer"), then("fetch", "answer"), then("answer", "finish")), "answer", notARound},
		{"observation marked as a tool result", chosen(answer(roundItem("found")), answered...), "answer", notARound},
		{"selection capability marked as a tool result", wiredDraft("choose", append([]DraftNode{judging("choose", map[string]any{"capability": observed("capability")})}, answer(roundItem("capability"))...), prompted("choose"), using("echo", "choose"), prompted("answer"), then("choose", "answer"), then("answer", "finish")), "answer", notARound},
		{"argument marked as a tool result", chosen(answer(ContextItem{Key: "round", Value: argument("task"), Required: true, ToolResult: true}), answered...), "answer", notARound},
		{"entry step marks the empty transport as a tool result", wiredDraft("answer", answer(roundItem("")), prompted("answer"), then("answer", "finish")), "answer", notARound},
		{"judgement without tools has no tool id", wiredDraft("write", []DraftNode{judging("write", map[string]any{"answer": observed("toolId")}), returning(carried("answer"))}, prompted("write"), then("write", "finish")), "write", noSuchField + "toolId"},
		{"judgement exports a field no judgement has", unknownField(), "summarize", noSuchField + "text"},
		{"value is missing on the first of three routes", missingOnRoute(0), "finish", unexportedRead + "text"},
		{"value is missing on the second of three routes", missingOnRoute(1), "finish", unexportedRead + "text"},
		{"value is missing on the third of three routes", missingOnRoute(2), "finish", unexportedRead + "text"},
		{"entry step fed by a back edge still starts empty", backEdgeOnly(), "first", unexportedRead + "at"},
		{"plain value on the first of three routes marked as a tool result", plainOnRoute(0), "answer", notARound},
		{"plain value on the second of three routes marked as a tool result", plainOnRoute(1), "answer", notARound},
		{"plain value on the third of three routes marked as a tool result", plainOnRoute(2), "answer", notARound},
		{"plain value on a route after one from a step with code", plainAfterRouteWithCode(), "answer", notARound},
		{"system prompt reads a missing value", templated("prompt", "Use {{context.note.text}}.", ContextItem{Key: "note", Value: carried("gone")}), "answer", unexportedRead + "gone"},
		{"exported literal marked as a tool result", wiredDraft("write", append([]DraftNode{judging("write", map[string]any{"value": "fixed"})}, answer(roundItem("value"))...), prompted("write"), prompted("answer"), then("write", "answer"), then("answer", "finish")), "answer", notARound},
		{"first of two tool results is plain", chosen(answer(ContextItem{Key: "plain", Value: carried("found"), Required: true, ToolResult: true}, roundItem("round")), answered...), "answer", notARound},
		{"second of two tool results is plain", chosen(answer(roundItem("round"), ContextItem{Key: "plain", Value: carried("found"), Required: true, ToolResult: true}), answered...), "answer", notARound},
		{"first of two read paths is missing", wiredDraft("write", []DraftNode{judging("write", map[string]any{"b": observed("reply")}), returning(map[string]any{"a": carried("a"), "b": carried("b")})}, prompted("write"), then("write", "finish")), "finish", unexportedRead + "a"},
		{"second of two read paths is missing", wiredDraft("write", []DraftNode{judging("write", map[string]any{"a": observed("reply")}), returning(map[string]any{"a": carried("a"), "b": carried("b")})}, prompted("write"), then("write", "finish")), "finish", unexportedRead + "b"},
		{"step with code reads a missing value", withCode("coded", "coded", []DraftNode{coding("coded", map[string]any{"x": carried("gone")}, map[string]any{}), returning("done")}, DraftEdge{From: "coded", To: "finish", Name: "next"}), "coded", unexportedRead + "gone"},
		{"step with code does not export what the next one reads", withCode("coded", "coded", []DraftNode{coding("coded", map[string]any{}, map[string]any{}), returning(carried("gone"))}, DraftEdge{From: "coded", To: "finish", Name: "next"}), "finish", unexportedRead + "gone"},
		{"judgement without tools has no args", wiredDraft("write", []DraftNode{judging("write", map[string]any{"answer": observed("args")}), returning(carried("answer"))}, prompted("write"), then("write", "finish")), "write", noSuchField + "args"},
		{"judgement without tools has no capability", wiredDraft("write", []DraftNode{judging("write", map[string]any{"answer": observed("capability")}), returning(carried("answer"))}, prompted("write"), then("write", "finish")), "write", noSuchField + "capability"},
		{"judgement with tools exports a field no judgement has", wiredDraft("choose", []DraftNode{judging("choose", map[string]any{"answer": observed("text.value")}), returning(carried("answer"))}, prompted("choose"), using("echo", "choose"), then("choose", "finish")), "choose", noSuchField + "text.value"},
		{"first of two exported fields is unknown", wiredDraft("write", []DraftNode{judging("write", map[string]any{"a": observed("text"), "answer": observed("reply")}), returning(carried("answer"))}, prompted("write"), then("write", "finish")), "write", noSuchField + "text"},
		{"second of two exported fields is unknown", wiredDraft("write", []DraftNode{judging("write", map[string]any{"answer": observed("reply"), "b": observed("text")}), returning(carried("answer"))}, prompted("write"), then("write", "finish")), "write", noSuchField + "text"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := admitting(t).admit(context.Background(), test.draft)
			if err == nil {
				t.Fatal("admitted")
			}
			refusal := asError(err, "")
			if refusal.Code != "invalid_proposal" || refusal.Message != test.message || refusedStep(test.draft, err) != test.step {
				t.Fatalf("refusal=%+v step=%q", refusal, refusedStep(test.draft, err))
			}
		})
	}
}

func TestAdmitKeepsWiringThatCanComplete(t *testing.T) {
	t.Parallel()
	answer := func(context ...ContextItem) DraftNode {
		return judging("answer", map[string]any{"answer": observed("reply")}, context...)
	}
	relayed := func(input, exports map[string]any, path string) Blueprint {
		return chosen([]DraftNode{acting("relay", input, exports), answer(roundItem(path)), returning(carried("answer"))},
			using("echo", "relay"), prompted("answer"), then("run_choice", "relay"), then("relay", "answer"), then("answer", "finish"))
	}
	direct := func(context ContextItem) Blueprint {
		return chosen([]DraftNode{answer(context), returning(carried("answer"))}, prompted("answer"), then("run_choice", "answer"), then("answer", "finish"))
	}
	handled := func() Blueprint {
		b := wiredDraft("write", []DraftNode{
			judging("write", map[string]any{"answer": observed("reply")}),
			returning(carried("answer")),
			{Symbol: "fallback", Type: "process-step", Name: "fallback", Body: Step{Version: 2, Key: "fallback", Kind: "return", Output: map[string]any{"answer": carried("partial")}}},
		}, prompted("write"), then("write", "finish"))
		b.Exception = "fallback"
		return b
	}
	exporting := func(field string, tools ...DraftEdge) Blueprint {
		return wiredDraft("write", []DraftNode{judging("write", map[string]any{"answer": observed(field)}), returning(carried("answer"))}, append(tools, prompted("write"), then("write", "finish"))...)
	}
	for _, test := range []struct {
		name  string
		draft Blueprint
	}{
		{"a dispatched round", direct(roundItem("round"))},
		{"a round passed on from the transport", relayed(map[string]any{}, map[string]any{"kept": carried("round")}, "kept")},
		{"a round passed on through select", relayed(map[string]any{"held": carried("round")}, map[string]any{"kept": observed("held")}, "kept")},
		{"a round below an exported binding", relayed(map[string]any{}, map[string]any{"all": carried("")}, "all.round")},
		{"a plain value without the flag", direct(ContextItem{Key: "found", Value: carried("found"), Required: true})},
		{"an optional context item that is missing and unused", direct(ContextItem{Key: "note", Value: carried("gone"), ToolResult: true})},
		{"a read below an exported binding", direct(ContextItem{Key: "title", Value: carried("found.title"), Required: true})},
		{"a loop", wiredDraft("seed", []DraftNode{
			acting("seed", map[string]any{"at": argument("task")}, map[string]any{"at": observed("at")}),
			acting("first", map[string]any{"at": carried("at")}, map[string]any{"at": observed("at")}),
			acting("second", map[string]any{"at": carried("at")}, map[string]any{"at": observed("at")}),
			acting("third", map[string]any{"at": carried("at")}, map[string]any{"at": observed("at")}),
			returning(carried("at")),
		}, using("echo", "seed"), using("echo", "first"), using("echo", "second"), using("echo", "third"), then("seed", "first"), then("first", "second"), then("second", "third"), then("third", "first"), DraftEdge{From: "second", To: "finish", When: &Predicate{Path: "at", Equals: "done"}})},
		{"a judgement with code exporting its own result", withCode("answer", "answer", []DraftNode{{Symbol: "answer", Type: "process-step", Name: "answer", Body: Step{Version: 2, Key: "answer", Kind: "judgement", Input: map[string]any{}, Context: []ContextItem{roundItem("")}, Exports: map[string]any{"answer": observed("custom")}}}, returning(carried("answer"))}, prompted("answer"), then("answer", "finish"))},
		{"a value left by a step with code marked as a tool result", withCode("coded", "coded", []DraftNode{coding("coded", map[string]any{}, map[string]any{"kept": localValue("kept")}), answer(roundItem("kept")), returning(carried("answer"))}, prompted("answer"), DraftEdge{From: "coded", To: "answer", Name: "next"}, then("answer", "finish"))},
		{"a value on every one of three routes", missingOnRoute(len(routes))},
		{"a round on every one of three routes", plainOnRoute(len(routes))},
		{"an exception step reading the transport", handled()},
		{"the kind of a judgement without tools", exporting("kind")},
		{"the reply of a judgement without tools", exporting("reply")},
		{"the kind of a judgement with tools", exporting("kind", using("echo", "write"))},
		{"the reply of a judgement with tools", exporting("reply", using("echo", "write"))},
		{"the tool id of a judgement with tools", exporting("toolId", using("echo", "write"))},
		{"the arguments of a judgement with tools", exporting("args", using("echo", "write"))},
		{"a value below the arguments of a judgement with tools", exporting("args.query", using("echo", "write"))},
		{"the capability of a judgement with tools", exporting("capability", using("echo", "write"))},
		{"the whole result of a judgement", exporting("")},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if _, _, err := admitting(t).admit(context.Background(), test.draft); err != nil {
				where, _ := LocationOf(err)
				t.Fatalf("refused at %+v: %v", where, err)
			}
		})
	}
}

func TestRefusedDraftSendsNothing(t *testing.T) {
	t.Parallel()
	receiver := newTestReceiver(t, nil)
	setup := newOutboundSetupFor(t, receiver, 3, answers, outboundTestTool(), outboundLosingValue())
	operator, err := setup.boot()
	if err != nil {
		t.Fatal(err)
	}
	event, err := NewTaskController(context.Background(), operator).Start(context.Background(), TaskRequest{Task: "Append my note", Parameters: map[string]any{"name": "Ada"}})
	if err != nil {
		t.Fatal(err)
	}
	receipt := storedReceipt(t, setup.store, event.RunID)
	if len(receipt.Failures) == 0 {
		t.Fatalf("nothing was refused: %+v", event.TaskResponse)
	}
	refused := receipt.Failures[0]
	if refused.Stage != "publication" || refused.Code != "invalid_proposal" || refused.Step != "finish" || refused.Process != nil {
		t.Fatalf("refusal=%+v", refused)
	}
	if len(receiver.requests()) != 0 || len(capabilityStatuses(setup.store)) != 0 {
		t.Fatalf("requests=%d descriptors=%v", len(receiver.requests()), capabilityStatuses(setup.store))
	}
}
