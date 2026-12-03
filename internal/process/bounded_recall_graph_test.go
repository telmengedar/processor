package process_test

import (
	"context"

	"github.com/telmengedar/processor/internal/loop"
)

type boundedRecallGraph struct {
	*graph
	rows    []loop.Candidate
	err     error
	request loop.RecallRequest
}

func (g *boundedRecallGraph) Recall(_ context.Context, request loop.RecallRequest) ([]loop.Candidate, error) {
	g.recalls++
	g.request = request
	return g.rows, g.err
}
