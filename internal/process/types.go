package process

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

const MaxDefinitionBytes = 1 << 20
const DefaultMaxVisits = 32
const DefaultMaxJudgements = 8
const DefaultMaxDispatches = 16

func orDefault(n, fallback int) int {
	if n == 0 {
		return fallback
	}
	return n
}

func contextCeiling(deployment, definition int) int {
	return min(orDefault(deployment, math.MaxInt), orDefault(definition, math.MaxInt))
}

type Graph interface {
	Node(context.Context, int64, loop.Filter) (loop.Anchor, bool, error)
	Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error)
	FindNodes(context.Context, string, string) ([]loop.Anchor, error)
	Links(context.Context, int64) ([]Edge, error)
}

type Edge struct {
	Source   int64  `json:"sourceId"`
	Target   int64  `json:"targetId"`
	LinkType string `json:"linkType"`
	Context  string `json:"context"`
}

type Member struct {
	ID     int64  `json:"id"`
	SHA256 string `json:"sha256"`
}

type Declaration struct {
	Type     string `json:"type"`
	NodeType string `json:"nodeType,omitempty"`
	Disclose bool   `json:"disclose,omitempty"`
}

type Definition struct {
	ContextBytes      int                    `json:"contextBytes,omitempty"`
	MaxVisits         int                    `json:"maxVisits,omitempty"`
	MaxJudgements     int                    `json:"maxJudgements,omitempty"`
	MaxDispatches     int                    `json:"maxDispatches,omitempty"`
	Exception         int64                  `json:"exception,omitempty"`
	Version           int                    `json:"version"`
	Entry             int64                  `json:"entry"`
	Inputs            map[string]Declaration `json:"inputs"`
	Outputs           map[string]Declaration `json:"outputs"`
	Members           []Member               `json:"members"`
	TransitionsSHA256 string                 `json:"transitionsSha256"`
}

type ContextItem struct {
	Key        string `json:"key"`
	Value      any    `json:"value,omitempty"`
	Node       int64  `json:"node,omitempty"`
	Required   bool   `json:"required"`
	ToolResult bool   `json:"toolResult,omitempty"`
}

type RetryPolicy struct {
	Attempts         int                 `json:"attempts"`
	Temperature      *float64            `json:"temperature,omitempty"`
	FrequencyPenalty *float64            `json:"frequencyPenalty,omitempty"`
	Thinking         completion.Thinking `json:"thinking,omitzero"`
}

type Attempt struct {
	Temperature      *float64            `json:"temperature,omitempty"`
	FrequencyPenalty *float64            `json:"frequencyPenalty,omitempty"`
	Thinking         completion.Thinking `json:"thinking,omitzero"`
	Usage            *loop.Usage         `json:"usage,omitempty"`
	FinishReason     string              `json:"finishReason,omitempty"`
	ReasoningBytes   *int                `json:"reasoningBytes,omitempty"`
	Outcome          string              `json:"outcome"`
	ReasoningRepeat  *Repeat             `json:"reasoningRepeat,omitempty"`
}

type Step struct {
	NoAnswerRetry    *RetryPolicy        `json:"noAnswerRetry,omitempty"`
	Version          int                 `json:"version"`
	Thinking         completion.Thinking `json:"thinking,omitzero"`
	Model            completion.ModelID  `json:"model,omitempty"`
	Temperature      *float64            `json:"temperature,omitempty"`
	FrequencyPenalty *float64            `json:"frequencyPenalty,omitempty"`
	MaxOutputTokens  *int                `json:"maxOutputTokens,omitempty"`
	Key              string              `json:"key"`
	Kind             string              `json:"kind"`
	Input            any                 `json:"input,omitempty"`
	Context          []ContextItem       `json:"context,omitempty"`
	Tools            []int64             `json:"tools,omitempty"`
	Prompt           string              `json:"prompt,omitempty"`
	Tool             int64               `json:"tool,omitempty"`
	Output           any                 `json:"output,omitempty"`
	Exports          any                 `json:"exports,omitempty"`
	templateID       int64
	userTemplateID   int64
	userPrompt       string
	codeID           int64
}

