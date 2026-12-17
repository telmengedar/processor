EXTRACTION_VERSION = 'feedback-extract/4'

NODE_BYTES = 16 * 1024
FEEDBACK_NODE_BYTES = 2 * 1024
TEXT_PAGE_BYTES = 12 * 1024
MAX_TEXT_PAGES = 16
PLAN_BYTES = 24 * 1024


def emitted_bytes(value):
    return len(json.dumps(value, allow_nan=False, separators=(',', ':')).encode())


def plan_stdout_bytes(plan):
    return len('{"started":true}\n'.encode()) + emitted_bytes({'context': {'plan': plan}, 'result': {'mode': 'continue'}}) + 1


def profile_summary(profile):
    counts = {}
    for strength in ['required', 'beneficial']:
        categories = profile.get(strength, {})
        if not isinstance(categories, dict):
            raise ValueError('invalid target profile strength')
        counts[strength] = {category: len(values) if isinstance(values, list) else int(values is not None) for category, values in categories.items()}
    return {'targetProfileFingerprint': fingerprint(profile), 'targetProfileCounts': counts}


def text_page_key(kind, application, part):
    return 'Feedback text ' + kind + ' ' + str(application) + ' | part ' + str(part)


def page_fragments(payload, kind, application):
    fragments, current, cost = [], [], 0
    offset = 0
    while offset < len(payload):
        width = 6 if payload[offset:offset + 2] == '\\u' else 2 if payload[offset] == chr(92) else 1
        token = payload[offset:offset + width]
        key = text_page_key(kind, application, len(fragments) + 1)
        overhead = emitted_bytes({'ref': 'n000000', 'type': 'feedback-text', 'key': key, 'name': key, 'content': '', 'skipEmbedding': True})
        size = emitted_bytes(token) - 2
        if current and cost + size + overhead > TEXT_PAGE_BYTES:
            fragments.append(''.join(current))
            if len(fragments) > MAX_TEXT_PAGES:
                return None
            current, cost = [], 0
            continue
        if size + overhead > TEXT_PAGE_BYTES:
            raise ValueError('text page character cannot be represented')
        current.append(token)
        cost += size
        offset += width
    if current:
        fragments.append(''.join(current))
    return fragments if len(fragments) <= MAX_TEXT_PAGES else None


def feedback_representation(key, fields, kind, application):
    prototype = {'ref': 'n000000', 'type': 'feedback', 'key': key, 'name': key, 'content': content(key, fields), 'skipEmbedding': False}
    if emitted_bytes(prototype) <= FEEDBACK_NODE_BYTES:
        return fields, []
    long = {name: fields[name] for name in ['text', 'screeningMessages', 'learnedCriteria'] if name in fields}
    payload = compact(long)
    pages = page_fragments(payload, kind, application)
    short = {name: value for name, value in fields.items() if name not in long}
    short.update(textFingerprint=hashlib.sha256(payload.encode()).hexdigest(), textBytes=len(payload.encode()), textPages=len(pages) if pages is not None else 0, textStored='yes' if pages is not None else 'no', textEncoding='canonical-json')
    return short, pages or []


EVIDENCE_INLINE = 200
REFILL_MAX = 400


def newest_evidence(entries):
    ordered = sorted(set(entries), key=lambda entry: (utc_time(entry.rsplit('@', 1)[1]), entry), reverse=True)
    return sorted(ordered[:EVIDENCE_INLINE])


def latest_evidence(entries):
    return max((entry.rsplit('@', 1)[1] for entry in entries), key=utc_time, default=None)


def validate_model_nodes(prepared):
    for node in prepared['plan']['nodes']:
        if node['type'] not in ['fact', 'topic']:
            continue
        candidate = dict(node)
        if node['type'] == 'fact':
            fields = parse_fields(node['content'])
            longest = max(fields['evidence'], key=emitted_bytes)
            fields.update(evidence=[longest] * EVIDENCE_INLINE, evidenceListed=EVIDENCE_INLINE, support=max(EVIDENCE_INLINE, fields['support']))
            candidate['content'] = content(node['name'], fields)
        if emitted_bytes(candidate) > NODE_BYTES:
            raise ValueError('derived_node_bound')


