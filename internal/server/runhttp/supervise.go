package runhttp

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/telmengedar/processor/internal/workflow"
)

// CallerlessBound is how long a run goes on after its caller left.
const CallerlessBound = time.Hour

var (
	// ErrCancelled is the cause of a run stopped through the cancel route.
	ErrCancelled       = errors.New("the run was cancelled through the cancel route")
	errCallerlessBound = fmt.Errorf("the run did not end within %d hour after its caller left", CallerlessBound/time.Hour)
	errNoPlace         = fmt.Errorf("the caller left while %d runs without a caller were already going on", workflow.MaxCallerlessRuns)
)

type lifetimeKey struct{}

// WithLifetime returns lifetime carrying itself, so a request context derived from it can find what outlives its connection.
func WithLifetime(lifetime context.Context) context.Context {
	return context.WithValue(lifetime, lifetimeKey{}, lifetime)
}

// Lifetime is the context that outlives the connection of caller, or caller itself where its server set none.
func Lifetime(caller context.Context) context.Context {
	if lifetime, ok := caller.Value(lifetimeKey{}).(context.Context); ok {
		return lifetime
	}
	return caller
}

// Supervise returns the context run id executes under, which outlives caller within the server's lifetime, and the call that ends its supervision.
func Supervise(caller context.Context, runs *workflow.Runs, id string) (context.Context, func()) {
	ctx, stop := context.WithCancelCause(Lifetime(caller))
	leave, ended := runs.Supervise(id, stop)
	stay := context.AfterFunc(caller, func() {
		if errors.Is(context.Cause(caller), ErrShutdown) {
			return
		}
		if !leave() {
			stop(errNoPlace)
			return
		}
		limit := time.AfterFunc(CallerlessBound, func() { stop(errCallerlessBound) })
		context.AfterFunc(ctx, func() { limit.Stop() })
	})
	return ctx, func() {
		stay()
		ended()
		stop(nil)
	}
}
