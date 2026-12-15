# zq3-r36 filled run inputs (2026-12-15)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r35 fill](../20261214-zq3-r35-filled-plan/README.md) ·
[zq3-r35 record](../20261215-zq3-r35/README.md) ·
[R34-1](../../R34-1-release-eagain.md) · [r35 pre-mortem](../../r35-premortem.md) ·
[r35 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261214-r35/README.md)

These are the run inputs for `zq3-r36`, the thirty-sixth attempt of zq3:
Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on the
workstation from the **pin commit
`2eb1b46dceb08a4476fa4736d9bcc14d5263c735`** (`main` after h25, which
fixed R35-1, and f25).

**zq3-r36 is the zq3-r35 fill refreshed and fixed.** zq3-r35 (2026-12-15)
stopped in Phase 3, before `select` and `stop-rocky`: the 025 pod
preflight ran T7's `podman run` argv once and podman exited 127, because
`pod_fixture.py` put every option after `--rootfs PATH` and crun tried to
exec `--read-only` (R35-1, a harness defect). No case ran and Rocky was
never stopped. h25 fixed the argv on `main`.

**High-water mark: T1-T4** (the furthest test passed and released), first
in zq3-r28 (2026-11-30) and again in zq3-r30 (2026-12-11). zq3-r31 and
zq3-r33 to zq3-r35 did not move it. **To move it, zq3-r36 must pass and
release T6 or a later step** (T7, T9, T10, T11 or T8). Passing T1-T4
again does not move it.

**The candidate is unchanged and was not rebuilt:** the r35 rebuild
`9d4d5af8…` (daemon `dd18f811…`, kernel `feefd6ba…`, exporter
`4be8a0b9…`, built from `5ecabfd8`), **referenced** in the r35 run root
`/home/paul/tmp/claude/hfs-xz3-20261214-r35/package` (not copied). It has
never run past Phase 3, so Phase 4 step 1a still qualifies its daemon for
the first time. R34-1 is not fixed and its cause is unproven; the
release-evidence lines (225) stay.

**Resume (z15) and delta review (125) do not apply**: zq3-r35 ran no
case, so zq3-r36 starts at T1. A fresh review of this fill is needed;
`fill-delta.py` against the zq3-r35 fill is the reviewer's shortcut for
what moved (the table below lists every moved hash).

**No per-run GO.** Paul's standing approval of 2026-12-13 (`AGENTS.md`)
means the run needs only this fill's review to pass. The answers Paul
gave for zq3-r31, zq3-r33 and zq3-r34 stand and are not reopened:
- (a) the helper-refusal rule;
- (b) the memory rule on both Phase 0b paths, with Phase 6 the hard gate;
- (c) live family mode, `LiveFamilies` 92.

zq3-r34's answer (d), "the r32 candidate reused as built", does not
apply. The operator key is copied only after the review passes.

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was read-only, through f3 with the pinned host keys:
- the facts at 2026-12-15 07:33:18Z, with one read-only run of the
  repository's iormesh check (clean, exit 0);
- one run-day comparison (`scratch/runday-compare.sh`) at 07:48:31Z,
  rc 0 against these facts.

Nothing was written on a host. No VM was started, stopped or rebooted,
and no module, swap or mount changed. zq3-r35's staged files on f3
(`/var/tmp/hfs-validation-xz3/zq3-r35`, `/var/tmp/hfs-20261214-zq3r35-fdq`)
and Rocky (`/root/hfs-zq3-zq3-r35-*`, `/var/tmp/hfs-zq3-zq3-r35`) and the
older runs' were left alone. No key file was opened, no `operator/`
content was read, and no `stdout.log` with release tokens was read.

