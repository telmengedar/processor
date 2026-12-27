package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
)

func optionalSlotsBlueprint(version, definitionBytes int) process.Blueprint {
	items := []process.ContextItem{{Key: "small", Value: "small-value"}, {Key: "large", Value: strings.Repeat("x", 40000)}}
	b := process.Blueprint{Version: version, Name: "optional slots", Entry: "judge", Inputs: map[string]process.Declaration{"message": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}}
	if definitionBytes != 0 {
		b.ContextBytes = json.RawMessage(strconv.Itoa(definitionBytes))
	}
	judge := process.Step{Version: version, Key: "judge", Kind: "judgement", Context: items}
	if version == 1 {
		judge.Prompt = "Judge."
	} else {
		judge.Input = map[string]any{}
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "prompt", Name: "prompt", Type: "process-prompt-template", Body: "Judge."})
		b.Edges = append(b.Edges, process.DraftEdge{From: "prompt", To: "judge", Role: "prompt"})
	}
	b.Nodes = append(b.Nodes,
		process.DraftNode{Symbol: "judge", Name: "judge", Type: "process-step", Body: judge},
		process.DraftNode{Symbol: "done", Name: "done", Type: "process-step", Body: process.Step{Version: version, Key: "done", Kind: "return", Output: map[string]any{"reply": "done"}}},
	)
	b.Edges = append(b.Edges, process.DraftEdge{From: "judge", To: "done", Default: true})
	return b
}

func runUnderCeilings(t *testing.T, b process.Blueprint, deploymentBytes int) (process.Response, []completion.Request) {
	t.Helper()
	g, p := authored(t, b)
	requests := []completion.Request{}
	m := modelFunc(func(_ context.Context, r completion.Request) (completion.Result, error) {
		requests = append(requests, r)
		return completion.Result{Text: "ok"}, nil
	})
	response := (&process.Engine{Graph: g, Model: m, ContextBytes: deploymentBytes}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "hi"}})
	return response, requests
}

func TestOptionalSlotsAreAdmittedAgainstTheSmallerOfTheDeploymentAndDefinitionCeilings(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		deployment, definition int
		large                  bool
	}{
		{0, 0, true},
		{96 << 10, 0, true},
		{0, 96 << 10, true},
		{8000, 0, false},
		{0, 8000, false},
		{8000, 96 << 10, false},
		{96 << 10, 8000, false},
	} {
		for _, version := range []int{1, 2} {
			t.Run(fmt.Sprintf("v%d deployment %d definition %d", version, row.deployment, row.definition), func(t *testing.T) {
				t.Parallel()
				response, requests := runUnderCeilings(t, optionalSlotsBlueprint(version, row.definition), row.deployment)
				if response.Status != "completed" || len(requests) != 1 {
					t.Fatalf("run did not reach the model once: %+v requests=%d", response, len(requests))
				}
				sent := requests[0].Messages[1].Content
				admissions := response.Trace[0].Context
				if !admissions[0].Included || !strings.Contains(sent, "small-value") {
					t.Fatalf("the slot that fits was not admitted: %+v", admissions)
				}
				if admissions[1].Included != row.large || strings.Contains(sent, strings.Repeat("x", 40000)) != row.large {
					t.Fatalf("large slot included=%v bytes sent=%d, want included=%v", admissions[1].Included, len(sent), row.large)
				}
			})
		}
	}
}

func TestADefinitionCeilingAdmitsExactlyItsSizeAndRefusesOneByteMore(t *testing.T) {
	t.Parallel()
	blueprint := func(definitionBytes int) process.Blueprint {
		b := optionalSlotsBlueprint(2, definitionBytes)
		for i := range b.Nodes {
			if step, ok := b.Nodes[i].Body.(process.Step); ok && step.Key == "judge" {
				step.Context = []process.ContextItem{{Key: "required", Value: strings.Repeat("r", 500), Required: true}}
				b.Nodes[i].Body = step
			}
		}
		return b
	}
	response, requests := runUnderCeilings(t, blueprint(0), 0)
	if response.Status != "completed" || len(requests) != 1 {
		t.Fatalf("calibration run failed: %+v", response)
	}
	wire, _ := json.Marshal(requests[0].Messages)
	size := len(wire) + len("{}")

	response, requests = runUnderCeilings(t, blueprint(size), 0)
	if response.Status != "completed" || len(requests) != 1 {
		t.Fatalf("context of exactly %d bytes was refused: %+v", size, response)
	}
	response, requests = runUnderCeilings(t, blueprint(size-1), 0)
	if response.Error == nil || response.Error.Code != "context_bound" || len(requests) != 0 {
		t.Fatalf("context of %d bytes was accepted under %d: %+v", size, size-1, response)
	}
}

