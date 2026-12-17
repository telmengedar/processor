"""Authored P5 domain logic. No graph/network/model access from Python."""
from collections import defaultdict, Counter
from datetime import datetime as p5_datetime, timezone as p5_timezone

CONSOLIDATION_VERSION = 'feedback-consolidate/5'
CHUNK_BYTES = 20480
MIN_JOBS = 2
CATEGORIES = ['experience','languages','certificates','education','location','tasks','skills','other']


def p5_key(row):
    return row['name'].split(' — ', 1)[0]


def p5_rows(envelope, kind):
    if not envelope.get('ok'):
        raise ValueError('graphList failed')
    value = envelope['value']
    if value['count'] != len(value['nodes']):
        raise ValueError('incomplete graphList')
    rows = value['nodes']
    if any(n['type'] != kind for n in rows):
        raise ValueError('unexpected type')
    keys = [p5_key(n) for n in rows]
    if len(set(keys)) != len(keys):
        raise ValueError('duplicate identity')
    return rows


def p5_value(value):
    return value.get('value') if isinstance(value, dict) else value


def p5_date(fact):
    value=fact['latestEvidenceAt']
    if not isinstance(value,str) or not value.endswith('Z'):raise ValueError('latestEvidenceAt must be UTC')
    instant=p5_datetime.fromisoformat(value[:-1]+'+00:00')
    if instant.tzinfo is None:raise ValueError('latestEvidenceAt must be UTC instant')
    return value



def p5_evidence_instant(value):
    import re
    instant=p5_datetime.fromisoformat(value[:-1]+'+00:00')
    from datetime import date
    fraction=None
    for end in [10,8,7]:
        try:date.fromisoformat(value[:end])
        except ValueError:continue
        fraction=re.search(r'[.,]([0-9]+)$',value[end+1:-1])
        break
    return instant.replace(microsecond=0),fraction.group(1).rstrip('0') if fraction else ''


def p5_latest(facts):
    return max((p5_date(fact) for fact in facts),key=p5_evidence_instant,default='')


def p5_dataset(c):
    reference_rows = p5_rows(c.pop('reference'), 'location-reference')
    if len(reference_rows) != 1:
        raise ValueError('expected one reference')
    reference = json.loads(reference_rows[0]['content'])
    jobs = {}
    for row in p5_rows(c.pop('jobs'), 'job'):
        fields = parse_fields(row['content'])
        jobs[p5_key(row)] = fields
    facts = {}
    seen_facts = set()
    for source in ['customerFacts','jobFacts','campaignFacts']:
        for row in p5_rows(c.pop(source), 'fact'):
            key = p5_key(row)
            if key in seen_facts:
                raise ValueError('duplicate fact')
            seen_facts.add(key)
            fact = fact_record(row)
            target = key[5:].split(' | ',1)[0]
            fact['target'] = target
            if target.startswith('Job '):
                job = jobs[target]
                fact.update(jobTitle=job['title'], jobCity=job.get('city',''), jobIdentity=target)
            facts[key] = fact
    supporters = defaultdict(set)
    dates = {}
    feedback_rows = {}
    for source in ['customerFeedback','jobFeedback','campaignFeedback']:
        envelope = c.pop(source)
        rows = p5_rows(envelope,'feedback')
        if len(rows)>740:raise ValueError('listing_limit')
        for row in rows:
            identity=row['id']
            if type(identity) is not int or identity<=0:raise ValueError('invalid feedback id')
            if identity in feedback_rows:
                if feedback_rows[identity]!=row:raise ValueError('feedback data drift')
                continue
            feedback_rows[identity]=row
            committed=committed_feedback_record(row)
            if committed is None:
                if row.get('content') and parse_fields(row['content'])['customerId']!=c['customerId']:raise ValueError('foreign feedback customer')
                continue
            if committed['customerId']!=c['customerId']:raise ValueError('foreign feedback customer')
            for fact_key in set(committed['factKeys']):
                if fact_key not in facts:raise ValueError('committed derivation missing fact')
                supporters[fact_key].add(identity)
                instant=p5_evidence_instant(p5_date({'latestEvidenceAt':committed['evidenceAt']}))
                if fact_key not in dates or instant>dates[fact_key][0]:dates[fact_key]=(instant,committed['evidenceAt'])
    facts={key:dict(fact,support=len(supporters[key]),latestEvidenceAt=dates[key][1]) for key,fact in facts.items() if supporters[key]}
    old = {p5_key(n): n for n in p5_rows(c.pop('insights'), 'insight')}
    return reference, jobs, facts, old


def p5_scopes(customer_id, reference, jobs, facts, max_judgements, customer_name=None):
    base = 'Insight Customer ' + str(customer_id)
    customer_facts = {k for k,f in facts.items() if f['target'] == 'Customer '+str(customer_id)}
    candidates = {base: {'keys':set(facts), 'jobs':set(), 'ancestors':[],'row':9}}
    by_target=defaultdict(set)
    for key,fact in facts.items():by_target[fact['target']].add(key)
    for job_key, job in sorted(jobs.items()):
        job_facts = by_target.get(job_key,set())
        if not job_facts:
            continue
        chain_job = dict(job, mgoCategory=p5_value(job.get('mgoCategory')), expertise=p5_value(job.get('expertise')))
        entries=scope_entries(customer_id,chain_job,reference)
        chain=[entry['key'] for entry in entries]
        for i,key in enumerate(chain):
            scope = candidates.setdefault(key, {'keys':set(customer_facts), 'jobs':set(), 'ancestors':chain[i+1:],'row':entries[i]['row']})
            scope['keys'].update(job_facts)
            scope['jobs'].add(job_key)
    result, rejected1, rejected2 = [], 0, 0
    # Structural ancestor lists, rather than textual prefixes, govern coarse order.
    materialised = {}
    for key,candidate in sorted(candidates.items(), key=lambda x:(len(x[1]['ancestors']),x[0])):
        if not candidate['keys']:
            continue
        if key != base and len(candidate['jobs']) < MIN_JOBS:
            rejected1 += 1
            continue
        ancestor = next((materialised[a] for a in candidate['ancestors'] if a in materialised),None)
        if ancestor is not None and candidate['keys'] == ancestor['keys']:
            rejected2 += 1
            continue
        candidate.update(key=key, keys=sorted(candidate['keys']))
        # Compare as sets before storing sorted order.
        materialised[key] = dict(candidate, keys=set(candidate['keys']))
        selected = [facts[k] for k in candidate['keys']]
        customer_name = customer_name or next((j.get('customerName') for j in jobs.values() if j.get('customerName')), 'Kunde '+str(customer_id))
        labels = p5_labels(key, customer_name, jobs, reference,candidate['row'])
        candidate['labels'] = labels
        candidate['fingerprint'] = fingerprint({'consolidationVersion':CONSOLIDATION_VERSION,'referenceVersion':reference['referenceVersion'],'minJobs':MIN_JOBS,'scope':key,'labels':labels['judgement'],'chunkBytes':CHUNK_BYTES,'mergeNewDrafts':3,'maxJudgements':max_judgements,'facts':[{k:f.get(k) for k in ['key','statement','polarity','support','latestEvidenceAt']} for f in selected]})
        candidate['jobs'] = sorted(candidate['jobs'])
        result.append(candidate)
    return result, rejected1, rejected2


