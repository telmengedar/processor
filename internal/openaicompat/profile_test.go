package openaicompat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/openaiprofile"
)

func profileForTest(t *testing.T, raw string) *openaiprofile.Profile {
	t.Helper()
	p, err := openaiprofile.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOpenAIProfileStrictConfiguration(t *testing.T) {
	for i, raw := range []string{
		"", "null", "[]", "{}", `{"version":2}`, `{"version":1.0}`, `{"version":"1"}`, `{"Version":1}`,
		`{"version":1,"version":1}`, `{"version":1,"extra":"secret"}`, `{"version":1} {}`,
		`{"version":1,"auth":null}`, `{"version":1,"auth":"dummy"}`, `{"version":1,"metadata":null}`,
		`{"version":1,"metadata":{"": "x"}}`, `{"version":1,"metadata":{"x":null}}`, `{"version":1,"metadata":{"x":1}}`, `{"version":1,"metadata":{"x":"a","x":"b"}}`,
		`{"version":1,"correlationKey":" "}`, `{"version":1,"correlationKey":null}`, `{"version":1,"correlationKey":"call","metadata":{"call":"static"}}`,
		`{"version":1,"reasoningEffort":""}`, `{"version":1,"reasoningEffort":" x"}`, `{"version":1,"reasoningEffort":"x\n"}`, `{"version":1,"reasoningEffort":false}`,
		`{"version":1,"sampling":null}`, `{"version":1,"sampling":""}`, `{"version":1,"sampling":"omit"}`, `{"version":1,"sampling":"None"}`, `{"version":1,"sampling":false}`, `{"version":1,"sampling":{"temperature":0}}`, `{"version":1,"Sampling":"none"}`,
		`{"version":1,"refusals":null}`, `{"version":1,"refusals":[{"status":399,"code":"x","class":"rate_limited"}]}`,
		`{"version":1,"refusals":[{"status":600,"code":"x","class":"rate_limited"}]}`,
		`{"version":1,"refusals":[{"status":429,"code":" ","class":"rate_limited"}]}`,
		`{"version":1,"refusals":[{"status":429,"code":"x","class":"specific-provider"}]}`,
		`{"version":1,"refusals":[{"status":429,"code":"x","class":"rate_limited","unknown":true}]}`,
		`{"version":1,"refusals":[{"status":429,"Code":"x","class":"rate_limited"}]}`,
		`{"version":1,"refusals":[{"status":429,"code":"x","class":"rate_limited"},{"status":429,"code":"x","class":"budget_refused"}]}`,
		"{\"version\":1,\"metadata\":{\"x\":\"\xff\"}}",
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, err := openaiprofile.Parse(raw)
			if err == nil || p != nil || err.Error() != "invalid OpenAI profile" {
				t.Fatalf("invalid profile accepted: %v", err)
			}
		})
	}
	for _, raw := range []string{`{"version":1}`, `{"version":1,"reasoningEffort":null}`, `{"version":1,"metadata":{},"refusals":[]}`, `{"version":1,"sampling":"none"}`, `{"version":1,"metadata":{"A":"a","a":"b"},"reasoningEffort":"literal-effort"}`} {
		profileForTest(t, raw)
	}
}

func TestOpenAIProfileNoAuthAndEndpointValidation(t *testing.T) {
	for _, tc := range []struct{ profile, endpoint, key string }{
		{`{"version":1,"auth":"none"}`, "https://example.invalid/v1", "secret"},
		{`{"version":1,"auth":"bearer"}`, "https://example.invalid/v1", ""},
		{`{"version":1}`, "https://example.invalid/v1", "secret\n"},
		{`{"version":1}`, "https://user:secret@example.invalid/v1", ""},
		{`{"version":1}`, "https://example.invalid/v1?secret=yes", ""},
		{`{"version":1}`, "https://example.invalid/v1#secret", ""},
		{`{"version":1}`, "https://example.invalid/v1#", ""},
		{`{"version":1}`, "https://example.invalid/v1?", ""},
		{`{"version":1}`, "file:///secret", ""},
	} {
		p := profileForTest(t, tc.profile)
		_, err := NewClient(tc.endpoint, "model", tc.key, loop.Sampling{}, &http.Client{Transport: profileTransport(func(*http.Request) (*http.Response, error) { t.Fatal("configuration reached HTTP"); return nil, nil })}).WithProfile(p)
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "example.invalid") {
			t.Fatalf("invalid configuration: %v", err)
		}
	}
}

