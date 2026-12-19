package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

type captureModel struct {
	results  []completion.Result
	err      error
	calls    int
	selected int
	fallback bool
}

func (m *captureModel) ModelID() string { return "qwen3.8:27b" }
func (m *captureModel) Complete(_ context.Context, _ completion.Request) (completion.Result, error) {
	if m.fallback {
		panic("configured client used")
	}
	i := m.calls
	m.calls++
	if m.err != nil {
		return completion.Result{}, m.err
	}
	return m.results[i], nil
}
func (m *captureModel) SelectModel(_ context.Context, id string) (completion.Model, error) {
	m.selected++
	if id != controlModel {
		panic("wrong selection")
	}
	return &captureSelected{m}, nil
}

type captureSelected struct{ model *captureModel }

func (s *captureSelected) Complete(ctx context.Context, r completion.Request) (completion.Result, error) {
	fallback := s.model.fallback
	s.model.fallback = false
	result, err := s.model.Complete(ctx, r)
	s.model.fallback = fallback
	return result, err
}

func captureFixture(t *testing.T) (*draftGraph, Request, *Snapshot, controlPins) {
	t.Helper()
	b := Blueprint{Version: 2, Name: "control fixture", Entry: "participation", Inputs: map[string]Declaration{"message": {Type: "string"}}, Outputs: map[string]Declaration{"reply": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: "participation", Name: "participation", Type: "process-step", Body: Step{Version: 2, Key: "participation", Kind: "judgement", Model: completion.ModelID(controlModel), Exports: map[string]any{}}},
		{Symbol: "assessment", Name: "assessment", Type: "process-step", Body: Step{Version: 2, Key: "assessment", Kind: "judgement", Model: completion.ModelID(controlModel), Exports: map[string]any{"facts": map[string]any{"source": "result", "path": "args.factsBrief"}}}},
		{Symbol: "p_prompt", Name: "participation prompt", Type: "process-prompt-template", Body: "Return REPLY or SILENCE. private-prompt-sentinel"},
		{Symbol: "a_prompt", Name: "assessment prompt", Type: "process-prompt-template", Body: "Pick select. private-prompt-sentinel"},
		{Symbol: "selection", Name: "selection", Type: "process-tool", Body: Tool{Version: 2, Name: "assess_next_turn", Description: "select", Builtin: "select", Schema: Schema{Type: "object", Properties: map[string]Schema{"factsBrief": {Type: "string"}, "nextMoveText": {Type: "string"}}, Required: []string{"factsBrief", "nextMoveText"}}}},
		{Symbol: "silence", Name: "silence", Type: "process-step", Body: Step{Version: 2, Key: "silence", Kind: "return", Output: map[string]any{"reply": "silence-output"}}},
		{Symbol: "fallback", Name: "fallback", Type: "process-step", Body: Step{Version: 2, Key: "fallback", Kind: "return", Output: map[string]any{"reply": "fallback-output"}}},
		{Symbol: "done", Name: "done", Type: "process-step", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"reply": "done-output"}}},
	}, Edges: []DraftEdge{
		{From: "p_prompt", To: "participation", Role: "prompt"}, {From: "a_prompt", To: "assessment", Role: "prompt"}, {From: "selection", To: "assessment", Role: "tool"},
		{From: "participation", To: "silence", When: &Predicate{Path: "reply", Equals: "SILENCE"}},
		{From: "participation", To: "assessment", When: &Predicate{Path: "reply", Equals: "REPLY"}},
		{From: "participation", To: "fallback", Default: true},
		{From: "assessment", To: "done", When: &Predicate{Path: "kind", Equals: "tool"}},
	}}
	g := &draftGraph{nodes: map[int64]loop.Anchor{}}
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	request := Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"message": "private-input-sentinel"}}
	snap, err := Load(context.Background(), g, request)
	if err != nil {
		t.Fatal(err)
	}
	pins := controlPins{Steps: make([]Member, 2), Templates: make([]Member, 2), StageTools: []int64{0, pub.Members["selection"]}, Edges: make([]controlEdgePin, 4), Root: Member{snap.ID, snap.Hash}, AssessmentTool: Member{pub.Members["selection"], snap.Hashes[pub.Members["selection"]]}}
	at := 0
	for i, name := range []string{"participation", "assessment"} {
		id := pub.Members[name]
		step := snap.Steps[id]
		pins.Steps[i] = Member{id, snap.Hashes[id]}
		pins.Templates[i] = Member{step.templateID, snap.Hashes[step.templateID]}
		for _, edge := range snap.Edges[id] {
			pins.Edges[at] = controlEdgePin{edge.Source, edge.Target, Hash(edge.Context)}
			at++
		}
	}
	return g, request, snap, pins
}

