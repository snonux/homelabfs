#!/usr/bin/env python3
"""Stand-in for a fill's private sh/guard-budget.py (task 625 tests only).

guard-budget.py JOURNAL [STEP]: the guard's 3600 s run from the journal's
launch intent; with STEP one JSON line, decision GO if the step may still
start (the run plan's latest-start table), else STOP and exit 1.
"""
import datetime
import json
import sys
import time

LATEST = {"phase9": 3120, "T1": 2640, "T2": 2640, "T3": 2640, "T4": 2640, "T6": 3000, "T7": 2685,
          "T9": 2310, "T10": 2910, "T8": 2760, "T7early": 1624, "T6late": 1939}
records = [json.loads(line) for line in open(sys.argv[1])]
launch = next(r["utc"] for r in records if r.get("kind") == "intent" and r.get("step") == "launch")
started = datetime.datetime.strptime(launch, "%Y-%m-%dT%H:%M:%S.%fZ").replace(tzinfo=datetime.timezone.utc)
elapsed = int(time.time() - started.timestamp())
if len(sys.argv) == 2:
    print(3600 - elapsed)
    sys.exit(0)
step = sys.argv[2]
if step not in LATEST:
    print("guard-budget: unknown step " + step, file=sys.stderr)
    sys.exit(2)
decision = "GO" if elapsed <= LATEST[step] else "STOP"
print(json.dumps({"step": step, "elapsed": elapsed, "latest_start": LATEST[step], "decision": decision}))
sys.exit(0 if decision == "GO" else 1)
