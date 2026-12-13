package main

import (
	"context"
	"github.com/telmengedar/processor/internal/completion"
)

type fixtureCompletion struct{}

func (fixtureCompletion) Complete(ctx context.Context, _ completion.Request) (completion.Result, error) {
	if err := ctx.Err(); err != nil {
		return completion.Result{}, err
	}
	return completion.Result{Text: "Synthetic fixture reply", FinishReason: "stop"}, nil
}
