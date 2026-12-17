package main

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
)

func TestDomainPackedIndependentCodec(t *testing.T) {
	raw := make([]byte, 42)
	raw[0] = 9
	raw[1] = 0
	raw[2] = 1 | 4 | 16 | 64
	for i, v := range []uint16{100, 200, 50, 4, 2, 1, 1, 0, 0} {
		binary.BigEndian.PutUint16(raw[3+2*i:5+2*i], v)
	}
	raw[21] = 9
	raw[22] = 1
	raw[23] = 2 | 8
	for i, v := range []uint16{101, 201, 0, 4, 0, 0, 0, 0, 0} {
		binary.BigEndian.PutUint16(raw[24+2*i:26+2*i], v)
	}
	token := base64.StdEncoding.EncodeToString(raw)
	stages, ok := decodeDomainStages(token)
	if !ok || len(stages) != 2 || stages[0].Kind != 1 || stages[1].Ordinal != 2 || stages[1].Available {
		t.Fatal("independent bytes decoded incorrectly")
	}
	if encodeDomainStages(stages) != token {
		t.Fatal("independent bytes not canonically encoded")
	}
	for _, mutate := range []func([]byte){func(b []byte) { b[0] = 0 }, func(b []byte) { b[2] |= 128 }, func(b []byte) { b[2] |= 3 }, func(b []byte) { b[2] &= ^byte(12) }, func(b []byte) { b[2] |= 48 }, func(b []byte) { b[12] = 9 }, func(b []byte) { b[34] = 1 }, func(b []byte) { b[23] |= 16 }, func(b []byte) { b[22] = 4 }} {
		bad := append([]byte(nil), raw...)
		mutate(bad)
		if _, ok := decodeDomainStages(base64.StdEncoding.EncodeToString(bad)); ok {
			t.Fatal("malformed flags/ranges/invariant accepted")
		}
	}
	for _, bad := range []string{"PRIVATE_SENTINEL", token + "\n", token + "=", strings.Repeat("A", 257*28), token[:len(token)-1]} {
		if _, ok := decodeDomainStages(bad); ok {
			t.Fatal("noncanonical/bounded encoding accepted")
		}
	}
	single := raw[:21]
	single = append([]byte(nil), single...)
	single[2] = 4 | 16 | 64
	max := strings.Repeat(base64.StdEncoding.EncodeToString(single), 256)
	if rows, ok := decodeDomainStages(max); !ok || len(rows) != 256 {
		t.Fatal("256 record bound")
	}
}

func TestDomainMeasurementMissingAndStrict(t *testing.T) {
	o := ingestDomainFixture()
	d, available, _ := projectDomain("ingest-v2", o)
	if available || d.Measurements != nil || d.State != "partial" {
		t.Fatal("missing became zero")
	}
	for _, value := range []any{nil, true, "PRIVATE", map[string]any{"version": 1, "complete": true}} {
		o := ingestDomainFixture()
		o["receipt"].(map[string]any)["measurements"] = value
		d, ok, _ := projectDomain("ingest-v2", o)
		if ok || d.State != "unsupported" || d.Counters != nil {
			t.Fatal("bad measurement accepted")
		}
	}
}

func TestDomainPackedEnvelopeBoundAndNoLeak(t *testing.T) {
	raw := make([]byte, 21)
	raw[0] = 9
	raw[2] = 4
	token := base64.StdEncoding.EncodeToString(raw)
	for _, n := range []int{0, 256, 257} {
		o := consolidationDomainFixture()
		r := o["receipt"].(map[string]any)
		scope := r["scopes"].([]any)[0].(map[string]any)
		scope["failedStageKind"] = "none"
		scope["failedStageOrdinal"] = 0
		r["measurements"] = map[string]any{"version": 2, "complete": true, "chunkBytes": 20480, "packedStages": strings.Repeat(token, n), "private": make(chan int)}
		d, available, _ := projectDomain("consolidation-v2", o)
		if available != (n <= 256) {
			t.Fatal("complete data availability")
		}
		if n > 256 {
			if d.State != "unsupported" {
				t.Fatal("overbound admitted")
			}
			continue
		}
		if d.Measurements == nil || *d.Measurements.StageCount != uint64(n) {
			t.Fatal("stage count")
		}
		encoded, err := json.Marshal(d)
		if err != nil || len(encoded) > 16<<10 || strings.Contains(string(encoded), "private") {
			t.Fatal("bounded public envelope")
		}
	}
}

