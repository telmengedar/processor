package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/process"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestFeedbackMechanicalReadFailureStopsBeforeModelAndWrite(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"missing-reference", "duplicate-reference", "foreign-root", "foreign-type", "malformed-page", "unsent-feedback-key", "duplicate-feedback-key", "catalogue-bound", "catalogue-result-bound"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			fixture := newExtractionFixture(t)
			fixture.store.listReply = func(query url.Values, rows []map[string]any) map[string]any {
				kind := query.Get("type")
				envelope := func(rows []map[string]any) map[string]any { return map[string]any{"result": rows, "total": len(rows)} }
				if kind == "location-reference" {
					switch mode {
					case "missing-reference":
						return envelope([]map[string]any{})
					case "duplicate-reference":
						copy := map[string]any{}
						for k, v := range rows[0] {
							copy[k] = v
						}
						copy["id"] = 999999
						return envelope(append(rows, copy))
					case "foreign-root":
						rows[0]["rootNodeId"] = fixture.root + 1
					case "foreign-type":
						rows[0]["type"] = "memory-root"
					case "malformed-page":
						return map[string]any{"total": 1}
					}
				}
				if kind == "feedback" && (mode == "unsent-feedback-key" || mode == "duplicate-feedback-key") {
					name := "Feedback rating 900010100"
					if mode == "duplicate-feedback-key" {
						name = "Feedback rating 9000101"
					}
					rows = []map[string]any{{"id": 999998, "type": "feedback", "name": name, "content": "Synthetic unrelated feedback", "rootNodeId": fixture.root}}
					if mode == "duplicate-feedback-key" {
						rows = append(rows, map[string]any{"id": 999999, "type": "feedback", "name": name, "content": "Synthetic duplicate feedback", "rootNodeId": fixture.root})
					}
				}
				if kind == "topic" && mode == "catalogue-result-bound" {
					rows = []map[string]any{{"id": 999999, "type": "topic", "name": "Topic skills: x", "content": strings.Repeat("x", 262144), "rootNodeId": fixture.root}}
				}
				if kind == "topic" && mode == "catalogue-bound" {
					rows = []map[string]any{}
					for i := 0; i < 40; i++ {
						subject := fmt.Sprintf("synthetic-%d-%s", i, strings.Repeat("s", 500))
						body := "Synthetic topic\n\nFields\ncategory: \"skills\"\nsubject: " + extractionText(t, subject)
						rows = append(rows, map[string]any{"id": 900000 + i, "type": "topic", "name": "Topic skills: " + subject, "content": body, "rootNodeId": fixture.root})
					}
				}
				return envelope(rows)
			}
			before := len(fixture.store.writes)
			response, calls := fixture.run(t, feedbackCalls(t)[0].Snapshot)
			receipt := requireFeedbackReceipt(t, response, "failed")
			if calls != 0 || len(fixture.store.writes) != before || receipt["appliedToEnd"] != false {
				t.Fatalf("read failure leaked calls=%d writes=%d receipt=%v", calls, len(fixture.store.writes)-before, receipt)
			}
			if mode == "catalogue-bound" && !strings.Contains(receipt["error"].(string), "catalogue_bound") {
				t.Fatal(receipt)
			}
			if mode == "catalogue-result-bound" && !strings.Contains(receipt["error"].(string), "tool_output_bound") {
				t.Fatal(receipt)
			}
		})
	}
}

func TestFeedbackSnapshotRejectionHasNoReadModelOrWrite(t *testing.T) {
	t.Parallel()
	fixture := newExtractionFixture(t)
	for _, mode := range []string{"missing-id", "applicant-profile", "extra-envelope", "bad-time", "bad-coordinate", "bad-rating", "bad-override", "caller-budget"} {
		t.Run(mode, func(t *testing.T) {
			snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
			switch mode {
			case "missing-id":
				delete(snapshot["application"].(map[string]any), "applicationId")
			case "applicant-profile":
				snapshot["applicant"].(map[string]any)["name"] = "Synthetic forbidden profile field"
			case "extra-envelope":
				snapshot["root"] = 777
			case "bad-time":
				snapshot["snapshotAt"] = "not UTC"
			case "bad-coordinate":
				snapshot["job"].(map[string]any)["latitude"] = 91
			case "bad-rating":
				snapshot["feedback"].(map[string]any)["rating"] = "INVALID"
			case "bad-override":
				snapshot["feedback"].(map[string]any)["override"] = map[string]any{"reason": "synthetic missing timestamp"}
			case "caller-budget":
				snapshot["extractInputBytes"] = 9999999
			}
			beforeWrites, beforeReads := len(fixture.store.writes), len(fixture.store.reads)
			response, calls := fixture.run(t, snapshot)
			requireFeedbackReceipt(t, response, "rejected")
			if calls != 0 || len(fixture.store.writes) != beforeWrites || len(fixture.store.reads) != beforeReads {
				t.Fatal("rejected snapshot reached effect/model/read")
			}
		})
	}
}

