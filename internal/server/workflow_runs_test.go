package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

type completedRun struct {
	id  int64
	run workflow.RunWrite
}

type runStore struct {
	mu        sync.Mutex
	writes    []workflow.RunWrite
	completed []completedRun
	queries   []workflow.RunQuery
	fail      error
	linkFail  error
	gate      chan struct{}
	started   chan struct{}
	page      workflow.RunPage
	listErr   error
}

func (s *runStore) WriteProcessRun(ctx context.Context, run workflow.RunWrite) (int64, error) {
	if s.started != nil {
		select {
		case s.started <- struct{}{}:
		default:
		}
	}
	if s.gate != nil {
		select {
		case <-s.gate:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	if s.fail != nil {
		return 0, s.fail
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes = append(s.writes, run)
	id := int64(len(s.writes))
	if run.Process > 0 {
		return id, s.linkFail
	}
	return id, nil
}

func (s *runStore) CompleteProcessRun(_ context.Context, id int64, run workflow.RunWrite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.completed = append(s.completed, completedRun{id, run})
	return nil
}

func (s *runStore) completions() []completedRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.completed)
}

func (s *runStore) ListProcessRuns(_ context.Context, query workflow.RunQuery) (workflow.RunPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queries = append(s.queries, query)
	return s.page, s.listErr
}

func (s *runStore) written() []workflow.RunWrite {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.writes)
}

func (s *runStore) lastQuery() workflow.RunQuery {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queries[len(s.queries)-1]
}

