package process

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

type budgetGraph struct {
	*draftGraph
	result GraphListResult
	reads  int
}

func (g *budgetGraph) ListGraph(context.Context, GraphReadScope, GraphListQuery) (GraphListResult, error) {
	g.reads++
	return g.result, nil
}
func budgetBinding(source, path string) map[string]any {
	return map[string]any{"source": source, "path": path}
}
func budgetBlueprint(budget *int) Blueprint {
	scope := map[string]any{"root": map[string]any{"nodeRef": "root"}, "maxNodes": 100}
	if budget != nil {
		scope["resultBytes"] = *budget
	}
	return Blueprint{Version: 2, Name: "Listing budget", Entry: "list", Inputs: map[string]Declaration{"query": {Type: "object"}}, Outputs: map[string]Declaration{"summary": {Type: "object"}}, Nodes: []DraftNode{
		{Symbol: "root", Type: "knowledge", Name: "root", Body: "synthetic"},
		{Symbol: "tool", Type: "process-tool", Name: "listing", Body: map[string]any{"version": 2, "name": "listing", "description": "Read synthetic rows.", "builtin": "graphList", "schema": Schema{Type: "object", AdditionalProperties: true}, "graphRead": scope}},
		{Symbol: "list", Type: "process-step", Name: "list", Body: Step{Version: 2, Key: "list", Kind: "action", Input: map[string]any{"query": budgetBinding("argument", "query")}, Exports: map[string]any{"listing": budgetBinding("result", "value")}}},
		{Symbol: "consume", Type: "process-step", Name: "consume", Body: Step{Version: 2, Key: "consume", Kind: "code", Input: map[string]any{"listing": budgetBinding("transport", "listing")}, Exports: map[string]any{"summary": budgetBinding("local", "result")}}},
		{Symbol: "code", Type: "process-step-code", Name: "consume code", Body: "import hashlib\ndef execute(c):\n listing=c.pop('listing')\n text=''.join(n.content for n in listing.nodes)\n return {'mode':'result','value':{'count':listing.count,'hash':hashlib.sha256(text.encode()).hexdigest(),'last':listing.nodes[-1].name}}\ndef traversal(c): return None"},
	}, Edges: []DraftEdge{{From: "tool", To: "list", Role: "tool"}, {From: "list", To: "consume", Default: true}, {From: "code", To: "consume", Role: "code"}}}
}

func TestGraphListAuthoredBudgetReachesDeterministicConsumer(t *testing.T) {
	p := sandboxPython(t)
	budget := 256 << 10
	g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{}, Count: 10}}
	text := ""
	for i := 0; i < 10; i++ {
		content := strings.Repeat("x", 10000)
		g.result.Nodes = append(g.result.Nodes, GraphListNode{ID: int64(i + 1), Type: "fact", Name: "row", Content: content})
		text += content
	}
	g.result.Nodes[9].Name = "final row"
	serialized, err := json.Marshal(g.result)
	if err != nil {
		t.Fatal(err)
	}
	if len(serialized) <= MaxContextBytes || len(serialized) >= budget {
		t.Fatal("fixture did not exceed ordinary budget within authored allowance")
	}
	t.Logf("compactResultBytes=%d authoredResultBytes=%d defaultTransportBytes=%d count=%d", len(serialized), budget, MaxContextBytes, g.result.Count)
	pub, err := Import(context.Background(), g, budgetBlueprint(&budget))
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	model := completionModel(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{}, nil
	})
	result := (&Engine{Graph: g, Python: p, Model: model}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	raw, _ := json.Marshal(result.Output)
	var output struct {
		Summary struct {
			Count int    `json:"count"`
			Hash  string `json:"hash"`
			Last  string `json:"last"`
		} `json:"summary"`
	}
	_ = json.Unmarshal(raw, &output)
	if result.Status != "completed" || result.Error != nil || output.Summary.Count != 10 || output.Summary.Hash != Hash(text) || output.Summary.Last != "final row" || calls != 0 || g.reads != 1 {
		t.Fatalf("pipeline %+v output=%s calls=%d reads=%d", result, raw, calls, g.reads)
	}
}

