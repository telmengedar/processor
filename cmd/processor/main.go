// Command processor is the Processor service entry point.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ports"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server"
	"github.com/telmengedar/processor/internal/server/ui"
	"github.com/telmengedar/processor/internal/server/workflowapi"
	"github.com/telmengedar/processor/internal/setup"
	"github.com/telmengedar/processor/internal/systemtext"
	"github.com/telmengedar/processor/internal/workflow"
	"github.com/telmengedar/processor/internal/workspace"
)

var build string

const unstampedBuild = "unstamped"

const runDrainBound = 10 * time.Second

func main() {
	if len(os.Args) > 1 && os.Args[1] == "setup" {
		os.Exit(setup.Run(context.Background(), os.Args[2:], build, os.Stdin, os.Stderr, func(options *setup.Serving) int { return run(os.Stderr, options) }))
	}
	os.Exit(run(os.Stderr))
}

func run(human io.Writer, configuration ...*setup.Serving) int {
	var options *setup.Serving
	if len(configuration) > 0 {
		options = configuration[0]
	}
	logger := slog.New(slog.NewTextHandler(human, nil))
	logger.Info("processor build", "build", buildLabel())

	addr, err := boot.LoadHTTPAddr()
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	lanAddr, lanEnabled, err := boot.LoadLANAddr(addr)
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	graphCfg, err := boot.LoadGraph()
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	modelCfg, err := boot.LoadModel()
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	condenseCfg, condenseConfigured, err := boot.LoadCondenseModel()
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	workspaceDir, err := boot.LoadWorkspaceDir()
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	declaredFloors, err := boot.LoadModelFloors()
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	limits, err := boot.LoadLimits()
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	if err := checkShutdownGrace(limits.ShutdownGrace); err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	floors, sites, err := ports.Affordability(modelCfg.Protocol, declaredFloors, server.RunBound, limits.ModelTimeout)
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}
	ports.StateAffordability(logger, floors, sites, modelCfg.OpenAIProfile != nil)

	if err := ports.StateModelThinking(logger, "judgement", modelCfg); err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	fillCfg, fillFromJudgement := ports.FillModel(condenseCfg, condenseConfigured, modelCfg)
	if fillFromJudgement {
		logger.Info(ports.FillOnJudgementNotice)
	}
	if err := ports.StateModelThinking(logger, "fill", fillCfg); err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	operatorProfile, operatorToken, operatorEnabled, operatorErr := boot.LoadOperator()
	if operatorErr != nil {
		logger.Error("operator configuration unavailable")
		return 1
	}
	if operatorEnabled && operatorProfile.Model != modelCfg.ID {
		logger.Error("operator model differs from configured model")
		return 1
	}

	workflowToken, err := boot.LoadWorkflow()
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	workflowRoot, err := boot.LoadWorkflowRoot()
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	runsAddr, runsEnabled, err := boot.LoadRunsAddr(addr, lanAddr, workflowToken, workflowRoot)
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	scriptSandbox, err := boot.LoadScriptSandbox()
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		logger.Error("listen", "addr", addr, "error", err)
		return 1
	}

	defer ln.Close()
	var runsListener net.Listener
	if runsEnabled {
		runsListener, err = net.Listen("tcp", runsAddr)
		if err != nil {
			logger.Error("run entry listen", "addr", runsAddr, "error", err)
			return 1
		}
		defer runsListener.Close()
	}
	sampling := loop.Sampling{Temperature: modelCfg.Temperature, TopP: modelCfg.TopP}

	model, err := ports.Model(modelCfg, sampling, limits.ModelTimeout)
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}

	var files loop.FilePort
	if workspaceDir != "" {
		files = workspace.New(workspaceDir)
	}

	graph := divoid.NewClient(graphCfg.URL, graphCfg.Key, nil, logger)
	turn := loop.NewTurn(graph, model, files, systemtext.ComposeForMode, modelCfg.ID, logger)
	turn.Build = build
	turn.Floors = floors
	turn.Notes = graph

	fillPort, err := ports.Fill(fillCfg, ports.FillGraph(graph), logger)
	if err != nil {
		logger.Error("boot configuration", "error", err)
		return 1
	}
	turn.Fill = fillPort

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fillPort.Start(ctx)

	engine := &process.Engine{Graph: graph, Model: model.(completion.Model), Python: process.Python{Sandbox: scriptSandbox}, ContextBytes: limits.ContextBytes, RunBound: limits.RunBound}
	stateSandbox(logger, scriptSandbox, engine.Python.Check(ctx))
	if operatorEnabled {
		engine.Operator, operatorErr = process.NewOperator(ctx, engine, graph, operatorProfile, operatorToken, boot.LoadOutboundCredentials())
		if operatorErr != nil {
			logger.Error("operator profile qualification failed")
			return 1
		}
	}
	var runs *workflow.Runs
	if workflowRoot > 0 {
		runs = workflow.NewRuns(graph, workflowRoot, logger)
		if limits.RunRetention > 0 {
			runs.StartExpiry(graph, limits.RunRetention)
		} else {
			logger.Info("run records are kept, PROCESSOR_RUN_RETENTION is not set")
		}
	}
	reader := &workflow.Reader{Graph: graph, Lister: graph}
	var loops *workflow.Loops
	if operatorEnabled {
		reader.OperatorRoots = append([]int64{operatorProfile.DefinitionRoot, operatorProfile.RegistryRoot, operatorProfile.ControlRoot}, operatorProfile.DataRoots...)
		reader.OperatorPins = []int64{operatorProfile.Operator.ID, operatorProfile.Generator.ID, operatorProfile.ToolGenerator.ID}
	}
	if workflowRoot > 0 {
		loops = workflow.NewLoops(graph, reader, workflowRoot)
		loops.Python = engine.Python
	}
	workflowRoutes := workflowapi.New(workflowToken, reader, runs, loops, engine)
	if options != nil {
		workflowRoutes = workflowapi.WithTrustedAuth(workflowRoutes, setup.Accepted)
	}
	legacy := server.NewHandlerWithRuns(ctx, turn, runs, engine)
	main, lan := wireEndpoints(ln, lanAddr, lanEnabled, workflowRoutes, legacy, logger)
	if options != nil {
		main.handler = options.Auth.Wrap(main.handler)
		if lan != nil {
			lan.handler = options.Auth.Wrap(lan.handler)
		}
	}
	var runEntry *endpoint
	if runsListener != nil {
		runEntry = &endpoint{runsListener, workflowapi.NewRunEntry(workflowToken, runs, engine)}
	}
	taskDrained := drainTask(ctx, legacy.AwaitTask, logger, limits.ShutdownGrace)
	serveErr := serveAndDrain(ctx, main, lan, runs, logger, limits.ShutdownGrace, runEntry)
	stop()
	<-taskDrained
	if serveErr != nil {
		logger.Error("serve", "error", serveErr)
		return 1
	}

	return 0
}

