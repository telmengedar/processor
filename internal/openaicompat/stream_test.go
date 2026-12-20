package openaicompat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/silence"
)

const testBound = 100 * time.Millisecond

const eventStream = "text/event-stream"

type callKind struct {
	name string
	run  func(*Client) (any, error)
}

var callKinds = []callKind{
	{"judgement", func(c *Client) (any, error) {
		return c.Judge(context.Background(), loop.JudgeInput{System: "sys", Block: "block", Input: "in", Offered: allTools})
	}},
	{"derivation", func(c *Client) (any, error) { return c.Derive(context.Background(), "derive this", 0, false) }},
	{"condensation", func(c *Client) (any, error) { return c.Condense(context.Background(), "condense this", 0) }},
	{"completion", func(c *Client) (any, error) {
		return c.Complete(context.Background(), completion.Request{Messages: []completion.Message{{Role: "user", Content: "question"}}})
	}},
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type switchableServer struct {
	*httptest.Server
	mu          sync.Mutex
	contentType string
	body        string
}

func (s *switchableServer) serve(contentType, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.contentType, s.body = contentType, body
}

func newSwitchableServer(t *testing.T) *switchableServer {
	t.Helper()
	s := &switchableServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		s.mu.Lock()
		contentType, body := s.contentType, s.body
		s.mu.Unlock()
		w.Header().Set("Content-Type", contentType)
		for _, line := range strings.SplitAfter(body, "\n") {
			_, _ = io.WriteString(w, line)
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func eventServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", eventStream)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func holdUntilGone(r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	select {
	case <-r.Context().Done():
	case <-time.After(2 * time.Second):
	}
}

func event(payload string) string {
	return "data: " + payload + "\n\n"
}

func contentEvent(text string) string {
	return event(`{"model":"m","choices":[{"index":0,"delta":{"content":"` + text + `"},"finish_reason":null}]}`)
}

const finishEvent = `data: {"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" + "data: [DONE]\n\n"

func TestEveryCallKindRequestsAStreamedReplyWithUsageCounters(t *testing.T) {
	t.Parallel()

	for _, kind := range callKinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			srv, captured := capturingServer(t, stopResponse)
			if _, err := kind.run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client())); err != nil {
				t.Fatal(err)
			}
			keys := topLevelKeys(t, captured.Body)
			if string(keys["stream"]) != "true" || string(keys["stream_options"]) != `{"include_usage":true}` {
				t.Fatalf("stream = %s, stream_options = %s, want true and include_usage", keys["stream"], keys["stream_options"])
			}
		})
	}
}

func TestAStreamedReplyDecodesLikeTheWholeReplyItReplaces(t *testing.T) {
	t.Parallel()

	judge, derive, condense, complete := callKinds[0], callKinds[1], callKinds[2], callKinds[3]
	structured := callKind{"structured judgement", func(c *Client) (any, error) {
		return c.Judge(context.Background(), loop.JudgeInput{System: "sys", Input: "in", NoteDecisionOutput: true})
	}}
	cases := []struct {
		recording string
		kind      callKind
		verify    func(*testing.T, any)
	}{
		{"judge_answer", judge, func(t *testing.T, got any) {
			result := got.(loop.JudgeResult)
			if result.Answer != "The policy lives on node 41, café rota." || result.Reason != loop.Answered || result.RawReason != "stop" {
				t.Fatalf("answer, reason or stop reason lost: %+v", result)
			}
			if result.ReasoningBytes != len("The question is about the escalation policy.") {
				t.Fatalf("ReasoningBytes = %d, want the length of the concatenated reasoning", result.ReasoningBytes)
			}
			if result.Usage == nil || result.Usage.InTokens != 812 || result.Usage.OutTokens != 29 {
				t.Fatalf("usage = %+v, want 812 in and 29 out from the usage-only chunk", result.Usage)
			}
		}},
		{"judge_toolcalls", judge, func(t *testing.T, got any) {
			result := got.(loop.JudgeResult)
			if result.Reason != loop.WantsRecall || result.RecallQuery != "the escalation policy" || result.ToolSource != loop.ToolSourceNative {
				t.Fatalf("the first call's arguments were not reassembled from their fragments: %+v", result)
			}
			if result.RawReason != "tool_calls" || result.ReasoningBytes != len("Search memory, then read the node.") {
				t.Fatalf("stop reason or reasoning lost: %+v", result)
			}
			if result.Usage == nil || result.Usage.InTokens != 640 || result.Usage.OutTokens != 18 {
				t.Fatalf("usage = %+v, want 640 in and 18 out", result.Usage)
			}
		}},
		{"judge_length", judge, func(t *testing.T, got any) {
			result := got.(loop.JudgeResult)
			if result.Reason != loop.Truncated || result.RawReason != "length" || result.Answer != "The answer begins with a long preamble and is cut" {
				t.Fatalf("truncation lost: %+v", result)
			}
		}},
		{"judge_structured", structured, func(t *testing.T, got any) {
			result := got.(loop.JudgeResult)
			if result.Answer != `{"decision":"write","text":"naïve note"}` || result.Reason != loop.Answered {
				t.Fatalf("structured answer lost: %+v", result)
			}
		}},
		{"condense", derive, func(t *testing.T, got any) {
			if text := got.(loop.DeriveResult).Text; text != "A short condensation of the node." {
				t.Fatalf("derived text = %q", text)
			}
		}},
		{"condense", condense, func(t *testing.T, got any) {
			result := got.(CondenseResult)
			if result.Text != "A short condensation of the node." || result.FinishReason != "stop" || result.Model != "gemma4-served" {
				t.Fatalf("condensation lost: %+v", result)
			}
		}},
		{"complete_toolcall", complete, func(t *testing.T, got any) {
			result := got.(completion.Result)
			if len(result.Calls) != 1 || result.Calls[0].ID != "call_a1b2c3" || result.Calls[0].Name != "read_node" || string(result.Calls[0].Arguments) != `{"id":91}` {
				t.Fatalf("tool call lost: %+v", result.Calls)
			}
			if result.Reasoning != "Read node 91 before answering." || result.FinishReason != "tool_calls" {
				t.Fatalf("reasoning or finish reason lost: %+v", result)
			}
			if result.Usage == nil || result.Usage.InTokens != 410 || result.Usage.OutTokens != 15 {
				t.Fatalf("usage = %+v, want 410 in and 15 out", result.Usage)
			}
		}},
	}

	for _, tc := range cases {
		t.Run(tc.recording+"/"+tc.kind.name, func(t *testing.T) {
			t.Parallel()
			stream, whole := fixture(t, tc.recording+".stream"), fixture(t, tc.recording+".whole.json")
			if strings.Count(stream, "data: {") < 4 {
				t.Fatalf("the recording has %d events, so it does not exercise reassembly", strings.Count(stream, "data: {"))
			}
			srv := newSwitchableServer(t)
			client := NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client())

			srv.serve("application/json", whole)
			want, err := tc.kind.run(client)
			if err != nil {
				t.Fatalf("whole reply: %v", err)
			}
			srv.serve(eventStream+"; charset=utf-8", stream)
			got, err := tc.kind.run(client)
			if err != nil {
				t.Fatalf("streamed reply: %v", err)
			}

			if !reflect.DeepEqual(got, want) {
				t.Fatalf("streamed = %+v\nwhole    = %+v", got, want)
			}
			tc.verify(t, got)
		})
	}
}

func TestAStreamedJudgementTranslatesLikeTheWholeReplyTranslatedDirectly(t *testing.T) {
	t.Parallel()

	for _, recording := range []string{"judge_answer", "judge_toolcalls", "judge_length"} {
		t.Run(recording, func(t *testing.T) {
			t.Parallel()
			var wire chatResponse
			if err := json.Unmarshal([]byte(fixture(t, recording+".whole.json")), &wire); err != nil {
				t.Fatal(err)
			}
			want, err := translate(wire, allTools)
			if err != nil {
				t.Fatal(err)
			}
			srv := newSwitchableServer(t)
			srv.serve(eventStream, fixture(t, recording+".stream"))

			got, err := NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()).Judge(context.Background(), loop.JudgeInput{System: "sys", Offered: allTools})
			if err != nil {
				t.Fatal(err)
			}
			want.Sampling, want.Provider = got.Sampling, got.Provider

			if !reflect.DeepEqual(got, want) {
				t.Fatalf("streamed = %+v\ndirect   = %+v", got, want)
			}
		})
	}
}

func TestAReplyAnsweredAsPlainJSONStillDecodesWhereTheEndpointIgnoresTheStreamFlag(t *testing.T) {
	t.Parallel()

	srv, _ := capturingServer(t, stopResponse)
	for _, kind := range callKinds {
		got, err := kind.run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))
		if err != nil || textOf(got) != "the answer" {
			t.Fatalf("%s: text = %q, err = %v, want the whole reply decoded", kind.name, textOf(got), err)
		}
	}
}

func textOf(result any) string {
	switch r := result.(type) {
	case loop.JudgeResult:
		return r.Answer
	case loop.DeriveResult:
		return r.Text
	case CondenseResult:
		return r.Text
	case completion.Result:
		return r.Text
	}
	return ""
}

func TestEveryCallKindCompletesWhereTheEndpointKeepsSendingChunksLongerThanTheSilenceBound(t *testing.T) {
	t.Parallel()

	const chunks, gap = 40, 5 * time.Millisecond
	for _, kind := range callKinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", eventStream)
				for range chunks {
					_, _ = io.WriteString(w, contentEvent("x"))
					w.(http.Flusher).Flush()
					time.Sleep(gap)
				}
				_, _ = io.WriteString(w, finishEvent)
			}))
			t.Cleanup(srv.Close)
			client := NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()).WithSilenceBound(testBound)

			started := time.Now()
			got, err := kind.run(client)

			if elapsed := time.Since(started); elapsed <= testBound {
				t.Fatalf("the reply lasted %v, which does not outlast the %v silence bound, so this proves nothing", elapsed, testBound)
			}
			if err != nil {
				t.Fatalf("a reply that never went silent failed: %v", err)
			}
			if text := textOf(got); text != strings.Repeat("x", chunks) {
				t.Fatalf("text = %q, want all %d chunks", text, chunks)
			}
		})
	}
}

func TestEveryCallKindFailsNamingSilenceWhereTheEndpointSendsNothingBeforeItsFirstByte(t *testing.T) {
	t.Parallel()

	for _, kind := range callKinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { holdUntilGone(r) }))
			t.Cleanup(srv.Close)
			client := NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()).WithSilenceBound(testBound)

			started := time.Now()
			_, err := kind.run(client)

			var silent *silence.Error
			if !errors.As(err, &silent) || !strings.Contains(err.Error(), "was silent") {
				t.Fatalf("err = %v, want a silence error naming the silence", err)
			}
			if elapsed := time.Since(started); elapsed < testBound || elapsed > time.Second {
				t.Fatalf("the call failed after %v, want about the %v bound", elapsed, testBound)
			}
		})
	}
}

func TestEveryCallKindFailsNamingSilenceWhereTheEndpointGoesQuietMidStream(t *testing.T) {
	t.Parallel()

	for _, kind := range callKinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", eventStream)
				_, _ = io.WriteString(w, contentEvent("half an ans"))
				w.(http.Flusher).Flush()
				holdUntilGone(r)
			}))
			t.Cleanup(srv.Close)
			client := NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()).WithSilenceBound(testBound)

			_, err := kind.run(client)

			var silent *silence.Error
			if !errors.As(err, &silent) || !strings.Contains(err.Error(), "was silent") {
				t.Fatalf("err = %v, want a silence error naming the silence", err)
			}
		})
	}
}

func TestAStreamThatEndsBeforeItsFinishReasonFailsInsteadOfReturningATruncatedReply(t *testing.T) {
	t.Parallel()

	srv := eventServer(t, contentEvent("half an ans"))
	_, err := callKinds[0].run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))

	if err == nil || !strings.Contains(err.Error(), "ended before its final event") {
		t.Fatalf("err = %v, want the missing final event named", err)
	}
}

func TestAStreamWithoutADoneMarkerStillCompletesOnceItCarriesAFinishReason(t *testing.T) {
	t.Parallel()

	srv := eventServer(t, contentEvent("all of it")+`data: {"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\n")
	got, err := callKinds[0].run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))

	if err != nil || textOf(got) != "all of it" {
		t.Fatalf("text = %q, err = %v, want the reply a server that omits [DONE] still completed", textOf(got), err)
	}
}

