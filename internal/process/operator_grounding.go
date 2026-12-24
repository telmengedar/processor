package process

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

type groundObservation struct {
	Process         Member          `json:"process"`
	StepID          int64           `json:"stepId"`
	Visit           int             `json:"visit"`
	ToolID          int64           `json:"toolId"`
	Builtin         string          `json:"builtin"`
	CodeHash        string          `json:"codeHash,omitempty"`
	ToolHash        string          `json:"toolHash"`
	ArgumentsHash   string          `json:"argumentsHash"`
	ObservationHash string          `json:"observationHash"`
	Observation     json.RawMessage `json:"observation"`
}
type groundEvidence struct {
	Process      Member              `json:"process"`
	Execution    int                 `json:"execution"`
	Complete     bool                `json:"complete"`
	Observations []groundObservation `json:"observations"`
}
type groundExecution struct {
	verdict      *groundingRecord
	cap          Capability
	evidence     groundEvidence
	answerHash   string
	evidenceHash string
	contextHash  string
	inputHash    string
	verifier     Member
	dispatched   bool
	accepted     bool
	grounded     bool
	rejected     bool
	reason       string
	err          *Error
	step         string
}

func groundingSchema() Schema {
	return objectSchema(map[string]Schema{"accepted": {Type: "boolean"}, "grounded": {Type: "boolean"}, "explanation": {Type: "string"}}, "accepted", "grounded", "explanation")
}
func (o *Operator) validateGrounding(s *Snapshot) error {
	var assess, dispatch Step
	var ai, di int64
	for id, step := range s.Steps {
		if step.Key == "assess" {
			assess = step
			ai = id
		}
		if step.Key == "assessment_dispatch" {
			dispatch = step
			di = id
		}
	}
	input := map[string]any{"task": argument("task"), "parameters": argument("parameters"), "clarifications": argument("clarifications"), "answer": carried("answer"), "evidence": carried("evidence")}
	if ai == 0 || di == 0 || assess.Kind != "judgement" || len(assess.Tools) != 1 || len(assess.Context) != 0 || hashJSON(assess.Input) != hashJSON(input) || dispatch.Kind != "action" || s.Tools[dispatch.Tool].Builtin != "execute_selected_tool" {
		return failure("invalid_operator_config", "grounding assessor role is not admitted")
	}
	if hashJSON(dispatch.Input) != hashJSON(map[string]any{"selection": carried("selection"), "capability": carried("capability")}) || len(s.Edges[ai]) != 1 || s.Edges[ai][0].Target != di {
		return failure("invalid_operator_config", "grounding assessor dispatch path is not admitted")
	}
	tool := s.Tools[assess.Tools[0]]
	if tool.Builtin != "select" || tool.Name != "assessment_submission" || hashJSON(tool.Schema) != hashJSON(groundingSchema()) {
		return failure("invalid_operator_config", "grounding verdict schema is not admitted")
	}
	return nil
}
func (s *taskScope) groundingFailure(code string) *Error {
	err := failure(code, "Answer verification was not confirmed.")
	s.controlError = err
	if s.grounding != nil {
		s.grounding.err = err
	}
	return err
}
func (s *taskScope) captureGrounding(tool Tool, args map[string]any, value any, r *transportRuntime) *Error {
	if s == nil || s.grounding == nil || s.depth != 1 || !s.operator.grounded || (tool.Builtin != "read_node" && tool.Builtin != "recall_bounded" && tool.Builtin != "outbound_record" && tool.source == "") {
		return nil
	}
	g := s.grounding
	if g.err != nil {
		return g.err
	}
	if r != nil && s.snapshot != nil {
		g.step = s.snapshot.Steps[r.step].Key
	}
	result, ok := value.(map[string]any)
	if !ok || result["ok"] != true {
		return nil
	}
	if r == nil || s.snapshot == nil || s.pin != g.evidence.Process {
		return s.groundingFailure("verification_unavailable")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return s.groundingFailure("verification_unavailable")
	}
	var toolID int64
	if r.selected != nil {
		toolID = r.selected.ToolID
	} else {
		toolID = s.snapshot.Steps[r.step].Tool
	}
	actual, exists := s.snapshot.Tools[toolID]
	if !exists || hashJSON(actual) != hashJSON(tool) {
		return s.groundingFailure("verification_unavailable")
	}
	row := groundObservation{Process: s.pin, StepID: r.step, Visit: r.visit, ToolID: toolID, Builtin: tool.Builtin, CodeHash: codeHash(tool), ToolHash: s.snapshot.Hashes[toolID], ArgumentsHash: hashJSON(args), ObservationHash: Hash(string(raw)), Observation: raw}
	next := g.evidence
	next.Observations = append(append([]groundObservation{}, next.Observations...), row)
	body, err := json.Marshal(next)
	if err != nil || len(body) > 4096 {
		g.evidence.Complete = false
		g.evidence.Observations = nil
		return s.groundingFailure("evidence_bound")
	}
	g.evidence = next
	return nil
}
func codeHash(tool Tool) string {
	if tool.source == "" {
		return ""
	}
	return Hash(tool.source)
}
func (s *taskScope) groundingInput(answer string) map[string]any {
	args := s.arguments()
	return map[string]any{"task": args["task"], "parameters": args["parameters"], "clarifications": args["clarifications"], "answer": answer, "evidence": s.grounding.evidence}
}
func (s *taskScope) groundingInputCheck(step int64, input any) error {
	if !s.operator.grounded || s.depth != 0 || s.snapshot.Steps[step].Key != "assess" {
		return nil
	}
	g := s.grounding
	if g == nil || g.err != nil || !g.evidence.Complete || g.evidence.Process != (Member{ID: g.cap.Process.ID, SHA256: g.cap.Process.Hash}) || s.current.DescriptorID != g.cap.DescriptorID || s.current.DescriptorHash != g.cap.DescriptorHash || s.current.Process != g.cap.Process || g.evidence.Execution != s.budget.Executions || hashJSON(g.evidence) != g.evidenceHash || hashJSON(jsonValue(input)) != g.inputHash || hashJSON(s.arguments()) != g.contextHash {
		return s.groundingFailure("verification_unavailable")
	}
	return nil
}
func (s *taskScope) groundingSelection(step int64, input any, call *selectedCall) error {
	if !s.operator.grounded || s.depth != 0 || s.snapshot.Steps[step].Key != "assess" {
		return nil
	}
	if err := s.groundingInputCheck(step, input); err != nil {
		return err
	}
	if call == nil || s.snapshot.Tools[call.ToolID].Name != "assessment_submission" {
		return s.groundingFailure("verification_unavailable")
	}
	call.grounding = s.grounding
	return nil
}
func (s *taskScope) groundingDispatch(ctx context.Context, tool Tool, args map[string]any, r *transportRuntime) (any, bool) {
	if s.depth != 0 || tool.Name != "assessment_submission" {
		return nil, false
	}
	g := s.grounding
	valid := ctx.Err() == nil && g != nil && g.err == nil && g.evidence.Execution == s.budget.Executions && g.cap.DescriptorID == s.current.DescriptorID && g.cap.DescriptorHash == s.current.DescriptorHash && g.cap.Process == s.current.Process && hashJSON(g.evidence) == g.evidenceHash && r != nil && r.selected != nil && r.selected.grounding == g && !g.dispatched && s.snapshot.ID == s.operator.Profile.Operator.ID && s.snapshot.Hash == s.operator.Profile.Operator.SHA256 && s.snapshot.Steps[r.step].Key == "assessment_dispatch" && s.snapshot.Steps[r.selected.StepID].Key == "assess" && hashJSON(s.arguments()) == g.contextHash
	accepted, a := args["accepted"].(bool)
	grounded, b := args["grounded"].(bool)
	reason, c := args["explanation"].(string)
	if !valid || len(args) != 3 || !a || !b || !c || !utf8.ValidString(reason) || strings.TrimSpace(reason) == "" || len(reason) > 512 || accepted && !grounded {
		return map[string]any{"ok": false, "error": s.groundingFailure("verification_unavailable")}, true
	}
	g.dispatched = true
	g.accepted = accepted
	g.grounded = grounded
	g.reason = reason
	g.verifier = s.operator.Profile.Operator
	if !accepted {
		if err := s.commitGroundingRejection(ctx); err != nil {
			return map[string]any{"ok": false, "error": err}, true
		}
	}
	g.verdict = s.currentGroundingRecord()
	g.evidence.Observations = nil
	explanation := "The answer satisfies the supplied evidence and request."
	if !accepted {
		explanation = "The answer did not satisfy the evidence and request."
	}
	return map[string]any{"accepted": accepted, "grounded": grounded, "explanation": explanation}, true
}
func (s *taskScope) groundingAccepted(answer string) bool {
	g := s.grounding
	return g != nil && g.verdict != nil && hashJSON(g.verdict) == hashJSON(s.currentGroundingRecord()) && g.evidence.Process == (Member{ID: g.cap.Process.ID, SHA256: g.cap.Process.Hash}) && g.err == nil && g.dispatched && g.accepted && g.grounded && !g.rejected && g.verifier == s.operator.Profile.Operator && hashJSON(s.arguments()) == g.contextHash && Hash(answer) == g.answerHash && s.current.DescriptorID == g.cap.DescriptorID && s.current.DescriptorHash == g.cap.DescriptorHash && s.current.Process == g.cap.Process && g.evidence.Execution == s.budget.Executions && g.evidenceHash != ""
}

