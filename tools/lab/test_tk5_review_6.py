"""Review 6 of tk5 (REVIEW-tk5-watcher.md, part 2, at c46a1ee2): attacks on the cures of F0 to F11, over the REAL
nfs7-serve.sh and canary-watch.sh in the rig of test_canary_review_seam.py (fake: homelabfs, daemon(8), jail, zfs; no host).

A test of a finding asserts what is WANTED and is marked open_finding (expectedFailure) while it is open: cured, unittest
says "unexpected success" and the mark goes. HFS_SHOW=1 makes the open ones fail and say why.

    python3 -B -m unittest discover -s tools/lab -p 'test_tk5_review_6.py' -v
"""
import contextlib
import fcntl
import os
import shutil
import signal
import subprocess
import threading
import time
import unittest

import test_canary_steps as cs
import test_canary_watch as tw
import test_canary_watchsteps as ws
from test_canary_review_seam import DEADMAN, Seam, open_finding
from test_canary_watchsteps import RUN, VOL, W

HUP = 1 << (signal.SIGHUP - 1)
NOBODY = 'nobody: the watcher does not run and no dead-man is seen: end the canary by hand'


def setUpModule():
    cs.setUpModule()


def ignored(pid):
    with open('/proc/%d/status' % pid) as f:
        return int(next(l for l in f if l.startswith('SigIgn')).split()[1], 16)


