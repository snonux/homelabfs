"""Offline tests of the window on a local pair of VMs (task fl5, D6; docs/lab/Old-workspaces-pair.md).

The driver, both scripts and the judge are the real ones; the two VMs are played by
old_workspaces_play.py. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_old_workspaces_pair.py' -v
"""
from pathlib import Path
import concurrent.futures
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

import old_workspaces_judge as verdict
import old_workspaces_play as play

HERE = Path(__file__).resolve().parent
DRIVE, FREEBSD, ROCKY = HERE / 'old-workspaces-pair-drive.py', HERE / 'old-workspaces-pair.sh', HERE / 'old-workspaces-pair-rocky.py'
JUDGE, PLAY = HERE / 'old_workspaces_judge.py', HERE / 'old_workspaces_play.py'
RUN, COMMIT = 'old-pair-20270105-r1', 'c0ffee' + '0' * 34


class Pair:
    """Two played VMs and a laptop in a new directory."""

    def __init__(self, test, fault='', **world):
        self.t = Path(tempfile.mkdtemp(prefix='hfs-pair-')).resolve()
        test.addClassCleanup(shutil.rmtree, self.t, ignore_errors=True)
        for d in ('now', 'fbin', 'rbin', 'lbin', 'bin', 'volume', 'freebsd/var/tmp', 'rocky/var/tmp'):
            (self.t / d).mkdir(parents=True)
        (self.t / 'rocky/mountinfo').write_text('')
        # As a module and with its bytecode kept, since a run calls it some hundred times.
        play.make(self.t, "exec %s -E -S -X pycache_prefix=%s/pyc -c 'import sys; sys.path.insert(0, \"%s\"); import old_workspaces_play as p; sys.exit(p.main(sys.argv[1:]))' %s" % (
            sys.executable, self.t, HERE, self.t))
        for name in ('homelabfs.freebsd', 'hfs-lab.freebsd'):
            (self.t / 'bin' / name).write_text('played ' + name)
        play.program(self.t / 'lbin/git', 'case "$*" in *rev-parse*) echo %s ;; *) cat %s/dirty 2>/dev/null; true ;; esac' % (COMMIT, self.t))
        play.program(self.t / 'lbin/go', 'printf "\\tbuild\\tvcs.revision=%s\\n\\tbuild\\tvcs.modified=false\\n"' % COMMIT)
        self.sha = hashlib.sha256(b'played homelabfs.freebsd').hexdigest()
        (self.t / 'world.json').write_text(json.dumps({
            'clock': 1798000000.0, 'events': [], 'procs': {}, 'pids': 4100000, 'starts': 0, 'jail': False, 'dataset': '', 'snapshot': '',
            'stage': False, 'serving': False, 'looked': False, 'last_stop': '', 'supervisor': 0, 'daemon': 0, 'own': '', 'removed': 0, 'kept': 0,
            'vm_guest': 'generic', 'sha': self.sha, 'fault': fault, **world}))
        play.World(self.t).save()  # and with it what T/now says
        self.evidence = self.t / 'evidence'

    def world(self):
        return json.loads((self.t / 'world.json').read_text())

    def prefix(self, who):
        return '%s -I -B %s %s %s' % (sys.executable, PLAY, self.t, who)

    def drive(self, *more):
        done = subprocess.run([sys.executable, '-B', str(DRIVE), '--run', RUN, '--bin', str(self.t / 'bin'), '--pool', 'tank', '--freebsd', self.prefix('freebsd'),
                               '--rocky', self.prefix('rocky'), '--evidence', str(self.evidence), *more],
                              env={**os.environ, 'PATH': '%s:%s' % (self.t / 'lbin', os.environ['PATH'])}, capture_output=True, text=True, check=False)
        self.said = done.stdout + done.stderr
        return done.returncode


