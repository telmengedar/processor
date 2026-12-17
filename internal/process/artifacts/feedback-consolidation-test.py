def fixture_fact(i, topic='topic', statement=None):
 job=i if i>=1000 else 900000000+i
 identity=topic_identity('skills',topic)
 key='Fact Job '+str(job)+' | demand | topic '+topic_digest(identity)
 return dict(key=key,target='Job '+str(job),statement=statement or 'Prüfe die Anforderung.',polarity='demand',category='skills',topic=identity,scope='job',support=1,latestEvidenceAt='2026-12-17T00:00:00Z',extractionVersion='synthetic-rev18',jobTitle='Job '+str(job),jobCity='Berlin')



valid={'checks':[{'category':'skills','check':'Prüfe.','strength':'must','basis':['f0']}],'omitted':[{'handle':'f1','reason':'single-job'}]}
assert p5_strict(compact(valid),{'f0':[0],'f1':[1]})==valid
missing=dict(valid,omitted=[])
try:p5_strict(compact(missing),{'f0':[0],'f1':[1]})
except ValueError as error:assert str(error)=='incomplete coverage'
else:raise AssertionError('missing isolated complete-handle coverage guard')
for reason in ['free text','merged-away:single-job']:
 bad=dict(valid,omitted=[{'handle':'f1','reason':reason}])
 try:p5_strict(compact(bad),{'f0':[0],'f1':[1]})
 except ValueError:pass
 else:raise AssertionError('foreign reason accepted')
# Fixed §15.6 E scope oracle (the whole ingest fixture is owned by main backend).
reference={'referenceVersion':'fixture','stateAliases':{'by':'bayern'},'areas':[{'id':'augsburg','label':'Augsburg','latitude':48.3705,'longitude':10.8978,'radiusKm':30},{'id':'koeln','label':'Köln','latitude':50.9375,'longitude':6.9603,'radiusKm':30}]}
jobs={}
for job_id,category,expertise,city,state,lat,lon,title in [(900101,17,1,'Gersthofen','Bayern',48.424,10.873,'Lagermitarbeiter Staplerfahrer (m/w/d)'),(900102,17,1,'Gersthofen','Bayern',48.424,10.873,'Kommissionierer (m/w/d)'),(900103,16,2,'Köln','Nordrhein-Westfalen',50.9375,6.9603,'Produktionshelfer (m/w/d)')]:
 jobs['Job '+str(job_id)]={'jobId':job_id,'title':title,'mgoCategory':{'value':category,'label':'SupplyChain / Logistics' if category==17 else 'Manufacturing / Production'},'expertise':{'value':expertise,'label':'Low' if expertise==1 else 'Medium'},'country':'DE','state':state,'city':city,'latitude':lat,'longitude':lon}
facts={}
for target,category,topic,statement,support in [('Customer 90001','certificates','Staplerschein','Beispiel Personal GmbH verlangt für alle Lagerjobs zwingend einen gültigen Staplerschein.',2),('Job 900101','location','Pendeldistanz','Für den Job „Lagermitarbeiter Staplerfahrer (m/w/d)" bei Beispiel Personal GmbH darf die Anfahrt höchstens 30 km betragen, weil im Schichtbetrieb gearbeitet wird.',1),('Job 900102','tasks','Schichtbereitschaft','Für den Job „Kommissionierer (m/w/d)" bei Beispiel Personal GmbH ist Schichtbereitschaft Pflicht.',1),('Job 900103','languages','Deutschkenntnisse','Für den Job „Produktionshelfer (m/w/d)" bei Beispiel Personal GmbH sind Deutschkenntnisse auf B1-Niveau Pflicht.',1)]:
 key='Fact '+target+' | demand | topic '+topic_digest(topic_identity(category,topic))
 fact={'key':key,'target':target,'statement':statement,'polarity':'demand','category':category,'topic':topic_identity(category,topic),'scope':'customer' if target.startswith('Customer') else 'job','support':support,'latestEvidenceAt':'2026-12-14T09:00:00Z','evidence':['Feedback rating '+str(i)+'@2026-12-14T09:00:00Z' for i in range(support)]}
 if target in jobs:fact.update(jobTitle=jobs[target]['title'],jobCity=jobs[target]['city'])
 facts[key]=fact
