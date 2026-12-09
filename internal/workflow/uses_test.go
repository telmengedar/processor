package workflow_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func usesBlueprint() process.Blueprint {
	b := baseBlueprint(2, "action")
	body(&b, "s")["input"] = map[string]any{"message": bind("argument", "text")}
	body(&b, "done")["output"] = map[string]any{"reply": bind("argument", "text")}
	return b
}

func TestValidateListsTheStepsThatBindAnInputAndSupplyAnOutputInNodeOrder(t *testing.T) {
	t.Parallel()
	b := usesBlueprint()
	got := validate(b)
	if !got.Valid {
		t.Fatalf("scenario broken: %+v", got)
	}
	if want := []string{"s", "done"}; !slices.Equal(got.Uses.Inputs["text"], want) {
		t.Errorf("inputs %v, want text bound by %v", got.Uses.Inputs, want)
	}
	if want := []string{"done"}; !slices.Equal(got.Uses.Outputs["reply"], want) {
		t.Errorf("outputs %v, want reply supplied by %v", got.Uses.Outputs, want)
	}
	slices.Reverse(b.Nodes)
	if reversed := validate(b); !slices.Equal(reversed.Uses.Inputs["text"], []string{"done", "s"}) {
		t.Errorf("reversing the nodes gave %v, want the draft's node order", reversed.Uses.Inputs["text"])
	}
}

func TestValidateKeepsTheStepsOfARemovedOrRenamedInputAndOutput(t *testing.T) {
	t.Parallel()
	declared := validate(usesBlueprint())
	removed := usesBlueprint()
	removed.Inputs = map[string]process.Declaration{}
	renamed := usesBlueprint()
	renamed.Inputs = map[string]process.Declaration{"body": {Type: "string"}}
	renamed.Outputs = map[string]process.Declaration{"answer": {Type: "string"}}
	for name, b := range map[string]process.Blueprint{"removed": removed, "renamed": renamed} {
		got := validate(b)
		if got.Valid || got.Error == nil {
			t.Fatalf("%s: scenario broken, the draft is still valid: %+v", name, got)
		}
		if !slices.Equal(got.Uses.Inputs["text"], declared.Uses.Inputs["text"]) {
			t.Errorf("%s: inputs %v, want text still bound by %v", name, got.Uses.Inputs, declared.Uses.Inputs["text"])
		}
		if !slices.Equal(got.Uses.Outputs["reply"], declared.Uses.Outputs["reply"]) {
			t.Errorf("%s: outputs %v, want reply still supplied by %v", name, got.Uses.Outputs, declared.Uses.Outputs["reply"])
		}
	}
	if _, listed := validate(renamed).Uses.Inputs["body"]; listed {
		t.Error("a renamed input is listed before any step binds it")
	}
}

