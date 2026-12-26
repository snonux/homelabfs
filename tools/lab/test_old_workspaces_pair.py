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
import old_workspaces_log as logs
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
        for d in ('now', 'fbin', 'rbin', 'lbin', 'bin', 'volume', 'freebsd/var/tmp', 'rocky/var/tmp', 'rocky/etc'):
            (self.t / d).mkdir(parents=True)
        for name, text in (('mountinfo', ''), ('etc/os-release', 'NAME="Rocky Linux"\nVERSION_ID="9.9"\nID="rocky"\n'), ('virt', 'kvm\n'),
                           ('address', '2: eth1    inet 10.99.0.2/24 brd 10.99.0.255 scope global eth1\n'), ('route', '10.99.0.1 dev eth1 src 10.99.0.2 uid 0\n')):
            (self.t / 'rocky' / name).write_text(text)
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
            'stage': False, 'serving': False, 'looked': False, 'last_stop': '', 'supervisor': 0, 'daemon': 0, 'own': '', 'removed': 0, 'kept': 0, 'late': 0, 'held': 0, 'more': 0,
            'vm_guest': 'generic', 'rocky_ahead': 0, 'sha': self.sha, 'fault': fault, **world}))
        play.World(self.t).save()  # and with it what T/now says
        self.evidence = self.t / 'evidence'

    def world(self):
        return json.loads((self.t / 'world.json').read_text())

    def prefix(self, who):
        return '%s -I -B %s %s %s' % (sys.executable, PLAY, self.t, who)

    def drive(self, *more):
        done = subprocess.run([sys.executable, '-B', '-c', play.LAPTOP, str(self.t), str(DRIVE), '--run', RUN, '--bin', str(self.t / 'bin'), '--pool', 'tank', '--freebsd', self.prefix('freebsd'),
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
        for text in ('Local pair, not f3', "f3's disk speed", 'stays off by default', COMMIT, '`clean-4`', '`snapshot`', '`freed`', '`second-kill`', 'PASS.', 'TIME within 15 s', 'TIME second-kill, measured: served after up to', 'DATA AND EVIDENCE right', 'LOAD clean-3: laptop ', ' s stolen from Rocky', 'quota', 'SHA-256 of 256 MiB'):
            self.assertIn(text, readme)
        w = self.pair.world()
        self.assertEqual((w['procs'], w['jail'], w['stage'], w['snapshot']), ({}, False, False, ''))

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
        for name in [s + '.txt' for s in verdict.STEPS] + ['rocky-check-%s.txt' % s for s in verdict.CHECKS] + list(set(OTHERS) | set(verdict.turn_files())):
            with self.subTest(name=name):
                to = self.copy()
                (to / name).unlink()
                self.assertTrue(verdict.judge(to)[0])
                (to / name).write_text('')
                self.assertTrue(verdict.judge(to)[0])

    def test_each_rule_sees_its_fault(self):
        for name, pattern, new, wrong in MUTATIONS + LATER + KILLED:
            with self.subTest(file=name, wrong=wrong):
                to = self.copy()
                text = (to / name).read_text()
                changed = re.sub(pattern, new, text, count=1, flags=re.M)
                self.assertNotEqual(text, changed, 'the mutation changes nothing')
                (to / name).write_text(changed)
                got = verdict.judge(to)[0]
                self.assertTrue(any(re.search(wrong, g) for g in got), got)

    def test_the_load_is_told_and_decides_nothing(self):
        to = self.copy()
        text = (to / 'load.txt').read_text()
        self.assertEqual([x.split()[0] for x in text.splitlines()], [*verdict.STEPS, 'over'])
        (to / 'load.txt').write_text('clean-1 laptop.load=0.50 laptop.vms_waited=7.00 rocky.load=1.00\nclean-2 laptop.load=11.00 laptop.vms_waited=48.50 freebsd.load=x\n')
        wrong, e = verdict.judge(to)
        self.assertEqual((wrong, verdict.loads_as(e)), ([], [
            'LOAD clean-1: laptop 0.5 to 11.0, freebsd unknown to unknown, rocky 1.0 to unknown, unknown s stolen from Rocky, 41.5 s both VMs waited for a CPU of the laptop']))
        (to / 'load.txt').unlink()
        self.assertEqual(verdict.judge(to)[0], [])

    def test_a_start_is_told_by_its_seconds(self):
        """Three seconds of the CPU, then three of the disk, then nobody's: each is a quarter or more."""
        step = verdict.Step('clean-1', 'READ served 109\nREAD daemon_served pid 7 age 9 time 0:03.20\n' + ''.join(
            'CPU %d pid 7 age %d time 0:0%.2f ticks 1 0 1 0 1 free 5\n' % (100 + i, i, min(i, 3) + i / 50) for i in range(1, 10)) + ''.join(
            'DISK %d\nDISK t 1 2 0 %d 0 9 - 9 - %d\n' % (100 + i, 1000, 900000 * (3 < i < 7)) for i in range(1, 10)))
        found = verdict.parts(step)
        self.assertEqual(found, {'cpu': 3, 'disk': 3, 'neither': 3})
        self.assertRegex(verdict.why(step, found), r'^MIXED, 3 s the product.*, and 3 s this VM.*, and 3 s neither')
        self.assertRegex(verdict.why(step, {'cpu': 14, 'disk': 1, 'neither': 0}), r'^14 s the product')

    def test_every_reading_is_needed(self):
        """Without any one of the readings that a rule or the table asks for there is no PASS."""
        for step in verdict.STARTS:
            for key in ('run', 'dataset', 'step_began', 'step_ended', 'daemon_served', 'boot', 'asked', 'launched', 'served', 'supervisor', 'pid', 'free_served', 'free_settled', 'held_by_snapshots_settled'):
                with self.subTest(step=step, key=key):
                    to = self.copy()
                    path = to / (step + '.txt')
                    path.write_text(re.sub(r'^READ %s .*\n' % key, '', path.read_text(), flags=re.M))
                    self.assertTrue(verdict.judge(to)[0])


class Writes(unittest.TestCase):
    """The kill under writes, in a run where Rocky's clock is 40 s ahead since the facts, and what the judge makes of its times and bytes."""

    @classmethod
    def setUpClass(cls):
        cls.pair = Pair(cls, rocky_ahead=40)
        assert cls.pair.drive() == 0, cls.pair.said

    def judged(self, *edits):
        to = Path(tempfile.mkdtemp(prefix='hfs-pair-writes-')) / 'e'
        self.addCleanup(shutil.rmtree, to.parent)
        shutil.copytree(self.pair.evidence, to)
        for edit in edits:
            edit(to)
        return verdict.judge(to)[0]

    @staticmethod
    def rocky(**times):
        """Rocky's times of its writes, by seconds from the kill as an exact clock would have them, or moved: clock=(None, 20)."""
        def edit(d):
            read = lambda name, key: int(re.search(r'^READ %s (\d+)$' % key, (d / name).read_text(), re.M)[1])
            text = (d / 'rocky-write.txt').read_text()
            for key, (at, moved) in times.items():
                was = read('rocky-write.txt', key) if at is None else read('writes.txt', 'killed') + 40 + at
                text = re.sub(r'^READ %s \d+' % key, 'READ %s %d' % (key, was + moved), text, flags=re.M)
            (d / 'rocky-write.txt').write_text(text)
        return edit

    def test_a_clock_that_slips_passes(self):
        """Up to 25 s since the facts, and up to 5 s within the turn: the good run stays one."""
        for name, times in (('since the facts, ahead', dict.fromkeys(('clock', 'first', 'cut'), (None, 25))), ('since the facts, behind', dict.fromkeys(('clock', 'first', 'cut'), (None, -25))),
                            ('in the turn, behind', {'cut': (0, -5)}), ('in the turn, ahead', {'cut': (1, 5), 'first': (None, 5)}), ('the client waits', {'cut': (25, 0)})):
            with self.subTest(name):
                self.assertEqual(self.judged(self.rocky(**times), self.elapsed(**times)), [])

    @staticmethod
    def elapsed(**times):
        """A client wait also delays the laptop. A steady offset persists into the next check."""
        def edit(d):
            at, shift = times['cut']
            turns = (d / 'turns.txt').read_text().splitlines()
            i = next(i for i, t in enumerate(turns) if ' rocky write ' in t)
            if at is not None:
                killed = int(re.search(r'^READ killed (\d+)$', (d / 'writes.txt').read_text(), re.M)[1])
                fields = turns[i].split()
                delay = max(0, killed + at - int(fields[5]))
                fields[5] = str(killed + at)
                turns[i] = ' '.join(fields)
                for j in range(i + 1, len(turns)):
                    fields = turns[j].split()
                    turns[j] = ' '.join(fields[:4] + [str(int(t) + delay) for t in fields[4:]])
                (d / 'turns.txt').write_text('\n'.join(turns) + '\n')
                shift += delay
            if shift:
                replace(d / 'rocky-check-written.txt', r'^READ clock (\d+)$', lambda m: 'READ clock %d' % (int(m[1]) + shift))
        return edit

    def test_the_limits_of_the_times(self):
        for times, says in (({'cut': (-6, 0)}, 'by the clocks: the error came -6 s'), ({'cut': (31, 0)}, 'by the clocks: the error came 31 s'), ({'first': (-64, 0)}, 'came 64 s after the first write'),
                            ({'clock': (None, 31), 'first': (None, 31), 'cut': (None, 31)}, 'write.txt: its times are not')):
            with self.subTest(says):
                got = self.judged(self.rocky(**times))
                self.assertTrue(got and all(re.search(says, g) for g in got), got)
        self.assertEqual(self.judged(self.rocky(first=(-65, 0))), [])
        for key in ('clock', 'first', 'cut'):
            with self.subTest(key):
                got = self.judged(lambda d: replace(d / 'rocky-write.txt', r'^READ %s .*\n' % key, ''))
                self.assertTrue(any('not known to be' in g for g in got), got)

    def test_what_is_read_where_the_failed_write_went(self):
        """Over an older block and into a new file: the first reading may be either, and the second must be the same."""
        for new_file in (False, True):
            cut = failed_write(self.pair.evidence, new_file)
            olds = ['unread:ENOENT', 'unread:length=0'] if new_file else [cut.before]
            for first in olds + [cut.new]:
                for second in olds + [cut.new]:
                    with self.subTest(new_file=new_file, first=first, second=second):
                        got = self.judged(lambda d: cut.write(d, first, second))
                        self.assertEqual([g[:30] for g in got], [] if first == second else ['clean-5: WHAT WAS READ WHERE T'], got)
            for other in ('unread:length=100', 'unread:EIO', 'f' * 64, None):
                with self.subTest(new_file=new_file, other=other):
                    got = self.judged(lambda d: cut.write(d, other, other))
                    self.assertEqual({g.split(':')[0] for g in got if 'neither whole' in g or 'ARE LOST' in g}, {'written', 'clean-5'}, got)


class failed_write:
    """A run whose last write, the one that failed, is another one: the last block or the last new file that the real one had acknowledged."""

    def __init__(self, evidence, new_file):
        lines = [x.split() for x in (evidence / 'rocky-write.txt').read_text().splitlines()]
        wrote = [x for x in lines if x[0] == 'WROTE']
        self.n = max(i for i, x in enumerate(wrote) if (x[2] != 'wblocks') == new_file)
        self.cut, self.last = wrote[self.n], {tuple(x[2:5]): x[5] for x in wrote[:self.n]}
        self.where, self.new = tuple(self.cut[2:5]), self.cut[5]
        self.before = self.last.get(self.where)

    def write(self, d, first, second):
        """The evidence of that run, with these two readings of the place; None is no reading."""
        path = d / 'rocky-write.txt'
        kept = [x for x in path.read_text().splitlines() if not x.startswith(('CUT', 'RESULT')) and not (x.startswith('WROTE') and int(x.split()[1]) >= self.n)]
        path.write_text('\n'.join(kept + ['CUT %s EIO' % ' '.join(self.cut[1:]), 'RESULT OK write: %d writes acknowledged' % self.n, '']))
        for step, said in (('written', first), ('clean-5', second)):
            path, back = d / ('rocky-reread-%s.txt' % step), {**self.last, self.where: said}
            kept = [x for x in path.read_text().splitlines() if not x.startswith(('BACK', 'RESULT'))]
            path.write_text('\n'.join(kept + ['BACK %s %s' % (' '.join(k), v) for k, v in back.items() if v] + ['RESULT OK reread: %d places read' % len(back), '']))


def replace(path, pattern, new):
    text = path.read_text()
    changed = re.sub(pattern, new, text, flags=re.M)
    assert changed != text, (path, pattern)
    path.write_text(changed)


OTHERS = ['plan.txt','config.json', 'turns.txt', 'state.log', 'supervise.log', 'etcd.log']
# (file, what in it, what instead, what the judge says)
MUTATIONS = (
    ('turns.txt', r'^12 .*\n', '', 'order of the sheet'),
    ('turns.txt', r' 0 (\d+ \d+)$', r' 1 \1', 'order of the sheet'),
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
    ('end.txt', r'export supervisor stopped', 'x', 'not in supervise.log'),
    ('end.txt', r'^READ signal_supervisor TERM', 'READ signal_supervisor KILL', 'no SIGTERM'),
    ('rocky-fill.txt', r'^REFUSED \S+ 4096 ENOSPC\n', '', '4 KiB'),
    ('full.txt', r'^READ free_settled \d+', 'READ free_settled 200000000', 'has room'),
    ('full.txt', r'"used_bytes":\d+', '"used_bytes":134217728', 'budget'),
    ('rocky-check-clean-4.txt', r'^FILE .*\n', '', '1 ACKNOWLEDGED FILES'),
    ('rocky-check-full.txt', r'^(FILE .*)[0-9a-f]{8}$', r'\g<1>00000000', '1 ACKNOWLEDGED FILES'),
    ('rocky-check-kill.txt', r'\A', 'UNREAD f00001-1 EIO\n', 'not read'),
    ('rocky-check-kill.txt', r'\A', "EXTRA 'x'\n", 'do not belong'),
    ('clean-2.txt', r'^LOG .*INFO removed .*\n', '', 'the log names'),
    ('clean-2.txt', r'"old_workspaces_removed":1', '"old_workspaces_removed":0', 'nfs-status does not say'),
    ('clean-2.txt', r'^AFTER', 'AFTER x marker STOPPED progress yes files 1 bytes 1\nAFTER', '2 new workspaces AFTER'),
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
# The same, for what the review of 2026-12-26 added: the snapshot's two last starts, the load, the clocks and the logs.
LATER = (
    ('held.txt', r'^READ outcome refusing', 'READ outcome serving', 'not refused for want of space'),
    ('held.txt', r'^LOG homelabfs: .*\n', '', 'not refused for want of space'),
    ('held.txt', r'^AFTER .*\n', '', 'did not leave the last workspace'),
    ('clean-3.txt', r'^READ last_BEFORE .*', 'READ last_BEFORE x', 'LAST does not name'),
    ('kill.txt', r'^READ last_KILLED .*\n', '', 'LAST does not name'),
    ('held.txt', r'^(AFTER .* bytes) \d+', r'\1 7', 'began to remove'),
    ('held.txt', r'^READ snapshots .*', 'READ snapshots', 'not there'),
    ('freed.txt', r'^READ held_by_snapshots_destroyed 0', 'READ held_by_snapshots_destroyed 7', 'still there'),
    ('freed.txt', r'^READ snapshots', 'READ snapshots tank/x@pair', 'still there'),
    ('freed.txt', r'^READ old_pid none', 'READ old_pid 7', 'a daemon was there'),
    ('clean-4.txt', r'^(LOG .*INFO removed .*marker=WORKSPACE.*\n)((?:.*\n)*?)(LOG .*the daemon serves the export.*\n)', r'\2\3\1', 'did not go before the start'),
    ('clean-2.txt', r'^READ daemon_served (pid \d+) age \d+', r'READ daemon_served \1 age 17', 'older than the signal'),
    ('clean-2.txt', r'^LOG (\{"time":"[^"]*T\d\d:)\d\d(:.*restarting the daemon)', r'LOG \g<1>00\2', 'more than the script saw'),
    ('clean-2.txt', r'^DISK .*\n(DISK .*\n)*', '', 'no readings of CPU or disk'),
    ('clean-2.txt', r'^CPU .*\n((?:.*\n)*?CPU .*\n)*', '', 'no readings of CPU or disk|do(es)? not answer'),
    ('begin.txt', r'^READ cpu_of_.*\n', '', 'what the CPU can do'),
    ('rocky-facts.txt', r'^READ clock \d+', 'READ clock 1798007200', 'apart'),
    ('rocky-facts.txt', r'rocky 9.9,|9.9 rocky,', 'rocky 9.8,', 'another system'),
    ('rocky-check-kill.txt', r'^READ clock \d+', 'READ clock 1798090000', 'not those of its turn'),
    ('etcd.log', r'^LAB', '{"level":"panic","msg":"x"}\nLAB', 'nobody expected'),
    ('state.log', r'\A(.*\n)', r'\1\1', 'between the steps'),
    ('supervise.log', r'(.*readopted.*\n)', r'\1{"time":"x","level":"ERROR","msg":"the daemon hangs"}\n', 'not in supervise.log|nobody expected'),
    ('supervise.log', r'\Z', 'goroutine 1 [running]:\n' * 9, '4 more lines'),
)
# The same, for the steps of task 7m5: two kills in a row, and a kill while Rocky writes.
KILLED = (
    ('plan.txt', r'^steps 2\n', '', 'order of the sheet'),
    ('plan.txt', r'^steps 2', 'steps 3', 'does not know'),
    ('first-kill.txt', r'^READ signal_daemon KILL\n', '', 'SIGKILL'),
    ('first-kill.txt', r'^LOG .*stays volume.*\n', '', 'stays as evidence'),
    ('second-kill.txt', r'signal: killed', 'exit status 2', 'SIGKILL'),
    ('second-kill.txt', r'^(KILLED \S+-4009-\S+ .*progress) yes', r'\1 no', 'not there with all its files'),
    ('second-kill.txt', r'^(AFTER \S+-400a-\S+ .* files) \d+', r'\1 61', 'as the kill left it'),
    ('second-kill.txt', r'^LOG .*INFO removed .*\n', '', 'older evidence went'),
    ('second-kill.txt', r'^(LOG .*INFO removed .*\n)((?:.*\n)*?)(LOG .*the daemon serves the export.*\n)', r'\2\3\1', 'went alone, and that this began before'),
    ('second-kill.txt', r'^LOG .*stays volume.*\n', '', 'last evidence stays'),
    ('second-kill.txt', r'"old_workspaces_removed":1', '"old_workspaces_removed":0', 'nfs-status does not say'),
    ('second-kill.txt', r'^LOG ', 'LOG {"time":"x","level":"ERROR","msg":"nothing may answer the export: the daemon is starting or ending","pid":7,"ending":false,"reason":""}\nLOG ', 'it was not so'),
    ('second-kill.txt', r'^LOG ', 'LOG homelabfs: x. With remove_old_workspaces 0 workspaces of earlier starts were removed before that\nLOG ', 'another reason than space'),
    ('room.txt', r'^READ quota \d+', 'READ quota 268435456', 'quota is not larger'),
    ('writes.txt', r'signal: killed', 'exit status 1', 'SIGKILL'),
    ('writes.txt', r'^READ killed .*\n', '', 'no number killed'),
    ('writes.txt', r'^(KILLED \S+-400a-\S+ .*progress) yes', r'\1 no', 'older evidence was touched'),
    ('writes.txt', r'^READ last_BEFORE .*', 'READ last_BEFORE x', 'LAST does not name'),
    ('written.txt', r'^(AFTER \S+-400b-\S+ .* files) \d+', r'\1 61', 'as the kill left it'),
    ('written.txt', r'^LOG .*stays volume.*\n', '', 'the last one stays'),
    ('written.txt', r'^LOG .*INFO removed .*\n', '', 'the last one stays'),
    ('written.txt', r'^READ old_pid none', 'READ old_pid 7', 'a daemon was there'),
    ('clean-5.txt', r'^(LOG .*INFO removed .*)marker=WORKSPACE', r'\1marker=STOPPED', 'the log names'),
    ('clean-5.txt', r'^LOG ', 'LOG {"time":"x","level":"ERROR","msg":"the journal has lost its end"}\nLOG ', 'not in supervise.log'),
    ('rocky-write.txt', r'^WROTE 70 .*\n', '', 'in their order'),
    ('rocky-write.txt', r'^WROTE 70 .*', 'WROTE 70 x', 'not to be read'),
    ('rocky-write.txt', r'^(CUT .*) EIO', r'\1 ENOSPC', 'then one that got EIO'),
    ('rocky-write.txt', r'^(WROTE 70 .*)[0-9a-f]{4}$', r'\1abcd', 'not the bytes of this run'),
    ('rocky-write.txt', r'^READ cut .*\n', '', 'not what ended the writes'),
    ('writes.txt', r'^READ killed \d+', 'READ killed 1798000900', 'not what ended the writes'),
    ('rocky-write.txt', r'^(RESULT .*) \d+ writes', r'\1 9 writes', 'counts other'),
    ('rocky-reread-written.txt', r'^(RESULT .*) \d+ places', r'\1 9 places', 'counts other'),
    ('rocky-write.txt', r'^READ cut \d+', 'READ cut 1798090000', 'not those of its turn'),
    ('rocky-reread-written.txt', r'^BACK .*\n', '', '1 ACKNOWLEDGED WRITES'),
    ('rocky-reread-clean-5.txt', r'^(BACK .*)[0-9a-f]{4}$', r'\1abcd', '1 ACKNOWLEDGED WRITES'),
    ('rocky-reread-clean-5.txt', r'^BACK', 'BACK x 0 1 y\nBACK', 'nobody wrote'),
    ('end.txt', r'^AFTER .*\n', '', 'came, went or changed'),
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
                readme = pair.evidence / 'README.md'
                self.assertEqual(readme.exists() and 'FAIL.' in readme.read_text(), not last, 'a README only with a verdict')
                self.assertTrue(pair.world()['dataset'], 'a failed run keeps what it made')
                self.assertIn('RESULT %s %s' % ('STOP' if last else 'FAIL', RUN), pair.said)
                if last:
                    self.assertEqual((pair.evidence / 'turns.txt').read_text().splitlines()[-1].split()[1:4], last.split() + ['1'])
                    self.assertIn('Nothing was removed', pair.said)
                    self.assertTrue(pair.world()['procs'], 'the processes stay')
                    self.assertTrue((pair.evidence / 'supervise.log').is_file(), 'the logs of a stopped run')

    def test_judged(self):
        self.ends(('late-look', None, 'clean-2: the start took up to 18'), ('serves-under-snapshot', None, 'held: the second start under a snapshot was not refused'),
                  ('marker-refused', None, 'WARN the workspace goes on without its marker'), ('slow-start', None, 'READS clean-2: 17 s'), ('slow-stop', None, 'clean-2: the stop took up to'),
                  ('changed', None, 'kill: 1 ACKNOWLEDGED FILES ARE LOST OR CHANGED'), ('lost-write', None, 'written: 1 ACKNOWLEDGED WRITES ARE LOST'), ('no-return', None, 'clean-2: the space of what it removed did not come back'), ('keeps-old', None, 'clean-1: 2 workspaces AFTER'),
                  ('drops-evidence', None, 'the killed workspace is not there'), ('stray-write', None, 'written: names that do not belong there'))

    def test_measured(self):
        """The start after two kills is over the limit, or refused once: the data is right, and PASS says what was over."""
        faults = (('slow-second-kill', r'measured: served after up to 2\d s, over 15\. The older evidence was gone up to 8'),
                  ('late-space', r'measured: REFUSED for want of space after up to 1\d s; the next one, asked for by hand, served after up to \d s, over 15'),
                  ('minute-second-kill', r'measured: served after up to 7\d s, over 15'),
                  ('cut-removal', r'measured: served after up to 1\d s, within 15\. The 3 s cut the removal'))
        pairs = [Pair(type(self), fault) for fault, _ in faults]
        with concurrent.futures.ThreadPoolExecutor(4) as pool:
            statuses = list(pool.map(Pair.drive, pairs))
        for (fault, text), pair, status in zip(faults, pairs, statuses):
            with self.subTest(fault=fault):
                self.assertEqual(status, 0, pair.said)
                self.assertRegex(pair.said, text)
                self.assertIn('DATA AND EVIDENCE right', pair.said)
                over = {'cut-removal': '', 'late-space': '; BUT REFUSED once for want of space, and the export answered I/O errors until one more SIGHUP: second-kill'}.get(
                    fault, '; BUT over 15 s, as measured: second-kill')
                self.assertIn('not f3%s: ' % over, pair.said)
                self.assertIn('PASS%s.' % over, (pair.evidence / 'README.md').read_text())
        path = pairs[1].evidence / 'second-kill.txt'
        text = path.read_text()
        path.write_text(re.sub(r'^READ (looked|step_ended) (\d+)', lambda m: 'READ %s %d' % (m[1], int(m[2]) + 20), re.sub(
            r'^READ served (\d+)', lambda m: 'READ served %d' % (int(m[1]) + 14), text, flags=re.M), flags=re.M))
        self.assertRegex(verdict.but(verdict.judge(pairs[1].evidence)[1]), r'^; BUT REFUSED once .*: second-kill; BUT over 15 s, as measured: second-kill$')
        for pattern, new, wrong in ((r'^(LEFT .* progress) yes', r'\1 no', 'touched the evidence of the last kill'), (r'^LEFT .*\n', '', 'touched the evidence of the last kill'),
                                    (r'^LOG homelabfs: .*\n', '', 'another reason than space'), (r'^READ signal_supervisor_refused .*\n', '', 'not one refused start')):
            path.write_text(re.sub(pattern, new, text, count=1, flags=re.M))
            got = verdict.judge(pairs[1].evidence)[0]
            self.assertTrue(any(wrong in g for g in got), (pattern, got))

    def test_stopped(self):
        self.ends(('no-start', 'freebsd clean-2', 'the start failed'), ('silent', 'freebsd clean-2', 'does not serve after'),
                  ('foreign-pid', 'freebsd clean-2', 'the daemon is not there'), ('lost', 'rocky check', 'could not be read'),
                  ('no-stage', 'rocky stage', 'no stage'), ('umount', 'rocky fill', 'A MOUNT IS LEFT'),
                  ('writes-stop', 'rocky write', 'the writes ended before the kill'), ('never-full', 'rocky fill', 'not full after'))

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
        self.refused(Pair(type(self), vm_guest='none'), 'never runs on a lab host')
        self.refused(Pair(type(self), vm_guest=''), 'has no answer')
        for name, text in (('virt', 'none\n'), ('virt', '')):
            pair = Pair(type(self))
            (pair.t / 'rocky' / name).write_text(text)
            self.refused(pair, 'no VM guest')

    def refused(self, pair, text):
        self.assertEqual(pair.drive(), 2, pair.said)
        self.assertIn(text, pair.said)
        self.assertEqual((pair.evidence.exists(), pair.world()['dataset'], list((pair.t / 'freebsd/var/tmp').iterdir()), list((pair.t / 'rocky/var/tmp').iterdir())),
                         (False, '', [], []))

    def test_a_bad_fact_leaves_the_name_free(self):
        for name, text, said in (('address', '2: eth0    inet 192.0.2.7/24 scope global eth0\n', 'BAD, not so: 10.99.0.2 is here'),
                                 ('route', '10.99.0.1 via 192.0.2.1 dev eth0 src 192.0.2.7 uid 0\n', 'BAD, not so: 10.99.0.1 is on the wire'),
                                 ('etc/os-release', 'ID="rocky"\nVERSION_ID="9.8"\n', 'BAD, not so: release')):
            with self.subTest(name):
                pair = Pair(type(self))
                (pair.t / 'rocky' / name).write_text(text)
                self.refused(pair, said)
        self.refused(Pair(type(self), rocky_ahead=-7200), 'BAD the clocks of the two VMs are 7200 s apart, at most 60')
        self.assertEqual(Pair(type(self), rocky_ahead=40).drive('--facts'), 0)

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
        self.assertEqual(pair.drive(), 2)
        self.assertIn('BAD', pair.said)
        self.assertEqual(pair.world()['starts'], 1)


class Static(unittest.TestCase):
    def test_limits_are_those_of_the_tool(self):
        serve = (HERE / 'nfs7-serve.sh').read_text()
        self.assertEqual([re.search(r'^%s=(\d+)$' % k, serve, re.M)[1] for k in ('READY_S', 'STOP_S')], [str(verdict.READY_S), str(verdict.STOP_S)])
        self.assertEqual(int(re.search(r'^MORE=(\d+) ', FREEBSD.read_text(), re.M)[1]), verdict.MORE)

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
        for path in (DRIVE, ROCKY, JUDGE, PLAY, Path(logs.__file__), Path(__file__)):
            starts = [i for i, line in enumerate(path.read_text().splitlines()) if re.match(r'\s*(def|class) |[A-Z]', line)]
            for a, b in zip(starts, starts[1:]):
                self.assertLess(b - a, 50, '%s line %d' % (path.name, a + 1))


if __name__ == '__main__':
    unittest.main()
