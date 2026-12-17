package divoid

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/process"
)

type applyFixture struct {
	mu          sync.Mutex
	nodes       map[int64]map[string]any
	edges       map[[2]int64]process.Edge
	writes      []string
	next        int64
	fail        string
	corrupt     string
	corruptEdge string
	dropCreate  bool
}

func newApplyFixture(t *testing.T) (*applyFixture, *Client) {
	t.Helper()
	f := &applyFixture{nodes: map[int64]map[string]any{}, edges: map[[2]int64]process.Edge{}, next: 100}
	f.nodes[7] = map[string]any{"id": int64(7), "type": "root", "name": "root", "content": "root", "skipEmbedding": true}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, NewClient(srv.URL, "", srv.Client(), nil)
}

func fixturePair(a, b int64) [2]int64 {
	if a > b {
		a, b = b, a
	}
	return [2]int64{a, b}
}

func (f *applyFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	id := int64(0)
	if len(parts) > 2 {
		id, _ = strconv.ParseInt(parts[2], 10, 64)
	}
	if r.Method != http.MethodGet {
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
		if f.fail == r.Method+" "+r.URL.Path {
			w.WriteHeader(500)
			return
		}
	}
	if r.Method == http.MethodGet {
		if r.URL.Path == "/api/nodes/links" {
			source, _ := strconv.ParseInt(r.URL.Query().Get("ids"), 10, 64)
			edges := []process.Edge{}
			for _, e := range f.edges {
				if e.Source == source || e.Target == source {
					switch f.corruptEdge {
					case "context":
						e.Context = "wrong"
					case "type":
						e.LinkType = "Bidirectional"
					case "direction":
						e.Source, e.Target = e.Target, e.Source
					case "endpoint":
						e.Target = 999
					}
					edges = append(edges, e)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": edges})
			return
		}
		nodes := []map[string]any{}
		for nodeID, n := range f.nodes {
			if selected := r.URL.Query().Get("id"); selected != "" {
				if strconv.FormatInt(nodeID, 10) != selected {
					continue
				}
			} else {
				root, _ := strconv.ParseInt(r.URL.Query().Get("rootNodeId"), 10, 64)
				matches := false
				for _, pattern := range r.URL.Query()["name"] {
					name, _ := n["name"].(string)
					if name == pattern || strings.HasSuffix(pattern, "%") && strings.HasPrefix(name, strings.TrimSuffix(pattern, "%")) {
						matches = true
					}
				}
				if n["rootNodeId"] != root || n["type"] != r.URL.Query().Get("type") || !matches {
					continue
				}
			}
			copy := map[string]any{}
			for k, v := range n {
				copy[k] = v
			}
			if nodeID != 7 && len(f.writes) > 0 {
				switch f.corrupt {
				case "type":
					copy["type"] = "wrong"
				case "root":
					copy["rootNodeId"] = int64(8)
				case "content":
					copy["content"] = "wrong"
				case "embedding":
					copy["skipEmbedding"] = nil
				}
			}
			nodes = append(nodes, copy)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": nodes, "total": len(nodes)})
		return
	}
	switch {
	case r.Method == http.MethodPost && len(parts) == 2:
		n := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&n)
		f.next++
		n["id"] = f.next
		n["rootNodeId"] = int64(n["rootNodeId"].(float64))
		n["content"] = ""
		if _, ok := n["skipEmbedding"]; !ok {
			n["skipEmbedding"] = false
		}
		f.nodes[f.next] = n
		if f.dropCreate {
			w.WriteHeader(500)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": f.next})
		return
	case r.Method == http.MethodPost && len(parts) == 4 && parts[3] == "content":
		body, _ := io.ReadAll(r.Body)
		f.nodes[id]["content"] = string(body)
	case r.Method == http.MethodPatch && len(parts) == 3:
		var ops []map[string]any
		_ = json.NewDecoder(r.Body).Decode(&ops)
		for _, op := range ops {
			f.nodes[id][strings.TrimPrefix(op["path"].(string), "/")] = op["value"]
		}
	case r.Method == http.MethodPost && len(parts) == 4 && parts[3] == "links":
		var target int64
		_ = json.NewDecoder(r.Body).Decode(&target)
		key := fixturePair(id, target)
		if _, ok := f.edges[key]; !ok {
			f.edges[key] = process.Edge{Source: id, Target: target, LinkType: r.URL.Query().Get("linkType"), Context: r.URL.Query().Get("context")}
		}
	case r.Method == http.MethodPatch && len(parts) == 5:
		target, _ := strconv.ParseInt(parts[4], 10, 64)
		key := fixturePair(id, target)
		e := f.edges[key]
		var ops []patchOperation
		_ = json.NewDecoder(r.Body).Decode(&ops)
		for _, op := range ops {
			switch op.Path {
			case "/linkType":
				e.LinkType = op.Value
			case "/context":
				e.Context = op.Value
			}
		}
		f.edges[key] = e
	case r.Method == http.MethodDelete && len(parts) == 5:
		target, _ := strconv.ParseInt(parts[4], 10, 64)
		delete(f.edges, fixturePair(id, target))
	case r.Method == http.MethodDelete && len(parts) == 3:
		delete(f.nodes, id)
		for key, e := range f.edges {
			if e.Source == id || e.Target == id {
				delete(f.edges, key)
			}
		}
	default:
		w.WriteHeader(400)
		return
	}
	_, _ = w.Write([]byte(`{}`))
}

func applyPlan() process.GraphPlan {
	return process.GraphPlan{Nodes: []process.GraphNode{{Ref: "a", Type: "entity", Key: "a", Name: "a — A", Content: "a body"}, {Ref: "b", Type: "entity", Key: "b", Name: "b", Content: "b body"}}, EnsureEdges: []process.GraphEdge{{Source: "a", Target: "b", LinkType: "Unidirectional", Context: "about"}}}
}

func TestGraphApplyScopedKeyUpsert(t *testing.T) {
	f, c := newApplyFixture(t)
	ctx := context.Background()
	scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
	plan := applyPlan()
	first := c.ApplyGraph(ctx, scope, plan)
	if first.Status != "COMPLETED" || len(f.nodes) != 3 || len(f.edges) != 1 || first.NodesCreated != 2 {
		t.Fatalf("first %+v nodes=%d edges=%d", first, len(f.nodes), len(f.edges))
	}
	writes := len(f.writes)
	replay := c.ApplyGraph(ctx, scope, plan)
	if replay.Status != "COMPLETED" || len(f.writes) != writes {
		t.Fatalf("replay %+v writes=%v", replay, f.writes)
	}
	plan.Nodes[0].Name = "a — renamed"
	renamed := c.ApplyGraph(ctx, scope, plan)
	if renamed.Status != "COMPLETED" || renamed.Resolved["a"] != first.Resolved["a"] || len(f.nodes) != 3 {
		t.Fatalf("rename %+v", renamed)
	}
}

func TestGraphApplyPatchesExistingPair(t *testing.T) {
	f, c := newApplyFixture(t)
	scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
	plan := applyPlan()
	first := c.ApplyGraph(context.Background(), scope, plan)
	if first.Status != "COMPLETED" {
		t.Fatal(first)
	}
	f.writes = nil
	plan.EnsureEdges[0].Context = "new label"
	report := c.ApplyGraph(context.Background(), scope, plan)
	expected := fmt.Sprintf("PATCH /api/nodes/%d/links/%d", first.Resolved["a"], first.Resolved["b"])
	if report.Status != "COMPLETED" || len(f.writes) != 1 || f.writes[0] != expected {
		t.Fatalf("%+v %v", report, f.writes)
	}
}

func TestGraphApplyLostReplyUnknown(t *testing.T) {
	f, c := newApplyFixture(t)
	f.fail = "POST /api/nodes"
	report := c.ApplyGraph(context.Background(), process.GraphWriteScope{Root: 7, Types: []string{"entity"}}, applyPlan())
	if len(f.writes) != 1 || report.Status != "UNKNOWN" || len(report.Affected) != 1 || report.Affected[0].Key != "a" {
		t.Fatalf("%+v %v", report, f.writes)
	}
}

func TestGraphApplyReplaceSlots(t *testing.T) {
	f, c := newApplyFixture(t)
	ctx := context.Background()
	scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
	plan := applyPlan()
	plan.Nodes = append(plan.Nodes, process.GraphNode{Ref: "c", Type: "entity", Key: "c", Name: "c"})
	first := c.ApplyGraph(ctx, scope, plan)
	if first.Status != "COMPLETED" {
		t.Fatal(first)
	}
	a, b, z := first.Resolved["a"], first.Resolved["b"], first.Resolved["c"]
	f.edges[fixturePair(a, z)] = process.Edge{Source: a, Target: z, LinkType: "Unidirectional", Context: "other"}
	plan.EnsureEdges = nil
	target := "c"
	plan.ReplaceEdges = []process.GraphReplacement{{Source: "a", Context: "about", Target: &target}}
	report := c.ApplyGraph(ctx, scope, plan)
	if report.Status != "COMPLETED" || len(f.edges) != 1 || f.edges[fixturePair(a, z)].Context != "about" {
		t.Fatalf("%+v %+v", report, f.edges)
	}
	f.edges[fixturePair(a, b)] = process.Edge{Source: a, Target: b, LinkType: "Unidirectional", Context: "other"}
	plan.ReplaceEdges[0].Target = nil
	cleared := c.ApplyGraph(ctx, scope, plan)
	if cleared.Status != "COMPLETED" || len(f.edges) != 1 || f.edges[fixturePair(a, b)].Context != "other" {
		t.Fatalf("%+v %+v", cleared, f.edges)
	}
}

func TestGraphApplyGuardedDelete(t *testing.T) {
	f, c := newApplyFixture(t)
	ctx := context.Background()
	scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
	plan := applyPlan()
	first := c.ApplyGraph(ctx, scope, plan)
	if first.Status != "COMPLETED" {
		t.Fatal(first)
	}
	deletion := process.GraphPlan{Lookups: []process.GraphLookup{{Ref: "a", Type: "entity", Key: "a"}}, DeleteNodes: []process.GraphDeletion{{Ref: "a", IfNoOutgoingContext: "about"}}}
	guarded := c.ApplyGraph(ctx, scope, deletion)
	if guarded.Status != "COMPLETED" || f.nodes[first.Resolved["a"]] == nil {
		t.Fatalf("guard failed %+v", guarded)
	}
	delete(f.edges, fixturePair(first.Resolved["a"], first.Resolved["b"]))
	removed := c.ApplyGraph(ctx, scope, deletion)
	if removed.Status != "COMPLETED" || f.nodes[first.Resolved["a"]] != nil {
		t.Fatalf("delete failed %+v", removed)
	}
	writes := len(f.writes)
	replay := c.ApplyGraph(ctx, scope, deletion)
	if replay.Status != "COMPLETED" || len(f.writes) != writes {
		t.Fatalf("absent replay %+v", replay)
	}
}

func TestGraphApplyResumeEveryPhase(t *testing.T) {
	for _, phase := range []string{"content", "edge", "marker"} {
		t.Run(phase, func(t *testing.T) {
			f, c := newApplyFixture(t)
			ctx := context.Background()
			scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
			plan := applyPlan()
			plan.Markers = []process.GraphMarker{{Ref: "a", Content: "final marker"}}
			switch phase {
			case "content":
				f.fail = "POST /api/nodes/101/content"
			case "edge":
				f.fail = "POST /api/nodes/101/links"
			case "marker":
				initial := applyPlan()
				first := c.ApplyGraph(ctx, scope, initial)
				if first.Status != "COMPLETED" {
					t.Fatal(first)
				}
				f.fail = "POST /api/nodes/101/content"
			}
			failed := c.ApplyGraph(ctx, scope, plan)
			if failed.Status != "FAILED" || len(f.writes) == 0 {
				t.Fatalf("injection did not trigger %+v", failed)
			}
			if f.nodes[101]["content"] == "final marker" {
				t.Fatal("marker advanced after failed phase")
			}
			f.fail = ""
			resumed := c.ApplyGraph(ctx, scope, plan)
			if resumed.Status != "COMPLETED" || len(f.nodes) != 3 || len(f.edges) != 1 || f.nodes[101]["content"] != "final marker" {
				t.Fatalf("resume %+v nodes=%v edges=%v", resumed, f.nodes, f.edges)
			}
			writes := len(f.writes)
			again := c.ApplyGraph(ctx, scope, plan)
			if again.Status != "COMPLETED" || len(f.writes) != writes {
				t.Fatalf("marker replay wrote: %+v %v", again, f.writes[writes:])
			}
		})
	}
}

func TestGraphApplyDeletionUndeclaredNeighbourDenied(t *testing.T) {
	f, c := newApplyFixture(t)
	scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
	plan := applyPlan()
	first := c.ApplyGraph(context.Background(), scope, plan)
	if first.Status != "COMPLETED" {
		t.Fatal(first)
	}
	f.nodes[first.Resolved["b"]]["type"] = "undeclared"
	writes := len(f.writes)
	plan = process.GraphPlan{Lookups: []process.GraphLookup{{Ref: "a", Type: "entity", Key: "a"}}, DeleteNodes: []process.GraphDeletion{{Ref: "a", IfNoOutgoingContext: "derived-from"}}}
	report := c.ApplyGraph(context.Background(), scope, plan)
	if report.Status == "COMPLETED" || len(f.writes) != writes {
		t.Fatalf("foreign endpoint accepted %+v", report)
	}
}

func TestGraphApplyFeedbackFixtureTransport(t *testing.T) {
	f, c := newApplyFixture(t)
	ctx := context.Background()
	rows := [][3]string{
		{"customer", "Customer 90001 — Beispiel Personal GmbH", "yes"}, {"campaign", "Campaign 90011 — Lager Süd", "no"}, {"job", "Job 900101 — Lagermitarbeiter Staplerfahrer (m/w/d)", "yes"},
		{"job-category", "Job category 17 — SupplyChain / Logistics", "no"}, {"seniority", "Seniority 1 — Junior", "no"}, {"location", "Location de / bayern / gersthofen — Gersthofen (Bayern)", "no"}, {"region", "Region de / bayern — Bayern", "no"},
		{"applicant", "Applicant 9000001", "no"}, {"application", "Application 9000101", "no"}, {"suitability-band", "Suitability band 3 — High", "no"}, {"outcome", "Outcome 2 — Rejected", "no"}, {"feedback", "Feedback rating 9000101", "yes"},
		{"criterion-category", "Criterion category certificates", "no"}, {"criterion-category", "Criterion category location", "no"}, {"topic", "Topic certificates: staplerschein", "yes"}, {"topic", "Topic location: pendeldistanz", "yes"},
		{"fact", "Fact Customer 90001 | demand | certificates: staplerschein", "yes"}, {"fact", "Fact Job 900101 | demand | location: pendeldistanz", "yes"},
	}
	plan := process.GraphPlan{}
	scope := process.GraphWriteScope{Root: 7}
	types := map[string]bool{}
	for i, row := range rows {
		ref := fmt.Sprintf("N%d", i+1)
		key := strings.Split(row[1], " — ")[0]
		content := "synthetic " + key
		if i == 16 || i == 17 {
			content = "support=1"
		}
		plan.Nodes = append(plan.Nodes, process.GraphNode{Ref: ref, Type: row[0], Key: key, Name: row[1], Content: content, SkipEmbedding: row[2] != "yes"})
		if !types[row[0]] {
			scope.Types = append(scope.Types, row[0])
			types[row[0]] = true
		}
	}
	edges := [][3]string{{"N3", "belongs-to", "N1"}, {"N2", "belongs-to", "N1"}, {"N2", "targets", "N3"}, {"N3", "in-category", "N4"}, {"N3", "at-seniority", "N5"}, {"N3", "located-in", "N6"}, {"N6", "located-in", "N7"}, {"N9", "applies-to", "N3"}, {"N9", "submitted-by", "N8"}, {"N9", "sent-via", "N2"}, {"N9", "screened-as", "N10"}, {"N9", "reached", "N11"}, {"N12", "about", "N9"}, {"N17", "derived-from", "N12"}, {"N17", "applies-to", "N1"}, {"N17", "concerns", "N15"}, {"N15", "belongs-to", "N13"}, {"N18", "derived-from", "N12"}, {"N18", "applies-to", "N3"}, {"N18", "concerns", "N16"}, {"N16", "belongs-to", "N14"}}
	for _, e := range edges {
		plan.EnsureEdges = append(plan.EnsureEdges, process.GraphEdge{Source: e[0], Context: e[1], Target: e[2], LinkType: "Unidirectional"})
	}
	plan.Markers = []process.GraphMarker{{Ref: "N12", Content: "derivedFingerprint=A"}, {Ref: "N9", Content: "snapshotAt=2026-12-17T10:00:00Z"}}
	a := c.ApplyGraph(ctx, scope, plan)
	if a.Status != "COMPLETED" || len(f.nodes) != 19 || len(f.edges) != 21 || a.NodesCreated != 18 {
		t.Fatalf("A %+v nodes=%d edges=%d", a, len(f.nodes), len(f.edges))
	}
	for _, e := range plan.EnsureEdges {
		actual := f.edges[fixturePair(a.Resolved[e.Source], a.Resolved[e.Target])]
		if actual.Source != a.Resolved[e.Source] || actual.Target != a.Resolved[e.Target] || actual.Context != e.Context || actual.LinkType != "Unidirectional" {
			t.Fatalf("A edge mismatch %+v", actual)
		}
	}
	writes := len(f.writes)
	b := c.ApplyGraph(ctx, scope, plan)
	if b.Status != "COMPLETED" || len(f.writes) != writes {
		t.Fatalf("B %+v writes=%v", b, f.writes[writes:])
	}
	plan.Nodes = append(plan.Nodes, process.GraphNode{Ref: "interview", Type: "outcome", Key: "Outcome 4", Name: "Outcome 4 — Interview", SkipEmbedding: true})
	plan.EnsureEdges = append(plan.EnsureEdges[:11], plan.EnsureEdges[12:]...)
	interview := "interview"
	plan.ReplaceEdges = []process.GraphReplacement{{Source: "N9", Context: "reached", Target: &interview}}
	plan.Markers[1].Content = "snapshotAt=2026-12-18T09:00:00Z"
	changed := c.ApplyGraph(ctx, scope, plan)
	if changed.Status != "COMPLETED" || len(f.nodes) != 20 || len(f.edges) != 21 || changed.NodesCreated != 1 || changed.EdgesRemoved != 1 {
		t.Fatalf("C %+v", changed)
	}
	added := []process.GraphNode{{Ref: "job2", Type: "job", Key: "Job 900102", Name: "Job 900102 — Kommissionierer (m/w/d)"}, {Ref: "applicant2", Type: "applicant", Key: "Applicant 9000002", Name: "Applicant 9000002", SkipEmbedding: true}, {Ref: "application2", Type: "application", Key: "Application 9000102", Name: "Application 9000102", SkipEmbedding: true}, {Ref: "band2", Type: "suitability-band", Key: "Suitability band 2", Name: "Suitability band 2 — Medium", SkipEmbedding: true}, {Ref: "feedback2", Type: "feedback", Key: "Feedback rating 9000102", Name: "Feedback rating 9000102"}}
	plan.Nodes = append(plan.Nodes, added...)
	plan.Nodes[16].Content = "support=2"
	for _, e := range [][3]string{{"job2", "belongs-to", "N1"}, {"job2", "in-category", "N4"}, {"job2", "located-in", "N6"}, {"N2", "targets", "job2"}, {"application2", "applies-to", "job2"}, {"application2", "submitted-by", "applicant2"}, {"application2", "sent-via", "N2"}, {"application2", "screened-as", "band2"}, {"application2", "reached", "N11"}, {"feedback2", "about", "application2"}, {"N17", "derived-from", "feedback2"}} {
		plan.EnsureEdges = append(plan.EnsureEdges, process.GraphEdge{Source: e[0], Context: e[1], Target: e[2], LinkType: "Unidirectional"})
	}
	d := c.ApplyGraph(ctx, scope, plan)
	if d.Status != "COMPLETED" || d.NodesCreated != 5 || len(f.nodes) != 25 || len(f.edges) != 32 || f.nodes[a.Resolved["N17"]]["content"] != "support=2" {
		t.Fatalf("D %+v nodes=%d edges=%d", d, len(f.nodes), len(f.edges))
	}
}

func TestGraphApplyReadbackMismatchStopsMarkers(t *testing.T) {
	for _, mode := range []string{"type", "root", "content", "embedding"} {
		t.Run(mode, func(t *testing.T) {
			f, c := newApplyFixture(t)
			f.corrupt = mode
			plan := applyPlan()
			plan.Markers = []process.GraphMarker{{Ref: "a", Content: "final marker"}}
			report := c.ApplyGraph(context.Background(), process.GraphWriteScope{Root: 7, Types: []string{"entity"}}, plan)
			if report.Status != "UNKNOWN" || len(f.writes) != 1 || f.nodes[101]["content"] == "final marker" {
				t.Fatalf("readback accepted %+v writes=%v", report, f.writes)
			}
		})
	}
}

func TestGraphApplyCommittedCreateLostResponseReconciles(t *testing.T) {
	f, c := newApplyFixture(t)
	f.dropCreate = true
	report := c.ApplyGraph(context.Background(), process.GraphWriteScope{Root: 7, Types: []string{"entity"}}, applyPlan())
	if report.Status != "COMPLETED" || len(f.nodes) != 3 || report.NodesCreated != 2 {
		t.Fatalf("%+v nodes=%d", report, len(f.nodes))
	}
	creates := 0
	for _, write := range f.writes {
		if write == "POST /api/nodes" {
			creates++
		}
	}
	if creates != 2 {
		t.Fatalf("blind replay: %v", f.writes)
	}
}

type applyTransport func(*http.Request) (*http.Response, error)

func (f applyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGraphApplyLocalSerialization(t *testing.T) {
	_, c := newApplyFixture(t)
	base := c.httpClient.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var reads atomic.Int64
	c.httpClient.Transport = applyTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet && r.URL.Query().Get("id") == "7" {
			reads.Add(1)
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/nodes" {
			once.Do(func() { close(entered); <-release })
		}
		return base.RoundTrip(r)
	})
	scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
	done := make(chan process.GraphApplyReport, 2)
	go func() { done <- c.ApplyGraph(context.Background(), scope, applyPlan()) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first apply did not reach create")
	}
	secondStarted := make(chan struct{})
	go func() { close(secondStarted); done <- c.ApplyGraph(context.Background(), scope, applyPlan()) }()
	<-secondStarted
	select {
	case report := <-done:
		close(release)
		t.Fatalf("apply escaped blocked first mutation: %+v", report)
	case <-time.After(30 * time.Millisecond):
	}
	if reads.Load() != 1 {
		close(release)
		t.Fatal("second apply entered same-root client phase")
	}
	close(release)
	for i := 0; i < 2; i++ {
		select {
		case report := <-done:
			if report.Status != "COMPLETED" {
				t.Fatal(report)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("apply did not finish")
		}
	}
}

func TestGraphApplyNoopPreservesMetadata(t *testing.T) {
	f, c := newApplyFixture(t)
	ctx := context.Background()
	scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
	plan := applyPlan()
	first := c.ApplyGraph(ctx, scope, plan)
	if first.Status != "COMPLETED" {
		t.Fatal(first)
	}
	f.writes = nil
	plan.Nodes[0].SkipEmbedding = true
	changed := c.ApplyGraph(ctx, scope, plan)
	if changed.Status != "COMPLETED" || len(f.writes) != 1 || f.writes[0] != fmt.Sprintf("PATCH /api/nodes/%d", first.Resolved["a"]) {
		t.Fatalf("metadata update %+v %v", changed, f.writes)
	}
	f.writes = nil
	again := c.ApplyGraph(ctx, scope, plan)
	if again.Status != "COMPLETED" || len(f.writes) != 0 {
		t.Fatalf("metadata noop %+v %v", again, f.writes)
	}
}

func TestGraphApplyInterruptedMutationConverges(t *testing.T) {
	for _, after := range []bool{false, true} {
		for stop := 1; stop <= 7; stop++ {
			t.Run(fmt.Sprintf("after=%v/op=%d", after, stop), func(t *testing.T) {
				f, c := newApplyFixture(t)
				ctx := context.Background()
				scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
				plan := applyPlan()
				plan.Markers = []process.GraphMarker{{Ref: "a", Content: "final a"}, {Ref: "b", Content: "final b"}}
				base := c.httpClient.Transport
				if base == nil {
					base = http.DefaultTransport
				}
				attempts := 0
				triggered := false
				c.httpClient.Transport = applyTransport(func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodGet {
						attempts++
						if attempts == stop {
							triggered = true
							if !after {
								return nil, fmt.Errorf("synthetic pre-send interruption")
							}
							response, err := base.RoundTrip(r)
							if err != nil {
								return nil, err
							}
							_ = response.Body.Close()
							return nil, fmt.Errorf("synthetic dropped response")
						}
					}
					return base.RoundTrip(r)
				})
				interrupted := c.ApplyGraph(ctx, scope, plan)
				if !triggered {
					t.Fatalf("scenario did not interrupt: attempts=%d %+v", attempts, interrupted)
				}
				if interrupted.Status != "UNKNOWN" && interrupted.Status != "COMPLETED" && interrupted.Status != "FAILED" {
					t.Fatalf("unexpected result %+v", interrupted)
				}
				c.httpClient.Transport = base
				resumed := c.ApplyGraph(ctx, scope, plan)
				if resumed.Status != "COMPLETED" || len(f.nodes) != 3 || len(f.edges) != 1 || f.nodes[resumed.Resolved["a"]]["content"] != "final a" || f.nodes[resumed.Resolved["b"]]["content"] != "final b" {
					t.Fatalf("resume %+v nodes=%v edges=%v", resumed, f.nodes, f.edges)
				}
				writes := len(f.writes)
				again := c.ApplyGraph(ctx, scope, plan)
				if again.Status != "COMPLETED" || len(f.writes) != writes {
					t.Fatalf("replay %+v", again)
				}
			})
		}
	}
}

func TestGraphApplyEdgeReadbackStopsMarkers(t *testing.T) {
	for _, mode := range []string{"context", "type", "direction", "endpoint"} {
		t.Run(mode, func(t *testing.T) {
			f, c := newApplyFixture(t)
			f.corruptEdge = mode
			plan := applyPlan()
			plan.Markers = []process.GraphMarker{{Ref: "a", Content: "final marker"}}
			report := c.ApplyGraph(context.Background(), process.GraphWriteScope{Root: 7, Types: []string{"entity"}}, plan)
			if len(f.edges) != 1 || report.Status != "FAILED" || f.nodes[101]["content"] == "final marker" {
				t.Fatalf("bad edge accepted %+v", report)
			}
		})
	}
}

func TestGraphApplyStoredPairConflictBeforeWrites(t *testing.T) {
	f, c := newApplyFixture(t)
	scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
	plan := applyPlan()
	first := c.ApplyGraph(context.Background(), scope, plan)
	if first.Status != "COMPLETED" {
		t.Fatal(first)
	}
	key := fixturePair(first.Resolved["a"], first.Resolved["b"])
	edge := f.edges[key]
	edge.Source, edge.Target = edge.Target, edge.Source
	f.edges[key] = edge
	writes := len(f.writes)
	plan.Nodes[0].Content = "changed"
	report := c.ApplyGraph(context.Background(), scope, plan)
	if report.Status != "REJECTED" || len(f.writes) != writes {
		t.Fatalf("orientation conflict mutated graph %+v %v", report, f.writes[writes:])
	}
}

func TestGraphApplyDelayedCreateUnknownStopsWrites(t *testing.T) {
	f, c := newApplyFixture(t)
	base := c.httpClient.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	var pending *http.Request
	attempts := 0
	c.httpClient.Transport = applyTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/nodes" {
			attempts++
			body, _ := io.ReadAll(r.Body)
			pending = r.Clone(context.Background())
			pending.Body = io.NopCloser(bytes.NewReader(body))
			pending.GetBody = nil
			return nil, fmt.Errorf("synthetic pending create response lost")
		}
		return base.RoundTrip(r)
	})
	plan := applyPlan()
	plan.Markers = []process.GraphMarker{{Ref: "a", Content: "final marker"}}
	report := c.ApplyGraph(context.Background(), process.GraphWriteScope{Root: 7, Types: []string{"entity"}}, plan)
	if pending == nil || attempts != 1 || report.Status != "UNKNOWN" || len(report.Affected) != 1 || report.Affected[0].Root != 7 || report.Affected[0].Type != "entity" || report.Affected[0].Key != "a" || len(f.writes) != 0 {
		t.Fatalf("pending not held: %+v attempts=%d writes=%v", report, attempts, f.writes)
	}
	response, err := base.RoundTrip(pending)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if len(f.nodes) != 2 || len(f.writes) != 1 || f.nodes[101]["content"] == "final marker" || attempts != 1 {
		t.Fatalf("delayed effect or blind resend: %+v writes=%v", f.nodes, f.writes)
	}
}

