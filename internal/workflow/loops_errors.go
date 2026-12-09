package workflow

import (
	"errors"
	"fmt"
)

// ErrLoopNotFound reports that the requested node does not exist or is not a loop.
var ErrLoopNotFound = errors.New("loop not found")

// ErrNameTaken reports that another loop already carries the requested name.
var ErrNameTaken = errors.New("loop name taken")

// ErrOperatorManaged reports that the revision belongs to the task operator and may not join a loop.
var ErrOperatorManaged = errors.New("operator managed revision")

// RevisionConflict reports that a write was based on a revision that is no longer the loop's current one.
type RevisionConflict struct{ Current int64 }

func (e *RevisionConflict) Error() string {
	return fmt.Sprintf("the loop's current revision is %d", e.Current)
}

// PublicationFailure reports a publication that stopped before it was acknowledged, with the node ids it left behind; the loop's pointer has not moved unless the final write landed and its answer was lost.
type PublicationFailure struct {
	Unverified bool
	NoFreeName bool
	Allocated  []int64
}

func (e *PublicationFailure) Error() string {
	if e.NoFreeName {
		return "no free revision name was found"
	}
	if e.Unverified {
		return "the published revision did not load"
	}
	return "the publication stopped before it was complete"
}

// RevisionInLoop reports an adoption of a revision that another loop's history already lists.
type RevisionInLoop struct{ Loop int64 }

func (e *RevisionInLoop) Error() string {
	return fmt.Sprintf("the revision is already a member of loop %d", e.Loop)
}

// Invalid reports a Blueprint that validation refused.
type Invalid struct{ Validation Validation }

func (e *Invalid) Error() string { return "the blueprint is not valid" }

// UnknownSymbol reports a layout position for a symbol the revision does not have.
type UnknownSymbol struct{ Symbol string }

func (e *UnknownSymbol) Error() string {
	return fmt.Sprintf("the revision has no member with symbol %q", e.Symbol)
}

// Rejected reports a well-formed request the loop cannot honour.
type Rejected struct{ Message string }

func (e *Rejected) Error() string { return e.Message }
