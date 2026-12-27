package process

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

const baseMessagesGolden = "8d2cb74c4ed17a4976128a3862d93e77b79cc671b1a73af2c7b472a2a7c73cf5"

func undeclaredFixture() (Step, *Snapshot, *transportRuntime) {
	step := Step{
		Prompt: "Judge {{context.subject}} given {{context.facts}} and {{context.input.task}}",
		Context: []ContextItem{
			{Key: "subject", Value: "caf\u00e9 <b> & more", Required: true},
			{Key: "facts", Value: map[string]any{"b": 2, "a": []any{"x", "<y>"}}, Required: true},
			{Key: "note", Node: 7, Required: true},
			{Key: "extra", Value: "optional admitted"},
			{Key: "huge", Value: strings.Repeat("h", 40000)},
			{Key: "round", Value: map[string]any{"source": "transport", "path": "round"}, ToolResult: true},
		},
	}
	s := &Snapshot{Nodes: map[int64]loop.Anchor{7: {Content: "node body"}}}
	call := &selectedCall{Call: completion.Call{ID: "c1", Name: "ask", Arguments: json.RawMessage(`{"q":"?"}`)}, Text: "asking", Result: json.RawMessage(`{"answer":"yes"}`)}
	r := &transportRuntime{data: map[string]any{"round": &capability{token: "tok", phase: "round", call: call}}, bound: math.MaxInt}
	return step, s, r
}

