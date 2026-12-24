//go:build integration

package process

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
)

type algorithm struct {
	name, task, parameter string
	value, second         string
	want                  string
	source                string
	cases                 []toolCase
}

func stated(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func runLength() algorithm {
	return algorithm{
		name: "run_length", task: "Run-length encode the supplied text.", parameter: "text", value: "aaabccd", want: "a3b1c2d1",
		source: "def run(args):\n out = []\n for c in args['text']:\n  if out and out[-1][0] == c: out[-1][1] += 1\n  else: out.append([c, 1])\n return ''.join(c + str(n) for c, n in out)",
		cases:  []toolCase{{Arguments: map[string]any{"text": "xxy"}, Expected: stated("x2y1")}, {Arguments: map[string]any{"text": "qqqq"}, Expected: stated("q4")}},
	}
}

func digitSum() algorithm {
	return algorithm{
		name: "digit_sum", task: "Add up the digits of the supplied number.", parameter: "digits", value: "90817", want: "25",
		source: "def run(args):\n return str(sum(int(c) for c in args['digits']))",
		cases:  []toolCase{{Arguments: map[string]any{"digits": "123"}, Expected: stated("6")}, {Arguments: map[string]any{"digits": "4444"}, Expected: stated("16")}},
	}
}

func (a algorithm) contract() Tool {
	return Tool{Version: 2, Name: a.name, Description: "Computes " + a.name + " and returns it as text.", Schema: objectSchema(map[string]Schema{a.parameter: {Type: "string"}}, a.parameter)}
}

func (a algorithm) submission() toolSubmission {
	contract := a.contract()
	return toolSubmission{Outcome: "tool", Contract: &contract, Cases: a.cases, Source: a.source}
}

func (a algorithm) workflow() Blueprint {
	return Blueprint{Version: 2, Name: "Apply " + a.name, Entry: "apply", Inputs: map[string]Declaration{"task": {Type: "string"}, "parameters": {Type: "object"}, "clarifications": {Type: "object"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}, Nodes: []DraftNode{
		{Symbol: "tool", Type: "process-tool", Name: a.name, Body: a.contract()},
		{Symbol: "apply", Type: "process-step", Name: "apply", Body: Step{Version: 2, Key: "apply", Kind: "action", Input: map[string]any{a.parameter: argument("parameters." + a.parameter)}, Exports: map[string]any{"answer": observed("value")}}},
		{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"answer": carried("answer")}}},
	}, Edges: []DraftEdge{{From: "tool", To: "apply", Role: "tool"}, {From: "apply", To: "finish", Default: true}}}
}

func gapProposal() Proposal {
	return Proposal{Outcome: "missing_capability", Explanation: "No available tool computes this.", Examples: []string{}, Parameters: map[string]string{}}
}

func offeredTool(r completion.Request) string {
	if len(r.Tools) == 0 {
		return ""
	}
	return r.Tools[0].Name
}

func authored(r completion.Request, submission toolSubmission) (completion.Result, bool) {
	switch offeredTool(r) {
	case "tool_contract_submission":
		contract := map[string]any{}
		if submission.Contract != nil {
			contract, _ = jsonValue(submission.Contract).(map[string]any)
		}
		cases := submission.Cases
		if cases == nil {
			cases = []toolCase{}
		}
		return taskSubmission("tool_contract_submission", map[string]any{"outcome": submission.Outcome, "reason": submission.Reason, "specification": contract, "tests": cases}), true
	case "tool_source_submission":
		return taskSubmission("tool_source_submission", map[string]any{"code": submission.Source}), true
	}
	return completion.Result{}, false
}

func authoring(submission toolSubmission) func(completion.Request) (completion.Result, bool) {
	return func(r completion.Request) (completion.Result, bool) {
		if offeredTool(r) == "workflow_submission" {
			return taskSubmission("workflow_submission", gapProposal()), true
		}
		return authored(r, submission)
	}
}

