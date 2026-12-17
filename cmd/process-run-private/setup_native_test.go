package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

type setupImportGraph struct{ *fakeGraph }

func (g setupImportGraph) CreateProcessNode(_ context.Context, kind, name string) (int64, error) {
	id := int64(0)
	switch kind {
	case "process":
		id = 155579
	case "memory-root":
		id = 155578
	case "process-tool":
		id = 155580
	case "process-step-code":
		id = 155582
	case "process-step":
		switch name {
		case "setup":
			id = 155581
		case "setup_apply":
			id = 155583
		case "setup_done":
			id = 155584
		}
	}
	if id == 0 {
		panic("unexpected public blueprint node")
	}
	g.nodes[id] = loop.Anchor{ID: id, Type: kind, Name: name}
	return id, nil
}
func (g setupImportGraph) SetProcessContent(_ context.Context, id int64, body string) error {
	n := g.nodes[id]
	n.Content = body
	g.nodes[id] = n
	return nil
}
func (g setupImportGraph) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	return g.SetProcessContent(ctx, id, body)
}

func (g setupImportGraph) LinkProcessNodes(_ context.Context, e process.Edge) error {
	g.edges[e.Source] = append(g.edges[e.Source], e)
	g.edges[e.Target] = append(g.edges[e.Target], e)
	return nil
}
func publicSetupBlueprint(t *testing.T) process.Blueprint {
	t.Helper()
	raw, err := os.ReadFile("testdata/public-setup-blueprint.json")
	if err != nil {
		t.Fatal(err)
	}
	var b process.Blueprint
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	canonical, err := json.Marshal(b)
	if err != nil || process.Hash(string(canonical)) != "e67eebd9190780272b355fee149d96d89bf3dc32475e941cf3736b79f39e438a" {
		t.Fatal("public builder fixture hash mismatch")
	}
	return b
}
func setupGraph(t *testing.T, b process.Blueprint) (setupImportGraph, options) {
	t.Helper()
	g := setupImportGraph{&fakeGraph{nodes: map[int64]loop.Anchor{}, edges: map[int64][]process.Edge{}, status: "COMPLETED"}}
	pub, err := process.Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	return g, options{processID: pub.ProcessID, rootID: pub.Members["data_root"], processHash: process.Hash(g.nodes[pub.ProcessID].Content), rootHash: process.Hash(g.nodes[pub.Members["data_root"]].Content), domainProfile: "setup-v1", domainSchema: domainSchemaHash(), deadline: time.Second * 10, calls: 1}
}
func TestSetupNativeBrandedTerminal(t *testing.T) {
	b := publicSetupBlueprint(t)
	b.Entry = "setup_apply"
	for i := range b.Nodes {
		if b.Nodes[i].Symbol == "setup_apply" {
			body := b.Nodes[i].Body.(map[string]any)
			body["input"] = map[string]any{"plan": map[string]any{"nodes": []any{map[string]any{"ref": "reference", "type": "location-reference", "key": "Location reference", "name": "Location reference", "content": "public synthetic", "skipEmbedding": true}}}}
		}
	}
	nodes := []process.DraftNode{}
	for _, n := range b.Nodes {
		if n.Symbol != "setup" && n.Symbol != "setup_code" {
			nodes = append(nodes, n)
		}
	}
	b.Nodes = nodes
	edges := []process.DraftEdge{}
	for _, e := range b.Edges {
		if e.From != "setup" && e.From != "setup_code" && e.To != "setup" {
			edges = append(edges, e)
		}
	}
	b.Edges = edges
	g, _ := setupGraph(t, b)
	response := (&process.Engine{Graph: g}).Run(context.Background(), process.Request{ProcessID: 155579, Arguments: map[string]any{"request": map[string]any{}}})
	if response.Status != "completed" || response.Error != nil || g.writes != 1 || len(response.Output) != 1 || response.Output["receipt"] == nil {
		t.Fatal("native action/terminal fixture failed")
	}
	if _, ordinary := response.Output["receipt"].(map[string]any); ordinary {
		t.Fatal("issued native receipt unexpectedly ordinary map")
	}
	d, available, _ := projectDomain("setup-v1", response.Output)
	if available || d.State != "unavailable" {
		t.Fatal("regression did not discriminate branded receipt")
	}
}
func TestInstalledPublicSetupTerminalProjection(t *testing.T) {
	b := publicSetupBlueprint(t)
	g, o := setupGraph(t, b)
	if o.processHash != "1a985934f467b1bdeb4e6d91751f9f7781a495f94ad987ac524bc8414ca0813f" {
		t.Fatal("actual public setup definition pin differs")
	}
	if _, err := os.Stat("/opt/processor-python/bin/python3"); os.IsNotExist(err) {
		t.Skip("installed native runtime absent; full public setup qualification pending")
	} else if err != nil {
		t.Fatal(err)
	}
	model := &fakeModel{}
	r := execute(context.Background(), o, process.Request{ProcessID: o.processID, Arguments: map[string]any{"request": map[string]any{}}}, g, model, boot.LimitsConfig{})
	if r.NativeStatus != "completed" || r.Hold || r.Applies != 1 || g.writes != 1 || model.calls != 0 || !r.DomainMeasurementsAvailable || r.Domain == nil || r.Domain.State != "complete" || *r.Domain.Counters.NodesCreated != 1 {
		t.Fatal("actual public setup native terminal projection failed")
	}
}

