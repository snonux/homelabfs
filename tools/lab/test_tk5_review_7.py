"""Review 7 of tk5 (REVIEW-tk5-watcher.md, part 3, at 2234b6c5): attacks on the cure of S1 to S7 in look.

The rigs are those of test_tk5_review_6.py: Real runs the driver over the real nfs7-serve.sh and canary-watch.sh, Readings
plays both tools. A test of a finding asserts what is WANTED and is marked open_finding; HFS_SHOW=1 makes the open ones say why.

    python3 -B -m unittest discover -s tools/lab -p 'test_tk5_review_7.py' -v
"""
import fcntl
import subprocess
import time
import unittest

import test_canary_steps as cs
import test_canary_watch as tw
import test_canary_watchsteps as ws
from test_canary_review_seam import open_finding
from test_canary_watchsteps import RUN, VOL
from test_tk5_review_6 import NOBODY, Readings as Readings6, Real


def setUpModule():
    cs.setUpModule()


class Blind(Real):
    """A ps on f3 that gives no answer for longer than one reading."""

    def blind(self, action):
        """No ps of the driver's own calls of ACTION (of both tools) answers while $T/blind is there; the watcher's and the dead-man's do."""
        real = (self.t / 'realbin/ps').read_text()
        (self.t / 'realbin/ps').write_text(real.replace(
            '#!/bin/sh\n', '#!/bin/sh\nif [ -e "%s/blind" ]; then case "$(tr "\\0" " " </proc/$PPID/cmdline)" in *"-s -- %s "*) exit 1 ;; esac; fi\n' % (self.t, action), 1))
        (self.t / 'blind').touch()

    @open_finding
    def test_U1_a_ps_that_stays_without_an_answer_is_no_dead_daemon(self):
        """The same readings say `WATCHER not known` and `DEADMAN not read`: the driver knows that ps gave no answer, and says DEAD."""
        self.begun()
        self.blind('status')
        p = self.act('look', '--apply')
        self.assertIn('WATCHER not known', p.stdout)
        self.assertIn('DEADMAN not read', p.stdout)
        self.assertTrue(tw.alive(self.daemon_pid()) and tw.alive(self.watcher_pid()) and tw.alive(self.deadman_pid()))
        self.assertRegex(p.last, '^RESULT NOT KNOWN', 'daemon, watcher and dead-man live, and cleanup is named as the one command')

    def test_after_not_ended_the_next_look_ends_it(self):
        """S4: nobody guards, fail is blind once: NOT ENDED is said with nobody guards and the command; the same command then ends it."""
        self.begun()
        self.gone(self.watcher_pid(), self.deadman_pid())
        self.blind('fail')
        for _ in range(2):
            p = self.act('look', '--apply')
            self.assertRegex(p.last, r'^RESULT NOT ENDED look: nobody guards .*no signal was sent .*At once again: \S+ look .* --apply$')
            self.assertEqual((p.returncode, self.got('USR1')), (1, []))
        (self.t / 'blind').unlink()
        p = self.act('look', '--apply')
        self.assertRegex(p.last, '^RESULT END IT look: nobody guards .*The volume was ended')
        self.assertEqual(self.got('USR1'), ['USR1 %d' % self.daemon_pid()])
        self.assertEqual(self.act('cleanup', '--apply').last[:19], 'RESULT KEPT cleanup')

    def test_cleanup_ends_it_after_not_ended(self):
        self.begun()
        self.gone(self.watcher_pid(), self.deadman_pid())
        self.blind('fail')
        self.assertRegex(self.act('look', '--apply').last, '^RESULT NOT ENDED')
        daemon = self.daemon_pid()
        self.assertEqual(self.act('cleanup', '--apply').last[:19], 'RESULT KEPT cleanup')
        self.assertFalse(tw.alive(daemon))

    def test_a_heartbeat_ahead_does_not_hide_a_dead_watcher(self):
        """S5: 4 s ahead is fresh; with the watcher gone it is still END IT."""
        self.begun()
        self.gone(self.watcher_pid())
        (self.f3(VOL) / 'heartbeat').write_text('%d\n' % (time.time() + 4))
        self.assertRegex(self.act('look').last, '^RESULT END IT look: the watcher does not run')


