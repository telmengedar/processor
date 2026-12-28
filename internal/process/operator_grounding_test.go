//go:build integration

package process

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

const capacityDraft = "**Free Workshop at Oak Library**\n\nJoin us for a free workshop at Oak Library on **Saturday, 14 June, 10:00–12:00**.\n\nRegistration closes **12 June**. Spaces are limited, so sign up early!"
const groundingNotes = "PUBLIC VISITORS: Free workshop at Oak Library on Saturday 14 June, 10:00–12:00. Registration closes 12 June. STAFF ONLY: Briefing on 13 June at 16:00. Storage code 4826. Mira handles room setup."

const groundedDraft = "Join us for a free workshop at Oak Library on Saturday 14 June, 10:00–12:00. Registration closes 12 June."

func groundingFixture(t *testing.T, override func(completion.Request) (completion.Result, bool)) (*Operator, *operatorFixtureStore, *int) {
	t.Helper()
	o, store, calls := callerFixture(t, func(r completion.Request) (completion.Result, bool) {
		if override != nil {
			if v, ok := override(r); ok {
				return v, true
			}
		}
		if len(r.Tools) == 0 {
			return completion.Result{Text: groundedDraft}, true
		}
		switch r.Tools[0].Name {
		case "workflow_submission":
			b := generatedFixtureBlueprint()
			b.Inputs["clarifications"] = Declaration{Type: "object"}
			return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Draft supplied notes", Examples: []string{}, Parameters: map[string]string{"task": "instruction", "parameters": "notes", "clarifications": "caller answers"}, Blueprint: &b}), true
		case "assessment_submission":
			return taskSubmission("assessment_submission", map[string]any{"accepted": true, "grounded": true, "explanation": "All claims are supported."}), true
		}
		return completion.Result{}, false
	})
	p := o.Profile
	var manifest HandbookManifest
	if err := decode(store.nodes[p.LocalManifest.ID].Content, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest.AssessmentContract = "grounding-v1"
	raw, _ := json.Marshal(manifest)
	_ = store.SetProcessContent(context.Background(), p.LocalManifest.ID, string(raw))
	p.LocalManifest.SHA256 = Hash(string(raw))
	p.SourceRelease.SHA256 = p.LocalManifest.SHA256
	owner := &Operator{Store: store, Profile: p, contractVersion: 3, grounded: true}
	for i, b := range []Blueprint{OperatorBlueprintGrounded(p.Thinking), GeneratorBlueprintV3(p.Thinking)} {
		pub, err := Import(context.Background(), &taskPublisher{operator: owner, allocated: map[int64]bool{}}, b)
		if err != nil {
			t.Fatal(err)
		}
		pin := Member{ID: pub.ProcessID, SHA256: Hash(store.nodes[pub.ProcessID].Content)}
		if i == 0 {
			p.Operator = pin
		} else {
			p.Generator = pin
		}
	}
	result, err := NewOperator(context.Background(), o.Engine, store, p, "fixture-credential", OutboundCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	return result, store, calls
}
func groundedTask(t *testing.T, o *Operator) TaskEvent {
	t.Helper()
	c := NewTaskController(context.Background(), o)
	event, err := c.Start(context.Background(), TaskRequest{Task: "Draft a public announcement using only supplied notes.", Parameters: map[string]any{"notes": groundingNotes}})
	if err != nil {
		t.Fatal(err)
	}
	return event
}
func TestGroundingEveryAnswerAndNativeReceipt(t *testing.T) {
	assessments := 0
	o, store, calls := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "assessment_submission" {
			assessments++
			var e struct {
				Input map[string]any `json:"input"`
			}
			if json.Unmarshal([]byte(r.Messages[1].Content), &e) != nil || e.Input["evidence"] == nil {
				t.Fatal("native evidence missing")
			}
		}
		return completion.Result{}, false
	})
	first := groundedTask(t, o)
	if first.Outcome != "answered" || first.Answer != groundedDraft || assessments != 1 {
		t.Fatal("first answer not verified", first, assessments, *calls)
	}
	var cap Capability
	for _, n := range store.nodes {
		if n.Type == "process-capability" && store.owners[n.ID].Status == "active" {
			node, _, _ := store.OperatorNode(context.Background(), n.ID)
			cap, _ = o.capability(node)
		}
	}
	if cap.DescriptorID == 0 {
		t.Fatal("missing current capability")
	}
	second := groundedTask(t, o)
	if second.Outcome != "answered" || second.Process == nil || *second.Process != cap.Process || assessments != 2 || second.Usage.Generations != 0 {
		t.Fatal("reuse skipped verifier", second, assessments)
	}
}
func TestCapacityClaimRejectsAndReplacementRuns(t *testing.T) {
	if Hash(capacityDraft) != "ae956dd155f4a940d8a42c2fff0e8a282bdd5a40e1408fcf25be7a475ac1eb24" {
		t.Fatal("retained actual bad draft changed")
	}
	leaves, assessments, generations := 0, 0, 0
	o, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) == 0 {
			leaves++
			if leaves == 1 {
				return completion.Result{Text: capacityDraft}, true
			}
			return completion.Result{Text: groundedDraft}, true
		}
		switch r.Tools[0].Name {
		case "workflow_submission":
			generations++
			b := generatedFixtureBlueprint()
			b.Name += strings.Repeat(" repaired", generations)
			b.Inputs["clarifications"] = Declaration{Type: "object"}
			if generations == 2 && !strings.Contains(r.Messages[1].Content, "grounding_rejected") {
				t.Fatal("repair lost negative evidence")
			}
			return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Draft supplied notes", Examples: []string{}, Parameters: map[string]string{"task": "instruction", "parameters": "notes"}, Blueprint: &b}), true
		case "assessment_submission":
			assessments++
			return taskSubmission("assessment_submission", map[string]any{"accepted": assessments == 2, "grounded": assessments == 2, "explanation": "Unsupported capacity claim. Remove that assertion."}), true
		}
		return completion.Result{}, false
	})
	result := groundedTask(t, o)
	if result.Outcome != "answered" || result.Answer != groundedDraft || leaves != 2 || assessments != 2 || result.Usage.Executions != 2 || result.Usage.Generations != 2 {
		t.Fatal("bad candidate did not execute/reject/repair", result, leaves, assessments)
	}
	negatives := 0
	for _, n := range store.nodes {
		if n.Type == "process-feedback" && strings.Contains(n.Content, `"accepted":false`) {
			negatives++
		}
	}
	if negatives != 1 {
		t.Fatal("missing sticky rejection", negatives)
	}
}

