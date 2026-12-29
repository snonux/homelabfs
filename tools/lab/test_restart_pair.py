"""Offline tests of the steps M1 to M8 on a local pair of VMs (task mc5; docs/lab/Restart-pair.md).

The driver, the plan, the judge and Rocky's writers are the real ones. What the two VMs answer is
played here, in the form that the real scripts gave on 2026-12-26 in an emulated pair;
testdata/restart-pair-m5.json is one step as it was recorded there. No process, clock or mount of
this machine decides anything. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_restart_pair.py' -v
"""
from pathlib import Path
from unittest import mock
import argparse
import contextlib
import importlib.util
import io
import itertools
import json
import os
import re
import shlex
import shutil
import subprocess
import tempfile
import threading
import unittest

import evidence_scrub
import restart_pair_judge as verdict

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
FREEBSD, ROCKY, DRIVE = HERE / 'restart-pair.sh', HERE / 'restart-pair-rocky.py', HERE / 'restart-pair-drive.py'
RUN = 'restart-pair-20270105-r1'
RESTARTED = {'verdict': 'restarted', 'reason': 'killed from outside'}


def load(path):
    spec = importlib.util.spec_from_file_location(path.stem.replace('-', '_'), path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


drive, rocky = load(DRIVE), load(ROCKY)


class World:
    """Both VMs: what they answer to each action, and the clock they share."""

    def __init__(self, fault=None):
        self.now, self.pid, self.killed, self.fault, self.sent = 1000.0, 100, None, fault or {}, []
        self.began, self.gaps, self.apart, self.load = {}, [], 0.0, 0

    def sleep(self, seconds):
        self.now += seconds

    def gap(self, start, end):
        """Nobody answered from start to end: each call of a writer that began then waited for so long."""
        self.gaps.append((float(start), float(end)))

    def after(self, seconds):
        self.now += seconds
        return '%.3f' % self.now

    def new_pid(self):
        self.pid += 1
        return self.pid

    @staticmethod
    def state(name, pid=0, reason=''):
        return 'STATE ' + json.dumps({'supervisor': name, **({'pid': pid} if pid else {}), **({'reason': reason} if reason else {})})

    def left(self, daemons):
        k = self.killed
        return ['READ daemons %d' % daemons, 'KILLED ' + (json.dumps(k) if k else 'none'),
                'READ spent %d' % bool(k and (k.get('spent') or k['verdict'] == 'restarted'))]

    def freebsd(self, action, args):
        if action == 'gap':
            gone, listens = self.after(1), self.after(args[1] + 1)
            self.gap(gone, listens)
            return ['READ gone ' + gone, 'READ listens ' + listens, 'READ call ' + self.after(8), 'READ ready ' + listens]
        if action == 'kill':
            return self.kill()
        if action == 'hold':
            self.killed = dict(RESTARTED)
            self.held = self.after(1)
            return ['READ killed ' + self.held, self.state('starting', self.new_pid())]
        if action == 'release':
            settled = self.after(3)
            self.gap(self.held, settled)
            return ['READ settled ' + settled, self.state('serving', self.pid), *self.left(1)]
        if action == 'expire':
            self.killed = {'verdict': 'refused', 'spent': True, 'reason': 'it was never ready'}
            settled = '%.3f' % (float(self.held) + 151)
            self.now = max(self.now, float(settled))
            self.gap(self.held, settled)
            why = 'the restarted daemon did not serve within 2m0s of the kill (ready: false); the daemon exited: signal: killed'
            return ['READ settled ' + settled, self.state('refusing', reason=why), *self.left(0)]
        if action == 'fence':
            self.killed = {'verdict': 'refused', 'spent': True, 'reason': 'SIGUSR1 ended the automatic restart; the daemon exited'}
            return ['READ killed ' + self.after(1), self.state('starting', self.new_pid()), self.state('refusing'), *self.left(0)]
        if action == 'look':
            return self.left(0 if self.killed['verdict'] == 'refused' else 1)
        if action == 'hup':
            self.killed = None
            return [self.state('serving', self.new_pid()), 'READ old_pid %d' % self.pid, *self.left(1)]
        return ['READ old_pid %d' % self.pid] if action == 'up' else []

    def kill(self):
        out = ['READ old_pid %d' % self.pid, 'READ killed ' + self.after(10)]
        if self.killed:
            self.killed = {'verdict': 'refused', 'spent': True, 'reason': 'the one restart was made after the kill of x'}
            return out + ['READ settled ' + self.after(1), self.state('refusing')]
        self.killed = dict(RESTARTED)
        self.gap(self.now, self.now + 3)
        new = self.new_pid()
        return out + ['READ settled ' + self.after(3), 'READ pid %d' % new, self.state('starting', new), self.state('serving', new),
                      'LOG {"msg":"%s"}' % verdict.RESTARTING]

    def rocky(self, action, args):
        if action == 'begin':
            self.began[args[0]] = self.after(0)
        if action == 'finish':
            return self.finish(args[0])
        if action == 'verify':
            begun = self.began[args[0]]
            return ['READ first ' + begun, 'READ last %.3f' % self.gaps[-1][0], 'READ records %d' % (512 if 'flood' in args[0] else 600),
                    'READ missing 0', 'READ wrong 0', 'READ twice 0', 'READ holes 0', 'READ errors %d' % (5 if args[0] == 'm7-pulse' else 0)]
        if action == 'umount':
            return ['READ umount 0.30']
        if action == 'io':
            return ['READ io EIO 0.20']
        if action == 'leave':
            self.asked = self.after(1)
        if action == 'back':
            return ['READ asked ' + self.asked, 'READ next_boot %d' % (float(self.asked) + 90)]
        return []

    def finish(self, name):
        """What a writer did since begin. The one on volume b had no gap."""
        begun, errors = self.began[name], ['ERROR EIO 5 from 1.000 to 2.000'] if name == 'm7-pulse' else []
        gaps = [g for g in self.gaps if g[0] > float(begun)] if name not in ('m6-sync', 'm6-sync2') else []
        slow = ['SLOW %d %.3f %.3f ok' % (i, a + 0.2, b - a + 2) for i, (a, b) in enumerate(gaps)] + ['SLOW 99 %s 0.100 ok' % begun]
        return ['READ done 600', 'READ errors %d' % (5 * len(errors)), 'READ exists 0', 'READ ended yes', 'READ before_stop 400',
                'READ first ' + begun, 'READ last ' + self.after(10), *slow, *errors, *([] if 'names' in name else ['READ close 0.100'])]

    def answer(self, who, command, _stdin, _limit=0):
        """What Drive.send gives."""
        words = shlex.split(command)
        if words[0] == 'umask':
            return 0, b''  # an upload
        action, run, *args = words[words.index('--' if who == 'freebsd' else '-') + 1:]
        assert run == RUN, command
        label = action
        if action == 'do':
            label, action, *args = args
        args = [int(a) if a.isdigit() else a for a in args]
        if action != 'clock':
            self.sent.append((who, action))
        if action == 'facts':
            return 0, b'CLOCK 1.0\n'
        if action == 'clock':
            self.load += 1
            return 0, b'LOAD %.2f\nSTOLEN %.2f\nCLOCK %.3f\n' % (self.load, self.load / 10, self.now + (self.apart if who == 'rocky' else 0))
        if action in ('config', 'guest-files', 'log'):
            return 0, b'PLAYED SECRET' if action == 'guest-files' else b'{}'
        status, lines = self.fault.get(label, self.fault.get(action, lambda lines: (0, lines)))(self.part(who, action, args))
        end = ' '.join(['RESULT', 'STOP' if status else 'OK', label, *(map(str, args) if who == 'rocky' else ())])
        return status, '\n'.join([*lines, end, '']).encode()

    def part(self, who, action, args):
        head = ['READ run ' + RUN, 'READ at ' + self.after(0.01)]
        return head + (['READ boot 900'] + self.freebsd(action, args) if who == 'freebsd' else self.rocky(action, args))


class Run:
    """One run of the driver over a played world, in this process."""

    def __init__(self, test, steps=verdict.USUAL, fault=None):
        self.t = Path(tempfile.mkdtemp(prefix='hfs-restart-pair-'))
        test.addClassCleanup(shutil.rmtree, self.t, ignore_errors=True)
        for name in drive.BINARIES:
            (self.t / name).write_text('played ' + name)
        self.evidence, self.world, self.slept = self.t / 'evidence', World(fault), []
        self.argv = ['--run', RUN, '--bin', str(self.t), '--pool', 'tank', '--freebsd', 'x', '--rocky', 'x', '--evidence', str(self.evidence), '--steps', ','.join(steps)]

    def go(self, *more, dirty='', built='vcs.revision=c0ffee\nvcs.modified=false\n', heads=None):
        """The exit status; self.said is what was printed."""
        out = io.StringIO()
        clock = itertools.count(0, 60)
        with contextlib.ExitStack() as stack:
            stack.enter_context(mock.patch.object(drive.Drive, 'send', lambda _, *a: self.world.answer(*a)))
            stack.enter_context(mock.patch.object(drive, 'git', lambda *a: dirty if a[0] == 'status' else next(heads) if heads else 'c0ffee'))
            stack.enter_context(mock.patch.object(drive.subprocess, 'run', lambda *_, **__: argparse.Namespace(stdout=built)))
            stack.enter_context(mock.patch.object(drive.time, 'sleep', lambda s: (self.slept.append(s), self.world.sleep(s))))
            stack.enter_context(mock.patch.object(drive.time, 'time', lambda: self.world.now))
            stack.enter_context(mock.patch.object(drive.time, 'monotonic', lambda: next(clock)))
            stack.enter_context(contextlib.redirect_stdout(out))
            stack.enter_context(contextlib.redirect_stderr(out))
            status = drive.main([*self.argv, *more])
        self.said = out.getvalue()
        return status


class Passes(unittest.TestCase):
    """One good run of all steps, and what the judge says when one thing in its evidence is another."""

    @classmethod
    def setUpClass(cls):
        cls.run_ = Run(cls)
        cls.status = cls.run_.go()

    def test_the_run_passes(self):
        self.assertEqual(self.status, 0, self.run_.said)
        self.assertIn('RESULT PASS %s, a local pair, not f3' % RUN, self.run_.said)
        found = verdict.judge(self.run_.evidence)
        self.assertEqual({k: v for k, (v, _, _) in found.items()}, {s: 'INCONCLUSIVE' if s == 'm7' else 'PASS' for s in verdict.USUAL})
        readme = (self.run_.evidence / 'README.md').read_text()
        for text in ('Local pair, not f3', 'M7 needs a kubelet', 'stays off by', '| M4a | PASS |', 'c0ffee'):
            self.assertIn(text, readme)

    def test_the_order_and_the_pauses(self):
        turns = [t for t in verdict.plan(verdict.USUAL) if t.who != 'driver']
        sent = [s for s in self.run_.world.sent if s[1] not in ('facts', 'config', 'guest-files', 'log', 'setup', 'install', 'begin', 'ready', 'end')]
        self.assertEqual(sent, [(t.who, t.action) for t in turns if t.action != 'begin'])
        self.assertEqual(sum(self.run_.slept), sum(t.args[0] for t in verdict.plan(verdict.USUAL) if t.who == 'driver'))
        self.assertEqual(turns[-1].label.split('-')[0], 'm8', 'the step that reboots Rocky is the last')
        self.assertEqual(self.run_.world.sent.count(('freebsd', 'gap')), 12)

    def test_no_key_in_the_evidence(self):
        for path in self.run_.evidence.iterdir():
            self.assertNotIn(b'PLAYED SECRET', path.read_bytes(), path)

    def copy(self):
        to = Path(tempfile.mkdtemp(prefix='hfs-restart-pair-copy-')) / 'e'
        self.addCleanup(shutil.rmtree, to.parent)
        shutil.copytree(self.run_.evidence, to)
        return to

    def test_a_missing_file_or_turn_is_a_fail(self):
        to = self.copy()
        for name in verdict.USUAL:
            label = [t.label for t in verdict.plan([name]) if t.who != 'driver'][2]
            with self.subTest(label=label):
                path, turns = to / (label + '.txt'), to / 'turns.txt'
                text, all_ = path.read_text(), turns.read_text()
                path.unlink()
                self.assertEqual(verdict.judge(to)[name][0], 'FAIL')
                path.write_text('')
                self.assertEqual(verdict.judge(to)[name][0], 'FAIL')
                path.write_text(text)
                turns.write_text(re.sub(r'(?m)^%s .*\n' % label, '', all_))
                self.assertEqual(verdict.judge(to)[name][0], 'FAIL')
                turns.write_text(re.sub(r'(?m)^(%s \w+) 0$' % label, r'\1 1', all_))
                self.assertEqual(verdict.judge(to)[name][0], 'FAIL')
                turns.write_text(all_)
        for name in ('turns.txt', 'plan.txt', 'clocks.txt'):
            other = self.copy()
            (other / name).unlink()
            self.assertTrue(verdict.failed(verdict.judge(other)))

    def test_each_rule_sees_its_fault(self):
        to = self.copy()
        for step, action, nth, pattern, new, wrong in MUTATIONS:
            with self.subTest(step=step, action=action, nth=nth, wrong=wrong):
                label = [t.label for t in verdict.plan([step]) if t.action == action][nth]
                path = to / (label + '.txt')
                text = path.read_text()
                changed = re.sub(pattern, new, text, count=1, flags=re.M)
                self.assertNotEqual(text, changed, 'the mutation changes nothing')
                path.write_text(changed)
                got = verdict.judge(to)
                path.write_text(text)
                self.assertEqual([s for s in got if got[s][0] == 'FAIL'], [step])
                self.assertRegex(' '.join(got[step][1]), wrong)

    def planted(self, to, turn, pattern, new):
        """What the judge says of the turn's step when its file says something else."""
        path = to / (turn.label + '.txt')
        text = path.read_text()
        changed, n = re.subn(pattern, new, text, flags=re.M)
        self.assertGreater(n, 0, turn.label)
        path.write_text(changed)
        got = verdict.judge(to)
        path.write_text(text)
        return got[turn.label.split('-')[0]]

    def test_every_umount_has_to_be_quick(self):
        to, all_ = self.copy(), [t for t in verdict.plan(verdict.USUAL) if t.action == 'umount']
        self.assertEqual({t.label.split('-')[0] for t in all_}, set(verdict.USUAL))
        for t in all_:
            with self.subTest(label=t.label):
                found = self.planted(to, t, r'^READ umount \S+', 'READ umount 15.01')
                self.assertEqual((found[0], '%s: the umount took 15.0 s' % t.label in found[1]), ('FAIL', True), found)

    def test_every_writer_has_to_write_across_its_gap(self):
        to, all_ = self.copy(), [t for t in verdict.plan(verdict.USUAL) if t.action == 'finish']
        self.assertEqual({t.label.split('-')[0] for t in all_}, {'m1', 'm2', 'm3', 'm6', 'm7'})
        for t in all_:
            for pattern, new in ((r'^READ first \S+', 'READ first 99999'), (r'^READ last \S+', 'READ last 5')):
                with self.subTest(label=t.label, new=new):
                    found = self.planted(to, t, pattern, new)
                    self.assertEqual((found[0], '%s: it did not write before and after the gap' % t.label in found[1]), ('FAIL', True), found)
            if t.args[0].split('-')[1] in verdict.BLOCKED and t.args[1] == 'a':
                with self.subTest(label=t.label, new='no call that waited'):
                    found = self.planted(to, t, r'^SLOW (\S+) (\S+) \S+', r'SLOW \1 \2 0.2')
                    self.assertEqual((found[0], 'no call of the writer waited' in ' '.join(found[1])), ('FAIL', True), found)

    def test_the_clocks_are_part_of_the_evidence(self):
        to = self.copy()
        path = to / 'clocks.txt'
        text = path.read_text()
        self.assertEqual([x.split()[0] for x in text.splitlines()], [*verdict.USUAL, 'end'])
        for new in ('m5 2.10\n', 'm5 nan\n', ''):  # before M5 and so after M4a
            path.write_text(text.replace('m5 0.00\n', new))
            got = verdict.judge(to)
            self.assertEqual([s for s in got if got[s][0] == 'FAIL'], ['m4a', 'm5'], new)
        path.write_text(text.replace('end 0.00\n', ''))
        self.assertEqual(verdict.judge(to)['m8'][0], 'FAIL')

    def test_errors_of_m8_that_came_with_the_io_are_right(self):
        """The writer may still have lived when the export answered."""
        t = next(t for t in verdict.plan(['m8']) if t.action == 'verify')
        found = self.planted(self.copy(), t, r'errors 0', 'errors 2\nREAD first_error 99999.0\nERROR EIO 2 from 1 to 2')
        self.assertEqual((found[0], '2 calls got an error' in found[2]), ('PASS', True), found)

    def test_the_scrubbed_evidence_has_the_same_verdict(self):
        """The run's name, the times and the load are no values that evidence_scrub.py replaces."""
        to = self.copy()
        with contextlib.redirect_stdout(io.StringIO()):
            evidence_scrub.main([str(to)])
        self.assertEqual(verdict.judge(to), verdict.judge(self.run_.evidence))
        self.assertIn('READ run ' + RUN, (to / 'm2-001-up.txt').read_text())

    def test_the_load_stands_beside_the_numbers(self):
        """Also of a step that failed, and what nobody could read is unknown and no fault."""
        to = self.copy()
        path = to / 'load.txt'
        self.assertEqual([x.split()[0] for x in path.read_text().splitlines()], [*verdict.USUAL, 'end'])
        path.write_text('m2 laptop.load=1.00 laptop.vms_waited=5.00 freebsd.load=0.10 rocky.load=0.20 rocky.stolen=1.00\n'
                        'm3 laptop.load=9.00 laptop.vms_waited=45.00 freebsd.load=3.10 rocky.load=2.20 rocky.stolen=31.00\nend rocky.stolen=3\n')
        t = next(t for t in verdict.plan(['m2']) if t.action == 'umount')
        self.planted(to, t, r'^READ umount \S+', 'READ umount 15.01')
        (to / (t.label + '.txt')).write_text((to / (t.label + '.txt')).read_text().replace('umount 0.30', 'umount 15.01'))
        rows = dict(re.findall(r'(?m)^\| (M\w+) \| (.*) \|$', verdict.table(verdict.judge(to))))
        for text in ('FAIL', 'took 15.0 s', 'load laptop 1.0 to 9.0, freebsd 0.1 to 3.1, rocky 0.2 to 2.2', 'stolen from rocky 30.0 s', 'waited for a CPU of the laptop 40.0 s'):
            self.assertIn(text, rows['M2'])
        self.assertIn('stolen from rocky unknown', rows['M3'])
        self.assertTrue(rows['M3'].startswith('PASS'))
        path.unlink()
        self.assertEqual(verdict.judge(to)['m3'][0], 'PASS')

    def test_every_reading_is_needed(self):
        to = self.copy()
        for step in verdict.USUAL:
            for t in verdict.plan([step]):
                path = to / (t.label + '.txt')
                if t.who == 'driver' or step == 'm4' and t.label > 'm4-008':
                    continue
                text = path.read_text()
                for line in re.findall(r'^(?:READ|KILLED) .*\n', text, re.M):
                    if line.split()[1] in OPTIONAL or t.action == 'verify' and step != 'm8' and line.split()[1] in ('first', 'last') or t.action == 'fence' and ' killed ' in line:
                        continue
                    if t.action in ('up', 'hup') and ' old_pid ' in line and step != 'm4':
                        continue
                    path.write_text(text.replace(line, ''))
                    with self.subTest(label=t.label, line=line):
                        self.assertEqual(verdict.judge(to)[step][0], 'FAIL')
                path.write_text(text)


# Readings for people: no rule asks for them. The step's boot is compared with that of the other parts.
OPTIONAL = {'boot', 'ready', 'before_stop', 'twice'}

# (step, action, which of them, what in it, what instead, what the judge says)
MUTATIONS = (
    ('m1', 'gap', 0, r'^READ call \S+', 'READ call 9999.0', 'first call came'),
    ('m1', 'gap', 11, r'^READ call \S+', 'READ call', 'no reading call'),
    ('m1', 'gap', 3, r'^READ gone \S+', 'READ gone 99999.0', 'somebody listened'),
    ('m1', 'finish', 0, r'^SLOW 7 .*\n', '', 'no call of the writer waited for the end of the gap of 1'),
    ('m1', 'finish', 0, r'^SLOW 11 (\S+) \S+', r'SLOW 11 \1 60.0', 'no call of the writer waited for the end of the gap of 3'),
    ('m1', 'finish', 0, r'^SLOW 11 (\S+) \S+', r'SLOW 11 \1 364.0', 'a call that waited came back only 6'),
    ('m1', 'finish', 0, r'^SLOW 0 (\S+) \S+', r'SLOW 0 \1 70.0', 'a call that waited came back only 6'),
    ('m1', 'finish', 0, r'^RESULT', 'SLOW 77 99999.0 61.0 ok\nRESULT', 'began after the gap took 61.0 s'),
    ('m6', 'finish', 1, r'^RESULT', 'SLOW 77 99999.0 61.0 ok\nRESULT', 'began after the gap took 61.0 s'),
    ('m1', 'verify', 0, r'missing 0', 'missing 1', 'are missing'),
    ('m2', 'kill', 0, r'^STATE .*serving.*\n', '', 'does not serve again'),
    ('m2', 'kill', 0, r'^(STATE .*starting.*\n)', r'\1\1', 'not one start'),
    ('m2', 'kill', 0, r'^LOG .*\n', '', 'not one start'),
    ('m2', 'kill', 0, r'^READ boot 900', 'READ boot 990', 'has booted'),
    ('m2', 'finish', 0, r'^SLOW 0 .*\n', '', 'no call of the writer waited'),
    ('m2', 'finish', 1, r'^READ first \S+', 'READ first 99999', 'before and after the gap'),
    ('m2', 'finish', 1, r'^READ errors 0', 'READ errors 1', '1 errors, and the lines name 0'),
    ('m2', 'finish', 1, r'^RESULT', 'ERROR close-EIO 1 from 1 to 1\nRESULT', 'got an error'),
    ('m2', 'finish', 1, r'^READ done 600', 'READ done 900', 'not all of its 900 records'),
    ('m2', 'verify', 0, r'records 600', 'records 5', 'not all of its 600 records'),
    ('m2', 'kill', 0, r'^READ settled \S+', 'READ settled 1.0', 'a gap of -'),
    ('m2', 'kill', 0, r'^READ settled \S+', 'READ settled 99999', 'a gap of'),
    ('m2', 'umount', 0, r'0\.30', '15.20', 'umount took'),
    ('m2', 'umount', 1, r'0\.30', 'nan', 'no number'),
    ('m2', 'umount', 1, r'^RESULT OK umount a', 'RESULT OK umount b', 'did not end with RESULT OK'),
    ('m2', 'look', 0, r'^RESULT OK \S+', 'RESULT OK m2-012-look', 'did not end with RESULT OK'),
    ('m2', 'look', 0, r'daemons 1', 'daemons 2', '2 daemons'),
    ('m2', 'look', 0, r'spent 1', 'spent 0', 'alarm'),
    ('m2', 'finish', 0, r'^READ ended yes', 'READ ended OSError', 'did not end'),
    ('m2', 'finish', 1, r'^RESULT', 'ERROR EIO 1 from 1 to 2\nRESULT', 'got an error'),
    ('m2', 'finish', 1, r'^READ last \S+', 'READ last 5', 'before and after the gap'),
    ('m2', 'verify', 1, r'wrong 0', 'wrong 3', '3 are wrong'),
    ('m2', 'hup', 0, r'^KILLED none', 'KILLED {"verdict":"restarted","reason":""}', 'killed.json is not'),
    ('m2', 'hup', 0, r'spent 0', 'spent 1', 'alarm'),
    ('m3', 'finish', 0, r'^RESULT', 'ERROR EEXIST 1 from 1 to 2\nRESULT', 'got an error'),
    ('m3', 'verify', 0, r'twice 0', 'twice 1', '1 are there twice'),
    ('m2', 'look', 0, r'^READ run \S+', 'READ run restart-pair-20270105-r2', 'is of another run'),
    ('m3', 'mount', 0, r'^READ run \S+', 'READ run restart-pair-20260101-r9', 'is of another run'),
    ('m2', 'look', 0, r'^READ at \S+', 'READ at 5', 'did not begin after the turn before'),
    ('m2', 'umount', 0, r'^READ at \S+', 'READ at 5', 'did not begin after the turn before'),
    ('m2', 'finish', 0, r'^SLOW 0 (\S+) \S+', r'SLOW 0 \1 90.0', 'a call that waited came back only 87.2 s after the gap'),
    ('m2', 'finish', 0, r'^RESULT', 'SLOW 77 99999.0 61.0 ok\nRESULT', 'began after the gap took 61.0 s'),
    ('m2', 'finish', 1, r'^READ close \S+', 'READ close 61.0', 'the close took 61.0 s'),
    ('m6', 'finish', 3, r'^READ close \S+', 'READ close 60.0', 'the close came back only'),
    ('m2', 'verify', 0, r'holes 0', 'holes 2', 'no line for 2 records'),
    ('m2', 'verify', 0, r'errors 0', 'errors 2', 'has other errors'),
    ('m3', 'hup', 0, r'^KILLED none', 'KILLED {}', 'killed.json is not'),
)
MUTATIONS += (
    ('m4', 'umount', 7, r'0\.30', '15.20', 'umount took'),
    ('m4', 'kill', 19, r'^LOG .*\n', '', 'not one start'),
    ('m4', 'kill', 9, r'^READ old_pid \d+', 'READ old_pid 5', 'did not kill the daemon that m4-0'),
    ('m4', 'up', 0, r'^READ old_pid \d+', 'READ old_pid 5', 'did not kill the daemon that m4-0'),
    ('m4', 'hup', 20, r'spent 0', 'spent 1', 'alarm'),
    ('m4a', 'fence', 0, r'SIGUSR1', 'x', 'SIGUSR1'),
    ('m4a', 'fence', 0, r'^RESULT', 'STATE {"supervisor":"serving"}\nRESULT', 'before it served'),
    ('m4a', 'io', 0, r'EIO', 'done', 'not EIO'),
    ('m5', 'kill', 1, r'^RESULT', 'STATE {"supervisor":"starting"}\nRESULT', 'not answered with IO'),
    ('m5', 'look', 1, r'daemons 0', 'daemons 1', '1 daemons'),
    ('m5', 'look', 1, r'"refused"', '"restarted"', 'killed.json is not'),
    ('m6', 'release', 1, r'^READ settled \S+', 'READ settled 1.0', 'no gap'),
    ('m6', 'finish', 2, r'^READ last \S+', 'READ last 5', 'before and after the gap'),
    ('m6', 'finish', 1, r'^SLOW 0 .*\n', '', 'no call of the writer waited'),
    ('m6', 'finish', 0, r'^SLOW 99 (\S+) \S+', r'SLOW 99 \1 61.0', 'stood still'),
    ('m6', 'finish', 0, r'^READ close \S+', 'READ close 70.0', 'stood still'),
    ('m6', 'finish', 2, r'^READ close \S+', 'READ close 70.0', 'stood still'),
    ('m6', 'finish', 2, r'^SLOW 99 (\S+) \S+', r'SLOW 99 \1 61.0', 'stood still'),
    ('m6', 'verify', 1, r'records 512', 'records 500', 'not all of its 512'),
    ('m6', 'umount', 3, r'0\.30', '15.20', 'umount took'),
    ('m7', 'finish', 0, r'^READ last \S+', 'READ last 5', 'before and after the gap'),
    ('m1', 'finish', 0, r'^READ first \S+', 'READ first 99999', 'before and after the gap'),
    ('m5', 'kill', 1, r'^READ old_pid \d+', 'READ old_pid 5', 'did not kill the restarted'),
    ('m6', 'finish', 0, r'^RESULT', 'ERROR EIO 1 from 1 to 2\nRESULT', 'got an error'),
    ('m7', 'expire', 0, r'^READ settled \S+', 'READ settled 99999.0', 'did not end with IO'),
    ('m7', 'finish', 0, r'^READ first \S+', 'READ first 99999', 'before and after the gap'),
    ('m7', 'finish', 0, r'^SLOW 0 .*\n', '', 'no call of the writer waited'),
    ('m7', 'verify', 0, r'wrong 0', 'wrong 1', '1 are wrong'),
    ('m7', 'umount', 0, r'0\.30', '15.20', 'umount took'),
    ('m7', 'expire', 0, r'did not serve within', 'x', 'did not serve in time'),
    ('m7', 'expire', 0, r'it was never ready', 'x', 'killed.json is not'),
    ('m7', 'finish', 0, r'^ERROR EIO', 'ERROR ESTALE', 'not EIO'),
    ('m7', 'finish', 0, r'^ERROR .*\n', '', 'not EIO'),
    ('m8', 'back', 0, r'^READ next_boot \d+', 'READ next_boot 5', 'not booted'),
    ('m8', 'back', 0, r'^READ asked \S+', 'READ asked 99', 'not asked to reboot inside'),
    ('m8', 'verify', 0, r'^READ last \S+', 'READ last 99', 'did not write until the kill'),
    ('m8', 'umount', 0, r'0\.30', '15.20', 'umount took'),
    ('m8', 'verify', 0, r'errors 0', 'errors 5\nREAD first_error 1100.0\nERROR EIO 5 from 1 to 2', 'an error before the kill'),
    ('m8', 'verify', 0, r'errors 0', 'errors 5\nREAD first_error 99999.0\nERROR ESTALE 5 from 1 to 2', 'or not EIO'),
    ('m8', 'verify', 0, r'errors 0', 'errors 5\nERROR EIO 5 from 1 to 2', 'no reading first_error'),
    ('m8', 'verify', 0, r'holes 0', 'holes 14', 'no line for 14'),
    ('m8', 'verify', 0, r'missing 0', 'missing 2', 'are missing'),
)


def stops(lines):
    return 1, lines


class Ends(unittest.TestCase):
    def test_the_first_failure_ends_the_run(self):
        for label, steps in (('begin-freebsd', ('m2',)), ('m2-007-kill', ('m2', 'm5')), ('m2-012-umount', ('m2',))):
            with self.subTest(label=label):
                name = {'begin-freebsd': 'begin', 'm2-012-umount': 'umount'}.get(label, label)
                r = Run(type(self), steps, {name: stops})
                self.assertEqual(r.go(), 1, r.said)
                self.assertEqual((r.evidence / 'turns.txt').read_text().splitlines()[-1].split()[::2], [label, '1'])
                self.assertIn('Nothing was removed', r.said)
                self.assertIn('RESULT STOP ' + RUN, r.said)
                self.assertEqual('| M2 | not run |' in r.said, label == 'begin-freebsd', r.said)
                self.assertFalse((r.evidence / 'README.md').exists())
                self.assertTrue((r.evidence / 'supervise-a.log').is_file(), 'the logs of a stopped run')
                self.assertNotIn(('freebsd', 'end'), r.world.sent)

    def test_the_table_says_who_stopped_and_who_never_ran(self):
        r = Run(type(self), ('m2', 'm3', 'm5'), {'m3-006-kill': lambda lines: (1, [*lines, 'RESULT STOP m3-006-kill: the daemon is not there'])})
        self.assertEqual(r.go(), 1, r.said)
        rows = dict(re.findall(r'(?m)^\| (M\w+) \| (.*) \|$', (r.evidence / 'verdict.txt').read_text()))
        self.assertTrue(rows['M2'].startswith('PASS'), rows)
        self.assertRegex(rows['M3'], r'^FAIL \| m3-006-kill: RESULT STOP m3-006-kill')
        self.assertEqual(rows['M5'], 'not run | ')
        self.assertEqual([x.split()[0] for x in (r.evidence / 'load.txt').read_text().splitlines()], ['m2', 'm3', 'stop'])
        self.assertNotIn('unknown to', rows['M3'], 'the load at the stop')

    def test_m7_alone_is_inconclusive(self):
        r = Run(type(self), ('m7',))
        self.assertEqual((r.go(), 'RESULT INCONCLUSIVE' in r.said), (3, True), r.said)
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(verdict.main([str(r.evidence)]), 3)

    def test_clocks_that_drift_end_the_run(self):
        r = Run(type(self), ('m2', 'm5'), {'down': lambda lines: (setattr(r.world, 'apart', 2.5), (0, lines))[1]})
        self.assertEqual(r.go(), 1, r.said)
        self.assertIn('before m5 the clocks of the VMs are 2.5 s apart', r.said)
        self.assertEqual(r.world.sent[-7][1], 'down', 'then only the logs are read')

    def test_a_bad_verdict_fails_the_run(self):
        r = Run(type(self), ('m5',), {'io': lambda _: (0, ['READ io done 0.1'])})
        self.assertEqual(r.go(), 1, r.said)
        self.assertIn('RESULT FAIL', r.said)
        self.assertFalse((r.evidence / 'README.md').exists())

    def test_rocky_that_does_not_come_back_is_not_forced(self):
        r = Run(type(self), ('m8',), {'back': stops})
        self.assertEqual(r.go(), 1, r.said)
        last = r.world.sent[[a for _, a in r.world.sent].index('leave') + 1:]
        self.assertEqual({a for _, a in last}, {'expire', 'back', 'log'}, 'after "leave" it only looks and asks')
        self.assertGreater(len(last), 20)

    def test_refused_before_anything_is_changed(self):
        for text, kw in (('not clean', {'dirty': ' M x'}), ('not a clean build', {'built': 'vcs.revision=other'})):
            r = Run(type(self))
            self.assertEqual((r.go(**kw), text in r.said, r.evidence.exists(), r.world.sent), (2, True, False, []), r.said)
        r = Run(type(self))
        r.evidence.mkdir()
        self.assertEqual((r.go(), 'never used twice' in r.said, r.world.sent), (2, True, []), r.said)
        r = Run(type(self), ('m2', 'm9'))
        self.assertEqual((r.go(), r.world.sent), (2, []), r.said)
        r = Run(type(self))
        with mock.patch.object(World, 'answer', lambda *_: (1, b'BAD x\nCLOCK 5\n')):
            self.assertEqual((r.go(), 'a fact is BAD' in r.said, r.evidence.exists()), (2, True, False), r.said)

    def test_the_readme_names_the_commit_that_ran(self):
        """Not the one that the checkout has when the run is over."""
        r, heads = Run(type(self), ('m5',)), iter(['c0ffee', 'later', 'later'])
        self.assertEqual(r.go(heads=heads), 0, r.said)
        self.assertIn('commit `c0ffee`', (r.evidence / 'README.md').read_text())

    def test_no_lab_host_in_a_prefix(self):
        for prefix in ('ssh root@f3', 'ssh f0.lan', 'ssh -J f2 root@127.0.0.1', 'ssh -oProxyJump=root@f1:22 x', 'ssh rocky.lan.buetow.org', 'ssh root@rocky.lan', 'ssh r2', 'ssh hfs-test0'):
            r = Run(type(self))
            at = r.argv.index('--rocky') + 1
            r.argv[at] = prefix
            with self.subTest(prefix=prefix):
                self.assertEqual((r.go(), 'is a lab host' in r.said, r.world.sent), (2, True, []), r.said)
        r = Run(type(self))
        r.argv[r.argv.index('--rocky') + 1] = 'ssh -F /home/f3x/rocky.cfg -p 2342 root@127.0.0.1'
        self.assertEqual(r.go('--facts'), 0, r.said)

    def test_no_jump_host_in_any_spelling(self):
        for prefix in ('ssh -J x root@pair', 'ssh -Jx pair', 'ssh -vJx pair', 'ssh pair -Jx', 'ssh -p 2341 pair -J x', 'ssh -W pair:22 x', 'ssh -Wpair:22 x', 'ssh -o ProxyJump=x pair',
                       'ssh -oproxyjump=x pair', 'ssh -o "ProxyJump x" pair', "ssh -o 'ProxyCommand nc x 22' pair", '/usr/bin/ssh -4oProxyCommand=nc pair', 'env A=b ssh -Jx pair'):
            with self.subTest(prefix=prefix), self.assertRaisesRegex(drive.Refused, 'jump host'), mock.patch.object(drive.subprocess, 'run', side_effect=AssertionError('it ran')):
                drive.no_jump(shlex.split(prefix))
        said = 'host pair\nhostname 127.0.0.1\nproxycommand none\n'
        for more, wrong in (('', None), ('proxyjump x\n', 'jump host'), ('proxycommand nc x 22\n', 'jump host'), ('hostname f3.lan\n', 'is a lab host')):
            with self.subTest(more=more), mock.patch.object(drive.subprocess, 'run', return_value=argparse.Namespace(stdout=said + more)) as run:
                with self.assertRaisesRegex(drive.Refused, wrong) if wrong else contextlib.nullcontext():
                    drive.no_jump(['ssh', '-F', 'x', '-p', '2341', 'root@127.0.0.1'])
                self.assertEqual(run.call_args[0][0], ['ssh', '-G', '-F', 'x', '-p', '2341', 'root@127.0.0.1'])

    def test_facts_only_look(self):
        r = Run(type(self))
        self.assertEqual((r.go('--facts'), r.world.sent, r.evidence.exists()), (0, [('freebsd', 'facts'), ('rocky', 'facts')], False), r.said)
        r.world.apart = -2.5
        self.assertEqual((r.go('--facts'), 'BAD the clocks' in r.said), (1, True), r.said)


class Recorded(unittest.TestCase):
    """One step as the emulated pair gave it: the judge reads what the real scripts write."""

    def test_m5(self):
        files = json.loads((HERE / 'testdata/restart-pair-m5.json').read_text())
        with tempfile.TemporaryDirectory(prefix='hfs-restart-pair-') as d:
            for name, text in files.items():
                (Path(d) / name).write_text(text)
            found = verdict.judge(d)
            self.assertEqual((found['m5'][0], list(found)), ('PASS', ['m5']), found)


class Writers(unittest.TestCase):
    """Rocky's writers on a folder of this machine."""

    def setUp(self):
        self.t = tempfile.mkdtemp(prefix='hfs-restart-pair-')
        self.addCleanup(shutil.rmtree, self.t)
        os.makedirs(self.t + '/var/tmp')
        out = io.StringIO()
        for patch in (mock.patch.object(rocky, 'ROOT', self.t), mock.patch.object(rocky, 'mounted', lambda _: True),
                      mock.patch.object(rocky.os, 'O_DIRECT', 0), mock.patch.object(rocky, 'guards', lambda: None), contextlib.redirect_stdout(out)):  # not every file system has O_DIRECT
            patch.__enter__()
            self.addCleanup(patch.__exit__, None, None, None)
        self.out, self.p = out, rocky.Pair(RUN)
        rocky.setup(self.p)

    def said(self):
        text = self.out.getvalue()
        self.out.seek(0)
        self.out.truncate()
        return dict(re.findall(r'^READ (\S+) (\S+)', text, re.M)), text

    def write(self, name, records):
        """A writer that is stopped after so many records, by a clock that no machine can slow down."""
        w, stop = rocky.Writer(self.p, name, 'a'), iter([False] * records)
        w.pause = w.after = 0
        with mock.patch.object(rocky.os.path, 'exists', lambda _: next(stop, True)):
            w.run()
        rocky.summary(self.p, name, 'a', records)
        read, _ = self.said()
        self.assertEqual((read['done'], read['errors'], read['ended']), (str(records), '0', 'yes'))
        return self.p.mnt('a') + '/' + name

    def verified(self, name):
        rocky.verify(self.p, name, 'a')
        return self.said()[0]

    def test_bytes(self):
        for name, records, kept in (('m2-sync', 20, 20), ('m2-plain', 300, 300), ('m6-flood', 520, 512)):
            with self.subTest(name=name):
                path = self.write(name, records)
                read = self.verified(name)
                self.assertEqual((read['records'], read['missing'], read['wrong']), (str(kept), '0', '0'))
                with open(path, 'r+b') as f:
                    f.seek(5000)
                    f.write(b'?')
                self.assertEqual(self.verified(name)['wrong'], '1')
                os.truncate(path, os.path.getsize(path) - 1)
                self.assertEqual(self.verified(name)['missing'], '1')

    def test_a_record_that_failed_may_be_there_or_not(self):
        self.write('m7-pulse', 5)
        log = Path(self.p.file('m7-pulse', 'a', 'log'))
        lines = log.read_text().splitlines(True)
        log.write_text(''.join(lines[:3]) + lines[3].replace(' ok', ' EIO') + lines[4] + '5 1.0')  # and the last line is cut short
        self.assertEqual((self.verified('m7-pulse')['records'], self.verified('m7-pulse')['missing']), ('4', '0'))
        Path(self.p.file('m7-pulse', 'a', 'done')).write_text('{"done": 4, "errors": 1, "exists": 0, "ended": "yes"}')
        rocky.summary(self.p, 'm7-pulse', 'a', 5)
        self.assertIn('ERROR EIO 1 from', self.said()[1])

    def test_names(self):
        path = self.write('m3-names', 30)
        self.assertEqual(self.verified('m3-names'), {'records': '30', 'missing': '0', 'twice': '0', 'wrong': '0', 'errors': '0', 'holes': '0'})
        os.rmdir(path + '/000002')
        os.mkdir(path + '/zzz')
        read = self.verified('m3-names')
        self.assertEqual((read['missing'], read['wrong']), ('1', '1'))

    def test_a_directory_that_is_there_already_is_counted_apart(self):
        real = os.mkdir

        def mkdir(path, *a):
            real(path, *a)
            if path.endswith('/000002'):
                raise FileExistsError(17, 'played')
        with mock.patch.object(rocky.os, 'mkdir', mkdir):
            w, stop = rocky.Writer(self.p, 'm3-names', 'a'), iter([False] * 6)
            w.pause = w.after = 0
            with mock.patch.object(rocky.os.path, 'exists', lambda _: next(stop, True)):
                w.run()
        self.assertEqual((w.done, w.exists, w.errors), (5, 1, 0))
        self.assertEqual(self.verified('m3-names')['missing'], '0')

    def test_a_close_that_fails_is_told(self):
        """A writer without fsync hears of lost data there and nowhere else."""
        real = os.close

        def close(fd):
            real(fd)
            raise OSError(5, 'played')
        w, stop = rocky.Writer(self.p, 'm2-plain', 'a'), iter([False] * 5)
        w.pause = w.after = 0
        with mock.patch.object(rocky.os.path, 'exists', lambda _: next(stop, True)), mock.patch.object(rocky.os, 'close', close):
            w.run()
        rocky.summary(self.p, 'm2-plain', 'a', 5)
        read, text = self.said()
        self.assertEqual((read['done'], read['errors'], read['ended']), ('5', '1', 'yes'))
        self.assertRegex(text, r'(?m)^ERROR close-EIO 1 from')

    def test_a_call_that_hangs_ends_the_step(self):
        self.assertEqual(rocky.in_child(lambda: None, 60), 'done')
        self.assertEqual(rocky.in_child(lambda: os.stat(self.t + '/none'), 60), 'ENOENT')
        r, w = os.pipe()
        try:
            with self.assertRaisesRegex(rocky.Stop, 'has not returned'):
                rocky.in_child(lambda: (os.close(w), os.read(r, 1)), 0.2)
        finally:
            os.close(w)  # the child reads the end of the pipe, and ends
            os.close(r)
            os.wait()

    def test_a_writer_goes_on_a_little_after_stop(self):
        """So its last calls began after the one that waited; and it may be asked to stop twice."""
        w, asked = rocky.Writer(self.p, 'm2-sync', 'a'), iter([False] * 4)
        w.pause = 0
        with mock.patch.object(rocky.os.path, 'exists', lambda _: next(asked, True)):
            w.run()
        self.assertEqual(w.done, 4 + rocky.AFTER)
        for _ in range(2):
            rocky.finish(self.p, 'm2-sync', 'a')
            self.assertEqual(self.said()[0]['done'], '7')

    def test_each_file_names_its_run_and_its_time(self):
        self.write('m2-sync', 5)
        self.assertEqual(rocky.main(['verify', RUN, 'm2-sync', 'a']), 0)
        read, text = self.said()
        self.assertEqual((read['run'], text.splitlines()[1].split()[1]), (RUN, 'at'))
        self.assertEqual(rocky.main(['clock', RUN]), 0)
        self.assertRegex(self.said()[1], r'^LOAD [0-9.]+\nSTOLEN [0-9.]+\nCLOCK [0-9.]+\nRESULT OK clock\n$')

    def test_works_and_io(self):
        rocky.works(self.p, 'a')
        self.assertEqual(self.said()[0]['works'], 'done')
        rocky.io(self.p, 'a')
        self.assertEqual(self.said()[0]['io'], 'done')
        os.rename(self.p.mnt('a'), self.p.mnt('a') + '-gone')
        rocky.io(self.p, 'a')
        self.assertEqual(self.said()[0]['io'], 'ENOENT')
        with self.assertRaises(rocky.Stop):
            rocky.works(self.p, 'a')

    def test_arguments(self):
        for argv in ([], ['works', RUN], ['works', RUN, 'c'], ['begin', RUN, 'm2-other', 'a'], ['begin', RUN, '../m2-sync', 'a'],
                     ['works', 'old-pair-20270105-r1', 'a'], ['x', RUN], ['works', RUN + '0', 'a']):
            with self.subTest(argv=argv), self.assertRaises(SystemExit) as e, contextlib.redirect_stderr(io.StringIO()):
                rocky.main(argv)
            self.assertEqual(e.exception.code, 2)
        self.assertEqual(rocky.main(['verify', RUN, 'm2-sync', 'a']), 1)
        self.assertIn('RESULT STOP verify', self.said()[1])


class Guards(unittest.TestCase):
    """Where Rocky's side refuses to run."""

    def refused(self, host='pair', virt=0, there=()):
        with tempfile.TemporaryDirectory(prefix='hfs-restart-pair-') as root:
            for path in there:
                os.makedirs(root + path)
            out = io.StringIO()
            with contextlib.ExitStack() as stack:
                stack.enter_context(mock.patch.object(rocky, 'ROOT', root))
                stack.enter_context(mock.patch.object(rocky.os, 'uname', lambda: argparse.Namespace(nodename=host)))
                stack.enter_context(mock.patch.object(rocky.subprocess, 'run', lambda *_, **__: argparse.Namespace(returncode=virt)))
                stack.enter_context(contextlib.redirect_stderr(out))
                stack.enter_context(contextlib.redirect_stdout(io.StringIO()))
                try:
                    return rocky.main(['clock', RUN]), out.getvalue()
                except SystemExit as e:
                    return e.code, out.getvalue()

    def test_only_a_disposable_vm(self):
        self.assertEqual(self.refused(), (0, ''))
        for host in ('rocky-pair', 'pair-rocky', 'rockytest'):  # the pair's own Rocky has a name of its own
            self.assertEqual(self.refused(host=host)[0], 0, host)
        for why, kw in (('lab host', {'host': 'rocky'}), ('lab host', {'host': 'hfs-test0'}), ('lab host', {'host': 'hfs-test2.lan'}), ('lab host', {'host': 'rocky.lan.example'}), ('lab host', {'host': 'r2'}), ('lab host', {'host': 'r2.lan'}), ('lab host', {'host': 'f3.lan'}),
                        ('no VM', {'virt': 1}), ('node of a cluster', {'there': ('/etc/rancher',)}), ('node of a cluster', {'there': ('/usr/local/bin/k3s',)})):
            with self.subTest(why=why, kw=kw):
                status, said = self.refused(**kw)
                self.assertEqual((status, why in said), (2, True), said)


class FreeBSD(unittest.TestCase):
    """The script of the FreeBSD side in this machine's sh; its commands are played."""

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='hfs-restart-pair-'))
        self.addCleanup(shutil.rmtree, self.t)
        for d in ('bin', 'var/tmp', 'rescue'):
            (self.t / d).mkdir(parents=True)
        self.preamble = ''
        self.plays = {'uname': '[ "$1" = -s ] && echo FreeBSD || echo 15.1-RELEASE', 'id': 'echo 0', 'sysctl': 'echo generic', 'kldstat': 'exit 1', 'hostname': 'echo pair',
                      'ifconfig': 'printf "em1: flags\\n\\tinet 10.99.0.1 netmask 0xffffff00\\n"', 'sockstat': 'echo USER', 'jls': 'exit 1',
                      'zfs': 'case $1 in get) echo 9000000000 ;; *) exit 1 ;; esac', 'zpool': 'echo wait', 'date': 'case $2 in *N) echo 1000.500 ;; *) echo 1000 ;; esac',
                      **{c: ':' for c in ('daemon', 'jail', 'jexec', 'mount', 'umount', 'pgrep', 'ps', 'sha256', 'tcpdump')}}

    def script(self, *args, **plays):
        # Files that are run are written by a child of their own: a fork of another thread cannot hold them open.
        for name, text in {**self.plays, **plays}.items():
            subprocess.run(['sh', '-c', 'printf "%s\\n" "#!/bin/sh" "$2" >"$1" && chmod 755 "$1"', 'sh', str(self.t / 'bin' / name), text], check=True)
        subprocess.run(['cp', str(self.t / 'bin/zpool'), str(self.t / 'rescue/zpool')], check=True)
        text = self.preamble + FREEBSD.read_text().replace('\nP=\n', '\nP=%s\n' % self.t, 1)
        done = subprocess.run(['sh', '-s', '--', *args], input=text, env={'PATH': '%s/bin:/usr/bin:/bin' % self.t}, capture_output=True, text=True, check=False)
        self.said = done.stdout + done.stderr
        return done.returncode

    def test_facts(self):
        self.assertEqual(self.script('facts', RUN, 'tank'), 0, self.said)
        for what, plays in (('failmode', {'zpool': 'echo continue'}), ('is not here', {'ifconfig': ':'}), ('is taken', {'sockstat': 'printf "USER\\nroot\\n"'}),
                            ('jail hfsmc5pair exists', {'jls': '[ "$1" = -j ]'}), ('another jail', {'jls': '[ "$1" = -j ] && exit 1; echo 127.0.0.1,10.99.0.1'}),
                            ('6 GiB', {'zfs': '[ $1 = get ] && echo 5'})):
            with self.subTest(what=what):
                self.assertEqual(self.script('facts', RUN, 'tank', **plays), 1, self.said)
                self.assertRegex(self.said, 'BAD .*' + what)
        self.assertEqual(list((self.t / 'var/tmp').iterdir()), [], 'facts makes nothing')

    def test_refused(self):
        for args, plays, why in ((('facts', RUN, 'tank'), {'sysctl': 'echo none'}, 'never runs on a lab host'), (('facts', RUN, 'tank'), {'kldstat': ':'}, 'bhyve'),
                                 (('do', RUN, 'x', 'kill', 'a'), {'hostname': 'echo f3.lan.example'}, 'name of a lab host'), (('facts', RUN, 'tank'), {'hostname': 'echo f0'}, 'name of a lab host'),
                                 (('facts', RUN, 'tank'), {'id': 'echo 5'}, 'root'), (('facts', RUN, 'tank'), {'uname': 'echo Linux'}, 'FreeBSD VM'),
                                 (('facts', RUN, 'tank;x'), {}, 'name of the pool'), (('facts', '../x', 'tank'), {}, 'action and run'), (('other', RUN), {}, 'action'),
                                 (('begin', RUN), {}, "not this run's"), (('do', RUN, 'x', 'kill', 'a'), {}, "not this run's")):
            with self.subTest(why=why, args=args):
                self.assertEqual(self.script(*args, **plays), 2, self.said)
                self.assertIn(why, self.said)

    def test_refused_where_vms_run(self):
        (self.t / 'dev/vmm').mkdir(parents=True)
        self.assertEqual(self.script('clock', RUN), 0, self.said)
        (self.t / 'dev/vmm/guest').write_text('')
        self.assertEqual((self.script('clock', RUN), 'VMs run here' in self.said), (2, True), self.said)

    def made(self):
        d = self.t / 'var/tmp' / ('hfs-' + RUN)
        (d / 'evidence').mkdir(parents=True)
        (d / 'run').write_text(RUN)
        (d / 'dataset').write_text('tank/x')
        return d

    def test_parts_run_once_and_only_after_begin(self):
        d = self.made()
        self.assertEqual((self.script('do', RUN, 'x', 'kill', 'a'), 'begin did not end well' in self.said), (2, True), self.said)
        (d / 'evidence/begin.txt').write_text('RESULT OK begin\n')
        self.assertEqual(self.script('do', RUN, 'x', 'kill', 'a'), 1, self.said)
        self.assertIn('RESULT STOP x: the supervisor is not there', self.said)
        self.assertEqual((self.script('do', RUN, 'x', 'kill', 'a'), 'ran already' in self.said), (2, True), self.said)
        for args in (('../x', 'kill', 'a'), ('y', 'kill', 'c'), ('y', 'rm', 'a'), ('y', 'gap', 'a'), ('y', 'kill', 'a', '5'), ('y', 'end', 'a')):
            with self.subTest(args=args):
                self.assertEqual(self.script('do', RUN, *args), 2, self.said)

    def test_the_new_daemon_is_held_however_fast_it_is(self):
        """Not the killed one, which may still be listed, and only a child of this supervisor."""
        d = self.made()
        (d / 'evidence/begin.txt').write_text('RESULT OK begin\n')
        (d / 'log').mkdir()
        for name in ('state-a', 'supervise-a'):
            (d / 'log' / (name + '.log')).write_text('{"supervisor":"serving","x":1,"pid":4100002}\n' if name == 'state-a' else '')
        (d / 'supervise-a.pid').write_text('4100001\n')
        sent, looked = self.t / 'signals', self.t / 'looked'
        daemon = '7 0 /bin/homelabfs nfs-serve --config /lab-a/config.json --disposable-validation'
        # The third look finds the new one. The kill of sh is a builtin, so a function takes its place.
        pgrep = 'echo x >>%s; echo 4100002; [ $(wc -l <%s) -lt 3 ] || { echo 4100003; echo \'{"supervisor":"starting","x":1,"pid":4100003}\' >>%s; }' % (
            looked, looked, d / 'log/state-a.log')
        ps = ('case "$*" in *4100001) echo 4100001 1 7 0 /bin/homelabfs nfs-supervise --config /lab-a/config.json --disposable-validation ;; '
              '*4100002) echo 4100002 4100001 %s ;; *) echo 4100003 4100001 %s ;; esac' % (daemon, daemon))
        jls = 'case "$*" in "-j hfsmc5pair path") echo %s ;; *) echo 7 ;; esac' % (d / 'root')
        self.preamble = 'kill() { echo "$@" >>%s; }\n' % sent
        self.assertEqual(self.script('do', RUN, 'x', 'hold', 'a', pgrep=pgrep, ps=ps, jls=jls, sleep=':'), 0, self.said)
        self.assertEqual(sent.read_text().splitlines(), ['-KILL 4100002', '-STOP 4100003'])
        self.assertIn('READ new_pid 4100003', self.said)
        self.assertEqual((d / 'held-a').read_text().split()[-1], '4100003')

    def test_the_first_daemon_of_a_volume_gets_its_claim_once(self):
        """M1 begins without a supervisor: a real run stopped there, because only "up" made the claim."""
        d = self.made()
        (d / 'evidence/begin.txt').write_text('RESULT OK begin\n')
        (d / 'log').mkdir()
        (d / 'log/alone-a.log').write_text('')
        roles = self.t / 'roles'
        plays = {'daemon': 'echo 4100001 >"$3"; echo \'{"listen":1}\' >>%s' % (d / 'log/alone-a.log'), 'jexec': 'echo "$HOMELABFS_LAB_ROLE" >>%s' % roles,
                 'ps': 'echo 4100001 1 7 0 /bin/homelabfs nfs-serve --config /lab-a/config.json', 'jls': 'case "$*" in *path) echo %s ;; *) echo 7 ;; esac' % (d / 'root')}
        for label in ('x', 'y'):
            self.assertEqual(self.script('do', RUN, label, 'alone', 'a', **plays), 0, self.said)
        self.assertEqual(roles.read_text(), 'claim\n')

    def test_the_alarm_is_read_until_it_has_the_value(self):
        """The file follows the state. After the limit the reading is what it says, right or wrong."""
        for late, spent in ((3, '1'), (999, '0')):
            with self.subTest(late=late):
                shutil.rmtree(self.t / 'var/tmp', ignore_errors=True)
                d, clock = self.made(), self.t / ('clock-%d' % late)
                for folder in ('log', 'root/metrics', 'root/lab-a/csi'):
                    (d / folder).mkdir(parents=True)
                (d / 'evidence/begin.txt').write_text('RESULT OK begin\n')
                (d / 'root/lab-a/config.json').write_text('"volume_id": "abc-1"\n')
                (d / 'root/lab-a/csi/killed.json').write_text('{"verdict":"restarted"}\n')
                for name, text in (('log/state-a.log', ''), ('log/supervise-a.log', ''), ('supervise-a.pid', '4100001\n'), ('killed-a', '0 0\n')):
                    (d / name).write_text(text)
                series = 'homelabfs_supervisor_restart_spent{volume="abc-1"} %d'
                metrics = d / 'root/metrics/x-abc-1.prom'
                metrics.write_text(series % 0 + '\n')
                plays = {'date': 'echo x >>%s; n=$(wc -l <%s); [ $n -lt %d ] || echo \'%s\' >%s; echo $((1000 + n))' % (clock, clock, late, series % 1, metrics), 'sleep': ':',
                         'ps': 'echo 4100001 1 7 0 /bin/homelabfs nfs-supervise --config /lab-a/config.json', 'jls': 'case "$*" in *path) echo %s ;; *) echo 7 ;; esac' % (d / 'root')}
                self.assertEqual(self.script('do', RUN, 'x', 'look', 'a', **plays), 0, self.said)
                self.assertIn('READ spent %s\n' % spent, self.said)

    def test_only_a_rescue_of_this_run_is_ended(self):
        d = self.made()
        for line, status, sent in (('/bin/homelabfs nfs-serve --refuse-all --config /lab-a/config.json', 0, ['-TERM 4100001']), ('/bin/homelabfs nfs-serve --config /lab-a/config.json', 1, [])):
            with self.subTest(line=line):
                did = self.t / ('did-%d' % status)
                self.preamble = 'kill() { echo "$@" >>%s; }\n' % did
                plays = {'pgrep': 'echo 4100001', 'ps': 'test -e %s || echo 4100001 1 7 0 %s' % (did, line), 'jls': 'case "$*" in *path) echo %s ;; *) echo 7 ;; esac' % (d / 'root')}
                self.assertEqual(self.script('rescue-end', RUN, 'a', **plays), status, self.said)
                self.assertEqual(did.read_text().splitlines() if did.exists() else [], sent)

    def test_a_person_may_ask_again_and_nothing_is_overwritten(self):
        d = self.made()
        (d / 'evidence/begin.txt').write_text('RESULT OK begin\n')
        self.assertNotRegex(FREEBSD.read_text(), r'\bn=\$\(\(n \+ 1\)\) ', "FreeBSD's sh expands the next word before it assigns n")
        for _ in range(3):
            self.assertEqual(self.script('do', RUN, 'x-hup', 'hup', 'a'), 1, self.said)
            self.assertIn('RESULT STOP x-hup: the supervisor is not there', self.said)
        self.assertEqual(sorted(p.name for p in (d / 'evidence').iterdir()), ['begin.txt', 'x-hup-2.txt', 'x-hup-3.txt', 'x-hup.txt'])

    def test_no_end_without_a_begin(self):
        self.made()
        self.assertEqual((self.script('do', RUN, 'end', 'end', '-'), 'begin did not run' in self.said), (2, True), self.said)

    def test_the_end_touches_no_other_jail(self):
        d = self.made()
        (d / 'evidence/begin.txt').write_text('RESULT OK begin\n')
        did = self.t / 'did'
        plays = {c: 'echo %s "$@" >>%s' % (c, did) for c in ('jail', 'umount')}
        self.assertEqual(self.script('do', RUN, 'end', 'end', '-', jls='echo /other', **plays), 1, self.said)
        self.assertIn("the jail is not this run's", self.said)
        self.assertFalse(did.exists())

    def test_the_end_leaves_the_claim_store_to_a_supervisor(self):
        """Without it the stage could not be given back, and the supervisor would refuse its stop: seen on 2026-12-26."""
        d = self.made()
        (d / 'evidence/begin.txt').write_text('RESULT OK begin\n')
        (d / 'etcd-a.pid').write_text('4100005\n')
        sent = self.t / 'signals'
        self.preamble = 'kill() { echo "$@" >>%s; }\n' % sent
        plays = {'jls': 'case "$*" in *path) echo %s ;; *) echo 7 ;; esac' % (d / 'root'), 'pgrep': 'case "$*" in *homelabfs*) echo 4100001 ;; *) exit 1 ;; esac',
                 'ps': 'case "$*" in *-J*) echo 4100001 /bin/homelabfs nfs-supervise ;; *) [ -e %s ] || echo 4100005 1 7 0 /bin/hfs-lab x ;; esac' % sent}
        self.assertEqual(self.script('do', RUN, 'end', 'end', '-', **plays), 1, self.said)
        self.assertIn('LEFT 4100001 /bin/homelabfs nfs-supervise\nRESULT STOP end: something is left', self.said)
        self.assertFalse(sent.exists())
        self.assertEqual(self.script('do', RUN, 'end', 'end', '-', **{**plays, 'pgrep': 'exit 1'}), 0, self.said)
        self.assertEqual(sent.read_text(), '-TERM 4100005\n')

    def test_no_signal_to_a_process_that_is_not_ours(self):
        d = self.made()
        (d / 'evidence/begin.txt').write_text('RESULT OK begin\n')
        (d / 'log').mkdir()
        (d / 'supervise-a.pid').write_text('4100001\n')
        sent = self.t / 'signals'
        ours = '4100001 1 7 0 /bin/homelabfs nfs-supervise --config /lab-a/config.json --disposable-validation'
        jail = 'case "$*" in "-j hfsmc5pair path") echo %s ;; *) echo 7 ;; esac'
        cases = ((ours.replace(' 7 ', ' 8 '), 'supervisor is not there'), (ours.replace(' 0 /', ' 5 /'), 'supervisor is not there'),
                                         (ours.replace('lab-a', 'lab-b'), 'supervisor is not there'), (ours, 'daemon is not there'), (ours, 'supervisor is not there'))
        for i, (line, why) in enumerate(cases):
            (d / 'log/state-a.log').write_text('{"supervisor":"serving","x":1,"pid":4100002}\n')
            root = '/other' if i == 4 else d / 'root'  # the last one: another run's jail of the same name
            self.plays.update(jls=jail % root, ps='case "$*" in *4100001) echo "%s" ;; *) echo 4100002 1 7 0 /bin/homelabfs nfs-serve --config /lab-a/config.json ;; esac' % line)
            self.assertEqual(self.script('do', RUN, 'x%d' % i, 'kill', 'a', kill='echo "$@" >>%s' % sent), 1, self.said)
            self.assertIn(why, self.said)
        self.assertFalse(sent.exists())


