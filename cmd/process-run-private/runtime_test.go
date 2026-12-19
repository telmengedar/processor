package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

func TestInstalledRuntimeCommandAuthoredCodeNormalizedGraphOnly(t *testing.T) {
	g, o := fixture(t)
	encode := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	source := "def execute(c):\n text=c.pop('snapshot').split('|')[0]\n c.clear()\n c.plan={'nodes':[{'ref':'feedback','type':'feedback','key':'synthetic','name':'synthetic','content':text,'skipEmbedding':True}]}\n return {'mode':'continue'}\ndef traversal(c):\n return None\n"
	g.nodes[4] = loop.Anchor{ID: 4, Type: "process-tool", Content: encode(process.Tool{Version: 2, Name: "write", Description: "normalized synthetic write", Builtin: "graphApply", Schema: process.Schema{Type: "object", AdditionalProperties: true}, GraphWrite: &process.GraphWriteScope{Root: 3, Types: []string{"feedback"}}})}
	g.nodes[5] = loop.Anchor{ID: 5, Type: "process-step", Content: encode(process.Step{Version: 2, Key: "write", Kind: "action", Input: map[string]any{"snapshot": map[string]any{"source": "argument", "path": "snapshot"}}})}
	g.nodes[6] = loop.Anchor{ID: 6, Type: "process-step-code", Content: source}
	edge := process.Edge{Source: 5, Target: 2, LinkType: "Unidirectional", Context: `{"kind":"process-transition","default":true}`}
	toolRef := process.Edge{Source: 4, Target: 5, LinkType: "Unidirectional", Context: `{"kind":"process-reference","role":"tool"}`}
	codeRef := process.Edge{Source: 6, Target: 5, LinkType: "Unidirectional", Context: `{"kind":"process-reference","role":"code"}`}
	g.edges = map[int64][]process.Edge{5: {edge, toolRef, codeRef}, 2: {edge}}
	var d process.Definition
	json.Unmarshal([]byte(g.nodes[1].Content), &d)
	d.Entry = 5
	for _, id := range []int64{4, 5, 6} {
		d.Members = append(d.Members, process.Member{ID: id, SHA256: process.Hash(g.nodes[id].Content)})
	}
	d.TransitionsSHA256 = process.TransitionHash([]process.Edge{edge, toolRef, codeRef})
	n := g.nodes[1]
	n.Content = encode(d)
	g.nodes[1] = n
	o.processHash = process.Hash(n.Content)
	snapshot, err := process.Load(context.Background(), g, process.Request{ProcessID: 1})
	if err != nil || validateSnapshot(snapshot, o) != nil {
		t.Fatal("synthetic authored fixture invalid")
	}
	for _, path := range []string{"/opt/processor-python/bin/python3", "/opt/processor-python/libraries.json"} {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			t.Skip("installed native Python runtime unavailable")
		} else if err != nil {
			t.Fatal("runtime metadata unavailable")
		}
	}
	var mu sync.Mutex
	created := map[string]any(nil)
	creates, contents, readbacks, unexpected := 0, 0, 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		refuse := func() { unexpected++; w.WriteHeader(http.StatusBadRequest) }
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/nodes/links":
			id, _ := strconv.ParseInt(r.URL.Query().Get("ids"), 10, 64)
			json.NewEncoder(w).Encode(map[string]any{"result": g.edges[id]})
		case r.Method == "GET" && r.URL.Path == "/api/nodes":
			id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
			rows := []any{}
			if id == 100 && created != nil {
				readbacks++
				rows = append(rows, created)
			} else if node, ok := g.nodes[id]; ok {
				rows = append(rows, map[string]any{"id": node.ID, "type": node.Type, "name": node.Name, "content": node.Content})
			} else if id == 0 && r.URL.Query().Get("rootNodeId") == "3" && r.URL.Query().Get("type") == "feedback" {
				if created != nil {
					rows = append(rows, created)
				}
			} else {
				refuse()
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"result": rows})
		case r.Method == "POST" && r.URL.Path == "/api/nodes":
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["type"] != "feedback" || body["name"] != "synthetic" || body["rootNodeId"] != float64(3) || body["skipEmbedding"] != true || len(body) != 4 || created != nil {
				refuse()
				return
			}
			creates++
			body["id"] = 100
			body["content"] = ""
			created = body
			json.NewEncoder(w).Encode(map[string]any{"id": 100})
		case r.Method == "POST" && r.URL.Path == "/api/nodes/100/content":
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != "AUTHORIZED_NORMALIZED_COMMENT" || created == nil {
				refuse()
				return
			}
			contents++
			created["content"] = string(body)
		default:
			refuse()
		}
	}))
	defer srv.Close()
	t.Setenv("PROCESSOR_DIVOID_URL", srv.URL)
	t.Setenv("PROCESSOR_DIVOID_KEY", "synthetic-private-key")
	t.Setenv("PROCESSOR_MODEL_PROTOCOL", "ollama")
	t.Setenv("PROCESSOR_MODEL_URL", srv.URL)
	t.Setenv("PROCESSOR_MODEL_ID", "configured-neutral")
	t.Setenv("PROCESSOR_CONTROL_CAPTURE_MANIFEST", "/does-not-exist/unused-capture")
	var out bytes.Buffer
	args := []string{"--process-id", "1", "--process-sha256", o.processHash, "--memory-root-id", "3", "--memory-root-sha256", o.rootHash, "--deadline", "30s", "--max-model-calls", "1", "--invocation-id", o.invocation}
	body := `{"processId":1,"arguments":{"snapshot":"AUTHORIZED_NORMALIZED_COMMENT|FORBIDDEN_RAW_ENVELOPE_ONLY"}}`
	exit := command(context.Background(), args, strings.NewReader(body), &out)
	var result receipt
	if json.Unmarshal(out.Bytes(), &result) != nil || exit != 0 || result.Outcome != "completed" || result.Hold || result.Applies != 1 || result.NodesCreated != 1 || result.Attempts != 0 {
		t.Fatalf("synthetic command failed: exit=%d receipt=%s", exit, out.String())
	}
	for _, sentinel := range []string{"AUTHORIZED_NORMALIZED_COMMENT", "FORBIDDEN_RAW_ENVELOPE_ONLY", "PRIVATE_OUTPUT", "synthetic-private-key"} {
		if strings.Contains(out.String(), sentinel) {
			t.Fatal("raw receipt content")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if unexpected != 0 || creates != 1 || contents != 1 || readbacks < 2 || created["content"] != "AUTHORIZED_NORMALIZED_COMMENT" {
		t.Fatal("unexpected synthetic effect ledger")
	}
	t.Logf("authored-code command completed; normalizedCreates=%d normalizedContentWrites=%d nativeReadbacks=%d unexpectedRoutes=%d modelCalls=%d historyAllocations=0", creates, contents, readbacks, unexpected, result.Attempts)
}
