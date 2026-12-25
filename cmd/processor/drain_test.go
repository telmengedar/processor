package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

type slowStore struct {
	mu      sync.Mutex
	written int
}

func (s *slowStore) WriteProcessRun(context.Context, workflow.RunWrite) (int64, error) {
	time.Sleep(200 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.written++
	return int64(s.written), nil
}

func (s *slowStore) CompleteProcessRun(context.Context, int64, workflow.RunWrite) error { return nil }

func (s *slowStore) ListProcessRuns(context.Context, workflow.RunQuery) (workflow.RunPage, error) {
	return workflow.RunPage{}, nil
}

func TestShutdownWritesTheQueuedRunRecordsBeforeTheServiceReturns(t *testing.T) {
	store := &slowStore{}
	runs := workflow.NewRuns(store, 1, nil)
	for i := 0; i < 2; i++ {
		runs.Record(workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaProcessRuns, Request: process.Request{Arguments: map[string]any{}}, Response: process.Response{Status: "completed"}})
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := serveAndDrain(ctx, endpoint{ln, http.NewServeMux()}, nil, runs, slog.New(slog.NewTextHandler(io.Discard, nil)), 0, nil); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.written != 2 {
		t.Fatalf("%d of 2 queued records were written when the service returned", store.written)
	}
}

func TestShutdownGivesUpOnATaskThatIsStillRunningWhenTheGraceEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	const grace = 200 * time.Millisecond
	var waited time.Duration
	hangs := func(bounded context.Context) error {
		started := time.Now()
		<-bounded.Done()
		waited = time.Since(started)
		return bounded.Err()
	}
	var log bytes.Buffer
	select {
	case <-drainTask(ctx, hangs, slog.New(slog.NewTextHandler(&log, nil)), grace):
	case <-time.After(5 * time.Second):
		t.Fatal("the wait did not end although the grace had")
	}
	if waited < grace/2 {
		t.Fatalf("the task was waited for only %s of a %s grace", waited, grace)
	}
	if !strings.Contains(log.String(), "before the running task stored its receipt") {
		t.Fatalf("the abandoned receipt was not reported; log:\n%s", log.String())
	}
}
