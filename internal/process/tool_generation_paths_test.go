//go:build integration

package process

import (
	"context"
	"fmt"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
)

type gapPath struct {
	name             string
	seed             *Proposal
	choices          []string
	proposals        []Proposal
	rejects          bool
	dispatches, runs int
	generates        bool
}

func selecting(steps int) Blueprint {
	b := Blueprint{Version: 2, Name: "Selecting", Entry: "s1", Inputs: map[string]Declaration{"task": {Type: "string"}, "parameters": {Type: "object"}, "clarifications": {Type: "object"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: "pick", Type: "process-tool", Name: "select", Body: Tool{Version: 2, Name: "select", Description: "Submit typed data", Builtin: "select", Schema: unrestrictedObject()}},
		{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"answer": carried("answer")}}},
	}}
	for i := 1; i <= steps; i++ {
		key, next, exports := fmt.Sprintf("s%d", i), fmt.Sprintf("s%d", i+1), map[string]any{}
		if i == steps {
			next, exports = "finish", map[string]any{"answer": observed("absent")}
		}
		b.Nodes = append(b.Nodes, DraftNode{Symbol: key, Type: "process-step", Name: key, Body: Step{Version: 2, Key: key, Kind: "action", Input: map[string]any{}, Exports: exports}})
		b.Edges = append(b.Edges, DraftEdge{From: "pick", To: key, Role: "tool"}, DraftEdge{From: key, To: next, Default: true})
	}
	return b
}

func runGapPath(t *testing.T, path gapPath, pinned bool) (TaskUsage, string, []toolAttempt) {
	t.Helper()
	measuring := path.seed == nil
	choices, proposals := path.choices, path.proposals
	var store *operatorFixtureStore
	a := runLength()
	override := func(r completion.Request) (completion.Result, bool) {
		switch offeredTool(r) {
		case "choice_submission":
			decision := "generate"
			if measuring {
				decision, choices = choices[0], choices[1:]
			}
			descriptor := int64(0)
			if decision == "reuse" {
				descriptor = nodeOf(t, store, "process-capability")
			}
			question := ""
			if decision == "needs_input" {
				question = "Which unit?"
			}
			return taskSubmission("choice_submission", map[string]any{"decision": decision, "descriptorId": descriptor, "question": question}), true
		case "workflow_submission":
			if !measuring {
				return taskSubmission("workflow_submission", *path.seed), true
			}
			next := proposals[0]
			proposals = proposals[1:]
			return taskSubmission("workflow_submission", next), true
		case "assessment_submission":
			accepted := !measuring || !path.rejects
			return taskSubmission("assessment_submission", map[string]any{"accepted": accepted, "grounded": accepted, "explanation": "Judged."}), true
		}
		return authored(r, a.submission())
	}
	o, fixture, _ := groundingFixture(t, override)
	store = fixture
	if pinned {
		var err error
		if o, err = pinToolGenerator(t, o, store, ToolGeneratorBlueprintV3(o.Profile.Thinking)); err != nil {
			t.Fatal(err)
		}
	}
	c := NewTaskController(context.Background(), o)
	run := func(parameters map[string]any) TaskEvent {
		event, err := c.Start(context.Background(), TaskRequest{Task: "Convert the value.", Parameters: parameters})
		for err == nil && event.Outcome == "awaiting_input" {
			event, err = c.Input(context.Background(), event.TaskID, CallerAnswer{InputID: event.Input.InputID, Answer: "metres"})
		}
		if err != nil {
			t.Fatal(err)
		}
		return event
	}
	if !measuring {
		if seeded := run(map[string]any{"unit": "m"}); seeded.Outcome != "answered" {
			t.Fatalf("the seed did not publish: %+v", seeded)
		}
		measuring = true
	}
	event := run(map[string]any{})
	if event.Outcome != "missing_capability" || len(choices) != 0 || len(proposals) != 0 || nodesOfType(store, "capability-gap") != 1 {
		t.Fatalf("pinned=%v the path did not end in its gap: %+v unused choices=%v proposals=%d", pinned, event, choices, len(proposals))
	}
	return event.Usage, store.nodes[nodeOf(t, store, "capability-gap")].Content, attemptsOf(t, store)
}

func TestEveryGapPathKeepsMissingCapabilityWithToolGenerator(t *testing.T) {
	t.Parallel()
	child := func(b Blueprint, parameters map[string]string) Proposal {
		return Proposal{Outcome: "propose", TaskClass: "Convert a value", Examples: []string{}, Parameters: parameters, Blueprint: &b}
	}
	published := child(clarified(generatedFixtureBlueprint()), map[string]string{})
	needingUnit := child(clarified(generatedFixtureBlueprint()), map[string]string{"parameters.unit": "unit"})
	failingChild := child(clarified(exporting("reply.absent")), map[string]string{})
	dispatching := child(selecting(12), map[string]string{})
	refused := child(clarified(generatedFixtureBlueprint()), map[string]string{})
	refused.TaskClass = ""
	gap := gapProposal()
	for _, path := range []gapPath{
		{name: "plain", choices: []string{"generate"}, proposals: []Proposal{gap}, dispatches: 9, runs: 2, generates: true},
		{name: "ask, refused", choices: []string{"needs_input", "generate"}, proposals: []Proposal{refused, gap}, dispatches: 19, runs: 3, generates: true},
		{name: "publication asks", choices: []string{"generate", "generate"}, proposals: []Proposal{needingUnit, gap}, dispatches: 19, runs: 3, generates: true},
		{name: "reuse needs input", seed: &needingUnit, choices: []string{"reuse", "generate"}, proposals: []Proposal{refused, gap}, dispatches: 20, runs: 3, generates: true},
		{name: "ask, published child fails", choices: []string{"needs_input", "generate"}, proposals: []Proposal{failingChild, gap}, dispatches: 20, runs: 4, generates: true},
		{name: "reuse rejected, child fails", seed: &published, choices: []string{"reuse"}, proposals: []Proposal{failingChild, gap}, rejects: true, dispatches: 18, runs: 5},
		{name: "child brings the task to 32 dispatches", choices: []string{"needs_input", "generate"}, proposals: []Proposal{dispatching, gap}, dispatches: taskDispatchLimit, runs: 4},
	} {
		t.Run(path.name, func(t *testing.T) {
			t.Parallel()
			usage, recorded, attempts := runGapPath(t, path, false)
			if usage.Dispatches != path.dispatches || usage.Runs != path.runs || len(attempts) != 0 {
				t.Fatalf("the path is not the designed one: %+v %+v", usage, attempts)
			}
			pinnedUsage, pinnedRecorded, pinnedAttempts := runGapPath(t, path, true)
			outcome := "skipped"
			if path.generates {
				outcome = "qualified"
				usage.Runs++
				usage.ModelCalls += 2
				usage.Dispatches += 4
				usage.Visits += 5
				usage.InTokens += 8
				usage.OutTokens += 4
			}
			if pinnedUsage != usage || pinnedRecorded != recorded {
				t.Fatalf("usage %+v want %+v gap %s want %s", pinnedUsage, usage, pinnedRecorded, recorded)
			}
			if len(pinnedAttempts) != 1 || pinnedAttempts[0].Outcome != outcome {
				t.Fatalf("attempts %+v", pinnedAttempts)
			}
		})
	}
}
