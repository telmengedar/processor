def fixture_fact(i, topic='topic', statement=None):
 return dict(key='Fact Job '+str(i)+' | demand | skills: '+topic, target='Job '+str(i),statement=statement or 'Prüfe die Anforderung.',polarity='demand',category='skills',topic=topic,scope='job',support=1,latestEvidenceAt='2026-12-17T00:00:00Z',evidence=['Feedback rating '+str(i)+'@2026-12-17T00:00:00Z'],jobTitle='Job '+str(i),jobCity='Berlin')

facts=[fixture_fact(i, 'large', 'Ä'*490) for i in range(90)]
facts += [fixture_fact(91,'contradiction'), dict(fixture_fact(92,'contradiction'),polarity='acceptance')]
facts += [fixture_fact(93,'another')]
facts=sorted(facts,key=lambda f:f['key'])
chunks=p5_partition(facts)
assert len(chunks)>1
all_indices=[i for chunk in chunks for i in chunk['indices']]
assert sorted(all_indices)==list(range(len(facts))) and len(set(all_indices))==len(facts)
for chunk in chunks:
 assert len(compact([p5_projection(facts[i],i) for i in chunk['indices']]).encode())<=CHUNK_BYTES
contradiction=[i for i,f in enumerate(facts) if f['topic']=='contradiction']
assert any(set(contradiction)<=set(chunk['indices']) for chunk in chunks)
assert any(chunk['split'] for chunk in chunks)
assert p5_nominal(len(chunks))==len(chunks)+(len(chunks)+1)//3

valid={'checks':[{'category':'skills','check':'Prüfe die Anforderung.','strength':'must','basis':['f0']}],'omitted':[{'factKey':'f1','reason':'Einzelner Job.'}]}
assert p5_strict(compact(valid),{'f0':[0],'f1':[1]})==valid
for raw in ['{"checks":[],"omitted":[]}', '{"checks":[],"checks":[],"omitted":[]}',compact(valid).replace('f0','f999'),compact(valid).replace('f1','f2'),compact(valid)+'{}',compact(valid).replace('must','invalid'), compact(dict(valid,extra=True))]:
 try:p5_strict(raw,{'f0':[0],'f1':[1]})
 except (ValueError,TypeError):pass
 else:raise AssertionError(raw)
