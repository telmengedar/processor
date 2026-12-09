package workflow

import (
	"context"
	"errors"
	"slices"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

func readLoop(ctx context.Context, graph process.Graph, id int64) (loopBody, loop.Anchor, error) {
	node, found, err := graph.Node(ctx, id, nil)
	if err != nil {
		return loopBody{}, node, ErrGraphUnavailable
	}
	body, ok := decodeLoop(node.Content)
	if !found || node.Type != LoopNodeType || !ok {
		return loopBody{}, node, ErrLoopNotFound
	}
	return body, node, nil
}

func (r *Reader) owner(ctx context.Context, revisionID int64, seen map[int64]*loopBody) (int64, *loopBody, error) {
	edges, err := r.Graph.Links(ctx, revisionID)
	if err != nil {
		return 0, nil, ErrGraphUnavailable
	}
	for _, edge := range edges {
		if edge.Target != revisionID || edge.Context != "revision" {
			continue
		}
		body, known := seen[edge.Source]
		if !known {
			read, _, err := readLoop(ctx, r.Graph, edge.Source)
			if err != nil && !errors.Is(err, ErrLoopNotFound) {
				return 0, nil, err
			}
			if err == nil {
				body = &read
			}
			seen[edge.Source] = body
		}
		if body != nil && hasRevision(*body, revisionID) {
			return edge.Source, body, nil
		}
	}
	return 0, nil, nil
}

func (b loopBody) successorsOf(revisionID int64) []int64 {
	successors := []int64{}
	for _, record := range b.History {
		if record.BasedOn == revisionID {
			successors = append(successors, record.Revision)
		}
	}
	return successors
}

func (b loopBody) predecessorOf(revisionID int64) int64 {
	for _, record := range b.History {
		if record.Revision == revisionID {
			return record.BasedOn
		}
	}
	return 0
}

func (r *Reader) listLoop(ctx context.Context, query ProcessQuery) (ProcessList, error) {
	body, _, err := readLoop(ctx, r.Graph, query.Loop)
	if err != nil {
		return ProcessList{}, err
	}
	records := slices.SortedFunc(slices.Values(body.History), func(a, b HistoryRecord) int { return int(b.Revision - a.Revision) })
	records = slices.DeleteFunc(records, func(record HistoryRecord) bool { return query.Continue > 0 && record.Revision >= int64(query.Continue) })
	list := ProcessList{Processes: make([]ProcessSummary, 0, min(query.Count, len(records)))}
	for _, record := range records[:min(query.Count, len(records))] {
		node, _, err := r.Graph.Node(ctx, record.Revision, nil)
		if err != nil {
			return ProcessList{}, ErrGraphUnavailable
		}
		list.Processes = append(list.Processes, ProcessSummary{ID: record.Revision, Name: record.Name, Created: record.CreatedAt, OperatorManaged: r.managed(record.Revision, node.RootNodeID), Loop: query.Loop, Successors: body.successorsOf(record.Revision)})
	}
	if len(records) > query.Count {
		next := int(records[query.Count-1].Revision)
		list.Continue = &next
	}
	return list, nil
}

func (r *Reader) lineage(ctx context.Context, revisionID int64, seen map[int64]*loopBody) (loopID, predecessor int64, successors []int64, err error) {
	loopID, body, err := r.owner(ctx, revisionID, seen)
	if err != nil || body == nil {
		return 0, 0, []int64{}, err
	}
	return loopID, body.predecessorOf(revisionID), body.successorsOf(revisionID), nil
}
