package process

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func sandboxPython(t *testing.T) Python {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux sandbox required")
	}
	executable, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	command := exec.Command(executable, "-I", "-c", `import json,sysconfig;print(json.dumps(sysconfig.get_path('stdlib')))`)
	raw, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	var stdlib string
	if err = json.Unmarshal(raw, &stdlib); err != nil {
		t.Fatal(err)
	}
	files := []string{executable}
	_ = filepath.WalkDir(filepath.Join(stdlib, "lib-dynload"), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".so") {
			files = append(files, path)
		}
		return nil
	})
	libraries := []string{}
	seen := map[string]bool{}
	for _, file := range files {
		output, _ := exec.Command("ldd", file).Output()
		for _, word := range strings.Fields(string(output)) {
			if strings.HasPrefix(word, "/") && !seen[word] {
				libraries = append(libraries, word)
				seen[word] = true
			}
		}
	}
	p := Python{scriptExecutable: executable, scriptLibraries: libraries}
	_, err = p.script(context.Background(), `def execute(c): return {"mode":"result","value":1}`, "execute", map[string]any{})
	if err != nil {
		t.Fatalf("sandbox control failed: %v", err)
	}
	return p
}

func TestScriptExecuteProtocolAndTraversal(t *testing.T) {
	p := sandboxPython(t)
	for _, value := range []string{"0", "None", "False", "{'mode':'continue','value':1}", "{'mode':'result'}"} {
		t.Run(value, func(t *testing.T) {
			_, err := p.script(context.Background(), "def execute(c): return "+value, "execute", map[string]any{})
			if err == nil {
				t.Fatal("invalid execute accepted")
			}
		})
	}
	for _, value := range []string{"0", "None", "False", "''"} {
		reply, err := p.script(context.Background(), "def execute(c): return {'mode':'result','value':"+value+"}", "execute", map[string]any{})
		if err != nil || reply.Result["mode"] != "result" {
			t.Fatalf("explicit falsy result failed: %+v %v", reply, err)
		}
	}
	reply, err := p.script(context.Background(), "def execute(c):\n c.failures += 1\n return {'mode':'result','value':False}\ndef traversal(c): return 'retry' if c.failures < 5 else 'exit'", "execute", map[string]any{"failures": 0})
	if err != nil || reply.Context["failures"] != json.Number("1") {
		t.Fatalf("execute: %+v %v", reply, err)
	}
	reply, err = p.script(context.Background(), "def traversal(c): return 'retry' if c.failures < 5 else 'exit'", "traversal", reply.Context)
	if err != nil || reply.Edge != "retry" {
		t.Fatalf("traversal: %+v %v", reply, err)
	}
	for _, value := range []string{"''", "False", "0"} {
		_, err = p.script(context.Background(), "def traversal(c): return "+value, "traversal", map[string]any{})
		if err == nil {
			t.Fatalf("invalid traversal accepted: %s", value)
		}
	}
}

