package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func (g *memGraph) FirstLinked(_ context.Context, nodeType string, linked int64) (workflow.LinkedNode, bool, error) {
	adjacent := map[int64]bool{}
	for _, e := range g.edges {
		switch linked {
		case e.Source:
			adjacent[e.Target] = true
		case e.Target:
			adjacent[e.Source] = true
		}
	}
	var ids []int64
	for id, n := range g.nodes {
		if adjacent[id] && n.Type == nodeType {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return workflow.LinkedNode{}, false, nil
	}
	lowest := slices.Min(ids)
	return workflow.LinkedNode{ID: lowest, Content: g.nodes[lowest].Content}, true, nil
}

func (g *loopGraph) FirstLinked(ctx context.Context, nodeType string, linked int64) (workflow.LinkedNode, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.memGraph.FirstLinked(ctx, nodeType, linked)
}

type lookupGraph struct {
	*loopGraph
	counting sync.Mutex
	listings int
	links    map[int64]int
	failList bool
}

func newLookupGraph() *lookupGraph {
	return &lookupGraph{loopGraph: newLoopGraph(), links: map[int64]int{}}
}

func (g *lookupGraph) FirstLinked(ctx context.Context, nodeType string, linked int64) (workflow.LinkedNode, bool, error) {
	g.counting.Lock()
	g.listings++
	failing := g.failList
	g.counting.Unlock()
	if failing {
		return workflow.LinkedNode{}, false, errors.New("outage")
	}
	return g.loopGraph.FirstLinked(ctx, nodeType, linked)
}

func (g *lookupGraph) Links(ctx context.Context, id int64) ([]process.Edge, error) {
	g.counting.Lock()
	g.links[id]++
	g.counting.Unlock()
	return g.loopGraph.Links(ctx, id)
}

func (g *lookupGraph) counts(revision int64) (listings, rootLinks int) {
	g.counting.Lock()
	defer g.counting.Unlock()
	return g.listings, g.links[revision]
}

type lookupFixture struct {
	g       *lookupGraph
	loops   *workflow.Loops
	reader  *workflow.Reader
	created workflow.Published
}

func newLookupFixture(t *testing.T) lookupFixture {
	t.Helper()
	g := newLookupGraph()
	reader := &workflow.Reader{Graph: g, Lister: g}
	loops := workflow.NewLoops(g, reader, loopRoot)
	return lookupFixture{g: g, loops: loops, reader: reader, created: createLoop(t, loops, "Chat", retryBlueprint(t))}
}

func (f lookupFixture) neighbour(t *testing.T, nodeType, verb string, towardsRoot bool) int64 {
	t.Helper()
	id, err := f.g.CreateRootedNode(context.Background(), loopRoot, nodeType, "neighbour")
	if err != nil {
		t.Fatal(err)
	}
	edge := process.Edge{Source: id, Target: f.created.Revision.ID, LinkType: "Unidirectional", Context: verb}
	if !towardsRoot {
		edge.Source, edge.Target = edge.Target, edge.Source
	}
	if err := f.g.LinkProcessNodes(context.Background(), edge); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f lookupFixture) layoutBody(t *testing.T, body string) int64 {
	t.Helper()
	id := f.looseLayout(t, body)
	f.link(t, id)
	return id
}

func (f lookupFixture) looseLayout(t *testing.T, body string) int64 {
	t.Helper()
	id, err := f.g.CreateRootedNode(context.Background(), loopRoot, workflow.LayoutNodeType, "layout")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.g.SetProcessContent(context.Background(), id, body); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f lookupFixture) link(t *testing.T, layout int64) {
	t.Helper()
	if err := f.g.LinkProcessNodes(context.Background(), process.Edge{Source: layout, Target: f.created.Revision.ID, LinkType: "Unidirectional", Context: "layout-of"}); err != nil {
		t.Fatal(err)
	}
}

func (f lookupFixture) body(t *testing.T, x float64) string {
	t.Helper()
	content, err := json.Marshal(map[string]any{"version": 1, "positions": map[int64]process.Position{f.created.Members["attempt"]: {X: x, Y: x}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func (f lookupFixture) placed(t *testing.T) map[string]process.Position {
	t.Helper()
	read, err := f.reader.Revision(context.Background(), f.created.Revision.ID)
	if err != nil {
		t.Fatal(err)
	}
	placed := map[string]process.Position{}
	for _, node := range read.Blueprint.Nodes {
		if node.Position != nil {
			placed[node.Symbol] = *node.Position
		}
	}
	return placed
}

func (f lookupFixture) content(id int64) string {
	nodes, _ := f.g.snapshot()
	return nodes[id].Content
}

func TestARevisionReadAndALayoutWriteCostTheSameLayoutListingsNoMatterHowManyRunsHangOnTheRoot(t *testing.T) {
	t.Parallel()
	f := newLookupFixture(t)
	id := f.created.Revision.ID
	for range 501 {
		f.neighbour(t, "process-run", "ran", true)
	}
	if links, _ := f.g.loopGraph.Links(context.Background(), id); len(links) <= 500 {
		t.Fatalf("scenario broken: only %d edges on the root", len(links))
	}
	listings, rootLinks := f.g.counts(id)
	if _, err := f.loops.SetLayout(context.Background(), id, layoutOf(map[string]process.Position{"attempt": {X: 1, Y: 2}})); err != nil {
		t.Fatal(err)
	}
	written, writtenLinks := f.g.counts(id)
	if written-listings != 2 || writtenLinks != rootLinks {
		t.Fatalf("a write made %d listings and %d root Links calls, want 2 and 0", written-listings, writtenLinks-rootLinks)
	}
	for range 3 {
		before, _ := f.g.counts(id)
		if placed := f.placed(t); placed["attempt"] != (process.Position{X: 1, Y: 2}) {
			t.Fatalf("read %v", placed)
		}
		after, afterLinks := f.g.counts(id)
		if after-before != 1 || afterLinks != rootLinks {
			t.Fatalf("a read made %d listings and %d root Links calls, want 1 and 0", after-before, afterLinks-rootLinks)
		}
		for range 5 {
			f.neighbour(t, "process-run", "ran", true)
		}
	}
}

func TestAWriteUpdatesTheLowestIdLayoutNodeAndLeavesTheOtherUntouchedWhateverTheLinkOrder(t *testing.T) {
	t.Parallel()
	for _, higherFirst := range []bool{false, true} {
		f := newLookupFixture(t)
		lowest, higher := f.looseLayout(t, f.body(t, 1)), f.looseLayout(t, f.body(t, 2))
		if higherFirst {
			f.link(t, higher)
			f.link(t, lowest)
		} else {
			f.link(t, lowest)
			f.link(t, higher)
		}
		if placed := f.placed(t); placed["attempt"] != (process.Position{X: 1, Y: 1}) {
			t.Fatalf("scenario broken, higherFirst=%v: read %v", higherFirst, placed)
		}
		if _, err := f.loops.SetLayout(context.Background(), f.created.Revision.ID, layoutOf(map[string]process.Position{"check": {X: 7, Y: 8}})); err != nil {
			t.Fatal(err)
		}
		if f.content(higher) != f.body(t, 2) || f.content(lowest) == f.body(t, 1) || !slices.Equal(f.g.layoutIDs(), []int64{lowest, higher}) {
			t.Fatalf("higherFirst=%v: lowest %q higher %q", higherFirst, f.content(lowest), f.content(higher))
		}
		if placed := f.placed(t); len(placed) != 1 || placed["check"] != (process.Position{X: 7, Y: 8}) {
			t.Fatalf("read %v", placed)
		}
	}
}

func (g *loopGraph) layoutIDs() []int64 {
	nodes, _ := g.snapshot()
	var ids []int64
	for id, n := range nodes {
		if n.Type == workflow.LayoutNodeType {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func TestARootWhoseLowestIdNeighboursAreNotLayoutNodesStillFindsTheLayoutAndWithoutOneReadsAsUnplaced(t *testing.T) {
	t.Parallel()
	f := newLookupFixture(t)
	runs := []int64{f.neighbour(t, "process-run", "ran", true), f.neighbour(t, workflow.LoopNodeType, "revision", false), f.neighbour(t, "process", "supersedes", false)}
	if len(f.g.layoutIDs()) != 0 || len(f.placed(t)) != 0 {
		t.Fatal("a root with neighbours and no layout node reads as placed")
	}
	layout := f.layoutBody(t, f.body(t, 3))
	if layout <= slices.Max(runs) {
		t.Fatalf("scenario broken: layout %d is not above the neighbours %v", layout, runs)
	}
	if placed := f.placed(t); len(placed) != 1 || placed["attempt"] != (process.Position{X: 3, Y: 3}) {
		t.Fatalf("read %v", placed)
	}
}

func TestAnUndecodableOrForeignVersionBodyOnTheLowestIdLayoutNodeReadsAsUnplacedWithoutFallingThrough(t *testing.T) {
	t.Parallel()
	for name, bad := range map[string]string{"undecodable": "not JSON", "other version": `{"version":2,"positions":{}}`} {
		f := newLookupFixture(t)
		f.layoutBody(t, bad)
		f.layoutBody(t, f.body(t, 2))
		if len(f.g.layoutIDs()) != 2 || len(f.placed(t)) != 0 {
			t.Errorf("%s: read %v with %d layout nodes", name, f.placed(t), len(f.g.layoutIDs()))
		}
	}
}

func TestAWriteOverTheLowestIdLayoutNodeWithAnUndecodableOrForeignVersionBodyReplacesThatBodyAndCreatesNoSecondNode(t *testing.T) {
	t.Parallel()
	for name, bad := range map[string]string{"undecodable": "not JSON", "other version": `{"version":2,"positions":{}}`} {
		f := newLookupFixture(t)
		node := f.layoutBody(t, bad)
		if len(f.g.layoutIDs()) != 1 || len(f.placed(t)) != 0 {
			t.Fatalf("%s: scenario broken, read %v with %d layout nodes", name, f.placed(t), len(f.g.layoutIDs()))
		}
		if _, err := f.loops.SetLayout(context.Background(), f.created.Revision.ID, layoutOf(map[string]process.Position{"attempt": {X: 4, Y: 5}})); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !slices.Equal(f.g.layoutIDs(), []int64{node}) || f.content(node) == bad {
			t.Errorf("%s: layout nodes %v, body %q", name, f.g.layoutIDs(), f.content(node))
		}
		if placed := f.placed(t); len(placed) != 1 || placed["attempt"] != (process.Position{X: 4, Y: 5}) {
			t.Errorf("%s: read %v", name, placed)
		}
	}
}