func TestOpenAIProfileAllCallSitesMetadataThinkingAndTransport(t *testing.T) {
	for _, effort := range []string{"", ",\"reasoningEffort\":null", ",\"reasoningEffort\":\"none\"", ",\"reasoningEffort\":\"literal-effort\""} {
		for _, auth := range []string{"none", "bearer", ""} {
			key := ""
			if auth != "none" {
				key = "synthetic-key"
			}
			authJSON := ""
			if auth != "" {
				authJSON = `,"auth":"` + auth + `"`
			}
			p := profileForTest(t, `{"version":1,"metadata":{"label":"{{literal}} ü","revision":"v1"},"correlationKey":"call"`+effort+authJSON+`}`)
			seen := map[string]bool{}
			client := &http.Client{Timeout: 321 * time.Millisecond, Transport: profileTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != "https://configured.invalid/service/chat/completions" {
					t.Fatal("wrong configured endpoint")
				}
				if key == "" && r.Header.Get("Authorization") != "" || key != "" && r.Header.Get("Authorization") != "Bearer "+key {
					t.Fatal("wrong auth")
				}
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Fatal("bad request")
				}
				if body["stream"] != false || body["stream_options"] != nil || body["model"] != "opaque-configured-model" {
					t.Fatal("lost request policy")
				}
				want := any(nil)
				if strings.Contains(effort, `"none"`) {
					want = "none"
				}
				if strings.Contains(effort, `"literal-effort"`) {
					want = "literal-effort"
				}
				if body["reasoning_effort"] != want {
					t.Fatal("wrong effort semantics")
				}
				meta := body["metadata"].(map[string]any)
				id := meta["call"].(string)
				if meta["label"] != "{{literal}} ü" || meta["revision"] != "v1" || len(meta) != 3 || id == "" || seen[id] {
					t.Fatal("metadata/correlation changed")
				}
				seen[id] = true
				return profileResponse(200, `{"model":"reported-model","choices":[{"finish_reason":"stop","message":{"content":"reply","reasoning":"reasoning"}}],"usage":{"prompt_tokens":12}}`), nil
			})}
			c, err := NewClient("https://configured.invalid/service", "opaque-configured-model", key, loop.Sampling{}, client).WithProfile(p)
			if err != nil || c.httpClient.Timeout != client.Timeout || client.CheckRedirect != nil {
				t.Fatal("injected transport/timeout changed")
			}
			in := completion.Request{Messages: []completion.Message{{Role: "user", Content: "no metadata authority"}}}
			result, err := c.Complete(context.Background(), in)
			if err != nil || result.Text != "reply" || !result.Thinking.IsZero() || result.Usage != nil {
				t.Fatalf("native result: %+v %v", result, err)
			}
			if _, err := c.Judge(context.Background(), loop.JudgeInput{}); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Judge(context.Background(), loop.JudgeInput{StructuredAllowedActions: []string{"answer"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Condense(context.Background(), "prompt", 0); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Derive(context.Background(), "prompt", 0, false); err != nil {
				t.Fatal(err)
			}
			before := len(seen)
			for _, thinking := range []completion.Thinking{completion.BoolThinking(false), completion.BoolThinking(true), completion.NamedThinking("none")} {
				in.Thinking = thinking
				if _, err := c.Complete(context.Background(), in); err == nil {
					t.Fatal("explicit thinking accepted")
				}
			}
			if _, err := c.Judge(context.Background(), loop.JudgeInput{Thinking: true}); err == nil {
				t.Fatal("legacy thinking accepted")
			}
			if _, err := c.Derive(context.Background(), "prompt", 0, true); err == nil {
				t.Fatal("derive thinking accepted")
			}
			if len(seen) != before || before != 5 {
				t.Fatal("unsupported thinking reached HTTP")
			}
			if strings.Contains(fmt.Sprintf("%v %#v", p, p), "literal") {
				t.Fatal("profile exported metadata")
			}
		}
	}
}