func (s *taskScope) commitGroundingRejection(ctx context.Context) *Error {
	g := s.grounding
	if ctx.Err() != nil {
		return s.groundingFailure("verification_unavailable")
	}
	evidence, err := s.operator.recordRejection(ctx, s.current, g.reason, 0)
	if err != nil {
		s.repair = map[string]any{"repairIds": knownGroundingIDs(evidence), "rejection": evidence, "phase": "negative_feedback"}
		return s.groundingFailure("registry_unavailable")
	}
	g.rejected = true
	if err = s.operator.changeStatus(ctx, s.current.DescriptorID, "failed"); err != nil {
		s.repair = map[string]any{"repairIds": knownGroundingIDs(evidence), "rejection": evidence, "phase": "negative_status"}
		return s.groundingFailure("registry_unavailable")
	}
	code := "assessment_rejected"
	if !g.grounded {
		code = "grounding_rejected"
	}
	s.lastFailure = map[string]any{"code": code, "reason": g.reason, "processHash": s.current.Process.Hash}
	return nil
}

type groundingRecord struct {
	Process        Identity `json:"process"`
	DescriptorID   int64    `json:"descriptorId"`
	DescriptorHash string   `json:"descriptorHash"`
	Execution      int      `json:"execution"`
	AnswerHash     string   `json:"answerHash"`
	EvidenceHash   string   `json:"evidenceHash"`
	ContextHash    string   `json:"contextHash"`
	Verifier       Member   `json:"verifier"`
	Accepted       bool     `json:"accepted"`
	Grounded       bool     `json:"grounded"`
}

func (s *taskScope) currentGroundingRecord() *groundingRecord {
	g := s.grounding
	if g == nil || !g.dispatched || g.err != nil {
		return nil
	}
	return &groundingRecord{Process: g.cap.Process, DescriptorID: g.cap.DescriptorID, DescriptorHash: g.cap.DescriptorHash, Execution: g.evidence.Execution, AnswerHash: g.answerHash, EvidenceHash: g.evidenceHash, ContextHash: g.contextHash, Verifier: g.verifier, Accepted: g.accepted, Grounded: g.grounded}
}

func knownGroundingIDs(member Member) []int64 {
	if member.ID > 0 {
		return []int64{member.ID}
	}
	return []int64{}
}

func (s *taskScope) groundingRecord() *groundingRecord {
	g := s.grounding
	if g == nil || g.err != nil || g.verdict == nil {
		return nil
	}
	record := *g.verdict
	return &record
}
