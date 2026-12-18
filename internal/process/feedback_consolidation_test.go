package process

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func TestFeedbackConsolidationDomain(t *testing.T) {
	t.Parallel()
	source := feedbackConsolidationSource() + "\n" + exampleText("artifacts/feedback-consolidation-test.py")
	command := exec.Command("python3", "-c", source)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	t.Log(string(output))
}

func TestFeedbackConsolidationAssembly(t *testing.T) {
	t.Parallel()
	b := FeedbackConsolidation()
	if err := Validate(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	for _, n := range b.Nodes {
		if s, ok := n.Body.(Step); ok && s.Kind == "judgement" {
			if len(s.Tools) != 0 || s.Model != "" {
				t.Fatalf("unexpected tools/model: %+v", s)
			}
		}
	}
}

type consolidationGraph struct {
	*draftGraph
	rows      map[string][]GraphListNode
	plans     []GraphPlan
	edges     map[string]bool
	failAt    int
	unknownAt int
	queries   []GraphListQuery
}

func (g *consolidationGraph) ListGraph(_ context.Context, _ GraphReadScope, q GraphListQuery) (GraphListResult, error) {
	if err := g.prepareCommittedFixture(); err != nil {
		return GraphListResult{}, err
	}
	g.queries = append(g.queries, q)
	key := q.Type
	if q.Type == "fact" {
		key = "customerFacts"
		if q.Path != nil && strings.Contains(*q.Path, "[type:job]") {
			key = "jobFacts"
		}
		if q.Path != nil && strings.Contains(*q.Path, "[type:campaign]") {
			key = "campaignFacts"
		}
	}
	nodes := g.rows[key]
	if nodes == nil {
		nodes = []GraphListNode{}
	}
	return GraphListResult{Nodes: nodes, Count: len(nodes)}, nil
}
func (g *consolidationGraph) ApplyGraph(_ context.Context, _ GraphWriteScope, p GraphPlan) GraphApplyReport {
	g.plans = append(g.plans, p)
	for _, n := range p.Nodes {
		body := n.Content
		for _, marker := range p.Markers {
			if marker.Ref == n.Ref {
				body = marker.Content
			}
		}
		row := GraphListNode{ID: int64(900 + len(g.rows[n.Type])), Type: n.Type, Name: n.Name, Content: body}
		found := false
		for i, old := range g.rows[n.Type] {
			if strings.Split(old.Name, " — ")[0] == n.Key {
				row.ID = old.ID
				g.rows[n.Type][i] = row
				found = true
				break
			}
		}
		if !found {
			g.rows[n.Type] = append(g.rows[n.Type], row)
		}
	}

	if g.edges == nil {
		g.edges = map[string]bool{}
	}
	refs := map[string]string{}
	for _, n := range p.Nodes {
		refs[n.Ref] = n.Key
	}
	for _, n := range p.Lookups {
		refs[n.Ref] = n.Key
	}
	for _, e := range p.EnsureEdges {
		g.edges[refs[e.Source]+"\n"+e.Context+"\n"+refs[e.Target]] = true
	}
	for _, e := range p.RemoveEdges {
		delete(g.edges, refs[e.Source]+"\n"+e.Context+"\n"+refs[e.Target])
	}
	for _, e := range p.ReplaceEdges {
		for key := range g.edges {
			if strings.HasPrefix(key, refs[e.Source]+"\n"+e.Context+"\n") && (e.Target == nil || key != refs[e.Source]+"\n"+e.Context+"\n"+refs[*e.Target]) {
				delete(g.edges, key)
			}
		}
	}
	for _, d := range p.DeleteNodes {
		key := refs[d.Ref]
		for kind, rows := range g.rows {
			kept := []GraphListNode{}
			for _, row := range rows {
				if strings.Split(row.Name, " — ")[0] != key {
					kept = append(kept, row)
				}
			}
			g.rows[kind] = kept
		}
		for edge := range g.edges {
			if strings.HasPrefix(edge, key+"\n") || strings.HasSuffix(edge, "\n"+key) {
				delete(g.edges, edge)
			}
		}
	}

	if g.unknownAt > 0 && len(g.plans) == g.unknownAt {
		return GraphApplyReport{Status: "UNKNOWN", Error: "synthetic lost result"}
	}
	if g.failAt > 0 && len(g.plans) == g.failAt {
		return GraphApplyReport{Status: "FAILED", Error: "synthetic interruption"}
	}
	return GraphApplyReport{Status: "COMPLETED", Resolved: map[string]int64{}, Operations: []GraphOperation{}}
}
func TestFeedbackConsolidationNativeRepairReplay(t *testing.T) {
	t.Parallel()
	for _, terminal := range []bool{false, true} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			p := sandboxPython(t)
			b := FeedbackConsolidation()
			g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{
				"customer":           {{ID: 99, Type: "customer", Name: "Customer 9 — Synthetic customer", Content: "Synthetic\n\nFields\ncustomerId: 9\nname: \"Synthetic customer\""}},
				"location-reference": {{ID: 100, Type: "location-reference", Name: "Location reference", Content: `{"referenceVersion":"test","areas":[],"stateAliases":{}}`}},
				"customerFacts":      {{ID: 101, Type: "fact", Name: "Fact Customer 9 | demand | skills: test", Content: "Synthetic\n\nFields\nstatement: \"Eine belegte Anforderung.\"\npolarity: \"demand\"\ncategory: \"skills\"\ntopic: \"test\"\nscope: \"customer\"\nsupport: 1\nlatestEvidenceAt: \"2026-12-17T00:00:00Z\"\nevidence: [\"Feedback rating 1@2026-12-17T00:00:00Z\"]"}},
			}}
			second := g.rows["customerFacts"][0]
			second.ID = 102
			second.Name = "Fact Customer 9 | demand | skills: second"
			second.Content = strings.Replace(second.Content, `topic: "test"`, `topic: "second"`, 1)
			g.rows["customerFacts"] = append(g.rows["customerFacts"], second)
			pub, err := Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			var measuredMessages []int
			model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
				calls++
				measuredMessages = append(measuredMessages, len(mustConsolidationJSON(r.Messages)))
				var input struct {
					Input struct {
						Facts []map[string]any `json:"facts"`
					} `json:"input"`
				}
				_ = json.Unmarshal([]byte(r.Messages[1].Content), &input)
				for _, fact := range input.Input.Facts {
					if fact["support"] != float64(1) {
						t.Fatalf("R7dedup support=%v", fact["support"])
					}
				}

				if len(r.Tools) != 0 {
					t.Fatal("tools offered")
				}
				if !reflect.DeepEqual(r.Thinking, completion.NamedThinking("medium")) {
					t.Fatalf("thinking=%+v", r.Thinking)
				}
				text := `{"checks":[{"category":"skills","check":"Prüfe die Anforderung.","strength":"must","basis":["f0","f1"]}],"omitted":[]}`
				if calls == 1 || terminal {
					text = `{"checks":[{"category":"skills","check":"Prüfe.","strength":"must","basis":["f0"]}],"omitted":[]}`
				}
				return completion.Result{Text: text}, nil
			})
			engine := &Engine{Graph: g, Python: p, Model: consolidationConfiguredModel{model}}
			result := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
			assertConsolidationCustomerReceiptRows(t, result.Output)
			rows := consolidationMeasurementRows(t, result.Output)
			if len(rows) != 1 || rows[0][2] != 0 || rows[0][3] != 2 || rows[0][6] != max(measuredMessages[0], measuredMessages[1]) {
				t.Fatalf("actual stage metrics=%v messages=%v", rows, measuredMessages)
			}
			if terminal {
				if rows[0][9] != -1 || rows[0][4] != 0 {
					t.Fatal(rows)
				}
			} else if rows[0][9] != 2 || rows[0][4] != 1 {
				t.Fatal(rows)
			}

			if result.Status != "completed" || result.Error != nil {
				t.Fatalf("run=%+v calls=%d plans=%d", result, calls, len(g.plans))
			}
			for _, trace := range result.Trace {
				if trace.Kind == "judgement" && (trace.Model != "qwen3.8:27b" || trace.ModelSource != "configured") {
					t.Fatalf("model provenance %s/%s", trace.Model, trace.ModelSource)
				}
			}
			if calls != 2 || len(g.plans) != 1 {
				t.Fatalf("calls=%d plans=%d", calls, len(g.plans))
			}
			marker := strings.Contains(g.plans[0].Markers[0].Content, `extractOutcome: "contract-failure"`)
			if marker != terminal {
				t.Fatalf("marker=%v terminal=%v", marker, terminal)
			}
			g.plans = nil
			calls = 0
			replay := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
			assertConsolidationCustomerReceiptRows(t, replay.Output)
			if len(consolidationMeasurementRows(t, replay.Output)) != 0 {
				t.Fatal("no-call outcome retained stage metrics")
			}
			if replay.Status != "completed" || calls != 0 {
				t.Fatalf("replay=%+v calls=%d", replay, calls)
			}
			if len(g.plans) != 0 {
				t.Fatal("unchanged replay applied a plan")
			}
			previous := g.rows["insight"][0].Content
			g.rows["customer"][0].Content = "Synthetic\n\nFields\ncustomerId: 9\nname: \"Renamed customer\""
			renamed := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
			assertConsolidationCustomerReceiptRows(t, renamed.Output)
			if len(consolidationMeasurementRows(t, renamed.Output)) != 0 {
				t.Fatal("no-call outcome retained stage metrics")
			}
			if renamed.Status != "completed" || calls != 0 || len(g.plans) != 1 {
				t.Fatalf("relabel error=%v calls=%d plans=%d", renamed.Error, calls, len(g.plans))
			}
			if len(g.plans[0].EnsureEdges) != 0 || len(g.plans[0].RemoveEdges) != 0 || !strings.Contains(g.rows["insight"][0].Content, "Renamed customer") {
				t.Fatal("relabel content/edges")
			}
			oldFields := map[string]any{}
			newFields := map[string]any{}
			for _, pair := range []struct {
				text   string
				target map[string]any
			}{{previous, oldFields}, {g.rows["insight"][0].Content, newFields}} {
				for _, line := range strings.Split(strings.Split(pair.text, "\nFields\n")[1], "\n") {
					k, v, ok := strings.Cut(line, ": ")
					if ok {
						var value any
						_ = json.Unmarshal([]byte(v), &value)
						pair.target[k] = value
					}
				}
			}
			for _, field := range []string{"inputFingerprint", "consolidatedAt", "extractOutcome"} {
				if !reflect.DeepEqual(oldFields[field], newFields[field]) {
					t.Fatalf("relabel changed %s", field)
				}
			}

			g.plans = nil
			g.rows["customer"][0].Content = "Synthetic\n\nFields\ncustomerId: 9\nname: \"   \""
			missing := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
			assertConsolidationCustomerReceiptRows(t, missing.Output)
			if len(consolidationMeasurementRows(t, missing.Output)) != 0 {
				t.Fatal("no-call outcome retained stage metrics")
			}
			if missing.Status != "completed" || calls != 0 || len(g.plans) != 1 || !strings.Contains(g.rows["insight"][0].Content, `customerLabelSource: "fallback"`) || !strings.Contains(g.rows["insight"][0].Name, "Kunde 9") {
				t.Fatalf("fallback error=%v calls=%d plans=%d", missing.Error, calls, len(g.plans))
			}

		})
	}
}

