"""The review's second look at canary_eval.py (task uk5), at 514ce53a: attacks on the
cures of E1 to E7. No NFS, no host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_eval_review2.py' -v

A test marked expectedFailure states what should hold and does not yet; its
number is the condition's in REVIEW-uk5.md.
"""
from pathlib import Path
from unittest import mock
import json
import random
import shutil
import sys
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import test_canary_eval as te  # noqa: E402

ce, cc = te.ce, te.ce.cc
gap = unittest.expectedFailure
HOUR, MIB = 3600, 1 << 20
LOSS = 'f-000002 was acknowledged and is missing'


class Rig(te.Whole):
    def not_pass(self):
        self.assertNotEqual(self.verdict()['verdict'], ce.PASS)

    def rows(self, fn, end=True):
        """The watcher's lines, each changed by fn(seconds after T0, row)."""
        lines = (self.ev / 'watcher' / 'minutes.jsonl').read_text().splitlines()
        rows = [json.loads(x) for x in lines[:-1]]
        for r in rows:
            fn(ce.seconds(r['at'], '') - te.T0, r)
        self.put('watcher/minutes.jsonl', ''.join(te.dump(r) for r in rows) + (lines[-1] + '\n' if end else ''))

    def build_at(self, at, rss=lambda t: 100 * MIB):
        """A whole run of 24 hours with these steps at these times."""
        end = 1800 + 24 * HOUR
        times = dict(te.STEP_AT, **at)
        times.update({'stop-workload': end, 'remount': end + 60, 'final-check': end + 120, 'cleanup': end + 180})
        shutil.rmtree(self.top)
        self.top.mkdir()
        with mock.patch.object(te, 'STEP_AT', times):
            te.build(self.top)
            self.put('watcher/minutes.jsonl', te.minutes(rss))

    def tell(self, name):
        """The RESULT of this output tells a loss."""
        self.change(name, lambda r: r.update(verdict='fail', ok=False, failures=[LOSS]))

    def lines_of(self, name, fn):
        lines = (self.ev / name).read_text().splitlines()
        self.put(name, '\n'.join(fn(lines)) + '\n')


class StillPass(Rig):
    """What is missing, foreign, older or doubled, and the run passes."""

    @gap
    def test_one_lifetime_s_output_twice(self):
        """E8: the driver fetched one file under both names. What the first lifetime told is lost."""
        shutil.copy(self.ev / 'workload' / 'paced-02.out', self.ev / 'workload' / 'paced-01.out')
        self.seal()
        self.not_pass()

    @gap
    def test_an_output_that_lost_its_beginning(self):
        """E8: only the RESULT is there. The waits of its operations were not judged, and nobody says so."""
        self.lines_of('workload/paced-01.out', lambda lines: lines[-1:])
        self.not_pass()

    @gap
    def test_a_file_that_nobody_knows_tells_a_loss(self):
        """E8: the last check failed, was made again and passed. The first output was kept beside it."""
        shutil.copy(self.ev / 'workload' / 'check-final.out', self.ev / 'workload' / 'check-final-1.out')
        self.tell('workload/check-final-1.out')
        self.not_pass()

    @gap
    def test_the_driver_s_own_result_is_bad(self):
        """E8: the last line has to be a RESULT, but any will do."""
        self.put('driver.log', 'RESULT FAIL final-check: a wrong entry\n')
        self.not_pass()

    @gap
    def test_the_smoke_of_an_older_run(self):
        """E9: nine outputs, nfs-status.json and both states name no run and no time."""
        other = self.top / 'b'
        with mock.patch.object(te, 'RUN', 'canary-20250101-r9'):
            te.build(other)
        for name in ['nfs-status.json', 'state-before.json', 'state-after.json', 'daemon.log', 'metrics.prom'] + [
                'smoke/%s.out' % e['name'] for e in ce.smoke.entries()]:
            text = (other / 'evidence' / name).read_text()
            (self.ev / name).write_text(text.replace('zroot/a', 'zroot/older').replace('"ok": true', '"ok": true, "x": 9'))
        self.seal()
        self.not_pass()

    @gap
    def test_hours_without_a_round_between_two_lifetimes(self):
        """E10: 3 skipped rounds in a row are too many, but 20 hours between STOP and START are no SKIP."""
        end = 1800 + 24 * HOUR
        self.build_at({'F1': end - 3 * HOUR, 'F2': end - 2 * HOUR, 'F3': end - HOUR})
        self.not_pass()

    @gap
    def test_a_long_skip_after_a_round_that_a_failure_only_touched(self):
        """E10: the round was over in a moment. The 30 that follow are explained by a failure of 3 minutes."""
        log = self.ev / 'workload' / 'acks.log'
        lines = log.read_text().splitlines()
        fields = [(cc.unseal(x) or '').split() for x in lines]
        n = next(i for i, f in enumerate(fields) if f[:2] == ['END', '4'])
        lines.insert(n + 1, cc.seal('SKIP 30').strip())
        log.write_text('\n'.join(lines) + '\n')
        at = int(float(next(f for f in fields if f[:1] == ['INTENT'])[4])) - te.T0
        self.change('workload/paced-01.out', lambda r: r.update(skipped_rounds=30))
        self.change('failures/F1.json', lambda r: r.update(began=te.iso(at), ended=te.iso(at + 180)))
        self.lines_of('journal', lambda ls: [x.replace(te.iso(te.STEP_AT['F1']), te.iso(at - 5)) for x in ls])
        self.put('client/kernel.log', te.kernel_log(()))
        v = self.verdict()
        self.assertTrue(any('were skipped' in x for x in self.reasons(v, 'inconclusive')), v)