func TestPythonSandboxDeniesHostAndNetwork(t *testing.T) {
	p := sandboxPython(t)
	sentinel := filepath.Join(t.TempDir(), "sentinel")
	if err := os.WriteFile(sentinel, []byte("public-test-sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(sentinel); err != nil {
		t.Fatal("outside read control", err)
	}
	socket, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	conn, err := net.DialTimeout("tcp", socket.Addr().String(), time.Second)
	if err != nil {
		t.Fatal("outside socket control", err)
	}
	conn.Close()
	port := socket.Addr().(*net.TCPAddr).Port
	source := fmt.Sprintf("import socket,os\ndef execute(c):\n denied=[]\n for f in [lambda:open(%q).read(),lambda:socket.create_connection(('127.0.0.1',%d),.2),lambda:open('/usr/bin/written','w'),lambda:os.fork()]:\n  try:f();denied.append(False)\n  except OSError:denied.append(True)\n return {'mode':'result','value':denied}", sentinel, port)
	reply, err := p.script(context.Background(), source, "execute", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	denied, ok := reply.Result["value"].([]any)
	if !ok || len(denied) != 4 {
		t.Fatalf("denial fixture did not execute: %+v", reply)
	}
	for _, value := range denied {
		if value != true {
			t.Fatalf("sandbox escape: %+v", reply)
		}
	}
}

func TestScriptBoundsAndSandboxFailure(t *testing.T) {
	p := sandboxPython(t)
	cases := []struct{ name, source, code string }{
		{"output", "print('x'*70000)", "script_output_bound"},
		{"stderr", "import sys;sys.stderr.write('x'*9000)", "script_output_bound"},
		{"nonfinite", "def execute(c): return {'mode':'result','value':float('nan')}", "script_failed"},
		{"cpu", "while True: pass", "script_failed"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := p.script(context.Background(), test.source, "execute", map[string]any{})
			if err == nil || asError(err, "").Code != test.code {
				t.Fatalf("%v", err)
			}
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := p.script(ctx, "import time;time.sleep(20)", "execute", map[string]any{})
	if err == nil || asError(err, "").Code != "script_timeout" {
		t.Fatal(err)
	}
	p.scriptExecutable = "/no/such/python"
	_, err = p.script(context.Background(), "def execute(c): return {'mode':'result','value':'unsafe'}", "execute", map[string]any{})
	if err == nil || asError(err, "").Code != "script_sandbox_unavailable" {
		t.Fatal(err)
	}
}

func publishWorkflow(t *testing.T, b Blueprint) (*draftGraph, Publication) {
	t.Helper()
	g := &draftGraph{nodes: map[int64]loop.Anchor{}}
	p, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	return g, p
}

func TestScriptCountedRetryNoInference(t *testing.T) {
	p := sandboxPython(t)
	g, pub := publishWorkflow(t, WorkflowRetryExample())
	calls := 0
	model := completionModel(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{}, fmt.Errorf("unexpected inference")
	})
	engine := Engine{Graph: g, Python: p, Model: model}
	started := time.Now()
	response := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"failures": 0}})
	if response.Status != "completed" || response.Output["failures"] != json.Number("5") || calls != 0 {
		t.Fatalf("response=%+v calls=%d", response, calls)
	}
	checks := 0
	retries := 0
	for _, trace := range response.Trace {
		if trace.Key == "check" {
			checks++
			if trace.Edge != nil {
				edge, _, _ := transition(*trace.Edge)
				if edge.Name == "retry" {
					retries++
				}
			}
		}
	}
	if checks != 5 || retries != 4 || len(response.Trace) != 16 {
		t.Fatalf("checks=%d retries=%d visits=%d", checks, retries, len(response.Trace))
	}
	t.Logf("observed visits=%d checks=%d retries=%d modelCalls=%d elapsed=%s", len(response.Trace), checks, retries, calls, time.Since(started))
}

type completionModel func(context.Context, completion.Request) (completion.Result, error)

func (f completionModel) Complete(ctx context.Context, r completion.Request) (completion.Result, error) {
	return f(ctx, r)
}

func TestVisitLimitExceptionOnce(t *testing.T) {
	p := sandboxPython(t)
	for _, code := range []bool{false, true} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			b := WorkflowExceptionExample()
			if code {
				b.Nodes[len(b.Nodes)-1].Body = Step{Version: 2, Key: "limit", Kind: "code", Input: map[string]any{"limit": map[string]any{"source": "exception", "path": ""}}}
				b.Nodes = append(b.Nodes, DraftNode{Symbol: "limit_code", Type: "process-step-code", Name: "limit code", Body: "def execute(context): return {'mode':'result','value':{'limit':context.limit}}\ndef traversal(context): raise Exception('must not run')"})
				b.Edges = append(b.Edges, DraftEdge{From: "limit_code", To: "limit", Role: "code"})
			}
			g, pub := publishWorkflow(t, b)
			r := (&Engine{Graph: g, Python: p}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"failures": 0}})
			if r.Status != "failed" || r.Error == nil || r.Error.Code != "visit_limit" || len(r.Trace) != 4 || !r.Trace[3].Exception || r.Trace[3].Outcome != "completed" {
				t.Fatalf("%+v", r)
			}
			limit, ok := r.Output["limit"].(map[string]any)
			if !ok || fmt.Sprint(limit["visits"]) != "3" {
				t.Fatalf("handler did not execute: %+v", r)
			}
			if code && len(r.Trace[3].Script) != 1 {
				t.Fatal("exception traversal ran")
			}
		})
	}
}

