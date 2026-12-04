"""9r4 review round 1: lost close errors, swallowed signals, forks and progress.

Every test runs the real probe, and most also run the real checker on its
output, through testdata/lock_probe_trace.py. Nothing here is a live 9p result.
"""
import json
import os
import subprocess
import sys
import time

from test_guest_lock_probe_report import CHECKS, HERE, SCRIPT, ProbeRun, probe

TRACE = HERE / "testdata" / "lock_probe_trace.py"
CHECKER = HERE / "check-lock-report.py"

# Workers fail to close their inherited root (really closing it first).
WORKER_ROOT_CLOSE = '''
def failing_close(fd):
    if who() == "W" and name(fd) == "root":
        %s
        real_close(fd)
        log("closefail")
        raise OSError(errno.EACCES, "Permission denied")
    real_close(fd)
os.close = failing_close
'''


class FaultRun(ProbeRun):
    def fault_run(self, code="", fire=None, case=5, overall=20, script=SCRIPT, **kwargs):
        """Run the probe with code and fire; keep its status, stdout and stderr."""
        self.reset()
        request = self.request()
        request["budgets"] = {"overall_seconds": overall, "case_seconds": case}
        environment = {**os.environ, "HFS_LOCK_CODE": code, "HFS_LOCK_FIRE": json.dumps(fire or {})}
        return self.bounded([sys.executable, "-I", "-B", str(TRACE), str(script), str(self.root),
                             str(request["mount_id"]), str(self.log)],
                            json.dumps(request).encode(), env=environment, **kwargs)

    def verdict(self, run):
        """The checker's exit status for this run."""
        report, status = self.base / "report", self.base / "status"
        report.write_bytes(run[1])
        status.write_text("%d\n" % run[0])
        return subprocess.run([sys.executable, "-I", "-B", str(CHECKER), str(report), str(status)],
                              capture_output=True, timeout=20, check=False).returncode

    def outcome(self, run):
        """(probe status, checker status, error), or the raw size if invalid."""
        try:
            error = json.loads(run[1]).get("error")
        except ValueError:
            error = "invalid report, %d bytes" % len(run[1])
        return run[0], self.verdict(run), error

    def fired(self):
        return "fired" in self.log.read_text()