func TestFeedbackConsolidationNativeStaged(t *testing.T) {
	t.Parallel()
	p := sandboxPython(t)
	b := FeedbackConsolidation()
	g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{
		"customer":           {{ID: 99, Type: "customer", Name: "Customer 9 — Synthetic customer", Content: "Synthetic\n\nFields\ncustomerId: 9\nname: \"Synthetic customer\""}},
		"location-reference": {{ID: 100, Type: "location-reference", Name: "Location reference", Content: `{"referenceVersion":"test","areas":[],"stateAliases":{}}`}}}}
	fields := func(v map[string]any) string {
		out := "Synthetic\n\nFields\n"
		for k, value := range v {
			raw, _ := json.Marshal(value)
			out += k + ": " + string(raw) + "\n"
		}
		return out
	}
	for i := 0; i < 80; i++ {
		topic := "large"
		if i == 0 {
			topic = "other"
		}
		if i == 1 || i == 2 {
			topic = "contradiction"
		}
		polarity := "demand"
		if i == 2 {
			polarity = "acceptance"
		}
		key := fmt.Sprintf("Fact Job %d | %s | skills: %s", i, polarity, topic)
		g.rows["jobFacts"] = append(g.rows["jobFacts"], GraphListNode{ID: int64(200 + i), Type: "fact", Name: key, Content: fields(map[string]any{"statement": fmt.Sprintf("Für Job %d: ", i) + strings.Repeat("Ä", 470), "polarity": polarity, "category": "skills", "topic": topic, "scope": "job", "support": 1, "latestEvidenceAt": "2026-12-17T00:00:00Z", "evidence": []string{fmt.Sprintf("Feedback rating %d@2026-12-17T00:00:00Z", i)}})})
		g.rows["job"] = append(g.rows["job"], GraphListNode{ID: int64(400 + i), Type: "job", Name: fmt.Sprintf("Job %d", i), Content: fields(map[string]any{"jobId": i, "title": fmt.Sprintf("Job %d", i), "mgoCategory": 17, "expertise": 1, "country": "de", "state": "Berlin", "city": "Berlin"})})
	}
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	probe := consolidationMeasure(t, g)
	chunks, merges, calls := 0, 0, 0
	expectedKinds := []int{}
	model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
		calls++
		var body struct {
			Input map[string]any `json:"input"`
		}
		if err := json.Unmarshal([]byte(r.Messages[1].Content), &body); err != nil {
			t.Fatal(err)
		}
		rows, ok := body.Input["facts"].([]any)
		if ok {
			chunks++
			expectedKinds = append(expectedKinds, 1)
		} else {
			merges++
			expectedKinds = append(expectedKinds, 2)
			rows = body.Input["checks"].([]any)
		}
		handles := []string{}
		for _, row := range rows {
			handles = append(handles, row.(map[string]any)["handle"].(string))
		}
		raw, _ := json.Marshal(map[string]any{"checks": []any{map[string]any{"category": "skills", "check": "Prüfe die belegten Anforderungen.", "strength": "must", "basis": handles}}, "omitted": []any{}})
		return completion.Result{Text: string(raw)}, nil
	})
	result := (&Engine{Graph: g, Python: p, Model: consolidationConfiguredModel{model}}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
	assertConsolidationCustomerReceiptRows(t, result.Output)
	metricRows := consolidationMeasurementRows(t, result.Output)
	if len(metricRows) != len(expectedKinds) {
		t.Fatalf("stage rows=%d requests=%d", len(metricRows), len(expectedKinds))
	}
	for i, row := range metricRows {
		if row[1] != i+1 || row[2] != expectedKinds[i] || row[3] != 1 || row[4] != 1 {
			t.Fatalf("native stage %d row=%v expected kind=%d", i+1, row, expectedKinds[i])
		}
	}

	if result.Status != "completed" || result.Error != nil {
		t.Fatalf("error=%v chunks=%d merges=%d calls=%d", result.Error, chunks, merges, calls)
	}
	if chunks < 2 || merges != (chunks+int(probe["planner"].(map[string]any)["g"].(float64))-2)/int(probe["planner"].(map[string]any)["g"].(float64)) || calls != chunks+merges {
		t.Fatalf("chunks=%d merges=%d calls=%d", chunks, merges, calls)
	}
	if len(g.plans) != 1 || len(g.plans[0].EnsureEdges) != 82 {
		t.Fatalf("plans=%+v", g.plans)
	}
	t.Logf("native staged chunks=%d merges=%d calls=%d planBytes=%d contentBytes=%d providerCalls=0", chunks, merges, calls, len(mustConsolidationJSON(g.plans[0])), len(g.plans[0].Markers[0].Content))
}

func mustConsolidationJSON(v any) []byte { raw, _ := json.Marshal(v); return raw }

func TestFeedbackConsolidationREV10CustomerRead(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"not-found", "mismatch", "two", "unparseable"} {
		t.Run(kind, func(t *testing.T) {
			g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{}}
			switch kind {
			case "mismatch":
				g.rows["customer"] = []GraphListNode{{ID: 1, Type: "customer", Name: "Customer 9", Content: "Synthetic\n\nFields\ncustomerId: 10\nname: \"wrong\""}}
			case "two":
				g.rows["customer"] = []GraphListNode{{ID: 1, Type: "customer", Name: "Customer 9"}, {ID: 2, Type: "customer", Name: "Customer 9 — duplicate"}}
			case "unparseable":
				g.rows["customer"] = []GraphListNode{{ID: 1, Type: "customer", Name: "Customer 9", Content: "Synthetic\n\nFields\ncustomerId: invalid JSON"}}
			}
			pub, err := Import(context.Background(), g, FeedbackConsolidation())
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			model := completionModel(func(context.Context, completion.Request) (completion.Result, error) {
				calls++
				return completion.Result{}, fmt.Errorf("forbidden")
			})
			result := (&Engine{Graph: g, Python: sandboxPython(t), Model: consolidationConfiguredModel{model}}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
			if calls != 0 || len(g.plans) != 0 {
				t.Fatal("unexpected call/write")
			}
			if kind == "not-found" {
				if result.Status != "completed" || !strings.Contains(string(mustConsolidationJSON(result.Output)), "not-found") {
					t.Fatal(result)
				}
			} else if result.Status != "failed" {
				t.Fatal(result)
			}
		})
	}
}

