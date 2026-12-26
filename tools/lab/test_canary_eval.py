"""Tests of canary_eval.py (task uk5, CN6): a whole evidence directory, made with
the real workload on a local directory, then every file missing, cut or changed.
No NFS, no host. Nothing here relies on the order of a directory's list.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_eval.py' -v
"""
from pathlib import Path
import hashlib
import io
import json
import os
import random
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import canary_eval as ce  # noqa: E402

cc = ce.cc
RUN = 'canary-20261224-r1'
T0 = 1798070400  # 2026-12-24T00:00:00Z
ROUNDS = (4, 3)
STEP_AT = {'check': 0, 'prepare': 600, 'smoke-before': 1200, 'restart': 1500, 'smoke-after': 1600, 'watch': 1800,
           'F1': 7200, 'F2': 9000, 'F3': 10800, 'stop-workload': 12600, 'remount': 12660, 'final-check': 12720, 'cleanup': 12780}
STEP_TAKES = {'F1': 240, 'F2': 240, 'F3': 660, 'watch': 1}  # the journal's step: the failure and the check after it
FAILURE_TAKES = {'F1': 180, 'F2': 180, 'F3': 600}  # as f3 records it


def client_at():
    """When each program of the client runs, by the client's clock: the first lifetime in the
    watching, the second after F1, each check 10 s after its failure, the last check in its step."""
    at = {f: STEP_AT[f] + FAILURE_TAKES[f] + 10 for f in ce.PLANNED}
    return dict(at, **{'paced-01': STEP_AT['watch'] + 100, 'paced-02': STEP_AT['F1'] + 800, 'final': STEP_AT['final-check'] + 5})

GOOD_FACTS = {'F1': {'daemon_status': 137, 'daemons_ended': 1, 'ready_seconds': 4, 'writes_resumed_seconds': 30},
              'F2': {'link_down_seconds': 60, 'link_up': True, 'daemon_restarted': False, 'io_errors': 0, 'writes_resumed_seconds': 45},
              'F3': {'pin_clear': True, 'same_kernel': True, 'mounted': True}}


def iso(at):
    return time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(T0 + at))


def dump(value):
    return json.dumps(value, sort_keys=True) + '\n'


def smoke_line(workload, **more):
    return 'PROGRESS %s 1 x ok 0.1\nRESULT %s\n' % (workload, json.dumps(dict(more, workload=workload, ok=True), sort_keys=True))


def daemon_at(at):
    """F1 and F3 each end the daemon and start a new one: its PID and its start time, as ps prints it."""
    n = sum(at > STEP_AT[f] for f in ('F1', 'F3'))
    return {'daemon_pid': 4100 + n, 'daemon_started': 'Thu Dec 24 0%d:20:00 2026' % n}


def minutes(rss=lambda at: 100 << 20, serving=lambda at: True, daemon=daemon_at):
    begin, end, f3 = STEP_AT['watch'], STEP_AT['stop-workload'], STEP_AT['F3']
    rows = [{**daemon(at), 'at': iso(at), 'rss_bytes': rss(at), 'swap_bytes': 0, 'history_operations': 2000 + min(at, 12600) // 20,
             'dataset_used_bytes': 1 << 30, 'serving': serving(at), 'heartbeat': True, 'guard': True,
             'swap_total_bytes': 2 << 30, 'swap_out_pages': 0, 'free_bytes': 3 << 30, 'inactive_bytes': 1 << 30, 'laundry_bytes': 0, 'boot_at': T0 - 90000}
            for at in range(begin + 60, end + 1, 60) if not f3 < at < f3 + FAILURE_TAKES['F3']]  # the watcher pauses in F3
    return ''.join(dump(r) for r in rows) + dump({'end': iso(end), 'minutes': len(rows), 'run': RUN})


def journal(steps=ce.STEPS, rc=lambda step: 0):
    return ''.join('%s intent %s\n%s result %s rc=%d\n' % (iso(STEP_AT[s]), s, iso(STEP_AT[s] + STEP_TAKES.get(s, 30)), s, rc(s)) for s in steps)


def client(top, log, workload, *args, at=None):
    """Run the real workload; (exit status, its whole output). AT: the client's clock
    begins at T0 + AT and goes on 10 ms with every look at it; without, the real clock."""
    out, clock = io.StringIO(), [T0 + (at or 0)]

    def played():
        clock[0] += 0.01
        return clock[0]
    with mock.patch.object(cc.base, 'REQUIRE_MOUNT', None), mock.patch.object(cc.time, 'time', played if at is not None else time.time):
        code = cc.main([workload, '--dir', str(top / 'volume'), '--log', str(log), '--seed', RUN, '--interval', '0', *args], out)
    return code, out.getvalue()


def kernel_log(more=None, zone='+0000', end='END\n'):
    """The guest's kernel log as journalctl -k --utc -o short-iso writes it, with the driver's two marks."""
    if more is None:
        more = ((STEP_AT['F1'] + 30, 'nfs: server 172.31.254.1 not responding, still trying'), (STEP_AT['F1'] + 100, 'nfs: server 172.31.254.1 OK'))
    rows = sorted([(STEP_AT['watch'], '%s %s watch' % (ce.MARK, RUN)), (STEP_AT['stop-workload'] + 10, '%s %s stop-workload' % (ce.MARK, RUN))] + list(more))
    return ''.join('%s rocky %s: %s\n' % (iso(at).replace('Z', zone), 'unknown' if text.startswith(ce.MARK) else 'kernel', text) for at, text in rows) + end


PACE = 2400  # the plan's pace of this run: its seven rounds lie up to 6,000 s apart


def taken_line(ev, name, run=None):
    """The driver's line for a file that it takes now: state-before in `check`, the others in `cleanup`."""
    at = STEP_AT['check' if name == 'state-before.json' else 'cleanup'] + 10
    return '%s %s %s  %s\n' % (iso(at), run or RUN, hashlib.sha256((ev / name).read_bytes()).hexdigest(), name)


def build(top, played=True):
    """A whole good run below top: the volume, the log outside it, and evidence/.
    played=False: the workload runs by the real clock, at another time than the journal's."""
    at = client_at() if played else dict.fromkeys(client_at())
    ev, log = top / 'evidence', top / 'outside' / 'acks.log'
    for d in (top / 'volume', log.parent, ev / 'reviewed', ev / 'smoke', ev / 'workload', ev / 'watcher', ev / 'failures', ev / 'client'):
        d.mkdir(parents=True)
    artifact = b'#!/bin/sh\n# the reviewed tool\n'
    plan = dump({'run': RUN, 'binary_sha256': 'ab' * 32, 'min_rounds': sum(ROUNDS), 'watch_hours': 3, 'pace_seconds': PACE, 'artifacts': {'canary-window.sh': hashlib.sha256(artifact).hexdigest()}})
    state = dump({'vms': ['rocky'], 'datasets': ['zroot/a'], 'listeners': ['tcp 22'], 'pf_rules': ['block all']})
    basic = '5f' * 32
    files = {'plan.json': plan, 'plan.sha256': '%s  plan.json\n' % hashlib.sha256(plan.encode()).hexdigest(),
             'nfs-status.json': dump({'serving': True, 'binary_sha256': 'ab' * 32, 'logical_bytes': ce.LOGICAL}),
             'journal': journal(), 'driver.log': 'RESULT PASS canary %s\n' % RUN, 'state-before.json': state, 'state-after.json': state,
             'clocks.json': dump({'run': RUN, 'f3_seconds': 1, 'rocky_seconds': -2}),
             'smoke/use.json': dump({'run': RUN, 'before': 12, 'after': 700}), 'watcher/minutes.jsonl': minutes(),
             'client/kernel.log': kernel_log(),
             'metrics.prom': 'homelabfs_history_use{limit="operations",volume="v"} 2600\n', 'daemon.log': 'ready\n',
             'watchdog.log': iso(STEP_AT['F1'] + 5) + ' canary SIGUSR1 to nfs-serve PID 4242 (life-1, fail_for_good)\n'}
    for e in ce.smoke.entries():
        sha = {'basic': basic, 'verify-basic': basic, 'verify-mmap': ce.smoke.mmap_sha()}.get(e['name'])
        files['smoke/%s.out' % e['name']] = smoke_line(e['workload'], **({'sha256': sha} if sha else {}))
    files['workload/paced-01.out'] = client(top, log, 'paced', '--first', '--rounds', str(ROUNDS[0]), at=at['paced-01'])[1]
    for f in ce.PLANNED:
        if f == 'F2':  # the second lifetime runs between F1 and F2
            files['workload/paced-02.out'] = client(top, log, 'paced', '--resume', '--rounds', str(ROUNDS[1]), at=at['paced-02'])[1]
        files['failures/%s.json' % f] = dump({'run': RUN, 'failure': f, 'ok': True, 'began': iso(STEP_AT[f]),
                                              'ended': iso(STEP_AT[f] + FAILURE_TAKES[f]), 'facts': GOOD_FACTS[f]})
        files['failures/%s-check.out' % f] = client(top, log, 'check', at=at[f])[1]
    files['workload/check-final.out'] = client(top, log, 'check', at=at['final'])[1]
    for name, text in files.items():
        (ev / name).write_text(text)
    (ev / 'taken.list').write_text(''.join(taken_line(ev, name) for name in ce.taken_names()))
    (ev / 'reviewed' / 'canary-window.sh').write_bytes(artifact)
    shutil.copy(log, ev / 'workload' / 'acks.log')
    shutil.copy(str(log) + '.run', ev / 'workload' / 'acks.log.run')
    ce.write_sums(ev)
    return ev


