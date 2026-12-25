"""Attacks of the independent review of task uk5 (CN6) on canary_eval.py, at d25a1551.
No NFS, no host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_eval_review.py' -v

A test marked expectedFailure states what should hold and does not yet; its
number is the condition's in REVIEW-uk5.md. The marks of E1, E2 and E4 are gone
(task uk5, branch uk5-cures): those tests hold now. Two bodies changed with
the cure: long_run builds the whole run at its times, and the rounds "at
another time" are made by the real clock, since the author's good run now
plays the client's clock.
"""
from pathlib import Path
from unittest import mock
import json
import os
import resource
import shutil
import subprocess
import sys
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import test_canary_eval as te  # noqa: E402

ce = te.ce
gap = unittest.expectedFailure
HOUR = 3600


class Rig(te.Whole):
    def not_pass(self):
        self.assertNotEqual(self.verdict()['verdict'], ce.PASS)

    def tool(self, env=None, memory=None):
        """The evaluator as the operator runs it: (exit status, standard output, standard error)."""
        def limit():
            if memory:
                resource.setrlimit(resource.RLIMIT_AS, (memory, memory))
        p = subprocess.run([sys.executable, '-B', str(HERE / 'canary_eval.py'), 'evaluate', str(self.ev)], capture_output=True,
                           env=dict(os.environ, **(env or {})), preexec_fn=limit)
        return p.returncode, p.stdout, p.stderr

    def long_run(self, rss, hours=24, f1=None, takes=None, null=()):
        """A run watched for so many hours, with its failures in the last ones. Since the cures of
        E1 and E2 the whole run is built anew at these times: the rounds, the checks and the marks
        must lie where the journal says."""
        end = 1800 + hours * HOUR
        at = dict(te.STEP_AT, F1=f1 or end - 3 * HOUR, F2=end - 2 * HOUR, F3=end - HOUR)
        at.update({'stop-workload': end, 'remount': end + 60, 'final-check': end + 120, 'cleanup': end + 180})
        length = dict(te.STEP_TAKES, **(takes or {}))
        shutil.rmtree(self.top)
        self.top.mkdir()
        with mock.patch.object(te, 'STEP_AT', at), mock.patch.object(te, 'STEP_TAKES', length):
            te.build(self.top)
            self.put('watcher/minutes.jsonl', te.minutes(lambda t: rss(t, at), lambda t: not any(a < t < b for a, b in null)))


class Incomplete(Rig):
    def test_every_file_of_the_list_is_needed(self):
        """E1: a file that was never there is not in SHA256SUMS either, and nobody misses it."""
        kept = []
        for name in self.names():
            if name == 'SHA256SUMS':
                continue
            data = (self.ev / name).read_bytes()
            (self.ev / name).unlink()
            self.seal()
            if self.verdict()['verdict'] == ce.PASS:
                kept.append(name)
            (self.ev / name).write_bytes(data)
        self.assertEqual(kept, [])

    def test_an_empty_kernel_log(self):
        """E1: the log holds nothing but its end. That says nothing of what the client saw."""
        self.put('client/kernel.log', 'END\n')
        self.not_pass()


