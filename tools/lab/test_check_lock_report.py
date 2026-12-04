"""9r4: check-lock-report.py accepts only what the final probe can produce.

Positive tests use real reports only. Negative tests change one thing in one.
"""
import copy
import importlib.util
import json
import os
import signal
import subprocess
import sys

from test_guest_lock_probe_faults import CHECKER, FaultRun
from test_guest_lock_probe_report import CHECKS, SCRIPT, probe

SPEC = importlib.util.spec_from_file_location("check_lock_report", CHECKER)
checker = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(checker)

NOOP = "fcntl.flock = lambda *args: None"
SIGNAL_AT_LOCK = '''
real_lockf, sent = fcntl.lockf, []
def lockf(*args):
    if who() == "P" and not sent:
        sent.append(1)
        os.kill(PARENT, signal.%s)
    return real_lockf(*args)
fcntl.lockf = lockf
'''


class CheckerRun(FaultRun):
    def check(self, report, status):
        """The checker's exit status for a report (an object or raw bytes)."""
        files = [self.base / "report", self.base / "status"]
        files[0].write_bytes(report if isinstance(report, bytes) else json.dumps(report).encode())
        files[1].write_bytes(status)
        done = subprocess.run([sys.executable, "-I", "-B", str(CHECKER), *map(str, files)],
                              capture_output=True, timeout=20, check=False)
        self.assertEqual(done.stderr, b"")
        self.assertEqual(len(done.stdout.splitlines()), 1)
        return done.returncode

    def real(self, code="", **kwargs):
        """A real report and its saved status."""
        run = self.fault_run(code, **kwargs)
        return json.loads(run[1]), b"%d\n" % run[0]

    def rejects(self, label, report, status):
        with self.subTest(change=label, status=status):
            self.assertIn(self.check(report, status), (20, 21))


class RealReportTests(CheckerRun):
    def test_pass(self):
        report, status = self.real()
        self.assertEqual((status, self.check(report, status)), (b"0\n", 0))
        # The rule for a pass: four different workers, each reaped with 0.
        self.assertEqual([sorted(entry) for entry in report["child_cleanup"]],
                         [["pid", "reaped", "status"]] * 4)
        self.assertEqual(len({entry["pid"] for entry in report["child_cleanup"]}), 4)

    def test_ordinary_failed_checks(self):
        for code in (NOOP, "fcntl.lockf = lambda *args: None",
                     NOOP.replace("lambda *args: None", "lambda fd, op: (_ for _ in ()).throw("
                                  "InterruptedError(4, 'Interrupted system call'))")):
            with self.subTest(code=code):
                report, status = self.real(code)
                self.assertEqual((status, self.check(report, status)), (b"10\n", 10), report["errors"])

    def test_setup_failures(self):
        self.reset()
        for data in (json.dumps(self.request()).encode(), b"{malformed"):
            run = self.bounded([sys.executable, "-I", "-B", str(SCRIPT)], data)
            self.assertEqual((run[0], self.check(run[1], b"10\n")), (10, 10))

    def test_existing_leaf(self):
        run = self.fault_run('os.mkdir(root + "/hfs-lock-test")')
        self.assertEqual((run[0], self.check(run[1], b"10\n")), (10, 10))

    def test_handled_signals_and_the_overall_deadline(self):
        for signum in ("SIGTERM", "SIGINT", "SIGALRM"):
            with self.subTest(signal=signum):
                report, status = self.real(SIGNAL_AT_LOCK % signum)
                self.assertEqual((status, self.check(report, status)), (b"10\n", 10))
                self.assertIn(signal.SIGTERM, [entry.get("status") for entry in report["child_cleanup"]])
        # The overall alarm itself, with no worker command outstanding.
        report, status = self.real('''
real_lockf, slept = fcntl.lockf, []
def lockf(*args):
    if who() == "P" and not slept:
        slept.append(1)
        time.sleep(6)
    return real_lockf(*args)
fcntl.lockf = lockf
''', overall=5)
        self.assertEqual((report["error"], status, self.check(report, status)),
                         ("TimeoutError: entrypoint deadline", b"10\n", 10))

    def test_worker_that_failed_in_an_expected_way(self):
        report, status = self.real('''
real_open_fd = os.open
def failing(path, *args, **kwargs):
    if who() == "W" and path == "flock.lock":
        raise OSError(errno.EACCES, "Permission denied")
    return real_open_fd(path, *args, **kwargs)
os.open = failing
''')
        self.assertEqual((status, self.check(report, status)), (b"10\n", 10))
        self.assertIn(probe.WORKER_FAILED << 8,
                      [entry.get("status") for entry in report["child_cleanup"]])

    def test_unanswered_worker_is_uncertain(self):
        """A worker stopped inside a command may have lost its result."""
        report, status = self.real('''
real_flock, slept = fcntl.flock, []
def flock(*args):
    if who() == "W" and not slept:
        slept.append(1)
        time.sleep(10)
    return real_flock(*args)
fcntl.flock = flock
''', case=2)
        self.assertEqual((report["error"], status, self.check(report, status)),
                         ("TimeoutError: child protocol deadline", b"10\n", 20))


