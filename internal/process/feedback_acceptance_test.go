package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/process"
)

type feedbackHTTP struct {
	nodes         map[int64]map[string]any
	edges         map[[2]int64]process.Edge
	next          int64
	writes        []string
	contentWrites []int64
	reads         []url.Values
	listReply     func(url.Values, []map[string]any) map[string]any
	writeFault    func(*http.Request, int64) bool
}

func feedbackPair(a, b int64) [2]int64 {
	if a > b {
		a, b = b, a
	}
	return [2]int64{a, b}
}
func (f *feedbackHTTP) serve(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	id := int64(0)
	if len(parts) > 2 {
		id, _ = strconv.ParseInt(parts[2], 10, 64)
	}
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		if q.Get("fields") == "id,type,name,content,rootNodeId" {
			f.reads = append(f.reads, q)
		}
		selected := f.pathIDs(q.Get("path"))
		if r.URL.Path == "/api/nodes/links" {
			source, _ := strconv.ParseInt(q.Get("ids"), 10, 64)
			rows := []process.Edge{}
			for _, e := range f.edges {
				if e.Source == source || e.Target == source {
					rows = append(rows, e)
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"result": rows, "total": len(rows)})
			return
		}
		ids := []int64{}
		for k := range f.nodes {
			ids = append(ids, k)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		rows := []map[string]any{}
		for _, nodeID := range ids {
			n := f.nodes[nodeID]
			if selected != nil && !selected[nodeID] {
				continue
			}
			if q.Get("id") != "" && q.Get("id") != strconv.FormatInt(nodeID, 10) {
				continue
			}
			if q.Get("rootNodeId") != "" && fmt.Sprint(n["rootNodeId"]) != q.Get("rootNodeId") {
				continue
			}
			if q.Get("type") != "" && n["type"] != q.Get("type") {
				continue
			}
			names := q["name"]
			matches := len(names) == 0
			for _, pattern := range names {
				name := n["name"].(string)
				if name == pattern || strings.HasSuffix(pattern, "%") && strings.HasPrefix(name, strings.TrimSuffix(pattern, "%")) {
					matches = true
				}
			}
			if !matches {
				continue
			}
			copy := map[string]any{}
			for k, v := range n {
				copy[k] = v
			}
			if q.Get("query") != "" {
				copy["similarity"] = .001
			}
			rows = append(rows, copy)
		}
		total := len(rows)
		if q.Get("query") != "" {
			limit, _ := strconv.Atoi(q.Get("count"))
			if limit > 0 && len(rows) > limit {
				rows = rows[:limit]
			}
		}
		envelope := map[string]any{"result": rows, "total": total}
		if q.Get("fields") == "id,type,name,content,rootNodeId" && f.listReply != nil {
			envelope = f.listReply(q, rows)
		}
		json.NewEncoder(w).Encode(envelope)
		return
	}
	f.writes = append(f.writes, r.Method+" "+r.URL.Path)
	if f.writeFault != nil && f.writeFault(r, id) {
		w.WriteHeader(500)
		fmt.Fprint(w, "synthetic known write failure")
		return
	}
	switch {
	case r.Method == http.MethodPost && len(parts) == 2:
		n := map[string]any{}
		json.NewDecoder(r.Body).Decode(&n)
		f.next++
		n["id"] = f.next
		n["content"] = ""
		if _, ok := n["rootNodeId"]; !ok {
			n["rootNodeId"] = nil
		}
		if _, ok := n["skipEmbedding"]; !ok {
			n["skipEmbedding"] = false
		}
		f.nodes[f.next] = n
		json.NewEncoder(w).Encode(map[string]any{"id": f.next})
		return
	case r.Method == http.MethodPost && len(parts) == 4 && parts[3] == "content":
		raw, _ := io.ReadAll(r.Body)
		f.nodes[id]["content"] = string(raw)
		f.contentWrites = append(f.contentWrites, id)
	case r.Method == http.MethodPatch && len(parts) == 3:
		var ops []map[string]any
		json.NewDecoder(r.Body).Decode(&ops)
		for _, op := range ops {
			f.nodes[id][strings.TrimPrefix(op["path"].(string), "/")] = op["value"]
		}
	case r.Method == http.MethodPost && len(parts) == 4 && parts[3] == "links":
		var target int64
		json.NewDecoder(r.Body).Decode(&target)
		pair := feedbackPair(id, target)
		if _, exists := f.edges[pair]; !exists {
			f.edges[pair] = process.Edge{Source: id, Target: target, LinkType: r.URL.Query().Get("linkType"), Context: r.URL.Query().Get("context")}
		}
	case r.Method == http.MethodPatch && len(parts) == 5:
		target, _ := strconv.ParseInt(parts[4], 10, 64)
		pair := feedbackPair(id, target)
		e := f.edges[pair]
		var ops []map[string]any
		json.NewDecoder(r.Body).Decode(&ops)
		for _, op := range ops {
			if op["path"] == "/context" {
				e.Context = op["value"].(string)
			}
			if op["path"] == "/linkType" {
				e.LinkType = op["value"].(string)
			}
		}
		f.edges[pair] = e
	case r.Method == http.MethodDelete && len(parts) == 5:
		target, _ := strconv.ParseInt(parts[4], 10, 64)
		delete(f.edges, feedbackPair(id, target))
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
	fmt.Fprint(w, `{}`)
}

func (f *feedbackHTTP) pathIDs(path string) map[int64]bool {
	if path == "" {
		return nil
	}
	segments := regexp.MustCompile(`\[(?:[^"\]]|"(?:\\.|[^"\\])*")*\]`).FindAllString(path, -1)
	selected := map[int64]bool{}
	for index, segment := range segments {
		types := regexp.MustCompile(`type:([^,\]]+)`).FindStringSubmatch(segment)
		names := []string{}
		for _, encoded := range regexp.MustCompile(`"(?:\\.|[^"\\])*"`).FindAllString(segment, -1) {
			var name string
			_ = json.Unmarshal([]byte(encoded), &name)
			names = append(names, name)
		}
		next := map[int64]bool{}
		for id, n := range f.nodes {
			kind := n["type"].(string)
			if len(types) > 1 && !strings.Contains("|"+types[1]+"|", "|"+kind+"|") {
				continue
			}
			matches := len(names) == 0
			for _, name := range names {
				value := n["name"].(string)
				if value == name || strings.HasSuffix(name, "%") && strings.HasPrefix(value, strings.TrimSuffix(name, "%")) {
					matches = true
				}
			}
			if !matches {
				continue
			}
			connected := index == 0
			if index > 0 {
				for _, e := range f.edges {
					if e.Source == id && selected[e.Target] || e.Target == id && selected[e.Source] {
						connected = true
					}
				}
			}
			if connected {
				next[id] = true
			}
		}
		selected = next
	}
	return selected
}

type feedbackModel struct{ modelFunc }

func (m feedbackModel) ModelID() string { return "qwen3.8:27b" }

func (m feedbackModel) SelectModel(_ context.Context, name string) (completion.Model, error) {
	if name != "qwen3.8:27b" {
		return nil, fmt.Errorf("unexpected fixture model %s", name)
	}
	return m, nil
}

type feedbackObservedGraph struct {
	*divoid.Client
	plans []process.GraphPlan
}

func (g *feedbackObservedGraph) ApplyGraph(ctx context.Context, s process.GraphWriteScope, p process.GraphPlan) process.GraphApplyReport {
	g.plans = append(g.plans, p)
	return g.Client.ApplyGraph(ctx, s, p)
}

func feedbackFields(t *testing.T, n map[string]any) map[string]any {
	t.Helper()
	fields := map[string]any{}
	parts := strings.SplitN(n["content"].(string), "\nFields\n", 2)
	if len(parts) != 2 {
		t.Fatalf("no Fields: %v", n["name"])
	}
	for _, line := range strings.Split(parts[1], "\n") {
		p := strings.SplitN(line, ": ", 2)
		if len(p) != 2 || json.Unmarshal([]byte(p[1]), new(any)) != nil {
			t.Fatalf("invalid field %q", line)
		}
		var value any
		json.Unmarshal([]byte(p[1]), &value)
		fields[p[0]] = value
	}
	return fields
}
func TestFeedbackStructuralNativeFixtures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	blueprint := process.FeedbackStructuralFixture()
	if err := process.Validate(ctx, blueprint); err != nil {
		t.Fatal(err)
	}
	f := &feedbackHTTP{nodes: map[int64]map[string]any{}, edges: map[[2]int64]process.Edge{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	defer srv.Close()
	client := divoid.NewClient(srv.URL, "synthetic", srv.Client(), nil)
	pub, err := process.Import(ctx, client, blueprint)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := process.Load(ctx, client, process.Request{ProcessID: pub.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Hash == "" {
		t.Fatal("unhashed artifact")
	}
	python := process.FeedbackFixturePython(t)
	observed := &feedbackObservedGraph{Client: client}
	engine := &process.Engine{Graph: observed, Python: python, Model: feedbackModel{modelFunc(func(context.Context, completion.Request) (completion.Result, error) {
		return completion.Result{}, fmt.Errorf("unexpected setup completion")
	})}}
	setup := engine.Run(ctx, process.Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"snapshot": map[string]any{"setup": true}}})
	if setup.Status != "completed" || setup.Error != nil {
		t.Fatalf("setup %+v", setup)
	}
	var calls []struct {
		Call                     string         `json:"call"`
		Snapshot                 map[string]any `json:"snapshot"`
		Extracted                map[string]any `json:"extracted"`
		Nodes, Edges, ModelCalls int
	}
	raw, err := os.ReadFile("testdata/feedback/structural-calls.json")
	if err != nil || json.Unmarshal(raw, &calls) != nil {
		t.Fatal(err)
	}
	root := pub.Members["data_root"]
	for _, call := range calls {
		t.Run(call.Call, func(t *testing.T) {
			modelCalls := 0
			engine.Model = feedbackModel{modelFunc(func(_ context.Context, r completion.Request) (completion.Result, error) {
				modelCalls++
				raw, _ := json.Marshal(call.Extracted["rating"])
				if len(r.Tools) != 0 || !reflect.DeepEqual(r.Thinking, completion.NamedThinking("medium")) {
					t.Fatalf("invalid raw extraction request %+v", r)
				}
				return completion.Result{Text: string(raw), Thinking: r.Thinking}, nil
			})}
			before := len(f.writes)
			beforeContent := len(f.contentWrites)
			beforePlans := len(observed.plans)
			beforeReads := len(f.reads)
			response := engine.Run(ctx, process.Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"snapshot": call.Snapshot}})
			if response.Status != "completed" || response.Error != nil {
				t.Fatalf("call %s %+v", call.Call, response)
			}
			receipt := jsonNormalized(t, response.Output["receipt"]).(map[string]any)
			readTypes := []string{}
			for _, query := range f.reads[beforeReads:] {
				if query.Get("rootNodeId") != strconv.FormatInt(root, 10) || query.Has("query") || query.Has("queries") || query.Get("count") != "500" {
					t.Fatalf("nonmechanical read %v", query)
				}
				readTypes = append(readTypes, query.Get("type"))
				if query.Get("type") == "feedback" && (!strings.Contains(query.Get("path"), `name:"Feedback rating `) || !strings.Contains(query.Get("path"), `"Feedback override `)) {
					t.Fatalf("I3 path %v", query)
				}
				if query.Get("type") == "fact" && (!strings.Contains(query.Get("path"), `[type:fact,name:`) || strings.Contains(query.Get("path"), `/`)) {
					t.Fatalf("K path %v", query)
				}
			}
			wantReads := []string{"location-reference", "application"}
			if call.Call != "C-prime" {
				wantReads = append(wantReads, "feedback", "topic")
			}
			if call.ModelCalls > 0 {
				wantReads = append(wantReads, "fact")
			}
			if !reflect.DeepEqual(readTypes, wantReads) {
				t.Fatalf("read types %v want %v", readTypes, wantReads)
			}
			if receipt["llmCalls"] != float64(modelCalls) {
				t.Fatalf("LLM count receipt=%v actual=%d", receipt, modelCalls)
			}

			wantStatus := "completed"
			if call.Call == "C-prime" {
				wantStatus = "stale"
			}
			if receipt["status"] != wantStatus || modelCalls != call.ModelCalls {
				t.Fatalf("receipt=%v modelCalls=%d", receipt, modelCalls)
			}
			data := map[int64]map[string]any{}
			keys := map[string]map[string]any{}
			for id, n := range f.nodes {
				if fmt.Sprint(n["rootNodeId"]) == strconv.FormatInt(root, 10) && n["type"] != "location-reference" {
					data[id] = n
					key := strings.Split(n["name"].(string), " — ")[0]
					if keys[key] != nil {
						t.Fatalf("duplicate %s", key)
					}
					keys[key] = n
				}
			}
			edgeCount := 0
			for _, e := range f.edges {
				if data[e.Source] != nil || data[e.Target] != nil {
					edgeCount++
					if data[e.Source] == nil || data[e.Target] == nil || e.LinkType != "Unidirectional" || e.Context == "" {
						t.Fatalf("foreign/invalid edge %+v", e)
					}
				}
			}
			if len(data)+1 != call.Nodes || edgeCount != call.Edges {
				t.Fatalf("counts nodes=%d/%d edges=%d/%d receipt=%v", len(data)+1, call.Nodes, edgeCount, call.Edges, receipt)
			}
			if call.Call == "B" || call.Call == "C-prime" {
				if len(f.writes) != before {
					t.Fatalf("no-op mutated %v", f.writes[before:])
				}
			}
			if call.Call == "A" {
				assertFeedbackFixtureA(t, f, data, keys)
			}
			if call.Call == "F2" {
				assertFeedbackFinalFixture(t, f, data, keys)
			}
			if call.Call == "D" {
				fields := feedbackFields(t, keys["Fact Customer 90001 | demand | topic 92a638e4a28cb369"])
				if fields["support"] != nil || len(feedbackCommittedEvidence(t, f, keys["Fact Customer 90001 | demand | topic 92a638e4a28cb369"]["name"].(string))) != 2 {
					t.Fatal(fields)
				}
			}
			if call.Call == "C" || call.Call == "C-prime" {
				app := keys["Application 9000101"]
				if feedbackFields(t, app)["snapshotAt"] != "2026-12-18T09:00:00Z" {
					t.Fatal("snapshot regressed")
				}
			}
			if call.Call != "B" && call.Call != "C-prime" {
				writes := f.contentWrites[beforeContent:]
				if len(writes) == 0 || f.nodes[writes[len(writes)-1]]["type"] != "application" {
					t.Fatalf("application marker not last %v", writes)
				}
			}
			planBytes := 0
			if len(observed.plans) > beforePlans {
				raw, _ := json.Marshal(observed.plans[len(observed.plans)-1])
				planBytes = len(raw)
			}
			t.Logf("nodes=%d edges=%d graphMutations=%d fakeModelCalls=%d planBytes=%d artifactHash=%s", len(data)+1, edgeCount, len(f.writes)-before, modelCalls, planBytes, loaded.Hash)
		})
	}
}