func TestTheOutgoingTransportIsBoundedOnlyWhenACeilingIsSet(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		deployment, definition int
		code                   string
	}{
		{0, 0, ""},
		{0, 8000, "transport_bound"},
		{8000, 0, "transport_bound"},
	} {
		b := optionalSlotsBlueprint(2, row.definition)
		for i := range b.Nodes {
			if step, ok := b.Nodes[i].Body.(process.Step); ok && step.Key == "judge" {
				step.Context = nil
				step.Exports = map[string]any{"carried": strings.Repeat("x", 40000)}
				b.Nodes[i].Body = step
			}
		}
		response, requests := runUnderCeilings(t, b, row.deployment)
		if len(requests) != 1 {
			t.Fatalf("%+v: the judgement did not run: %+v", row, response)
		}
		if row.code == "" && response.Status != "completed" {
			t.Fatalf("%+v: a 40000 byte export was refused without a ceiling: %+v", row, response.Error)
		}
		if row.code != "" && (response.Error == nil || response.Error.Code != row.code) {
			t.Fatalf("%+v: want %s, got %+v", row, row.code, response.Error)
		}
	}
}

func TestLoadTakesAPositiveIntegerContextBytesOfAnySizeAndNamesItWhenWrong(t *testing.T) {
	t.Parallel()
	for _, version := range []int{1, 2} {
		for _, value := range []int{1, 32769, 1 << 40} {
			g, p := authored(t, optionalSlotsBlueprint(version, 0))
			withRootOption(t, g, p.ProcessID, "contextBytes", value)
			s, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
			if err != nil || s.Definition.ContextBytes != value {
				t.Fatalf("v%d contextBytes %d refused: %v", version, value, err)
			}
		}
		for _, value := range []any{0, -1, 1.5, "8", nil, true} {
			g, p := authored(t, optionalSlotsBlueprint(version, 0))
			withRootOption(t, g, p.ProcessID, "contextBytes", value)
			_, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
			failure, ok := err.(*process.Error)
			if !ok || failure.Code != "invalid_definition" || !strings.Contains(failure.Message, "contextBytes") {
				t.Fatalf("v%d contextBytes %v: want invalid_definition naming the key, got %v", version, value, err)
			}
		}
	}
}

func TestContextBytesSurvivesExportAndImportOfAStoredDefinition(t *testing.T) {
	t.Parallel()
	for _, version := range []int{1, 2} {
		for _, stored := range []int{0, 8000} {
			g, p := authored(t, optionalSlotsBlueprint(version, stored))
			s, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
			if err != nil {
				t.Fatal(err)
			}
			exported, _, err := process.Export(s)
			if err != nil {
				t.Fatal(err)
			}
			wire, err := json.Marshal(exported)
			if err != nil || strings.Contains(string(wire), `"contextBytes"`) != (stored != 0) {
				t.Fatalf("v%d stored %d: exported %s: %v", version, stored, wire, err)
			}
			var sent process.Blueprint
			if err := json.Unmarshal(wire, &sent); err != nil {
				t.Fatal(err)
			}
			again, republished := authored(t, sent)
			s, err = process.Load(context.Background(), again, process.Request{ProcessID: republished.ProcessID})
			if err != nil || s.Definition.ContextBytes != stored {
				t.Fatalf("v%d stored %d came back as %+v: %v", version, stored, s, err)
			}
		}
	}
}
