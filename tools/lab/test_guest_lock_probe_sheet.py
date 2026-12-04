"""9r4: the documented T6 and T8 run-sheet lines, run in the sheet's real wrapper.

Each line is pasted into the zq3-r28 wrapper text and started by another bash,
as an operator's shell does, so quoting errors show up. Only the paths and the
session file differ; its rocky is a local stand-in. Nothing here is a live run.
"""
import errno
import json
import os
import signal
import subprocess
import sys
import time
import unittest

from test_guest_lock_probe_report import CHECKS, HERE, SCRIPT, WRAPPER, ProbeRun

FILL = "/home/paul/tmp/claude/hfs-xz3-20261128-r28/zq3-r28-fill"
# The wrapper exactly as the zq3-r28 sheet gives it.
SHEET_WRAPPER = ("bash -c 'source " + FILL + "/session.sh && { test ! -e " + FILL +
                 "/vars.env || source " + FILL + "/vars.env; } && <the sheet line>'")
R28_SHEET = (HERE.parents[1] / "docs" / "lab" / "results" / "20261129-zq3-r28-filled-plan"
             / "run-sheet.md")
STEPS = {"T6 lock probe": ("t6-lock", "lock-m0.json"),
         "T8 lock refusal": ("t8-lock-refusal", "lock-m1-t8.json")}
OUTPUTS = ("json", "status", "verdict", "check")


def sheet_lines(step):
    """The run-sheet lines for step, exactly as the document gives them."""
    text = (HERE.parents[1] / "docs" / "lab" / "Guest-lock-probe.md").read_text()
    block = text.split("# ==== BEGIN %s " % step)[1].split("\n", 1)[1]
    return block.split("# ==== END %s " % step)[0].splitlines()


class SheetRun(ProbeRun):
    faults = {}

    def setUp(self):
        super().setUp()
        self.payload = self.base / "payload"

    def prepare(self, step, stub, checkout=HERE.parents[1], extra=""):
        """A new evidence directory and session file for step."""
        self.reset()
        self.name, request = STEPS[step]
        self.evidence = self.base / ("evidence-%d" % time.monotonic_ns())
        self.evidence.mkdir()
        self.step = step
        (self.evidence / request).write_text(json.dumps(self.request()))
        (self.base / "session.sh").write_text(
            "E=%s; S=%s; PROBE='%s -I -B %s'\nrocky() { echo call >> \"$E/calls\"; %s; }\n%s\n" % (
                self.evidence, checkout, sys.executable, WRAPPER, stub, extra))

    def wrapped(self, line):
        return SHEET_WRAPPER.replace(FILL, str(self.base)).replace("<the sheet line>", line)

    def start(self, linger=0):
        """Run every line of the block, each in its own wrapper; join the output."""
        output = ""
        for line in sheet_lines(self.step):
            _, out, err = self.bounded(["bash", "-c", self.wrapped(line)], linger=linger,
                                       env=self.environment(**self.faults))
            output += out.decode() + err
        return output

    def path(self, suffix):
        return self.evidence / (self.name + "." + suffix)

    def read(self, suffix):
        return self.path(suffix).read_bytes()

    def calls(self):
        path = self.evidence / "calls"
        return len(path.read_text().splitlines()) if path.exists() else 0

    def contents(self):
        """Every evidence file and link, to show that nothing changed."""
        return {path.name: os.readlink(path) if path.is_symlink()
                else path.read_bytes() if path.is_file() else "directory"
                for path in sorted(self.evidence.iterdir())}

    def real_report(self, **faults):
        self.reset()
        return self.run_probe(**faults)[1]

    def assert_refused(self, output):
        self.assertNotIn("rc=", output)
        self.assertIn("NOT STARTED", output)
        self.assertIn("could not claim its files", output)

    def assert_uncertain(self, output):
        self.assertNotIn("rc=0", output)
        self.assertNotIn("rc=10", output)


class WrapperTests(unittest.TestCase):
    def test_wrapper_is_the_r28_sheets(self):
        self.assertIn(SHEET_WRAPPER, R28_SHEET.read_text())

    def test_lines_have_no_single_quote(self):
        """One would end the wrapper's own quotes."""
        for step in STEPS:
            for line in sheet_lines(step):
                self.assertNotIn("'", line)


