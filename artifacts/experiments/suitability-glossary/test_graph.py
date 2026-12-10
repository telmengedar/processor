import copy
import hashlib
import importlib.util
import json
from pathlib import Path
import unittest

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('refinement_fixture', HERE.parent / 'suitability-refinement/test_graph.py')
base = importlib.util.module_from_spec(spec)
spec.loader.exec_module(base)
base.blueprint = lambda: json.loads((HERE / 'candidate.json').read_text())


def fixture(customer=True, absent=False):
    terms = base.script('code_glossary')['TERMS']
    observations = {}
    rows = []
    for i, term in enumerate(terms):
        aliases = base.script('code_glossary')['ALIASES'][term]
        item = {'term': term, 'aliases': aliases, 'relevantRefs': ['R1'] if i == 0 else []}
        for scope in ('general', 'customer'):
            if scope == 'customer' and not customer:
                item[scope] = None
                continue
            content = json.dumps({'term': term, 'aliases': aliases, 'scope': scope,
                                  'customerNode': 22 if scope == 'customer' else None,
                                  'definition': 'Synthetic controlled meaning.',
                                  'recognition': 'Recognise from R1 and P1 evidence.'}, ensure_ascii=False)
            nid = 100 + i * 2 + (scope == 'customer')
            value = [] if absent else [{'ID': nid, 'Type': 'definition', 'Name': term,
                                        'RootNodeID': 1, 'Content': content}]
            observations[(term, scope)] = {'ok': True, 'value': value, 'admission': {
                'returned': len(value), 'admitted': len(value), 'excludedForBytes': 0, 'maxBytes': 2048}}
            item[scope] = {'collection': 90 if scope == 'general' else 91, 'sources': [] if absent else [
                {'id': nid, 'sha256': hashlib.sha256(content.encode()).hexdigest()}],
                'absenceQualified': absent, 'receipt': 'synthetic owner-qualified scope'}
        rows.append(item)
    plan = {'customer': {'node': 22 if customer else None, 'qualified': True,
                         'receipt': 'synthetic owner-qualified binding'}, 'terms': rows}
    args = {'case': {'job': {}, 'applicant': {}}, 'caseRefs': ['R1', 'P1'], 'exclude': [],
            'jobRef': {'title': 'Synthetic', 'customer': 'Synthetic', 'customerNode': 22 if customer else None,
                       'jobNode': None, 'glossary': plan}}

    def observe(step, inputs):
        if step == 'glossary_recall':
            assert set(inputs['filter']) == {'type', 'name', 'linkedto'}
            scope = 'general' if inputs['filter']['linkedto'] == 90 else 'customer'
            return copy.deepcopy(observations[(inputs['filter']['name'], scope)])
        return {'ok': True, 'value': []}
    return args, observations, observe


def replies(step, transport):
    if step == 'criteria':
        return json.dumps({'findings': [base.finding()]})
    if step == 'seek_new':
        return json.dumps({'findings': [], 'examined': ['R1', 'P1']})
    return json.dumps(base.verdict(['F1']))


