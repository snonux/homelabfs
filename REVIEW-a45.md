# Review round 1 for task a45

Reviewed `origin/main...origin/claude/a45-lab-tests-parallel-lsaixp`, one commit (94d9e18).
Host: `uname -n` = `vm` (cloud container, 4 CPUs, Python 3.13.18).
There is no `ask` CLI and no crap-check script in this cloud session. That
is not a blocker, and crap-check would not apply anyway: no Go code changed.

```text
Review round 1 for task a45
Checks run:
- git diff origin/main...origin/claude/a45-lab-tests-parallel-lsaixp: 4 files
  (tools/lab/run-tests-parallel.py, tools/lab/test_run_tests_parallel.py,
  docs/Test-automation.md, README.md). Nothing under internal/, no Go file,
  no golden or format file. Scope OK; serving path untouched.
- ruff check (both new files): All checks passed!
- Serial reference, python3 -B -m unittest discover -s tools/lab:
  Ran 703 tests, OK (skipped=25), 341.6 s.
- Parallel runner, run-tests-parallel.py --expect-tests 703 --expect-skipped 25,
  twice, after the serial run: both exit 0, 703 tests in 31 modules, skipped 25,
  wall 288.7 s and 291.0 s (parallel phase 116.7 s and 115.1 s). Same count
  and result as serial; about 15 % faster here.
- The test file includes test_run_tests_parallel; it passed in both runs (it
  runs in the serial and the parallel runs).
- 8 mutants of run-tests-parallel.py, run against the plan, parse, check and
  end-to-end tests in a scratch copy:
  KILLED   M4 unclassified modules sent to the parallel phase
  KILLED   M6 skipped count not read from a failing module's tail
  KILLED   M8 "run but not discovered" check removed
  SURVIVED M1 alone modules submitted to the worker pool with the parallel ones
  SURVIVED M2 child exit code ignored (an "OK" line alone counts as success)
  SURVIVED M3 process group not killed on timeout (a 600 s orphan was left
           behind; I killed it, it was in my scratch dir)
  SURVIVED M5 discovery exit code ignored (fails closed anyway: json.loads
           raises, uncaught, so the exit is 1)
  SURVIVED M7 "no unittest result" treated as ok with ran=0 (fails closed
           anyway, by the per-module count check)
- Function length: main() is 58 lines (run-tests-parallel.py:253-310); the
  others are under 50.
- crap-check, -race: not applicable (no Go). ask CLI: not available.

BLOCKING:
1. tools/lab/run-tests-parallel.py:59 (and :50). The "safe" set contains
   modules with real time bounds of 10 s or less whose expected outcome is
   success. That breaks the task's rule ("any bound of about 10 s or less must
   run alone", the c35 lesson) and the docs' claim
   (docs/Test-automation.md, a45 section: "every module with a real bound
   of a few seconds whose expected outcome is success" runs alone).
   - test_evidence_archive: SheetLines.setUp (test_evidence_archive.py:313)
     replaces the sheet's copy bound `timeout -k 10 300` with
     `timeout -k 1 3`, so every "ok" copy (ssh stand-in plus bsdtar) must
     finish in 3 s. Examples: the retry copy in
     test_a_copy_line_never_overwrites and test_a_hung_copy_is_bounded,
     which needs f3-evidence-2.tar to exist. Its session prelude also bounds
     `ck` (archive-check.py) at 10 s (:232), on lines that must succeed. The
     runner's comment "child bounds 60 s" is false.
   - test_sheet_pass_lines: its prelude defines
     `ck() { timeout -k 1 10 python3 ... }` (test_sheet_pass_lines.py:145).
     The sheet functions it runs call `ck` (sp, gateok,
     docs/lab/Run-sheet-passes.md:67,70), and those calls are expected to
     succeed. It runs next to the CPU-bound test_p10_dryrun for its whole
     23 s.
   How to see it: grep -n "timeout -k 1" tools/lab/test_evidence_archive.py
   tools/lab/test_sheet_pass_lines.py. The measurements did not exercise this:
   9 of 15 test_evidence_archive tests, including every 3 s-bound copy test,
   skip in the cloud container ("bsdtar (f3's tar) is not installed"). So the
   repeated green runs (the worker's and mine) never ran them in parallel.
   They do run where bsdtar exists. Fix: move both modules to ALONE_ORDER and
   extend test_timing_sensitive_modules_never_run_in_parallel. Or record a
   reasoned exception in the docs, but the task's rule says alone.
2. tools/lab/run-tests-parallel.py:282-291 and the test file. The central
   criterion, "timing-sensitive modules run alone afterwards", is not tested.
   Mutant M1 sends the alone modules to the 4-worker pool together with the
   parallel ones, and every test still passes. The code is correct today, but
   a regression would go unnoticed. How to see it: replace line 285 with
   `results.extend(pool.map(runner.run, parallel + alone)); alone = []` and
   run test_run_tests_parallel: OK. A test is needed: for example, alone-phase
   fixture modules that record their start and end times, asserting that none
   overlaps another module.

NON-BLOCKING:
- M2: add an end-to-end case where a module prints OK but exits non-zero
  (for example os._exit(3) from an atexit hook), so the
  `child.returncode == 0` guard is pinned.
- M3: test_module_timeout_kills_and_fails passes even if nothing is killed,
  and it then leaves a 600 s orphan. Assert that the child's process group is
  gone (for example, the hanging test writes its pid to a file, then
  os.kill(pid, 0) raises ProcessLookupError).
- M5/M7: these fail closed today only by accident (an uncaught
  JSONDecodeError, or the count check). Small cases with a module that prints
  nothing (sys.exit at import under -m) would pin "no unittest result".
- main() is 58 lines, over the 50-line limit. Split it, for example into
  run_phases() and report().
- The PARALLEL_SAFE header comment says "no real time bound under about 30 s
  whose expected outcome is success". But test_sheet_pass runs its helper with
  timeout=20 (test_sheet_pass.py:50), and its outcome is success. Align the
  comment with the docs' rule (10 s or less) or move the module.
- Docs gain claim: the "8-15 %" saving is stated honestly, with the reason
  (test_p10_dryrun about 135 s; the alone phase about 190 s). I measured about
  15 % (341.6 s serial vs about 290 s parallel). The serial command stays the
  reference and the final check in both README and docs; OK.
- Python 3.12+ exits 5 ("NO TESTS RAN") for a module with zero tests. Such a
  module would be reported as failed (fail closed, but with a confusing
  message). No such module exists now.

Verdict: BLOCKED
```
