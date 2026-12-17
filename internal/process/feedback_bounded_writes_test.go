package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
)

func assertFeedbackPlanBounds(t *testing.T, writes []process.FeedbackHookObservation) {
	t.Helper()
	if len(writes) == 0 {
		t.Fatal("no native write plans observed")
	}
	for _, write := range writes {
		if write.StdoutBytes > 24576 || len(write.Projection) != 1 {
			t.Fatalf("unbounded or duplicated native plan: stdout=%d", write.StdoutBytes)
		}
		plan := write.Projection["plan"].(map[string]any)
		nodes, _ := plan["nodes"].([]any)
		if len(nodes) != len(write.NodeBytes) {
			t.Fatal("missing native node sizes")
		}
		for i, value := range nodes {
			node := value.(map[string]any)
			limit := 16384
			if node["type"] == "feedback" {
				limit = 1280
			}
			if node["type"] == "feedback-text" {
				limit = 12288
			}
			native, err := json.Marshal(node)
			if err != nil {
				t.Fatal(err)
			}
			if write.NodeBytes[i] > limit || len(native) > limit {
				t.Fatalf("node %s emitted=%d limit=%d", node["key"], write.NodeBytes[i], limit)
			}
		}
	}
	last := writes[len(writes)-1].Projection["plan"].(map[string]any)
	markers, _ := last["markers"].([]any)
	if len(markers) != 1 || !strings.Contains(markers[0].(map[string]any)["content"].(string), "snapshotAt:") {
		t.Fatal("application marker was not last")
	}
}