func budgetForwardBlueprint(budget *int, path string, aliases bool) Blueprint {
	b := budgetBlueprint(budget)
	b.Nodes = b.Nodes[:4]
	b.Edges = b.Edges[:2]
	b.Nodes[3].Body = Step{Version: 2, Key: "consume", Kind: "return", Output: map[string]any{"summary": budgetBinding("transport", "listing"+path)}}
	if path == ".count" {
		b.Outputs["summary"] = Declaration{Type: "integer"}
	}
	if path == ".nodes" {
		b.Outputs["summary"] = Declaration{Type: "array"}
	}
	if path == ".nodes" {
		step := b.Nodes[2].Body.(Step)
		step.Exports = map[string]any{"listing": budgetBinding("result", "value.nodes")}
		b.Nodes[2].Body = step
		step = b.Nodes[3].Body.(Step)
		step.Output = map[string]any{"summary": budgetBinding("transport", "listing")}
		b.Nodes[3].Body = step
	}
	if aliases {
		step := b.Nodes[2].Body.(Step)
		step.Exports = map[string]any{"listing": budgetBinding("result", "value"), "alias": budgetBinding("result", "value")}
		b.Nodes[2].Body = step
	}
	return b
}

func TestGraphListPayloadForwardAndReturn(t *testing.T) {
	for _, path := range []string{"", ".nodes", ".count"} {
		t.Run(path, func(t *testing.T) {
			budget := 262144
			g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 100000)}}, Count: 1}}
			pub, err := Import(context.Background(), g, budgetForwardBlueprint(&budget, path, false))
			if err != nil {
				t.Fatal(err)
			}
			response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
			actual, _ := json.Marshal(response.Output["summary"])
			var expected []byte
			if path == "" {
				expected, _ = json.Marshal(g.result)
			} else if path == ".count" {
				expected, _ = json.Marshal(g.result.Count)
			} else {
				expected, _ = json.Marshal(g.result.Nodes)
			}
			var left, right any
			_ = json.Unmarshal(actual, &left)
			_ = json.Unmarshal(expected, &right)
			if response.Status != "completed" || response.Error != nil || !reflect.DeepEqual(left, right) {
				t.Fatalf("forward failed %+v", response)
			}
		})
	}
}

func TestGraphListBudgetExactJSONBoundary(t *testing.T) {
	contextText := "é<&\"\n"
	result := GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Name: contextText, Content: contextText, Edges: &[]GraphListEdge{{Source: 1, Target: 2, LinkType: "None", Context: &contextText}}}}, Count: 1}
	raw, _ := json.Marshal(result)
	for _, difference := range []int{0, -1} {
		t.Run(fmt.Sprint(difference), func(t *testing.T) {
			budget := len(raw) + difference
			g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: result}
			b := budgetForwardBlueprint(&budget, "", false)
			step := b.Nodes[2].Body.(Step)
			step.Exports = map[string]any{"listing": budgetBinding("result", "")}
			b.Nodes[2].Body = step
			pub, err := Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
			rawOutput, _ := json.Marshal(response.Output)
			var output struct {
				Summary struct {
					OK    bool            `json:"ok"`
					Value json.RawMessage `json:"value"`
					Error *Error          `json:"error"`
				} `json:"summary"`
			}
			_ = json.Unmarshal(rawOutput, &output)
			if difference == 0 {
				if response.Status != "completed" || response.Error != nil || !output.Summary.OK {
					t.Fatalf("exact budget failed %+v", response)
				}
			} else if response.Status != "completed" || output.Summary.OK || output.Summary.Value != nil || output.Summary.Error == nil || output.Summary.Error.Code != "tool_output_bound" {
				t.Fatalf("partial overflow %+v", response)
			}
		})
	}
}

