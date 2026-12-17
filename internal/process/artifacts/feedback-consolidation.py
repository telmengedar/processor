"""Authored P5 domain logic. No graph/network/model access from Python."""
from collections import defaultdict, Counter
from datetime import datetime, timezone

CONSOLIDATION_VERSION = 'feedback-consolidate/3'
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
    dates = [entry.rsplit('@', 1)[1] for entry in fact.get('evidence', [])]
    return max(dates, key=lambda x: datetime.fromisoformat(x.replace('Z','+00:00'))) if dates else ''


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
    for source in ['customerFacts','jobFacts','campaignFacts']:
        for row in p5_rows(c.pop(source), 'fact'):
            key = p5_key(row)
            if key in facts:
                raise ValueError('duplicate fact')
            fact = parse_fields(row['content'])
            fact.update(key=key, latestEvidenceAt=p5_date(fact))
            target = key[5:].split(' | ',1)[0]
            fact['target'] = target
            if target.startswith('Job '):
                job = jobs[target]
                fact.update(jobTitle=job['title'], jobCity=job.get('city',''), jobIdentity=target)
            facts[key] = fact
    old = {p5_key(n): n for n in p5_rows(c.pop('insights'), 'insight')}
    return reference, jobs, facts, old


def p5_scopes(customer_id, reference, jobs, facts, max_judgements, customer_name=None):
    base = 'Insight Customer ' + str(customer_id)
    customer_facts = {k for k,f in facts.items() if f['target'] == 'Customer '+str(customer_id)}
    campaigns = {k for k,f in facts.items() if f['target'].startswith('Campaign ')}
    candidates = {base: {'keys':set(facts), 'jobs':set(), 'ancestors':[]}}
    for job_key, job in sorted(jobs.items()):
        job_facts = {k for k,f in facts.items() if f['target']==job_key}
        if not job_facts:
            continue
        chain_job = dict(job, mgoCategory=p5_value(job.get('mgoCategory')), expertise=p5_value(job.get('expertise')))
        chain = scope_chain(customer_id, chain_job, reference)
        for i,key in enumerate(chain):
            scope = candidates.setdefault(key, {'keys':set(customer_facts), 'jobs':set(), 'ancestors':chain[i+1:]})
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
        labels = p5_labels(key, customer_name, jobs, reference)
        candidate['labels'] = labels
        candidate['fingerprint'] = fingerprint({'consolidationVersion':CONSOLIDATION_VERSION,'referenceVersion':reference['referenceVersion'],'minJobs':MIN_JOBS,'scope':key,'labels':labels['judgement'],'chunkBytes':CHUNK_BYTES,'mergeNewDrafts':3,'maxJudgements':max_judgements,'facts':[{k:f.get(k) for k in ['key','statement','polarity','support','latestEvidenceAt']} for f in selected]})
        candidate['jobs'] = sorted(candidate['jobs'])
        result.append(candidate)
    return result, rejected1, rejected2


def p5_projection(fact, index):
    return {'handle':'f'+str(index), **{k:fact[k] for k in ['statement','polarity','category','topic','scope','support','latestEvidenceAt','jobTitle','jobCity'] if k in fact}}


def p5_partition(facts):
    lines = [p5_projection(f,i) for i,f in enumerate(facts)]
    if len(compact(lines).encode()) <= CHUNK_BYTES:
        return [{'indices':list(range(len(facts))), 'split':False}]
    groups = defaultdict(list)
    for i,f in enumerate(facts):
        groups[(f['category'],f['topic'])].append(i)
    pieces = []
    for group in sorted(groups):
        indices = sorted(groups[group],key=lambda i:(facts[i]['polarity'],facts[i]['key']))
        if len(compact([lines[i] for i in indices]).encode()) <= CHUNK_BYTES:
            pieces.append({'indices':indices,'split':False})
        else:
            current=[]
            for i in sorted(indices,key=lambda i:facts[i]['key']):
                if len(compact([lines[n] for n in current+[i]]).encode()) > CHUNK_BYTES:
                    if not current: raise ValueError('fact projection exceeds chunkBytes')
                    pieces.append({'indices':current,'split':True}); current=[]
                current.append(i)
            if current: pieces.append({'indices':current,'split':True})
    chunks=[]
    for piece in pieces:
        if chunks and not piece['split'] and not chunks[-1]['split'] and len(compact([lines[i] for i in chunks[-1]['indices']+piece['indices']]).encode())<=CHUNK_BYTES:
            chunks[-1]['indices']+=piece['indices']
        else: chunks.append(piece)
    return chunks


