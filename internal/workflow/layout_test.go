package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

type layoutFixture struct {
	g       *loopGraph
	loops   *workflow.Loops
	reader  *workflow.Reader
	created workflow.Published
}

func newLayoutFixture(t *testing.T) layoutFixture {
	t.Helper()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	return layoutFixture{g: g, loops: loops, reader: &workflow.Reader{Graph: g, Lister: g}, created: createLoop(t, loops, "Chat", retryBlueprint(t))}
}

func (f layoutFixture) layoutNodes() []int64 {
	nodes, _ := f.g.snapshot()
	var ids []int64
	for id, n := range nodes {
		if n.Type == workflow.LayoutNodeType {
			ids = append(ids, id)
		}
	}
	return ids
}

func (f layoutFixture) exported(t *testing.T, revision int64) map[string]process.Position {
	t.Helper()
	read, err := f.reader.Revision(context.Background(), revision)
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

func layoutOf(entries map[string]process.Position) workflow.Layout {
	return workflow.Layout{Positions: entries}
}

type anchoringGraph struct {
	*loopGraph
	xy   map[int64]process.Position
	seed string
}

func (g *anchoringGraph) CreateRootedNode(ctx context.Context, root int64, nodeType, name string) (int64, error) {
	id, err := g.loopGraph.CreateRootedNode(ctx, root, nodeType, name)
	if err == nil && name == g.seed {
		g.xy[id] = process.Position{X: float64(id) + 1000.5, Y: 2000.5}
	}
	return id, err
}

func (g *anchoringGraph) CreateProcessNode(ctx context.Context, nodeType, name string) (int64, error) {
	return g.CreateRootedNode(ctx, 0, nodeType, name)
}

func (g *anchoringGraph) LinkProcessNodes(ctx context.Context, e process.Edge) error {
	if err := g.loopGraph.LinkProcessNodes(ctx, e); err != nil {
		return err
	}
	source, target := g.xy[e.Source], g.xy[e.Target]
	switch {
	case source == (process.Position{}) && target != (process.Position{}):
		g.xy[e.Source] = process.Position{X: target.X + 200, Y: target.Y}
	case target == (process.Position{}) && source != (process.Position{}):
		g.xy[e.Target] = process.Position{X: source.X + 200, Y: source.Y}
	}
	return nil
}

func anchoredLoops(t *testing.T) (*anchoringGraph, *workflow.Loops, *workflow.Reader) {
	t.Helper()
	g := &anchoringGraph{loopGraph: newLoopGraph(), xy: map[int64]process.Position{}, seed: "attempt"}
	reader := &workflow.Reader{Graph: g, Lister: g}
	return g, workflow.NewLoops(g, reader, loopRoot), reader
}

func TestMembersThatTheGraphPlacedItselfReadAsUnplacedWhenTheLayoutHoldsNoEntryForThem(t *testing.T) {
	t.Parallel()
	g, loops, reader := anchoredLoops(t)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	moved := 0
	for _, id := range created.Members {
		if g.xy[id] != (process.Position{}) {
			moved++
		}
	}
	read, err := reader.Revision(context.Background(), created.Revision.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moved < 3 {
		t.Fatalf("scenario broken: the graph placed only %d members", moved)
	}
	for _, node := range read.Blueprint.Nodes {
		if node.Position != nil {
			t.Errorf("%s reads as placed at %v with no layout entry", node.Symbol, *node.Position)
		}
	}
}

func TestPublishingPositionsOnSomeNodesExportsExactlyThoseNodesNotTheirNeighbours(t *testing.T) {
	t.Parallel()
	g, loops, reader := anchoredLoops(t)
	b := retryBlueprint(t)
	nodeOf(&b, "attempt").Position = &process.Position{X: 5, Y: 6}
	nodeOf(&b, "finish").Position = &process.Position{X: 0, Y: 0}
	created := createLoop(t, loops, "Chat", b)
	neighbour := created.Members["check"]
	if g.xy[neighbour] == (process.Position{}) {
		t.Fatal("scenario broken: the graph did not place a neighbour of a placed member")
	}
	read, err := reader.Revision(context.Background(), created.Revision.ID)
	if err != nil {
		t.Fatal(err)
	}
	placed := map[string]process.Position{}
	for _, node := range read.Blueprint.Nodes {
		if node.Position != nil {
			placed[node.Symbol] = *node.Position
		}
	}
	if len(placed) != 2 || placed["attempt"] != (process.Position{X: 5, Y: 6}) || placed["finish"] != (process.Position{}) {
		t.Fatalf("exported %v", placed)
	}
}

func TestASymbolPlacedAtZeroZeroReadsBackAsPlacedAtZeroZero(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t)
	stored, err := f.loops.SetLayout(context.Background(), f.created.Revision.ID, layoutOf(map[string]process.Position{"attempt": {}}))
	if err != nil {
		t.Fatal(err)
	}
	placed, ok := stored.Positions["attempt"]
	exported := f.exported(t, f.created.Revision.ID)
	if _, exportedOK := exported["attempt"]; !ok || placed != (process.Position{}) || !exportedOK || len(exported) != 1 {
		t.Fatalf("returned %v exported %v", stored.Positions, exported)
	}
}

func TestSettingALayoutReplacesTheWholeLayoutAndAnEmptyMapUnplacesEverySymbol(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t)
	id := f.created.Revision.ID
	if _, err := f.loops.SetLayout(context.Background(), id, layoutOf(map[string]process.Position{"attempt": {X: 1, Y: 2}, "check": {X: 3, Y: 4}})); err != nil {
		t.Fatal(err)
	}
	if len(f.exported(t, id)) != 2 {
		t.Fatal("scenario broken: the first layout was not stored")
	}
	replaced, err := f.loops.SetLayout(context.Background(), id, layoutOf(map[string]process.Position{"check": {X: 30, Y: 40}}))
	if err != nil || len(replaced.Positions) != 1 || replaced.Positions["check"] != (process.Position{X: 30, Y: 40}) {
		t.Fatalf("returned %v %v", replaced.Positions, err)
	}
	if exported := f.exported(t, id); len(exported) != 1 || exported["check"] != (process.Position{X: 30, Y: 40}) {
		t.Fatalf("exported %v", exported)
	}
	cleared, err := f.loops.SetLayout(context.Background(), id, layoutOf(map[string]process.Position{}))
	if err != nil || cleared.Positions == nil || len(cleared.Positions) != 0 || len(f.exported(t, id)) != 0 || len(f.layoutNodes()) != 1 {
		t.Fatalf("returned %v %v exported %v with %d layout nodes", cleared.Positions, err, f.exported(t, id), len(f.layoutNodes()))
	}
}

