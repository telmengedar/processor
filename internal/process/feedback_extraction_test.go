package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/process"
)

var expectedFeedbackCategories = map[string]any{
	"experience":   "Years / type of professional experience required for the role.",
	"languages":    "Language skills required (e.g. German B2, English fluent).",
	"certificates": "Mandatory licences, certificates or legal authorisations (e.g. Führerschein Klasse B).",
	"education":    "Required educational qualification (e.g. Ausbildung, Bachelor).",
	"location":     "Geographic constraint required (e.g. max commute distance, willingness to relocate).",
	"tasks":        "Specific job tasks or working conditions preferred (e.g. shift work, outdoor work).",
	"skills":       "Practical skills or competencies that are a plus (e.g. forklift operation, CNC programming).",
	"other":        "none of the above",
}

type feedbackCall struct {
	Call                     string
	Snapshot                 map[string]any
	Extracted                map[string]any
	Nodes, Edges, ModelCalls int
}

type extractionFixture struct {
	store       *feedbackHTTP
	client      *divoid.Client
	engine      *process.Engine
	publication process.Publication
	root        int64
}

func newExtractionFixture(t *testing.T) *extractionFixture {
	t.Helper()
	store := &feedbackHTTP{nodes: map[int64]map[string]any{}, edges: map[[2]int64]process.Edge{}}
	srv := httptest.NewServer(http.HandlerFunc(store.serve))
	t.Cleanup(srv.Close)
	client := divoid.NewClient(srv.URL, "synthetic", srv.Client(), nil)
	publication, err := process.Import(context.Background(), client, process.FeedbackStructuralFixture())
	if err != nil {
		t.Fatal(err)
	}
	engine := &process.Engine{Graph: client, Python: process.FeedbackFixturePython(t), Model: feedbackModel{modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		t.Fatal("unexpected setup completion")
		return completion.Result{}, nil
	})}}
	setup := engine.Run(context.Background(), process.Request{ProcessID: publication.ProcessID, Arguments: map[string]any{"snapshot": map[string]any{"setup": true}}})
	if setup.Error != nil || setup.Status != "completed" {
		t.Fatalf("setup %+v", setup)
	}
	return &extractionFixture{store: store, client: client, engine: engine, publication: publication, root: publication.Members["data_root"]}
}

