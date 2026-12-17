"""Generate PUBLIC synthetic test artifact only; never used by command/runtime."""
import pathlib,json,sys
base=pathlib.Path('internal/process/artifacts')
ns={}
for name in ['feedback-common.py','feedback-scopes.py','feedback-ingest.py','feedback-workflow.py','feedback-consolidation.py','feedback-guidance.py']:
 exec((base/name).read_text(),ns)
globals().update(ns)
def row(i,t,k,body):return {'id':i,'type':t,'name':k,'content':body}
def listing(nodes):return {'nodes':nodes,'count':len(nodes)}
reference={'referenceVersion':'public-native-load','areas':[],'stateAliases':{}}
jobs=[];facts=[];feedback=[]
for j in range(1,741):
 jobs.append(row(j,'job','Job '+str(j),content('PUBLIC SYNTHETIC',{'title':'PUBLIC SYNTHETIC','mgoCategory':{'value':(j-1)//2+1,'label':'public'},'expertise':0})))
 refs=[]
 for n in range(2):
  topic='Topic skills: public '+str(n);digest=topic_digest(topic);ref=fact_reference('job','demand',digest);refs.append(ref)
  key=resolve_fact_reference(ref,{'jobId':j,'campaignId':1,'customerId':11})
  facts.append(row(1000+j*2+n,'fact',key,content('PUBLIC SYNTHETIC',{'polarity':'demand','scope':'job','category':'skills','topic':topic,'extractionVersion':'feedback-extract/4'})))
 feedback.append(row(10000+j,'feedback','Feedback rating '+str(j),content('PUBLIC SYNTHETIC',{'jobId':j,'campaignId':1,'customerId':11,'kind':'rating','derivations':encode_derivations(refs),'pending':'','derivedFingerprint':'a'*64,'evidenceAt':'2026-12-17T00:00:00Z','text':'public'})))
for node in feedback:
 fields=parse_fields(node['content']);fields['text']=''
 prototype={'ref':'n0000000000000000','type':'feedback','key':node['name'],'name':node['name'],'content':content('PUBLIC SYNTHETIC',fields),'skipEmbedding':False}
 fields['text']='p'*(1279-node_bytes(prototype))
 node['content']=content('PUBLIC SYNTHETIC',fields)
data={'reference':listing([row(1,'location-reference','Location reference',compact(reference))]),'customerFacts':listing([]),'jobFacts':listing(facts),'campaignFacts':listing([]),'factFeedback':listing([]),'jobFactFeedback':listing(feedback),'campaignFactFeedback':listing([]),'jobs':listing(jobs),'insights':listing([]),'basis':listing([]),'universe':listing(feedback)}
c={'customerId':11,**{({'factFeedback':'customerFeedback','jobFactFeedback':'jobFeedback','campaignFactFeedback':'campaignFeedback'}.get(k,k)):{'ok':True,'value':v} for k,v in data.items() if k not in ('basis','universe')}}
r,j,f,o=p5_dataset(c);scopes,_,_=p5_scopes(11,r,j,f,256)
insights=[];pages=[]
for index,scope in enumerate(scopes):
 selected=[f[k] for k in scope['keys']]
 # Force many legitimate small pages for fine scopes; customer page packing
 # uses the actual authored cap. Every fact has explicit omission coverage.
 history={str(i):['too-vague','single',False] for i in range(len(selected))}
 # p5_basis_pages accepts canonical authored history string reasons.
 history={str(i):'too-vague' for i in range(len(selected))}
 texts=p5_basis_pages(scope,selected,[],history,'2026-12-17T00:00:00Z',page_bytes=12288 if scope['row']==9 else 260)
 fields={**scope['labels']['fields'],'customerLabelSource':'name','inputFingerprint':scope['fingerprint'],'basisPages':len(texts),'extractOutcome':'valid','consolidatedAt':'2026-12-17T00:00:00Z'}
 node=row(20000+index,'insight',scope['key'],content('PUBLIC SYNTHETIC',fields))
 node['edges']=[{'sourceId':node['id'],'targetId':next(x['id'] for x in facts if x['name']==key),'linkType':'Unidirectional','context':'derived-from'} for key in scope['keys']]
 insights.append(node)
 for part,text in enumerate(texts,1):pages.append(row(30000+len(pages),'insight-basis',p5_basis_key(scope['key'],part),text))
data['insights']=listing(insights);data['basis']=listing(pages)
if '--guidance-answer' in sys.argv:
 print(json.dumps({'answer':guidance_answer([{'row':9,'key':'Insight Customer 11'}],{'ok':True,'value':{'nodes':[node for node in insights if p5_key(node)=='Insight Customer 11']}})},separators=(',',':'),ensure_ascii=False))
else:
 print(json.dumps(data,separators=(',',':'),ensure_ascii=False))
