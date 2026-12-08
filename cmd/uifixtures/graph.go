package main

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

var errOutage = errors.New("fixture outage")

const runSpacing = 70 * time.Minute

var epoch = time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)

type memGraph struct {
	mu      sync.Mutex
	nodes   map[int64]loop.Anchor
	created map[int64]time.Time
	edges   []process.Edge
	runs    []workflow.RunRow
	runIDs  []int64
	next    int64
	lossy   bool
}

func newMemGraph() *memGraph {
	return &memGraph{nodes: map[int64]loop.Anchor{}, created: map[int64]time.Time{}, next: 100}
}

func (g *memGraph) allocate(t, name string) int64 {
	g.next++
	g.nodes[g.next] = loop.Anchor{ID: g.next, Type: t, Name: name}
	g.created[g.next] = epoch.Add(time.Duration(g.next) * time.Minute)
	return g.next
}

func (g *memGraph) Node(_ context.Context, id int64, _ loop.Filter) (loop.Anchor, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	n, ok := g.nodes[id]
	return n, ok, nil
}

func (g *memGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return nil, nil
}

func (g *memGraph) FindNodes(context.Context, string, string) ([]loop.Anchor, error) {
	return nil, nil
}

func (g *memGraph) Links(_ context.Context, id int64) ([]process.Edge, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	edges := []process.Edge{}
	for _, e := range g.edges {
		if e.Source == id || e.Target == id {
			edges = append(edges, e)
		}
	}
	return edges, nil
}

func (g *memGraph) CreateProcessNode(_ context.Context, t, name string) (int64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.allocate(t, name), nil
}

func (g *memGraph) SetProcessContent(_ context.Context, id int64, body string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := g.nodes[id]
	n.Content = body
	g.nodes[id] = n
	return nil
}

func (g *memGraph) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	return g.SetProcessContent(ctx, id, body)
}

func (g *memGraph) LinkProcessNodes(_ context.Context, e process.Edge) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.edges = append(g.edges, e)
	return nil
}

func (g *memGraph) ListProcesses(_ context.Context, q workflow.ProcessQuery) (workflow.ProcessPage, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	ids := make([]int64, 0, len(g.nodes))
	for id, n := range g.nodes {
		if n.Type == "process" && (q.Name == "" || n.Name == q.Name) && strings.HasPrefix(n.Name, q.Prefix) && (q.Continue == 0 || id < int64(q.Continue)) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] > ids[j] })
	var page workflow.ProcessPage
	for i, id := range ids {
		if i == q.Count {
			next := int(ids[i-1])
			page.Continue = &next
			break
		}
		n := g.nodes[id]
		page.Rows = append(page.Rows, workflow.ProcessRow{ID: id, Name: n.Name, Created: g.created[id].Format(time.RFC3339), RootNodeID: n.RootNodeID})
	}
	return page, nil
}

func (g *memGraph) WriteProcessRun(_ context.Context, run workflow.RunWrite) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lossy && len(g.runs) == 0 {
		g.lossy = false
		return errOutage
	}
	id := g.allocate("process-run", run.Name)
	g.created[id] = epoch.Add(time.Duration(len(g.runs)+1) * runSpacing)
	g.runs = append(g.runs, workflow.RunRow{Name: run.Name, Content: string(run.Content), Status: run.Status})
	g.runIDs = append(g.runIDs, id)
	g.edges = append(g.edges, process.Edge{Source: id, Target: run.Process, LinkType: "Unidirectional"})
	return nil
}

func (g *memGraph) ListProcessRuns(_ context.Context, q workflow.RunQuery) (workflow.RunPage, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var page workflow.RunPage
	var last int64
	for i := len(g.runs) - 1; i >= 0; i-- {
		id, row := g.runIDs[i], g.runs[i]
		if q.Continue > 0 && id >= int64(q.Continue) || q.Name != "" && row.Name != q.Name || !g.matches(q, id, row) {
			continue
		}
		if len(page.Rows) == q.Count {
			next := int(last)
			page.Continue = &next
			break
		}
		page.Rows = append(page.Rows, row)
		last = id
	}
	return page, nil
}

func (g *memGraph) matches(q workflow.RunQuery, id int64, row workflow.RunRow) bool {
	if q.Status != "" && (q.Status == workflow.StatusUnknown && row.Status != "" || q.Status != workflow.StatusUnknown && row.Status != q.Status) {
		return false
	}
	if !inWindow(g.created[id], q.From, q.To) {
		return false
	}
	if q.Process == 0 {
		return true
	}
	for _, e := range g.edges {
		if e.Source == id && e.Target == q.Process {
			return true
		}
	}
	return false
}

// inWindow applies the creation window the way the DiVoid store does: from is inclusive, to is exclusive, and an empty bound is open.
func inWindow(created time.Time, from, to string) bool {
	if from != "" {
		if bound, err := time.Parse(time.RFC3339, from); err == nil && created.Before(bound) {
			return false
		}
	}
	if to != "" {
		if bound, err := time.Parse(time.RFC3339, to); err == nil && !created.Before(bound) {
			return false
		}
	}
	return true
}
