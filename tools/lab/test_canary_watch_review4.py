"""One more look of the independent review of task vk5 (CN7), at 70cd6a65: the cures of Y1 to Y7. No host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_watch_review4.py' -v

The marks of expected failures (Z1 to Z5 in REVIEW-vk5.md, "One more look") are
off since their cures on vk5-alive.
"""
from pathlib import Path
import os
import resource
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import test_canary_watch as tw  # noqa: E402
import test_canary_watch_review3 as third  # noqa: E402

RUN, NAME, DAEMON, function = tw.RUN, tw.NAME, third.DAEMON, third.function
SERVE, WATCH = 'nfs7-serve.sh', 'canary-watch.sh'


class Proof(unittest.TestCase):
    """`proved` alone: ps is asked at 5000 s since boot, or between the two times of AT; the jail is 3, the user 0."""

    HEAD = third.Proof.HEAD.replace('now() { echo 6000; }', 'now() { read -r t <"$T/at"; sed -i 1d "$T/at"; echo $((t + 1000)); }') + 'READY_S=15 SLOW_S=30\n'

    def setUp(self):
        tw.need_sh(self)
        self.tmp = Path(tempfile.mkdtemp(prefix='canary-proof-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.tmp, True)

    def ask(self, tool, age, since='1000\n', launched=None, at=(5000, 5000), command=DAEMON, jid=3):
        self.assertIn('now() { read', self.HEAD)
        (self.tmp / 'ps').write_text('ME 1 9 0 0 sh\n777 1 %s %d 0 %s\n' % (age, jid, command))
        (self.tmp / 'at').write_text(''.join('%d\n' % t for t in at))
        for name, text in (('since', since), ('launched.since', launched)):
            (self.tmp / name).unlink(missing_ok=True)
            if text is not None:
                (self.tmp / name).write_text(text)
        text = (HERE / tool).read_text()
        names = ('mono', 'whole', 'proved') if tool == SERVE else ('number', 'mono', 'proved')
        call = 'proved 777 "$T/since"' if tool == SERVE else 'proved 777 "$(cat "$T/since" 2>/dev/null)"'
        p = subprocess.run([*tw.SH, '-c', self.HEAD + ''.join(function(text, n) for n in names) + 'if %s; then echo yes; else echo no; fi\n' % call],
                           env={'PATH': '/usr/bin:/bin', 'T': str(self.tmp)}, capture_output=True, text=True, timeout=20)
        self.assertIn(p.stdout, ('yes\n', 'no\n'), p.stderr)
        return p.stdout == 'yes\n'

    def test_the_launch_s_time_when_the_start_is_missing_or_empty(self):
        """The daemon began at 1000 + D; the launch wrote 1000: from 2 s before to 15 + 1 + 2 s after."""
        for since in (None, ''):
            for d, good in ((-3, False), (-2, True), (0, True), (18, True), (19, False), (600, False)):
                with self.subTest(since=since, d=d):
                    self.assertEqual(self.ask(SERVE, 4000 - d, since=since, launched='1000\n'), good)
        for launched in (None, '', 'soon\n', '1000\n1000\n', '-5\n', '9' * 16 + '\n'):
            self.assertFalse(self.ask(SERVE, 4000, since=None, launched=launched))
        self.assertFalse(self.ask(SERVE, 4000, since=None, launched='1000\n', jid=0))
        self.assertFalse(self.ask(SERVE, 4000, since=None, launched='1000\n', command='bhyve: rocky (bhyve)'))

    def test_the_launch_s_time_is_not_asked_when_a_start_is_written_down(self):
        for since in ('990\n', '1010\n', 'x\n', '\n', ' \n'):
            with self.subTest(since):
                self.assertFalse(self.ask(SERVE, 4000, since=since, launched='1000\n'))

    def test_the_two_readings_around_ps(self):
        """ps was asked at 5000 and answered at N; the age is of some moment between. A start that fits none of them is no proof."""
        for tool in (SERVE, WATCH):
            for after, age, good in ((5000, 4000, True), (5000, 4003, False), (5000, 3997, False), (5010, 4000, True), (5010, 4010, True), (5010, 4012, True),
                                     (5010, 4013, False), (5010, 3998, True), (5010, 3997, False), (5030, 4020, True), (5031, 4020, False), (4999, 4000, False)):
                with self.subTest(tool=tool, after=after, age=age):
                    self.assertEqual(self.ask(tool, age, at=(5000, after)), good)
            self.assertFalse(self.ask(tool, 4010, at=(5000, 5010), jid=0))

    def test_a_start_that_was_written_down_by_a_slow_ps(self):
        """Z3: at the start ps was asked at 1003 (the age is 3) and answered at 1008: 1008 - 3 is written down, 5 s late.
        Every later proof fails, for good: a wrong start is worse than none, which would go by launched.since."""
        text = (HERE / SERVE).read_text()
        (self.tmp / 'at').write_text('1003\n1008\n' * 12)
        body = self.HEAD.replace('ps() { sed "s/ME/$$/" "$T/ps"; }', 'ps() { read -r x <"$T/at"; sed -i 1d "$T/at"; echo 3; }') + 'SINCE_TRIES=5\nsleep() { :; }\n'
        p = subprocess.run([*tw.SH, '-c', body + ''.join(function(text, n) for n in ('mono', 'whole', 'record_since')) + 'record_since 777 "$T/since" || :\n'],
                           env={'PATH': '/usr/bin:/bin', 'T': str(self.tmp)}, capture_output=True, text=True, timeout=20)
        self.assertEqual(p.stderr, '')
        f = self.tmp / 'since'
        self.assertTrue(self.ask(SERVE, 4000, since=f.read_text() if f.exists() else None, launched='1000\n'))


class SlowStart(tw.Played):
    def test_the_first_look_with_a_slow_ps(self):
        """Z3: the watcher's own daemon.seen has the same: its first look had a ps of 5 s, all later ones are fast."""
        ps = self.bin / 'ps'
        ps.rename(self.bin / 'ps.fast')
        self.program(ps, '''#!/bin/sh
"${0%/*}/ps.fast" "$@"
r=$?
case "$*" in *lstart=*54242*) ! /bin/rm "$FAKE/slow-once" 2>/dev/null || echo $(($(/bin/cat "$FAKE/clock") + 5)) >"$FAKE/clock" ;; esac
exit $r
''')
        (self.fake / 'slow-once').touch()
        (self.fake / 'fail-refused').touch()
        self.at(40, 'echo 3221225472 >"$FAKE/used"')
        self.watch(200)
        self.assertFalse((self.fake / 'slow-once').exists())
        self.assertEqual({k for k, _ in self.kills()}, {'-USR1 %d' % tw.PID}, self.log())


class Dead(tw.Real):
    """The real nfs7-serve.sh, its dead-man at 6 s. The author's tests are not run again."""

    def setUp(self):
        super().setUp()
        ps = self.r.bin / 'ps'
        ps.write_text(ps.read_text().replace('#!/bin/sh\n', '''#!/bin/sh
case "$*" in
*jid=*) [ ! -e "$FAKE/no-proof" ] || exit 1 ;;
"-ww -p "*" -o command=")
	if [ -e "$FAKE/nth" ]; then
		echo x >>"$FAKE/count"
		[ "$(/usr/bin/wc -l <"$FAKE/count")" -ne "$(/bin/cat "$FAKE/nth")" ] || exit 1
	fi ;;
esac
''', 1))
        self.daemon = int((self.vol / 'life-1/server.pid').read_text())

    def call(self, action, *args):
        return self.r.run(action, '--run', RUN, '--name', NAME, '--apply', *args)

    def beat(self):
        self.assertEqual(self.call('heartbeat').returncode, 0)

    def said(self):
        f = self.rundir / 'watchdog.log'
        return f.read_text() if f.exists() else ''

    def tries(self):
        """The dead-man asks and gets no proof."""
        self.beat()
        (self.r.fake / 'no-proof').touch()
        until = time.time() + tw.DEADMAN + 6
        while 'NO SIGUSR1 was sent' not in self.said() and time.time() < until:
            time.sleep(0.05)
        self.assertIn('NO SIGUSR1 was sent', self.said())

    def test_no_proof_for_long_and_then_one_signal(self):
        self.tries()
        time.sleep(6)
        # It speaks again at its twelfth try. A machine where a program starts slowly needs more than
        # half a second for one try, so the tries are waited for, not a time. Twelve are a minute on the host:
        self.assertIn('\nPOLL_S=5\n', (HERE / SERVE).read_text())
        until = time.time() + 60
        while self.said().count('NO SIGUSR1 was sent') < 2 and time.time() < until:
            time.sleep(0.2)
        self.assertRegex(self.said(), r'NO SIGUSR1 was sent: .*\(try 12\)', 'it went on in silence')
        self.assertEqual((self.log().count('USR1'), self.log().count('QUIT')), (0, 0))
        self.assertFalse((self.vol / 'life-1/deadman.fired').exists())
        (self.r.fake / 'no-proof').unlink()
        self.assertIsNotNone(self.failed_within(5))
        time.sleep(4)
        self.assertEqual((self.log().count('USR1'), self.log().count('QUIT'), self.log().count('refuse-all')), (1, 0, 0))

    def ends_its_tries(self, how):
        self.tries()
        self.assertEqual(self.call(how).returncode, 0)
        time.sleep(1.5)
        (self.r.fake / 'no-proof').unlink()
        self.assertIsNone(self.failed_within(3))
        self.assertTrue(tw.alive(self.daemon))

    def test_a_release_ends_its_tries(self):
        self.ends_its_tries('release')

    def test_a_heartbeat_ends_its_tries(self):
        self.ends_its_tries('heartbeat')

    def test_a_stop_that_was_refused_does_not_end_them(self):
        self.tries()
        p = self.call('stop', '--pin', 'clear')
        self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
        self.assertFalse((self.vol / 'deadman.stop').exists())
        (self.r.fake / 'no-proof').unlink()
        self.assertIsNotNone(self.failed_within(5))

    def test_a_stop_ends_them(self):
        """The proof is back for the stop and gone again after it: nothing is launched, nothing is signalled."""
        self.tries()
        self.beat()
        (self.r.fake / 'no-proof').unlink()
        self.assertEqual(self.call('stop', '--pin', 'clear').returncode, 0)
        time.sleep(tw.DEADMAN + 2)
        self.assertEqual(((self.vol / 'current').read_text(), self.log().count('USR1')), ('1\n', 0))

    def test_the_second_time_without_a_heartbeat(self):
        """Z5: the count of tries is kept when a heartbeat comes again. The next time it does not say that the heartbeat is
        missing, and its first word on the missing proof can be 11 looks late."""
        self.tries()
        self.beat()
        time.sleep(tw.DEADMAN + 4)
        self.assertEqual(self.said().count('dead-man: no heartbeat for'), 2, self.said())

    def one_ps(self, nth):
        """Only the NTH `ps` of `alive` fails, once the heartbeat is old."""
        self.beat()
        (self.r.fake / 'nth').write_text('%d\n' % nth)
        time.sleep(tw.DEADMAN + 4)
        self.assertGreaterEqual((self.r.fake / 'count').read_text().count('x'), nth)
        self.assertNotIn('QUIT', self.log())
        self.assertFalse(tw.alive(self.daemon) and (self.vol / 'current').read_text() != '1\n', 'refuse-all beside a living daemon\n' + self.said())

    def test_one_ps_that_fails_at_the_first_question(self):
        self.one_ps(1)

    def test_one_ps_that_fails_at_the_second_question(self):
        """Z1: `alive` takes a ps that gave no answer for "no daemon": refuse-all beside the living daemon."""
        self.one_ps(2)

    def test_one_ps_that_fails_at_the_third_question(self):
        """Z1: the same in signal_daemon: `fail` refuses, which is taken for a daemon that hangs: SIGQUIT."""
        self.one_ps(3)

    def test_a_restart_whose_pid_could_not_be_written_down(self):
        """Z1: the new daemon runs, but server.pid could not be written (a full disk): not `live`, so refuse-all is launched over it."""
        real = shutil.which('mkdir', path='/usr/bin:/bin')
        mkdir = self.r.bin / 'mkdir'
        mkdir.write_text('#!/bin/sh\n%s "$@" || exit 1\ncase "$*" in */life-2) %s "$VOL2/server.pid" ;; esac\n'.replace('$VOL2', str(self.vol / 'life-2')) % (real, real))
        mkdir.chmod(0o755)
        self.beat()
        p = self.call('stop', '--pin', 'clear', '--restart')
        second = int(self.log().split('serve ')[2].split()[0])
        self.addCleanup(lambda: tw.alive(second) and os.kill(second, signal.SIGTERM))
        self.addCleanup(shutil.rmtree, self.vol / 'life-2/server.pid', True)
        self.assertTrue(tw.alive(second), self.log())
        self.assertFalse((self.vol / 'life-3').exists(), p.stdout + p.stderr)

    def test_a_stop_whose_ps_failed_once(self):
        """Z1: "no live lifetime", the port is still in use, rc 1; but deadman.stop is written: the daemon lives and nobody guards it."""
        self.beat()
        (self.r.fake / 'nth').write_text('1\n')
        p = self.call('stop', '--pin', 'clear')
        time.sleep(1)
        self.assertFalse(tw.alive(self.daemon) and (self.vol / 'deadman.stop').exists(), p.stdout + p.stderr)

    def test_a_healthy_daemon_on_a_full_disk(self):
        """Z2: SIGUSR1 was sent, and then the journal's line cannot be written: signal_daemon returns 1, the grace and the
        question to nfs-status are skipped, and SIGQUIT ends the daemon that answers. refuse-all cannot start on that disk: nobody answers the mount."""
        os.kill(int((self.vol / 'deadman.pid').read_text()), signal.SIGTERM)
        time.sleep(1)
        shutil.rmtree(self.vol / 'lock', True)

        def no_bytes():
            signal.signal(signal.SIGXFSZ, signal.SIG_IGN)
            resource.setrlimit(resource.RLIMIT_FSIZE, (0, 0))
        self.beat()
        p = subprocess.Popen([*tw.SH, str(self.rundir / 'bin/nfs7-serve.sh'), 'deadman', '--run', RUN, '--name', NAME, '--apply'],
                             env=self.env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, preexec_fn=no_bytes)
        self.addCleanup(p.wait)
        self.addCleanup(p.kill)
        self.assertIsNotNone(self.failed_within(tw.DEADMAN + 4))
        time.sleep(3)
        self.assertNotIn('QUIT', self.log())

    def test_a_restart_with_one_reading_of_the_time_since_boot_that_fails(self):
        """Z4: launch_names reads it once. A planned restart becomes refuse-all."""
        sysctl = self.r.bin / 'sysctl'
        sysctl.write_text(sysctl.read_text().replace('#!/bin/sh\n', '''#!/bin/sh
if [ -e "$FAKE/boot-nth" ]; then
	echo x >>"$FAKE/boot-count"
	[ "$(/usr/bin/wc -l <"$FAKE/boot-count")" -ne 3 ] || exit 1
fi
''', 1))
        self.beat()
        (self.r.fake / 'boot-nth').touch()  # 1 and 2 are the proof for SIGTERM
        p = self.call('stop', '--pin', 'clear', '--restart')
        self.assertEqual((p.returncode, (self.vol / ('life-%s/mode' % (self.vol / 'current').read_text().strip())).read_text()), (0, 'run\n'), p.stdout + p.stderr)

    def test_unlaunch_leaves_what_was_started(self):
        """life-2 is there: with a PID file, `launch` does not touch it. With other files only, it uses it, and when it cannot name it, leaves them."""
        self.assertEqual(self.call('stop', '--pin', 'clear').returncode, 0)
        two = self.vol / 'life-2'
        for name in ('server.pid', 'supervisor.pid'):
            two.mkdir()
            (two / name).write_text('')
            (two / 'mode').write_text('run\n')
            self.assertEqual(self.call('start').returncode, 1)
            self.assertEqual(((two / 'mode').read_text(), (two / name).exists(), (self.vol / 'current').read_text()), ('run\n', True, '1\n'))
            shutil.rmtree(two)
        two.mkdir()
        (two / 'server.err').write_text('a word\n')
        real = shutil.which('mv', path='/usr/bin:/bin')
        mv = self.r.bin / 'mv'
        mv.write_text('#!/bin/sh\ncase "$*" in *"/current") exit 1 ;; esac\nexec %s "$@"\n' % real)
        mv.chmod(0o755)
        self.assertEqual(self.call('start').returncode, 1)
        self.assertEqual(((two / 'server.err').read_text(), (self.vol / 'current').read_text()), ('a word\n', '1\n'))
        self.assertEqual(list(self.vol.glob('current.new*')), [])
        mv.unlink()
        self.assertEqual(self.call('start').returncode, 0)
        self.assertEqual((self.vol / 'current').read_text(), '2\n')


for _name in [n for n in dir(tw.Real) if n.startswith('test_')]:
    setattr(Dead, _name, None)


if __name__ == '__main__':
    unittest.main()
