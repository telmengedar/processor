package workflow_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/telmengedar/processor/internal/workflow"
)

const retention = 336 * time.Hour

type expiryGraph struct {
	mu        sync.Mutex
	nodes     []workflow.RunNode
	listed    []time.Time
	before    []time.Time
	roots     []int64
	attempted []int64
	deleted   []int64
	listing   func(context.Context) error
	deleting  func(context.Context, int64) error
}

func (g *expiryGraph) ListExpiredProcessRuns(ctx context.Context, root int64, before time.Time) ([]workflow.RunNode, error) {
	g.mu.Lock()
	g.listed = append(g.listed, time.Now())
	g.before = append(g.before, before)
	g.roots = append(g.roots, root)
	nodes := slices.Clone(g.nodes)
	listing := g.listing
	g.mu.Unlock()
	if listing != nil {
		if err := listing(ctx); err != nil {
			return nil, err
		}
	}
	return nodes, nil
}

func (g *expiryGraph) DeleteProcessRun(ctx context.Context, id int64) error {
	g.mu.Lock()
	g.attempted = append(g.attempted, id)
	deleting := g.deleting
	g.mu.Unlock()
	if deleting != nil {
		if err := deleting(ctx, id); err != nil {
			return err
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.deleted = append(g.deleted, id)
	g.nodes = slices.DeleteFunc(g.nodes, func(node workflow.RunNode) bool { return node.ID == id })
	return nil
}

func (g *expiryGraph) add(nodes ...workflow.RunNode) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nodes = append(g.nodes, nodes...)
}

func (g *expiryGraph) sweeps() []time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.listed)
}

func (g *expiryGraph) tried() []int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.attempted)
}

func (g *expiryGraph) removed() []int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Sorted(slices.Values(g.deleted))
}

func expired(id int64, runID string) workflow.RunNode {
	return workflow.RunNode{ID: id, Type: "process-run", Name: "run-" + runID, Root: 1, Created: time.Now().Add(-retention - time.Second)}
}

type expiryLog struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *expiryLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *expiryLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

func (l *expiryLog) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text.Reset()
}

func expiring(t *testing.T, store workflow.RunStore) (*workflow.Runs, *expiryLog) {
	t.Helper()
	log := &expiryLog{}
	runs := workflow.NewRuns(store, 1, slog.New(slog.NewTextHandler(log, nil)))
	t.Cleanup(func() { runs.Close(context.Background()) })
	return runs, log
}

func nextSweep() {
	time.Sleep(time.Hour)
	synctest.Wait()
}

func TestStartExpiry_RecordOlderThanTheRetention_DeletesOnlyIt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		graph := &expiryGraph{}
		young := expired(2, workflow.NewRunID())
		young.Created = time.Now().Add(-retention + time.Minute)
		graph.add(expired(1, workflow.NewRunID()), young)
		runs, _ := expiring(t, &captureStore{})

		runs.StartExpiry(graph, retention)
		synctest.Wait()

		if got := graph.removed(); !slices.Equal(got, []int64{1}) {
			t.Fatalf("deleted %v, want only the record past the retention", got)
		}
		if graph.roots[0] != 1 || !graph.before[0].Equal(time.Now().Add(-retention)) {
			t.Fatalf("listed root %d before %s", graph.roots[0], graph.before[0])
		}
	})
}

func TestStartExpiry_ListedNodeThatIsNotAnExpiredRunRecordOfTheRoot_NeverDeletesIt(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(*workflow.RunNode){
		"another type":     func(n *workflow.RunNode) { n.Type = "process" },
		"another root":     func(n *workflow.RunNode) { n.Root = 2 },
		"no prefix":        func(n *workflow.RunNode) { n.Name = workflow.NewRunID() },
		"not a run id":     func(n *workflow.RunNode) { n.Name = "run-record" },
		"younger":          func(n *workflow.RunNode) { n.Created = time.Now() },
		"at the limit":     func(n *workflow.RunNode) { n.Created = time.Now().Add(-retention) },
		"no creation time": func(n *workflow.RunNode) { n.Created = time.Time{} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				graph := &expiryGraph{}
				foreign := expired(1, workflow.NewRunID())
				spoil(&foreign)
				graph.add(foreign, expired(2, workflow.NewRunID()))
				runs, log := expiring(t, &captureStore{})

				runs.StartExpiry(graph, retention)
				synctest.Wait()

				if got := graph.removed(); !slices.Equal(got, []int64{2}) || !slices.Equal(graph.tried(), []int64{2}) {
					t.Fatalf("deleted %v, attempted %v, want only the run record", got, graph.tried())
				}
				if !strings.Contains(log.String(), `level=WARN msg="run records expired" deleted=1 failed=1 retention=336h0m0s`) {
					t.Fatalf("log: %s", log.String())
				}
			})
		})
	}
}

