# Review round 3 for tb5

Reviewed: `origin/b55-gate-prep` at `47591cd5` (hunks `41de9fee..f11dc9e2`, and `47591cd5`).
Offline only; no lab host was used. No reviewed file was changed.

## Checks run:

- My cases of rounds 1 and 2 (`tools/lab/zz_tb5_probe2.py`, `ZZTb5TwoTargets`): see the table.
- New probes: `tools/lab/zz_tb5_probe3.py`, `internal/daemoncli/zz_tb5_probe3_test.go`.
- The author's tests: runner 61 (all classes), evaluator, client and rehearsal 129,
  all OK.
- `bash -n` of the three changed scripts and `doc_index.py check`: clean. shellcheck is not
  installed here, so the author's "shellcheck clean" was not repeated.

| Case | Now |
|---|---|
| B4, B5, B7, B8, two targets in nodemount | still fixed |
| B1, B2, B6 | still fixed |
| C1: two crashes at the clean stop, then good repeats | G8 FAIL, exit 1 |
| C2: dry runs; `cleanup` without the journal | `RESULT DRY RUN ...`, exit 3; `RESULT STOP cleanup: still there: ...`, exit 1, no rollback sent. One case is left: D1 |
| C3: rehearsal with skips | `RESULT PASS WITH SKIPS: ...`, exit 4; skips are in `summary.json` |
| N5: memory stop during the check of G4 | INCONCLUSIVE |

### (a) The clean-stop rule: no false violation in the three cases asked

A real process with `main`'s signal handling, one client connected, five times each
(on Linux, not FreeBSD):

| Signals | Exit status |
|---|---|
| SIGTERM; SIGTERM twice at once; twice 2 ms apart | 0 |
| SIGUSR1 (authority lost), then SIGTERM, also at once and twice | 0 |
| SIGUSR2 (hold), then SIGTERM; SIGUSR2, SIGUSR1, SIGTERM | 0 |

- On f3 itself, window r8 shows `exit status 0` after the fail drill and after the hold
  drill (`docs/lab/results/20261223-nfs7-r8/W6.log:104,116`).
- `kill -9` and SIGQUIT are not judged by the rule: `stop` prints the status only of the
  lifetime that it ends itself, and none for refuse-all. G10 `stopped` passes with
  `exit status 0` followed by the stop of refuse-all. A memory stop that ends in SIGQUIT
  and refuse-all is INCONCLUSIVE.
- One case is left, see NON-BLOCKING 1.

### (b) Exit status 3

`run` and `prepare` are safe: a dry run of them never reports PINNED. `cleanup` is not, see
BLOCKING.

### (c) PASS WITH SKIPS

No script in the repository reads the rehearsal's exit status, RESULT line or
`summary.json`; the only reader is the person at the run sheet. All three places agree
there, a caller that wants 0 stops, a failure with skips stays `RESULT FAIL`, and
the precondition names exactly the four skips that are allowed.

## BLOCKING:

**D1. tb5, `tools/lab/guestgate.sh:403,790-794` and `docs/lab/Guest-gate-run.md:22-23`: a dry
`cleanup` that finds a mount cannot be told from a clean one by exit status or last line.**

The sheet says: 3 is "pinned (with `--apply`) or a dry run (without)", and "The RESULT line
decides". Without `--apply`, `cleanup` also returns 3 for PINNED, and `dry_end` then
prints its own RESULT line after `RESULT PINNED`:

| `cleanup` without `--apply` | Exit | Last line |
|---|---|---|
| nothing mounted | 3 | `RESULT DRY RUN cleanup: nothing was changed or tested` |
| a mount is left | 3 | the same |

So a caller that follows the sheet takes "Rocky must not be stopped" for a normal
preview. A person sees it only in the line above the last one. It is step 6 of the sheet,
and also contradicts `dry_end`'s comment ("keeps its code").

- How to see it: `python3 -B tools/lab/zz_tb5_probe3.py Three`.
- How bad: nothing is changed, and `cleanup --apply` then refuses with PINNED. It is no
  way to a wrong PASS of a gate. It blocks because the sheet's rule is false for this case.
- Proposal: without `--apply`, a found mount ends with exit 1 and a last line that names it,
  for example `RESULT DRY RUN cleanup: a mount is left (PINNED); nothing was changed`. One
  test, and one sentence in the sheet. The review of that hunk is enough; no full round.

## NON-BLOCKING:

1. `guestgate_eval.py:290`: after a memory stop, a daemon that needs more than 15 s to end
   is a FAIL, and a FAIL is final for the gate. `Guest-gate.md:179` says that a memory stop
   is INCONCLUSIVE "also if the daemon hangs after it"; line 40 says FAIL. A daemon that
   swaps can be that slow. Proposal: a gap, not a violation, if a workload of the attempt has
   `phase-c`. It errs to the safe side. To see it: `zz_tb5_probe3.py Stops`.
2. `Guest-gate-run.md:22`: the exit codes are those of `guestgate.sh`. Step 7 runs
   `guestgate_eval.py`, where 3 is INCONCLUSIVE. One word in the sheet would do.
3. `guestgate-rehearse.sh:28-29`: "0 only if nothing was skipped", but `--dry-run` ends with
   `RESULT DRY-RUN (nothing started, nothing mounted)` and exit 0. The line is clear; the
   status is not that of `guestgate.sh`'s dry runs.

## Verdict at `47591cd5`: BLOCKED

Only by D1. C1, C2 (apart from D1), C3 and the memory stop of N5 are fixed.

# Follow-up: commit `8af1580d` only (head `e7ec034e`)

## Checks run:

`zz_tb5_probe3.py Loss Stops Three` on that tree; the author's runner classes `Order`,
`Pinned` and `Plan` (20 tests), evaluator and rehearsal (107 tests): all OK. The other runner
classes, the client and the Go tests were not repeated. No lab host.

- **D1 is fixed** (`guestgate.sh:789-805`). With a mount left, dry `cleanup` and dry
  `run --gate G1` end with exit 1 and `RESULT DRY RUN ...: PINNED, a mount is left: PATH; ...`.
  Without one: exit 3 and the normal line. Mounts that cannot be read count as pinned, exit 1.
  Nothing is written on f3 or as `PINNED.md`. The sheet agrees.
- **Can a real loss of data now end INCONCLUSIVE? Not through the driver.** Only the rule
  on the late end was changed; no rule on data was. A memory stop, a late end and lost or
  changed data together are still a FAIL in G3, G8, G9 and G10, whichever stop was late, and
  in G4 with a late last stop. A bad exit status stays a FAIL too. The one exception is
  NON-BLOCKING 1.
  As before, an attempt that ends before its read-back shows nothing about its data; it is
  INCONCLUSIVE, never a PASS, and its volume is marked failed and kept.
- **The rehearsal's `--dry-run`**: exit 3 with `RESULT DRY-RUN (...)`; wrong settings still give
  `RESULT FAIL (settings)`, exit 1. Header and sheet agree. No script calls it.
- My three NON-BLOCKING points above are done.

## BLOCKING: none

## NON-BLOCKING:

1. `guestgate_eval.py`, `g4`: `restarted(a)` is not called through `a.part`. With a memory stop
   and a late end in `restart.txt`, its gap ends `g4` before `check.out` is judged, so a loss
   shown there gives INCONCLUSIVE (my probe, with evidence made by hand). The driver cannot
   write that: `g4_fill` returns after a memory stop in `fill`, and after a late restart, so
   there is no `check.out`. `a.part(restarted, a)`, as in G8 and G9, would close it.

## Verdict: PASS