func TestV2MessagesWithoutUserTemplateMatchBaseGolden(t *testing.T) {
	t.Parallel()
	step, s, r := undeclaredFixture()
	r.bound = boundaryBytes
	messages, admissions, _, err := v2Messages(step, map[string]any{"task": "summarise", "limit": 3}, nil, s, r)
	if err != nil {
		t.Fatalf("v2Messages: %v", err)
	}
	if !admissions[3].Included || admissions[4].Included || !admissions[5].Included || len(messages) != 4 {
		t.Fatalf("fixture no longer covers admitted, dropped and round items: %+v messages=%d", admissions, len(messages))
	}
	if got := hashJSON(messages); got != baseMessagesGolden {
		t.Fatalf("message list changed: got %s want %s\n%s", got, baseMessagesGolden, mustJSON(messages))
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

const baseTraceGolden = "e4ab7f72044ac6ee5e022a91c8dc9b499713c6590e9c09896d881c7b62ba88ce"

func traceBlueprint(prompt, userPrompt string, input any, context []any) Blueprint {
	judge := map[string]any{"version": 2, "key": "judge", "kind": "judgement", "context": context}
	if input != nil {
		judge["input"] = input
	}
	nodes := []DraftNode{
		{Symbol: "judge", Type: "process-step", Name: "judge", Body: judge},
		{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: prompt},
		{Symbol: "end", Type: "process-step", Name: "end", Body: Step{Version: 2, Key: "end", Kind: "return", Output: map[string]any{"answer": "done"}}},
	}
	edges := []DraftEdge{{From: "prompt", To: "judge", Role: "prompt"}, {From: "judge", To: "end", Default: true}}
	if userPrompt != "" {
		nodes = append(nodes, DraftNode{Symbol: "user_prompt", Type: "process-prompt-template", Name: "user_prompt", Body: userPrompt})
		edges = append(edges, DraftEdge{From: "user_prompt", To: "judge", Role: "userPrompt"})
	}
	return Blueprint{Version: 2, Name: "user template trace", Entry: "judge", Inputs: map[string]Declaration{"task": {Type: "string"}, "subject": {Type: "string"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}, Nodes: nodes, Edges: edges}
}

func subjectContext() []any {
	return []any{map[string]any{"key": "subject", "value": argument("subject"), "required": true}}
}

func taskInput() any { return map[string]any{"task": argument("task")} }

func runTrace(t *testing.T, b Blueprint) (Trace, []completion.Message, *draftGraph, Publication) {
	t.Helper()
	g := &draftGraph{nodes: map[int64]loop.Anchor{}}
	p, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	var sent []completion.Message
	m := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
		sent = r.Messages
		return completion.Result{Text: "ok", FinishReason: "stop"}, nil
	})
	r := (&Engine{Graph: g, Model: m}).Run(context.Background(), Request{ProcessID: p.ProcessID, Arguments: map[string]any{"task": "summarise", "subject": "cats"}})
	if r.Error != nil || len(r.Trace) == 0 {
		t.Fatalf("run failed: %+v", r)
	}
	trace := r.Trace[0]
	trace.ElapsedMS = 0
	return trace, sent, g, p
}

func TestTraceOmitsUserTemplateHashWithoutUserTemplate(t *testing.T) {
	t.Parallel()
	trace, sent, _, _ := runTrace(t, traceBlueprint("Judge {{context.subject}}", "", taskInput(), subjectContext()))
	if len(sent) != 2 || trace.TemplateHash == "" {
		t.Fatalf("scenario did not run a v2 judgement: messages=%d trace=%+v", len(sent), trace)
	}
	encoded := mustJSON(trace)
	if strings.Contains(encoded, "userTemplateHash") {
		t.Fatalf("trace row names a user template hash: %s", encoded)
	}
	if got := Hash(encoded); got != baseTraceGolden {
		t.Fatalf("trace row changed: got %s want %s\n%s", got, baseTraceGolden, encoded)
	}
}

func declaredFixture() (Step, *Snapshot, *transportRuntime) {
	step, s, r := undeclaredFixture()
	step.userPrompt = "Please judge {{context.subject}}.\nFacts: {{context.facts}}\nNote: {{context.note}}\nTask: {{context.input.task}}\nExtra: {{context.extra}}"
	step.userTemplateID = 9
	return step, s, r
}

func TestV2UserTemplateRendersTheUserMessage(t *testing.T) {
	t.Parallel()
	step, s, r := declaredFixture()
	messages, _, _, err := v2Messages(step, map[string]any{"task": "summarise", "limit": 3}, nil, s, r)
	if err != nil {
		t.Fatalf("v2Messages: %v", err)
	}
	want := "Please judge caf\u00e9 <b> & more.\nFacts: {\"a\":[\"x\",\"\\u003cy\\u003e\"],\"b\":2}\nNote: node body\nTask: summarise\nExtra: optional admitted"
	if len(messages) != 4 || messages[1].Role != "user" || messages[1].Content != want {
		t.Fatalf("user message is not the rendered template: %+v", messages)
	}
}

func TestV2UserTemplateSendsNoContextJSON(t *testing.T) {
	t.Parallel()
	step, s, r := declaredFixture()
	input := map[string]any{"task": "summarise", "limit": 3}
	undeclared, ud, uc := undeclaredFixture()
	before, _, _, err := v2Messages(undeclared, input, nil, ud, uc)
	if err != nil || !strings.Contains(before[1].Content, `"input":{"limit":3,"task":"summarise"}`) {
		t.Fatalf("scenario broken: the undeclared step does not send the JSON dump: %v %+v", err, before)
	}
	messages, _, _, err := v2Messages(step, input, nil, s, r)
	if err != nil {
		t.Fatalf("v2Messages: %v", err)
	}
	for _, message := range messages {
		if strings.Contains(message.Content, `"input"`) || strings.Contains(message.Content, `"limit"`) {
			t.Fatalf("a message carries the JSON encoding of the context: %+v", message)
		}
	}
}

func TestV2UserTemplateReferenceMakesKeyRequired(t *testing.T) {
	t.Parallel()
	item := ContextItem{Key: "late", Value: map[string]any{"source": "argument", "path": "missing"}}
	skipped := Step{Prompt: "p", userPrompt: "u", userTemplateID: 9, Context: []ContextItem{item}}
	_, admissions, _, err := v2Messages(skipped, nil, nil, &Snapshot{}, &transportRuntime{data: map[string]any{}, bound: math.MaxInt})
	if err != nil || admissions[0].Included {
		t.Fatalf("scenario broken: an unreferenced optional item that cannot be resolved should be skipped: included=%v error=%v", admissions[0].Included, err)
	}
	referenced := Step{Prompt: "p", userPrompt: "{{context.late}}", userTemplateID: 9, Context: []ContextItem{item}}
	messages, _, _, err := v2Messages(referenced, nil, nil, &Snapshot{}, &transportRuntime{data: map[string]any{}, bound: math.MaxInt})
	if typed, ok := err.(*Error); !ok || typed.Code != "invalid_binding" || len(messages) != 0 {
		t.Fatalf("an item referenced only by the user template was not required: error=%v messages=%d", err, len(messages))
	}
}

func TestV2UserTemplateBoundCountsRenderedMessage(t *testing.T) {
	t.Parallel()
	step := Step{Prompt: "p", userPrompt: "Say: {{context.message}}", userTemplateID: 9, Context: []ContextItem{{Key: "message", Value: "hello", Required: true}}}
	data := map[string]any{"background": strings.Repeat("b", 500)}
	wire, _ := json.Marshal([]completion.Message{{Role: "system", Content: "p"}, {Role: "user", Content: "Say: hello"}})
	size := len(wire) + transportBytes(data)

	messages, _, _, err := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: data, bound: size})
	if err != nil || messages[1].Content != "Say: hello" {
		t.Fatalf("a message list of exactly %d bytes was refused at a bound of %d: %v", size, size, err)
	}
	_, _, _, err = v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: data, bound: size - 1})
	if typed, ok := err.(*Error); !ok || typed.Code != "context_bound" {
		t.Fatalf("a message list of %d bytes was admitted at a bound of %d: %v", size, size-1, err)
	}
}

