"""9r4 (zq3-r28 R28-2): the lock probe's report and exit status, from real runs.

Each test runs the real guest-lock-probe.py in its own process group through
testdata/lock_probe_faults.py, under a time limit, and checks that no process
is left. Locks and workers are real; only the 9p mount line and the requested
faults are fake. Nothing here is a live 9p result.
"""
import errno
import json
import os
import resource
import shutil
import signal
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from test_guest_lock_probe import local_root_base, probe

HERE = Path(__file__).resolve().parent
SCRIPT = HERE / "guest-lock-probe.py"
WRAPPER = HERE / "testdata" / "lock_probe_faults.py"
RUN_SECONDS = 40
CHECKS = ["posix-conflict-disjoint-getlk", "posix-blocking-wakeup", "posix-close-any-fd",
          "posix-exit-cleanup", "flock-conflict", "flock-blocking-wakeup",
          "flock-dup-and-unrelated-close-retain", "flock-final-description-close",
          "flock-exit-cleanup", "flock-shared-shared-exclusive-conflict"]


class ProbeRun(unittest.TestCase):
    """Shared harness: one temporary root stands in for the 9p mount."""

    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="hfs-lock-report-", dir=local_root_base())
        self.addCleanup(temp.cleanup)
        self.base = Path(os.path.realpath(temp.name))
        self.root = self.base / "mount"
        self.log = self.base / "closes.log"
        self.reset()

    def reset(self):
        """Start a subtest with an empty mount and no logged closes."""
        shutil.rmtree(self.root, ignore_errors=True)
        self.root.mkdir()
        self.log.write_text("")

    def request(self):
        fd = os.open(self.root, os.O_RDONLY | os.O_DIRECTORY)
        try:
            mount_id = probe.fd_mount_id(fd)
        finally:
            os.close(fd)
        return {"protocol": probe.PROTOCOL, "run_id": "test", "mountpoint": str(self.root),
                "tag": "hfs-test", "mount_id": mount_id,
                "budgets": {"overall_seconds": 20, "case_seconds": 5}}

    def environment(self, **faults):
        request = self.request()
        settings = {"script": str(SCRIPT), "root": str(self.root), "tag": request["tag"],
                    "mount_id": request["mount_id"], "log": str(self.log), **faults}
        return {**os.environ, "HFS_LOCK_FAULTS": json.dumps(settings)}

    def bounded(self, argv, data=b"", **kwargs):
        """Run argv in its own process group; return (status, stdout, stderr)."""
        kwargs.setdefault("stdout", subprocess.PIPE)
        process = subprocess.Popen(argv, stdin=subprocess.PIPE, stderr=subprocess.PIPE,
                                   start_new_session=True, **kwargs)
        try:
            out, err = process.communicate(data, timeout=RUN_SECONDS)
        except BaseException:
            os.killpg(process.pid, signal.SIGKILL)  # only this test's own group
            process.communicate()
            raise
        with self.assertRaises(ProcessLookupError, msg="a test process was left behind"):
            os.killpg(process.pid, 0)
        return process.returncode, out, err.decode()

    def run_probe(self, **faults):
        return self.bounded([sys.executable, "-I", "-B", str(WRAPPER)],
                            json.dumps(self.request()).encode(), env=self.environment(**faults))

    def closes(self):
        """The names of the closes that were made to fail, one per attempt."""
        return [line.split()[1] for line in self.log.read_text().splitlines()]


