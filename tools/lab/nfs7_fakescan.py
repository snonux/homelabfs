"""The NFS7 fakes answer only through the fixtures (task h65).

A scan of the window tests' Python syntax trees (the ast module). A fake
host may answer a command only with what nfs7_fixtures.py gives it: the
loader over the recorded real-host outputs (docs/lab/results/20261218-nfs7*/)
or one of its named fault-input helpers. A string or bytes constant that a
fake returns as a command's output anywhere else is a hand-written host
answer, and the scan reports it.

Where a fake's answer comes from (the sinks):

- a file of a fake's answer store, written by the test (write_text,
  write_bytes, write): the rig's fake directory, the window hosts' rec
  directory, or a file a host fake or a driver check reads ("$FAKE/x",
  "$T/x", T + '/x');
- the output of a shell fake (echo, printf), whether to stdout, stderr or
  into its answer store; a log redirect ("$FAKE/calls", *.log) is not output;
- the output of a Python fake program (out, print, sys.stdout.write,
  sys.stderr.write).

What a sink may hold: names, attributes of nfs7_fixtures (fx), and calls.
A selector is not an answer: a positional str constant, name or path given
to an fx function (fx.section(s, 'vm list'), fx.snapshot(phase),
fx.NOT_RECORDED['udevadm (pinned)']), the first argument of .get, the
arguments of str methods that only select (split, strip, startswith, ...)
and of open, Path, int and mkdtemp, and a call of a function of the same
file (its parameters are followed to this call). Everything else is data
and must not hold a letter or digit once its %-placeholders are removed
('\\n' and '%s: %s' are formatting): a list, dict or tuple element (also
inside an fx call), keyword text (fx.mountinfo_pin(m, server='...')), a
.get default, the arguments of any other call (textwrap.dedent,
base64.b64decode, json.dumps), either side of str.replace, a joined,
concatenated or f-string part, what fx's generic editors vary, _put, _add,
_sub, _line and render insert. Names are followed to their assignments
(nearest binding first), loop targets, function parameters (to every call
of that function), self.attr assignments in the class, and across modules:
module.NAME and `from module import NAME` resolve in the scanned or local
modules; a name from a non-stdlib module the scan cannot read that reaches
a sink is reported. A call of a function of the same (or an imported)
module is followed into its return values.

The chain harness's bookkeeping (B7, test_nfs7_chain) is not a host
answer: the step being run, the hosts' state label and the state the
recorded answers belong to. It lives only in the files HARNESS_FILES under
$T/harness/ (HARNESS_DIR), never in a fake's answer store. A write to
another name under harness/ is reported. In return, the scan checks that
no fake hands harness content to a host command: a Python fake must not
print a harness read (or a name bound to one), nor write it anywhere but
harness/ or a log, nor name a harness path outside open() and
os.path.exists(); a shell fake
must not print a harness read ($(cat "$T/harness/x") or a variable set
from one) except into harness/ or a log, nor use a harness path other
than in $(cat ...), a test -e or as a redirect target (no cat to stdout,
no cp).

Not host answers, so not scanned (each by command name): HomelabFS's own
programs, whose protocol no recording holds (W6-W8 never ran): the
homelabfs binary stubs (OWN_PROGRAMS), the driver functions that call
nfs7-serve.sh and nfs7-client.sh (OWN_FUNCTIONS), and the branches of the
fake ssh that answer for an own tool (OWN_TOOLS).
"""
from pathlib import Path
import ast
import fnmatch
import re
import shlex
import sys

# HomelabFS's own tools: a fake-ssh branch that tests for one answers for it.
OWN_TOOLS = ('nfs7-serve.sh', 'nfs7-client.sh', 'nfs7-client.py', 'nfs7-rocky.sh', 'nfs7-net.sh', 'homelabfs.bin',
             '-test.list', '-test.run')
# Shell functions of the driver (and the rehearsal's c_workload) that wrap
# nfs7-serve.sh and nfs7-client.sh.
OWN_FUNCTIONS = ('serve', 'client', 'workload', 'c_workload')
# Python fake programs that stand for the homelabfs binary.
OWN_PROGRAMS = ('HOMELABFS', 'STUB')
# Methods whose receiver and arguments are text that ends up in the result.
DATA_METHODS = ('replace', 'format', 'join', 'sub', 'subn', 'ljust', 'rjust', 'center', 'zfill', 'encode', 'decode')
DATA_CALLS = ('str', 'bytes', 'repr', 'format')
# nfs7_fixtures' generic text editors: what their lists, dicts and keywords
# put into an answer is data. Every other fx function is a named helper whose
# arguments select what it builds.
FX_TEXT_EDITORS = ('vary', '_put', '_add', '_sub', '_line', 'render')
FIXTURES = 'nfs7_fixtures'
# Methods whose arguments only select (separators, prefixes, counts), and
# calls whose arguments are paths or numbers; .get selects by its first
# argument only (its default is an answer). Any other call's arguments are data.
SELECTOR_METHODS = ('split', 'rsplit', 'strip', 'lstrip', 'rstrip', 'startswith', 'endswith', 'index', 'find',
                    'rfind', 'count', 'partition', 'rpartition', 'splitlines', 'read_text', 'read_bytes', 'read',
                    'removeprefix', 'removesuffix')
