"""Tests of quickset.py: which tests a change touches, and what a failure tells."""
import os
import re
import unittest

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
        text = open(quickset.__file__).read()
        self.assertIn('"run", *LINT_ALL, f"--new-from-rev={base}"', text)


if __name__ == "__main__":
    unittest.main()
