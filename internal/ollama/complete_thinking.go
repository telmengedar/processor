package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/redacturl"
	"github.com/telmengedar/processor/internal/silence"
)

func (c *Client) SelectModel(ctx context.Context, modelID string) (completion.Model, error) {
	if err := completion.ModelID(modelID).Validate(); err != nil {
		return nil, completion.ErrInvalidModel
	}
	selected := *c
	selected.modelID = modelID
	if _, err := selected.modelMetadata(ctx); err != nil {
		return nil, err
	}
	return &selected, nil
}

func (c *Client) modelMetadata(ctx context.Context) (map[string]json.RawMessage, error) {
	body, err := json.Marshal(struct {
		Model string `json:"model"`
	}{c.modelID})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/show", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build model metadata request: %w", redacturl.Error(err))
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	watch := silence.Begin(ctx, c.bound())
	defer watch.End()
	resp, err := watch.Do(c.client(), req)
	if err != nil {
		return nil, fmt.Errorf("model metadata transport: %w", redacturl.Error(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %w", completion.ErrInvalidModel, &completion.StatusError{Status: resp.StatusCode})
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &completion.StatusError{Status: resp.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, fmt.Errorf("model metadata response exceeds bound or could not be read")
	}
	var response map[string]json.RawMessage
	if json.Unmarshal(raw, &response) != nil || response == nil {
		return nil, fmt.Errorf("invalid model metadata response")
	}
	return response, nil
}

func (c *Client) validateThinking(ctx context.Context, requested completion.Thinking) error {
	response, err := c.modelMetadata(ctx)
	if err != nil {
		return err
	}
	var descriptor struct {
		Values  []completion.Thinking `json:"values"`
		Default completion.Thinking   `json:"default"`
	}
	if len(response["thinking"]) == 0 || bytes.Equal(bytes.TrimSpace(response["thinking"]), []byte("null")) || json.Unmarshal(response["thinking"], &descriptor) != nil || len(descriptor.Values) == 0 || descriptor.Default.IsZero() {
		return fmt.Errorf("invalid or unavailable thinking capability descriptor")
	}
	seen := map[completion.Thinking]bool{}
	for _, value := range descriptor.Values {
		if value.IsZero() || seen[value] {
			return fmt.Errorf("invalid thinking capability values")
		}
		seen[value] = true
	}
	if !seen[descriptor.Default] {
		return fmt.Errorf("invalid thinking capability default")
	}
	if !seen[requested] {
		return fmt.Errorf("requested thinking control is not advertised by selected model")
	}
	return nil
}
