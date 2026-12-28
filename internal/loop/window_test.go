package loop

import (
	"context"
	"errors"
	"testing"
)

func TestRun_ResearchCallFails_KeepsTheCauseMatchable(t *testing.T) {
	t.Parallel()

	cause := errors.New("refused")
	turn := NewTurn(graphYieldingNewRowsToEveryRecall(), &fakeModel{err: cause}, nil, fixedSystem("system"), "test-model", testLogger())

	_, _, err := turn.Run(context.Background(), "hello", 42)
	if !errors.Is(err, ErrModelUnavailable) || !errors.Is(err, cause) {
		t.Fatalf("err = %v", err)
	}
}

func TestAnswer_NoteDecisionCallFails_KeepsTheCauseMatchable(t *testing.T) {
	t.Parallel()

	cause := errors.New("refused")
	turn := NewTurn(noteGraph(), &fakeModel{err: cause}, nil, fixedSystem("system"), "test", testLogger())
	turn.Notes = &fakeNotes{}
	opts := RunOptions{Input: "hello", Subject: noteSubject, Settings: DefaultSettings(), View: decisionView()}

	_, _, err := turn.Answer(context.Background(), opts)
	if !errors.Is(err, ErrModelUnavailable) || !errors.Is(err, cause) {
		t.Fatalf("err = %v", err)
	}
}
