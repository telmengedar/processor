import compileall
import ctypes.util
import json
from pathlib import Path
import py_compile
import shutil
import subprocess
import sys
import sysconfig

root = Path('/runtime-root')
runtime = root / 'opt/processor-python'
(runtime / 'bin').mkdir(parents=True)
(runtime / 'lib').mkdir()
shutil.copy2(sys.executable, runtime / 'bin/python3', follow_symlinks=True)
stdlib = Path(sysconfig.get_path('stdlib'))
shutil.copytree(stdlib, runtime / 'lib' / stdlib.name,
                ignore=shutil.ignore_patterns('site-packages', '__pycache__', 'test', 'tests', 'ensurepip'))
if not compileall.compile_dir(runtime / 'lib' / stdlib.name, quiet=1, stripdir=str(root), prependdir='/',
                              invalidation_mode=py_compile.PycInvalidationMode.UNCHECKED_HASH):
    raise SystemExit('the standard library does not compile')
seccomp = ctypes.util.find_library('seccomp')
if not seccomp:
    raise SystemExit('libseccomp is required')
cache = subprocess.check_output(['ldconfig', '-p'], text=True)
seccomp_path = next(line.split(' => ')[1] for line in cache.splitlines() if seccomp in line)
files = [Path(sys.executable), Path(seccomp_path)] + list((stdlib / 'lib-dynload').glob('*.so'))
libraries = {str(Path(seccomp_path))}
for file in files:
    result = subprocess.run(['ldd', str(file)], text=True, capture_output=True, check=True)
    libraries.update(word for word in result.stdout.split() if word.startswith('/'))
paths = []
for library in sorted(libraries):
    path = Path(library)
    destination = runtime / 'lib' / path.name
    shutil.copy2(path, destination, follow_symlinks=True)
    paths.append('/opt/processor-python/lib/' + path.name)
    if path.name.startswith('ld-linux'):
        loader = root / path.relative_to('/')
        loader.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(path, loader, follow_symlinks=True)
(runtime / 'libraries.json').write_text(json.dumps(paths))
(runtime / 'versions.json').write_text(json.dumps({'python': sys.version.split()[0], 'libseccomp':
    subprocess.check_output(['dpkg-query', '-W', '-f=${Version}', 'libseccomp2'], text=True)}))