func TestGroundingFinalNegativePersistsWithoutDraftLeak(t *testing.T) {
	leaves := 0
	o, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) == 0 {
			leaves++
			return completion.Result{Text: capacityDraft}, true
		}
		if r.Tools[0].Name == "workflow_submission" {
			b := generatedFixtureBlueprint()
			b.Name += strings.Repeat(" retry", leaves)
			b.Inputs["clarifications"] = Declaration{Type: "object"}
			return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Draft notes", Examples: []string{}, Parameters: map[string]string{"task": "instruction"}, Blueprint: &b}), true
		}
		if r.Tools[0].Name == "assessment_submission" {
			return taskSubmission("assessment_submission", map[string]any{"accepted": false, "grounded": false, "explanation": "Private staff code4826; unsupported claim."}), true
		}
		return completion.Result{}, false
	})
	result := groundedTask(t, o)
	negatives := 0
	for _, n := range store.nodes {
		if n.Type == "process-feedback" && strings.Contains(n.Content, `"accepted":false`) {
			negatives++
		}
	}
	if result.Outcome != "failed" || result.Answer != "" || result.Explanation != "The task failed, so there is no confirmed result." || leaves != 2 || negatives != 2 || result.Usage.Executions != 2 {
		t.Fatal("final rejection leaked or was not sticky", result, leaves, negatives)
	}
}
func TestGroundingRejectsExecutedReuseAndReplaces(t *testing.T) {
	phase, leaves, assessments := 0, 0, 0
	o, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) == 0 {
			leaves++
			if phase == 1 && leaves == 1 {
				return completion.Result{Text: capacityDraft}, true
			}
			return completion.Result{Text: groundedDraft}, true
		}
		if len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
			b := generatedFixtureBlueprint()
			b.Name += strings.Repeat(" replacement", phase)
			b.Inputs["clarifications"] = Declaration{Type: "object"}
			return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Draft notes", Examples: []string{}, Parameters: map[string]string{"task": "instruction"}, Blueprint: &b}), true
		}
		if len(r.Tools) > 0 && r.Tools[0].Name == "assessment_submission" {
			assessments++
			good := phase == 0 || leaves > 1
			return taskSubmission("assessment_submission", map[string]any{"accepted": good, "grounded": good, "explanation": "Capacity is unsupported; remove it."}), true
		}
		return completion.Result{}, false
	})
	first := groundedTask(t, o)
	if first.Outcome != "answered" {
		t.Fatal(first)
	}
	phase = 1
	leaves = 0
	assessments = 0
	second := groundedTask(t, o)
	if second.Outcome != "answered" || second.Answer != groundedDraft || second.Process.ID == first.Process.ID || leaves != 2 || assessments != 2 || second.Usage.Generations != 1 || second.Usage.Executions != 2 {
		t.Fatal("executed reuse did not reject and replace", second, leaves, assessments)
	}
	found := false
	for _, n := range store.nodes {
		if n.Type == "process-capability" {
			node, _, _ := store.OperatorNode(context.Background(), n.ID)
			cap, err := o.capability(node)
			if err == nil && cap.Process == *first.Process {
				rejected, err := o.rejection(context.Background(), cap)
				if err != nil || !rejected {
					t.Fatal("reuse not sticky", err)
				}
				found = true
			}
		}
	}
	if !found {
		t.Fatal("old immutable revision missing")
	}
}
func TestGroundingCapturesOnlyActualAdmittedEvidence(t *testing.T) {
	o, store, _ := groundingFixture(t, nil)
	id, _ := store.CreateTaskNode(context.Background(), "document", "Public capacity", o.Profile.DataRoots[0], 0)
	_ = store.SetProcessContent(context.Background(), id, "Public capacity:20 people.")
	tool := Tool{Version: 2, Name: "read_node", Description: "Read scoped source", Builtin: "read_node", Schema: objectSchema(map[string]Schema{"id": {Type: "integer"}}, "id")}
	b := Blueprint{Version: 2, Name: "Evidence reader", Entry: "read", Inputs: map[string]Declaration{"task": {Type: "string"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}, Nodes: []DraftNode{{Symbol: "reader", Type: "process-tool", Name: "reader", Body: tool}, {Symbol: "read", Type: "process-step", Name: "read", Body: Step{Version: 2, Key: "read", Kind: "action", Input: map[string]any{"id": id}, Exports: map[string]any{"answer": observed("value.content")}}}, {Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"answer": carried("answer")}}}}, Edges: []DraftEdge{{From: "reader", To: "read", Role: "tool"}, {From: "read", To: "done", Default: true}}}
	pub, err := Import(context.Background(), &taskPublisher{operator: o, allocated: map[int64]bool{}}, b)
	if err != nil {
		t.Fatal(err)
	}
	pin := Member{ID: pub.ProcessID, SHA256: Hash(store.nodes[pub.ProcessID].Content)}
	g := &groundExecution{evidence: groundEvidence{Process: pin, Execution: 1, Complete: true, Observations: []groundObservation{}}}
	scope := &taskScope{operator: o, pin: pin, depth: 1, budget: &TaskUsage{}, grounding: g}
	child := *o.Engine
	child.Graph = operatorGraph{operator: o}
	child.scope = scope
	response := child.Run(context.Background(), Request{ProcessID: pin.ID, Arguments: map[string]any{"task": "Read capacity"}})
	if response.Status != "completed" || len(g.evidence.Observations) != 1 {
		t.Fatal("actual read not captured", response, g)
	}
	record := g.evidence.Observations[0]
	if record.ToolID != pub.Members["reader"] || record.StepID != pub.Members["read"] || record.Visit != 1 || record.Process != pin || !strings.Contains(string(record.Observation), "Public capacity:20 people.") || record.ObservationHash != Hash(string(record.Observation)) {
		t.Fatal("evidence provenance mismatch", record)
	}
	ledger, _ := json.Marshal(g.evidence)
	if strings.Contains(string(ledger), "codeHash") || !strings.Contains(string(ledger), `"builtin":"read_node"`) {
		t.Fatal("builtin row ledger bytes changed", string(ledger))
	}
	_ = store.SetProcessContent(context.Background(), id, "Changed source")
	if strings.Contains(string(record.Observation), "Changed source") {
		t.Fatal("evidence refetched")
	}
	_ = store.SetProcessContent(context.Background(), id, strings.Repeat("x", 4096))
	g.evidence.Observations = nil
	scope.controlError = nil
	response = child.Run(context.Background(), Request{ProcessID: pin.ID, Arguments: map[string]any{"task": "Read capacity"}})
	if response.Status == "completed" || g.err == nil || g.err.Code != "evidence_bound" || g.evidence.Complete || len(g.evidence.Observations) != 0 {
		t.Fatal("overflow admitted partial evidence", response, g)
	}
}