func consolidationMeasure(t *testing.T, g *consolidationGraph) map[string]any {
	t.Helper()
	if err := g.prepareCommittedFixture(); err != nil {
		t.Fatal(err)
	}
	data := map[string]any{"customerId": 9, "maxJudgements": 256}
	for key, kind := range map[string]string{"customer": "customer", "reference": "location-reference", "customerFacts": "customerFacts", "jobFacts": "jobFacts", "campaignFacts": "campaignFacts", "jobs": "job", "insights": "insight", "customerFeedback": "feedback", "jobFeedback": "feedback", "campaignFeedback": "feedback"} {
		rows := g.rows[kind]
		if rows == nil {
			rows = []GraphListNode{}
		}
		data[key] = map[string]any{"ok": true, "value": GraphListResult{Nodes: rows, Count: len(rows)}}
	}
	script := feedbackConsolidationSource() + `
import sys, copy
original=json.load(sys.stdin)
state=p5_prepare(copy.deepcopy(original))['value']
reference,facts,old,scopes,_,_=p5_load(copy.deepcopy(original))
projection,mapping,kind,label,count=p5_stage(scopes[0],[facts[k] for k in scopes[0]['keys']],state)
print(compact({'projection':projection,'state':state,'uniqueProjection':[p5_projection(f,i) for i,f in enumerate(sorted(facts.values(),key=lambda f:f['key']))], 'identityMapping':sorted(facts),'candidateScopes':scopes,'planner':p5_capacity_plan(scopes[0],[facts[k] for k in scopes[0]['keys']],32768,state.get('measurementReserve',0)),'statementOnlyBytes':sum(len(f['statement'].encode()) for f in facts.values()),'uniqueStatements':len({f['statement'] for f in facts.values()}),'chunkInputs':[{'scope':scopes[0]['labels']['judgement'],'facts':[p5_projection(sorted(facts.values(),key=lambda f:f['key'])[i],i) for i in ch['indices']],'split-topic':ch['split']} for ch in p5_capacity_plan(scopes[0],[facts[k] for k in scopes[0]['keys']],32768,state.get('measurementReserve',0))['chunks']]}))
`
	command := exec.Command("python3", "-c", script)
	command.Stdin = strings.NewReader(string(mustConsolidationJSON(data)))
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("probe %v %s", err, output)
	}
	probe := map[string]any{}
	if err := json.Unmarshal(output, &probe); err != nil {
		t.Fatal(err)
	}
	retained := map[string]any{}
	for k, v := range data {
		if k != "customerId" && k != "maxJudgements" {
			retained[k] = v
		}
	}
	retained["state"] = probe["state"]
	var schema any
	_ = json.Unmarshal([]byte(exampleText("artifacts/feedback-consolidate-chunk-schema.json")), &schema)
	user := map[string]any{"input": probe["projection"], "outputSchema": schema}
	messages := []completion.Message{{Role: "system", Content: exampleText("artifacts/feedback-consolidate-chunk.md")}, {Role: "user", Content: string(mustConsolidationJSON(user))}}
	t.Logf("byteProbe nativeRetained=%d uniqueProjection=%d identityMapping=%d candidateScopes=%d compactState=%d currentInput=%d messages=%d contextTotal=%d bound=%d statementOnly=%v uniqueStatements=%v", len(mustConsolidationJSON(retained)), len(mustConsolidationJSON(probe["uniqueProjection"])), len(mustConsolidationJSON(probe["identityMapping"])), len(mustConsolidationJSON(probe["candidateScopes"])), len(mustConsolidationJSON(probe["state"])), len(mustConsolidationJSON(probe["projection"])), len(mustConsolidationJSON(messages)), len(mustConsolidationJSON(retained))+len(mustConsolidationJSON(messages)), MaxContextBytes, probe["statementOnlyBytes"], probe["uniqueStatements"])
	return probe
}

func TestFeedbackConsolidationNativeCompletedScopeSurvivesAbort(t *testing.T) {
	t.Parallel()
	source := feedbackConsolidationSource() + "\n" + exampleText("artifacts/feedback-consolidation-test.py") + `
facts.pop('Fact Job 900101 | demand | skills: scannerbedienung',None)
rows={'customer':[{'id':99,'type':'customer','name':'Customer 90001 — Beispiel Personal GmbH','content':content('Customer',{'customerId':90001,'name':'Beispiel Personal GmbH'})}],'location-reference':[{'id':100,'type':'location-reference','name':'Location reference','content':compact(reference)}],'job':[],'jobFacts':[],'customerFacts':[]}
for i,(key,job) in enumerate(jobs.items()):rows['job'].append({'id':200+i,'type':'job','name':key,'content':content(key,job)})
for i,(key,fact) in enumerate(facts.items()):rows['customerFacts' if fact['scope']=='customer' else 'jobFacts'].append({'id':300+i,'type':'fact','name':key,'content':content(key,{k:v for k,v in fact.items() if k not in ['key','target']})})
print(compact(rows))
`
	command := exec.Command("python3", "-c", source)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture %v %s", err, output)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{}}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &g.rows); err != nil {
		t.Fatal(err)
	}
	pub, err := Import(context.Background(), g, FeedbackConsolidation())
	if err != nil {
		t.Fatal(err)
	}
	fail := true
	e3Failure := false
	calls := 0
	model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
		calls++
		if e3Failure && calls >= 2 {
			return completion.Result{Text: "invalid JSON TEXT"}, nil
		}
		if fail && calls == 2 {
			return completion.Result{}, fmt.Errorf("synthetic native transport failure")
		}
		var body struct {
			Input struct {
				Facts []map[string]any `json:"facts"`
			} `json:"input"`
		}
		if err := json.Unmarshal([]byte(r.Messages[1].Content), &body); err != nil {
			t.Fatal(err)
		}
		checks := []any{}
		for _, f := range body.Input.Facts {
			checks = append(checks, map[string]any{"category": f["category"], "check": "Prüfe die belegte Anforderung.", "strength": "must", "basis": []any{f["handle"]}})
		}
		return completion.Result{Text: string(mustConsolidationJSON(map[string]any{"checks": checks, "omitted": []any{}}))}, nil
	})
	engine := &Engine{Graph: g, Python: sandboxPython(t), Model: consolidationConfiguredModel{model}}
	result := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 90001}})
	if result.Status != "failed" || len(g.plans) != 1 || len(g.rows["insight"]) != 1 {
		t.Fatalf("error=%v plans=%d calls=%d", result.Error, len(g.plans), calls)
	}
	first := g.rows["insight"][0].Content
	fail = false
	calls = 0
	g.plans = nil
	resumed := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 90001}})
	if resumed.Status != "completed" || calls != 1 || len(g.plans) != 1 || len(g.rows["insight"]) != 2 || g.rows["insight"][0].Content != first {
		t.Fatalf("resume error=%v calls=%d plans=%d insights=%d", resumed.Error, calls, len(g.plans), len(g.rows["insight"]))
	}
	var rowReceipt struct {
		Receipt struct {
			Scopes []struct {
				Row int `json:"row"`
			} `json:"scopes"`
		} `json:"receipt"`
	}
	_ = json.Unmarshal(mustConsolidationJSON(resumed.Output), &rowReceipt)
	if len(rowReceipt.Receipt.Scopes) != 2 || rowReceipt.Receipt.Scopes[0].Row != 9 || rowReceipt.Receipt.Scopes[1].Row != 8 {
		t.Fatalf("structural rows %+v", rowReceipt)
	}
	if len(g.rows["insight-basis"]) != 2 || len(g.edges) != 11 {
		t.Fatalf("E delta insights=%d basis=%d edges=%d", len(g.rows["insight"]), len(g.rows["insight-basis"]), len(g.edges))
	}
	if len(g.plans[0].EnsureEdges) != 5 {
		t.Fatalf("category plan edges=%d", len(g.plans[0].EnsureEdges))
	}
	g.rows["jobFacts"] = append(g.rows["jobFacts"], GraphListNode{ID: 600, Type: "fact", Name: "Fact Job 900101 | demand | skills: scannerbedienung", Content: "Synthetic\n\nFields\nstatement: \"Für den Job Lagermitarbeiter ist Scannerbedienung Pflicht.\"\npolarity: \"demand\"\ncategory: \"skills\"\ntopic: \"Scannerbedienung\"\nscope: \"job\"\nsupport: 1\nlatestEvidenceAt: \"2026-12-17T00:00:00Z\"\nevidence: [\"Feedback rating 9000105@2026-12-15T09:00:00Z\"]"})
	calls = 0
	g.plans = nil
	e3Failure = true
	e3 := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 90001}})
	if e3.Status != "completed" || calls != 3 || len(g.plans) != 2 {
		t.Fatalf("E3 error=%v calls=%d plans=%d", e3.Error, calls, len(g.plans))
	}
	if !strings.Contains(string(mustConsolidationJSON(e3.Output)), `"status":"partial"`) {
		t.Fatalf("E3 output=%+v", e3.Output)
	}
	if len(g.plans[0].EnsureEdges) != 7 || len(g.plans[1].EnsureEdges) != 1 || len(g.plans[1].ReplaceEdges) != 2 || !strings.Contains(g.plans[1].Markers[0].Content, `failedStage: "single"`) {
		t.Fatalf("E3 wrong plan settlement")
	}
	if len(g.rows["insight-basis"]) != 1 || len(g.edges) != 8 {
		t.Fatalf("E3 basis=%d edges=%d", len(g.rows["insight-basis"]), len(g.edges))
	}
	calls = 0
	g.plans = nil
	e3Replay := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 90001}})
	if e3Replay.Status != "completed" || calls != 0 || len(g.plans) != 0 {
		t.Fatalf("E3 replay error=%v calls=%d plans=%d", e3Replay.Error, calls, len(g.plans))
	}

}

func TestFeedbackConsolidation400PlanNativeStdoutBoundary(t *testing.T) {
	t.Parallel()
	b := FeedbackConsolidation()
	nodes := []DraftNode{}
	for _, n := range b.Nodes {
		if n.Symbol == "data_root" || n.Symbol == "writer" {
			nodes = append(nodes, n)
		}
	}
	b.Nodes = nodes
	b.Edges = []DraftEdge{{From: "writer", To: "probe", Role: "tool"}, {From: "probe_code", To: "probe", Role: "code"}, {From: "probe", To: "done", Default: true}}
	b.Entry = "probe"
	source := feedbackConsolidationSource() + `
def execute(c):
 facts=[{'key':'Fact Job '+str(900000000+i)+' | demand | skills: scannerbedienung'} for i in range(400)]
 scope={'key':'Insight Customer 9','labels':p5_labels('Insight Customer 9','Synthetic customer',{}, {'areas':[]})}
 rendered=content(scope['labels']['sentence'],{'inputCount':400,'inputFingerprint':'0'*64,'extractOutcome':'valid'})
 plan=p5_plan(scope,facts,None,rendered)
 c.clear();c['plan']=p5_compact_plan(plan)
 return {'mode':'continue'}
`
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "probe", Type: "process-step", Name: "probe", Body: Step{Version: 2, Key: "probe", Kind: "action", Input: map[string]any{}, Exports: map[string]any{"report": budgetBinding("result", "")}}}, DraftNode{Symbol: "probe_code", Type: "process-step-code", Name: "probe code", Body: source}, DraftNode{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"receipt": budgetBinding("transport", "report")}}})
	g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{}}
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	result := (&Engine{Graph: g, Python: sandboxPython(t)}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
	if result.Error == nil || result.Error.Code != "script_output_bound" || len(g.plans) != 0 {
		t.Fatalf("error=%v plans=%d", result.Error, len(g.plans))
	}
	t.Log("Observed400fact shortest-ref minimal179Bcontent plan exceeds64KiB script stdout; GraphApply calls0/providerCalls0")
}