type Tool struct {
	GraphRead   *GraphReadScope  `json:"graphRead,omitempty"`
	Version     int              `json:"version"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Schema      Schema           `json:"schema"`
	Builtin     string           `json:"builtin,omitempty"`
	GraphWrite  *GraphWriteScope `json:"graphWrite,omitempty"`
	Memory      *MemoryTarget    `json:"memory,omitempty"`
	Code        int64            `json:"code,omitempty"`
	source      string
}

type Predicate struct {
	Path   string `json:"path"`
	Equals any    `json:"equals"`
}

type Transition struct {
	Name    string     `json:"name,omitempty"`
	Kind    string     `json:"kind"`
	When    *Predicate `json:"when,omitempty"`
	Default bool       `json:"default,omitempty"`
}

type Snapshot struct {
	ID         int64
	Name       string
	Hash       string
	Definition Definition
	Steps      map[int64]Step
	Tools      map[int64]Tool
	Nodes      map[int64]loop.Anchor
	Hashes     map[int64]string
	Edges      map[int64][]Edge
	References []Edge
}

type Request struct {
	ProcessID int64          `json:"processId,omitempty"`
	Process   string         `json:"process,omitempty"`
	Arguments map[string]any `json:"arguments"`
	Model     *string        `json:"model,omitempty"`
}

type Identity struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Hash string `json:"hash"`
}

type Admission struct {
	Key      string `json:"key"`
	Node     int64  `json:"node,omitempty"`
	Hash     string `json:"hash"`
	Included bool   `json:"included"`
}

// Withheld names recall material left out; without StillShown the judge did not get the exact text, which may not mean it knew nothing of it.
type Withheld struct {
	ID           int64  `json:"id"`
	Part         string `json:"part"`
	Bytes        int    `json:"bytes"`
	StillShown   bool   `json:"stillShown,omitempty"`
	ThisStepOnly bool   `json:"thisStepOnly,omitempty"`
	text         string
}

type Trace struct {
	Attempts         []Attempt           `json:"attempts,omitempty"`
	Thinking         completion.Thinking `json:"thinking,omitzero"`
	Script           []ScriptPhase       `json:"script,omitempty"`
	Exception        bool                `json:"exception,omitempty"`
	Ordinal          int                 `json:"ordinal"`
	StepID           int64               `json:"stepId"`
	Key              string              `json:"key"`
	Kind             string              `json:"kind"`
	Hash             string              `json:"hash"`
	InputHash        string              `json:"inputHash"`
	Context          []Admission         `json:"context"`
	Offered          []int64             `json:"offered"`
	Outcome          string              `json:"outcome"`
	Error            *Error              `json:"error,omitempty"`
	Edge             *Edge               `json:"edge,omitempty"`
	Usage            *loop.Usage         `json:"usage,omitempty"`
	FinishReason     string              `json:"finishReason,omitempty"`
	ReasoningBytes   *int                `json:"reasoningBytes,omitempty"`
	Temperature      *float64            `json:"temperature,omitempty"`
	ReasoningRepeat  *Repeat             `json:"reasoningRepeat,omitempty"`
	Provider         *loop.Provider      `json:"provider,omitempty"`
	Model            string              `json:"model,omitempty"`
	ModelSource      string              `json:"modelSource,omitempty"`
	ElapsedMS        int64               `json:"elapsedMs"`
	TemplateHash     string              `json:"templateHash,omitempty"`
	UserTemplateHash string              `json:"userTemplateHash,omitempty"`
	TransportHash    string              `json:"transportHash,omitempty"`
	Receipts         []MemoryReceipt     `json:"receipts,omitempty"`
	Recalled         []int64             `json:"recalled,omitzero"`
	Repair           *MemoryResult       `json:"repair,omitempty"`
	Withheld         []Withheld          `json:"withheld,omitempty"`
	FrequencyPenalty *float64            `json:"frequencyPenalty,omitempty"`
}

type MemoryTarget struct {
	Root   int64  `json:"root"`
	Type   string `json:"type"`
	Anchor int64  `json:"anchor"`
	Access *int   `json:"access,omitempty"`
}

type MemoryRequest struct {
	Target MemoryTarget
	Text   string
	About  int64
}

type MemoryResult struct {
	State       string `json:"state"`
	NodeID      int64  `json:"nodeId,omitempty"`
	ContentHash string `json:"contentHash,omitempty"`
	Confirmed   bool   `json:"confirmed"`
}

type MemoryWriter interface {
	Memorize(context.Context, MemoryRequest) (MemoryResult, error)
}

type MemoryReceipt struct {
	Operation   string `json:"operation"`
	NodeID      int64  `json:"nodeId"`
	ContentHash string `json:"contentHash"`
	StepID      int64  `json:"stepId"`
	Visit       int    `json:"visit"`
}

type Response struct {
	Process Identity       `json:"process"`
	Status  string         `json:"status"`
	Output  map[string]any `json:"output,omitempty"`
	Trace   []Trace        `json:"trace"`
	Error   *Error         `json:"error,omitempty"`
}

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`

	member      int64
	where       Location
	violation   string
	submitted   string
	cause       string
	modelStatus int
}

// Location names where in a draft a refusal arose; each part is set only when the loader knows it.
type Location struct {
	Symbol      string `json:"symbol,omitempty"`
	Field       string `json:"field,omitempty"`
	Declaration string `json:"declaration,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Location reports where in the draft the loader was looking when it refused, and false when the refusal concerns the draft as a whole.
func (e *Error) Location() (Location, bool) { return e.where, e.where != Location{} }

func (e *Error) at(member int64, field string) *Error {
	e.member, e.where.Field = member, field
	return e
}

func (e *Error) declaring(name string) *Error {
	e.where.Declaration = name
	return e
}

func failure(code, message string) *Error {
	if len(message) > 512 {
		message = message[:512]
	}
	return &Error{Code: code, Message: message}
}

type Engine struct {
	// GraphListResultBytesCeiling bounds authored listing result bytes; zero uses 1 MiB.
	GraphListResultBytesCeiling int
	caller                      *callerTask
	scope                       *taskScope
	Operator                    *Operator
	Graph                       Graph
	Model                       completion.Model
	Python                      Python
	// ContextBytes is the deployment's byte ceiling on the context of every run; zero sets none.
	ContextBytes int
	// RunBound is the deadline a deployment sets on one run; zero leaves the run without one.
	RunBound time.Duration
}

type selectedCall struct {
	grounding *groundExecution
	StepID    int64
	ToolID    int64
	Arguments map[string]any
	Call      completion.Call
	Text      string
	Allowed   []int64
	Result    json.RawMessage
	observed  any
	Exposed   []int64
}

// Repeat is the length and count of the unit repeating at the end of a reasoning.
type Repeat struct {
	Unit  int `json:"unit"`
	Count int `json:"count"`
}
