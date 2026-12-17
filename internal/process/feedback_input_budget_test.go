package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
)

func injectFeedbackCatalogue(t *testing.T, fixture *extractionFixture, pairs []map[string]any) {
	t.Helper()
	for _, pair := range pairs {
		fixture.store.next++
		subject := pair["subject"].(string)
		category := pair["category"].(string)
		fixture.store.nodes[fixture.store.next] = map[string]any{"id": fixture.store.next, "type": "topic", "name": "Topic " + category + ": " + subject, "content": "Synthetic catalogue\n\nFields\ncategory: " + extractionText(t, category) + "\nsubject: " + extractionText(t, subject), "rootNodeId": fixture.root, "skipEmbedding": false}
	}
}

func feedbackBudgetControl(t *testing.T) map[string]any {
	t.Helper()
	f := newExtractionFixture(t)
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["feedback"].(map[string]any)["comment"] = "x"
	snapshot["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{"x"}
	python, observations, _ := process.FeedbackObservedPython(t)
	f.engine.Python = python
	response, calls := f.run(t, snapshot, extractionText(t, feedbackCalls(t)[0].Extracted["rating"]))
	requireFeedbackReceipt(t, response, "completed")
	rows := observations()
	if calls != 1 || len(rows) != 1 {
		t.Fatalf("unobserved control: calls=%d rows=%d", calls, len(rows))
	}
	return rows[0].Input
}

func feedbackSetPadding(input map[string]any, text string, comment bool) {
	snapshot := input["snapshot"].(map[string]any)
	if comment {
		snapshot["feedback"].(map[string]any)["comment"] = text
		return
	}
	snapshot["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{text}
}

func feedbackGateSlack(metrics map[string]int) int {
	h, m := 64512-metrics["H"], 31744-metrics["M"]-metrics["N"]-metrics["T"]
	if h < m {
		return h
	}
	return m
}

func feedbackAtGate(t *testing.T, control map[string]any, pattern string, comment bool) (map[string]any, map[string]int, string) {
	t.Helper()
	probe := process.FeedbackBudgetProber(t)
	input := cloneFeedback(t, control)
	low, high := 0, 40000
	for low < high {
		mid := (low + high + 1) / 2
		feedbackSetPadding(input, strings.Repeat(pattern, mid), comment)
		if feedbackGateSlack(probe(input)) >= 0 {
			low = mid
		} else {
			high = mid - 1
		}
	}
	padding := strings.Repeat(pattern, low)
	feedbackSetPadding(input, padding, comment)
	metrics := probe(input)
	padding += strings.Repeat("x", feedbackGateSlack(metrics))
	feedbackSetPadding(input, padding, comment)
	metrics = probe(input)
	if feedbackGateSlack(metrics) != 0 {
		t.Fatalf("not exact gate: %v", metrics)
	}
	return input, metrics, padding
}

func TestFeedbackMeasuredByteGatesMatchNativeFramesAndRejectOneByteOver(t *testing.T) {
	t.Parallel()
	control := feedbackBudgetControl(t)
	for _, test := range []struct{ name, pattern string }{{"ascii", "x"}, {"quote", `"`}, {"unicode", "Ä"}, {"mixed", "Ä\"\\\n"}} {
		for _, comment := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/comment-%v", test.name, comment), func(t *testing.T) {
				t.Parallel()
				input, metrics, padding := feedbackAtGate(t, control, test.pattern, comment)
				f := newExtractionFixture(t)
				python, observations, writeObservations := process.FeedbackObservedPython(t)
				f.engine.Python = python
				calls := 0
				f.engine.Model = feedbackModel{modelFunc(func(_ context.Context, request completion.Request) (completion.Result, error) {
					rows := observations()
					if len(rows) != calls+1 {
						t.Fatalf("missing native hook observation %d/%d", len(rows), calls+1)
					}
					row := rows[calls]
					wire, _ := json.Marshal(request.Messages)
					want := metrics["M"]
					if calls == 1 {
						want += metrics["N"]
					}
					if len(wire) != want || row.StdoutBytes != metrics["H"] {
						t.Fatalf("authored/native mismatch: wire=%d/%d stdout=%d/%d", len(wire), want, row.StdoutBytes, metrics["H"])
					}
					var envelope map[string]any
					if err := json.Unmarshal([]byte(request.Messages[1].Content), &envelope); err != nil {
						t.Fatal(err)
					}
					if envelope["previousOutputJson"] != nil || envelope["originalInstructions"] != nil {
						t.Fatal("duplicated repair history")
					}
					transport := map[string]any{"state": row.Input["state"]}
					if calls == 1 {
						transport["validationErrors"] = envelope["validationErrors"]
					}
					retained, _ := json.Marshal(transport)
					if len(retained) > metrics["T"] || len(wire)+len(retained) > 31744 {
						t.Fatalf("reservation missed native state: retained=%d metrics=%v", len(retained), metrics)
					}
					calls++
					text := `{"facts":[]}`
					if calls == 2 {
						text = extractionText(t, feedbackCalls(t)[0].Extracted["rating"])
					}
					return completion.Result{Text: text, Thinking: request.Thinking}, nil
				})}
				response := f.engine.Run(context.Background(), process.Request{ProcessID: f.publication.ProcessID, Arguments: map[string]any{"snapshot": input["snapshot"]}})
				if calls != 2 {
					t.Fatalf("gate not judged through both turns: calls=%d error=%v", calls, response.Error)
				}
				requireFeedbackReceipt(t, response, "completed")
				assertFeedbackPlanBounds(t, writeObservations())
				feedbackSetPadding(input, padding+"x", comment)
				over := process.FeedbackBudgetProbe(t, input)
				if feedbackGateSlack(over) != -1 {
					t.Fatalf("not one byte over: %v", over)
				}
				g := newExtractionFixture(t)
				gp, _, terminalWrites := process.FeedbackObservedPython(t)
				g.engine.Python = gp
				before := len(g.store.writes)
				refused, count := g.run(t, input["snapshot"].(map[string]any))
				if count != 0 {
					t.Fatal("over-gate item called model")
				}
				receipt := requireFeedbackReceipt(t, refused, "partial")
				if receipt["feedback"].([]any)[0].(map[string]any)["outcome"] != "input-too-large" {
					t.Fatal(receipt)
				}
				assertFeedbackPlanBounds(t, terminalWrites())
				snapshot := input["snapshot"].(map[string]any)
				if comment {
					fields := feedbackLongFields(t, g, "rating", 9000101)
					if fields["text"] != snapshot["feedback"].(map[string]any)["comment"] {
						t.Fatal("terminal feedback text truncated")
					}
				} else {
					fields := feedbackFields(t, g.node("Job 900101"))
					profile := snapshot["job"].(map[string]any)["targetProfile"]
					if fields["targetProfile"] != nil || fields["targetProfileFingerprint"] != process.Hash(extractionText(t, profile)) {
						t.Fatal("profile mirror/fingerprint mismatch")
					}
				}
				before = len(g.store.writes)
				replay, replayCalls := g.run(t, snapshot)
				requireFeedbackReceipt(t, replay, "completed")
				if replayCalls != 0 || len(g.store.writes) != before {
					t.Fatal("terminal replay did not settle")
				}
				t.Logf("c=1 exact gate metrics=%v one-byte-over=%v", metrics, over)
			})
		}
	}
}

