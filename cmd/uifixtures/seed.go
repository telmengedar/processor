package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

const (
	operatorRoot  = 9000
	loopRoot      = 9100
	fillerCount   = 52
	extraRunCount = 22
)

type seeder struct {
	graph *memGraph
	runs  *workflow.Runs
	clock time.Time
}

func seed(ctx context.Context, g *memGraph, runs *workflow.Runs, loops *workflow.Loops, seedLoops bool) error {
	s := &seeder{graph: g, runs: runs, clock: epoch.Add(24 * time.Hour)}
	for i := 1; i <= fillerCount; i++ {
		filler, err := seedBlueprint("workflow-retry")
		if err != nil {
			return err
		}
		filler.Name = fmt.Sprintf("Fixture batch process %02d", i)
		published, err := process.Import(ctx, g, filler)
		if err != nil {
			return err
		}
		if i == 1 {
			root := g.nodes[published.ProcessID]
			root.RootNodeID = operatorRoot
			g.nodes[published.ProcessID] = root
		}
	}
	passthroughSeed, err := seedBlueprint("select")
	if err != nil {
		return err
	}
	passthrough, err := process.Import(ctx, g, passthroughSeed)
	if err != nil {
		return err
	}
	drifted, err := seedBlueprint("workflow-retry")
	if err != nil {
		return err
	}
	drifted.Name = "Counted workflow retry with a drifted member"
	driftedPublication, err := process.Import(ctx, g, drifted)
	if err != nil {
		return err
	}
	member := g.nodes[driftedPublication.Members["attempt"]]
	member.Content += " "
	g.nodes[member.ID] = member
	limitSeed, err := seedBlueprint("workflow-exception")
	if err != nil {
		return err
	}
	limit, err := process.Import(ctx, g, limitSeed)
	if err != nil {
		return err
	}
	retrySeed, err := seedBlueprint("workflow-retry")
	if err != nil {
		return err
	}
	retry, err := process.Import(ctx, g, retrySeed)
	if err != nil {
		return err
	}
	chatSeed, err := seedBlueprint("chat")
	if err != nil {
		return err
	}
	chat, err := process.Import(ctx, g, chatSeed)
	if err != nil {
		return err
	}
	forms, err := process.Import(ctx, g, formsShowcase())
	if err != nil {
		return err
	}
	if loops != nil && seedLoops {
		if err := seedLoopNodes(ctx, loops, chat.ProcessID, retry.ProcessID, passthrough.ProcessID, forms.ProcessID); err != nil {
			return err
		}
	}
	if runs != nil {
		s.record(chat, "completed", nil, "recall_context", "action", "assess_situation", "judgement", "execute_tool", "action", "refresh_context", "action", "assess_again", "judgement", "execute_tool", "action", "refresh_context", "action", "assess_again", "judgement", "load_persona", "action", "compose_response", "judgement", "check_draft", "judgement", "return_draft", "return")
		s.record(retry, "completed", nil, "initialize", "code", "attempt", "code", "check", "code", "retry", "code", "attempt", "code", "check", "code", "retry", "code", "attempt", "code", "check", "code", "finish", "return")
		s.record(retry, "failed", &process.Error{Code: "script_failed", Message: "the synthetic script raised an error"}, "initialize", "code", "attempt", "code")
		s.record(limit, "completed", nil, "initialize", "code", "attempt", "code", "check", "code", "retry", "code", "attempt", "code", "limit", "return")
		s.recordDrifted(retry)
		s.recordTruncated(passthrough)
		s.record(passthrough, "", nil, "transform", "action")
		for i := 0; i < extraRunCount; i++ {
			s.record(retry, "completed", nil, "initialize", "code", "attempt", "code", "check", "code", "finish", "return")
		}
	}
	return nil
}

func (s *seeder) identity(p process.Publication) process.Identity {
	root := s.anchor(p.ProcessID)
	return process.Identity{ID: root.ID, Name: root.Name, Hash: process.Hash(root.Content)}
}

func (s *seeder) trace(p process.Publication, failure *process.Error, steps []string) []process.Trace {
	rows := make([]process.Trace, 0, len(steps)/2)
	for i := 0; i < len(steps); i += 2 {
		key, kind := steps[i], steps[i+1]
		id := p.Members[key]
		row := process.Trace{Ordinal: i/2 + 1, StepID: id, Key: key, Kind: kind, Hash: process.Hash(s.anchor(id).Content), InputHash: process.Hash("input " + key), Outcome: "completed", ElapsedMS: int64(20 + 35*(i/2%4)), Context: []process.Admission{}, Offered: []int64{}}
		if kind == "judgement" {
			row.Context = []process.Admission{
				{Key: "persona", Node: p.Members["read"], Hash: process.Hash("persona"), Included: true},
				{Key: "history", Node: p.Members["recall"], Hash: process.Hash("history"), Included: i%4 == 0},
			}
			row.Offered = []int64{p.Members["read"], p.Members["recall"]}
			row.Usage = &loop.Usage{InTokens: 900 + 40*i, OutTokens: 60 + 5*i}
			row.Provider = &loop.Provider{Adapter: "fixture", Endpoint: "fixture.invalid"}
			row.Model, row.ModelSource = "fixture-model", "profile"
			row.TemplateHash, row.TransportHash = process.Hash("template "+key), process.Hash("transport "+key)
		}
		if kind == "return" {
			row.Outcome = "returned"
		}
		if key == "limit" {
			row.Exception = true
		}
		if next := i + 2; next < len(steps) && key != "limit" {
			row.Edge = s.edgeBetween(id, p.Members[steps[next]])
		}
		rows = append(rows, row)
	}
	if failure != nil {
		last := &rows[len(rows)-1]
		last.Outcome, last.Error = "failed", failure
	}
	return rows
}