class Whole(unittest.TestCase):
    """Every test gets its own copy of one good run."""

    @classmethod
    def setUpClass(cls):
        cls.made = Path(tempfile.mkdtemp(prefix='canary-eval-', dir='/var/tmp'))
        cls.addClassCleanup(shutil.rmtree, cls.made, True)
        build(cls.made)

    def setUp(self):
        self.top = Path(tempfile.mkdtemp(prefix='canary-eval-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.top, True)
        shutil.copytree(self.made, self.top, dirs_exist_ok=True)
        self.ev, self.log = self.top / 'evidence', self.top / 'outside' / 'acks.log'

    def run_eval(self, *args):
        out = io.StringIO()
        code = ce.main(['evaluate', str(self.ev), *args], out)
        return code, out.getvalue()

    def verdict(self):
        v = ce.evaluate(self.ev)
        code, text = self.run_eval()
        self.assertEqual((code, text.splitlines()[-1]), (ce.EXIT[v['verdict']], 'RESULT ' + v['verdict']))
        return v

    def reasons(self, v, kind):
        return [line for p in v['parts'].values() for line in p[kind]]

    def assertVerdict(self, want, part=None, why=None):
        v = self.verdict()
        self.assertEqual(v['verdict'], want, v)
        if part:
            self.assertEqual(v['parts'][part]['verdict'], want, v)
        if why:
            self.assertTrue(any(why in line for line in self.reasons(v, 'fail' if want == ce.FAIL else 'inconclusive')), v)
        return v

    def seal(self):
        """The run ends now: SHA256SUMS is written for the files as they are."""
        (self.ev / 'SHA256SUMS').unlink()
        ce.write_sums(self.ev)

    def put(self, name, text, seal=True):
        """The run made this file so: the driver's line in taken.list is of these bytes."""
        (self.ev / name).write_text(text)
        if name in ce.taken_names():
            lines = [x for x in (self.ev / 'taken.list').read_text().splitlines(keepends=True) if not x.endswith('  %s\n' % name)]
            (self.ev / 'taken.list').write_text(''.join(lines) + taken_line(self.ev, name))
        if seal:
            self.seal()

    def change(self, name, fn):
        """Change a JSON file or the RESULT of an output before the run ends."""
        text = (self.ev / name).read_text()
        if name.endswith('.out'):
            lines = text.splitlines()
            r = json.loads(lines[-1][len('RESULT '):])
            fn(r)
            text = '\n'.join(lines[:-1] + ['RESULT ' + json.dumps(r)]) + '\n'
        else:
            r = json.loads(text)
            fn(r)
            text = dump(r)
        self.put(name, text)

    def names(self):
        return [n for n in ce.Evidence(self.ev).names() if n != 'README.md']

    def recheck(self, name='workload/check-final.out'):
        """The real check of the volume against the log, into the evidence."""
        self.put(name, client(self.top, self.log, 'check')[1], seal=False)
        shutil.copy(self.log, self.ev / 'workload' / 'acks.log')
        self.seal()


class Good(Whole):
    def test_a_good_run_passes(self):
        v = self.assertVerdict(ce.PASS)
        self.assertEqual([p['verdict'] for p in v['parts'].values()], [ce.PASS] * len(ce.PARTS))
        self.assertEqual(self.run_eval()[0], 0)

    def test_the_same_twice_byte_for_byte(self):
        for args in ((), ('--json',)):
            self.assertEqual(self.run_eval(*args), self.run_eval(*args))
        (self.ev / 'journal').unlink()
        (self.ev / 'smoke' / 'ids.out').unlink()
        self.put('watcher/minutes.jsonl', 'x\n', seal=False)
        for args in ((), ('--json',)):
            self.assertEqual(self.run_eval(*args), self.run_eval(*args))

    def test_the_same_from_a_copy_made_in_another_order(self):
        """Nothing of the place, the times of the files or the order of the lists is in the output."""
        self.put('journal', journal(ce.STEPS[:5]), seal=False)  # some reasons to print, too
        (self.ev / 'failures' / 'F2.json').unlink()
        other = self.top / 'elsewhere' / 'copy'
        names = self.names()
        for name in sorted(names, reverse=True):
            (other / name).parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(self.ev / name, other / name)
        real = os.walk

        def backwards(top):
            for at, dirs, files in real(top):
                dirs.reverse()
                yield at, dirs, files[::-1]

        for args in (['evaluate'], ['evaluate', '--json']):
            a, b = io.StringIO(), io.StringIO()
            with mock.patch.object(ce.os, 'walk', backwards):
                first = ce.main(args[:1] + [str(other)] + args[1:], a)
            self.assertEqual((first, a.getvalue()), (ce.main(args[:1] + [str(self.ev)] + args[1:], b), b.getvalue()))
            self.assertNotIn(str(self.top), a.getvalue())

    def test_it_reads_only(self):
        before = {n: (os.stat(self.ev / n).st_mtime_ns, (self.ev / n).read_bytes()) for n in self.names()}
        with mock.patch.object(ce.os, 'open', side_effect=AssertionError('a write')), \
                mock.patch.object(ce.Path, 'write_text', side_effect=AssertionError('a write')):
            self.run_eval()
        self.assertEqual(before, {n: (os.stat(self.ev / n).st_mtime_ns, (self.ev / n).read_bytes()) for n in self.names()})

    def test_it_calls_no_host_and_no_program(self):
        text = (HERE / 'canary_eval.py').read_text()
        for word in ('subprocess', 'socket', 'urllib', 'os.system', 'ssh', 'time.time', 'datetime'):
            self.assertNotIn(word, text)

    def test_the_list_names_every_file_of_a_good_run(self):
        out = io.StringIO()
        self.assertEqual(ce.main(['files'], out), 0)
        listed = [line.split()[0] for line in out.getvalue().splitlines()]
        self.assertEqual(len(listed), len(set(listed)))

        def pattern(name):
            for a, b in (('reviewed/NAME', 'reviewed/canary-window.sh'), ('NAME', '*'), ('NN', '*'), ('Fn', '*')):
                name = name.replace(a, b)
            return name
        for name in self.names():
            self.assertTrue(any(Path(name).match(pattern(p)) and name.count('/') == p.count('/') for p in listed), name)
        for p in listed:
            if p not in ce.OPTIONAL:  # there only if the watcher wrote them
                self.assertTrue(any(Path(name).match(pattern(p)) for name in self.names()), p)
        self.assertEqual({line.split()[1] for line in out.getvalue().splitlines()}, {'CN4', 'CN5', 'CN6', 'CN7', 'CN8'})

    def test_a_report_may_be_added(self):
        (self.ev / 'README.md').write_text('# the report\n')
        self.assertVerdict(ce.PASS)


class Damage(Whole):
    def test_each_file_missing_is_inconclusive(self):
        for name in self.names():
            with self.subTest(name=name):
                data = (self.ev / name).read_bytes()
                (self.ev / name).unlink()
                self.assertVerdict(ce.INCONCLUSIVE)
                (self.ev / name).write_bytes(data)
        self.assertVerdict(ce.PASS)

    def test_each_file_cut_is_inconclusive(self):
        for name in self.names():
            data = (self.ev / name).read_bytes()
            for keep in sorted({0, 1, len(data) // 2, len(data) - 1}):
                with self.subTest(name=name, keep=keep):
                    (self.ev / name).write_bytes(data[:keep])
                    self.assertVerdict(ce.INCONCLUSIVE)
            (self.ev / name).write_bytes(data)

    def test_each_file_changed_is_inconclusive(self):
        rnd = random.Random(5)
        for name in self.names():
            data = (self.ev / name).read_bytes()
            for _ in range(12):
                at = rnd.randrange(len(data))
                with self.subTest(name=name, at=at):
                    (self.ev / name).write_bytes(data[:at] + bytes([data[at] ^ (1 << rnd.randrange(8))]) + data[at + 1:])
                    self.assertVerdict(ce.INCONCLUSIVE)
            (self.ev / name).write_bytes(data + b'\n')
            self.assertVerdict(ce.INCONCLUSIVE)
            (self.ev / name).write_bytes(data)

    def test_a_cut_file_never_passes_also_when_the_sums_were_written_after_it(self):
        """A file cut before the run ended: SHA256SUMS agrees with it, its own form must tell."""
        for name in self.names():
            if name in ('SHA256SUMS', 'driver.log', 'metrics.prom', 'daemon.log') or name.startswith('reviewed/'):
                continue  # kept, not judged; the reviewed copy is bound by the plan's hash
            data = (self.ev / name).read_bytes()
            for keep in sorted({0, len(data) // 2, len(data) - 1}):
                with self.subTest(name=name, keep=keep):
                    (self.ev / name).write_bytes(data[:keep])
                    self.seal()
                    self.assertNotEqual(self.verdict()['verdict'], ce.PASS)
            (self.ev / name).write_bytes(data)
        self.seal()
        self.assertVerdict(ce.PASS)

    def test_no_sums_is_inconclusive(self):
        (self.ev / 'SHA256SUMS').unlink()
        self.assertVerdict(ce.INCONCLUSIVE, 'files', 'SHA256SUMS is missing')
        for text in ('', 'x\n', '%s  journal\n%s  journal\n' % ('0' * 64, '0' * 64), '%s  ../journal\n' % ('0' * 64), '%s  SHA256SUMS\n' % ('0' * 64)):
            (self.ev / 'SHA256SUMS').write_text(text)
            self.assertVerdict(ce.INCONCLUSIVE, 'files')

    def test_a_file_that_the_sums_do_not_name(self):
        (self.ev / 'workload' / 'extra.out').write_text('x\n')
        self.assertVerdict(ce.INCONCLUSIVE, 'files', 'workload/extra.out is not in SHA256SUMS')

    def test_a_link_is_no_file(self):
        (self.ev / 'journal').unlink()
        (self.ev / 'journal').symlink_to(self.made / 'evidence' / 'journal')
        self.assertVerdict(ce.INCONCLUSIVE, 'files', 'journal is no plain file')
        (self.ev / 'journal').unlink()
        shutil.copy(self.made / 'evidence' / 'journal', self.ev / 'journal')
        (self.ev / 'more').symlink_to(self.made / 'evidence')
        self.assertVerdict(ce.INCONCLUSIVE, 'files', 'more is no plain file')

    def test_binaries_and_keys_do_not_belong_there(self):
        self.put('basic.bin', 'x\n')
        self.assertVerdict(ce.INCONCLUSIVE, 'files', 'basic.bin is a binary')
        (self.ev / 'basic.bin').unlink()
        self.put('daemon.log', '-----BEGIN OPENSSH %s-----\n' % 'PRIVATE KEY')
        self.assertVerdict(ce.INCONCLUSIVE, 'files', 'looks like a key')

    def test_an_empty_directory_and_none(self):
        for root in (self.top / 'empty', self.top / 'none'):
            if root.name == 'empty':
                root.mkdir()
            v = ce.evaluate(root)
            self.assertEqual([p['verdict'] for p in v['parts'].values()], [ce.INCONCLUSIVE] * len(ce.PARTS), v)


class Sums(Whole):
    def test_sums_are_written_once(self):
        out = io.StringIO()
        self.assertEqual(ce.main(['sums', str(self.ev)], out), 2)
        self.assertEqual(out.getvalue(), 'REFUSED SHA256SUMS is there already\n')
        old = (self.ev / 'SHA256SUMS').read_bytes()
        (self.ev / 'SHA256SUMS').unlink()
        out = io.StringIO()
        self.assertEqual(ce.main(['sums', str(self.ev)], out), 0)
        self.assertEqual((self.ev / 'SHA256SUMS').read_bytes(), old)
        self.assertEqual(out.getvalue(), 'SHA256SUMS names %d files\n' % len(old.splitlines()))

    def test_sums_leave_the_report_out_and_refuse_a_link(self):
        (self.ev / 'SHA256SUMS').unlink()
        (self.ev / 'README.md').write_text('x\n')
        (self.ev / 'link').symlink_to('journal')
        out = io.StringIO()
        self.assertEqual(ce.main(['sums', str(self.ev)], out), 2)
        self.assertFalse((self.ev / 'SHA256SUMS').exists())
        (self.ev / 'link').unlink()
        self.assertEqual(ce.main(['sums', str(self.ev)], out), 0)
        self.assertNotIn('README.md', (self.ev / 'SHA256SUMS').read_text())
        self.assertVerdict(ce.PASS)


class Lost(Whole):
    """What the workload's own check tells of the volume."""

    def lose(self, name):
        (self.top / 'volume' / name).unlink()

    def kept(self):
        return sorted(p.name for p in (self.top / 'volume').iterdir() if p.name.startswith('f-'))

    def test_a_lost_acknowledged_file_is_fail(self):
        self.lose(self.kept()[0])
        self.recheck()
        self.assertVerdict(ce.FAIL, 'workload', 'was acknowledged and is missing')
        self.assertEqual(self.run_eval()[0], 1)

    def test_a_lost_ledger_entry_is_fail(self):
        ledger = self.top / 'volume' / 'ledger'
        lines = ledger.read_bytes().splitlines(keepends=True)
        ledger.write_bytes(b''.join(lines[:2] + lines[3:]))
        self.recheck()
        self.assertVerdict(ce.FAIL, 'workload', 'removed or moved')

    def test_a_changed_file_is_fail(self):
        with open(self.top / 'volume' / self.kept()[-1], 'r+b') as f:
            f.write(b'\xff')
        self.recheck()
        self.assertVerdict(ce.FAIL, 'workload', 'is not what was written')

    def test_a_lost_entry_is_fail_whatever_else_is_missing(self):
        self.lose(self.kept()[0])
        self.recheck()
        for name in self.names():
            if name != 'workload/check-final.out':
                (self.ev / name).unlink()
        v = self.assertVerdict(ce.FAIL)
        self.assertEqual(v['parts']['files']['verdict'], ce.INCONCLUSIVE)

    def test_a_loss_seen_after_a_planned_failure_is_fail_also_if_the_last_check_passed(self):
        name = self.kept()[0]
        data = (self.top / 'volume' / name).read_bytes()
        self.lose(name)
        self.recheck('failures/F1-check.out')
        (self.top / 'volume' / name).write_bytes(data)
        self.recheck()
        self.assertVerdict(ce.FAIL, 'failures', 'failures/F1-check.out: %s was acknowledged' % name)

    def test_a_failed_lifetime_is_fail(self):
        self.change('workload/paced-01.out', lambda r: r.update(ok=False, verdict='fail', failures=['f-000001 is not what was written']))
        self.assertVerdict(ce.FAIL, 'workload', 'paced-01.out: f-000001 is not what was written')
        self.change('workload/paced-01.out', lambda r: r.update(failures=[], bad='f-000001'))
        self.assertVerdict(ce.FAIL, 'workload', 'f-000001 was read back with other bytes')

    def test_a_failed_check_in_the_log_is_fail(self):
        lines = (self.ev / 'workload' / 'acks.log').read_text().splitlines()
        lines.insert(-1, cc.seal('FAILED f-000002 was acknowledged and is missing from the volume').rstrip('\n'))
        self.put('workload/acks.log', '\n'.join(lines) + '\n')
        self.assertVerdict(ce.FAIL, 'workload', 'an earlier check failed')

    def test_damage_of_the_log_is_not_a_loss(self):
        """The check tells a damaged line of the log as its failure: here it is the evidence that is damaged."""
        lines = self.log.read_text().splitlines(keepends=True)
        self.log.write_text(''.join(lines[:5] + ['x' + lines[5][1:]] + lines[6:]))
        self.recheck()
        self.assertIn('"verdict": "fail"', (self.ev / 'workload' / 'check-final.out').read_text())
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'is damaged')

    def test_unknown_is_never_pass(self):
        for name, workload in [('workload/check-final.out', 'check'), ('workload/paced-02.out', 'paced'), ('failures/F3-check.out', 'check')]:
            good = (self.ev / name).read_text()
            for what, fn in (('unknown', lambda r: r.update(ok=False, verdict='unknown', unknown=['round 3 was cut off after ledger'])),
                             ('unknown without a reason', lambda r: r.update(ok=False, verdict='unknown', unknown=[])),
                             ('refused', lambda r: [r.pop('verdict'), r.update(ok=False, refused='no mount')]),
                             ('ok without a verdict', lambda r: r.pop('verdict')),
                             ('a pass that is not ok', lambda r: r.update(ok=False)),
                             ('not direct', lambda r: r.update(direct=False)),
                             ('direct not said', lambda r: r.pop('direct')),
                             ('another workload', lambda r: r.update(workload='basic'))):
                with self.subTest(name=name, what=what):
                    self.change(name, fn)
                    self.assertVerdict(ce.INCONCLUSIVE, name.split('/')[0])
                    self.put(name, good)
            self.put(name, good + good.splitlines()[-1] + '\n')
            self.assertVerdict(ce.INCONCLUSIVE, name.split('/')[0], 'not exactly one RESULT')
            self.put(name, good)
        self.assertVerdict(ce.PASS)

    def test_a_cut_round_is_inconclusive(self):
        lines = self.log.read_text().splitlines(keepends=True)
        end = max(i for i, line in enumerate(lines) if (cc.unseal(line.rstrip('\n')) or '').startswith('ACK %d file' % sum(ROUNDS)))
        self.log.write_text(''.join(lines[:end + 1]))
        self.recheck()
        v = self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'was cut off')
        self.assertTrue(any('does not end with the STOP' in line for line in v['parts']['workload']['inconclusive']), v)

    def test_the_last_check_must_be_of_this_log(self):
        self.change('workload/check-final.out', lambda r: r.update(rounds=r['rounds'] - 1, complete=r['complete'] - 1))
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'is not a check of this log')

    def test_too_few_rounds(self):
        self.change('plan.json', lambda p: p.update(min_rounds=sum(ROUNDS) + 1))
        self.put('plan.sha256', '%s  plan.json\n' % hashlib.sha256((self.ev / 'plan.json').read_bytes()).hexdigest())
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', '%d rounds were completed, the plan wants %d' % (sum(ROUNDS), sum(ROUNDS) + 1))
        for bad in (0, -1, 301, '7', None, True, 7.0):
            self.change('plan.json', lambda p: p.update(min_rounds=bad))
            self.put('plan.sha256', '%s  plan.json\n' % hashlib.sha256((self.ev / 'plan.json').read_bytes()).hexdigest())
            self.assertVerdict(ce.INCONCLUSIVE, 'plan', 'min_rounds')

    def test_the_log_of_another_run(self):
        self.change('plan.json', lambda p: p.update(run='canary-20261224-r2'))
        self.put('plan.sha256', '%s  plan.json\n' % hashlib.sha256((self.ev / 'plan.json').read_bytes()).hexdigest())
        self.assertVerdict(ce.INCONCLUSIVE, 'workload')
        self.put('workload/acks.log.run', '0' * 32 + '\n')
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'is not the identity of the log')

    def test_a_line_torn_between_two_rounds(self):
        """What the log lost there, a FAILED perhaps, no later check knows."""
        lines = (self.ev / 'workload' / 'acks.log').read_text().splitlines(keepends=True)
        start = max(i for i, line in enumerate(lines) if (cc.unseal(line.rstrip('\n')) or '').startswith('START '))
        self.put('workload/acks.log', ''.join(lines[:start] + ['FAILED f-0000\n'] + lines[start:]))
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'workload/acks.log: line %d was torn between two rounds' % (start + 1))

    def test_a_check_without_its_result(self):
        """The line that goes before each check and read-back, and nothing after it: what was seen?"""
        good = (self.ev / 'workload' / 'acks.log').read_text()
        lines = good.splitlines(keepends=True)
        texts = [cc.unseal(line.rstrip('\n')) or '' for line in lines]
        self.assertEqual([t.split()[0] for t in texts[-3:]], ['CHECK', 'CHECKED', 'STOP'])
        for i, t in enumerate(texts):
            if t.startswith(('CHECKED', 'READ ')):
                self.assertTrue(texts[i - 1].startswith('CHECK '), i)
                self.put('workload/acks.log', ''.join(lines[:i] + lines[i + 1:]))
                self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'workload/acks.log: line %d: a check (%s) began and its result is not in the log'
                                   % (i, texts[i - 1][6:]))
        self.put('workload/acks.log', ''.join(lines[:-1]) + cc.seal('CHECK full') + lines[-1])
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'began and its result is not in the log')
        self.put('workload/acks.log', ''.join(lines[:-1]) + cc.seal('CHECK full') + cc.seal('CHECKED unknown') + lines[-1])
        self.assertVerdict(ce.PASS)  # what that check did not know, the lifetime's RESULT and the last check say

    def test_skipped_rounds_are_counted(self):
        self.change('workload/paced-01.out', lambda r: r.update(skipped_rounds=1))
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'the outputs tell of 1 skipped rounds, the log of 0')
        for bad in (None, -1, '0', True, 0.0):
            self.change('workload/paced-01.out', lambda r: r.update(skipped_rounds=bad))
            self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'does not say how many rounds it skipped')
        self.change('workload/paced-01.out', lambda r: r.pop('skipped_rounds'))
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'does not say how many rounds it skipped')
        self.assertEqual((ce.SKIPPED_PART, ce.SKIPPED_ROW), (50, 3))

    def skip(self, after, count):
        """The log says that COUNT rounds were skipped after round AFTER, and the output of that lifetime too."""
        lines = (self.ev / 'workload' / 'acks.log').read_text().splitlines(keepends=True)
        at = next(i for i, line in enumerate(lines) if (cc.unseal(line.rstrip('\n')) or '').split()[:2] == ['END', str(after)])
        self.put('workload/acks.log', ''.join(lines[:at + 1] + [cc.seal('SKIP %d' % count)] + lines[at + 1:]), seal=False)
        self.change('workload/paced-01.out', lambda r: r.update(skipped_rounds=r['skipped_rounds'] + count))

    def slow(self, name, seconds):
        lines = (self.ev / 'workload' / name).read_text().splitlines(keepends=True)
        # in the place of the last operation: the RESULT tells how many lines there are (review uk5, E8)
        self.put('workload/' + name, ''.join(lines[:-2]) + 'PROGRESS paced 999 read-direct ok %.1f\n' % (seconds * 1000) + lines[-1])

    def test_the_wait_of_each_operation(self):
        """Review uk5, E6. The first lifetime ran before every failure: 60 s. The second ran from
        F1's check to F2: nothing of a failure lies in it either."""
        self.slow('paced-01.out', 60)
        self.assertVerdict(ce.PASS)
        self.slow('paced-01.out', 61)
        self.assertVerdict(ce.FAIL, 'workload', 'operation 999 (read-direct) took 61 s; the limit is 60 s and 0 s of a planned failure')
        self.setUp()
        self.change('workload/paced-02.out', lambda r: r.update(began=T0 + STEP_AT['F1'] + 100))  # 85 s of F1 lie in it
        self.slow('paced-02.out', 145)
        self.assertVerdict(ce.PASS)
        self.slow('paced-02.out', 146)
        self.assertVerdict(ce.FAIL, 'workload', 'took 146 s; the limit is 60 s and 85 s of a planned failure')
        self.setUp()
        text = (self.ev / 'workload' / 'paced-01.out').read_text()
        self.put('workload/paced-01.out', text.replace(' ok ', ' ok x', 1))
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'an operation without its time')

    def test_names_that_no_run_has(self):
        """Review uk5, E8: a file that nobody knows is never judged, so it is a gap."""
        for name in ('workload/check-final-1.out', 'notes.txt', 'smoke/other.out', 'failures/F4.json', 'workload/paced-1.out', 'watcher/x'):
            with self.subTest(name=name):
                self.put(name, 'x\n')
                self.assertVerdict(ce.INCONCLUSIVE, 'files', '%s is no file of a run' % name)
                (self.ev / name).unlink()
        for name in ce.OPTIONAL:
            self.put(name, '%s the end time 1 is over\n' % iso(3000))
        v = self.verdict()
        self.assertEqual(v['parts']['files']['inconclusive'], [])

    def test_every_file_is_tied_to_its_run(self):
        """Review uk5, E9: the smoke, the states, nfs-status.json, the daemon's log and the metrics name no
        run and no time. The driver's taken.list does it for them."""
        self.assertEqual(len(ce.taken_names()), 15)
        whole = (self.ev / 'taken.list').read_text()
        for name in ce.taken_names():
            with self.subTest(name=name):
                line = taken_line(self.ev, name)
                self.put('taken.list', whole.replace(line, ''))
                self.assertVerdict(ce.INCONCLUSIVE, 'journal', '%s is not in taken.list' % name)
                self.put('taken.list', whole.replace(line, taken_line(self.ev, name, 'canary-20250101-r9')))
                self.assertVerdict(ce.INCONCLUSIVE, 'journal', 'taken.list: %s was taken in run canary-20250101-r9' % name)
                self.put('taken.list', whole.replace(line, line.replace(iso(STEP_AT['check' if name == 'state-before.json' else 'cleanup'] + 10), iso(-3600))))
                self.assertVerdict(ce.INCONCLUSIVE, 'journal', 'taken.list: %s was not taken between' % name)
                self.put('taken.list', whole)
                text = (self.ev / name).read_text()
                (self.ev / name).write_text(text + '\n' if name.endswith(('.log', '.prom')) else text.replace('}', ' }', 1))
                self.seal()  # the same content to every part that reads it, but not the bytes that were taken
                self.assertVerdict(ce.INCONCLUSIVE, 'journal', '%s is not the file that the driver took' % name)
                (self.ev / name).write_text(text)
                self.seal()
        self.assertVerdict(ce.PASS)
        self.put('taken.list', whole.replace(taken_line(self.ev, 'state-before.json'), taken_line(self.ev, 'state-before.json').replace(
            iso(STEP_AT['check'] + 10), iso(STEP_AT['cleanup'] + 10))))  # the state "before" was read at the end
        self.assertVerdict(ce.INCONCLUSIVE, 'journal', 'state-before.json was not taken between check and check')
        for bad in (whole + whole.splitlines(keepends=True)[0], whole[:-1], whole.replace('  ', ' ', 1), ''):
            self.put('taken.list', bad)
            self.assertVerdict(ce.INCONCLUSIVE, 'journal')

    def test_no_verdict_has_a_status_of_its_own(self):
        """Review uk5, second look: Python's own status 1 reads as FAIL. Output that cannot be written and a
        missing module are status 5."""
        tool = str(Path(ce.__file__))
        for target in ('/dev/full',):
            with open(target, 'w') as full:
                p = subprocess.run([sys.executable, '-B', tool, 'evaluate', str(self.ev)], stdout=full, stderr=subprocess.PIPE, text=True)
            self.assertEqual((p.returncode, p.stderr), (5, 'NOT RUN the output could not be written: No space left on device; no verdict\n'))
        p = subprocess.Popen([sys.executable, '-B', tool, 'evaluate', str(self.ev), '--json'], stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        p.stdout.close()  # the reader is gone before the first byte
        self.assertEqual(p.wait(), 5, p.stderr.read())
        p.stderr.close()
        alone = self.top / 'alone'
        alone.mkdir()
        shutil.copy(tool, alone / 'canary_eval.py')
        p = subprocess.run([sys.executable, '-B', str(alone / 'canary_eval.py'), 'evaluate', str(self.ev)], capture_output=True, text=True)
        self.assertEqual((p.returncode, p.stdout, p.stderr), (5, '', 'NOT RUN ModuleNotFoundError: canary_eval.py lacks a module; no verdict\n'))
        p = subprocess.run([sys.executable, '-B', tool, 'evaluate', str(self.ev)], capture_output=True, text=True)
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1]), (0, 'RESULT PASS'))
        with mock.patch.object(ce.os, 'open', side_effect=PermissionError(13, 'Permission denied')):
            (self.ev / 'SHA256SUMS').unlink()
            out = io.StringIO()
            self.assertEqual((ce.main(['sums', str(self.ev)], out), out.getvalue()), (2, 'REFUSED SHA256SUMS cannot be written: Permission denied\n'))

    def test_only_result_pass_is_good_in_the_drivers_log(self):
        for last, want in (('RESULT PASS canary %s\n' % RUN, ce.PASS), ('RESULT FAIL final-check %s\n' % RUN, ce.INCONCLUSIVE), ('RESULT DONE\n', ce.INCONCLUSIVE),
                           ('RESULT PASS %s 13 steps\n' % RUN, ce.PASS), ('done\n', ce.INCONCLUSIVE)):
            self.put('driver.log', 'line\n' + last)
            self.assertVerdict(want)

    def test_the_drivers_log_is_of_this_run_alone(self):
        """Review vk5, W11: driver.log is in no list with its run. Its last line names the plan's run, and no
        line names another."""
        for text, why in (('RESULT PASS canary\n', 'its last line does not name it'), ('RESULT PASS canary-20250101-r9\n', 'canary-20250101-r9'),
                          ('%s: start\ncanary-20250101-r9: start\nRESULT PASS canary %s\n' % (RUN, RUN), 'canary-20250101-r9'),
                          ('RESULT PASS canary %s0\n' % RUN, RUN + '0')):
            with self.subTest(text=text):
                self.put('driver.log', text)
                self.assertVerdict(ce.INCONCLUSIVE, 'journal', 'driver.log is not of run %s alone: %s' % (RUN, why))

    def test_files_beside_the_reviewed_copies_and_files_taken_and_left_out(self):
        """Review vk5, W11."""
        (self.ev / 'reviewed' / 'notes.txt').write_text('x\n')
        self.seal()
        self.assertVerdict(ce.INCONCLUSIVE, 'plan', 'reviewed/notes.txt is no artifact of the plan')
        (self.ev / 'reviewed' / 'notes.txt').unlink()
        text = (self.ev / 'taken.list').read_text()
        self.put('taken.list', text + text.splitlines()[0].split('  ')[0] + '  smoke/basic-1.out\n')
        self.assertVerdict(ce.INCONCLUSIVE, 'journal', 'taken.list: smoke/basic-1.out was taken and is not in the evidence')

    def test_a_part_shows_twenty_reasons_of_a_kind(self):
        """Review vk5, W12: the same reason once with its number, twenty of a kind, and how many more."""
        self.put('watcher/minutes.jsonl', 'x\n' * 5000)
        v = self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'watcher/minutes.jsonl is no JSON: cut or changed (5000 times)')
        self.assertEqual(len(v['parts']['watcher']['inconclusive']), 2)
        self.put('watcher/minutes.jsonl', ''.join(dump({'at': iso(3000 + i), 'rss_bytes': 'x'}) for i in range(5000)))  # each line its own reason
        v = self.assertVerdict(ce.INCONCLUSIVE, 'watcher', ' more of this kind in this part are not shown')
        self.assertEqual(len(v['parts']['watcher']['inconclusive']), 21)
        self.assertRegex(v['parts']['watcher']['inconclusive'][-1], r'^\d{4} more of this kind')
        self.assertLess(len(self.run_eval()[1]), 8000)
        self.assertEqual(ce.shown(['a', 'b', 'a', 'a']), ['a (3 times)', 'b'])
        c = ce.Part()
        for i in range(30):
            c.fail('lost %d' % i)
            c.gap('gap')
        self.assertEqual((len(ce.shown(c.fails)), ce.shown(c.fails)[-1], ce.shown(c.gaps)), (21, '10 more of this kind in this part are not shown', ['gap (30 times)']))

    def test_a_crash_is_no_verdict(self):
        """Review uk5, E7: status 1 means FAIL. In a part it is a gap; outside every part status 4."""
        with mock.patch.object(ce, 'PARTS', (('state', mock.Mock(side_effect=RuntimeError('x'))),)):
            v = ce.evaluate(self.ev)
        self.assertEqual((v['verdict'], v['parts']['state']['inconclusive']), (ce.INCONCLUSIVE, ['the files of this part could not be judged: RuntimeError']))
        with mock.patch.object(ce, 'evaluate', side_effect=MemoryError()):
            self.assertEqual(self.run_eval(), (4, 'CRASHED MemoryError: no verdict\n'))

    def test_one_skipped_round_in_fifty_and_never_three_in_a_row(self):
        """Paul, 2026-12-25. The run of the tests has 7 rounds: one skipped is more than one in fifty."""
        self.skip(2, 1)
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', '1 rounds were skipped that no planned failure explains, and 7 run: more than one in 50')
        with mock.patch.object(ce, 'SKIPPED_PART', 7):
            self.assertVerdict(ce.PASS)
            self.setUp()
            self.skip(2, 3)
            self.assertVerdict(ce.INCONCLUSIVE, 'workload', '3 rounds in a row were skipped that no planned failure explains')

    def test_rounds_skipped_behind_a_planned_failure_are_explained(self):
        """A round that a failure held ends late: the rounds whose time passed meanwhile are not counted,
        as many as the failure's own seconds make at the plan's pace, and one more (review uk5, E10)."""
        self.round_took(170, STEP_AT['F1'] - 20)
        self.skip(2, 1)  # F1 took 190 s with the clocks' 5 s on both sides; the pace is 2,400 s: one
        self.assertVerdict(ce.PASS)
        self.setUp()
        self.round_took(170, STEP_AT['F1'] - 20)
        self.skip(2, 2)
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', '1 rounds were skipped that no planned failure explains')
        self.setUp()
        self.round_took(30, STEP_AT['F1'] - 40)
        self.skip(2, 1)
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', '1 rounds were skipped that no planned failure explains')
        ev = ce.Evidence(self.ev)
        held = (T0 + STEP_AT['F1'] + 10, T0 + STEP_AT['F1'] + 20)
        for n, want in ((4, []), (5, ['1 rounds were skipped that no planned failure explains, and 20 run: more than one in 50'])):
            c = ce.Part()
            ce.skipped(ev, c, {'skips': [(n, held)], 'rounds': [0] * 20}, None, 60)  # 190 s at 60 s: three, and one more
            self.assertEqual(c.gaps, want)

    def test_no_round_for_a_long_time(self):
        """Review uk5, E10: between two lifetimes nothing counts as skipped. The plan names the pace; three
        rounds' time without one, outside the planned failures, is too long."""
        self.assertVerdict(ce.PASS)
        self.change('plan.json', lambda r: r.update(pace_seconds=1900))
        (self.ev / 'plan.sha256').write_text('%s  plan.json\n' % hashlib.sha256((self.ev / 'plan.json').read_bytes()).hexdigest())
        self.seal()
        v = self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'no round began for 5')
        self.assertEqual(len(v['parts']['workload']['inconclusive']), 1, v['parts']['workload'])
        for bad in (0, 3601, None, '300', 300.0, True):
            self.change('plan.json', lambda r: r.update(pace_seconds=bad))
            (self.ev / 'plan.sha256').write_text('%s  plan.json\n' % hashlib.sha256((self.ev / 'plan.json').read_bytes()).hexdigest())
            self.seal()
            self.assertVerdict(ce.INCONCLUSIVE, 'plan', 'plan.json: pace_seconds, the time from one round to the next, is no number from 1 to 3600')

    def test_the_last_lifetime_saw_the_whole_log(self):
        self.change('workload/paced-02.out', lambda r: r.update(rounds=r['rounds'] - 1))
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'paced-02.out saw %d rounds at its end, the log has %d' % (sum(ROUNDS) - 1, sum(ROUNDS)))

    def test_lifetimes_and_outputs_one_to_one(self):
        (self.ev / 'workload' / 'paced-02.out').unlink()
        self.seal()
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'the log has 2 lifetimes')
        shutil.copy(self.ev / 'workload' / 'paced-01.out', self.ev / 'workload' / 'paced-03.out')
        self.seal()
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'the log has 2 lifetimes')

    def round_took(self, seconds, at):
        lines = (self.ev / 'workload' / 'acks.log').read_text().splitlines()
        for i, line in enumerate(lines):
            f = (cc.unseal(line) or '').split()
            if f[:2] == ['INTENT', '2']:
                lines[i] = cc.seal(' '.join(f[:4] + ['%.3f' % (T0 + at)])).rstrip('\n')
            elif f[:2] == ['END', '2']:
                lines[i] = cc.seal('END 2 %.3f' % (T0 + at + seconds)).rstrip('\n')
        self.put('workload/acks.log', '\n'.join(lines) + '\n')

    def test_a_round_that_waited(self):
        self.round_took(61, 3000)
        self.assertVerdict(ce.FAIL, 'workload', 'round 2 took 61 s outside a planned failure')
        self.round_took(60, 3000)
        self.assertVerdict(ce.PASS)
        self.round_took(170, STEP_AT['F1'] - 20)  # 15 s before the failure's time (5 s for the clocks), the rest in it
        self.assertVerdict(ce.PASS)
        self.round_took(260, STEP_AT['F1'] - 20)  # 15 s before it and 55 s after it
        self.assertVerdict(ce.FAIL, 'workload', 'round 2 took 70 s')


