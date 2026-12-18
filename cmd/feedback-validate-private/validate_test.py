def safe_guidance(answer):
    rows=[entry['row'] for entry in answer['skipped']]
    result={'found':answer['found'],'skippedRows':rows,'skippedCount':len(rows),'skippedContractFailureByRow':{'row'+str(i):rows.count(i) for i in range(1,10)}}
    if answer['found']:result.update(scopeRow=answer['scope']['row'],insightId=answer['insightId'])
    return result

import json

def rejects(code, f):
    try:f()
    except (ValueError, KeyError) as e:
        assert str(e)==code,(str(e),code)
    else:raise AssertionError('accepted '+code)

scope={'key':'Insight Customer 11','fingerprint':'frozen','row':9}
fields={'inputFingerprint':'frozen','basisPages':1,'consolidatedAt':'now'}
page='Insight Customer 11\nfrozen\nnow\n1\nfactA → checks 1'
assert private_basis(scope,fields,[page],['factA'],['factA'],{'factA':11},11)['matches']
rejects('basis_mismatch',lambda:private_basis(scope,fields,[page],['factA'],['factB'],{'factA':11,'factB':11},11))
rejects('foreign_customer',lambda:private_basis(scope,fields,[page],['factA'],['factA'],{'factA':12},11))
rejects('missing_page',lambda:private_basis(scope,fields,[],[],[],{},11))
rejects('stale_fingerprint',lambda:private_basis(scope,dict(fields,inputFingerprint='stale'),[page],['factA'],['factA'],{'factA':11},11))
rejects('duplicate_identity',lambda:private_basis(scope,fields,[page],['factA','factA'],['factA'],{'factA':11},11))
assert private_lexical(False,None,b'new')=='newText'
assert private_lexical(True,None,b'new')=='unavailable'
assert private_lexical(True,b'new',b'new')=='sameText'
assert private_lexical(True,b'old',b'new')=='editedText'
scopes=[{'row':1,'key':'fine'},{'row':9,'key':'coarse'}]
marker={'id':1,'name':'fine','type':'insight','content':content('marker',{'extractOutcome':'contract-failure'})}
valid={'id':2,'name':'coarse','type':'insight','content':content('safe sentinel',{'extractOutcome':'valid','consolidatedAt':'now'})}
reply={'found':True,'scope':{'row':9,'label':'coarse'},'text':'safe sentinel','consolidatedAt':'now','insightId':2,'skipped':[{'row':1,'reason':'contract-failure'}]}
assert private_guidance_summary(scopes,[marker,valid],safe_guidance(reply))['insightId']==2
rejects('guidance_mismatch',lambda:private_guidance_summary(scopes,[marker,valid],dict(safe_guidance(reply),insightId=1)))
assert not private_guidance_summary(scopes,[],safe_guidance({'found':False,'skipped':[]}))['found']
assert not private_guidance_summary(scopes,[marker],safe_guidance({'found':False,'skipped':reply['skipped']}))['found']
assert private_inventory(11,[],[])['complete']
row={'id':2,'name':scope['key'],'type':'insight','content':content('sentinel',dict(fields,scopeShape=9,customerId=11,customerLabelSource='fallback',extractOutcome='valid'))}
assert private_inventory(11,[row],[scope])['fallbackLabelCustomer']
rejects('foreign_scope',lambda:private_inventory(12,[row],[scope]))
rejects('duplicate_identity',lambda:private_inventory(11,[row,row],[scope]))
ledger={k:0 for k in ('attemptedCalls','terminalReplies','modelOrTransportAborted','UNKNOWN','resendCount','replayAttempted','replayCompleted','replayAborted')}
assert private_ledger(ledger)
rejects('unknown_hold',lambda:private_ledger(dict(ledger,attemptedCalls=1,UNKNOWN=1)))
# Actual cross-language sizing equality is asserted against Go marshaling by
# the invoking Go test for Unicode, HTML escapes, controls and astral text.
value={'ref':'n0000000000000000','type':'feedback','key':'Feedback rating 1','name':'Feedback rating 1','content':'é<&>\u2028\u2029\n😀','skipEmbedding':False}
print(json.dumps({'native':native_bytes(value),'predicate':node_bytes(value),'value':value}))
assert private_rates([{'class':'newText','outcome':'facts'},{'class':'editedText','outcome':'contractFailure'},{'class':'unavailable'}])['classes']['editedText']=={'terminal':1,'contractFailure':1,'inputTooLarge':0}
assert private_prior_text({'textStored':'no'},[],'rating',1) is None
assert private_prior_text({'text':'<exact>é'},[],'rating',1)==b'<exact>\xc3\xa9'
payload=compact({'text':'sentinel'})
fp=hashlib.sha256(payload.encode()).hexdigest()
old={'textPages':1,'textBytes':len(payload.encode()),'textFingerprint':fp,'textStored':'yes'}
page={'name':text_page_key('rating',1,1,fp),'type':'feedback-text','content':payload}
assert private_prior_text(old,[page],'rating',1)==b'sentinel'
assert private_prior_text(old,[],'rating',1) is None
assert private_prior_text(old,[dict(page,content='stale')],'rating',1) is None
snapshot={'snapshotAt':'2026-12-17T00:00:00Z','application':{'applicationId':1,'created':'2026-12-17T00:00:00Z'},'applicant':{'applicantId':2},'customer':{'customerId':11,'name':'public'},'campaign':{'campaignId':3,'name':'public'},'job':{'jobId':4,'title':'public','language':'de','expertise':1,'mgoCategory':{'value':1,'label':'public'},'seniority':{'value':0,'label':'public'},'city':'public','targetProfile':{}},'feedback':{'rating':'ThumbsDown','commentSource':'Manual','comment':'public exact text'}}
classification=private_before_ingest(snapshot,[],{})
assert classification=={'complete':True,'units':{'rating':{'lexicalClass':'newText','oldTextAvailable':False}}}
rejects('invalid_question',lambda:private_question({'customerId':11,'unknown':'sentinel'}))

second=dict(marker,id=3,name='middle')
chain=[{'row':1,'key':'fine'},{'row':2,'key':'middle'},{'row':9,'key':'coarse'}]
actual=safe_guidance(guidance_answer(chain,{'ok':True,'value':{'nodes':[marker,second,valid]}}))
assert private_guidance_summary(chain,[marker,second,valid],actual)['found']
rejects('guidance_mismatch',lambda:private_guidance_summary(chain,[marker,second,valid],dict(actual,skippedRows=[2,1])))
for patch in [{'skippedRows':[1,1]},{'skippedRows':[0,2]},{'skippedRows':['1',2]},{'skippedCount':1},{'insightId':99},{'scopeRow':8},{'text':'PRIVATE SENTINEL'},{'skippedContractFailureByRow':{}}]:
    rejects('guidance_mismatch',lambda patch=patch:private_guidance_summary(chain,[marker,second,valid],dict(actual,**patch)))
rejects('guidance_mismatch',lambda:private_guidance_summary(chain,[marker,second,valid],reply))
