import hashlib
import json
import math
import os
import re
import subprocess
import sys
from pathlib import Path

MATRICES = {'TestFeedbackUnitWriteBoundaryMatrix', 'TestFeedbackUnitReadBoundaryReconciliation'}
CAPACITY = {'TestFeedbackConsolidationAdversarialCapacityPlannedBeforeFirstCall'}
SKIP = '^(TestSIGTERMDrainsAnInFlightRunInsteadOfDroppingIt|TestPositiveExperienceRejectsUncertainOrForeignEvidence)$'


def selector(names):
    return '^(' + '|'.join(re.escape(n) for n in sorted(names)) + ')$' if names else '^$'


def inventory():
    packages = subprocess.check_output(['go', 'list', './...'], text=True).splitlines()
    if not packages or len(packages) != len(set(packages)) or any(not p or re.search(r'\s', p) for p in packages):
        raise ValueError('invalid package inventory')
    entries = {}
    for package in packages:
        names = []
        output = subprocess.check_output(['go', 'test', '-list', '.', package], text=True)
        for line in output.splitlines():
            if re.fullmatch(r'(Test|Fuzz|Example)\w*', line):
                names.append(line)
            elif line.startswith(('Benchmark', 'ok\t', '?\t', 'ok ', '? ')):
                continue
            elif line.strip():
                raise ValueError('unrecognized inventory record')
        if len(names) != len(set(names)):
            raise ValueError('duplicate executable entry')
        entries[package] = sorted(names)
    process = [p for p in packages if p.endswith('/internal/process')]
    if len(process) != 1 or not (MATRICES | CAPACITY) <= set(entries[process[0]]):
        raise ValueError('required partition parents absent')
    return entries, process[0]


def partition(entries, process):
    whole = {(p, n) for p, names in entries.items() for n in names}
    protocol = {(process, n) for n in MATRICES}
    capacity = {(process, n) for n in CAPACITY}
    rest = whole - protocol - capacity
    if protocol & capacity or protocol & rest or capacity & rest or protocol | capacity | rest != whole:
        raise ValueError('partition coverage mismatch')
    return {'go-protocol': protocol, 'go-capacity': capacity, 'go-rest': rest}


class Audit:
    def __init__(self, packages, selected):
        self.packages = set(packages)
        self.expected = {(p, n) for p, n in selected if not re.fullmatch(SKIP, n)}
        self.ran = set()
        self.done = set()
        self.active = set()
        self.package_done = set()

    def event(self, event):
        if not isinstance(event, dict):
            raise ValueError('invalid event')
        p, n, action = (event.get(k, '') for k in ('Package', 'Test', 'Action'))
        if not all(isinstance(v, str) for v in (p, n, action)) or p not in self.packages:
            raise ValueError('unexpected package/event')
        key = (p, n)
        if n and (p, n.split('/')[0]) not in self.expected:
            raise ValueError('unexpected test or wrong partition')
        if action == 'run':
            if key in self.ran:
                raise ValueError('duplicate run')
            self.ran.add(key)
            self.active.add(key)
        elif action in ('pass', 'skip', 'fail'):
            elapsed = event.get('Elapsed', 0)
            try:
                valid = type(elapsed) in (int, float) and elapsed >= 0 and math.isfinite(elapsed)
            except OverflowError:
                valid = False
            if not valid:
                raise ValueError('invalid elapsed')
            if action == 'fail':
                raise ValueError('failed test/package')
            if n:
                if key not in self.ran or key in self.done:
                    raise ValueError('terminal without run')
                self.done.add(key)
                self.active.discard(key)
            else:
                if action != 'pass' and any(pkg == p for pkg, _ in self.expected):
                    raise ValueError('package not passed')
                self.package_done.add(p)
        elif action in ('pause', 'cont'):
            if key not in self.active:
                raise ValueError('scheduling event without active run')
        elif action not in ('start', 'output', 'bench'):
            raise ValueError('unknown event action')

    def finish(self):
        if self.active or not self.expected <= self.ran & self.done or self.package_done != self.packages:
            raise ValueError('missing/unfinished execution coverage')


def execute(args, packages, selected, log):
    if "-run" in args and args != ["-run", selector({n for _, n in selected}), "./internal/process"]:
        raise ValueError("selector does not cover whole selected parents")
    audit = Audit(packages, selected)
    error = None
    producer = subprocess.Popen(['go', 'test', '-json', '-count=1', '-skip', SKIP] + args, stdout=subprocess.PIPE, text=True)
    for line in producer.stdout:
        print(line, end='', flush=True)
        log.write(line)
        log.flush()
        try:
            audit.event(json.loads(line))
        except (ValueError, TypeError) as exc:
            error = exc
    producer.stdout.close()
    code = producer.wait()
    if code:
        raise SystemExit(code)
    if error:
        raise ValueError('malformed or invalid execution record') from error
    audit.finish()


def aggregate(results):
    if len(results) != 6:
        raise ValueError('missing worker results')
    a, b, c, da, db, dc = results
    if any(result != 'success' for result in (a, b, c)) or not re.fullmatch('[0-9a-f]{64}', da) or da != db or da != dc:
        raise ValueError('workers not successful or inventories missing/different')


def main():
    if sys.argv[1] == 'aggregate':
        aggregate(sys.argv[2:])
        return
    worker = sys.argv[1]
    if worker not in ('go-protocol', 'go-capacity', 'go-rest'):
        raise ValueError('unknown worker')
    entries, process = inventory()
    shards = partition(entries, process)
    digest = hashlib.sha256(json.dumps(entries, sort_keys=True, separators=(',', ':')).encode()).hexdigest()
    summary = {'inventory_digest': digest, 'packages': len(entries), 'protocol': len(shards['go-protocol']), 'capacity': len(shards['go-capacity']), 'rest': len(shards['go-rest']), 'excluded': sorted([list(x) for x in shards['go-rest'] if re.fullmatch(SKIP, x[1])])}
    print(json.dumps(summary), flush=True)
    with open(os.environ['GITHUB_STEP_SUMMARY'], 'a') as summary_file:
        summary_file.write(json.dumps(summary) + '\n')
    with open(Path(os.environ['RUNNER_TEMP']) / 'go-test.log', 'w') as log:
        if worker in ('go-protocol', 'go-capacity'):
            execute(['-run', selector({n for _, n in shards[worker]}), './internal/process'], [process], shards[worker], log)
        else:
            others = sorted(set(entries) - {process})
            if others:
                execute(others, others, {(p, n) for p, n in shards[worker] if p != process}, log)
            names = {n for p, n in shards[worker] if p == process}
            execute(['-run', selector(names), './internal/process'], [process], {(p, n) for p, n in shards[worker] if p == process}, log)
    with open(os.environ['GITHUB_OUTPUT'], 'a') as output:
        output.write('inventory_digest=' + digest + '\n')


if __name__ == '__main__':
    main()