class Steps(Whole):
    def test_every_step_needs_its_result(self):
        for i, step in enumerate(ce.STEPS):
            with self.subTest(step=step):
                self.put('journal', journal(ce.STEPS[:i] + ce.STEPS[i + 1:]))
                v = self.verdict()
                # A planned failure that the journal does not have never began: it excuses nothing (review uk5, E12),
                # so the daemon that was away in it is a FAIL.
                self.assertIn(v['verdict'], (ce.INCONCLUSIVE, ce.FAIL) if step in ce.PLANNED else (ce.INCONCLUSIVE,), v)
                self.assertIn('journal: step %s is missing' % step, v['parts']['journal']['inconclusive'])
                self.put('journal', journal(rc=lambda s: 1 if s == step else 0))
                self.assertVerdict(ce.INCONCLUSIVE, 'journal', 'step %s ended with rc=1' % step)
                text = journal()
                self.put('journal', text.replace('%s result %s rc=0\n' % (iso(STEP_AT[step] + STEP_TAKES.get(step, 30)), step), ''))
                self.assertNotEqual(self.verdict()['verdict'], ce.PASS)

    def test_a_journal_out_of_order(self):
        lines = journal().splitlines(keepends=True)
        for what, text in (('steps swapped', ''.join(lines[:2] + lines[4:6] + lines[2:4] + lines[6:])),
                           ('twice', ''.join(lines + lines[:2])),
                           ('a result first', ''.join([lines[1], lines[0]] + lines[2:])),
                           ('an unknown line', ''.join(lines) + 'x\n'),
                           ('no time', ''.join(lines).replace(iso(600), '2026-13-45T00:00:00Z', 1)),
                           ('a step of no name', ''.join(lines) + '%s intent more\n%s result more rc=0\n' % (iso(13000), iso(13001)))):
            with self.subTest(what=what):
                self.put('journal', text)
                self.assertVerdict(ce.INCONCLUSIVE, 'journal')

    def test_the_state_after_is_the_state_before(self):
        self.change('state-after.json', lambda s: s['datasets'].append('zroot/hfs-canary'))
        self.assertVerdict(ce.INCONCLUSIVE, 'state', 'datasets after the cleanup are not as before the run')
        self.change('state-after.json', lambda s: s.pop('vms'))
        self.assertVerdict(ce.INCONCLUSIVE, 'state', 'has not exactly the lists')
        self.put('state-after.json', '[]\n')
        self.assertVerdict(ce.INCONCLUSIVE, 'state', 'no JSON object')

    def test_the_binary_and_the_plan(self):
        self.change('nfs-status.json', lambda s: s.update(binary_sha256='cd' * 32))
        self.assertVerdict(ce.FAIL, 'plan', 'the daemon ran binary')
        self.change('nfs-status.json', lambda s: s.update(binary_sha256='ab' * 32, serving=False))
        self.assertVerdict(ce.INCONCLUSIVE, 'plan', 'not serving')
        self.change('nfs-status.json', lambda s: s.update(serving=True, logical_bytes=1 << 30))
        self.assertVerdict(ce.INCONCLUSIVE, 'plan', 'not serving')

    def test_the_reviewed_copies_are_the_plan_s(self):
        self.put('reviewed/canary-window.sh', '#!/bin/sh\n# another\n')
        self.assertVerdict(ce.INCONCLUSIVE, 'plan', 'reviewed/canary-window.sh is not the artifact of the plan')
        self.put('plan.sha256', '%s  plan.json\n' % ('0' * 64))
        self.assertVerdict(ce.INCONCLUSIVE, 'plan', 'plan.sha256 is not the hash of plan.json')

    def test_the_smoke(self):
        good = (self.ev / 'smoke' / 'verify-basic.out').read_text()
        self.put('smoke/verify-basic.out', smoke_line('verify', sha256='0' * 64))
        self.assertVerdict(ce.FAIL, 'smoke', 'smoke verify-basic: read back')
        self.put('smoke/verify-basic.out', good)
        self.put('smoke/use.json', dump({'before': 0, 'after': 2001}))
        self.assertVerdict(ce.FAIL, 'smoke', '2001 operations used')
        for use in ({'before': 5}, {'before': 5, 'after': 4}, {'before': '0', 'after': 10}, {'before': True, 'after': 10}):
            self.put('smoke/use.json', dump(use))
            self.assertVerdict(ce.INCONCLUSIVE, 'smoke', 'not known')
        self.put('smoke/use.json', dump({'before': 0, 'after': 10}))
        self.put('smoke/locks.out', 'RESULT {"ok": false, "workload": "locks", "error": "EIO"}\n')
        self.assertVerdict(ce.FAIL, 'smoke', 'smoke locks: EIO')


