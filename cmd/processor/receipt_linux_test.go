//go:build integration

package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/process"
)

type graphNode struct {
	ID      int64  `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Root    int64  `json:"rootNodeId"`
	Owner   int64  `json:"ownerId"`
	Access  int    `json:"access"`
	Status  string `json:"status"`
}

type operatorGraphServer struct {
	mu           sync.Mutex
	nodes        map[int64]graphNode
	edges        []process.Edge
	next         int64
	definitions  int64
	receiptDelay time.Duration
}

func (g *operatorGraphServer) add(kind, name, content string, root int64) int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.next++
	g.nodes[g.next] = graphNode{ID: g.next, Type: kind, Name: name, Content: content, Root: root, Owner: 7}
	return g.next
}

func (g *operatorGraphServer) node(id int64) graphNode {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.nodes[id]
}

func (g *operatorGraphServer) receipts() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var stored []string
	for _, n := range g.nodes {
		if n.Type == "task-run" && n.Content != "" {
			stored = append(stored, n.Content)
		}
	}
	return stored
}

func (g *operatorGraphServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	path := strings.TrimPrefix(r.URL.Path, "/api/nodes")
	id, _ := strconv.ParseInt(strings.Split(strings.Trim(path, "/")+"/", "/")[0], 10, 64)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/api/users/me":
		_, _ = io.WriteString(w, `{"id":7,"enabled":true,"permissions":["read","write"]}`)
	case r.Method == http.MethodGet && path == "/links":
		g.mu.Lock()
		defer g.mu.Unlock()
		of, _ := strconv.ParseInt(r.URL.Query().Get("ids"), 10, 64)
		edges := []process.Edge{}
		for _, e := range g.edges {
			if e.Source == of || e.Target == of {
				edges = append(edges, e)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": edges, "total": len(edges)})
	case r.Method == http.MethodGet:
		g.mu.Lock()
		defer g.mu.Unlock()
		q := r.URL.Query()
		rows := []graphNode{}
		for _, key := range slices.Sorted(maps.Keys(g.nodes)) {
			n := g.nodes[key]
			if q.Has("id") && q.Get("id") != strconv.FormatInt(n.ID, 10) || q.Has("type") && q.Get("type") != n.Type || q.Has("rootNodeId") && q.Get("rootNodeId") != strconv.FormatInt(n.Root, 10) || q.Has("query") {
				continue
			}
			rows = append(rows, n)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": rows, "total": len(rows)})
	case path == "":
		var created graphNode
		_ = json.Unmarshal(body, &created)
		root := created.Root
		if root == 0 {
			root = g.definitions
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": g.add(created.Type, created.Name, "", root)})
	case strings.HasSuffix(path, "/content"):
		if g.node(id).Type == "task-run" {
			time.Sleep(g.receiptDelay)
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		n := g.nodes[id]
		n.Content = string(body)
		g.nodes[id] = n
		_, _ = io.WriteString(w, `{}`)
	case strings.HasSuffix(path, "/links"):
		g.mu.Lock()
		defer g.mu.Unlock()
		target, _ := strconv.ParseInt(strings.TrimSpace(string(body)), 10, 64)
		g.edges = append(g.edges, process.Edge{Source: id, Target: target, LinkType: r.URL.Query().Get("linkType"), Context: r.URL.Query().Get("context")})
		_, _ = io.WriteString(w, `{}`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func operatorProfileFixture(t *testing.T, g *operatorGraphServer, url string) process.OperatorProfile {
	t.Helper()
	profile := process.OperatorProfile{Realm: url, PrincipalID: 7, Model: modelIDSentinel, Thinking: completion.NamedThinking("medium")}
	for _, root := range []*int64{&profile.DefinitionRoot, &profile.RegistryRoot, &profile.ControlRoot, &profile.DocumentationRoot} {
		*root = g.add("documentation", "root", "", 0)
	}
	g.definitions = profile.DefinitionRoot

	open := process.Schema{Type: "object", AdditionalProperties: true}
	text := func(names ...string) process.Schema {
		s := process.Schema{Type: "object", Properties: map[string]process.Schema{}, Required: names}
		for _, name := range names {
			s.Properties[name] = process.Schema{Type: "string"}
		}
		return s
	}
	dispatch := process.Schema{Type: "object", Properties: map[string]process.Schema{"selection": open, "capability": {Type: "string"}}, Required: []string{"selection", "capability"}}
	profile.Catalogue = []process.Tool{
		{Version: 2, Name: "select", Description: "Submit typed data", Builtin: "select", Schema: text("data")},
		process.AskTool(),
		{Version: 2, Name: "execute_selected_tool", Description: "Execute offered tool", Builtin: "execute_selected_tool", Schema: dispatch},
	}
	catalogue, err := json.Marshal(profile.Catalogue)
	if err != nil {
		t.Fatal(err)
	}
	manifest := process.HandbookManifest{ContractVersion: 3, Implementation: "fixture", Sources: []process.ArtifactOrigin{{Authority: "fixture", ID: 1, SHA256: process.Hash("source")}}}
	for _, doc := range []struct {
		role, body string
		max        int
	}{{"authoring", "Fixture authoring guide.", 8192}, {"tools", string(catalogue), 4096}} {
		id := g.add("documentation", doc.role, doc.body, profile.DocumentationRoot)
		hash := process.Hash(doc.body)
		profile.Documentation = append(profile.Documentation, process.HandbookBinding{Role: doc.role, ID: id, SHA256: hash})
		manifest.Members = append(manifest.Members, process.HandbookMember{Role: doc.role, Source: process.ArtifactOrigin{Authority: "fixture", ID: id, SHA256: hash}, MaxBytes: doc.max})
	}
	released, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	profile.LocalManifest = process.Member{ID: g.add("documentation", "manifest", string(released), profile.DocumentationRoot), SHA256: process.Hash(string(released))}
	profile.SourceRelease = process.ArtifactOrigin{Authority: "fixture", ID: 1, SHA256: profile.LocalManifest.SHA256}

	client := divoid.NewClient(url, "k", nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for name, pin := range map[string]*process.Member{"operator-ask": &profile.Operator, "generator-ask": &profile.Generator} {
		raw, err := os.ReadFile("../../internal/process/testdata/blueprints/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var blueprint process.Blueprint
		if err := json.Unmarshal(raw, &blueprint); err != nil {
			t.Fatal(err)
		}
		publication, err := process.Import(context.Background(), client, blueprint)
		if err != nil {
			t.Fatalf("import %s: %v", name, err)
		}
		*pin = process.Member{ID: publication.ProcessID, SHA256: process.Hash(g.node(publication.ProcessID).Content)}
	}
	return profile
}

func TestSIGTERMStoresTheReceiptOfARunningTaskBeforeTheProcessExits(t *testing.T) {
	t.Parallel()

	bin := buildProcessorBinary(t)
	graph := &operatorGraphServer{nodes: map[int64]graphNode{}, receiptDelay: time.Second}
	graphSrv := httptest.NewServer(graph)
	t.Cleanup(graphSrv.Close)

	entered := make(chan struct{}, 1)
	modelSrv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	t.Cleanup(modelSrv.Close)

	profile, err := json.Marshal(operatorProfileFixture(t, graph, graphSrv.URL))
	if err != nil {
		t.Fatal(err)
	}
	rp := startServingProcess(t, bin, harnessEnvWith(map[string]string{
		envHTTPAddr:                  "127.0.0.1:0",
		envDivoidURL:                 graphSrv.URL,
		envModelURL:                  modelSrv.URL,
		"PROCESSOR_MODEL_PROTOCOL":   "ollama",
		"PROCESSOR_OPERATOR_TOKEN":   "fixture-credential",
		"PROCESSOR_OPERATOR_PROFILE": string(profile),
	}))

	answered := make(chan string, 1)
	go func() {
		request, _ := http.NewRequest(http.MethodPost, "http://"+rp.addr+"/task-runs", strings.NewReader(`{"task":"Summarize the document","parameters":{}}`))
		request.Header.Set("Authorization", "Bearer fixture-credential")
		request.Header.Set("Content-Type", "application/json")
		response, err := (&http.Client{Timeout: 30 * time.Second}).Do(request)
		if err != nil {
			answered <- err.Error()
			return
		}
		defer func() { _ = response.Body.Close() }()
		body, _ := io.ReadAll(response.Body)
		answered <- response.Status + " " + string(body)
	}()

	select {
	case <-entered:
	case got := <-answered:
		t.Fatalf("the task ended before the signal: %s; stderr:\n%s", got, rp.stderr.String())
	case <-time.After(15 * time.Second):
		_ = rp.cmd.Process.Kill()
		t.Fatalf("no task reached the model; stderr:\n%s", rp.stderr.String())
	}
	if len(graph.receipts()) != 0 {
		t.Fatal("a receipt was stored before the signal")
	}
	if err := rp.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	awaitExit(t, rp.cmd, 30*time.Second, rp.stderr)

	if code := rp.cmd.ProcessState.ExitCode(); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, rp.stderr.String())
	}
	stored := graph.receipts()
	if len(stored) != 1 || !strings.Contains(stored[0], `"outcome":"failed"`) {
		t.Fatalf("the process exited with %d receipts stored (%q), want the stopped task's one; answer: %s; stderr:\n%s", len(stored), stored, <-answered, rp.stderr.String())
	}
}