class GapLasts(unittest.TestCase):
    """The gap() of the script itself, with a clock that only its sleep moves."""

    CLOCK = '''set -eu
T=$1
date() { case "$2" in +%s) echo $((T / 1000)) ;; +%s%3N) echo "$T" ;; *) printf '%d.%03d\\n' $((T / 1000)) $((T % 1000)) ;; esac; }
sleep() { T=$((T + 200)); }
stop_alone() { echo "READ gone $(fine)"; }
refuse() { echo "REFUSED $*"; exit 2; }
stop() { echo "STOP $*"; exit 1; }
interface() { echo lo; }
tcpdump() { :; }
start_alone() { :; }
until_true() { :; }
at_once() { :; }
DIR=$3 LABEL=g PORT=1 CLIENT=c CALL_S=1
'''

    def test_a_gap_is_never_shorter_than_asked_for(self):
        # Run restart-pair-20261226-r1: 29.8 s for 30, because the script counted whole seconds.
        text = FREEBSD.read_text()
        own = re.findall(r'^(?:match|now|fine|millis)\(\) .*$', text, re.M) + re.findall(r'^gap\(\) \{\n.*?^\}$', text, re.M | re.S)
        self.assertEqual(len(own), 5)
        with tempfile.TemporaryDirectory() as t:
            Path(t, 'evidence').mkdir()
            for begin in range(1798256113000, 1798256114000, 90):
                for gap in (5, 30, 300):
                    with self.subTest(begin=begin, gap=gap):
                        done = subprocess.run(['sh', '-c', '\n'.join([self.CLOCK, *own, 'gap "$2"']), 'sh', str(begin), str(gap), t],
                                              capture_output=True, text=True, timeout=60)
                        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
                        gone, started = (float(re.search(r'^READ %s (\S+)$' % w, done.stdout, re.M)[1]) for w in ('gone', 'started'))
                        self.assertGreaterEqual(round(started - gone, 3), gap)
                        self.assertLess(started - gone, gap + 0.5)