class DeadMan(Whole):
    """watchdog.log: a dead-man without a reading guards nothing, so more than three such words in a row are no PASS (D103)."""

    SAYS = ('dead-man: ps has given no answer for 5 s: waiting for it up to 30 s; it signals and starts nothing without a reading, and asks again at every look',
            'dead-man: whether a daemon of life-1 lives is NOT KNOWN at this moment (ps gave no answer, or no PID is written down while port 2049 is in use; try 12): x; it asks again at every look',
            'dead-man: NO SIGUSR1 was sent: the daemon of life-1 is not proved at this moment (try 12); it asks again at every look')

    def says(self, *at, other=''):
        self.put('watchdog.log', ''.join('%s canary %s\n' % (iso(t), self.SAYS[i % 3]) + other for i, t in enumerate(at)))

    def test_the_words_are_those_of_the_tool(self):
        text = (HERE / 'nfs7-serve.sh').read_text()
        for word in ('it signals and starts nothing without a reading', 'is NOT KNOWN at this moment', 'dead-man: NO SIG$1 was sent'):
            self.assertIn(word, text)

    def test_a_few_in_a_row_and_one_more(self):
        self.says(5000, 5060, 5120)
        self.assertVerdict(ce.PASS)
        self.says(5000, 5060, 5120, 5180)
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'the dead-man had no reading 4 times in a row')
        self.says(5000, 5060, 5120, 5180, other=iso(5130) + ' canary dead-man: no heartbeat for 130 s\n')  # no reading either
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', '4 times in a row')

    def test_apart_from_each_other(self):
        self.says(5000, 5060, 5120, 5120 + 601, 5120 + 660)
        self.assertVerdict(ce.PASS)
        self.says(5000, 5600, 6200, 6800)  # twelve looks of a slow ps from one word to the next
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', '4 times in a row')
        self.says(5000, 5060, 5120, 4000)  # a clock set back is no pause
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', '4 times in a row')

    def test_an_empty_log_a_missing_and_a_cut_one(self):
        self.put('watchdog.log', '')
        self.assertVerdict(ce.PASS)
        self.put('watchdog.log', 'no time\n')
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'watchdog.log: a line without its time')
        self.put('watchdog.log', '2026')
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'watchdog.log is cut')
        (self.ev / 'watchdog.log').unlink()
        self.seal()
        self.assertVerdict(ce.INCONCLUSIVE, 'files', 'watchdog.log is missing')