class ContradictionTests(CheckerRun):
    def cases(self):
        """(report, status) for a real pass, failure and signal."""
        return [self.real(), self.real(NOOP), self.real(SIGNAL_AT_LOCK % "SIGTERM")]

    def test_events_contradict_the_result(self):
        for report, status in self.cases():
            pid = next(e["pid"] for e in report["child_cleanup"])
            for event in ({"event": "close-failed"}, {"event": "worker-failed", "crash": True},
                          {"event": "close-failed", "pid": pid, "descriptor": "x", "errno": 5,
                           "error": "x"},
                          {"event": "worker-failed", "pid": pid, "error": "x", "crash": True}):
                self.rejects(event, {**report, "events": report["events"] + [event]}, status)

    def test_worker_statuses_contradict_the_result(self):
        for report, status in self.cases():
            for raw in (12 << 8, 13 << 8, 1 << 8, 255 << 8, 9, 11, 14, 139, 0x137f, 0xffff, 1 << 16,
                        -1, True, 0.0, "0", None, []):
                changed = copy.deepcopy(report)
                changed["child_cleanup"][-1]["status"] = raw
                self.rejects(("status", raw), changed, status)

    def test_worker_records_contradict_the_result(self):
        for report, status in self.cases():
            cleanup = report["child_cleanup"]
            last = cleanup[-1]
            for label, changed in (
                    ("empty", []), ("one missing", cleanup[:-1]), ("repeated", cleanup + [last]),
                    ("fifth worker", cleanup + [{"pid": 99999999, "reaped": True, "status": 0}]),
                    ("not reaped", cleanup[:-1] + [{**last, "reaped": False}]),
                    ("extra key", cleanup[:-1] + [{**last, "x": 1}]),
                    ("missing key", cleanup[:-1] + [{"pid": last["pid"], "reaped": True}]),
                    ("same worker", cleanup[:-1] + [{**last, "pid": cleanup[0]["pid"]}]),
                    ("boolean pid", cleanup[:-1] + [{**last, "pid": True}]),
                    ("TERM after the reap", cleanup + [{"pid": last["pid"], "term_sent": True}]),
                    ("TERM to a stranger", [{"pid": 99999999, "term_sent": True}] + cleanup),
                    ("wrong types", 5), ("wrong entry", [5]), ("null", None)):
                self.rejects(label, {**report, "child_cleanup": changed}, status)
        report, status = self.real(SIGNAL_AT_LOCK % "SIGTERM")
        self.rejects("status 15 but no TERM sent", {**report, "child_cleanup": [
            entry for entry in report["child_cleanup"] if "term_sent" not in entry]}, status)
        report, status = self.real()
        self.rejects("TERM sent in a pass", {**report, "child_cleanup": [
            {"pid": report["child_cleanup"][0]["pid"], "term_sent": True}]
            + report["child_cleanup"]}, status)
        self.rejects("status 11 in a pass", {**report, "child_cleanup": [
            {**entry, "status": 11 << 8} for entry in report["child_cleanup"]]}, status)

    def test_event_shapes(self):
        for report, status in self.cases():
            events = report["events"]
            reply = next(i for i, e in enumerate(events) if e.get("event") == "ready")
            pid = events[reply]["pid"]

            def replaced(**change):
                return events[:reply] + [{**events[reply], **change}] + events[reply + 1:]
            for label, changed in (
                    ("none", []), ("number", 5), ("null", None), ("number inside", events + [5]),
                    ("unknown", events + [{"event": "x", "pid": pid}]), ("empty", events + [{}]),
                    ("unknown case", events + [{"case": "x"}]), ("case type", events + [{"case": 1}]),
                    ("case order", [{"case": "flock-shared"}] + events),
                    ("kernel_wait type", events + [{"kernel_wait": 5}]),
                    ("pid type", replaced(pid="1")), ("unknown pid", replaced(pid=99999999)),
                    ("dev type", replaced(dev=True)), ("ino type", replaced(ino=1.5)),
                    ("not independent", replaced(independent_open=1)),
                    ("extra key", replaced(x=1)),
                    ("second ready", events + [events[reply]]),
                    ("no ready", events[:reply] + events[reply + 1:]),
                    ("errno type", events + [{**events[reply], "event": "errno", "errno": "x"}]),
                    ("getlk type", events + [{**events[reply], "event": "getlk", "result": 5}])):
                self.rejects(label, {**report, "events": changed}, status)

    def test_other_fields_contradict_each_other(self):
        for report, status in self.cases():
            for change in ({"preserved_leaf": None}, {"preserved_leaf": 5}, {"preserved_leaf": "x"},
                           {"transport_observed": {}}, {"transport_observed": 5},
                           {"transport_observed": None},
                           {"transport_observed": {**report["transport_observed"], "fstype": "x"}},
                           {"transport_observed": {**report["transport_observed"], "mount_id": True}},
                           {"transport_observed": {**report["transport_observed"], "x": 1}},
                           {"transport_observed": {**report["transport_observed"], "source": 1}},
                           {"limits": {}}, {"limits": None},
                           {"limits": {**report["limits"], "payload_bytes": False}},
                           {"uncertain_children": [1]}, {"unanswered_workers": [1]},
                           {"unanswered_workers": 5}, {"unanswered_workers": [True]},
                           {"uncertain_children": [None]}):
                self.rejects(change, {**report, **change}, status)

    def test_exit_10_only_for_errors_the_probe_can_produce(self):
        report, status = self.real(NOOP)
        for text in ("KeyError: x", "probe crash: KeyError: x", "x", "", "RuntimeError: x",
                     "close failed: root: x", "worker 5 crash: x"):
            self.rejects(text, {**report, "error": text, "errors": [text]}, status)
            self.rejects(("second", text), {**report, "errors": report["errors"] + [text]}, status)
        self.rejects("second error type", {**report, "errors": report["errors"] + [5]}, status)
        self.rejects("every check passed, but a check's reply was wrong", {
            **report, "checks": CHECKS, "check_unfinished": None, "checks_not_run": []}, status)
        self.rejects("no check started, but the events show four", {
            **report, "checks": [], "check_unfinished": None, "checks_not_run": CHECKS}, status)
        self.rejects("setup failure with a fixture", {
            **report, "checks": [], "check_unfinished": None, "checks_not_run": CHECKS,
            "transport_observed": None}, status)


    def invalid(self, label, report, status=b"10\n"):
        with self.subTest(change=label):
            self.assertEqual(self.check(report, status), 21)

    def test_wrong_types_in_the_worker_lists_are_invalid_not_just_uncertain(self):
        report, status = self.real(NOOP)
        for name in ("uncertain_children", "unanswered_workers"):
            for value in ([True], [None], ["1"], [0], [-1]):
                self.invalid((name, value), {**report, name: value}, status)

    def test_pass_needs_both_kernel_waits(self):
        report, status = self.real()
        waits = [e for e in report["events"] if "kernel_wait" in e]
        self.assertEqual(len(waits), 2)
        self.invalid("one wait", {**report, "events": [
            e for e in report["events"] if e is not waits[0]]}, status)

    def test_worker_stopped_before_ready_cannot_be_unlisted(self):
        report, status = self.real('''
real_select, calls = select.select, []
def select_then_signal(*args):
    if who() == "P" and not calls:
        calls.append(1)
        os.kill(PARENT, signal.SIGTERM)
        time.sleep(0.01)
    return real_select(*args)
real_listdir = os.listdir
def slow_listdir(*args):
    if who() == "W":
        time.sleep(3)
    return real_listdir(*args)
select.select, os.listdir = select_then_signal, slow_listdir
''')
        self.assertEqual(len(report["unanswered_workers"]), 1)
        self.assertEqual(self.check(report, status), 20)
        self.invalid("unlisted", {**report, "unanswered_workers": []}, status)

    def test_term_entries_are_exact(self):
        report, status = self.real(SIGNAL_AT_LOCK % "SIGTERM")
        cleanup = report["child_cleanup"]
        sent = next(e for e in cleanup if "term_sent" in e)
        self.invalid("sent twice", {**report, "child_cleanup": [sent] + cleanup}, status)
        for value in (False, 1, None, "true"):
            self.invalid(("term_sent", value), {**report, "child_cleanup": [
                {**e, "term_sent": value} if e is sent else e for e in cleanup]}, status)

    def test_worker_failure_must_fit_its_status_and_not_be_a_crash(self):
        report, status = self.real('''
real_open_fd = os.open
def failing(path, *args, **kwargs):
    if who() == "W" and path == "flock.lock":
        raise OSError(errno.EACCES, "Permission denied")
    return real_open_fd(path, *args, **kwargs)
os.open = failing
''')
        self.assertEqual(self.check(report, status), 10)
        failed = next(e for e in report["events"] if e.get("event") == "worker-failed")
        for value in (True, 0, None):
            self.invalid(("crash", value), {**report, "events": [
                {**e, "crash": value} if e is failed else e for e in report["events"]]}, status)
        clean = next(e["pid"] for e in report["child_cleanup"] if e.get("status") == 0)
        self.invalid("a clean worker failed", {**report, "events": report["events"] + [
            {**failed, "pid": clean}]}, status)

    def test_replies_are_exact(self):
        report, status = self.real(NOOP)
        ready = [e for e in report["events"] if e.get("event") == "ready"]
        self.invalid("two ready from one worker", {**report, "events": [
            ready[0] if e is ready[1] else e for e in report["events"]]}, status)
        for name in ("x", "close-failed", "worker-failed", "must-remain-blocked"):
            self.invalid(name, {**report, "events": report["events"] + [
                {**ready[0], "event": name}]}, status)
        for name in ("dev", "ino"):
            self.invalid((name, True), {**report, "events": [
                {**e, name: True} if e is ready[0] else e for e in report["events"]]}, status)

    def test_progress_must_fit_the_cases(self):
        """The failed run stopped in the first flock check, after four passes."""
        report, status = self.real(NOOP)
        self.assertEqual((len(report["checks"]), report["check_unfinished"]), (4, CHECKS[4]))
        # Cut just before the reply that did not fit, as a signal before the
        # send would. (A protocol deadline there would leave the stopped
        # contender unanswered, so the probe would list it.)
        deadline = {"error": "InterruptedError: entrypoint terminated",
                    "errors": ["InterruptedError: entrypoint terminated"],
                    "events": report["events"][:-1]}

        def progress(passed, unfinished, **change):
            rest = CHECKS[passed + (1 if unfinished else 0):]
            return {**report, "checks": CHECKS[:passed], "checks_not_run": rest,
                    "check_unfinished": CHECKS[passed] if unfinished else None, **change}
        self.assertEqual(self.check(report, status), 10)
        self.assertEqual(self.check(progress(4, True, **deadline), status), 10)
        # (4, False) is a real stop for a signal: after begin, before the
        # unfinished check is set.
        self.assertEqual(self.check(progress(4, False, **deadline), status), 10)
        for passed, unfinished in ((0, False), (3, True), (6, False), (10, False), (5, True),
                                   (5, False)):
            self.invalid((passed, unfinished), progress(passed, unfinished, **deadline), status)
        self.invalid("a check's reply error without an unfinished check", progress(5, False), status)


