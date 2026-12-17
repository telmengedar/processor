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

func TestFeedbackDigestNodeComponentBoundsAndPublicOversizeRepair(t *testing.T) {
	t.Parallel()
	fact, topic := feedbackNodePrototypes(t)
	for _, prototype := range []map[string]any{fact, topic} {
		t.Run(prototype["type"].(string), func(t *testing.T) {
			exact := cloneFeedback(t, prototype)
			exact["content"] = exact["content"].(string) + strings.Repeat("x", 16384-feedbackASCIIBytes(t, exact))
			if feedbackASCIIBytes(t, exact) != 16384 {
				t.Fatal("wrong native component boundary")
			}
			if err := process.FeedbackValidateDerivedNode(t, exact); err != nil {
				t.Fatal(err)
			}
			exact["content"] = exact["content"].(string) + "x"
			if feedbackASCIIBytes(t, exact) != 16385 {
				t.Fatal("wrong native component offset")
			}
			if err := process.FeedbackValidateDerivedNode(t, exact); err == nil {
				t.Fatal("oversized component accepted")
			}
		})
	}
	subject := strings.Repeat("Ä", 800)
	answer := extractionText(t, map[string]any{"facts": []any{map[string]any{"statement": "Prüfe.", "polarity": "demand", "scope": "job", "category": "skills", "topic": subject}}})
	f := newExtractionFixture(t)
	response, calls := f.run(t, feedbackCalls(t)[0].Snapshot, answer, answer)
	receipt := requireFeedbackReceipt(t, response, "partial")
	if calls != 2 || receipt["feedback"].([]any)[0].(map[string]any)["outcome"] != "contract-failure" {
		t.Fatal(calls, receipt)
	}
	for _, node := range f.store.nodes {
		if node["type"] == "topic" || node["type"] == "fact" {
			t.Fatal("unrepresentable model node persisted")
		}
	}
	before := len(f.store.writes)
	response, calls = f.run(t, feedbackCalls(t)[0].Snapshot)
	requireFeedbackReceipt(t, response, "completed")
	if calls != 0 || len(f.store.writes) != before {
		t.Fatal("oversize replay did not settle")
	}
}
