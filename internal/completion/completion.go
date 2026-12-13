package completion

import (
	"context"
	"encoding/json"

	"github.com/telmengedar/processor/internal/loop"
)

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type Call struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type Message struct {
	Role     string `json:"role"`
	Content  string `json:"content"`
	Calls    []Call `json:"calls,omitempty"`
	CallID   string `json:"callId,omitempty"`
	ToolName string `json:"toolName,omitempty"`
}

type Request struct {
	ResponseSchema   json.RawMessage
	Messages         []Message
	Tools            []Tool
	Thinking         Thinking
	MaxTokens        int
	Temperature      *float64
	FrequencyPenalty *float64
}

type Result struct {
	Structured   json.RawMessage
	Thinking     Thinking
	Text         string
	Calls        []Call
	FinishReason string
	// Reasoning is the endpoint's reasoning text, carried in memory for the engine to measure.
	Reasoning string
	// Temperature is the value the adapter sent, nil when none.
	Temperature      *float64
	Usage            *loop.Usage
	Provider         loop.Provider
	FrequencyPenalty *float64
}

type Model interface {
	Complete(context.Context, Request) (Result, error)
}