class ReportTests(ProbeRun):
    def report(self, run, status, outcome):
        """One valid report that agrees with the exit status and never overclaims."""
        self.assertTrue(run[1], "no report; exit %d: %s" % (run[0], run[2].strip().splitlines()[-1:]))
        report = json.loads(run[1])
        self.assertEqual((run[0], report.get("outcome"), report.get("exit_code")),
                         (status, outcome, status), "error: %s" % report.get("error"))
        self.assertEqual(report["passed"], status == 0)
        self.assertEqual(report["error"] is None, status == 0)
        # Passed checks, then at most one unfinished check, then the checks not
        # run: every check appears exactly once, in the order it would run.
        unfinished = [] if report["check_unfinished"] is None else [report["check_unfinished"]]
        self.assertEqual(report["checks"] + unfinished + report["checks_not_run"], CHECKS)
        return report

    def failed_closes(self, report):
        return [(c["descriptor"], c["errno"]) for c in report["close_errors"]]

    def test_root_close_eacces_after_real_results_still_reports(self):
        """The R28-2 order: real lock results first, then EACCES closing the root."""
        run = self.run_probe(closes={"root": errno.EACCES})
        # Both families really ran before the close failed.
        self.assertEqual(sorted(p.name for p in (self.root / "hfs-lock-test").iterdir()),
                         ["flock.lock", "posix.lock"])
        self.assertEqual(self.closes(), ["root"])
        report = self.report(run, 20, "uncertain")
        self.assertEqual(report["checks"], CHECKS)
        self.assertEqual(self.failed_closes(report), [("root", errno.EACCES)])
        self.assertEqual(report["crashes"], [])

    def test_pass(self):
        report = self.report(self.run_probe(), 0, "passed")
        self.assertEqual(report["checks"], CHECKS)
        self.assertEqual((report["errors"], report["crashes"], report["close_errors"]), ([], [], []))
        self.assertEqual(report["transport_observed"]["mountpoint"], str(self.root))

    def test_failed_check_keeps_exit_10(self):
        report = self.report(self.run_probe(flock="noop"), 10, "failed")
        self.assertTrue(report["error"].startswith("Refused: expected errno"), report["error"])
        self.assertEqual(report["errors"], [report["error"]])
        self.assertEqual((report["checks"], report["check_unfinished"]), (CHECKS[:4], CHECKS[4]))

    def test_eintr_keeps_exit_10(self):
        report = self.report(self.run_probe(flock="EINTR"), 10, "failed")
        self.assertEqual(report["error"], "InterruptedError: [Errno 4] Interrupted system call")
        self.assertEqual((report["checks"], report["check_unfinished"]), (CHECKS[:4], CHECKS[4]))

    def test_handled_signal_keeps_exit_10_and_reports(self):
        for signum, kind in ((signal.SIGTERM, "InterruptedError"), (signal.SIGALRM, "TimeoutError"),
                             (signal.SIGINT, "KeyboardInterrupt")):
            with self.subTest(signal=kind):
                self.reset()
                report = self.report(self.run_probe(signal=int(signum)), 10, "failed")
                self.assertIn(kind, report["error"])
                self.assertEqual(report["checks"], [])

    def test_setup_failure_keeps_exit_10_and_its_exact_error(self):
        """T8 relies on this exact refusal at exit 10, before anything is opened."""
        run = self.bounded([sys.executable, "-I", "-B", str(SCRIPT)],
                           json.dumps(self.request()).encode())
        report = self.report(run, 10, "failed")
        self.assertEqual(report["error"], "Refused: exact mountpoint, 9p source and mount ID required")
        self.assertEqual((report["checks_not_run"], report["preserved_leaf"]), (CHECKS, None))
        self.assertEqual(list(self.root.iterdir()), [])

    def test_unparseable_requests_are_setup_failures(self):
        for raw in (b"{malformed", b"\xff", b"[" * 8000, b'{"a":' + b"9" * 5000 + b"}"):
            with self.subTest(raw=raw[:8]):
                run = self.bounded([sys.executable, "-I", "-B", str(SCRIPT)], raw)
                self.assertEqual(self.report(run, 10, "failed")["checks_not_run"], CHECKS)

    def test_setup_crash_is_reported_as_a_crash(self):
        report = self.report(self.run_probe(entry="KeyError"), 20, "uncertain")
        self.assertIn("KeyError", report["crashes"][0])
        self.assertEqual(report["checks_not_run"], CHECKS)

    def test_crash_after_passed_checks_keeps_them(self):
        report = self.report(self.run_probe(flock="KeyError"), 20, "uncertain")
        self.assertEqual(report["error"], "KeyError: 'injected crash'")
        self.assertIn("KeyError: 'injected crash'", report["crashes"][0])
        self.assertEqual((report["checks"], report["check_unfinished"]), (CHECKS[:4], CHECKS[4]))
        self.assertTrue(report["events"])

    def test_worker_crash_is_a_crash_not_a_failed_check(self):
        report = self.report(self.run_probe(child_flock="KeyError"), 20, "uncertain")
        self.assertIn("KeyError: 'injected crash'", "".join(report["crashes"]))
        self.assertEqual(report["checks"], CHECKS[:4])

    def test_two_failed_closes_after_an_error_keep_all_three(self):
        run = self.run_probe(flock="noop", closes={"flock.lock": errno.EIO, "root": errno.EACCES})
        # Each failed close was tried exactly once.
        self.assertEqual(self.closes(), ["flock.lock", "root"])
        report = self.report(run, 20, "uncertain")
        self.assertTrue(report["error"].startswith("Refused: expected errno"), report["error"])
        self.assertEqual(self.failed_closes(report),
                         [("flock.lock", errno.EIO), ("root", errno.EACCES)])

    def test_failed_lock_file_close_does_not_hide_a_crash(self):
        run = self.run_probe(flock="KeyError", closes={"flock.lock": errno.EIO})
        report = self.report(run, 20, "uncertain")
        self.assertEqual(report["error"], "KeyError: 'injected crash'")
        self.assertTrue(report["crashes"])
        self.assertEqual(self.failed_closes(report), [("flock.lock", errno.EIO)])

    def test_failed_leaf_close_is_uncertain(self):
        report = self.report(self.run_probe(closes={"hfs-lock-test": errno.EACCES}), 20, "uncertain")
        self.assertEqual(self.closes(), ["hfs-lock-test"])
        self.assertEqual(self.failed_closes(report), [("directory", errno.EACCES)])
        self.assertEqual(report["checks"], CHECKS)

    def test_refused_admission_keeps_its_error_and_the_failed_close(self):
        """The refusal closes the root itself; that error must not replace it."""
        request = self.request()
        request["mount_id"] += 1  # the fake mountinfo agrees; the descriptor does not
        environment = self.environment(closes={"root": errno.EACCES}, mount_id=request["mount_id"])
        run = self.bounded([sys.executable, "-I", "-B", str(WRAPPER)],
                           json.dumps(request).encode(), env=environment)
        self.assertEqual(self.closes(), ["root"])
        report = self.report(run, 20, "uncertain")
        self.assertEqual(report["error"], "Refused: retained descriptor mount ID differs")
        self.assertEqual(self.failed_closes(report), [("root", errno.EACCES)])

    def test_signal_after_a_refusal_keeps_both_errors(self):
        """The signal is deferred over the close and then raises after it."""
        request = self.request()
        request["mount_id"] += 1
        environment = self.environment(close_signals={"root": int(signal.SIGTERM)},
                                       mount_id=request["mount_id"])
        run = self.bounded([sys.executable, "-I", "-B", str(WRAPPER)],
                           json.dumps(request).encode(), env=environment)
        self.assertEqual(self.report(run, 10, "failed")["errors"],
                         ["Refused: retained descriptor mount ID differs",
                          "InterruptedError: entrypoint terminated"])

    def test_later_signals_cannot_lose_the_report_or_a_close_error(self):
        """SIGALRM ends the run; a TERM at each later close changes nothing."""
        term = int(signal.SIGTERM)
        run = self.run_probe(signal=int(signal.SIGALRM), closes={"root": errno.EACCES},
                             close_signals={"posix.lock": term, "root": term})
        report = self.report(run, 20, "uncertain")
        self.assertEqual(report["errors"], ["TimeoutError: entrypoint deadline"])
        self.assertEqual(self.failed_closes(report), [("root", errno.EACCES)])

    def test_signal_during_a_failing_close_keeps_the_close_error(self):
        """The signal must wait until the lock file's failed close is recorded."""
        run = self.run_probe(closes={"posix.lock": errno.EIO},
                             close_signals={"posix.lock": int(signal.SIGTERM)})
        report = self.report(run, 20, "uncertain")
        self.assertEqual(self.closes(), ["posix.lock"])
        self.assertEqual(self.failed_closes(report), [("posix.lock", errno.EIO)])
        self.assertEqual(report["errors"], ["InterruptedError: entrypoint terminated"])

    def test_ignored_sigint_stays_ignored(self):
        def ignore():
            signal.signal(signal.SIGINT, signal.SIG_IGN)
        run = self.bounded([sys.executable, "-I", "-B", str(WRAPPER)],
                           json.dumps(self.request()).encode(), preexec_fn=ignore,
                           env=self.environment(signal=int(signal.SIGINT)))
        self.report(run, 0, "passed")

    def test_killed_worker_is_a_crash_from_its_status_alone(self):
        report = self.report(self.run_probe(child_flock="kill"), 20, "uncertain")
        self.assertEqual(len(report["crashes"]), 1, report["crashes"])
        self.assertTrue(report["crashes"][0].endswith("crash: wait status 9"), report["crashes"])
        self.assertEqual(report["errors"], ["Refused: incomplete child protocol"])

    def test_signal_while_settling_keeps_both_errors(self):
        """main settles the signals again if one interrupts the first attempt."""
        written = {}

        def capture(encoded, code):
            written.update(json.loads(encoded))
            return code
        interrupted = InterruptedError("late signal")
        with mock.patch.object(probe, "execute", side_effect=probe.Refused("original")), \
                mock.patch.object(probe, "settle_signals", side_effect=[interrupted, None]) as settle, \
                mock.patch.object(probe, "write_report", capture):
            self.assertEqual(probe.main(), 10)
        self.assertEqual(settle.call_count, 2)
        self.assertEqual(written["errors"], ["Refused: original", "InterruptedError: late signal"])

    def test_close_owned_still_closes_when_deferring_signals_raises(self):
        read, write = os.pipe()
        self.addCleanup(os.close, write)
        owned = [read]
        with mock.patch.object(probe, "child_bookkeeping", side_effect=TimeoutError("pending")), \
                self.assertRaises(TimeoutError):
            probe.close_owned(owned, "lock file")
        self.assertEqual(owned, [])
        with self.assertRaises(OSError):
            os.fstat(read)

    def test_unread_worker_diagnostics_are_drained_past_garbage(self):
        """The holder is never read before cleanup; only drain sees its message."""
        def worker(sock, directory, filename, family):
            fd = os.open(filename, os.O_RDWR, dir_fd=directory)
            ready = {"event": "ready", "pid": os.getpid(), "independent_open": True}
            sock.sendall(json.dumps({**ready, **probe.identity(fd)}).encode() + b"\n")
            sock.sendall(b"garbage\n")
            probe.send_diagnostic(sock, "close-failed", descriptor="late", errno=5, error="late")
            signal.pause()
        self.addCleanup(probe.CLOSE_ERRORS.clear)
        root = os.open(self.root, os.O_RDONLY | os.O_DIRECTORY)
        self.addCleanup(os.close, root)
        fixture = probe.Fixture(root, "test", overall=10, case=2)
        with mock.patch.object(probe, "worker", worker):
            report = fixture.run()
        self.assertEqual(report["uncertain_children"], [])
        self.assertEqual(sorted(c["descriptor"] for c in report["close_errors"]),
                         sorted("worker %d late" % child.pid for child in fixture.children))
        self.assertEqual(len(report["close_errors"]), 2)

    def test_proc_file_close_failure_is_recorded_once(self):
        calls = []

        class Stream:
            def close(self):
                calls.append("close")
                raise OSError(errno.EIO, "injected")
        self.addCleanup(probe.CLOSE_ERRORS.clear)
        with mock.patch("builtins.open", lambda *args, **kwargs: Stream()):
            with probe.proc_text("/proc/locks", "ascii"):
                pass
        self.assertEqual(calls, ["close"])
        self.assertEqual(probe.CLOSE_ERRORS, [{"descriptor": "/proc/locks", "errno": errno.EIO,
                                               "error": "[Errno 5] injected"}])

    def test_alarm_during_a_proc_close_is_not_taken_for_a_close_error(self):
        """The handlers raise OSError subclasses; losing one loses the deadline."""
        def alarmed():
            os.kill(os.getpid(), signal.SIGALRM)
            raise OSError(errno.EIO, "injected")
        self.addCleanup(probe.CLOSE_ERRORS.clear)
        previous = signal.signal(signal.SIGALRM, probe.raising(TimeoutError, "deadline"))
        self.addCleanup(signal.signal, signal.SIGALRM, previous)
        with mock.patch("builtins.open", return_value=mock.Mock(close=alarmed)), \
                self.assertRaisesRegex(TimeoutError, "deadline"):
            with probe.proc_text("/proc/locks", "ascii"):
                pass
        self.assertEqual([c["errno"] for c in probe.CLOSE_ERRORS], [errno.EIO])

    def test_failed_worker_closes_are_recorded(self):
        """Closing the inherited root in all four workers, then a check's own close.

        posix.lock is closed as an inherited descriptor and by close-other.
        """
        for name, count, checks in (("root", 4, CHECKS), ("posix.lock", 3, CHECKS[:2])):
            with self.subTest(name=name):
                self.reset()
                run = self.run_probe(child_closes={name: errno.EACCES})
                report = self.report(run, 20, "uncertain")
                self.assertEqual(report["checks"], checks)
                closed = self.failed_closes(report)
                self.assertEqual((len(closed), len(self.closes())), (count, count), closed)
                self.assertTrue(all(c[0].startswith("worker ") and c[1] == errno.EACCES
                                    for c in closed), closed)


