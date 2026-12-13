package main

import (
	"context"
	"encoding/json"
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
	if node.Type == "process-step-code" {
		return loop.Anchor{}, false, errors.New("fixture script execution is disabled")
	}
	if node.Type == "process-tool" {
		var tool process.Tool
		if json.Unmarshal([]byte(node.Content), &tool) != nil || tool.Python != "" {
			return loop.Anchor{}, false, errors.New("fixture script execution is disabled")
		}
	}
	return node, found, nil
}
