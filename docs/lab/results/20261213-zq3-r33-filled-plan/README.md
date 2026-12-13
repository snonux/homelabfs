# zq3-r33 filled run inputs (2026-12-13)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r32 fill](../20261212-zq3-r32-filled-plan/README.md) ·
[zq3-r31 record](../20261212-zq3-r31/README.md) ·
[r32 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261212-r32/README.md)

These are the run inputs for `zq3-r33`, the thirty-third attempt of zq3:
Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on the
workstation from the pin commit `968128c6f7ea3082f200bae31cab16f860de3534`
(on `main` `e3440e6`), the same pin commit and tools snapshot as the
[zq3-r32 fill](../20261212-zq3-r32-filled-plan/README.md).

**zq3-r33 is the zq3-r32 fill updated for Rocky's reboot.** The r32 fill
held for 2026-12-12 only. Its run-day refresh on 2026-12-13 found dnf
**#79** (2026-12-13 00:55 EET, 18 packages): it installed the stock kernel
`5.14.0-741.34.1.el9_9` and removed `741.29.1`. That is the "kernel split"
row of the r32 README's run-day table. Paul approved a reboot of Rocky.
At 18:59:15Z Rocky rebooted cleanly into 741.34.1. This fill re-pins
exactly what the reboot and #79 changed, from read-only facts of
2026-12-13 19:02:56Z. Everything else is the r32 fill's, renamed to
zq3-r33. zq3-r32 did not run.

**The GO.** Paul's GO of 2026-12-13 18:07 UTC answered the five questions
as recommended. This fill does not reopen them:
- (a) the helper-refusal rule: yes;
- (b) the memory rule: yes, on both Phase 0b paths, with Phase 6 as the
  hard gate;
- (c) live family mode, `LiveFamilies` 92: yes;
- (d) the r32 candidate `349e7ec8…`: reused as built, not rebuilt;
- (e) a fresh reviewer reviews this fill: yes.

The GO is used only after that review passes and Paul confirms, typed by
him, that it covers zq3-r33. The operator key is copied only after that.

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was one set of read-only observations: the facts below,
including one read-only run of the repository's iormesh check. Nothing
was written on a host. No VM was started, stopped or rebooted by the
fill, and no module, swap or mount changed. No key file was opened, and
no `operator/` directory content was read. A separate reviewer checks
this fill, and a separate operator runs it.

| | |
|---|---|
| Cases that run, in order | T1, T2, T3, T4, T6, T7, T9, T10, T11, T8 (as zq3-r32) |
| Deferred | T5 `mapped-pressure` (z64). T6b stays recorded as unsupported |
| Family mode | **live, `LiveFamilies` 92** (tx4), the first lab run in it. The watcher and Phase 8 stop the run rather than run legacy |
| Candidate | the r32 rebuild `349e7ec8…`, **reused as built** (package `/home/paul/tmp/claude/hfs-xz3-20261212-r32/package`) |
| Volume | **new**: the bundle was generated for zq3-r33 (volume `cb8d6709-…`, sessions hfs0 `0565586e-…`, hfs1 `85d68aea-…`), never the r32 fill's (lv4) |
| Run timing | for a run on 2026-12-13 or later: on the fill day **Phase 5 by 21:25 UTC** (the N1 gate refuses later), before Rocky's nightly dnf at 22:55 UTC; on a later day at least one nightly dnf run lies between these facts and the run ([Run-day refresh](#run-day-refresh)) |

## What changed against the zq3-r32 fill, and why

Every file of the fill was regenerated with r32's method, so every file
that names the run ID moved by the rename (`zq3-r32` → `zq3-r33`, the
guard root `hfs-20261213-zq3r33-fdq`, the fill paths). Beyond the rename,
these are the changes:

