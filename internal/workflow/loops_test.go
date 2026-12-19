package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func createLoop(t *testing.T, loops *workflow.Loops, name string, b process.Blueprint) workflow.Published {
	t.Helper()
	created, err := loops.Create(context.Background(), workflow.NewLoop{Name: name, Description: "d", Blueprint: &b, Note: "first"})
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func hasEdge(edges []process.Edge, source, target int64, verb string) bool {
	return slices.ContainsFunc(edges, func(e process.Edge) bool {
		return e.Source == source && e.Target == target && e.Context == verb && e.LinkType == "Unidirectional"
	})
}

func TestCreatingALoopFromABlueprintPublishesAStampedLoadableFirstRevisionAndCommitsTheLoop(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	created := createLoop(t, newLoops(g, nil, nil), "Chat", retryBlueprint(t))
	nodes, edges := g.snapshot()
	revision := created.Revision.ID
	if created.Revision == nil || nodes[revision].Name != "Chat \u00b7 r1" || nodes[revision].Type != "process" || nodes[revision].RootNodeID != loopRoot {
		t.Fatalf("revision %+v node %+v", created.Revision, nodes[revision])
	}
	stamped := 0
	for _, n := range nodes {
		if n.Type == workflow.LoopNodeType || n.ID == revision || slices.Contains(mapValues(created.Members), n.ID) {
			stamped++
			if n.RootNodeID != loopRoot {
				t.Errorf("node %d %s is not under the workflow root", n.ID, n.Type)
			}
		}
	}
	if stamped != len(blueprintFixture(t, "workflow-retry").Nodes)+2 || len(created.Members) != len(blueprintFixture(t, "workflow-retry").Nodes) {
		t.Fatalf("%d stamped nodes, members %v", stamped, created.Members)
	}
	loopID := created.Loop.ID
	if !hasEdge(edges, loopID, revision, "revision") || created.Loop.Current.ID != revision || created.Loop.Integrity.Status != "loadable" || len(created.Loop.History) != 1 || !created.Loop.History[0].Current || created.Loop.History[0].Note != "first" {
		t.Fatalf("loop %+v edges %+v", created.Loop, edges)
	}
	if _, err := process.Load(context.Background(), g, process.Request{ProcessID: revision}); err != nil {
		t.Fatalf("the published revision does not load: %v", err)
	}
}

func mapValues(m map[string]int64) []int64 {
	var values []int64
	for _, v := range m {
		values = append(values, v)
	}
	return values
}

func TestPublishingAnEditAddsARevisionLinkedBothWaysAndLeavesTheBaseUntouched(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	base := created.Revision.ID
	before, beforeEdges := g.snapshot()
	baseHash := created.Revision.Hash

	edit := retryBlueprint(t)
	nodeOf(&edit, "attempt")
	published, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: base, Blueprint: edit, Note: "second"})
	if err != nil {
		t.Fatal(err)
	}
	after, afterEdges := g.snapshot()
	next := published.Revision.ID
	if after[next].Name != "Chat \u00b7 r2" || after[next].RootNodeID != loopRoot || next == base {
		t.Fatalf("new revision %+v", after[next])
	}
	if !hasEdge(afterEdges, created.Loop.ID, next, "revision") || !hasEdge(afterEdges, next, base, "supersedes") {
		t.Fatalf("edges %+v", afterEdges[len(beforeEdges):])
	}
	for id, node := range before {
		if node != after[id] && node.Type != workflow.LoopNodeType {
			t.Errorf("node %d changed: %+v became %+v", id, node, after[id])
		}
	}
	if !slices.Equal(afterEdges[:len(beforeEdges)], beforeEdges) {
		t.Error("an existing edge changed")
	}
	view := published.Loop
	if view.Current.ID != next || len(view.History) != 2 || view.History[1].BasedOn != base || view.History[1].Note != "second" || !view.History[1].Current || view.History[0].Current {
		t.Fatalf("loop %+v", view)
	}
	pinned, err := (&workflow.Reader{Graph: g, Lister: g}).Check(context.Background(), base)
	if err != nil || pinned.Integrity.Status != "loadable" || pinned.Process.Hash != baseHash {
		t.Fatalf("the pinned base changed: %+v %v", pinned, err)
	}
}

func TestAWriteBasedOnASupersededRevisionConflictsAndCreatesNothing(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	base := created.Revision.ID
	won, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: base, Blueprint: retryBlueprint(t)})
	if err != nil {
		t.Fatal(err)
	}
	before, _ := g.snapshot()
	_, err = loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: base, Blueprint: retryBlueprint(t)})
	var conflict *workflow.RevisionConflict
	if !errors.As(err, &conflict) || conflict.Current != won.Revision.ID {
		t.Fatalf("retried publish answered %v", err)
	}
	if after, _ := g.snapshot(); len(after) != len(before) {
		t.Fatalf("the conflicting publish created %d nodes", len(after)-len(before))
	}
}