func TestOpenAIProfileRefusalClassificationAndSafeErrors(t *testing.T) {
	p := profileForTest(t, `{"version":1,"refusals":[{"status":429,"code":"budget-code","class":"budget_refused"},{"status":429,"code":"rate-code","class":"rate_limited"}]}`)
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"budget", `{"error":{"code":"budget-code","message":"synthetic-private"}}`, 429, completion.ErrModelBudgetRefused},
		{"rate", `{"error":{"code":"rate-code"}}`, 429, completion.ErrModelRateLimited},
		{"context", `{"error":{"code":"context_length_exceeded"}}`, 400, completion.ErrModelContextExceeded},
		{"wrong status", `{"error":{"code":"budget-code"}}`, 503, errProfileUnavailable},
		{"wrong code", `{"error":{"code":"unknown"}}`, 429, errProfileUnavailable},
		{"duplicate", `{"error":{"code":"x","code":"budget-code"}}`, 429, errProfileUnavailable},
		{"alias", `{"error":{"code":"x","Code":"budget-code"}}`, 429, errProfileUnavailable},
		{"single alias", `{"Error":{"code":"budget-code"}}`, 429, errProfileUnavailable},
		{"null", `{"error":{"code":null}}`, 429, errProfileUnavailable},
		{"typed", `{"error":{"code":9}}`, 429, errProfileUnavailable},
		{"trailing", `{"error":{"code":"budget-code"}} {}`, 429, errProfileUnavailable},
		{"plain", `synthetic-private`, 404, errProfileUnavailable},
		{"bounded", strings.Repeat(" ", 4096) + `{"error":{"code":"budget-code"}}`, 429, errProfileUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c, err := NewClient("https://private-url.invalid", "model", "synthetic-private", loop.Sampling{}, &http.Client{Transport: profileTransport(func(*http.Request) (*http.Response, error) { calls++; return profileResponse(tc.status, tc.body), nil })}).WithProfile(p)
			if err != nil {
				t.Fatal(err)
			}
			var errs []error
			_, e := c.Complete(context.Background(), completion.Request{})
			errs = append(errs, e)
			_, e = c.Judge(context.Background(), loop.JudgeInput{})
			errs = append(errs, e)
			_, e = c.Condense(context.Background(), "prompt", 1)
			errs = append(errs, e)
			_, e = c.Derive(context.Background(), "prompt", 1, false)
			errs = append(errs, e)
			for _, e := range errs {
				var answered *completion.StatusError
				named := errors.As(e, &answered)
				if tc.want == errProfileUnavailable && (!named || answered.Status != tc.status) {
					t.Fatalf("status %d not named: %v", tc.status, e)
				}
				if tc.want != errProfileUnavailable && named {
					t.Fatalf("a specific class names a status: %v", e)
				}
				if !errors.Is(fmt.Errorf("wrapped: %w", e), tc.want) || strings.Contains(e.Error(), "synthetic-private") || strings.Contains(e.Error(), "private-url") {
					t.Fatalf("unsafe/wrong error: %v", e)
				}
			}
			if calls != 4 {
				t.Fatalf("hidden retry: %d", calls)
			}
		})
	}
	c, _ := NewClient("https://private-url.invalid", "model", "", loop.Sampling{}, &http.Client{Transport: profileTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New("synthetic-private transport") })}).WithProfile(p)
	if _, err := c.Judge(context.Background(), loop.JudgeInput{}); err != errProfileUnavailable {
		t.Fatal("transport leaked")
	}
}

func TestOpenAIProfileSafetyAndFinish(t *testing.T) {
	p := profileForTest(t, `{"version":1}`)
	for _, tc := range []struct {
		name, body string
		valid      bool
		finish     string
		usage      bool
	}{
		{"json text", `{"choices":[{"message":{"content":"{\\\"x\\\":true}"},"finish_reason":"stop"}]}`, true, "stop", false},
		{"partial usage", `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"completion_tokens":9}}`, true, "stop", false},
		{"usage", `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":0,"completion_tokens":9}}`, true, "stop", true},
		{"length", `{"choices":[{"message":{"content":"partial"},"finish_reason":"length"}]}`, true, "length", false},
		{"unknown", `{"choices":[{"message":{"content":"partial"},"finish_reason":"other"}]}`, false, "", false},
		{"alias", `{"choices":[{"message":{"Content":"x"},"finish_reason":"stop"}]}`, false, "", false},
		{"missing message", `{"choices":[{"finish_reason":"stop"}]}`, false, "", false},
		{"null message", `{"choices":[{"message":null,"finish_reason":"stop"}]}`, false, "", false},
		{"trailing", `{"choices":[]} {}`, false, "", false},
		{"bound", strings.Repeat(" ", 1<<20) + `{}`, false, "", false},
		{"utf8", "{\"x\":\"\xff\"}", false, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := NewClient("https://contained.invalid", "m", "", loop.Sampling{}, &http.Client{Transport: profileTransport(func(*http.Request) (*http.Response, error) { return profileResponse(200, tc.body), nil })}).WithProfile(p)
			r, e := c.Complete(context.Background(), completion.Request{})
			if tc.valid {
				if e != nil || r.FinishReason != tc.finish || (r.Usage != nil) != tc.usage || !r.Thinking.IsZero() {
					t.Fatalf("unexpected result: %+v %v", r, e)
				}
			} else if e != errProfileUnavailable {
				t.Fatalf("unsafe malformed response: %v", e)
			}
		})
	}
}

