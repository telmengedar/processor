package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"os"
	"strings"
	"testing"
)

func TestBridgeDefinitionAndSealedSlots(t *testing.T) {
	spec := consolidationReads(7, 8)[0]
	slots := []sealedSlot{{spec: spec, result: process.GraphListResult{Nodes: []process.GraphListNode{}, Count: 0}}}
	b := bridgeBlueprint(slots, "def execute(c):\n c.clear()\n return {'mode':'result','value':{'complete':True}}")
	if err := process.Validate(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	g := &ramGraph{nodes: map[int64]loop.Anchor{}, slots: slots}
	wrong := spec.query
	wrong.Type = "fact"
	if _, err := g.ListGraph(context.Background(), spec.scope, wrong); err == nil {
		t.Fatal("wrong query accepted")
	}
	if _, err := g.ListGraph(context.Background(), spec.scope, spec.query); err != nil {
		t.Fatal("exact rejected")
	}
	if _, err := g.ListGraph(context.Background(), spec.scope, spec.query); err == nil {
		t.Fatal("slot resend accepted")
	}
	if _, err := g.Recall(context.Background(), loop.RecallRequest{}); err == nil {
		t.Fatal("recall allowed")
	}
	if _, ok := any(g).(process.GraphLister); !ok {
		t.Fatal("not native lister")
	}
	if _, ok := any(g).(process.GraphWriter); ok {
		t.Fatal("external write capability")
	}
	for _, n := range b.Nodes {
		if n.Type == "process-step" {
			step := n.Body.(process.Step)
			if step.Kind != "action" && step.Kind != "code" {
				t.Fatal("nonmechanical step")
			}
		}
		if n.Type == "process-tool" {
			if n.Body.(map[string]any)["builtin"] != "graphList" {
				t.Fatal("nonread tool")
			}
		}
	}
}

func TestInstalledLargeIssued740AndTerminalArgs(t *testing.T) {
	if _, err := os.Stat("/opt/processor-python/libraries.json"); err != nil {
		t.Skip("installed protected runtime absent; large native acceptance unverified")
	}
	spec := consolidationReads(7, 8)[4]
	nodes := make([]process.GraphListNode, 740)
	for i := range nodes {
		nodes[i] = process.GraphListNode{ID: int64(i + 1), Type: "feedback", Name: "public fixture", Content: strings.Repeat("x", 1200)}
	}
	result := process.GraphListResult{Nodes: nodes, Count: 740}
	encoded, _ := json.Marshal(result)
	if len(encoded) > 1048576 {
		t.Fatal("fixture exceeds actual native cap")
	}
	private := map[string]any{"sentinel": strings.Repeat("s", (1<<20)-15)}
	terminal := "def execute(c):\n assert c.factFeedback.value.count==740\n assert len(c.private.sentinel)==1048561\n c.clear()\n return {'mode':'result','value':{'complete':True}}\ndef traversal(c):\n assert set(c)=={'result'}\n return None\n"
	raw, err := runBridge(context.Background(), []sealedSlot{{spec, result}}, terminal, private)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "public fixture") || len(raw) > 16384 {
		t.Fatal("private checkpoint exported")
	}
	slots := make([]sealedSlot, 12)
	for i := range slots {
		copySpec := spec
		copySpec.slot = fmt.Sprintf("slot%d", i)
		slots[i] = sealedSlot{copySpec, result}
	}
	terminal = "def execute(c):\n assert len(c)==13\n for name,value in list(c.items()):\n  if name!='private':assert value['value']['count']==740\n c.clear()\n return {'mode':'result','value':{'complete':True}}\ndef traversal(c):\n assert set(c)=={'result'}\n return None\n"
	if _, err = runBridge(context.Background(), slots, terminal, private); err != nil {
		t.Fatalf("maximum registry native qualification: %v", err)
	}
}
func TestInstalledProtectedBridge(t *testing.T) {
	if _, err := os.Stat("/opt/processor-python/libraries.json"); err != nil {
		t.Skip("installed protected runtime absent")
	}
	spec := consolidationReads(7, 8)[0]
	slots := []sealedSlot{{spec: spec, result: process.GraphListResult{Nodes: []process.GraphListNode{}, Count: 0}}}
	raw, err := runBridge(context.Background(), slots, "def execute(c):\n assert c.reference.value.count==0\n assert c.private.sentinel=='public synthetic sentinel'\n c.clear()\n return {'mode':'result','value':{'complete':True}}", map[string]any{"sentinel": "public synthetic sentinel"})
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		Summary struct {
			Complete bool `json:"complete"`
		} `json:"summary"`
	}
	if json.Unmarshal(raw, &value) != nil || !value.Summary.Complete {
		t.Fatal("wrong bridge summary")
	}
}