func captureMemory(pins controlPins) *ControlCapture {
	return &ControlCapture{pins: pins, deadline: time.Now().Add(time.Minute), queue: make(chan controlRecord, 128), stop: make(chan struct{}), done: make(chan struct{}), bytes: controlStatusBytes + controlMarkerBytes}
}
func captureRecords(c *ControlCapture) []controlRecord {
	var rows []controlRecord
	for {
		select {
		case r := <-c.queue:
			rows = append(rows, r)
		default:
			return rows
		}
	}
}
func controlToolResult() completion.Result {
	return completion.Result{Calls: []completion.Call{{ID: "private-call-id-sentinel", Name: "assess_next_turn", Arguments: json.RawMessage(`{"factsBrief":"private-args-sentinel","nextMoveText":""}`)}}, FinishReason: "stop", Reasoning: "private-reasoning-sentinel"}
}

func TestRunControlCaptureSelectedClientBranchesAndExports(t *testing.T) {
	for _, tc := range []struct {
		name, text, output                        string
		two                                       bool
		trim, caseFlag, quote, fence, punctuation bool
	}{
		{name: "reply", text: "REPLY", output: "done-output", two: true},
		{name: "silence", text: "SILENCE", output: "silence-output"},
		{name: "whitespace", text: " REPLY\n", output: "fallback-output", trim: true},
		{name: "case", text: "reply", output: "fallback-output", caseFlag: true},
		{name: "quote", text: `"REPLY"`, output: "fallback-output", quote: true},
		{name: "fence", text: "```\nREPLY\n```", output: "fallback-output", fence: true},
		{name: "punctuation", text: "REPLY!", output: "fallback-output", punctuation: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, request, _, pins := captureFixture(t)
			c := captureMemory(pins)
			results := []completion.Result{{Text: tc.text, FinishReason: "stop", Reasoning: "private-reasoning-sentinel"}, controlToolResult()}
			m := &captureModel{results: results, fallback: true}
			r := (&Engine{Graph: g, Model: m, ControlCapture: c}).Run(context.Background(), request)
			if r.Status != "completed" || r.Output["reply"] != tc.output || m.selected != 1 {
				t.Fatalf("scenario not reached: status %s output %v selected %d", r.Status, r.Output, m.selected)
			}
			rows := captureRecords(c)
			want := 1
			if tc.two {
				want = 2
			}
			if len(rows) != want || m.calls != want {
				t.Fatalf("rows=%d calls=%d", len(rows), m.calls)
			}
			first := rows[0]
			if first.Routing != "none" || first.PredicateCount != 2 || !first.DefaultPresent || first.SelectedTarget != r.Trace[0].Edge.Target || first.NativeKind != "reply" || first.Schema != "not_applicable" {
				t.Fatalf("routing observation wrong: %+v", first)
			}
			if first.TrimControl != (tc.trim || tc.text == "REPLY" || tc.text == "SILENCE") || tc.caseFlag && !first.CaseControl || tc.quote && !first.QuoteControl || tc.fence && !first.FenceControl || tc.punctuation && !first.PunctuationControl {
				t.Fatal("classifier flags wrong")
			}
			if first.CaptureID == "" || r.Trace[0].ControlCaptureID != first.CaptureID || r.Trace[len(r.Trace)-1].ControlCaptureID != "" {
				t.Fatal("trace join scope wrong")
			}
			if tc.two {
				second := rows[1]
				if second.CaptureID != first.CaptureID || second.NativeKind != "tool" || !second.AssessmentTool || !second.OfferedTool || second.Schema != "pass" || second.MatchingCount != 1 || second.Exports != "applied" || second.ExportFactsType != "string" || second.ExportMoveType != "string" || r.Trace[1].ControlCaptureID != first.CaptureID {
					t.Fatalf("assessment observation wrong: %+v", second)
				}
			}
			raw, _ := json.Marshal(rows)
			for _, secret := range []string{"private-args-sentinel", "private-reasoning-sentinel", "private-prompt-sentinel", "private-call-id-sentinel", "capability"} {
				if strings.Contains(string(raw), secret) {
					t.Fatalf("private value leaked: %s", secret)
				}
			}
			m2 := &captureModel{results: results, fallback: true}
			plain := (&Engine{Graph: g, Model: m2}).Run(context.Background(), request)
			if !reflect.DeepEqual(r.Output, plain.Output) || !reflect.DeepEqual(r.Error, plain.Error) || m.calls != m2.calls || len(r.Trace) != len(plain.Trace) {
				t.Fatal("capture changed execution")
			}
			for i := range r.Trace {
				r.Trace[i].ControlCaptureID = ""
				r.Trace[i].ElapsedMS = 0
				plain.Trace[i].ElapsedMS = 0
				if !reflect.DeepEqual(r.Trace[i], plain.Trace[i]) {
					t.Fatal("capture changed native trace beyond join")
				}
			}
		})
	}
}

