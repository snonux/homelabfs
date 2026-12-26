"""Tests of quickset.py: which tests a change touches, and what a failure tells."""
import contextlib
import io
import json
import os
import re
import shutil
import tempfile
import unittest
from unittest.mock import patch

import quickset

TEXT = """package a

import "testing"

func TestOne(t *testing.T) {
\tone()
}

func helper() {
\ttwo()
}

// TestTwo says why.
func TestTwo(t *testing.T) {
\tthree()
}
"""


class RootPackage(unittest.TestCase):
    def test_magefile_uses_the_repository_root(self):
        with patch.object(quickset, 'git', side_effect=['magefile.go\n', '']):
            _, packages, notes, _ = quickset.plan('base')
        self.assertEqual(packages, {'.'})
        self.assertIn('.: code changed and no test of the package did', notes)


class Canary(unittest.TestCase):
    def test_b2_even_without_go_changes(self):
        with patch.object(quickset, 'plan', return_value=({}, set(), [], False)):
            checks, _, _ = quickset.steps('base')
        self.assertIn(['python3', '-B', 'tools/lab/guestgate_eval.py', 'evaluate',
                       'docs/lab/results/20261223-guest-gate-r9'], [command for _, command, _ in checks])


class TestsOf(unittest.TestCase):
    def check(self, lines, names, other):
        self.assertEqual(quickset.tests_of(TEXT, set(lines)), (names, other))

    def test_body(self):
        self.check([6], {"TestOne"}, False)

    def test_new_file(self):
        self.check(range(1, 17), {"TestOne", "TestTwo"}, True)

    def test_helper(self):
        self.check([10], set(), True)

    def test_comment_blank_import(self):
        self.check([2, 3, 8, 13], set(), False)

    def test_place_of_a_deletion_at_the_end(self):
        self.check([17], set(), False)


class OneLine(unittest.TestCase):
    """gofmt leaves a short function on one line; seven such tests were not run on 2026-12-24."""

    TEXT = "package a\n\nfunc TestA(t *testing.T) { both(t, false) }\nfunc TestB(t *testing.T) { both(t, true) }\n\nfunc both(t *testing.T, on bool) {\n\tone()\n}\n"

    def test_each_is_a_function_of_its_own(self):
        self.assertEqual(quickset.tests_of(self.TEXT, {3}), ({"TestA"}, False))
        self.assertEqual(quickset.tests_of(self.TEXT, {4}), ({"TestB"}, False))
        self.assertEqual(quickset.tests_of(self.TEXT, {3, 4, 7}), ({"TestA", "TestB"}, True))

    def test_the_body_they_share_is_a_helper(self):
        self.assertEqual(quickset.tests_of(self.TEXT, {7}), (set(), True))


class Gone(unittest.TestCase):
    def test_only_a_name_that_no_file_has(self):
        self.assertEqual(quickset.names_at_head({"TestCrashSeeds", "TestThatNeverWas"}), {"TestCrashSeeds"})


class Told(unittest.TestCase):
    """As go test -v prints parallel cases: the failed one's log is far above the end."""

    def lines(self, middle):
        out = ["=== RUN   TestCrash"]
        out += [f"=== RUN   TestCrash/seed_{i}" for i in range(100)]
        for i in range(100):
            out += [f"=== NAME  TestCrash/seed_{i}", f"    crash_test.go:9: seed {i} says {'LOST' if i == 7 else 'fine'}"]
            out += middle if i == 50 else []
        out += ["--- FAIL: TestCrash (9.00s)"]
        return out + [f"    --- {'FAIL' if i == 7 else 'PASS'}: TestCrash/seed_{i} (0.10s)" for i in range(100)] + ["FAIL"]

    def test_failed_case_and_its_log(self):
        got = quickset.cause(self.lines([]))
        self.assertIn("    crash_test.go:9: seed 7 says LOST", got)
        self.assertIn("    --- FAIL: TestCrash/seed_7 (0.10s)", got)
        self.assertFalse([line for line in got if "says fine" in line])

    def test_panic_and_race(self):
        for first in ("panic: test timed out after 4m40s", "fatal error: out of memory", "WARNING: DATA RACE"):
            got = quickset.cause(self.lines([first, "goroutine 7 [running]:"]))
            self.assertIn(first, got)
            self.assertIn("goroutine 7 [running]:", got)

    def test_all_of_it_is_kept(self):
        out = "\n".join(self.lines([]))
        told = quickset.told("fixed internal/storage/storagecrash", out)
        path = re.match(r"all \d+ lines: (/\S+quickset-fixed-internal-storage-storagecrash-\S+\.log)\n", told)[1]
        self.addCleanup(os.remove, path)
        with open(path) as f:
            self.assertEqual(f.read(), out)
        self.assertLess(told.index("seed 7 says LOST"), told.index("the end:"))

    def test_short_output_is_told_whole(self):
        self.assertEqual(quickset.told("vet", "a\nb"), "a\nb")



