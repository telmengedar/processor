package process

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func attempt1PublicSnapshot(t *testing.T) *Snapshot {
	t.Helper()
	raw, err := os.ReadFile("testdata/control-attempt1-public.json")
	if err != nil {
		t.Fatal(err)
	}
	if Hash(string(raw)) != "00decb77cb929409a9a6a5403b5679660e7c55a2bbb641aadb23190f28fb28fa" {
		t.Fatal("public fixture pin changed")
	}
	var f struct {
		Nodes []struct {
			ID                          int64
			Type, Name, Content, SHA256 string
		}
		Links []Edge
	}
	if err = json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	s := &Snapshot{ID: 153229, Steps: map[int64]Step{}, Tools: map[int64]Tool{}, Nodes: map[int64]loop.Anchor{}, Hashes: map[int64]string{}, Edges: map[int64][]Edge{}}
	for _, n := range f.Nodes {
		if Hash(n.Content) != n.SHA256 {
			t.Fatal("public body hash mismatch")
		}
		s.Hashes[n.ID] = n.SHA256
		s.Nodes[n.ID] = loop.Anchor{ID: n.ID, Type: n.Type, Name: n.Name, Content: n.Content}
		switch n.Type {
		case "process":
			s.Hash = n.SHA256
			if decode(n.Content, &s.Definition) != nil {
				t.Fatal("root decode")
			}
		case "process-step":
			var step Step
			if decode(n.Content, &step) != nil {
				t.Fatal("step decode")
			}
			s.Steps[n.ID] = step
		case "process-tool":
			var tool Tool
			if decode(n.Content, &tool) != nil {
				t.Fatal("tool decode")
			}
			s.Tools[n.ID] = tool
		case "process-prompt-template":
		default:
			t.Fatal("unexpected public node type")
		}
	}
	for _, edge := range f.Links {
		var marker struct{ Kind, Role string }
		json.Unmarshal([]byte(edge.Context), &marker)
		if marker.Kind == "process-transition" {
			s.Edges[edge.Source] = append(s.Edges[edge.Source], edge)
		} else {
			s.References = append(s.References, edge)
			step := s.Steps[edge.Target]
			if marker.Role == "prompt" {
				step.templateID = edge.Source
				step.Prompt = s.Nodes[edge.Source].Content
			} else if marker.Role == "tool" {
				step.Tools = append(step.Tools, edge.Source)
			}
			s.Steps[edge.Target] = step
		}
	}
	return s
}

