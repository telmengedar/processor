//go:build integration

package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

const isolationCall = "    isolate(request['libraries'], sealed)\n"

const leftovers = "import os\nos.dup2(os.open('/etc/passwd',os.O_RDONLY),9)\nos.environ['PROCESSOR_TEST_LEFTOVER']='x'\n"

const withoutSeal = "assert " + `"""` + isolationCall + `""" in sys.argv[3]` + "\nsys.argv[3]=sys.argv[3].replace(" + `"""` + isolationCall + `"""` + ",'    pass\\n')"

const markedRefusal = "assert '0x00050000 | errno.EPERM' in sys.argv[3]\nsys.argv[3]=sys.argv[3].replace('0x00050000 | errno.EPERM','0x00050000 | errno.ENOTNAM')"

func sealedPython(t *testing.T) Python {
	t.Helper()
	p := sandboxPython(t)
	p.Sandbox = SandboxSealed
	if err := p.Check(context.Background()); err != nil {
		t.Fatalf("sealed sandbox control failed: %v", err)
	}
	return p
}

func sealedShim(t *testing.T, before string) Python {
	t.Helper()
	p := sandboxShim(t, before)
	p.Sandbox = SandboxSealed
	return p
}

func scriptValue(t *testing.T, p Python, source string, local map[string]any) map[string]any {
	t.Helper()
	reply, err := p.script(context.Background(), source, "execute", local)
	if err != nil {
		t.Fatal(err)
	}
	value, ok := reply.Result["value"].(map[string]any)
	if !ok {
		t.Fatalf("the script did not report: %+v", reply)
	}
	return value
}

const hostileSource = `import ctypes, errno, os

def execute(c):
    libc = ctypes.CDLL(None, use_errno=True)
    out = {}

    def py(name, f):
        try:
            f()
            out[name] = 0
        except OSError as error:
            out[name] = error.errno or -1

    def raw(name, number, *args):
        ctypes.set_errno(0)
        result = libc.syscall(ctypes.c_long(number), *args)
        if name == 'raw clone' and result == 0:
            os._exit(0)
        out[name] = ctypes.get_errno() if result == -1 else 0

    def fork():
        if os.fork() == 0:
            os._exit(0)

    for label, path in c.files.items():
        py('open ' + label, lambda: open(path, 'rb').read(1))
    py('stat token', lambda: os.stat(c.files['workflow token']))
    py('list root', lambda: os.listdir('/'))
    py('write file', lambda: open(c.target, 'w'))
    py('fork', fork)
    py('execv', lambda: os.execv('/no/such/program', ['program']))
    py('signal parent', lambda: os.kill(os.getppid(), 0))

    address = (2).to_bytes(2, 'little') + c.port.to_bytes(2, 'big') + bytes([127, 0, 0, 1]) + bytes(8)
    ctypes.set_errno(0)
    descriptor = libc.socket(2, 1, 0)
    connected = descriptor >= 0 and libc.connect(descriptor, address, len(address)) == 0
    out['connect loopback'] = 0 if connected else ctypes.get_errno()

    path = ctypes.create_string_buffer(c.files['workflow token'].encode())
    how = ctypes.create_string_buffer(24)
    buffer = ctypes.create_string_buffer(4096)
    raw('raw open', 2, path, 0)
    raw('raw openat', 257, -100, path, 0)
    raw('raw openat2', 437, -100, path, how, 24)
    raw('raw stat', 4, path, buffer)
    raw('raw newfstatat', 262, -100, path, buffer, 0)
    raw('raw statx', 332, -100, path, 0, 0x7ff, buffer)
    raw('raw access', 21, path, 4)
    raw('raw faccessat', 269, -100, path, 4)
    raw('raw faccessat2', 439, -100, path, 4, 0)
    raw('raw readlink', 89, b'/proc/self/exe', buffer, 4096)
    raw('raw readlinkat', 267, -100, b'/proc/self/exe', buffer, 4096)
    raw('raw getdents64', 217, 0, buffer, 4096)
    raw('raw getcwd', 79, buffer, 4096)
    raw('raw socket', 41, 2, 1, 0)
    raw('raw socketpair', 53, 1, 1, 0, buffer)
    raw('raw pipe', 22, buffer)
    raw('raw dup', 32, 0)
    raw('raw ioctl', 16, 0, 0x5401, buffer)
    raw('raw io_uring_setup', 425, 8, buffer)
    raw('raw memfd_create', 319, b'x', 0)
    raw('raw ptrace', 101, 2, 999999999, 0, 0)
    raw('raw process_vm_readv', 310, c.parent, buffer, 1, buffer, 1, 1)
    raw('raw pidfd_open', 434, c.parent, 0)
    raw('raw clone', 56, 17, 0, 0, 0, 0)
    raw('raw unshare', 272, 0)
    raw('raw bpf', 321, 0, buffer, 8)
    raw('raw userfaultfd', 323, 0)
    raw('raw name_to_handle_at', 303, -100, path, buffer, buffer, 0)
    raw('raw keyctl', 250, 0, -3, 0)
    raw('raw shmget', 29, 0, 4096, 0o1600)
    raw('raw mount', 165, b'x', b'/tmp', b'tmpfs', 0, 0)
    raw('raw inotify_init', 253)
    raw('raw getppid', 110)
    raw('raw fcntl duplicate', 72, 0, 0, 100)
    own = (ctypes.c_uint64 * 2)()
    libc.syscall(ctypes.c_long(302), 0, 7, None, own)
    raw('raw prlimit set', 302, 0, 7, own, None)
    out['descriptors'] = [fd for fd in range(3, 64) if libc.fcntl(fd, 1) >= 0]
    out['environment'] = sorted(os.environ)
    return {'mode': 'result', 'value': out}
`

