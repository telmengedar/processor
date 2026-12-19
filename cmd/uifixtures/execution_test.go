package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/workflowapi/wire"
	"github.com/telmengedar/processor/internal/workflow"
)

func echoBlueprint() process.Blueprint {
	return process.Blueprint{Version: 2, Name: "Synthetic echo", Entry: "return_result",
		Inputs:  map[string]process.Declaration{"text": {Type: "string"}},
		Outputs: map[string]process.Declaration{"text": {Type: "string"}},
		Nodes:   []process.DraftNode{{Symbol: "return_result", Type: "process-step", Name: "Return input text", Body: process.Step{Version: 2, Key: "return_result", Kind: "return", Output: map[string]any{"text": fixtureBinding("argument", "text")}}}},
		Edges:   []process.DraftEdge{},
	}
}

func fixtureBinding(source, path string) map[string]any {
	return map[string]any{"source": source, "path": path}
}

func createSynthetic(t *testing.T, server *httptest.Server, b process.Blueprint) workflow.Published {
	t.Helper()
	body, err := json.Marshal(workflow.NewLoop{Name: b.Name, Blueprint: &b})
	if err != nil {
		t.Fatal(err)
	}
	var published workflow.Published
	if status := send(t, server, http.MethodPost, "/workflow/loops", string(body), &published); status != http.StatusCreated || published.Revision.ID <= 0 || published.Loop.Current.ID != published.Revision.ID {
		t.Fatalf("creation: status=%d publication=%+v", status, published)
	}
	return published
}

func runSynthetic(t *testing.T, server *httptest.Server, id int64, arguments map[string]any, wantStatus int) wire.RunStarted {
	t.Helper()
	body, err := json.Marshal(process.Request{ProcessID: id, Arguments: arguments})
	if err != nil {
		t.Fatal(err)
	}
	var started wire.RunStarted
	if status := send(t, server, http.MethodPost, "/workflow/runs", string(body), &started); status != wantStatus || !workflow.ValidRunID(started.RunID) {
		t.Fatalf("execution: status=%d run=%+v", status, started)
	}
	return started
}