class LostCloseTests(FaultRun):
    """Finding 1: a worker's failed close must never end as a valid exit 10."""

    def test_signal_before_the_parent_reads_a_close_error(self):
        """Case A: the message is in the socket when the constructor gives up."""
        for signum in ("SIGALRM", "SIGTERM", "SIGINT"):
            with self.subTest(signal=signum):
                run = self.fault_run(WORKER_ROOT_CLOSE % "pass" + '''
real_select, calls = select.select, []
def slow_select(*args):
    if who() == "P" and not calls:
        calls.append(1)
        time.sleep(1)  # the worker has sent its messages by now
        os.kill(PARENT, signal.%s)
        time.sleep(0.01)
    return real_select(*args)
select.select = slow_select
''' % signum)
                self.assertIn("closefail", self.log.read_text())
                self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))

    def test_case_deadline_before_a_worker_can_report_its_close_error(self):
        """Case B: the close outlasts the deadline, as an uninterruptible one can."""
        run = self.fault_run(WORKER_ROOT_CLOSE % (
            "signal.pthread_sigmask(signal.SIG_BLOCK, {signal.SIGTERM}); time.sleep(2.3)"), case=2)
        self.assertIn("closefail", self.log.read_text())
        self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))

    def test_worker_stopped_before_ready_is_not_an_ordinary_failure(self):
        """TERM kills the worker before it can report its failed close."""
        run = self.fault_run(WORKER_ROOT_CLOSE % "time.sleep(0)" + '''
real_failing = os.close
def stuck_after_close(fd):
    try:
        real_failing(fd)
    except OSError:
        time.sleep(5)  # failed, but not yet recorded or sent
        raise
os.close = stuck_after_close
''', case=2)
        self.assertIn("closefail", self.log.read_text())
        self.assertEqual(self.outcome(run)[:2], (10, 20), self.outcome(run))

    def test_worker_stopped_in_a_check_close_is_not_an_ordinary_failure(self):
        """The same for a check's own close, after the worker was ready."""
        run = self.fault_run('''
def stuck_close(fd):
    if who() == "W" and name(fd) == "posix.lock" and stuck:
        real_close(fd)
        log("closefail")
        time.sleep(5)
        raise OSError(errno.EIO, "injected")
    real_close(fd)
stuck = []
real_lockf = fcntl.lockf
def lockf(*args):
    if who() == "W":
        stuck.append(1)
    return real_lockf(*args)
fcntl.lockf, os.close = lockf, stuck_close
''', case=2)
        self.assertIn("closefail", self.log.read_text())
        self.assertEqual(self.outcome(run)[:2], (10, 20), self.outcome(run))


    def test_close_error_survives_a_lost_message(self):
        """Only the worker's exit status 13 still shows the failed close."""
        run = self.fault_run(WORKER_ROOT_CLOSE % "pass" + '''
real_sendall = socket.socket.sendall
def sendall(self, data, *args):
    if who() == "W" and b"close-failed" in data:
        raise BrokenPipeError(errno.EPIPE, "Broken pipe")
    return real_sendall(self, data, *args)
socket.socket.sendall = sendall
''')
        report = json.loads(run[1])
        self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))
        self.assertIn(13 << 8, [entry.get("status") for entry in report["child_cleanup"]])
        self.assertEqual([c["error"] for c in report["close_errors"]], ["failed close, message lost"])

    def test_signal_between_reading_and_recording_a_close_error(self):
        """No handled signal may land between the socket and the record."""
        for function, text in (("fill", "self.buffer += data"),
                               ("diagnostic", "self.fixture.events.append(event)")):
            for signum in ("SIGALRM", "SIGTERM", "SIGINT"):
                with self.subTest(function=function, signal=signum):
                    run = self.fault_run(WORKER_ROOT_CLOSE % "pass", fire={
                        "who": "P", "function": function, "text": text,
                        "action": "os.kill(PARENT, signal.%s)" % signum})
                    self.assertTrue(self.fired())
                    self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))
                    self.assertTrue(json.loads(run[1])["close_errors"])

    def test_real_ebadf_in_a_worker_is_a_close_error(self):
        run = self.fault_run((WORKER_ROOT_CLOSE % "pass").replace("errno.EACCES", "errno.EBADF"))
        self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))
        self.assertEqual([c["errno"] for c in json.loads(run[1])["close_errors"]], [9] * 4)

    def test_term_cannot_hide_a_worker_failure_that_was_caught(self):
        """TERM is deferred from the caught crash to the worker's exit."""
        run = self.fault_run('''
real_flock, real_sendall = fcntl.flock, socket.socket.sendall
def flock(*args):
    if who() == "W":
        raise KeyError("injected")
    return real_flock(*args)
def sendall(self, data, *args):
    if who() == "W" and b"worker-failed" in data:
        os.kill(PARENT, signal.SIGALRM)
        time.sleep(0.7)  # the parent's TERM comes in here
        raise BrokenPipeError(errno.EPIPE, "Broken pipe")
    return real_sendall(self, data, *args)
fcntl.flock, socket.socket.sendall = flock, sendall
''')
        self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))
        self.assertIn(12 << 8, [e.get("status") for e in json.loads(run[1])["child_cleanup"]])

    def test_signal_before_the_lock_file_or_proc_file_is_closed(self):
        """A later close still happens, once, and its error still counts."""
        run = self.fault_run('''
def close(fd):
    if who() == "P" and name(fd) == "posix.lock":
        real_close(fd)
        log("closefail")
        raise OSError(errno.EIO, "injected")
    real_close(fd)
os.close = close
''', fire={"who": "P", "function": "lock_file", "text": "close_owned(self.files, filename)",
           "action": "os.kill(PARENT, signal.SIGTERM)"})
        self.assertEqual(self.log.read_text().count("closefail"), 1)
        self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))
        run = self.fault_run('''
class Failing(io.StringIO):
    def close(self):
        if not self.closed:
            super().close()
            log("closefail")
            raise OSError(errno.EIO, "injected")
proc_open, opened = builtins.open, []
def failing_open(path, *args, **kwargs):
    stream = proc_open(path, *args, **kwargs)
    if path == "/proc/self/mountinfo" and not opened:
        opened.append(1)
        return Failing(stream.read())
    return stream
builtins.open = failing_open
''', fire={"who": "P", "function": "proc_text", "text": "close_proc_files(path)",
           "action": "os.kill(PARENT, signal.SIGTERM)"})
        self.assertEqual(self.log.read_text().count("closefail"), 1)
        self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))