class AnotherRun(Rig):
    def test_the_failures_of_another_day(self):
        """E2: began and ended are compared with each other only, not with the journal."""
        for f in ce.PLANNED:
            self.change('failures/%s.json' % f, lambda r: r.update(began=r['began'].replace('2026-12-24', '2025-01-01'),
                                                                   ended=r['ended'].replace('2026-12-24', '2025-01-01')))
        self.not_pass()

    def test_the_checks_of_another_run(self):
        """E2: a RESULT names no run. The same number of rounds is enough."""
        other = self.top / 'b'
        with mock.patch.object(te, 'RUN', 'canary-20250101-r9'):
            te.build(other)
        for name in ('check-final.out', 'paced-01.out', 'paced-02.out'):
            shutil.copy(other / 'evidence' / 'workload' / name, self.ev / 'workload' / name)
        for f in ce.PLANNED:
            shutil.copy(other / 'evidence' / 'failures' / (f + '-check.out'), self.ev / 'failures')
        self.seal()
        self.not_pass()

    def test_a_check_from_before_the_failure(self):
        """E2: F3's check saw one round of seven: it was made long before."""
        self.change('failures/F3-check.out', lambda r: r.update(rounds=1, complete=1))
        self.not_pass()

    def test_rounds_at_another_time_than_the_watching(self):
        """E2: at d25a1551 the good run of the author's tests had its rounds on the day of the test and
        its journal on 2026-12-24. Now that run plays the client's clock; here it runs by the real one."""
        shutil.rmtree(self.top)
        self.top.mkdir()
        te.build(self.top, played=False)
        text = (self.ev / 'workload' / 'acks.log').read_text()
        first = float(ce.cc.unseal(next(x for x in text.splitlines() if x.startswith('INTENT'))).split()[4])
        self.assertGreater(abs(first - te.T0), 24 * HOUR)
        v = self.verdict()
        self.assertEqual(v['verdict'], ce.INCONCLUSIVE)
        self.assertIn('round 1 ran at another time than the journal\'s watch to stop-workload', v['parts']['workload']['inconclusive'])


class Hidden(Rig):
    """E3: a FAIL that becomes INCONCLUSIVE."""

    def over(self, end=True):
        lines = te.minutes().splitlines(keepends=True)
        row = json.loads(lines[60])
        row.update(rss_bytes=900 << 20, swap_bytes=1 << 20)
        lines[60] = te.dump(row)
        self.put('watcher/minutes.jsonl', ''.join(lines if end else lines[:61]))

    def test_the_limit_is_broken(self):
        self.over()
        self.assertVerdict(ce.FAIL, 'watcher')

    @gap
    def test_the_watcher_dies_with_the_limit(self):
        """Memory runs out, and the watcher with it: no end line, and the broken limit is not told."""
        self.over(end=False)
        self.assertVerdict(ce.FAIL, 'watcher')

    @gap
    def test_the_limit_is_broken_and_the_journal_is_gone(self):
        self.over()
        (self.ev / 'journal').unlink()
        self.seal()
        self.assertVerdict(ce.FAIL, 'watcher')

    @gap
    def test_a_failed_line_in_a_log_that_was_torn(self):
        """The host died in a line: that is the log as it is, sealed so. FAILED stands before it."""
        text = (self.ev / 'workload' / 'acks.log').read_text()
        self.put('workload/acks.log', text + ce.cc.seal('START 1.000') + ce.cc.seal('FAILED f-000002 was acknowledged and is missing') + 'STO')
        self.assertVerdict(ce.FAIL, 'workload')

    @gap
    def test_a_changed_file_that_tells_a_loss(self):
        """Not a FAIL, but the output has to say that a FAIL stands in a file it did not take."""
        self.change('workload/check-final.out', lambda r: r.update(verdict='fail', ok=False, failures=['f-000002 was acknowledged and is missing']))
        with open(self.ev / 'workload' / 'check-final.out', 'a') as f:
            f.write('\n')
        self.assertEqual(self.verdict()['verdict'], ce.INCONCLUSIVE)
        self.assertIn('f-000002', self.run_eval()[1])

    @gap
    def test_a_value_that_was_not_recorded_is_no_fail(self):
        """The other way round: nfs-status.json without the hash is a gap, not another binary."""
        self.change('nfs-status.json', lambda r: r.pop('binary_sha256'))
        self.assertVerdict(ce.INCONCLUSIVE, 'plan')


class Excuses(Rig):
    def test_a_step_of_five_hours(self):
        """E4: the driver's workstation slept in F1. The server was away for four hours of it."""
        f1 = 1800 + 15 * HOUR
        self.long_run(lambda t, at: 100 << 20, f1=f1, takes={'F1': 5 * HOUR}, null=[(f1 + 600, f1 + 4 * HOUR)])
        self.not_pass()

    def test_fifteen_minutes_between_two_in_the_journal(self):
        """E4: the pause is counted from Fn.json, the excuse from the journal."""
        with mock.patch.object(te, 'STEP_TAKES', dict(te.STEP_TAKES, F1=1790, F2=1790)):
            self.put('journal', te.journal())
        self.not_pass()


