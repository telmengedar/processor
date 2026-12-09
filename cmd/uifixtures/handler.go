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
}

func newHandler(ctx context.Context, o options) (http.Handler, error) {
	graph := newMemGraph()
	graph.lossy = o.lossy
	var runs *workflow.Runs
	if !o.noRuns {
		runs = workflow.NewRuns(graph, operatorRoot, nil)
	}
	if err := seed(ctx, graph, runs); err != nil {
		return nil, err
	}
	reader := &workflow.Reader{Graph: graph, Lister: graph, OperatorRoots: []int64{operatorRoot}}
	mux := http.NewServeMux()
	mux.Handle("/workflow/", workflowapi.New(o.token, reader, runs, nil, nil))
	mux.Handle("/ui/", ui.Handler())
	mux.Handle("/", http.RedirectHandler("/ui/", http.StatusFound))
	return mux, nil
}
