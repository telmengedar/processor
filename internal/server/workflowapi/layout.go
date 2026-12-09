package workflowapi

import (
	"errors"
	"net/http"

	"github.com/telmengedar/processor/internal/server/workflowapi/wire"
	"github.com/telmengedar/processor/internal/workflow"
)

func (a *api) layout(r *http.Request) wire.Reply {
	id, ok := loopID(r)
	if !ok {
		return wire.Fail(http.StatusBadRequest, wire.InvalidRequest, "process id must be a positive integer")
	}
	if a.loops == nil {
		return loopsUnavailable()
	}
	var request workflow.Layout
	if !decodeBody(r, &request) || request.Positions == nil {
		return badBody("positions keyed by symbol, empty to clear the layout")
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