class Watcher(Whole):
    def rows(self):
        return [json.loads(line) for line in (self.ev / 'watcher' / 'minutes.jsonl').read_text().splitlines()]

    def put_rows(self, rows, count=True):
        if count:
            rows[-1]['minutes'] = len(rows) - 1
        self.put('watcher/minutes.jsonl', ''.join(dump(r) for r in rows))

    def with_row(self, at, **values):
        rows = self.rows()
        row = next(r for r in rows if r.get('at') == iso(at))
        row.update(values)
        self.put_rows(rows)

    def test_the_limits(self):
        for values, why in (({'rss_bytes': 512 << 20}, 'memory'), ({'history_operations': 13108}, 'history'),
                            ({'dataset_used_bytes': (2560 << 20) + 1}, 'dataset'), ({'serving': False}, 'not serving'),
                            ({'heartbeat': False}, 'not serving, or no heartbeat')):
            with self.subTest(why=why):
                self.with_row(3000, **values)
                self.assertVerdict(ce.FAIL, 'watcher', 'watcher at %s: %s' % (iso(3000), why))
                self.put('watcher/minutes.jsonl', minutes())
        self.with_row(3000, rss_bytes=(512 << 20) - 1, history_operations=13107, dataset_used_bytes=2560 << 20)
        self.assertVerdict(ce.PASS)

    def test_no_daemon_in_a_planned_failure_only(self):
        away = dict(serving=False, heartbeat=False, rss_bytes=None, swap_bytes=None, history_operations=None)
        self.with_row(STEP_AT['F1'] + 60, **away)
        self.assertVerdict(ce.PASS)
        self.with_row(3000, **away)
        self.assertVerdict(ce.FAIL, 'watcher', 'not serving')  # no daemon, and no planned failure (was hidden by the nulls: E11)
        self.put('watcher/minutes.jsonl', minutes())
        self.with_row(STEP_AT['F1'] + 60, serving=False, heartbeat=False, rss_bytes=600 << 20)  # a limit holds there too
        self.assertVerdict(ce.FAIL, 'watcher', 'memory')

    def test_a_gap_of_more_than_three_minutes(self):
        rows = self.rows()
        at = next(i for i, r in enumerate(rows) if r.get('at') == iso(3000))
        self.put_rows(rows[:at] + rows[at + 2:])
        self.assertVerdict(ce.PASS)  # 180 s
        self.put_rows(rows[:at] + rows[at + 3:])
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'a gap of 240 s')
        self.put_rows(rows[3:])
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'a gap of 240 s')  # from the start of the watching
        self.put_rows(rows[:-4] + rows[-1:])
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'before the workload was stopped')

    def test_the_pause_in_f3_is_no_gap_and_no_longer_than_f3(self):
        rows = self.rows()
        at = next(i for i, r in enumerate(rows) if r.get('at') == iso(STEP_AT['F3'] + 600))
        self.put_rows(rows[:at] + rows[at + 3:])  # 180 s more after F3, 5 s of them the clocks'
        self.assertVerdict(ce.PASS)
        self.put_rows(rows[:at] + rows[at + 4:])
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'a gap of 235 s outside a planned failure')

    def test_cut_or_out_of_order(self):
        rows = self.rows()
        for what, bad, count in (('no end line', rows[:-1], False), ('a line less than the end says', rows[:5] + rows[6:], False),
                                 ('only the end', rows[-1:], True), ('time goes back', rows[:5] + [rows[4]] + rows[5:], True),
                                 ('a field less', [dict((k, v) for k, v in rows[0].items() if k != 'swap_bytes')] + rows[1:], True),
                                 ('a field more', [dict(rows[0], more=1)] + rows[1:], True),
                                 ('a number as text', [dict(rows[0], rss_bytes='1')] + rows[1:], True),
                                 ('a flag as number', [dict(rows[0], serving=1)] + rows[1:], True),
                                 ('a start time as a number', [dict(rows[0], daemon_started=5)] + rows[1:], True),
                                 ('the heartbeat not read', [dict(rows[0], heartbeat=None)] + rows[1:], True),
                                 ('no time', [dict(rows[0], at='soon')] + rows[1:], True)):
            with self.subTest(what=what):
                self.put_rows([dict(r) for r in bad], count)
                self.assertVerdict(ce.INCONCLUSIVE, 'watcher')

    def test_a_bad_line_does_not_hide_a_broken_limit_after_it(self):
        rows = self.rows()
        rows[0]['at'] = 'soon'
        rows[40]['rss_bytes'] = 600 << 20
        self.put_rows(rows)
        self.assertVerdict(ce.FAIL, 'watcher', 'memory')

    def test_the_hosts_swap_is_inconclusive_not_fail(self):
        """The operator, 2026-12-25: f3's swap fills with Rocky's VM up; the watcher ends the canary at 75%.
        That is the host, not HomelabFS: INCONCLUSIVE, unless something else failed."""
        gib = 1 << 30
        self.with_row(3000, swap_bytes=gib - 1)  # under 50% of 2 GiB: nothing
        v = self.assertVerdict(ce.PASS)
        self.assertIn('host swap: 0 bytes at %s, 0 at %s, 0 bytes an hour; the most %d of %d' % (iso(1860), iso(12600), gib - 1, 2 * gib), v['notes'])
        self.with_row(3000, swap_bytes=gib)  # 50%: said
        v = self.assertVerdict(ce.PASS)
        self.assertIn('host: swap at 50%% or more from %s: %d of %d bytes' % (iso(3000), gib, 2 * gib), v['notes'])
        self.with_row(3000, swap_bytes=gib + gib // 2 - 1)
        self.assertVerdict(ce.PASS)
        self.with_row(3000, swap_bytes=gib + gib // 2)  # 75%
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'host: swap at 75%% or more from %s' % iso(3000))
        self.with_row(3060, rss_bytes=600 << 20)  # something else failed
        self.assertVerdict(ce.FAIL, 'watcher', 'memory')

    def test_the_growth_of_swap_is_said(self):
        rows = self.rows()
        for i, r in enumerate(rows[:-1]):
            r['swap_bytes'] = i * 1000000
        self.put_rows(rows)
        v = self.assertVerdict(ce.PASS)
        self.assertTrue(any(n.startswith('host swap: 0 bytes at') and n.split(', ')[2] == '56983240 bytes an hour; the most 170000000 of 2147483648' for n in v['notes']), v['notes'])
        self.assertIn('NOTE host swap: ', self.run_eval()[1])

    def test_pages_going_out_with_little_free(self):
        low = dict(swap_out_pages=10, free_bytes=(1 << 30) - 1)
        for n, want in ((4, ce.PASS), (5, ce.INCONCLUSIVE)):  # five lines a minute apart
            self.put('watcher/minutes.jsonl', minutes(), seal=False)
            for i in range(n):
                self.with_row(3000 + 60 * i, **low)
            v = self.assertVerdict(want)
        self.assertIn('host: pages went out to swap from 240 s before %s on, with under 1073741824 bytes free' % iso(3240), v['parts']['watcher']['inconclusive'])
        for values in (dict(low, swap_out_pages=0), dict(low, free_bytes=1 << 30)):  # one minute without: not steady
            self.put('watcher/minutes.jsonl', minutes(), seal=False)
            for i in range(9):
                self.with_row(3000 + 60 * i, **(values if i == 4 else low))
            self.assertVerdict(ce.PASS)

    def test_what_the_daemon_said_and_its_last_numbers(self):
        """Smaller findings of the review of 3m5: a crash in daemon.log, or a bare word for the numbers, is no PASS."""
        for text in ('panic: runtime error: index out of range', 'fatal error: concurrent map writes', 'goroutine 1 [running]:', 'SIGQUIT: quit'):
            self.put('daemon.log', 'ready\n%s\nmore\n' % text)
            self.assertVerdict(ce.INCONCLUSIVE, None, 'daemon.log has a crash of the program: ' + text)
        self.put('daemon.log', 'ready\n{"msg":"no panic: all is well"}\n')
        self.assertVerdict(ce.PASS)
        for text in ('homelabfs_history_use', 'homelabfs_history_use{limit="bytes",volume="v"} 1', 'homelabfs_history_use{limit="operations",volume="v"} x'):
            self.put('metrics.prom', text + '\n')
            self.assertVerdict(ce.INCONCLUSIVE, None, 'metrics.prom has no homelabfs_history_use of the operations')

    def test_a_step_of_f3s_clock_is_a_gap_and_hides_no_failure_far_from_one(self):
        """D99 (review of 3m5, V1): boot_at moves with the clock. 5 s are allowed, as everywhere; a daemon that began anew
        two hours from every planned failure stays a FAIL though the clock was set by a minute."""
        def moved(by, daemon=daemon_at):
            rows = [json.loads(x) for x in minutes(daemon=daemon).splitlines()]
            for r in rows[60:-1]:
                r['boot_at'] += by
            self.put('watcher/minutes.jsonl', ''.join(dump(r) for r in rows))
        for by in (5, -5):
            moved(by)
            self.assertVerdict(ce.PASS)
        for by in (6, -6, 90):
            moved(by)
            self.assertVerdict(ce.INCONCLUSIVE, 'watcher', "f3's clock was set, or f3 began anew: it is %+d s from where it was at the first line" % by)
        at = (STEP_AT['F1'] + FAILURE_TAKES['F1'] + STEP_AT['F2']) // 2
        moved(60, lambda t: dict(daemon_at(t), daemon_pid=daemon_at(t)['daemon_pid'] + 100 * (t > at)))
        self.assertVerdict(ce.FAIL, 'watcher', 'a new daemon (PID 4201')

    def test_a_step_between_two_small_offsets_is_still_seen(self):
        rows = [json.loads(x) for x in minutes().splitlines()]
        for r in rows[40:80]:
            r['boot_at'] += 4
        for r in rows[80:-1]:
            r['boot_at'] -= 3
        self.put('watcher/minutes.jsonl', ''.join(dump(r) for r in rows))
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'it is -3 s from where it was at the first line')

    def test_lines_with_a_value_that_was_not_read_have_a_limit(self):
        """D40, as the operator set it on 2026-12-25 (review vk5, W15): null is "not read", and its line has no heartbeat.
        Such a line is excused at most once in fifty lines, all values together, and never twice in a row."""
        keys = ('boot_at', 'swap_bytes', 'swap_total_bytes', 'swap_out_pages', 'free_bytes', 'inactive_bytes', 'laundry_bytes', 'rss_bytes', 'serving',
                'history_operations', 'dataset_used_bytes', 'daemon_pid', 'daemon_started')
        for key in keys:
            with self.subTest(key=key):
                self.put('watcher/minutes.jsonl', minutes(), seal=False)
                for at in (3000, 4200, 6000):  # 3 of 171 lines, none beside another
                    self.with_row(at, heartbeat=False, **{key: None})
                self.assertVerdict(ce.PASS)
                self.with_row(3060, heartbeat=False, **{key: None})
                self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'watcher: 2 lines in a row with a value that was not read, at %s (%s); never 2' % (iso(3060), key))
        self.put('watcher/minutes.jsonl', minutes(), seal=False)
        for n, key in enumerate(keys[:4]):  # four lines, each with another value: counted together
            self.with_row(3000 + 600 * n, heartbeat=False, **{key: None})
        v = self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'watcher: a value was not read in 4 of 171 lines; at most one in 50, all values together')
        self.assertEqual(len(v['parts']['watcher']['inconclusive']), 1)
        self.put('watcher/minutes.jsonl', minutes(), seal=False)
        self.with_row(3000, heartbeat=False, swap_bytes=None)
        self.with_row(3060, heartbeat=False, rss_bytes=None)  # two in a row, of two values
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', '2 lines in a row with a value that was not read')
        self.put('watcher/minutes.jsonl', minutes(), seal=False)
        for at in range(STEP_AT['F1'] + 60, STEP_AT['F1'] + 240, 60):  # what the daemon says, while F1 holds it: not counted
            self.with_row(at, heartbeat=False, serving=False, rss_bytes=None, history_operations=None, daemon_pid=None, daemon_started=None)
        self.assertVerdict(ce.PASS)
        for at in range(STEP_AT['F1'] + 60, STEP_AT['F1'] + 240, 60):  # the host's own are counted there too
            self.with_row(at, swap_bytes=None)
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'lines in a row with a value that was not read')

    def test_the_last_line_of_a_run_that_the_watcher_ended(self):
        """Review vk5, W13: the look that ends the run writes a line with every value and no heartbeat. The
        reason in watcher/ended decides, not that line; a line that says "not serving" is a FAIL all the same."""
        at = STEP_AT['F1'] - 600
        rows = [r for r in self.rows()[:-1] if ce.seconds(r['at'], '') - T0 <= at]
        rows[-1].update(heartbeat=False)
        end = {'end': iso(at + 5), 'minutes': len(rows), 'run': RUN}
        for reason, verdict in (('host: swap 1717986919 of 2147483648 bytes in use, 75% or more', ce.INCONCLUSIVE), ('the end time 1 is over', ce.INCONCLUSIVE),
                                ('memory 629145600 bytes, the limit is 536870912', ce.FAIL)):
            with self.subTest(reason=reason):
                (self.ev / 'watcher/ended').write_text('%s %s\n' % (iso(at + 2), reason))
                self.put_rows(rows + [end], count=False)
                v = self.verdict()
                self.assertEqual([x for x in self.reasons(v, 'fail') if 'heartbeat' in x], [])
                self.assertEqual(v['parts']['watcher']['verdict'], verdict, v['parts']['watcher'])
        rows[-1].update(serving=False)
        self.put_rows(rows + [end], count=False)
        self.assertIn('watcher at %s: not serving, or no heartbeat, outside a planned failure' % iso(at), self.reasons(self.verdict(), 'fail'))
        rows[-1].update(serving=True)
        (self.ev / 'watcher/ended').write_text('%s the end time 1 is over\n' % iso(at - 3000))  # a time long before the last line (review vk5, X6)
        rows[-2].update(heartbeat=False)
        self.put_rows(rows + [end], count=False)
        self.assertEqual([x for x in self.reasons(self.verdict(), 'fail') if 'heartbeat' in x],
                         ['watcher at %s: not serving, or no heartbeat, outside a planned failure' % rows[-2]['at']])
        rows[-2].update(heartbeat=True)
        rows[-3].update(heartbeat=False)  # a line without a heartbeat before the end is not the end's
        self.put_rows(rows + [end], count=False)
        self.assertIn('watcher at %s: not serving, or no heartbeat, outside a planned failure' % rows[-3]['at'], self.reasons(self.verdict(), 'fail'))

    def test_the_daemons_that_begin_in_a_planned_failure(self):
        """Review vk5, W10: one in F1, none in F2, one in F3. More is a FAIL, fewer is not a PASS."""
        def daemons(of):
            rows = self.rows()
            for r in rows[:-1]:
                n = of(ce.seconds(r['at'], '') - T0)
                r.update(daemon_pid=4100 + n, daemon_started='Thu Dec 24 0%d:21:00 2026' % n)
            self.put_rows(rows)
        f1, f2, f3 = (STEP_AT[f] for f in ce.PLANNED)
        daemons(lambda t: (t > f1) + (t > f3))
        self.assertVerdict(ce.PASS)
        daemons(lambda t: (t > f1) + (t > f2 + 60) + (t > f3))
        self.assertVerdict(ce.FAIL, 'watcher', 'watcher: 1 new daemons in F2; the plan has 0')
        daemons(lambda t: (t > f1) + (t > f1 + 60) + (t > f3))
        self.assertVerdict(ce.FAIL, 'watcher', 'watcher: 2 new daemons in F1; the plan has 1')
        daemons(lambda t: int(t > f3))
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'watcher: no new daemon in F1; the plan has 1')
        daemons(lambda t: int(t > f1))
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'watcher: no new daemon in F3; the plan has 1')

    def test_the_watcher_ended_the_volume(self):
        (self.ev / 'watcher' / 'ended').write_text('%s host: swap 1700000000 of 2147483648 bytes in use, 75%% or more\n' % iso(3000))
        self.seal()
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'the watcher ended the volume: %s host: swap 1700000000' % iso(3000))
        for reason, want in (('memory 600000000 bytes, the limit is 536870912', ce.FAIL), ('dataset 3000000000 bytes, the limit is 2684354560', ce.FAIL),
                             ('history 14745 operations, 90% of 16384', ce.FAIL), ('the end time 1798158610 is over', ce.INCONCLUSIVE),
                             ('the clock was set back by 7 s: the dead-man would wait that much longer', ce.INCONCLUSIVE), ('', ce.INCONCLUSIVE)):
            (self.ev / 'watcher' / 'ended').write_text('%s %s\n' % (iso(3000), reason))
            self.seal()
            self.assertVerdict(want, 'watcher', 'the watcher ended the volume')

    def test_memory_that_rises_from_hour_to_hour(self):
        empty = self.top / 'empty'  # no record of F1: one series
        empty.mkdir()

        def told(rss, hours=24):
            c = ce.Part()
            ce.rising(ce.Evidence(empty), [(T0 + at, {'rss_bytes': rss(at), 'daemon_pid': 7, 'daemon_started': 'x'})
                                           for at in range(0, hours * 3600 + 1800, 60)], c)
            return c.gaps
        self.assertEqual(told(lambda at: 100 << 20), [])
        self.assertEqual(told(lambda at: (100 << 20) + at * 400), [])  # 1.4 MiB an hour: 30 MiB from hour 2 to hour 24
        self.assertEqual(len(told(lambda at: (100 << 20) + at * 450)), 1)
        self.assertIn('memory rises', told(lambda at: (100 << 20) + at * 450)[0])
        self.assertEqual(told(lambda at: (400 << 20) if at < 3600 else 100 << 20), [])  # the first hour is not counted
        self.assertEqual(told(lambda at: (100 << 20) if at < 24 * 3600 else 400 << 20), [])  # nor a last, short one
        self.assertEqual(told(lambda at: at * 100000, hours=2), [])  # too short to say
        self.assertEqual(told(lambda at: None if at > 7200 else 100 << 20), [])

    def test_memory_is_judged_for_each_daemon_and_always_said(self):
        """Review uk5, E5: F1 kills the daemon. The hours before it and after it are two series, and the output names both."""
        v = self.verdict()
        self.assertEqual(v['notes'], ['watched for 3 h 00 min; the plan wants 3 h',
                                      'host swap: 0 bytes at %s, 0 at %s, 0 bytes an hour; the most 0 of 2147483648' % (iso(1860), iso(12600)),
                                      'memory of daemon 1 (PID 4100): not judged, it needs four hours',
                                      'memory of daemon 2 (PID 4101): not judged, it needs four hours',
                                      'memory of daemon 3 (PID 4102): not judged, it needs four hours'])
        self.assertIn('NOTE watched for 3 h 00 min; the plan wants 3 h\n', self.run_eval()[1])
        ev = ce.Evidence(self.ev)
        rows = [(T0 + at, {'rss_bytes': (400 << 20) + (at if at < 7200 else at - 7200) * 4000, 'daemon_pid': 4100 + (at >= 7200), 'daemon_started': 'x'})
                for at in range(-20 * 3600, 6 * 3600, 60)]
        c = ce.Part()
        ce.rising(ev, rows, c)
        rises = [g for g in c.gaps if g.startswith('memory rises')]
        self.assertEqual((len(rises), c.fails), (1, []), c.gaps)
        self.assertIn('memory rises of daemon 1 (PID 4100)', rises[0])
        self.assertRegex(ev.notes[0], r'^memory of daemon 1 \(PID 4100\): \d+ bytes in hour 2, \d+ in hour 2\d, 14400000 bytes an hour$')
        self.assertRegex(ev.notes[1], r'^memory of daemon 2 \(PID 4101\): \d+ bytes in hour 2, \d+ in hour \d, 14400000 bytes an hour$')

    def test_a_record_that_is_missing_excuses_its_own_step_only(self):
        """Review uk5, E12: the daemon dies and the driver stops; or one record is lost."""
        away = STEP_AT['F2'] + 60
        (self.ev / 'failures' / 'F2.json').unlink()
        self.seal()
        self.assertVerdict(ce.INCONCLUSIVE)
        self.with_row(away, serving=False, heartbeat=False)  # inside the step of the lost record: not known
        v = self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'the time of a planned failure is not known')
        self.assertEqual(v['parts']['watcher']['fail'], [])
        self.with_row(3000, serving=False, heartbeat=False)  # far from it: a FAIL
        self.assertVerdict(ce.FAIL, 'watcher', 'watcher at %s: not serving' % iso(3000))
        self.setUp()
        (self.ev / 'failures' / 'F2.json').unlink()
        self.put('journal', journal(tuple(s for s in ce.STEPS if s != 'F2')))  # the step never began: nothing is excused
        self.with_row(away, serving=False, heartbeat=False)
        self.assertVerdict(ce.FAIL, 'watcher', 'watcher at %s: not serving' % iso(away))
        self.setUp()
        (self.ev / 'failures' / 'F2.json').unlink()
        self.put('journal', journal()[:-5])  # a journal that cannot be read: nothing is known
        self.with_row(3000, serving=False, heartbeat=False)
        v = self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'the time of a planned failure is not known')
        self.assertEqual(v['parts']['watcher']['fail'], [])

    def test_a_new_daemon_outside_a_planned_failure(self):
        """Review uk5, E14: the watcher writes the daemon's PID and start time into each line. One that
        died by itself and came back is seen, and is a FAIL; over F1 and F3 it is expected."""
        self.assertVerdict(ce.PASS)
        for change in ({'daemon_pid': 4999}, {'daemon_started': 'Thu Dec 24 00:55:00 2026'}):
            rows = self.rows()
            for r in rows[:-1]:
                if 3000 <= ce.seconds(r['at'], '') - T0 < STEP_AT['F1']:
                    r.update(change)
            self.put_rows(rows)
            self.assertVerdict(ce.FAIL, 'watcher', 'watcher at %s: a new daemon (PID' % iso(3000))
        rows = self.rows()
        for r in rows[:-1]:
            r.update(daemon_pid=4100, daemon_started='Thu Dec 24 00:20:00 2026')  # the same over F1 and F3: the failures were not made
        self.put_rows(rows)
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'watcher: no new daemon in F1; the plan has 1')

    def test_each_value_of_a_line_is_judged_by_itself(self):
        """Review uk5, E11: a value that was not read, or a field of another version, hides no other."""
        for more in ({'history_operations': None, 'serving': None}, {'host_swap_bytes': 0}, {'heartbeat': None}, {'serving': 'yes'}):
            self.put('watcher/minutes.jsonl', minutes(), seal=False)
            self.with_row(3000, rss_bytes=600 << 20, **more)
            self.assertVerdict(ce.FAIL, 'watcher', 'watcher at %s: memory 629145600 bytes' % iso(3000))
        self.put('watcher/minutes.jsonl', minutes(), seal=False)
        self.with_row(STEP_AT['F2'] + 60, dataset_used_bytes=3 << 30, history_operations=None)  # also in a planned failure
        self.assertVerdict(ce.FAIL, 'watcher', 'dataset')
        self.put('watcher/minutes.jsonl', minutes(), seal=False)
        self.with_row(3000, more=1)
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'watcher/minutes.jsonl has the field more (first in line 20)')
        self.put('watcher/minutes.jsonl', minutes(), seal=False)
        rows = self.rows()
        for r in rows[30:-1]:
            del r['laundry_bytes']
        self.put_rows(rows)
        v = self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'watcher/minutes.jsonl lacks the field laundry_bytes (first in line 31)')
        self.assertEqual(len(v['parts']['watcher']['inconclusive']), 1)

    def test_the_hours_of_the_plan(self):
        self.change('plan.json', lambda r: r.update(watch_hours=4))
        (self.ev / 'plan.sha256').write_text('%s  plan.json\n' % hashlib.sha256((self.ev / 'plan.json').read_bytes()).hexdigest())
        self.seal()
        self.assertVerdict(ce.INCONCLUSIVE, 'journal', 'the run was watched for 10830 s, the plan wants 4 h')
        for bad in (0, 49, None, '3', 3.0, True):
            self.change('plan.json', lambda r: r.update(watch_hours=bad))
            (self.ev / 'plan.sha256').write_text('%s  plan.json\n' % hashlib.sha256((self.ev / 'plan.json').read_bytes()).hexdigest())
            self.seal()
            self.assertVerdict(ce.INCONCLUSIVE, 'plan', 'watch_hours is no number from 1 to 48')

    def test_without_the_journal_s_times(self):
        for step in ('watch', 'stop-workload'):
            self.put('journal', journal([s for s in ce.STEPS if s != step]))
            self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'the journal does not say when %s began and ended' % step)


