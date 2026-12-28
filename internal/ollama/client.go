// Package ollama is the model adapter for ollama's native chat protocol.
package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/redacturl"
	"github.com/telmengedar/processor/internal/silence"
)

// DefaultTimeout is the longest silence one model call tolerates unless WithSilenceBound sets another.
const DefaultTimeout = 5 * time.Minute

const adapterName = "ollama"

// ThinkingSuppression names the control this adapter sends by default to keep the model's reasoning channel off.
const ThinkingSuppression = "think=false"

// ThinkingSuppressionStanding states where that control comes from, which for this adapter is the chat protocol itself.
const ThinkingSuppressionStanding = "protocol key"

const thinkingOff = false

const chatRoute = "/api/chat"

const errorBodyBytes = 4096

const (
	recallToolName    = "recall"
	writeFileToolName = "write_file"
	readNodeToolName  = "read_node"
	noteToolName      = "write_note"
)

const (
	functionOpenMarker   = "<function="
	functionCloseMarker  = "</function>"
	parameterOpenMarker  = "<parameter="
	parameterCloseMarker = "</parameter>"
	markerEndMarker      = ">"
)

var _ loop.ModelPort = (*Client)(nil)

// Client is a client for ollama's native chat protocol.
type Client struct {
	baseURL       string
	modelID       string
	apiKey        string
	contextTokens map[string]int
	sampling      loop.Sampling
	httpClient    *http.Client
	silence       time.Duration
}

// NewClient builds a Client against baseURL, requesting modelID and sampling on every call, a judgement call's own temperature replacing the sampling's for that call.
func NewClient(baseURL, modelID, apiKey string, sampling loop.Sampling, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = defaultHTTPClient()
	}
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		modelID:    modelID,
		apiKey:     apiKey,
		sampling:   sampling,
		httpClient: httpClient,
	}
}

// WithModel returns a client requesting modelID with the same endpoint, credentials and sampling.
func (c *Client) WithModel(modelID string) loop.ModelPort {
	selected := *c
	selected.modelID = modelID
	return &selected
}

// WithSilenceBound returns a client that fails a call once the endpoint has sent nothing for bound.
func (c *Client) WithSilenceBound(bound time.Duration) *Client {
	selected := *c
	selected.silence = bound
	return &selected
}

func defaultHTTPClient() *http.Client {
	return &http.Client{}
}

func (c *Client) client() *http.Client {
	if c.httpClient == nil {
		return defaultHTTPClient()
	}
	return c.httpClient
}

func (c *Client) bound() time.Duration {
	if c.silence <= 0 {
		return DefaultTimeout
	}
	return c.silence
}

// Judge runs one judgement step against the endpoint.
func (c *Client) Judge(ctx context.Context, in loop.JudgeInput) (loop.JudgeResult, error) {
	started := time.Now()
	endpoint := c.baseURL + chatRoute

	result, requestBytes, err := c.judge(ctx, in, endpoint)
	if err != nil {
		return loop.JudgeResult{}, fmt.Errorf("ollama: model=%s endpoint=%s request=%d B elapsed=%s (silence bound %s): %w",
			c.modelID, redacturl.URL(endpoint), requestBytes,
			time.Since(started).Round(time.Millisecond), c.bound(), err)
	}
	return result, nil
}

func (c *Client) judge(ctx context.Context, in loop.JudgeInput, endpoint string) (loop.JudgeResult, int, error) {
	sampling := c.callSampling(in)
	reqBody := chatRequest{
		Model:    c.modelID,
		Messages: buildMessages(in),
		Stream:   true,
		Think:    in.Thinking,
		Options: wireOptions{
			NumCtx:      c.contextTokens[c.modelID],
			NumPredict:  in.MaxOutputTokens,
			Temperature: sampling.Temperature,
			TopP:        sampling.TopP,
		},
	}
	if in.NoteDecisionOutput {
		reqBody.Format = loop.NoteDecisionSchema()
	} else if in.StructuredAllowedActions != nil {
		reqBody.Format = loop.StructuredReadSchema(in.StructuredAllowedActions)
	} else {
		reqBody.Tools = declaredTools(in.Offered)
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return loop.JudgeResult{}, 0, fmt.Errorf("encode request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return loop.JudgeResult{}, len(body), fmt.Errorf("build request: %w", redacturl.Error(err))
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
		return loop.JudgeResult{}, len(body), fmt.Errorf("request failed: %w", redacturl.Error(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return loop.JudgeResult{}, len(body), statusCause(resp)
	}

	structured := in.NoteDecisionOutput || in.StructuredAllowedActions != nil
	wire, err := decodeChat(resp.Body, structured, 0)
	if err != nil {
		return loop.JudgeResult{}, len(body), fmt.Errorf("decode response: %w", err)
	}

	var result loop.JudgeResult
	if structured {
		result = loop.JudgeResult{Answer: wire.Message.Content, RawReason: wire.DoneReason, Reason: loop.Answered, ReasoningBytes: len(wire.Message.Thinking), Usage: translateUsage(wire.PromptEvalCount, wire.EvalCount), UnofferedToolCalls: len(wire.Message.ToolCalls)}
	} else {
		result = translate(wire, in.Offered)
	}
	result.Sampling = sampling
	result.Provider = loop.Provider{Adapter: adapterName, Endpoint: redacturl.URL(endpoint)}
	return result, len(body), nil
}

func (c *Client) callSampling(in loop.JudgeInput) loop.Sampling {
	sampling := c.sampling
	if in.Temperature != nil {
		sampling.Temperature = in.Temperature
	}
	return sampling
}

func statusCause(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyBytes))
	message := string(body)
	var e wireError
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		message = e.Error
	}
	if exceedsContext(resp.StatusCode, message) {
		return completion.ErrModelContextExceeded
	}
	return fmt.Errorf("unexpected status %d: %s", resp.StatusCode, message)
}
