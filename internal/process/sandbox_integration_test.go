//go:build integration

package process

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func sandboxShim(t *testing.T, before string) Python {
	t.Helper()
	p := sandboxPython(t)
	shim := filepath.Join(t.TempDir(), "python")
	program := "#!" + p.scriptExecutable + "\nimport sys,io\nraw=sys.stdin.buffer.read()\n" + before + "\nsys.stdin=io.TextIOWrapper(io.BytesIO(raw))\nexec(sys.argv[3])\n"
	if err := os.WriteFile(shim, []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	p.scriptExecutable = shim
	return p
}

func kernelLandlockAnswer(abi int, code string) string {
	return "import ctypes,errno\nreal=ctypes.CDLL\nclass Kernel:\n def __init__(self,*a,**k): self.lib=real(*a,**k)\n def __getattr__(self,n): return getattr(self.lib,n)\n def syscall(self,*a):\n  ctypes.set_errno(" + code + ")\n  return " + strconv.Itoa(abi) + "\nctypes.CDLL=Kernel"
}

func TestCheck_WorkingSandbox_AdmitsPython(t *testing.T) {
	p := sandboxPython(t)
	if err := p.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := p.Admit(terminalWorkflow("pass")); err != nil {
		t.Fatal(err)
	}
}

func TestCheck_IsolationFails_NamesWhatIsMissing(t *testing.T) {
	broken := sandboxPython(t)
	broken.scriptLibraries = append(broken.scriptLibraries, "/no/such/runtime-library")
	for _, test := range []struct {
		name   string
		python Python
		cause  string
	}{
		{"no landlock", sandboxShim(t, kernelLandlockAnswer(-1, "errno.ENOSYS")), "the kernel offers no Landlock: ENOSYS"},
		{"old landlock", sandboxShim(t, kernelLandlockAnswer(2, "0")), "unsupported Landlock ABI 2, 3 to 11 is required"},
		{"library missing", broken, "isolation failed with FileNotFoundError"},
		{"interpreter fails", sandboxShim(t, "sys.exit(3)"), "the interpreter did not start"},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := test.python
			err := p.Check(context.Background())
			if err == nil || asError(err, "").Message != "Python steps cannot run on this host: "+test.cause {
				t.Fatalf("%v", err)
			}
		})
	}
}

func TestCheck_ProbeTimesOut_RefusesNothing(t *testing.T) {
	p := sandboxShim(t, "import time\ntime.sleep(20)")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := p.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.Admit(terminalWorkflow("pass")); err != nil {
		t.Fatal(err)
	}
}

func TestPublish_PythonProposalOnAHostWithoutTheSandbox_WritesNothing(t *testing.T) {
	operator, store, _ := operatorFixture(t, nil)
	b := generatedFixtureBlueprint()
	for id, node := range store.nodes {
		if node.Type == "process-step-code" {
			operator.Profile.Snippets = []Member{{ID: id, SHA256: Hash(node.Content)}}
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "snippet", Type: "process-step-code", Name: "snippet", Body: node.Content})
			break
		}
	}
	proposal := Proposal{Outcome: "propose", TaskClass: "A bounded summary", Examples: []string{}, Parameters: map[string]string{}, Blueprint: &b}
	arguments := map[string]any{"action": "publish", "proposal": jsonValue(proposal)}
	unavailable := unavailablePython(t)
	if err := unavailable.Check(context.Background()); err == nil {
		t.Fatal("the missing runtime passed the check")
	}
	operator.Engine.Python = unavailable
	before := store.creates
	_, err := newTaskScope(operator).publish(context.Background(), arguments)
	if err == nil || asError(err, "").Code != "script_sandbox_unavailable" || store.creates != before {
		t.Fatalf("%v, %d writes", err, store.creates-before)
	}
	operator.Engine.Python = Python{}
	if _, err = newTaskScope(operator).publish(context.Background(), arguments); err != nil || store.creates == before {
		t.Fatalf("the same proposal is not published where nothing was refused: %v", err)
	}
}
