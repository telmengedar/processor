package workflow_test

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func shippedV2(t *testing.T) map[string]process.Blueprint {
	t.Helper()
	thinking := completion.NamedThinking("medium")
	gangolf, err := process.GangolfV2("knowledge")
	if err != nil {
		t.Fatal(err)
	}
	return map[string]process.Blueprint{
		"gangolf-chat-v2":    gangolf,
		"workflow-retry":     process.WorkflowRetryExample(),
		"workflow-exception": process.WorkflowExceptionExample(),
		"operator":           process.OperatorBlueprint(thinking),
		"operator-ask":       process.OperatorBlueprintV3(thinking),
		"operator-grounded":  process.OperatorBlueprintGrounded(thinking),
		"generator":          process.GeneratorBlueprint(thinking),
		"generator-ask":      process.GeneratorBlueprintV3(thinking),
		"generator-grounded": process.GeneratorBlueprintGrounded(thinking),
	}
}

func clone(t *testing.T, b process.Blueprint) process.Blueprint {
	t.Helper()
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var out process.Blueprint
	if err := d.Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func nodeOf(b *process.Blueprint, symbol string) *process.DraftNode {
	for i := range b.Nodes {
		if b.Nodes[i].Symbol == symbol {
			return &b.Nodes[i]
		}
	}
	panic(symbol)
}

func edgeOf(b *process.Blueprint, from, to string) *process.DraftEdge {
	for i := range b.Edges {
		if b.Edges[i].From == from && b.Edges[i].To == to {
			return &b.Edges[i]
		}
	}
	panic(from + to)
}

func validate(b process.Blueprint) workflow.Validation {
	return workflow.Validate(context.Background(), b)
}

func TestEveryShippedVersionTwoBlueprintIsValidAndDrawsNoLint(t *testing.T) {
	t.Parallel()
	for name, b := range shippedV2(t) {
		if err := accepted(b); err != nil {
			t.Fatalf("%s: scenario broken, the staged import refuses it: %v", name, err)
		}
		got := validate(b)
		if !got.Valid || got.Error != nil || len(got.Lint) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

type mutation struct {
	name   string
	base   string
	apply  func(*process.Blueprint)
	lint   []workflow.Finding
	reject bool
}

func mutations() []mutation {
	return []mutation{
		{"missing entry", "operator", func(b *process.Blueprint) { b.Entry = "nowhere" }, []workflow.Finding{{Symbol: "nowhere", Code: "unknown_entry"}}, true},
		{"unknown exception", "workflow-exception", func(b *process.Blueprint) { b.Exception = "ghost" }, []workflow.Finding{{Symbol: "ghost", Code: "unknown_exception"}}, true},
		{"edge to nowhere", "operator", func(b *process.Blueprint) { b.Edges[0].To = "ghost" }, []workflow.Finding{{Symbol: "ghost", Code: "unknown_symbol"}}, true},
		{"self edge", "operator", func(b *process.Blueprint) {
			b.Edges = append(b.Edges, process.DraftEdge{From: "query", To: "query", Default: true})
		}, []workflow.Finding{{Symbol: "query", Code: "self_edge"}}, true},
		{"repeated pair", "operator", func(b *process.Blueprint) {
			b.Edges = append(b.Edges, process.DraftEdge{From: "query_dispatch", To: "query", Default: true})
		}, []workflow.Finding{{Symbol: "query_dispatch", Code: "repeated_edge_pair"}}, true},
		{"wrong reference role", "operator", func(b *process.Blueprint) { edgeOf(b, "query_prompt", "query").Role = "tool" }, []workflow.Finding{{Symbol: "query_prompt", Code: "invalid_reference_role"}}, true},
		{"unknown reference role", "operator", func(b *process.Blueprint) { edgeOf(b, "query_prompt", "query").Role = "memory" }, []workflow.Finding{{Symbol: "query_prompt", Code: "invalid_reference_role"}}, true},
		{"duplicate symbol", "operator", func(b *process.Blueprint) { b.Nodes = append(b.Nodes, *nodeOf(b, "finish")) }, []workflow.Finding{{Symbol: "finish", Code: "duplicate_symbol"}}, true},
		{"invalid symbol", "operator", func(b *process.Blueprint) { nodeOf(b, "control").Symbol = "bad symbol" }, []workflow.Finding{{Symbol: "bad symbol", Code: "invalid_symbol"}}, true},
		{"duplicate step key", "operator", func(b *process.Blueprint) { nodeOf(b, "finish").Body.(map[string]any)["key"] = "query" }, []workflow.Finding{{Symbol: "finish", Code: "duplicate_step_key"}}, true},
		{"forbidden field", "operator", func(b *process.Blueprint) { nodeOf(b, "query_dispatch").Body.(map[string]any)["prompt"] = "inline" }, []workflow.Finding{{Symbol: "query_dispatch", Code: "forbidden_field"}}, true},
		{"missing required field", "operator", func(b *process.Blueprint) { delete(nodeOf(b, "finish").Body.(map[string]any), "output") }, []workflow.Finding{{Symbol: "finish", Code: "missing_field"}}, true},
		{"unknown step kind", "operator", func(b *process.Blueprint) { nodeOf(b, "query").Body.(map[string]any)["kind"] = "teapot" }, []workflow.Finding{{Symbol: "query", Code: "unknown_step_kind"}}, true},
		{"bad placeholder", "operator", func(b *process.Blueprint) { nodeOf(b, "query_prompt").Body = "Broken {{ placeholder" }, nil, true},
		{"too many members", "operator", func(b *process.Blueprint) {
			for i := 0; i <= process.MaxMembers; i++ {
				b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "pad" + strconv.Itoa(i), Type: "knowledge", Name: "pad", Body: "x"})
			}
		}, nil, true},
		{"renamed process", "operator", func(b *process.Blueprint) { b.Name = "Renamed" }, nil, false},
		{"changed visit bound", "workflow-exception", func(b *process.Blueprint) { b.MaxVisits = 7 }, nil, false},
	}
}

func TestValidIsExactlyWhetherTheStagedImportSucceeds(t *testing.T) {
	t.Parallel()
	corpus := shippedV2(t)
	cases := make([]process.Blueprint, 0, len(corpus)+len(mutations()))
	for _, b := range corpus {
		cases = append(cases, clone(t, b))
	}
	for _, m := range mutations() {
		mutant := clone(t, corpus[m.base])
		m.apply(&mutant)
		if refused := accepted(mutant) != nil; refused != m.reject {
			t.Fatalf("%s: scenario broken, the staged import refuses it = %v, want %v", m.name, refused, m.reject)
		}
		cases = append(cases, mutant)
	}
	for i, b := range cases {
		want := accepted(b) == nil
		got := validate(b)
		if got.Valid != want || got.Valid != (got.Error == nil) {
			t.Errorf("case %d (%s): valid=%v error=%+v, the staged import succeeds=%v", i, b.Name, got.Valid, got.Error, want)
		}
		if !want && got.Error == nil {
			t.Errorf("case %d: invalid without an error", i)
		}
	}
}

func TestLintNamesTheSymbolEachStructuralMutationBreaks(t *testing.T) {
	t.Parallel()
	corpus := shippedV2(t)
	for _, m := range mutations() {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			mutant := clone(t, corpus[m.base])
			m.apply(&mutant)
			got := validate(mutant)
			for _, want := range m.lint {
				if !slices.ContainsFunc(got.Lint, func(f workflow.Finding) bool {
					return f.Symbol == want.Symbol && f.Code == want.Code && f.Message != ""
				}) {
					t.Errorf("lint %+v lacks %+v", got.Lint, want)
				}
			}
			if len(m.lint) == 0 && len(got.Lint) != 0 {
				t.Errorf("lint %+v on a mutation lint does not describe", got.Lint)
			}
			if len(m.lint) > 0 && got.Valid {
				t.Error("a lint finding did not accompany an invalid verdict")
			}
		})
	}
}

