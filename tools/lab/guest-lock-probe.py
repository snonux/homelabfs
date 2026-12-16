#!/usr/bin/env python3
"""Bounded, same-inode advisory lock fixture; no provisioning or publication proof."""
from contextlib import contextmanager
import ctypes
import errno
import fcntl
import json
import os
import platform
import re
import select
import signal
import socket
import sys
import time

PROTOCOL = "hfs-guest-lock-v1"
# Budget bounds (be4, zq3-r14 R14-1). One hfs syscall can wait about 90-120 s
# (docs/Test-automation.md), and T6 runs this probe on the hfs mount m0, so a
# case may last one worst-case syscall plus margin and the whole run as long
# as a guest.py request. The alarms only catch hangs. ENTRY_SECONDS bounds the
# stdin read and validation before the request's own overall budget applies.
# 045: zq3-r36's T6 line took 188 s; the overall maximum is at least 2x that.
OVERALL_SECONDS_MIN, OVERALL_SECONDS_MAX = 5, 400
CASE_SECONDS_MIN, CASE_SECONDS_MAX = 1, 150
ENTRY_SECONDS = OVERALL_SECONDS_MAX - 2
MAX_REQUEST = 8192
MAX_REPORT = 65536
# Bounds only the write of the report, after all lock work and cleanup.
REPORT_SECONDS = 10

# Exit statuses (9r4, zq3-r28 R28-2). 0 and 10 keep their meaning: every check
# passed, or a check or the setup failed as it can be expected to. 20 is a
# crash, a failed close or a report that had to be cut down; 21 means that the
# report could not be written. Both differ from Python's own 1, 2 and 120, the
# workers' 11 to 13, timeout's and the shell's 124 and up, and ssh's 255.
EXIT_PASSED, EXIT_FAILED, EXIT_UNCERTAIN, EXIT_UNREPORTED = 0, 10, 20, 21
# A worker that failed as expected, crashed, or failed as expected after one of
# its closes had failed. The last one survives a lost close-failed message.
WORKER_FAILED, WORKER_CRASHED, WORKER_CLOSE_FAILED = 11, 12, 13

# Every check, in the order it runs; a pass needs exactly this list.
CHECKS = ("posix-conflict-disjoint-getlk", "posix-blocking-wakeup", "posix-close-any-fd",
          "posix-exit-cleanup", "flock-conflict", "flock-blocking-wakeup",
          "flock-dup-and-unrelated-close-retain", "flock-final-description-close",
          "flock-exit-cleanup", "flock-shared-shared-exclusive-conflict")


class Refused(RuntimeError):
    pass


# Failures that a check, the setup or a handled signal can cause (exit 10).
# Any other exception is a bug in this probe, i.e. a crash (exit 20).
EXPECTED = (Refused, OSError, KeyboardInterrupt)

# Failed closes of this process, in order. It is a module global because
# admission, the fixture, the workers and main all close descriptors.
CLOSE_ERRORS = []

# /proc files that are open now; main closes any that a signal left behind.
PROC_FILES = []


def close_once(close, name):
    """Call close once and record its OSError beside, never instead of, others.

    Never retry: Linux frees the descriptor even when close() fails, so its
    number may already belong to something else. On a blocked hfs mount the
    error is a finding and makes the run uncertain. The parent must call
    this with its signals deferred or settled: the handlers raise OSError
    subclasses, so one raised here would pass for a close error and lose the
    deadline.
    """
    try:
        close()
    except OSError as failure:
        CLOSE_ERRORS.append({"descriptor": name, "errno": failure.errno, "error": str(failure)})


def close_fd(fd, name):
    close_once(lambda: os.close(fd), name)


def close_owned(owned, name, close=lambda fd: os.close(fd)):
    """Close each owned item once, with signals deferred; it is removed first."""
    def close_next():
        item = owned.pop()
        close_once(lambda: close(item), name)

    try:
        with child_bookkeeping():
            while owned:
                close_next()
    finally:
        # Deferring the signals can itself raise a pending one before any
        # close. While that exception is handled here, no other signal raises
        # (raise_signal), so none can be mistaken for a close error.
        while owned:
            close_next()


@contextmanager
def proc_text(path, encoding):
    """Open a /proc file, recording a failed close like any other."""
    with child_bookkeeping():
        PROC_FILES.append(open(path, encoding=encoding))
    try:
        yield PROC_FILES[-1]
    finally:
        close_proc_files(path)


def close_proc_files(name):
    close_owned(PROC_FILES, name, lambda each: each.close())


def describe(failure):
    return type(failure).__name__ + ": " + str(failure)


class Failures:
    """Every failure of the run, original first; later ones never replace it."""

    def __init__(self):
        self.errors, self.crashes = [], []

    def record(self, failure):
        """Record failure after the exceptions it interrupted (__context__)."""
        chain = []
        while failure is not None and len(chain) < 8:
            chain.append(failure)
            failure = None if failure.__suppress_context__ else failure.__context__
        for each in reversed(chain):
            text = describe(each)
            if text in self.errors:
                continue
            self.errors.append(text)
            if not isinstance(each, EXPECTED):
                where = each.__traceback__
                while where is not None and where.tb_next is not None:
                    where = where.tb_next
                self.crashes.append("probe crash: " + text + (
                    " (line %d)" % where.tb_lineno if where is not None else ""))


class Flock(ctypes.Structure):
    _fields_ = [("type", ctypes.c_short), ("whence", ctypes.c_short),
                ("start", ctypes.c_long), ("length", ctypes.c_long),
                ("pid", ctypes.c_int)]