scopes,r1,r2=p5_scopes(90001,reference,jobs,facts,256,'Beispiel Personal GmbH')
assert r1==8 and r2==7,(r1,r2)
assert [s['key'] for s in scopes]==['Insight Customer 90001','Insight Customer 90001 | Job category 17']
assert [len(s['keys']) for s in scopes]==[4,3]
assert scopes[1]['labels']['label']=='Beispiel Personal GmbH · SupplyChain / Logistics'
rename_scopes,_,_=p5_scopes(90001,reference,jobs,facts,256,'Renamed')
assert [s['fingerprint'] for s in scopes]==[s['fingerprint'] for s in rename_scopes]
assert [s['labels']['judgement'] for s in scopes]==[s['labels']['judgement'] for s in rename_scopes]
# Valid plans derive from ALL input facts regardless of omitted facts/check bases.
plans=[]
for scope in scopes:
 selected=[facts[k] for k in scope['keys']]
 draft=[{'category':f['category'],'check':'Prüfe die belegte Anforderung.','strength':'must','basis':[i]} for i,f in enumerate(selected)]
 rendered=p5_render(scope,selected,draft,{},reference,'2026-12-17T00:00:00Z')
 plans.append(p5_scope_plans(scope,selected,facts,None,draft,{},reference,'2026-12-17T00:00:00Z')[0])
assert sum(len(p['nodes']) for p in plans)==4
assert sum(len(p['ensureEdges']) for p in plans)==11
assert [parse_fields(p['markers'][0]['content'])['inputCount'] for p in plans]==[4,3]
# E3 materialisation is independent of valid versus failed stage outcome.
fc=fixture_fact(900101,'Scannerbedienung')
fc.update(category='skills',statement='Für den Job „Lagermitarbeiter Staplerfahrer (m/w/d)" bei Beispiel Personal GmbH ist die Bedienung eines Handscanners Pflicht.')
fc['key']='Fact Job 900101 | demand | topic '+topic_digest(fc['topic'])
facts[fc['key']]=fc
new_scopes,r1,r2=p5_scopes(90001,reference,jobs,facts,256,'Beispiel Personal GmbH')
assert [len(s['keys']) for s in new_scopes]==[5,4] and r1==8 and r2==7
assert all(a['fingerprint']!=b['fingerprint'] for a,b in zip(scopes,new_scopes))
print("REV13 isolated coverage/code tests and exact E scope/basis oracle pass")

small=[fixture_fact(1)]
draft=[{'category':'skills','check':'Pruefe.','strength':'must','basis':[0]}]
stored=[{k:v for k,v in draft[0].items() if k!='basis'}]
draft[0]['check']+='x'*(4096-len(p5_encoded(stored)))
p5_draft_caps(draft,small)
draft[0]['check']+='x'
try:p5_draft_caps(draft,small)
except ValueError as error:assert str(error)=='draft_bytes_exceeded'
else:raise AssertionError('retained draft4097 accepted')
draft[0]['check']='Pruefe.'
small[0]['topic']='Topic skills: '+'x'*6200
try:p5_draft_caps(draft,small)
except ValueError as error:assert str(error)=='draft_bytes_exceeded'
else:raise AssertionError('rendered draft over6144 accepted')

record_facts=[fixture_fact(1),fixture_fact(2)]
record_scope={'key':'Insight Customer 9','jobs':[],'fingerprint':'fixed-width-test','labels':p5_labels('Insight Customer 9','Synthetic',{}, {'areas':[]})}
state={'bound':32768,'stage':1,'drafts':[[{'category':'skills','check':'Pruefe A.','strength':'must','basis':[0]},{'category':'skills','check':'Pruefe B.','strength':'plus','basis':[0]}]],'history':{'1':{'reason':'single-job','stage':'single','merged':False}}}
p5_pack(state,record_scope,record_facts)
assert len(state['record'])==8 and state['record']=='cAADaAAA'
assert 'history' not in state and all('basis' not in c for c in state['drafts'][0])
p5_unpack(state,record_scope,record_facts)
assert [c['basis'] for c in state['drafts'][0]]==[[0],[0]] and state['history']['1']['reason']=='single-job'
record_facts[0].update(support=250,latestEvidenceAt='2026-12-18T00:00:00Z')
record_facts[1].update(support=7)
assert p5_support(record_facts,[0,0,1])==257
check={'category':'skills','check':'Pruefe.','strength':'must','basis':[0,0,1]}
rendered=p5_render(record_scope,record_facts,[check],{}, {'referenceVersion':'test'},'2026-12-18T00:00:00Z')
assert '[Support 257]' in rendered
assert p5_projection(record_facts[0],0)['latestEvidenceAt']=='2026-12-18T00:00:00Z'
print('Fixed4-byte masks/omission roundtrip; R7-derived250+7support overuniqueindices; exactlatest retained')
cap_fact=fixture_fact(3)
cap_check={'category':'skills','check':'Pruefe.','strength':'must','basis':[0]}
stored=[{k:v for k,v in cap_check.items() if k!='basis'}]
cap_check['check']+='x'*(4096-len(p5_encoded(stored)))
cap_fact['topic']='Topic skills: '
rendered=[{'category':'skills','check':cap_check['check'],'strength':'must','handle':'c63','topics':[''],'support':1,'latestEvidenceAt':cap_fact['latestEvidenceAt'],'split-topic':False}]
cap_fact['topic']='Topic skills: '+'x'*(6144-len(p5_encoded(p5_encoded(rendered).decode())))
p5_draft_caps([cap_check],[cap_fact])
cap_fact['topic']+='x'
try:p5_draft_caps([cap_check],[cap_fact])
except ValueError as error:assert str(error)=='draft_bytes_exceeded'
else:raise AssertionError('render6145 accepted despite stored4096')
print('Draft retained4096/rendered6144 exactpositive boundaries; retained4097/render6145 isolatednegative controls')