func terminalWorkflow(source string) Blueprint {
	return Blueprint{Version: 2, Name: "terminal", Entry: "run", Inputs: map[string]Declaration{"seed": {Type: "integer"}}, Outputs: map[string]Declaration{"value": {Type: "integer"}}, Nodes: []DraftNode{
		{Symbol: "run", Type: "process-step", Name: "run", Body: Step{Version: 2, Key: "run", Kind: "code", Input: map[string]any{"seed": map[string]any{"source": "argument", "path": "seed"}}, Exports: map[string]any{"value": map[string]any{"source": "local", "path": "result"}}}},
		{Symbol: "code", Type: "process-step-code", Name: "code", Body: source},
	}, Edges: []DraftEdge{{From: "code", To: "run", Role: "code"}}}
}

func TestScriptTerminalAndTraversalMutationsDiscarded(t *testing.T) {
	p := sandboxPython(t)
	b := terminalWorkflow("def execute(c): return {'mode':'result','value':c.seed}\ndef traversal(c):\n c.result=999\n return None")
	g, pub := publishWorkflow(t, b)
	r := (&Engine{Graph: g, Python: p}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"seed": 7}})
	if r.Status != "completed" || r.Output["value"] != json.Number("7") || len(r.Trace) != 1 {
		t.Fatalf("%+v", r)
	}
	b = terminalWorkflow("def execute(c): return {'mode':'continue'}")
	g, pub = publishWorkflow(t, b)
	r = (&Engine{Graph: g, Python: p}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"seed": 7}})
	if r.Error == nil || r.Error.Code != "invalid_execute" {
		t.Fatalf("%+v", r)
	}
}

func TestScriptNativeHooks(t *testing.T) {
	p := sandboxPython(t)
	for _, kind := range []string{"action", "judgement"} {
		for _, skip := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/skip%v", kind, skip), func(t *testing.T) {
				b := terminalWorkflow("def execute(c):\n c.seed += 2\n return {'mode':'continue'}")
				body := b.Nodes[0].Body.(Step)
				body.Kind = kind
				if kind == "judgement" {
					body.Exports = map[string]any{"value": map[string]any{"source": "local", "path": "seed"}}
				}
				b.Nodes[0].Body = body
				if skip {
					b.Nodes[1].Body = "def execute(c):\n c.seed += 2\n return {'mode':'result','value':c.seed}"
				}
				if kind == "action" {
					b.Nodes = append(b.Nodes, DraftNode{Symbol: "tool", Type: "process-tool", Name: "select", Body: Tool{Version: 2, Name: "select", Description: "select", Builtin: "select", Schema: Schema{Type: "object", Properties: map[string]Schema{"seed": {Type: "integer"}}, Required: []string{"seed"}}}})
					b.Edges = append(b.Edges, DraftEdge{From: "tool", To: "run", Role: "tool"})
					if !skip {
						body.Exports = map[string]any{"value": map[string]any{"source": "result", "path": "seed"}}
						b.Nodes[0].Body = body
					}
				} else {
					b.Nodes = append(b.Nodes, DraftNode{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Value {{context.input.seed}}"})
					b.Edges = append(b.Edges, DraftEdge{From: "prompt", To: "run", Role: "prompt"})
				}
				g, pub := publishWorkflow(t, b)
				calls := 0
				model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
					calls++
					if !strings.Contains(r.Messages[0].Content, "9") {
						t.Fatal("mutated input not supplied", r)
					}
					return completion.Result{Text: "observed"}, nil
				})
				r := (&Engine{Graph: g, Python: p, Model: model}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"seed": 7}})
				if r.Status != "completed" || r.Output["value"] != json.Number("9") {
					t.Fatalf("%+v", r)
				}
				expected := 0
				if kind == "judgement" && !skip {
					expected = 1
				}
				if calls != expected {
					t.Fatalf("calls=%d expected=%d", calls, expected)
				}
			})
		}
	}
}

