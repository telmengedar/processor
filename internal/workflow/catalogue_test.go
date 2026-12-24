package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

type sink struct{ next int64 }

func (s *sink) CreateProcessNode(context.Context, string, string) (int64, error) {
	s.next++
	return s.next, nil
}
func (s *sink) SetProcessContent(context.Context, int64, string) error     { return nil }
func (s *sink) SetProcessTextContent(context.Context, int64, string) error { return nil }
func (s *sink) LinkProcessNodes(context.Context, process.Edge) error       { return nil }

func accepted(b process.Blueprint) error {
	_, err := process.Import(context.Background(), &sink{}, b)
	return err
}

func ref(symbol string) map[string]any { return map[string]any{"nodeRef": symbol} }

func bind(source, path string) map[string]any {
	return map[string]any{"source": source, "path": path}
}

func step(version int, key, kind string, fields map[string]any) process.DraftNode {
	body := map[string]any{"version": version, "key": key, "kind": kind}
	for name, value := range fields {
		body[name] = value
	}
	return process.DraftNode{Symbol: key, Type: "process-step", Name: key, Body: body}
}

func finish(version int) process.DraftNode {
	return step(version, "done", "return", map[string]any{"output": map[string]any{"reply": "x"}})
}

func selectTool(version int) process.DraftNode {
	return process.DraftNode{Symbol: "pick", Type: "process-tool", Name: "pick", Body: process.Tool{Version: version, Name: "pick", Description: "Select supplied data.", Schema: process.Schema{Type: "object", AdditionalProperties: true}, Builtin: "select"}}
}

func baseBlueprint(version int, kind string) process.Blueprint {
	b := process.Blueprint{Version: version, Name: "Catalogue fixture", Entry: "s", Inputs: map[string]process.Declaration{"text": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}}
	b.Nodes = []process.DraftNode{selectTool(version)}
	next := []process.DraftEdge{{From: "s", To: "done", Default: true}}
	switch {
	case kind == "return":
		b.Nodes = append(b.Nodes, step(version, "s", "return", map[string]any{"output": map[string]any{"reply": "x"}}))
		return b
	case version == 1 && kind == "action":
		b.Nodes = append(b.Nodes, step(1, "s", "action", map[string]any{"tool": ref("pick")}))
	case version == 1 && kind == "judgement":
		b.Nodes = append(b.Nodes, step(1, "s", "judgement", map[string]any{"prompt": "Decide."}))
	case kind == "code":
		b.Nodes = append(b.Nodes, step(2, "s", "code", map[string]any{"input": map[string]any{}}), process.DraftNode{Symbol: "logic", Type: "process-step-code", Name: "logic", Body: "def execute(context): return {'mode':'result','value':None}"})
		next = append(next, process.DraftEdge{From: "logic", To: "s", Role: "code"})
	case kind == "action":
		b.Nodes = append(b.Nodes, step(2, "s", "action", nil))
		next = append(next, process.DraftEdge{From: "pick", To: "s", Role: "tool"})
	case kind == "judgement":
		b.Nodes = append(b.Nodes, step(2, "s", "judgement", nil), process.DraftNode{Symbol: "template", Type: "process-prompt-template", Name: "template", Body: "Decide."})
		next = append(next, process.DraftEdge{From: "template", To: "s", Role: "prompt"})
	}
	b.Nodes = append(b.Nodes, finish(version))
	b.Edges = next
	return b
}

func codeToolBlueprint() process.Blueprint {
	b := baseBlueprint(2, "action")
	b.Nodes[0].Body = map[string]any{"version": 2, "name": "pick", "description": "d", "schema": process.Schema{Type: "object", AdditionalProperties: true}, "code": ref("source")}
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "source", Type: "process-tool-code", Name: "source", Body: "def run(args): return 1"})
	return b
}

func body(b *process.Blueprint, symbol string) map[string]any {
	for i := range b.Nodes {
		if b.Nodes[i].Symbol == symbol {
			return b.Nodes[i].Body.(map[string]any)
		}
	}
	panic(symbol)
}