func TestClearingTheLayoutOfARevisionThatHasNoneCreatesNoNode(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t)
	stored, err := f.loops.SetLayout(context.Background(), f.created.Revision.ID, layoutOf(map[string]process.Position{}))
	if err != nil || len(stored.Positions) != 0 || len(f.layoutNodes()) != 0 {
		t.Fatalf("returned %v %v with %d layout nodes", stored.Positions, err, len(f.layoutNodes()))
	}
}

func TestAFailedLayoutWriteLeavesThePreviousLayoutReadableAndUnchanged(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t)
	id := f.created.Revision.ID
	before := layoutOf(map[string]process.Position{"attempt": {X: 1, Y: 2}, "check": {X: 3, Y: 4}})
	if _, err := f.loops.SetLayout(context.Background(), id, before); err != nil {
		t.Fatal(err)
	}
	f.g.failAt["content"] = f.g.calls["content"] + 1
	_, err := f.loops.SetLayout(context.Background(), id, layoutOf(map[string]process.Position{"retry": {X: 9, Y: 9}}))
	if !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("got %v", err)
	}
	if exported := f.exported(t, id); !maps.Equal(exported, before.Positions) || len(f.layoutNodes()) != 1 {
		t.Fatalf("exported %v with %d layout nodes", exported, len(f.layoutNodes()))
	}
}

func TestAFailedFirstLayoutWriteLeavesNoLayoutNodeBehind(t *testing.T) {
	t.Parallel()
	for name, op := range map[string]string{"content": "content", "link": "link"} {
		f := newLayoutFixture(t)
		f.g.failAt[op] = f.g.calls[op] + 1
		_, err := f.loops.SetLayout(context.Background(), f.created.Revision.ID, layoutOf(map[string]process.Position{"attempt": {X: 1, Y: 2}}))
		if !errors.Is(err, workflow.ErrGraphUnavailable) || len(f.layoutNodes()) != 0 || len(f.exported(t, f.created.Revision.ID)) != 0 || len(f.g.discarded) != 1 {
			t.Errorf("%s: %v with %d layout nodes, discarded %v", name, err, len(f.layoutNodes()), f.g.discarded)
		}
	}
}

