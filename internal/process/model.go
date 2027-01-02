package process

import (
	"context"
	"errors"
	"sort"

	"github.com/telmengedar/processor/internal/completion"
)

func modelFailure(code, message string, err error) *Error {
	var answered *completion.StatusError
	if !errors.As(err, &answered) {
		return failure(code, message)
	}
	failed := failure(code, message+": "+answered.Error())
	failed.modelStatus = answered.Status
	return failed
}

func effectiveModel(model completion.Model, step Step, request Request) (string, string) {
	if step.Model != "" {
		return string(step.Model), "step"
	}
	if request.Model != nil {
		return *request.Model, "run"
	}
	if identified, ok := model.(interface{ ModelID() string }); ok {
		return identified.ModelID(), "configured"
	}
	return "", "configured"
}

func (e *Engine) selectModels(ctx context.Context, s *Snapshot, request Request) (map[string]completion.Model, error) {
	selected := map[string]completion.Model{}
	ids := make([]int64, 0, len(s.Steps))
	for id := range s.Steps {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		step := s.Steps[id]
		if step.Kind != "judgement" {
			continue
		}
		name, source := effectiveModel(e.Model, step, request)
		if source == "configured" || selected[name] != nil {
			continue
		}
		selector, ok := e.Model.(interface {
			SelectModel(context.Context, string) (completion.Model, error)
		})
		if !ok {
			return nil, failure("invalid_model", "configured adapter does not support native model selection")
		}
		model, err := selector.SelectModel(ctx, name)
		if err != nil {
			if ctx.Err() != nil {
				return nil, failure("process_cancelled", "process deadline or cancellation reached")
			}
			if errors.Is(err, completion.ErrInvalidModel) {
				return nil, modelFailure("invalid_model", "selected model is unavailable or unsupported", err)
			}
			return nil, modelFailure("model_unavailable", "model selection preflight failed", err)
		}
		selected[name] = model
	}
	return selected, nil
}