func assertFeedbackFixtureA(t *testing.T, f *feedbackHTTP, data map[int64]map[string]any, keys map[string]map[string]any) {
	t.Helper()
	names := []string{"Customer 90001 — Beispiel Personal GmbH", "Campaign 90011 — Lager Süd", "Job 900101 — Lagermitarbeiter Staplerfahrer (m/w/d)", "Job category 17 — SupplyChain / Logistics", "Seniority 1 — Junior", "Location de / bayern / gersthofen — Gersthofen (Bayern)", "Region de / bayern — Bayern", "Applicant 9000001", "Application 9000101", "Suitability band 3 — High", "Outcome 2 — Rejected", "Feedback rating 9000101", "Criterion category certificates", "Criterion category location", "Topic certificates: staplerschein", "Topic location: pendeldistanz", "Fact Customer 90001 | demand | topic 92a638e4a28cb369", "Fact Job 900101 | demand | topic 5b33cc8223c4d37c"}
	byName := map[string]int64{}
	for id, n := range data {
		byName[n["name"].(string)] = id
		fields := feedbackFields(t, n)
		if len(fields) == 0 {
			t.Fatal(n)
		}
	}
	for _, name := range names {
		if byName[name] == 0 {
			t.Fatalf("missing exact name %s", name)
		}
	}
	edgeRows := [][3]int{{2, 0, 0}, {1, 0, 0}, {1, 2, 1}, {2, 3, 2}, {2, 4, 3}, {2, 5, 4}, {5, 6, 4}, {8, 2, 5}, {8, 7, 6}, {8, 1, 7}, {8, 9, 8}, {8, 10, 9}, {11, 8, 10}, {16, 11, 11}, {16, 0, 5}, {16, 14, 12}, {14, 12, 0}, {17, 11, 11}, {17, 2, 5}, {17, 15, 12}, {15, 13, 0}}
	verbs := []string{"belongs-to", "targets", "in-category", "at-seniority", "located-in", "applies-to", "submitted-by", "sent-via", "screened-as", "reached", "about", "derived-from", "concerns"}
	expected := map[[2]int64]process.Edge{}
	for _, row := range edgeRows {
		source, target := byName[names[row[0]]], byName[names[row[1]]]
		expected[feedbackPair(source, target)] = process.Edge{Source: source, Target: target, LinkType: "Unidirectional", Context: verbs[row[2]]}
	}
	actual := map[[2]int64]process.Edge{}
	for key, e := range f.edges {
		if data[e.Source] != nil {
			actual[key] = e
		}
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("edge set actual=%v expected=%v", actual, expected)
	}
	statements := map[string]string{
		"Fact Customer 90001 | demand | topic 92a638e4a28cb369": "Beispiel Personal GmbH verlangt für alle Lagerjobs zwingend einen gültigen Staplerschein.",
		"Fact Job 900101 | demand | topic 5b33cc8223c4d37c":     "Für den Job „Lagermitarbeiter Staplerfahrer (m/w/d)\" bei Beispiel Personal GmbH darf die Anfahrt höchstens 30 km betragen, weil im Schichtbetrieb gearbeitet wird.",
	}
	for key, statement := range statements {
		fields := feedbackFields(t, keys[key])
		if strings.TrimSpace(strings.Split(keys[key]["content"].(string), "\nFields\n")[0]) != statement || fields["support"] != nil || !reflect.DeepEqual(feedbackCommittedEvidence(t, f, key), []any{"Feedback rating 9000101@2026-12-10T08:15:00Z"}) {
			t.Fatal(fields)
		}
	}
}