func TestALayoutWriteChangesNoMemberContentHashOrMemberEdgeAndLinksOnlyTheRevisionRoot(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t)
	id := f.created.Revision.ID
	nodesBefore, edgesBefore := f.g.snapshot()
	checked, err := f.reader.Check(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.loops.SetLayout(context.Background(), id, layoutOf(map[string]process.Position{"attempt": {X: 1, Y: 2}, "check": {X: 3, Y: 4}})); err != nil {
		t.Fatal(err)
	}
	nodesAfter, edgesAfter := f.g.snapshot()
	for nodeID, node := range nodesBefore {
		if nodesAfter[nodeID] != node {
			t.Errorf("node %d changed: %+v became %+v", nodeID, node, nodesAfter[nodeID])
		}
	}
	added := edgesAfter[len(edgesBefore):]
	layout := f.layoutNodes()
	if !slices.Equal(edgesAfter[:len(edgesBefore)], edgesBefore) || len(layout) != 1 || len(added) != 1 || !hasEdge(added, layout[0], id, "layout-of") {
		t.Fatalf("added edges %+v for layout nodes %v", added, layout)
	}
	after, err := f.reader.Check(context.Background(), id)
	if err != nil || after.Integrity.Status != "loadable" || after.Process.Hash != checked.Process.Hash {
		t.Fatalf("after: %+v %v", after, err)
	}
	if _, err := process.Load(context.Background(), f.g, process.Request{ProcessID: id}); err != nil {
		t.Fatal(err)
	}
}

func TestTwoFirstLayoutWritesForOneRevisionLeaveExactlyOneLayoutNode(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t)
	id := f.created.Revision.ID
	write := func(x float64) func() error {
		return func() error {
			_, err := f.loops.SetLayout(context.Background(), id, layoutOf(map[string]process.Position{"attempt": {X: x, Y: x}}))
			return err
		}
	}
	firstErr, secondErr := raceAgainstHeldWrite(t, f.g, "content", f.g.next, write(1), write(2))
	if firstErr != nil || secondErr != nil || len(f.layoutNodes()) != 1 {
		t.Fatalf("%v %v with %d layout nodes", firstErr, secondErr, len(f.layoutNodes()))
	}
}

func TestAReadResolvesSeveralLayoutNodesToTheLowestIdWhateverTheLinkOrder(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t)
	id := f.created.Revision.ID
	member := f.created.Members["attempt"]
	made := func(x float64) int64 {
		node, err := f.g.CreateRootedNode(context.Background(), loopRoot, workflow.LayoutNodeType, "layout")
		if err != nil {
			t.Fatal(err)
		}
		content, _ := json.Marshal(map[string]any{"version": 1, "positions": map[int64]process.Position{member: {X: x, Y: x}}})
		if err := f.g.SetProcessContent(context.Background(), node, string(content)); err != nil {
			t.Fatal(err)
		}
		return node
	}
	lowest, higher := made(1), made(2)
	for _, node := range []int64{higher, lowest} {
		if err := f.g.LinkProcessNodes(context.Background(), process.Edge{Source: node, Target: id, LinkType: "Unidirectional", Context: "layout-of"}); err != nil {
			t.Fatal(err)
		}
	}
	if lowest >= higher || len(f.layoutNodes()) != 2 {
		t.Fatalf("scenario broken: nodes %d and %d", lowest, higher)
	}
	if exported := f.exported(t, id); len(exported) != 1 || exported["attempt"] != (process.Position{X: 1, Y: 1}) {
		t.Fatalf("exported %v", exported)
	}
}

func TestAnUnreadableLayoutBodyReadsAsNoPositions(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t)
	node, _ := f.g.CreateRootedNode(context.Background(), loopRoot, workflow.LayoutNodeType, "layout")
	if err := f.g.SetProcessContent(context.Background(), node, "not JSON"); err != nil {
		t.Fatal(err)
	}
	if err := f.g.LinkProcessNodes(context.Background(), process.Edge{Source: node, Target: f.created.Revision.ID, LinkType: "Unidirectional", Context: "layout-of"}); err != nil {
		t.Fatal(err)
	}
	if len(f.layoutNodes()) != 1 || len(f.exported(t, f.created.Revision.ID)) != 0 {
		t.Fatal("an unreadable layout produced positions")
	}
}

