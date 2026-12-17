EXTRACT_BOUND = 32768 - 1024
HOOK_BOUND = 65536 - 1024
ANSWER_BYTES = 6 * 1024
EXTRACTION_CHECKS = ['answer_bytes', 'catalogue_subject_spelling', 'closed_facts_object', 'duplicate_fact_identity', 'derived_node_bound', 'duplicate_json_key', 'empty_facts_require_reason', 'fact_enum', 'fact_fields_nonblank', 'facts_count', 'invalid_json', 'reason_nonblank', 'statement_length', 'topic_identity', 'topic_digest_collision', 'unicode_text']
REPAIR_CODES = [max(EXTRACTION_CHECKS, key=lambda value: (len(value), value))]


def native_json(value):
    if isinstance(value, dict):
        return '{' + ','.join(native_json(key) + ':' + native_json(value[key]) for key in sorted(value)) + '}'
    if isinstance(value, list):
        return '[' + ','.join(native_json(item) for item in value) + ']'
    return json.dumps(value, ensure_ascii=False, separators=(',', ':'), allow_nan=False).replace('&', '\\u0026').replace('<', '\\u003c').replace('>', '\\u003e').replace(chr(0x2028), '\\u2028').replace(chr(0x2029), '\\u2029')


def native_bytes(value):
    return len(native_json(value).encode())


def extractor_messages(projection, repair=False):
    data = {'input': projection, 'outputSchema': EXTRACT_SCHEMA}
    if repair:
        data['validationErrors'] = REPAIR_CODES
    return [{'role': 'system', 'content': EXTRACT_PROMPT}, {'role': 'user', 'content': native_json(data)}]


def hook_bytes(projection):
    response = {'context': projection, 'result': {'mode': 'continue'}}
    return len('{"started":true}\n'.encode()) + len(json.dumps(response, allow_nan=False, separators=(',', ':')).encode()) + 1


def catalogue_charge(catalogue):
    return native_bytes(native_json(catalogue)) - native_bytes(native_json([])) + native_bytes(catalogue) - native_bytes([])


def fixed_judgement_bytes(state):
    fixed = json.loads(compact(state))
    fixed['cursor'] = len(fixed['items'])
    fixed['llmCalls'] = 2 * len(fixed['items'])
    for item in fixed['items']:
        if item['outcome'] == 'pending':
            item.pop('result', None)
            item['outcome'] = 'not-generalisable'
            item['errors'] = REPAIR_CODES
    return native_bytes({'state': fixed, 'validationErrors': REPAIR_CODES})


def key_of(row):
    return row['name'].split(' — ', 1)[0]


def pair_values(keys):
    return '|'.join(compact(value) for key in keys for value in [key, key + ' — %'])


def require_rows(reply, kind, keys=None, minimum=0):
    if not reply.get('ok'):
        error = reply.get('error', {})
        raise ValueError(error.get('code', 'read_failed') + ': ' + error.get('message', 'read failed'))
    rows = reply['value']['nodes']
    seen = set()
    for row in rows:
        key = key_of(row)
        if row['type'] != kind or key in seen or keys is not None and key not in keys:
            raise ValueError('duplicate or unexpected ' + kind + ' identity')
        seen.add(key)
    if len(rows) < minimum:
        raise ValueError('missing ' + kind)
    return rows


