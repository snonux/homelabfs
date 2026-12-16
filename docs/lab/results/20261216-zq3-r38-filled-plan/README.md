# zq3-r38 filled run inputs (2026-12-16)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r37 fill](../20261215-zq3-r37-filled-plan/README.md) ·
[zq3-r37 record](../20261215-zq3-r37/README.md) ·
[R34-1 / R37-1](../../R34-1-release-eagain.md) ·
[r38 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261215-r38/README.md)

These are the run inputs for `zq3-r38`, the thirty-eighth attempt of zq3:
Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on the
workstation from the **pin commit
`dcbeb0c88b630d36131610390fa423d23b9fbf11`**
(`main` after e25, u25, w25, 035, a25, z25, 735 and d35).

**zq3-r38 is the zq3-r37 fill refreshed on a NEW candidate.** zq3-r37
(2026-12-15, the r35 candidate) reached READY and `usable` in live mode,
then T1 `credentials` failed with a guest `EAGAIN` on `create-exclusive`
after 49.1 s, with no guest kernel line and no host claim (R37-1). T7
never ran. The candidate is now **the r38 rebuild `8a8770b9…`** (task 735,
from `43fbbcf5`), referenced in `/home/paul/tmp/claude/hfs-xz3-20261215-r38/package`
(not copied):
- **guest kernel, new bytes:** bzImage `067fae10…`, GNU build ID
  `04b09fb2…`. It adds a25's `CONFIG_BPF_SYSCALL`, `CONFIG_CGROUP_BPF` and
  `CONFIG_CGROUP_DEVICE` for T7's pod, and z25's `eagain-exit` line on
  every silent guest `-EAGAIN` exit;
- **CGO daemon, new bytes:** `8c936d1e…` (build ID `47da2993…`): e25 plus
  the R10/R11 wiring, which is off by default;
- **exporter, unchanged:** `4be8a0b9…`, reused byte for byte.

**Neither the kernel nor the daemon has run on the lab.** The sheet
qualifies both, as the r31 fill did for its new kernel:
- Phase 3 installs the kernel and checks its files and build ID;
- Phase 4 step 1a qualifies the daemon on f3;
- Phases 8 and 9 boot the kernel and check READY, `usable` and `uname`.

A failure at any of these steps is a finding against the new part.

**The c35 gate is cleared: the r38 candidate `8a8770b9` is
fill-ready.** The candidate's `controlled_received --scenario both` failed
once in scenario `et4` on z25's `et4_test.inc` assertion (a test-only
bound). c35's clean rerun passed (33 of 33, rc 0, 2026-12-16 07:12Z), and
c35 is merged (`main` `9d15811c`). The candidate stays `8a8770b9`.

**The pin stays `dcbeb0c8`.** `git diff --stat dcbeb0c8 9d15811c --
tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts
docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window` names three
files, all under `tools/integration`: c35's `et4_test.inc`, the
`linux9p` README and the r38 evidence README. Nothing in `tools/lab` or
`retained9p` moved, so no pinned file would change. r35's docs (the
R37-1 cause, the run plan's token-safe timing note) are in this fill's
run-day notes.

**High-water mark: T1-T4, T6, T8-T10** (zq3-r36, after w25 found its T11
vacuous). **To move it, zq3-r38 must do one of these:**
- run T7 to a result: a pass or a classified T7 finding;
- or observe T11 as **"K04 (host-exchange, weaker)"** (035), or on the
  data-probe basis.

Passing the other steps again does not move it. The order stays t25's
T7-early order: **T1-T4, T7, T6, T9, T10, T11, T8**.

**No per-run GO.** Paul's standing approval of 2026-12-13 (`AGENTS.md`)
means the run needs only this fill's review (c35 is cleared). The
answers given for zq3-r31, zq3-r33 and zq3-r34 stand and are not reopened:
- (a) the helper-refusal rule;
- (b) the memory rule on both Phase 0b paths, with Phase 6 the hard gate;
- (c) live family mode, `LiveFamilies` 92.

The operator key is copied only after the review passes.

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was read-only, through f3 with the pinned host keys:
- the facts at 2026-12-16 06:51:18Z (`facts/STAMP` `20261216T065118Z`),
  including:
  - one read-only run of the repository's iormesh check (clean, exit 0);
  - a read-only Rocky disk check (`facts/rocky-disk-…`);
- one run-day comparison (`scratch/runday-compare.sh`) at 07:19:08Z, rc 0
  against these facts.

Nothing was written on a host. No VM was started, stopped or rebooted,
and no module, swap or mount changed. The staged files of zq3-r35 to
zq3-r37 were left alone:
- on f3: `/var/tmp/hfs-validation-xz3/zq3-r3{5,6,7}` and their `-fdq`
  guard roots;
- on Rocky: `/root/hfs-zq3-zq3-r3{5,6,7}-*` and
  `/var/tmp/hfs-zq3-zq3-r3{5,6,7}`.

The older runs' files were left alone too. No key file was opened, no
`operator/` content was read, and no `stdout.log` with release tokens was
read.

