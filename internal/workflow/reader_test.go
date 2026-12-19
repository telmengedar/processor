package workflow_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

type memGraph struct {
	nodes     map[int64]loop.Anchor
	edges     []process.Edge
	failOn    int64
	failLinks bool
	failAfter map[int64]int
	reads     map[int64]int
	rows      workflow.ProcessPage
	err       error
	query     workflow.ProcessQuery
}

func newMemGraph() *memGraph {
	return &memGraph{nodes: map[int64]loop.Anchor{}, failAfter: map[int64]int{}, reads: map[int64]int{}}
}

func (g *memGraph) Node(_ context.Context, id int64, _ loop.Filter) (loop.Anchor, bool, error) {
	g.reads[id]++
	if allowed, limited := g.failAfter[id]; id == g.failOn || limited && g.reads[id] > allowed {
		return loop.Anchor{}, false, errors.New("outage")
	}
	n, ok := g.nodes[id]
	return n, ok, nil
}
func (g *memGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return nil, nil
}
func (g *memGraph) FindNodes(_ context.Context, name, nodeType string) ([]loop.Anchor, error) {
	var found []loop.Anchor
	for _, n := range g.nodes {
		if n.Name == name && n.Type == nodeType {
			found = append(found, n)
		}
	}
	return found, nil
}
func (g *memGraph) Links(_ context.Context, id int64) ([]process.Edge, error) {
	if g.failLinks {
		return nil, errors.New("outage")
	}
	r := []process.Edge{}
	for _, e := range g.edges {
		if e.Source == id || e.Target == id {
			r = append(r, e)
		}
	}
	return r, nil
}
func (g *memGraph) CreateProcessNode(_ context.Context, t, n string) (int64, error) {
	id := int64(len(g.nodes) + 100)
	g.nodes[id] = loop.Anchor{ID: id, Type: t, Name: n}
	return id, nil
}
func (g *memGraph) SetProcessContent(_ context.Context, id int64, body string) error {
	n := g.nodes[id]
	n.Content = body
	g.nodes[id] = n
	return nil
}
func (g *memGraph) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	return g.SetProcessContent(ctx, id, body)
}
func (g *memGraph) LinkProcessNodes(_ context.Context, e process.Edge) error {
	g.edges = append(g.edges, e)
	return nil
}
func (g *memGraph) ListProcesses(_ context.Context, q workflow.ProcessQuery) (workflow.ProcessPage, error) {
	g.query = q
	return g.rows, g.err
}

func published(t *testing.T, g *memGraph) process.Publication {
	t.Helper()
	p, err := process.Import(context.Background(), g, blueprintFixture(t, "workflow-retry"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRevisionOfALoadableProcessCarriesBlueprintAndProvenance(t *testing.T) {
	t.Parallel()
	g := newMemGraph()
	p := published(t, g)
	root := g.nodes[p.ProcessID]
	root.RootNodeID = 77
	g.nodes[p.ProcessID] = root
	revision, err := (&workflow.Reader{Graph: g, Lister: g, OperatorRoots: []int64{77}}).Revision(context.Background(), p.ProcessID)
	if err != nil {
		t.Fatal(err)
	}
	if revision.Integrity.Status != "loadable" || revision.Blueprint == nil || len(revision.Blueprint.Nodes) != len(blueprintFixture(t, "workflow-retry").Nodes) || revision.Members != nil {
		t.Fatalf("unexpected revision: %+v", revision)
	}
	if !revision.OperatorManaged || revision.Process.ID != p.ProcessID || revision.Process.Hash != process.Hash(root.Content) || revision.Version != 2 {
		t.Fatalf("identity or flag wrong: %+v", revision)
	}
	if entry := revision.Provenance["attempt"]; entry.Node != p.Members["attempt"] || entry.SHA256 != process.Hash(g.nodes[p.Members["attempt"]].Content) {
		t.Fatalf("provenance wrong: %+v", entry)
	}
	rootless := g.nodes[p.ProcessID]
	rootless.RootNodeID = 0
	g.nodes[p.ProcessID] = rootless
	disabled, err := (&workflow.Reader{Graph: g, Lister: g}).Revision(context.Background(), p.ProcessID)
	if err != nil || disabled.Integrity.Status != "loadable" || disabled.OperatorManaged {
		t.Fatalf("rootless revision with the operator disabled flagged managed: %+v %v", disabled, err)
	}
	g.nodes[p.ProcessID] = root
	plain, err := (&workflow.Reader{Graph: g, Lister: g, OperatorRoots: []int64{78}}).Revision(context.Background(), p.ProcessID)
	if err != nil || plain.OperatorManaged {
		t.Fatalf("revision outside the operator root flagged managed: %+v %v", plain, err)
	}
}

func TestRevisionOfATamperedProcessIsNotLoadableAndListsRawMembers(t *testing.T) {
	t.Parallel()
	g := newMemGraph()
	p := published(t, g)
	attempt := g.nodes[p.Members["attempt"]]
	stored := process.Hash(attempt.Content)
	attempt.Content += " "
	g.nodes[attempt.ID] = attempt
	revision, err := (&workflow.Reader{Graph: g, Lister: g}).Revision(context.Background(), p.ProcessID)
	if err != nil {
		t.Fatal(err)
	}
	if revision.Integrity.Status != "not_loadable" || revision.Integrity.Code != "definition_changed" || revision.Blueprint != nil || revision.Provenance != nil {
		t.Fatalf("tampered revision not reported: %+v", revision)
	}
	if len(revision.Members) != len(p.Members) {
		t.Fatalf("raw member list has %d of %d members", len(revision.Members), len(p.Members))
	}
	for _, member := range revision.Members {
		changed := member.ID == attempt.ID
		if !member.Found || (member.Expected != member.Current) != changed || changed && member.Expected != stored {
			t.Fatalf("member state wrong: %+v", member)
		}
	}
}

func TestRevisionDistinguishesMissingFromOutage(t *testing.T) {
	t.Parallel()
	g := newMemGraph()
	p := published(t, g)
	reader := &workflow.Reader{Graph: g, Lister: g}
	if _, err := reader.Revision(context.Background(), 999999); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatalf("missing root: %v", err)
	}
	if _, err := reader.Revision(context.Background(), p.Members["attempt"]); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatalf("non-process node: %v", err)
	}
	g.failOn = p.ProcessID
	if _, err := reader.Revision(context.Background(), p.ProcessID); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("root outage: %v", err)
	}
	g.failOn = p.Members["check"]
	if _, err := reader.Revision(context.Background(), p.ProcessID); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("member outage during load: %v", err)
	}
}

