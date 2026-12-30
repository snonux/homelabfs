"""The run kind `canary` in the lab tools (task rk5, CN3 of docs/design/Canary-plan.md).

A canary is a run named canary-YYYYMMDD-rN. On fake hosts only:

- OldNames: for a run named nfs7-*, every exit status, output, call and written
  file is what origin/main gave before the kind existed (canary_kind_record.py,
  testdata/canary-kind-old-names.json).
- Names, Same, Config, Rocky, Net, Jail: which names are taken; that a canary
  gets the same as a window but for the differences named here; `metrics` in the
  written configuration.
- Lock: a canary and a gate, an NFS window, a fence run or a power cut run keep
  each other out, in both directions: while one runs, and while one owes its end.
- Owed: an unfinished canary is owed, with its way out.

The canary's driver is CN5 and not written: CANARY below takes the lock the way
guestgate.sh's one_lock does, under the canary's name.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_kind.py' -v
"""
from pathlib import Path
import json
import os
import re
import shutil
import subprocess
import tempfile
import time
import unittest

import canary_kind_record as rec
import nfs7_fixtures  # noqa: F401  # a HOME of its own: no test takes the user's lock
import test_nfs7_tools as T
import test_vc5_zc5_review as vz

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
# One piece changed since: the lock's warning names the native suite's folders too (205).
OLD = HERE / 'testdata/canary-kind-old-names.json'
# What the proof before every signal changed for the old names too (review vk5, X1, X10 and Y3, the operator's
# requirement of 2026-12-25: no signal on f3 without it) and alive's three answers (Z1: it asks ps, never `kill -0`
# alone): the host calls of six actions of nfs7-serve.sh, and two
# files in a lifetime that hold when it began. Each with its digest; every other piece is as on main.
PROOF = HERE / 'testdata/canary-kind-proof.json'


def as_wanted():
    return dict(json.loads(OLD.read_text()), **json.loads(PROOF.read_text()))
RUN, C = T.RUN, 'canary-20261218-r1'
CR = 'canary-20261224-r1'


# --- old names -------------------------------------------------------------------------

class OldNames(unittest.TestCase):
    def test_every_piece_is_as_on_main(self):
        """One SHA-256 per piece. A difference names the part, the step and what
        of it; to read it: canary_kind_record.py --text, here and on origin/main."""
        old, want, got = json.loads(OLD.read_text()), as_wanted(), rec.digests(rec.record(HERE))
        self.assertGreater(len(old), 600)
        proof = json.loads(PROOF.read_text())
        self.assertEqual(sorted(re.sub(r'^serve/steps/\d+ (\S+) .*/(calls|[^/]+)$', r'\1 \2', p) for p in proof),
                         ['cleanup calls', 'fail calls', 'hung calls', 'start calls', 'status calls', 'stop calls', 'stop launched.since',
                          'stop server.since'])
        self.assertEqual([p for p in proof if p in old and not p.endswith('/calls')], [], 'only host calls of the old record may differ')
        self.assertEqual(sorted(got), sorted(want), 'the recorded pieces are not the same list')
        self.assertEqual([p for p in want if got[p] != want[p]], [])

    def test_the_record_would_see_a_change(self):
        """A tool that writes one more key, or names another path, for an old
        name changes a digest: the comparison is not empty."""
        lab = Path(tempfile.mkdtemp(prefix='canary-kind-lab-'))
        self.addCleanup(shutil.rmtree, lab, True)
        text = (HERE / 'nfs7-serve.sh').read_text()
        self.assertIn("canary-*) MORE_KEYS=',\"metrics\":true'", text)
        (lab / 'nfs7-serve.sh').write_text(text.replace('canary-*) MORE_KEYS=', '*) MORE_KEYS=', 1))
        want, got = as_wanted(), rec.digests(rec.record(lab, {'serve': rec.serve}))
        changed = [p for p in got if got[p] != want[p]]
        self.assertTrue(any(p.endswith('config.json') for p in changed), changed)

    def test_no_address_in_the_record(self):
        self.assertIsNone(re.search(r'[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+|([0-9a-f]{2}:){5}', OLD.read_text()))


# --- the tools ----------------------------------------------------------------------------

TOOLS = (('nfs7-jail.sh', T.SERVE_FAKES, ['status']), ('nfs7-serve.sh', T.SERVE_FAKES, ['status', '--name', 'w6']),
         ('nfs7-rocky.sh', T.ROCKY_FAKES, ['status']), ('nfs7-client.sh', T.CLIENT_FAKES, ['status']),
         ('nfs7-net.sh', {'vm': T.VM, 'ifconfig': T.IFCONFIG, 'sysrc': T.SYSRC}, ['status']))
BAD = ('canary', 'canary-', 'canary-2026121-r1', 'canary-20261218', 'canary-20261218-r', 'canary-20261218-r1234', 'canary-20261218-r1x',
       'canary-20261218-r1/..', 'canary-20261218-r1 x', 'Canary-20261218-r1', 'xcanary-20261218-r1', 'canary-20261218-R1',
       'canary_20261218-r1', 'canary-nfs7-20261218-r1', 'nfs7-canary-20261218-r1')