func TestValidateAnswersEmptyUsesAsObjectsOnADraftWithoutSteps(t *testing.T) {
	t.Parallel()
	got := workflow.Validate(context.Background(), process.Blueprint{})
	if got.Valid {
		t.Fatal("scenario broken: an empty draft is valid")
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"uses":{"inputs":{},"outputs":{}}`) {
		t.Errorf("uses is not present as empty objects: %s", encoded)
	}
}

func TestValidateListsNothingForAReturnOutputThatIsNotAnObject(t *testing.T) {
	t.Parallel()
	b := usesBlueprint()
	body(&b, "done")["output"] = bind("argument", "text")
	got := validate(b)
	if !got.Valid {
		t.Fatalf("scenario broken: the loader refuses a bound return output: %+v", got)
	}
	if len(got.Uses.Outputs) != 0 {
		t.Errorf("outputs %v, want none for a return output that is a binding", got.Uses.Outputs)
	}
	if !slices.Equal(got.Uses.Inputs["text"], []string{"s", "done"}) {
		t.Errorf("inputs %v, want the binding itself still counted as a use of text", got.Uses.Inputs)
	}
	for _, finding := range got.Lint {
		if finding.Code == "undeclared_output" || finding.Code == "missing_output" {
			t.Errorf("lint %+v judges a return output it cannot read", finding)
		}
	}
}

func TestValidateAgreesWithTheLoaderOnWhichArgumentBindingsAreRefusedAtEveryPlacement(t *testing.T) {
	t.Parallel()
	shapes := map[string]func(any) any{
		"direct": func(b any) any { return b },
		"object": func(b any) any { return map[string]any{"k": b} },
		"list":   func(b any) any { return []any{b} },
		"nested": func(b any) any { return map[string]any{"k": []any{map[string]any{"j": b}}} },
	}
	spellings := map[string]func(string) string{
		"lower": func(name string) string { return name },
		"title": func(name string) string { return strings.ToUpper(name[:1]) + name[1:] },
		"upper": strings.ToUpper,
	}
	placements := map[string]struct {
		step  string
		place func(b *process.Blueprint, spell func(string) string, value any)
	}{
		"input": {"s", func(b *process.Blueprint, spell func(string) string, v any) {
			respell(body(b, "s"), "input", spell("input"), v)
		}},
		"output": {"done", func(b *process.Blueprint, spell func(string) string, v any) {
			respell(body(b, "done"), "output", spell("output"), map[string]any{"reply": v})
		}},
		"exports": {"s", func(b *process.Blueprint, spell func(string) string, v any) {
			respell(body(b, "s"), "exports", spell("exports"), map[string]any{"e": v})
		}},
		"context": {"s", func(b *process.Blueprint, spell func(string) string, v any) {
			respell(body(b, "s"), "context", spell("context"), []any{map[string]any{spell("key"): "c", spell("value"): v, spell("required"): false}})
		}},
	}
	for placement, p := range placements {
		for spelling, spell := range spellings {
			for shape, wrap := range shapes {
				for path, input := range map[string]string{"text": "text", "text.a.b": "text", "ghost": "ghost", "ghost.a": "ghost"} {
					name := placement + "/" + spelling + "/" + shape + "/" + path
					b := baseBlueprint(2, "judgement")
					p.place(&b, spell, wrap(bind("argument", path)))
					got := validate(b)
					refused := got.Error != nil && strings.Contains(got.Error.Message, "argument must select a declared parameter")
					if !refused && !got.Valid {
						t.Fatalf("%s: scenario broken, the draft fails for another reason: %+v", name, got.Error)
					}
					if undeclared := input == "ghost"; refused != undeclared {
						t.Errorf("%s: loader refused=%v, input is undeclared=%v", name, refused, undeclared)
					}
					if !slices.Contains(got.Uses.Inputs[input], p.step) {
						t.Errorf("%s: uses %v lacks %s under %s", name, got.Uses.Inputs, p.step, input)
					}
				}
			}
		}
	}
}

func respell(step map[string]any, name, spelled string, value any) {
	delete(step, name)
	step[spelled] = value
}

func TestValidateDoesNotCountAnyOtherBindingSourceAsAnInputUse(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "judgement")
	body(&b, "s")["input"] = map[string]any{"a": bind("transport", "text"), "b": bind("receipt", "latest"), "c": "text"}
	got := validate(b)
	if !got.Valid {
		t.Fatalf("scenario broken: %+v", got)
	}
	if len(got.Uses.Inputs) != 0 {
		t.Errorf("uses %v, want no input use from transport, receipt or a plain string", got.Uses.Inputs)
	}
}

func lintCodes(got workflow.Validation, symbol string) []string {
	var codes []string
	for _, finding := range got.Lint {
		if finding.Symbol == symbol && strings.HasSuffix(finding.Code, "_output") {
			codes = append(codes, finding.Code+" "+finding.Message)
		}
	}
	return codes
}

func TestLintNamesAReturnOutputThatIsNotDeclaredAndOneThatIsOmittedWithoutChangingValid(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		output map[string]any
		want   []string
	}{
		"matching":   {map[string]any{"reply": "x"}, nil},
		"undeclared": {map[string]any{"reply": "x", "extra": "y"}, []string{"undeclared_output", `"extra"`}},
		"omitted":    {map[string]any{}, []string{"missing_output", `"reply"`}},
		"renamed":    {map[string]any{"answer": "x"}, []string{"undeclared_output", `"answer"`, "missing_output", `"reply"`}},
	} {
		b := baseBlueprint(2, "action")
		body(&b, "done")["output"] = c.output
		got := validate(b)
		if !got.Valid || accepted(b) != nil {
			t.Fatalf("%s: scenario broken, the loader refuses the draft: %+v", name, got)
		}
		joined := strings.Join(lintCodes(got, "done"), "\n")
		for _, want := range c.want {
			if !strings.Contains(joined, want) {
				t.Errorf("%s: lint %q lacks %s", name, joined, want)
			}
		}
		if c.want == nil && joined != "" {
			t.Errorf("%s: lint %q on a matching return", name, joined)
		}
	}
}

func TestLintNamesEveryUndeclaredAndOmittedOutputOnceInOrder(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "action")
	b.Outputs = map[string]process.Declaration{"b": {Type: "string"}, "a": {Type: "string"}}
	body(&b, "done")["output"] = map[string]any{"z": "1", "y": "2"}
	got := validate(b)
	var codes []string
	for _, finding := range got.Lint {
		codes = append(codes, finding.Code+" "+finding.Message[strings.Index(finding.Message, `"`):strings.Index(finding.Message, `"`)+3])
	}
	want := []string{`undeclared_output "y"`, `undeclared_output "z"`, `missing_output "a"`, `missing_output "b"`}
	if !slices.Equal(codes, want) {
		t.Errorf("lint %v, want %v", codes, want)
	}
}

func TestValidateLeavesAnObjectOutputOnANonReturnStepOutOfUsesAndLint(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "action")
	body(&b, "s")["output"] = map[string]any{"other": "x"}
	got := validate(b)
	if got.Valid {
		t.Fatalf("scenario broken: the loader admits an output on an action: %+v", got)
	}
	if !slices.Equal(got.Uses.Outputs["reply"], []string{"done"}) || len(got.Uses.Outputs) != 1 {
		t.Errorf("outputs %v, want only the return step's reply", got.Uses.Outputs)
	}
	if codes := lintCodes(got, "s"); len(codes) != 0 {
		t.Errorf("lint %v judges the outputs of a step that does not return", codes)
	}
}

func TestLintReadsAReturnStepWhateverTheSpellingOfItsKeys(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "action")
	respell(body(&b, "done"), "output", "OUTPUT", map[string]any{"other": "x"})
	respell(body(&b, "done"), "kind", "Kind", "return")
	got := validate(b)
	if !got.Valid {
		t.Fatalf("scenario broken: the loader refuses a differently spelled return: %+v", got)
	}
	if joined := strings.Join(lintCodes(got, "done"), "\n"); !strings.Contains(joined, "undeclared_output") || !strings.Contains(joined, "missing_output") {
		t.Errorf("lint %q, want undeclared_output and missing_output", joined)
	}
	if !slices.Equal(got.Uses.Outputs["other"], []string{"done"}) {
		t.Errorf("outputs %v, want other supplied by done", got.Uses.Outputs)
	}
}

func memberReferenceBlueprint() process.Blueprint {
	b := baseBlueprint(2, "judgement")
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "mem", Type: "knowledge", Name: "mem", Body: "m"})
	body(&b, "s")["context"] = []any{map[string]any{"key": "note", "node": ref("mem"), "required": false}}
	body(&b, "s")["input"] = map[string]any{"message": bind("argument", "text")}
	return b
}

func TestValidateListsAStepHoldingAMemberReferenceAmongTheUsesOfItsInput(t *testing.T) {
	t.Parallel()
	got := validate(memberReferenceBlueprint())
	if !got.Valid {
		t.Fatalf("scenario broken: %+v", got)
	}
	if want := []string{"s"}; !slices.Equal(got.Uses.Inputs["text"], want) {
		t.Errorf("inputs %v, want text bound by %v", got.Uses.Inputs, want)
	}
}

func TestValidateLintsTheReturnOutputOfAStepHoldingAMemberReference(t *testing.T) {
	t.Parallel()
	b := memberReferenceBlueprint()
	body(&b, "done")["output"] = map[string]any{"reply": "x", "extra": ref("mem")}
	got := validate(b)
	if len(lintCodes(got, "done")) == 0 {
		t.Fatalf("scenario broken: the return step draws no output lint: %+v", got.Lint)
	}
	if codes := lintCodes(got, "done"); len(codes) != 1 || !strings.HasPrefix(codes[0], "undeclared_output") {
		t.Errorf("lint %v, want undeclared_output for extra", codes)
	}
}

func TestValidateReadsStepFieldsInAnySpellingTheLoaderAccepts(t *testing.T) {
	t.Parallel()
	b := baseBlueprint(2, "action")
	respell(body(&b, "done"), "output", "Output", map[string]any{"reply": "x"})
	if err := process.Validate(context.Background(), b); err != nil {
		t.Fatalf("scenario broken: the loader refuses the spelling: %v", err)
	}
	for _, finding := range validate(b).Lint {
		if finding.Symbol == "done" {
			t.Errorf("lint %+v on a return step whose output is spelled Output", finding)
		}
	}
	forbidden := baseBlueprint(2, "action")
	body(&forbidden, "done")["Prompt"] = "p"
	var codes []string
	for _, finding := range validate(forbidden).Lint {
		if finding.Symbol == "done" {
			codes = append(codes, finding.Code)
		}
	}
	if !slices.Contains(codes, "forbidden_field") {
		t.Errorf("lint %v, want forbidden_field for a prompt spelled Prompt", codes)
	}
}
