"""Independent review of vk5-alive at 082d7d90: `alive`, the dead-man, the watcher, and the merge with tk5-look. No host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_watch_review5.py' -v

A test marked expectedFailure is a gap; its number (A1 to A6) is the condition's in REVIEW-vk5.md, "vk5-alive".
FreeBSD's ps prints `[name]` for a living process whose arguments it cannot read (ps(1), fmt_argv), and
`<defunct>` for a zombie. The author's tests are not run again.
"""
from pathlib import Path
import os
import re
import signal
import subprocess
import sys
import tempfile
import time
import unittest
import shutil

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import test_canary_watch as tw  # noqa: E402
import test_canary_watch_review3 as third  # noqa: E402
import test_canary_watchsteps as steps  # noqa: E402

gap = unittest.expectedFailure
RUN, NAME, DAEMON = tw.RUN, tw.NAME, third.DAEMON
SERVE = 'nfs7-serve.sh'


def setUpModule():
    steps.setUpModule()


class Alive(unittest.TestCase):
    """`alive` alone, with ps's two answers given. 777 is the lifetime's PID, ME the asking shell."""

    def setUp(self):
        tw.need_sh(self)
        self.tmp = Path(tempfile.mkdtemp(prefix='canary-alive-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.tmp, True)
        (self.tmp / 'life-1').mkdir()
        (self.tmp / 'life-1/server.pid').write_text('777\n')

    def ask(self, first, second, rc=0, free=True):
        """FIRST is the command that the first ps prints; SECOND the rows of the second."""
        (self.tmp / 'first').write_text(first)
        (self.tmp / 'second').write_text(second)
        head = '''JCONFIG=/var/tmp/hfs-nfs7-%s/%s/config.json ALIVE=unknown
ps() { case "$*" in *pid=*) sed "s/ME/$$/" "$T/second"; return %d ;; *) cat "$T/first" ;; esac; }
jail_up() { :; }
port_free() { %s; }
''' % (RUN, NAME, rc, 'true' if free else 'false')
        text = (HERE / SERVE).read_text()
        p = subprocess.run([*tw.SH, '-c', head + third.function(text, 'alive') + 'alive "$T/life-1" || :\necho "$ALIVE"\n'],
                           env={'PATH': '/usr/bin:/bin', 'T': str(self.tmp)}, capture_output=True, text=True, timeout=20)
        self.assertEqual(p.stderr, '')
        return p.stdout.strip()

    def test_the_answers(self):
        me = 'ME sh\n'
        for first, second, want in (
                (DAEMON, '', 'lives'), ('', me, 'gone'), ('', '', 'unknown'), ('', '777 ' + DAEMON + '\n', 'unknown'), ('', me + '777 ' + DAEMON + '\n', 'unknown'),
                ('', me + '777 bhyve: rocky (bhyve)\n', 'gone'), ('', me + me, 'unknown'), ('', me + '777 bhyve\n777 bhyve\n', 'unknown'),
                ('<defunct>', me + '777 <defunct>\n', 'gone'), ('bhyve', me + '7777 ' + DAEMON + '\n', 'gone'), ('', me + '777', 'gone')):
            with self.subTest(first=first, second=second):
                self.assertEqual(self.ask(first, second), want)

    @gap
    def test_a_living_process_whose_arguments_cannot_be_read(self):
        """A1: `[homelabfs]` says that the PID lives and that its command line was not read."""
        self.assertEqual(self.ask('[homelabfs]\n', 'ME sh\n777 [homelabfs]\n'), 'unknown')

    @gap
    def test_a_ps_that_was_cut_off(self):
        """A1: the shell's own row came, and then ps ended with an error: that is no whole answer."""
        self.assertEqual(self.ask('', 'ME sh\n', rc=1), 'unknown')


class Dead(tw.Real):
    """The real nfs7-serve.sh, its dead-man at 6 s."""

    def setUp(self):
        super().setUp()
        ps = self.r.bin / 'ps'
        ps.write_text(ps.read_text().replace('#!/bin/sh\n', '''#!/bin/sh
while [ -e "$FAKE/ps-hangs" ]; do /bin/sleep 0.1; done
case "$*" in "-ww -p "*" -o command=")
	if [ -e "$FAKE/nth" ]; then
		echo x >>"$FAKE/count"
		if [ "$(/usr/bin/wc -l <"$FAKE/count")" -ge "$(/bin/cat "$FAKE/nth")" ]; then
			[ -e "$FAKE/always" ] || /bin/rm -f "$FAKE/nth"
			echo x >"$FAKE/second"
			echo "[homelabfs]"
			exit 0
		fi
	fi ;;
"-ww -o pid= -o command= -p "*)
	if /bin/rm "$FAKE/second" 2>/dev/null; then
		for last; do :; done
		echo "${last#*,} sh"
		echo "${last%,*} [homelabfs]"
		exit 0
	fi ;;
esac
''', 1))
        self.daemon = int((self.vol / 'life-1/server.pid').read_text())
        self.addCleanup(lambda: (self.r.fake / 'ps-hangs').unlink(missing_ok=True))

    def call(self, action, *args):
        return self.r.run(action, '--run', RUN, '--name', NAME, '--apply', *args)

    def beat(self):
        self.assertEqual(self.call('heartbeat').returncode, 0)

    def said(self):
        f = self.rundir / 'watchdog.log'
        return f.read_text() if f.is_file() else ''

    def dead_man(self):
        return int((self.vol / 'deadman.pid').read_text())

    def unread(self, nth):
        """At the NTH question of `alive` ps cannot read the daemon's arguments, once."""
        (self.r.fake / 'nth').write_text('%d\n' % nth)

    @gap
    def test_the_dead_man_and_one_answer_without_arguments(self):
        """A1: the tick's own question said `lives`; signal_daemon's says "gone": refused, taken for a daemon that hangs: SIGQUIT."""
        self.beat()
        while time.time() - int((self.vol / 'heartbeat').read_text()) < tw.DEADMAN - 2:
            time.sleep(0.05)
        until = time.time() + 5
        ps = self.r.bin / 'ps'  # count only from the first tick that acts: it says so in watchdog.log
        ps.write_text(ps.read_text().replace('if [ -e "$FAKE/nth" ]; then', 'if [ -e "$FAKE/nth" ] && /usr/bin/grep -q "no heartbeat for" "%s" 2>/dev/null; then' % (self.rundir / 'watchdog.log')))
        self.unread(1)
        while not re.search('USR1|QUIT', self.log()) and time.time() < until:
            time.sleep(0.05)
        time.sleep(3)
        self.assertFalse((self.r.fake / 'nth').exists(), 'ps was not asked')
        self.assertNotIn('QUIT', self.log(), self.said())

    @gap
    def test_a_stop_and_one_answer_without_arguments(self):
        """A1: "no live lifetime", the port is in use, rc 1, and then `dead` asks again: only if that one is unread too, the dead-man goes home."""
        self.beat()
        (self.r.fake / 'always').touch()
        self.unread(1)
        p = self.call('stop', '--pin', 'clear')
        time.sleep(1)
        self.assertFalse(tw.alive(self.daemon) and (self.vol / 'deadman.stop').exists(), p.stdout + p.stderr)

    @gap
    def test_a_stop_then_refuse_all_and_one_answer_without_arguments(self):
        """A1: one such answer; the port is seen to be in use, and refuse-all is launched all the same: `current` leaves the living daemon."""
        self.beat()
        (self.r.fake / 'always').touch()  # one is enough, but the dead-man asks too and could take it
        self.unread(1)
        p = self.call('stop', '--pin', 'held', '--then-refuse-all')
        self.assertFalse(tw.alive(self.daemon) and (self.vol / 'current').read_text() != '1\n', p.stdout + p.stderr)

    @gap
    def test_a_ps_that_hangs(self):
        """A2: no ps of the two guards has a limit. Both wait for it, holding the lock; nothing is said and nobody ends the volume."""
        self.started()
        (self.r.fake / 'ps-hangs').touch()
        time.sleep(4)  # the look under way has said its word: "status gave no answer"
        log = self.w / 'watcher.log'
        before = log.read_text()
        time.sleep(tw.DEADMAN + 6)
        self.assertNotIn('USR1', self.log())  # right: there was no proof
        self.assertTrue(log.read_text() != before or self.said(), 'nobody said a word in %d s; the heartbeat is %d s old' % (
            tw.DEADMAN + 6, time.time() - int((self.vol / 'heartbeat').read_text())))

    @gap
    def test_the_last_guard_outlives_a_log_that_takes_no_line(self):
        """A3: a word of the dead-man that cannot be written ends it (set -e), before the signal."""
        (self.rundir / 'watchdog.log').unlink(missing_ok=True)
        (self.rundir / 'watchdog.log').mkdir()
        dead_man = self.dead_man()
        self.beat()
        self.assertIsNotNone(self.failed_within(tw.DEADMAN + 4), 'no signal; the dead-man %s' % ('lives' if tw.alive(dead_man) else 'has died'))

    @gap
    def test_a_refuse_all_whose_supervisor_starts_it_again(self):
        """A4: daemon -r starts the server again a second after it died. A look between the two finds it gone and launches a second one."""
        self.assertEqual(self.call('stop', '--pin', 'held', '--then-refuse-all').returncode, 0)
        two = self.vol / 'life-2'
        self.assertEqual((two / 'mode').read_text(), 'refuse-all\n')
        server = int((two / 'server.pid').read_text())
        supervisor = subprocess.Popen(['/bin/sleep', '60'])  # in this rig the two are one PID; on f3 it is daemon(8)
        self.addCleanup(supervisor.wait)
        self.addCleanup(supervisor.kill)
        (two / 'supervisor.pid').write_text('%d\n' % supervisor.pid)
        (self.vol / 'heartbeat').write_text('0\n')
        os.kill(server, signal.SIGTERM)
        time.sleep(3)
        self.assertEqual((self.vol / 'current').read_text(), '2\n', self.said())

    def test_a_pid_that_another_process_has_now(self):
        """The daemon is gone and its PID is a process that is not the run's: no signal, whatever is asked."""
        (self.vol / 'deadman.stop').write_text('the test acts alone\n')
        other = subprocess.Popen(['/bin/sleep', '60'])
        like = subprocess.Popen(['/bin/sh', '-c', 'while :; do /bin/sleep 1; done', 'x', *DAEMON.split()])
        for p in (other, like):
            self.addCleanup(p.wait)
            self.addCleanup(p.kill)
        kept = (self.vol / 'life-1/server.pid').read_text()
        for p, words in ((other, ('no live|in use|not known|no nfs-serve')), (like, 'is not proved')):
            (self.vol / 'life-1/server.pid').write_text('%d\n' % p.pid)
            for args in (('fail',), ('hold',), ('hung',), ('stop', '--pin', 'clear')):
                with self.subTest(args=args, words=words):
                    q = self.call(*args)
                    self.assertNotEqual(q.returncode, 0)
                    self.assertRegex(q.stdout + q.stderr, words)
                    self.assertIsNone(p.poll())
        (self.vol / 'life-1/server.pid').write_text(kept)
        self.assertNotRegex(self.log(), 'USR|QUIT|TERM')
        self.assertEqual((self.vol / 'current').read_text(), '1\n')


for _name in [n for n in dir(tw.Real) if n.startswith('test_')]:
    setattr(Dead, _name, None)


_Base = next(c for c in vars(steps).values() if isinstance(c, type) and 'looks' in vars(c))


class Look(_Base):
    """A5: tk5-look was written before `alive` had a third answer."""

    def unread(self, times):
        """The daemon's status says `ALIVE unknown (no reading)` TIMES times, as it does when one ps failed."""
        ssh = self.t / 'bin/ssh'
        old = "print('ALIVE yes PID 419910\\nRSS 20000' if alive else 'ALIVE no\\nRSS -')"
        text = ssh.read_text()
        self.assertIn(old, text)
        count = self.t / 'unread'
        ssh.write_text(text.replace(old, '''n = int(open(%r).read())
        open(%r, 'w').write(str(n - 1))
        print('ALIVE unknown (no reading)\\nRSS -' if n > 0 else 'ALIVE yes PID 419910\\nRSS 20000')''' % (str(count), str(count))))
        count.write_text(str(times))

    @gap
    def test_one_silence_is_read_again(self):
        self.watched()
        self.unread(1)
        p = self.act('look', '--apply')
        self.assertRegex(p.last, '^RESULT GOOD look', p.stdout)

    def test_a_silence_that_stays_changes_nothing(self):
        self.watched()
        self.unread(99)
        p = self.act('look', '--apply')
        self.assertEqual((p.returncode, p.changing), (4, []), p.stdout)
        self.assertRegex(p.last, '^RESULT NOT KNOWN look')


for _name in [n for n in dir(_Base) if n.startswith('test_') and n not in vars(Look)]:
    setattr(Look, _name, None)
del _Base  # else the loader runs the author's tests once more


if __name__ == '__main__':
    unittest.main()
