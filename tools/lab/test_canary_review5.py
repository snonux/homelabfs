"""The review's look at the cures of D8 to D10 of task sk5, at 8fe9ae0f. No NFS, no host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_review5.py' -v

A test marked expectedFailure states what should hold and does not yet; its
number is the condition's in REVIEW-sk5.md.
"""
from pathlib import Path
from unittest import mock
import importlib.util
import unittest

HERE = Path(__file__).resolve().parent
_spec = importlib.util.spec_from_file_location('canary_review4', HERE / 'test_canary_review4.py')
fourth = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(fourth)
cc = fourth.cc
gap = unittest.expectedFailure


class Cut(BaseException):
    """The process dies here."""


class CheckLine(fourth.Rig):
    @gap
    def test_a_whole_volume_never_fails_at_any_byte(self):
        """D11: the log's disk is full after each number of bytes of a good round, then there is room."""
        self.good(8)
        state, size, wrong = self.keep(), self.log.stat().st_size, []
        self.paced(1)
        room = self.log.stat().st_size - size
        for at in range(room):
            self.again(state)
            with self.disk(at):
                self.paced(1)
            self.paced(1)
            if self.check()['verdict'] == 'fail':
                wrong.append((at, self.check()['failures'][0]))
        self.assertEqual(wrong, [])

    def test_a_kill_beside_each_line_of_a_failing_check(self):
        """The process dies right before or after each line of a lifetime whose check fails. If the
        CHECK had been written and no good result after it, a later check never passes."""
        self.good(3)
        state, tried = self.keep(), 0
        for nth in range(1, 12):
            for before in (True, False):
                self.again(state)
                real, lines = cc.Log.add, []

                def add(log, text):
                    if len(lines) + 1 == nth and before:
                        raise Cut()
                    real(log, text)
                    lines.append(text)
                    if len(lines) == nth:
                        raise Cut()
                with self.missing(2), mock.patch.object(cc.Log, 'add', add):
                    try:
                        self.paced(1, '--check-every', '1')
                    except Cut:
                        pass
                if 'CHECK full' in lines:
                    tried += 1
                    self.paced(1)
                    self.assertNotEqual(self.check()['verdict'], 'pass', (nth, before))
        self.assertGreater(tried, 3)


if __name__ == '__main__':
    unittest.main()