func TestTwoConcurrentPublishesOnOneBaseYieldExactlyOneRevision(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	results := make([]error, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: retryBlueprint(t)})
		}()
	}
	wg.Wait()
	var conflict *workflow.RevisionConflict
	wins := 0
	for _, err := range results {
		if err == nil {
			wins++
		} else if !errors.As(err, &conflict) {
			t.Fatalf("unexpected %v", err)
		}
	}
	view, err := loops.Get(context.Background(), created.Loop.ID)
	if wins != 1 || conflict == nil || err != nil || len(view.History) != 2 || conflict.Current != view.Current.ID {
		t.Fatalf("%d wins, conflict %v, history %d, %v", wins, conflict, len(view.History), err)
	}
}

func TestAnInvalidBlueprintIsRefusedWithItsValidationAndWritesNothing(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	before, _ := g.snapshot()
	for name, mutate := range map[string]func(*process.Blueprint){
		"version one":   func(b *process.Blueprint) { b.Version = 1 },
		"missing entry": func(b *process.Blueprint) { b.Entry = "nowhere" },
	} {
		bad := retryBlueprint(t)
		mutate(&bad)
		_, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: bad})
		var invalid *workflow.Invalid
		if !errors.As(err, &invalid) || invalid.Validation.Valid || invalid.Validation.Error == nil {
			t.Fatalf("%s: %v", name, err)
		}
		if name == "version one" && invalid.Validation.Error.Code != workflow.UnsupportedVersion {
			t.Errorf("%s answered %s", name, invalid.Validation.Error.Code)
		}
		_, err = loops.Create(context.Background(), workflow.NewLoop{Name: "Other " + name, Blueprint: &bad})
		if !errors.As(err, &invalid) {
			t.Fatalf("%s on create: %v", name, err)
		}
	}
	if after, _ := g.snapshot(); len(after) != len(before) {
		t.Fatalf("%d nodes written by refused blueprints", len(after)-len(before))
	}
}

func TestAPublicationThatStopsAtAnyWriteLeavesTheLoopUnchangedAndNamesWhatItLeftBehind(t *testing.T) {
	t.Parallel()
	probe := newLoopGraph()
	probeLoops := newLoops(probe, nil, nil)
	first := createLoop(t, probeLoops, "Chat", retryBlueprint(t))
	probe.calls = map[string]int{}
	if _, err := probeLoops.Publish(context.Background(), first.Loop.ID, workflow.NewRevision{BaseRevision: first.Revision.ID, Blueprint: retryBlueprint(t)}); err != nil {
		t.Fatal(err)
	}
	writes := 0
	for _, op := range []string{"create", "content", "link"} {
		for n := 1; n <= probe.calls[op]; n++ {
			writes++
			g := newLoopGraph()
			loops := newLoops(g, nil, nil)
			created := createLoop(t, loops, "Chat", retryBlueprint(t))
			before, _ := g.snapshot()
			g.calls = map[string]int{}
			g.failAt[op] = n
			_, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: retryBlueprint(t)})
			var failure *workflow.PublicationFailure
			if !errors.As(err, &failure) || failure.Unverified {
				t.Fatalf("%s %d: %v", op, n, err)
			}
			after, _ := g.snapshot()
			for id := range after {
				if _, existed := before[id]; !existed && !slices.Contains(failure.Allocated, id) && after[id].Type == "process" {
					t.Errorf("%s %d: process node %d is left behind but not reported", op, n, id)
				}
			}
			view, getErr := loops.Get(context.Background(), created.Loop.ID)
			if getErr != nil || view.Current.ID != created.Revision.ID || len(view.History) != 1 {
				t.Errorf("%s %d: the pointer moved: %+v %v", op, n, view, getErr)
			}
		}
	}
	if writes < 10 {
		t.Fatalf("scenario broken: only %d writes were probed", writes)
	}
}

func TestARevisionTheLoaderDoesNotAcceptAfterItIsWrittenIsReportedUnverifiedAndNotAdopted(t *testing.T) {
	t.Parallel()
	for name, arrange := range map[string]func(*loopGraph){
		"root cannot be read": func(g *loopGraph) { g.failOn = g.next },
		"a member write lost": func(g *loopGraph) { g.silentAt["content"] = 3 },
	} {
		g := newLoopGraph()
		loops := newLoops(g, nil, nil)
		created := createLoop(t, loops, "Chat", retryBlueprint(t))
		g.calls = map[string]int{}
		arrange(g)
		_, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: retryBlueprint(t)})
		var failure *workflow.PublicationFailure
		if !errors.As(err, &failure) || !failure.Unverified || len(failure.Allocated) < 2 {
			t.Fatalf("%s: %v", name, err)
		}
		g.failOn = 0
		view, getErr := loops.Get(context.Background(), created.Loop.ID)
		if getErr != nil || view.Current.ID != created.Revision.ID || len(view.History) != 1 {
			t.Errorf("%s: the pointer moved: %+v %v", name, view, getErr)
		}
	}
}