def validate_snapshot(snapshot):
    if not isinstance(snapshot, dict):
        raise ValueError('snapshot must be an object')
    required = {'snapshotAt', 'application', 'applicant', 'customer', 'campaign', 'job'}
    if not required <= snapshot.keys() or snapshot.keys() - required - {'feedback'}:
        raise ValueError('invalid snapshot fields')
    for group, fields in [('application', ['applicationId', 'created']), ('applicant', ['applicantId']), ('customer', ['customerId', 'name']), ('campaign', ['campaignId', 'name']), ('job', ['jobId', 'title', 'language', 'expertise', 'mgoCategory', 'seniority', 'city', 'targetProfile'])]:
        value = snapshot[group]
        if not isinstance(value, dict) or any(field not in value for field in fields):
            raise ValueError('missing ' + group + ' fields')
        id_key = {'application': 'applicationId', 'applicant': 'applicantId', 'customer': 'customerId', 'campaign': 'campaignId', 'job': 'jobId'}[group]
        if type(value[id_key]) is not int or value[id_key] <= 0:
            raise ValueError('invalid ' + id_key)
    if snapshot['applicant'].keys() != {'applicantId'}:
        raise ValueError('only applicantId is accepted')
    for timestamp in [snapshot['snapshotAt'], snapshot['application']['created']]:
        utc_time(timestamp)
    for field in ['mgoCategory', 'seniority']:
        value = snapshot['job'][field]
        if not isinstance(value, dict) or type(value.get('value')) is not int or not isinstance(value.get('label'), str) or value['value'] < (-1 if field == 'mgoCategory' else 0):
            raise ValueError('invalid job enum ' + field)
    if type(snapshot['job']['expertise']) is not int or snapshot['job']['expertise'] not in [0, 1, 2, 3]:
        raise ValueError('invalid expertise')
    allowed = {
        'application': {'applicationId', 'created', 'suitabilityBand', 'status'},
        'customer': {'customerId', 'name'}, 'campaign': {'campaignId', 'name'},
        'job': {'jobId', 'title', 'language', 'expertise', 'mgoCategory', 'seniority', 'city', 'targetProfile', 'country', 'state', 'postalCode', 'latitude', 'longitude'},
    }
    for group, fields in allowed.items():
        if snapshot[group].keys() - fields:
            raise ValueError('unexpected ' + group + ' fields')
    for group, fields in [('customer', ['name']), ('campaign', ['name']), ('job', ['title', 'language', 'city'])]:
        if any(not isinstance(snapshot[group][field], str) or not snapshot[group][field].strip() for field in fields):
            raise ValueError('invalid ' + group + ' text')
    for field in ['country', 'state', 'postalCode']:
        value = snapshot['job'].get(field)
        if value is not None and not isinstance(value, str):
            raise ValueError('invalid job ' + field)
    for field, low, high in [('latitude', -90, 90), ('longitude', -180, 180)]:
        value = snapshot['job'].get(field)
        if value is not None and (type(value) not in [int, float] or not low <= value <= high):
            raise ValueError('invalid coordinate')
    for field in ['suitabilityBand', 'status']:
        value = snapshot['application'].get(field)
        if value is not None and (not isinstance(value, dict) or type(value.get('value')) is not int or value['value'] < 0 or not isinstance(value.get('label'), str) or field == 'suitabilityBand' and value['value'] > 4):
            raise ValueError('invalid application enum ' + field)
    profile = snapshot['job']['targetProfile']
    if not isinstance(profile, dict) or profile.keys() - {'required', 'beneficial'}:
        raise ValueError('invalid target profile')
    feedback = snapshot.get('feedback', {})
    if not isinstance(feedback, dict) or feedback.keys() - {'rating', 'comment', 'commentSource', 'override', 'learnedCriteria'}:
        raise ValueError('invalid feedback fields')
    if feedback.get('rating') not in [None, 'None', 'ThumbsUp', 'ThumbsDown'] or feedback.get('commentSource') not in [None, 'Manual', 'Ats']:
        raise ValueError('invalid feedback enum')
    if feedback.get('comment') is not None and not isinstance(feedback['comment'], str):
        raise ValueError('invalid feedback text')
    if feedback.get('learnedCriteria') is not None and not isinstance(feedback['learnedCriteria'], list):
        raise ValueError('invalid learnedCriteria')
    override = feedback.get('override')
    if override is not None:
        if not isinstance(override, dict) or override.keys() - {'overriddenBand', 'filter', 'reason', 'screeningMessages', 'recordedAt'} or not isinstance(override.get('recordedAt'), str) or not override['recordedAt'].endswith('Z'):
            raise ValueError('invalid override')
        utc_time(override['recordedAt'])
        if override.get('reason') is not None and not isinstance(override['reason'], str):
            raise ValueError('invalid override reason')
    return snapshot


def initial(c, allow_setup=True):
    snapshot = c.pop('snapshot')
    c.state = {'llmCalls': 0, 'cursor': 0}
    c.route = 'setup' if allow_setup and snapshot == {'setup': True} else 'reference'
    if c.route != 'setup':
        try:
            validate_snapshot(snapshot)
        except (ValueError, TypeError, KeyError) as error:
            c.state['receipt'] = {'status': 'rejected', 'error': str(error), 'llmCalls': 0, 'appliedToEnd': False}
            c.route = 'failed'
    return {'mode': 'result', 'value': None}


