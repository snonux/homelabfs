"""Tests of csi-nfs.sh with a stand-in for the test binary: what each way to end
becomes in the result file. No root, no mount. Run: python3 -m unittest
discover -s tools/integration -p 'test_csi_nfs.py'"""

import os
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "csi-nfs.sh"

# Go prints the reason of a skip before the verdict line.
CASES = """#!/bin/bash
if [ "$1" = -test.list ]; then
	for c in $FAKE; do echo "$c"; done
	echo "ok  	fake	0.1s"
	exit 0
fi
name=${2#^}; name=${name%$}
case $name in
TestPass) echo "--- PASS: $name (0.1s)"; echo PASS ;;
TestSkip) echo "    lab_test.go:12: this machine lacks root"; echo "--- SKIP: $name (0.0s)"; echo PASS ;;
TestFail) echo "--- FAIL: $name (0.1s)"; exit 1 ;;
TestSilent) echo "testing: warning: no tests to run"; echo PASS ;;
TestLate) echo "--- PASS: $name (0.1s)"; exit 3 ;;
TestKilled) kill -9 $$ ;;
TestOther) echo "--- PASS: TestOtherName (0.1s)" ;;
esac
"""


class Result(unittest.TestCase):
    def run_cases(self, cases):
        with tempfile.TemporaryDirectory() as d:
            for name, text in (("cases.test", CASES), ("homelabfs", "#!/bin/sh\n")):
                p = Path(d) / name
                p.write_text(text)
                p.chmod(0o755)
            env = {k: v for k, v in os.environ.items() if not k.startswith("HFS_CSI_")}
            r = subprocess.run([str(SCRIPT), "run", d], env=env | {"FAKE": cases}, capture_output=True, text=True, timeout=60)
            result = Path(d) / "result.txt"
            return r.returncode, result.read_text().splitlines()[1:] if result.exists() else r.stderr

    def test_every_end_has_its_name(self):
        code, lines = self.run_cases("TestPass TestSkip TestFail TestSilent TestLate TestKilled TestOther")
        self.assertEqual(code, 1)
        self.assertEqual(lines[0], "PASS TestPass")
        self.assertEqual(lines[1], "SKIP TestSkip: this machine lacks root")
        for line, name in zip(lines[2:7], ("TestFail", "TestSilent", "TestLate", "TestKilled", "TestOther")):
            self.assertTrue(line.startswith(f"FAIL {name}: "), line)
        self.assertEqual(lines[7:], ["total: 1 passed, 5 failed, 1 skipped"])

    def test_only_skips_is_no_success(self):
        code, lines = self.run_cases("TestSkip")
        self.assertEqual((code, lines[-1]), (77, "total: 0 passed, 0 failed, 1 skipped"))

    def test_passed_with_a_skip(self):
        code, lines = self.run_cases("TestPass TestSkip")
        self.assertEqual((code, lines[-1]), (0, "total: 1 passed, 0 failed, 1 skipped"))

    def test_no_case_is_an_error(self):
        code, _ = self.run_cases("")
        self.assertEqual(code, 2)


if __name__ == "__main__":
    unittest.main()
