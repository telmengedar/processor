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
)

// Explicit controls require exact advertised membership to prevent provider
// fallback (including unsupported OFF becoming an enabled lowest level).
// Omitted controls never enter this path; legacy Judge is unchanged.
func (c *Client) validateThinking(ctx context.Context, requested completion.Thinking) error {
	body, err := json.Marshal(struct {
		Model string `json:"model"`
	}{c.modelID})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/show", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build thinking capability request: %w", redacturl.Error(err))
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("thinking capability transport: %w", redacturl.Error(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("thinking capability status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return fmt.Errorf("thinking capability response exceeds bound or could not be read")
	}
	var response struct {
		Thinking json.RawMessage `json:"thinking"`
	}
	if json.Unmarshal(raw, &response) != nil {
		return fmt.Errorf("invalid thinking capability response")
	}
	var descriptor struct {
		Values  []completion.Thinking `json:"values"`
		Default completion.Thinking   `json:"default"`
	}
	if len(response.Thinking) == 0 || bytes.Equal(bytes.TrimSpace(response.Thinking), []byte("null")) || json.Unmarshal(response.Thinking, &descriptor) != nil || len(descriptor.Values) == 0 || descriptor.Default.IsZero() {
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
		return fmt.Errorf("requested thinking control is not advertised by configured model")
	}
	return nil
}
