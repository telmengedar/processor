package workflow_test

import (
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func lintMessages(got workflow.Validation, symbol, code string) []string {
	var messages []string
	for _, finding := range got.Lint {
		if finding.Symbol == symbol && finding.Code == code {
			messages = append(messages, finding.Message)
		}
	}
	return messages
}

func TestValidateAgreesWithTheLoaderOnAStepBodyCarryingTwoSpellingsOfOneField(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		spell   func(done map[string]any)
		missing bool
		refused bool
	}{
		"output null then Output": {func(done map[string]any) { done["output"] = nil; done["Output"] = map[string]any{"reply": "x"} }, true, true},
		"output then Output null": {func(done map[string]any) { done["Output"] = nil }, false, false},
		"kind return then Kind":   {func(done map[string]any) { done["Kind"] = "action" }, false, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			b := baseBlueprint(2, "action")
			c.spell(body(&b, "done"))
			if refused := accepted(b) != nil; refused != c.refused {
				t.Fatalf("scenario broken: the loader refuses is %v, want %v", refused, c.refused)
			}
			for run := range 200 {
				got := validate(b)
				if has := slices.Contains(lintOn(got, "done"), "missing_field"); has != c.missing {
					t.Fatalf("run %d: lint %+v, want missing_field %v", run, got.Lint, c.missing)
				}
				if len(lintOn(got, "done")) != btoi(c.missing) {
					t.Fatalf("run %d: lint %+v, want no other finding on done", run, got.Lint)
				}
			}
		})
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestValidateFoldsFieldNamesTheWayTheDecoderDoes(t *testing.T) {
	t.Parallel()
	long := baseBlueprint(2, "action")
	body(&long, "done")["export\u017f"] = map[string]any{"x": "y"}
	if accepted(long) == nil {
		t.Fatal("scenario broken: the loader accepts exports on a return step")
	}
	if got := lintMessages(validate(long), "done", "forbidden_field"); !slices.Equal(got, []string{"a return step takes no exports"}) {
		t.Errorf("long s: findings %v, want exports forbidden on a return step", got)
	}
	kelvin := baseBlueprint(2, "action")
	respell(body(&kelvin, "done"), "kind", "\u212Aind", "return")
	if err := accepted(kelvin); err != nil {
		t.Fatalf("scenario broken: the loader refuses a Kelvin-sign spelling: %v", err)
	}
	if got := lintOn(validate(kelvin), "done"); len(got) != 0 {
		t.Errorf("Kelvin sign: lint %v, want none", got)
	}
	underscored := baseBlueprint(2, "action")
	respell(body(&underscored, "done"), "output", "out_put", map[string]any{"reply": "x"})
	if accepted(underscored) == nil {
		t.Fatal("scenario broken: the loader accepts out_put")
	}
	if got := lintOn(validate(underscored), "done"); len(got) != 0 {
		t.Errorf("underscore: lint %v, want none for a body the loader cannot decode", got)
	}
}

func TestLintReadsTheStepKindOfAnEdgeTargetInAnySpelling(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "code")
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "logic2", Type: "process-step-code", Name: "logic2", Body: "def execute(context): return {'mode':'result','value':None}"})
	b.Edges = append(b.Edges, process.DraftEdge{From: "logic2", To: "done", Role: "code"})
	respell(body(&b, "done"), "kind", "Kind", "return")
	if err := process.Validate(t.Context(), b); err == nil {
		t.Fatal("scenario broken: the loader accepts a code reference into a return step")
	}
	if got := lintMessages(validate(b), "logic2", "invalid_reference_role"); !slices.Equal(got, []string{"a code reference cannot enter a return step"}) {
		t.Errorf("findings %v, want the code reference refused into a return step", got)
	}
}

func TestLintFlagsADuplicateStepKeyInAnySpelling(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "action")
	respell(body(&b, "done"), "key", "Key", "s")
	if accepted(b) == nil {
		t.Fatal("scenario broken: the loader accepts a duplicate step key")
	}
	if got := lintMessages(validate(b), "done", "duplicate_step_key"); len(got) != 1 {
		t.Errorf("findings %v, want one duplicate_step_key", got)
	}
}

func TestLintChecksAToolBuiltinInAnySpelling(t *testing.T) {
	t.Parallel()
	b := builtinBlueprint(2, process.BuiltinTool{Name: "select"})
	tool := b.Nodes[0].Body.(map[string]any)
	respell(tool, "builtin", "Builtin", "select")
	tool["memory"] = map[string]any{}
	if accepted(b) == nil {
		t.Fatal("scenario broken: the loader accepts memory on select")
	}
	if got := toolFindings(b); !slices.Equal(got, []workflow.Finding{{Symbol: "pick", Code: "forbidden_field", Message: "a select tool takes no memory"}}) {
		t.Errorf("findings %+v, want memory forbidden on select", got)
	}
}

func TestWarningsReadTheBuiltinAndMemoryOfAToolInAnySpelling(t *testing.T) {
	t.Parallel()
	b := memorizeBlueprint(nil)
	tool := b.Nodes[0].Body.(map[string]any)
	respell(tool, "builtin", "Builtin", "memorize")
	respell(tool, "memory", "Memory", map[string]any{"Root": ref("root"), "Anchor": ref("anchor"), "Type": "fixture"})
	if err := accepted(b); err != nil {
		t.Fatalf("scenario broken: the loader refuses the spelling: %v", err)
	}
	want := workflow.Finding{Symbol: "pick", Code: "effectful", Message: "memorize writes to the graph when the process runs, under root anchored at anchor"}
	if got := validate(b).Warnings; !slices.Contains(got, want) {
		t.Errorf("warnings %+v, want %+v", got, want)
	}
}