class CleanupTests(FaultRun):
    """Whatever ends a cleanup early, main finishes it exactly once."""

    NOOP = "fcntl.flock = lambda *args: None\n"

    def test_signal_just_before_cleanup_leaves_nothing_behind(self):
        for signum in ("SIGALRM", "SIGTERM", "SIGINT"):
            with self.subTest(signal=signum):
                run = self.fault_run(self.NOOP, fire={
                    "who": "P", "function": "run", "text": "self._cleanup()",
                    "action": "os.kill(PARENT, signal.%s)" % signum})
                self.assertTrue(self.fired())
                report = json.loads(run[1])
                self.assertEqual(self.outcome(run)[:2], (10, 10), self.outcome(run))
                self.assertTrue(report["error"].startswith("Refused: expected errno"))
                self.assertEqual((len(report["errors"]), report["uncertain_children"]), (2, []))

    def test_signal_just_before_cleanup_keeps_the_leaf_close_error(self):
        run = self.fault_run('''
def close(fd):
    if who() == "P" and name(fd) == "hfs-lock-test":
        real_close(fd)
        log("closefail")
        raise OSError(errno.EACCES, "Permission denied")
    real_close(fd)
os.close = close
''', fire={"who": "P", "function": "run", "text": "self._cleanup()",
           "action": "os.kill(PARENT, signal.SIGTERM)"})
        self.assertEqual(self.log.read_text().count("closefail"), 1)
        self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))

    def test_crash_inside_cleanup_sends_each_worker_one_term(self):
        run = self.fault_run(self.NOOP, fire={
            "who": "P", "function": "_cleanup",
            "text": "if not child.reap(self.cleanup_deadline) and not child.reaped:",
            "action": "raise RuntimeError('injected')"})
        self.assertTrue(self.fired())
        report = json.loads(run[1])
        sent = [entry["pid"] for entry in report["child_cleanup"] if "term_sent" in entry]
        self.assertEqual((len(sent), len(set(sent)), report["uncertain_children"]), (2, 2, []))
        self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))

    def test_crash_while_main_finishes_is_recorded(self):
        run = self.fault_run(fire={
            "who": "P", "function": "finish", "text": 'close_proc_files("/proc file")',
            "action": "raise RuntimeError('injected')"})
        self.assertTrue(self.fired())
        self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))
        self.assertEqual(json.loads(run[1])["checks"], CHECKS)

    def test_second_cleanup_keeps_the_first_deadline(self):
        fixture = probe.Fixture(-1, "test")
        fixture.cleanup_deadline = 5.0
        fixture._cleanup()
        self.assertEqual((fixture.cleanup_deadline, fixture.cleaned), (5.0, True))

    def test_late_signals_after_settling_cannot_raise(self):
        """Run in a child process, because settling changes its handlers."""
        for signum in ("SIGALRM", "SIGTERM", "SIGINT"):
            with self.subTest(signal=signum):
                done = subprocess.run([sys.executable, "-I", "-B", "-c", (
                    "import importlib.util, os, signal\n"
                    "spec = importlib.util.spec_from_file_location('p', %r)\n"
                    "p = importlib.util.module_from_spec(spec); spec.loader.exec_module(p)\n"
                    "signal.signal(signal.%s, p.raise_signal(TimeoutError, 'late'))\n"
                    "timer = signal.setitimer\n"
                    "def setitimer(*args):\n"
                    "    os.kill(os.getpid(), signal.%s)\n"
                    "    return timer(*args)\n"
                    "signal.setitimer = setitimer\n"
                    "p.settle_signals()\n"
                    "os.kill(os.getpid(), signal.%s)\n"
                    "print(p.SIGNALS['first'], p.SIGNALS['raised'])\n")
                    % (str(SCRIPT), signum, signum, signum)],
                    capture_output=True, text=True, timeout=20, check=False)
                self.assertEqual((done.returncode, done.stdout), (0, "TimeoutError: late None\n"),
                                 done.stderr)