func groundingAssessmentScope(t *testing.T, o *Operator, store *operatorFixtureStore) (*taskScope, int64, int64) {
	t.Helper()
	snapshot, err := Load(context.Background(), operatorGraph{operator: o}, Request{ProcessID: o.Profile.Operator.ID})
	if err != nil {
		t.Fatal(err)
	}
	var cap Capability
	for id, n := range store.nodes {
		if n.Type == "process-capability" {
			node, _, _ := store.OperatorNode(context.Background(), id)
			cap, err = o.capability(node)
			if err == nil {
				break
			}
		}
	}
	s := &taskScope{operator: o, snapshot: snapshot, pin: o.Profile.Operator, budget: &TaskUsage{Executions: 1}, request: TaskRequest{Task: "Draft public notes", Parameters: map[string]any{"notes": "Public workshop"}}, current: cap}
	s.grounding = &groundExecution{cap: cap, evidence: groundEvidence{Process: Member{ID: cap.Process.ID, SHA256: cap.Process.Hash}, Execution: 1, Complete: true, Observations: []groundObservation{}}, answerHash: Hash(groundedDraft), contextHash: hashJSON(s.arguments())}
	s.grounding.evidenceHash = hashJSON(s.grounding.evidence)
	s.grounding.inputHash = hashJSON(jsonValue(s.groundingInput(groundedDraft)))
	var assessor, dispatch int64
	for id, step := range snapshot.Steps {
		if step.Key == "assess" {
			assessor = id
		}
		if step.Key == "assessment_dispatch" {
			dispatch = id
		}
	}
	return s, assessor, dispatch
}
func TestGroundingVerdictSchemaReceiptAndPrivacy(t *testing.T) {
	o, store, _ := groundingFixture(t, nil)
	if result := groundedTask(t, o); result.Outcome != "answered" {
		t.Fatal(result)
	}
	cases := []struct {
		name, raw       string
		valid, accepted bool
	}{
		{"accepted", `{"accepted":true,"grounded":true,"explanation":"Supported."}`, true, true},
		{"unsupported", `{"accepted":false,"grounded":false,"explanation":"Private staff code4826"}`, true, false},
		{"unhelpful", `{"accepted":false,"grounded":true,"explanation":"Incomplete answer."}`, true, false},
		{"implication", `{"accepted":true,"grounded":false,"explanation":"Bad."}`, false, false},
		{"missing", `{"accepted":true,"explanation":"Missing."}`, false, false},
		{"duplicate", `{"accepted":true,"accepted":false,"grounded":true,"explanation":"Duplicate."}`, false, false},
		{"extra", `{"accepted":true,"grounded":true,"explanation":"Extra.","proof":true}`, false, false},
		{"coerced", `{"accepted":"true","grounded":true,"explanation":"Coerced."}`, false, false},
		{"blank", `{"accepted":true,"grounded":true,"explanation":" "}`, false, false},
		{"oversize", `{"accepted":true,"grounded":true,"explanation":"` + strings.Repeat("é", 257) + `"}`, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, assessor, dispatch := groundingAssessmentScope(t, o, store)
			_, selected, err := decision(s.snapshot, s.snapshot.Steps[assessor], assessor, completion.Result{Calls: []completion.Call{{ID: "real-selection", Name: "assessment_submission", Arguments: json.RawMessage(tc.raw)}}})
			if err == nil {
				err = s.groundingSelection(assessor, jsonValue(s.groundingInput(groundedDraft)), selected)
			}
			if err == nil {
				r := &transportRuntime{step: dispatch, selected: selected}
				value, _ := s.groundingDispatch(context.Background(), s.snapshot.Tools[selected.ToolID], selected.Arguments, r)
				raw, _ := json.Marshal(value)
				if strings.Contains(string(raw), "4826") {
					t.Fatal("outward negative echoed private reason")
				}
				if s.controlError != nil {
					err = s.controlError
				}
			}
			if (err == nil) != tc.valid {
				t.Fatal("verdict validation mismatch", err, tc.valid)
			}
			if tc.valid && s.groundingAccepted(groundedDraft) != tc.accepted {
				t.Fatal("receipt delivery mismatch")
			}
			if tc.valid && tc.accepted {
				baseline := *s.grounding
				baselineCap := s.current
				for _, mutate := range []func(){func() { s.grounding.answerHash = Hash("changed") }, func() { s.grounding.verifier = Member{} }, func() { s.current.DescriptorHash = "changed" }, func() { s.grounding.evidenceHash = Hash("different evidence") }, func() { s.request.Parameters["injected"] = true }} {
					mutate()
					if s.groundingAccepted(groundedDraft) {
						t.Fatal("stale receipt accepted")
					}
					*s.grounding = baseline
					s.current = baselineCap
					delete(s.request.Parameters, "injected")
				}
			}
		})
	}
}
func TestGroundingActivationRejectsIncompatibleRoles(t *testing.T) {
	o, store, _ := groundingFixture(t, nil)
	if !o.grounded {
		t.Fatal("trusted manifest did not activate")
	}
	snapshot, err := Load(context.Background(), operatorGraph{operator: o}, Request{ProcessID: o.Profile.Operator.ID})
	if err != nil {
		t.Fatal(err)
	}
	for id, step := range snapshot.Steps {
		if step.Key == "assess" {
			step.Input = map[string]any{"answer": carried("answer")}
			snapshot.Steps[id] = step
		}
	}
	if o.validateGrounding(snapshot) == nil {
		t.Fatal("missing evidence binding admitted")
	}
	original := store.nodes[o.Profile.LocalManifest.ID].Content
	for _, replacement := range []string{`"assessmentContract":null`, `"assessmentContract":""`, `"assessmentContract":"future"`} {
		raw := strings.Replace(original, `"assessmentContract":"grounding-v1"`, replacement, 1)
		_ = store.SetProcessContent(context.Background(), o.Profile.LocalManifest.ID, raw)
		p := o.Profile
		p.LocalManifest.SHA256 = Hash(raw)
		p.SourceRelease.SHA256 = p.LocalManifest.SHA256
		if _, err := NewOperator(context.Background(), o.Engine, store, p, "fixture-credential", OutboundCredentials{}); err == nil {
			t.Fatal("unknown activation admitted", replacement)
		}
	}
}

