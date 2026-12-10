"""Fourteen fixed glossary submissions through the existing private suitability adapter."""

import copy
import hashlib
import json
from pathlib import Path
from urllib.parse import urlencode

import suitability_runner as runner


HERE = Path(__file__).resolve().parents[1] / 'artifacts/experiments/suitability-glossary'
REAL = ('C05', 'C06', 'C08', 'C09', 'C10')
SYNTHETIC = tuple('S%02d' % i for i in range(1, 10))
SCHEDULE = [(label, 1) for label in SYNTHETIC + REAL]


def content():
    return json.loads((HERE / 'reviewed-content.json').read_text())


def candidate():
    return json.loads((HERE / 'candidate.json').read_text())


def hooks(symbol='code_glossary'):
    namespace = {}
    source = next(n['body'] for n in candidate()['nodes'] if n['symbol'] == symbol)
    exec(compile(source, 'reviewed_glossary_hook', 'exec'), namespace)
    return namespace


def synthetic_arguments(label, plan, day):
    packet = content()
    entry = next(row for row in packet['probes']['schedule'] if row['label'] == label)
    fixture = packet['probes']['fixtures'][entry['fixture']]
    requirements = [{'ref': 'R0', 'section': 'location', 'category': 'location',
                     'text': 'Fictional co-located test; no travel constraint.'}]
    mapping = {}
    for key, text in fixture['requirements'].items():
        mapped = 'R%d' % len(requirements)
        mapping[key] = mapped
        requirements.append({'ref': mapped, 'section': 'required', 'category': 'synthetic', 'text': text})
    entries = []
    for key, text in fixture['profile'].items():
        mapped = 'P%d' % (len(entries) + 1)
        mapping[key] = mapped
        entries.append({'ref': mapped, 'category': 'synthetic', 'source': 'Profile', 'text': text})
    args = {'case': {'job': {'title': 'Fictional glossary probe', 'language': 'en',
                            'description': 'Isolated definition recognition probe.', 'facts': [],
                            'requirements': requirements},
                     'applicant': {'entries': entries}, 'distance': 0, 'today': day},
            'caseRefs': [r['ref'] for r in requirements + entries], 'exclude': [],
            'jobRef': {'jobNode': None, 'customerNode': plan['customer']['node'],
                       'title': 'Fictional glossary probe', 'occupation': '', 'customer': 'Fictional',
                       'glossarySynthetic': True, 'glossary': copy.deepcopy(plan)}}
    return args, {**entry, 'refMap': mapping,
                  'requiredRefs': [mapping[ref] for ref in fixture['requiredRefs']]}


def prepare(adapter, binding_packet):
    runner.require(isinstance(binding_packet, dict) and set(binding_packet) == {'schemaVersion', 'plans'}
                   and type(binding_packet['schemaVersion']) is int and binding_packet['schemaVersion'] == 1,
                   'glossary_bindings_shape')
    plans = binding_packet['plans']
    runner.require(isinstance(plans, dict) and set(plans) == set(SYNTHETIC + REAL), 'glossary_schedule')
    runner.require(adapter.prepared is not None and not hasattr(adapter, 'started'), 'campaign_state')
    packet_nodes = adapter.config['packetNodes']
    runner.require(len(packet_nodes) == 1 and packet_nodes[0]['id'] == 1220, 'glossary_existing_packet')
    prepared, metadata = {}, {}
    day = adapter.prepared[REAL[0]][0]['case']['today']
    validator = hooks()['validate_plan']
    for label in SYNTHETIC + REAL:
        plan = plans[label]
        if label in SYNTHETIC:
            args, metadata[label] = synthetic_arguments(label, plan, day)
            prod = {'verdict': None, 'lastscreenedat': None}
        else:
            args, prod = copy.deepcopy(adapter.prepared[label])
            args['jobRef']['glossary'] = copy.deepcopy(plan)
        validator(plan, args['jobRef'], args['caseRefs'])
        prepared[label] = (args, prod)
    for a, b in (('S01', 'S02'), ('S03', 'S04'), ('S05', 'S06'), ('S07', 'S08')):
        left, right = copy.deepcopy(prepared[a][0]), copy.deepcopy(prepared[b][0])
        left['jobRef'].pop('glossary')
        right['jobRef'].pop('glossary')
        runner.require(left == right, 'synthetic_pair_changed')
    sources = qualify_sources(adapter, prepared)
    adapter.glossary_sources = {str(nid): raw.decode('utf-8') for nid, raw in sources.items()}
    instruction = next(n['body']['input']['instruction'] for n in candidate()['nodes'] if n['symbol'] == 'glossary_init')
    build_context = hooks()['reference_context']
    for args, _ in prepared.values():
        args['jobRef']['glossaryContext'] = build_context(args['jobRef']['glossary'], adapter.glossary_sources, instruction)
        args['jobRef']['feedbackContext'] = prepare_feedback(adapter, args)
    adapter.glossary_contexts = {label: args['jobRef']['glossaryContext'] for label, (args, _) in prepared.items()}
    return prepared, metadata


