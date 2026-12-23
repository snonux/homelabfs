"""Each NFS7 step's dry run on the hosts as the step before it left them.

Fill r3 (docs/lab/results/20261218-nfs7-r3/W4.log) stopped at W4's dry run:
the driver stages homelabfs on f3 only with --apply, but nfs7-serve.sh
volume-init required the staged binary before its own dry-run branch. The
window fakes answered every tool call with exit 0, so no test saw it. Here
the real nfs7-serve.sh and nfs7-client.sh run in fake f3 and Rocky roots
(test_nfs7_window's FAKE_SSH, "real" mode), staging writes into those roots,
and the roots keep their state from step to step: W0-W5c run with --apply
through the real driver; the state W6, W7 and W8's applies leave is made
by the real tools' own applies (staging, volume-init, start, stop, mark),
except the namespace holder, which those steps end with ns-down. Before
each apply, that step's dry run runs and must pass, call only read-only
commands, and leave both roots unchanged. The rollback's dry run is checked
the same way after W4, W5c and W8.
"""
from pathlib import Path
import json
import os
import shutil
import tempfile
import time
import unittest

import nfs7_fixtures as fx
import test_nfs7_tools as T
import test_nfs7_window as W

RUN = W.RUN
F3_FAKES = dict(T.SERVE_FAKES)
VOLUMES_W8 = ['w8-%s-%s' % (p, s) for p in ('p1', 'p2', 'p3') for s in 'abcdef']


class RealHosts(W.Hosts):
    """W.Hosts whose f3 and Rocky run the real serve and client tools in
    fake roots (the Rocky root under /var/tmp, nfs-guard.sh's run base)."""

    def __init__(self, cleanup):
        super().__init__(cleanup)
        (self.t / 'hbin').write_text(T.HOMELABFS)  # the staged homelabfs must run on the fake f3
        kinds = json.loads((self.t / 'kinds.json').read_text())
        kinds[W.sha(self.t / 'hbin')] = 'homelabfs.bin'
        (self.t / 'kinds.json').write_text(json.dumps(kinds))
        rocky_tmp = Path(tempfile.mkdtemp(prefix='nfs7-rocky-', dir='/var/tmp'))
        cleanup(shutil.rmtree, rocky_tmp, True)
        self.roots = {'f3': self.t / 'f3root', 'rocky': rocky_tmp / 'root'}
        for side, fakes in (('f3', F3_FAKES), ('rocky', T.CLIENT_FAKES)):
            self.roots[side].mkdir()
            (self.t / ('root-' + side)).write_text(str(self.roots[side]))
            for d in ('-bin', '-fake'):
                (self.t / (side + d)).mkdir()
            T.start(self.t / (side + '-fake'))
            for name, body in dict(T.COMMON, **fakes).items():
                p = self.t / (side + '-bin') / name
                p.write_text(body if body.startswith('#!') else '#!/bin/sh\n' + body + '\n')
                p.chmod(0o755)
        fake = self.t / 'f3-fake'
        (fake / 'swapinfo').write_text(fx.NOT_RECORDED['swapinfo'])
        (fake / 'bridge-hfsnfs').write_text(fx.NOT_RECORDED['ifconfig vm-hfsnfs'])
        (fake / 'pf').write_text(''.join(l + '\n' for l in fx.section(fx.f3_a(), 'pf')))
        (self.t / 'real').touch()
        cleanup(self.reap)
        self.rundir = self.roots['f3'] / ('var/tmp/hfs-nfs7-%s' % RUN)
        self.rocky_rundir = self.roots['rocky'] / ('var/tmp/hfs-nfs7-%s' % RUN)

    def reap(self):
        for vol in self.rundir.glob('*/config.json'):
            (vol.parent / 'deadman.stop').write_text('test end\n')
        spawned = self.t / 'f3-fake/spawned'
        for pid in (spawned.read_text().split() if spawned.exists() else []):
            try:
                os.kill(int(pid), 15)
            except ProcessLookupError:
                pass
        time.sleep(0.3)

    def tree(self):
        return T.tree(*self.roots.values())

    def settle(self):
        """Each dead-man told to end has ended: under the volume lock it
        drops deadman.pid, then frees the lock as it exits (task n65)."""
        deadline = time.time() + 15
        for stop in self.rundir.glob('*/deadman.stop'):
            while ((stop.parent / 'deadman.pid').exists() or (stop.parent / 'lock').exists()) \
                    and time.time() < deadline:
                time.sleep(0.05)

    def driver(self, body):
        """BODY in the sourced driver, as an apply of this run."""
        p = self.bash('RUN=%s E=%s APPLY=1 AF=(--apply)\n%s' % (RUN, self.e, body))
        if p.returncode:
            raise AssertionError(p.stdout[-2000:] + p.stderr[-2000:])

    def passed(self, *steps):
        """Steps whose apply the tools below stand in for, entered as passed."""
        f = self.e / 'state.json'
        state = json.loads(f.read_text()) if f.exists() else {}
        state.update({s: {'outcome': 'passed'} for s in steps})
        f.write_text(json.dumps(state))