type consolidationConfiguredModel struct{ completion.Model }

func (consolidationConfiguredModel) ModelID() string { return "qwen3.8:27b" }

func TestFeedbackConsolidationEPInterruptionRevert(t *testing.T) {
	t.Parallel()

	source := feedbackConsolidationSource() + "\n" + exampleText("artifacts/feedback-consolidation-test.py") + `
facts.pop('Fact Job 900101 | demand | skills: scannerbedienung',None)
rows={'customer':[{'id':99,'type':'customer','name':'Customer 90001 — Beispiel Personal GmbH','content':content('Customer',{'customerId':90001,'name':'Beispiel Personal GmbH'})}],'location-reference':[{'id':100,'type':'location-reference','name':'Location reference','content':compact(reference)}],'job':[],'jobFacts':[],'customerFacts':[]}
for i,(key,job) in enumerate(jobs.items()):rows['job'].append({'id':200+i,'type':'job','name':key,'content':content(key,job)})
for i,(key,fact) in enumerate(facts.items()):rows['customerFacts' if fact['scope']=='customer' else 'jobFacts'].append({'id':300+i,'type':'fact','name':key,'content':content(key,{k:v for k,v in fact.items() if k not in ['key','target']})})
print(compact(rows))
`
	command := exec.Command("python3", "-c", source)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture %v %s", err, output)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{}}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &g.rows); err != nil {
		t.Fatal(err)
	}
	b := FeedbackConsolidation()
	for i, n := range b.Nodes {
		if step, ok := n.Body.(Step); ok {
			if in, ok := step.Input.(map[string]any); ok {
				if _, present := in["maxJudgements"]; present {
					in["planBytes"] = 2048
					in["basisPageBytes"] = 256
					step.Input = in
					b.Nodes[i].Body = step
				}
			}
		}
	}
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
		calls++
		var body struct {
			Input struct {
				Facts []map[string]any `json:"facts"`
			} `json:"input"`
		}
		_ = json.Unmarshal([]byte(r.Messages[1].Content), &body)
		checks := []any{}
		for _, f := range body.Input.Facts {
			checks = append(checks, map[string]any{"category": f["category"], "check": "Prüfe.", "strength": "must", "basis": []any{f["handle"]}})
		}
		return completion.Result{Text: string(mustConsolidationJSON(map[string]any{"checks": checks, "omitted": []any{}}))}, nil
	})
	engine := &Engine{Graph: g, Python: sandboxPython(t), Model: consolidationConfiguredModel{model}}
	run := func() Response {
		return engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 90001}})
	}
	baseline := run()
	if baseline.Status != "completed" {
		t.Fatalf("baseline %v", baseline.Error)
	}
	old := g.rows["insight"][0].Content

	extraSource := feedbackConsolidationSource() + `
ids={'jobId':1,'campaignId':1,'customerId':90001}
topic=topic_identity('skills','Scannerbedienung')
ref=fact_reference('customer','demand',topic_digest(topic));key=resolve_fact_reference(ref,ids)
fact={'id':999,'type':'fact','name':key,'content':content('Eine weitere belegte Anforderung.',{'scope':'customer','polarity':'demand','category':'skills','topic':topic,'extractionVersion':'synthetic-rev18'})}
feedback={'id':3000000,'type':'feedback','name':'Feedback rating 3000000','content':content('Feedback',dict(ids,evidenceAt='2026-12-18T00:00:00Z',derivedFingerprint='0'*64,derivations=encode_derivations([ref]),pending=encode_pending([])))}
print(compact({'fact':fact,'feedback':feedback}))
`
	extraCommand := exec.Command("python3", "-c", extraSource)
	extraOutput, extraError := extraCommand.CombinedOutput()
	if extraError != nil {
		t.Fatalf("extra fixture %v %s", extraError, extraOutput)
	}
	var extra struct {
		Fact     GraphListNode `json:"fact"`
		Feedback GraphListNode `json:"feedback"`
	}
	if err := json.Unmarshal(extraOutput, &extra); err != nil {
		t.Fatal(err)
	}
	g.rows["customerFacts"] = append(g.rows["customerFacts"], extra.Fact)
	g.rows["feedback"] = append(g.rows["feedback"], extra.Feedback)

	calls = 0
	g.plans = nil
	g.failAt = 2
	interrupted := run()
	if interrupted.Status != "failed" {
		t.Fatalf("expected interruption %v", interrupted.Error)
	}
	if !strings.Contains(g.rows["insight"][0].Content, `inputFingerprint: "pending"`) {
		t.Fatal("interrupted scope lost pending guard")
	}

	pendingRows := map[string][]GraphListNode{}
	_ = json.Unmarshal(mustConsolidationJSON(g.rows), &pendingRows)
	pendingEdges := map[string]bool{}
	for k, v := range g.edges {
		pendingEdges[k] = v
	}
	g.failAt = 0
	g.plans = nil
	calls = 0
	converged := run()
	if converged.Status != "completed" || calls != 2 {
		t.Fatalf("identical resend %v calls=%d", converged.Error, calls)
	}
	for _, row := range g.rows["insight"] {
		if strings.Contains(row.Content, `inputFingerprint: "pending"`) {
			t.Fatal("identical resend left pending")
		}
	}
	g.rows = pendingRows
	g.edges = pendingEdges

	savedRows := map[string][]GraphListNode{}
	_ = json.Unmarshal(mustConsolidationJSON(g.rows), &savedRows)
	savedEdges := map[string]bool{}
	for k, v := range g.edges {
		savedEdges[k] = v
	}
	g.unknownAt = 2
	g.plans = nil
	calls = 0
	uncertain := run()
	if !strings.Contains(string(mustConsolidationJSON(uncertain.Output)), `"status":"unknown"`) || len(g.plans) != 2 {
		t.Fatalf("uncertainty output=%+v error=%v plans=%d", uncertain.Output, uncertain.Error, len(g.plans))
	}
	g.unknownAt = 0
	g.rows = savedRows
	g.edges = savedEdges
	g.rows["customerFacts"] = g.rows["customerFacts"][:1]
	filteredFeedback := []GraphListNode{}
	for _, row := range g.rows["feedback"] {
		if row.ID != 3000000 {
			filteredFeedback = append(filteredFeedback, row)
		}
	}
	g.rows["feedback"] = filteredFeedback
	g.failAt = 0
	g.plans = nil
	calls = 0
	resumed := run()
	if resumed.Status != "completed" || calls != 1 {
		t.Fatalf("revert %v calls=%d", resumed.Error, calls)
	}
	if strings.Contains(g.rows["insight"][0].Content, `inputFingerprint: "pending"`) {
		t.Fatal("pending not settled")
	}
	if !strings.Contains(old, `inputFingerprint:`) || len(g.rows["insight-basis"]) < 2 {
		t.Fatal("missing basis")
	}
	t.Logf("E-P revert redo calls=%d plans=%d basisPages=%d", calls, len(g.plans), len(g.rows["insight-basis"]))
}

func TestFeedbackConsolidationUnicodeMaximumPageNativeStdout(t *testing.T) {
	t.Parallel()
	b := FeedbackConsolidation()
	nodes := []DraftNode{}
	for _, n := range b.Nodes {
		if n.Symbol == "data_root" || n.Symbol == "writer" {
			nodes = append(nodes, n)
		}
	}
	b.Nodes = nodes
	b.Edges = []DraftEdge{{From: "writer", To: "probe", Role: "tool"}, {From: "probe_code", To: "probe", Role: "code"}, {From: "probe", To: "done", Default: true}}
	b.Entry = "probe"
	source := feedbackConsolidationSource() + `
def execute(c):
 page='Ä'*6144
 key='Insight basis Customer 9 | part 1'
 plan={'nodes':[{'ref':'p','type':'insight-basis','key':key,'name':key,'content':page,'skipEmbedding':True}]}
 c.clear();c['plan']=plan
 return {'mode':'continue'}
`
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "probe", Type: "process-step", Name: "probe", Body: Step{Version: 2, Key: "probe", Kind: "action", Input: map[string]any{}, Exports: map[string]any{"report": budgetBinding("result", "")}}}, DraftNode{Symbol: "probe_code", Type: "process-step-code", Name: "probe code", Body: source}, DraftNode{Symbol: "done", Type: "process-step", Name: "done", Body: Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"receipt": budgetBinding("transport", "report")}}})
	g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{}}
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	result := (&Engine{Graph: g, Python: sandboxPython(t)}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
	if result.Error != nil || len(g.plans) != 1 {
		t.Fatalf("error=%v plans=%d", result.Error, len(g.plans))
	}
	t.Log("Native12288UTF8-byte Unicode page admitted; ASCII-escaped page body36864B plus bounded wrapper; providerCalls0")
}