func pinToolGenerator(t *testing.T, o *Operator, store *operatorFixtureStore, b Blueprint) (*Operator, error) {
	t.Helper()
	publication, err := Import(context.Background(), &taskPublisher{operator: o, allocated: map[int64]bool{}}, b)
	if err != nil {
		t.Fatal(err)
	}
	profile := o.Profile
	profile.ToolGenerator = Member{ID: publication.ProcessID, SHA256: Hash(store.nodes[publication.ProcessID].Content)}
	return NewOperator(context.Background(), o.Engine, o.Store, profile, "fixture-credential", OutboundCredentials{})
}

func toolFixture(t *testing.T, override func(completion.Request) (completion.Result, bool)) (*Operator, *operatorFixtureStore) {
	t.Helper()
	o, store, _ := groundingFixture(t, override)
	pinned, err := pinToolGenerator(t, o, store, ToolGeneratorBlueprintV3(o.Profile.Thinking))
	if err != nil {
		t.Fatal(err)
	}
	return pinned, store
}

func deadlineIn(t *testing.T, beyondReserve time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), generationReserve+beyondReserve)
	t.Cleanup(cancel)
	return ctx
}

func publishGap(t *testing.T, ctx context.Context, scope *taskScope, proposal Proposal) map[string]any {
	t.Helper()
	value, err := scope.publish(ctx, map[string]any{"action": "publish", "proposal": jsonValue(proposal)})
	gap, _ := value.(map[string]any)
	if err != nil || gap["outcome"] != proposal.Outcome || gap["gapId"].(int64) <= 0 || scope.controlError != nil {
		t.Fatalf("the gap was not the result: %v %+v control=%v", err, gap, scope.controlError)
	}
	return gap
}

func attemptsOf(t *testing.T, store *operatorFixtureStore) []toolAttempt {
	t.Helper()
	attempts := []toolAttempt{}
	for id, n := range store.owners {
		if n.Type != toolAttemptType {
			continue
		}
		var attempt toolAttempt
		if decode(store.nodes[id].Content, &attempt) == nil {
			attempts = append(attempts, attempt)
		}
	}
	return attempts
}

func oneAttempt(t *testing.T, store *operatorFixtureStore) toolAttempt {
	t.Helper()
	attempts := attemptsOf(t, store)
	if len(attempts) != 1 {
		t.Fatalf("expected one readable attempt record, got %+v", attempts)
	}
	return attempts[0]
}

func nodeOf(t *testing.T, store *operatorFixtureStore, kind string) int64 {
	t.Helper()
	for id, n := range store.owners {
		if n.Type == kind {
			return id
		}
	}
	t.Fatalf("no %s node", kind)
	return 0
}

func linked(store *operatorFixtureStore, source, target int64) bool {
	for _, edge := range store.edges {
		if edge.Source == source && edge.Target == target {
			return true
		}
	}
	return false
}

func noteOf(repair map[string]any) (string, []int64) {
	if repair["phase"] != "tool_generation" {
		return "", nil
	}
	reason, _ := repair["reason"].(string)
	ids, _ := repair["repairIds"].([]int64)
	return reason, ids
}

func brokenToolPhase(t *testing.T, o *Operator) {
	t.Helper()
	shimmedPython(t, o, `if b'"phase":"tool"' in raw:
    sys.exit(1)`)
}

func shimmedPython(t *testing.T, o *Operator, before string) {
	t.Helper()
	python := o.Engine.Python
	shim := t.TempDir() + "/python-shim"
	program := "#!" + python.scriptExecutable + "\nimport sys,io\nraw=sys.stdin.buffer.read()\n" + before + "\nsys.stdin=io.TextIOWrapper(io.BytesIO(raw))\nexec(sys.argv[3])\n"
	if err := os.WriteFile(shim, []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	o.Engine.Python.scriptExecutable = shim
}

func renderedOf(r completion.Request) string {
	raw, _ := json.Marshal(r.Messages)
	return strings.ReplaceAll(string(raw), `\`, "")
}
