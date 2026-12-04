#!/usr/bin/env python3
"""Classify one saved guest-lock-probe.py run (9r4, zq3-r28 R28-2); read-only.

Usage: check-lock-report.py REPORT STATUS

REPORT is the probe's stdout and STATUS holds the probe's own exit status, as
saved by the lines in docs/lab/Guest-lock-probe.md. It prints one JSON line.
Only exit 0 (pass) and exit 10 (an exact exit-10 failure) are results. Exit 20
(crash, failed close, or an unreaped or unanswered worker), 21 (missing or
invalid report or status) and any other status all mean uncertain. It is
advice to the operator and blocks no later command (lq4).

The names and rules below repeat the probe's on purpose: the checker must not
accept whatever a changed probe happens to write, so it imports nothing from
it. The tests compare the two, and use real reports.

For exit 0 and 10 the events must follow STREAM, the probe's own order (9r4
review round 2). A pass is all of it. A failure is a cut of it, plus at most
one final reply that does not fit, and its first error must be one that the
probe's code at that cut can raise.

The limit: these rules catch a buggy, stale or damaged probe report, not a
deliberate forgery. A forger can always write a signal as the first error,
since a real signal can arrive before any send, and the checker cannot tell.
"""
import json
import os
import re
import stat
import sys

MAX_REPORT = 65536
CHECKS = ["posix-conflict-disjoint-getlk", "posix-blocking-wakeup", "posix-close-any-fd",
          "posix-exit-cleanup", "flock-conflict", "flock-blocking-wakeup",
          "flock-dup-and-unrelated-close-retain", "flock-final-description-close",
          "flock-exit-cleanup", "flock-shared-shared-exclusive-conflict"]
# The two families, in order: (family, contender role, holder role).
FAMILIES = (("posix", 0, 1), ("flock", 2, 3))
CONFLICT_ERRNOS = (11, 13)  # EAGAIN or EACCES, as Fixture.conflict accepts
F_WRLCK = 1  # Linux x86_64, as the probe's check_abi requires


def build_stream():
    """Every step of a passing run, in the order guest-lock-probe.py makes them.

    Each step is (kind, name, role, ops). kind is case, reply, wait, start,
    pass or end. role numbers the workers: contender then holder of posix,
    then of flock. ops are the error classes (ERRORS) of the code that runs
    just before the step: Fixture.run, family, nonblocking_and_blocking,
    wait_then_release, lifetime, flock_shared and Child.exit.
    """
    steps = []

    def add(kind, name=None, role=None, ops=""):
        steps.append((kind, name, role, ops))
    for family, c, h in FAMILIES:
        posix = family == "posix"
        conflict, blocking, first, second, cleanup = (CHECKS[:4] + [None] if posix else CHECKS[4:9])[:5]
        add("case", family + "-setup", ops="AD" if posix else "XD")
        add("reply", "ready", c, "FKP")
        add("reply", "ready", h, "KP")
        add("case", family + "-nonblocking", ops="D")
        add("start", conflict)
        add("reply", "errno", c, "LP")
        if posix:
            for name in ("acquired", "unlocked", "getlk"):
                add("reply", name, c, "P")
        add("pass", conflict)
        add("case", family + "-blocking", ops="D")
        add("start", blocking)
        add("reply", "entering-wait", c, "P")
        add("wait", None, c, "W")
        add("reply", "acquired", c, "RLP")
        add("reply", "unlocked", c, "P")
        add("pass", blocking)
        add("case", family + "-lifetime", ops="D")
        add("start", first)
        add("reply", "acquired", h, "P")
        if posix:
            for role, name in ((h, "closed-other"), (c, "acquired"), (c, "unlocked")):
                add("reply", name, role, "P")
            add("pass", first)
            add("start", second)
            add("reply", "acquired", h, "P")
            cleanup = second
        else:
            for role, name in ((h, "duplicated"), (h, "closed-original"), (c, "errno"),
                               (h, "closed-other"), (c, "errno")):
                add("reply", name, role, "P")
            add("pass", first)
            add("start", second)
            for role, name in ((h, "closed-final"), (c, "acquired"), (c, "unlocked")):
                add("reply", name, role, "P")
            add("pass", second)
            add("start", cleanup)
            add("reply", "reopened", h, "P")
            add("reply", "acquired", h, "P")
        add("reply", "acquired", c, "XP")  # after the holder's exit
        add("reply", "unlocked", c, "P")
        add("pass", cleanup)
    add("case", "flock-shared", ops="D")
    add("start", CHECKS[9])
    add("reply", "acquired", 2, "LP")  # after the parent's shared lock
    add("reply", "errno", 2, "P")
    add("reply", "unlocked", 2, "P")
    add("pass", CHECKS[9], ops="L")  # after the parent's unlock
    add("end", ops="X")  # the contender's exit
    return steps