func TestAnErrorEventMidStreamFailsTheCallWithTheEndpointsOwnSentence(t *testing.T) {
	t.Parallel()

	srv := eventServer(t, contentEvent("half")+event(`{"error":{"message":"context length exceeded","type":"invalid_request_error"}}`))
	_, err := callKinds[0].run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))

	if err == nil || !strings.Contains(err.Error(), "context length exceeded") {
		t.Fatalf("err = %v, want the endpoint's own sentence", err)
	}
}

func TestAStructuredStreamWithInvalidUTF8InAnyEventFails(t *testing.T) {
	t.Parallel()

	srv := eventServer(t, "data: {\"choices\":[{\"delta\":{\"content\":\"a\xffb\"}}]}\n\n"+finishEvent)
	client := NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client())

	if _, err := callKinds[0].run(client); err != nil {
		t.Fatalf("an unstructured reply with invalid UTF-8 failed, which today it does not: %v", err)
	}
	_, err := client.Judge(context.Background(), loop.JudgeInput{System: "sys", NoteDecisionOutput: true})
	if err == nil || !strings.Contains(err.Error(), "not UTF-8") {
		t.Fatalf("err = %v, want the structured reply refused as not UTF-8", err)
	}
}

func TestCompleteRefusesAStreamWhoseTextExceedsOneMebibyteWhicheverEventsCarryIt(t *testing.T) {
	t.Parallel()

	srv := eventServer(t, strings.Repeat(contentEvent(strings.Repeat("a", 1<<18)), 5)+finishEvent)

	_, err := callKinds[3].run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))

	if err == nil || !strings.Contains(err.Error(), "size bound") {
		t.Fatalf("err = %v, want the size bound named", err)
	}
}

