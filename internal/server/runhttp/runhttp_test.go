package runhttp

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

func TestEveryRunErrorCodeMapsToItsStatus(t *testing.T) {
	t.Parallel()

	cases := map[string]int{
		"invalid_model":      http.StatusBadRequest,
		"invalid_request":    http.StatusBadRequest,
		"invalid_arguments":  http.StatusBadRequest,
		"invalid_definition": http.StatusBadRequest,
		"definition_changed": http.StatusBadRequest,
		"process_not_unique": http.StatusBadRequest,
		"graph_unavailable":  http.StatusBadGateway,
		"model_unavailable":  http.StatusBadGateway,
		"process_cancelled":  http.StatusGatewayTimeout,
		"visit_limit":        http.StatusUnprocessableEntity,
		"":                   http.StatusUnprocessableEntity,
	}
	for code, want := range cases {
		if got := Status(process.Response{Error: &process.Error{Code: code}}); got != want {
			t.Errorf("%q answers %d, want %d", code, got, want)
		}
	}
	if got := Status(process.Response{Status: "completed"}); got != http.StatusOK {
		t.Errorf("a run without an error answers %d", got)
	}
}

func TestAnEngineWithoutARunBoundIsGivenTenMinutes(t *testing.T) {
	t.Parallel()

	if got := boundOf(&process.Engine{}); got != 10*time.Minute {
		t.Fatalf("the run bound of an engine with no override = %v, want 10m", got)
	}
}

func TestAnEngineRunBoundReplacesTheDefault(t *testing.T) {
	t.Parallel()

	if got := boundOf(&process.Engine{RunBound: time.Hour}); got != time.Hour {
		t.Fatalf("the run bound of an engine configured for 1h = %v", got)
	}
}

type deadlineGraph struct {
	deadline time.Time
	seen     bool
}

func (g *deadlineGraph) FindNodes(ctx context.Context, _, _ string) ([]loop.Anchor, error) {
	g.deadline, g.seen = ctx.Deadline()
	return nil, errors.New("stop")
}

func (g *deadlineGraph) Node(context.Context, int64, loop.Filter) (loop.Anchor, bool, error) {
	return loop.Anchor{}, false, errors.New("unexpected")
}

func (g *deadlineGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return nil, errors.New("unexpected")
}

func (g *deadlineGraph) Links(context.Context, int64) ([]process.Edge, error) {
	return nil, errors.New("unexpected")
}

func TestRunGivesTheEngineItsBoundAsTheDeadlineTheRunIsCutAt(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		bound    time.Duration
		wantOver time.Duration
		wantTo   time.Duration
	}{
		{"default", 0, 9 * time.Minute, 10 * time.Minute},
		{"configured", time.Hour, 59 * time.Minute, time.Hour},
	}
	for _, tc := range cases {
		graph := &deadlineGraph{}
		Run(context.Background(), &process.Engine{Graph: graph, RunBound: tc.bound}, process.Request{Process: "p", Arguments: map[string]any{}})

		if !graph.seen {
			t.Fatalf("%s: the run never reached the graph, so its deadline was not observed", tc.name)
		}
		remaining := time.Until(graph.deadline)
		if remaining <= tc.wantOver || remaining > tc.wantTo {
			t.Fatalf("%s: the run was cut at %v from now, want within (%v, %v]", tc.name, remaining, tc.wantOver, tc.wantTo)
		}
	}
}