func stateSandbox(logger *slog.Logger, mode string, failed error) {
	if failed != nil {
		logger.Error("python steps cannot run on this host, publishing them is refused while that lasts", "reason", failed, "sandbox", mode)
		return
	}
	logger.Info("python steps run in the sandbox", "sandbox", mode)
}

func checkShutdownGrace(grace time.Duration) error {
	if grace != 0 && grace < server.MinShutdownGrace {
		return fmt.Errorf("PROCESSOR_SHUTDOWN_GRACE is %s, below the %s a legacy run and its write-back need; raise it or leave it unset", grace, server.MinShutdownGrace)
	}
	return nil
}

func wireEndpoints(ln net.Listener, lanAddr string, lanEnabled bool, workflowRoutes, legacy http.Handler, logger *slog.Logger) (endpoint, *endpoint) {
	var lan *endpoint
	if lanEnabled {
		lan = listenLAN(lanAddr, composeLANMux(workflowRoutes), logger)
	}
	return endpoint{ln, composeMux(workflowRoutes, legacy)}, lan
}

func composeMux(workflowRoutes, legacy http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/workflow/", workflowRoutes)
	mux.Handle("/ui/", ui.Handler())
	mux.Handle("/", legacy)
	return mux
}

func composeLANMux(workflowRoutes http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/workflow/", workflowRoutes)
	mux.Handle("/ui/", ui.Handler())
	mux.Handle("/", http.NotFoundHandler())
	return mux
}

type endpoint struct {
	ln      net.Listener
	handler http.Handler
}

func listenLAN(addr string, handler http.Handler, logger *slog.Logger) *endpoint {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		logger.Error("lan listen failed, serving loopback only", "addr", addr, "error", err)
		return nil
	}
	return &endpoint{ln, handler}
}

func serveAndDrain(ctx context.Context, main endpoint, lan *endpoint, runs *workflow.Runs, logger *slog.Logger, grace time.Duration, runEntry *endpoint) error {
	serveCtx, stopServing := context.WithCancel(ctx)
	defer stopServing()

	var lanDone chan struct{}
	if lan != nil {
		lanDone = make(chan struct{})
		go func() {
			defer close(lanDone)
			if err := server.Serve(serveCtx, lan.ln, lan.handler, logger, grace); err != nil {
				logger.Error("lan serve", "error", err)
			}
		}()
	}

	var entryDone chan error
	if runEntry != nil {
		entryDone = make(chan error, 1)
		go func() {
			defer stopServing()
			entryDone <- server.ServeExposed(serveCtx, runEntry.ln, runEntry.handler, logger.With("listener", "runs"), grace)
		}()
	}

	err := server.Serve(serveCtx, main.ln, main.handler, logger, grace)
	stopServing()
	if lanDone != nil {
		<-lanDone
	}
	if runEntry != nil {
		err = errors.Join(err, <-entryDone)
	}
	if runs != nil {
		drain, cancel := context.WithTimeout(context.Background(), runDrainBound)
		runs.Close(drain)
		cancel()
	}
	return err
}

func drainTask(ctx context.Context, awaitTask func(context.Context) error, logger *slog.Logger, grace time.Duration) <-chan struct{} {
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		bounded, cancel := context.WithTimeout(context.Background(), server.GraceOrDefault(grace))
		defer cancel()
		if err := awaitTask(bounded); err != nil {
			logger.Warn("shutdown grace expired before the running task stored its receipt", "error", err)
		}
	}()
	return drained
}

func buildLabel() string {
	if build == "" {
		return unstampedBuild
	}
	return build
}
