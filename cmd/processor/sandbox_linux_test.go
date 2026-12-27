//go:build integration

package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/process"
)

func TestRun_HostWithoutSandbox_LogsItAndRefusesToPublishPython(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"landlock", "sealed"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			hostWithoutSandbox(t, mode)
		})
	}
}

func TestRun_UnknownSandboxSetting_DoesNotStart(t *testing.T) {
	t.Parallel()
	bin := buildProcessorBinary(t)
	for _, value := range []string{"", "trusted"} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		command := exec.CommandContext(ctx, bin)
		command.Env = harnessEnvWith(map[string]string{envHTTPAddr: "127.0.0.1:0", "PROCESSOR_SCRIPT_SANDBOX": value})
		output, err := command.CombinedOutput()
		expired := ctx.Err() != nil
		cancel()
		if expired || err == nil || !strings.Contains(string(output), "PROCESSOR_SCRIPT_SANDBOX is") {
			t.Fatalf("%q: still serving=%v, %v %s", value, expired, err, output)
		}
	}
}

func TestRun_SandboxSetting_RunsPythonInThatMode(t *testing.T) {
	t.Parallel()
	bin := buildProcessorBinary(t)
	for _, test := range []struct{ name, setting, want string }{
		{"unset", "", "landlock"},
		{"landlock", "landlock", "landlock"},
		{"sealed", "sealed", "sealed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			graph := &operatorGraphServer{nodes: map[int64]graphNode{}}
			server := httptest.NewServer(graph)
			defer server.Close()
			published, err := process.Import(context.Background(), divoid.NewClient(server.URL, "k", nil, slog.New(slog.NewTextHandler(io.Discard, nil))), process.Blueprint{Version: 2, Name: "code", Entry: "run", Inputs: map[string]process.Declaration{"seed": {Type: "integer"}}, Outputs: map[string]process.Declaration{"value": {Type: "integer"}}, Nodes: []process.DraftNode{
				{Symbol: "run", Type: "process-step", Name: "run", Body: process.Step{Version: 2, Key: "run", Kind: "code", Input: map[string]any{"seed": map[string]any{"source": "argument", "path": "seed"}}, Exports: map[string]any{"value": map[string]any{"source": "local", "path": "result"}}}},
				{Symbol: "code", Type: "process-step-code", Name: "code", Body: "def execute(c): return {'mode':'result','value':c.seed}"},
			}, Edges: []process.DraftEdge{{From: "code", To: "run", Role: "code"}}})
			if err != nil {
				t.Fatal(err)
			}
			env := map[string]string{envHTTPAddr: "127.0.0.1:0", envDivoidURL: server.URL}
			if test.setting != "" {
				env["PROCESSOR_SCRIPT_SANDBOX"] = test.setting
			}
			rp := startServingProcess(t, bin, harnessEnvWith(env))
			defer func() {
				_ = rp.cmd.Process.Kill()
				_ = rp.cmd.Wait()
			}()
			client := &http.Client{Timeout: 15 * time.Second}
			response, err := client.Post("http://"+rp.addr+"/process-runs", "application/json", strings.NewReader(`{"processId":`+strconv.FormatInt(published.ProcessID, 10)+`,"arguments":{"seed":1}}`))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var run process.Response
			if err := json.NewDecoder(response.Body).Decode(&run); err != nil {
				t.Fatal(err)
			}
			if len(run.Trace) != 1 || len(run.Trace[0].Script) != 1 || run.Trace[0].Script[0].Sandbox != test.want {
				t.Fatalf("%+v", run)
			}
		})
	}
}

func hostWithoutSandbox(t *testing.T, mode string) {
	t.Helper()
	if _, err := os.Stat("/opt/processor-python/bin/python3"); err == nil {
		t.Skip("this host carries the Python runtime")
	}
	var writes atomic.Int32
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		_, _ = io.WriteString(w, `{"result":[]}`)
	}))
	defer graph.Close()

	env := map[string]string{envHTTPAddr: "127.0.0.1:0", envDivoidURL: graph.URL, "PROCESSOR_WORKFLOW_TOKEN": "fixture-token", "PROCESSOR_WORKFLOW_ROOT": "77"}
	if mode != "landlock" {
		env["PROCESSOR_SCRIPT_SANDBOX"] = mode
	}
	rp := startServingProcess(t, buildProcessorBinary(t), harnessEnvWith(env))
	defer func() {
		_ = rp.cmd.Process.Kill()
		_ = rp.cmd.Wait()
	}()
	awaitStderr(t, rp.stderr, `level=ERROR msg="python steps cannot run on this host, publishing them is refused while that lasts" reason="script_sandbox_unavailable: Python steps cannot run on this host: the Python runtime is not installed" sandbox=`+mode, time.Second)
	health, err := http.Get("http://" + rp.addr + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer health.Body.Close()
	answer, err := io.ReadAll(health.Body)
	if err != nil || !strings.Contains(string(answer), `"status":"ok"`) || !strings.Contains(string(answer), `"sandbox":"unavailable"`) {
		t.Fatalf("%v %s", err, answer)
	}

	request, err := http.NewRequest(http.MethodPost, "http://"+rp.addr+"/workflow/loops", strings.NewReader(`{"name":"Chat","blueprint":{"version":2,"name":"code","entry":"run","inputs":{"seed":{"type":"integer"}},"outputs":{"value":{"type":"integer"}},"nodes":[{"symbol":"run","type":"process-step","name":"run","body":{"version":2,"key":"run","kind":"code","input":{"seed":{"source":"argument","path":"seed"}},"exports":{"value":{"source":"local","path":"result"}}}},{"symbol":"code","type":"process-step-code","name":"code","body":"def execute(c): return {'mode':'result','value':1}"}],"edges":[{"from":"code","to":"run","role":"code"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer fixture-token")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"code":"script_sandbox_unavailable"`) {
		t.Fatalf("%d %s", response.StatusCode, body)
	}
	if got := writes.Load(); got != 0 {
		t.Fatalf("%d writes to the graph", got)
	}
}