for date in ['',None,'invalid','2026-12-18T00:00:00+00:00','2026-12-18Z']:
 try:p5_date({'latestEvidenceAt':date})
 except (ValueError,TypeError):pass
 else:raise AssertionError('invalid requiredlatest accepted')
try:p5_date({})
except KeyError:pass
else:raise AssertionError('missingrequiredlatest accepted')

chronology=[fixture_fact(i,statement='Ä'*470) for i in range(80)]
chronology[0]['latestEvidenceAt']='2026-12-18T00:00:00Z'
chronology[1]['latestEvidenceAt']='2026-12-18T00:00:00.1Z'
chronology_scope={'key':'Insight Customer 9','jobs':[],'fingerprint':'fractional-stage-test','labels':p5_labels('Insight Customer 9','Synthetic',{}, {'areas':[]})}
chronology_plan=p5_capacity_plan(chronology_scope,chronology)
merge_stage=next(i for i,stage in enumerate(chronology_plan['schedule']) if stage[0]=='merge')
shared={'category':'skills','check':'Pruefe.','strength':'must','basis':[0,1]}
state={'stage':merge_stage,'drafts':[[shared],[dict(shared,basis=[2])]]}
projection,_,kind,_,_=p5_stage(chronology_scope,chronology,state)
assert kind=='merge'
assert max(chronology[i]['latestEvidenceAt'] for i in [0,1])=='2026-12-18T00:00:00Z'
assert projection['checks'][0]['latestEvidenceAt']=='2026-12-18T00:00:00.1Z'
assert p5_latest(chronology[:2])=='2026-12-18T00:00:00.1Z'
print('Fractional UTC shared-basis merge selects .1Z over whole-second Z using parsed instants')

chronology_scope['fingerprint']='fractional-precision-test'
chronology[1]['latestEvidenceAt']='2026-12-18T00:00:00.0000001Z'
projection,_,kind,_,_=p5_stage(chronology_scope,chronology,state)
assert projection['checks'][0]['latestEvidenceAt']=='2026-12-18T00:00:00.0000001Z'
assert p5_evidence_instant('2026-12-18T00:00:00.1Z')==p5_evidence_instant('2026-12-18T00:00:00.10000000Z')
assert p5_evidence_instant('2026-12-18T00:00:00.12345678Z')<p5_evidence_instant('2026-12-18T00:00:00.12345679Z')
assert p5_evidence_instant(p5_date({'latestEvidenceAt':'2026-12-18T00:00:00,0000001Z'}))>p5_evidence_instant('2026-12-18T00:00:00Z')
print('All accepted fractional digits compared exactly, including7/8digits and equal trailingzero representations')

assert p5_evidence_instant(p5_date({'latestEvidenceAt':'2026-12-18.10Z'}))==p5_evidence_instant('2026-12-18T10:00:00Z')

facts.pop(fc["key"],None)
def r18_fact(customer_id=9, level='customer', scope_id=9, topic='Anforderung', polarity='demand', statement='Eine belegte Anforderung.'):
    ids={'jobId':1,'campaignId':1,'customerId':customer_id}
    ids[{'job':'jobId','campaign':'campaignId','customer':'customerId'}[level]]=scope_id
    identity=topic_identity('skills',topic)
    token=fact_reference(level,polarity,topic_digest(identity))
    key=resolve_fact_reference(token,ids)
    fields={'polarity':polarity,'scope':level,'category':'skills','topic':identity,'extractionVersion':'synthetic-rev18'}
    return {'id':int(fingerprint(key)[:8],16)+1,'type':'fact','name':key,'content':content(statement,fields)},token,ids


