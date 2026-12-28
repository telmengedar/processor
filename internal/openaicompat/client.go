// Package openaicompat is the model adapter for the OpenAI-compatible chat-completions protocol.
package openaicompat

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
	"github.com/telmengedar/processor/internal/openaiprofile"
	"github.com/telmengedar/processor/internal/redacturl"
	"github.com/telmengedar/processor/internal/silence"
)

// DefaultTimeout is the longest silence one model call tolerates unless WithSilenceBound sets another.
const DefaultTimeout = 5 * time.Minute

const adapterName = "openai-compat"

// ThinkingSuppression names the control this adapter sends on every request to keep the model's reasoning channel off.
const ThinkingSuppression = "reasoning_effort=none"

// ThinkingSuppressionStanding states where that control comes from, which for this adapter is the endpoint rather than the protocol.
const ThinkingSuppressionStanding = "endpoint capability, beyond the protocol"

const reasoningEffortNone = "none"

const chatCompletionsRoute = "/chat/completions"

const errorBodyBytes = 4096

const (
	recallToolName    = "recall"
	writeFileToolName = "write_file"
	readNodeToolName  = "read_node"
	noteToolName      = "write_note"
)

var _ loop.ModelPort = (*Client)(nil)

// Client is a client for the OpenAI-compatible chat-completions protocol.
type Client struct {
	profile    *openaiprofile.Profile
	baseURL    string
	modelID    string
	apiKey     string
	sampling   loop.Sampling
	httpClient *http.Client
	silence    time.Duration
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
	if in.Thinking {
		return loop.JudgeResult{}, fmt.Errorf("openaicompat: thinking=true is unsupported")
	}
	started := time.Now()
	endpoint := c.baseURL + chatCompletionsRoute

	result, requestBytes, err := c.judge(ctx, in, endpoint)
	if err != nil {
		if c.profile != nil {
			return loop.JudgeResult{}, err
		}
		return loop.JudgeResult{}, fmt.Errorf("openaicompat: model=%s endpoint=%s request=%d B elapsed=%s (silence bound %s): %w",
			c.modelID, redacturl.URL(endpoint), requestBytes,
			time.Since(started).Round(time.Millisecond), c.bound(), err)
	}
	return result, nil
}

func (c *Client) judge(ctx context.Context, in loop.JudgeInput, endpoint string) (loop.JudgeResult, int, error) {
	sampling := c.callSampling(in.Temperature)
	reqBody := chatRequest{
		Model:           c.modelID,
		Messages:        buildMessages(in),
		Stream:          true,
		StreamOptions:   &wireStreamOptions{IncludeUsage: true},
		MaxTokens:       in.MaxOutputTokens,
		ReasoningEffort: reasoningEffortNone,
		Temperature:     sampling.Temperature,
		TopP:            sampling.TopP,
	}
	if in.NoteDecisionOutput {
		reqBody.ResponseFormat = &wireResponseFormat{Type: "json_schema", JSONSchema: wireJSONSchema{Name: "note_decision", Strict: true, Schema: loop.NoteDecisionSchema()}}
	} else if in.StructuredAllowedActions != nil {
		reqBody.ResponseFormat = &wireResponseFormat{Type: "json_schema", JSONSchema: wireJSONSchema{Name: "structured_read", Strict: true, Schema: loop.StructuredReadSchema(in.StructuredAllowedActions)}}
	} else {
		reqBody.Tools = declaredTools(in.Offered)
	}

	if c.profile != nil {
		raw, err := c.profileRequest(ctx, reqBody)
		if err != nil {
			return loop.JudgeResult{}, 0, err
		}
		var wire chatResponse
		if json.Unmarshal(raw, &wire) != nil {
			return loop.JudgeResult{}, 0, errProfileUnavailable
		}
		result, err := c.judgeResult(wire, in, sampling, endpoint)
		if err != nil {
			return loop.JudgeResult{}, 0, errProfileUnavailable
		}
		return result, 0, nil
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

	wire, err := decodeCompletion(resp, in.NoteDecisionOutput || in.StructuredAllowedActions != nil, 0)
	if err != nil {
		return loop.JudgeResult{}, len(body), fmt.Errorf("decode response: %w", err)
	}

	result, err := c.judgeResult(wire, in, sampling, endpoint)
	return result, len(body), err
}

func (c *Client) judgeResult(wire chatResponse, in loop.JudgeInput, sampling loop.Sampling, endpoint string) (loop.JudgeResult, error) {
	var result loop.JudgeResult
	if in.NoteDecisionOutput || in.StructuredAllowedActions != nil {
		if len(wire.Choices) == 0 {
			return loop.JudgeResult{}, fmt.Errorf("response has no choices")
		}
		choice := wire.Choices[0]
		var content string
		if choice.Message.Content != nil {
			content = *choice.Message.Content
		}
		result = loop.JudgeResult{Answer: content, RawReason: choice.FinishReason, Reason: loop.Answered, ReasoningBytes: len(choice.Message.Reasoning), Usage: translateUsage(wire.Usage), UnofferedToolCalls: len(choice.Message.ToolCalls)}
	} else {
		translated, err := translate(wire, in.Offered)
		if err != nil {
			return loop.JudgeResult{}, err
		}
		result = translated
	}
	result.Sampling = sampling
	result.Provider = loop.Provider{Adapter: adapterName, Endpoint: redacturl.URL(endpoint)}
	return result, nil
}

func (c *Client) callSampling(temperature *float64) loop.Sampling {
	if c.profile.OmitsSampling() {
		return loop.Sampling{}
	}
	sampling := c.sampling
	if temperature != nil {
		sampling.Temperature = temperature
	}
	return sampling
}

func statusCause(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyBytes))
	if exceedsContext(resp.StatusCode, body) {
		return completion.ErrModelContextExceeded
	}
	message := string(body)
	var e wireError
	if json.Unmarshal(body, &e) == nil && e.Error.Message != "" {
		message = e.Error.Message
	}
	return fmt.Errorf("unexpected status %d: %s", resp.StatusCode, message)
}