func waitWritten(t *testing.T, s *runStore, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(s.written()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("recorder wrote %d records, want %d", len(s.written()), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitCompleted(t *testing.T, s *runStore, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(s.completions()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("recorder completed %d records, want %d", len(s.completions()), n)
		}
		time.Sleep(time.Millisecond)
	}
}

type namedGraph struct {
	*workflowGraph
	found int64
}

func (g namedGraph) FindNodes(context.Context, string, string) ([]loop.Anchor, error) {
	return []loop.Anchor{g.nodes[g.found]}, nil
}

func selectTool() process.DraftNode {
	return process.DraftNode{Symbol: "select", Type: "process-tool", Name: "select", Body: process.Tool{Version: 1, Name: "select", Description: "Select data.", Schema: process.Schema{Type: "object", AdditionalProperties: true}, Builtin: "select"}}
}

func selectStep(key string, text any) process.DraftNode {
	return process.DraftNode{Symbol: key, Type: "process-step", Name: key, Body: map[string]any{"version": 1, "key": key, "kind": "action", "tool": map[string]any{"nodeRef": "select"}, "input": map[string]any{"text": text}}}
}

func inputText() map[string]any { return map[string]any{"source": "input", "path": "text"} }

func echoProcess(t *testing.T, g *workflowGraph) int64 {
	t.Helper()
	b := process.Blueprint{Name: "Echo", Entry: "load", Inputs: map[string]process.Declaration{"text": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}, Nodes: []process.DraftNode{
		selectTool(), selectStep("load", inputText()),
		{Symbol: "reply", Type: "process-step", Name: "reply", Body: process.Step{Version: 1, Key: "reply", Kind: "return", Output: map[string]any{"reply": map[string]any{"source": "state", "path": "load.text"}}}},
	}, Edges: []process.DraftEdge{{From: "load", To: "reply", Default: true}}}
	p, err := process.Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	return p.ProcessID
}

func spinProcess(t *testing.T, g *workflowGraph) int64 {
	t.Helper()
	b := process.Blueprint{Name: "Spin", Entry: "a", Inputs: map[string]process.Declaration{"text": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}, Nodes: []process.DraftNode{
		selectTool(), selectStep("a", inputText()), selectStep("b", inputText()), selectStep("c", inputText()),
		{Symbol: "reply", Type: "process-step", Name: "reply", Body: process.Step{Version: 1, Key: "reply", Kind: "return", Output: map[string]any{"reply": map[string]any{"source": "state", "path": "a.text"}}}},
	}, Edges: []process.DraftEdge{{From: "a", To: "b", Default: true}, {From: "b", To: "c", Default: true}, {From: "c", To: "a", Default: true}, {From: "b", To: "reply", When: &process.Predicate{Path: "text", Equals: "never"}}}}
	p, err := process.Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	return p.ProcessID
}

func runsHandler(g *workflowGraph, runs *workflow.Runs) http.Handler {
	return composed(g, workflowToken, runs, &loop.Turn{}, &process.Engine{Graph: g})
}

var elapsedField = regexp.MustCompile(`"elapsedMs":\d+`)

func normalised(s string) string { return elapsedField.ReplaceAllString(s, `"elapsedMs":0`) }

func post(h http.Handler, path, token, body string) *httptest.ResponseRecorder {
	return workflowGet(h, "POST", path, token, body)
}

func TestProcessRunsAnswersTheSameBytesWhetherOrNotRunsAreRecorded(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	echo, spin := strconv.FormatInt(echoProcess(t, g), 10), strconv.FormatInt(spinProcess(t, g), 10)
	cases := []struct {
		name, body string
		code       int
		wantStatus string
	}{
		{"completed", `{"processId":` + echo + `,"arguments":{"text":"hello"}}`, http.StatusOK, "completed"},
		{"visit limit", `{"processId":` + spin + `,"arguments":{"text":"x"}}`, http.StatusUnprocessableEntity, "failed"},
		{"unknown process", `{"processId":424242,"arguments":{}}`, http.StatusBadRequest, "failed"},
		{"invalid arguments", `{"processId":` + echo + `,"arguments":{"text":5}}`, http.StatusBadRequest, "failed"},
		{"invalid request", `{"processId":` + echo + `}`, http.StatusBadRequest, ""},
	}
	fullStore := &runStore{}
	failingStore := &runStore{fail: errors.New("graph down")}
	stuck := &runStore{gate: make(chan struct{})}
	stores := map[string]*runStore{"recording": fullStore, "failing graph": failingStore, "stuck graph": stuck}
	handlers := map[string]http.Handler{"off": runsHandler(g, nil)}
	for name, store := range stores {
		runs := workflow.NewRuns(store, 77, nil)
		t.Cleanup(func() { runs.Close(context.Background()) })
		handlers[name] = runsHandler(g, runs)
	}
	t.Cleanup(func() { close(stuck.gate) })
	for _, c := range cases {
		want := post(handlers["off"], "/process-runs", "", c.body)
		var wire process.Response
		if c.wantStatus != "" && (want.Code != c.code || json.Unmarshal(want.Body.Bytes(), &wire) != nil || wire.Status != c.wantStatus) {
			t.Fatalf("%s: scenario broken, status %d body %s", c.name, want.Code, want.Body.String())
		}
		if want.Code != c.code {
			t.Fatalf("%s: scenario broken, status %d", c.name, want.Code)
		}
		for name, h := range handlers {
			got := post(h, "/process-runs", "", c.body)
			if got.Code != want.Code || normalised(got.Body.String()) != normalised(want.Body.String()) || got.Header().Get("Content-Type") != want.Header().Get("Content-Type") {
				t.Errorf("%s with recording %s differs: %d %s vs %d %s", c.name, name, got.Code, got.Body.String(), want.Code, want.Body.String())
			}
		}
	}
	waitWritten(t, fullStore, 4)
	if got := len(fullStore.written()); got != 4 {
		t.Fatalf("records written = %d, want the four runs that started and none for the rejected request", got)
	}
}

func TestAFullQueueDropsRecordsWithoutDelayingOrChangingARun(t *testing.T) {
	g := newWorkflowGraph()
	echo := strconv.FormatInt(echoProcess(t, g), 10)
	store := &runStore{gate: make(chan struct{}), started: make(chan struct{}, 1)}
	runs := workflow.NewRuns(store, 77, nil)
	h := runsHandler(g, runs)
	body := `{"processId":` + echo + `,"arguments":{"text":"hello"}}`
	want := post(runsHandler(g, nil), "/process-runs", "", body)
	post(h, "/process-runs", "", body)
	<-store.started
	const sent = 200
	begun := time.Now()
	for i := 0; i < sent; i++ {
		got := post(h, "/process-runs", "", body)
		if got.Code != want.Code || normalised(got.Body.String()) != normalised(want.Body.String()) {
			t.Fatalf("run %d changed while the writer was stuck: %d %s", i, got.Code, got.Body.String())
		}
	}
	if elapsed := time.Since(begun); elapsed > 20*time.Second {
		t.Fatalf("%d runs took %v with a stuck writer", sent, elapsed)
	}
	stats := runs.Stats()
	if stats.DroppedQueue == 0 || stats.Enqueued+stats.DroppedQueue != sent+1 || stats.Written != 0 {
		t.Fatalf("scenario broken: the queue never filled: %+v", stats)
	}
	close(store.gate)
	runs.Close(context.Background())
	if after := runs.Stats(); after.Written != after.Enqueued || after.Failed != 0 {
		t.Fatalf("a drained close left records unwritten: %+v", after)
	}
}

func TestAGraphFailureIsCountedAndNeverRetried(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	echo := strconv.FormatInt(echoProcess(t, g), 10)
	store := &runStore{fail: errors.New("graph down")}
	runs := workflow.NewRuns(store, 77, nil)
	h := runsHandler(g, runs)
	for i := 0; i < 3; i++ {
		if got := post(h, "/process-runs", "", `{"processId":`+echo+`,"arguments":{"text":"hello"}}`); got.Code != http.StatusOK {
			t.Fatalf("run %d: %d", i, got.Code)
		}
	}
	runs.Close(context.Background())
	if stats := runs.Stats(); stats.Failed != 3 || stats.Written != 0 || stats.Enqueued != 3 {
		t.Fatalf("stats %+v", stats)
	}
}

func TestClosingStopsWritingAfterTheDrainBoundAndDropsWhatIsLeft(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	echo := strconv.FormatInt(echoProcess(t, g), 10)
	store := &runStore{gate: make(chan struct{}), started: make(chan struct{}, 1)}
	runs := workflow.NewRuns(store, 77, nil)
	h := runsHandler(g, runs)
	body := `{"processId":` + echo + `,"arguments":{"text":"hello"}}`
	for i := 0; i < 3; i++ {
		post(h, "/process-runs", "", body)
	}
	<-store.started
	expired, cancel := context.WithCancel(context.Background())
	cancel()
	runs.Close(expired)
	stats := runs.Stats()
	if stats.Written != 0 || stats.Failed != 1 || stats.DroppedShutdown != 2 {
		t.Fatalf("one write cancelled and two queued dropped expected, got %+v", stats)
	}
	if got := post(h, "/process-runs", "", body); got.Code != http.StatusOK {
		t.Fatalf("a run after close failed: %d", got.Code)
	}
	if runs.Stats().DroppedShutdown != 3 {
		t.Fatalf("a run after close was not counted as dropped: %+v", runs.Stats())
	}
}

func recordOf(t *testing.T, w workflow.RunWrite) workflow.RunRecord {
	t.Helper()
	var record workflow.RunRecord
	if err := json.Unmarshal(w.Content, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestARecordCarriesTheIdentityHashTraceArgumentsAndLinksToTheRevisionThatRan(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	id := echoProcess(t, g)
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	h := runsHandler(g, runs)
	reply := post(h, "/process-runs", "", `{"processId":`+strconv.FormatInt(id, 10)+`,"arguments":{"text":"hello"}}`)
	var response process.Response
	if json.Unmarshal(reply.Body.Bytes(), &response) != nil || response.Status != "completed" || len(response.Trace) == 0 {
		t.Fatalf("scenario broken: %d %s", reply.Code, reply.Body.String())
	}
	waitWritten(t, store, 1)
	write := store.written()[0]
	record := recordOf(t, write)
	if write.Root != 77 || write.Process != id || write.Name != "run-"+record.RunID || write.Status != "completed" {
		t.Fatalf("write %+v", write)
	}
	if want := process.Hash(g.nodes[id].Content); record.Process.Hash != want || record.Process != response.Process {
		t.Fatalf("record is tied to %+v, the revision that ran is %+v with content hash %s", record.Process, response.Process, want)
	}
	if record.Via != workflow.ViaProcessRuns || record.Status != "completed" || record.Error != nil || len(record.Trace) != len(response.Trace) || record.Trace[0].StepID != response.Trace[0].StepID || record.Trace[0].Hash != response.Trace[0].Hash {
		t.Fatalf("record %+v", record)
	}
	if args, _ := record.Arguments.(map[string]any); args["text"] != "hello" || record.ArgumentsTruncated {
		t.Fatalf("arguments %+v", record.Arguments)
	}
	if out, _ := record.Output.(map[string]any); out["reply"] != "hello" || record.OutputTruncated {
		t.Fatalf("output %+v", record.Output)
	}
}

func TestARunThatNeverLoadedIsRecordedWithoutAProcessLink(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	if got := post(runsHandler(g, runs), "/process-runs", "", `{"processId":424242,"arguments":{}}`); got.Code != http.StatusBadRequest {
		t.Fatalf("scenario broken: %d", got.Code)
	}
	waitWritten(t, store, 1)
	write := store.written()[0]
	if record := recordOf(t, write); write.Process != 0 || record.Status != "failed" || record.Error == nil || record.Error.Code != "invalid_definition" || write.Status != "failed" {
		t.Fatalf("write %+v record %+v", write, record)
	}
}

func TestLongArgumentsAndOutputAreStoredTruncatedWithAFlag(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	id := echoProcess(t, g)
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	long := strings.Repeat("é", workflow.RunBoundBytes)
	body := `{"processId":` + strconv.FormatInt(id, 10) + `,"arguments":{"text":"` + long + `"}}`
	if got := post(runsHandler(g, runs), "/process-runs", "", body); got.Code != http.StatusOK {
		t.Fatalf("scenario broken: %d %s", got.Code, got.Body.String())
	}
	waitWritten(t, store, 1)
	record := recordOf(t, store.written()[0])
	args, argsText := record.Arguments.(string)
	out, outText := record.Output.(string)
	if !record.ArgumentsTruncated || !record.OutputTruncated || !argsText || !outText || len(args) > workflow.RunBoundBytes || len(out) > workflow.RunBoundBytes || len(args) < workflow.RunBoundBytes-3 || strings.ContainsRune(args, '\ufffd') {
		t.Fatalf("arguments truncated=%v len=%d output truncated=%v len=%d", record.ArgumentsTruncated, len(args), record.OutputTruncated, len(out))
	}
}

func TestALegacyRunLeavesNoRunRecord(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	turn := newTestTurn(stubGraph{anchor: loop.Anchor{ID: 42, Type: "documentation", Name: "Subject", Substance: "anchor body"}, found: true})
	h := composed(g, workflowToken, runs, turn, &process.Engine{Graph: g})
	if got := post(h, "/runs", "", `{"input":"hello","subject":42}`); got.Code != http.StatusOK {
		t.Fatalf("scenario broken: /runs answered %d %s", got.Code, got.Body.String())
	}
	runs.Close(context.Background())
	if stats := runs.Stats(); stats.Enqueued != 0 || len(store.written()) != 0 {
		t.Fatalf("recorded %+v", stats)
	}
}

func TestWorkflowRunStartReturnsTheProcessRunsResponseAndARunIDThatResolves(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	id := strconv.FormatInt(echoProcess(t, g), 10)
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	h := runsHandler(g, runs)
	bearer := "Bearer " + workflowToken
	for _, c := range []struct {
		body string
		code int
	}{{`{"processId":` + id + `,"arguments":{"text":"hello"}}`, http.StatusOK}, {`{"processId":424242,"arguments":{}}`, http.StatusBadRequest}} {
		plain := post(h, "/process-runs", "", c.body)
		started := post(h, "/workflow/runs", bearer, c.body)
		var wire struct {
			RunID    string          `json:"runId"`
			Response json.RawMessage `json:"response"`
		}
		if started.Code != c.code || plain.Code != c.code || json.Unmarshal(started.Body.Bytes(), &wire) != nil || !workflow.ValidRunID(wire.RunID) {
			t.Fatalf("%s: %d %s", c.body, started.Code, started.Body.String())
		}
		if normalised(string(wire.Response))+"\n" != normalised(plain.Body.String()) {
			t.Errorf("response differs from /process-runs: %s vs %s", wire.Response, plain.Body.String())
		}
		waitWritten(t, store, 2)
		var names []string
		for _, w := range store.written() {
			names = append(names, w.Name)
		}
		if !slices.ContainsFunc(names, func(name string) bool { return name == "run-"+wire.RunID }) {
			t.Errorf("run %s was not recorded under its id: %v", wire.RunID, names)
		}
		store.mu.Lock()
		store.writes = nil
		store.mu.Unlock()
	}
	for _, c := range []struct{ body string }{{`{"processId":1}`}, {`not JSON`}, {`{"processId":1,"arguments":{},"extra":1}`}} {
		if got := post(h, "/workflow/runs", bearer, c.body); got.Code != http.StatusBadRequest || errorCode(t, got) != codeInvalidRequest {
			t.Errorf("%s: %d %s", c.body, got.Code, got.Body.String())
		}
	}
}

func TestAWorkflowRunReadsNothingOfItsProcessUntilItsStartIsWritten(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	id := echoProcess(t, g)
	store := &runStore{gate: make(chan struct{}), started: make(chan struct{}, 1)}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	h := runsHandler(g, runs)
	calls := g.calls
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- post(h, "/workflow/runs", "Bearer "+workflowToken, `{"processId":`+strconv.FormatInt(id, 10)+`,"arguments":{"text":"hello"}}`)
	}()
	select {
	case <-store.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the start was never written")
	}
	time.Sleep(50 * time.Millisecond)
	if g.calls != calls || len(answered) != 0 {
		t.Fatalf("the run went ahead of its start record: %d graph reads", g.calls-calls)
	}
	close(store.gate)
	if got := <-answered; got.Code != http.StatusOK || g.calls == calls {
		t.Fatalf("%d %s", got.Code, got.Body.String())
	}
}

func TestAWorkflowRunIsRefusedAndNeverRunsWhenItsStartCannotBeWritten(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	id := echoProcess(t, g)
	store := &runStore{fail: errors.New("graph down")}
	runs := workflow.NewRuns(store, 77, nil)
	h := runsHandler(g, runs)
	calls := g.calls
	got := post(h, "/workflow/runs", "Bearer "+workflowToken, `{"processId":`+strconv.FormatInt(id, 10)+`,"arguments":{"text":"hello"}}`)
	if got.Code != http.StatusBadGateway || errorCode(t, got) != codeGraphUnavailable || !strings.Contains(got.Body.String(), "not started") {
		t.Fatalf("%d %s", got.Code, got.Body.String())
	}
	runs.Close(context.Background())
	if g.calls != calls || runs.Stats() != (workflow.RunStats{}) {
		t.Fatalf("a refused run left %d graph reads and %+v", g.calls-calls, runs.Stats())
	}
}

func TestAWorkflowRunCompletesTheRecordItStartedWithAndLinksItOnlyOnce(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	id := echoProcess(t, g)
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	h := runsHandler(g, runs)
	got := post(h, "/workflow/runs", "Bearer "+workflowToken, `{"processId":`+strconv.FormatInt(id, 10)+`,"arguments":{"text":"hello"}}`)
	runs.Close(context.Background())
	writes, completions := store.written(), store.completions()
	if got.Code != http.StatusOK || len(writes) != 1 || len(completions) != 1 {
		t.Fatalf("%d, %d records and %d completions", got.Code, len(writes), len(completions))
	}
	start, end := recordOf(t, writes[0]), completions[0]
	if writes[0].Status != workflow.StatusRunning || writes[0].Process != id || !writes[0].LinkRequired || writes[0].Root != 77 || start.Status != workflow.StatusRunning || start.Output != nil || len(start.Trace) != 0 {
		t.Fatalf("start %+v %+v", writes[0], start)
	}
	record := recordOf(t, end.run)
	if end.id != 1 || end.run.Status != "completed" || end.run.Process != 0 || end.run.Name != writes[0].Name {
		t.Fatalf("completion %+v", end)
	}
	if out, _ := record.Output.(map[string]any); record.RunID != start.RunID || record.StartedAt != start.StartedAt || record.Process.ID != id || record.Process.Hash == "" || out["reply"] != "hello" || len(record.Trace) == 0 {
		t.Fatalf("record %+v", record)
	}
}

func TestAWorkflowRunOfAMissingProcessIsAnsweredByTheEngineAndItsRecordIsCompleted(t *testing.T) {
	t.Parallel()
	store := &runStore{linkFail: errors.New("no such node")}
	runs := workflow.NewRuns(store, 77, nil)
	h := runsHandler(newWorkflowGraph(), runs)
	got := post(h, "/workflow/runs", "Bearer "+workflowToken, `{"processId":424242,"arguments":{}}`)
	runs.Close(context.Background())
	completions := store.completions()
	if got.Code != http.StatusBadRequest || len(store.written()) != 1 || len(completions) != 1 {
		t.Fatalf("%d %s with %d completions", got.Code, got.Body.String(), len(completions))
	}
	if end := completions[0].run; end.Status != "failed" || end.Process != 0 {
		t.Fatalf("completion %+v", end)
	}
}

type pacedGraph struct {
	*workflowGraph
	beforeRead func()
}

func (g pacedGraph) Node(ctx context.Context, id int64, filter loop.Filter) (loop.Anchor, bool, error) {
	g.beforeRead()
	return g.workflowGraph.Node(ctx, id, filter)
}

func TestAWorkflowRunRecordsTheTimeItRanAndNotTheTimeItsStartTookToWrite(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	id := echoProcess(t, g)
	store := &runStore{gate: make(chan struct{}), started: make(chan struct{}, 1)}
	runs := workflow.NewRuns(store, 77, nil)
	slow := pacedGraph{g, func() { time.Sleep(10 * time.Millisecond) }}
	h := composed(g, workflowToken, runs, &loop.Turn{}, &process.Engine{Graph: slow})
	go func() {
		<-store.started
		time.Sleep(500 * time.Millisecond)
		close(store.gate)
	}()
	got := post(h, "/workflow/runs", "Bearer "+workflowToken, `{"processId":`+strconv.FormatInt(id, 10)+`,"arguments":{"text":"hello"}}`)
	runs.Close(context.Background())
	completions := store.completions()
	if got.Code != http.StatusOK || len(completions) != 1 {
		t.Fatalf("%d %s with %d completions", got.Code, got.Body.String(), len(completions))
	}
	if elapsed := recordOf(t, completions[0].run).ElapsedMS; elapsed < 10 || elapsed >= 500 {
		t.Fatalf("elapsed %d ms", elapsed)
	}
}

func TestAWorkflowRunThatPanicsStopsReadingAsRunning(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	id := echoProcess(t, g)
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	broken := pacedGraph{g, func() { panic("boom") }}
	h := composed(g, workflowToken, runs, &loop.Turn{}, &process.Engine{Graph: broken})
	panicked := func() (value any) {
		defer func() { value = recover() }()
		post(h, "/workflow/runs", "Bearer "+workflowToken, `{"processId":`+strconv.FormatInt(id, 10)+`,"arguments":{"text":"hello"}}`)
		return nil
	}()
	writes := store.written()
	if panicked == nil || len(writes) != 1 {
		t.Fatalf("scenario broken: panic %v with %d records", panicked, len(writes))
	}
	store.page = workflow.RunPage{Rows: []workflow.RunRow{{Name: writes[0].Name, Content: string(writes[0].Content), Status: writes[0].Status}}}
	record, err := runs.Get(context.Background(), strings.TrimPrefix(writes[0].Name, "run-"))
	if err != nil || record.Status != workflow.StatusInterrupted {
		t.Fatalf("%+v %v", record, err)
	}
}

func TestAWorkflowRunSelectedByNameIsLinkedWhenItsRevisionIsKnown(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	id := echoProcess(t, g)
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	h := composed(g, workflowToken, runs, &loop.Turn{}, &process.Engine{Graph: namedGraph{g, id}})
	got := post(h, "/workflow/runs", "Bearer "+workflowToken, `{"process":"Echo","arguments":{"text":"hello"}}`)
	runs.Close(context.Background())
	writes, completions := store.written(), store.completions()
	if got.Code != http.StatusOK || len(writes) != 1 || len(completions) != 1 {
		t.Fatalf("%d %s with %d completions", got.Code, got.Body.String(), len(completions))
	}
	if start := recordOf(t, writes[0]); writes[0].Process != 0 || start.Process.Name != "Echo" || completions[0].run.Process != id {
		t.Fatalf("start %+v completion %+v", writes[0], completions[0].run)
	}
}

func TestWorkflowRunRoutesRefuseWithoutTheCredentialAndNeverReachTheStore(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	h := runsHandler(g, runs)
	for _, route := range []struct{ method, path string }{{"POST", "/workflow/runs"}, {"GET", "/workflow/runs"}, {"GET", "/workflow/runs/" + workflow.NewRunID()}} {
		for _, header := range []string{"", "Bearer wrong"} {
			got := workflowGet(h, route.method, route.path, header, "not JSON")
			if got.Code != http.StatusUnauthorized || errorCode(t, got) != "unauthorized" {
				t.Errorf("%s %s with %q: %d %s", route.method, route.path, header, got.Code, got.Body.String())
			}
		}
	}
	if len(store.queries) != 0 || runs.Stats().Enqueued != 0 {
		t.Fatal("a refused request reached the run store")
	}
}

func TestWorkflowRunRoutesAnswerRunsUnavailableWhenRecordingIsNotConfigured(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	echoProcess(t, g)
	h := runsHandler(g, nil)
	bearer := "Bearer " + workflowToken
	calls := g.calls
	for _, route := range []struct{ method, path, body string }{{"POST", "/workflow/runs", `{"processId":100,"arguments":{"text":"x"}}`}, {"GET", "/workflow/runs", ""}, {"GET", "/workflow/runs/" + workflow.NewRunID(), ""}} {
		got := workflowGet(h, route.method, route.path, bearer, route.body)
		if got.Code != http.StatusServiceUnavailable || errorCode(t, got) != "runs_unavailable" {
			t.Errorf("%s %s: %d %s", route.method, route.path, got.Code, got.Body.String())
		}
	}
	if g.calls != calls {
		t.Fatal("a run started although it could not be recorded")
	}
}

func recordBody(t *testing.T, id, status, via string, processID int64, code string) string {
	t.Helper()
	record := workflow.RunRecord{RunID: id, Process: process.Identity{ID: processID, Name: "Echo", Hash: "h"}, Via: via, StartedAt: "2026-12-08T10:00:00Z", ElapsedMS: 12, Status: status, Arguments: map[string]any{"text": "hello"}, Trace: []process.Trace{}}
	if code != "" {
		record.Error = &process.Error{Code: code, Message: "m"}
	}
	b, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWorkflowRunListFiltersPagesAndSummarisesWithoutTheTrace(t *testing.T) {
	t.Parallel()
	next := 40
	idA, idB := workflow.NewRunID(), workflow.NewRunID()
	store := &runStore{page: workflow.RunPage{Rows: []workflow.RunRow{
		{Name: "run-" + idA, Content: recordBody(t, idA, "failed", workflow.ViaWorkflow, 5, "visit_limit"), Status: "failed"},
		{Name: "renamed by somebody", Content: recordBody(t, idB, "completed", workflow.ViaProcessRuns, 5, ""), Status: "completed"},
		{Name: "run-" + idB, Content: "not a record"},
	}, Continue: &next}}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	h := runsHandler(newWorkflowGraph(), runs)
	bearer := "Bearer " + workflowToken
	got := workflowGet(h, "GET", "/workflow/runs", bearer, "")
	var list workflow.RunList
	if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &list) != nil || len(list.Runs) != 2 || list.Runs[1].RunID != idB || list.Continue == nil || *list.Continue != 40 {
		t.Fatalf("list: %d %s", got.Code, got.Body.String())
	}
	first := list.Runs[0]
	if first.RunID != idA || first.Process.ID != 5 || first.Via != workflow.ViaWorkflow || first.Status != "failed" || first.ErrorCode != "visit_limit" || first.ElapsedMS != 12 || first.StartedAt == "" || strings.Contains(got.Body.String(), `"trace"`) || strings.Contains(got.Body.String(), `"arguments"`) {
		t.Fatalf("summary %+v in %s", first, got.Body.String())
	}
	if q := store.lastQuery(); q.Root != 77 || q.Name != "" || q.Status != "" || q.Count != 20 || q.Process != 0 || q.Continue != 0 {
		t.Fatalf("default query %+v", q)
	}
	workflowGet(h, "GET", "/workflow/runs?process=5&status=failed&from=2026-12-01T00:00:00Z&to=2026-12-09T00:00:00Z&count=7&continue=14", bearer, "")
	if q := store.lastQuery(); q.Process != 5 || q.Status != "failed" || q.Name != "" || q.From != "2026-12-01T00:00:00Z" || q.To != "2026-12-09T00:00:00Z" || q.Count != 7 || q.Continue != 14 {
		t.Fatalf("filtered query %+v", q)
	}
	queries := len(store.queries)
	for _, query := range []string{"count=0", "count=101", "count=x", "continue=-1", "process=0", "process=x", "status=weird", "status=%25", "from=yesterday", "to=2026-12-01"} {
		if got := workflowGet(h, "GET", "/workflow/runs?"+query, bearer, ""); got.Code != http.StatusBadRequest || errorCode(t, got) != codeInvalidRequest {
			t.Errorf("%s: %d %s", query, got.Code, got.Body.String())
		}
	}
	if len(store.queries) != queries {
		t.Fatal("rejected filters reached the store")
	}
	store.listErr = errors.New("outage")
	if got := workflowGet(h, "GET", "/workflow/runs", bearer, ""); got.Code != http.StatusBadGateway || errorCode(t, got) != codeGraphUnavailable {
		t.Fatalf("outage: %d %s", got.Code, got.Body.String())
	}
}

func TestWorkflowRunReadReturnsTheFullRecordAndTreatsUnknownAndMalformedIdsAsNotFound(t *testing.T) {
	t.Parallel()
	id, other := workflow.NewRunID(), workflow.NewRunID()
	store := &runStore{page: workflow.RunPage{Rows: []workflow.RunRow{
		{Name: "run-" + other, Content: recordBody(t, other, "completed", workflow.ViaProcessRuns, 5, ""), Status: "completed"},
		{Name: "run-" + id, Content: recordBody(t, id, "failed", workflow.ViaWorkflow, 5, "visit_limit"), Status: "failed"},
	}}}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	h := runsHandler(newWorkflowGraph(), runs)
	bearer := "Bearer " + workflowToken
	got := workflowGet(h, "GET", "/workflow/runs/"+id, bearer, "")
	var record workflow.RunRecord
	if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &record) != nil || record.RunID != id || record.Error == nil || record.Error.Message != "m" || record.Trace == nil || !strings.Contains(got.Body.String(), `"arguments":{"text":"hello"}`) {
		t.Fatalf("read: %d %s", got.Code, got.Body.String())
	}
	if q := store.lastQuery(); q.Name != "run-"+id || q.Root != 77 {
		t.Fatalf("lookup query %+v", q)
	}
	queries := len(store.queries)
	for _, bad := range []string{"%25", "run-x", strings.ToUpper(id), id + "0", "..%2F" + id} {
		if got := workflowGet(h, "GET", "/workflow/runs/"+bad, bearer, ""); got.Code != http.StatusNotFound || errorCode(t, got) != "not_found" {
			t.Errorf("%s: %d %s", bad, got.Code, got.Body.String())
		}
	}
	if len(store.queries) != queries {
		t.Fatal("a malformed run id reached the store, where its characters would act as wildcards")
	}
	store.page = workflow.RunPage{}
	if got := workflowGet(h, "GET", "/workflow/runs/"+workflow.NewRunID(), bearer, ""); got.Code != http.StatusNotFound || errorCode(t, got) != "not_found" {
		t.Fatalf("unknown: %d %s", got.Code, got.Body.String())
	}
	store.listErr = errors.New("outage")
	if got := workflowGet(h, "GET", "/workflow/runs/"+id, bearer, ""); got.Code != http.StatusBadGateway || errorCode(t, got) != codeGraphUnavailable {
		t.Fatalf("outage read as %d %s", got.Code, got.Body.String())
	}
}

func TestARunNodeWithoutAStatusReadsAsUnknownNeverAsTheBodyClaims(t *testing.T) {
	t.Parallel()
	id := workflow.NewRunID()
	store := &runStore{page: workflow.RunPage{Rows: []workflow.RunRow{{Name: "run-" + id, Content: recordBody(t, id, "completed", workflow.ViaWorkflow, 5, "")}}}}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	h := runsHandler(newWorkflowGraph(), runs)
	bearer := "Bearer " + workflowToken
	var list workflow.RunList
	if got := workflowGet(h, "GET", "/workflow/runs", bearer, ""); got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &list) != nil || len(list.Runs) != 1 || list.Runs[0].Status != workflow.StatusUnknown {
		t.Fatalf("list: %d %s", got.Code, got.Body.String())
	}
	var record workflow.RunRecord
	if got := workflowGet(h, "GET", "/workflow/runs/"+id, bearer, ""); got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &record) != nil || record.Status != workflow.StatusUnknown {
		t.Fatalf("read: %d %s", got.Code, got.Body.String())
	}
}