STREAM = build_stream()
# Child.exit reaps a worker in the code before each X step: the posix holder,
# the posix contender, the flock holder, then the flock contender.
EXITS = dict(zip((1, 0, 3, 2), [i for i, step in enumerate(STREAM) if "X" in step[3]]))
SIGNAL_ERRORS = {"TimeoutError: entrypoint deadline", "InterruptedError: entrypoint terminated",
                 "KeyboardInterrupt: entrypoint interrupted"}
OS_ERRORS = {"OSError", "BlockingIOError", "ChildProcessError", "ConnectionError",
             "BrokenPipeError", "ConnectionAbortedError", "ConnectionRefusedError",
             "ConnectionResetError", "FileExistsError", "FileNotFoundError", "InterruptedError",
             "IsADirectoryError", "NotADirectoryError", "PermissionError", "ProcessLookupError",
             "TimeoutError"}
# What send, recv and select on the worker socket can raise.
SOCKET_ERRORS = {"OSError", "BrokenPipeError", "ConnectionError", "ConnectionAbortedError",
                 "ConnectionRefusedError", "ConnectionResetError", "InterruptedError"}
PROTOCOL_ERRORS = {"TimeoutError: child protocol deadline", "Refused: incomplete child protocol",
                   "Refused: oversized child response",
                   "Refused: child PID/inode/open evidence differs"}
WAIT_ERRORS = {"Refused: kernel lock evidence exceeds bound",
               "Refused: unexpected kernel waiter type/range/PID",
               "Refused: kernel waiter inode differs",
               "TimeoutError: no kernel entered-wait evidence"}
VALUE_ERRORS = {"errno": "Refused: unexpected conflict errno",
                "getlk": "Refused: GETLK failed conflicting type/range/PID oracle"}


def raised(error, names):
    """Is error a failed system call's, of one of these classes?

    Those always read "[Errno N] ...". The probe's own TimeoutError and
    InterruptedError texts do not, so they cannot pass for one.
    """
    name, _, text = error.partition(": ")
    return name in names and re.match(r"\[Errno [0-9]+\] ", text) is not None


# The errors each kind of code can raise, by the letters STREAM uses.
ERRORS = {
    "A": lambda e: e in ("TimeoutError: admission exhausted approved overall budget",
                         "Refused: unsupported Linux x86_64 native struct flock ABI")
    or raised(e, OS_ERRORS),  # check_abi, the leaf's mkdir and open
    "D": lambda e: e == "TimeoutError: overall fixture deadline",  # begin
    "F": lambda e: raised(e, OS_ERRORS),  # the lock file's open and fstat
    "K": lambda e: raised(e, OS_ERRORS),  # socketpair and fork
    "L": lambda e: raised(e, OS_ERRORS),  # the parent's own lock calls
    "P": lambda e: e in PROTOCOL_ERRORS or raised(e, SOCKET_ERRORS),  # one command and reply
    "W": lambda e: e in WAIT_ERRORS or e in PROTOCOL_ERRORS or raised(e, OS_ERRORS),
    "R": lambda e: e == "Refused: wait completed before release",
    "X": lambda e: e == "Refused: child did not exit cleanly"
    or raised(e, SOCKET_ERRORS | {"ChildProcessError"}),  # send exit, then waitpid
}
KEYS = {"protocol", "scope", "passed", "outcome", "exit_code", "error", "errors", "crashes",
        "close_errors", "checks", "check_unfinished", "checks_not_run", "events",
        "child_cleanup", "uncertain_children", "unanswered_workers", "preserved_leaf",
        "transport_observed", "limits", "publication_identity_verified",
        "security_admission_verified", "parent_guard_oracle_required"}
FIXED = {"protocol": "hfs-guest-lock-v1", "scope": "same-guest-same-9p-mount"}
FLAGS = {"publication_identity_verified": False, "security_admission_verified": False,
         "parent_guard_oracle_required": True}
LIMITS = {"files": 2, "payload_bytes": 0, "concurrent_children": 2,
          "total_children": 4, "owned_fds": 12, "report_bytes": MAX_REPORT}