func TestScriptPublicationValidation(t *testing.T) {
	cases := []struct {
		name   string
		change func(*Blueprint)
	}{
		{"missing code", func(b *Blueprint) { b.Edges = nil }},
		{"duplicate code", func(b *Blueprint) {
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "code2", Type: "process-step-code", Name: "code2", Body: "pass"})
			b.Edges = append(b.Edges, DraftEdge{From: "code2", To: "run", Role: "code"})
		}},
		{"reserved result", func(b *Blueprint) {
			step := b.Nodes[0].Body.(Step)
			step.Input = map[string]any{"result": 1}
			b.Nodes[0].Body = step
		}},
		{"local input", func(b *Blueprint) {
			step := b.Nodes[0].Body.(Step)
			step.Input = map[string]any{"source": "local", "path": "x"}
			b.Nodes[0].Body = step
		}},
		{"exception input", func(b *Blueprint) {
			step := b.Nodes[0].Body.(Step)
			step.Input = map[string]any{"source": "exception", "path": ""}
			b.Nodes[0].Body = step
		}},
		{"visit lower", func(b *Blueprint) { b.MaxVisits = -1 }},
		{"judgements lower", func(b *Blueprint) { b.MaxJudgements = -1 }},
		{"dispatches lower", func(b *Blueprint) { b.MaxDispatches = -1 }},
		{"return code", func(b *Blueprint) {
			step := b.Nodes[0].Body.(Step)
			step.Kind = "return"
			step.Input = nil
			step.Exports = nil
			step.Output = map[string]any{"value": 1}
			b.Nodes[0].Body = step
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			b := terminalWorkflow("pass")
			test.change(&b)
			g := &draftGraph{nodes: map[int64]loop.Anchor{}}
			_, err := Import(context.Background(), g, b)
			if err == nil || len(g.nodes) != 0 {
				t.Fatalf("invalid publication caused writes: %v nodes=%d", err, len(g.nodes))
			}
		})
	}
}

func TestScriptPublicationIntegrity(t *testing.T) {
	for _, part := range []string{"code", "reference", "name"} {
		t.Run(part, func(t *testing.T) {
			g, pub := publishWorkflow(t, WorkflowRetryExample())
			switch part {
			case "code":
				id := pub.Members["check_code"]
				node := g.nodes[id]
				node.Content += "\n"
				g.nodes[id] = node
			case "reference":
				for i, e := range g.edges {
					if e.Source == pub.Members["check_code"] {
						g.edges[i].Source = pub.Members["pass_code"]
					}
				}
			case "name":
				for i, e := range g.edges {
					if strings.Contains(e.Context, "retry\"") {
						g.edges[i].Context = strings.ReplaceAll(e.Context, "retry", "again")
					}
				}
			}
			_, err := Load(context.Background(), g, Request{ProcessID: pub.ProcessID})
			if err == nil || asError(err, "").Code != "definition_changed" {
				t.Fatal(err)
			}
		})
	}
}

func TestScriptNamedTraversal(t *testing.T) {
	p := sandboxPython(t)
	for _, name := range []string{"unknown", "retry"} {
		t.Run(name, func(t *testing.T) {
			b := WorkflowRetryExample()
			for i := range b.Nodes {
				if b.Nodes[i].Symbol == "check_code" {
					b.Nodes[i].Body = "def execute(c): return {'mode':'result','value':0}\ndef traversal(c): return '" + name + "'"
				}
			}
			b.MaxVisits = 4
			g, pub := publishWorkflow(t, b)
			r := (&Engine{Graph: g, Python: p}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"failures": 0}})
			expected := "visit_limit"
			if name == "unknown" {
				expected = "invalid_transition"
			}
			if r.Error == nil || r.Error.Code != expected {
				t.Fatalf("%+v", r)
			}
		})
	}
	b := WorkflowRetryExample()
	b.Edges = append(b.Edges, DraftEdge{From: "check", To: "initialize", Default: true})
	for i := range b.Nodes {
		if b.Nodes[i].Symbol == "check_code" {
			b.Nodes[i].Body = "def execute(c): return {'mode':'result','value':0}\ndef traversal(c): return 'unknown'"
		}
	}
	g, pub := publishWorkflow(t, b)
	r := (&Engine{Graph: g, Python: p}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"failures": 0}})
	if r.Error == nil || r.Error.Code != "invalid_transition" {
		t.Fatal("unknown edge took default", r)
	}
	b = WorkflowRetryExample()
	for i := range b.Edges {
		if b.Edges[i].Name == "exit" {
			b.Edges[i].Name = "retry"
		}
	}
	staged := &draftGraph{nodes: map[int64]loop.Anchor{}}
	if _, err := Import(context.Background(), staged, b); err == nil || len(staged.nodes) != 0 {
		t.Fatal("duplicate names published", err)
	}
}