func TestAdoptingAnExistingRevisionFilesALoopAroundItWithoutTouchingIt(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	existing, err := process.Import(context.Background(), g, blueprintFixture(t, "workflow-retry"))
	if err != nil {
		t.Fatal(err)
	}
	before, beforeEdges := g.snapshot()
	adopt := existing.ProcessID
	created, err := newLoops(g, nil, nil).Create(context.Background(), workflow.NewLoop{Name: "Adopted", Adopt: &adopt})
	if err != nil {
		t.Fatal(err)
	}
	after, afterEdges := g.snapshot()
	for id, node := range before {
		if node != after[id] {
			t.Errorf("node %d changed", id)
		}
	}
	if len(after) != len(before)+1 || len(afterEdges) != len(beforeEdges)+1 || !hasEdge(afterEdges, created.Loop.ID, adopt, "revision") {
		t.Fatalf("adoption wrote %d nodes and %d edges", len(after)-len(before), len(afterEdges)-len(beforeEdges))
	}
	if created.Revision.ID != adopt || created.Members != nil || created.Loop.Current.ID != adopt || created.Loop.History[0].Name != before[adopt].Name || created.Loop.Integrity.Status != "loadable" {
		t.Fatalf("%+v", created)
	}
	if _, err := process.Load(context.Background(), g, process.Request{ProcessID: adopt}); err != nil {
		t.Fatal(err)
	}
}

func TestAnOperatorManagedRevisionCannotBeAdoptedAndNothingIsWritten(t *testing.T) {
	t.Parallel()
	for name, arrange := range map[string]func(root int64) (roots, pins []int64){
		"by private root": func(int64) ([]int64, []int64) { return []int64{77}, nil },
		"by pinned id":    func(id int64) ([]int64, []int64) { return nil, []int64{id} },
	} {
		g := newLoopGraph()
		existing, err := process.Import(context.Background(), g, blueprintFixture(t, "workflow-retry"))
		if err != nil {
			t.Fatal(err)
		}
		root := g.nodes[existing.ProcessID]
		root.RootNodeID = 77
		g.nodes[existing.ProcessID] = root
		before, beforeEdges := g.snapshot()
		roots, pins := arrange(existing.ProcessID)
		adopt := existing.ProcessID
		_, err = newLoops(g, roots, pins).Create(context.Background(), workflow.NewLoop{Name: "Adopted", Adopt: &adopt})
		after, afterEdges := g.snapshot()
		if !errors.Is(err, workflow.ErrOperatorManaged) || len(after) != len(before) || len(afterEdges) != len(beforeEdges) {
			t.Fatalf("%s: %v with %d new nodes and %d new edges", name, err, len(after)-len(before), len(afterEdges)-len(beforeEdges))
		}
	}
}

func TestAdoptingAMissingOrBrokenRevisionIsRefused(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	existing, err := process.Import(context.Background(), g, blueprintFixture(t, "workflow-retry"))
	if err != nil {
		t.Fatal(err)
	}
	loops := newLoops(g, nil, nil)
	missing := int64(5)
	if _, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Missing", Adopt: &missing}); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	attempt := g.nodes[existing.Members["attempt"]]
	attempt.Content += " "
	g.nodes[attempt.ID] = attempt
	adopt := existing.ProcessID
	_, err = loops.Create(context.Background(), workflow.NewLoop{Name: "Broken", Adopt: &adopt})
	var rejected *workflow.Rejected
	if !errors.As(err, &rejected) {
		t.Fatalf("broken: %v", err)
	}
}

func TestRollingBackMovesOnlyThePointerToALoadableRevisionOfTheHistory(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	first := created.Revision.ID
	second, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: first, Blueprint: retryBlueprint(t)})
	if err != nil {
		t.Fatal(err)
	}
	before, beforeEdges := g.snapshot()
	view, err := loops.SetCurrent(context.Background(), created.Loop.ID, workflow.CurrentChange{RevisionID: first, BaseRevision: second.Revision.ID})
	after, afterEdges := g.snapshot()
	if err != nil || view.Current.ID != first || !view.History[0].Current || view.History[1].Current || len(view.History) != 2 {
		t.Fatalf("%+v %v", view, err)
	}
	changed := 0
	for id, node := range after {
		if node != before[id] {
			changed++
			if node.Type != workflow.LoopNodeType {
				t.Errorf("node %d of type %s changed", id, node.Type)
			}
		}
	}
	if changed != 1 || len(afterEdges) != len(beforeEdges) {
		t.Fatalf("%d nodes and %d edges changed", changed, len(afterEdges)-len(beforeEdges))
	}
}

func TestRollingBackIsRefusedForAStaleBaseAForeignRevisionOrOneThatNoLongerLoads(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	first := created.Revision.ID
	second, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: first, Blueprint: retryBlueprint(t)})
	if err != nil {
		t.Fatal(err)
	}
	current := second.Revision.ID
	foreign, err := process.Import(context.Background(), g, blueprintFixture(t, "workflow-retry"))
	if err != nil {
		t.Fatal(err)
	}
	var conflict *workflow.RevisionConflict
	_, err = loops.SetCurrent(context.Background(), created.Loop.ID, workflow.CurrentChange{RevisionID: first, BaseRevision: first})
	if !errors.As(err, &conflict) || conflict.Current != current {
		t.Fatalf("stale base: %v", err)
	}
	var rejected *workflow.Rejected
	_, err = loops.SetCurrent(context.Background(), created.Loop.ID, workflow.CurrentChange{RevisionID: foreign.ProcessID, BaseRevision: current})
	if !errors.As(err, &rejected) || !strings.Contains(rejected.Message, "history") {
		t.Fatalf("foreign: %v", err)
	}
	tampered := created.Members["attempt"]
	node := g.nodes[tampered]
	node.Content += " "
	g.nodes[tampered] = node
	_, err = loops.SetCurrent(context.Background(), created.Loop.ID, workflow.CurrentChange{RevisionID: first, BaseRevision: current})
	if !errors.As(err, &rejected) || !strings.Contains(rejected.Message, "does not load") {
		t.Fatalf("tampered: %v", err)
	}
	view, err := loops.Get(context.Background(), created.Loop.ID)
	if err != nil || view.Current.ID != current {
		t.Fatalf("the pointer moved: %+v %v", view, err)
	}
}