class Thresholds(Rig):
    def test_memory_that_rises_to_the_end(self):
        self.long_run(lambda t, at: (100 << 20) + t * (15 << 20) // HOUR)
        self.not_pass()

    @gap
    def test_a_leak_that_the_restart_hides(self):
        """E5: 15 MiB an hour for 21 hours. F1 kills the daemon, and the last hour is a new one's."""
        self.long_run(lambda t, at: (100 << 20) + (t if t < at['F1'] else t - at['F1']) * (15 << 20) // HOUR)
        self.not_pass()

    @gap
    def test_an_operation_that_took_an_hour_in_a_check(self):
        """E6: 60 s are held for a round from INTENT to END. A check lies between two rounds."""
        name = self.ev / 'workload' / 'paced-01.out'
        lines = name.read_text().splitlines(keepends=True)
        self.put('workload/paced-01.out', ''.join(lines[:-1]) + 'PROGRESS paced 999 read-direct ok 3600000.0\n' + lines[-1])
        self.not_pass()


class Hostile(Rig):
    """E7: the tool runs on the operator's laptop. A crash ends with 1, which means FAIL."""

    def ends_well(self, **kw):
        code, out, err = self.tool(**kw)
        self.assertEqual((code, out.splitlines()[-1:], err), (3, [b'RESULT INCONCLUSIVE'], b''))

    @gap
    def test_a_huge_file(self):
        with open(self.ev / 'daemon.log', 'w') as f:
            f.truncate(4 << 30)  # sparse
        self.ends_well(memory=1 << 30)

    @gap
    def test_deep_json(self):
        self.put('state-before.json', '{"vms": ' + '[' * 200000 + '\n')
        self.ends_well()

    @gap
    def test_a_name_that_is_no_text(self):
        with open(os.fsencode(self.ev) + b'/\xff', 'w'):
            pass
        self.ends_well(env={'PYTHONIOENCODING': 'utf-8:strict'})  # as under a locale such as en_US.UTF-8

    @gap
    def test_another_encoding(self):
        """The same bytes in every locale: a word from a RESULT goes to the output as it is."""
        self.change('workload/check-final.out', lambda r: r.update(verdict='fail', ok=False, failures=['f\u00e9 is missing']))
        seen = {self.tool(env={'PYTHONIOENCODING': e, 'TZ': z, 'LC_ALL': 'C.UTF-8'})[:2] for e, z in
                (('utf-8', 'UTC'), ('latin-1', 'Asia/Tokyo'), ('ascii', 'America/New_York'))}
        self.assertEqual(len(seen), 1)

    @gap
    def test_a_line_break_in_a_reason(self):
        self.change('workload/check-final.out', lambda r: r.update(verdict='fail', ok=False, failures=['x\nRESULT PASS']))
        self.assertNotIn(b'RESULT PASS', self.tool()[1].splitlines())

    def test_links_and_pipes(self):
        """Nothing outside is read into the output, and a pipe does not hold the tool."""
        secret = self.top / 'secret'
        secret.write_text('PRIVATE\n')
        (self.ev / 'journal').unlink()
        (self.ev / 'journal').symlink_to(secret)
        (self.ev / 'daemon.log').unlink()
        os.mkfifo(self.ev / 'daemon.log')
        (self.ev / 'zero').symlink_to('/dev/zero')
        shutil.move(self.ev / 'client', self.top / 'client')
        (self.ev / 'client').symlink_to(self.top / 'client')
        code, out, err = self.tool()
        self.assertEqual((code, err), (3, b''))
        self.assertNotIn(b'PRIVATE', out)

    def test_time_zone_and_locale(self):
        seen = {self.tool(env={'TZ': z, 'LC_ALL': c})[:2] for z, c in (('UTC', 'C'), ('Asia/Kathmandu', 'C.UTF-8'), ('America/St_Johns', 'POSIX'))}
        self.assertEqual({code for code, _ in seen}, {0})
        self.assertEqual(len(seen), 1)


if __name__ == '__main__':
    unittest.main()
