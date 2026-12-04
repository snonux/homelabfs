"""9r4 review round 2: the checker accepts only event streams the probe can write.

Real probe runs give every positive case. Each forgery changes one real report.
"""
import copy
import json
import os
import subprocess
import sys

from test_check_lock_report import NOOP, SIGNAL_AT_LOCK, CheckerRun, checker
from test_guest_lock_probe_faults import CHECKER
from test_guest_lock_probe_report import CHECKS, SCRIPT

# TERM while the contender waits for its lock: the parent's second lockf is
# the release in posix-blocking (the first is the nonblocking lock).
WAITING = '''
real_lockf, calls = fcntl.lockf, []
def lockf(*args):
    if who() == "P":
        calls.append(1)
        if len(calls) == 2:
            os.kill(PARENT, signal.%s)
    return real_lockf(*args)
fcntl.lockf = lockf
'''
# /proc/locks never shows the waiter, so the probe gives up after case_seconds.
NO_WAIT_EVIDENCE = '''
proc_open = builtins.open
def no_locks(path, *args, **kwargs):
    if path == "/proc/locks":
        return io.StringIO("")
    return proc_open(path, *args, **kwargs)
builtins.open = no_locks
'''


def parent_raises(call, error):
    """The parent's first call of fcntl.<call> fails with error."""
    return '''
real_call, done = fcntl.%s, []
def failing(*args):
    if who() == "P" and not done:
        done.append(1)
        raise %s
    return real_call(*args)
fcntl.%s = failing
''' % (call, error, call)


def worker_raises(call, error):
    """Every fcntl.<call> in a worker fails with error; the worker replies errno."""
    return '''
real_call = fcntl.%s
def failing(*args):
    if who() == "W":
        raise %s
    return real_call(*args)
fcntl.%s = failing
''' % (call, error, call)


def fork_fails(number):
    return '''
real_fork, forks = os.fork, []
def fork():
    forks.append(1)
    if len(forks) == %d:
        raise BlockingIOError(errno.EAGAIN, "Resource temporarily unavailable")
    return real_fork()
os.fork = fork
''' % number


