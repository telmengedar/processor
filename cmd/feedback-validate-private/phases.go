package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/telmengedar/processor/internal/process"
	"strings"
)

func positive(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, e := n.Int64()
	return i, e == nil && i > 0
}
func customerSeed(id int64) string {
	return fmt.Sprintf(`[type:customer,name:"Customer %d"|"Customer %d — %%"]`, id, id)
}
func pathSpec(root int64, slot, kind, path string, max, budget int, edges bool) readSpec {
	return readSpec{slot, process.GraphReadScope{Root: root, MaxNodes: max, ResultBytes: &budget}, process.GraphListQuery{Type: kind, Path: &path, IncludeEdges: edges}}
}
func validatePhase(ctx context.Context, g readClient, o options, in privateInput, source string) (any, error) {
	customer := in.CustomerID
	if o.phase == "before-ingest" {
		m, ok := in.Snapshot["customer"].(map[string]any)
		if !ok {
			return nil, errPhase
		}
		var valid bool
		customer, valid = positive(m["customerId"])
		if !valid {
			return nil, errPhase
		}
	}
	if o.phase == "guidance" {
		var valid bool
		customer, valid = positive(in.Question["customerId"])
		if !valid {
			return nil, errPhase
		}
	}
	specs := consolidationReads(o.root, customer)
	if o.phase == "before-ingest" {
		// Validate exact authored snapshot schema before customer-content reads.
		preflight := source + "\ndef execute(c):\n validate_snapshot(c.private.snapshot)\n c.clear()\n return {'mode':'result','value':{'complete':True}}\ndef traversal(c): return None\n"
		if _, e := runBridge(ctx, nil, preflight, map[string]any{"snapshot": in.Snapshot}); e != nil {
			return nil, e
		}
		app, _ := in.Snapshot["application"].(map[string]any)
		id, valid := positive(app["applicationId"])
		if !valid {
			return nil, errPhase
		}
		keys := []string{fmt.Sprintf("Feedback rating %d", id), fmt.Sprintf("Feedback ats-comment %d", id), fmt.Sprintf("Feedback override %d", id)}
		names := []string{}
		for _, key := range keys {
			v, _ := json.Marshal(key)
			names = append(names, string(v))
		}
		seed := "[type:feedback,name:" + strings.Join(names, "|") + "]"
		specs = []readSpec{pathSpec(o.root, "feedback", "feedback", seed, 3, 4224, false), pathSpec(o.root, "pages", "feedback-text", seed+"/[type:feedback-text]", 48, 1048576, false)}
	} else if o.phase != "before-customer" {
		seed := customerSeed(customer)
		specs = append(specs, pathSpec(o.root, "jobs", "job", seed+"/[type:job]/[type:fact]/[type:job]", 5000, 1048576, false), pathSpec(o.root, "insights", "insight", seed+"/[type:insight]", 5000, 1048576, true), pathSpec(o.root, "basis", "insight-basis", seed+"/[type:insight]/[type:insight-basis]", 5000, 1048576, false))
		if o.phase == "after-customer" {
			specs = append(specs, pathSpec(o.root, "universe", "feedback", seed+"/[type:job]/[type:application]/[type:feedback]", 5000, 1048576, false))
		}
	}
	slots := make([]sealedSlot, 0, len(specs))
	metrics := map[string]readMetric{}
	total := 0
	for _, spec := range specs {
		result, m, e := measuredRead(ctx, g, spec)
		if e != nil {
			return nil, e
		}
		total += *m.SerializedBytes
		if total > 12<<20 || len(slots) >= 12 {
			return nil, errPhase
		}
		// Freeze deep native serialization, preventing caller/adaptor alias writes.
		raw, _ := json.Marshal(result)
		var sealed process.GraphListResult
		if json.Unmarshal(raw, &sealed) != nil {
			return nil, errPhase
		}
		slots = append(slots, sealedSlot{spec, sealed})
		metrics[spec.slot] = m
	}
	if o.phase == "before-customer" {
		if len(slots[0].result.Nodes) != 1 {
			return nil, errPhase
		}
		return struct {
			Complete            bool                  `json:"complete"`
			CampaignOrdinal     int                   `json:"campaignOrdinal"`
			Reads               map[string]readMetric `json:"reads"`
			NativeReadAttempts  int                   `json:"nativeReadAttempts"`
			NativeReadCompleted int                   `json:"nativeReadCompleted"`
		}{true, o.customerOrdinal, metrics, len(specs) + 2, len(specs) + 2}, nil
	}
	terminal := source + "\n" + phaseExecute(o.phase)
	raw, err := runBridge(ctx, slots, terminal, map[string]any{"customerId": customer, "snapshot": in.Snapshot, "question": in.Question, "guidance": in.Guidance})
	if err != nil {
		return nil, err
	}
	// This decoder and schema close the final Python output boundary. Arbitrary
	// graph keys/labels/text cannot be smuggled through an untyped summary map.
	receipt, e := safePhaseSummary(raw, o, metrics, len(specs)+2)
	if e != nil {
		return nil, e
	}
	if receipt.Summary.Feedback != nil {
		for _, slot := range slots {
			if slot.spec.slot == "universe" {
				for _, row := range slot.result.Nodes {
					encoded, _ := json.Marshal(row)
					if len(encoded) > receipt.Summary.Feedback.MaxListedRowBytes {
						receipt.Summary.Feedback.MaxListedRowBytes = len(encoded)
					}
				}
			}
		}
	}
	return receipt, nil
}
func phaseExecute(phase string) string {
	common := "\ndef execute(c):\n private=c.pop('private')\n"
	if phase == "before-ingest" {
		return common + ` snapshot=private['snapshot']
 rows=c.pop('feedback')['value']['nodes']
 pages=c.pop('pages')['value']['nodes']
 grouped={}
 for row in rows:
  key=key_of(row)
  grouped[key]=[page for page in pages if page['name'].startswith('Feedback text '+key[len('Feedback '):]+' | ')]
 summary=private_before_ingest(snapshot,rows,grouped)
 c.clear()
 return {'mode':'result','value':summary}
def traversal(c): return None
`
	}
	common += ` dataset={'customerId':private['customerId']}
 for slot,name in [('reference','reference'),('customerFacts','customerFacts'),('jobFacts','jobFacts'),('campaignFacts','campaignFacts'),('factFeedback','customerFeedback'),('jobFactFeedback','jobFeedback'),('campaignFactFeedback','campaignFeedback'),('jobs','jobs'),('insights','insights')]:dataset[name]=c.pop(slot)
 basis=c.pop('basis')['value']['nodes']
 reference,jobs,facts,old=p5_dataset(dict(dataset))
 scopes,rejected1,rejected2=p5_scopes(private['customerId'],reference,jobs,facts,256)
 selected={scope['key']:scope for scope in scopes}
 fact_ids={node['id']:p5_key(node) for slot in ('customerFacts','jobFacts','campaignFacts') for node in dataset[slot]['value']['nodes']}
 def verify(insight):
  key=p5_key(insight);scope=selected[key];fields=parse_fields(insight['content'])
  pages=[]
  for part in range(1,fields['basisPages']+1):
   matches=[page for page in basis if page['type']=='insight-basis' and page['name']==p5_basis_key(key,part)]
   if len(matches)!=1:raise ValueError('missing_page')
   pages.append(matches[0]['content'])
  edges=[]
  for edge in insight.get('edges',[]):
   if edge.get('context')=='derived-from':
    if edge['sourceId']!=insight['id'] or edge['targetId'] not in fact_ids:raise ValueError('foreign_customer')
    edges.append(fact_ids[edge['targetId']])
  return private_basis(scope,fields,pages,edges,scope['keys'],{key:private['customerId'] for key in facts},private['customerId'])
`
	if phase == "after-customer" {
		return common + ` summary=private_after(dataset,c.pop('universe')['value']['nodes'])
 for insight in old.values():
  if parse_fields(insight['content'])['extractOutcome']=='valid':verify(insight)
 c.clear()
 return {'mode':'result','value':summary}
def traversal(c): return None
`
	}
	return common + ` private_inventory(private['customerId'],list(old.values()),scopes)
 question=private_question(private['question']);guidance=private['guidance']
 entries=scope_entries(private['customerId'],question,reference)
 candidates=[old[entry['key']] for entry in entries if entry['key'] in old]
 expected=private_guidance_summary(entries,candidates,guidance)
 matches={'checked':True,'matches':True,'foreignCustomerCount':0,'duplicateCount':0}
 row=0
 if expected['found']:
  insight=next(node for node in candidates if node['id']==expected['insightId'])
  matches=verify(insight);row=selected[p5_key(insight)]['row']
 hits=[0]*9
 if row:hits[row-1]=1
 matches['rowHits']=hits
 location=private_locations([question],reference)
 summary={'complete':True,'guidance':matches,'scopeRow':row,'skippedRows':[entry['row'] for entry in expected['skipped']],'locations':location}
 c.clear()
 return {'mode':'result','value':summary}
def traversal(c): return None
`
}
