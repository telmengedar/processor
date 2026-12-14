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
		"invalid_model":        http.StatusBadRequest,
		"invalid_request":      http.StatusBadRequest,
		"invalid_arguments":    http.StatusBadRequest,
		"invalid_definition":   http.StatusBadRequest,
		"definition_changed":   http.StatusBadRequest,
		"process_not_unique":   http.StatusBadRequest,
		"graph_unavailable":    http.StatusBadGateway,
		"model_budget_refused": http.StatusTooManyRequests,
		"model_rate_limited":   http.StatusTooManyRequests,
		"model_unavailable":    http.StatusBadGateway,
		"process_cancelled":    http.StatusGatewayTimeout,
		"visit_limit":          http.StatusUnprocessableEntity,
		"":                     http.StatusUnprocessableEntity,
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

type deadlineGraph struct {
	deadline time.Time
	seen     bool
	reached  chan struct{}
	hold     bool
	ctxErr   error
}

func (g *deadlineGraph) FindNodes(ctx context.Context, _, _ string) ([]loop.Anchor, error) {
	g.deadline, g.seen = ctx.Deadline()
	if g.reached != nil {
		close(g.reached)
	}
	if g.hold {
		<-ctx.Done()
		g.ctxErr = ctx.Err()
	}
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

var runRequest = process.Request{Process: "p", Arguments: map[string]any{}}

func TestARunOnAnEngineWithoutARunBoundCarriesNoDeadline(t *testing.T) {
	t.Parallel()

	graph := &deadlineGraph{reached: make(chan struct{})}
	Run(context.Background(), &process.Engine{Graph: graph}, runRequest)

	select {
	case <-graph.reached:
	default:
		t.Fatal("the run never reached the graph, so its deadline was not observed")
	}
	if graph.seen {
		t.Fatalf("the run carries a deadline %v from now, want none from the product", time.Until(graph.deadline))
	}
}

func TestARunOnAnEngineWithARunBoundIsCutAtIt(t *testing.T) {
	t.Parallel()

	graph := &deadlineGraph{reached: make(chan struct{})}
	Run(context.Background(), &process.Engine{Graph: graph, RunBound: time.Hour}, runRequest)

	select {
	case <-graph.reached:
	default:
		t.Fatal("the run never reached the graph, so its deadline was not observed")
	}
	if remaining := time.Until(graph.deadline); !graph.seen || remaining <= 59*time.Minute || remaining > time.Hour {
		t.Fatalf("the run was cut at %v from now (deadline carried: %t), want within (59m, 1h]", remaining, graph.seen)
	}
}

func TestAClientDisconnectCancelsTheRunInTheStepInFlight(t *testing.T) {
	t.Parallel()

	graph := &deadlineGraph{reached: make(chan struct{}), hold: true}
	parent, disconnect := context.WithCancel(context.Background())
	answered := make(chan process.Response, 1)
	go func() { answered <- Run(parent, &process.Engine{Graph: graph}, runRequest) }()

	<-graph.reached
	disconnect()
	response := <-answered

	if !errors.Is(graph.ctxErr, context.Canceled) {
		t.Fatalf("the step in flight saw context error %v, want it cancelled by the disconnect", graph.ctxErr)
	}
	if response.Error == nil || response.Error.Code == "shutdown" {
		t.Fatalf("a disconnected run answered %+v, want an error other than shutdown", response.Error)
	}
}

func TestARunInFlightWhenTheDrainGraceExpiresAnswersShutdown(t *testing.T) {
	t.Parallel()

	graph := &deadlineGraph{reached: make(chan struct{}), hold: true}
	parent, cancel := context.WithCancelCause(context.Background())
	answered := make(chan process.Response, 1)
	go func() { answered <- Run(parent, &process.Engine{Graph: graph}, runRequest) }()

	<-graph.reached
	cancel(ErrShutdown)
	response := <-answered

	if response.Error == nil || response.Error.Code != "shutdown" {
		t.Fatalf("a run cut by shutdown answered %+v, want the shutdown error", response.Error)
	}
	if got := Status(response); got != http.StatusServiceUnavailable {
		t.Fatalf("a run cut by shutdown answers %d, want %d", got, http.StatusServiceUnavailable)
	}
}

func TestARunThatCompletedIsNotRelabelledShutdownWhenTheGraceExpiredAroundIt(t *testing.T) {
	t.Parallel()

	parent, cancel := context.WithCancelCause(context.Background())
	cancel(ErrShutdown)
	if context.Cause(parent) != ErrShutdown {
		t.Fatal("scenario broken: the parent does not carry the shutdown cause")
	}

	completed := process.Response{Status: "completed"}
	if got := answerShutdown(parent, completed); got.Error != nil || got.Status != "completed" {
		t.Fatalf("a completed run answered %+v under a shutdown cause, want it untouched", got)
	}
}
