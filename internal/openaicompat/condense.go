package openaicompat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/redacturl"
	"github.com/telmengedar/processor/internal/silence"
)

const (
	condenseFrequencyPenalty = 0.0
	condensePresencePenalty  = 0.0
)

// SentSampling is the sampling one call carried, decoded back out of the request bytes rather than restated from configuration.
type SentSampling struct {
	Temperature      *float64 `json:"temperature,omitempty"`
	TopP             *float64 `json:"topP,omitempty"`
	FrequencyPenalty float64  `json:"frequencyPenalty"`
	PresencePenalty  float64  `json:"presencePenalty"`
	MaxTokens        int      `json:"maxTokens"`
}

// CondenseResult is one condensation call's outcome, carrying the model the endpoint reported rather than the one requested.
type CondenseResult struct {
	Text         string
	FinishReason string
	Model        string
	Sampling     SentSampling
}

type condenseRequest struct {
	Model            string             `json:"model"`
	Messages         []wireMessage      `json:"messages"`
	Stream           bool               `json:"stream"`
	StreamOptions    *wireStreamOptions `json:"stream_options,omitempty"`
	MaxTokens        int                `json:"max_tokens,omitempty"`
	ReasoningEffort  string             `json:"reasoning_effort,omitempty"`
	Temperature      *float64           `json:"temperature,omitempty"`
	TopP             *float64           `json:"top_p,omitempty"`
	FrequencyPenalty float64            `json:"frequency_penalty"`
	PresencePenalty  float64            `json:"presence_penalty"`
}

// Condense runs one offline condensation call: a single user message, no tools, the repetition penalties pinned to zero, and the endpoint's reasoning channel switched off.
func (c *Client) Condense(ctx context.Context, prompt string, maxOutputTokens int) (CondenseResult, error) {
	result, _, err := c.condense(ctx, prompt, maxOutputTokens)
	return result, err
}

func (c *Client) condense(ctx context.Context, prompt string, maxOutputTokens int) (CondenseResult, bool, error) {
	configured := c.callSampling(nil)
	payload := condenseRequest{
		Model:            c.modelID,
		Messages:         []wireMessage{{Role: "user", Content: prompt}},
		Stream:           true,
		StreamOptions:    &wireStreamOptions{IncludeUsage: true},
		MaxTokens:        maxOutputTokens,
		ReasoningEffort:  reasoningEffortNone,
		Temperature:      configured.Temperature,
		TopP:             configured.TopP,
		FrequencyPenalty: condenseFrequencyPenalty,
		PresencePenalty:  condensePresencePenalty,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return CondenseResult{}, false, fmt.Errorf("openaicompat: encode condense request: %w", err)
	}

	sampling, err := decodeSentSampling(body)
	if err != nil {
		return CondenseResult{}, false, err
	}

	if c.profile != nil {
		raw, err := c.profileRequest(ctx, payload)
		if err != nil {
			return CondenseResult{Sampling: sampling}, true, err
		}
		var wire chatResponse
		if json.Unmarshal(raw, &wire) != nil {
			return CondenseResult{Sampling: sampling}, true, errProfileUnavailable
		}
		choice := wire.Choices[0]
		result := CondenseResult{FinishReason: choice.FinishReason, Model: wire.Model, Sampling: sampling}
		if choice.Message.Content != nil {
			result.Text = *choice.Message.Content
		}
		return result, true, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+chatCompletionsRoute, bytes.NewReader(body))
	if err != nil {
		return CondenseResult{}, false, fmt.Errorf("openaicompat: build request: %w", redacturl.Error(err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	watch := silence.Begin(ctx, c.bound())
	defer watch.End()
	resp, err := watch.Do(c.client(), req)
	if err != nil {
		return CondenseResult{Sampling: sampling}, true, fmt.Errorf("openaicompat: request failed: %w", redacturl.Error(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return CondenseResult{Sampling: sampling}, true, fmt.Errorf("openaicompat: unexpected status %d: %s", resp.StatusCode, readUpstreamMessage(resp.Body))
	}

	wire, err := decodeCompletion(resp, false, 0)
	if err != nil {
		return CondenseResult{Sampling: sampling}, true, fmt.Errorf("openaicompat: decode response: %w", err)
	}
	if len(wire.Choices) == 0 {
		return CondenseResult{Sampling: sampling}, true, fmt.Errorf("openaicompat: condense response has no choices")
	}

	choice := wire.Choices[0]
	result := CondenseResult{
		FinishReason: choice.FinishReason,
		Model:        wire.Model,
		Sampling:     sampling,
	}
	if choice.Message.Content != nil {
		result.Text = *choice.Message.Content
	}
	return result, true, nil
}

// Derive runs one query-derivation call on the configured sampling, returning its text and the sampling its request carried, also beside an error once the request was issued.
func (c *Client) Derive(ctx context.Context, prompt string, maxOutputTokens int, thinking bool) (loop.DeriveResult, error) {
	if thinking {
		return loop.DeriveResult{}, fmt.Errorf("openaicompat: thinking=true is unsupported")
	}
	result, sent, err := c.condense(ctx, prompt, maxOutputTokens)
	var derived loop.DeriveResult
	if sent {
		derived.Sampling = &loop.Sampling{Temperature: result.Sampling.Temperature, TopP: result.Sampling.TopP}
	}
	if err != nil {
		return derived, err
	}
	derived.Text = result.Text
	return derived, nil
}

func decodeSentSampling(body []byte) (SentSampling, error) {
	var sent condenseRequest
	if err := json.Unmarshal(body, &sent); err != nil {
		return SentSampling{}, fmt.Errorf("openaicompat: read back condense request: %w", err)
	}
	return SentSampling{
		Temperature:      sent.Temperature,
		TopP:             sent.TopP,
		FrequencyPenalty: sent.FrequencyPenalty,
		PresencePenalty:  sent.PresencePenalty,
		MaxTokens:        sent.MaxTokens,
	}, nil
}