def p5_nominal(chunks):
    return chunks + (chunks+1)//3 if chunks>1 else 1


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
        shape(omission,['factKey','reason']); text(omission['reason']);text(omission['factKey'])
        if omission['factKey'] not in handles: raise ValueError('foreign omission')
        covered.add(omission['factKey'])
    if covered != set(handles): raise ValueError('incomplete coverage')
    return value


def p5_expand(value, mapping, history, merge=False):
    checks=[]
    for check in value['checks']:
        check=dict(check); check['basis']=sorted({i for h in check['basis'] for i in mapping[h]});checks.append(check)
    for omission in value['omitted']:
        for i in mapping[omission['factKey']]:
            history[str(i)] = ('merged away: ' if merge else '')+omission['reason']
    return checks


def p5_render(scope, facts, draft, history, reference, at, failed_stage=None):
    sentence=scope['labels']['sentence']
    fields={**scope['labels']['fields'],'customerLabel':scope['labels']['customer'],'customerLabelSource':scope['labels']['customerLabelSource'],'evidenceJobs':None if scope['labels']['fields']['scopeShape']==9 else len(scope['jobs']),'inputCount':len(facts),'inputFingerprint':scope['fingerprint'],'consolidationVersion':CONSOLIDATION_VERSION,'referenceVersion':reference['referenceVersion'],'minJobs':MIN_JOBS,'consolidatedAt':at,'checkCount':0 if failed_stage else len(draft),'extractOutcome':'contract-failure' if failed_stage else 'valid','failedStage':failed_stage}
    if failed_stage:
        return content(sentence+'\nFür diesen Geltungsbereich liegt keine gültige Auswertung vor.',fields)
    covered={i for check in draft for i in check['basis']}
    if covered | {int(i) for i in history} != set(range(len(facts))): raise ValueError('original fact coverage lost')
    lines=[sentence]
    for check in sorted(draft,key=lambda x:(CATEGORIES.index(x['category']),['must','plus','accepted'].index(x['strength']))):
        evidence={e for i in check['basis'] for e in facts[i].get('evidence',[])}
        lines.append('- '+check['category']+': '+check['check']+(' ('+check['condition']+')' if 'condition' in check else '')+' [Support '+str(len(evidence))+'] [Basis '+', '.join(facts[i]['key'] for i in check['basis'])+']')
    counts=Counter(reason for i,reason in history.items() if int(i) not in covered)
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
    total=0
    for scope in scopes:
        previous=parse_fields(old[scope['key']]['content']) if scope['key'] in old else {}
        if previous.get('inputFingerprint')!=scope['fingerprint']:
            total+=2*p5_nominal(len(p5_partition([facts[k] for k in scope['keys']])))
    if total>c['maxJudgements']: raise ValueError('maxJudgements preflight')
    c.clear()
    return {'mode':'result','value':{'cursor':0,'calls':0,'scopes':[],'rejectedRule1':r1,'rejectedRule2':r2,'stage':0,'drafts':[],'history':{},'repair':False,'chunkCalls':0,'mergeCalls':0,'fallbackLabels':0,'at':datetime.now(timezone.utc).isoformat()}}


