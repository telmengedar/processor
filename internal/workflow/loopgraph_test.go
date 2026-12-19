package workflow_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

const loopRoot = 900

type loopGraph struct {
	*memGraph
	mu        sync.Mutex
	next      int64
	calls     map[string]int
	failAt    map[string]int
	silentAt  map[string]int
	discarded []int64
	fuzzy     bool
	failFind  bool
	stuck     bool
	pageCap   int
	ascending bool
	created   map[int64]string
	linked    []int64
	hold      func(op string, id int64)
}

func newLoopGraph() *loopGraph {
	return &loopGraph{memGraph: newMemGraph(), next: 100, calls: map[string]int{}, failAt: map[string]int{}, silentAt: map[string]int{}}
}

func (g *loopGraph) tick(op string) (fail, silent bool) {
	g.calls[op]++
	return g.failAt[op] == g.calls[op], g.silentAt[op] == g.calls[op]
}

func (g *loopGraph) CreateRootedNode(_ context.Context, root int64, nodeType, name string) (int64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if fail, _ := g.tick("create"); fail {
		return 0, errors.New("outage")
	}
	id := g.next
	g.next++
	g.nodes[id] = loop.Anchor{ID: id, Type: nodeType, Name: name, RootNodeID: root}
	return id, nil
}

func (g *loopGraph) CreateProcessNode(ctx context.Context, nodeType, name string) (int64, error) {
	return g.CreateRootedNode(ctx, 0, nodeType, name)
}

func (g *loopGraph) held(op string, id int64) {
	if g.hold != nil {
		g.hold(op, id)
	}
}

func (g *loopGraph) SetProcessContent(ctx context.Context, id int64, body string) error {
	g.held("content", id)
	g.mu.Lock()
	defer g.mu.Unlock()
	fail, silent := g.tick("content")
	if fail {
		return errors.New("outage")
	}
	if silent {
		return nil
	}
	return g.memGraph.SetProcessContent(ctx, id, body)
}

func (g *loopGraph) LinkProcessNodes(ctx context.Context, e process.Edge) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if fail, _ := g.tick("link"); fail {
		return errors.New("outage")
	}
	return g.memGraph.LinkProcessNodes(ctx, e)
}

func (g *loopGraph) RenameNode(_ context.Context, id int64, name string) error {
	g.held("rename", id)
	g.mu.Lock()
	defer g.mu.Unlock()
	if fail, _ := g.tick("rename"); fail {
		return errors.New("outage")
	}
	n := g.nodes[id]
	n.Name = name
	g.nodes[id] = n
	return nil
}

func (g *loopGraph) DiscardNode(_ context.Context, id int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if fail, _ := g.tick("discard"); fail {
		return errors.New("outage")
	}
	delete(g.nodes, id)
	g.discarded = append(g.discarded, id)
	return nil
}

func (g *loopGraph) ListLoops(_ context.Context, q workflow.LoopQuery) (workflow.LoopPage, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if fail, _ := g.tick("list"); fail {
		return workflow.LoopPage{}, errors.New("outage")
	}
	var rows []workflow.LoopRow
	for _, n := range g.nodes {
		if n.Type == workflow.LoopNodeType && n.RootNodeID == q.Root && (q.Name == "" || n.Name == q.Name || g.fuzzy && strings.HasPrefix(n.Name, q.Name)) {
			rows = append(rows, workflow.LoopRow{ID: n.ID, Name: n.Name, Content: n.Content})
		}
	}
	slices.SortFunc(rows, func(a, b workflow.LoopRow) int { return int(b.ID - a.ID) })
	if g.ascending {
		slices.Reverse(rows)
	}
	size := q.Count
	if g.pageCap > 0 {
		size = min(size, g.pageCap)
	}
	start := min(q.Continue, len(rows))
	end := min(start+size, len(rows))
	page := workflow.LoopPage{Rows: rows[start:end]}
	if g.pageCap > 0 && end < len(rows) {
		page.Continue = &end
	}
	if g.stuck {
		page.Continue = &start
		if g.calls["list"] > 50 {
			return workflow.LoopPage{}, errors.New("spun")
		}
	}
	return page, nil
}

func (g *loopGraph) FindNodes(ctx context.Context, name, nodeType string) ([]loop.Anchor, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failFind {
		return nil, errors.New("outage")
	}
	return g.memGraph.FindNodes(ctx, name, nodeType)
}

func (g *loopGraph) ListProcesses(ctx context.Context, q workflow.ProcessQuery) (workflow.ProcessPage, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls["processes"]++
	if len(q.IDs) == 0 {
		return g.memGraph.ListProcesses(ctx, q)
	}
	var page workflow.ProcessPage
	for _, id := range slices.Backward(slices.Sorted(slices.Values(q.IDs))) {
		n, ok := g.nodes[id]
		if ok && n.Type == "process" && (q.Name == "" || n.Name == q.Name) && strings.HasPrefix(n.Name, q.Prefix) {
			page.Rows = append(page.Rows, workflow.ProcessRow{ID: id, Name: n.Name, Created: g.created[id], RootNodeID: n.RootNodeID})
		}
	}
	return page, nil
}

func (g *loopGraph) nodesNamed(name string) []int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	var ids []int64
	for id, n := range g.nodes {
		if n.Name == name {
			ids = append(ids, id)
		}
	}
	return ids
}

func (g *loopGraph) Links(ctx context.Context, id int64) ([]process.Edge, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.linked = append(g.linked, id)
	return g.memGraph.Links(ctx, id)
}

func (g *loopGraph) Node(ctx context.Context, id int64, f loop.Filter) (loop.Anchor, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.memGraph.Node(ctx, id, f)
}

func (g *loopGraph) snapshot() (map[int64]loop.Anchor, []process.Edge) {
	g.mu.Lock()
	defer g.mu.Unlock()
	nodes := map[int64]loop.Anchor{}
	for id, n := range g.nodes {
		nodes[id] = n
	}
	return nodes, slices.Clone(g.edges)
}

func newLoops(g *loopGraph, operatorRoots, operatorPins []int64) *workflow.Loops {
	reader := &workflow.Reader{Graph: g, Lister: g, OperatorRoots: operatorRoots, OperatorPins: operatorPins}
	return workflow.NewLoops(g, reader, loopRoot)
}

func retryBlueprint(t *testing.T) process.Blueprint {
	t.Helper()
	return clone(t, blueprintFixture(t, "workflow-retry"))
}

func raceAgainstHeldWrite(t *testing.T, g *loopGraph, op string, id int64, first, second func() error) (firstErr, secondErr error) {
	t.Helper()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	g.hold = func(heldOp string, heldID int64) {
		if heldOp == op && heldID == id {
			once.Do(func() {
				close(entered)
				<-release
			})
		}
	}
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	go func() { firstDone <- first() }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first write never reached the held write")
	}
	go func() { secondDone <- second() }()
	select {
	case secondErr = <-secondDone:
		secondDone = nil
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	firstErr = <-firstDone
	if secondDone != nil {
		secondErr = <-secondDone
	}
	return firstErr, secondErr
}