def check_abi():
    if (sys.platform != "linux" or platform.machine() != "x86_64"
            or ctypes.sizeof(Flock) != 32
            or [getattr(Flock, n).offset for n in ("type", "whence", "start", "length", "pid")]
            != [0, 2, 8, 16, 24]):
        raise Refused("unsupported Linux x86_64 native struct flock ABI")


def getlk(fd):
    query = Flock(fcntl.F_WRLCK, os.SEEK_SET, 0, 8, 0)
    result = Flock.from_buffer_copy(fcntl.fcntl(fd, fcntl.F_GETLK, bytes(query)))
    return {n: getattr(result, n) for n in ("type", "whence", "start", "length", "pid")}


def lock(fd, family, mode, start=0, length=8, blocking=False):
    operation = {"exclusive": fcntl.LOCK_EX, "shared": fcntl.LOCK_SH,
                 "unlock": fcntl.LOCK_UN}[mode]
    if not blocking and mode != "unlock":
        operation |= fcntl.LOCK_NB
    if family == "posix":
        fcntl.lockf(fd, operation, length, start, os.SEEK_SET)
    else:
        fcntl.flock(fd, operation)


def identity(fd):
    st = os.fstat(fd)
    return {"dev": st.st_dev, "ino": st.st_ino}


def decode_mount(value):
    return re.sub(r"\\([0-7]{3})", lambda m: chr(int(m[1], 8)), value)


def mount_record(path, source, mount_id):
    matches = []
    with proc_text("/proc/self/mountinfo", "utf-8") as stream:
        for line in stream:
            left, right = line.rstrip().split(" - ", 1)
            fields, fs = left.split(), right.split()
            if decode_mount(fields[4]) == path:
                matches.append((fields[0], fs[0], decode_mount(fs[1])))
    if matches != [(str(mount_id), "9p", source)]:
        raise Refused("exact mountpoint, 9p source and mount ID required")
    return {"mountpoint": path, "source": source, "mount_id": mount_id, "fstype": "9p"}


def fd_mount_id(fd):
    with proc_text("/proc/self/fdinfo/" + str(fd), "ascii") as stream:
        for line in stream:
            if line.startswith("mnt_id:"):
                return int(line.split()[1])
    raise Refused("descriptor has no mount ID")


def validate_request(request):
    """Validate with signals deferred.

    os.path.realpath ignores OSError, so it would swallow the exception that
    a SIGALRM or SIGTERM handler raises inside it.
    """
    with child_bookkeeping():
        check_request(request)


def check_request(request):
    if not isinstance(request, dict) or set(request) != {"protocol", "run_id", "mountpoint", "tag", "mount_id", "budgets"}:
        raise Refused("invalid request fields")
    if request["protocol"] != PROTOCOL or not isinstance(request["run_id"], str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_-]{0,47}", request["run_id"]):
        raise Refused("invalid protocol/run ID")
    path, tag = request["mountpoint"], request["tag"]
    if not isinstance(path, str) or not path.startswith("/") or path == "/" or os.path.normpath(path) != path or os.path.realpath(path) != path:
        raise Refused("mountpoint must be canonical and contain no symlink")
    if not isinstance(tag, str) or not re.fullmatch(r"[A-Za-z0-9_.-]{1,128}", tag):
        raise Refused("invalid mount source tag")
    if type(request["mount_id"]) is not int or request["mount_id"] <= 0:
        raise Refused("invalid mount ID")
    budget = request["budgets"]
    if not isinstance(budget, dict) or set(budget) != {"overall_seconds", "case_seconds"}:
        raise Refused("invalid budgets")
    if (any(type(budget[n]) is not int for n in budget)
            or not OVERALL_SECONDS_MIN <= budget["overall_seconds"] <= OVERALL_SECONDS_MAX
            or not CASE_SECONDS_MIN <= budget["case_seconds"] <= CASE_SECONDS_MAX):
        raise Refused("budget outside overall %d..%d / case %d..%d seconds" % (
            OVERALL_SECONDS_MIN, OVERALL_SECONDS_MAX, CASE_SECONDS_MIN, CASE_SECONDS_MAX))


def admit(request, owned):
    """All checks precede creation. Keep this descriptor until fixture completion.

    The root fd is appended to the caller's owned list with the raising
    handlers deferred (child_bookkeeping): an hfs open waits uninterruptibly,
    so an expired alarm would otherwise raise as os.open returns and leak the
    fd until process exit. A refusal closes and removes it again, also with the
    handlers deferred, so the caller never closes it twice. If that close
    fails, it is recorded and the refusal stays the error.
    """
    validate_request(request)
    observed = mount_record(request["mountpoint"], request["tag"], request["mount_id"])
    with child_bookkeeping():
        owned.append(os.open(request["mountpoint"], os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW))
    fd = owned[-1]
    try:
        if fd_mount_id(fd) != request["mount_id"]:
            raise Refused("retained descriptor mount ID differs")
        mount_record(request["mountpoint"], request["tag"], request["mount_id"])
        if identity(fd) != identity_path(request["mountpoint"]):
            raise Refused("mountpoint identity changed")
        return fd, observed
    except BaseException:
        with child_bookkeeping():
            close_fd(owned.pop(), "root")
        raise


def identity_path(path):
    st = os.stat(path, follow_symlinks=False)
    return {"dev": st.st_dev, "ino": st.st_ino}


def send_diagnostic(sock, event, **values):
    """Tell the parent about a failure; it accepts this in place of any reply."""
    sock.sendall(json.dumps({"event": event, "pid": os.getpid(), **values}).encode() + b"\n")


