# zq3-r39 filled run inputs (2026-12-16)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r38 fill](../20261216-zq3-r38-filled-plan/README.md) ·
[zq3-r38 record](../20261216-zq3-r38/README.md) ·
[R38-3](../../R38-3-recall-blocked-domain.md) ·
[r39 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261216-r39/README.md)

These are the run inputs for `zq3-r39`, the thirty-ninth attempt of zq3:
Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on the
workstation from the **pin commit
`3a1d23e1b2d2d5fea2a0129acf4bf80aaed15900`** (`main` `1a9c605b` after
v35, w35, x35, 435 and the normalnode lint fix, plus y35's r39 pins; it
is in `main`'s history since y35's merge `d65b54a7`).

**zq3-r39 is the zq3-r38 fill refreshed on a NEW candidate.** zq3-r38
(2026-12-16, the r38 candidate) passed T1-T4 and T8. T7 ran for the
first time and failed on its pod harness (R38-1: w1's `--ipc=container:`
join of a non-shareable w0; R38-2: a `sit0` link in w0's network
namespace). T6 was unrun. T9 came out `inconsistent` (R38-3): m1's
re-read, 5.3 s after the CALL, timed out behind an ALL-scope recall that
waited for the blocked m0, which held two leases with T7's w0 left in
place. T10 and T11 were unrun.

The candidate is now **the r39 rebuild `9cd7f951…`** (task y35, from
`1a9c605b`), referenced in `/home/paul/tmp/claude/hfs-xz3-20261216-r39/package`
(not copied):
- **CGO daemon, new bytes:** `597d6ad7…` (GNU build ID `e0cee6d5…`,
  12,304,048 bytes). It adds w35 (a participant that stays silent in
  RECALL for 60 s and holds only observation leases is fenced and those
  leases are revoked), x35 (token-free lease rows in OBSERVE), 435's R11
  serve path (off by default; the zq3 spec does not enable it) and the
  normalnode lint fix;
- **guest kernel, reused:** bzImage `067fae10…`, build ID `04b09fb2…`
  (booted in zq3-r38);
- **exporter, reused:** `4be8a0b9…`.

**The daemon has not run on the lab.** Phase 4 step 1a qualifies it on
f3; READY, `usable` and the watcher's two signatures are its first real
use. A failure there is a finding against the new daemon.

**y35's gate is cleared.** The candidate's `controlled_received
--scenario both` passed 33 of 33 (rc 0, 2876 s), and y35's cloud review
passed. y35 is merged (`main` `7c474215`). This fill was started while
that run was still going and was first written as provisional; the
orchestrator cleared the gate before publication. **The run's gate is
now this fill's own review.**

**The pin stays `3a1d23e1`.** `git diff --stat 3a1d23e1 7c474215 --
tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts
docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window` names two files:
`tools/lab/test_build_fdescfs_window_artifacts.py` (a test, y35's review
note) and the r39 evidence README. No pinned or staged file moves, so
the fill was not re-pinned; its branch stays on `3a1d23e1` (re-pinning
would regenerate the snapshot, `session.sh` and the sheet for a test
file only).

**High-water mark: T1-T4, T6, T8-T10** (zq3-r36). **To move it, zq3-r39
must do one of these:**
- run T7 to a result: a pass or a classified T7 finding;
- or observe T11 as **"K04 (host-exchange, weaker)"** (035), or on the
  data-probe basis.

Passing the other steps again does not move it. The order stays t25's
T7-early order: **T1-T4, T7, T6, T9, T10, T11, T8**. New: T9 runs only
behind its precondition (below).

**No per-run GO.** Paul's standing approval of 2026-12-13 (`AGENTS.md`)
means the run needs only this fill's review. The answers given for
zq3-r31, zq3-r33 and zq3-r34 stand and are not reopened:
- (a) the helper-refusal rule;
- (b) the memory rule on both Phase 0b paths, with Phase 6 the hard gate;
- (c) live family mode, `LiveFamilies` 92.

The operator key is copied only after the review passes.

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was read-only, through f3 with the pinned host keys:
- the facts at 2026-12-16 12:41:17Z (`facts/STAMP` `20261216T124117Z`),
  including:
  - one read-only run of the repository's iormesh check (clean, exit 0);
  - a read-only Rocky disk check (`facts/rocky-disk-…`);
  - the package-update hold scripts' SHA256 (Rocky `ab71de6c…`, f3
    `51584506…`, as expected) and podman's container list (none in the
    default storage; zq3-r38's preserved w0 is listed by name only from
    its own run storage);
- one run-day comparison (`scratch/runday-compare.sh`) at 13:16:32Z, rc 0
  against these facts.

Nothing was written on a host. No VM was started, stopped or rebooted,
and no module, swap or mount changed. The staged files of zq3-r35 to
zq3-r38 and zq3-r38's preserved T7 container `hfs-zq3-zq3-r38-w0` were
left alone. No key file was opened, no `operator/` content was read, and
no `stdout.log` with release tokens was read.

