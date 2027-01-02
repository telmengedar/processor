package process

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"
)

const (
	toolAttemptType   = "tool-attempt"
	generationReserve = 3 * time.Minute
	finishingVisits   = 2
	declineBound      = 2 << 10
)

type toolAttempt struct {
	Outcome      string          `json:"outcome"`
	Reason       string          `json:"reason,omitempty"`
	Case         *int            `json:"case,omitempty"`
	Step         string          `json:"step,omitempty"`
	ModelStatus  int             `json:"modelStatus,omitempty"`
	Violation    string          `json:"violation,omitempty"`
	Submission   json.RawMessage `json:"submission,omitempty"`
	RefusedDraft *toolAttempt    `json:"refusedDraft,omitempty"`
	registration ToolRegistration
}

func (a toolAttempt) fits() bool {
	body, err := json.Marshal(a)
	return err == nil && len(body) <= recordBound
}

func (s *taskScope) generateTool(ctx context.Context, gap int64, explanation string) {
	window := ctx
	if deadline, bounded := ctx.Deadline(); bounded {
		if time.Until(deadline) <= generationReserve {
			s.noteGeneration("less than 3 minutes remain before the task deadline")
			return
		}
		var cancel context.CancelFunc
		window, cancel = context.WithDeadline(ctx, deadline.Add(-generationReserve))
		defer cancel()
	}
	attempt := toolAttempt{Outcome: "skipped", Reason: "task budget does not cover the tool generator"}
	if s.affords(s.operator.toolGeneratorLimits) {
		attempt = s.authorTool(window, explanation)
	}
	if attempt.Outcome != "qualified" {
		if id, err := s.recordAttempt(ctx, attempt, gap, 0); err != nil {
			s.noteGeneration("the attempt record was not confirmed", id)
		}
		return
	}
	recordID := int64(0)
	receipt, err := s.operator.writeRegistration(window, attempt.registration, func(receipt ToolReceipt) (err error) {
		recordID, err = s.recordAttempt(ctx, attempt, gap, receipt.RegistrationID)
		return err
	})
	if err != nil {
		s.noteGeneration("the tool registration was not confirmed", receipt.CodeID, receipt.RegistrationID, recordID)
	}
}

func (s *taskScope) affords(limits Definition) bool {
	return s.budget.Runs < taskRunLimit &&
		s.budget.ModelCalls+orDefault(limits.MaxJudgements, DefaultMaxJudgements) <= taskModelLimit &&
		s.budget.Dispatches+orDefault(limits.MaxDispatches, DefaultMaxDispatches) <= taskDispatchLimit &&
		s.budget.Visits+orDefault(limits.MaxVisits, DefaultMaxVisits)+finishingVisits <= taskVisitLimit
}

func (s *taskScope) authorTool(ctx context.Context, explanation string) toolAttempt {
	o := s.operator
	registry, err := o.readToolRegistry(ctx)
	if err != nil {
		return toolAttempt{Outcome: "failed", Reason: closing(ctx, asError(err, "registry_unavailable").Code)}
	}
	gap := map[string]any{"explanation": explanation, "contracts": registry.offered(slices.Clone(o.Profile.Catalogue))}
	first := s.draftTool(ctx, gap)
	if first.Violation == "" || ctx.Err() != nil || !s.affords(o.toolGeneratorLimits) {
		return first
	}
	gap["refused"] = first.Violation
	second := s.draftTool(ctx, gap)
	second.RefusedDraft = &first
	return second
}

func (s *taskScope) draftTool(ctx context.Context, gap map[string]any) toolAttempt {
	o := s.operator
	arguments := maps.Clone(s.arguments())
	arguments["gap"] = gap
	child := *o.Engine
	child.Graph = operatorGraph{operator: o}
	child.Model = taskModel{Model: o.Engine.Model, profile: o.Profile}
	child.scope = &taskScope{pin: o.Profile.ToolGenerator, operator: o, budget: s.budget, depth: 1}
	response := child.Run(ctx, Request{ProcessID: o.Profile.ToolGenerator.ID, Arguments: arguments})
	if response.Status != "completed" {
		attempt := toolAttempt{Outcome: "failed", Reason: closing(ctx, response.Error.Code), Step: failingStep(response), ModelStatus: response.Error.modelStatus}
		if response.Error.violation != "" {
			attempt.Violation, attempt.Submission = response.Error.violation, asSent(response.Error.submitted)
		}
		return attempt
	}
	raw, _ := json.Marshal(response.Output["submission"])
	var submission toolSubmission
	if decode(string(raw), &submission) == nil {
		switch submission.Outcome {
		case "declined":
			return toolAttempt{Outcome: "declined", Reason: shortened(submission.Reason, declineBound)}
		case "tool":
			return o.qualify(ctx, submission, raw)
		}
	}
	return toolAttempt{Outcome: "failed", Reason: "invalid_submission", Submission: raw}
}

func asSent(arguments string) json.RawMessage {
	if json.Valid([]byte(arguments)) {
		return json.RawMessage(arguments)
	}
	text, _ := json.Marshal(arguments)
	return text
}

func (s *taskScope) recordAttempt(ctx context.Context, attempt toolAttempt, gap, registration int64) (int64, error) {
	if !attempt.fits() && attempt.RefusedDraft != nil {
		attempt.RefusedDraft.Submission = nil
	}
	if !attempt.fits() {
		attempt.Submission = nil
	}
	return s.operator.writeRecord(ctx, toolAttemptType, "Tool generation attempt", s.operator.Profile.ControlRoot, attempt, []int64{gap, registration})
}

func (s *taskScope) noteGeneration(reason string, ids ...int64) {
	note := map[string]any{"phase": "tool_generation", "reason": reason}
	if written := slices.DeleteFunc(ids, func(id int64) bool { return id <= 0 }); len(written) > 0 {
		note["repairIds"] = written
	}
	s.repair = note
}
