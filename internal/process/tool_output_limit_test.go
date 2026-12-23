//go:build integration

package process

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

const cutOffMarker = "CUTOFF-MARKER-7d2e"

func cutOffSource() completion.Result {
	result := taskSubmission(sourceCall, map[string]any{"code": cutOffMarker})
	result.Text, result.Reasoning, result.FinishReason = cutOffMarker, cutOffMarker, "length"
	result.Usage = &loop.Usage{InTokens: 4, OutTokens: 3000}
	return result
}

func boundsOf(requests []completion.Request) []int {
	bounds := []int{}
	for _, r := range requests {
		bounds = append(bounds, r.MaxTokens)
	}
	return bounds
}

func TestToolGeneratorRepeatsACutOffSourceAndRegisters(t *testing.T) {
	t.Parallel()
	for _, a := range []algorithm{runLength(), digitSum()} {
		t.Run(a.name, func(t *testing.T) {
			t.Parallel()
			script := &draftScript{submission: a.submission(), write: []completion.Result{cutOffSource(), cutOffSource()}}
			attempt, store := gapDraft(t, script)
			if !slices.Equal(script.calls(), []string{contractCall, sourceCall, sourceCall, sourceCall}) {
				t.Fatalf("calls %v", script.calls())
			}
			if attempt.Outcome != "qualified" || attempt.RefusedDraft != nil || store.owners[nodeOf(t, store, registrationType)].Status != "active" {
				t.Fatalf("the repeated source did not register: %+v", attempt)
			}
			if bounds := boundsOf(script.requests); !slices.Equal(bounds, []int{10000, 3000, 3000, 3000}) {
				t.Fatalf("limits %v", bounds)
			}
			first, repeated := script.requests[1], script.requests[3]
			if first.Temperature != nil || repeated.Temperature == nil || *repeated.Temperature != 0.2 || renderedOf(first) != renderedOf(repeated) {
				t.Fatalf("the repeat was not the same call at temperature 0.2: %v %v", first.Temperature, repeated.Temperature)
			}
		})
	}
}

func TestToolGeneratorThatNeverFinishesEndsBeforeTheWindow(t *testing.T) {
	t.Parallel()
	a := runLength()
	script := &draftScript{submission: a.submission(), write: []completion.Result{cutOffSource(), cutOffSource(), cutOffSource(), cutOffSource()}}
	o, store := toolFixture(t, script.reply)
	o.Store = expiringStore{operatorFixtureStore: store}
	ctx := deadlineIn(t, time.Minute)
	response, err := NewTaskController(ctx, o).Start(context.Background(), TaskRequest{Task: a.task, Parameters: map[string]any{}})
	if err != nil || response.Outcome != "missing_capability" || response.Repair != nil || ctx.Err() != nil {
		t.Fatalf("%v %+v %v", err, response, ctx.Err())
	}
	if !slices.Equal(script.calls(), []string{contractCall, sourceCall, sourceCall, sourceCall}) {
		t.Fatalf("calls %v", script.calls())
	}
	attempt := oneAttempt(t, store)
	if attempt.Outcome != "failed" || attempt.Reason != "output_limit" || attempt.Step != "write" || attempt.RefusedDraft != nil || attempt.Violation != "" || attempt.Submission != nil {
		t.Fatalf("unexpected record %+v", attempt)
	}
	receipt, body := storedReceiptOf(t, store, response.RunID)
	if receipt.Outcome != "missing_capability" {
		t.Fatalf("receipt %+v", receipt)
	}
	answer, _ := json.Marshal(response)
	record, _ := json.Marshal(attempt)
	for name, text := range map[string]string{"receipt": body, "response": string(answer), "record": string(record)} {
		if strings.Contains(text, cutOffMarker) {
			t.Errorf("generated text reached the %s: %s", name, text)
		}
	}
}
