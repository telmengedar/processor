package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/process"
)

func serveGraph(t *testing.T, g *fakeGraph) (*httptest.Server, *int) {
	t.Helper()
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
	t.Cleanup(srv.Close)
	t.Setenv("PROCESSOR_DIVOID_URL", srv.URL)
	t.Setenv("PROCESSOR_DIVOID_KEY", "fake-private")
	t.Setenv("PROCESSOR_MODEL_PROTOCOL", "ollama")
	t.Setenv("PROCESSOR_MODEL_URL", srv.URL)
	t.Setenv("PROCESSOR_MODEL_ID", "configured-neutral")
	t.Setenv("PROCESSOR_CONTROL_CAPTURE_MANIFEST", "/does-not-exist/private-capture")
	return srv, &reads
}

func commandArgs(o options) []string {
	return []string{"--process-id", "1", "--process-sha256", o.processHash, "--memory-root-id", "3", "--memory-root-sha256", o.rootHash, "--deadline", "1s", "--max-model-calls", "1", "--invocation-id", o.invocation}
}

func TestCommandNativeClientNoHistory(t *testing.T) {
	g, o := fixture(t)
	disclosing(t, g, &o, map[string]process.Declaration{"summary": {Type: "object", Disclose: true}, "reply": {Type: "string"}}, map[string]any{"summary": map[string]any{"available": true}, "reply": "PRIVATE_OUTPUT_SENTINEL"})
	srv, reads := serveGraph(t, g)
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	var out bytes.Buffer
	code := command(context.Background(), commandArgs(o), strings.NewReader(`{"processId":1,"arguments":{"snapshot":"PRIVATE_RAW_ENVELOPE"}}`), &out)
	if code != 0 || *reads == 0 {
		t.Fatalf("command failed %d %s", code, out.String())
	}
	if strings.Contains(out.String(), "PRIVATE") {
		t.Fatal("payload leaked")
	}
	if logs.Len() != 0 {
		t.Fatal("standard log written")
	}
	var r receipt
	if json.Unmarshal(out.Bytes(), &r) != nil || r.Outcome != "completed" || r.Attempts != 0 || r.Applies != 0 || r.ResultStatus != "carried" || string(r.Result) != `{"available":true}` {
		t.Fatal("receipt", out.String())
	}
	result := execute(context.Background(), o, process.Request{ProcessID: 1, Arguments: map[string]any{"snapshot": "PRIVATE"}}, divoid.NewClient(srv.URL, "fake", srv.Client(), nil), &fakeModel{}, boot.LimitsConfig{})
	if result.Outcome != "completed" {
		t.Fatal("native client path")
	}
}
