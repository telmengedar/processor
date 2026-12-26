package server

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/server/runhttp"
)

// RunBound is the deadline one legacy run or task-route run is given, and the bound every model call inside it ultimately shares.
const RunBound = 10 * time.Minute

// MinShutdownGrace is the least drain grace that still covers a legacy run, its write-back of four graph calls and one graph call of margin.
const MinShutdownGrace = RunBound + 4*divoid.DefaultTimeout + shutdownMargin

const shutdownMargin = divoid.DefaultTimeout

const (
	shutdownGrace     = 11*time.Minute + 15*time.Second
	shutdownSettle    = 10 * time.Second
	readHeaderTimeout = 5 * time.Second
)

type httpServer interface {
	Serve(ln net.Listener) error
	Shutdown(ctx context.Context) error
}

// Serve runs handler on the already-bound listener ln until ctx is cancelled, then drains for grace (zero means the default of 11 min 15 s), cancels the runs still in flight and closes ln before returning.
func Serve(ctx context.Context, ln net.Listener, handler http.Handler, logger *slog.Logger, grace time.Duration) error {
	return listenAndDrain(ctx, ln, handler, logger, grace, false)
}

// ServeExposed is Serve for a listener other hosts reach: "OPTIONS *" goes to handler too, not to net/http, which waits for its body.
func ServeExposed(ctx context.Context, ln net.Listener, handler http.Handler, logger *slog.Logger, grace time.Duration) error {
	return listenAndDrain(ctx, ln, handler, logger, grace, true)
}

func listenAndDrain(ctx context.Context, ln net.Listener, handler http.Handler, logger *slog.Logger, grace time.Duration, handleOptions bool) error {
	grace = GraceOrDefault(grace)
	srv, cancelRuns := newServer(handler)
	defer cancelRuns(nil)
	srv.DisableGeneralOptionsHandler = handleOptions

	logger.Info("listening", "addr", ln.Addr().String())

	return serve(ctx, ln, srv, logger, grace, cancelRuns)
}

// GraceOrDefault is the drain grace in force for a configured one, where zero means the default.
func GraceOrDefault(grace time.Duration) time.Duration {
	if grace == 0 {
		return shutdownGrace
	}
	return grace
}

func newServer(handler http.Handler) (*http.Server, context.CancelCauseFunc) {
	runs, cancelRuns := context.WithCancelCause(context.Background())
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		BaseContext:       func(net.Listener) context.Context { return runhttp.WithLifetime(runs) },
	}, cancelRuns
}

func serve(ctx context.Context, ln net.Listener, srv httpServer, logger *slog.Logger, grace time.Duration, cancelRuns context.CancelCauseFunc) error {
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ln)
	}()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	logger.Info("shutdown started")

	if err := drain(srv, logger, grace, cancelRuns); err != nil {
		return err
	}

	if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	logger.Info("shutdown complete")
	return nil
}

func drain(srv httpServer, logger *slog.Logger, grace time.Duration, cancelRuns context.CancelCauseFunc) error {
	graceCtx, cancelGrace := context.WithTimeout(context.Background(), grace)
	defer cancelGrace()
	err := srv.Shutdown(graceCtx)
	if errors.Is(err, context.DeadlineExceeded) {
		logger.Warn("drain grace expired, cancelling runs in flight", "grace", grace.String())
		cancelRuns(runhttp.ErrShutdown)
		settleCtx, cancelSettle := context.WithTimeout(context.Background(), shutdownSettle)
		defer cancelSettle()
		err = srv.Shutdown(settleCtx)
	}
	if err != nil {
		logger.Error("shutdown incomplete", "error", err)
	}
	return err
}
