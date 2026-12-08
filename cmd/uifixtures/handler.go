package main

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/telmengedar/processor/internal/server/ui"
	"github.com/telmengedar/processor/internal/server/workflowapi"
	"github.com/telmengedar/processor/internal/workflow"
)

type options struct {
	token  string
	noRuns bool
	lossy  bool

	noLoops     bool
	noLoopSeeds bool
	failPublish string
	delay       time.Duration
}

func newHandler(ctx context.Context, o options) (http.Handler, error) {
	graph := newMemGraph()
	graph.lossy = o.lossy
	var runs *workflow.Runs
	if !o.noRuns {
		runs = workflow.NewRuns(graph, operatorRoot, nil)
	}
	reader := &workflow.Reader{Graph: graph, Lister: graph, OperatorRoots: []int64{operatorRoot}}
	var loops *workflow.Loops
	if !o.noLoops {
		loops = workflow.NewLoops(graph, reader, loopRoot)
	}
	if err := seed(ctx, graph, runs, loops, !o.noLoopSeeds); err != nil {
		return nil, err
	}
	graph.failPublish = o.failPublish
	mux := http.NewServeMux()
	mux.Handle("/workflow/", late(o.delay, workflowapi.New(o.token, reader, runs, loops, nil)))
	mux.Handle("/ui/", ui.Handler())
	mux.Handle("/", http.RedirectHandler("/ui/", http.StatusFound))
	return mux, nil
}

// late lets next do its work, then holds its answer back until delay has passed or the client has gone.
func late(delay time.Duration, next http.Handler) http.Handler {
	if delay <= 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var once sync.Once
		next.ServeHTTP(&lateWriter{ResponseWriter: w, wait: func() {
			once.Do(func() {
				timer := time.NewTimer(delay)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-r.Context().Done():
				}
			})
		}}, r)
	})
}

type lateWriter struct {
	http.ResponseWriter
	wait func()
}

func (w *lateWriter) WriteHeader(status int) {
	w.wait()
	w.ResponseWriter.WriteHeader(status)
}

func (w *lateWriter) Write(b []byte) (int, error) {
	w.wait()
	return w.ResponseWriter.Write(b)
}