class SignalTests(FaultRun):
    """Finding 2: no run that received a handled signal before cleanup passes."""

    def test_signal_swallowed_by_realpath_then_the_alarm(self):
        """Case C: realpath ignores OSError, which the TERM handler raises."""
        run = self.fault_run('''
real_lstat, real_lockf, done = os.lstat, fcntl.lockf, []
def lstat(path, *args, **kwargs):
    if who() == "P" and os.fspath(path) == root and "term" not in done:
        done.append("term")
        os.kill(PARENT, signal.SIGTERM)
    return real_lstat(path, *args, **kwargs)
def lockf(*args):
    if who() == "P" and "alarm" not in done:
        done.append("alarm")
        os.kill(PARENT, signal.SIGALRM)
    return real_lockf(*args)
os.lstat, fcntl.lockf = lstat, lockf
''')
        self.assertEqual(self.outcome(run)[:2], (10, 10), self.outcome(run))
        # The signal itself ended the run, before anything was created.
        self.assertEqual(json.loads(run[1])["error"], "InterruptedError: entrypoint terminated")
        self.assertEqual(list(self.root.iterdir()), [])

    SWALLOW = '''
real_lockf, done = fcntl.lockf, []
def lockf(*args):
    if who() == "P" and not done:
        done.append("swallowed")
        try:
            os.kill(PARENT, signal.%s)
            time.sleep(0.01)
        except BaseException as failure:
            log("swallowed", type(failure).__name__)
    elif who() == "P" and %s and len(done) == 1:
        done.append("alarm")
        os.kill(PARENT, signal.SIGALRM)
        time.sleep(0.01)
    return real_lockf(*args)
fcntl.lockf = lockf
'''

    def test_swallowed_signal_still_fails_the_run(self):
        for signum in ("SIGALRM", "SIGTERM", "SIGINT"):
            with self.subTest(signal=signum):
                run = self.fault_run(self.SWALLOW % (signum, False))
                self.assertIn("swallowed", self.log.read_text())
                self.assertEqual(self.outcome(run)[:2], (10, 10), self.outcome(run))
                self.assertEqual(json.loads(run[1])["checks"], CHECKS)

    def test_alarm_still_works_after_a_swallowed_signal(self):
        for signum in ("SIGALRM", "SIGTERM", "SIGINT"):
            with self.subTest(signal=signum):
                run = self.fault_run(self.SWALLOW % (signum, True))
                self.assertIn("swallowed", self.log.read_text())
                # The alarm comes while a worker waits for its lock. Since
                # review round 2 (Paul's decision), that worker has answered.
                self.assertEqual(self.outcome(run)[:2], (10, 10), self.outcome(run))
                self.assertIn("TimeoutError: entrypoint deadline", json.loads(run[1])["errors"])
                self.assertLess(len(json.loads(run[1])["checks"]), len(CHECKS))

    def test_signal_flagged_as_the_signals_settle_is_remembered(self):
        """It is too late to raise, but the run still fails and still cleans up."""
        for signum, error in (("SIGTERM", "InterruptedError: entrypoint terminated"),
                              ("SIGALRM", "TimeoutError: entrypoint deadline")):
            with self.subTest(signal=signum):
                run = self.fault_run('''
real_timer, sent = signal.setitimer, []
def setitimer(which, seconds):
    if who() == "P" and seconds == 0 and not sent:
        sent.append(1)
        os.kill(PARENT, signal.%s)
    return real_timer(which, seconds)
signal.setitimer = setitimer
''' % signum)
                self.assertEqual(self.outcome(run), (10, 10, error))
                self.assertEqual(json.loads(run[1])["checks"], CHECKS)

    def test_late_alarm_at_the_root_close_is_not_a_close_error(self):
        run = self.fault_run('''
def close(fd):
    if who() == "P" and name(fd) == "root":
        log("late")
        os.kill(PARENT, signal.SIGALRM)
        time.sleep(0.01)
    real_close(fd)
os.close = close
''')
        self.assertIn("late", self.log.read_text())
        self.assertEqual(self.outcome(run), (0, 0, None))

    def test_signal_anywhere_inside_passed(self):
        """Finding 6: a check is never both passed and unfinished.

        The events are the lines of passed() and its return, for the first
        check; the second one comes right after the check is recorded.
        """
        for signum in ("SIGINT", "SIGTERM", "SIGALRM"):
            for position in (1, 2):
                with self.subTest(signal=signum, position=position):
                    run = self.fault_run('''
events = []
def inside(frame, event, arg):
    if event in ("line", "return"):
        events.append(event)
        if len(events) == %d:
            log("fired")
            os.kill(PARENT, signal.%s)
    return inside
def calls(frame, event, arg):
    if frame.f_code.co_filename == script and frame.f_code.co_name == "passed" and who() == "P":
        return inside
sys.settrace(calls)
''' % (position, signum))
                    self.assertTrue(self.fired())
                    report = json.loads(run[1])
                    unfinished = [report["check_unfinished"]] if report["check_unfinished"] else []
                    self.assertEqual(report["checks"] + unfinished + report["checks_not_run"], CHECKS)
                    self.assertEqual(self.outcome(run)[:2], (10, 10), self.outcome(run))


