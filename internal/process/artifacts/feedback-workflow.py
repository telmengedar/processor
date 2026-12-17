EXTRACT_INPUT_BYTES = 24 * 1024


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
            keys = ['Feedback ' + kind + ' ' + application for kind in ['rating', 'ats-comment', 'override']]
            c.query = {'type': 'feedback', 'path': '[type:feedback,name:' + '|'.join(compact(key) for key in keys) + ']'}
        elif stage == 'feedback':
            keys = {'Feedback ' + kind + ' ' + application for kind in ['rating', 'ats-comment', 'override']}
            state['existing'].extend(require_rows(reply, 'feedback', keys))
            scope_keys = ['Job ' + str(snapshot['job']['jobId']), 'Campaign ' + str(snapshot['campaign']['campaignId']), 'Customer ' + str(snapshot['customer']['customerId'])]
            c.query = {'type': 'fact', 'path': '[type:job|campaign|customer,name:' + pair_values(scope_keys) + ']/[type:fact]'}
        elif stage == 'facts':
            rows = require_rows(reply, 'fact')
            scopes = {'Job ' + str(snapshot['job']['jobId']), 'Campaign ' + str(snapshot['campaign']['campaignId']), 'Customer ' + str(snapshot['customer']['customerId'])}
            for row in rows:
                if key_of(row).split(' | ', 1)[0] not in {'Fact ' + scope for scope in scopes}:
                    raise ValueError('unexpected fact scope')
                fields = parse_fields(row['content'])
                evidence = fields.get('evidence')
                if not isinstance(evidence, list) or any(not isinstance(entry, str) or '@' not in entry for entry in evidence) or type(fields.get('support')) is not int or fields['support'] != len(evidence) or len({entry.rsplit('@', 1)[0] for entry in evidence}) != len(evidence):
                    raise ValueError('invalid fact evidence/support')
                if not isinstance(fields.get('statement'), str) or not fields['statement'].strip() or fields.get('scope') not in ['job', 'campaign', 'customer'] or fields.get('polarity') not in ['demand', 'preference', 'acceptance'] or fields.get('category') not in CATEGORY_DESCRIPTIONS or not isinstance(fields.get('topic'), str):
                    raise ValueError('invalid fact fields')
            state['existing'].extend(rows)
        elif stage == 'topics':
            rows = require_rows(reply, 'topic')
            state['catalogue'] = []
            catalogue_bytes = 2
            for row in rows:
                fields = parse_fields(row['content'])
                if fields.get('category') not in CATEGORY_DESCRIPTIONS or not isinstance(fields.get('subject'), str) or not normalise(fields['subject']) or key_of(row) != 'Topic ' + fields['category'] + ': ' + normalise(fields['subject']):
                    raise ValueError('invalid catalogue row')
                pair = {'category': fields['category'], 'subject': fields['subject']}
                catalogue_bytes += len(compact(pair).encode()) + int(bool(state['catalogue']))
                if catalogue_bytes > EXTRACT_INPUT_BYTES // 2:
                    raise ValueError('catalogue_bound: compact catalogue exceeds half extractor input budget')
                state['catalogue'].append(pair)
            preflight_extractions(state, snapshot)
        else:
            raise ValueError('unknown read stage')
    except (ValueError, KeyError, TypeError) as error:
        if stage == 'topics':
            state.pop('catalogue', None)
        state['receipt'] = {'status': 'failed', 'phase': stage, 'error': str(error), 'customerId': snapshot['customer']['customerId'], 'llmCalls': 0, 'appliedToEnd': False}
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
    state = c.state
    snapshot = c.pop('snapshot')
    old_app = next((parse_fields(row['content']) for row in state['existing'] if row['type'] == 'application'), {})
    if old_app.get('snapshotAt') and utc_time(old_app['snapshotAt']) > utc_time(snapshot['snapshotAt']):
        state['receipt'] = {'status': 'stale', 'customerId': snapshot['customer']['customerId'], 'llmCalls': 0, 'appliedToEnd': False}
        c.route = 'stale'
        return {'mode': 'result', 'value': None}
    previous = {key_of(row): parse_fields(row['content']) for row in state['existing'] if row['type'] == 'feedback'}
    state['items'] = []
    present = set()
    for item in feedback_items(snapshot):
        key = 'Feedback ' + item['kind'] + ' ' + str(snapshot['application']['applicationId'])
        present.add(key)
        fp = item_fingerprint(snapshot, item)
        outcome = 'unchanged' if previous.get(key, {}).get('derivedFingerprint') == fp else ('pending' if item['text'] else 'no-text')
        journal = {'kind': item['kind'], 'key': key, 'fingerprint': fp, 'outcome': outcome}
        if outcome == 'no-text':
            journal['result'] = {'facts': []}
        state['items'].append(journal)
    for key, fields in previous.items():
        if key not in present:
            state['items'].append({'key': key, 'kind': fields['kind'], 'outcome': 'removed'})
    c.route = 'topics' if any(item['outcome'] == 'pending' for item in state['items']) else 'plan'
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
    catalogue_bytes = len(compact(state.get('catalogue', [])).encode())
    if catalogue_bytes > EXTRACT_INPUT_BYTES // 2:
        raise ValueError('catalogue_bound: compact catalogue exceeds half extractor input budget')
    for item in state['items']:
        if item['outcome'] == 'pending':
            item['inputBytes'] = len(compact(extractor_input(snapshot, item, state)).encode())
            if item['inputBytes'] > EXTRACT_INPUT_BYTES:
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
            raise ValueError('duplicate JSON key')
        result[key] = value
    return result


