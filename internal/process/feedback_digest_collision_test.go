package process_test

import (
	"context"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func TestFeedbackTopicDigestRegistryAcrossAnswersAndCatalogue(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"own-answer", "prior-answer", "catalogue"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := newExtractionFixture(t)
			b := process.FeedbackStructuralFixture()
			for i := range b.Nodes {
				if b.Nodes[i].Symbol == "feedback_code" {
					b.Nodes[i].Body = b.Nodes[i].Body.(string) + "\n_collision_digest=topic_digest\ndef topic_digest(key):\n value=_collision_digest(key)\n return '0123456789abcdef' if key in ['Topic skills: first','Topic skills: second'] else value\n"
				}
			}
			publication, err := process.ImportFeedback(context.Background(), f.client, b, process.FeedbackMemoryRoot{ID: f.root, SHA256: process.Hash("Feedback memory (mamgo)")})
			if err != nil {
				t.Fatal(err)
			}
			f.publication = publication
			answer := func(topics ...string) string {
				facts := []any{}
				for _, topic := range topics {
					facts = append(facts, map[string]any{"statement": "Prüfe.", "polarity": "demand", "scope": "job", "category": "skills", "topic": topic})
				}
				return extractionText(t, map[string]any{"facts": facts})
			}
			snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
			var replies []string
			wantCalls, wantStatus := 2, "completed"
			switch mode {
			case "own-answer":
				replies = []string{answer("first", "second"), answer("first")}
			case "prior-answer":
				snapshot["feedback"].(map[string]any)["override"] = map[string]any{"reason": "Synthetic second unit.", "recordedAt": "2026-12-18T10:00:00Z"}
				replies = []string{answer("first"), answer("second"), answer("second")}
				wantCalls, wantStatus = 3, "partial"
			case "catalogue":
				r, _ := f.run(t, snapshot, answer("first"))
				requireFeedbackReceipt(t, r, "completed")
				snapshot["snapshotAt"] = "2026-12-19T10:00:00Z"
				snapshot["feedback"].(map[string]any)["comment"] = "synthetic new input"
				replies = []string{answer("second"), answer("second")}
				wantStatus = "partial"
			}
			response, calls := f.run(t, snapshot, replies...)
			requireFeedbackReceipt(t, response, wantStatus)
			if calls != wantCalls || f.node("Topic skills: second") != nil {
				t.Fatal("collision escaped contract", calls)
			}
			for _, node := range f.store.nodes {
				if node["type"] == "topic" && !strings.Contains(node["name"].(string), "first") {
					t.Fatal("unexpected topic", node)
				}
			}
			assertProtocolGraphInvariant(t, f)
			before := len(f.store.writes)
			response, calls = f.run(t, snapshot)
			requireFeedbackReceipt(t, response, "completed")
			if calls != 0 || len(f.store.writes) != before {
				t.Fatal("collision settlement replay", calls)
			}
		})
	}
}