func TestStepKindFieldRulesMatchTheLoader(t *testing.T) {
	t.Parallel()
	samples := map[string]any{
		"tool": ref("pick"), "tools": []any{ref("pick")}, "prompt": "p", "output": map[string]any{"reply": "x"}, "input": map[string]any{},
		"context": []any{map[string]any{"key": "c", "value": "x", "required": false}}, "exports": map[string]any{"x": "y"},
		"model": "fixture-model", "thinking": completion.NamedThinking("medium"), "temperature": 0.3, "frequencyPenalty": 0.3, "noAnswerRetry": map[string]any{"attempts": 1, "thinking": "medium"}, "maxOutputTokens": 100,
	}
	catalogue := workflow.NewCatalogue()
	for _, version := range []int{1, 2} {
		kinds := catalogue.StepKinds[fmt.Sprint(version)]
		listed := []string{}
		for _, kind := range kinds {
			listed = append(listed, kind.Kind)
			t.Run(fmt.Sprintf("v%d/%s", version, kind.Kind), func(t *testing.T) {
				if err := accepted(baseBlueprint(version, kind.Kind)); err != nil {
					t.Fatalf("scenario broken: base step is refused: %v", err)
				}
				for _, field := range kind.Forbidden {
					b := baseBlueprint(version, kind.Kind)
					body(&b, "s")[field] = samples[field]
					if accepted(b) == nil {
						t.Errorf("%s is listed as forbidden but the loader accepts it", field)
					}
				}
				for field := range samples {
					if slices.Contains(kind.Forbidden, field) || slices.Contains(kind.Required, field) {
						continue
					}
					b := baseBlueprint(version, kind.Kind)
					body(&b, "s")[field] = samples[field]
					if err := accepted(b); err != nil {
						t.Errorf("%s is not listed as forbidden but the loader refuses it: %v", field, err)
					}
				}
				for _, field := range kind.Required {
					b := baseBlueprint(version, kind.Kind)
					delete(body(&b, "s"), field)
					if accepted(b) == nil {
						t.Errorf("%s is listed as required but the loader accepts its absence", field)
					}
				}
				present := 0
				for field := range samples {
					b := baseBlueprint(version, kind.Kind)
					if _, has := body(&b, "s")[field]; !has {
						continue
					}
					present++
					delete(body(&b, "s"), field)
					if accepted(b) != nil && !slices.Contains(kind.Required, field) {
						t.Errorf("%s is not listed as required but the loader refuses a minimal step without it", field)
					}
				}
				if present != len(kind.Required) {
					t.Errorf("the minimal step carries %d of the table's fields, the table requires %d", present, len(kind.Required))
				}
			})
		}
		want := []string{"action", "judgement", "return"}
		if version == 2 {
			want = []string{"code", "action", "judgement", "return"}
		}
		if !slices.Equal(listed, want) {
			t.Errorf("version %d kinds %v, tested %v", version, listed, want)
		}
	}
}

func builtinBlueprint(version int, builtin process.BuiltinTool) process.Blueprint {
	b := baseBlueprint(version, "action")
	schema := process.Schema{Type: "object", AdditionalProperties: true}
	if builtin.Schema != nil {
		schema = *builtin.Schema
	}
	tool := map[string]any{"version": version, "name": "pick", "description": "d", "schema": schema, "builtin": builtin.Name}
	if builtin.Name == "graphList" && version == 2 {
		tool["graphRead"] = map[string]any{"root": ref("root"), "maxNodes": 1000}
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "root", Type: "knowledge", Name: "root", Body: "r"})
	}
	if builtin.Name == "graphApply" && version == 2 {
		tool["graphWrite"] = map[string]any{"root": ref("root"), "types": []string{"fixture"}}
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "root", Type: "knowledge", Name: "root", Body: "r"})
	}
	if builtin.Name == "memorize" && version == 2 {
		tool["memory"] = map[string]any{"root": ref("root"), "anchor": ref("anchor"), "type": "fixture"}
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "root", Type: "knowledge", Name: "root", Body: "r"}, process.DraftNode{Symbol: "anchor", Type: "knowledge", Name: "anchor", Body: "a"})
	}
	b.Nodes[0].Body = tool
	if version == 1 {
		body(&b, "s")["tool"] = ref("pick")
	}
	return b
}

