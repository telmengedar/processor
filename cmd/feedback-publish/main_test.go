package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

type graph struct {
	nodes       map[int64]loop.Anchor
	edges       []process.Edge
	next        int64
	creates     int
	fail        int
	ambiguous   bool
	drift       bool
	failWrite   bool
	badReadback bool
}

func newGraph() *graph {
	return &graph{nodes: map[int64]loop.Anchor{100: {ID: 100, Type: "memory-root", Name: "Feedback memory (mamgo)", Content: "{}"}}, next: 100}
}
func (g *graph) Node(_ context.Context, id int64, _ loop.Filter) (loop.Anchor, bool, error) {
	n, ok := g.nodes[id]
	if g.badReadback && id != 100 && n.Type == "process" && n.Content != "" {
		n.Content = "{}"
	}
	if g.drift && g.creates > 0 && id == 100 {
		n.Content = "changed"
	}
	return n, ok, nil
}
func (g *graph) FindNodes(context.Context, string, string) ([]loop.Anchor, error) { return nil, nil }
func (g *graph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return nil, nil
}
func (g *graph) Links(_ context.Context, id int64) ([]process.Edge, error) {
	rows := []process.Edge{}
	for _, e := range g.edges {
		if e.Source == id || e.Target == id {
			rows = append(rows, e)
		}
	}
	return rows, nil
}
func (g *graph) CreateProcessNode(_ context.Context, kind, name string) (int64, error) {
	g.creates++
	if g.creates == g.fail && !g.ambiguous {
		return 0, errors.New("PRIVATE response")
	}
	g.next++
	g.nodes[g.next] = loop.Anchor{ID: g.next, Type: kind, Name: name}
	if g.creates == g.fail {
		return 0, errors.New("PRIVATE response")
	}
	return g.next, nil
}
func (g *graph) SetProcessContent(_ context.Context, id int64, body string) error {
	if g.failWrite {
		return errors.New("PRIVATE write")
	}
	n := g.nodes[id]
	n.Content = body
	g.nodes[id] = n
	return nil
}
func (g *graph) SetProcessTextContent(c context.Context, id int64, body string) error {
	return g.SetProcessContent(c, id, body)
}
func (g *graph) LinkProcessNodes(_ context.Context, e process.Edge) error {
	g.edges = append(g.edges, e)
	return nil
}
func blueprint() process.Blueprint {
	return process.Blueprint{Version: 2, Name: "Owned test", Entry: "done", Inputs: map[string]process.Declaration{"message": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}, Nodes: []process.DraftNode{
		{Symbol: "data_root", Type: "memory-root", Name: "Feedback memory (mamgo)", Body: "{}"},
		{Symbol: "done", Type: "process-step", Name: "Done", Body: process.Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"reply": "done"}}},
	}}
}
func invoke(t *testing.T, g *graph, mode string, extra ...string) (receipt, int, string) {
	t.Helper()
	if err := process.Validate(context.Background(), blueprint()); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	raw, _ := json.Marshal(blueprint())
	args := []string{"-mode", mode, "-memory-root", "100", "-memory-root-sha256", process.Hash("{}")}
	args = append(args, extra...)
	var out, diag bytes.Buffer
	code := run(args, bytes.NewReader(raw), &out, &diag, func() (process.FeedbackPublisher, error) {
		if g == nil {
			t.Fatal("unexpected dial")
		}
		return g, nil
	})
	var r receipt
	if json.Unmarshal(out.Bytes(), &r) != nil {
		t.Fatalf("invalid receipt %s", out.String())
	}
	return r, code, out.String() + diag.String()
}
func TestOfflineAndPin(t *testing.T) {
	r, c, _ := invoke(t, nil, "validate")
	if c != 0 || r.Stage != "validated" || r.BlueprintSHA256 == "" {
		t.Fatalf("%+v %d", r, c)
	}
	g := newGraph()
	r, c, _ = invoke(t, g, "check-pin")
	if c != 0 || g.creates != 0 || r.Stage != "pin_verified" {
		t.Fatalf("%+v %d", r, c)
	}
	g.nodes[100] = loop.Anchor{}
	r, c, _ = invoke(t, g, "publish")
	if c == 0 || g.creates != 0 || r.Cause != "memory_root_read_or_pin_failure" {
		t.Fatalf("%+v", r)
	}
}
func TestPublicationReadback(t *testing.T) {
	g := newGraph()
	r, c, _ := invoke(t, g, "publish")
	if c != 0 || r.Stage != "published_verified" || r.Publication.ProcessID != 101 || r.Publication.Members["data_root"] != 100 || r.DefinitionSHA256 != process.Hash(g.nodes[101].Content) || !reflect.DeepEqual(r.CreatedNodes, []int64{101, 102}) || g.nodes[100].Content != "{}" {
		t.Fatalf("%+v code%d", r, c)
	}
}
func TestAllocationFailureLedger(t *testing.T) {
	for _, ambiguous := range []bool{false, true} {
		g := newGraph()
		g.fail = 2
		g.ambiguous = ambiguous
		r, c, output := invoke(t, g, "publish")
		if c == 0 || !r.UncertainAllocation || r.Publication.ProcessID != 101 || !reflect.DeepEqual(r.CreatedNodes, []int64{101}) || g.creates != 2 || bytes.Contains([]byte(output), []byte("PRIVATE")) {
			t.Fatalf("%+v %s", r, output)
		}
	}
}
func TestDriftLedger(t *testing.T) {
	g := newGraph()
	g.drift = true
	r, c, _ := invoke(t, g, "publish")
	if c == 0 || r.UncertainAllocation || r.Publication.ProcessID != 101 || !reflect.DeepEqual(r.CreatedNodes, []int64{101}) {
		t.Fatalf("%+v", r)
	}
}
func TestBlueprintPinBeforeDial(t *testing.T) {
	r, c, _ := invoke(t, nil, "publish", "-blueprint-sha256", process.Hash("wrong"))
	if c == 0 || r.Cause != "blueprint_pin_mismatch" {
		t.Fatalf("%+v", r)
	}
}
func TestInputBoundsAndFlags(t *testing.T) {
	for _, raw := range []string{"{} {}", "{\"unexpected\":1}", string(bytes.Repeat([]byte("x"), process.MaxDefinitionBytes+1))} {
		var out bytes.Buffer
		c := run(nil, bytes.NewBufferString(raw), &out, &out, nil)
		if c == 0 {
			t.Fatal("accepted invalid input")
		}
	}
	var out bytes.Buffer
	run([]string{"-PRIVATE=secret"}, bytes.NewReader(nil), &out, &out, nil)
	if bytes.Contains(out.Bytes(), []byte("secret")) {
		t.Fatal("echoed argv")
	}
}