func TestFeedbackConsolidationAdversarialCapacityPlannedBeforeFirstCall(t *testing.T) {
	t.Parallel()
	p := sandboxPython(t)
	b := FeedbackConsolidation()
	for i, n := range b.Nodes {
		if n.Symbol == "consolidation_code" {
			b.Nodes[i].Body = n.Body.(string) + `
import copy
_p5_execute=execute
def execute(c):
 if not c.get('_measure',False):return _p5_execute(c)
 snapshot=copy.deepcopy(c.state)
 raw=copy.deepcopy(c)
 reference,facts,old,scopes,_,_=p5_load(raw)
 scope=scopes[snapshot['cursor']]
 planned=p5_capacity_plan(scope,[facts[k] for k in scope['keys']],snapshot.get('bound',32768),snapshot.get('measurementReserve',0))['schedule'][snapshot['stage']][2]
 retained={name:{'ok':True,'value':None} for name in ['customer','reference','customerFacts','jobFacts','campaignFacts','customerFeedback','jobFeedback','campaignFeedback','jobs','insights']}
 retained['state']=snapshot
 charged=len(p5_encoded(retained))
 result=_p5_execute(c)
 c['_retainedBytes']=charged;c['_plannedBytes']=planned
 return result
`
		}
	}
	for i, n := range b.Nodes {
		if step, ok := n.Body.(Step); ok && step.Kind == "judgement" {
			in := step.Input.(map[string]any)
			in["_measure"] = true
			step.Input = in
			b.Nodes[i].Body = step
		}
	}
	g := consolidation400Graph()
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	probe := consolidationMeasure(t, g)
	chunks, merges, calls := 0, 0, 0
	maxCharged, maxW := 0, 0
	journal := map[string]any{}
	model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
		calls++
		var body struct {
			Input map[string]any `json:"input"`
		}
		if err := json.Unmarshal([]byte(r.Messages[1].Content), &body); err != nil {
			t.Fatal(err)
		}
		charged := len(mustConsolidationJSON(r.Messages)) + int(body.Input["_retainedBytes"].(float64))
		plannedBytes := int(body.Input["_plannedBytes"].(float64))
		if charged > maxCharged {
			maxCharged = charged
		}
		if plannedBytes > maxW {
			maxW = plannedBytes
		}
		if charged > plannedBytes {
			t.Fatalf("actual charged=%d > plannedW=%d", charged, plannedBytes)
		}
		rows, ok := body.Input["facts"].([]any)
		if ok {
			chunks++
		} else {
			merges++
			rows = body.Input["checks"].([]any)
		}
		handles := []string{}
		for _, row := range rows {
			handles = append(handles, row.(map[string]any)["handle"].(string))
		}

		omitted := []any{}
		basis := handles
		if ok {
			basis = handles[:1]
			for _, h := range handles[1:] {
				omitted = append(omitted, map[string]any{"handle": h, "reason": "too-vague"})
				journal[h[1:]] = map[string]any{"reason": "too-vague", "stage": fmt.Sprintf("chunk %d", chunks), "merged": false}
			}
		}
		text := "Pruefe."
		retained := []any{map[string]any{"category": "skills", "check": text, "strength": "must"}}
		text += strings.Repeat("x", 4096-len(mustConsolidationJSON(retained)))
		raw, _ := json.Marshal(map[string]any{"checks": []any{map[string]any{"category": "skills", "check": text, "strength": "must", "basis": basis}}, "omitted": omitted})

		return completion.Result{Text: string(raw)}, nil
	})
	result := (&Engine{Graph: g, Python: p, Model: consolidationConfiguredModel{model}}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})

	metricRows := consolidationMeasurementRows(t, result.Output)
	if len(metricRows) != calls {
		t.Fatalf("metric rows=%d calls=%d", len(metricRows), calls)
	}
	planner := probe["planner"].(map[string]any)
	planned := len(planner["schedule"].([]any))
	if result.Status != "completed" || result.Error != nil || calls != planned {
		t.Fatalf("error=%v calls=%d planned=%d writes=%d", result.Error, calls, planned, len(g.plans))
	}
	t.Logf("400facts g=%v chunks=%d merges=%d calls=%d planned=%d complete providerCalls=0", planner["g"], chunks, merges, calls, planned)
	t.Logf("per-stage native actualcharged<=plannedW; maximumactual=%d maximumW=%d B=32768", maxCharged, maxW)
}

func TestFeedbackConsolidationFreeTextReasonFailsContract(t *testing.T) {
	t.Parallel()
	for _, terminal := range []bool{false, true} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			p := sandboxPython(t)
			b := FeedbackConsolidation()
			g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{
				"customer":           {{ID: 99, Type: "customer", Name: "Customer 9 — Synthetic customer", Content: "Synthetic\n\nFields\ncustomerId: 9\nname: \"Synthetic customer\""}},
				"location-reference": {{ID: 100, Type: "location-reference", Name: "Location reference", Content: `{"referenceVersion":"test","areas":[],"stateAliases":{}}`}},
				"customerFacts":      {{ID: 101, Type: "fact", Name: "Fact Customer 9 | demand | skills: test", Content: "Synthetic\n\nFields\nstatement: \"Eine belegte Anforderung.\"\npolarity: \"demand\"\ncategory: \"skills\"\ntopic: \"test\"\nscope: \"customer\"\nsupport: 1\nlatestEvidenceAt: \"2026-12-17T00:00:00Z\"\nevidence: [\"Feedback rating 1@2026-12-17T00:00:00Z\"]"}},
			}}
			second := g.rows["customerFacts"][0]
			second.ID = 102
			second.Name = "Fact Customer 9 | demand | skills: second"
			second.Content = strings.Replace(second.Content, `topic: "test"`, `topic: "second"`, 1)
			g.rows["customerFacts"] = append(g.rows["customerFacts"], second)
			pub, err := Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
				calls++
				if len(r.Tools) != 0 {
					t.Fatal("tools offered")
				}
				if !reflect.DeepEqual(r.Thinking, completion.NamedThinking("medium")) {
					t.Fatalf("thinking=%+v", r.Thinking)
				}
				text := `{"checks":[{"category":"skills","check":"Prüfe die Anforderung.","strength":"must","basis":["f0","f1"]}],"omitted":[]}`
				if calls == 1 || terminal {
					text = `{"checks":[{"category":"skills","check":"Prüfe.","strength":"must","basis":["f0"]}],"omitted":[{"handle":"f1","reason":"free text"}]}`
				}
				return completion.Result{Text: text}, nil
			})
			engine := &Engine{Graph: g, Python: p, Model: consolidationConfiguredModel{model}}
			result := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
			assertConsolidationCustomerReceiptRows(t, result.Output)
			if result.Status != "completed" || result.Error != nil {
				t.Fatalf("run=%+v calls=%d plans=%d", result, calls, len(g.plans))
			}
			for _, trace := range result.Trace {
				if trace.Kind == "judgement" && (trace.Model != "qwen3.8:27b" || trace.ModelSource != "configured") {
					t.Fatalf("model provenance %s/%s", trace.Model, trace.ModelSource)
				}
			}
			if calls != 2 || len(g.plans) != 1 {
				t.Fatalf("calls=%d plans=%d", calls, len(g.plans))
			}
			marker := strings.Contains(g.plans[0].Markers[0].Content, `extractOutcome: "contract-failure"`)
			if marker != terminal {
				t.Fatalf("marker=%v terminal=%v", marker, terminal)
			}
			g.plans = nil
			calls = 0
			replay := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
			assertConsolidationCustomerReceiptRows(t, replay.Output)
			if replay.Status != "completed" || calls != 0 {
				t.Fatalf("replay=%+v calls=%d", replay, calls)
			}
			if len(g.plans) != 0 {
				t.Fatal("unchanged replay applied a plan")
			}
			previous := g.rows["insight"][0].Content
			g.rows["customer"][0].Content = "Synthetic\n\nFields\ncustomerId: 9\nname: \"Renamed customer\""
			renamed := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
			assertConsolidationCustomerReceiptRows(t, renamed.Output)
			if renamed.Status != "completed" || calls != 0 || len(g.plans) != 1 {
				t.Fatalf("relabel error=%v calls=%d plans=%d", renamed.Error, calls, len(g.plans))
			}
			if len(g.plans[0].EnsureEdges) != 0 || len(g.plans[0].RemoveEdges) != 0 || !strings.Contains(g.rows["insight"][0].Content, "Renamed customer") {
				t.Fatal("relabel content/edges")
			}
			oldFields := map[string]any{}
			newFields := map[string]any{}
			for _, pair := range []struct {
				text   string
				target map[string]any
			}{{previous, oldFields}, {g.rows["insight"][0].Content, newFields}} {
				for _, line := range strings.Split(strings.Split(pair.text, "\nFields\n")[1], "\n") {
					k, v, ok := strings.Cut(line, ": ")
					if ok {
						var value any
						_ = json.Unmarshal([]byte(v), &value)
						pair.target[k] = value
					}
				}
			}
			for _, field := range []string{"inputFingerprint", "consolidatedAt", "extractOutcome"} {
				if !reflect.DeepEqual(oldFields[field], newFields[field]) {
					t.Fatalf("relabel changed %s", field)
				}
			}

			g.plans = nil
			g.rows["customer"][0].Content = "Synthetic\n\nFields\ncustomerId: 9\nname: \"   \""
			missing := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
			assertConsolidationCustomerReceiptRows(t, missing.Output)
			if missing.Status != "completed" || calls != 0 || len(g.plans) != 1 || !strings.Contains(g.rows["insight"][0].Content, `customerLabelSource: "fallback"`) || !strings.Contains(g.rows["insight"][0].Name, "Kunde 9") {
				t.Fatalf("fallback error=%v calls=%d plans=%d", missing.Error, calls, len(g.plans))
			}

		})
	}
}