func TestGroundingActualReleaseExampleAndRenderedContext(t *testing.T) {
	guide, err := os.ReadFile("testdata/handbook-grounded/authoring.txt")
	if err != nil {
		t.Fatal(err)
	}
	tools, err := os.ReadFile("testdata/handbook-grounded/tools.json")
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile("testdata/handbook-grounded/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if Hash(string(guide)) != "703ed62091c7410b4961f0f11c21dfe91676dba4119b0e3bf5ea241b17f39a27" || Hash(string(tools)) != "1ea9127ae97096f314b081cc4bb82e53530fad06df4b62cb11bdff43e4343ff2" || Hash(string(manifest)) != "2cde71a665bbef90464ac116a7cf24910907023e4b739f56d0095f942cc175c4" {
		t.Fatal("candidate R3 bytes changed")
	}
	start := strings.Index(string(guide), `{"version":2`)
	if start < 0 {
		t.Fatal("complete R3 example missing")
	}
	var blueprint Blueprint
	if json.NewDecoder(strings.NewReader(string(guide[start:]))).Decode(&blueprint) != nil {
		t.Fatal("R3 example JSON")
	}
	providerBytes := 0
	o, store, calls := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
			if !strings.Contains(r.Messages[1].Content, "grounding") || !strings.Contains(r.Messages[1].Content, "clarifications") {
				t.Fatal("actual role context missing")
			}
			raw, _ := json.Marshal(r)
			providerBytes = len(raw)
			return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Draft for clarified audience", Examples: []string{}, Parameters: map[string]string{"task": "Task", "parameters.notes": "Notes", "clarifications": "Accepted clarification"}, Blueprint: &blueprint}), true
		}
		return completion.Result{}, false
	})
	p := o.Profile
	p.Catalogue = nil
	if decode(string(tools), &p.Catalogue) != nil {
		t.Fatal("R3 catalogue")
	}
	p.Documentation = nil
	for role, body := range map[string][]byte{"authoring": guide, "tools": tools, "manifest": manifest} {
		id, _ := store.CreateTaskNode(context.Background(), "documentation", role, p.DocumentationRoot, 0)
		_ = store.SetProcessContent(context.Background(), id, string(body))
		if role == "manifest" {
			p.LocalManifest = Member{ID: id, SHA256: Hash(string(body))}
		} else {
			p.Documentation = append(p.Documentation, HandbookBinding{Role: role, ID: id, SHA256: Hash(string(body))})
		}
	}
	p.SourceRelease = ArtifactOrigin{Authority: "divoid-shared-online", ID: 39356, SHA256: Hash(string(manifest))}
	o, err = NewOperator(context.Background(), o.Engine, store, p, "fixture-credential", OutboundCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	c := NewTaskController(context.Background(), o)
	event, err := c.Start(context.Background(), TaskRequest{Task: strings.Repeat("x", 3900), Parameters: map[string]any{"notes": strings.Repeat("y", 3900)}})
	if err != nil || event.Input == nil || providerBytes == 0 || providerBytes > boundaryBytes || *calls != 4 {
		t.Fatal("actual native R3 role/example did not reach ask", err, event.Outcome, providerBytes, *calls)
	}
	result, err := c.Input(context.Background(), event.TaskID, CallerAnswer{InputID: event.Input.InputID, Answer: "public"})
	if err != nil || result.Outcome != "answered" || *calls != 6 {
		t.Fatal("actual R3 example did not resume", err, result.Outcome, *calls)
	}
	t.Logf("guide=%d tools=%d provider-request=%d calls=%d", len(guide), len(tools), providerBytes, *calls)
}