func feedbackLongFields(t *testing.T, f *extractionFixture, kind string, application int) map[string]any {
	t.Helper()
	key := fmt.Sprintf("Feedback %s %d", kind, application)
	fields := feedbackFields(t, f.node(key))
	if fields["textPages"] == nil {
		return fields
	}
	count := int(fields["textPages"].(float64))
	var payload strings.Builder
	unit := f.node(key)["id"].(int64)
	for i := 1; i <= count; i++ {
		page := f.node(fmt.Sprintf("Feedback text %s %d | %s | part %d", kind, application, fields["textFingerprint"], i))
		if page == nil || page["skipEmbedding"] != true {
			t.Fatal("missing/unembedded text page")
		}
		payload.WriteString(page["content"].(string))
		edge := f.store.edges[feedbackPair(page["id"].(int64), unit)]
		if edge.Source != page["id"] || edge.Target != unit || edge.Context != "text-of" || edge.LinkType != "Unidirectional" {
			t.Fatal("incorrect page link", edge)
		}
	}
	if count == 0 || process.Hash(payload.String()) != fields["textFingerprint"] || len([]byte(payload.String())) != int(fields["textBytes"].(float64)) {
		t.Fatal("page fingerprint/bytes mismatch")
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(payload.String()), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestFeedbackUnicodeTextPagesOverflowAndShrinkSettleWithoutModel(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["feedback"].(map[string]any)["comment"] = strings.Repeat("Ä", 20*1024)
	python, _, writes := process.FeedbackObservedPython(t)
	f.engine.Python = python
	response, calls := f.run(t, snapshot)
	requireFeedbackReceipt(t, response, "partial")
	if calls != 0 || feedbackLongFields(t, f, "rating", 9000101)["text"] != snapshot["feedback"].(map[string]any)["comment"] {
		t.Fatal("40KiB text changed or called model")
	}
	assertFeedbackPlanBounds(t, writes())
	pages := feedbackFields(t, f.node("Feedback rating 9000101"))["textPages"].(float64)
	if pages < 2 || pages > 16 {
		t.Fatal(pages)
	}
	before := len(f.store.writes)
	replay, replayCalls := f.run(t, snapshot)
	requireFeedbackReceipt(t, replay, "completed")
	if replayCalls != 0 || len(f.store.writes) != before {
		t.Fatal("paged replay wrote or called")
	}
	snapshot["snapshotAt"] = "2026-12-19T10:00:00Z"
	snapshot["feedback"].(map[string]any)["comment"] = strings.Repeat("Ä", 40000)
	overflow, overflowCalls := f.run(t, snapshot)
	receipt := requireFeedbackReceipt(t, overflow, "partial")
	fields := feedbackFields(t, f.node("Feedback rating 9000101"))
	if overflowCalls != 0 || fields["textStored"] != "no" || fields["textPages"] != float64(0) || receipt["feedback"].([]any)[0].(map[string]any)["textStored"] != "no" {
		t.Fatal(fields, receipt)
	}
	for _, node := range f.store.nodes {
		if node["type"] == "feedback-text" {
			t.Fatal("surplus page survived overflow")
		}
	}
	before = len(f.store.writes)
	again, againCalls := f.run(t, snapshot)
	requireFeedbackReceipt(t, again, "completed")
	if againCalls != 0 || len(f.store.writes) != before {
		t.Fatal("overflow replay wrote or called")
	}
	snapshot["snapshotAt"] = "2026-12-19T11:00:00Z"
	snapshot["feedback"].(map[string]any)["comment"] = "synthetic no rule"
	small, smallCalls := f.run(t, snapshot, `{"facts":[],"notGeneralisableReason":"synthetic"}`)
	requireFeedbackReceipt(t, small, "completed")
	if smallCalls != 1 || feedbackLongFields(t, f, "rating", 9000101)["text"] != "synthetic no rule" {
		t.Fatal("small text did not replace overflow marker")
	}
}

func TestFeedbackTextPageInterruptionResendKeepsPendingAndConverges(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["feedback"].(map[string]any)["comment"] = strings.Repeat("Ä", 20*1024)
	pages := 0
	f.store.writeFault = func(r *http.Request, id int64) bool {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/content") && f.store.nodes[id]["type"] == "feedback-text" {
			pages++
			return pages == 2
		}
		return false
	}
	interrupted, calls := f.run(t, snapshot)
	requireFeedbackReceipt(t, interrupted, "failed")
	if calls != 0 || pages != 2 || feedbackFields(t, f.node("Feedback rating 9000101"))["derivedFingerprint"] != nil || feedbackFields(t, f.node("Feedback rating 9000101"))["pending"] == "" {
		t.Fatal("page failure did not leave pending unit")
	}
	f.store.writeFault = nil
	resend, resendCalls := f.run(t, snapshot)
	requireFeedbackReceipt(t, resend, "partial")
	if resendCalls != 0 || feedbackLongFields(t, f, "rating", 9000101)["text"] != snapshot["feedback"].(map[string]any)["comment"] {
		t.Fatal("page recovery changed full text")
	}
	before := len(f.store.writes)
	replay, replayCalls := f.run(t, snapshot)
	requireFeedbackReceipt(t, replay, "completed")
	if replayCalls != 0 || len(f.store.writes) != before {
		t.Fatal("page recovery replay wrote or called")
	}
}

func TestFeedbackKnownInputNodeBoundRefusesBeforeModelAndWrite(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["job"].(map[string]any)["title"] = strings.Repeat("Ä", 16000)
	before := len(f.store.writes)
	response, calls := f.run(t, snapshot)
	receipt := requireFeedbackReceipt(t, response, "failed")
	if calls != 0 || len(f.store.writes) != before || !strings.Contains(fmt.Sprint(receipt["error"]), "node_bound: Job 900101") {
		t.Fatal(calls, receipt)
	}
}

func TestFeedbackSharedNativeDefinitionStaysBoundedAndCallerCannotSetOperation(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	snapshot, err := process.Load(context.Background(), f.client, process.Request{ProcessID: f.publication.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	total := len(f.store.nodes[snapshot.ID]["content"].(string))
	for _, node := range snapshot.Nodes {
		total += len(node.Content)
	}
	for _, edge := range snapshot.References {
		total += len(edge.Context)
	}
	for _, edges := range snapshot.Edges {
		for _, edge := range edges {
			total += len(edge.Context)
		}
	}
	codeID := f.publication.Members["feedback_code"]
	code := snapshot.Nodes[codeID].Content
	if total > process.MaxDefinitionBytes || snapshot.Hashes[codeID] != process.Hash(code) {
		t.Fatalf("definition not bounded/pinned: bytes=%d", total)
	}
	linked := 0
	for _, edge := range snapshot.References {
		var reference process.Reference
		if err := json.Unmarshal([]byte(edge.Context), &reference); err != nil {
			t.Fatal(err)
		}
		if edge.Source == codeID && reference.Role == "code" {
			linked++
		}
	}
	if linked != 19 {
		t.Fatal("shared immutable code member not reused", linked)
	}
	t.Logf("nativeDefinitionBytes=%d bound=%d members=%d sharedCodeBytes=%d consumers=%d sharedSHA256=%s processSHA256=%s", total, process.MaxDefinitionBytes, len(snapshot.Nodes), len(code), linked, snapshot.Hashes[codeID], snapshot.Hash)
	calls := 0
	f.engine.Model = feedbackModel{modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{}, nil
	})}
	before := len(f.store.writes)
	response := f.engine.Run(context.Background(), process.Request{ProcessID: f.publication.ProcessID, Arguments: map[string]any{"snapshot": feedbackCalls(t)[0].Snapshot, "feedbackOperation": "apply_code"}})
	if response.Error == nil || response.Error.Code != "invalid_arguments" || calls != 0 || len(f.store.writes) != before {
		t.Fatalf("caller supplied operation reached execution: %+v calls=%d", response.Error, calls)
	}
	data := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	data["job"].(map[string]any)["targetProfile"].(map[string]any)["required"].(map[string]any)["feedbackOperation"] = []any{"apply_code"}
	result, count := f.run(t, data, `{"facts":[],"notGeneralisableReason":"synthetic"}`)
	receipt := requireFeedbackReceipt(t, result, "completed")
	if count != 1 || receipt["feedbackOperation"] != nil {
		t.Fatal("nested untrusted data changed operation or leaked private binding")
	}
}
