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
STEP_TAKES = {'F1': 180, 'F2': 180, 'F3': 600, 'watch': 1}
GOOD_FACTS = {'F1': {'daemon_status': 137, 'daemons_ended': 1, 'ready_seconds': 4, 'writes_resumed_seconds': 30},
              'F2': {'link_down_seconds': 60, 'link_up': True, 'daemon_restarted': False, 'io_errors': 0, 'writes_resumed_seconds': 45},
              'F3': {'pin_clear': True, 'same_kernel': True, 'mounted': True}}


def iso(at):
    return time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(T0 + at))


def dump(value):
    return json.dumps(value, sort_keys=True) + '\n'


def smoke_line(workload, **more):
    return 'PROGRESS %s 1 x ok 0.1\nRESULT %s\n' % (workload, json.dumps(dict(more, workload=workload, ok=True), sort_keys=True))


def minutes(rss=lambda at: 100 << 20):
    rows = [{'at': iso(at), 'rss_bytes': rss(at), 'swap_bytes': 0, 'history_operations': 2000 + at // 20,
             'dataset_used_bytes': 1 << 30, 'serving': True, 'heartbeat': True}
            for at in range(1860, 12601, 60) if not 10800 < at < 11400]  # the watcher pauses in F3
    return ''.join(dump(r) for r in rows) + dump({'end': iso(12600), 'minutes': len(rows)})


def journal(steps=ce.STEPS, rc=lambda step: 0):
    return ''.join('%s intent %s\n%s result %s rc=%d\n' % (iso(STEP_AT[s]), s, iso(STEP_AT[s] + STEP_TAKES.get(s, 30)), s, rc(s)) for s in steps)


def client(top, log, workload, *args):
    """Run the real workload; (exit status, its whole output)."""
    out = io.StringIO()
    with mock.patch.object(cc.base, 'REQUIRE_MOUNT', None):
        code = cc.main([workload, '--dir', str(top / 'volume'), '--log', str(log), '--seed', RUN, '--interval', '0', *args], out)
    return code, out.getvalue()


def build(top):
    """A whole good run below top: the volume, the log outside it, and evidence/."""
    ev, log = top / 'evidence', top / 'outside' / 'acks.log'
    for d in (top / 'volume', log.parent, ev / 'reviewed', ev / 'smoke', ev / 'workload', ev / 'watcher', ev / 'failures', ev / 'client'):
        d.mkdir(parents=True)
    artifact = b'#!/bin/sh\n# the reviewed tool\n'
    plan = dump({'run': RUN, 'binary_sha256': 'ab' * 32, 'min_rounds': sum(ROUNDS), 'artifacts': {'canary-window.sh': hashlib.sha256(artifact).hexdigest()}})
    state = dump({'vms': ['rocky'], 'datasets': ['zroot/a'], 'listeners': ['tcp 22'], 'pf_rules': ['block all']})
    basic = '5f' * 32
    files = {'plan.json': plan, 'plan.sha256': '%s  plan.json\n' % hashlib.sha256(plan.encode()).hexdigest(),
             'nfs-status.json': dump({'serving': True, 'binary_sha256': 'ab' * 32, 'logical_bytes': ce.LOGICAL}),
             'journal': journal(), 'driver.log': 'RESULT DONE\n', 'state-before.json': state, 'state-after.json': state,
             'smoke/use.json': dump({'before': 12, 'after': 700}), 'watcher/minutes.jsonl': minutes(),
             'client/kernel.log': '%s nfs: server not responding, still trying\n%s nfs: server OK\nEND\n' % (iso(7230), iso(7300)),
             'metrics.prom': 'homelabfs_history_use 2600\n', 'daemon.log': 'ready\n'}
    for e in ce.smoke.entries():
        sha = {'basic': basic, 'verify-basic': basic, 'verify-mmap': ce.smoke.mmap_sha()}.get(e['name'])
        files['smoke/%s.out' % e['name']] = smoke_line(e['workload'], **({'sha256': sha} if sha else {}))
    files['workload/paced-01.out'] = client(top, log, 'paced', '--first', '--rounds', str(ROUNDS[0]))[1]
    files['workload/paced-02.out'] = client(top, log, 'paced', '--resume', '--rounds', str(ROUNDS[1]))[1]
    for f in ce.PLANNED:
        files['failures/%s.json' % f] = dump({'failure': f, 'ok': True, 'began': iso(STEP_AT[f]),
                                              'ended': iso(STEP_AT[f] + STEP_TAKES[f]), 'facts': GOOD_FACTS[f]})
        files['failures/%s-check.out' % f] = client(top, log, 'check')[1]
    files['workload/check-final.out'] = client(top, log, 'check')[1]
    for name, text in files.items():
        (ev / name).write_text(text)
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
        (self.ev / name).write_text(text)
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
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', '1 rounds were skipped and %d run' % sum(ROUNDS))
        for bad in (None, -1, '0', True, 0.0):
            self.change('workload/paced-01.out', lambda r: r.update(skipped_rounds=bad))
            self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'does not say how many rounds it skipped')
        self.change('workload/paced-01.out', lambda r: r.pop('skipped_rounds'))
        self.assertVerdict(ce.INCONCLUSIVE, 'workload', 'does not say how many rounds it skipped')
        self.assertEqual(ce.SKIPPED_PART, 10)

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
        self.round_took(170, STEP_AT['F1'] - 20)  # 20 s before the failure, 180 s in it
        self.assertVerdict(ce.PASS)
        self.round_took(260, STEP_AT['F1'] - 20)  # 20 s before it and 60 s after it
        self.assertVerdict(ce.FAIL, 'workload', 'round 2 took 80 s')