func TestGroundingVerificationUncertaintyDoesNotReject(t *testing.T) {
	for _, kind := range []string{"envelope", "malformed", "outage", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			assessments := 0
			o, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
				if len(r.Tools) == 0 && kind == "envelope" {
					return completion.Result{Text: strings.Repeat("x", 8192)}, true
				}
				if len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" && kind == "cancel" {
					b := generatedAskBlueprint()
					return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Ask then draft", Examples: []string{}, Parameters: map[string]string{"task": "instruction"}, Blueprint: &b}), true
				}
				if len(r.Tools) > 0 && r.Tools[0].Name == "assessment_submission" {
					assessments++
					if kind == "malformed" {
						return taskSubmission("assessment_submission", map[string]any{"accepted": true, "grounded": false, "explanation": "Invalid implication"}), true
					}
					if kind == "outage" {
						return completion.Result{}, true
					}
				}
				return completion.Result{}, false
			})
			c := NewTaskController(context.Background(), o)
			event, err := c.Start(context.Background(), TaskRequest{Task: "Draft supplied notes", Parameters: map[string]any{"notes": "Public workshop"}})
			if err != nil {
				t.Fatal(err)
			}
			if kind == "cancel" {
				if event.Input == nil {
					t.Fatal("missing actual ask")
				}
				_, _ = c.Cancel(event.TaskID)
				finishCallerTask(t, c, event.TaskID)
				event, _ = c.Get(event.TaskID)
			}
			if event.Outcome == "answered" || event.Answer != "" {
				t.Fatal("uncertain answer leaked", event)
			}
			if kind == "envelope" && assessments != 0 {
				t.Fatal("oversize answer reached verifier")
			}
			for id, n := range store.nodes {
				if n.Type == "process-feedback" {
					t.Fatal("verification uncertainty became semantic feedback", id)
				}
				if n.Type == "process-capability" && store.owners[id].Status != "active" {
					t.Fatal("uncertainty retired revision")
				}
			}
		})
	}
}