func TestAttempt1ControlCaptureExactProfileAndReferenceDrift(t *testing.T) {
	if Hash(controlProfile) != "d8608882ace58cd08cb62f8a32db571c0b9ca257cefc498395b92f11cdc51b8a" || controlPinsHash != Hash(controlProfile) {
		t.Fatal("compiled profile digest mismatch")
	}
	c := captureMemory(approvedControlPins())
	s := attempt1PublicSnapshot(t)
	if c.begin(s) == nil || len(c.pins.Steps) != 4 || len(c.pins.Edges) != 9 || c.pins.Dependency.ID != 153232 {
		t.Fatal("authentic exact profile refused")
	}
	for _, which := range []string{"old_root", "step", "template", "assessment_tool", "participation_tool", "dependency", "offered_binding", "template_binding", "reference_direction", "reference_context", "reference_missing", "edge_context", "edge_added", "edge_retargeted"} {
		t.Run(which, func(t *testing.T) {
			s := attempt1PublicSnapshot(t)
			c := captureMemory(approvedControlPins())
			p := c.pins
			switch which {
			case "old_root":
				s.ID = 153064
				s.Hash = "2216078d245a1651e674a4edfc0315772c0c342313bfb767136a541bb0c8b182"
			case "step":
				s.Hashes[p.Steps[0].ID] = "drift"
			case "template":
				s.Hashes[p.Templates[0].ID] = "drift"
			case "assessment_tool":
				s.Hashes[p.AssessmentTool.ID] = "drift"
			case "participation_tool":
				s.Hashes[p.ParticipationTool.ID] = "drift"
			case "dependency":
				s.Hashes[p.Dependency.ID] = "drift"
			case "offered_binding":
				v := s.Steps[153236]
				v.Tools = []int64{151128}
				s.Steps[153236] = v
			case "template_binding":
				v := s.Steps[153236]
				v.templateID = 153240
				s.Steps[153236] = v
			case "reference_direction":
				s.References[0].Source, s.References[0].Target = s.References[0].Target, s.References[0].Source
			case "reference_context":
				s.References[0].Context += " "
			case "reference_missing":
				s.References = s.References[1:]
			case "edge_context":
				s.Edges[153236][0].Context += " "
			case "edge_added":
				s.Edges[153236] = append(s.Edges[153236], s.Edges[153236][0])
			case "edge_retargeted":
				s.Edges[153236][0].Target = 153239
			}
			if c.begin(s) != nil {
				t.Fatal("drift accepted")
			}
		})
	}
	dir := t.TempDir()
	path := dir + "/manifest.json"

	manifest := controlManifest{Version: 1, ArmingID: strings.Repeat("a", 32), ArmedAt: time.Now().Add(-2 * time.Minute), ExpiresAt: time.Now().Add(-time.Minute), OutputDirectory: "/run/processor-control-capture", StateDirectory: controlStateDirectory, PinsSHA256: "deababfe578e325d9b154edb2b01f0f10bf4e10ad4768053277d14113d70df5f"}
	body, _ := json.Marshal(manifest)
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	if c, status := OpenControlCapture(path); c != nil || status != "manifest_refused" {
		t.Fatal("old digest accepted")
	}
	manifest.PinsSHA256 = "d8608882ace58cd08cb62f8a32db571c0b9ca257cefc498395b92f11cdc51b8a"
	body, _ = json.Marshal(manifest)
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	if c, status := OpenControlCapture(path); c != nil || status != "expired_or_invalid" {
		t.Fatal("current digest did not reach independent expiry guard")
	}

}

func attempt1Event(t *testing.T, s *Snapshot, id int64, result completion.Result) (*controlEvent, any, error) {
	t.Helper()
	c := captureMemory(approvedControlPins())
	session := c.begin(s)
	if session == nil {
		t.Fatal("exact profile did not reserve")
	}
	step := s.Steps[id]
	trace := Trace{StepID: id, Hash: s.Hashes[id], Ordinal: 3, Model: controlModel, ModelSource: "step"}
	event := session.observe(s, step, trace, 1, completion.Request{}, result, nil)
	if event == nil {
		t.Fatal("target not observed")
	}
	value, selected, err := decision(s, step, id, result)
	event.converted(value, selected, err)
	if err == nil {
		_, routeErr := nextEdgeObserved(s.Edges[id], jsonValue(value), event)
		if routeErr != nil {
			err = routeErr
		}
	}
	return event, value, err
}

