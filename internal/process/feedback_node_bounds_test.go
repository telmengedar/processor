package process_test

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func feedbackASCIIBytes(t *testing.T, value any) int {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("python3", "-I", "-c", "import json,sys;print(len(json.dumps(json.load(sys.stdin),allow_nan=False,separators=(',',':')).encode()))")
	command.Stdin = bytes.NewReader(raw)
	output, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err = json.Unmarshal(output, &count); err != nil {
		t.Fatal(err)
	}
	return count
}

func feedbackNodePrototypes(t *testing.T) (map[string]any, map[string]any) {
	t.Helper()
	f := newExtractionFixture(t)
	python, _, writes := process.FeedbackObservedPython(t)
	f.engine.Python = python
	answer := map[string]any{"facts": []any{map[string]any{"statement": "Prüfe.", "polarity": "demand", "scope": "job", "category": "skills", "topic": "x"}}}
	response, calls := f.run(t, feedbackCalls(t)[0].Snapshot, extractionText(t, answer))
	requireFeedbackReceipt(t, response, "completed")
	if calls != 1 {
		t.Fatal(calls)
	}
	var fact, topic map[string]any
	for _, write := range writes() {
		plan := write.Projection["plan"].(map[string]any)
		for _, value := range func() []any { rows, _ := plan["nodes"].([]any); return rows }() {
			node := value.(map[string]any)
			if node["type"] == "fact" {
				fact = node
			}
			if node["type"] == "topic" {
				topic = node
			}
		}
	}
	if fact == nil || topic == nil {
		t.Fatal("public model result did not create both nodes")
	}
	return fact, topic
}

func feedbackSizedNode(t *testing.T, prototype map[string]any, subject, statement string, fullCache bool) map[string]any {
	t.Helper()
	node := cloneFeedback(t, prototype)
	fields := feedbackFields(t, node)
	key := "Topic skills: " + strings.TrimSpace(subject)
	if node["type"] == "fact" {
		key = "Fact Job 900101 | demand | skills: " + strings.TrimSpace(subject)
		fields["topic"], fields["statement"] = subject, statement
		if fullCache {
			entry := fields["evidence"].([]any)[0]
			cache := make([]any, 200)
			for i := range cache {
				cache[i] = entry
			}
			fields["evidence"], fields["evidenceListed"], fields["support"] = cache, 200, 200
		}
	} else {
		fields["subject"] = subject
	}
	node["key"], node["name"], node["content"] = key, key, feedbackTestBody(t, key, fields)
	return node
}

func TestFeedbackFullCacheFactExactNodeBoundSettlesAndOneByteOverRepairsThenSettles(t *testing.T) {
	fact, _ := feedbackNodePrototypes(t)
	low, high := 1, 5000
	for low < high {
		mid := (low + high + 1) / 2
		if feedbackASCIIBytes(t, feedbackSizedNode(t, fact, strings.Repeat("x", mid), "Prüfe.", true)) <= 16384 {
			low = mid
		} else {
			high = mid - 1
		}
	}
	subject := strings.Repeat("x", low)
	statement := "Prüfe." + strings.Repeat("x", 16384-feedbackASCIIBytes(t, feedbackSizedNode(t, fact, subject, "Prüfe.", true)))
	if feedbackASCIIBytes(t, feedbackSizedNode(t, fact, subject, statement, true)) != 16384 {
		t.Fatal("not exact full-cache node boundary")
	}
	for _, over := range []bool{false, true} {
		name := "exact"
		if over {
			name = "one-byte-over"
		}
		t.Run(name, func(t *testing.T) {
			text := statement
			if over {
				text += "x"
			}
			if feedbackASCIIBytes(t, feedbackSizedNode(t, fact, subject, text, true)) != 16384+len(text)-len(statement) {
				t.Fatal("wrong full-cache offset")
			}
			answer := extractionText(t, map[string]any{"facts": []any{map[string]any{"statement": text, "polarity": "demand", "scope": "job", "category": "skills", "topic": subject}}})
			f := newExtractionFixture(t)
			var response process.Response
			var calls int
			if over {
				response, calls = f.run(t, feedbackCalls(t)[0].Snapshot, answer, answer)
			} else {
				response, calls = f.run(t, feedbackCalls(t)[0].Snapshot, answer)
			}
			status, outcome, wantCalls := "completed", "facts:1", 1
			if over {
				status, outcome, wantCalls = "partial", "contract-failure", 2
			}
			receipt := requireFeedbackReceipt(t, response, status)
			if calls != wantCalls || receipt["feedback"].([]any)[0].(map[string]any)["outcome"] != outcome {
				t.Fatal(calls, receipt)
			}
			before := len(f.store.writes)
			replay, replayCalls := f.run(t, feedbackCalls(t)[0].Snapshot)
			requireFeedbackReceipt(t, replay, "completed")
			if replayCalls != 0 || len(f.store.writes) != before {
				t.Fatal("node contract outcome did not settle")
			}
		})
	}
}

func TestFeedbackTopicExactNodeComponentBoundAndCoupledOversizeRepair(t *testing.T) {
	fact, topic := feedbackNodePrototypes(t)
	low, high := 1, 6000
	for low < high {
		mid := (low + high + 1) / 2
		if feedbackASCIIBytes(t, feedbackSizedNode(t, topic, strings.Repeat("x", mid), "", false)) <= 16384 {
			low = mid
		} else {
			high = mid - 1
		}
	}
	subject := strings.Repeat("x", low)
	subject += strings.Repeat(" ", 16384-feedbackASCIIBytes(t, feedbackSizedNode(t, topic, subject, "", false)))
	exact := feedbackSizedNode(t, topic, subject, "", false)
	over := feedbackSizedNode(t, topic, subject+" ", "", false)
	if feedbackASCIIBytes(t, exact) != 16384 || feedbackASCIIBytes(t, over) != 16385 {
		t.Fatal("not exact topic component boundary")
	}
	if err := process.FeedbackValidateDerivedNode(t, exact); err != nil {
		t.Fatal(err)
	}
	if err := process.FeedbackValidateDerivedNode(t, over); err == nil {
		t.Fatal("oversized topic component admitted")
	}
	factBytes := feedbackASCIIBytes(t, feedbackSizedNode(t, fact, subject, "Prüfe.", true))
	if factBytes <= 16384 {
		t.Fatal("coupled fact size assumption unproven")
	}
	t.Logf("topic component16384B; coupled full-cache fact%dB, so topic-exact is not a jointly admissible public output", factBytes)
	answer := extractionText(t, map[string]any{"facts": []any{map[string]any{"statement": "Prüfe.", "polarity": "demand", "scope": "job", "category": "skills", "topic": subject + " "}}})
	f := newExtractionFixture(t)
	response, calls := f.run(t, feedbackCalls(t)[0].Snapshot, answer, answer)
	receipt := requireFeedbackReceipt(t, response, "partial")
	if calls != 2 || receipt["feedback"].([]any)[0].(map[string]any)["outcome"] != "contract-failure" {
		t.Fatal(calls, receipt)
	}
	before := len(f.store.writes)
	replay, replayCalls := f.run(t, feedbackCalls(t)[0].Snapshot)
	requireFeedbackReceipt(t, replay, "completed")
	if replayCalls != 0 || len(f.store.writes) != before {
		t.Fatal("oversized topic terminal replay did not settle")
	}
}