func TestRollingBackToTheCurrentRevisionIsASuccessfulNoOpWhateverTheBase(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	second, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: retryBlueprint(t)})
	if err != nil {
		t.Fatal(err)
	}
	g.calls = map[string]int{}
	view, err := loops.SetCurrent(context.Background(), created.Loop.ID, workflow.CurrentChange{RevisionID: second.Revision.ID, BaseRevision: created.Revision.ID})
	if err != nil || view.Current.ID != second.Revision.ID || g.calls["content"] != 0 {
		t.Fatalf("%+v %v with %d content writes", view, err, g.calls["content"])
	}
}

func TestLoopNamesAreUniqueEvenUnderConcurrentCreation(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	results := make([]error, 4)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b := retryBlueprint(t)
			_, results[i] = loops.Create(context.Background(), workflow.NewLoop{Name: "Chat", Blueprint: &b})
		}()
	}
	wg.Wait()
	wins, taken := 0, 0
	for _, err := range results {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, workflow.ErrNameTaken):
			taken++
		default:
			t.Fatalf("unexpected %v", err)
		}
	}
	list, err := loops.List(context.Background(), 10, 0)
	if wins != 1 || taken != 3 || err != nil || len(list.Loops) != 1 {
		t.Fatalf("%d wins, %d taken, %d loops, %v", wins, taken, len(list.Loops), err)
	}
}

func TestACreationThatFailsAfterThePublicationLeavesNoLoopShellAndFreesTheName(t *testing.T) {
	t.Parallel()
	probe := newLoopGraph()
	createLoop(t, newLoops(probe, nil, nil), "Chat", retryBlueprint(t))
	for name, arrange := range map[string]func(*loopGraph){
		"link of the loop fails": func(g *loopGraph) { g.failAt["link"] = probe.calls["link"] },
		"body of the loop fails": func(g *loopGraph) { g.failAt["content"] = probe.calls["content"] },
	} {
		g := newLoopGraph()
		loops := newLoops(g, nil, nil)
		arrange(g)
		b := retryBlueprint(t)
		_, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Chat", Blueprint: &b})
		var failure *workflow.PublicationFailure
		if !errors.As(err, &failure) || failure.Unverified || len(g.discarded) != 1 {
			t.Fatalf("%s: %v with %d discarded", name, err, len(g.discarded))
		}
		nodes, _ := g.snapshot()
		for _, n := range nodes {
			if n.Type == workflow.LoopNodeType {
				t.Errorf("%s: a loop shell is left behind", name)
			}
		}
		g.failAt = map[string]int{}
		if _, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Chat", Blueprint: &b}); err != nil {
			t.Fatalf("%s: the name is still taken: %v", name, err)
		}
	}
}

func TestAShellThatCannotBeDiscardedIsReportedAmongTheLeftovers(t *testing.T) {
	t.Parallel()
	probe := newLoopGraph()
	createLoop(t, newLoops(probe, nil, nil), "Chat", retryBlueprint(t))
	g := newLoopGraph()
	g.failAt["link"] = probe.calls["link"]
	g.failAt["discard"] = 1
	b := retryBlueprint(t)
	_, err := newLoops(g, nil, nil).Create(context.Background(), workflow.NewLoop{Name: "Chat", Blueprint: &b})
	var failure *workflow.PublicationFailure
	if !errors.As(err, &failure) {
		t.Fatal(err)
	}
	var shell int64
	nodes, _ := g.snapshot()
	for id, n := range nodes {
		if n.Type == workflow.LoopNodeType {
			shell = id
		}
	}
	if shell == 0 || !slices.Contains(failure.Allocated, shell) {
		t.Fatalf("shell %d not in %v", shell, failure.Allocated)
	}
}

func TestPatchingChangesTheDescriptionAndTheNameWithoutARevision(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	other := createLoop(t, loops, "Other", retryBlueprint(t))
	description, renamed, taken := "changed", "Renamed", "Other"
	view, err := loops.Patch(context.Background(), created.Loop.ID, workflow.LoopPatch{Description: &description})
	if err != nil || view.Description != "changed" || view.Name != "Chat" || len(view.History) != 1 {
		t.Fatalf("%+v %v", view, err)
	}
	view, err = loops.Patch(context.Background(), created.Loop.ID, workflow.LoopPatch{Name: &renamed})
	if err != nil || view.Name != "Renamed" || view.Description != "changed" || g.nodes[created.Loop.ID].Name != "Renamed" {
		t.Fatalf("%+v %v", view, err)
	}
	g.calls = map[string]int{}
	same, err := loops.Patch(context.Background(), created.Loop.ID, workflow.LoopPatch{Name: &renamed})
	if err != nil || same.Name != "Renamed" || g.calls["rename"] != 0 {
		t.Fatalf("an unchanged name was renamed: %v", err)
	}
	if _, err := loops.Patch(context.Background(), created.Loop.ID, workflow.LoopPatch{Name: &taken}); !errors.Is(err, workflow.ErrNameTaken) {
		t.Fatalf("taking %q: %v", taken, err)
	}
	if g.nodes[created.Loop.ID].Name != "Renamed" || g.nodes[other.Loop.ID].Name != "Other" {
		t.Fatal("a refused rename changed a name")
	}
	next, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: retryBlueprint(t)})
	if err != nil || g.nodes[next.Revision.ID].Name != "Renamed \u00b7 r2" || g.nodes[created.Revision.ID].Name != "Chat \u00b7 r1" {
		t.Fatalf("names after rename: %v", err)
	}
}

