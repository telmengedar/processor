package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

// ErrNotFound reports that the requested process node does not exist or is not a process.
var ErrNotFound = errors.New("process not found")

// ErrGraphUnavailable reports that the graph could not be read.
var ErrGraphUnavailable = errors.New("the graph could not be read")

const (
	statusLoadable    = "loadable"
	statusNotLoadable = "not_loadable"
)

// ProcessQuery selects one page of process nodes; Name matches exactly, Prefix by leading text, Loop lists the revisions of one loop and IDs restricts the listing to those nodes.
type ProcessQuery struct {
	Name     string
	Prefix   string
	Loop     int64
	IDs      []int64
	Count    int
	Continue int
}

// ProcessRow is one process node as the graph lists it.
type ProcessRow struct {
	ID         int64
	Name       string
	Created    string
	RootNodeID int64
}

// ProcessPage is one page of process rows with the cursor of the next page, if any.
type ProcessPage struct {
	Rows     []ProcessRow
	Continue *int
}

// LinkedNode is one node the graph lists beside another, with its body.
type LinkedNode struct {
	ID      int64
	Content string
}

// ProcessLister lists process nodes visible to the configured graph principal and finds the lowest-id node of a type linked to a node.
type ProcessLister interface {
	ListProcesses(context.Context, ProcessQuery) (ProcessPage, error)
	FirstLinked(ctx context.Context, nodeType string, linked int64) (LinkedNode, bool, error)
}

// ProcessSummary is one row of the process list.
type ProcessSummary struct {
	ID              int64   `json:"id"`
	Name            string  `json:"name"`
	Created         string  `json:"created,omitempty"`
	OperatorManaged bool    `json:"operatorManaged"`
	Loop            int64   `json:"loop,omitempty"`
	Successors      []int64 `json:"successors"`
}

// ProcessList is one page of process summaries.
type ProcessList struct {
	Processes []ProcessSummary `json:"processes"`
	Continue  *int             `json:"continue,omitempty"`
}

