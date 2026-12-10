import copy
import hashlib
import json
from pathlib import Path
import unittest


HERE = Path(__file__).resolve().parent


def blueprint():
    return json.loads((HERE / 'candidate.json').read_text())


def members():
    return {n['symbol']: n for n in blueprint()['nodes']}


def script(symbol):
    namespace = {}
    exec(compile(members()[symbol]['body'], symbol, 'exec'), namespace)
    return namespace


def execute(symbol, context):
    return script(symbol)['execute'](copy.deepcopy(context))['value']


def initial():
    empty = {'ok': True, 'value': []}
    return execute('code_memory', {'job': empty, 'customer': empty, 'analog': empty,
                                   'jobRef': {}, 'currentJob': None, 'currentCustomer': None})


def anchor_reply(node_id, entity, content):
    return {'ok': True, 'value': {'id': node_id, 'type': entity, 'content': content}}


def memory_context():
    empty = {'ok': True, 'value': []}
    return {'job': copy.deepcopy(empty), 'customer': copy.deepcopy(empty), 'analog': copy.deepcopy(empty),
            'jobRef': {'jobNode': 11, 'customerNode': 22, 'title': 'Same title', 'customer': 'Same name'},
            'currentJob': anchor_reply(11, 'job', '# Same title\n\nKunde: Same name (202)\nJob-ID: 101\n'),
            'currentCustomer': anchor_reply(22, 'customer', '# Same name\n\nKunde 202.\n')}


def fact_content(scope='job', job_id=101, customer_id=202, statement='A synthetic rule applies.'):
    text = statement + '\n\nPolarität: Anforderung\nGeltungsbereich: ' + scope
    text += '\nKategorie: skills\nHerkunft: extracted\nUnterstützung: 1'
    text += '\nKunde: Same name 808 (%d)' % customer_id
    if job_id is not None:
        text += '\nJob: Same title 909 (%d)' % job_id
    return text + '\n'


def finding(statement='Evidence supports the requirement.', refs=None, direction='positive', level='low'):
    return {'statement': statement, 'refs': refs or ['R1'], 'direction': direction, 'level': level}


def seek(state, findings, examined=None, case_refs=None):
    context = dict(state, caseRefs=case_refs or ['R1'], reply=json.dumps({
        'findings': findings, 'examined': ['R1'] if examined is None else examined}))
    return execute('code_merge', context)


def verdict(deciding=None):
    return {'verdict': 3, 'deciding': deciding or [], 'messages': [
        {'Message': 'Evidence supports the requirement.', 'Scope': 'Beneficial', 'Level': 'Low'},
        {'Message': 'Further details remain unverified.', 'Scope': 'Neutral', 'Level': 'Low'}]}


def bound(value, sources):
    if isinstance(value, dict):
        if set(value) == {'source', 'path'}:
            found = sources[value['source']]
            for key in value['path'].split('.') if value['path'] else []:
                found = found[key]
            return copy.deepcopy(found)
        return {key: bound(item, sources) for key, item in value.items()}
    if isinstance(value, list):
        return [bound(item, sources) for item in value]
    return value


def walk(replies, arguments=None, visit_limit=None, observations=None):
    b = blueprint()
    nodes = members()
    arguments = arguments or {'case': {}, 'caseRefs': ['R1'], 'exclude': [],
                              'jobRef': {'title': 'Synthetic job', 'customer': 'Synthetic customer'}}
    transport = {}
    current = b['entry']
    trace = []
    calls = 0
    while len(trace) < (visit_limit or b['maxVisits']):
        body = nodes[current]['body']
        sources = {'argument': arguments, 'transport': transport}
        inputs = bound(body.get('input', {}), sources)
        trace.append(current)
        if body['kind'] == 'return':
            return bound(body['output'], sources), trace, calls
        namespace = None
        if body['kind'] == 'code':
            edge = next(e for e in b['edges'] if e.get('role') == 'code' and e['to'] == current)
            namespace = script(edge['from'])
            value = namespace['execute'](inputs)['value']
        elif body['kind'] == 'action':
            value = observations(current, inputs) if callable(observations) else (observations or {}).get(current, {'ok': True, 'value': []})
        else:
            calls += 1
            if calls > b['maxJudgements']:
                return {'error': 'judgement_limit'}, trace, calls - 1
            value = {'reply': replies(current, transport)}
        sources['result'] = value
        next_transport = bound(body['exports'], sources)
        choices = [e for e in b['edges'] if not e.get('role') and e['from'] == current]
        named = namespace['traversal'](dict(inputs, result=value)) if namespace and 'traversal' in namespace else None
        selected = next(e for e in choices if e.get('name') == named) if named else next(e for e in choices if e.get('default'))
        current = selected['to']
        transport = next_transport
    sources = {'argument': arguments, 'transport': transport, 'exception': {'code': 'visit_limit'}}
    return bound(nodes[b['exception']]['body']['output'], sources), trace, calls