func recordedSynthetic(t *testing.T, server *httptest.Server, started wire.RunStarted) workflow.RunRecord {
	t.Helper()
	deadline := time.Now().Add(shutdownBound)
	for {
		var record workflow.RunRecord
		status := call(t, server, "fixture", "/workflow/runs/"+started.RunID, &record)
		if status == http.StatusOK {
			if record.RunID != started.RunID || !reflect.DeepEqual(record.Process, started.Response.Process) || record.Status != started.Response.Status || !reflect.DeepEqual(record.Trace, started.Response.Trace) {
				t.Fatalf("record differs from execution: %+v vs %+v", record, started)
			}
			return record
		}
		if status != http.StatusNotFound || time.Now().After(deadline) {
			t.Fatalf("record unavailable: %d", status)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestFixtureCreatePublishRunRecordsTheExactEchoRevisionWithoutJudgements(t *testing.T) {
	t.Parallel()
	server := fixtureServer(t, options{token: "fixture"})
	published := createSynthetic(t, server, echoBlueprint())
	var revision workflow.Revision
	if status := call(t, server, "fixture", "/workflow/processes/"+strconv.FormatInt(published.Revision.ID, 10), &revision); status != http.StatusOK {
		t.Fatalf("read revision: %d", status)
	}
	started := runSynthetic(t, server, published.Revision.ID, map[string]any{"text": "A synthetic echo"}, http.StatusOK)
	response := started.Response
	if response.Status != "completed" || response.Process.ID != published.Revision.ID || response.Process.Hash != published.Revision.Hash || response.Output["text"] != "A synthetic echo" || len(response.Trace) != 1 || response.Trace[0].Kind != "return" || len(response.Trace[0].Offered) != 0 {
		t.Fatalf("echo did not use the published return-only revision: %+v", started)
	}
	record := recordedSynthetic(t, server, started)
	if !reflect.DeepEqual(record.Output, map[string]any{"text": "A synthetic echo"}) || record.Via != workflow.ViaWorkflow {
		t.Fatalf("record: %+v", record)
	}
}

func TestFixtureEditedConnectedRAMReadAndReturnRunTheSavedRevision(t *testing.T) {
	t.Parallel()
	server := fixtureServer(t, options{token: "fixture"})
	published := createSynthetic(t, server, echoBlueprint())
	b := echoBlueprint()
	b.Entry = "read_note"
	b.Nodes[0].Body = process.Step{Version: 2, Key: "return_result", Kind: "return", Output: map[string]any{"text": fixtureBinding("transport", "text")}}
	b.Nodes = append(b.Nodes,
		process.DraftNode{Symbol: "note", Type: "fixture-note", Name: "Synthetic note", Body: "Saved RAM note"},
		process.DraftNode{Symbol: "read_tool", Type: "process-tool", Name: "Read note", Body: process.Tool{Version: 2, Name: "read_note", Description: "Read synthetic RAM data.", Builtin: "read_node", Schema: process.Schema{Type: "object", Properties: map[string]process.Schema{"id": {Type: "integer"}}, Required: []string{"id"}}}},
		process.DraftNode{Symbol: "read_note", Type: "process-step", Name: "Read note", Body: process.Step{Version: 2, Key: "read_note", Kind: "action", Input: map[string]any{"id": map[string]any{"nodeRef": "note"}}, Exports: map[string]any{"text": fixtureBinding("result", "value.content")}}},
	)
	b.Edges = []process.DraftEdge{{From: "read_tool", To: "read_note", Role: "tool"}, {From: "read_note", To: "return_result", Default: true}}
	body, err := json.Marshal(workflow.NewRevision{BaseRevision: published.Revision.ID, Blueprint: b})
	if err != nil {
		t.Fatal(err)
	}
	var edited workflow.Published
	if status := send(t, server, http.MethodPost, "/workflow/loops/"+strconv.FormatInt(published.Loop.ID, 10)+"/revisions", string(body), &edited); status != http.StatusCreated || edited.Revision.ID == published.Revision.ID {
		t.Fatalf("publish edit: %d %+v", status, edited)
	}
	started := runSynthetic(t, server, edited.Revision.ID, map[string]any{"text": "unused synthetic text"}, http.StatusOK)
	r := started.Response
	if r.Process.Hash != edited.Revision.Hash || r.Output["text"] != "Saved RAM note" || len(r.Trace) != 2 || r.Trace[0].Kind != "action" || r.Trace[0].Edge == nil || r.Trace[1].Kind != "return" {
		t.Fatalf("connected execution: %+v", r)
	}
	recordedSynthetic(t, server, started)
}

func TestFixtureKnownFailedExecutionHasRunIdentityAndRecordedError(t *testing.T) {
	t.Parallel()
	server := fixtureServer(t, options{token: "fixture"})
	b := echoBlueprint()
	b.Nodes[0].Body = process.Step{Version: 2, Key: "return_result", Kind: "return", Output: map[string]any{"text": 42}}
	published := createSynthetic(t, server, b)
	started := runSynthetic(t, server, published.Revision.ID, map[string]any{"text": "synthetic failure"}, http.StatusUnprocessableEntity)
	if started.Response.Status != "failed" || started.Response.Error == nil || started.Response.Error.Code != "invalid_output" || started.Response.Process.ID != published.Revision.ID || len(started.Response.Trace) != 1 {
		t.Fatalf("failed execution: %+v", started)
	}
	record := recordedSynthetic(t, server, started)
	if record.Error == nil || record.Error.Code != "invalid_output" {
		t.Fatalf("failed record: %+v", record)
	}
}

func TestFixtureCompletionIsDeterministicAndHonorsCancellation(t *testing.T) {
	t.Parallel()
	model := fixtureCompletion{}
	for _, text := range []string{"synthetic one", "synthetic two"} {
		result, err := model.Complete(context.Background(), completion.Request{Messages: []completion.Message{{Role: "user", Content: text}}})
		if err != nil || result.Text != "Synthetic fixture reply" || len(result.Calls) != 0 {
			t.Fatalf("completion: %+v %v", result, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := model.Complete(ctx, completion.Request{}); err != context.Canceled {
		t.Fatalf("cancel: %v", err)
	}
}

func TestFixtureExecutionGraphRefusesScriptMembersAtReadBoundary(t *testing.T) {
	t.Parallel()
	g := newMemGraph()
	for _, node := range []process.DraftNode{
		{Type: "process-step-code", Body: "def execute(context): return None"},
		{Type: "process-tool", Body: process.Tool{Version: 1, Python: "pass"}},
		{Type: "process-tool", Body: map[string]any{"Python": "pass"}},
		{Type: "process-tool", Body: "malformed"},
	} {
		id, _ := g.CreateProcessNode(context.Background(), node.Type, "Synthetic refusal")
		body, _ := json.Marshal(node.Body)
		if text, ok := node.Body.(string); ok {
			body = []byte(text)
		}
		_ = g.SetProcessContent(context.Background(), id, string(body))
		raw, found, err := g.Node(context.Background(), id, nil)
		if err != nil || !found || raw.Type != node.Type {
			t.Fatalf("missing refusal scenario: %+v %v", raw, err)
		}
		if _, found, err := (executionGraph{Graph: g}).Node(context.Background(), id, nil); found || err == nil || !strings.Contains(err.Error(), "script execution is disabled") {
			t.Fatalf("unsafe member was not refused: found=%v err=%v", found, err)
		}
	}
}

func TestFixtureContextShutdownDrainsAndClosesItsLiveRecorder(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handler, err := newHandler(ctx, options{token: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer handler.close()
	before := handler.runs.Stats()
	if before.Enqueued != 29 || before.Written != 29 {
		t.Fatalf("seed stats: %+v", before)
	}
	id := workflow.NewRunID()
	handler.runs.Record(workflow.Finished{RunID: id, Response: process.Response{Status: "completed", Trace: []process.Trace{}}})
	cancel()
	handler.close()
	after := handler.runs.Stats()
	if after.Enqueued != 30 || after.Written != 30 || after.DroppedShutdown != 0 {
		t.Fatalf("drain: %+v", after)
	}
	handler.runs.Record(workflow.Finished{RunID: workflow.NewRunID()})
	if handler.runs.Stats().DroppedShutdown != 1 {
		t.Fatal("recorder accepted a run after shutdown")
	}
}

func TestFixtureRunWithoutRecorderRemainsUnavailable(t *testing.T) {
	t.Parallel()
	server := fixtureServer(t, options{token: "fixture", noRuns: true})
	var refused failure
	if status := send(t, server, http.MethodPost, "/workflow/runs", `{"processId":1,"arguments":{}}`, &refused); status != http.StatusServiceUnavailable || refused.Error.Code != "runs_unavailable" {
		t.Fatalf("no recorder: %d %+v", status, refused)
	}
}

func TestFixtureJudgementUsesInProcessCompletionAndRecordsNativeTrace(t *testing.T) {
	t.Parallel()
	server := fixtureServer(t, options{token: "fixture"})
	b := echoBlueprint()
	b.Entry = "compose"
	b.Nodes[0].Body = process.Step{Version: 2, Key: "return_result", Kind: "return", Output: map[string]any{"text": fixtureBinding("transport", "text")}}
	b.Nodes = append(b.Nodes,
		process.DraftNode{Symbol: "compose_prompt", Type: "process-prompt-template", Name: "Synthetic prompt", Body: "Reply to {{context.text}}"},
		process.DraftNode{Symbol: "compose", Type: "process-step", Name: "Compose", Body: process.Step{Version: 2, Key: "compose", Kind: "judgement", Context: []process.ContextItem{{Key: "text", Value: fixtureBinding("argument", "text"), Required: true}}, Exports: map[string]any{"text": fixtureBinding("result", "reply")}}},
	)
	b.Edges = []process.DraftEdge{{From: "compose_prompt", To: "compose", Role: "prompt"}, {From: "compose", To: "return_result", Default: true}}
	published := createSynthetic(t, server, b)
	started := runSynthetic(t, server, published.Revision.ID, map[string]any{"text": "A synthetic request"}, http.StatusOK)
	r := started.Response
	if r.Output["text"] != "Synthetic fixture reply" || len(r.Trace) != 2 || r.Trace[0].Kind != "judgement" || r.Trace[0].TemplateHash == "" || len(r.Trace[0].Context) != 1 || !r.Trace[0].Context[0].Included || r.Trace[1].Kind != "return" {
		t.Fatalf("fake completion did not traverse native judgement: %+v", r)
	}
	recordedSynthetic(t, server, started)
}

func TestFixtureRefusalStopsNativeLoadWithoutExecutingAnyMember(t *testing.T) {
	t.Parallel()
	for _, b := range []process.Blueprint{seededBlueprint(t, "python"), seededBlueprint(t, "workflow-retry")} {
		g := newMemGraph()
		published, err := process.Import(context.Background(), g, b)
		if err != nil {
			t.Fatal(err)
		}
		request := process.Request{ProcessID: published.ProcessID, Arguments: map[string]any{}}
		if _, err := process.Load(context.Background(), g, request); err != nil {
			t.Fatalf("unsafe scenario was not loadable before fixture boundary: %v", err)
		}
		if _, err := process.Load(context.Background(), executionGraph{Graph: g}, request); err == nil {
			t.Fatal("fixture execution graph loaded a script-bearing process")
		}
	}
}

func TestFixtureUnauthorizedRunNeverEnqueuesAnExecution(t *testing.T) {
	t.Parallel()
	handler, err := newHandler(context.Background(), options{token: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer handler.close()
	before := handler.runs.Stats()
	request := httptest.NewRequest(http.MethodPost, "/workflow/runs", strings.NewReader(`{"processId":1,"arguments":{}}`))
	request.Header.Set("Authorization", "Bearer other")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || handler.runs.Stats() != before {
		t.Fatalf("unauthorized run: %d stats=%+v before=%+v", response.Code, handler.runs.Stats(), before)
	}
}

func TestFixtureHandlerRefusesScriptsBeforeACancelledRunCanExecute(t *testing.T) {
	t.Parallel()
	for _, blueprint := range []process.Blueprint{seededBlueprint(t, "python"), seededBlueprint(t, "workflow-retry")} {
		t.Run(blueprint.Name, func(t *testing.T) {
			arguments := map[string]any{"text": "Synthetic cancellation"}
			if blueprint.Version == 2 {
				arguments = map[string]any{"failures": 0}
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			raw := newMemGraph()
			publication, err := process.Import(context.Background(), raw, blueprint)
			if err != nil {
				t.Fatal(err)
			}
			control := (&process.Engine{Graph: raw, Model: fixtureCompletion{}}).Run(ctx, process.Request{ProcessID: publication.ProcessID, Arguments: arguments})
			if control.Error == nil || control.Error.Code != "process_cancelled" || control.Process.ID != publication.ProcessID || len(control.Trace) != 0 {
				t.Fatalf("independent cancellation did not stop the raw-graph control before execution: %+v", control)
			}
			handler, err := newHandler(context.Background(), options{token: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			defer handler.close()
			payload, err := json.Marshal(process.Request{Process: blueprint.Name, Arguments: arguments})
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, "/workflow/runs", strings.NewReader(string(payload))).WithContext(ctx)
			request.Header.Set("Authorization", "Bearer fixture")
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			var started wire.RunStarted
			if err := json.Unmarshal(response.Body.Bytes(), &started); err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusBadGateway || !workflow.ValidRunID(started.RunID) || started.Response.Error == nil || started.Response.Error.Code != "graph_unavailable" || started.Response.Error.Message != "member read failed" || len(started.Response.Trace) != 0 {
				t.Fatalf("handler did not refuse script members during native Load: status=%d run=%+v", response.Code, started)
			}
			handler.close()
			record, err := handler.runs.Get(context.Background(), started.RunID)
			if err != nil || record.Error == nil || record.Error.Code != "graph_unavailable" || len(record.Trace) != 0 {
				t.Fatalf("recorded script refusal: record=%+v error=%v", record, err)
			}
		})
	}
}