def p5_stage(scope, facts, state):
    chunks=p5_partition(facts)
    index=state['stage']
    # Interleave chunks and rolling merges; carry plus at most three new drafts.
    schedule=[]
    for i,chunk in enumerate(chunks):
        schedule.append(('chunk',i))
        if i>0 and (i%3==0 or i==len(chunks)-1):schedule.append(('merge',(i+2)//3))
    kind,n=schedule[index]
    if kind=='chunk':
        chunk=chunks[n];indices=chunk['indices']
        return {'scope':scope['labels']['judgement'],'facts':[p5_projection(facts[i],i) for i in indices],'split-topic':chunk['split']},{'f'+str(i):[i] for i in indices},kind,('single' if len(chunks)==1 else 'chunk '+str(n+1)),len(schedule)
    mapping={};lines=[]
    for draft in state['drafts']:
        for check in draft:
            h='c'+str(len(lines));mapping[h]=check['basis']
            basis=[facts[i] for i in check['basis']]
            lines.append({**{k:v for k,v in check.items() if k!='basis'},'handle':h,'topics':sorted({f['topic'] for f in basis}),'support':len({e for f in basis for e in f.get('evidence',[])}),'latestEvidenceAt':max((f['latestEvidenceAt'] for f in basis),default=''),'split-topic':any(ch['split'] and set(ch['indices'])&set(check['basis']) for ch in chunks)})
    return {'scope':scope['labels']['judgement'],'checks':lines},mapping,kind,'merge '+str(n),len(schedule)


def p5_judge(c):
    reference,all_facts,old,scopes,_,_=p5_load(c)
    state=c.pop('state');scope=scopes[state['cursor']];facts=[all_facts[k] for k in scope['keys']]
    projection,mapping,kind,label,count=p5_stage(scope,facts,state)
    c.clear();c.update(projection)
    return {'mode':'continue'}


def p5_check(c):
    reference,all_facts,old,scopes,_,_=p5_load(c)
    state=c.pop('state');scope=scopes[state['cursor']];facts=[all_facts[k] for k in scope['keys']]
    raw=c.pop('reply')['reply'];projection,mapping,kind,label,count=p5_stage(scope,facts,state)
    state['calls']+=1
    counter='mergeCalls' if kind=='merge' else 'chunkCalls'
    state[counter]=state.get(counter,0)+1
    try:
        value=p5_strict(raw,mapping)
        history=dict(state['history']);draft=p5_expand(value,mapping,history,kind=='merge')
        if state['stage']==count-1:p5_render(scope,facts,draft,history,reference,state['at'])
    except (ValueError,TypeError,KeyError,UnicodeError) as error:
        if not state['repair']:
            state['repair']=True;state['previous']=raw;state['errors']=[str(error)];route='repair'
        else:
            state['failedStage']=label;route='apply'
    else:
        state['history']=history
        if kind=='merge':state['drafts']=[draft]
        else:state['drafts'].append(draft)
        state['stage']+=1;state['repair']=False;state.pop('previous',None);state.pop('errors',None)
        route='apply' if state['stage']==count else 'judge'
    c.clear();c.update(state=state,route=route)
    return {'mode':'result','value':None}


def p5_apply(c, cleanup=False):
    reference,all_facts,old,scopes,_,_=p5_load(c)
    state=c.pop('state')
    if cleanup:
        plan={k:[] for k in ['nodes','lookups','ensureEdges','replaceEdges','removeEdges','deleteNodes','markers']}
        active={s['key'] for s in scopes}
        for key in sorted(set(old)-active):
            ref='obsolete'+str(len(plan['lookups']))
            plan['lookups'].append({'ref':ref,'type':'insight','key':key})
            plan['replaceEdges'].append({'source':ref,'context':'derived-from','target':None})
            plan['deleteNodes'].append({'ref':ref,'ifNoOutgoingContext':'derived-from'})
            state['scopes'].append({'key':key,'outcome':'deleted'})
    else:
        scope=scopes[state['cursor']];facts=[all_facts[k] for k in scope['keys']]
        failed=state.get('failedStage')
        rendered=p5_render(scope,facts,state['drafts'][0] if not failed else [],state['history'],reference,state['at'],failed)
        plan=p5_plan(scope,facts,old.get(scope['key']),rendered,bool(failed))
        if failed:plan['replaceEdges'].append({'source':'i','context':'derived-from','target':None})
        else:
            desired=set(scope['keys'])
            for i,key in enumerate(sorted(set(all_facts)-desired)):
                ref='remove'+str(i);plan['lookups'].append({'ref':ref,'type':'fact','key':key})
                plan['removeEdges'].append({'source':'i','target':ref,'context':'derived-from','linkType':'Unidirectional'})
        state['scopes'].append({'key':scope['key'],'outcome':'contract-failure' if failed else 'updated','failedStage':failed,'created':scope['key'] not in old,'chunks':state.get('chunkCalls',0),'merges':state.get('mergeCalls',0)})
        if scope['labels']['customerLabelSource']=='fallback':state['fallbackLabels']=state.get('fallbackLabels',0)+1
        state.update(cursor=state['cursor']+1,stage=0,drafts=[],history={},repair=False,chunkCalls=0,mergeCalls=0)
        state.pop('failedStage',None)
    c.clear()
    if cleanup and not plan['deleteNodes']:
        return {'mode':'result','value':{'ok':True,'value':{'status':'COMPLETED'}}}
    c['plan']=p5_compact_plan(plan)
    return {'mode':'continue'}


def p5_route(c):
    reference,all_facts,old,scopes,_,_=p5_load(c)
    state=c.pop('state')
    while state['cursor']<len(scopes) and scopes[state['cursor']]['key'] in old and p5_unchanged(scopes[state['cursor']],old[scopes[state['cursor']]['key']]):
        state['scopes'].append({'key':scopes[state['cursor']]['key'],'outcome':'unchanged'});state['cursor']+=1
    route='cleanup' if state['cursor']==len(scopes) else p5_stage(scopes[state['cursor']],[all_facts[k] for k in scopes[state['cursor']]['keys']],state)[2]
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


def p5_summary(c, cleanup=False):
    reference,all_facts,old,scopes,_,_=p5_load(c)
    state=c.pop('state')
    if cleanup:
        active={s['key'] for s in scopes}
        state['scopes'] += [{'key':key,'outcome':'deleted'} for key in sorted(set(old)-active)]
    else:
        scope=scopes[state['cursor']];failed=state.get('failedStage')
        state['scopes'].append({'key':scope['key'],'outcome':'contract-failure' if failed else 'updated','failedStage':failed,'created':scope['key'] not in old,'chunks':state.get('chunkCalls',0),'merges':state.get('mergeCalls',0)})
        if scope['labels']['customerLabelSource']=='fallback':state['fallbackLabels']=state.get('fallbackLabels',0)+1
        state.update(cursor=state['cursor']+1,stage=0,drafts=[],history={},repair=False,chunkCalls=0,mergeCalls=0)
        state.pop('failedStage',None)
    c.clear();return {'mode':'result','value':state}


def p5_receipt(c):
    report=c.pop('report');state=c.pop('state')
    status='completed' if report['ok'] and report['value']['status']=='COMPLETED' else 'unknown' if report.get('value',{}).get('status')=='UNKNOWN' else 'failed'
    if status=='completed' and any(s['outcome']=='contract-failure' for s in state['scopes']):status='partial'
    c.clear();return {'mode':'result','value':dict(status=status,llmCalls=state['calls'],scopes=state['scopes'],rejectedRule1=state['rejectedRule1'],rejectedRule2=state['rejectedRule2'],fallbackLabels=state.get('fallbackLabels',0),extractsCreated=sum(bool(s.get('created')) for s in state['scopes']),extractsUpdated=sum(s['outcome'] in ['updated','contract-failure','relabelled'] and not s.get('created',False) for s in state['scopes']),extractsUnchanged=sum(s['outcome']=='unchanged' for s in state['scopes']),extractsDeleted=sum(s['outcome']=='deleted' for s in state['scopes']))}


def p5_require_applied(c):
    report=c.pop('report')
    if not report.get('ok') or report['value']['status']!='COMPLETED':raise ValueError('scope apply not completed; caller hold on UNKNOWN')
    c.clear();return {'mode':'result','value':None}


def p5_labels(key, customer_name, jobs, reference):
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
    fields['scopeShape']=9 if category is None else (0 if expertise is not None else 4)+({'City':1,'Area':2,'Region':3}[place.split(' ',1)[0]] if place else 4)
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
    scope=scopes[state['cursor']];state['scopes'].append({'key':scope['key'],'outcome':'relabelled'})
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
