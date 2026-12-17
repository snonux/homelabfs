#!/usr/bin/env python3
"""Unit tests for check_readme_size.py; run from this directory."""

from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

import check_readme_size as c

HERE = Path(__file__).resolve().parent


class LimitTests(unittest.TestCase):
    def test_exact_limits_pass(self):
        line = b"x" * 80 + b"\n"
        data = line * 150
        self.assertEqual(c.measure(data), (150, 81 * 150))
        self.assertEqual(c.problems(data, max_bytes=len(data)), [])

    def test_one_line_too_many_fails(self):
        self.assertEqual(c.problems(b"a\n" * 151), ["151 lines > 150"])

    def test_bytes_alone_fail(self):
        # Few lines, but one 2,000-character line per entry: bytes must fail.
        data = (b"y" * 2000 + b"\n") * 7
        self.assertEqual(c.problems(data), [f"{len(data)} bytes > 12288"])

    def test_exact_byte_boundary(self):
        at = b"x" * 12287 + b"\n"
        self.assertEqual(len(at), 12288)
        self.assertEqual(c.problems(at), [])
        self.assertEqual(c.problems(at + b"y"), ["12289 bytes > 12288"])

    def test_both_limits_reported(self):
        data = (b"z" * 100 + b"\n") * 200
        self.assertEqual(len(c.problems(data)), 2)

    def test_unterminated_last_line_counts(self):
        self.assertEqual(c.measure(b"a\nb"), (2, 3))
        self.assertEqual(c.measure(b""), (0, 0))


class CommandTests(unittest.TestCase):
    def run_on(self, data):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "README.md"
            path.write_bytes(data)
            return subprocess.run([sys.executable, str(HERE / "check_readme_size.py"), str(path)],
                                  capture_output=True, text=True, check=False)

    def test_small_file_exits_zero(self):
        result = self.run_on(b"# t\n")
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn("OK", result.stdout)

    def test_large_file_exits_one(self):
        result = self.run_on(b"a\n" * 151)
        self.assertEqual(result.returncode, 1)
        self.assertIn("FAIL", result.stdout)

    def test_missing_file_exits_two(self):
        result = subprocess.run([sys.executable, str(HERE / "check_readme_size.py"), "/nonexistent/README.md"],
                                capture_output=True, text=True, check=False)
        self.assertEqual(result.returncode, 2)


if __name__ == "__main__":
    unittest.main()