func TestAttempt1ControlCaptureParticipationBooleanAndRolePrivacy(t *testing.T) {
	for _, id := range []int64{153236, 153243} {
		for _, args := range []string{`{"reply":true}`, `{"reply":false}`, `{"reply":null}`, `{"reply":"private-arg-sentinel"}`, `{}`} {
			t.Run(stringID(id)+args, func(t *testing.T) {
				s := attempt1PublicSnapshot(t)
				result := completion.Result{Calls: []completion.Call{{ID: "private-call-sentinel", Name: "choose_participation", Arguments: []byte(args)}}, Reasoning: "private-reasoning-sentinel", FinishReason: "private-finish-sentinel"}
				e, _, err := attempt1Event(t, s, id, result)
				r := e.record
				if !r.ParticipationTool || r.AssessmentTool || !r.OfferedTool || r.ExtraArguments == nil || *r.ExtraArguments != 0 {
					t.Fatal("participation role wrong")
				}
				wantType := map[string]string{`{"reply":true}`: "boolean", `{"reply":false}`: "boolean", `{"reply":null}`: "null", `{"reply":"private-arg-sentinel"}`: "string", `{}`: "absent"}[args]
				if r.ArgumentReplyType != wantType {
					t.Fatal("argument type misclassified")
				}
				accepted := args == `{"reply":true}` || args == `{"reply":false}`
				if accepted {
					want := args == `{"reply":true}`
					if err != nil || r.AcceptedReplyBoolean == nil || *r.AcceptedReplyBoolean != want || r.ArgumentReplyType != "boolean" || r.Schema != "pass" || r.MatchingCount != 1 {
						t.Fatal("actual accepted boolean lost")
					}
					if want && r.SelectedTarget != 153238 || !want && r.SelectedTarget != 153237 {
						t.Fatal("boolean route wrong")
					}
				} else if err == nil || r.AcceptedReplyBoolean != nil || r.Schema != "fail" || r.Routing != "not_reached" {
					t.Fatal("invalid arguments became accepted boolean")
				}
				raw, _ := json.Marshal(r)
				if strings.Contains(string(raw), "private-") {
					t.Fatal("private value leaked")
				}
				var wire struct {
					Participation bool   `json:"participationTool"`
					Extra         *int   `json:"extraArguments"`
					Accepted      *bool  `json:"acceptedReplyBoolean"`
					ReplyType     string `json:"argumentReplyType"`
				}
				if json.Unmarshal(raw, &wire) != nil || !wire.Participation || wire.Extra == nil || *wire.Extra != 0 || !reflect.DeepEqual(wire.Accepted, r.AcceptedReplyBoolean) || wire.ReplyType != r.ArgumentReplyType {
					t.Fatal("nullable boolean wire mismatch")
				}
				if !accepted && !strings.Contains(string(raw), `"acceptedReplyBoolean":null`) {
					t.Fatal("null omitted or coerced")
				}
			})
		}
	}
	for _, tc := range []struct {
		name, args    string
		extra         *int
		participation bool
	}{
		{"choose_participation", `{"reply":true,"private-key-sentinel":"private-value-sentinel"}`, intPointer(1), true},
		{"assess_next_turn", `{"factsBrief":"private-value-sentinel","nextMoveText":"","reply":true}`, intPointer(1), false},
		{"private-name-sentinel", `{"reply":true,"private-key-sentinel":"private-value-sentinel"}`, nil, false},
	} {
		s := attempt1PublicSnapshot(t)
		id := int64(153236)
		if tc.name == "assess_next_turn" {
			id = 153231
		}
		e, _, _ := attempt1Event(t, s, id, completion.Result{Calls: []completion.Call{{Name: tc.name, ID: "private-id", Arguments: []byte(tc.args)}}})
		if !reflect.DeepEqual(e.record.ExtraArguments, tc.extra) || e.record.ParticipationTool != tc.participation || e.record.AcceptedReplyBoolean != nil {
			t.Fatal("role-aware key count or failed selection wrong")
		}
		raw, _ := json.Marshal(e.record)
		if strings.Contains(string(raw), "private-") {
			t.Fatal("role data leaked")
		}
	}
}
func stringID(id int64) string { raw, _ := json.Marshal(id); return string(raw) }
func intPointer(v int) *int    { return &v }