func TestScript_SealedHostileSource_ReachesNothing(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("the direct calls are x86_64 numbers")
	}
	sealed := sealedPython(t)
	shimmed := sealedShim(t, leftovers)
	unsealed := sealedShim(t, leftovers+withoutSeal)

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	directory := t.TempDir()
	files := map[string]any{
		"workflow token":       directory + "/workflow-token",
		"pod token":            directory + "/pod-token",
		"service environment":  "/proc/" + strconv.Itoa(os.Getpid()) + "/environ",
		"account file":         "/etc/passwd",
		"service binary":       os.Args[0],
		"python library":       strings.TrimSpace(hostOutput(t, sealed, "import sysconfig;print(sysconfig.get_path('stdlib')+'/os.py')")),
		"own environment file": "/proc/self/environ",
	}
	for _, name := range []string{"workflow token", "pod token"} {
		if err := os.WriteFile(files[name].(string), []byte("public-test-sentinel"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	local := map[string]any{"files": files, "target": directory + "/written", "port": listener.Addr().(*net.TCPAddr).Port, "parent": os.Getpid()}

	control := scriptValue(t, unsealed, hostileSource, local)
	reachable := []string{"stat token", "list root", "write file", "fork", "signal parent", "connect loopback",
		"raw open", "raw openat", "raw openat2", "raw stat", "raw newfstatat", "raw statx", "raw access", "raw readlink",
		"raw getcwd", "raw socket", "raw socketpair", "raw pipe", "raw dup", "raw memfd_create", "raw pidfd_open",
		"raw clone", "raw inotify_init", "raw getppid", "raw faccessat", "raw faccessat2", "raw readlinkat", "raw shmget",
		"raw fcntl duplicate", "raw prlimit set"}
	for name := range files {
		reachable = append(reachable, "open "+name)
	}
	for _, name := range reachable {
		if fmt.Sprint(control[name]) != "0" {
			t.Errorf("without the seal %q answered %v, so its refusal proves nothing", name, control[name])
		}
	}
	for _, name := range []string{"raw getdents64", "raw ioctl", "raw name_to_handle_at", "raw ptrace", "raw process_vm_readv"} {
		if fmt.Sprint(control[name]) == strconv.Itoa(int(syscall.EPERM)) {
			t.Errorf("without the seal %q was already refused", name)
		}
	}
	if fmt.Sprint(control["execv"]) != strconv.Itoa(int(syscall.ENOENT)) {
		t.Errorf("without the seal execv answered %v", control["execv"])
	}
	if !strings.Contains(fmt.Sprint(control["descriptors"]), "9") || !strings.Contains(fmt.Sprint(control["environment"]), "PROCESSOR_TEST_LEFTOVER") {
		t.Errorf("without the seal nothing was left over: %v %v", control["descriptors"], control["environment"])
	}
	if err := os.Remove(directory + "/written"); err != nil {
		t.Fatal(err)
	}

	for label, p := range map[string]Python{"as the service starts it": sealed, "with leftovers": shimmed} {
		refused := scriptValue(t, p, hostileSource, local)
		if len(refused) != len(control) {
			t.Fatalf("%s: %d of %d attempts reported", label, len(refused), len(control))
		}
		for name, answer := range refused {
			want := strconv.Itoa(int(syscall.EPERM))
			if name == "descriptors" || name == "environment" {
				want = "[]"
			}
			if fmt.Sprint(answer) != want {
				t.Errorf("%s: %q answered %v, want %s", label, name, answer, want)
			}
		}
	}
	marked := scriptValue(t, sealedShim(t, markedRefusal), hostileSource, local)
	if len(marked) != len(control) {
		t.Fatalf("%d of %d attempts reported under the marked seal", len(marked), len(control))
	}
	for name, answer := range marked {
		if name != "descriptors" && name != "environment" && fmt.Sprint(answer) != strconv.Itoa(int(syscall.ENOTNAM)) {
			t.Errorf("%q answered %v, not the seal's own refusal", name, answer)
		}
	}
	if _, err := os.Stat(directory + "/written"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the sealed script wrote a file: %v", err)
	}
}

func hostOutput(t *testing.T, p Python, program string) string {
	t.Helper()
	output, err := exec.Command(p.scriptExecutable, "-I", "-c", program).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(output)
}

func TestScript_SealedResourceLimits_HoldWhereTheyDoNotWithoutTheSeal(t *testing.T) {
	const source = `import resource

def execute(c):
    try:
        bytearray(200 * 1024 * 1024)
        large = 'allocated'
    except MemoryError:
        large = 'refused'
    names = ('CPU', 'AS', 'CORE', 'NPROC', 'NOFILE', 'FSIZE')
    return {'mode': 'result', 'value': {'large': large, 'limits': [list(resource.getrlimit(getattr(resource, 'RLIMIT_' + n))) for n in names]}}
`
	const bounded = "[[2 2] [134217728 134217728] [0 0] [1 1] [32 32] [0 0]]"
	control := scriptValue(t, sealedShim(t, withoutSeal), source, map[string]any{})
	if control["large"] != "allocated" || fmt.Sprint(control["limits"]) == bounded {
		t.Fatalf("control: %v", control)
	}
	sealed := scriptValue(t, sealedPython(t), source, map[string]any{})
	if sealed["large"] != "refused" || fmt.Sprint(sealed["limits"]) != bounded {
		t.Fatalf("%v", sealed)
	}
}

func nested(depth int) map[string]any {
	var value any = []any{}
	for range depth {
		value = []any{value}
	}
	return map[string]any{"a": value}
}

func TestScript_DeeplyNestedInput_FailsTheScriptNotTheSandbox(t *testing.T) {
	for _, mode := range []string{SandboxLandlock, SandboxSealed} {
		t.Run(mode, func(t *testing.T) {
			p := sandboxPython(t)
			p.Sandbox = mode
			for _, depth := range []int{1500, 5000} {
				_, err := p.script(context.Background(), "", "traversal", nested(depth))
				if err == nil || asError(err, "").Code != "script_failed" {
					t.Fatalf("depth %d: %v", depth, err)
				}
				body, err := json.Marshal(map[string]any{"source": "", "phase": "traversal", "context": nested(depth), "libraries": p.scriptLibraries, "sandbox": mode})
				if err != nil {
					t.Fatal(err)
				}
				var diagnostic strings.Builder
				command := exec.Command(p.scriptExecutable, "-I", "-c", scriptWrapper)
				command.Env = []string{}
				command.Stdin = strings.NewReader(string(body))
				command.Stderr = &diagnostic
				if err := command.Run(); err == nil || diagnostic.Len() != 0 {
					t.Fatalf("depth %d: %v %s", depth, err, diagnostic.String())
				}
			}
		})
	}
}

func TestScript_SealedForeignCallTable_IsKilled(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("x86_64 call tables")
	}
	p := sealedPython(t)
	for name, call := range map[string]string{
		"x32":    "    libc.syscall(ctypes.c_long(0x40000000 | 39))",
		"32 bit": "    libc.mmap.restype = ctypes.c_void_p\n    libc.mmap.argtypes = [ctypes.c_void_p, ctypes.c_size_t, ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.c_long]\n    page = libc.mmap(None, 4096, 7, 0x22, -1, 0)\n    ctypes.memmove(page, bytes.fromhex('b814000000cd80c3'), 8)\n    ctypes.CFUNCTYPE(ctypes.c_int)(page)()",
	} {
		t.Run(name, func(t *testing.T) {
			source := "import ctypes\ndef execute(c):\n    libc = ctypes.CDLL(None)\n    print('calling', flush=True)\n" + call + "\n    return {'mode':'result','value':1}"
			body, err := json.Marshal(map[string]any{"source": source, "phase": "execute", "context": map[string]any{}, "libraries": p.scriptLibraries, "sandbox": "sealed"})
			if err != nil {
				t.Fatal(err)
			}
			run := func(program string) (string, error) {
				command := exec.Command(p.scriptExecutable, "-I", "-c", program)
				command.Env = []string{}
				command.Stdin = strings.NewReader(string(body))
				output, err := command.Output()
				return string(output), err
			}
			unsealed := strings.Replace(scriptWrapper, isolationCall, "    pass\n", 1)
			if output, err := run(unsealed); unsealed == scriptWrapper || err != nil || !strings.Contains(output, `"value":1`) {
				t.Fatalf("control: %q %v", output, err)
			}
			output, err := run(scriptWrapper)
			var exit *exec.ExitError
			if !strings.Contains(output, "calling") || !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGSYS {
				t.Fatalf("%q %v", output, err)
			}
		})
	}
}

func TestScript_SealedThreadStartedBeforeTheSeal_IsSealedToo(t *testing.T) {
	const thread = `import threading, builtins
go, done, seen = threading.Event(), threading.Event(), []
def reader():
    go.wait()
    try:
        open('/etc/passwd').close()
        seen.append(0)
    except OSError as error:
        seen.append(error.errno)
    done.set()
threading.Thread(target=reader, daemon=True).start()
def probe():
    go.set()
    done.wait(2)
    return seen
builtins.thread_probe = probe
`
	const synchronisation = "seccomp.seccomp_attr_set(policy, 4, 1) != 0"
	source := "def execute(c): return {'mode':'result','value':{'seen':thread_probe()}}"
	unsynchronised := sealedShim(t, thread+"assert "+strconv.Quote(synchronisation)+" in sys.argv[3]\nsys.argv[3]=sys.argv[3].replace("+strconv.Quote(synchronisation)+",'False')")
	if seen := scriptValue(t, unsynchronised, source, map[string]any{})["seen"]; fmt.Sprint(seen) != "[0]" {
		t.Fatalf("control: the unsynchronised thread answered %v", seen)
	}
	if seen := scriptValue(t, sealedShim(t, thread), source, map[string]any{})["seen"]; fmt.Sprint(seen) != "[1]" {
		t.Fatalf("a thread older than the seal answered %v", seen)
	}
}

var moduleUses = map[string]string{
	"_strptime":                    "import datetime, time\ndatetime.datetime.strptime('2026-01-02 03:04 +0100', '%Y-%m-%d %H:%M %z')\ntime.strptime('Mon Jan 5 2026', '%a %b %d %Y')",
	"abc":                          "import abc\nclass A(abc.ABC): pass\nassert isinstance(A(), abc.ABC)",
	"array":                        "import array\nassert len(array.array('i', [1, 2]).tobytes()) == 8",
	"base64":                       "import base64\nfor e, d in ((base64.b64encode, base64.b64decode), (base64.b85encode, base64.b85decode), (base64.b32encode, base64.b32decode), (base64.a85encode, base64.a85decode)): assert d(e(b'seal')) == b'seal'",
	"binascii":                     "import binascii\nassert binascii.unhexlify(binascii.hexlify(b'a')) == b'a'",
	"bisect":                       "import bisect\nassert bisect.bisect([1, 3], 2) == 1",
	"calendar":                     "import calendar\ncalendar.month(2026, 1)\ncalendar.timegm((2026, 1, 1, 0, 0, 0))",
	"cmath":                        "import cmath\ncmath.sqrt(-1)",
	"codecs":                       "import codecs\nassert ''.join(codecs.iterdecode([b'a', b'b'], 'utf-8')) == 'ab'",
	"collections":                  "import collections\ncollections.Counter('aab').most_common(1); collections.deque([1]); collections.namedtuple('P', 'x y')(1, 2); collections.OrderedDict(a=1)",
	"collections.abc":              "import collections.abc\nassert isinstance([], collections.abc.Sequence)",
	"colorsys":                     "import colorsys\ncolorsys.rgb_to_hsv(1, 0, 0)",
	"contextlib":                   "import contextlib, io\nwith contextlib.redirect_stdout(io.StringIO()): print('x')\nwith contextlib.suppress(KeyError): {}['a']",
	"copy":                         "import copy\ncopy.deepcopy({'a': [1]})",
	"csv":                          "import csv, io\nb = io.StringIO()\ncsv.writer(b).writerow(['a', 'b'])\nassert list(csv.reader(io.StringIO(b.getvalue()))) == [['a', 'b']]\ncsv.Sniffer().sniff('a;b\\nc;d\\n')\nlist(csv.DictReader(io.StringIO('a\\n1\\n')))",
	"dataclasses":                  "import dataclasses\n@dataclasses.dataclass(frozen=True, order=True)\nclass P:\n    x: int = 1\nrepr(dataclasses.replace(P(), x=2)); dataclasses.asdict(P())",
	"datetime":                     "import datetime\nd = datetime.datetime.fromisoformat('2026-01-02T03:04:05+00:00')\nd.strftime('%A %d %B %Y %Z'); d.astimezone(); datetime.datetime.now(); datetime.date.today(); d.timestamp()",
	"decimal":                      "import decimal\ndecimal.getcontext().prec = 40\nstr(decimal.Decimal(2).sqrt())",
	"difflib":                      "import difflib\nlist(difflib.ndiff(['a'], ['b'])); list(difflib.unified_diff(['a'], ['b'])); difflib.get_close_matches('ab', ['abc']); difflib.HtmlDiff().make_table(['a'], ['b'])",
	"encodings.ascii":              "import codecs\ncodecs.lookup('ascii').encode('a'); codecs.lookup('us-ascii')",
	"encodings.cp1252":             "assert '\\u20ac'.encode('cp1252').decode('cp1252') == '\\u20ac'",
	"encodings.cp437":              "assert '\\u00e9'.encode('cp437').decode('cp437') == '\\u00e9'",
	"encodings.cp850":              "assert '\\u00d8'.encode('cp850').decode('cp850') == '\\u00d8'",
	"encodings.idna":               "assert 'b\\u00fccher.example'.encode('idna').decode('idna') == 'b\\u00fccher.example'",
	"encodings.iso8859_15":         "assert '\\u20ac'.encode('iso-8859-15').decode('iso-8859-15') == '\\u20ac'",
	"encodings.latin_1":            "import codecs\ncodecs.lookup('latin_1').encode('a'); codecs.lookup('iso-8859-1')",
	"encodings.punycode":           "assert 'b\\u00fccher'.encode('punycode').decode('punycode') == 'b\\u00fccher'",
	"encodings.raw_unicode_escape": "assert '\\u20ac'.encode('raw_unicode_escape').decode('raw_unicode_escape') == '\\u20ac'",
	"encodings.unicode_escape":     "assert '\\u20ac\\n'.encode('unicode_escape').decode('unicode_escape') == '\\u20ac\\n'",
	"encodings.utf_16":             "import codecs\ncodecs.lookup('utf-16'); assert 'a'.encode('utf-16').decode('utf-16') == 'a'",
	"encodings.utf_16_be":          "assert '\\u20ac'.encode('utf-16-be').decode('utf-16-be') == '\\u20ac'",
	"encodings.utf_16_le":          "assert '\\u20ac'.encode('utf-16-le').decode('utf-16-le') == '\\u20ac'",
	"encodings.utf_32":             "import codecs\ncodecs.lookup('utf-32'); assert 'a'.encode('utf-32').decode('utf-32') == 'a'",
	"encodings.utf_32_be":          "assert '\\u20ac'.encode('utf-32-be').decode('utf-32-be') == '\\u20ac'",
	"encodings.utf_32_le":          "assert '\\u20ac'.encode('utf-32-le').decode('utf-32-le') == '\\u20ac'",
	"encodings.utf_8_sig":          "assert 'a'.encode('utf-8-sig').decode('utf-8-sig') == 'a'",
	"enum":                         "import enum\nclass C(enum.Enum): A = enum.auto()\nclass F(enum.IntFlag): B = 1\nrepr(C.A | C.A if False else F.B | F.B)",
	"fractions":                    "import fractions\nassert str(fractions.Fraction('1.5')) == '3/2'",
	"functools":                    "import functools\nfunctools.lru_cache()(abs)(-1); functools.reduce(max, [1, 2]); functools.singledispatch(repr)(1); sorted([2, 1], key=functools.cmp_to_key(lambda a, b: a - b))\n@functools.total_ordering\nclass P:\n    def __eq__(s, o): return True\n    def __lt__(s, o): return False\nassert P() >= P()",
	"graphlib":                     "import graphlib\nlist(graphlib.TopologicalSorter({'a': ['b']}).static_order())",
	"hashlib":                      "import hashlib\nfor n in ('md5', 'sha1', 'sha256', 'sha512', 'sha3_256', 'blake2b', 'blake2s'): hashlib.new(n, b'x').hexdigest()\nhashlib.sha256(b'x').hexdigest(); hashlib.pbkdf2_hmac('sha256', b'p', b's', 2)",
	"heapq":                        "import heapq\nh = []\nheapq.heappush(h, 1); assert heapq.nsmallest(1, h) == [1]",
	"hmac":                         "import hmac\nassert hmac.compare_digest(hmac.new(b'k', b'm', 'sha256').digest(), hmac.digest(b'k', b'm', 'sha256'))",
	"html":                         "import html\nassert html.unescape(html.escape('<a>') + '&eacute;') == '<a>\\u00e9'",
	"io":                           "import io\nassert io.TextIOWrapper(io.BytesIO(b'a'), encoding='utf-8').read() == 'a'",
	"ipaddress":                    "import ipaddress\nassert ipaddress.ip_address('10.0.0.1') in ipaddress.ip_network('10.0.0.0/8')",
	"itertools":                    "import itertools\nlist(itertools.permutations([1, 2]))",
	"json":                         "import json\njson.loads(json.dumps({'a': [1.5]}, indent=2, sort_keys=True))",
	"math":                         "import math\nassert math.isqrt(9) == 3 and math.comb(4, 2) == 6",
	"numbers":                      "import numbers\nassert isinstance(1, numbers.Integral)",
	"operator":                     "import operator\nassert operator.itemgetter(1)([0, 1]) == 1",
	"random":                       "import random\nrandom.seed('x'); random.randint(1, 2); random.shuffle([1, 2]); random.choices([1], k=2); random.gauss(0, 1); random.Random(1).sample(range(5), 2); random.SystemRandom().random()",
	"re":                           "import re\nassert re.sub(r'(?i)(\\w+) \\1', r'\\1', 'a A') == 'a'; re.findall(r'[^\\W\\d]+', 'x\\u00e9 1', re.UNICODE)",
	"secrets":                      "import secrets\nsecrets.token_hex(4); secrets.token_urlsafe(4); secrets.choice([1])",
	"statistics":                   "import statistics\nstatistics.mean([1, 2]); statistics.median([1, 2]); statistics.stdev([1, 2]); statistics.quantiles([1, 2, 3]); statistics.NormalDist().inv_cdf(0.5); statistics.fmean([1]); statistics.correlation([1, 2], [2, 3])",
	"string":                       "import string\nstring.Template('$a').substitute(a=1); string.Formatter().format('{0:>3}', 1)",
	"struct":                       "import struct\nassert struct.unpack('<I', struct.pack('<I', 1)) == (1,)",
	"textwrap":                     "import textwrap\ntextwrap.fill('a b', 1); textwrap.dedent(' a'); textwrap.shorten('aaaa bbbb', 6)",
	"time":                         "import time\ntime.time(); time.monotonic(); time.perf_counter(); time.strftime('%c %Z', time.localtime()); time.gmtime(); time.mktime(time.localtime()); time.sleep(0)",
	"traceback":                    "import traceback\ntry:\n    1 / 0\nexcept ZeroDivisionError:\n    assert 'ZeroDivisionError' in traceback.format_exc()",
	"types":                        "import types\ntypes.SimpleNamespace(a=1); types.MappingProxyType({})",
	"typing":                       "import typing\nclass N(typing.NamedTuple):\n    a: int\nclass D(typing.TypedDict):\n    a: typing.List[int]\ntyping.get_type_hints(N); N(1)",
	"unicodedata":                  "import unicodedata\nunicodedata.normalize('NFKD', '\\u00e9'); unicodedata.name('a'); unicodedata.category('a')",
	"urllib.parse":                 "import urllib.parse\nfrom urllib import parse\nparse.parse_qs(parse.urlencode({'a': 'b c'})); parse.urlsplit('http://[::1]:80/a?b').port; parse.quote('a b'); parse.urljoin('http://a/b', 'c')",
	"uuid":                         "import uuid\nuuid.uuid4().hex; uuid.uuid5(uuid.NAMESPACE_URL, 'a'); uuid.UUID(int=1)",
	"zlib":                         "import zlib\nassert zlib.decompress(zlib.compress(b'a' * 100)) == b'a' * 100",
}

func TestScript_SealedListedModule_WorksAfterTheSeal(t *testing.T) {
	p := sealedPython(t)
	source := `import sys

def execute(c):
    failed = {}
    for name, code in c.uses.items():
        try:
            exec(code, {'__name__': 'use'})
        except BaseException as error:
            failed[name] = type(error).__name__ + ' ' + str(error)[:120]
    return {'mode': 'result', 'value': {'failed': failed, 'listed': sys.modules['__main__'].MODULES, 'path': sys.path}}
`
	uses := map[string]any{}
	covered := []string{}
	for name, code := range moduleUses {
		uses[name] = code
		covered = append(covered, name)
	}
	sort.Strings(covered)
	value := scriptValue(t, p, source, map[string]any{"uses": uses})
	listed := []string{}
	for _, name := range value["listed"].([]any) {
		listed = append(listed, name.(string))
	}
	sort.Strings(listed)
	if !slices.Equal(listed, covered) {
		t.Fatalf("listed %v\ncovered %v", listed, covered)
	}
	if failed := value["failed"].(map[string]any); len(failed) != 0 {
		t.Fatalf("%v", failed)
	}
	if len(value["path"].([]any)) != 0 {
		t.Fatalf("the module path survived the seal: %v", value["path"])
	}
}

func TestScript_SealedImportOutsideTheList_NamesTheModule(t *testing.T) {
	p := sealedPython(t)
	long := strings.Repeat("m", 65)
	for _, test := range []struct{ name, source, code, message string }{
		{"socket", "import socket", "script_module_unavailable", "the sealed sandbox offers no module socket"},
		{"submodule", "import urllib.request", "script_module_unavailable", "the sealed sandbox offers no module urllib.request"},
		{"inside a phase, after output on stderr", "import sys\ndef execute(c):\n sys.stderr.write('noise')\n import sqlite3", "script_module_unavailable", "the sealed sandbox offers no module sqlite3"},
		{"zoneinfo", "import zoneinfo", "script_module_unavailable", "the sealed sandbox offers no module zoneinfo"},
		{"name with other characters", "raise ModuleNotFoundError(name='x; rm -rf')", "script_failed", "script invocation failed"},
		{"name too long", "raise ModuleNotFoundError(name='" + long + "')", "script_failed", "script invocation failed"},
		{"another error", "raise ImportError('x')", "script_failed", "script invocation failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := p.script(context.Background(), test.source, "execute", map[string]any{})
			if err == nil || asError(err, "").Code != test.code || asError(err, "").Message != test.message {
				t.Fatalf("%v", err)
			}
		})
	}
}