class Lint(unittest.TestCase):
    """jl5: 2.14.0 said "clean" where 2.15.0 names dropped errors of channel receives."""

    def test_a_linter_that_is_missing_or_too_old_is_refused_by_name(self):
        for found, why in ((None, "is missing"), ("2.14.0\n", "golangci-lint 2.14.0 is too old: 2.15.0 or newer"),
                           ("1.64.8", "too old"), ("v2.9.9", "too old"), ("", "does not say its version"),
                           ("unknown", "does not say its version"), ("no answer after 60 s", "does not say")):
            with self.subTest(found=found):
                self.assertIn(why, quickset.lint_refusal(found))

    def test_a_linter_that_is_new_enough(self):
        for found in ("2.15.0\n", "2.16.0", "v2.15.1", "3.0.0", "2.100.0", "10.0.0"):
            with self.subTest(found=found):
                self.assertEqual(quickset.lint_refusal(found), "")

    def test_every_finding_is_shown_and_the_lower_bound_is_not_lowered(self):
        self.assertEqual(quickset.LINT_ALL, ["--max-same-issues", "0", "--max-issues-per-linter", "0"])
        self.assertGreaterEqual(quickset.LINT_MIN, (2, 15, 0))
        with open(quickset.__file__) as f:
            text = f.read()
        self.assertIn('"run", *LINT_ALL, f"--new-from-rev={base}"', text)



def events(*rows):
    return "".join(json.dumps(r) + "\n" for r in rows)


class Skips(unittest.TestCase):
    """hl5: 358 tests that need a mount were skipped for weeks, and the quick set did not say so."""

    OUT = "not json: a line of the go command\n" + events(
        {"Action": "run", "Package": "p", "Test": "TestA"},
        {"Action": "output", "Package": "p", "Test": "TestA", "Output": "=== RUN   TestA\n"},
        {"Action": "output", "Package": "p", "Test": "TestA", "Output": "    a_test.go:12: no tmpfs: operation not permitted\n"},
        {"Action": "output", "Package": "p", "Test": "TestA", "Output": "--- SKIP: TestA (0.00s)\n"},
        {"Action": "skip", "Package": "p", "Test": "TestA"},
        {"Action": "output", "Package": "p", "Test": "TestB/sub", "Output": "    b_test.go:7: first line\n"},
        {"Action": "output", "Package": "p", "Test": "TestB/sub", "Output": "    b_test.go:9: needs root\n"},
        {"Action": "skip", "Package": "p", "Test": "TestB/sub"},
        {"Action": "pass", "Package": "p", "Test": "TestB"},
        {"Action": "skip", "Package": "p", "Test": "TestC"},
        {"Action": "output", "Package": "p", "Output": "ok  \tp\t0.1s\n"},
        {"Action": "skip", "Package": "q"},  # a package without test files is no skipped test
        [1], 7)

    def setUp(self):
        quickset.SKIPS.clear()
        self.addCleanup(quickset.SKIPS.clear)

    def test_the_text_and_every_skipped_test_with_its_last_reason(self):
        text, skipped = quickset.read_json(self.OUT)
        self.assertEqual(skipped, {"TestA": "no tmpfs: operation not permitted", "TestB/sub": "needs root",
                                   "TestC": "(the test logged no reason)"})
        self.assertTrue(text.startswith("not json: a line of the go command\n=== RUN   TestA\n"))
        self.assertIn("--- SKIP: TestA (0.00s)\n", text)  # what the fixed set looks for
        self.assertTrue(text.endswith("ok  \tp\t0.1s\n[1]\n7\n"))

    def test_a_reason_without_what_differs_between_runs(self):
        self.assertEqual(quickset.reason("no tmpfs at /tmp/hfs-qab/n1/x: errno 1, pid 48213", "/tmp/hfs-qab"),
                         "no tmpfs at TMPDIR: errno 1, pid N")

    def test_the_second_run_takes_exactly_the_skipped_tests_into_a_namespace(self):
        step = ("package internal/a", quickset.go_test("internal/a", "-short"), {"X": "1"})
        name, command, env = quickset.again(step, {"TestB/sub": "", "TestA": "", "TestB/other": ""})
        self.assertEqual(command, ["unshare", "-rm", "--fork", "--kill-child", "go", "test", "-json", "-count=1",
                                   f"-timeout={quickset.LIMIT}s", "-short", "-run", "^(TestA|TestB)$", "./internal/a"])
        self.assertEqual((name, env), ("package internal/a, 2 skipped tests again in a namespace", {"X": "1"}))
        changed = ("changed tests internal/powercut", quickset.go_test("internal/powercut", "-run", "^(TestA|TestZ)$"), {})
        self.assertEqual(quickset.again(changed, {"TestZ": ""})[1][4:],
                         ["go", "test", "-json", "-count=1", f"-timeout={quickset.LIMIT}s", "-run", "^(TestZ)$", "./internal/powercut"])

    def test_only_a_skip_that_names_a_mount_goes_into_the_namespace(self):
        """Root of a user namespace is not root: tests that need a port below 1024 or another uid fail there."""
        for why, yes in (("no tmpfs: operation not permitted", True), ("no bind mount: operation not permitted", True),
                         ("NOT TESTED against the kernel's mounts: needs root", True), ("needs root to mount", True),
                         ("THE UMOUNT COMMAND WAS NOT TESTED WITH A KERNEL: it needs root", True),
                         ("set HFS_POWERCUT_LOOP=1 (root, loop devices, 4 GiB in /dev/shm)", True),
                         ("needs root", False), ("binding a source port below 1024 needs root", False),
                         ("needs root to give the socket to another uid", False), ("set HFS_CSI_NFS=1 (root and an NFS client)", False),
                         ("private subprocess entry point", False), ("(the test logged no reason)", False)):
            self.assertEqual(bool(quickset.MOUNT.search(why)), yes, why)

    def test_which_steps_go_into_a_namespace(self):
        for name, yes in (("package internal/a", True), ("changed tests internal/powercut", True),
                          ("changed tests internal/a", False), ("fixed internal/powercut", False), ("vet", False)):
            self.assertEqual(quickset.in_namespace(name), yes, name)

    def test_it_always_says_how_many_and_why_most_frequent_first(self):
        self.assertEqual(quickset.skipped_lines(), ["SKIPPED 0 tests"])
        quickset.SKIPS.update({("a", "T1"): "needs root", ("a", "T2"): "no tmpfs", ("b", "T1"): "no tmpfs",
                               ("b", "T3/x"): "no tmpfs", ("c", "T"): "a reason"})
        self.assertEqual(quickset.skipped_lines(), [
            "SKIPPED 5 tests (subtests count) for 3 reasons; a skip is not a pass:",
            "     3  no tmpfs  [a 1, b 2]", "     1  a reason  [c 1]", "     1  needs root  [a 1]"])


