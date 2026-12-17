package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/telmengedar/processor/internal/process"
	"net/http"
	"strings"
	"testing"
)

func TestFeedbackUnitProtocolInitialAndReplay(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	python, _, writes := process.FeedbackObservedPython(t)
	f.engine.Python = python
	call := feedbackCalls(t)[0]
	response, calls := f.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
	if response.Error != nil || response.Status != "completed" {
		t.Fatalf("initial: %s %v", response.Status, response.Error)
	}
	receipt := requireFeedbackReceipt(t, response, "completed")
	if calls != 1 || receipt["appliedToEnd"] != true {
		t.Fatalf("calls=%d receipt=%v", calls, receipt)
	}
	if nodes, edges := f.counts(); nodes != 19 || edges != 21 {
		t.Fatalf("graph=%d/%d", nodes, edges)
	}
	assertFeedbackPlanBounds(t, writes())
	maxNode, maxPlan := 0, 0
	for _, write := range writes() {
		if write.StdoutBytes > maxPlan {
			maxPlan = write.StdoutBytes
		}
		for _, n := range write.NodeBytes {
			if n > maxNode {
				maxNode = n
			}
		}
	}
	t.Logf("native maximum node=%dB plan stdout=%dB", maxNode, maxPlan)
	fields := feedbackFields(t, f.node("Feedback rating 9000101"))
	if fields["pending"] != "" || fields["derivations"] == "" {
		t.Fatal(fields)
	}
	before := len(f.store.writes)
	response, calls = f.run(t, call.Snapshot)
	requireFeedbackReceipt(t, response, "completed")
	if calls != 0 || len(f.store.writes) != before {
		t.Fatalf("replay calls=%d writes=%d", calls, len(f.store.writes)-before)
	}
}

func TestFeedbackUnitM7ScopeFailureConverges(t *testing.T) {
	t.Parallel()
	for _, different := range []bool{false, true} {
		t.Run(fmt.Sprint(different), func(t *testing.T) {
			t.Parallel()
			f := newExtractionFixture(t)
			call := feedbackCalls(t)[0]
			hit := false
			f.store.writeFault = func(r *http.Request, id int64) bool {
				if !hit && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/links") && r.URL.Query().Get("context") == "applies-to" && f.store.nodes[id]["type"] == "fact" {
					hit = true
					return true
				}
				return false
			}
			response, calls := f.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
			receipt := requireFeedbackReceipt(t, response, "failed")
			if !hit || calls != 1 || receipt["graphStatus"] != "FAILED" {
				t.Fatal(hit, calls, receipt)
			}
			fields := feedbackFields(t, f.node("Feedback rating 9000101"))
			if fields["derivations"] != "" || fields["pending"] == "" || fields["derivedFingerprint"] != nil {
				t.Fatal(fields)
			}
			for _, e := range f.store.edges {
				if e.Context == "derived-from" {
					t.Fatal("derivation precedes scope", e)
				}
			}
			f.store.writeFault = nil
			reply := extractionText(t, call.Extracted["rating"])
			if different {
				reply = `{"facts":[],"notGeneralisableReason":"changed answer"}`
			}
			response, calls = f.run(t, call.Snapshot, reply)
			requireFeedbackReceipt(t, response, "completed")
			if calls != 1 || feedbackFields(t, f.node("Feedback rating 9000101"))["pending"] != "" {
				t.Fatal(calls)
			}
			if different {
				for _, node := range f.store.nodes {
					if node["type"] == "fact" {
						t.Fatal("orphan after different answer", node)
					}
				}
			} else if n, e := f.counts(); n != 19 || e != 21 {
				t.Fatal(n, e)
			}
			before := len(f.store.writes)
			response, calls = f.run(t, call.Snapshot)
			requireFeedbackReceipt(t, response, "completed")
			if calls != 0 || len(f.store.writes) != before {
				t.Fatal("replay", calls, len(f.store.writes)-before)
			}
		})
	}
}

