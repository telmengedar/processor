import ctypes
import errno
import json
import os
import platform
import resource
import sys
import sysconfig


MODULES = (
    '_strptime abc array base64 binascii bisect calendar cmath codecs collections collections.abc colorsys '
    'contextlib copy csv dataclasses datetime decimal difflib encodings.ascii encodings.cp1252 encodings.cp437 '
    'encodings.cp850 encodings.idna encodings.iso8859_15 encodings.latin_1 encodings.punycode '
    'encodings.raw_unicode_escape encodings.unicode_escape encodings.utf_16 encodings.utf_16_be '
    'encodings.utf_16_le encodings.utf_32 encodings.utf_32_be encodings.utf_32_le encodings.utf_8_sig enum '
    'fractions functools graphlib hashlib heapq hmac html io ipaddress itertools json math numbers operator random re '
    'secrets statistics string struct textwrap time traceback types typing unicodedata urllib.parse uuid zlib'
).split()


class UnloadedEncoding(LookupError):
    def __init__(self, encoding):
        super().__init__('unknown encoding: ' + encoding)
        self.encoding = encoding


def unloaded_encoding(name):
    raise UnloadedEncoding(name)


def preload():
    import codecs
    import importlib
    for name in MODULES:
        importlib.import_module(name)
    sys.path.clear()
    sys.path_importer_cache.clear()
    sys.path_hooks.clear()
    sys.meta_path[:] = [finder for finder in sys.meta_path
                        if getattr(finder, '__name__', '') in ('BuiltinImporter', 'FrozenImporter')]
    codecs.register(unloaded_encoding)


def restrict_files(libc, libraries):
    abi = libc.syscall(444, 0, 0, 1)
    if abi < 0:
        raise RuntimeError('the kernel offers no Landlock: ' + errno.errorcode.get(ctypes.get_errno(), 'unknown error'))
    if abi < 3 or abi > 11:
        raise RuntimeError('unsupported Landlock ABI %d, 3 to 11 is required' % abi)

    class Ruleset(ctypes.Structure):
        _fields_ = [('handled_access_fs', ctypes.c_uint64)]

    class PathRule(ctypes.Structure):
        _pack_ = 1
        _fields_ = [('allowed_access', ctypes.c_uint64), ('parent_fd', ctypes.c_int32)]

    bits = 17 if abi >= 9 else 16 if abi >= 5 else 15
    ruleset = Ruleset((1 << bits) - 1)
    fd = libc.syscall(444, ctypes.byref(ruleset), ctypes.sizeof(ruleset), 0)
    if fd < 0:
        raise RuntimeError('Landlock ruleset')
    try:
        paths = [sysconfig.get_path('stdlib')] + libraries
        for path in paths:
            if not os.path.isabs(path) or path in ('/', '/etc', '/proc', '/data'):
                raise RuntimeError('invalid runtime path')
            flags = os.O_PATH | os.O_CLOEXEC
            parent = os.open(path, flags)
            try:
                access = (1 << 2) | ((1 << 3) if os.path.isdir(path) else 0)
                rule = PathRule(access, parent)
                if libc.syscall(445, fd, 1, ctypes.byref(rule), 0) != 0:
                    raise RuntimeError('Landlock path rule')
            finally:
                os.close(parent)
        if libc.syscall(446, fd, 0) != 0:
            raise RuntimeError('Landlock enforcement')
    finally:
        os.close(fd)


