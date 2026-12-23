"""Tests of csi-nfs.sh with a stand-in for the test binary: what each way to end
becomes in the result file. No root, no mount. Run: python3 -m unittest
discover -s tools/integration -p 'test_csi_nfs.py'"""

import os
import signal
import subprocess
import tempfile
import time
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
TestLong*) trap '' $DEAF; sleep 300 & echo $$ $! >"$PIDS/$name"; wait; wait ;;
esac
"""


# A disk that is full for a moment: tee makes the file, writes the first $CUT bytes
# of it and fails.
TEE = """#!/bin/bash
case $1 in
*/TestFail.verdict) head -c "$CUT" >"$1"; echo "tee: $1: No space left on device" >&2; exit 1 ;;
esac
exec /usr/bin/tee "$@"
"""


def alive(pid):
    try:
        return Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[0] != "Z"
    except FileNotFoundError:
        return False


class Result(unittest.TestCase):
    def run_cases(self, cases, prepare=lambda d: None, **more):
        with tempfile.TemporaryDirectory() as d:
            for name, text in (("cases.test", CASES), ("homelabfs", "#!/bin/sh\n")):
                p = Path(d) / name
                p.write_text(text)
                p.chmod(0o755)
            prepare(Path(d))
            env = {k: v for k, v in os.environ.items() if not k.startswith("HFS_CSI_")}
            r = subprocess.run([str(SCRIPT), "run", d], env=env | {"FAKE": cases} | more, capture_output=True, text=True, timeout=60)
            self.stderr = r.stderr
            self.left = {str(p.relative_to(d)) for p in Path(d).rglob("*")}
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

    # B2 of the first review: the failed case was in no line and in no total.
    def test_a_verdict_that_was_not_written_is_a_failure(self):
        with tempfile.TemporaryDirectory() as bin_dir:
            tee = Path(bin_dir) / "tee"
            tee.write_text(TEE)
            tee.chmod(0o755)
            for cut in ("0", "4", "10"):  # nothing, "FAIL", "FAIL TestF"
                with self.subTest(cut=cut):
                    code, lines = self.run_cases("TestPass TestFail", PATH=f"{bin_dir}:{os.environ['PATH']}", CUT=cut)
                    self.assertEqual((code, lines), (1, ["PASS TestPass", "FAIL TestFail: no verdict", "total: 1 passed, 1 failed, 0 skipped"]))

    # N8: DIR can be a directory in use, and "run" is root.
    def test_only_its_own_logs_are_deleted(self):
        def foreign_logs(d):
            (d / "logs").mkdir()
            (d / "logs" / "mine").write_text("x")

        code, _ = self.run_cases("TestPass", foreign_logs)
        self.assertEqual(code, 2)
        self.assertIn("logs/mine", self.left)
        self.assertNotIn("result.txt", self.left)

        code, lines = self.run_cases("TestPass", lambda d: (d / "result.txt").write_text("mine\n"))
        self.assertEqual((code, lines), (2, []))
        self.assertNotIn("logs", self.left)

    def test_a_second_run_replaces_the_first(self):
        def first(d):
            env = {k: v for k, v in os.environ.items() if not k.startswith("HFS_CSI_")}
            subprocess.run([str(SCRIPT), "run", str(d)], env=env | {"FAKE": "TestFail TestOther"}, capture_output=True, timeout=60)

        code, lines = self.run_cases("TestPass", first)
        self.assertEqual((code, lines), (0, ["PASS TestPass", "total: 1 passed, 0 failed, 0 skipped"]))
        self.assertNotIn("logs/TestFail.log", self.left)

    # N7: xargs went on with the remaining cases. With DEAF=TERM a case and its child
    # ignore SIGTERM, so only the final SIGKILL to the group ends them.
    def test_a_signal_to_the_script_alone_ends_the_cases(self):
        for sig, deaf in ((signal.SIGTERM, "CHLD"), (signal.SIGINT, "CHLD"), (signal.SIGHUP, "CHLD"), (signal.SIGTERM, "TERM")):
            with self.subTest(sig=sig.name, deaf=deaf), tempfile.TemporaryDirectory() as d:
                self.signalled(Path(d), sig, deaf)

    def signalled(self, d, sig, deaf):
        for name, text in (("cases.test", CASES), ("homelabfs", "#!/bin/sh\n")):
            (d / name).write_text(text)
            (d / name).chmod(0o755)
        (d / "pids").mkdir()
        env = {k: v for k, v in os.environ.items() if not k.startswith("HFS_CSI_")}
        env |= {"FAKE": "TestLongA TestLongB TestLongC", "PIDS": str(d / "pids"), "DEAF": deaf}
        with subprocess.Popen([str(SCRIPT), "run", str(d)], env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, start_new_session=True) as p:
            try:
                deadline = time.monotonic() + 20
                pids = []
                while len(pids) < 4 and time.monotonic() < deadline:  # two cases, each with a child
                    pids = [int(x) for f in (d / "pids").iterdir() for x in f.read_text().split()]
                    time.sleep(0.05)
                self.assertEqual(len(pids), 4)
                p.send_signal(sig)
                _, err = p.communicate(timeout=30)
                self.assertEqual(p.returncode, 128 + sig, err)
                # A killed process can be there for a moment longer than the script.
                deadline = time.monotonic() + 10
                while any(alive(x) for x in pids) and time.monotonic() < deadline:
                    time.sleep(0.05)
                self.assertEqual([x for x in pids if alive(x)], [])
                self.assertEqual(len(list((d / "pids").iterdir())), 2, "another case was started")
                self.assertFalse((d / "result.txt").exists())
                self.assertIn("/var/tmp/hfs-csi-", err)
            finally:
                for f in (d / "pids").iterdir():
                    for x in f.read_text().split():
                        if alive(x):
                            os.kill(int(x), signal.SIGKILL)
                p.kill()

    # N5: such a mount is copied into every case and counts as left behind.
    def test_other_nfs_mounts_are_named_first(self):
        self.run_cases("TestPass")
        self.assertIn("NFSv3", self.stderr.splitlines()[0])

    def test_no_case_is_an_error(self):
        code, _ = self.run_cases("")
        self.assertEqual(code, 2)


if __name__ == "__main__":
    unittest.main()