func TestAFailedWriteWhilePatchingIsAGraphOutage(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	name, description := "Renamed", "changed"
	g.failAt["rename"] = 1
	if _, err := loops.Patch(context.Background(), created.Loop.ID, workflow.LoopPatch{Name: &name}); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("rename: %v", err)
	}
	g.calls = map[string]int{}
	g.failAt["content"] = 1
	if _, err := loops.Patch(context.Background(), created.Loop.ID, workflow.LoopPatch{Description: &description}); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("content: %v", err)
	}
}

func TestListingAndReadingLoopsSkipShellsAndReportABrokenCurrentRevision(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	shell, _ := g.CreateRootedNode(context.Background(), loopRoot, workflow.LoopNodeType, "Shell")
	list, err := loops.List(context.Background(), 10, 0)
	if err != nil || len(list.Loops) != 1 || list.Loops[0].ID != created.Loop.ID || list.Loops[0].Current.ID != created.Revision.ID || list.Loops[0].Current.Name != "Chat \u00b7 r1" || list.Loops[0].Revisions != 1 || list.Loops[0].ChangedAt == "" {
		t.Fatalf("%+v %v", list, err)
	}
	if _, err := loops.Get(context.Background(), shell); !errors.Is(err, workflow.ErrLoopNotFound) {
		t.Fatalf("shell: %v", err)
	}
	if _, err := loops.Get(context.Background(), created.Revision.ID); !errors.Is(err, workflow.ErrLoopNotFound) {
		t.Fatalf("a process read as a loop: %v", err)
	}
	if _, err := loops.Get(context.Background(), 9999); !errors.Is(err, workflow.ErrLoopNotFound) {
		t.Fatalf("missing: %v", err)
	}
	delete(g.nodes, created.Revision.ID)
	view, err := loops.Get(context.Background(), created.Loop.ID)
	if err != nil || view.Integrity.Status != "not_loadable" || view.Integrity.Code != "not_found" || view.Current.ID != created.Revision.ID {
		t.Fatalf("%+v %v", view, err)
	}
}

func TestGraphOutagesWhileReadingLoopsAreNeverReportedAsAbsence(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	g.calls = map[string]int{}
	g.failAt["list"] = 1
	if _, err := loops.List(context.Background(), 10, 0); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("list: %v", err)
	}
	g.failOn = created.Loop.ID
	if _, err := loops.Get(context.Background(), created.Loop.ID); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("get: %v", err)
	}
	g.failOn = created.Revision.ID
	if _, err := loops.Get(context.Background(), created.Loop.ID); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("current: %v", err)
	}
	g.failOn = 0
	g.calls = map[string]int{}
	g.failAt["list"] = 1
	b := retryBlueprint(t)
	if _, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Second", Blueprint: &b}); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("name check: %v", err)
	}
}

func TestCreatingALoopWhoseNameIsTakenIsRefusedEvenWhenNewerLoopsMatchTheNameFilter(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	createLoop(t, loops, "Chat", retryBlueprint(t))
	other := createLoop(t, loops, "Other", retryBlueprint(t))
	for _, name := range []string{"Chat1", "Chat2", "Chat3"} {
		createLoop(t, loops, name, retryBlueprint(t))
	}
	g.fuzzy, g.pageCap = true, 2
	g.calls = map[string]int{}
	b := retryBlueprint(t)
	if _, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Chat", Blueprint: &b}); !errors.Is(err, workflow.ErrNameTaken) {
		t.Fatalf("creating: %v", err)
	}
	taken := "Chat"
	if _, err := loops.Patch(context.Background(), other.Loop.ID, workflow.LoopPatch{Name: &taken}); !errors.Is(err, workflow.ErrNameTaken) {
		t.Fatalf("renaming: %v", err)
	}
	if g.calls["list"] < 4 {
		t.Fatalf("scenario broken: only %d list calls, the name filter never paged", g.calls["list"])
	}
}

func TestAFailedBodyWriteWhilePatchingTheNameAndDescriptionLeavesTheNameAsItWas(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	name, description := "Renamed", "changed"
	g.calls = map[string]int{}
	g.failAt["content"] = 1
	_, err := loops.Patch(context.Background(), created.Loop.ID, workflow.LoopPatch{Name: &name, Description: &description})
	if !errors.Is(err, workflow.ErrGraphUnavailable) || g.calls["rename"] != 2 {
		t.Fatalf("%v after %d renames", err, g.calls["rename"])
	}
	view, err := loops.Get(context.Background(), created.Loop.ID)
	if err != nil || view.Name != "Chat" || view.Description != "d" {
		t.Fatalf("%+v %v", view, err)
	}
}

