package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
)

// UnsupportedVersion is the code of a Blueprint the write side does not accept because it is not version 2.
const UnsupportedVersion = "unsupported_version"

// Finding is one advisory observation, located at the Blueprint symbol it concerns.
type Finding struct {
	Symbol  string `json:"symbol"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Validation is the dry-run verdict on a Blueprint; Valid is the staged import's own answer and lint, warnings and uses never change it, and Location says where in the draft the refusal arose when the loader knows.
type Validation struct {
	Valid    bool              `json:"valid"`
	Error    *process.Error    `json:"error,omitempty"`
	Location *process.Location `json:"location,omitempty"`
	Lint     []Finding         `json:"lint"`
	Warnings []Finding         `json:"warnings"`
	Uses     Uses              `json:"uses"`
}

// Validate dry-runs b through the executor's own staged import and reports lint findings and runtime warnings; nothing is written anywhere.
func Validate(ctx context.Context, b process.Blueprint) Validation {
	catalogue := NewCatalogue()
	result := Validation{Lint: lint(b, catalogue), Warnings: warnings(b, catalogue), Uses: usesOf(b)}
	err := process.Validate(ctx, b)
	var failure *process.Error
	switch {
	case b.Version != 2:
		result.Error = &process.Error{Code: UnsupportedVersion, Message: "workflow definitions are written as version 2"}
	case errors.As(err, &failure):
		result.Error = failure
	case err != nil:
		result.Error = &process.Error{Code: "invalid_definition", Message: err.Error()}
	default:
		result.Valid = true
	}
	if where, located := process.LocationOf(err); located && b.Version == 2 {
		result.Location = &where
	}
	return result
}

func lint(b process.Blueprint, catalogue Catalogue) []Finding {
	findings := []Finding{}
	add := func(symbol, code, message string) {
		findings = append(findings, Finding{Symbol: symbol, Code: code, Message: message})
	}
	types := map[string]string{}
	for _, node := range b.Nodes {
		if !process.ValidSymbol(node.Symbol) {
			add(node.Symbol, "invalid_symbol", "a symbol starts with a letter or underscore and continues with letters, digits, underscores or hyphens")
		}
		if _, repeated := types[node.Symbol]; repeated {
			add(node.Symbol, "duplicate_symbol", "two nodes carry this symbol")
		}
		types[node.Symbol] = node.Type
	}
	if _, ok := types[b.Entry]; !ok {
		add(b.Entry, "unknown_entry", "the entry names no node")
	}
	if _, ok := types[b.Exception]; b.Exception != "" && !ok {
		add(b.Exception, "unknown_exception", "the exception handler names no node")
	}
	kinds := map[string]string{}
	for _, node := range b.Nodes {
		if step, ok := process.DraftStep(node.Body); node.Type == "process-step" && ok {
			kinds[node.Symbol] = step.Kind
		}
	}
	pairs := map[[2]string]bool{}
	for _, edge := range b.Edges {
		lintEdge(edge, catalogue.ReferenceRules, types, kinds, pairs, add)
	}
	table := catalogue.StepKinds[strconv.Itoa(max(b.Version, 1))]
	keys := map[string]bool{}
	symbols := draftSymbols(b.Nodes, 0)
	for _, node := range b.Nodes {
		if node.Type == "process-tool" {
			if tool, ok := process.DraftTool(node.Body, symbols); ok {
				lintTool(node.Symbol, tool, catalogue.BuiltinTools, add)
			}
			continue
		}
		step, ok := process.DraftStep(node.Body)
		if node.Type != "process-step" || !ok {
			continue
		}
		lintStep(node.Symbol, step, table, add)
		lintReturn(node.Symbol, step, b.Outputs, add)
		if keys[step.Key] {
			add(node.Symbol, "duplicate_step_key", "another step carries the key "+strconv.Quote(step.Key))
		} else {
			keys[step.Key] = true
		}
	}
	return findings
}

func lintEdge(edge process.DraftEdge, rules []ReferenceRule, types, kinds map[string]string, pairs map[[2]string]bool, add func(symbol, code, message string)) {
	_, fromKnown := types[edge.From]
	_, toKnown := types[edge.To]
	if !fromKnown {
		add(edge.From, "unknown_symbol", "an edge starts at a symbol no node carries")
	}
	if !toKnown {
		add(edge.To, "unknown_symbol", "an edge ends at a symbol no node carries")
	}
	if edge.From == edge.To {
		add(edge.From, "self_edge", "an edge may not connect a node to itself")
		return
	}
	pair := [2]string{min(edge.From, edge.To), max(edge.From, edge.To)}
	if pairs[pair] {
		add(edge.From, "repeated_edge_pair", "two edges connect "+edge.From+" and "+edge.To+" in either direction")
	}
	pairs[pair] = true
	if edge.Role == "" || !fromKnown {
		return
	}
	index := slices.IndexFunc(rules, func(r ReferenceRule) bool { return r.Role == edge.Role })
	switch {
	case index < 0:
		add(edge.From, "invalid_reference_role", "a reference role is prompt, tool, code or userPrompt")
	case types[edge.From] != rules[index].Member:
		add(edge.From, "invalid_reference_role", "a "+edge.Role+" reference comes from a "+rules[index].Member+" node")
	case kinds[edge.To] != "" && !slices.ContainsFunc(rules[index].Targets, func(t ReferenceTarget) bool { return t.Kind == kinds[edge.To] }):
		add(edge.From, "invalid_reference_role", "a "+edge.Role+" reference cannot enter a "+kinds[edge.To]+" step")
	}
}

func lintStep(symbol string, step process.Step, table []StepKind, add func(symbol, code, message string)) {
	body := fieldsOf(step)
	kind := step.Kind
	index := slices.IndexFunc(table, func(k StepKind) bool { return k.Kind == kind })
	if index < 0 {
		add(symbol, "unknown_step_kind", "this version has no step kind "+strconv.Quote(kind))
		return
	}
	for _, field := range table[index].Required {
		if body[field] == nil {
			add(symbol, "missing_field", "a "+kind+" step needs "+field)
		}
	}
	for _, field := range table[index].Forbidden {
		if isSet(body[field]) {
			add(symbol, "forbidden_field", "a "+kind+" step takes no "+field)
		}
	}
}

func lintReturn(symbol string, step process.Step, outputs map[string]process.Declaration, add func(symbol, code, message string)) {
	if step.Kind != "return" {
		return
	}
	keys, object := process.ReturnOutputKeys(step)
	if !object {
		return
	}
	for _, key := range keys {
		if _, declared := outputs[key]; !declared {
			add(symbol, "undeclared_output", "the output "+strconv.Quote(key)+" is not declared, so a run reaching this step fails with invalid_output")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(outputs)) {
		if !slices.Contains(keys, name) {
			add(symbol, "missing_output", "the declared output "+strconv.Quote(name)+" is not supplied, so a run reaching this step fails with invalid_output")
		}
	}
}

func lintTool(symbol string, tool process.Tool, builtins []process.BuiltinTool, add func(symbol, code, message string)) {
	body := fieldsOf(tool)
	name := tool.Builtin
	index := slices.IndexFunc(builtins, func(t process.BuiltinTool) bool { return t.Name == name })
	if index < 0 {
		return
	}
	for _, field := range builtins[index].Required {
		if body[field] == nil {
			add(symbol, "missing_field", "a "+name+" tool needs "+field)
		}
	}
	for _, field := range builtins[index].Forbidden {
		if body[field] != nil {
			add(symbol, "forbidden_field", "a "+name+" tool takes no "+field)
		}
	}
}

func warnings(b process.Blueprint, catalogue Catalogue) []Finding {
	found := []Finding{}
	symbols := draftSymbols(b.Nodes, 0)
	shifted := draftSymbols(b.Nodes, referenceShift)
	for _, node := range b.Nodes {
		switch node.Type {
		case "process-tool":
			tool, ok := process.DraftTool(node.Body, symbols)
			moved, _ := process.DraftTool(node.Body, shifted)
			index := slices.IndexFunc(catalogue.BuiltinTools, func(t process.BuiltinTool) bool { return t.Name == tool.Builtin })
			if !ok || index < 0 {
				continue
			}
			builtin := catalogue.BuiltinTools[index]
			if builtin.NeedsCaller {
				found = append(found, Finding{Symbol: node.Symbol, Code: "needs_caller", Message: builtin.Name + " needs a caller and fails under /process-runs"})
			}
			if builtin.OperatorOnly {
				found = append(found, Finding{Symbol: node.Symbol, Code: "operator_only", Message: builtin.Name + " grants nothing outside the operator scope"})
			}
			if builtin.Effectful {
				effect := " writes to the graph when the process runs" + memoryTarget(tool, moved, b.Nodes)
				if builtin.Name == "outbound_record" {
					effect = " sends a record to an outside receiver when the process runs"
				}
				found = append(found, Finding{Symbol: node.Symbol, Code: "effectful", Message: builtin.Name + effect})
			}
		case "process-step":
			if step, ok := process.DraftStep(node.Body); ok {
				if step.Model != "" {
					found = append(found, Finding{Symbol: node.Symbol, Code: "model_unverified", Message: "validation does not check that the provider offers the named model"})
				}
				if greedyRetry(step) {
					found = append(found, Finding{Symbol: node.Symbol, Code: "greedy_retry", Message: "noAnswerRetry repeats the same sampling at temperature 0; when the step temperature is omitted this depends on the deployment default"})
				}
			}
		}
	}
	return found
}

const referenceShift = 1 << 32

func memoryTarget(tool, moved process.Tool, nodes []process.DraftNode) string {
	if tool.GraphWrite != nil && moved.GraphWrite != nil && moved.GraphWrite.Root-tool.GraphWrite.Root == referenceShift {
		return ", under " + nodes[tool.GraphWrite.Root-1].Symbol + " with declared node types"
	}
	if tool.Memory == nil {
		return ""
	}
	root, anchor := tool.Memory.Root, tool.Memory.Anchor
	if moved.Memory.Root-root != referenceShift || moved.Memory.Anchor-anchor != referenceShift {
		return ""
	}
	return ", under " + nodes[root-1].Symbol + " anchored at " + nodes[anchor-1].Symbol
}

func draftSymbols(nodes []process.DraftNode, shift int64) func(string) (int64, bool) {
	return func(symbol string) (int64, bool) {
		index := slices.IndexFunc(nodes, func(n process.DraftNode) bool { return n.Symbol == symbol })
		return int64(index+1) + shift, index >= 0
	}
}

func fieldsOf(member any) map[string]any {
	encoded, _ := json.Marshal(member)
	var fields map[string]any
	_ = json.Unmarshal(encoded, &fields)
	return fields
}

func isSet(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return v != ""
	case float64:
		return v != 0
	case []any:
		return len(v) > 0
	}
	return true
}

func greedyRetry(step process.Step) bool {
	retry := step.NoAnswerRetry
	if retry == nil {
		return false
	}
	temperature := step.Temperature
	if retry.Temperature != nil {
		temperature = retry.Temperature
	}
	if temperature == nil || *temperature != 0 || step.Temperature != nil && *step.Temperature != 0 {
		return false
	}
	thinking := step.Thinking
	if thinking.IsZero() {
		thinking = completion.BoolThinking(false)
	}
	return (retry.FrequencyPenalty == nil || reflect.DeepEqual(retry.FrequencyPenalty, step.FrequencyPenalty)) && (retry.Thinking.IsZero() || retry.Thinking == thinking)
}