def serve_cycle(vol):
    """A lifetime of VOL started and stopped by the real nfs7-serve.sh, as
    each W6-W8 drill leaves it (stopped, dead-man told to end)."""
    return 'serve start --name %s --apply && serve stop --name %s --pin clear --apply\n' % (vol, vol)


class StepDryRuns(unittest.TestCase):
    """r3's rule for every step: (a) dry run, (b) compare, (c) apply. The
    dry run must pass on what the previous step's apply left."""

    @classmethod
    def hosts(cls):
        return RealHosts(cls.addClassCleanup)

    @classmethod
    def setUpClass(cls):
        h = cls.h = cls.hosts()
        p = h.main('plan', '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1')
        if p.returncode:
            raise AssertionError(p.stderr)
        cls.dry, cls.roots_before, cls.applied = {}, {}, {}
        for step in ['W0', 'W1', 'W1a', 'W1b', 'W2', 'W3', 'W4', 'W5', 'W5b', 'W5c']:
            if step in ('W1a', 'W4', 'W5', 'W5b', 'W5c'):
                cls.dry_run(step)
            p = h.main('preflight') if step == 'W0' else h.main('run', '--step', step, '--apply')
            if p.returncode:
                raise AssertionError('%s apply\n%s\n%s' % (step, p.stdout[-3000:], p.stderr[-2000:]))
            cls.applied[step] = p.stdout
            if step == 'W1a':
                cls.after_w1a = cls.f3_state()
            if step == 'W4':
                cls.after_w4 = [(h.rundir / 'bin/homelabfs').is_file(), (h.rundir / 'w6/config.json').is_file(),
                                (h.rundir / 'bin.sha256').read_text().strip()]
                cls.dry_run('rollback after W4', 'rollback')
        cls.dry_run('rollback after W5c', 'rollback')
        cls.dry_run('W6')
        # W6's apply, as the real tools leave it: nfs7-client.py staged in
        # Rocky's 0700 run directory (the holder ends with ns-down), w6 run
        # and stopped.
        h.driver('client() { :; }\nstage_rocky\n' + serve_cycle('w6') + 'journal "intent W6"\n')
        h.passed('W6')
        cls.dry_run('W7')
        h.driver(serve_cycle('w6') + 'serve mark --name w6 --passed --apply\njournal "intent W7"\n')  # W7: restart, verdict
        h.passed('W7')
        cls.dry_run('W8')
        # REVIEW-a55b round 6: a staged binary W4 left must be checked in W8's
        # dry run too. One line appended, the dry run, then the binary back.
        staged = h.rundir / 'bin/homelabfs'
        good = staged.read_bytes()
        staged.write_bytes(good + b'# changed after W4\n')
        cls.dry_run('W8', key='W8 changed binary')
        staged.write_bytes(good)
        h.driver(''.join('journal "intent vol %s"\nserve volume-init --name %s --bin-sha "$(plan_get artifacts homelabfs)" --apply\n%s'
                         'serve mark --name %s --passed --apply\n' % (v, v, serve_cycle(v), v) for v in VOLUMES_W8)
                 + 'journal "intent W8"\n')
        h.passed('W8')
        cls.dry_run('rollback after W8', 'rollback')
        # bc5 review round 1, B1: with the pin held (Rocky's pin-check exits
        # 3) the dry run ended on a tool's line; now on the driver's own.
        (h.t / 'rocky-pinned').touch()
        cls.dry_run('rollback pinned', 'rollback')
        (h.t / 'rocky-pinned').unlink()
        cls.dry_run('W9', 'cleanup')
        h.settle()
        p = h.main('cleanup', '--apply')
        if p.returncode:
            raise AssertionError('W9 apply\n%s\n%s' % (p.stdout[-3000:], p.stderr[-2000:]))
        cls.after_w9 = cls.f3_state()
        cls.jail_journal = (h.roots['f3'] / ('var/tmp/hfs-nfs7-keep/%s/jail.journal' % RUN)).read_text()

    @classmethod
    def f3_state(cls):
        """Jails, their interfaces and the run directory's entries on f3."""
        s = json.loads((cls.h.t / 'f3-fake/jailmodel.json').read_text())
        entries = sorted(p.name for p in cls.h.rundir.iterdir()) if cls.h.rundir.exists() else []
        return sorted(s['jails']), sorted(s['ifs']), entries

    @classmethod
    def dry_run(cls, name, action='run', key=None):
        h = cls.h
        h.log()
        h.settle()
        cls.roots_before[key or name] = before = h.tree()
        args = ('run', '--step', name) if action == 'run' else (action,)
        p = h.main(*args)
        cls.dry[key or name] = (p, [e['cmd'] for e in h.log() if not W.read_only(e)], h.tree() != before)

    def check(self, name, result=W.DRY_END, rc=0):
        """The dry run's checks; RESULT: its last line, with the step's name
        (task bc5: a dry run never ends in RESULT PASS, as an apply does).
        Every case names its line, the failing ones too (review round 1)."""
        p, changes, changed = self.dry[name]
        out = p.stdout + p.stderr
        self.assertEqual(p.returncode, rc, out[-3000:])
        self.assertNotIn('RESULT PASS', out)
        want = result % name if '%s' in result else result
        self.assertEqual(p.stdout.rstrip('\n').splitlines()[-1], want, out[-3000:])
        self.assertEqual(changes, [], name)
        self.assertFalse(changed, '%s: the dry run changed a fake host' % name)
        return out

    def test_w1a_dry_run_without_a_staged_binary(self):
        """r3's fault (there at W4): f3 holds no run directory, so nothing is
        staged and no jail runs; the dry run prints both and the checks."""
        staged = [k for k in self.roots_before['W1a'] if '/hfs-nfs7-%s/' % RUN in k]
        self.assertEqual(staged, [], 'the fake f3 has a staged file before W1a')
        out = self.check('W1a')
        self.assertIn('+ stage homelabfs', out)
        self.assertIn('+ nfs7-serve.sh volume-init, start --name selftest', out)
        self.assertIn('+ jail -c name=hfsnfs7 path=%s' % self.h.rundir, out)
        self.assertNotIn('stage it first', out)

    def test_w1a_apply_proves_the_path_and_leaves_the_server_jail(self):
        """W1a's real tools on the modelled f3 (nfs7_jailmodel.py): the
        self-test passed, its server and volume are gone, the tester too."""
        out = self.applied['W1a']
        self.assertIn('PASS self-test', out)
        self.assertIn('ok: the daemon counted that refusal (0 -> 1)', out)
        self.assertIn('ok: pf counted no IPv4 packet on vm-hfsnfs hfsnfs7h hfsnfs7th', out)
        self.assertEqual(self.after_w1a, (['hfsnfs7'], ['hfsnfs7h', 'hfsnfs7j'], ['bin', 'bin.sha256', 'serve.journal', 'var']))

    def test_w4_dry_run_after_w1a(self):
        """W4 stages nothing: it uses W1a's binary, checked by its SHA-256."""
        out = self.check('W4')
        self.assertNotIn('+ stage homelabfs', out)

    def test_the_end_state_has_no_jail(self):
        """W9 removes the jail and its epair and keeps the switch; every
        dry run before it left the jail as it was (check: roots unchanged)."""
        self.assertEqual(self.after_w9[:2], ([], []))
        self.assertNotIn('var', self.after_w9[2])
        self.assertIn('result jail-rollback rc=0', self.jail_journal)

    def test_w4_apply_stages_and_checks(self):
        """With --apply the staged binary and its SHA-256 are checked as before."""
        self.assertEqual(self.after_w4, [True, True, W.sha(self.h.t / 'hbin')])

    def test_w5_dry_run_after_w4(self):
        self.check('W5')

    def test_w5b_dry_run_after_w5(self):
        out = self.check('W5b')
        self.assertIn('lan-check --with-nic', out)

    def test_w5c_dry_run_after_w5b(self):
        self.check('W5c')

    def test_w6_dry_run_after_w5c(self):
        """Nothing is staged on Rocky, no holder runs, no lifetime of w6."""
        self.assertFalse([k for k in self.roots_before['W6'] if k.startswith(str(self.h.rocky_rundir))])
        out = self.check('W6')
        self.assertIn('+ stage nfs7-client.py', out)
        self.assertIn('the holder runs', out)
        self.assertIn('the dead-man runs', out)  # W6.5's --g8 stop

    def test_w7_dry_run_after_w6(self):
        self.assertTrue((self.h.rocky_rundir / 'bin/nfs7-client.py').is_file())
        self.assertFalse((self.h.rocky_rundir / 'holder.pid').exists())
        self.check('W7')

    def test_w8_dry_run_stops_on_a_changed_staged_binary(self):
        """The reviewer's probe (REVIEW-a55b round 6): W4 staged bin/homelabfs;
        changed before W8's dry run, that dry run must fail, read-only."""
        p, changes, changed = self.dry['W8 changed binary']
        out = p.stdout + p.stderr
        self.assertNotEqual(p.returncode, 0, out[-3000:])
        self.assertIn('bin/homelabfs does not match --bin-sha', out)
        self.assertEqual(changes, [])
        self.assertFalse(changed, 'the dry run changed a fake host')

    def test_w8_dry_run_after_w7(self):
        """W8 makes its volumes in the step itself: start prints its checks
        for a volume that volume-init only printed."""
        out = self.check('W8')
        self.assertIn('volume-init --apply makes it', out)

    def test_w9_dry_run_after_w8(self):
        self.check('W9')

    def test_rollback_dry_runs(self):
        # 1: Rocky runs with the NIC; NIC and switch stay (review 2, P2)
        stop = 'RESULT STOP rollback rc 1' + W.DRY
        for name, rc, want in (('rollback after W4', 0, W.DRY_END % 'rollback'), ('rollback after W5c', 1, stop),
                               ('rollback after W8', 1, stop), ('rollback pinned', 3, 'RESULT STOP PINNED rollback' + W.DRY)):
            with self.subTest(name):
                self.check(name, result=want, rc=rc)


