"""Attacks of the independent review of task vk5 (CN7) on canary-watch.sh, the heartbeat of
nfs7-serve.sh, and the cures of E8 to E15 in canary_eval.py, at fa07473c. No host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_watch_review.py' -v

A test marked expectedFailure states what should hold and does not yet; its
number is the condition's in REVIEW-vk5.md.
"""
from pathlib import Path
import json
import os
import signal
import shutil
import subprocess
import sys
import time
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import test_canary_eval as te  # noqa: E402
import test_canary_eval_review2 as second  # noqa: E402
import test_canary_watch as tw  # noqa: E402

ce = te.ce
gap = unittest.expectedFailure
MIB = 1 << 20
STEP = 'for f in clock boot; do echo $(($(/bin/cat "$FAKE/$f") + (%d))) >"$FAKE/$f"; done'


class Clock(tw.Played):
    """FreeBSD keeps a process's start as time since boot and adds kern.boottime when it is asked
    (sys/kern/kern_proc.c, fill_kinfo_proc_only: ki_start = p_start + boottime; bin/ps/print.c prints
    that). So a step of the clock changes `ps -o lstart` of every living process by the same step."""

    def step(self, at, by):
        moved = 'Thu Dec 24 %02d:%02d:%02d 2026' % ((1200 + by) // 3600 % 24, (1200 + by) // 60 % 60, (1200 + by) % 60)
        self.at(at, STEP % by + '; echo "%s" >"$FAKE/lstart-%d"' % (moved, tw.PID))

    def test_a_step_forward_does_not_end_a_healthy_run(self):
        """W1: 7 s forward, as ntpd steps it. The daemon now "began" 7 s later and is a stranger for good."""
        self.step(30, 7)
        self.watch(400)
        self.assertEqual((self.fails(), self.ended()), ([], ''), self.log())
        self.assertGreater(len(self.beats()), 30)

    def test_a_step_back_sends_the_signal(self):
        """W1: the reason to end at once is that the dead-man would wait so much longer. But no signal goes out."""
        self.step(30, -900)
        self.watch(400)
        self.assertIn('set back', self.ended())
        self.assertEqual(len(self.fails()), 1, self.log())

    def test_the_lock_of_a_living_watcher_after_a_step(self):
        """W1: the owner's start time changed too, so `start` clears the lock of a watcher that runs."""
        owner = subprocess.Popen(['sleep', '60'])
        self.addCleanup(owner.wait)
        self.addCleanup(owner.kill)
        (self.w / 'lock').mkdir()
        (self.w / 'lock/owner').write_text('%d|Thu Dec 24 00:30:00 2026\n' % owner.pid)
        (self.fake / ('lstart-%d' % owner.pid)).write_text('Thu Dec 24 00:30:07 2026\n')
        self.act('start', '--dataset', 'zroot/hfs-canary/' + tw.RUN, '--apply')
        self.assertTrue((self.w / 'lock/owner').exists(), 'the lock of a living watcher was removed')

    @gap
    def test_a_step_back_while_no_watcher_runs_gives_no_more_time(self):
        """W2: F3 stops the watcher; the clock is set back by 900 s; the new one takes the end time by the clock alone."""
        (self.w / 'end').write_text('%d\n' % (tw.START + 600))
        self.watch(100)
        (self.w / 'stop').unlink()
        self.events = []
        for name in ('clock', 'boot'):
            f = self.fake / name
            f.write_text('%d\n' % (int(f.read_text()) - 900))
        self.watch(5000)
        self.assertIn('END', self.log())
        up = int((self.fake / 'clock').read_text()) - int((self.fake / 'boot').read_text()) - (tw.START - tw.BOOT)
        self.assertLessEqual(up, 620, 'the run had %d s, its first start gave it 600' % up)

    def test_a_step_back_far_enough_to_pass_as_a_new_day(self):
        """Two steps back of 4 s in a row stay under the limit: the dead-man waits 8 s longer, no more."""
        self.at(30, STEP % -4)
        self.at(50, STEP % -4)
        self.watch(200)
        self.assertEqual((self.fails(), self.ended()), ([], ''))


class ReadOnce(tw.Played):
    """A value that could not be read once must not end a healthy run."""

    def one_failure(self, name, needle, nth):
        real = (self.bin / name).read_text()
        body = 'case "$*" in *%s*) printf x >>"$FAKE/nth"; [ "$(/usr/bin/wc -c <"$FAKE/nth")" -ne %d ] || exit 1 ;; esac\n' % (needle, nth)
        self.program(self.bin / name, real.replace('#!/bin/sh\n', '#!/bin/sh\n' + body, 1))

    def test_the_time_since_boot_at_any_one_reading(self):
        """W3: one failed sysctl at the start, or right before a heartbeat, and the next look finds
        "the run's time is over" or "no heartbeat for 5010 s"."""
        ended = {}
        for nth in range(1, 9):
            self.setUp()
            self.one_failure('sysctl', 'boottime', nth)
            self.watch(200)
            if self.ended() or self.fails():
                ended[nth] = self.ended().strip()
        self.assertEqual(ended, {})

    def test_each_other_command_failing_once(self):
        for name, needle in (('sysctl', 'vm.stats'), ('swapinfo', '-k'), ('zfs', 'get'), ('jexec', 'metrics'), ('ps', 'lstart'), ('timeout', 'status')):
            for nth in (1, 2, 3):
                with self.subTest(name=name, nth=nth):
                    self.setUp()
                    self.one_failure(name, needle, nth)
                    self.watch(200)
                    self.assertEqual((self.fails(), self.ended()), ([], ''), self.log())
                    self.assertGreaterEqual(len(self.beats()), 19)


class OldValues(tw.Played):
    @gap
    def test_the_heartbeat_is_not_much_younger_than_the_answer(self):
        """W4: status first, then metrics, zfs and swapinfo of 28 s each: the heartbeat is given on an answer of
        84 s before. A daemon that hung right after it is failed 204 s later, not within 130 s."""
        serve = self.rundir / 'bin/nfs7-serve.sh'
        serve.write_text(serve.read_text().replace('status)\n', 'status)\n\tdate +%s >>"$FAKE/asked"\n', 1))
        for name in ('jexec', 'zfs', 'swapinfo'):
            text = (self.bin / name).read_text()
            self.program(self.bin / name, text.replace('#!/bin/sh\n', '#!/bin/sh\necho $(($(/bin/cat "$FAKE/clock") + 28)) >"$FAKE/clock"\n', 1))
        self.watch(300)
        asked = self.times('asked')
        old = [b - max(a for a in asked if a <= b) for b in self.beats()]
        self.assertTrue(old)
        self.assertLessEqual(max(old), 30)


class TheDriverToo(tw.Played):
    @gap
    def test_a_slow_f1_with_fresh_heartbeats_of_the_driver(self):
        """W5: ready in 100 s is good by the plan. With the call on top the daemon is away for 125 s; the driver's `start`
        gave a heartbeat at 20 s, so the dead-man is content. The watcher counts only its own."""
        (self.fake / 'lstart-4300').write_text('Thu Dec 24 01:00:00 2026\n')
        self.status_at(5, alive=False)
        self.at(20, '/bin/cat "$FAKE/clock" >"%s"' % (self.vol / 'heartbeat'))
        self.status_at(125, life='life-2', pid=4300)
        self.watch(200)
        self.assertEqual((self.fails(), self.ended()), ([], ''))


class HostMemory(tw.Played):
    @gap
    def test_swap_that_fills_within_a_minute(self):
        """W6: 70%, and 10 s after the reading 99%. swapinfo costs nothing, and is asked once a minute."""
        self.swap(int(2 * 1024 * 1024 * 0.70))
        self.swap(int(2 * 1024 * 1024 * 0.99), name='full')
        self.at(65, '/bin/cp "$FAKE/full" "$FAKE/swapinfo"')
        self.watch(300)
        self.assertEqual(len(self.fails()), 1)
        self.assertLessEqual(self.fails()[0], 80)

    def test_the_growth_that_was_seen(self):
        """93% of 2 GiB in 36 hours, 53 MiB an hour, from nothing: 24 hours stay under 75%."""
        self.assertLess(0.93 / 36 * 24, 0.75)


class HostEnded(tw.Played):
    """What the watcher itself writes when the host's memory ends a run, given to the evaluator."""

    @gap
    def test_the_verdict_of_a_run_that_the_host_s_swap_ended(self):
        """W13: 06-watcher.md and D37 say INCONCLUSIVE. The last line has every value, serving true and heartbeat
        false, and that alone is a FAIL of HomelabFS."""
        self.swap(int(2 * 1024 * 1024 * 0.80))
        self.watch(300)
        self.assertIn('host: swap', self.ended())
        last = self.rows()[-1]
        class Whole(Evaluator):
            pass
        Whole.setUpClass()
        self.addCleanup(Whole.doClassCleanups)
        ev = Whole('test_the_outputs_of_two_lifetimes_exchanged')
        self.addCleanup(ev.doCleanups)
        ev.setUp()
        at = te.STEP_AT['F1'] - 600
        lines = [json.loads(x) for x in (ev.ev / 'watcher/minutes.jsonl').read_text().splitlines()[:-1]]
        keep = [r for r in lines if ce.seconds(r['at'], '') - te.T0 < at]
        last.update(at=te.iso(at), daemon_pid=keep[-1]['daemon_pid'], daemon_started=keep[-1]['daemon_started'])
        (ev.ev / 'watcher/ended').write_text('%s %s\n' % (te.iso(at), self.ended().split(' ', 1)[1].strip()))
        ev.put('watcher/minutes.jsonl', ''.join(te.dump(r) for r in keep + [last]) + te.dump({'end': te.iso(at + 5), 'minutes': len(keep) + 1, 'run': te.RUN}))
        self.assertEqual([x for x in ev.reasons(ev.verdict(), 'fail') if 'heartbeat' in x], [])


class Finished(tw.Played):
    @gap
    def test_no_start_after_the_end_line(self):
        """W14: `finish` wrote the end line; a later start gives heartbeats again and writes behind it."""
        self.watch(100)
        self.assertEqual(self.act('finish', '--apply').returncode, 0)
        p = self.act('start', '--dataset', 'zroot/hfs-canary/' + tw.RUN)
        self.assertEqual(p.returncode, 2, p.stdout + p.stderr)


class DeadMan(tw.Real):
    """With the real nfs7-serve.sh. The tests of the author's class are not run again."""

    def setUp(self):
        real = shutil.which('mkdir', path='/usr/bin:/bin')
        mkdir = '[ ! -e "$FAKE/full" ] || { echo "mkdir: Disc quota exceeded" >&2; exit 1; }\nexec %s "$@"' % real
        with mock.patch.object(tw.nt, 'SERVE_FAKES', dict(tw.nt.SERVE_FAKES, mkdir=mkdir)):
            super().setUp()

    def deadman(self):
        return int((self.vol / 'deadman.pid').read_text())

    def test_a_watcher_without_a_dead_man(self):
        """W7: the dead-man is what ends the volume when the watcher cannot. If it died, nobody says so, and
        the watcher gives heartbeats that nobody reads. `start` does not ask for it either."""
        self.started()
        os.kill(self.deadman(), signal.SIGKILL)
        self.assertIsNotNone(self.failed_within(tw.DEADMAN + 4), 'the dead-man is dead, and the canary goes on')

    def test_the_dead_man_on_a_full_dataset(self):
        """W8: the watcher's files, the heartbeat and the dead-man's lock lie on one dataset, the canary's own, with its quota.
        When it is full, mkdir fails: the watcher gives no heartbeat, and the dead-man cannot take its lock and looks at nothing."""
        pid = self.started()
        time.sleep(1.5)
        (self.r.fake / 'full').touch()
        os.kill(pid, signal.SIGKILL)
        took = self.failed_within(tw.DEADMAN + 5)
        (self.r.fake / 'full').unlink()
        self.assertIsNotNone(took, 'the watcher is dead, the dataset is full, and the dead-man did nothing')

    def test_a_lock_of_the_volume_that_nobody_holds(self):
        """W8: a call of nfs7-serve.sh hangs with the volume's lock, or was killed before it wrote its PID there. `fail` gives up, the watcher ends with "the dead-man
        acts", and the dead-man looks at nothing while the lock is there: a canary beyond its limit goes on."""
        self.started()
        time.sleep(1.5)
        while True:  # (vk5 cures: the dead-man's own tick holds the lock for a moment; the test's mkdir met it)
            try:
                (self.vol / 'lock').mkdir()
                break
            except FileExistsError:
                time.sleep(0.01)
        self.addCleanup(lambda: (self.vol / 'lock').exists() and os.rmdir(self.vol / 'lock'))
        (self.r.fake / 'used').write_text('%d\n' % (3 << 30))
        took = self.failed_within(75)
        self.assertTrue((self.w / 'ended').exists(), 'the watcher did not see the limit')
        self.assertIsNotNone(took, 'over the limit, and nothing ended the volume')

    def test_two_writers_of_the_heartbeat(self):
        """W9: both write heartbeat.new. While the first is between its write and its rename, the second
        empties the same file: the rename puts an empty heartbeat in place, and the dead-man reads 0."""
        for name, wait in (('slow-mv', 'mv'), ('slow-date', 'date')):
            d = self.r.tmp / name
            d.mkdir()
            real = shutil.which(wait, path='%s:/usr/bin:/bin' % self.r.bin)
            (d / wait).write_text('#!/bin/sh\n/bin/sleep 1\nexec %s "$@"\n' % real)
            (d / wait).chmod(0o755)

        def beat(first):
            env = dict(self.env, PATH='%s:%s' % (self.r.tmp / first, self.env['PATH']))
            return subprocess.Popen(['dash', str(self.rundir / 'bin/nfs7-serve.sh'), 'heartbeat', '--run', tw.RUN, '--name', tw.NAME, '--apply'],
                                    env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        writers = [beat('slow-mv')]
        time.sleep(0.5)
        writers.append(beat('slow-date'))
        seen, until = set(), time.time() + 3
        while time.time() < until:
            seen.add((self.vol / 'heartbeat').read_text())
            time.sleep(0.01)
        codes = [w.wait() for w in writers]
        self.assertNotIn('', seen)
        self.assertEqual(codes, [0, 0])


for _name in [n for n in dir(tw.Real) if n.startswith('test_')]:
    setattr(DeadMan, _name, None)


class Evaluator(second.Rig):
    """E8 to E15 again, with new cases."""

    def daemons(self, of):
        """The watcher's lines with the daemon that OF(seconds after T0) names, or None to leave it."""
        def fn(t, r):
            n = of(t)
            if n is not None:
                r.update(daemon_pid=5000 + n, daemon_started='Thu Dec 24 0%d:21:00 2026' % n)
        self.rows(fn)

    def test_the_outputs_of_two_lifetimes_exchanged(self):
        a, b = (self.ev / 'workload' / ('paced-0%d.out' % i) for i in (1, 2))
        x, y = a.read_text(), b.read_text()
        a.write_text(y)
        b.write_text(x)
        self.seal()
        self.not_pass()

    def test_an_outage_after_the_limit_of_a_failure_without_its_record(self):
        """The driver died in F1: an intent, no result, no record. 300 s from the intent are not judged, the rest is."""
        (self.ev / 'failures' / 'F1.json').unlink()
        f1 = te.STEP_AT['F1']
        self.put('journal', te.journal(ce.STEPS[:6]) + '%s intent F1\n' % te.iso(f1), seal=False)
        self.rows(lambda t, r: r.update(serving=not f1 < t < f1 + 290))
        self.assertFalse(any('not serving' in x for x in self.reasons(self.verdict(), 'fail')))
        self.rows(lambda t, r: r.update(serving=not f1 < t < f1 + 600))
        self.assertTrue(any('not serving' in x for x in self.reasons(self.verdict(), 'fail')))

    def test_a_joined_line_of_a_full_disk(self):
        """A line cut by a full disk, and the next one written right behind it."""
        self.lines_of('watcher/minutes.jsonl', lambda x: x[:50] + [x[50][:80] + x[51]] + x[52:])
        self.not_pass()

    @gap
    def test_the_lines_that_were_not_read_are_counted_together(self):
        """W15: one in fifty is counted for each of 12 values alone: a fifth of all lines may be without a heartbeat."""
        keys = [k for k in ce.MINUTE_KEYS if k not in ('at', 'heartbeat')]
        n = [0]

        def fn(t, r):
            k = n[0] % 60
            n[0] += 1
            if k % 4 == 0 and k // 4 < len(keys):
                r[keys[k // 4]], r['heartbeat'] = None, False
        self.rows(fn)
        self.not_pass()

    @gap
    def test_a_new_daemon_in_f2(self):
        """W10: F2 only cuts the network. The record says daemon_restarted false; the lines show another daemon, and it is excused."""
        self.daemons(lambda t: 0 if t <= te.STEP_AT['F1'] else 1 if t <= te.STEP_AT['F2'] + 60 else 2 if t <= te.STEP_AT['F3'] else 3)
        self.not_pass()

    @gap
    def test_two_new_daemons_in_f1(self):
        """W10: the plan wants exactly one ended. The second one died by itself a minute after its start."""
        f1 = te.STEP_AT['F1']
        self.daemons(lambda t: 0 if t <= f1 else 1 if t <= f1 + 60 else 2 if t <= te.STEP_AT['F3'] else 3)
        self.not_pass()

    @gap
    def test_f1_and_no_new_daemon(self):
        """W10: the record tells of a killed daemon; every line has the same one. Nothing was tried."""
        self.daemons(lambda t: 0 if t <= te.STEP_AT['F3'] else 1)
        self.not_pass()

    @gap
    def test_a_loss_beside_the_reviewed_copies(self):
        """W11: any name in reviewed/ is known, also one that the plan does not have."""
        shutil.copy(self.ev / 'workload' / 'check-final.out', self.ev / 'reviewed' / 'check-final-1.out')
        self.tell('reviewed/check-final-1.out')
        self.not_pass()

    @gap
    def test_the_driver_s_log_of_another_run(self):
        """W11: driver.log names no run and is not in taken.list."""
        self.put('driver.log', 'canary-20250101-r9: start\nRESULT PASS canary-20250101-r9\n')
        self.not_pass()

    @gap
    def test_a_file_that_was_taken_and_is_not_there(self):
        """W11: taken.list has a line for a check that failed; the file was left out before the sums."""
        text = (self.ev / 'taken.list').read_text()
        first = text.splitlines()[0].split('  ')[0]
        self.put('taken.list', text + first + '  workload/check-final-1.out\n')
        self.not_pass()

    @gap
    def test_the_output_has_a_bound(self):
        """W12: 2 MiB of rubbish are a million reasons."""
        self.put('watcher/minutes.jsonl', 'x\n' * (1 << 20))
        self.assertLess(len(self.run_eval()[1]), 1 << 20)


if __name__ == '__main__':
    unittest.main()