func TestKnownWriteAndReadbackFailure(t *testing.T) {
	for _, readback := range []bool{false, true} {
		g := newGraph()
		g.failWrite = !readback
		g.badReadback = readback
		r, c, _ := invoke(t, g, "publish")
		if c == 0 || r.UncertainAllocation || r.Publication.ProcessID != 101 || !reflect.DeepEqual(r.CreatedNodes, []int64{101, 102}) || g.creates != 2 {
			t.Fatalf("%+v", r)
		}
		if readback && r.Cause != "definition_readback_failed" {
			t.Fatalf("%+v", r)
		}
	}
}
func TestRootEdgesRefused(t *testing.T) {
	g := newGraph()
	g.edges = []process.Edge{{Source: 100, Target: 99}}
	r, c, _ := invoke(t, g, "publish")
	if c == 0 || g.creates != 0 || r.Cause != "memory_root_read_or_pin_failure" {
		t.Fatalf("%+v", r)
	}
}

func TestUntrustedOptionsDoNotEcho(t *testing.T) {
	const marker = "SYNTHETIC_PRIVATE_ARGV"
	for _, extra := range [][]string{
		{"-memory-root-sha256", marker}, {"-memory-root", marker},
		{"-mode", marker}, {"-timeout", marker}, {"-blueprint-sha256", marker},
		{"-" + marker}, {marker},
	} {
		t.Run(extra[0], func(t *testing.T) {
			args := append([]string{"-memory-root", "100", "-memory-root-sha256", process.Hash("{}")}, extra...)
			raw, _ := json.Marshal(blueprint())
			var out, diag bytes.Buffer
			code := run(args, bytes.NewReader(raw), &out, &diag, func() (process.FeedbackPublisher, error) { t.Fatal("unexpected dial"); return nil, nil })
			if code == 0 || bytes.Contains(out.Bytes(), []byte(marker)) || bytes.Contains(diag.Bytes(), []byte(marker)) {
				t.Fatal("untrusted option accepted or echoed")
			}
		})
	}
}
func TestBlueprintBodyPin(t *testing.T) {
	b := blueprint()
	b.Nodes[0].Body = "different"
	r, c := invokeBlueprint(t, nil, b, "validate")
	if c == 0 || r.Cause != "blueprint_root_mismatch" {
		t.Fatalf("root mismatch accepted: %+v code%d", r, c)
	}
}

type alteredDefinitionGraph struct {
	*graph
	changeName bool
}

