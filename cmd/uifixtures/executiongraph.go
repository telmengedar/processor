package main

import (
	"context"
	"errors"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

type executionGraph struct{ process.Graph }

func (g executionGraph) Node(ctx context.Context, id int64, filter loop.Filter) (loop.Anchor, bool, error) {
	node, found, err := g.Graph.Node(ctx, id, filter)
	if err != nil || !found {
		return node, found, err
	}
	if node.Type == "process-step-code" || node.Type == "process-tool-code" {
		return loop.Anchor{}, false, errors.New("fixture script execution is disabled")
	}
	return node, found, nil
}