def r18_feedback(identity,refs,ids,at='2026-12-18T00:00:00Z',pending=(),committed=True):
    fields=dict(ids,evidenceAt=at,derivations=encode_derivations(refs),pending=encode_pending(pending))
    if committed:fields['derivedFingerprint']='0'*64
    return {'id':identity,'type':'feedback','name':'Feedback rating '+str(identity),'content':content('Feedback rating '+str(identity),fields)}


def r18_dataset(facts,feedback,other=(),third=(),customer_id=9):
    c={'customerId':customer_id}
    sources=[('reference',[{'id':1,'type':'location-reference','name':'Location reference','content':compact({'referenceVersion':'test','areas':[]})}]),('jobs',[]),('customerFacts',facts),('jobFacts',[]),('campaignFacts',[]),('customerFeedback',feedback),('jobFeedback',other),('campaignFeedback',third),('insights',[])]
    for key,rows in sources:c[key]={'ok':True,'value':{'nodes':rows,'count':len(rows)}}
    return p5_dataset(c)[2]


fact,token,ids=r18_fact()
other_fact,other_token,_=r18_fact(topic='Andere Anforderung')
committed=r18_feedback(10,[token],ids,pending=[other_token])
read=r18_dataset([fact,other_fact],[committed],[dict(committed)],[dict(committed)])
assert set(read)=={fact['name']} and read[fact['name']]['support']==1
assert r18_dataset([fact,other_fact],[r18_feedback(11,[],ids,pending=[other_token],committed=False)])=={}
assert r18_dataset([fact],[{'id':12,'type':'feedback','name':'Feedback rating 12','content':''}])=={}
rows=[r18_feedback(i+20,[token],ids) for i in range(250)]
rows[-1]=r18_feedback(269,[token],ids,at='2026-12-18T00:00:00.0000001Z')
read=r18_dataset([fact],rows,rows,rows)
assert read[fact['name']]['support']==250
assert read[fact['name']]['latestEvidenceAt']=='2026-12-18T00:00:00.0000001Z'
full=[r18_feedback(i+1000,[token],ids) for i in range(740)]
assert r18_dataset([fact],full)[fact['name']]['support']==740
assert len(compact({'nodes':full,'count':740}).encode())<=1048576
try:r18_dataset([fact],full+[r18_feedback(1740,[token],ids)])
except ValueError as error:assert str(error)=='listing_limit'
else:raise AssertionError('741 accepted')
try:r18_dataset([], [committed])
except ValueError as error:assert str(error)=='committed derivation missing fact'
else:raise AssertionError('committedD missing fact ignored')
conflict=dict(committed,content=committed['content']+'\n')
try:r18_dataset([fact,other_fact],[committed],[conflict])
except ValueError as error:assert str(error)=='feedback data drift'
else:raise AssertionError('conflicting duplicate accepted')
legacy=dict(fact,content=fact['content']+'\nsupport: 250\nevidence: []\nlatestEvidenceAt: "2026-12-18T00:00:00Z"')
try:r18_dataset([legacy],[committed])
except ValueError as error:assert 'format_mismatch' in str(error)
else:raise AssertionError('legacyaggregate fields accepted')
print('REV18 R7 D-only dedup/P-ignore/250support/740rows/741refusal/exactlatest/custody/freshformat tests pass')

try:r18_dataset([fact],[{'id':13,'type':'feedback','name':'Feedback rating 13'}])
except ValueError as error:assert 'format_mismatch' in str(error)
else:raise AssertionError('missing row content bypassed structural codec')
foreign_ids=dict(ids,customerId=99)
try:r18_dataset([fact],[r18_feedback(14,[],foreign_ids,pending=[token],committed=False)])
except ValueError as error:assert str(error)=='foreign feedback customer'
else:raise AssertionError('foreign intent customer ignored')

assert [scope['row'] for scope in scopes]==[9,8]
assert [scope['labels']['fields']['scopeShape'] for scope in scopes]==[9,8]
assert p5_stored_row({'content':content('Insight',{'scopeShape':7})})==7
for fields in [{},{'scopeShape':True},{'scopeShape':0},{'scopeShape':10}]:
 try:p5_stored_row({'content':content('Insight',fields)})
 except ValueError as error:assert 'format_mismatch' in str(error)
 else:raise AssertionError('unqualified stored structuralrow accepted')