func feedbackCalls(t *testing.T) []feedbackCall {
	t.Helper()
	raw, err := os.ReadFile("testdata/feedback/structural-calls.json")
	if err != nil {
		t.Fatal(err)
	}
	var calls []feedbackCall
	if err = json.Unmarshal(raw, &calls); err != nil {
		t.Fatal(err)
	}
	return calls
}
func cloneFeedback(t *testing.T, value map[string]any) map[string]any {
	t.Helper()
	return jsonNormalized(t, value).(map[string]any)
}
func (f *extractionFixture) run(t *testing.T, snapshot map[string]any, replies ...string) (process.Response, int) {
	t.Helper()
	calls := 0
	f.engine.Model = feedbackModel{modelFunc(func(_ context.Context, request completion.Request) (completion.Result, error) {
		if calls >= len(replies) {
			t.Fatalf("unexpected completion %d", calls+1)
		}
		if len(request.Tools) != 0 || !reflect.DeepEqual(request.Thinking, completion.NamedThinking("medium")) {
			t.Fatalf("not raw medium request %+v", request)
		}
		var envelope struct {
			Input map[string]any `json:"input"`
		}
		if len(request.Messages) < 2 || json.Unmarshal([]byte(request.Messages[1].Content), &envelope) != nil || envelope.Input["kind"] == nil || envelope.Input["snapshot"] != nil || envelope.Input["applicationId"] != nil || envelope.Input["applicantId"] != nil {
			t.Fatalf("bad extraction projection %+v", request.Messages)
		}
		allowed := map[string]bool{"kind": true, "text": true, "job": true, "customerName": true, "campaignName": true, "topicCatalogue": true, "categories": true, "rating": true, "overriddenBand": true, "filter": true, "learnedCriteria": true}
		for key := range envelope.Input {
			if !allowed[key] {
				t.Fatalf("helper or authority field reached model: %s", key)
			}
		}
		if !reflect.DeepEqual(envelope.Input["categories"], expectedFeedbackCategories) {
			t.Fatalf("category descriptions changed %v", envelope.Input["categories"])
		}
		reply := replies[calls]
		calls++
		return completion.Result{Text: reply, Thinking: request.Thinking}, nil
	})}
	response := f.engine.Run(context.Background(), process.Request{ProcessID: f.publication.ProcessID, Arguments: map[string]any{"snapshot": snapshot}})
	for _, trace := range response.Trace {
		if trace.Kind == "judgement" && (trace.Model != "" || trace.ModelSource != "") && (trace.Model != "qwen3.8:27b" || trace.ModelSource != "configured") {
			t.Fatalf("generation model binding %s/%s", trace.Model, trace.ModelSource)
		}
	}
	return response, calls
}
func (f *extractionFixture) node(key string) map[string]any {
	for _, node := range f.store.nodes {
		if fmt.Sprint(node["rootNodeId"]) == fmt.Sprint(f.root) && strings.Split(node["name"].(string), " — ")[0] == key {
			return node
		}
	}
	return nil
}
func (f *extractionFixture) counts() (int, int) {
	selected := map[int64]bool{}
	for id, node := range f.store.nodes {
		if fmt.Sprint(node["rootNodeId"]) == fmt.Sprint(f.root) && node["type"] != "location-reference" {
			selected[id] = true
		}
	}
	edges := 0
	for _, edge := range f.store.edges {
		if selected[edge.Source] {
			edges++
		}
	}
	return len(selected) + 1, edges
}
func extractionText(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
func requireFeedbackReceipt(t *testing.T, response process.Response, status string) map[string]any {
	t.Helper()
	if response.Status != "completed" || response.Error != nil {
		t.Fatalf("native response %+v", response)
	}
	receipt := jsonNormalized(t, response.Output["receipt"]).(map[string]any)
	if receipt["status"] != status {
		t.Fatalf("receipt %+v want %s", receipt, status)
	}
	return receipt
}

func TestFeedbackRawExtractionOneDomainRepair(t *testing.T) {
	t.Parallel()
	valid := feedbackCalls(t)[0]
	fact := valid.Extracted["rating"].(map[string]any)["facts"].([]any)[0].(map[string]any)
	mutations := map[string]string{"malformed": "{", "object-shape": `{"facts":[{}]}`, "scalar": "42", "array": "[]", "null": "null", "wrong-type": `{"facts":"bad"}`, "empty-reason": `{"facts":[]}`, "blank-reason": `{"facts":[],"notGeneralisableReason":" "}`, "duplicate-key": `{"facts":[],"facts":[],"notGeneralisableReason":"no"}`, "extra": `{"facts":[],"notGeneralisableReason":"no","confidence":1}`}
	for _, field := range []string{"statement", "topic", "polarity", "scope", "category"} {
		copy := cloneFeedback(t, fact)
		copy[field] = " "
		mutations["blank-"+field] = extractionText(t, map[string]any{"facts": []any{copy}})
	}
	for _, field := range []string{"polarity", "scope", "category"} {
		copy := cloneFeedback(t, fact)
		copy[field] = "INVALID"
		mutations["enum-"+field] = extractionText(t, map[string]any{"facts": []any{copy}})
	}
	long := cloneFeedback(t, fact)
	long["statement"] = strings.Repeat("Ä", 501)
	mutations["501-Unicode"] = extractionText(t, map[string]any{"facts": []any{long}})
	mutations["surrogate"] = `{"facts":[{"statement":"\ud800","polarity":"demand","scope":"customer","category":"certificates","topic":"x"}]}`
	for name, invalid := range mutations {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fixture := newExtractionFixture(t)
			response, calls := fixture.run(t, valid.Snapshot, invalid, extractionText(t, valid.Extracted["rating"]))
			receipt := requireFeedbackReceipt(t, response, "completed")
			if calls != 2 || receipt["llmCalls"] != float64(2) {
				t.Fatalf("repair count calls=%d receipt=%v", calls, receipt)
			}
			phases := []string{}
			for _, trace := range response.Trace {
				if trace.Kind == "judgement" {
					phases = append(phases, trace.Key)
				}
			}
			if !reflect.DeepEqual(phases, []string{"judge", "repair"}) {
				t.Fatal(phases)
			}
			if fixture.node("Fact Customer 90001 | demand | topic 92a638e4a28cb369") == nil {
				t.Fatal("valid repair did not apply")
			}
		})
	}
}