SELECTOR_CALLS = ('open', 'Path', 'int', 'len', 'range', 'float', 'mkdtemp')
FMT = re.compile(r'%(?:\(\w+\))?[-#0 +]*\d*(?:\.\d+)?[sdifrxXc%]|\{\d*\}|\\[nt0]')
STORE_DIRS = ('fake', 'rec')
LOG_TARGET = re.compile(r'(^|/)(calls|ssh|[\w.-]*\.log)$')
SHELL_VAR = re.compile(r'\$(\w+|\{[^}]*\}|[*@#?$!0-9])')
FAKE_PATH = re.compile(r'"?\$\{?(?:FAKE|T|HFS_TEST_T)\}?/([^"\s;)|&]+)"?')
NOT_A_READ = re.compile(r'(>>?|<<?|\btest\s+-\w|\[\s+-\w|\b(?:rm|touch|mkdir|mv)(?:\s+-\w+)*)\s*$')
FAKE_DICT = re.compile(r'(?i)(fakes?|^common)$')
# The chain harness's bookkeeping files (see the module docstring): their
# only directory and their only names.
HARNESS_DIR = 'harness'
HARNESS_FILES = ('start', 'state', 'step')
HARNESS_READ = re.compile(r'\$\(cat\s+"?\$\{?(?:FAKE|T|HFS_TEST_T)\}?/harness/[^"\s;)]*"?\s*\)')
HARNESS_SHELL = re.compile(r'\$\{?(?:FAKE|T|HFS_TEST_T)\}?/harness/')


def is_harness(value):
    """True if the path text VALUE lies in the harness directory."""
    return isinstance(value, str) and (value == HARNESS_DIR or value.startswith(HARNESS_DIR + '/')
                                       or '/%s/' % HARNESS_DIR in value or value.endswith('/' + HARNESS_DIR))


def shell_harness_problems(text):
    """Where shell TEXT hands harness content to a host command (see the
    module docstring): (line, why)."""
    taint = set(re.findall(r'(\w+)=' + HARNESS_READ.pattern, text))
    bad = []
    for line in text.splitlines():
        for seg in re.split(r'\s(?:;;|;|&&|\|\||\|)\s|;\s', line):
            had = bool(HARNESS_READ.search(seg)) or any(re.search(r'\$\{?%s\}?(?!\w)' % v, seg) for v in taint)
            rest = HARNESS_READ.sub('', seg)
            target = re.search(r'>>?\s*"?([^"\s;]+)"?\s*$', rest)
            tpath = target.group(1) if target else ''
            if target:
                rest = rest[:target.start()]
                h = HARNESS_SHELL.search(tpath)
                if h and tpath[h.end():].strip('"') not in HARNESS_FILES:
                    bad.append((line, 'writes a harness file not in HARNESS_FILES'))
            if HARNESS_SHELL.search(rest) and not re.match(r'\s*(?:if\s+|then\s+)?(?:\[|test)\s+-e\s', rest):
                bad.append((line, 'uses a harness file other than to read it into a value'))
            if had and re.search(r'(?:^|\s|\))(?:echo|printf|cat)(?:\s|$)', rest):
                if not (HARNESS_SHELL.search(tpath) or LOG_TARGET.search(tpath.strip('"'))):
                    bad.append((line, 'prints harness content'))
    return bad


def answer_text(value):
    """True if VALUE (str or bytes) holds a letter or digit once its
    formatting (%-placeholders, \\n) is removed."""
    if isinstance(value, bytes):
        value = value.decode('latin-1')
    return bool(re.search(r'[A-Za-z0-9]', FMT.sub('', value)))


def _shell_literal(word):
    """WORD with its expansions removed: what of it is literal text."""
    out, i = [], 0
    while i < len(word):
        if word.startswith('$(', i):
            depth, j = 0, i + 1
            while j < len(word):
                depth += {'(': 1, ')': -1}.get(word[j], 0)
                if depth == 0:
                    break
                j += 1
            i = j + 1
            continue
        m = SHELL_VAR.match(word, i)
        if m:
            i = m.end()
            continue
        out.append(word[i])
        i += 1
    return ''.join(out)


def _substitutions(text):
    """The insides of every $(...) in TEXT (nested ones too)."""
    out, i = [], 0
    while True:
        i = text.find('$(', i)
        if i < 0:
            return out
        depth, j = 0, i + 1
        while j < len(text):
            depth += {'(': 1, ')': -1}.get(text[j], 0)
            if depth == 0:
                break
            j += 1
        inner = text[i + 2:j]
        out.append(inner)
        out.extend(_substitutions(inner))
        i = j + 1


def shell_outputs(text):
    """Literal text a shell fake prints: (line, literal) for each echo or
    printf that writes literal text somewhere other than a log."""
    bad = []
    for line in text.splitlines():
        # A harness read is a value (shell_harness_problems checks where it goes).
        for part in [HARNESS_READ.sub('$HARNESS', line)] + _substitutions(line):
            part = re.sub(r'(?<![\w$])\d+(?=>)', '', part)  # fd numbers: 2>x, >&2 stay redirects
            try:
                lex = shlex.shlex(part, posix=False, punctuation_chars=';&|()<>')
                lex.whitespace_split = True
                toks = list(lex)
            except ValueError:
                toks = part.split()
            cmd = []
            for t in toks + [';']:
                if t in (';', ';;', '&', '&&', '|', '||', '(', ')', '{', '}'):
                    bad.extend(_echo_problem(line, cmd))
                    cmd = []
                else:
                    cmd.append(t)
    return bad


def _echo_problem(line, cmd):
    """(line, literal) if CMD (one simple command's tokens) is an echo or
    printf that writes literal text anywhere but a log."""
    if not cmd or cmd[0] not in ('echo', 'printf'):
        return []
    words, i = [], 1
    while i < len(cmd):
        t = cmd[i]
        if t in ('>', '>>', '>&', '>>&', '<', '&>', '&>>'):
            target = cmd[i + 1] if i + 1 < len(cmd) else ''
            plain = _shell_literal(target.strip('"\'')).rstrip('/')
            if not (t.endswith('&') or target.startswith('&')) and LOG_TARGET.search(plain):
                return []  # a log line, not an answer
            if not (t.endswith('&') or target.startswith('&')) and HARNESS_SHELL.search(target):
                return []  # the harness's bookkeeping, not an answer (shell_harness_problems checks the name)
            i += 2
            continue
        words.append(t)
        i += 1
    lit = ' '.join(_shell_literal(w.strip('"\'')) for w in words if not w.startswith('-') or len(words) == 1)
    return [(line.strip(), lit)] if answer_text(lit) else []


