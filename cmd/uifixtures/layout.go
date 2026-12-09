package main

import (
	"context"

	"github.com/telmengedar/processor/internal/workflow"
)

func (g *memGraph) FirstLinked(_ context.Context, nodeType string, linked int64) (workflow.LinkedNode, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	adjacent := map[int64]bool{}
	for _, e := range g.edges {
		switch linked {
		case e.Source:
			adjacent[e.Target] = true
		case e.Target:
			adjacent[e.Source] = true
		}
	}
	for _, id := range g.sortedIDs() {
		if n := g.nodes[id]; adjacent[id] && n.Type == nodeType {
			return workflow.LinkedNode{ID: id, Content: n.Content}, true, nil
		}
	}
	return workflow.LinkedNode{}, false, nil
}
