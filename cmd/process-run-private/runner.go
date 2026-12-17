package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/runhttp"
)

type nativeGraph interface {
	process.Graph
	process.GraphWriter
	process.GraphLister
}

var errPin = errors.New("pin_refused")

type pinnedGraph struct {
	setup            *setupScalars
	applyInvocations int
	nativeGraph
	o                                                                             options
	reads, readBytes                                                              int
	lists, rows, listBytes, applies                                               int
	unknown, drift                                                                bool
	created, updated, unchanged, edgesAdded, edgesUpdated, edgesRemoved, affected int
	statuses                                                                      map[string]int
	resolved                                                                      map[int64]bool
}

func (g *pinnedGraph) Node(ctx context.Context, id int64, f loop.Filter) (loop.Anchor, bool, error) {
	g.reads++
	n, found, err := g.nativeGraph.Node(ctx, id, f)
	g.readBytes += len(n.Content)
	if id == g.o.processID || id == g.o.rootID {
		hash, kind := g.o.processHash, "process"
		if id == g.o.rootID {
			hash, kind = g.o.rootHash, "memory-root"
		}
		if err != nil || !found || n.ID != id || n.Type != kind || process.Hash(n.Content) != hash || id == g.o.rootID && n.Name != "Feedback memory (mamgo)" {
			g.drift = true
			return loop.Anchor{}, false, errPin
		}
	}
	return n, found, err
}
func (g *pinnedGraph) root(ctx context.Context) error {
	_, _, err := g.Node(ctx, g.o.rootID, nil)
	return err
}
func (g *pinnedGraph) ListGraph(ctx context.Context, s process.GraphReadScope, q process.GraphListQuery) (process.GraphListResult, error) {
	if s.Root != g.o.rootID {
		g.drift = true
		return process.GraphListResult{}, errPin
	}
	if err := g.root(ctx); err != nil {
		return process.GraphListResult{}, err
	}
	g.lists++
	r, e := g.nativeGraph.ListGraph(ctx, s, q)
	g.rows += len(r.Nodes)
	b, _ := json.Marshal(r)
	g.listBytes += len(b)
	return r, e
}
func (g *pinnedGraph) ApplyGraph(ctx context.Context, s process.GraphWriteScope, p process.GraphPlan) process.GraphApplyReport {
	g.applyInvocations++
	if s.Root != g.o.rootID {
		g.drift = true
		return process.GraphApplyReport{Status: "REJECTED"}
	}
	if g.root(ctx) != nil {
		return process.GraphApplyReport{Status: "REJECTED"}
	}
	g.applies++
	r := g.nativeGraph.ApplyGraph(ctx, s, p)
	if g.o.domainProfile == "setup-v1" {
		g.setup = &setupScalars{r.Status, r.NodesCreated, r.NodesUpdated, r.NodesUnchanged, r.EdgesAdded, r.EdgesUpdated, r.EdgesRemoved}
	}
	switch r.Status {
	case "UNKNOWN":
		g.unknown = true
	case "COMPLETED", "REJECTED", "FAILED":
	default:
		g.unknown = true
	}
	if g.statuses == nil {
		g.statuses = map[string]int{}
	}
	switch r.Status {
	case "UNKNOWN", "COMPLETED", "REJECTED", "FAILED":
		g.statuses[r.Status]++
	}
	g.created += r.NodesCreated
	g.updated += r.NodesUpdated
	g.unchanged += r.NodesUnchanged
	g.edgesAdded += r.EdgesAdded
	g.edgesUpdated += r.EdgesUpdated
	g.edgesRemoved += r.EdgesRemoved
	g.affected += len(r.Affected)
	if g.resolved == nil {
		g.resolved = map[int64]bool{}
	}
	for _, id := range r.Resolved {
		if id > 0 {
			g.resolved[id] = true
		}
	}
	return r
}
func validateSnapshot(s *process.Snapshot, o options) error {
	if s.ID != o.processID || s.Hash != o.processHash || s.Definition.Version != 2 || s.Hashes[o.rootID] != o.rootHash {
		return errPin
	}
	for _, step := range s.Steps {
		if step.Model != "" && string(step.Model) != approvedModel {
			return errPin
		}
		if step.Kind == "judgement" && step.Thinking != completion.NamedThinking("medium") {
			return errPin
		}
		if step.NoAnswerRetry != nil && step.NoAnswerRetry.Thinking != completion.NamedThinking("medium") {
			return errPin
		}
	}
	for _, t := range s.Tools {
		if t.Python != "" || t.Memory != nil {
			return errPin
		}
		switch t.Builtin {
		case "graphList":
			if t.GraphRead == nil || t.GraphRead.Root != o.rootID || t.GraphWrite != nil {
				return errPin
			}
		case "graphApply":
			if t.GraphWrite == nil || t.GraphWrite.Root != o.rootID || t.GraphRead != nil {
				return errPin
			}
		case "select":
			if t.GraphRead != nil || t.GraphWrite != nil {
				return errPin
			}
		default:
			return errPin
		}
	}
	return nil
}

