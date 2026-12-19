package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ports"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/runhttp"
)

var build = "development"

type options struct {
	processID, rootID     int64
	processHash, rootHash string
	invocation            string
	deadline              time.Duration
	calls                 int
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	os.Exit(command(ctx, os.Args[1:], os.Stdin, os.Stdout))
}

func command(ctx context.Context, args []string, in io.Reader, out io.Writer) (exit int) {
	return commandWithGuard(ctx, args, in, out, protectPrivateProcess)
}

func commandWithGuard(ctx context.Context, args []string, in io.Reader, out io.Writer, guard func() error) (exit int) {
	r := receipt{HelperBuild: build, NativeStatus: "failed", NativeErrorCode: "invalid_request", Outcome: "failed", Hold: true, ResultStatus: "withheld"}
	defer func() {
		if recover() != nil {
			r = receipt{HelperBuild: build, NativeStatus: "failed", NativeErrorCode: "internal_failure", Outcome: "unknown", Hold: true, InvocationID: r.InvocationID, ResultStatus: "withheld"}
			exit = 1
		}
		if json.NewEncoder(out).Encode(r) != nil {
			exit = 1
		}
	}()
	if guard() != nil {
		r.NativeErrorCode = "dump_protection_unavailable"
		return 1
	}
	var o options
	f := flag.NewFlagSet("process-run-private", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Int64Var(&o.processID, "process-id", 0, "")
	f.Int64Var(&o.rootID, "memory-root-id", 0, "")
	f.StringVar(&o.processHash, "process-sha256", "", "")
	f.StringVar(&o.rootHash, "memory-root-sha256", "", "")
	f.DurationVar(&o.deadline, "deadline", 0, "")
	f.IntVar(&o.calls, "max-model-calls", 0, "")
	f.StringVar(&o.invocation, "invocation-id", "", "")
	if f.Parse(args) != nil || f.NArg() != 0 || !o.valid() {
		return 1
	}
	r.InvocationID = o.invocation
	ctx, stop := context.WithTimeout(ctx, o.deadline)
	defer stop()
	request, ok := readRequestContext(ctx, in, o.processID)
	if !ok {
		return 1
	}
	gc, err := boot.LoadGraph()
	if err != nil {
		r.NativeErrorCode = "invalid_configuration"
		return 1
	}
	mc, err := boot.LoadModel()
	if err != nil || mc.Protocol != boot.ProtocolOllama || mc.OpenAIProfile != nil {
		r.NativeErrorCode = "invalid_configuration"
		return 1
	}
	limits, err := boot.LoadLimits()
	if err != nil || limits.ContextBytes != 0 && limits.ContextBytes != 32768 {
		r.NativeErrorCode = "invalid_configuration"
		return 1
	}
	model, err := ports.Model(mc, loop.Sampling{Temperature: mc.Temperature, TopP: mc.TopP}, limits.ModelTimeout)
	if err != nil {
		r.NativeErrorCode = "invalid_configuration"
		return 1
	}
	native, ok := model.(completion.Model)
	if !ok {
		r.NativeErrorCode = "invalid_configuration"
		return 1
	}
	r = execute(ctx, o, request, divoid.NewClient(gc.URL, gc.Key, nil, nil), native, limits)
	return exitCode(r)
}

func exitCode(r receipt) int {
	if r.Outcome != "completed" || r.Hold || r.ResultStatus != "carried" && r.ResultStatus != "none_declared" {
		return 1
	}
	return 0
}

func (o options) valid() bool {
	validHex := func(s string, n int) bool {
		b, e := hex.DecodeString(s)
		return e == nil && len(b) == n && s == strings.ToLower(s)
	}
	return o.processID > 0 && o.rootID > 0 && o.processID != o.rootID && o.calls > 0 && o.deadline > 0 && validHex(o.processHash, 32) && validHex(o.rootHash, 32) && validHex(o.invocation, 16)
}
func readRequest(in io.Reader, id int64) (process.Request, bool) {
	b, err := io.ReadAll(io.LimitReader(in, runhttp.MaxBodyBytes+1))
	if err != nil || len(b) > runhttp.MaxBodyBytes {
		return process.Request{}, false
	}
	r, ok := runhttp.ParseRequest(bytes.NewReader(b))
	return r, ok && r.ProcessID == id && r.Process == "" && r.Model == nil
}

func readRequestContext(ctx context.Context, in io.Reader, id int64) (process.Request, bool) {
	type result struct {
		request process.Request
		ok      bool
	}
	done := make(chan result, 1)
	go func() { r, ok := readRequest(in, id); done <- result{r, ok} }()
	select {
	case r := <-done:
		return r.request, r.ok
	case <-ctx.Done():
		return process.Request{}, false
	}
}
