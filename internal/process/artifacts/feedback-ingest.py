EXTRACTION_VERSION = 'feedback-extract/4'

NODE_BYTES = 16 * 1024
FEEDBACK_NODE_BYTES = 1280
TEXT_PAGE_BYTES = 12 * 1024
MAX_TEXT_PAGES = 16
PLAN_BYTES = 24 * 1024


def emitted_bytes(value):
    return len(json.dumps(value, allow_nan=False, separators=(',', ':')).encode())


def node_bytes(value):
    return max(emitted_bytes(value), native_bytes(value))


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


def text_page_key(kind, application, part, text_fingerprint):
    return 'Feedback text ' + kind + ' ' + str(application) + ' | ' + text_fingerprint + ' | part ' + str(part)


def page_fragments(payload, kind, application):
    fragments, current, cost, native_cost = [], [], 0, 0
    offset = 0
    text_fingerprint = hashlib.sha256(payload.encode()).hexdigest()
    part = 0
    while offset < len(payload):
        width = 6 if payload[offset:offset + 2] == '\\u' else 2 if payload[offset] == chr(92) else 1
        token = payload[offset:offset + width]
        if part != len(fragments) + 1:
            part = len(fragments) + 1
            key = text_page_key(kind, application, part, text_fingerprint)
            prototype = {'ref': 'n0000000000000000', 'type': 'feedback-text', 'key': key, 'name': key, 'content': '', 'skipEmbedding': True}
            overhead, native_overhead = emitted_bytes(prototype), native_bytes(prototype)
        size, native_size = emitted_bytes(token) - 2, native_bytes(token) - 2
        if current and max(cost + size + overhead, native_cost + native_size + native_overhead) > TEXT_PAGE_BYTES:
            fragments.append(''.join(current))
            if len(fragments) > MAX_TEXT_PAGES:
                return None
            current, cost, native_cost = [], 0, 0
            continue
        if max(size + overhead, native_size + native_overhead) > TEXT_PAGE_BYTES:
            raise ValueError('text page character cannot be represented')
        current.append(token)
        cost += size
        native_cost += native_size
        offset += width
    if current:
        fragments.append(''.join(current))
    return fragments if len(fragments) <= MAX_TEXT_PAGES else None


def feedback_representation(key, fields, kind, application):
    reserved = dict(fields)
    reserved['derivations'] = ' '.join('j.d.' + format(i, '016x') for i in range(5))
    reserved['pending'] = reserved['derivations'] + ' t.' + 'f' * 64 + '.16'
    prototype = {'ref': 'n0000000000000000', 'type': 'feedback', 'key': key, 'name': key, 'content': content(key, reserved), 'skipEmbedding': False}
    if node_bytes(prototype) <= FEEDBACK_NODE_BYTES:
        return fields, []
    long = {name: fields[name] for name in ['text', 'screeningMessages', 'learnedCriteria'] if name in fields}
    payload = compact(long)
    pages = page_fragments(payload, kind, application)
    short = {name: value for name, value in fields.items() if name not in long}
    short.update(textFingerprint=hashlib.sha256(payload.encode()).hexdigest(), textBytes=len(payload.encode()), textPages=len(pages) if pages is not None else 0, textStored='yes' if pages is not None else 'no', textEncoding='canonical-json')
    fixed = dict(short, derivations=reserved['derivations'], pending=reserved['pending'])
    if node_bytes(dict(prototype, content=content(key, fixed))) > FEEDBACK_NODE_BYTES:
        raise ValueError('node_bound: ' + key)
    return short, pages or []



def structure_plan(snapshot, existing, reference):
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
                if field in old:
                    initial[field] = old[field]
                else:
                    initial.pop(field, None)
        plan['nodes'].append({'ref': ref, 'type': kind, 'key': key, 'name': title, 'content': content(title, initial) if raw is None else raw, 'skipEmbedding': not embedded})
        probe = dict(plan['nodes'][-1], content=final)
        if node_bytes(probe) > (FEEDBACK_NODE_BYTES if kind == 'feedback' else NODE_BYTES):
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

    plan['markers'] = []
    return plan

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
    for marker in plan.get('markers', []):
        original = next(row for row in plan['nodes'] if row['ref'] == marker['ref'])
        final = {'nodes': [original], 'markers': [marker]}
        if plan_stdout_bytes(final) > PLAN_BYTES:
            raise ValueError('node_bound: ' + original['key'])
        result.append(final)
    return result


def graph_ref(key):
    return 'n' + hashlib.sha256(key.encode()).hexdigest()[:16]


def graph_node(kind, key, body, embedded=False):
    row = {'ref': graph_ref(key), 'type': kind, 'key': key, 'name': key, 'content': body, 'skipEmbedding': not (embedded or kind == 'feedback')}
    if node_bytes(row) > (FEEDBACK_NODE_BYTES if kind == 'feedback' else TEXT_PAGE_BYTES if kind == 'feedback-text' else NODE_BYTES):
        raise ValueError('node_bound: ' + key)
    return row