def read_result(c, stage):
    state, reply = c.state, c.pop('read')
    snapshot = c.pop('snapshot')
    application = str(snapshot['application']['applicationId'])
    c.route = 'next'
    c.query = {}
    try:
        if stage == 'reference':
            rows = require_rows(reply, 'location-reference', {'Location reference'}, 1)
            if len(rows) != 1:
                raise ValueError('duplicate location reference')
            reference = json.loads(rows[0]['content'])
            if not isinstance(reference.get('stateAliases'), dict) or not isinstance(reference.get('areas'), list) or not reference.get('referenceVersion'):
                raise ValueError('invalid location reference')
            original = normalise(snapshot['job'].get('state', ''))
            canonical = canonical_state(original, reference)
            state['reference'] = {'referenceVersion': reference['referenceVersion'], 'stateAliases': {original: canonical}}
            state['unmappedStates'] = int(bool(original) and original not in reference['stateAliases'])
            state['existing'] = []
            c.query = {'type': 'application', 'name': 'Application ' + application}
        elif stage == 'application':
            rows = require_rows(reply, 'application', {'Application ' + application})
            state['existing'].extend(rows)
            if rows:
                stamp = parse_fields(rows[0]['content']).get('snapshotAt')
                if stamp and utc_time(stamp) > utc_time(snapshot['snapshotAt']):
                    state['receipt'] = {'status': 'stale', 'customerId': snapshot['customer']['customerId'], 'llmCalls': 0, 'appliedToEnd': False}
                    c.route = 'failed'
                    return {'mode': 'result', 'value': None}
            keys = ['Feedback ' + kind + ' ' + application for kind in ['rating', 'ats-comment', 'override']]
            c.query = {'type': 'feedback', 'path': '[type:feedback,name:' + '|'.join(compact(key) for key in keys) + ']'}
        elif stage == 'feedback':
            keys = {'Feedback ' + kind + ' ' + application for kind in ['rating', 'ats-comment', 'override']}
            rows = require_rows(reply, 'feedback', keys)
            ids = {level + 'Id': snapshot[level][level + 'Id'] for level in ['job', 'campaign', 'customer']}
            for row in rows:
                committed_feedback_record(row)
                fields = parse_fields(row['content']) if row['content'] else {}
                if fields and fields.get('kind') != key_of(row).split(' ')[1]:
                    raise ValueError('format_mismatch: feedback kind')
                if fields.get('textPages', 0):
                    page_set_reference(fields['textFingerprint'], fields['textPages'])
                if fields and any(fields[name] != value for name, value in ids.items()):
                    raise ValueError('format_mismatch: immutable feedback ids')
            state['existing'].extend(rows)
        elif stage == 'facts':
            journal = state['items'][state['unitCursor']]
            keys = {resolve_fact_reference(ref, {level + 'Id': snapshot[level][level + 'Id'] for level in ['job', 'campaign', 'customer']}) for ref in unit_references(snapshot, state, journal)}
            rows = require_rows(reply, 'fact', keys)
            state['keptFacts'] = []
            for row in rows:
                if row['content']:
                    fact_record(row)
                    state['keptFacts'].append(key_of(row))
            state['writeCursor'] = 0
        elif stage == 'topics':
            rows = require_rows(reply, 'topic')
            state['catalogue'] = []
            state['topicShells'] = []
            registry = {}
            for row in rows:
                key = key_of(row)
                digest = topic_digest(key)
                if digest in registry and registry[digest] != key:
                    raise ValueError('format_mismatch: topic digest collision')
                registry[digest] = key
                if row['content']:
                    fields = parse_fields(row['content'])
                    if fields.get('category') not in CATEGORY_DESCRIPTIONS or not isinstance(fields.get('subject'), str) or key != topic_identity(fields['category'], fields['subject']):
                        raise ValueError('format_mismatch: catalogue row')
                    state['catalogue'].append({'category': fields['category'], 'subject': fields['subject']})
                else:
                    state['topicShells'].append(key)
                if catalogue_charge(state['catalogue']) > EXTRACT_BOUND // 2:
                    raise ValueError('catalogue_bound: rendered and retained catalogue exceeds half native budget')
            preflight_extractions(state, snapshot)
        else:
            raise ValueError('unknown read stage')
    except (ValueError, KeyError, TypeError) as error:
        if stage == 'topics':
            state.pop('catalogue', None)
        state['receipt'] = {'status': 'failed', 'phase': stage, 'error': str(error), 'customerId': snapshot['customer']['customerId'], 'llmCalls': state.get('llmCalls', 0), 'appliedToEnd': False}
        c.route = 'failed'
    return {'mode': 'result', 'value': None}


