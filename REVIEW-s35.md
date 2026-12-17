# Review round 1 for task s35

Reviewed: `origin/claude/s35-transport-monotonic-5iacwa` (head `73ec9f0`), one commit
on top of `origin/main` (`8402c45`, the merge base). Reviewer host: `uname -n` = `vm`
(cloud container, no lab access).

```text
Review round 1 for task s35
Checks run:
- git diff origin/main...origin/claude/s35-transport-monotonic-5iacwa: 5 files
  (README.md, docs/lab/zq3-run-plan.md, tools/lab/retained9p/README.md,
  controller.py, test_controller_transport.py). No Go, no internal/fsservice,
  internal/normalnode or internal/daemoncli, no golden/format, no fill files,
  pins.json or docs/lab/results: OK.
- `ask info s35`: not available in the cloud (no ask CLI); the task text in the
  brief was used as the criteria. crap-check.sh: not available and not
  applicable (no Go changed); -race: not applicable (Python only).
- python3 -B -m unittest test_controller_transport (retained9p): 22 OK.
- python3 -B -m unittest discover in tools/lab/retained9p: 727 OK, 5 skipped.
- python3 -B -m unittest discover in tools/lab (serially, after the above):
  693 OK, 25 skipped.
- Red first: test_controller_transport against origin/main's controller.py:
  FAILED (errors=8, KeyError on the new fields). Matches the commit's
  "Red first:" line.
- Mutants (each applied alone to controller.py, test_controller_transport run):
  M1 guest_monotonic_ns returns the whole event ............ KILLED
  M2 copies release_token when present ...................... KILLED
  M3 returns the stamp unvalidated .......................... KILLED
  M4 drops the >= 0 check ................................... KILLED
  M5 isinstance (lets True through) ......................... KILLED
  M6 > 0 instead of >= 0 .................................... SURVIVED
  M7 keeps an older failure time on an unstamped failure .... KILLED
  M8 swaps the two absent reasons ........................... KILLED
  M9 writes the failed reply's time as the failure's ........ KILLED
  M10 monotonic_ns_absent always {} ......................... KILLED
- Readers of transport.json: grep of tools/ and docs/. rehearsal.py loads it
  and reads only outcome/returncode via .get; correlate.py's "transport" is a
  different evidence object and never reads transport.json; tests read the
  file via the token-scanning `evidence` helper. All still pass.
BLOCKING: none
NON-BLOCKING:
- test_controller_transport.py: no test pins monotonic_ns == 0 as valid
  (mutant M6, `> 0`, survives). CLOCK_MONOTONIC 0 is practically impossible on
  a booted guest, so this is cosmetic; a one-line subTest with 0 would pin the
  documented "non-negative" contract.
- test_absent_or_invalid_monotonic_ns_is_null_with_a_reason names each subcase
  folder from abs(hash(str(bad))); stable within a run, but a plain index
  (enumerate) is clearer.
Verdict: PASS
```

## Focus points

**Token safety.** The only values written are `guest_monotonic_ns(event)`, which
returns `stamp` only when `type(stamp) is int and stamp >= 0`, else `None`, and
`monotonic_absent()`, whose values are two module constants formatted with the
constant kind words `failure` / `failed reply`; no event data reaches a reason
string. The existing projections (`last_failure`, `last_failed_reply`,
`last_progress`) are unchanged, since `monotonic_ns` was not added to
`PROGRESS_FIELDS`. The error path (`write_evidence` on a failure) calls the same
`evidence()` with no other source. Mutants copying the whole reply (M1), the
token (M2) or an unvalidated stamp (M3, killed by the token-string subcase) are
all killed by the `evidence` helper's token-shaped scan and the exact equality
assertions. A reply carrying `release_token`, `token`, a token in `detail` and in
a nested `args` is tested and does not leak.

**Reset to null on a later unstamped event.** This is the right default. Each
`*_monotonic_ns` is paired with the projection kept beside it
(`last_failure`, `last_failed_reply`), and Phase 11 computes the errno's guest
wall time as `last_failure.wall_ns - (last_failure_monotonic_ns -
last_failed_reply_monotonic_ns)`. Keeping an older failure's stamp next to a
newer failure's `wall_ns` would make that arithmetic silently mix two events and
produce a confident, wrong alignment against a recall. A null with the reason
`event carried no non-negative integer monotonic_ns` sends the operator to the
documented fallback ("at or before `last_failure.wall_ns`, unknown margin").
The earlier failure is not "hidden" by the time alone: its projection was
already overwritten by the later one before s35, so nothing an operator could
see is lost. In practice guest.py's `emit` always stamps `monotonic_ns` and
emits one `failure` event, so the case is defensive. M7 confirms a test pins it.

**Additive schema, version unchanged.** Three new top-level keys
(`last_failure_monotonic_ns`, `last_failed_reply_monotonic_ns`,
`monotonic_ns_absent`); no key removed, renamed or retyped, and the existing
projections are byte-for-byte the same. All readers use dict access on keys they
already knew, so keeping `homelabfs-retained9p-transport/1` is justified, and it
is consistent with how R34-1 added `last_failure` / `last_failed_reply` under
the same version.

**Docs.** Phase 11 (errno timing note at line ~2494 and step 1 at ~2553), the
retained9p README and README Current status name the right fields, the right
types (non-negative int or null), the right reasons (`no failure event`,
`no failed reply event`, `event carried no non-negative integer monotonic_ns`),
and `{}` when both are stamped, all matching the code. The arithmetic is valid:
both stamps are the same guest `CLOCK_MONOTONIC` within one dispatch, and
guest.py's failure event does carry `wall_ns` (`time.time_ns()`). The fallback
for fills pinning an older controller.py (r38 to r40, d45) is stated. The test
docstring's "about 8.4 s" agrees with the run plan's r37 note.

**Merge timing.** The branch touches no fill file, no `pins.json` and nothing
under `docs/lab/results`. It does move `controller.py`'s digest, so it must be
merged only after the d45 window, as the commit and README say.

**Code quality.** New/changed functions are short (`guest_monotonic_ns` 2
lines, `monotonic_absent` 7, `Progress.line` about 22); comments are true. No new
line exceeds the file's existing longest lines.