class ForkTests(FaultRun):
    """Finding 5: a worker never runs its parent's code, and none is left."""

    def test_failed_parent_socket_close_in_a_worker(self):
        """Case D: exactly one report, exit 20, with the error recorded."""
        run = self.fault_run('''
real_socket_close = socket.socket.close
def close(self):
    if who() == "W":
        log("sockclose", self.fileno())
        real_socket_close(self)
        raise OSError(errno.EIO, "injected")
    real_socket_close(self)
socket.socket.close = close
''')
        self.assertEqual(run[1].count(b'"protocol"'), 1, "reports on stdout")
        self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))
        report = json.loads(run[1])
        self.assertEqual(report["checks"], CHECKS)
        self.assertEqual([c["errno"] for c in report["close_errors"]], [5] * 4)
        self.assertEqual(len(self.log.read_text().splitlines()), 4, "each close tried once")

    def test_failed_fork_is_an_ordinary_failure(self):
        """A worker that was never forked has no PID; cleanup must skip it.

        Review round 2's mutant 14 sent it TERM anyway, which turned this exit
        10 into a crash (20).
        """
        for number in (1, 2, 3, 4):
            with self.subTest(fork=number):
                run = self.fault_run('''
real_fork, forks = os.fork, []
def fork():
    forks.append(1)
    if len(forks) == %d:
        raise BlockingIOError(errno.EAGAIN, "Resource temporarily unavailable")
    return real_fork()
os.fork = fork
''' % number)
                report = json.loads(run[1])
                self.assertEqual(self.outcome(run)[:2], (10, 10), self.outcome(run))
                self.assertEqual((report["crashes"], report["uncertain_children"]), ([], []))
                self.assertTrue(report["error"].startswith("BlockingIOError: [Errno 11]"))

    def test_crash_in_the_last_guard_still_ends_the_worker(self):
        """A second guard catches a failure of the one right after the fork."""
        run = self.fault_run(fire={
            "who": "W", "function": "leave_worker", "text": "if os.getpid() != parent_pid:",
            "action": "raise RuntimeError('injected')"})
        self.assertTrue(self.fired())
        self.assertEqual(run[1].count(b'"protocol"'), 1, "reports on stdout")
        self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))

    def after_fork(self, who, action, position):
        """Act just after os.fork returns, at the position-th line event."""
        return self.fault_run('''
real_fork, state = os.fork, {"forked": False, "events": 0}
def after(frame, event, arg):
    if frame.f_code.co_filename != script:
        return None
    if event == "line" and state["forked"] and who() == "%s":
        state["events"] += 1
        if state["events"] == %d:
            sys.settrace(None)
            log("fired")
            %s
    return after
def fork():
    pid = real_fork()
    state["forked"] = True
    return pid
os.fork = fork
sys.settrace(after)
''' % (who, position, action))

    def test_crash_right_after_fork_leaves_no_worker(self):
        for who in "PW":
            for position in range(1, 9):
                with self.subTest(who=who, position=position):
                    run = self.after_fork(who, "raise RuntimeError('injected')", position)
                    self.assertTrue(self.fired())
                    self.assertEqual(run[1].count(b'"protocol"'), 1, "reports on stdout")
                    self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))
                    self.assertEqual(json.loads(run[1])["uncertain_children"], [])

    def test_signal_right_after_fork_leaves_no_worker(self):
        for who in "PW":
            for signum in ("SIGALRM", "SIGTERM", "SIGINT"):
                for position in (1, 3, 5):
                    with self.subTest(who=who, signal=signum, position=position):
                        run = self.after_fork(
                            who, "os.kill(os.getpid(), signal.%s)" % signum, position)
                        self.assertTrue(self.fired())
                        self.assertEqual(run[1].count(b'"protocol"'), 1, "reports on stdout")
                        self.assertNotEqual(self.verdict(run), 0)
                        self.assertEqual(json.loads(run[1])["uncertain_children"], [])