GO_TEST = """package m

import (
\t"os"
\t"syscall"
\t"testing"
)

func TestMount(t *testing.T) {
\tdir := t.TempDir()
\tif err := syscall.Mount("tmpfs", dir, "tmpfs", 0, "size=1m"); err != nil {
\t\tt.Skipf("no tmpfs: %v", err)
\t}
\tdefer syscall.Unmount(dir, 0)
\tif err := os.WriteFile(dir+"/f", []byte("x"), 0o600); err != nil {
\t\tt.Fatal(err)
\t}
}

func TestNever(t *testing.T) { t.Skip("set HFS_NEVER=1") }

func TestPlain(t *testing.T) {}
"""


def mounts():
    with open("/proc/self/mountinfo") as f:
        return f.read()


class Namespace(unittest.TestCase):
    """A real go test: a test that needs a mount runs in the namespace, and nothing stays mounted."""

    def test_a_skipped_mount_test_runs_in_the_namespace(self):
        if why := quickset.namespace_refusal():
            self.skipTest("this machine allows no user namespace: " + why)
        if not shutil.which("go"):
            self.skipTest("no go")
        quickset.SKIPS.clear()
        self.addCleanup(quickset.SKIPS.clear)
        before = mounts()
        with tempfile.TemporaryDirectory(prefix="hfs-qt", dir="/tmp") as tmp, contextlib.redirect_stdout(io.StringIO()) as said:
            os.mkdir(tmp + "/m")
            for name, text in (("go.mod", "module m\n\ngo 1.24\n"), ("m_test.go", GO_TEST)):
                with open(f"{tmp}/m/{name}", "w") as f:
                    f.write(text)
            here = os.getcwd()
            self.addCleanup(os.chdir, here)
            os.chdir(tmp + "/m")
            step = ("package .", quickset.go_test("."), {"GOFLAGS": "-mod=mod"})
            unprivileged = os.geteuid() != 0
            self.assertTrue(quickset.run(step, tmp, namespace=True))
            if unprivileged:  # the first run could not mount, the second could
                self.assertIn("PASS package ., 1 skipped tests again in a namespace", said.getvalue())
            self.assertEqual(quickset.SKIPS, {(".", "TestNever"): "set HFS_NEVER=1"})
            quickset.SKIPS.clear()
            self.assertTrue(quickset.run(step, tmp, namespace=False))
            if unprivileged:
                self.assertEqual(sorted(quickset.SKIPS), [(".", "TestMount"), (".", "TestNever")])
                self.assertRegex(quickset.SKIPS[(".", "TestMount")], "^no tmpfs: ")
            os.chdir(here)
        self.assertEqual(mounts(), before)


if __name__ == "__main__":
    unittest.main()