class RefusedStartTests(SheetRun):
    """Finding 3: old results never become a verdict, and are never changed."""

    def test_both_files_stale(self):
        for step in STEPS:
            for faults, status in (({}, b"0\n"), ({"flock": "noop"}, b"10\n")):
                with self.subTest(step=step, status=status):
                    report = self.real_report(**faults)
                    self.prepare(step, "$PROBE")
                    self.path("json").write_bytes(report)
                    self.path("status").write_bytes(status)
                    before = self.contents()
                    output = self.start()
                    self.assertNotIn("rc=", output)
                    self.assert_refused(output)
                    self.assertEqual(self.calls(), 0)
                    after = self.contents()
                    self.assertEqual({name: after[name] for name in before}, before)

    def test_any_existing_output_refuses_the_start(self):
        kinds = {"file": lambda path: path.write_bytes(b"old\n"),
                 "dangling link": lambda path: path.symlink_to(self.base / "nowhere"),
                 "link to a file": lambda path: path.symlink_to(self.payload),
                 "link to /dev/null": lambda path: path.symlink_to("/dev/null"),
                 "directory": lambda path: path.mkdir()}
        self.payload.write_bytes(b"untouched")
        for step in STEPS:
            for suffix in OUTPUTS + ("claim",):
                for kind, make in kinds.items():
                    with self.subTest(step=step, suffix=suffix, kind=kind):
                        self.prepare(step, "$PROBE")
                        make(self.path(suffix))
                        before = self.contents()
                        self.assert_refused(self.start())
                        self.assertEqual(self.calls(), 0)
                        self.assertEqual(self.contents()[self.path(suffix).name],
                                         before[self.path(suffix).name])
                        self.assertEqual(self.payload.read_bytes(), b"untouched")
                        self.assertFalse((self.base / "nowhere").exists())

    @unittest.skipIf(os.geteuid() == 0, "root can write to any directory")
    def test_unwritable_directory_refuses_the_start(self):
        for step in STEPS:
            with self.subTest(step=step):
                self.prepare(step, "$PROBE")
                self.evidence.chmod(0o555)
                try:
                    self.assert_refused(self.start())
                    self.assertEqual(self.calls(), 0)
                finally:
                    self.evidence.chmod(0o755)

    def test_rerun_starts_nothing_and_keeps_the_first_verdict(self):
        for step in STEPS:
            for faults, check in (({}, b"rc=0\n"), ({"flock": "noop"}, b"rc=10\n"),
                                  ({"closes": {"root": errno.EACCES}}, b"rc=20\n")):
                with self.subTest(step=step, check=check):
                    self.faults = faults
                    self.prepare(step, "$PROBE")
                    self.assertIn(check.decode(), self.start())
                    before = self.contents()
                    self.assert_refused(self.start())
                    self.assertEqual(self.contents(), before)
                    self.assertEqual((self.calls(), self.read("check")), (1, check))


