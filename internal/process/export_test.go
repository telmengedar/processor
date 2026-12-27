package process_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
)

func fixtureBlueprints(t *testing.T) map[string]process.Blueprint {
	t.Helper()
	thinking := completion.NamedThinking("medium")
	return map[string]process.Blueprint{
		"gangolf-chat-v1":    gangolfChat("knowledge"),
		"gangolf-chat-v2":    v2Blueprint(t),
		"select":             process.SelectExample(),
		"workflow-retry":     process.WorkflowRetryExample(),
		"workflow-exception": process.WorkflowExceptionExample(),
		"operator":           process.OperatorBlueprint(thinking),
		"operator-ask":       process.OperatorBlueprintV3(thinking),
		"operator-grounded":  process.OperatorBlueprintGrounded(thinking),
		"generator":          process.GeneratorBlueprint(thinking),
		"generator-ask":      process.GeneratorBlueprintV3(thinking),
		"memorize-fixture":   memoryBlueprint(),
		"v1-context-node":    v1ContextNodeBlueprint(),
		"v2-context-node":    v2ContextNodeBlueprint(),
	}
}

func v1ContextNodeBlueprint() process.Blueprint {
	return process.Blueprint{Name: "V1 context node", Entry: "judge", Inputs: map[string]process.Declaration{"text": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}, Nodes: []process.DraftNode{
		{Symbol: "pick", Type: "process-tool", Name: "pick", Body: process.Tool{Version: 1, Name: "pick", Description: "Select supplied data.", Schema: process.Schema{Type: "object", AdditionalProperties: true}, Builtin: "select"}},
		{Symbol: "judge", Type: "process-step", Name: "judge", Body: map[string]any{"version": 1, "key": "judge", "kind": "judgement", "prompt": "Decide.", "context": []any{map[string]any{"key": "tool", "node": symbolic("pick"), "required": true}}}},
		{Symbol: "done", Type: "process-step", Name: "done", Body: process.Step{Version: 1, Key: "done", Kind: "return", Output: map[string]any{"reply": binding("state", "judge.reply")}}},
	}, Edges: []process.DraftEdge{{From: "judge", To: "done", Default: true}}}
}

func v2ContextNodeBlueprint() process.Blueprint {
	return process.Blueprint{Version: 2, Name: "V2 context node", Entry: "judge", Inputs: map[string]process.Declaration{"text": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}, Nodes: []process.DraftNode{
		{Symbol: "note", Type: "knowledge", Name: "note", Body: "synthetic note"},
		{Symbol: "judge_template", Type: "process-prompt-template", Name: "Judge template", Body: "Note: {{context.note}}"},
		{Symbol: "judge", Type: "process-step", Name: "judge", Body: map[string]any{"version": 2, "key": "judge", "kind": "judgement", "context": []any{map[string]any{"key": "note", "node": symbolic("note"), "required": true}}}},
		{Symbol: "done", Type: "process-step", Name: "done", Body: process.Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"reply": binding("transport", "reply")}}},
	}, Edges: []process.DraftEdge{{From: "judge_template", To: "judge", Role: "prompt"}, {From: "judge", To: "done", Default: true}}}
}

func literalBlueprint() process.Blueprint {
	return process.Blueprint{Name: "Literal numbers", Entry: "done", Inputs: map[string]process.Declaration{"text": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "integer"}}, Nodes: []process.DraftNode{
		{Symbol: "done", Type: "process-step", Name: "done", Body: process.Step{Version: 1, Key: "done", Kind: "return", Output: map[string]any{"reply": 102}}},
	}}
}