def structural_plan(snapshot, items, existing, reference, derivations=None):
    previous = {n['name'].split(' — ', 1)[0]: n for n in existing}
    app_key = 'Application ' + str(snapshot['application']['applicationId'])
    old_app = parse_fields(previous[app_key]['content']) if app_key in previous else {}
    if old_app.get('snapshotAt') and utc_time(old_app['snapshotAt']) > utc_time(snapshot['snapshotAt']):
        return {'status': 'stale', 'plan': None, 'feedback': []}
    plan = {k: [] for k in ['nodes', 'lookups', 'ensureEdges', 'replaceEdges', 'removeEdges', 'deleteNodes', 'markers']}
    refs = {}

    def node(kind, key, fields, label=None, embedded=False, marker=None, raw=None):
        if key in refs:
            return refs[key]
        ref = 'n' + str(len(refs))
        refs[key] = ref
        title = key + (' — ' + label if label else '')
        final = content(title, fields) if raw is None else raw
        initial = dict(fields)
        if marker:
            old = parse_fields(previous[key]['content']) if key in previous else {}
            for field in marker:
                if kind == 'feedback' and field == 'derivedFingerprint':
                    initial[field] = 'pending'
                elif field in old:
                    initial[field] = old[field]
                else:
                    initial.pop(field, None)
        plan['nodes'].append({'ref': ref, 'type': kind, 'key': key, 'name': title, 'content': content(title, initial) if raw is None else raw, 'skipEmbedding': not embedded})
        probe = dict(plan['nodes'][-1], content=final)
        if emitted_bytes(probe) > (FEEDBACK_NODE_BYTES if kind == 'feedback' else NODE_BYTES):
            raise ValueError('node_bound: ' + key)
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
    job_fields.pop('targetProfile', None)
    job_fields.update(profile_summary(snapshot['job']['targetProfile']))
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
    prior_relations = set()
    removed_feedback = []
    facts_supported = 0
    for item in items:
        key, outcome = item['key'], item['outcome']
        old = parse_fields(previous[key]['content']) if key in previous else {}
        outcomes.append({'key': key, 'outcome': outcome})
        pages = []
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
            if outcome != 'unchanged':
                fields, pages = feedback_representation(key, fields, item['kind'], application['applicationId'])
            if fields.get('textStored') == 'no':
                outcomes[-1].update(textStored='no', textBytes=fields['textBytes'])
            markers = ['derivedFingerprint'] if outcome != 'unchanged' else None
            feedback_ref = node('feedback', key, fields, embedded=True, marker=markers)
            edge(feedback_ref, 'about', a)
        if outcome == 'unchanged':
            continue
        for part, fragment in enumerate(pages, 1):
            page_ref = node('feedback-text', text_page_key(item['kind'], application['applicationId'], part), {}, raw=fragment)
            edge(page_ref, 'text-of', feedback_ref)
        for part in range(len(pages) + 1, old.get('textPages', 0) + 1):
            page_ref = node('feedback-text', text_page_key(item['kind'], application['applicationId'], part), {}, raw='')
            plan['replaceEdges'].append({'source': page_ref, 'context': 'text-of', 'target': None})
            plan['deleteNodes'].append({'ref': page_ref, 'ifNoOutgoingContext': 'text-of'})
        old_keys = derivations.get(key, []) if derivations is not None else [fact_key for fact_key, fact in old_facts.items() if key in {entry.rsplit('@', 1)[0] for entry in fact['evidence']}]
        for fact_key in old_keys:
            prior_relations.add((fact_key, key))
            facts[fact_key]['support'] -= 1
            facts[fact_key]['evidence'] = [entry for entry in facts[fact_key]['evidence'] if entry.rsplit('@', 1)[0] != key]
        for fact in item.get('result', {}).get('facts', []):
            scope_key, target = {'customer': (customer_key, c), 'campaign': (campaign_key, ca), 'job': (job_key, j)}[fact['scope']]
            category, topic = fact['category'], fact['topic']
            topic_key = 'Topic ' + category + ': ' + normalise(topic)
            fact_key = 'Fact ' + scope_key + ' | ' + fact['polarity'] + ' | ' + topic_key[6:]
            evidence = list(facts.get(fact_key, {}).get('evidence', []))
            evidence.append(key + '@' + item['evidenceAt'])
            cached = newest_evidence(evidence)
            fields = dict(fact, support=facts.get(fact_key, {}).get('support', 0) + 1, evidence=cached, evidenceListed=len(cached), latestEvidenceAt=latest_evidence(cached), extractionVersion=EXTRACTION_VERSION)
            facts[fact_key] = fields
            topic_fields = {'category': category, 'subject': topic}
            topic_ref = node('topic', topic_key, topic_fields, embedded=True)
            category_ref = node('criterion-category', 'Criterion category ' + category, {'name': category, 'description': CATEGORY_DESCRIPTIONS[category]})
            edge(topic_ref, 'belongs-to', category_ref)
            fact_edges.append((fact_key, feedback_ref, target, topic_ref))
            if fact_key in old_facts and fact_key not in old_keys:
                facts_supported += 1
    facts_created, facts_deleted = 0, 0
    for key, fields in facts.items():
        old = old_facts.get(key)
        fields['evidence'] = newest_evidence(fields['evidence'])
        fields['evidenceListed'] = len(fields['evidence'])
        fields['latestEvidenceAt'] = latest_evidence(fields['evidence'])
        if fields['support'] > 0 and not fields['evidence']:
            raise ValueError('evidence_mismatch: missing refill for ' + key)
        changed = old != fields
        if not changed and not any(row[0] == key for row in fact_edges):
            continue
        if fields['support'] > 0:
            fact_ref = node('fact', key, fields, embedded=True)
            facts_created += int(old is None)
        else:
            fact_ref = lookup('fact', key)
            facts_deleted += 1
            plan['deleteNodes'].append({'ref': fact_ref, 'ifNoOutgoingContext': 'derived-from'})
        desired = {(row[0], row[1]) for row in fact_edges}
        for fact_key, feedback_key in sorted(prior_relations):
            if fact_key == key and (fact_key, refs[feedback_key]) not in desired:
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


