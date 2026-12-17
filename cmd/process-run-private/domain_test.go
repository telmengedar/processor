package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/process"
	"math"
	"strings"
	"testing"
)

func setupDomainFixture() map[string]any {
	return map[string]any{"receipt": map[string]any{"status": "COMPLETED", "nodesCreated": 1, "nodesUpdated": 2, "nodesUnchanged": 3, "edgesAdded": 4, "edgesUpdated": 5, "edgesRemoved": 6}}
}
func ingestDomainFixture() map[string]any {
	return map[string]any{"receipt": map[string]any{"status": "completed", "llmCalls": 2, "unmappedStates": 0, "appliedToEnd": true, "graphStatus": "COMPLETED", "nodesCreated": 1, "nodesUpdated": 2, "nodesUnchanged": 3, "edgesAdded": 4, "edgesRemoved": 5, "feedback": []any{map[string]any{"outcome": "repair", "textStored": "yes"}, map[string]any{"outcome": "facts:5", "textStored": "no"}}}}
}
func consolidationDomainFixture() map[string]any {
	return map[string]any{"receipt": map[string]any{"status": "completed", "llmCalls": 2, "plannedJudgements": 2, "plannedApplies": 1, "plannedVisits": 1, "rejectedRule1": 0, "rejectedRule2": 0, "fallbackLabels": 0, "extractsCreated": 1, "extractsUpdated": 0, "extractsUnchanged": 0, "extractsDeleted": 0, "scopes": []any{map[string]any{"row": 9, "outcome": "updated", "chunks": 2, "merges": 1, "created": true}}}}
}

