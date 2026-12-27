// Package workflow serves the read side of the workflow-graph API over the process engine's own loader and exporter.
package workflow

import "github.com/telmengedar/processor/internal/process"

// StepKind lists the body fields a step of one kind needs and forbids.
type StepKind struct {
	Kind        string   `json:"kind"`
	Description string   `json:"description"`
	Required    []string `json:"required"`
	Forbidden   []string `json:"forbidden"`
}

// BindingSource names one binding source, what it holds and where it is legal.
type BindingSource struct {
	Source       string   `json:"source"`
	Meaning      string   `json:"meaning"`
	Where        string   `json:"where"`
	Fields       []string `json:"fields"`
	ScriptedOnly bool     `json:"scriptedOnly"`
	HandlerOnly  bool     `json:"handlerOnly"`
}

// EdgeKind describes one kind of edge a definition carries.
type EdgeKind struct {
	Kind        string   `json:"kind"`
	Versions    []int    `json:"versions"`
	Fields      []string `json:"fields"`
	Roles       []string `json:"roles,omitempty"`
	Description string   `json:"description"`
}

// Limits holds the definition size bound and the deployment's context ceiling, a byte count or "none".
type Limits struct {
	DefinitionBytes int `json:"definitionBytes"`
	ContextBytes    any `json:"contextBytes"`
}

// Defaults holds what a definition's budget options take when the definition leaves them out.
type Defaults struct {
	MaxVisits     int `json:"maxVisits"`
	MaxJudgements int `json:"maxJudgements"`
	MaxDispatches int `json:"maxDispatches"`
}

// Catalogue is the set of engine facts an editing client needs.
type Catalogue struct {
	Versions         []int                      `json:"versions"`
	StepKinds        map[string][]StepKind      `json:"stepKinds"`
	BuiltinTools     []process.BuiltinTool      `json:"builtinTools"`
	DeclarationTypes []string                   `json:"declarationTypes"`
	BindingSources   map[string][]BindingSource `json:"bindingSources"`
	EdgeKinds        []EdgeKind                 `json:"edgeKinds"`
	Limits           Limits                     `json:"limits"`
	Defaults         Defaults                   `json:"defaults"`
	MemberTypes      []MemberType               `json:"memberTypes"`
	DataMembers      DataMembers                `json:"dataMembers"`
	ReferenceRules   []ReferenceRule            `json:"referenceRules"`
	TransitionRules  map[string]TransitionRules `json:"transitionRules"`
	FieldShapes      FieldShapes                `json:"fieldShapes"`
}

// NewCatalogue builds the catalogue from the engine's constants and builtin definitions.
func NewCatalogue() Catalogue {
	v1Only := []string{"model", "thinking", "exports"}
	sampling := []string{"temperature", "frequencyPenalty", "noAnswerRetry", "maxOutputTokens"}
	stepKinds := map[string][]StepKind{
		"1": {
			{Kind: "action", Required: []string{"tool"}, Forbidden: append(append([]string{"prompt", "output", "tools", "context"}, v1Only...), sampling...)},
			{Kind: "judgement", Required: []string{"prompt"}, Forbidden: append([]string{"tool", "output"}, v1Only...)},
			{Kind: "return", Required: []string{"output"}, Forbidden: append(append([]string{"tool", "prompt", "tools", "input", "context"}, v1Only...), sampling...)},
		},
		"2": {
			{Kind: "code", Required: []string{"input"}, Forbidden: []string{"tool", "prompt", "tools", "context", "output", "model", "thinking", "temperature", "frequencyPenalty", "noAnswerRetry", "maxOutputTokens"}},
			{Kind: "action", Required: []string{}, Forbidden: []string{"tool", "prompt", "tools", "context", "output", "model", "thinking", "temperature", "frequencyPenalty", "noAnswerRetry", "maxOutputTokens"}},
			{Kind: "judgement", Required: []string{}, Forbidden: []string{"tool", "prompt", "tools", "output"}},
			{Kind: "return", Required: []string{"output"}, Forbidden: []string{"tool", "prompt", "tools", "input", "context", "exports", "model", "thinking", "temperature", "frequencyPenalty", "noAnswerRetry", "maxOutputTokens"}},
		},
	}
	for _, kinds := range stepKinds {
		for i := range kinds {
			kinds[i].Description = kindDescriptions[kinds[i].Kind]
		}
	}
	rules := referenceRules()
	roles := make([]string, len(rules))
	for i, rule := range rules {
		roles[i] = rule.Role
	}
	return Catalogue{
		Versions:         []int{1, 2},
		StepKinds:        stepKinds,
		BuiltinTools:     process.BuiltinTools(),
		DeclarationTypes: []string{"string", "number", "integer", "boolean", "object", "array", "nodeRef"},
		BindingSources: map[string][]BindingSource{
			"1": {
				{Source: "input", Meaning: "what the caller sent.", Where: "any step binding", Fields: []string{"input", "output", "context"}},
				{Source: "state", Meaning: "what earlier steps returned, by step key.", Where: "any step binding", Fields: []string{"input", "output", "context"}},
			},
			"2": {
				{Source: "argument", Meaning: "what the caller sent when the run started, one value per declared input.", Where: "any step binding", Fields: []string{"input", "output", "context", "exports"}},
				{Source: "transport", Meaning: "what the step that ran just before this one exported (each step passes on only what it exports).", Where: "any step binding", Fields: []string{"input", "output", "context", "exports"}},
				{Source: "receipt", Meaning: "the last receipt this step holds, under `latest`: its own memory write, or one the step just before wrote or forwarded in its exports, so it is not always the newest write; absent otherwise.", Where: "any step binding", Fields: []string{"input", "output", "context", "exports"}},
				{Source: "result", Meaning: "what this step itself produced (the model's decision, the tool's answer or the script's result).", Where: "step exports only", Fields: []string{"exports"}},
				{Source: "local", Meaning: "the step script's working values (its input, `result`, and what the script set).", Where: "scripted step exports only", Fields: []string{"exports"}, ScriptedOnly: true},
				{Source: "exception", Meaning: "why the run stopped (error code, visits, last step).", Where: "exception handler step only", Fields: []string{"input", "output", "exports"}, HandlerOnly: true},
			},
		},
		EdgeKinds: []EdgeKind{
			{Kind: "process-transition", Versions: []int{1, 2}, Fields: []string{"name", "when", "default"}, Description: "Directed step to step edge carrying exactly one of a name, a predicate or the default marker."},
			{Kind: "process-reference", Versions: []int{2}, Fields: []string{"role"}, Roles: roles, Description: "Directed edge from a template, tool or code member into the step that uses it."},
		},
		MemberTypes:     memberTypes(),
		DataMembers:     dataMembers(),
		ReferenceRules:  rules,
		TransitionRules: map[string]TransitionRules{"1": transitionRules(stepKinds["1"], []string{}), "2": transitionRules(stepKinds["2"], []string{"name", "default"})},
		FieldShapes:     fieldShapes(),
		Limits:          Limits{DefinitionBytes: process.MaxDefinitionBytes, ContextBytes: "none"},
		Defaults:        Defaults{MaxVisits: process.DefaultMaxVisits, MaxJudgements: process.DefaultMaxJudgements, MaxDispatches: process.DefaultMaxDispatches},
	}
}