func TestGraphListBudgetAbsentPreservesDefault(t *testing.T) {
	g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 100000)}}, Count: 1}}
	pub, err := Import(context.Background(), g, budgetForwardBlueprint(nil, "", false))
	if err != nil {
		t.Fatal(err)
	}
	response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	if response.Status == "completed" || response.Output != nil {
		t.Fatalf("omitted budget widened %+v", response)
	}
}

func TestGraphListHostCeilingBeforeRead(t *testing.T) {
	for _, test := range []struct {
		budget, ceiling int
		allowed         bool
	}{{1 << 20, 0, true}, {(1 << 20) + 1, 0, false}, {262144, 65536, false}, {262144, -1, false}} {
		t.Run(fmt.Sprint(test), func(t *testing.T) {
			g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{}, Count: 0}}
			pub, err := Import(context.Background(), g, budgetForwardBlueprint(&test.budget, "", false))
			if err != nil {
				t.Fatal(err)
			}
			response := (&Engine{Graph: g, GraphListResultBytesCeiling: test.ceiling}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
			if test.allowed {
				if g.reads != 1 || response.Status != "completed" {
					t.Fatalf("default ceiling %+v reads%d", response, g.reads)
				}
			} else if g.reads != 0 || response.Output != nil {
				t.Fatalf("host ceiling bypass %+v reads%d", response, g.reads)
			}
		})
	}
}

func TestGraphListPayloadAliasBudget(t *testing.T) {
	result := GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 50000)}}, Count: 1}
	raw, _ := json.Marshal(result)
	budget := len(raw)
	g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: result}
	pub, err := Import(context.Background(), g, budgetForwardBlueprint(&budget, "", true))
	if err != nil {
		t.Fatal(err)
	}
	response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	if response.Error == nil || response.Error.Code != "transport_bound" || response.Output != nil {
		t.Fatalf("aliases multiplied allowance %+v", response)
	}
}

func TestGraphListBudgetDoesNotReachPrompt(t *testing.T) {
	budget := 262144
	g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 100000)}}, Count: 1}}
	b := budgetForwardBlueprint(&budget, "", false)
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Constant small prompt"})
	b.Nodes[3].Body = Step{Version: 2, Key: "consume", Kind: "judgement", Input: map[string]any{"listing": budgetBinding("transport", "listing")}}
	b.Edges = append(b.Edges, DraftEdge{From: "prompt", To: "consume", Role: "prompt"}, DraftEdge{From: "consume", To: "done", Default: true})
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"summary": map[string]any{"done": true}}}})
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	model := completionModel(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{}, nil
	})
	response := (&Engine{Graph: g, Model: model}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	if calls != 0 || response.Status == "completed" || response.Error == nil || g.reads != 1 {
		t.Fatalf("large payload reached prompt %+v calls%d", response, calls)
	}
	g.result.Nodes[0].Content = "small"
	_ = (&Engine{Graph: g, Model: model}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	if calls != 0 || g.reads != 2 {
		t.Fatalf("small native selection was not refused: calls%d reads%d", calls, g.reads)
	}
}

func TestGraphListPayloadForgeryAndScriptCopy(t *testing.T) {
	p := sandboxPython(t)
	budget := 262144
	for _, mode := range []string{"ordinary argument", "script copy"} {
		t.Run(mode, func(t *testing.T) {
			g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 40000)}}, Count: 1}}
			b := budgetBlueprint(&budget)
			if mode == "script copy" {
				b.Nodes[4].Body = "def execute(c):\n listing=c.pop('listing')\n return {'mode':'result','value':listing}\ndef traversal(c): return None"
			} else {
				b.Inputs["forged"] = Declaration{Type: "object"}
				step := b.Nodes[2].Body.(Step)
				step.Exports = map[string]any{"listing": budgetBinding("argument", "forged")}
				b.Nodes[2].Body = step
			}
			pub, err := Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			args := map[string]any{"query": map[string]any{"type": "fact"}}
			if mode == "ordinary argument" {
				args["forged"] = map[string]any{"data": jsonValue(g.result), "origin": "listing", "budget": budget}
			}
			response := (&Engine{Graph: g, Python: p}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: args})
			if response.Status == "completed" || response.Error == nil || response.Error.Code != "transport_bound" || response.Output != nil {
				t.Fatalf("unissued JSON gained budget %+v", response)
			}
		})
	}
}

