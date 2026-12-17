package main

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

type guidanceImportGraph struct {
	*fakeGraph
	data guidanceFixture
}

func (g guidanceImportGraph) CreateProcessNode(_ context.Context, kind, name string) (int64, error) {
	ids := map[string]int64{"data_root": 155578, "reference_reader": 155678, "insight_reader": 155679, "reference": 155680, "chain": 155681, "chain_code": 155682, "insights": 155683, "select": 155684, "select_code": 155685, "done": 155686}
	id := ids[name]
	if kind == "process" {
		id = 155677
	}
	if kind == "memory-root" {
		id = 155578
	}
	if id == 0 {
		panic("unexpected public guidance node")
	}
	g.nodes[id] = loop.Anchor{ID: id, Type: kind, Name: name}
	return id, nil
}
func (g guidanceImportGraph) SetProcessContent(_ context.Context, id int64, body string) error {
	n := g.nodes[id]
	n.Content = body
	g.nodes[id] = n
	return nil
}
func (g guidanceImportGraph) SetProcessTextContent(c context.Context, id int64, body string) error {
	return g.SetProcessContent(c, id, body)
}
func (g guidanceImportGraph) LinkProcessNodes(_ context.Context, e process.Edge) error {
	g.edges[e.Source] = append(g.edges[e.Source], e)
	g.edges[e.Target] = append(g.edges[e.Target], e)
	return nil
}
func (g guidanceImportGraph) ListGraph(_ context.Context, _ process.GraphReadScope, q process.GraphListQuery) (process.GraphListResult, error) {
	if q.Type == "location-reference" {
		body, _ := json.Marshal(g.data.Reference)
		return process.GraphListResult{Nodes: []process.GraphListNode{{ID: 155687, Type: "location-reference", Name: "Location reference", Content: string(body)}}, Count: 1}, nil
	}
	if q.Type != "insight" {
		panic("unexpected guidance query")
	}
	return process.GraphListResult{Nodes: g.data.Nodes, Count: len(g.data.Nodes)}, nil
}
func TestInstalledPublicGuidanceV2Wire(t *testing.T) {
	raw, err := os.ReadFile("testdata/public-guidance-blueprint.json")
	if err != nil {
		t.Fatal(err)
	}
	var b process.Blueprint
	if json.Unmarshal(raw, &b) != nil {
		t.Fatal("public builder fixture")
	}
	canonical, _ := json.Marshal(b)
	if process.Hash(string(canonical)) != "597aa113dc0c984a43bc83af72d6c7b36c132ddc57305b79e57ab49a7cb31418" {
		t.Fatal("actual public guidance Blueprint hash differs")
	}
	for _, mode := range []string{"found", "no-match", "all-markers"} {
		t.Run(mode, func(t *testing.T) {
			f := authoredGuidanceFixture(t)
			want := []uint64{1, 2}
			if mode == "no-match" {
				f.Nodes = []process.GraphListNode{}
				want = []uint64{}
			}
			if mode == "all-markers" {
				f.Nodes[2].Content = strings.Replace(f.Nodes[2].Content, `"valid"`, `"contract-failure"`, 1)
				want = []uint64{1, 2, 3}
			}
			g := guidanceImportGraph{fakeGraph: &fakeGraph{nodes: map[int64]loop.Anchor{}, edges: map[int64][]process.Edge{}}, data: f}
			pub, err := process.Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			defHash := process.Hash(g.nodes[pub.ProcessID].Content)
			if defHash != "61ec05760582746a41298de452a66f178e560c52d232f82c286326d3699b480e" {
				t.Fatal("actual published guidance definition differs")
			}
			if _, err := os.Stat("/opt/processor-python/bin/python3"); os.IsNotExist(err) {
				t.Skip("installed protected native runtime absent; public guidance full-flow qualification pending")
			} else if err != nil {
				t.Fatal(err)
			}
			o := options{processID: pub.ProcessID, processHash: defHash, rootID: 155578, rootHash: process.Hash(g.nodes[155578].Content), domainProfile: "guidance-v2", domainSchema: domainSchemaHash(), deadline: 10 * time.Second, calls: 1}
			model := &fakeModel{}
			r := execute(context.Background(), o, process.Request{ProcessID: o.processID, Arguments: map[string]any{"question": f.Question}}, g, model, boot.LimitsConfig{})
			if r.Hold || r.NativeStatus != "completed" || !r.DomainMeasurementsAvailable || r.Domain == nil || r.Domain.SchemaVersion != 2 || r.Domain.Guidance == nil || r.Domain.Guidance.SkippedRows == nil || !reflect.DeepEqual(*r.Domain.Guidance.SkippedRows, want) || r.Domain.Guidance.Found != (mode == "found") || g.writes != 0 || model.calls != 0 {
				t.Fatal("actual public whole guidance safe ordered wire failed")
			}
			wire, err := json.Marshal(r)
			if err != nil || strings.Contains(string(wire), "PRIVATE") {
				t.Fatal("private guidance wire leak")
			}
		})
	}
}
