// Package workflow serves the read side of the workflow-graph API over the process engine's own loader and exporter.
package workflow

import "github.com/telmengedar/processor/internal/process"

// StepKind lists the body fields a step of one kind needs and forbids.
type StepKind struct {
	Kind      string   `json:"kind"`
	Required  []string `json:"required"`
	Forbidden []string `json:"forbidden"`
}

// BindingSource names one binding source and where it is legal.
type BindingSource struct {
	Source string `json:"source"`
	Where  string `json:"where"`
}

// EdgeKind describes one kind of edge a definition carries.
type EdgeKind struct {
	Kind        string   `json:"kind"`
	Versions    []int    `json:"versions"`
	Fields      []string `json:"fields"`
	Roles       []string `json:"roles,omitempty"`
	Description string   `json:"description"`
}

// Limits holds the engine's hard bounds.
type Limits struct {
	Members         int `json:"members"`
	Edges           int `json:"edges"`
	DefinitionBytes int `json:"definitionBytes"`
	MaxVisitsLow    int `json:"maxVisitsLow"`
	MaxVisitsHigh   int `json:"maxVisitsHigh"`
	Judgements      int `json:"judgements"`
	Dispatches      int `json:"dispatches"`
	ContextBytes    int `json:"contextBytes"`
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
}

// NewCatalogue builds the catalogue from the engine's constants and builtin definitions.
func NewCatalogue() Catalogue {
	v1Only := []string{"model", "thinking", "exports"}
	return Catalogue{
		Versions: []int{1, 2},
		StepKinds: map[string][]StepKind{
			"1": {
				{Kind: "action", Required: []string{"tool"}, Forbidden: append([]string{"prompt", "output", "tools", "context"}, v1Only...)},
				{Kind: "judgement", Required: []string{"prompt"}, Forbidden: append([]string{"tool", "output"}, v1Only...)},
				{Kind: "return", Required: []string{"output"}, Forbidden: append([]string{"tool", "prompt", "tools", "input", "context"}, v1Only...)},
			},
			"2": {
				{Kind: "code", Required: []string{"input"}, Forbidden: []string{"tool", "prompt", "tools", "context", "output", "model", "thinking"}},
				{Kind: "action", Required: []string{}, Forbidden: []string{"tool", "prompt", "tools", "context", "output", "model", "thinking"}},
				{Kind: "judgement", Required: []string{}, Forbidden: []string{"tool", "prompt", "tools", "output"}},
				{Kind: "return", Required: []string{"output"}, Forbidden: []string{"tool", "prompt", "tools", "input", "context", "exports", "model", "thinking"}},
			},
		},
		BuiltinTools:     process.BuiltinTools(),
		DeclarationTypes: []string{"string", "number", "integer", "boolean", "object", "array", "nodeRef"},
		BindingSources: map[string][]BindingSource{
			"1": {{Source: "input", Where: "any step binding"}, {Source: "state", Where: "any step binding"}},
			"2": {
				{Source: "argument", Where: "any step binding"},
				{Source: "transport", Where: "any step binding"},
				{Source: "receipt", Where: "any step binding"},
				{Source: "result", Where: "step exports only"},
				{Source: "local", Where: "scripted step exports only"},
				{Source: "exception", Where: "exception handler step only"},
			},
		},
		EdgeKinds: []EdgeKind{
			{Kind: "process-transition", Versions: []int{1, 2}, Fields: []string{"name", "when", "default"}, Description: "Directed step to step edge carrying exactly one of a name, a predicate or the default marker."},
			{Kind: "process-reference", Versions: []int{2}, Fields: []string{"role"}, Roles: []string{"prompt", "tool", "code"}, Description: "Directed edge from a template, tool or code member into the step that uses it."},
		},
		Limits: Limits{Members: process.MaxMembers, Edges: process.MaxTransitions, DefinitionBytes: process.MaxDefinitionBytes, MaxVisitsLow: 1, MaxVisitsHigh: process.MaxVisits, Judgements: process.MaxJudgements, Dispatches: process.MaxDispatches, ContextBytes: process.MaxContextBytes},
	}
}
