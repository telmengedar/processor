package workflow_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

type linkCountingGraph struct {
	*loopGraph
	links int
}

func (g *linkCountingGraph) Links(ctx context.Context, id int64) ([]process.Edge, error) {
	g.links++
	return g.loopGraph.Links(ctx, id)
}

type forkedLoop struct {
	loopID, first, second, third int64
}

func forkedLoopIn(t *testing.T, g *loopGraph, name string) forkedLoop {
	t.Helper()
	loops := newLoops(g, nil, nil)
	ctx := context.Background()
	created := createLoop(t, loops, name, retryBlueprint(t))
	first := created.Revision.ID
	second, err := loops.Publish(ctx, created.Loop.ID, workflow.NewRevision{BaseRevision: first, Blueprint: retryBlueprint(t)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loops.SetCurrent(ctx, created.Loop.ID, workflow.CurrentChange{RevisionID: first, BaseRevision: second.Revision.ID}); err != nil {
		t.Fatal(err)
	}
	third, err := loops.Publish(ctx, created.Loop.ID, workflow.NewRevision{BaseRevision: first, Blueprint: retryBlueprint(t)})
	if err != nil {
		t.Fatal(err)
	}
	if len(third.Loop.History) != 3 || third.Loop.History[2].BasedOn != first || third.Loop.History[1].BasedOn != first {
		t.Fatalf("scenario broken, history %+v", third.Loop.History)
	}
	return forkedLoop{loopID: created.Loop.ID, first: first, second: second.Revision.ID, third: third.Revision.ID}
}

func reader(g *loopGraph) *workflow.Reader {
	return &workflow.Reader{Graph: g, Lister: g}
}

func TestRevisionOfALoopCarriesItsLoopPredecessorAndEverySuccessorAcrossAFork(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	want := map[int64]struct {
		predecessor int64
		successors  []int64
	}{f.first: {0, []int64{f.second, f.third}}, f.second: {f.first, []int64{}}, f.third: {f.first, []int64{}}}
	for id, expected := range want {
		revision, err := reader(g).Revision(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if revision.Loop != f.loopID || revision.Predecessor != expected.predecessor || !slices.Equal(revision.Successors, expected.successors) || revision.Successors == nil {
			t.Errorf("revision %d: loop %d predecessor %d successors %v", id, revision.Loop, revision.Predecessor, revision.Successors)
		}
	}
}

func TestRevisionOutsideEveryLoopCarriesNoLoopAndAnEmptySuccessorList(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	standalone := published(t, g.memGraph)
	revision, err := reader(g).Revision(context.Background(), standalone.ProcessID)
	if err != nil {
		t.Fatal(err)
	}
	if standalone.ProcessID == f.first || revision.Integrity.Status != "loadable" || revision.Loop != 0 || revision.Predecessor != 0 || revision.Successors == nil || len(revision.Successors) != 0 {
		t.Fatalf("%+v", revision)
	}
}

func TestEdgesThatContradictTheLoopBodiesDoNotChangeTheLineage(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	decoy := loop.Anchor{ID: 5000, Type: workflow.LoopNodeType, Name: "Decoy", Content: fmt.Sprintf(`{"description":"","current":%d,"history":[{"revision":%d,"name":"x","createdAt":"t"}]}`, f.second, f.second)}
	g.nodes[decoy.ID] = decoy
	g.nodes[5001] = loop.Anchor{ID: 5001, Type: "task", Name: "not a loop", Content: g.nodes[f.loopID].Content}
	g.edges = append(g.edges,
		process.Edge{Source: f.third, Target: f.second, LinkType: "Unidirectional", Context: "supersedes"},
		process.Edge{Source: f.first, Target: f.third, LinkType: "Unidirectional", Context: "supersedes"},
		process.Edge{Source: decoy.ID, Target: f.first, LinkType: "Unidirectional", Context: "revision"},
		process.Edge{Source: 5001, Target: f.first, LinkType: "Unidirectional", Context: "revision"},
		process.Edge{Source: 5002, Target: f.first, LinkType: "Unidirectional", Context: "revision"},
	)
	first, err := reader(g).Revision(context.Background(), f.first)
	if err != nil {
		t.Fatal(err)
	}
	second, err := reader(g).Revision(context.Background(), f.second)
	if err != nil {
		t.Fatal(err)
	}
	if first.Loop != f.loopID || first.Predecessor != 0 || !slices.Equal(first.Successors, []int64{f.second, f.third}) {
		t.Errorf("first revision followed an edge: %+v", first)
	}
	if second.Loop != f.loopID || second.Predecessor != f.first || len(second.Successors) != 0 {
		t.Errorf("second revision followed an edge: %+v", second)
	}
}

func TestEdgesFromALoopThatDoesNotListTheRevisionLeaveItOutsideEveryLoop(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	orphan := published(t, g.memGraph)
	g.edges = append(g.edges, process.Edge{Source: f.loopID, Target: orphan.ProcessID, LinkType: "Unidirectional", Context: "revision"}, process.Edge{Source: orphan.ProcessID, Target: f.first, LinkType: "Unidirectional", Context: "supersedes"})
	revision, err := reader(g).Revision(context.Background(), orphan.ProcessID)
	if err != nil {
		t.Fatal(err)
	}
	if revision.Loop != 0 || revision.Predecessor != 0 || len(revision.Successors) != 0 {
		t.Fatalf("%+v", revision)
	}
}

func TestNotLoadableRevisionOfALoopStillCarriesItsLineage(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	tampered := 0
	for id, n := range g.nodes {
		if n.RootNodeID == loopRoot && n.Type != "process" && n.Type != workflow.LoopNodeType {
			n.Content += " "
			g.nodes[id] = n
			tampered++
		}
	}
	if tampered == 0 {
		t.Fatal("scenario broken: no member was tampered with")
	}
	revision, err := reader(g).Revision(context.Background(), f.first)
	if err != nil {
		t.Fatal(err)
	}
	if revision.Integrity.Status != "not_loadable" || revision.Loop != f.loopID || len(revision.Successors) != 2 {
		t.Fatalf("scenario broken or lineage lost: %+v", revision)
	}
}

func TestListCarriesLoopAndSuccessorsPerRowWithOneLinkReadPerRowAndOneBodyReadPerLoopAndNoLoad(t *testing.T) {
	t.Parallel()
	g := &linkCountingGraph{loopGraph: newLoopGraph()}
	f := forkedLoopIn(t, g.loopGraph, "Chat")
	standalone := published(t, g.memGraph)
	g.rows = workflow.ProcessPage{Rows: []workflow.ProcessRow{{ID: standalone.ProcessID, Name: "Alone"}, {ID: f.third, Name: "r3"}, {ID: f.second, Name: "r2"}, {ID: f.first, Name: "r1"}}}
	g.reads = map[int64]int{}
	g.links = 0
	list, err := (&workflow.Reader{Graph: g, Lister: g}).List(context.Background(), workflow.ProcessQuery{Count: 4})
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]workflow.ProcessSummary{}
	for _, row := range list.Processes {
		got[row.ID] = row
	}
	if len(list.Processes) != 4 || got[standalone.ProcessID].Loop != 0 || got[standalone.ProcessID].Successors == nil || len(got[standalone.ProcessID].Successors) != 0 {
		t.Fatalf("outsider row wrong: %+v", list.Processes)
	}
	if got[f.first].Loop != f.loopID || !slices.Equal(got[f.first].Successors, []int64{f.second, f.third}) || got[f.second].Loop != f.loopID || len(got[f.second].Successors) != 0 {
		t.Fatalf("loop rows wrong: %+v", list.Processes)
	}
	if g.links != 4 || g.reads[f.loopID] != 1 {
		t.Fatalf("%d link reads for 4 rows, %d reads of the one loop body", g.links, g.reads[f.loopID])
	}
	for id, n := range g.reads {
		if id != f.loopID {
			t.Errorf("node %d was read %d times by a list", id, n)
		}
	}
}

func TestListOfALoopAnswersExactlyItsRevisionsNewestFirstAndPagesByCursor(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	other := forkedLoopIn(t, g, "Other")
	root := g.nodes[f.second]
	root.RootNodeID = 77
	g.nodes[f.second] = root
	r := &workflow.Reader{Graph: g, Lister: g, OperatorRoots: []int64{77}}
	g.rows = workflow.ProcessPage{Rows: []workflow.ProcessRow{{ID: 1, Name: "unfiltered row must not appear"}}}
	page, err := r.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Count: 2})
	if err != nil {
		t.Fatal(err)
	}
	ids := func(l workflow.ProcessList) []int64 {
		var out []int64
		for _, p := range l.Processes {
			out = append(out, p.ID)
		}
		return out
	}
	if other.loopID == f.loopID || !slices.Equal(ids(page), []int64{f.third, f.second}) || page.Continue == nil || *page.Continue != int(f.second) {
		t.Fatalf("first page %v continue %v", ids(page), page.Continue)
	}
	if !page.Processes[1].OperatorManaged || page.Processes[0].OperatorManaged || page.Processes[1].Loop != f.loopID || page.Processes[1].Name != "Chat \u00b7 r2" || page.Processes[1].Created == "" {
		t.Fatalf("row fields wrong: %+v", page.Processes)
	}
	rest, err := r.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Count: 2, Continue: *page.Continue})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids(rest), []int64{f.first}) || rest.Continue != nil || !slices.Equal(rest.Processes[0].Successors, []int64{f.second, f.third}) {
		t.Fatalf("last page %+v", rest)
	}
}