def bounded_ingest_plans(plan):
    identities = {row['ref']: {name: row[name] for name in ['ref', 'type', 'key']} for row in plan['nodes'] + plan['lookups']}
    result = []

    def batch(rows):
        current = {}
        for field, row in rows:
            candidate = {name: list(values) for name, values in current.items()}
            candidate.setdefault(field, []).append(row)
            if field == 'nodes':
                references = []
            elif field in ['markers', 'deleteNodes']:
                references = [row['ref']]
            else:
                references = [row[name] for name in ['source', 'target'] if row.get(name) is not None]
            node_refs = {node['ref'] for node in candidate.get('nodes', [])}
            lookups = {item['ref']: item for item in candidate.get('lookups', [])}
            for ref in references:
                if ref not in node_refs:
                    lookups[ref] = identities[ref]
            if lookups:
                candidate['lookups'] = list(lookups.values())
            if plan_stdout_bytes(candidate) > PLAN_BYTES:
                if not current:
                    raise ValueError('plan_bound: operation cannot be represented')
                result.append(current)
                current = {}
                single = {field: [row]}
                if references:
                    single['lookups'] = [identities[ref] for ref in dict.fromkeys(references)]
                if plan_stdout_bytes(single) > PLAN_BYTES:
                    raise ValueError('plan_bound: operation cannot be represented')
                current = single
            else:
                current = candidate
        if current:
            result.append(current)

    nodes = sorted(plan['nodes'], key=lambda node: 0 if node['type'] == 'feedback' else 1 if node['type'] == 'feedback-text' else 2)
    batch([('nodes', row) for row in nodes])
    batch([('ensureEdges', row) for row in plan['ensureEdges']] + [('replaceEdges', row) for row in plan['replaceEdges'] if row.get('target') is not None])
    batch([('replaceEdges', row) for row in plan['replaceEdges'] if row.get('target') is None] + [('removeEdges', row) for row in plan['removeEdges']] + [('deleteNodes', row) for row in plan['deleteNodes']])
    for marker in plan['markers']:
        original = next(row for row in plan['nodes'] if row['ref'] == marker['ref'])
        final = {'nodes': [original], 'markers': [marker]}
        if plan_stdout_bytes(final) > PLAN_BYTES:
            raise ValueError('node_bound: ' + original['key'])
        result.append(final)
    return result