func TestFeedbackConsolidationUnplannableScopeRefusedWithZeroCalls(t *testing.T) {
	t.Parallel()
	for _, terminal := range []bool{false, true} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			p := sandboxPython(t)
			b := FeedbackConsolidation()
			for i, n := range b.Nodes {
				if step, ok := n.Body.(Step); ok {
					if in, ok := step.Input.(map[string]any); ok {
						if _, present := in["maxJudgements"]; present {
							in["contextBytes"] = 4096
							step.Input = in
							b.Nodes[i].Body = step
						}
					}
				}
			}
			g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{
				"customer":           {{ID: 99, Type: "customer", Name: "Customer 9 — Synthetic customer", Content: "Synthetic\n\nFields\ncustomerId: 9\nname: \"Synthetic customer\""}},
				"location-reference": {{ID: 100, Type: "location-reference", Name: "Location reference", Content: `{"referenceVersion":"test","areas":[],"stateAliases":{}}`}},
				"customerFacts":      {{ID: 101, Type: "fact", Name: "Fact Customer 9 | demand | skills: test", Content: "Synthetic\n\nFields\nstatement: \"Eine belegte Anforderung.\"\npolarity: \"demand\"\ncategory: \"skills\"\ntopic: \"test\"\nscope: \"customer\"\nsupport: 1\nlatestEvidenceAt: \"2026-12-17T00:00:00Z\"\nevidence: [\"Feedback rating 1@2026-12-17T00:00:00Z\"]"}},
			}}
			second := g.rows["customerFacts"][0]
			second.ID = 102
			second.Name = "Fact Customer 9 | demand | skills: second"
			second.Content = strings.Replace(second.Content, `topic: "test"`, `topic: "second"`, 1)
			g.rows["customerFacts"] = append(g.rows["customerFacts"], second)
			pub, err := Import(context.Background(), g, b)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
				calls++
				if len(r.Tools) != 0 {
					t.Fatal("tools offered")
				}
				if !reflect.DeepEqual(r.Thinking, completion.NamedThinking("medium")) {
					t.Fatalf("thinking=%+v", r.Thinking)
				}
				text := `{"checks":[{"category":"skills","check":"Prüfe die Anforderung.","strength":"must","basis":["f0","f1"]}],"omitted":[]}`
				if calls == 1 || terminal {
					text = `{"checks":[{"category":"skills","check":"Prüfe.","strength":"must","basis":["f0"]}],"omitted":[]}`
				}
				return completion.Result{Text: text}, nil
			})
			engine := &Engine{Graph: g, Python: p, Model: consolidationConfiguredModel{model}}
			result := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
			if calls != 0 || len(g.plans) != 0 || !strings.Contains(string(mustConsolidationJSON(result.Output)), `"reason":"capacity"`) {
				t.Fatalf("capacity result=%+v calls=%d writes=%d", result, calls, len(g.plans))
			}
			replay := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
			if calls != 0 || len(g.plans) != 0 || !strings.Contains(string(mustConsolidationJSON(replay.Output)), `"reason":"capacity"`) {
				t.Fatalf("capacity replay=%+v", replay)
			}
		})
	}
}

func TestFeedbackConsolidationSerializerEquality(t *testing.T) {
	t.Parallel()
	projection := map[string]any{"special": "<>&\u2028\u2029\x00\b\f\n\r\t\"\\Ä😀", "facts": []any{}}
	schema := map[string]any{"type": "object"}
	template := "same-frame <>&\u2028\n"
	user := map[string]any{"input": projection, "outputSchema": schema}
	messages := []completion.Message{{Role: "system", Content: template}, {Role: "user", Content: string(mustConsolidationJSON(user))}}
	script := feedbackConsolidationSource() + "\nimport sys\nv=json.load(sys.stdin)\nprint(p5_messages(v['template'],v['input'],v['schema']))"
	command := exec.Command("python3", "-c", script)
	command.Stdin = strings.NewReader(string(mustConsolidationJSON(map[string]any{"template": template, "input": projection, "schema": schema})))
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("probe %v %s", err, output)
	}
	expected := fmt.Sprint(len(mustConsolidationJSON(messages)))
	if strings.TrimSpace(string(output)) != expected {
		t.Fatalf("Python=%s Go=%s", output, expected)
	}
	t.Logf("Go-native encoded message bytes=%s exact Pythonplanner match includingHTML/separators/controls/quotes/Unicode", expected)
}

func TestFeedbackConsolidationR7EmptyNativeCheckpoint(t *testing.T) {
	t.Parallel()
	g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{
		"customer":           {{ID: 99, Type: "customer", Name: "Customer 9 — Synthetic", Content: "Synthetic\n\nFields\ncustomerId: 9\nname: \"Synthetic\""}},
		"location-reference": {{ID: 100, Type: "location-reference", Name: "Location reference", Content: `{"referenceVersion":"test","areas":[],"stateAliases":{}}`}}}}
	pub, err := Import(context.Background(), g, FeedbackConsolidation())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	model := completionModel(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{}, fmt.Errorf("forbidden")
	})
	result := (&Engine{Graph: g, Python: sandboxPython(t), Model: model}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
	if result.Status != "completed" || result.Error != nil || calls != 0 || len(g.plans) != 0 {
		t.Fatalf("error=%v calls=%d writes=%d", result.Error, calls, len(g.plans))
	}
	for _, key := range []string{"customerFeedback", "jobFeedback", "campaignFeedback"} {
		found := false
		for _, trace := range result.Trace {
			if trace.Key == key && trace.Outcome == "completed" {
				found = true
			}
		}
		if !found {
			t.Fatalf("R7step missing %s", key)
		}
	}
	if len(g.queries) != 10 {
		t.Fatalf("readcount=%d", len(g.queries))
	}
	const seed = `[type:customer,name:"Customer 9"|"Customer 9 — %"]`
	paths := []string{
		seed,
		"",
		seed + "/[type:fact]",
		seed + "/[type:job]/[type:fact]",
		seed + "/[type:campaign]/[type:fact]",
		seed + "/[type:fact]/[type:feedback]",
		seed + "/[type:job]/[type:fact]/[type:feedback]",
		seed + "/[type:campaign]/[type:fact]/[type:feedback]",
		seed + "/[type:job]/[type:fact]/[type:job]",
		seed + "/[type:insight]",
	}
	for i, query := range g.queries {
		if paths[i] == "" {
			if query.Path != nil {
				t.Fatal("reference read acquired a path")
			}
			continue
		}
		if query.Path == nil || *query.Path != paths[i] {
			t.Fatalf("query %d must preserve the literal Unicode path grammar", i)
		}
	}
	expected := []string{"/[type:fact]/[type:feedback]", "/[type:job]/[type:fact]/[type:feedback]", "/[type:campaign]/[type:fact]/[type:feedback]"}
	j := 0
	for _, q := range g.queries {
		if q.Type == "feedback" {
			if q.Path == nil || !strings.HasSuffix(*q.Path, expected[j]) || q.IncludeEdges {
				t.Fatalf("R7query %+v", q)
			}
			j++
		}
	}
	t.Log("Native emptyR7 read flow completes0models0applies; sharedcodec content semantics not exercised/qualified")
}

func TestFeedbackConsolidationR7Native741Refusal(t *testing.T) {
	t.Parallel()
	g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{
		"customer":           {{ID: 99, Type: "customer", Name: "Customer 9 — Synthetic", Content: "Synthetic\n\nFields\ncustomerId: 9\nname: \"Synthetic\""}},
		"location-reference": {{ID: 100, Type: "location-reference", Name: "Location reference", Content: `{"referenceVersion":"test","areas":[],"stateAliases":{}}`}}}}
	for i := 1; i <= 741; i++ {
		g.rows["feedback"] = append(g.rows["feedback"], GraphListNode{ID: int64(1000 + i), Type: "feedback", Name: fmt.Sprintf("Feedback rating %d", i), Content: ""})
	}
	pub, err := Import(context.Background(), g, FeedbackConsolidation())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	model := completionModel(func(context.Context, completion.Request) (completion.Result, error) {
		calls++
		return completion.Result{}, fmt.Errorf("forbidden")
	})
	result := (&Engine{Graph: g, Python: sandboxPython(t), Model: model}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
	if result.Status != "failed" || calls != 0 || len(g.plans) != 0 {
		t.Fatalf("result=%v calls=%d writes=%d", result.Error, calls, len(g.plans))
	}
	t.Log("Native741R7 listing_limit leads failed run before models/applies; codecnotneeded foroverflowrefusal")
}

