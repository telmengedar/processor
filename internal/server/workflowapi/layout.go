package workflowapi

import (
	"errors"
	"net/http"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/workflowapi/wire"
	"github.com/telmengedar/processor/internal/workflow"
)

type coordinates struct{ X, Y *float64 }

func (a *api) layout(r *http.Request) wire.Reply {
	id, ok := processID(r)
	if !ok {
		return wire.Fail(http.StatusBadRequest, wire.InvalidRequest, "process id must be a positive integer")
	}
	if a.loops == nil {
		return loopsUnavailable()
	}
	var body struct {
		Positions map[string]*coordinates `json:"positions"`
	}
	if !decodeBody(r, &body) || body.Positions == nil {
		return badBody("positions keyed by symbol, empty to clear the layout")
	}
	request := workflow.Layout{Positions: make(map[string]process.Position, len(body.Positions))}
	for symbol, at := range body.Positions {
		if at == nil || at.X == nil || at.Y == nil {
			return badBody("an x and a y for every position, and no entry for a symbol that stays unplaced")
		}
		request.Positions[symbol] = process.Position{X: *at.X, Y: *at.Y}
	}
	stored, err := a.loops.SetLayout(r.Context(), id, request)
	var unknown *workflow.UnknownSymbol
	var rejected *workflow.Rejected
	switch {
	case errors.Is(err, workflow.ErrOperatorManaged):
		return wire.Fail(http.StatusConflict, wire.OperatorManaged, "the revision belongs to the task operator")
	case errors.As(err, &unknown):
		return wire.Fail(http.StatusBadRequest, wire.InvalidRequest, unknown.Error())
	case errors.As(err, &rejected):
		return wire.Fail(http.StatusUnprocessableEntity, wire.InvalidRequest, rejected.Message)
	case err != nil:
		return failure(err)
	}
	return wire.OK(http.StatusOK, stored)
}
