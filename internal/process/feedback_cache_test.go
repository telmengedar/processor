package process_test

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/process"
)

func feedbackTestBody(t *testing.T, title string, fields map[string]any) string {
	t.Helper()
	keys := []string{}
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines := []string{title, "", "Fields"}
	for _, key := range keys {
		lines = append(lines, key+": "+extractionText(t, fields[key]))
	}
	return strings.Join(lines, "\n")
}

func feedbackSupportFixture(t *testing.T, count int, cacheCurrentOnly bool) (*extractionFixture, string, []any) {
	t.Helper()
	f := newExtractionFixture(t)
	call := feedbackCalls(t)[0]
	response, _ := f.run(t, call.Snapshot, extractionText(t, call.Extracted["rating"]))
	requireFeedbackReceipt(t, response, "completed")
	key := "Fact Customer 90001 | demand | certificates: staplerschein"
	fact := f.node(key)
	base, _ := time.Parse(time.RFC3339, "2026-12-10T08:15:00Z")
	type evidence struct {
		key, stamp string
		at         time.Time
	}
	all := []evidence{{key: "Feedback rating 9000101", stamp: base.Format(time.RFC3339), at: base}}
	for i := 0; i < count-1; i++ {
		delta := -time.Duration(i+1) * time.Minute
		if !cacheCurrentOnly && i < 239 {
			delta = time.Duration(i+1) * time.Minute
		}
		at := base.Add(delta)
		name := fmt.Sprintf("Feedback rating %d", 9100000+i)
		f.store.next++
		id := f.store.next
		f.store.nodes[id] = map[string]any{"id": id, "rootNodeId": f.root, "type": "feedback", "name": name, "content": feedbackTestBody(t, name, map[string]any{"kind": "rating", "evidenceAt": at.Format(time.RFC3339)}), "skipEmbedding": false}
		f.store.edges[feedbackPair(fact["id"].(int64), id)] = process.Edge{Source: fact["id"].(int64), Target: id, LinkType: "Unidirectional", Context: "derived-from"}
		all = append(all, evidence{key: name, stamp: at.Format(time.RFC3339), at: at})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
	cache := []any{}
	if cacheCurrentOnly {
		cache = append(cache, "Feedback rating 9000101@"+base.Format(time.RFC3339))
	} else {
		for i, row := range all {
			if i == 200 {
				break
			}
			cache = append(cache, row.key+"@"+row.stamp)
		}
		sort.Slice(cache, func(i, j int) bool { return cache[i].(string) < cache[j].(string) })
	}
	fields := feedbackFields(t, fact)
	fields["support"], fields["evidence"], fields["evidenceListed"], fields["latestEvidenceAt"] = count, cache, len(cache), all[0].stamp
	fact["content"] = feedbackTestBody(t, key, fields)
	return f, key, cache
}

func feedbackRemovalSnapshot(t *testing.T) map[string]any {
	t.Helper()
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["snapshotAt"] = "2026-12-19T09:00:00Z"
	snapshot["feedback"].(map[string]any)["comment"] = "synthetic no rule"
	return snapshot
}

func feedbackActualSupport(f *extractionFixture, key string) int {
	id := f.node(key)["id"].(int64)
	count := 0
	for _, edge := range f.store.edges {
		if edge.Source == id && edge.Context == "derived-from" && edge.LinkType == "Unidirectional" {
			count++
		}
	}
	return count
}

func TestFeedbackUncachedRemovalInterruptedBeforeEdgePhaseResumesWithoutDoubleDecrement(t *testing.T) {
	f, key, cache := feedbackSupportFixture(t, 250, false)
	snapshot := feedbackRemovalSnapshot(t)
	factID := f.node(key)["id"].(int64)
	unitID := f.node("Feedback rating 9000101")["id"].(int64)
	fault := false
	f.store.writeFault = func(r *http.Request, id int64) bool {
		if !fault && r.Method == http.MethodDelete && r.URL.Path == fmt.Sprintf("/api/nodes/%d/links/%d", factID, unitID) {
			fault = true
			return true
		}
		return false
	}
	first, calls := f.run(t, snapshot, `{"facts":[],"notGeneralisableReason":"synthetic"}`)
	requireFeedbackReceipt(t, first, "failed")
	if !fault || calls != 1 || feedbackFields(t, f.node(key))["support"] != float64(249) || feedbackActualSupport(f, key) != 250 || feedbackFields(t, f.node("Feedback rating 9000101"))["derivedFingerprint"] != "pending" {
		t.Fatal("otherwise-valid interruption did not reach metadata-before-edge boundary")
	}
	f.store.writeFault = nil
	second, calls := f.run(t, snapshot, `{"facts":[],"notGeneralisableReason":"synthetic"}`)
	requireFeedbackReceipt(t, second, "completed")
	fields := feedbackFields(t, f.node(key))
	if calls != 1 || fields["support"] != float64(249) || feedbackActualSupport(f, key) != 249 || extractionText(t, fields["evidence"]) != extractionText(t, cache) {
		t.Fatalf("support drift after known interruption: stored=%v actual=%d calls=%d", fields["support"], feedbackActualSupport(f, key), calls)
	}
	before := len(f.store.writes)
	third, calls := f.run(t, snapshot)
	requireFeedbackReceipt(t, third, "completed")
	if calls != 0 || len(f.store.writes) != before {
		t.Fatal("settled replay wrote or called")
	}
}

func TestFeedbackUncachedOldDerivationUsesEdgesAndLeavesNewestCache(t *testing.T) {
	f, key, cache := feedbackSupportFixture(t, 250, false)
	latest := feedbackFields(t, f.node(key))["latestEvidenceAt"]
	before := len(f.store.reads)
	response, calls := f.run(t, feedbackRemovalSnapshot(t), `{"facts":[],"notGeneralisableReason":"synthetic"}`)
	requireFeedbackReceipt(t, response, "completed")
	fields := feedbackFields(t, f.node(key))
	if calls != 1 || fields["support"] != float64(249) || feedbackActualSupport(f, key) != 249 || fields["latestEvidenceAt"] != latest || extractionText(t, fields["evidence"]) != extractionText(t, cache) || fields["evidenceListed"] != float64(200) {
		t.Fatal(fields, calls)
	}
	for _, query := range f.store.reads[before:] {
		if strings.HasPrefix(query.Get("path"), "[type:fact,") {
			t.Fatal("uncached old removal unexpectedly refilled", query)
		}
	}
}

func TestFeedbackConditionalRefillRebuildsNewestRemainingSupports(t *testing.T) {
	f, key, _ := feedbackSupportFixture(t, 5, true)
	before := len(f.store.reads)
	snapshot := feedbackRemovalSnapshot(t)
	response, calls := f.run(t, snapshot, `{"facts":[],"notGeneralisableReason":"synthetic"}`)
	requireFeedbackReceipt(t, response, "completed")
	fields := feedbackFields(t, f.node(key))
	if calls != 1 || fields["support"] != float64(4) || feedbackActualSupport(f, key) != 4 || fields["evidenceListed"] != float64(4) || len(fields["evidence"].([]any)) != 4 || fields["latestEvidenceAt"] != "2026-12-10T08:14:00Z" {
		t.Fatal(fields, calls)
	}
	refills := 0
	for _, query := range f.store.reads[before:] {
		if strings.HasPrefix(query.Get("path"), "[type:fact,") {
			refills++
			if query.Get("type") != "feedback" || query.Get("path") != `[type:fact,name:"Fact Customer 90001 | demand | certificates: staplerschein"]/[type:feedback]` {
				t.Fatal(query)
			}
		}
	}
	if refills != 1 {
		t.Fatal("missing exact refill", refills)
	}
	beforeWrites := len(f.store.writes)
	replay, replayCalls := f.run(t, snapshot)
	requireFeedbackReceipt(t, replay, "completed")
	if replayCalls != 0 || len(f.store.writes) != beforeWrites {
		t.Fatal("refill result did not settle")
	}
}

func TestFeedbackEvidenceRefillMismatchAndBoundRefuseBeforeModelOrWrite(t *testing.T) {
	for _, mode := range []string{"count-mismatch", "support-bound"} {
		t.Run(mode, func(t *testing.T) {
			count := 5
			if mode == "support-bound" {
				count = 401
			}
			f, key, _ := feedbackSupportFixture(t, count, true)
			if mode == "count-mismatch" {
				f.store.listReply = func(query url.Values, rows []map[string]any) map[string]any {
					if strings.HasPrefix(query.Get("path"), "[type:fact,") {
						rows = rows[:len(rows)-1]
					}
					return map[string]any{"result": rows, "total": len(rows)}
				}
			}
			before := len(f.store.writes)
			code := "evidence_mismatch"
			if mode == "support-bound" {
				code = "evidence_bound"
			}
			for i := 0; i < 2; i++ {
				response, calls := f.run(t, feedbackRemovalSnapshot(t))
				receipt := requireFeedbackReceipt(t, response, "failed")
				if calls != 0 || len(f.store.writes) != before || !strings.Contains(fmt.Sprint(receipt["error"]), code) || !strings.Contains(fmt.Sprint(receipt["error"]), key) {
					t.Fatal(calls, receipt)
				}
			}
		})
	}
}

func TestFeedbackEdgeBoundAndForeignDerivationSourceRefuseBeforeModelOrWrite(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(fmt.Sprint(foreign), func(t *testing.T) {
			f, _, _ := feedbackSupportFixture(t, 5, true)
			unit := f.node("Feedback rating 9000101")["id"].(int64)
			count := 20
			if foreign {
				count = 1
			}
			for i := 0; i < count; i++ {
				f.store.next++
				id := f.store.next
				kind, context, root := "feedback-text", "text-of", f.root
				if foreign {
					kind, context, root = "fact", "derived-from", f.root+1000
				}
				f.store.nodes[id] = map[string]any{"id": id, "rootNodeId": root, "type": kind, "name": fmt.Sprintf("synthetic unrequested %d", i), "content": "synthetic", "skipEmbedding": true}
				f.store.edges[feedbackPair(id, unit)] = process.Edge{Source: id, Target: unit, LinkType: "Unidirectional", Context: context}
			}
			before := len(f.store.writes)
			response, calls := f.run(t, feedbackRemovalSnapshot(t))
			receipt := requireFeedbackReceipt(t, response, "failed")
			if calls != 0 || len(f.store.writes) != before || !strings.Contains(fmt.Sprint(receipt["error"]), "scope") {
				t.Fatal(calls, receipt)
			}
		})
	}
}

