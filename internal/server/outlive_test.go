package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/workflowapi"
	"github.com/telmengedar/processor/internal/workflow"
)

type heldGraph struct {
	*workflowGraph
	mu      sync.Mutex
	root    int64
	reached chan bool
	release chan struct{}
	stopped chan error
}

func (g *heldGraph) Node(ctx context.Context, id int64, filter loop.Filter) (loop.Anchor, bool, error) {
	if id == g.root {
		_, deadline := ctx.Deadline()
		g.reached <- deadline
		select {
		case <-g.release:
		case <-ctx.Done():
			g.stopped <- context.Cause(ctx)
			return loop.Anchor{}, false, errors.New("cut in the middle of a read")
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.workflowGraph.Node(ctx, id, filter)
}

func (g *heldGraph) Links(ctx context.Context, id int64) ([]process.Edge, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.workflowGraph.Links(ctx, id)
}

type detachedRig struct {
	graph *heldGraph
	store *runStore
	runs  *workflow.Runs
}

func newDetachedRig(t *testing.T) detachedRig {
	t.Helper()
	g := newWorkflowGraph()
	id := echoProcess(t, g)
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	graph := &heldGraph{workflowGraph: g, root: id, reached: make(chan bool, 32), release: make(chan struct{}), stopped: make(chan error, 32)}
	return detachedRig{graph: graph, store: store, runs: runs}
}

func (r detachedRig) handler(entry bool) http.Handler {
	engine := &process.Engine{Graph: r.graph}
	if entry {
		return workflowapi.NewRunEntry(workflowToken, r.runs, engine)
	}
	return composed(r.graph.workflowGraph, workflowToken, r.runs, &loop.Turn{}, engine)
}

type listener struct {
	url    string
	left   chan struct{}
	stop   context.CancelFunc
	served chan error
}

func listen(t *testing.T, handler http.Handler, grace time.Duration) listener {
	t.Helper()
	left := make(chan struct{}, 32)
	watched := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			context.AfterFunc(r.Context(), func() { left <- struct{}{} })
		}
		handler.ServeHTTP(w, r)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv, cancelRuns := newServer(watched)
	ctx, stop := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, ln, srv, discardLogger(), grace, cancelRuns) }()
	t.Cleanup(func() {
		stop()
		cancelRuns(nil)
	})
	return listener{url: "http://" + ln.Addr().String(), left: left, stop: stop, served: served}
}

type answer struct {
	status int
	body   string
	err    error
}

func send(ctx context.Context, method, url, body string) <-chan answer {
	answered := make(chan answer, 1)
	go func() {
		request, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
		if err != nil {
			answered <- answer{err: err}
			return
		}
		request.Header.Set("Authorization", "Bearer "+workflowToken)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			answered <- answer{err: err}
			return
		}
		defer func() { _ = response.Body.Close() }()
		read, err := io.ReadAll(response.Body)
		answered <- answer{response.StatusCode, string(read), err}
	}()
	return answered
}

func (r detachedRig) startBody(text string) string {
	return `{"processId":` + strconv.FormatInt(r.graph.root, 10) + `,"arguments":{"text":"` + text + `"}}`
}