func TestRunControlCapturePreEdgeFailuresAndPlainAssessment(t *testing.T) {
	for _, name := range []string{"plain", "malformed", "unoffered", "multiple", "missing_id", "schema", "provider", "length"} {
		t.Run(name, func(t *testing.T) {
			g, request, _, pins := captureFixture(t)
			c := captureMemory(pins)
			result := controlToolResult()
			want := "invalid_decision"
			switch name {
			case "plain":
				result = completion.Result{Text: "private-reply-sentinel"}
				want = "invalid_transition"
			case "malformed":
				result.Calls[0].Arguments = []byte(`{`)
				want = "tool_input"
			case "unoffered":
				result.Calls[0].Name = "private-tool-sentinel"
				want = "tool_not_allowed"
			case "multiple":
				result.Calls = append(result.Calls, result.Calls[0])
			case "missing_id":
				result.Calls[0].ID = ""
			case "schema":
				result.Calls[0].Arguments = []byte(`{"factsBrief":42,"nextMoveText":"private-args-sentinel"}`)
				want = "tool_input"
			case "length":
				result.FinishReason = "length"
			case "provider":
				want = "model_unavailable"
			}
			m := &captureModel{results: []completion.Result{{Text: "REPLY"}, result}, fallback: true}
			if name == "provider" {
				m.err = errors.New("private-error-sentinel")
			}
			r := (&Engine{Graph: g, Model: m, ControlCapture: c}).Run(context.Background(), request)
			if r.Error == nil || r.Error.Code != want {
				t.Fatalf("scenario not reached: %+v", r.Error)
			}
			rows := captureRecords(c)
			last := rows[len(rows)-1]
			if last.Exports != "not_reached" {
				t.Fatal("exports claimed before failed routing")
			}
			if name == "plain" {
				if last.NativeKind != "reply" || last.Schema != "not_applicable" || last.PredicateCount != 1 || last.MatchingCount != 0 || last.Routing != "invalid_transition" {
					t.Fatalf("plain assessment misclassified: %+v", last)
				}
			} else if last.PredicateCount != 0 || last.Routing != "not_reached" || last.NativeError != want {
				t.Fatalf("pre-edge observation wrong: %+v", last)
			}
			raw, _ := json.Marshal(rows)
			for _, secret := range []string{"private-reply-sentinel", "private-error-sentinel", "private-args-sentinel", "private-tool-sentinel", "private-reasoning-sentinel"} {
				if strings.Contains(string(raw), secret) {
					t.Fatal("private value serialized")
				}
			}
		})
	}
}

func TestControlCaptureFiltersAndActualPredicateResult(t *testing.T) {
	_, _, snapshot, pins := captureFixture(t)
	if captureMemory(approvedControlPins()).begin(snapshot) != nil {
		t.Fatal("unrelated snapshot captured")
	}
	for _, name := range []string{"root", "step", "template", "tool", "edge", "added_edge"} {
		t.Run(name, func(t *testing.T) {
			_, _, s, p := captureFixture(t)
			c := captureMemory(p)
			switch name {
			case "root":
				s.Hash = "drift"
			case "step":
				s.Hashes[p.Steps[0].ID] = "drift"
			case "template":
				s.Hashes[p.Templates[0].ID] = "drift"
			case "tool":
				s.Hashes[p.AssessmentTool.ID] = "drift"
			case "edge":
				s.Edges[p.Steps[0].ID][0].Context += " "
			case "added_edge":
				s.Edges[p.Steps[0].ID] = append(s.Edges[p.Steps[0].ID], s.Edges[p.Steps[0].ID][0])
			}
			if c.begin(s) != nil {
				t.Fatal("drift captured")
			}
		})
	}
	c := captureMemory(pins)
	session := c.begin(snapshot)
	if session == nil {
		t.Fatal("positive fixture refused")
	}
	step := snapshot.Steps[pins.Steps[0].ID]
	trace := Trace{StepID: pins.Steps[0].ID, Model: "qwen3.8:27b"}
	if session.observe(snapshot, step, trace, 1, completion.Request{}, completion.Result{Text: "secret"}, nil) != nil {
		t.Fatal("wrong model captured")
	}
	event := &controlEvent{}
	calls := 0
	edges := snapshot.Edges[pins.Steps[0].ID]
	value := map[string]any{"kind": "reply", "reply": "REPLY"}
	before, _ := nextEdgeObserved(edges, value, nil)
	actual, err := nextEdgeObserved(edges, value, event)
	calls = event.record.PredicateCount
	if err != nil || actual != before || calls != 2 || event.record.MatchingCount != 1 || event.record.SelectedTarget != before.Target {
		t.Fatal("actual routing not observed exactly once")
	}
	capValue := newCapability(&selectedCall{Arguments: map[string]any{"x": "private-capability-sentinel"}}, "selection")
	if controlType(capValue) != "opaque" {
		t.Fatal("opaque type lost")
	}
	raw, _ := json.Marshal(event.record)
	if strings.Contains(string(raw), "private-capability-sentinel") {
		t.Fatal("capability serialized")
	}
}

