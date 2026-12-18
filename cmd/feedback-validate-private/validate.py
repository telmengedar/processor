"""Private pure checks, composed only with exact frozen authored codecs.

No network, files, discovery or model calls. All identities and bodies remain
inside this invocation. The caller owns ordinal mapping and execution ledger.
"""
def private_set(values):
    if len(set(values)) != len(values):
        raise ValueError('duplicate_identity')
    return set(values)


def private_lexical(prior_exists, prior_text, current_text):
    if not isinstance(current_text, bytes):
        raise ValueError('invalid_text')
    if not prior_exists:
        return 'newText'
    if prior_text is None:
        return 'unavailable'
    if not isinstance(prior_text, bytes):
        raise ValueError('invalid_text')
    return 'sameText' if current_text == prior_text else 'editedText'


def private_basis(scope, fields, pages, edge_keys, expected_keys, fact_customers, customer):
    expected = private_set(expected_keys)
    edges = private_set(edge_keys)
    if fields['inputFingerprint'] != scope['fingerprint']:
        raise ValueError('stale_fingerprint')
    if fields['basisPages'] != len(pages) or len(pages) < 1:
        raise ValueError('missing_page')
    basis=[]
    for number, page in enumerate(pages, 1):
        lines=page.split('\n')
        if lines[:4] != [scope['key'], scope['fingerprint'], fields['consolidatedAt'], str(number)]:
            raise ValueError('invalid_page')
        for line in lines[4:]:
            key, separator, role=line.partition(' → ')
            if not separator or not role:
                raise ValueError('invalid_page')
            basis.append(key)
    selected=private_set(basis)
    foreign=sum(fact_customers.get(key) != customer for key in selected | edges | expected)
    if foreign:
        raise ValueError('foreign_customer')
    if selected != edges or selected != expected:
        raise ValueError('basis_mismatch')
    return {'checked':True, 'matches':True, 'foreignCustomerCount':0, 'duplicateCount':0}


def private_guidance_summary(scopes, nodes, actual):
    if not isinstance(actual,dict) or type(actual.get('found')) is not bool:
        raise ValueError('guidance_mismatch')
    required={'found','skippedRows','skippedCount','skippedContractFailureByRow'} | ({'scopeRow','insightId'} if actual['found'] else set())
    rows=actual.get('skippedRows')
    if set(actual)!=required or not isinstance(rows,list) or len(rows)>9 or any(type(row) is not int or not 1<=row<=9 for row in rows) or len(set(rows))!=len(rows):
        raise ValueError('guidance_mismatch')
    histogram={'row'+str(i):rows.count(i) for i in range(1,10)}
    counts=actual['skippedContractFailureByRow']
    if type(actual['skippedCount']) is not int or actual['skippedCount']!=len(rows) or not isinstance(counts,dict) or set(counts)!=set(histogram) or any(type(v) is not int for v in counts.values()) or counts!=histogram:
        raise ValueError('guidance_mismatch')
    if actual['found'] and (type(actual['scopeRow']) is not int or not 1<=actual['scopeRow']<=9 or actual['scopeRow'] in rows or type(actual['insightId']) is not int or not 1<=actual['insightId']<=9007199254740991):
        raise ValueError('guidance_mismatch')
    private_set([node['id'] for node in nodes])
    expected=guidance_answer(scopes, {'ok':True,'value':{'nodes':nodes}})
    expected_rows=[entry['row'] for entry in expected['skipped']]
    if actual['found'] is not expected['found'] or rows!=expected_rows or any(entry['reason']!='contract-failure' for entry in expected['skipped']):
        raise ValueError('guidance_mismatch')
    if expected['found'] and (actual['insightId']!=expected['insightId'] or actual['scopeRow']!=expected['scope']['row']):
        raise ValueError('guidance_mismatch')
    return expected


