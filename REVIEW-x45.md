# Review round 1 for task x45

Reviewed: `origin/claude/t5-fill-guard-resumed-6ub19o` (22a3701) against
`origin/main` (ecf1aa8, merge base 0691f98). One commit. Host: `vm`
(cloud container).

```text
Review round 1 for task x45
Checks run:
- No `ask` CLI and no crap-check script in the cloud container, so `ask info`
  and crap-check were not run. Neither counts as a blocker. The criteria come
  from the task text in the review prompt.
- git diff origin/main...origin/claude/t5-fill-guard-resumed-6ub19o: 8 files,
  all under tools/lab/retained9p, docs/lab and README.md. No internal/fsservice,
  internal/normalnode or internal/daemoncli change. No v1/E2 golden or format
  change. No Go change, so the Go build, `-race` and crap-check do not apply.
- guest.py untouched: its sha256 is 2255a2e4…a328 on both main and the branch.
- controller.py changes only plan validation: OPTIONAL_PLAN_FIELDS,
  pinned_sources, validate, validate_shape -> validate_companion, plus new
  is_t5_run, request_limits, companion_record_shape and check_companion.
  Dispatch, request limits, state and output code are unchanged.
- python3 -m unittest test_companion test_fill_plan: 45 tests OK.
- python3 -m unittest discover (tools/lab/retained9p): 748 tests OK, 5 skipped.
- Red first: the branch's test_companion.py run against main's controller.py
  and fill_plan.py gives FAILED (errors=17). The commit message records the
  semantic red: a patched REQUEST_SECONDS_MAX was accepted ("Refused not
  raised").
- ruff, new findings compared with main: test_companion.py I001 (import order)
  and EXE001 (has a shebang but is not executable, like its sibling tests).
- Mutants (12 run; tests: test_companion, test_fill_plan, test_resume,
  test_diagnostic):
  KILLED: fd_attr comparison removed; request_limits comparison removed;
  diagnostic record allowed; is_t5_run always false; resumed run/plan check
  `or`->`and`; probe_sha256 not compared; `companion` allowed on other plans;
  writer allows a resumed plan; batch pre-publish record check removed;
  record not staged or rechecked on reopen.
  SURVIVED: M6, request_limits ignores dict/list constants; M12, float
  constants count as limits.
- Bypass probes (T5 plan with a matching record, then a controller constant
  patched or added before plan_snapshot):
  REFUSED: REQUEST_SECONDS_MAX turned into a float (drops out of the current
  set), a new per-case dict CASE_SECONDS, a new tuple T5_DEADLINES.
  ACCEPTED: a new T5_TIMEOUT=600 (int), a new T5_REQUEST_SECONDS_MAX=600.0
  (float), a new T5_BUDGET_MS, a changed KEEPALIVE_INTERVAL, a changed
  STREAM_LIMIT, a new bool FAST_DEADLINE.
- s45's actual form (branch claude/t5-deadline-timing-rules-w88zjy, 605ae73):
  integer constants T5_REQUEST_SECONDS_MAX = 2400 and T5_PLAN_SECONDS_MAX.
  Both match REQUEST_LIMIT_NAME, so the guard records and compares them.
  T5_CASE is a string and is correctly ignored.
- Cross-plan test (test_deferred_then_resumed_runs_t5_alone_and_unlocks_the_steps):
  the companion runs through the real state machine with T5 deferred, T1-T4
  released and all four lifecycle steps. The T5 plan then goes through `check`
  and `probe`, so validate -> check_companion and check_resumed run. Only T5
  is dispatched. check_step_order refuses before T5's release and opens after
  it, so n45 is confirmed.
- Function lengths, all under 50 lines: validate 24, check_companion 22,
  request_limits 17, batch 27, the longest test 30.
BLOCKING: none
NON-BLOCKING:
1. The request-limit name heuristic misses limits silently (see the ACCEPTED
   probes above). It catches s45's real deadline, but a later limit named
   *_TIMEOUT, *_MS, *_BUDGET or KEEPALIVE_*, any new float, or an inline
   literal in validate_request would pass unrecorded.
   controller.py:434-438 and zq3-run-plan.md ("so a later T5-only deadline is
   compared too") claim more than the rule guarantees.
   Firmer rule, safest first:
   (a) add `controller_sha256` to the record and refuse on any difference,
       the same whole-file rule that probe_sha256 applies to guest.py. This
       fails closed on harmless edits, but the sequence already lands every
       change before the companion fill (D45-1 step 1).
   (b) or keep the name rule and add a test that every module-level
       int/float/bool constant, including inside lists, tuples and dicts, is
       either in request_limits() or in an explicit NOT_REQUEST_LIMITS
       allowlist. A new constant then fails the suite until someone classifies
       it. Count floats as limits too.
2. Two surviving mutants: M6 (dict/list limits, which the comment and the doc
   name as covered) and M12 (floats ignored). Add one test each, for example
   patch a dict CASE_SECONDS and a float T5_REQUEST_SECONDS_MAX and expect a
   refusal once floats count.
3. Gap between fill and run, confirmed: the record is written at the companion
   plan's fill. The companion's run state records no controller digest or
   limits, and check/probe of the companion plan do not consult the record.
   So a controller.py changed between the companion's fill and its run is not
   detected. A later change (A at fill, B at run, B at the T5 run) refuses at
   the T5 fill, which is safe. Only A, then B, then A again passes wrongly.
   The commit message lists this gap, but D45-1 and zq3-run-plan.md mention
   only the reopen gap. Fix: have the companion's probe write
   request_limits() (or controller_sha256) into its run state and compare the
   T5 plan against the credited state as well, or at least document the gap
   in D45-1's Sequencing.
4. Scope note: a plan that resumes T1-T3 and dispatches T4 and T5 is not a
   "T5 run plan", so it needs no companion and its request limits are not
   compared. check_resumed still holds candidate, manifest, probe and fd_attr.
   This matches the task's definition, but the docs could say so.
5. fill_plan.py batch: if publishing the record fails after the plan was
   published, the plan exists without a record. Neither output is ever
   overwritten, so the operator must refill into new paths. Say so in the
   error or in the README.
6. Merge order with s45: both edit controller.py around the limit constants.
   s45 has already merged main. Tests use controller.request_limits()
   dynamically, so no pinned values need updating. Rerun test_companion after
   the second branch merges.
7. test_companion.py: sort the imports (ruff I001).
Verdict: PASS
```
