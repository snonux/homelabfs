#!/usr/bin/env python3
"""Classify one saved guest-lock-probe.py run (9r4, zq3-r28 R28-2); read-only.

Usage: check-lock-report.py REPORT STATUS

REPORT is the probe's stdout and STATUS holds the probe's own exit status, as
saved by the lines in docs/lab/Guest-lock-probe.md. It prints one JSON line.
Only exit 0 (pass) and exit 10 (an exact exit-10 failure) are results. Exit 20
(crash, failed close or unreaped worker), 21 (missing or invalid report or
status) and any other status all mean uncertain. It is advice to the operator
and blocks no later command (lq4).

The names below repeat the probe's on purpose: the checker must not accept
whatever a changed probe happens to write. The tests compare them with real
reports.
"""
import json
import re
import sys

MAX_REPORT = 65536
CHECKS = ["posix-conflict-disjoint-getlk", "posix-blocking-wakeup", "posix-close-any-fd",
          "posix-exit-cleanup", "flock-conflict", "flock-blocking-wakeup",
          "flock-dup-and-unrelated-close-retain", "flock-final-description-close",
          "flock-exit-cleanup", "flock-shared-shared-exclusive-conflict"]
KEYS = {"protocol", "scope", "passed", "outcome", "exit_code", "error", "errors", "crashes",
        "close_errors", "checks", "check_unfinished", "checks_not_run", "events",
        "child_cleanup", "uncertain_children", "preserved_leaf", "transport_observed",
        "limits", "publication_identity_verified", "security_admission_verified",
        "parent_guard_oracle_required"}
FIXED = {"protocol": "hfs-guest-lock-v1", "scope": "same-guest-same-9p-mount"}
FLAGS = {"publication_identity_verified": False, "security_admission_verified": False,
         "parent_guard_oracle_required": True}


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


def unique(pairs):
    require(len(dict(pairs)) == len(pairs), "duplicate key")
    return dict(pairs)


def classify(data, saved):
    """Return (exit status, verdict, details); raise ValueError if invalid."""
    # The newline shows that the whole status was saved ("1" may begin "10").
    require(re.fullmatch(rb"[0-9]{1,3}\n", saved), "probe status missing or cut off")
    status = int(saved)
    require(data, "empty report")
    report = json.loads(data, object_pairs_hook=unique)
    require(isinstance(report, dict), "the report is not an object")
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
    if report["uncertain_children"]:
        # Exit 10, but a worker may still be using the mount.
        return 20, "uncertain: unreaped worker", details
    return (0, "pass", details) if status == 0 else (10, "fail", details)


def check_result(report, status):
    """Require a full exit-0 or exit-10 report that agrees with itself."""
    require(status in (0, 10), "status %d is not a probe result" % status)
    require(set(report) == KEYS, "unexpected or missing fields")
    require(all(report[k] is v for k, v in FLAGS.items()), "unexpected flags")
    require(report["crashes"] == [] and report["close_errors"] == [],
            "a crash or close error with status %d" % status)
    checks, unfinished = report["checks"], report["check_unfinished"]
    require(isinstance(checks, list) and isinstance(report["checks_not_run"], list)
            and isinstance(report["uncertain_children"], list)
            and checks + ([] if unfinished is None else [unfinished])
            + report["checks_not_run"] == CHECKS, "the checks do not add up")
    if status == 0:
        require(report["passed"] is True and report["outcome"] == "passed"
                and report["error"] is None and report["errors"] == []
                and checks == CHECKS and report["uncertain_children"] == []
                and isinstance(report["transport_observed"], dict), "not a full pass")
    else:
        errors = report["errors"]
        require(report["passed"] is False and report["outcome"] == "failed"
                and isinstance(errors, list) and errors and isinstance(errors[0], str)
                and errors[0] and report["error"] == errors[0], "not an exact exit-10 failure")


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