class RealExit10Tests(CheckerRun):
    """Every kind of real failure is still an ordinary, accepted exit 10."""

    def accepted(self, label, code, verdict=10, **kwargs):
        with self.subTest(kind=label):
            report, status = self.real(code, **kwargs)
            self.assertEqual((status, self.check(report, status)), (b"10\n", verdict), report["errors"])
            return report

    def test_check_failures(self):
        self.accepted("no-op flock", NOOP)
        self.accepted("no-op lockf", "fcntl.lockf = lambda *args: None")
        self.accepted("GETLK unlocked", '''
real_fcntl = fcntl.fcntl
def getlk(fd, command, *args):
    result = real_fcntl(fd, command, *args)
    if who() == "W" and command == fcntl.F_GETLK:
        return bytes([2, 0]) + result[2:]
    return result
fcntl.fcntl = getlk
''')
        for name, error in (("EINTR", "InterruptedError(errno.EINTR, 'x')"),
                            ("EIO", "OSError(errno.EIO, 'x')"),
                            ("ETIMEDOUT", "TimeoutError(errno.ETIMEDOUT, 'x')"),
                            ("ENOLCK", "OSError(errno.ENOLCK, 'x')")):
            self.accepted("parent lockf " + name, parent_raises("lockf", error))
            self.accepted("parent flock " + name, parent_raises("flock", error))
            self.accepted("worker flock " + name, worker_raises("flock", error))
            self.accepted("worker lockf " + name, worker_raises("lockf", error))

    def test_setup_and_worker_failures(self):
        for number in (1, 2, 3, 4):
            report = self.accepted("fork %d fails" % number, fork_fails(number))
            self.assertTrue(report["error"].startswith("BlockingIOError"))
            self.assertEqual(report["uncertain_children"], [])
        self.accepted("worker cannot open its file", '''
real_open_fd = os.open
def failing(path, *args, **kwargs):
    if who() == "W" and path == "posix.lock":
        raise OSError(errno.EIO, "Input/output error")
    return real_open_fd(path, *args, **kwargs)
os.open = failing
''')
        self.accepted("lock file exists", 'os.makedirs(root + "/hfs-lock-test/posix.lock")')

    def test_wait_that_ends_before_the_release(self):
        """The blocking lock succeeds at once, so the probe reads a reply too early."""
        report = self.accepted("wait completed early", '''
real_lockf = fcntl.lockf
def lockf(fd, operation, *args):
    if who() == "W" and not operation & (fcntl.LOCK_NB | fcntl.LOCK_UN):
        return None
    return real_lockf(fd, operation, *args)
fcntl.lockf = lockf
''')
        # If both replies arrive in one read, select sees nothing more and the
        # wait for kernel evidence runs out instead.
        self.assertTrue(report["error"].startswith(
            ("Refused: expected must-remain-blocked, received ",
             "TimeoutError: no kernel entered-wait evidence")), report["error"])

    def test_slow_reply_after_the_wait_is_ordinary(self):
        """The contender got its lock after the release but replies late.

        Its entering-wait already answered (Paul's rule), so the deadline at
        the reply after the wait is an ordinary exit 10, not an unanswered one.
        """
        report = self.accepted("slow after its blocking lock", '''
real_lockf, slept = fcntl.lockf, []
def lockf(fd, operation, *args):
    result = real_lockf(fd, operation, *args)
    if who() == "W" and not operation & (fcntl.LOCK_NB | fcntl.LOCK_UN) and not slept:
        slept.append(1)
        time.sleep(5)
    return result
fcntl.lockf = lockf
''', case=2)
        self.assertEqual((report["error"], report["unanswered_workers"]),
                         ("TimeoutError: child protocol deadline", []))

    def test_posix_contender_fails_after_the_holder_exits(self):
        """The holder exited cleanly; the contender is stopped by cleanup."""
        report = self.accepted("posix contender's eighth lockf", '''
real_lockf, calls = fcntl.lockf, []
def lockf(*args):
    if who() == "W":
        calls.append(1)
        if len(calls) == 8:
            raise OSError(errno.ENOLCK, "No locks available")
    return real_lockf(*args)
fcntl.lockf = lockf
''')
        self.assertTrue(report["error"].startswith("Refused: expected acquired, received "))
        self.assertEqual(report["checks"], CHECKS[:3])

    def test_deadlines_and_signals(self):
        for signum in ("SIGTERM", "SIGINT", "SIGALRM"):
            self.accepted("%s at the first lock" % signum, SIGNAL_AT_LOCK % signum)
            self.accepted("%s while a worker waits" % signum, WAITING % signum)
        self.accepted("no kernel wait evidence", NO_WAIT_EVIDENCE, case=2)


class WaitingWorkerTests(CheckerRun):
    """Paul's rule: a worker that waits for its lock has answered."""

    def test_waiting_worker_is_not_unanswered(self):
        for code, kwargs in ((WAITING % "SIGTERM", {}), (NO_WAIT_EVIDENCE, {"case": 2})):
            with self.subTest(code=code[:60]):
                report, status = self.real(code, **kwargs)
                stopped = [e["pid"] for e in report["child_cleanup"] if e.get("status") == 15]
                last = {pid: [e for e in report["events"] if e.get("pid") == pid][-1]["event"]
                        for pid in stopped}
                self.assertIn("entering-wait", last.values(), report["child_cleanup"])
                self.assertEqual(report["unanswered_workers"], [])
                self.assertEqual((status, self.check(report, status)), (b"10\n", 10))

    def test_inconsistent_waiting_worker_is_rejected(self):
        report, status = self.real(WAITING % "SIGTERM")
        events = report["events"]
        wait = next(i for i, e in enumerate(events) if e.get("event") == "entering-wait")
        pid = events[wait]["pid"]
        for label, changed in (
                ("no entering-wait", events[:wait] + events[wait + 1:]),
                ("a later reply", events + [{**events[wait], "event": "unlocked"}]),
                ("a reply before the wait was seen", events[:wait] + [
                    {**events[wait], "event": "acquired"}, events[wait]] + events[wait + 1:])):
            self.rejects(label, {**report, "events": changed}, status)
        for raw in (12 << 8, 13 << 8, 9, 0x7f):
            self.rejects(("status", raw), {**report, "child_cleanup": [
                {**e, "status": raw} if e.get("pid") == pid and "status" in e else e
                for e in report["child_cleanup"]]}, status)
        self.rejects("waiting worker without TERM", {**report, "child_cleanup": [
            e for e in report["child_cleanup"] if not (e.get("pid") == pid and "term_sent" in e)]},
            status)