def shell_reads(text):
    """Names of $FAKE/$T files whose content TEXT reads ($x as *)."""
    out = set()
    for m in FAKE_PATH.finditer(text):
        if NOT_A_READ.search(text[max(0, m.start() - 24):m.start()]):
            continue
        name = SHELL_VAR.sub('*', m.group(1)).rstrip('/')
        if not is_harness(name):
            out.add(name)
    return out


def shell_functions(text):
    """(function name or None, line) for each line of a shell TEXT."""
    out, cur = [], None
    for line in text.splitlines():
        m = re.match(r'\s*(\w+)\s*\(\)\s*\{(.*)$', line)
        if m:
            rest = m.group(2).strip()
            if rest.endswith('}'):
                out.append((m.group(1), rest[:-1]))
                continue
            cur = m.group(1)
            out.append((cur, rest))
            continue
        if cur and line.strip() == '}':
            cur = None
            continue
        out.append((cur, line))
    return out


class Module:
    """One parsed source (a test file or an embedded Python fake)."""

    def __init__(self, tree, name, base_line=0):
        self.tree, self.name, self.base = tree, name, base_line
        self.parent = {}
        for n in ast.walk(tree):
            for c in ast.iter_child_nodes(n):
                self.parent[c] = n
        self.functions = {}
        self.modules = {}    # alias -> module name (import X as A)
        self.imported = {}   # name -> (module name, attribute) (from X import Y as Z)
        for n in ast.walk(tree):
            if isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef)):
                self.functions.setdefault(n.name, []).append(n)
            elif isinstance(n, ast.Import):
                for a in n.names:
                    self.modules[a.asname or a.name.split('.')[0]] = a.name if a.asname else a.name.split('.')[0]
            elif isinstance(n, ast.ImportFrom) and n.module:
                for a in n.names:
                    self.imported[a.asname or a.name] = (n.module, a.name)

    def line(self, node):
        return self.base + getattr(node, 'lineno', 0)

    def scope(self, node):
        n = self.parent.get(node)
        while n is not None and not isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef, ast.Lambda, ast.Module)):
            n = self.parent.get(n)
        return n if n is not None else self.tree

    def in_scope(self, scope):
        """The nodes of SCOPE, not those of functions nested in it."""
        todo = list(ast.iter_child_nodes(scope))
        while todo:
            n = todo.pop()
            yield n
            if not isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef, ast.Lambda, ast.ClassDef)):
                todo.extend(ast.iter_child_nodes(n))
            elif isinstance(n, ast.ClassDef):
                todo.extend(n.body)


def _match(target, value, name):
    """The parts of VALUE that NAME gets when TARGET = VALUE."""
    if isinstance(target, ast.Name):
        return [value] if target.id == name else []
    if isinstance(target, ast.Starred):
        return _match(target.value, value, name)
    if isinstance(target, (ast.Tuple, ast.List)):
        if not any(isinstance(n, ast.Name) and n.id == name for n in ast.walk(target)):
            return []
        if isinstance(value, (ast.Tuple, ast.List)) and len(value.elts) == len(target.elts) \
                and not any(isinstance(e, ast.Starred) for e in target.elts):
            return [p for t, v in zip(target.elts, value.elts) for p in _match(t, v, name)]
        return [value]
    return []