func TestV2UserTemplateKeepsNativeToolRound(t *testing.T) {
	t.Parallel()
	step, s, r := declaredFixture()
	messages, admissions, _, err := v2Messages(step, map[string]any{"task": "summarise"}, nil, s, r)
	if err != nil {
		t.Fatalf("v2Messages: %v", err)
	}
	if !admissions[5].Included || strings.Contains(step.userPrompt+step.Prompt, "context.round") {
		t.Fatalf("scenario broken: the tool result is unreferenced and must be admitted: %+v", admissions)
	}
	roles := []string{}
	for _, message := range messages {
		roles = append(roles, message.Role)
	}
	if strings.Join(roles, ",") != "system,user,assistant,tool" || messages[3].Content != `{"answer":"yes"}` {
		t.Fatalf("the native round does not follow the user message: %+v", messages)
	}
}

func TestEngineRecordsUserTemplateHash(t *testing.T) {
	t.Parallel()
	b := traceBlueprint("Judge", "Subject: {{context.subject}}\nTask: {{context.input.task}}", taskInput(), subjectContext())
	trace, sent, g, p := runTrace(t, b)
	pin := Hash(g.nodes[p.Members["user_prompt"]].Content)
	if len(sent) != 2 || sent[1].Content != "Subject: cats\nTask: summarise" {
		t.Fatalf("scenario broken: the user template was not sent: %+v", sent)
	}
	if trace.UserTemplateHash != pin || trace.TemplateHash == "" || trace.UserTemplateHash == trace.TemplateHash {
		t.Fatalf("userTemplateHash = %q, want the member pin %q (templateHash %q)", trace.UserTemplateHash, pin, trace.TemplateHash)
	}
}