func TestFeedbackStatement500UnicodeCharacters(t *testing.T) {
	t.Parallel()
	call := feedbackCalls(t)[0]
	fact := call.Extracted["rating"].(map[string]any)["facts"].([]any)[0].(map[string]any)
	fact["statement"] = strings.Repeat("Ä", 500)
	fixture := newExtractionFixture(t)
	response, calls := fixture.run(t, call.Snapshot, extractionText(t, map[string]any{"facts": []any{fact}}))
	requireFeedbackReceipt(t, response, "completed")
	statement := strings.TrimSpace(strings.Split(fixture.node("Fact Customer 90001 | demand | topic 92a638e4a28cb369")["content"].(string), "\nFields\n")[0])
	if calls != 1 || utf8.RuneCountInString(statement) != 500 || len(statement) != 1000 {
		t.Fatalf("statement chars=%d bytes=%d calls=%d", utf8.RuneCountInString(statement), len(statement), calls)
	}
}

func TestFeedbackNativeProtocolFailuresRemainDistinct(t *testing.T) {
	t.Parallel()
	call := feedbackCalls(t)[0]
	for _, mode := range []string{"no-answer", "unavailable", "truncated", "unsolicited-tool"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			fixture := newExtractionFixture(t)
			calls := 0
			fixture.engine.Model = feedbackModel{modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
				calls++
				switch mode {
				case "unavailable":
					return completion.Result{}, fmt.Errorf("synthetic provider unavailable")
				case "truncated":
					return completion.Result{Text: "{}", FinishReason: "length"}, nil
				case "unsolicited-tool":
					return completion.Result{Calls: []completion.Call{{ID: "unasked", Name: "submit_facts", Arguments: json.RawMessage(`{}`)}}}, nil
				}
				return completion.Result{}, nil
			})}
			snapshot := cloneFeedback(t, call.Snapshot)
			before := len(fixture.store.writes)
			response := fixture.engine.Run(context.Background(), process.Request{ProcessID: fixture.publication.ProcessID, Arguments: map[string]any{"snapshot": snapshot}})
			want := map[string]string{"no-answer": "no_answer", "unavailable": "model_unavailable", "truncated": "invalid_decision", "unsolicited-tool": "tool_not_allowed", "context-bound": "context_bound"}[mode]
			expectedCalls := 1
			if response.Error == nil || response.Error.Code != want || calls != expectedCalls || len(fixture.store.writes) != before || response.Output != nil {
				t.Fatalf("native boundary response=%+v calls=%d writes=%d", response, calls, len(fixture.store.writes)-before)
			}
			t.Logf("nativeFailure=%s completionCalls=%d authoredContinuation=false graphWrites=0; REV8 whole-call abort, no deferred outcome", want, calls)
		})
	}
}

