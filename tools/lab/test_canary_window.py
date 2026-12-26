"""Tests of canary-window.sh (task tk5, CN5 of the canary plan): plan, check, status.

No host. The driver runs as a command from a copy of the tools in a temporary
checkout, with a played `ssh` on PATH (SSH below). What is real: the driver, the
functions of guestgate.sh, nfs7-window.sh and fence-owed.sh that it uses, the
evaluator on the evidence of r8 and r9, and canary-dataset.sh, which runs behind
the played ssh on the ASSUMED model canary_zfsmodel.py. What is played: every
other answer of f3 and Rocky (GOOD). They are what the hosts answered to the one
real check (testdata/canary-check-real.txt), with swap set to 0.

Covered: plan as a dry run and applied; the handoff to the copy; every point B1
to B13 refused at least once, each by itself; each read cut off by the driver's
time limit ("not known", not tried again) and failed (tried three times); the
zrepl line; other canaries' journals with and without the lock's line; that
check, status and a prepare without --apply send only reads. prepare, cleanup
and kept: test_canary_steps.py.

Nothing here assumes an order of a directory's list, or reads a list twice from
one open directory (btrfs). About 2 minutes. Run with:

    python3 -B -m unittest discover -s tools/lab -p test_canary_window.py -v
"""
from pathlib import Path
import fcntl
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
RESULTS = REPO / 'docs/lab/results'
RUN = 'canary-20261225-r1'
FOLDER = '20261225-canary-r1'
COMMIT = '1' * 40
COMMAND = 'go test -race -timeout 55m ./...'
GIB = 1 << 30
MODEL = (HERE / 'canary_zfsmodel.py').read_text()
SMOKE = '20261225-guest-gate-r1'
LINKS = ('20261223-nfs7-r8', '20261223-guest-gate-r9', '20261224-power-cut-r4', '20261224-power-cut-r5', '20261224-truncate-wait-vm')
READS = ('f3', 'f3-more', 'f3-net', 'f3-dataset', 'rocky-status', 'rocky-lan', 'rocky-pins', 'rocky-left', 'rocky-iormesh', 'rocky-keep', 'f3-tools', 'rocky-tools')
# Which points a read carries: without it they are not true.
CARRIES = {'f3': 'B9 B10 B13', 'f3-more': 'B13', 'f3-net': 'B12', 'f3-dataset': 'B11', 'rocky-status': 'B12', 'rocky-lan': 'B12',
           'rocky-pins': 'B13', 'rocky-left': 'B13', 'rocky-iormesh': 'B9', 'rocky-keep': 'B13', 'f3-tools': 'B12', 'rocky-tools': 'B12'}

# The played ssh. It names each call by host, words and text (KEY), writes it to
# $T/calls, plays a fault of $T/faults ("KEY hang", "KEY slow SECONDS" or "KEY rc N"), runs the
# dataset tool for real on the model, and else prints $T/answers/KEY.
SSH = r'''#!/usr/bin/env python3
import os, subprocess, sys, time
T = os.environ['T']
a = sys.argv[1:]
while a and a[0].startswith('-'):
    a = a[2:] if a[0] == '-o' else a[1:]
host, cmd = a[0], ' '.join(a[1:])
if 'rocky' in host and 'PQ_SAID' not in os.environ:  # what OpenSSH 10 says of Rocky's sshd, at every call (the first trial on the pair)
    os.environ['PQ_SAID'] = '1'
    print('** WARNING: connection is not using a post-quantum key exchange algorithm.\n'
          '** This session may be vulnerable to "store now, decrypt later" attacks.\n'
          '** The server may need to be upgraded. See https://openssh.com/pq.html', file=sys.stderr, flush=True)
text = sys.stdin.read()
words = cmd.split(' -- ', 1)[1].split() if ' -- ' in cmd else []
if host == 'f3':
    if not cmd.startswith('doas -n /bin/sh -s'):
        key = 'unknown'
    elif words:
        key = 'f3-dataset' if '# canary-dataset.sh' in text[:200] else 'f3-net' if '# nfs7-net.sh' in text[:200] else 'unknown'
    else:
        key = 'f3' if "== vm list" in text else 'f3-more' if '== zfs calls' in text else 'f3-tools' if '== tools' in text else 'unknown'
elif 'rocky' in host and cmd.startswith('bash -s'):
    names = {'status': 'rocky-status', 'lan-check': 'rocky-lan', 'pin-check': 'rocky-pins', 'left': 'rocky-left'}
    if words:
        key = names.get(words[0], 'unknown')
    else:
        key = 'rocky-iormesh' if 'iormesh-check' in text else 'rocky-keep' if '== keep' in text else 'rocky-tools' if '== tools' in text else 'unknown'
else:
    key = 'unknown'
with open(T + '/calls', 'a') as f:
    f.write('%s\t%s\n' % (key, cmd))
if key == 'unknown':
    sys.exit(print('the played ssh does not know this call: %s %s' % (host, cmd), file=sys.stderr) or 99)
try:
    faults = [l.split() for l in open(T + '/faults').read().splitlines()]
except OSError:
    faults = []
for f in faults:
    if f[0] == key:
        if f[1] == 'hang':
            time.sleep(600)
        if f[1] == 'slow':
            time.sleep(float(f[2]))
            continue
        sys.exit(int(f[2]))
if key == 'f3-dataset':
    root = T + '/f3root'
    text = text.replace('\nROOT=\n', '\nROOT=%s\n' % root, 1)
    assert 'ROOT=%s' % root in text
    p = subprocess.run(['sh', '-s', '--', *words], input=text, text=True,
                       env={'PATH': '%s/modelbin:/usr/bin:/bin' % T, 'FAKE': T + '/fake', 'LC_ALL': 'C'})
    sys.exit(p.returncode)
sys.stdout.write(open(T + '/answers/' + key).read())
try:
    sys.exit(int(open(T + '/answers/' + key + '.rc').read()))
except OSError:
    sys.exit(0)
'''

SWAP_REAL = '/dev/ada0p3       2097152  1955920   141232    93%'
SWAP_NONE = '/dev/ada0p3       2097152        0  2097152     0%'
BHYVE = '38514 5960860 bhyve: rocky (bhyve)\n'


def real_answers():
    """What f3 and Rocky answered to the one real check of 2026-12-25 (C8 of the review of tk5; commit 06273913):
    testdata/canary-check-real.txt, as it came, addresses and identifiers replaced."""
    out, key = {}, None
    for line in (HERE / 'testdata/canary-check-real.txt').read_text().splitlines(True):
        m = re.match(r'##### (\S+) \(status (\d+)\)$', line)
        if m:
            key = m.group(1)
            out[key] = ''
        else:
            out[key] += line
    return out


REAL = real_answers()
# The played answers are the real ones. One line differs: on that day f3 had swap in use, which B10 refuses.
# f3-dataset is not played: the tool runs on the model (the real answer was the refusal for the zrepl job).
AGE = '== age\n38514 3600\n'  # the answers were given before B10 read the age
ARC = 'vfs.zfs.arc.max: 1610612736\n'  # and before it read the cache's limit
FWD = 'net.inet.ip.forwarding: '
assert REAL['f3'].count(FWD) == 1
F3_TXT = REAL['f3'].replace(SWAP_REAL, SWAP_NONE).replace(FWD, ARC + FWD).replace('== end\n', AGE + '== end\n')
KEEP = REAL['rocky-keep']
GOOD = dict({k: v for k, v in REAL.items() if k != 'f3-dataset'}, f3=F3_TXT)
for _host, _extra in (('f3', []), ('rocky', ['modules-of-python3'])):  # B12 asks for the tools since the first trial on the pair
    _list = re.search(r"(?m)^NEEDS_%s='([^']*)'$" % _host.upper(), (HERE / 'canary-window.sh').read_text())[1].split()
    GOOD[_host + '-tools'] = '== tools\n' + ''.join('ok %s\n' % c for c in _list + _extra) + '== end\n'
FIX = None


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def binary(path, commit=COMMIT, modified='false'):
    """The build information as go writes it into a binary."""
    Path(path).write_text('homelabfs\nbuild\tGOARCH=amd64\nbuild\tvcs.revision=%s\nbuild\tvcs.modified=%s\n' % (commit, modified))