func TestStartExpiry_RunStillExecutingOrWaitingForItsEnd_KeepsItUntilTheEndIsWritten(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		store := &captureStore{completing: func(context.Context) error { <-release; return nil }}
		runs, log := expiring(t, store)
		run := started(t, runs)
		time.Sleep(retention + time.Hour)
		graph := &expiryGraph{}
		graph.add(expired(1, run.RunID))

		runs.StartExpiry(graph, retention)
		synctest.Wait()
		if len(graph.sweeps()) != 1 || len(graph.tried()) != 0 {
			t.Fatalf("executing: listed %d times, attempted %v", len(graph.sweeps()), graph.tried())
		}

		runs.Record(ended(run))
		runs.Release(run)
		nextSweep()
		if len(graph.sweeps()) != 2 || len(graph.tried()) != 0 {
			t.Fatalf("waiting for its end: listed %d times, attempted %v", len(graph.sweeps()), graph.tried())
		}

		close(release)
		nextSweep()
		if got := graph.removed(); !slices.Equal(got, []int64{1}) {
			t.Fatalf("deleted %v after the end was written", got)
		}
		if strings.Contains(log.String(), "failed=1") {
			t.Fatalf("a kept run was counted as a failure: %s", log.String())
		}
	})
}

func TestStartExpiry_RunWhoseEndWillNeverBeWritten_DeletesIt(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*testing.T, *workflow.Runs, workflow.Finished){
		"released":          func(_ *testing.T, runs *workflow.Runs, run workflow.Finished) { runs.Release(run) },
		"completion failed": func(_ *testing.T, runs *workflow.Runs, run workflow.Finished) { runs.Record(ended(run)) },
		"queue full": func(t *testing.T, runs *workflow.Runs, run workflow.Finished) {
			runs.Record(ended(started(t, runs)))
			synctest.Wait()
			for range 64 {
				runs.Record(ended(started(t, runs)))
			}
			before := runs.Stats().DroppedQueue
			runs.Record(ended(run))
			if after := runs.Stats().DroppedQueue; before != 0 || after != 1 {
				t.Fatalf("scenario broken: %d dropped before the run and %d after it", before, after)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				store := &captureStore{completing: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
				runs, _ := expiring(t, store)
				run := started(t, runs)
				end(t, runs, run)
				synctest.Wait()
				graph := &expiryGraph{}
				graph.add(expired(1, run.RunID))
				if name == "completion failed" {
					time.Sleep(time.Minute)
					synctest.Wait()
					if runs.Stats().Failed != 1 {
						t.Fatalf("scenario broken: %+v", runs.Stats())
					}
				}

				runs.StartExpiry(graph, retention)
				synctest.Wait()

				if got := graph.removed(); !slices.Equal(got, []int64{1}) {
					t.Fatalf("deleted %v", got)
				}
			})
		})
	}
}

func TestStartExpiry_RefusedRunWhoseRecordStayedBehind_DeletesIt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		runs, _ := expiring(t, &captureStore{leftover: errors.New("refused")})
		run := workflow.Finished{RunID: workflow.NewRunID()}
		if _, err := runs.Start(context.Background(), run); err == nil {
			t.Fatal("scenario broken: the start was not refused")
		}
		graph := &expiryGraph{}
		graph.add(expired(1, run.RunID))

		runs.StartExpiry(graph, retention)
		synctest.Wait()

		if got := graph.removed(); !slices.Equal(got, []int64{1}) {
			t.Fatalf("deleted %v", got)
		}
	})
}

func TestStartExpiry_FailedDeletion_DeletesTheOthersAndTriesAgain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var broken atomic.Bool
		broken.Store(true)
		graph := &expiryGraph{deleting: func(_ context.Context, id int64) error {
			if id == 1 && broken.Load() {
				return errors.New("secret body of the record")
			}
			return nil
		}}
		graph.add(expired(1, workflow.NewRunID()), expired(2, workflow.NewRunID()))
		runs, log := expiring(t, &captureStore{})

		runs.StartExpiry(graph, retention)
		synctest.Wait()
		if got := graph.removed(); !slices.Equal(got, []int64{2}) {
			t.Fatalf("deleted %v", got)
		}
		if !strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), "deleted=1 failed=1") || strings.Contains(log.String(), "secret") || strings.Contains(log.String(), "run-") {
			t.Fatalf("log: %s", log.String())
		}

		broken.Store(false)
		log.Reset()
		nextSweep()
		if got := graph.removed(); !slices.Equal(got, []int64{1, 2}) {
			t.Fatalf("deleted %v", got)
		}
		if !strings.Contains(log.String(), `level=INFO msg="run records expired" deleted=1 failed=0`) {
			t.Fatalf("log: %s", log.String())
		}

		log.Reset()
		nextSweep()
		if len(graph.sweeps()) != 3 || log.String() != "" {
			t.Fatalf("a sweep with nothing to do: listed %d times, log %q", len(graph.sweeps()), log.String())
		}
	})
}

func TestStartExpiry_EveryDeletionFails_WarnsWithTheCount(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		graph := &expiryGraph{deleting: func(context.Context, int64) error { return errors.New("down") }}
		graph.add(expired(1, workflow.NewRunID()), expired(2, workflow.NewRunID()))
		runs, log := expiring(t, &captureStore{})

		runs.StartExpiry(graph, retention)
		synctest.Wait()

		if !slices.Equal(graph.tried(), []int64{1, 2}) || len(graph.removed()) != 0 {
			t.Fatalf("attempted %v, deleted %v", graph.tried(), graph.removed())
		}
		if !strings.Contains(log.String(), `level=WARN msg="run records expired" deleted=0 failed=2`) {
			t.Fatalf("log: %s", log.String())
		}
	})
}

