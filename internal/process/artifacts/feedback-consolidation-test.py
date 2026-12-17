def fixture_fact(i, topic='topic', statement=None):
 return dict(key='Fact Job '+str(i)+' | demand | skills: '+topic, target='Job '+str(i),statement=statement or 'Prüfe die Anforderung.',polarity='demand',category='skills',topic=topic,scope='job',support=1,latestEvidenceAt='2026-12-17T00:00:00Z',evidence=['Feedback rating '+str(i)+'@2026-12-17T00:00:00Z'],jobTitle='Job '+str(i),jobCity='Berlin')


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
 key='Fact '+target+' | demand | '+category+': '+normalise(topic)
 fact={'key':key,'target':target,'statement':statement,'polarity':'demand','category':category,'topic':topic,'scope':'customer' if target.startswith('Customer') else 'job','support':support,'latestEvidenceAt':'2026-12-14T09:00:00Z','evidence':['Feedback rating '+str(i)+'@2026-12-14T09:00:00Z' for i in range(support)]}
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
fc['key']='Fact Job 900101 | demand | skills: scannerbedienung'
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
small[0]['topic']='x'*6200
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
record_facts[0].update(support=250,evidence=['shared@2026-12-17T00:00:00Z']*200,latestEvidenceAt='2026-12-18T00:00:00Z')
record_facts[1].update(support=7,evidence=['shared@2026-12-17T00:00:00Z'])
assert p5_support(record_facts,[0,0,1])==257
check={'category':'skills','check':'Pruefe.','strength':'must','basis':[0,0,1]}
rendered=p5_render(record_scope,record_facts,[check],{}, {'referenceVersion':'test'},'2026-12-18T00:00:00Z')
assert '[Support 257]' in rendered
assert p5_projection(record_facts[0],0)['latestEvidenceAt']=='2026-12-18T00:00:00Z'
print('Fixed4-byte masks/omission roundtrip; authoritative250+7support overuniqueindices despiteoverlapping200cache; explicitlatest retained')
cap_fact=fixture_fact(3)
cap_check={'category':'skills','check':'Pruefe.','strength':'must','basis':[0]}
stored=[{k:v for k,v in cap_check.items() if k!='basis'}]
cap_check['check']+='x'*(4096-len(p5_encoded(stored)))
cap_fact['topic']=''
rendered=[{'category':'skills','check':cap_check['check'],'strength':'must','handle':'c63','topics':[''],'support':1,'latestEvidenceAt':cap_fact['latestEvidenceAt'],'split-topic':False}]
cap_fact['topic']='x'*(6144-len(p5_encoded(p5_encoded(rendered).decode())))
p5_draft_caps([cap_check],[cap_fact])
cap_fact['topic']+='x'
try:p5_draft_caps([cap_check],[cap_fact])
except ValueError as error:assert str(error)=='draft_bytes_exceeded'
else:raise AssertionError('render6145 accepted despite stored4096')
print('Draft retained4096/rendered6144 exactpositive boundaries; retained4097/render6145 isolatednegative controls')

for date in ['2026-12-18T00:00:00Z']:
 f=fixture_fact(0);f.update(scope='customer',latestEvidenceAt=date)
 node={'type':'fact','name':'Fact Customer 9 | demand | skills: test','content':content('Fact',f)}
 c={}
 for key,rows in [('reference',[{'type':'location-reference','name':'Location reference','content':compact({'referenceVersion':'test','areas':[]})}]),('jobs',[]),('customerFacts',[node]),('jobFacts',[]),('campaignFacts',[]),('insights',[])]:c[key]={'ok':True,'value':{'nodes':rows,'count':len(rows)}}
 _,_,read_facts,_=p5_dataset(c)
 assert next(iter(read_facts.values()))['latestEvidenceAt']==date
print('Explicit latestEvidenceAt includingempty remains authoritative overcached dates')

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

def support_dataset(support, latest='2026-12-18T00:00:00Z', duplicate=False, kind='fact'):
 fields=fixture_fact(0)
 fields.update(scope='customer',support=support)
 if latest is None:fields.pop('latestEvidenceAt',None)
 else:fields['latestEvidenceAt']=latest
 row={'type':kind,'name':'Fact Customer 9 | demand | skills: test','content':content('Fact',fields)}
 c={}
 for key,rows in [('reference',[{'type':'location-reference','name':'Location reference','content':compact({'referenceVersion':'test','areas':[]})}]),('jobs',[]),('customerFacts',[row]),('jobFacts',[row] if duplicate else []),('campaignFacts',[]),('insights',[])]:c[key]={'ok':True,'value':{'nodes':rows,'count':len(rows)}}
 return p5_dataset(c)[2]
assert len(support_dataset(1))==1
for latest in ['2026-12-18T00:00:00Z',None,'']:
 assert support_dataset(0,latest)=={}
for invalid in [False,0.0,'0',-1,None]:
 try:support_dataset(invalid)
 except ValueError as error:assert str(error)=='invalid fact support'
 else:raise AssertionError('invalid support coerced')
try:support_dataset(0,None,duplicate=True)
except ValueError as error:assert str(error)=='duplicate fact'
else:raise AssertionError('support0 bypassed duplicate custody')
try:support_dataset(0,None,kind='feedback')
except ValueError as error:assert str(error)=='unexpected type'
else:raise AssertionError('support0 bypassed type custody')
print('REV16 support0 ignored before latest validation; committed positive retained; support types and structural custody remain strict')
