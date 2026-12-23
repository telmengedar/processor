package workflow_test

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func TestEveryStepKindHasADescription(t *testing.T) {
	t.Parallel()
	for version, kinds := range workflow.NewCatalogue().StepKinds {
		if len(kinds) == 0 {
			t.Fatalf("scenario broken: version %s lists no kinds", version)
		}
		for _, kind := range kinds {
			if strings.TrimSpace(kind.Description) == "" {
				t.Errorf("version %s kind %s has no description", version, kind.Kind)
			}
		}
	}
}

func loaderMemberTypes(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../process/load.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	ast.Inspect(file, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok {
			return true
		}
		tag, ok := sw.Tag.(*ast.SelectorExpr)
		if !ok || tag.Sel.Name != "Type" {
			return true
		}
		for _, clause := range sw.Body.List {
			for _, expr := range clause.(*ast.CaseClause).List {
				if literal, ok := expr.(*ast.BasicLit); ok {
					if name, err := strconv.Unquote(literal.Value); err == nil {
						names = append(names, name)
					}
				}
			}
		}
		return false
	})
	slices.Sort(names)
	return names
}

func withMember(b process.Blueprint, node process.DraftNode) process.Blueprint {
	b.Nodes = append(slices.Clone(b.Nodes), node)
	return b
}

func TestMemberTypesMatchTheLoader(t *testing.T) {
	t.Parallel()
	catalogue := workflow.NewCatalogue()
	listed := []string{}
	for _, member := range catalogue.MemberTypes {
		listed = append(listed, member.Type)
		if strings.TrimSpace(member.Description) == "" {
			t.Errorf("%s has no description", member.Type)
		}
	}
	slices.Sort(listed)
	if loader := loaderMemberTypes(t); len(loader) != 5 || !slices.Equal(listed, loader) {
		t.Fatalf("catalogue lists %v, the loader treats %v", listed, loader)
	}
	hosts := map[string][2]string{
		"process-step":            {"judgement", "s"},
		"process-tool":            {"action", "pick"},
		"process-prompt-template": {"judgement", "template"},
		"process-step-code":       {"code", "logic"},
		"process-tool-code":       {"code-tool", "source"},
	}
	for _, member := range catalogue.MemberTypes {
		kind, symbol := hosts[member.Type][0], hosts[member.Type][1]
		b := baseBlueprint(2, kind)
		if kind == "code-tool" {
			b = codeToolBlueprint()
		}
		if err := accepted(b); err != nil {
			t.Fatalf("scenario broken: the base %s definition is refused: %v", kind, err)
		}
		valid := nodeOf(&b, symbol).Body
		_, isText := valid.(string)
		if isText != (member.Body == "text") {
			t.Errorf("%s is listed with a %s body but the loader accepts a body of the other kind", member.Type, member.Body)
		}
		wrong := clone(t, b)
		if member.Body == "json" {
			encoded, err := json.Marshal(valid)
			if err != nil {
				t.Fatal(err)
			}
			nodeOf(&wrong, symbol).Body = string(encoded)
			if accepted(wrong) == nil {
				t.Errorf("%s is listed with a json body but the loader accepts the same content as text", member.Type)
			}
			continue
		}
		nodeOf(&wrong, symbol).Body = map[string]any{"text": valid}
		if err := accepted(wrong); err == nil || !strings.Contains(err.Error(), "raw text") {
			t.Errorf("%s is listed with a text body but the loader's verdict on a JSON body is %v", member.Type, err)
		}
	}
	data := catalogue.DataMembers
	if data.Body != "text" || !slices.Equal(data.Excluded, []string{"process"}) || strings.TrimSpace(data.Description) == "" {
		t.Fatalf("data member rule is %+v", data)
	}
	base := baseBlueprint(2, "judgement")
	if err := accepted(withMember(base, process.DraftNode{Symbol: "note", Type: "knowledge", Name: "note", Body: "some text"})); err != nil {
		t.Errorf("a data member with a text body is refused: %v", err)
	}
	if accepted(withMember(base, process.DraftNode{Symbol: "note", Type: "knowledge", Name: "note", Body: map[string]any{"a": "b"}})) == nil {
		t.Error("a data member with a JSON body was accepted")
	}
	for _, excluded := range data.Excluded {
		if accepted(withMember(base, process.DraftNode{Symbol: "note", Type: excluded, Name: "note", Body: "some text"})) == nil {
			t.Errorf("a data member of the excluded type %s was accepted", excluded)
		}
	}
}

