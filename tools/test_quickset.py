"""Tests of quickset.py: which tests a change touches."""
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


if __name__ == "__main__":
    unittest.main()