func TestGraphApplyIncompleteDeleteReadbackCannotFinalize(t *testing.T) {
	for _, body := range []string{`{}`, `{"result":null}`, `{"result":[],"total":1}`} {
		t.Run(body, func(t *testing.T) {
			f, c := newApplyFixture(t)
			scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
			first := c.ApplyGraph(context.Background(), scope, applyPlan())
			if first.Status != "COMPLETED" {
				t.Fatal(first)
			}
			victim := first.Resolved["a"]
			path := fmt.Sprintf("/api/nodes/%d", victim)
			f.fail = "DELETE " + path
			base := c.httpClient.Transport
			if base == nil {
				base = http.DefaultTransport
			}
			attempted := false
			c.httpClient.Transport = applyTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodDelete && r.URL.Path == path {
					attempted = true
				}
				if attempted && r.Method == http.MethodGet && r.URL.Path == "/api/nodes" && r.URL.Query().Get("id") == fmt.Sprint(victim) {
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
				}
				return base.RoundTrip(r)
			})
			plan := process.GraphPlan{Nodes: []process.GraphNode{{Ref: "b", Type: "entity", Key: "b", Name: "b", Content: "b body"}}, Lookups: []process.GraphLookup{{Ref: "a", Type: "entity", Key: "a"}}, DeleteNodes: []process.GraphDeletion{{Ref: "a", IfNoOutgoingContext: "derived-from"}}, Markers: []process.GraphMarker{{Ref: "b", Content: "FINAL"}}}
			report := c.ApplyGraph(context.Background(), scope, plan)
			if !attempted || f.nodes[victim] == nil {
				t.Fatalf("scenario not reached: %+v", report)
			}
			if report.Status != "FAILED" || f.nodes[first.Resolved["b"]]["content"] == "FINAL" {
				t.Fatalf("incomplete deletion readback accepted: status=%s victimStillPresent=%v marker=%v writes=%v", report.Status, f.nodes[victim] != nil, f.nodes[first.Resolved["b"]]["content"], f.writes)
			}
		})
	}
}