history={}
draft=p5_expand(valid,{'f0':[0],'f1':[1]},history)
assert draft[0]['basis']==[0] and history=={'1':'Einzelner Job.'}
merge={'checks':[{'category':'skills','check':'Prüfe die Anforderung.','strength':'must','basis':['c0','c1']}],'omitted':[{'factKey':'c2','reason':'Doppelte Bedingung.'}]}
expanded=p5_expand(merge,{'c0':[0],'c1':[2],'c2':[3]},history,True)
assert expanded[0]['basis']==[0,2] and history['3']=='merged away: Doppelte Bedingung.' and history['1']=='Einzelner Job.'
ref={'referenceVersion':'test','areas':[],'stateAliases':{}}
jobs={'Job '+str(i):dict(jobId=i,title='Job '+str(i),mgoCategory=17,expertise=1,country='de',state='Berlin',city='Berlin',latitude=0,longitude=0,customerName='Beispiel GmbH') for i in range(3)}
small={f['key']:f for f in [fixture_fact(i) for i in range(3)]}
scopes,r1,r2=p5_scopes(9,ref,jobs,small,100)
assert len(scopes)==1 and scopes[0]['key']=='Insight Customer 9' and r2>0
scope=scopes[0]
rendered=p5_render(scope,list(small.values()),[dict(valid['checks'][0],basis=[0,1,2])],{},ref,'2026-12-17T00:00:00Z')
assert len(rendered.encode())<=5120
marker=p5_render(scope,list(small.values()),[],{},ref,'2026-12-17T00:00:00Z','chunk 2')
assert 'Für diesen Geltungsbereich liegt keine gültige Auswertung vor.' in marker
fields=parse_fields(marker)
assert fields['extractOutcome']=='contract-failure' and fields['checkCount']==0 and fields['inputFingerprint']==scope['fingerprint']
plan=p5_plan(scope,list(small.values()),None,rendered)
assert len(plan['ensureEdges'])==4 and len(plan['nodes'])==1
print('P5 domain: partitionBytes='+str([len(compact([p5_projection(facts[i],i) for i in ch['indices']]).encode()) for ch in chunks])+' chunks='+str(len(chunks))+' nominal='+str(p5_nominal(len(chunks)))+' planBytes='+str(len(compact(plan).encode()))+' providerCalls=0')
large=[fixture_fact(i,statement='Eine Anforderung.') for i in range(400)]
literal_keys=', '.join(f['key'] for f in large)
assert len(literal_keys.encode())>5120
print('literalPerCheckFactKeys400='+str(len(literal_keys.encode()))+' bytes before check/header/Fields; unresolved provenance rendering contract')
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
print('REV11 E exact scope/inputCounts/rejections/labels and plan delta +4nodes/+11edges pass; E3 inputs5/4; fullgraph47/70 owned by main harness')
# Plan-only discriminator, independent of pending REV11 rendered basis change.
large=[fixture_fact(i,statement='Eine Anforderung.') for i in range(400)]
scope={'key':'Insight Customer 9','jobs':list(range(400)),'fingerprint':'0'*64,'labels':p5_labels('Insight Customer 9','Synthetic customer',{}, {'areas':[]})}
minimal_render=content(scope['labels']['sentence'],{'inputCount':400,'inputFingerprint':'0'*64,'extractOutcome':'valid'})
plan=p5_plan(scope,large,None,minimal_render)
# Shortest legal unique refs, short source name, omit empty optional plan lists.
for row in plan['nodes']:row['ref']='i'
for row in plan['markers']:row['ref']='i'
for row in plan['ensureEdges']:row['source']='i'
plan={k:v for k,v in plan.items() if v}
print('400scopeMinLegalPlanBytes='+str(len(compact(plan).encode()))+' minimalContentBytes='+str(len(minimal_render.encode()))+' keysBytes='+str(sum(len(f['key'].encode()) for f in large)))
large=[fixture_fact(900000000+i,topic='scannerbedienung',statement='Eine Anforderung.') for i in range(400)]
plan=p5_compact_plan(p5_plan(scope,large,None,minimal_render))
assert len(compact(plan).encode())>65536
wire=json.dumps({'context':{'plan':plan},'result':{'mode':'continue'}},separators=(',',':'))
print('400scopeShortestLegalAliasesPlanBytes='+str(len(compact(plan).encode()))+' actualScriptStdoutBytes='+str(len(wire.encode())+18)+' contentBytes='+str(len(minimal_render.encode()))+' stdoutBound65536')
# Preflight reserves one possible repair per stage, across ALL changed scopes.
c={'customerId':90001,'maxJudgements':3,'customer':{'ok':True,'value':{'nodes':[{'type':'customer','name':'Customer 90001','content':content('Customer',{'customerId':90001,'name':'Beispiel Personal GmbH'})}],'count':1}},'reference':{'ok':True,'value':{'nodes':[{'type':'location-reference','name':'Location reference','content':compact(reference)}],'count':1}}}
for name,rows in [('jobs',[{'type':'job','name':key,'content':content(key,job)} for key,job in jobs.items()]),('customerFacts',[{'type':'fact','name':key,'content':content(key,f)} for key,f in facts.items() if f['scope']=='customer']),('jobFacts',[{'type':'fact','name':key,'content':content(key,f)} for key,f in facts.items() if f['scope']=='job']),('campaignFacts',[]),('insights',[])]:c[name]={'ok':True,'value':{'nodes':rows,'count':len(rows)}}
try:p5_prepare(dict(c))
except ValueError as error:assert str(error)=='maxJudgements preflight'
else:raise AssertionError('missing whole-run repair reservation')
# Last-fact removal retires valid insights and failure markers alike.
c.update(maxJudgements=256,customerFacts={'ok':True,'value':{'nodes':[],'count':0}},jobFacts={'ok':True,'value':{'nodes':[],'count':0}},state={'scopes':[]})
c['insights']={'ok':True,'value':{'nodes':[{'type':'insight','name':'Insight Customer 90001','content':content('Für Jobs beim Kunden Beispiel Personal GmbH gilt:',{'extractOutcome':'contract-failure','inputFingerprint':'old'})}],'count':1}}
p5_apply(c,True)
assert len(c['plan']['deleteNodes'])==1 and c['plan']['deleteNodes'][0]['ifNoOutgoingContext']=='derived-from'
assert c['plan']['replaceEdges'][0]['target'] is None
print('whole-run repair reservation and obsolete marker guarded cleanup pass')
# REV11 bounded writes and E-P: use the exact E domain input prepared above.
facts.pop('Fact Job 900101 | demand | skills: scannerbedienung')
escopes,_,_=p5_scopes(90001,reference,jobs,facts,256,'Beispiel Personal GmbH')
for escope in escopes:
 selected=[facts[k] for k in escope['keys']]
 draft=[{'category':f['category'],'check':'Prüfe die belegte Anforderung.','strength':'must','basis':[i]} for i,f in enumerate(selected)]
 pages=p5_basis_pages(escope,selected,draft,{},'2026-12-17T00:00:00Z',256)
 plans=p5_scope_plans(escope,selected,facts,None,draft,{},reference,'2026-12-17T00:00:00Z',plan_bytes=2048,page_bytes=256)
 assert all(len(compact(plan).encode())<=2048 for plan in plans)
 assert all(len(page.encode())<=256 for page in pages)
 assert 'pending' in plans[0]['nodes'][0]['content']
 assert plans[-1].get('markers')
 if escope['key']=='Insight Customer 90001':assert len(pages)==2,len(pages)
 print('E-P '+escope['key']+' pages='+str(len(pages))+' plans='+str(len(plans))+' bytes='+str([len(compact(p).encode()) for p in plans]))