class ReducedReportTests(unittest.TestCase):
    """A report that cannot be sent in full is cut down and never passes."""

    def encode(self, **state):
        fixture = probe.Fixture(-1, "test")
        fixture.checks = list(CHECKS)
        vars(fixture).update(state)
        encoded, code = probe.encode_report("local-selftest", fixture.failures, fixture, None)
        self.assertLessEqual(len(encoded), probe.MAX_REPORT)
        report = json.loads(encoded)
        self.assertEqual((code, report["exit_code"], report["passed"], report["outcome"]),
                         (20, 20, False, "uncertain"))
        return report

    def test_oversized_pass_keeps_its_checks_but_is_uncertain(self):
        report = self.encode(events=["x" * probe.MAX_REPORT])
        self.assertEqual(report["checks"], CHECKS)
        self.assertEqual(report["error"], "report exceeded bound; resources uncertain")

    def test_oversized_errors_keep_the_original(self):
        failures = probe.Failures()
        failures.errors = ["original " + "\x00" * probe.MAX_REPORT] * 20
        report = self.encode(failures=failures, checks=CHECKS[:2], unfinished=CHECKS[2])
        self.assertTrue(report["error"].startswith("original "))
        self.assertEqual((report["checks"], report["checks_not_run"]), (CHECKS[:2], CHECKS[3:]))

    def test_report_that_cannot_be_built_says_so(self):
        report = self.encode(events=[object()], checks=CHECKS[:2], unfinished=CHECKS[2])
        self.assertIn("probe crash while building the report: TypeError", report["crashes"][0])
        self.assertEqual(report["checks"], CHECKS[:2])

    def test_missing_check_without_an_error_is_a_crash(self):
        report = self.encode(checks=CHECKS[:9])
        self.assertIn("not every check passed", report["crashes"][0])
        self.assertEqual(report["checks_not_run"], CHECKS[9:])