committed_fields=parse_fields(committed['content'])
committed_fields['pending']=encode_pending([other_token],page_set_reference('f'*64,16))
with_page=dict(committed,content=content(committed['name'],committed_fields))
assert r18_dataset([fact,other_fact],[with_page])[fact['name']]['support']==1
for corrupt in ['missing-D','legacy-pending']:
 fields=dict(committed_fields)
 if corrupt=='missing-D':fields.pop('derivations')
 else:fields['derivedFingerprint']='pending'
 bad=dict(committed,content=content(committed['name'],fields))
 try:r18_dataset([fact,other_fact],[bad])
 except ValueError as error:assert 'format_mismatch' in str(error)
 else:raise AssertionError('unqualified feedback format accepted')
old_key=dict(fact,name='Fact Customer 9 | demand | skills: anforderung')
try:r18_dataset([old_key],[committed])
except ValueError as error:assert 'format_mismatch' in str(error)
else:raise AssertionError('old fulltopic factkey accepted')

# P7 packed numerical transport: exact width, unavailable distinction, strict flags.
metric=[9,256,2,2,1,32768,32768,20480,4,1,1,1,0,1]
assert len(p5_metric_encode(metric))==28
assert p5_metric_decode(p5_metric_encode(metric))==metric
unavailable=[9,1,0,2,0,100,200,50,4,None,None,None,None,None]
assert p5_metric_decode(p5_metric_encode(unavailable))==unavailable
for bad in [dict(index=1,value=257),dict(index=5,value=65536),dict(index=9,value=2),dict(index=3,value=3)]:
 row=metric.copy();row[bad['index']]=bad['value']
 try:p5_metric_encode(row)
 except ValueError:pass
 else:raise AssertionError('invalid metric accepted')
for metric_token in ['private sentinel', 'A'*27, '!'*28]:
 try:p5_metric_decode(metric_token)
 except ValueError:pass
 else:raise AssertionError('invalid packed input accepted')
row=[9,1,2,1,0,10,20,0,4,None,None,None,None,None]
mapping={'c0':[0,1],'c1':[1,2],'c2':[2,3],'c3':[3]}
value={'checks':[{'basis':['c0']}],'omitted':[{'handle':'c1','reason':'too-vague'},{'handle':'c2','reason':'covered-elsewhere'},{'handle':'c3','reason':'single-job'}]}
p5_measurement_accept(row,value,mapping)
assert row[9:]==[2,1,1,0,0],row
state={'measurementN':1,'packedStages':''}
first=unavailable.copy();first[3]=1
p5_measurement_store(state,first)
p5_measurement_store(state,[9,1,0,2,1,101,201,51,4,4,0,0,0,0])
assert len(state['packedStages'])==28
try:p5_measurement_store(state,[9,2,0,1,1,1,1,1,1,1,0,0,0,0])
except ValueError:pass
else:raise AssertionError('metric preflight bound ignored')
envelope={'measurements':{'version':2,'complete':False,'chunkBytes':20480,'packedStages':''}}
assert len(p5_encoded(envelope))<=128
print('P7 exact21B/28base64 codec, unavailable/priority/repair/stage-bound/envelope tests pass')

# Distinct scopes with the same structural row must not erase the prior scope.
scopes_state={'measurementN':2,'packedStages':''}
for _ in range(2):p5_measurement_store(scopes_state,[9,1,0,1,1,1,1,1,1,1,0,0,0,0])
assert len(scopes_state['packedStages'])==56

for report_status,expected in [('UNKNOWN','unknown'),('COMPLETED','partial')]:
 sample={'report':{'ok':True,'value':{'status':report_status}},'state':{'scopes':[{'row':9,'outcome':'contract-failure','failedStageKind':'single','failedStageOrdinal':1}],'calls':2,'rejectedRule1':0,'rejectedRule2':0,'packedStages':p5_metric_encode(unavailable)}}
 receipt=p5_receipt(sample)['value']
 assert receipt['status']==expected and receipt['measurements']['complete'] is True
 assert receipt['scopes'][0]['failedStageKind']=='single' and receipt['scopes'][0]['failedStageOrdinal']==1
assert len(p5_metric_encode([9,256,2,2,1,1,1,0,1,1,0,0,0,0])*256)==7168
