"""The shell of a ps that dies between the exit status and its hand-over (PS_ONE: `echo $? >NAME.new; mv NAME.new NAME.rc`). No host.

    python3 -B -m unittest discover -s tools/lab -p 'test_vk5_gaps_handover.py' -v

The ps has ended and no answer ever comes. The loop beside it wrote its time for good, so the question was "under way" for
ever: no start of the watcher was let in, and the dead-man had no reading any more. The rig is test_vk5_gaps_review2.py's:
1, 3 and 2 s in place of 5, 30 and 10.
"""
from pathlib import Path
import sys
import time
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import test_vk5_gaps_review2 as second  # noqa: E402

LEFT = 7  # seconds after PS_S that the loop goes on: 2 of `timeout -k` and 5


class HandOver(unittest.TestCase):
    TOOL = 'nfs7-serve.sh'

    def rig(self):
        q = type('Rig', (second.Question,), {'TOOL': self.TOOL})('test_one_after_the_other')
        q.setUp()
        self.addCleanup(q.doCleanups)
        return q

    def seen(self, q):
        """The loop, looked for during 3 s: between two of its sleeps there is none to see."""
        until = time.time() + 3
        while time.time() < until:
            if q.loop():
                return True
            time.sleep(0.05)
        return False

    def lost(self, how):
        q = self.rig()
        q.program('mv', 'case "$*" in *".new "*) echo x >>"$T/lost"; %s ;; esac\nexec /bin/mv "$@"\n' % how)
        self.assertEqual(q.said(q.ask()), 'rc 124\n')
        self.assertTrue((q.tmp / 'lost').exists())
        self.assertEqual(q.under_way(), [])
        (q.bin / 'mv').unlink()
        self.assertTrue(self.seen(q), 'the loop ended before a ps that is ended late could have its say')
        q.wait(lambda: not self.seen(q), 'the loop runs for good', second.LIMIT + LEFT + 30)
        time.sleep(second.GONE + 1)
        self.assertEqual(q.said(q.ask()), q.ROW)
        self.assertEqual(q.files(), [])

    def test_the_shell_is_killed_there(self):
        self.lost('kill -9 "$PPID"; exit 1')

    def test_the_mv_fails(self):
        self.lost('exit 1')

    def test_a_full_disk_takes_no_exit_status(self):
        """The file is made and has no byte, as with one free block: the answer handed over is empty, which is none."""
        self.lost(': >"$1"')


class Watcher(HandOver):
    TOOL = 'canary-watch.sh'


if __name__ == '__main__':
    unittest.main()