def p5_projection(fact, index):
    return {'handle':'f'+str(index), **{k:fact[k] for k in ['statement','polarity','category','scope','support','latestEvidenceAt','jobTitle','jobCity'] if k in fact},'topic':fact['topic'].split(': ',1)[1]}


def p5_strict(raw, handles):
    def pairs(items):
        obj={}
        for key,value in items:
            if key in obj: raise ValueError('duplicate property')
            obj[key]=value
        return obj
    value=json.loads(raw, object_pairs_hook=pairs, parse_constant=lambda x: (_ for _ in ()).throw(ValueError('nonfinite')))
    def shape(obj, required, optional=()):
        if not isinstance(obj,dict) or not set(required)<=set(obj) or set(obj)-set(required)-set(optional): raise ValueError('closed shape')
    def text(v):
        if not isinstance(v,str) or not v.strip(): raise ValueError('nonblank string required')
        v.encode('utf-8')
    shape(value,['checks','omitted'])
    if not isinstance(value['checks'],list) or not 1<=len(value['checks'])<=15 or not isinstance(value['omitted'],list): raise ValueError('list bounds')
    covered=set()
    for check in value['checks']:
        shape(check,['category','check','strength','basis'],['condition'])
        if check['category'] not in CATEGORIES or check['strength'] not in ['must','plus','accepted']: raise ValueError('enum')
        text(check['check'])
        if 'condition' in check: text(check['condition'])
        if not isinstance(check['basis'],list) or not check['basis']: raise ValueError('basis required')
        for h in check['basis']:
            text(h)
            if h not in handles: raise ValueError('foreign handle')
            covered.add(h)
    for omission in value['omitted']:
        shape(omission,['handle','reason']); text(omission['reason']);text(omission['handle'])
        if omission['reason'] not in P5_REASONS:raise ValueError('omission reason code')
        if omission['handle'] not in handles: raise ValueError('foreign omission')
        covered.add(omission['handle'])
    if covered != set(handles): raise ValueError('incomplete coverage')
    return value


def p5_expand(value, mapping, history, merge=False):
    checks=[]
    for check in value['checks']:
        check=dict(check); check['basis']=sorted({i for h in check['basis'] for i in mapping[h]});checks.append(check)
    for omission in value['omitted']:
        for i in mapping[omission['handle']]:
            history[str(i)] = ('merged away: ' if merge else '')+omission['reason']
    return checks


def p5_render(scope, facts, draft, history, reference, at, failed_stage=None):
    sentence=scope['labels']['sentence']
    fields={**scope['labels']['fields'],'customerLabel':scope['labels']['customer'],'customerLabelSource':scope['labels']['customerLabelSource'],'evidenceJobs':None if scope['labels']['fields']['scopeShape']==9 else len(scope['jobs']),'inputCount':len(facts),'inputFingerprint':scope['fingerprint'],'consolidationVersion':CONSOLIDATION_VERSION,'referenceVersion':reference['referenceVersion'],'minJobs':MIN_JOBS,'consolidatedAt':at,'checkCount':0 if failed_stage else len(draft),'extractOutcome':'contract-failure' if failed_stage else 'valid','failedStage':failed_stage}
    if failed_stage:
        return content(sentence+'\nFür diesen Geltungsbereich liegt keine gültige Auswertung vor.',fields)
    covered={i for check in draft for i in check['basis']}
    if covered | {int(i) for i in history} != set(range(len(facts))): raise RuntimeError('original fact coverage lost')
    lines=[sentence]
    for number,check in enumerate(p5_ordered_checks(draft),1):
        support=p5_support(facts,check['basis'])
        lines.append(str(number)+'. '+check['category']+': '+check['check']+(' ('+check['condition']+')' if 'condition' in check else '')+' [Support '+str(support)+']')
    counts=Counter(P5_REASONS.get(p5_omission(reason)[0],p5_omission(reason)[0]) for i,reason in history.items() if int(i) not in covered)
    lines.extend(str(n)+' nicht übernommen: '+reason for reason,n in sorted(counts.items()))
    rendered=content('\n'.join(lines),fields)
    if len(rendered.encode())>5120: raise ValueError('rendered_content_bytes_exceeded')
    return rendered


def p5_plan(scope, facts, old, rendered, failed=False):
    key=scope['key']; customer='Customer '+key.split('Customer ',1)[1].split(' | ',1)[0]
    plan={k:[] for k in ['nodes','lookups','ensureEdges','replaceEdges','removeEdges','deleteNodes','markers']}
    plan['nodes']=[{'ref':'i','type':'insight','key':key,'name':key+' — '+scope['labels']['label'],'content':old['content'] if old else content(scope['labels']['sentence'], {}),'skipEmbedding':False}]
    plan['markers']=[{'ref':'i','content':rendered}]
    plan['lookups']=[{'ref':'customer','type':'customer','key':customer}]
    plan['ensureEdges']=[{'source':'i','target':'customer','context':'applies-to','linkType':'Unidirectional'}]
    desired=[] if failed else facts
    for i,fact in enumerate(desired):
        ref='f'+str(i);plan['lookups'].append({'ref':ref,'type':'fact','key':fact['key']})
        plan['ensureEdges'].append({'source':'i','target':ref,'context':'derived-from','linkType':'Unidirectional'})
    return plan


def p5_load(c):
    reference,jobs,facts,old=p5_dataset(c)
    customer_rows=p5_rows(c.pop('customer'),'customer')
    if len(customer_rows)!=1: raise ValueError('customer identity missing')
    customer=parse_fields(customer_rows[0]['content'])
    if customer.get('customerId') != c['customerId']: raise ValueError('customerId mismatch')
    name=customer.get('name','')
    if not isinstance(name,str): raise ValueError('customer name must be string')
    customer_name=name.strip() or 'Kunde '+str(c['customerId'])
    for job in jobs.values(): job['customerName']=customer_name
    scopes,r1,r2=p5_scopes(c['customerId'],reference,jobs,facts,c['maxJudgements'],customer_name)
    for scope in scopes:
        scope['labels']['customerLabelSource']='name' if name.strip() else 'fallback'
    return reference,facts,old,scopes,r1,r2