func TestGraphApplyRequestCountIndependentOfUnrelatedGraph(t *testing.T) {
	baseline := [4]int{}
	for _, population := range []int{10, 1000} {
		for _, degree := range []int{0, 10, 100, 1000} {
			t.Run(fmt.Sprintf("population=%d/degree=%d", population, degree), func(t *testing.T) {
				f, c := newApplyFixture(t)
				for i := 0; i < population; i++ {
					id := int64(10000 + i)
					f.nodes[id] = map[string]any{"id": id, "rootNodeId": int64(7), "type": "entity", "name": fmt.Sprintf("unrelated %d", i), "content": "", "skipEmbedding": false}
				}
				f.nodes[102] = map[string]any{"id": int64(102), "rootNodeId": int64(7), "type": "entity", "name": "b", "content": "b body", "skipEmbedding": false}
				plan := applyPlan()
				for i := 0; i < degree; i++ {
					id := int64(20000 + i)
					f.edges[fixturePair(id, 102)] = process.Edge{Source: id, Target: 102, LinkType: "Unidirectional", Context: "unrelated"}
				}
				base := c.httpClient.Transport
				if base == nil {
					base = http.DefaultTransport
				}
				reads := 0
				requests := 0
				c.httpClient.Transport = applyTransport(func(r *http.Request) (*http.Response, error) {
					requests++
					if r.Method == http.MethodGet {
						reads++
					}
					return base.RoundTrip(r)
				})
				scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
				first := c.ApplyGraph(context.Background(), scope, plan)
				a := reads
				firstRequests := requests
				requests = 0
				reads = 0
				writes := len(f.writes)
				again := c.ApplyGraph(context.Background(), scope, plan)
				b := reads
				if first.Status != "COMPLETED" || first.NodesCreated != 1 || again.Status != "COMPLETED" || len(f.writes) != writes {
					t.Fatalf("%+v %+v", first, again)
				}
				if baseline == [4]int{} {
					baseline = [4]int{a, b, firstRequests, requests}
				}
				if baseline != [4]int{a, b, firstRequests, requests} {
					t.Fatalf("GET slope: got %d/%d baseline %v", a, b, baseline)
				}
				t.Logf("firstGET=%d replayGET=%d firstRequests=%d replayRequests=%d", a, b, firstRequests, requests)
			})
		}
	}
}

