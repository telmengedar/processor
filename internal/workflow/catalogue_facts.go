package workflow

// MemberType describes one member type a version 2 definition carries and the kind of body it takes.
type MemberType struct {
	Type        string `json:"type"`
	Body        string `json:"body"`
	Description string `json:"description"`
}

// DataMembers states the rule for every member type the engine has no behaviour for.
type DataMembers struct {
	Body        string   `json:"body"`
	Excluded    []string `json:"excluded"`
	Description string   `json:"description"`
}

// ReferenceTarget states how many references of one role a step of one kind takes; a missing Max is unbounded.
type ReferenceTarget struct {
	Kind       string `json:"kind"`
	Min        int    `json:"min"`
	Max        *int   `json:"max,omitempty"`
	Constraint string `json:"constraint,omitempty"`
}

// ReferenceRule states which member type a reference role comes from and which step kinds it may enter.
type ReferenceRule struct {
	Role    string            `json:"role"`
	Member  string            `json:"member"`
	Targets []ReferenceTarget `json:"targets"`
}

// TransitionRule states how many outgoing transitions a step of one kind takes; a missing Max is unbounded.
type TransitionRule struct {
	Kind        string `json:"kind"`
	Min         int    `json:"min"`
	MinWithCode int    `json:"minWithCode"`
	Max         *int   `json:"max,omitempty"`
}

// Condition describes the two parts of a transition's predicate.
type Condition struct {
	Path   string `json:"path"`
	Equals string `json:"equals"`
}

// TransitionRules states what the outgoing transitions of the steps of one version must look like.
type TransitionRules struct {
	Kinds                []TransitionRule `json:"kinds"`
	SelectorsWithCode    []string         `json:"selectorsWithCode"`
	SelectorsWithoutCode []string         `json:"selectorsWithoutCode"`
	MaxDefaults          int              `json:"maxDefaults"`
	UniqueNames          bool             `json:"uniqueNames"`
	Condition            Condition        `json:"condition"`
}

// FieldShape names the kind of value one body field holds, from a closed set, with a one-sentence description.
type FieldShape struct {
	Field       string `json:"field"`
	Shape       string `json:"shape"`
	Description string `json:"description"`
}

// FieldShapes lists the authorable body fields of version 2 steps and tools.
type FieldShapes struct {
	Step []FieldShape `json:"step"`
	Tool []FieldShape `json:"tool"`
}

const (
	bodyJSON = "json"
	bodyText = "text"
)

const codeConstraint = "the step's input is an object without a result key"
const userPromptConstraint = "every context item that is not a tool result, and the input when the step has one, is referenced by the prompt or the user prompt"

var kindDescriptions = map[string]string{
	"code":      "Runs the step's code member on its input and exports what the code returns.",
	"action":    "Runs one tool and passes its result on.",
	"judgement": "Asks the model to decide, optionally offering tools, and answers with the decision.",
	"return":    "Ends the run and answers with the declared outputs.",
}

func memberTypes() []MemberType {
	return []MemberType{
		{Type: "process-step", Body: bodyJSON, Description: "A step of the process."},
		{Type: "process-tool", Body: bodyJSON, Description: "A tool a step runs or a judgement may offer."},
		{Type: "process-prompt-template", Body: bodyText, Description: "The prompt of a judgement, with placeholders for its context."},
		{Type: "process-step-code", Body: bodyText, Description: "The code a step runs."},
		{Type: "process-tool-code", Body: bodyText, Description: "The code a tool runs."},
	}
}

func dataMembers() DataMembers {
	return DataMembers{Body: bodyText, Excluded: []string{"process"}, Description: "Any other member type is data a step may name in its context or a tool in its memory target; its body is text."}
}