class CompletedRunTests(SheetRun):
    def test_real_probe_results(self):
        for step in STEPS:
            for faults, status, rc, verdict in (
                    ({}, 0, 0, "pass"),
                    ({"flock": "noop"}, 10, 10, "fail"),
                    ({"flock": "EINTR"}, 10, 10, "fail"),
                    ({"flock": "KeyError"}, 20, 20, "uncertain"),
                    ({"child_flock": "KeyError"}, 20, 20, "uncertain"),
                    ({"closes": {"root": errno.EACCES}}, 20, 20, "uncertain")):
                with self.subTest(step=step, faults=faults):
                    self.faults = faults
                    self.prepare(step, "$PROBE")
                    output = self.start()
                    self.assertEqual(self.read("status"), b"%d\n" % status)
                    self.assertEqual(self.read("check"), b"rc=%d\n" % rc)
                    self.assertIn("rc=%d\n" % rc, output)
                    saved = json.loads(self.read("verdict"))
                    self.assertTrue(saved["verdict"].startswith(verdict), saved)

    def test_t8_refusal(self):
        self.prepare("T8 lock refusal", "%s -I -B %s" % (sys.executable, SCRIPT))
        self.assertIn("rc=10\n", self.start())
        saved = json.loads(self.read("verdict"))
        self.assertEqual((saved["error"], saved["checks_not_run"]), (
            "Refused: exact mountpoint, 9p source and mount ID required", CHECKS))

    def test_saved_report_is_exactly_the_probes_output(self):
        """The line adds no newline or other byte."""
        self.payload.write_bytes(self.real_report())
        self.prepare("T6 lock probe", "cat %s" % self.payload)
        self.assertIn("rc=0\n", self.start())
        self.assertEqual(self.read("json"), self.payload.read_bytes())

    def test_missing_wrong_or_incomplete_reports_are_uncertain(self):
        self.payload.write_bytes(self.real_report())
        show = "cat %s" % self.payload
        for stub in ("return 1", "return 0", "return 10", "return 20", "return 21",
                     show + "; return 255",           # ssh lost the connection
                     "return 255",
                     show + " | head -c 400",         # cut off; head returns 0
                     show + " | head -c 400; return 10",
                     show + "; return 10", show + "; return 21", show + "; return 20",
                     show + "; echo", show + "; " + show):
            for step in STEPS:
                with self.subTest(step=step, stub=stub):
                    self.prepare(step, stub)
                    self.assertIn("rc=21\n", self.start())
                    self.assertEqual(self.read("check"), b"rc=21\n")

    def test_missing_request_is_uncertain(self):
        self.prepare("T6 lock probe", "$PROBE")
        (self.evidence / "lock-m0.json").unlink()
        self.assertIn("rc=21\n", self.start())
        self.assertEqual(self.calls(), 0)

    def test_failed_checker_is_never_a_result(self):
        self.payload.write_bytes(self.real_report())
        for label, body, rc in (("missing", None, 2), ("crash", "raise SystemError", 1),
                                ("killed", "import os; os.kill(os.getpid(), 9)", 137)):
            for step in STEPS:
                with self.subTest(step=step, checker=label):
                    checkout = self.base / "checkout"
                    (checkout / "tools" / "lab").mkdir(parents=True, exist_ok=True)
                    checker = checkout / "tools" / "lab" / "check-lock-report.py"
                    checker.unlink(missing_ok=True)
                    if body:
                        checker.write_text(body + "\n")
                    self.prepare(step, "cat %s" % self.payload, checkout=checkout)
                    self.assertIn("rc=%d\n" % rc, self.start())

    def fake_checker(self, body):
        checkout = self.base / "checkout"
        (checkout / "tools" / "lab").mkdir(parents=True, exist_ok=True)
        (checkout / "tools" / "lab" / "check-lock-report.py").write_text(body + "\n")
        return checkout

    def test_rc_counts_only_with_its_own_verdict(self):
        """An empty or disagreeing verdict never shows rc=0 or rc=10."""
        self.payload.write_bytes(self.real_report())
        for label, body in (
                ("silent pass", "pass"),
                ("silent fail", "raise SystemExit(10)"),
                ("fail verdict, rc 0", "print('{\"verdict\": \"fail\"}')"),
                ("pass verdict, rc 10", "print('{\"verdict\": \"pass\"}'); raise SystemExit(10)"),
                ("cut-off pass verdict", "import sys; sys.stdout.write('{\"verdict\": \"pa')")):
            for step in STEPS:
                with self.subTest(step=step, checker=label):
                    self.prepare(step, "cat %s" % self.payload, checkout=self.fake_checker(body))
                    output = self.start()
                    self.assert_uncertain(output)
                    self.assertIn("UNCERTAIN", output)

    def test_checker_output_is_shown_bounded_and_only_from_a_plain_file(self):
        self.payload.write_bytes(self.real_report())
        good = self.base / "good-verdict"
        good.write_text('{"verdict": "pass"}\n')
        for label, body in (
                ("huge verdict", "import sys; sys.stdout.write('{' + ' ' * 1000000 + "
                                 "'\"verdict\": \"pass\"}')"),
                ("verdict made a FIFO", "import os, sys; os.unlink(sys.argv[1]); os.mkfifo(sys.argv[1])"),
                ("verdict made a link to a pass", "import os, sys; os.unlink(sys.argv[1]); "
                                                  "os.symlink(%r, sys.argv[1])" % str(good))):
            for step in STEPS:
                with self.subTest(step=step, checker=label):
                    checkout = self.fake_checker(body.replace("sys.argv[1]", "VERDICT"))
                    script = checkout / "tools" / "lab" / "check-lock-report.py"
                    script.write_text("import sys\nVERDICT = sys.argv[1][:-4] + 'verdict'\n"
                                      + script.read_text())
                    self.prepare(step, "cat %s" % self.payload, checkout=checkout)
                    output = self.start()
                    self.assertLess(len(output), 20000)
                    self.assert_uncertain(output)

    def test_verdict_replaced_after_the_claim_is_never_read_unbounded(self):
        """A device or link in place of a saved file is not displayed or counted."""
        self.payload.write_bytes(self.real_report())
        for target in ("/dev/zero", "/dev/urandom"):
            for step in STEPS:
                with self.subTest(step=step, target=target):
                    verdict = '"$E/%s.verdict"' % STEPS[step][0]
                    self.prepare(step, "rm %s; ln -s %s %s; cat %s" % (
                        verdict, target, verdict, self.payload))
                    output = self.start()
                    self.assertLess(len(output), 4096)
                    self.assert_uncertain(output)

    def test_failed_tee_or_display_never_changes_the_saved_verdict(self):
        """The line saves files itself; tee and cat decide nothing."""
        self.payload.write_bytes(self.real_report(flock="noop"))
        for command in ("tee", "cat"):
            with self.subTest(command=command):
                self.prepare("T6 lock probe", "/usr/bin/cat %s; return 10" % self.payload,
                             extra="%s() { return 1; }" % command)
                self.start()
                self.assertEqual(self.read("check"), b"rc=10\n")

    def test_tee_success_cannot_hide_a_failed_probe(self):
        self.prepare("T6 lock probe", "tee /dev/null < /dev/null; return 1")
        self.assertIn("rc=21\n", self.start())
        self.assertEqual(self.read("status"), b"1\n")

    def test_session_shell_options_change_nothing(self):
        self.payload.write_bytes(self.real_report(flock="noop"))
        for options in ("set -e", "set -uo pipefail", "set -C", "set -euC -o pipefail"):
            with self.subTest(options=options):
                self.prepare("T6 lock probe", "/usr/bin/cat %s; return 10" % self.payload,
                             extra=options)
                self.assertIn("rc=10\n", self.start())

    def test_failed_saves_give_no_rc(self):
        """Replace each file the line still has to write with a directory."""
        self.payload.write_bytes(self.real_report())
        for suffix in ("status", "verdict", "check"):
            for step in STEPS:
                with self.subTest(step=step, suffix=suffix):
                    target = '"$E/%s.%s"' % (STEPS[step][0], suffix)
                    self.prepare(step, "rm %s; mkdir %s; cat %s" % (target, target, self.payload))
                    output = self.start()
                    self.assert_uncertain(output)
                    if suffix != "verdict":
                        self.assertNotIn("rc=", output)
                        self.assertIn("UNCERTAIN", output)