def fact_spec(snapshot, fact):
    topic = topic_identity(fact['category'], fact['topic'])
    digest = topic_digest(topic)
    ref = fact_reference(fact['scope'], fact['polarity'], digest)
    ids = {level + 'Id': snapshot[level][level + 'Id'] for level in ['job', 'campaign', 'customer']}
    key = resolve_fact_reference(ref, ids)
    fields = {name: fact[name] for name in ['polarity', 'scope', 'category']}
    fields.update(topic=topic, extractionVersion=EXTRACTION_VERSION)
    return ref, graph_node('fact', key, content(fact['statement'], fields), True), graph_node('topic', topic, content(fact['topic'], {'category': fact['category'], 'subject': fact['topic']}), True)


def validate_model_nodes(snapshot, facts, registry):
    updated = dict(registry)
    for fact in facts:
        _, _, topic = fact_spec(snapshot, fact)
        digest = topic_digest(topic['key'])
        if digest in updated and updated[digest] != topic['key']:
            raise ValueError('topic_digest_collision')
        updated[digest] = topic['key']
    return updated


def item_fields(snapshot, item):
    fields = {key: item[key] for key in ['kind', 'text', 'evidenceAt', 'rating', 'overriddenBand', 'filter', 'screeningMessages'] if key in item}
    fields.update({level + 'Id': snapshot[level][level + 'Id'] for level in ['job', 'campaign', 'customer']})
    if snapshot.get('feedback', {}).get('learnedCriteria') is not None:
        fields['learnedCriteria'] = snapshot['feedback']['learnedCriteria']
    return fields


def page_set(fields):
    if fields.get('textStored') == 'yes' and fields.get('textPages', 0):
        return page_set_reference(fields['textFingerprint'], fields['textPages'])
    return None


def unit_material(snapshot, journal):
    item = next((item for item in feedback_items(snapshot) if item['kind'] == journal['kind']), None)
    if item is None:
        return None, []
    fields = item_fields(snapshot, item)
    fields.update(derivedFingerprint=journal['fingerprint'], extractionVersion=EXTRACTION_VERSION, factOutcome=journal['outcome'], derivations='', pending='')
    fields, pages = feedback_representation(journal['key'], fields, item['kind'], snapshot['application']['applicationId'])
    return fields, pages


def unit_references(snapshot, state, journal):
    previous = next((row for row in state['existing'] if key_of(row) == journal['key']), None)
    old = parse_fields(previous['content']) if previous and previous['content'] else {}
    if journal['outcome'] == 'repair':
        return decode_derivations(old['derivations'])
    return tuple(sorted(fact_spec(snapshot, fact)[0] for fact in journal.get('result', {}).get('facts', [])))