def close_inherited(sock, directory):
    """Close every inherited data/transport fd and report each failed close.

    Fork does not grant contenders inherited open descriptions. The descriptor
    that listed the directory is gone by now; it is skipped without asking the
    tested mount anything, so any EBADF below is a real close error.
    """
    keep = {0, 1, 2, sock.fileno(), directory}
    for entry in os.listdir("/proc/self/fd"):
        if int(entry) not in keep and os.path.lexists("/proc/self/fd/" + entry):
            close_fd(int(entry), "inherited fd " + entry)
    for failed in CLOSE_ERRORS:
        send_diagnostic(sock, "close-failed", **failed)


def worker_commands(sock):
    """Yield the parent's commands until it closes the socket or sends exit."""
    buffer = b""
    while True:
        while b"\n" not in buffer:
            chunk = sock.recv(2048)
            if not chunk:
                return
            buffer += chunk
            if len(buffer) > 2048:
                raise Refused("oversized child command")
        line, buffer = buffer.split(b"\n", 1)
        command = json.loads(line)
        if command["op"] == "exit":
            return
        yield command


def worker(sock, directory, filename, family):
    close_inherited(sock, directory)
    signal.signal(signal.SIGTERM, signal.SIG_DFL)
    signal.signal(signal.SIGALRM, signal.SIG_DFL)
    # The file is opened independently, through the retained dirfd.
    fd = os.open(filename, os.O_RDWR | os.O_NOFOLLOW, dir_fd=directory)
    duplicate = None
    evidence = {"pid": os.getpid(), **identity(fd), "independent_open": True}

    def send(event, **values):
        sock.sendall(json.dumps({"event": event, **evidence, **values}).encode() + b"\n")

    def close(number, name):
        """A check's own close: report its failure as a close, then fail the check."""
        before = len(CLOSE_ERRORS)
        close_fd(number, name)
        for failed in CLOSE_ERRORS[before:]:
            send_diagnostic(sock, "close-failed", **failed)
            raise OSError(failed["errno"], failed["error"])

    send("ready")
    for command in worker_commands(sock):
        op = command["op"]
        try:
            if op == "lock":
                if command.get("blocking"):
                    send("entering-wait")
                lock(fd, family, **{k: v for k, v in command.items() if k != "op"})
                send("acquired" if command["mode"] != "unlock" else "unlocked")
            elif op == "getlk":
                send("getlk", result=getlk(fd))
            elif op == "dup":
                duplicate = os.dup(fd)
                send("duplicated")
            elif op == "close-original":
                close(fd, "original")
                fd = duplicate
                duplicate = None
                send("closed-original")
            elif op == "close-final":
                close(fd, "final")
                fd = None
                send("closed-final")
            elif op == "reopen":
                fd = os.open(filename, os.O_RDWR | os.O_NOFOLLOW, dir_fd=directory)
                if identity(fd) != {k: evidence[k] for k in ("dev", "ino")}:
                    raise Refused("reopened inode changed")
                send("reopened")
            elif op == "close-other":
                other = os.open(filename, os.O_RDWR | os.O_NOFOLLOW, dir_fd=directory)
                close(other, "other")
                send("closed-other")
            else:
                raise Refused("unknown child command")
        except OSError as error:
            send("errno", errno=error.errno)


def run_worker(parent, sock, directory, filename, family, mask):
    """Run worker in the forked child and return its exit status.

    The fork left the parent's signals blocked and its handlers installed. No
    raising parent handler or inherited blocked TERM may survive into a child
    whose cleanup we supervise. The status alone shows a crash or a failed
    close; the message adds the reason and never waits for room. TERM is
    deferred over both, so it can end the worker only before the failure is
    caught, or while the worker works.
    """
    try:
        CLOSE_ERRORS.clear()  # the parent reports its own
        close_once(parent.close, "parent socket")
        for signum in CHILD_SIGNALS:
            signal.signal(signum, signal.SIG_DFL)
        signal.pthread_sigmask(signal.SIG_SETMASK, mask)
        signal.pthread_sigmask(signal.SIG_UNBLOCK, {signal.SIGTERM})
        worker(sock, directory, filename, family)
        return 0
    except BaseException as failure:
        signal.pthread_sigmask(signal.SIG_BLOCK, {signal.SIGTERM})
        status = WORKER_CRASHED
        if isinstance(failure, EXPECTED):
            status = WORKER_CLOSE_FAILED if CLOSE_ERRORS else WORKER_FAILED
        try:
            sock.setblocking(False)
            send_diagnostic(sock, "worker-failed", error=describe(failure)[:1000],
                            crash=status == WORKER_CRASHED)
        except OSError:
            pass
        return status


def leave_worker(parent_pid, status):
    """End a forked child here; in the parent, do nothing."""
    if os.getpid() != parent_pid:
        os._exit(status)


def worker_end(status, stopped):
    """Classify a worker's raw wait status; stopped means we sent it TERM.

    check-lock-report.py has its own copy, which the tests compare with this
    one for every status.
    """
    if type(status) is not int:
        return "crash"
    if stopped and status == 15:
        return "stopped"
    return {0: "clean", WORKER_FAILED << 8: "failed",
            WORKER_CLOSE_FAILED << 8: "close-failed"}.get(status, "crash")


