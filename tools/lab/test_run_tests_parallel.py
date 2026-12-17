#!/usr/bin/env python3
"""Tests for run-tests-parallel.py (task a45).

The end-to-end cases run the real runner on small fake test directories, so
they never start the real tools/lab suite.
"""
import importlib.util
import io
import os
import tempfile
import textwrap
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location("run_tests_parallel", HERE / "run-tests-parallel.py")
RTP = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(RTP)

PASSING = """
import unittest
class T(unittest.TestCase):
    def test_a(self):
        pass
    def test_b(self):
        self.skipTest("fixture skip")
"""


def gone(pid):
    """True if pid no longer runs (a zombie waiting for init counts as gone)."""
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return True
    try:
        stat = Path(f"/proc/{pid}/stat").read_text()
    except OSError:
        return True
    return stat.rsplit(")", 1)[1].split()[0] == "Z"


class PlanTests(unittest.TestCase):
    def test_parallel_longest_first_and_unclassified_alone_first(self):
        counts = {"test_a": 1, "test_b": 1, "test_new": 1,
                  "test_runtime_guard": 1, "test_guest_lock_probe_faults": 1}
        parallel, alone = RTP.plan(counts, {"test_a": 1.0, "test_b": 9.0})
        self.assertEqual(parallel, ["test_b", "test_a"])
        self.assertEqual(alone, ["test_new", "test_guest_lock_probe_faults",
                                 "test_runtime_guard"])

    def test_every_lab_module_is_classified_once(self):
        modules = {p.stem for p in HERE.glob("test*.py")}
        alone = set(RTP.ALONE_ORDER)
        self.assertEqual(len(alone), len(RTP.ALONE_ORDER))
        self.assertEqual(set(RTP.PARALLEL_SAFE) & alone, set())
        self.assertEqual(modules, set(RTP.PARALLEL_SAFE) | alone)

    def test_timing_sensitive_modules_never_run_in_parallel(self):
        for module in ("test_guest_lock_probe", "test_guest_lock_probe_faults",
                       "test_guest_lock_probe_report", "test_guest_lock_probe_sheet",
                       "test_check_lock_report", "test_check_lock_stream",
                       "test_runtime_guard", "test_wait_lab_ready",
                       # Bounds of 10 s or less inside sheet text (review round 1):
                       "test_evidence_archive", "test_sheet_pass_lines",
                       "test_p10_dryrun", "test_sheet_pass"):
            self.assertNotIn(module, RTP.PARALLEL_SAFE)
            self.assertIn(module, RTP.ALONE_ORDER)


class ParseTests(unittest.TestCase):
    def test_results(self):
        self.assertEqual(RTP.parse("..\n----\nRan 2 tests in 0.1s\n\nOK\n"), (2, 0, True))
        self.assertEqual(RTP.parse("Ran 5 tests in 1.0s\n\nOK (skipped=3)\n"), (5, 3, True))
        self.assertEqual(RTP.parse("x\nRan 4 tests in 1.0s\n\nFAILED (failures=1, skipped=2)\n"),
                         (4, 2, False))
        self.assertEqual(RTP.parse("x\nRan 1 test in 0.0s\n\nFAILED (errors=1)\n"), (1, 0, False))
        self.assertEqual(RTP.parse("\nRan 0 tests in 0.0s\n\nNO TESTS RAN\n"), (0, 0, True))

    def test_no_or_two_results_is_none(self):
        self.assertIsNone(RTP.parse("Traceback\nKilled\n"))
        self.assertIsNone(RTP.parse("Ran 1 test in 0.0s\nOK\nRan 1 test in 0.0s\nOK\n"))