func TestScriptContextOnlyExplicitAndCounterCarryRequired(t *testing.T) {
	p := sandboxPython(t)
	b := WorkflowRetryExample()
	for i := range b.Nodes {
		if b.Nodes[i].Symbol == "retry" {
			step := b.Nodes[i].Body.(Step)
			step.Exports = nil
			b.Nodes[i].Body = step
		}
	}
	g, pub := publishWorkflow(t, b)
	r := (&Engine{Graph: g, Python: p}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"failures": 0}})
	if len(r.Trace) != 5 || r.Trace[3].Key != "retry" || r.Trace[3].Outcome != "completed" || r.Error == nil || r.Error.Code != "invalid_binding" {
		t.Fatalf("missing carry did not fail on next visit: %+v", r)
	}
	b = terminalWorkflow("def execute(c):\n assert set(c)=={'seed'}\n return {'mode':'result','value':c.seed}")
	b.Inputs["unrequested"] = Declaration{Type: "string"}
	g, pub = publishWorkflow(t, b)
	r = (&Engine{Graph: g, Python: p}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"seed": 1, "unrequested": "must not enter context"}})
	if r.Status != "completed" || r.Output["value"] != json.Number("1") {
		t.Fatal(r)
	}
}

func TestVisitLimitExceptionFailureAbsentAndCancellation(t *testing.T) {
	p := sandboxPython(t)
	for _, mode := range []string{"absent", "failed", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			b := WorkflowExceptionExample()
			if mode == "absent" {
				b.Exception = ""
				b.Nodes = b.Nodes[:len(b.Nodes)-1]
			}
			if mode == "failed" {
				step := b.Nodes[len(b.Nodes)-1].Body.(Step)
				step.Output = map[string]any{"limit": map[string]any{"source": "transport", "path": "missing"}}
				b.Nodes[len(b.Nodes)-1].Body = step
			}
			g, pub := publishWorkflow(t, b)
			ctx := context.Background()
			if mode == "cancelled" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			r := (&Engine{Graph: g, Python: p}).Run(ctx, Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"failures": 0}})
			if mode == "cancelled" {
				if r.Error == nil || r.Error.Code != "process_cancelled" || len(r.Trace) != 0 {
					t.Fatalf("%+v", r)
				}
				return
			}
			expected := 3
			if mode == "failed" {
				expected = 4
			}
			if r.Error == nil || r.Error.Code != "visit_limit" || len(r.Trace) != expected || r.Output != nil {
				t.Fatalf("%+v", r)
			}
			if mode == "failed" && r.Trace[3].Outcome != "failed" {
				t.Fatal("handler failure not separately recorded", r)
			}
		})
	}
}

