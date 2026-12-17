package process_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
)

type feedbackMeasurementCounts struct {
	Eligible         int `json:"eligible"`
	Facts            int `json:"facts"`
	NotGeneralisable int `json:"notGeneralisable"`
	ContractFailure  int `json:"contractFailure"`
	InputTooLarge    int `json:"inputTooLarge"`
}

type feedbackMeasurementUnit struct {
	Class   string `json:"class"`
	Outcome string `json:"outcome"`
}

type feedbackMeasurementProjection struct {
	Version  int                                  `json:"version"`
	Complete bool                                 `json:"complete"`
	Classes  map[string]feedbackMeasurementCounts `json:"classes"`
	Units    map[string]feedbackMeasurementUnit   `json:"units"`
}

func projectFeedbackMeasurements(t *testing.T, receipt map[string]any) feedbackMeasurementProjection {
	t.Helper()
	value, ok := receipt["measurements"].(map[string]any)
	if !ok {
		t.Fatal("producer omitted measurements")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var projected feedbackMeasurementProjection
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&projected); err != nil {
		t.Fatal(err)
	}
	if len(value) != 4 || projected.Version != 1 || value["complete"] == nil || len(projected.Classes) != 2 || len(projected.Units) > 3 || len(raw) > 1024 {
		t.Fatal("nonfinite producer shape", projected)
	}
	classes := value["classes"].(map[string]any)
	for _, name := range []string{"newFeedback", "existingFeedback"} {
		row, ok := classes[name].(map[string]any)
		if !ok || len(row) != 5 {
			t.Fatal("missing class counter", name)
		}
		for _, field := range []string{"eligible", "facts", "notGeneralisable", "contractFailure", "inputTooLarge"} {
			n, ok := row[field].(float64)
			if !ok || n < 0 || n > 3 || n != float64(int(n)) {
				t.Fatal("noninteger producer counter", name, field)
			}
		}
		c := projected.Classes[name]
		if projected.Complete && c.Facts+c.NotGeneralisable+c.ContractFailure+c.InputTooLarge != c.Eligible {
			t.Fatal("terminal denominator mismatch", name, c)
		}
	}
	for slot, unit := range projected.Units {
		if slot != "rating" && slot != "atsComment" && slot != "override" {
			t.Fatal("unbounded unit slot", slot)
		}
		if unit.Class != "newFeedback" && unit.Class != "existingFeedback" {
			t.Fatal("invalid class", unit)
		}
		if unit.Outcome != "facts" && unit.Outcome != "notGeneralisable" && unit.Outcome != "contractFailure" && unit.Outcome != "inputTooLarge" {
			t.Fatal("invalid outcome", unit)
		}
	}
	if strings.Contains(string(raw), "Feedback ") || strings.Contains(string(raw), "90001") || strings.Contains(string(raw), "PRIVATE_SENTINEL") {
		t.Fatal("identity or raw text in finite projection")
	}
	return projected
}

func requireFeedbackMeasurements(t *testing.T, receipt map[string]any, category, outcome, slot string) {
	t.Helper()
	m := projectFeedbackMeasurements(t, receipt)
	want := map[string]feedbackMeasurementCounts{"newFeedback": {}, "existingFeedback": {}}
	units := map[string]feedbackMeasurementUnit{}
	if category != "" {
		c := feedbackMeasurementCounts{Eligible: 1}
		switch outcome {
		case "facts":
			c.Facts = 1
		case "notGeneralisable":
			c.NotGeneralisable = 1
		case "contractFailure":
			c.ContractFailure = 1
		case "inputTooLarge":
			c.InputTooLarge = 1
		}
		want[category] = c
		units[slot] = feedbackMeasurementUnit{category, outcome}
	}
	if !m.Complete || !reflect.DeepEqual(m.Classes, want) || !reflect.DeepEqual(m.Units, units) {
		t.Fatal("producer metrics", m, want, units)
	}
}

