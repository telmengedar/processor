import json
import math
import sys
from pathlib import Path


def report(path):
    active = {}
    slow = []
    invalid = 0
    try:
        source = Path(path).open()
    except FileNotFoundError:
        print("Go test log unavailable; results unverified.")
        return
    with source:
        for line in source:
            try:
                event = json.loads(line)
                if not isinstance(event, dict):
                    raise ValueError()
                package, test, action = (event.get(k, "") for k in ("Package", "Test", "Action"))
                if not all(isinstance(v, str) for v in (package, test, action)):
                    raise ValueError()
                key = (package, test)
                if action in ("start", "run", "pause", "cont"):
                    active[key] = {k: event[k] for k in ("Package", "Test", "Action", "Time") if k in event}
                elif action in ("pass", "fail", "skip"):
                    elapsed = event.get("Elapsed", 0)
                    if type(elapsed) not in (int, float) or elapsed < 0 or not math.isfinite(elapsed):
                        raise ValueError()
                    active.pop(key, None)
                    if test and elapsed >= 1:
                        slow.append((elapsed, package, test, action))
            except (ValueError, TypeError, OverflowError):
                invalid += 1
    print("### Go tests taking 1 s or more (runner)\n")
    for elapsed, package, test, action in sorted(slow, reverse=True):
        print(json.dumps(dict(Package=package, Test=test, Action=action, Elapsed=elapsed)))
    print("\n### Unfinished package/test boundaries\n")
    for key in sorted(active):
        print(json.dumps(active[key]))
    print(f"\nMalformed/truncated records: {invalid}. Unfinished boundaries: {len(active)}.")
    print("Unfinished means no terminal event was recorded; it does not establish a test failure.")


if __name__ == "__main__":
    report(sys.argv[1])