func TestScriptCannotForgeAuthority(t *testing.T) {
	p := sandboxPython(t)
	call := &selectedCall{StepID: 11, ToolID: 12}
	original := newCapability(call, "selection")
	receipt := &receiptHandle{MemoryReceipt{Operation: "memorize", NodeID: 3, StepID: 11, Visit: 1}}
	reply, err := p.script(context.Background(), "def execute(c): return {'mode':'result','value':c}", "execute", map[string]any{"capability": original, "receipt": receipt})
	if err != nil {
		t.Fatal(err)
	}
	value := reply.Result["value"].(map[string]any)
	if value["capability"] != original.token {
		t.Fatal("serialization control did not expose token")
	}
	if _, ok := value["capability"].(*capability); ok {
		t.Fatal("script restored capability")
	}
	if _, ok := value["receipt"].(*receiptHandle); ok {
		t.Fatal("script restored receipt")
	}
	r := &transportRuntime{local: reply.Context, data: map[string]any{}}
	if err = r.advance(map[string]any{"fake": map[string]any{"source": "local", "path": "receipt"}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(r.receipts) != 0 {
		t.Fatal("plain receipt acquired runtime authority")
	}
	r.local = map[string]any{"capability": value["capability"]}
	if err = r.advance(map[string]any{"fake": map[string]any{"source": "local", "path": "capability"}, "real": map[string]any{"source": "transport", "path": "original"}}, nil, nil); err == nil {
		t.Fatal("missing original binding restored historical authority")
	}
}

func TestScriptKernelPolicyAndBootstrapBoundary(t *testing.T) {
	p := sandboxPython(t)
	runtimeFile := filepath.Join(t.TempDir(), "runtime-dependency")
	if err := os.WriteFile(runtimeFile, []byte("runtime-readable"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runtimeFile, []byte("runtime-readable"), 0600); err != nil {
		t.Fatal("outside runtime write control", err)
	}
	p.scriptLibraries = append(p.scriptLibraries, runtimeFile)
	t.Setenv("PROCESSOR_SCRIPT_SECRET_SENTINEL", "not-a-real-secret")
	source := fmt.Sprintf(`import os,ctypes,json,math,random,pathlib,socket,resource

def execute(c):
 checks={}
 checks['compute']=sum([n*n for n in range(5)])==30 and math.sqrt(9)==3 and isinstance(random.randrange(5),int)
 checks['runtime_read']=open(%q).read()=='runtime-readable'
 checks['environment_empty']=len(os.environ)==0
 descriptors=[]
 for fd in range(3,32):
  try:os.fstat(fd);descriptors.append(fd)
  except OSError:pass
 checks['fds_closed']=descriptors==[]
 libc=ctypes.CDLL(None,use_errno=True)
 arm=__import__('platform').machine()=='aarch64'
 syscalls={'direct_socket':198 if arm else 41,'direct_clone':220 if arm else 56,
 'direct_exec':221 if arm else 59,'direct_bpf':280 if arm else 321,
 'direct_ptrace':117 if arm else 101,'direct_process_vm':270 if arm else 310,
 'direct_pidfd':434,'direct_io_uring':425,'direct_ioctl':29 if arm else 16}
 for key,number in syscalls.items():
  ctypes.set_errno(0)
  checks[key]=libc.syscall(number,0,0,0,0,0,0)==-1 and ctypes.get_errno()==1
 try:bytearray(256*1024*1024);checks['memory_bound']=False
 except MemoryError:checks['memory_bound']=True
 operations={
  'runtime_write':lambda:open(%q,'w'),
  'runtime_truncate':lambda:os.truncate(%q,0),
  'process_exec':lambda:os.execv('/usr/bin/python3',['python3']),
  'udp_socket':lambda:socket.socket(socket.AF_INET,socket.SOCK_DGRAM),
  'unix_socket':lambda:socket.socket(socket.AF_UNIX),
  'thread':lambda:__import__('_thread').start_new_thread(lambda:None,()),
  'limit_raise':lambda:resource.setrlimit(resource.RLIMIT_NOFILE,(64,64)),
  'proc_read':lambda:open('/proc/self/environ').read(),
 }
 for key,f in operations.items():
  try:f();checks[key]=False
  except (OSError,ValueError,RuntimeError):checks[key]=True
 return {'mode':'result','value':checks}
`, runtimeFile, runtimeFile, runtimeFile)
	reply, err := p.script(context.Background(), source, "execute", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	checks, ok := reply.Result["value"].(map[string]any)
	if !ok || len(checks) != 22 {
		t.Fatalf("scenario did not execute: %+v", reply)
	}
	for name, value := range checks {
		if value != true {
			t.Errorf("boundary %s failed: %+v", name, checks)
		}
	}
	body, err := os.ReadFile(runtimeFile)
	if err != nil || string(body) != "runtime-readable" {
		t.Fatal("runtime file mutated", err)
	}
	p.scriptLibraries = append(p.scriptLibraries, "/no/such/runtime-library")
	_, err = p.script(context.Background(), "raise Exception('source must not execute')", "execute", map[string]any{})
	if err == nil || asError(err, "").Code != "script_sandbox_unavailable" {
		t.Fatal("setup failed open", err)
	}
}

func TestScriptRuntimeSymlinkCannotReadOutsideAndSetupNeverStartsSource(t *testing.T) {
	p := sandboxPython(t)
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("public-outside-sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	runtimeDir := t.TempDir()
	link := filepath.Join(runtimeDir, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(link); err != nil {
		t.Fatal("outside symlink control", err)
	}
	p.scriptLibraries = append(p.scriptLibraries, runtimeDir)
	source := fmt.Sprintf("def execute(c):\n try:open(%q).read();denied=False\n except OSError:denied=True\n return {'mode':'result','value':denied}", link)
	reply, err := p.script(context.Background(), source, "execute", map[string]any{})
	if err != nil || reply.Result["value"] != true {
		t.Fatalf("symlink escaped: %+v %v", reply, err)
	}
	body, _ := json.Marshal(map[string]any{"source": "print('SOURCE_BEGIN',flush=True)", "phase": "execute", "context": map[string]any{}, "libraries": []string{"/no/such/library"}})
	cmd := exec.Command(p.scriptExecutable, "-I", "-c", scriptWrapper)
	cmd.Env = []string{}
	cmd.Stdin = strings.NewReader(string(body))
	output, err := cmd.Output()
	if err == nil || len(output) != 0 {
		t.Fatalf("failed setup evaluated source: exit=%v stdoutBytes=%d", err, len(output))
	}
}

func TestScriptResolvedInputRejectsReservedResult(t *testing.T) {
	p := sandboxPython(t)
	b := terminalWorkflow("raise Exception('must not begin')")
	b.Inputs = map[string]Declaration{"input": {Type: "object"}}
	step := b.Nodes[0].Body.(Step)
	step.Input = map[string]any{"source": "argument", "path": "input"}
	b.Nodes[0].Body = step
	g, pub := publishWorkflow(t, b)
	r := (&Engine{Graph: g, Python: p}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"input": map[string]any{"result": 7}}})
	if r.Error == nil || r.Error.Code != "invalid_binding" || len(r.Trace) != 1 || len(r.Trace[0].Script) != 0 {
		t.Fatalf("reserved runtime result admitted: %+v", r)
	}
}

func TestExceptionScriptInputValidationBeforeSource(t *testing.T) {
	p := sandboxPython(t)
	for _, test := range []struct {
		name        string
		declaration Declaration
		value       any
		code        string
	}{
		{"scalar", Declaration{Type: "integer"}, 0, "invalid_binding"},
		{"reserved result", Declaration{Type: "object"}, map[string]any{"result": 7}, "invalid_binding"},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := WorkflowExceptionExample()
			b.Inputs["payload"] = test.declaration
			step := b.Nodes[len(b.Nodes)-1].Body.(Step)
			step.Kind = "code"
			step.Output = nil
			step.Input = map[string]any{"source": "argument", "path": "payload"}
			b.Nodes[len(b.Nodes)-1].Body = step
			b.Nodes = append(b.Nodes, DraftNode{Symbol: "handler_code", Type: "process-step-code", Name: "handler code", Body: "raise Exception('source must not begin')"})
			b.Edges = append(b.Edges, DraftEdge{From: "handler_code", To: "limit", Role: "code"})
			g, pub := publishWorkflow(t, b)
			r := (&Engine{Graph: g, Python: p}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"failures": 0, "payload": test.value}})
			if r.Error == nil || r.Error.Code != "visit_limit" || len(r.Trace) != 4 || r.Output != nil {
				t.Fatalf("primary limit outcome changed: %+v", r)
			}
			handler := r.Trace[3]
			if handler.Outcome != "failed" || handler.Error == nil || handler.Error.Code != test.code || len(handler.Script) != 0 {
				t.Fatalf("invalid input reached source: %+v", handler)
			}
		})
	}
}

func TestScriptContextAboveThirtyTwoKiBPasses(t *testing.T) {
	p := sandboxPython(t)
	reply, err := p.script(context.Background(), "def execute(c):\n c['large']='x'*40000\n return {'mode':'result','value':0}", "execute", map[string]any{})
	if err != nil || len(reply.Context["large"].(string)) != 40000 {
		t.Fatalf("a script context above 32 KiB was refused: %v", err)
	}
}
