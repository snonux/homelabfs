#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Run TestControlledReceivedCPUSinceClamps from host_test.go.txt (bv4).

du4 added that Go test for tickDelta's clamp, but host_test.go.txt is only
compiled through run.py's overlay and no scenario selects the test, so it
ran by a manual command only. This runs it the same way run.py does: an
overlay maps host_test.go.txt to
internal/controlledruntime/c6_actual_received_test.go. The test needs no
consumer, prepared tree or budget root, only Go.

Run: python3 tools/integration/linux9p/tests/controlled_received/cpu_since_test.py
Skipped, with the reason, when there is no go command.
"""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

sys.dont_write_bytecode = True

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[4]
TEST = "TestControlledReceivedCPUSinceClamps"
PACKAGE = "./internal/controlledruntime"
OVERLAID = REPO / "internal/controlledruntime/c6_actual_received_test.go"
# The end of tickDelta in host_test.go.txt: the clamp the Go test is about.
CLAMP = "\tif now < start {\n\t\treturn 0\n\t}\n\treturn now - start\n}\n"


def go_test(work, driver=HERE / "host_test.go.txt"):
    """go test -run ^TEST$ with driver overlaid; returns (exit, output).

    Bounded like the harness stages: two procs, one package at a time, a
    small heap, and Go's caches left where the user has them.
    """
    overlay = Path(work) / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(OVERLAID): str(driver)}}))
    env = dict(os.environ, GOMAXPROCS="2", GOMEMLIMIT="256MiB", GOFLAGS="-p=1",
               TMPDIR=str(work), GOTMPDIR=str(work))
    result = subprocess.run(
        ["go", "test", "-overlay", str(overlay), "-p", "1", "-run", f"^{TEST}$",
         "-count=1", "-timeout=120s", "-v", PACKAGE],
        cwd=REPO, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
        text=True, timeout=900)
    return result.returncode, result.stdout


@unittest.skipUnless(shutil.which("go"), "no go command on PATH: cannot build "
                     "the controlledruntime test package with the overlay")
class CPUSinceClampTests(unittest.TestCase):
    def test_cpu_since_clamps(self):
        with tempfile.TemporaryDirectory(prefix="hfs-bv4-cpusince-") as work:
            code, output = go_test(work)
        self.assertEqual(code, 0, output)
        # Exit 0 alone also means "no tests to run": the test must have run.
        self.assertIn(f"--- PASS: {TEST}", output, output)

    def test_it_fails_without_the_clamp(self):
        # The mutation du4 fixed, on a copy: tickDelta subtracts unguarded, so
        # a failed reading after a good one wraps. The Go test must catch it,
        # otherwise the test above proves nothing about the clamp.
        source = (HERE / "host_test.go.txt").read_text()
        mutant = source.replace(CLAMP, "\treturn now - start\n}\n")
        self.assertEqual(source.count(CLAMP), 1, "tickDelta's clamp moved: update CLAMP")
        with tempfile.TemporaryDirectory(prefix="hfs-bv4-cpusince-") as work:
            driver = Path(work) / "host_test_without_clamp.go"
            driver.write_text(mutant)
            code, output = go_test(work, driver)
        self.assertNotEqual(code, 0, output)
        self.assertIn(f"--- FAIL: {TEST}", output, output)
        self.assertIn("consumer 18446744073709551", output, output)  # the wrap


if __name__ == "__main__":
    unittest.main()
