package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

type fakeGraph struct {
	edges          map[int64][]process.Edge
	nodes          map[int64]loop.Anchor
	processReads   int
	rootReads      int
	rootDriftAfter int
	drift          bool
	writes         int
	status         string
}

func (g *fakeGraph) Node(_ context.Context, id int64, _ loop.Filter) (loop.Anchor, bool, error) {
	n, ok := g.nodes[id]
	if id == 1 {
		g.processReads++
		if g.drift && g.processReads > 1 {
			n.Content += " "
		}
	}
	if id == 3 {
		g.rootReads++
		if g.rootDriftAfter > 0 && g.rootReads > g.rootDriftAfter {
			n.Content += " "
		}
	}
	return n, ok, nil
}
func (g *fakeGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return nil, errors.New("unexpected")
}
func (g *fakeGraph) FindNodes(context.Context, string, string) ([]loop.Anchor, error) {
	return nil, errors.New("unexpected")
}
func (g *fakeGraph) Links(_ context.Context, id int64) ([]process.Edge, error) {
	return g.edges[id], nil
}
func (g *fakeGraph) ListGraph(context.Context, process.GraphReadScope, process.GraphListQuery) (process.GraphListResult, error) {
	return process.GraphListResult{}, nil
}
func (g *fakeGraph) ApplyGraph(_ context.Context, _ process.GraphWriteScope, p process.GraphPlan) process.GraphApplyReport {
	g.writes++
	return process.GraphApplyReport{Status: g.status, NodesCreated: len(p.Nodes), Error: "PRIVATE_PROVIDER_SENTINEL", Resolved: map[string]int64{"PRIVATE_KEY": 99}}
}

type fakeModel struct{ calls int }

func (m *fakeModel) ModelID() string { return "configured-neutral" }

func (m *fakeModel) Complete(context.Context, completion.Request) (completion.Result, error) {
	m.calls++
	return completion.Result{Text: "PRIVATE_REPLY", Reasoning: "PRIVATE_REASONING"}, nil
}

func fixture(t *testing.T) (*fakeGraph, options) {
	t.Helper()
	encode := func(v any) string {
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	root := loop.Anchor{ID: 3, Type: "memory-root", Name: "Neutral memory", Content: "immutable"}
	step := loop.Anchor{ID: 2, Type: "process-step", Name: "end", Content: encode(process.Step{Version: 2, Kind: "return", Key: "end", Output: map[string]any{"reply": "PRIVATE_OUTPUT"}})}
	d := process.Definition{Version: 2, Entry: 2, Inputs: map[string]process.Declaration{"snapshot": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}, Members: []process.Member{{ID: 2, SHA256: process.Hash(step.Content)}, {ID: 3, SHA256: process.Hash(root.Content)}}, TransitionsSHA256: process.TransitionHash(nil)}
	n := loop.Anchor{ID: 1, Type: "process", Name: "private", Content: encode(d)}
	return &fakeGraph{nodes: map[int64]loop.Anchor{1: n, 2: step, 3: root}, status: "COMPLETED"}, options{processID: 1, rootID: 3, processHash: process.Hash(n.Content), rootHash: process.Hash(root.Content), deadline: time.Second, calls: 1, invocation: "0123456789abcdef0123456789abcdef"}
}
func TestNativeNoCallAndReload(t *testing.T) {
	for _, drift := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "reload-drift"}[drift], func(t *testing.T) {
			g, o := fixture(t)
			g.drift = drift
			m := &fakeModel{}
			r := execute(context.Background(), o, process.Request{ProcessID: 1, Arguments: map[string]any{"snapshot": "PRIVATE_ARGUMENT"}}, g, m, boot.LimitsConfig{})
			if (!drift && (r.Outcome != "completed" || r.Hold)) || drift && !r.Hold {
				t.Fatalf("unexpected receipt %+v", r)
			}
			if m.calls != 0 || g.writes != 0 || g.processReads != 2 {
				t.Fatal("unexpected effect or missing reload")
			}
			b, _ := json.Marshal(r)
			for _, secret := range []string{"PRIVATE_ARGUMENT", "PRIVATE_OUTPUT", "PRIVATE_REPLY", "PRIVATE_REASONING"} {
				if bytes.Contains(b, []byte(secret)) {
					t.Fatal("receipt leak")
				}
			}
		})
	}
}
func TestStrictInput(t *testing.T) {
	for _, body := range []string{`null`, `[]`, `{}`, `{"processId":1,"arguments":{},"extra":"PRIVATE"}`, `{"processId":1,"arguments":{}} {}`, `{"processId":1,"model":"other","arguments":{}}`, `{"processId":1,"process":"name","arguments":{}}`, strings.Repeat(" ", 1<<20) + `{}`} {
		if _, ok := readRequest(strings.NewReader(body), 1); ok {
			t.Fatal("accepted invalid input")
		}
	}
	if _, ok := readRequest(strings.NewReader(`{"processId":1,"arguments":{"number":1}}`), 1); !ok {
		t.Fatal("valid request refused")
	}
}