func (f *extractionFixture) arrangeThroughF2(t *testing.T) {
	t.Helper()
	for _, call := range feedbackCalls(t) {
		replies := []string{}
		if call.ModelCalls > 0 {
			replies = append(replies, extractionText(t, call.Extracted["rating"]))
		}
		response, calls := f.run(t, call.Snapshot, replies...)
		status := "completed"
		if call.Call == "C-prime" {
			status = "stale"
		}
		requireFeedbackReceipt(t, response, status)
		if calls != call.ModelCalls {
			t.Fatalf("arrangement %s calls=%d", call.Call, calls)
		}
	}
}
func (f *extractionFixture) arrangeInsightEdges(t *testing.T) map[string]string {
	t.Helper()
	keys := []string{"Customer 90001", "Fact Customer 90001 | demand | topic 92a638e4a28cb369", "Fact Job 900101 | demand | topic 5b33cc8223c4d37c", "Fact Job 900102 | demand | topic c68709ce15d6fd33", "Fact Job 900103 | demand | topic eb9175207e7fe948"}
	plan := process.GraphPlan{Nodes: []process.GraphNode{{Ref: "customerInsight", Type: "insight", Key: "Insight Customer 90001", Name: "Insight Customer 90001 — Beispiel Personal GmbH", Content: "Synthetic post-E arrangement; not consolidation execution."}, {Ref: "categoryInsight", Type: "insight", Key: "Insight Customer 90001 | Job category 17", Name: "Insight Customer 90001 | Job category 17 — Beispiel Personal GmbH · SupplyChain / Logistics", Content: "Synthetic post-E arrangement; not consolidation execution."}}}
	for i, key := range keys {
		kind := "fact"
		if i == 0 {
			kind = "customer"
		}
		plan.Lookups = append(plan.Lookups, process.GraphLookup{Ref: fmt.Sprintf("basis%d", i), Type: kind, Key: key})
	}
	for _, source := range []string{"customerInsight", "categoryInsight"} {
		plan.EnsureEdges = append(plan.EnsureEdges, process.GraphEdge{Source: source, Target: "basis0", LinkType: "Unidirectional", Context: "applies-to"})
		limit := 4
		if source == "categoryInsight" {
			limit = 3
		}
		for i := 1; i <= limit; i++ {
			plan.EnsureEdges = append(plan.EnsureEdges, process.GraphEdge{Source: source, Target: fmt.Sprintf("basis%d", i), LinkType: "Unidirectional", Context: "derived-from"})
		}
	}
	report := f.client.ApplyGraph(context.Background(), process.GraphWriteScope{Root: f.root, Types: []string{"customer", "fact", "insight"}}, plan)
	if report.Status != "COMPLETED" {
		t.Fatal(report)
	}
	nodes, edges := f.counts()
	if nodes != 45 || edges != 68 {
		t.Fatalf("post-E arrangement nodes=%d edges=%d", nodes, edges)
	}
	return map[string]string{"Insight Customer 90001": plan.Nodes[0].Content, "Insight Customer 90001 | Job category 17": plan.Nodes[1].Content}
}
func TestFeedbackEditedTerminalFailureReplayAndVersionBump(t *testing.T) {
	t.Parallel()
	fixture := newExtractionFixture(t)
	fixture.arrangeThroughF2(t)
	insights := fixture.arrangeInsightEdges(t)
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["snapshotAt"] = "2026-12-19T09:00:00Z"
	snapshot["application"].(map[string]any)["status"] = map[string]any{"value": 4, "label": "Interview"}
	snapshot["feedback"].(map[string]any)["comment"] = "Kein Staplerschein vorhanden."
	oldFingerprint := feedbackFields(t, fixture.node("Feedback rating 9000101"))["derivedFingerprint"]
	response, calls := fixture.run(t, snapshot, "{", `{"facts":[{}]}`)
	receipt := requireFeedbackReceipt(t, response, "partial")
	if calls != 2 || receipt["llmCalls"] != float64(2) || receipt["feedback"].([]any)[0].(map[string]any)["outcome"] != "contract-failure" {
		t.Fatal(receipt, calls)
	}
	feedback := feedbackFields(t, fixture.node("Feedback rating 9000101"))
	if feedback["text"] != "Kein Staplerschein vorhanden." || feedback["factOutcome"] != "contract-failure" || feedback["derivedFingerprint"] == oldFingerprint || feedback["extractionVersion"] != "feedback-extract/4" {
		t.Fatal(feedback)
	}
	fact := feedbackFields(t, fixture.node("Fact Customer 90001 | demand | topic 92a638e4a28cb369"))
	if fact["support"] != nil || !reflect.DeepEqual(feedbackCommittedEvidence(t, fixture.store, "Fact Customer 90001 | demand | topic 92a638e4a28cb369"), []any{"Feedback rating 9000102@2026-12-12T09:00:00Z"}) {
		t.Fatal(fact)
	}
	if fixture.node("Fact Job 900101 | demand | topic 5b33cc8223c4d37c") != nil || fixture.node("Topic location: pendeldistanz") == nil {
		t.Fatal("unsupported fact or retained topic wrong")
	}
	for key, body := range insights {
		if fixture.node(key)["content"] != body {
			t.Fatal("ingest rewrote insight", key)
		}
	}
	nodes, edges := fixture.counts()
	if nodes != 44 || edges != 62 {
		t.Fatalf("H nodes=%d edges=%d", nodes, edges)
	}
	if feedbackFields(t, fixture.node("Application 9000101"))["snapshotAt"] != "2026-12-19T09:00:00Z" {
		t.Fatal("snapshot marker not advanced")
	}
	before := len(fixture.store.writes)
	replay, replayCalls := fixture.run(t, snapshot)
	replayReceipt := requireFeedbackReceipt(t, replay, "completed")
	if replayCalls != 0 || len(fixture.store.writes) != before || replayReceipt["feedback"].([]any)[0].(map[string]any)["outcome"] != "unchanged" || feedbackFields(t, fixture.node("Feedback rating 9000101"))["factOutcome"] != "contract-failure" {
		t.Fatal("H-prime was not fixed point", replayReceipt)
	}
	blueprint := process.FeedbackStructuralFixture()
	for i := range blueprint.Nodes {
		node := &blueprint.Nodes[i]
		if node.Type == "process-step-code" {
			node.Body = strings.ReplaceAll(node.Body.(string), "EXTRACTION_VERSION = 'feedback-extract/4'", "EXTRACTION_VERSION = 'feedback-extract/5'")
		}
	}
	publication, err := process.ImportFeedback(context.Background(), fixture.client, blueprint, process.FeedbackMemoryRoot{ID: fixture.root, SHA256: process.Hash("Feedback memory (mamgo)")})
	if err != nil {
		t.Fatal(err)
	}
	fixture.publication = publication
	valid := feedbackCalls(t)[4].Extracted["rating"]
	bumped, bumpCalls := fixture.run(t, snapshot, extractionText(t, valid))
	requireFeedbackReceipt(t, bumped, "completed")
	nodes, edges = fixture.counts()
	if bumpCalls != 1 || nodes != 44 || edges != 63 {
		t.Fatalf("H-doubleprime calls=%d nodes=%d edges=%d", bumpCalls, nodes, edges)
	}
	fact = feedbackFields(t, fixture.node("Fact Customer 90001 | demand | topic 92a638e4a28cb369"))
	if fact["support"] != nil || len(feedbackCommittedEvidence(t, fixture.store, "Fact Customer 90001 | demand | topic 92a638e4a28cb369")) != 2 || fixture.node("Fact Job 900101 | demand | topic 5b33cc8223c4d37c") != nil {
		t.Fatal(fact)
	}
	t.Logf("H44/62 calls2; H-prime writes0/calls0; H-doubleprime44/63 calls1; seeded insight arrangement only, no P5 execution")
}

