"""Second look of the independent review of task vk5 (CN7), at d7a67067: the cures of W1 to W15 attacked.
No host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_watch_review2.py' -v

A test marked expectedFailure states what should hold and does not yet; its
number (X1 to X9) is the condition's in REVIEW-vk5.md, "Second look".
"""
from pathlib import Path
import json
import os
import resource
import shutil
import signal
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


class OwnSignal(tw.Played):
    """SIGUSR1 by the watcher itself: whom can it reach?"""

    def refuse_and(self, sh):
        """`fail` does not come through, and SH happens meanwhile (it may take 60 s)."""
        (self.fake / 'fail-refused').touch()
        serve = self.rundir / 'bin/nfs7-serve.sh'
        text = serve.read_text()
        self.assertIn('\nfail) ', text)
        self.program(serve, text.replace('\nfail) ', '\nfail) [ -e "$FAKE/meanwhile" ] || { : >"$FAKE/meanwhile"; %s; }; ' % sh, 1))
        (self.fake / 'used').write_text('%d\n' % (3 << 30))

    @gap
    def test_a_foreign_process_with_the_same_lstart(self):
        """X1: the daemon died, its PID was used again an hour later, and the clock went back an hour: `lstart` is the
        same to the second, and that alone is enough for same_start. nfs7-serve.sh reads the command line before each
        signal; own_signal does not. On f3 the process may be anything, a bhyve too."""
        (self.fake / ('command-%d' % tw.PID)).write_text('bhyve: rocky (bhyve)\n')
        self.refuse_and('echo $(($(/bin/cat "$FAKE/boot") - 3600)) >"$FAKE/boot"')
        self.watch(100)
        self.assertEqual(self.kills(), [])

    def test_a_daemon_that_was_replaced_meanwhile(self):
        """The driver's restart held the lock: the old PID is gone, or another process has it. Only the new daemon of the run gets a signal."""
        new = tw.PID + 7
        for old in ('', 'Thu Dec 24 00:30:05 2026\n'):
            with self.subTest(old=old):
                self.setUp()
                (self.fake / ('lstart-%d' % new)).write_text('Thu Dec 24 00:30:06 2026\n')
                (self.fake / 'next').write_text(self.status_text(pid=new, life='life-2'))
                (self.fake / 'old').write_text(old)
                self.refuse_and('/bin/cp "$FAKE/old" "$FAKE/lstart-%d"; /bin/cp "$FAKE/next" "$FAKE/status"; echo 2 >"%s/current"' % (tw.PID, self.vol))
                self.watch(100)
                self.assertEqual({k for k, _ in self.kills()}, {'-USR1 %d' % new}, self.log())

    def test_a_refuse_all_server_that_took_the_place(self):
        (self.fake / 'next').write_text(self.status_text(pid=tw.PID, life='life-2', mode='refuse-all'))
        self.refuse_and('/bin/cp "$FAKE/next" "$FAKE/status"; : >"$FAKE/lstart-%d"' % tw.PID)
        self.watch(100)
        self.assertEqual(self.kills(), [])


