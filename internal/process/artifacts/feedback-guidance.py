def guidance_listing(envelope):
    if not envelope.get('ok'):
        error = envelope.get('error', {})
        raise ValueError(str(error.get('code', 'listing-failed')) + ': ' + str(error.get('message', '')))
    return envelope['value']['nodes']


def guidance_query(question, envelope):
    nodes = guidance_listing(envelope)
    if len(nodes) != 1 or nodes[0]['type'] != 'location-reference' or nodes[0]['name'] != 'Location reference':
        raise ValueError('invalid location reference listing')
    reference = json.loads(nodes[0]['content'])
    keys = scope_chain(question['customerId'], question, reference)
    names = [json.dumps(name, ensure_ascii=False) for key in keys for name in (key, key + ' — %')]
    return {'keys': keys, 'query': {'type': 'insight', 'path': '[type:insight,name:' + '|'.join(names) + ']'}}


def guidance_answer(keys, envelope):
    nodes = guidance_listing(envelope)
    by_key = {}
    for node in nodes:
        key = node['name'].split(' — ', 1)[0]
        if node['type'] != 'insight' or key not in keys or key in by_key:
            raise ValueError('invalid insight identity')
        by_key[key] = node
    skipped = []
    for key in keys:
        index = 9
        if ' | Job category ' in key:
            index = 4 if ' | Expertise ' in key else 8
            for segment, offset in [(' | City ', 3), (' | Area ', 2), (' | Region ', 1)]:
                if segment in key:
                    index -= offset
                    break
        if key not in by_key:
            continue
        node = by_key[key]
        fields = parse_fields(node['content'])
        outcome = fields.get('extractOutcome')
        if outcome == 'contract-failure':
            skipped.append({'row': index, 'reason': outcome})
            continue
        if outcome != 'valid':
            raise ValueError('invalid extract outcome')
        return {'found': True, 'scope': {'row': index, 'label': node['name'].split(' — ', 1)[-1]}, 'text': node['content'].split('\nFields\n', 1)[0].rstrip(), 'consolidatedAt': fields['consolidatedAt'], 'insightId': node['id'], 'skipped': skipped}
    return {'found': False, 'skipped': skipped}