func TestGraphListBudgetAuthoredValidationAndHash(t *testing.T) {
	for _, value := range []string{"null", "0", "-1", "1.5", "9223372036854775807999"} {
		var tool Tool
		if decode(`{"version":2,"name":"listing","description":"read","builtin":"graphList","schema":{"type":"object"},"graphRead":{"root":1,"maxNodes":100,"resultBytes":`+value+`}}`, &tool) == nil {
			t.Fatalf("invalid authored budget accepted %s", value)
		}
	}
	previous := ""
	for _, value := range []int{262144, 1048576} {
		g := &draftGraph{nodes: map[int64]loop.Anchor{}}
		pub, err := Import(context.Background(), g, budgetForwardBlueprint(&value, "", false))
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := Load(context.Background(), g, Request{ProcessID: pub.ProcessID})
		if err != nil {
			t.Fatal(err)
		}
		tool := snapshot.Tools[pub.Members["tool"]]
		if tool.GraphRead.ResultBytes == nil || *tool.GraphRead.ResultBytes != value {
			t.Fatal("authored value lost")
		}
		current := snapshot.Hashes[pub.Members["tool"]]
		if current == "" {
			t.Fatal("missing tool hash")
		}
		if previous != "" && current == previous {
			t.Fatal("budget not hash pinned")
		}
		previous = current
		exported, _, err := Export(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		round := &draftGraph{nodes: map[int64]loop.Anchor{}}
		roundPub, err := Import(context.Background(), round, exported)
		if err != nil {
			t.Fatal(err)
		}
		roundSnapshot, err := Load(context.Background(), round, Request{ProcessID: roundPub.ProcessID})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, tool := range roundSnapshot.Tools {
			if tool.Builtin == "graphList" {
				found = tool.GraphRead.ResultBytes != nil && *tool.GraphRead.ResultBytes == value
			}
		}
		if !found {
			t.Fatal("roundtrip lost budget")
		}
	}
}

func TestGraphListBudgetDoesNotWidenOtherTool(t *testing.T) {
	budget := 262144
	g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 100000)}}, Count: 1}}
	b := budgetForwardBlueprint(&budget, "", false)
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "select", Type: "process-tool", Name: "select", Body: Tool{Version: 2, Name: "select", Description: "Forward ordinary supplied data.", Builtin: "select", Schema: Schema{Type: "object", AdditionalProperties: true}}}, DraftNode{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"summary": budgetBinding("transport", "summary")}}})
	b.Nodes[3].Body = Step{Version: 2, Key: "consume", Kind: "action", Input: map[string]any{"ordinary": strings.Repeat("x", 40000), "listing": budgetBinding("transport", "listing")}, Exports: map[string]any{"summary": budgetBinding("result", "ordinary")}}
	b.Edges = append(b.Edges, DraftEdge{From: "select", To: "consume", Role: "tool"}, DraftEdge{From: "consume", To: "done", Default: true})
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	if g.reads != 1 || response.Error == nil || response.Error.Code != "transport_bound" || response.Output != nil {
		t.Fatalf("other tool widened: %+v reads%d", response, g.reads)
	}
}

func TestGraphListReturnAliasesKeepOriginBound(t *testing.T) {
	result := GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 50000)}}, Count: 1}
	raw, _ := json.Marshal(result)
	budget := len(raw)
	g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: result}
	b := budgetForwardBlueprint(&budget, "", false)
	b.Outputs["alias"] = Declaration{Type: "object"}
	step := b.Nodes[3].Body.(Step)
	step.Output = map[string]any{"summary": budgetBinding("transport", "listing"), "alias": budgetBinding("transport", "listing")}
	b.Nodes[3].Body = step
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	if response.Error == nil || response.Error.Code != "transport_bound" || response.Output != nil {
		t.Fatalf("return aliases escaped bound %+v", response)
	}
}

