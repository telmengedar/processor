package process

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

const (
	recordBound       = 16 << 10
	receiptTextBound  = 512
	receiptWriteBound = 5 * 15 * time.Second
)

type taskFailure struct {
	Stage   string    `json:"stage"`
	Code    string    `json:"code"`
	Message string    `json:"message"`
	Step    string    `json:"step,omitempty"`
	Process *Identity `json:"process,omitempty"`
	cause   *Error
	refusal string
}

type taskCodeTool struct {
	Hash    string `json:"hash"`
	Sandbox string `json:"sandbox"`
	Outcome string `json:"outcome"`
}

type childExecution struct {
	cap       Capability
	generated bool
	tools     []taskCodeTool
}

func (s *taskScope) stopCause(ctx context.Context) *Error {
	if ctx.Err() == nil {
		return nil
	}
	code := "process_cancelled"
	if s.caller != nil {
		s.caller.mu.Lock()
		code = s.caller.contextCodeLocked()
		s.caller.mu.Unlock()
	}
	return failure(code, "process deadline or cancellation reached")
}

func (s *taskScope) fail(attempt taskFailure, err *Error) {
	attempt.Code, attempt.Message, attempt.cause = err.Code, err.Message, err
	s.failures = append(s.failures, attempt)
}

func (s *taskScope) failOperation(ctx context.Context, err *Error) {
	cause := s.attempt.cause
	if unexplained := cmp.Or(s.controlError, err); cause == nil && unexplained != nil {
		cause = cmp.Or(s.stopCause(ctx), unexplained)
	}
	if s.attempt.Stage != "" && cause != nil {
		s.fail(s.attempt, cause)
		if s.attempt.Stage != "generation" {
			reason := s.failures[len(s.failures)-1]
			reason.Process = nil
			reason.Code = cmp.Or(reason.refusal, reason.Code)
			if len(reason.Step) > 512 {
				reason.Step = ""
			}
			s.lastFailure, _ = jsonValue(reason).(map[string]any)
		}
	}
}

func (s *taskScope) failControl(ctx context.Context, response Response) {
	stopped := s.stopCause(ctx)
	recorded := slices.ContainsFunc(s.failures, func(f taskFailure) bool {
		if stopped != nil {
			return f.Code == stopped.Code
		}
		return f.cause == response.Error
	})
	if !recorded {
		s.fail(taskFailure{Stage: "control", Step: failingStep(response)}, cmp.Or(stopped, response.Error))
	}
}

func failingStep(response Response) string {
	if n := len(response.Trace); n > 0 && response.Error != nil && response.Trace[n-1].Error == response.Error {
		return response.Trace[n-1].Key
	}
	return ""
}

func codeTools(trace []Trace) []taskCodeTool {
	var tools []taskCodeTool
	for _, visit := range trace {
		for _, phase := range visit.Script {
			if phase.Phase == "tool" {
				tools = append(tools, taskCodeTool{Hash: phase.Hash, Sandbox: phase.Sandbox, Outcome: phase.Outcome})
			}
		}
	}
	return tools
}

func receiptContext(ctx context.Context, caller *callerTask) (context.Context, context.CancelFunc) {
	if caller == nil {
		return ctx, func() {}
	}
	return context.WithTimeout(context.WithoutCancel(ctx), receiptWriteBound)
}

func (o *Operator) writeReceipt(ctx context.Context, receipt taskReceipt, descriptor int64) (int64, error) {
	receipt.fit()
	return o.writeRecord(ctx, "task-run", "Task run "+receipt.RunID, o.Profile.ControlRoot, receipt, []int64{descriptor})
}

func (r *taskReceipt) fit() {
	for limit := receiptTextBound; ; limit /= 2 {
		if body, _ := json.Marshal(r); len(body) <= recordBound || limit == 0 {
			return
		}
		for i := range r.Failures {
			r.Failures[i].Message = shortened(r.Failures[i].Message, limit)
			r.Failures[i].Step = shortened(r.Failures[i].Step, limit)
		}
	}
}

func shortened(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "")
}
