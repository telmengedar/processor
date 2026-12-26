package runhttp

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func supervised(t *testing.T) (*workflow.Runs, context.Context, context.CancelFunc) {
	t.Helper()
	runs := workflow.NewRuns(nil, 1, nil)
	caller, leave := context.WithCancel(WithLifetime(context.Background()))
	return runs, caller, leave
}

func TestARunWithoutACallerIsStoppedAtItsLimitAndSaysSo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runs, caller, leave := supervised(t)
		defer runs.Close(context.Background())
		ctx, done := Supervise(caller, runs, "a")
		defer done()
		answered := make(chan process.Response, 1)
		graph := &deadlineGraph{reached: make(chan struct{}), hold: true}
		go func() { answered <- Run(ctx, &process.Engine{Graph: graph}, runRequest) }()

		time.Sleep(30 * time.Minute)
		leave()
		time.Sleep(time.Hour - time.Second)
		synctest.Wait()
		select {
		case got := <-answered:
			t.Fatalf("stopped before an hour without a caller: %+v", got.Error)
		default:
		}
		time.Sleep(time.Second)
		synctest.Wait()

		select {
		case got := <-answered:
			if got.Error == nil || got.Error.Code != "process_cancelled" || got.Error.Message != "the run did not end within 1 hour after its caller left" {
				t.Fatalf("answered %+v", got.Error)
			}
		default:
			t.Fatal("still going an hour after the caller left")
		}
	})
}

func TestAConnectedRunIsSupervisedWithoutALimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runs, caller, leave := supervised(t)
		defer runs.Close(context.Background())
		defer leave()
		ctx, done := Supervise(caller, runs, "a")
		defer done()

		time.Sleep(100 * time.Hour)
		synctest.Wait()

		if _, ok := ctx.Deadline(); ok || ctx.Err() != nil {
			t.Fatalf("a connected run has a deadline or was stopped: %v", ctx.Err())
		}
	})
}

func TestSupervisionThatHasEndedLeavesNoContextOpen(t *testing.T) {
	t.Parallel()
	runs, caller, leave := supervised(t)
	defer runs.Close(context.Background())
	defer leave()
	ctx, done := Supervise(caller, runs, "a")
	if ctx.Err() != nil {
		t.Fatalf("scenario broken: closed before its end: %v", ctx.Err())
	}

	done()

	if ctx.Err() == nil {
		t.Fatal("the context of a finished run is still open")
	}
}

func TestAStopInsideAStepIsNeverReportedAsAGraphOrModelFailure(t *testing.T) {
	cases := map[string]struct {
		full    bool
		stop    func(runs *workflow.Runs, leave context.CancelFunc)
		message string
	}{
		"cancel": {false, func(runs *workflow.Runs, _ context.CancelFunc) { runs.Stop("a", ErrCancelled) }, "the run was cancelled through the cancel route"},
		"limit":  {false, func(_ *workflow.Runs, leave context.CancelFunc) { leave() }, "the run did not end within 1 hour after its caller left"},
		"bound":  {true, func(_ *workflow.Runs, leave context.CancelFunc) { leave() }, "the caller left while 8 runs without a caller were already going on"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				runs, caller, leave := supervised(t)
				defer runs.Close(context.Background())
				defer leave()
				for i := 0; c.full && i < 8; i++ {
					place, _ := runs.Supervise(string(rune('b'+i)), func(error) {})
					place()
				}
				ctx, done := Supervise(caller, runs, "a")
				defer done()
				answered := make(chan process.Response, 1)
				graph := &deadlineGraph{reached: make(chan struct{}), hold: true}
				go func() { answered <- Run(ctx, &process.Engine{Graph: graph}, runRequest) }()
				<-graph.reached

				c.stop(runs, leave)
				response := <-answered

				if graph.ctxErr == nil {
					t.Fatal("scenario broken: the step was not cut")
				}
				if response.Error == nil || response.Error.Code != "process_cancelled" || response.Error.Message != c.message {
					t.Fatalf("answered %+v", response.Error)
				}
			})
		})
	}
}
