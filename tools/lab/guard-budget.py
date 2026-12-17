#!/usr/bin/env python3
"""zq3 guard-budget gate: may the next Phase 9/10 step still start? (725, PM-4)

The outer runtime guard stops the runtime GUARD_SECONDS after the Phase 8
launch, whatever the operator does. Before each budgeted step the run sheet
runs `gbudget STEP` (session.sh over the fill's sh/guard-budget.py, a copy
of this file). The step starts only on GO: now is no later than
launch + GUARD_SECONDS - (the step's charged worst-case seconds +
RESERVE_SECONDS for the case-failure capture and Phase 11's SIGTERM).

  guard-budget.py JOURNAL
      One JSON line with the launch time, the guard end, the remaining guard
      seconds and every step's latest start. Exit 0.
  guard-budget.py JOURNAL STEP
      The same line plus "decision" GO or STOP, the charged steps and what
      runs next ("then"). Exit 0 on GO, 1 on STOP.

JOURNAL is the bootstrap's $D/bootstrap-run/journal.jsonl. The guard start
is the `launch` intent's `utc`, written a little before the real start, so
the gate errs on the safe side. Exit 2 (REFUSED on stderr, nothing on
stdout) if the journal is unreadable, torn, malformed, not version /3, or
does not hold exactly one launch intent, or STEP is unknown: a wrong path or
a broken run, judged by hand from the journal's launch line.

Step seconds are the run plan's be4 worst cases and are never lowered here
(the measured r28-r34 times only predict when a step will start). T7 is
charged together with T9 (T9 includes T10) and the measured 71 s gap
between steps: T7 starts only if a worst-case T7 plus that gap still leaves
T9 its own GO. T7 needs m0 bound and T9 blocks m0 on
purpose, so T7 can never follow T9; when T7 would cost T9, T10 and T11
their slot, T7 yields (STOP with "then": "T9") and T9 gets its own gate.
T7run charges T7 alone, for a line inside an already started T7.

T7-early order (t25, R36-1; the fill picks it): T7 runs right after T4 and
T6 after T7. Priority (145, the default of 2026-12-16): a complete T7 and
T6 come before repeating T9-T11, so these two gates no longer charge T9.
T7early charges T7, the gap and T6late: T7 starts only if a worst-case T7
still leaves T6 its own GO. Its STOP names the first GO gate along
T7alone, T6late, T9, else Phase 11. T7alone (145 review round 1) charges T7
alone (latest start 2535): a T7 that no longer fits with T6 still runs
before T6 and T9. T6late charges T6 alone (nothing has to follow it), as
the table order's T6 does; T9 then gets its own gate, which drops T9-T11
on a slow run. T9's latest start (2310) lies before T7alone's (2535) and
T6late's (2840), so a STOP of either implies T9's STOP: no path reaches T9
before T7 had its chance, and the chain never names T9 in practice. No step's own worst case changes: zq3-r36's real times (T9
with T10 in 92 s of 990) are one healthy run, and the guard's guarantee
rests on the bounded worst cases, so they are kept.
`diag` (h45) gates the d45 diagnostic step after T4's release, charged
alone at 425 s; it is never T5 and changes no other step's charge or gate.
Read-only: the journal is only read; nothing is written or sent.
"""
import datetime
import json
import sys
import time

VERSION = "homelabfs-zq3-guard-budget/1"
JOURNAL_VERSION = "homelabfs-zq3-bootstrap-journal/3"
JOURNAL_MAX_BYTES = 4 << 20
GUARD_SECONDS = 3600          # runtime-guard.py max_seconds, controller.py RUN_WINDOW
RESERVE_SECONDS = 300         # case-failure capture + Phase 11 pgrep and one SIGTERM
# be4 worst cases (docs/lab/zq3-run-plan.md, "Guest deadlines and the guard budget").
# T7early and T6late (t25) are T7 and T6 in the T7-early order: same worst cases;
# T7alone (145) is T7 after a T7early STOP: T7's worst case, charged alone.
# 045: T6 is the lock probe's 400 s plus 60 s for SSH and the operator (was
# 240 + 60), T7 pod_fixture.py's RUN_SECONDS 465 plus 300 s of setup and
# teardown (was 315 + 300), each at least 2x the recorded run (r36, r39).
# h45 (docs/lab/D45-recall-timing-plan.md, "The harness change"): `diag` is
# the d45 diagnostic step `mapped-dirty-16`, never T5: controller.py's
# dispatch bound 255 s (the case deadline shape) + the OBSERVEs before and
# after it at 55 s each (be4) + 60 s for the exporter (timeout 15) and guest
# (timeout 45) timing-file reads. Charged alone; nothing follows it but
# Phase 11, so a STOP names phase11.
STEP_SECONDS = {"phase9": 215, "T1": 1066, "T2": 1066, "T3": 1066, "T4": 1101,
                "T6": 460, "T7": 765, "T7run": 765, "T9": 990, "T10": 390, "T8": 540,
                "T7early": 765, "T6late": 460, "T7alone": 765, "diag": 425}