def setUpModule():
    """Once: the binary, and a gate's folder that ran it (r9's evidence under this binary's hash)."""
    global FIX
    FIX = Path(tempfile.mkdtemp(prefix='canary-window-fix-'))
    unittest.addModuleCleanup(shutil.rmtree, FIX, True)
    binary(FIX / 'homelabfs')
    smoke = FIX / SMOKE
    shutil.copytree(RESULTS / '20261223-guest-gate-r9', smoke)
    plan = json.loads((smoke / 'plan.json').read_text())
    plan['artifacts']['homelabfs'] = sha(FIX / 'homelabfs')
    (smoke / 'plan.json').write_text(json.dumps(plan, indent=1, sort_keys=True))
    (smoke / 'plan.sha256').write_text(sha(smoke / 'plan.json') + '\n')
    # A gate of today ends its journal with "undone" (its cleanup); r9's own is from before that rule.
    with open(smoke / 'journal', 'a') as f:
        f.write('2026-12-25T09:00:00Z undone\n')


class Rig(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='canary-window-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.repo, self.e = self.t / 'repo', self.t / 'ev' / FOLDER
        self.results = self.repo / 'docs/lab/results'
        lab = self.repo / 'tools/lab'
        lab.mkdir(parents=True)
        for f in sorted(HERE.iterdir()):
            if f.is_file() and f.suffix in ('.sh', '.py') and not f.name.startswith('test_'):
                shutil.copy(f, lab / f.name)
        self.results.mkdir(parents=True)
        for name in ('rocky-known_hosts', 'guest-gate-placeholders.json'):
            shutil.copy(REPO / 'docs/lab' / name, self.repo / 'docs/lab' / name)
        for name in LINKS:
            (self.results / name).symlink_to(RESULTS / name)
        (self.results / SMOKE).symlink_to(FIX / SMOKE)
        self.bin, self.suite = self.t / 'homelabfs', self.t / 'suite.txt'
        shutil.copy(FIX / 'homelabfs', self.bin)
        self.suite.write_text('commit: %s\ncommand: %s\nresult: PASS\n' % (COMMIT, COMMAND))
        self.values(HOMELABFS_COMMIT=COMMIT, HOMELABFS_SHA256=sha(self.bin), FULL_SUITE_COMMAND=COMMAND, SMOKE_GATE=SMOKE)
        self.hosts()
        (self.t / 'home').mkdir()
        self.lock = self.t / 'home/.hfs-fence.lock'
        self.lock.write_text('no run yet\n')
        self.env = dict(os.environ, T=str(self.t), HOME=str(self.t / 'home'), PATH='%s:%s' % (self.t / 'bin', os.environ['PATH']),
                        PYTHONPYCACHEPREFIX=str(self.t / 'pyc'), CANARY_RETRY_S='0', GUESTGATE_LOCK=str(self.t / 'gate.lock'))

    def values(self, **values):
        f = self.repo / 'docs/lab/canary-values.json'
        f.write_text(json.dumps({'placeholders': [{'name': k, 'value': v, 'from': 'test'} for k, v in values.items()]}))

    def hosts(self):
        """The played ssh, its good answers, and f3's ZFS for the dataset tool."""
        for d in ('bin', 'answers', 'modelbin', 'fake', 'f3root/var/tmp'):
            (self.t / d).mkdir(parents=True)
        (self.t / 'bin/ssh').write_text(SSH)
        (self.t / 'bin/ssh').chmod(0o755)
        for key, text in GOOD.items():
            self.answer(key, text)
        for name in ('zfs', 'zpool', 'jls', 'fstat', 'mount', 'pgrep', 'chmod', 'rmdir', 'date'):
            (self.t / 'modelbin' / name).write_text('#!%s -SE\n' % sys.executable + MODEL)
            (self.t / 'modelbin' / name).chmod(0o755)
        self.zfs({'pools': {'zroot': {'size': 100 * GIB, 'free': 60 * GIB, 'health': 'ONLINE'}}, 'guid': 1000, 'snaps': [], 'marks': [],
                  'ds': {'zroot': {'props': {}, 'type': 'filesystem', 'guid': '7', 'mounted': False}}})

    def zfs(self, state):
        (self.t / 'fake/zfs.json').write_text(json.dumps(state))

    def answer(self, key, text, rc=None):
        (self.t / 'answers' / key).write_text(text)
        if rc is not None:
            (self.t / 'answers' / (key + '.rc')).write_text(str(rc))

    def change(self, key, old, new):
        self.assertIn(old, GOOD[key])
        self.answer(key, GOOD[key].replace(old, new))

    def good(self, key):
        self.answer(key, GOOD[key], 0)

    def faults(self, text=''):
        (self.t / 'faults').write_text(text)

    def calls(self):
        f = self.t / 'calls'
        return [l.split('\t') for l in f.read_text().splitlines()] if f.exists() else []

    def do(self, action, *args, script=None, timeout=240, **env):
        script = script or self.repo / 'tools/lab/canary-window.sh'
        return subprocess.run(['bash', str(script), action, '--run', RUN, '--evidence', str(self.e), *args], text=True, capture_output=True,
                              timeout=timeout, env=dict(self.env, **env), stdin=subprocess.DEVNULL)

    def plan(self):
        p = self.do('plan', '--bin', str(self.bin), '--suite', str(self.suite), '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        return p

    def check(self, **env):
        p = self.do('check', **env)
        p.bad = set(re.findall(r'(?m)^(B\d+) NOT TRUE$', p.stdout))
        p.true = set(re.findall(r'(?m)^(B\d+) true$', p.stdout))
        self.assertFalse(p.bad & p.true)
        self.assertEqual(len(p.bad | p.true), 13, p.stdout + p.stderr)
        self.assertEqual(p.returncode, 1 if p.bad else 0, p.stdout + p.stderr)
        self.assertIn('nothing was changed', p.stdout.splitlines()[-1])
        return p

    def passes(self):
        p = self.check()
        self.assertEqual(p.bad, set(), p.stdout + p.stderr)
        self.assertEqual(p.stdout.splitlines()[-1], 'PASS check: B1 to B13 are true; nothing was changed')
        return p

    def refuted(self, points, why, **env):
        """Exactly POINTS are not true, and WHY is said under one of them."""
        p = self.check(**env)
        self.assertEqual(p.bad, set(points.split()), p.stdout + p.stderr)
        self.assertRegex(p.stdout, r'(?m)^  (%s): .*(%s)' % ('|'.join(points.split()), why))
        self.assertRegex(p.stdout.splitlines()[-1], r'^STOP check: %d of 13 points are not true; nothing was changed' % len(p.bad))
        return p

    def own(self, name):
        """The run's folder NAME below results as a copy of its own, in place of the link."""
        d = self.results / name
        src = d.resolve()
        d.unlink()
        d.mkdir()
        for f in sorted(src.iterdir()):  # links to the entries: a test replaces what it changes
            (d / f.name).symlink_to(f)
        return d

    def replaced(self, d, name, text):
        (d / name).unlink()
        (d / name).write_text(text)


class Plan(Rig):
    def test_a_dry_run_writes_nothing(self):
        p = self.do('plan', '--bin', str(self.bin), '--suite', str(self.suite))
        self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
        self.assertEqual(p.stdout.splitlines()[-1], 'RESULT DRY RUN plan: nothing was written')
        self.assertIn('+ record canary-dataset.sh %s' % sha(HERE / 'canary-dataset.sh'), p.stdout)
        self.assertIn('+ record homelabfs %s' % sha(self.bin), p.stdout)
        self.assertFalse((self.t / 'ev').exists())
        self.assertEqual(self.calls(), [])

    def test_the_plan_records_every_tool_and_no_call_is_made(self):
        self.plan()
        plan = json.loads((self.e / 'plan.json').read_text())
        self.assertEqual((plan['run'], plan['kind']), (RUN, 'canary'))
        copy = self.e / 'reviewed/tools/lab'
        self.assertEqual(sorted(f.name for f in copy.iterdir()), sorted(k for k in plan['artifacts'] if k not in ('homelabfs', 'full-suite', 'rocky-known_hosts')))
        for name, want in sorted(plan['artifacts'].items()):
            f = {'homelabfs': self.e / 'homelabfs.bin', 'full-suite': self.e / 'full-suite.txt', 'rocky-known_hosts': self.e / 'reviewed/docs/lab/rocky-known_hosts'}.get(name, copy / name)
            self.assertEqual(sha(f), want, name)
        self.assertEqual((self.e / 'plan.sha256').read_text().strip(), sha(self.e / 'plan.json'))
        self.assertEqual(self.calls(), [])
        p = self.do('plan', '--bin', str(self.bin), '--suite', str(self.suite), '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn('a run has one plan', p.stderr)

    def test_the_plan_records_the_evidence_of_b1_to_b7(self):
        """C7: a review of plan.json covers what B1 to B3, B6 and B7 read."""
        self.plan()
        ev = json.loads((self.e / 'plan.json').read_text())['evidence']
        files = ['20261223-nfs7-r8/state.json', '20261223-nfs7-r8/journal', '20261224-power-cut-r4/verdict.txt', '20261224-power-cut-r5/verdict.txt',
                 '20261224-power-cut-r5/judge-r4-r5.txt', '20261224-truncate-wait-vm/about.txt']
        self.assertEqual(sorted(ev), sorted(files + ['20261223-guest-gate-r9/', SMOKE + '/']))
        for name in files:
            self.assertEqual(ev[name], sha(RESULTS / name), name)
        self.assertRegex(ev[SMOKE + '/'], '^[0-9a-f]{64}$')
        self.assertNotEqual(ev[SMOKE + '/'], ev['20261223-guest-gate-r9/'])

    def test_what_plan_refuses(self):
        for args, why in ((('--bin', str(self.bin)), 'plan needs --bin'), (('--suite', str(self.suite)), 'plan needs --bin'),
                          (('--bin', str(self.t / 'none'), '--suite', str(self.suite)), 'plan needs --bin')):
            with self.subTest(args):
                p = self.do('plan', *args, '--apply')
                self.assertEqual(p.returncode, 2)
                self.assertIn(why, p.stderr)
        self.values(HOMELABFS_COMMIT=COMMIT)
        p = self.do('plan', '--bin', str(self.bin), '--suite', str(self.suite), '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn("is not the list of the canary's four values", p.stderr)
        self.assertFalse((self.t / 'ev').exists())

    def test_names_and_actions(self):
        for run in ('nfs7-20261225-r1', 'canary-20261225-r1234', 'canary-20261225-r1\nx', 'canary'):
            with self.subTest(run):
                p = subprocess.run(['bash', str(self.repo / 'tools/lab/canary-window.sh'), 'check', '--run', run], text=True, capture_output=True, env=self.env)
                self.assertEqual(p.returncode, 2)
                self.assertIn('canary-window.sh plan', p.stderr)
        self.plan()
        for action in ('run', 'stop', 'watch', 'fail', ''):
            with self.subTest(action):
                self.assertEqual(self.do(action).returncode, 2)
        self.assertEqual(self.calls(), [])

    def test_the_checkout_s_values_list_has_the_four_names_unset(self):
        """Off by default: the list in the repository sets nothing, so B4 to B6 are not true."""
        entries = json.loads((REPO / 'docs/lab/canary-values.json').read_text())['placeholders']
        self.assertEqual(sorted(e['name'] for e in entries), ['FULL_SUITE_COMMAND', 'HOMELABFS_COMMIT', 'HOMELABFS_SHA256', 'SMOKE_GATE'])
        self.assertEqual({e['value'] for e in entries}, {None})
        shutil.copy(REPO / 'docs/lab/canary-values.json', self.repo / 'docs/lab/canary-values.json')
        self.plan()
        self.refuted('B4 B5 B6', 'is not set in the plan')


class Copy(Rig):
    def test_every_action_runs_from_the_plan_s_copy(self):
        self.plan()
        tool = self.repo / 'tools/lab/canary-window.sh'
        tool.write_text(tool.read_text().replace('PASS check:', 'CHANGED check:'))
        (self.repo / 'tools/lab/nfs7-rocky.sh').write_text('exit 7\n')
        self.passes()

    def test_a_changed_copy_or_plan_is_refused_before_any_call(self):
        self.plan()
        for name in ('reviewed/tools/lab/canary-window.sh', 'plan.json', 'reviewed/tools/lab/guestgate.sh', 'homelabfs.bin', 'full-suite.txt',
                     'reviewed/docs/lab/rocky-known_hosts'):
            with self.subTest(name):
                f = self.e / name
                text = f.read_bytes()
                f.write_bytes(text + b'\n# more\n')
                for action in ('check', 'status', 'prepare', 'cleanup'):
                    p = self.do(action)
                    self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
                    self.assertIn('REFUSED', p.stderr)
                f.write_bytes(text)
        self.assertEqual(self.calls(), [])
        self.passes()

    def test_a_tool_changed_in_the_copy_is_not_sent(self):
        """Each call compares what it sends with the plan: the read fails, its point is not true."""
        self.plan()
        f = self.e / 'reviewed/tools/lab/rocky-iormesh-check.sh'
        f.write_text(f.read_text() + '\n')
        p = self.do('check')
        self.assertEqual(p.returncode, 2)
        self.assertIn('rocky-iormesh-check.sh differs from the reviewed fill', p.stderr)
        self.assertEqual(self.calls(), [])

    def test_without_a_plan(self):
        for action in ('check', 'status', 'prepare', 'cleanup', 'kept'):
            p = self.do(action)
            self.assertEqual(p.returncode, 2)
            self.assertIn('run plan --apply first', p.stderr)

    def test_prepare_without_apply_only_reads(self):
        """prepare and cleanup are written (canary-steps.sh, test_canary_steps.py). Without --apply prepare is check and a list."""
        self.plan()
        p = self.do('prepare')
        self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
        self.assertEqual(p.stdout.splitlines()[-1], 'RESULT DRY RUN prepare: nothing was changed')
        self.assertIn('PASS check: B1 to B13 are true', p.stdout)
        self.assertEqual(sorted({k for k, _ in self.calls()}), sorted(READS))
        self.assertFalse((self.e / 'journal').exists())
        self.assertEqual(self.lock.read_text(), 'no run yet\n')
        self.change('f3', SWAP_NONE, '/dev/ada0p3       2097152     4096  2093056     0%')
        p = self.do('prepare')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertEqual(p.stdout.splitlines()[-1], 'RESULT DRY RUN prepare: nothing was changed')
        p = self.do('kept')
        self.assertEqual(p.returncode, 2)
        self.assertFalse((self.e / 'journal').exists())

    def test_check_and_status_take_no_apply(self):
        self.plan()
        for action in ('check', 'status'):
            p = self.do(action, '--apply')
            self.assertEqual(p.returncode, 2)
            self.assertIn('only reads', p.stderr)
        self.assertEqual(self.calls(), [])


class Check(Rig):
    def setUp(self):
        super().setUp()
        self.plan()

    def test_a_good_lab_passes_with_reads_only(self):
        before = sorted(str(f) for f in (self.t / 'f3root').rglob('*')), (self.t / 'fake/zfs.json').read_text(), self.lock.read_text()
        self.passes()
        calls = self.calls()
        self.assertEqual(sorted(k for k, _ in calls), sorted(READS))
        for key, cmd in calls:
            self.assertNotIn('--apply', cmd, key)
        self.assertEqual((sorted(str(f) for f in (self.t / 'f3root').rglob('*')), (self.t / 'fake/zfs.json').read_text(), self.lock.read_text()), before)
        self.assertFalse((self.e / 'journal').exists())
        self.assertFalse((self.e / 'state.json').exists())
        reads = [d for d in sorted(self.e.iterdir()) if d.name.startswith('check-')]
        self.assertEqual(len(reads), 1)
        self.assertEqual(sorted(f.name for f in reads[0].iterdir()), sorted([r + s for r in READS for s in ('.txt', '.err', '.rc')] + ['lock.before', 'reads.log']))

    def test_each_check_keeps_its_own_reads(self):
        self.passes()
        self.change('f3-net', 'present', 'absent')
        self.refuted('B12', 'no switch hfsnfs')
        self.assertEqual(len([d for d in sorted(self.e.iterdir()) if d.name.startswith('check-')]), 2)

    # --- B1 to B7 -------------------------------------------------------------------------

    def test_b1_the_window(self):
        d = self.own('20261223-nfs7-r8')
        state = json.loads((d / 'state.json').read_text())
        state['W8']['outcome'] = 'failed'
        self.replaced(d, 'state.json', json.dumps(state))
        self.refuted('B1', 'does not show W6, W7, W8 and W9 passed')
        self.replaced(d, 'state.json', '{')
        self.refuted('B1', 'or was not read')
        (d / 'state.json').unlink()
        (d / 'state.json').symlink_to(RESULTS / '20261223-nfs7-r8/state.json')
        self.replaced(d, 'journal', (RESULTS / '20261223-nfs7-r8/journal').read_text() + '2026-12-23T12:00:00Z intent W3\n')
        self.refuted('B1 B8', 'is not settled: W3')  # B8 reads every window's journal itself (C2)

    def test_b2_the_gate(self):
        d = self.own('20261223-guest-gate-r9')
        (d / 'G3').unlink()
        self.refuted('B2', 'does not say PASS')
        (self.results / '20261223-guest-gate-r9').rename(self.results / 'away')
        self.refuted('B2 B8', 'does not say PASS')  # r9's journal is settled under its own folder name only (C2)

    def test_b3_the_power_cuts(self):
        """C4: the judge's joint verdict and both runs' own, each by its SHA-256. Every changed text is refused."""
        d = self.own('20261224-power-cut-r5')
        text = (RESULTS / '20261224-power-cut-r5/verdict.txt').read_text()
        for bad in (text.replace('PASS write', 'FAIL write', 1), text.replace('PASS runs\n', '', 1), '', text + 'UNKNOWN start\n',
                    text.replace('PASS trim', 'INCONCLUSIVE trim', 1), text + '\n'):
            with self.subTest(bad[-40:]):
                self.assertNotEqual(bad, text)
                self.replaced(d, 'verdict.txt', bad)
                self.refuted('B3', 'power-cut-r5/verdict.txt is not the verdict that was judged')
        (d / 'verdict.txt').unlink()
        self.refuted('B3', 'power-cut-r5/verdict.txt was not read')
        (d / 'verdict.txt').symlink_to(RESULTS / '20261224-power-cut-r5/verdict.txt')
        self.passes()
        # r5 alone is INCONCLUSIVE all (short, no case "full"): r4's verdict in its place is refused too.
        d4 = self.own('20261224-power-cut-r4')
        self.replaced(d4, 'verdict.txt', text)
        self.refuted('B3', 'power-cut-r4/verdict.txt is not the verdict that was judged')

    def test_b3_the_joint_verdict(self):
        d = self.own('20261224-power-cut-r5')
        joint = (RESULTS / '20261224-power-cut-r5/judge-r4-r5.txt').read_text()
        self.assertEqual(joint.splitlines()[:3], ['PASS runs', '  power-cut-20261224-r4: rounds 1 to 12, FreeBSD binary 2e96abfa87ce',
                                                 '  power-cut-20261224-r5: rounds 1 to 10, FreeBSD binary 2e96abfa87ce'])
        self.assertIn('\nPASS all\n  22 of 22 rounds count, 8 needed\n', joint)
        for bad in (joint.replace('PASS all', 'INCONCLUSIVE all'), joint[:joint.index('PASS all')], joint.replace('PASS full', 'FAIL full'), ''):
            with self.subTest(bad[-40:]):
                self.replaced(d, 'judge-r4-r5.txt', bad)
                self.refuted('B3', 'judge-r4-r5.txt is not the verdict that was judged')
        (d / 'judge-r4-r5.txt').unlink()
        self.refuted('B3', 'judge-r4-r5.txt was not read')

    def test_b3_the_pinned_text_is_read_too(self):
        """With the hashes of other texts in the driver, a joint verdict that says no PASS all, or lacks a run, is still refused."""
        d = self.own('20261224-power-cut-r5')
        joint = (RESULTS / '20261224-power-cut-r5/judge-r4-r5.txt').read_text()
        shutil.copytree(self.e / 'reviewed', self.t / 'r2')
        tool = self.t / 'r2/tools/lab/canary-window.sh'
        pinned = tool.read_text()
        for bad, why in ((joint.replace('PASS all', 'INCONCLUSIVE all'), "does not end with the judge's PASS all"),
                         (joint.replace('  power-cut-20261224-r5: rounds', '  power-cut-20261224-r4: rounds'), 'does not name the run of 20261224-power-cut-r5')):
            with self.subTest(why):
                self.replaced(d, 'judge-r4-r5.txt', bad)
                tool.write_text(pinned.replace(sha(RESULTS / '20261224-power-cut-r5/judge-r4-r5.txt'), sha(d / 'judge-r4-r5.txt')))
                p = subprocess.run(['bash', '-c', '. "$1"; RESULTS=$2; ev_same() { :; }; point_B3', '-', str(tool), str(self.results)], text=True,
                                   capture_output=True, env=self.env)
                self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
                self.assertIn(why, p.stdout)

    def test_evidence_that_changed_since_the_plan(self):
        """C7: a file that still says the right thing, but is not the one the plan recorded."""
        for folder, name, text, point in (('20261223-nfs7-r8', 'state.json', lambda t: t + '\n', 'B1'), ('20261223-guest-gate-r9', 'README.md', lambda t: t + '\n', 'B2'),
                                          ('20261224-truncate-wait-vm', 'about.txt', lambda t: t + '\n', 'B7'), (SMOKE, 'README.md', lambda t: t + '\n', 'B6')):
            with self.subTest(point):
                d = self.own(folder)
                self.replaced(d, name, text((d / name).resolve().read_text()))
                self.refuted(point, 'is not what the plan recorded')
                (d / name).unlink()
                (d / name).symlink_to(((RESULTS if folder != SMOKE else FIX) / folder / name))
        self.passes()
        # A file more in a gate's folder is a change of it.
        d = self.results / '20261223-guest-gate-r9'
        (d / 'more.txt').write_text('x')
        self.refuted('B2', '20261223-guest-gate-r9/ is not what the plan recorded')
        # A plan from before C7 holds no hashes: nothing of it counts.
        plan = json.loads((self.e / 'plan.json').read_text())
        del plan['evidence']
        (self.e / 'plan.json').write_text(json.dumps(plan))
        (self.e / 'plan.sha256').write_text(sha(self.e / 'plan.json') + '\n')
        self.assertEqual(self.check().bad, {'B1', 'B2', 'B3', 'B6', 'B7'})

    def replan(self, **values):
        """A new plan in the same folder (a test's way; a run has one plan)."""
        shutil.rmtree(self.e)
        self.values(**dict(dict(HOMELABFS_COMMIT=COMMIT, HOMELABFS_SHA256=sha(self.bin), FULL_SUITE_COMMAND=COMMAND, SMOKE_GATE=SMOKE), **values))
        self.plan()

    def test_b4_the_full_suite(self):
        for text, why in (('commit: %s\ncommand: %s\nresult: PASS\n' % ('2' * 40, COMMAND), 'is not of the reviewed commit'),
                          ('commit: %s\ncommand: %s\nresult: FAIL\n' % (COMMIT, COMMAND), "does not say 'result: PASS'"),
                          ('commit: %s\ncommand: go test ./...\nresult: PASS\n' % COMMIT, 'does not name the command'),
                          ('commit: %s\ncommand: %s\nresult: PASS\nresult: PASS\n' % (COMMIT, COMMAND), "does not say 'result: PASS'"),
                          ('', 'is not of the reviewed commit')):
            with self.subTest(text):
                self.suite.write_text(text)
                self.replan()
                self.refuted('B4', why)
        self.suite.write_text('commit: %s\ncommand: %s\nresult: PASS\n' % (COMMIT, COMMAND))
        self.replan(FULL_SUITE_COMMAND=None)
        self.refuted('B4', 'does not name the command')
        self.replan(HOMELABFS_COMMIT=None)
        self.refuted('B4 B5', 'HOMELABFS_COMMIT is not set')

    def test_b5_the_program(self):
        self.replan(HOMELABFS_SHA256='0' * 64)
        self.refuted('B5', 'is not the reviewed build')
        self.replan(HOMELABFS_SHA256=None)
        self.refuted('B5', 'HOMELABFS_SHA256 is not set')
        for kw, what in ((dict(modified='true'), 'a changed checkout'), (dict(commit='2' * 40), 'another commit')):
            with self.subTest(what):
                binary(self.bin, **kw)
                self.replan()
                p = self.refuted('B5 B6', 'was not built from a clean checkout of the reviewed commit')
                self.assertIn('did not run this program', p.stdout)

    def test_b6_the_smoke_gate(self):
        self.replan(SMOKE_GATE=None)
        self.refuted('B6', 'SMOKE_GATE is not set')
        self.replan(SMOKE_GATE='../x')
        self.refuted('B6', 'SMOKE_GATE is not set')
        self.replan(SMOKE_GATE='20261223-guest-gate-r9')  # passed, with another program
        self.refuted('B6', 'did not run this program')
        self.replan(SMOKE_GATE='20261226-guest-gate-r1')
        self.refuted('B6', 'or its plan was not read')
        self.replan()
        d = self.own(SMOKE)
        (d / 'G8').unlink()
        p = self.refuted('B6', 'G8 of .*not DONE PASS')
        self.assertNotIn('G1 of', p.stdout)
        self.replaced(d, 'plan.sha256', '0' * 64 + '\n')
        self.refuted('B6', 'or its plan was not read')

    def test_b7_the_truncate(self):
        d = self.own('20261224-truncate-wait-vm')
        text = (RESULTS / '20261224-truncate-wait-vm/about.txt').read_text()
        self.replaced(d, 'about.txt', text.replace('Result: under 1 s in all', 'Result: over 1 s in two of'))
        self.refuted('B7', "does not say 'Result: under 1 s in all")
        (d / 'about.txt').unlink()
        self.refuted('B7', 'or was not read')

    # --- B8 -------------------------------------------------------------------------------

    def canary(self, parent, folder='20261224-canary-r7', lines=('intent prepare', 'result prepare rc=0'), plan=None):
        d = parent / folder
        d.mkdir(parents=True)
        (d / 'journal').write_text(''.join('2026-12-24T10:%02d:00Z %s\n' % (i, l) for i, l in enumerate(lines)))
        if plan is not None:
            (d / 'plan.json').write_text(json.dumps(plan))
        return d

    def test_b8_a_living_driver(self):
        with open(self.lock, 'r+') as f:
            fcntl.flock(f, fcntl.LOCK_EX)
            self.refuted('B8', 'a driver lives')
        self.passes()

    def test_b8_another_canary_s_journal_without_a_line_in_the_lock(self):
        """The review of rk5: an old checkout's undo drops the canary's line. check reads the journals itself."""
        for parent, what in ((self.results, 'in the checkout'), (self.t / 'ev', 'beside this run')):
            with self.subTest(what):
                d = self.canary(parent)
                p = self.refuted('B8', 'the canary canary-20261224-r7 owes its cleanup')
                self.assertIn('%s/reviewed/tools/lab/canary-window.sh cleanup --run canary-20261224-r7' % d, p.stdout)
                self.assertIn('prepare is not undone', p.stdout)
                with open(d / 'journal', 'a') as f:
                    f.write('2026-12-24T11:00:00Z intent W9\n2026-12-24T11:00:01Z result W9 rc=0\n')
                self.refuted('B8', 'owes its cleanup')  # only undone settles
                with open(d / 'journal', 'a') as f:
                    f.write('2026-12-24T11:00:02Z undone\n')
                self.passes()
                shutil.rmtree(d)

    def test_b8_a_canary_by_its_plan_in_a_folder_of_another_name(self):
        d = self.canary(self.results, folder='kept-for-later', plan={'run': 'canary-20261224-r7'})
        self.refuted('B8', 'the canary canary-20261224-r7 owes')
        shutil.rmtree(d)
        # A window's journal under a canary's folder name is read by the canary's rule.
        self.canary(self.results, lines=('intent W0', 'result W0 rc=0', 'intent watch'), plan={'run': 'nfs7-20261224-r7'})
        self.refuted('B8', 'the canary canary-20261224-r7 owes')

    def test_b8_damaged_and_empty_journals_of_a_canary(self):
        d = self.canary(self.results, lines=('intent prepare',))
        (d / 'journal').write_text('2026-12-24T10:0')
        self.refuted('B8', 'line 1 is no journal line')
        (d / 'journal').write_text('')
        (d / 'state.json').write_text(json.dumps({'prepare': {'outcome': 'passed'}}))
        self.refuted('B8', 'journal is empty, but a step ran')
        (d / 'journal').unlink()
        self.refuted('B8', 'journal is missing, but a step ran')
        (d / 'state.json').unlink()
        self.passes()  # a planned canary that did nothing

    def test_b8_a_folder_that_cannot_be_listed(self):
        if os.geteuid() == 0:
            self.skipTest('root reads every folder')
        (self.t / 'ev').chmod(0o300)
        self.addCleanup((self.t / 'ev').chmod, 0o700)
        self.refuted('B8', 'cannot be read')

    def test_b8_what_the_lock_names(self):
        g = self.t / 'elsewhere/20261224-guest-gate-r7'
        g.mkdir(parents=True)
        (g / 'journal').write_text('2026-12-24T10:00:00Z intent jail\n2026-12-24T10:00:01Z result jail rc=0\n')
        self.lock.write_text('pid 1, nfs7-20261224-r7 gate-prepare since 2026-12-24T10:00:00Z, log %s/guestgate.log\n' % g)
        self.refuted('B8', 'OWES CLEANUP nfs7-20261224-r7')
        # A canary in the folder that only the lock's line leads to.
        with open(g / 'journal', 'a') as f:
            f.write('2026-12-24T10:00:02Z undone\n')
        self.passes()
        self.canary(self.t / 'elsewhere')
        self.refuted('B8', 'the canary canary-20261224-r7 owes')
        self.lock.write_text('')
        self.refuted('B8', 'is empty or damaged')

    def test_b8_the_old_journals_are_settled_by_folder_and_hash_only(self):
        """C2: r3, r5 and r9 are open by today's rule. Each passes as itself, and not under another name or with a line more."""
        for name in ('20261218-nfs7-r3', '20261218-nfs7-r5'):
            (self.results / name).symlink_to(RESULTS / name)
        self.passes()
        d = self.results / '20261226-nfs7-r3'
        d.mkdir()
        shutil.copy(RESULTS / '20261218-nfs7-r3/journal', d / 'journal')
        self.refuted('B8', 'the run nfs7-20261226-r3 owes its end')
        shutil.rmtree(d)
        d = self.own('20261223-guest-gate-r9')
        self.replaced(d, 'journal', (RESULTS / '20261223-guest-gate-r9/journal').read_text() + '2026-12-25T10:00:00Z intent jail\n')
        p = self.check()
        self.assertIn('B8', p.bad)
        self.assertRegex(p.stdout, r'B8: the run nfs7-20261223-r9 owes its end .*guestgate.sh cleanup --run nfs7-20261223-r9')

    def test_b8_reads_that_are_old(self):
        """C2: more time from the first read to the verdict than the limit (600 s; it can only be lowered) is not known."""
        self.faults('rocky-keep slow 3')
        self.refuted('B8', 'the reads of the hosts began over 1 s ago', CANARY_READS_S='1')
        self.passes()
        for bad in ('0', '601', 'x'):
            p = self.do('check', CANARY_READS_S=bad)
            self.assertEqual(p.returncode, 2, bad)

    # --- B9 to B13 ------------------------------------------------------------------------

    def test_b9_what_runs_on_f3(self):
        for old, new, why in (('iom1       default    uefi       2    2G      -               No       Stopped', 'iom1 default uefi 2 2G - No Running (77)', 'VM iom1 runs'),
                              ('hfs-test1  hfslab     bhyveload  2    2G      -               No       Stopped', 'hfs-test1 hfslab bhyveload 2 2G - No Running (5)', 'hfs-test1 is not stopped'),
                              ('== vmm\nrocky\n', '== vmm\nrocky\nhfs-test0\n', 'vmm contexts other than')):
            with self.subTest(why):
                self.change('f3', old, new)
                self.refuted('B9', why)
        self.change('f3', 'Yes [1]  Running (38514)', 'Yes [1]  Stopped')
        self.refuted('B9 B10', 'Rocky does not run')  # and B10: what its bhyve holds is not known then (C5)
        self.good('f3')

    def test_b9_iormesh(self):
        self.answer('rocky-iormesh', '== processes by command line\nFINDING a process\niormesh-check: 1 finding\n', 1)
        self.refuted('B9', 'rocky-iormesh-check.sh is not clean.*1 finding')
        self.answer('rocky-iormesh', 'iormesh-check: clean\nmore\n', 0)
        self.refuted('B9', 'is not clean')
        self.answer('rocky-iormesh', '', 0)
        self.refuted('B9', 'is not clean')

    def test_b10_memory(self):
        self.change('f3', SWAP_NONE, '/dev/ada0p3       2097152     4096  2093056     0%')
        self.refuted('B10', 'swap is in use on f3: 4096 KiB')
        self.answer('f3', REAL['f3'])  # as f3 was on the day of the real check
        self.refuted('B10', 'swap is in use on f3: 1955920 KiB')
        self.answer('f3', F3_TXT.replace('v_free_count: 113028', 'v_free_count: 100').replace('v_inactive_count: 1256437', 'v_inactive_count: 100'))
        p = self.refuted('B10', "is under 13 GiB")
        self.assertNotIn('B9 NOT', p.stdout)
        self.change('f3', 'vm.stats.vm.v_free_count: 113028\n', '')
        self.refuted('B10', 'memory was not read')
        self.change('f3', '== swap\nDevice          1K-blocks     Used    Avail Capacity\n' + SWAP_NONE + '\n', '')
        self.refuted('B10', "f3's swap was not read")

    def test_b10_what_rocky_really_holds(self):
        """C5: the sum can fail on a host with 15.7 GiB. The window's rule added Rocky's whole 12 GiB and was true on any day."""
        pages = lambda gib: str(int(gib * GIB / 4096))
        low = F3_TXT.replace('v_free_count: 113028', 'v_free_count: ' + pages(1.5)).replace('v_inactive_count: 1256437', 'v_inactive_count: ' + pages(0.5))
        self.answer('f3', low)  # 2 GiB and 3 GiB of the ARC available, 5.7 GiB held: under 13, where 5 + 12 was over
        p = self.refuted('B10', "that Rocky's bhyve holds, at most the 16879837184 of f3, that is under 13 GiB")
        self.assertNotIn('B9 NOT', p.stdout)
        self.answer('f3', low.replace('38514 5960860 bhyve', '38514 %d bhyve' % (11.5 * GIB / 1024)))  # 11.5 GiB held: 13.6
        self.passes()
        # Never more than the host has: a sum over hw.physmem is cut to it.
        self.answer('f3', F3_TXT.replace('hw.physmem: 16879837184', 'hw.physmem: %d' % (13 * GIB - 1)))
        self.refuted('B10', 'at most the %d of f3, that is under 13 GiB' % (13 * GIB - 1))
        for old, new in ((BHYVE, ''), ('38514 5960860 bhyve', '38515 5960860 bhyve'), ('38514 5960860 bhyve', '38514 - bhyve'), (BHYVE, BHYVE + '38514 1 bhyve: rocky (bhyve)\n')):
            with self.subTest(new):
                self.change('f3', old, new)
                self.refuted('B10', "what Rocky's bhyve holds was not read")

    def test_b10_how_long_rocky_is_up(self):
        """f3's swap fills while Rocky is up: a bhyve of over 12 hours is not true, with the way out, which is a person's."""
        self.change('f3', '38514 3600\n', '38514 43200\n')
        self.passes()
        self.change('f3', '38514 3600\n', '38514 43201\n')
        p = self.refuted('B10', "Rocky's bhyve was started 12 h 0 min ago, and B10 wants at most 12 h.*a clean stop and start of Rocky by the run sheet.*never by this driver")
        self.assertNotIn('B9 NOT', p.stdout)
        self.answer('f3', REAL['f3'].replace('== end\n', '== age\n38514 129600\n== end\n'))  # a day and a half, swap at 93 %: both are told
        p = self.refuted('B10', 'swap is in use on f3: 1955920 KiB')
        self.assertRegex(p.stdout, 'started 36 h 0 min ago')
        for old, new in ((AGE, ''), ('38514 3600', '38515 3600'), ('38514 3600', '38514 -'), ('38514 3600\n', '38514 3600\n38514 5\n')):
            with self.subTest(new):
                self.change('f3', old, new)
                self.refuted('B10', "when Rocky's bhyve was started was not read.*not known")
        self.change('f3', '38514 3600\n', 'FAILED ps\n')  # the whole read counts for nothing then (C1)
        self.refuted('B9 B10 B13', 'a command of the read failed|FAILED ps')
        # The pages as numbers in the reason.
        self.answer('f3', F3_TXT.replace('v_free_count: 113028', 'v_free_count: 100').replace('v_inactive_count: 1256437', 'v_inactive_count: 200'))
        self.refuted('B10', r'100 pages free \+ 200 inactive of 4096 bytes, \+ what the ARC can give back: 3822820176 - 527494912')

    def zrepl(self, text):
        f = self.t / 'f3root/usr/local/etc/zrepl/zrepl.yml'
        f.parent.mkdir(parents=True, exist_ok=True)
        f.write_text(text)

    JOB = 'jobs:\n  - name: lab\n    type: snap\n    filesystems:\n%s    snapshotting:\n      type: periodic\n'

    def test_b11_a_zrepl_job_covers_the_dataset_and_check_says_the_line(self):
        self.zrepl(self.JOB % '      "zroot<": true\n')
        p = self.refuted('B11', 'a zrepl job on f3 covers')
        self.assertIn('  B11:     "zroot/hfs-canary<": false\n', p.stdout)
        # The file may be rendered by a configuration tool: the refusal says where the line is put, and names no repository.
        self.assertIn("Change it where the file is made: in the configuration tool's source if one renders the file, else in the file; then 'zrepl configcheck' and one 'service zrepl restart'", p.stdout)
        self.assertNotRegex(p.stdout, r'A person adds|git|github|codeberg')
        self.assertIn("B11: canary-dataset.sh create (dry run): FAIL a zrepl job selects the dataset with 'zroot<'", p.stdout)
        # What is not read in full counts as covering, with the same line.
        self.zrepl(self.JOB % '      "zroot<": true\n\t"zroot/hfs-canary<": false\n')
        p = self.refuted('B11', 'a zrepl job on f3 covers')
        self.assertIn('"zroot/hfs-canary<": false', p.stdout)
        # With the line that a person adds, as check printed it, the point is true.
        self.zrepl(self.JOB % ('      "zroot<": true\n      "zroot/hfs-canary<": false\n'))
        self.passes()

    def test_b11_the_pool(self):
        state = json.loads((self.t / 'fake/zfs.json').read_text())
        state['pools']['zroot']['health'] = 'DEGRADED'
        self.zfs(state)
        p = self.refuted('B11', 'DEGRADED, not ONLINE')
        self.assertNotIn('zrepl', p.stdout)
        state['pools']['zroot'].update(health='ONLINE', free=20 * GIB)
        self.zfs(state)
        self.refuted('B11', 'the dry run of canary-dataset.sh create did not pass')
        (self.t / 'fake/zfs.json').write_text('{')
        self.refuted('B11', 'did not pass')

    def test_b11_an_answer_that_only_looks_good(self):
        """Status 0 with a FAIL line, and a last line that is not the dry run's."""
        self.faults('f3-dataset rc 0')
        self.refuted('B11', 'did not pass')

    def test_b12_switch_card_and_nfs_utils(self):
        for key, old, new, why in (('f3-net', 'switch hfsnfs: present', 'switch hfsnfs: absent', 'no switch hfsnfs'),
                                   ('f3-net', 'switch hfsnfs: present\n', '', 'no switch hfsnfs'),
                                   ('rocky-lan', 'network1: enp0s5f1 (MAC 02:00:00:00:00:01)\n', '', 'second network card is not there'),
                                   ('rocky-lan', 'PASS lan-check', 'FAIL lan-check', 'second network card is not there'),
                                   ('rocky-status', 'nfs-utils-2.5.4-45.el9.x86_64', 'package nfs-utils is not installed', 'nfs-utils is not installed')):
            with self.subTest(why=why, new=new):
                self.change(key, old, new)
                self.refuted('B12', why)
                self.good(key)

    def test_b13_what_an_earlier_run_left_on_f3(self):
        for key, old, new, why in (('f3-more', 'jails:\n', 'jails: hfsnfs7\n', 'a jail or an epair is left: hfsnfs7'),
                                   ('f3-more', 'vm-hfsnfs tap0 tap1', 'vm-hfsnfs tap0 tap1 epair0a', 'a jail or an epair is left: epair0a'),
                                   ('f3-more', 'jails:\n', 'jails: FAILED jls: no\n', 'jails and interfaces were not read'),
                                   ('f3-more', '== interfaces\ninterfaces: re0 lo0 vm-public pflog0 vm-hfslab wg0 vm-hfsnfs tap0 tap1\n', '', 'jails and interfaces were not read'),
                                   ('f3-more', '== zfs calls\n', '== zfs calls\n 812 zfs destroy zroot/hfs-canary/canary-20261224-r7\n', 'a changing zfs command still runs'),
                                   ('f3-more', '== end\n', '', 'was not read to its end'),
                                   ('f3-more', '== keep\n', '== keep\nFAILED ls\n', 'was not read to its end'),
                                   ('f3', '== daemons\n', '== daemons\n 77 /var/tmp/x/bin/homelabfs nfs-serve --config /var/tmp/hfs-nfs7-nfs7-20261223-r9/w6/config.json\n', 'an nfs-serve process runs'),
                                   ('f3', '== sockstat\n', '== sockstat\nroot homelabfs 77 5 tcp4 *:32049 *:*\n', 'listens on port 32049')):
            with self.subTest(why=why, new=new):
                self.change(key, old, new)
                self.refuted('B13', why)
                self.good(key)

    def test_b13_what_an_earlier_run_left_on_rocky(self):
        self.answer('rocky-pins', 'PIN 4242 nfs /mnt/a\n', 1)
        self.refuted('B13', 'a mount from the server is left, or could not be ruled out')
        self.good('rocky-pins')
        for text, why in (('LEFT connection hfsnfs\nLEFT END\n', 'still there: connection hfsnfs'), ('LEFT table inet hfsnfs7\nLEFT holder 55\nLEFT END\n', 'table inet hfsnfs7, holder 55'),
                          ('LEFT connection hfsnfs\n', 'were not read'), ('', 'were not read')):
            with self.subTest(text):
                self.answer('rocky-left', text)
                self.refuted('B13', why)
        self.good('rocky-left')

    def test_b13_the_keep_directories_of_a_canary_on_both_hosts(self):
        """C3 of the review of rk5: who removes them is said, and what is left is a point of check."""
        for key, host in (('f3-more', 'f3'), ('rocky-keep', 'Rocky')):
            for old, new, why in (('== keep\n', '== keep\ncanary-20261224-r7\n', '%s: /var/tmp/hfs-nfs7-keep/canary-20261224-r7 of a canary is left: its cleanup removes it, after a failed canary a person' % host),
                                  ('== run dirs\n', '== run dirs\n/var/tmp/hfs-nfs7-canary-20261224-r7\n', '%s: the run directory /var/tmp/hfs-nfs7-canary-20261224-r7 of a canary is left' % host),
                                  ('== run dirs\n', '== run dirs\n/var/tmp/hfs-nfs7-%s\n' % RUN, 'the run directory /var/tmp/hfs-nfs7-%s' % RUN),
                                  ('== run dirs\n', '== run dirs\n/var/tmp/hfs-nfs7-PINNED\n', '%s: the marker of a pin' % host)):
                with self.subTest(host=host, new=new):
                    self.change(key, old, new)
                    self.refuted('B13', why)
                    self.good(key)
        # A finished window's directories stay, as its W0 accepts them.
        self.change('f3-more', '== run dirs\n', '== run dirs\n/var/tmp/hfs-nfs7-nfs7-20261223-r9\n')
        self.passes()

    def test_b13_a_canary_that_a_person_closed_as_kept(self):
        """Its directories stay on the hosts; a later canary is not refused for them, and for no other's."""
        left = lambda: (self.change('f3-more', '== keep\n', '== keep\ncanary-20261224-r7\n'),
                        self.answer('f3-more', (self.t / 'answers/f3-more').read_text().replace('== run dirs\n', '== run dirs\n/var/tmp/hfs-nfs7-canary-20261224-r7\n')))
        left()
        self.refuted('B13', 'the run directory /var/tmp/hfs-nfs7-canary-20261224-r7 of a canary is left')
        text = '# Kept\n'
        kept = ('intent dataset', 'result dataset rc=0', 'kept the volume canary was served', 'closed-kept by-hand KEPT.md=%s' % hashlib.sha256(text.encode()).hexdigest(), 'undone')
        d = self.canary(self.results, lines=kept)
        self.refuted('B13', 'of a canary is left')  # the line names a KEPT.md that is not there
        (d / 'KEPT.md').write_text(text + 'more\n')
        self.refuted('B13', 'of a canary is left')  # or that is another text
        (d / 'KEPT.md').write_text(text)
        self.passes()
        self.change('rocky-keep', '== keep\n', '== keep\ncanary-20261224-r8\n')  # another canary's
        self.refuted('B13', 'Rocky: /var/tmp/hfs-nfs7-keep/canary-20261224-r8 of a canary is left')
        self.good('rocky-keep')
        for lines, points in ((kept[:-1], 'B8 B13'), (kept[:2] + ('undone',), 'B13'), (kept + ('intent dataset',), 'B8 B13')):
            with self.subTest(lines=lines[-1]):
                (d / 'journal').write_text(''.join('2026-12-24T10:%02d:00Z %s\n' % (i, l) for i, l in enumerate(lines)))
                self.refuted(points, 'of a canary is left')
        shutil.rmtree(d)  # no folder says that it was closed
        self.refuted('B13', 'of a canary is left')

    def test_b13_a_run_name_is_used_once(self):
        """C6: a journal that owes nothing, or a state, says that the run was there."""
        (self.e / 'journal').write_text('2026-12-25T10:00:00Z intent dataset\n2026-12-25T10:00:01Z result dataset rc=0\n2026-12-25T11:00:00Z undone\n')
        self.refuted('B13', 'a run name is used once')
        (self.e / 'journal').unlink()
        (self.e / 'state.json').write_text('{}')
        self.refuted('B13', 'a run name is used once')

    def test_b13_this_run_s_own_journal(self):
        (self.e / 'journal').write_text('2026-12-25T10:00:00Z intent prepare\n')
        self.refuted('B13', "this run's own journal has steps \\(prepare was cut off\\): check is for before prepare")

    # --- a read that was cut off, failed, or is not whole ---------------------------------

    def test_a_read_that_the_time_limit_ended_is_not_known_and_not_tried_again(self):
        """K8: the driver's own limit on each call. Never failed, never done, never a second try."""
        for keys in (READS[:4], READS[4:]):
            with self.subTest(keys):
                (self.t / 'calls').unlink(missing_ok=True)
                self.faults(''.join('%s hang\n' % k for k in keys))
                p = self.check(CANARY_CALL_S='2')
                self.assertEqual(p.bad, set(' '.join(CARRIES[k] for k in keys).split()), p.stdout)
                for key in keys:
                    lines = [l for l in p.stdout.splitlines() if "the read '%s'" % key in l]
                    self.assertTrue(lines, key)
                    for line in lines:
                        self.assertIn("was ended by the driver's time limit of 2 s: not known", line)
                        self.assertNotRegex(line, r'failed|done|passed')
                    self.assertEqual([k for k, _ in self.calls()].count(key), 1, key)
        self.faults()
        self.passes()

    def test_one_cut_read_refutes_its_points_only(self):
        self.faults('rocky-lan hang')
        self.refuted('B12', "the read 'rocky-lan' was ended by the driver's time limit of 2 s: not known", CANARY_CALL_S='2')

    def test_a_call_that_ssh_lost_is_tried_three_times_and_counts_as_not_true(self):
        self.faults(''.join('%s rc 255\n' % k for k in READS))
        p = self.check()
        self.assertEqual(p.bad, set(' '.join(CARRIES.values()).split()), p.stdout)
        for key in READS:
            self.assertEqual([k for k, _ in self.calls()].count(key), 3, key)
        self.assertNotIn('not known', p.stdout)
        self.assertRegex(p.stdout, r"B12: the read 'f3-net' failed \(status 255")

    def test_the_time_limit_of_a_call_is_a_number_in_its_range(self):
        """C6: timeout 0 is no limit at all."""
        for bad in ('0', '601', ' ', '1e2', '-1', '0x10'):
            with self.subTest(bad):
                for action in ('check', 'status'):
                    p = self.do(action, CANARY_CALL_S=bad)
                    self.assertEqual(p.returncode, 2, p.stdout)
                    self.assertIn('REFUSED CANARY_CALL_S is', p.stderr)
        self.assertEqual(self.calls(), [])

    def test_what_a_tool_answered_is_not_asked_again(self):
        self.faults('rocky-lan rc 1\nf3-net rc 2\n')
        self.refuted('B12', "the read 'f3-net' failed \\(status 2")
        self.assertEqual(sorted(k for k, _ in self.calls()), sorted(READS))

    def test_a_read_without_its_last_line_is_not_known(self):
        """C1: a text that was cut on its way runs its first lines, or none, and ends with 0."""
        for key, text, points, why in (
                ('f3', F3_TXT.replace('== end\n', ''), 'B9 B10 B13', "the read 'f3' did not come to its last line '== end'.*not known"),
                ('f3', F3_TXT[:F3_TXT.index('== sysctl')], 'B9 B10 B13', "did not come to its last line"),
                ('rocky-pins', '', 'B13', "the read 'rocky-pins' did not come to its last line 'RESULT NOT PINNED'.*not known"),
                ('rocky-pins', 'RESULT NOT PINNED\nmore\n', 'B13', 'did not come to its last line')):
            with self.subTest(key=key, text=text[-30:]):
                self.answer(key, text, 0)
                self.refuted(points, why)
                self.good(key)

    def test_a_command_of_the_first_read_that_failed_is_not_known(self):
        """C1: ps, swapinfo, sysctl or vm list failed on f3: its section must not read as "nothing"."""
        for old, new, points in (('== daemons\n', '== daemons\nFAILED ps\n', 'B9 B10 B13'),
                                 ('== sockstat\n', '== sockstat\nx sockstat failed: no\n', 'B9 B10 B13'),
                                 ('net.inet.ip.forwarding: 0\n', 'net.inet.ip.forwarding: 0\nFAILED sysctl\n', 'B9 B10 B13')):
            with self.subTest(new):
                self.change('f3', old, new)
                self.refuted(points, 'f3: a command of the read failed .*not known')
        self.change('f3', 'Device          1K-blocks     Used    Avail Capacity\n' + SWAP_NONE + '\n', 'swapinfo: kvm_open: no\n')
        self.refuted('B10', "f3's swap was not read .*not known")
        self.change('f3-more', '== zfs calls\n', '== zfs calls\nFAILED ps\n')
        self.good('f3')
        self.refuted('B13', 'the processes were not read \\(ps failed\\): not known')

    def test_an_empty_answer_with_status_0_is_not_true(self):
        for key in READS:
            if key == 'f3-dataset':  # the tool runs for real
                continue
            with self.subTest(key):
                self.answer(key, '', 0)
                p = self.check()
                self.assertEqual(p.bad, set(CARRIES[key].split()), p.stdout)
                self.good(key)


class Status(Rig):
    def setUp(self):
        super().setUp()
        self.plan()

    def status(self, **env):
        p = self.do('status', **env)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        return p.stdout

    def test_before_prepare(self):
        out = self.status()
        self.assertIn('lock %s: free\n' % self.lock, out)
        self.assertIn('this run owes: nothing\n', out)
        self.assertIn('mounts from the server on Rocky: none\n', out)
        self.assertRegex(out, r'dataset: (FAIL|REFUSED) ')
        calls = self.calls()
        self.assertEqual(sorted(k for k, _ in calls), ['f3-dataset', 'rocky-pins'])
        self.assertIn(' verify --run %s' % RUN, [c for k, c in calls if k == 'f3-dataset'][0])
        for _, cmd in calls:
            self.assertNotIn('--apply', cmd)
        self.assertFalse((self.e / 'journal').exists())
        self.assertEqual(self.lock.read_text(), 'no run yet\n')

    def test_what_it_says_of_a_journal_a_lock_and_a_pin(self):
        (self.e / 'journal').write_text('2026-12-25T10:00:00Z intent prepare\n2026-12-25T10:05:00Z result prepare rc=0\n')
        self.answer('rocky-pins', 'PIN 4242 nfs /mnt/a\n', 1)
        with open(self.lock, 'r+') as f:
            fcntl.flock(f, fcntl.LOCK_EX)
            out = self.status()
        self.assertIn('lock %s: held, no run yet\n' % self.lock, out)
        self.assertIn('2026-12-25T10:05:00Z result prepare rc=0\n', out)
        self.assertIn('this run owes: prepare is not undone\n', out)
        self.assertIn('mounts from the server on Rocky: left, or not read', out)

    def test_a_pin_check_without_its_last_line_is_not_none(self):
        for text in ('', 'PIN 4242 nfs /mnt/a\n'):
            with self.subTest(text):
                self.answer('rocky-pins', text, 0)
                out = self.status()
                self.assertIn('mounts from the server on Rocky: not known: pin-check did not come to its last line', out)
                self.assertNotIn('Rocky: none', out)

    def test_a_call_that_was_cut_off_is_not_known(self):
        for key, start in (('rocky-pins', 'mounts from the server on Rocky: '), ('f3-dataset', 'dataset: ')):
            with self.subTest(key):
                (self.t / 'calls').unlink(missing_ok=True)
                self.faults('%s hang' % key)
                out = self.status(CANARY_CALL_S='2')
                line = [l for l in out.splitlines() if l.startswith(start)][0]
                self.assertIn("was ended by the driver's time limit of 2 s: not known", line)
                self.assertNotRegex(line, r'failed|none|done')
                self.assertEqual([k for k, _ in self.calls()].count(key), 1)


class Static(unittest.TestCase):
    def test_parse_lint_and_function_length(self):
        tool = HERE / 'canary-window.sh'
        subprocess.run(['bash', '-n', str(tool)], check=True)
        with self.subTest(part='shellcheck'):  # of its own, so that a skip is seen (hl5)
            if not shutil.which('shellcheck'):
                self.skipTest('shellcheck is not installed: the lint of canary-window.sh did not run')
            p = subprocess.run(['shellcheck', '-x', '-P', str(HERE), '-e', 'SC2015', '-S', 'warning', str(tool)], capture_output=True, text=True)
            self.assertEqual(p.returncode, 0, p.stdout)
        name, start = None, 0
        for i, line in enumerate(tool.read_text().splitlines()):
            if line.endswith('() {'):
                name, start = line, i
            elif line == '}' and name:
                self.assertLess(i - start + 1, 50, name)
                name = None

    def test_it_holds_no_changing_command(self):
        """The driver's own file: no --apply reaches a tool from it, no vm, service or zfs command is in its texts (canary-steps.sh: test_canary_steps.py)."""
        text = (HERE / 'canary-window.sh').read_text()
        code = [l for l in text.splitlines() if not l.lstrip().startswith('#')]
        # The two lists of names that `check` asks `command -v` for (B12): words only, and read by tools_text and tools_there alone.
        lists = [l for l in code if re.fullmatch(r"NEEDS_(F3|ROCKY)='[a-z0-9 -]+'", l)]
        self.assertEqual(len(lists), 2)
        code = [l for l in code if l not in lists]
        for word in ('"${AF[@]}"', 'vms.sh', 'vm start', 'vm stop', 'zfs destroy "', 'zfs create "', ' rm ', 'kill ', 'doas -n /bin/sh -c'):
            self.assertFalse([l for l in code if word in l], word)


if __name__ == '__main__':
    unittest.main()