func TestDomainV2MeasurementTypesAndHold(t *testing.T) {
	for _, mutate := range []func(map[string]any){
		func(m map[string]any) { m["version"] = true }, func(m map[string]any) { m["complete"] = nil },
		func(m map[string]any) { m["classes"].(map[string]any)["newFeedback"].(map[string]any)["eligible"] = 4 },
		func(m map[string]any) {
			m["units"].(map[string]any)["PRIVATE"] = map[string]any{"class": "newFeedback", "outcome": "facts"}
		},
		func(m map[string]any) { m["units"].(map[string]any)["rating"].(map[string]any)["class"] = "PRIVATE" },
		func(m map[string]any) { m["classes"].(map[string]any)["newFeedback"].(map[string]any)["facts"] = 0 },
	} {
		var response struct {
			Value map[string]any `json:"value"`
		}
		if err := json.Unmarshal([]byte(frozenIngestResponse), &response); err != nil {
			t.Fatal(err)
		}
		response.Value["graphStatus"] = "UNKNOWN"
		m := response.Value["measurements"].(map[string]any)
		mutate(m)
		d, ok, hold := projectDomain("ingest-v2", map[string]any{"receipt": response.Value})
		if ok || !hold || d.State != "unsupported" || d.Measurements != nil {
			t.Fatal("bad selected measurement lost hold/atomicity")
		}
	}
	var response struct {
		Value map[string]any `json:"value"`
	}
	if err := json.Unmarshal([]byte(frozenIngestResponse), &response); err != nil {
		t.Fatal(err)
	}
	m := response.Value["measurements"].(map[string]any)
	m["complete"] = false
	d, ok, _ := projectDomain("ingest-v2", map[string]any{"receipt": response.Value})
	if ok || d.State != "partial" || d.Measurements == nil {
		t.Fatal("incomplete terminal data became complete or zero")
	}
}

func TestDomainFailureOrdinalBound(t *testing.T) {
	raw := make([]byte, 21)
	raw[0] = 9
	raw[2] = 8
	token := base64.StdEncoding.EncodeToString(raw)
	scopes := make([]any, 256)
	for i := range scopes {
		scopes[i] = map[string]any{"row": 9, "outcome": "contract-failure", "chunks": 0, "merges": 0, "created": false, "failedStageKind": "single", "failedStageOrdinal": 1, "key": "PRIVATE_SCOPE", "failedStage": "PRIVATE_STAGE"}
	}
	o := consolidationDomainFixture()
	r := o["receipt"].(map[string]any)
	r["scopes"] = scopes
	r["measurements"] = map[string]any{"version": 2, "complete": true, "chunkBytes": 20480, "packedStages": strings.Repeat(token, 256)}
	d, ok, _ := projectDomain("consolidation-v2", o)
	if !ok || len(*d.FailedStages) != 256 || (*d.FailedStages)[255] != [4]uint64{256, 9, 0, 1} {
		t.Fatal("finite failures missing or wrong")
	}
	b, err := json.Marshal(d)
	if err != nil || len(b) > 16<<10 || strings.Contains(string(b), "PRIVATE") {
		t.Fatal("finite failures leak/bound")
	}
	for _, bad := range []any{0, 257, true, "PRIVATE"} {
		scopes[0].(map[string]any)["failedStageOrdinal"] = bad
		d, ok, _ := projectDomain("consolidation-v2", o)
		if ok || d.Measurements != nil {
			t.Fatal("bad failure ordinal admitted")
		}
	}
}

func TestDomainWholeReceiptBoundPreservesEffects(t *testing.T) {
	r := receipt{Hold: true, NodesCreated: 7, DomainMeasurementsAvailable: true, Domain: &domainResult{SchemaVersion: 2, Profile: "consolidation-v2", State: "complete", Measurements: &domainMeasurements{Version: 2}}}
	packed := strings.Repeat("A", 7168)
	r.Domain.Measurements.PackedStages = &packed
	failures := make([][4]uint64, 256)
	for i := range failures {
		failures[i] = [4]uint64{4096, 9, 2, 256}
	}
	r.Domain.FailedStages = &failures
	r.ResolvedIDs = make([]int64, 256)
	for i := range r.ResolvedIDs {
		r.ResolvedIDs[i] = 9223372036854775807
	}
	r = boundDomainReceipt(r)
	b, err := json.Marshal(r)
	if err != nil || len(b) > 16<<10 || r.Domain.State != "unsupported" || r.DomainMeasurementsAvailable || !r.Hold || r.NodesCreated != 7 {
		t.Fatal("whole receipt bound changed effect evidence/hold")
	}
}

func TestDomainFailureMetadataUnavailable(t *testing.T) {
	var response struct {
		Value map[string]any `json:"value"`
	}
	if err := json.Unmarshal([]byte(frozenConsolidationResponse), &response); err != nil {
		t.Fatal(err)
	}
	delete(response.Value["scopes"].([]any)[0].(map[string]any), "failedStageKind")
	d, ok, hold := projectDomain("consolidation-v2", map[string]any{"receipt": response.Value})
	if ok || !hold || d.State != "partial" || d.FailedStages != nil || d.Measurements == nil {
		t.Fatal("missing failure metadata fabricated zero/failure acceptance")
	}
}