func (g *consolidationGraph) prepareCommittedFixture() error {
	needed := false
	for _, kind := range []string{"customerFacts", "jobFacts", "campaignFacts"} {
		for _, row := range g.rows[kind] {
			if strings.Contains(row.Content, "\nstatement: ") || strings.Contains(row.Content, "\nsupport: ") {
				needed = true
			}
		}
	}
	if !needed {
		return nil
	}
	script := feedbackConsolidationSource() + `
import sys
rows=json.load(sys.stdin)
customer=parse_fields(rows['customer'][0]['content'])['customerId']
for job in rows.get('job',[]):
 fields=parse_fields(job['content'])
 if fields.get('jobId')==0:
  fields['jobId']=500000;job['name']='Job 500000';job['content']=content('Job 500000',fields)
for kind in ['customerFacts','jobFacts','campaignFacts']:
 for row in rows.get(kind,[]):
  old=parse_fields(row['content'])
  if 'support' not in old and 'statement' not in old:continue
  target=row['name'][5:].split(' | ',1)[0]
  scope,scope_id=target.split(' ');scope_id=int(scope_id) or 500000
  ids={'jobId':1,'campaignId':1,'customerId':customer}
  level={'Job':'job','Campaign':'campaign','Customer':'customer'}[scope]
  ids[{'job':'jobId','campaign':'campaignId','customer':'customerId'}[level]]=scope_id
  topic=old['topic'] if old['topic'].startswith('Topic ') else topic_identity(old['category'],old['topic'])
  ref=fact_reference(level,old['polarity'],topic_digest(topic))
  key=resolve_fact_reference(ref,ids)
  fields={k:old[k] for k in ['polarity','scope','category']}
  fields.update(topic=topic,extractionVersion=old.get('extractionVersion','synthetic-rev18'))
  row.update(name=key,content=content(old['statement'],fields))
  for i in range(old['support']):
   identity=2000000+row['id']*1000+i
   body=dict(ids,derivedFingerprint='0'*64,derivations=encode_derivations([ref]),pending=encode_pending([]),evidenceAt=old['latestEvidenceAt'])
   rows.setdefault('feedback',[]).append({'id':identity,'type':'feedback','name':'Feedback rating '+str(identity),'content':content('Feedback rating '+str(identity),body)})
print(compact(rows))
`
	command := exec.Command("python3", "-c", script)
	command.Stdin = strings.NewReader(string(mustConsolidationJSON(g.rows)))
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("fresh committed fixture: %v: %s", err, output)
	}
	return json.Unmarshal(output, &g.rows)
}

func TestFeedbackConsolidationR7NativeCommittedAggregation(t *testing.T) {
	t.Parallel()
	source := feedbackConsolidationSource() + "\n" + exampleText("artifacts/feedback-consolidation-test.py") + `
rows[0]=r18_feedback(20,[token],ids,pending=[other_token])
for row in rows:
 row['id']+=5000000;row['name']='Feedback rating '+str(row['id']);row['content']=content(row['name'],parse_fields(row['content']))
customer={'id':99,'type':'customer','name':'Customer 9 — Synthetic','content':content('Customer',{'customerId':9,'name':'Synthetic'})}
reference_node={'id':100000,'type':'location-reference','name':'Location reference','content':compact({'referenceVersion':'test','areas':[],'stateAliases':{}})}
print(compact({'customer':[customer],'location-reference':[reference_node],'customerFacts':[fact,other_fact],'feedback':rows}))
`
	command := exec.Command("python3", "-c", source)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("fresh R7fixture %v %s", err, output)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{}}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &g.rows); err != nil {
		t.Fatal(err)
	}
	pub, err := Import(context.Background(), g, FeedbackConsolidation())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
		calls++
		var body struct {
			Input struct {
				Facts []map[string]any `json:"facts"`
			} `json:"input"`
		}
		if err := json.Unmarshal([]byte(r.Messages[1].Content), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Input.Facts) != 1 {
			t.Fatalf("P-onlyfactmaterialised %d", len(body.Input.Facts))
		}
		f := body.Input.Facts[0]
		if f["support"] != float64(250) || f["latestEvidenceAt"] != "2026-12-18T00:00:00.0000001Z" {
			t.Fatalf("R7metadata %+v", f)
		}
		return completion.Result{Text: `{"checks":[{"category":"skills","check":"Pruefe.","strength":"must","basis":["f0"]}],"omitted":[]}`}, nil
	})
	result := (&Engine{Graph: g, Python: sandboxPython(t), Model: consolidationConfiguredModel{model}}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
	assertConsolidationCustomerReceiptRows(t, result.Output)
	if result.Status != "completed" || result.Error != nil || calls != 1 || len(g.plans) != 1 {
		t.Fatalf("error=%v calls=%d writes=%d", result.Error, calls, len(g.plans))
	}
	if !strings.Contains(g.plans[0].Markers[0].Content, "[Support 250]") {
		t.Fatal("wrong committed support marker")
	}
	t.Logf("ActualnativeR7 3x250 duplicate paths ->250distinct committed supporters; P-onlyfactignored; exactfractionlatest; 1fakecall,provider0,rowbytes=%d", len(mustConsolidationJSON(GraphListResult{Nodes: g.rows["feedback"], Count: 250})))
	for i, row := range g.rows["feedback"] {
		fields := parseConsolidationFixtureFields(t, row.Content)
		fields["derivedFingerprint"] = "withdrawn"
		fields["derivations"] = ""
		fields["pending"] = ""
		g.rows["feedback"][i].Content = consolidationFixtureContent("Feedback", fields)
	}
	calls = 0
	g.plans = nil
	deleted := (&Engine{Graph: g, Python: sandboxPython(t), Model: consolidationConfiguredModel{model}}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
	if deleted.Status != "completed" || deleted.Error != nil || calls != 0 || len(g.rows["insight"]) != 0 || len(g.rows["insight-basis"]) != 0 {
		t.Fatalf("withdrawal error=%v calls=%d", deleted.Error, calls)
	}
	assertConsolidationCustomerReceiptRows(t, deleted.Output)
	if !strings.Contains(string(mustConsolidationJSON(deleted.Output)), `"outcome":"deleted"`) {
		t.Fatal("missing deleted outcome")
	}

}

func TestFeedbackConsolidationR7Native740MaximumEnvelope(t *testing.T) {
	t.Parallel()
	source := feedbackConsolidationSource() + "\n" + exampleText("artifacts/feedback-consolidation-test.py") + `
rows=[r18_feedback(2000+i,[token],ids,at='2026-12-18T00:00:00.0000001Z',pending=[other_token]) for i in range(740)]
for row in rows:
 row['name']+=' — '+'s'*48
 fields=parse_fields(row['content']);fields['transportPadding']=''
 row['content']=content(row['name'],fields)
 remaining=1408-len(compact(row).encode())
 assert remaining>=0
 fields['transportPadding']='x'*remaining
 row['content']=content(row['name'],fields)
 assert len(compact(row).encode())==1408 and len(row['content'].encode())<=1280

customer={'id':99,'type':'customer','name':'Customer 9 — Synthetic','content':content('Customer',{'customerId':9,'name':'Synthetic'})}
reference_node={'id':100000,'type':'location-reference','name':'Location reference','content':compact({'referenceVersion':'test','areas':[],'stateAliases':{}})}
print(compact({'customer':[customer],'location-reference':[reference_node],'customerFacts':[fact,other_fact],'feedback':rows}))
`
	command := exec.Command("python3", "-c", source)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("fresh R7fixture %v %s", err, output)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{}}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &g.rows); err != nil {
		t.Fatal(err)
	}
	pub, err := Import(context.Background(), g, FeedbackConsolidation())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
		calls++
		var body struct {
			Input struct {
				Facts []map[string]any `json:"facts"`
			} `json:"input"`
		}
		if err := json.Unmarshal([]byte(r.Messages[1].Content), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Input.Facts) != 1 {
			t.Fatalf("P-onlyfactmaterialised %d", len(body.Input.Facts))
		}
		f := body.Input.Facts[0]
		if f["support"] != float64(740) || f["latestEvidenceAt"] != "2026-12-18T00:00:00.0000001Z" {
			t.Fatalf("R7metadata %+v", f)
		}
		return completion.Result{Text: `{"checks":[{"category":"skills","check":"Pruefe.","strength":"must","basis":["f0"]}],"omitted":[]}`}, nil
	})
	result := (&Engine{Graph: g, Python: sandboxPython(t), Model: consolidationConfiguredModel{model}}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
	assertConsolidationCustomerReceiptRows(t, result.Output)
	if result.Status != "completed" || result.Error != nil || calls != 1 || len(g.plans) != 1 {
		t.Fatalf("error=%v calls=%d writes=%d", result.Error, calls, len(g.plans))
	}
	if !strings.Contains(g.plans[0].Markers[0].Content, "[Support 740]") {
		t.Fatal("wrong committed support marker")
	}
	t.Logf("Native R7 740x1408-byte synthetic max-envelope rows/read, body<=1280, completeDaggregate740; producerfieldmaxproof remainsP2; provider0,resultBytes=%d", len(mustConsolidationJSON(GraphListResult{Nodes: g.rows["feedback"], Count: 740})))
}

func assertConsolidationCustomerReceiptRows(t *testing.T, output any) {
	t.Helper()
	var body struct {
		Receipt struct {
			Scopes []map[string]any `json:"scopes"`
		} `json:"receipt"`
	}
	if err := json.Unmarshal(mustConsolidationJSON(output), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Receipt.Scopes) == 0 {
		t.Fatal("missing customer scope receipt")
	}
	for _, scope := range body.Receipt.Scopes {
		row, ok := scope["row"].(float64)
		if !ok || row != 9 {
			t.Fatalf("customer structural row: got %v, want 9; scope=%v", row, scope)
		}
	}
}
func parseConsolidationFixtureFields(t *testing.T, body string) map[string]any {
	t.Helper()
	result := map[string]any{}
	for _, line := range strings.Split(strings.Split(body, "\nFields\n")[1], "\n") {
		key, value, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		var decoded any
		if err := json.Unmarshal([]byte(value), &decoded); err != nil {
			t.Fatal(err)
		}
		result[key] = decoded
	}
	return result
}
func consolidationFixtureContent(title string, fields map[string]any) string {
	text := title + "\n\nFields\n"
	for key, value := range fields {
		text += key + ": " + string(mustConsolidationJSON(value)) + "\n"
	}
	return strings.TrimSuffix(text, "\n")
}