def prepare_feedback(adapter, args):
    ref = args['jobRef']
    empty = {'ok': True, 'value': []}
    context = {'jobRef': ref, 'job': empty, 'customer': empty, 'analog': empty,
               'currentJob': None, 'currentCustomer': None}
    if not ref.get('glossarySynthetic'):
        queries = hooks('code_prepare')['execute']({'jobRef': ref, 'exclude': args['exclude']})['value']
        wire = hooks()['wire']
        for channel, suffix in (('job', 'j'), ('customer', 'c'), ('analog', 'a')):
            query = {'query': queries['q' + suffix], 'count': 6,
                     'fields': 'id,type,name,similarity,content,substance', 'excludeName': 'processor-run%'}
            query.update(queries['f' + suffix])
            code, raw = adapter.fetch('graph', '/api/nodes?' + urlencode(query, doseq=True))
            runner.require(code == 200, 'feedback_recall')
            rows = json.loads(raw)['result']
            values = []
            observation = {'ok': True, 'value': values, 'admission': {
                'returned': len(rows), 'admitted': 0, 'excludedForBytes': len(rows), 'maxBytes': 4096}}
            for row in rows:
                similarity = row.get('similarity', 0)
                if isinstance(similarity, float) and similarity.is_integer():
                    similarity = int(similarity)
                item = {'RootNodeID': 0, 'DirectSubjectID': 0, 'ID': row['id'], 'Type': row.get('type', ''),
                        'Name': row.get('name', ''), 'Similarity': similarity, 'Content': row.get('content', ''),
                        'Substance': row.get('substance') or '', 'Created': False, 'SelfProduced': False,
                        'Read': False, 'Sources': None}
                observation['value'] = values + [item]
                observation['admission'].update(admitted=len(values) + 1, excludedForBytes=len(rows) - len(values) - 1)
                if len(wire(observation).encode()) <= 4096:
                    values.append(item)
            observation['value'] = values
            observation['admission'].update(admitted=len(values), excludedForBytes=len(rows) - len(values))
            context[channel] = observation
        for key, field in (('jobNode', 'currentJob'), ('customerNode', 'currentCustomer')):
            if ref[key] is None:
                continue
            query = {'id': ref[key], 'fields': 'id,type,name,content,substance,rootNodeId'}
            code, raw = adapter.fetch('graph', '/api/nodes?' + urlencode(query))
            runner.require(code == 200, 'feedback_anchor')
            row = next((r for r in json.loads(raw)['result'] if r['id'] == ref[key]), None)
            context[field] = {'ok': False, 'error': {'code': 'node_not_found'}} if row is None else {
                'ok': True, 'value': {k: row.get(k, '') for k in ('id', 'type', 'name', 'content')}}
    return hooks('code_memory')['execute'](context)['value']['memory']


def qualify_sources(adapter, prepared):
    packet = content()
    seeds = {row['name']: row['body'] for row in packet['seeds']}
    variants = {row['key']: row['body'] for row in packet['probes']['variants']}
    raw_sources = {}
    for label, (args, _) in prepared.items():
        probe = next((row for row in packet['probes']['schedule'] if row['label'] == label), None)
        for term in args['jobRef']['glossary']['terms']:
            for scope in ('general', 'customer'):
                spec = term[scope]
                if spec is None:
                    continue
                expected = None if scope == 'customer' else seeds[term['term']]
                if probe is not None:
                    if label == 'S09' and term['term'] == 'Fachkenntnisse':
                        expected = None
                    elif term['term'] == 'Quereinsteiger' and label in ('S07', 'S08'):
                        expected = variants['career_A'] if scope == 'general' else None
                        if label == 'S07' and scope == 'customer':
                            expected = copy.deepcopy(variants['career_B'])
                            expected.update(scope='customer', customerNode=args['jobRef']['customerNode'])
                    elif scope == 'general' and probe['definition'] in variants:
                        variant = variants[probe['definition']]
                        if variant['term'] == term['term']:
                            expected = variant
                    runner.require(bool(spec['sources']) == (expected is not None), 'probe_source_presence')
                for pin in spec['sources']:
                    if pin['id'] not in raw_sources:
                        raw_sources[pin['id']] = adapter.node(pin['id'])
                    raw = raw_sources[pin['id']]
                    runner.require(hashlib.sha256(raw).hexdigest() == pin['sha256'], 'glossary_source_hash')
                    body = json.loads(raw)
                    if expected is not None:
                        runner.require(body == expected, 'glossary_reviewed_content')
                    runner.require(body.get('term') == term['term'] and body.get('aliases') == term['aliases']
                                   and body.get('scope') == scope and body.get('customerNode') ==
                                   (args['jobRef']['customerNode'] if scope == 'customer' else None),
                                   'glossary_source_scope')
    return raw_sources


def run(adapter, binding_packet):
    prepared, metadata = prepare(adapter, binding_packet)
    runner.require(adapter.evidence_sink is not None, 'private_evidence_sink_required')
    adapter.started = True
    for label in SYNTHETIC:
        adapter.messages[label] = []

    def emit(record):
        label = record['case']
        record['group'] = 'synthetic' if label in SYNTHETIC else 'glossary_real'
        record['artifactSourceRevision'] = adapter.config['artifactSourceRevision']
        record['adapterSha256'] = hashlib.sha256(Path(__file__).with_name('suitability_adapter.py').read_bytes()).hexdigest()
        record['glossaryRunnerSha256'] = hashlib.sha256(Path(__file__).read_bytes()).hexdigest()
        record['candidateSha256'] = hashlib.sha256((HERE / 'candidate.json').read_bytes()).hexdigest()
        record['reviewedContentSha256'] = hashlib.sha256((HERE / 'reviewed-content.json').read_bytes()).hexdigest()
        record['bindingPacketSha256'] = runner.digest(binding_packet)
        record['runtimeFlags'] = copy.deepcopy(adapter.config['observedFlags'])
        record['isolatedPublication'] = False
        if label in metadata:
            record['probe'] = copy.deepcopy(metadata[label])
        adapter.records.append(copy.deepcopy(record))

    def current_prod(label, repeat):
        return copy.deepcopy(prepared[label][1]) if label in SYNTHETIC else adapter.read_prod(label, repeat)

    return runner.run_prepared_campaign(adapter, prepared, adapter.qualification, emit, current_prod,
                                        capture=adapter.capture, schedule=SCHEDULE)
