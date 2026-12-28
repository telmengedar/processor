package openaicompat

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func TestAProfiledContentFilterReplyIsARefusalOnEveryCallKindAndIsSentOnce(t *testing.T) {
	calls := 0
	c, err := NewClient("https://contained.invalid", "model", "", loop.Sampling{}, &http.Client{Transport: profileTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return profileResponse(200, `{"choices":[{"finish_reason":"content_filter","message":{"content":"partial"}}]}`), nil
	})}).WithProfile(profileForTest(t, `{"version":1}`))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	completed, completeErr := c.Complete(ctx, completion.Request{})
	judged, judgeErr := c.Judge(ctx, loop.JudgeInput{})
	condensed, condenseErr := c.Condense(ctx, "prompt", 1)
	derived, deriveErr := c.Derive(ctx, "prompt", 1, false)
	if calls != 4 {
		t.Fatalf("calls = %d, want one for each of 4 call kinds", calls)
	}
	for kind, err := range map[string]error{"complete": completeErr, "judge": judgeErr, "condense": condenseErr, "derive": deriveErr} {
		if !errors.Is(err, completion.ErrModelReplyRefused) {
			t.Errorf("%s: error = %v, want a refusal", kind, err)
		}
	}
	if completed.Text != "" || judged.Answer != "" || condensed.Text != "" || derived.Text != "" {
		t.Error("the blocked partial text was returned")
	}
}