class Scanner:
    def __init__(self, paths, skip=()):
        """Scan PATHS; constants assigned to a name in SKIP (the scan's own
        probe) are not fakes."""
        self.paths = [Path(p) for p in paths]
        self.skip = set(skip)
        self.dirs = sorted({p.parent for p in self.paths})
        self.extra = {}      # modules read only to resolve names (not scanned for sinks)
        self.mods = {}
        self.reads = set()
        self.fakes = []      # (module, constant node, text, own, body) for shell fakes
        self.pyfakes = []    # (module, constant node, embedded module, own)
        for p in self.paths:
            m = Module(ast.parse(p.read_text()), p.name)
            self.mods[p.name] = m
            self._find_fakes(m)
        for m, node, text, own, body in self.fakes:
            for fn, line in shell_functions(text):
                if not own and fn not in OWN_FUNCTIONS and (fn or not body):
                    self.reads |= shell_reads(line)
        for m, node, sub, own in self.pyfakes:
            if not own:
                self.reads |= self._py_reads(sub)
        for m in self.mods.values():  # harness bodies: the driver's checks read "$T/x"
            for n in ast.walk(m.tree):
                if isinstance(n, ast.Constant) and isinstance(n.value, str) and '$T/' in n.value \
                        and id(n) not in self._fake_ids:
                    for fn, line in shell_functions(n.value):
                        if fn not in OWN_FUNCTIONS:
                            self.reads |= shell_reads(line)

    # -- finding the fakes -------------------------------------------------

    def _owner(self, m, node):
        """The assignment name or fake-dict key NODE is the value (or part) of."""
        n, key = node, None
        while n in m.parent:
            p = m.parent[n]
            if isinstance(p, ast.Dict) and n in p.values:
                k = p.keys[p.values.index(n)]
                key = k.value if isinstance(k, ast.Constant) else key
            if isinstance(p, (ast.Assign, ast.AnnAssign)):
                tgt = p.targets[0] if isinstance(p, ast.Assign) else p.target
                if isinstance(tgt, ast.Subscript):
                    base = tgt.value.id if isinstance(tgt.value, ast.Name) else ''
                    sl = tgt.slice.value if isinstance(tgt.slice, ast.Constant) else None
                    return base, sl
                return (tgt.id if isinstance(tgt, ast.Name) else ''), key
            if isinstance(p, (ast.stmt,)):
                return '', key
            n = p
        return '', key

    def _find_fakes(self, m):
        self._fake_ids = getattr(self, '_fake_ids', set())
        for n in ast.walk(m.tree):
            if not (isinstance(n, ast.Constant) and isinstance(n.value, str)):
                continue
            v = n.value
            var, key = self._owner(m, n)
            if var in self.skip:
                continue
            in_dict = bool(FAKE_DICT.search(var or ''))
            if v.startswith('#!') and 'python' in v.split('\n', 1)[0].lower() or v.startswith('#!PYTHON'):
                src = v.split('\n', 1)[1] if '\n' in v else ''
                try:
                    sub = Module(ast.parse(src), '%s:%s' % (m.name, var or key), m.line(n))
                except SyntaxError:
                    continue
                self.pyfakes.append((m, n, sub, var in OWN_PROGRAMS or key in ('homelabfs',)))
                self._fake_ids.add(id(n))
            elif v.startswith('#!') or '$FAKE' in v or in_dict:
                self.fakes.append((m, n, v, key == 'homelabfs', False))
                self._fake_ids.add(id(n))
            elif re.search(r'(?m)^\s*\w+\s*\(\)\s*\{', v):
                # Shell functions defined in a harness body fake the driver's own.
                self.fakes.append((m, n, v, False, True))
                self._fake_ids.add(id(n))

    def _py_reads(self, sub):
        out = set()
        for n in ast.walk(sub.tree):
            if isinstance(n, ast.Call) and isinstance(n.func, ast.Name) and n.func.id in ('open', 'rec') and n.args:
                mode = n.args[1].value if len(n.args) > 1 and isinstance(n.args[1], ast.Constant) else 'r'
                if 'r' not in mode:
                    continue
                parts = [c.value for c in ast.walk(n.args[0]) if isinstance(c, ast.Constant) and isinstance(c.value, str)]
                if parts and is_harness(parts[-1].strip('/')):
                    continue
                if parts:
                    out.add(parts[-1].strip('/') + ('*' if not isinstance(n.args[0], ast.Constant)
                                                   and not isinstance(getattr(n.args[0], 'right', None), ast.Constant) else ''))
        return out

    # -- following names ---------------------------------------------------

    def bindings(self, m, name_node, seen):
        """Expressions NAME_NODE (a Name) may hold, as (module, expr): from
        the nearest binding before it (an assignment earlier in its block,
        its loop, its with), else from every binding in its scope."""
        name = name_node.id
        near = self._nearest(m, name_node, seen)
        if near is not None:
            return near
        scope = m.scope(name_node)
        while True:
            found = list(self._bindings_in(m, scope, name, seen))
            if found or isinstance(scope, ast.Module):
                return found
            scope = m.scope(scope)

    def _nearest(self, m, node, seen):
        name, n = node.id, node
        binds = lambda t: any(isinstance(x, ast.Name) and x.id == name for x in ast.walk(t))  # noqa: E731
        while n in m.parent:
            p = m.parent[n]
            if isinstance(p, (ast.FunctionDef, ast.AsyncFunctionDef, ast.Lambda, ast.ClassDef, ast.Module)):
                return None
            if isinstance(p, ast.For) and n is not p.iter and binds(p.target):
                return [(m, v) for el in self.elements(m, p.iter, seen) for v in _match(p.target, el, name)]
            if isinstance(p, (ast.ListComp, ast.SetComp, ast.GeneratorExp, ast.DictComp)):
                for g in p.generators:
                    if g is not n and binds(g.target):
                        return [(m, v) for el in self.elements(m, g.iter, seen) for v in _match(g.target, el, name)]
            if isinstance(p, ast.With):
                for it in p.items:
                    if it.optional_vars is not None and binds(it.optional_vars):
                        return [(m, v) for v in _match(it.optional_vars, it.context_expr, name)]
            for field in ('body', 'orelse', 'finalbody'):
                lst = getattr(p, field, None)
                if isinstance(lst, list) and n in lst:
                    for st in reversed(lst[:lst.index(n)]):
                        if isinstance(st, ast.Assign) and any(binds(t) for t in st.targets):
                            return [(m, v) for t in st.targets for v in _match(t, st.value, name)]
                        if isinstance(st, (ast.AnnAssign, ast.AugAssign)) and binds(st.target):
                            return None
                        if any(isinstance(x, ast.Name) and x.id == name and isinstance(x.ctx, ast.Store)
                               for x in ast.walk(st)):
                            return None  # bound inside an earlier block: every binding
            n = p
        return None

    def _bindings_in(self, m, scope, name, seen):
        if isinstance(scope, (ast.FunctionDef, ast.AsyncFunctionDef, ast.Lambda)):
            args = scope.args
            params = [a.arg for a in args.posonlyargs + args.args]
            if name in params or name in [a.arg for a in args.kwonlyargs] or \
                    (args.kwarg and args.kwarg.arg == name) or (args.vararg and args.vararg.arg == name):
                if not isinstance(scope, ast.Lambda):
                    yield from self._call_sites(m, scope, name, seen)
                return
        for n in m.in_scope(scope):
            if isinstance(n, ast.Assign):
                for t in n.targets:
                    for v in _match(t, n.value, name):
                        yield m, v
            elif isinstance(n, (ast.AnnAssign, ast.AugAssign)) and n.value is not None:
                for v in _match(n.target, n.value, name):
                    yield m, v
            elif isinstance(n, (ast.For, ast.comprehension)):
                if any(isinstance(x, ast.Name) and x.id == name for x in ast.walk(n.target)):
                    for el in self.elements(m, n.iter, seen):
                        for v in _match(n.target, el, name):
                            yield m, v
            elif isinstance(n, ast.withitem) and n.optional_vars is not None:
                for v in _match(n.optional_vars, n.context_expr, name):
                    yield m, v
            elif isinstance(n, ast.NamedExpr) and n.target.id == name:
                yield m, n.value

    def _call_sites(self, m, fn, name, seen):
        args = fn.args
        pos = [a.arg for a in args.posonlyargs + args.args]
        method = bool(pos) and pos[0] in ('self', 'cls')
        defaults = dict(zip(pos[len(pos) - len(args.defaults):], args.defaults))
        defaults.update({a.arg: d for a, d in zip(args.kwonlyargs, args.kw_defaults) if d is not None})
        if name in defaults:
            yield m, defaults[name]
        for n in ast.walk(m.tree):
            if not isinstance(n, ast.Call):
                continue
            f = n.func
            called = f.id if isinstance(f, ast.Name) else f.attr if isinstance(f, ast.Attribute) else None
            if called != fn.name:
                continue
            if args.kwarg and args.kwarg.arg == name:
                for k in n.keywords:
                    yield m, k.value
                continue
            if name in pos:
                i = pos.index(name) - (1 if method and isinstance(f, ast.Attribute) else 0)
                if 0 <= i < len(n.args) and not any(isinstance(a, ast.Starred) for a in n.args[:i + 1]):
                    yield m, n.args[i]
            for k in n.keywords:
                if k.arg == name:
                    yield m, k.value

    def elements(self, m, it, seen):
        """The items a for loop over IT takes."""
        if isinstance(it, (ast.List, ast.Tuple, ast.Set)):
            return list(it.elts)
        if isinstance(it, ast.Dict):
            return [k for k in it.keys if k is not None]
        if isinstance(it, ast.Name):
            key = ('el', id(it))
            if key in seen:
                return []
            seen = seen | {key}
            out = []
            for mm, v in self.bindings(m, it, seen):
                out.extend(self.elements(mm, v, seen))
            return out or [it]
        if isinstance(it, ast.Call):
            f = it.func
            if isinstance(f, ast.Attribute) and f.attr in ('items', 'values', 'keys') and not it.args:
                dicts = self.dicts(m, f.value, seen)
                if dicts:
                    pairs = [(k, v) for d in dicts for k, v in d]
                    if f.attr == 'items':
                        return [ast.Tuple(elts=[k if k is not None else ast.Constant(None), v], ctx=ast.Load())
                                for k, v in pairs]
                    return [v if f.attr == 'values' else k for k, v in pairs]
            if isinstance(f, ast.Name) and f.id in ('sorted', 'list', 'tuple', 'reversed', 'set') and it.args:
                return self.elements(m, it.args[0], seen)
            if isinstance(f, ast.Name) and f.id == 'enumerate' and it.args:
                return [ast.Tuple(elts=[ast.Constant(0), e], ctx=ast.Load()) for e in self.elements(m, it.args[0], seen)]
            if isinstance(f, ast.Name) and f.id == 'zip':
                cols = [self.elements(m, a, seen) for a in it.args]
                return [ast.Tuple(elts=list(r), ctx=ast.Load()) for r in zip(*cols)]
        return [it]

    def dicts(self, m, expr, seen):
        """(key, value) pairs of the dict literals EXPR may be, with the
        values later stored by subscript."""
        out = []
        if isinstance(expr, ast.Dict):
            return [list(zip(expr.keys, expr.values))]
        if isinstance(expr, ast.Call) and isinstance(expr.func, ast.Name) and expr.func.id == 'dict':
            pairs = [(ast.Constant(k.arg), k.value) for k in expr.keywords if k.arg]
            for a in expr.args:
                for d in self.dicts(m, a, seen):
                    pairs.extend(d)
            return [pairs]
        if isinstance(expr, ast.Name):
            key = ('d', id(expr))
            if key in seen:
                return []
            seen = seen | {key}
            for mm, v in self.bindings(m, expr, seen):
                out.extend(self.dicts(mm, v, seen))
            scope = m.scope(expr)
            while True:
                for n in m.in_scope(scope):
                    if isinstance(n, ast.Assign):
                        for t in n.targets:
                            if isinstance(t, ast.Subscript) and isinstance(t.value, ast.Name) and t.value.id == expr.id:
                                out.append([(t.slice, n.value)])
                if isinstance(scope, ast.Module):
                    break
                scope = m.scope(scope)
        return out

    # -- other modules -------------------------------------------------------

    def module(self, name):
        """The Module NAME refers to: FIXTURES for nfs7_fixtures, a scanned or
        local (same directory) module, or None (one the scan cannot read)."""
        if name == FIXTURES:
            return FIXTURES
        if name + '.py' in self.mods:
            return self.mods[name + '.py']
        if name not in self.extra:
            self.extra[name] = None
            for d in self.dirs:
                f = d / (name + '.py')
                if f.is_file() and name != 'nfs7_fakescan':
                    self.extra[name] = Module(ast.parse(f.read_text()), f.name)
                    break
        return self.extra[name]

    def is_fx(self, m, e):
        """True if E names the nfs7_fixtures module."""
        return isinstance(e, ast.Name) and m.modules.get(e.id) == FIXTURES and \
            not any(isinstance(x, ast.Name) and x.id == e.id for x in [])

    def module_attr(self, mod, attr, m, node, data, seen):
        """Check ATTR of module MOD (a name), used at NODE of M."""
        mm = self.module(mod)
        if mm == FIXTURES:
            return []
        if mm is None:
            if not data or mod.split('.')[0] in sys.stdlib_module_names:
                return []  # a path, or a runtime value (sys.argv, os.environ)
            return [(m.name, m.line(node), '%s.%s (a module the scan cannot read)' % (mod, attr))]
        key = ('mod', mm.name, attr, data)
        if key in seen:
            return []
        seen = seen | {key}
        found = list(self._bindings_in(mm, mm.tree, attr, seen))
        if not found and attr in mm.imported:
            return self.module_attr(*mm.imported[attr], mm, node, data, seen) if mm.imported[attr][0] else []
        return [p for m2, v in found for p in self.check(m2, v, data, seen)]

    def self_attr(self, m, e, data, seen):
        """Check what self.ATTR (E) is assigned anywhere in its class."""
        n = e
        while n in m.parent and not isinstance(n, ast.ClassDef):
            n = m.parent[n]
        if not isinstance(n, ast.ClassDef):
            return []
        out = []
        for x in ast.walk(n):
            if isinstance(x, ast.Assign):
                for t in x.targets:
                    if isinstance(t, ast.Attribute) and t.attr == e.attr and isinstance(t.value, ast.Name) \
                            and t.value.id in ('self', 'cls'):
                        out += self.check(m, x.value, data, seen)
        return out

    # -- checking an expression --------------------------------------------

    def check(self, m, e, data=True, seen=frozenset()):
        """Constants in E that a fake would return as a host answer:
        [(module name, line, value)]."""
        key = (id(e), data)
        if key in seen:
            return []
        seen = seen | {key}
        c = lambda x, d=True: self.check(m, x, d, seen)  # noqa: E731
        if isinstance(e, ast.Constant):
            if data and isinstance(e.value, (str, bytes)) and answer_text(e.value):
                return [(m.name, m.line(e), e.value)]
            return []
        if isinstance(e, ast.JoinedStr):
            return [p for v in e.values for p in c(v.value if isinstance(v, ast.FormattedValue) else v, data)]
        if isinstance(e, ast.Name):
            found = self.bindings(m, e, seen)
            if not found and e.id in m.imported:
                return self.module_attr(*m.imported[e.id], m, e, data, seen)
            return [p for mm, v in found for p in self.check(mm, v, data, seen)]
        if isinstance(e, ast.Attribute):
            base = e.value
            if isinstance(base, ast.Name) and base.id in m.modules and not self.bindings(m, base, seen):
                return self.module_attr(m.modules[base.id], e.attr, m, e, data, seen)
            if isinstance(base, ast.Name) and base.id in ('self', 'cls'):
                return self.self_attr(m, e, data, seen)
            return c(base, False)
        if isinstance(e, ast.Subscript):
            dicts = self.dicts(m, e.value, seen) if isinstance(e.value, ast.Name) else []
            if dicts:
                return [p for d in dicts for _, v in d for p in c(v, data)]
            return c(e.value, data)
        if isinstance(e, ast.Call):
            return self._check_call(m, e, data, seen)
        if isinstance(e, ast.BinOp):
            if isinstance(e.op, ast.Div):
                return c(e.left, False) + c(e.right, False)
            return c(e.left, data) + c(e.right, data)
        if isinstance(e, ast.BoolOp):
            return [p for v in e.values for p in c(v, data)]
        if isinstance(e, ast.IfExp):
            return c(e.body, data) + c(e.orelse, data)
        if isinstance(e, (ast.List, ast.Tuple, ast.Set)):
            return [p for v in e.elts for p in c(v)]
        if isinstance(e, ast.Dict):
            return [p for v in e.values for p in c(v)] + [p for k in e.keys if k is not None for p in c(k, False)]
        if isinstance(e, (ast.ListComp, ast.SetComp, ast.GeneratorExp)):
            return c(e.elt, data) + [p for g in e.generators for p in c(g.iter, data)]
        if isinstance(e, ast.DictComp):
            return c(e.value, data) + [p for g in e.generators for p in c(g.iter, data)]
        if isinstance(e, ast.Starred):
            return c(e.value, data)
        return []

    def _check_call(self, m, e, data, seen):
        c = lambda x, d=True: self.check(m, x, d, seen)  # noqa: E731
        f = e.func
        if not data:
            return []  # a call in a path or key: its value names a file, not an answer
        out, select, first = [], False, 0
        if isinstance(f, ast.Attribute) and isinstance(f.value, ast.Name) and f.value.id in m.modules \
                and not self.bindings(m, f.value, seen):
            mm = self.module(m.modules[f.value.id])
            if mm == FIXTURES:
                return self._fx_call(m, e, seen)
            if isinstance(mm, Module) and f.attr in mm.functions:
                out += self._returns(mm, f.attr, seen)  # another module's helper: its returns
            select = f.attr in SELECTOR_CALLS
        elif isinstance(f, ast.Attribute):
            if f.attr in DATA_METHODS:
                return c(f.value) + [p for a in e.args for p in c(a)] + [p for k in e.keywords for p in c(k.value)]
            out += c(f.value, data)
            select = f.attr in SELECTOR_METHODS
            first = 1 if f.attr == 'get' else 0
            if f.attr in m.functions and isinstance(f.value, ast.Name) and f.value.id in ('self', 'cls'):
                out += self._returns(m, f.attr, seen)
                select = True  # its parameters are followed to this call
        elif isinstance(f, ast.Name):
            if f.id in m.functions:
                out += self._returns(m, f.id, seen)
                select = True
            elif f.id in m.imported:
                mm = self.module(m.imported[f.id][0])
                if mm == FIXTURES:
                    return self._fx_call(m, e, seen)
                if isinstance(mm, Module) and m.imported[f.id][1] in mm.functions:
                    out += self._returns(mm, m.imported[f.id][1], seen)
            select = select or f.id in SELECTOR_CALLS
        else:
            out += c(f, data)
        for i, a in enumerate(e.args):
            sel = select or i < first
            out += c(a, not sel) if not isinstance(a, (ast.List, ast.Tuple, ast.Set, ast.Dict)) else c(a)
        for k in e.keywords:
            out += c(k.value)
        return out

    def _fx_call(self, m, e, seen):
        """A call of an nfs7_fixtures function. A positional str constant or
        name (followed: what it holds is checked as a key), or a path built
        from constants and names, selects (a phase, a key, a section or file
        name, a path); everything else is data: lists, dicts, tuples,
        keyword text, a generic editor's insertions."""
        c = lambda x, d=True: self.check(m, x, d, seen)  # noqa: E731
        out = []
        for a in e.args:
            if isinstance(a, (ast.Constant, ast.Name, ast.Attribute)) or isinstance(a, ast.BinOp) \
                    and isinstance(a.op, (ast.Mod, ast.Add, ast.Div)) and isinstance(a.left, ast.Constant):
                out += c(a, False)
            else:
                out += c(a)
        for k in e.keywords:
            out += c(k.value)
        return out

    def _returns(self, m, name, seen):
        out = []
        for fn in m.functions.get(name, []):
            for n in m.in_scope(fn):
                if isinstance(n, ast.Return) and n.value is not None:
                    out += self.check(m, n.value, True, seen)
        return out

    # -- the sinks ------------------------------------------------------------

    def target_names(self, m, e, seen=frozenset()):
        """(store, names): whether path E is in a fake's answer store
        directory, and the name patterns its last component may have."""
        if id(e) in seen:
            return False, {'*'}
        seen = seen | {id(e)}
        if isinstance(e, ast.Constant) and isinstance(e.value, str):
            return False, {e.value.rstrip('/').rsplit('/', 1)[-1]}
        if isinstance(e, ast.Name):
            store = e.id in STORE_DIRS
            names = set()
            for mm, v in self.bindings(m, e, seen):
                s, n = self.target_names(mm, v, seen)
                store, names = store or s, names | n
            return store, names or {'*'}
        if isinstance(e, ast.Attribute):
            s, _ = self.target_names(m, e.value, seen)
            return s or e.attr in STORE_DIRS, {'*'}
        if isinstance(e, ast.BinOp) and isinstance(e.op, ast.Div):
            s1, _ = self.target_names(m, e.left, seen)
            s2, n = self.target_names(m, e.right, seen)
            return s1 or s2, n
        if isinstance(e, ast.BinOp) and isinstance(e.op, (ast.Add, ast.Mod)):
            s1, n1 = self.target_names(m, e.left, seen)
            s2, n2 = self.target_names(m, e.right, seen)
            if isinstance(e.op, ast.Mod):
                return s1, {re.sub(r'%\w', '*', x) for x in n1}
            if isinstance(e.right, ast.Constant) and '/' in str(e.right.value):
                return s1 or s2, n2
            return s1 or s2, {a + b for a in n1 for b in n2}
        if isinstance(e, ast.Call):
            f = e.func
            if isinstance(f, ast.Attribute) and f.attr in ('path', 'joinpath') and e.args:
                return False, self.target_names(m, e.args[-1], seen)[1]
            stores = [self.target_names(m, a, seen)[0] for a in e.args]
            if isinstance(f, ast.Attribute):
                stores.append(self.target_names(m, f.value, seen)[0])
            return any(stores), {'*'}
        return False, {'*'}

    def is_program(self, m, e, seen=frozenset()):
        """True if path E lies in a bin directory (a fake program, not an answer)."""
        if id(e) in seen:
            return False
        seen = seen | {id(e)}
        for x in ast.walk(e):
            if isinstance(x, ast.Constant) and isinstance(x.value, str) and re.search(r'(^|[/-])bin(/|$)', x.value):
                return True
            if isinstance(x, ast.Attribute) and x.attr in ('bin', 'fakebin'):
                return True
            if isinstance(x, ast.Name) and x.id in ('bin', 'fakebin'):
                return True
            if isinstance(x, ast.Name) and isinstance(x.ctx, ast.Load) and x is not e:
                if any(self.is_program(mm, v, seen) for mm, v in self.bindings(m, x, seen)):
                    return True
        if isinstance(e, ast.Name):
            return any(self.is_program(mm, v, seen) for mm, v in self.bindings(m, e, seen))
        return False

    def is_store(self, m, target):
        if self.is_program(m, target):
            return False
        store, names = self.target_names(m, target)
        if store:
            return True
        return any(n != '*' and (fnmatch.fnmatch(n, r) or fnmatch.fnmatch(r, n)) for n in names for r in self.reads)

    def writes(self, m):
        """(target, content) of every write in M."""
        for n in ast.walk(m.tree):
            if not (isinstance(n, ast.Call) and isinstance(n.func, ast.Attribute) and n.args):
                continue
            f = n.func
            if f.attr in ('write_text', 'write_bytes'):
                yield f.value, n.args[0]
            elif f.attr == 'write':
                tgt = self._opened(m, f.value)
                if tgt is not None:
                    yield tgt, n.args[0]

    def _opened(self, m, e):
        """The path a file object E was opened on for writing, if known."""
        if isinstance(e, ast.Call) and isinstance(e.func, ast.Name) and e.func.id == 'open' and len(e.args) > 1:
            mode = e.args[1]
            if isinstance(mode, ast.Constant) and set(str(mode.value)) & set('wa'):
                return e.args[0]
        if isinstance(e, ast.Call) and isinstance(e.func, ast.Attribute) and e.func.attr == 'open':
            mode = e.args[0] if e.args else None
            if isinstance(mode, ast.Constant) and set(str(mode.value)) & set('wa'):
                return e.func.value
        if isinstance(e, ast.Name):
            for mm, v in self.bindings(m, e, frozenset()):
                t = self._opened(mm, v)
                if t is not None:
                    return t
        return None

    def py_outputs(self, sub):
        """Output calls of an embedded Python fake not in an own tool's branch."""
        for n in ast.walk(sub.tree):
            if not isinstance(n, ast.Call):
                continue
            f = n.func
            name = f.id if isinstance(f, ast.Name) else ast.unparse(f) if isinstance(f, ast.Attribute) else ''
            if name not in ('out', 'print', 'sys.stdout.write', 'sys.stderr.write'):
                continue
            if self._own_branch(sub, n):
                continue
            yield n

    def _own_branch(self, sub, node):
        n = node
        while n in sub.parent:
            p = sub.parent[n]
            if isinstance(p, ast.If) and n in p.body:
                for c in ast.walk(p.test):
                    if isinstance(c, ast.Constant) and isinstance(c.value, str) and c.value in OWN_TOOLS:
                        return True
            if isinstance(p, (ast.FunctionDef, ast.AsyncFunctionDef)) and p.name == 'out':
                return True  # out's own body writes what its callers pass
            n = p
        return False

    def harness_name(self, target):
        """For a path TARGET in the harness directory, its last component;
        None for any other path."""
        consts = [c.value for c in sorted((c for c in ast.walk(target) if isinstance(c, ast.Constant)
                                           and isinstance(c.value, str)), key=lambda c: (c.lineno, c.col_offset))]
        if not any(is_harness(c) for c in consts):
            return None
        return consts[-1].rstrip('/').rsplit('/', 1)[-1] if consts else ''

    def _harness_reads(self, node):
        return [c for c in ast.walk(node) if isinstance(c, ast.Call) and isinstance(c.func, ast.Name)
                and c.func.id == 'open' and c.args and self.harness_name(c.args[0]) is not None]

    def py_harness_problems(self, sub):
        """Where a Python fake hands harness content to a host command."""
        bad, taint = [], set()
        for n in ast.walk(sub.tree):
            if isinstance(n, ast.Assign) and self._harness_reads(n.value):
                taint |= {t.id for t in n.targets if isinstance(t, ast.Name)}

        def tainted(e):
            return bool(self._harness_reads(e)) or any(isinstance(x, ast.Name) and x.id in taint for x in ast.walk(e))
        opens = set()
        for n in ast.walk(sub.tree):
            fn = ast.unparse(n.func) if isinstance(n, ast.Call) else ''
            if fn in ('open', 'os.path.exists') and n.args:
                opens |= {id(c) for c in ast.walk(n.args[0])}
        for n in ast.walk(sub.tree):
            if isinstance(n, ast.Constant) and is_harness(n.value) and id(n) not in opens:
                bad.append((sub.line(n), 'a harness path outside open() and os.path.exists()'))
            if not isinstance(n, ast.Call):
                continue
            f = n.func
            name = f.id if isinstance(f, ast.Name) else ast.unparse(f) if isinstance(f, ast.Attribute) else ''
            args = list(n.args) + [k.value for k in n.keywords]
            if name in ('out', 'print', 'sys.stdout.write', 'sys.stderr.write') and any(tainted(a) for a in args):
                bad.append((sub.line(n), 'prints harness content'))
            elif isinstance(f, ast.Attribute) and f.attr == 'write' and any(tainted(a) for a in args):
                tgt = self._opened(sub, f.value)
                if tgt is None:
                    for w in ast.walk(sub.tree):
                        if isinstance(w, ast.withitem) and isinstance(w.optional_vars, ast.Name) \
                                and isinstance(f.value, ast.Name) and w.optional_vars.id == f.value.id:
                            tgt = self._opened(sub, w.context_expr)
                text = ' '.join(c.value for c in ast.walk(tgt) if isinstance(c, ast.Constant)
                                and isinstance(c.value, str)) if tgt is not None else ''
                if tgt is None or not (self.harness_name(tgt) is not None or LOG_TARGET.search(text.strip())):
                    bad.append((sub.line(n), 'writes harness content outside harness/ and the logs'))
        return bad

    def problems(self):
        """Every hand-written host answer in the scanned files."""
        bad = []
        for m in self.mods.values():
            for target, content in self.writes(m):
                h = self.harness_name(target)
                if h is not None:
                    if h not in HARNESS_FILES:
                        bad.append('%s:%d: harness file %s is not one of %s' % (
                            m.name, m.line(target), ast.unparse(target), ', '.join(HARNESS_FILES)))
                    continue
                if self.is_store(m, target):
                    for mod, line, v in self.check(m, content):
                        bad.append('%s:%d: answer file %s holds %r' % (mod, line, ast.unparse(target), v))
        for m, node, text, own, body in self.fakes:
            if own:
                continue
            for fn, line in shell_functions(text):
                if fn in OWN_FUNCTIONS or (body and not fn):
                    continue
                for whole, lit in shell_outputs(line):
                    bad.append('%s:%d: shell fake prints %r (%s)' % (m.name, m.line(node), lit, whole[:80]))
            for line, why in shell_harness_problems(text):
                bad.append('%s:%d: shell fake %s (%s)' % (m.name, m.line(node), why, line.strip()[:80]))
            if not body and re.search(r'<<-?\s*[\'"]?\w', text):
                bad.append('%s:%d: shell fake answers from a heredoc' % (m.name, m.line(node)))
        for m, node, sub, own in self.pyfakes:
            for line, why in self.py_harness_problems(sub):
                bad.append('%s:%d: Python fake %s' % (sub.name, line, why))
            if own:
                continue
            for call in self.py_outputs(sub):
                for a in call.args:
                    for mod, line, v in self.check(sub, a):
                        bad.append('%s:%d: Python fake prints %r' % (mod, line, v))
        return sorted(set(bad))


def scan(paths, skip=()):
    return Scanner(paths, skip).problems()
