package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/process"
)

// Every unexpected method is an error: a recorder/history allocation cannot hide
// behind the ordinary native reads in this end-to-end command fixture.
func TestCommandNativeClientNoHistory(t *testing.T) {
	g, o := fixture(t)
	reads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("unexpected write")
			w.WriteHeader(500)
			return
		}
		reads++
		if r.URL.Path == "/api/nodes/links" {
			io.WriteString(w, `{"result":[]}`)
			return
		}
		if r.URL.Path != "/api/nodes" {
			t.Error("unexpected route")
			w.WriteHeader(404)
			return
		}
		id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		n, ok := g.nodes[id]
		if !ok {
			t.Error("unexpected id")
		}
		json.NewEncoder(w).Encode(map[string]any{"result": []any{map[string]any{"id": n.ID, "type": n.Type, "name": n.Name, "content": n.Content}}})
	}))
	defer srv.Close()
	t.Setenv("PROCESSOR_DIVOID_URL", srv.URL)
	t.Setenv("PROCESSOR_DIVOID_KEY", "fake-private")
	t.Setenv("PROCESSOR_MODEL_PROTOCOL", "ollama")
	t.Setenv("PROCESSOR_MODEL_URL", srv.URL)
	t.Setenv("PROCESSOR_MODEL_ID", approvedModel)
	// Inherited capture selector is deliberately invalid; helper must never open it.
	t.Setenv("PROCESSOR_CONTROL_CAPTURE_MANIFEST", "/does-not-exist/private-capture")
	var out bytes.Buffer
	args := []string{"--process-id", "1", "--process-sha256", o.processHash, "--memory-root-id", "3", "--memory-root-sha256", o.rootHash, "--deadline", "1s", "--max-model-calls", "1"}
	code := command(context.Background(), args, strings.NewReader(`{"processId":1,"arguments":{"snapshot":"PRIVATE_RAW_ENVELOPE"}}`), &out)
	if code != 0 || reads == 0 {
		t.Fatalf("command failed %d %s", code, out.String())
	}
	if strings.Contains(out.String(), "PRIVATE") {
		t.Fatal("payload leaked")
	}
	var r receipt
	if json.Unmarshal(out.Bytes(), &r) != nil || r.Outcome != "completed" || r.Attempts != 0 {
		t.Fatal("receipt")
	}
	// Same exact native client can be supplied below the command boundary.
	result := execute(context.Background(), o, process.Request{ProcessID: 1, Arguments: map[string]any{"snapshot": "PRIVATE"}}, divoid.NewClient(srv.URL, "fake", srv.Client(), nil), &fakeModel{}, boot.LimitsConfig{})
	if result.Outcome != "completed" {
		t.Fatal("native client path")
	}
}