def sheet_lines(step):
    """The run-sheet lines for step, exactly as the document gives them."""
    text = (HERE.parents[1] / "docs" / "lab" / "Guest-lock-probe.md").read_text()
    block = text.split("# ==== BEGIN %s " % step)[1].split("\n", 1)[1]
    return block.split("# ==== END %s " % step)[0].splitlines()


class RunSheetTests(ProbeRun):
    """The documented lines, each in its own bash, with rocky as a local stub."""

    faults = {}

    def setUp(self):
        super().setUp()
        self.evidence = self.base / "evidence"
        self.session = self.base / "session.sh"

    def sheet(self, stub, step="T6 lock probe", name="t6-lock", request="lock-m0.json",
              before=lambda: None, lines=(0, 1)):
        """Run the lines with stub as rocky's body; return the check's rc and verdict."""
        self.reset()
        shutil.rmtree(self.evidence, ignore_errors=True)
        self.evidence.mkdir()
        (self.evidence / request).write_text(json.dumps(self.request()))
        self.session.write_text(
            "E=%s; S=%s; PROBE='%s -I -B %s'\nrocky() { echo \"$*\" >> \"$E/calls\"; %s; }\n" % (
                self.evidence, HERE.parents[1], sys.executable, WRAPPER, stub))
        before()
        for index in lines:
            self.line(sheet_lines(step)[index])
        verdict = json.loads((self.evidence / (name + ".verdict")).read_text())
        check = (self.evidence / (name + ".check")).read_text()
        return check, verdict

    def line(self, text):
        """One sheet line in its own shell; only files carry over to the next."""
        return self.bounded(["bash", "-c", 'source "$0"; eval "$1"', str(self.session), text],
                            env=self.environment(**self.faults))

    def saved(self, name="t6-lock"):
        return (self.evidence / (name + ".status")).read_text()

    def test_real_probe_results(self):
        for faults, status, rc, verdict in (
                ({}, 0, 0, "pass"),
                ({"flock": "noop"}, 10, 10, "fail"),
                ({"flock": "EINTR"}, 10, 10, "fail"),
                ({"flock": "KeyError"}, 20, 20, "uncertain"),
                ({"child_flock": "KeyError"}, 20, 20, "uncertain"),
                ({"closes": {"root": errno.EACCES}}, 20, 20, "uncertain"),
                ({"flock": "noop", "closes": {"root": errno.EACCES}}, 20, 20, "uncertain")):
            with self.subTest(faults=faults):
                self.faults = faults
                check, result = self.sheet("$PROBE")
                self.assertEqual(self.saved(), "%d\n" % status)
                self.assertEqual(check, "rc=%d\n" % rc)
                self.assertTrue(result["verdict"].startswith(verdict), result)

    def test_missing_empty_or_incomplete_reports_are_uncertain(self):
        """tee exits 0 every time; only the saved status and report count."""
        for stub in ("return 1",                          # crash without a report, as in R28-2
                     "return 0", "return 10", "return 20", "return 21", "return 255",
                     "$PROBE | head -c 400; return 0",     # cut off, whatever the status says
                     "$PROBE | head -c 400; return 10",
                     "$PROBE; return 10",                  # whole reports whose status differs
                     "$PROBE; return 21",
                     "$PROBE; $PROBE; return 0"):
            with self.subTest(stub=stub):
                check, result = self.sheet(stub)
                self.assertEqual(check, "rc=21\n", result)
                self.assertTrue(result["verdict"].startswith("uncertain"), result)

    def test_old_report_shape_is_uncertain(self):
        for status in (0, 10):
            old = json.dumps({"protocol": probe.PROTOCOL, "scope": "same-guest-same-9p-mount",
                              "passed": status == 0, "error": None, "checks": CHECKS})
            check, _ = self.sheet("echo '%s'; return %d" % (old, status))
            self.assertEqual(check, "rc=21\n")

    def test_killed_save_line_and_lost_files_are_uncertain(self):
        """A killed first line leaves the empty status it claimed, even after a full pass."""
        passed = self.run_probe()[1]

        def killed():
            (self.evidence / "t6-lock.status").write_text("")
            (self.evidence / "t6-lock.json").write_bytes(passed)
        check, result = self.sheet("return 0", before=killed, lines=(1,))
        self.assertEqual(check, "rc=21\n")
        self.assertIn("probe status missing or cut off", result["reason"])
        self.assertEqual(self.sheet("return 0", lines=(1,))[0], "rc=21\n")

    def test_second_run_starts_nothing_and_changes_nothing(self):
        """Otherwise its exit 10 (the leaf exists) would replace an uncertain T6."""
        self.faults = {"closes": {"root": errno.EACCES}}
        self.assertEqual(self.sheet("$PROBE")[0], "rc=20\n")
        files = [self.evidence / n for n in ("t6-lock.json", "t6-lock.status", "calls")]
        before = [path.read_bytes() for path in files]
        _, out, _ = self.line(sheet_lines("T6 lock probe")[0])
        self.assertIn(b"never run it again", out)
        self.assertEqual([path.read_bytes() for path in files], before)

    def test_stale_status_or_report_prevents_the_run(self):
        for name in ("t6-lock.status", "t6-lock.json"):
            with self.subTest(stale=name):
                check, _ = self.sheet("$PROBE", before=lambda: (
                    self.evidence / name).write_text("0\n"))
                self.assertFalse((self.evidence / "calls").exists())
                self.assertEqual(check, "rc=21\n")

    def test_t8_refusal(self):
        check, result = self.sheet("%s -I -B %s" % (sys.executable, SCRIPT), step="T8 lock refusal",
                                   name="t8-lock-refusal", request="lock-m1-t8.json")
        self.assertEqual((self.saved("t8-lock-refusal"), check), ("10\n", "rc=10\n"))
        self.assertEqual(result["error"],
                         "Refused: exact mountpoint, 9p source and mount ID required")
        self.assertEqual(result["checks_not_run"], CHECKS)


