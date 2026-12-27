package process

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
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

func TestAdmit_AfterAFailedCheck_RefusesEveryKindOfPythonMemberOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p := unavailablePython(t)
	withToolCode := Blueprint{Nodes: []DraftNode{{Symbol: "source", Type: "process-tool-code"}}}
	for _, b := range []Blueprint{terminalWorkflow("pass"), withToolCode} {
		if err := p.Admit(ctx, b); err != nil {
			t.Fatalf("refused before the check: %v", err)
		}
	}
	if err := p.Check(ctx); err == nil {
		t.Fatal("the missing runtime passed the check")
	}
	for _, b := range []Blueprint{terminalWorkflow("pass"), withToolCode} {
		if err := p.Admit(ctx, b); err == nil || asError(err, "").Code != "script_sandbox_unavailable" {
			t.Fatalf("%v", err)
		}
	}
	if err := p.Admit(ctx, Blueprint{Nodes: []DraftNode{{Symbol: "step", Type: "process-step"}, {Symbol: "tool", Type: "process-tool"}}}); err != nil {
		t.Fatal(err)
	}
}

func TestStatus_BeforeAndAfterAFailedCheck_NamesTheModeThenUnavailable(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string]string{"": "landlock", "sealed": "sealed"} {
		p := unavailablePython(t)
		p.Sandbox = mode
		if got := p.Status(); got != want {
			t.Fatalf("%q: %q", mode, got)
		}
		if err := p.Check(context.Background()); err == nil {
			t.Fatal("the missing runtime passed the check")
		}
		if got := p.Status(); got != "unavailable" {
			t.Fatalf("%q after the check: %q", mode, got)
		}
	}
}

func TestRun_PythonPhase_RecordsTheModeItRanUnder(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string]string{"": "landlock", "sealed": "sealed"} {
		p := unavailablePython(t)
		p.Sandbox = mode
		g, pub := publishWorkflow(t, terminalWorkflow("pass"))
		r := (&Engine{Graph: g, Python: p}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"seed": 7}})
		if len(r.Trace) != 1 || len(r.Trace[0].Script) != 1 || r.Trace[0].Script[0].Sandbox != want {
			t.Fatalf("%q: %+v", mode, r)
		}
		encoded, err := json.Marshal(r.Trace[0].Script[0])
		if err != nil || !strings.Contains(string(encoded), `"sandbox":"`+want+`"`) {
			t.Fatalf("%s %v", encoded, err)
		}
	}
}