func TestWorkflowRunListAcceptsTheRunningAndInterruptedFiltersAndAsksTheStoreForRunningRecords(t *testing.T) {
	t.Parallel()
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	h := runsHandler(newWorkflowGraph(), runs)
	for _, status := range []string{"running", "interrupted"} {
		got := workflowGet(h, "GET", "/workflow/runs?status="+status, "Bearer "+workflowToken, "")
		if got.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", status, got.Code, got.Body.String())
		}
		if q := store.lastQuery(); q.Status != "running" {
			t.Fatalf("%s: query %+v", status, q)
		}
	}
}

func TestWorkflowRunListFiltersByTheUnknownStatusAndRefusesOthers(t *testing.T) {
	t.Parallel()
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	h := runsHandler(newWorkflowGraph(), runs)
	bearer := "Bearer " + workflowToken
	if got := workflowGet(h, "GET", "/workflow/runs?status=unknown", bearer, ""); got.Code != http.StatusOK {
		t.Fatalf("%d %s", got.Code, got.Body.String())
	}
	if q := store.lastQuery(); q.Status != workflow.StatusUnknown {
		t.Fatalf("query %+v", q)
	}
	if got := workflowGet(h, "GET", "/workflow/runs?status=pending", bearer, ""); got.Code != http.StatusBadRequest || errorCode(t, got) != codeInvalidRequest {
		t.Fatalf("%d %s", got.Code, got.Body.String())
	}
}
