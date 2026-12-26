"""Third look of the independent review, at vk5-gaps-look, 40d02671: the cure of C1 to C5. No host.

    python3 -B -m unittest discover -s tools/lab -p 'test_vk5_gaps_review3.py' -v

A test marked expectedFailure is a gap; its number (D1, D2) is the condition's in REVIEW-vk5.md. The rig is the second look's:
the tools' own `ps` with 1, 3 and 2 s in place of 5, 30 and 10. The author's runs are not repeated.

Changed by the author: D1's mark is off with its cure; D2's two marks stay, with the reason beside them.
"""
from pathlib import Path
import os
import signal
import subprocess
import sys
import time
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import test_canary_watch as tw  # noqa: E402
import test_vk5_gaps_review2 as second  # noqa: E402

gap = unittest.expectedFailure
SAY, LIMIT, GONE = second.SAY, second.LIMIT, second.GONE


class Question(second.Question):
    def at(self):
        return next(iter(self.dir.glob('hfs-ps-*/*.at')), None)

    def taken(self):
        f = self.at()
        self.assertIsNotNone(f)
        return f.read_text().split()

    def hold(self):
        (self.tmp / 'hold').touch()

    def release(self):
        (self.tmp / 'hold').unlink()

    # the fifo

    def test_a_ps_that_has_lost_its_timeout_and_its_shell(self):
        """The ps alone still holds the fifo: whoever else of its family was killed, and with no time written, the question is not free."""
        # A newer timeout (coreutils 9.11, Linux) has its command sent a SIGTERM when it is killed itself. FreeBSD's
        # does not, and there a ps can lose its timeout: so the ps of this test does not heed that signal.
        self.program('ps', "trap '' TERM\n" + second.PS)
        self.hold()
        a = self.ask()
        self.wait(self.began, 'no ps')
        ps = self.began()[0]
        for d in Path('/proc').iterdir():
            try:
                if d.name.isdigit() and int(d.name) not in (ps, os.getpid()) and str(self.dir).encode() in (d / 'cmdline').read_bytes() + (d / 'environ').read_bytes() \
                        and b'row' not in (d / 'cmdline').read_bytes() and int(d.name) != a.pid:
                    os.kill(int(d.name), signal.SIGKILL)
            except (OSError, ValueError):
                pass
        self.said(a)
        time.sleep(LIMIT + 2)
        self.assertTrue(tw.alive(ps))
        self.assertEqual(self.said(self.ask()), 'rc 124\n')
        self.assertEqual(len(self.under_way()), 1)
        self.release()
        self.wait(lambda: not tw.alive(ps), 'the ps stays')
        self.assertEqual(self.said(self.ask()), self.ROW)

    def test_a_reader_of_the_fifo_is_no_ps(self):
        """Two askers look at the same moment, or a look was cut: who opens the fifo for reading does not make it "held"."""
        self.hold()
        a = self.ask()
        self.wait(self.at, 'no question')
        os.killpg(a.pid, signal.SIGKILL)
        self.said(a)
        self.release()
        self.wait(lambda: not self.under_way(), 'the ps of the killed asker stays')
        fifo = next(self.dir.glob('hfs-ps-*/*.life'))
        reader = subprocess.Popen(['/bin/sh', '-c', ': <"$1"', 'x', str(fifo)])
        self.addCleanup(reader.wait)
        self.addCleanup(reader.kill)
        fd = os.open(fifo, os.O_RDONLY | os.O_NONBLOCK)
        self.addCleanup(os.close, fd)
        self.assertEqual(self.said(self.ask()), self.ROW)

    # a left question

    def test_two_askers_find_a_left_question(self):
        """Left open by the author: two ps at most, each asker has its own whole answer, and the question is as new after it."""
        self.hold()
        a = self.ask()
        self.wait(self.at, 'no question')
        os.killpg(a.pid, signal.SIGKILL)
        self.said(a)
        self.end()
        self.wait(lambda: not self.under_way(), 'the ps of the killed asker stays')
        self.program('mv', 'case "$*" in *.at\\ *.old) echo x >>"$T/there"; i=0; while [ "$(/usr/bin/wc -l <"$T/there")" -lt 2 ] && [ $i -lt 100 ]; do i=$((i+1)); /bin/sleep 0.05; done ;; esac\nexec /bin/mv "$@"\n')
        b, c = self.ask(), self.ask()
        said = [self.said(b), self.said(c)]
        self.assertLessEqual(len(self.began()), 3)
        self.assertIn(self.ROW, said)
        for s in said:
            self.assertIn(s, (self.ROW, 'rc 124\n'))
        self.assertEqual(self.said(self.ask()), self.ROW)

    def test_the_rest_after_a_ps_that_had_to_be_ended(self):
        """The host is well again: the question is asked again two limits after that ps began, not later."""
        self.hold()
        t0 = time.time()
        self.assertEqual(self.said(self.ask()), 'rc 124\n')
        self.release()
        n = 0
        while self.said(self.ask()) != self.ROW:
            n += 1
            self.assertLess(time.time() - t0, 3 * LIMIT + 5)
            time.sleep(0.2)
        self.assertGreater(n, 0)
        self.assertGreaterEqual(time.time() - t0, 2 * LIMIT - 1)

    # C1

    def test_what_is_no_directory_of_ones_own(self):
        d = self.dir / ('hfs-ps-%d' % os.getuid())
        for name, make in (('a file', d.touch), ('open to a group', lambda: (d.mkdir(), d.chmod(0o770))), ('sticky', lambda: (d.mkdir(), d.chmod(0o1777))),
                           ('a link to nothing', lambda: d.symlink_to(self.tmp / 'nowhere'))):
            with self.subTest(name=name):
                make()
                self.assertEqual(self.said(self.ask()), self.ROW)
                self.assertEqual(self.files(), [])
                if d.is_dir():
                    d.rmdir()
                else:
                    d.unlink()
        self.assertFalse((self.tmp / 'nowhere').exists())

    # gaps

    @unittest.skipIf(os.getuid(), 'only root can mount')
    def test_a_file_system_that_is_nearly_full(self):
        """D1: the last block goes to the answer's file; then noclobber makes the question's file and cannot write into it: "not mine", at every
        look, and never the way without a file. The guard is blind for as long as the disk is so."""
        script = '''mount -t tmpfs -o size=$1,mode=0755 x "$T/t" || exit 77
. "$T/tool.sh"
for i in 1 2 3 4; do ps -o pid= -p 1; echo "rc $?"; done'''
        for size in ('4k', '8k', '12k', '16k', '64k'):
            with self.subTest(size=size):
                p = subprocess.run(['unshare', '-m', *tw.SH, '-c', script, 'x', size], env=self.env, capture_output=True, text=True, timeout=100)
                if p.returncode == 77:
                    self.skipTest('no mount here')
                self.assertTrue(p.stdout.endswith(self.ROW), p.stdout)

    # D2, both tests: accepted as it is, decided by default on 2026-12-26: a lost reading or one ps too many, both safe
    # (06-watcher.md). The marks stay.
    @gap
    def test_the_time_of_a_question_that_waited(self):
        """D2: ps_t is read before the wait for an earlier asker: the new question is as old as the wait from its first moment."""
        self.program('ps', 'echo $$ >>"$T/began"; n=$(/usr/bin/wc -l <"$T/began"); while [ -e "$T/hold.$((n))" ]; do /bin/sleep 0.1; done; echo "row $*"\n')
        for n in '12':
            (self.tmp / ('hold.' + n)).touch()
            self.addCleanup((self.tmp / ('hold.' + n)).unlink, True)
        a = self.ask()
        self.wait(self.began, 'no ps')
        first = self.taken()[1]
        b = self.ask()
        time.sleep(LIMIT - 0.5)
        ended = int(time.time())
        (self.tmp / 'hold.1').unlink()  # the first ps answers; the second one holds
        self.wait(lambda: len(self.began()) == 2, 'no second ps')
        when, name = self.taken()
        (self.tmp / 'hold.2').unlink()
        self.said(a), self.said(b)
        self.assertNotEqual(name, first)
        self.assertGreaterEqual(int(when), ended)

    @gap
    def test_an_asker_that_stood_still_takes_the_next_ones_question_away(self):
        """D2: an asker that wakes after its question was given to the next one removes that one's file and fifo: a third asker starts a second ps."""
        self.program('cat', 'case "$*" in *.rc) if [ ! -e "$T/stood" ]; then : >"$T/stood"; while [ ! -e "$T/on" ]; do /bin/sleep 0.05; done; fi ;; esac\nexec /bin/cat "$@"\n')
        a = self.ask()
        self.wait((self.tmp / 'stood').exists, 'the first asker did not come so far')
        self.hold()
        b = self.ask()
        self.wait(lambda: len(self.began()) == 2, 'no second ps')
        (self.tmp / 'on').touch()
        self.said(a)
        c = self.ask()
        time.sleep(1)
        n = len(self.under_way())
        self.release()
        self.said(b), self.said(c)
        self.assertEqual(n, 1)


class Watcher(Question):
    TOOL = 'canary-watch.sh'


for _c in (Question, Watcher):
    for _name in [n for n in dir(second.Question) if n.startswith('test_')]:
        setattr(_c, _name, None)
del _c


if __name__ == '__main__':
    unittest.main()