func referenceBlueprint(kind string, counts map[string]int) process.Blueprint {
	fields := map[string]any{}
	switch kind {
	case "return":
		fields["output"] = map[string]any{"reply": "x"}
	}
	if kind == "code" || counts["code"] > 0 {
		fields["input"] = map[string]any{}
	}
	b := process.Blueprint{Version: 2, Name: "Reference fixture", Entry: "s", Inputs: map[string]process.Declaration{"text": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}}
	b.Nodes = []process.DraftNode{step(2, "s", kind, fields)}
	if kind != "return" {
		b.Nodes = append(b.Nodes, finish(2))
		b.Edges = []process.DraftEdge{{From: "s", To: "done", Default: true}}
	}
	for role, count := range counts {
		for i := range count {
			symbol := fmt.Sprintf("%s%d", role, i)
			node := process.DraftNode{Symbol: symbol, Name: symbol}
			switch role {
			case "prompt":
				node.Type, node.Body = "process-prompt-template", "Decide."
			case "userPrompt":
				node.Type, node.Body = "process-prompt-template", "Decide {{context.input}}."
			case "tool":
				node.Type, node.Body = "process-tool", process.Tool{Version: 2, Name: symbol, Description: "Select supplied data.", Schema: process.Schema{Type: "object", AdditionalProperties: true}, Builtin: "select"}
			case "code":
				node.Type, node.Body = "process-step-code", "def execute(context): return {'mode':'result','value':None}"
			}
			b.Nodes = append(b.Nodes, node)
			b.Edges = append(b.Edges, process.DraftEdge{From: symbol, To: "s", Role: role})
		}
	}
	return b
}

func referenceCountAllowed(rules []workflow.ReferenceRule, kind string, counts map[string]int) bool {
	for _, rule := range rules {
		index := slices.IndexFunc(rule.Targets, func(target workflow.ReferenceTarget) bool { return target.Kind == kind })
		switch {
		case index < 0 && counts[rule.Role] != 0:
			return false
		case index >= 0 && (counts[rule.Role] < rule.Targets[index].Min || rule.Targets[index].Max != nil && counts[rule.Role] > *rule.Targets[index].Max):
			return false
		}
	}
	return true
}

func TestReferenceRulesMatchTheLoader(t *testing.T) {
	t.Parallel()
	rules := workflow.NewCatalogue().ReferenceRules
	if len(rules) != 4 {
		t.Fatalf("catalogue lists %d reference rules", len(rules))
	}
	for _, kind := range []string{"code", "action", "judgement", "return"} {
		t.Run(kind, func(t *testing.T) {
			accepting, refusing := 0, 0
			for prompts := range 4 {
				for tools := range 4 {
					for codes := range 4 {
						for userPrompts := range 4 {
							counts := map[string]int{"prompt": prompts, "tool": tools, "code": codes, "userPrompt": userPrompts}
							want := referenceCountAllowed(rules, kind, counts)
							err := accepted(referenceBlueprint(kind, counts))
							if (err == nil) != want {
								t.Errorf("%v: catalogue says allowed=%v, loader said %v", counts, want, err)
							}
							if want {
								accepting++
							} else {
								refusing++
							}
						}
					}
				}
			}
			if accepting == 0 || refusing == 0 {
				t.Fatalf("scenario broken: %d allowed and %d refused combinations", accepting, refusing)
			}
		})
	}
}

