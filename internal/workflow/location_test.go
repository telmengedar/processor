package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func memorizeBlueprint(memory func() any) process.Blueprint {
	builtin := process.BuiltinTool{Name: "memorize"}
	b := builtinBlueprint(2, builtin)
	if memory != nil {
		b.Nodes[0].Body.(map[string]any)["memory"] = memory()
	}
	return b
}

func complete(change func(memory map[string]any)) func() any {
	return func() any {
		memory := map[string]any{"root": ref("root"), "anchor": ref("anchor"), "type": "fixture"}
		change(memory)
		return memory
	}
}

func lintOn(v workflow.Validation, symbol string) []string {
	codes := []string{}
	for _, finding := range v.Lint {
		if finding.Symbol == symbol {
			codes = append(codes, finding.Code)
		}
	}
	return codes
}

func TestAnUnusableMemoryOnMemorizeIsLocatedOnTheToolAndItsMemoryField(t *testing.T) {
	t.Parallel()
	cases := map[string]func() any{
		"empty string":    func() any { return "" },
		"zero":            func() any { return 0 },
		"false":           func() any { return false },
		"empty list":      func() any { return []any{} },
		"text":            func() any { return "x" },
		"empty object":    func() any { return map[string]any{} },
		"missing root":    complete(func(m map[string]any) { delete(m, "root") }),
		"missing anchor":  complete(func(m map[string]any) { delete(m, "anchor") }),
		"missing type":    complete(func(m map[string]any) { delete(m, "type") }),
		"blank type":      complete(func(m map[string]any) { m["type"] = " " }),
		"null access":     complete(func(m map[string]any) { m["access"] = nil }),
		"access above":    complete(func(m map[string]any) { m["access"] = 4 }),
		"unknown key":     complete(func(m map[string]any) { m["extra"] = 1 }),
		"unknown root":    complete(func(m map[string]any) { m["root"] = ref("nowhere") }),
		"unknown anchor":  complete(func(m map[string]any) { m["anchor"] = ref("nowhere") }),
		"root not a node": complete(func(m map[string]any) { m["root"] = 999 }),
		"anchor not node": complete(func(m map[string]any) { m["anchor"] = 999 }),
	}
	for name, memory := range cases {
		t.Run(name, func(t *testing.T) {
			got := validate(memorizeBlueprint(memory))
			if got.Valid || got.Error == nil || got.Error.Code != "invalid_definition" {
				t.Fatalf("scenario broken: the draft is not refused as invalid_definition: %+v", got)
			}
			if want := (process.Location{Symbol: "pick", Field: "memory"}); got.Location == nil || *got.Location != want {
				t.Errorf("location %+v, want %+v", got.Location, want)
			}
			if slices.Contains(lintOn(got, "pick"), "missing_field") {
				t.Errorf("lint calls a memory that is present missing: %+v", got.Lint)
			}
		})
	}
}

func TestAnAbsentOrNullMemoryOnMemorizeIsMissingInLintAndLocatedInTheVerdict(t *testing.T) {
	t.Parallel()
	for name, memory := range map[string]func() any{"absent": nil, "null": func() any { return nil }} {
		t.Run(name, func(t *testing.T) {
			b := memorizeBlueprint(memory)
			if memory == nil {
				delete(b.Nodes[0].Body.(map[string]any), "memory")
			}
			got := validate(b)
			if got.Valid {
				t.Fatalf("scenario broken: the draft is valid: %+v", got)
			}
			if !slices.Contains(lintOn(got, "pick"), "missing_field") {
				t.Errorf("lint %+v lacks missing_field on pick", got.Lint)
			}
			if want := (process.Location{Symbol: "pick", Field: "memory"}); got.Location == nil || *got.Location != want {
				t.Errorf("location %+v, want %+v", got.Location, want)
			}
		})
	}
}

func TestAValidDraftAndADraftLevelRefusalCarryNoLocation(t *testing.T) {
	t.Parallel()
	valid := validate(memorizeBlueprint(nil))
	refused := baseBlueprint(2, "action")
	refused.Entry = "nowhere"
	broken := validate(refused)
	if !valid.Valid || broken.Valid || broken.Error == nil {
		t.Fatalf("scenario broken: valid=%+v refused=%+v", valid, broken)
	}
	for name, got := range map[string]workflow.Validation{"valid": valid, "refused": broken} {
		encoded, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(encoded, &wire); err != nil {
			t.Fatal(err)
		}
		if _, present := wire["location"]; present {
			t.Errorf("%s: the response carries a location: %s", name, encoded)
		}
	}
}