func TestLintCannotTurnAStagedFailureIntoValidNorAStagedSuccessIntoInvalid(t *testing.T) {
	t.Parallel()
	b := clone(t, shippedV2(t)["operator"])
	nodeOf(&b, "query_dispatch").Body.(map[string]any)["thinking"] = "medium"
	staged := accepted(b)
	got := validate(b)
	if got.Valid != (staged == nil) {
		t.Fatalf("valid=%v while the staged import says %v", got.Valid, staged)
	}
	if len(got.Lint) == 0 {
		t.Fatal("scenario broken: lint did not react to a thinking field on an action")
	}
	if staged != nil {
		var want *process.Error
		if !asProcessError(staged, &want) || got.Error == nil || got.Error.Code != want.Code || got.Error.Message != want.Message {
			t.Fatalf("error %+v is not the staged import's %v", got.Error, staged)
		}
	}
}

func asProcessError(err error, target **process.Error) bool {
	e, ok := err.(*process.Error)
	*target = e
	return ok
}

func TestVersionOneBlueprintsAreRefusedAsUnsupportedWhetherOrNotTheLoaderWouldTakeThem(t *testing.T) {
	t.Parallel()
	for name, b := range map[string]process.Blueprint{"gangolf-chat-v1": process.GangolfChat("knowledge"), "python": process.PythonExample()} {
		if err := accepted(b); err != nil {
			t.Fatalf("%s: scenario broken: %v", name, err)
		}
		got := validate(b)
		if got.Valid || got.Error == nil || got.Error.Code != workflow.UnsupportedVersion {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestWarningsFollowTheCatalogueFlagsAndNeverBlock(t *testing.T) {
	t.Parallel()
	flags := map[string]string{}
	for _, tool := range process.BuiltinTools() {
		b := builtinBlueprint(2, tool)
		got := validate(b)
		if !got.Valid {
			t.Fatalf("%s: scenario broken: %+v", tool.Name, got)
		}
		var codes []string
		for _, w := range got.Warnings {
			if w.Symbol != "pick" || w.Message == "" {
				t.Errorf("%s: warning %+v is not located at the tool", tool.Name, w)
			}
			codes = append(codes, w.Code)
		}
		var want []string
		if tool.NeedsCaller {
			want = append(want, "needs_caller")
		}
		if tool.OperatorOnly {
			want = append(want, "operator_only")
		}
		if tool.Effectful {
			want = append(want, "effectful")
		}
		if !slices.Equal(codes, want) {
			t.Errorf("%s: warnings %v, want %v", tool.Name, codes, want)
		}
		if tool.Effectful {
			effectful := got.Warnings[len(got.Warnings)-1]
			if !strings.Contains(effectful.Message, "under root anchored at anchor") {
				t.Errorf("%s: the effectful warning does not name the memory target: %q", tool.Name, effectful.Message)
			}
		}
		flags[tool.Name] = tool.Name
	}
	if len(flags) != len(process.BuiltinTools()) {
		t.Fatal("scenario broken: a builtin was not exercised")
	}
}

func TestANamedModelIsWarnedAboutAsUnverified(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "judgement")
	body(&b, "s")["model"] = "some-model"
	got := validate(b)
	if !slices.ContainsFunc(got.Warnings, func(f workflow.Finding) bool { return f.Symbol == "s" && f.Code == "model_unverified" }) {
		t.Fatalf("%+v", got)
	}
	if plain := validate(baseBlueprint(2, "judgement")); len(plain.Warnings) != 0 {
		t.Fatalf("a step naming no model drew %+v", plain.Warnings)
	}
}

func TestTheBlueprintCarriesNoWholeProcessInstructionOrDescription(t *testing.T) {
	t.Parallel()
	var fields []string
	kind := reflect.TypeFor[process.Blueprint]()
	for i := range kind.NumField() {
		fields = append(fields, kind.Field(i).Name)
	}
	slices.Sort(fields)
	want := []string{"Edges", "Entry", "Exception", "Inputs", "MaxVisits", "Name", "Nodes", "Outputs", "Version"}
	if !slices.Equal(fields, want) {
		t.Fatalf("the blueprint fields are %v, want exactly %v: process-level text belongs to the loop node, never to what execution reads", fields, want)
	}
}

func sourceFor(memberType string) process.DraftNode {
	node := process.DraftNode{Symbol: "src", Type: memberType, Name: "src"}
	switch memberType {
	case "process-tool":
		node.Body = selectTool(2).Body
	case "process-prompt-template":
		node.Body = "Decide."
	case "process-step-code":
		node.Body = "def execute(context): return {'mode':'result','value':None}"
	default:
		node.Body = "x"
	}
	return node
}

func TestLintFlagsAReferenceExactlyWhenTheStagedLoadRejectsItsRoleAndMemberType(t *testing.T) {
	t.Parallel()
	legit := map[string]process.DraftEdge{
		"action":    {From: "pick", To: "s", Role: "tool"},
		"judgement": {From: "template", To: "s", Role: "prompt"},
		"code":      {From: "logic", To: "s", Role: "code"},
	}
	extra := map[string]process.DraftNode{
		"action":    selectTool(2),
		"judgement": {Symbol: "template", Type: "process-prompt-template", Name: "template", Body: "Decide."},
		"code":      {Symbol: "logic", Type: "process-step-code", Name: "logic", Body: "def execute(context): return {'mode':'result','value':None}"},
	}
	flagged, accepting := 0, 0
	for _, kind := range []string{"code", "action", "judgement", "return"} {
		for _, role := range []string{"prompt", "tool", "code"} {
			for _, member := range []string{"process-tool", "process-prompt-template", "process-step-code", "knowledge", "process-step"} {
				b := baseBlueprint(2, kind)
				b.Edges = slices.DeleteFunc(b.Edges, func(e process.DraftEdge) bool { return e.Role != "" })
				if edge, has := legit[kind]; has && edge.Role != role {
					b.Edges = append(b.Edges, edge)
				} else {
					b.Nodes = slices.DeleteFunc(b.Nodes, func(n process.DraftNode) bool { return n.Symbol == extra[kind].Symbol && kind != "action" })
				}
				if role == "code" {
					body(&b, "s")["input"] = map[string]any{}
				}
				source := sourceFor(member)
				if member == "process-step" {
					source.Body = map[string]any{"version": 2, "key": "src", "kind": "return", "output": map[string]any{"reply": "x"}}
				}
				b.Nodes = append(b.Nodes, source)
				b.Edges = append(b.Edges, process.DraftEdge{From: "src", To: "s", Role: role})
				b = clone(t, b)
				rejected := accepted(b) != nil
				found := slices.ContainsFunc(validate(b).Lint, func(f workflow.Finding) bool { return f.Code == "invalid_reference_role" && f.Symbol == "src" })
				if found != rejected {
					t.Errorf("%s step, %s reference from %s: lint flags it = %v, the staged load rejects the definition = %v (%v)", kind, role, member, found, rejected, accepted(b))
				}
				if found {
					flagged++
				} else if !rejected {
					accepting++
				}
			}
		}
	}
	if flagged == 0 || accepting == 0 {
		t.Fatalf("scenario broken: %d flagged, %d accepted", flagged, accepting)
	}
}