class Static(unittest.TestCase):
    def test_the_plan_names_only_what_the_scripts_know(self):
        sh = FREEBSD.read_text()
        for t in verdict.plan(verdict.STEPS):
            if t.who == 'freebsd':
                self.assertRegex(sh, r'(?m)^\t%s\) ' % re.escape(t.action))
                self.assertRegex(t.label, r'^[a-z][a-z0-9-]{0,30}$')
            elif t.who == 'rocky':
                want = rocky.ACTIONS[t.action][1:]
                self.assertTrue(len(want) == len(t.args) and all(map(re.fullmatch, want, map(str, t.args))) if t.args != ('a',) or want else True, t)
        labels = [t.label for t in verdict.plan(verdict.STEPS)]
        self.assertEqual(len(labels), len(set(labels)))

    def test_only_the_daemon_gets_sigkill(self):
        kills = re.findall(r'^.*\bkill -(\S+) "?(\S+?)"?$', FREEBSD.read_text(), re.M)
        self.assertEqual({who for sig, who in kills if sig in ('KILL', 'STOP', '9')}, {'$DAEMON'})
        for word in ('umount -f', 'umount -l', '--force', 'poweroff', 'reboot -f'):
            self.assertNotIn(word, ROCKY.read_text() + FREEBSD.read_text())

    def test_the_sheet_has_the_steps_and_the_limits(self):
        sheet = (REPO / 'docs/lab/Restart-pair.md').read_text()
        for step in verdict.STEPS:
            self.assertRegex(sheet, r'(?m)^\| %s \|' % verdict.title(step))
        for number in (verdict.CALL_S, verdict.UMOUNT_S, verdict.HELD_S, verdict.ENDED_S, verdict.ROUNDS):
            self.assertRegex(sheet, r'\b%d\b' % number)

    def test_parse_and_lint(self):
        subprocess.run(['sh', '-n', str(FREEBSD)], check=True)
        if not shutil.which('shellcheck'):
            self.skipTest('shellcheck is not installed: the lint of %s did not run' % FREEBSD.name)
        subprocess.run(['shellcheck', '-s', 'sh', str(FREEBSD)], check=True)

    def test_functions_are_short(self):
        lines = FREEBSD.read_text().splitlines()
        for i, line in enumerate(lines):
            if re.match(r'^[a-z_]+\(\) \{', line) and not line.endswith('}'):
                self.assertLess(lines.index('}', i) - i, 50, line)
        for path in (DRIVE, ROCKY, HERE / 'restart_pair_judge.py', Path(__file__)):
            starts = [i for i, line in enumerate(path.read_text().splitlines()) if re.match(r'\s*(def|class) |[A-Z]', line)]
            for a, b in zip(starts, starts[1:]):
                self.assertLess(b - a, 50, '%s line %d' % (path.name, a + 1))


if __name__ == '__main__':
    unittest.main()