func await[T any](t *testing.T, c <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

func quiet[T any](t *testing.T, c <-chan T, what string) {
	t.Helper()
	select {
	case v := <-c:
		t.Fatalf("%s: %v", what, v)
	case <-time.After(200 * time.Millisecond):
	}
}

func (r detachedRig) startAndLeave(t *testing.T, l listener, text string) {
	t.Helper()
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	answered := send(ctx, http.MethodPost, l.url+"/workflow/runs", r.startBody(text))
	await(t, r.graph.reached, "the run to reach the graph")
	leave()
	await(t, answered, "the client to give up")
	await(t, l.left, "the server to notice that the caller left")
}

func (r detachedRig) endings(t *testing.T, n int) map[string]workflow.RunRecord {
	t.Helper()
	waitCompleted(t, r.store, n)
	records := map[string]workflow.RunRecord{}
	for _, completion := range r.store.completions() {
		record := recordOf(t, completion.run)
		records[record.Arguments.(map[string]any)["text"].(string)] = record
	}
	return records
}

func TestAWorkflowRunGoesOnWhenItsCallerDisconnectsAndItsRecordIsCompleted(t *testing.T) {
	t.Parallel()
	for name, entry := range map[string]bool{"main listener": false, "run entry": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newDetachedRig(t)
			l := listen(t, r.handler(entry), time.Minute)
			ctx, leave := context.WithCancel(context.Background())
			defer leave()
			answered := send(ctx, http.MethodPost, l.url+"/workflow/runs", r.startBody("left"))
			if await(t, r.graph.reached, "the run to reach the graph") {
				t.Error("a connected run carries a deadline")
			}
			leave()
			await(t, answered, "the client to give up")
			await(t, l.left, "the server to notice that the caller left")
			quiet(t, r.graph.stopped, "the step in flight was cancelled by the disconnect")

			close(r.graph.release)

			if record := r.endings(t, 1)["left"]; record.Status != "completed" {
				t.Fatalf("recorded %+v, want a completed run", record)
			}
		})
	}
}

func TestACallerThatLeavesWhileTheStartIsWrittenDoesNotStopTheRun(t *testing.T) {
	t.Parallel()
	r := newDetachedRig(t)
	r.store.gate, r.store.started = make(chan struct{}), make(chan struct{}, 1)
	close(r.graph.release)
	l := listen(t, r.handler(true), time.Minute)
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	answered := send(ctx, http.MethodPost, l.url+"/workflow/runs", r.startBody("early"))
	await(t, r.store.started, "the start write")
	leave()
	await(t, answered, "the client to give up")
	await(t, l.left, "the server to notice that the caller left")
	time.Sleep(200 * time.Millisecond)
	if written := r.store.written(); len(written) != 0 {
		t.Fatalf("scenario broken: the start was already written: %+v", written)
	}

	close(r.store.gate)

	if record := r.endings(t, 1)["early"]; record.Status != "completed" {
		t.Fatalf("recorded %+v, want a completed run", record)
	}
}

const noPlaceMessage = "the caller left while 8 runs without a caller were already going on"

func (r detachedRig) startThenLeaveTogether(t *testing.T, texts []string, listeners ...listener) {
	t.Helper()
	var leaves []context.CancelFunc
	var answers []<-chan answer
	for i, text := range texts {
		ctx, leave := context.WithCancel(context.Background())
		t.Cleanup(leave)
		leaves = append(leaves, leave)
		answers = append(answers, send(ctx, http.MethodPost, listeners[i%len(listeners)].url+"/workflow/runs", r.startBody(text)))
		await(t, r.graph.reached, "the run to reach the graph")
	}
	for i, leave := range leaves {
		leave()
		await(t, answers[i], "the client to give up")
	}
}

func (r detachedRig) holdPlaces(t *testing.T, n int) {
	t.Helper()
	for i := range n {
		leave, _ := r.runs.Supervise("held"+strconv.Itoa(i), func(error) {})
		if !leave() {
			t.Fatalf("scenario broken: no place %d to hold", i)
		}
	}
}

func stoppedForNoPlace(records map[string]workflow.RunRecord, texts ...string) (stopped, completed int) {
	for _, text := range texts {
		record := records[text]
		if record.Status == "completed" {
			completed++
		}
		if record.Status == "failed" && record.Error != nil && record.Error.Code == "process_cancelled" && record.Error.Message == noPlaceMessage {
			stopped++
		}
	}
	return stopped, completed
}

func TestTheRunTooManyWithoutACallerIsStoppedAndTheOthersGoOn(t *testing.T) {
	t.Parallel()
	r := newDetachedRig(t)
	main, entry := listen(t, r.handler(false), time.Minute), listen(t, r.handler(true), time.Minute)
	connected := send(context.Background(), http.MethodPost, main.url+"/workflow/runs", r.startBody("connected"))
	await(t, r.graph.reached, "the connected run")
	var callers []string
	for i := range 9 {
		callers = append(callers, "caller"+strconv.Itoa(i))
	}

	r.startThenLeaveTogether(t, callers, main, entry)

	await(t, r.graph.stopped, "the run too many to stop")
	quiet(t, r.graph.stopped, "a second run was stopped")
	close(r.graph.release)
	if got := await(t, connected, "the connected run's answer"); got.status != http.StatusOK {
		t.Fatalf("the connected run answered %d %s", got.status, got.body)
	}
	if stopped, completed := stoppedForNoPlace(r.endings(t, 10), callers...); stopped != 1 || completed != 8 {
		t.Fatalf("%d stopped for want of a place and %d completed, want 1 and 8", stopped, completed)
	}
}