class GlossaryChecks(unittest.TestCase):
    def test_authored_guard_has_no_rendered_context_byte_policy(self):
        source = base.members()['code_glossary']['body']
        self.assertNotIn('32768', source)
        self.assertNotIn('98304', source)
        for step in ('guard_criteria', 'guard_early_verdict', 'guard_seek_new', 'guard_verdict'):
            self.assertNotIn('case', base.members()[step]['body']['input'])
            self.assertNotIn('prompt', base.members()[step]['body']['input'])
            self.assertNotIn('contextKeys', base.members()[step]['body']['input'])


    def test_no_http_port_is_used_as_graph_identity(self):
        self.assertNotIn('8094', json.dumps(base.blueprint()))
        args, _, observe = fixture()
        _, trace, calls = base.walk(replies, args, observations=observe)
        self.assertEqual(trace.count('glossary_recall'), 16)
        self.assertEqual(calls, 4)

    def test_synthetic_memory_is_empty_and_real_memory_projection_is_preserved(self):
        context = base.memory_context()
        context['analog']['value'] = [{'ID': 88, 'Content': base.fact_content()}]
        real = base.execute('code_memory', context)
        self.assertEqual(len(real['memory']), 1)
        context['jobRef']['glossarySynthetic'] = True
        synthetic = base.execute('code_memory', context)
        self.assertEqual(synthetic['memory'], [])


    def test_complete_recall_precedes_all_judgements_and_customer_wins(self):
        args, _, observe = fixture()
        seen = []
        def answer(step, transport):
            g = transport['memoryStatus']['glossary']
            self.assertEqual(g['lookupCount'], 16)
            self.assertEqual(g['status'], 'ready')
            self.assertEqual(len(transport['memoryStatus']['glossary']['entries']), 8)
            self.assertTrue(all(e['scope'] == 'customer' for e in transport['memoryStatus']['glossary']['entries']))
            seen.append(step)
            return replies(step, transport)
        result, trace, calls = base.walk(answer, args, observations=observe)
        self.assertEqual(result['result']['status'], 'completed')
        self.assertEqual(calls, 4)
        self.assertEqual(seen, ['criteria', 'early_verdict', 'seek_new', 'verdict'])
        self.assertEqual(trace.count('glossary_recall'), 16)
        self.assertLess(max(i for i, step in enumerate(trace) if step == 'glossary_recall'), trace.index('criteria'))

    def test_general_only_and_owner_qualified_not_found_are_positive_controls(self):
        for absent in (False, True):
            args, _, observe = fixture(customer=False, absent=absent)
            result, trace, calls = base.walk(replies, args, observations=observe)
            self.assertEqual(calls, 4)
            self.assertEqual(trace.count('glossary_recall'), 8)
            entries = result['result']['memoryStatus']['glossary']['entries']
            self.assertTrue(all(e['status'] == ('not_found' if absent else 'selected') for e in entries))
            if absent:
                self.assertTrue(all('fallback' in e for e in entries))

    def test_error_byte_loss_saturation_malformed_hash_scope_and_omission_stop_before_judgement(self):
        def changed_content(obs, change):
            body = json.loads(obs['value'][0]['Content'])
            change(body)
            obs['value'][0]['Content'] = json.dumps(body)
        mutations = {
            'error': lambda obs: obs.update(ok=False, error={'code': 'unauthorized'}),
            'truncated': lambda obs: obs['admission'].update(excludedForBytes=1),
            'saturated': lambda obs: obs['admission'].update(returned=6),
            'malformed': lambda obs: obs['value'][0].update(Content='not JSON'),
            'hash': lambda obs: obs['value'][0].update(Content=obs['value'][0]['Content'] + ' '),
            'scope': lambda obs: changed_content(obs, lambda b: b.update(scope='customer')),
            'omitted_present': lambda obs: obs.update(value=[], admission={'returned': 0, 'admitted': 0, 'excludedForBytes': 0, 'maxBytes': 2048}),
        }
        for name, mutate in mutations.items():
            with self.subTest(name=name):
                args, obs, observe = fixture()
                first = next(iter(obs.values()))
                mutate(first)
                if name in ('malformed', 'scope'):
                    args['jobRef']['glossary']['terms'][0]['general']['sources'][0]['sha256'] = hashlib.sha256(first['value'][0]['Content'].encode()).hexdigest()
                result, trace, calls = base.walk(replies, args, observations=observe)
                self.assertEqual(trace[-1], 'glossary_failed')
                self.assertEqual(result['result']['status'], 'incomplete')
                self.assertEqual(calls, 0)

    def test_unqualified_absence_customer_alias_conflict_and_missing_plan_fail_closed(self):
        for mode in ('absence', 'customer', 'aliases', 'plan'):
            with self.subTest(mode=mode):
                args, _, observe = fixture(absent=mode == 'absence')
                plan = args['jobRef']['glossary']
                if mode == 'absence': plan['terms'][0]['general']['absenceQualified'] = False
                if mode == 'customer': plan['customer']['qualified'] = False
                if mode == 'aliases': plan['terms'][1]['aliases'] = [plan['terms'][0]['term']]
                if mode == 'plan': del args['jobRef']['glossary']
                result, _, calls = base.walk(replies, args, observations=observe)
                self.assertEqual(result['result']['status'], 'incomplete')
                self.assertEqual(calls, 0)

    def test_guard_detects_bypass_context_loss_and_source_mutation(self):
        args, _, observe = fixture(customer=False)
        ready = None
        def answer(step, transport):
            nonlocal ready
            if ready is None: ready = copy.deepcopy(transport)
            return replies(step, transport)
        base.walk(answer, args, observations=observe)
        self.assertIsNotNone(ready)
        guard = base.members()['guard_criteria']['body']['input']
        for mode in ('bypass', 'entries', 'content'):
            with self.subTest(mode=mode):
                context = base.bound(guard, {'transport': copy.deepcopy(ready), 'argument': args})
                if mode == 'bypass': context['memoryStatus'].pop('glossary')
                if mode == 'entries': context['memoryStatus']['glossary']['entries'].pop()
                if mode == 'content': context['memoryStatus']['glossary']['lookupsZlib'] = 'invalid'
                result = base.execute('code_glossary', context)
                self.assertEqual(result['route'], 'fail')

    def test_retry_paths_keep_required_glossary_and_final_budget_reserve(self):
        args, _, observe = fixture(customer=False)
        visits = {}
        def answer(step, transport):
            visits[step] = visits.get(step, 0) + 1
            self.assertEqual(len(transport['memoryStatus']['glossary']['entries']), 8)
            if step in ('criteria', 'verdict') and visits[step] == 1: return '{}'
            if step == 'seek_new' and visits[step] <= 4:
                return json.dumps({'findings': [base.finding('New claim %d' % visits[step])], 'examined': ['R1', 'P1']})
            return replies(step, transport)
        result, trace, _ = base.walk(answer, args, observations=observe)
        self.assertEqual(result['result']['status'], 'completed')
        self.assertEqual(trace.count('guard_criteria'), 2)
        self.assertEqual(trace.count('guard_verdict'), 2)
        self.assertEqual(result['result']['rounds']['count'], 5)
        self.assertLess(len(trace), base.blueprint()['maxVisits'])


if __name__ == '__main__':
    unittest.main()
