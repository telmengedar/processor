import copy
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import unittest
from unittest.mock import patch

import suitability_adapter as adapter
import suitability_glossary as glossary
import suitability_runner as runner
import test_suitability_adapter as fixtures


ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location('glossary_graph_fixture', ROOT / 'artifacts/experiments/suitability-glossary/test_graph.py')
graph = importlib.util.module_from_spec(spec)
spec.loader.exec_module(graph)


def fixture():
    host = fixtures.Host()
    host.config['packetNodes'][0]['id'] = 1220
    original_http = host.http
    sources = {}
    def http(method, url, token, body=None):
        if method == 'GET' and url.endswith('/api/nodes/1220/content'):
            return 200, fixtures.wire(host.packet)
        for nid, raw in sources.items():
            if method == 'GET' and url.endswith('/api/nodes/%s/content' % nid):
                return 200, raw
        return original_http(method, url, token, body)
    host.http = http
    packet = glossary.content()
    seeds = {row['name']: row['body'] for row in packet['seeds']}
    variants = {row['key']: row['body'] for row in packet['probes']['variants']}
    plans = {}
    for number, label in enumerate(glossary.SYNTHETIC + glossary.REAL):
        plan = graph.fixture(customer=True)[0]['jobRef']['glossary']
        for index, term in enumerate(plan['terms']):
            term['relevantRefs'] = []
            general = seeds[term['term']]
            customer = None
            probe = next((p for p in packet['probes']['schedule'] if p['label'] == label), None)
            if probe is not None and probe['definition'] in variants and variants[probe['definition']]['term'] == term['term']:
                general = variants[probe['definition']]
            if label in ('S07', 'S08') and term['term'] == 'Quereinsteiger':
                general = variants['career_A']
                if label == 'S07':
                    customer = dict(variants['career_B'], scope='customer', customerNode=22)
            if label == 'S09' and term['term'] == 'Fachkenntnisse': general = None
            for scope, body in (('general', general), ('customer', customer)):
                spec = term[scope]
                spec['sources'] = []
                spec['absenceQualified'] = body is None
                if body is not None:
                    nid = 10000 + number * 16 + index * 2 + (scope == 'customer')
                    raw = runner.compact(body).encode()
                    sources[nid] = raw
                    spec['sources'] = [{'id': nid, 'sha256': hashlib.sha256(raw).hexdigest()}]
        if label in glossary.REAL:
            plan['customer']['node'] = host.packet['cases'][label]['arguments']['jobRef']['customerNode']
        plans[label] = plan
    return host, {'schemaVersion': 1, 'plans': plans}, sources