class Real(Seam):
    def driver(self, *args, **env):
        return subprocess.Popen(['bash', str(self.repo / 'tools/lab/canary-window.sh'), args[0], '--run', RUN, '--evidence', str(self.e), *args[1:]],
                                env=dict(self.env, **env), stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)

    def gone(self, *pids):
        for pid in pids:
            try:
                os.kill(pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
        self.until(lambda: not any(tw.alive(p) for p in pids), 5)

    def life(self):
        return self.f3(VOL) / ('life-' + (self.f3(VOL) / 'current').read_text().strip())

    def daemon_now(self):
        return int((self.life() / 'server.pid').read_text())

    def deadman_lives(self):
        f = self.f3(VOL) / 'deadman.pid'
        return f.exists() and tw.alive(int(f.read_text()))

    def quiet_ps(self, asks, action):
        """The first `ps` of the driver's own call ACTION whose arguments have ASKS gives no answer."""
        real = (self.t / 'realbin/ps').read_text()
        quiet = ('#!/bin/sh\ncase " $* " in *"%s"*) case "$(tr "\\0" " " </proc/$PPID/cmdline)" in *"-s -- %s "*) ! mkdir "%s/one" 2>/dev/null || exit 1 ;; esac ;; esac\n'
                 % (asks, action, self.t))
        (self.t / 'realbin/ps').write_text(real.replace('#!/bin/sh\n', quiet, 1))

    def answer_lost(self):
        """The mode `answer` of the played kill: the call has its whole effect, and ssh ends with 255."""
        text = (self.t / 'bin/ssh').read_text()
        old = "if mode in ('lost', 'fail'):\n"
        self.assertIn(old, text)
        (self.t / 'bin/ssh').write_text(text.replace(old, "if mode == 'answer':\n    os.unlink(T + '/kill')\n    if os.fork() == 0:\n"
                                                     "        os.dup2(os.open('/dev/null', os.O_WRONLY), 1)\n        play()\n        os._exit(0)\n    os.wait()\n    sys.exit(255)\n" + old, 1))


class StartWithoutSsh(Real):
    """F4: whatever moment ssh goes, a daemon that lives has a dead-man."""

    def start(self):
        text = (self.f3(ws.RUNDIR) / 'bin/nfs7-serve.sh').read_text()
        env = {'PATH': '%s:/usr/bin:/bin:/usr/sbin:/sbin' % (self.t / 'realbin'), 'FAKE': str(self.fake), 'LC_ALL': 'C'}
        p = subprocess.Popen(['sh', '-s', '--', 'start', '--run', RUN, '--name', 'canary', '--apply'], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                             stderr=subprocess.STDOUT, env=env, start_new_session=True, preexec_fn=lambda: signal.signal(signal.SIGPIPE, signal.SIG_DFL))
        p.stdin.write(text.encode())
        p.stdin.close()
        return p

    def guarded(self, why):
        live = (self.f3(VOL) / 'current').exists() and tw.alive(self.daemon_now())
        self.assertTrue(not live or self.deadman_lives(), '%s: a daemon serves without a dead-man' % why)
        return live

    def test_the_pipe_closes_after_each_line(self):
        lives = []
        for n in range(6):
            p = self.start()
            for _ in range(n):
                p.stdout.readline()
            p.stdout.close()
            p.wait(timeout=60)
            time.sleep(0.2)
            lives.append(self.guarded('closed after %d lines' % n))
            r = self.tool('nfs7-serve.sh', 'stop', '--pin', 'clear', '--apply')
            self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
            self.until(lambda: not self.deadman_lives(), 5)
        self.assertTrue(lives[-1], lives)

    def test_a_hup_while_it_waits_and_who_inherits_what(self):
        p = self.start()
        while b'lifetime' not in p.stdout.readline():
            pass
        self.until(lambda: (self.f3(VOL) / 'life-1/server.pid').exists(), 5)
        self.until(lambda: ignored(p.pid) & HUP or p.poll() is not None, 5)
        os.killpg(p.pid, signal.SIGHUP)
        p.stdout.close()
        self.assertEqual(p.wait(timeout=60), 0)
        self.assertTrue(self.guarded('HUP'))
        deadman = self.deadman_pid()
        self.assertTrue(ignored(deadman) & HUP)  # PIPE: the fake daemon(8) is Python and gives it back
        self.assertEqual(ignored(self.daemon_now()) & HUP, 0, 'the daemon must not inherit it')
        # What the dead-man starts later inherits it: refuse-all with HUP ignored. Its TERM works, and `stop` ends both.
        self.gone(self.daemon_now())
        (self.f3(VOL) / 'heartbeat').write_text('0\n')
        self.until(lambda: self.life().name == 'life-2' and (self.life() / 'server.since').exists() or (self.life() / 'supervisor.since').exists(), 15)
        self.assertEqual(ignored(self.daemon_now()) & HUP, HUP)
        self.assertEqual(self.tool('nfs7-serve.sh', 'stop', '--pin', 'clear', '--apply').returncode, 0)
        self.until(lambda: not tw.alive(deadman), 5)
        self.assertFalse(tw.alive(self.daemon_now()))

    def test_the_dead_man_still_ends_by_term_and_frees_its_lock(self):
        self.start().communicate(timeout=60)
        deadman = self.deadman_pid()
        os.kill(deadman, signal.SIGTERM)
        self.until(lambda: not tw.alive(deadman), 5)
        self.assertFalse((self.f3(VOL) / 'lock').exists())


class LostCalls(Real):
    """ssh breaks at each call of watch and unwatch, before its effect (lost) and after it (answer), over the real tools."""

    def broken(self, action, call, mode):
        self.answer_lost()
        p = self.act(action, '--apply', kill='%s %s' % (call, mode))
        # A read that is lost is made again; a change that is lost never passes.
        read = call.split()[0] in ('status', 'watch-status', 'text-fetch', 'logs')
        self.assertEqual(p.last.startswith('RESULT PASS'), read, p.stdout)
        daemon = (self.f3(VOL) / 'current').exists() and tw.alive(self.daemon_now())
        self.assertTrue(not daemon or self.deadman_lives(), 'a daemon without a dead-man: ' + p.stdout)
        if action == 'watch' and not read:
            self.assertFalse(daemon, 'no daemon stays without its watcher: ' + p.stdout)
        elif action == 'unwatch' and not read:
            p = self.act('unwatch', '--apply')
            self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS unwatch'), p.stdout)
        p = self.act('cleanup', '--apply')
        if (self.f3(VOL) / 'current').exists():
            self.assertEqual((p.returncode, p.last[:19]), (1, 'RESULT KEPT cleanup'), p.stdout + p.stderr)
            self.assertFalse(tw.alive(self.daemon_now()))
        else:  # nothing began: all is undone, up to the program, whose hash is the fake's in this rig and not the plan's
            self.assertFalse(self.f3(VOL).exists())
            self.assertIn('STOP undo-f3-files', p.stdout)
        owner = self.f3(W) / 'lock/owner'
        self.assertFalse(owner.exists() and tw.alive(int(owner.read_text().split('|')[0])))
        self.assertEqual(self.got('USR1', 'QUIT'), [])


for _action, _calls in (('watch', ('start 1', 'status 1', 'heartbeat 1', 'watch-start 1', 'watch-status 1')),
                        ('unwatch', ('watch-stop 1', 'stop 1', 'watch-finish 1', 'text-fetch 1', 'logs 1'))):
    for _call in _calls:
        for _mode in ('lost', 'answer'):
            def _test(self, a=_action, c=_call, m=_mode):
                if a == 'unwatch':
                    self.begun()
                self.broken(a, c, m)
            setattr(LostCalls, 'test_%s_%s_%s' % (_action, _call[:-2].replace('-', '_'), _mode), _test)


class Look(Real):
    """What look says of a daemon that is dead, hung, or not read."""

    def test_S1_a_daemon_that_died_two_minutes_ago(self):
        """The dead-man puts a refuse-all server in its place: ALIVE yes, MODE refuse-all. look: NOT KNOWN, for ever."""
        self.begun()
        self.gone(self.daemon_pid())
        self.until(lambda: self.life().name == 'life-2' and (self.life() / 'supervisor.since').exists(), DEADMAN * 3)
        p = self.act('look', '--apply')
        self.assertIn('MODE refuse-all', p.stdout)
        self.assertRegex(p.last, '^RESULT (DEAD|ENDED|END IT) look', 'the canary is over, and look says: look again')

    def test_cleanup_ends_a_refuse_all_server(self):
        self.begun()
        self.gone(self.daemon_pid())
        self.until(lambda: self.life().name == 'life-2' and (self.life() / 'supervisor.since').exists(), DEADMAN * 3)
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19], tw.alive(self.daemon_now())), (1, 'RESULT KEPT cleanup', False), p.stdout)

    def test_S2_a_hung_daemon_that_nobody_guards(self):
        """No NFSSTATUS, no watcher, no dead-man: look says NOT KNOWN and "the dead-man acts by itself". c82e5a74 said END IT."""
        self.begun()
        self.gone(self.watcher_pid(), self.deadman_pid())
        (self.fake / 'status-mute').touch()
        p = self.act('look', '--apply')
        self.assertIn('GUARD nobody', p.stdout)
        self.assertRegex(p.last, '^RESULT END IT look')

    def test_S3_one_ps_without_an_answer_is_no_dead_daemon(self):
        """nfs7-serve.sh's `status` says ALIVE no when its ps gives no answer; look: DEAD, nothing to end, cleanup."""
        self.begun()
        self.quiet_ps(' -ww -p ', 'status')
        p = self.act('look')
        self.assertTrue((self.t / 'one').is_dir())
        self.assertTrue(tw.alive(self.daemon_pid()) and tw.alive(self.watcher_pid()))
        self.assertNotRegex(p.last, '^RESULT DEAD', 'a healthy canary is called dead, and its cleanup is the one command')

    def test_S4_one_ps_without_an_answer_is_no_ended_volume(self):
        """`fail` refuses "no live nfs-serve" for the same ps; the driver takes that for a good end."""
        self.begun()
        self.gone(self.watcher_pid(), self.deadman_pid())
        self.quiet_ps(' -ww -p ', 'fail')
        p = self.act('look', '--apply')
        self.assertTrue((self.t / 'one').is_dir())
        self.assertEqual((self.got('USR1'), tw.alive(self.daemon_pid())), ([], True))
        self.assertNotIn('The volume was ended', p.last, 'it serves, nobody guards it, and no signal was sent')

    @contextlib.contextmanager
    def heartbeat_ahead(self, seconds):
        """The heartbeat stays so far in the future until look has read it: written once, it was 0 s old for a look that
        came 4 s later on a loaded machine. Put in place by a rename, as the watcher does: nobody reads half of it."""
        beat, stop = self.f3(VOL) / 'heartbeat', threading.Event()

        def write():
            while True:
                new = beat.with_name('heartbeat.test')
                new.write_text('%d\n' % (time.time() + seconds))
                os.replace(new, beat)
                if stop.wait(0.2):
                    return
        writer = threading.Thread(target=write)
        writer.start()
        try:
            yield
        finally:
            stop.set()
            writer.join()

    def test_S5_a_clock_set_back_by_three_seconds(self):
        """The watcher takes up to 5 s (JUMP_S); look reads "-3 s old" as no heartbeat and ends the canary in one reading."""
        self.begun()
        os.kill(self.watcher_pid(), signal.SIGSTOP)  # so that its next heartbeat does not hide the moment
        with self.heartbeat_ahead(4):
            p = self.act('look', '--apply')
        os.kill(self.watcher_pid(), signal.SIGCONT)
        self.assertRegex(p.stdout, r'HEARTBEAT -\d s old')
        self.assertEqual(self.got('USR1'), [], p.last)

    def test_f3_restarts_between_two_readings(self):
        self.begun()
        daemon, watcher, deadman = self.daemon_pid(), self.watcher_pid(), self.deadman_pid()
        self.gone(watcher)
        look = self.driver('look', '--apply', CANARY_LOOK_S='4')
        self.until(lambda: len(list(self.e.glob('look-*/*daemon-status.txt'))) == 1, 60)
        self.gone(daemon, deadman)
        shutil.rmtree(self.f3(W) / 'lock', ignore_errors=True)
        (self.fake / 'boottime').write_text('{ sec = %d, usec = 0 } now\n' % time.time())
        (self.fake / 'boot').write_text('%d\n' % time.time())
        out = look.communicate(timeout=120)[0]
        self.assertRegex(out.splitlines()[-1], '^RESULT DEAD look')
        self.assertNotIn('intent end-volume', self.journal())

    def test_two_looks_end_one_volume(self):
        self.begun()
        self.gone(self.watcher_pid())
        both = [self.driver('look', '--apply') for _ in range(2)]
        for p in both:
            self.assertRegex(p.communicate(timeout=120)[0].splitlines()[-1], '^RESULT (END IT|NOT ENDED|ENDED) look')
        self.assertIn(len(self.got('USR1')), (1, 2))
        self.assertTrue(set(self.got('USR1')) == {'USR1 %d' % self.daemon_pid()})
        self.assertEqual(self.act('cleanup', '--apply').last[:19], 'RESULT KEPT cleanup')