def waiter_record(raw, pid, expected_identity, family):
    """Select only our child's waiter; record Linux 9p's POSIX flock conversion.

    /proc/locks prints the superblock s_dev, while fstat reports st_dev. On 9p
    the two are equal. btrfs subvolumes report an anonymous st_dev, so the exact
    match below deliberately refuses there instead of accepting an unproven
    waiter. Local self-tests must therefore run on a filesystem such as tmpfs.
    """
    for line in raw.splitlines():
        fields = line.split()
        if "->" not in fields:
            continue
        index = fields.index("->")
        if len(fields) < index + 8 or fields[index + 4] != str(pid):
            continue
        allowed_types = {"POSIX"} if family == "posix" else {"FLOCK", "POSIX"}
        if (fields[index + 1] not in allowed_types or fields[index + 2:index + 4] != ["ADVISORY", "WRITE"]
                or fields[index + 6:index + 8] != ["0", "7" if family == "posix" else "EOF"]):
            raise Refused("unexpected kernel waiter type/range/PID")
        inode = fields[index + 5].split(":")
        if (len(inode) != 3 or int(inode[2]) != expected_identity["ino"]
                or os.makedev(int(inode[0], 16), int(inode[1], 16)) != expected_identity["dev"]):
            raise Refused("kernel waiter inode differs")
        return line
    return None


CHILD_SIGNALS = {signal.SIGALRM, signal.SIGTERM, signal.SIGINT}


@contextmanager
def child_bookkeeping():
    """Defer raising handlers until kernel child or fd state is durably tracked here.

    Also used around every os.open of the tested mount and the store of its
    fd: a pending alarm then raises only once the cleanup path owns the fd.

    A signal that arrived just before the block is already flagged, so its
    handler raises from pthread_sigmask after the block took effect; unblock
    and re-raise rather than leave the signals blocked. This mask is never
    nested, so the signals were unblocked before the call.
    """
    try:
        previous = signal.pthread_sigmask(signal.SIG_BLOCK, CHILD_SIGNALS)
    except BaseException:
        signal.pthread_sigmask(signal.SIG_UNBLOCK, CHILD_SIGNALS)
        raise
    try:
        yield previous
    finally:
        signal.pthread_sigmask(signal.SIG_SETMASK, previous)


class Child:
    def __init__(self, fixture, filename, family):
        self.fixture = fixture
        self.buffer = b""
        self.sock = self.peer = self.pid = self.status = None
        self.reaped = self.stopped = False
        # True while a TERM could hide this worker's result: before ready (it
        # closes what it inherited) and while a command has no reply. Since
        # review round 2 (Paul's decision), entering-wait counts as the reply:
        # a worker waiting for its lock makes no close and has answered.
        self.unanswered = True
        parent_pid, status = os.getpid(), WORKER_CRASHED
        try:
            with child_bookkeeping() as previous_mask:
                self.sock, self.peer = socket.socketpair()
                # Registered first, so nothing after the fork can lose the PID.
                fixture.children.append(self)
                try:
                    self.pid = os.fork()
                    if self.pid == 0:
                        status = run_worker(self.sock, self.peer, fixture.directory,
                                            filename, family, previous_mask)
                finally:
                    leave_worker(parent_pid, status)
                self.close_peer()
            self.receive("ready")
        except BaseException:
            # Again, in case the call above failed: a worker must never get
            # into its parent's cleanup or report.
            leave_worker(parent_pid, WORKER_CRASHED)
            self.disconnect()
            raise

    def close_peer(self):
        """Close the worker's end of the sockets here, once."""
        if self.peer is not None:
            peer, self.peer = self.peer, None
            close_once(peer.close, "worker socket")

    def disconnect(self):
        """Give the worker EOF but keep what it still sends until it is reaped.

        Closing the socket here, as before 9r4's review, could drop a
        close-failed message. Cleanup calls release for what this misses.
        """
        with child_bookkeeping():
            self.release()
            if self.sock is not None:
                try:
                    self.sock.shutdown(socket.SHUT_WR)
                except OSError:
                    pass  # no peer is left; the drain still reads its messages

    def release(self):
        """Close what no worker needs: the peer, and all if none was forked."""
        self.close_peer()
        if self.pid is None and self.sock is not None:
            sock, self.sock = self.sock, None
            close_once(sock.close, "parent socket")

    def send(self, op, **values):
        self.unanswered = True
        self.sock.sendall(json.dumps({"op": op, **values}).encode() + b"\n")

    def receive(self, expected):
        """Return the next reply, recording any diagnostics before it.

        Signals are deferred while bytes leave the socket or the buffer and
        until they are recorded, so none can lose a message.
        """
        event = None
        while event is None:
            with child_bookkeeping():
                event = self.next_reply(expected)
            if event is None:
                self.fill()
        return event

    def fill(self):
        remaining = min(self.fixture.case_deadline, self.fixture.deadline) - time.monotonic()
        if remaining <= 0 or not select.select([self.sock], [], [], max(0, remaining))[0]:
            raise TimeoutError("child protocol deadline")
        with child_bookkeeping():
            data = self.sock.recv(4096)
            self.buffer += data
        if not data:
            raise Refused("incomplete child protocol")
        if len(self.buffer) > 4096:
            raise Refused("oversized child response")

    def next_reply(self, expected):
        """Take buffered lines up to and including a reply, if there is one."""
        event = None
        while event is None and b"\n" in self.buffer:
            line, self.buffer = self.buffer.split(b"\n", 1)
            event = json.loads(line)
            if self.diagnostic(event):
                event = None
        if event is None:
            return None
        if event.get("pid") != self.pid or {k: event.get(k) for k in ("dev", "ino")} != self.fixture.file_identity or event.get("independent_open") is not True:
            raise Refused("child PID/inode/open evidence differs")
        self.fixture.events.append(event)
        self.unanswered = False
        if event.get("event") != expected:
            raise Refused("expected " + expected + ", received " + str(event))
        return event

    def diagnostic(self, event):
        """Record a worker's close-failed or worker-failed; True if it was one.

        A malformed one is a worker crash, because what it meant to say is lost.
        """
        if not isinstance(event, dict) or event.get("event") not in ("close-failed", "worker-failed"):
            return False
        wanted = ({"descriptor": (str,), "errno": (int, type(None)), "error": (str,)}
                  if event["event"] == "close-failed" else {"error": (str,), "crash": (bool,)})
        if (event.get("pid") != self.pid or set(event) != {"event", "pid", *wanted}
                or any(type(event[name]) not in types for name, types in wanted.items())):
            self.protocol_crash(event)
            return True
        self.fixture.events.append(event)
        if event["event"] == "close-failed":
            CLOSE_ERRORS.append({"descriptor": "worker %d %s" % (self.pid, event["descriptor"]),
                                 "errno": event["errno"], "error": event["error"]})
        elif event["crash"]:
            self.fixture.failures.crashes.append("worker %d crash: %s" % (self.pid, event["error"]))
        return True

    def protocol_crash(self, message):
        self.fixture.failures.crashes.append(
            "worker %s crash: bad message %s" % (self.pid, repr(message)[:200]))

    def drain(self):
        """Keep the diagnostics the parent has not read; True if that was all.

        This never waits. A reaped worker's end of the socket is closed, so all
        it sent comes before EOF. ECONNRESET only says that the worker left
        commands unread. Later replies are ignored: they leave unanswered set.
        """
        complete = False
        try:
            while len(self.buffer) <= MAX_REPORT and not complete:
                try:
                    data = self.sock.recv(4096, socket.MSG_DONTWAIT)
                except ConnectionResetError:
                    continue
                self.buffer += data
                complete = not data
        except OSError:
            pass  # nothing more to read yet
        *lines, self.buffer = self.buffer.split(b"\n")
        for line in lines:
            self.drain_line(line)
        return complete and not self.buffer

    def drain_line(self, line):
        """Record one late line; a malformed one must not stop the cleanup."""
        try:
            event = json.loads(line)
        except (ValueError, RecursionError):
            event = None
        if not self.diagnostic(event) and not (
                isinstance(event, dict) and event.get("pid") == self.pid
                and isinstance(event.get("event"), str)):
            self.protocol_crash(line)

    def command(self, op, expected, **values):
        self.send(op, **values)
        return self.receive(expected)

    def reap(self, deadline):
        while not self.reaped:
            with child_bookkeeping():
                pid, status = os.waitpid(self.pid, os.WNOHANG)
                if pid:
                    self.status, self.reaped = status, True
                    self.fixture.cleanup.append({"pid": pid, "status": status, "reaped": True})
                    if not self.drain():
                        self.protocol_crash("messages cut off")
                    close_once(self.sock.close, "parent socket")
                    return status == 0
            if time.monotonic() >= deadline:
                return False
            select.select([], [], [], 0.01)
        return True

    def exit(self):
        self.send("exit")
        if not self.reap(min(self.fixture.case_deadline, self.fixture.deadline)):
            raise Refused("child did not exit cleanly")


