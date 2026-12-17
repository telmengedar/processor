package workflow_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

type memoryState struct {
	name  string
	apply func(tool map[string]any)
}

var memoryStates = []memoryState{
	{"absent", func(tool map[string]any) { delete(tool, "memory") }},
	{"null", func(tool map[string]any) { tool["memory"] = nil }},
	{"complete", func(tool map[string]any) {
		tool["memory"] = map[string]any{"root": ref("root"), "anchor": ref("anchor"), "type": "fixture"}
	}},
}

func builtinWithMemory(builtin process.BuiltinTool, state memoryState) process.Blueprint {
	b := builtinBlueprint(2, builtin)
	if nodeIndex(b, "root") < 0 {
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "root", Type: "knowledge", Name: "root", Body: "r"}, process.DraftNode{Symbol: "anchor", Type: "knowledge", Name: "anchor", Body: "a"})
	}
	if nodeIndex(b, "anchor") < 0 {
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "anchor", Type: "knowledge", Name: "anchor", Body: "a"})
	}
	state.apply(b.Nodes[0].Body.(map[string]any))
	return b
}

func nodeIndex(b process.Blueprint, symbol string) int {
	return slices.IndexFunc(b.Nodes, func(n process.DraftNode) bool { return n.Symbol == symbol })
}

func toolFindings(b process.Blueprint) []workflow.Finding {
	found := []workflow.Finding{}
	for _, finding := range validate(b).Lint {
		if finding.Symbol == "pick" {
			found = append(found, finding)
		}
	}
	return found
}

func TestBuiltinToolFieldsMatchTheLoader(t *testing.T) {
	t.Parallel()
	builtins := workflow.NewCatalogue().BuiltinTools
	if !slices.ContainsFunc(builtins, func(b process.BuiltinTool) bool { return slices.Contains(b.Required, "memory") }) || !slices.ContainsFunc(builtins, func(b process.BuiltinTool) bool { return slices.Contains(b.Forbidden, "memory") }) {
		t.Fatalf("scenario broken: no builtin both requires and forbids memory across the catalogue: %+v", builtins)
	}
	for _, builtin := range builtins {
		t.Run(builtin.Name, func(t *testing.T) {
			required := slices.Contains(builtin.Required, "memory")
			forbidden := slices.Contains(builtin.Forbidden, "memory")
			if required == forbidden {
				t.Fatalf("memory is required=%v and forbidden=%v, exactly one must hold for %s", required, forbidden, builtin.Name)
			}
			for _, state := range memoryStates {
				err := accepted(builtinWithMemory(builtin, state))
				var want bool
				if state.name == "complete" {
					want = !forbidden
				} else {
					want = !required
				}
				if (err == nil) != want {
					t.Errorf("%s with memory %s: the catalogue implies accepted=%v, the loader said %v", builtin.Name, state.name, want, err)
				}
			}
		})
	}
}

func TestBuiltinToolFieldsNameOnlyListedToolFields(t *testing.T) {
	t.Parallel()
	catalogue := workflow.NewCatalogue()
	listed := []string{}
	for _, shape := range catalogue.FieldShapes.Tool {
		listed = append(listed, shape.Field)
	}
	for _, builtin := range catalogue.BuiltinTools {
		for _, field := range slices.Concat(builtin.Required, builtin.Forbidden) {
			if !slices.Contains(listed, field) {
				t.Errorf("%s names the field %s which the tool field shapes %v do not list", builtin.Name, field, listed)
			}
		}
	}
}