func TestTheLocatedRefusalKeepsTheRunsErrorWireFormAndTheLocationTravelsBesideIt(t *testing.T) {
	t.Parallel()
	got := validate(memorizeBlueprint(func() any { return map[string]any{} }))
	if got.Location == nil || got.Error == nil {
		t.Fatalf("scenario broken: %+v", got)
	}
	encoded, err := json.Marshal(got.Error)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if keys := slices.Sorted(maps.Keys(fields)); !slices.Equal(keys, []string{"code", "message"}) {
		t.Errorf("error keys %v, want code and message", keys)
	}
	if got.Error.Message != "invalid memory target" {
		t.Errorf("message %q changed", got.Error.Message)
	}
	encoded, err = json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Location map[string]string `json:"location"`
	}
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"symbol": "pick", "field": "memory"}; !maps.Equal(wire.Location, want) {
		t.Errorf("wire location %v, want %v", wire.Location, want)
	}
}

func TestOfTwoFaultyToolsEveryValidationNamesTheFirstInNodeOrder(t *testing.T) {
	t.Parallel()
	for _, reverse := range []bool{false, true} {
		b := memorizeBlueprint(func() any { return map[string]any{} })
		second := map[string]any{}
		maps.Copy(second, b.Nodes[0].Body.(map[string]any))
		second["name"] = "other"
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "other", Type: "process-tool", Name: "other", Body: second})
		want := "pick"
		if reverse {
			slices.Reverse(b.Nodes)
			want = "other"
		}
		for range 30 {
			got := validate(b)
			if got.Valid || got.Location == nil || got.Location.Symbol != want {
				t.Fatalf("reversed=%v: location %+v, want symbol %s: %+v", reverse, got.Location, want, got.Error)
			}
		}
	}
}

func TestARemovedInputIsLocatedOnTheFirstStepThatBindsItWithTheFieldAndTheDeclaration(t *testing.T) {
	t.Parallel()
	for _, reverse := range []bool{false, true} {
		b := usesBlueprint()
		b.Inputs = map[string]process.Declaration{"body": {Type: "string"}}
		want := process.Location{Symbol: "s", Field: "input", Declaration: "text"}
		if reverse {
			slices.Reverse(b.Nodes)
			want = process.Location{Symbol: "done", Field: "output", Declaration: "text"}
		}
		for range 30 {
			got := validate(b)
			if got.Error == nil || got.Error.Message != "argument must select a declared parameter" || got.Location == nil || *got.Location != want {
				t.Fatalf("reversed=%v: location %+v, want %+v: %+v", reverse, got.Location, want, got.Error)
			}
		}
	}
}

func TestABindingRefusalNamesTheFieldItSitsIn(t *testing.T) {
	t.Parallel()
	placements := map[string]func(b *process.Blueprint, binding any){
		"input":   func(b *process.Blueprint, v any) { body(b, "s")["input"] = map[string]any{"k": v} },
		"exports": func(b *process.Blueprint, v any) { body(b, "s")["exports"] = map[string]any{"k": v} },
		"context": func(b *process.Blueprint, v any) {
			body(b, "s")["context"] = []any{map[string]any{"key": "c", "value": v}}
		},
		"output": func(b *process.Blueprint, v any) { body(b, "done")["output"] = map[string]any{"reply": v} },
	}
	for field, place := range placements {
		t.Run(field, func(t *testing.T) {
			b := baseBlueprint(2, "judgement")
			place(&b, bind("argument", "ghost.a"))
			got := validate(b)
			symbol := "s"
			if field == "output" {
				symbol = "done"
			}
			if want := (process.Location{Symbol: symbol, Field: field, Declaration: "ghost"}); got.Location == nil || *got.Location != want {
				t.Errorf("location %+v, want %+v: %+v", got.Location, want, got.Error)
			}
		})
	}
}

func TestAnUnreachableStepIsLocatedOnTheStepWithoutAField(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "action")
	b.Nodes = append(b.Nodes, step(2, "island", "return", map[string]any{"output": map[string]any{"reply": "x"}}))
	got := validate(b)
	if got.Error == nil || got.Error.Message != "unreachable member step: the entry step does not lead to it: s" {
		t.Fatalf("scenario broken: %+v", got)
	}
	if want := (process.Location{Symbol: "island"}); got.Location == nil || *got.Location != want {
		t.Errorf("location %+v, want %+v", got.Location, want)
	}
}

func TestAFaultyDeclarationIsLocatedByNameAndTheFirstInNameOrderWins(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "action")
	b.Inputs = map[string]process.Declaration{"zed": {Type: "bogus"}, "alpha": {Type: "bogus"}, "text": {Type: "string"}}
	for range 30 {
		got := validate(b)
		if want := (process.Location{Declaration: "alpha"}); got.Error == nil || got.Location == nil || *got.Location != want {
			t.Fatalf("location %+v, want %+v: %+v", got.Location, want, got.Error)
		}
	}
}

func TestSeveralUndeclaredInputsInOneStepAlwaysNameTheSameDeclaration(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "judgement")
	body(&b, "s")["input"] = map[string]any{"c": bind("argument", "gamma"), "a": bind("argument", "alpha"), "b": bind("argument", "beta")}
	want := process.Location{Symbol: "s", Field: "input", Declaration: "alpha"}
	for range 100 {
		got := validate(b)
		if got.Error == nil || got.Location == nil || *got.Location != want {
			t.Fatalf("location %+v, want %+v: %+v", got.Location, want, got.Error)
		}
	}
}

