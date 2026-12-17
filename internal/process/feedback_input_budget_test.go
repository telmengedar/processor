package process_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
)

func observedFeedbackProjection(t *testing.T) (map[string]any, map[string]any) {
	t.Helper()
	fixture := newExtractionFixture(t)
	call := feedbackCalls(t)[0]
	snapshot := cloneFeedback(t, call.Snapshot)
	snapshot["feedback"].(map[string]any)["comment"] = "x"
	snapshot["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{"x"}
	var projection map[string]any
	fixture.engine.Model = feedbackModel{modelFunc(func(_ context.Context, request completion.Request) (completion.Result, error) {
		var envelope struct {
			Input map[string]any `json:"input"`
		}
		if err := json.Unmarshal([]byte(request.Messages[1].Content), &envelope); err != nil {
			t.Fatal(err)
		}
		projection = envelope.Input
		return completion.Result{Text: extractionText(t, call.Extracted["rating"]), Thinking: request.Thinking}, nil
	})}
	response := fixture.engine.Run(context.Background(), process.Request{ProcessID: fixture.publication.ProcessID, Arguments: map[string]any{"snapshot": snapshot}})
	requireFeedbackReceipt(t, response, "completed")
	if projection == nil {
		t.Fatal("small public control did not call fake model")
	}
	return snapshot, projection
}

func feedbackInputAtBytes(t *testing.T, bytes int) (map[string]any, map[string]any) {
	t.Helper()
	snapshot, projection := observedFeedbackProjection(t)
	base := len([]byte(extractionText(t, projection)))
	padding := strings.Repeat("x", bytes-base+1)
	snapshot["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{padding}
	projection["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{padding}
	if got := len([]byte(extractionText(t, projection))); got != bytes {
		t.Fatalf("projection bytes=%d want %d", got, bytes)
	}
	return snapshot, projection
}

func TestFeedbackInputTooLargeIsTerminalAndReplayIsNoop(t *testing.T) {
	snapshot, _ := feedbackInputAtBytes(t, 24577)
	fixture := newExtractionFixture(t)
	response, calls := fixture.run(t, snapshot)
	receipt := requireFeedbackReceipt(t, response, "partial")
	if calls != 0 || receipt["llmCalls"] != float64(0) || receipt["feedback"].([]any)[0].(map[string]any)["outcome"] != "input-too-large" {
		t.Fatal(receipt, calls)
	}
	fields := feedbackFields(t, fixture.node("Feedback rating 9000101"))
	if fields["factOutcome"] != "input-too-large" || fields["derivedFingerprint"] == nil {
		t.Fatal(fields)
	}
	before := len(fixture.store.writes)
	again, againCalls := fixture.run(t, snapshot)
	requireFeedbackReceipt(t, again, "completed")
	if againCalls != 0 || len(fixture.store.writes) != before {
		t.Fatal("oversized replay not fixed point")
	}
}

func TestFeedbackInput24KiBFitsNativeBounds(t *testing.T) {
	for _, repair := range []bool{false, true} {
		t.Run(fmt.Sprintf("repair-%v", repair), func(t *testing.T) {
			snapshot, projection := feedbackInputAtBytes(t, 24576)
			fixture := newExtractionFixture(t)
			calls := 0
			fixture.engine.Model = feedbackModel{modelFunc(func(_ context.Context, request completion.Request) (completion.Result, error) {
				calls++
				if repair && calls == 1 {
					return completion.Result{Text: "{", Thinking: request.Thinking}, nil
				}
				return completion.Result{Text: extractionText(t, feedbackCalls(t)[0].Extracted["rating"]), Thinking: request.Thinking}, nil
			})}
			before := len(fixture.store.writes)
			response := fixture.engine.Run(context.Background(), process.Request{ProcessID: fixture.publication.ProcessID, Arguments: map[string]any{"snapshot": snapshot}})
			wantCalls := 1
			if repair {
				wantCalls = 2
			}
			if response.Error != nil || response.Status != "completed" || calls != wantCalls {
				step := ""
				if len(response.Trace) > 0 {
					step = response.Trace[len(response.Trace)-1].Key
				}
				t.Fatalf("REV8 exact-input fit unmet: actualInputBytes=%d step=%s error=%v fakeModelCalls=%d graphWrites=%d", len([]byte(extractionText(t, projection))), step, response.Error, calls, len(fixture.store.writes)-before)
			}
			requireFeedbackReceipt(t, response, "completed")
		})
	}
}

func TestFeedbackCommentDominantInputTooLargeNativeBoundary(t *testing.T) {
	snapshot, projection := observedFeedbackProjection(t)
	base := len([]byte(extractionText(t, projection)))
	padding := strings.Repeat("x", 24577-base+1)
	snapshot["feedback"].(map[string]any)["comment"] = padding
	projection["text"] = padding
	if len([]byte(extractionText(t, projection))) != 24577 {
		t.Fatal("wrong comment-dominant boundary fixture")
	}
	fixture := newExtractionFixture(t)
	before := len(fixture.store.writes)
	response, calls := fixture.run(t, snapshot)
	if response.Error != nil {
		step := ""
		if len(response.Trace) > 0 {
			step = response.Trace[len(response.Trace)-1].Key
		}
		t.Fatalf("REV8 terminal own-content acceptance unmet: inputBytes24577 step=%s error=%v fakeModelCalls=%d graphWrites=%d", step, response.Error, calls, len(fixture.store.writes)-before)
	}
	receipt := requireFeedbackReceipt(t, response, "partial")
	if calls != 0 || receipt["feedback"].([]any)[0].(map[string]any)["outcome"] != "input-too-large" {
		t.Fatal(receipt, calls)
	}
	beforeReplay := len(fixture.store.writes)
	replay, replayCalls := fixture.run(t, snapshot)
	requireFeedbackReceipt(t, replay, "completed")
	if replayCalls != 0 || len(fixture.store.writes) != beforeReplay {
		t.Fatal("comment-dominant terminal replay was not fixed point")
	}
}

func feedbackProjectionSerialization(t *testing.T, projection map[string]any) map[string]int {
	t.Helper()
	command := exec.Command("python3", "-I", "-c", `import json,sys
p=json.load(sys.stdin)
reply={'context':p,'result':{'mode':'continue'}}
print(json.dumps({'compactUtf8':len(json.dumps(p,ensure_ascii=False,separators=(',',':')).encode()),'structuredAscii':len(json.dumps(p,separators=(',',':')).encode()),'wrapperStdout':len('{"started":true}\n'.encode())+len(json.dumps(reply,separators=(',',':')).encode())+1}))`)
	command.Stdin = bytes.NewBufferString(extractionText(t, projection))
	raw, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	var sizes map[string]int
	if err = json.Unmarshal(raw, &sizes); err != nil {
		t.Fatal(err)
	}
	return sizes
}

func TestFeedbackInput24KiBUnicodeAndEscapingFitsNativeBounds(t *testing.T) {
	for _, test := range []struct{ name, pattern string }{{"unicode", "Ä"}, {"quote", `"`}, {"mixed", "Ä\"\\\n"}} {
		t.Run(test.name, func(t *testing.T) {
			snapshot, projection := observedFeedbackProjection(t)
			base := len([]byte(extractionText(t, projection)))
			needed := 24576 - base + 1
			unit := len([]byte(extractionText(t, test.pattern))) - 2
			padding := strings.Repeat(test.pattern, needed/unit) + strings.Repeat("x", needed%unit)
			snapshot["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{padding}
			projection["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{padding}
			if len([]byte(extractionText(t, projection))) != 24576 {
				t.Fatal("wrong native input byte fixture")
			}
			sizes := feedbackProjectionSerialization(t, projection)
			t.Logf("projectionType=structured-object sizes=%v", sizes)
			fixture := newExtractionFixture(t)
			before := len(fixture.store.writes)
			response, calls := fixture.run(t, snapshot, extractionText(t, feedbackCalls(t)[0].Extracted["rating"]))
			if response.Error != nil || calls != 1 {
				step := ""
				if len(response.Trace) > 0 {
					step = response.Trace[len(response.Trace)-1].Key
				}
				t.Fatalf("24KiB %s native fit unmet: step=%s error=%v fakeModelCalls=%d writes=%d", test.name, step, response.Error, calls, len(fixture.store.writes)-before)
			}
			requireFeedbackReceipt(t, response, "completed")
		})
	}
}

func nearHalfFeedbackCatalogue(t *testing.T) []map[string]any {
	t.Helper()
	pairs := []map[string]any{}
	for i := 0; i < 60; i++ {
		pairs = append(pairs, map[string]any{"category": "skills", "subject": fmt.Sprintf("synthetic-%02d-%s", i, strings.Repeat("x", 120))})
	}
	needed := 12288 - len([]byte(extractionText(t, pairs)))
	if needed < 0 {
		t.Fatal("wrong catalogue fixture")
	}
	for i := 0; i < needed; i++ {
		pair := pairs[i%len(pairs)]
		pair["subject"] = pair["subject"].(string) + "x"
	}
	if len([]byte(extractionText(t, pairs))) != 12288 {
		t.Fatal("catalogue not at inclusive half boundary")
	}
	return pairs
}
func injectFeedbackCatalogue(t *testing.T, fixture *extractionFixture, pairs []map[string]any) {
	t.Helper()
	for _, pair := range pairs {
		fixture.store.next++
		subject := pair["subject"].(string)
		category := pair["category"].(string)
		fixture.store.nodes[fixture.store.next] = map[string]any{"id": fixture.store.next, "type": "topic", "name": "Topic " + category + ": " + subject, "content": "Synthetic catalogue\n\nFields\ncategory: " + extractionText(t, category) + "\nsubject: " + extractionText(t, subject), "rootNodeId": fixture.root, "skipEmbedding": false}
	}
}
func TestFeedbackInput24KiBWithNearHalfCatalogueFitsNativeBounds(t *testing.T) {
	pairs := nearHalfFeedbackCatalogue(t)
	control := newExtractionFixture(t)
	injectFeedbackCatalogue(t, control, pairs)
	call := feedbackCalls(t)[0]
	snapshot := cloneFeedback(t, call.Snapshot)
	snapshot["feedback"].(map[string]any)["comment"] = "x"
	snapshot["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{"x"}
	var projection map[string]any
	control.engine.Model = feedbackModel{modelFunc(func(_ context.Context, request completion.Request) (completion.Result, error) {
		var envelope struct {
			Input map[string]any `json:"input"`
		}
		if err := json.Unmarshal([]byte(request.Messages[1].Content), &envelope); err != nil {
			t.Fatal(err)
		}
		projection = envelope.Input
		return completion.Result{Text: extractionText(t, call.Extracted["rating"]), Thinking: request.Thinking}, nil
	})}
	controlResponse := control.engine.Run(context.Background(), process.Request{ProcessID: control.publication.ProcessID, Arguments: map[string]any{"snapshot": snapshot}})
	requireFeedbackReceipt(t, controlResponse, "completed")
	if projection == nil {
		t.Fatal("near-half small control did not reach fake model")
	}
	padding := strings.Repeat("x", 24576-len([]byte(extractionText(t, projection)))+1)
	snapshot["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{padding}
	projection["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{padding}
	if len([]byte(extractionText(t, projection))) != 24576 {
		t.Fatal("wrong catalogue+input boundary")
	}
	fixture := newExtractionFixture(t)
	injectFeedbackCatalogue(t, fixture, pairs)
	before := len(fixture.store.writes)
	response, calls := fixture.run(t, snapshot, extractionText(t, call.Extracted["rating"]))
	if response.Error != nil || calls != 1 {
		step := ""
		if len(response.Trace) > 0 {
			step = response.Trace[len(response.Trace)-1].Key
		}
		t.Fatalf("24KiB+12288catalogue fit unmet: step=%s error=%v fakeModelCalls=%d writes=%d", step, response.Error, calls, len(fixture.store.writes)-before)
	}
	requireFeedbackReceipt(t, response, "completed")
}

func TestFeedbackInput24KiBWithRetainedFactsAndPriorResultFitsNativeBounds(t *testing.T) {
	call := feedbackCalls(t)[0]
	snapshot := cloneFeedback(t, call.Snapshot)
	snapshot["snapshotAt"] = "2026-12-19T09:00:00Z"
	snapshot["feedback"].(map[string]any)["comment"] = "x"
	snapshot["feedback"].(map[string]any)["override"] = map[string]any{"reason": strings.Repeat("y", 1025), "overriddenBand": 2, "filter": "synthetic", "recordedAt": "2026-12-19T08:00:00Z"}
	snapshot["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{"x"}
	facts := []any{}
	for i := 0; i < 5; i++ {
		facts = append(facts, map[string]any{"statement": strings.Repeat("a", 500), "polarity": "demand", "scope": "customer", "category": "skills", "topic": fmt.Sprintf("retained-%d", i)})
	}
	firstReply := extractionText(t, map[string]any{"facts": facts})
	secondReply := `{"facts":[],"notGeneralisableReason":"synthetic no rule"}`
	control := newExtractionFixture(t)
	control.arrangeThroughF2(t)
	projections := []map[string]any{}
	control.engine.Model = feedbackModel{modelFunc(func(_ context.Context, request completion.Request) (completion.Result, error) {
		var envelope struct {
			Input map[string]any `json:"input"`
		}
		if err := json.Unmarshal([]byte(request.Messages[1].Content), &envelope); err != nil {
			t.Fatal(err)
		}
		projections = append(projections, envelope.Input)
		reply := firstReply
		if len(projections) == 2 {
			reply = secondReply
		}
		return completion.Result{Text: reply, Thinking: request.Thinking}, nil
	})}
	response := control.engine.Run(context.Background(), process.Request{ProcessID: control.publication.ProcessID, Arguments: map[string]any{"snapshot": snapshot}})
	requireFeedbackReceipt(t, response, "completed")
	if len(projections) != 2 {
		t.Fatal("wrong multi-item small control")
	}
	largest := 0
	for _, projection := range projections {
		size := len([]byte(extractionText(t, projection)))
		if size > largest {
			largest = size
		}
	}
	padding := strings.Repeat("x", 24576-largest+1)
	snapshot["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{padding}
	maxInput := 0
	for _, projection := range projections {
		projection["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{padding}
		size := len([]byte(extractionText(t, projection)))
		if size > maxInput {
			maxInput = size
		}
	}
	if maxInput != 24576 {
		t.Fatal("wrong multi-item boundary")
	}
	fixture := newExtractionFixture(t)
	fixture.arrangeThroughF2(t)
	before := len(fixture.store.writes)
	response, calls := fixture.run(t, snapshot, firstReply, secondReply)
	if response.Error != nil || calls != 2 {
		step := ""
		if len(response.Trace) > 0 {
			step = response.Trace[len(response.Trace)-1].Key
		}
		t.Fatalf("24KiB retained facts/result fit unmet: step=%s error=%v fakeModelCalls=%d writes=%d", step, response.Error, calls, len(fixture.store.writes)-before)
	}
	requireFeedbackReceipt(t, response, "completed")
}