class Fixture:
    def __init__(self, root_fd, run_id, overall=30, case=3, scope="local-selftest", failures=None):
        self.root_fd, self.run_id, self.scope = root_fd, run_id, scope
        self.failures = failures or Failures()
        # The last check that started. A single assignment starts a check and
        # a single append passes it, so a signal cannot leave both half done;
        # progress derives whether this one is unfinished.
        self.unfinished = None
        self.files, self.filename = [], None  # open lock files
        self.cleanup_deadline = None
        self.cleaned = False
        self.deadline = time.monotonic() + overall - 2
        self.case_seconds = case
        self.case_deadline = self.deadline
        self.children, self.events, self.checks, self.cleanup = [], [], [], []
        self.directory = None
        self.created_leaf = False
        self.leaf = "hfs-lock-" + run_id
        self.file_identity = None

    def begin(self, name):
        self.case_deadline = min(self.deadline, time.monotonic() + self.case_seconds)
        if time.monotonic() >= self.case_deadline:
            raise TimeoutError("overall fixture deadline")
        self.events.append({"case": name})

    def passed(self, check):
        """Record a pass, once every condition of check has held."""
        self.checks.append(check)

    def conflict(self, child):
        event = child.command("lock", "errno", mode="exclusive")
        if event["errno"] not in (errno.EACCES, errno.EAGAIN):
            raise Refused("unexpected conflict errno")

    def wait_then_release(self, child, family, release):
        child.send("lock", mode="exclusive", blocking=True)
        child.receive("entering-wait")
        # The handshake announces intent; /proc/locks proves the syscall really
        # entered a kernel wait. A scheduling delay alone can never pass.
        while True:
            with proc_text("/proc/locks", "ascii") as stream:
                raw = stream.read(1 << 20)
            if len(raw) == 1 << 20:
                raise Refused("kernel lock evidence exceeds bound")
            waiting = waiter_record(raw, child.pid, self.file_identity, family)
            if waiting is not None:
                self.events.append({"kernel_wait": waiting})
                break
            if time.monotonic() >= self.case_deadline:
                raise TimeoutError("no kernel entered-wait evidence")
            if select.select([child.sock], [], [], 0.01)[0]:
                child.receive("must-remain-blocked")
        if select.select([child.sock], [], [], 0)[0]:
            raise Refused("wait completed before release")
        release()
        child.receive("acquired")
        child.command("lock", "unlocked", mode="unlock")

    @contextmanager
    def lock_file(self, filename):
        """Create the case's lock file; yield its fd and always close it.

        The fd is registered with raising handlers deferred (child_bookkeeping),
        so an alarm pending since the open still reaches the finally (R10-1).
        Cleanup closes it if a signal comes before the finally can.
        """
        self.filename = filename
        try:
            with child_bookkeeping():
                self.files.append(os.open(filename, os.O_RDWR | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW,
                                          0o600, dir_fd=self.directory))
            yield self.files[0]
        finally:
            close_owned(self.files, filename)

    def family(self, family):
        self.begin(family + "-setup")
        filename = family + ".lock"
        with self.lock_file(filename) as fd:
            self.file_identity = identity(fd)
            contender = Child(self, filename, family)
            holder = Child(self, filename, family)
            self.nonblocking_and_blocking(fd, family, contender)
            self.lifetime(family, holder, contender)
            if family == "flock":
                self.flock_shared(fd, contender)
            contender.exit()

    def nonblocking_and_blocking(self, fd, family, contender):
        """Conflict (plus POSIX disjoint range and GETLK), then a blocking wakeup."""
        self.begin(family + "-nonblocking")
        self.unfinished = conflict = family + "-conflict" + ("-disjoint-getlk" if family == "posix" else "")
        lock(fd, family, "exclusive")
        self.conflict(contender)
        if family == "posix":
            contender.command("lock", "acquired", mode="exclusive", start=16, length=8)
            contender.command("lock", "unlocked", mode="unlock", start=16, length=8)
            result = contender.command("getlk", "getlk")["result"]
            if result != {"type": fcntl.F_WRLCK, "whence": os.SEEK_SET, "start": 0, "length": 8, "pid": os.getpid()}:
                raise Refused("GETLK failed conflicting type/range/PID oracle")
        self.passed(conflict)
        self.begin(family + "-blocking")
        self.unfinished = family + "-blocking-wakeup"
        self.wait_then_release(contender, family, lambda: lock(fd, family, "unlock"))
        self.passed(family + "-blocking-wakeup")

    def lifetime(self, family, holder, contender):
        """Lock lifetime across close/dup/reopen, then holder exit cleanup."""
        self.begin(family + "-lifetime")
        self.unfinished = "posix-close-any-fd" if family == "posix" else "flock-dup-and-unrelated-close-retain"
        holder.command("lock", "acquired", mode="exclusive")
        if family == "posix":
            holder.command("close-other", "closed-other")
            contender.command("lock", "acquired", mode="exclusive")
            contender.command("lock", "unlocked", mode="unlock")
            self.passed("posix-close-any-fd")
            self.unfinished = "posix-exit-cleanup"
            holder.command("lock", "acquired", mode="exclusive")
        else:
            holder.command("dup", "duplicated")
            holder.command("close-original", "closed-original")
            self.conflict(contender)
            holder.command("close-other", "closed-other")
            self.conflict(contender)
            self.passed("flock-dup-and-unrelated-close-retain")
            self.unfinished = "flock-final-description-close"
            holder.command("close-final", "closed-final")
            contender.command("lock", "acquired", mode="exclusive")
            contender.command("lock", "unlocked", mode="unlock")
            self.passed("flock-final-description-close")
            self.unfinished = "flock-exit-cleanup"
            holder.command("reopen", "reopened")
            holder.command("lock", "acquired", mode="exclusive")
        holder.exit()
        contender.command("lock", "acquired", mode="exclusive")
        contender.command("lock", "unlocked", mode="unlock")
        self.passed(family + "-exit-cleanup")

    def flock_shared(self, fd, contender):
        self.begin("flock-shared")
        self.unfinished = "flock-shared-shared-exclusive-conflict"
        lock(fd, "flock", "shared")
        contender.command("lock", "acquired", mode="shared")
        self.conflict(contender)
        contender.command("lock", "unlocked", mode="unlock")
        lock(fd, "flock", "unlock")
        self.passed("flock-shared-shared-exclusive-conflict")

    def _cleanup(self):
        """TERM and reap every live child, then close the leaf; record failures.

        main calls this again if something ended the first call early. The
        second call does only what is left, under the first call's deadline.
        """
        # The production work alarm has a two-second cleanup reservation.
        # Never let that same handler interrupt cleanup and discard PID inventory.
        if self.scope == "same-guest-same-9p-mount":
            settle_signals()
        if self.cleanup_deadline is None:
            self.cleanup_deadline = time.monotonic() + 1.5
        live = [child for child in self.children if child.pid is not None and not child.reaped]
        for child in live:
            if not child.stopped:
                self._stop(child)
        for child in live:
            try:
                if not child.reap(self.cleanup_deadline) and not child.reaped:
                    child.drain()
            except OSError as failure:
                self.failures.errors.append("reap cleanup failed: " + str(failure))
        for child in self.children:
            child.release()
        close_owned(self.files, self.filename)
        if self.directory is not None:
            directory, self.directory = self.directory, None
            close_fd(directory, "directory")
        self.cleaned = True

    def _stop(self, child):
        try:
            os.kill(child.pid, signal.SIGTERM)
            child.stopped = True
            self.cleanup.append({"pid": child.pid, "term_sent": True})
        except ProcessLookupError:
            pass
        except OSError as failure:
            self.failures.errors.append("TERM cleanup failed: " + str(failure))

    def run(self):
        check_abi()
        try:
            os.mkdir(self.leaf, 0o700, dir_fd=self.root_fd)
            self.created_leaf = True
            # Stored with raising handlers deferred so the finally always closes it.
            with child_bookkeeping():
                self.directory = os.open(self.leaf, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW,
                                         dir_fd=self.root_fd)
            self.family("posix")
            self.family("flock")
        except BaseException as failure:
            self.failures.record(failure)
        finally:
            self._cleanup()
        return build_report(self.scope, self.failures, self)

    def uncertain_children(self):
        return [child.pid for child in self.children if child.pid is not None and not child.reaped]

    def ended(self, how):
        """The reaped workers whose wait status means how (worker_end)."""
        return [child for child in self.children
                if child.reaped and worker_end(child.status, child.stopped) == how]

    def unanswered_workers(self):
        """Workers that our TERM ended before ready or inside a command.

        A worker that was waiting for its lock (its last reply entering-wait)
        is not one of them: it has answered and makes no close.
        """
        return [child.pid for child in self.ended("stopped") if child.unanswered]

    def worker_crashes(self):
        """Workers that ended in a way neither they nor our TERM explain."""
        return ["worker %d crash: wait status %d" % (child.pid, child.status)
                for child in self.ended("crash")]


