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

func landlockShim(t *testing.T, before string) Python {
	t.Helper()
	p := sandboxShim(t, before)
	p.Sandbox = SandboxLandlock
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
	if err := p.Admit(context.Background(), terminalWorkflow("pass")); err != nil {
		t.Fatal(err)
	}
}

func TestCheck_IsolationFails_NamesWhatIsMissing(t *testing.T) {
	broken := sandboxPython(t)
	broken.Sandbox = SandboxLandlock
	broken.scriptLibraries = append(broken.scriptLibraries, "/no/such/runtime-library")
	for _, test := range []struct {
		name   string
		python Python
		cause  string
	}{
		{"no landlock", landlockShim(t, kernelLandlockAnswer(-1, "errno.ENOSYS")), "the kernel offers no Landlock: ENOSYS; PROCESSOR_SCRIPT_SANDBOX=sealed runs without it"},
		{"old landlock", landlockShim(t, kernelLandlockAnswer(2, "0")), "unsupported Landlock ABI 2, 3 to 11 is required; PROCESSOR_SCRIPT_SANDBOX=sealed runs without it"},
		{"library missing", broken, "isolation failed with FileNotFoundError"},
		{"interpreter fails", sandboxShim(t, "sys.stderr.write('loader noise')\nsys.exit(3)"), "the interpreter did not start"},
		{"refused without a reason", sandboxShim(t, "sys.exit(78)"), "the interpreter did not start"},
		{"dies after isolation", sandboxShim(t, "print('{\"started\":true}',flush=True)\nsys.exit(1)"), "script invocation failed"},
		{"floods the output", sandboxShim(t, "print('x'*70000,flush=True)\nsys.exit(0)"), "script output exceeded byte bound"},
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

func TestCheck_ProbeTimesOut_ReportsItAndRefusesPublicationWhileItLasts(t *testing.T) {
	p := sandboxShim(t, "import time\ntime.sleep(20)")
	for _, step := range []func(context.Context) error{
		p.Check,
		func(ctx context.Context) error { return p.Admit(ctx, terminalWorkflow("pass")) },
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		err := step(ctx)
		cancel()
		if err == nil || asError(err, "").Message != "Python steps cannot run on this host: script invocation deadline expired" {
			t.Fatalf("%v", err)
		}
	}
}

func TestAdmit_StartCheckFailedOnce_AdmitsPythonOnceTheSandboxRuns(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "failed-once")
	p := sandboxShim(t, "import os\nif not os.path.exists("+strconv.Quote(marker)+"):\n open("+strconv.Quote(marker)+",'w').close()\n sys.exit(3)")
	if err := p.Check(context.Background()); err == nil {
		t.Fatal("the first start passed the check")
	}
	if err := p.Admit(context.Background(), terminalWorkflow("pass")); err != nil {
		t.Fatal(err)
	}
}

func TestPublish_RegisteredPythonToolOnAHostWithoutTheSandbox_WritesNothing(t *testing.T) {
	operator, store, _ := operatorFixture(t, nil)
	registerSort(t, operator)
	blueprint := registeredToolBlueprint("sorter", registeredSortTool())
	unavailable := unavailablePython(t)
	if err := unavailable.Check(context.Background()); err == nil {
		t.Fatal("the missing runtime passed the check")
	}
	operator.Engine.Python = unavailable
	before := store.creates
	_, _, err := publishBlueprint(newTaskScope(operator), blueprint)
	if err == nil || asError(err, "").Code != "script_sandbox_unavailable" || store.creates != before {
		t.Fatalf("%v, %d writes", err, store.creates-before)
	}
	operator.Engine.Python = Python{}
	if _, _, err = publishBlueprint(newTaskScope(operator), blueprint); err != nil || store.creates == before {
		t.Fatalf("the same proposal is not published where nothing was refused: %v", err)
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