class Readings(ws.Rig):
    """look_settled and look_free, with both tools played."""

    def readings(self, *texts):
        text = (self.t / 'bin/ssh').read_text()
        old = "        over = '%s/hoststate/f3/watch-status' % T\n"
        self.assertIn(old, text)
        for i, change in enumerate(texts):
            self.status(**change)
            (self.t / 'hoststate/f3/watch-status').rename(self.t / ('reading-%d' % i))
        (self.t / 'bin/ssh').write_text(text.replace(old, old + "        nth = len([l for l in open(T + '/steps') if l.startswith('watch-status\\t')]) - 1\n"
                                                     "        over = '%s/reading-%d' % (T, nth)\n", 1))

    MISSING = {'WATCHER': 'no', 'GUARD': 'the dead-man only: the watcher does not run'}
    UNREAD = {'WATCHER': 'not known (its lock is there)', 'GUARD': 'not known: ps gave no answer about the watcher or the dead-man: look again'}

    def ends(self, *texts):
        self.watched()
        self.readings(*texts)
        p = self.act('look', '--apply')
        return self.f3(VOL + '/failed').exists(), len([s for s in p.steps if s[0] == 'watch-status']), p.last

    def test_missing_unread_missing(self):
        self.assertEqual(self.ends(self.MISSING, self.UNREAD, self.MISSING)[:2], (True, 3))

    def test_missing_unread_good(self):
        self.assertEqual(self.ends(self.MISSING, self.UNREAD, {})[:2], (False, 3))

    def test_missing_unread_unread(self):
        self.assertEqual(self.ends(self.MISSING, self.UNREAD, self.UNREAD)[:2], (False, 3))

    def test_missing_good(self):
        self.assertEqual(self.ends(self.MISSING, {}, {})[:2], (False, 2))

    def test_S6_unread_then_missing_once(self):
        """The rule: a watcher must be missing in a second reading. After an unread first one the first `missing` ends it."""
        ended, n, last = self.ends(self.UNREAD, self.MISSING, {})
        self.assertEqual((ended, n), (False, 3), last)

    def test_S7_the_watch_ends_between_the_last_reading_and_the_lock(self):
        """look reads "no watcher" while watch starts it. Before look asks for the lock, watch passes and gives it back: look ends a healthy canary."""
        self.prepared()
        ssh = (self.t / 'bin/ssh').read_text()
        old = "lock = os.environ['HOME']"
        (self.t / 'bin/ssh').write_text(ssh.replace(old, r'''def hold(at, go):
    open(T + '/' + at, 'w').close()
    end = time.time() + 60
    while not os.path.exists(T + '/' + go) and time.time() < end:
        time.sleep(0.05)
if key == 'watch-start':
    hold('at-start', 'go-start')
if key == 'status' and os.path.exists(T + '/looks'):
    play()
    sys.stdout.flush()
    open(T + '/looks', 'a').write('x')
    if len(open(T + '/looks').read()) == 2:
        hold('at-look', 'go-look')
    sys.exit(0)
''' + old, 1))
        run = lambda *a: subprocess.Popen(['bash', str(self.repo / 'tools/lab/canary-window.sh'), a[0], '--run', RUN, '--evidence', str(self.e), '--apply'],
                                          env=self.env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        until = lambda f: next((True for _ in range(1200) if (self.t / f).exists() or time.sleep(0.05)), False)
        watch = run('watch')
        self.assertTrue(until('at-start'))
        (self.t / 'looks').touch()
        look = run('look')
        self.assertTrue(until('at-look'))
        (self.t / 'go-start').touch()
        out = watch.communicate(timeout=120)[0]
        self.assertRegex(out.splitlines()[-1], '^RESULT PASS watch')
        (self.t / 'go-look').touch()
        out = look.communicate(timeout=120)[0]
        self.assertFalse(self.f3(VOL + '/failed').exists(), 'watch had passed, its watcher guards, and look ended it: ' + out.splitlines()[-1])

    def test_who_counts_as_this_runs_watch(self):
        """Only its line, first, with a live process; another run whose name begins alike, or its line further down, does not."""
        self.watched()
        self.status(**dict(self.MISSING, GUARD=NOBODY))
        dead = subprocess.Popen(['true'])
        dead.wait()
        live = os.getpid()
        for line, busy in (('pid %d, %s watch since x, log y' % (live, RUN), True), ('pid %d, %s unwatch since x, log y' % (live, RUN), True),
                           ('pid %d, %s watch since x, log y' % (dead.pid, RUN), False), ('pid %d, %s0 watch since x, log y' % (live, RUN), False),
                           ('pid %d, fence-20261201-r1 window since x, log y\npid %d, %s watch since x, log y' % (live, live, RUN), False),
                           ('pid %d, %s cleanup since x, log y' % (live, RUN), False), ('', False)):
            with self.subTest(line):
                self.f3(VOL + '/failed').unlink(missing_ok=True)
                self.lock.write_text(line + '\n')
                with self.lock.open() as f:
                    fcntl.flock(f, fcntl.LOCK_EX)
                    p = self.do('look', '--apply')
                self.assertEqual((self.f3(VOL + '/failed').exists(), 'Nothing was done: a' in p.stdout), (not busy, busy), p.stdout + p.stderr)


class Again(ws.Rig):
    def test_ssh_breaks_at_each_read_before_the_daemon_starts(self):
        """still_true: a read that is lost starts nothing, begins nothing, and watch may run again."""
        self.prepared()
        self.save('prepared')
        for key in ('f3', 'rocky-iormesh'):
            with self.subTest(key):
                self.back('prepared')
                self.answer(key, '', 255)
                p = self.act('watch', '--apply')
                self.assertEqual((p.returncode, p.changing, 'intent daemon' in self.journal()), (1, [], False), p.stdout)
                self.good(key)
                self.assertEqual(self.act('watch', '--apply').returncode, 0)


if __name__ == '__main__':
    unittest.main()
