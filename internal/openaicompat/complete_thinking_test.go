package openaicompat

import (
	"context"
	"reflect"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func TestOpenAICompleteThinkingBoundary(t *testing.T) {
	srv, captured := capturingServer(t, stopResponse)
	c := NewClient(srv.URL, "same-model", "", loop.Sampling{}, srv.Client())
	var baseline []byte
	for _, selector := range []completion.Thinking{{}, completion.BoolThinking(false)} {
		result, err := c.Complete(context.Background(), completion.Request{Thinking: selector, Messages: []completion.Message{{Role: "user", Content: "message"}}})
		if err != nil || result.Text == "" {
			t.Fatalf("OFF did not complete: %+v %v", result, err)
		}
		assertReasoningEffortNone(t, captured.Body)
		assertNoThinkKey(t, captured.Body)
		if baseline == nil {
			baseline = append([]byte{}, captured.Body...)
		} else if !reflect.DeepEqual(baseline, captured.Body) {
			t.Fatal("explicit OFF changed wire")
		}
	}
	for _, selector := range []completion.Thinking{completion.BoolThinking(true), completion.NamedThinking("medium"), completion.NamedThinking("false"), completion.NamedThinking(" bad")} {
		captured.Body = nil
		if _, err := c.Complete(context.Background(), completion.Request{Thinking: selector}); err == nil || captured.Body != nil {
			t.Fatalf("unsupported thinking reached HTTP: %v", err)
		}
	}
}