func TestFeedbackKindsAndRemovalReconcileEvidence(t *testing.T) {
	t.Parallel()
	fixture := newExtractionFixture(t)
	call := feedbackCalls(t)[0]
	first, calls := fixture.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
	requireFeedbackReceipt(t, first, "completed")
	if calls != 1 {
		t.Fatal(calls)
	}
	snapshot := cloneFeedback(t, call.Snapshot)
	snapshot["snapshotAt"] = "2026-12-18T10:00:00Z"
	snapshot["feedback"] = map[string]any{"rating": "ThumbsDown", "commentSource": "Ats", "comment": "Synthetic ATS customer rule.", "override": map[string]any{"overriddenBand": 2, "filter": "synthetic filter", "reason": "Synthetic override customer rule.", "screeningMessages": []any{"synthetic"}, "recordedAt": "2026-12-18T09:00:00Z"}}
	empty := `{"facts":[],"notGeneralisableReason":"applicant-specific"}`
	response, calls := fixture.run(t, snapshot, extractionText(t, feedbackCalls(t)[4].Extracted["rating"]), empty)
	receipt := requireFeedbackReceipt(t, response, "completed")
	if calls != 2 || receipt["llmCalls"] != float64(2) {
		t.Fatal(receipt, calls)
	}
	rating := feedbackFields(t, fixture.node("Feedback rating 9000101"))
	ats := feedbackFields(t, fixture.node("Feedback ats-comment 9000101"))
	override := feedbackFields(t, fixture.node("Feedback override 9000101"))
	if rating["factOutcome"] != "no-text" || rating["text"] != "" || ats["evidenceAt"] != "2026-12-10T08:15:00Z" || override["evidenceAt"] != "2026-12-18T09:00:00Z" || override["text"] != "Synthetic override customer rule." || override["factOutcome"] != "not-generalisable" {
		t.Fatal(rating, ats, override)
	}
	fact := feedbackFields(t, fixture.node("Fact Customer 90001 | demand | topic 92a638e4a28cb369"))
	if !reflect.DeepEqual(feedbackCommittedEvidence(t, fixture.store, "Fact Customer 90001 | demand | topic 92a638e4a28cb369"), []any{"Feedback ats-comment 9000101@2026-12-10T08:15:00Z"}) {
		t.Fatal(fact)
	}
	if fixture.node("Fact Job 900101 | demand | topic 5b33cc8223c4d37c") != nil {
		t.Fatal("old manual-text fact retained")
	}
	before := len(fixture.store.writes)
	again, againCalls := fixture.run(t, snapshot)
	requireFeedbackReceipt(t, again, "completed")
	if againCalls != 0 || len(fixture.store.writes) != before {
		t.Fatal("multi-kind repeat wrote")
	}
	snapshot["snapshotAt"] = "2026-12-18T11:00:00Z"
	snapshot["feedback"] = map[string]any{}
	cleared, clearCalls := fixture.run(t, snapshot)
	clearedReceipt := requireFeedbackReceipt(t, cleared, "completed")
	if clearCalls != 0 || clearedReceipt["appliedToEnd"] != true {
		t.Fatal(clearedReceipt, clearCalls)
	}
	for _, kind := range []string{"rating", "ats-comment", "override"} {
		if fixture.node("Feedback "+kind+" 9000101") != nil {
			t.Fatal("removed feedback retained", kind)
		}
	}
	if fixture.node("Fact Customer 90001 | demand | topic 92a638e4a28cb369") != nil || fixture.node("Topic certificates: staplerschein") == nil || fixture.node("Topic location: pendeldistanz") == nil {
		t.Fatal("unsupported fact or catalogue removal wrong")
	}
}

