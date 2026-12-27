package process

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func TestNativeListingModelSelectionRequiresProjection(t *testing.T) {
	origin := &graphListOrigin{budget: 262144}
	payload := &graphListPayload{data: map[string]any{"nodes": []any{map[string]any{"content": "small"}}, "count": 1}, origin: origin}
	for _, path := range []string{"", "nodes", "count"} {
		selected, err := v2Path(payload, path)
		if err != nil {
			t.Fatal(err)
		}
		for _, kind := range []string{"direct", "nested", "required", "optional"} {
			t.Run(path+"/"+kind, func(t *testing.T) {
				step := Step{Prompt: "p"}
				var input any = selected
				if kind == "nested" {
					input = map[string]any{"array": []any{selected}}
				}
				if kind == "required" || kind == "optional" {
					input = nil
					step.Context = []ContextItem{{Key: "selection", Value: budgetBinding("transport", "selection"), Required: kind == "required"}}
				}
				_, _, _, err := v2Messages(step, input, nil, &Snapshot{}, &transportRuntime{data: map[string]any{"selection": selected}, bound: math.MaxInt})
				if e, ok := err.(*Error); !ok || e.Code != "context_bound" || !strings.Contains(e.Message, "deterministic projection") {
					t.Fatalf("selected native accepted: %v", err)
				}
			})
		}
	}
}

func TestRetainedModelOriginValidationAndForgery(t *testing.T) {
	for _, v := range []any{(*graphListPayload)(nil), &graphListPayload{}, &graphListPayload{origin: &graphListOrigin{budget: 0}}, func() any {
		p := &graphListPayload{data: "12345", origin: &graphListOrigin{budget: 10}}
		return []any{p, p}
	}()} {
		if _, err := retainedModelBytes(v); err == nil {
			t.Fatal("invalid origin or aliases accepted")
		}
	}
	ordinary := map[string]any{"origin": map[string]any{"budget": 1048576}, "data": strings.Repeat("x", 40000)}
	n, err := retainedModelBytes(ordinary)
	if err != nil || n != transportBytes(ordinary) || n <= boundaryBytes {
		t.Fatalf("forgery got allowance: %d %v", n, err)
	}
	_, _, _, err = v2Messages(Step{Prompt: "p"}, ordinary, nil, &Snapshot{}, &transportRuntime{data: map[string]any{}, bound: boundaryBytes})
	if err == nil {
		t.Fatal("materialized oversized model input accepted")
	}
	p := &graphListPayload{data: strings.Repeat("x", 40000), origin: &graphListOrigin{budget: 50000}}
	q := &graphListPayload{data: p.data, origin: &graphListOrigin{budget: 50000}}
	if _, err := retainedModelBytes([]any{p, q}); err != nil {
		t.Fatal(err)
	}
}

func TestModelPhysicalBoundaryWithRetainedState(t *testing.T) {
	for _, row := range []struct{ scoped, fromDefinition bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		t.Run(fmt.Sprintf("scoped %v from definition %v", row.scoped, row.fromDefinition), func(t *testing.T) {
			scoped := row.scoped
			overhead := 0
			for _, delta := range []int{-1, 0, 1} {
				prompt := "p"
				if delta >= 0 {
					prompt = strings.Repeat("p", boundaryBytes-overhead+delta)
				}
				b := Blueprint{Version: 2, Name: "boundary", Inputs: map[string]Declaration{"query": {Type: "object"}}, Entry: "judge", Outputs: map[string]Declaration{"summary": {Type: "object"}}, Nodes: []DraftNode{
					{Symbol: "judge", Type: "process-step", Name: "judge", Body: Step{Version: 2, Key: "judge", Kind: "judgement", Input: map[string]any{}}},
					{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: prompt},
					{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"summary": map[string]any{}}}},
				}, Edges: []DraftEdge{{From: "prompt", To: "judge", Role: "prompt"}, {From: "judge", To: "done", Default: true}}}
				g := &draftGraph{nodes: map[int64]loop.Anchor{}}
				deployment := boundaryBytes
				if row.fromDefinition {
					b.ContextBytes, deployment = json.RawMessage(strconv.Itoa(boundaryBytes)), 0
				}
				pub, err := Import(context.Background(), g, b)
				if err != nil {
					t.Fatal(err)
				}
				calls := 0
				actual := 0
				model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
					calls++
					wire, _ := json.Marshal(r.Messages)
					if scoped {
						wire, _ = json.Marshal(map[string]any{"messages": r.Messages, "tools": r.Tools, "thinking": r.Thinking})
					}
					actual = len(wire) + transportBytes(map[string]any{})
					return completion.Result{Text: "ok"}, nil
				})
				e := &Engine{Graph: g, Model: model, ContextBytes: deployment}
				if scoped {
					snap, err := Load(context.Background(), g, Request{ProcessID: pub.ProcessID})
					if err != nil {
						t.Fatal(err)
					}
					e.scope = &taskScope{pin: Member{ID: pub.ProcessID, SHA256: snap.Hash}, budget: &TaskUsage{}, operator: &Operator{}}
				}
				response := e.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{}}})
				if delta < 0 {
					if calls != 1 || response.Error != nil {
						t.Fatalf("calibration: %+v", response)
					}
					overhead = actual - 1
					continue
				}
				if delta == 0 {
					if calls != 1 || actual != boundaryBytes || response.Error != nil {
						t.Fatalf("exact calls=%d bytes=%d response=%+v", calls, actual, response)
					}
				} else if calls != 0 || response.Error == nil || response.Error.Code != "context_bound" {
					t.Fatalf("overbound calls=%d response=%+v", calls, response)
				}
			}
		})
	}
}

func TestATaskScopeWithoutACeilingSendsAContextAbove32KiB(t *testing.T) {
	g := &draftGraph{nodes: map[int64]loop.Anchor{}}
	b := Blueprint{Version: 2, Name: "unbounded scope", Entry: "judge", Inputs: map[string]Declaration{"query": {Type: "object"}}, Outputs: map[string]Declaration{"summary": {Type: "object"}}, Nodes: []DraftNode{
		{Symbol: "judge", Type: "process-step", Name: "judge", Body: Step{Version: 2, Key: "judge", Kind: "judgement", Input: map[string]any{}}},
		{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: strings.Repeat("p", 40000)},
		{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"summary": map[string]any{}}}},
	}, Edges: []DraftEdge{{From: "prompt", To: "judge", Role: "prompt"}, {From: "judge", To: "done", Default: true}}}
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := Load(context.Background(), g, Request{ProcessID: pub.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	e := &Engine{Graph: g, Model: completionModel(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{Text: "ok"}, nil
	})}
	e.scope = &taskScope{pin: Member{ID: pub.ProcessID, SHA256: snap.Hash}, budget: &TaskUsage{}, operator: &Operator{}}
	response := e.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{}}})
	if calls != 1 || response.Error != nil {
		t.Fatalf("calls=%d response=%+v", calls, response)
	}
}