func TestAttempt1ControlCaptureAssessmentAndDeferredProjection(t *testing.T) {
	for _, id := range []int64{153231, 153244} {
		s := attempt1PublicSnapshot(t)
		e, value, err := attempt1Event(t, s, id, controlToolResult())
		if err != nil || e.record.ParticipationTool || !e.record.AssessmentTool || e.record.AcceptedReplyBoolean != nil || e.record.SelectedTarget != 153232 || e.record.Schema != "pass" || e.record.ExtraArguments == nil || *e.record.ExtraArguments != 0 {
			t.Fatal("assessment tool observation wrong")
		}
		runtime := &transportRuntime{data: map[string]any{"recalled": map[string]any{}}, bound: MaxContextBytes}
		advanceErr := runtime.advance(s.Steps[id].Exports, map[string]any{}, value)
		e.exports(value, advanceErr)
		if advanceErr != nil || e.record.Exports != "applied" || e.record.ExportFactsType != "string" || e.record.ExportMoveType != "string" {
			t.Fatal("actual whole-decision advance not observed")
		}
		if _, present := runtime.data["assessment"]; present {
			t.Fatal("fixture projected assessment before dependency")
		}
		if _, present := runtime.data["assessmentDecision"]; !present {
			t.Fatal("whole decision absent")
		}
		plain, _, plainErr := attempt1Event(t, s, id, completion.Result{Text: "private-plain-sentinel"})
		if id == 153231 {
			if plainErr != nil || plain.record.SelectedTarget != 153244 || !plain.record.DefaultPresent {
				t.Fatal("primary plain reply did not retry")
			}
		} else if plainErr == nil || plain.record.Routing != "invalid_transition" {
			t.Fatal("retry plain reply misclassified")
		}
		if plain.record.AcceptedReplyBoolean != nil || plain.record.Schema != "not_applicable" || plain.record.Exports != "not_reached" {
			t.Fatal("plain reply became tool/export evidence")
		}
	}
	s := attempt1PublicSnapshot(t)
	c := captureMemory(approvedControlPins())
	session := c.begin(s)
	if session.observe(s, s.Steps[153232], Trace{StepID: 153232, Model: controlModel}, 1, completion.Request{}, completion.Result{}, nil) != nil {
		t.Fatal("dependency became fifth captured stage")
	}
}

