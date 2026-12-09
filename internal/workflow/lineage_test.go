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

type forkedLoop struct {
	reader                       *workflow.Reader
	loops                        *workflow.Loops
	loopID, first, second, third int64
}

func forkedLoopIn(t *testing.T, g *loopGraph, name string) forkedLoop {
	t.Helper()
	reader := &workflow.Reader{Graph: g, Lister: g}
	loops := workflow.NewLoops(g, reader, loopRoot)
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
	return forkedLoop{reader: reader, loops: loops, loopID: created.Loop.ID, first: first, second: second.Revision.ID, third: third.Revision.ID}
}

func idsOf(list workflow.ProcessList) []int64 {
	ids := []int64{}
	for _, row := range list.Processes {
		ids = append(ids, row.ID)
	}
	return ids
}

func plantLoop(g *loopGraph, id int64, root int64, history ...int64) {
	var records string
	for i, revision := range history {
		if i > 0 {
			records += ","
		}
		records += fmt.Sprintf(`{"revision":%d,"name":"x","createdAt":"2026-01-01T00:00:00Z"}`, revision)
	}
	g.nodes[id] = loop.Anchor{ID: id, Type: workflow.LoopNodeType, Name: fmt.Sprintf("Planted %d", id), RootNodeID: root, Content: fmt.Sprintf(`{"description":"","current":%d,"history":[%s]}`, history[0], records)}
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
		revision, err := f.reader.Revision(context.Background(), id)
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
	revision, err := f.reader.Revision(context.Background(), standalone.ProcessID)
	if err != nil {
		t.Fatal(err)
	}
	if standalone.ProcessID == f.first || revision.Integrity.Status != "loadable" || revision.Loop != 0 || revision.Predecessor != 0 || revision.Successors == nil || len(revision.Successors) != 0 {
		t.Fatalf("%+v", revision)
	}
}

