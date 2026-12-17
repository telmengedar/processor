set -euo pipefail
probe_dir=$(mktemp -d "$RUNNER_TEMP/processor-ci-probe.XXXXXX")
trap 'rm -rf "$probe_dir"' EXIT
cp .github/scripts/ci_perf_probe_test.go.txt "$probe_dir/probe_test.go"
cat > "$probe_dir/profile.go" <<'GO'
package main
import ("encoding/json"; "os"; "runtime")
func main() {
    json.NewEncoder(os.Stdout).Encode(map[string]any{
        "GOOS": runtime.GOOS, "GOARCH": runtime.GOARCH,
        "GoVersion": runtime.Version(), "NumCPU": runtime.NumCPU(),
        "GOMAXPROCS": runtime.GOMAXPROCS(0),
    })
}
GO
go run "$probe_dir/profile.go"
python3 - "$probe_dir" <<'PY'
import json
import pathlib
import sys

root = pathlib.Path('/sys/fs/cgroup')
profile = {}
for name in ('cpu.max', 'memory.max', 'cpu/cpu.cfs_quota_us', 'cpu/cpu.cfs_period_us', 'memory/memory.limit_in_bytes', 'memory/memory.failcnt', 'memory.failcnt'):
    try:
        fields = (root / name).read_text().split()
        profile[name] = [value if value == 'max' else int(value) for value in fields]
    except (OSError, ValueError):
        profile[name] = 'unavailable'
try:
    events = dict(line.split() for line in (root / 'memory.events').read_text().splitlines())
    profile['memory.events'] = {key: int(events[key]) for key in ('oom', 'oom_kill', 'oom_group_kill') if key in events}
except (OSError, ValueError):
    profile['memory.events'] = 'unavailable'
print(json.dumps(profile), flush=True)
scratch = pathlib.Path(sys.argv[1])
virtual = pathlib.Path.cwd() / 'internal/process/ci_perf_probe_test.go'
(scratch / 'overlay.json').write_text(json.dumps({'Replace': {str(virtual): str(scratch / 'probe_test.go')}}))
PY
go test -overlay "$probe_dir/overlay.json" -json -count=1 -timeout=60s \
  -run '^(TestCISandboxPreparationProbe|TestFeedbackUnitProtocolInitialAndReplay)$' \
  ./internal/process 2>&1 | tee "$RUNNER_TEMP/go-probe.jsonl"
