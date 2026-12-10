package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

func withRootOption(t *testing.T, g *graph, id int64, key string, value any) {
	t.Helper()
	node := g.nodes[id]
	var body map[string]any
	if err := json.Unmarshal([]byte(node.Content), &body); err != nil {
		t.Fatal(err)
	}
	body[key] = value
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	node.Content = string(raw)
	g.nodes[id] = node
}

func TestLoadAcceptsBudgetOptionsWithoutAnUpperBoundAndNamesTheOneThatIsWrong(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"maxVisits", "maxJudgements", "maxDispatches"} {
		for _, value := range []any{1, 33, 1000000} {
			g, p := authored(t, cyclicBudgetBlueprint("judgement", nil))
			withRootOption(t, g, p.ProcessID, key, value)
			s, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
			if err != nil {
				t.Fatalf("%s %v refused: %v", key, value, err)
			}
			got := map[string]int{"maxVisits": s.Definition.MaxVisits, "maxJudgements": s.Definition.MaxJudgements, "maxDispatches": s.Definition.MaxDispatches}
			if got[key] != value {
				t.Fatalf("%s loaded as %d, want %v", key, got[key], value)
			}
		}
		for _, value := range []any{0, -1, 1.5, "8"} {
			g, p := authored(t, cyclicBudgetBlueprint("judgement", nil))
			withRootOption(t, g, p.ProcessID, key, value)
			_, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
			failure, ok := err.(*process.Error)
			if !ok || failure.Code != "invalid_definition" {
				t.Fatalf("%s %v: want invalid_definition, got %v", key, value, err)
			}
			if (value == 0 || value == -1) && !strings.Contains(failure.Message, key) {
				t.Fatalf("%s %v: the refusal does not name the option: %q", key, value, failure.Message)
			}
		}
	}
}

func TestLoadRefusesBudgetOptionsOnAVersionOneDefinition(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"maxVisits", "maxJudgements", "maxDispatches"} {
		g, p := authored(t, process.GangolfChat("knowledge"))
		withRootOption(t, g, p.ProcessID, key, 5)
		if _, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID}); err == nil {
			t.Fatalf("a version-1 definition with %s loaded", key)
		}
	}
}

func TestADefinitionOfThreeHundredMembersLoads(t *testing.T) {
	t.Parallel()
	const count = 300
	b := process.Blueprint{Name: "long chain", Entry: "s0", Inputs: map[string]process.Declaration{"message": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}}
	for i := range count - 1 {
		key := fmt.Sprintf("s%d", i)
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: key, Name: key, Type: "process-step", Body: process.Step{Version: 1, Key: key, Kind: "judgement", Prompt: "p"}})
		b.Edges = append(b.Edges, process.DraftEdge{From: key, To: fmt.Sprintf("s%d", i+1), Default: true})
	}
	last := fmt.Sprintf("s%d", count-1)
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: last, Name: last, Type: "process-step", Body: process.Step{Version: 1, Key: last, Kind: "return", Output: map[string]any{"reply": "x"}}})
	g, p := authored(t, b)
	s, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
	if err != nil || len(s.Definition.Members) != count {
		t.Fatalf("members=%d err=%v", len(s.Definition.Members), err)
	}
	edges := 0
	for _, list := range s.Edges {
		edges += len(list)
	}
	if edges != count-1 {
		t.Fatalf("scenario broken: %d transitions", edges)
	}
}

func TestADefinitionWithThreeHundredReferenceEdgesLoads(t *testing.T) {
	t.Parallel()
	const count = 300
	b := process.Blueprint{Version: 2, Name: "many references", Entry: "s0", Inputs: map[string]process.Declaration{"message": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}}
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "prompt", Name: "prompt", Type: "process-prompt-template", Body: "Think."})
	for i := range count - 1 {
		key := fmt.Sprintf("s%d", i)
		b.Nodes = append(b.Nodes, process.DraftNode{Symbol: key, Name: key, Type: "process-step", Body: process.Step{Version: 2, Key: key, Kind: "judgement", Input: map[string]any{}}})
		b.Edges = append(b.Edges, process.DraftEdge{From: "prompt", To: key, Role: "prompt"}, process.DraftEdge{From: key, To: fmt.Sprintf("s%d", i+1), Default: true})
	}
	last := fmt.Sprintf("s%d", count-1)
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: last, Name: last, Type: "process-step", Body: process.Step{Version: 2, Key: last, Kind: "return", Output: map[string]any{"reply": "x"}}})
	g, p := authored(t, b)
	s, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
	if err != nil || len(s.References) != count-1 {
		t.Fatalf("references=%d err=%v", len(s.References), err)
	}
}

func TestExportKeepsEveryBudgetOption(t *testing.T) {
	t.Parallel()
	b := cyclicBudgetBlueprint("judgement", func(b *process.Blueprint) { b.MaxVisits, b.MaxJudgements, b.MaxDispatches = 7, 9, 11 })
	g, p := authored(t, b)
	s, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	exported, _, err := process.Export(s)
	if err != nil || exported.MaxVisits != 7 || exported.MaxJudgements != 9 || exported.MaxDispatches != 11 {
		t.Fatalf("exported budgets %d/%d/%d: %v", exported.MaxVisits, exported.MaxJudgements, exported.MaxDispatches, err)
	}
}

func TestLoadRefusesAnExceptionHandlerOnAVersionOneDefinition(t *testing.T) {
	t.Parallel()
	g, p := authored(t, process.GangolfChat("knowledge"))
	scenario := process.Request{ProcessID: p.ProcessID}
	loaded, err := process.Load(context.Background(), g, scenario)
	if err != nil {
		t.Fatal(err)
	}
	const handler = 9000
	body, err := json.Marshal(process.Step{Version: 1, Key: "handler", Kind: "return", Output: map[string]any{"reply": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	g.nodes[handler] = loop.Anchor{ID: handler, Type: "process-step", Name: "handler", Content: string(body)}
	withRootOption(t, g, p.ProcessID, "members", append(loaded.Definition.Members, process.Member{ID: handler, SHA256: process.Hash(string(body))}))
	withRootOption(t, g, p.ProcessID, "exception", handler)
	_, err = process.Load(context.Background(), g, scenario)
	failure, ok := err.(*process.Error)
	if !ok || failure.Code != "invalid_definition" || failure.Message != "exception handler requires v2" {
		t.Fatalf("want the version refusal, got %v", err)
	}
}