class GlossaryRouteTests(unittest.TestCase):
    def make(self):
        host, packet, sources = fixture()
        manifest_patch = patch.object(runner, 'MANIFEST_SHA256', hashlib.sha256(host.manifest).hexdigest())
        manifest_patch.start()
        self.addCleanup(manifest_patch.stop)
        value = host.make()
        value.evidence_sink = lambda evidence: None
        value.prepare()
        return host, packet, sources, value

    def test_existing_packet_fourteen_route_only_five_owner_fresh_checks_and_frozen_pairs(self):
        host, packet, _, value = self.make()
        original = copy.deepcopy(value.prepared)
        records = glossary.run(value, packet)
        self.assertEqual(len(host.posts), 14)
        self.assertEqual([r['case'] for r in records], list(glossary.SYNTHETIC + glossary.REAL))
        self.assertEqual([r['label'] for r in host.controls], list(glossary.REAL))
        self.assertEqual(value.prepared, original)
        self.assertEqual(len(value.evidence), 14)
        self.assertEqual(records[0]['probe']['requiredRefs'], ['R1', 'R2', 'P1'])
        self.assertEqual(records[0]['probe']['refMap'], {'R0': 'R1', 'R1': 'R2', 'P0': 'P1'})
        with self.assertRaisesRegex(runner.GateError, 'campaign_state'):
            glossary.run(value, packet)
        self.assertEqual(len(host.posts), 14)

    def test_full_reviewed_definitions_fit_all_fourteen_offline_cases_and_restore_exactly(self):
        _, packet, sources, value = self.make()
        prepared, _ = glossary.prepare(value, packet)
        for label, (args, _) in prepared.items():
            with self.subTest(label=label):
                def observe(step, inputs):
                    if step != 'glossary_recall':
                        return {'ok': True, 'value': []}
                    term = next(t for t in args['jobRef']['glossary']['terms'] if t['term'] == inputs['filter']['name'])
                    scope = 'general' if inputs['filter']['linkedto'] == term['general']['collection'] else 'customer'
                    rows = [{'ID': pin['id'], 'Type': 'definition', 'Name': term['term'],
                             'RootNodeID': 1, 'Content': sources[pin['id']].decode()}
                            for pin in term[scope]['sources']]
                    return {'ok': True, 'value': rows, 'admission': {'returned': len(rows),
                            'admitted': len(rows), 'excludedForBytes': 0, 'maxBytes': 2048}}
                def answer(step, transport):
                    if step == 'seek_new':
                        return runner.compact({'findings': [], 'examined': args['caseRefs']})
                    return graph.replies(step, transport)
                result, trace, calls = graph.base.walk(answer, args, observations=observe)
                self.assertEqual(result['result']['status'], 'completed')
                self.assertEqual(calls, 4)
                self.assertEqual(trace.count('glossary_recall'), 16)
                retained = adapter.report_result(result['result'], lambda text: text)['memoryStatus']['glossary']
                self.assertEqual(len(retained['lookups']), 16)
                for row in retained['lookups']:
                    for source in row['observation']['value']:
                        self.assertEqual(source['Content'].encode(), sources[source['ID']])
                self.assertNotIn('lookupCount', json.dumps(retained['entries']))

    def test_cli_glossary_binding_node_uses_existing_read_route_and_count_only_output(self):
        host, packet, _, _ = self.make()
        host.now = __import__('time').time()
        raw_packet = runner.compact(packet).encode()
        original_http = host.http
        def http(method, url, token, body=None):
            if method == 'GET' and url.endswith('/api/nodes/20000/content'):
                return 200, raw_packet
            return original_http(method, url, token, body)
        out, evidence = io.StringIO(), []
        def private_input(deadline=None):
            if deadline is None:
                return fixtures.wire(host.config)
            request = json.loads(out.getvalue().splitlines()[-1])
            return fixtures.wire({**request, 'contentSha256': host.control(request, deadline)})
        with patch.object(adapter, 'HTTP', return_value=http), patch.object(adapter, 'read_line', side_effect=private_input), patch('sys.stdout', out):
            code = adapter.main(['--glossary-bindings-node', '20000', '--glossary-bindings-sha256',
                                 hashlib.sha256(raw_packet).hexdigest()], evidence_sink=evidence.append)
        self.assertEqual(code, 0)
        self.assertEqual(len(host.posts), 14)
        self.assertEqual(len(evidence), 14)
        lines = [json.loads(row) for row in out.getvalue().splitlines()]
        self.assertEqual(len(lines), 6)
        self.assertEqual(lines[-1]['recorded'], 14)
        self.assertEqual(set(lines[-1]), {'recorded', 'completed', 'incomplete', 'isolatedPublication'})
        for forbidden in ('lastscreenedat', 'Content', 'definition', 'private comparison', 'synthetic-read'):
            self.assertNotIn(forbidden, out.getvalue())

    def test_explicit_synthetic_phase_prepares_only_nine_and_never_reads_prod_or_falls_through(self):
        host, packet, _, value = self.make()
        original = copy.deepcopy(value.prepared)
        selected, metadata = glossary.prepare(value, packet, synthetic_only=True)
        self.assertEqual(list(selected), list(glossary.SYNTHETIC))
        self.assertEqual(len(metadata), 9)
        records = glossary.run(value, packet, synthetic_only=True)
        self.assertEqual(len(host.posts), 9)
        self.assertEqual([r['case'] for r in records], list(glossary.SYNTHETIC))
        self.assertEqual(host.controls, [])
        self.assertEqual(value.prepared, original)
        self.assertEqual(len(value.evidence), 9)
        for left, right in ((0, 1), (2, 3), (4, 5), (6, 7)):
            a = copy.deepcopy(host.posts[left]['arguments'])
            b = copy.deepcopy(host.posts[right]['arguments'])
            a['jobRef'].pop('glossary'); b['jobRef'].pop('glossary')
            self.assertEqual(a, b)
        with self.assertRaisesRegex(runner.GateError, 'campaign_state'):
            glossary.run(value, packet)
        self.assertEqual(len(host.posts), 9)

    def test_cli_synthetic_phase_has_nine_posts_no_controls_and_requires_bindings(self):
        host, packet, _, _ = self.make()
        original_http = host.http
        raw_packet = runner.compact(packet).encode()
        def http(method, url, token, body=None):
            if method == 'GET' and url.endswith('/api/nodes/20000/content'):
                return 200, raw_packet
            return original_http(method, url, token, body)
        out, evidence = io.StringIO(), []
        with patch.object(adapter, 'HTTP', return_value=http), patch.object(adapter, 'read_line', return_value=fixtures.wire(host.config)), patch('sys.stdout', out):
            code = adapter.main(['--glossary-synthetic-only', '--glossary-bindings-node', '20000',
                                 '--glossary-bindings-sha256', hashlib.sha256(raw_packet).hexdigest()],
                                evidence_sink=evidence.append)
        self.assertEqual(code, 0)
        self.assertEqual(len(host.posts), 9)
        self.assertEqual(host.controls, [])
        self.assertEqual(len(evidence), 9)
        self.assertEqual(len(out.getvalue().splitlines()), 1)
        self.assertEqual(json.loads(out.getvalue())['recorded'], 9)
        for forbidden in ('lastscreenedat', 'Content', 'definition', 'private comparison', 'synthetic-read'):
            self.assertNotIn(forbidden, out.getvalue())
        with patch.object(adapter, 'HTTP') as transport, patch.object(adapter, 'read_line', return_value=fixtures.wire(host.config)), patch('sys.stdout', io.StringIO()):
            self.assertEqual(adapter.main(['--glossary-synthetic-only'], evidence_sink=evidence.append), 1)
        transport.assert_not_called()

    def test_wrong_content_missing_pins_scope_and_pair_customer_conflicts_stop_before_post(self):
        for mode in ('hash', 'meaning', 'scope', 'customer', 'missing', 'schedule'):
            with self.subTest(mode=mode):
                host, packet, sources, value = self.make()
                first = packet['plans']['S01']['terms'][0]['general']['sources'][0]
                if mode == 'hash': sources[first['id']] += b' '
                if mode in ('meaning', 'scope'):
                    body = json.loads(sources[first['id']])
                    body['definition' if mode == 'meaning' else 'scope'] = 'unreviewed'
                    sources[first['id']] = runner.compact(body).encode()
                    first['sha256'] = hashlib.sha256(sources[first['id']]).hexdigest()
                if mode == 'customer': packet['plans']['S02']['customer']['node'] = 23
                if mode == 'missing': packet['plans']['S01']['terms'][0]['general']['sources'] = []
                if mode == 'schedule': packet['plans'].pop('S09')
                with self.assertRaises((runner.GateError, ValueError)):
                    glossary.run(value, packet)
                self.assertEqual(host.posts, [])

    def test_ledger_retains_exact_raw_sources_and_admissions_privately_but_drops_unreviewed_keys(self):
        args, _, observe = graph.fixture(customer=False)
        result, _, _ = graph.base.walk(graph.replies, args, observations=observe)
        raw = result['result']
        g = raw['memoryStatus']['glossary']
        g['secretExtra'] = 'unreviewed-marker'
        expected = copy.deepcopy(g)
        glossary.hooks()['unpack'](expected)
        captured = adapter.report_result(raw, lambda text: text)
        actual = captured['memoryStatus']['glossary']
        self.assertEqual(actual['lookups'][0]['observation']['admission'], expected['lookups'][0]['observation']['admission'])
        self.assertEqual(actual['lookups'][0]['observation']['value'][0]['Content'], expected['lookups'][0]['observation']['value'][0]['Content'])
        self.assertEqual(actual['contextSha256'], g['contextSha256'])
        self.assertNotIn('unreviewed-marker', runner.compact(captured))
        public = adapter.public_status([{'case': 'private-case', 'lastscreenedat': 'private-date', 'converged': True}])
        self.assertEqual(set(public), {'recorded', 'completed', 'incomplete', 'isolatedPublication'})
        self.assertNotIn('private-', runner.compact(public))

    def test_qualified_sources_are_not_silently_redacted_or_rehashed(self):
        args, _, observe = graph.fixture(customer=False)
        result, _, _ = graph.base.walk(graph.replies, args, observations=observe)
        with self.assertRaisesRegex(runner.GateError, 'glossary_private_source_redaction'):
            adapter.report_result(result['result'], lambda text: text.replace('Synthetic', '[redacted]'))


if __name__ == '__main__':
    unittest.main()