def unit_plans(snapshot, state, journal):
    key = journal['key']
    previous = next((row for row in state['existing'] if key_of(row) == key), None)
    current = previous['content'] if previous else ''
    old = parse_fields(current) if current else {}
    d = set(decode_derivations(old.get('derivations', '')))
    stored_p, stored_page = decode_pending(old.get('pending', ''))
    n = set(unit_references(snapshot, state, journal))
    ids = {level + 'Id': snapshot[level][level + 'Id'] for level in ['job', 'campaign', 'customer']}
    app = 'Application ' + str(snapshot['application']['applicationId'])
    fields, fragments = unit_material(snapshot, journal)
    old_page = page_set(old)
    new_page = old_page if journal['outcome'] == 'repair' else page_set(fields) if fields else None
    plans = []

    def plan():
        return {name: [] for name in ['nodes', 'lookups', 'ensureEdges', 'replaceEdges', 'removeEdges', 'deleteNodes', 'markers']}

    def lookup(p, kind, identity):
        if not any(row['ref'] == graph_ref(identity) for row in p['nodes'] + p['lookups']):
            p['lookups'].append({'ref': graph_ref(identity), 'type': kind, 'key': identity})
        return graph_ref(identity)

    def edge(p, source_kind, source, verb, target_kind, target, remove=False):
        source = lookup(p, source_kind, source)
        target = lookup(p, target_kind, target)
        p['removeEdges' if remove else 'ensureEdges'].append({'source': source, 'target': target, 'linkType': 'Unidirectional', 'context': verb})

    def cleanup(p, references, pages):
        for ref in sorted(references):
            fact = resolve_fact_reference(ref, ids)
            edge(p, 'fact', fact, 'derived-from', 'feedback', key, True)
            p['deleteNodes'].append({'ref': graph_ref(fact), 'ifNoOutgoingContext': 'derived-from'})
        if pages:
            fp, count = decode_page_set_reference(pages)
            for i in range(1, count + 1):
                page = text_page_key(journal['kind'], snapshot['application']['applicationId'], i, fp)
                edge(p, 'feedback-text', page, 'text-of', 'feedback', key, True)
                p['deleteNodes'].append({'ref': graph_ref(page), 'ifNoOutgoingContext': 'text-of'})

    def marker(p, desired):
        nonlocal current
        p['lookups'] = [row for row in p['lookups'] if row['ref'] != graph_ref(key)]
        p['nodes'].append(graph_node('feedback', key, current))
        p['markers'].append({'ref': graph_ref(key), 'content': content(key, desired)})
        graph_node('feedback', key, p['markers'][-1]['content'])
        current = p['markers'][-1]['content']
        if plan_stdout_bytes(p) > PLAN_BYTES:
            raise ValueError('plan_bound: unit marker')
        plans.append(p)

    p = plan()
    cleanup(p, set(stored_p) - d - n, stored_page if stored_page != new_page else None)
    intent = dict(old) if old else dict(ids, kind=journal['kind'], derivations='')
    if journal['outcome'] == 'removed':
        intent.update(derivedFingerprint='withdrawn', derivations='', pending=encode_pending(d, old_page))
        marker(p, intent)
        p = plan()
        cleanup(p, d, old_page)
        edge(p, 'feedback', key, 'about', 'application', app, True)
        p['deleteNodes'].append({'ref': graph_ref(key), 'ifNoOutgoingContext': 'about'})
        plans.append(p)
        return plans
    intent['pending'] = '' if journal['outcome'] == 'repair' else encode_pending(n - d, new_page if new_page != old_page else None)
    if previous:
        marker(p, intent)
    else:
        current = content(key, intent)
        p['lookups'] = [row for row in p['lookups'] if row['ref'] != graph_ref(key)]
        p['nodes'].append(graph_node('feedback', key, current))
        plans.append(p)
    if journal['outcome'] == 'repair':
        return plans
    p = plan()
    topics = {}
    for fact in journal.get('result', {}).get('facts', []):
        ref, node, topic = fact_spec(snapshot, fact)
        if node['key'] not in state.get('keptFacts', []):
            p['nodes'].append(node)
        topics[topic['key']] = topic
    populated = {topic_identity(row['category'], row['subject']) for row in state.get('catalogue', [])}
    populated.update(topic_identity(fact['category'], fact['topic']) for prior in state['items'][:state['unitCursor']] for fact in prior.get('result', {}).get('facts', []))
    for topic in topics.values():
        category = parse_fields(topic['content'])['category']
        category_key = 'Criterion category ' + category
        if not any(row['key'] == category_key for row in p['nodes']):
            p['nodes'].append(graph_node('criterion-category', category_key, content(category_key, {'name': category, 'description': CATEGORY_DESCRIPTIONS[category]})))
        if topic['key'] not in populated:
            p['nodes'].append(topic)
    for i, fragment in enumerate(fragments, 1):
        page = text_page_key(journal['kind'], snapshot['application']['applicationId'], i, fields['textFingerprint'])
        p['nodes'].append(graph_node('feedback-text', page, fragment))
    plans.extend(bounded_ingest_plans(p))
    p = plan()
    edge(p, 'feedback', key, 'about', 'application', app)
    for i in range(1, len(fragments) + 1):
        page = text_page_key(journal['kind'], snapshot['application']['applicationId'], i, fields['textFingerprint'])
        edge(p, 'feedback-text', page, 'text-of', 'feedback', key)
    populated = {topic_identity(row['category'], row['subject']) for row in state.get('catalogue', [])}
    populated.update(topic_identity(fact['category'], fact['topic']) for prior in state['items'][:state['unitCursor']] for fact in prior.get('result', {}).get('facts', []))
    for topic in topics.values():
        category = 'Criterion category ' + parse_fields(topic['content'])['category']
        edge(p, 'topic', topic['key'], 'belongs-to', 'criterion-category', category)
    for fact in journal.get('result', {}).get('facts', []):
        _, node, topic = fact_spec(snapshot, fact)
        scope = {'job': 'Job ', 'campaign': 'Campaign ', 'customer': 'Customer '}[fact['scope']] + str(ids[fact['scope'] + 'Id'])
        edge(p, 'fact', node['key'], 'applies-to', fact['scope'], scope)
        edge(p, 'fact', node['key'], 'concerns', 'topic', topic['key'])
    plans.extend(bounded_ingest_plans(p))
    p = plan()
    for ref in sorted(n):
        edge(p, 'fact', resolve_fact_reference(ref, ids), 'derived-from', 'feedback', key)
    plans.extend(bounded_ingest_plans(p))
    p = plan()
    fields.update(derivations=encode_derivations(n), pending=encode_pending(d - n, old_page if old_page != new_page else None))
    marker(p, fields)
    p = plan()
    cleanup(p, d - n, old_page if old_page != new_page else None)
    fields['pending'] = ''
    marker(p, fields)
    return plans
