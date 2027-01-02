package openaicompat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/openaiprofile"
	"github.com/telmengedar/processor/internal/silence"
)

var errProfileUnavailable = errors.New("profiled model request unavailable")

func (c *Client) profileRequest(ctx context.Context, payload any) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, errProfileUnavailable
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil, errProfileUnavailable
	}
	delete(fields, "reasoning_effort")
	if c.profile.ReasoningEffort() != "" {
		fields["reasoning_effort"], _ = json.Marshal(c.profile.ReasoningEffort())
	}
	delete(fields, "stream_options")
	fields["stream"] = json.RawMessage("false")
	metadata := c.profile.RequestMetadata(completion.Correlation(ctx))
	if len(metadata) > 0 {
		fields["metadata"], _ = json.Marshal(metadata)
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return nil, errProfileUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+chatCompletionsRoute, bytes.NewReader(body))
	if err != nil {
		return nil, errProfileUnavailable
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
		return nil, profileFailure(watch)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if err = c.profileResponseError(resp.StatusCode, resp.Body); err == errProfileUnavailable {
			if silent := watch.Fired(); silent != nil {
				return nil, silent
			}
			return nil, fmt.Errorf("%w: %w", err, &completion.StatusError{Status: resp.StatusCode})
		}
		return nil, err
	}
	raw, err = io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return nil, profileFailure(watch)
	}
	if len(raw) > 1<<20 || openaiprofile.ValidateJSON(raw, true) != nil {
		return nil, errProfileUnavailable
	}
	var wire chatResponse
	if json.Unmarshal(raw, &wire) != nil || len(wire.Choices) != 1 {
		return nil, errProfileUnavailable
	}
	var shape struct {
		Choices []struct {
			Message map[string]json.RawMessage `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &shape) != nil || shape.Choices[0].Message == nil {
		return nil, errProfileUnavailable
	}
	switch wire.Choices[0].FinishReason {
	case "stop", "tool_calls", "length":
	case "content_filter":
		return nil, completion.ErrModelReplyRefused
	default:
		return nil, errProfileUnavailable
	}
	return raw, nil
}

func profileFailure(watch *silence.Watch) error {
	if silent := watch.Fired(); silent != nil {
		return silent
	}
	return errProfileUnavailable
}

func (c *Client) profileResponseError(status int, body io.Reader) error {
	raw, err := io.ReadAll(io.LimitReader(body, errorBodyBytes+1))
	if err != nil || len(raw) > errorBodyBytes || openaiprofile.ValidateJSON(raw, true) != nil {
		return errProfileUnavailable
	}
	var envelope struct {
		Error struct {
			Code *string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Error.Code == nil {
		return errProfileUnavailable
	}
	switch c.profile.RefusalClass(status, *envelope.Error.Code) {
	case "budget_refused":
		return completion.ErrModelBudgetRefused
	case "rate_limited":
		return completion.ErrModelRateLimited
	}
	if exceedsContext(status, raw) {
		return completion.ErrModelContextExceeded
	}
	return errProfileUnavailable
}