class Passes(unittest.TestCase):
    """One good run, and what the judge says when one thing in its evidence is another."""

    @classmethod
    def setUpClass(cls):
        cls.pair = Pair(cls)
        cls.status = cls.pair.drive()

    def test_the_run_passes(self):
        self.assertEqual(self.status, 0, self.pair.said)
        self.assertIn('RESULT PASS %s, a local pair, not f3' % RUN, self.pair.said)
        readme = (self.pair.evidence / 'README.md').read_text()
        for text in ('Local pair, not f3', "f3's disk speed", 'stays off by default', COMMIT, '`clean-4`', '`snapshot`'):
            self.assertIn(text, readme)
        w = self.pair.world()
        self.assertEqual((w['procs'], w['jail'], w['stage'], w['snapshot']), ({}, False, False, 'tank/hfs-%s@pair' % RUN))

    def test_no_key_in_the_evidence(self):
        self.assertTrue((self.pair.t / 'rocky/var/tmp' / ('hfs-' + RUN) / 'guest/guest.json').is_file())
        for path in self.pair.evidence.rglob('*'):
            self.assertNotIn(b'PLAYED SECRET', path.read_bytes(), path)

    def copy(self):
        to = Path(tempfile.mkdtemp(prefix='hfs-pair-copy-')) / 'e'
        self.addCleanup(shutil.rmtree, to.parent)
        shutil.copytree(self.pair.evidence, to)
        return to

    def test_cleaned_evidence_passes_too(self):
        to = self.copy()
        done = subprocess.run([sys.executable, '-B', str(HERE / 'evidence_scrub.py'), str(to)], capture_output=True, text=True, check=False)
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertNotIn(play.VOLUME, (to / 'clean-1.txt').read_text())
        done = subprocess.run([sys.executable, '-B', str(JUDGE), str(to)], capture_output=True, text=True, check=False)
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)

    def test_a_missing_file_is_a_fail(self):
        for name in [s + '.txt' for s in verdict.STEPS] + ['rocky-check-%s.txt' % s for s in verdict.CHECKS] + ['plan.txt', 'config.json', 'turns.txt', 'rocky-fill.txt']:
            with self.subTest(name=name):
                to = self.copy()
                (to / name).unlink()
                self.assertTrue(verdict.judge(to)[0])
                (to / name).write_text('')
                self.assertTrue(verdict.judge(to)[0])

    def test_each_rule_sees_its_fault(self):
        for name, pattern, new, wrong in MUTATIONS:
            with self.subTest(file=name, wrong=wrong):
                to = self.copy()
                text = (to / name).read_text()
                changed = re.sub(pattern, new, text, count=1, flags=re.M)
                self.assertNotEqual(text, changed, 'the mutation changes nothing')
                (to / name).write_text(changed)
                got = verdict.judge(to)[0]
                self.assertTrue(any(re.search(wrong, g) for g in got), got)

    def test_every_reading_is_needed(self):
        """Without any one of the readings that a rule or the table asks for there is no PASS."""
        for step in verdict.STARTS:
            for key in ('boot', 'asked', 'launched', 'served', 'supervisor', 'pid', 'free_served', 'free_settled', 'held_by_snapshots_settled'):
                with self.subTest(step=step, key=key):
                    to = self.copy()
                    path = to / (step + '.txt')
                    path.write_text(re.sub(r'^READ %s .*\n' % key, '', path.read_text(), flags=re.M))
                    self.assertTrue(verdict.judge(to)[0])


