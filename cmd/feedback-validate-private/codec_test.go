package main

import (
	"bytes"
	"encoding/json"
	"github.com/telmengedar/processor/internal/process"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFrozenCodecInvariants(t *testing.T) {
	// Synthetic public fixtures only; this deliberately does not admit private
	// inputs or claim qualification of the installed protected Python runtime.
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("synthetic Python unavailable")
	}
	var source bytes.Buffer
	for _, name := range []string{"feedback-common.py", "feedback-scopes.py", "feedback-ingest.py", "feedback-workflow.py", "feedback-consolidation.py", "feedback-guidance.py"} {
		raw, e := os.ReadFile(filepath.Join("../../internal/process/artifacts", name))
		if e != nil {
			t.Fatal(e)
		}
		source.Write(raw)
		source.WriteByte('\n')
	}
	for _, name := range []string{"validate.py", "validate_test.py"} {
		raw, e := os.ReadFile(name)
		if e != nil {
			t.Fatal(e)
		}
		source.Write(raw)
		source.WriteByte('\n')
	}
	cmd := exec.Command(py, "-I", "-c", "import sys;exec(sys.stdin.read())")
	cmd.Stdin = bytes.NewReader(source.Bytes())
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("synthetic codec assertions: %v %s", err, raw)
	}
	var measured struct {
		Native    int            `json:"native"`
		Predicate int            `json:"predicate"`
		Value     map[string]any `json:"value"`
	}
	if json.Unmarshal(raw, &measured) != nil {
		t.Fatal("invalid synthetic result")
	}
	encoded, _ := json.Marshal(measured.Value)
	if measured.Native != len(encoded) || measured.Predicate < measured.Native {
		t.Fatal("native serializer mismatch")
	}
}

func TestCompiledCanonicalSource(t *testing.T) {
	source, err := compiledSource()
	t.Logf("compiled ordered codec SHA256 %s", process.Hash(source))
	if err != nil {
		t.Fatal(err)
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("synthetic Python unavailable")
	}
	fixture, err := os.ReadFile("validate_test.py")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(py, "-I", "-c", "import sys;exec(sys.stdin.read())")
	cmd.Stdin = bytes.NewBufferString(source + "\n" + string(fixture))
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compiled source: %s", raw)
	}
	for _, b := range []string{"def wrong(): pass", "def wanted(): pass\ndef wanted(): pass"} {
		if _, err := frozenFunction(b, "wanted"); err == nil {
			t.Fatal("source cardinality accepted")
		}
	}
}

func TestPhaseCanonicalEmptyCheckpoints(t *testing.T) {
	source, err := compiledSource()
	if err != nil {
		t.Fatal(err)
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("synthetic Python unavailable")
	}
	fixture := `
def empty():return {'ok':True,'value':{'nodes':[],'count':0}}
def checkpoint():
 c={name:empty() for name in ('reference','customerFacts','jobFacts','campaignFacts','factFeedback','jobFactFeedback','campaignFactFeedback','jobs','insights','basis','universe')}
 c['reference']={'ok':True,'value':{'count':1,'nodes':[{'id':1,'type':'location-reference','name':'Location reference','content':compact({'referenceVersion':'public','areas':[],'stateAliases':{}})}]}}
 c['private']={'customerId':11,'question':{'customerId':11},'guidance':{'found':False,'skippedRows':[],'skippedCount':0,'skippedContractFailureByRow':{'row'+str(i):0 for i in range(1,10)}}}
 return c
`
	for _, phase := range []string{"after-customer", "guidance"} {
		program := source + "\n" + fixture + "\n" + phaseExecute(phase) + "\nc=checkpoint()\nr=execute(c)\nassert c=={}\nassert r['value']['complete']\nassert traversal(c) is None\n"
		cmd := exec.Command(py, "-I", "-c", "import sys;exec(sys.stdin.read())")
		cmd.Stdin = bytes.NewBufferString(program)
		if raw, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("phase %s: %v %s", phase, e, raw)
		}
	}
}