class CheckerTests(ProbeRun):
    """The checker against real reports with one thing changed at a time."""

    def check(self, report, status):
        files = [self.base / "report", self.base / "status"]
        files[0].write_bytes(report if isinstance(report, bytes) else json.dumps(report).encode())
        files[1].write_text(status)
        return self.bounded([sys.executable, "-I", "-B", str(HERE / "check-lock-report.py"),
                             *map(str, files)])[0]

    def test_changed_reports_are_never_results(self):
        for faults, status in (({}, "0\n"), ({"flock": "noop"}, "10\n")):
            self.reset()
            report = json.loads(self.run_probe(**faults)[1])
            self.assertEqual(self.check(report, status), int(status))
            for name in report:
                with self.subTest(status=status, missing=name):
                    self.assertEqual(self.check({k: v for k, v in report.items() if k != name},
                                                status), 21)
            for change in ({"extra": 1}, {"exit_code": False}, {"crashes": ["x"]},
                           {"close_errors": [{}]}, {"checks": CHECKS[:3]}, {"checks_not_run": ["x"]},
                           {"check_unfinished": "x"}, {"outcome": "uncertain"},
                           {"passed": not report["passed"]}, {"error": "other"}, {"errors": ["x"]},
                           {"scope": "local-selftest"}, {"protocol": "x"},
                           {"parent_guard_oracle_required": False}, {"uncertain_children": 1}):
                with self.subTest(status=status, change=change):
                    self.assertEqual(self.check({**report, **change}, status), 21)
            for other in ("", "1", status.strip(), "x\n", status * 2, "20\n"):
                with self.subTest(status=other):
                    self.assertEqual(self.check(report, other), 21)
            encoded = json.dumps(report).encode()
            self.assertEqual(self.check(encoded[:-1] + b', "passed": true}', status), 21)
            self.assertEqual(self.check(encoded + b" " * probe.MAX_REPORT, status), 21)
            self.assertEqual(self.check(b"", status), 21)

    def test_exit_20_needs_an_uncertain_report(self):
        report = json.loads(self.run_probe(flock="KeyError")[1])
        self.assertEqual(self.check(report, "20\n"), 20)
        for change in ({"outcome": "failed"}, {"passed": True}):
            with self.subTest(change=change):
                self.assertEqual(self.check({**report, **change}, "20\n"), 21)

    def test_exit_10_with_an_unreaped_worker_is_uncertain(self):
        report = json.loads(self.run_probe(flock="noop")[1])
        self.assertEqual(self.check({**report, "uncertain_children": [1]}, "10\n"), 20)