func TestPatchingALoopWhilePublishingToItKeepsTheNewRevisionAndThePatch(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	description := "changed"
	patchErr, publishErr := raceAgainstHeldWrite(t, g, "content", created.Loop.ID,
		func() error {
			_, err := loops.Patch(context.Background(), created.Loop.ID, workflow.LoopPatch{Description: &description})
			return err
		},
		func() error {
			_, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: retryBlueprint(t)})
			return err
		})
	view, err := loops.Get(context.Background(), created.Loop.ID)
	if patchErr != nil || publishErr != nil || err != nil || view.Description != description || len(view.History) != 2 || view.Current.ID == created.Revision.ID {
		t.Fatalf("patch %v publish %v get %v: %+v", patchErr, publishErr, err, view)
	}
}

func TestRollingBackWhilePublishingToTheLoopRefusesThePublishAsStale(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	second, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: retryBlueprint(t)})
	if err != nil {
		t.Fatal(err)
	}
	rollbackErr, publishErr := raceAgainstHeldWrite(t, g, "content", created.Loop.ID,
		func() error {
			_, err := loops.SetCurrent(context.Background(), created.Loop.ID, workflow.CurrentChange{RevisionID: created.Revision.ID, BaseRevision: second.Revision.ID})
			return err
		},
		func() error {
			_, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: second.Revision.ID, Blueprint: retryBlueprint(t)})
			return err
		})
	var conflict *workflow.RevisionConflict
	view, err := loops.Get(context.Background(), created.Loop.ID)
	if rollbackErr != nil || !errors.As(publishErr, &conflict) || err != nil || view.Current.ID != created.Revision.ID || len(view.History) != 2 {
		t.Fatalf("rollback %v publish %v get %v: %+v", rollbackErr, publishErr, err, view)
	}
}

func TestRenamingALoopWhileCreatingOneWithThatNameAdmitsExactlyOne(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	taken := "Taken"
	renameErr, createErr := raceAgainstHeldWrite(t, g, "rename", created.Loop.ID,
		func() error {
			_, err := loops.Patch(context.Background(), created.Loop.ID, workflow.LoopPatch{Name: &taken})
			return err
		},
		func() error {
			b := retryBlueprint(t)
			_, err := loops.Create(context.Background(), workflow.NewLoop{Name: taken, Blueprint: &b})
			return err
		})
	named := 0
	nodes, _ := g.snapshot()
	for _, n := range nodes {
		if n.Type == workflow.LoopNodeType && n.Name == taken {
			named++
		}
	}
	if renameErr != nil || !errors.Is(createErr, workflow.ErrNameTaken) || named != 1 {
		t.Fatalf("rename %v create %v: %d loops named %q", renameErr, createErr, named, taken)
	}
}

func plantProcess(g *loopGraph, id int64, name string) {
	g.nodes[id] = loop.Anchor{ID: id, Type: "process", Name: name}
}

func requireLoadByName(t *testing.T, g *loopGraph, name string, want int64) {
	t.Helper()
	snapshot, err := process.Load(context.Background(), g, process.Request{Process: name})
	if err != nil || snapshot.ID != want {
		t.Fatalf("loading %q: %v, want revision %d", name, err, want)
	}
}

func TestPublishingAfterAFailedPublicationMintsANameLoadResolvesToTheNewRevision(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	g.calls = map[string]int{}
	g.failAt["link"] = 1
	var failure *workflow.PublicationFailure
	_, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: retryBlueprint(t)})
	if !errors.As(err, &failure) || len(failure.Allocated) == 0 {
		t.Fatalf("scenario broken: %v", err)
	}
	orphan := "Chat \u00b7 r2"
	if found, _ := g.FindNodes(context.Background(), orphan, "process"); len(found) != 1 {
		t.Fatalf("scenario broken: %d nodes named %q", len(found), orphan)
	}
	next, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: retryBlueprint(t)})
	if err != nil {
		t.Fatal(err)
	}
	if name := g.nodes[next.Revision.ID].Name; name == orphan {
		t.Fatalf("the minted name %q repeats the orphan's", name)
	}
	requireLoadByName(t, g, g.nodes[next.Revision.ID].Name, next.Revision.ID)
}

func TestCreatingALoopWhoseNameAnOldRevisionStillCarriesMintsAFreshRevisionName(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	old := createLoop(t, loops, "Chat", retryBlueprint(t))
	renamed := "Renamed"
	if _, err := loops.Patch(context.Background(), old.Loop.ID, workflow.LoopPatch{Name: &renamed}); err != nil {
		t.Fatal(err)
	}
	if g.nodes[old.Revision.ID].Name != "Chat \u00b7 r1" {
		t.Fatal("scenario broken: the old revision lost its name")
	}
	fresh := createLoop(t, loops, "Chat", retryBlueprint(t))
	name := g.nodes[fresh.Revision.ID].Name
	if name == "Chat \u00b7 r1" {
		t.Fatalf("the minted name %q repeats the old revision's", name)
	}
	requireLoadByName(t, g, name, fresh.Revision.ID)
}