def all_close_errors(fixture):
    """Every failed close, with those only a worker's exit status still shows."""
    known = [failed["descriptor"] for failed in CLOSE_ERRORS]
    return CLOSE_ERRORS + [
        {"descriptor": "worker %d" % child.pid, "errno": None, "error": "failed close, message lost"}
        for child in (fixture.ended("close-failed") if fixture else [])
        if not any(name.startswith("worker %d " % child.pid) for name in known)]


def progress(fixture):
    """Every check is passed, unfinished (at most one) or not run."""
    checks = list(fixture.checks) if fixture else []
    started = fixture.unfinished if fixture else None
    unfinished = started if started not in checks else None
    return {"checks": checks, "check_unfinished": unfinished,
            "checks_not_run": [c for c in CHECKS if c not in checks and c != unfinished],
            "uncertain_children": fixture.uncertain_children() if fixture else [],
            "unanswered_workers": fixture.unanswered_workers() if fixture else [],
            "preserved_leaf": fixture.leaf if fixture and fixture.created_leaf else None}


def build_report(scope, failures, fixture=None, observed=None):
    """Build the report from whatever the run got to, even without a fixture."""
    errors, crashes = list(failures.errors), list(failures.crashes)
    state, closes = progress(fixture), all_close_errors(fixture)
    cleanup = fixture.cleanup if fixture else []
    if SIGNALS["first"] and SIGNALS["first"] not in errors:
        # Something swallowed its exception, or it came as the signals settled.
        errors.append(SIGNALS["first"])
    if not errors and (state["uncertain_children"] or any(
            item.get("status", 0) != 0 or item.get("term_sent") for item in cleanup)):
        errors.append("child cleanup/nonzero exit failure")
    crashes += fixture.worker_crashes() if fixture else []
    if not (errors or crashes or closes) and state["checks"] != list(CHECKS):
        crashes.append("probe crash: no error, but not every check passed")
    if not errors:
        errors += crashes[:1] or ["close failed: %(descriptor)s: %(error)s" % c for c in closes[:1]]
    if crashes or closes:
        outcome, code = "uncertain", EXIT_UNCERTAIN
    else:
        outcome, code = ("failed", EXIT_FAILED) if errors else ("passed", EXIT_PASSED)
    return {"protocol": PROTOCOL, "scope": scope, "passed": code == EXIT_PASSED,
            "outcome": outcome, "exit_code": code,
            "error": errors[0] if errors else None, "errors": errors, "crashes": crashes,
            "close_errors": closes, **state,
            "events": fixture.events if fixture else [], "child_cleanup": cleanup,
            "transport_observed": observed,
            "limits": {"files": 2, "payload_bytes": 0, "concurrent_children": 2,
                       "total_children": 4, "owned_fds": 12, "report_bytes": MAX_REPORT},
            "publication_identity_verified": False,
            "security_admission_verified": False,
            "parent_guard_oracle_required": True}