class WriteFailureTests(ProbeRun):
    """Where the report cannot be written: exit 21, and nothing that parses."""

    def run_into(self, stdout, **kwargs):
        return self.bounded([sys.executable, "-I", "-B", str(WRAPPER)],
                            json.dumps(self.request()).encode(), env=self.environment(),
                            stdout=stdout, **kwargs)

    def assert_unreported(self, status, err):
        self.assertEqual((status, len(err.splitlines())), (21, 1), err)
        self.assertIn("report not written", err)

    def test_broken_pipe(self):
        read, write = os.pipe()
        os.close(read)
        try:
            status, _, err = self.run_into(write)
        finally:
            os.close(write)
        self.assert_unreported(status, err)

    def test_full_disk(self):
        with open("/dev/full", "wb") as full:
            status, _, err = self.run_into(full)
        self.assert_unreported(status, err)

    def test_partial_write_never_parses(self):
        path = self.base / "report.json"

        def limit():
            resource.setrlimit(resource.RLIMIT_FSIZE, (300, 300))
        with open(path, "wb") as stream:
            status, _, err = self.run_into(stream, preexec_fn=limit)
        self.assertEqual(path.stat().st_size, 300)
        with self.assertRaises(ValueError):
            json.loads(path.read_bytes())
        self.assert_unreported(status, err)

    def test_stalled_reader_is_bounded(self):
        read, write = os.pipe()
        try:
            # Leave no room, as with a reader that stopped.
            os.set_blocking(write, False)
            with self.assertRaises(BlockingIOError):
                while True:
                    os.write(write, b"x" * 4096)
            os.set_blocking(write, True)
            status, _, err = self.run_into(write)
        finally:
            os.close(read)
            os.close(write)
        self.assert_unreported(status, err)

    def test_every_strict_prefix_of_a_report_is_invalid(self):
        """So a cut-off report can never parse, wherever it was cut."""
        status, out, _ = self.run_probe()
        self.assertEqual(status, 0)
        json.loads(out)
        for end in range(len(out)):
            with self.assertRaises(ValueError, msg="the first %d of %d bytes parse" % (end, len(out))):
                json.loads(out[:end])


if __name__ == "__main__":
    unittest.main()