class Failures(Whole):
    def test_each_fact_missing_or_bad(self):
        bad = {'daemon_status': 0, 'daemons_ended': 2, 'ready_seconds': 101, 'writes_resumed_seconds': 121, 'link_down_seconds': 91,
               'link_up': False, 'daemon_restarted': True, 'io_errors': 1, 'pin_clear': False, 'same_kernel': False, 'mounted': False}
        for f in ce.PLANNED:
            good = (self.ev / 'failures' / ('%s.json' % f)).read_text()
            self.assertEqual(sorted(GOOD_FACTS[f]), sorted(ce.FACTS[f]))
            for key in sorted(ce.FACTS[f]):
                with self.subTest(failure=f, key=key):
                    self.change('failures/%s.json' % f, lambda r: r['facts'].update({key: bad[key]}))
                    self.assertVerdict(ce.FAIL, 'failures', '%s: %s is' % (f, key))
                    for unknown in (None, 'yes', 1.5, -1):
                        self.change('failures/%s.json' % f, lambda r: r['facts'].update({key: unknown}))
                        self.assertVerdict(ce.INCONCLUSIVE, 'failures', '%s: %s was not recorded' % (f, key))
                    self.change('failures/%s.json' % f, lambda r: r['facts'].pop(key))
                    self.assertVerdict(ce.INCONCLUSIVE, 'failures', '%s: %s was not recorded' % (f, key))
                    self.put('failures/%s.json' % f, good)
        self.assertVerdict(ce.PASS)

    def test_a_flag_is_no_number(self):
        self.change('failures/F1.json', lambda r: r['facts'].update(daemons_ended=True))
        self.assertVerdict(ce.INCONCLUSIVE, 'failures', 'F1: daemons_ended was not recorded')
        self.change('failures/F2.json', lambda r: r['facts'].update(io_errors=False, link_up=1))
        v = self.assertVerdict(ce.INCONCLUSIVE, 'failures', 'F2: io_errors was not recorded')
        self.assertIn('F2: link_up was not recorded', v['parts']['failures']['inconclusive'])

    def test_not_survived(self):
        self.change('failures/F2.json', lambda r: r.update(ok=False))
        self.assertVerdict(ce.FAIL, 'failures', 'F2 was not survived')

    def test_the_form(self):
        for what, fn in (('another name', lambda r: r.update(failure='F2')), ('ok as text', lambda r: r.update(ok='true')),
                         ('no facts', lambda r: r.pop('facts')), ('ends before it began', lambda r: r.update(ended=iso(0))),
                         ('no time', lambda r: r.update(began=1))):
            with self.subTest(what=what):
                good = (self.ev / 'failures' / 'F1.json').read_text()
                self.change('failures/F1.json', fn)
                self.assertVerdict(ce.INCONCLUSIVE, 'failures')
                self.put('failures/F1.json', good)

    def test_fifteen_minutes_between_two(self):
        """Counted from f3's records, and in the journal from one step's end to the next one's start."""
        for pause, said in ((899, True), (900, False)):
            began = STEP_AT['F1'] + FAILURE_TAKES['F1'] + pause
            with mock.patch.dict(STEP_AT, F2=began):
                self.put('journal', journal(), seal=False)
            self.change('failures/F2.json', lambda r: r.update(began=iso(began), ended=iso(began + 180)))
            v = self.verdict()
            self.assertEqual(any('F2 began 899 s after the failure before it' in line for line in v['parts']['failures']['inconclusive']), said, v)
        self.assertIn('journal: F2 began 840 s after F1 ended; 900 s of good watching are needed', v['parts']['journal']['inconclusive'])

    def test_a_record_outside_its_step_of_the_journal(self):
        """Review uk5, E2: began and ended of another day, or beside the step."""
        for f in ce.PLANNED:
            for began, ended in ((-ce.CLOCK - 1, FAILURE_TAKES[f]), (0, STEP_TAKES[f] + ce.CLOCK + 1), (-86400, -86400 + 60), (10, 5)):
                with self.subTest(f=f, began=began):
                    self.setUp()
                    self.change('failures/%s.json' % f, lambda r: r.update(began=iso(STEP_AT[f] + began), ended=iso(STEP_AT[f] + ended)))
                    self.assertVerdict(ce.INCONCLUSIVE, 'failures', 'is not inside the journal\'s step %s' % f)
            self.setUp()
            self.change('failures/%s.json' % f, lambda r: r.update(began=iso(STEP_AT[f] - ce.CLOCK), ended=iso(STEP_AT[f] + STEP_TAKES[f] + ce.CLOCK)))
            self.assertNotIn('is not inside', str(self.verdict()))

    def test_the_excuse_has_a_limit(self):
        """Review uk5, E4: 5 min for F1 and F2, 30 min for F3, from f3's own record."""
        self.assertEqual(ce.EXCUSE, {'F1': 300, 'F2': 300, 'F3': 1800})
        with mock.patch.dict(STEP_TAKES, F1=400):
            self.put('journal', journal(), seal=False)
        self.put('client/kernel.log', kernel_log([(STEP_AT['F1'] + 300 + ce.CLOCK, 'nfs: server not responding')]), seal=False)
        self.change('failures/F1.json', lambda r: r.update(ended=iso(STEP_AT['F1'] + 300)))
        self.assertNotIn('excuses', str(self.verdict()))
        self.change('failures/F1.json', lambda r: r.update(ended=iso(STEP_AT['F1'] + 301)))
        self.assertVerdict(ce.INCONCLUSIVE, 'failures', 'F1 took 301 s; a planned failure excuses 300 s')
        self.put('client/kernel.log', kernel_log([(STEP_AT['F1'] + 300 + ce.CLOCK + 1, 'nfs: server not responding')]))
        self.assertVerdict(ce.FAIL, 'client', 'outside a planned failure')

    def test_a_record_names_its_run(self):
        for f in ce.PLANNED:
            self.setUp()
            self.change('failures/%s.json' % f, lambda r: r.update(run='canary-20250101-r1'))
            self.assertVerdict(ce.INCONCLUSIVE, 'failures', 'failures/%s.json is of run "canary-20250101-r1"' % f)
            self.change('failures/%s.json' % f, lambda r: r.pop('run'))
            self.assertVerdict(ce.INCONCLUSIVE, 'failures', 'failures/%s.json is of run null' % f)

    def test_the_check_after_a_failure_is_made_after_it(self):
        """Review uk5, E2: inside the step, after f3's end of the failure, and it saw the rounds the log had then."""
        for f in ce.PLANNED:
            name = 'failures/%s-check.out' % f
            for began, ended in ((STEP_AT[f] + FAILURE_TAKES[f] - ce.CLOCK - 1, STEP_AT[f] + FAILURE_TAKES[f]),
                                 (STEP_AT[f] + STEP_TAKES[f], STEP_AT[f] + STEP_TAKES[f] + ce.CLOCK + 1)):
                self.setUp()
                self.change(name, lambda r: r.update(began=T0 + began, ended=T0 + ended))
                self.assertVerdict(ce.INCONCLUSIVE, 'failures', '%s was made at another time than its step' % name)
            self.setUp()
            self.change(name, lambda r: r.update(rounds=r['rounds'] - 1))
            self.assertVerdict(ce.INCONCLUSIVE, 'failures', '%s saw %d rounds; the log had' % (name, (4 if f == 'F1' else 7) - 1))
            for key in ('began', 'ended'):
                self.setUp()
                self.change(name, lambda r: r.pop(key))
                self.assertVerdict(ce.INCONCLUSIVE, 'failures', 'does not say when it began and ended')


