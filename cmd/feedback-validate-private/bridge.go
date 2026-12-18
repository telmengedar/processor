package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"reflect"
)

// ramGraph is a sealed native executor adapter. Publication writes affect only
// its local definition map. It has no client, model, writer or recall authority.
type ramGraph struct {
	nodes map[int64]loop.Anchor
	edges []process.Edge
	slots []sealedSlot
	next  int
}
type sealedSlot struct {
	spec   readSpec
	result process.GraphListResult
}

func (g *ramGraph) CreateProcessNode(_ context.Context, t, n string) (int64, error) {
	id := int64(len(g.nodes) + 1)
	g.nodes[id] = loop.Anchor{ID: id, Type: t, Name: n}
	return id, nil
}
func (g *ramGraph) SetProcessContent(_ context.Context, id int64, body string) error {
	n, ok := g.nodes[id]
	if !ok {
		return errors.New("definition_missing")
	}
	n.Content = body
	g.nodes[id] = n
	return nil
}
func (g *ramGraph) SetProcessTextContent(c context.Context, id int64, b string) error {
	return g.SetProcessContent(c, id, b)
}
func (g *ramGraph) LinkProcessNodes(_ context.Context, e process.Edge) error {
	g.edges = append(g.edges, e)
	return nil
}
func (g *ramGraph) Node(_ context.Context, id int64, _ loop.Filter) (loop.Anchor, bool, error) {
	n, ok := g.nodes[id]
	return n, ok, nil
}
func (g *ramGraph) FindNodes(_ context.Context, name, kind string) ([]loop.Anchor, error) {
	out := []loop.Anchor{}
	for _, n := range g.nodes {
		if n.Name == name && n.Type == kind {
			out = append(out, n)
		}
	}
	return out, nil
}
func (g *ramGraph) Links(_ context.Context, id int64) ([]process.Edge, error) {
	out := []process.Edge{}
	for _, e := range g.edges {
		if e.Source == id || e.Target == id {
			out = append(out, e)
		}
	}
	return out, nil
}
func (g *ramGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return nil, errors.New("recall_forbidden")
}
func (g *ramGraph) ListGraph(_ context.Context, s process.GraphReadScope, q process.GraphListQuery) (process.GraphListResult, error) {
	if g.next >= len(g.slots) {
		return process.GraphListResult{}, errors.New("slot_unavailable")
	}
	slot := g.slots[g.next]
	if !reflect.DeepEqual(s, slot.spec.scope) || !reflect.DeepEqual(q, slot.spec.query) {
		return process.GraphListResult{}, errors.New("slot_mismatch")
	}
	g.next++
	return slot.result, nil
}

func binding(source, path string) map[string]any {
	return map[string]any{"source": source, "path": path}
}

// bridgeBlueprint creates only graphList actions and a terminal code step.
// terminal is reviewed compiled source; it is never caller supplied text.
func bridgeBlueprint(slots []sealedSlot, terminal string) process.Blueprint {
	b := process.Blueprint{Version: 2, Name: "Private structural validation", Entry: "finish", MaxVisits: len(slots) + 1, MaxDispatches: len(slots) + 1, Inputs: map[string]process.Declaration{"private": {Type: "object"}}, Outputs: map[string]process.Declaration{"summary": {Type: "object"}}}
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "memory", Type: "memory-root", Name: "Private checkpoint memory", Body: "Private checkpoint memory"})
	carried := map[string]any{}
	for i, slot := range slots {
		symbol := fmt.Sprintf("read%d", i)
		if i == 0 {
			b.Entry = symbol
		}
		exports := map[string]any{}
		for k := range carried {
			exports[k] = binding("transport", k)
		}
		exports[slot.spec.slot] = binding("result", "")
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: symbol, Type: "process-step", Name: symbol, Body: process.Step{Version: 2, Key: symbol, Kind: "action", Input: map[string]any{"query": slot.spec.query}, Exports: exports}})
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: symbol + "tool", Type: "process-tool", Name: symbol + "tool", Body: map[string]any{"version": 2, "name": symbol, "description": "Sealed checkpoint slot", "builtin": "graphList", "schema": process.Schema{Type: "object", AdditionalProperties: true}, "graphRead": map[string]any{"root": map[string]any{"nodeRef": "memory"}, "maxNodes": slot.spec.scope.MaxNodes, "resultBytes": *slot.spec.scope.ResultBytes}}})
		b.Edges = append(b.Edges, process.DraftEdge{From: symbol + "tool", To: symbol, Role: "tool"})
		next := "finish"
		if i+1 < len(slots) {
			next = fmt.Sprintf("read%d", i+1)
		}
		b.Edges = append(b.Edges, process.DraftEdge{From: symbol, To: next, Default: true})
		carried[slot.spec.slot] = binding("transport", slot.spec.slot)
	}
	carried["private"] = binding("argument", "private")
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "finish", Type: "process-step", Name: "finish", Body: process.Step{Version: 2, Key: "finish", Kind: "code", Input: carried, Exports: map[string]any{"summary": binding("result", "")}}}, process.DraftNode{Symbol: "validator", Type: "process-step-code", Name: "validator", Body: terminal})
	b.Edges = append(b.Edges, process.DraftEdge{From: "validator", To: "finish", Role: "code"})
	return b
}
func runBridge(ctx context.Context, slots []sealedSlot, terminal string, private map[string]any) (json.RawMessage, error) {
	if len(slots) > 12 {
		return nil, errors.New("bridge_registry_bound")
	}
	total := 0
	seen := map[string]bool{}
	for _, slot := range slots {
		if slot.spec.scope.ResultBytes == nil || *slot.spec.scope.ResultBytes > 1<<20 || seen[slot.spec.slot] {
			return nil, errors.New("bridge_registry_bound")
		}
		seen[slot.spec.slot] = true
		raw, err := json.Marshal(slot.result)
		if err != nil || len(raw) > *slot.spec.scope.ResultBytes {
			return nil, errors.New("bridge_registry_bound")
		}
		total += len(raw)
	}
	if total > 12<<20 {
		return nil, errors.New("bridge_registry_bound")
	}
	// Freeze native results before execution; no result aliases may be modified
	// by the command after sealing. No graph identity/body is logged on failure.
	g := &ramGraph{nodes: map[int64]loop.Anchor{}, slots: append([]sealedSlot(nil), slots...)}
	publication, err := process.Import(ctx, g, bridgeBlueprint(slots, terminal))
	if err != nil {
		return nil, errors.New("bridge_definition")
	}
	for i := range g.slots {
		g.slots[i].spec.scope.Root = publication.Members["memory"]
	}
	engine := process.Engine{Graph: g, Python: process.Python{RequireNonDumpable: true}}
	response := engine.Run(ctx, process.Request{ProcessID: publication.ProcessID, Arguments: map[string]any{"private": private}})
	if response.Status != "completed" || response.Error != nil || g.next != len(slots) {
		return nil, errors.New("bridge_failed")
	}
	raw, err := json.Marshal(response.Output)
	if err != nil || len(raw) > 16384 {
		return nil, errors.New("bridge_output_bound")
	}
	return raw, nil
}