func TestARunTooManyWhoseCallerLeavesDuringTheStartWriteIsStillRecorded(t *testing.T) {
	t.Parallel()
	r := newDetachedRig(t)
	r.holdPlaces(t, 8)
	r.store.gate, r.store.started = make(chan struct{}), make(chan struct{}, 1)
	l := listen(t, r.handler(true), time.Minute)
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	answered := send(ctx, http.MethodPost, l.url+"/workflow/runs", r.startBody("ninth"))
	await(t, r.store.started, "the start write")
	leave()
	await(t, answered, "the client to give up")
	await(t, l.left, "the server to notice that the caller left")
	time.Sleep(200 * time.Millisecond)

	close(r.store.gate)

	if stopped, _ := stoppedForNoPlace(r.endings(t, 1), "ninth"); stopped != 1 {
		t.Fatalf("recorded %+v", r.store.completions())
	}
}

func TestAPlaceForARunWithoutACallerIsFreeAgainOnceOneEnds(t *testing.T) {
	t.Parallel()
	r := newDetachedRig(t)
	r.holdPlaces(t, 7)
	l := listen(t, r.handler(true), time.Minute)
	r.startThenLeaveTogether(t, []string{"first", "second"}, l)
	await(t, r.graph.stopped, "the run too many to stop")
	select {
	case r.graph.release <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("no run was waiting to be released")
	}
	r.endings(t, 2)

	r.startThenLeaveTogether(t, []string{"third", "fourth"}, l)

	await(t, r.graph.stopped, "the run too many to stop")
	quiet(t, r.graph.stopped, "both runs after a freed place were stopped")
	close(r.graph.release)
	if stopped, completed := stoppedForNoPlace(r.endings(t, 4), "third", "fourth"); stopped != 1 || completed != 1 {
		t.Fatalf("after one ended, %d stopped and %d completed, want 1 and 1", stopped, completed)
	}
}

type refusingStore struct {
	runStore
	refused chan string
}

func (s *refusingStore) WriteProcessRun(_ context.Context, run workflow.RunWrite) (int64, error) {
	s.refused <- strings.TrimPrefix(run.Name, "run-")
	return 0, errors.New("graph down")
}

func TestARunWhoseStartIsNotWrittenEndsItsSupervision(t *testing.T) {
	t.Parallel()
	r := newDetachedRig(t)
	store := &refusingStore{refused: make(chan string, 1)}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	entry := workflowapi.NewRunEntry(workflowToken, runs, &process.Engine{Graph: r.graph})

	got := post(entry, "/workflow/runs", "Bearer "+workflowToken, r.startBody("x"))

	if got.Code != http.StatusBadGateway {
		t.Fatalf("scenario broken: %d %s", got.Code, got.Body.String())
	}
	if runs.Stop(await(t, store.refused, "the refused start"), context.Canceled) {
		t.Fatal("a run that never started is still supervised")
	}
}

type stuckEndings struct {
	runStore
	blocked chan struct{}
	gate    chan struct{}
}

func (s *stuckEndings) WriteProcessRun(ctx context.Context, run workflow.RunWrite) (int64, error) {
	if run.Status != workflow.StatusRunning {
		select {
		case s.blocked <- struct{}{}:
		default:
		}
		<-s.gate
	}
	return s.runStore.WriteProcessRun(ctx, run)
}

type onDropped struct {
	slog.Handler
	call func()
}

func (h onDropped) Handle(_ context.Context, record slog.Record) error {
	if record.Message == "run record dropped" {
		h.call()
	}
	return nil
}

func (h onDropped) Enabled(context.Context, slog.Level) bool { return true }