REPLIES = {"ready", "entering-wait", "acquired", "unlocked", "getlk", "duplicated",
           "closed-original", "closed-final", "reopened", "closed-other", "errno"}
GETLK = {"type", "whence", "start", "length", "pid"}
# What the probe calls an expected failure: its refusals, KeyboardInterrupt,
# every built-in OSError, and three cleanup messages without a type.
EXPECTED_ERROR = re.compile(
    r"(Refused|KeyboardInterrupt|OSError|BlockingIOError|ChildProcessError|ConnectionError"
    r"|BrokenPipeError|Connection(Aborted|Refused|Reset)Error|FileExistsError|FileNotFoundError"
    r"|InterruptedError|IsADirectoryError|NotADirectoryError|PermissionError"
    r"|ProcessLookupError|TimeoutError|TERM cleanup failed|reap cleanup failed): "
    r"|child cleanup/nonzero exit failure\Z")


class Invalid(ValueError):
    pass


def require(condition, reason):
    if not condition:
        raise Invalid(reason)


def read(path, limit):
    """Read a regular file only: a FIFO or device could block or never end.

    The type is checked before the open. If the path changes in between, the
    open still cannot wait for a writer, and the read stays bounded.
    """
    require(stat.S_ISREG(os.stat(path).st_mode), "not a regular file")
    fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK | os.O_NOCTTY)
    try:
        data = b""
        while len(data) <= limit:
            chunk = os.read(fd, limit + 1 - len(data))
            if not chunk:
                break
            data += chunk
    finally:
        os.close(fd)
    require(len(data) <= limit, "over %d bytes" % limit)
    return data


def is_int(value, least=0):
    return type(value) is int and value >= least


def unique(pairs):
    require(len(dict(pairs)) == len(pairs), "duplicate key")
    return dict(pairs)


def no_float(text):
    raise Invalid("the report has a number that is not an integer: " + text[:40])


def parse(data):
    """One strict UTF-8 JSON object, from its first byte to its last."""
    require(data, "empty report")
    require(data[:1] == b"{" and data[-1:] == b"}", "extra or missing bytes around the report")
    report = json.loads(data.decode("utf-8"), object_pairs_hook=unique,
                        parse_constant=no_float, parse_float=no_float)
    require(isinstance(report, dict), "the report is not an object")
    return report


def worker_end(status, stopped):
    """Classify a worker's raw wait status, exactly as the probe's copy does."""
    if type(status) is not int:
        return "crash"
    if stopped and status == 15:
        return "stopped"
    return {0: "clean", 11 << 8: "failed", 13 << 8: "close-failed"}.get(status, "crash")


def classify(data, saved):
    """Return (exit status, verdict, details); raise ValueError if invalid."""
    # The newline shows that the whole status was saved ("1" may begin "10").
    require(saved in (b"0\n", b"10\n", b"20\n", b"21\n"),
            "the probe status is missing, cut off or not one of its own")
    status = int(saved)
    report = parse(data)
    require(all(report.get(k) == v for k, v in FIXED.items()), "wrong protocol or scope")
    code = report.get("exit_code")
    require(type(code) is int and code == status, "the report's exit_code is not the probe's status")
    details = {k: report.get(k) for k in ("error", "crashes", "close_errors", "checks",
                                          "check_unfinished", "checks_not_run")}
    if status == 20:
        require(report.get("outcome") == "uncertain" and report.get("passed") is False,
                "exit 20 without an uncertain outcome")
        return 20, "uncertain: probe crash, close error or reduced report", details
    check_result(report, status)
    for name, reason in (("uncertain_children", "unreaped worker"),
                         ("unanswered_workers", "worker stopped before its result was known")):
        if report[name]:
            # Exit 10, but a worker may still use the mount or have hidden an error.
            return 20, "uncertain: " + reason, details
    check_evidence(report)
    return (0, "pass", details) if status == 0 else (10, "fail", details)