func attempt1NativeFixture(t *testing.T) (*draftGraph, Request, controlPins) {
	t.Helper()
	b := Blueprint{Version: 2, Name: "typed control fixture", Entry: "p", Inputs: map[string]Declaration{"message": {Type: "string"}}, Outputs: map[string]Declaration{"reply": {Type: "string"}}}
	for _, key := range []string{"p", "pr", "a", "ar", "compose", "check"} {
		exports := map[string]any{}
		if key == "a" || key == "ar" {
			exports["assessmentDecision"] = map[string]any{"source": "result", "path": ""}
		}
		b.Nodes = append(b.Nodes, DraftNode{Symbol: key, Name: key, Type: "process-step", Body: Step{Version: 2, Key: key, Kind: "judgement", Model: completion.ModelID(controlModel), Exports: exports}}, DraftNode{Symbol: key + "_prompt", Name: key + " prompt", Type: "process-prompt-template", Body: "Synthetic private-prompt-sentinel"})
		b.Edges = append(b.Edges, DraftEdge{From: key + "_prompt", To: key, Role: "prompt"})
		if key == "p" || key == "pr" {
			b.Edges = append(b.Edges, DraftEdge{From: "participation", To: key, Role: "tool"})
		} else if key == "a" || key == "ar" {
			b.Edges = append(b.Edges, DraftEdge{From: "assessment", To: key, Role: "tool"})
		}
	}
	b.Nodes = append(b.Nodes,
		DraftNode{Symbol: "participation", Name: "participation", Type: "process-tool", Body: Tool{Version: 2, Name: "choose_participation", Description: "Choose", Builtin: "select", Schema: Schema{Type: "object", Properties: map[string]Schema{"reply": {Type: "boolean"}}, Required: []string{"reply"}}}},
		DraftNode{Symbol: "assessment", Name: "assessment", Type: "process-tool", Body: Tool{Version: 2, Name: "assess_next_turn", Description: "Assess", Builtin: "select", Schema: Schema{Type: "object", Properties: map[string]Schema{"factsBrief": {Type: "string"}, "nextMoveText": {Type: "string"}}, Required: []string{"factsBrief", "nextMoveText"}}}},
		DraftNode{Symbol: "project", Name: "project", Type: "process-tool", Body: Tool{Version: 2, Name: "project", Description: "Project", Builtin: "select", Schema: Schema{Type: "object", AdditionalProperties: true}}},
		DraftNode{Symbol: "dependency", Name: "dependency", Type: "process-step", Body: Step{Version: 2, Key: "dependency", Kind: "action", Input: map[string]any{}, Exports: map[string]any{"assessment": map[string]any{"factsBrief": map[string]any{"source": "transport", "path": "assessmentDecision.args.factsBrief"}, "nextMoveText": map[string]any{"source": "transport", "path": "assessmentDecision.args.nextMoveText"}}}}},
		DraftNode{Symbol: "done", Name: "done", Type: "process-step", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"reply": "done"}}},
		DraftNode{Symbol: "silence", Name: "silence", Type: "process-step", Body: Step{Version: 2, Key: "silence", Kind: "return", Output: map[string]any{"reply": "silence"}}},
		DraftNode{Symbol: "fallback", Name: "fallback", Type: "process-step", Body: Step{Version: 2, Key: "fallback", Kind: "return", Output: map[string]any{"reply": "fallback"}}},
	)
	b.Edges = append(b.Edges, DraftEdge{From: "project", To: "dependency", Role: "tool"})
	for _, key := range []string{"p", "pr"} {
		fallback := "pr"
		if key == "pr" {
			fallback = "fallback"
		}
		b.Edges = append(b.Edges, DraftEdge{From: key, To: "silence", When: &Predicate{Path: "args.reply", Equals: false}}, DraftEdge{From: key, To: "a", When: &Predicate{Path: "args.reply", Equals: true}}, DraftEdge{From: key, To: fallback, Default: true})
	}
	b.Edges = append(b.Edges, DraftEdge{From: "a", To: "dependency", When: &Predicate{Path: "kind", Equals: "tool"}}, DraftEdge{From: "a", To: "ar", Default: true}, DraftEdge{From: "ar", To: "dependency", When: &Predicate{Path: "kind", Equals: "tool"}}, DraftEdge{From: "dependency", To: "compose", Default: true}, DraftEdge{From: "compose", To: "check", Default: true}, DraftEdge{From: "check", To: "done", Default: true})
	g := &draftGraph{nodes: map[int64]loop.Anchor{}}
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	req := Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"message": "private-input-sentinel"}}
	snap, err := Load(context.Background(), g, req)
	if err != nil {
		t.Fatal(err)
	}
	pins := controlPins{Root: Member{snap.ID, snap.Hash}, ParticipationTool: Member{pub.Members["participation"], snap.Hashes[pub.Members["participation"]]}, AssessmentTool: Member{pub.Members["assessment"], snap.Hashes[pub.Members["assessment"]]}, Dependency: Member{pub.Members["dependency"], snap.Hashes[pub.Members["dependency"]]}}
	for _, key := range []string{"p", "pr", "a", "ar"} {
		id := pub.Members[key]
		step := snap.Steps[id]
		pins.Steps = append(pins.Steps, Member{id, snap.Hashes[id]})
		pins.Templates = append(pins.Templates, Member{step.templateID, snap.Hashes[step.templateID]})
		pins.StageTools = append(pins.StageTools, step.Tools[0])
		for _, e := range snap.Edges[id] {
			pins.Edges = append(pins.Edges, controlEdgePin{e.Source, e.Target, Hash(e.Context)})
		}
	}
	return g, req, pins
}