func TestFeedbackInterruptedNewFactBeforeScopeEdgeRemainsDiscoverable(t *testing.T) {
	f := newExtractionFixture(t)
	key := "Fact Job 900101 | demand | skills: synthetic-new"
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	answer := `{"facts":[{"statement":"Prüfe die belegte Anforderung.","polarity":"demand","scope":"job","category":"skills","topic":"synthetic-new"}]}`
	links := 0
	f.store.writeFault = func(r *http.Request, id int64) bool {
		node := f.store.nodes[id]
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/links") && node != nil && node["type"] == "fact" && node["name"] == key {
			links++
			return links == 2
		}
		return false
	}
	first, calls := f.run(t, snapshot, answer)
	requireFeedbackReceipt(t, first, "failed")
	if calls != 1 || links != 2 {
		t.Fatal("otherwise-valid new-fact failure did not reach scope edge", calls, links)
	}
	id := f.node(key)["id"].(int64)
	unit := f.node("Feedback rating 9000101")["id"].(int64)
	if edge := f.store.edges[feedbackPair(id, unit)]; edge.Source != id || edge.Target != unit || edge.Context != "derived-from" {
		t.Fatal("derivation was not confirmed before failure")
	}
	job := f.node("Job 900101")["id"].(int64)
	if _, exists := f.store.edges[feedbackPair(id, job)]; exists {
		t.Fatal("scope edge unexpectedly exists")
	}
	f.store.writeFault = nil
	second, resendCalls := f.run(t, snapshot, answer)
	requireFeedbackReceipt(t, second, "completed")
	if resendCalls != 1 || feedbackActualSupport(f, key) != 1 {
		t.Fatal("partial new fact did not converge")
	}
}