| | |
|---|---|
| Cases that run, in order | T1, T2, T3, T4, **T7, T6**, T9, T10, T11, T8 (t25). T7 only while `gbudget T7early` says GO; T6 only after `t7_pass` exactly `True` or a T7 that never started, and only while `gbudget T6late` says GO |
| Deferred | T5 `mapped-pressure` (z64). T6b stays recorded as unsupported |
| Family mode | **live, `LiveFamilies` 92** (tx4) |
| Candidate | **the r38 rebuild `8a8770b9…`** (new kernel `04b09fb2…` and daemon `8c936d1e…`, never run on the lab; package referenced) |
| Volume | **new**: volume `2473133e-…`, sessions hfs0 (m0) `498c0cce-…`, hfs1 (m1) `ef3b0e5b-…`; never an earlier run's (lv4) |
| Run timing | **2026-12-16 (Phase 5 by 21:25 UTC) or later** (c35 cleared; facts of 2026-12-16 06:51:18Z). A later day has at least one nightly dnf run between these facts and the run; the [run-day refresh](#run-day-refresh) is a quick scripted comparison |

## What changed since zq3-r37

Every file was regenerated with the zq3-r37 method:
- `scratch/port38.py` and `scratch/shift38.py` for the rename
  (`zq3-r37` → `zq3-r38`, the guard root `hfs-20261216-zq3r38-fdq`, the
  fill paths, **the package and window build paths of the r38 run
  root**);
- then the generators, in this order:
  - `scratch/build-tools.sh`;
  - `make-bundle.sh`, `make-argv.sh`, `make-kernel-plan.sh`;
  - `derive-templates.py`, `fill_plan.py` (via `check-plans.sh`);
  - `build-stage.sh` after `set-stage-pins.py`;
  - `fill-helper-pins.py refresh`;
  - `make-session38.py`;
  - `make-pins.py` after `scratch/edit-make-pins38.py`;
  - `scratch/sheet/make-sheet38.py`.

No pinned value was edited by hand where a generator exists.

**Pin commit `fe4079d5` → `dcbeb0c8`.** Every `tools/` change since
`fe4079d5` (`git diff --stat fe4079d5 dcbeb0c8 -- tools/`: 39 files), and
what the fill did with it:

| Tool | `fe4079d5` → `dcbeb0c8` | By | Fill |
|---|---|---|---|
| `retained9p/correlate.py` | `665ce56b…` → **`90ded43f…`** | u25 (T9 errnos, `armed_domain_blocked`, `errno_findings`), w25 (`--guest-blocks`, `validity`), 035 (`k04_basis`, `host_exchange`) | re-pinned: the sheet's Phase 0 list, `pins.json`; the sheet's T9 and T11 text and lines |
| `p10-dryrun.py` | `982962b1…` → **`45950bd0…`** | w25, 035 (it requires `--guest-blocks` on the k04 line; its judge requires `k04_basis` `host-exchange`) | re-pinned in the Phase 0 list and `pins.json`; the fill's dry run passes (44 lines) |
| `retained9p/guest.py` | `adb0ec3d…` → **`bdfd9ffe…`** | e25 (one `payload_index` order) | the batch template's `probe_sha256` (derived); not staged |
| `retained9p/controller.py` | `b851b326…` → **`2f43619b…`** | 735 (admits `8a8770b9`, supersedes `9d4d5af8`) | re-pinned in the Phase 0 list; `controller.py check` refuses every older candidate (`scratch/check-plans.out`) |
| `retained9p/rocky_kernel.py` | `346ad100…` → **`ff0c29cd…`** | 735 | staged (Rocky tarball); the kernel plan is refilled from the r38 package (`28eee72d…`); the r37 plan refuses |
| `build-fdescfs-window-artifacts.sh`, the window pins | moved | 735 | `fdescfs-pins/pins.json` `c4072b1c…` from the committed pins; the r35 artifacts refuse (`scratch/window-synthetic.out`) |
| tests (`test_correlate.py`, `test_p10_dryrun.py`, `test_fd_attr.py`, `test_preparation.py`, `test_release_eagain.py`, `test_rocky_kernel.py`, `test_fdescfs_window_plan.py`) | moved | the same tasks | run at `dcbeb0c8` (below) |
| `tools/integration/**` (kernel config, patches 0003/0004, `kernel.py`, `linux9p` harness, `lib9p/owned-inputs.json`, the r38 evidence) | moved | a25, z25, 735, d35 | the candidate's inputs; nothing in the fill runs them |

`guard-budget.py` (`9c53b72d…`), `pod_fixture.py` (`682cdfcb…`),
`host_snapshot.py`, `rehearsal.py`, `observer_key.py`,
`fill-helper-pins.py` and `f3-csh-lint.py` did not change.

**`hfs-runtime-prep` and the signer are rebuilt** at `43fbbcf5`, the
daemon's own source (`scratch/build-tools.sh`: unmodified private clone,
go1.27.4, `-trimpath`, CGO, VCS-stamped; a second build with `-a` gave
the same bytes):
- prep `2198bcaa…` → **`414c3ec2…`**;
- signer `5c76e8d2…` → **`93634006…`**.

They are not built from `dcbeb0c8`. 435 (the daemon serve path, off by
default) changed `internal/normalnode` and `internal/daemoncli` after
`43fbbcf5`, and both commands link those packages. A `dcbeb0c8` build
would therefore not be Go-identical to the daemon.