class Guard(tw.Played):
    @gap
    def test_a_heartbeat_of_a_time_to_come(self):
        """X2: the watcher died, the clock went back 900 s, a new watcher starts, the daemon does not answer. The file says
        900 s from now: the dead-man waits 1020 s, and since W5 the watcher takes it for a fresh one too."""
        (self.vol / 'heartbeat').write_text('%d\n' % (tw.START + 900))
        (self.fake / 'hang-status').touch()
        self.watch(500)
        self.assertIn('no heartbeat for', self.ended())

    def test_a_heartbeat_that_goes_stale(self):
        """The driver gave the last one 100 s after the start: the end comes 120 s after that one, not later."""
        self.status(serving=False)
        self.at(100, '/bin/cat "$FAKE/clock" >"%s/heartbeat"' % self.vol)
        self.watch(600)
        self.assertIn('no heartbeat for', self.ended())
        self.assertLessEqual(self.fails()[0], 240)

    @gap
    def test_a_dead_man_that_hangs_with_the_lock(self):
        """X3: the dead-man itself hangs in a look, with the volume's lock (`jls` and `nfs-status` have no limit there).
        A lock of the dead-man is left out of BLIND, and `ps` shows it alive."""
        (self.vol / 'lock').mkdir()
        (self.vol / 'lock/pid').write_text((self.vol / 'deadman.pid').read_text())
        self.watch(1500)
        self.assertNotEqual(self.ended(), '')

    @gap
    def test_status_tells_a_person_that_nobody_guards(self):
        """X4: the watcher is dead, the volume's lock is held for good. `status` says only that the watcher died."""
        (self.vol / 'lock').mkdir()
        (self.vol / 'lock/pid').write_text('1\n')
        (self.w / 'lock').mkdir()
        (self.w / 'lock/owner').write_text('%d|5|Thu Dec 24 00:00:00 2026\n' % (tw.PID + 9))
        out = self.act('status').stdout
        self.assertIn('WATCHER died', out)
        self.assertRegex(out, r'(?m)^(LOCK|DEADMAN|GUARD).*lock')


class Whole(second.Rig):
    def runTest(self):
        pass


def whole(test):
    """A good evidence of its own for TEST."""
    class One(Whole):
        pass
    One.setUpClass()
    test.addCleanup(One.doClassCleanups)
    ev = One()
    test.addCleanup(ev.doCleanups)
    ev.setUp()
    return ev


class HealthyLines(tw.Played):
    """The watcher's own lines of a healthy run with one reading that failed, given to the evaluator."""

    def fails_of(self, name, needle, at):
        real = (self.bin / name).read_text()
        body = 'case "$*" in *%s*) [ ! -e "$FAKE/once" ] || { /bin/rm "$FAKE/once"; exit 1; } ;; esac\n' % needle
        self.program(self.bin / name, real.replace('#!/bin/sh\n', '#!/bin/sh\n' + body, 1))
        self.at(at, ': >"$FAKE/once"')
        self.watch(200)
        self.assertEqual((self.fails(), self.ended()), ([], ''))
        ev = whole(self)
        mine = {}
        for r in self.rows():
            if not r['heartbeat']:
                mine = r
        lines = [json.loads(x) for x in (ev.ev / 'watcher/minutes.jsonl').read_text().splitlines()]
        for r in lines[:-1]:
            if mine and r['at'] == te.iso(te.STEP_AT['F1'] - 600):
                r['heartbeat'] = False
                r.update({k: None for k, v in mine.items() if v is None})
        ev.put('watcher/minutes.jsonl', ''.join(te.dump(r) for r in lines))
        return [x for x in ev.reasons(ev.verdict(), 'fail') if 'heartbeat' in x]

    @gap
    def test_the_time_since_boot(self):
        """X5: the look's own sysctl failed once: heartbeat false, every value there: FAIL of a healthy run."""
        self.assertEqual(self.fails_of('sysctl', 'boottime', 60), [])

    @gap
    def test_the_dead_man_not_seen_once(self):
        """X5: ps failed once for the dead-man: the same."""
        self.assertEqual(self.fails_of('ps', 'command=', 60), [])

    def test_the_swap(self):
        """Another value is null in the line, and that is no FAIL."""
        self.assertEqual(self.fails_of('swapinfo', '-k', 60), [])


