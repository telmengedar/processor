package ollama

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/silence"
)

const testBound = 100 * time.Millisecond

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
	mu   sync.Mutex
	body string
}

func (s *switchableServer) serve(body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.body = body
}

func newSwitchableServer(t *testing.T) *switchableServer {
	t.Helper()
	s := &switchableServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		s.mu.Lock()
		body := s.body
		s.mu.Unlock()
		for _, line := range strings.SplitAfter(body, "\n") {
			_, _ = io.WriteString(w, line)
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func holdUntilGone(r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	select {
	case <-r.Context().Done():
	case <-time.After(2 * time.Second):
	}
}

func TestEveryCallKindRequestsAStreamedReply(t *testing.T) {
	t.Parallel()

	for _, kind := range callKinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			srv, captured := capturingServer(t, doneResponse)
			if _, err := kind.run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client())); err != nil {
				t.Fatal(err)
			}
			if len(captured.Body) == 0 {
				t.Fatal("the endpoint received no request, so the stream flag was never observed")
			}
			if got := string(topLevelKeys(t, captured.Body)["stream"]); got != "true" {
				t.Fatalf("stream = %s, want true", got)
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
				t.Fatalf("ReasoningBytes = %d, want the length of the concatenated thinking", result.ReasoningBytes)
			}
			if result.Usage == nil || result.Usage.InTokens != 812 || result.Usage.OutTokens != 29 {
				t.Fatalf("usage = %+v, want 812 in and 29 out from the final chunk", result.Usage)
			}
		}},
		{"judge_recall", judge, func(t *testing.T, got any) {
			result := got.(loop.JudgeResult)
			if result.Reason != loop.WantsRecall || result.RecallQuery != "the escalation policy" || result.ToolSource != loop.ToolSourceNative {
				t.Fatalf("tool call lost: %+v", result)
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
			if result.Text != "A short condensation of the node." || result.FinishReason != "stop" || result.Model != "gemma4:latest" {
				t.Fatalf("condensation lost: %+v", result)
			}
		}},
		{"complete_toolcall", complete, func(t *testing.T, got any) {
			result := got.(completion.Result)
			if len(result.Calls) != 1 || result.Calls[0].ID != "call_a1b2c3" || result.Calls[0].Name != "read_node" || string(result.Calls[0].Arguments) != `{"id":91}` {
				t.Fatalf("tool call lost: %+v", result.Calls)
			}
			if result.Reasoning != "Read node 91 before answering." || result.FinishReason != "stop" {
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
			if strings.Count(stream, "\n") < 3 {
				t.Fatalf("the recording has %d chunks, so it does not exercise reassembly", strings.Count(stream, "\n"))
			}
			srv := newSwitchableServer(t)
			client := NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client())

			srv.serve(whole)
			want, err := tc.kind.run(client)
			if err != nil {
				t.Fatalf("whole reply: %v", err)
			}
			srv.serve(stream)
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

	for _, recording := range []string{"judge_answer", "judge_recall", "judge_length"} {
		t.Run(recording, func(t *testing.T) {
			t.Parallel()
			var wire chatResponse
			if err := json.Unmarshal([]byte(fixture(t, recording+".whole.json")), &wire); err != nil {
				t.Fatal(err)
			}
			want := translate(wire, allTools)
			srv := newSwitchableServer(t)
			srv.serve(fixture(t, recording+".stream"))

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

func TestEveryCallKindCompletesWhereTheEndpointKeepsSendingChunksLongerThanTheSilenceBound(t *testing.T) {
	t.Parallel()

	const chunks, gap = 40, 5 * time.Millisecond
	for _, kind := range callKinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				for range chunks {
					_, _ = io.WriteString(w, `{"message":{"content":"x"},"done":false}`+"\n")
					w.(http.Flusher).Flush()
					time.Sleep(gap)
				}
				_, _ = io.WriteString(w, `{"message":{"content":""},"done":true,"done_reason":"stop"}`+"\n")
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
				_, _ = io.WriteString(w, `{"message":{"content":"half an ans"},"done":false}`+"\n")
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

func TestAStreamThatEndsBeforeItsFinalChunkFailsInsteadOfReturningATruncatedReply(t *testing.T) {
	t.Parallel()

	srv, _ := capturingServer(t, `{"message":{"content":"half an ans"},"done":false}`+"\n")
	_, err := callKinds[0].run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))

	if err == nil || !strings.Contains(err.Error(), "ended before its final chunk") {
		t.Fatalf("err = %v, want the missing final chunk named", err)
	}
}

func TestAnErrorChunkMidStreamFailsTheCallWithTheEndpointsOwnSentence(t *testing.T) {
	t.Parallel()

	srv, _ := capturingServer(t, `{"message":{"content":"half"},"done":false}`+"\n"+`{"error":"model runner has unexpectedly stopped"}`+"\n")
	_, err := callKinds[0].run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))

	if err == nil || !strings.Contains(err.Error(), "model runner has unexpectedly stopped") {
		t.Fatalf("err = %v, want the endpoint's own sentence", err)
	}
}

func TestAStructuredReplyWithInvalidUTF8InAnyChunkFails(t *testing.T) {
	t.Parallel()

	srv, _ := capturingServer(t, "{\"message\":{\"content\":\"a\xffb\"},\"done\":true,\"done_reason\":\"stop\"}\n")
	_, err := callKinds[0].run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))
	if err != nil {
		t.Fatalf("an unstructured reply with invalid UTF-8 failed, which today it does not: %v", err)
	}

	structured := func(c *Client) error {
		_, err := c.Judge(context.Background(), loop.JudgeInput{System: "sys", NoteDecisionOutput: true})
		return err
	}
	if err := structured(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client())); err == nil || !strings.Contains(err.Error(), "not UTF-8") {
		t.Fatalf("err = %v, want the structured reply refused as not UTF-8", err)
	}
}

