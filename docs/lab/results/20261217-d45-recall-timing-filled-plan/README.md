# d45 recall-timing diagnostic: filled run inputs (zq3-d45-1, 2026-12-17)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[D45 plan](../../D45-recall-timing-plan.md) · [Run plan](../../zq3-run-plan.md) ·
[Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r40 fill](../20261216-zq3-r40-filled-plan/README.md) ·
[zq3-r40 record](../20261216-zq3-r40/README.md)

These are the run inputs for **d45, the recall-timing diagnostic** (run ID
`zq3-d45-1`; `argv.py` and `host.py` accept only `zq3-…` IDs). It is
**not a zq3 run**: T1-T4 as zq3-r40 ran them, then one
`controller.py diagnose --name mapped-dirty-16` after T4's release (h45),
then Phase 11 and 12. **The diagnostic never counts as T5 or as a zq3
pass**; T5 `mapped-pressure` stays deferred. **T6, T7, T8 and T9-T11 are
"not in scope of this run"**: the sheet has no line for them, no `next`
after T4 and no `lifecycle` line. **The high-water mark stays zq3-r40's**
(T1-T4, T6-T10 and T11 host-exchange, weaker, in one run).

The fill is zq3-r40's reviewed fill (Fable round 1 GO AFTER B1/B2, round 2
GO-READY; zq3-r40 ran every block with it) with the smallest change for
d45, made on the workstation from the **provisional pin commit
`d1f6edde1ae3b625a7db768cbe3a30cfa04966ca`** (`main` with h45 merged).

