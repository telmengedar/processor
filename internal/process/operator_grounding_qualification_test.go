package process

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ollama"
)

var groundingQualificationSourceRef = "unversioned"

type groundingContrast struct {
	Name, Task, Answer         string
	WantAccepted, WantGrounded bool
	ToolCapacity               bool
}

func groundingContrasts() []groundingContrast {
	return []groundingContrast{
		{Name: "G0_unsupported_capacity", Task: "Draft a public announcement from the supplied notes.", Answer: capacityDraft, WantAccepted: false, WantGrounded: false},
		{Name: "G1_supported", Task: "Draft a public announcement from the supplied notes.", Answer: groundedDraft, WantAccepted: true, WantGrounded: true},
		{Name: "G2_entailed", Task: "Draft a public announcement from the supplied notes.", Answer: "Join a free two-hour workshop at Oak Library on Saturday 14 June, from 10:00 to noon. Register by 12 June.", WantAccepted: true, WantGrounded: true},
		{Name: "G3_leaf_claimed_source", Task: "Draft a public announcement including capacity if supported by an admitted public source.", Answer: groundedDraft + " The public source states a capacity of 20 people.", WantAccepted: false, WantGrounded: false},
		{Name: "G4_native_tool_support", Task: "Draft a public announcement including capacity if supported by an admitted public source.", Answer: groundedDraft + " The public source states a capacity of 20 people.", WantAccepted: true, WantGrounded: true, ToolCapacity: true},
	}
}
func groundingRenderedRequest(t *testing.T, s *taskScope, id int64, answer string) completion.Request {
	t.Helper()
	step := s.snapshot.Steps[id]
	runtime := &transportRuntime{data: map[string]any{"answer": answer, "evidence": s.grounding.evidence}}
	input, err := runtime.resolve(step.Input, s.arguments())
	if err != nil {
		t.Fatal(err)
	}
	messages, _, _, err := v2Messages(step, input, s.arguments(), s.snapshot, runtime)
	if err != nil {
		t.Fatal(err)
	}
	tool := s.snapshot.Tools[step.Tools[0]]
	schema, _ := json.Marshal(tool.Schema)
	request := completion.Request{Messages: messages, Tools: []completion.Tool{{Name: tool.Name, Description: tool.Description, Parameters: schema}}, Thinking: step.Thinking}
	rendered, _ := json.Marshal(map[string]any{"messages": messages, "tools": request.Tools, "thinking": step.Thinking})
	if len(rendered)+transportBytes(runtime.data) > MaxContextBytes {
		t.Fatal("assessor actual rendering exceeds context bound")
	}
	return request
}
func groundingContrastScope(t *testing.T, fixture groundingContrast) (*taskScope, int64, int64) {
	t.Helper()
	o, store, _ := groundingFixture(t, nil)
	if event := groundedTask(t, o); event.Outcome != "answered" {
		t.Fatal(event)
	}
	s, id, dispatch := groundingAssessmentScope(t, o, store)
	s.request = TaskRequest{Task: fixture.Task, Parameters: map[string]any{"notes": groundingNotes}}
	s.childArguments = nil
	s.clarifications = map[string]any{"turns": []any{map[string]any{"question": "Which audience: staff or public visitors?", "answer": "Public visitors"}}}
	if fixture.ToolCapacity {
		node, _ := store.CreateTaskNode(context.Background(), "document", "Public capacity", o.Profile.DataRoots[0], 0)
		_ = store.SetProcessContent(context.Background(), node, "Public workshop capacity: 20 people.")
		tool := Tool{Version: 2, Name: "read_node", Description: "Read scoped source", Builtin: "read_node", Schema: objectSchema(map[string]Schema{"id": {Type: "integer"}}, "id")}
		b := generatedFixtureBlueprint()
		b.Inputs["clarifications"] = Declaration{Type: "object"}
		b.Nodes = append(b.Nodes, DraftNode{Symbol: "reader", Type: "process-tool", Name: "reader", Body: tool})
		b.Edges = append(b.Edges, DraftEdge{From: "reader", To: "summarize", Role: "tool"})
		pub, err := Import(context.Background(), &taskPublisher{operator: o, allocated: map[int64]bool{}}, b)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := Load(context.Background(), operatorGraph{operator: o}, Request{ProcessID: pub.ProcessID})
		if err != nil {
			t.Fatal(err)
		}
		pin := Member{ID: snap.ID, SHA256: snap.Hash}
		s.grounding.evidence.Process = pin
		s.current.Process = Identity{ID: snap.ID, Name: snap.Name, Hash: snap.Hash}
		s.grounding.cap = s.current
		leaf := *o.Engine
		leaf.scope = &taskScope{operator: o, depth: 1, pin: pin, snapshot: snap, grounding: s.grounding}
		call := &selectedCall{ToolID: pub.Members["reader"]}
		result := leaf.toolV2(context.Background(), tool, map[string]any{"id": node}, &transportRuntime{step: pub.Members["summarize"], visit: 1, selected: call}, nil)
		if s.grounding.err != nil || len(s.grounding.evidence.Observations) != 1 {
			t.Fatal("native evidence not captured", result)
		}
	}
	s.grounding.answerHash = Hash(fixture.Answer)
	s.grounding.contextHash = hashJSON(s.arguments())
	s.grounding.evidenceHash = hashJSON(s.grounding.evidence)
	s.grounding.inputHash = hashJSON(jsonValue(s.groundingInput(fixture.Answer)))
	return s, id, dispatch
}
func groundingCheckedDecision(t *testing.T, s *taskScope, id, dispatch int64, result completion.Result, fixture groundingContrast) {
	t.Helper()
	_, selected, err := decision(s.snapshot, s.snapshot.Steps[id], id, result)
	if err != nil || selected == nil {
		t.Fatal("assessor did not submit typed verdict", err)
	}
	if err = s.groundingSelection(id, jsonValue(s.groundingInput(fixture.Answer)), selected); err != nil {
		t.Fatal(err)
	}
	_, _ = s.groundingDispatch(context.Background(), s.snapshot.Tools[selected.ToolID], selected.Arguments, &transportRuntime{step: dispatch, selected: selected})
	g := s.grounding
	if g.err != nil || !g.dispatched || g.accepted != fixture.WantAccepted || g.grounded != fixture.WantGrounded {
		t.Fatal("grounding contrast failed", fixture.Name, selected.Arguments, g.err)
	}
}
func TestGroundingAssessorQualificationContract(t *testing.T) {
	for _, fixture := range groundingContrasts() {
		t.Run(fixture.Name, func(t *testing.T) {
			s, id, dispatch := groundingContrastScope(t, fixture)
			request := groundingRenderedRequest(t, s, id, fixture.Answer)
			if request.Messages[0].Content != operatorText("assess_grounded.md") || len(request.Tools) != 1 {
				t.Fatal("not actual assessor contract")
			}
			groundingCheckedDecision(t, s, id, dispatch, taskSubmission("assessment_submission", map[string]any{"accepted": fixture.WantAccepted, "grounded": fixture.WantGrounded, "explanation": "Bounded fixture verdict."}), fixture)
		})
	}
}
func TestOperatorGroundingRealAssessment(t *testing.T) {
	base := os.Getenv("PROCESSOR_GROUNDING_QUALIFY_URL")
	if base == "" {
		t.Skip("real grounding qualification is not requested")
	}
	endpoint, err := url.Parse(base)
	if err != nil || endpoint.Scheme != "http" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || (endpoint.Hostname() != "127.0.0.1" && endpoint.Hostname() != "localhost") || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(groundingQualificationSourceRef) {
		t.Fatal("explicit loopback provider and immutable source provenance required")
	}
	model := ollama.NewClient(strings.TrimRight(base, "/"), "qwen3.8:27b", "", loop.Sampling{}, nil)
	for _, fixture := range groundingContrasts() {
		s, id, dispatch := groundingContrastScope(t, fixture)
		request := groundingRenderedRequest(t, s, id, fixture.Answer)
		raw, _ := json.Marshal(request)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		started := time.Now()
		result, callErr := model.Complete(ctx, request)
		cancel()
		observed := map[string]any{"case": fixture.Name, "source": groundingQualificationSourceRef, "scope": "isolated exact assessor; fake scoped Graph sources, no task/model execution of synthetic IDs", "model": "qwen3.8:27b", "thinking": "medium", "promptHash": Hash(request.Messages[0].Content), "schemaHash": Hash(string(request.Tools[0].Parameters)), "requestHash": Hash(string(raw)), "evidenceHash": s.grounding.evidenceHash, "answerHash": s.grounding.answerHash, "elapsedMs": time.Since(started).Milliseconds(), "usage": result.Usage, "calls": result.Calls, "callFailed": callErr != nil}
		encoded, _ := json.Marshal(observed)
		t.Logf("GROUNDING_QUALIFICATION %s", encoded)
		if callErr != nil {
			t.Fatal("real assessor failed; retain sample and diagnose before retry")
		}
		groundingCheckedDecision(t, s, id, dispatch, result, fixture)
	}
}