func TestFeedbackMeasurementClassOutcomes(t *testing.T) {
	t.Parallel()
	for _, existing := range []bool{false, true} {
		for _, outcome := range []string{"facts", "notGeneralisable", "contractFailure", "inputTooLarge"} {
			t.Run(fmt.Sprintf("existing=%v/%s", existing, outcome), func(t *testing.T) {
				t.Parallel()
				f := newExtractionFixture(t)
				call := feedbackCalls(t)[0]
				snapshot := cloneFeedback(t, call.Snapshot)
				answer := extractionText(t, call.Extracted["rating"])
				if existing {
					r, _ := f.run(t, snapshot, answer)
					requireFeedbackReceipt(t, r, "completed")
					snapshot["snapshotAt"] = "2026-12-19T10:00:00Z"
					snapshot["feedback"].(map[string]any)["comment"] = "PRIVATE_SENTINEL existing input"
				}
				replies := []string{answer}
				callsExpected := 1
				status := "completed"
				switch outcome {
				case "notGeneralisable":
					replies = []string{`{"facts":[],"notGeneralisableReason":"PRIVATE_SENTINEL"}`}
				case "contractFailure":
					replies = []string{"{", "{"}
					callsExpected = 2
					status = "partial"
				case "inputTooLarge":
					snapshot["feedback"].(map[string]any)["comment"] = strings.Repeat("Ä", 20000)
					replies = nil
					callsExpected = 0
					status = "partial"
				}
				response, calls := f.run(t, snapshot, replies...)
				receipt := requireFeedbackReceipt(t, response, status)
				if calls != callsExpected {
					t.Fatal("wrong native judgement path", calls, callsExpected)
				}
				category := "newFeedback"
				if existing {
					category = "existingFeedback"
				}
				requireFeedbackMeasurements(t, receipt, category, outcome, "rating")
				fields := feedbackFields(t, f.node("Feedback rating 9000101"))
				if fields["measurements"] != nil || fields["measurementClass"] != nil {
					t.Fatal("measurement persisted in graph")
				}
				before := len(f.store.writes)
				response, calls = f.run(t, snapshot)
				receipt = requireFeedbackReceipt(t, response, "completed")
				requireFeedbackMeasurements(t, receipt, "", "", "")
				if calls != 0 || len(f.store.writes) != before {
					t.Fatal("measurement changed replay")
				}
			})
		}
	}
}

func TestFeedbackMeasurementEligibilityAndMetadataReextraction(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	call := feedbackCalls(t)[0]
	snapshot := cloneFeedback(t, call.Snapshot)
	answer := extractionText(t, call.Extracted["rating"])
	response, _ := f.run(t, snapshot, answer)
	receipt := requireFeedbackReceipt(t, response, "completed")
	requireFeedbackMeasurements(t, receipt, "newFeedback", "facts", "rating")
	originalText := feedbackFields(t, f.node("Feedback rating 9000101"))["text"]
	snapshot["snapshotAt"] = "2026-12-19T10:00:00Z"
	snapshot["job"].(map[string]any)["title"] = snapshot["job"].(map[string]any)["title"].(string) + " updated"
	response, calls := f.run(t, snapshot, answer)
	receipt = requireFeedbackReceipt(t, response, "completed")
	requireFeedbackMeasurements(t, receipt, "existingFeedback", "facts", "rating")
	if calls != 1 || feedbackFields(t, f.node("Feedback rating 9000101"))["text"] != originalText {
		t.Fatal("metadata-only control changed text")
	}
	snapshot["snapshotAt"] = "2026-12-19T11:00:00Z"
	snapshot["feedback"] = map[string]any{"rating": "ThumbsDown"}
	response, calls = f.run(t, snapshot)
	receipt = requireFeedbackReceipt(t, response, "completed")
	requireFeedbackMeasurements(t, receipt, "", "", "")
	if calls != 0 {
		t.Fatal("bare rating called model")
	}
	snapshot["snapshotAt"] = "2026-12-19T12:00:00Z"
	snapshot["feedback"] = map[string]any{}
	response, calls = f.run(t, snapshot)
	receipt = requireFeedbackReceipt(t, response, "completed")
	requireFeedbackMeasurements(t, receipt, "", "", "")
	if calls != 0 || f.node("Feedback rating 9000101") != nil {
		t.Fatal("withdraw eligibility")
	}
}