func TestFeedbackTwoKindsSupportOneFactInOneCall(t *testing.T) {
	t.Parallel()
	fixture := newExtractionFixture(t)
	call := feedbackCalls(t)[0]
	snapshot := cloneFeedback(t, call.Snapshot)
	snapshot["feedback"].(map[string]any)["override"] = map[string]any{"reason": "Synthetic same customer rule.", "overriddenBand": 2, "filter": "synthetic filter", "screeningMessages": []any{}, "recordedAt": "2026-12-17T09:00:00Z"}
	fact := call.Extracted["rating"].(map[string]any)["facts"].([]any)[0]
	reply := extractionText(t, map[string]any{"facts": []any{fact}})
	response, calls := fixture.run(t, snapshot, reply, reply)
	requireFeedbackReceipt(t, response, "completed")
	fields := feedbackFields(t, fixture.node("Fact Customer 90001 | demand | topic 92a638e4a28cb369"))
	if calls != 2 || fields["support"] != nil || !reflect.DeepEqual(feedbackCommittedEvidence(t, fixture.store, "Fact Customer 90001 | demand | topic 92a638e4a28cb369"), []any{"Feedback override 9000101@2026-12-17T09:00:00Z", "Feedback rating 9000101@2026-12-10T08:15:00Z"}) {
		t.Fatal(fields, calls)
	}
	nodes, edges := fixture.counts()
	if nodes != 17 || edges != 19 {
		t.Fatalf("shared fact nodes=%d edges=%d", nodes, edges)
	}
}

