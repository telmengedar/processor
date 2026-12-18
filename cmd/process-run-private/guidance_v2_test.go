package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/process"
)

type guidanceFixture struct {
	Question  map[string]any          `json:"question"`
	Reference map[string]any          `json:"reference"`
	Nodes     []process.GraphListNode `json:"nodes"`
	Answer    map[string]any          `json:"answer"`
}

func authoredGuidanceFixture(t *testing.T) guidanceFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/public-guidance-answer.json")
	if err != nil {
		t.Fatal(err)
	}
	var f guidanceFixture
	if json.Unmarshal(raw, &f) != nil {
		t.Fatal("authored fixture")
	}
	return f
}
func TestGuidanceV2AuthoredOrderedWire(t *testing.T) {
	f := authoredGuidanceFixture(t)
	for _, reverse := range []bool{false, true} {
		answer := f.Answer
		if reverse {
			a := answer["skipped"].([]any)
			a[0], a[1] = a[1], a[0]
		}
		d, ok, _ := projectDomain("guidance-v2", map[string]any{"answer": answer})
		if !ok || d.SchemaVersion != 2 || d.Guidance == nil {
			t.Fatal("authored answer not projected")
		}
		raw, err := json.Marshal(d.Guidance)
		if err != nil || bytes.Contains(raw, []byte("PRIVATE")) {
			t.Fatal("private guidance leak")
		}
		var wire struct {
			Found     bool              `json:"found"`
			Rows      []uint64          `json:"skippedRows"`
			Count     uint64            `json:"skippedCount"`
			ByRow     map[string]uint64 `json:"skippedContractFailureByRow"`
			ScopeRow  uint64            `json:"scopeRow"`
			InsightID uint64            `json:"insightId"`
		}
		if json.Unmarshal(raw, &wire) != nil {
			t.Fatal("typed guidance wire")
		}
		want := []uint64{1, 2}
		if reverse {
			want = []uint64{2, 1}
		}
		if !reflect.DeepEqual(wire.Rows, want) || wire.Count != 2 || wire.ByRow["row1"] != 1 || wire.ByRow["row2"] != 1 || !wire.Found || wire.ScopeRow != 3 || wire.InsightID != 102 {
			t.Fatal("ordered vector/count/histogram wire mismatch")
		}
	}
	d, ok, _ := projectDomain("guidance-v2", map[string]any{"answer": map[string]any{"found": false, "skipped": []any{}}})
	if !ok {
		t.Fatal("empty authored shape")
	}
	raw, _ := json.Marshal(d.Guidance)
	if !bytes.Contains(raw, []byte(`"skippedRows":[]`)) || bytes.Contains(raw, []byte("scopeRow")) || bytes.Contains(raw, []byte("insightId")) {
		t.Fatal("empty vector encoded as null/string or fabricated scope")
	}
	legacy, ok, _ := projectDomain("guidance-v1", map[string]any{"answer": f.Answer})
	if !ok {
		t.Fatal("legacy failed")
	}
	raw, _ = json.Marshal(legacy.Guidance)
	if bytes.Contains(raw, []byte("skippedRows")) {
		t.Fatal("legacy wire changed")
	}
}
func TestGuidanceV2StrictOrderInputs(t *testing.T) {
	for _, value := range []any{nil, true, "PRIVATE", []any{map[string]any{"row": 1, "reason": "contract-failure"}, map[string]any{"row": 1, "reason": "contract-failure"}}, []any{map[string]any{"row": 0, "reason": "contract-failure"}}, []any{map[string]any{"row": true, "reason": "contract-failure"}}, []any{map[string]any{"row": 1, "reason": "PRIVATE"}}, make([]any, 10)} {
		f := authoredGuidanceFixture(t)
		f.Answer["skipped"] = value
		d, ok, _ := projectDomain("guidance-v2", map[string]any{"answer": f.Answer})
		if ok || d.State != "unsupported" || d.Guidance != nil {
			t.Fatal("invalid selected ordered input admitted")
		}
	}
	f := authoredGuidanceFixture(t)
	delete(f.Answer, "skipped")
	if _, ok, _ := projectDomain("guidance-v2", map[string]any{"answer": f.Answer}); ok {
		t.Fatal("missing skipped defaulted")
	}
	f = authoredGuidanceFixture(t)
	f.Answer["scope"].(map[string]any)["row"] = 1
	if _, ok, _ := projectDomain("guidance-v2", map[string]any{"answer": f.Answer}); ok {
		t.Fatal("selected scope also skipped")
	}
}
func TestGuidanceV2ActualExecuteConsumer(t *testing.T) {
	f := authoredGuidanceFixture(t)
	g, o := fixture(t)
	step := g.nodes[2]
	body, _ := json.Marshal(process.Step{Version: 2, Key: "end", Kind: "return", Output: map[string]any{"answer": f.Answer}})
	step.Content = string(body)
	g.nodes[2] = step
	var def process.Definition
	json.Unmarshal([]byte(g.nodes[1].Content), &def)
	def.Outputs = map[string]process.Declaration{"answer": {Type: "object"}}
	def.Members[0].SHA256 = process.Hash(step.Content)
	body, _ = json.Marshal(def)
	node := g.nodes[1]
	node.Content = string(body)
	g.nodes[1] = node
	o.processHash = process.Hash(node.Content)
	o.domainProfile = "guidance-v2"
	o.domainSchema = domainSchemaHash()
	saved := compiledDomainBindings
	t.Cleanup(func() { compiledDomainBindings = saved })
	compiledDomainBindings = []domainBinding{{o.processID, o.processHash, o.rootID, o.rootHash, o.domainProfile}}
	r := execute(context.Background(), o, process.Request{ProcessID: o.processID, Arguments: map[string]any{"snapshot": "PRIVATE"}}, g, &fakeModel{}, boot.LimitsConfig{})
	if r.Hold || r.NativeStatus != "completed" || !r.DomainMeasurementsAvailable || r.Domain == nil || r.Domain.SchemaVersion != 2 || r.Domain.Guidance.SkippedRows == nil || !reflect.DeepEqual(*r.Domain.Guidance.SkippedRows, []uint64{1, 2}) {
		t.Fatal("actual helper consumer dropped ordered profile")
	}
}

func TestGuidanceV2FrozenSafeWireFixture(t *testing.T) {
	f := authoredGuidanceFixture(t)
	d, ok, _ := projectDomain("guidance-v2", map[string]any{"answer": f.Answer})
	if !ok {
		t.Fatal("authored projection")
	}
	got, err := json.Marshal(d.Guidance)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := os.ReadFile("testdata/public-guidance-v2-summary.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, bytes.TrimSpace(expected)) {
		t.Fatal("frozen authored-to-projector typed wire changed")
	}
}