func (s *seeder) anchor(id int64) loop.Anchor {
	node, _, _ := s.graph.Node(context.Background(), id, nil)
	return node
}

func (s *seeder) edgeBetween(from, to int64) *process.Edge {
	s.graph.mu.Lock()
	defer s.graph.mu.Unlock()
	for _, e := range s.graph.edges {
		if e.Source == from && e.Target == to {
			found := e
			return &found
		}
	}
	return nil
}

func (s *seeder) record(p process.Publication, status string, failure *process.Error, steps ...string) {
	trace := s.trace(p, failure, steps)
	response := process.Response{Process: s.identity(p), Status: status, Trace: trace, Error: failure}
	if status == "completed" {
		response.Output = map[string]any{"reply": "a synthetic reply"}
	}
	s.finish(map[string]any{"failures": 0}, response)
}

func (s *seeder) recordDrifted(p process.Publication) {
	trace := s.trace(p, nil, []string{"initialize", "code", "attempt", "code", "check", "code", "finish", "return"})
	identity := s.identity(p)
	identity.Hash = strings.Repeat("0", 64)
	s.finish(map[string]any{"failures": 0}, process.Response{Process: identity, Status: "completed", Output: map[string]any{"failures": 0}, Trace: trace})
}

func (s *seeder) recordTruncated(p process.Publication) {
	trace := s.trace(p, nil, []string{"transform", "action"})
	s.finish(map[string]any{"text": strings.Repeat("synthetic words ", 1200)}, process.Response{Process: s.identity(p), Status: "completed", Output: map[string]any{"reply": "SYNTHETIC"}, Trace: trace})
}

func (s *seeder) finish(arguments map[string]any, response process.Response) {
	s.clock = s.clock.Add(7 * time.Minute)
	s.runs.Record(workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaWorkflow, Started: s.clock, Elapsed: time.Duration(len(response.Trace)) * 450 * time.Millisecond, Request: process.Request{Arguments: arguments}, Response: response})
}

func seedLoopNodes(ctx context.Context, loops *workflow.Loops, chatProcess, retry, passthrough, forms int64) error {
	if _, err := loops.Create(ctx, workflow.NewLoop{Name: "Forms showcase", Description: "A loop with a tool that remembers (effectful), a tool that asks the caller, and a code step, to look at the step and tool forms.", Adopt: &forms, Note: "adopted"}); err != nil {
		return err
	}
	if _, err := loops.Create(ctx, workflow.NewLoop{Name: "Text passthrough", Description: "A version 1 revision: it can be viewed and made current, but not edited.", Adopt: &passthrough, Note: "adopted"}); err != nil {
		return err
	}
	if _, err := loops.Create(ctx, workflow.NewLoop{Name: "Retry counter", Description: "A loop with a single revision.", Adopt: &retry, Note: "adopted"}); err != nil {
		return err
	}
	chat, err := loops.Create(ctx, workflow.NewLoop{Name: "Fixture chat", Description: "The chat loop with three revisions, the newest not current.", Adopt: &chatProcess, Note: "adopted from the running revision"})
	if err != nil {
		return err
	}
	current, added := chat.Loop.Current.ID, ""
	var view workflow.LoopView
	for _, wording := range []string{"Keep answers short.", "Answer in the language of the user."} {
		added += "\n\n" + wording
		blueprint, err := seedBlueprint("chat")
		if err != nil {
			return err
		}
		for i := range blueprint.Nodes {
			if text, ok := blueprint.Nodes[i].Body.(string); ok && blueprint.Nodes[i].Type == "process-prompt-template" {
				blueprint.Nodes[i].Body = text + added
				break
			}
		}
		published, err := loops.Publish(ctx, chat.Loop.ID, workflow.NewRevision{BaseRevision: current, Blueprint: blueprint, Note: wording})
		if err != nil {
			return err
		}
		view, current = published.Loop, published.Loop.Current.ID
	}
	_, err = loops.SetCurrent(ctx, chat.Loop.ID, workflow.CurrentChange{RevisionID: view.History[1].Revision, BaseRevision: current})
	return err
}