func TestLayoutWritesAreRefusedForAnUnknownSymbolAnOperatorManagedRevisionAnUnloadableRevisionAndAMissingProcess(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t)
	id := f.created.Revision.ID
	request := layoutOf(map[string]process.Position{"attempt": {X: 1, Y: 1}, "nowhere": {X: 2, Y: 2}})
	var unknown *workflow.UnknownSymbol
	if _, err := f.loops.SetLayout(context.Background(), id, request); !errors.As(err, &unknown) || unknown.Symbol != "nowhere" || len(f.layoutNodes()) != 0 {
		t.Fatalf("unknown symbol: %v with %d layout nodes", err, len(f.layoutNodes()))
	}
	if _, err := f.loops.SetLayout(context.Background(), 999999, request); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	managed := newLoops(f.g, nil, []int64{id})
	if _, err := managed.SetLayout(context.Background(), id, layoutOf(map[string]process.Position{"attempt": {X: 1, Y: 1}})); !errors.Is(err, workflow.ErrOperatorManaged) || len(f.layoutNodes()) != 0 {
		t.Fatalf("operator managed: %v with %d layout nodes", err, len(f.layoutNodes()))
	}
	attempt := f.g.nodes[f.created.Members["attempt"]]
	attempt.Content += " "
	f.g.nodes[attempt.ID] = attempt
	var rejected *workflow.Rejected
	if _, err := f.loops.SetLayout(context.Background(), id, layoutOf(map[string]process.Position{"attempt": {X: 1, Y: 1}})); !errors.As(err, &rejected) || len(f.layoutNodes()) != 0 {
		t.Fatalf("unloadable: %v with %d layout nodes", err, len(f.layoutNodes()))
	}
}

func TestAPublicationWhoseLayoutWriteFailsIsIncompleteAndTheLoopIsNotCreated(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	b := retryBlueprint(t)
	nodeOf(&b, "attempt").Position = &process.Position{X: 1, Y: 2}
	g.failAt["link"] = len(b.Edges) + 1
	_, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Chat", Blueprint: &b})
	var incomplete *workflow.PublicationFailure
	if !errors.As(err, &incomplete) || incomplete.Unverified || len(incomplete.Allocated) != len(b.Nodes)+1 {
		t.Fatalf("got %v", err)
	}
	nodes, _ := g.snapshot()
	for _, n := range nodes {
		if n.Type == workflow.LoopNodeType || n.Type == workflow.LayoutNodeType {
			t.Errorf("a %s node was left behind", n.Type)
		}
	}
}

func TestAPublicationWithoutPositionsWritesNoLayoutNode(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t)
	if len(f.layoutNodes()) != 0 || len(f.exported(t, f.created.Revision.ID)) != 0 {
		t.Fatal("a layout appeared without any position")
	}
}

func TestPositionsOfUnchangedSymbolsSurviveExportEditPublishExport(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	reader := &workflow.Reader{Graph: g, Lister: g}
	first := retryBlueprint(t)
	for i := range first.Nodes {
		first.Nodes[i].Position = &process.Position{X: float64(10 * i), Y: float64(-3 * i)}
	}
	created := createLoop(t, loops, "Chat", first)
	exported, err := reader.Revision(context.Background(), created.Revision.ID)
	if err != nil {
		t.Fatal(err)
	}
	edit := *exported.Blueprint
	edit.Nodes = slices.Clone(edit.Nodes)
	byName := func(symbol string) int {
		return slices.IndexFunc(edit.Nodes, func(n process.DraftNode) bool { return n.Symbol == symbol })
	}
	edit.Nodes[byName("attempt")].Position = &process.Position{X: 999, Y: 888}
	published, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: edit})
	if err != nil {
		t.Fatal(err)
	}
	again, err := reader.Revision(context.Background(), published.Revision.ID)
	if err != nil {
		t.Fatal(err)
	}
	if published.Revision.ID == created.Revision.ID || len(again.Blueprint.Nodes) != len(first.Nodes) {
		t.Fatalf("scenario broken: %d nodes, revisions %d and %d", len(again.Blueprint.Nodes), created.Revision.ID, published.Revision.ID)
	}
	for _, node := range again.Blueprint.Nodes {
		want := *edit.Nodes[byName(node.Symbol)].Position
		if node.Position == nil || *node.Position != want {
			t.Errorf("%s exported at %v, want %v", node.Symbol, node.Position, want)
		}
	}
	old, err := reader.Revision(context.Background(), created.Revision.ID)
	if err != nil || *old.Blueprint.Nodes[byName("attempt")].Position != *first.Nodes[byName("attempt")].Position {
		t.Fatalf("the base revision's layout moved: %+v %v", old.Blueprint.Nodes[byName("attempt")].Position, err)
	}
}