func TestDomainAllowlistNoLeak(t *testing.T) {
	for _, f := range []struct {
		profile string
		fixture func() map[string]any
	}{{"setup-v1", setupDomainFixture}, {"ingest-v1", ingestDomainFixture}, {"consolidation-v1", consolidationDomainFixture}} {
		o := f.fixture()
		o["arguments"] = map[string]any{"PRIVATE_KEY": "PRIVATE_SENTINEL"}
		r := o["receipt"].(map[string]any)
		for _, k := range []string{"error", "resolved", "operations", "affected", "phase", "text", "key", "customerName", "failedStage", "label", "fingerprint"} {
			r[k] = map[string]any{"PRIVATE_KEY": "PRIVATE_SENTINEL"}
		}
		d, available, _ := projectDomain(f.profile, o)
		if !available {
			t.Fatal("valid fixture refused")
		}
		b, err := json.Marshal(d)
		if err != nil || strings.Contains(string(b), "PRIVATE") {
			t.Fatal("projection leak")
		}
	}
}
func TestDomainStrictTypes(t *testing.T) {
	for _, v := range []any{nil, true, "1", -1, 1.5, math.NaN(), math.Inf(1), uint64(9007199254740992), json.Number("1e999999999"), json.Number("1/1")} {
		o := setupDomainFixture()
		o["receipt"].(map[string]any)["nodesCreated"] = v
		d, ok, _ := projectDomain("setup-v1", o)
		if ok || d.State != "unsupported" || d.Counters != nil {
			t.Fatalf("invalid integer admitted: %T", v)
		}
	}
	for _, v := range []any{0, 1, int64(2), uint64(3), float64(4), json.Number("5.0"), json.Number("60e-1")} {
		if _, ok := domainInteger(v); !ok {
			t.Fatalf("valid integer rejected %v", v)
		}
	}
	for _, v := range []any{nil, "facts:6", "facts:05", "PRIVATE"} {
		o := ingestDomainFixture()
		o["receipt"].(map[string]any)["feedback"] = []any{map[string]any{"outcome": v}}
		d, ok, _ := projectDomain("ingest-v1", o)
		if ok || d.Counters != nil {
			t.Fatal("invalid outcome admitted")
		}
	}
	for _, row := range []any{0, 10, true, nil} {
		o := consolidationDomainFixture()
		o["receipt"].(map[string]any)["scopes"].([]any)[0].(map[string]any)["row"] = row
		if _, ok, _ := projectDomain("consolidation-v1", o); ok {
			t.Fatal("invalid row")
		}
	}
	o := consolidationDomainFixture()
	r := o["receipt"].(map[string]any)
	r["scopes"] = []any{map[string]any{"row": 9, "outcome": "updated", "chunks": domainMaxInteger, "merges": 0, "created": true}, map[string]any{"row": 9, "outcome": "updated", "chunks": 1, "merges": 0, "created": true}}
	if _, ok, _ := projectDomain("consolidation-v1", o); ok {
		t.Fatal("sum overflow admitted")
	}
}
func TestDomainBounds(t *testing.T) {
	for _, count := range []int{4096, 4097} {
		o := ingestDomainFixture()
		a := make([]any, count)
		for i := range a {
			a[i] = map[string]any{"outcome": "unchanged"}
		}
		o["receipt"].(map[string]any)["feedback"] = a
		o["unknown"] = strings.Repeat("PRIVATE", 1<<20)
		d, ok, _ := projectDomain("ingest-v1", o)
		if ok != (count == 4096) {
			t.Fatal("array boundary")
		}
		b, _ := json.Marshal(d)
		if len(b) > 16<<10 {
			t.Fatal("output bound")
		}
	}
}
func TestDomainProducerFixtures(t *testing.T) {
	d, ok, _ := projectDomain("setup-v1", setupDomainFixture())
	if !ok || *d.Counters.EdgesUpdated != 5 {
		t.Fatal("setup fields")
	}
	d, ok, _ = projectDomain("ingest-v1", ingestDomainFixture())
	if !ok || d.FeedbackOutcomes.Repair != 1 || *d.AcceptedFactCount != 5 || *d.TextStorageReportedCount != 2 {
		t.Fatal("ingest aggregates")
	}
	d, ok, _ = projectDomain("consolidation-v1", consolidationDomainFixture())
	if !ok || d.ScopesByRow["row9"].Updated != 1 || d.ScopesByRow["row1"].Updated != 0 || *d.ReportedChunks != 2 {
		t.Fatal("row aggregation")
	}
	for _, r := range []map[string]any{{"status": "completed", "customer": "not-found", "llmCalls": 0}, {"status": "failed", "reason": "capacity", "llmCalls": 0}, {"status": "stale", "llmCalls": 0}} {
		profile := "consolidation-v1"
		if r["status"] == "stale" {
			profile = "ingest-v1"
		}
		d, ok, _ := projectDomain(profile, map[string]any{"receipt": r})
		if ok || d.State != "partial" || d.Counters != nil {
			t.Fatal("early receipt fabricated metrics")
		}
	}
	for _, found := range []bool{false, true} {
		a := map[string]any{"found": found, "skipped": []any{map[string]any{"row": 9, "reason": "contract-failure"}}, "scope": map[string]any{"row": 9, "label": "PRIVATE"}, "insightId": 123, "text": "PRIVATE"}
		d, ok, _ := projectDomain("guidance-v1", map[string]any{"answer": a})
		if !ok || d.Guidance.Found != found || d.Guidance.SkippedContractFailureByRow["row9"] != 1 {
			t.Fatal("guidance")
		}
		if !found && (d.Guidance.ScopeRow != nil || d.Guidance.InsightID != nil) {
			t.Fatal("false guidance identity")
		}
	}
}
func TestDomainHoldPreserved(t *testing.T) {
	o := ingestDomainFixture()
	r := o["receipt"].(map[string]any)
	r["graphStatus"] = "UNKNOWN"
	r["nodesCreated"] = nil
	d, ok, hold := projectDomain("ingest-v1", o)
	if ok || !hold || d.State != "unsupported" {
		t.Fatal("invalid measurement lost unknown")
	}
}

