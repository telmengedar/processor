package process

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"slices"
)

const windowClosed = "the time window closed"

type toolSubmission struct {
	Outcome  string     `json:"outcome"`
	Reason   string     `json:"reason,omitempty"`
	Contract *Tool      `json:"contract,omitempty"`
	Cases    []toolCase `json:"cases,omitempty"`
	Source   string     `json:"code,omitempty"`
}

type toolCase struct {
	Arguments map[string]any  `json:"arguments"`
	Expected  json.RawMessage `json:"expected,omitempty"`
}

func closing(ctx context.Context, cause string) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return windowClosed
	}
	return cause
}

func sameJSON(a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		return ok && maps.EqualFunc(x, y, sameJSON)
	case []any:
		y, ok := b.([]any)
		return ok && slices.EqualFunc(x, y, sameJSON)
	case json.Number:
		y, ok := b.(json.Number)
		return ok && sameNumber(x, y)
	}
	return a == b
}

func sameNumber(a, b json.Number) bool {
	if a == b {
		return true
	}
	x, xok := new(big.Rat).SetString(a.String())
	y, yok := new(big.Rat).SetString(b.String())
	return xok && yok && x.Cmp(y) == 0
}

func (o *Operator) qualify(ctx context.Context, submission toolSubmission, returned json.RawMessage) toolAttempt {
	refused := func(reason string, index ...int) toolAttempt {
		attempt := toolAttempt{Outcome: "failed", Reason: reason, Submission: returned}
		if len(index) > 0 {
			attempt.Case = &index[0]
		}
		return attempt
	}
	contract := submission.Contract
	if contract == nil || !o.listable(*contract) {
		return refused("contract is not listable or names a catalogue tool")
	}
	registry, err := o.readToolRegistry(ctx)
	if err != nil {
		return refused(closing(ctx, asError(err, "registry_unavailable").Code))
	}
	if registry.carries(contract.Name) {
		return refused("tool name is already registered")
	}
	if !validSource(submission.Source) {
		return refused("source is invalid")
	}
	for i, c := range submission.Cases {
		if contract.Schema.validate(jsonValue(c.Arguments)) != nil {
			return refused("case arguments do not satisfy the contract", i)
		}
		if c.Expected == nil {
			return refused("case states no expected result", i)
		}
	}
	differs := func(c toolCase) bool {
		return !sameJSON(jsonValue(c.Expected), jsonValue(submission.Cases[0].Expected))
	}
	if !slices.ContainsFunc(submission.Cases, differs) {
		return refused("fewer than two different expected results")
	}
	qualified := toolAttempt{Outcome: "qualified", Submission: returned, registration: ToolRegistration{Tool: *contract, Source: submission.Source}}
	if !qualified.fits() {
		return refused("submission exceeds the record bound")
	}
	for i, c := range submission.Cases {
		reply, err := o.Engine.Python.script(ctx, submission.Source, "tool", c.Arguments)
		if err != nil {
			return refused(closing(ctx, asError(err, "script_failed").Code), i)
		}
		if !sameJSON(jsonValue(c.Expected), jsonValue(reply.Value)) {
			return refused("result differs from the expected result", i)
		}
	}
	return qualified
}
