import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('partition', Path(__file__).with_name('go-partition.py'))
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


class PartitionChecks(unittest.TestCase):
    def test_inventory_selection_future_entries(self):
        entries = {'p/internal/process': sorted(m.MATRICES | m.CAPACITY | {'TestFuture', 'FuzzFuture', 'Example_future'}), 'empty': []}
        shards = m.partition(entries, 'p/internal/process')
        self.assertEqual(len(shards['go-protocol']), 2)
        self.assertEqual(shards['go-capacity'], {('p/internal/process', n) for n in m.CAPACITY})
        groups = list(shards.values())
        self.assertEqual(set.union(*groups), {(p,n) for p,names in entries.items() for n in names})
        self.assertEqual(sum(map(len, groups)), len(set.union(*groups)))
        self.assertEqual({n for _, n in shards['go-rest']}, {'TestFuture', 'FuzzFuture', 'Example_future'})
        with patch.object(m.subprocess, 'check_output', side_effect=['p/internal/process\n', 'TestFuture\nok\tp/internal/process\n']):
            with self.assertRaises(ValueError):
                m.inventory()
        for names in [['TestA', 'TestB'], ['Example_x'], []]:
            import re
            pattern = m.selector(names)
            self.assertTrue(all(re.fullmatch(pattern, n) for n in names))
            self.assertFalse(re.fullmatch(pattern, 'TestAB'))

    def test_required_capacity_parent_and_three_workers(self):
        parents = sorted(m.MATRICES | m.CAPACITY)
        with patch.object(m.subprocess, 'check_output', side_effect=['p/internal/process\n', '\n'.join(sorted(m.MATRICES)) + '\nok\tp/internal/process\n']):
            with self.assertRaises(ValueError):
                m.inventory()
        with tempfile.TemporaryDirectory() as d:
            p = Path(d)
            (p/'go.mod').write_text('module fixture\n\ngo 1.27\n')
            (p/'internal/process').mkdir(parents=True)
            (p/'internal/process/fixture_test.go').write_text('package process\nimport "testing"\n' + ''.join('func '+n+'(t *testing.T){ t.Run("whole",func(t *testing.T){}) }\n' for n in parents + ['TestFuture']))
            script = Path(__file__).with_name('go-partition.py').resolve()
            digests, reached = [], []
            for worker in ('go-protocol', 'go-capacity', 'go-rest'):
                output = p/(worker+'.output')
                env = dict(os.environ, RUNNER_TEMP=d, GITHUB_STEP_SUMMARY=str(p/'summary'), GITHUB_OUTPUT=str(output))
                run = subprocess.run(['python3',str(script),worker], cwd=d, env=env, text=True, capture_output=True)
                self.assertEqual(run.returncode, 0, run.stderr)
                digests.append(output.read_text().strip().split('=')[1])
                events = [json.loads(line) for line in (p/'go-test.log').read_text().splitlines()]
                reached.extend(e['Test'] for e in events if e['Action']=='run' and e.get('Test') and '/' not in e['Test'])
                self.assertTrue(any(e.get('Test','').endswith('/whole') for e in events))
            self.assertEqual(len(set(digests)),1)
            self.assertCountEqual(reached, parents + ['TestFuture'])
            m.aggregate(['success'] * 3 + digests)

    def test_narrowed_selector_rejected(self):
        with self.assertRaises(ValueError):
            m.execute(["-run", "^(TestA)/one$", "./internal/process"], ["p"], {("p", "TestA")}, io.StringIO())

    def test_aggregate(self):
        digest = 'a' * 64
        m.aggregate(['success'] * 3 + [digest] * 3)
        for result in ('failure', 'cancelled', 'skipped', '', 'Success'):
            for i in range(3):
                args = ['success'] * 3 + [digest] * 3
                args[i] = result
                with self.assertRaises(ValueError):
                    m.aggregate(args)
        for other in ('', 'b' * 64, 'x' * 64, 'a' * 63):
            for i in range(3, 6):
                args = ['success'] * 3 + [digest] * 3
                args[i] = other
                with self.assertRaises(ValueError):
                    m.aggregate(args)
        for args in ([], ['success', 'success', digest, digest]):
            with self.assertRaises(ValueError):
                m.aggregate(args)

    def test_coverage(self):
        def event(action, name='', **fields):
            return dict(Package='p', Action=action, Test=name, **fields)
        good = [event('run', 'TestA'), event('run', 'TestA/child'), event('pass', 'TestA/child'), event('pass', 'TestA'), event('pass')]
        for events in [[], good[:-1], [event('pass')], good[:2] + good[3:], [event('run', 'TestOther')], [event('fail')], [event('skip')], [event('run', 'TestA/only'), event('pass','TestA/only'),event('pass')], [event('run','TestA'),event('pass','TestA',Elapsed=10**400)]]:
            with self.assertRaises(ValueError):
                a = m.Audit(['p'], {('p', 'TestA')})
                for e in events:
                    a.event(e)
                a.finish()
        a = m.Audit(['p'], {('p','TestA')})
        for e in good:
            a.event(e)
        a.finish()
        a = m.Audit(['p'], set()); a.event(event('skip')); a.finish()

    def test_producer_exit_and_malformed(self):
        with tempfile.TemporaryDirectory() as d:
            fake = Path(d) / 'go'
            fake.write_text('#!/bin/sh\necho broken\nexit 23\n'); fake.chmod(0o755)
            with patch.dict(os.environ, PATH=d + ':' + os.environ['PATH']), patch('sys.stdout', new=io.StringIO()):
                with self.assertRaises(SystemExit) as exc:
                    m.execute(['p'], ['p'], set(), io.StringIO())
                self.assertEqual(exc.exception.code, 23)
                fake.write_text('#!/bin/sh\nprintf \'{"Package":"p","Action":"pass"}\\n{"Action":\'\n')
                with self.assertRaises(ValueError):
                    m.execute(['p'], ['p'], set(), io.StringIO())

    def test_real_go_fuzz_example_future_and_empty(self):
        with tempfile.TemporaryDirectory() as d:
            p = Path(d)
            (p/'go.mod').write_text('module fixture\n\ngo 1.27\n')
            (p/'fixture_test.go').write_text('''package fixture
import("testing";"fmt")
func TestFuture(t *testing.T) {}
func FuzzFuture(f *testing.F) { f.Add("seed"); f.Fuzz(func(t *testing.T,s string){}) }
func Example_future(){fmt.Println("ok")
// Output: ok
}
func BenchmarkIgnored(b *testing.B){}
''')
            (p/'empty').mkdir(); (p/'empty/empty.go').write_text('package empty\n')
            listed = subprocess.check_output(['go','test','-list','.','.'], cwd=d, text=True)
            self.assertTrue(all(x in listed for x in ('TestFuture','FuzzFuture','Example_future')))
            output = subprocess.check_output(['go','test','-json','-count=1','-run',m.selector({'TestFuture','FuzzFuture','Example_future'}),'./...'],cwd=d,text=True)
            a = m.Audit(['fixture','fixture/empty'], {('fixture',n) for n in ('TestFuture','FuzzFuture','Example_future')})
            for line in output.splitlines():
                a.event(json.loads(line))
            a.finish()
            self.assertIn(('fixture','FuzzFuture/seed#0'),a.done)


if __name__ == '__main__':
    unittest.main()