func TestOpenAIProfileConcurrentCorrelationAndImmutableMetadata(t *testing.T) {
	p := profileForTest(t, `{"version":1,"metadata":{"label":"unchanged"},"correlationKey":"call"}`)
	var mu sync.Mutex
	seen := map[string]bool{}
	transport := profileTransport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Metadata map[string]string `json:"metadata"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("bad request")
		}
		mu.Lock()
		defer mu.Unlock()
		id := body.Metadata["call"]
		if id == "" || seen[id] || body.Metadata["label"] != "unchanged" {
			t.Error("correlation collision or mutation")
		}
		seen[id] = true
		return profileResponse(200, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`), nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, e := NewClient("https://contained.invalid", "m", "", loop.Sampling{}, &http.Client{Transport: transport}).WithProfile(p)
			if e != nil {
				t.Error(e)
				return
			}
			if _, e = c.Complete(context.Background(), completion.Request{}); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if len(seen) != 40 {
		t.Fatal("shared profile mutated")
	}
}

func profileResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestOpenAIProfileRejectsRedirectsWithoutChangingSharedHTTPClient(t *testing.T) {
	for _, location := range []string{"https://configured.invalid/other", "https://elsewhere.invalid/secret"} {
		calls := 0
		shared := &http.Client{Timeout: time.Second, Transport: profileTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				if r.Header.Get("Authorization") != "Bearer synthetic-key" {
					t.Fatal("first auth missing")
				}
				resp := profileResponse(302, "")
				resp.Header.Set("Location", location)
				return resp, nil
			}
			return profileResponse(200, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`), nil
		})}
		c, err := NewClient("https://configured.invalid", "m", "synthetic-key", loop.Sampling{}, shared).WithProfile(profileForTest(t, `{"version":1,"auth":"bearer"}`))
		if err != nil {
			t.Fatal(err)
		}
		var answered *completion.StatusError
		if _, err = c.Complete(context.Background(), completion.Request{}); !errors.Is(err, errProfileUnavailable) || !errors.As(err, &answered) || answered.Status != 302 || calls != 1 {
			t.Fatalf("redirect followed: calls=%d err=%v", calls, err)
		}
		if shared.CheckRedirect != nil || c.httpClient.Timeout != shared.Timeout {
			t.Fatal("shared policy mutated")
		}
	}
}

func TestOpenAIProfileToolCarrierAndPlainJSONRemainUnchanged(t *testing.T) {
	calls := 0
	c, _ := NewClient("https://contained.invalid", "m", "", loop.Sampling{}, &http.Client{Transport: profileTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var body struct {
			Messages  []completeMessage `json:"messages"`
			Tools     []wireTool        `json:"tools"`
			Metadata  map[string]string `json:"metadata"`
			MaxTokens int               `json:"max_tokens"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatal("invalid request")
		}
		if len(body.Messages) != 3 || body.Messages[1].Calls[0].ID != "call-1" || body.Messages[1].Calls[0].Function.Arguments != `{"value":"ü"}` || body.Messages[2].CallID != "call-1" || body.Messages[2].Content != "tool-result" || len(body.Tools) != 1 || body.Tools[0].Function.Name != "choose" || body.Metadata != nil || body.MaxTokens != 0 {
			t.Fatal("tool carrier changed")
		}
		return profileResponse(200, `{"choices":[{"message":{"content":"{\"tool\":true}","tool_calls":[{"id":"call-2","type":"function","function":{"name":"choose","arguments":"{\"value\":\"next\"}"}}]},"finish_reason":"tool_calls"}]}`), nil
	})}).WithProfile(profileForTest(t, `{"version":1}`))
	in := completion.Request{Messages: []completion.Message{{Role: "user", Content: "hi"}, {Role: "assistant", Calls: []completion.Call{{ID: "call-1", Name: "choose", Arguments: json.RawMessage(`{"value":"ü"}`)}}}, {Role: "tool", Content: "tool-result", CallID: "call-1"}}, Tools: []completion.Tool{{Name: "choose", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	r, err := c.Complete(context.Background(), in)
	if err != nil || calls != 1 || r.Text != `{"tool":true}` || len(r.Calls) != 1 || r.Calls[0].ID != "call-2" || string(r.Calls[0].Arguments) != `{"value":"next"}` {
		t.Fatalf("tool result changed: %+v %v", r, err)
	}
}