// Integrity reports whether the executor's own loader accepts a revision now.
type Integrity struct {
	Status  string `json:"status"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// MemberState is one declared member of a revision that could not be loaded, with its stored and current hash.
type MemberState struct {
	ID       int64  `json:"id"`
	Type     string `json:"type,omitempty"`
	Name     string `json:"name,omitempty"`
	Found    bool   `json:"found"`
	Expected string `json:"expectedSha256"`
	Current  string `json:"currentSha256,omitempty"`
}

// Revision is one process revision read through the executor's loader.
type Revision struct {
	Process         process.Identity               `json:"process"`
	OperatorManaged bool                           `json:"operatorManaged"`
	Loop            int64                          `json:"loop,omitempty"`
	Predecessor     int64                          `json:"predecessor,omitempty"`
	Successors      []int64                        `json:"successors"`
	Integrity       Integrity                      `json:"integrity"`
	Version         int                            `json:"version,omitempty"`
	MaxVisits       int                            `json:"maxVisits,omitempty"`
	Inputs          map[string]process.Declaration `json:"inputs,omitempty"`
	Outputs         map[string]process.Declaration `json:"outputs,omitempty"`
	Blueprint       *process.Blueprint             `json:"blueprint,omitempty"`
	Provenance      map[string]process.Provenance  `json:"provenance,omitempty"`
	Members         []MemberState                  `json:"members,omitempty"`
}

// Reader reads process revisions from the graph.
type Reader struct {
	Graph         process.Graph
	Lister        ProcessLister
	OperatorRoots []int64
	OperatorPins  []int64

	loops *Loops
}

// List returns one page of process nodes without loading them.
func (r *Reader) List(ctx context.Context, query ProcessQuery) (ProcessList, error) {
	index, err := r.index(ctx)
	if err != nil {
		return ProcessList{}, err
	}
	next := (*int)(nil)
	if query.Loop > 0 {
		if query, next, err = index.page(query); err != nil {
			return ProcessList{}, err
		}
		if len(query.IDs) == 0 {
			return ProcessList{Processes: []ProcessSummary{}, Continue: next}, nil
		}
	}
	page, err := r.Lister.ListProcesses(ctx, query)
	if err != nil {
		return ProcessList{}, ErrGraphUnavailable
	}
	if query.Loop == 0 {
		next = page.Continue
	}
	list := ProcessList{Processes: make([]ProcessSummary, 0, len(page.Rows)), Continue: next}
	for _, row := range page.Rows {
		loopID, _, successors := index.lineage(row.ID)
		list.Processes = append(list.Processes, ProcessSummary{ID: row.ID, Name: row.Name, Created: row.Created, OperatorManaged: r.managed(row.ID, row.RootNodeID), Loop: loopID, Successors: successors})
	}
	return list, nil
}

func (r *Reader) managed(id, root int64) bool {
	return root > 0 && slices.Contains(r.OperatorRoots, root) || slices.Contains(r.OperatorPins, id)
}

// Check reads the identity, operator flag and integrity of one revision without exporting it.
func (r *Reader) Check(ctx context.Context, id int64) (Revision, error) {
	revision, _, _, err := r.load(ctx, id)
	return revision, err
}

func (r *Reader) load(ctx context.Context, id int64) (Revision, loop.Anchor, *process.Snapshot, error) {
	root, found, err := r.Graph.Node(ctx, id, nil)
	if err != nil {
		return Revision{}, root, nil, ErrGraphUnavailable
	}
	if !found || root.Type != "process" {
		return Revision{}, root, nil, ErrNotFound
	}
	revision := Revision{Process: process.Identity{ID: id, Name: root.Name, Hash: process.Hash(root.Content)}, OperatorManaged: r.managed(id, root.RootNodeID)}
	snapshot, err := process.Load(ctx, r.Graph, process.Request{ProcessID: id})
	var failure *process.Error
	if errors.As(err, &failure) && failure.Code != "graph_unavailable" {
		revision.Integrity = Integrity{Status: statusNotLoadable, Code: failure.Code, Message: failure.Message}
		return revision, root, nil, nil
	}
	if err != nil {
		return Revision{}, root, nil, ErrGraphUnavailable
	}
	revision.Integrity = Integrity{Status: statusLoadable}
	return revision, root, snapshot, nil
}

// Revision loads one process revision, exporting it when the loader accepts it and describing its members when it does not.
func (r *Reader) Revision(ctx context.Context, id int64) (Revision, error) {
	revision, root, snapshot, err := r.load(ctx, id)
	if err != nil {
		return Revision{}, err
	}
	index, err := r.index(ctx)
	if err != nil {
		return Revision{}, err
	}
	revision.Loop, revision.Predecessor, revision.Successors = index.lineage(id)
	if snapshot == nil {
		return revision, r.describe(ctx, &revision, root.Content)
	}
	blueprint, provenance, err := process.Export(snapshot)
	if err != nil {
		return Revision{}, err
	}
	placed, err := r.placed(ctx, id)
	if err != nil {
		return Revision{}, err
	}
	for i, node := range blueprint.Nodes {
		if p, ok := placed[provenance[node.Symbol].Node]; ok {
			blueprint.Nodes[i].Position = &p
		}
	}
	d := snapshot.Definition
	revision.Version, revision.MaxVisits, revision.Inputs, revision.Outputs = d.Version, d.MaxVisits, d.Inputs, d.Outputs
	revision.Blueprint, revision.Provenance = &blueprint, provenance
	return revision, nil
}

func (r *Reader) describe(ctx context.Context, revision *Revision, body string) error {
	var d process.Definition
	if json.Unmarshal([]byte(body), &d) != nil || len(d.Members) > process.MaxMembers {
		return nil
	}
	revision.Version, revision.MaxVisits, revision.Inputs, revision.Outputs = d.Version, d.MaxVisits, d.Inputs, d.Outputs
	for _, member := range d.Members {
		state := MemberState{ID: member.ID, Expected: member.SHA256}
		node, found, err := r.Graph.Node(ctx, member.ID, nil)
		if err != nil {
			return ErrGraphUnavailable
		}
		if found {
			state.Found, state.Type, state.Name, state.Current = true, node.Type, node.Name, process.Hash(node.Content)
		}
		revision.Members = append(revision.Members, state)
	}
	return nil
}