func TestLineageFollowsTheBodiesWhateverEdgesClaimAndNeedsNoEdgeAtAll(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	standalone := published(t, g.memGraph).ProcessID
	plantLoop(g, 5000, loopRoot+1, f.first)
	g.nodes[5001] = loop.Anchor{ID: 5001, Type: "task", Name: "not a loop", Content: g.nodes[f.loopID].Content}
	decoys := []process.Edge{
		{Source: f.third, Target: f.second, LinkType: "Unidirectional", Context: "supersedes"},
		{Source: f.first, Target: f.third, LinkType: "Unidirectional", Context: "supersedes"},
		{Source: 5000, Target: f.first, LinkType: "Unidirectional", Context: "revision"},
		{Source: 5001, Target: f.first, LinkType: "Unidirectional", Context: "revision"},
		{Source: 5002, Target: f.first, LinkType: "Unidirectional", Context: "revision"},
		{Source: f.loopID, Target: standalone, LinkType: "Unidirectional", Context: "revision"},
	}
	g.edges = append(decoys, slices.DeleteFunc(slices.Clone(g.edges), func(e process.Edge) bool { return e.Context == "revision" })...)
	first, err := f.reader.Revision(context.Background(), f.first)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.reader.Revision(context.Background(), f.second)
	if err != nil {
		t.Fatal(err)
	}
	outsider, err := f.reader.Revision(context.Background(), standalone)
	if err != nil {
		t.Fatal(err)
	}
	if first.Loop != f.loopID || first.Predecessor != 0 || !slices.Equal(first.Successors, []int64{f.second, f.third}) {
		t.Errorf("first revision followed an edge or needed one: %+v", first)
	}
	if second.Loop != f.loopID || second.Predecessor != f.first || len(second.Successors) != 0 {
		t.Errorf("second revision followed an edge or needed one: %+v", second)
	}
	if outsider.Loop != 0 || outsider.Predecessor != 0 || len(outsider.Successors) != 0 {
		t.Errorf("an edge from a loop made a revision a member: %+v", outsider)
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
	revision, err := f.reader.Revision(context.Background(), f.first)
	if err != nil {
		t.Fatal(err)
	}
	if revision.Integrity.Status != "not_loadable" || revision.Loop != f.loopID || len(revision.Successors) != 2 {
		t.Fatalf("scenario broken or lineage lost: %+v", revision)
	}
}

func TestListCarriesLoopAndSuccessorsPerRow(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	standalone := published(t, g.memGraph)
	g.rows = workflow.ProcessPage{Rows: []workflow.ProcessRow{{ID: standalone.ProcessID, Name: "Alone"}, {ID: f.third, Name: "r3"}, {ID: f.second, Name: "r2"}, {ID: f.first, Name: "r1"}}}
	list, err := f.reader.List(context.Background(), workflow.ProcessQuery{Count: 4})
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
}

func TestListCostsOneListingPlusOneLoopPageWhateverTheRowsOrTheEdgesAndNeverReadsLinks(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	rows := make([]workflow.ProcessRow, 200)
	for i := range rows {
		rows[i] = workflow.ProcessRow{ID: int64(10000 + i), Name: "row"}
	}
	rows[0].ID = f.first
	g.rows = workflow.ProcessPage{Rows: rows}
	for i := 0; i < 600; i++ {
		g.edges = append(g.edges, process.Edge{Source: int64(20000 + i), Target: f.first, LinkType: "Unidirectional", Context: "ran"})
	}
	g.calls, g.linked = map[string]int{}, nil
	list, err := f.reader.List(context.Background(), workflow.ProcessQuery{Count: 200})
	if err != nil || len(list.Processes) != 200 || list.Processes[0].Loop != f.loopID {
		t.Fatalf("scenario broken: %d rows, %v", len(list.Processes), err)
	}
	if g.calls["processes"] != 1 || g.calls["list"] != 1 || len(g.linked) != 0 {
		t.Fatalf("%d process listings, %d loop listings, links read for %v", g.calls["processes"], g.calls["list"], g.linked)
	}
}

func TestReadAndAdoptionCostOneLoopListingAndAddNoLinkReadsForTheRevision(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	imported, err := process.Import(context.Background(), g, process.WorkflowRetryExample())
	if err != nil {
		t.Fatal(err)
	}
	standalone := imported.ProcessID
	for i := 0; i < 600; i++ {
		g.edges = append(g.edges, process.Edge{Source: int64(20000 + i), Target: standalone, LinkType: "Unidirectional", Context: "ran"})
	}
	plain := &workflow.Reader{Graph: g, Lister: g}
	g.linked = nil
	if _, err := plain.Revision(context.Background(), standalone); err != nil {
		t.Fatal(err)
	}
	withoutLineage := len(g.linked)
	g.calls, g.linked = map[string]int{}, nil
	if _, err := f.reader.Revision(context.Background(), standalone); err != nil {
		t.Fatal(err)
	}
	if g.calls["list"] != 1 || len(g.linked) != withoutLineage {
		t.Fatalf("a read made %d loop listings and %d link reads", g.calls["list"], len(g.linked))
	}
	g.calls, g.linked = map[string]int{}, nil
	if _, err := f.loops.Create(context.Background(), workflow.NewLoop{Name: "Adopter", Adopt: &standalone}); err != nil {
		t.Fatal(err)
	}
	if g.calls["list"] != 2 || slices.Contains(g.linked, standalone) {
		t.Fatalf("an adoption made %d loop listings, want the name check and the membership check, and read links of %v", g.calls["list"], g.linked)
	}
}

func TestListCostGrowsOnlyByLoopListingPages(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	for i := int64(0); i < 5; i++ {
		plantLoop(g, 3000+i, loopRoot, 9000+i)
	}
	g.pageCap = 2
	g.rows = workflow.ProcessPage{Rows: []workflow.ProcessRow{{ID: f.first, Name: "r1"}}}
	g.calls = map[string]int{}
	list, err := f.reader.List(context.Background(), workflow.ProcessQuery{Count: 1})
	if err != nil || list.Processes[0].Loop != f.loopID || g.calls["list"] != 3 {
		t.Fatalf("%v: %d loop listings for 6 loops at 2 per page", err, g.calls["list"])
	}
}

func TestLoopFilterRowsEqualTheUnfilteredRowsInNameAndCreatedForAdoptedAndRenamedRevisions(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	imported, err := process.Import(context.Background(), g, process.WorkflowRetryExample())
	if err != nil {
		t.Fatal(err)
	}
	adoptable := imported.ProcessID
	adopted, err := f.loops.Create(context.Background(), workflow.NewLoop{Name: "Adopter", Adopt: &adoptable})
	if err != nil {
		t.Fatal(err)
	}
	renamed := g.nodes[f.second]
	renamed.Name = "Renamed out of band"
	g.nodes[f.second] = renamed
	g.created = map[int64]string{f.first: "2026-11-30T10:00:00", f.second: "2026-11-30T11:00:00.123", f.third: "2026-11-30T12:00:00", adoptable: "2020-01-01T00:00:00"}
	var all []workflow.ProcessRow
	for _, id := range []int64{adoptable, f.third, f.second, f.first} {
		all = append(all, workflow.ProcessRow{ID: id, Name: g.nodes[id].Name, Created: g.created[id], RootNodeID: g.nodes[id].RootNodeID})
	}
	g.rows = workflow.ProcessPage{Rows: all}
	unfiltered, err := f.reader.List(context.Background(), workflow.ProcessQuery{Count: 10})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]workflow.ProcessSummary{}
	for _, row := range unfiltered.Processes {
		byID[row.ID] = row
	}
	for _, loopID := range []int64{f.loopID, adopted.Loop.ID} {
		filtered, err := f.reader.List(context.Background(), workflow.ProcessQuery{Loop: loopID, Count: 10})
		if err != nil || len(filtered.Processes) == 0 {
			t.Fatalf("scenario broken: %v %v", filtered, err)
		}
		for _, row := range filtered.Processes {
			if row.Name != byID[row.ID].Name || row.Created != byID[row.ID].Created || row.Created == "" {
				t.Errorf("revision %d: filtered %q %q, unfiltered %q %q", row.ID, row.Name, row.Created, byID[row.ID].Name, byID[row.ID].Created)
			}
		}
	}
	if byID[f.second].Name != "Renamed out of band" || adopted.Loop.History[0].CreatedAt == g.created[adoptable] {
		t.Fatalf("scenario broken: %+v", byID[f.second])
	}
}

