package workflowapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/workflowapi/wire"
	"github.com/telmengedar/processor/internal/workflow"
)

func loopsUnavailable() wire.Reply {
	return wire.Fail(http.StatusServiceUnavailable, wire.LoopsUnavailable, "loops need a configured workflow root")
}

func loopFailure(err error) wire.Reply {
	var conflict *workflow.RevisionConflict
	var incomplete *workflow.PublicationFailure
	var invalid *workflow.Invalid
	var rejected *workflow.Rejected
	var owned *workflow.RevisionInLoop
	var refusal *process.Error
	switch {
	case errors.Is(err, workflow.ErrLoopNotFound):
		return wire.Fail(http.StatusNotFound, wire.NotFound, "the loop was not found")
	case errors.Is(err, workflow.ErrNotFound):
		return wire.Fail(http.StatusNotFound, wire.NotFound, "the process was not found")
	case errors.Is(err, workflow.ErrNameTaken):
		return wire.Fail(http.StatusConflict, wire.LoopNameTaken, "another loop carries this name")
	case errors.Is(err, workflow.ErrOperatorManaged):
		return wire.Fail(http.StatusConflict, wire.OperatorManaged, "the revision belongs to the task operator")
	case errors.As(err, &refusal) && refusal.Code == process.SandboxUnavailable:
		return wire.Fail(http.StatusUnprocessableEntity, wire.SandboxUnavailable, refusal.Message)
	case errors.As(err, &owned):
		return wire.FailWith(http.StatusConflict, wire.RevisionInLoop, err.Error(), wire.Details{Loop: owned.Loop})
	case errors.As(err, &conflict):
		return wire.FailWith(http.StatusConflict, wire.RevisionConflict, err.Error(), wire.Details{Current: conflict.Current})
	case errors.As(err, &incomplete) && incomplete.Unverified:
		return wire.FailWith(http.StatusBadGateway, wire.PublicationUnverified, err.Error(), wire.Details{Allocated: incomplete.Allocated})
	case errors.As(err, &incomplete):
		return wire.FailWith(http.StatusBadGateway, wire.PublicationIncomplete, err.Error(), wire.Details{Allocated: incomplete.Allocated})
	case errors.As(err, &invalid):
		return wire.OK(http.StatusUnprocessableEntity, invalid.Validation)
	case errors.As(err, &rejected):
		return wire.Fail(http.StatusUnprocessableEntity, wire.InvalidRequest, rejected.Message)
	default:
		return wire.Fail(http.StatusBadGateway, wire.GraphUnavailable, workflow.ErrGraphUnavailable.Error())
	}
}

func loopID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func badLoopID() wire.Reply {
	return wire.Fail(http.StatusBadRequest, wire.InvalidRequest, "loop id must be a positive integer")
}

func badBody(expected string) wire.Reply {
	return wire.Fail(http.StatusBadRequest, wire.InvalidRequest, "expected "+expected)
}

func badBinding(binding *workflow.MemberBinding) bool {
	return binding != nil && (binding.Symbol == "" || binding.ID <= 0)
}

func expectedBinding() wire.Reply {
	return badBody("a binding with a symbol and a positive id, only beside a blueprint")
}

func (a *api) listLoops(r *http.Request) wire.Reply {
	if a.loops == nil {
		return loopsUnavailable()
	}
	values := r.URL.Query()
	count, countOK := intParam(values, "count", defaultProcessPage)
	cursor, cursorOK := intParam(values, "continue", 0)
	if !countOK || !cursorOK || count < 1 || count > maxProcessPage || cursor < 0 {
		return wire.Fail(http.StatusBadRequest, wire.InvalidRequest, "count must be 1 to 200 and continue a non-negative cursor")
	}
	list, err := a.loops.List(r.Context(), count, cursor)
	if err != nil {
		return loopFailure(err)
	}
	return wire.OK(http.StatusOK, list)
}

func (a *api) createLoop(r *http.Request) wire.Reply {
	if a.loops == nil {
		return loopsUnavailable()
	}
	var request workflow.NewLoop
	if !decodeBody(r, &request) || strings.TrimSpace(request.Name) == "" || (request.Blueprint == nil) == (request.Adopt == nil) || request.Adopt != nil && *request.Adopt <= 0 {
		return badBody("a name and exactly one of a blueprint or a process to adopt")
	}
	if badBinding(request.Binding) || request.Binding != nil && request.Adopt != nil {
		return expectedBinding()
	}
	created, err := a.loops.Create(r.Context(), request)
	if err != nil {
		return loopFailure(err)
	}
	return wire.OK(http.StatusCreated, created)
}

func (a *api) loop(r *http.Request) wire.Reply {
	id, ok := loopID(r)
	if !ok {
		return badLoopID()
	}
	if a.loops == nil {
		return loopsUnavailable()
	}
	view, err := a.loops.Get(r.Context(), id)
	if err != nil {
		return loopFailure(err)
	}
	return wire.OK(http.StatusOK, view)
}

func (a *api) patchLoop(r *http.Request) wire.Reply {
	id, ok := loopID(r)
	if !ok {
		return badLoopID()
	}
	if a.loops == nil {
		return loopsUnavailable()
	}
	var patch workflow.LoopPatch
	if !decodeBody(r, &patch) || patch.Name == nil && patch.Description == nil || patch.Name != nil && strings.TrimSpace(*patch.Name) == "" {
		return badBody("a non-empty name or a description")
	}
	view, err := a.loops.Patch(r.Context(), id, patch)
	if err != nil {
		return loopFailure(err)
	}
	return wire.OK(http.StatusOK, view)
}

func (a *api) publishRevision(r *http.Request) wire.Reply {
	id, ok := loopID(r)
	if !ok {
		return badLoopID()
	}
	if a.loops == nil {
		return loopsUnavailable()
	}
	var request workflow.NewRevision
	if !decodeBody(r, &request) || request.BaseRevision <= 0 {
		return badBody("a positive baseRevision and a blueprint")
	}
	if badBinding(request.Binding) {
		return expectedBinding()
	}
	published, err := a.loops.Publish(r.Context(), id, request)
	if err != nil {
		return loopFailure(err)
	}
	return wire.OK(http.StatusCreated, published)
}

func (a *api) setCurrent(r *http.Request) wire.Reply {
	id, ok := loopID(r)
	if !ok {
		return badLoopID()
	}
	if a.loops == nil {
		return loopsUnavailable()
	}
	var change workflow.CurrentChange
	if !decodeBody(r, &change) || change.RevisionID <= 0 || change.BaseRevision <= 0 {
		return badBody("a positive revisionId and baseRevision")
	}
	view, err := a.loops.SetCurrent(r.Context(), id, change)
	if err != nil {
		return loopFailure(err)
	}
	return wire.OK(http.StatusOK, view)
}
