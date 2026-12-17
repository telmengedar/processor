package process

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type FeedbackHookObservation struct {
	Input       map[string]any `json:"input"`
	Projection  map[string]any `json:"projection"`
	Hook        string         `json:"hook"`
	NodeBytes   []int          `json:"nodeBytes"`
	StdoutBytes int            `json:"stdoutBytes"`
}

func FeedbackObservedPython(t *testing.T) (Python, func() []FeedbackHookObservation, func() []FeedbackHookObservation) {
	t.Helper()
	p := sandboxPython(t)
	dir := t.TempDir()
	log := filepath.Join(dir, "observations.jsonl")
	path := filepath.Join(dir, "python-observer")
	source := fmt.Sprintf("#!%s\nimport json,subprocess,sys\nraw=sys.stdin.buffer.read()\nrequest=json.loads(raw)\nrun=subprocess.run([%q]+sys.argv[1:],input=raw,stdout=subprocess.PIPE,stderr=subprocess.PIPE)\nif request['phase']=='execute' and request['context'].get('feedbackOperation') in ['judge_code','repair_code','apply_code'] and run.returncode==0:\n output=json.loads(run.stdout.splitlines()[1])\n with open(%q,'a') as log: log.write(json.dumps({'input':request['context'],'projection':output['context'],'stdoutBytes':len(run.stdout),'nodeBytes':[len(json.dumps(n,allow_nan=False,separators=(',',':')).encode()) for n in output['context'].get('plan',{}).get('nodes',[])],'hook':'apply_plan' if request['context']['feedbackOperation']=='apply_code' else 'prepare_judgement'})+'\\n')\nsys.stdout.buffer.write(run.stdout)\nsys.stderr.buffer.write(run.stderr)\nsys.exit(run.returncode)\n", p.scriptExecutable, p.scriptExecutable, log)
	if err := os.WriteFile(path, []byte(source), 0700); err != nil {
		t.Fatal(err)
	}
	p.scriptExecutable = path
	read := func(hook string) []FeedbackHookObservation {
		raw, err := os.ReadFile(log)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		var result []FeedbackHookObservation
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var row FeedbackHookObservation
			if err := json.Unmarshal([]byte(line), &row); err != nil {
				t.Fatal(err)
			}
			if row.Hook == hook {
				result = append(result, row)
			}
		}
		return result
	}
	return p, func() []FeedbackHookObservation { return read("prepare_judgement") }, func() []FeedbackHookObservation { return read("apply_plan") }
}

func FeedbackBudgetProbe(t *testing.T, input map[string]any) map[string]int {
	return FeedbackBudgetProber(t)(input)
}