class WriteBoundTests(FaultRun):
    """The write of the report stays bounded and is not lost to old signals."""

    def full_pipe(self):
        read, write = os.pipe()
        self.addCleanup(os.close, read)
        self.addCleanup(os.close, write)
        os.set_blocking(write, False)
        with self.assertRaises(BlockingIOError):
            while True:
                os.write(write, b"x" * 4096)
        os.set_blocking(write, True)
        return write

    def refused(self, code="", seconds=20, **kwargs):
        """Run the early argv refusal, which installs no handler of its own."""
        started = time.monotonic()
        process = subprocess.Popen(
            [sys.executable, "-I", "-B", "-c", "import os, runpy, signal, sys\n" + code +
             "\nsys.argv = [%r, 'x']\nrunpy.run_path(sys.argv[0], run_name='__main__')" % str(SCRIPT)],
            stdin=subprocess.DEVNULL, start_new_session=True, **kwargs)
        try:
            out, _ = process.communicate(timeout=seconds)
        except subprocess.TimeoutExpired:
            process.kill()  # this test's own process
            process.communicate()
            self.fail("the write was not bounded: still running after %d s" % seconds)
        return process.returncode, out, time.monotonic() - started

    def test_write_is_bounded_when_the_caller_blocked_sigalrm(self):
        code = "signal.pthread_sigmask(signal.SIG_BLOCK, {signal.SIGALRM})"
        status, _, _ = self.refused(code, stdout=self.full_pipe(), stderr=subprocess.DEVNULL)
        self.assertEqual(status, 21)

    def test_old_blocked_alarm_does_not_lose_the_report(self):
        code = ("signal.pthread_sigmask(signal.SIG_BLOCK, {signal.SIGALRM})\n"
                "os.kill(os.getpid(), signal.SIGALRM)")
        status, out, _ = self.refused(code, stdout=subprocess.PIPE)
        self.assertEqual(status, 10)
        self.assertEqual(json.loads(out)["close_errors"], [])

    def test_stalled_stderr_is_bounded_too(self):
        pipe = self.full_pipe()
        self.assertEqual(self.refused(stdout=pipe, stderr=pipe)[0], 21)

    def test_term_and_int_during_the_write_after_an_early_refusal(self):
        for signum in ("SIGTERM", "SIGINT"):
            with self.subTest(signal=signum):
                status, out, _ = self.refused(
                    "write = os.write\n"
                    "def signalled(fd, data):\n"
                    "    os.kill(os.getpid(), signal.%s)\n"
                    "    return write(fd, data)\n"
                    "os.write = signalled" % signum, stdout=subprocess.PIPE)
                self.assertEqual((status, json.loads(out)["exit_code"]), (10, 10))