func TestLoopFilterPagesByOffsetAndOnlyAFullPageWithMoreBehindItCarriesAContinuation(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	cases := []struct {
		count, offset int
		want          []int64
		next          int
	}{
		{3, 0, []int64{f.third, f.second, f.first}, -1},
		{2, 0, []int64{f.third, f.second}, 2},
		{2, 2, []int64{f.first}, -1},
		{1, 1, []int64{f.second}, 2},
		{4, 0, []int64{f.third, f.second, f.first}, -1},
		{2, 3, []int64{}, -1},
	}
	for _, c := range cases {
		page, err := f.reader.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Count: c.count, Continue: c.offset})
		if err != nil {
			t.Fatal(err)
		}
		next := -1
		if page.Continue != nil {
			next = *page.Continue
		}
		if !slices.Equal(idsOf(page), c.want) || next != c.next {
			t.Errorf("count %d offset %d: %v continue %d, want %v continue %d", c.count, c.offset, idsOf(page), next, c.want, c.next)
		}
	}
}

func TestLoopFilterAppliesTheNameFilterToo(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	both, err := f.reader.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Name: "Chat \u00b7 r2", Count: 10})
	if err != nil || !slices.Equal(idsOf(both), []int64{f.second}) {
		t.Fatalf("name inside the loop: %v %v", idsOf(both), err)
	}
	none, err := f.reader.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Name: "Other \u00b7 r1", Count: 10})
	if err != nil || len(none.Processes) != 0 {
		t.Fatalf("name outside the loop: %v %v", idsOf(none), err)
	}
	prefixed, err := f.reader.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Prefix: "Chat ", Count: 10})
	if err != nil || len(prefixed.Processes) != 3 {
		t.Fatalf("prefix: %v %v", idsOf(prefixed), err)
	}
}