class GraphChecks(unittest.TestCase):
    def test_graph_uses_existing_blueprint_symbols_and_connected_steps(self):
        b = blueprint()
        nodes = members()
        self.assertIn(b['entry'], nodes)
        self.assertEqual(nodes[b['exception']]['body']['kind'], 'return')
        reached = {b['entry'], b['exception']}
        while True:
            next_reached = reached | {e['to'] for e in b['edges'] if not e.get('role') and e['from'] in reached}
            if next_reached == reached:
                break
            reached = next_reached
        self.assertEqual(reached, {k for k, n in nodes.items() if n['type'] == 'process-step'})
        pairs = set()
        for edge in b['edges']:
            self.assertIn(edge['from'], nodes)
            self.assertIn(edge['to'], nodes)
            pair = tuple(sorted((edge['from'], edge['to'])))
            self.assertNotEqual(pair[0], pair[1])
            self.assertNotIn(pair, pairs)
            pairs.add(pair)
        for node in nodes.values():
            if node['type'] == 'process-step-code':
                compile(node['body'], node['symbol'], 'exec')

    def test_all_four_judgements_author_exact_no_answer_recovery(self):
        judgements = [n['body'] for n in members().values() if isinstance(n['body'], dict) and n['body'].get('kind') == 'judgement']
        self.assertEqual({j['key'] for j in judgements}, {'criteria', 'early_verdict', 'seek_new', 'verdict'})
        for judgement in judgements:
            self.assertEqual(judgement['thinking'], 'xhigh')
            self.assertEqual(judgement['noAnswerRetry'], {'attempts': 1, 'thinking': 'medium'})
            self.assertNotIn('model', judgement)

    def test_positive_passes_beyond_three_then_valid_zero(self):
        state = initial()
        for number in range(5):
            state = seek(state, [finding('Distinct supported proposition %s.' % number)])
            self.assertEqual(state['rounds'][-1]['accepted'], 1)
            self.assertEqual(state['route'], 'again')
            self.assertIsNone(state['stop'])
        state = seek(state, [])
        self.assertEqual(state['round'], 6)
        self.assertEqual(state['stop'], 'nothing_new')
        self.assertTrue(state['rounds'][-1]['examinedCovers'])
        self.assertEqual(state['rounds'][-1]['accepted'], 0)

    def test_every_level_counts_as_new(self):
        for level in ['minimal', 'low', 'medium', 'high', 'critical']:
            with self.subTest(level=level):
                state = seek(initial(), [finding(level=level)])
                self.assertEqual(state['route'], 'again')
                self.assertEqual(state['rounds'][-1]['accepted'], 1)

    def test_same_statement_new_refs_merges_support_and_certifies_duplicate_only_zero(self):
        state = seek(initial(), [finding()], examined=['R1', 'P1'], case_refs=['R1', 'P1'])
        self.assertEqual(state['uncovered'], ['P1'])
        state = seek(state, [finding(refs=['P1'])], examined=['R1', 'P1'], case_refs=['R1', 'P1'])
        self.assertEqual(state['rounds'][-1]['proposed'], 1)
        self.assertEqual(state['rounds'][-1]['duplicates'], 1)
        self.assertEqual(state['rounds'][-1]['accepted'], 0)
        self.assertEqual(state['findings'][0]['refs'], ['R1', 'P1'])
        self.assertEqual(state['stop'], 'nothing_new')

    def test_same_statement_case_space_changes_are_duplicates(self):
        state = seek(initial(), [finding()])
        state = seek(state, [finding('  EVIDENCE supports   the requirement. ')])
        self.assertEqual(state['rounds'][-1]['duplicates'], 1)
        self.assertEqual(state['rounds'][-1]['accepted'], 0)
        self.assertEqual(len(state['findings']), 1)

    def test_same_statement_inconsistent_labels_refuse_entire_pass(self):
        for field, value in [('direction', 'negative'), ('level', 'high')]:
            with self.subTest(field=field):
                state = seek(initial(), [finding()])
                inconsistent = finding()
                inconsistent[field] = value
                before = copy.deepcopy(state['findings'])
                state = seek(state, [finding('A new proposition.'), inconsistent])
                self.assertEqual(state['findings'], before)
                self.assertEqual(state['stop'], 'contract_failure')
                self.assertTrue(state['rounds'][-1]['contractFailure'])
                self.assertEqual(state['rounds'][-1]['accepted'], 0)

    def test_exact_guard_normalizes_nfc_but_preserves_numbers_punctuation_negation(self):
        state = seek(initial(), [finding('Caf\u00e9 evidence supports 1 requirement.')])
        state = seek(state, [finding('Cafe\u0301 evidence supports 1 requirement.')])
        self.assertEqual(state['rounds'][-1]['duplicates'], 1)
        for statement in ['Caf\u00e9 evidence supports 2 requirements.',
                          'Caf\u00e9 evidence does not support 1 requirement.',
                          'Caf\u00e9 evidence supports 1 requirement!']:
            state = seek(state, [finding(statement)])
            self.assertEqual(state['rounds'][-1]['accepted'], 1)

    def test_contrary_evidence_on_same_refs_is_retained(self):
        state = seek(initial(), [finding()])
        state = seek(state, [finding('Contrary evidence conflicts with the earlier support.', direction='negative')])
        self.assertEqual(state['rounds'][-1]['accepted'], 1)
        self.assertEqual(len(state['findings']), 2)
        self.assertEqual(state['findings'][0]['direction'], 'positive')
        self.assertEqual(state['findings'][1]['direction'], 'negative')
        self.assertEqual(state['route'], 'again')

    def test_scope_comes_from_numeric_source_evidence_independently_of_recall_channel(self):
        for content, expected in [(fact_content(), 'job'),
                                  (fact_content('customer', None), 'customer'),
                                  (fact_content(job_id=102), 'analog'),
                                  (fact_content(customer_id=203), 'analog')]:
            for channel in ['job', 'customer', 'analog']:
                with self.subTest(expected=expected, channel=channel):
                    context = memory_context()
                    context[channel]['value'] = [{'ID': 301, 'Content': content}]
                    state = execute('code_memory', context)
                    self.assertEqual(state['memory'][0]['scope'], expected)
                    self.assertIn('Kunde: Same name 808', state['memory'][0]['text'])
                    self.assertIn('Geltungsbereich:', state['memory'][0]['text'])
                    self.assertIn('Applicability:', state['memory'][0]['text'])
                    self.assertEqual(state['memoryStatus']['nodes'], {'M1': 301})

    def test_scope_ambiguity_missing_metadata_and_customer_with_job_stay_analog(self):
        valid = fact_content()
        variants = [valid.replace('Geltungsbereich: job\n', ''),
                    valid + 'Geltungsbereich: customer\n',
                    valid + 'Kunde: Different (203)\n',
                    valid.replace('Job: Same title 909 (101)', 'Job: Same title 909 (not-id)'),
                    valid.replace('Kunde: Same name 808 (202)', 'Kunde: Same name 808 (0)'),
                    valid.replace('Geltungsbereich: job', 'Geltungsbereich: customer'),
                    valid.replace('Herkunft: extracted\n', ''),
                    'Rule without metadata.']
        for content in variants:
            with self.subTest(content=content):
                context = memory_context()
                context['job']['value'] = [{'ID': 301, 'Content': content}]
                state = execute('code_memory', context)
                self.assertEqual(state['memory'][0]['scope'], 'analog')
                self.assertEqual(state['memoryStatus']['unresolvedScope'], 1)

    def test_unavailable_malformed_or_wrong_anchor_cannot_establish_own_job(self):
        variants = [None, {'ok': False, 'error': {'code': 'node_not_found'}},
                    anchor_reply(12, 'job', 'Job-ID: 101\nKunde: Name (202)'),
                    anchor_reply(11, 'customer', 'Job-ID: 101\nKunde: Name (202)'),
                    anchor_reply(11, 'job', 'Job-ID: 101\nJob-ID:101\nKunde: Name (202)'),
                    anchor_reply(11, 'job', 'Job-ID: 101\nKunde: Name (202)\nKunde:Name (202)'),
                    anchor_reply(11, 'job', 'Job-ID: 11\nKunde: Name (202)')]
        for observation in variants:
            with self.subTest(observation=observation):
                context = memory_context()
                context['currentJob'] = observation
                context['job']['value'] = [{'ID': 301, 'Content': fact_content()}]
                self.assertEqual(execute('code_memory', context)['memory'][0]['scope'], 'analog')

    def test_absent_customer_anchor_allows_exact_globally_identifying_own_job(self):
        context = memory_context()
        context['jobRef']['customerNode'] = None
        context['currentCustomer'] = None
        context['job']['value'] = [{'ID': 301, 'Content': fact_content()}]
        state = execute('code_memory', context)
        self.assertEqual(state['memory'][0]['scope'], 'job')
        self.assertIsNone(state['memoryStatus']['sourceIdentity']['customer'])
        context['job']['value'] = [{'ID': 301, 'Content': fact_content('customer', None)}]
        self.assertEqual(execute('code_memory', context)['memory'][0]['scope'], 'analog')

    def test_conflicting_anchor_customer_ids_leave_both_identities_unresolved(self):
        context = memory_context()
        context['currentCustomer'] = anchor_reply(22, 'customer', 'Kunde 203.')
        context['job']['value'] = [{'ID': 301, 'Content': fact_content()}]
        state = execute('code_memory', context)
        self.assertTrue(state['memoryStatus']['sourceIdentity']['conflict'])
        self.assertIsNone(state['memoryStatus']['sourceIdentity']['job'])
        self.assertIsNone(state['memoryStatus']['sourceIdentity']['customer'])
        self.assertEqual(state['memory'][0]['scope'], 'analog')

    def test_duplicate_graph_id_is_retained_once_without_relabeling_by_channel(self):
        context = memory_context()
        for channel in ['job', 'customer', 'analog']:
            context[channel]['value'] = [{'ID': 301, 'Content': fact_content(job_id=102)}]
        state = execute('code_memory', context)
        self.assertEqual(len(state['memory']), 1)
        self.assertEqual(state['memory'][0]['scope'], 'analog')
        self.assertEqual(state['memoryStatus']['duplicates'], 2)

    def test_utf8_byte_bound_drops_whole_source_evidence_and_keeps_later_small_entry(self):
        context = memory_context()
        context['job']['value'] = [{'ID': 301, 'Content': fact_content(statement='\u00e9' * 5000)},
                                   {'ID': 302, 'Content': fact_content()}]
        state = execute('code_memory', context)
        self.assertEqual(state['memoryStatus']['droppedForBudget'], 1)
        self.assertEqual(state['memoryStatus']['nodes'], {'M1': 302})
        self.assertEqual(len(state['memory']), 1)
        self.assertIn('Job: Same title 909 (101)', state['memory'][0]['text'])
        self.assertIn('Applicability:', state['memory'][0]['text'])
        self.assertLessEqual(len(json.dumps(state['memory'], ensure_ascii=False).encode()), script('code_memory')['BUDGET'])

    def test_missing_anchor_ids_skip_read_actions_and_valid_ids_bind_exactly(self):
        for entity in ['job', 'customer']:
            for node_id in [None, 0, False, '11']:
                context = dict(memory_context(), obsJob={}, obsCustomer={}, obsAnalog={}, obsCurrentJob={})
                context['jobRef'][entity + 'Node'] = node_id
                gate = execute('code_source_' + entity, context)
                self.assertEqual(gate['route'], 'skip')
                self.assertIsNone(gate['sourceNode'])
            context['jobRef'][entity + 'Node'] = 11
            gate = execute('code_source_' + entity, context)
            self.assertEqual(gate['route'], 'read')
            self.assertEqual(gate['sourceNode'], 11)

    def test_incomplete_coverage_never_certifies_zero_or_accepts_positive_pass(self):
        for items in [[], [finding()]]:
            with self.subTest(items=items):
                state = initial()
                state['uncovered'] = ['R1']
                state = seek(state, items, examined=[])
                self.assertEqual(state['stop'], 'contract_failure')
                self.assertEqual(state['findings'], [])
                self.assertTrue(state['rounds'][-1]['contractFailure'])
                self.assertEqual(state['contractFailures'][-1]['reason'], 'examined omits uncovered refs')

    def test_unknown_examined_ref_cannot_certify_zero(self):
        state = seek(initial(), [], examined=['R1', 'R999'])
        self.assertEqual(state['stop'], 'contract_failure')

    def test_malformed_seek_is_not_zero_convergence(self):
        state = execute('code_merge', dict(initial(), caseRefs=['R1'], reply='not JSON'))
        self.assertEqual(state['stop'], 'contract_failure')
        self.assertTrue(state['rounds'][-1]['contractFailure'])

    def test_empty_uncovered_still_runs_seek(self):
        state = initial()
        self.assertEqual(state['uncovered'], [])
        state = seek(state, [finding()])
        self.assertEqual(state['route'], 'again')
        state = seek(state, [], examined=[])
        self.assertEqual(state['stop'], 'nothing_new')

    def test_convergence_and_verdict_both_required_for_completed(self):
        for stop, final, expected in [('nothing_new', verdict(), 'completed'),
                                      ('budget_exhausted', verdict(), 'incomplete'),
                                      ('contract_failure', verdict(), 'incomplete'),
                                      ('nothing_new', None, 'contract_failure')]:
            with self.subTest(stop=stop, final=final):
                state = dict(initial(), stop=stop, verdict=final)
                self.assertEqual(execute('code_assemble', state)['final']['status'], expected)
        handler = members()[blueprint()['exception']]['body']['output']['result']
        self.assertEqual(handler['status'], 'incomplete')
        self.assertEqual(handler['stop'], 'budget_exhausted')

    def test_graph_edges_reach_zero_and_assemble_completed(self):
        def replies(step, state):
            if step == 'criteria':
                return json.dumps({'findings': [finding()]})
            if step == 'seek_new':
                return json.dumps({'findings': [], 'examined': ['R1']})
            return json.dumps(verdict(['F1']))
        output, trace, calls = walk(replies)
        self.assertIn('merge', trace)
        self.assertEqual(trace[-1], 'done')
        self.assertEqual(calls, 4)
        self.assertEqual(output['result']['status'], 'completed')
        self.assertEqual(output['result']['rounds']['stop'], 'nothing_new')

    def test_visit_exhaustion_routes_handler_without_claiming_completed(self):
        def replies(step, state):
            if step == 'criteria':
                return json.dumps({'findings': [finding()]})
            return json.dumps(verdict(['F1']))
        output, trace, calls = walk(replies, visit_limit=9)
        self.assertEqual(len(trace), 9)
        self.assertNotIn('seek_new', trace)
        self.assertEqual(output['result']['status'], 'incomplete')
        self.assertEqual(output['result']['stop'], 'budget_exhausted')
        self.assertEqual(output['result']['exception']['code'], 'visit_limit')

    def test_graph_bindings_resolve_anchor_reads_then_continue_beyond_three_passes(self):
        context = memory_context()
        observed_reads = []

        def observations(step, inputs):
            if step == 'read_current_job':
                self.assertEqual(inputs, {'id': 11})
                observed_reads.append(step)
                return context['currentJob']
            if step == 'read_current_customer':
                self.assertEqual(inputs, {'id': 22})
                observed_reads.append(step)
                return context['currentCustomer']
            return {'ok': True, 'value': [{'ID': 301, 'Content': fact_content()}]}

        def replies(step, state):
            if step == 'criteria':
                self.assertEqual(state['memory'][0]['scope'], 'job')
                return json.dumps({'findings': []})
            if step == 'seek_new':
                items = [finding('New supported proposition %s.' % state['round'])] if state['round'] < 5 else []
                return json.dumps({'findings': items, 'examined': ['R1', 'M1']})
            return json.dumps(verdict())
        output, trace, calls = walk(replies, arguments={'case': {}, 'caseRefs': ['R1'], 'exclude': [],
                                                       'jobRef': context['jobRef']}, observations=observations)
        self.assertEqual(observed_reads, ['read_current_job', 'read_current_customer'])
        self.assertEqual(trace.count('seek_new'), 6)
        self.assertEqual(output['result']['rounds']['stop'], 'nothing_new')
        self.assertEqual(output['result']['status'], 'completed')
        self.assertEqual(output['result']['memoryStatus']['duplicates'], 2)

    def test_authored_budgets_reserve_setup_and_finalization_with_both_parse_retries(self):
        context = memory_context()
        tries = {'criteria': 0, 'verdict': 0}

        def replies(step, state):
            if step in tries:
                tries[step] += 1
                if tries[step] == 1:
                    return 'malformed reply'
            if step == 'criteria':
                return json.dumps({'findings': []})
            if step == 'seek_new':
                return json.dumps({'findings': [finding('Distinct supported point %s.' % state['round'])], 'examined': ['R1']})
            return json.dumps(verdict())
        output, trace, calls = walk(replies, arguments={'case': {}, 'caseRefs': ['R1'], 'exclude': [],
                                                       'jobRef': context['jobRef']}, observations={
            'read_current_job': context['currentJob'], 'read_current_customer': context['currentCustomer']})
        b = blueprint()
        budget = script('code_merge')
        self.assertEqual(budget['VISIT_BUDGET'], b['maxVisits'])
        self.assertEqual(budget['JUDGEMENT_BUDGET'], b['maxJudgements'])
        self.assertEqual(tries, {'criteria': 2, 'verdict': 2})
        self.assertEqual(trace[-1], 'done')
        self.assertIn('read_current_job', trace)
        self.assertIn('read_current_customer', trace)
        self.assertGreater(trace.count('seek_new'), 3)
        self.assertEqual(len(trace), b['maxVisits'])
        self.assertLessEqual(2 * calls, b['maxJudgements'])
        self.assertEqual(output['result']['rounds']['stop'], 'budget_exhausted')
        self.assertEqual(output['result']['status'], 'incomplete')
        self.assertIsNotNone(output['result']['verdict'])
        self.assertEqual(output['result']['rounds']['log'][-1]['accepted'], 1)

    def test_differently_worded_paraphrase_can_pass_exact_guard_semantics_remain_prompt_owned(self):
        state = seek(initial(), [finding('The applicant meets the requirement.')])
        state = seek(state, [finding('The requirement is met by the applicant.')])
        self.assertEqual(state['rounds'][-1]['accepted'], 1)
        self.assertEqual(len(state['findings']), 2)

    def test_informative_deciding_refused_by_both_verdict_parsers(self):
        state = initial()
        state['findings'] = [dict(finding(direction='informative'), id='F1')]
        state['reply'] = json.dumps(verdict(['F1']))
        for symbol, field in [('code_parse_early', 'earlyVerdict'), ('code_parse_verdict', 'verdict')]:
            parsed = execute(symbol, state)
            self.assertIsNone(parsed[field])
            self.assertTrue(parsed['contractFailures'])

    def test_criteria_and_verdict_keep_separate_malformed_reply_retries(self):
        state = dict(initial(), caseRefs=['R1'], reply='invalid')
        parsed = execute('code_parse_criteria', state)
        self.assertEqual(parsed['route'], 'retry')
        self.assertEqual(parsed['tries']['crit'], 1)
        parsed.update(caseRefs=['R1'], reply='invalid')
        self.assertEqual(execute('code_parse_criteria', parsed)['route'], 'fail')
        parsed = execute('code_parse_verdict', state)
        self.assertEqual(parsed['route'], 'retry')
        parsed['reply'] = 'invalid'
        self.assertEqual(execute('code_parse_verdict', parsed)['route'], 'finish')

    def test_frozen_baseline_hashes_retained(self):
        receipt = json.loads((HERE / 'baseline-hashes.json').read_text())
        self.assertEqual(receipt['process']['sha256'], '6f787294e1f6dad50576d06f509bb06bf364d05e3d02fc6593cccd7576e8e77e')
        self.assertEqual(len(receipt['members']), 33)
        for row in receipt['members']:
            if row['symbol'] in ['recall', 'code_prepare', 'code_retry_criteria', 'code_next_round', 'code_retry_verdict']:
                node = members()[row['symbol']]
                if isinstance(node['body'], str):
                    self.assertEqual(hashlib.sha256(node['body'].encode()).hexdigest(), row['sha256'])


if __name__ == '__main__':
    unittest.main()