class DrainTests(FaultRun):
    """Messages the parent has not read yet when a worker ends."""

    def child(self):
        import socket
        self.addCleanup(probe.CLOSE_ERRORS.clear)
        fixture = probe.Fixture(-1, "test")
        child = probe.Child.__new__(probe.Child)
        child.fixture, child.buffer, child.pid = fixture, b"", 7
        child.sock, peer = socket.socketpair()
        peer.settimeout(5)
        self.addCleanup(child.sock.close)
        self.addCleanup(peer.close)
        return fixture, child, peer

    def test_malformed_diagnostics_are_worker_crashes(self):
        for message in ({"event": "close-failed", "pid": 7},
                        {"event": "close-failed", "pid": 7, "descriptor": 1, "errno": "x", "error": []},
                        {"event": "close-failed", "pid": 7, "descriptor": "x", "errno": True,
                         "error": "x"},
                        {"event": "worker-failed", "pid": 7},
                        {"event": "worker-failed", "pid": 7, "error": "x", "crash": 1},
                        {"event": "close-failed", "pid": 8, "descriptor": "x", "errno": 5,
                         "error": "x"},
                        [], 5, {"event": []}, {}):
            with self.subTest(message=message):
                fixture, child, peer = self.child()
                peer.sendall(json.dumps(message).encode() + b"\n")
                child.drain()
                self.assertEqual(len(fixture.failures.crashes), 1, fixture.failures.crashes)
                self.assertEqual(probe.CLOSE_ERRORS, [])

    def test_drain_is_complete_only_at_eof_after_whole_lines(self):
        late = json.dumps({"event": "close-failed", "pid": 7, "descriptor": "x", "errno": 5,
                           "error": "late"}).encode() + b"\n"
        fixture, child, peer = self.child()
        peer.sendall(late)
        self.assertFalse(child.drain(), "the worker's end is still open")
        self.assertEqual(len(probe.CLOSE_ERRORS), 1)
        peer.sendall(late[:20])
        peer.close()
        self.assertFalse(child.drain(), "the last line is cut off")
        probe.CLOSE_ERRORS.clear()
        # ECONNRESET: the worker ended without reading a command.
        fixture, child, peer = self.child()
        child.sock.sendall(b"unread")
        peer.sendall(late)
        peer.close()
        self.assertTrue(child.drain())
        self.assertEqual((len(probe.CLOSE_ERRORS), fixture.failures.crashes), (1, []))

    def test_cut_off_message_from_a_reaped_worker_is_a_crash(self):
        run = self.fault_run('''
real_flock = fcntl.flock
def flock(*args):
    if who() == "W":
        frame = sys._getframe()
        while "sock" not in frame.f_locals:
            frame = frame.f_back
        frame.f_locals["sock"].sendall(b'{"event": "close-fai')
        os._exit(11)
    return real_flock(*args)
fcntl.flock = flock
''')
        self.assertEqual(self.outcome(run)[:2], (20, 20), self.outcome(run))

    def test_disconnect_sends_eof_but_keeps_unread_messages(self):
        fixture, child, peer = self.child()
        child.peer = None
        peer.sendall(b"late")
        child.disconnect()
        self.assertEqual(peer.recv(1), b"")
        peer.sendall(b"r")  # the worker can still report
        self.assertEqual(child.sock.recv(10), b"later")

    def test_unreaped_worker_is_drained(self):
        """A worker that outlives the cleanup still has its message reported."""
        run = self.fault_run('''
real_flock = fcntl.flock
def flock(*args):
    if who() == "W":
        frame = sys._getframe()
        while "send_diagnostic" not in frame.f_globals:
            frame = frame.f_back
        while "sock" not in frame.f_locals:
            frame = frame.f_back
        signal.signal(signal.SIGTERM, signal.SIG_IGN)
        os.kill(PARENT, signal.SIGALRM)
        time.sleep(0.5)  # the parent has stopped reading
        frame.f_globals["send_diagnostic"](
            frame.f_locals["sock"], "close-failed", descriptor="late", errno=5, error="late")
        time.sleep(3)
    return real_flock(*args)
fcntl.flock = flock
''', linger=3)
        report = json.loads(run[1])
        self.assertEqual(len(report["uncertain_children"]), 1)
        self.assertEqual([c["error"] for c in report["close_errors"]], ["late"])
        self.assertEqual(self.outcome(run)[:2], (20, 20))


if __name__ == "__main__":
    import unittest
    unittest.main()