def check_result(report, status):
    """Require a full exit-0 or exit-10 report whose result fields agree."""
    require(status in (0, 10), "status %d is not a probe result" % status)
    require(set(report) == KEYS, "unexpected or missing fields")
    require(all(report[k] is v for k, v in FLAGS.items()), "unexpected flags")
    require(report["crashes"] == [] and report["close_errors"] == [],
            "a crash or close error with status %d" % status)
    checks, unfinished = report["checks"], report["check_unfinished"]
    require(isinstance(checks, list) and isinstance(report["checks_not_run"], list)
            and checks + ([] if unfinished is None else [unfinished])
            + report["checks_not_run"] == CHECKS, "the checks do not add up")
    for name in ("uncertain_children", "unanswered_workers"):
        require(isinstance(report[name], list) and all(is_int(pid, 1) for pid in report[name]),
                name + " is not a list of PIDs")
    errors = report["errors"]
    if status == 0:
        require(report["passed"] is True and report["outcome"] == "passed"
                and report["error"] is None and errors == [] and checks == CHECKS
                and report["uncertain_children"] == report["unanswered_workers"] == [],
                "not a full pass")
    else:
        require(report["passed"] is False and report["outcome"] == "failed"
                and isinstance(errors, list) and errors
                and all(isinstance(e, str) and EXPECTED_ERROR.match(e) for e in errors)
                and report["error"] == errors[0], "not an exact exit-10 failure")


def check_evidence(report):
    """Require evidence that agrees with a result whose workers are all known."""
    require(isinstance(report["limits"], dict) and report["limits"] == LIMITS
            and all(type(v) is int for v in report["limits"].values()), "wrong limits")
    workers = check_cleanup(report["child_cleanup"])
    check_events(report["events"], workers)
    check_setup(report)
    if report["transport_observed"] is None:
        # Admission did not finish, so there is no fixture: nothing ran.
        require(report["events"] == [] and workers == {} and report["checks"] == []
                and report["check_unfinished"] is None, "work without admission")
        return
    roles = check_stream(report, workers)
    if report["passed"]:
        require(len(workers) == 4 and all(w == {"stopped": False, "status": 0}
                                          for w in workers.values()),
                "a pass needs four clean workers")
    for pid, worker in workers.items():
        require(worker_end(worker["status"], worker["stopped"]) != "stopped"
                or pid in roles.values(), "a worker was stopped before it was ready")


def check_cleanup(entries):
    """Return {pid: {stopped, status}}: at most one TERM, then exactly one reap."""
    require(isinstance(entries, list), "child_cleanup is not a list")
    workers = {}
    for entry in entries:
        require(isinstance(entry, dict) and is_int(entry.get("pid"), 1), "bad cleanup entry")
        pid = entry["pid"]
        if set(entry) == {"pid", "term_sent"}:
            require(entry["term_sent"] is True and pid not in workers, "unexpected TERM")
            workers[pid] = {"stopped": True, "status": None}
        else:
            worker = workers.setdefault(pid, {"stopped": False, "status": None})
            require(set(entry) == {"pid", "reaped", "status"} and entry["reaped"] is True
                    and worker["status"] is None, "unexpected cleanup entry")
            worker["status"] = entry["status"]
            require(worker_end(worker["status"], worker["stopped"])
                    in ("clean", "failed", "stopped"),
                    "a worker's status shows a crash or a failed close")
    require(all(w["status"] is not None for w in workers.values()), "a worker was not reaped")
    return workers


def check_events(events, workers):
    """Check each event's shape; worker-failed must fit its worker's status."""
    require(isinstance(events, list), "events is not a list")
    for event in events:
        require(isinstance(event, dict), "an event is not an object")
        if set(event) == {"case"}:
            require(isinstance(event["case"], str), "bad case")
        elif set(event) == {"kernel_wait"}:
            require(isinstance(event["kernel_wait"], str), "bad kernel_wait")
        else:
            require(is_int(event.get("pid"), 1) and event["pid"] in workers,
                    "an event from an unknown worker")
            if event.get("event") == "worker-failed":
                require(set(event) == {"event", "pid", "error", "crash"}
                        and event["crash"] is False and isinstance(event["error"], str)
                        and workers[event["pid"]]["status"] == 11 << 8,
                        "a worker failure that does not fit")
            else:
                check_reply(event)


def check_reply(event):
    """Check one worker reply; close-failed and unknown events do not belong."""
    name = event.get("event")
    require(isinstance(name, str) and name in REPLIES, "unexpected event")
    extra = {"errno": {"errno"}, "getlk": {"result"}}.get(name, set())
    require(set(event) == {"event", "pid", "dev", "ino", "independent_open"} | extra
            and is_int(event["dev"]) and is_int(event["ino"])
            and event["independent_open"] is True, "bad worker reply")
    if name == "errno":
        require(is_int(event["errno"], 1), "bad errno")
    elif name == "getlk":
        result = event["result"]
        require(isinstance(result, dict) and set(result) == GETLK
                and all(type(v) is int for v in result.values()), "bad getlk result")