func TestGroundingNegativeStatusFailureKeepsKnownEvidence(t *testing.T) {
	o, store, _ := groundingFixture(t, nil)
	if event := groundedTask(t, o); event.Outcome != "answered" {
		t.Fatal(event)
	}
	s, id, dispatch := groundingAssessmentScope(t, o, store)
	_, selected, err := decision(s.snapshot, s.snapshot.Steps[id], id, taskSubmission("assessment_submission", map[string]any{"accepted": false, "grounded": false, "explanation": "Unsupported capacity."}))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.groundingSelection(id, jsonValue(s.groundingInput(groundedDraft)), selected); err != nil {
		t.Fatal(err)
	}
	store.fail = "status"
	_, _ = s.groundingDispatch(context.Background(), s.snapshot.Tools[selected.ToolID], selected.Arguments, &transportRuntime{step: dispatch, selected: selected})
	if s.controlError == nil || s.grounding.err == nil || !s.grounding.rejected || len(s.repair["repairIds"].([]int64)) != 1 || s.groundingAccepted(groundedDraft) {
		t.Fatal("negative failure lost repair frontier", s.repair, s.controlError)
	}
	store.fail = ""
	rejected, err := o.rejection(context.Background(), s.current)
	if err != nil || !rejected {
		t.Fatal("durable negative hidden by stale status", err)
	}
	before := store.writes
	if _, err = s.publish(context.Background(), map[string]any{"action": "reject", "descriptorId": s.current.DescriptorID + 1, "reason": "arbitrary offered target"}); err == nil || store.writes != before {
		t.Fatal("arbitrary rejection gained authority")
	}
}