def encode_report(scope, failures, fixture, observed):
    """Return the report's bytes and the exit status they state.

    There is no final newline: the closing brace is the last byte, so a report
    cut off anywhere is not valid JSON. If the full report cannot be built or
    is over the bound, a reduced one keeps the results and the first failures
    and is uncertain, because evidence is missing.
    """
    try:
        report = build_report(scope, failures, fixture, observed)
        encoded = json.dumps(report, sort_keys=True).encode()
        if len(encoded) <= MAX_REPORT:
            return encoded, report["exit_code"]
        problem = "report exceeded bound; resources uncertain"
        errors, crashes = report["errors"], report["crashes"]
    except Exception as failure:
        problem = "probe crash while building the report: " + describe(failure)
        errors, crashes = failures.errors, failures.crashes + [problem]
    closes = all_close_errors(fixture)
    reduced = {"protocol": PROTOCOL, "scope": scope, "passed": False, "outcome": "uncertain",
               "exit_code": EXIT_UNCERTAIN, "report_problem": problem[:500],
               "error": (errors or [problem])[0][:500],
               "errors": [e[:500] for e in errors[:4]], "crashes": [c[:500] for c in crashes[-4:]],
               "close_errors": closes[:16], "close_error_count": len(closes),
               **progress(fixture)}
    return json.dumps(reduced, sort_keys=True).encode(), EXIT_UNCERTAIN