func TestLoadRefusesContextItemInvisibleUnderUserTemplate(t *testing.T) {
	t.Parallel()
	control := traceBlueprint("Judge {{context.subject}}", "Task: {{context.input.task}}", taskInput(), subjectContext())
	if _, err := Import(context.Background(), &draftGraph{nodes: map[int64]loop.Anchor{}}, control); err != nil {
		t.Fatalf("scenario broken: the control definition was refused: %v", err)
	}
	b := traceBlueprint("Judge", "Task: {{context.input.task}}", taskInput(), subjectContext())
	refusal := importRefusal(t, b)
	where, _ := refusal.Location()
	if refusal.Code != "invalid_definition" || where.Field != "context" || !strings.Contains(refusal.Message, "subject") {
		t.Fatalf("refusal = %+v at %+v", refusal, where)
	}
}

func TestLoadRefusesInputInvisibleUnderUserTemplate(t *testing.T) {
	t.Parallel()
	control := traceBlueprint("Judge {{context.subject}}", "About {{context.subject}}", nil, subjectContext())
	if _, err := Import(context.Background(), &draftGraph{nodes: map[int64]loop.Anchor{}}, control); err != nil {
		t.Fatalf("scenario broken: a step without input must not need an input reference: %v", err)
	}
	b := traceBlueprint("Judge {{context.subject}}", "About {{context.subject}}", taskInput(), subjectContext())
	refusal := importRefusal(t, b)
	where, _ := refusal.Location()
	if refusal.Code != "invalid_definition" || where.Field != "input" {
		t.Fatalf("refusal = %+v at %+v", refusal, where)
	}
}

func TestLoadAcceptsItemReferencedBySystemTemplateOnly(t *testing.T) {
	t.Parallel()
	b := traceBlueprint("Judge {{context.subject}} and {{context.input.task}}", "Please answer.", taskInput(), subjectContext())
	trace, sent, _, _ := runTrace(t, b)
	if len(sent) != 2 || sent[1].Content != "Please answer." || trace.UserTemplateHash == "" {
		t.Fatalf("definition ran with the wrong messages: %+v", sent)
	}
}

func TestLoadRefusesUnknownKeyInUserTemplate(t *testing.T) {
	t.Parallel()
	control := traceBlueprint("Judge", "Task: {{context.input.task}} {{context.subject}}", taskInput(), subjectContext())
	if _, err := Import(context.Background(), &draftGraph{nodes: map[int64]loop.Anchor{}}, control); err != nil {
		t.Fatalf("scenario broken: the control definition was refused: %v", err)
	}
	b := traceBlueprint("Judge", "Task: {{context.input.task}} {{context.subject}} {{context.ghost}}", taskInput(), subjectContext())
	if refusal := importRefusal(t, b); refusal.Code != "invalid_definition" || !strings.Contains(refusal.Message, "unknown template context") {
		t.Fatalf("refusal = %+v", refusal)
	}
}

func TestLoadRefusesInvalidUserPromptReferences(t *testing.T) {
	t.Parallel()
	const user = "Task: {{context.input.task}} {{context.subject}}"
	control := traceBlueprint("Judge", user, taskInput(), subjectContext())
	if _, err := Import(context.Background(), &draftGraph{nodes: map[int64]loop.Anchor{}}, control); err != nil {
		t.Fatalf("scenario broken: the control definition was refused: %v", err)
	}
	cases := []struct {
		name   string
		user   string
		change func(*Blueprint)
	}{
		{"second user prompt", user, func(b *Blueprint) {
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "second", Type: "process-prompt-template", Name: "second", Body: "Again."})
			b.Edges = append(b.Edges, DraftEdge{From: "second", To: "judge", Role: "userPrompt"})
		}},
		{"non-judgement target", "", func(b *Blueprint) {
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "stray", Type: "process-prompt-template", Name: "stray", Body: "Stray."})
			b.Edges = append(b.Edges, DraftEdge{From: "stray", To: "end", Role: "userPrompt"})
		}},
		{"non-template source", "", func(b *Blueprint) {
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "note", Type: "knowledge", Name: "note", Body: "text"})
			b.Edges = append(b.Edges, DraftEdge{From: "note", To: "judge", Role: "userPrompt"})
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := traceBlueprint("Judge {{context.subject}}", c.user, taskInput(), subjectContext())
			c.change(&b)
			if refusal := importRefusal(t, b); refusal.Code != "invalid_definition" || refusal.Message != "invalid user prompt reference" {
				t.Fatalf("refusal = %+v", refusal)
			}
		})
	}
}