| File | zq3-r37 fill → zq3-r38 | Why |
|---|---|---|
| `bin/hfs-runtime-prep` / signer | `2198bcaa…` / `5c76e8d2…` → **`414c3ec2…` / `93634006…`** | rebuilt at `43fbbcf5` (above) |
| `bin/sign_watch.py` | `9d0fa525…` → `a684e6a0…` | the new signer pin, run ID, comments; the live-mode rule unchanged |
| spec | `6890d131…` → `5de69268…` | the r37 spec renamed (`SPEC-EQ-R37-RENAMED`), `LiveFamilies` 92 |
| `bundle/` runtime config / request template / volume-init / generation | `0b781e9e…` / `05eb6a07…` / `0a38c1d7…` / `f4b9b5cc…` → `14bd53c8…` / `d8c9b6cf…` / `23a7a6c3…` / `708e4cbd…` | a fresh volume `2473133e-…` and sessions m0 `498c0cce-…`, m1 `ef3b0e5b-…` (lv4) |
| `argv/bhyve-argv.json` | `e76f9989…` → **`57e2e473…`** (args `89b355ab…`) | run ID, sessions, **UEFI vars `71a10bde…` → `2f0ec42d…`** (zq3-r37's Phase 12 booted Rocky again) |
| `kernel/rocky-kernel-plan.json` | `00d2c0b7…` → **`28eee72d…`** | the r38 package's kernel files, run ID; stock default `741.35.1` |
| templates: batch / bootstrap / guard argv / pod / lock-probe m0 / m1-T8 | `ab181279` → `096a9e1f`; `8632bc51` → `3f335ee0`; `15e665e2` → `4c945842`; `d313d256` → `2d6bf53c`; `ad5eb601` → `dbb55592`; `c7646439` → `11760794` | paths, bundle, kernel plan, candidate, daemon, `guest.py`; **the pod template's podman pins are #81's** (`8ff437b3…`, `podman-6:5.8.5-6.el9_9.x86_64`) |
| filled bootstrap plan | `34c37ded…` → `ba85b03a…` | as the templates (F1 `6a9e5573…` unchanged) |
| `fdescfs-pins/pins.json` | `49055e86…` → `c4072b1c…` | 735's committed window pins, renamed |
| stage tarballs f3 / Rocky | `073fc7bf…` / `915c195f…` → **`de8f6933…` / `9e822cb7…`** | 35 pinned files, 17 moved: daemon, `controlledruntime.test`, `fdescfs-namespace`, argv record, volume-init, runtime config, `rocky_kernel.py`, kernel plan, and nine kernel files (bzImage, config, System.map, `modules.builtin.modinfo`, five modules); a second build gave the same bytes |
| `sh/p10-requests.py` | `c89528f1…` → `d64edc3a…` | `fill-helper-pins.py refresh` rewrote its three template pins |
| `sh/n1-gate.py` | `10407742…` → `305fde0e…` | **`FACTS_TOP = (81, "2026-12-16 00:55")`** |
| `sh/p5-recheck.py` | `8b1a7755…` → `6176d300…` | `LSTART = "Tue Dec 15 11:44:20 2026"` |
| `sh/p4-observer.py` | `1672ec9a…` → `fbb00cfe…` | `DAEMON_SHA256` `8c936d1e…` |
| `sh/p0b-swap.py`, `sh/p1-f3.sh`, `sh/p5-estimate.py`, `sh/recalls.py` | see `pins.json` | comments for the 06:51Z facts (PID 52670, modules 31/32); `p5-estimate.py`'s `ps -p 52670` |
| the other `sh/*` helpers | see `pins.json` | the rename only |
| `session.sh` | `fa0fcdba…` → **`1cccb21f…`** | `RPID` 52670, `RLSTART`, `NG --rocky-pid 52670`, `KP`, `S` (`dcbeb0c8`), the signer and every `hpin` line, comments |
| `run-sheet.md` | below | |
| `pins.json` | new | `refill_r38` lists every moved hash against the zq3-r37 fill's files |

**Facts (2026-12-16 06:51:18Z, read-only).** All as expected, so no part
stopped. Two things moved without stopping the fill: #81's podman and
dbus.

Rocky:
- Running as bhyve PID **52670**, lstart `Tue Dec 15 11:44:20 2026`
  (zq3-r37's Phase 12 restart), boot `d511a499-…`, up 19:06;
- stock `5.14.0-741.35.1.el9_9` = grub default = `saved_entry`,
  `next_entry` empty; SELinux Enforcing;
- **dnf #81** (2026-12-16 00:55 EET, 8 packages: dbus ×3, gnupg2,
  python3-urllib3, unbound-libs, **podman and podman-docker 5.8.5-5 →
  5.8.5-6**; no kernel, python3.9, crun, conmon or containers-common),
  stamp 2026-12-16 (00:55:10 EET);
- **`needs-restarting -r` rc 1 for dbus** (recorded; the window reboots
  Rocky);
- `authorized_keys` `48ca9084…` (zq3-r37's restore rewrote it with the
  same bytes; mtime 2026-12-15 11:43:41Z);
- python3.9 `f52d9acc…`;
- UEFI vars `2f0ec42d…`;
- iormesh check clean (other-netns PID 766);
- memory 11,697 MB total, 11,130 MB available.

**Rocky disk:**
- `/` (XFS) has 44.2 GB free (33% used), and `/root`, `/var/tmp`,
  `/var/lib/containers` and `/tmp` are all on it;
- `/boot` has 327 MB free;
- `/home` has 5.2 GB free (97% used). The run writes nothing there.

The leftovers of zq3-r7 to zq3-r37 are listed (evidence; each run
directory is under 20 MB).

f3:
- boot 1796721150 (2026-12-08);
- **`fdescfs.ko` id 31 and `fusefs.ko` id 32** (zq3-r37's Phase 4 loaded
  them and its run left them loaded), no fuse or fdesc mount;
- every VM but rocky Stopped, `/dev/vmm` only rocky, swap 0 used;
- `ssh` `6a9e5573…`; Phase 4 library and system hashes unchanged (the
  python libraries equal the zq3-r37 fill's);
- zroot 325 GB available;
- free 2,062,379 pages: the memory floors are met with 2,675,552 pages to
  spare (1,832,266 without the ARC).

**In the sheet** (`scratch/sheet/make-sheet38.py`). It starts from the
zq3-r37 sheet, which must equal the committed one, and applies:
- `hand38_a.py`'s history edit: "New for zq3-r38";
- the substitutions of every moved value outside the history: 260 pairs,
  including the r35 → r38 package and window build trees, the build IDs
  and the Rocky incarnation;
- then `hand38_b.py`'s edits, each of which matches exactly once;
- then z25's grep replacement (exactly six lines);
- then the w25 capture line and the correlate pin.

The edits, item by item from the brief:

| Item | Where |
|---|---|
| New candidate; kernel and daemon qualified for the first time (the r31 pattern) | header; candidate parts; release evidence (f); Phase 2 and Phase 3 expectations (`install` of the new build ID, nine new kernel files); Phase 4 step 1a ("qualifies it for the first time"; the r35 daemon renamed in refuses, `scratch/helper-tests.out`); Phase 8 "what the r38 candidate changes" (a boot, READY or `usable` failure is a finding against the new kernel or daemon); run-log line "New kernel and daemon" |
| c35 gate (cleared) | header, run timing, run-day items, README |
| **u25, T9:** mkdir `EPROTO`; m0 re-read `EACCES` or `EHOSTDOWN`; `armed_domain_blocked` true; `errno_findings` empty; non-empty is a finding | Phase 10 before T9's ARM check (replaces the R36-2 note) and the classification text after block 9; a read-only `jq` read of `t9.json`; run-log line "T9 errnos" |
| **w25:** the guest block capture after `host_snapshot.py --label after`, and `--guest-blocks … --guest-blocks-sha256 …` on `$CR k04` | Phase 10 block 11 (the run plan's line verbatim, three patterns, `$E/t11-guest-blocks.txt`); the dry run checks the flag |
| **035:** T11's expectation and the words "K04 (host-exchange, weaker)" | the T11 text after block 11 (replaces the old vacuity text), run-day item D6, run-log line "T11" |
| **z25:** the extended block grep, `eagain-exit` and `did not settle before`; every `eagain-exit` line is a finding with op, site and number | the six block grep lines (Phase 9, block 2, T8 ×2, Phase 11 ×2); "Guest log findings (z25)" after Phase 9's expectations; release evidence (f); run-log line |
| w25 review notes | T11's capture keeps w25's three patterns (the plan's line; 035 says it stays); Phase 11 step 4b's full `dmesg` is the capture's cross-check (it must be non-empty and start at `[    0.000000]`, else T11's `no-hfs-block` is unproven); the rest are open risks (below) |
| R37-1 timing rule (coordinator) | release evidence rule 6, "Guest log findings", run-day items, `pins.json` `release_evidence.timing_rule` |
| zq3-r37 fill review D1, D3-D7, N2 | run-day items section (replaces the r36 one; D2 no longer applies); T7's tool timeout is 420-600 s (rules, T7 text, run log); T7 text points to D3 and D4; N2: the helper-refusal table lists T7 before T6, and T6's uncertain rule and the run-log T6 line no longer name T7 |
| Facts | N1 (#81, podman, dbus, gate tests), D1 (modules 31/32; the r35 window artifacts refuse), Phases 0b, 1, 1a, 3 (podman pins), 5 (memory), 7 (vars) |

### Correctness notes from the fill's own checks

- `set-stage-pins.py` named 17 moved stage files, not the "eleven
  kernel files" its first docstring guessed. `modules.order` and the
  others did not change. The docstring now names the nine kernel files.
- The pod template's `check_runtime` against the #81 facts accepts this
  fill's template and refuses the zq3-r37 fill's (`podman SHA256
  differs from its pin`; `scratch/pod-negatives.py`, new negative).

## Checks

All checks ran on the workstation; the only host contact is named above.
Heavy steps ran in memory-capped scopes (`systemd-run --user --scope -p
MemoryMax=… -p MemorySwapMax=0`, Go 6G, Python 2G), with MemAvailable
checked at 8 GiB or more first. No scope was killed. No `controlled_received` harness was
running during the heavy steps (`pgrep` empty).

- **Builds:** `scratch/build-tools.sh`: the two builds are equal, the
  VCS revision is `43fbbcf5`, unmodified.
- **Phase 10 dry run** (`p10-dryrun.py run $D`): `rc=0`, `"pass": true`,
  **44 lines** (zq3-r37: 43; T11's capture is new), no finding. The first
  line is `gbudget T7early`.
- **`f3-csh-lint.py run-sheet.md session.sh`:** rc 0.
- **Step 8 gate** (`scratch/step8-sheet38.py`): the 16 tests of
  `test_sheet_pass_step8.py` on the sheet's Phase 11 block 3 pass, and
  all six `$W restore` lines are gated.
- **Sheet text tests:** `text4-tests.py` and `text3-tests.py`, under
  `unshare -rn` ([results below](#sheet-text-tests)).
- **Helper pins (0y4):**
  - `fill-helper-pins.py refresh`: three template pins rewritten;
  - `check`: `24 helpers, 4 pins, 0 findings`;
  - `requests`: `"pass": true`.
- **Helpers** (`scratch/helper-tests.sh`, `scratch/helpers-run.sh`):
  every "must pass" passes and every "must refuse" refuses, on zq3-r31's
  and zq3-r34's real records. The two new negatives also refuse: the
  r35 daemon `dd18f811…` and the r37 fill's lstart.
- **Guard budget** (`scratch/budget-tests.py`): ALL-OK.
- **N1 gate** (`scratch/gate-tests.py`): ALL-OK, 31 checks.
  - The real 06:51Z records GO on 2026-12-16 until 21:25Z and STOP at
    21:26Z.
  - The #82, #80, #79 and #78 records STOP.
  - The zq3-r37 fill's gate and older gates report `dnf_unchanged` false
    on the real #81 facts.
- **Fill tests**, under `unshare -rn`: `p0b-swap-tests.py`,
  `mem-floor-tests.py`, `evpick-tests.py`, `r29-1-tests.py`,
  `r29-2-tests.py` and `r29-3-tests.py` all pass.
- **Live family mode:** `scratch/family-mode-check.py` finds 0 findings;
  `scratch/watch-test.py` passes 9/9.
- **Plans and negatives** (`scratch/check-plans.sh`):
  - the unfilled bootstrap template refuses and the filled plan passes;
  - every older candidate refuses at `controller.py check`;
  - in the pod checks, the template is accepted, every stale pin
    refuses, and `check_runtime` refuses zq3-r37's podman pins;
  - the bootstrap fd_attr negatives refuse: the r37 kernel plan, the
    r35 manifest and the r35 daemon;
  - the guard argv equals `bootstrap.py`'s.
- **Window pins:** this run's artifacts fill. The r35 (zq3-r35 to
  zq3-r37), r32, r31 and older sets refuse, and so does the
  modules-loaded state.
- **Stage** (`verify-stage.sh`): the paths equal zq3-r37's renamed, 35
  pinned files match, there is no parent entry, and a second build is
  identical.
- **Hash lists:** the 26 `hpin` entries of `session.sh` and the **15**
  `sha256sum` lines of the sheet's Phase 0 list check OK against the
  files (`correlate.py` is new in the list).
- **Run-day comparison:** a fresh read-only `runday-compare.sh` at
  07:19:08Z, then `runday-diff.py`: rc 0, 0 `CHECK` lines, every verdict
  OK (#81, today's stamp, boot `d511a499-…`, PID 52670 with its lstart,
  modules 31/32, swap 0).
- **Repository tests at `dcbeb0c8`**: see the
  [results below](#repository-tests).
- **Fresh volume (lv4):** `make-pins.py` checks the volume and session
  IDs against every earlier run's, zq3-r37's included. They differ.
- **Private and public sheet:** `cmp` equal (`scratch/publish.sh`,
  `scratch/cmp-public.py`).
- **Secrets:** `gitleaks` on the branch (see the commit). The public
  directory holds only this README, the sheet, `pins.json` and the
  public facts. `scratch/secret-scan.py` was **not run**: it reads the
  host private keys from the runtime config, and this fill opens no key
  material.

### Sheet text tests

Both run under `unshare -rn` (no network) in a 2G scope; the run-sheet
copy each test uses is this fill's `run-sheet.md`.
- `scratch/text4-tests.py`: 12 tests, OK (the guard-root date pair is
  now `20261216` ↔ `20261129`);
- `scratch/text3-tests.py`: 15 tests, OK, with `R3_README` the
  published `docs/lab/results/20261216-zq3-r38-filled-plan/README.md`
  in the worktree.

### Repository tests

Run in the worktree at `dcbeb0c8` (clean apart from the untracked fill
directory), each in a 2G scope, with `python3 -B`:
- `tools/lab/retained9p`: `python3 -B -m unittest`: **602 tests, OK**
  (1 skipped), rc 0 (`scratch/ut-retained9p.out`);
- `tools/lab`: `python3 -B -m unittest discover -s . -p 'test_*.py'`:
  **670 tests, OK** (3 skipped), rc 0 (`scratch/ut-toolslab.out`). Its
  csh lint test also lints the zq3-r21 to zq3-r37 fills' sheets and
  `session.sh` files that are on this workstation.

## Open risks

The risks of the zq3-r37 fill stand where zq3-r37 did not retire them
([r37 README](../20261215-zq3-r37-filled-plan/README.md#open-risks)).

What is new or moves to the front:
- **R1, the guest kernel has never booted.** `04b09fb2…` was built and
  admitted offline only. Its first install is Phase 3 (Rocky still
  running stock, so a failure there is a clean stop with U2). Its first
  boot is Phase 8 under the exporter. A failed boot, a missing mount or
  a wrong `uname` stops before T1, and is a finding against the kernel.
  z25 changed patches 0003 and 0004 (the view stamp and the inode
  registration now wait for a recall): a `did not settle before` or
  `registration timed out` line is a finding.
- **R2, the daemon has never run on f3.** `8c936d1e…` links the
  R10/R11 wiring (off by default; this run's runtime config enables
  none of it). Phase 4 step 1a qualifies it under the guard; a failure
  there stops before Phase 5. READY, `usable` and the watcher's two
  signatures are its first real use.
- **R3, c35 (cleared).** c35's clean rerun passed and c35 is merged
  (`9d15811c`). The loaded run of the fixed `et4` test was not done (c35's
  own recorded gap); it is a harness test, not a run step.
- **R4, T7 for the first time.** It has never run on a real host. This
  kernel has cgroup BPF, so crun's device rules are expected to load.
  w1's `--network=container:` argv and the `/etc/mtab` label are still
  first seen in T7. Any failure is a T7 finding: T6 is then unrun and T9
  follows. The tool timeout is 420-600 s (r37 review D1).
- **R5, R37-1 may repeat.** A guest `EAGAIN` should now print an
  `eagain-exit` line; none is a finding of its own (z25's audit missed
  an exit). A release failure still stops the matrix (225). The
  timing rule applies: no `stdout.log`, and `wall_ns` is not the error
  time.
- **R6, w25's review notes on T11** (not fixable in the fill):
  - the capture is a `dmesg` grep at one moment, so lines from earlier
    steps count too. The correlator filters by m1's session only;
  - if the guest ring buffer wrapped, the capture may say `no-hfs-block`
    without being clean. Phase 11 step 4b's full `dmesg` is the
    cross-check (it must start at `[    0.000000]`); if it does not,
    record T11's basis as unproven;
  - `guest.py`'s comments about `EHOSTDOWN` at T11 are stale (run plan);
    they wait for its next pin move;
  - the vacuity flag reads only m1's lines.
- **R7, dbus.** `needs-restarting` reports dbus updated since boot (dnf
  #81). It is not a stop: Phase 5 stops Rocky and Phase 12 boots it
  again. Recorded.
- **R8, podman 5.8.5-6.** The pod template pins #81's podman. A further
  podman update before the run refuses at Phase 1 and at T7's
  `check_runtime` (N1: a reviewed update).
- **R9, run timing and Rocky's incarnation.** The run is on 2026-12-16
  (Phase 5 by 21:25 UTC) or later. Any Rocky restart (a new PID 52670,
  lstart or boot) or an f3 reboot before the run needs a new fill.
- **R10, the release evidence and the extended greps cost time:** two
  OBSERVEs and about 10 s per case. No budget number changed; the
  zq3-r37 fill's walk stands.

## Reviewer checklist

1. The facts in `pins.json`, `session.sh`, `sh/p5-recheck.py`,
   `sh/p1-f3.sh`, `sh/n1-gate.py`, `sh/p0b-swap.py`'s callers and the
   sheet agree with [facts/](facts/) (`20261216T065118Z`):
   - PID 52670, lstart `Tue Dec 15 11:44:20 2026`, boot `d511a499-…`;
   - UEFI vars `2f0ec42d…`, stock `741.35.1`;
   - **modules fdescfs 31 and fusefs 32**;
   - **dnf #81** of 2026-12-16 00:55 with podman 5.8.5-6;
   - f3 boot 1796721150.
2. **The candidate is `8a8770b9…`** (kernel `04b09fb2…`/`067fae10…`,
   daemon `8c936d1e…`, exporter `4be8a0b9…`). The stage tarballs carry
   its files (17 moved stage files), and `controller.py` and
   `rocky_kernel.py` refuse the r35 candidate.
3. **First-run qualification:** the sheet says in Phases 3, 4, 8 and 9
   that the kernel and the daemon never ran. A failure at each of these
   steps is a stop with a finding.
4. **u25, w25, 035, z25:** T9's expectation, the T11 capture line and
   flag, T11's basis and wording, and the six extended greps match the
   run plan. T11's capture keeps the three patterns.
5. **The c35 gate** reads cleared (merged `9d15811c`) in the header, the
   run timing, the run-day items and this README.
6. **Rebuilt tools:** prep `414c3ec2…` and signer `93634006…` at
   `43fbbcf5`. The watcher and `hpin` pin the signer; the two builds are
   equal.
7. **Pin commit `dcbeb0c8`:** every `tools/` change since `fe4079d5` is in
   the table above, and every moved tool that the run uses is re-pinned.
8. Every moved hash is in `pins.json`'s `refill_r38`. Nothing else moved
   apart from the rename, the fresh volume, the new Rocky boot and the
   candidate.
9. The grep accounting below: no r37, r36 or r35 value is in an
   executable line.
10. The run-day refresh: `runday-compare.sh` runs only read-only
    commands. `runday-diff.py`'s verdicts expect #81, boot `d511a499-…`,
    PID 52670 and modules 31/32.
11. No key material or token is in the commit, and `operator/` was never
    opened.

## Grep accounting

The published sheet, `pins.json` and this README were searched for
`zq3-r37`, `zq3-r36`, `zq3-r35`, earlier volume and session IDs
(`d0025573`, `a25163de`, `a0a4c958`, `de75b388`, `c6b23bcf`, `3879ed6e`),
and the old values:
- `fe4079d5`, `9d4d5af8`, `5ecabfd8`, `dd18f811`;
- PID 32615, boot `2b65781e`, UEFI vars `71a10bde`;
- the old fill hashes `fa0fcdba`, `e76f9989`, `00d2c0b7`, `073fc7bf`,
  `915c195f`, `2198bcaa` and `5c76e8d2`;
- the r35 window build `xz3-20261214-r35`.

Hit counts (sheet / `pins.json` / README):
- `zq3-r37` 82 / 34 / 28, `zq3-r36` 48 / 13 / 1, `zq3-r35` 44 / 11 / 2;
- `9d4d5af8` 6 / 19 / 1, `dd18f811` 11 / 1 / 2 (Phase 4 step 1a's
  refused-daemon negative among them), `fe4079d5` 4 / 2 / 4;
- `32615` and `2b65781e` 2 / 1 / 0 each, `71a10bde` 2 / 2 / 1;
- `5c76e8d2` 2 / 1 / 2, `2198bcaa` 0 / 1 / 2;
- `d0025573` 0 / 1 / 0 (`pins.json`'s list of volumes never reused);
- `a25163de` and `xz3-20261214-r35` 0.

Every hit is history:
- **the sheet's history region** (the execution notes through "New for
  zq3-r37" and the kept decisions): earlier runs' candidates, pins, PIDs,
  boots and vars;
- **links and labels:** the zq3-r37 fill and record, R34-1/R37-1, the
  "r35 rebuild" as the superseded candidate, the review records;
- **facts history:**
  - zq3-r37's run and Phase 12 restart;
  - the UEFI vars history in Phase 7;
  - the pod digest "as measured in zq3-r36's and zq3-r37's Phase 3";
  - the old staging directories listed as left alone;
  - "zq3-r35 to zq3-r37 got `unavailable`" for `seinfo`;
  - the old signer `5c76e8d2…` named as not matching;
- **`pins.json`:** `refill_r38`'s old → new pairs (its `r37` fields),
  `volume_lv4.volume_ids_not_reused`, the candidate's `supersedes` and
  refusal texts;
- **this README:** the change tables (old → new) and the text above.

**Executable lines carry no old path, ID or hash.** An awk pass over the
sheet's code blocks outside the history, ignoring comment lines, found
four hits, all in comments or the run-log template:
- line 2730: the staging parent "holds zq3-r1 to zq3-r31 and zq3-r33 to
  zq3-r37";
- lines 3593 and 6806: the pod digest "as measured in zq3-r36 and
  zq3-r37";
- line 3628: the `seinfo` note.

A stale value would also be refused by:
- `p10-dryrun.py`;
- `fill-helper-pins.py check`;
- the `hpin` and Phase 0 hash lists (`sha256sum -c`, all OK);
- the stage verification;
- the candidate, kernel-plan and window negatives.

## Run-day refresh

The facts are of 2026-12-16 06:51Z. **The run is on 2026-12-16 (Phase 5
by 21:25 UTC) or later** (c35 is cleared). Rocky's
`dnf-automatic` runs every night at 22:55 UTC. A run on a later day has
at least one nightly run between these facts and the run, and the newest
transaction may then be #82 or later. Do not rely on the nightly run
having found nothing: the run day compares, quickly and by script.

**Run-day notes for zq3-r38:**
- **Timing against a recall (R37-1, the coordinator's rule):**
  - timings use the reply's monotonic time only where a reviewed,
    token-safe tool outputs it;
  - otherwise the gap is recorded as unknown;
  - never open ctrl-run `stdout.log` for it;
  - `last_failure.wall_ns` comes after the fd cleanup (8.4 s in r37), so
    it is not the error time.

  The sheet carries this rule at the release evidence (rule 6), at "Guest
  log findings" (Phase 9) and in the run-day items.
- **Every `eagain-exit` line is a finding**, recorded with session, op,
  site and number, even when its step passed.
- **T11** is reported on its basis. "K04 (host-exchange, weaker)" is the
  expected one after a FENCED T10. `k04_basis` null is T11 not observed.
- **Phase 11 step 4b**'s full `dmesg` must start at `[    0.000000]`;
  otherwise T11's `no-hfs-block` is unproven.
- The zq3-r37 fill review's run-day items D1 and D3-D7 are in the
  sheet's run-day section.

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat dcbeb0c88b630d36131610390fa423d23b9fbf11 <main> -- tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window`:
   it must be empty or show tests and docs only.
3. **Read-only facts, for comparison only,** against the fill's facts.
   Save them outside `$E`. They are never Phase 1 records, so no `p1begin`
   and no `memgate`.
4. **Any update or new fill that a difference needs, then its review**
   (below). With no difference, there is nothing to do here.
5. **Phase 0 again.**
6. **The fill's review has passed** (c35 is cleared; Paul's standing
   approval; no per-run GO). The operator key is copied only after it.
7. **Phase 0b** (the skip at 0 used, otherwise the one swap cycle,
   behind its own `p1begin`), **then a new Phase 1** (`p1begin` first), **then
   Phase 1a straight away.** A difference found here stops the run; start
   again at step 1.

**Step 3, the quick comparison (about 1 minute, read-only, workstation
bash):**

```bash
D=/home/paul/tmp/claude/hfs-xz3-20261215-r38/zq3-r38-fill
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

Then it prints six verdicts:
- dnf newest is #81;
- the stamp is today's local date;
- Rocky's boot ID is `d511a499-…`;
- bhyve PID 52670 has its lstart;
- the module ids are 31/32 (fdescfs 31, fusefs 32);
- swap is 0 used.

**rc 0 (no `CHECK` line, every verdict OK) means no difference: go to
step 5.** The fill's own trial at 07:19:08Z gave rc 0. Read the `CHECK`
lines against this table:

| Read again (step 3) | If it differs from the fill | Pins that change |
|---|---|---|
| `dnf history` newest transaction (#81) | **#82 or later: stop for the small reviewed update below**, even if nothing pinned changed | `sh/n1-gate.py` (`FACTS_TOP`) and the sheet's N1 lines; then `session.sh` (its `hpin`); then `session.sh`'s hash in the sheet and in `pins.json`; then the checks again. hpin refuses a stale pin |
| the upgrade stamp | it must read the run day's local date | none (Phase 1 requires that day's stamp) |
| running kernel against the grub default | **the kernel split** (the transaction installed a `kernel` package): under Paul's standing approval the orchestrator may reboot Rocky cleanly onto it; then a new fill and its review | the kernel plan (stock default), the argv record, `session.sh` (`STOCK`, `RPID`, `RLSTART`, `NG`), `p5-recheck.py`, `p0b-swap.py`, the stage tarballs |
| `python3.9` SHA256 (`f52d9acc…`) | a reviewed update | its pin in Phases 1, 3 and 4 and the observer's interpreter pin |
| `podman`, `crun`, `conmon`, `seccomp.json` (SHA256 and NEVRA; podman `8ff437b3…`, 5.8.5-6) | a reviewed update | `pod/pod-request.TEMPLATE.json` (derived again), then `fill-helper-pins.py refresh` (never by hand), then `hpin`, `session.sh`'s pin, `pins.json` |
| Rocky's PID (52670), start time (2026-12-15 11:44:20Z) and boot ID (`d511a499-…`) | a Rocky restart: a new fill and its review | as for the kernel split, without the kernel plan |
| `authorized_keys` hash (`48ca9084…`) | stop and ask Paul | its pin in Phases 1, 4, 5x and 12 |
| `needs-restarting` (dbus at the facts, rc 1) | another service or a kernel: a reviewed update | none (recorded) |
| the iormesh check (Phase 0 block 2) | a finding line (exit 1): the run waits, and the orchestrator coordinates | none |

On f3 the same step reads the boot time, the VM list, the modules, swap,
memory, the UEFI vars and `ssh`:
- **an f3 reboot or changed UEFI vars (`2f0ec42d…`):** a new fill and its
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
3. In `$D/scratch/make-session38.py`, change the header text so that
   `session.sh`'s comment stays true (name `FACTS_TOP` for dnf #<ID>).
   Then:
   - `mv $D/session.sh $D/scratch/session.sh.before-<ID>`;
   - `python3 -I -B $D/scratch/make-session38.py $D/session.sh`. It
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
| Pin commit / tools snapshot | `dcbeb0c88b630d36131610390fa423d23b9fbf11` |
| `controller.py` / `guest.py` / `correlate.py` / `pod_fixture.py` | `2f43619b1def879ffcb18caeff7dedcd56dcac7a355936681b480b07feb2fd6f` / `bdfd9ffe…` / `90ded43feaf8536700ec17dfa58e9bb3522df88eb4309995e3d36c057882b259` / `682cdfcb…` |
| `rehearsal.py` / `p10-dryrun.py` / `guard-budget.py` | `9760b7ce…` / **`45950bd07e38bd7b1585ada7e9549c9150796b049e0c51e09e3b045780bd1e33`** / `9c53b72d…` |
| Candidate manifest | **`8a8770b9d92cc9a6566a516c1b9b32d89e238f37dfa2a999f97bb50979491f8d`** (built from `43fbbcf5`) |
| Daemon / kernel / exporter | **`8c936d1e549489dfeac92572daf7117625b101b7630386d80a969bab1a4f5be2`** / build ID `04b09fb2…`, bzImage `067fae10…` / `4be8a0b9…` |
| `controlledruntime.test` / `fdescfs-namespace` | `9fdfc487…` / `ec321122…` |
| `hfs-runtime-prep` / signer | **`414c3ec2…` / `936340066c67d4be20801e14505eb32861faebaafc645d0674362db88569be64`** (rebuilt at `43fbbcf5`) |
| Spec / generation | `5de69268…` (LiveFamilies 92) / `708e4cbd…` |
| Bundle: runtime config / request template / volume-init | `14bd53c8…` / `d8c9b6cf…` / `23a7a6c3…` |
| Argv record | `57e2e473ca3fbf4bfff89c5f70b8b868c9eedd1f8e100ba12e418fa8e3d4d145`, args `89b355ab…` (UEFI vars `2f0ec42d…`) |
| Kernel plan | `28eee72d4cf13ea3ccfc929c6881e7c5e67e10d8d76129ba4f34c0e7bdac613b` (stock default `5.14.0-741.35.1.el9_9`) |
| Bootstrap template / filled plan | `3f335ee0…` / `ba85b03a…` |
| Batch template / guard argv / pod template | `096a9e1f…` / `4c945842…` / `2d6bf53c…` |
| Lock-probe templates m0 / m1-T8 | `dbb55592…` / `11760794…` |
| Window pins | `c4072b1c…` |
| Staging tarballs f3 / Rocky | `de8f6933dd7369a9deba4e981acb1525832b67ec16ac6775f3a73700bda87aeb` / `9e822cb7dc641c778e79c876543de6555113fd672bf5cdc2f8de8f97a0137dfc` |
| `session.sh` / watcher | `1cccb21fcb1cbd9be7c044c45f6cecd72e2737fd06849290108c6129d36705c2` / `a684e6a0…` |
| Rocky `authorized_keys` | `48ca9084…` (unchanged) |

The private keys, the runtime config and the tarballs are never
committed. The operator key path is
`/home/paul/tmp/claude/hfs-xz3-20261215-r38/zq3-r38-fill/operator/operator-signing-key`.
The bundle's request template names this path. The empty `0700`
directory exists and was never opened by the fill. The orchestrator
copies the key there only after this fill's review passes. It removes the copy in Phase 12 block 3 and on every stop path
after the copy.

## Fill review fixes (2026-12-16, orchestrator)

The Fable fill review (GO after B1) found one blocking line, fixed in both
sheet copies; no pin, helper, tarball or executable step moved (the sheet's
SHA-256 is pinned nowhere):

- **B1:** T9's read line printed `armed_domain_blocked` from the top level,
  where `correlate.py` writes it under `effect_seen`, so it gave `null` on
  every run. It now reads `.effect_seen.armed_domain_blocked` and
  `.effect_seen.armed_domain_errno`. On the Phase 10 dry run's `t9.json`
  it prints `"armed_domain_blocked":true`.
- **N1:** three older prose lines (Phase 10 admission findings) named the
  case's ctrl-run `stdout.log` as a source for an errno or `monotonic_ns`;
  they now say `p10-admission.py`'s token-safe record, never the file,
  and an unknown time is recorded as unknown (r35).
- **N4:** the T7 run line's comment now says `tool timeout 420-600 s`.

Rechecked after the fix: `f3-csh-lint.py run-sheet.md session.sh` rc 0;
`p10-dryrun.py run` pass, no findings; step-8 gate 16 OK, 6 of 6 restore
lines gated; `text3`/`text4` OK with `R1_SHEET=run-sheet.md`; private and
public sheets equal (`cmp`). The other non-blocking notes (N2, N3, N5-N9)
are left as run-day reading; see the review report.