def private_inventory(customer, nodes, scopes):
    by_key={scope['key']:scope for scope in scopes}
    seen_ids=set();seen_keys=set()
    rows=[{'valid':0,'contractFailure':0} for _ in range(9)]
    fallback=False
    for node in nodes:
        key=p5_key(node)
        if node['type']!='insight' or node['id'] in seen_ids or key in seen_keys:
            raise ValueError('duplicate_identity')
        seen_ids.add(node['id']);seen_keys.add(key)
        fields=parse_fields(node['content'])
        row=fields.get('scopeShape')
        if type(row) is not int or row<1 or row>9 or fields.get('customerId')!=customer:
            raise ValueError('foreign_scope')
        if key not in by_key or by_key[key]['row']!=row:
            raise ValueError('scope_mismatch')
        canonical=by_key[key].get('labels',{}).get('fields',{})
        if any(fields.get(name)!=value for name,value in canonical.items()):
            raise ValueError('scope_mismatch')
        if fields.get('inputFingerprint')!=by_key[key]['fingerprint']:
            raise ValueError('stale_fingerprint')
        outcome=fields.get('extractOutcome')
        if outcome not in ('valid','contract-failure'):
            raise ValueError('invalid_outcome')
        source=fields.get('customerLabelSource')
        if source not in ('name','fallback'):
            raise ValueError('invalid_label_source')
        fallback |= source=='fallback'
        rows[row-1]['valid' if outcome=='valid' else 'contractFailure']+=1
    return {'rows':rows,'fallbackLabelCustomer':fallback,'complete':True}


def private_node_measurement(row):
    # Exactly the node prototype used by feedback_representation; listed row
    # bytes have a different schema and are measured separately in native Go.
    key=key_of(row)
    value={'ref':'n0000000000000000','type':'feedback','key':key,'name':key,'content':row['content'],'skipEmbedding':False}
    return node_bytes(value)


def private_locations(jobs, reference):
    missing=0;unmapped=0
    for job in jobs:
        missing+=nearest_area(job, reference) is None
        state=normalise(job.get('state') or '')
        unmapped+=bool(state and state not in reference.get('stateAliases',{}))
    return {'jobsChecked':len(jobs),'noAreaJobs':missing,'unmappedStateJobs':unmapped}


def private_question(question):
    allowed={'customerId','mgoCategory','expertise','country','state','city','latitude','longitude'}
    if not isinstance(question,dict) or set(question)-allowed or type(question.get('customerId')) is not int or question['customerId']<=0:
        raise ValueError('invalid_question')
    for name in ('mgoCategory','expertise'):
        if name in question and question[name] is not None and type(question[name]) is not int:
            raise ValueError('invalid_question')
    for name in ('country','state','city'):
        if name in question and question[name] is not None and not isinstance(question[name],str):
            raise ValueError('invalid_question')
    for name in ('latitude','longitude'):
        if name in question and question[name] is not None and type(question[name]) not in (int,float):
            raise ValueError('invalid_question')
    return question


def private_ledger(value):
    keys=('attemptedCalls','terminalReplies','modelOrTransportAborted','UNKNOWN','resendCount','replayAttempted','replayCompleted','replayAborted')
    if set(value)!=set(keys) or any(type(value[k]) is not int or value[k]<0 for k in keys):
        raise ValueError('invalid_ledger')
    if value['terminalReplies']+value['modelOrTransportAborted']+value['UNKNOWN'] != value['attemptedCalls']:
        raise ValueError('invalid_ledger')
    if value['replayCompleted']+value['replayAborted']>value['replayAttempted']:
        raise ValueError('invalid_ledger')
    if value['UNKNOWN']:
        raise ValueError('unknown_hold')
    return True


def private_rates(items):
    groups={name:{'terminal':0,'contractFailure':0,'inputTooLarge':0} for name in ('newText','editedText','sameText')}
    unavailable=0
    for item in items:
        classification=item['class']
        if classification=='unavailable':
            unavailable+=1
            continue
        if classification not in groups or item['outcome'] not in ('facts','notGeneralisable','contractFailure','inputTooLarge'):
            raise ValueError('invalid_outcome')
        bucket=groups[classification]
        bucket['terminal']+=1
        if item['outcome'] in ('contractFailure','inputTooLarge'):
            bucket[item['outcome']]+=1
    return {'classes':groups,'unavailable':unavailable}


def private_prior_text(fields, pages, kind, application):
    if fields.get('textStored')=='no':
        return None
    if 'textPages' not in fields:
        value=fields.get('text')
        return value.encode() if isinstance(value,str) else None
    count=fields['textPages']
    if type(count) is not int or count<1 or count>MAX_TEXT_PAGES or len(pages)!=count:
        return None
    fingerprint_value=fields['textFingerprint']
    by_key={page['name']:page for page in pages}
    if len(by_key)!=count:
        return None
    try:
        fragments=[]
        for part in range(1,count+1):
            page=by_key[text_page_key(kind,application,part,fingerprint_value)]
            if page['type']!='feedback-text':return None
            fragments.append(page['content'])
        payload=''.join(fragments)
        if len(payload.encode())!=fields['textBytes'] or hashlib.sha256(payload.encode()).hexdigest()!=fingerprint_value:
            return None
        value=json.loads(payload).get('text')
        return value.encode() if isinstance(value,str) else None
    except (KeyError,ValueError,TypeError):
        return None


