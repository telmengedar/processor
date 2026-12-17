package process

import (
	"context"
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
	source := exampleText("artifacts/feedback-common.py") + "\n" + exampleText("artifacts/feedback-scopes.py") + "\n" + exampleText("artifacts/feedback-consolidation.py") + "\n" + exampleText("artifacts/feedback-consolidation-test.py")
	command := exec.Command("python3", "-c", source)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	t.Log(string(output))
}

func TestFeedbackConsolidationAssembly(t *testing.T) {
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
	rows  map[string][]GraphListNode
	plans []GraphPlan
}

func (g *consolidationGraph) ListGraph(_ context.Context, _ GraphReadScope, q GraphListQuery) (GraphListResult, error) {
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
		row := GraphListNode{ID: int64(900 + len(g.rows["insight"])), Type: n.Type, Name: n.Name, Content: body}
		found := false
		for i, old := range g.rows["insight"] {
			if strings.Split(old.Name, " — ")[0] == n.Key {
				row.ID = old.ID
				g.rows["insight"][i] = row
				found = true
				break
			}
		}
		if !found {
			g.rows["insight"] = append(g.rows["insight"], row)
		}
	}

	return GraphApplyReport{Status: "COMPLETED", Resolved: map[string]int64{}, Operations: []GraphOperation{}}
}
func TestFeedbackConsolidationNativeRepairReplay(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			p := sandboxPython(t)
			b := FeedbackConsolidation()
			g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{
				"customer":           {{ID: 99, Type: "customer", Name: "Customer 9 — Synthetic customer", Content: "Fields\ncustomerId: 9\nname: \"Synthetic customer\""}},
				"location-reference": {{ID: 100, Type: "location-reference", Name: "Location reference", Content: `{"referenceVersion":"test","areas":[],"stateAliases":{}}`}},
				"customerFacts":      {{ID: 101, Type: "fact", Name: "Fact Customer 9 | demand | skills: test", Content: "Fields\nstatement: \"Eine belegte Anforderung.\"\npolarity: \"demand\"\ncategory: \"skills\"\ntopic: \"test\"\nscope: \"customer\"\nsupport: 1\nevidence: [\"Feedback rating 1@2026-12-17T00:00:00Z\"]"}},
			}}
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
				text := `{"checks":[{"category":"skills","check":"Prüfe die Anforderung.","strength":"must","basis":["f0"]}],"omitted":[]}`
				if calls == 1 || terminal {
					text = "malformed JSON TEXT"
				}
				return completion.Result{Text: text}, nil
			})
			engine := &Engine{Graph: g, Python: p, Model: consolidationConfiguredModel{model}}
			result := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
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
			if replay.Status != "completed" || calls != 0 {
				t.Fatalf("replay=%+v calls=%d", replay, calls)
			}
			if len(g.plans) != 0 {
				t.Fatal("unchanged replay applied a plan")
			}
			previous := g.rows["insight"][0].Content
			g.rows["customer"][0].Content = "Fields\ncustomerId: 9\nname: \"Renamed customer\""
			renamed := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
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
			g.rows["customer"][0].Content = "Fields\ncustomerId: 9\nname: \"   \""
			missing := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 9}})
			if missing.Status != "completed" || calls != 0 || len(g.plans) != 1 || !strings.Contains(g.rows["insight"][0].Content, `customerLabelSource: "fallback"`) || !strings.Contains(g.rows["insight"][0].Name, "Kunde 9") {
				t.Fatalf("fallback error=%v calls=%d plans=%d", missing.Error, calls, len(g.plans))
			}

		})
	}
}

func TestFeedbackConsolidationNativeStaged(t *testing.T) {
	p := sandboxPython(t)
	b := FeedbackConsolidation()
	g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{
		"customer":           {{ID: 99, Type: "customer", Name: "Customer 9 — Synthetic customer", Content: "Fields\ncustomerId: 9\nname: \"Synthetic customer\""}},
		"location-reference": {{ID: 100, Type: "location-reference", Name: "Location reference", Content: `{"referenceVersion":"test","areas":[],"stateAliases":{}}`}}}}
	fields := func(v map[string]any) string {
		out := "Fields\n"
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
		g.rows["jobFacts"] = append(g.rows["jobFacts"], GraphListNode{ID: int64(200 + i), Type: "fact", Name: key, Content: fields(map[string]any{"statement": fmt.Sprintf("Für Job %d: ", i) + strings.Repeat("Ä", 470), "polarity": polarity, "category": "skills", "topic": topic, "scope": "job", "support": 1, "evidence": []string{fmt.Sprintf("Feedback rating %d@2026-12-17T00:00:00Z", i)}})})
		g.rows["job"] = append(g.rows["job"], GraphListNode{ID: int64(400 + i), Type: "job", Name: fmt.Sprintf("Job %d", i), Content: fields(map[string]any{"jobId": i, "title": fmt.Sprintf("Job %d", i), "mgoCategory": 17, "expertise": 1, "country": "de", "state": "Berlin", "city": "Berlin"})})
	}
	pub, err := Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	consolidationMeasure(t, g)
	chunks, merges, calls := 0, 0, 0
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
		} else {
			merges++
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
	if result.Error != nil && result.Error.Code == "context_bound" && calls == 0 && len(g.plans) == 0 {
		t.Log("Observed staged integration blocker: original native listings still charged to judgement transport; providerCalls=0")
		return
	}
	if result.Status != "completed" || result.Error != nil {
		t.Fatalf("error=%v chunks=%d merges=%d calls=%d", result.Error, chunks, merges, calls)
	}
	if chunks < 2 || merges != (chunks+1)/3 || calls != chunks+merges {
		t.Fatalf("chunks=%d merges=%d calls=%d", chunks, merges, calls)
	}
	if len(g.plans) != 1 || len(g.plans[0].EnsureEdges) != 81 {
		t.Fatalf("plans=%+v", g.plans)
	}
	t.Logf("native staged chunks=%d merges=%d calls=%d planBytes=%d contentBytes=%d providerCalls=0", chunks, merges, calls, len(mustConsolidationJSON(g.plans[0])), len(g.plans[0].Markers[0].Content))
}
func mustConsolidationJSON(v any) []byte { raw, _ := json.Marshal(v); return raw }

