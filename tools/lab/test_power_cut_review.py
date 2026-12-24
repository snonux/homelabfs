#!/usr/bin/env python3
"""Attacks of the independent review of window --clean (REVIEW-o55-tool.md, T7 and T8).

A test that holds what the review asks for, and that 82008a07 does not do, fails there.
"""
import os
import pathlib
import signal
import subprocess
import time
import unittest

import test_power_cut as pc
from test_power_cut import OLD, RUN, WINDOW, write


def setUpModule():
    pc.setUpModule()


def tearDownModule():
    pc.tearDownModule()


class CleanReview(pc.Clean):
    """Only the tests of this file run: the inherited ones are the author's."""

    def test_review_a_lost_write_is_not_destroyed_in_silence(self):
        """T7: the older run found a loss. Its volumes are the only copy of it."""
        d = self.old_run(state='1 plan passed\n2 window started\n3 window failed\n4 finish passed\n')
        write(d / 'verdict.txt', 'FAIL write: round 4 plain: acknowledged commands are missing\nFAIL all\n')
        self.to_window()
        out = self.drive('window', '--short', '--last', '1', '--clean', OLD).stdout
        self.assertRegex(out, 'window failed|FAIL', 'the dry run names the run and not that it failed')

    def test_review_a_run_without_its_results_is_not_destroyed_in_silence(self):
        """T7: a round without verify.json: nobody has read those volumes yet."""
        d = self.old_run()
        write(d / 'cut-04/round.json', '{}')
        self.to_window()
        out = self.drive('window', '--short', '--last', '1', '--clean', OLD).stdout
        self.assertRegex(out, 'cut-04', 'the dry run does not say that a round was never verified')


class KilledDriver(pc.Lab):
    def test_review_the_recorder_does_not_hold_the_lock(self):
        """T8: after a SIGKILL of the driver only a call that ends soon may bar the finish."""
        self.to_window()
        p = subprocess.Popen([str(WINDOW), 'window', '--run', RUN, '--evidence', str(self.t / 'e'), '--only-cuts', '--apply'], env=self.env,
                             text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        while not (self.t / 'e/cut-01/acks.log').exists():
            self.assertIsNone(p.poll())
            time.sleep(0.02)
        p.send_signal(signal.SIGKILL)
        p.wait()
        # A call that was under way may hold the lock until it ends. The recorder in the
        # background may not: it waits for a cut that nobody makes any more.
        time.sleep(3)
        held = [c for c in self.holders() if 'record' in c]
        self.assertEqual(held, [], 'the recorder holds the lock, so finish is refused until it ends')

    def holders(self):
        """The command lines of all processes that have the lock file open."""
        out = []
        for fd in pathlib.Path('/proc').glob('[0-9]*/fd/*'):
            try:
                if os.readlink(fd) == str(self.t / '.hfs-fence.lock'):
                    out.append((fd.parent.parent / 'cmdline').read_bytes().replace(b'\0', b' ').decode())
            except OSError:
                pass
        return out


def load_tests(loader, _tests, _pattern):
    suite = unittest.TestSuite()
    for c in (CleanReview, KilledDriver):
        suite.addTests(c(n) for n in loader.getTestCaseNames(c) if n.startswith('test_review_'))
    return suite


if __name__ == '__main__':
    unittest.main()