func TestControlCaptureConcurrentRunEventByteAndQueueCaps(t *testing.T) {
	_, _, s, p := captureFixture(t)
	c := captureMemory(p)
	var wg sync.WaitGroup
	for i := 0; i < 80; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); c.begin(s) }()
	}
	wg.Wait()
	if c.runs > 10 || c.runs == 0 {
		t.Fatalf("run cap wrong: %d", c.runs)
	}
	for _, tc := range []struct {
		name                  string
		records, bytes, queue int
		reason                uint32
	}{{"events", 128, 0, 1, 4}, {"bytes", 0, 256 << 10, 1, 4}, {"queue", 0, 0, 0, 5}} {
		t.Run(tc.name, func(t *testing.T) {
			c := captureMemory(p)
			c.records = tc.records
			c.bytes = tc.bytes
			c.queue = make(chan controlRecord, tc.queue)
			c.emit(controlRecord{CaptureID: "random-safe-id"})
			if !c.disabled.Load() || c.reason.Load() != tc.reason || c.dropped.Load() != 1 || len(c.queue) != 0 {
				t.Fatal("cap not capture-only")
			}
		})
	}
	c = captureMemory(p)
	c.deadline = time.Now().Add(-time.Second)
	c.emit(controlRecord{})
	if !c.disabled.Load() || c.reason.Load() != 2 {
		t.Fatal("expiry not closed")
	}
}

