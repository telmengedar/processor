package workflow

import (
	"context"
	"slices"
)

const indexPageSize = 500

type loopIndex struct {
	owner  map[int64]int64
	bodies map[int64]loopBody
}

func (r *Reader) index(ctx context.Context) (loopIndex, error) {
	if r.loops == nil {
		return loopIndex{}, nil
	}
	return r.loops.index(ctx)
}

func (l *Loops) index(ctx context.Context) (loopIndex, error) {
	index := loopIndex{owner: map[int64]int64{}, bodies: map[int64]loopBody{}}
	query := LoopQuery{Root: l.Root, Count: indexPageSize}
	seen := map[int]bool{}
	for {
		page, err := l.Store.ListLoops(ctx, query)
		if err != nil {
			return loopIndex{}, ErrGraphUnavailable
		}
		for _, row := range page.Rows {
			body, ok := decodeLoop(row.Content)
			if !ok {
				continue
			}
			index.bodies[row.ID] = body
			for _, record := range body.History {
				if owner, listed := index.owner[record.Revision]; !listed || row.ID < owner {
					index.owner[record.Revision] = row.ID
				}
			}
		}
		if page.Continue == nil {
			return index, nil
		}
		if seen[*page.Continue] {
			return loopIndex{}, ErrGraphUnavailable
		}
		seen[*page.Continue] = true
		query.Continue = *page.Continue
	}
}

func (x loopIndex) lineage(revisionID int64) (loopID, predecessor int64, successors []int64) {
	loopID, listed := x.owner[revisionID]
	if !listed {
		return 0, 0, []int64{}
	}
	body := x.bodies[loopID]
	successors = []int64{}
	for _, record := range body.History {
		if record.Revision == revisionID {
			predecessor = record.BasedOn
		}
		if record.BasedOn == revisionID {
			successors = append(successors, record.Revision)
		}
	}
	return loopID, predecessor, successors
}

func (x loopIndex) page(query ProcessQuery) (ProcessQuery, *int, error) {
	body, listed := x.bodies[query.Loop]
	if !listed {
		return query, nil, ErrLoopNotFound
	}
	ids := make([]int64, 0, len(body.History))
	for _, record := range body.History {
		if x.owner[record.Revision] == query.Loop {
			ids = append(ids, record.Revision)
		}
	}
	slices.SortFunc(ids, func(a, b int64) int { return int(b - a) })
	start := min(query.Continue, len(ids))
	end := min(start+query.Count, len(ids))
	query.IDs, query.Continue = ids[start:end], 0
	if end == len(ids) {
		return query, nil, nil
	}
	return query, &end, nil
}