def validate_extraction(raw):
    value = json.loads(raw, object_pairs_hook=reject_duplicate_pairs, parse_constant=lambda value: (_ for _ in ()).throw(ValueError('nonfinite JSON')))
    if not isinstance(value, dict) or set(value) - {'facts', 'notGeneralisableReason'} or 'facts' not in value:
        raise ValueError('extraction must be a closed facts object')
    compact(value).encode('utf-8', 'strict')
    facts = value['facts']
    if not isinstance(facts, list) or len(facts) > 5:
        raise ValueError('facts must be a list of at most five')
    if 'notGeneralisableReason' in value and (not isinstance(value['notGeneralisableReason'], str) or not value['notGeneralisableReason'].strip()):
        raise ValueError('notGeneralisableReason must be nonblank')
    if not facts and 'notGeneralisableReason' not in value:
        raise ValueError('empty facts require notGeneralisableReason')
    fields = {'statement', 'polarity', 'scope', 'category', 'topic'}
    identities = set()
    for fact in facts:
        if not isinstance(fact, dict) or set(fact) != fields or any(not isinstance(fact[key], str) or not fact[key].strip() for key in fields):
            raise ValueError('fact fields must be exactly the five nonblank strings')
        for text in fact.values():
            text.encode('utf-8', 'strict')
        if len(fact['statement']) > 500:
            raise ValueError('statement exceeds 500 Unicode characters')
        if fact['polarity'] not in ['demand', 'preference', 'acceptance'] or fact['scope'] not in ['job', 'campaign', 'customer'] or fact['category'] not in CATEGORY_DESCRIPTIONS:
            raise ValueError('invalid fact enum')
        if not normalise(fact['topic']):
            raise ValueError('topic has no valid identity characters')
        identity = (fact['scope'], fact['polarity'], fact['category'], normalise(fact['topic']))
        if identity in identities:
            raise ValueError('duplicate fact identity')
        identities.add(identity)
    return value


def check_extraction(c, repair):
    raw = c.pop('raw')
    item = c.state['items'][c.state['cursor']]
    c.validationErrors = []
    c.previousOutputJson = ''
    try:
        validated = validate_extraction(raw)
        catalogue = {(row['category'], normalise(row['subject'])): row['subject'] for row in c.state.get('catalogue', [])}
        for fact in validated['facts']:
            identity = (fact['category'], normalise(fact['topic']))
            if identity in catalogue and fact['topic'] != catalogue[identity]:
                raise ValueError('existing catalogue subject must be copied verbatim')
        item['result'] = validated
        item['outcome'] = 'facts:' + str(len(validated['facts'])) if validated['facts'] else 'not-generalisable'
        c.route = 'advance'
    except (ValueError, TypeError, UnicodeError) as error:
        c.validationErrors = [str(error)]
        c.previousOutputJson = raw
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


def prepared_plan(snapshot, state):
    actual = {item['kind']: item for item in feedback_items(snapshot)}
    items = []
    for journal in state['items']:
        item = dict(actual.get(journal['kind'], {}))
        item.update(journal)
        items.append(item)
    prepared = structural_plan(snapshot, items, state['existing'], state['reference'])
    prepared['llmCalls'] = state['llmCalls']
    prepared['unmappedStates'] = state.get('unmappedStates', 0)
    return prepared


def prepare_apply(c):
    prepared = prepared_plan(c.pop('snapshot'), c.state)
    return {'mode': 'result', 'value': {key: value for key, value in prepared.items() if key != 'plan'}}


def apply_plan(c):
    prepared = prepared_plan(c.pop('snapshot'), c.pop('state'))
    c.clear()
    c['plan'] = prepared['plan']
    return {'mode': 'continue'}


def finish(c):
    report, prepared = c.pop('report'), c.pop('summary')
    receipt = {key: value for key, value in prepared.items() if key != 'plan'}
    receipt.update(appliedToEnd=report['status'] == 'COMPLETED', graphStatus=report['status'], nodesCreated=report['nodesCreated'], nodesUpdated=report['nodesUpdated'], nodesUnchanged=report['nodesUnchanged'], edgesAdded=report['edgesAdded'], edgesRemoved=report['edgesRemoved'])
    if report['status'] != 'COMPLETED':
        receipt['status'] = 'failed'
        receipt['error'] = report.get('error', '')
        receipt['affected'] = report.get('affected', [])
        for key in ['factsCreated', 'factsSupported', 'factsDeleted']:
            receipt.pop(key, None)
    return {'mode': 'result', 'value': receipt}
