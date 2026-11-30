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
"""
import json
import re
import sys

MAX_REPORT = 65536
CHECKS = ["posix-conflict-disjoint-getlk", "posix-blocking-wakeup", "posix-close-any-fd",
          "posix-exit-cleanup", "flock-conflict", "flock-blocking-wakeup",
          "flock-dup-and-unrelated-close-retain", "flock-final-description-close",
          "flock-exit-cleanup", "flock-shared-shared-exclusive-conflict"]
# Each case in order: the fewest and most checks that can have passed, and the
# fewest and most workers that can have started, while it is the last case.
CASES = [("posix-setup", 0, 0, 0, 2), ("posix-nonblocking", 0, 1, 2, 2),
         ("posix-blocking", 1, 2, 2, 2), ("posix-lifetime", 2, 4, 2, 2),
         ("flock-setup", 4, 4, 2, 4), ("flock-nonblocking", 4, 5, 4, 4),
         ("flock-blocking", 5, 6, 4, 4), ("flock-lifetime", 6, 9, 4, 4),
         ("flock-shared", 9, 10, 4, 4)]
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
    with open(path, "rb") as stream:
        data = stream.read(limit + 1)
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
    cases, ready, waits = check_events(report["events"], workers)
    check_progress(report, cases, workers, ready)
    check_setup(report, cases)
    if report["passed"]:
        require(len(workers) == 4 and all(w == {"stopped": False, "status": 0}
                                          for w in workers.values()) and waits == 2,
                "a pass needs four clean workers and two kernel waits")
    for pid, worker in workers.items():
        require(worker_end(worker["status"], worker["stopped"]) != "stopped" or pid in ready,
                "a worker was stopped before it was ready")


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
    """Check each event's shape; return the cases, ready PIDs and wait count."""
    require(isinstance(events, list), "events is not a list")
    cases, ready, waits = [], [], 0
    for event in events:
        require(isinstance(event, dict), "an event is not an object")
        if set(event) == {"case"}:
            cases.append(event["case"])
        elif set(event) == {"kernel_wait"}:
            require(isinstance(event["kernel_wait"], str), "bad kernel_wait")
            waits += 1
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
                if event["event"] == "ready":
                    ready.append(event["pid"])
    require(cases == [case[0] for case in CASES[:len(cases)]], "the cases are out of order")
    require(len(set(ready)) == len(ready), "a worker was ready twice")
    return cases, ready, waits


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


def check_progress(report, cases, workers, ready):
    """Require checks and workers that the last case that began allows."""
    _, least, most, fewest, limit = CASES[len(cases) - 1] if cases else ("", 0, 0, 0, 0)
    passed = len(report["checks"])
    require(least <= passed <= most, "the cases do not fit the passed checks")
    require(report["check_unfinished"] is None or passed < most,
            "the cases do not fit the unfinished check")
    require(fewest <= len(workers) <= limit, "the cases do not fit the workers")
    # Past setup, every worker has been ready.
    require(fewest <= len(ready) <= len(workers), "the cases do not fit the ready workers")
    if not report["passed"] and report["errors"][0].startswith("Refused: expected "):
        require(report["check_unfinished"] is not None
                or report["errors"][0].startswith("Refused: expected ready"),
                "a check's wrong reply without an unfinished check")


def check_setup(report, cases):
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
    require(not cases or leaf is not None, "cases without a leaf")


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