class EncodingTests(CheckerRun):
    def test_exit_20_reports_are_strict_json_too(self):
        report, status = self.real(NOOP.replace("lambda *args: None", "None"))
        self.assertEqual((status, self.check(report, status)), (b"20\n", 20))
        data = json.dumps(report).encode()
        for number in (b"NaN", b"Infinity", b"-Infinity", b"1e999", b"2.5"):
            with self.subTest(number=number):
                self.assertEqual(self.check(data.replace(b'"files": 2', b'"files": ' + number),
                                            status), 21)

    def test_only_one_strict_json_object(self):
        for report, status in (self.real(), self.real(NOOP)):
            data = json.dumps(report).encode()
            self.assertEqual(self.check(data, status), int(status))
            files = b'"files": 2'
            self.assertIn(files, data)
            for number in (b"NaN", b"Infinity", b"-Infinity", b"1e999", b"2.0", b"2e0"):
                self.rejects(number, data.replace(files, b'"files": ' + number), status)
            for label, changed in (
                    ("newline", data + b"\n"), ("leading space", b" " + data),
                    ("trailing space", data + b" "), ("second object", data + b"{}"),
                    ("NUL", data + b"\0"), ("BOM", b"\xef\xbb\xbf" + data),
                    ("UTF-16", data.decode().encode("utf-16")),
                    ("UTF-16 without BOM", data.decode().encode("utf-16-le")),
                    ("UTF-32", data.decode().encode("utf-32")),
                    ("invalid UTF-8", data.replace(b'"scope"', b'"\xff"')),
                    ("surrogate", data.replace(b"hfs-test", b"\xed\xa0\x80")),
                    ("duplicate", data.replace(files, files + b", " + files)),
                    ("deep", b"[" * 60000), ("huge number", b'{"a":' + b"9" * 6000 + b"}"),
                    ("array", b"[]"), ("null", b"null"), ("empty", b"")):
                self.rejects(label, changed, status)

    def test_status_file_is_exact(self):
        report, status = self.real(NOOP)
        passed, _ = self.real()
        for saved in (b"", b"1", b"10", b"010\n", b"10\n\n", b"10\r\n", b" 10\n", b"+10\n",
                      b"10 \n", b"10\n10\n", b"-10\n", b"\xd9\xa1\xd9\xa0\n", b"0x0a\n", b"10\0\n",
                      b"1\n", b"2\n", b"11\n", b"255\n"):
            with self.subTest(saved=saved):
                self.assertEqual(self.check(report, saved), 21)
        for saved in (b"0", b"00\n", b"000\n", b"0\n\n", b"-0\n"):
            with self.subTest(saved=saved):
                self.assertEqual(self.check(passed, saved), 21)

    def test_every_value_replaced_by_a_wrong_type(self):
        """No field may be replaced by a wrong type, and nothing may crash the checker."""
        for report, status in (self.real(), self.real(NOOP)):
            for field in report:
                for value in (None, 0, 1, "", [], {}, [None], [{}], True, False, "x", -1):
                    if value == report[field] and type(value) is type(report[field]):
                        continue
                    self.rejects((field, value), {**report, field: value}, status)