def isolate(libraries, sealed):
    if platform.machine() not in ('x86_64', 'aarch64'):
        raise RuntimeError('unsupported architecture')
    resource.setrlimit(resource.RLIMIT_CPU, (2, 2))
    resource.setrlimit(resource.RLIMIT_AS, (128 * 1024 * 1024, 128 * 1024 * 1024))
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    resource.setrlimit(resource.RLIMIT_NPROC, (1, 1))
    resource.setrlimit(resource.RLIMIT_NOFILE, (32, 32))
    resource.setrlimit(resource.RLIMIT_FSIZE, (0, 0))
    if sealed:
        preload()
    os.closerange(3, 1048576)
    os.environ.clear()
    libc = ctypes.CDLL(None, use_errno=True)
    seccomp = ctypes.CDLL('libseccomp.so.2', use_errno=True)
    if libc.prctl(38, 1, 0, 0, 0) != 0:
        raise RuntimeError('no_new_privs')
    if not sealed:
        restrict_files(libc, libraries)

    seccomp.seccomp_init.argtypes = [ctypes.c_uint32]
    seccomp.seccomp_init.restype = ctypes.c_void_p
    seccomp.seccomp_syscall_resolve_name.argtypes = [ctypes.c_char_p]
    seccomp.seccomp_syscall_resolve_name.restype = ctypes.c_int
    seccomp.seccomp_rule_add.argtypes = [ctypes.c_void_p, ctypes.c_uint32, ctypes.c_int, ctypes.c_uint]
    seccomp.seccomp_load.argtypes = [ctypes.c_void_p]
    seccomp.seccomp_release.argtypes = [ctypes.c_void_p]
    seccomp.seccomp_attr_set.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_uint32]
    policy = seccomp.seccomp_init(0x00050000 | errno.EPERM)
    if not policy:
        raise RuntimeError('seccomp allocation')
    allow = 0x7fff0000
    try:
        if sealed and seccomp.seccomp_attr_set(policy, 4, 1) != 0:
            raise RuntimeError('seccomp thread synchronisation')
        names = ('read write close lseek fstat mmap mmap2 mprotect munmap brk mremap madvise '
                 'rt_sigaction rt_sigprocmask rt_sigreturn sigaltstack clock_gettime clock_nanosleep '
                 'nanosleep getrandom getpid gettid getuid geteuid getgid getegid uname sysinfo '
                 'futex restart_syscall exit exit_group sched_yield getrlimit').split()
        if not sealed:
            names += 'newfstatat stat statx access faccessat faccessat2 readlink readlinkat getdents64 openat getcwd'.split()
        for name in names:
            number = seccomp.seccomp_syscall_resolve_name(name.encode())
            if number >= 0 and seccomp.seccomp_rule_add(policy, allow, number, 0) != 0:
                raise RuntimeError('seccomp rule')

        class Compare(ctypes.Structure):
            _fields_ = [('arg', ctypes.c_uint), ('op', ctypes.c_uint),
                        ('datum_a', ctypes.c_uint64), ('datum_b', ctypes.c_uint64)]

        seccomp.seccomp_rule_add_array.argtypes = [ctypes.c_void_p, ctypes.c_uint32, ctypes.c_int,
                                                  ctypes.c_uint, ctypes.POINTER(Compare)]
        for name, argument, value in [('prlimit64', 2, 0), ('fcntl', 1, 1), ('fcntl', 1, 3)]:
            number = seccomp.seccomp_syscall_resolve_name(name.encode())
            comparison = Compare(argument, 4, value, 0)
            if number >= 0 and seccomp.seccomp_rule_add_array(policy, allow, number, 1, ctypes.byref(comparison)) != 0:
                raise RuntimeError('seccomp constrained rule')
        if seccomp.seccomp_load(policy) != 0:
            raise RuntimeError('seccomp enforcement: ' + errno.errorcode.get(ctypes.get_errno(), 'unknown error'))
    finally:
        seccomp.seccomp_release(policy)


class Context(dict):
    def __getattr__(self, key):
        try:
            return self[key]
        except KeyError:
            raise AttributeError(key) from None
    def __setattr__(self, key, value):
        self[key] = value

def context(value):
    if isinstance(value, dict):
        return Context({k: context(v) for k, v in value.items()})
    if isinstance(value, list):
        return [context(v) for v in value]
    return value

try:
    request = json.load(sys.stdin)
except RecursionError:
    sys.exit(81)
sealed = request.get('sandbox') == 'sealed'
try:
    isolate(request['libraries'], sealed)
except BaseException as error:
    sys.stderr.write(str(error) if isinstance(error, RuntimeError) else 'isolation failed with ' + type(error).__name__)
    sys.exit(78)
print('{"started":true}', flush=True)
namespace = {'__name__': '__workflow__'}
try:
    local = context(request['context'])
    exec(compile(request['source'], '<workflow>', 'exec'), namespace)
    if request['phase'] == 'tool':
        response = {'value': namespace['run'](request['context'])}
    elif request['phase'] == 'execute':
        result = namespace.get('execute', lambda c: {'mode': 'continue'})(local)
        response = {'context': local, 'result': result if isinstance(result, dict) else {}}
    else:
        response = {'edge': namespace.get('traversal', lambda c: None)(local)}
    print(json.dumps(response, allow_nan=False, separators=(',', ':')))
except ModuleNotFoundError as error:
    if not sealed:
        sys.exit(1)
    sys.stderr.write('\n' + str(error.name))
    sys.exit(79)
except UnloadedEncoding as error:
    sys.stderr.write('\n' + str(error.encoding))
    sys.exit(80)
except BaseException:
    sys.exit(1)