# The largest measured gap between two steps (zq3-r34, T1 end to T2 start;
# zq3-r36's were 5-15 s), charged between a worst-case T7 and the next
# gate's line: T9's (review round 1) or, for T7early, T6late's (145).
T7_T9_GAP_SECONDS = 71
# Extra seconds charged with a step beyond its CHARGED steps.
# T7early charges the same gap before T6late's line (145).
EXTRA_SECONDS = {"T7": T7_T9_GAP_SECONDS, "T7early": T7_T9_GAP_SECONDS}
# Steps charged together with the named step (in this order, the step first).
# 145: T7early charges T6late, not T9; T6late charges itself alone.
CHARGED = dict({step: (step,) for step in STEP_SECONDS}, T7=("T7", "T9"),
               T7early=("T7early", "T6late"))
# Where the matrix continues after a STOP of the step: the first step along
# this chain whose own gate says GO at the same moment; otherwise Phase 11
# (guard-SIGTERM branch). The chain has no cycle.
# 145 review round 1: T7early's STOP first offers T7 alone, then T6late.
ON_STOP = {"T7": "T9", "T7early": "T7alone", "T7alone": "T6late", "T6late": "T9"}


class Refused(Exception):
    pass


def parse_utc(text):
    # bootstrap.py utc_now(): always microseconds and a literal Z.
    if not isinstance(text, str) or not text.endswith("Z"):
        raise Refused(f"launch intent has no valid utc: {text!r}")
    try:
        moment = datetime.datetime.strptime(text[:-1] + "+0000", "%Y-%m-%dT%H:%M:%S.%f%z")
    except ValueError:
        raise Refused(f"launch intent has no valid utc: {text!r}")
    return moment.timestamp()


def format_utc(epoch):
    moment = datetime.datetime.fromtimestamp(epoch, datetime.timezone.utc)
    return moment.strftime("%Y-%m-%dT%H:%M:%S.%fZ")


def launch_epoch(path):
    try:
        with open(path, "rb") as handle:
            raw = handle.read(JOURNAL_MAX_BYTES + 1)
    except OSError as error:
        raise Refused(f"cannot read journal: {error}")
    if len(raw) > JOURNAL_MAX_BYTES:
        raise Refused(f"journal larger than {JOURNAL_MAX_BYTES} bytes")
    lines = raw.split(b"\n")
    if lines[-1] != b"":
        raise Refused("torn journal tail")
    launches = []
    for number, line in enumerate(lines[:-1], 1):
        try:
            record = json.loads(line)
        except ValueError:
            raise Refused(f"journal line {number} is not JSON")
        if not isinstance(record, dict) or record.get("version") != JOURNAL_VERSION:
            raise Refused(f"journal line {number} is not a {JOURNAL_VERSION} record")
        if record.get("kind") == "intent" and record.get("step") == "launch":
            launches.append(record)
    if len(launches) != 1:
        raise Refused(f"journal holds {len(launches)} launch intents, not exactly one")
    return parse_utc(launches[0].get("utc"))


def charged_seconds(step):
    return sum(STEP_SECONDS[name] for name in CHARGED[step]) + EXTRA_SECONDS.get(step, 0)


def latest_start(launch, step):
    return launch + GUARD_SECONDS - RESERVE_SECONDS - charged_seconds(step)


def decide(launch, step, now):
    return "GO" if now <= latest_start(launch, step) else "STOP"


def after_stop(launch, step, now):
    """The first step on step's ON_STOP chain that is GO now, else phase11."""
    nxt = ON_STOP.get(step)
    while nxt is not None:
        if decide(launch, nxt, now) == "GO":
            return nxt
        nxt = ON_STOP.get(nxt)
    return "phase11"


def report(launch, step, now):
    out = {"version": VERSION, "now_utc": format_utc(now), "launch_utc": format_utc(launch),
           "guard_end_utc": format_utc(launch + GUARD_SECONDS),
           "remaining_s": int(launch + GUARD_SECONDS - now),
           "latest_start_utc": {name: format_utc(latest_start(launch, name)) for name in STEP_SECONDS}}
    if step is not None:
        decision = decide(launch, step, now)
        then = step if decision == "GO" else after_stop(launch, step, now)
        out.update({"step": step, "decision": decision, "charged": list(CHARGED[step]),
                    "step_s": charged_seconds(step), "reserve_s": RESERVE_SECONDS,
                    "latest_start_offset_s": int(latest_start(launch, step) - launch),
                    "then": then})
    return out


def main(argv, now=None):
    try:
        if len(argv) not in (1, 2):
            raise Refused("usage: guard-budget.py JOURNAL [STEP]")
        step = argv[1] if len(argv) == 2 else None
        if step is not None and step not in STEP_SECONDS:
            raise Refused("unknown step {!r}; known: {}".format(step, " ".join(STEP_SECONDS)))
        launch = launch_epoch(argv[0])
    except Refused as error:
        print(f"guard-budget: REFUSED: {error}", file=sys.stderr)
        return 2
    out = report(launch, step, time.time() if now is None else now)
    print(json.dumps(out, sort_keys=True))
    return 1 if out.get("decision") == "STOP" else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