func TestBuiltinToolVersionsMatchTheLoader(t *testing.T) {
	t.Parallel()
	for _, builtin := range workflow.NewCatalogue().BuiltinTools {
		for _, version := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/v%d", builtin.Name, version), func(t *testing.T) {
				want := slices.Contains(builtin.Versions, version)
				if err := accepted(builtinBlueprint(version, builtin)); (err == nil) != want {
					t.Fatalf("catalogue says accepted=%v, loader said %v", want, err)
				}
			})
		}
	}
	b := baseBlueprint(2, "action")
	b.Nodes[0].Body = map[string]any{"version": 2, "name": "pick", "description": "d", "schema": process.Schema{Type: "object", AdditionalProperties: true}, "builtin": "not_a_builtin"}
	if accepted(b) == nil {
		t.Fatal("an unlisted builtin was accepted")
	}
}

type countingGraph struct {
	*memGraph
	writes int
}

func (g *countingGraph) Memorize(context.Context, process.MemoryRequest) (process.MemoryResult, error) {
	g.writes++
	return process.MemoryResult{}, errors.New("not stored")
}

type unusedModel struct{}

func (unusedModel) Complete(context.Context, completion.Request) (completion.Result, error) {
	return completion.Result{}, errors.New("no model call expected")
}

func TestBuiltinFlagsMatchWhatTheEngineDoes(t *testing.T) {
	t.Parallel()
	for _, builtin := range workflow.NewCatalogue().BuiltinTools {
		t.Run(builtin.Name, func(t *testing.T) {
			g := &countingGraph{memGraph: newMemGraph()}
			b := builtinBlueprint(2, builtin)
			body(&b, "s")["input"] = map[string]any{"text": bind("argument", "text")}
			if builtin.Name == "graphApply" {
				body(&b, "s")["input"] = map[string]any{"plan": map[string]any{}}
			}
			p, err := process.Import(context.Background(), g, b)
			if err != nil {
				t.Fatalf("scenario broken: %v", err)
			}
			response := (&process.Engine{Graph: g, Model: unusedModel{}}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"text": "hi"}})
			if len(response.Trace) == 0 && (response.Error == nil || response.Error.Code != "caller_unavailable") {
				t.Fatalf("scenario broken: the step never ran: %+v", response)
			}
			callerRefused := response.Error != nil && response.Error.Code == "caller_unavailable"
			scopeRefused := len(response.Trace) > 0 && response.Trace[0].Error != nil && response.Trace[0].Error.Code == "tool_not_allowed" && strings.Contains(response.Trace[0].Error.Message, "operator control privilege")
			if builtin.NeedsCaller != callerRefused {
				t.Errorf("needsCaller=%v but an ordinary run refused for the caller port: %v", builtin.NeedsCaller, callerRefused)
			}
			outbound := builtin.Name == "outbound_record"
			if builtin.OperatorOnly != (scopeRefused || outbound) {
				t.Errorf("operatorOnly=%v but an ordinary run refused for the operator scope: %v (%+v)", builtin.OperatorOnly, scopeRefused, response.Trace)
			}
			if builtin.Effectful != (g.writes > 0 || outbound) {
				t.Errorf("effectful=%v but the memory writer was reached %d times", builtin.Effectful, g.writes)
			}
		})
	}
}

func TestDeclarationTypesMatchTheLoader(t *testing.T) {
	t.Parallel()
	for _, kind := range workflow.NewCatalogue().DeclarationTypes {
		b := baseBlueprint(1, "return")
		b.Inputs = map[string]process.Declaration{"text": {Type: kind}}
		if kind == "nodeRef" {
			b.Inputs["text"] = process.Declaration{Type: kind, NodeType: "knowledge"}
		}
		if err := accepted(b); err != nil {
			t.Errorf("%s is listed but refused: %v", kind, err)
		}
	}
	b := baseBlueprint(1, "return")
	b.Inputs = map[string]process.Declaration{"text": {Type: "not_a_type"}}
	if accepted(b) == nil {
		t.Fatal("an unlisted declaration type was accepted")
	}
}

