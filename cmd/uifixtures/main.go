// Command uifixtures serves the embedded UI over the real workflow API on synthetic in-memory data; it is a development tool and is never built into the image.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"time"
)

const shutdownBound = 5 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, out, diagnostic io.Writer) int {
	flags := flag.NewFlagSet("uifixtures", flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	addr := flags.String("addr", "127.0.0.1:8090", "listen address")
	token := flags.String("token", "fixture", "bearer token the API accepts; empty leaves the API unconfigured")
	noRuns := flags.Bool("no-runs", false, "leave run recording unconfigured")
	lossy := flags.Bool("lossy", false, "lose the first recorded run, so the run list reports an incomplete recording")
	noLoops := flags.Bool("no-loops", false, "leave loops unconfigured, so the loop routes answer loops_unavailable")
	noLoopSeeds := flags.Bool("no-loop-seeds", false, "serve loops but seed none, so the loop list is empty")
	failPublish := flags.String("fail-publish", "", "make publishing a revision fail: incomplete or unverified")
	delay := flags.Duration("delay", 0, "hold every workflow API answer back by this long")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *delay < 0 || !slices.Contains([]string{"", failIncomplete, failUnverified}, *failPublish) {
		return 2
	}
	handlerCtx, cancelHandler := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelHandler()
	handler, err := newHandler(handlerCtx, options{token: *token, noRuns: *noRuns, lossy: *lossy, noLoops: *noLoops, noLoopSeeds: *noLoopSeeds, failPublish: *failPublish, delay: *delay})
	if err != nil {
		fmt.Fprintln(diagnostic, "seeding failed:", err)
		return 1
	}
	defer handler.close()
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintln(diagnostic, "listen failed:", err)
		return 1
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: shutdownBound}
	shutdownDone := make(chan struct{})
	go func() {
		<-ctx.Done()
		bound, cancel := context.WithTimeout(context.Background(), shutdownBound)
		defer cancel()
		_ = server.Shutdown(bound)
		close(shutdownDone)
	}()
	fmt.Fprintf(out, "UI http://%s/ui/ token %q\n", ln.Addr(), *token)
	if err := server.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(diagnostic, "serve failed:", err)
		return 1
	}
	<-shutdownDone
	return 0
}
