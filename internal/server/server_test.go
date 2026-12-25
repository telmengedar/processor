package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/runhttp"
	"github.com/telmengedar/processor/internal/workflow"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestServeServesThenShutsDownCleanly(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	addr := ln.Addr().String()

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, ln, NewHandlerWithRuns(context.Background(), newTestTurn(stubGraph{}), nil), discardLogger(), 0)
	}()

	resp, err := http.Get("http://" + addr + "/health")
	if err != nil {
		t.Fatalf("GET /health while serving: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status while serving = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v after cancellation, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return within 5s of context cancellation")
	}

	if _, err := http.Get("http://" + addr + "/health"); err == nil {
		t.Fatal("GET /health succeeded after shutdown, want the listener closed")
	}
}

type fakeHTTPServer struct {
	serveErr       error
	shutdownCalled chan struct{}
}

func newFakeHTTPServer(serveErr error) *fakeHTTPServer {
	return &fakeHTTPServer{
		serveErr:       serveErr,
		shutdownCalled: make(chan struct{}),
	}
}

func (f *fakeHTTPServer) Serve(net.Listener) error {
	<-f.shutdownCalled
	return f.serveErr
}

func (f *fakeHTTPServer) Shutdown(context.Context) error {
	close(f.shutdownCalled)
	return nil
}

func TestServeCancellationBranchPropagatesGenuineServeError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("fake accept failure: literal boom")
	fake := newFakeHTTPServer(wantErr)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln, fake, discardLogger(), shutdownGrace, func(error) {}) }()

	cancel()

	select {
	case got := <-done:
		select {
		case <-fake.shutdownCalled:
		default:
			t.Fatal("Shutdown was never called; the cancellation branch was not exercised")
		}
		if !errors.Is(got, wantErr) {
			t.Fatalf("serve() returned %v, want %v (a genuine serve error must propagate even though cancellation was selected)", got, wantErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return within 5s of context cancellation")
	}
}

func TestServeCancellationBranchSwallowsShutdownSentinel(t *testing.T) {
	t.Parallel()

	fake := newFakeHTTPServer(http.ErrServerClosed)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln, fake, discardLogger(), shutdownGrace, func(error) {}) }()

	cancel()

	select {
	case got := <-done:
		select {
		case <-fake.shutdownCalled:
		default:
			t.Fatal("Shutdown was never called; the cancellation branch was not exercised")
		}
		if got != nil {
			t.Fatalf("serve() returned %v, want nil (the shutdown sentinel must still be swallowed on the cancellation branch)", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return within 5s of context cancellation")
	}
}

func TestServeOnUnusableListenerReturnsNonNilError(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	if err := ln.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	err = Serve(context.Background(), ln, NewHandlerWithRuns(context.Background(), newTestTurn(stubGraph{}), nil), discardLogger(), 0)
	if err == nil {
		t.Fatal("Serve returned nil for an already-closed listener, want a non-nil error")
	}
	if errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("Serve returned the shutdown sentinel for a startup failure: %v", err)
	}
}

type graphCallCounter struct {
	calls  int
	failed []int
}

func (g *graphCallCounter) RoundTrip(*http.Request) (*http.Response, error) {
	g.calls++

	status := http.StatusOK
	if slices.Contains(g.failed, g.calls) {
		status = http.StatusInternalServerError
	}

	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(`{"id":1}`)),
	}, nil
}

var writeBackPaths = []struct {
	path   string
	failed []int
	calls  int
}{
	{"every leg lands", nil, 4},
	{"the create fails", []int{1}, 1},
	{"the content write fails and the discard lands", []int{2}, 3},
	{"the content write fails and the discard fails too", []int{2, 3}, 3},
	{"the substance write fails and the link still lands", []int{3}, 4},
	{"the link fails", []int{4}, 4},
}

func writeBackRecords() map[string]loop.Record {
	unrooted := loop.Record{Input: "a run in flight at shutdown", Subject: 42}
	rooted := unrooted
	rooted.Perspective = &loop.View{Config: 77, Root: 9001}
	return map[string]loop.Record{"unrooted": unrooted, "rooted": rooted}
}

func writeBackGraphCalls(record loop.Record, failed ...int) int {
	counter := &graphCallCounter{failed: failed}
	graph := divoid.NewClient("http://graph.test", "k", &http.Client{Transport: counter}, discardLogger())
	graph.WriteRun(context.Background(), record)
	return counter.calls
}

