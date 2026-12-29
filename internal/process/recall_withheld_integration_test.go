//go:build integration

package process

import (
	"context"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

type oneRowGraph struct {
	*draftGraph
	row loop.Candidate
}

func (g oneRowGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return []loop.Candidate{g.row}, nil
}

func TestV2CodeStepOnRecallStillReceivesFullRows(t *testing.T) {
	p := sandboxPython(t)
	g, publication := publishWorkflow(t, Blueprint{Version: 2, Name: "code on recall", Entry: "lookup", Inputs: map[string]Declaration{"seed": {Type: "string"}}, Outputs: map[string]Declaration{"reply": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: "tool", Type: "process-tool", Name: "lookup", Body: Tool{Version: 2, Name: "lookup", Description: "Recall fixture memory.", Builtin: "recall", Schema: Schema{Type: "object", AdditionalProperties: true}}},
		{Symbol: "lookup", Type: "process-step", Name: "lookup", Body: Step{Version: 2, Key: "lookup", Kind: "action", Input: map[string]any{"query": "q"}, Exports: map[string]any{"found": map[string]any{"source": "result", "path": "value"}}}},
		{Symbol: "code", Type: "process-step-code", Name: "code", Body: "def traversal(c):\n assert len(c.result.value[0].Content) == 186766\n return None"},
		{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"reply": "done"}}},
	}, Edges: []DraftEdge{{From: "tool", To: "lookup", Role: "tool"}, {From: "code", To: "lookup", Role: "code"}, {From: "lookup", To: "done", Default: true}}})
	engine := &Engine{Graph: oneRowGraph{g, loop.Candidate{ID: 93, Content: strings.Repeat("L", 186766)}}, Python: p, ContextBytes: 60000}
	r := engine.Run(context.Background(), Request{ProcessID: publication.ProcessID, Arguments: map[string]any{"seed": "x"}})
	if r.Status != "completed" || len(r.Trace) != 2 || len(r.Trace[0].Script) == 0 {
		t.Fatalf("code step did not complete on the recall: error=%+v trace=%+v", r.Error, r.Trace)
	}
}

func TestV2JudgementWithAFullCodeCopyIsRecordedAsStillShown(t *testing.T) {
	p := sandboxPython(t)
	g, publication := publishWorkflow(t, Blueprint{Version: 2, Name: "code copy", Entry: "lookup", Inputs: map[string]Declaration{"seed": {Type: "string"}}, Outputs: map[string]Declaration{"reply": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: "tool", Type: "process-tool", Name: "lookup", Body: Tool{Version: 2, Name: "lookup", Description: "Recall fixture memory.", Builtin: "recall", Schema: Schema{Type: "object", AdditionalProperties: true}}},
		{Symbol: "lookup", Type: "process-step", Name: "lookup", Body: Step{Version: 2, Key: "lookup", Kind: "action", Input: map[string]any{"query": "q"}, Exports: map[string]any{"found": map[string]any{"source": "result", "path": "value"}}}},
		{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Judge."},
		{Symbol: "judge", Type: "process-step", Name: "judge", Body: Step{Version: 2, Key: "judge", Kind: "judgement", Input: map[string]any{"rows": map[string]any{"source": "transport", "path": "found"}}}},
		{Symbol: "code", Type: "process-step-code", Name: "code", Body: "def execute(c):\n c.note = c.pop('rows')[0].Content\n return {'mode':'continue'}"},
		{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"reply": "done"}}},
	}, Edges: []DraftEdge{{From: "tool", To: "lookup", Role: "tool"}, {From: "prompt", To: "judge", Role: "prompt"}, {From: "code", To: "judge", Role: "code"}, {From: "lookup", To: "judge", Default: true}, {From: "judge", To: "done", Default: true}}})
	large := strings.Repeat("L", 35000)
	run := func(ceiling int) (Response, string) {
		sent := ""
		engine := &Engine{Graph: oneRowGraph{g, loop.Candidate{ID: 93, Content: large}}, Python: p, ContextBytes: ceiling, Model: completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
			sent = r.Messages[1].Content
			return completion.Result{Text: "ok"}, nil
		})}
		return engine.Run(context.Background(), Request{ProcessID: publication.ProcessID, Arguments: map[string]any{"seed": "x"}}), sent
	}
	free, _ := run(0)
	r, sent := run(60000)
	if r.Status != "completed" || !strings.Contains(sent, large) {
		t.Fatalf("the judge did not get the full copy: %+v", r.Error)
	}
	if len(r.Trace[1].Withheld) != 1 || !r.Trace[1].Withheld[0].StillShown {
		t.Fatalf("withheld = %+v", r.Trace[1].Withheld)
	}
	if r.Trace[1].InputHash != free.Trace[1].InputHash {
		t.Fatal("inputHash changed its meaning")
	}
}