class StatusRuleTests(CheckerRun):
    def test_probe_and_checker_agree_on_every_wait_status(self):
        """The checker has its own copy of the rule; neither imports the other."""
        source = CHECKER.read_text()
        self.assertNotIn("importlib", source)
        self.assertNotIn("guest_lock_probe", source)
        self.assertEqual([line for line in source.splitlines()
                          if line.startswith(("import ", "from "))],
                         ["import json", "import os", "import re", "import stat", "import sys"])
        counts = {}
        for status in list(range(-2, 0x10001)) + [1 << 20]:
            for stopped in (False, True):
                mine = probe.worker_end(status, stopped)
                self.assertEqual(mine, checker.worker_end(status, stopped), (status, stopped))
                counts.setdefault(mine, []).append((status, stopped))
        self.assertEqual(counts.pop("clean"), [(0, False), (0, True)])
        self.assertEqual(counts.pop("failed"), [(11 << 8, False), (11 << 8, True)])
        self.assertEqual(counts.pop("close-failed"), [(13 << 8, False), (13 << 8, True)])
        self.assertEqual(counts.pop("stopped"), [(int(signal.SIGTERM), True)])
        self.assertEqual(list(counts), ["crash"])
        for value in (True, False, None, 0.0, "0", [], {}):
            self.assertEqual(probe.worker_end(value, True), "crash")
            self.assertEqual(checker.worker_end(value, True), "crash")

    def test_rule_matches_real_wait_statuses(self):
        for end, expected in ((0, "clean"), (11, "failed"), (13, "close-failed"), (12, "crash"),
                              (1, "crash"), (-signal.SIGTERM, "stopped"), (-signal.SIGKILL, "crash"),
                              (-signal.SIGALRM, "crash")):
            pid = os.fork()
            if not pid:
                if end < 0:
                    signal.signal(-end, signal.SIG_DFL) if end != -signal.SIGKILL else None
                    os.kill(os.getpid(), -end)
                os._exit(end)
            self.assertEqual(probe.worker_end(os.waitpid(pid, 0)[1], True), expected, end)


if __name__ == "__main__":
    import unittest
    unittest.main()
