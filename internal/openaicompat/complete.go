package openaicompat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/redacturl"
	"github.com/telmengedar/processor/internal/silence"
)

const completionBytes = 1 << 20

type completeMessage struct {
	Role    string         `json:"role"`
	Content string         `json:"content"`
	Calls   []wireToolCall `json:"tool_calls,omitempty"`
	CallID  string         `json:"tool_call_id,omitempty"`
}

func (c *Client) ModelID() string { return c.modelID }

func (c *Client) Complete(ctx context.Context, in completion.Request) (completion.Result, error) {
	if err := in.Thinking.Validate(); err != nil {
		return completion.Result{}, err
	}
	if c.profile != nil && !in.Thinking.IsZero() {
		return completion.Result{}, fmt.Errorf("explicit thinking is unsupported for profiled OpenAI requests")
	}
	if !in.Thinking.IsZero() && in.Thinking != completion.BoolThinking(false) {
		return completion.Result{}, fmt.Errorf("explicit enabled or named thinking is unsupported")
	}
	messages := make([]completeMessage, 0, len(in.Messages))
	for _, m := range in.Messages {
		w := completeMessage{Role: m.Role, Content: m.Content, CallID: m.CallID}
		for _, call := range m.Calls {
			w.Calls = append(w.Calls, wireToolCall{ID: call.ID, Type: "function", Function: wireFunctionCall{Name: call.Name, Arguments: string(call.Arguments)}})
		}
		messages = append(messages, w)
	}
	tools := make([]wireTool, 0, len(in.Tools))
	for _, tool := range in.Tools {
		tools = append(tools, wireTool{Type: "function", Function: wireFunction{Name: tool.Name, Description: tool.Description, Parameters: tool.Parameters}})
	}
	temperature := c.sampling.Temperature
	if in.Temperature != nil {
		temperature = in.Temperature
	}
	payload := struct {
		Model           string             `json:"model"`
		Messages        []completeMessage  `json:"messages"`
		Stream          bool               `json:"stream"`
		StreamOptions   *wireStreamOptions `json:"stream_options,omitempty"`
		Tools           []wireTool         `json:"tools,omitempty"`
		MaxTokens       int                `json:"max_tokens,omitempty"`
		ReasoningEffort string             `json:"reasoning_effort"`
		Temperature     *float64           `json:"temperature,omitempty"`
		TopP            *float64           `json:"top_p,omitempty"`

		FrequencyPenalty *float64 `json:"frequency_penalty,omitempty"`
	}{c.modelID, messages, true, &wireStreamOptions{IncludeUsage: true}, tools, in.MaxTokens, reasoningEffortNone, temperature, c.sampling.TopP, in.FrequencyPenalty}
	var wire chatResponse
	if c.profile != nil {
		raw, err := c.profileRequest(ctx, payload)
		if err != nil {
			return completion.Result{}, err
		}
		if json.Unmarshal(raw, &wire) != nil {
			return completion.Result{}, errProfileUnavailable
		}
	} else {
		body, err := json.Marshal(payload)
		if err != nil {
			return completion.Result{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+chatCompletionsRoute, bytes.NewReader(body))
		if err != nil {
			return completion.Result{}, fmt.Errorf("build completion request: %w", redacturl.Error(err))
		}
		req.Header.Set("Content-Type", "application/json")
		if c.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+c.apiKey)
		}
		watch := silence.Begin(ctx, c.bound())
		defer watch.End()
		resp, err := watch.Do(c.client(), req)
		if err != nil {
			return completion.Result{}, fmt.Errorf("completion transport: %w", redacturl.Error(err))
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			if resp.StatusCode == http.StatusBadRequest {
				if body, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyBytes)); exceedsContext(resp.StatusCode, body) {
					return completion.Result{}, completion.ErrModelContextExceeded
				}
			}
			return completion.Result{}, fmt.Errorf("completion status %d", resp.StatusCode)
		}
		if wire, err = decodeCompletion(resp, false, completionBytes); err != nil {
			return completion.Result{}, fmt.Errorf("decode completion: %w", err)
		}
	}
	if len(wire.Choices) == 0 {
		return completion.Result{}, fmt.Errorf("completion has no choices")
	}
	choice := wire.Choices[0]
	result := completion.Result{Thinking: completion.BoolThinking(false), Reasoning: choice.Message.Reasoning, Temperature: temperature, FrequencyPenalty: in.FrequencyPenalty, FinishReason: choice.FinishReason, Usage: translateUsage(wire.Usage), Provider: loop.Provider{Adapter: adapterName, Endpoint: redacturl.URL(c.baseURL + chatCompletionsRoute)}}
	if c.profile != nil {
		result.Thinking = completion.Thinking{}
	}
	if choice.Message.Content != nil {
		result.Text = *choice.Message.Content
	}
	for _, call := range choice.Message.ToolCalls {
		result.Calls = append(result.Calls, completion.Call{ID: call.ID, Name: call.Function.Name, Arguments: json.RawMessage(call.Function.Arguments)})
	}
	return result, nil
}
