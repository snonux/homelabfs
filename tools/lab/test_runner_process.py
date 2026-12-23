#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""runner_process.py: native-test-guard.py's bounded cleanup of a child's group.

Moved with the helper from the linux9p runner_monitor_test.py (removed by d55;
tag last-9p), which drove these cases through the removed runners. Children,
groups, signals and waits are real.
"""
import ctypes
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time
import unittest

from runner_process import finish_process_group, process_running

RESISTANT = ("import os,signal,time; from pathlib import Path; "
             "signal.signal(signal.SIGTERM,signal.SIG_IGN); "
             "p=Path({ready!r}); t=p.with_suffix('.tmp'); t.write_text(str(os.getpid())); t.rename(p); "
             "time.sleep(60)")


class RunnerProcessTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.ready = Path(temp.name) / "ready"

    def spawn(self, script):
        child = subprocess.Popen([sys.executable, "-c", script], start_new_session=True)
        self.addCleanup(self.stop, child)
        self.assertEqual(os.getpgid(child.pid), child.pid)
        return child

    @staticmethod
    def stop(child):
        """A regression must not orphan this test's child."""
        if child.returncode is None:
            os.killpg(child.pid, signal.SIGKILL)
            child.wait(timeout=5)

    def wait_until(self, condition, message):
        deadline = time.monotonic() + 10
        while not condition():
            if time.monotonic() > deadline:
                self.fail(message)
            time.sleep(.01)

    def assert_group_gone(self, child):
        with self.assertRaises(ProcessLookupError):
            os.killpg(child.pid, 0)

    def test_healthy_child_is_observed_without_reaping(self):
        child = self.spawn("raise SystemExit(3)")
        self.wait_until(lambda: not process_running(child), "the child did not exit")
        self.assertIsNone(child.returncode)
        os.killpg(child.pid, 0)  # unreaped: its PID and group are still reserved
        self.assertEqual(finish_process_group(child), 3)
        self.assert_group_gone(child)

    def test_term_stops_an_ordinary_child(self):
        child = self.spawn("import time; time.sleep(60)")
        self.assertTrue(process_running(child))
        self.assertEqual(finish_process_group(child), -signal.SIGTERM)
        self.assert_group_gone(child)

    def test_term_resistant_child_is_killed_and_waited(self):
        child = self.spawn(RESISTANT.format(ready=str(self.ready)))
        self.wait_until(self.ready.exists, "the child did not install its TERM handler")
        self.assertEqual(finish_process_group(child, grace=.2), -signal.SIGKILL)
        self.assert_group_gone(child)

    def test_resistant_descendant_is_killed_after_its_leader_exits(self):
        # Process-local subreaping lets this test reap its synthetic grandchild
        # deterministically instead of depending on the container's init.
        libc = ctypes.CDLL(None, use_errno=True)
        previous = ctypes.c_int()
        self.assertEqual(libc.prctl(37, ctypes.byref(previous), 0, 0, 0), 0)
        self.assertEqual(libc.prctl(36, 1, 0, 0, 0), 0)
        self.addCleanup(libc.prctl, 36, previous.value, 0, 0, 0)
        inner = RESISTANT.format(ready=str(self.ready))
        child = self.spawn("import subprocess,sys,time; from pathlib import Path\n"
                           f"subprocess.Popen([sys.executable,'-c',{inner!r}])\n"
                           f"while not Path({str(self.ready)!r}).exists(): time.sleep(.01)\n")
        self.wait_until(lambda: not process_running(child), "the leader did not exit")
        descendant = int(self.ready.read_text())
        self.assertEqual(finish_process_group(child), 0)
        reaped = []

        def reap():
            pid, status = os.waitpid(descendant, os.WNOHANG)
            if pid:
                reaped.append(os.waitstatus_to_exitcode(status))
            return bool(pid)

        self.wait_until(reap, "the TERM-resistant descendant survived its group leader")
        self.assertEqual(reaped, [-signal.SIGKILL])
        self.assert_group_gone(child)


if __name__ == "__main__":
    unittest.main()
