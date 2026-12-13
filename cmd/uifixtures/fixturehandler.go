package main

import (
	"context"
	"github.com/telmengedar/processor/internal/workflow"
	"net/http"
)

type fixtureHandler struct {
	http.Handler
	runs *workflow.Runs
}

func (h *fixtureHandler) close() {
	if h.runs != nil {
		ctx, cancel := context.WithTimeout(context.Background(), shutdownBound)
		defer cancel()
		h.runs.Close(ctx)
	}
}