class CheckTests(unittest.TestCase):
    def ok(self, module, ran, skipped=0):
        return {"module": module, "status": "ok", "ran": ran, "skipped": skipped}

    def test_matching_counts_pass(self):
        self.assertEqual(RTP.check({"a": 2, "b": 1}, [self.ok("a", 2, 1), self.ok("b", 1)],
                                   expect_tests=3, expect_skipped=1), [])

    def test_each_mismatch_is_reported(self):
        counts = {"a": 2, "b": 1, "c": 1}
        results = [self.ok("a", 3), {"module": "b", "status": "failed", "ran": 1, "skipped": 0},
                   self.ok("d", 1)]
        problems = RTP.check(counts, results, expect_tests=3, expect_skipped=1)
        self.assertEqual(problems, [
            "a: ran 3 tests, discovery found 2",
            "b: failed",
            "c: not run",
            "d: run but not discovered",
            "total: ran 5 tests, discovery found 4",
            "total: ran 5 tests, expected 3",
            "total: skipped 0 tests, expected 1",
        ])


class EndToEndTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.dir = Path(self.tmp.name)

    def write(self, name, source):
        (self.dir / name).write_text(textwrap.dedent(source))

    def run_main(self, *extra, safe=None):
        log = io.StringIO()
        status = RTP.main(["--start-dir", str(self.dir), "--workers", "2"] + list(extra),
                          log=log, parallel_safe=safe if safe is not None else {"test_one": 1.0})
        return status, log.getvalue()

    def test_all_pass_and_counts_match(self):
        self.write("test_one.py", PASSING)
        self.write("test_two.py", PASSING)
        status, log = self.run_main("--expect-tests", "4", "--expect-skipped", "2")
        self.assertEqual(status, 0, log)
        self.assertIn("parallel 1 on 2 workers, then 1 alone", log)
        self.assertIn("unclassified, run alone: test_two", log)
        self.assertIn("Ran 4 tests in 2 modules, skipped 2", log)
        self.assertIn("\nOK (same test count", log)

    def test_expected_count_differs_fails(self):
        self.write("test_one.py", PASSING)
        status, log = self.run_main("--expect-tests", "3")
        self.assertEqual(status, 1, log)
        self.assertIn("total: ran 2 tests, expected 3", log)

    def test_failing_module_fails_and_shows_its_output(self):
        self.write("test_one.py", PASSING)
        self.write("test_bad.py", """
            import unittest
            class T(unittest.TestCase):
                def test_x(self):
                    self.assertEqual(1, 2, "bad-marker")
            """)
        status, log = self.run_main()
        self.assertEqual(status, 1, log)
        self.assertIn("test_bad: failed", log)
        self.assertIn("bad-marker", log)

    def test_child_count_differs_from_discovery_fails(self):
        # One extra test exists only in the child: the runner puts the start
        # directory on the child's PYTHONPATH, discovery does not. (A plain
        # "PYTHONPATH is set" check passed wrongly under the runner itself.)
        self.write("test_one.py", PASSING + """
import os
here = os.path.dirname(os.path.abspath(__file__))
if here in os.environ.get("PYTHONPATH", "").split(os.pathsep):
    class Extra(unittest.TestCase):
        def test_extra(self):
            pass
""")
        status, log = self.run_main(safe={})
        self.assertEqual(status, 1, log)
        self.assertIn("test_one: ran 3 tests, discovery found 2", log)

    def test_import_error_fails_discovery(self):
        self.write("test_one.py", PASSING)
        self.write("test_broken.py", "import no_such_module_a45\n")
        status, log = self.run_main()
        self.assertEqual(status, 1, log)
        self.assertIn("discovery error", log)

    def test_module_timeout_kills_the_process_group_and_fails(self):
        # Mutant M3: the hanging child and its own child must both be gone.
        self.write("test_one.py", """
            import os, subprocess, time, unittest
            class T(unittest.TestCase):
                def test_hang(self):
                    here = os.path.dirname(os.path.abspath(__file__))
                    grandchild = subprocess.Popen(["sleep", "600"])
                    with open(os.path.join(here, "pids.tmp"), "w") as f:
                        f.write("%d %d" % (os.getpid(), grandchild.pid))
                    os.rename(os.path.join(here, "pids.tmp"), os.path.join(here, "pids"))
                    time.sleep(600)
            """)
        status, log = self.run_main("--module-timeout", "3")
        self.assertEqual(status, 1, log)
        self.assertIn("test_one: timeout after 3s", log)
        for pid in map(int, (self.dir / "pids").read_text().split()):
            self.assertTrue(gone(pid), f"pid {pid} still runs after the timeout")

    def test_alone_modules_overlap_no_other_module(self):
        # Mutant M1 (alone modules sent to the pool) must fail here. The
        # parallel fixtures wait for each other (a barrier, bounded at 60 s),
        # which proves the pool runs them together without a tight timing
        # assumption; the alone fixtures only record their span.
        timed = """
            import glob, os, time, unittest
            HERE = os.path.dirname(os.path.abspath(__file__))
            class T(unittest.TestCase):
                def test_t(self):
                    began = time.time()
                    if __name__.startswith("test_p"):
                        open(os.path.join(HERE, "started-" + __name__), "w").close()
                        deadline = time.monotonic() + 60
                        while len(glob.glob(os.path.join(HERE, "started-*"))) < 3:
                            self.assertLess(time.monotonic(), deadline, "barrier")
                            time.sleep(0.01)
                    time.sleep(0.2)
                    with open(os.path.join(HERE, "times.log"), "a") as f:
                        f.write("%s %r %r\\n" % (__name__, began, time.time()))
            """
        names = ["test_p1", "test_p2", "test_p3", "test_a1", "test_a2", "test_a3"]
        for name in names:
            self.write(name + ".py", timed)
        status, log = self.run_main("--workers", "4", safe={"test_p1": 3.0, "test_p2": 2.0,
                                                             "test_p3": 1.0})
        self.assertEqual(status, 0, log)
        spans = {}
        for line in (self.dir / "times.log").read_text().splitlines():
            name, began, ended = line.split()
            spans[name] = (float(began), float(ended))
        self.assertEqual(sorted(spans), sorted(names))
        for alone in ("test_a1", "test_a2", "test_a3"):
            for other in names:
                if other != alone:
                    a, o = spans[alone], spans[other]
                    self.assertTrue(a[1] <= o[0] or o[1] <= a[0],
                                    f"{alone} {a} overlaps {other} {o}")

    def test_ok_output_with_nonzero_exit_fails(self):
        # Mutant M2: an "OK" line alone must not count as success.
        self.write("test_one.py", PASSING + """
import atexit, os
here = os.path.dirname(os.path.abspath(__file__))
if here in os.environ.get("PYTHONPATH", "").split(os.pathsep):
    atexit.register(lambda: os._exit(3))
""")
        status, log = self.run_main()
        self.assertEqual(status, 1, log)
        self.assertIn("test_one: failed", log)

    def test_module_without_unittest_result_fails(self):
        # Mutant M7: exits 0 in the child without printing a result.
        self.write("test_one.py", PASSING + """
import os
here = os.path.dirname(os.path.abspath(__file__))
if here in os.environ.get("PYTHONPATH", "").split(os.pathsep):
    os._exit(0)
""")
        status, log = self.run_main()
        self.assertEqual(status, 1, log)
        self.assertIn("test_one: no unittest result (exit 0)", log)

    def test_discovery_exit_status_fails_closed(self):
        # Mutant M5: discovery that exits non-zero is reported, not parsed.
        # (os._exit: the loader would catch SystemExit as a _FailedTest.)
        self.write("test_one.py", "import os\nos._exit(3)\n")
        status, log = self.run_main()
        self.assertEqual(status, 1, log)
        self.assertIn("FAILED: discovery failed", log)

    def test_module_without_tests_matches_serial(self):
        # Python 3.12+ exits 5 ("NO TESTS RAN"); the serial run still passes.
        self.write("test_one.py", PASSING)
        self.write("test_empty.py", "import unittest\n")
        status, log = self.run_main()
        self.assertEqual(status, 0, log)
        self.assertIn("test_empty                               ran 0, skipped 0", log)

    def test_package_directory_is_refused(self):
        self.write("test_one.py", PASSING)
        (self.dir / "pkg").mkdir()
        (self.dir / "pkg" / "__init__.py").write_text("")
        status, log = self.run_main()
        self.assertEqual(status, 1, log)
        self.assertIn("package directory", log)


if __name__ == "__main__":
    unittest.main()