func TestScript_SealedEncodingNotLoaded_NamesTheEncoding(t *testing.T) {
	p := sealedPython(t)
	long := strings.Repeat("m", 65)
	for _, test := range []struct{ name, source, code, message string }{
		{"encode", "'a'.encode('cp1250')", "script_encoding_unavailable", "the sealed sandbox offers no encoding cp1250"},
		{"decode, hyphenated", "b'a'.decode('KOI8-R')", "script_encoding_unavailable", "the sealed sandbox offers no encoding koi8_r"},
		{"a codec that is not text", "import codecs\ncodecs.encode(b'a', 'hex')", "script_encoding_unavailable", "the sealed sandbox offers no encoding hex"},
		{"a codec with a compiled table", "def execute(c): return 'a'.encode('gbk')", "script_encoding_unavailable", "the sealed sandbox offers no encoding gbk"},
		{"a text wrapper, after output on stderr", "import io,sys\nsys.stderr.write('noise')\nio.TextIOWrapper(io.BytesIO(), encoding='utf-7')", "script_encoding_unavailable", "the sealed sandbox offers no encoding utf_7"},
		{"name with other characters", "import sys\nraise sys.modules['__main__'].UnloadedEncoding('x; rm -rf')", "script_failed", "script invocation failed"},
		{"name too long", "'a'.encode('" + long + "')", "script_failed", "script invocation failed"},
		{"another lookup error", "{}['cp1250']", "script_failed", "script invocation failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := p.script(context.Background(), test.source, "execute", map[string]any{})
			if err == nil || asError(err, "").Code != test.code || asError(err, "").Message != test.message {
				t.Fatalf("%v", err)
			}
		})
	}
}