func TestLoopFilterOmitsRevisionsWhoseNodeIsMissingOrNotAProcessAndTheirReadIsNotFound(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	delete(g.nodes, f.second)
	g.nodes[6000] = loop.Anchor{ID: 6000, Type: "task", Name: "not a process"}
	plantLoop(g, 6001, loopRoot, 6000, f.third+1000)
	page, err := f.reader.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Count: 10})
	if err != nil || !slices.Equal(idsOf(page), []int64{f.third, f.first}) {
		t.Fatalf("%v %v", idsOf(page), err)
	}
	planted, err := f.reader.List(context.Background(), workflow.ProcessQuery{Loop: 6001, Count: 10})
	if err != nil || len(planted.Processes) != 0 {
		t.Fatalf("a task node or a missing node became a row: %v %v", idsOf(planted), err)
	}
	for _, id := range []int64{f.second, 6000} {
		if _, err := f.reader.Revision(context.Background(), id); !errors.Is(err, workflow.ErrNotFound) {
			t.Errorf("revision %d: %v", id, err)
		}
	}
}

func TestLoopFilterOfAnythingThatIsNotAListedLoopIsLoopNotFound(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	plantLoop(g, 7000, loopRoot+1, f.first)
	g.nodes[7001] = loop.Anchor{ID: 7001, Type: workflow.LoopNodeType, Name: "Broken", RootNodeID: loopRoot, Content: "not json"}
	for _, id := range []int64{99999, f.first, 7000, 7001} {
		if _, err := f.reader.List(context.Background(), workflow.ProcessQuery{Loop: id, Count: 5}); !errors.Is(err, workflow.ErrLoopNotFound) {
			t.Errorf("loop %d: %v", id, err)
		}
	}
}

func TestAnOutageOfTheLoopListingIsUnavailableOnEveryRouteThatBuildsTheIndex(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	g.rows = workflow.ProcessPage{Rows: []workflow.ProcessRow{{ID: f.second}}}
	calls := map[string]func() error{
		"revision": func() error { _, err := f.reader.Revision(context.Background(), f.second); return err },
		"list": func() error {
			_, err := f.reader.List(context.Background(), workflow.ProcessQuery{Count: 1})
			return err
		},
		"filter": func() error {
			_, err := f.reader.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Count: 1})
			return err
		},
	}
	for name, call := range calls {
		g.calls = map[string]int{}
		g.failAt = map[string]int{"list": 1}
		if err := call(); !errors.Is(err, workflow.ErrGraphUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
	}
	g.failAt = map[string]int{}
	g.stuck, g.pageCap, g.calls = true, 1, map[string]int{}
	if _, err := f.reader.List(context.Background(), workflow.ProcessQuery{Count: 1}); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Errorf("a listing cursor that does not advance: %v", err)
	}
}