func feedbackAnswerAtBytes(t *testing.T, size int) string {
	t.Helper()
	answer := map[string]any{"facts": []any{}, "notGeneralisableReason": ""}
	base, _ := json.Marshal(map[string]any{"result": answer})
	answer["notGeneralisableReason"] = strings.Repeat("x", size-len(base))
	encoded, _ := json.Marshal(map[string]any{"result": answer})
	if len(encoded) != size {
		t.Fatal("wrong journal answer bytes")
	}
	return extractionText(t, answer)
}

func TestFeedbackAnswerCapAndNoteOnlyRepairThroughNativeEngine(t *testing.T) {
	t.Parallel()
	for _, initialBytes := range []int{6144, 6145} {
		for _, secondFault := range []bool{false, true} {
			if initialBytes == 6144 && secondFault {
				continue
			}
			t.Run(fmt.Sprintf("bytes-%d/second-fault-%v", initialBytes, secondFault), func(t *testing.T) {
				f := newExtractionFixture(t)
				calls := 0
				f.engine.Model = feedbackModel{modelFunc(func(_ context.Context, request completion.Request) (completion.Result, error) {
					calls++
					if calls == 2 {
						var envelope map[string]any
						if err := json.Unmarshal([]byte(request.Messages[1].Content), &envelope); err != nil {
							t.Fatal(err)
						}
						if envelope["previousOutputJson"] != nil || envelope["originalInstructions"] != nil || extractionText(t, envelope["validationErrors"]) != `["answer_bytes"]` || strings.Contains(request.Messages[1].Content, strings.Repeat("x", 100)) {
							t.Fatal("unbounded answer reached repair")
						}
					}
					size := initialBytes
					if calls == 2 && !secondFault {
						size = 6144
					}
					return completion.Result{Text: feedbackAnswerAtBytes(t, size), Thinking: request.Thinking}, nil
				})}
				response := f.engine.Run(context.Background(), process.Request{ProcessID: f.publication.ProcessID, Arguments: map[string]any{"snapshot": feedbackCalls(t)[0].Snapshot}})
				status, outcome, wantCalls := "completed", "not-generalisable", 1
				if initialBytes > 6144 {
					wantCalls = 2
				}
				if secondFault {
					status, outcome = "partial", "contract-failure"
				}
				receipt := requireFeedbackReceipt(t, response, status)
				if calls != wantCalls || receipt["feedback"].([]any)[0].(map[string]any)["outcome"] != outcome {
					t.Fatal(calls, receipt)
				}
				before := len(f.store.writes)
				replay, replayCalls := f.run(t, feedbackCalls(t)[0].Snapshot)
				requireFeedbackReceipt(t, replay, "completed")
				if replayCalls != 0 || len(f.store.writes) != before {
					t.Fatal("answer-cap outcome did not settle")
				}
			})
		}
	}
}