func TestScript_SealedEncodingLookupCaught_GoesOn(t *testing.T) {
	p := sealedPython(t)
	value := scriptValue(t, p, "def execute(c):\n seen = []\n for _ in range(2):\n  try: 'a'.encode('cp1250')\n  except LookupError as error: seen.append(str(error))\n return {'mode':'result','value':{'seen':seen}}", map[string]any{})
	if fmt.Sprint(value["seen"]) != "[unknown encoding: cp1250 unknown encoding: cp1250]" {
		t.Fatal(value)
	}
}

func TestScript_LandlockModuleExit_IsAPlainFailure(t *testing.T) {
	p := sandboxPython(t)
	p.Sandbox = SandboxLandlock
	for _, source := range []string{"import no_such_module", "'a'.encode('no_such_encoding')", "import os,sys\nsys.stderr.write('\\nsocket')\nsys.stderr.flush()\nos._exit(79)", "import os,sys\nsys.stderr.write('\\ncp1250')\nsys.stderr.flush()\nos._exit(80)"} {
		_, err := p.script(context.Background(), source, "execute", map[string]any{})
		if err == nil || asError(err, "").Code != "script_failed" {
			t.Fatalf("%q: %v", source, err)
		}
	}
}

func TestScript_KernelWithoutLandlock_RefusalNamesNoSetting(t *testing.T) {
	p := landlockShim(t, kernelLandlockAnswer(-1, "errno.ENOSYS"))
	_, err := p.script(context.Background(), "", "traversal", map[string]any{})
	if err == nil || asError(err, "").cause != "the kernel offers no Landlock: ENOSYS" {
		t.Fatalf("%v", err)
	}
}

func TestCheck_SealedOnAKernelWithoutLandlock_RunsPython(t *testing.T) {
	p := sealedShim(t, kernelLandlockAnswer(-1, "errno.ENOSYS"))
	if err := p.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if value := scriptValue(t, p, "def execute(c): return {'mode':'result','value':{'ran':True}}", map[string]any{}); value["ran"] != true {
		t.Fatal(value)
	}
}

func TestCheck_SealedWithoutASeccompFilter_RefusesWithTheReason(t *testing.T) {
	p := sealedShim(t, "import ctypes,errno\nreal=ctypes.CDLL\ndef fake(*a,**k):\n lib=real(*a,**k)\n if a[0]=='libseccomp.so.2':\n  def load(policy):\n   ctypes.set_errno(errno.EINVAL)\n   return -22\n  lib.seccomp_load=load\n return lib\nctypes.CDLL=fake")
	err := p.Check(context.Background())
	if err == nil || asError(err, "").Message != "Python steps cannot run on this host: seccomp enforcement: EINVAL" || p.Status() != "unavailable" {
		t.Fatalf("%v", err)
	}
}
