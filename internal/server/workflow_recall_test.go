package server

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

type recallingGraph struct{ *workflowGraph }

func (recallingGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return []loop.Candidate{{ID: 91, Content: "memory-sentinel"}, {ID: 92, Content: "second-sentinel"}}, nil
}

func TestAWorkflowRunThatFailsAfterARecallReturnsAndStoresTheRecalledIDs(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	b := process.Blueprint{Name: "Recall then fail", Entry: "lookup", Inputs: map[string]process.Declaration{"text": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}, Nodes: []process.DraftNode{
		{Symbol: "recall", Type: "process-tool", Name: "recall", Body: process.Tool{Version: 1, Name: "recall", Description: "Recall memory.", Schema: process.Schema{Type: "object", AdditionalProperties: true}, Builtin: "recall"}},
		{Symbol: "lookup", Type: "process-step", Name: "lookup", Body: map[string]any{"version": 1, "key": "lookup", "kind": "action", "tool": map[string]any{"nodeRef": "recall"}, "input": map[string]any{"query": inputText()}}},
		{Symbol: "reply", Type: "process-step", Name: "reply", Body: process.Step{Version: 1, Key: "reply", Kind: "return", Output: map[string]any{"reply": map[string]any{"source": "state", "path": "lookup.absent"}}}},
	}, Edges: []process.DraftEdge{{From: "lookup", To: "reply", Default: true}}}
	p, err := process.Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	h := composed(g, workflowToken, runs, &loop.Turn{}, &process.Engine{Graph: recallingGraph{g}})

	response := post(h, "/workflow/runs", "Bearer "+workflowToken, `{"processId":`+strconv.FormatInt(p.ProcessID, 10)+`,"arguments":{"text":"q"}}`)
	waitCompleted(t, store, 1)

	body, stored := response.Body.String(), store.completions()[0].run
	record := recordOf(t, stored)
	if response.Code == http.StatusOK || record.Status != "failed" || len(record.Trace) != 2 {
		t.Fatalf("run did not fail after the recall: %d %+v", response.Code, record)
	}
	if !slices.Equal(record.Trace[0].Recalled, []int64{91, 92}) || record.Trace[1].Recalled != nil {
		t.Fatalf("stored trace = %+v", record.Trace)
	}
	if !strings.Contains(body, `"recalled":[91,92]`) {
		t.Fatalf("response omits the recalled ids: %s", body)
	}
	if strings.Contains(body+string(stored.Content), "sentinel") {
		t.Fatalf("recalled content reached the record: %s %s", body, stored.Content)
	}
}