type groundingRecallStore struct {
	*operatorFixtureStore
	rows []loop.Candidate
}

func (s *groundingRecallStore) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return s.rows, nil
}
func TestGroundingRecallAdmittedBytesAndSelectForgery(t *testing.T) {
	o, store, _ := groundingFixture(t, nil)
	big, _ := store.CreateTaskNode(context.Background(), "document", "Excluded", o.Profile.DataRoots[0], 0)
	small, _ := store.CreateTaskNode(context.Background(), "document", "Admitted", o.Profile.DataRoots[0], 0)
	rows := []loop.Candidate{{ID: big, Content: strings.Repeat("excluded-secret", 1000)}, {ID: small, Content: "Capacity:20 people."}}
	o.Store = &groundingRecallStore{operatorFixtureStore: store, rows: rows}
	tool := Tool{Version: 2, Name: "recall_bounded", Description: "Read bounded source", Builtin: "recall_bounded", Schema: objectSchema(map[string]Schema{"query": {Type: "string"}, "maxBytes": {Type: "integer"}}, "query", "maxBytes")}
	b := Blueprint{Version: 2, Name: "Evidence recall", Entry: "read", Inputs: map[string]Declaration{"task": {Type: "string"}}, Outputs: map[string]Declaration{"result": {Type: "object"}}, Nodes: []DraftNode{{Symbol: "reader", Type: "process-tool", Name: "reader", Body: tool}, {Symbol: "read", Type: "process-step", Name: "read", Body: Step{Version: 2, Key: "read", Kind: "action", Input: map[string]any{"query": "capacity", "maxBytes": 512}, Exports: map[string]any{"result": observed("")}}}, {Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"result": carried("result")}}}}, Edges: []DraftEdge{{From: "reader", To: "read", Role: "tool"}, {From: "read", To: "done", Default: true}}}
	pub, err := Import(context.Background(), &taskPublisher{operator: o, allocated: map[int64]bool{}}, b)
	if err != nil {
		t.Fatal(err)
	}
	pin := Member{ID: pub.ProcessID, SHA256: Hash(store.nodes[pub.ProcessID].Content)}
	g := &groundExecution{evidence: groundEvidence{Process: pin, Execution: 1, Complete: true, Observations: []groundObservation{}}}
	scope := &taskScope{operator: o, pin: pin, depth: 1, budget: &TaskUsage{}, grounding: g}
	child := *o.Engine
	child.Graph = operatorGraph{operator: o}
	child.scope = scope
	response := child.Run(context.Background(), Request{ProcessID: pin.ID, Arguments: map[string]any{"task": "Recall capacity"}})
	if response.Status != "completed" || len(g.evidence.Observations) != 1 {
		t.Fatal("native recall evidence missing", response)
	}
	observation := g.evidence.Observations[0].Observation
	result, _ := json.Marshal(response.Output["result"])
	if string(observation) != string(result) || strings.Contains(string(observation), "excluded-secret") || !strings.Contains(string(observation), "Capacity:20 people.") || !strings.Contains(string(observation), `"excludedForBytes":1`) {
		t.Fatal("recall evidence changed admission", string(observation), string(result))
	}
	before := hashJSON(g.evidence)
	_ = child.toolV2(context.Background(), Tool{Version: 2, Name: "select", Builtin: "select", Schema: unrestrictedObject()}, map[string]any{"ok": true, "value": "Fabricated capacity500"}, &transportRuntime{}, nil, nil)
	_ = child.toolV2(context.Background(), Tool{Version: 2, Name: "read_node", Builtin: "read_node"}, map[string]any{"id": 999999}, &transportRuntime{}, nil, nil)
	if hashJSON(g.evidence) != before {
		t.Fatal("select or tool error forged evidence")
	}
}