| | |
|---|---|
| Cases that run, in order | T1, T2, T3, T4, **T7, T6**, T9, T10, T11, T8 (t25). T7 only while `gbudget T7early` says GO; T6 only after `t7_pass` exactly `True` or a T7 that never started, and only while `gbudget T6late` says GO; **T9 only behind its precondition** |
| Deferred | T5 `mapped-pressure` (z64). T6b stays recorded as unsupported |
| Family mode | **live, `LiveFamilies` 92** (tx4) |
| Candidate | **the r39 rebuild `9cd7f951…`** (new daemon `597d6ad7…`, never run on the lab; kernel and exporter r38's; package referenced) |
| Volume | **new**: volume `34ca8a6a-…`, sessions hfs0 (m0) `5b9613a3-…`, hfs1 (m1) `675fb88b-…`; never an earlier run's (lv4) |
| Run timing | **2026-12-16 (Phase 5 by 21:25 UTC) or later** (facts of 2026-12-16 12:41:17Z). A later day has at least one nightly dnf run between these facts and the run; the [run-day refresh](#run-day-refresh) is a quick scripted comparison |

## What changed since zq3-r38

Every file was regenerated with the zq3-r38 method:
- `scratch/port39.py` and `scratch/shift39.py` for the rename
  (`zq3-r38` → `zq3-r39`, the guard root `hfs-20261216-zq3r39-fdq`, the
  fill paths, the package and window build paths of the r39 run root);
- then the generators, in this order:
  - `scratch/build-tools.sh` (Go, 6G scope);
  - `make-bundle.sh`, `make-argv.sh`, `make-kernel-plan.sh`;
  - `derive-templates.py`, `fill_plan.py` (via `check-plans.sh`);
  - `scratch/window-pins.sh`;
  - `build-stage.sh` after `set-stage-pins.py`, then `verify-stage.sh`;
  - `fill-helper-pins.py refresh`;
  - `make-session39.py`;
  - `scratch/sheet/make-sheet39.py`, then the Phase 10 dry run;
  - `make-pins.py` after `scratch/edit-make-pins39.py`.

No pinned value was edited by hand where a generator exists. The
candidate was not rebuilt; every candidate-dependent line, digest and
stage tarball comes from the package by the generators.

**Pin commit `dcbeb0c8` → `3a1d23e1`.** Every `tools/` change since
`dcbeb0c8` (`git diff --stat dcbeb0c8 3a1d23e1 -- tools/`: 20 files),
and what the fill did with it:

| Tool | `dcbeb0c8` → `3a1d23e1` | By | Fill |
|---|---|---|---|
| `retained9p/pod_fixture.py` | `682cdfcb…` → **`c79847c5…`** | v35 (w0 `--ipc=shareable`; the both-container preflight; `sit0` only with the booted kernel's `IPV6_SIT`) | staged (Rocky tarball); the pod template's `fixture_sha256` (derived); h25's `682cdfcb` refuses (`scratch/pod-negatives.out`); Phase 3's preflight text and T7's `t7-sit.json` line |
| `retained9p/correlate.py` | `90ded43f…` → **`31421d12…`** | x35 (`lease_summary()`) | re-pinned in the Phase 0 list and `pins.json`; the new helper `sh/p10-t9-quiesced.py` loads it by path |
| `retained9p/controller.py` | `2f43619b…` → **`6d979a9c…`** | y35 (admits `9cd7f951`, supersedes `8a8770b9`) | re-pinned in the Phase 0 list; `controller.py check` refuses every older candidate, r38's included (`scratch/check-plans.out`) |
| `retained9p/rocky_kernel.py` | `ff0c29cd…` → **`52a64439…`** | y35 | staged; the kernel plan is refilled from the r39 package (`0e0b9c84…`); r38's and r35's plans refuse (`scratch/make-kernel-plan.out`) |
| `build-fdescfs-window-artifacts.sh`, the window `pins.json` and `build-record.json` | moved | y35 | `fdescfs-pins/pins.json` `54e1c6a9…` from the committed pins; only the three artifact hashes differ from zq3-r38's renamed pins; the r38 artifact set refuses (`scratch/window-synthetic.out`) |
| tests (`test_correlate.py`, `test_pod_fixture.py`, `test_pod_preflight.py`, `test_fd_attr.py`, `test_preparation.py`, `test_rocky_kernel.py`, `test_fdescfs_window_plan.py`) | moved | the same tasks | run at `3a1d23e1` (below) |
| `retained9p/README.md`, `tools/integration/**` (the r38 and r39 evidence, `artifacts/README.md`, `linux9p/README.md`, c35's `et4_test.inc`) | moved | v35, x35, y35, c35 | documents and the candidate's inputs; nothing in the fill runs them |

`guest.py` (`bdfd9ffe…`; in neither stage tarball, r38 review N2), `guard-budget.py` (`9c53b72d…`),
`p10-dryrun.py` (`45950bd0…`), `host_snapshot.py`, `rehearsal.py`,
`observer_key.py`, `sheet-pass.py`, `fill-helper-pins.py` and
`f3-csh-lint.py` did not change.

**`hfs-runtime-prep` and the signer are rebuilt** at `1a9c605b`, the
daemon's own source (`scratch/build-tools.sh`: unmodified private clone,
go1.27.4, `-trimpath`, CGO, VCS-stamped `vcs.modified=false`; a second
build with `-a` gave the same bytes):
- prep `414c3ec2…` → **`602877ae…`**;
- signer `93634006…` → **`91c8b49b…`**.

`git diff 1a9c605b 3a1d23e1` over `*.go`, `go.mod` and `go.sum` is empty,
so the pin commit has the same Go tree; the build is still at the
daemon's commit because the VCS stamp is part of the binary.

| File | zq3-r38 fill → zq3-r39 | Why |
|---|---|---|
| `bin/hfs-runtime-prep` / signer | `414c3ec2…` / `93634006…` → **`602877ae…` / `91c8b49b…`** | rebuilt at `1a9c605b` (above) |
| `bin/sign_watch.py` | `a684e6a0…` → `65b971a5…` | the new signer pin, run ID, comments; the live-mode rule unchanged |
| spec | `5de69268…` → `366c3b58…` | the r38 spec renamed (`SPEC-EQ-R38-RENAMED`), `LiveFamilies` 92 |
| `bundle/` runtime config / request template / volume-init / generation | `14bd53c8…` / `d8c9b6cf…` / `23a7a6c3…` / `708e4cbd…` → `277ffd43…` / `606c333c…` / `4f32beca…` / `10f4173f…` | a fresh volume `34ca8a6a-…` and sessions m0 `5b9613a3-…`, m1 `675fb88b-…` (lv4) |
| `argv/bhyve-argv.json` | `57e2e473…` → **`5847dbef…`** (args `87374d73…`) | run ID, sessions, **UEFI vars `2f0ec42d…` → `c702b66e…`** (zq3-r38's Phase 12 booted Rocky again) |
| `kernel/rocky-kernel-plan.json` | `28eee72d…` → **`0e0b9c84…`** | the r39 manifest and run ID; the kernel files are r38's; stock default `741.35.1` |
| templates: batch / bootstrap / guard argv / pod / lock-probe m0 / m1-T8 | `096a9e1f` → `b8963315`; `3f335ee0` → `3934477f`; `4c945842` → `80a56a3b`; `2d6bf53c` → `2d035f37`; `dbb55592` → `9e42acb7`; `11760794` → `b68f145d` | paths, bundle, kernel plan, candidate, daemon, `pod_fixture.py`; the pod runtime pins equal zq3-r38's (#81, held) |
| filled bootstrap plan | `ba85b03a…` → `9d56bed2…` | as the templates (F1 `6a9e5573…` unchanged) |
| `fdescfs-pins/pins.json` | `c4072b1c…` → `54e1c6a9…` | y35's committed window pins, renamed |
| stage tarballs f3 / Rocky | `de8f6933…` / `9e822cb7…` → **`ccfa7dac…` / `e28a736f…`** | 35 pinned files, 9 moved: daemon, `controlledruntime.test`, `fdescfs-namespace`, argv record, volume-init, runtime config, `rocky_kernel.py`, kernel plan, `pod_fixture.py`; a second tar run gave the same bytes |
| `sh/p10-t9-quiesced.py` | new: **`036d7ec2…`** | the T9 precondition (b), R38-3 (below); 25 helpers now |
| `sh/p10-requests.py` | `d64edc3a…` → `f1a040c1…` | `fill-helper-pins.py refresh` rewrote its three template pins |
| `sh/p4-observer.py` | `fbb00cfe…` → `1fc8bd44…` | `DAEMON_SHA256` `597d6ad7…` |
| `sh/p5-recheck.py` | `6176d300…` → `8f960dbe…` | `LSTART = "Wed Dec 16 08:43:08 2026"` |
| `sh/n1-gate.py`, `sh/p0b-swap.py`, `sh/p1-f3.sh`, `sh/p5-estimate.py`, `sh/recalls.py` | see `pins.json` | comments for the 12:41Z facts (PID 71172, modules 32/33); `p5-estimate.py`'s `ps -p 71172`; `FACTS_TOP` still `(81, "2026-12-16 00:55")` |
| the other `sh/*` helpers but `guard-budget.py` | see `pins.json` | the rename only |
| `session.sh` | `1cccb21f…` → **`03508988…`** | `RPID` 71172, `RLSTART`, `NG --rocky-pid 71172`, `KP`, `S` (`3a1d23e1`), the signer and every `hpin` line (27: watcher, signer, 25 helpers), comments |
| `run-sheet.md` | below | |
| `pins.json` | new | `refill_r39` lists every moved hash against the zq3-r38 fill's files; `r39_changes`; `t9_precondition_r38_3` |

**Facts (2026-12-16 12:41:17Z, read-only).** All as expected; nothing
stopped the fill.

Rocky:
- Running as bhyve PID **71172**, lstart `Wed Dec 16 08:43:08 2026`
  (zq3-r38's Phase 12 restart), boot `d77841a9-…`, up 3:58;
- stock `5.14.0-741.35.1.el9_9` = grub default = `saved_entry`,
  `next_entry` empty; SELinux Enforcing;
- **dnf still #81** (2026-12-16 00:55 EET), stamp 2026-12-16;
  `needs-restarting -r` **rc 0**; the t35 hold keeps `kernel*`,
  `podman*` and `crun*` (hold script `ab71de6c…`);
- `authorized_keys` `48ca9084…` (zq3-r38's restore wrote the same
  bytes; mtime 2026-12-16 08:42Z);
- the pod runtime (python3.9, podman 5.8.5-6, crun, conmon,
  seccomp.json) has the hashes the zq3-r38 fill pinned, so the pod
  template's runtime pins are unchanged (`facts/rocky-pod-runtime-…`);
- UEFI vars `c702b66e…`;
- iormesh check clean (other-netns PID 772);
- memory 11,697 MB total, 11,230 MB available.

**Rocky disk:**
- `/` (XFS) has **46.58 GB** free (30% used); `/root`, `/var/tmp`,
  `/var/lib/containers` and `/tmp` are all on it;
- `/boot` has 327 MB free;
- `/home` has 5.2 GB free (**97% used**). The run writes nothing there.

The leftovers of zq3-r8 to zq3-r38 are listed (evidence; each run
directory is under 20 MB, zq3-r38's `/var/tmp` one 19.7 MB).

f3:
- boot 1796721150 (2026-12-08);
- **`fdescfs.ko` id 32 and `fusefs.ko` id 33** (zq3-r38's Phase 4 loaded
  them and its run left them loaded), no fuse or fdesc mount;
- every VM but rocky Stopped, `/dev/vmm` only rocky, swap 0 used;
- `ssh` `6a9e5573…`; Phase 4 library and system hashes unchanged;
- hold script `51584506…`;
- zroot 326 GB available;
- free 2,351,774 pages: the memory floors are met with 2,715,835 pages
  to spare (1,848,717 without the ARC).

**In the sheet** (`scratch/sheet/make-sheet39.py`). It starts from the
zq3-r38 sheet, which must equal the committed one, and applies:
- `hand39_a.py`'s history edit: "New for zq3-r39";
- the substitutions of every moved value outside the history (190
  applied), including the r38 → r39 package and window build trees, the
  build ID and the Rocky incarnation;
- then `hand39_b.py`'s whole-block replacements, exact single-match
  edits and the one regex edit (each must match once).

The edits, item by item from the brief:

| Item | Where |
|---|---|
| New daemon qualified for the first time | header; candidate parts; Phase 4 step 1a (`p4-observer.py` pins `597d6ad7…`; the r38 daemon `8c936d1e…` refuses, `scratch/helper-tests.out`); run-log line "New daemon" |
| **v35, T7 preflight:** the 025 pod preflight starts both T7 containers on stock Rocky in Phase 3, before `stop-rocky`; the T7 verdict records the guest's `IPV6_SIT` | Phase 3 block 3 text and comments; T7 text; the "T6 after T7" check block's second line (`t7-sit.json`: `t7_pass`, `IPV6_SIT`, `accepted_links`, `failures`); run-log lines "Phase 3 pod preflight (v35)" and "T7 sit0 (v35)" |
| **T9 precondition (default decision, R38-3)** | a new non-dry-run block "Phase-10 T9-precondition pods" before block 9 with its outcome table; block 9's `p10-t9-quiesced.py`, `pgrant t9-quiesced` and `pneed t9-quiesced` on the ARM line; the T9 and T10 text; every path into T9 ("T6 after T7", `T7early`/`T6late` STOP) now goes to the precondition block; run-log line "T9 precondition" |
| **x35:** the lease summary before T9's ARM and after T10's quiesce | block 9 (`t9-pre-arm-leases.json`) and block 10 (`t10-post-quiesce-leases.json`), the run plan's `jq` lines verbatim; `jq` reads only OBSERVE JSON |
| **w35:** T9's re-read at least 70 s after CALL returns | block 9's wait line before the re-read (`t9-reread-wait.txt` records both times); T9's budget row and the budget text |
| **D-4:** T9's re-read output is tee'd | block 9's re-read line keeps `| tee $E/t9-reread.json` and needs `t9-reread-wait.txt` |
| **D-1..D-5** (zq3-r38's run-log deviations) | D-1: the `argv.py verify` line prints `rc=`; D-2: Phase 7's `k04-baseline.json` line prints `rc=`; D-3: the T9 ARM command line prints `rc=`; D-4 above; D-5: block 10's `RST=` line prints `RST=none …` on an empty command file instead of a traceback, and the text says not to run the `f3 "doas -n $RST"` line then |
| u25, w25, 035, z25 lines | carried unchanged (the dry run's required patterns still match) |
| zq3-r38 fill review items | the RUN-DAY items and N1, N4, N5, N9 in "Run-day items from the zq3-r38 fill review"; N2 and N3 in this README's tools table; N6 where the fill touched prose; N7 (text checks on `run-sheet.md`) and N8 (grep accounting of the private fill too) below |
| Facts | N1 (#81 still), D1 (modules 32/33; the r38 window artifacts refuse), Phases 0b, 1, 1a, 5 (memory), 7 (vars) |

### The T9 precondition (default decision, R38-3)

Paul's standing rule "always assume the default" (2026-12-15) applies;
this is the smallest fail-closed rule that avoids R38-3's setup, recorded
here, in the sheet and on zq3. Immediately before T9's ARM:

- **(a) no T7 container is running.** A token-free, read-only `podman ps`
  on this run's pod storage (`/var/tmp/hfs-zq3-zq3-r39/pod`, the
  fixture's own podman environment and global flags) filtered to
  `hfs-zq3-zq3-r39-` names, and a count of `conmon` processes with those
  names. The block's first line must print exactly `running=0` and
  `conmon=0`. If not, **one reviewed bounded wait** (at most 8 × 30 s,
  about 285 s, for a normal exit; T7's workload ends by itself within
  240 s of its start). Never a kill, `podman stop`/`rm -f` or unmount.
  This block needs Rocky, so it is not in the dry run; it is an operator
  rule with its table, not a `pneed` gate.
- **(b) the pre-ARM OBSERVE passes `correlate.py`'s own `quiesced()`**
  (`Leases` 0, `Reservations` 0, `Recall` false, `Matches` true: the rule
  T10 applies before RESTART). `sh/p10-t9-quiesced.py` loads the
  snapshot's `correlate.py` by path, prints one JSON line with the counts
  and x35's lease summary, and exits 0 (quiesced), 3 (not quiesced) or 2
  (unusable). The ARM line needs the pass `t9-quiesced`, granted only on
  `"quiesced": true`.

If either is not met: **do not ARM.** T9, T10 and T11 are recorded as
unrun for that reason (a run-procedure outcome, not a candidate finding);
T8 runs if its request `$E/lock-m1-t8.json` exists; then Phase 11 with
the runtime serving.

Checked on real evidence (`scratch/t9-quiesced-tests.out`, 10 of 10):
zq3-r36's pre-ARM OBSERVE (`Leases` 0) exits 0; zq3-r38's (`Leases` 1)
and its post-quiesce (`Leases` 2, `Recall` true) exit 3; synthetic
`Reservations` 1, `Recall` true and `Matches` false exit 3; not OBSERVED,
after a RESTART, a missing file and not-JSON exit 2. The pod check was
syntax-checked (`bash -n`) only; it never ran against podman (R3).

### Correctness notes from the fill's own checks

- The first form of the w35 wait line used `stat -c %Y + 70`. The dry
  run printed `waited_s=69`: `stat` rounds the CALL's end down to the
  second, so the re-read could start 69.x s after it. The line now waits
  for `+ 71`; the dry run prints `waited_s=71`.
- Fill tests carried from zq3-r38 still named the r38 fill's 06:51Z
  facts files and PID 52670 (`p0b-swap-tests.py`, `r29-1-tests.py`,
  `text3-tests.py`) and failed on the missing files; they now use the
  12:41Z facts, PID 71172 and its lstart, and pass. `text3-tests.py`'s
  block 9 test now names each new r39 line (x35, the precondition
  helper, its `pgrant`, the gated ARM, the w35 wait, the gated re-read)
  and checks their order.
- `pod-negatives.py`: `check_runtime` against the #81 facts accepts this
  fill's and zq3-r38's templates (the same runtime pins) and refuses
  zq3-r37's (podman 5.8.5-5).

## Checks

All checks ran on the workstation; the only host contact is named above.
Heavy steps ran in memory-capped scopes (`systemd-run --user --scope -p
MemoryMax=… -p MemorySwapMax=0`, Go 6G, Python 2G), with MemAvailable
checked at 8 GiB or more first (about 26 GB at the last check). No
scope was killed.

- **Builds:** `scratch/build-tools.sh`: the two builds are equal, the
  VCS revision is `1a9c605b`, unmodified.
- **Phase 10 dry run** (`p10-dryrun.py run $D`): `rc=0`, `"pass": true`,
  **49 lines** (zq3-r38: 44; new: x35 ×2, the precondition helper, its
  `pgrant`, the w35 wait), no finding. The first line is `gbudget
  T7early`.
- **`f3-csh-lint.py run-sheet.md session.sh`:** rc 0.
- **Step 8 gate** (`scratch/step8-sheet39.py`): the 16 tests of
  `test_sheet_pass_step8.py` on the sheet's Phase 11 block 3 pass, and
  all six `$W restore` lines are gated.
- **Sheet text tests** under `unshare -rn` in a 2G scope, with
  `R1_SHEET=run-sheet.md`: `text4-tests.py` 12 tests OK;
  `text3-tests.py` 15 tests OK with `R3_README` this published README.
- **Helper pins (0y4):**
  - `fill-helper-pins.py refresh`: three template pins rewritten;
  - `check`: `25 helpers, 4 pins, 0 findings`;
  - `requests`: `"pass": true`.
- **Helpers** (`scratch/helper-tests.sh`, `scratch/helpers-run.sh`):
  every "must pass" passes and every "must refuse" refuses, on zq3-r31's
  and zq3-r34's real records. New negatives: the r38 daemon `8c936d1e…`
  and the r38 fill's lstart refuse; the new helper runs on zq3-r31's
  baseline (exit 0).
- **T9 precondition helper** (`scratch/t9-quiesced-tests.py`): ALL-OK,
  10 cases.
- **Guard budget** (`scratch/budget-tests.py`): ALL-OK.
- **N1 gate** (`scratch/gate-tests.py`): ALL-OK, 31 checks (past the
  21:25Z last GO minute, the nightly window, synthetic #82 and the #80,
  #79, #78 records STOP; the zq3-r37, r35, r32 and r29 fills' gates
  refuse the real #81 facts).
- **Fill tests**, under `unshare -rn`: `p0b-swap-tests.py` (31),
  `mem-floor-tests.py`, `evpick-tests.py`, `r29-1-tests.py` (8),
  `r29-2-tests.py` and `r29-3-tests.py` all pass.
- **Live family mode:** `scratch/family-mode-check.py` 0 findings;
  the watcher test 9/9 PASS.
- **Plans and negatives** (`scratch/check-plans.sh`):
  - the unfilled bootstrap template refuses and the filled plan passes;
  - every older candidate refuses at `controller.py check`, r38's
    `8a8770b9` first;
  - pod: the template is accepted; h25's `682cdfcb`, `cde57d9b`,
    `7c1e545f` and the older fixture pins refuse;
  - bootstrap fd_attr negatives refuse: r38's manifest, daemon and
    kernel plan, r37's plan, and the older ones;
  - the guard argv equals `bootstrap.py`'s.
- **Window pins** (`scratch/window-pins.sh`): against zq3-r38's renamed
  pins only the three artifact hashes differ; this run's artifacts fill;
  the r38, r35, r32 and older sets and the modules-loaded state refuse
  (`scratch/window-pins.out`, `scratch/window-synthetic.out`).
- **Stage** (`verify-stage.sh`): paths equal zq3-r38's renamed, 35
  pinned files match, no parent entry, a second tar run is identical.
- **Hash lists:** the 27 `hpin` entries of `session.sh` and the 15
  `sha256sum` lines of the sheet's Phase 0 list check OK.
- **Run-day comparison:** `runday-compare.sh` at 13:16:32Z (with the new
  hold and podman batches), then `runday-diff.py`: **rc 0**, 0 `CHECK`
  lines, every verdict OK (#81, today's stamp, boot `d77841a9-…`, PID
  71172 with its lstart, modules 32/33, both hold hashes, no zq3-r39
  container, swap 0).
- **Repository tests at `3a1d23e1`**: [below](#repository-tests).
- **Fresh volume (lv4):** `make-pins.py` checks the volume and session
  IDs against every earlier run's, zq3-r38's included.
- **Private and public sheet:** `cmp` equal.
- **Secrets:** `gitleaks` on the branch (see the commit). The public
  directory holds only this README, the sheet, `pins.json` and the
  public facts. `scratch/secret-scan.py` was **not run**: it reads the
  host private keys from the runtime config, and this fill opens no key
  material.

### Repository tests

Run in the worktree at `3a1d23e1` (clean), each in a 2G scope, with
`python3 -B`:
- `tools/lab/retained9p`: `python3 -B -m unittest`: 619 tests, OK (1 skipped), rc 0
  (`scratch/ut-retained9p.out`);
- `tools/lab`: `python3 -B -m unittest discover -s . -p 'test_*.py'`:
  670 tests, OK (3 skipped), rc 0 (`scratch/ut-toolslab.out`).

## Open risks

The risks of the zq3-r38 fill stand where zq3-r38 did not retire them
([r38 README](../20261216-zq3-r38-filled-plan/README.md#open-risks)).

What is new or moves to the front:
- **R1, the new daemon never ran on the lab.** `597d6ad7…` was built and
  admitted offline only. Phase 4 step 1a qualifies it under the guard; a
  failure there stops before Phase 5. READY, `usable` and the watcher's
  signatures are its first real use. 435's serve path is off in this
  spec.
- **R2, whether m0 drains its leases before T9.** zq3-r38's pre-ARM
  OBSERVE showed `Leases` 1 with w0 left in place; zq3-r36's showed 0.
  With v35's T7 the containers should exit and m0 should hold no lease,
  but nothing proves it before the run. If (b) is not met, T9, T10 and
  T11 stay unrun, which keeps the high-water mark where it is. The
  precondition never releases a lease by hand.
- **R3, the stock preflight does not cover the guest.** Phase 3's
  preflight starts both containers on stock Rocky, so these are first
  seen in T7 itself: the hfs m0 bind mount in a container on the r38
  kernel; that kernel's `/proc/config.gz`, `if_inet6` and `fib_trie` as
  the fixture reads them (the `sit0` rule); w1's IPC and network joins on
  that kernel; the `/etc/mtab` label under enforcing SELinux on 9p; the
  cgroup v2 device/BPF setup crun does for each container on that kernel
  (w0's ran once, in zq3-r38; w1's own scope and the pair under
  `--ipc=shareable` never ran on the guest kernel; Phase 3 exercises it
  on the stock kernel only). A `bpf_prog_load` or devices-cgroup error is
  a T7 finding (sheet T7 text). Any
  failure is a T7 finding, never a harness stop: T6 is then unrun and the
  T9 precondition follows. The pod check of (a) is new and ran only
  locally (stand-ins), not on Rocky.
- **R4, w35's 60 s fence could fire on a live guest during a daemon
  stall.** A participant that is alive but silent in RECALL for 60 s
  while holding only observation leases (for example during a long
  daemon or guest pause) is fenced and its leases revoked. In this run
  that would show as a `fenced` recall row or `Fenced` above 0 in an
  OBSERVE outside T9/T10; record it as a finding with x35's rows. It
  does not stop the matrix by itself.
- **R5, the w35 wait costs time.** At most 71 s, inside T9's 405 s
  slack (about 333 s remain); the precondition's pod wait (about 285 s
  at worst) runs before `gbudget T9`, which charges it. Worst case of
  the whole window 7009 s on paper (the worst cases never all fit; the
  budget lines decide).
- **R6, R37-1 may repeat.** Unchanged from zq3-r38: an `eagain-exit`
  line names a guest `EAGAIN`; a release failure stops the matrix (225);
  no `stdout.log`, and `wall_ns` is not the error time.
- **R7, run timing and Rocky's incarnation.** The run is on 2026-12-16
  (Phase 5 by 21:25 UTC) or later. Any Rocky restart (a new PID 71172,
  lstart or boot) or an f3 reboot before the run needs a new fill.

## Reviewer checklist

1. The facts in `pins.json`, `session.sh`, `sh/p5-recheck.py`,
   `sh/p1-f3.sh`, `sh/n1-gate.py`, `sh/p0b-swap.py`'s callers and the
   sheet agree with [facts/](facts/) (`20261216T124117Z`): PID 71172,
   lstart `Wed Dec 16 08:43:08 2026`, boot `d77841a9-…`; UEFI vars
   `c702b66e…`; modules fdescfs 32, fusefs 33; dnf #81; f3 boot
   1796721150.
2. **The candidate is `9cd7f951…`** (daemon `597d6ad7…`, kernel
   `04b09fb2…`/`067fae10…` and exporter `4be8a0b9…` reused). The stage
   tarballs carry its files (9 moved), and `controller.py` and
   `rocky_kernel.py` refuse the r38 candidate.
3. **The T9 precondition:** the pods block's check line is token-free
   and read-only, its wait is bounded and runs once, and nothing kills,
   removes or unmounts; block 9's ARM line cannot send without
   `t9-quiesced`; `p10-t9-quiesced.py` uses `correlate.py`'s own
   `quiesced()`; every path into T9 goes through the block.
4. **x35, w35, D-4, D-1..D-5:** the two lease `jq` lines equal the run
   plan's; the wait line waits at least 70 s after the CALL; the re-read
   is tee'd; the five deviations are fixed where the sheet caused them.
5. **v35:** Phase 3's preflight text, the T7 text, `t7-sit.json`.
6. **u25, w25, 035, z25:** unchanged lines.
7. **Rebuilt tools:** prep `602877ae…`, signer `91c8b49b…` at
   `1a9c605b`; the watcher and `hpin` pin the signer.
8. **Pin commit `3a1d23e1`:** every `tools/` change since `dcbeb0c8` is
   in the table above; `7c474215` moves no pinned file.
9. Every moved hash is in `pins.json`'s `refill_r39`.
10. The grep accounting below.
11. The run-day refresh expects #81, boot `d77841a9-…`, PID 71172 and
    modules 32/33.
12. No key material or token is in the commit, and `operator/` was never
    opened.

## Grep accounting

The published sheet, `pins.json` and this README (all three also the
private fill's, which equal them) were searched for `zq3-r38`, `zq3-r37`,
`zq3-r36`, zq3-r38's volume and session IDs (`2473133e`, `498c0cce`,
`ef3b0e5b`), the guard-root word `zq3r38`, the r38 window build
`xz3-20261215-r38`, the r38 run root `hfs-xz3-20261215-r38` and the old
values:
- the r38 candidate `8a8770b9`, its daemon `8c936d1e`;
- prep `414c3ec2`, signer `93634006`, watcher `a684e6a0`;
- PID 52670, boot `d511a499`, UEFI vars `2f0ec42d`;
- the old fill hashes `57e2e473`, `28eee72d`, `1cccb21f`, `de8f6933`,
  `9e822cb7` and `c4072b1c`.

Hit counts (sheet / `pins.json` / README):
- `zq3-r38` 112 / 53 / 35, `zq3-r37` 30 / 10 / 2, `zq3-r36` 48 / 12 / 3;
- `8a8770b9` 6 / 21 / 2, `8c936d1e` 9 / 1 / 2 (Phase 4 step 1a's
  refused-daemon negative among them);
- `93634006` 1 / 1 / 2, `414c3ec2` 0 / 1 / 2, `a684e6a0` 0 / 1 / 1;
- `52670` and `d511a499` 2 / 1 / 0 each, `2f0ec42d` 1 / 2 / 1;
- `57e2e473`, `28eee72d`, `1cccb21f`, `de8f6933`, `9e822cb7` and
  `c4072b1c` 0 / 1 / 1 each (`refill_r39`'s pairs and the tables here);
- `2473133e` 0 / 1 / 0 (`pins.json`'s list of volumes never reused);
- `xz3-20261215-r38` and `zq3r38` 1 / 0 / 0 and 1 / 1 / 0;
  `498c0cce`, `ef3b0e5b` and `hfs-xz3-20261215-r38` 0.

Every hit is history:
- **the sheet's history region** ("New for zq3-r38", now history, and
  "New for zq3-r39", the kept decisions and reviews): earlier runs'
  candidates, pins, PIDs, boots, vars and the r38 evidence link
  (line 2072);
- **facts history:** line 2779 (the r38 fill's 06:51Z facts), the UEFI
  vars history (line 4819), the old signer named as not matching (line
  4878), zq3-r38's run and Phase 12 restart, R38-1 to R38-3;
- **`pins.json`:** `refill_r39`'s old → new pairs, the volume list, the
  candidate's `supersedes` and refusal texts;
- **this README:** the change tables (old → new) and the text above.

**Executable lines carry no old path, ID or hash.** An awk pass over the
sheet's code blocks, ignoring comment lines, found two hits, both in
trailing comments:
- line 3800: the pod digest "as measured in zq3-r36's to zq3-r38's
  Phase 3";
- line 3846: the `seinfo` note.

A stale value would also be refused by:
- `p10-dryrun.py`;
- `fill-helper-pins.py check`;
- the `hpin` and Phase 0 hash lists (`sha256sum -c`, all OK);
- the stage verification;
- the candidate, kernel-plan and window negatives.

## Run-day refresh

The facts are of 2026-12-16 12:41Z. **The run is on 2026-12-16 (Phase 5
by 21:25 UTC) or later** (y35 is cleared). Rocky's
`dnf-automatic` runs every night at 22:55 UTC (the t35 hold keeps
`kernel*`, `podman*` and `crun*`). A run on a later day has
at least one nightly run between these facts and the run, and the newest
transaction may then be #82 or later. Do not rely on the nightly run
having found nothing: the run day compares, quickly and by script.

**Run-day notes for zq3-r39:**
- **The T9 precondition** (R38-3, this fill's default decision): T9 arms
  only with no T7 container running and a pre-ARM OBSERVE that passes
  `quiesced()`. If either fails, T9, T10 and T11 are recorded unrun for
  that reason, T8 runs if its request exists, then Phase 11. Never kill,
  `podman rm -f` or unmount to meet it.
- **The new daemon** `597d6ad7…` is qualified in Phase 4 step 1a; a
  failure there is a finding against it, never a reason to swap in the
  r38 daemon.
- **w35:** T9's re-read waits until at least 70 s (the line waits 71)
  after the CALL returned; `t9-reread-wait.txt` records both times. A
  `fenced` recall row or `Fenced` above 0 outside T9/T10 is a finding
  (R4).
- The zq3-r38 run-day notes stand: timings only from token-safe
  monotonic output (never ctrl-run `stdout.log`; `wall_ns` is not the
  error time), every `eagain-exit` line is a finding, T11 is reported
  on its basis, Phase 11 step 4b's `dmesg` must start at
  `[    0.000000]`. The zq3-r38 fill review's run-day items are in the
  sheet's run-day section.

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat 3a1d23e1b2d2d5fea2a0129acf4bf80aaed15900 <main> -- tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window`:
   it must be empty or show tests and docs only (against `7c474215`:
   `tools/lab/test_build_fdescfs_window_artifacts.py` and the r39
   evidence README).
3. **Read-only facts, for comparison only,** against the fill's facts.
   Save them outside `$E`. They are never Phase 1 records, so no `p1begin`
   and no `memgate`.
4. **Any update or new fill that a difference needs, then its review**
   (below). With no difference, there is nothing to do here.
5. **Phase 0 again.**
6. **The fill's review has passed** (y35 is cleared; Paul's standing
   approval; no per-run GO). The operator key is copied only after it.
7. **Phase 0b** (the skip at 0 used, otherwise the one swap cycle,
   behind its own `p1begin`), **then a new Phase 1** (`p1begin` first), **then
   Phase 1a straight away.** A difference found here stops the run; start
   again at step 1.

**Step 3, the quick comparison (about 1 minute, read-only, workstation
bash):**

```bash
D=/home/paul/tmp/claude/hfs-xz3-20261216-r39/zq3-r39-fill
bash $D/scratch/runday-compare.sh $D/runday-$(date -u +%Y%m%d)        # same read-only batches as the facts, pinned keys; refuses an existing directory or one under evidence/ or facts/
python3 -I -B $D/scratch/runday-diff.py $D/runday-$(date -u +%Y%m%d); echo rc=$?
```

`runday-diff.py` prints each facts file as `SAME` or `CHANGED`. In a
changed file each line is either `expected` or `CHECK`. These count as
`expected`:
- clocks, uptime, memory and disk figures;
- the timer and journal lines;
- process counts;
- the stamp's mtime and its bare date line;
- the launch facts' own collection processes;
- zrepl's transient `zfs` processes and zombies.

Then it prints nine verdicts:
- dnf newest is #81;
- the stamp is today's local date;
- Rocky's boot ID is `d77841a9-…`;
- bhyve PID 71172 has its lstart (`Wed Dec 16 08:43:08 2026`);
- the module ids are 32/33 (fdescfs 32, fusefs 33);
- the Rocky and f3 hold scripts are `ab71de6c…` and `51584506…`;
- no zq3-r39 container is in Rocky's default podman storage;
- swap is 0 used.

**rc 0 (no `CHECK` line, every verdict OK) means no difference: go to
step 5.** The fill's own trial at 13:16:32Z gave rc 0. Read the `CHECK`
lines against this table:

| Read again (step 3) | If it differs from the fill | Pins that change |
|---|---|---|
| `dnf history` newest transaction (#81) | **#82 or later: stop for the small reviewed update below**, even if nothing pinned changed | `sh/n1-gate.py` (`FACTS_TOP`) and the sheet's N1 lines; then `session.sh` (its `hpin`); then `session.sh`'s hash in the sheet and in `pins.json`; then the checks again. hpin refuses a stale pin |
| the upgrade stamp | it must read the run day's local date | none (Phase 1 requires that day's stamp) |
| running kernel against the grub default | **the kernel split** (the transaction installed a `kernel` package): under Paul's standing approval the orchestrator may reboot Rocky cleanly onto it; then a new fill and its review | the kernel plan (stock default), the argv record, `session.sh` (`STOCK`, `RPID`, `RLSTART`, `NG`), `p5-recheck.py`, `p0b-swap.py`, the stage tarballs |
| `python3.9` SHA256 (`f52d9acc…`) | a reviewed update | its pin in Phases 1, 3 and 4 and the observer's interpreter pin |
| `podman`, `crun`, `conmon`, `seccomp.json` (SHA256 and NEVRA; podman `8ff437b3…`, 5.8.5-6) | a reviewed update | `pod/pod-request.TEMPLATE.json` (derived again), then `fill-helper-pins.py refresh` (never by hand), then `hpin`, `session.sh`'s pin, `pins.json` |
| Rocky's PID (71172), start time (2026-12-16 08:43:08Z) and boot ID (`d77841a9-…`) | a Rocky restart: a new fill and its review | as for the kernel split, without the kernel plan |
| `authorized_keys` hash (`48ca9084…`) | stop: the safest default (no run), recorded on zq3 | its pin in Phases 1, 4, 5x and 12 |
| `needs-restarting` (rc 0 at the facts) | another service or a kernel: a reviewed update | none (recorded) |
| the iormesh check (Phase 0 block 2) | a finding line (exit 1): the run waits, and the orchestrator coordinates | none |

On f3 the same step reads the boot time, the VM list, the modules, swap,
memory, the UEFI vars and `ssh`:
- **an f3 reboot or changed UEFI vars (`c702b66e…`):** a new fill and its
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

**Step 4, the small reviewed update when dnf #82 (or later) changed
nothing pinned.** Enter it only when all of these hold; anything else
follows the table:
- the `dnf newest transaction is #81` verdict says `DIFF` and every other
  verdict says `OK`;
- the only `CHECK` lines are in `rocky-upgrade` and `rocky-dnflast`:
  - the new top dnf row(s) and the bottom row(s) they push out of the
    three-row list;
  - in `rocky-dnflast`, the new transaction's `Transaction ID`,
    `Begin time` and package lines replacing #81's;
- none of the new transaction's package lines names a pinned package
  (`kernel*`, `python3*`, `podman`, `crun`, `conmon`,
  `containers-common`);
- the `needs-restarting` lines are unchanged (no `CHECK` line there).

Then:
1. Record `rocky 'dnf history info <ID>'` (read-only) beside the
   comparison.
2. In `$D/sh/n1-gate.py` set `FACTS_TOP = (<ID>, "<YYYY-MM-DD HH:MM>")`
   from the new top row, and its comment.
3. In `$D/scratch/make-session39.py`, change the header text so that
   `session.sh`'s comment stays true (name `FACTS_TOP` for dnf #<ID>).
   Then:
   - `mv $D/session.sh $D/scratch/session.sh.before-<ID>`;
   - `python3 -I -B $D/scratch/make-session39.py $D/session.sh`. It
     rebuilds `session.sh` with the new `n1-gate.py` hash in `hpin` and
     prints the new hash.
4. In `$D/run-sheet.md`, replace:
   - the old `session.sh` hash (Phase 0 block 1 and the session-setup
     summary);
   - the "#81" expectations (header list, N1, Phase 1's
     `p1-upgrade.json` line).

   In `$D/make-pins.py`, update the #81 texts to #<ID>. Then
   `mv $D/pins.json $D/scratch/` and `python3 -I -B $D/make-pins.py
   $D/pins.json`.
5. Update the checkers to #<ID>:
   - in `$D/scratch/runday-diff.py`, the verdict's `"81"` and its label;
   - in `$D/scratch/gate-tests.py`, the default `top` row of `up()` and
     the "#81" labels.

   Then run these again; all must pass:
   - `scratch/gate-tests.py`;
   - `fill-helper-pins.py check $D` and `requests`;
   - `f3-csh-lint.py run-sheet.md session.sh`;
   - `p10-dryrun.py run $D`;
   - the sheet's Phase 0 block 1.
6. Publish the changed `run-sheet.md`, `pins.json` and this README with
   the diff, and get it reviewed before step 5 of the order.

A second Phase 1 needs `p1begin` and a new label. Never reuse passes, `EA`,
window plans, boot entry IDs or readings from an earlier attempt.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the
nightly run, and later than 21:25 UTC on the run day. Phase 2 does not
start before then either. **The sheet's fixed UTC cutoffs assume winter
time (EET, UTC+2).**

## Inputs

[pins.json](pins.json) holds the full hashes. The main ones:

| Input | SHA256 |
|---|---|
| Pin commit / tools snapshot | `3a1d23e1b2d2d5fea2a0129acf4bf80aaed15900` |
| `controller.py` / `guest.py` / `correlate.py` / `pod_fixture.py` | `6d979a9c26c98442f4b4c7ad23761ab9d4c03c32500e9360a96166d8993c194a` / `bdfd9ffe…` / `31421d12d7c1f21783738ec4d4348f1b025ab1faf3a21af6f36b4c97f0a61c46` / `c79847c5…` |
| `rehearsal.py` / `p10-dryrun.py` / `guard-budget.py` | `9760b7ce…` / `45950bd07e38bd7b1585ada7e9549c9150796b049e0c51e09e3b045780bd1e33` / `9c53b72d…` |
| Candidate manifest | **`9cd7f9511f3c48b450f07751624fc377ffbff3ccb6c2334b3471a9ed4f55b716`** (built from `1a9c605b`) |
| Daemon / kernel / exporter | **`597d6ad7161cbbf820f43504c7fe846c614eb1f00b0db58bee6ee24eca835fcd`** (build ID `e0cee6d5…`) / build ID `04b09fb2…`, bzImage `067fae10…` / `4be8a0b9…` |
| `controlledruntime.test` / `fdescfs-namespace` | `a6d29576…` / `3dd8f2cf…` |
| `hfs-runtime-prep` / signer | **`602877ae…` / `91c8b49bd69331262958977791e8f226ae38b0d9845578cd1acf7a2d29e1bd42`** (rebuilt at `1a9c605b`) |
| Spec / generation | `366c3b58…` (LiveFamilies 92) / `10f4173f…` |
| Bundle: runtime config / request template / volume-init | `277ffd43…` / `606c333c…` / `4f32beca…` |
| Argv record | `5847dbef60270118ac7ea412b5c4e5e5af11569772e1a4ade9254e2beeb31e56`, args `87374d73…` (UEFI vars `c702b66e…`) |
| Kernel plan | `0e0b9c8487d65ce52bd5785c7ca0f61e355f469b4a5b142b181f16b66b51907d` (stock default `5.14.0-741.35.1.el9_9`) |
| Bootstrap template / filled plan | `3934477f…` / `9d56bed2…` |
| Batch template / guard argv / pod template | `b8963315…` / `80a56a3b…` / `2d035f37…` |
| Lock-probe templates m0 / m1-T8 | `9e42acb7…` / `b68f145d…` |
| Window pins | `54e1c6a9…` |
| Staging tarballs f3 / Rocky | `ccfa7dac17e988900022e68b336a72d68ce376abaac46054dfdd307b5775b119` / `e28a736f9b4aa51cde21c39a6ed02555e121281cc6c216f974027739392b602d` |
| `session.sh` / watcher / T9 helper | `0350898819d76f36a14a2f389709fb2f6df68f0dcb30ee67aa1e95e02a8ad848` / `65b971a5…` / `036d7ec2…` |
| Rocky `authorized_keys` | `48ca9084…` (unchanged) |

The private keys, the runtime config and the tarballs are never
committed. The operator key path is
`/home/paul/tmp/claude/hfs-xz3-20261216-r39/zq3-r39-fill/operator/operator-signing-key`.
The bundle's request template names this path. The `0700` directory was
never opened by the fill. The orchestrator copies the key there only
after this fill's review passes, and removes the copy in Phase 12 block 3
and on every stop path after the copy.