| | |
|---|---|
| Cases that run, in order | T1, T2, T3, T4, T6, T7, T9, T10, T11, T8. T7 only while `gbudget T7` says GO; on a STOP with `"then": "T9"`, T7 is unrun and T9 follows (725) |
| Deferred | T5 `mapped-pressure` (z64). T6b stays recorded as unsupported |
| Family mode | **live, `LiveFamilies` 92** (tx4) |
| Candidate | **the r35 rebuild `9d4d5af8…`**, unchanged (package `/home/paul/tmp/claude/hfs-xz3-20261214-r35/package`, referenced) |
| Volume | **new**: volume `de75b388-…`, sessions hfs0 (m0) `c6b23bcf-…`, hfs1 (m1) `3879ed6e-…`; never an earlier run's (lv4) |
| Run timing | **2026-12-15 (Phase 5 by 21:25 UTC) or later** (facts of 2026-12-15 07:33:18Z). A later day has at least one nightly dnf run between these facts and the run; the [run-day refresh](#run-day-refresh) is a quick scripted comparison |

## What changed since zq3-r35

Every file was regenerated with the zq3-r35 method: `scratch/port36.py`
for the rename (`zq3-r35` → `zq3-r36`, the guard root
`hfs-20261215-zq3r36-fdq`, the fill paths; the r35 package and window
build paths are kept, since the candidate is referenced), then the
generators (`make-bundle.sh`, `make-argv.sh`, `make-kernel-plan.sh`,
`derive-templates.py`, `fill_plan.py`, `build-stage.sh` with
`set-stage-pins.py`, `fill-helper-pins.py refresh`, `make-session36.py`,
`make-pins.py`, `scratch/sheet/make-sheet36.py`). No pinned value was
edited by hand where a generator exists.

**Pin commit `1a3236fd` → `2eb1b46d`.** `git diff --stat 1a3236fd
2eb1b46d -- tools/ internal/controlledruntime/probe
docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts
docs/lab/zq3-fdescfs-window` names four files, all h25:
`tools/lab/retained9p/pod_fixture.py` (`cde57d9b…` → **`682cdfcb…`**),
its tests `test_pod_fixture.py` and `test_pod_preflight.py`, and the
retained9p `README.md`. f25 changes Go only under
`internal/replication` and `internal/transport`; `go list -deps` shows
that none of the seven `cmd/` binaries links them. So the reused
`hfs-runtime-prep` (`2198bcaa…`) and signer (`5c76e8d2…`), built by the
zq3-r35 fill at `1a3236fd`, are reused byte for byte. Every other staged
tool (`controller.py`, `guest.py`, `host_snapshot.py`, `rocky_kernel.py`,
`rehearsal.py`, `p10-dryrun.py`, `guard-budget.py`) is unchanged
(`pins.json` `refill_r36.tools_against_r35_pin`).

| File | zq3-r35 fill → zq3-r36 | Why |
|---|---|---|
| `pod_fixture.py` (pinned in the pod template and staged to Rocky) | `cde57d9b…` → **`682cdfcb…`** | h25: `POD/rootfs` is the first positional, right before the command, for w0, w1 and the preflight; no `--dns=none`; the rootfs manifest stages `/etc/mtab` → `/proc/mounts` |
| expected pod rootfs digest (Phase 3 `PM`) | `add5bdcc…` (82 entries) → **`4591e6a2…`** (83 entries, predicted) | `scratch/predict-pod-manifest.py`: zq3-r35's real Phase 3 manifest, re-digested with the new fixture's own `canonical()`, plus the `/etc/mtab` link entry; the version, python, label, workload and directory set are unchanged. Recorded, not required (Phase 3) |
| `bundle/` runtime config / request template / volume-init | `8395ba05…` / `6d5b9adb…` / `2015cb80…` → `26a4f13f…` / `3964bceb…` / `46461d18…` | a fresh volume `de75b388-…` and sessions m0 `c6b23bcf-…`, m1 `3879ed6e-…` (lv4); the spec equals the r35 spec renamed (`8b7b6e28…`, `LiveFamilies` 92); same `hfs-runtime-prep` and signer |
| `argv/bhyve-argv.json` | `0757f30e…` → **`911371a7…`** (args `2a2afd2f…`) | the run ID and the new sessions; UEFI vars `d37b2504…` unchanged |
| `kernel/rocky-kernel-plan.json` | `6597760f…` → **`40503b59…`** | `run_id` only (files and stock default `741.35.1` equal) |
| templates: batch / bootstrap / guard argv / pod / lock-probe m0 / m1-T8 | `9415ad25` → `1c506c57`; `2b5a924c` → `13ef9975`; `b056216b` → `35d4f57e`; `11208420` → **`647725ca`**; `aff7a344` → `3dddc5e0`; `f178ec4c` → `be23efe6` | paths, bundle and kernel plan hashes; the pod template's `fixture_sha256` is `682cdfcb…`; the pod runtime pins equal zq3-r35's |
| filled bootstrap plan | `df5f8979…` → `57fb87f3…` | as the templates (F1 `6a9e5573…` unchanged) |
| `fdescfs-pins/pins.json` | `260b19a2…` → `bc096b4d…` | the committed window pins at `2eb1b46d` (equal to `1a3236fd`'s), renamed |
| stage tarballs f3 / Rocky | `9f3a84fd…` / `8eaafe4a…` → **`10a2d641…` / `7b7dcfff…`** | f3: argv record, volume-init, runtime config; Rocky: the kernel plan and `pod_fixture.py`. 35 pinned files, 5 moved (`set-stage-pins.py`); a second build gave the same bytes |
| `sh/p10-requests.py` | `d881c603…` → `0581f6c3…` | `fill-helper-pins.py refresh` rewrote its three template pins (`3dddc5e0`, `be23efe6`, `647725ca`) |
| `sh/n1-gate.py`, `sh/p5-recheck.py`, `sh/p0b-swap.py`, `sh/p1-f3.sh` | → `c4881342…`, `b15fa4ef…`, `fb2f8d61…`, `8e214c2a…` | comments and texts only: the 07:33Z facts, f3's modules 29/30. **`FACTS_TOP` stays `(80, "2026-12-15 00:55")`** |
| the other `sh/*` helpers | see `pins.json` | the rename only; `sh/guard-budget.py` unchanged (`5585c268…`) |
| `session.sh` | `2c725be1…` → **`417fef69…`** | `KP` (kernel plan), `S` (`2eb1b46d`), every `hpin` line, the watcher's pin, comments. `RPID` 27, `RLSTART` and `NG` unchanged (checked by `make-session36.py`) |
| `bin/sign_watch.py` | `ec248418…` → `076d6fe4…` | a comment on the reused signer; the pin `5c76e8d2…` and the live-mode rule unchanged |
| `run-sheet.md` | below | |
| `pins.json` | new | `refill_r36` lists every moved hash (43) against the zq3-r35 fill's files; `r36_changes` the sheet changes |

**Facts (2026-12-15 07:33:18Z, read-only).** All as expected, so no part
stopped: Rocky Running as bhyve PID 27, lstart `Tue Dec 15 05:30:56
2026`, boot `fe834313-…`, stock `5.14.0-741.35.1.el9_9` = grub default,
`next_entry` empty, dnf #80 (2026-12-15 00:55 EET) newest, stamp
2026-12-15, `authorized_keys` `48ca9084…`, python3.9 `f52d9acc…`, pod
runtime pins as zq3-r35's, UEFI vars `d37b2504…`, iormesh check clean. f3:
boot 1796721150 (2026-12-08), **`fusefs.ko` id 29 and `fdescfs.ko` id
30** (zq3-r35's Phase 1a unloaded zq3-r34's fdescfs 28/fusefs 29; its
Phase 3 stop path left them unloaded; the orchestrator loaded both again),
no fuse or fdesc mount, swap 0 used, `ssh` `6a9e5573…`, Phase 4 library
and system hashes unchanged, zroot 340G free, free 2,092,881 pages
(memory floors met with 2,596,958 pages to spare). Rocky's leftovers now
include zq3-r35's directories (evidence).

**In the sheet** (`scratch/sheet/make-sheet36.py`: the zq3-r35 sheet,
`hand36_a.py`'s history edits, the substitutions of every moved value
outside the history, then `hand36_b.py`'s edits; each edit matches
exactly once), each change with the item it answers:
- **header, rules, N1, D1, Phases 0-1a**: the R35-1 story, the unchanged
  candidate, the new pin commit, the 07:33Z facts, modules fusefs 29 /
  fdescfs 30 (brief items 1, 2, 5, 6);
- **f3 modules on an early stop (new, brief item 5):** "Phase-1a block
  2", one line that loads only a missing module with the sheet's own
  form (`kldstat -q -n … || doas -n kldload /boot/kernel/….ko; kldstat`,
  never `-f`). Every stop path between Phase 1a and Phase 4's `setup` now
  names it before Phase 12 block 3: a refused Phase 1a unload, a Phase 2
  failure, every Phase 3 stop (zq3-r35's case), Phase 4 step 0 and the
  step 1a failure path. Stops after `setup` keep Phase 4 block 7;
- **Phase 3**: `PM`'s expectation `4591e6a2…` (83 entries) and the
  digest paragraph; block 3 says it runs h25's fixed argv; the SELinux
  query's expected verdict `unavailable` (`seinfo` is not installed on
  Rocky, as zq3-r35 got; Phase 9's `ls -Zd` and `getsebool` lines need no
  `seinfo` and carry PM-3's evidence) (brief item 7);
- **Phase 10 R10-2** names this run's m1 session `3879ed6e-…` (zq3-r35's
  sheet still named zq3-r34's `caafea66-…`; brief item 4);
- **the r35 reviewers' run-day items R5-R8** (brief item 7): R5, a
  failed post-release OBSERVE keeps `RT` at the pre-release OBSERVE and is
  a finding (release-evidence rule); R6, T7's upload line names the
  `p9-virt-use-nfs` pass in its comment; R7, every `gbudget` verdict is
  read (the existing `gbudget`/`budgetok` lines, unchanged); R8, a second
  Phase 1 attempt runs the dispatch leg under `p1-rehearsal-2` names
  (comment on the leg's grant line). **R6 is a comment, not a `pneed`:**
  with `pneed p9-virt-use-nfs` on the upload line, `p10-dryrun.py run`
  failed (rc 1, three findings in Phase-10 block 8), because the dry run
  seeds no Phase 9 pass, and the fill must not change `tools/`. Phase 9's
  own `pgrant p9-virt-use-nfs` STOP already leaves T1-T11 unrun;
- **history**: "New for zq3-r36" added; zq3-r35's "New for" list and its
  refresh are marked history; the first r35 fill's "Re-pinned" and
  "Unchanged" bullets are marked superseded (r35 refresh review).

**Fixed in the fill's own tests:** `text3-tests.py`'s rules tuple (a
comment had swallowed `"f3 reboot"`, `"argv record"`, the pod-runtime and
f3 `ssh` rules; restored, one per line); `runday-diff.py` expects modules
29/30; `gate-tests.py` reads the first r35 gate from the zq3-r35 fill.

**Grep accounting** (brief item 3): the published sheet, `pins.json`
and this README were searched for `zq3-r35`, `r35`, `20261214`, zq3-r35's
volume and session IDs (`ab9bfced`, `9065e61a`, `8ecaccd8`) and
zq3-r34's m1 (`caafea66`). Every hit is history or names the candidate:
- the sheet's history region (execution notes through "New for zq3-r34"):
  the r35 IDs and `caafea66` once each, in the r35 lists;
- links and labels: the zq3-r35 fill and record links, "the r35
  rebuild"/"r35 candidate"/"r35 package" (the candidate's name), the r35
  window build, `xz3-20261214-r35` (the candidate's evidence),
  "r35 pre-mortem" and "r35 review R5-R8" (the documents);
- facts history: zq3-r35's module ids, its manifest `add5bdcc…`, its
  stop, its staged paths (named only as evidence that nothing touches),
  the first r35 fill's #79 and PID 79643 in N1 and the gate tests;
- executable lines: **no** r35 path, ID or hash (the substitutions cover
  every moved value; `p10-dryrun.py`, `fill-helper-pins.py check` and the
  stage verification would refuse a stale one).

## Checks

All checks ran on the workstation; the only host contact is named above.
Heavy steps ran in memory-capped scopes (`systemd-run --user --scope
-p MemoryMax=… -p MemorySwapMax=0`), MemAvailable above 25 GiB. No scope
was killed.

- **Candidate**: unchanged; its checks are the zq3-r35 fill's
  ([evidence](../../../../tools/integration/artifacts/evidence/xz3-20261214-r35/README.md)).
  `bin/hfs-runtime-prep`, the signer and the init helper equal the
  zq3-r35 fill's bytes; the spec equals the r35 spec renamed.
- **Phase 10 dry run past T4 (625):** `p10-dryrun.py run $D`: `rc=0`,
  `"pass": true`, 43 lines, no finding.
- **`f3-csh-lint.py run-sheet.md session.sh`:** rc 0.
- **Step 8 gate** (`scratch/step8-sheet36.py`): the 16 tests of
  `test_sheet_pass_step8.py` on the sheet's Phase 11 block 3: OK; all six
  `$W restore` lines gated.
- **Sheet text tests:** `text4-tests.py` and `text3-tests.py` (namespace
  root, no network): see the [results below](#sheet-text-tests).
- **Helper pins (0y4):** `fill-helper-pins.py refresh` (nothing left to
  refresh), `check` (`24 helpers, 4 pins, 0 findings`) and `requests`
  (`"pass": true`).
- **Helpers** (`scratch/helper-tests.sh`, `scratch/helpers-run.sh`): every
  "must pass" passes and every "must refuse" refuses, on zq3-r31's and
  zq3-r34's real records.
- **Guard budget (725):** `scratch/budget-tests.py` ALL-OK.
- **N1 gate (`scratch/gate-tests.py`): ALL-OK, 28 checks** (the real
  07:33Z records GO on 2026-12-15 until 21:25Z, STOP at 21:26Z; #81, #79
  and #78 records STOP; the first r35 fill's, the r32 fill's and r29's
  gates report `dnf_unchanged` false on the real #80 facts).
- **Fill tests:** `p0b-swap-tests.py`, `mem-floor-tests.py`,
  `evpick-tests.py`, `r29-1-tests.py`, `r29-2-tests.py`, `r29-3-tests.py`
  (namespace root): OK.
- **Live family mode:** `scratch/family-mode-check.py` 0 findings;
  `scratch/watch-test.py` 9/9 PASS.
- **Plans and negatives** (`scratch/check-plans.sh`): the unfilled
  bootstrap template refuses and the filled plan passes; the pod
  template is accepted and every stale pin, including zq3-r35's
  `pod_fixture.py` `cde57d9b…`, refuses; the r35 kernel plan refuses;
  the guard argv equals `bootstrap.py`'s.
- **Window pins:** this run's artifacts fill; every older artifact set
  and the modules-loaded state refuse (`scratch/window-synthetic.out`).
- **Stage:** `verify-stage.sh`: the paths equal zq3-r35's renamed, 35
  pinned files matched, no parent entry; a second build is identical.
- **Run-day comparison:** a fresh read-only `runday-compare.sh` at
  07:48:31Z, then `runday-diff.py`: rc 0, 0 `CHECK` lines, every verdict
  OK.
- **Repository tests at `2eb1b46d`** (the worktree, `/usr/bin/python3 -m
  unittest`): the retained9p suite **574 OK** (1 skipped); `tools/lab`:
  see the [results below](#repository-tests).
- **Fresh volume (lv4):** `make-pins.py` checks the volume and session
  IDs against every earlier run's, zq3-r35's included. They differ.
- **Private and public sheet:** `cmp` equal (`scratch/publish.sh`).
- **Secrets:** `gitleaks` on the branch (see the commit). The public
  directory holds only this README, the sheet, `pins.json` and the
  public facts. `scratch/secret-scan.py` was **not run**: it reads the
  host private keys from the runtime config, and this fill opens no key
  material.

### Sheet text tests

`text4-tests.py` **12 OK**; `text3-tests.py` **15 OK** (both under
`unshare -rn`, on this sheet, `session.sh` and this README). Their r35
allowances (T9's counts line, run-day step 6) still apply; the repaired
rules tuple now checks all ten run-day rules in both files.

### Repository tests

In the git worktree at `2eb1b46d`, `/usr/bin/python3 -m unittest`, 2G
scopes: `tools/lab/retained9p` (run from inside it) **574 OK** (1
skipped), including h25's `test_pod_fixture.py` and
`test_pod_preflight.py`; `tools/lab` (`discover -s . -p 'test_*.py'`
from inside it) **658 OK** (3 skipped), including `test_p10_dryrun`,
`test_guard_budget`, `test_fill_helper_pins`, `test_fill_delta`,
`test_csh_lint` and the sheet-pass tests. No Go test ran: the candidate
and the reused binaries are unchanged, and f25's Go is linked into no
command. `fill-delta.py` against the zq3-r35 fill says **FULL REVIEW
REQUIRED** (exit 1), as expected: the tool finds no GO-READY verdict in the
form it reads in the base's review files, the run plan moved (h25's note), and its rename turns the
referenced r35 package path into a false `candidate.package` move (the
candidate is the same `9d4d5af8…`).

## Open risks

The risks of the zq3-r35 fill stand where zq3-r35 did not retire them
([r35 README](../20261214-zq3-r35-filled-plan/README.md#open-risks)):
R34-1 is not fixed (a release failure stops the matrix, a finding); PM-1's
kernel line is not in this kernel; a25 (T7 on a kernel without cgroup
BPF); the release evidence costs up to 120 s per case; the daemon
`dd18f811…` runs for the first time in Phase 4; the rehearsal legs after
Phase 3 block 3 and Phase 9's SELinux pass have not run in a full sheet
(the dispatch-leg placement before `memgate` still wants the reviewer's
confirmation); f2's zrepl `ExecErr` on non-lab pruning.

What is new:
- **R1 the preflight runs only w0's argv.** Phase 3's pod preflight
  (`preflight_args()`) derives from w0's `run_args()`, so it checks h25's
  argv order for w0 only. **w1's `--network=container:` argv** (and its
  other joined namespaces) **and the label of the staged `/etc/mtab` link
  under enforcing SELinux in w1** are first seen on Rocky in T7 itself.
  The preflight tool cannot cheaply run a w1-form no-op: w1 joins a
  running w0, so a w1 no-op needs a w0 that stays up, which
  `pod_fixture.py preflight` does not offer; this fill does not change
  `tools/`. A w1 failure is a T7 finding (T9 follows), not a harness
  stop.
- **R2 the predicted pod digest.** `4591e6a2…` is computed offline from
  zq3-r35's manifest; only Phase 3 computes the real one. A different
  digest is not a failure, but it must be explained before `build`. The
  run plan's h25 note speaks of "the fill's read-only `pod_fixture.py
  manifest` digest": on Rocky that needs the new fixture and
  `pod_workload.py` on disk there (the manifest's closure probe runs the
  sibling workload file), which is staging, and this fill is read-only on
  Rocky. The prediction instead re-digests zq3-r35's own Rocky manifest
  run (same boot `fe834313-…`, dnf #80 newest, python3.9 `f52d9acc…`)
  with the new fixture's `canonical()`, checks that every fixture entry
  the new `fixture_entries()` writes equals zq3-r35's apart from the
  added `/etc/mtab` link, and adds that link.
- **R3 the early-stop module block is new.** It has not run on f3. It
  only loads a missing module with the sheet's own form; a refused load
  is recorded, never forced.
- **R4 R6 is a comment, not a gate** (above): T7's upload line cannot
  carry `pneed p9-virt-use-nfs` while `p10-dryrun.py` seeds no Phase 9
  pass. A follow-up task could let the dry run seed it.
- **R5 run timing and Rocky's incarnation.** A run on 2026-12-15 (Phase 5
  by 21:25 UTC) or later; any Rocky restart (new PID 27/lstart/boot) or
  f3 reboot before the run needs a new fill.

## Reviewer checklist

1. The facts in `pins.json`, `session.sh`, `sh/p5-recheck.py`,
   `sh/p1-f3.sh` and the sheet agree with [facts/](facts/)
   (`20261215T073318Z`): PID 27, lstart `Tue Dec 15 05:30:56 2026`, boot
   `fe834313-…`, UEFI vars `d37b2504…`, stock `741.35.1`, **modules
   fusefs 29 and fdescfs 30**, dnf #80 of 2026-12-15 00:55, f3 boot
   1796721150.
2. **The candidate is unchanged** (`9d4d5af8…`, daemon `dd18f811…`), and
   the pin commit `2eb1b46d`'s tools diff against `1a3236fd` is h25's four
   files only.
3. Every moved hash is in `pins.json`'s `refill_r36`, and nothing else
   moved apart from the rename and the fresh volume.
4. **Phase 3:** the pod leg pins the template `647725ca…` (fixture
   `682cdfcb…`), `PM`'s expectation is `4591e6a2…` (83 entries), and the
   SELinux line expects `unavailable`.
5. **The early-stop block** (Phase-1a block 2) and that each stop path
   between Phase 1a and Phase 4's `setup` names it before Phase 12 block
   3, and none after `setup`.
6. **R10-2** names `3879ed6e-…`, this run's m1.
7. **R5-R8** in the sheet, and whether R6 as a comment is enough.
8. The grep accounting above: no r35 or r34 value in an executable line.
9. The run-day refresh: `runday-compare.sh` runs only read-only
   commands, and `runday-diff.py`'s verdicts expect modules 29/30.
10. No key material or token is in the commit; `operator/` was never
    opened.

## Run-day refresh

The facts are of 2026-12-15 07:33Z. **The run is on 2026-12-15 (Phase 5
by 21:25 UTC) or later.** Rocky's `dnf-automatic` runs every night at
22:55 UTC, so a run on a later day has at least one nightly run between
these facts and the run, and the newest transaction may be #81 or later.
Do not rely on the nightly run having found nothing: the run day
compares, quickly and by script.

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat 2eb1b46dceb08a4476fa4736d9bcc14d5263c735 <main> -- tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window`:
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
D=/home/paul/tmp/claude/hfs-xz3-20261215-r36/zq3-r36-fill
bash $D/scratch/runday-compare.sh $D/runday-$(date -u +%Y%m%d)        # same read-only batches as the facts, pinned keys; refuses an existing directory or one under evidence/ or facts/
python3 -I -B $D/scratch/runday-diff.py $D/runday-$(date -u +%Y%m%d); echo rc=$?
```

`runday-diff.py` prints each facts file as `SAME` or `CHANGED`. In a
changed file each line is `expected` (clocks, uptime, memory and disk
figures, the timer and journal lines, process counts, the stamp's mtime
and its bare date line, the launch facts' own collection processes,
zrepl's transient `zfs` processes and zombies) or `CHECK`. Then it prints
six verdicts: dnf newest is #80, the stamp is today's local date, Rocky's
boot ID (`fe834313-…`), bhyve PID 27 with its lstart, module ids 29/30
(fusefs 29, fdescfs 30), swap 0 used. **rc 0 (no `CHECK` line, every
verdict OK) means no difference: go to step 5.** The fill's own trial at
07:48:31Z gave rc 0. Read the `CHECK` lines against this table:

| Read again (step 3) | If it differs from the fill | Pins that change |
|---|---|---|
| `dnf history` newest transaction (#80) | **#81 or later: stop for the small reviewed update below**, even if nothing pinned changed | `sh/n1-gate.py` (`FACTS_TOP`) and the sheet's N1 lines; then `session.sh` (its `hpin`); then `session.sh`'s hash in the sheet and in `pins.json`; then the checks again. hpin refuses a stale pin |
| the upgrade stamp | it must read the run day's local date | none (Phase 1 requires that day's stamp) |
| running kernel against the grub default | **the kernel split** (the transaction installed a `kernel` package): under Paul's standing approval the orchestrator may reboot Rocky cleanly onto it; then a new fill and its review | the kernel plan (stock default), the argv record, `session.sh` (`STOCK`, `RPID`, `RLSTART`, `NG`), `p5-recheck.py`, `p0b-swap.py`, the stage tarballs |
| `python3.9` SHA256 (`f52d9acc…`) | a reviewed update | its pin in Phases 1, 3 and 4 and the observer's interpreter pin |
| `podman`, `crun`, `conmon`, `seccomp.json` (SHA256 and NEVRA) | a reviewed update | `pod/pod-request.TEMPLATE.json` (derived again), then `fill-helper-pins.py refresh` (never by hand), then `hpin`, `session.sh`'s pin, `pins.json` |
| Rocky's PID (27), start time (2026-12-15 05:30:56Z) and boot ID (`fe834313-…`) | a Rocky restart: a new fill and its review | as for the kernel split, without the kernel plan |
| `authorized_keys` hash (`48ca9084…`) | stop and ask Paul | its pin in Phases 1, 4, 5x and 12 |
| the iormesh check (Phase 0 block 2) | a finding line (exit 1): the run waits, and the orchestrator coordinates | none |

On f3 the same step reads the boot time, the VM list, the modules, swap,
memory, the UEFI vars and `ssh`:
- **an f3 reboot or changed UEFI vars (`d37b2504…`):** a new fill and its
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
3. In `$D/scratch/make-session36.py` change the header text so that
   `session.sh`'s comment stays true (name `FACTS_TOP` for dnf #<ID>).
   Then `mv $D/session.sh $D/scratch/session.sh.before-<ID>` and
   `python3 -I -B $D/scratch/make-session36.py $D/session.sh`: it rebuilds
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
| Pin commit / tools snapshot | `2eb1b46dceb08a4476fa4736d9bcc14d5263c735` |
| `controller.py` / `guest.py` / `pod_fixture.py` | `b851b32601c2b8a6bfae3c36c3a6e65f3459b1890bcdedeb89ddf99f7d0abbc6` / `adb0ec3d…` / **`682cdfcbe20983dba1c32f5bfcbf7d47d4acd8ce5e1a27292021665a87f3b92e`** |
| `rehearsal.py` / `p10-dryrun.py` / `guard-budget.py` | `9760b7ce…` / `49b2f902…` / `5585c268…` |
| Candidate manifest | `9d4d5af8bd1924e223b16b9e269f1f3ea5cd6501abc565dfb5e9081b59476b08` (built from `5ecabfd8`, unchanged) |
| Daemon / kernel build ID / exporter | `dd18f811d7bf1ab280588a4ec6497788e7e18ff0772f7d26a8eb0bea83770517` / `feefd6ba…`, bzImage `c95c5de8…` / `4be8a0b9…` |
| `controlledruntime.test` / `fdescfs-namespace` | `9f9d5160…` / `94546d77…` |
| `hfs-runtime-prep` / signer | `2198bcaa…` / `5c76e8d2…` (the zq3-r35 fill's builds, reused) |
| Spec / generation | `8b7b6e28…` (LiveFamilies 92) / `107f5625…` |
| Bundle: runtime config / request template / volume-init | `26a4f13f…` / `3964bceb…` / `46461d18…` |
| Argv record | `911371a7d4d4524e2725b6383fd9f6867d2bd43298bd21bed326ca638c8c444b`, args `2a2afd2f…` (UEFI vars `d37b2504…`) |
| Kernel plan | `40503b59ff18f8c8ce818577f10b4a0425d2ecb9dd859898ab84a82167fd76e6` (stock default `5.14.0-741.35.1.el9_9`) |
| Bootstrap template / filled plan | `13ef9975…` / `57fb87f3…` |
| Batch template / guard argv / pod template | `1c506c57…` / `35d4f57e…` / `647725ca…` |
| Lock-probe templates m0 / m1-T8 | `3dddc5e0…` / `be23efe6…` |
| Window pins | `bc096b4d…` |
| Staging tarballs f3 / Rocky | `10a2d6418b2b748d41aa8494b38afcce8c457568bdfb73ca71cd3ce2d560b9d9` / `7b7dcfff5d692c93b6f4ffe2af9c95f9a30b136d2f1025dfb9837d00073b229b` |
| `session.sh` / watcher | `417fef69bd5f0c0c5d760189a3740aaf24b319b7215b30754a12e1fa22e9ac68` / `076d6fe4…` |
| Rocky `authorized_keys` | `48ca9084…` (unchanged) |

The private keys, the runtime config and the tarballs are never
committed. The operator key path is
`/home/paul/tmp/claude/hfs-xz3-20261215-r36/zq3-r36-fill/operator/operator-signing-key`.
The bundle's request template names this path. The empty `0700`
directory exists and was never opened by the fill. The orchestrator
copies the key there only after this fill's review passes, and removes
the copy in Phase 12 block 3 and on every stop path after the copy.