func TestFeedbackMeasurementFixedKindSlots(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["feedback"] = map[string]any{"rating": "ThumbsDown", "commentSource": "Ats", "comment": "PRIVATE_SENTINEL ATS", "override": map[string]any{"reason": "PRIVATE_SENTINEL override", "recordedAt": "2026-12-18T10:00:00Z"}}
	empty := `{"facts":[],"notGeneralisableReason":"PRIVATE_SENTINEL"}`
	response, calls := f.run(t, snapshot, empty, empty)
	receipt := requireFeedbackReceipt(t, response, "completed")
	m := projectFeedbackMeasurements(t, receipt)
	want := map[string]feedbackMeasurementUnit{"atsComment": {"newFeedback", "notGeneralisable"}, "override": {"newFeedback", "notGeneralisable"}}
	if calls != 2 || m.Classes["newFeedback"] != (feedbackMeasurementCounts{Eligible: 2, NotGeneralisable: 2}) || m.Classes["existingFeedback"] != (feedbackMeasurementCounts{}) || !reflect.DeepEqual(m.Units, want) {
		t.Fatal(calls, m)
	}
}

func TestFeedbackMeasurementPartialApplyAndRepair(t *testing.T) {
	t.Parallel()
	for _, unknown := range []bool{false, true} {
		t.Run(fmt.Sprint(unknown), func(t *testing.T) {
			t.Parallel()
			f := newExtractionFixture(t)
			call := feedbackCalls(t)[0]
			r, _ := f.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
			requireFeedbackReceipt(t, r, "completed")
			snapshot := cloneFeedback(t, call.Snapshot)
			snapshot["snapshotAt"] = "2026-12-19T10:00:00Z"
			snapshot["feedback"].(map[string]any)["comment"] = "PRIVATE_SENTINEL edited input"
			graph := &protocolBoundaryGraph{Client: f.client, store: f.store, unknown: unknown}
			graph.match = func(_ process.GraphPlan, r *http.Request, _ int64) bool {
				return r != nil && r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/links/")
			}
			f.engine.Graph = graph
			f.store.writeFault = func(r *http.Request, id int64) bool {
				if !graph.hit && graph.match(graph.active, r, id) {
					graph.hit = true
					return true
				}
				return false
			}
			r, calls := f.run(t, snapshot, `{"facts":[],"notGeneralisableReason":"PRIVATE_SENTINEL"}`)
			receipt := requireFeedbackReceipt(t, r, "failed")
			requireFeedbackMeasurements(t, receipt, "existingFeedback", "notGeneralisable", "rating")
			expected := map[bool]string{false: "FAILED", true: "UNKNOWN"}[unknown]
			if !graph.hit || calls != 1 || receipt["appliedToEnd"] != false || receipt["graphStatus"] != expected {
				t.Fatal("partial apply path", calls, receipt["graphStatus"])
			}
			fields := feedbackFields(t, f.node("Feedback rating 9000101"))
			if fields["derivations"] != "" || fields["pending"] == "" {
				t.Fatal("confirmed post-commit state missing")
			}
			graph.unknown = false
			graph.match = func(process.GraphPlan, *http.Request, int64) bool { return false }
			f.store.writeFault = nil
			r, calls = f.run(t, snapshot)
			receipt = requireFeedbackReceipt(t, r, "completed")
			requireFeedbackMeasurements(t, receipt, "", "", "")
			if calls != 0 || feedbackFields(t, f.node("Feedback rating 9000101"))["pending"] != "" {
				t.Fatal("repair eligibility")
			}
		})
	}
}

func TestFeedbackMeasurementEarlyAbortHasNoInventedDenominator(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"preflight", "model", "transport", "stale"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := newExtractionFixture(t)
			call := feedbackCalls(t)[0]
			snapshot := cloneFeedback(t, call.Snapshot)
			if mode == "stale" {
				r, _ := f.run(t, snapshot, extractionText(t, call.Extracted["rating"]))
				requireFeedbackReceipt(t, r, "completed")
				snapshot["snapshotAt"] = "2020-01-01T00:00:00Z"
			}
			if mode == "preflight" {
				snapshot["job"].(map[string]any)["title"] = strings.Repeat("x", 20000)
			}
			before := len(f.store.writes)
			var response process.Response
			calls := 0
			switch mode {
			case "model":
				f.engine.Model = feedbackModel{modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
					calls++
					return completion.Result{}, fmt.Errorf("PRIVATE_SENTINEL unavailable")
				})}
				response = f.engine.Run(context.Background(), process.Request{ProcessID: f.publication.ProcessID, Arguments: map[string]any{"snapshot": snapshot}})
			case "transport":
				response, calls = f.run(t, snapshot, strings.Repeat("x", 33000))
			default:
				response, calls = f.run(t, snapshot)
			}
			if len(f.store.writes) != before {
				t.Fatal("early abort wrote graph")
			}
			if mode == "model" || mode == "transport" {
				if calls != 1 || response.Error == nil || response.Output != nil {
					t.Fatal("native abort fabricated output", calls)
				}
				return
			}
			status := "failed"
			if mode == "stale" {
				status = "stale"
			}
			receipt := requireFeedbackReceipt(t, response, status)
			if _, ok := receipt["measurements"]; ok || calls != 0 {
				t.Fatal("early exit fabricated terminal counters")
			}
		})
	}
}

