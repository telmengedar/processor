package main

import (
	"context"
	"net/http"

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
	mux := http.NewServeMux()
	mux.Handle("/workflow/", workflowapi.New(o.token, reader, runs, loops, nil))
	mux.Handle("/ui/", ui.Handler())
	mux.Handle("/", http.RedirectHandler("/ui/", http.StatusFound))
	return mux, nil
}