func TestNativeUnrelatedGraphsAndAbsentDomainEvidence(t *testing.T) {
	for _, name := range []string{"Neutral inventory", "Integer calculation"} {
		g, o := fixture(t)
		root := g.nodes[3]
		root.Name = "Unrelated immutable root"
		g.nodes[3] = root
		var d process.Definition
		if err := json.Unmarshal([]byte(g.nodes[1].Content), &d); err != nil {
			t.Fatal(err)
		}
		d.Inputs = map[string]process.Declaration{"number": {Type: "integer"}}
		if name == "Integer calculation" {
			d.Outputs = map[string]process.Declaration{"reply": {Type: "integer"}}
			end := g.nodes[2]
			stepBytes, _ := json.Marshal(process.Step{Version: 2, Kind: "return", Key: "end", Output: map[string]any{"reply": 42}})
			end.Content = string(stepBytes)
			g.nodes[2] = end
			d.Members[0].SHA256 = process.Hash(end.Content)
		}

		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		n := g.nodes[1]
		n.Name = name
		n.Content = string(raw)
		g.nodes[1] = n
		o.processHash = process.Hash(n.Content)
		m := &fakeModel{}
		r := execute(context.Background(), o, process.Request{ProcessID: 1, Arguments: map[string]any{"number": 42}}, g, m, boot.LimitsConfig{})
		if r.Outcome != "completed" || r.Hold || r.DomainMeasurementsAvailable || m.calls != 0 || g.writes != 0 {
			t.Fatal("neutral pinned execution failed", r)
		}
		encoded, _ := json.Marshal(r)
		var wire map[string]any
		if json.Unmarshal(encoded, &wire) != nil || wire["domainMeasurementsAvailable"] != false {
			t.Fatal("absence marker lost")
		}
		if _, ok := wire["domain"]; ok {
			t.Fatal("application projection retained")
		}
		if bytes.Contains(encoded, []byte("PRIVATE")) {
			t.Fatal("opaque argument/output escaped")
		}
	}
}
func TestConfiguredModelCeilingAndDeclaredThinking(t *testing.T) {
	m := &fakeModel{}
	c := &countedModel{model: m, cap: 1}
	r := completion.Request{Thinking: completion.NamedThinking("medium")}
	if _, e := c.Complete(context.Background(), r); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Complete(context.Background(), r); !errors.Is(e, completion.ErrModelBudgetRefused) {
		t.Fatal("cap")
	}
	if m.calls != 1 || c.attempts != 1 || c.success != 1 {
		t.Fatal("count")
	}
	if selected, err := c.SelectModel(context.Background(), "configured-neutral"); err != nil || selected != c {
		t.Fatal("configured adapter was not reused")
	}
	if _, e := c.SelectModel(context.Background(), "other"); e == nil {
		t.Fatal("switch")
	}
	if _, e := (&countedModel{model: m, cap: 1}).Complete(context.Background(), completion.Request{Thinking: completion.BoolThinking(false)}); e != nil {
		t.Fatal("graph-declared thinking refused", e)
	}
}
func TestWriterRootRecheckAndUnknown(t *testing.T) {
	g, o := fixture(t)
	p := &pinnedGraph{nativeGraph: g, o: o}
	plan := process.GraphPlan{Nodes: []process.GraphNode{{Content: "AUTHORIZED_NORMALIZED_COMMENT"}}}
	if r := p.ApplyGraph(context.Background(), process.GraphWriteScope{Root: 3}, plan); r.Status != "COMPLETED" || g.writes != 1 || p.created != 1 {
		t.Fatal("native delegate lost")
	}
	g.status = "UNKNOWN"
	p.ApplyGraph(context.Background(), process.GraphWriteScope{Root: 3}, plan)
	if !p.unknown || g.writes != 2 {
		t.Fatal("unknown")
	}
	n := g.nodes[3]
	n.Content = "drift"
	g.nodes[3] = n
	if r := p.ApplyGraph(context.Background(), process.GraphWriteScope{Root: 3}, plan); r.Status != "REJECTED" || g.writes != 2 || !p.drift {
		t.Fatal("root drift wrote")
	}
	if _, e := p.ListGraph(context.Background(), process.GraphReadScope{Root: 3}, process.GraphListQuery{}); e == nil {
		t.Fatal("root drift read")
	}
}
func TestSanitizedBoundary(t *testing.T) {
	var out bytes.Buffer
	if command(context.Background(), []string{"--PRIVATE_SECRET"}, strings.NewReader("PRIVATE_BODY"), &out) == 0 {
		t.Fatal("exit")
	}
	if strings.Contains(out.String(), "PRIVATE") {
		t.Fatal("boundary leak")
	}
	var r receipt
	if json.Unmarshal(out.Bytes(), &r) != nil || !r.Hold {
		t.Fatal("receipt")
	}
}
func TestPreflightGuards(t *testing.T) {
	for _, change := range []func(*process.Snapshot){func(s *process.Snapshot) { s.Definition.Version = 1 }, func(s *process.Snapshot) { s.Hashes[3] = "wrong" }, func(s *process.Snapshot) { s.Tools[5] = process.Tool{Builtin: "memorize"} }, func(s *process.Snapshot) {
		s.Tools[5] = process.Tool{Builtin: "graphList", GraphRead: &process.GraphReadScope{Root: 999}}
	}} {
		g, o := fixture(t)
		s, e := process.Load(context.Background(), g, process.Request{ProcessID: 1})
		if e != nil {
			t.Fatal(e)
		}
		change(s)
		if validateSnapshot(s, o) == nil {
			t.Fatal("guard missing")
		}
	}
}