def same_but_name(text):
    """A canary's text with a window's name: the two must then be equal."""
    return text.replace(C, RUN).replace('canary-YYYYMMDD-rN', 'nfs7-YYYYMMDD-rN')


class Names(unittest.TestCase):
    def test_the_canary_name_is_taken_and_no_other(self):
        for tool, fakes, action in TOOLS:
            t = rec.Tool(HERE, tool, fakes)
            self.addCleanup(t.keep.close)
            before = T.tree(t.r.root)
            for name in BAD:
                with self.subTest(tool=tool, name=name):
                    p = t.call(action[0], '--run', name, *action[1:])
                    self.assertEqual((p.returncode, p.stdout, p.calls), (2, '', []), p.stderr)
                    self.assertTrue(p.stderr.startswith('Usage: ' + tool), p.stderr)
                    self.assertEqual(('canary-YYYYMMDD-rN' in p.stderr, 'nfs7-YYYYMMDD-rN' in p.stderr),
                                     (name.startswith('canary'), not name.startswith('canary')), p.stderr)
            self.assertEqual(T.tree(t.r.root), before, tool)
            with self.subTest(tool=tool, name=C):
                self.assertNotEqual(t.call(action[0], '--run', C, *action[1:]).returncode, 2)


class Same(unittest.TestCase):
    """What a canary gets is what a window gets, with its name in every path."""

    def both(self, part):
        old, new = rec.pieces(part(HERE)), rec.pieces(part(HERE, C))
        new = {same_but_name(k): same_but_name(v) for k, v in new.items()}
        self.assertEqual(sorted(new), sorted(old))
        return old, {k for k in old if new[k] != old[k]}, new

    def test_jail(self):
        old, differ, _ = self.both(rec.jail)
        self.assertEqual(differ, set())
        self.assertIn('var/tmp/hfs-nfs7-%s' % RUN, ''.join(old))  # the run directory, from the name

    def test_client(self):
        self.assertEqual(self.both(rec.client)[1], set())

    def test_serve_but_for_metrics(self):
        old, differ, new = self.both(rec.serve)
        config = '/files/var/tmp/hfs-nfs7-%s/w6/config.json' % RUN
        # The dry run's line, and the file as it is after volume-init and after the stop.
        self.assertEqual(sorted(re.sub(r'^steps/\d+ (\S+) .*?(/stdout|/files/.*)$', r'\1\2', k) for k in differ),
                         sorted(['volume-init/stdout', 'volume-init' + config, 'stop' + config]))
        for k in differ:
            self.assertEqual(json.loads(new[k]).replace(', metrics on', '').replace(',"metrics":true', ''), json.loads(old[k]), k)


class Config(unittest.TestCase):
    def setUp(self):
        self.t = rec.Tool(HERE, 'nfs7-serve.sh', dict(T.SERVE_FAKES, uuidgen='echo 0F0E0D0C-0B0A-4908-8706-050403020100'))
        self.addCleanup(self.t.keep.close)
        T.serve_host(self.t.r)

    def init(self, run, *more):
        rundir = self.t.r.root / ('var/tmp/hfs-nfs7-%s' % run)
        (rundir / 'bin').mkdir(parents=True)
        (rundir / 'bin/homelabfs').write_text(T.HOMELABFS)
        (rundir / 'bin/homelabfs').chmod(0o700)
        rec.model.ready_jail(self.t.r.fake, rundir)
        p = self.t.call('volume-init', '--run', run, '--name', 'w6', '--bin-sha', T.sha(rundir / 'bin/homelabfs'), *more)
        self.assertEqual(p.returncode, 0, p.stderr)
        return p, rundir / 'w6/config.json'

    def test_metrics_is_on_for_a_canary_only(self):
        _, old = self.init(RUN, '--apply')
        _, new = self.init(C, '--apply')
        self.assertTrue(new.read_text().endswith(',"metrics":true}\n'))
        self.assertEqual(new.read_text().replace(',"metrics":true}', '}'), old.read_text())
        self.assertIs(json.loads(new.read_text())['metrics'], True)
        self.assertNotIn('metrics', json.loads(old.read_text()))
        self.assertEqual([oct(f.stat().st_mode & 0o777) for f in (old, new)], ['0o600', '0o600'])

    def test_a_dry_run_says_it(self):
        self.assertNotIn('metrics', self.init(RUN)[0].stdout)
        p, config = self.init(C)
        self.assertIn(' bytes, metrics on), volume-init --disposable-validation\n', p.stdout)
        self.assertFalse(config.exists())

    def test_the_small_volume_of_the_gate_too(self):
        """guestgate-f3.sh's init-small is this volume-init: a canary's has the key."""
        text = (HERE / 'guestgate-f3.sh').read_text()
        self.assertIn('volume_init', text)
        self.assertNotIn('nfs_logical_bytes', text)  # it writes no configuration of its own