class ForgeryTests(CheckerRun):
    """The review's forgeries: each changes a real report, and none may count."""

    @staticmethod
    def readies(report):
        return [e["pid"] for e in report["events"] if e.get("event") == "ready"]

    def holders(self, report):
        return self.readies(report)[1::2]

    @staticmethod
    def first_wait(report):
        return next(e for e in report["events"] if "kernel_wait" in e)

    @staticmethod
    def inode(report, wait):
        """The inode of the family whose wait this is."""
        before = report["events"][:report["events"].index(wait)]
        return [e for e in before if "ino" in e][-1]["ino"]

    def one_inode(self, report):
        """Every event on the posix inode, the kernel wait lines included."""
        posix = next(e["ino"] for e in report["events"] if "ino" in e)
        waits = [(e, self.inode(report, e)) for e in report["events"] if "kernel_wait" in e]
        for event, inode in waits:
            event["kernel_wait"] = event["kernel_wait"].replace(":%d " % inode, ":%d " % posix)
        for event in report["events"]:
            if "ino" in event:
                event["ino"] = posix

    def changed(self, report, change):
        report = copy.deepcopy(report)
        change(report)
        return report

    def test_forged_passes(self):
        report, status = self.real()
        self.assertEqual((status, self.check(report, status)), (b"0\n", 0))
        events = report["events"]
        wait = next(i for i, e in enumerate(events) if e.get("event") == "entering-wait")
        first = report["child_cleanup"][0]["pid"]

        def each(name, **change):
            return lambda r: [e.update(change) for e in r["events"] if e.get("event") == name]

        def keep(test):
            return lambda r: r.update(events=[e for e in r["events"] if test(e)])
        forgeries = {
            "no lock replies": keep(lambda e: "event" not in e or e["event"] == "ready"),
            "conflict errno 5": each("errno", errno=5),
            "GETLK unlocked": lambda r: [e["result"].update(type=2, pid=0)
                                         for e in r["events"] if e.get("event") == "getlk"],
            "empty kernel waits": lambda r: [e.update(kernel_wait="") for e in r["events"]
                                             if "kernel_wait" in e],
            "three events reversed": lambda r: r["events"].__setitem__(
                slice(wait, wait + 3), r["events"][wait:wait + 3][::-1]),
            "an inode per worker": lambda r: [e.update(ino=e["pid"]) for e in r["events"] if "ino" in e],
            "an extra EIO errno": lambda r: r["events"].append(
                {**next(e for e in r["events"] if e.get("event") == "errno"), "errno": 5}),
            "one PID on every reply": lambda r: [e.update(pid=first) for e in r["events"]
                                                 if e.get("event") not in (None, "ready")],
            "both waits in one family": lambda r: r["events"].append(r["events"].pop(
                next(i for i, e in enumerate(r["events"]) if "kernel_wait" in e))),
            "every ready at the end": lambda r: r.update(
                events=[e for e in r["events"] if e.get("event") != "ready"]
                + [e for e in r["events"] if e.get("event") == "ready"]),
            "GETLK of another worker": lambda r: [e["result"].update(pid=first)
                                                  for e in r["events"] if e.get("event") == "getlk"],
            "a kernel wait of another PID": lambda r: [
                e.update(kernel_wait=e["kernel_wait"].replace(" WRITE ", " WRITE 1"))
                for e in r["events"] if "kernel_wait" in e],
            "families on one inode": lambda r: [
                e.update(ino=events[next(i for i, x in enumerate(events) if "ino" in x)]["ino"])
                for e in r["events"] if "ino" in e],
            "families on one inode, waits too": self.one_inode,
            "a case renamed": lambda r: r["events"].__setitem__(
                next(i for i, e in enumerate(r["events"]) if "case" in e), {"case": "x"}),
            "a kernel wait on another inode": lambda r: [
                e.update(kernel_wait=e["kernel_wait"].replace(":%d " % self.inode(r, e), ":1 "))
                for e in r["events"] if "kernel_wait" in e],
            "a posix wait as FLOCK": lambda r: self.first_wait(r).update(
                kernel_wait=self.first_wait(r)["kernel_wait"].replace(" POSIX ", " FLOCK ")),
            "a posix wait to EOF": lambda r: self.first_wait(r).update(
                kernel_wait=self.first_wait(r)["kernel_wait"].replace(" 0 7", " 0 EOF")),
            "the holders on another inode": lambda r: [
                e.update(ino=e["ino"] + 1000) for e in r["events"]
                if "ino" in e and e["pid"] in self.holders(r)],
            "the last worker failed": lambda r: r["child_cleanup"][-1].update(status=11 << 8),
            "the last worker stopped": lambda r: r["child_cleanup"].insert(
                0, {"pid": r["child_cleanup"][-1]["pid"], "term_sent": True}),
        }
        for label, change in forgeries.items():
            self.rejects(label, self.changed(report, change), status)

    def test_forged_failures(self):
        report, status = self.real(NOOP)
        self.assertEqual(self.check(report, status), 10)
        events = [e for e in report["events"] if "case" not in e]
        all_passed = {"checks": CHECKS, "check_unfinished": None, "checks_not_run": []}
        # Two flock workers of a real failure, one with a posix worker's PID.
        flock = self.readies(report)[2]
        reused = self.changed(report, lambda r: (
            [e.update(pid=self.readies(report)[0]) for e in r["events"] if e.get("pid") == flock],
            r.update(child_cleanup=[e for e in r["child_cleanup"] if e["pid"] != flock])))
        self.rejects("a ready with a PID already used", reused, status)
        for label, change in (
                ("PermissionError with every check passed", {
                    **all_passed, "error": "PermissionError: [Errno 13] x",
                    "errors": ["PermissionError: [Errno 13] x"]}),
                ("a conflict errno error without the errno", {
                    "error": "Refused: unexpected conflict errno",
                    "errors": ["Refused: unexpected conflict errno"]}),
                ("a begin deadline in the middle of a check", {
                    "error": "TimeoutError: overall fixture deadline",
                    "errors": ["TimeoutError: overall fixture deadline"]}),
                ("the cases dropped", {"events": events}),
                ("the events reversed", {"events": report["events"][::-1]}),
                ("two mismatched replies", {"events": report["events"] + report["events"][-1:]}),
                ("a mismatched reply from the other worker", {"events": report["events"][:-1] + [
                    {**report["events"][-1], "pid": next(
                        e["pid"] for e in report["events"] if e.get("event") == "ready"
                        and e["pid"] != report["events"][-1]["pid"])}]})):
            self.rejects(label, {**report, **change}, status)


