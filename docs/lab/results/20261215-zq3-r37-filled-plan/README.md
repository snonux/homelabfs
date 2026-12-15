# zq3-r37 filled run inputs (2026-12-15)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r36 fill](../20261215-zq3-r36-filled-plan/README.md) ·
[zq3-r36 record](../20261215-zq3-r36/README.md) ·
[R36-1 (t25)](../../zq3-run-plan.md#r36-1-t25-the-charges-checked-against-zq3-r36-and-the-t7-early-order) ·
[R34-1](../../R34-1-release-eagain.md) ·
[r35 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261214-r35/README.md)

These are the run inputs for `zq3-r37`, the thirty-seventh attempt of zq3:
Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on the
workstation from the **pin commit
`fe4079d5d58b1f1fabda737a99c9555a11ef663a`** (`main` after t25, R36-1's
T7-early order, and xy4).

**zq3-r37 is the zq3-r36 fill refreshed, with T7 run early.** zq3-r36
(2026-12-15) ran the whole matrix except T7 and T5: T1-T4, T6, T8 and
T11 passed (T11 with the w25 caveat: its EACCES refusals may have been the blocked guest's own, so whether T11's probe reached the host is unproven), T9 was classified as expected and T10 FENCED as expected.
`gbudget T7` said STOP 35 s past its latest start after a 192 s T6, so
**T7 never ran** (R36-1). t25 added the T7-early order: **T1-T4, T7, T6,
T9, T10, T11, T8**, with the gates `gbudget T7early` and `gbudget T6late`
and no changed budget number.

**High-water mark: T1-T4, T6, T8-T11** (zq3-r36). **To move it, zq3-r37
must run T7 to a result** (a pass, or a classified T7 finding). Passing
the other steps again does not move it.

**The candidate is unchanged and was not rebuilt:** the r35 rebuild
`9d4d5af8…` (daemon `dd18f811…`, kernel `feefd6ba…`, exporter
`4be8a0b9…`, built from `5ecabfd8`), **referenced** in the r35 run root
`/home/paul/tmp/claude/hfs-xz3-20261214-r35/package` (not copied). It ran
in zq3-r36. R34-1 is not fixed and its cause is unproven; the
release-evidence lines (225) stay. **R36-2 is not fixed** (task u25): the
sheet keeps zq3-r36's T9 lines and says that m0's errno 71 then `EACCES`,
and the correlator's `armed_domain_blocked` false, are known, not new.

**Resume (z15) is not taken** (run plan R36-1): zq3-r37 starts at T1. A
fresh review of this fill is needed; `fill-delta.py` against the zq3-r36
fill is the reviewer's shortcut for what moved (the table below lists
every moved hash).

**No per-run GO.** Paul's standing approval of 2026-12-13 (`AGENTS.md`)
means the run needs only this fill's review to pass. The answers Paul
gave for zq3-r31, zq3-r33 and zq3-r34 stand and are not reopened:
- (a) the helper-refusal rule;
- (b) the memory rule on both Phase 0b paths, with Phase 6 the hard gate;
- (c) live family mode, `LiveFamilies` 92.

The operator key is copied only after the review passes.

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was read-only, through f3 with the pinned host keys:
- the facts at 2026-12-15 10:34:15Z, with one read-only run of the
  repository's iormesh check (clean, exit 0);
- one run-day comparison (`scratch/runday-compare.sh`) at 10:50:41Z,
  rc 0 against these facts.

Nothing was written on a host. No VM was started, stopped or rebooted,
and no module, swap or mount changed. zq3-r36's and zq3-r35's staged
files on f3 (`/var/tmp/hfs-validation-xz3/zq3-r3{5,6}`, their `-fdq`
guard roots) and Rocky (`/root/hfs-zq3-zq3-r3{5,6}-*`,
`/var/tmp/hfs-zq3-zq3-r3{5,6}`) and the older runs' were left alone. No
key file was opened, no `operator/` content was read, and no `stdout.log`
with release tokens was read.

