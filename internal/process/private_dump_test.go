//go:build integration

package process

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrivatePythonGuardBeforeInput(t *testing.T) {
	executable, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	for _, mode := range []string{"set", "get", "nonzero", "exception"} {
		t.Run(mode, func(t *testing.T) {
			preamble := `import ctypes,sys
class Trap:
    def read(self,*args):
        print('STDIN_READ',flush=True)
        raise RuntimeError()
sys.stdin=Trap()
class Fake:
    def prctl(self, op, *args):
`
			switch mode {
			case "set":
				preamble += "        return -1 if op == 4 else 0\n"
			case "get":
				preamble += "        return -1 if op == 3 else 0\n"
			case "nonzero":
				preamble += "        return 1 if op == 3 else 0\n"
			case "exception":
				preamble += "        raise RuntimeError('PRIVATE_ERROR')\n"
			}
			preamble += "ctypes.CDLL=lambda *args: Fake()\n"
			cmd := exec.Command(executable, "-I", "-c", preamble+(Python{RequireNonDumpable: true}).scriptProgram())
			raw, err := cmd.CombinedOutput()
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 78 || len(raw) != 0 {
				t.Fatalf("bootstrap failed open: %v %q", err, raw)
			}
		})
	}
	if (Python{}).scriptProgram() != scriptWrapper {
		t.Fatal("ordinary assembly changed")
	}
}

func TestPrivatePythonPostExecNonDumpable(t *testing.T) {
	executable, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	raw, err := exec.Command(executable, "-I", "-c", "import ctypes; print(ctypes.CDLL(None).prctl(3,0,0,0,0))").Output()
	if err != nil || strings.TrimSpace(string(raw)) != "1" {
		t.Fatalf("ordinary exec control: %v %q", err, raw)
	}
	p := Python{RequireNonDumpable: true}
	program := strings.Replace(p.scriptProgram(), scriptWrapper, `assert _private_libc.prctl(3,0,0,0,0) == 0
assert _private_resource.getrlimit(_private_resource.RLIMIT_CORE) == (0,0)
print('protected',flush=True)
`+scriptWrapper, 1)
	cmd := exec.Command(executable, "-I", "-c", program)
	cmd.Stdin = strings.NewReader("invalid synthetic JSON")
	raw, _ = cmd.Output()
	if string(raw) != "protected\n" {
		t.Fatal("post-exec protection unverified")
	}
	t.Run("InstalledRuntime", func(t *testing.T) {
		if _, err := os.Stat("/opt/processor-python/bin/python3"); err != nil {
			t.Skip("matched /opt runtime absent; not qualified")
		}
		cmd := exec.Command("/opt/processor-python/bin/python3", "-I", "-c", program)
		cmd.Env = []string{"LD_LIBRARY_PATH=/opt/processor-python/lib"}
		cmd.Stdin = strings.NewReader("invalid synthetic JSON")
		raw, _ := cmd.Output()
		if string(raw) != "protected\n" {
			t.Fatal("installed post-exec protection unverified")
		}
	})
}

func TestPrivatePythonCannotReenableOrExec(t *testing.T) {
	t.Run("HostRuntime", func(t *testing.T) { p := sandboxPython(t); p.RequireNonDumpable = true; privatePythonDenials(t, p) })
	t.Run("InstalledRuntime", func(t *testing.T) {
		for _, path := range []string{"/opt/processor-python/bin/python3", "/opt/processor-python/libraries.json"} {
			if _, err := os.Stat(path); os.IsNotExist(err) {
				t.Skip("matched /opt runtime absent; denial not qualified")
			} else if err != nil {
				t.Fatal(err)
			}
		}
		privatePythonDenials(t, Python{RequireNonDumpable: true})
	})
}

func privatePythonDenials(t *testing.T, p Python) {
	t.Helper()
	source := `import ctypes,os,errno
def execute(c):
    libc=ctypes.CDLL(None,use_errno=True)
    denied=[libc.prctl(4,1,0,0,0)==-1 and ctypes.get_errno()==errno.EPERM]
    for f in [lambda:os.execv('/bin/true',['true']),lambda:os.fork(),lambda:open('/etc/passwd').read()]:
        try: f(); denied.append(False)
        except OSError as e: denied.append(e.errno in (errno.EPERM,errno.EACCES))
    return {'mode':'result','value':denied}
`
	reply, err := p.script(context.Background(), source, "execute", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	value, _ := json.Marshal(reply.Result["value"])
	if string(value) != "[true,true,true,true]" {
		t.Fatalf("sandbox protection: %s", value)
	}
}

func TestPrivatePythonLaunchProtectsBeforeRead(t *testing.T) {
	p := sandboxPython(t)
	executable := p.scriptExecutable
	shim := filepath.Join(t.TempDir(), "python-stdin-guard")
	program := "#!" + executable + `
import sys,ctypes,json
original=json.load
def checked(stream,*args,**kwargs):
    if ctypes.CDLL(None).prctl(3,0,0,0,0)!=0:
        raise RuntimeError('unprotected input')
    return original(stream,*args,**kwargs)
json.load=checked
exec(sys.argv[3])
`
	if err := os.WriteFile(shim, []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	p.scriptExecutable = shim
	p.RequireNonDumpable = true
	reply, err := p.script(context.Background(), "def execute(c): return {'mode':'result','value':True}", "execute", map[string]any{})
	if err != nil || reply.Result["value"] != true {
		t.Fatalf("actual script input protection: %v", err)
	}
}
