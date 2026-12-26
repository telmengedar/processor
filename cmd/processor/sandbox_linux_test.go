//go:build integration

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRun_HostWithoutSandbox_LogsItAndRefusesToPublishPython(t *testing.T) {
	t.Parallel()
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

	rp := startServingProcess(t, buildProcessorBinary(t), harnessEnvWith(map[string]string{envHTTPAddr: "127.0.0.1:0", envDivoidURL: graph.URL, "PROCESSOR_WORKFLOW_TOKEN": "fixture-token", "PROCESSOR_WORKFLOW_ROOT": "77"}))
	defer func() {
		_ = rp.cmd.Process.Kill()
		_ = rp.cmd.Wait()
	}()
	awaitStderr(t, rp.stderr, `level=ERROR msg="python steps cannot run on this host, publishing them is refused while that lasts" reason="script_sandbox_unavailable: Python steps cannot run on this host: the Python runtime is not installed"`, time.Second)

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