def feedback_items(snapshot):
    feedback = snapshot.get('feedback', {})
    application = snapshot['application']
    items = []
    if feedback.get('rating') not in [None, 'None'] or feedback.get('commentSource') == 'Manual' and feedback.get('comment'):
        items.append({'kind': 'rating', 'text': (feedback.get('comment') or '') if feedback.get('commentSource') == 'Manual' else '', 'evidenceAt': application['created'], 'rating': {'ThumbsDown': 'down', 'ThumbsUp': 'up'}.get(feedback.get('rating'), 'none')})
    if feedback.get('commentSource') == 'Ats' and feedback.get('comment'):
        items.append({'kind': 'ats-comment', 'text': feedback['comment'], 'evidenceAt': application['created']})
    if feedback.get('override') is not None:
        override = feedback['override']
        if not isinstance(override, dict) or not isinstance(override.get('recordedAt'), str):
            raise ValueError('override requires recordedAt')
        item = {key: override[key] for key in ['overriddenBand', 'filter', 'screeningMessages'] if key in override}
        item.update(kind='override', text=override.get('reason') or '', evidenceAt=override['recordedAt'])
        items.append(item)
    return items


def item_fingerprint(snapshot, item):
    fields = {'kind': item['kind'], 'text': item['text'], 'rating': item.get('rating'), 'jobTitle': snapshot['job']['title'], 'category': snapshot['job']['mgoCategory'], 'customer': snapshot['customer']['name'], 'campaign': snapshot['campaign']['name'], 'extractionVersion': EXTRACTION_VERSION}
    if item['kind'] == 'override':
        fields.update(overriddenBand=item.get('overriddenBand'), filter=item.get('filter'))
    return fingerprint(fields)


def prepare_items(c):
    c.query = {}
    state = c.state
    snapshot = c.pop('snapshot')
    old_app = next((parse_fields(row['content']) for row in state['existing'] if row['type'] == 'application'), {})
    if old_app.get('snapshotAt') and utc_time(old_app['snapshotAt']) > utc_time(snapshot['snapshotAt']):
        state['receipt'] = {'status': 'stale', 'customerId': snapshot['customer']['customerId'], 'llmCalls': 0, 'appliedToEnd': False}
        c.route = 'stop'
        return {'mode': 'result', 'value': None}
    previous = {key_of(row): parse_fields(row['content']) for row in state['existing'] if row['type'] == 'feedback'}
    state['items'] = []
    present = set()
    for item in feedback_items(snapshot):
        key = 'Feedback ' + item['kind'] + ' ' + str(snapshot['application']['applicationId'])
        present.add(key)
        fp = item_fingerprint(snapshot, item)
        outcome = ('repair' if previous.get(key, {}).get('pending') else 'unchanged') if previous.get(key, {}).get('derivedFingerprint') == fp else ('pending' if item['text'] else 'no-text')
        journal = {'kind': item['kind'], 'key': key, 'fingerprint': fp, 'outcome': outcome}
        if outcome == 'pending' and item['text']:
            journal['measurementClass'] = 'existingFeedback' if key in previous else 'newFeedback'
        if outcome == 'no-text':
            journal['result'] = {'facts': []}
        state['items'].append(journal)
    for key, fields in previous.items():
        if key not in present:
            state['items'].append({'key': key, 'kind': key.split(' ')[1], 'outcome': 'removed'})
    state['items'].sort(key=lambda item: ['rating', 'ats-comment', 'override'].index(item['kind']))
    try:
        preflight_writes(state, snapshot)
        c.route = 'topics'
    except (ValueError, KeyError, TypeError) as error:
        state['receipt'] = {'status': 'failed', 'phase': 'preflight', 'error': str(error), 'llmCalls': 0, 'appliedToEnd': False}
        c.route = 'stop'
    return {'mode': 'result', 'value': None}