class HiddenFail(Rig):
    """A broken limit or a loss that ends in less than FAIL."""

    def broken(self, at, **more):
        """At this time the memory or the swap is over its limit, and some values were not read."""
        def fn(t, r):
            if t == at:
                r.update(more)
        self.rows(fn)

    def test_the_limit_alone(self):
        self.broken(5400, rss_bytes=900 * MIB)
        self.assertVerdict(ce.FAIL, 'watcher')

    def test_memory_over_the_limit_and_no_answer(self):
        """E11: ps gives 900 MiB, and the daemon answers nothing any more: just then that is likely."""
        self.broken(5400, rss_bytes=900 * MIB, history_operations=None, serving=None)
        self.assertVerdict(ce.FAIL, 'watcher')

    def test_a_limit_in_a_planned_failure_and_no_answer(self):
        """E11: worse, this was PASS, though the text says that a limit is FAIL at any time.
        (The author, with the cure: the limit was the swap, 100 MiB. Since Paul's note of 2026-12-25
        f3's swap is the host's and ends in INCONCLUSIVE at 75% (D37), so the limit here is the memory.)"""
        self.broken(te.STEP_AT['F2'] + 60, rss_bytes=900 * MIB, history_operations=None)
        self.assertVerdict(ce.FAIL, 'watcher')

    def test_a_field_more(self):
        """E11: the watcher gets the host's swap (vk5). A field that is not known yet hides all that are."""
        self.rows(lambda t, r: r.update(rss_bytes=900 * MIB, host_swap_bytes=0))
        self.assertVerdict(ce.FAIL, 'watcher')

    @gap
    def test_the_daemon_died_before_any_planned_failure(self):
        """E12: the driver stops there, so F1 to F3 never began. They cannot excuse anything."""
        self.put('journal', te.journal(ce.STEPS[:6]), seal=False)
        for f in ce.PLANNED:
            (self.ev / 'failures' / (f + '.json')).unlink()
            (self.ev / 'failures' / (f + '-check.out')).unlink()
        self.rows(lambda t, r: r.update(serving=t < 5400))
        self.assertVerdict(ce.FAIL, 'watcher')

    @gap
    def test_a_failure_far_away_from_a_record_that_is_missing(self):
        """E12: the server was away an hour before F3 began; only the record of F3 is missing."""
        (self.ev / 'failures' / 'F3.json').unlink()
        self.rows(lambda t, r: r.update(serving=not 3600 < t < 5400))
        self.assertVerdict(ce.FAIL, 'watcher')

    @gap
    def test_not_responding_in_a_kernel_log_that_was_cut(self):
        """E12: every whole line counts first, but not in this file."""
        self.put('client/kernel.log', te.kernel_log(((5400, 'nfs: server 172.31.254.1 not responding, still trying'),), end='2026-12-'))
        self.assertVerdict(ce.FAIL, 'client')

    @gap
    def test_a_loss_told_by_an_output_of_another_identity(self):
        """E12: not taken, and right so, but nothing says that a loss stands in it."""
        self.tell('failures/F2-check.out')
        self.change('failures/F2-check.out', lambda r: r.update(ident=None))
        self.assertVerdict(ce.INCONCLUSIVE)
        self.assertIn('f-000002', self.run_eval()[1])

    @gap
    def test_a_loss_and_a_log_without_its_first_line(self):
        """E12: the last check tells a loss; of acks.log only the first line is damaged. Without the file at all it is FAIL."""
        self.tell('workload/check-final.out')
        self.lines_of('workload/acks.log', lambda ls: ['LOG 2 x' + ls[0][7:]] + ls[1:])
        self.assertVerdict(ce.FAIL, 'workload')

    @gap
    def test_a_read_of_a_quarter_of_an_hour(self):
        """E13: one operation is excused by all the failures of its lifetime together."""
        shutil.copy(self.ev / 'workload' / 'paced-02.out', self.ev / 'workload' / 'paced-01.out')
        self.change('workload/paced-02.out', lambda r: r.update(began=te.T0 + te.STEP_AT['F1'] - 60, ended=te.T0 + te.STEP_AT['F3'] + 700))
        self.lines_of('workload/paced-02.out', lambda ls: ls[:-1] + ['PROGRESS paced 999 read-direct ok 950000.0', ls[-1]])
        v = self.verdict()
        self.assertTrue(any('950 s' in x for x in self.reasons(v, 'fail')), v)