func TestListFlagsOperatorRootAndMapsGraphFailure(t *testing.T) {
	t.Parallel()
	next := 40
	g := newMemGraph()
	g.rows = workflow.ProcessPage{Rows: []workflow.ProcessRow{{ID: 5, Name: "Mine", Created: "2026-12-01T10:00:00", RootNodeID: 77}, {ID: 4, Name: "Other", RootNodeID: 12}, {ID: 3, Name: "Rootless"}}, Continue: &next}
	list, err := (&workflow.Reader{Graph: g, Lister: g, OperatorRoots: []int64{77}}).List(context.Background(), workflow.ProcessQuery{Prefix: "M", Count: 3, Continue: 10})
	if err != nil {
		t.Fatal(err)
	}
	if g.query.Prefix != "M" || g.query.Count != 3 || g.query.Continue != 10 {
		t.Fatalf("query not passed on: %+v", g.query)
	}
	if len(list.Processes) != 3 || !list.Processes[0].OperatorManaged || list.Processes[1].OperatorManaged || list.Processes[2].OperatorManaged || list.Processes[0].Created == "" || list.Continue == nil || *list.Continue != 40 {
		t.Fatalf("list wrong: %+v", list)
	}
	none, err := (&workflow.Reader{Graph: g, Lister: g}).List(context.Background(), workflow.ProcessQuery{Count: 3})
	if err != nil || len(none.Processes) != 3 {
		t.Fatalf("scenario broken: %+v %v", none, err)
	}
	for _, row := range none.Processes {
		if row.OperatorManaged {
			t.Fatalf("no operator root must flag nothing, flagged %+v", row)
		}
	}
	g.err = errors.New("outage")
	if _, err := (&workflow.Reader{Graph: g, Lister: g}).List(context.Background(), workflow.ProcessQuery{Count: 3}); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("outage: %v", err)
	}
}

func TestRevisionReadsAnOutageOnlyOnTheInnerPathAsUnavailable(t *testing.T) {
	t.Parallel()
	g := newMemGraph()
	p := published(t, g)
	reader := &workflow.Reader{Graph: g, Lister: g}
	g.failLinks = true
	if _, err := reader.Revision(context.Background(), p.ProcessID); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("link outage during load: %v", err)
	}
	g.failLinks = false
	g.reads = map[int64]int{}
	if revision, err := reader.Revision(context.Background(), p.ProcessID); err != nil || revision.Integrity.Status != "loadable" {
		t.Fatalf("scenario broken: %+v %v", revision, err)
	}
	last := g.nodes[p.Members["finish"]]
	last.Content += " "
	g.nodes[last.ID] = last
	first := p.Members["initialize"]
	g.reads = map[int64]int{}
	g.failAfter[first] = 1
	if revision, err := reader.Revision(context.Background(), p.ProcessID); !errors.Is(err, workflow.ErrGraphUnavailable) {
		t.Fatalf("outage while describing a changed revision read as %+v %v", revision, err)
	}
	if g.reads[first] != 2 {
		t.Fatalf("scenario broken: the member was read %d times, want load then describe", g.reads[first])
	}
}

func TestAnUnloadableRevisionOfMoreThanOneHundredTwentyEightMembersListsEveryMember(t *testing.T) {
	t.Parallel()
	const count = 150
	b := process.Blueprint{Name: "long chain", Entry: "s0", Inputs: map[string]process.Declaration{"message": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}}
	for i := range count - 1 {
		key := fmt.Sprintf("s%d", i)
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: key, Name: key, Type: "process-step", Body: process.Step{Version: 1, Key: key, Kind: "judgement", Prompt: "p"}})
		b.Edges = append(b.Edges, process.DraftEdge{From: key, To: fmt.Sprintf("s%d", i+1), Default: true})
	}
	last := fmt.Sprintf("s%d", count-1)
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: last, Name: last, Type: "process-step", Body: process.Step{Version: 1, Key: last, Kind: "return", Output: map[string]any{"reply": "x"}}})
	g := newMemGraph()
	p, err := process.Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	tampered := g.nodes[p.Members["s0"]]
	tampered.Content += " "
	g.nodes[tampered.ID] = tampered
	revision, err := (&workflow.Reader{Graph: g, Lister: g}).Revision(context.Background(), p.ProcessID)
	if err != nil || revision.Integrity.Status != "not_loadable" || len(revision.Members) != count {
		t.Fatalf("members=%d status=%s err=%v", len(revision.Members), revision.Integrity.Status, err)
	}
}