func TestFeedbackEditedNativeFailureAbortsWholeCallThenConverges(t *testing.T) {
	t.Parallel()
	fixture := newExtractionFixture(t)
	fixture.arrangeThroughF2(t)
	fixture.arrangeInsightEdges(t)
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["snapshotAt"] = "2026-12-19T09:00:00Z"
	snapshot["application"].(map[string]any)["status"] = map[string]any{"value": 4, "label": "Interview"}
	snapshot["feedback"].(map[string]any)["comment"] = "Kein Staplerschein vorhanden."
	oldFeedback := extractionText(t, fixture.node("Feedback rating 9000101"))
	oldApplication := extractionText(t, fixture.node("Application 9000101"))
	snapshotBody := extractionText(t, snapshot)
	calls := 0
	fixture.engine.Model = feedbackModel{modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{}, fmt.Errorf("synthetic model unavailable")
	})}
	before := len(fixture.store.writes)
	response := fixture.engine.Run(context.Background(), process.Request{ProcessID: fixture.publication.ProcessID, Arguments: map[string]any{"snapshot": snapshot}})
	if response.Error == nil || response.Error.Code != "model_unavailable" || response.Status != "failed" || calls != 1 || len(fixture.store.writes) != before || response.Output != nil {
		t.Fatalf("H-T response=%+v calls=%d writes=%d", response, calls, len(fixture.store.writes)-before)
	}
	if extractionText(t, fixture.node("Feedback rating 9000101")) != oldFeedback || extractionText(t, fixture.node("Application 9000101")) != oldApplication || extractionText(t, snapshot) != snapshotBody {
		t.Fatal("H-T changed old unit/application or caller snapshot")
	}
	nodes, edges := fixture.counts()
	if nodes != 45 || edges != 68 {
		t.Fatalf("H-T nodes=%d edges=%d", nodes, edges)
	}
	if response.Trace[len(response.Trace)-1].Key != "judge" {
		t.Fatal("failure did not identify judgement", response.Trace)
	}
	retry, retryCalls := fixture.run(t, snapshot, "{", `{"facts":[{}]}`)
	requireFeedbackReceipt(t, retry, "partial")
	nodes, edges = fixture.counts()
	if retryCalls != 2 || nodes != 44 || edges != 62 {
		t.Fatalf("H-T answered resend calls=%d graph=%d/%d", retryCalls, nodes, edges)
	}
}

func TestFeedbackKnownWriteInterruptionResendConverges(t *testing.T) {
	t.Parallel()
	fixture := newExtractionFixture(t)
	call := feedbackCalls(t)[0]
	failed := false
	fixture.store.writeFault = func(request *http.Request, id int64) bool {
		if !failed && request.Method == http.MethodPost && strings.HasSuffix(request.URL.Path, "/content") && fixture.store.nodes[id]["type"] == "fact" {
			failed = true
			return true
		}
		return false
	}
	response, calls := fixture.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
	receipt := requireFeedbackReceipt(t, response, "failed")
	if calls != 1 || !failed || receipt["graphStatus"] != "FAILED" || !strings.Contains(receipt["error"].(string), "500") || receipt["factsCreated"] != nil {
		t.Fatal(receipt, calls)
	}
	feedback := feedbackFields(t, fixture.node("Feedback rating 9000101"))
	application := feedbackFields(t, fixture.node("Application 9000101"))
	if feedback["derivedFingerprint"] != nil || application["snapshotAt"] != nil {
		t.Fatal("interrupted run advanced markers", feedback, application)
	}
	retry, retryCalls := fixture.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
	requireFeedbackReceipt(t, retry, "completed")
	nodes, edges := fixture.counts()
	if retryCalls != 1 || nodes != 19 || edges != 21 {
		t.Fatalf("interruption retry calls=%d graph=%d/%d", retryCalls, nodes, edges)
	}
	data := map[int64]map[string]any{}
	keys := map[string]map[string]any{}
	for id, node := range fixture.store.nodes {
		if fmt.Sprint(node["rootNodeId"]) == fmt.Sprint(fixture.root) && node["type"] != "location-reference" {
			data[id] = node
			key := strings.Split(node["name"].(string), " — ")[0]
			if keys[key] != nil {
				t.Fatal("duplicate on resend", key)
			}
			keys[key] = node
		}
	}
	assertFeedbackFixtureA(t, fixture.store, data, keys)
	before := len(fixture.store.writes)
	again, againCalls := fixture.run(t, call.Snapshot)
	requireFeedbackReceipt(t, again, "completed")
	if againCalls != 0 || len(fixture.store.writes) != before {
		t.Fatal("reconciled replay not fixed point")
	}
}