class W9Twice(unittest.TestCase):
    """bc5 review round 2, B3, with the real nfs7-serve.sh: a W9 whose stop
    of a passed volume fails keeps that volume; a second W9, whose stop then
    finds no live lifetime and passes, must not remove it either. The daemon
    exits 1 on SIGTERM (the fake's term-exit-1), so the first stop fails
    after it ended, as the reviewer made it. The volume is passed and its
    lifetime live, the state of a W7 repeated and cut off."""

    @classmethod
    def setUpClass(cls):
        h = cls.h = RealHosts(cls.addClassCleanup)
        p = h.main('plan', '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1')
        if p.returncode:
            raise AssertionError(p.stderr)
        for step in ['W0', 'W1', 'W1a', 'W1b', 'W2', 'W3', 'W4', 'W5', 'W5b', 'W5c']:
            p = h.main('preflight') if step == 'W0' else h.main('run', '--step', step, '--apply')
            if p.returncode:
                raise AssertionError('%s apply\n%s\n%s' % (step, p.stdout[-3000:], p.stderr[-2000:]))

    def live_passed_w6(self):
        """w6 made, started and marked passed, as W6 and W7 leave it."""
        h, vol = self.h, 'w6'
        h.driver('journal "intent vol %s"\nserve volume-init --name %s --bin-sha "$(plan_get artifacts homelabfs)" --apply\n'
                 'serve start --name %s --apply\nserve mark --name %s --passed --apply\njournal "intent W6"\n'
                 % (vol, vol, vol, vol))
        h.passed('W6', 'W7', 'W8')
        return h, vol

    def test_a_second_w9_keeps_the_volume_the_first_kept(self):
        h, vol = self.live_passed_w6()
        exit1 = h.t / 'f3-fake/term-exit-1'
        exit1.touch()
        first = h.main('cleanup', '--apply')
        exit1.unlink()
        out1 = first.stdout + first.stderr
        self.assertEqual(first.returncode, 1, out1[-3000:])
        self.assertIn('stop of volume %s failed' % vol, out1)
        self.assertTrue((h.rundir / vol).is_dir(), 'the first W9 removed the volume')
        h.settle()
        second = h.main('cleanup', '--apply')
        out2 = second.stdout + second.stderr
        self.assertTrue((h.rundir / vol / 'config.json').exists(), 'the second W9 removed the volume:\n' + out2[-3000:])
        self.assertIn('W9: volume %s kept' % vol, out2)


class W9AfterW9(W9Twice):
    """bc5 review round 3, N1: a W9 after a W9 that passed (and removed the
    volume) said the removed volume's stop failed, "marked failed and kept",
    and ended rc 1: a W9 cut off after its volumes part could never pass.
    Its own rig (W9Twice's setup); W9Twice's test is not run again here."""

    test_a_second_w9_keeps_the_volume_the_first_kept = None

    def test_a_w9_after_a_passing_w9_passes(self):
        h, vol = self.live_passed_w6()
        first = h.main('cleanup', '--apply')
        self.assertEqual(first.returncode, 0, (first.stdout + first.stderr)[-3000:])
        self.assertFalse((h.rundir / vol).exists(), 'the first W9 kept the passed volume')
        h.settle()
        second = h.main('cleanup', '--apply')
        out = second.stdout + second.stderr
        self.assertEqual(second.returncode, 0, out[-3000:])
        self.assertEqual(second.stdout.rstrip('\n').splitlines()[-1], 'RESULT PASS W9')
        self.assertNotIn('marked failed', out)
        self.assertIn('no %s: nothing to stop' % (h.rundir / vol), out)


if __name__ == '__main__':
    unittest.main()