func TestARunIsNoLongerSupervisedWhenItsEndIsRecorded(t *testing.T) {
	t.Parallel()
	r := newDetachedRig(t)
	close(r.graph.release)
	store := &stuckEndings{blocked: make(chan struct{}, 1), gate: make(chan struct{})}
	var atRecord func()
	runs := workflow.NewRuns(store, 77, slog.New(onDropped{call: func() {
		if atRecord != nil {
			atRecord()
		}
	}}))
	t.Cleanup(func() { runs.Close(context.Background()) })
	t.Cleanup(func() { close(store.gate) })
	filler := workflow.Finished{RunID: workflow.NewRunID(), Response: process.Response{Status: "completed"}}
	runs.Record(filler)
	await(t, store.blocked, "the writer to be stuck")
	for runs.Stats().DroppedQueue == 0 {
		runs.Record(filler)
	}
	checked, supervised := false, false
	atRecord = func() {
		checked = true
		supervised = runs.Stop(strings.TrimPrefix(store.written()[0].Name, "run-"), context.Canceled)
	}
	entry := workflowapi.NewRunEntry(workflowToken, runs, &process.Engine{Graph: r.graph})

	got := post(entry, "/workflow/runs", "Bearer "+workflowToken, r.startBody("x"))

	if got.Code != http.StatusOK || !checked {
		t.Fatalf("scenario broken: %d, record seen: %t", got.Code, checked)
	}
	if supervised {
		t.Fatal("the run was still supervised when its end was recorded")
	}
}

func TestCancellingARunStopsItAndRecordsItAsCancelled(t *testing.T) {
	t.Parallel()
	for name, callerStays := range map[string]bool{"connected": true, "without a caller": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newDetachedRig(t)
			r.store.listErr = errors.New("graph down")
			l := listen(t, r.handler(true), time.Minute)
			var answered <-chan answer
			if callerStays {
				answered = send(context.Background(), http.MethodPost, l.url+"/workflow/runs", r.startBody("x"))
				await(t, r.graph.reached, "the run to reach the graph")
			} else {
				r.startAndLeave(t, l, "x")
			}
			runID := recordOf(t, r.store.written()[0]).RunID

			got := await(t, send(context.Background(), http.MethodDelete, l.url+"/workflow/runs/"+runID, ""), "the cancel")

			if want := `{"runId":"` + runID + `","status":"running"}` + "\n"; got.status != http.StatusAccepted || got.body != want {
				t.Fatalf("cancel answered %d %q, want 202 %q", got.status, got.body, want)
			}
			await(t, r.graph.stopped, "the step in flight to be cancelled")
			record := r.endings(t, 1)["x"]
			if record.Status != "failed" || record.Error == nil || record.Error.Code != "process_cancelled" || record.Error.Message != "the run was cancelled through the cancel route" {
				t.Fatalf("recorded %+v", record)
			}
			if callerStays {
				if got := await(t, answered, "the run's answer"); got.status != http.StatusGatewayTimeout || !strings.Contains(got.body, `"code":"process_cancelled"`) {
					t.Fatalf("the caller was answered %d %s", got.status, got.body)
				}
			}
		})
	}
}

func TestCancellingARunThatIsNotExecutingChangesNothing(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"completed", "running"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			r := newDetachedRig(t)
			recorded := workflow.NewRunID()
			r.store.page = workflow.RunPage{Rows: []workflow.RunRow{{Name: "run-" + recorded, Status: status, Content: recordBody(t, recorded, status, workflow.ViaWorkflow, r.graph.root, "")}}}
			entry := r.handler(true)
			path := "/workflow/runs/" + recorded
			read := workflowGet(entry, http.MethodGet, path, "Bearer "+workflowToken, "")

			got := workflowGet(entry, http.MethodDelete, path, "Bearer "+workflowToken, "")

			var record workflow.RunRecord
			if got.Code != http.StatusOK || got.Body.String() != read.Body.String() || json.Unmarshal(got.Body.Bytes(), &record) != nil || record.RunID != recorded {
				t.Fatalf("cancel answered %d %s, the read route %s", got.Code, got.Body.String(), read.Body.String())
			}
			if len(r.store.written()) != 0 || len(r.store.completions()) != 0 {
				t.Fatal("cancelling a run that is not executing wrote to the graph")
			}
		})
	}
}

