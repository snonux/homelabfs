#!/usr/bin/env python3
"""Parallel runner for the tools/lab unittest modules (task a45).

The serial command stays the reference:

    python3 -B -m unittest discover -s tools/lab

This runner discovers the same tests (same loader, same start directory and
pattern, in a separate interpreter), then runs one
`python3 -B -m unittest <module>` per module:

1. Parallel phase: the modules listed in PARALLEL_SAFE, longest first, on a
   few workers (default min(4, CPUs)).
2. Alone phase: every other module, one at a time, after the parallel phase
   has ended. That holds the timing-sensitive modules (lock probes, the
   runtime guard, tests with a real bound of 20 s or less on a path that
   should succeed, also inside sheet text: the c35 lesson) and any module
   not yet classified (fail closed: a new test file runs alone
   until someone adds it to PARALLEL_SAFE).

It fails (exit 1) if a module fails, errors, times out or prints no result,
if discovery fails, or if any module's test count, or the total, differs
from the discovered count (the count the serial run would run). With
--expect-tests/--expect-skipped it also compares with counts given by hand,
for example from a recorded serial run. Exit 0 means every module passed and
every count matched.

No product or lab helper code is imported here; tests run in children.
"""
import argparse
import json
import os
import re
import signal
import subprocess
import sys
import tempfile
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

HERE = Path(__file__).resolve().parent

# Modules that may share the machine with other modules. Rule (review
# round 1): no real time bound of 20 s or less on a path whose expected
# outcome is success, including bounds inside sheet text or helpers the
# tests run (such as the sheet prelude's `ck() { timeout -k 1 10 ... }`).
# Seconds are each module's time when run alone, measured in a cloud
# container (4 CPUs, idle, 2026-12-17); they only set the start order.
PARALLEL_SAFE = {
    "test_run_tests_parallel": 6.1,    # this runner's own tests, fake dirs
    "test_guest_tick_rate": 4.9,       # child bounds 30 s
    "test_fill_helper_pins": 3.0,      # child bounds 60 s
    "test_fill_delta": 2.6,            # child bounds 60-120 s
    "test_guard_budget": 1.8,          # synthetic journal times, no clock
    "test_rocky_iormesh_check": 1.3,   # child bounds 30 s
    "test_csh_lint": 0.9,              # child bounds 30-60 s
    "test_build_fdescfs_window_artifacts": 0.7,  # child bounds 60 s
    "test_vms_sh": 0.4,                # child bound 30 s
    "test_fdescfs_window": 0.3,        # injected deadline, no clock
    "test_native_test_drive": 0.1,
    "test_fdescfs_window_plan": 0.1,
}

# Run alone, after the parallel phase, in this order (longest first). Not
# exhaustive: any discovered module missing from PARALLEL_SAFE runs alone.
ALONE_ORDER = (
    "test_p10_dryrun",                 # fixture session.sh.in: ck 10 s bound
    "test_guest_lock_probe_faults",    # lock probe; REPORT_SECONDS 10
    "test_check_lock_report",          # real lock probe; case/overall deadlines
    "test_check_lock_stream",          # lock probe stream; case budgets (c35)
    "test_sheet_pass_lines",           # sheet prelude: ck 10 s bound
    "test_native_guest_modes",         # CPU-heavy; 10 s shell bound
    "test_guest_lock_probe_sheet",     # lock probe; 10-20 s waits
    "test_guest_lock_probe_report",    # lock probe; REPORT_SECONDS 10
    "test_wait_lab_ready",             # real-time SSH command bounds (345)
    "test_sheet_pass",                 # 20 s helper bound
    "test_native_guest_capture",       # 0.2-0.5 s child bounds
    "test_prepared_lab_preflight",     # 0.1-1 s transport bounds
    "test_guest_lock_probe",           # lock probe
    "test_sheet_pass_step8",           # 10 s line bound
    "test_runtime_volume_init",        # 1 s deadline
    "test_native_single_node",         # 1-5 s command bounds
    "test_evidence_archive",           # copy bound 3 s, ck 10 s (bsdtar tests)
    "test_smoke_probe",                # 0.03 s cleanup bound
    "test_runtime_guard",              # runtime guard (named by the task)
)

RAN = re.compile(r"^Ran (\d+) tests? in [0-9.]+s$", re.MULTILINE)
OK = re.compile(r"^OK(?: \((.*)\))?$", re.MULTILINE)
SKIPPED = re.compile(r"skipped=(\d+)")