func TestCompleteRefusesAReplyWhoseTextExceedsOneMebibyteWhicheverChunksCarryIt(t *testing.T) {
	t.Parallel()

	chunk := `{"message":{"content":"` + strings.Repeat("a", 1<<18) + `"},"done":false}` + "\n"
	srv, _ := capturingServer(t, strings.Repeat(chunk, 5)+`{"message":{"content":""},"done":true,"done_reason":"stop"}`+"\n")

	_, err := callKinds[3].run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))

	if err == nil || !strings.Contains(err.Error(), "size bound") {
		t.Fatalf("err = %v, want the size bound named", err)
	}
}

func TestAFinalChunkThatSaysDoneWithoutAReasonEndsTheStreamAsServersPredatingDoneReasonSendIt(t *testing.T) {
	t.Parallel()

	srv, _ := capturingServer(t, `{"message":{"content":"all of it"},"done":false}`+"\n"+`{"message":{"content":""},"done":true}`+"\n")
	got, err := callKinds[0].run(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()))

	if err != nil || textOf(got) != "all of it" {
		t.Fatalf("text = %q, err = %v, want the reply a final chunk with done:true and no done_reason completed", textOf(got), err)
	}
}

func TestSelectingAModelFailsNamingSilenceWhereTheMetadataEndpointStaysSilent(t *testing.T) {
	t.Parallel()

	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		holdUntilGone(r)
	}))
	t.Cleanup(srv.Close)

	_, err := NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()).WithSilenceBound(testBound).SelectModel(context.Background(), "other-model")

	var silent *silence.Error
	if asked.Load() == 0 || !errors.As(err, &silent) {
		t.Fatalf("asked %d times, err = %v, want a silence error from the metadata call", asked.Load(), err)
	}
}

func TestCompleteBoundsTheAccumulatedReplyAtExactlyOneMebibyteWhicheverFieldCarriesTheBytes(t *testing.T) {
	t.Parallel()

	const limit = 1 << 20
	cases := []struct {
		name    string
		message func(size int) string
	}{
		{"content", func(size int) string { return `{"content":"` + strings.Repeat("a", size) + `"}` }},
		{"thinking", func(size int) string { return `{"content":"","thinking":"` + strings.Repeat("a", size) + `"}` }},
		{"tool call arguments", func(size int) string {
			return `{"content":"","tool_calls":[{"function":{"name":"","arguments":{"k":"` + strings.Repeat("a", size-8) + `"}}}]}`
		}},
	}
	for _, tc := range cases {
		for _, over := range []int{0, 1} {
			t.Run(tc.name+map[int]string{0: "/at the bound", 1: "/one byte over"}[over], func(t *testing.T) {
				t.Parallel()
				srv, _ := capturingServer(t, `{"message":`+tc.message(limit+over)+`,"done":true,"done_reason":"stop"}`+"\n")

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