| File | zq3-r32 → zq3-r33 | Why |
|---|---|---|
| `kernel/rocky-kernel-plan.json` | `275c6028…` → `b23f1918…` | stock default `741.33.1` → **`741.34.1`** (#79). The candidate files equal r32's; the whole diff is `run_id` and `stock_default_kernel` |
| `argv/bhyve-argv.json` | `cc4d6087…` → **`809859f0…`** (args `598f9983…`) | UEFI vars `6dab53c8…` → **`7bf64947…`** (the reboot), the new sessions and the run ID paths |
| `bundle/` (spec, runtime config, request template, volume-init) | spec `9a946323…` → `fba77bd4…`; config `10149a2d…` → `7cf18a48…`; request template `a26d5531…` → `6031bba9…`; volume-init `454580a7…` → `3714b1c6…` | a new volume and new sessions (lv4); the spec equals r32's renamed. `OperatorPublicKey` is unchanged (`2f6d909c…`) |
| `session.sh` | `7dff134b…` → **`3d15db59…`** | `STOCK` 741.34.1, `RPID` 4180, `RLSTART` `Sun Dec 13 18:59:19 2026`, `NG`, `KP` (kernel plan), all 24 `hpin` lines, the watcher's pin |
| `sh/n1-gate.py` | `a2c35d89…` → `1c50ae50…` | **`FACTS_TOP = (79, "2026-12-13 00:55")`** |
| `sh/p5-recheck.py` | `75b663b0…` → `c8d1df97…` | Rocky's lstart `Sun Dec 13 18:59:19 2026` |
| `sh/p5-estimate.py`, `sh/p0b-swap.py`, `sh/p1-f3.sh` | see `pins.json` | PID 4180 in the RSS line; texts and comments |
| the other `sh/*` helpers | see `pins.json` | the rename only |
| `sh/p10-requests.py` | `641fae25…` → `ab262f3f…` | `fill-helper-pins.py refresh` rewrote its three template pins (the templates moved with the run ID) |
| templates: bootstrap / batch / guard argv / pod / lock-probe m0 / m1-T8 | `c5b58aa7` → `ad214e31`; `b479371e` → `dedc68c7`; `085082e7` → `00b88d87`; `91dff792` → `ea56b1ad`; `9606eead` → `43f9d8ac`; `7e2bb9f1` → `5cd70db4` | paths, the run ID, sessions, the kernel plan, config and template hashes. The pod runtime pins equal zq3-r32's |
| filled bootstrap plan | `96bae26d…` → `66de2346…` | as the templates |
| `fdescfs-pins/pins.json` | `fc1dbfdd…` → `930a1297…` | renamed only: the window pins equal r32's with `zq3-r1` → `zq3-r33` |
| stage tarballs f3 / Rocky | `8c568de3…` / `57e6d57b…` → **`bd2ccd67…` / `4cf5cc6b…`** | the argv record, volume-init, runtime config and kernel plan changed. All other 31 staged files have their r32 bytes |
| `bin/sign_watch.py` | `4fe9c8ac…` → `29f76440…` | its comment only (the signer pin and the live-mode rule are unchanged) |
| `run-sheet.md` | see below | the facts, N1, the GO record, the new section "New for zq3-r33" |
| `pins.json` | new | new values and a `refill_r33` section that lists every moved hash |

**Unchanged against the zq3-r32 fill** (checked):
- the candidate, and every package and window artifact pin;
- the pin commit, and the tools snapshot (its `git archive` tar is
  byte-identical to r32's);
- `hfs-runtime-prep` `2fbe653d…` and the signer `8d7b70bc…`: rebuilt
  twice from a fresh clone at `968128c`, with the same bytes as r32's;
- the init helper `8c02b98f…`, `okpin`, and the watcher's live-mode rule;
- the pod runtime pins, python3.9 `f52d9acc…`, and `authorized_keys`
  `48ca9084…`;
- f3: its boot (1796721150), its `ssh` `6a9e5573…`, the modules (both
  loaded, ids 26 and 27), swap (0 used), and the Phase 4 library and
  system hashes;
- the iormesh check: clean.

**In the sheet:**
- the header: run timing (the fill day, Phase 5 by 21:25 UTC, or later), the facts, and the memory margin;
- the GO record: questions (a) to (e) are now Paul's answers of 18:07Z,
  with the fresh review and his confirmation for zq3-r33 required. The
  "if not confirmed" fallbacks are gone, because the answers are yes;
- the N1 paragraphs: #79, the reboot, and this fill's gate tests;
- Phases 0b, 1, 5, 7 and 12: PID 4180, the lstart, boot `537a185a-…`,
  UEFI vars `7bf64947…`, and stock `741.34.1`;
- Phase 3's pod-digest note now names #79;
- the new section "New for zq3-r33". "New for zq3-r32" is kept as
  history.

The execution notes and the kept decisions are r32's text unchanged
(only the heading names zq3-r33). `scratch/sheet/make-sheet33.py` and
`hand33.py` derive the sheet from r32's committed sheet. Every hand edit
matches exactly once. A review listing shows the remaining r32 mentions,
which are history or origin labels such as "r32:".

**Tools note for the reviewer (Phase 0, not a plan revision).** `main`
(`d7139ed`) has moved past the pin commit. `git diff --stat 968128c main
-- tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts
docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window` shows exactly two
**new** files, `tools/lab/native-txn-plan.md` and
`tools/lab/native-txn-plan.py` (SN25, commit `62993122`, 146 insertions).
No sheet line, helper, pin or session function names them. The pin
commit stays `968128c` (Paul's decision), and the sheet's Phase 0
paragraph says that this diff is accepted as such. Any other path in it
makes the diff a plan revision.

## Phase 1 facts (2026-12-13 19:02:56Z)

Read-only, with pinned host keys: `docs/lab/f3-host-known_hosts` with
`HostKeyAlias f3`, `docs/lab/rocky-known_hosts`, and
`docs/lab/f3-known_hosts`. `StrictHostKeyChecking=yes`, no global
known_hosts, and f3's tcsh got `sh` scripts on stdin. The ssh functions
are the r32 run-day refresh's. Nothing was written on f3 or Rocky. The
[public facts](facts/) are zq3-r32's set. The Rocky Phase 1 batch, the
raw iormesh listing and the stderr files stay private.

**f3:**
- boot `1796721150` (2026-12-08 09:12:30 UTC), unchanged;
- `rocky` Running with **bhyve PID 4180**, lstart **Sun Dec 13 18:59:19
  2026**; every other VM is Stopped, and `/dev/vmm` = `rocky`;
- `fdescfs.ko` (id 26) and `fusefs.ko` (id 27) are loaded, with no fuse
  or fdesc mount. Phase 1a unloads both;
- swap 0 of 2,097,152 KiB used: Phase 0b's skip;
- memory: free 2,185,725 pages, inactive 679,766, active 167,037, wired
  984,631; ARC 3,166,710,104 bytes (`c_min` 527,494,912). Free + inactive
  + reclaimable ARC is 2,592,326 pages above the 917,504-page floor.
  `active_based` is **+0.30 GB** above the Phase 6 bar (`p5-estimate.py`
  on this reading, with laundry and RSS at 0). Rocky had been up only 3
  minutes;
- `zroot` 341 GB free. The zq3-r33 staging, window and guard-root paths
  are absent. f3 `/usr/bin/ssh` is `6a9e5573…`, unchanged;
- **UEFI vars `7bf64947…`** (`6dab53c8…` at the r32 fill; the reboot
  changed them). `rocky.conf` is unchanged;
- the five python3.12 library hashes and the system files equal the r32
  fill's.

**Rocky:**
- **boot ID `537a185a-0ba0-4259-83ab-b5f9a4ea4d1a`**, up 3 minutes, after
  Paul's approved reboot of 18:59:15Z;
- **running kernel = grub default = `saved_entry` =
  `5.14.0-741.34.1.el9_9`**, and `next_entry` is empty;
- Enforcing. There is no `hfs-xz3` boot file and no `/etc/homelabfs`;
- `authorized_keys` `48ca9084…` (657 bytes, unchanged); python3.9
  `f52d9acc…`;
- stamp `2026-12-13` (written 00:59:03 EET);
- newest dnf transaction **#79** (2026-12-13 00:55, 18 packages: the
  kernel 741.34.1 packages installed; kernel-tools, kernel-tools-libs
  and kernel-headers upgraded; 741.29.1 removed);
- the pod runtime hashes and NEVRAs equal zq3-r32's, so the pod pins did
  not move;
- the upgrade journal holds this boot only (`-- No entries --`). The
  timer's next tick was due at 21:09:25 EET (the `OnBootSec` tick, which
  finds today's stamp and only logs the deferred reboot);
- **iormesh (`rocky-iormesh-check.sh`):** exit 0, `iormesh-check: clean`.
  No iormesh process (150 processes read), and one systemd unit's own
  network namespace (PID 770) was recorded.

## Run-day refresh

The facts above are of 2026-12-13 19:02Z, after that night's dnf run and
Rocky's reboot. **Rocky's `dnf-automatic` runs every night at 22:55 UTC.**
A run on 2026-12-13 (the fill day) meets no nightly run if Phase 5
starts by **21:25 UTC**; the N1 gate (`sh/n1-gate.py gate`) refuses
later. The fill's gate tests pass the real 19:02Z records at 19:45Z and
21:25Z and refuse them at 21:26Z. A run on a later day meets at least
one nightly run, so its dnf-dependent facts may be stale. This section
says exactly what is read again and which pins a difference changes.

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md), a run on the fill day included:
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat 968128c6f7ea3082f200bae31cab16f860de3534 <main>` over the tools: it
   must be empty, or show tests and docs only, or exactly the two new
   `native-txn-plan` files named [above](#what-changed-against-the-zq3-r32-fill-and-why).
3. **Read-only facts, for comparison only,** against the fill's facts.
   Save them outside `$E`. They are never Phase 1 records, so no `p1begin`
   and no `memgate`.
4. **Any update or new fill that a difference needs, then its review**
   (below). With no difference, there is nothing to do here.
5. **Phase 0 again.**
6. **Paul's GO.** The operator key is copied only after it.
7. **Phase 0b** (the skip at 0 used, otherwise the one swap cycle,
   behind its own `p1begin`), **then a new Phase 1** (`p1begin` first), **then
   Phase 1a straight away.** A difference found here stops the run; start
   again at step 1.

**What the run day must read again on Rocky, and what each result
changes:**

| Read again (step 3) | If it differs from the fill | Pins that change |
|---|---|---|
| `dnf history` newest transaction (#79 at the fill) | **#80 or later: stop for a reviewed update**, even if nothing pinned changed | `sh/n1-gate.py` (`FACTS_TOP`) and the sheet's N1 lines; then that helper's line in `session.sh`'s `hpin`; then `session.sh`'s hash in the sheet's Phase 0 list and in `pins.json`; then `fill-helper-pins.py check` and `requests` and the gate tests again. hpin refuses a stale pin |
| the upgrade stamp | on a later day it differs: it must read the run day's local date | none (Phase 1 requires that day's stamp) |
| running kernel against the grub default | **the kernel split** (the transaction installed a `kernel` package, as #79 did): Paul must approve a reboot of Rocky. Then a new fill and its review (this fill is that case) | the kernel plan (stock default), the argv record, `session.sh` (`STOCK`, `RPID`, `RLSTART`, `NG`), `p5-recheck.py`, `p0b-swap.py`, the stage tarballs |
| `python3.9` SHA256 (`f52d9acc…`) | a reviewed update | its pin in Phases 1, 3 and 4 and the observer's interpreter pin; the pod rootfs digest is then no longer expected to be zq3-r31's |
| `podman`, `crun`, `conmon`, `seccomp.json` (SHA256 and NEVRA) | a reviewed update | `pod/pod-request.TEMPLATE.json` (derived again), then `fill-helper-pins.py refresh` (`sh/p10-requests.py` pins that template; never by hand), then `hpin`, `session.sh`'s pin, `pins.json` |
| Rocky's PID (4180), start time (18:59:19Z) and boot ID (`537a185a-…`) | a Rocky restart: a new fill and its review | as for the kernel split, without the kernel plan |
| `authorized_keys` hash (`48ca9084…`) | stop and ask Paul | its pin in Phases 1, 4, 5x and 12 |
| the iormesh check | a finding line (exit 1): the run waits, and the orchestrator coordinates | none |

On f3 the same step reads the boot time, the VM list, the modules, swap,
memory, the UEFI vars and `ssh`:
- **an f3 reboot or changed UEFI vars (`7bf64947…`):** a new fill and its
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

A second Phase 1 needs `p1begin` and a new label. Never reuse passes, `EA`,
window plans, boot entry IDs or readings from an earlier attempt.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the nightly
run. Phase 2 does not start before then either. **The sheet's fixed UTC
cutoffs assume winter time (EET, UTC+2).**

## Inputs

[pins.json](pins.json) (`5352b2cc…`) holds the full hashes. The main
ones:

| Input | SHA256 |
|---|---|
| Candidate manifest | `349e7ec8dea9d819f05281211c2ec392346173a285d9b17f88c75fb4d98f8ef9` (reused) |
| Daemon / kernel `feefd6ba…` build ID / exporter | `b7b884b6…` / bzImage `c95c5de8…` / `4be8a0b9…` (unchanged) |
| `hfs-runtime-prep` / signer | `2fbe653d…` / `8d7b70bc…` (go1.27.4 at `968128c`, two builds equal to r32's) |
| Spec | `fba77bd4…` (LiveFamilies 92) |
| Bundle: runtime config / request template / volume-init | `7cf18a48…` / `6031bba9…` / `3714b1c6…` |
| Argv record | `809859f0dd822441a77857fd246c87ef1d28ba85b9f5c0f85de283d49b59f113`, args `598f9983…` (UEFI vars `7bf64947…`) |
| Kernel plan | `b23f19183bd0bd17789ec3ff5630417f7399c93a448f0fff1f411dea119893a4` (stock default `5.14.0-741.34.1.el9_9`) |
| Bootstrap template / filled plan | `ad214e31…` / `66de2346…` |
| Batch template / synthetic check copy (not a pin) | `dedc68c7…` / `d84ad6af…` |
| Guard argv / pod template | `00b88d87…` / `ea56b1ad…` |
| Lock-probe templates m0 / m1-T8 | `43f9d8ac…` / `5cd70db4…` |
| Window pins | `930a1297…` |
| Staging tarballs f3 / Rocky | `bd2ccd67cdc0d1f5843cf79aa77fb867da8f3a242daa000dd0938a40fb02ee84` / `4cf5cc6b000d1c7d1449f913a7656cbe8e1a456aa8a31a3c221f66c32a431573` |
| `session.sh` / watcher | `3d15db59b1133a06bab71ba0fb0f152dca7997fbac1c96a60e5d7be0a8271c3c` / `29f76440…` |
| `n1-gate.py` / `p5-recheck.py` / `p0b-swap.py` / `p10-requests.py` | `1c50ae50…` / `c8d1df97…` / `b6aa1269…` / `ab262f3f…` |
| Rocky `authorized_keys` | `48ca9084…` (unchanged) |

The private keys, the runtime config and the tarballs are never
committed. The operator key path is
`/home/paul/tmp/claude/hfs-xz3-20261213-r33/zq3-r33-fill/operator/operator-signing-key`.
The bundle's request template names this path. The empty `0700`
directory exists and was never opened by the fill. The orchestrator
copies the key there only after the review and Paul's GO for zq3-r33,
and removes the copy in Phase 12 block 3 and on every stop path after
the copy.

## Checks

All checks ran on the workstation with no host contact. Heavy steps ran
in memory-capped scopes (6G for Go builds and the Phase 0 block). No
scope was killed.

- **Helper pins (0y4), after `pins.json` and the sheet existed.**
  `fill-helper-pins.py refresh` had rewritten `sh/p10-requests.py`'s
  three template pins before `hpin` was computed. A second `refresh`
  found nothing to refresh. The sheet's own Phase 0 block 1 then ran as
  written (`scratch/p0-run.sh`), and every line passed:
  - `argv.py verify` and `check-argv` (`verified: true`);
  - `bootstrap.py check` (`66de2346…`);
  - `check-retained9p.sh check` on the synthetic copy (four cases;
    mapped-pressure deferred);
  - workstation `ssh` `d4c70b09…`;
  - `hpin`, `okpin`, and the eleven-file `sha256sum` list (all OK);
  - `f3-csh-lint.py run-sheet.md session.sh` (rc 0, no finding);
  - `fill-helper-pins.py check` (`24 helpers, 4 pins, 0 findings`, rc 0)
    and `requests` (`"pass": true`, the three requests, rc 0);
  - the `LiveFamilies` `jq` line (`true`, rc 0).
- **Every `sh/*` helper that can run at fill time:**
  - `scratch/helper-tests.sh` and `scratch/helpers-run.sh` ran on
    zq3-r31's real records. Their output has the same shape as the r32
    fill's, line for line;
  - `p4-observer.py` passes the renamed record (PID 4180, the new
    lstart, daemon `b7b884b6…`) and refuses it with daemon `26d1f3a7…`;
  - **`p5-recheck.py` refuses zq3-r31's lstart and r32's `Sat Dec 12
    06:28:27 2026`, and passes `Sun Dec 13 18:59:19 2026`**;
  - `p5-estimate.py` reproduces zq3-r31's two estimates byte for byte;
  - the NG line passes the native guard's `parse_args`/`check_request`
    with `4180 'Sun Dec 13 18:59:19 2026'`.
- **N1 gate (`scratch/gate-tests.py`): ALL-OK.**
  - The real 19:02Z records give GO at 19:45Z and 21:25Z, and STOP at
    21:26Z. Later times on the 13th (21:30Z, 22:56Z, 23:10Z) give STOP.
  - On the next day (2026-12-14): a fresh Phase 1 with that day's stamp and #79 gives
    GO, 25 minutes after the upgrade gives STOP, and 35 minutes after
    gives GO.
  - A synthetic #80 and real #78 and #76 records give `dnf_unchanged`
    false (exit 3) and the gate gives STOP.
  - The r32 fill's gate and zq3-r29's gate both refuse the real #79.
- **Fill tests (ported to r33):** `budget-tests.py` ALL-OK (32 cases).
  The other tests run without a network:
  - `p0b-swap-tests.py` 30 OK (this fill's reading takes the skip);
  - `mem-floor-tests.py` 9 OK; `evpick-tests.py` 11 OK;
  - `r29-1-tests.py` 8 OK, `r29-2-tests.py` 12 OK, `r29-3-tests.py` 7 OK;
  - `text4-tests.py` 12 OK; `text3-tests.py` (see below).
- **Repository sheet-pass tests** at the pin commit (`test_sheet_pass`,
  `test_sheet_pass_lines`, `test_sheet_pass_step8`): **80 OK**.
- **Step 8 gate (pu4, 2y4):** `scratch/step8-sheet33.py` ran 16 OK. All
  six restore lines in the sheet are gated.
- **Live family mode:** `scratch/family-mode-check.py` found nothing.
  `scratch/watch-test.py` 9/9 PASS.
- **Plans and negatives:**
  - the kernel plan passes, and r31's package `b30c2d27` refuses ("use
    the r32 rebuild (349e7ec8)");
  - the bootstrap template refuses and the filled plan passes. The r31
    and r32 kernel plans and the r31 daemon refuse;
  - the batch template refuses as designed, and the synthetic copy
    passes. Older candidates refuse;
  - the guard argv equals `bootstrap.py`'s;
  - the pod template passes, and its malformed variants refuse.
- **Fresh volume (lv4):** `make-pins.py` checks the volume and session
  IDs against both zq3-r31's and zq3-r32's generation. They differ.
- **Window (synthetic fills):** the synthetic fill passes with the r32
  artifacts. The r31 and older artifact hashes refuse. The modules-loaded
  state refuses (`fdescfs module present`), which is why Phase 1a
  unloads both.
- **Staging:** the two tarballs were built twice with equal hashes:
  - 35 files matched their expected hashes;
  - every entry is 0/0, with no parent entry;
  - against r32, exactly four staged files differ: the argv record,
    volume-init, runtime config and kernel plan.
- **Secrets:** `scratch/secret-scan.py` on the public directory found
  nothing. For `gitleaks`, see the commit.

## Open risks

The risks are r32's R1 to R3 and R6 to R11, unchanged
([r32 README](../20261212-zq3-r32-filled-plan/README.md#open-risks)):
- the first lab run in live mode;
- cy4's probe retry, which has never run in the lab;
- the new daemon's first run on f3;
- sheet lines never run on a real host;
- no measured timeline past T4;
- iormesh;
- `p10-retained.py` ran only to its designed refusals.

What is new:
- **R4' Rocky's incarnation.** The fill pins PID 4180, boot `537a185a-…`
  and UEFI vars `7bf64947…`. Any restart before the run needs a new fill.
- **R5' timing.** On the fill day Phase 5 must start by 21:25 UTC. After that,
  the run moves to a later day, and the dnf run of 2026-12-13 22:55 UTC
  (and every later one) lies between these facts and the run.
- **R10' memory.** Rocky had been up for only 3 minutes at the facts, so
  its RSS was small. `active_based` +0.30 GB will probably be lower at
  Phase 5. The drain and Phase 6, the hard gate, decide.
- **R12 the GO's scope.** Paul's 18:07Z GO was given for the run of
  2026-12-13 with a fresh review. Whether it covers zq3-r33 after that
  review, or whether he types a new GO, is his call. `pins.json` records
  `go: NONE YET` for zq3-r33.
- **R13 small fact differences, recorded as harmless:**
  - the launch facts list the interfaces in a different order (`tap0
    wg0` instead of `wg0 tap0`). Only the set and the bridge members
    count;
  - the upgrade journal is empty on the new boot.

## Reviewer checklist

1. The facts in `pins.json`, `session.sh`, `sh/n1-gate.py`,
   `sh/p5-recheck.py` and the sheet agree with [facts/](facts/):
   - PID 4180, lstart `Sun Dec 13 18:59:19 2026`, boot `537a185a-…`;
   - stock `741.34.1`, dnf #79 of 2026-12-13 00:55;
   - UEFI vars `7bf64947…`, f3 boot 1796721150, module ids 26 and 27.
2. **The candidate is reused unchanged**: the manifest `349e7ec8…`, and
   the kernel plan's files equal the r32 plan's. Only `run_id` and
   `stock_default_kernel` differ.
3. Every moved hash in the table above is in `pins.json`'s `refill_r33`
   section, and nothing else moved apart from the rename.
4. The GO record (header, Phase 0, Phase 5 step 1c, the rules) states
   Paul's 18:07Z answers and requires the review and his confirmation
   for zq3-r33. No "if not confirmed" fallback is left.
5. The execution notes and the kept decisions are r32's text unchanged;
   "New for zq3-r33" lists the changes.
6. The tools note: the only paths in `git diff 968128c main` over the
   pinned tree are the two new `native-txn-plan` files.
7. The helper pins: `fill-helper-pins.py check FILL` and `requests FILL
   PLAN` exit 0.
8. No key material is in the commit, and `operator/` was never opened.
