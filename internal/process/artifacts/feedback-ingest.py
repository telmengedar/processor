EXTRACTION_VERSION = 'feedback-v1'
CATEGORY_DESCRIPTIONS = {
    'experience': 'Berufserfahrung', 'certificates': 'Zertifikate und Nachweise',
    'tasks': 'Tätigkeiten', 'skills': 'Fähigkeiten', 'languages': 'Sprachkenntnisse',
    'location': 'Standort und Pendeldistanz', 'education': 'Ausbildung',
    'other': 'none of the above',
}


def structural_plan(snapshot, extracted, existing, reference):
    previous = {n['name'].split(' — ', 1)[0]: n for n in existing}
    app_key = 'Application ' + str(snapshot['application']['applicationId'])
    old_app = parse_fields(previous[app_key]['content']) if app_key in previous else {}
    if old_app.get('snapshotAt', '') > snapshot['snapshotAt']:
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

    def edge(source, context, target, replace=False):
        plan['ensureEdges'].append({'source': source, 'target': target, 'linkType': 'Unidirectional', 'context': context})
        if replace:
            plan['replaceEdges'].append({'source': source, 'context': context, 'target': target})

    customer = snapshot['customer']
    campaign = snapshot['campaign']
    job = dict(snapshot['job'])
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
    applicant = node('applicant', 'Applicant ' + str(snapshot['applicant']['applicantId']), snapshot['applicant'])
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
    outcomes = []
    feedback = snapshot.get('feedback', {})
    items = []
    if feedback.get('rating') not in [None, 'None'] or feedback.get('commentSource') == 'Manual' and feedback.get('comment'):
        items.append(('rating', feedback.get('comment', '') if feedback.get('commentSource') == 'Manual' else '', application['created']))
    if feedback.get('commentSource') == 'Ats' and feedback.get('comment'):
        items.append(('ats-comment', feedback['comment'], application['created']))
    for kind, text, evidence_at in items:
        key = 'Feedback ' + kind + ' ' + str(application['applicationId'])
        old = parse_fields(previous[key]['content']) if key in previous else {}
        fp = fingerprint({'kind': kind, 'text': text, 'rating': feedback.get('rating'), 'jobTitle': job['title'], 'category': job['mgoCategory'], 'customer': customer['name'], 'campaign': campaign['name'], 'extractionVersion': EXTRACTION_VERSION})
        unchanged = old.get('derivedFingerprint') == fp
        facts = extracted.get(kind, {}).get('facts', [])
        if unchanged:
            fields = old
            outcome = 'unchanged'
        else:
            fields = {'kind': kind, 'rating': {'ThumbsDown': 'down', 'ThumbsUp': 'up'}.get(feedback.get('rating'), 'none'), 'text': text, 'derivedFingerprint': fp, 'extractionVersion': EXTRACTION_VERSION, 'factOutcome': 'facts' if facts else ('no-text' if not text else 'not-generalisable'), 'evidenceAt': evidence_at}
            outcome = 'facts:' + str(len(facts)) if facts else fields['factOutcome']
        f = node('feedback', key, fields, embedded=True, marker=['derivedFingerprint'])
        edge(f, 'about', a)
        outcomes.append({'key': key, 'outcome': outcome})
        for fact in facts:
            scope_key, target = {'customer': (customer_key, c), 'campaign': (campaign_key, ca), 'job': (job_key, j)}[fact['scope']]
            category, topic = fact['category'], fact['topic']
            topic_key = 'Topic ' + category + ': ' + normalise(topic)
            fact_key = 'Fact ' + scope_key + ' | ' + fact['polarity'] + ' | ' + topic_key[6:]
            prior = parse_fields(previous[fact_key]['content']) if fact_key in previous else {}
            evidence = {entry.rsplit('@', 1)[0]: entry for entry in prior.get('evidence', [])}
            evidence[key] = key + '@' + evidence_at
            fields = dict(fact, support=len(evidence), evidence=sorted(evidence.values()), extractionVersion=EXTRACTION_VERSION)
            fact_ref = node('fact', fact_key, fields, embedded=True)
            topic_ref = node('topic', topic_key, {'category': category, 'subject': topic}, embedded=True)
            category_ref = node('criterion-category', 'Criterion category ' + category, {'name': category, 'description': CATEGORY_DESCRIPTIONS[category]})
            edge(topic_ref, 'belongs-to', category_ref)
            edge(fact_ref, 'derived-from', f)
            edge(fact_ref, 'applies-to', target)
            edge(fact_ref, 'concerns', topic_ref)
    plan['markers'].sort(key=lambda m: m['ref'] == a)
    return {'status': 'completed', 'plan': plan, 'feedback': outcomes}