func TestFeedbackUnitM10CommittedRemovalRepairPreservesOtherSupporters(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	call := feedbackCalls(t)[0]
	response, _ := f.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
	requireFeedbackReceipt(t, response, "completed")
	var fact map[string]any
	for _, node := range f.store.nodes {
		if node["type"] == "fact" && strings.Contains(node["name"].(string), "Customer") {
			fact = node
		}
	}
	factID := fact["id"].(int64)
	unit := f.node("Feedback rating 9000101")
	unitID := unit["id"].(int64)
	for i := 0; i < 249; i++ {
		f.store.next++
		id := f.store.next
		key := fmt.Sprintf("Feedback rating %d", 9100000+i)
		fields := feedbackFields(t, unit)
		fields["pending"] = ""
		for _, ref := range strings.Fields(fields["derivations"].(string)) {
			if strings.HasPrefix(ref, "c.d.") {
				fields["derivations"] = ref
			}
		}
		f.store.nodes[id] = map[string]any{"id": id, "rootNodeId": f.root, "type": "feedback", "name": key, "content": feedbackTestBody(t, key, fields), "skipEmbedding": false}
		f.store.edges[feedbackPair(factID, id)] = process.Edge{Source: factID, Target: id, LinkType: "Unidirectional", Context: "derived-from"}
	}
	snapshot := feedbackRemovalSnapshot(t)
	hit := false
	f.store.writeFault = func(r *http.Request, id int64) bool {
		if !hit && r.Method == http.MethodDelete && r.URL.Path == fmt.Sprintf("/api/nodes/%d/links/%d", factID, unitID) {
			hit = true
			return true
		}
		return false
	}
	response, calls := f.run(t, snapshot, `{"facts":[],"notGeneralisableReason":"synthetic"}`)
	receipt := requireFeedbackReceipt(t, response, "failed")
	fields := feedbackFields(t, unit)
	if !hit || calls != 1 || receipt["graphStatus"] != "FAILED" || fields["derivations"] != "" || fields["pending"] == "" || feedbackActualSupport(f, fact["name"].(string)) != 250 {
		t.Fatal(hit, calls, receipt, fields)
	}
	if fields["support"] != nil || feedbackFields(t, fact)["support"] != nil {
		t.Fatal("legacy aggregate")
	}
	f.store.writeFault = nil
	response, calls = f.run(t, snapshot)
	requireFeedbackReceipt(t, response, "completed")
	if calls != 0 || feedbackActualSupport(f, fact["name"].(string)) != 249 || feedbackFields(t, unit)["pending"] != "" {
		t.Fatal("repair did not converge", calls)
	}
	before := len(f.store.writes)
	response, calls = f.run(t, snapshot)
	requireFeedbackReceipt(t, response, "completed")
	if calls != 0 || len(f.store.writes) != before {
		t.Fatal("replay", calls, len(f.store.writes)-before)
	}
}

func TestFeedbackUnitMaximumPackedParentAndFullVersionedPages(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	python, _, writes := process.FeedbackObservedPython(t)
	f.engine.Python = python
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	for _, group := range []string{"customer", "campaign", "job", "application", "applicant"} {
		snapshot[group].(map[string]any)[group+"Id"] = float64(9999999999)
	}
	snapshot["feedback"].(map[string]any)["comment"] = strings.Repeat("Ä", 400)
	answer := func(prefix string) string {
		facts := []any{}
		for i := 0; i < 5; i++ {
			facts = append(facts, map[string]any{"statement": "Prüfe die Anforderung.", "polarity": "demand", "scope": "job", "category": "skills", "topic": fmt.Sprintf("%s%d", prefix, i)})
		}
		return extractionText(t, map[string]any{"facts": facts})
	}
	response, calls := f.run(t, snapshot, answer("old"))
	requireFeedbackReceipt(t, response, "completed")
	if calls != 1 {
		t.Fatal(calls)
	}
	snapshot["snapshotAt"] = "2026-12-19T10:00:00Z"
	snapshot["feedback"].(map[string]any)["comment"] = strings.Repeat("Ä", 401)
	response, calls = f.run(t, snapshot, answer("new"))
	requireFeedbackReceipt(t, response, "completed")
	if calls != 1 {
		t.Fatal(calls)
	}
	max := 0
	packed := false
	for _, observation := range writes() {
		plan := observation.Projection["plan"].(map[string]any)
		nodes, _ := plan["nodes"].([]any)
		for i, node := range nodes {
			n := node.(map[string]any)
			if n["type"] != "feedback" {
				continue
			}
			if observation.NodeBytes[i] > max {
				max = observation.NodeBytes[i]
			}
			fields := feedbackFields(t, n)
			if len(strings.Fields(fields["derivations"].(string))) == 5 && len(strings.Fields(fields["pending"].(string))) == 6 {
				packed = true
			}
		}
	}
	assertFeedbackPlanBounds(t, writes())
	if !packed {
		t.Fatal("maximum D5/P5/full64page was never issued")
	}
	for _, node := range f.store.nodes {
		if node["type"] == "feedback-text" && !strings.Contains(node["name"].(string), " | ") {
			t.Fatal("unversioned page")
		}
	}
	t.Logf("native maximum packed feedback=%dB (limit1280)", max)
	before := len(f.store.writes)
	response, calls = f.run(t, snapshot)
	requireFeedbackReceipt(t, response, "completed")
	if calls != 0 || len(f.store.writes) != before {
		t.Fatal("maximum replay")
	}
}