class ErrorClassTests(CheckerRun):
    """The first error must be one that the code at the cut can raise.

    Each report is a real failed run cut back to a step, with the checks
    that a stop there leaves; only the first error changes.
    """

    def cut(self, report, step):
        stream = checker.STREAM
        events = [e for e in report["events"] if e.get("event") != "worker-failed"]
        kept = events[:sum(1 for s in stream[:step] if s[0] in ("case", "reply", "wait"))]
        passes = [s[1] for s in stream[:step] if s[0] == "pass"]
        starts = [s[1] for s in stream[:step] if s[0] == "start"]
        unfinished = starts[-1] if starts and starts[-1] not in passes else None
        readies = [e["pid"] for e in kept if e.get("event") == "ready"]
        # Workers that no exit reaped before the cut got cleanup's TERM.
        live = [pid for role, pid in enumerate(readies) if checker.EXITS[role] > step]
        cleanup = [{"pid": pid, "term_sent": True} for pid in live] + [
            {**e, "status": 15} if e["pid"] in live else e
            for e in report["child_cleanup"] if e["pid"] in readies and "status" in e]
        return {**report, "events": kept, "checks": passes, "check_unfinished": unfinished,
                "checks_not_run": [c for c in CHECKS if c not in passes and c != unfinished],
                "child_cleanup": cleanup}

    def owing_failed(self, report, role):
        """The worker of role failed on its own (11) and still got cleanup's TERM."""
        pid = [e["pid"] for e in report["events"] if e.get("event") == "ready"][role]
        return {**report, "child_cleanup": [{**e, "status": 11 << 8} if e["pid"] == pid
                                            and "status" in e else e
                                            for e in report["child_cleanup"]]}

    def errors(self, report, error):
        return {**report, "error": error, "errors": [error]}

    def test_each_kind_of_code_raises_only_its_own_errors(self):
        report, status = self.real(NOOP)
        stream = checker.STREAM
        index = {(s[0], s[1], s[2], s[3]): i for i, s in enumerate(stream)}
        steps = {
            "a reply": index[("reply", "acquired", 0, "P")],
            "the kernel wait": index[("wait", None, 0, "W")],
            "the release": index[("reply", "acquired", 0, "RLP")],
            "the flock setup": index[("case", "flock-setup", None, "XD")],
            "a case": index[("case", "posix-blocking", None, "D")],
        }
        allowed = {
            "a reply": ["BrokenPipeError: [Errno 1] x", "Refused: incomplete child protocol"],
            "the kernel wait": ["TimeoutError: no kernel entered-wait evidence", "PermissionError: [Errno 1] x"],
            "the release": ["Refused: wait completed before release", "PermissionError: [Errno 1] x"],
            "the flock setup": ["ChildProcessError: [Errno 1] x",
                                "TimeoutError: overall fixture deadline"],
            "a case": ["TimeoutError: overall fixture deadline"],
        }
        refused = {
            "a reply": ["PermissionError: [Errno 1] x", "TimeoutError: overall fixture deadline",
                        "Refused: wait completed before release"],
            "the kernel wait": ["Refused: wait completed before release",
                                "Refused: child did not exit cleanly"],
            "the release": ["TimeoutError: no kernel entered-wait evidence",
                            "TimeoutError: overall fixture deadline"],
            "the flock setup": ["PermissionError: [Errno 1] x", "Refused: incomplete child protocol"],
            "a case": ["BrokenPipeError: [Errno 1] x", "PermissionError: [Errno 1] x"],
        }
        for label, step in steps.items():
            cut = self.cut(report, step)
            for error in allowed[label] + ["InterruptedError: entrypoint terminated"]:
                with self.subTest(at=label, error=error):
                    forged = self.errors(cut, error)
                    if error in checker.PROTOCOL_ERRORS and label == "a reply":
                        # The contender owed this reply, so it ended on its own.
                        forged = self.owing_failed(forged, 0)
                    self.assertEqual(self.check(forged, status), 10)
            for error in refused[label]:
                self.rejects((label, error), self.errors(cut, error), status)
        # A failed exit needs the exiting worker's failure (the posix contender here).
        cut = self.errors(self.cut(report, steps["the flock setup"]), "Refused: child did not exit cleanly")
        contender = [e["pid"] for e in report["events"] if e.get("event") == "ready"][0]
        failed = {**cut, "child_cleanup": [{**e, "status": 11 << 8} if e["pid"] == contender else e
                                           for e in cut["child_cleanup"]]}
        self.assertEqual(self.check(failed, status), 10)
        self.rejects("a failed exit with a clean worker", cut, status)