func TestFeedbackStandaloneSetupAndIngestUsePinnedSharedRoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &feedbackHTTP{nodes: map[int64]map[string]any{}, edges: map[[2]int64]process.Edge{}}
	srv := httptest.NewServer(http.HandlerFunc(store.serve))
	defer srv.Close()
	client := divoid.NewClient(srv.URL, "synthetic", srv.Client(), nil)
	setup, err := process.Import(ctx, client, process.FeedbackSetup())
	if err != nil {
		t.Fatal(err)
	}
	python := process.FeedbackFixturePython(t)
	setupResponse := (&process.Engine{Graph: client, Python: python}).Run(ctx, process.Request{ProcessID: setup.ProcessID, Arguments: map[string]any{"request": map[string]any{}}})
	if setupResponse.Error != nil || setupResponse.Status != "completed" {
		t.Fatal(setupResponse)
	}
	root := setup.Members["data_root"]
	pin := process.FeedbackMemoryRoot{ID: root, SHA256: process.Hash("Feedback memory (mamgo)")}
	ingest, err := process.ImportFeedback(ctx, client, process.FeedbackIngest(), pin)
	if err != nil {
		t.Fatal(err)
	}
	if ingest.ProcessID == setup.ProcessID || ingest.Members["data_root"] != root {
		t.Fatal("process roots/data root not isolated/shared correctly")
	}
	roots := 0
	for _, node := range store.nodes {
		if node["type"] == "memory-root" {
			roots++
		}
	}
	if roots != 1 {
		t.Fatal("memory root allocated again")
	}
	fixture := &extractionFixture{store: store, client: client, engine: &process.Engine{Graph: client, Python: python}, publication: ingest, root: root}
	call := feedbackCalls(t)[0]
	response, calls := fixture.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
	requireFeedbackReceipt(t, response, "completed")
	if calls != 1 {
		t.Fatal(calls)
	}
	var reference map[string]any
	if err := json.Unmarshal([]byte(fixture.node("Location reference")["content"].(string)), &reference); err != nil {
		t.Fatal(err)
	}
	if len(reference["areas"].([]any)) != 39 || len(reference["stateAliases"].(map[string]any)) != 54 {
		t.Fatal("public reference seed mismatch")
	}
	before := len(store.writes)
	bad, badCalls := fixture.run(t, map[string]any{"setup": true})
	requireFeedbackReceipt(t, bad, "rejected")
	if badCalls != 0 || len(store.writes) != before {
		t.Fatal("ingest accepted setup override")
	}
}

func TestFeedbackExactFactReadFailureStopsUnitAfterJudgement(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	f.store.listReply = func(q url.Values, rows []map[string]any) map[string]any {
		if q.Get("type") == "fact" {
			return map[string]any{"total": 1, "result": []map[string]any{{"id": 999999, "type": "fact", "name": "Fact Customer 90002 | demand | topic 0123456789abcdef", "content": "Synthetic foreign scope", "rootNodeId": f.root}}}
		}
		return map[string]any{"total": len(rows), "result": rows}
	}
	call := feedbackCalls(t)[0]
	response, calls := f.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
	receipt := requireFeedbackReceipt(t, response, "failed")
	if calls != 1 || receipt["llmCalls"] != float64(1) || receipt["phase"] != "facts" || f.node("Feedback rating 9000101") != nil {
		t.Fatal(calls, receipt)
	}
	if node := f.node("Application 9000101"); node == nil || feedbackFields(t, node)["snapshotAt"] != nil {
		t.Fatal("K failure advanced marker", node)
	}
}