func TestLintReportsBuiltinToolFieldsOnTheToolSymbol(t *testing.T) {
	t.Parallel()
	for _, builtin := range workflow.NewCatalogue().BuiltinTools {
		t.Run(builtin.Name, func(t *testing.T) {
			for _, state := range memoryStates {
				b := builtinWithMemory(builtin, state)
				verdict := validate(b)
				want := []workflow.Finding{}
				switch {
				case state.name == "complete" && slices.Contains(builtin.Forbidden, "memory"):
					want = append(want, workflow.Finding{Symbol: "pick", Code: "forbidden_field", Message: "a " + builtin.Name + " tool takes no memory"})
				case state.name != "complete" && slices.Contains(builtin.Required, "memory"):
					want = append(want, workflow.Finding{Symbol: "pick", Code: "missing_field", Message: "a " + builtin.Name + " tool needs memory"})
				}
				if got := toolFindings(b); !slices.Equal(got, want) {
					t.Errorf("%s with memory %s: findings %+v, want %+v", builtin.Name, state.name, got, want)
				}
				if verdict.Valid != (accepted(b) == nil) {
					t.Errorf("%s with memory %s: valid=%v but the staged import said %v", builtin.Name, state.name, verdict.Valid, accepted(b))
				}
				if len(want) > 0 && verdict.Valid {
					t.Errorf("%s with memory %s: lint reported %+v but the draft is valid", builtin.Name, state.name, want)
				}
			}
		})
	}
}

func TestLintSaysNothingAboutAToolWithAnUnlistedBuiltin(t *testing.T) {
	t.Parallel()
	b := builtinBlueprint(2, process.BuiltinTool{Name: "select"})
	b.Nodes[0].Body.(map[string]any)["builtin"] = "not_a_builtin"
	b.Nodes[0].Body.(map[string]any)["memory"] = map[string]any{"root": ref("pick"), "anchor": ref("pick"), "type": "fixture"}
	if accepted(b) == nil {
		t.Fatal("scenario broken: an unlisted builtin is accepted")
	}
	if got := toolFindings(b); len(got) != 0 {
		t.Errorf("findings %+v for a tool the catalogue does not know", got)
	}
}

func TestBuiltinToolsWireFormCarriesTheFieldFactsAsListsAndKeepsTheOldKeys(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(workflow.NewCatalogue())
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		BuiltinTools []map[string]any `json:"builtinTools"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.BuiltinTools) == 0 {
		t.Fatal("scenario broken: no builtin tools on the wire")
	}
	for _, tool := range wire.BuiltinTools {
		for _, key := range []string{"name", "description", "versions", "operatorOnly", "needsCaller", "effectful"} {
			if _, ok := tool[key]; !ok {
				t.Errorf("%v lost %s", tool["name"], key)
			}
		}
		for _, key := range []string{"required", "forbidden"} {
			if _, ok := tool[key].([]any); !ok {
				t.Errorf("%v: %s is %T, want a list", tool["name"], key, tool[key])
			}
		}
	}
	memorize := slices.IndexFunc(wire.BuiltinTools, func(m map[string]any) bool { return m["name"] == "memorize" })
	if memorize < 0 || !slices.Equal(wire.BuiltinTools[memorize]["required"].([]any), []any{"memory"}) {
		t.Errorf("memorize on the wire: %v", wire.BuiltinTools)
	}
}

func TestLintReportsAForbiddenToolFieldWhoseValueTheLoaderDecodes(t *testing.T) {
	t.Parallel()
	b := builtinBlueprint(2, process.BuiltinTool{Name: "select"})
	b.Nodes[0].Body.(map[string]any)["memory"] = map[string]any{}
	if accepted(b) == nil {
		t.Fatal("scenario broken: the loader accepts a non-null memory on select")
	}
	want := []workflow.Finding{{Symbol: "pick", Code: "forbidden_field", Message: "a select tool takes no memory"}}
	if got := toolFindings(b); !slices.Equal(got, want) {
		t.Errorf("findings %+v, want %+v", got, want)
	}
}

func TestLintReadsNoFieldOfAToolBodyTheLoaderCannotDecode(t *testing.T) {
	t.Parallel()
	values := map[string]any{"empty string": "", "zero": 0, "empty list": []any{}, "false": false, "text": "x"}
	for name, value := range values {
		t.Run(name, func(t *testing.T) {
			b := builtinBlueprint(2, process.BuiltinTool{Name: "select"})
			b.Nodes[0].Body.(map[string]any)["memory"] = value
			got := validate(b)
			if got.Valid || got.Location == nil || got.Location.Symbol != "pick" {
				t.Fatalf("scenario broken: the loader does not refuse the tool: %+v", got)
			}
			if findings := toolFindings(b); len(findings) != 0 {
				t.Errorf("findings %+v, want none for a body the loader cannot decode", findings)
			}
		})
	}
}