func TestToolReferenceConstraintMatchesTheLoader(t *testing.T) {
	t.Parallel()
	constrained := []string{}
	for _, rule := range workflow.NewCatalogue().ReferenceRules {
		for _, target := range rule.Targets {
			if target.Constraint != "" {
				constrained = append(constrained, rule.Role+" into "+target.Kind)
			}
		}
	}
	if !slices.Equal(constrained, []string{"tool into judgement", "code into code", "code into action", "code into judgement", "userPrompt into judgement"}) {
		t.Fatalf("constrained references are %v", constrained)
	}
	judgement := func(first, second process.Tool) process.Blueprint {
		b := referenceBlueprint("judgement", map[string]int{"prompt": 1, "tool": 2})
		nodeOf(&b, "tool0").Body, nodeOf(&b, "tool1").Body = first, second
		return b
	}
	named := func(name, builtin string) process.Tool {
		return process.Tool{Version: 2, Name: name, Description: "d", Schema: process.Schema{Type: "object", AdditionalProperties: true}, Builtin: builtin}
	}
	if err := accepted(judgement(named("a", "select"), named("b", "select"))); err != nil {
		t.Fatalf("scenario broken: two distinct tools are refused: %v", err)
	}
	if accepted(judgement(named("a", "select"), named("a", "recall"))) == nil {
		t.Error("two tools with one name were accepted by a judgement")
	}
	if accepted(judgement(named("a", "select"), named("b", "execute_selected_tool"))) == nil {
		t.Error("execute_selected_tool was accepted by a judgement")
	}
	for _, kind := range []string{"code", "action", "judgement"} {
		counts := map[string]int{"code": 1, "tool": 1, "prompt": 1}
		if kind != "action" {
			counts["tool"] = 0
		}
		if kind != "judgement" {
			counts["prompt"] = 0
		}
		for name, input := range map[string]any{"absent": nil, "not an object": "x", "with result": map[string]any{"result": "x"}} {
			b := referenceBlueprint(kind, counts)
			if err := accepted(b); err != nil {
				t.Fatalf("scenario broken: a %s step with code and an object input is refused: %v", kind, err)
			}
			if input == nil {
				delete(body(&b, "s"), "input")
			} else {
				body(&b, "s")["input"] = input
			}
			if accepted(b) == nil {
				t.Errorf("a %s step with code and an input that is %s was accepted", kind, name)
			}
		}
	}
	action := referenceBlueprint("action", map[string]int{"tool": 1})
	nodeOf(&action, "tool0").Body = named("a", "execute_selected_tool")
	if err := accepted(action); err != nil {
		t.Errorf("execute_selected_tool is refused by an action: %v", err)
	}
}

func transitionBlueprint(version int, kind string, withCode bool, transitions []process.DraftEdge) process.Blueprint {
	b := baseBlueprint(version, kind)
	b.Nodes = slices.DeleteFunc(b.Nodes, func(n process.DraftNode) bool { return n.Symbol == "done" })
	b.Edges = slices.DeleteFunc(b.Edges, func(e process.DraftEdge) bool { return e.Role == "" })
	if withCode && kind != "code" {
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "logic", Type: "process-step-code", Name: "logic", Body: "def execute(context): return {'mode':'result','value':None}"})
		b.Edges = append(b.Edges, process.DraftEdge{From: "logic", To: "s", Role: "code"})
		body(&b, "s")["input"] = map[string]any{}
	}
	for i, transition := range transitions {
		transition.From, transition.To = "s", fmt.Sprintf("t%d", i)
		b.Nodes = append(b.Nodes, step(version, transition.To, "return", map[string]any{"output": map[string]any{"reply": "x"}}))
		b.Edges = append(b.Edges, transition)
	}
	return b
}

func selectorOf(edge process.DraftEdge) string {
	switch {
	case edge.Default:
		return "default"
	case edge.When != nil:
		return "when"
	}
	return "name"
}

func transitionsAllowed(rules workflow.TransitionRules, kind string, withCode bool, transitions []process.DraftEdge) bool {
	row := rules.Kinds[slices.IndexFunc(rules.Kinds, func(r workflow.TransitionRule) bool { return r.Kind == kind })]
	minimum, selectors := row.Min, rules.SelectorsWithoutCode
	if withCode {
		minimum, selectors = row.MinWithCode, rules.SelectorsWithCode
	}
	if len(transitions) < minimum || row.Max != nil && len(transitions) > *row.Max {
		return false
	}
	defaults, names := 0, map[string]bool{}
	for _, transition := range transitions {
		if !slices.Contains(selectors, selectorOf(transition)) {
			return false
		}
		if transition.Default {
			defaults++
		}
		if transition.Name != "" {
			if rules.UniqueNames && names[transition.Name] {
				return false
			}
			names[transition.Name] = true
		}
	}
	return defaults <= rules.MaxDefaults
}