func TestAdoptingARevisionWhoseRootCarriesALayoutNodeIsNotRefusedAsOwned(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	p, err := process.Import(context.Background(), g, process.WorkflowRetryExample())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loops.SetLayout(context.Background(), p.ProcessID, layoutOf(map[string]process.Position{"attempt": {X: 1, Y: 1}})); err != nil {
		t.Fatal(err)
	}
	_, edges := g.snapshot()
	if !slices.ContainsFunc(edges, func(e process.Edge) bool { return e.Target == p.ProcessID && e.Context == "layout-of" }) {
		t.Fatal("scenario broken: no layout node is linked to the root")
	}
	adopted, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Adopted", Adopt: &p.ProcessID})
	if err != nil || adopted.Loop.Current.ID != p.ProcessID || adopted.Loop.Integrity.Status != "loadable" {
		t.Fatalf("%+v %v", adopted, err)
	}
}

type linkedRuns struct{ rows []workflow.RunRow }

func (s *linkedRuns) WriteProcessRun(_ context.Context, run workflow.RunWrite) error {
	s.rows = append(s.rows, workflow.RunRow{Name: run.Name, Content: string(run.Content), Status: run.Status})
	return nil
}

func (s *linkedRuns) ListProcessRuns(context.Context, workflow.RunQuery) (workflow.RunPage, error) {
	return workflow.RunPage{Rows: s.rows}, nil
}

func TestTheRunListDropsARowThatIsNotARunRecordEvenWhenTheStoreReturnsALayoutBody(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t)
	if _, err := f.loops.SetLayout(context.Background(), f.created.Revision.ID, layoutOf(map[string]process.Position{"attempt": {X: 1, Y: 1}})); err != nil {
		t.Fatal(err)
	}
	nodes, _ := f.g.snapshot()
	store := &linkedRuns{}
	runs := workflow.NewRuns(store, loopRoot, nil)
	runs.Record(workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaWorkflow, Request: process.Request{ProcessID: f.created.Revision.ID}, Response: process.Response{Status: "completed"}})
	runs.Close(context.Background())
	if len(store.rows) != 1 {
		t.Fatalf("scenario broken: %d runs recorded", len(store.rows))
	}
	store.rows = append(store.rows, workflow.RunRow{Name: "layout", Content: nodes[f.layoutNodes()[0]].Content})
	list, err := runs.List(context.Background(), workflow.RunFilter{Process: f.created.Revision.ID, Count: 10})
	if err != nil || len(list.Runs) != 1 {
		t.Fatalf("%+v %v", list, err)
	}
}

type faultyLookups struct {
	*loopGraph
	linksOf int64
	nodeOf  int64
}

func (g *faultyLookups) Links(ctx context.Context, id int64) ([]process.Edge, error) {
	if id == g.linksOf {
		return nil, errors.New("outage")
	}
	return g.loopGraph.Links(ctx, id)
}

func (g *faultyLookups) Node(ctx context.Context, id int64, f loop.Filter) (loop.Anchor, bool, error) {
	if id == g.nodeOf {
		return loop.Anchor{}, false, errors.New("outage")
	}
	return g.loopGraph.Node(ctx, id, f)
}