class InterruptedRunTests(SheetRun):
    """A run that ends before its verdict leaves nothing to use or rerun."""

    def survivor(self, parent_dies, hold=0.6):
        """A stand-in ssh that outlives a killed shell and then writes a full pass."""
        script = self.base / "survivor.py"
        script.write_text(
            "import os, sys, time\n%s\ntime.sleep(%r)\n"
            "os.write(1, open(%r, 'rb').read())\n" % (parent_dies, hold, str(self.payload)))
        return "%s %s" % (sys.executable, script)

    def test_killed_line_shell_saves_no_status_or_verdict(self):
        for step in STEPS:
            with self.subTest(step=step):
                self.payload.write_bytes(self.real_report())
                self.prepare(step, 'export LINE=$$; ' + self.survivor(
                    "os.kill(int(os.environ['LINE']), %d)" % signal.SIGKILL))
                self.assert_uncertain(self.start(linger=3))
                # The surviving stand-in finished its report, but nothing used it.
                self.assertEqual(self.read("json"), self.payload.read_bytes())
                self.assertEqual([self.read(s) for s in OUTPUTS[1:]], [b"", b"", b""])
                before = self.contents()
                self.assert_refused(self.start())
                self.assertEqual((self.contents(), self.calls()), (before, 1))

    def test_rerun_during_a_surviving_probe_is_refused(self):
        self.payload.write_bytes(self.real_report())
        self.prepare("T6 lock probe", 'export LINE=$$; ' + self.survivor(
            "os.kill(int(os.environ['LINE']), %d)" % signal.SIGKILL, hold=2))
        line = self.wrapped(sheet_lines("T6 lock probe")[0])
        first = subprocess.Popen(["bash", "-c", line], stdin=subprocess.DEVNULL,
                                 stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                 start_new_session=True, env=self.environment())
        try:
            first.wait(timeout=20)
            self.assertEqual(self.read("json"), b"", "the stand-in is still running")
            self.assert_refused(self.start())
            self.assertEqual(self.calls(), 1)
            deadline = time.monotonic() + 10
            while not self.read("json") and time.monotonic() < deadline:
                time.sleep(0.05)
            self.assertEqual(self.read("check"), b"")
        finally:
            try:
                os.killpg(first.pid, signal.SIGKILL)  # only this test's own group
            except ProcessLookupError:
                pass

    def test_killed_outer_shell_shows_no_verdict_and_blocks_a_rerun(self):
        """The line's own shell can finish and save a verdict that nobody saw.

        Its output is lost here, as with a tool that died, so the run log has
        no rc and the documented rule makes the step uncertain.
        """
        for step in STEPS:
            with self.subTest(step=step):
                self.payload.write_bytes(self.real_report())
                self.prepare(step, self.survivor(
                    "os.kill(int(os.environ['OUTER']), %d)" % signal.SIGKILL))
                text = "export OUTER=$$; %s > /dev/null; echo seen" % self.wrapped(
                    sheet_lines(step)[0])
                status, out, _ = self.bounded(["bash", "-c", text], linger=3,
                                              env=self.environment())
                self.assertEqual((status, out), (-signal.SIGKILL, b""))
                self.assertEqual(self.read("check"), b"rc=0\n")
                before = self.contents()
                self.assert_refused(self.start())
                self.assertEqual((self.contents(), self.calls()), (before, 1))


if __name__ == "__main__":
    unittest.main()