func TestGraphApplyOperatorSlotEdgeBeforeMarkers(t *testing.T) {
	f, c := newApplyFixture(t)
	scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
	plan := applyPlan()
	first := c.ApplyGraph(context.Background(), scope, plan)
	if first.Status != "COMPLETED" {
		t.Fatal(first)
	}
	key := fixturePair(first.Resolved["a"], first.Resolved["b"])
	edge := f.edges[key]
	edge.LinkType = "None"
	f.edges[key] = edge
	plan.EnsureEdges = nil
	plan.ReplaceEdges = []process.GraphReplacement{{Source: "a", Context: "about"}}
	plan.Markers = []process.GraphMarker{{Ref: "a", Content: "FINAL"}}
	report := c.ApplyGraph(context.Background(), scope, plan)
	if report.Status != "COMPLETED" || len(f.edges) != 0 || f.nodes[101]["content"] != "FINAL" {
		t.Fatalf("%+v", report)
	}
}

func TestGraphApplyFailureReportPreservesOperationKeyCause(t *testing.T) {
	for _, path := range []string{"POST /api/nodes", "POST /api/nodes/101/content"} {
		t.Run(path, func(t *testing.T) {
			f, c := newApplyFixture(t)
			f.fail = path
			r := c.ApplyGraph(context.Background(), process.GraphWriteScope{Root: 7, Types: []string{"entity"}}, applyPlan())
			expected := "FAILED"
			if path == "POST /api/nodes" {
				expected = "UNKNOWN"
			}
			if r.Status != expected || !strings.Contains(r.Error, "500") || !strings.Contains(r.Error, `key="a"`) || len(r.Operations) == 0 {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestGraphApplyDeleteFailureStillPresent(t *testing.T) {
	f, c := newApplyFixture(t)
	scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
	first := c.ApplyGraph(context.Background(), scope, applyPlan())
	if first.Status != "COMPLETED" {
		t.Fatal(first)
	}
	f.fail = "DELETE /api/nodes/101"
	p := process.GraphPlan{Nodes: []process.GraphNode{{Ref: "b", Type: "entity", Key: "b", Name: "b", Content: "b body"}}, Lookups: []process.GraphLookup{{Ref: "a", Type: "entity", Key: "a"}}, DeleteNodes: []process.GraphDeletion{{Ref: "a", IfNoOutgoingContext: "derived-from"}}, Markers: []process.GraphMarker{{Ref: "b", Content: "FINAL"}}}
	r := c.ApplyGraph(context.Background(), scope, p)
	if r.Status != "FAILED" || f.nodes[101] == nil || f.nodes[102]["content"] == "FINAL" {
		t.Fatalf("%+v", r)
	}
}

func TestGraphApplyDuplicateKeyUnknown(t *testing.T) {
	f, c := newApplyFixture(t)
	for _, id := range []int64{201, 202} {
		f.nodes[id] = map[string]any{"id": id, "rootNodeId": int64(7), "type": "entity", "name": "a", "content": "", "skipEmbedding": false}
	}
	r := c.ApplyGraph(context.Background(), process.GraphWriteScope{Root: 7, Types: []string{"entity"}}, applyPlan())
	if r.Status != "UNKNOWN" || len(r.Affected) != 1 || r.Affected[0].Key != "a" || len(r.Operations) != 1 || len(f.writes) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestGraphApplyRecoveredCreatePreservesOriginalCause(t *testing.T) {
	f, c := newApplyFixture(t)
	f.dropCreate = true
	f.corrupt = "embedding"
	r := c.ApplyGraph(context.Background(), process.GraphWriteScope{Root: 7, Types: []string{"entity"}}, applyPlan())
	if len(f.writes) != 1 || len(f.nodes) != 2 || r.Status != "UNKNOWN" {
		t.Fatalf("scenario not reached: %+v writes=%v", r, f.writes)
	}
	if !strings.Contains(r.Error, "500") || !strings.Contains(r.Error, `key="a"`) || !strings.Contains(r.Error, "create") || len(r.Operations) != 1 || !strings.Contains(r.Operations[0].Outcome, "500") {
		t.Fatalf("create error cause discarded after unique recovery: %+v", r)
	}
}
func TestGraphApplyDeletionAcknowledgedButStillPresentCannotFinalize(t *testing.T) {
	f, c := newApplyFixture(t)
	scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
	first := c.ApplyGraph(context.Background(), scope, applyPlan())
	if first.Status != "COMPLETED" {
		t.Fatal(first)
	}
	base := c.httpClient.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	attempted := false
	c.httpClient.Transport = applyTransport(func(r *http.Request) (*http.Response, error) {
		if attempted && r.Method == http.MethodGet && r.URL.Path == "/api/nodes" && r.URL.Query().Get("id") == "101" {
			data, _ := json.Marshal(map[string]any{"result": []any{f.nodes[101]}})
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(data))), Request: r}, nil
		}
		if r.Method == http.MethodDelete && r.URL.Path == "/api/nodes/101" {
			attempted = true
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
		}
		return base.RoundTrip(r)
	})
	p := process.GraphPlan{Nodes: []process.GraphNode{{Ref: "b", Type: "entity", Key: "b", Name: "b", Content: "b body"}}, Lookups: []process.GraphLookup{{Ref: "a", Type: "entity", Key: "a"}}, DeleteNodes: []process.GraphDeletion{{Ref: "a", IfNoOutgoingContext: "derived-from"}}, Markers: []process.GraphMarker{{Ref: "b", Content: "FINAL"}}}
	r := c.ApplyGraph(context.Background(), scope, p)
	if !attempted || f.nodes[101] == nil {
		t.Fatalf("scenario not reached: %+v", r)
	}
	if r.Status != "FAILED" || f.nodes[102]["content"] == "FINAL" {
		t.Fatalf("remaining node accepted after deletion ack: %+v marker=%v", r, f.nodes[102]["content"])
	}
}

func TestGraphApplyForeignRootTouchedEndpointsDenied(t *testing.T) {
	for _, operation := range []string{"delete", "replace"} {
		t.Run(operation, func(t *testing.T) {
			f, c := newApplyFixture(t)
			scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
			seed := c.ApplyGraph(context.Background(), scope, applyPlan())
			if seed.Status != "COMPLETED" {
				t.Fatal(seed)
			}
			f.nodes[int64(8)] = map[string]any{"id": int64(8), "type": "root", "name": "foreign root", "content": "", "skipEmbedding": true}
			f.nodes[seed.Resolved["b"]]["rootNodeId"] = int64(8)
			p := process.GraphPlan{Lookups: []process.GraphLookup{{Ref: "a", Type: "entity", Key: "a"}}}
			if operation == "delete" {
				p.DeleteNodes = []process.GraphDeletion{{Ref: "a", IfNoOutgoingContext: "derived-from"}}
			} else {
				p.ReplaceEdges = []process.GraphReplacement{{Source: "a", Context: "about"}}
			}
			writes := len(f.writes)
			report := c.ApplyGraph(context.Background(), scope, p)
			if report.Status != "FAILED" || len(f.writes) != writes || len(f.edges) != 1 || f.nodes[101] == nil || len(report.Operations) == 0 || !strings.Contains(report.Error, `key="a"`) {
				t.Fatalf("foreign-root operand accepted %+v writes=%v", report, f.writes[writes:])
			}
		})
	}
}