class Rocky(unittest.TestCase):
    def setUp(self):
        self.t = rec.Tool(HERE, 'nfs7-rocky.sh', T.ROCKY_FAKES)
        self.addCleanup(self.t.keep.close)
        T.rocky_host(self.t.r)
        self.t.r.path('proc/1/mountinfo').write_text(T.MOUNTINFO_ROOT)
        (self.t.r.root / 'var/tmp').mkdir(parents=True, exist_ok=True)

    def test_w1_is_not_a_canarys(self):
        before = T.tree(self.t.r.root)
        for args in (['dry-run'], ['prep-packages'], ['prep-packages', '--apply'], ['lan-pin', '--apply'], ['lan-unpin', '--apply'],
                     ['nm-private', '--apply'], ['rollback', '--packages'], ['rollback', '--packages', '--apply']):
            with self.subTest(args):
                p = self.t.call(args[0], '--run', C, *args[1:])
                self.assertEqual((p.returncode, p.stdout, p.calls), (2, '', []), p.stderr)
                self.assertTrue(p.stderr.startswith('REFUSED a canary '), p.stderr)
        self.assertEqual(T.tree(self.t.r.root), before)

    def test_what_a_canary_does_is_as_a_windows(self):
        """prep-net, status, pin-check and rollback: the same lines, calls and files."""
        steps = (['prep-net'], ['prep-net', '--apply'], ['status'], ['pin-check'], ['pin-check', '--apply'], ['lan-check'], ['boot-check'],
                 ['rollback'], ['rollback', '--apply'], ['status'])
        out = {}
        for run in (RUN, C):
            t = rec.Tool(HERE, 'nfs7-rocky.sh', T.ROCKY_FAKES)
            T.rocky_host(t.r)
            t.r.path('proc/1/mountinfo').write_text(T.MOUNTINFO_ROOT)
            (t.r.root / 'var/tmp').mkdir(parents=True, exist_ok=True)
            for args in steps:
                t.call(args[0], '--run', run, *args[1:])
            out[run] = {same_but_name(k): same_but_name(v) for k, v in rec.pieces(t.end()).items()}
        self.assertEqual(out[C], out[RUN])
        self.assertEqual(out[RUN]['steps/01 prep-net --run %s --apply/rc' % RUN], '0')


class Net(unittest.TestCase):
    def setUp(self):
        self.t = rec.Tool(HERE, 'nfs7-net.sh', {'vm': T.VM, 'ifconfig': T.IFCONFIG, 'sysrc': T.SYSRC})
        self.addCleanup(self.t.keep.close)
        self.t.r.path('zroot/bhyve/rocky/rocky.conf').write_text(T.CONF)
        self.t.r.path('zroot/bhyve/rocky/vm-bhyve.log').write_text(T.VMLOG)
        T.f3_host(self.t.r)

    def test_a_canary_only_reads(self):
        before = T.tree(self.t.r.root)
        for args in (['dry-run'], ['switch-apply'], ['switch-apply', '--apply'], ['nic-apply', '--apply'], ['rollback', '--pin-clear', '--apply'],
                     ['undo-check'], ['status', '--apply']):
            with self.subTest(args):
                p = self.t.call(args[0], '--run', C, *args[1:])
                self.assertEqual((p.returncode, p.stdout, p.calls), (2, '', []), p.stderr)
                self.assertTrue(p.stderr.startswith('REFUSED a canary only reads here'), p.stderr)
        old, new = self.t.call('status', '--run', RUN), self.t.call('status', '--run', C)
        self.assertEqual((new.returncode, same_but_name(new.stdout), new.calls), (0, old.stdout, old.calls))
        self.assertEqual(T.tree(self.t.r.root), before)