large=[fixture_fact(900000000+i,topic='scannerbedienung') for i in range(400)]
scope={'key':'Insight Customer 9','jobs':list(range(400)),'fingerprint':'0'*64,'labels':p5_labels('Insight Customer 9','Synthetic customer',{}, {'areas':[]})}
draft=[{'category':'skills','check':'Prüfe.','strength':'must','basis':list(range(400))}]
bounded=p5_scope_plans(scope,large,{f['key']:f for f in large},None,draft,{}, {'referenceVersion':'test'},'2026-12-17T00:00:00Z')
assert len(bounded)>1 and all(len(compact(plan).encode())<=24576 for plan in bounded)
print('REV11 400fact bounded plans='+str(len(bounded))+' bytes='+str([len(compact(plan).encode()) for plan in bounded]))
# Maximum-page Unicode/quote discriminator. Bound BOTH compact plan and the
# native wrapper's ASCII-escaped physical stdout, never assume a UTF8 ratio.
large=[fixture_fact(900000000+i,topic='Ä'*30+'"\\') for i in range(400)]
draft=[{'category':'skills','check':'Prüfe.','strength':'must','basis':[0]}]
history={str(i):{'reason':'Ä'*30+'"\\','stage':'merge 2','merged':True} for i in range(1,400)}
bounded=p5_scope_plans(scope,large,{f['key']:f for f in large},None,draft,history,{'referenceVersion':'test'},'2026-12-17T00:00:00Z')
pages=p5_basis_pages(scope,large,draft,history,'2026-12-17T00:00:00Z')
assert max(len(p.encode()) for p in pages)>12000
assert all(p5_plan_stdout_bytes(p)<=65536 and len(compact(p).encode())<=24576 for p in bounded)
print('Unicode basis maxPage='+str(max(len(p.encode()) for p in pages))+' maxPlan='+str(max(len(compact(p).encode()) for p in bounded))+' maxNativeStdout='+str(max(p5_plan_stdout_bytes(p) for p in bounded)))
for escope in escopes:
 selected=[facts[k] for k in escope['keys']]
 draft=[{'category':f['category'],'check':'Prüfe.','strength':'must','basis':[i]} for i,f in enumerate(selected)]
 text='\n'.join(p5_basis_pages(escope,selected,draft,{},'2026-12-17T00:00:00Z'))
 expected={f['key']:p5_ordered_checks(draft).index(next(check for check in draft if i in check['basis']))+1 for i,f in enumerate(selected)}
 for key,number in expected.items():assert key+' → checks '+str(number) in text
 assert 'omitted:' not in text
print('E exact basis sorted keys/check numbers verified against rendered category/strength order')
try:p5_basis_pages(scope,large,[],{},'2026-12-17T00:00:00Z')
except RuntimeError as error:assert str(error)=='basis coverage code defect'
else:raise AssertionError('code coverage defect misclassified')