class RealFailureForgeryTests(CheckerRun):
    """Forgeries of real failures whose valid form the checker must accept."""

    def test_conflict_errno_needs_its_own_error(self):
        report, status = self.real(worker_raises("flock", "OSError(errno.ENOLCK, 'x')"))
        self.assertEqual((report["error"], self.check(report, status)),
                         ("Refused: unexpected conflict errno", 10))
        for error in ("Refused: incomplete child protocol", "Refused: expected errno, received x"):
            self.rejects(error, {**report, "error": error, "errors": [error]}, status)

    def test_holder_that_exited_was_clean(self):
        report, status = self.real('''
real_lockf, calls = fcntl.lockf, []
def lockf(*args):
    if who() == "W":
        calls.append(1)
        if len(calls) == 8:
            raise OSError(errno.ENOLCK, "No locks available")
    return real_lockf(*args)
fcntl.lockf = lockf
''')
        self.assertEqual(self.check(report, status), 10)
        holder = [e["pid"] for e in report["events"] if e.get("event") == "ready"][1]
        stopped = {**report, "child_cleanup": [{"pid": holder, "term_sent": True}] + [
            {**e, "status": 15} if e["pid"] == holder else e for e in report["child_cleanup"]]}
        self.rejects("the exited holder was stopped", stopped, status)

    def test_no_workers_without_admission(self):
        self.reset()
        run = self.bounded([sys.executable, "-I", "-B", str(SCRIPT)], json.dumps(self.request()).encode())
        report = json.loads(run[1])
        self.assertEqual((run[0], report["transport_observed"], self.check(report, b"10\n")),
                         (10, None, 10))
        self.rejects("a worker", {**report, "child_cleanup": [
            {"pid": 12345, "reaped": True, "status": 0}]}, b"10\n")