func TestGraphListNativeActionConsumesDetachedData(t *testing.T) {
	for _, path := range []string{"", ".count"} {
		t.Run(path, func(t *testing.T) {
			budget := 262144
			g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 100000)}}, Count: 1}}
			b := budgetForwardBlueprint(&budget, "", false)
			nativeBuiltin := "select"
			resultPath := ""
			if path != "" {
				nativeBuiltin = "read_node"
				resultPath = "value"
			}
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "select", Type: "process-tool", Name: "select", Body: Tool{Version: 2, Name: "select", Description: "Consume native data.", Builtin: nativeBuiltin, Schema: Schema{Type: "object", AdditionalProperties: true}}}, DraftNode{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"summary": budgetBinding("transport", "summary")}}})
			var input any = budgetBinding("transport", "listing")
			if path != "" {
				input = map[string]any{"id": budgetBinding("transport", "listing"+path)}
			}
			b.Nodes[3].Body = Step{Version: 2, Key: "consume", Kind: "action", Input: input, Exports: map[string]any{"summary": budgetBinding("result", resultPath)}}
			b.Edges = append(b.Edges, DraftEdge{From: "select", To: "consume", Role: "tool"}, DraftEdge{From: "consume", To: "done", Default: true})
			pub, err := Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
			if path == "" {
				if response.Error == nil || response.Error.Code != "transport_bound" || response.Output != nil {
					t.Fatalf("native action acquired origin allowance %+v", response)
				}
			} else if response.Status != "completed" || response.Error != nil || fmt.Sprint(response.Output["summary"].(map[string]any)["id"]) != fmt.Sprint(pub.ProcessID) {
				t.Fatalf("nested scalar not materialized %+v", response)
			}
		})
	}
}

func TestGraphListOmittedBudgetAfterIssuedPayload(t *testing.T) {
	budget := 262144
	g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 100000)}}, Count: 1}}
	b := budgetForwardBlueprint(&budget, "", false)
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "unbudgeted", Type: "process-tool", Name: "unbudgeted", Body: map[string]any{"version": 2, "name": "unbudgeted", "description": "Read at existing default.", "builtin": "graphList", "schema": Schema{Type: "object", AdditionalProperties: true}, "graphRead": map[string]any{"root": map[string]any{"nodeRef": "root"}, "maxNodes": 100}}}, DraftNode{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"summary": budgetBinding("transport", "summary")}}})
	b.Nodes[3].Body = Step{Version: 2, Key: "consume", Kind: "action", Input: map[string]any{"query": map[string]any{"type": "fact"}}, Exports: map[string]any{"summary": budgetBinding("result", "")}}
	b.Edges = append(b.Edges, DraftEdge{From: "unbudgeted", To: "consume", Role: "tool"}, DraftEdge{From: "consume", To: "done", Default: true})
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	raw, _ := json.Marshal(response.Output)
	var output struct {
		Summary struct {
			OK    bool            `json:"ok"`
			Value json.RawMessage `json:"value"`
			Error *Error          `json:"error"`
		} `json:"summary"`
	}
	_ = json.Unmarshal(raw, &output)
	if response.Status != "completed" || g.reads != 2 || output.Summary.OK || output.Summary.Value != nil || output.Summary.Error == nil || output.Summary.Error.Code != "tool_output_bound" {
		t.Fatalf("omitted budget inherited allowance %+v output%s reads%d", response, raw, g.reads)
	}
}