func TestStartExpiry_FailedListing_DeletesNothingAndTriesAgain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var down atomic.Bool
		down.Store(true)
		graph := &expiryGraph{listing: func(context.Context) error {
			if down.Load() {
				return errors.New("secret body of the graph")
			}
			return nil
		}}
		graph.add(expired(1, workflow.NewRunID()))
		runs, log := expiring(t, &captureStore{})

		runs.StartExpiry(graph, retention)
		synctest.Wait()
		if len(graph.tried()) != 0 || !strings.Contains(log.String(), `level=WARN msg="expired run records not listed" retention=336h0m0s`) || strings.Contains(log.String(), "secret") {
			t.Fatalf("attempted %v, log: %s", graph.tried(), log.String())
		}

		down.Store(false)
		nextSweep()
		if got := graph.removed(); !slices.Equal(got, []int64{1}) {
			t.Fatalf("deleted %v", got)
		}
	})
}

func TestStartExpiry_WhileRunning_SweepsAtOnceAndThenEveryHour(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		graph := &expiryGraph{}
		runs, _ := expiring(t, &captureStore{})
		begun := time.Now()

		runs.StartExpiry(graph, retention)
		time.Sleep(2*time.Hour + time.Minute)
		synctest.Wait()

		if want := []time.Time{begun, begun.Add(time.Hour), begun.Add(2 * time.Hour)}; !slices.Equal(graph.sweeps(), want) {
			t.Fatalf("swept at %v, want %v", graph.sweeps(), want)
		}
	})
}

func TestStartExpiry_HangingListing_ReturnsAndRunsAreStillRecorded(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		graph := &expiryGraph{listing: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
		runs, log := expiring(t, &captureStore{})

		runs.StartExpiry(graph, retention)
		synctest.Wait()
		runs.Record(ended(started(t, runs)))
		synctest.Wait()

		if len(graph.sweeps()) != 1 || runs.Stats().Written != 1 {
			t.Fatalf("listed %d times, %+v", len(graph.sweeps()), runs.Stats())
		}
		runs.Close(context.Background())
		if log.String() != "" {
			t.Fatalf("shutdown was reported as a failure: %s", log.String())
		}
	})
}

func TestClose_DuringADeletion_EndsTheExpiryWithoutCountingAFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		graph := &expiryGraph{deleting: func(ctx context.Context, id int64) error {
			if id == 2 {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}}
		graph.add(expired(1, workflow.NewRunID()), expired(2, workflow.NewRunID()), expired(3, workflow.NewRunID()))
		runs, log := expiring(t, &captureStore{})
		runs.StartExpiry(graph, retention)
		synctest.Wait()

		runs.Close(context.Background())
		nextSweep()

		if !slices.Equal(graph.tried(), []int64{1, 2}) || len(graph.sweeps()) != 1 {
			t.Fatalf("attempted %v, listed %d times", graph.tried(), len(graph.sweeps()))
		}
		if !strings.Contains(log.String(), "deleted=1 failed=0") {
			t.Fatalf("log: %s", log.String())
		}
	})
}

func TestClose_DeletionSlowToEnd_WaitsForIt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		graph := &expiryGraph{deleting: func(context.Context, int64) error { <-release; return nil }}
		graph.add(expired(1, workflow.NewRunID()))
		runs, _ := expiring(t, &captureStore{})
		runs.StartExpiry(graph, retention)
		synctest.Wait()

		var closed atomic.Bool
		go func() {
			runs.Close(context.Background())
			closed.Store(true)
		}()
		synctest.Wait()
		if !slices.Equal(graph.tried(), []int64{1}) || closed.Load() {
			t.Fatalf("attempted %v, closed %t while the deletion was in flight", graph.tried(), closed.Load())
		}

		close(release)
		synctest.Wait()
		if !closed.Load() {
			t.Fatal("Close did not return once the sweep had ended")
		}
	})
}

func TestClose_QueuedRecordStillBeingWritten_EndsTheExpiryBeforeTheQueueHasDrained(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		store := &captureStore{completing: func(context.Context) error { <-release; return nil }}
		var cancelled atomic.Bool
		graph := &expiryGraph{deleting: func(ctx context.Context, _ int64) error {
			<-ctx.Done()
			cancelled.Store(true)
			return ctx.Err()
		}}
		graph.add(expired(1, workflow.NewRunID()))
		runs, _ := expiring(t, store)
		runs.Record(ended(started(t, runs)))
		runs.StartExpiry(graph, retention)
		synctest.Wait()

		go runs.Close(context.Background())
		synctest.Wait()
		written, over := runs.Stats().Written, cancelled.Load()
		close(release)

		if written != 0 || !over {
			t.Fatalf("with %d records written, the expiry had ended: %t", written, over)
		}
	})
}