class Client(Whole):
    def test_not_responding_outside_a_planned_failure(self):
        self.put('client/kernel.log', kernel_log([(3000, 'nfs: server 192.0.2.1 not responding, still trying')]))
        self.assertVerdict(ce.FAIL, 'client', 'did not respond at %s' % iso(3000))
        for step in ce.PLANNED:  # f3's record of the failure, and the 5 s that the clocks may differ
            for zone in ('+0000', '+00:00', 'Z', '.123456+00:00'):
                self.put('client/kernel.log', kernel_log([(STEP_AT[step] + FAILURE_TAKES[step] + ce.CLOCK, 'nfs: server not responding, timed out')], zone))
                self.assertVerdict(ce.PASS)
            self.put('client/kernel.log', kernel_log([(STEP_AT[step] + FAILURE_TAKES[step] + ce.CLOCK + 1, 'nfs: server not responding, timed out')]))
            self.assertVerdict(ce.FAIL, 'client')
            self.put('client/kernel.log', kernel_log([(STEP_AT[step] - ce.CLOCK - 1, 'nfs: server not responding, timed out')]))
            self.assertVerdict(ce.FAIL, 'client')

    def test_the_two_marks(self):
        """Review uk5, E1: a log with only its END says nothing of what the client saw."""
        mark = '%s %s' % (ce.MARK, RUN)
        for text in ('END\n', kernel_log().replace(mark + ' watch', 'x'), kernel_log().replace(mark + ' stop-workload', 'x'),
                     kernel_log([(1801, mark + ' watch')]), kernel_log().replace(RUN, 'canary-20250101-r1'),
                     kernel_log().replace(iso(1800)[:-1], iso(1700)[:-1]), kernel_log().replace(iso(12610)[:-1], iso(12700)[:-1]),
                     kernel_log(zone='+0100'), kernel_log(zone=''), kernel_log(zone='+0000').replace('2026-12-24T', '2026-12-24 ')):
            self.put('client/kernel.log', text)
            self.assertVerdict(ce.INCONCLUSIVE, 'client', 'is not there once, at the time of that step')

    def test_without_a_time_or_an_end(self):
        self.put('client/kernel.log', kernel_log().replace('END\n', 'nfs: server not responding\nEND\n'))
        self.assertVerdict(ce.INCONCLUSIVE, 'client', 'without its time')
        self.put('client/kernel.log', kernel_log([(3000, 'nfs: server not responding')], '+0200'))
        self.assertVerdict(ce.INCONCLUSIVE, 'client', 'without its time in UTC')
        self.put('client/kernel.log', kernel_log(end=''))
        self.assertVerdict(ce.INCONCLUSIVE, 'client', 'does not end with END')
        self.put('client/kernel.log', kernel_log(()))
        self.assertVerdict(ce.PASS)

    def test_a_failure_without_its_result_excuses_nothing_after_its_start(self):
        """Review uk5, E3 and E4: the excuse is f3's record inside the journal's step. Without the
        step's end the record cannot be placed, and what only it would excuse is not known: no PASS, and no FAIL either."""
        text = journal().replace('%s result F1 rc=0\n' % iso(STEP_AT['F1'] + STEP_TAKES['F1']), '')
        self.assertNotEqual(text, journal())
        self.put('journal', text)
        v = self.assertVerdict(ce.INCONCLUSIVE, 'client', 'did not respond at %s, outside a planned failure; the time of a planned failure is not known' % iso(7230))
        self.assertEqual(v['parts']['journal']['verdict'], ce.INCONCLUSIVE)


if __name__ == '__main__':
    unittest.main()