func TestFeedbackSiblingReservationIsIndependentOfEarlierAnswer(t *testing.T) {
	t.Parallel()
	control := newExtractionFixture(t)
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["feedback"].(map[string]any)["comment"] = "x"
	snapshot["feedback"].(map[string]any)["override"] = map[string]any{"reason": "synthetic override", "overriddenBand": 2, "filter": "synthetic", "recordedAt": "2026-12-17T09:00:00Z"}
	snapshot["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{"x"}
	python, observations, _ := process.FeedbackObservedPython(t)
	control.engine.Python = python
	response, calls := control.run(t, snapshot, feedbackAnswerAtBytes(t, 6144), feedbackAnswerAtBytes(t, 6144))
	requireFeedbackReceipt(t, response, "completed")
	if calls != 2 || len(observations()) != 2 {
		t.Fatal("otherwise-valid two-item control failed")
	}
	input := observations()[0].Input
	input["state"].(map[string]any)["cursor"] = float64(1)
	input, _, padding := feedbackAtGate(t, input, "x", false)
	feedbackSetPadding(input, padding+"x", false)
	metrics := process.FeedbackBudgetProbe(t, input)
	if feedbackGateSlack(metrics) != -1 || metrics["T"]-metrics["F"] != 6144 || metrics["M"]+metrics["N"]+metrics["F"] > 31744 {
		t.Fatalf("fixture does not isolate c=1 sibling charge: %v", metrics)
	}
	for _, answerBytes := range []int{128, 6144} {
		t.Run(fmt.Sprint(answerBytes), func(t *testing.T) {
			f := newExtractionFixture(t)
			response, calls := f.run(t, input["snapshot"].(map[string]any), feedbackAnswerAtBytes(t, answerBytes))
			receipt := requireFeedbackReceipt(t, response, "partial")
			items := receipt["feedback"].([]any)
			if calls != 1 || items[0].(map[string]any)["outcome"] != "not-generalisable" || items[1].(map[string]any)["outcome"] != "input-too-large" {
				t.Fatal(calls, receipt)
			}
		})
	}
}

func TestFeedbackCatalogueUsesRenderedAndRetainedInclusiveHalfBound(t *testing.T) {
	t.Parallel()
	charge := func(pairs []map[string]any) int {
		raw, _ := json.Marshal(pairs)
		wire, _ := json.Marshal(string(raw))
		return len(raw) - 2 + len(wire) - 4
	}
	pairs := []map[string]any{{"category": "skills", "subject": "synthetic"}}
	base := charge(pairs)
	pairs[0]["subject"] = "synthetic" + strings.Repeat("x", (15872-base)/2)
	if charge(pairs) != 15872 {
		t.Fatal("not exact catalogue half boundary")
	}
	for _, over := range []bool{false, true} {
		t.Run(fmt.Sprint(over), func(t *testing.T) {
			t.Parallel()
			f := newExtractionFixture(t)
			rows := []map[string]any{{"category": "skills", "subject": pairs[0]["subject"]}}
			if over {
				rows[0]["subject"] = rows[0]["subject"].(string) + "x"
			}
			raw, _ := json.Marshal(rows)
			if over && (len(raw) >= 15872 || charge(rows) != 15874) {
				t.Fatal("not isolated rendered-plus-retained cost")
			}
			injectFeedbackCatalogue(t, f, rows)
			before := len(f.store.writes)
			var response process.Response
			var calls int
			if over {
				response, calls = f.run(t, feedbackCalls(t)[0].Snapshot)
			} else {
				response, calls = f.run(t, feedbackCalls(t)[0].Snapshot, `{"facts":[],"notGeneralisableReason":"synthetic"}`)
			}
			status := "completed"
			if over {
				status = "failed"
			}
			receipt := requireFeedbackReceipt(t, response, status)
			if over && (calls != 0 || len(f.store.writes) != before || !strings.Contains(fmt.Sprint(receipt["error"]), "catalogue_bound")) || !over && calls != 1 {
				t.Fatal(calls, receipt)
			}
		})
	}
}

func TestFeedbackOversizedNativeAnswerAbortsBeforeAuthoredRepairAndWrite(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	before := len(f.store.writes)
	response, calls := f.run(t, feedbackCalls(t)[0].Snapshot, strings.Repeat("x", 33000))
	if response.Error == nil || response.Error.Code != "transport_bound" || calls != 1 || len(f.store.writes) != before || len(response.Output) != 0 {
		t.Fatalf("unexpected native oversized-reply boundary: %+v calls=%d writes=%d", response.Error, calls, len(f.store.writes)-before)
	}
}

func TestFeedbackByteEstimatorMatchesNativeHTMLSeparatorsAndNumbers(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["skills"] = []any{"<&>\u2028\u2029\b\t\rÄ😀", 1.0, 0.0000001, 0.000001, 1e20, 1e21, 1234.5}
	python, observations, _ := process.FeedbackObservedPython(t)
	f.engine.Python = python
	calls := 0
	f.engine.Model = feedbackModel{modelFunc(func(_ context.Context, request completion.Request) (completion.Result, error) {
		rows := observations()
		if len(rows) != 1 {
			t.Fatal("missing native numeric hook")
		}
		metrics := process.FeedbackBudgetProbe(t, rows[0].Input)
		wire, _ := json.Marshal(request.Messages)
		if len(wire) != metrics["M"] || rows[0].StdoutBytes != metrics["H"] {
			t.Fatalf("native numeric/escaping size mismatch: wire=%d/%d hook=%d/%d", len(wire), metrics["M"], rows[0].StdoutBytes, metrics["H"])
		}
		calls++
		return completion.Result{Text: `{"facts":[],"notGeneralisableReason":"synthetic"}`, Thinking: request.Thinking}, nil
	})}
	response := f.engine.Run(context.Background(), process.Request{ProcessID: f.publication.ProcessID, Arguments: map[string]any{"snapshot": snapshot}})
	requireFeedbackReceipt(t, response, "completed")
	if calls != 1 {
		t.Fatal(calls)
	}
}