func TestTransitionRulesMatchTheLoader(t *testing.T) {
	t.Parallel()
	when := func(path string) process.DraftEdge {
		return process.DraftEdge{When: &process.Predicate{Path: path, Equals: "x"}}
	}
	fallback, named := process.DraftEdge{Default: true}, func(name string) process.DraftEdge { return process.DraftEdge{Name: name} }
	sets := [][]process.DraftEdge{
		nil, {fallback}, {fallback, fallback}, {when("kind")}, {named("go")}, {when("kind"), fallback},
		{named("a"), named("a")}, {named("a"), named("b")}, {named("a"), fallback}, {when("kind"), when("other"), fallback},
	}
	catalogue := workflow.NewCatalogue()
	for version, rules := range catalogue.TransitionRules {
		kinds := []string{}
		for _, row := range rules.Kinds {
			kinds = append(kinds, row.Kind)
		}
		listed := []string{}
		for _, kind := range catalogue.StepKinds[version] {
			listed = append(listed, kind.Kind)
		}
		if !slices.Equal(kinds, listed) {
			t.Fatalf("version %s has transition rules for %v but step kinds %v", version, kinds, listed)
		}
		number, _ := strconv.Atoi(version)
		for _, kind := range kinds {
			for _, withCode := range []bool{false, true} {
				if withCode && (number == 1 || kind == "return") {
					continue
				}
				t.Run(fmt.Sprintf("v%d/%s/code=%v", number, kind, withCode), func(t *testing.T) {
					if kind == "code" && !withCode {
						b := transitionBlueprint(number, kind, true, []process.DraftEdge{fallback})
						if err := accepted(b); err != nil {
							t.Fatalf("scenario broken: a code step with code and a default transition is refused: %v", err)
						}
						b.Nodes = slices.DeleteFunc(b.Nodes, func(n process.DraftNode) bool { return n.Symbol == "logic" })
						b.Edges = slices.DeleteFunc(b.Edges, func(e process.DraftEdge) bool { return e.Role != "" })
						if accepted(b) == nil {
							t.Fatal("a code step without code was accepted")
						}
						return
					}
					accepting, refusing := 0, 0
					for _, set := range sets {
						want := transitionsAllowed(rules, kind, withCode, set)
						err := accepted(transitionBlueprint(number, kind, withCode, slices.Clone(set)))
						if (err == nil) != want {
							t.Errorf("%v: catalogue says allowed=%v, loader said %v", set, want, err)
						}
						if want {
							accepting++
						} else {
							refusing++
						}
					}
					if accepting == 0 && kind != "return" || refusing == 0 {
						t.Fatalf("scenario broken: %d allowed and %d refused sets", accepting, refusing)
					}
				})
			}
		}
	}
}

func TestTransitionConditionMatchesTheLoader(t *testing.T) {
	t.Parallel()
	condition := workflow.NewCatalogue().TransitionRules["2"].Condition
	if strings.TrimSpace(condition.Path) == "" || strings.TrimSpace(condition.Equals) == "" {
		t.Fatalf("condition is not described: %+v", condition)
	}
	try := func(path string, equals any) error {
		return accepted(transitionBlueprint(2, "action", false, []process.DraftEdge{{When: &process.Predicate{Path: path, Equals: equals}}}))
	}
	for _, equals := range []any{"x", 1.5, true, nil, map[string]any{"a": "b"}} {
		if err := try("kind.inner", equals); err != nil {
			t.Errorf("a dotted path equal to %v is refused: %v", equals, err)
		}
	}
	for _, path := range []string{"", "a b", "a..b", "1a", ".a"} {
		if try(path, "x") == nil {
			t.Errorf("the path %q was accepted", path)
		}
	}
}

type placement struct{ handler, scripted bool }