func exportRoundTrip(t *testing.T, b process.Blueprint) (first, second process.Blueprint) {
	t.Helper()
	ctx := context.Background()
	g, p := authored(t, b)
	snapshot, err := process.Load(ctx, g, process.Request{ProcessID: p.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	first, provenance, err := process.Export(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	var decoded process.Blueprint
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	if err := d.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	again, err := process.Import(ctx, g, decoded)
	if err != nil {
		t.Fatalf("exported blueprint was refused: %v", err)
	}
	reloaded, err := process.Load(ctx, g, process.Request{ProcessID: again.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	second, secondProvenance, err := process.Export(reloaded)
	if err != nil {
		t.Fatal(err)
	}
	if len(provenance) != len(b.Nodes) || len(secondProvenance) != len(b.Nodes) {
		t.Fatalf("provenance covers %d and %d of %d members", len(provenance), len(secondProvenance), len(b.Nodes))
	}
	digits := regexp.MustCompile(`\d+`)
	for symbol, entry := range provenance {
		fresh, ok := secondProvenance[symbol]
		if !ok || fresh.Node == entry.Node || fresh.Type != entry.Type {
			t.Fatalf("symbol %s: %+v then %+v", symbol, entry, fresh)
		}
		if entry.SHA256 != process.Hash(g.nodes[entry.Node].Content) {
			t.Fatalf("symbol %s: provenance hash is not the stored content hash", symbol)
		}
		oldContent, newContent := g.nodes[entry.Node].Content, g.nodes[fresh.Node].Content
		if entry.Type == "process-step" || entry.Type == "process-tool" {
			oldContent = digits.ReplaceAllStringFunc(oldContent, func(number string) string {
				if replacement, ok := oldToNewLater(number, provenance, secondProvenance); ok {
					return replacement
				}
				return number
			})
		}
		if oldContent != newContent {
			t.Fatalf("symbol %s: body changed across the round trip\nold %s\nnew %s", symbol, oldContent, newContent)
		}
	}
	edgeSet := func(members map[string]int64) []string {
		bySymbol := map[int64]string{}
		for symbol, id := range members {
			bySymbol[id] = symbol
		}
		rows := []string{}
		for _, e := range g.edges {
			from, fromOK := bySymbol[e.Source]
			to, toOK := bySymbol[e.Target]
			if fromOK && toOK {
				rows = append(rows, fmt.Sprintf("%s>%s|%s|%s", from, to, e.LinkType, e.Context))
			}
		}
		sort.Strings(rows)
		return rows
	}
	exportedMembers := map[string]int64{}
	for symbol, entry := range provenance {
		exportedMembers[symbol] = entry.Node
	}
	if len(edgeSet(exportedMembers)) == 0 && len(b.Edges) > 0 || !reflect.DeepEqual(edgeSet(exportedMembers), edgeSet(again.Members)) {
		t.Fatalf("edge sets differ: %v and %v", edgeSet(exportedMembers), edgeSet(again.Members))
	}
	return first, second
}

func oldToNewLater(number string, old, fresh map[string]process.Provenance) (string, bool) {
	id, err := strconv.ParseInt(number, 10, 64)
	if err != nil {
		return "", false
	}
	for symbol, entry := range old {
		if entry.Node == id {
			return strconv.FormatInt(fresh[symbol].Node, 10), true
		}
	}
	return "", false
}

func TestExportRoundTripsEveryFixtureBlueprint(t *testing.T) {
	t.Parallel()
	for name, blueprint := range fixtureBlueprints(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			first, second := exportRoundTrip(t, blueprint)
			a, _ := json.Marshal(first)
			b, _ := json.Marshal(second)
			if !bytes.Equal(a, b) {
				t.Fatalf("export is not stable across re-import:\n%s\n%s", a, b)
			}
			if len(first.Nodes) != len(blueprint.Nodes) || len(first.Edges) != len(blueprint.Edges) {
				t.Fatalf("exported %d nodes and %d edges from %d and %d", len(first.Nodes), len(first.Edges), len(blueprint.Nodes), len(blueprint.Edges))
			}
		})
	}
}

func TestExportIsDeterministicForOneRevision(t *testing.T) {
	t.Parallel()
	g, p := authored(t, process.WorkflowExceptionExample())
	var rendered [][]byte
	for range 3 {
		snapshot, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
		if err != nil {
			t.Fatal(err)
		}
		blueprint, provenance, err := process.Export(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(struct {
			process.Blueprint
			Provenance map[string]process.Provenance
		}{blueprint, provenance})
		rendered = append(rendered, raw)
	}
	if !bytes.Equal(rendered[0], rendered[1]) || !bytes.Equal(rendered[1], rendered[2]) {
		t.Fatal("one revision exported differently on repeated reads")
	}
}

func TestExportLeavesNonMemberNumbersLiteral(t *testing.T) {
	t.Parallel()
	b := literalBlueprint()
	g, p := authored(t, b)
	if p.Members["done"] != 102 {
		t.Fatalf("scenario broken: the literal 102 must equal a member id, member is %d", p.Members["done"])
	}
	snapshot, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	exported, _, err := process.Export(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(exported.Nodes[0].Body)
	if !bytes.Contains(raw, []byte(`"reply":102`)) || bytes.Contains(raw, []byte("nodeRef")) {
		t.Fatalf("literal data value was rewritten: %s", raw)
	}
}

var memberFieldDecisions = map[string]string{
	"Definition.ContextBytes":    "literal",
	"Definition.MaxVisits":       "literal",
	"Definition.MaxJudgements":   "literal",
	"Step.MaxOutputTokens":       "literal",
	"Definition.MaxDispatches":   "literal",
	"Definition.Exception":       "member",
	"Definition.Version":         "literal",
	"Member.ID":                  "definition",
	"Definition.Entry":           "member",
	"Step.Version":               "literal",
	"RetryPolicy.Attempts":       "literal",
	"Step.Tools":                 "member",
	"Step.Tool":                  "member",
	"ContextItem.Node":           "member",
	"Tool.Version":               "literal",
	"Tool.Code":                  "member",
	"GraphReadScope.Root":        "member",
	"GraphReadScope.ResultBytes": "literal",
	"GraphReadScope.MaxNodes":    "literal",
	"GraphWriteScope.Root":       "member",
	"MemoryTarget.Root":          "member",
	"MemoryTarget.Anchor":        "member",
	"MemoryTarget.Access":        "literal",
}

func integerFields(t reflect.Type, seen map[reflect.Type]bool, into map[string]bool) {
	if seen[t] {
		return
	}
	seen[t] = true
	for i := range t.NumField() {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		kind := field.Type
		for kind.Kind() == reflect.Pointer || kind.Kind() == reflect.Slice || kind.Kind() == reflect.Map {
			kind = kind.Elem()
		}
		switch {
		case kind.Kind() >= reflect.Int && kind.Kind() <= reflect.Uint64:
			into[t.Name()+"."+field.Name] = true
		case kind.Kind() == reflect.Struct && kind.PkgPath() == t.PkgPath():
			integerFields(kind, seen, into)
		}
	}
}

func TestEveryIntegerFieldOfTheStoredTypesHasAnExportDecision(t *testing.T) {
	t.Parallel()
	found := map[string]bool{}
	seen := map[reflect.Type]bool{}
	for _, stored := range []reflect.Type{reflect.TypeFor[process.Definition](), reflect.TypeFor[process.Step](), reflect.TypeFor[process.ContextItem](), reflect.TypeFor[process.Tool]()} {
		integerFields(stored, seen, found)
	}
	for field := range found {
		if _, ok := memberFieldDecisions[field]; !ok {
			t.Errorf("%s is an integer field with no export decision: decide whether it names a member node and teach Export", field)
		}
	}
	for field := range memberFieldDecisions {
		if !found[field] {
			t.Errorf("%s has a decision but is no longer a stored integer field", field)
		}
	}
}

func TestExportRewritesEveryMemberFieldTheDecisionsName(t *testing.T) {
	t.Parallel()
	covered := map[string]bool{}
	exported := func(b process.Blueprint) map[string]map[string]any {
		g, p := authored(t, b)
		snapshot, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
		if err != nil {
			t.Fatal(err)
		}
		blueprint, _, err := process.Export(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(blueprint)
		var decoded struct {
			Entry     string `json:"entry"`
			Exception string `json:"exception"`
			Nodes     []struct {
				Symbol string `json:"symbol"`
				Body   any    `json:"body"`
			} `json:"nodes"`
		}
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		bodies := map[string]map[string]any{"": {"entry": decoded.Entry, "exception": decoded.Exception}}
		for _, node := range decoded.Nodes {
			if body, ok := node.Body.(map[string]any); ok {
				bodies[node.Symbol] = body
			}
		}
		return bodies
	}
	isRef := func(v any) bool {
		m, ok := v.(map[string]any)
		_, named := m["nodeRef"].(string)
		return ok && named && len(m) == 1
	}
	bodies := exported(process.WorkflowExceptionExample())
	if bodies[""]["entry"] == "" || bodies[""]["exception"] == "" {
		t.Fatal("entry and exception symbols were not exported")
	}
	covered["Definition.Entry"], covered["Definition.Exception"] = true, true
	bodies = exported(gangolfChat("knowledge"))
	if !isRef(bodies["load_message"]["tool"]) {
		t.Fatalf("v1 tool member was not rewritten: %v", bodies["load_message"])
	}
	tools, _ := bodies["assess_situation"]["tools"].([]any)
	if len(tools) != 2 || !isRef(tools[0]) || !isRef(tools[1]) {
		t.Fatalf("v1 tools members were not rewritten: %v", tools)
	}
	covered["Step.Tool"], covered["Step.Tools"] = true, true
	for _, step := range []string{"judge"} {
		for _, b := range []process.Blueprint{v1ContextNodeBlueprint(), v2ContextNodeBlueprint()} {
			items, _ := exported(b)[step]["context"].([]any)
			if len(items) != 1 || !isRef(items[0].(map[string]any)["node"]) {
				t.Fatalf("context node member was not rewritten for %s: %v", b.Name, items)
			}
		}
	}
	covered["ContextItem.Node"] = true
	var memory map[string]any
	for _, body := range exported(memoryBlueprint()) {
		if target, ok := body["memory"].(map[string]any); ok {
			memory = target
		}
	}
	if !isRef(memory["root"]) || !isRef(memory["anchor"]) {
		t.Fatalf("memory target members were not rewritten: %v", memory)
	}
	covered["MemoryTarget.Root"], covered["MemoryTarget.Anchor"] = true, true
	for _, body := range exported(graphListBlueprint()) {
		if scope, ok := body["graphRead"].(map[string]any); ok {
			if !isRef(scope["root"]) {
				t.Fatal("graph read root not rewritten")
			}
			covered["GraphReadScope.Root"] = true
		}
	}
	for _, body := range exported(graphApplyBlueprint()) {
		if scope, ok := body["graphWrite"].(map[string]any); ok {
			if !isRef(scope["root"]) {
				t.Fatal("graph root not rewritten")
			}
			covered["GraphWriteScope.Root"] = true
		}
	}
	for _, body := range exported(codeToolBlueprint()) {
		if code, ok := body["code"]; ok {
			if !isRef(code) {
				t.Fatal("tool code member not rewritten")
			}
			covered["Tool.Code"] = true
		}
	}
	for field, decision := range memberFieldDecisions {
		if decision == "member" && !covered[field] {
			t.Errorf("%s is decided as a member field but no test shows Export rewriting it", field)
		}
	}
}

func TestExportRefusesAMemberReferenceOutsideTheRevision(t *testing.T) {
	t.Parallel()
	g, p := authored(t, gangolfChat("knowledge"))
	snapshot, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	for id, node := range snapshot.Nodes {
		if node.Name == "load_message" {
			node.Content = regexp.MustCompile(`"tool":\d+`).ReplaceAllString(node.Content, `"tool":999999`)
			snapshot.Nodes[id] = node
		}
	}
	if _, _, err := process.Export(snapshot); err == nil {
		t.Fatal("a reference outside the revision was exported")
	}
}

func codeToolBlueprint() process.Blueprint {
	b := graphApplyBlueprint()
	b.Name = "Code tool"
	b.Nodes[0] = process.DraftNode{Symbol: "source", Type: "process-tool-code", Name: "source", Body: "def run(args):\n return 1"}
	b.Nodes[1].Body = map[string]any{"version": 2, "name": "runner", "description": "Run synthetic code.", "schema": process.Schema{Type: "object", AdditionalProperties: true}, "code": symbolic("source")}
	return b
}

func TestImportExportRoundTripsUserPromptReference(t *testing.T) {
	t.Parallel()
	b := process.Blueprint{Version: 2, Name: "user prompt round trip", Entry: "judge", Inputs: map[string]process.Declaration{"task": {Type: "string"}}, Outputs: map[string]process.Declaration{"answer": {Type: "string"}}, Nodes: []process.DraftNode{
		{Symbol: "judge", Type: "process-step", Name: "judge", Body: map[string]any{"version": 2, "key": "judge", "kind": "judgement", "input": map[string]any{"task": binding("argument", "task")}}},
		{Symbol: "system_template", Type: "process-prompt-template", Name: "system_template", Body: "Judge the task."},
		{Symbol: "user_template", Type: "process-prompt-template", Name: "user_template", Body: "Task: {{context.input.task}}"},
		{Symbol: "end", Type: "process-step", Name: "end", Body: process.Step{Version: 2, Key: "end", Kind: "return", Output: map[string]any{"answer": "done"}}},
	}, Edges: []process.DraftEdge{{From: "system_template", To: "judge", Role: "prompt"}, {From: "user_template", To: "judge", Role: "userPrompt"}, {From: "judge", To: "end", Default: true}}}
	first, second := exportRoundTrip(t, b)
	roles := map[string]string{}
	for _, edge := range second.Edges {
		if edge.Role != "" {
			roles[edge.From] = edge.Role
		}
	}
	if len(first.Edges) != 3 || !reflect.DeepEqual(roles, map[string]string{"system_template": "prompt", "user_template": "userPrompt"}) {
		t.Fatalf("exported roles = %v from %+v", roles, first.Edges)
	}
}
