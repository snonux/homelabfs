"""Second look of the independent review at vk5-gaps-look, 437af3dd: the file of a question of `ps` (B1, B2). No host.

    python3 -B -m unittest discover -s tools/lab -p 'test_vk5_gaps_review2.py' -v

A test marked expectedFailure is a gap; its number (C1, C2, ...) is the condition's in REVIEW-vk5.md. The tools' own `ps`,
taken from their text, against a ps of the test, with 1, 3 and 2 s in place of 5, 30 and 10. The author's runs are not repeated.

Changed by the author with the cure of C1 to C4: the six marks are off, and the tool of the test takes the cure's three new
functions (ps_dir, ps_take, ps_held) with the three it took. No attack is changed.
"""
from pathlib import Path
import os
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

gap = unittest.expectedFailure
SAY, LIMIT, GONE = 1, 3, 2
TOOLS = {'nfs7-serve.sh': 'VOL', 'canary-watch.sh': 'W'}
# The ps of the test: a line in `began`, then it waits while `hold` is there, then one row.
PS = '''echo $$ >>"$T/began"
while [ -e "$T/hold" ]; do /bin/sleep 0.1; done
echo "row $*"
'''


class Question(unittest.TestCase):
    TOOL = 'nfs7-serve.sh'

    def setUp(self):
        tw.need_sh(self)
        self.tmp = Path(tempfile.mkdtemp(prefix='vk5-gaps-2-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.bin, self.dir = self.tmp / 'bin', self.tmp / 't'
        for d in (self.bin, self.dir, self.tmp / 'vol'):
            d.mkdir()
        self.program('ps', PS)
        text = (HERE / self.TOOL).read_text()
        one = next(line for line in text.splitlines() if line.startswith('PS_ONE='))
        self.tool = self.tmp / 'tool.sh'
        self.tool.write_text('APPLY=0 ACTION=status %s=$T/vol\nPS_SAY_S=%d PS_S=%d PS_GONE_S=%d\n%s\nnow() { date +%%s; }\nnote() { :; }\nwatchdog() { :; }\n%s'
                             % (TOOLS[self.TOOL], SAY, LIMIT, GONE, one, ''.join(third.function(text, f) for f in ('ps', 'ps_dir', 'ps_take', 'ps_free', 'ps_held', 'ps_late'))))
        self.env = {'PATH': '%s:/usr/bin:/bin' % self.bin, 'T': str(self.tmp), 'TMPDIR': str(self.dir), 'LC_ALL': 'C'}
        self.addCleanup(self.end)

    def end(self):
        (self.tmp / 'hold').unlink(missing_ok=True)
        for pid in self.began():
            try:
                os.kill(pid, signal.SIGKILL)
            except ProcessLookupError:
                pass

    def program(self, name, body):
        p = self.bin / name
        p.write_text('#!/bin/sh\n' + body)
        p.chmod(0o755)

    def began(self):
        f = self.tmp / 'began'
        return [int(p) for p in f.read_text().split()] if f.exists() else []

    def under_way(self):
        return [p for p in self.began() if tw.alive(p)]

    def ask(self, what='1'):
        """An asker: its output ends with `rc N`."""
        return subprocess.Popen([*tw.SH, '-c', '. "$T/tool.sh"; ps -o pid= -p "$1"; echo "rc $?"', 'x', what], env=self.env, text=True,
                                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, start_new_session=True)

    def said(self, p):
        return p.communicate(timeout=60)[0]

    def wait(self, true, what, seconds=20):
        until = time.time() + seconds
        while not true():
            self.assertLess(time.time(), until, what)
            time.sleep(0.02)

    def files(self):
        return [f for f in self.dir.glob('hfs-ps-*/*')]

    def loop(self):
        """The loop that writes the time beside the ps: the parent of a /bin/sleep 1 whose own arguments name this test's directory."""
        for d in Path('/proc').iterdir():
            try:
                if d.name.isdigit() and (d / 'cmdline').read_bytes() == b'/bin/sleep\x001\x00':
                    up = int((d / 'stat').read_text().rpartition(')')[2].split()[1])
                    if str(self.dir).encode() in Path('/proc/%d/cmdline' % up).read_bytes():
                        return up
            except (OSError, ValueError):
                pass
        return None

    ROW = 'row -o pid= -p 1\nrc 0\n'

    # what holds

    def test_one_after_the_other(self):
        for _ in range(3):
            self.assertEqual(self.said(self.ask()), self.ROW)
        self.assertEqual((self.files(), list(self.dir.glob('hfs-ps.*'))), ([], []))

    def test_a_second_asker_waits_and_asks_itself(self):
        (self.tmp / 'hold').touch()
        a = self.ask()
        self.wait(self.began, 'no ps')
        b = self.ask()
        time.sleep(0.5)
        self.assertEqual(len(self.began()), 1)
        (self.tmp / 'hold').unlink()
        self.assertEqual((self.said(a), self.said(b)), (self.ROW, self.ROW))

    def test_what_an_earlier_run_or_another_clock_left(self):
        """A question's file from before a boot, from the future (the clock was set back), cut short or of rubbish: asked again."""
        self.said(self.ask())
        d = next(self.dir.glob('hfs-ps-*'))
        (self.tmp / 'hold').touch()
        a = self.ask()
        self.wait(lambda: list(d.glob('*.at')), 'no question')
        at = next(d.glob('*.at'))
        os.killpg(a.pid, signal.SIGKILL)
        self.said(a)
        (self.tmp / 'hold').unlink()
        self.wait(lambda: not self.under_way(), 'the ps of the killed asker stays')
        time.sleep(1.2)  # and its loop
        other = self.tmp / 'hfs-other'
        other.write_text('not mine\n')
        for name, began, beat in (('old', '1000 %s' % other, '1000\n'), ('future', '%d %s' % (time.time() + 5000, other), '%d\n' % (time.time() + 5000)),
                                  ('empty', '', ''), ('rubbish', 'x y z', 'x'), ('no beat', '1000 -', None)):
            with self.subTest(left=name):
                at.write_text(began)
                if beat is not None:
                    at.with_suffix('.beat').write_text(beat)
                self.assertEqual(self.said(self.ask()), self.ROW)
        self.assertTrue(other.exists())

    def test_a_ps_that_is_ended_does_not_pile_up_when_its_loop_stands_still(self):
        """A host that swaps: the loop writes no time for longer than PS_GONE_S. A ps that takes a signal is ended by its own limit first."""
        (self.tmp / 'hold').touch()
        most = 0
        for _ in range(3):
            a = self.ask()
            until = time.time() + LIMIT + 1
            while a.poll() is None and time.time() < until:
                up = self.loop()
                if up:
                    os.kill(up, signal.SIGSTOP)
                    self.addCleanup(self.go_on, up)
                most = max(most, len(self.under_way()))
                time.sleep(0.05)
            self.said(a)
        self.assertLessEqual(most, 2)

    def go_on(self, pid):
        for s in (signal.SIGCONT, signal.SIGKILL):
            try:
                os.kill(pid, s)
            except ProcessLookupError:
                pass

    # gaps

    def test_a_link_in_place_of_the_directory(self):
        """C1: the directory has a name that everybody can know, in /tmp, and is taken as it is. Root writes through a link of another user."""
        victim = self.tmp / 'victim'
        victim.mkdir()
        (self.dir / ('hfs-ps-%d' % os.getuid())).symlink_to(victim)
        (self.tmp / 'hold').touch()
        a = self.ask()
        self.wait(self.began, 'no ps')
        wrote = [f.name for f in victim.iterdir()]
        (self.tmp / 'hold').unlink()
        self.assertEqual(self.said(a), self.ROW)
        self.assertEqual(wrote, [])

    @unittest.skipIf(os.getuid(), 'only root can give the directory to another user')
    def test_a_directory_of_another_user_blinds_the_tool(self):
        """C1: who owns the directory can keep every question "under way" (a file and a fresh time): the last guard reads nothing."""
        self.said(self.ask())
        d = next(self.dir.glob('hfs-ps-*'))
        (self.tmp / 'hold').touch()
        a = self.ask()
        self.wait(lambda: list(d.glob('*.at')), 'no question')
        at = next(d.glob('*.at'))
        (self.tmp / 'hold').unlink()
        self.said(a)
        os.chown(d, 65534, 65534)
        at.write_text('1000 -\n')
        for f in (at, at.with_suffix('.beat')):
            f.write_text('1000 -\n' if f == at else '%d\n' % time.time())
            os.chown(f, 65534, 65534)
        self.assertEqual(self.said(self.ask()), self.ROW)

    def test_two_askers_at_the_same_moment(self):
        """C2: between "no file" and the file lies mktemp: both start a ps, and share the file with the exit status."""
        self.program('mktemp', 'echo x >>"$T/there"; while [ "$(/usr/bin/wc -l <"$T/there")" -lt 2 ]; do /bin/sleep 0.05; done; exec /usr/bin/mktemp "$@"\n')
        (self.tmp / 'hold').touch()
        a, b = self.ask(), self.ask()
        self.wait(self.began, 'no ps')
        time.sleep(0.5)
        n = len(self.under_way())
        (self.tmp / 'hold').unlink()
        self.said(a), self.said(b)
        self.assertEqual(n, 1)

    def test_the_exit_status_of_an_earlier_ps(self):
        """C2: a ps that was forgotten ends while its successor is under way: its status 0 is taken for the successor's, with an empty answer."""
        (self.tmp / 'hold').touch()
        a = self.ask()
        self.wait(self.began, 'no ps')
        self.wait(self.loop, 'no loop')
        d = next(self.dir.glob('hfs-ps-*'))
        self.said(a)  # no answer in time
        rc = next(d.glob('*.at')).with_suffix('.rc')
        # The asker's timeout may expire just before PS_ONE renames .new.
        # Finish that handover before clearing the files. The stale status
        # is injected below while the second question is still outstanding.
        self.wait(lambda: list(d.glob('*.rc')), 'first ps never handed over its status')
        for f in list(d.iterdir()):
            f.unlink()
        self.end()
        (self.tmp / 'hold').touch()
        b = self.ask()
        self.wait(lambda: len(self.began()) == 2, 'no second ps')
        rc.write_text('0\n')
        out = self.said(b)
        self.assertNotEqual(out, 'rc 0\n')

    def test_a_ps_that_no_signal_ends_and_a_loop_that_stands_still(self):
        """C3: only a time that is written each second says that the ps lives. Where forks take over PS_GONE_S (swap) it is asked again: one more each time."""
        self.program('timeout', 'if [ "$1" = -k ]; then shift 3; exec "$@"; fi; exec /usr/bin/timeout "$@"\n')  # as a ps in the kernel: not even SIGKILL
        (self.tmp / 'hold').touch()
        for _ in range(3):
            a = self.ask()
            while a.poll() is None:
                up = self.loop()
                if up:
                    os.kill(up, signal.SIGSTOP)
                    self.addCleanup(self.go_on, up)
                time.sleep(0.05)
            self.said(a)
            time.sleep(GONE)
        self.assertEqual(len(self.under_way()), 1)


class Watcher(Question):
    TOOL = 'canary-watch.sh'


class Late(tw.Real):
    """The real tool: how long an action takes when each ps takes a second."""

    def slow(self):
        ps = self.r.bin / 'ps'
        new = self.r.bin / 'ps.new'
        new.write_text(ps.read_text().replace('#!/bin/sh\n', '#!/bin/sh\n[ ! -e "$FAKE/slow" ] || { echo x >>"$FAKE/asked"; /bin/sleep 1; }\n', 1))
        new.chmod(0o755)
        new.replace(ps)
        (self.r.fake / 'slow').touch()

    def asked(self):
        f = self.r.fake / 'asked'
        return len(f.read_text().split()) if f.exists() else 0

    def test_a_stop_of_a_daemon_that_does_not_end(self):
        """C4: wait_exit counts turns and not seconds. STOP_S = 2 s is 20 turns with a ps each: at 30 s for each ps, 15 s are over an hour, with the volume's lock held."""
        (self.vol / 'deadman.stop').write_text('the test\n')
        time.sleep(1.5)
        self.r.text = self.r.text.replace('\nSTOP_S=15\n', '\nSTOP_S=2\n')
        self.assertIn('\nSTOP_S=2\n', self.r.text)
        os.kill(int((self.vol / 'life-1/server.pid').read_text()), signal.SIGSTOP)
        self.slow()
        p = self.r.run('stop', '--run', tw.RUN, '--name', tw.NAME, '--apply', '--pin', 'clear')
        self.assertIn('did not exit within 2 s', p.stdout + p.stderr)
        self.assertLessEqual(self.asked(), 8)  # questions, not seconds: before the wait 2 or 3, in 2 s of waiting 2 or 3

    def test_how_many_questions_before_the_signal(self):
        """`fail`, as the dead-man calls it in its tick: with the tick's own question three, so at 30 s each under the 120 s."""
        (self.vol / 'deadman.stop').write_text('the test\n')
        time.sleep(1.5)
        self.slow()
        p = self.r.run('fail', '--run', tw.RUN, '--name', tw.NAME, '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertLessEqual(self.asked(), 2)


for _name in [n for n in dir(tw.Real) if n.startswith('test_')]:
    setattr(Late, _name, None)


if __name__ == '__main__':
    unittest.main()