func TestBindingSourcesMatchTheLoader(t *testing.T) {
	t.Parallel()
	catalogue := workflow.NewCatalogue()
	tested := map[string]map[string]bool{"1": {}, "2": {}}
	v1 := func(source string) process.Blueprint {
		b := baseBlueprint(1, "return")
		body(&b, "s")["output"] = map[string]any{"reply": bind(source, "")}
		return b
	}
	for _, row := range []struct {
		source string
		legal  bool
	}{{"input", true}, {"state", true}, {"argument", false}} {
		tested["1"][row.source] = row.legal
		if err := accepted(v1(row.source)); (err == nil) != row.legal {
			t.Errorf("v1 %s: want legal=%v, got %v", row.source, row.legal, err)
		}
	}
	position := func(kind, field, source string) process.Blueprint {
		b := baseBlueprint(2, kind)
		body(&b, "s")[field] = map[string]any{"reply": bind(source, "text")}
		return b
	}
	for _, row := range []struct {
		kind, field, source string
		legal               bool
	}{
		{"return", "output", "argument", true}, {"return", "output", "transport", true}, {"return", "output", "receipt", true},
		{"return", "output", "result", false}, {"return", "output", "local", false}, {"return", "output", "exception", false},
		{"action", "exports", "result", true}, {"action", "exports", "local", false},
		{"code", "exports", "local", true}, {"code", "exports", "result", true}, {"code", "exports", "exception", false},
	} {
		if row.legal {
			tested["2"][row.source] = true
		}
		if err := accepted(position(row.kind, row.field, row.source)); (err == nil) != row.legal {
			t.Errorf("v2 %s %s %s: want legal=%v, got %v", row.kind, row.field, row.source, row.legal, err)
		}
	}
	handler := blueprintFixture(t, "workflow-exception")
	if err := accepted(handler); err != nil {
		t.Fatalf("scenario broken: the exception handler example is refused: %v", err)
	}
	tested["2"]["exception"] = true
	for version, sources := range catalogue.BindingSources {
		for _, source := range sources {
			if legal, ok := tested[version][source.Source]; !ok || !legal {
				t.Errorf("version %s lists %s without a test showing the loader accepts it", version, source.Source)
			}
		}
		if len(sources) != countLegal(tested[version]) {
			t.Errorf("version %s lists %d sources, tests show %d legal", version, len(sources), countLegal(tested[version]))
		}
	}
}

func countLegal(rows map[string]bool) int {
	n := 0
	for _, legal := range rows {
		if legal {
			n++
		}
	}
	return n
}

func TestReferenceRolesAndVersionsMatchTheLoader(t *testing.T) {
	t.Parallel()
	var reference workflow.EdgeKind
	for _, kind := range workflow.NewCatalogue().EdgeKinds {
		if kind.Kind == "process-reference" {
			reference = kind
		}
	}
	for role, kind := range map[string]string{"prompt": "judgement", "tool": "action", "code": "code"} {
		if !slices.Contains(reference.Roles, role) || accepted(baseBlueprint(2, kind)) != nil {
			t.Errorf("role %s is not listed or its fixture is refused", role)
		}
	}
	if len(reference.Roles) != 4 || !slices.Equal(reference.Versions, []int{2}) {
		t.Fatalf("catalogue lists roles %v for versions %v", reference.Roles, reference.Versions)
	}
	bogus := baseBlueprint(2, "action")
	bogus.Edges[1].Role = "not_a_role"
	v1 := baseBlueprint(1, "action")
	v1.Edges = append(v1.Edges, process.DraftEdge{From: "pick", To: "s", Role: "tool"})
	if accepted(bogus) == nil || accepted(v1) == nil {
		t.Fatal("an unlisted role or a v1 reference was accepted")
	}
}

