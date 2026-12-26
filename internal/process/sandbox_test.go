package process

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func unavailablePython(t *testing.T) Python {
	t.Helper()
	return Python{scriptExecutable: filepath.Join(t.TempDir(), "missing-python"), scriptLibraries: []string{}}
}

func TestCheck_RuntimeMissing_ReturnsTheRefusalNamingIt(t *testing.T) {
	t.Parallel()
	p := unavailablePython(t)
	err := p.Check(context.Background())
	var refusal *Error
	if !errors.As(err, &refusal) || refusal.Code != "script_sandbox_unavailable" || refusal.Message != "Python steps cannot run on this host: the Python runtime is not installed" {
		t.Fatalf("%v", err)
	}
}

func TestCheck_ContextEnded_RefusesNothing(t *testing.T) {
	t.Parallel()
	p := unavailablePython(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.Admit(terminalWorkflow("pass")); err != nil {
		t.Fatal(err)
	}
}

func TestAdmit_AfterAFailedCheck_RefusesEveryKindOfPythonMemberOnly(t *testing.T) {
	t.Parallel()
	p := unavailablePython(t)
	withToolCode := Blueprint{Nodes: []DraftNode{{Symbol: "source", Type: "process-tool-code"}}}
	for _, b := range []Blueprint{terminalWorkflow("pass"), withToolCode} {
		if err := p.Admit(b); err != nil {
			t.Fatalf("refused before the check: %v", err)
		}
	}
	if err := p.Check(context.Background()); err == nil {
		t.Fatal("the missing runtime passed the check")
	}
	for _, b := range []Blueprint{terminalWorkflow("pass"), withToolCode} {
		if err := p.Admit(b); err == nil || asError(err, "").Code != "script_sandbox_unavailable" {
			t.Fatalf("%v", err)
		}
	}
	if err := p.Admit(Blueprint{Nodes: []DraftNode{{Symbol: "step", Type: "process-step"}, {Symbol: "tool", Type: "process-tool"}}}); err != nil {
		t.Fatal(err)
	}
}