func placed(field, source string, where placement) (process.Blueprint, bool) {
	value := map[string]any{"reply": bind(source, "text")}
	host, hostKind := "s", ""
	switch {
	case field == "input" && where.handler:
		hostKind = "code"
	case field == "input":
		hostKind = map[bool]string{false: "action", true: "code"}[where.scripted]
	case field == "output":
		hostKind = "return"
	case field == "context" && where.handler:
		return process.Blueprint{}, false
	case field == "context":
		hostKind = "judgement"
	case field == "exports" && where.handler:
		hostKind = "code"
	default:
		hostKind = "action"
	}
	if hostKind == "return" && where.scripted || hostKind == "code" && !where.scripted || field == "exports" && where.handler && !where.scripted {
		return process.Blueprint{}, false
	}
	if where.handler {
		host = "h"
	}
	var b process.Blueprint
	if where.handler {
		b = baseBlueprint(2, "return")
		b.Exception = "h"
		b.Nodes = append(b.Nodes, step(2, "h", hostKind, map[string]any{"output": map[string]any{"reply": "x"}}))
		if hostKind == "code" {
			delete(body(&b, "h"), "output")
			body(&b, "h")["input"] = map[string]any{}
			b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "logic", Type: "process-step-code", Name: "logic", Body: "def execute(context): return {'mode':'result','value':None}"})
			b.Edges = append(b.Edges, process.DraftEdge{From: "logic", To: "h", Role: "code"})
		}
	} else {
		b = baseBlueprint(2, hostKind)
		if field == "exports" && where.scripted && hostKind == "action" {
			b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "logic", Type: "process-step-code", Name: "logic", Body: "def execute(context): return {'mode':'result','value':None}"})
			b.Edges = append(b.Edges, process.DraftEdge{From: "logic", To: "s", Role: "code"})
			body(&b, "s")["input"] = map[string]any{}
		}
	}
	if field == "context" {
		body(&b, host)[field] = []any{map[string]any{"key": "c", "value": bind(source, "text"), "required": false}}
	} else {
		body(&b, host)[field] = value
	}
	return b, true
}

func TestBindingSourceLegalityMatchesTheLoader(t *testing.T) {
	t.Parallel()
	catalogue := workflow.NewCatalogue()
	fields := []string{"input", "output", "context", "exports"}
	checked, legal, illegal := 0, 0, 0
	for _, source := range catalogue.BindingSources["2"] {
		for _, field := range source.Fields {
			if !slices.Contains(fields, field) {
				t.Fatalf("%s lists the unknown field %s", source.Source, field)
			}
		}
		for _, field := range fields {
			for _, where := range []placement{{false, false}, {false, true}, {true, false}, {true, true}} {
				if _, ok := placed(field, "argument", where); !ok {
					continue
				}
				if err := accepted(mustPlace(t, field, "argument", where)); err != nil {
					t.Fatalf("scenario broken: argument in %s %+v is refused: %v", field, where, err)
				}
				want := slices.Contains(source.Fields, field) && (!source.HandlerOnly || where.handler) && (!source.ScriptedOnly || where.scripted)
				err := accepted(mustPlace(t, field, source.Source, where))
				if (err == nil) != want {
					t.Errorf("%s in %s %+v: catalogue says legal=%v, loader said %v", source.Source, field, where, want, err)
				}
				checked++
				if want {
					legal++
				} else {
					illegal++
				}
			}
		}
	}
	if checked < 60 || legal == 0 || illegal == 0 {
		t.Fatalf("scenario broken: %d placements, %d legal, %d illegal", checked, legal, illegal)
	}
	v1 := func(field, source string) process.Blueprint {
		kind := map[string]string{"input": "action", "output": "return", "context": "judgement"}[field]
		b := baseBlueprint(1, kind)
		if field == "context" {
			body(&b, "s")[field] = []any{map[string]any{"key": "c", "value": bind(source, ""), "required": false}}
		} else {
			body(&b, "s")[field] = map[string]any{"reply": bind(source, "")}
		}
		return b
	}
	for _, source := range catalogue.BindingSources["1"] {
		for _, field := range []string{"input", "output", "context"} {
			if err := accepted(v1(field, source.Source)); (err == nil) != slices.Contains(source.Fields, field) {
				t.Errorf("v1 %s in %s: fields %v, loader said %v", source.Source, field, source.Fields, err)
			}
		}
	}
}

func mustPlace(t *testing.T, field, source string, where placement) process.Blueprint {
	t.Helper()
	b, ok := placed(field, source, where)
	if !ok {
		t.Fatalf("no host for %s %+v", field, where)
	}
	return b
}