func TestAnUnknownMemberReferenceReachesImportAsTheSamePlainErrorAsBefore(t *testing.T) {
	t.Parallel()
	b := memorizeBlueprint(complete(func(m map[string]any) { m["root"] = ref("nowhere") }))
	err := accepted(b)
	var refusal *process.Error
	if err == nil || errors.As(err, &refusal) || err.Error() != "unknown member reference" {
		t.Errorf("import said %v (typed refusal %v), want the plain error \"unknown member reference\"", err, refusal)
	}
	if got := validate(b); got.Error == nil || got.Error.Code != "invalid_definition" || got.Error.Message != "unknown member reference" {
		t.Errorf("validate said %+v", got.Error)
	}
}

func TestTheFieldIsTheCanonicalNameWhateverTheSpellingOfTheKey(t *testing.T) {
	t.Parallel()
	respelled := func(memory func() any) process.Blueprint {
		b := memorizeBlueprint(memory)
		tool := b.Nodes[0].Body.(map[string]any)
		tool["Memory"] = tool["memory"]
		delete(tool, "memory")
		return b
	}
	cases := map[string]process.Blueprint{
		"tool decode":     respelled(func() any { return "" }),
		"tool unresolved": respelled(complete(func(m map[string]any) { m["root"] = ref("nowhere") })),
		"tool complete":   respelled(func() any { return map[string]any{} }),
	}
	b := baseBlueprint(2, "action")
	step := body(&b, "s")
	step["Input"] = map[string]any{"k": ref("nowhere")}
	cases["step unresolved"] = b
	for name, b := range cases {
		t.Run(name, func(t *testing.T) {
			got := validate(b)
			symbol, field := "pick", "memory"
			if name == "step unresolved" {
				symbol, field = "s", "input"
			}
			if want := (process.Location{Symbol: symbol, Field: field}); got.Location == nil || *got.Location != want {
				t.Errorf("location %+v, want %+v: %+v", got.Location, want, got.Error)
			}
		})
	}
}

func TestOtherMemberRefusalsAreLocatedOnTheirNodeAndField(t *testing.T) {
	t.Parallel()
	unrelated := builtinBlueprint(2, process.BuiltinTool{Name: "select"})
	unrelated.Nodes = append(unrelated.Nodes, process.DraftNode{Symbol: "root", Type: "knowledge", Name: "root", Body: "r"}, process.DraftNode{Symbol: "anchor", Type: "knowledge", Name: "anchor", Body: "a"})
	unrelated.Nodes[0].Body.(map[string]any)["memory"] = map[string]any{"root": ref("root"), "anchor": ref("anchor"), "type": "fixture"}
	unknown := builtinBlueprint(2, process.BuiltinTool{Name: "select"})
	unknown.Nodes[0].Body.(map[string]any)["builtin"] = "nope"
	repeated := baseBlueprint(2, "action")
	repeated.Nodes = append(repeated.Nodes, step(2, "dup", "return", map[string]any{"output": map[string]any{"reply": "x"}}))
	body(&repeated, "dup")["key"] = "s"
	dangling := baseBlueprint(2, "action")
	dangling.Edges = slices.DeleteFunc(dangling.Edges, func(e process.DraftEdge) bool { return e.From == "s" && e.To == "done" })
	cases := map[string]struct {
		blueprint process.Blueprint
		message   string
		want      process.Location
	}{
		"memory on another builtin": {unrelated, "memory placement on unrelated tool", process.Location{Symbol: "pick", Field: "memory"}},
		"unknown builtin":           {unknown, "unknown builtin", process.Location{Symbol: "pick", Field: "builtin"}},
		"duplicate step key":        {repeated, "duplicate step key", process.Location{Symbol: "dup", Field: "key"}},
		"step without an exit":      {dangling, "invalid outgoing transitions", process.Location{Symbol: "s"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := validate(c.blueprint)
			if got.Error == nil || got.Error.Message != c.message {
				t.Fatalf("scenario broken: %+v", got.Error)
			}
			if got.Location == nil || *got.Location != c.want {
				t.Errorf("location %+v, want %+v", got.Location, c.want)
			}
		})
	}
}

func TestAVersionOneDraftTheLoaderLocatesAnswersUnsupportedVersionWithoutALocation(t *testing.T) {
	t.Parallel()
	b := builtinBlueprint(1, process.BuiltinTool{Name: "select"})
	b.Nodes[0].Body.(map[string]any)["builtin"] = "nope"
	err := process.Validate(context.Background(), b)
	if _, located := process.LocationOf(err); !located {
		t.Fatalf("scenario broken: the loader does not locate its refusal: %v", err)
	}
	got := validate(b)
	if got.Error == nil || got.Error.Code != workflow.UnsupportedVersion {
		t.Fatalf("scenario broken: %+v", got.Error)
	}
	if got.Location != nil {
		t.Errorf("location %+v, want none for a version 1 draft", got.Location)
	}
}