func TestFeedbackPublicationSharesOnlyPinnedMemoryRoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := &feedbackHTTP{nodes: map[int64]map[string]any{}, edges: map[[2]int64]process.Edge{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	defer srv.Close()
	client := divoid.NewClient(srv.URL, "synthetic", srv.Client(), nil)
	root, err := client.CreateProcessNode(ctx, "memory-root", "Feedback memory (mamgo)")
	if err != nil {
		t.Fatal(err)
	}
	body := "Feedback memory (mamgo)"
	if err := client.SetProcessTextContent(ctx, root, body); err != nil {
		t.Fatal(err)
	}
	baseline := len(f.writes)
	used := map[int64]bool{}
	for i := 0; i < 3; i++ {
		blueprint := process.FeedbackStructuralFixture()
		blueprint.Name = fmt.Sprintf("Shared root fixture %d", i)
		publication, err := process.ImportFeedback(ctx, client, blueprint, process.FeedbackMemoryRoot{ID: root, SHA256: process.Hash(body)})
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := process.Load(ctx, client, process.Request{ProcessID: publication.ProcessID})
		if err != nil {
			t.Fatal(err)
		}
		if publication.Members["data_root"] != root || used[publication.ProcessID] {
			t.Fatalf("publication %+v", publication)
		}
		for symbol, id := range publication.Members {
			if symbol != "data_root" {
				if used[id] {
					t.Fatalf("member reused %s=%d", symbol, id)
				}
				used[id] = true
			}
		}
		used[publication.ProcessID] = true
		pinned := false
		for _, member := range snapshot.Definition.Members {
			if member.ID == root {
				pinned = member.SHA256 == process.Hash(body)
			}
		}
		if !pinned {
			t.Fatal("root not pinned")
		}
	}
	for _, write := range f.writes[baseline:] {
		if write == fmt.Sprintf("POST /api/nodes/%d/content", root) || write == fmt.Sprintf("PATCH /api/nodes/%d", root) {
			t.Fatal("root changed", write)
		}
	}
	for _, edge := range f.edges {
		if edge.Source == root || edge.Target == root {
			t.Fatal("root acquired edge", edge)
		}
	}
	if f.nodes[root]["content"] != body {
		t.Fatal("root body changed")
	}
	for _, mode := range []string{"bad-pin", "bad-body", "bad-name", "extra-root", "root-edge"} {
		t.Run(mode, func(t *testing.T) {
			blueprint := process.FeedbackStructuralFixture()
			pin := process.FeedbackMemoryRoot{ID: root, SHA256: process.Hash(body)}
			switch mode {
			case "bad-pin":
				pin.SHA256 = process.Hash("wrong")
			case "bad-body":
				for i := range blueprint.Nodes {
					if blueprint.Nodes[i].Symbol == "data_root" {
						blueprint.Nodes[i].Body = "wrong"
					}
				}
			case "bad-name":
				for i := range blueprint.Nodes {
					if blueprint.Nodes[i].Symbol == "data_root" {
						blueprint.Nodes[i].Name = "wrong"
					}
				}
			case "extra-root":
				blueprint.Nodes = append(blueprint.Nodes, process.DraftNode{Symbol: "other_root", Type: "memory-root", Name: "other", Body: "other"})
			case "root-edge":
				blueprint.Edges = append(blueprint.Edges, process.DraftEdge{From: "data_root", To: "start", Default: true})
			}
			before := len(f.writes)
			_, err := process.ImportFeedback(ctx, client, blueprint, pin)
			if err == nil || len(f.writes) != before {
				t.Fatalf("refusal=%v writes=%v", err, f.writes[before:])
			}
		})
	}
}

func TestFeedbackFixtureExportPreservesPinnedSharedRoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g, p := authored(t, process.FeedbackStructuralFixture())
	snapshot, err := process.Load(ctx, g, process.Request{ProcessID: p.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	exported, provenance, err := process.Export(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	root := p.Members["data_root"]
	rootSymbol := ""
	for symbol, entry := range provenance {
		if entry.Node == root {
			rootSymbol = symbol
		}
	}
	if rootSymbol == "" {
		t.Fatal("root provenance missing")
	}
	for i := range exported.Nodes {
		if exported.Nodes[i].Symbol == rootSymbol {
			exported.Nodes[i].Symbol = "data_root"
		}
	}

	for i := range exported.Nodes {
		if body, ok := exported.Nodes[i].Body.(map[string]any); ok {
			encoded, _ := json.Marshal(body)
			encoded = []byte(strings.ReplaceAll(string(encoded), `"nodeRef":"`+rootSymbol+`"`, `"nodeRef":"data_root"`))
			json.Unmarshal(encoded, &body)
			exported.Nodes[i].Body = body
		}
	}
	publication, err := process.ImportFeedback(ctx, g, exported, process.FeedbackMemoryRoot{ID: root, SHA256: process.Hash("Feedback memory (mamgo)")})
	if err != nil {
		t.Fatal(err)
	}
	round, err := process.Load(ctx, g, process.Request{ProcessID: publication.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	if publication.Members["data_root"] != root || round.Hash == "" {
		t.Fatal("shared root lost")
	}
}

func assertFeedbackFinalFixture(t *testing.T, f *feedbackHTTP, data map[int64]map[string]any, keys map[string]map[string]any) {
	t.Helper()
	var expected struct {
		Statements map[string]string                                    `json:"statements"`
		Names      []string                                             `json:"names"`
		Edges      []struct{ Source, Context, Target, LinkType string } `json:"edges"`
	}
	raw, err := os.ReadFile("testdata/feedback/expected-final.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	names := []string{}
	actual := []string{}
	embedded := map[string]bool{"customer": true, "job": true, "feedback": true, "fact": true, "topic": true}
	required := map[string][]string{
		"customer": {"customerId", "name"}, "campaign": {"campaignId", "name", "customerId"}, "job": {"jobId", "title", "language", "mgoCategory", "seniority", "expertise", "latitude", "longitude", "city", "state", "country", "postalCode", "targetProfileFingerprint", "targetProfileCounts"}, "job-category": {"value", "label"}, "seniority": {"value", "label"}, "location": {"country", "state", "city"}, "region": {"country", "state"}, "applicant": {"applicantId"}, "application": {"applicationId", "created", "snapshotAt"}, "suitability-band": {"value", "label"}, "outcome": {"value", "label"}, "feedback": {"kind", "rating", "text", "derivedFingerprint", "extractionVersion", "factOutcome", "evidenceAt", "jobId", "campaignId", "customerId", "derivations", "pending"}, "criterion-category": {"name", "description"}, "topic": {"category", "subject"}, "fact": {"polarity", "scope", "category", "topic", "extractionVersion"},
	}
	for _, n := range data {
		names = append(names, n["name"].(string))
		kind := n["type"].(string)
		if n["skipEmbedding"] != !embedded[kind] {
			t.Fatalf("embedding %s=%v", n["name"], n["skipEmbedding"])
		}
		fields := feedbackFields(t, n)
		if kind == "criterion-category" && fields["description"] != expectedFeedbackCategories[fields["name"].(string)] {
			t.Fatalf("category description %v", fields)
		}
		for _, key := range required[kind] {
			if _, ok := fields[key]; !ok {
				t.Fatalf("missing %s.%s", n["name"], key)
			}
		}
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, expected.Names) {
		t.Fatalf("final names %v", names)
	}
	for _, e := range f.edges {
		if data[e.Source] != nil {
			source := strings.Split(data[e.Source]["name"].(string), " — ")[0]
			target := strings.Split(data[e.Target]["name"].(string), " — ")[0]
			actual = append(actual, source+">"+e.Context+">"+target+">"+e.LinkType)
		}
	}
	want := []string{}
	for _, e := range expected.Edges {
		want = append(want, e.Source+">"+e.Context+">"+e.Target+">"+e.LinkType)
	}
	sort.Strings(actual)
	sort.Strings(want)
	if !reflect.DeepEqual(actual, want) {
		t.Fatalf("final edges actual=%v expected=%v", actual, want)
	}
	evidenceJobs := map[string]int{}
	for _, e := range f.edges {
		if data[e.Source] != nil && data[e.Source]["type"] == "fact" && e.Context == "derived-from" {
			evidenceJobs[data[e.Source]["name"].(string)]++
		}
	}
	for key, n := range keys {
		if n["type"] == "fact" {
			fields := feedbackFields(t, n)
			evidence := feedbackCommittedEvidence(t, f, key)
			if strings.TrimSpace(strings.Split(n["content"].(string), "\nFields\n")[0]) != expected.Statements[key] {
				t.Fatalf("stored statement %s: got=%q want=%q", key, fields["statement"], expected.Statements[key])
			}
			if fields["support"] != nil || len(evidence) != evidenceJobs[key] {
				t.Fatalf("support disagreement %s", key)
			}
		}
	}
	job := feedbackFields(t, keys["Job 900103"])
	if job["state"] != "Nordrhein-Westfalen" || job["expertise"] != float64(2) || job["latitude"] != 50.9375 || job["longitude"] != 6.9603 {
		t.Fatal(job)
	}
}

func TestFeedbackPublicationRefusesRootDriftWithoutRootWrites(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := &feedbackHTTP{nodes: map[int64]map[string]any{7: {"id": int64(7), "type": "memory-root", "name": "Feedback memory (mamgo)", "content": "Feedback memory (mamgo)"}}, edges: map[[2]int64]process.Edge{}, next: 7}
	reads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Query().Get("id") == "7" {
			reads++
			if reads == 3 {
				f.nodes[7]["content"] = "changed externally"
			}
		}
		f.serve(w, r)
	}))
	defer srv.Close()
	client := divoid.NewClient(srv.URL, "synthetic", srv.Client(), nil)
	publication, err := process.ImportFeedback(ctx, client, process.FeedbackStructuralFixture(), process.FeedbackMemoryRoot{ID: 7, SHA256: process.Hash("Feedback memory (mamgo)")})
	if err == nil || !strings.Contains(err.Error(), "changed during publication") || reads != 3 {
		t.Fatalf("drift err=%v reads=%d", err, reads)
	}
	for _, write := range f.writes {
		if strings.Contains(write, "/api/nodes/7/") || write == "PATCH /api/nodes/7" {
			t.Fatal("root mutated", write)
		}
	}
	var failure *process.FeedbackPublicationFailure
	if !errors.As(err, &failure) || failure.UncertainAllocation || len(failure.CreatedNodes) != len(f.nodes)-1 || publication.ProcessID <= 0 {
		t.Fatalf("missing allocation ledger publication=%+v failure=%+v", publication, failure)
	}
	known := append([]int64(nil), failure.CreatedNodes...)
	actual := []int64{}
	for id := range f.nodes {
		if id != 7 {
			actual = append(actual, id)
		}
	}
	sort.Slice(known, func(i, j int) bool { return known[i] < known[j] })
	sort.Slice(actual, func(i, j int) bool { return actual[i] < actual[j] })
	if !reflect.DeepEqual(known, actual) {
		t.Fatalf("known allocation IDs=%v actual fresh IDs=%v", known, actual)
	}
	if f.nodes[7]["content"] != "changed externally" {
		t.Fatal("external change overwritten")
	}
}

func TestFeedbackPublicationAmbiguousCreateKeepsReconciliationSignal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := &feedbackHTTP{nodes: map[int64]map[string]any{7: {"id": int64(7), "type": "memory-root", "name": "Feedback memory (mamgo)", "content": "Feedback memory (mamgo)"}}, edges: map[[2]int64]process.Edge{}, next: 7}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/nodes" {
			var n map[string]any
			json.NewDecoder(r.Body).Decode(&n)
			f.next++
			n["id"] = f.next
			f.nodes[f.next] = n
			w.WriteHeader(500)
			return
		}
		f.serve(w, r)
	}))
	defer srv.Close()
	client := divoid.NewClient(srv.URL, "synthetic", srv.Client(), nil)
	publication, err := process.ImportFeedback(ctx, client, process.FeedbackStructuralFixture(), process.FeedbackMemoryRoot{ID: 7, SHA256: process.Hash("Feedback memory (mamgo)")})
	var failure *process.FeedbackPublicationFailure
	if !errors.As(err, &failure) || !failure.UncertainAllocation || len(failure.CreatedNodes) != 0 || publication.ProcessID != 0 || len(f.nodes) != 2 {
		t.Fatalf("ambiguous create publication=%+v failure=%+v nodes=%d", publication, failure, len(f.nodes))
	}
	if !strings.Contains(err.Error(), "500") {
		t.Fatal("cause lost", err)
	}
}

func TestFeedbackIngestFreshRootPortableAssets(t *testing.T) {
	t.Parallel()
	for _, blueprint := range []process.Blueprint{process.FeedbackStructuralFixture(), process.FeedbackSetup(), process.FeedbackIngest()} {
		if err := process.Validate(context.Background(), blueprint); err != nil {
			t.Fatal(err)
		}
		for _, node := range blueprint.Nodes {
			if node.Type == "process-tool" && node.Body.(map[string]any)["builtin"] == "recall" {
				t.Fatal("mechanical recall remains")
			}
		}
		exportRoundTrip(t, blueprint)
	}
}