class Evidence(second.Rig):
    @gap
    def test_an_end_file_of_an_early_time_hides_no_line(self):
        """X6: watcher/ended says a time an hour before the last lines. Sixty lines without a heartbeat after it are excused;
        a watcher that ended writes no line after its end. Never PASS, but a FAIL becomes INCONCLUSIVE."""
        t = te.STEP_AT['F1'] - 4000
        (self.ev / 'watcher/ended').write_text('%s host: swap 1700000000 of 2147483648 bytes in use, 75%% or more\n' % te.iso(t))
        self.rows(lambda at, r: r.update(heartbeat=not t < at < t + 3600))
        self.assertTrue([x for x in self.reasons(self.verdict(), 'fail') if 'heartbeat' in x])

    def test_a_second_daemon_and_no_record_that_can_be_used(self):
        for name in ('F1', 'F2', 'F3'):
            for text in (None, '{}\n'):
                with self.subTest(name=name, text=text):
                    self.setUp()
                    f = self.ev / 'failures' / (name + '.json')
                    f.unlink()
                    if text:
                        f.write_text(text)
                    first = te.STEP_AT[name]
                    self.rows(lambda at, r: r.update(daemon_pid=9000 + (at // 60) % 2) if first < at < first + 200 else None)
                    self.not_pass()

    def test_two_failures_do_not_lend_their_daemons(self):
        """None in F1 and two in F3 make the planned sum."""
        f1, f3 = te.STEP_AT['F1'], te.STEP_AT['F3']
        self.rows(lambda at, r: r.update(daemon_pid=1 if at <= f3 else 2 if at < f3 + 602 else 3, daemon_started='x'))
        self.not_pass()
        self.assertGreater(f3, f1)


class DeadMan(tw.Real):
    """With the real nfs7-serve.sh and its dead-man at 6 s. The author's tests are not run again."""

    def setUp(self):
        real = shutil.which('mkdir', path='/usr/bin:/bin')
        mkdir = '[ ! -e "$FAKE/full" ] || { echo "mkdir: Disc quota exceeded" >&2; exit 1; }\nexec %s "$@"' % real
        with mock.patch.object(tw.nt, 'SERVE_FAKES', dict(tw.nt.SERVE_FAKES, mkdir=mkdir)):
            super().setUp()
        self.addCleanup(lambda: (self.r.fake / 'full').unlink(missing_ok=True))

    def full(self):
        """No directory can be made below the volume any more, and nobody holds the lock."""
        (self.r.fake / 'full').touch()
        until = time.time() + 5
        while (self.vol / 'lock').exists() and time.time() < until:
            time.sleep(0.01)
        self.assertFalse((self.vol / 'lock').exists())

    def beat(self):
        self.assertEqual(self.r.run('heartbeat', '--run', tw.RUN, '--name', tw.NAME, '--apply').returncode, 0)

    def deadman(self):
        return int((self.vol / 'deadman.pid').read_text())

    def test_a_healthy_daemon_with_a_heartbeat_on_a_full_dataset(self):
        self.full()
        until = time.time() + 2 * tw.DEADMAN
        while time.time() < until:
            self.beat()
            time.sleep(0.5)
        self.assertNotIn('USR1', self.log())

    def test_a_lock_that_is_held_on_a_full_dataset(self):
        """An action is at work: no tick beside it, however old the heartbeat is."""
        self.hold(os.getpid())
        (self.r.fake / 'full').touch()
        self.assertIsNone(self.failed_within(tw.DEADMAN + 3))

    def hold(self, pid):
        until = time.time() + 5
        while time.time() < until:
            try:
                (self.vol / 'lock').mkdir()
                break
            except FileExistsError:
                time.sleep(0.005)
        (self.vol / 'lock/pid').write_text('%d\n' % pid)
        self.addCleanup(shutil.rmtree, self.vol / 'lock', True)

    @gap
    def test_a_released_volume_on_a_full_dataset(self):
        """X7: `release` made deadman.stop, and the disk is full before the next tick. The tick without the lock does not look
        for deadman.stop: the healthy daemon that the dead-man had to leave alone gets SIGUSR1."""
        self.beat()
        self.full()
        for name in ('released', 'deadman.stop'):
            (self.vol / name).touch()
        self.assertIsNone(self.failed_within(tw.DEADMAN + 4), 'a released, healthy daemon was failed')

    @gap
    def test_refuse_all_that_cannot_be_started(self):
        """X8: no daemon, and the disk is full: `launch` goes on although mkdir failed (set -e does not hold behind ||):
        `current` names a lifetime that does not exist, and nobody finds the one that ran."""
        self.beat()
        self.full()
        os.kill(int((self.vol / 'life-1/server.pid').read_text()), signal.SIGKILL)
        time.sleep(tw.DEADMAN + 4)
        current = (self.vol / 'current').read_text().strip()
        self.assertTrue((self.vol / ('life-' + current)).is_dir(), 'current is %r, there is %s' % (current, sorted(p.name for p in self.vol.glob('life-*'))))

    @gap
    def test_a_disk_that_takes_directories_and_no_bytes(self):
        """X9: at the edge of the quota mkdir passes and the PID cannot be written. The dead-man's own `unlock` does not know its lock
        then and leaves it: a lock without a PID, and the dead-man is blind from its first tick on."""
        os.kill(self.deadman(), signal.SIGTERM)
        until = time.time() + 5
        while tw.alive(self.deadman()) and time.time() < until:
            time.sleep(0.05)
        self.assertFalse((self.vol / 'lock').exists())

        def no_bytes():
            signal.signal(signal.SIGXFSZ, signal.SIG_IGN)
            resource.setrlimit(resource.RLIMIT_FSIZE, (0, 0))
        self.beat()
        p = subprocess.Popen(['dash', str(self.rundir / 'bin/nfs7-serve.sh'), 'deadman', '--run', tw.RUN, '--name', tw.NAME, '--apply'],
                             env=self.env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, preexec_fn=no_bytes)
        self.addCleanup(p.wait)
        self.addCleanup(p.kill)
        self.addCleanup(shutil.rmtree, self.vol / 'lock', True)
        self.assertIsNotNone(self.failed_within(tw.DEADMAN + 4), 'the lock is %s, PID %r' % (
            (self.vol / 'lock').exists(), (self.vol / 'lock/pid').read_text() if (self.vol / 'lock/pid').exists() else None))

    @gap
    def test_a_lock_of_a_dead_process_on_a_full_dataset(self):
        """X9: the lock of an action that was killed. Taking it away needs lock.break, a directory: it cannot be made, and the dead-man
        skips every tick."""
        p = subprocess.Popen(['true'])
        p.wait()
        self.beat()
        self.full()
        os.mkdir(self.vol / 'lock')
        (self.vol / 'lock/pid').write_text('%d\n' % p.pid)
        self.addCleanup(shutil.rmtree, self.vol / 'lock', True)
        self.assertIsNotNone(self.failed_within(tw.DEADMAN + 4))

    @gap
    def test_the_jail_is_gone_and_nothing_can_be_written(self):
        """X8: `: >file` that fails ends a POSIX shell, `|| true` or not: the dead-man dies. (deadman.fired was changed to `touch`
        for that; jail-gone was not.) When the jail is back nobody guards it."""
        pid = self.deadman()
        (self.vol / 'jail-gone').symlink_to(self.vol / 'no-such-directory/x')
        (self.r.bin / 'jls').write_text('#!/bin/sh\nexit 1\n')
        time.sleep(2)
        self.assertTrue(tw.alive(pid), 'the dead-man died')

    def test_the_driver_s_end_finds_a_lock_that_is_held(self):
        """`stop` waits, touches nothing and says what to look at."""
        self.hold(os.getpid())
        self.r.text = self.r.text.replace('\nLOCK_S=\n', '\nLOCK_S=1\n')
        self.assertIn('\nLOCK_S=1\n', self.r.text)
        p = self.r.run('stop', '--run', tw.RUN, '--name', tw.NAME, '--pin', 'clear', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('not removed: inspect it', p.stderr)
        self.assertNotIn('TERM', self.log())


for _name in [n for n in dir(tw.Real) if n.startswith('test_')]:
    setattr(DeadMan, _name, None)


if __name__ == '__main__':
    unittest.main()