func TestCancellingAnUnknownOrMalformedRunIdAnswersNotFound(t *testing.T) {
	t.Parallel()
	r := newDetachedRig(t)
	entry := r.handler(true)
	for _, id := range []string{workflow.NewRunID(), "not-a-run"} {
		got := workflowGet(entry, http.MethodDelete, "/workflow/runs/"+id, "Bearer "+workflowToken, "")
		if got.Code != http.StatusNotFound || errorCode(t, got) != "not_found" {
			t.Errorf("%s: %d %s", id, got.Code, got.Body.String())
		}
	}
	if len(r.store.written()) != 0 || len(r.store.completions()) != 0 {
		t.Fatal("cancelling an unknown run wrote to the graph")
	}
}

func TestCancellingWithoutRunRecordingAnswersRunsUnavailable(t *testing.T) {
	t.Parallel()
	entry := workflowapi.NewRunEntry(workflowToken, nil, nil)
	got := workflowGet(entry, http.MethodDelete, "/workflow/runs/"+workflow.NewRunID(), "Bearer "+workflowToken, "")
	if got.Code != http.StatusServiceUnavailable || errorCode(t, got) != "runs_unavailable" {
		t.Fatalf("%d %s", got.Code, got.Body.String())
	}
}

func TestACancelWithoutTheTokenLeavesTheRunGoing(t *testing.T) {
	t.Parallel()
	r := newDetachedRig(t)
	l := listen(t, r.handler(true), time.Minute)
	r.startAndLeave(t, l, "x")
	runID := recordOf(t, r.store.written()[0]).RunID

	got := workflowGet(r.handler(true), http.MethodDelete, "/workflow/runs/"+runID, "Bearer wrong", "")

	if got.Code != http.StatusUnauthorized {
		t.Fatalf("%d %s", got.Code, got.Body.String())
	}
	quiet(t, r.graph.stopped, "a refused cancel stopped the run")
	close(r.graph.release)
	if record := r.endings(t, 1)["x"]; record.Status != "completed" {
		t.Fatalf("recorded %+v, want a completed run", record)
	}
}

func TestARunWithoutACallerIsDrainedAtShutdownAndRecorded(t *testing.T) {
	t.Parallel()
	for name, finishes := range map[string]bool{"within the grace": true, "not within the grace": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newDetachedRig(t)
			grace := 300 * time.Millisecond
			if finishes {
				grace = time.Minute
			}
			l := listen(t, r.handler(true), grace)
			r.startAndLeave(t, l, "x")

			l.stop()

			if finishes {
				quiet(t, l.served, "serve returned while a run without a caller was going on")
				close(r.graph.release)
			}
			if err := await(t, l.served, "serve to return"); err != nil {
				t.Fatalf("serve returned %v", err)
			}
			r.runs.Close(context.Background())
			completions := r.store.completions()
			if len(completions) != 1 {
				t.Fatalf("%d records completed when the server was done, want 1", len(completions))
			}
			record := recordOf(t, completions[0].run)
			if finishes && record.Status != "completed" {
				t.Fatalf("recorded %+v, want a completed run", record)
			}
			if !finishes && (record.Status != "failed" || record.Error == nil || record.Error.Code != "shutdown") {
				t.Fatalf("recorded %+v, want the shutdown error", record)
			}
		})
	}
}

func TestAClientDisconnectCancelsAProcessRunInTheStepInFlight(t *testing.T) {
	t.Parallel()
	r := newDetachedRig(t)
	l := listen(t, r.handler(false), time.Minute)
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	answered := send(ctx, http.MethodPost, l.url+"/process-runs", r.startBody("x"))
	await(t, r.graph.reached, "the run to reach the graph")

	leave()

	await(t, answered, "the client to give up")
	if cause := await(t, r.graph.stopped, "the step in flight to be cancelled"); !errors.Is(cause, context.Canceled) {
		t.Fatalf("the step was cancelled with %v, want the disconnect", cause)
	}
}
