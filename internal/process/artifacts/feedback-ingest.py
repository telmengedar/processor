EXTRACTION_VERSION = 'feedback-extract/3'


def structural_plan(snapshot, items, existing, reference):
    previous = {n['name'].split(' — ', 1)[0]: n for n in existing}
    app_key = 'Application ' + str(snapshot['application']['applicationId'])
    old_app = parse_fields(previous[app_key]['content']) if app_key in previous else {}
    if old_app.get('snapshotAt') and utc_time(old_app['snapshotAt']) > utc_time(snapshot['snapshotAt']):
        return {'status': 'stale', 'plan': None, 'feedback': []}
    plan = {k: [] for k in ['nodes', 'lookups', 'ensureEdges', 'replaceEdges', 'removeEdges', 'deleteNodes', 'markers']}
    refs = {}

    def node(kind, key, fields, label=None, embedded=False, marker=None):
        if key in refs:
            return refs[key]
        ref = 'n' + str(len(refs))
        refs[key] = ref
        title = key + (' — ' + label if label else '')
        final = content(title, fields)
        initial = dict(fields)
        if marker:
            old = parse_fields(previous[key]['content']) if key in previous else {}
            for field in marker:
                if field in old:
                    initial[field] = old[field]
                else:
                    initial.pop(field, None)
        plan['nodes'].append({'ref': ref, 'type': kind, 'key': key, 'name': title, 'content': content(title, initial), 'skipEmbedding': not embedded})
        if marker:
            plan['markers'].append({'ref': ref, 'content': final})
        return ref

    edge_specs = {}

    def edge(source, context, target, replace=False):
        pair = tuple(sorted([source, target]))
        value = {'source': source, 'target': target, 'linkType': 'Unidirectional', 'context': context}
        if pair in edge_specs and edge_specs[pair] != value:
            raise ValueError('conflicting planned edge pair')
        if pair not in edge_specs:
            edge_specs[pair] = value
            plan['ensureEdges'].append(value)
        if replace:
            plan['replaceEdges'].append({'source': source, 'context': context, 'target': target})

    customer = {key: snapshot['customer'][key] for key in ['customerId', 'name']}
    campaign = {key: snapshot['campaign'][key] for key in ['campaignId', 'name']}
    job = {key: value for key, value in snapshot['job'].items() if key in ['jobId', 'title', 'language', 'mgoCategory', 'seniority', 'expertise', 'country', 'state', 'city', 'postalCode', 'latitude', 'longitude', 'targetProfile']}
    application = snapshot['application']
    state = canonical_state(job.get('state', ''), reference)
    state_label = state.title()
    country, city = normalise(job.get('country', '')), normalise(job.get('city', ''))
    customer_key = 'Customer ' + str(customer['customerId'])
    campaign_key = 'Campaign ' + str(campaign['campaignId'])
    job_key = 'Job ' + str(job['jobId'])
    c = node('customer', customer_key, customer, customer['name'], True)
    ca = node('campaign', campaign_key, dict(campaign, customerId=customer['customerId']), campaign['name'])
    job_fields = dict(job, state=state_label)
    j = node('job', job_key, job_fields, job['title'], True)
    edge(j, 'belongs-to', c)
    edge(ca, 'belongs-to', c)
    edge(ca, 'targets', j)
    if job['mgoCategory']['value'] != -1:
        value = job['mgoCategory']
        target = node('job-category', 'Job category ' + str(value['value']), value, value['label'])
        edge(j, 'in-category', target, True)
    else:
        plan['replaceEdges'].append({'source': j, 'context': 'in-category', 'target': None})
    if job.get('seniority', {}).get('value', 0):
        value = job['seniority']
        target = node('seniority', 'Seniority ' + str(value['value']), value, value['label'])
        edge(j, 'at-seniority', target, True)
    else:
        plan['replaceEdges'].append({'source': j, 'context': 'at-seniority', 'target': None})
    if city:
        target = node('location', 'Location ' + ' / '.join([country, state, city]), {'country': job.get('country', ''), 'state': state_label, 'city': job['city']}, job['city'] + ' (' + state.title() + ')')
        edge(j, 'located-in', target, True)
        if state:
            region = node('region', 'Region ' + country + ' / ' + state, {'country': job.get('country', ''), 'state': state_label}, state_label)
            edge(target, 'located-in', region)
    else:
        plan['replaceEdges'].append({'source': j, 'context': 'located-in', 'target': None})
    applicant = node('applicant', 'Applicant ' + str(snapshot['applicant']['applicantId']), {'applicantId': snapshot['applicant']['applicantId']})
    app_fields = {'applicationId': application['applicationId'], 'created': application['created'], 'snapshotAt': snapshot['snapshotAt']}
    a = node('application', app_key, app_fields, marker=['snapshotAt'])
    edge(a, 'applies-to', j)
    edge(a, 'submitted-by', applicant)
    edge(a, 'sent-via', ca)
    for field, kind, prefix, verb in [('suitabilityBand', 'suitability-band', 'Suitability band ', 'screened-as'), ('status', 'outcome', 'Outcome ', 'reached')]:
        value = application.get(field)
        if value is not None and (field != 'status' or value['value']):
            target = node(kind, prefix + str(value['value']), value, value['label'])
            edge(a, verb, target, True)
        else:
            plan['replaceEdges'].append({'source': a, 'context': verb, 'target': None})

    def lookup(kind, key):
        if key in refs:
            return refs[key]
        ref = 'n' + str(len(refs))
        refs[key] = ref
        plan['lookups'].append({'ref': ref, 'type': kind, 'key': key})
        return ref

    old_facts = {key: parse_fields(row['content']) for key, row in previous.items() if row.get('type') == 'fact'}
    facts = {key: dict(fields, evidence=list(fields['evidence'])) for key, fields in old_facts.items()}
    outcomes = []
    fact_edges = []
    removed_feedback = []
    facts_supported = 0
    for item in items:
        key, outcome = item['key'], item['outcome']
        old = parse_fields(previous[key]['content']) if key in previous else {}
        outcomes.append({'key': key, 'outcome': outcome})
        if outcome == 'removed':
            feedback_ref = lookup('feedback', key)
            removed_feedback.append(feedback_ref)
        else:
            if outcome == 'unchanged':
                fields = dict(old)
            else:
                fields = {name: item[name] for name in ['kind', 'rating', 'text', 'overriddenBand', 'filter', 'screeningMessages', 'evidenceAt'] if name in item}
                fields.update(extractionVersion=EXTRACTION_VERSION, factOutcome='facts' if outcome.startswith('facts:') else outcome)
                if snapshot.get('feedback', {}).get('learnedCriteria') is not None:
                    fields['learnedCriteria'] = snapshot['feedback']['learnedCriteria']
                fields['derivedFingerprint'] = item['fingerprint']
            markers = ['derivedFingerprint'] if outcome != 'unchanged' else None
            feedback_ref = node('feedback', key, fields, embedded=True, marker=markers)
            edge(feedback_ref, 'about', a)
        if outcome == 'unchanged':
            continue
        for fact_key in list(facts):
            facts[fact_key]['evidence'] = [entry for entry in facts[fact_key]['evidence'] if entry.rsplit('@', 1)[0] != key]
        for fact in item.get('result', {}).get('facts', []):
            scope_key, target = {'customer': (customer_key, c), 'campaign': (campaign_key, ca), 'job': (job_key, j)}[fact['scope']]
            category, topic = fact['category'], fact['topic']
            topic_key = 'Topic ' + category + ': ' + normalise(topic)
            fact_key = 'Fact ' + scope_key + ' | ' + fact['polarity'] + ' | ' + topic_key[6:]
            evidence = list(facts.get(fact_key, {}).get('evidence', []))
            evidence.append(key + '@' + item['evidenceAt'])
            fields = dict(fact, support=len(evidence), evidence=sorted(evidence), extractionVersion=EXTRACTION_VERSION)
            facts[fact_key] = fields
            topic_fields = {'category': category, 'subject': topic}
            topic_ref = node('topic', topic_key, topic_fields, embedded=True)
            category_ref = node('criterion-category', 'Criterion category ' + category, {'name': category, 'description': CATEGORY_DESCRIPTIONS[category]})
            edge(topic_ref, 'belongs-to', category_ref)
            fact_edges.append((fact_key, feedback_ref, target, topic_ref))
            if fact_key in old_facts and key not in {entry.rsplit('@', 1)[0] for entry in old_facts[fact_key]['evidence']}:
                facts_supported += 1
    facts_created, facts_deleted = 0, 0
    for key, fields in facts.items():
        old = old_facts.get(key)
        fields['evidence'] = sorted(set(fields['evidence']))
        fields['support'] = len(fields['evidence'])
        changed = old != fields
        if not changed and not any(row[0] == key for row in fact_edges):
            continue
        if fields['evidence']:
            fact_ref = node('fact', key, fields, embedded=True)
            facts_created += int(old is None)
        else:
            fact_ref = lookup('fact', key)
            facts_deleted += 1
            plan['deleteNodes'].append({'ref': fact_ref, 'ifNoOutgoingContext': 'derived-from'})
        old_entries = {entry.rsplit('@', 1)[0] for entry in old.get('evidence', [])} if old else set()
        new_entries = {entry.rsplit('@', 1)[0] for entry in fields['evidence']}
        for feedback_key in sorted(old_entries - new_entries):
            plan['removeEdges'].append({'source': fact_ref, 'target': lookup('feedback', feedback_key), 'linkType': 'Unidirectional', 'context': 'derived-from'})
    for key, feedback_ref, target, topic_ref in fact_edges:
        fact_ref = refs[key]
        edge(fact_ref, 'derived-from', feedback_ref)
        edge(fact_ref, 'applies-to', target)
        edge(fact_ref, 'concerns', topic_ref)
    for feedback_ref in removed_feedback:
        plan['deleteNodes'].append({'ref': feedback_ref, 'ifNoOutgoingContext': 'derived-from'})
    plan['markers'].sort(key=lambda marker: marker['ref'] == a)
    return {'status': 'partial' if any(item['outcome'] in ['contract-failure', 'input-too-large'] for item in items) else 'completed', 'plan': plan, 'customerId': customer['customerId'], 'feedback': outcomes, 'factsCreated': facts_created, 'factsSupported': facts_supported, 'factsDeleted': facts_deleted}