| | |
|---|---|
| Cases that run, in order | T1, T2, T3, T4, **T7, T6**, T9, T10, T11, T8 (t25's T7-early order). T7 only while `gbudget T7early` says GO (a STOP names `then`: T6late, T9 or phase11); T6 only after `t7_pass` exactly `True` or a T7 that never started, and only while `gbudget T6late` says GO (a STOP names T9 or phase11) |
| Deferred | T5 `mapped-pressure` (z64). T6b stays recorded as unsupported |
| Family mode | **live, `LiveFamilies` 92** (tx4) |
| Candidate | **the r35 rebuild `9d4d5af8…`**, unchanged (package `/home/paul/tmp/claude/hfs-xz3-20261214-r35/package`, referenced) |
| Volume | **new**: volume `d0025573-…`, sessions hfs0 (m0) `a25163de-…`, hfs1 (m1) `a0a4c958-…`; never an earlier run's (lv4) |
| Run timing | **2026-12-15 (Phase 5 by 21:25 UTC) or later** (facts of 2026-12-15 10:34:15Z). A later day has at least one nightly dnf run between these facts and the run; the [run-day refresh](#run-day-refresh) is a quick scripted comparison |

## What changed since zq3-r36

Every file was regenerated with the zq3-r36 method: `scratch/port37.py`
and `scratch/shift37.py` for the rename (`zq3-r36` → `zq3-r37`, the guard
root `hfs-20261215-zq3r37-fdq`, the fill paths; the r35 package and
window build paths are kept, since the candidate is referenced), then
the generators (`make-bundle.sh`, `make-argv.sh`, `make-kernel-plan.sh`,
`derive-templates.py`, `fill_plan.py`, `build-stage.sh` with
`set-stage-pins.py`, `fill-helper-pins.py refresh`, `make-session37.py`,
`make-pins.py` after `scratch/edit-make-pins37.py`,
`scratch/sheet/make-sheet37.py`). No pinned value was edited by hand
where a generator exists.

**Pin commit `2eb1b46d` → `fe4079d5`.** `git diff --stat 2eb1b46d
fe4079d5 -- tools/ internal/controlledruntime/probe
docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts
docs/lab/zq3-fdescfs-window` names five files, all t25's:
`tools/lab/guard-budget.py` (`5585c268…` → **`9c53b72d…`**),
`tools/lab/p10-dryrun.py` (`49b2f902…` → **`982962b1…`**), their tests
and the dry run's testdata stub `testdata/p10-dryrun/sh/guard-budget.py`.
xy4 adds Go under `internal/normalnode`, `internal/daemoncli` and
`internal/replication` (off by default). `go list -deps` shows that
`hfs-runtime-prep`, the signer and `hfs-controlled-runtime` would link
it, so **no staged binary is rebuilt**: the prep (`2198bcaa…`) and signer
(`5c76e8d2…`) are the zq3-r35 fill's builds at `1a3236fd` (their own
`go version -m` stamp; the zq3-r36 pins said "the pin commit 2eb1b46d",
corrected in `workstation_tools.built_from`), Go-identical to the
daemon's `5ecabfd8`; the candidate is prebuilt. Every staged Python tool
(`controller.py`, `guest.py`, `pod_fixture.py`, `host_snapshot.py`,
`rocky_kernel.py`, `rehearsal.py`) is unchanged (`pins.json`
`refill_r37.tools_against_r36_pin`).

| File | zq3-r36 fill → zq3-r37 | Why |
|---|---|---|
| `sh/guard-budget.py` | `5585c268…` → **`9c53b72d…`** | t25's `tools/lab/guard-budget.py` byte for byte (steps `T7early`, `T6late`) |
| `p10-dryrun.py` (snapshot, Phase 0 list) | `49b2f902…` → **`982962b1…`** | t25 round 2: starts at the first post-T4 gate of `T6`, `T6late` or `T7early` |
| `bundle/` runtime config / request template / volume-init / generation | `26a4f13f…` / `3964bceb…` / `46461d18…` / `107f5625…` → `0b781e9e…` / `05eb6a07…` / `0a38c1d7…` / `f4b9b5cc…` | a fresh volume `d0025573-…` and sessions m0 `a25163de-…`, m1 `a0a4c958-…` (lv4); the spec equals the r36 spec renamed (`6890d131…`, `LiveFamilies` 92); same `hfs-runtime-prep` |
| `argv/bhyve-argv.json` | `911371a7…` → **`e76f9989…`** (args `443e56df…`) | the run ID, the new sessions, and **UEFI vars `d37b2504…` → `71a10bde…`** (zq3-r36's Phase 12 booted Rocky again; every boot changes them) |
| `kernel/rocky-kernel-plan.json` | `40503b59…` → **`00d2c0b7…`** | `run_id` only (files and stock default `741.35.1` equal) |
| templates: batch / bootstrap / guard argv / pod / lock-probe m0 / m1-T8 | `1c506c57` → `ab181279`; `13ef9975` → `8632bc51`; `35d4f57e` → `15e665e2`; `647725ca` → `d313d256`; `3dddc5e0` → `ad5eb601`; `be23efe6` → `c7646439` | paths, bundle and kernel plan hashes; the pod runtime pins equal zq3-r36's |
| filled bootstrap plan | `57fb87f3…` → `34c37ded…` | as the templates (F1 `6a9e5573…` unchanged) |
| `fdescfs-pins/pins.json` | `bc096b4d…` → `49055e86…` | the committed window pins at `fe4079d5` (equal to `2eb1b46d`'s), renamed |
| stage tarballs f3 / Rocky | `10a2d641…` / `7b7dcfff…` → **`073fc7bf…` / `915c195f…`** | f3: argv record, volume-init, runtime config; Rocky: the kernel plan. 35 pinned files, 4 moved (`set-stage-pins.py`); a second build gave the same bytes |
| `sh/p10-requests.py` | `0581f6c3…` → `c89528f1…` | `fill-helper-pins.py refresh` rewrote its three template pins (`ad5eb601`, `c7646439`, `d313d256`) |
| `sh/p5-recheck.py`, `sh/p0b-swap.py`, `sh/n1-gate.py`, `sh/p1-f3.sh`, `sh/p5-estimate.py` | → `8b1a7755…`, `64d781b7…`, `10407742…`, `6ea945a3…`, `427302d7…` | `p5-recheck.py`'s `LSTART` is `Tue Dec 15 09:07:44 2026`; the others comments only (the 10:34Z facts, PID 32615, modules 30/31). **`FACTS_TOP` stays `(80, "2026-12-15 00:55")`** |
| the other `sh/*` helpers | see `pins.json` | the rename only |
| `session.sh` | `417fef69…` → **`fa0fcdba…`** | **`RPID` 32615, `RLSTART` `Tue Dec 15 09:07:44 2026`, `NG --rocky-pid 32615`** (read from the facts by `make-session37.py`), `KP`, `S` (`fe4079d5`), every `hpin` line (`guard-budget.py` `9c53b72d…` included), the watcher's pin, comments |
| `bin/sign_watch.py` | `076d6fe4…` → `9d0fa525…` | a comment on the reused signer; the pin `5c76e8d2…` and the live-mode rule unchanged |
| `run-sheet.md` | below | |
| `pins.json` | new | `refill_r37` lists every moved hash (45) against the zq3-r36 fill's files; `r37_changes` the sheet changes |

**Facts (2026-12-15 10:34:15Z, read-only).** All as expected, so no part
stopped: Rocky Running as bhyve PID **32615**, lstart `Tue Dec 15
09:07:44 2026` (zq3-r36's Phase 12 restart), boot `2b65781e-…`, stock
`5.14.0-741.35.1.el9_9` = grub default = `saved_entry`, `next_entry`
empty, dnf #80 (2026-12-15 00:55 EET) newest, stamp 2026-12-15,
needs-restarting clean, `authorized_keys` `48ca9084…` (zq3-r36's restore
rewrote it with the same bytes; only its mtime moved), python3.9
`f52d9acc…`, pod runtime pins and grub facts as zq3-r36's, UEFI vars
`71a10bde…`, iormesh check clean. f3: boot 1796721150 (2026-12-08),
**`fdescfs.ko` id 30 and `fusefs.ko` id 31** (zq3-r36's Phase 4 loaded
them and its run left them loaded), no fuse or fdesc mount, every VM but
rocky Stopped, `/dev/vmm` only rocky, swap 0 used, `ssh` `6a9e5573…`,
Phase 4 library and system hashes unchanged, free 2,507,190 pages
(memory floors met with 2,519,137 pages to spare, 1,718,421 without the
ARC). Rocky's leftovers now include zq3-r36's directories (evidence).

**In the sheet** (`scratch/sheet/make-sheet37.py`: the zq3-r36 sheet,
which must equal the committed one, `hand37_a.py`'s history edits, the
substitutions of every moved value outside the history, the execution
notes' run paths (r36 review B1), then `hand37_b.py`'s edits and its
Phase 10 reorder; each edit matches exactly once):
- **header, rules, N1, D1, Phases 0-1a, Phase 5's memory text, Phase 7's
  vars text:** the zq3-r36 story and high-water mark, the unchanged
  candidate (and that it ran in zq3-r36), the new pin commit, the 10:34Z
  facts, PID 32615, modules fdescfs 30 / fusefs 31;
- **Phase 3:** `PM`'s expectation `4591e6a2…` (83 entries) is now
  zq3-r36's measured digest;
- **Phase 10, t25's T7-early order** (the run plan's "next fill must"
  list, item by item in the [table below](#next-fill-must-t25));
- **R36-2 run-day note** in front of T9's lines;
- **the zq3-r36 fill review's run-day items R1-R8**, a new section before
  Phase 0 (R1 now says the digest is measured; R6 and R7 name the new
  `then` paths);
- **history:** "New for zq3-r37" added; zq3-r36's list marked as its
  fill's; the review record gains the zq3-r36 fill review and keeps the
  zq3-r35 one under its own name.

**Found by the fill's tests, fixed in the sheet:** the Phase-0b `pre`
line still passed zq3-r36's Rocky PID (`p0b-swap.py pre … 27`), and two
`Running (27)` texts; `p0b-swap-tests.py`'s block run refused it (the
`pre` check failed on the real `Running (32615)` row). The substitutions
now include both forms.

### Next fill must (t25)

The run plan's [R36-1](../../zq3-run-plan.md#r36-1-t25-the-charges-checked-against-zq3-r36-and-the-t7-early-order)
"Next fill must" list, and where each item landed:

| Item | Where |
|---|---|
| Copy `tools/lab/guard-budget.py` byte for byte to `sh/guard-budget.py` (`9c53b72d…`); `session.sh`'s `hpin`, `pins.json` and `session.sh`'s own hash move | `sh/guard-budget.py` (`cmp` in `scratch/budget-tests.py` and `make-pins.py`'s `budget_section`); `session.sh` `fa0fcdba…` in the sheet's Phase 0 list and `pins.json` `fill_helpers` |
| `p10-dryrun.py` moved (`982962b1…`): the sheet's snapshot `sha256sum` line, the 625 Phase 0 line, `pins.json` `tool_sha256`, `p10-dryrun.py`, `p10_dryrun_sha256` | sheet Phase 0 block 1's snapshot list and the 625 text; `pins.json` `p10_dryrun_625.tool_sha256`, `workstation_tools.lab_tools["p10-dryrun.py"]`, `workstation_tools.p10_dryrun_sha256` (all `982962b1…`) |
| Phase 10: block 8 (T7) before block 7 (T6); `gbudget T7early` / `budgetok T7early`, `budgetok T7run` stays; `gbudget T6late` / `budgetok T6late` | sheet Phase 10: T7's section (intro, block 8, notes) now stands before T6's (`make-sheet37.py` via `hand37_b.reorder()`) |
| The fail-closed T7 rule in front of T6 | a block named "Phase-10 T6-after-T7 check" between them: `jf $E/t7-pod.json t7_pass` must print exactly `True`; anything else leaves T6 unrun and goes to block 9; skipped when T7 never started (`gbudget T7early` STOP with `then` T6late, or `PM=skip`), with a rule table. The T7 text says T6 is unrun after any failed T7 |
| The order line reads "T1-T4, T7, T6, T9, T10, T11, T8" | sheet Phase 10 order line, header and purpose; `pins.json` `run_scope.sheet_order` |
| Budget table rows T7early 1676 / 1624 s (27:04) and T6late 1361 / 1939 s (32:19); the "no measured timeline past T4" paragraph points to R36-1 | sheet Phase 10 budget table (the old T6 and T7 gate rows are replaced by T6late and T7early, since the sheet no longer calls `gbudget T6` or `gbudget T7`; T7run stays); the paragraph now gives zq3-r36's measured times and links R36-1 |
| Run log template: T7 records GO, STOP→T6late, STOP→T9 or STOP→Phase 11; T6 records GO, STOP→T9 or STOP→Phase 11 | the run-log template's per-step line and T7 line, with the check's output |

**The Phase 0 dry run uses the real `sh/guard-budget.py`.**
`p10-dryrun.py run $D` drives the sheet's `gbudget` and `budgetok`
through this fill's `session.sh`, so it calls `sh/guard-budget.py`
(`9c53b72d…`, with `T7early`, `T6late` and `T7run`), not the tool's
`testdata/p10-dryrun/sh/guard-budget.py` stub, which lacks `T7run`. The
check block is not a "Phase-10 block N", so the dry run does not run it:
its stand-in `pod_fixture.py run` writes no `t7_pass`.

**Grep accounting** (brief item 3): the published sheet, `pins.json`
and this README were searched for `zq3-r36`, `r36`, zq3-r36's volume and
session IDs (`de75b388`, `c6b23bcf`, `3879ed6e`), zq3-r35's
(`ab9bfced`, `9065e61a`, `8ecaccd8`), zq3-r34's m1 (`caafea66`), and the
old hashes (`2eb1b46d`, `5585c268`, `49b2f902`, `417fef69`, `911371a7`,
`40503b59`, `d37b2504`, `fe834313`, PID 27). Every hit is history:
- the sheet's history region (execution notes through "New for zq3-r32"
  and the kept decisions): the r36 and r35 IDs once each, in their
  lists;
- links and labels: the zq3-r36 fill and record links, R36-1, R36-2,
  "the r35 rebuild"/"r35 package" (the candidate's name), the r35 window
  build, `xz3-20261214-r35`;
- facts history: zq3-r36's run (high-water mark, timings, restart,
  modules 29/30 before its Phase 1a, the d37b2504 vars, its pod digest
  measurement, its staged paths named only as evidence that nothing
  touches), the review records;
- `pins.json`: the same history texts, `volume_lv4.volume_ids_not_reused`
  (the list of earlier volumes) and `refill_r37`'s old → new pairs;
- executable lines: **no** r36 or r35 path, ID or hash; the only code
  block hits are comments and the session summary's description
  (`built at 1a3236fd`) and the run-log template's history note. The
  substitutions cover every moved value; `p10-dryrun.py`,
  `fill-helper-pins.py check`, the `hpin` and snapshot hash lists
  (`sha256sum -c`, all OK) and the stage verification would refuse a
  stale one.

## Checks

All checks ran on the workstation; the only host contact is named above.
Heavy steps ran in memory-capped scopes (`systemd-run --user --scope
-p MemoryMax=… -p MemorySwapMax=0`), MemAvailable above 24 GiB. No scope
was killed.

- **Candidate**: unchanged; its checks are the zq3-r35 fill's
  ([evidence](../../../../tools/integration/artifacts/evidence/xz3-20261214-r35/README.md)).
  `bin/hfs-runtime-prep`, the signer and the init helper equal the
  zq3-r36 fill's bytes; the spec equals the r36 spec renamed.
- **Phase 10 dry run past T4 (625, T7-early order):** `p10-dryrun.py run
  $D`: `rc=0`, `"pass": true`, 43 lines, no finding, first line `gbudget
  T7early`, then T7's lines, `gbudget T6late`, T6's, then T9 on.
- **`f3-csh-lint.py run-sheet.md session.sh`:** rc 0.
- **Step 8 gate** (`scratch/step8-sheet37.py`): the 16 tests of
  `test_sheet_pass_step8.py` on the sheet's Phase 11 block 3: OK; all six
  `$W restore` lines gated.
- **Sheet text tests:** `text4-tests.py` and `text3-tests.py` (namespace
  root, no network): see the [results below](#sheet-text-tests).
- **Helper pins (0y4):** `fill-helper-pins.py refresh` (three template
  pins rewritten), `check` (`24 helpers, 4 pins, 0 findings`) and
  `requests` (`"pass": true`).
- **Helpers** (`scratch/helper-tests.sh`, `scratch/helpers-run.sh`): every
  "must pass" passes and every "must refuse" refuses, on zq3-r31's and
  zq3-r34's real records; the output equals the zq3-r36 fill's apart from
  the PID and lstart and one new negative (the r36 fill's lstart
  refuses).
- **Guard budget (725, t25):** `scratch/budget-tests.py` ALL-OK, 44
  checks: the byte copy, every step's latest start GO and one second
  later STOP (`T7early` 1624, `T6late` 1939 included), `T7early`'s STOP
  `then` T6late / T9 / phase11, `T6late`'s T9 / phase11, and their
  charges (1676 and 1361 s).
- **N1 gate (`scratch/gate-tests.py`): ALL-OK, 28 checks** (the real
  10:34Z records GO on 2026-12-15 until 21:25Z, STOP at 21:26Z; #81, #79
  and #78 records STOP; older gates report `dnf_unchanged` false on the
  real #80 facts). Labels now come from `facts/STAMP` and the gate and
  budget tests write only into fresh temporary directories (r36 review
  N2, N3).
- **Fill tests:** `p0b-swap-tests.py`, `mem-floor-tests.py`,
  `evpick-tests.py`, `r29-1-tests.py`, `r29-2-tests.py`, `r29-3-tests.py`
  (namespace root): OK.
- **Live family mode:** `scratch/family-mode-check.py` 0 findings;
  `scratch/watch-test.py` 9/9 PASS.
- **Plans and negatives** (`scratch/check-plans.sh`): the unfilled
  bootstrap template refuses and the filled plan passes; the pod
  template is accepted and every stale pin refuses; the r32 kernel plan
  refuses; the guard argv equals `bootstrap.py`'s.
- **Window pins:** this run's artifacts fill; every older artifact set
  and the modules-loaded state refuse.
- **Stage:** `verify-stage.sh`: the paths equal zq3-r36's renamed, 35
  pinned files matched, no parent entry; a second build is identical.
- **Hash lists:** the 26 `hpin` entries of `session.sh` and the 14
  `sha256sum` lines of the sheet's Phase 0 list check OK against the
  files.
- **Run-day comparison:** a fresh read-only `runday-compare.sh` at
  10:50:41Z, then `runday-diff.py`: rc 0, 0 `CHECK` lines, every verdict
  OK (#80, today's stamp, boot `2b65781e-…`, PID 32615 with its lstart,
  modules 30/31, swap 0).
- **Repository tests at `fe4079d5`**: see the
  [results below](#repository-tests).
- **Fresh volume (lv4):** `make-pins.py` checks the volume and session
  IDs against every earlier run's, zq3-r36's included. They differ.
- **Private and public sheet:** `cmp` equal (`scratch/publish.sh`,
  `scratch/cmp-public.py`).
- **Secrets:** `gitleaks` on the branch (see the commit). The public
  directory holds only this README, the sheet, `pins.json` and the
  public facts. `scratch/secret-scan.py` was **not run**: it reads the
  host private keys from the runtime config, and this fill opens no key
  material.

### Sheet text tests

`text4-tests.py` **12 OK**; `text3-tests.py` **15 OK** (both under
`unshare -rn`, on this sheet, `session.sh` and this README).

### Repository tests

In the git worktree at `fe4079d5`, `python3 -B -m unittest`, 2G scopes:
`tools/lab/retained9p` (run from inside it) **574 OK** (1 skipped);
`tools/lab` (`discover -s . -p 'test_*.py'` from inside it) **669 OK** (3 skipped),
including t25's `test_guard_budget` (`R36Timings`, `T7EarlyStops`) and
`test_p10_dryrun` (`T7EarlyOrder`), `test_fill_helper_pins` and
`test_csh_lint`. No Go test ran: the candidate and the reused binaries
are unchanged, and no staged binary links xy4's Go.

## Open risks

The risks of the zq3-r36 fill stand where zq3-r36 did not retire them
([r36 README](../20261215-zq3-r36-filled-plan/README.md#open-risks)):
R34-1 is not fixed (a release failure stops the matrix, a finding); PM-1's
kernel line is not in this kernel; the release evidence costs up to 120 s
per case; f2's zrepl `ExecErr` on non-lab pruning. zq3-r36 retired the
first run of the daemon, the rehearsal legs, Phase 9's SELinux pass and
the predicted pod digest.

What is new or moves to the front:
- **R1 T7 is new on the lab.** It has never run on a real host. Its
  first real run meets, at once:
  - **w1's argv:** Phase 3's pod preflight runs only w0's argv, so w1's
    `--network=container:` argv (and its other joined namespaces) is
    first seen in T7;
  - **the `/etc/mtab` label:** the staged `/etc/mtab` → `/proc/mounts`
    link's label under enforcing SELinux in the containers;
  - **cgroup BPF (task a25):** the guest kernel has no
    `CONFIG_BPF_SYSCALL` and no `CONFIG_CGROUP_BPF`; crun sets cgroup v2
    device rules through a BPF program, so `podman run` may fail there.
  Each is a T7 finding (record the stderr excerpt), never a harness stop:
  T6 is then unrun ("T6 after T7") and T9 follows.
- **R2 T6 may not run.** After any T7 result but `t7_pass: true`, T6 is
  unrun by the fail-closed rule; after a worst-case T7 (615 s), `gbudget
  T6late` says STOP at about + 2091 s (run plan R36-1) and T6 yields to T9.
  T6 passed in zq3-r36, so the high-water mark keeps it either way.
- **R3 the check line is read, not enforced.** No helper encodes the
  T6-after-T7 rule (t25's decision); the operator reads `jf
  $E/t7-pod.json t7_pass`, and the dry run does not run it.
- **R4 R36-2 again.** T9's m0 reread may again give errno 71 then
  `EACCES` and `armed_domain_blocked` false: known (u25), not new.
- **R5 run timing and Rocky's incarnation.** A run on 2026-12-15 (Phase 5
  by 21:25 UTC) or later; any Rocky restart (new PID 32615/lstart/boot)
  or f3 reboot before the run needs a new fill.

## Reviewer checklist

1. The facts in `pins.json`, `session.sh`, `sh/p5-recheck.py`,
   `sh/p1-f3.sh`, `sh/p0b-swap.py`'s callers and the sheet agree with
   [facts/](facts/) (`20261215T103415Z`): PID 32615, lstart `Tue Dec 15
   09:07:44 2026`, boot `2b65781e-…`, UEFI vars `71a10bde…`, stock
   `741.35.1`, **modules fdescfs 30 and fusefs 31**, dnf #80 of
   2026-12-15 00:55, f3 boot 1796721150.
2. **The candidate is unchanged** (`9d4d5af8…`, daemon `dd18f811…`), the
   pin commit `fe4079d5`'s tools diff against `2eb1b46d` is t25's five
   files only, and no staged binary was rebuilt.
3. Every moved hash is in `pins.json`'s `refill_r37`, and nothing else
   moved apart from the rename, the fresh volume, the new Rocky boot and
   t25.
4. **Phase 10 order:** block 8 (T7, `gbudget T7early`, `budgetok
   T7early`, `budgetok T7run`) before block 7 (T6, `gbudget T6late`,
   `budgetok T6late`); no `gbudget T6 ` or `gbudget T7 ` left; the STOP
   `then` paths in the gate comments, the order line, the budget table
   and the run log.
5. **The T6-after-T7 check** fails closed: only exactly `True` lets T6
   start, and a T7 that never started skips the line.
6. **R36-2** is noted at T9 as known, and T9's lines equal zq3-r36's.
7. **R1-R8** of the zq3-r36 review are in the sheet's run-day section
   (R1 measured).
8. The grep accounting above: no r36 or r35 value in an executable line,
   including the execution notes (r36 review B1).
9. The run-day refresh: `runday-compare.sh` runs only read-only
   commands, and `runday-diff.py`'s verdicts expect boot `2b65781e-…`,
   PID 32615 and modules 30/31.
10. No key material or token is in the commit; `operator/` was never
    opened.

## Run-day refresh

The facts are of 2026-12-15 10:34Z. **The run is on 2026-12-15 (Phase 5
by 21:25 UTC) or later.** Rocky's `dnf-automatic` runs every night at
22:55 UTC, so a run on a later day has at least one nightly run between
these facts and the run, and the newest transaction may be #81 or later.
Do not rely on the nightly run having found nothing: the run day
compares, quickly and by script.

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat fe4079d5d58b1f1fabda737a99c9555a11ef663a <main> -- tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window`:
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
D=/home/paul/tmp/claude/hfs-xz3-20261215-r37/zq3-r37-fill
bash $D/scratch/runday-compare.sh $D/runday-$(date -u +%Y%m%d)        # same read-only batches as the facts, pinned keys; refuses an existing directory or one under evidence/ or facts/
python3 -I -B $D/scratch/runday-diff.py $D/runday-$(date -u +%Y%m%d); echo rc=$?
```

`runday-diff.py` prints each facts file as `SAME` or `CHANGED`. In a
changed file each line is `expected` (clocks, uptime, memory and disk
figures, the timer and journal lines, process counts, the stamp's mtime
and its bare date line, the launch facts' own collection processes,
zrepl's transient `zfs` processes and zombies) or `CHECK`. Then it prints
six verdicts: dnf newest is #80, the stamp is today's local date, Rocky's
boot ID (`2b65781e-…`), bhyve PID 32615 with its lstart, module ids 30/31
(fdescfs 30, fusefs 31), swap 0 used. **rc 0 (no `CHECK` line, every
verdict OK) means no difference: go to step 5.** The fill's own trial at
10:50:41Z gave rc 0. Read the `CHECK` lines against this table:

| Read again (step 3) | If it differs from the fill | Pins that change |
|---|---|---|
| `dnf history` newest transaction (#80) | **#81 or later: stop for the small reviewed update below**, even if nothing pinned changed | `sh/n1-gate.py` (`FACTS_TOP`) and the sheet's N1 lines; then `session.sh` (its `hpin`); then `session.sh`'s hash in the sheet and in `pins.json`; then the checks again. hpin refuses a stale pin |
| the upgrade stamp | it must read the run day's local date | none (Phase 1 requires that day's stamp) |
| running kernel against the grub default | **the kernel split** (the transaction installed a `kernel` package): under Paul's standing approval the orchestrator may reboot Rocky cleanly onto it; then a new fill and its review | the kernel plan (stock default), the argv record, `session.sh` (`STOCK`, `RPID`, `RLSTART`, `NG`), `p5-recheck.py`, `p0b-swap.py`, the stage tarballs |
| `python3.9` SHA256 (`f52d9acc…`) | a reviewed update | its pin in Phases 1, 3 and 4 and the observer's interpreter pin |
| `podman`, `crun`, `conmon`, `seccomp.json` (SHA256 and NEVRA) | a reviewed update | `pod/pod-request.TEMPLATE.json` (derived again), then `fill-helper-pins.py refresh` (never by hand), then `hpin`, `session.sh`'s pin, `pins.json` |
| Rocky's PID (32615), start time (2026-12-15 09:07:44Z) and boot ID (`2b65781e-…`) | a Rocky restart: a new fill and its review | as for the kernel split, without the kernel plan |
| `authorized_keys` hash (`48ca9084…`) | stop and ask Paul | its pin in Phases 1, 4, 5x and 12 |
| the iormesh check (Phase 0 block 2) | a finding line (exit 1): the run waits, and the orchestrator coordinates | none |

On f3 the same step reads the boot time, the VM list, the modules, swap,
memory, the UEFI vars and `ssh`:
- **an f3 reboot or changed UEFI vars (`71a10bde…`):** a new fill and its
  review. Changed UEFI vars also need a new argv record. After an f3
  reboot both modules are gone, which changes D1 and Phase 1a;
- **a changed pod runtime or f3 `ssh`:** update the affected template or
  plan and its pins, then get it reviewed;
- **changed tools or workstation `ssh`:** follow the sheet's plan-revision
  or refill rule, then get it reviewed;
- **a module state other than both loaded, or swap in use after Phase
  0b:** the stops in Phase 1 apply;
- **iormesh VMs on f3, or an iormesh run inside Rocky:** the run waits and
  the orchestrator coordinates. The sheet never touches them.

**Step 4, the small reviewed update when dnf #81 (or later) changed
nothing pinned.** Enter it only when all of these hold; anything else
follows the table:
- the `dnf newest transaction is #80` verdict says `DIFF` and every other
  verdict says `OK`;
- the only `CHECK` lines are in `rocky-upgrade` and `rocky-dnflast`: the
  new top dnf row(s) and the bottom row(s) they push out of the three-row
  list, and in `rocky-dnflast` the new transaction's `Transaction ID`,
  `Begin time` and package lines replacing #80's;
- none of the new transaction's package lines names a pinned package
  (`kernel*`, `python3*`, `podman`, `crun`, `conmon`,
  `containers-common`);
- the `needs-restarting` lines are unchanged (no `CHECK` line there).
1. Record `rocky 'dnf history info <ID>'` (read-only) beside the
   comparison.
2. In `$D/sh/n1-gate.py` set `FACTS_TOP = (<ID>, "<YYYY-MM-DD HH:MM>")`
   from the new top row, and its comment.
3. In `$D/scratch/make-session37.py` change the header text so that
   `session.sh`'s comment stays true (name `FACTS_TOP` for dnf #<ID>).
   Then `mv $D/session.sh $D/scratch/session.sh.before-<ID>` and
   `python3 -I -B $D/scratch/make-session37.py $D/session.sh`: it rebuilds
   `session.sh` with the new `n1-gate.py` hash in `hpin` and prints the
   new hash.
4. In `$D/run-sheet.md` replace the old `session.sh` hash (Phase 0
   block 1 and the session-setup summary) and the "#80" expectations
   (header list, N1, Phase 1's `p1-upgrade.json` line). In
   `$D/make-pins.py` update the #80 texts to #<ID>. Then
   `mv $D/pins.json $D/scratch/` and `python3 -I -B $D/make-pins.py
   $D/pins.json`.
5. Update the checkers to #<ID>: in `$D/scratch/runday-diff.py` the
   verdict's `"80"` and its label; in `$D/scratch/gate-tests.py` the
   default `top` row of `up()` and the "#80" labels. Run again:
   `scratch/gate-tests.py`, `fill-helper-pins.py check $D` and
   `requests`, `f3-csh-lint.py run-sheet.md session.sh`, `p10-dryrun.py
   run $D`, and the sheet's Phase 0 block 1. All must pass.
6. Publish the changed `run-sheet.md`, `pins.json` and this README with
   the diff, and get it reviewed before step 5 of the order.

A second Phase 1 needs `p1begin` and a new label. Never reuse passes, `EA`,
window plans, boot entry IDs or readings from an earlier attempt.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the nightly
run, and later than 21:25 UTC on the run day. Phase 2 does not start before
then either. **The sheet's fixed UTC cutoffs assume winter time (EET,
UTC+2).**

## Inputs

[pins.json](pins.json) holds the full hashes. The main ones:

| Input | SHA256 |
|---|---|
| Pin commit / tools snapshot | `fe4079d5d58b1f1fabda737a99c9555a11ef663a` |
| `controller.py` / `guest.py` / `pod_fixture.py` | `b851b32601c2b8a6bfae3c36c3a6e65f3459b1890bcdedeb89ddf99f7d0abbc6` / `adb0ec3d…` / `682cdfcbe20983dba1c32f5bfcbf7d47d4acd8ce5e1a27292021665a87f3b92e` |
| `rehearsal.py` / `p10-dryrun.py` / `guard-budget.py` | `9760b7ce…` / **`982962b13df67791593985f2e979e9c0b7a146431f1a03ac38d38bf555eb9bd8`** / **`9c53b72d0f52e38d6ac5123ed101267981ed48db4b3fb0666a18e249882eb2f5`** |
| Candidate manifest | `9d4d5af8bd1924e223b16b9e269f1f3ea5cd6501abc565dfb5e9081b59476b08` (built from `5ecabfd8`, unchanged) |
| Daemon / kernel build ID / exporter | `dd18f811d7bf1ab280588a4ec6497788e7e18ff0772f7d26a8eb0bea83770517` / `feefd6ba…`, bzImage `c95c5de8…` / `4be8a0b9…` |
| `controlledruntime.test` / `fdescfs-namespace` | `9f9d5160…` / `94546d77…` |
| `hfs-runtime-prep` / signer | `2198bcaa…` / `5c76e8d2…` (the zq3-r35 fill's builds at `1a3236fd`, reused) |
| Spec / generation | `6890d131…` (LiveFamilies 92) / `f4b9b5cc…` |
| Bundle: runtime config / request template / volume-init | `0b781e9e…` / `05eb6a07…` / `0a38c1d7…` |
| Argv record | `e76f9989ae566e2c2fc5fb2e9464659ff90898d2eb434ed69dc1058429047818`, args `443e56df…` (UEFI vars `71a10bde…`) |
| Kernel plan | `00d2c0b7150abbbeaae1909f9a834a22293979c03effdca679121a5227a900f6` (stock default `5.14.0-741.35.1.el9_9`) |
| Bootstrap template / filled plan | `8632bc51…` / `34c37ded…` |
| Batch template / guard argv / pod template | `ab181279…` / `15e665e2…` / `d313d256…` |
| Lock-probe templates m0 / m1-T8 | `ad5eb601…` / `c7646439…` |
| Window pins | `49055e86…` |
| Staging tarballs f3 / Rocky | `073fc7bf3d9dd359a0b51b863217e8ef7a77e826dc03fad255273d6a652b3ccd` / `915c195f5bf5d131dcadf5173c0e37f7a1e250c512b2771a29d80cfe23caaa2f` |
| `session.sh` / watcher | `fa0fcdba2ebdfe21c00d87537f4ce6795e76f21f97a985fd80f892d06a94c05c` / `9d0fa525…` |
| Rocky `authorized_keys` | `48ca9084…` (unchanged) |

The private keys, the runtime config and the tarballs are never
committed. The operator key path is
`/home/paul/tmp/claude/hfs-xz3-20261215-r37/zq3-r37-fill/operator/operator-signing-key`.
The bundle's request template names this path. The empty `0700`
directory exists and was never opened by the fill. The orchestrator
copies the key there only after this fill's review passes, and removes
the copy in Phase 12 block 3 and on every stop path after the copy.