func TestControlCaptureSinkRestartExpiryFailureAndPrivacy(t *testing.T) {
	out, err := os.MkdirTemp("/dev/shm", "processor-control-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(out)
	state := captureStateDir(t)
	if err = os.Chmod(state, 0700); err != nil {
		t.Fatal(err)
	}
	m := controlManifest{ArmingID: strings.Repeat("a", 32), OutputDirectory: out, StateDirectory: state}
	events, status, dir, err := openControlSink(m)
	if err != nil {
		t.Fatal(err)
	}
	c := captureMemory(approvedControlPins())
	c.events, c.status, c.directory = events, status, dir
	c.deadline = time.Now().Add(time.Minute)
	go c.write()
	c.emit(controlRecord{CaptureID: "random-safe-id", NativeError: "other", Finish: "other", NativeKind: "reply"})
	c.Close()
	c.Close()
	raw, err := os.ReadFile(filepath.Join(out, "events.jsonl"))
	if err != nil || !strings.Contains(string(raw), "random-safe-id") {
		t.Fatal("record not written")
	}
	var row controlRecord
	if json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &row) != nil {
		t.Fatal("record framing invalid")
	}
	info, _ := os.Stat(filepath.Join(out, "events.jsonl"))
	if info.Mode().Perm() != 0600 {
		t.Fatal("event permissions")
	}
	statusInfo, _ := os.Stat(filepath.Join(out, "status.json"))
	markerInfo, _ := os.Stat(filepath.Join(state, "armed-"+m.ArmingID))
	if info.Size()+statusInfo.Size()+markerInfo.Size() > 256<<10 || statusInfo.Size() != 512 {
		t.Fatal("persisted cap accounting")
	}
	out2, err := os.MkdirTemp("/dev/shm", "processor-control-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(out2)
	m.OutputDirectory = out2
	if _, _, _, err = openControlSink(m); err == nil {
		t.Fatal("same arming ID rearmed in fresh sink")
	}
	if entries, _ := os.ReadDir(out2); len(entries) != 0 {
		t.Fatal("restart created capture files")
	}
	m.ArmingID = strings.Repeat("b", 32)
	events, status, dir, err = openControlSink(m)
	if err != nil {
		t.Fatal(err)
	}
	c = captureMemory(approvedControlPins())
	c.events, c.status, c.directory = events, status, dir
	c.deadline = time.Now().Add(20 * time.Millisecond)
	go c.write()
	select {
	case <-c.done:
	case <-time.After(time.Second):
		t.Fatal("timer failed to close")
	}
	if c.reason.Load() != 2 {
		t.Fatal("expiry status")
	}
}

func TestControlCaptureManifestAndSymlinkRefusals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"version":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	if c, status := OpenControlCapture(path); c != nil || status != "manifest_refused" {
		t.Fatal("duplicate manifest accepted")
	}
	os.Chmod(path, 0644)
	if _, err := readControlManifest(path); err == nil {
		t.Fatal("public manifest accepted")
	}
	os.Chmod(path, 0600)
	link := path + "-link"
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readControlManifest(link); err == nil {
		t.Fatal("manifest symlink accepted")
	}
	parent := filepath.Join(t.TempDir(), "linked")
	os.Symlink(filepath.Dir(path), parent)
	if _, err := readControlManifest(filepath.Join(parent, "manifest.json")); err == nil {
		t.Fatal("manifest symlink ancestor accepted")
	}
	if c, status := OpenControlCapture(""); c != nil || status != "unset" {
		t.Fatal("disabled default changed")
	}
	m := controlManifest{Version: 1, ArmingID: strings.Repeat("a", 32), PinsSHA256: controlPinsHash, StateDirectory: controlStateDirectory, ArmedAt: time.Now().Add(-time.Hour), ExpiresAt: time.Now().Add(-time.Minute)}
	data, _ := json.Marshal(m)
	os.WriteFile(path, data, 0600)
	if c, status := OpenControlCapture(path); c != nil || status != "expired_or_invalid" {
		t.Fatal("expired manifest accepted")
	}
	m.ArmedAt = time.Now().Add(-time.Minute)
	m.ExpiresAt = time.Now().Add(31 * time.Minute)
	data, _ = json.Marshal(m)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if c, status := OpenControlCapture(path); c != nil || status != "expired_or_invalid" {
		t.Fatal("arming exceeded thirty minute bound")
	}

	dir := captureStateDir(t)
	os.Chmod(dir, 0700)
	if _, err := controlDirectory(dir, true, true); err == nil {
		t.Fatal("non-tmpfs sink accepted")
	}
	out, err := os.MkdirTemp("/dev/shm", "processor-control-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(out)
	state := captureStateDir(t)
	os.Chmod(state, 0700)
	m.OutputDirectory = out
	m.StateDirectory = state
	m.ArmingID = strings.Repeat("c", 32)
	os.Symlink(path, filepath.Join(out, "events.jsonl"))
	if _, _, _, err := openControlSink(m); err == nil {
		t.Fatal("existing symlink overwritten")
	}
	bytes, _ := os.ReadFile(path)
	if !reflect.DeepEqual(bytes, data) {
		t.Fatal("symlink target changed")
	}
}

func captureStateDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/var/tmp", "processor-control-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestRunControlCaptureNoAnswerRetryAndExportFailure(t *testing.T) {
	for _, scenario := range []string{"retry", "export_failure"} {
		t.Run(scenario, func(t *testing.T) {
			g, request, snap, pins := captureFixture(t)
			var results []completion.Result
			if scenario == "retry" {
				id := pins.Steps[0].ID
				var body map[string]any
				json.Unmarshal([]byte(g.nodes[id].Content), &body)
				body["noAnswerRetry"] = map[string]any{"attempts": 1, "thinking": false}
				raw, _ := json.Marshal(body)
				node := g.nodes[id]
				node.Content = string(raw)
				g.nodes[id] = node
				results = []completion.Result{{Reasoning: "private-reasoning-sentinel"}, {Text: "SILENCE"}}
			} else {
				id := pins.Steps[1].ID
				var body map[string]any
				json.Unmarshal([]byte(g.nodes[id].Content), &body)
				body["exports"] = map[string]any{"facts": map[string]any{"source": "result", "path": "args.missing"}}
				raw, _ := json.Marshal(body)
				node := g.nodes[id]
				node.Content = string(raw)
				g.nodes[id] = node
				results = []completion.Result{{Text: "REPLY"}, controlToolResult()}
			}
			var def Definition
			root := g.nodes[request.ProcessID]
			json.Unmarshal([]byte(root.Content), &def)
			for i := range def.Members {
				def.Members[i].SHA256 = Hash(g.nodes[def.Members[i].ID].Content)
			}
			raw, _ := json.Marshal(def)
			root.Content = string(raw)
			g.nodes[root.ID] = root
			var err error
			snap, err = Load(context.Background(), g, request)
			if err != nil {
				t.Fatal(err)
			}
			pins.Root.SHA256 = snap.Hash
			for i := range pins.Steps {
				pins.Steps[i].SHA256 = snap.Hashes[pins.Steps[i].ID]
			}
			c := captureMemory(pins)
			m := &captureModel{results: results, fallback: true}
			r := (&Engine{Graph: g, Model: m, ControlCapture: c}).Run(context.Background(), request)
			rows := captureRecords(c)
			if m.calls != 2 || len(rows) != 2 {
				t.Fatalf("scenario not reached: calls%d rows%d error%v", m.calls, len(rows), r.Error)
			}
			if scenario == "retry" {
				if r.Status != "completed" || rows[0].Attempt != 1 || rows[0].NativeError != "no_answer" || rows[0].Routing != "not_reached" || rows[1].Attempt != 2 || rows[1].ExactSilence != true || rows[0].CaptureID != rows[1].CaptureID {
					t.Fatal("retry observations incorrect")
				}
			} else if r.Error == nil || rows[1].Routing != "none" || rows[1].Exports != "failed" || rows[1].SelectedTarget == 0 {
				t.Fatal("actual export failure not observed")
			}
		})
	}
}

func TestControlCaptureSinkWriteFailureStopsOnlyCapture(t *testing.T) {
	out, err := os.MkdirTemp("/dev/shm", "processor-control-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(out)
	state := captureStateDir(t)
	os.Chmod(state, 0700)
	events, status, dir, err := openControlSink(controlManifest{ArmingID: strings.Repeat("d", 32), OutputDirectory: out, StateDirectory: state})
	if err != nil {
		t.Fatal(err)
	}
	c := captureMemory(approvedControlPins())
	c.events, c.status, c.directory = events, status, dir
	events.Close()
	go c.write()
	c.emit(controlRecord{CaptureID: "random-safe-id"})
	select {
	case <-c.done:
	case <-time.After(time.Second):
		t.Fatal("write failure did not close capture")
	}
	if !c.disabled.Load() || c.reason.Load() != 6 {
		t.Fatal("sink failure missing safe status")
	}
	_, request, snapshot, pins := captureFixture(t)
	c.pins = pins
	if c.begin(snapshot) != nil || request.ProcessID == 0 {
		t.Fatal("failed sink resumed")
	}
}

func TestRunControlCaptureDisabledExpiredAndFullSinkPreserveExecution(t *testing.T) {
	for _, scenario := range []string{"nil", "disabled", "expired", "queue_full", "record_cap", "unrelated"} {
		t.Run(scenario, func(t *testing.T) {
			g, request, _, pins := captureFixture(t)
			c := captureMemory(pins)
			switch scenario {
			case "nil":
				c = nil
			case "disabled":
				c.halt(1)
			case "expired":
				c.deadline = time.Now().Add(-time.Second)
			case "queue_full":
				c.queue = make(chan controlRecord)
			case "record_cap":
				c.records = 128
			case "unrelated":
				c.pins = approvedControlPins()
			}
			results := []completion.Result{{Text: "REPLY"}, controlToolResult()}
			m := &captureModel{results: results, fallback: true}
			r := (&Engine{Graph: g, Model: m, ControlCapture: c}).Run(context.Background(), request)
			if r.Status != "completed" || r.Output["reply"] != "done-output" || m.calls != 2 {
				t.Fatalf("scenario changed inference: %s %v %d", r.Status, r.Error, m.calls)
			}
			if c != nil && scenario != "record_cap" && scenario != "queue_full" && len(captureRecords(c)) != 0 {
				t.Fatal("disabled or filtered capture wrote events")
			}
			if c != nil && (scenario == "record_cap" || scenario == "queue_full") && !c.disabled.Load() {
				t.Fatal("full sink did not stop capture")
			}
		})
	}
}

func TestControlCaptureManifestPolicyBoundaries(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name          string
		version       int
		age, lifetime time.Duration
		valid         bool
	}{
		{"v1-minimum", 1, 0, time.Nanosecond, true},
		{"v1-limit", 1, time.Minute, 30 * time.Minute, true},
		{"v1-over", 1, time.Minute, 30*time.Minute + time.Nanosecond, false},
		{"v2-minimum", 2, 0, time.Nanosecond, true},
		{"v2-over-v1", 2, time.Minute, 30*time.Minute + time.Nanosecond, true},
		{"v2-limit", 2, time.Minute, 2 * time.Hour, true},
		{"v2-over", 2, time.Minute, 2*time.Hour + time.Nanosecond, false},
		{"v2-zero", 2, 0, 0, false},
		{"v2-negative", 2, 0, -time.Nanosecond, false},
		{"v2-future", 2, -time.Nanosecond, time.Hour, false},
		{"v2-expired", 2, time.Hour, time.Hour, false},
		{"missing-version", 0, 0, time.Minute, false},
		{"negative-version", -1, 0, time.Minute, false},
		{"unknown-version", 3, 0, time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := controlManifest{Version: tc.version, ArmedAt: now.Add(-tc.age)}
			m.ExpiresAt = m.ArmedAt.Add(tc.lifetime)
			deadline, valid := controlDeadline(m, now)
			if valid != tc.valid {
				t.Fatalf("valid=%v want %v", valid, tc.valid)
			}
			if valid && (deadline.Sub(now) != tc.lifetime-tc.age || !deadline.Equal(m.ExpiresAt)) {
				t.Fatal("absolute remaining lifetime changed")
			}
			if !valid && !deadline.IsZero() {
				t.Fatal("invalid policy produced deadline")
			}
		})
	}
	for _, version := range []int{1, 2, 3} {
		t.Run(fmt.Sprintf("startup-v%d", version), func(t *testing.T) {
			m := controlManifest{Version: version, ArmingID: strings.Repeat("d", 32), ArmedAt: time.Now().Add(-time.Minute), ExpiresAt: time.Now().Add(time.Hour), PinsSHA256: controlPinsHash, StateDirectory: controlStateDirectory, OutputDirectory: filepath.Join(t.TempDir(), "absent")}
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "manifest.json")
			if err = os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			want := map[int]string{1: "expired_or_invalid", 2: "sink_refused", 3: "manifest_refused"}[version]
			if c, reason := OpenControlCapture(path); c != nil || reason != want {
				if c != nil {
					c.Close()
				}
				t.Fatalf("startup reason=%s want %s", reason, want)
			}
		})
	}
}