func TestNativeNormalizedWriteAndUnknownHold(t *testing.T) {
	for _, status := range []string{"COMPLETED", "FAILED", "UNKNOWN"} {
		t.Run(status, func(t *testing.T) {
			g, o := fixture(t)
			writing(t, g, &o)
			g.status = status
			if _, err := process.Load(context.Background(), g, process.Request{ProcessID: 1}); err != nil {
				t.Fatal(err)
			}
			r := execute(context.Background(), o, process.Request{ProcessID: 1, Arguments: map[string]any{"snapshot": "PRIVATE_RAW_ENVELOPE"}}, g, &fakeModel{}, boot.LimitsConfig{})
			if g.writes != 1 || r.Applies != 1 {
				t.Fatalf("missing single normalized effect: %+v", r)
			}
			if status == "UNKNOWN" && (!r.Hold || r.Outcome != "unknown") {
				t.Fatal("UNKNOWN replay protection")
			}
			if status == "COMPLETED" && (r.Hold || r.Outcome != "completed") {
				t.Fatalf("success: %+v", r)
			}
			b, _ := json.Marshal(r)
			for _, secret := range []string{"PRIVATE_RAW_ENVELOPE", "PRIVATE_PROVIDER_SENTINEL", "PRIVATE_KEY", "AUTHORIZED_NORMALIZED_COMMENT"} {
				if bytes.Contains(b, []byte(secret)) {
					t.Fatal("receipt leak")
				}
			}
		})
	}
}

func writing(t *testing.T, g *fakeGraph, o *options) {
	t.Helper()
	encode := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	plan := process.GraphPlan{Nodes: []process.GraphNode{{Ref: "feedback", Type: "feedback", Key: "normalized", Name: "normalized", Content: "AUTHORIZED_NORMALIZED_COMMENT", SkipEmbedding: true}}}
	g.nodes[4] = loop.Anchor{ID: 4, Type: "process-tool", Content: encode(process.Tool{Version: 2, Name: "write", Description: "normalized write", Builtin: "graphApply", Schema: process.Schema{Type: "object", AdditionalProperties: true}, GraphWrite: &process.GraphWriteScope{Root: 3, Types: []string{"feedback"}}})}
	g.nodes[5] = loop.Anchor{ID: 5, Type: "process-step", Content: encode(process.Step{Version: 2, Key: "write", Kind: "action", Input: map[string]any{"plan": plan}})}
	edge := process.Edge{Source: 5, Target: 2, LinkType: "Unidirectional", Context: `{"kind":"process-transition","default":true}`}
	ref := process.Edge{Source: 4, Target: 5, LinkType: "Unidirectional", Context: `{"kind":"process-reference","role":"tool"}`}
	g.edges = map[int64][]process.Edge{5: {edge, ref}, 2: {edge}}
	var d process.Definition
	json.Unmarshal([]byte(g.nodes[1].Content), &d)
	d.Entry = 5
	d.Members = append(d.Members, process.Member{ID: 4, SHA256: process.Hash(g.nodes[4].Content)}, process.Member{ID: 5, SHA256: process.Hash(g.nodes[5].Content)})
	d.TransitionsSHA256 = process.TransitionHash([]process.Edge{edge, ref})
	n := g.nodes[1]
	n.Content = encode(d)
	g.nodes[1] = n
	o.processHash = process.Hash(n.Content)
}