type countedModel struct {
	model                  completion.Model
	cap, attempts, success int
}

func (m *countedModel) ModelID() string { return approvedModel }
func (m *countedModel) Complete(ctx context.Context, r completion.Request) (completion.Result, error) {
	if r.Thinking != completion.NamedThinking("medium") {
		return completion.Result{}, completion.ErrInvalidModel
	}
	if m.attempts >= m.cap {
		return completion.Result{}, completion.ErrModelBudgetRefused
	}
	m.attempts++
	v, e := m.model.Complete(ctx, r)
	if e == nil {
		m.success++
	}
	return v, e
}

func (m *countedModel) SelectModel(_ context.Context, id string) (completion.Model, error) {
	if id != approvedModel {
		return nil, completion.ErrInvalidModel
	}
	return m, nil
}

func execute(ctx context.Context, o options, request process.Request, graph nativeGraph, model completion.Model, limits boot.LimitsConfig) receipt {
	started := time.Now()
	r := receipt{HelperBuild: build, ProcessID: o.processID, ProcessSHA256: o.processHash, MemoryRootID: o.rootID, NativeStatus: "failed", NativeErrorCode: "pin_refused", Outcome: "failed", Hold: true, Model: approvedModel, ModelSource: "configured", Thinking: "medium"}
	if !validDomainBinding(o, compiledDomainBindings) {
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, o.deadline)
	defer cancel()
	g := &pinnedGraph{nativeGraph: graph, o: o}
	m := &countedModel{model: model, cap: o.calls}
	s, err := process.Load(ctx, g, process.Request{ProcessID: o.processID})
	if err != nil || validateSnapshot(s, o) != nil {
		return r
	}
	e := &process.Engine{Graph: g, Model: m, Python: process.Python{RequireNonDumpable: true}, ContextBytes: limits.ContextBytes, RunBound: limits.RunBound}
	response := runhttp.Run(ctx, e, request)
	r.NativeStatus = "failed"
	if response.Status == "completed" {
		r.NativeStatus = "completed"
	}
	r.NativeErrorCode = ""
	if response.Error != nil {
		r.NativeErrorCode = safeCode(response.Error.Code)
	}
	r.Outcome = "failed"
	if response.Error == nil && response.Status == "completed" {
		r.Outcome = "completed"
	}
	cancelled := ctx.Err() != nil || response.Error != nil && (response.Error.Code == "process_cancelled" || response.Error.Code == "shutdown")
	r.Hold = g.unknown || g.drift || cancelled
	if g.unknown || cancelled {
		r.Outcome = "unknown"
	}
	r.ElapsedMS = time.Since(started).Milliseconds()
	r.Attempts = m.attempts
	r.SuccessfulCompletions = m.success
	r.Reads = g.reads
	r.ReadBytes = g.readBytes
	r.Lists = g.lists
	r.Rows = g.rows
	r.ListBytes = g.listBytes
	r.Applies = g.applies
	r.NodesCreated = g.created
	r.NodesUpdated = g.updated
	r.NodesUnchanged = g.unchanged
	r.EdgesAdded = g.edgesAdded
	r.EdgesUpdated = g.edgesUpdated
	r.EdgesRemoved = g.edgesRemoved
	r.Affected = g.affected
	if o.domainProfile != "" {
		var hold bool
		output := response.Output
		if o.domainProfile == "setup-v1" {
			var valid bool
			output, valid = setupProjection(s, g, response, m.attempts)
			if !valid || cancelled {
				output = nil
				r.Hold = true
			}
		}
		r.Domain, r.DomainMeasurementsAvailable, hold = projectDomain(o.domainProfile, output)
		r.Hold = r.Hold || hold
	}
	r.ReceiptStatuses = g.statuses
	for id := range g.resolved {
		if len(r.ResolvedIDs) < 256 {
			r.ResolvedIDs = append(r.ResolvedIDs, id)
		}
	}
	return boundDomainReceipt(r)
}