func TestWarningsReadTheModelOfAStepInAnySpelling(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "judgement")
	body(&b, "s")["Model"] = "fixture-model"
	want := workflow.Finding{Symbol: "s", Code: "model_unverified", Message: "validation does not check that the provider offers the named model"}
	if got := validate(b).Warnings; !slices.Contains(got, want) {
		t.Errorf("warnings %+v, want %+v", got, want)
	}
}

func TestLintAndWarningsReadNothingOfAStepOrToolBodyTheLoaderCannotDecode(t *testing.T) {
	t.Parallel()
	b := builtinBlueprint(2, process.BuiltinTool{Name: "memorize"})
	delete(body(&b, "pick"), "memory")
	body(&b, "s")["model"] = "fixture-model"
	body(&b, "done")["tool"] = ref("pick")
	body(&b, "done")["key"] = "s"
	before := validate(b)
	for _, want := range []struct{ symbol, code string }{{"s", "forbidden_field"}, {"done", "forbidden_field"}, {"done", "duplicate_step_key"}, {"pick", "missing_field"}} {
		if !slices.Contains(lintOn(before, want.symbol), want.code) {
			t.Fatalf("scenario broken: no %s on %s before the bodies are broken: %+v", want.code, want.symbol, before.Lint)
		}
	}
	if len(before.Warnings) < 2 {
		t.Fatalf("scenario broken: warnings %+v before the bodies are broken", before.Warnings)
	}
	for _, symbol := range []string{"s", "done", "pick"} {
		body(&b, symbol)["unknown"] = 1
	}
	after := validate(b)
	if after.Valid || after.Location == nil {
		t.Fatalf("scenario broken: the loader gives no located refusal: %+v", after)
	}
	for _, symbol := range []string{"s", "done", "pick"} {
		if got := lintOn(after, symbol); len(got) != 0 {
			t.Errorf("%s: lint %v, want none from its body", symbol, got)
		}
	}
	b.Edges = append(b.Edges, process.DraftEdge{From: "nowhere", To: "done", Default: true})
	if got := lintOn(validate(b), "nowhere"); !slices.Equal(got, []string{"unknown_symbol"}) {
		t.Errorf("edge lint %v, want the unknown symbol still reported", got)
	}
	if len(after.Warnings) != 0 {
		t.Errorf("warnings %+v, want none", after.Warnings)
	}
}

func TestWarningsNameNoSymbolForARawIdInTheMemoryOfAMemorizeTool(t *testing.T) {
	t.Parallel()
	b := memorizeBlueprint(nil)
	body(&b, "pick")["memory"] = map[string]any{"root": 2, "anchor": 3, "type": "fixture"}
	if err := accepted(b); err != nil {
		t.Fatalf("scenario broken: the loader refuses raw ids: %v", err)
	}
	want := workflow.Finding{Symbol: "pick", Code: "effectful", Message: "memorize writes to the graph when the process runs"}
	if got := validate(b).Warnings; !slices.Contains(got, want) {
		t.Errorf("warnings %+v, want %+v", got, want)
	}
}

func TestWarningsNameNoSymbolWhenOnlyOneOfRootAndAnchorIsAMemberReference(t *testing.T) {
	t.Parallel()
	b := memorizeBlueprint(nil)
	body(&b, "pick")["memory"] = map[string]any{"root": ref("root"), "anchor": 3, "type": "fixture"}
	want := workflow.Finding{Symbol: "pick", Code: "effectful", Message: "memorize writes to the graph when the process runs"}
	if got := validate(b).Warnings; !slices.Contains(got, want) {
		t.Errorf("warnings %+v, want %+v", got, want)
	}
}

func TestWarningsReadNothingOfAMemorizeToolWhoseMemoryNamesNoNode(t *testing.T) {
	t.Parallel()
	b := memorizeBlueprint(nil)
	body(&b, "pick")["memory"] = map[string]any{"root": ref("root"), "anchor": ref("anchor"), "type": "fixture"}
	if got := validate(b).Warnings; len(got) != 1 || got[0].Code != "effectful" {
		t.Fatalf("scenario broken: warnings %+v, want the effectful warning for a resolvable memory", got)
	}
	body(&b, "pick")["memory"] = map[string]any{"root": ref("nowhere"), "anchor": ref("anchor"), "type": "fixture"}
	got := validate(b)
	if got.Valid || got.Error == nil || got.Error.Message != "unknown member reference" {
		t.Fatalf("scenario broken: the loader does not refuse the unknown reference: %+v", got)
	}
	if len(got.Warnings) != 0 {
		t.Errorf("warnings %+v, want none for a tool the loader cannot decode", got.Warnings)
	}
}

func TestLintCountsAStepFieldHoldingAnEmptyValueAsPresent(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "action")
	body(&b, "done")["output"] = ""
	if err := accepted(b); err != nil {
		t.Fatalf("scenario broken: the loader refuses an empty output: %v", err)
	}
	if got := lintOn(validate(b), "done"); slices.Contains(got, "missing_field") {
		t.Errorf("lint %v, want no missing_field for an output that is present", got)
	}
}