func writeBackGraphCallCeiling() int {
	ceiling := 0
	for _, record := range writeBackRecords() {
		for _, p := range writeBackPaths {
			ceiling = max(ceiling, writeBackGraphCalls(record, p.failed...))
		}
	}
	return ceiling
}

func TestTheWriteBackIssuesFourGraphCallsUnlessTheCreateOrTheContentWriteFails(t *testing.T) {
	t.Parallel()

	for kind, record := range writeBackRecords() {
		for _, p := range writeBackPaths {
			if got := writeBackGraphCalls(record, p.failed...); got != p.calls {
				t.Errorf("the write-back of a %s record issued %d graph calls when %s, want %d", kind, got, p.path, p.calls)
			}
		}
	}
}

func TestTheDrainGraceIsElevenMinutesAndAQuarterWhateverTheRunBoundIs(t *testing.T) {
	t.Parallel()

	if want := 11*time.Minute + 15*time.Second; shutdownGrace != want {
		t.Fatalf("shutdownGrace = %v, want %v", shutdownGrace, want)
	}
}

func TestTheMinimumGraceCoversALegacyRunItsMeasuredWriteBackAndAMarginAndIsTheDefault(t *testing.T) {
	t.Parallel()

	if shutdownMargin <= 0 {
		t.Fatalf("shutdownMargin = %v, want a positive headroom", shutdownMargin)
	}
	want := RunBound + time.Duration(writeBackGraphCallCeiling())*divoid.DefaultTimeout + shutdownMargin
	if MinShutdownGrace != want {
		t.Fatalf("MinShutdownGrace = %v, want the legacy run bound plus the measured write-back plus the margin = %v", MinShutdownGrace, want)
	}
	if shutdownGrace != MinShutdownGrace {
		t.Fatalf("shutdownGrace = %v, want the default to equal the minimum %v", shutdownGrace, MinShutdownGrace)
	}
}

func TestAnUnsetGraceMeansTheDefaultAndAConfiguredGraceIsKept(t *testing.T) {
	t.Parallel()

	if got := GraceOrDefault(0); got != 11*time.Minute+15*time.Second {
		t.Fatalf("an unset grace = %v, want 11m15s", got)
	}
	if got := GraceOrDefault(30 * time.Minute); got != 30*time.Minute {
		t.Fatalf("a configured grace of 30m = %v", got)
	}
}

type holdingGraph struct {
	reached chan struct{}
}