# (file, what in it, what instead, what the judge says)
MUTATIONS = (
    ('turns.txt', r'^12 .*\n', '', 'order of the sheet'),
    ('turns.txt', r' 0$', ' 1', 'order of the sheet'),
    ('clean-2.txt', r'^RESULT OK clean-2$', 'RESULT STOP clean-2: x', 'clean-2 did not end'),
    ('config.json', r'"remove_old_workspaces": true', '"remove_old_workspaces": false', 'configuration'),
    ('config.json', r'\{', '{"trim": true,', 'configuration'),
    ('clean-3.txt', r'"binary_sha256":"..', '"binary_sha256":"zz', 'not the program'),
    ('kill.txt', r'^READ boot \d+', 'READ boot 1767000900', 'has booted'),
    ('clean-2.txt', r'^READ old_pid \d+', 'READ old_pid 5', 'not the one of the last start'),
    ('clean-4.txt', r'^READ supervisor \d+', 'READ supervisor 5', 'another supervisor'),
    ('snapshot.txt', r'^READ served 17', 'READ served 18', 'start took'),
    ('snapshot.txt', r'^READ served 17', 'READ served 16', 'not in order'),
    ('clean-1.txt', r'^STATE \{"supervisor":"serving".*\n', '', 'does not serve at the end'),
    ('clean-1.txt', r'"serving":true', '"serving":false', 'does not serve at the end'),
    ('clean-1.txt', r'^READ signal_supervisor HUP', 'READ signal_supervisor TERM', 'no SIGHUP'),
    ('clean-1.txt', r'"supervisor":"ending"', '"supervisor":"refusing"', 'not a clean restart'),
    ('kill.txt', r'signal: killed', 'signal: terminated', 'SIGKILL'),
    ('kill.txt', r'^READ signal_daemon KILL\n', '', 'SIGKILL'),
    ('end.txt', r'export supervisor stopped', 'x', 'did not stop cleanly'),
    ('rocky-fill.txt', r'^REFUSED \S+ 4096 ENOSPC\n', '', '4 KiB'),
    ('full.txt', r'^READ free_settled \d+', 'READ free_settled 200000000', 'has room'),
    ('full.txt', r'"used_bytes":\d+', '"used_bytes":134217728', 'budget'),
    ('rocky-check-clean-4.txt', r'^FILE .*\n', '', '1 ACKNOWLEDGED FILES'),
    ('rocky-check-full.txt', r'[0-9a-f]{8}$', '00000000', '1 ACKNOWLEDGED FILES'),
    ('rocky-check-kill.txt', r'\A', 'UNREAD f00001-1 EIO\n', 'not read'),
    ('rocky-check-kill.txt', r'\A', "EXTRA 'x'\n", 'do not belong'),
    ('clean-2.txt', r'^LOG .*INFO removed .*\n', '', 'the log names'),
    ('clean-2.txt', r'"old_workspaces_removed":1', '"old_workspaces_removed":0', 'nfs-status does not say'),
    ('clean-2.txt', r'^AFTER', 'AFTER x marker STOPPED progress yes files 1 bytes 1\nAFTER', '2 workspaces AFTER'),
    ('clean-2.txt', r'^(AFTER \S+ marker) WORKSPACE', r'\1 STARTING', 'marker or LAST'),
    ('clean-2.txt', r'^READ last_AFTER .*', 'READ last_AFTER x', 'marker or LAST'),
    ('clean-4.txt', r'^BEFORE .*\n', '', 'other workspaces before'),
    ('end.txt', r'^(AFTER \S+ marker) STOPPED', r'\1 WORKSPACE', 'not marked STOPPED'),
    ('kill.txt', r'^(KILLED \S+ marker WORKSPACE progress) yes', r'\1 no', 'as the kill left it'),
    ('kill.txt', r'^LOG .*stays volume.*\n', '', 'stays as evidence'),
    ('kill.txt', r'"old_workspaces_kept":1', '"old_workspaces_kept":0', 'one stays'),
    ('snapshot.txt', r'^READ snapshots .*', 'READ snapshots ', 'not there'),
    ('snapshot.txt', r'^READ held_by_snapshots_settled \d+', 'READ held_by_snapshots_settled 0', 'holds no space'),
    ('clean-3.txt', r'^READ held_by_snapshots_settled 0', 'READ held_by_snapshots_settled 5', 'already'),
)


class Faults(unittest.TestCase):
    """The played VMs do wrong; the driver stops at the right place, or the judge fails the run."""

    def ends(self, *cases):
        """Each case: (fault, last turn or None, what the driver says). All fail with 1. The files are all
        written before the first thread starts a program: else that one could hold them open for writing."""
        pairs = [Pair(type(self), fault) for fault, _, _ in cases]
        with concurrent.futures.ThreadPoolExecutor(4) as pool:
            statuses = list(pool.map(Pair.drive, pairs))
        for (fault, last, text), pair, status in zip(cases, pairs, statuses):
            with self.subTest(fault=fault):
                self.assertEqual(status, 1, pair.said)
                self.assertIn(text, pair.said)
                self.assertFalse((pair.evidence / 'README.md').exists())
                self.assertTrue(pair.world()['dataset'], 'a failed run keeps what it made')
                self.assertIn('RESULT %s %s' % ('STOP' if last else 'FAIL', RUN), pair.said)
                if last:
                    self.assertEqual((pair.evidence / 'turns.txt').read_text().splitlines()[-1].split()[1:], last.split() + ['1'])
                    self.assertIn('Nothing was removed', pair.said)
                    self.assertTrue(pair.world()['procs'], 'the processes stay')
                    self.assertTrue((pair.evidence / 'supervise.log').is_file(), 'the logs of a stopped run')

    def test_judged(self):
        self.ends(('slow-start', None, 'clean-2: the start took up to'), ('slow-stop', None, 'clean-2: the stop took up to'),
                  ('changed', None, 'kill: 1 ACKNOWLEDGED FILES ARE LOST OR CHANGED'), ('keeps-old', None, 'clean-1: 2 workspaces AFTER'),
                  ('drops-evidence', None, 'the killed workspace is not there'))

    def test_stopped(self):
        self.ends(('no-start', 'freebsd clean-2', 'the start failed'), ('silent', 'freebsd clean-2', 'does not serve after'),
                  ('foreign-pid', 'freebsd clean-2', 'the daemon is not there'), ('lost', 'rocky check', 'could not be read'),
                  ('no-stage', 'rocky stage', 'no stage'), ('umount', 'rocky fill', 'A MOUNT IS LEFT'),
                  ('never-full', 'rocky fill', 'not full after'))

    def test_every_fault_is_played(self):
        text = Path(__file__).read_text()
        self.assertEqual([f for f in play.FAULTS if "('%s'" % f not in text], [])