func TestCreatingALoopAgainAfterAFailedCreationMintsANameLoadResolvesToTheNewRevision(t *testing.T) {
	t.Parallel()
	probe := newLoopGraph()
	createLoop(t, newLoops(probe, nil, nil), "Chat", retryBlueprint(t))
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	g.failAt["link"] = probe.calls["link"]
	b := retryBlueprint(t)
	if _, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Chat", Blueprint: &b}); err == nil {
		t.Fatal("scenario broken: the creation succeeded")
	}
	if found, _ := g.FindNodes(context.Background(), "Chat \u00b7 r1", "process"); len(found) != 1 {
		t.Fatalf("scenario broken: %d orphans named r1", len(found))
	}
	again := createLoop(t, loops, "Chat", retryBlueprint(t))
	name := g.nodes[again.Revision.ID].Name
	if name == "Chat \u00b7 r1" {
		t.Fatalf("the minted name %q repeats the orphan's", name)
	}
	requireLoadByName(t, g, name, again.Revision.ID)
}

func TestCreatingALoopSkipsRevisionNamesAForeignProcessAlreadyCarries(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	plantProcess(g, 7, "Chat \u00b7 r1")
	created := createLoop(t, newLoops(g, nil, nil), "Chat", retryBlueprint(t))
	if name := g.nodes[created.Revision.ID].Name; name != "Chat \u00b7 r2" {
		t.Fatalf("minted %q", name)
	}
	requireLoadByName(t, g, "Chat \u00b7 r2", created.Revision.ID)
}

func TestCreatingALoopWithAllRevisionNamesTakenWritesNothingAndReportsAnIncompletePublication(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	for k := range 32 {
		plantProcess(g, int64(k+1), fmt.Sprintf("Chat \u00b7 r%d", k+1))
	}
	before, _ := g.snapshot()
	g.calls = map[string]int{}
	b := retryBlueprint(t)
	_, err := newLoops(g, nil, nil).Create(context.Background(), workflow.NewLoop{Name: "Chat", Blueprint: &b})
	var failure *workflow.PublicationFailure
	after, _ := g.snapshot()
	if !errors.As(err, &failure) || failure.Unverified || len(failure.Allocated) != 0 || len(after) != len(before) || g.calls["create"] != 0 || g.calls["content"] != 0 || g.calls["link"] != 0 {
		t.Fatalf("%v %+v: %d nodes became %d, calls %v", err, failure, len(before), len(after), g.calls)
	}
}

func TestCreatingALoopWithTheLastOfThirtyTwoRevisionNamesFreeUsesIt(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	for k := range 31 {
		plantProcess(g, int64(k+1), fmt.Sprintf("Chat \u00b7 r%d", k+1))
	}
	created := createLoop(t, newLoops(g, nil, nil), "Chat", retryBlueprint(t))
	if name := g.nodes[created.Revision.ID].Name; name != "Chat \u00b7 r32" {
		t.Fatalf("minted %q", name)
	}
}

func TestAnOutageWhileLookingUpARevisionNameIsAGraphOutageAndWritesNothing(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	g.failFind = true
	before, _ := g.snapshot()
	_, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: retryBlueprint(t)})
	after, _ := g.snapshot()
	if !errors.Is(err, workflow.ErrGraphUnavailable) || len(after) != len(before) {
		t.Fatalf("%v, %d nodes became %d", err, len(before), len(after))
	}
}

func TestAdoptingARevisionAnotherLoopListsIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	owner := createLoop(t, loops, "Chat", retryBlueprint(t))
	before, beforeEdges := g.snapshot()
	adopt := owner.Revision.ID
	_, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Other", Adopt: &adopt})
	var owned *workflow.RevisionInLoop
	after, afterEdges := g.snapshot()
	if !errors.As(err, &owned) || owned.Loop != owner.Loop.ID || len(after) != len(before) || len(afterEdges) != len(beforeEdges) {
		t.Fatalf("%v: %d nodes became %d, %d edges became %d", err, len(before), len(after), len(beforeEdges), len(afterEdges))
	}
	view, err := loops.Get(context.Background(), owner.Loop.ID)
	if err != nil || view.Current.ID != owner.Revision.ID || len(view.History) != 1 {
		t.Fatalf("%+v %v", view, err)
	}
}

func TestAdoptingARevisionOnlyAnOrphanedRevisionEdgePointsAtSucceeds(t *testing.T) {
	t.Parallel()
	probe := newLoopGraph()
	probeLoops := newLoops(probe, nil, nil)
	first := createLoop(t, probeLoops, "Chat", retryBlueprint(t))
	probe.calls = map[string]int{}
	if _, err := probeLoops.Publish(context.Background(), first.Loop.ID, workflow.NewRevision{BaseRevision: first.Revision.ID, Blueprint: retryBlueprint(t)}); err != nil {
		t.Fatal(err)
	}
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	g.calls = map[string]int{}
	g.failAt["content"] = probe.calls["content"]
	if _, err := loops.Publish(context.Background(), created.Loop.ID, workflow.NewRevision{BaseRevision: created.Revision.ID, Blueprint: retryBlueprint(t)}); err == nil {
		t.Fatal("scenario broken: the publication succeeded")
	}
	_, edges := g.snapshot()
	orphan := g.nodesNamed("Chat \u00b7 r2")
	if len(orphan) != 1 || !hasEdge(edges, created.Loop.ID, orphan[0], "revision") {
		t.Fatalf("scenario broken: orphan %v, edges %+v", orphan, edges)
	}
	adopted, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Other", Adopt: &orphan[0]})
	if err != nil || adopted.Loop.Current.ID != orphan[0] {
		t.Fatalf("%+v %v", adopted, err)
	}
}