def p5_prepare(c):
    reference,facts,old,scopes,r1,r2=p5_load(c)
    for key in set(old)-{scope['key'] for scope in scopes}:p5_stored_row(old[key])
    total=0;applies=0;visits=16
    changed=[scope for scope in scopes if (parse_fields(old[scope['key']]['content']) if scope['key'] in old else {}).get('inputFingerprint')!=scope['fingerprint']]
    try:
        planned_measurements=p5_measurement_plan(changed,facts,c.get('contextBytes',32768))
    except ValueError:
        c.clear();c['route']='capacity';return {'mode':'result','value':{'status':'failed','reason':'capacity','scope':'measurements','llmCalls':0}}
    measurement_reserve=128+28*planned_measurements
    if len(p5_encoded({'measurements':{'version':2,'complete':False,'chunkBytes':CHUNK_BYTES,'packedStages':''}}))>128:raise ValueError('measurement envelope')
    receipt_bound=[{'key':scope['key'],'row':scope['row'],'outcome':'contract-failure','failedStage':'merge 256','failedStageKind':'merge','failedStageOrdinal':256,'created':False,'chunks':256,'merges':256} for scope in scopes]
    if len(p5_encoded(receipt_bound))+512>1024:
        c.clear();c['route']='capacity';return {'mode':'result','value':{'status':'failed','reason':'capacity','scope':'run-control','llmCalls':0}}
    for scope in scopes:
        previous=parse_fields(old[scope['key']]['content']) if scope['key'] in old else {}
        if previous.get('inputFingerprint')!=scope['fingerprint']:
            selected=[facts[k] for k in scope['keys']]
            try:capacity=p5_capacity_plan(scope,selected,c.get('contextBytes',32768),measurement_reserve)
            except ValueError as error:
                if str(error).startswith('capacity:'):
                    c.clear();c['route']='capacity';return {'mode':'result','value':{'status':'failed','reason':'capacity','scope':scope['key'],'llmCalls':0}}
                raise
            stages=len(capacity['schedule'])
            total+=2*stages
            reserve_history={}
            reserve_draft=[{'category':'other','check':'Prüfe.','strength':'must','basis':list(range(len(selected)))}]
            reserved=p5_scope_plans(scope,selected,facts,old.get(scope['key']),reserve_draft,reserve_history,reference,'2000-01-01T00:00:00.000000+00:00',plan_bytes=c.get('planBytes',PLAN_BYTES),page_bytes=c.get('basisPageBytes',BASIS_PAGE_BYTES))
            reserved_count=len(reserved)+min(MAX_BASIS_PAGES,len(selected))
            applies+=reserved_count;visits+=6*stages+5+3*reserved_count
        elif previous.get('customerLabel')!=scope['labels']['customer'] or previous.get('customerLabelSource')!=scope['labels']['customerLabelSource']:
            applies+=1;visits+=5
    if total>c['maxJudgements']: raise ValueError('maxJudgements preflight')
    cleanup_count=len(p5_cleanup_plans(old,{s['key'] for s in scopes},c.get('planBytes',PLAN_BYTES)))
    visits+=3*cleanup_count;applies+=cleanup_count
    if visits>c.get('maxVisits',4096) or applies+10+total>c.get('maxDispatches',1024):raise ValueError('write visit preflight')
    bound=c.get('contextBytes',32768)
    c.clear()
    return {'mode':'result','value':{'measurementReserve':measurement_reserve,'measurementN':planned_measurements,'packedStages':'','plannedJudgements':total,'plannedApplies':applies,'plannedVisits':visits,'cursor':0,'calls':0,'scopes':[],'rejectedRule1':r1,'rejectedRule2':r2,'stage':0,'drafts':[],'history':{},'repair':False,'bound':bound,'chunkCalls':0,'mergeCalls':0,'fallbackLabels':0,'at':p5_datetime.now(p5_timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ')}}


def p5_stage(scope, facts, state):
    plan=p5_capacity_plan(scope,facts,state.get('bound',32768),state.get('measurementReserve',0))
    chunks=plan['chunks'];g=plan['g']
    index=state['stage']
    # Interleave chunks and rolling merges; carry plus at most three new drafts.
    schedule=[]
    for i,chunk in enumerate(chunks):
        schedule.append(('chunk',i))
        if i>0 and (i%g==0 or i==len(chunks)-1):schedule.append(('merge',(i+g-1)//g))
    kind,n=schedule[index]
    if kind=='chunk':
        chunk=chunks[n];indices=chunk['indices']
        return {'scope':scope['labels']['judgement'],'facts':[p5_projection(facts[i],i) for i in indices],'split-topic':chunk['split']},{'f'+str(i):[i] for i in indices},kind,('single' if len(chunks)==1 else 'chunk '+str(n+1)),len(schedule)
    mapping={};lines=[]
    for draft in state['drafts']:
        for check in draft:
            h='c'+str(len(lines));mapping[h]=check['basis']
            basis=[facts[i] for i in check['basis']]
            lines.append({**{k:v for k,v in check.items() if k!='basis'},'handle':h,'topics':sorted({f['topic'].split(': ',1)[1] for f in basis}),'support':p5_support(facts,check['basis']),'latestEvidenceAt':p5_latest(basis),'split-topic':any(ch['split'] and set(ch['indices'])&set(check['basis']) for ch in chunks)})
    return {'scope':scope['labels']['judgement'],'checks':lines},mapping,kind,'merge '+str(n),len(schedule)


def p5_judge(c):
    reference,all_facts,old,scopes,_,_=p5_load(c)
    state=c.pop('state');scope=scopes[state['cursor']];facts=[all_facts[k] for k in scope['keys']]
    p5_unpack(state,scope,facts)
    projection,mapping,kind,label,count=p5_stage(scope,facts,state)
    c.clear();c.update(projection)
    return {'mode':'continue'}


def p5_check(c):
    reference,all_facts,old,scopes,_,_=p5_load(c)
    state=c.pop('state');scope=scopes[state['cursor']];facts=[all_facts[k] for k in scope['keys']]
    raw=c.pop('reply')['reply'];p5_unpack(state,scope,facts)
    projection,mapping,kind,label,count=p5_stage(scope,facts,state)
    measurement=p5_measurement_begin(state,scope,projection,mapping,kind,label)
    state['calls']+=1
    counter='mergeCalls' if kind=='merge' else 'chunkCalls'
    state[counter]=state.get(counter,0)+1
    try:
        value=p5_strict(raw,mapping)
        history=dict(state['history']);draft=p5_expand(value,mapping,history,kind=='merge')
        for i,reason in list(history.items()):
            if state['history'].get(i)!=reason:history[i]={'reason':reason.removeprefix('merged away: ') if kind=='merge' else reason,'stage':label,'merged':kind=='merge'}
        p5_draft_caps(draft,facts)
        if state['stage']==count-1:
            p5_render(scope,facts,draft,history,reference,state['at'])
            p5_basis_pages(scope,facts,draft,history,state['at'],c.get('basisPageBytes',BASIS_PAGE_BYTES))
    except (ValueError,TypeError,KeyError,UnicodeError) as error:
        if not state['repair']:
            state['repair']=True;state['errors']=[str(error)[:200]];route='repair'
        else:
            state['failedStage']=label;state['failedStageKind']=label if label=='single' else kind;state['failedStageOrdinal']=state['stage']+1;route='apply'
    else:
        p5_measurement_accept(measurement,value,mapping)
        state['history']=history
        if kind=='merge':state['drafts']=[draft]
        else:state['drafts'].append(draft)
        state['stage']+=1;state['repair']=False;state.pop('previous',None);state.pop('errors',None)
        route='apply' if state['stage']==count else 'judge'
    p5_measurement_store(state,measurement)
    p5_pack(state,scope,facts)
    c.clear();c.update(state=state,route=route)
    return {'mode':'result','value':None}


def p5_route(c):
    reference,all_facts,old,scopes,_,_=p5_load(c)
    state=c.pop('state')
    while state['cursor']<len(scopes) and scopes[state['cursor']]['key'] in old and p5_unchanged(scopes[state['cursor']],old[scopes[state['cursor']]['key']]):
        state['scopes'].append({'key':scopes[state['cursor']]['key'],'row':scopes[state['cursor']]['row'],'outcome':'unchanged'});state['cursor']+=1
    route='cleanup' if state['cursor']==len(scopes) else p5_capacity_plan(scopes[state['cursor']],[all_facts[k] for k in scopes[state['cursor']]['keys']],state.get('bound',32768),state.get('measurementReserve',0))['schedule'][state['stage']][0]
    if route!='cleanup':
        scope=scopes[state['cursor']]
        if scope['key'] in old and parse_fields(old[scope['key']]['content']).get('inputFingerprint')==scope['fingerprint']:
            route='relabel'
    c.clear();c.update(state=state,route=route)
    return {'mode':'result','value':None}


def p5_checked(c):
    reply=p5_check(c)
    if c['route']=='judge':c['route']='next'
    elif c['route']=='repair':c['route']='repair'
    return reply


def p5_summary(c):
    reference,all_facts,old,scopes,_,_=p5_load(c)
    state=c.pop('state')
    scope=scopes[state['cursor']];failed=state.get('failedStage')
    state['scopes'].append({'key':scope['key'],'row':scope['row'],'outcome':'contract-failure' if failed else 'updated','failedStage':failed,'failedStageKind':state.get('failedStageKind','none'),'failedStageOrdinal':state.get('failedStageOrdinal',0),'created':scope['key'] not in old,'chunks':state.get('chunkCalls',0),'merges':state.get('mergeCalls',0)})
    if scope['labels']['customerLabelSource']=='fallback':state['fallbackLabels']=state.get('fallbackLabels',0)+1
    state.update(cursor=state['cursor']+1,stage=0,drafts=[],history={},repair=False,chunkCalls=0,mergeCalls=0)
    state.pop('record',None)
    state.pop('failedStage',None)
    state.pop('failedStageKind',None);state.pop('failedStageOrdinal',None)
    c.clear();return {'mode':'result','value':state}


def p5_receipt(c):
    report=c.pop('report');state=c.pop('state')
    status='completed' if report['ok'] and report['value']['status']=='COMPLETED' else 'unknown' if report.get('value',{}).get('status')=='UNKNOWN' else 'failed'
    if status=='completed' and any(s['outcome']=='contract-failure' for s in state['scopes']):status='partial'
    for outcome in state['scopes']:
        outcome.setdefault('failedStageKind','none');outcome.setdefault('failedStageOrdinal',0)
    c.clear();return {'mode':'result','value':dict(measurements={'version':2,'complete':True,'chunkBytes':CHUNK_BYTES,'packedStages':state.get('packedStages','')},status=status,plannedJudgements=state.get('plannedJudgements',0),plannedApplies=state.get('plannedApplies',0),plannedVisits=state.get('plannedVisits',0),llmCalls=state['calls'],scopes=state['scopes'],rejectedRule1=state['rejectedRule1'],rejectedRule2=state['rejectedRule2'],fallbackLabels=state.get('fallbackLabels',0),extractsCreated=sum(bool(s.get('created')) for s in state['scopes']),extractsUpdated=sum(s['outcome'] in ['updated','contract-failure','relabelled'] and not s.get('created',False) for s in state['scopes']),extractsUnchanged=sum(s['outcome']=='unchanged' for s in state['scopes']),extractsDeleted=sum(s['outcome']=='deleted' for s in state['scopes']))}


def p5_require_applied(c):
    report=c.pop('report')
    if report.get('value',{}).get('status')=='UNKNOWN':
        c.clear();c['route']='unknown';return {'mode':'result','value':None}
    if not report.get('ok') or report['value']['status']!='COMPLETED':raise ValueError('confirmed scope apply failure')
    c.clear();return {'mode':'result','value':None}


def p5_labels(key, customer_name, jobs, reference,row=9):
    segments=key.split(' | ')
    customer_id=int(segments[0].split('Customer ',1)[1])
    fields={'customerId':customer_id}
    qualifiers=[]; labels=[customer_name]
    category=next((x[13:] for x in segments if x.startswith('Job category ')),None)
    expertise=next((x[10:] for x in segments if x.startswith('Expertise ')),None)
    place=next((x for x in segments if x.startswith(('City ','Area ','Region '))),None)
    if category is not None:
        fields['category']=int(category)
        matching=next(j for j in jobs.values() if str(p5_value(j['mgoCategory']))==category)
        value=matching['mgoCategory']; label=value.get('label',category) if isinstance(value,dict) else category
        labels.append(label);qualifiers.append('der Kategorie '+label)
    if expertise is not None:
        fields['expertise']=int(expertise)
        matching=next(j for j in jobs.values() if str(p5_value(j.get('expertise')))==expertise)
        value=matching['expertise']; label=value.get('label',expertise) if isinstance(value,dict) else expertise
        labels.append('Expertise '+label);qualifiers.append('mit Expertise '+label)
    if place:
        if place.startswith('Area '):
            value=place[5:];fields['areaId']=value
            label=next(a['label'] for a in reference['areas'] if a['id']==value)
            qualifiers.append('im Raum '+label)
        elif place.startswith('City '):
            value=place[5:];fields['city']=value;label=value.rsplit(' / ',1)[-1].title();qualifiers.append('in '+label)
        else:
            value=place[7:];fields['state']=value;label=value.rsplit(' / ',1)[-1].title();qualifiers.append('in '+label)
        labels.append(label)
    fields['scopeShape']=row
    return {'customer':customer_name,'customerLabelSource':'name','judgement':{'scope':fields,'labels':labels[1:]},'label':' · '.join(labels),'sentence':'Für Jobs'+(' '+' '.join(qualifiers) if qualifiers else '')+' beim Kunden '+customer_name+' gilt:','fields':fields}


def p5_unchanged(scope, old):
    fields=parse_fields(old['content'])
    return fields.get('inputFingerprint')==scope['fingerprint'] and fields.get('customerLabel')==scope['labels']['customer'] and fields.get('customerLabelSource')==scope['labels']['customerLabelSource']


def p5_customer(c):
    customer_id=c.pop('customerId');rows=p5_rows(c.pop('customer'),'customer')
    if not rows:
        c.clear();c['route']='not_found';return {'mode':'result','value':None}
    if len(rows)!=1:raise ValueError('listing_limit')
    fields=parse_fields(rows[0]['content'])
    if fields.get('customerId')!=customer_id:raise ValueError('customerId mismatch')
    c.clear();c['route']='found';return {'mode':'result','value':None}


def p5_relabel(c):
    reference,facts,old,scopes,_,_=p5_load(c)
    state=c.pop('state');scope=scopes[state['cursor']];prior=old[scope['key']]
    fields=parse_fields(prior['content'])
    fields.update(customerLabel=scope['labels']['customer'],customerLabelSource=scope['labels']['customerLabelSource'])
    title=prior['content'].split('\nFields\n',1)[0].split('\n',1)
    rendered=content(scope['labels']['sentence']+('\n'+title[1] if len(title)>1 else ''),fields)
    if len(rendered.encode())>5120:raise ValueError('relabel content bound')
    plan={'nodes':[{'ref':'i','type':'insight','key':scope['key'],'name':scope['key']+' — '+scope['labels']['label'],'content':rendered,'skipEmbedding':False}]}
    c.clear();c['plan']=p5_compact_plan(plan);return {'mode':'continue'}


def p5_relabel_summary(c):
    reference,facts,old,scopes,_,_=p5_load(c);state=c.pop('state')
    scope=scopes[state['cursor']];state['scopes'].append({'key':scope['key'],'row':scope['row'],'outcome':'relabelled'})
    state['cursor']+=1
    if scope['labels']['customerLabelSource']=='fallback':state['fallbackLabels']=state.get('fallbackLabels',0)+1
    c.clear();return {'mode':'result','value':state}


def p5_compact_plan(plan):
    # Native refs are private symbolic aliases. Assign shortest legal distinct
    # strings, preserving every immutable type/key identity and graph operation.
    import string
    first=string.ascii_letters+'_'
    tail=first+string.digits+'-'
    names=list(first)
    width=1
    while len(names)<sum(len(plan.get(k,[])) for k in ['nodes','lookups']):
        import itertools
        names.extend(a+''.join(rest) for a in first for rest in itertools.product(tail,repeat=width))
        width+=1
    aliases={row['ref']:names[i] for i,row in enumerate(plan.get('nodes',[])+plan.get('lookups',[]))}
    result={}
    for key,rows in plan.items():
        if not rows:continue
        result[key]=[{field:aliases[value] if field in ['ref','source','target'] and value is not None else value for field,value in row.items()} for row in rows]
    return result

# REV11 write protocol. Plans are rebuilt from native bindings, never retained.
PLAN_BYTES=24576
BASIS_PAGE_BYTES=12288
MAX_BASIS_PAGES=16


def p5_ordered_checks(draft):
    return sorted(draft,key=lambda x:(CATEGORIES.index(x['category']),['must','plus','accepted'].index(x['strength'])))


def p5_basis_pages(scope,facts,draft,history,at,page_bytes=BASIS_PAGE_BYTES):
    checks=p5_ordered_checks(draft)
    roles=defaultdict(list)
    for number,check in enumerate(checks,1):
        for index in check['basis']:
            if not isinstance(index,int) or index<0 or index>=len(facts):raise RuntimeError('basis coverage code defect')
            roles[index].append(number)
    lines=[]
    for i,fact in enumerate(facts):
        if i in roles:role='checks '+', '.join(map(str,sorted(set(roles[i]))))
        elif str(i) in history:
            reason,stage,merged=p5_omission(history[str(i)])
            # Reasons are exact authored output; oversized reasons are repaired,
            # never shortened by code.
            if len(reason.encode())>64:raise ValueError('omission_reason_bytes_exceeded')
            role='omitted: '+('merged away: ' if merged else '')+P5_REASONS.get(reason,reason)+' ('+stage+')'
        else:raise RuntimeError('basis coverage code defect')
        lines.append(fact['key']+' → '+role)
    if len({f['key'] for f in facts})!=len(lines):raise RuntimeError('basis coverage code defect')
    pages=[];current=[]
    def header(n):return scope['key']+'\n'+scope['fingerprint']+'\n'+at+'\n'+str(n)+'\n'
    for line in lines:
        text=header(len(pages)+1)+'\n'.join(current+[line])
        if len(text.encode())>page_bytes:
            if not current:raise ValueError('basis line exceeds page bound')
            pages.append(header(len(pages)+1)+'\n'.join(current));current=[]
        if len((header(len(pages)+1)+line).encode())>page_bytes:raise ValueError('basis line exceeds page bound')
        current.append(line)
    if current:pages.append(header(len(pages)+1)+'\n'.join(current))
    if len(pages)>MAX_BASIS_PAGES:raise ValueError('basis page ceiling')
    return pages


def p5_basis_key(scope_key,part):
    return 'Insight basis '+scope_key[len('Insight '):]+' | part '+str(part)


def p5_drop_basis(plan,scope_key,start,end):
    for part in range(start,end+1):
        ref='b'+str(len(plan.get('nodes',[]))+len(plan.get('lookups',[])))
        key=p5_basis_key(scope_key,part)
        plan.setdefault('nodes',[]).append({'ref':ref,'type':'insight-basis','key':key,'name':key,'content':'','skipEmbedding':True})
        plan.setdefault('replaceEdges',[]).append({'source':ref,'context':'basis-of','target':None})
        plan.setdefault('deleteNodes',[]).append({'ref':ref,'ifNoOutgoingContext':'basis-of'})


def p5_pending(scope,old,page_count):
    prior=parse_fields(old['content']) if old else {}
    prior.update(inputFingerprint='pending',basisPages=max(prior.get('basisPages',0),page_count))
    title=old['content'].split('\nFields\n',1)[0] if old else scope['labels']['sentence']
    return content(title,prior)


def p5_scope_plans(scope,facts,all_facts,old,draft,history,reference,at,failed=None,plan_bytes=PLAN_BYTES,page_bytes=BASIS_PAGE_BYTES):
    pages=[] if failed else p5_basis_pages(scope,facts,draft,history,at,page_bytes)
    rendered=p5_render(scope,facts,draft,history,reference,at,failed)
    fields=parse_fields(rendered);fields['basisPages']=len(pages)
    rendered=content(rendered.split('\nFields\n',1)[0],fields)
    if len(rendered.encode())>5120:raise ValueError('rendered_content_bytes_exceeded')
    plan=p5_plan(scope,facts,old,rendered,bool(failed))
    plan['nodes'][0]['content']=p5_pending(scope,old,len(pages))
    if failed:plan['replaceEdges'].append({'source':'i','context':'derived-from','target':None})
    else:
        for i,key in enumerate(sorted(set(all_facts)-{f['key'] for f in facts})):
            ref='remove'+str(i);plan['lookups'].append({'ref':ref,'type':'fact','key':key})
            plan['removeEdges'].append({'source':'i','target':ref,'context':'derived-from','linkType':'Unidirectional'})
    for part,text in enumerate(pages,1):
        ref='basis'+str(part);key=p5_basis_key(scope['key'],part)
        plan['nodes'].append({'ref':ref,'type':'insight-basis','key':key,'name':key,'content':text,'skipEmbedding':True})
        plan['ensureEdges'].append({'source':ref,'target':'i','context':'basis-of','linkType':'Unidirectional'})
    old_count=parse_fields(old['content']).get('basisPages',0) if old else 0
    p5_drop_basis(plan,scope['key'],len(pages)+1,old_count)
    def bounded(p):
        compacted=p5_compact_plan(p)
        return compacted if len(compact(compacted).encode())<=plan_bytes and p5_plan_stdout_bytes(compacted)<=65536 else None
    small=bounded(plan)
    if small:return [small]
    # First pending upsert preserves the prior visible checklist and records the
    # largest page allocation before creating any new page.
    plans=[{'nodes':[plan['nodes'][0]],'lookups':[plan['lookups'][0]],'ensureEdges':[plan['ensureEdges'][0]]}]
    identities={n['ref']:{'ref':n['ref'],'type':n['type'],'key':n['key']} for n in plan['nodes']+plan['lookups']}
    edge_plan={}
    def add_operation(key,row):
        nonlocal edge_plan
        candidate={k:list(v) for k,v in edge_plan.items()};candidate.setdefault(key,[]).append(row)
        refs={r[f] for k,rows in candidate.items() if k!='lookups' for r in rows for f in ['source','target'] if f in r and r[f] is not None}
        candidate['lookups']=[identities[r] for r in sorted(refs)]
        if bounded(candidate) is None:
            if not edge_plan:raise ValueError('single edge operation exceeds planBytes')
            plans.append(edge_plan);edge_plan={};add_operation(key,row)
        else:edge_plan=candidate
    for key in ['ensureEdges','removeEdges','replaceEdges']:
        for row in plan[key]:
            if key=='ensureEdges' and (row['context']=='basis-of' or row['context']=='applies-to'):continue
            if row.get('context')=='basis-of':continue
            add_operation(key,row)
    if edge_plan:plans.append(edge_plan)
    for node in plan['nodes'][1:1+len(pages)]:
        plans.append({'nodes':[node],'lookups':[identities['i']],'ensureEdges':[{'source':node['ref'],'target':'i','context':'basis-of','linkType':'Unidirectional'}]})
    if old_count>len(pages):
        for part in range(len(pages)+1,old_count+1):
            deletion={};p5_drop_basis(deletion,scope['key'],part,part);plans.append(deletion)
    final_node=dict(plan['nodes'][0]);plans.append({'nodes':[final_node],'markers':plan['markers']})
    result=[]
    for item in plans:
        p=bounded(item)
        if p is None:raise ValueError('planBytes exceeded')
        result.append(p)
    return result


def p5_write_plans(c):
    reference,all_facts,old,scopes,_,_=p5_load(c)
    state=c.pop('state')
    if state.get('cleanup'):return state,p5_cleanup_plans(old,{s['key'] for s in scopes},c.get('planBytes',PLAN_BYTES))
    scope=scopes[state['cursor']];facts=[all_facts[k] for k in scope['keys']]
    p5_unpack(state,scope,facts)
    plans=p5_scope_plans(scope,facts,all_facts,old.get(scope['key']),state['drafts'][0] if not state.get('failedStage') else [],state['history'],reference,state['at'],state.get('failedStage'),c.get('planBytes',PLAN_BYTES),c.get('basisPageBytes',BASIS_PAGE_BYTES))
    p5_pack(state,scope,facts)
    return state,plans


def p5_write_prepare(c):
    state,plans=p5_write_plans(c)
    state.update(writeIndex=0,writeCount=len(plans))
    c.clear();return {'mode':'result','value':state}


def p5_write_apply(c):
    state,plans=p5_write_plans(c)
    if len(plans)!=state['writeCount']:raise ValueError('write plan drift')
    plan=plans[state['writeIndex']]
    c.clear()
    if not plan:return {'mode':'result','value':{'ok':True,'value':{'status':'COMPLETED'}}}
    c['plan']=plan;return {'mode':'continue'}


def p5_write_confirm(c):
    report=c.pop('report');state=c.pop('state')
    if report.get('value',{}).get('status')=='UNKNOWN':
        c.clear();c.update(state=state,route='unknown');return {'mode':'result','value':None}
    if not report.get('ok') or report['value']['status']!='COMPLETED':raise ValueError('confirmed failed write; scope pending; caller bounded resend')
    state['writeIndex']+=1
    route='more' if state['writeIndex']<state['writeCount'] else 'cleanup_done' if state.get('cleanup') else 'done'
    c.clear();c.update(state=state,route=route)
    return {'mode':'result','value':None}


def p5_omission(record):
    if isinstance(record,dict):return record['reason'],record['stage'],record.get('merged',False)
    return record,'single',False


def p5_cleanup_plans(old,active,plan_bytes=PLAN_BYTES):
    plans=[]
    for key in sorted(set(old)-set(active)):
        count=parse_fields(old[key]['content']).get('basisPages',0)
        plan={'lookups':[{'ref':'i','type':'insight','key':key}],'replaceEdges':[{'source':'i','context':'derived-from','target':None}]}
        p5_drop_basis(plan,key,1,count)
        plan['deleteNodes']=plan.get('deleteNodes',[])+[{'ref':'i','ifNoOutgoingContext':'derived-from'}]
        if len(compact(p5_compact_plan(plan)).encode())<=plan_bytes and p5_plan_stdout_bytes(p5_compact_plan(plan))<=65536:plans.append(plan)
        else:
            plans.append({'lookups':[{'ref':'i','type':'insight','key':key}],'replaceEdges':[{'source':'i','context':'derived-from','target':None}]})
            for part in range(1,count+1):
                page={};p5_drop_basis(page,key,part,part);plans.append(page)
            plans.append({'lookups':[{'ref':'i','type':'insight','key':key}],'deleteNodes':[{'ref':'i','ifNoOutgoingContext':'derived-from'}]})
    result=[p5_compact_plan(p) for p in plans]
    if any(len(compact(p).encode())>plan_bytes or p5_plan_stdout_bytes(p)>65536 for p in result):raise ValueError('cleanup plan bound')
    return result or [{}]


def p5_cleanup_prepare(c):
    reference,facts,old,scopes,_,_=p5_load(c);state=c.pop('state')
    active={s['key'] for s in scopes}
    plans=p5_cleanup_plans(old,active,c.get('planBytes',PLAN_BYTES))
    state['scopes'] += [{'key':key,'row':p5_stored_row(old[key]),'outcome':'deleted'} for key in sorted(set(old)-active)]
    state.update(cleanup=True,writeIndex=0,writeCount=len(plans))
    c.clear();return {'mode':'result','value':state}


def p5_plan_stdout_bytes(plan):
    return len(json.dumps({'context':{'plan':plan},'result':{'mode':'continue'}},allow_nan=False,separators=(',',':')).encode())+18

P5_REASONS={'single-job':'nicht verallgemeinert: einzelner Job','covered-elsewhere':'durch eine andere Prüfung abgedeckt','not-screenable':'beim Screening nicht prüfbar','too-vague':'zu unbestimmt'}
P5_REASON_CHARS=dict(zip(P5_REASONS,'abde'))
P5_ALPHABET='ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/'


def p5_encoded(value):
    return compact(value).replace('&','\\u0026').replace('<','\\u003c').replace('>','\\u003e').replace('\u2028','\\u2028').replace('\u2029','\\u2029').encode()


def p5_messages(template,projection,schema,original=None):
    data={'input':projection,'outputSchema':schema}
    if original is not None:data.update(validationErrors=[])
    return len(p5_encoded([{'role':'system','content':template},{'role':'user','content':p5_encoded(data).decode()}]))


def p5_capacity_build(scope,facts,bound=32768,reserve=0):
    contract=P5_CONTRACT
    n=len(facts)
    for g in [3,2,1]:
        retained=1024+reserve+4*n+(g+1)*4096
        merge=p5_messages(contract['merge'],{'scope':scope['labels']['judgement'],'checks':[]},contract['mergeSchema'])+(g+1)*6144+1024+retained
        repair_merge=p5_messages(contract['merge'],{'scope':scope['labels']['judgement'],'checks':[]},contract['mergeSchema'],contract['merge'])+(g+1)*6144+1024+retained
        if max(merge,repair_merge)>bound-1024:continue
        def weigh(indices,split):
            lines=[p5_projection(facts[i],i) for i in indices]
            if len(compact(lines).encode())>CHUNK_BYTES:return bound+1
            projection={'scope':scope['labels']['judgement'],'facts':lines,'split-topic':split}
            messages=max(p5_messages(contract['chunk'],projection,contract['chunkSchema']),p5_messages(contract['chunk'],projection,contract['chunkSchema'],contract['chunk']))
            return messages+1024+retained
        groups=defaultdict(list)
        for i,fact in enumerate(facts):groups[(fact['category'],fact['topic'])].append(i)
        pieces=[];impossible=False
        for topic in sorted(groups):
            indices=sorted(groups[topic],key=lambda i:(facts[i]['polarity'],facts[i]['key']))
            if weigh(indices,False)<=bound-1024:pieces.append({'indices':indices,'split':False});continue
            current=[]
            for i in sorted(indices,key=lambda i:facts[i]['key']):
                if weigh(current+[i],True)>bound-1024:
                    if not current:impossible=True;break
                    pieces.append({'indices':current,'split':True});current=[]
                if weigh([i],True)>bound-1024:impossible=True;break
                current.append(i)
            if current:pieces.append({'indices':current,'split':True})
            if impossible:break
        if impossible:continue
        chunks=[]
        for piece in pieces:
            if chunks and not chunks[-1]['split'] and not piece['split'] and weigh(chunks[-1]['indices']+piece['indices'],False)<=bound-1024:chunks[-1]['indices']+=piece['indices']
            else:chunks.append(piece)
        schedule=[]
        for i,ch in enumerate(chunks):
            schedule.append(('chunk',i,weigh(ch['indices'],ch['split'])))
            if i>0 and (i%g==0 or i==len(chunks)-1):schedule.append(('merge',(i+g-1)//g,max(merge,repair_merge)))
        return {'chunks':chunks,'g':g,'schedule':schedule}
    raise ValueError('capacity: '+scope['key'])


def p5_draft_caps(draft,facts):
    stored=[{k:v for k,v in check.items() if k!='basis'} for check in draft]
    rendered=[]
    for i,check in enumerate(draft):
        basis=[facts[n] for n in check['basis']]
        rendered.append(dict(stored[i],handle='c63',topics=sorted({f['topic'].split(': ',1)[1] for f in basis}),support=p5_support(facts,check['basis']),latestEvidenceAt=p5_latest(basis),**{'split-topic':False}))
    if len(p5_encoded(stored))>4096 or len(p5_encoded(p5_encoded(rendered).decode()))>6144:raise ValueError('draft_bytes_exceeded')


def p5_mask(value):
    return ''.join(P5_ALPHABET[(value>>shift)&63] for shift in [12,6,0])


def p5_unmask(value):
    return sum(P5_ALPHABET.index(ch)<<shift for ch,shift in zip(value,[12,6,0]))


def p5_pack(state,scope,facts):
    plan=p5_capacity_plan(scope,facts,state.get('bound',32768),state.get('measurementReserve',0))
    records=['.AAA']*len(facts)
    for draft in state['drafts']:
        for number,check in enumerate(draft):
            for i in check['basis']:
                mask=p5_unmask(records[i][1:]) if records[i][0]=='c' else 0
                records[i]='c'+p5_mask(mask|(1<<number))
    labels=[('single' if len(plan['chunks'])==1 else 'chunk '+str(i+1)) if kind=='chunk' else 'merge '+str(i) for kind,i,_ in plan['schedule']]
    for key,record in state['history'].items():
        i=int(key)
        if records[i][0]=='c':continue
        reason,stage,merged=p5_omission(record)
        char=P5_REASON_CHARS[reason]
        records[i]=(char.upper() if merged else char)+p5_mask(labels.index(stage))
    state['record']=''.join(records);state.pop('history',None)
    for draft in state['drafts']:
        for check in draft:check.pop('basis',None)


def p5_unpack(state,scope,facts):
    if 'record' not in state:return
    plan=p5_capacity_plan(scope,facts,state.get('bound',32768),state.get('measurementReserve',0))
    schedule=plan['schedule'];completed=schedule[:state['stage']]
    groups=[]
    for kind,i,_ in completed:
        if kind=='chunk':groups.append(list(plan['chunks'][i]['indices']))
        else:groups=[sum(groups,[])]
    state['history']={}
    reasons={v:k for k,v in P5_REASON_CHARS.items()}
    labels=[('single' if len(plan['chunks'])==1 else 'chunk '+str(i+1)) if kind=='chunk' else 'merge '+str(i) for kind,i,_ in schedule]
    for draft in state['drafts']:
        for check in draft:check['basis']=[]
    for i in range(len(facts)):
        char=state['record'][4*i];mask=p5_unmask(state['record'][4*i+1:4*i+4])
        if char=='c':
            owner=next(j for j,indices in enumerate(groups) if i in indices)
            for bit,check in enumerate(state['drafts'][owner]):
                if mask&(1<<bit):check['basis'].append(i)
        elif char!='.':state['history'][str(i)]={'reason':reasons[char.lower()],'stage':labels[mask],'merged':char.isupper()}


_P5_INVOCATION_PLANS={}

def p5_capacity_plan(scope,facts,bound=32768,reserve=0):
    key=(scope['key'],scope['fingerprint'],bound,reserve)
    if key not in _P5_INVOCATION_PLANS:_P5_INVOCATION_PLANS[key]=p5_capacity_build(scope,facts,bound,reserve)
    return _P5_INVOCATION_PLANS[key]


def p5_support(facts,indices):
    return sum(facts[i]['support'] for i in set(indices))


def p5_stored_row(insight):
    row=parse_fields(insight['content']).get('scopeShape')
    if type(row) is not int or not 1<=row<=9:raise ValueError('format_mismatch: insight structural row')
    return row


# Fixed-width numerical measurement transport; no raw judgement history retained.
def p5_metric_encode(row):
    import base64,struct
    if len(row)!=14 or any(type(v) is not int or v<0 or v>65535 for v in row[:9]):raise ValueError('measurement bounds')
    r,o,k,a,v=row[:5]
    available=row[9] is not None
    if not 1<=r<=9 or not 1<=o<=256 or k not in [0,1,2] or a not in [1,2] or v>a or (k==0 and o!=1):raise ValueError('measurement flags')
    outcomes=row[9:]
    if available:
        if v<1 or any(type(x) is not int or not 0<=x<=65535 for x in outcomes) or sum(outcomes)!=row[8]:raise ValueError('measurement coverage')
    elif v!=0 or outcomes!=[None]*5:raise ValueError('measurement unavailable')
    flags=k|(a<<2)|(v<<4)|(64 if available else 0)
    return base64.b64encode(struct.pack('>BBB9H',r,o-1,flags,*row[5:9],*(outcomes if available else [0]*5))).decode()


def p5_metric_decode(token):
    import base64,struct
    if not isinstance(token,str) or len(token)!=28:raise ValueError('measurement record')
    try:raw=base64.b64decode(token,validate=True)
    except Exception:raise ValueError('measurement base64')
    if len(raw)!=21 or base64.b64encode(raw).decode()!=token:raise ValueError('measurement canonical')
    r,o,f,*values=struct.unpack('>BBB9H',raw)
    if f&128:raise ValueError('measurement reserved')
    row=[r,o+1,f&3,(f>>2)&3,(f>>4)&3,*values[:4],*(values[4:] if f&64 else [None]*5)]
    if not f&64 and any(values[4:]):raise ValueError('measurement unavailable encoding')
    if p5_metric_encode(row)!=token:raise ValueError('measurement canonical flags')
    return row


def p5_measurement_plan(scopes,facts,bound):
    def count(reserve):return sum(len(p5_capacity_plan(scope,[facts[k] for k in scope['keys']],bound,reserve)['schedule']) for scope in scopes)
    n=count(0)
    for _ in range(257):
        if n>256:raise ValueError('measurement stages')
        next_n=max(n,count(128+28*n))
        if n==next_n:return n
        n=next_n
    raise ValueError('measurement fixed point')


def p5_measurement_begin(state,scope,projection,mapping,kind,label):
    packed=state.get('packedStages','')
    ordinal=state['stage']+1
    previous=p5_metric_decode(packed[-28:]) if state['repair'] else None
    template=P5_CONTRACT[kind];schema=P5_CONTRACT[kind+'Schema']
    projection_bytes=len(p5_encoded(projection))
    messages=p5_messages(template,projection,schema,template if state['repair'] else None)
    if state['repair']:
        # Actual repair note is bounded and generated in the same code hook.
        note={'input':projection,'outputSchema':schema,'validationErrors':state.get('errors',[])}
        messages=len(p5_encoded([{'role':'system','content':template},{'role':'user','content':p5_encoded(note).decode()}]))
    return [scope['row'],ordinal,0 if label=='single' else 1 if kind=='chunk' else 2,(previous[3] if previous else 0)+1,0,max(projection_bytes,previous[5] if previous else 0),max(messages,previous[6] if previous else 0),len(compact(projection['facts']).encode()) if kind=='chunk' else 0,len({i for indices in mapping.values() for i in indices}),None,None,None,None,None]


def p5_measurement_accept(row,value,mapping):
    kept={i for check in value['checks'] for handle in check['basis'] for i in mapping[handle]}
    assigned=set(kept);counts=[]
    for reason in P5_REASONS:
        candidates={i for omitted in value['omitted'] if omitted['reason']==reason for i in mapping[omitted['handle']]}-assigned
        counts.append(len(candidates));assigned.update(candidates)
    row[4]=1;row[9:]=[len(kept),*counts]


def p5_measurement_store(state,row):
    packed=state.get('packedStages','')
    # Repair updates exactly the last record for this logical stage.
    if row[3]>1:
        if not packed or p5_metric_decode(packed[-28:])[:2]!=row[:2]:raise ValueError('measurement repair record')
        packed=packed[:-28]
    packed+=p5_metric_encode(row)
    if len(packed)//28>state.get('measurementN',256) or len(packed)>28*256:raise ValueError('measurement stage bound')
    state['packedStages']=packed
