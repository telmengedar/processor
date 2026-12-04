package process_test

import (
	"context"
	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/loop"
)

type boundedRecallAdapterGraph struct {
	*graph
	adapter *divoid.Client
}

func (g *boundedRecallAdapterGraph) Recall(ctx context.Context, r loop.RecallRequest) ([]loop.Candidate, error) {
	return g.adapter.Recall(ctx, r)
}