class Refusals(unittest.TestCase):
    def test_before_anything_is_changed(self):
        pair = Pair(type(self))
        (pair.t / 'dirty').write_text(' M x\n')
        self.assertEqual((pair.drive(), 'not clean' in pair.said), (2, True), pair.said)
        (pair.t / 'dirty').unlink()
        play.program(pair.t / 'lbin/go', 'echo vcs.revision=other')
        self.assertEqual((pair.drive(), 'not a clean build' in pair.said), (2, True), pair.said)
        play.program(pair.t / 'lbin/go', 'exit 1')
        self.assertEqual(pair.drive(), 2, pair.said)
        (pair.t / 'bin/hfs-lab.linux').rename(pair.t / 'away')
        self.assertEqual((pair.drive(), 'has no hfs-lab.linux' in pair.said), (2, True), pair.said)
        self.assertEqual((pair.evidence.exists(), pair.world()['dataset'], list((pair.t / 'freebsd/var/tmp').iterdir())), (False, '', []))

    def test_no_vm_guest(self):
        pair = Pair(type(self), vm_guest='none')
        self.assertEqual(pair.drive(), 1, pair.said)
        self.assertIn('never runs on a lab host', pair.said)
        self.assertEqual((pair.world()['dataset'], list((pair.t / 'freebsd/var/tmp').iterdir())), ('', []))

    def test_facts_change_nothing(self):
        pair = Pair(type(self))
        self.assertEqual(pair.drive('--facts'), 0, pair.said)
        self.assertNotIn('BAD', pair.said)
        self.assertEqual((pair.evidence.exists(), pair.world()['dataset'], list((pair.t / 'freebsd/var/tmp').iterdir()),
                          list((pair.t / 'rocky/var/tmp').iterdir())), (False, '', [], []))

    def test_a_run_is_never_repeated(self):
        pair = Pair(type(self), 'no-stage')
        self.assertEqual(pair.drive(), 1)
        self.assertEqual((pair.drive(), 'never used twice' in pair.said), (2, True), pair.said)
        pair.evidence = pair.t / 'other'
        self.assertEqual(pair.drive(), 1)
        self.assertIn('BAD', pair.said)
        self.assertEqual(pair.world()['starts'], 1)


class Static(unittest.TestCase):
    def test_limits_are_those_of_the_tool(self):
        serve = (HERE / 'nfs7-serve.sh').read_text()
        self.assertEqual([re.search(r'^%s=(\d+)$' % k, serve, re.M)[1] for k in ('READY_S', 'STOP_S')], [str(verdict.READY_S), str(verdict.STOP_S)])

    def test_the_sheet_has_the_steps(self):
        sheet = (HERE.parent.parent / 'docs/lab/Old-workspaces-pair.md').read_text()
        for step in verdict.STEPS:
            self.assertIn('`%s`' % step, sheet)

    def test_parse_and_lint(self):
        subprocess.run(['sh', '-n', str(FREEBSD)], check=True)
        if not shutil.which('shellcheck'):
            self.skipTest('shellcheck is not installed: the lint of %s did not run' % FREEBSD.name)
        subprocess.run(['shellcheck', '-s', 'sh', str(FREEBSD)], check=True)

    def test_functions_are_short(self):
        lines = FREEBSD.read_text().splitlines()
        for i, line in enumerate(lines):
            if re.match(r'^[a-z_]+\(\) \{$', line):
                self.assertLess(lines.index('}', i) - i, 50, line)
        for path in (DRIVE, ROCKY, JUDGE, PLAY, Path(__file__)):
            starts = [i for i, line in enumerate(path.read_text().splitlines()) if re.match(r'\s*(def|class) |[A-Z]', line)]
            for a, b in zip(starts, starts[1:]):
                self.assertLess(b - a, 50, '%s line %d' % (path.name, a + 1))


if __name__ == '__main__':
    unittest.main()