func TestFeedbackFreshFormatAndImmutableScopeFailBeforeModel(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"missing-D", "missing-P", "legacy-support", "legacy-fingerprint", "old-page-token", "immutable-job", "immutable-campaign", "immutable-customer"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := newExtractionFixture(t)
			call := feedbackCalls(t)[0]
			r, _ := f.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
			requireFeedbackReceipt(t, r, "completed")
			node := f.node("Feedback rating 9000101")
			fields := feedbackFields(t, node)
			switch mode {
			case "missing-D":
				delete(fields, "derivations")
			case "missing-P":
				delete(fields, "pending")
			case "legacy-support":
				fields["support"] = 1
			case "legacy-fingerprint":
				fields["derivedFingerprint"] = "pending"
			case "old-page-token":
				fields["pending"] = "t.01234567.1"
			default:
				fields[strings.TrimPrefix(mode, "immutable-")+"Id"] = float64(42)
			}
			node["content"] = feedbackTestBody(t, node["name"].(string), fields)
			before := len(f.store.writes)
			response, calls := f.run(t, call.Snapshot)
			receipt := requireFeedbackReceipt(t, response, "failed")
			if calls != 0 || len(f.store.writes) != before || !strings.Contains(receipt["error"].(string), "format_mismatch") {
				t.Fatal(calls, len(f.store.writes)-before, receipt)
			}
		})
	}
}

