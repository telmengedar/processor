package process

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/telmengedar/processor/internal/completion"
)

func promptKeys(step Step) map[string]bool {
	keys := map[string]bool{}
	for _, text := range []string{step.Prompt, step.userPrompt} {
		paths, _ := templatePaths(text)
		for _, path := range paths {
			keys[strings.Split(path, ".")[0]] = true
		}
	}
	return keys
}

func contextHash(value any, cap *capability) string {
	if cap != nil {
		return hashJSON(toolRoundMessages(cap.call))
	}
	return hashJSON(value)
}

func v2Messages(step Step, input any, args map[string]any, s *Snapshot, r *transportRuntime) ([]completion.Message, []Admission, []int64, error) {
	data := map[string]any{"input": input}
	admissions := make([]Admission, len(step.Context))
	values := make([]any, len(step.Context))
	required := make([]bool, len(step.Context))
	caps := make([]*capability, len(step.Context))
	needed := promptKeys(step)
	var round []completion.Message
	for i, item := range step.Context {
		var err error
		if item.Node > 0 {
			values[i] = s.Nodes[item.Node].Content
		} else {
			values[i], err = r.resolve(item.Value, args)
		}
		required[i] = item.Required || needed[item.Key]
		admissions[i] = Admission{Key: item.Key, Node: item.Node}
		if item.ToolResult {
			cap, ok := values[i].(*capability)
			if !ok || cap.used || cap.phase != "round" {
				err = failure("tool_not_allowed", "tool context requires an exported unconsumed round")
			} else {
				caps[i] = cap
			}
		}
		admissions[i].Hash = contextHash(values[i], caps[i])
		if err != nil {
			if required[i] {
				return nil, admissions, nil, failure("invalid_binding", "required context unavailable")
			}
			continue
		}
		if required[i] {
			admissions[i].Included = true
			if item.ToolResult {
				if len(round) > 0 {
					return nil, admissions, nil, failure("invalid_definition", "multiple native rounds in one context")
				}
				round = toolRoundMessages(caps[i].call)
				data[item.Key] = jsonValue(caps[i].call.Result)
			} else {
				data[item.Key] = values[i]
			}
		}
	}
	build := func() ([]completion.Message, int, error) {
		if containsGraphListPayload(data) {
			return nil, 0, failure("context_bound", "native listing payload requires deterministic projection")
		}
		retained, err := retainedModelBytes(r.data)
		if err != nil {
			return nil, 0, failure("context_bound", err.Error())
		}
		prompt, err := renderTemplate(step.Prompt, data)
		if err != nil {
			return nil, 0, failure("invalid_template", err.Error())
		}
		if !validContextText(data) {
			return nil, 0, failure("invalid_template", "invalid context Unicode")
		}
		user := step.userPrompt
		if user == "" {
			encoded, err := json.Marshal(data)
			if err != nil {
				return nil, 0, failure("invalid_binding", "context cannot be encoded")
			}
			if !utf8.Valid(encoded) {
				return nil, 0, failure("invalid_template", "invalid context Unicode")
			}
			user = string(encoded)
		} else if user, err = renderTemplate(user, data); err != nil {
			return nil, 0, failure("invalid_template", err.Error())
		}
		messages := append([]completion.Message{{Role: "system", Content: prompt}, {Role: "user", Content: user}}, round...)
		wire, _ := json.Marshal(messages)
		return messages, len(wire) + retained, nil
	}
	var roundCall *selectedCall
	var roundKey string
	for i, item := range step.Context {
		if item.ToolResult && admissions[i].Included {
			roundCall, roundKey = caps[i].call, item.Key
		}
	}
	var messages []completion.Message
	fits := func() (bool, error) {
		if roundCall != nil {
			round = toolRoundMessages(roundCall)
			data[roundKey] = jsonValue(roundCall.Result)
		}
		built, size, err := build()
		if err != nil || size > r.bound {
			return false, err
		}
		messages = built
		return true, nil
	}
	fitted, err := fits()
	if err == nil && !fitted {
		holders, calls := carriedRecalls(r.data)
		var withheld []Withheld
		withheld, fitted, err = withholdRows(holders, calls, fits)
		r.withheld = append(r.withheld, withheld...)
	}
	if err != nil {
		return nil, admissions, nil, err
	}
	if !fitted {
		return nil, admissions, nil, failure("context_bound", "required rendered context and transport exceed bound")
	}
	seen, seenCaps := slices.Clone(values), slices.Clone(caps)
	offered := func(i int) bool {
		if step.Context[i].ToolResult {
			return caps[i] != nil && len(round) == 0
		}
		return values[i] != nil
	}
	put := func(i int) {
		if step.Context[i].ToolResult {
			roundCall, roundKey = seenCaps[i].call, step.Context[i].Key
			round = toolRoundMessages(roundCall)
			data[roundKey] = jsonValue(roundCall.Result)
		} else {
			data[step.Context[i].Key] = seen[i]
		}
	}
	take := func(i int) {
		if step.Context[i].ToolResult {
			round, roundCall = nil, nil
		}
		delete(data, step.Context[i].Key)
	}
	dropped := []int{}
	for i := range step.Context {
		if required[i] || !offered(i) {
			continue
		}
		put(i)
		fitted, err := fits()
		if err != nil {
			return nil, admissions, nil, err
		}
		if !fitted {
			take(i)
			dropped = append(dropped, i)
			continue
		}
		admissions[i].Included = true
	}
	for _, i := range dropped {
		if !offered(i) {
			continue
		}
		seen[i] = ownRecalls(values[i])
		if step.Context[i].ToolResult {
			seenCaps[i] = seen[i].(*capability)
		}
		put(i)
		holders, calls := carriedRecalls(seen[i])
		withheld, fitted, err := withholdRows(holders, calls, fits)
		if err != nil {
			return nil, admissions, nil, err
		}
		if !fitted {
			take(i)
			seen[i], seenCaps[i] = values[i], caps[i]
			continue
		}
		admissions[i].Included = true
		for _, entry := range withheld {
			entry.ThisStepOnly = true
			if !slices.Contains(r.withheld, entry) {
				r.withheld = append(r.withheld, entry)
			}
		}
	}
	for i := range admissions {
		admissions[i].Hash = contextHash(seen[i], seenCaps[i])
	}
	for i, cap := range caps {
		if cap != nil && admissions[i].Included {
			cap.used = true
		}
	}
	return messages, admissions, exposedNodeIDs(data), nil
}