func TestListOfALoopAnswersLoopNotFoundForAMissingOrForeignNodeAndUnavailableOnAnOutage(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	r := reader(g)
	for _, id := range []int64{99999, f.first} {
		if _, err := r.List(context.Background(), workflow.ProcessQuery{Loop: id, Count: 5}); !errors.Is(err, workflow.ErrLoopNotFound) {
			t.Errorf("loop %d: %v", id, err)
		}
	}
	g.failOn = f.loopID
	if _, err := r.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Count: 5}); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("outage reading the loop: %v", err)
	}
	g.failOn = f.third
	if _, err := r.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Count: 5}); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("outage reading a revision: %v", err)
	}
}

func TestOutagesWhileReadingLineageAreNeverReportedAsNoLoop(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	r := reader(g)
	g.failOn = f.loopID
	if _, err := r.Revision(context.Background(), f.second); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("outage reading the owning loop for a revision: %v", err)
	}
	g.rows = workflow.ProcessPage{Rows: []workflow.ProcessRow{{ID: f.second}}}
	if _, err := r.List(context.Background(), workflow.ProcessQuery{Count: 1}); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("outage reading the owning loop for a list row: %v", err)
	}
	g.failOn = 0
	g.failLinks = true
	if _, err := r.List(context.Background(), workflow.ProcessQuery{Count: 1}); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("outage reading links for a list row: %v", err)
	}
}
