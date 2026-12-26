package workflow_test

import (
	"context"
	"errors"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func hostWithoutSandbox(t *testing.T) process.Python {
	t.Helper()
	var python process.Python
	if python.Check(context.Background()) == nil {
		t.Skip("this host runs the Python sandbox")
	}
	return python
}

func requireUnavailable(t *testing.T, err error) {
	t.Helper()
	var refusal *process.Error
	if !errors.As(err, &refusal) || refusal.Code != process.SandboxUnavailable {
		t.Fatalf("%v", err)
	}
}

func TestCreate_PythonBlueprintWithoutSandbox_IsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	loops.Python = hostWithoutSandbox(t)
	b := retryBlueprint(t)
	_, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Chat", Blueprint: &b})
	requireUnavailable(t, err)
	if nodes, edges := g.snapshot(); len(nodes) != 0 || len(edges) != 0 {
		t.Fatalf("%d nodes and %d edges written", len(nodes), len(edges))
	}
}

func TestPublish_PythonBlueprintWithoutSandbox_IsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	loops.Python = hostWithoutSandbox(t)
	before, beforeEdges := g.snapshot()
	_, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: retryBlueprint(t)})
	requireUnavailable(t, err)
	if after, afterEdges := g.snapshot(); len(after) != len(before) || len(afterEdges) != len(beforeEdges) || after[created.Loop.ID] != before[created.Loop.ID] {
		t.Fatalf("%d nodes and %d edges written", len(after)-len(before), len(afterEdges)-len(beforeEdges))
	}
}

func TestCreate_AdoptedPythonProcessWithoutSandbox_IsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	existing, err := process.Import(context.Background(), g, blueprintFixture(t, "workflow-retry"))
	if err != nil {
		t.Fatal(err)
	}
	loops := newLoops(g, nil, nil)
	loops.Python = hostWithoutSandbox(t)
	before, beforeEdges := g.snapshot()
	_, err = loops.Create(context.Background(), workflow.NewLoop{Name: "Adopted", Adopt: &existing.ProcessID})
	requireUnavailable(t, err)
	if after, afterEdges := g.snapshot(); len(after) != len(before) || len(afterEdges) != len(beforeEdges) {
		t.Fatalf("%d nodes and %d edges written", len(after)-len(before), len(afterEdges)-len(beforeEdges))
	}
}

func TestCreate_BlueprintWithoutPythonOnAHostWithoutSandbox_IsPublishedAndAdoptable(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	loops.Python = hostWithoutSandbox(t)
	plain := process.Blueprint{Version: 2, Name: "plain", Entry: "done", Inputs: map[string]process.Declaration{"seed": {Type: "integer"}}, Outputs: map[string]process.Declaration{"value": {Type: "integer"}}, Nodes: []process.DraftNode{
		{Symbol: "done", Type: "process-step", Name: "done", Body: process.Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"value": 1}}},
	}}
	createLoop(t, loops, "Plain", plain)
	existing, err := process.Import(context.Background(), g, plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = loops.Create(context.Background(), workflow.NewLoop{Name: "Adopted", Adopt: &existing.ProcessID}); err != nil {
		t.Fatal(err)
	}
}