def holder_on(op, action):
    """The first worker to receive op runs action first; for these ops, a holder."""
    return '''
real_loads, seen = json.loads, []
def loads(data, *args, **kwargs):
    value = real_loads(data, *args, **kwargs)
    if who() == "W" and isinstance(value, dict) and value.get("op") == %r and not seen:
        seen.append(1)
        %s
    return value
json.loads = loads
''' % (op, action)


class AnswerForgeryTests(CheckerRun):
    """Review round 3: a stopped worker that owed a reply, and an exit that never failed."""

    def test_stopped_worker_that_owed_a_reply_is_unanswered(self):
        for op in ("close-other", "exit", "reopen"):
            with self.subTest(op=op):
                report, status = self.real(holder_on(op, "time.sleep(5)"), case=2)
                self.assertEqual(len(report["unanswered_workers"]), 1, report["errors"])
                self.assertEqual((status, self.check(report, status)), (b"10\n", 20))
                self.rejects(("forged as answered", op), {**report, "unanswered_workers": []}, status)

    def test_failed_exit_shows_its_failure(self):
        report, status = self.real(holder_on("exit", "os._exit(11)"))
        self.assertEqual(report["error"], "Refused: child did not exit cleanly")
        self.assertEqual((status, self.check(report, status)), (b"10\n", 10))
        holder = [e["pid"] for e in report["events"] if e.get("event") == "ready"][1]
        for label, change in (("a clean status", lambda e: {**e, "status": 0}),
                              ("a crash status", lambda e: {**e, "status": 12 << 8})):
            forged = {**report, "child_cleanup": [change(e) if e["pid"] == holder and "status" in e
                                                  else e for e in report["child_cleanup"]]}
            self.rejects(label, forged, status)
        self.assertEqual(self.check(self.ended(report, holder, 11 << 8, False), status), 10)
        stopped = {**report, "child_cleanup": [{"pid": holder, "term_sent": True}] + [
            {**e, "status": 15} if e["pid"] == holder else e for e in report["child_cleanup"]]}
        self.rejects("stopped", stopped, status)

    @staticmethod
    def ended(report, pid, status, term):
        """report with pid's end changed to status, with or without our TERM."""
        cleanup = [e for e in report["child_cleanup"] if not (e["pid"] == pid and "term_sent" in e)]
        cleanup = [{**e, "status": status} if e["pid"] == pid else e for e in cleanup]
        return {**report, "child_cleanup": ([{"pid": pid, "term_sent": True}] if term else []) + cleanup}

    def test_owing_worker_cannot_have_ended_another_way(self):
        """Review round 4: cleanup TERMs every live worker; 0 means EOF or exit."""
        report, status = self.real(holder_on("close-other", "time.sleep(5)"), case=2)
        holder = report["unanswered_workers"][0]
        forged = {**report, "unanswered_workers": []}
        for label, raw, term in (("status 0, no TERM", 0, False), ("status 0, TERM", 0, True),
                                 ("status 11, no TERM", 11 << 8, False)):
            self.rejects(label, self.ended(forged, holder, raw, term), status)
        # The worker failed while its TERM was deferred: a real shape.
        self.assertEqual(self.check(self.ended(forged, holder, 11 << 8, True), status), 10)
        # Review round 4's mutation 23: every protocol error counts, not only the deadline.
        for error in ("Refused: incomplete child protocol", "Refused: oversized child response",
                      "Refused: child PID/inode/open evidence differs"):
            self.rejects(error, {**forged, "error": error, "errors": [error]}, status)

    def test_live_workers_were_all_stopped(self):
        """Every worker that no exit reaped got cleanup's TERM, the unseen one too."""
        report, status = self.real(NOOP)
        self.assertEqual(self.check(report, status), 10)
        for entry in report["child_cleanup"]:
            if "term_sent" in entry:
                # Status 11 without TERM: a worker that failed on its own. Cleanup
                # would still have sent it TERM, since no exit reaped it.
                self.rejects(("no TERM", entry["pid"]),
                             self.ended(report, entry["pid"], 11 << 8, False), status)

    def test_one_worker_per_role(self):
        """A holder with its contender's PID, both still live, is no real run."""
        report, status = self.real(SIGNAL_AT_LOCK % "SIGTERM")
        self.assertEqual(self.check(report, status), 10)
        contender, holder = [e["pid"] for e in report["events"] if e.get("event") == "ready"][:2]
        reused = {**report,
                  "events": [{**e, "pid": contender} if e.get("pid") == holder else e
                             for e in report["events"]],
                  "child_cleanup": [e for e in report["child_cleanup"] if e["pid"] != holder]}
        self.rejects("the holder reuses the contender's PID", reused, status)

    def test_at_most_one_worker_before_its_ready(self):
        """Only the worker forked for the next ready can lack one."""
        report, status = self.real('''
real_open_fd = os.open
def failing(path, *args, **kwargs):
    if who() == "W" and path == "posix.lock":
        raise OSError(errno.EIO, "Input/output error")
    return real_open_fd(path, *args, **kwargs)
os.open = failing
''')
        self.assertEqual(self.check(report, status), 10)
        extra = 4194000
        second = {**report, "child_cleanup": [{"pid": extra, "term_sent": True}]
                  + report["child_cleanup"] + [{"pid": extra, "reaped": True, "status": 11 << 8}]}
        self.rejects("a second worker without a ready", second, status)

    def test_signal_after_a_send_leaves_the_worker_unanswered(self):
        """Signals before a send stay ordinary (RealExit10Tests); after one, not."""
        report, status = self.real(holder_on("close-other", "os.kill(PARENT, signal.SIGTERM)"))
        self.assertEqual((report["error"], self.check(report, status)),
                         ("InterruptedError: entrypoint terminated", 20))
        self.assertEqual(len(report["unanswered_workers"]), 1)


class InputFileTests(CheckerRun):
    def test_fifo_without_a_writer_does_not_block(self):
        report, status = self.real()
        fifo = self.base / "fifo"
        os.mkfifo(fifo)
        saved = self.base / "status"
        saved.write_bytes(status)
        data = self.base / "report"
        data.write_text(json.dumps(report))
        for paths in ((fifo, saved), (data, fifo), ("/dev/zero", saved)):
            with self.subTest(paths=paths):
                done = subprocess.run([sys.executable, "-I", "-B", str(CHECKER), *map(str, paths)],
                                      capture_output=True, timeout=10, check=False)
                self.assertEqual(done.returncode, 21)


if __name__ == "__main__":
    import unittest
    unittest.main()
