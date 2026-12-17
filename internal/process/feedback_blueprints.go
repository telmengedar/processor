package process

import (
	"encoding/json"

	"github.com/telmengedar/processor/internal/completion"
)

func FeedbackStructuralFixture() Blueprint {
	bind := func(source, path string) any { return map[string]any{"source": source, "path": path} }
	carried := func(path string) any { return bind("transport", path) }
	local := func(path string) any { return bind("local", path) }
	ref := map[string]any{"nodeRef": "data_root"}
	var reference any
	if err := json.Unmarshal([]byte(exampleText("artifacts/feedback-location-fixture.json")), &reference); err != nil {
		panic(err)
	}
	common := exampleText("artifacts/feedback-common.py")
	planner := common + "\n" + exampleText("artifacts/feedback-ingest.py")
	b := Blueprint{Version: 2, Name: "Feedback structural fixture (P1, unpublished)", Entry: "start", MaxVisits: 24, MaxJudgements: 3, MaxDispatches: 8, Inputs: map[string]Declaration{"snapshot": {Type: "object"}}, Outputs: map[string]Declaration{"receipt": {Type: "object"}}}
	add := func(symbol, kind string, body any) {
		b.Nodes = append(b.Nodes, DraftNode{Symbol: symbol, Type: kind, Name: symbol, Body: body})
	}
	step := func(key, kind string, input, exports any) {
		add(key, "process-step", Step{Version: 2, Key: key, Kind: kind, Input: input, Exports: exports})
	}
	code := func(key, source string) {
		symbol := key + "_code"
		add(symbol, "process-step-code", source)
		b.Edges = append(b.Edges, DraftEdge{From: symbol, To: key, Role: "code"})
	}
	edge := func(from, to string) { b.Edges = append(b.Edges, DraftEdge{From: from, To: to, Default: true}) }
	tool := func(symbol, builtin string, scope map[string]any) {
		body := map[string]any{"version": 2, "name": symbol, "description": "Synthetic P1 fixture only.", "builtin": builtin, "schema": Schema{Type: "object", AdditionalProperties: true}}
		if scope != nil {
			body["graphWrite"] = scope
		}
		add(symbol, "process-tool", body)
	}
	add("data_root", "memory-root", "Feedback memory (mamgo)")
	b.Nodes[len(b.Nodes)-1].Name = "Feedback memory (mamgo)"
	tool("writer", "graphApply", map[string]any{"root": ref, "types": []string{"customer", "campaign", "job", "job-category", "seniority", "location", "region", "applicant", "application", "suitability-band", "outcome", "criterion-category", "feedback", "topic", "fact", "insight"}})
	tool("setup_writer", "graphApply", map[string]any{"root": ref, "types": []string{"location-reference"}})
	tool("reader", "recall", nil)
	tool("submit_facts", "select", nil)
	add("synthetic_prompt", "process-prompt-template", "Synthetic P1 test fixture. Return only the supplied test model's fact contract for {{context.input.snapshot}}. Not a publication prompt.")
	step("start", "code", map[string]any{"snapshot": bind("argument", "snapshot")}, map[string]any{"snapshot": local("snapshot")})
	code("start", "def execute(c): return {'mode':'result','value':None}\ndef traversal(c): return 'setup' if c.snapshot.get('setup',False) else 'ingest'")
	b.Edges = append(b.Edges, DraftEdge{From: "start", To: "setup", Name: "setup"}, DraftEdge{From: "start", To: "prepare", Name: "ingest"})
	step("setup", "code", map[string]any{"reference": reference}, map[string]any{"plan": bind("result", "")})
	code("setup", common+"\ndef execute(c):\n r=c.pop('reference')\n return {'mode':'result','value':{'nodes':[{'ref':'reference','type':'location-reference','key':'Location reference','name':'Location reference','content':compact(r),'skipEmbedding':True}]}}")
	step("setup_apply", "action", map[string]any{"plan": carried("plan")}, map[string]any{"receipt": bind("result", "value")})
	b.Edges = append(b.Edges, DraftEdge{From: "setup_writer", To: "setup_apply", Role: "tool"})
	edge("setup", "setup_apply")
	step("setup_done", "return", nil, nil)
	b.Nodes[len(b.Nodes)-1].Body = Step{Version: 2, Key: "setup_done", Kind: "return", Output: map[string]any{"receipt": carried("receipt")}}
	edge("setup_apply", "setup_done")
	step("prepare", "code", map[string]any{"snapshot": carried("snapshot"), "root": ref}, map[string]any{"snapshot": local("snapshot"), "query": bind("result", "")})
	code("prepare", "def execute(c):\n app=str(c.snapshot.application.applicationId)\n return {'mode':'result','value':{'query':'synthetic keyed fixture','filter':{'rootNodeId':str(c.root),'name':['Application '+app,'Feedback rating '+app,'Feedback ats-comment '+app,'Feedback override '+app]}}}")
	step("prior", "action", carried("query"), map[string]any{"snapshot": carried("snapshot"), "existing": bind("result", "value")})
	b.Edges = append(b.Edges, DraftEdge{From: "reader", To: "prior", Role: "tool"})
	edge("prepare", "prior")
	step("extract", "judgement", map[string]any{"snapshot": carried("snapshot"), "existing": carried("existing")}, map[string]any{"snapshot": local("snapshot"), "existing": local("existing"), "extracted": bind("result", "args")})
	extract := b.Nodes[len(b.Nodes)-1].Body.(Step)
	extract.Thinking = completion.NamedThinking("medium")
	b.Nodes[len(b.Nodes)-1].Body = extract
	code("extract", planner+"\ndef execute(c):\n s=c.snapshot\n old=[{'name':n.Name,'content':n.Content} for n in c.existing]\n c.existing=old\n prior={n['name'].split(' — ',1)[0]:parse_fields(n['content']) for n in old}\n app=prior.get('Application '+str(s.application.applicationId),{})\n feedback=prior.get('Feedback rating '+str(s.application.applicationId),{})\n text=s.feedback.get('comment','') if s.feedback.get('commentSource')=='Manual' else ''\n fp=fingerprint({'kind':'rating','text':text,'rating':s.feedback.get('rating'),'jobTitle':s.job.title,'category':s.job.mgoCategory,'customer':s.customer.name,'campaign':s.campaign.name,'extractionVersion':EXTRACTION_VERSION})\n if app.get('snapshotAt','')>s.snapshotAt or feedback.get('derivedFingerprint')==fp or not text:\n  return {'mode':'result','value':{'args':{'facts':[]}}}\n return {'mode':'continue'}")
	b.Edges = append(b.Edges, DraftEdge{From: "synthetic_prompt", To: "extract", Role: "prompt"}, DraftEdge{From: "submit_facts", To: "extract", Role: "tool"})
	edge("prior", "extract")
	step("fact_keys", "code", map[string]any{"snapshot": carried("snapshot"), "existing": carried("existing"), "extracted": carried("extracted"), "root": ref}, map[string]any{"snapshot": local("snapshot"), "existing": local("existing"), "extracted": local("extracted"), "query": bind("result", "")})
	code("fact_keys", common+"\ndef execute(c):\n keys=[]\n for f in c.extracted.facts:\n  scope={'job':'Job '+str(c.snapshot.job.jobId),'campaign':'Campaign '+str(c.snapshot.campaign.campaignId),'customer':'Customer '+str(c.snapshot.customer.customerId)}[f.scope]\n  keys.append('Fact '+scope+' | '+f.polarity+' | '+f.category+': '+normalise(f.topic))\n return {'mode':'result','value':{'query':'synthetic keyed fixture','filter':{'rootNodeId':str(c.root),'type':'fact','name':keys or ['No requested fact']}}}")
	edge("extract", "fact_keys")
	step("facts", "action", carried("query"), map[string]any{"snapshot": carried("snapshot"), "existing": carried("existing"), "extracted": carried("extracted"), "facts": bind("result", "value")})
	b.Edges = append(b.Edges, DraftEdge{From: "reader", To: "facts", Role: "tool"})
	edge("fact_keys", "facts")
	step("plan", "code", map[string]any{"snapshot": carried("snapshot"), "existing": carried("existing"), "extracted": carried("extracted"), "facts": carried("facts"), "reference": reference}, map[string]any{"prepared": bind("result", "")})
	code("plan", planner+"\ndef execute(c):\n prior=c.pop('existing')+[{'name':n.Name,'content':n.Content} for n in c.pop('facts')]\n s=c.pop('snapshot')\n p=structural_plan(s,{'rating':c.pop('extracted')},prior,c.pop('reference'))\n c.status=p['status']\n p['customerId']=s.customer.customerId\n return {'mode':'result','value':p}\ndef traversal(c): return 'stale' if c.status=='stale' else 'apply'")
	b.Edges = append(b.Edges, DraftEdge{From: "plan", To: "stale", Name: "stale"}, DraftEdge{From: "plan", To: "apply", Name: "apply"})
	edge("facts", "plan")
	step("stale", "return", nil, nil)
	b.Nodes[len(b.Nodes)-1].Body = Step{Version: 2, Key: "stale", Kind: "return", Output: map[string]any{"receipt": carried("prepared")}}
	step("apply", "action", map[string]any{"plan": carried("prepared.plan")}, map[string]any{"report": bind("result", "value"), "prepared": carried("prepared")})
	b.Edges = append(b.Edges, DraftEdge{From: "writer", To: "apply", Role: "tool"})
	step("finish", "code", map[string]any{"report": carried("report"), "prepared": carried("prepared")}, map[string]any{"receipt": bind("result", "")})
	code("finish", "def execute(c):\n r=c.pop('report')\n p=c.pop('prepared')\n return {'mode':'result','value':{'status':'completed' if r.status=='COMPLETED' else 'failed','customerId':p.customerId,'feedback':p.feedback,'appliedToEnd':r.status=='COMPLETED','nodesCreated':r.nodesCreated,'nodesUpdated':r.nodesUpdated,'nodesUnchanged':r.nodesUnchanged,'edgesAdded':r.edgesAdded,'edgesRemoved':r.edgesRemoved}}")
	edge("apply", "finish")
	step("done", "return", nil, nil)
	b.Nodes[len(b.Nodes)-1].Body = Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"receipt": carried("receipt")}}
	edge("finish", "done")
	return b
}