def private_customer(dataset, original_jobs, guidance_replies, basis_by_insight, edges_by_insight, fact_customers):
    """One finite customer's already complete native checkpoint results.

    Never trusts caller-selected expected fact keys: derive committed membership
    and scope suppression with the frozen authored dataset and selection code.
    Native side must supply only explicitly authorised finite reads.
    """
    customer=dataset['customerId']
    reference,jobs,facts,old=p5_dataset(dict(dataset))
    scopes,rejected1,rejected2=p5_scopes(customer,reference,jobs,facts,256)
    selected={scope['key']:scope for scope in scopes}
    inventory=private_inventory(customer,list(old.values()),scopes)
    if len(original_jobs)!=len(guidance_replies):
        raise ValueError('missing_guidance')
    hits=[0]*9
    for job,reply in zip(original_jobs,guidance_replies):
        entries=scope_entries(customer,job,reference)
        candidates=[old[entry['key']] for entry in entries if entry['key'] in old]
        expected=private_guidance_summary(entries,candidates,reply)
        if not expected['found']:
            continue
        insight=next(node for node in candidates if node['id']==expected['insightId'])
        scope=selected[p5_key(insight)]
        private_basis(scope,parse_fields(insight['content']),basis_by_insight[insight['id']],edges_by_insight[insight['id']],scope['keys'],fact_customers,customer)
        hits[scope['row']-1]+=1
    location=private_locations(original_jobs,reference)
    return {'inventory':inventory,'guidance':{'checked':True,'matches':True,'foreignCustomerCount':0,'duplicateCount':0,'rowHits':hits},'locations':location,'rejectedRule1':rejected1,'rejectedRule2':rejected2}


def private_before_ingest(snapshot, feedback_rows, text_pages):
    validate_snapshot(snapshot)
    customer=snapshot['customer']['customerId']
    application=snapshot['application']['applicationId']
    keys={'Feedback '+kind+' '+str(application):kind for kind in ('rating','ats-comment','override')}
    by_key={}
    for row in feedback_rows:
        key=key_of(row)
        if row['type']!='feedback' or key not in keys or key in by_key:
            raise ValueError('invalid_feedback')
        committed_feedback_record(row)
        fields=parse_fields(row['content']) if row['content'] else {}
        if fields and (fields.get('kind')!=keys[key] or any(fields.get(level+'Id')!=snapshot[level][level+'Id'] for level in ('job','campaign','customer'))):
            raise ValueError('foreign_customer')
        by_key[key]=fields
    units={}
    for item in feedback_items(snapshot):
        key='Feedback '+item['kind']+' '+str(application)
        prior=by_key.get(key)
        text=private_prior_text(prior,text_pages.get(key,[]),item['kind'],application) if prior is not None else None
        classification=private_lexical(prior is not None,text,item['text'].encode())
        slot={'rating':'rating','ats-comment':'atsComment','override':'override'}[item['kind']]
        units[slot]={'lexicalClass':classification,'oldTextAvailable':text is not None}
    return {'complete':True,'units':units}


def private_after(dataset, universe):
    customer=dataset['customerId']
    reference,jobs,facts,old=p5_dataset(dict(dataset))
    scopes,rejected1,rejected2=p5_scopes(customer,reference,jobs,facts,256)
    inventory=private_inventory(customer,list(old.values()),scopes)
    maximum=0;over=0
    identities=set()
    for row in universe:
        if row['id'] in identities:raise ValueError('duplicate_identity')
        identities.add(row['id'])
        fields=parse_fields(row['content']) if row['content'] else {}
        if fields and fields.get('customerId')!=customer:raise ValueError('foreign_customer')
        size=private_node_measurement(row)
        maximum=max(maximum,size);over+=size>1280
    return {'complete':not over,'inventory':inventory,'feedback':{'maxNodeBytes':maximum,'over1280Count':over,'complete':True},'rejectedRule1':rejected1,'rejectedRule2':rejected2,'eligibleABScopes':sum(30<=len(scope['keys'])<=60 for scope in scopes),'semanticAssessmentExercised':False,'abExercised':False}