class Steps(Whole):
    def test_every_step_needs_its_result(self):
        for i, step in enumerate(ce.STEPS):
            with self.subTest(step=step):
                self.put('journal', journal(ce.STEPS[:i] + ce.STEPS[i + 1:]))
                v = self.verdict()  # without a planned failure's time the client's wait in it is not excused: FAIL
                self.assertEqual(v['verdict'], ce.FAIL if step == 'F1' else ce.INCONCLUSIVE, v)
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
        for values, why in (({'rss_bytes': 512 << 20}, 'memory'), ({'swap_bytes': 1}, 'swap'), ({'history_operations': 13108}, 'history'),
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
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'no number')
        self.put('watcher/minutes.jsonl', minutes())
        self.with_row(STEP_AT['F1'] + 60, serving=False, heartbeat=False, swap_bytes=4096)  # a limit holds there too
        self.assertVerdict(ce.FAIL, 'watcher', 'swap')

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
        self.put_rows(rows[:at] + rows[at + 3:])  # 180 s more, after F3
        self.assertVerdict(ce.PASS)
        self.put_rows(rows[:at] + rows[at + 4:])
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'a gap of 240 s outside a planned failure')

    def test_cut_or_out_of_order(self):
        rows = self.rows()
        for what, bad, count in (('no end line', rows[:-1], False), ('a line less than the end says', rows[:5] + rows[6:], False),
                                 ('only the end', rows[-1:], True), ('time goes back', rows[:5] + [rows[4]] + rows[5:], True),
                                 ('a field less', [dict((k, v) for k, v in rows[0].items() if k != 'swap_bytes')] + rows[1:], True),
                                 ('a field more', [dict(rows[0], more=1)] + rows[1:], True),
                                 ('a number as text', [dict(rows[0], rss_bytes='1')] + rows[1:], True),
                                 ('a flag as number', [dict(rows[0], serving=1)] + rows[1:], True),
                                 ('NaN', [dict(rows[0], rss_bytes=float('nan'))] + rows[1:], True),
                                 ('no time', [dict(rows[0], at='soon')] + rows[1:], True)):
            with self.subTest(what=what):
                self.put_rows([dict(r) for r in bad], count)
                self.assertVerdict(ce.INCONCLUSIVE, 'watcher')

    def test_a_bad_line_does_not_hide_a_broken_limit_after_it(self):
        rows = self.rows()
        rows[0]['at'] = 'soon'
        rows[40]['swap_bytes'] = 1
        self.put_rows(rows)
        self.assertVerdict(ce.FAIL, 'watcher', 'swap')

    def test_memory_that_rises_from_hour_to_hour(self):
        def told(rss, hours=24):
            c = ce.Part()
            ce.rising([(T0 + at, rss(at)) for at in range(0, hours * 3600 + 1800, 60)], c)
            return c.gaps
        self.assertEqual(told(lambda at: 100 << 20), [])
        self.assertEqual(told(lambda at: (100 << 20) + at * 400), [])  # 1.4 MiB an hour: 30 MiB from hour 2 to hour 24
        self.assertEqual(len(told(lambda at: (100 << 20) + at * 450)), 1)
        self.assertIn('memory rises', told(lambda at: (100 << 20) + at * 450)[0])
        self.assertEqual(told(lambda at: (400 << 20) if at < 3600 else 100 << 20), [])  # the first hour is not counted
        self.assertEqual(told(lambda at: (100 << 20) if at < 24 * 3600 else 400 << 20), [])  # nor a last, short one
        self.assertEqual(told(lambda at: at * 100000, hours=2), [])  # too short to say
        self.assertEqual(told(lambda at: None if at > 7200 else 100 << 20), [])

    def test_without_the_journal_s_times(self):
        for step in ('watch', 'stop-workload'):
            self.put('journal', journal([s for s in ce.STEPS if s != step]))
            self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'does not say when the watching began')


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
        self.change('failures/F2.json', lambda r: r.update(began=iso(STEP_AT['F1'] + 180 + 899)))
        self.assertVerdict(ce.INCONCLUSIVE, 'failures', 'F2 began 899 s after the failure before it')
        self.change('failures/F2.json', lambda r: r.update(began=iso(STEP_AT['F1'] + 180 + 900)))
        self.assertVerdict(ce.PASS)