func (g *alteredDefinitionGraph) Node(ctx context.Context, id int64, f loop.Filter) (loop.Anchor, bool, error) {
	n, ok, err := g.graph.Node(ctx, id, f)
	if n.Type == "process" && n.Content != "" {
		if g.changeName {
			n.Name = "Other definition"
		} else {
			var d map[string]any
			if err := json.Unmarshal([]byte(n.Content), &d); err != nil {
				return n, false, err
			}
			d["maxVisits"] = 99
			raw, err := json.Marshal(d)
			if err != nil {
				return n, false, err
			}
			n.Content = string(raw)
		}
	}
	return n, ok, err
}
func invokeBlueprint(t *testing.T, g process.FeedbackPublisher, b process.Blueprint, mode string) (receipt, int) {
	t.Helper()
	raw, _ := json.Marshal(b)
	var out, diag bytes.Buffer
	code := run([]string{"-mode", mode, "-memory-root", "100", "-memory-root-sha256", process.Hash("{}")}, bytes.NewReader(raw), &out, &diag, func() (process.FeedbackPublisher, error) {
		if g == nil {
			t.Fatal("unexpected dial")
		}
		return g, nil
	})
	var r receipt
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	return r, code
}
func TestValidDefinitionDrift(t *testing.T) {
	for _, name := range []bool{false, true} {
		g := &alteredDefinitionGraph{graph: newGraph(), changeName: name}
		r, c := invokeBlueprint(t, g, blueprint(), "publish")
		if c == 0 || r.Cause != "definition_readback_mismatch" || r.Publication.ProcessID != 101 || r.Publication.Members["data_root"] != 100 || !reflect.DeepEqual(r.CreatedNodes, []int64{101, 102}) || r.UncertainAllocation {
			t.Fatalf("valid changed definition accepted or ledger lost: %+v code%d", r, c)
		}
	}
}

type forbiddenReader struct{ t *testing.T }

func (r forbiddenReader) Read([]byte) (int, error) {
	r.t.Fatal("selected process read stdin")
	return 0, io.EOF
}
func TestProcessSelectors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		builder func() process.Blueprint
	}{
		{"feedback-ingest", process.FeedbackIngest},
		{"insight-consolidation", process.FeedbackConsolidation},
		{"feedback-guidance", process.FeedbackGuidance},
		{"feedback-setup", process.FeedbackSetup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.builder()
			raw, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			var normalized process.Blueprint
			if !decode(raw, &normalized) {
				t.Fatal("builder decode")
			}
			canonical, _ := json.Marshal(normalized)
			var rootBody string
			for _, n := range b.Nodes {
				if n.Symbol == "data_root" {
					rootBody = n.Body.(string)
				}
			}
			for _, mode := range []string{"validate", "check-pin"} {
				g := newGraph()
				root := g.nodes[100]
				root.Content = rootBody
				g.nodes[100] = root
				var out, diag bytes.Buffer
				c := run([]string{"-process", tc.name, "-mode", mode, "-memory-root", "100", "-memory-root-sha256", process.Hash(rootBody), "-blueprint-sha256", process.Hash(string(canonical))}, forbiddenReader{t}, &out, &diag, func() (process.FeedbackPublisher, error) {
					if mode == "validate" {
						t.Fatal("offline dial")
					}
					return g, nil
				})
				var r receipt
				if err := json.Unmarshal(out.Bytes(), &r); err != nil {
					t.Fatal(err)
				}
				if c != 0 || r.BlueprintSHA256 != process.Hash(string(canonical)) || g.creates != 0 {
					t.Fatalf("selector %s: %+v code%d", mode, r, c)
				}
			}
		})
	}
}
func TestProcessSelectorFailures(t *testing.T) {
	for _, tc := range []struct{ selector, hash, cause string }{
		{"SYNTHETIC_PRIVATE_ARGV", process.Hash("Feedback memory (mamgo)"), "unknown_process"},
		{"feedback-guidance", process.Hash("wrong body"), "blueprint_root_mismatch"},
	} {
		var out, diag bytes.Buffer
		c := run([]string{"-process", tc.selector, "-mode", "publish", "-memory-root", "100", "-memory-root-sha256", tc.hash}, forbiddenReader{t}, &out, &diag, func() (process.FeedbackPublisher, error) { t.Fatal("invalid selector/pin dialed"); return nil, nil })
		var r receipt
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if c == 0 || r.Cause != tc.cause || bytes.Contains(out.Bytes(), []byte("SYNTHETIC_PRIVATE_ARGV")) || diag.Len() != 0 {
			t.Fatalf("%+v", r)
		}
	}
}