def write_report(encoded, code):
    """Write the whole report and return code, or complain and return 21.

    os.write bypasses Python's buffer, so no failed flush can come later. The
    alarm bounds a reader that stopped. A close or delayed write-back error on
    the far side of stdout cannot be seen here. The caller may have left
    SIGALRM blocked, so it is unblocked for this write only. settle_signals
    ignored it first, which discards an old pending one, so that cannot end
    the write at once. No close is left for it to look like an error of.
    """
    try:
        signal.signal(signal.SIGALRM, raising(TimeoutError, "report write deadline"))
        signal.setitimer(signal.ITIMER_REAL, REPORT_SECONDS)
        signal.pthread_sigmask(signal.SIG_UNBLOCK, {signal.SIGALRM})
        rest = memoryview(encoded)
        while rest:
            rest = rest[os.write(1, rest):]
        signal.setitimer(signal.ITIMER_REAL, 0)
        return code
    except BaseException as failure:
        try:
            signal.setitimer(signal.ITIMER_REAL, 1)  # stderr can be stuck too
            os.write(2, ("report not written: " + describe(failure)[:200] + "\n").encode())
            signal.setitimer(signal.ITIMER_REAL, 0)
        except BaseException:
            pass  # nothing is left to report to; the exit status remains
        return EXIT_UNREPORTED


def raising(kind, message):
    def handler(*_):
        raise kind(message)
    return handler


# first: the first handled signal, as its error text. No run with one passes,
# even if library code swallowed the exception. raised: the last exception a
# handler raised. settled: set once cleanup starts, when none raises any more.
SIGNALS = {"first": None, "raised": None, "settled": False}


def raise_signal(kind, message):
    """Make a handler that raises, but never over an earlier signal's exception.

    While that exception is being handled, the run is already ending, and a
    second one could lose its record or the report. If something swallowed it,
    the run is still working, so a later signal raises again. Otherwise the
    overall alarm would be lost.
    """
    def handler(*_):
        failure = kind(message)
        SIGNALS["first"] = SIGNALS["first"] or describe(failure)
        if not SIGNALS["settled"] and not being_handled(SIGNALS["raised"]):
            SIGNALS["raised"] = failure
            raise failure
    return handler


def being_handled(failure):
    """Is failure, or one raised while handling it, handled by any frame?"""
    current = sys.exc_info()[1]
    while current is not None and current is not failure:
        current = current.__context__
    return current is not None


def settle_signals():
    """Stop the alarm and ignore the signals; the rest of the run is bounded.

    One that arrived just before this is still noted in SIGNALS["first"], but
    it is too late to raise. Only the signals this probe already handles are
    touched. SIGKILL cannot be handled, and SIGHUP and the others keep their
    defaults: they end the probe without a report. Python already ignores
    SIGPIPE, so a broken pipe is EPIPE.
    """
    SIGNALS["settled"] = True
    signal.setitimer(signal.ITIMER_REAL, 0)
    for signum in CHILD_SIGNALS:
        signal.signal(signum, signal.SIG_IGN)


def read_request():
    raw = sys.stdin.buffer.read(MAX_REQUEST + 1)
    if len(raw) > MAX_REQUEST:
        raise Refused("oversized request")
    try:
        request = json.loads(raw)
        check_abi()
        validate_request(request)
    except (ValueError, RecursionError) as error:
        # Bad input (malformed, too deep, an unusable path) is not a crash.
        raise Refused("invalid request: " + describe(error)) from error
    return request


def execute(run, owned, failures):
    """Admit the request and run the fixture, leaving all results in run."""
    started = time.monotonic()
    if len(sys.argv) != 1:
        raise Refused("no CLI options; one bounded JSON request on stdin")
    signal.signal(signal.SIGALRM, raise_signal(TimeoutError, "entrypoint deadline"))
    signal.signal(signal.SIGTERM, raise_signal(InterruptedError, "entrypoint terminated"))
    if signal.getsignal(signal.SIGINT) is signal.default_int_handler:
        # Still KeyboardInterrupt, but remembered; an ignored SIGINT stays ignored.
        signal.signal(signal.SIGINT, raise_signal(KeyboardInterrupt, "entrypoint interrupted"))
    signal.setitimer(signal.ITIMER_REAL, ENTRY_SECONDS)
    request = read_request()
    budget = request["budgets"]
    work_deadline = started + budget["overall_seconds"] - 2
    remaining = work_deadline - time.monotonic()
    if remaining <= 0:
        raise TimeoutError("request exhausted approved overall budget")
    signal.setitimer(signal.ITIMER_REAL, remaining)
    fd, run["observed"] = admit(request, owned)
    remaining = work_deadline - time.monotonic()
    if remaining <= 0:
        raise TimeoutError("admission exhausted approved overall budget")
    run["fixture"] = Fixture(fd, request["run_id"], remaining + 2, budget["case_seconds"],
                             run["scope"], failures)
    run["fixture"].run()


def finish(run, owned):
    """Finish an interrupted cleanup, then close what is still open."""
    if run["fixture"] is not None and not run["fixture"].cleaned:
        run["fixture"]._cleanup()
    close_proc_files("/proc file")
    while owned:
        close_fd(owned.pop(), "root")


def main():
    """Run once, close the root, then always try to write one report.

    The report comes after the last close so that it can include that close's
    error (R28-2). A close that never returns therefore still prevents it.
    """
    run = {"scope": "same-guest-same-9p-mount", "fixture": None, "observed": None}
    owned = []  # The retained root fd; admit appends it with handlers deferred.
    failures = Failures()
    try:
        try:
            execute(run, owned, failures)
        finally:
            settle_signals()
    except BaseException as failure:
        # Again, because a signal can raise before the first call takes effect.
        # It carries the failure it interrupted as __context__.
        settle_signals()
        failures.record(failure)
    try:
        finish(run, owned)
    except Exception as failure:
        failures.record(failure)
    encoded, code = encode_report(run["scope"], failures, run["fixture"], run["observed"])
    return write_report(encoded, code)


if __name__ == "__main__":
    sys.exit(main())