func TestAStreamThatReachesDoneWithoutAnyChoiceEventFailsAsAReplyWithNoChoices(t *testing.T) {
	t.Parallel()

	srv := eventServer(t, event(`{"model":"m","usage":{"prompt_tokens":3,"completion_tokens":0}}`)+"data: [DONE]\n\n")

	for _, kind := range callKinds {
		_, err := kind.run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))
		if err == nil || !strings.Contains(err.Error(), "no choices") {
			t.Fatalf("%s: err = %v, want the missing choice named", kind.name, err)
		}
	}
}

func TestCompleteBoundsTheAccumulatedReplyAtExactlyOneMebibyteWhicheverFieldAndEncodingCarriesTheBytes(t *testing.T) {
	t.Parallel()

	const limit = 1 << 20
	delta := func(field string) string {
		return event(`{"choices":[{"index":0,"delta":{` + field + `},"finish_reason":null}]}`)
	}
	cases := []struct {
		name  string
		serve func(t *testing.T, size int) *httptest.Server
	}{
		{"streamed content", func(t *testing.T, size int) *httptest.Server {
			return eventServer(t, delta(`"content":"`+strings.Repeat("a", size)+`"`)+finishEvent)
		}},
		{"streamed reasoning", func(t *testing.T, size int) *httptest.Server {
			return eventServer(t, delta(`"reasoning":"`+strings.Repeat("a", size)+`"`)+finishEvent)
		}},
		{"streamed tool call arguments", func(t *testing.T, size int) *httptest.Server {
			return eventServer(t, delta(`"tool_calls":[{"index":0,"id":"c","function":{"name":"","arguments":"`+strings.Repeat("a", size)+`"}}]`)+finishEvent)
		}},
		{"plain JSON body", func(t *testing.T, size int) *httptest.Server {
			const head, tail = `{"choices":[{"message":{"content":"`, `"},"finish_reason":"stop"}]}`
			srv, _ := capturingServer(t, head+strings.Repeat("a", size-len(head)-len(tail))+tail)
			return srv
		}},
	}
	for _, tc := range cases {
		for _, over := range []int{0, 1} {
			t.Run(tc.name+map[int]string{0: "/at the bound", 1: "/one byte over"}[over], func(t *testing.T) {
				t.Parallel()
				srv := tc.serve(t, limit+over)

				_, err := callKinds[3].run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))

				if over == 0 && err != nil {
					t.Fatalf("a reply of exactly %d bytes failed: %v", limit, err)
				}
				if over == 1 && (err == nil || !strings.Contains(err.Error(), "size bound")) {
					t.Fatalf("err = %v, want the size bound named for a reply one byte over", err)
				}
			})
		}
	}
}

func TestAStreamThatEndsByEOFWithNoChoiceEventAndNoDoneMarkerFailsAsIncomplete(t *testing.T) {
	t.Parallel()

	srv := eventServer(t, event(`{"model":"m","usage":{"prompt_tokens":3,"completion_tokens":0}}`))

	for _, kind := range callKinds {
		_, err := kind.run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))
		if err == nil || !strings.Contains(err.Error(), "ended before its final event") {
			t.Fatalf("%s: err = %v, want the missing final event named", kind.name, err)
		}
	}
}