func TestPinsAndNativeMemberHashesBeforeEffects(t *testing.T) {
	for _, which := range []string{"process", "memory", "member", "transition", "root-type"} {
		t.Run(which, func(t *testing.T) {
			g, o := fixture(t)
			switch which {
			case "process":
				o.processHash = strings.Repeat("0", 64)
			case "memory":
				o.rootHash = strings.Repeat("0", 64)
			case "member":
				n := g.nodes[2]
				n.Content += " "
				g.nodes[2] = n
			case "transition":
				n := g.nodes[1]
				var d process.Definition
				json.Unmarshal([]byte(n.Content), &d)
				d.TransitionsSHA256 = strings.Repeat("0", 64)
				b, _ := json.Marshal(d)
				n.Content = string(b)
				g.nodes[1] = n
				o.processHash = process.Hash(n.Content)
			case "root-type":
				n := g.nodes[3]
				n.Type = "foreign"
				g.nodes[3] = n

			}
			m := &fakeModel{}
			r := execute(context.Background(), o, process.Request{ProcessID: 1, Arguments: map[string]any{"snapshot": "PRIVATE"}}, g, m, boot.LimitsConfig{})
			if !r.Hold || g.writes != 0 || m.calls != 0 {
				t.Fatal("guard effects")
			}
		})
	}
}
func TestCancellationHold(t *testing.T) {
	g, o := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := execute(ctx, o, process.Request{ProcessID: 1, Arguments: map[string]any{"snapshot": "PRIVATE"}}, g, &fakeModel{}, boot.LimitsConfig{})
	if !r.Hold || g.writes != 0 {
		t.Fatal("cancellation custody")
	}
}

func TestOuterDeadlineBoundsUnfinishedStdin(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, ok := readRequestContext(ctx, reader, 1); ok {
		t.Fatal("unfinished input accepted")
	}
	if time.Since(start) > time.Second {
		t.Fatal("stdin exceeded outer bound")
	}
}

func TestNativeContextBoundPreservedWithoutModelCallOrRawPrompt(t *testing.T) {
	g, o := fixture(t)
	encode := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	prompt := "PRIVATE_PROMPT_SENTINEL" + strings.Repeat("p", 40000)
	g.nodes[4] = loop.Anchor{ID: 4, Type: "process-prompt-template", Content: prompt}
	g.nodes[5] = loop.Anchor{ID: 5, Type: "process-step", Content: encode(process.Step{Version: 2, Key: "judge", Kind: "judgement", Thinking: completion.NamedThinking("medium")})}
	edge := process.Edge{Source: 5, Target: 2, LinkType: "Unidirectional", Context: `{"kind":"process-transition","default":true}`}
	ref := process.Edge{Source: 4, Target: 5, LinkType: "Unidirectional", Context: `{"kind":"process-reference","role":"prompt"}`}
	g.edges = map[int64][]process.Edge{5: {edge, ref}, 2: {edge}}
	var d process.Definition
	json.Unmarshal([]byte(g.nodes[1].Content), &d)
	d.Entry = 5
	d.Members = append(d.Members, process.Member{ID: 4, SHA256: process.Hash(prompt)}, process.Member{ID: 5, SHA256: process.Hash(g.nodes[5].Content)})
	d.TransitionsSHA256 = process.TransitionHash([]process.Edge{edge, ref})
	n := g.nodes[1]
	n.Content = encode(d)
	g.nodes[1] = n
	o.processHash = process.Hash(n.Content)
	m := &fakeModel{}
	r := execute(context.Background(), o, process.Request{ProcessID: 1, Arguments: map[string]any{"snapshot": "PRIVATE_ARGUMENT_SENTINEL"}}, g, m, boot.LimitsConfig{ContextBytes: 32 << 10})
	if r.NativeErrorCode != "context_bound" || r.NativeStatus != "failed" || r.Outcome != "failed" || r.Hold || m.calls != 0 || r.Attempts != 0 || g.writes != 0 {
		t.Fatalf("unexpected bounded result: %+v", r)
	}
	b, _ := json.Marshal(r)
	if bytes.Contains(b, []byte("PRIVATE")) {
		t.Fatal("raw diagnostic escaped")
	}
	if safeCode("output_limit") != "output_limit" {
		t.Fatal("output_limit was hidden")
	}
	if safeCode("model_context_exceeded") != "model_context_exceeded" {
		t.Fatal("model_context_exceeded was hidden")
	}
	if safeCode("PRIVATE_UNKNOWN_CODE") != "native_failure" {
		t.Fatal("unknown diagnostic escaped")
	}
}