func TestControlCaptureManifestV2RemainingDeadline(t *testing.T) {
	now := time.Now()
	m := controlManifest{Version: 2, ArmedAt: now.Add(-2*time.Hour + 20*time.Millisecond), ExpiresAt: now.Add(20 * time.Millisecond)}
	deadline, valid := controlDeadline(m, now)
	if !valid || deadline.Sub(now) != 20*time.Millisecond || !strings.Contains(deadline.String(), "m=") {
		t.Fatal("startup lost remaining monotonic deadline")
	}
	out, err := os.MkdirTemp("/dev/shm", "processor-control-v2-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(out)
	m.ArmingID = strings.Repeat("e", 32)
	m.StateDirectory = captureStateDir(t)
	m.OutputDirectory = out
	events, status, dir, err := openControlSink(m)
	if err != nil {
		t.Fatal(err)
	}
	c := captureMemory(approvedControlPins())
	c.deadline = deadline
	c.expiresAt = m.ExpiresAt
	c.events = events
	c.status = status
	c.directory = dir
	go c.write()
	select {
	case <-c.done:
	case <-time.After(time.Second):
		t.Fatal("remaining deadline did not close writer")
	}
	if !c.disabled.Load() || c.reason.Load() != 2 {
		t.Fatal("timer failed capture-only expiry")
	}
	_, _, snapshot, pins := captureFixture(t)
	for _, boundary := range []string{"begin", "emit"} {
		t.Run(boundary, func(t *testing.T) {
			c := captureMemory(pins)
			c.deadline = deadline
			if boundary == "begin" {
				if c.begin(snapshot) != nil {
					t.Fatal("expired run admitted")
				}
			} else {
				c.emit(controlRecord{})
			}
			if !c.disabled.Load() || c.reason.Load() != 2 || c.runs != 0 || len(c.queue) != 0 {
				t.Fatal("expired capture boundary remained open")
			}
		})
	}
}

func TestControlCaptureManifestCrossVersionConsumedIDRefused(t *testing.T) {
	for _, versions := range [][2]int{{1, 2}, {2, 1}, {2, 2}} {
		t.Run(fmt.Sprintf("v%d-to-v%d", versions[0], versions[1]), func(t *testing.T) {
			state := captureStateDir(t)
			m := controlManifest{Version: versions[0], ArmingID: strings.Repeat("f", 32), StateDirectory: state}
			output := func() string {
				out, err := os.MkdirTemp("/dev/shm", "processor-control-replay-")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.RemoveAll(out) })
				return out
			}
			m.OutputDirectory = output()
			events, status, dir, err := openControlSink(m)
			if err != nil {
				t.Fatal(err)
			}
			events.Close()
			status.Close()
			dir.Close()
			marker := filepath.Join(state, "armed-"+m.ArmingID)
			before, err := os.ReadFile(marker)
			if err != nil || string(before) != "armed\n" {
				t.Fatal("first arming marker absent")
			}
			m.Version = versions[1]
			m.OutputDirectory = output()
			if _, _, _, err = openControlSink(m); err == nil {
				t.Fatal("consumed ID reused across manifest policy")
			}
			entries, err := os.ReadDir(m.OutputDirectory)
			if err != nil || len(entries) != 0 {
				t.Fatal("replay created output files")
			}
			after, err := os.ReadFile(marker)
			if err != nil || string(after) != string(before) {
				t.Fatal("durable marker changed")
			}
		})
	}
}