func TestALayoutLookupThatFailsIsAnOutageNeverAnAbsenceOfPositions(t *testing.T) {
	t.Parallel()
	g := &faultyLookups{loopGraph: newLoopGraph()}
	loops := workflow.NewLoops(g, &workflow.Reader{Graph: g, Lister: g}, loopRoot)
	reader := &workflow.Reader{Graph: g, Lister: g}
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	id := created.Revision.ID
	if _, err := loops.SetLayout(context.Background(), id, layoutOf(map[string]process.Position{"attempt": {X: 1, Y: 2}})); err != nil {
		t.Fatal(err)
	}
	var layoutID int64
	nodes, _ := g.snapshot()
	for nodeID, n := range nodes {
		if n.Type == workflow.LayoutNodeType {
			layoutID = nodeID
		}
	}
	read, err := reader.Revision(context.Background(), id)
	placed := 0
	for _, node := range read.Blueprint.Nodes {
		if node.Position != nil {
			placed++
		}
	}
	if err != nil || placed != 1 || layoutID == 0 {
		t.Fatalf("scenario broken: %v with %d placed nodes and layout node %d", err, placed, layoutID)
	}
	before, _ := g.snapshot()
	g.linksOf = id
	if _, err := reader.Revision(context.Background(), id); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Errorf("a failed link lookup read as %v", err)
	}
	if _, err := loops.SetLayout(context.Background(), id, layoutOf(map[string]process.Position{"check": {X: 1, Y: 1}})); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Errorf("a failed link lookup on a write answered %v", err)
	}
	g.linksOf, g.nodeOf = 0, layoutID
	if _, err := reader.Revision(context.Background(), id); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Errorf("a failed layout node read answered %v", err)
	}
	if _, err := loops.SetLayout(context.Background(), id, layoutOf(map[string]process.Position{"check": {X: 1, Y: 1}})); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Errorf("a failed layout node read on a write answered %v", err)
	}
	if after, _ := g.snapshot(); !maps.Equal(before, after) {
		t.Error("a failed lookup was followed by a write")
	}
}

func TestALayoutBodyOfAnotherVersionReadsAsNoPositions(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t)
	member := f.created.Members["attempt"]
	node, _ := f.g.CreateRootedNode(context.Background(), loopRoot, workflow.LayoutNodeType, "layout")
	content, _ := json.Marshal(map[string]any{"version": 2, "positions": map[int64]process.Position{member: {X: 4, Y: 4}}})
	if err := f.g.SetProcessContent(context.Background(), node, string(content)); err != nil {
		t.Fatal(err)
	}
	if err := f.g.LinkProcessNodes(context.Background(), process.Edge{Source: node, Target: f.created.Revision.ID, LinkType: "Unidirectional", Context: "layout-of"}); err != nil {
		t.Fatal(err)
	}
	if len(f.layoutNodes()) != 1 || len(f.exported(t, f.created.Revision.ID)) != 0 {
		t.Fatal("a layout of another version produced positions")
	}
}

func TestAnUnverifiedPublicationListsItsLayoutNodeAmongTheAllocatedIds(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	b := retryBlueprint(t)
	nodeOf(&b, "attempt").Position = &process.Position{X: 1, Y: 2}
	g.calls = map[string]int{}
	g.silentAt["content"] = 3
	_, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: b})
	var failure *workflow.PublicationFailure
	if !errors.As(err, &failure) || !failure.Unverified || len(failure.Allocated) != len(b.Nodes)+2 {
		t.Fatalf("got %v", err)
	}
	nodes, _ := g.snapshot()
	layouts := 0
	for _, id := range failure.Allocated {
		if nodes[id].Type == workflow.LayoutNodeType {
			layouts++
		}
	}
	if layouts != 1 {
		t.Fatalf("%d layout nodes among %v", layouts, failure.Allocated)
	}
}

func TestALayoutNodeThatCannotBeDiscardedAfterAFailedPublicationIsListedAsAllocated(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	b := retryBlueprint(t)
	nodeOf(&b, "attempt").Position = &process.Position{X: 1, Y: 2}
	g.failAt["link"] = len(b.Edges) + 1
	g.failAt["discard"] = 1
	_, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Chat", Blueprint: &b})
	var failure *workflow.PublicationFailure
	if !errors.As(err, &failure) || len(failure.Allocated) != len(b.Nodes)+2 {
		t.Fatalf("got %v", err)
	}
	nodes, _ := g.snapshot()
	layouts := 0
	for _, id := range failure.Allocated {
		if nodes[id].Type == workflow.LayoutNodeType {
			layouts++
		}
	}
	if layouts != 1 || len(g.discarded) != 0 {
		t.Fatalf("%d layout nodes among %v, discarded %v", layouts, failure.Allocated, g.discarded)
	}
}