func jsonFieldNames(t reflect.Type) []string {
	names := []string{}
	for i := range t.NumField() {
		if name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ","); name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func TestFieldShapesCoverExactlyTheFieldsTheLoaderReads(t *testing.T) {
	t.Parallel()
	shapes := workflow.NewCatalogue().FieldShapes
	closed := []string{"locked", "step-kind", "binding-value", "binding-map", "context-list", "model-name", "thinking", "number", "retry-policy", "text", "json-schema", "builtin-name", "memory-target", "graph-write-target", "graph-read-target", "member-reference"}
	names := func(rows []workflow.FieldShape) []string {
		out := []string{}
		for _, row := range rows {
			if !slices.Contains(closed, row.Shape) || strings.TrimSpace(row.Description) == "" {
				t.Errorf("%s has shape %q and description %q", row.Field, row.Shape, row.Description)
			}
			out = append(out, row.Field)
		}
		slices.Sort(out)
		return out
	}
	versionOne := map[string][]string{"step": {"prompt", "tool", "tools"}}
	for name, row := range map[string]struct {
		listed []string
		engine reflect.Type
	}{
		"step": {names(shapes.Step), reflect.TypeFor[process.Step]()},
		"tool": {names(shapes.Tool), reflect.TypeFor[process.Tool]()},
	} {
		want := slices.DeleteFunc(jsonFieldNames(row.engine), func(field string) bool { return slices.Contains(versionOne[name], field) })
		if !slices.Equal(row.listed, want) {
			t.Errorf("%s fields listed %v, the loader reads %v besides the version 1 fields %v", name, row.listed, want, versionOne[name])
		}
		if len(slices.Compact(slices.Clone(row.listed))) != len(row.listed) {
			t.Errorf("a %s field is listed twice: %v", name, row.listed)
		}
	}
	for _, kind := range workflow.NewCatalogue().StepKinds["2"] {
		for _, field := range versionOne["step"] {
			if !slices.Contains(kind.Forbidden, field) {
				t.Errorf("version 2 %s step does not forbid the version 1 field %s", kind.Kind, field)
			}
		}
	}
}

type shapeProbe struct {
	field, shape, host string
	ok, bad            []any
}

func toolBlueprint() process.Blueprint {
	b := baseBlueprint(2, "action")
	b.Nodes[0].Body = map[string]any{"version": 2, "name": "pick", "description": "d", "schema": process.Schema{Type: "object", AdditionalProperties: true}, "builtin": "select"}
	return b
}

func TestFieldShapesMatchWhatTheLoaderAccepts(t *testing.T) {
	t.Parallel()
	steps := []shapeProbe{
		{"version", "locked", "judgement", nil, []any{1}},
		{"key", "locked", "judgement", []any{"other"}, []any{"a b"}},
		{"kind", "step-kind", "judgement", nil, []any{"nonsense"}},
		{"input", "binding-value", "action", []any{bind("argument", "text"), map[string]any{"a": bind("argument", "text")}}, nil},
		{"output", "binding-map", "return", []any{map[string]any{"reply": "x"}}, nil},
		{"exports", "binding-map", "action", []any{map[string]any{"a": bind("result", "")}}, []any{"text"}},
		{"context", "context-list", "judgement", []any{[]any{map[string]any{"key": "c", "value": "x", "required": true}}}, []any{map[string]any{"key": "c"}}},
		{"model", "model-name", "judgement", []any{"fixture-model"}, []any{3}},
		{"thinking", "thinking", "judgement", []any{true, false, "medium"}, []any{3, []any{}}},
		{"temperature", "number", "judgement", []any{0, 0.3, 5}, []any{-0.1, "hot"}},
		{"frequencyPenalty", "number", "judgement", []any{0, -2, 2.5}, []any{"hot", true}},
		{"noAnswerRetry", "retry-policy", "judgement", []any{map[string]any{"attempts": 1, "thinking": "medium"}}, []any{map[string]any{"attempts": 1}, "retry"}},
		{"maxOutputTokens", "number", "judgement", []any{1, 3000, 10000000}, []any{0, -1, 1.5, "3000", true}},
	}
	tools := []shapeProbe{
		{"version", "locked", "", nil, []any{1}},
		{"name", "text", "", []any{"other"}, []any{"a b"}},
		{"description", "text", "", []any{"another"}, []any{"  "}},
		{"schema", "json-schema", "", []any{process.Schema{Type: "object", AdditionalProperties: true}}, []any{"text", process.Schema{Type: "string"}}},
		{"builtin", "builtin-name", "", []any{"recall", "select"}, []any{"not_a_builtin", ""}},
	}
	shapes := workflow.NewCatalogue().FieldShapes
	check := func(scope string, rows []workflow.FieldShape, probes []shapeProbe, build func(shapeProbe, any) process.Blueprint) {
		covered := []string{}
		for _, probe := range probes {
			covered = append(covered, probe.field)
			if !slices.ContainsFunc(rows, func(r workflow.FieldShape) bool { return r.Field == probe.field && r.Shape == probe.shape }) {
				t.Errorf("%s field %s is not listed with the shape %s the loader's behaviour shows", scope, probe.field, probe.shape)
			}
			base := build(probe, nil)
			if err := accepted(base); err != nil {
				t.Fatalf("scenario broken: the base %s %s is refused: %v", scope, probe.field, err)
			}
			for _, value := range probe.ok {
				if err := accepted(build(probe, value)); err != nil {
					t.Errorf("%s %s: %v is a %s but the loader refuses it: %v", scope, probe.field, value, probe.shape, err)
				}
			}
			for _, value := range probe.bad {
				if accepted(build(probe, value)) == nil {
					t.Errorf("%s %s: %v is not a %s but the loader accepts it", scope, probe.field, value, probe.shape)
				}
			}
		}
		listed := []string{}
		for _, row := range rows {
			listed = append(listed, row.Field)
		}
		if !slices.Equal(listed, covered) {
			t.Errorf("%s rows %v, probed %v", scope, listed, covered)
		}
	}
	check("step", shapes.Step, steps, func(p shapeProbe, value any) process.Blueprint {
		b := baseBlueprint(2, p.host)
		if value != nil {
			body(&b, "s")[p.field] = value
		}
		return b
	})
	isMemory := func(r workflow.FieldShape) bool { return r.Field == "memory" }
	check("tool", slices.DeleteFunc(slices.Clone(shapes.Tool), func(r workflow.FieldShape) bool {
		return isMemory(r) || r.Field == "graphWrite" || r.Field == "graphRead" || r.Field == "code"
	}), tools, func(p shapeProbe, value any) process.Blueprint {
		b := toolBlueprint()
		if value != nil {
			b.Nodes[0].Body.(map[string]any)[p.field] = value
		}
		return b
	})
	memoryRows := slices.DeleteFunc(slices.Clone(shapes.Tool), func(r workflow.FieldShape) bool { return !isMemory(r) })
	var memorize process.BuiltinTool
	for _, builtin := range workflow.NewCatalogue().BuiltinTools {
		if builtin.Name == "memorize" {
			memorize = builtin
		}
	}
	if err := accepted(builtinBlueprint(2, memorize)); err != nil {
		t.Fatalf("scenario broken: a memorize tool with a memory target is refused: %v", err)
	}
	if len(memoryRows) != 1 || memoryRows[0].Shape != "memory-target" {
		t.Errorf("the memory rows are %+v, want one memory-target row", memoryRows)
	}
	codeRows := slices.DeleteFunc(slices.Clone(shapes.Tool), func(r workflow.FieldShape) bool { return r.Field != "code" })
	if len(codeRows) != 1 || codeRows[0].Shape != "member-reference" {
		t.Errorf("the code rows are %+v, want one member-reference row", codeRows)
	}
	if err := accepted(codeToolBlueprint()); err != nil {
		t.Fatalf("scenario broken: a code tool naming a tool source member is refused: %v", err)
	}
	wrongMember := codeToolBlueprint()
	nodeOf(&wrongMember, "source").Type = "process-step-code"
	if accepted(wrongMember) == nil {
		t.Error("a code reference to a member that is not a process-tool-code was accepted")
	}
	plain := builtinBlueprint(2, process.BuiltinTool{Name: "select"})
	plain.Nodes[0].Body.(map[string]any)["memory"] = map[string]any{"root": ref("pick"), "anchor": ref("pick"), "type": "fixture"}
	if accepted(plain) == nil {
		t.Error("a memory target on a tool that does not memorize was accepted")
	}
}

func TestNoListInTheCatalogueMarshalsAsNull(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(workflow.NewCatalogue())
	if err != nil {
		t.Fatal(err)
	}
	var wire any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	visited := 0
	var walk func(path string, v any)
	walk = func(path string, v any) {
		visited++
		switch x := v.(type) {
		case nil:
			t.Errorf("%s is null", path)
		case map[string]any:
			for key, value := range x {
				walk(path+"."+key, value)
			}
		case []any:
			for i, value := range x {
				walk(fmt.Sprintf("%s[%d]", path, i), value)
			}
		}
	}
	walk("catalogue", wire)
	if visited < 200 {
		t.Fatalf("scenario broken: only %d values were visited", visited)
	}
}

func TestLintMessagesOfReferenceFindingsStayAsTheyWere(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		edit    func(*process.Blueprint)
		message string
	}{
		{"unknown role", func(b *process.Blueprint) { edgeOf(b, "pick", "s").Role = "memory" }, "a reference role is prompt, tool, code or userPrompt"},
		{"wrong member", func(b *process.Blueprint) { edgeOf(b, "pick", "s").Role = "code" }, "a code reference comes from a process-step-code node"},
		{"wrong target", func(b *process.Blueprint) { edgeOf(b, "pick", "s").Role = "tool"; body(b, "s")["kind"] = "return" }, "a tool reference cannot enter a return step"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := baseBlueprint(2, "action")
			c.edit(&b)
			found := []string{}
			for _, finding := range validate(b).Lint {
				if finding.Code == "invalid_reference_role" {
					found = append(found, finding.Symbol+": "+finding.Message)
				}
			}
			if want := "pick: " + c.message; !slices.Equal(found, []string{want}) {
				t.Errorf("findings %v, want [%s]", found, want)
			}
		})
	}
}