func TestDefaultsMatchTheLoaderAndAreNotCeilings(t *testing.T) {
	t.Parallel()
	defaults := workflow.NewCatalogue().Defaults
	chain := func(count int) process.Blueprint {
		b := baseBlueprint(1, "return")
		b.Nodes, b.Entry = nil, "s0"
		for i := range count - 1 {
			b.Nodes = append(b.Nodes, step(1, fmt.Sprintf("s%d", i), "judgement", map[string]any{"prompt": "p"}))
			b.Edges = append(b.Edges, process.DraftEdge{From: fmt.Sprintf("s%d", i), To: fmt.Sprintf("s%d", i+1), Default: true})
		}
		b.Nodes = append(b.Nodes, step(1, fmt.Sprintf("s%d", count-1), "return", map[string]any{"output": map[string]any{"reply": "x"}}))
		return b
	}
	if err := accepted(chain(300)); err != nil {
		t.Fatalf("a 300-member chain is refused: %v", err)
	}
	budgets := func(n int) process.Blueprint {
		b := baseBlueprint(2, "return")
		b.MaxVisits, b.MaxJudgements, b.MaxDispatches = n, n, n
		return b
	}
	for _, n := range []int{1, defaults.MaxVisits, defaults.MaxVisits + 1, 1 << 20} {
		if err := accepted(budgets(n)); err != nil {
			t.Fatalf("budgets of %d are refused: %v", n, err)
		}
	}
	if accepted(budgets(-1)) == nil {
		t.Fatal("negative budgets were accepted")
	}
	if defaults.MaxVisits != process.DefaultMaxVisits || defaults.MaxJudgements != process.DefaultMaxJudgements || defaults.MaxDispatches != process.DefaultMaxDispatches {
		t.Fatalf("the catalogue defaults %+v differ from the engine's", defaults)
	}
}

func loaderBuiltinNames(t *testing.T) []string {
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
		if !ok || tag.Sel.Name != "Builtin" {
			return true
		}
		for _, clause := range sw.Body.List {
			for _, expr := range clause.(*ast.CaseClause).List {
				if literal, ok := expr.(*ast.BasicLit); ok {
					if name, err := strconv.Unquote(literal.Value); err == nil && name != "" {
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

func TestBuiltinCatalogueIsCompleteAgainstTheLoader(t *testing.T) {
	t.Parallel()
	listed := []string{}
	for _, builtin := range workflow.NewCatalogue().BuiltinTools {
		listed = append(listed, builtin.Name)
	}
	slices.Sort(listed)
	loader := loaderBuiltinNames(t)
	if len(loader) < 10 || !slices.Equal(listed, loader) {
		t.Fatalf("catalogue lists %v, the loader admits %v", listed, loader)
	}
}

func TestEveryEngineLimitConstantIsInTheCatalogue(t *testing.T) {
	t.Parallel()
	file, err := parser.ParseFile(token.NewFileSet(), "../process/types.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	declared := []string{}
	for _, decl := range file.Decls {
		if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.CONST {
			for _, spec := range gen.Specs {
				for _, name := range spec.(*ast.ValueSpec).Names {
					if strings.HasPrefix(name.Name, "Max") || strings.HasPrefix(name.Name, "Default") {
						declared = append(declared, name.Name)
					}
				}
			}
		}
	}
	slices.Sort(declared)
	catalogue := workflow.NewCatalogue()
	values := map[string]int{}
	for _, part := range []any{catalogue.Limits, catalogue.Defaults} {
		raw, err := json.Marshal(part)
		if err != nil {
			t.Fatal(err)
		}
		var read map[string]int
		if err := json.Unmarshal(raw, &read); err != nil {
			t.Fatal(err)
		}
		for key, value := range read {
			values[key] = value
		}
	}
	covered := map[string]struct {
		key   string
		value int
	}{
		"MaxDefinitionBytes":   {"definitionBytes", process.MaxDefinitionBytes},
		"DefaultMaxVisits":     {"maxVisits", process.DefaultMaxVisits},
		"DefaultMaxJudgements": {"maxJudgements", process.DefaultMaxJudgements},
		"DefaultMaxDispatches": {"maxDispatches", process.DefaultMaxDispatches},
		"MaxContextBytes":      {"contextBytes", process.MaxContextBytes},
	}
	names := []string{}
	for name, row := range covered {
		names = append(names, name)
		if values[row.key] != row.value {
			t.Errorf("%s is %d but the catalogue reports %s as %d", name, row.value, row.key, values[row.key])
		}
	}
	slices.Sort(names)
	if !slices.Equal(declared, names) {
		t.Fatalf("the engine declares %v, the catalogue test covers %v", declared, names)
	}
}

func (g *countingGraph) ApplyGraph(context.Context, process.GraphWriteScope, process.GraphPlan) process.GraphApplyReport {
	g.writes++
	return process.GraphApplyReport{Status: "FAILED"}
}