def check_stream(report, workers):
    """Match the events to STREAM; return the workers by role.

    The run stopped at a cut: the steps before it ran, and the first error
    came from the code just before the step at the cut, or from a signal.
    Start and pass markers after the last event may or may not have run.
    """
    events = [e for e in report["events"] if e.get("event") != "worker-failed"]
    roles, identity, position, misfit = {}, {}, 0, None
    for number, event in enumerate(events):
        position = next_event_step(position)
        fit = step_fits(STREAM[position], event, roles, identity, workers)
        require(fit == "match" or (fit in ("name", "value") and number == len(events) - 1),
                "the events do not follow the probe's order")
        if fit != "match":
            misfit = (fit, STREAM[position])
            break
        position += 1
    cuts = [position] if misfit else range(position, next_event_step(position) + 1)
    require(any(cut_fits(report, cut, misfit) for cut in cuts),
            "the checks and errors do not fit where the events stop")
    check_workers(workers, roles, position, misfit)
    if misfit is None and not report["passed"]:
        check_answered(report, workers, roles, next_event_step(position))
    return roles


def next_event_step(position):
    """The first step from position on that is not a start or pass marker."""
    while STREAM[position][0] in ("start", "pass"):
        position += 1
    return position


def step_fits(step, event, roles, identity, workers):
    """match, or how the event does not fit this step: name, value or None."""
    kind, name, role, _ = step
    if kind == "case":
        return "match" if event == {"case": name} else None
    if kind == "end":
        return None
    family = role // 2
    if kind == "wait" and "kernel_wait" in event:
        return "match" if kernel_wait_fits(event, roles.get(role), identity.get(family),
                                           family) else None
    if "pid" not in event:
        return None
    if kind == "wait":
        # Fixture.wait_then_release reads a reply that nobody sends.
        expected, name = roles.get(role), "must-remain-blocked"
    elif name == "ready":
        expected = event["pid"] if event["pid"] not in roles.values() else None
    else:
        expected = roles.get(role)
    # Child.next_reply refuses another PID or inode before it records the reply.
    mine = (event["dev"], event["ino"])
    if (event["pid"] != expected or identity.get(family, mine) != mine
            or identity.get(1 - family) == mine):
        return None
    roles[role], identity[family] = event["pid"], mine
    if event["event"] != name:
        return "name"
    if name == "errno" and event["errno"] not in CONFLICT_ERRNOS:
        return "value"
    if name == "getlk" and not getlk_fits(event["result"], workers):
        return "value"
    return "match"


def getlk_fits(result, workers):
    """The parent's own write lock on bytes 0-7, as nonblocking_and_blocking demands."""
    return (result == {"type": F_WRLCK, "whence": 0, "start": 0, "length": 8, "pid": result["pid"]}
            and result["pid"] > 0 and result["pid"] not in workers)


def makedev(major, minor):
    """os.makedev for Linux."""
    return ((major & 0xfff) << 8) | ((major & ~0xfff) << 32) | (minor & 0xff) | ((minor & ~0xff) << 12)


def kernel_wait_fits(event, pid, identity, family):
    """One /proc/locks line of this contender waiting, as waiter_record accepts it."""
    fields = event["kernel_wait"].split()
    if pid is None or identity is None or "->" not in fields:
        return False
    index = fields.index("->")
    if len(fields) < index + 8:
        return False
    inode = fields[index + 5].split(":")
    try:
        found = (makedev(int(inode[0], 16), int(inode[1], 16)), int(inode[2]))
    except (ValueError, IndexError):
        return False
    return (len(inode) == 3 and found == identity and fields[index + 4] == str(pid)
            and fields[index + 1] in ({"POSIX"} if family == 0 else {"FLOCK", "POSIX"})
            and fields[index + 2:index + 4] == ["ADVISORY", "WRITE"]
            and fields[index + 6:index + 8] == ["0", "7" if family == 0 else "EOF"])


def cut_fits(report, cut, misfit):
    """Do the checks, the unfinished check and the first error fit a stop at cut?"""
    passes = [step[1] for step in STREAM[:cut] if step[0] == "pass"]
    starts = [step[1] for step in STREAM[:cut] if step[0] == "start"]
    unfinished = starts[-1] if starts and starts[-1] not in passes else None
    if report["checks"] != passes or report["check_unfinished"] != unfinished:
        return False
    if report["passed"]:
        return misfit is None  # all ten checks: only the very end has them
    error = report["errors"][0]
    if misfit is not None:
        fit, step = misfit
        if fit == "value":
            return error == VALUE_ERRORS[step[1]]
        expected = "must-remain-blocked" if step[0] == "wait" else step[1]
        return error.startswith("Refused: expected %s, received " % expected)
    return error in SIGNAL_ERRORS or any(ERRORS[op](error) for op in STREAM[cut][3])