class Client(Whole):
    def test_not_responding_outside_a_planned_failure(self):
        self.put('client/kernel.log', '%s nfs: server 192.0.2.1 not responding, still trying\nEND\n' % iso(3000))
        self.assertVerdict(ce.FAIL, 'client', 'did not respond at %s' % iso(3000))
        for step in ce.PLANNED:
            self.put('client/kernel.log', '%s nfs: server not responding, timed out\nEND\n' % iso(STEP_AT[step] + STEP_TAKES[step]))
            self.assertVerdict(ce.PASS)
            self.put('client/kernel.log', '%s nfs: server not responding, timed out\nEND\n' % iso(STEP_AT[step] + STEP_TAKES[step] + 1))
            self.assertVerdict(ce.FAIL, 'client')

    def test_without_a_time_or_an_end(self):
        self.put('client/kernel.log', 'nfs: server not responding\nEND\n')
        self.assertVerdict(ce.INCONCLUSIVE, 'client', 'without its time')
        self.put('client/kernel.log', '%s nfs: server OK\n' % iso(3000))
        self.assertVerdict(ce.INCONCLUSIVE, 'client', 'does not end with END')
        self.put('client/kernel.log', 'END\n')
        self.assertVerdict(ce.PASS)

    def test_a_failure_without_its_result_excuses_nothing_after_its_start(self):
        text = journal().replace('%s result F1 rc=0\n' % iso(STEP_AT['F1'] + 180), '')
        self.put('journal', text)
        v = self.assertVerdict(ce.FAIL, 'client', 'did not respond at %s' % iso(7230))
        self.assertEqual(v['parts']['journal']['verdict'], ce.INCONCLUSIVE)


if __name__ == '__main__':
    unittest.main()