DISCOVER = r"""
import json, sys, unittest
def walk(suite):
    for test in suite:
        if isinstance(test, unittest.TestSuite):
            yield from walk(test)
        else:
            yield test
suite = unittest.TestLoader().discover(sys.argv[1], pattern=sys.argv[2])
print(json.dumps([[type(t).__module__, t.id()] for t in walk(suite)]))
"""


class Failed(Exception):
    pass


def discover(start, pattern):
    """Return {module: test count} as the serial discover run sees it."""
    if any((p / "__init__.py").exists() for p in start.iterdir() if p.is_dir()):
        raise Failed(f"{start} has a package directory; this runner only handles "
                     "top-level test modules")
    done = subprocess.run([sys.executable, "-B", "-c", DISCOVER, str(start), pattern],
                          capture_output=True, text=True, stdin=subprocess.DEVNULL,
                          timeout=300, check=False)
    if done.returncode != 0:
        raise Failed("discovery failed:\n" + done.stdout + done.stderr)
    counts = {}
    for path in start.glob(pattern):
        counts[path.stem] = 0
    for module, test_id in json.loads(done.stdout):
        if module.startswith("unittest.") or module not in counts:
            # _FailedTest / _ErrorHolder: a module that does not import or load.
            raise Failed(f"discovery error: {test_id}")
        counts[module] += 1
    return counts


def plan(counts, parallel_safe=None):
    """Split modules into (parallel phase, alone phase), each in start order."""
    safe = PARALLEL_SAFE if parallel_safe is None else parallel_safe
    parallel = sorted((m for m in counts if m in safe), key=lambda m: (-safe[m], m))
    rank = {m: i for i, m in enumerate(ALONE_ORDER)}
    # Unclassified modules first: their duration is unknown.
    alone = sorted((m for m in counts if m not in safe),
                   key=lambda m: (rank.get(m, -1), m))
    return parallel, alone


def parse(output):
    """Return (ran, skipped, ok) from one unittest child's output, or None."""
    ran = RAN.findall(output)
    if len(ran) != 1:
        return None
    tail = output[output.rindex("\nRan ") if "\nRan " in output else 0:]
    ok = OK.search(tail)
    skipped = SKIPPED.search(ok.group(1) or "") if ok else SKIPPED.search(tail)
    empty = int(ran[0]) == 0 and "\nNO TESTS RAN" in tail
    return int(ran[0]), int(skipped.group(1)) if skipped else 0, ok is not None or empty


class Runner:
    def __init__(self, start, timeout, log):
        self.start = start
        self.timeout = timeout
        self.log = log
        self.lock = threading.Lock()
        self.live = set()
        self.stopping = False

    def say(self, text):
        with self.lock:
            print(text, file=self.log, flush=True)

    def run(self, module):
        env = dict(os.environ)
        env["PYTHONPATH"] = os.pathsep.join(
            [str(self.start)] + ([env["PYTHONPATH"]] if env.get("PYTHONPATH") else []))
        began = time.monotonic()
        with tempfile.TemporaryFile() as out:
            with self.lock:
                if self.stopping:
                    return {"module": module, "status": "not run", "seconds": 0.0, "output": ""}
                child = subprocess.Popen([sys.executable, "-B", "-m", "unittest", module],
                                         stdin=subprocess.DEVNULL, stdout=out,
                                         stderr=subprocess.STDOUT, env=env,
                                         start_new_session=True)
                self.live.add(child)
            timed_out = False
            try:
                child.wait(timeout=self.timeout)
            except subprocess.TimeoutExpired:
                timed_out = True
                self.kill(child)
            finally:
                with self.lock:
                    self.live.discard(child)
            seconds = time.monotonic() - began
            out.seek(0)
            output = out.read().decode("utf-8", "replace")
        result = {"module": module, "seconds": seconds, "output": output,
                      "returncode": child.returncode}
        parsed = parse(output)
        if timed_out:
            result["status"] = f"timeout after {self.timeout}s"
        elif parsed is None:
            result["status"] = f"no unittest result (exit {child.returncode})"
        else:
            result["ran"], result["skipped"], ok = parsed
            # Python 3.12+ exits 5 for a module with no tests ("NO TESTS RAN").
            clean = child.returncode == 0 or (child.returncode == 5 and result["ran"] == 0)
            result["status"] = "ok" if ok and clean else "failed"
        verdict = "PASS" if result["status"] == "ok" else "FAIL"
        detail = (f"ran {result['ran']}, skipped {result['skipped']}"
                  if "ran" in result else result["status"])
        self.say(f"{verdict:<6} {seconds:7.1f}s {module:<40} {detail}")
        return result

    @staticmethod
    def kill(child):
        for sig, grace in ((signal.SIGTERM, 10), (signal.SIGKILL, 10)):
            try:
                os.killpg(child.pid, sig)
            except ProcessLookupError:
                pass
            try:
                child.wait(timeout=grace)
                return
            except subprocess.TimeoutExpired:
                continue

    def stop_all(self):
        with self.lock:
            self.stopping = True
            live = list(self.live)
        for child in live:
            self.kill(child)


