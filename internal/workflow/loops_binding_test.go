package workflow_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

const boundRoot = 5

func boundBlueprint(t *testing.T) process.Blueprint {
	t.Helper()
	b := retryBlueprint(t)
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "data_root", Type: "memory-root", Name: "Neutral memory", Body: "neutral memory", Position: &process.Position{X: 1, Y: 2}})
	return b
}

func graphWithBoundRoot() *loopGraph {
	g := newLoopGraph()
	g.nodes[boundRoot] = loop.Anchor{ID: boundRoot, Type: "memory-root", Name: "Neutral memory", Content: "neutral memory"}
	return g
}

func TestAFailedPublicationNeverListsTheBoundNodeAsCreated(t *testing.T) {
	t.Parallel()
	binding := &workflow.MemberBinding{Symbol: "data_root", ID: boundRoot}
	create := func(t *testing.T, g *loopGraph) func() error {
		loops := newLoops(g, nil, nil)
		b := boundBlueprint(t)
		return func() error {
			_, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Chat", Blueprint: &b, Binding: binding})
			return err
		}
	}
	publish := func(t *testing.T, g *loopGraph) func() error {
		loops := newLoops(g, nil, nil)
		created := createLoop(t, loops, "Chat", retryBlueprint(t))
		return func() error {
			_, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: boundBlueprint(t), Binding: binding})
			return err
		}
	}
	for request, prepare := range map[string]func(*testing.T, *loopGraph) func() error{"create": create, "publish": publish} {
		t.Run(request, func(t *testing.T) {
			requireListed := func(stage string, g *loopGraph, err error) {
				t.Helper()
				var failure *workflow.PublicationFailure
				if !errors.As(err, &failure) {
					t.Fatalf("%s: %v", stage, err)
				}
				if slices.Contains(failure.Allocated, boundRoot) {
					t.Errorf("%s: the bound node is listed as created in %v", stage, failure.Allocated)
				}
				if _, kept := g.nodes[boundRoot]; !kept || slices.Contains(g.discarded, boundRoot) {
					t.Errorf("%s: the bound node was discarded", stage)
				}
			}
			probe := graphWithBoundRoot()
			run := prepare(t, probe)
			probe.calls = map[string]int{}
			if err := run(); err != nil {
				t.Fatal(err)
			}
			writes := 0
			for _, op := range []string{"create", "content", "link"} {
				for n := 1; n <= probe.calls[op]; n++ {
					writes++
					g := graphWithBoundRoot()
					run := prepare(t, g)
					g.calls = map[string]int{}
					g.failAt[op] = n
					requireListed(op, g, run())
				}
			}
			if writes < 10 {
				t.Fatalf("scenario broken: only %d writes were probed", writes)
			}
			unreadable := graphWithBoundRoot()
			run = prepare(t, unreadable)
			unreadable.failAfter = map[int64]int{boundRoot: unreadable.reads[boundRoot] + 1}
			requireListed("the bound node cannot be read again", unreadable, run())
			unloadable := graphWithBoundRoot()
			run = prepare(t, unloadable)
			unloadable.calls = map[string]int{}
			unloadable.silentAt["content"] = 3
			requireListed("the revision does not load", unloadable, run())
		})
	}
}