func TestSetupTypedBoundaryProvenance(t *testing.T) {
	b := publicSetupBlueprint(t)
	graph, o := setupGraph(t, b)
	snapshot, err := process.Load(context.Background(), graph, process.Request{ProcessID: o.processID})
	if err != nil {
		t.Fatal(err)
	}
	fresh := func() (*pinnedGraph, process.Response) {
		g := &pinnedGraph{nativeGraph: graph, o: o}
		g.ApplyGraph(context.Background(), process.GraphWriteScope{Root: o.rootID}, process.GraphPlan{Nodes: []process.GraphNode{{Ref: "r"}}})
		r := process.Response{Status: "completed", Output: map[string]any{"receipt": make(chan int)}}
		for i, id := range []int64{155581, 155583, 155584} {
			trace := process.Trace{StepID: id, Key: []string{"setup", "setup_apply", "setup_done"}[i], Kind: []string{"code", "action", "return"}[i], Hash: snapshot.Hashes[id], Outcome: "completed"}
			if i == 1 {
				trace.Offered = []int64{155580}
			}
			r.Trace = append(r.Trace, trace)
		}
		return g, r
	}
	g, response := fresh()
	output, ok := setupProjection(snapshot, g, response, 0)
	if !ok {
		t.Fatal("source-bound typed receipt refused")
	}
	d, available, _ := projectDomain("setup-v1", output)
	if !available || *d.Counters.NodesCreated != 1 {
		t.Fatal("typed boundary metrics not projected")
	}
	for _, alter := range []func(*pinnedGraph, *process.Response){
		func(g *pinnedGraph, r *process.Response) { g.applyInvocations++ }, func(g *pinnedGraph, r *process.Response) { g.applies++ }, func(g *pinnedGraph, r *process.Response) { g.unknown = true }, func(g *pinnedGraph, r *process.Response) { g.drift = true }, func(g *pinnedGraph, r *process.Response) { g.setup.status = "FAILED" }, func(g *pinnedGraph, r *process.Response) { g.setup.created = -1 }, func(g *pinnedGraph, r *process.Response) { r.Trace[1].StepID = 4 }, func(g *pinnedGraph, r *process.Response) { r.Trace[1].Offered = []int64{5} }, func(g *pinnedGraph, r *process.Response) { r.Trace[2].Hash = "bad" }, func(g *pinnedGraph, r *process.Response) { r.Output["extra"] = make(chan int) }, func(g *pinnedGraph, r *process.Response) { r.Status = "failed" },
	} {
		g, response := fresh()
		alter(g, &response)
		if _, ok := setupProjection(snapshot, g, response, 0); ok {
			t.Fatal("unqualified setup metrics fabricated")
		}
	}
	g, response = fresh()
	if _, ok := setupProjection(snapshot, g, response, 1); ok {
		t.Fatal("modeled setup accepted")
	}
}