func TestFeedbackFractionalSnapshotStaleGuard(t *testing.T) {
	t.Parallel()
	for _, fraction := range []string{".500", ".0000001"} {
		t.Run(fraction, func(t *testing.T) {
			fixture := newExtractionFixture(t)
			call := feedbackCalls(t)[0]
			newer := cloneFeedback(t, call.Snapshot)
			stamp := "2026-12-17T10:00:00" + fraction + "Z"
			newer["snapshotAt"] = stamp
			first, calls := fixture.run(t, newer, extractionText(t, call.Extracted["rating"]))
			requireFeedbackReceipt(t, first, "completed")
			if calls != 1 {
				t.Fatal(calls)
			}
			older := cloneFeedback(t, call.Snapshot)
			older["application"].(map[string]any)["status"] = map[string]any{"value": 4, "label": "Interview"}
			before := len(fixture.store.writes)
			response, staleCalls := fixture.run(t, older)
			requireFeedbackReceipt(t, response, "stale")
			if staleCalls != 0 || len(fixture.store.writes) != before || feedbackFields(t, fixture.node("Application 9000101"))["snapshotAt"] != stamp {
				t.Fatal("fractional stale snapshot changed graph")
			}
		})
	}
}

type unavailableConfiguredFeedbackModel struct{ selections, completions *int }

func (m unavailableConfiguredFeedbackModel) ModelID() string { return "qwen3.8:27b" }
func (m unavailableConfiguredFeedbackModel) SelectModel(context.Context, string) (completion.Model, error) {
	*m.selections++
	return nil, fmt.Errorf("synthetic metadata unavailable")
}
func (m unavailableConfiguredFeedbackModel) Complete(context.Context, completion.Request) (completion.Result, error) {
	*m.completions++
	return completion.Result{}, fmt.Errorf("synthetic completion unavailable")
}
func TestFeedbackNoJudgementPathsDoNotSelectConfiguredModel(t *testing.T) {
	t.Parallel()
	fixture := newExtractionFixture(t)
	call := feedbackCalls(t)[0]
	first, _ := fixture.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
	requireFeedbackReceipt(t, first, "completed")
	selections, completions := 0, 0
	fixture.engine.Model = unavailableConfiguredFeedbackModel{selections: &selections, completions: &completions}
	snapshots := []map[string]any{cloneFeedback(t, call.Snapshot), cloneFeedback(t, call.Snapshot), cloneFeedback(t, call.Snapshot)}
	snapshots[1]["snapshotAt"] = "2026-12-18T09:00:00Z"
	snapshots[1]["application"].(map[string]any)["status"] = map[string]any{"value": 4, "label": "Interview"}
	snapshots[2]["snapshotAt"] = "2026-12-19T09:00:00Z"
	snapshots[2]["feedback"].(map[string]any)["comment"] = ""
	for i, snapshot := range snapshots {
		response := fixture.engine.Run(context.Background(), process.Request{ProcessID: fixture.publication.ProcessID, Arguments: map[string]any{"snapshot": snapshot}})
		receipt := requireFeedbackReceipt(t, response, "completed")
		if receipt["llmCalls"] != float64(0) || selections != 0 || completions != 0 {
			t.Fatalf("no-judgement branch%d reached model selection=%d completion=%d", i, selections, completions)
		}
	}
}