func TestGraphListAbsentBudgetTypedScopeRoundTrip(t *testing.T) {
	b := budgetForwardBlueprint(nil, "", false)
	b.Nodes[1].Body = Tool{Version: 2, Name: "listing", Description: "Read at existing default.", Builtin: "graphList", Schema: Schema{Type: "object", AdditionalProperties: true}, GraphRead: &GraphReadScope{Root: 2, MaxNodes: 100}}
	g := &draftGraph{nodes: map[int64]loop.Anchor{}}
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := Load(context.Background(), g, Request{ProcessID: pub.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	exported, _, err := Export(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(exported)
	if strings.Contains(string(raw), `"resultBytes"`) {
		t.Fatalf("omitted budget became explicit: %s", raw)
	}
	round := &draftGraph{nodes: map[int64]loop.Anchor{}}
	roundPub, err := Import(context.Background(), round, exported)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(context.Background(), round, Request{ProcessID: roundPub.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range loaded.Tools {
		if tool.GraphRead != nil && tool.GraphRead.ResultBytes != nil {
			t.Fatal("absent budget gained allowance")
		}
	}
}

func TestGraphListExceptionReturnKeepsOriginBound(t *testing.T) {
	for _, aliases := range []bool{false, true} {
		t.Run(fmt.Sprint(aliases), func(t *testing.T) {
			result := GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 50000)}}, Count: 1}
			raw, _ := json.Marshal(result)
			budget := len(raw)
			b := budgetForwardBlueprint(&budget, "", false)
			b.MaxVisits = 1
			b.Exception = "handler"
			output := map[string]any{"summary": budgetBinding("transport", "listing")}
			if aliases {
				b.Outputs["alias"] = Declaration{Type: "object"}
				output["alias"] = budgetBinding("transport", "listing")
			}
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "handler", Type: "process-step", Name: "handler", Body: Step{Version: 2, Key: "handler", Kind: "return", Output: output}})
			g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: result}
			pub, err := Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
			if g.reads != 1 || response.Error == nil || response.Error.Code != "visit_limit" || len(response.Trace) != 2 || !response.Trace[1].Exception {
				t.Fatalf("exception path not reached %+v", response)
			}
			if aliases {
				if response.Output != nil || response.Trace[1].Error == nil || response.Trace[1].Error.Code != "transport_bound" {
					t.Fatalf("exception aliases escaped %+v", response)
				}
			} else if response.Output == nil || response.Trace[1].Error != nil {
				t.Fatalf("valid exception forwarding failed %+v", response)
			}
		})
	}
}

func TestGraphListDistinctIssuedResultsKeepSeparateBudgets(t *testing.T) {
	result := GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 50000)}}, Count: 1}
	raw, _ := json.Marshal(result)
	budget := len(raw)
	g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: result}
	b := budgetForwardBlueprint(&budget, "", false)
	b.Nodes[3].Body = Step{Version: 2, Key: "consume", Kind: "action", Input: map[string]any{"query": map[string]any{"type": "fact"}}, Exports: map[string]any{"first": budgetBinding("transport", "listing"), "second": budgetBinding("result", "value")}}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"summary": map[string]any{"first": budgetBinding("transport", "first"), "second": budgetBinding("transport", "second")}}}})
	b.Edges = append(b.Edges, DraftEdge{From: "tool", To: "consume", Role: "tool"}, DraftEdge{From: "consume", To: "done", Default: true})
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
	encoded, _ := json.Marshal(response.Output)
	if response.Status != "completed" || response.Error != nil || g.reads != 2 || len(encoded) < 2*budget {
		t.Fatalf("independent origins shared allowance %+v reads%d size%d", response, g.reads, len(encoded))
	}
}

func TestGraphListFinalReturnSubtreeAliasBoundary(t *testing.T) {
	result := GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 50000)}}, Count: 1}
	rootRaw, _ := json.Marshal(result)
	nodesRaw, _ := json.Marshal(result.Nodes)
	for _, difference := range []int{-1, 0} {
		t.Run(fmt.Sprint(difference), func(t *testing.T) {
			budget := len(rootRaw) + len(nodesRaw) + difference
			g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: result}
			b := budgetForwardBlueprint(&budget, "", false)
			step := b.Nodes[3].Body.(Step)
			step.Output = map[string]any{"summary": map[string]any{"root": budgetBinding("transport", "listing"), "nodes": budgetBinding("transport", "listing.nodes")}}
			b.Nodes[3].Body = step
			pub, err := Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
			if difference < 0 {
				if response.Error == nil || response.Error.Code != "transport_bound" || response.Output != nil {
					t.Fatalf("subtree lost origin %+v", response)
				}
			} else if response.Status != "completed" || response.Error != nil {
				t.Fatalf("fitting aliases refused %+v", response)
			}
		})
	}
}