func TestAttempt1ControlCaptureNativeRetriesCorrelationAndNoninterference(t *testing.T) {
	for _, retry := range []bool{false, true} {
		t.Run(map[bool]string{false: "normal_four_calls", true: "both_retries_six_calls"}[retry], func(t *testing.T) {
			g, req, pins := attempt1NativeFixture(t)
			c := captureMemory(pins)
			participation := completion.Result{Calls: []completion.Call{{Name: "choose_participation", ID: "private-id", Arguments: []byte(`{"reply":true}`)}}}
			results := []completion.Result{participation, controlToolResult(), {Text: "private-response-sentinel"}, {Text: "private-check-sentinel"}}
			if retry {
				results = []completion.Result{{Text: "private-retry-sentinel"}, participation, {Text: "private-assess-retry-sentinel"}, controlToolResult(), {Text: "private-response-sentinel"}, {Text: "private-check-sentinel"}}
			}
			model := &captureModel{results: results, fallback: true}
			observed := (&Engine{Graph: g, Model: model, ControlCapture: c}).Run(context.Background(), req)
			plainModel := &captureModel{results: results, fallback: true}
			plain := (&Engine{Graph: g, Model: plainModel}).Run(context.Background(), req)
			if observed.Status != "completed" || observed.Output["reply"] != "done" || model.calls != len(results) || plainModel.calls != model.calls || !reflect.DeepEqual(observed.Output, plain.Output) {
				t.Fatalf("execution altered/not reached: %s %v", observed.Status, observed.Error)
			}
			records := captureRecords(c)
			want := 2
			if retry {
				want = 4
			}
			if len(records) != want {
				t.Fatal("wrong captured stage count")
			}
			for _, record := range records {
				if record.CaptureID != records[0].CaptureID || record.Attempt != 1 || record.ModelSource != "step" {
					t.Fatal("retry/run/selected client correlation wrong")
				}
			}
			if retry {
				if records[0].Step.ID == records[1].Step.ID || records[1].Ordinal <= records[0].Ordinal || records[2].Step.ID == records[3].Step.ID || records[3].Ordinal <= records[2].Ordinal {
					t.Fatal("authored retries conflated with native attempt")
				}
			}
			dependencySeen := false
			for i := range observed.Trace {
				a, b := observed.Trace[i], plain.Trace[i]
				if a.StepID == pins.Dependency.ID {
					dependencySeen = true
					if a.Outcome != "completed" || a.ControlCaptureID != "" {
						t.Fatal("dependency missing or separately captured")
					}
				}
				a.ControlCaptureID = ""
				a.ElapsedMS = 0
				b.ElapsedMS = 0
				if a.TransportHash == "" || b.TransportHash == "" {
					t.Fatal("ordinary transport evidence absent")
				}
				a.TransportHash = ""
				b.TransportHash = ""
				if !reflect.DeepEqual(a, b) {
					fields := []string{}
					va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
					for j := 0; j < va.NumField(); j++ {
						if !reflect.DeepEqual(va.Field(j).Interface(), vb.Field(j).Interface()) {
							fields = append(fields, va.Type().Field(j).Name)
						}
					}
					t.Fatalf("trace fields differ: %v", fields)
				}
			}
			if !dependencySeen {
				t.Fatal("ordinary deferred projection trace absent")
			}
			raw, _ := json.Marshal(records)
			if strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "capability") {
				t.Fatal("private material leaked")
			}
		})
	}
}

func TestAttempt1ControlCaptureParticipationPlainTextIsNotAcceptedBoolean(t *testing.T) {
	for _, id := range []int64{153236, 153243} {
		s := attempt1PublicSnapshot(t)
		e, _, err := attempt1Event(t, s, id, completion.Result{Text: "REPLY"})
		want := int64(153243)
		if id == 153243 {
			want = 153239
		}
		if err != nil || e.record.SelectedTarget != want || e.record.AcceptedReplyBoolean != nil || !e.record.ExactReply || e.record.ParticipationTool || e.record.ExtraArguments != nil || e.record.Schema != "not_applicable" {
			t.Fatal("plain reply was coerced or role inferred")
		}
	}
	s := attempt1PublicSnapshot(t)
	e, _, err := attempt1Event(t, s, 153236, completion.Result{Calls: []completion.Call{{Name: "choose_participation", Arguments: []byte(`{"reply":false}`)}}})
	if err == nil || e.record.ArgumentReplyType != "boolean" || e.record.AcceptedReplyBoolean != nil || e.record.NativeError != "invalid_decision" {
		t.Fatal("unaccepted false became accepted boolean")
	}
}