func TestControlCaptureManifestV2WireAndBudgets(t *testing.T) {
	now := time.Now()
	m := controlManifest{Version: 2, ArmingID: strings.Repeat("a", 32), ArmedAt: now, ExpiresAt: now.Add(2 * time.Hour), StateDirectory: captureStateDir(t)}
	deadline, valid := controlDeadline(m, now)
	if !valid {
		t.Fatal("v2 policy rejected")
	}
	out, err := os.MkdirTemp("/dev/shm", "processor-control-wire-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(out)
	m.OutputDirectory = out
	events, status, dir, err := openControlSink(m)
	if err != nil {
		t.Fatal(err)
	}
	_, _, snapshot, pins := captureFixture(t)
	c := captureMemory(pins)
	c.deadline = deadline
	c.armingID = m.ArmingID
	c.expiresAt = m.ExpiresAt
	c.events = events
	c.status = status
	c.directory = dir
	c.queue = make(chan controlRecord, 8)
	if c.bytes != 512+6 {
		t.Fatal("status/marker reservation changed")
	}
	for i := 0; i < 10; i++ {
		if c.begin(snapshot) == nil {
			t.Fatal("run budget reduced")
		}
	}
	if c.begin(snapshot) != nil || c.reason.Load() != 3 {
		t.Fatal("run budget extended")
	}
	c = captureMemory(pins)
	c.deadline = deadline
	c.armingID = m.ArmingID
	c.expiresAt = m.ExpiresAt
	c.events = events
	c.status = status
	c.directory = dir
	c.queue = make(chan controlRecord, 8)
	row := controlRecord{CaptureID: "synthetic-control", NativeKind: "reply"}
	encoded, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var first controlRecord
	for i := 0; i < 128; i++ {
		c.emit(row)
		if c.disabled.Load() {
			t.Fatal("event budget reduced")
		}
		r := <-c.queue
		if i == 0 {
			first = r
		}
	}
	if c.records != 128 || c.bytes != 512+6+128*(len(encoded)+1) {
		t.Fatal("framing/reservation accounting changed")
	}
	c.emit(row)
	if !c.disabled.Load() || c.reason.Load() != 4 || c.records != 128 {
		t.Fatal("event cap extended")
	}
	if !c.writeRecord(first) {
		t.Fatal("wire write failed")
	}
	raw, err := os.ReadFile(filepath.Join(out, "status.json"))
	if err != nil || len(raw) != 512 {
		t.Fatal("status size changed")
	}
	var wire map[string]any
	if json.Unmarshal(raw, &wire) != nil || wire["version"] != float64(1) {
		t.Fatal("manifest version leaked into status wire")
	}
	keys := func(m map[string]any) []string {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return keys
	}
	if !reflect.DeepEqual(keys(wire), []string{"armingId", "disabled", "dropped", "expiresAt", "reason", "records", "reservedBytes", "runs", "version"}) {
		t.Fatal("status schema changed")
	}
	raw, err = os.ReadFile(filepath.Join(out, "events.jsonl"))
	if err != nil || len(raw) != len(encoded)+1 || raw[len(raw)-1] != '\n' {
		t.Fatal("event framing changed")
	}
	var event map[string]any
	if json.Unmarshal(raw, &event) != nil {
		t.Fatal("event invalid")
	}
	expected := strings.Fields("acceptedReplyBoolean argumentReplyType argumentsType assessmentTool attempt captureId caseControl classifierBound defaultPresent exactReply exactSilence exportFactsType exportMoveType exports extraArguments factsType fenceControl finish matchingCount modelSource moveType nativeError nativeKind nativeKindType nativeReplyType offeredTool ordinal participationTool predicateCount predicates providerError punctuationControl quoteControl replyBytes replyPresent root routing schema selectedTarget step template thinking toolCount trimControl utc")
	if !reflect.DeepEqual(keys(event), expected) {
		t.Fatal("event schema changed")
	}
	events.Close()
	status.Close()
	dir.Close()
	for _, tc := range []struct {
		name         string
		bytes, queue int
		reason       uint32
	}{{"exact-byte-limit", 256<<10 - len(encoded) - 1, 8, 0}, {"over-byte-limit", 256<<10 - len(encoded), 8, 4}, {"queue-full", 518, 0, 5}} {
		t.Run(tc.name, func(t *testing.T) {
			c := captureMemory(pins)
			c.deadline = deadline
			c.bytes = tc.bytes
			c.queue = make(chan controlRecord, tc.queue)
			c.emit(row)
			if c.reason.Load() != tc.reason || c.disabled.Load() != (tc.reason != 0) {
				t.Fatal("byte/queue cap changed")
			}
			if tc.reason == 0 && (c.bytes != 256<<10 || c.records != 1) {
				t.Fatal("exact byte boundary not admitted")
			}
		})
	}
}
