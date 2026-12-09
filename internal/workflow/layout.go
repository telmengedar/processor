package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/telmengedar/processor/internal/process"
)

const (
	// LayoutNodeType is the graph node type a revision's layout is filed as.
	LayoutNodeType = "process-layout"

	layoutVerb    = "layout-of"
	layoutVersion = 1
)

// Layout is the canvas position of each placed member of a revision, keyed by symbol.
type Layout struct {
	Positions map[string]process.Position `json:"positions"`
}

type layoutBody struct {
	Version   int                        `json:"version"`
	Positions map[int64]process.Position `json:"positions"`
}

func (r *Reader) layoutNode(ctx context.Context, revision int64) (layoutBody, int64, error) {
	edges, err := r.Graph.Links(ctx, revision)
	if err != nil {
		return layoutBody{}, 0, ErrGraphUnavailable
	}
	var sources []int64
	for _, edge := range edges {
		if edge.Target == revision && edge.Context == layoutVerb {
			sources = append(sources, edge.Source)
		}
	}
	slices.Sort(sources)
	for _, id := range sources {
		node, found, err := r.Graph.Node(ctx, id, nil)
		if err != nil {
			return layoutBody{}, 0, ErrGraphUnavailable
		}
		if found && node.Type == LayoutNodeType {
			var body layoutBody
			if json.Unmarshal([]byte(node.Content), &body) != nil || body.Version != layoutVersion {
				body = layoutBody{}
			}
			return body, id, nil
		}
	}
	return layoutBody{}, 0, nil
}

func (r *Reader) placed(ctx context.Context, revision int64) (map[int64]process.Position, error) {
	body, _, err := r.layoutNode(ctx, revision)
	return body.Positions, err
}

func (r *Reader) layout(ctx context.Context, revision int64, provenance map[string]process.Provenance) (Layout, error) {
	placed, err := r.placed(ctx, revision)
	if err != nil {
		return Layout{}, err
	}
	layout := Layout{Positions: map[string]process.Position{}}
	for symbol, entry := range provenance {
		if p, ok := placed[entry.Node]; ok {
			layout.Positions[symbol] = p
		}
	}
	return layout, nil
}

func (r *Reader) members(ctx context.Context, id int64) (map[string]process.Provenance, error) {
	revision, _, snapshot, err := r.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if revision.OperatorManaged {
		return nil, ErrOperatorManaged
	}
	if snapshot == nil {
		return nil, &Rejected{Message: "the revision does not load now"}
	}
	_, provenance, err := process.Export(snapshot)
	return provenance, err
}

func encodeLayout(placed map[int64]process.Position) (string, error) {
	body, err := json.Marshal(layoutBody{Version: layoutVersion, Positions: placed})
	return string(body), err
}

func (l *Loops) createLayout(ctx context.Context, revision int64, placed map[int64]process.Position) (int64, error) {
	content, err := encodeLayout(placed)
	if err != nil {
		return 0, err
	}
	id, err := l.Store.CreateRootedNode(ctx, l.Root, LayoutNodeType, fmt.Sprintf("layout of revision %d", revision))
	if err != nil {
		return 0, err
	}
	if err := l.Store.SetProcessContent(ctx, id, content); err != nil {
		return l.discardLayout(ctx, id, err)
	}
	if err := l.link(ctx, id, revision, layoutVerb); err != nil {
		return l.discardLayout(ctx, id, err)
	}
	return id, nil
}

func (l *Loops) discardLayout(ctx context.Context, id int64, cause error) (int64, error) {
	if l.Store.DiscardNode(context.WithoutCancel(ctx), id) != nil {
		return id, cause
	}
	return 0, cause
}

// SetLayout replaces the layout of a loadable revision with the requested positions in one body write and returns the layout the graph now holds; content, hashes and edges are untouched.
func (l *Loops) SetLayout(ctx context.Context, id int64, request Layout) (Layout, error) {
	defer l.lock(id)()
	provenance, err := l.Reader.members(ctx, id)
	if err != nil {
		return Layout{}, err
	}
	placed := make(map[int64]process.Position, len(request.Positions))
	for symbol, position := range request.Positions {
		entry, ok := provenance[symbol]
		if !ok {
			return Layout{}, &UnknownSymbol{Symbol: symbol}
		}
		placed[entry.Node] = position
	}
	if err := l.replaceLayout(ctx, id, placed); err != nil {
		return Layout{}, ErrGraphUnavailable
	}
	return l.Reader.layout(ctx, id, provenance)
}

func (l *Loops) replaceLayout(ctx context.Context, revision int64, placed map[int64]process.Position) error {
	_, node, err := l.Reader.layoutNode(ctx, revision)
	if err != nil {
		return err
	}
	if node != 0 {
		content, err := encodeLayout(placed)
		if err != nil {
			return err
		}
		return l.Store.SetProcessContent(ctx, node, content)
	}
	if len(placed) == 0 {
		return nil
	}
	_, err = l.createLayout(ctx, revision, placed)
	return err
}