func TestADuplicateMembershipResolvesToTheLowestLoopWhateverTheListingOrderAndAdoptionIsRefused(t *testing.T) {
	t.Parallel()
	for _, ascending := range []bool{false, true} {
		g := newLoopGraph()
		g.ascending = ascending
		f := forkedLoopIn(t, g, "Chat")
		plantLoop(g, 50, loopRoot, f.second)
		plantLoop(g, 9000, loopRoot, f.second, f.first)
		revision, err := f.reader.Revision(context.Background(), f.second)
		if err != nil || revision.Loop != 50 {
			t.Fatalf("ascending %v: read owner %d, %v", ascending, revision.Loop, err)
		}
		g.rows = workflow.ProcessPage{Rows: []workflow.ProcessRow{{ID: f.second}, {ID: f.first}}}
		list, err := f.reader.List(context.Background(), workflow.ProcessQuery{Count: 2})
		if err != nil || list.Processes[0].Loop != 50 || list.Processes[1].Loop != f.loopID {
			t.Fatalf("ascending %v: list %+v %v", ascending, list.Processes, err)
		}
		filtered, err := f.reader.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Count: 5})
		if err != nil || slices.Contains(idsOf(filtered), f.second) {
			t.Fatalf("ascending %v: the losing loop lists the revision: %v %v", ascending, idsOf(filtered), err)
		}
		adopt := f.second
		_, err = f.loops.Create(context.Background(), workflow.NewLoop{Name: "Adopter", Adopt: &adopt})
		var owned *workflow.RevisionInLoop
		if !errors.As(err, &owned) || owned.Loop != 50 {
			t.Fatalf("ascending %v: adoption %v", ascending, err)
		}
	}
}

func TestTheReaderOfTheLoopServiceReadsTheBodiesTheServiceWritesAndWithoutOneNoRowHasALoop(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	plain := &workflow.Reader{Graph: g, Lister: g}
	g.rows = workflow.ProcessPage{Rows: []workflow.ProcessRow{{ID: f.first}}}
	with, err := f.reader.List(context.Background(), workflow.ProcessQuery{Count: 1})
	if err != nil || with.Processes[0].Loop != f.loopID || len(with.Processes[0].Successors) != 2 {
		t.Fatalf("%+v %v", with, err)
	}
	without, err := plain.List(context.Background(), workflow.ProcessQuery{Count: 1})
	if err != nil || without.Processes[0].Loop != 0 || without.Processes[0].Successors == nil || len(without.Processes[0].Successors) != 0 {
		t.Fatalf("%+v %v", without, err)
	}
	if _, err := plain.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Count: 1}); !errors.Is(err, workflow.ErrLoopNotFound) {
		t.Fatalf("a reader without the loop service listed a loop: %v", err)
	}
	revision, err := plain.Revision(context.Background(), f.first)
	if err != nil || revision.Loop != 0 {
		t.Fatalf("%+v %v", revision, err)
	}
}

func TestListPastTheEndOfALoopAnswersAnEmptyPageWithoutAskingTheGraphForAnUnrestrictedListing(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	g.rows = workflow.ProcessPage{Rows: []workflow.ProcessRow{{ID: 7, Name: "Unrelated"}, {ID: 8, Name: "Other"}}}
	unrestricted, err := f.reader.List(context.Background(), workflow.ProcessQuery{Count: 5})
	if err != nil || len(unrestricted.Processes) != 2 || g.calls["processes"] != 1 {
		t.Fatalf("scenario broken: unrestricted listing %+v %v after %d graph listings", unrestricted, err, g.calls["processes"])
	}
	past, err := f.reader.List(context.Background(), workflow.ProcessQuery{Loop: f.loopID, Count: 5, Continue: 3})
	if err != nil || past.Processes == nil || len(past.Processes) != 0 || past.Continue != nil {
		t.Fatalf("a page past the end of the loop listed %+v %v", past, err)
	}
	if g.calls["processes"] != 1 {
		t.Fatalf("a page past the end of the loop asked the graph for %d more listings", g.calls["processes"]-1)
	}
}

func TestListStopsAtTheFirstRepeatedLoopCursorInsteadOfFollowingItUntilTheGraphFails(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	f := forkedLoopIn(t, g, "Chat")
	g.stuck, g.pageCap, g.calls = true, 1, map[string]int{}
	_, err := f.reader.List(context.Background(), workflow.ProcessQuery{Count: 1})
	if !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("a loop listing cursor that does not advance: %v", err)
	}
	if g.calls["list"] < 2 || g.calls["list"] > 3 {
		t.Fatalf("the loop listing was followed %d times, want the cursor refused on its first repeat", g.calls["list"])
	}
}
