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
        entries = {'p/internal/process': sorted(m.MATRICES | {'TestFuture', 'FuzzFuture', 'Example_future'}), 'empty': []}
        shards = m.partition(entries, 'p/internal/process')
        self.assertEqual(len(shards['go-protocol']), 2)
        self.assertEqual({n for _, n in shards['go-rest']}, {'TestFuture', 'FuzzFuture', 'Example_future'})
        with patch.object(m.subprocess, 'check_output', side_effect=['p/internal/process\n', 'TestFuture\nok\tp/internal/process\n']):
            with self.assertRaises(ValueError):
                m.inventory()
        for names in [['TestA', 'TestB'], ['Example_x'], []]:
            import re
            pattern = m.selector(names)
            self.assertTrue(all(re.fullmatch(pattern, n) for n in names))
            self.assertFalse(re.fullmatch(pattern, 'TestAB'))

    def test_narrowed_selector_rejected(self):
        with self.assertRaises(ValueError):
            m.execute(["-run", "^(TestA)/one$", "./internal/process"], ["p"], {("p", "TestA")}, io.StringIO())

    def test_aggregate(self):
        digest = 'a' * 64
        m.aggregate(['success', 'success', digest, digest])
        for result in ('failure', 'cancelled', 'skipped', '', 'Success'):
            for i in (0, 1):
                args = ['success', 'success', digest, digest]
                args[i] = result
                with self.assertRaises(ValueError):
                    m.aggregate(args)
        for other in ('', 'b' * 64, 'x' * 64, 'a' * 63):
            with self.assertRaises(ValueError):
                m.aggregate(['success', 'success', digest, other])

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