class Memory(Rig):
    """Each daemon by itself."""

    def test_a_leak_between_two_failures_far_apart(self):
        """F1 early, F3 near the end: the daemon of F1 is judged up to its last full hour."""
        end = 1800 + 24 * HOUR
        self.build_at({'F1': 2 * HOUR, 'F2': 4 * HOUR, 'F3': end - HOUR}, lambda t: (50 + (t - 2 * HOUR) // HOUR * 10) * MIB if t > 2 * HOUR else 50 * MIB)
        self.not_pass()

    def test_a_leak_that_f3_hides(self):
        """E14: F3 stops the daemon and starts a new one (the plan's table), and the series runs on over it."""
        end = 1800 + 24 * HOUR
        f1, f3 = 2 * HOUR, end - 4 * HOUR
        self.build_at({'F1': f1, 'F2': 4 * HOUR, 'F3': f3},
                      lambda t: 50 * MIB + (t if t < f1 else t - f1 if t < f3 else t - f3) * 20 // HOUR * MIB)
        self.not_pass()

    def test_a_daemon_that_starts_again_by_itself(self):
        """E14: it dies every 5 hours at 350 MiB and is back within the minute. No file has its number or its start.
        (The author, with the cure: now each line has them, so the lines here get the PID of each new daemon.)"""
        end = 1800 + 24 * HOUR
        self.build_at({'F1': end - 3 * HOUR, 'F2': end - 2 * HOUR, 'F3': end - HOUR}, lambda t: 50 * MIB + t % (5 * HOUR) * 60 // HOUR * MIB)
        self.rows(lambda t, r: r.update(daemon_pid=r['daemon_pid'] + 10 * (t // (5 * HOUR))))
        self.assertVerdict(ce.FAIL, 'watcher', 'a new daemon (PID 4110')


class NoCrash(Rig):
    """Anything in any file: a verdict, never PASS, and never 'could not be judged' that hides a loss."""

    VALUES = (None, True, -1, 10 ** 400, 1e308, '', '\ud800', '\n', [], {}, [[]], {'a': None}, 'NaN')

    def test_each_value_of_another_kind(self):
        """Every value of every record is replaced by one of another kind."""
        names = [n for n in self.names() if n.endswith('.json') or n.startswith(('workload/', 'failures/', 'smoke/')) and n.endswith('.out')]
        pick, tried = random.Random(5), 0
        for name in names:
            text = (self.ev / name).read_text()
            head, last = ('', text) if name.endswith('.json') else (text[:text.rindex('RESULT ')] + 'RESULT ', text[text.rindex('RESULT ') + 7:])
            for key in sorted(json.loads(last)):
                for value in pick.sample(self.VALUES, 4):
                    r = json.loads(last)
                    r[key] = value
                    (self.ev / name).write_text(head + json.dumps(r) + '\n')
                    self.seal()
                    code, out = self.run_eval()
                    self.assertIn(code, (0, 1, 3), (name, key, value, out[:200]))
                    self.assertTrue(out.isascii())
                    self.assertNotIn('could not be judged', out, (name, key, value))
                    tried += 1
            (self.ev / name).write_text(text)
        self.assertGreater(tried, 300)

    def test_the_loss_stays_when_another_file_is_broken(self):
        """The last check tells a loss; every other file holds rubbish, one after the other."""
        self.tell('workload/check-final.out')
        for name in self.names():
            if name in ('SHA256SUMS', 'workload/check-final.out'):
                continue
            data = (self.ev / name).read_bytes()
            for bad in (b'\xff\xfe', b'{"a": [1]}\n', b'[' * 5000 + b'\n', b'\n\n'):
                (self.ev / name).write_bytes(bad)
                self.seal()
                with self.subTest(name=name, bad=bad[:12]):
                    # another plan is another run; for the log see E12
                    foreign = name == 'workload/acks.log' or name == 'plan.json' and bad == b'{"a": [1]}\n'
                    self.assertIn(self.verdict()['verdict'], (ce.FAIL, ce.INCONCLUSIVE) if foreign else (ce.FAIL,))
            (self.ev / name).write_bytes(data)

    def test_sealed_lines_that_no_client_writes(self):
        """A line of the log with a right seal and odd fields: a verdict, and the loss beside it stays."""
        self.tell('workload/check-final.out')
        text = (self.ev / 'workload' / 'acks.log').read_text()
        for line in ('INTENT', 'INTENT x', 'INTENT 8 a b c', 'INTENT 8 1 2 3 nan 5', 'END', 'END x y', 'ACK', 'ACK 1', 'SKIP', 'SKIP x', 'SKIP -4', 'ERR', 'READ',
                     'READ x', 'BAD', 'FAILED', 'CHECK', 'READONLY', 'START', 'STOP', 'INTENT ' + '9' * 5000, 'LOG 2 a b'):
            self.put('workload/acks.log', text + cc.seal(line) + cc.seal('STOP 1.000'))
            with self.subTest(line=line[:20]):
                v = self.verdict()
                self.assertEqual(v['verdict'], ce.FAIL)
                self.assertFalse(any('could not be judged' in x for x in self.reasons(v, 'inconclusive')), v)


if __name__ == '__main__':
    unittest.main()
