package process

import (
	"encoding/json"
	"maps"
	"slices"
)

// DraftStep decodes a draft step body the way the loader decodes a published one, reporting false when the body is not a readable step.
func DraftStep(body any) (Step, bool) {
	return draftMember[Step](body, func(string) (int64, bool) { return 1, true })
}

// DraftTool decodes a draft tool body the way the loader decodes a published one, resolving member references through lookup and reporting false when the body is not a readable tool.
func DraftTool(body any, lookup func(string) (int64, bool)) (Tool, bool) {
	return draftMember[Tool](body, lookup)
}

func draftMember[T any](body any, lookup func(string) (int64, bool)) (T, bool) {
	var member T
	resolved, err := resolveSymbols(jsonValue(body), lookup)
	if err != nil {
		return member, false
	}
	encoded, err := json.Marshal(resolved)
	return member, err == nil && decode(string(encoded), &member) == nil
}

// ArgumentInputs lists, sorted and without repeats, the inputs a step selects through the argument source in its input, output, exports and context values.
func ArgumentInputs(step Step) []string {
	names := map[string]bool{}
	collect := func(binding map[string]any) error {
		if path, ok := binding["path"].(string); ok && binding["source"] == "argument" {
			names[argumentInput(path)] = true
		}
		return nil
	}
	values := []any{step.Input, step.Output, step.Exports}
	for _, item := range step.Context {
		values = append(values, item.Value)
	}
	for _, value := range values {
		_ = walkBindings(value, collect)
	}
	return slices.Sorted(maps.Keys(names))
}

// ReturnOutputKeys lists, sorted, the keys a return step supplies, and reports false when its output is not an object the engine can read statically.
func ReturnOutputKeys(step Step) ([]string, bool) {
	output, ok := step.Output.(map[string]any)
	if _, binding := output["source"]; !ok || binding {
		return nil, false
	}
	return slices.Sorted(maps.Keys(output)), true
}