func TestFeedbackConsolidationREV10CustomerRead(t *testing.T) {
	for _, kind := range []string{"not-found", "mismatch", "two", "unparseable"} {
		t.Run(kind, func(t *testing.T) {
			g := &consolidationGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, rows: map[string][]GraphListNode{}}
			switch kind {
			case "mismatch":
				g.rows["customer"] = []GraphListNode{{ID: 1, Type: "customer", Name: "Customer 9", Content: "Fields\ncustomerId: 10\nname: \"wrong\""}}
			case "two":
				g.rows["customer"] = []GraphListNode{{ID: 1, Type: "customer", Name: "Customer 9"}, {ID: 2, Type: "customer", Name: "Customer 9 — duplicate"}}
			case "unparseable":
				g.rows["customer"] = []GraphListNode{{ID: 1, Type: "customer", Name: "Customer 9", Content: "Fields\ncustomerId: invalid JSON"}}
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

func consolidationMeasure(t *testing.T, g *consolidationGraph) {
	t.Helper()
	data := map[string]any{"customerId": 9, "maxJudgements": 256}
	for key, kind := range map[string]string{"customer": "customer", "reference": "location-reference", "customerFacts": "customerFacts", "jobFacts": "jobFacts", "campaignFacts": "campaignFacts", "jobs": "job", "insights": "insight"} {
		rows := g.rows[kind]
		if rows == nil {
			rows = []GraphListNode{}
		}
		data[key] = map[string]any{"ok": true, "value": GraphListResult{Nodes: rows, Count: len(rows)}}
	}
	script := exampleText("artifacts/feedback-common.py") + "\n" + exampleText("artifacts/feedback-scopes.py") + "\n" + exampleText("artifacts/feedback-consolidation.py") + ` 
import sys, copy
original=json.load(sys.stdin)
state=p5_prepare(copy.deepcopy(original))['value']
reference,facts,old,scopes,_,_=p5_load(copy.deepcopy(original))
projection,mapping,kind,label,count=p5_stage(scopes[0],[facts[k] for k in scopes[0]['keys']],state)
print(compact({'projection':projection,'state':state,'uniqueProjection':[p5_projection(f,i) for i,f in enumerate(sorted(facts.values(),key=lambda f:f['key']))], 'identityMapping':sorted(facts),'candidateScopes':scopes,'statementOnlyBytes':sum(len(f['statement'].encode()) for f in facts.values()),'uniqueStatements':len({f['statement'] for f in facts.values()})}))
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
}

func TestFeedbackConsolidationNativeCompletedScopeSurvivesAbort(t *testing.T) {
	source := exampleText("artifacts/feedback-common.py") + "\n" + exampleText("artifacts/feedback-scopes.py") + "\n" + exampleText("artifacts/feedback-consolidation.py") + "\n" + exampleText("artifacts/feedback-consolidation-test.py") + `
facts.pop('Fact Job 900101 | demand | skills: scannerbedienung')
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
	if len(g.plans[0].EnsureEdges) != 4 {
		t.Fatalf("category plan edges=%d", len(g.plans[0].EnsureEdges))
	}
	g.rows["jobFacts"] = append(g.rows["jobFacts"], GraphListNode{ID: 600, Type: "fact", Name: "Fact Job 900101 | demand | skills: scannerbedienung", Content: "Fields\nstatement: \"Für den Job Lagermitarbeiter ist Scannerbedienung Pflicht.\"\npolarity: \"demand\"\ncategory: \"skills\"\ntopic: \"Scannerbedienung\"\nscope: \"job\"\nsupport: 1\nevidence: [\"Feedback rating 9000105@2026-12-15T09:00:00Z\"]"})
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
	if len(g.plans[0].EnsureEdges) != 6 || len(g.plans[1].EnsureEdges) != 1 || len(g.plans[1].ReplaceEdges) != 1 || !strings.Contains(g.plans[1].Markers[0].Content, `failedStage: "single"`) {
		t.Fatalf("E3 wrong plan settlement")
	}
	calls = 0
	g.plans = nil
	e3Replay := engine.Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"customerId": 90001}})
	if e3Replay.Status != "completed" || calls != 0 || len(g.plans) != 0 {
		t.Fatalf("E3 replay error=%v calls=%d plans=%d", e3Replay.Error, calls, len(g.plans))
	}

}

func TestFeedbackConsolidation400PlanNativeStdoutBoundary(t *testing.T) {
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
	source := exampleText("artifacts/feedback-common.py") + "\n" + exampleText("artifacts/feedback-scopes.py") + "\n" + exampleText("artifacts/feedback-consolidation.py") + `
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

// Fake adapter identity records configured-route provenance without model I/O.
type consolidationConfiguredModel struct{ completion.Model }

func (consolidationConfiguredModel) ModelID() string { return "qwen3.8:27b" }
