package process

import (
	"slices"
	"strings"
)

func checkWiring(s *Snapshot) error {
	ids := inMemberOrder(s.Definition, s.Steps)
	leading := map[int64][]Step{s.Definition.Entry: {{}}}
	for _, id := range ids {
		for _, edge := range s.Edges[id] {
			leading[edge.Target] = append(leading[edge.Target], s.Steps[id])
		}
	}
	for _, id := range ids {
		if refusal := checkStepWiring(s, s.Steps[id], leading[id]); refusal != nil {
			return refusal.at(id, "")
		}
	}
	return nil
}

func checkStepWiring(s *Snapshot, step Step, leading []Step) *Error {
	if step.Kind == "judgement" && step.codeID == 0 {
		fields := judgementFields(step)
		for _, path := range boundPaths(step.Exports, "result") {
			field, _, _ := strings.Cut(path, ".")
			if field != "" && !slices.Contains(fields, field) {
				return failure("invalid_proposal", "a judgement result has no field at the exported path: "+path)
			}
		}
	}
	needed := promptKeys(step)
	context := slices.DeleteFunc(slices.Clone(step.Context), func(item ContextItem) bool { return !item.Required && !needed[item.Key] })
	reads := []any{step.Input, step.Output, step.Exports}
	for _, item := range context {
		reads = append(reads, item.Value)
	}
	for _, from := range leading {
		for _, path := range boundPaths(reads, "transport") {
			if _, _, found := exportedAt(from.Exports, path); !found {
				return failure("invalid_proposal", "a step reads a transport path that a step leading to it does not export (the entry step starts with none): "+path)
			}
		}
		if step.codeID != 0 || from.codeID != 0 {
			continue
		}
		for _, item := range context {
			if item.ToolResult && !mayHoldRound(item.Value, from.Exports, s.Tools[from.Tool].Builtin) {
				return failure("invalid_proposal", "toolResult needs a transport path exported from result.capability of an execute_selected_tool step; leave toolResult out for a plain value")
			}
		}
	}
	return nil
}

func boundPaths(value any, source string) []string {
	paths := []string{}
	_ = walkBindings(value, func(binding map[string]any) error {
		if binding["source"] == source {
			paths = append(paths, binding["path"].(string))
		}
		return nil
	})
	return paths
}

func exportedAt(exports any, path string) (value any, below, found bool) {
	if path == "" {
		return exports, false, true
	}
	value = exports
	for _, key := range strings.Split(path, ".") {
		object, _ := value.(map[string]any)
		if _, binding := object["source"]; binding {
			return value, true, true
		}
		if value, found = object[key]; !found {
			return nil, false, false
		}
	}
	return value, false, true
}

func mayHoldRound(value, exports any, builtin string) bool {
	read, _ := value.(map[string]any)
	if read["source"] != "transport" {
		return false
	}
	path, _ := read["path"].(string)
	exported, below, _ := exportedAt(exports, path)
	if below {
		return true
	}
	binding, _ := exported.(map[string]any)
	switch binding["source"] {
	case "transport":
		return true
	case "result":
		return builtin == "select" || builtin == "execute_selected_tool" && binding["path"] == "capability"
	}
	return false
}