func TestAFilterCursorThatDoesNotAdvanceEndsNameCheckingWithAnOutageInsteadOfSpinning(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	createLoop(t, loops, "Other", retryBlueprint(t))
	g.pageCap, g.stuck = 2, true
	g.calls = map[string]int{}
	b := retryBlueprint(t)
	_, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Chat", Blueprint: &b})
	if !errors.Is(err, workflow.ErrGraphUnavailable) || g.calls["list"] != 2 {
		t.Fatalf("%v after %d list calls", err, g.calls["list"])
	}
}

func TestAnOutageWhileListingTheLoopsThatMayOwnARevisionRefusesTheAdoptionAsAnOutage(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	owner := createLoop(t, loops, "Chat", retryBlueprint(t))
	g.calls = map[string]int{}
	g.failAt["list"] = 2
	before, _ := g.snapshot()
	adopt := owner.Revision.ID
	_, err := loops.Create(context.Background(), workflow.NewLoop{Name: "Other", Adopt: &adopt})
	after, _ := g.snapshot()
	if !errors.Is(err, workflow.ErrGraphUnavailable) || len(after) != len(before) || g.calls["list"] != 2 {
		t.Fatalf("%v, %d nodes became %d after %d list calls", err, len(before), len(after), g.calls["list"])
	}
}

func TestACallerArrivingAfterTheHolderReleasedWhileAnotherWaitsStillWaitsForTheLoop(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	entered, release := [2]chan struct{}{make(chan struct{}), make(chan struct{})}, [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	var writes atomic.Int32
	g.hold = func(op string, id int64) {
		if op == "content" && id == created.Loop.ID {
			if n := writes.Add(1); n <= 2 {
				close(entered[n-1])
				<-release[n-1]
			}
		}
	}
	patch := func(description string) chan error {
		done := make(chan error, 1)
		go func() {
			_, err := loops.Patch(context.Background(), created.Loop.ID, workflow.LoopPatch{Description: &description})
			done <- err
		}()
		return done
	}
	first := patch("first")
	<-entered[0]
	second := patch("second")
	time.Sleep(100 * time.Millisecond)
	close(release[0])
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered[1]:
	case <-time.After(10 * time.Second):
		t.Fatal("scenario broken: the waiting caller never got the loop")
	}
	third := patch("third")
	select {
	case err := <-third:
		t.Fatalf("a third caller ran alongside the holder: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release[1])
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if err := <-third; err != nil {
		t.Fatal(err)
	}
}

const backdated = "2000-01-01T00:00:00Z"

func backdate(t *testing.T, g *loopGraph, id int64) {
	t.Helper()
	node := g.nodes[id]
	var body map[string]any
	if err := json.Unmarshal([]byte(node.Content), &body); err != nil || body["changedAt"] == backdated {
		t.Fatalf("the loop body %q: %v", node.Content, err)
	}
	body["changedAt"] = backdated
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	node.Content = string(encoded)
	g.nodes[id] = node
}

func storedChangedAt(t *testing.T, g *loopGraph, id int64) string {
	t.Helper()
	var body struct {
		ChangedAt string `json:"changedAt"`
	}
	if err := json.Unmarshal([]byte(g.nodes[id].Content), &body); err != nil {
		t.Fatal(err)
	}
	return body.ChangedAt
}

func TestEveryLoopWriteAnswersTheChangeTimeItStored(t *testing.T) {
	t.Parallel()
	g := newLoopGraph()
	loops := newLoops(g, nil, nil)
	ctx := context.Background()
	created := createLoop(t, loops, "Chat", retryBlueprint(t))
	id := created.Loop.ID
	if created.Loop.ChangedAt == "" || created.Loop.ChangedAt != storedChangedAt(t, g, id) {
		t.Fatalf("create answered %q, stored %q", created.Loop.ChangedAt, storedChangedAt(t, g, id))
	}
	description := "changed"
	steps := []struct {
		name string
		do   func() (workflow.LoopView, error)
	}{
		{"patch", func() (workflow.LoopView, error) {
			return loops.Patch(ctx, id, workflow.LoopPatch{Description: &description})
		}},
		{"publish", func() (workflow.LoopView, error) {
			current, err := loops.Get(ctx, id)
			if err != nil {
				return current, err
			}
			published, err := loops.Publish(ctx, id, workflow.NewRevision{BaseRevision: current.Current.ID, Blueprint: retryBlueprint(t)})
			return published.Loop, err
		}},
		{"set current", func() (workflow.LoopView, error) {
			current, err := loops.Get(ctx, id)
			if err != nil {
				return current, err
			}
			return loops.SetCurrent(ctx, id, workflow.CurrentChange{RevisionID: current.History[0].Revision, BaseRevision: current.Current.ID})
		}},
	}
	for _, step := range steps {
		backdate(t, g, id)
		view, err := step.do()
		stored := storedChangedAt(t, g, id)
		if err != nil || stored == backdated || view.ChangedAt != stored {
			t.Errorf("%s answered %q, stored %q: %v", step.name, view.ChangedAt, stored, err)
		}
	}
}