func TestDomainProfileExactPin(t *testing.T) {
	_, o := fixture(t)
	o.domainProfile = "ingest-v1"
	o.domainSchema = domainSchemaHash()
	b := domainBinding{o.processID, o.processHash, o.rootID, o.rootHash, o.domainProfile}
	if !validDomainBinding(o, []domainBinding{b}) || validDomainBinding(o, compiledDomainBindings) {
		t.Fatal("binding control")
	}
	for _, change := range []func(*options){func(o *options) { o.processID++ }, func(o *options) { o.rootID++ }, func(o *options) { o.processHash = strings.Repeat("0", 64) }, func(o *options) { o.rootHash = strings.Repeat("0", 64) }, func(o *options) { o.domainProfile = "setup-v1" }, func(o *options) { o.domainSchema = strings.Repeat("0", 64) }, func(o *options) { o.domainProfile = "" }} {
		bad := o
		change(&bad)
		if validDomainBinding(bad, []domainBinding{b}) {
			t.Fatal("wrong tuple accepted")
		}
	}
	in := &unreadPrivateInput{}
	var out bytes.Buffer
	args := []string{"--process-id", "1", "--memory-root-id", "2", "--process-sha256", strings.Repeat("0", 64), "--memory-root-sha256", strings.Repeat("0", 64), "--deadline", "1s", "--max-model-calls", "1", "--domain-profile", "ingest-v1", "--domain-schema-sha256", domainSchemaHash()}
	if commandWithGuard(context.Background(), args, in, &out, func() error { return nil }) != 1 || in.reads != 0 || !strings.Contains(out.String(), "pin_refused") {
		t.Fatal("unapproved domain reached input")
	}
	g, opts := fixture(t)
	opts.domainProfile = o.domainProfile
	opts.domainSchema = o.domainSchema
	m := &fakeModel{}
	r := execute(context.Background(), opts, process.Request{}, g, m, boot.LimitsConfig{})
	if g.processReads != 0 || g.writes != 0 || m.calls != 0 || !r.Hold {
		t.Fatal("unapproved execution")
	}
}

func TestDomainSelectedFieldsRejectMissingAndWrongTypes(t *testing.T) {
	bad := []any{nil, true, "PRIVATE", -1, 1.5, math.NaN(), math.Inf(1), domainMaxInteger + 1}
	for _, f := range []struct {
		profile string
		fixture func() map[string]any
		keys    []string
	}{
		{"setup-v1", setupDomainFixture, []string{"nodesCreated", "nodesUpdated", "nodesUnchanged", "edgesAdded", "edgesUpdated", "edgesRemoved"}},
		{"ingest-v1", ingestDomainFixture, []string{"llmCalls", "unmappedStates", "nodesCreated", "nodesUpdated", "nodesUnchanged", "edgesAdded", "edgesRemoved"}},
		{"consolidation-v1", consolidationDomainFixture, []string{"llmCalls", "plannedJudgements", "plannedApplies", "plannedVisits", "rejectedRule1", "rejectedRule2", "fallbackLabels", "extractsCreated", "extractsUpdated", "extractsUnchanged", "extractsDeleted"}},
	} {
		for _, k := range f.keys {
			for _, v := range bad {
				o := f.fixture()
				o["receipt"].(map[string]any)[k] = v
				d, ok, _ := projectDomain(f.profile, o)
				if ok || d.State != "unsupported" || d.Counters != nil {
					t.Fatalf("selected field accepted %s/%s", f.profile, k)
				}
			}
			o := f.fixture()
			delete(o["receipt"].(map[string]any), k)
			if _, ok, _ := projectDomain(f.profile, o); ok {
				t.Fatalf("missing counter %s", k)
			}
		}
	}
	for _, outcome := range []string{"unchanged", "updated", "contract-failure", "deleted", "relabelled"} {
		o := consolidationDomainFixture()
		r := o["receipt"].(map[string]any)
		m := r["scopes"].([]any)[0].(map[string]any)
		m["outcome"] = outcome
		d, ok, _ := projectDomain("consolidation-v1", o)
		if !ok || *d.ScopeCount != 1 {
			t.Fatal("outcome refused")
		}
		expected := uint64(0)
		if outcome == "updated" || outcome == "contract-failure" {
			expected = 2
		}
		if *d.ReportedChunks != expected {
			t.Fatal("branch counts")
		}
		m["chunks"] = true
		if _, ok, _ := projectDomain("consolidation-v1", o); ok {
			t.Fatal("optional count invalid")
		}
	}
	o := consolidationDomainFixture()
	r := o["receipt"].(map[string]any)
	r["status"] = "unknown"
	for _, k := range []string{"plannedJudgements", "plannedApplies", "plannedVisits", "rejectedRule1", "rejectedRule2", "fallbackLabels", "extractsCreated", "extractsUpdated", "extractsUnchanged", "extractsDeleted"} {
		delete(r, k)
	}
	d, ok, hold := projectDomain("consolidation-v1", o)
	if ok || !hold || d.State != "partial" || d.Counters.PlannedApplies != nil || d.ScopesByRow["row9"].Updated != 1 {
		t.Fatal("unknown partial metrics")
	}
}