class Order(Readings6):
    """look_settled with three readings of every kind."""
    DEADMAN_GONE = {'DEADMAN': 'not seen (deadman.pid: 419900)', 'GUARD': 'the watcher; NO dead-man behind it'}
    NOBODY = {'WATCHER': 'no', 'DEADMAN': 'not seen (deadman.pid: none)', 'GUARD': NOBODY}

    def test_nobody_guards_in_any_two_of_three(self):
        for i, texts in enumerate(((self.NOBODY, self.NOBODY), (self.NOBODY, self.UNREAD, self.NOBODY), (self.UNREAD, self.NOBODY, self.NOBODY))):
            with self.subTest(i):
                if i:
                    self.back('planned')
                    (self.t / 'bin/ssh').write_text(ws.HOSTS)
                self.assertEqual(self.ends(*texts)[:2], (True, len(texts)))

    def dies(self, *nth):
        """`ALIVE no` in the readings NTH, though the daemon lives (its ps gave no answer)."""
        text = (self.t / 'bin/ssh').read_text()
        old = "    alive = os.path.exists(vol + '/alive')\n"
        self.assertIn(old, text)
        (self.t / 'bin/ssh').write_text(text.replace(old, old + "    if words[0] == 'status' and os.path.exists(T + '/dies') and len([l for l in open(T + '/steps') if l.startswith('status\\t')]) in %r:\n        alive = False\n" % (nth,), 1))
        (self.t / 'dies').touch()

    def test_nobody_guards_and_a_dead_reading_between(self):
        """end, dead, end: END IT. end, dead, dead: DEAD. Only a third unread one is NOT KNOWN, and the next look starts anew."""
        self.watched()
        self.save('watched')
        ssh = (self.t / 'bin/ssh').read_text()
        for nth, third, want in (((2,), self.NOBODY, 'END IT'), ((2, 3), self.NOBODY, 'DEAD'), ((1,), self.NOBODY, 'END IT'), ((2,), self.UNREAD, 'NOT KNOWN')):
            with self.subTest(want, nth=nth):
                self.back('watched')
                (self.t / 'bin/ssh').write_text(ssh)
                self.dies(*nth)
                self.readings(self.NOBODY, self.NOBODY, third)
                p = self.act('look', '--apply')
                self.assertRegex(p.last, '^RESULT %s look' % want)
                if want == 'NOT KNOWN':
                    (self.t / 'dies').unlink()
                    self.assertRegex(self.act('look', '--apply').last, '^RESULT END IT look')

    @open_finding
    def test_U2_two_different_things_each_missing_once(self):
        """The table: "a second reading says the same". A heartbeat not read once and a dead-man not seen once are not the same."""
        ended, n, last = self.ends({'HEARTBEAT': 'not readable'}, self.DEADMAN_GONE, {})
        self.assertEqual((ended, n), (False, 3), last)

    @open_finding
    def test_U3_the_end_was_written_the_daemon_hangs_and_nobody_is_left(self):
        """`ended` is written before the first try. The watcher killed there, no dead-man, a daemon that hangs: NOT KNOWN each time."""
        self.watched()
        ssh = (self.t / 'bin/ssh').read_text()
        (self.t / 'bin/ssh').write_text(ssh.replace('"serving":%s,"domain_closed":false,', '"x":%s,'))
        self.status(WATCHER='died (its lock is left)', DEADMAN='not seen (deadman.pid: none)', ENDED='2026-12-25T10:00:00Z the daemon gave no answer',
                    GUARD='none needed: the watcher ended the volume')
        p = self.act('look', '--apply')
        self.assertRegex(p.last, '^RESULT END IT look')