func TestGraphListReturnPreservesLegacyOrdinaryData(t *testing.T) {
	for _, carried := range []bool{false, true} {
		t.Run(fmt.Sprint(carried), func(t *testing.T) {
			var budget *int
			content := "small"
			if carried {
				n := 262144
				budget = &n
				content = strings.Repeat("x", 50000)
			}
			g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: content}}, Count: 1}}
			b := budgetForwardBlueprint(budget, "", false)
			b.Inputs["legacy"] = Declaration{Type: "object"}
			step := b.Nodes[3].Body.(Step)
			step.Output = map[string]any{"summary": map[string]any{"payload": budgetBinding("transport", "listing"), "legacy": budgetBinding("argument", "legacy")}}
			b.Nodes[3].Body = step
			pub, err := Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}, "legacy": map[string]any{"text": strings.Repeat("y", 50000)}}})
			raw, _ := json.Marshal(response.Output)
			if response.Status != "completed" || response.Error != nil || len(raw) < 50000 {
				t.Fatalf("legacy return acquired cap %+v", response)
			}
		})
	}
}

func TestGraphListAbsentBudgetCountsTowardAggregateTransport(t *testing.T) {
	for _, combined := range []bool{false, true} {
		t.Run(fmt.Sprint(combined), func(t *testing.T) {
			result := GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 20000)}}, Count: 1}
			raw, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			ordinary := strings.Repeat("y", 20000)
			if len(raw) >= MaxContextBytes || len(raw)+len(ordinary) <= MaxContextBytes {
				t.Fatal("fixture does not distinguish local and aggregate bounds")
			}
			g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: result}
			b := budgetForwardBlueprint(nil, "", false)
			b.Inputs["ordinary"] = Declaration{Type: "string"}
			if combined {
				step := b.Nodes[2].Body.(Step)
				step.Exports = map[string]any{"listing": budgetBinding("result", "value"), "ordinary": budgetBinding("argument", "ordinary")}
				b.Nodes[2].Body = step
			}
			pub, err := Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			response := (&Engine{Graph: g}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}, "ordinary": ordinary}})
			if g.reads != 1 {
				t.Fatalf("reader not reached %+v reads%d", response, g.reads)
			}
			if combined {
				if response.Error == nil || response.Error.Code != "transport_bound" || response.Output != nil || len(response.Trace) != 1 || response.Trace[0].Key != "list" {
					t.Fatalf("unbudgeted result escaped aggregate cap %+v", response)
				}
			} else if response.Status != "completed" || response.Error != nil || response.Output == nil {
				t.Fatalf("single below-limit result refused %+v", response)
			}
		})
	}
}

func TestGraphListAbsentBudgetIgnoresHostCeiling(t *testing.T) {
	for _, ceiling := range []int{-1, 1, 0} {
		t.Run(fmt.Sprint(ceiling), func(t *testing.T) {
			g := &budgetGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, result: GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: "fact", Content: strings.Repeat("x", 20000)}}, Count: 1}}
			pub, err := Import(context.Background(), g, budgetForwardBlueprint(nil, "", false))
			if err != nil {
				t.Fatal(err)
			}
			response := (&Engine{Graph: g, GraphListResultBytesCeiling: ceiling}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"query": map[string]any{"type": "fact"}}})
			if g.reads != 1 || response.Status != "completed" || response.Error != nil || response.Output == nil {
				t.Fatalf("host ceiling affected omitted budget %+v reads%d", response, g.reads)
			}
		})
	}
}