def check(counts, results, expect_tests=None, expect_skipped=None):
    """Return a list of problems; empty means the run matches the serial one."""
    problems = []
    seen = {r["module"]: r for r in results}
    for module in sorted(counts):
        r = seen.get(module)
        if r is None:
            problems.append(f"{module}: not run")
        elif r["status"] != "ok":
            problems.append(f"{module}: {r['status']}")
        elif r["ran"] != counts[module]:
            problems.append(f"{module}: ran {r['ran']} tests, discovery found {counts[module]}")
    for module in sorted(set(seen) - set(counts)):
        problems.append(f"{module}: run but not discovered")
    ran = sum(r.get("ran", 0) for r in results)
    skipped = sum(r.get("skipped", 0) for r in results)
    found = sum(counts.values())
    if ran != found:
        problems.append(f"total: ran {ran} tests, discovery found {found}")
    if expect_tests is not None and ran != expect_tests:
        problems.append(f"total: ran {ran} tests, expected {expect_tests}")
    if expect_skipped is not None and skipped != expect_skipped:
        problems.append(f"total: skipped {skipped} tests, expected {expect_skipped}")
    return problems


def parse_args(argv):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--start-dir", type=Path, default=HERE,
                    help="directory to discover in (default: this script's)")
    ap.add_argument("--pattern", default="test*.py")
    ap.add_argument("--workers", type=int, default=min(4, os.cpu_count() or 1))
    ap.add_argument("--module-timeout", type=int, default=900,
                    help="seconds before a module's process group is killed")
    ap.add_argument("--expect-tests", type=int)
    ap.add_argument("--expect-skipped", type=int)
    args = ap.parse_args(argv)
    if args.workers < 1 or args.module_timeout < 1:
        ap.error("--workers and --module-timeout must be at least 1")
    return args


def run_phases(runner, parallel, alone, workers, began, log):
    """Parallel phase on a pool, then each alone module by itself; None if interrupted."""
    results = []
    pool = ThreadPoolExecutor(max_workers=workers)
    try:
        try:
            results.extend(pool.map(runner.run, parallel))
        finally:
            pool.shutdown(wait=False, cancel_futures=True)
        phase1 = time.monotonic() - began
        print(f"-- parallel phase done in {phase1:.1f}s; alone phase", file=log, flush=True)
        for module in alone:
            results.append(runner.run(module))
    except KeyboardInterrupt:
        runner.stop_all()
        pool.shutdown(wait=True)
        print("FAILED: interrupted", file=log)
        return None
    return results


def report(counts, results, args, began, log):
    """Print failing modules' output and the totals; return the exit status."""
    for r in results:
        if r["status"] != "ok":
            print(f"\n===== {r['module']} ({r['status']}) =====\n{r['output']}", file=log)
    problems = check(counts, results, args.expect_tests, args.expect_skipped)
    ran = sum(r.get("ran", 0) for r in results)
    skipped = sum(r.get("skipped", 0) for r in results)
    print(f"\nRan {ran} tests in {len(results)} modules, skipped {skipped}, "
          f"wall {time.monotonic() - began:.1f}s", file=log)
    if problems:
        print("FAILED:\n  " + "\n  ".join(problems), file=log)
        return 1
    print("OK (same test count as the serial discover run)", file=log)
    return 0


def main(argv=None, log=sys.stdout, parallel_safe=None):
    args = parse_args(argv)
    start = args.start_dir.resolve()
    began = time.monotonic()
    try:
        counts = discover(start, args.pattern)
    except (Failed, subprocess.TimeoutExpired) as e:
        print(f"FAILED: {e}", file=log)
        return 1
    parallel, alone = plan(counts, parallel_safe)
    unclassified = [m for m in alone if m not in ALONE_ORDER]
    print(f"discovered {sum(counts.values())} tests in {len(counts)} modules; parallel "
          f"{len(parallel)} on {args.workers} workers, then {len(alone)} alone",
          file=log, flush=True)
    if unclassified:
        print(f"unclassified, run alone: {', '.join(unclassified)}", file=log, flush=True)
    runner = Runner(start, args.module_timeout, log)
    results = run_phases(runner, parallel, alone, args.workers, began, log)
    if results is None:
        return 1
    return report(counts, results, args, began, log)


if __name__ == "__main__":
    sys.exit(main())
