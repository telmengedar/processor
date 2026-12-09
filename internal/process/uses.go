package process

import (
	"maps"
	"slices"
)

// ArgumentInputs lists, sorted and without repeats, the inputs a step body selects through the argument source in its input, output, exports and context values.
func ArgumentInputs(body map[string]any) []string {
	names := map[string]bool{}
	collect := func(binding map[string]any) error {
		if path, ok := binding["path"].(string); ok && binding["source"] == "argument" {
			names[argumentInput(path)] = true
		}
		return nil
	}
	values := []any{body["input"], body["output"], body["exports"]}
	items, _ := body["context"].([]any)
	for _, item := range items {
		entry, _ := item.(map[string]any)
		values = append(values, entry["value"])
	}
	for _, value := range values {
		_ = walkBindings(value, collect)
	}
	return slices.Sorted(maps.Keys(names))
}

// ReturnOutputKeys lists, sorted, the keys a return step body supplies, and reports false when its output is not an object the engine can read statically.
func ReturnOutputKeys(body map[string]any) ([]string, bool) {
	output, ok := body["output"].(map[string]any)
	if _, binding := output["source"]; !ok || binding {
		return nil, false
	}
	return slices.Sorted(maps.Keys(output)), true
}