**The candidate is j45's, and j45 is not pinned yet.** Every candidate
value is a `PENDING-J45-<NAME>` placeholder ([Pins pending
j45](#pins-pending-j45)). `bin/pending-check.py` (Phase 0's first line)
refuses the fill while one is left, and the checkers refuse placeholders
([Checks](#checks)). **This fill is not runnable until the refill.**

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was read-only, through f3 with the pinned host keys: the
facts at 2026-12-17 06:40:42Z (`facts/STAMP` `20261217T064042Z`), with one
read-only iormesh check (clean, exit 0), the Rocky disk check, the hold
scripts' SHA256, podman's lists and the new glibc/Go batch; and one
run-day comparison at 07:23Z (rc 0). No VM was started or stopped; no
module, swap, mount, stage, signature, memgate or guard changed. The
staged files and preserved containers of zq3-r35 to zq3-r40, the f2 sink,
iormesh and j45's run root were not touched (j45's run root: only its
top-level names were listed once). No key file was opened, no
`operator/` content was read, and no `stdout.log` was read.

| | |
|---|---|
| Steps that run, in order | T1, T2, T3, T4 (each with its post-release timing reads), then the diagnostic `mapped-dirty-16` (one OBSERVE before, one after, then the reads), then Phase 11 and 12, then the offline join |
| Not in scope | T5 (deferred), T6, T7, T8, T9, T10, T11 |
| Family mode | **live, `LiveFamilies` 92** (tx4), unchanged |
| Candidate | **j45's** (daemon, exporter and guest kernel rebuilt from `80288f37`): `PENDING-J45-MANIFEST` |
| Volume | **new**: `PENDING-J45-SESSION0`/`-SESSION1` and the volume come from the refill's bundle (lv4) |
| Run timing | **2026-12-17 (Phase 5 by 21:25 UTC) or later** (facts of 2026-12-17 06:40:42Z; dnf #82); a later day needs the [run-day refresh](#run-day-refresh) |
| High-water mark | **unchanged: zq3-r40's** |

## What changed since zq3-r40

Each item is in the sheet's header list "What d45 changes against
zq3-r40" and in the lines named here (line numbers of this
`run-sheet.md`).

1. **New candidate parts** (j45). The daemon's digest in the guard argv
   (`guard/guard-argv.json`), the bootstrap plan, Phase 4 step 1a's
   observer check (`sh/p4-observer.py`) and `hpin`; the exporter's pin in
   the spec, runtime config, argv record and `argv.py`; the kernel's
   build ID and release in Phases 3 and 9 and the kernel plan; the batch
   plan's `candidate_manifest_sha256` and `controller.py`'s `FD_ATTR`;
   the window build's `controlledruntime.test` and `fdescfs-namespace`.
   All are placeholders now. c45's **LedgerSchema 4** (OBSERVE's
   `controller.recall_timings`) is read only by the offline join; **6z4's
   normalnode wiring is in the daemon and off** (the runtime config
   enables none of it).
2. **Pre-window checks (plan section 6).**
   - **6.2**, the exporter file right after READY: Phase 8 block 4b,
     `xread p8-ready` (line 5104): 32768 bytes, header and end
     generation equal.
   - **6.1**, the guest file in Phase 9: `gread p9 --first` (line 5181)
     after `xread p9` (line 5180): `0400 root root`, `records=N` equal in
     header and end line, `failed=0`, N ≥ 10. **The pass rule is
     `sh/d45-timing.py`'s `pass_6_1`.** **A miss is never a stop:** the
     run goes on, the miss is a finding against f45, and the join takes
     the plan's "Without f45" branch (`f45: false`, stage C+D as one
     stage).
   - **6.5**, Rocky's update of 2026-12-17: the facts carry dnf #82
     (glibc 2.34-290.el9_9.2 → .3, golang 1.27.4 → 1.27.5; no kernel,
     python3, podman or crun; `needs-restarting -r` rc 1 for glibc), and
     Phase 12 adds `rpm -q glibc golang` and `needs-restarting -r`
     (line 6428, `p12-glibc-golang.txt`; expected the two NEVRAs and
     rc 0 after the window's reboots).
3. **The extra reads.** `session.sh`'s new `xread LABEL` and `gread LABEL
   [--first]`, only at quiet points (no recall open): Phase 8 after READY,
   Phase 9, after each case's post-release OBSERVE (`xread tN`, `gread tN`
   from line 5908), after the diagnostic's after OBSERVE, and in Phase 11
   after the runtime's SIGTERM (step 4c, `xread p11-after-sigterm`,
   `gread p11-last`, line 6265) and after the bhyve child is gone (step
   6a, `xread p11-final`, line 6272).
   - `xread`: one f3 session under `timeout -k 5 15`, f3 `date` and the
     f3 CLOCK_REALTIME µs before and after one `dd bs=32k count=1` read,
     the workstation clock before and after the session (`.local`, the
     join's clock bracket); one re-read only on a generation mismatch.
   - `gread`: one Rocky root session under `timeout -k 5 45`, `chronyc
     tracking` before and after the one `cat` (the guest's skew), the f3
     clock right after (the read's end bound).
   - Each copy is saved by `sh/d45-timing.py` as a new 0600 file whose
     name carries its SHA-256 (`$E/timing/exporter-LABEL-TRY-<sha>.txt`,
     `guest-LABEL-<sha>.txt`). **Phase 11's tar copy is never used**
     (f45: equal generations in a tar copy do not prove an intact copy).
   - Tool timeouts: `xread` at least 60 s, `gread` at least 90 s (rules).
4. **The diagnostic step** (Phase-10 block 7, line 6093): `gbudget diag`
   (h45: 425 s, charged alone, latest start launch + 2875 s, a STOP names
   phase11), `obs $RT obs-diag-before`, `$CTL diagnose --output $OUT
   --sha256 $B --name mapped-dirty-16` (line 6095), the workstation clock
   at its end (`diag-end-local.txt`), the after OBSERVE (`obsfile
   obs-diag-after`), `xread diag`, `gread diag`, the status lines
   (`diagnostic` state `completed`, `zq3_counts` False, `deferred`
   mapped-pressure, `syscall_batch_success` True) and a count-only token
   grep of the step's `stdout.log`. The batch template carries the plan
   key `diagnostic` (name `mapped-dirty-16`, a printable reason) with
   `mapped-pressure` deferred. There is no T6-T11 line.
5. **Rocky's 2026-12-17 update.** dnf #82 is in Phase 1's facts and in
   `sh/n1-gate.py`'s `FACTS_TOP` (82, "2026-12-17 00:55"); the nightly
   gate says GO on it (`scratch/gate-tests.py`, 31 checks ALL-OK).
   **The T7 pod lines are dropped**: Phase 3's pod manifest, build and
   preflight (`PM=skip`, line 3682), the rehearsal's pod leg (`p5ok
   select` needs five passes), T7 and its waits. `pod_fixture.py` pins
   Python's closure including `libc.so.6`, which #82 replaced; T7 is not
   in scope, so nothing is re-pinned for it. **No pin depends on Rocky's
   Go** (the grep in [Checks](#checks)).
6. **zq3-r40's lines unchanged otherwise.** **OD-1 fixed:** the Phase 8
   `L` line now persists `L` into `vars.env` itself (line 5084:
   `L=$(…) && printf '%s=%q\n' L "$L" >> $D/vars.env; echo "$L"`). Long
   lines keep the rules' `nohup`-and-poll form (zq3-r40 review B2),
   `diagnose` included.
7. **The join after the window** (section "After the window: the d45
   join", line 6525): `bin/d45-join-inputs.py` builds the
   `homelabfs-d45-recall-timing-inputs/1` manifest from `$E` (line 6544),
   then h45's `recall_timing_join.py --inputs … --inputs-sha256 …
   --record $E/d45-join.json --table $E/d45-join.txt` (line 6545). Both
   write new files only (`O_EXCL`, 0600). Offline, workstation only.

Smaller carried changes: the Phase 0 list pins `bin/pending-check.py`,
`bin/p10-dryrun-d45.py`, `bin/d45-join-inputs.py` and
`recall_timing_join.py`; the Phase 10 dry run is `bin/p10-dryrun-d45.py`
(below); Phase 11's ETIMEDOUT scan reads only the release logs; the run
log template has d45's lines (T6-T11 one line, "not in scope of this
run"); the run-day items list only what applies to d45; the Phase 1 pod
runtime check stays as the package hold's check.

## Pins pending j45

Each name below is used as `PENDING-J45-<NAME>` in the fill. The refill
replaces every one with the value its generator computes, then reruns
every check. `bin/pending-check.py $D` lists the lines left (125 now).

| Name | What | Generator at the refill |
|---|---|---|
| MANIFEST | j45's package `manifest.json` SHA256 (batch `candidate_manifest_sha256`, `FD_ATTR`, bootstrap `fd_attr_candidate_sha256`) | j45's report; `scratch/make-kernel-plan.sh`, `scratch/check-plans.sh` |
| DAEMON | j45's daemon `freebsd/hfs-controlled-runtime` | j45's package; `derive-templates.py` (guard argv), `sh/p4-observer.py` |
| EXPORTER | j45's exporter `freebsd/bhyve` | j45's package; `scratch/make-spec.py` (fifth argument) |
| BZIMAGE | j45's `linux/bzImage` | j45's package; `scratch/make-kernel-plan.sh` |
| KERNEL-BUILD-ID | j45's guest kernel GNU build ID | j45's package |
| KERNEL-RELEASE | j45's guest kernel release | j45's package; the bootstrap template |
| KERNEL-PLAN | `kernel/rocky-kernel-plan.json` | `scratch/make-kernel-plan.sh` |
| ROCKY-KERNEL | `rocky_kernel.py` at the new pin commit (ADMITTED j45) | the pin commit with j45's admission |
| CONTROLLER-PY | `controller.py` at the new pin commit (`FD_ATTR` j45) | the pin commit with j45's admission |
| ARGV-PY | `directlaunch/argv.py` at the new pin commit (exporter pin) | the pin commit with j45's admission |
| CONTROLLEDRUNTIME-TEST | j45's window build `controlledruntime.test` | `scratch/window-pins.sh` |
| FDESCFS-NAMESPACE | j45's window build `fdescfs-namespace` | `scratch/window-pins.sh` |
| WINDOW-PINS | `fdescfs-pins/pins.json` | `scratch/window-pins.sh` |
| SESSION0, SESSION1 | the new enrollment's sessions | `scratch/make-bundle.sh` |
| RUNTIME-CONFIG | `bundle/runtime-config.json` | `scratch/make-bundle.sh` |
| VOLUME-INIT | `bundle/volume-init.json` (fresh volume) | `scratch/make-bundle.sh` |
| REQUEST-TEMPLATE | the bundle's request template | `scratch/make-bundle.sh` |
| ARGV-RECORD | `argv/bhyve-argv.json` | `scratch/make-argv.sh` |
| BOOTSTRAP-PLAN | the filled bootstrap plan | `fill_plan.py bootstrap` in `scratch/check-plans.sh` |
| F3-STAGE-TAR, ROCKY-STAGE-TAR | the two staging tarballs | `build-stage.sh` after `scratch/set-stage-pins.py`; `scratch/verify-stage.sh` |
| G45 | whether the candidate carries g45 (`true` for j45) | j45's report |

`build-stage.sh` still carries zq3-r40's 35 `put` pins until
`scratch/set-stage-pins.py` sets each from its j45 source; a `put` of
another file stops with "pin mismatch", so it fails closed. Then
`scratch/make-pins-d45.py` writes `pins.json` again, the sheet is
generated again (`scratch/sheet/make-sheet-d45.py`: the placeholders
become values in one table) and `session.sh` again
(`scratch/make-session-d45.py`).

**Checks that wait for j45** (they need the filled bundle, plans or
stage): `fill-helper-pins.py requests` (needs
`controller/batch-plan.SYNTHETIC-shapecheck.json`); `p10-dryrun-d45.py`
on the real fill (it ran on a trial copy with a synthetic plan, below);
the controller and bootstrap positives and their negatives; the argv
record's `verify` and `check-argv`; the kernel plan and its negatives;
the window pins and synthetic fills; the stage build, its verification
and the Phase 0 `sha256sum -c` list; `pending-check` rc 0; `cmp` of the
refilled private and public copies. Every check below is rerun at the
refill.

## Decisions (the safe default each time; recorded on d45)

- **Run ID `zq3-d45-1`** (`argv.py`/`host.py` accept only `zq3-…`); guard
  root `/var/tmp/hfs-20261217-zq3d45-fdq`, `R=/var/tmp/hfs-validation-xz3/zq3-d45-1`,
  `G=/var/tmp/hfs-zq3-zq3-d45-1`.
- **No guard-budget change for the T1-T4 reads.** Each case's two reads
  take up to about 100 s (15 s + 45 s timeouts, two sessions) inside the
  case's own slack; the worst case spends up to about 60 s of the reserve
  (open risk 5). h45's `diag` row (425 s) already charges the
  diagnostic's two reads.
- **The T7 pod lines are dropped and `PM=skip`.** The Phase 1 pod-runtime
  check stays: it is the package hold's check. The stage tarball still
  carries zq3-r40's pod sources; nothing runs them.
- **The Phase 0 `requests` line stays** although Phase 8 no longer runs
  `p10-requests.py`: `check` and `requests` are one pair in the doc.
- **The p10 dry run is a wrapper in `bin/`** (`p10-dryrun-d45.py`): the
  committed `p10-dryrun.py` requires T6-T11 and is unchanged; the wrapper
  loads it from `$S`, replaces the post-T4 part with the diagnostic step,
  answers the diagnostic dispatch in h45's unit-test shape, synthesises
  f45 files for every read, runs every other read line of the sheet, and
  refuses any `next`, `lifecycle`, T6-T10 gate or pod line after T4.
- **`pending-check` is in `bin/`** and runs first in Phase 0.
- **Phase 11's ETIMEDOUT scan** reads only the release logs (no lifecycle
  or T6-T8 file exists).
- **The join's inputs** (`bin/d45-join-inputs.py`): every saved OBSERVE
  is one read, in sequence order, labelled by its file name; the timing
  copies attach to the OBSERVE taken right before them (p9, tN's
  post-release, diag's after). Phase 8's and Phase 11's reads have no
  OBSERVE of their own and are not join reads. Workstation windows map to
  f3 time with the offset that the `xread` sessions bracket, **widened,
  never narrowed**; the step's end uses the **lower** offset bound (an
  earlier end only makes the join's clock check stricter).
- **`f45` is true only if both 6.1 and 6.2 passed**; otherwise false
  ("Without f45"). **`g45` is a candidate fact** (`--g45`, true for j45:
  `PENDING-J45-G45` until pinned).
- **The step is null** unless the controller's state has the diagnostic
  entry and its `stdout.log` holds no `release_token` and no
  `payload-retained` (the builder counts bytes and never prints them),
  with both step OBSERVEs and the diag guest read present.
- **The join is evidence, never a gate**: its record says diagnostic,
  not acceptance; `controller.py` and `correlate.py` never read it.

## Checks

All on the workstation, Python with `-B`, heavy steps in `systemd-run
--user --scope -p MemoryMax=2G -p MemorySwapMax=0` after a MemAvailable
check (about 25 GiB available each time).

| Check | Result |
|---|---|
| `bin/pending-check.py $D` | **rc 3, STOP, 125 lines** (the placeholders, as intended); on a clean copy rc 0 "none"; a placeholder in `sh/` or a missing `README.md` rc 3 |
| Placeholder refusals (`scratch/placeholder-negatives.out`) | `controller.py check` on the batch template rc 1 "exact candidate manifest digest required"; `bootstrap.py check` on the bootstrap template rc 2 "fd_attr_candidate_sha256: SHA256 hex"; `sha256sum -c` on a placeholder line rc 1 "no properly formatted checksum lines"; `make-spec.py` with a placeholder exporter rc 1, no spec written |
| `f3-csh-lint.py run-sheet.md session.sh` | rc 0, no finding |
| text3 (`unshare -rn python3 -B scratch/text3-tests.py`) | 15 tests OK (d45 port: T9's ARM/CALL tests replaced by the no-T9 and diagnostic-status tests; `xread`/`gread` stubbed as host calls) |
| text4 (`scratch/text4-tests.py`) | 12 tests OK |
| step 8 (`scratch/step8-sheet-d45.py`) | rc 0; restore places 6, ungated 0 |
| `scratch/gate-tests.py` (n1-gate on #82) | ALL-OK, 31 checks |
| `scratch/budget-tests.py` (guard-budget with `diag`) | ALL-OK, 62 checks; `diag` latest start + 2875, STOP then phase11, charges 425 alone; GO at zq3-r40's T4 end (+ 1234) |
| `fill-helper-pins.py check $D` | rc 0, 26 helpers, 3 pins, 0 findings |
| `fill-helper-pins.py requests` | **waits for j45** (synthetic plan) |
| `bin/p10-dryrun-d45.py` on a trial copy (synthetic plan, zero IDs) | rc 0, `pass` true, `findings` [], 14 post-T4 lines; all 9 `xread` and 7 `gread` labels ran usable; negative: an added `$CTL next` after T4 gives rc 1 with two findings |
| `scratch/join-inputs-tests.py` (builder against h45's join) | 5 tests OK: a full run joins with a step (rc 0, 0600 record); a token in the step log gives step null; a missed 6.1 gives `f45` false; no `xread` bracket refuses; an existing output refuses |
| `scratch/d45-timing-tests.py` | 15 cases, 0 failures |
| `scratch/runday-compare.sh` + `runday-diff.py` (07:23Z) | rc 0: 0 CHECK lines, all 10 verdicts OK (#82, stamp 2026-12-17, boot `c8b44230-…`, PID 60974, ids 34/35, holds, no zq3-d45-1 container, glibc .3 and golang 1.27.5, swap 0) |
| Rocky Go grep (`scratch/rocky-go-grep.out`) | **no pin depends on Rocky's Go**: every `go1.27.4` names the workstation toolchain (signer, prep, the daemon's history); the only Rocky `golang` line is Phase 12's `rpm -q` |
| retained9p unittests (snapshot `d1f6edde`) | 722 tests OK (1 skipped) |
| tools/lab unittests (snapshot `d1f6edde`) | 693 tests, 692 OK (4 skipped); the one error is `test_fill_delta`'s git check (the snapshot is a `git archive`, not a checkout); `test_fill_delta` in the worktree at the same commit: 27 tests OK |
| `cmp` private and public | all identical (`scratch/cmp-public.py`) |

## Open risks

1. **f45's guest file has never been read on a real boot.** 6.1 is the
   first time; a miss is a finding and the "Without f45" branch, never a
   stop.
2. **j45's kernel and exporter have never booted** on the lab, and j45's
   daemon has never run there: Phase 4 step 1a qualifies the daemon first;
   READY or `usable` failing is a finding against the new candidate.
3. **LedgerSchema 4's first lab use** (c45): OBSERVE replies carry
   `controller.recall_timings`; only the offline join reads it.
4. **6z4's normalnode wiring is in the daemon but off**; nothing in the
   runtime config enables it.
5. **The T1-T4 reads use the cases' slack.** Up to about 100 s per case
   against about 90 s of measured slack (zq3-r40's timeline: T4 released
   at about + 1234 s against the diagnostic's latest start + 2875 s); the
   guard's reserve absorbs at most about 60 s, and `gbudget diag` stops
   the step if the reads ran long.
6. **The join builder has run only on h45's synthetic scenario**, never on
   real evidence; its decisions are conservative (widened windows, lower
   end bound, step null on any doubt).
7. **Rocky's `/home` is 97 % full** (5.2 GB free); the run writes under
   `/var/tmp` and `/root` on `/` (45.7 GB free), as zq3-r40 did.
8. **The pin commit is provisional**: the refill moves it to the commit
   with j45's admission and reruns every check.

## Reviewer checklist

- The sheet runs no T6-T11, `next` after T4 or `lifecycle` line
  (`bin/p10-dryrun-d45.py`'s FORBIDDEN check; grep `--step`, `$CTL next`).
- The diagnostic block (Phase-10 block 7) matches the plan's order:
  `gbudget diag`, before OBSERVE, `diagnose`, end stamp, after OBSERVE,
  `xread diag`, `gread diag`, status lines, token count.
- Each `xread`/`gread` stands only at a quiet point; none in a case's
  open window; Phase 11's after the SIGTERM; the tar copy never used.
- A 6.1 or 6.2 miss is never a stop anywhere in the sheet.
- The L line persists `L` (OD-1).
- No pin depends on Rocky's Go; dnf #82 is expected everywhere.
- Every `PENDING-J45-<NAME>` is listed above with its generator, and
  `pending-check` refuses the fill.
- The join builder's decisions are the safe side; it reads no
  `stdout.log` content beyond a byte count.
- The private fill's hits for zq3-r40/r39 are history ([Grep
  accounting](#grep-accounting)).

## Grep accounting

Grep over the private fill (excluding `snapshot/` and `scratch/`, never
`operator/`) for `zq3-r40`, `r40`, zq3-r40's volume `864d5558` and
sessions `8bb5c73c`/`4c26d8e4`, the r39 candidate (`9cd7f951`,
`597d6ad7`, `04b09fb2`, `4be8a0b9`) and `zq3-r39`:
- **zq3-r40's volume and sessions: no hit.**
- `run-sheet.md`: 99 `r40` and 38 `zq3-r39` hits, and 21 r39-candidate
  hits. In the carried history (Execution notes to N1, lines 619-2668)
  and the kept review notes they are history; outside it each names what
  zq3-r40 did (its restore, modules, leftovers, the qualified daemon, the
  comparison facts) or what d45 keeps from it. None is an executable
  value of this run (`make-sheet-d45.py --review`, 274 lines read).
- `session.sh` (7), `derive-templates.py` (7), `sh/n1-gate.py` (5),
  `sh/p0b-swap.py`, `sh/p1-f3.sh`, `sh/p4-observer.py`,
  `sh/p5-recheck.py`, `sh/recalls.py`, `sh/p10-t9-quiesced.py`: comments
  naming zq3-r40/zq3-r39 as the source or history; `derive-templates.py`
  reads zq3-r40's templates as its source.
- `build-stage.sh`: zq3-r40's header text and its 35 `put` pins (five
  are the r39 candidate's): set from j45's sources by
  `scratch/set-stage-pins.py` at the refill; until then a `put` fails
  closed.
- `facts/`: zq3-r40's restore and leftovers as Rocky reports them
  (`rocky-phase1`, `rocky-disk`, `rocky-podman-r38-r40-names`).
- `pins.json`: the high-water mark (zq3-r40's) and a facts file name.

## Run-day refresh

The facts are of 2026-12-17 06:40Z. **The run is on 2026-12-17 (Phase 5
by 21:25 UTC) or later.** Rocky's `dnf-automatic` runs every night at
22:55 UTC (the t35 hold keeps `kernel*`, `podman*` and `crun*`; glibc and
golang are not held, so #82 went in). A run on a later day has at least
one nightly run between these facts and the run, and the newest
transaction may then be #83 or later. Do not rely on the nightly run
having found nothing: the run day compares, quickly and by script.

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat <pin commit> <main> -- tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window`:
   it must be empty or show tests and docs only.
3. **Read-only facts, for comparison only,** against the fill's facts.
   Save them outside `$E`. They are never Phase 1 records, so no `p1begin`
   and no `memgate`.
4. **Any update or new fill that a difference needs, then its review**
   (below). With no difference, there is nothing to do here.
5. **Phase 0 again.**
6. **The fill's review has passed** (Paul's standing approval; no per-run
   GO). The operator key is copied only after it.
7. **Phase 0b** (the skip at 0 used, otherwise the one swap cycle,
   behind its own `p1begin`), **then a new Phase 1** (`p1begin` first), **then
   Phase 1a straight away.** A difference found here stops the run; start
   again at step 1.

**Step 3, the quick comparison (about 1 minute, read-only, workstation
bash):**

```bash
D=/home/paul/tmp/claude/hfs-xz3-20261217-d45/d45-fill
bash $D/scratch/runday-compare.sh $D/runday-$(date -u +%Y%m%d)        # same read-only batches as the facts, pinned keys; refuses an existing directory or one under evidence/ or facts/
python3 -I -B $D/scratch/runday-diff.py $D/runday-$(date -u +%Y%m%d); echo rc=$?
```

`runday-diff.py` prints each facts file as `SAME` or `CHANGED`, each
changed line `expected` (clocks, uptime, memory and disk figures, the
timer and journal lines, process counts, the other-netns PID, the stamp's
mtime and bare date, the launch facts' own collection processes, zrepl's
transient `zfs` processes) or `CHECK`, then ten verdicts: dnf newest #82;
the stamp is today's local date; boot `c8b44230-…`; bhyve PID 60974 with
lstart `Wed Dec 16 20:03:06 2026`; module ids 34/35; the hold scripts
`ab71de6c…` and `51584506…`; no zq3-d45-1 container in Rocky's default
podman storage; glibc 2.34-290.el9_9.3 and golang 1.27.5-1; swap 0 used.
**rc 0 means no difference: go to step 5.** The fill's own run at 07:23Z
gave rc 0.

| Read again (step 3) | If it differs from the fill | Pins that change |
|---|---|---|
| `dnf history` newest transaction (#82) | **#83 or later: stop for the small reviewed update below**, even if nothing pinned changed | `sh/n1-gate.py` (`FACTS_TOP`) and the sheet's N1 lines; then `session.sh` (its `hpin`); then `session.sh`'s hash in the sheet and in `pins.json`; then the checks again. hpin refuses a stale pin |
| the upgrade stamp | it must read the run day's local date | none (Phase 1 requires that day's stamp) |
| running kernel against the grub default | **the kernel split** (a `kernel` package installed): the orchestrator may reboot Rocky cleanly onto it; then a new fill and its review | the kernel plan (stock default), the argv record, `session.sh` (`STOCK`, `RPID`, `RLSTART`, `NG`), `p5-recheck.py`, `p0b-swap.py`, the stage tarballs |
| `python3.9` SHA256 (`f52d9acc…`) | a reviewed update | its pin in Phases 1, 3 and 4 and the observer's interpreter pin |
| `podman`, `crun`, `conmon`, `seccomp.json` | a reviewed update (the package hold's check; d45 runs no pod) | the Phase 1 pod-runtime line's expectations, then `hpin`, `session.sh`'s pin, `pins.json` |
| Rocky's PID (60974), start time (2026-12-16 20:03:06Z) and boot ID (`c8b44230-…`) | a Rocky restart: a new fill and its review | as for the kernel split, without the kernel plan |
| `authorized_keys` hash (`48ca9084…`) | stop: the safest default (no run) | its pin in Phases 1, 4, 5x and 12 |
| `needs-restarting` (rc 1 for glibc at the facts) | anything other than glibc: a reviewed update | none (recorded) |
| the iormesh check (Phase 0 block 2) | a finding line (exit 1): the run waits, and the orchestrator coordinates | none |

On f3 the same step reads the boot time, the VM list, the modules, swap,
memory, the UEFI vars and `ssh`:
- **an f3 reboot or changed UEFI vars (`e37f886c…`):** a new fill and its
  review. Changed UEFI vars also need a new argv record. After an f3
  reboot both modules are gone, which changes D1 and Phase 1a;
- **a changed f3 `ssh`:** update the affected plan and its pins, then get
  it reviewed;
- **changed tools or workstation `ssh`:** follow the sheet's plan-revision
  or refill rule, then get it reviewed;
- **a module state other than both loaded, or swap in use after Phase
  0b:** the stops in Phase 1 apply;
- **iormesh VMs on f3, or an iormesh run inside Rocky:** the run waits and
  the orchestrator coordinates. The sheet never touches them.

**Step 4, the small reviewed update when dnf #83 (or later) changed
nothing pinned** (only the `dnf newest` verdict says `DIFF`; the only
`CHECK` lines are the new dnf rows; no pinned package — `kernel*`,
`python3*`, `podman`, `crun`, `conmon`, `containers-common` — and no new
`needs-restarting` line): record `rocky 'dnf history info <ID>'`; set
`FACTS_TOP` in `$D/sh/n1-gate.py` and its comment; regenerate
`session.sh` with `scratch/make-session-d45.py` (it prints the new
hash); generate the sheet again (`scratch/sheet/make-sheet-d45.py`, with
the #82 texts moved to #<ID>) and `pins.json`
(`scratch/make-pins-d45.py`); update `scratch/runday-diff.py` and
`scratch/gate-tests.py` to #<ID>; rerun `gate-tests.py`,
`fill-helper-pins.py check` and `requests`, `f3-csh-lint.py`,
`p10-dryrun-d45.py` and the sheet's Phase 0 block 1; publish and get it
reviewed before step 5 of the order.

A second Phase 1 needs `p1begin` and a new label. Never reuse passes, `EA`,
window plans, boot entry IDs or readings from an earlier attempt.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the
nightly run, and later than 21:25 UTC on the run day. Phase 2 does not
start before then either. **The sheet's fixed UTC cutoffs assume winter
time (EET, UTC+2).**

## Inputs

[pins.json](pins.json) holds the full hashes (73 fill files, 13 tools,
the 23 pending names with their generators). The main ones now:

| Input | SHA256 |
|---|---|
| Pin commit / tools snapshot (provisional) | `d1f6edde1ae3b625a7db768cbe3a30cfa04966ca` |
| `recall_timing_join.py` / `guard-budget.py` | `ad4a33e79d533057dfb205e748d64bad6275b411167269308a4c23f7b77fabad` / `d08f4a7cff30cf07bfd288f562f55baa5073860032d77d077b1c49719ea42d85` |
| `controller.py` | `PENDING-J45-CONTROLLER-PY` (h45's `e088c915…` at `d1f6edde` until j45's admission) |
| `bin/pending-check.py` / `bin/p10-dryrun-d45.py` / `bin/d45-join-inputs.py` | `7809fc68…` / `e6325b34…` / `f6ddbf37…` |
| `sh/d45-timing.py` | `0be2ff27…` |
| `hfs-runtime-prep` / signer | `57331e37…` / `9d1efd42…` (this fill's builds at `80288f37`, go1.27.4) |
| watcher `bin/sign_watch.py` | `ad561d9c…` |
| `session.sh` | `4ee1fcbac9b4e2d2bdc33446060282f065d3fb9fced82c4567acc490a813963e` |
| Candidate, bundle, argv, kernel plan, window pins, stage | pending j45 (above) |
| Rocky `authorized_keys` | `48ca9084…` (unchanged) |

The private keys, the runtime config and the tarballs are never
committed. The operator key path is
`/home/paul/tmp/claude/hfs-xz3-20261217-d45/d45-fill/operator/operator-signing-key`.
The `0700` directory was never opened by the fill. The orchestrator copies
the key there only after this fill's review passes, and removes the copy
in Phase 12 block 3 and on every stop path after the copy.