def extractor_input(snapshot, journal, state):
    item = next(item for item in feedback_items(snapshot) if item['kind'] == journal['kind'])
    projection = {'kind': item['kind'], 'text': item['text'], 'job': {key: snapshot['job'][key] for key in ['title', 'mgoCategory', 'targetProfile']}, 'customerName': snapshot['customer']['name'], 'campaignName': snapshot['campaign']['name'], 'topicCatalogue': state.get('catalogue', []), 'categories': CATEGORY_DESCRIPTIONS}
    for key in ['rating', 'overriddenBand', 'filter']:
        if key in item:
            projection[key] = item[key]
    if snapshot.get('feedback', {}).get('learnedCriteria') is not None:
        projection['learnedCriteria'] = snapshot['feedback']['learnedCriteria']
    return projection


def preflight_extractions(state, snapshot):
    if catalogue_charge(state.get('catalogue', [])) > EXTRACT_BOUND // 2:
        raise ValueError('catalogue_bound: rendered and retained catalogue exceeds half native budget')
    pending = [item for item in state['items'] if item['outcome'] == 'pending']
    for item in pending:
        item['inputBytes'] = len(compact(extractor_input(snapshot, item, state)).encode())
    fixed = fixed_judgement_bytes(state)
    reserve = fixed + max(0, len(pending) - 1) * ANSWER_BYTES
    rejected = []
    for item in pending:
        projection = extractor_input(snapshot, item, state)
        initial = native_bytes(extractor_messages(projection))
        note = native_bytes(extractor_messages(projection, True)) - initial
        if note > 1024:
            raise ValueError('retry note exceeds native budget')
        if hook_bytes(projection) > HOOK_BOUND or initial + note + reserve > EXTRACT_BOUND:
            rejected.append(item)
    for item in rejected:
        item['outcome'] = 'input-too-large'
        item['result'] = {'facts': []}


def select_item(c):
    state = c.state
    while state['cursor'] < len(state['items']) and state['items'][state['cursor']]['outcome'] != 'pending':
        state['cursor'] += 1
    c.route = 'plan'
    if state['cursor'] < len(state['items']):
        item = state['items'][state['cursor']]
        state['llmCalls'] += 1
        c.route = 'judge'
    return {'mode': 'result', 'value': None}