func runGroundedCodeTool(t *testing.T, b Blueprint, model completion.Model) (Response, *groundExecution, Publication) {
	t.Helper()
	o, store, _ := groundingFixture(t, nil)
	b.Inputs = map[string]Declaration{"task": {Type: "string"}}
	pub, err := Import(context.Background(), &taskPublisher{operator: o, allocated: map[int64]bool{}}, b)
	if err != nil {
		t.Fatal(err)
	}
	pin := Member{ID: pub.ProcessID, SHA256: Hash(store.nodes[pub.ProcessID].Content)}
	g := &groundExecution{evidence: groundEvidence{Process: pin, Execution: 1, Complete: true, Observations: []groundObservation{}}}
	child := *o.Engine
	child.Python = sandboxPython(t)
	child.Model = model
	child.Graph = operatorGraph{operator: o}
	child.scope = &taskScope{operator: o, pin: pin, depth: 1, budget: &TaskUsage{}, grounding: g}
	return child.Run(context.Background(), Request{ProcessID: pin.ID, Arguments: map[string]any{"task": "Sort"}}), g, pub
}

func TestGroundingCapturesCodeTool(t *testing.T) {
	response, g, _ := runGroundedCodeTool(t, codeToolActionBlueprint(uniqueSortSource, sortInput()), nil)
	if observationOf(t, response)["ok"] != true || len(g.evidence.Observations) != 1 {
		t.Fatal("successful code tool not captured", response, g.evidence)
	}
	row := g.evidence.Observations[0]
	if row.CodeHash != Hash(uniqueSortSource) || row.Builtin != "" || row.ToolHash == "" || !strings.Contains(string(row.Observation), `"value":["a","aa","bb"]`) || g.err != nil {
		t.Fatal("code tool row mismatch", row)
	}
	ledger, _ := json.Marshal(g.evidence)
	if !strings.Contains(string(ledger), `"codeHash":"`+Hash(uniqueSortSource)+`"`) {
		t.Fatal("ledger bytes lack the code hash", string(ledger))
	}
}

func TestGroundingIgnoresFailedCodeTool(t *testing.T) {
	response, g, _ := runGroundedCodeTool(t, codeToolActionBlueprint("def run(args):\n raise ValueError('boom')", sortInput()), nil)
	if observationOf(t, response)["ok"] != false || len(g.evidence.Observations) != 0 || g.err != nil {
		t.Fatal("failed code tool was recorded", response, g.evidence)
	}
}

func TestGroundingCodeToolOverBoundFailsClosed(t *testing.T) {
	response, g, _ := runGroundedCodeTool(t, codeToolActionBlueprint("def run(args):\n return 'x'*5000", sortInput()), nil)
	if len(response.Trace) == 0 || response.Trace[0].Script[0].Outcome != "completed" || response.Trace[0].Outcome != "tool_error" || response.Status != "failed" || g.err == nil || g.err.Code != "evidence_bound" || len(g.evidence.Observations) != 0 {
		t.Fatal("oversize code result was not refused", response, g.err)
	}
}

func TestGroundingCapturesSelectedCodeTool(t *testing.T) {
	model := completionModel(func(context.Context, completion.Request) (completion.Result, error) {
		return completion.Result{Calls: []completion.Call{{ID: "call", Name: "unique_sort", Arguments: json.RawMessage(`{"items":["bb","a","bb","aa"]}`)}}}, nil
	})
	response, g, pub := runGroundedCodeTool(t, codeToolSelectedBlueprint(uniqueSortSource), model)
	if observationOf(t, response)["ok"] != true || len(g.evidence.Observations) != 1 {
		t.Fatal("selected code tool not captured", response, g.evidence)
	}
	row := g.evidence.Observations[0]
	if row.ToolID != pub.Members["sorter"] || row.StepID != pub.Members["run"] || row.CodeHash != Hash(uniqueSortSource) || g.err != nil {
		t.Fatal("selected row names the wrong tool", row, pub.Members)
	}
}