func TestFeedbackListedParentEnvelopeForHTMLText(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	python, _, writes := process.FeedbackObservedPython(t)
	f.engine.Python = python
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["feedback"].(map[string]any)["comment"] = strings.Repeat("<>&", 100)
	response, _ := f.run(t, snapshot, `{"facts":[],"notGeneralisableReason":"synthetic"}`)
	requireFeedbackReceipt(t, response, "completed")
	node := f.node("Feedback rating 9000101")
	result, err := f.client.ListGraph(context.Background(), process.GraphReadScope{Root: f.root, MaxNodes: 3}, process.GraphListQuery{Type: "feedback"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(result.Nodes[0])
	max := 0
	for _, observation := range writes() {
		plan := observation.Projection["plan"].(map[string]any)
		nodes, _ := plan["nodes"].([]any)
		for i, row := range nodes {
			if row.(map[string]any)["type"] == "feedback" && observation.NodeBytes[i] > max {
				max = observation.NodeBytes[i]
			}
		}
	}
	t.Logf("applyASCIIparent=%dB listedGoJSONrow=%dB paged=%v", max, len(raw), feedbackFields(t, node)["textPages"])
	if len(raw) > 1408 {
		t.Fatalf("listed parent exceeded envelope: %d", len(raw))
	}
}

func TestFeedbackHTMLNodeBoundaryAndPagedRoundtrip(t *testing.T) {
	t.Parallel()
	f := newExtractionFixture(t)
	python, _, writes := process.FeedbackObservedPython(t)
	f.engine.Python = python
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["feedback"].(map[string]any)["comment"] = strings.Repeat("<>&", 20)
	response, _ := f.run(t, snapshot, `{"facts":[],"notGeneralisableReason":"synthetic"}`)
	requireFeedbackReceipt(t, response, "completed")
	var prototype map[string]any
	for _, observation := range writes() {
		plan := observation.Projection["plan"].(map[string]any)
		nodes, _ := plan["nodes"].([]any)
		for _, row := range nodes {
			n := row.(map[string]any)
			if n["type"] == "feedback" {
				prototype = n
			}
		}
	}
	prototype["content"] = f.node("Feedback rating 9000101")["content"]
	raw, _ := json.Marshal(prototype)
	if len(raw) >= 1280 {
		t.Fatal("boundary fixture not below limit", len(raw))
	}
	prototype["content"] = prototype["content"].(string) + strings.Repeat(" ", 1280-len(raw))
	raw, _ = json.Marshal(prototype)
	if len(raw) != 1280 || feedbackASCIIBytes(t, prototype) > 1280 {
		t.Fatal("wrong HTML native boundary", len(raw))
	}
	if err := process.FeedbackValidateDerivedNode(t, prototype); err != nil {
		t.Fatal(err)
	}
	f.node("Feedback rating 9000101")["content"] = prototype["content"]
	listed, err := f.client.ListGraph(context.Background(), process.GraphReadScope{Root: f.root, MaxNodes: 3}, process.GraphListQuery{Type: "feedback"})
	if err != nil {
		t.Fatal(err)
	}
	row, _ := json.Marshal(listed.Nodes[0])
	if len(row) > 1408 {
		t.Fatal("exact admitted node exceeds row allowance", len(row))
	}
	prototype["content"] = prototype["content"].(string) + "x"
	raw, _ = json.Marshal(prototype)
	if len(raw) != 1281 {
		t.Fatal("wrong native offset", len(raw))
	}
	if err := process.FeedbackValidateDerivedNode(t, prototype); err == nil {
		t.Fatal("native-only oversized node accepted")
	}
	snapshot["snapshotAt"] = "2026-12-19T10:00:00Z"
	text := strings.Repeat("<>&", 1500)
	snapshot["feedback"].(map[string]any)["comment"] = text
	response, calls := f.run(t, snapshot)
	requireFeedbackReceipt(t, response, "partial")
	if calls != 0 || feedbackLongFields(t, f, "rating", 9000101)["text"] != text {
		t.Fatal("HTML paging changed full text or called model", calls)
	}
	assertFeedbackPlanBounds(t, writes())
	t.Logf("native parent1280/+1 guard; admitted listedrow=%dB; HTML4500B complete paged roundtrip", len(row))
}

func TestFeedbackKnownOverrideMetadataReservedParentBound(t *testing.T) {
	t.Parallel()
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprint(existing), func(t *testing.T) {
			t.Parallel()
			f := newExtractionFixture(t)
			snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
			for _, group := range []string{"customer", "campaign", "job", "application", "applicant"} {
				snapshot[group].(map[string]any)[group+"Id"] = float64(9999999999)
			}
			override := map[string]any{"reason": "synthetic", "filter": strings.Repeat("x", 100), "recordedAt": "2026-12-18T10:00:00Z"}
			snapshot["feedback"] = map[string]any{"override": override}
			facts := []any{}
			for i := 0; i < 5; i++ {
				facts = append(facts, map[string]any{"statement": "Prüfe.", "polarity": "demand", "scope": "job", "category": "skills", "topic": fmt.Sprintf("synthetic%d", i)})
			}
			answer := extractionText(t, map[string]any{"facts": facts})
			previous := ""
			if existing {
				r, calls := f.run(t, snapshot, answer)
				requireFeedbackReceipt(t, r, "completed")
				if calls != 1 {
					t.Fatal("otherwise-valid control did not judge", calls)
				}
				node := f.node("Feedback override 9999999999")
				previous = node["content"].(string)
				if len(strings.Fields(feedbackFields(t, node)["derivations"].(string))) != 5 {
					t.Fatal("control did not establish D5")
				}
			}
			override["filter"] = strings.Repeat("x", 500)
			snapshot["snapshotAt"] = "2026-12-19T10:00:00Z"
			before := len(f.store.writes)
			for i := 0; i < 2; i++ {
				r, calls := f.run(t, snapshot)
				receipt := requireFeedbackReceipt(t, r, "failed")
				if calls != 0 || len(f.store.writes) != before || !strings.Contains(receipt["error"].(string), "node_bound") {
					t.Fatal("known metadata bound passed model/write gate", calls, len(f.store.writes)-before, receipt)
				}
			}
			node := f.node("Feedback override 9999999999")
			if existing && node["content"] != previous || !existing && node != nil {
				t.Fatal("known bound changed feedback")
			}
		})
	}
}
