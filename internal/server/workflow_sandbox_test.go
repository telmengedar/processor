package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/workflowapi"
	"github.com/telmengedar/processor/internal/workflow"
)

func TestCreateLoop_PythonBlueprintWithoutSandbox_Answers422WithTheReason(t *testing.T) {
	t.Parallel()
	var python process.Python
	refused := python.Check(context.Background())
	if refused == nil {
		t.Skip("this host runs the Python sandbox")
	}
	g := &loopsGraph{workflowGraph: newWorkflowGraph()}
	reader := &workflow.Reader{Graph: g, Lister: g}
	loops := workflow.NewLoops(g, reader, loopsRoot)
	loops.Python = python
	handler := workflowapi.New(workflowToken, reader, nil, loops, nil)

	response := loopCall(handler, http.MethodPost, "/workflow/loops", workflow.NewLoop{Name: "Chat", Blueprint: &process.Blueprint{Version: 2, Name: "code", Entry: "run", Inputs: map[string]process.Declaration{"seed": {Type: "integer"}}, Outputs: map[string]process.Declaration{"value": {Type: "integer"}}, Nodes: []process.DraftNode{
		{Symbol: "run", Type: "process-step", Name: "run", Body: process.Step{Version: 2, Key: "run", Kind: "code", Input: map[string]any{"seed": map[string]any{"source": "argument", "path": "seed"}}, Exports: map[string]any{"value": map[string]any{"source": "local", "path": "result"}}}},
		{Symbol: "code", Type: "process-step-code", Name: "code", Body: "def execute(c): return {'mode':'result','value':1}"},
	}, Edges: []process.DraftEdge{{From: "code", To: "run", Role: "code"}}}})

	body := errorOf(t, response)
	if response.Code != http.StatusUnprocessableEntity || body.Error.Code != "script_sandbox_unavailable" || "script_sandbox_unavailable: "+body.Error.Message != refused.Error() {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
	if len(g.nodes) != 0 {
		t.Fatalf("%d nodes written", len(g.nodes))
	}
}