func (g *holdingGraph) FindNodes(ctx context.Context, _, _ string) ([]loop.Anchor, error) {
	close(g.reached)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (g *holdingGraph) Node(context.Context, int64, loop.Filter) (loop.Anchor, bool, error) {
	return loop.Anchor{}, false, errors.New("unexpected")
}

func (g *holdingGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return nil, errors.New("unexpected")
}

func (g *holdingGraph) Links(context.Context, int64) ([]process.Edge, error) {
	return nil, errors.New("unexpected")
}

func TestARunStillInFlightWhenTheGraceExpiresIsCancelledAndAnsweredShutdown(t *testing.T) {
	t.Parallel()

	graph := &holdingGraph{reached: make(chan struct{})}
	engine := &process.Engine{Graph: graph}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response := runhttp.Run(r.Context(), engine, process.Request{Process: "p", Arguments: map[string]any{}})
		w.WriteHeader(runhttp.Status(response))
		_ = json.NewEncoder(w).Encode(response)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	srv, cancelRuns := newServer(handler)
	ctx, stop := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, ln, srv, discardLogger(), 50*time.Millisecond, cancelRuns) }()

	type reply struct {
		status int
		body   process.Response
		err    error
	}
	replied := make(chan reply, 1)
	go func() {
		resp, err := http.Post("http://"+ln.Addr().String()+"/", "application/json", strings.NewReader("{}"))
		if err != nil {
			replied <- reply{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		var body process.Response
		err = json.NewDecoder(resp.Body).Decode(&body)
		replied <- reply{status: resp.StatusCode, body: body, err: err}
	}()

	select {
	case <-graph.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the run never reached the graph, so none was in flight at shutdown")
	}
	stop()

	select {
	case got := <-replied:
		if got.err != nil {
			t.Fatalf("the run in flight was lost at shutdown: %v", got.err)
		}
		if got.status != http.StatusServiceUnavailable || got.body.Error == nil || got.body.Error.Code != "shutdown" {
			t.Fatalf("the run answered %d %+v, want 503 with the shutdown error", got.status, got.body.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the run in flight was not answered after the grace expired")
	}
	if err := <-served; err != nil {
		t.Fatalf("serve returned %v after cancelling the runs, want nil", err)
	}
}

func TestServeDoesNotReturnWhileACancelledRunsHandlerIsStillRecording(t *testing.T) {
	t.Parallel()

	graph := &holdingGraph{reached: make(chan struct{})}
	engine := &process.Engine{Graph: graph}
	answered := make(chan struct{})
	release := make(chan struct{})
	recorded := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response := runhttp.Run(r.Context(), engine, process.Request{Process: "p", Arguments: map[string]any{}})
		w.WriteHeader(runhttp.Status(response))
		close(answered)
		<-release
		close(recorded)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	srv, cancelRuns := newServer(handler)
	ctx, stop := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, ln, srv, discardLogger(), 50*time.Millisecond, cancelRuns) }()
	go func() {
		if resp, err := http.Post("http://"+ln.Addr().String()+"/", "application/json", strings.NewReader("{}")); err == nil {
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-graph.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the run never reached the graph, so none was in flight at shutdown")
	}
	stop()
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("the run was not cancelled after the grace expired, so the handler never reached its recording")
	}

	select {
	case err := <-served:
		t.Fatalf("serve returned %v while the cancelled run's handler was still recording", err)
	case <-time.After(300 * time.Millisecond):
	}

	close(release)
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("serve returned %v once the handler finished, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return after the handler finished")
	}
	select {
	case <-recorded:
	default:
		t.Fatal("serve returned before the handler finished recording")
	}
}

func TestARunCutByShutdownIsRecordedWithTheShutdownError(t *testing.T) {
	t.Parallel()

	g := newWorkflowGraph()
	id := strconv.FormatInt(echoProcess(t, g), 10)
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	h := runsHandler(g, runs)
	body := `{"processId":` + id + `,"arguments":{"text":"hello"}}`

	for _, route := range []struct{ path, token, via string }{
		{"/process-runs", "", workflow.ViaProcessRuns},
		{"/workflow/runs", "Bearer " + workflowToken, workflow.ViaWorkflow},
	} {
		store.mu.Lock()
		store.writes = nil
		store.mu.Unlock()

		parent, cancel := context.WithCancelCause(context.Background())
		cancel(runhttp.ErrShutdown)
		request := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(body)).WithContext(parent)
		if route.token != "" {
			request.Header.Set("Authorization", route.token)
		}
		reply := httptest.NewRecorder()
		h.ServeHTTP(reply, request)

		if reply.Code != http.StatusServiceUnavailable || !strings.Contains(reply.Body.String(), `"code":"shutdown"`) {
			t.Fatalf("%s answered %d %s, want 503 with the shutdown error", route.path, reply.Code, reply.Body.String())
		}
		waitWritten(t, store, 1)
		filed := store.written()[0]
		if route.via == workflow.ViaWorkflow {
			waitCompleted(t, store, 1)
			filed = store.completions()[0].run
		}
		record := recordOf(t, filed)
		if record.Via != route.via || record.Error == nil || record.Error.Code != "shutdown" {
			t.Fatalf("%s recorded %+v, want a record of %s carrying the shutdown error", route.path, record, route.via)
		}
	}
}

func TestServeWithAnUnsetGraceWaitsForARunInFlightInsteadOfCancellingItAtOnce(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	release := make(chan struct{})
	cancelled := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-release:
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, stop := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, ln, handler, discardLogger(), 0) }()
	replied := make(chan struct{})
	go func() {
		defer close(replied)
		if resp, err := http.Get("http://" + ln.Addr().String() + "/"); err == nil {
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the run never started, so none was in flight at shutdown")
	}
	stop()

	select {
	case <-cancelled:
		t.Fatal("the run was cancelled as soon as shutdown began, so an unset grace drained for nothing")
	case <-time.After(300 * time.Millisecond):
	}

	close(release)
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("Serve returned %v after the run finished, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after the run finished")
	}
	<-replied
}