func TestCatalogueAddsFactsWithoutChangingTheExistingOnes(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(workflow.NewCatalogue())
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"versions", "stepKinds", "builtinTools", "declarationTypes", "bindingSources", "edgeKinds", "limits", "memberTypes", "dataMembers", "referenceRules", "transitionRules", "fieldShapes"} {
		if _, ok := wire[key]; !ok {
			t.Errorf("the catalogue has no %s", key)
		}
	}
	var sources map[string][]map[string]any
	if err := json.Unmarshal(wire["bindingSources"], &sources); err != nil {
		t.Fatal(err)
	}
	if sources["2"][3]["source"] != "result" || sources["2"][3]["where"] != "step exports only" {
		t.Errorf("a binding source changed: %v", sources["2"][3])
	}
	var edges []workflow.EdgeKind
	if err := json.Unmarshal(wire["edgeKinds"], &edges); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(edges[1].Roles, []string{"prompt", "tool", "code", "userPrompt"}) {
		t.Errorf("the reference roles changed: %v", edges[1].Roles)
	}
}

func TestEveryBindingSourceInEveryVersionHasAMeaning(t *testing.T) {
	t.Parallel()
	catalogue := workflow.NewCatalogue()
	if len(catalogue.BindingSources) != len(catalogue.Versions) {
		t.Fatalf("binding sources cover %d versions, want %d", len(catalogue.BindingSources), len(catalogue.Versions))
	}
	for version, sources := range catalogue.BindingSources {
		if len(sources) == 0 {
			t.Errorf("version %s has no binding sources", version)
		}
		for _, source := range sources {
			if strings.TrimSpace(source.Meaning) == "" {
				t.Errorf("version %s source %s has no meaning", version, source.Source)
			}
		}
	}
}

func TestTheTransportMeaningNamesTheStepThatRanJustBefore(t *testing.T) {
	t.Parallel()
	for _, source := range workflow.NewCatalogue().BindingSources["2"] {
		if source.Source == "transport" {
			if !strings.Contains(source.Meaning, "the step that ran just before this one") {
				t.Errorf("transport meaning is %q", source.Meaning)
			}
			return
		}
	}
	t.Fatal("version 2 has no transport source")
}

func TestTheEncodedCatalogueCarriesAMeaningForEveryBindingSource(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(workflow.NewCatalogue())
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		BindingSources map[string][]map[string]any `json:"bindingSources"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.BindingSources["2"]) == 0 {
		t.Fatal("the wire carries no version 2 binding sources")
	}
	for version, sources := range wire.BindingSources {
		for _, source := range sources {
			if meaning, _ := source["meaning"].(string); strings.TrimSpace(meaning) == "" {
				t.Errorf("version %s source %v has no meaning on the wire", version, source["source"])
			}
		}
	}
}