class Jail(unittest.TestCase):
    def test_a_run_directory_that_is_there_is_kept(self):
        """The canary's dataset is mounted at the run directory before apply (CN2):
        apply takes it as it is, and the rollback leaves it and what it holds."""
        t = rec.Tool(HERE, 'nfs7-jail.sh', T.SERVE_FAKES)
        self.addCleanup(t.keep.close)
        T.f3_host(t.r)
        T.serve_host(t.r)
        t.r.text = t.r.text.replace('\nGONE_S=10\n', '\nGONE_S=1\n')
        rundir = t.r.root / ('var/tmp/hfs-nfs7-%s' % C)
        rundir.mkdir(parents=True, mode=0o700)
        (rundir / 'of-the-dataset').write_text('kept\n')
        p = t.call('apply', '--run', C, '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertFalse([c for c in p.calls if c.startswith('mkdir') and c.endswith(str(rundir))])
        state = json.loads((t.r.fake / 'jailmodel.json').read_text())
        self.assertEqual(state['jails']['hfsnfs7']['path'], str(rundir))
        self.assertEqual(t.call('rollback', '--run', C, '--pin-clear', '--apply').returncode, 0)
        self.assertEqual(sorted(f.name for f in rundir.iterdir()), ['of-the-dataset'])
        self.assertEqual(oct(rundir.stat().st_mode & 0o777), '0o700')


# --- the lock ----------------------------------------------------------------------------

# A canary driver's way to the lock: guestgate.sh's one_lock and gate_end, under
# the canary's own name. `canary_lock cleanup` is the step that only undoes.
CANARY = r'''source "$LAB0/nfs7-window.sh"
RUN=${CANARY_RUN:-canary-20261224-r1} E=$T/c SELF='' APPLY=1
canary_lock() {
	local FRUN=$RUN ACTION=canary-$1 LOCK_LOG=$E/canary.log debts
	take_lock
	debts=$(owing)
	if [ -n "$debts" ]; then
		say "$debts"
		[ "$1" = cleanup ] || die "another run owes its end (the lines above): canary-$1 starts nothing until then"
	fi
	note_lock || [ "$1" = cleanup ] || die "cannot write $LOCK"
}
canary_end() { local FRUN=$RUN ACTION=canary-$1 LOCK_LOG=$E/canary.log; note_lock ended; }
'''
TAKE = dict(vz.TAKE, canary=CANARY + 'go; canary_lock prepare; ' + vz.INSIDE,
            **{'canary cleanup': CANARY + 'go; canary_lock cleanup; ' + vz.INSIDE})
# vz.TAKE's fence and power cut runs take the lock without their look at what is
# owed. Here with it, as fence_window (fence-window.sh) and pc_parse
# (power-cut-window.sh) have it before a window.
LOOK = "take_lock; [ -z \"$(owing)\" ] || { owing; die 'no new window while another run owes a finish: Rocky may be down. First:'; }; "
OWING = dict(TAKE, fence=TAKE['fence'].replace('take_lock; ', LOOK), power=TAKE['power'].replace('take_lock; ', LOOK))
WAIT = 'echo IN; until [ -e "$T/leave" ]; do sleep 0.05; done\n'
OTHERS = ('gate', 'nfs7', 'fence', 'power')
NAMES = {'gate': 'nfs7-20261224-r8', 'nfs7': 'nfs7-20261224-r9', 'fence': 'fence-20261224-r1', 'power': 'power-cut-20261224-r2',
         'canary': CR}
CLEANUP = 'bash %s/c/reviewed/tools/lab/canary-window.sh cleanup --run ' + CR + ' --evidence %s/c --apply'


class World(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='canary-kind-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        rec.lock_world(self.t)
        (self.t / 'c').mkdir()
        for d, run in (('p', 'power-cut-20261224-r2\n'),):
            (self.t / d).mkdir()
            (self.t / d / 'state').write_text('1 plan passed\n')
            (self.t / d / 'run').write_text(run)
        for d in ('n', 'g', 'u', 'own'):  # no journals yet: each test writes what it needs
            (self.t / d / 'journal').unlink()
        self.lock = self.t / '.hfs-fence.lock'
        self.env = dict(os.environ, T=str(self.t), HOME=str(self.t), LAB0=str(HERE), GUESTGATE_LOCK=str(self.t / 'gate.lock'))

    def start(self, kind, inside=None):
        text = TAKE[kind] if inside is None else TAKE[kind].replace(vz.INSIDE, inside)
        self.assertTrue(inside is None or inside in text)
        return subprocess.Popen(['bash', '-c', 'go() { :; }\n' + text, 'driver'], env=self.env, text=True, stdin=subprocess.DEVNULL,
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT)

    def once(self, kind):
        return self.start(kind).communicate(timeout=60)[0]

    def sh(self, text, rc=0):
        p = subprocess.run(['bash', '-c', text], env=self.env, cwd=REPO, text=True, stdin=subprocess.DEVNULL,
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120)
        self.assertEqual(p.returncode, rc, p.stdout)
        return p.stdout

    def journal(self, *lines, d='c', end='\n'):
        text = ''.join('2026-12-24T10:%02d:00Z %s\n' % (i, l) for i, l in enumerate(lines))
        (self.t / d / 'journal').write_text(text[:-1] + end)

    def canary(self, text, rc=0):
        return self.sh(CANARY + text, rc)

    def owed(self, rc=1):
        """What `owed` says, with the test's folder written out (it prints ~)."""
        return self.sh('tools/lab/fence-window.sh owed --evidence %s/e' % self.t, rc).replace('~/', '%s/' % self.t)


class Lock(World):
    def holding(self, kind):
        """KIND has the lock and stays in until leave()."""
        p = self.start(kind, WAIT)
        self.addCleanup(p.stdout.close)
        self.addCleanup(p.kill)
        self.assertEqual(p.stdout.readline(), 'IN\n')  # the first line: nothing was owed or said
        return p

    def leave(self, p):
        (self.t / 'leave').touch()
        self.assertEqual(p.communicate(timeout=30)[0], '')  # nothing more was said
        self.assertEqual(p.returncode, 0)
        (self.t / 'leave').unlink()

    def test_a_canary_that_runs_keeps_every_other_out(self):
        p = self.holding('canary')
        line = self.lock.read_text()
        self.assertRegex(line, r'^pid \d+, %s canary-prepare since \S+, log %s/c/canary\.log\n$' % (CR, self.t))
        for kind in OTHERS + ('canary', 'rollback', 'canary cleanup'):
            with self.subTest(kind):
                out = self.once(kind)
                self.assertNotIn('IN\n', out)
                self.assertIn('REFUSED another driver holds %s: %s' % (self.lock, line.strip()), out)
        self.assertEqual(self.lock.read_text(), line)
        self.assertIn('A DRIVER LIVES (%s)' % line.strip(), self.owed())
        self.leave(p)

    def test_a_gate_a_window_a_fence_or_a_power_cut_run_keeps_a_canary_out(self):
        for kind in OTHERS:
            with self.subTest(kind):
                self.lock.unlink(missing_ok=True)
                p = self.holding(kind)
                line = self.lock.read_text().splitlines()[0]
                self.assertIn(', %s ' % NAMES[kind], line)
                for canary in ('canary', 'canary cleanup'):
                    out = self.once(canary)
                    self.assertNotIn('IN\n', out)
                    self.assertIn('REFUSED another driver holds %s: %s' % (self.lock, line), out)
                self.leave(p)

    def together(self, a, b):
        """Both at the same moment, as vz.Together does it. How many got in."""
        for f in list(self.t.glob('ready.*')) + [self.t / 'go']:
            f.unlink(missing_ok=True)
        ps = [subprocess.Popen(['bash', '-c', vz.GO + TAKE[k], 'driver'], env=self.env, text=True, stdin=subprocess.DEVNULL,
                               stdout=subprocess.PIPE, stderr=subprocess.STDOUT) for k in (a, b)]
        while len(list(self.t.glob('ready.*'))) < 2:
            self.assertEqual([p.poll() for p in ps], [None, None])
            time.sleep(0.01)
        (self.t / 'go').touch()
        out = [p.communicate(timeout=60)[0] for p in ps]
        self.assertNotIn('BOTH', ''.join(out))
        for o in out:
            if 'IN\n' not in o:
                self.assertIn('REFUSED another driver holds', o)
        return sum('IN\n' in o for o in out)

    def test_at_the_same_moment_exactly_one_gets_in(self):
        for kind in OTHERS + ('canary',):
            for a, b in ((kind, 'canary'), ('canary', kind)):
                with self.subTest(a=a, b=b):
                    self.lock.unlink(missing_ok=True)
                    self.assertEqual(self.together(a, b), 1)

    def unfinished(self):
        """A canary that prepared and whose driver ended: it owes its cleanup."""
        (self.t / 'c/journal').unlink(missing_ok=True)
        self.canary('canary_lock prepare; journal "intent prepare"; journal "result prepare rc=0"; canary_end prepare')
        self.assertRegex(self.lock.read_text(), r'^pid \d+, %s canary-prepare since \S+, log %s/c/canary\.log\n$' % (CR, self.t))
        return self.lock.read_text()

    def test_an_unfinished_canary_keeps_every_other_out(self):
        line = self.unfinished()
        way = 'OWES CLEANUP %s (its journal %s/c/journal: prepare is not undone): %s\n' % (CR, self.t, CLEANUP % (self.t, self.t))
        for kind in OTHERS:
            with self.subTest(kind):
                out = self.sh('go() { :; }\n' + OWING[kind], 2).replace('~/', '%s/' % self.t)  # a fence run prints ~
                self.assertNotIn('IN\n', out)
                self.assertIn(way, out)
                self.assertRegex(out, r'REFUSED (another run owes its end|no new window while another run owes a finish)')
                self.assertEqual(self.lock.read_text(), line)

    def test_a_step_that_undoes_gets_in_and_keeps_the_canarys_debt(self):
        self.unfinished()
        self.journal('intent W1a', 'result W1a rc=0', d='n')
        for kind, own in (('rollback', 'nfs7-20261224-r9 rollback'), ('gate cleanup', 'nfs7-20261224-r8 gate-cleanup')):
            with self.subTest(kind):
                out = self.sh(rec.DRIVERS[kind])
                self.assertIn('IN\n', out)
                self.assertIn('OWES CLEANUP %s (' % CR, out)
                lines = self.lock.read_text().splitlines()
                self.assertIn(', %s since ' % own, lines[0])
                self.assertIn('owes a cleanup: %s, log %s/c/journal' % (CR, self.t), lines[1:])
        # The kept form alone still names it, and its cleanup settles it.
        self.assertIn('OWES CLEANUP %s (' % CR, self.owed())
        self.canary('canary_lock cleanup; journal undone; canary_end cleanup')
        self.assertRegex(self.lock.read_text().splitlines()[0], r'^pid \d+, %s canary-cleanup since \S+, owes nothing, log ' % CR)
        self.assertNotIn(CR, self.owed())
        self.assertNotIn('owes a cleanup: %s' % CR, self.lock.read_text())

    def test_an_unfinished_window_or_gate_keeps_a_canary_out(self):
        for before, named in (('a killed window', 'OWES ROLLBACK nfs7-20261224-r9 ('), ('a gate that prepared', 'OWES CLEANUP nfs7-20261224-r8 (')):
            with self.subTest(before):
                self.journal('intent W1a', 'result W1a rc=0', d='n')
                self.journal('intent stage-f3', 'result stage-f3 rc=0', 'intent jail', 'result jail rc=0', d='g')
                text = rec.LOCKS[before] % {'t': self.t}
                self.lock.write_text(text)
                out = self.once('canary')
                self.assertNotIn('IN\n', out)
                self.assertIn(named, out)
                self.assertIn('REFUSED another run owes its end', out)
                self.assertEqual(self.lock.read_text(), text)
                # Its own cleanup still runs, and the other's debt stays named.
                out = self.once('canary cleanup')
                self.assertIn('IN\n', out)
                kept = self.lock.read_text().splitlines()
                self.assertIn(', %s canary-cleanup since ' % CR, kept[0])
                self.assertRegex('\n'.join(kept[1:]), r'owes a (rollback|cleanup): nfs7-20261224-r[89], log %s/[ng]/journal' % self.t)

    def test_a_fence_run_that_owes_keeps_a_canary_out(self):
        (self.t / 'e/state').write_text('1 plan passed\n2 window started\n')
        out = self.once('canary')
        self.assertNotIn('IN\n', out)
        self.assertIn('OWES FINISH fence-20261224-r1 (', out)

    def test_two_canaries(self):
        """A second canary, with its own folder, waits for the first one's cleanup;
        the first one's own next step does not."""
        self.unfinished()
        (self.t / 'c2').mkdir()
        second = dict(self.env, CANARY_RUN='canary-20261224-r2')
        p = subprocess.run(['bash', '-c', CANARY.replace('E=$T/c ', 'E=$T/c2 ') + 'canary_lock prepare; echo IN'], env=second, text=True,
                           stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=60)
        self.assertEqual((p.returncode, 'IN\n' in p.stdout), (2, False), p.stdout)
        self.assertIn('OWES CLEANUP %s (' % CR, p.stdout)
        self.assertIn('IN\n', self.canary('canary_lock watch; echo IN'))


class Owed(World):
    def line(self, text='pid 1, %s canary-watch since 2026-12-24T10:00:00Z, log %s/c/canary.log\n'):
        self.lock.write_text(text % (CR, self.t))

    def test_an_unfinished_canary_is_owed_with_its_cleanup(self):
        self.line()
        self.journal('intent prepare', 'result prepare rc=0', 'intent smoke', 'result smoke rc=0', 'intent watch')
        out = self.owed()
        self.assertEqual([l for l in out.splitlines() if l.startswith('OWES')],
                         ['OWES CLEANUP %s (its journal %s/c/journal: watch was cut off; prepare is not undone; smoke is not undone): %s'
                          % (CR, self.t, CLEANUP % (self.t, self.t))])
        self.assertNotIn('none of the', out)

    def test_the_gates_tool_in_its_copy_does_not_make_it_a_gate(self):
        """The canary's driver stands on guestgate.sh, so its copy holds that file:
        the way out is still the canary's own cleanup."""
        self.line()
        self.journal('intent stage-f3', 'result stage-f3 rc=0', 'intent jail', 'result jail rc=0')
        copy = self.t / 'c/reviewed/tools/lab'
        copy.mkdir(parents=True)
        (copy / 'guestgate.sh').write_text('# a copy\n')
        out = self.owed()
        self.assertIn('jail is not undone; stage-f3 is not undone): %s\n' % (CLEANUP % (self.t, self.t)), out)
        self.assertNotIn('guestgate.sh cleanup', out)

    def test_every_step_counts_for_a_canary(self):
        """A step that the window's list does not know: a debt of a canary, none
        of a window with the same journal."""
        self.journal('intent smoke', 'result smoke rc=0')
        self.journal('intent smoke', 'result smoke rc=0', d='n')
        self.line()
        self.assertIn('OWES CLEANUP %s (its journal %s/c/journal: smoke is not undone)' % (CR, self.t), self.owed())
        self.lock.write_text(rec.LOCKS['a killed window'] % {'t': self.t})
        self.assertIn('none of the', self.owed(0))

    def test_the_kept_form(self):
        self.journal('intent prepare', 'result prepare rc=0')
        self.line('no run yet\nowes a cleanup: %s, log %s/c/journal\n')
        self.assertIn('OWES CLEANUP %s (' % CR, self.owed())

    def test_a_canary_that_did_nothing_owes_nothing(self):
        for lines in ((), ('intent W0', 'result W0 rc=0')):
            with self.subTest(lines):
                (self.t / 'c/journal').unlink(missing_ok=True)
                if lines:
                    self.journal(*lines)
                self.line()
                self.assertIn('none of the', self.owed(0))

    def test_its_cleanup_ends_the_debt(self):
        self.line()
        self.journal('intent prepare', 'result prepare rc=0', 'intent watch', 'undone')
        self.assertIn('none of the', self.owed(0))
        self.journal('intent prepare', 'result prepare rc=0', 'undone', 'intent prepare')
        self.assertIn('OWES CLEANUP %s (its journal %s/c/journal: prepare was cut off)' % (CR, self.t), self.owed())

    def test_a_stop_of_rocky_is_said(self):
        """F3 of the plan stops Rocky: a canary cut there says so."""
        self.line()
        self.journal('intent fail-f3', 'intent rocky-stopped', 'result rocky-stopped rc=0')
        out = self.owed()
        self.assertIn('OWES CLEANUP %s (' % CR, out)
        self.assertIn('Rocky is stopped by this run and not started since', out)

    def test_a_folder_that_is_gone(self):
        self.line()
        shutil.rmtree(self.t / 'c')
        out = self.owed()
        self.assertIn('OWES CLEANUP %s (its journal %s/c/journal: its folder %s/c is not there or cannot be read): bring the folder'
                      % (CR, self.t, self.t), out)
        # Ended and owing nothing, its folder may go.
        self.line('pid 1, %s canary-cleanup since 2026-12-24T10:00:00Z, owes nothing, log %s/c/canary.log\n')
        self.assertIn('none of the', self.owed(0))

    def test_a_cut_line_is_closed_by_a_person_then_the_cleanup_is_owed(self):
        self.line()
        self.journal('intent prepare', 'result prepare rc=0', end='\n2026-12-24T10:0')  # a full disk cut the third line
        out = self.owed()
        m = re.search(r'(?m)^OWES CLOSE-LINE %s \(.*line 3 is no journal line.*closes it: (cd .* && tools/lab/nfs7-window\.sh close-line '
                      r'--line 3 --run %s --evidence %s/c --apply)$' % (CR, CR, self.t), out)
        self.assertIsNotNone(m, out)
        closed = self.sh(m[1])
        self.assertIn('RESULT PASS close-line', closed)
        self.assertIn('closed-by-hand line 3', (self.t / 'c/journal').read_text())
        self.assertRegex(self.lock.read_text().splitlines()[0], r'^pid \d+, %s close-line since \S+, log %s/c/journal$' % (CR, self.t))
        self.assertIn('OWES CLEANUP %s (its journal %s/c/journal: prepare is not undone): %s' % (CR, self.t, CLEANUP % (self.t, self.t)), self.owed())

    def test_close_line_names_the_canarys_folder_by_itself(self):
        out = self.sh(CANARY + 'REPO=$T/repo E=""; parse close-line --run %s --line 1; echo "E=$E"' % CR)
        self.assertIn('E=%s/repo/docs/lab/results/20261224-canary-r1\n' % self.t, out)

    def test_no_other_action_of_the_window_or_the_gate_takes_a_canary(self):
        for tool, actions in (('nfs7-window.sh', ('plan', 'preflight', 'run', 'rollback', 'cleanup', 'undo-w3')),
                              ('guestgate.sh', ('plan', 'check', 'status', 'prepare', 'run', 'cleanup', 'stop'))):
            for action in actions:
                with self.subTest(tool=tool, action=action):
                    out = self.sh('tools/lab/%s %s --run %s --evidence %s/c --apply' % (tool, action, CR, self.t), 2)
                    self.assertRegex(out, r'(?m)^#   (nfs7-window|guestgate)\.sh ')
        self.assertFalse(self.lock.exists())
        self.assertEqual(sorted(f.name for f in (self.t / 'c').iterdir()), [])

    def test_a_line_of_another_kind_is_not_read_as_a_canary(self):
        for text in ('pid 1, canary-2026122-r1 canary-watch since x, log %s/c/canary.log\n',
                     'pid 1, xcanary-20261224-r1 canary-watch since x, log %s/c/canary.log\n',
                     'owes a cleanup: canary-20261224-r1x, log %s/c/journal\n'):
            with self.subTest(text):
                self.lock.write_text(text % self.t)
                self.assertIn('OWES FINISH ? (', self.owed())


class Cures(World):
    """What the review of rk5 asked for (R1 to R4), beside its own tests in test_rk5_review.py."""
    W = 'nfs7-20261224-r9'

    def line(self, run, d):
        self.lock.write_text('pid 1, %s %s since x, log %s/%s/x.log\n' % (run, 'canary-watch' if run == CR else 'W4', self.t, d))

    def test_only_undone_settles_a_canary(self):
        """R1: the steps that end a window's debt are steps like any other in a canary's journal."""
        self.line(CR, 'c')
        for last in (('intent guest0-started', 'result guest0-started rc=0'), ('intent rocky-conf-w0', 'result rocky-conf-w0 rc=0'),
                     ('intent W9', 'result W9 rc=0')):
            with self.subTest(last):
                self.journal('intent prepare', 'result prepare rc=0', *last)
                self.assertIn('OWES CLEANUP ' + CR, self.owed())
        self.journal('intent prepare', 'result prepare rc=0', 'intent W9', 'result W9 rc=0', 'undone')
        self.assertNotIn(CR, self.owed(0))

    def test_a_window_is_still_settled_by_its_w9(self):
        self.line(self.W, 'n')
        self.journal('intent W4', 'result W4 rc=0', d='n')
        self.assertIn('OWES ROLLBACK ' + self.W, self.owed())
        self.journal('intent W4', 'result W4 rc=0', 'intent W9', 'result W9 rc=0', d='n')
        self.assertNotIn(self.W, self.owed(0))

    def test_an_empty_journal_of_a_window_whose_state_names_a_step(self):
        """R2, for a window: it reads as a missing one. With no step in the state it did nothing."""
        self.line(self.W, 'n')
        (self.t / 'n/journal').write_text('')
        (self.t / 'n/state.json').write_text(json.dumps({'W0': {'outcome': 'passed'}}))
        self.assertNotIn(self.W, self.owed(0))
        (self.t / 'n/state.json').write_text(json.dumps({'W0': {'outcome': 'passed'}, 'W1': {'outcome': 'passed'}}))
        said = self.owed()
        self.assertIn('OWES ROLLBACK ' + self.W, said)
        self.assertIn('journal is empty, but a step ran', said)

    def close(self, run, d, line=3):
        return self.sh('tools/lab/nfs7-window.sh close-line --line %d --run %s --evidence %s/%s --apply' % (line, run, self.t, d), None)

    def sh(self, text, rc=0):
        if rc is not None:
            return super().sh(text, rc)
        return subprocess.run(['bash', '-c', text], env=self.env, cwd=REPO, text=True, stdin=subprocess.DEVNULL,
                              stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120).stdout

    def test_close_line_wants_the_folders_own_run(self):
        """R3: the plan's run and the lock's line for the folder; one that disagrees, a plan
        that cannot be read and a folder that nothing names are refused, and nothing is written."""
        cut = dict(end='\n2026-12-24T10:0')
        self.journal('intent prepare', 'result prepare rc=0', **cut)
        before = (self.t / 'c/journal').read_text()
        cases = (('nothing names it', None, None, 'nothing says whose folder'),
                 ('the lock names another', None, self.W, 'is the folder of %s, not of %s' % (self.W, CR)),
                 ('the plan names another', {'run': self.W}, CR, 'is the folder of'),
                 ('the plan is no JSON', '{', CR, 'is the folder of'),
                 ('the plan has no run', {}, CR, 'is the folder of'),
                 ('the plan names two lines', {'run': CR + '\n'}, CR, 'is the folder of'))
        for what, plan, locked, why in cases:
            with self.subTest(what):
                (self.t / 'c/plan.json').unlink(missing_ok=True)
                if plan is not None:
                    (self.t / 'c/plan.json').write_text(plan if isinstance(plan, str) else json.dumps(plan))
                self.lock.write_text('no run yet\n')
                if locked:
                    self.line(locked, 'c')
                lock = self.lock.read_text()
                out = self.close(CR, 'c')
                self.assertIn('REFUSED', out)
                self.assertIn(why, out)
                self.assertEqual((self.t / 'c/journal').read_text(), before)
                self.assertEqual(self.lock.read_text(), lock)
        # Plan and lock agree: it is closed.
        (self.t / 'c/plan.json').write_text(json.dumps({'run': CR}))
        self.line(CR, 'c')
        self.assertIn('RESULT PASS close-line', self.close(CR, 'c'))
        self.assertIn('closed-by-hand line 3', (self.t / 'c/journal').read_text())


class LineNames(unittest.TestCase):
    """R4: grep reads each line by itself, so the whole name is made one line first."""

    def test_the_three_sh_tools_check_the_whole_name(self):
        for tool in ('nfs7-jail.sh', 'nfs7-serve.sh', 'nfs7-net.sh'):
            text = (HERE / tool).read_text()
            check = [l for l in text.splitlines() if 'nfs7|canary' in l and 'grep' in l]
            self.assertEqual(len(check), 1, tool)
            for name, want in (('nfs7-20261218-r1', 0), ('canary-20261218-r1', 0), ('canary-20261218-r1\n', 1), ('nfs7-x\ncanary-20261218-r1', 1),
                               ('canary-20261218-r1\nx', 1), ('\ncanary-20261218-r1', 1), ('canary-20261218-r1/', 1)):
                with self.subTest(tool=tool, name=name):
                    p = subprocess.run(['sh', '-c', 'usage() { exit 1; }\nRUN=$1\n' + check[0], 'sh', name], capture_output=True, text=True)
                    self.assertEqual(p.returncode, want, p.stderr)


if __name__ == '__main__':
    unittest.main()