func TestLoadRefusesOptionalContextItemInvisibleUnderUserTemplate(t *testing.T) {
	t.Parallel()
	optional := []any{map[string]any{"key": "subject", "value": argument("subject"), "required": false}}
	control := traceBlueprint("Judge", "Task: {{context.input.task}} {{context.subject}}", taskInput(), optional)
	if _, err := Import(context.Background(), &draftGraph{nodes: map[int64]loop.Anchor{}}, control); err != nil {
		t.Fatalf("scenario broken: a referenced optional item was refused: %v", err)
	}
	refusal := importRefusal(t, traceBlueprint("Judge", "Task: {{context.input.task}}", taskInput(), optional))
	where, _ := refusal.Location()
	if refusal.Code != "invalid_definition" || where.Field != "context" || !strings.Contains(refusal.Message, "subject") {
		t.Fatalf("refusal = %+v at %+v", refusal, where)
	}
}

func TestLoadRefusesEmptyUserTemplate(t *testing.T) {
	t.Parallel()
	b := traceBlueprint("Judge", "Task.", nil, nil)
	if _, err := Import(context.Background(), &draftGraph{nodes: map[int64]loop.Anchor{}}, b); err != nil {
		t.Fatalf("scenario broken: the control definition was refused: %v", err)
	}
	for i := range b.Nodes {
		if b.Nodes[i].Symbol == "user_prompt" {
			b.Nodes[i].Body = ""
		}
	}
	if refusal := importRefusal(t, b); refusal.Code != "invalid_definition" || refusal.Message != "invalid judgement" {
		t.Fatalf("refusal = %+v", refusal)
	}
}

func TestV2UserTemplateRenderFailureIsInvalidTemplate(t *testing.T) {
	t.Parallel()
	input := map[string]any{"task": "summarise"}
	ok := Step{Prompt: "p", userPrompt: "{{context.input.task}}", userTemplateID: 9}
	if _, _, _, err := v2Messages(ok, input, nil, &Snapshot{}, &transportRuntime{data: map[string]any{}, bound: math.MaxInt}); err != nil {
		t.Fatalf("scenario broken: the control template failed to render: %v", err)
	}
	broken := Step{Prompt: "p", userPrompt: "{{context.input.missing}}", userTemplateID: 9}
	_, _, _, err := v2Messages(broken, input, nil, &Snapshot{}, &transportRuntime{data: map[string]any{}, bound: math.MaxInt})
	if typed, isError := err.(*Error); !isError || typed.Code != "invalid_template" {
		t.Fatalf("a user template that fails to render was not invalid_template: %v", err)
	}
}

func TestLoadAcceptsToolResultItemUnreferencedByUserTemplate(t *testing.T) {
	t.Parallel()
	round := ContextItem{Key: "round", Value: carried("round"), ToolResult: true, Required: true}
	step := Step{Version: 2, Key: "judge", Kind: "judgement", Prompt: "Judge", userPrompt: "Answer.", userTemplateID: 9, Context: []ContextItem{round}}
	if err := validateStepV2(step, &Snapshot{}); err != nil {
		t.Fatalf("tool result item needs no reference: %v", err)
	}
	step.Context = append(step.Context, ContextItem{Key: "plain", Value: "x", Required: true})
	if err := validateStepV2(step, &Snapshot{}); err == nil {
		t.Fatal("scenario broken: a plain item without a reference must be refused")
	}
}