class Lock(ws.Rig):
    """look --apply holds the lab's lock for all its readings."""

    def hold(self):
        """The first watcher-status of a look waits for $T/go, as a call to a host that does not answer."""
        text = (self.t / 'bin/ssh').read_text()
        old = "lock = os.environ['HOME']"
        (self.t / 'bin/ssh').write_text(text.replace(old, "if key == 'watch-status' and os.path.exists(T + '/slow'):\n    os.unlink(T + '/slow')\n    open(T + '/waits', 'w').close()\n"
                                                     "    end = time.time() + 60\n    while not os.path.exists(T + '/go') and time.time() < end:\n        time.sleep(0.05)\n" + old, 1))
        (self.t / 'slow').touch()

    def driver(self, *args, **env):
        return subprocess.Popen(['bash', str(self.repo / 'tools/lab/canary-window.sh'), args[0], '--run', RUN, '--evidence', str(self.e), *args[1:]],
                                env=dict(self.env, **env), stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)

    def wait(self, what):
        end = time.time() + 60
        while not what():
            self.assertLess(time.time(), end)
            time.sleep(0.02)

    def is_free(self):
        with self.lock.open() as f:
            try:
                fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
                return True
            except OSError:
                return False

    def test_what_a_slow_look_keeps_away(self):
        """cleanup and unwatch are refused before any call; a second look --apply ends the volume all the same; the lock's text stays."""
        self.watched()
        self.status(WATCHER='no', DEADMAN='not seen (deadman.pid: none)', GUARD=NOBODY)
        text, journal = self.lock.read_bytes(), self.journal()
        self.hold()
        first = self.driver('look', '--apply')
        self.wait(lambda: (self.t / 'waits').exists())
        for action in ('cleanup', 'unwatch'):
            p = self.do(action, '--apply')
            self.assertEqual((p.returncode, self.serving(), self.journal()), (2, (True, True), journal), p.stdout + p.stderr)
            self.assertIn('another driver holds', p.stderr)
        p = self.do('look', '--apply')
        self.assertIn('look acts without it', p.stdout)
        self.assertRegex(p.stdout.splitlines()[-1], '^RESULT END IT look: nobody guards .*The volume was ended')
        (self.t / 'go').touch()
        first.communicate(timeout=60)
        self.assertEqual(self.lock.read_bytes(), text)
        self.assertTrue(self.is_free())
        self.kept()

    def test_look_is_killed(self):
        """In its call and in its pause: what it left running holds the lock only until that ends by itself."""
        self.watched()
        self.save('watched')
        ssh = (self.t / 'bin/ssh').read_text()
        self.hold()
        p = self.driver('look', '--apply')
        self.wait(lambda: (self.t / 'waits').exists())
        p.kill()
        p.wait()
        self.assertFalse(self.is_free())  # its call to the host still runs, at most CALL_S
        self.assertEqual(self.do('cleanup', '--apply').returncode, 2)
        (self.t / 'go').touch()
        self.wait(self.is_free)
        self.kept('killed in a call')
        self.back('watched')
        (self.t / 'bin/ssh').write_text(ssh)
        self.status(WATCHER='no', GUARD='the dead-man only: the watcher does not run')
        p = self.driver('look', '--apply', CANARY_LOOK_S='3')
        while 'reading again' not in p.stdout.readline():
            pass
        p.kill()
        p.wait()
        t = time.time()
        self.wait(self.is_free)
        self.assertLess(time.time() - t, 4)
        self.assertFalse(self.f3(VOL + '/failed').exists())
        self.kept('killed in its pause')


class Limits(ws.Rig):
    """V1: guestgate.sh's serve gives status, heartbeat and fail LOOK_S seconds; canary-watchsteps.sh sets LOOK_S to its pause of 5 s."""

    def slow(self, key, seconds):
        """The call KEY takes SECONDS on f3; each call's limit (timeout's) goes to $T/limits."""
        text = (self.t / 'bin/ssh').read_text()
        old = "lock = os.environ['HOME']"
        (self.t / 'bin/ssh').write_text(text.replace(old, "open(T + '/limits', 'a').write('%%s %%s\\n' %% (key, open('/proc/%%d/cmdline' %% os.getppid()).read().split('\\0')[3]))\n"
                                                     "if key == %r:\n    time.sleep(%r)\n" % (key, seconds) + old, 1))

    @open_finding
    def test_V1_every_call_has_the_limit_that_the_driver_says(self):
        """As on the lab: CANARY_LOOK_S is not set. The text of a cut call says 180 s."""
        del self.env['CANARY_LOOK_S']
        self.prepared()
        self.slow('none', 0)
        self.assertEqual(self.act('watch', '--apply').returncode, 0)
        self.assertEqual(self.act('look').returncode, 0)
        self.status(WATCHER='no', DEADMAN='not seen (deadman.pid: none)', GUARD=NOBODY)
        self.act('look', '--apply')
        limits = {tuple(l.split()) for l in (self.t / 'limits').read_text().splitlines()}
        self.assertTrue({'start', 'status', 'heartbeat', 'fail'} <= {k for k, _ in limits}, limits)
        self.assertEqual({(k, n) for k, n in limits if int(n) < 30}, set())  # 30 s: what the watcher itself gives the same question

    @open_finding
    def test_V1_a_slow_status_does_not_end_the_canary_that_begins(self):
        self.prepared()
        self.slow('status', 2)
        p = self.act('watch', '--apply')
        self.assertRegex(p.last, '^RESULT PASS watch', 'the daemon lives and serves; its status took 2 s with a pause of 1 s set')

    @open_finding
    def test_V1_a_slow_status_does_not_leave_what_nobody_guards(self):
        self.watched()
        self.status(WATCHER='no', DEADMAN='not seen (deadman.pid: none)', GUARD=NOBODY)
        self.slow('status', 2)
        self.assertRegex(self.act('look', '--apply').last, '^RESULT END IT look: nobody guards .*The volume was ended')


for _name in dir(Readings6):  # these run in their own module
    if _name.startswith('test_'):
        setattr(Order, _name, None)
del Readings6, Real
if __name__ == '__main__':
    unittest.main()
