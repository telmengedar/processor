package process

import (
	"context"
	"errors"
	"fmt"
	"github.com/telmengedar/processor/internal/loop"
	"slices"
	"strconv"
)

type operatorGraph struct {
	operator *Operator
	data     bool
	outage   *bool
}

func (g operatorGraph) observe(err error) {
	if g.outage != nil && err != nil && !errors.Is(err, loop.ErrGraphRejected) {
		*g.outage = true
	}
}

func (g operatorGraph) Node(ctx context.Context, id int64, filter loop.Filter) (loop.Anchor, bool, error) {
	n, ok, err := g.operator.Store.OperatorNode(ctx, id)
	g.observe(err)
	if err != nil || !ok {
		return loop.Anchor{}, false, err
	}
	p := g.operator.Profile
	shared := append(append([]Member{}, p.ReadOnly...), p.Snippets...)
	for _, doc := range p.Documentation {
		shared = append(shared, Member{ID: doc.ID, SHA256: doc.SHA256})
	}
	shared = append(shared, p.LocalManifest)
	if !g.data {
		shared = append(shared, p.Operator, p.Generator, p.ToolGenerator)
	}
	for _, member := range shared {
		if member.ID == id {
			if Hash(n.Content) != member.SHA256 {
				return loop.Anchor{}, false, failure("definition_changed", "shared artifact changed")
			}
			return n.Anchor, true, nil
		}
	}
	roots := p.DataRoots
	if !g.data {
		roots = []int64{p.DefinitionRoot}
	}
	if !slices.Contains(roots, n.RootNodeID) || n.OwnerID != p.PrincipalID || n.Access != 0 {
		return loop.Anchor{}, false, failure("scope_denied", "node outside configured namespace")
	}
	return n.Anchor, true, nil
}

func (g operatorGraph) Recall(ctx context.Context, r loop.RecallRequest) ([]loop.Candidate, error) {
	if !g.data {
		return nil, failure("scope_denied", "definition graph does not provide data recall")
	}
	filter := loop.Filter{}
	for key, values := range r.Filter {
		if key == "rootNodeId" || key == "noRootNodeId" || key == "path" || key == "linkedto" {
			return nil, failure("scope_denied", "recall scope is runtime owned")
		}
		filter[key] = append([]string{}, values...)
	}
	for _, root := range g.operator.Profile.DataRoots {
		filter["rootNodeId"] = append(filter["rootNodeId"], strconv.FormatInt(root, 10))
	}
	if len(filter["rootNodeId"]) == 0 {
		return []loop.Candidate{}, nil
	}
	r.Filter = filter
	rows, err := g.operator.Store.Recall(ctx, r)
	g.observe(err)
	if err != nil {
		return nil, err
	}
	admitted := []loop.Candidate{}
	for _, row := range rows {
		n, ok, err := g.Node(ctx, row.ID, nil)
		if err == nil && ok && slices.Contains(g.operator.Profile.DataRoots, n.RootNodeID) {
			row.RootNodeID = n.RootNodeID
			admitted = append(admitted, row)
		}
	}
	return admitted, nil
}

func (g operatorGraph) FindNodes(context.Context, string, string) ([]loop.Anchor, error) {
	return nil, fmt.Errorf("operator definitions require exact pinned ID")
}
func (g operatorGraph) Links(ctx context.Context, id int64) ([]Edge, error) {
	if _, ok, err := g.Node(ctx, id, nil); err != nil || !ok {
		return nil, failure("scope_denied", "edge source unavailable")
	}
	return g.operator.Store.Links(ctx, id)
}

func (s *taskScope) privileged(step int64, builtin string) bool {
	if s == nil || s.depth != 0 || s.snapshot == nil {
		return false
	}
	pinned := s.operator.Profile.Operator
	if s.snapshot.ID != pinned.ID || s.snapshot.Hash != pinned.SHA256 {
		return false
	}
	current, ok := s.snapshot.Steps[step]
	if !ok || current.Kind != "action" {
		return false
	}
	if current.Tool != 0 && s.snapshot.Tools[current.Tool].Builtin == builtin {
		return true
	}
	return s.snapshot.Tools[current.Tool].Builtin == "execute_selected_tool"
}