func FeedbackBudgetProber(t *testing.T) func(map[string]any) map[string]int {
	t.Helper()
	python := sandboxPython(t)
	b := FeedbackStructuralFixture()
	var source string
	for _, node := range b.Nodes {
		if node.Symbol == "feedback_code" {
			source = node.Body.(string)
		}
	}
	if source == "" {
		t.Fatal("missing judgement code")
	}
	source += "\ndef execute(c):\n s=c.state\n pending=[item for item in s['items'] if item['outcome']=='pending']\n for item in pending:item['inputBytes']=len(compact(extractor_input(c.snapshot,item,s)).encode())\n p=extractor_input(c.snapshot,s['items'][s['cursor']],s)\n m=native_bytes(extractor_messages(p))\n value={'H':hook_bytes(p),'M':m,'N':native_bytes(extractor_messages(p,True))-m,'F':fixed_judgement_bytes(s),'T':fixed_judgement_bytes(s)+max(0,len(pending)-1)*ANSWER_BYTES,'C':catalogue_charge(s.get('catalogue',[]))}\n c.clear()\n return {'mode':'result','value':value}"
	return func(input map[string]any) map[string]int {
		t.Helper()
		reply, err := python.script(context.Background(), source, "execute", input)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(reply.Result["value"])
		var result map[string]int
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
}

func TestFeedbackOrdinaryJournalRemainsChargedAtNativeJudgement(t *testing.T) {
	t.Parallel()
	step := Step{Prompt: "trusted instructions"}
	data := map[string]any{"state": map[string]any{"result": strings.Repeat("x", 6144)}}
	input := map[string]any{"text": "synthetic"}
	frames, _, _, err := v2Messages(step, input, nil, &Snapshot{}, &transportRuntime{data: data})
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(frames)
	retained, _ := json.Marshal(data)
	for _, delta := range []int{-1, 0} {
		_, _, _, err := v2Messages(step, input, nil, &Snapshot{}, &transportRuntime{data: data, bound: len(wire) + len(retained) + delta})
		if delta < 0 && (err == nil || asError(err, "").Code != "context_bound") || delta == 0 && err != nil {
			t.Fatalf("ordinary journal c=1 changed: delta=%d err=%v", delta, err)
		}
	}
}

func TestFeedbackSharedCodeDispatchIsCompleteAndRejectsNonliteralOperations(t *testing.T) {
	t.Parallel()
	b := FeedbackStructuralFixture()
	var source string
	steps := map[string]map[string]any{}
	for _, node := range b.Nodes {
		if node.Symbol == "feedback_code" {
			source = node.Body.(string)
		}
		if node.Type == "process-step" {
			steps[node.Symbol] = node.Body.(map[string]any)
		}
	}
	if source == "" {
		t.Fatal("missing shared code member")
	}
	python := sandboxPython(t)
	keys, err := python.script(context.Background(), source+"\ndef execute(c):\n c.clear()\n return {'mode':'result','value':sorted(_FEEDBACK_OPERATIONS)}", "execute", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	operations := map[string]bool{}
	for _, key := range keys.Result["value"].([]any) {
		operations[key.(string)] = true
	}
	seen := map[string]bool{}
	for _, edge := range b.Edges {
		if edge.Role != "code" || edge.From != "feedback_code" {
			continue
		}
		input := steps[edge.To]["input"].(map[string]any)
		op, ok := input["feedbackOperation"].(string)
		if !ok || !operations[op] || seen[op] {
			t.Fatalf("nonliteral/missing/repeated authored operation at %s", edge.To)
		}
		seen[op] = true
	}
	if len(seen) != len(operations) {
		t.Fatalf("unbound shared operations: used=%d table=%d", len(seen), len(operations))
	}
	for _, input := range []map[string]any{{}, {"feedbackOperation": nil}, {"feedbackOperation": 12}, {"feedbackOperation": "not_authorized"}, {"feedbackOperation": map[string]any{"source": "argument", "path": "snapshot"}}} {
		if _, err := python.script(context.Background(), source, "execute", input); err == nil {
			t.Fatalf("dispatcher admitted %v", input)
		}
	}
}

func TestFeedbackAcceptedTimestampOrderingKeepsAllFractionDigits(t *testing.T) {
	t.Parallel()
	var source string
	for _, node := range FeedbackStructuralFixture().Nodes {
		if node.Symbol == "feedback_code" {
			source = node.Body.(string)
		}
	}
	source += "\ndef execute(c):\n c.clear()\n a='2026-12-17T10:00:00.123456789012345678901234567890123456789Z'\n b='2026-12-17T10:00:00.123456789012345678901234567890123456788Z'\n return {'mode':'result','value':[utc_time(a)>utc_time(b),utc_time('2026-12-17T10:00:00.100Z')==utc_time('2026-12-17T10:00:00.1Z'),max(['2026-12-17T10:00:00Z','2026-12-17T10:00:00.0000001Z'],key=utc_time)]}"
	reply, err := sandboxPython(t).script(context.Background(), source, "execute", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	values := reply.Result["value"].([]any)
	if values[0] != true || values[1] != true || values[2] != "2026-12-17T10:00:00.0000001Z" {
		t.Fatal(values)
	}
}

func FeedbackValidateDerivedNode(t *testing.T, node map[string]any) error {
	t.Helper()
	var source string
	for _, member := range FeedbackStructuralFixture().Nodes {
		if member.Symbol == "feedback_code" {
			source = member.Body.(string)
		}
	}
	source += "\ndef execute(c):\n node=c.pop('node')\n graph_node(node['type'],node['key'],node['content'],not node['skipEmbedding'])\n c.clear()\n return {'mode':'result','value':None}"
	_, err := sandboxPython(t).script(context.Background(), source, "execute", map[string]any{"node": node})
	return err
}
