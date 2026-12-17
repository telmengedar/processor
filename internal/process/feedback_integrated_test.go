package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
)

func TestFeedbackSharedNativeIngestConsolidationGuidanceAndTerminalReplay(t *testing.T) {
	f := newExtractionFixture(t)
	f.arrangeThroughF2(t)
	ingest := f.publication
	pin := process.FeedbackMemoryRoot{ID: f.root, SHA256: process.Hash("Feedback memory (mamgo)")}
	consolidation, err := process.ImportFeedback(context.Background(), f.client, process.FeedbackConsolidation(), pin)
	if err != nil {
		t.Fatal(err)
	}
	guidance, err := process.ImportFeedback(context.Background(), f.client, process.FeedbackGuidance(), pin)
	if err != nil {
		t.Fatal(err)
	}
	if consolidation.ProcessID == ingest.ProcessID || guidance.ProcessID == ingest.ProcessID || guidance.ProcessID == consolidation.ProcessID || consolidation.Members["data_root"] != f.root || guidance.Members["data_root"] != f.root {
		t.Fatal("shared memory/distinct process roots not preserved")
	}
	checksByTopic := map[string]map[string]any{
		"Staplerschein":       {"category": "certificates", "check": "Prüfe den gültigen Staplerschein für alle Lagerjobs.", "strength": "must"},
		"Pendeldistanz":       {"category": "location", "check": "Prüfe eine Anfahrt von höchstens 30 km.", "condition": "Für Job Lagermitarbeiter Staplerfahrer (m/w/d)", "strength": "must"},
		"Schichtbereitschaft": {"category": "tasks", "check": "Prüfe die Schichtbereitschaft.", "condition": "Für Job Kommissionierer (m/w/d)", "strength": "must"},
		"Deutschkenntnisse":   {"category": "languages", "check": "Prüfe Deutschkenntnisse auf B1-Niveau.", "condition": "Für Job Produktionshelfer (m/w/d)", "strength": "must"},
	}
	calls := 0
	f.engine.Model = feedbackModel{modelFunc(func(_ context.Context, request completion.Request) (completion.Result, error) {
		var envelope struct {
			Input struct {
				Facts []map[string]any `json:"facts"`
			} `json:"input"`
		}
		if err := json.Unmarshal([]byte(request.Messages[1].Content), &envelope); err != nil {
			t.Fatal(err)
		}
		want := 4 - calls
		if len(envelope.Input.Facts) != want || len(request.Tools) != 0 || !reflect.DeepEqual(request.Thinking, completion.NamedThinking("medium")) {
			t.Fatalf("unexpected consolidation turn: facts=%d want=%d", len(envelope.Input.Facts), want)
		}
		checks := []any{}
		for _, fact := range envelope.Input.Facts {
			fixed, ok := checksByTopic[fact["topic"].(string)]
			if !ok {
				t.Fatalf("unexpected fixture topic %v", fact["topic"])
			}
			check := map[string]any{}
			for key, value := range fixed {
				check[key] = value
			}
			check["basis"] = []any{fact["handle"]}
			checks = append(checks, check)
		}
		calls++
		return completion.Result{Text: extractionText(t, map[string]any{"checks": checks, "omitted": []any{}}), Thinking: request.Thinking}, nil
	})}
	beforeReads := len(f.store.reads)
	response := f.engine.Run(context.Background(), process.Request{ProcessID: consolidation.ProcessID, Arguments: map[string]any{"customerId": 90001}})
	receipt := requireFeedbackReceipt(t, response, "completed")
	nodes, edges := f.counts()
	if calls != 2 || nodes != 47 || edges != 70 || receipt["rejectedRule1"] != float64(8) || receipt["rejectedRule2"] != float64(7) || len(f.store.reads)-beforeReads != 7 {
		t.Fatalf("E %d/%d calls=%d reads=%d receipt=%v", nodes, edges, calls, len(f.store.reads)-beforeReads, receipt)
	}
	facts := []string{"Fact Customer 90001 | demand | certificates: staplerschein", "Fact Job 900101 | demand | location: pendeldistanz", "Fact Job 900102 | demand | tasks: schichtbereitschaft", "Fact Job 900103 | demand | languages: deutschkenntnisse"}
	contentBefore := map[string]any{}
	for index, key := range []string{"Insight Customer 90001", "Insight Customer 90001 | Job category 17"} {
		insight := f.node(key)
		fields := feedbackFields(t, insight)
		count := 4 - index
		if fields["inputCount"] != float64(count) || fields["extractOutcome"] != "valid" || fields["basisPages"] != float64(1) || insight["skipEmbedding"] != false {
			t.Fatal(fields)
		}
		contentBefore[key] = insight["content"]
		basisKey := strings.Replace(key, "Insight ", "Insight basis ", 1) + " | part 1"
		basis := f.node(basisKey)
		lines := strings.Split(basis["content"].(string), "\n")
		if len(lines) != count+4 || lines[0] != key || lines[1] != fields["inputFingerprint"] || lines[2] != fields["consolidatedAt"] || lines[3] != "1" || basis["skipEmbedding"] != true {
			t.Fatal("basis header/page mismatch", lines)
		}
		checkNumbers := []int{2, 3, 4, 1}
		if index == 1 {
			checkNumbers = []int{1, 2, 3}
		}
		for i, factKey := range facts[:count] {
			if lines[4+i] != fmt.Sprintf("%s → checks %d", factKey, checkNumbers[i]) {
				t.Fatalf("basis mapping %q", lines[4+i])
			}
			edge := f.store.edges[feedbackPair(insight["id"].(int64), f.node(factKey)["id"].(int64))]
			if edge.Source != insight["id"] || edge.Target != f.node(factKey)["id"] || edge.Context != "derived-from" || edge.LinkType != "Unidirectional" {
				t.Fatal(edge)
			}
		}
		basisEdge := f.store.edges[feedbackPair(basis["id"].(int64), insight["id"].(int64))]
		if basisEdge.Source != basis["id"] || basisEdge.Target != insight["id"] || basisEdge.Context != "basis-of" {
			t.Fatal(basisEdge)
		}
	}
	before := len(f.store.writes)
	replay := f.engine.Run(context.Background(), process.Request{ProcessID: consolidation.ProcessID, Arguments: map[string]any{"customerId": 90001}})
	requireFeedbackReceipt(t, replay, "completed")
	if calls != 2 || len(f.store.writes) != before {
		t.Fatal("E replay called or wrote")
	}
	f.engine.Model = feedbackModel{modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		t.Fatal("guidance called model")
		return completion.Result{}, nil
	})}
	for index, jobIndex := range []int{0, 6} {
		snapshot := feedbackCalls(t)[jobIndex].Snapshot
		question := cloneFeedback(t, snapshot["job"].(map[string]any))
		question["customerId"] = 90001
		question["mgoCategory"] = question["mgoCategory"].(map[string]any)["value"]
		beforeReads = len(f.store.reads)
		answer := f.engine.Run(context.Background(), process.Request{ProcessID: guidance.ProcessID, Arguments: map[string]any{"question": question}})
		if answer.Error != nil {
			t.Fatal(answer.Error)
		}
		value := jsonNormalized(t, answer.Output["answer"]).(map[string]any)
		wantRow := float64(8 + index)
		if value["found"] != true || value["scope"].(map[string]any)["row"] != wantRow || len(f.store.reads)-beforeReads != 2 || len(f.store.writes) != before {
			t.Fatal(value)
		}
	}
	f.publication = ingest
	h := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	h["snapshotAt"] = "2026-12-19T09:00:00Z"
	h["application"].(map[string]any)["status"] = map[string]any{"value": 4, "label": "Interview"}
	h["feedback"].(map[string]any)["comment"] = "Kein Staplerschein vorhanden."
	terminal, terminalCalls := f.run(t, h, "{", `{"facts":[{}]}`)
	requireFeedbackReceipt(t, terminal, "partial")
	nodes, edges = f.counts()
	if terminalCalls != 2 || nodes != 46 || edges != 64 {
		t.Fatalf("H %d/%d calls=%d", nodes, edges, terminalCalls)
	}
	for key, body := range contentBefore {
		if f.node(key)["content"] != body {
			t.Fatal("ingest rewrote insight", key)
		}
	}
	before = len(f.store.writes)
	terminalReplay, replayCalls := f.run(t, h)
	requireFeedbackReceipt(t, terminalReplay, "completed")
	if replayCalls != 0 || len(f.store.writes) != before {
		t.Fatal("H replay called or wrote")
	}
	t.Log("actual Client/HTTP fixture: A→F2 43/59; E47/70 with two model calls/seven reads; E replay0/0; G1/G2 two reads/no calls/writes; H46/64; H replay0/0")
}