def check_answered(report, workers, roles, step_index):
    """Require the worker that a failed step was about to hear from to fit the error.

    Review round 3. Child.receive raises PROTOCOL_ERRORS only after Child.send
    set unanswered (for ready: after the fork, before any reply). If cleanup's
    TERM then stopped that worker, the probe lists it in unanswered_workers,
    and classify returned 20 before this. The reply after a wait is the
    exception: entering-wait already answered (Paul's decision). Signals stay
    allowed: one can come before the send. Child.exit raises "child did not
    exit cleanly" only after waitpid gave a status other than 0, or after its
    deadline; then cleanup's TERM stops the worker, which is unanswered too.
    So an accepted exit 10 needs a worker that failed in the expected way.
    The owing worker cannot have ended cleanly either (review round 4): a
    worker exits 0 only on EOF or after exit, never while it owes a reply.
    """
    kind, name, role, ops = STREAM[step_index]
    error = report["errors"][0]
    if kind == "reply" and "R" not in ops and error in PROTOCOL_ERRORS:
        if name == "ready":
            pid = next(iter(set(workers) - set(roles.values())), None)
        else:
            pid = roles.get(role)
        require(pid is None or worker_end(workers[pid]["status"], workers[pid]["stopped"])
                not in ("stopped", "clean"), "a worker that owed a reply cannot have ended so")
    if "X" in ops and error == "Refused: child did not exit cleanly":
        pid = roles.get(next(r for r, i in EXITS.items() if i == step_index))
        require(pid is not None and worker_end(workers[pid]["status"], workers[pid]["stopped"])
                == "failed", "the exit that failed shows no failure")


def check_workers(workers, roles, position, misfit):
    """Every worker has a role, except one forked worker whose ready is next.

    A worker that Child.exit reaped before the events went on exited cleanly:
    its exit step matched, or a reply that did not fit came in its place.
    """
    unseen = set(workers) - set(roles.values())
    step = STREAM[next_event_step(position)]
    require(not unseen or (len(unseen) == 1 and misfit is None and step[1] == "ready"
                           and step[2] not in roles), "a worker that the events do not show")
    # Fixture._cleanup sends TERM to every worker that no Child.exit reaped,
    # even one that already ended on its own (review round 4).
    for role, pid in roles.items():
        require(EXITS[role] <= next_event_step(position) or workers[pid]["stopped"],
                "cleanup sends TERM to every worker that no exit reaped")
    for pid in unseen:
        require(workers[pid]["stopped"], "cleanup sends TERM to every worker that no exit reaped")
    for role, pid in roles.items():
        if position > EXITS[role] or (misfit and position == EXITS[role]):
            require(workers[pid] == {"stopped": False, "status": 0},
                    "a worker that exited did not exit cleanly")


def check_setup(report):
    """Require a transport and leaf that fit how far the run got."""
    transport, leaf = report["transport_observed"], report["preserved_leaf"]
    if transport is not None:
        require(isinstance(transport, dict)
                and set(transport) == {"mountpoint", "source", "mount_id", "fstype"}
                and isinstance(transport["mountpoint"], str)
                and transport["mountpoint"].startswith("/")
                and isinstance(transport["source"], str) and transport["source"]
                and is_int(transport["mount_id"], 1) and transport["fstype"] == "9p",
                "bad transport_observed")
    require(leaf is None or (isinstance(leaf, str)
                             and re.fullmatch(r"hfs-lock-[A-Za-z0-9][A-Za-z0-9_-]{0,47}", leaf)),
            "bad preserved_leaf")
    require(transport is not None or leaf is None, "a leaf without a transport")
    require(leaf is not None or not report["events"], "events without a leaf")


def main():
    if len(sys.argv) != 3:
        print("usage: check-lock-report.py REPORT STATUS", file=sys.stderr)
        return 2
    try:
        code, verdict, details = classify(read(sys.argv[1], MAX_REPORT), read(sys.argv[2], 16))
    except (OSError, ValueError, RecursionError) as failure:
        code, verdict = 21, "uncertain: missing or invalid report or status"
        details = {"reason": type(failure).__name__ + ": " + str(failure)}
    print(json.dumps({"verdict": verdict, **details}, sort_keys=True))
    return code


if __name__ == "__main__":
    sys.exit(main())