func TestFeedbackMeasurementJournalIsChargedAndProjectionIsFinite(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	python, observations, _ := process.FeedbackObservedPython(t)
	f.engine.Python = python
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["feedback"].(map[string]any)["comment"] = "PRIVATE_SENTINEL <>&\u2028\u2029"
	response, calls := f.run(t, snapshot, "{", extractionText(t, feedbackCalls(t)[0].Extracted["rating"]))
	receipt := requireFeedbackReceipt(t, response, "completed")
	requireFeedbackMeasurements(t, receipt, "newFeedback", "facts", "rating")
	rows := observations()
	if calls != 2 || len(rows) != 2 {
		t.Fatal("missing actual initial and repair hooks")
	}
	probe := process.FeedbackBudgetProber(t)
	for _, row := range rows {
		if row.Projection["measurementClass"] != nil || row.Projection["measurements"] != nil {
			t.Fatal("measurement in model projection")
		}
		input := cloneFeedback(t, row.Input)
		state := input["state"].(map[string]any)
		items := state["items"].([]any)
		if items[0].(map[string]any)["measurementClass"] != "newFeedback" {
			t.Fatal("journal class not issued before model")
		}
		with := probe(input)
		delete(items[0].(map[string]any), "measurementClass")
		without := probe(input)
		encoded, _ := json.Marshal(map[string]string{"measurementClass": "newFeedback"})
		delta := len(encoded) - 1
		if with["F"]-without["F"] != delta || with["T"]-without["T"] != delta || with["H"] != without["H"] || with["M"] != without["M"] {
			t.Fatal("ordinary c1 measurement overhead not charged", with, without)
		}
		if row.StdoutBytes > 64512 {
			t.Fatal("native hook cap changed")
		}
	}
}

func TestFeedbackMeasurementEmptyShellCountsAsExisting(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	key := "Feedback rating 9000101"
	report := f.client.ApplyGraph(context.Background(), process.GraphWriteScope{Root: f.root, Types: []string{"feedback"}}, process.GraphPlan{Nodes: []process.GraphNode{{Ref: "shell", Type: "feedback", Key: key, Name: key, Content: ""}}})
	if report.Status != "COMPLETED" || f.node(key) == nil || f.node(key)["content"] != "" {
		t.Fatal("otherwise-valid reconciled shell not established")
	}
	call := feedbackCalls(t)[0]
	response, calls := f.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
	receipt := requireFeedbackReceipt(t, response, "completed")
	if calls != 1 {
		t.Fatal("shell did not reach extraction", calls)
	}
	requireFeedbackMeasurements(t, receipt, "existingFeedback", "facts", "rating")
}

func TestFeedbackMeasurementRepresentationOverflowRemainsEligible(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["feedback"].(map[string]any)["comment"] = strings.Repeat("Ä", 40000)
	response, calls := f.run(t, snapshot)
	receipt := requireFeedbackReceipt(t, response, "partial")
	if calls != 0 || feedbackFields(t, f.node("Feedback rating 9000101"))["textStored"] != "no" {
		t.Fatal("otherwise-valid representation overflow not reached")
	}
	requireFeedbackMeasurements(t, receipt, "newFeedback", "inputTooLarge", "rating")
	before := len(f.store.writes)
	response, calls = f.run(t, snapshot)
	receipt = requireFeedbackReceipt(t, response, "completed")
	requireFeedbackMeasurements(t, receipt, "", "", "")
	if calls != 0 || len(f.store.writes) != before {
		t.Fatal("representation terminal replay")
	}
}