func consolidation400Graph() *consolidationGraph {
	g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{
		"customer":           {{ID: 99, Type: "customer", Name: "Customer 9 — Synthetic customer", Content: "Synthetic\n\nFields\ncustomerId: 9\nname: \"Synthetic customer\""}},
		"location-reference": {{ID: 100, Type: "location-reference", Name: "Location reference", Content: `{"referenceVersion":"test","areas":[],"stateAliases":{}}`}}}}
	fields := func(v map[string]any) string {
		out := "Synthetic\n\nFields\n"
		for k, value := range v {
			raw, _ := json.Marshal(value)
			out += k + ": " + string(raw) + "\n"
		}
		return out
	}
	for i := 0; i < 400; i++ {
		topic := "large"
		if i == 0 {
			topic = "other"
		}
		if i == 1 || i == 2 {
			topic = "contradiction"
		}
		polarity := "demand"
		if i == 2 {
			polarity = "acceptance"
		}
		key := fmt.Sprintf("Fact Job %d | %s | skills: %s", i, polarity, topic)
		g.rows["jobFacts"] = append(g.rows["jobFacts"], GraphListNode{ID: int64(200 + i), Type: "fact", Name: key, Content: fields(map[string]any{"statement": fmt.Sprintf("Für Job %d: ", i) + strings.Repeat("Ä", 470), "polarity": polarity, "category": "skills", "topic": topic, "scope": "job", "support": 1, "latestEvidenceAt": "2026-12-17T00:00:00Z", "evidence": []string{fmt.Sprintf("Feedback rating %d@2026-12-17T00:00:00Z", i)}})})
		g.rows["job"] = append(g.rows["job"], GraphListNode{ID: int64(400 + i), Type: "job", Name: fmt.Sprintf("Job %d", i), Content: fields(map[string]any{"jobId": i, "title": fmt.Sprintf("Job %d", i), "mgoCategory": 17, "expertise": 1, "country": "de", "state": "Berlin", "city": "Berlin"})})
	}
	return g
}

func TestP5MeasurementAdmissionDiscriminator(t *testing.T) {
	t.Parallel()
	g := consolidation400Graph()
	if err := g.prepareCommittedFixture(); err != nil {
		t.Fatal(err)
	}
	data := map[string]any{"customerId": 9, "maxJudgements": 256}
	for key, kind := range map[string]string{"customer": "customer", "reference": "location-reference", "customerFacts": "customerFacts", "jobFacts": "jobFacts", "campaignFacts": "campaignFacts", "jobs": "job", "insights": "insight", "customerFeedback": "feedback", "jobFeedback": "feedback", "campaignFeedback": "feedback"} {
		rows := g.rows[kind]
		if rows == nil {
			rows = []GraphListNode{}
		}
		data[key] = map[string]any{"ok": true, "value": GraphListResult{Nodes: rows, Count: len(rows)}}
	}
	source := strings.Replace(feedbackConsolidationSource(), "retained=1024+reserve+4*n", "retained=P5_TEST_CONTROL_BYTES+reserve+4*n", 1)
	source += `
import sys,copy
P5_TEST_CONTROL_BYTES=1024
raw=json.load(sys.stdin)
reference,facts,old,scopes,_,_=p5_load(copy.deepcopy(raw))
scope=scopes[0];selected=[facts[k] for k in scope['keys']]
base=p5_capacity_build(scope,selected)
assert len(base['schedule'])==71 and base['g']==1
rows=[[9,i+1,1 if kind=='chunk' else 2,1,1,0,0,0,1,1,0,0,0,0] for i,(kind,_,_) in enumerate(base['schedule'])]
payload={'version':1,'complete':True,'chunkBytes':20480,'stages':rows}
P5_TEST_CONTROL_BYTES=len(p5_encoded(payload))
optimistic=P5_TEST_CONTROL_BYTES
P5_TEST_CONTROL_BYTES=1024
state={'stage':0,'drafts':[],'history':{},'bound':32768}
actual_rows=[]
for ordinal in range(len(base['schedule'])):
 state['stage']=ordinal
 projection,mapping,kind,label,count=p5_stage(scope,selected,state)
 handles=list(mapping)
 basis=handles[:1] if kind=='chunk' else handles
 omitted=[{'handle':h,'reason':'too-vague'} for h in handles[1:]] if kind=='chunk' else []
 check={'category':'skills','check':'Pruefe.','strength':'must','basis':basis}
 check['check']+='x'*(4096-len(p5_encoded([{k:v for k,v in check.items() if k!='basis'}])))
 value={'checks':[check],'omitted':omitted}
 draft=p5_expand(value,mapping,state['history'],kind=='merge')
 p5_draft_caps(draft,selected)
 inputs=set(i for v in mapping.values() for i in v)
 kept=set(i for h in basis for i in mapping[h])
 template=P5_CONTRACT[kind];schema=P5_CONTRACT[kind+'Schema']
 actual_rows.append([9,ordinal+1,1 if kind=='chunk' else 2,1,1,len(p5_encoded(projection)),p5_messages(template,projection,schema),len(compact(projection['facts']).encode()) if kind=='chunk' else 0,len(inputs),len(kept),0,0,0,len(inputs-kept)])
 state['drafts']=[draft] if kind=='merge' else state['drafts']+[draft]
actual_bytes=len(p5_encoded({'version':1,'complete':True,'chunkBytes':20480,'stages':actual_rows}))
P5_TEST_CONTROL_BYTES=optimistic
minimum_plan=p5_capacity_build(scope,selected)
upper_rows=[[9,i+1,2,2,2,32768,32768,20480,400,400,400,400,400,400] for i in range(len(base['schedule']))]
upper_payload={'version':1,'complete':True,'chunkBytes':20480,'stages':upper_rows}
upper_bytes=len(p5_encoded(upper_payload))
P5_TEST_CONTROL_BYTES=1024+upper_bytes
try:p5_capacity_build(scope,selected)
except ValueError as e:assert str(e).startswith('capacity:')
else:raise AssertionError('expected conservative full-measurement planner conflict')
low,high=1024,P5_TEST_CONTROL_BYTES
while low+1<high:
 mid=(low+high)//2;P5_TEST_CONTROL_BYTES=mid
 try:p5_capacity_build(scope,selected)
 except ValueError:high=mid
 else:low=mid
N=len(base['schedule']);packed_passes=[];packed_status='unverified'
for pass_index in range(257):
 P5_TEST_CONTROL_BYTES=1024+128+28*N
 try:packed_plan=p5_capacity_build(scope,selected)
 except ValueError as error:
  assert str(error).startswith('capacity:')
  packed_status='capacity';packed_passes.append({'N':N,'control':P5_TEST_CONTROL_BYTES,'status':'capacity'});break
 nextN=max(N,len(packed_plan['schedule']))
 packed_passes.append({'N':N,'control':P5_TEST_CONTROL_BYTES,'scheduled':len(packed_plan['schedule']),'maxW':max(s[2] for s in packed_plan['schedule'])})
 if nextN==N:packed_status='stable';break
 assert nextN>N
 N=nextN
 if N>256:packed_status='stage-limit';break
else:raise AssertionError('fixed point exceeded monotone pass bound')
print(compact({'packedStatus':packed_status,'packedPasses':packed_passes,'zeroModels':True,'zeroGraph':True}))
print(compact({'baseStages':len(base['schedule']),'optimisticMeasurementBytes':optimistic,'optimisticReplannedStages':len(minimum_plan['schedule']),'actualFrozenScheduleMeasurementBytes':actual_bytes,'actualFrozenSchedulePlusControl':actual_bytes+1024,'fieldWidthMeasurementBytes':upper_bytes,'requiredControlPlusMeasurement':1024+upper_bytes,'largestAdmittedControlReserve':low,'firstRefusedControlReserve':high,'baseMaxW':max(s[2] for s in base['schedule']),'admissionLimit':32768-1024,'modelCalls':0,'graphWrites':0}))
`
	command := exec.Command("python3", "-c", source)
	command.Stdin = strings.NewReader(string(mustConsolidationJSON(data)))
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	t.Log(string(output))
}

func consolidationMeasurementRows(t *testing.T, output any) [][]int {
	t.Helper()
	var body struct {
		Receipt struct {
			Measurements struct {
				Version      int
				Complete     bool
				ChunkBytes   int
				PackedStages string
			}
		}
	}
	if err := json.Unmarshal(mustConsolidationJSON(output), &body); err != nil {
		t.Fatal(err)
	}
	m := body.Receipt.Measurements
	envelope := map[string]any{"measurements": map[string]any{"version": 2, "complete": false, "chunkBytes": 20480, "packedStages": ""}}
	if len(mustConsolidationJSON(envelope)) > 128 {
		t.Fatal("native measurement envelope exceeds reserve")
	}
	if m.Version != 2 || !m.Complete || m.ChunkBytes != 20480 {
		t.Fatalf("measurement envelope %+v", m)
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(m.PackedStages)
	if err != nil || len(raw)%21 != 0 {
		t.Fatalf("packed metrics invalid %v", err)
	}
	rows := [][]int{}
	for len(raw) > 0 {
		b := raw[:21]
		raw = raw[21:]
		row := []int{int(b[0]), int(b[1]) + 1, int(b[2] & 3), int((b[2] >> 2) & 3), int((b[2] >> 4) & 3)}
		for i := 3; i < 21; i += 2 {
			row = append(row, int(binary.BigEndian.Uint16(b[i:i+2])))
		}
		if b[2]&64 == 0 {
			for i := 9; i < 14; i++ {
				row[i] = -1
			}
		}
		rows = append(rows, row)
	}
	return rows
}