def reject_duplicate_pairs(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError('duplicate_json_key')
        result[key] = value
    return result


def validate_extraction(raw):
    value = json.loads(raw, object_pairs_hook=reject_duplicate_pairs, parse_constant=lambda value: (_ for _ in ()).throw(ValueError('invalid_json')))
    if not isinstance(value, dict) or set(value) - {'facts', 'notGeneralisableReason'} or 'facts' not in value:
        raise ValueError('closed_facts_object')
    compact(value).encode('utf-8', 'strict')
    if native_bytes({'result': value}) > ANSWER_BYTES:
        raise ValueError('answer_bytes')
    facts = value['facts']
    if not isinstance(facts, list) or len(facts) > 5:
        raise ValueError('facts_count')
    if 'notGeneralisableReason' in value and (not isinstance(value['notGeneralisableReason'], str) or not value['notGeneralisableReason'].strip()):
        raise ValueError('reason_nonblank')
    if not facts and 'notGeneralisableReason' not in value:
        raise ValueError('empty_facts_require_reason')
    fields = {'statement', 'polarity', 'scope', 'category', 'topic'}
    identities = set()
    for fact in facts:
        if not isinstance(fact, dict) or set(fact) != fields or any(not isinstance(fact[key], str) or not fact[key].strip() for key in fields):
            raise ValueError('fact_fields_nonblank')
        for text in fact.values():
            text.encode('utf-8', 'strict')
        if len(fact['statement']) > 500:
            raise ValueError('statement_length')
        if fact['polarity'] not in ['demand', 'preference', 'acceptance'] or fact['scope'] not in ['job', 'campaign', 'customer'] or fact['category'] not in CATEGORY_DESCRIPTIONS:
            raise ValueError('fact_enum')
        if not normalise(fact['topic']):
            raise ValueError('topic_identity')
        identity = (fact['scope'], fact['polarity'], fact['category'], normalise(fact['topic']))
        if identity in identities:
            raise ValueError('duplicate_fact_identity')
        identities.add(identity)
    return value


def check_extraction(c, repair):
    raw = c.pop('raw')
    snapshot = c.pop('snapshot')
    item = c.state['items'][c.state['cursor']]
    c.validationErrors = []
    try:
        validated = validate_extraction(raw)
        catalogue = {(row['category'], normalise(row['subject'])): row['subject'] for row in c.state.get('catalogue', [])}
        for fact in validated['facts']:
            identity = (fact['category'], normalise(fact['topic']))
            if identity in catalogue and fact['topic'] != catalogue[identity]:
                raise ValueError('catalogue_subject_spelling')
        try:
            registry = {}
            for key in c.state.get('topicShells', []) + [topic_identity(row['category'], row['subject']) for row in c.state.get('catalogue', [])]:
                registry[topic_digest(key)] = key
            for previous in c.state['items'][:c.state['cursor']]:
                registry = validate_model_nodes(snapshot, previous.get('result', {}).get('facts', []), registry)
            validate_model_nodes(snapshot, validated['facts'], registry)
        except ValueError as error:
            if str(error).startswith('node_bound:'):
                raise ValueError('derived_node_bound') from None
            raise
        item['result'] = validated
        item['outcome'] = 'facts:' + str(len(validated['facts'])) if validated['facts'] else 'not-generalisable'
        c.route = 'advance'
    except (ValueError, TypeError, UnicodeError) as error:
        c.validationErrors = [str(error) if str(error) in EXTRACTION_CHECKS else 'unicode_text' if isinstance(error, UnicodeError) else 'invalid_json']
        if repair:
            item.pop('result', None)
            item['outcome'] = 'contract-failure'
            item['errors'] = c.validationErrors
            c.route = 'advance'
        else:
            c.state['llmCalls'] += 1
            c.route = 'repair'
    return {'mode': 'result', 'value': None}


def advance_item(c):
    c.state['cursor'] += 1
    return {'mode': 'result', 'value': None}


def prepare_judgement(c):
    snapshot, state = c.pop('snapshot'), c.pop('state')
    projection = extractor_input(snapshot, state['items'][state['cursor']], state)
    c.clear()
    c.update(projection)
    return {'mode': 'continue'}


def preflight_writes(state, snapshot):
    bounded_ingest_plans(structure_plan(snapshot, state['existing'], state['reference']))
    for journal in state['items']:
        if journal['outcome'] in ['unchanged', 'repair', 'removed']:
            continue
        fields, pages = unit_material(snapshot, journal)
        graph_node('feedback', journal['key'], content(journal['key'], fields))
        if fields.get('textStored') == 'no':
            journal['outcome'] = 'input-too-large'
            journal['result'] = {'facts': []}
    if INGEST_MAX_VISITS < 1024 or INGEST_MAX_DISPATCHES < 256:
        raise ValueError('write_visit_bound: protocol worst-case exceeds authored limits')


def extraction_measurements(items):
    classes = {name: {outcome: 0 for outcome in ['eligible', 'facts', 'notGeneralisable', 'contractFailure', 'inputTooLarge']} for name in ['newFeedback', 'existingFeedback']}
    outcomes = {'not-generalisable': 'notGeneralisable', 'contract-failure': 'contractFailure', 'input-too-large': 'inputTooLarge'}
    outcomes.update({'facts:' + str(count): 'facts' for count in range(6)})
    slots = {'rating': 'rating', 'ats-comment': 'atsComment', 'override': 'override'}
    measurements = {'version': 1, 'complete': True, 'classes': classes, 'units': {}}
    for item in items:
        category = item.get('measurementClass')
        if category is None:
            continue
        classes[category]['eligible'] += 1
        outcome = outcomes.get(item['outcome'])
        if outcome is None:
            measurements['complete'] = False
            continue
        classes[category][outcome] += 1
        measurements['units'][slots[item['kind']]] = {'class': category, 'outcome': outcome}
    return measurements


def ingest_summary(snapshot, state):
    feedback = []
    for item in state['items']:
        row = {key: value for key, value in item.items() if key in ['key', 'kind', 'outcome', 'fingerprint']}
        if item['outcome'] not in ['unchanged', 'repair', 'removed']:
            fields, _ = unit_material(snapshot, item)
            row.update({name: fields[name] for name in ['textStored', 'textBytes', 'textPages'] if name in fields})
        feedback.append(row)
    return {'status': 'partial' if any(item['outcome'] in ['contract-failure', 'input-too-large'] for item in state['items']) else 'completed', 'customerId': snapshot['customer']['customerId'], 'llmCalls': state['llmCalls'], 'feedback': feedback, 'unmappedStates': state.get('unmappedStates', 0), 'measurements': extraction_measurements(state['items'])}


def prepare_apply(c):
    snapshot, state = c.pop('snapshot'), c.state
    state['writeStage'] = 'structure'
    state['writeCursor'] = 0
    state['unitCursor'] = 0
    state['writeReport'] = {'status': 'COMPLETED', **{name: 0 for name in ['nodesCreated', 'nodesUpdated', 'nodesUnchanged', 'edgesAdded', 'edgesRemoved']}}
    return {'mode': 'result', 'value': ingest_summary(snapshot, state)}


def select_unit(c):
    snapshot, state = c.pop('snapshot'), c.state
    while state['unitCursor'] < len(state['items']) and state['items'][state['unitCursor']]['outcome'] == 'unchanged':
        state['unitCursor'] += 1
    state['writeCursor'] = 0
    state['keptFacts'] = []
    c.query = {}
    c.route = 'apply'
    if state['unitCursor'] >= len(state['items']):
        state['writeStage'] = 'snapshot'
    else:
        state['writeStage'] = 'unit'
        refs = unit_references(snapshot, state, state['items'][state['unitCursor']])
        if refs:
            ids = {level + 'Id': snapshot[level][level + 'Id'] for level in ['job', 'campaign', 'customer']}
            c.query = {'type': 'fact', 'path': '[type:fact,name:' + '|'.join(compact(resolve_fact_reference(ref, ids)) for ref in refs) + ']'}
            c.route = 'facts'
    return {'mode': 'result', 'value': None}


def current_plans(snapshot, state):
    if state['writeStage'] == 'structure':
        return bounded_ingest_plans(structure_plan(snapshot, state['existing'], state['reference']))
    if state['writeStage'] == 'unit':
        return unit_plans(snapshot, state, state['items'][state['unitCursor']])
    key = 'Application ' + str(snapshot['application']['applicationId'])
    structural = structure_plan(snapshot, state['existing'], state['reference'])
    original = next(row for row in structural['nodes'] if row['key'] == key)
    fields = parse_fields(original['content'])
    fields['snapshotAt'] = snapshot['snapshotAt']
    return [{'nodes': [original], 'markers': [{'ref': original['ref'], 'content': content(original['name'], fields)}]}]


def apply_plan(c):
    snapshot, state = c.pop('snapshot'), c.pop('state')
    plan = current_plans(snapshot, state)[state['writeCursor']]
    if plan_stdout_bytes(plan) > PLAN_BYTES:
        raise ValueError('plan_bound: current protocol plan')
    c.clear()
    c['plan'] = plan
    return {'mode': 'continue'}


def check_apply(c):
    report, snapshot = c.pop('report'), c.pop('snapshot')
    state = c.state
    total = state['writeReport']
    for name in ['nodesCreated', 'nodesUpdated', 'nodesUnchanged', 'edgesAdded', 'edgesRemoved']:
        total[name] += report.get(name, 0)
    c.route = 'finish'
    if report['status'] == 'COMPLETED':
        state['writeCursor'] += 1
        if state['writeCursor'] < len(current_plans(snapshot, state)):
            c.route = 'apply'
        elif state['writeStage'] != 'snapshot':
            if state['writeStage'] == 'unit':
                state['unitCursor'] += 1
            c.route = 'unit'
    else:
        total.update(status=report['status'], error=report.get('error', ''), affected=report.get('affected', []))
    c.report = total
    return {'mode': 'result', 'value': None}


def finish(c):
    report, receipt = c.pop('report'), c.pop('summary')
    receipt.update(appliedToEnd=report['status'] == 'COMPLETED', graphStatus=report['status'], **{name: report[name] for name in ['nodesCreated', 'nodesUpdated', 'nodesUnchanged', 'edgesAdded', 'edgesRemoved']})
    if report['status'] != 'COMPLETED':
        receipt.update(status='failed', error=report.get('error', ''), affected=report.get('affected', []))
    return {'mode': 'result', 'value': receipt}