func referenceRules() []ReferenceRule {
	return []ReferenceRule{
		{Role: "prompt", Member: "process-prompt-template", Targets: []ReferenceTarget{{Kind: "judgement", Min: 1, Max: new(1)}}},
		{Role: "tool", Member: "process-tool", Targets: []ReferenceTarget{
			{Kind: "action", Min: 1, Max: new(1)},
			{Kind: "judgement", Constraint: "tool names are distinct and none is the execute_selected_tool builtin"},
		}},
		{Role: "code", Member: "process-step-code", Targets: []ReferenceTarget{
			{Kind: "code", Min: 1, Max: new(1), Constraint: codeConstraint},
			{Kind: "action", Max: new(1), Constraint: codeConstraint},
			{Kind: "judgement", Max: new(1), Constraint: codeConstraint},
		}},
		{Role: "userPrompt", Member: "process-prompt-template", Targets: []ReferenceTarget{{Kind: "judgement", Max: new(1), Constraint: userPromptConstraint}}},
	}
}

func transitionRules(kinds []StepKind, withCode []string) TransitionRules {
	rules := TransitionRules{
		SelectorsWithCode:    withCode,
		SelectorsWithoutCode: []string{"when", "default"},
		MaxDefaults:          1,
		UniqueNames:          true,
		Condition: Condition{
			Path:   "Dotted keys into the step's result.",
			Equals: "The value the result at that path must equal.",
		},
	}
	for _, kind := range kinds {
		rule := TransitionRule{Kind: kind.Kind, Min: 1, MinWithCode: 1}
		if len(withCode) > 0 {
			rule.MinWithCode = 0
		}
		if kind.Kind == "return" {
			rule.Min, rule.MinWithCode, rule.Max = 0, 0, new(0)
		}
		rules.Kinds = append(rules.Kinds, rule)
	}
	return rules
}

func fieldShapes() FieldShapes {
	return FieldShapes{
		Step: []FieldShape{
			{Field: "version", Shape: "locked", Description: "The definition version the step belongs to."},
			{Field: "key", Shape: "locked", Description: "The step's name inside the definition, unique among steps."},
			{Field: "kind", Shape: "step-kind", Description: "Which kind of step this is; it decides which fields apply."},
			{Field: "input", Shape: "binding-value", Description: "The value the step works on, a binding or a literal; an object maps names to such values."},
			{Field: "output", Shape: "binding-map", Description: "What a return step answers with, one value per declared output."},
			{Field: "exports", Shape: "binding-map", Description: "Values the step adds to the transport for later steps."},
			{Field: "context", Shape: "context-list", Description: "What a judgement is shown besides its input: named nodes and values."},
			{Field: "model", Shape: "model-name", Description: "The model a judgement uses instead of the default."},
			{Field: "thinking", Shape: "thinking", Description: "How hard a judgement thinks: off, on, or a named level."},
			{Field: "temperature", Shape: "number", Description: "The sampling temperature of a judgement's calls, at least 0; absent leaves the deployment's."},
			{Field: "frequencyPenalty", Shape: "number", Description: "The frequency penalty of a judgement's calls; absent sends none, so the endpoint's default applies."},
			{Field: "noAnswerRetry", Shape: "retry-policy", Description: "Further calls only after no_answer or output_limit: positive attempts and at least one of temperature, frequencyPenalty or thinking; omitted settings stay the same."},
			{Field: "maxOutputTokens", Shape: "number", Description: "The most tokens one call of a judgement may generate, a positive integer; a call cut off there fails as output_limit, and absent sends no limit."},
		},
		Tool: []FieldShape{
			{Field: "version", Shape: "locked", Description: "The definition version the tool belongs to."},
			{Field: "name", Shape: "text", Description: "The name the model sees for the tool."},
			{Field: "description", Shape: "text", Description: "What the tool does, as the model reads it."},
			{Field: "schema", Shape: "json-schema", Description: "The JSON Schema of the arguments the tool takes."},
			{Field: "builtin", Shape: "builtin-name", Description: "The native tool this tool runs."},
			{Field: "graphRead", Shape: "graph-read-target", Description: "Where graphList reads: declared root, maximum row count and optional result byte budget."},
			{Field: "graphWrite", Shape: "graph-write-target", Description: "Where graphApply writes: declared root and allowed node types."},
			{Field: "memory", Shape: "memory-target", Description: "Where a memorize tool writes: root, anchor, node type and optional access."},
			{Field: "code", Shape: "member-reference", Description: "The process-tool-code member a tool without a builtin runs in the isolated sandbox."},
		},
	}
}
