# zq3-r28 filled run inputs (2026-11-29)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [zq3-r27 fill](../20261128-zq3-r27-filled-plan/README.md) ·
[zq3-r27 record](../20261128-zq3-r27/README.md) ·
[r28 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261128-r28/README.md) ·
[2q4 correlator rule](../../../../tools/lab/retained9p/README.md)

These are the exact run inputs for `zq3-r28`, the twenty-eighth attempt of
zq3: Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on
the workstation from `main` `8ecb7d8`. They follow the
[zq3-r27 fill](../20261128-zq3-r27-filled-plan/README.md).

**No authority follows from these files.** Every class A step in the
[run sheet](run-sheet.md) still needs Paul's explicit final GO, the Phase 1a
unload and T7 (A8) included. Paul has not given GO for r28 or for copying
the operator key. The private `operator/` directory is empty, and nothing in
the fill read a key. **zq3 acceptance stays incomplete by design**, because
T5 does not run.

**Blocker at the facts (Q1): f3 memory is below the native guard's floor.**
Phase 4's guard needs free + inactive of at least 3.5 GiB (917,504 pages).
It was 877,700 pages (39,804 short) at 15:31:17Z and 888,554 pages (28,950
short, about 113 MiB) at 15:47:51Z. Phase 1 now checks this before anything
changes.

**Run timing.** A run today, 2026-11-29, needs no refresh if **Phase 5
starts by 21:25 UTC** and the run ends before the 22:55 UTC dnf run
(cutoffs: no new case or step after 22:15 UTC, fallback 22:35 UTC, guest
poweroff before 22:45 UTC). The review and Paul's GO come first. Any later
day needs the [run-day refresh](#run-day-refresh-a-later-run-day-only).

## The kernel split and the approved reboot

- **The split:** the first read-only facts (2026-11-29 15:25:04Z) showed
  that dnf **#70** (00:55 EET, the 2026-11-28 22:55 UTC nightly run) had
  made `5.14.0-741.28.1.el9_9` the grub default while Rocky still ran
  `741.27.1`. The fill stopped there.
- **The reboot:** Paul approved one maintenance reboot, and the
  orchestrator did it. The records (private,
  `/home/paul/tmp/claude/hfs-xz3-20261128-r28/reboot-20261129/`) give
  `stop-rocky` issued at 15:29:03Z (`rc 0` by 15:29:09Z) and `start-rocky`
  `rc 0` at 15:29:10Z. These are action times, not a measured downtime. The
  15:29:51Z check showed Rocky on `741.28.1`. **That approval is used up**;
  another split needs a new one.
- **The pre-reboot facts** are kept, unchanged, in the private fill
  (`pre-reboot-facts-20261129T152504Z/`, with their `STAMP`). No input uses
  them. The live facts were taken again at 15:31:17Z.

## What changed since zq3-r27

- **Run ID** `zq3-r28`, guard root `/var/tmp/hfs-20261129-zq3r28-fdq`.
- **Candidate `86bc0cb7…`** (from `64a9e58`, also its repository baseline).
  The pins and package hashes below were computed from the package and
  agree with its evidence README:
  - **guest kernel, new** (3q4/5q4): build ID `1817bbb3…`, bzImage
    `cc8ad991…`, vmlinux `ef427aba…`, System.map `dd24f024…`. The plan's
    config, `modules.*` and the five modules equal zq3-r27's;
    `Module.symvers` (not in the plan) is `b68cf94a…` again;
  - **daemon, new** (1q4/7q4): `6d8719af…`. It has never run on f3, so
    **Phase 4 step 1a is required**;
  - **window, new:** `899753f8…`, `3b77c39c…`, inspector `6d8719af…`;
  - **exporter** `8cadae40…`, unchanged.
- **Stock kernel `741.28.1`** in the kernel plan, Phases 1, 3, 11 and 12 and
  the final checks. No pinned tool hard-codes a stock version: no `.py`,
  `.sh`, `.go` or `.json` file under `tools/`, `internal/` or `cmd/` names
  one.
- **`n1-gate.py` expects dnf #70.**
- **Tools:** `controller.py` and `rocky_kernel.py` have new hashes.
  **`correlate.py` is re-pinned** from `d20f9753…` to `8e685ac8…` (2q4).
  `hfs-runtime-prep` and the signer were rebuilt at `8ecb7d8`. `git diff
  64a9e58 8ecb7d8` changes no `.go` file, `go.mod` or `go.sum`, so both
  match the candidate's source.
- **Sheet:** see the next two sections and "New for zq3-r28" in the
  [run sheet](run-sheet.md).

**The "staged" `correlate.py` is the workstation snapshot's copy.** It is
not in either staging tarball and was not in zq3-r27's: it never runs on f3
or Rocky. The sheet runs it from `$S`, and `pins.json` names its hash
(`workstation_tools.lab_tools`).

## Sheet decisions

1. **READDIR refusal (1q4/7q4).** The `PREPARING` / INDETERMINATE / `-110` /
   `Open` ≥ 1 text is gone. A refused page ends TERMINAL/IO in the same
   CALL, the `listdir` fails at once, and `Open` returns to 0. It and any
   `malformed READDIR page` line are findings.
2. **Advance lines (3q4/5q4).** Both strings are copied from patch 0004
   (after its `9p-hfs: session %pUb ` prefix). They are expected. An
   `EXPECTED_TARGET` recall after one of them is R27-2 again.
3. **Correlator rule (2q4).** Stated in the sheet. **Any refusal still
   stops the matrix.**
4. **Baseline recall check: included.** `controller.py` records no baseline
   OBSERVE. `correlate.py` binds only the one it is given, refuses a row of
   `evidence.controller.recalls.recalls` with `outcome` `OPEN`, and needs
   rising sequences. From the second case on it also needs the baseline to
   follow the previous release, which a later OBSERVE still does. So a
   second baseline for one case is allowed, and no tool was changed:
   - `basewait CASE` (session.sh) is in T1-T4's BEGIN/END blocks, between
     the baseline and `probe`/`next`. `sh/p10-baseline.py` uses the
     correlator's own checks;
   - a recall in flight means a 10 s foreground wait and a fresh OBSERVE at
     the next sequence, at most twice (zq3-r27's longest recall took 8.6 s).
     Nothing is overwritten. Any other result means the case is not
     dispatched, and the run goes to Phase 11;
   - `BL` names the accepted baseline and is cleared first. Each retry moves
     later sequences up by one, so the failure OBSERVE now takes its number
     from `nextseq` (the timing log, lost replies included) instead of a
     hand-edited `L+3`;
   - at 30 s per OBSERVE (the budget table's figure) it takes at most 80 s,
     within the T1-T4 row's 90 s slack; that 30 s is a planning figure, not
     an enforced timeout. The guard budgets are unchanged.
5. **Block 2b (R27-3).** Its lines are single simple commands
   (`ownersnap`, `ownercheck`, `ownerretry`) with R25-2's behaviour.
6. **Kept:** gn4, 9n4, hp4 (any `view retire` errno other than 0 or -11 is a
   finding), the R25-2 retry and the R23-2 wait rule.
7. **Past T1 (first real run).** T8's check named zq3-r10's m1 session
   (`df8e1015-…`); it now names this run's (`9cb9dc17-…`). T9's lost-reply
   check does not use the fence rule; T10 needs a quiesced controller, and
   T11 binds no OBSERVE. Uncertain points are Q2 to Q4.

Not asked for, but added: the Phase 1 memory check (Q1).

## Phase 1 facts (2026-11-29 15:31:17Z)

Read-only, as in zq3-r27: pinned host keys, `StrictHostKeyChecking=yes`, no
global known_hosts, one bounded batch per file. Nothing was written on f3 or
Rocky. The [public facts](facts/) are zq3-r27's set; the Rocky Phase 1 batch,
the stderr files, the f3 ssh line and the pre-reboot facts stay private.

**f3:**
- boot `1794574308`, unchanged; `rocky` Running (PID 54016); `freebsd`,
  hfs-test0..2 and **iom1-3 Stopped**; no iormesh k3s VM listed; `/dev/vmm`
  holds only `rocky`;
- `fdescfs.ko` 44 and `fusefs.ko` 45 loaded, no fuse/fdesc mount: **Phase
  1a runs**. Swap 0: no Phase 0b;
- memory (15:31:17Z, 2 minutes after the reboot): free 749,889 pages (3.07
  GB), inactive 127,811 (0.52 GB), active 1.53 GB, wired 11.33 GB, ARC 9.90
  GB. At 15:47:51Z: free 760,737, inactive 127,817, ARC 9.93 GB, swap 0;
- the r28 paths are absent; zroot ONLINE, 340G free; the PoC share present;
  f3 `/usr/bin/ssh` `6a9e5573…`;
- **UEFI vars `234b6c57…`** (`7c270026…` at the zq3-r27 fill);
  `rocky.conf` `c101adf1…`, vm-run `43753bc8…` and firmware `6b48e967…` are
  unchanged.

**Rocky:**
- lstart `Sun Nov 29 15:29:10 2026` UTC, boot ID
  `23ba7631-5bdf-48c6-8efc-90815d4455ef`;
- **running kernel = grub default = `saved_entry` = `741.28.1`**,
  `next_entry` empty, `needs-restarting -r` `rc 0`, systemd `running`;
- Enforcing; no `/.autorelabel`, `hfs-xz3` boot file or `/etc/homelabfs`;
  `authorized_keys` `e08542dc…` (one line), python3.9 `729ac37f…`;
- stamp `2026-11-29` (00:58:54 EET). dnf **#70** altered 18 packages, all
  kernel ones, and removed 741.22.1. The pod runtime hashes and NEVRAs equal
  zq3-r27's, so the pod pins did not move.

## Run-day refresh (a later run day only)

After that day's 22:55 UTC nightly run has stamped, before any class A step:
1. The sheet's Phase 0 block, and `git diff --stat 8ecb7d8 <main>` over the
   tools (empty, or tests and docs only).
2. Fresh read-only Phase 1 facts, compared with the 15:31:17Z ones:
   - the running kernel must equal the grub default, both stock. **A split
     stops the run again:** Paul must approve another reboot, which means a
     refill;
   - a new transaction (#71 or later) that changed nothing pinned: update
     `n1-gate.py`'s expected transaction and the sheet's N1 lines, then its
     hpin in `session.sh`, then `session.sh`'s hash in the Phase 0 list and
     `pins.json`. hpin refuses a stale pin;
   - a changed pod runtime, a Rocky restart, changed UEFI vars or an f3
     reboot: refill;
   - every iormesh VM Stopped, `/dev/vmm` = `rocky`, swap 0, and the Phase
     1 memory floors met.
3. Paul's final GO; the operator key is copied only then.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the nightly
run. Phase 2 does not start before then either (23:30 UTC).

## Inputs

[pins.json](pins.json) holds the full hashes. The main ones:

| Input | SHA256 |
|---|---|
| Candidate manifest | `86bc0cb7daac4f9af9164f740642d469621046ee65a1f826eee90aee09de6788` |
| `hfs-runtime-prep` / signer | `78aa26c1…` / `86af6f6c…` (go1.27.4, `vcs.modified=false`; two builds of each, the second with `-a`, were identical) |
| `controller.py` / `rocky_kernel.py` / `correlate.py` | `76390391…` / `7b9a02f3…` / `8e685ac8…` |
| `guest.py` (the batch `probe_sha256`) | `e436ae72…`, unchanged |
| Spec | `0351b3ca…` (zq3-r27's renamed) |
| Bundle: runtime config / request template / volume-init | `a8f0bcd7…` / `b17d6e95…` / `96a88ebd…`; sessions hfs0 `53d620f0-…`, hfs1 `9cb9dc17-…`; volume `457790b4-…` |
| Argv record | `4b47c6aa…`, args `28352929…` |
| Kernel plan | `aa77b919…` |
| Bootstrap template / filled plan | `78db4a10…` / `e5ab2aae…` |
| Batch template / synthetic check copy (not a pin) | `e33bed12…` / `18931c28…` |
| Guard argv | `1acd30e8…` |
| Pod template | `f29ce0c5…` |
| Lock-probe templates m0 / m1-T8 | `b85101e7…` / `4e58101a…` |
| Window pins | `593e7309…` |
| Staging tarballs f3 / Rocky | `b04957ec…` / `80ecfefa…` |
| `session.sh` / watcher | `0157c80e…` / `b1073515…` |
| `n1-gate.py` / `p4-observer.py` / `p10-baseline.py` | `ee07290e…` / `6e42c25f…` / `8d2e20eb…` |

The staging tarballs hold 17 f3 and 18 Rocky files (tar mtime
`2026-11-29T00:00:00Z`, `0/0` owners, no parent entry). Against zq3-r27,
these files changed:
- **f3:** the daemon, the two window artifacts, the argv record, volume-init
  and the runtime config;
- **Rocky:** bzImage, System.map, the kernel plan and `rocky_kernel.py`.

Both tarballs came out the same when built again, and all 35 extracted
hashes matched. The private keys, the runtime config and the tarballs are
never committed.

## Signing and run-time fills

As in the [zq3-r27 fill](../20261128-zq3-r27-filled-plan/README.md#signing),
with these values:
- the watcher `b1073515…` signs only the two exact commands in
  `pins.json` (`bootstrap.signer_enroll` and `signer_bind`), and only with
  the signer `86af6f6c…`;
- the operator key path is
  `/home/paul/tmp/claude/hfs-xz3-20261128-r28/zq3-r28-fill/operator/operator-signing-key`.
  It is empty until Paul's GO.

The [run-time fills](../20261128-zq3-r27-filled-plan/README.md#run-time-fills)
are zq3-r27's, with stock `741.28.1`, dnf #70, module ids 44 and 45, the
15:31:17Z incarnation, and daemon `6d8719af…` in F3a (**required**). F1
(`6a9e5573…`) and F24 (`hfs_fdattr`) are filled. `PM` is expected to be
`34a71569…`; any other digest is explained before `build`. `BL` is new:
`basewait` sets it for each case.

## Checks

All ran on the workstation. Only the facts and the later memory reading
contacted a host, read-only.

- **Snapshot and clone:** the snapshot archive and a fresh `git archive
  8ecb7d8` are the same bytes, and the extracted contents match. The clone
  is clean and at `8ecb7d8`.
- **Phase 0 block**, extracted from the final sheet: `argv.py verify`,
  `check-argv`, `bootstrap.py check`, the synthetic batch check (four cases,
  T5 deferred, `fd_attr` true), workstation ssh `d4c70b09…`, `hpin`,
  `okpin` and the six `sha256sum` pins passed.
- **Kernel plan negative:** the r27 package refuses: "use the r28 rebuild
  (86bc0cb7)".
- **Bootstrap:** the unfilled template refuses and the filled plan passes.
  Refused: a missing fd_attr field, the r27 manifest, the r27 kernel plan, a
  missing manifest, and the r27, r26, r25, r23/r24 and r21/r22 daemons.
- **Batch:** the template refuses as designed and the synthetic copy passes.
  The superseded candidates `63b9060b…` (r27), `80cd01bb…` (r26), r25 to
  r20 and the first r21 rebuild all refuse. So do the seconds, deferral and
  fd_attr shape cases.
- **Accepted on purpose:** the pre-bl4 shapes without any fd_attr field, in
  the batch and the bootstrap plan (as in zq3-r27). They are not this
  run's plans.
- **Guard argv** equals `bootstrap.py`'s and passes `runtime-guard.py`'s
  own checks. **Pod template** accepted; its malformed variants and the old
  fixture pins refuse.
- **Window (synthetic fills):** zq3-r8's real facts with the r28 hashes
  fill. The r27 and older artifact hashes refuse, and so do facts with both
  modules loaded.
- **N1 gate:** 21 cases. The real 15:31Z records give GO at 15:40Z and
  21:25Z and STOP at 21:26Z. **The #69 negatives:** r28's gate on a #69
  record, and zq3-r27's own gate (which expects #69) on the real #70 facts,
  both report `dnf_unchanged: false`. `phase1` always exits 0 and that field
  is its verdict, so these are not nonzero exits. #68 and a synthetic #71
  are false too.
- **Helpers on zq3-r27's real records:** process observer (renamed with
  `6d8719af…` passes; with its own daemon, or unrenamed, it refuses), fence
  (`fenced: false`, twice), recalls (6; advances 34, self_admissions 11),
  READY and batch fill (refuse the r27 run), admission (8910.9 ms, no
  failure), `p5-recheck` (the old lstart refuses, the new one passes) and
  `p5-estimate` (byte for byte). The lock-probe templates and the `NG` line
  pass their tools' own checks. Guard budget: 22 cases. The watcher signed
  only the two exact requests with a fake signer, and the real pin refused
  the fake one.
- **Sheet dry run:** 95 lines, `HARNESS-DONE lines=95 L=2` (zq3-r27's 91
  plus four `basewait` lines), with the real tools and stub hosts. The
  direct failure OBSERVE (the harness's own copy, at a fixed sequence) and
  38 helper cases passed. A READY run without `hfs_fdattr` rows refuses. The
  dry run never wrote the live `vars.env`.
- **`basewait` dry run** (`dryrun/basewait.py`): 8 scenarios for each of the
  four sheet lines, all as designed. No recall in flight: ready, with no f3
  call. One or two in flight, then none: ready with `-2` or `-3`. Three in
  flight: timeout, `rc 3`. A failed or empty OBSERVE, a missing recall
  history or an existing retry file: `rc 2`. Every failure leaves `BL`
  empty, even after a stale one. The correlator's recall check refuses the
  in-flight baseline and accepts the fresh one.
- **Block 2b dry run:** zq3-r27's four scenarios, with the same results. It
  also checks that every line but the final `ls | grep` is a simple command.
- **Suites** at `8ecb7d8`: retained9p 461, directlaunch 26, `tools/lab` 249
  (3 skipped), artifacts 50, and `go test -race` for
  `internal/runtimeprep` and the two tool packages (which have no tests).
  `shellcheck` is clean for `build-stage.sh` and the `sh/` shell helpers;
  `session.sh` passes `bash -n`.
- **No full Go suite was run:** no Go code changed since `64a9e58`, and the
  candidate's evidence README has that suite, its `-race` timeout and its
  two `provider` harness failures.

**Staged correlator on zq3-r27's real T1.** These runs used scratch copies
of r27's `ctrl-run` and the two OBSERVEs. The plan, state, case log and both
OBSERVEs hash the same before and after in r27's fill. `release` was not
run.
- **With the staged `controller.py`**, the staged `correlate.py` refuses:
  that controller admits only `86bc0cb7…`, and r27's plan names `63b9060b…`.
  That is by design, before any correlation rule.
- **With r27's own `controller.py` (`466fd5dc…`)**, the same staged
  `correlate.py` (`8e685ac8…`) **accepts T1**. The record is exactly the
  expected
  `a6bbffe7330f7810772970676cee4e7f0e59b612df0fe257c2e592081d3085b4`.

So this checks the staged correlator's rule on real evidence, but not the
exact pair that r28 runs. The synthetic dry run covers that pair.

## Findings and open questions

- **Q1 f3 memory (blocks the run as of 15:47:51Z).** See the numbers above.
  The native guard (`native-test-guard.py`, host profile) would refuse Phase
  4's first guarded step, after staging but before Rocky stops. The sheet's
  Phase 1 check stops earlier, before Phase 1a. It allows bounded waits and
  fresh readings, but never freeing memory to pass. The reboot left less
  inactive memory than at the r27 fill (1.73 GB there); whether it recovers
  by itself is unknown. Lowering the floor or freeing memory is a decision
  for Paul, not a fill or run-time step.
- **Q2 a recall still OPEN at the retained OBSERVE.** The correlator also
  refuses when a recall started after the baseline is still OPEN at the
  **retained** OBSERVE. zq3-r27 had no such recall, but in-case recalls took
  5 to 9 s, so it can happen. The brief asked only for a baseline check, and
  any refusal stops the matrix, so the sheet adds no wait here. A reviewer
  should decide whether to add one before the correlator runs.
- **Q3 T10 after T9.** `correlate.py` allows RESTART only with
  view-controller `Leases` and `Reservations` 0, no recall and a matching
  ledger. T9 blocks m0 on purpose, and zq3-r26's blocked m0 session held
  1 lease and 4 tickets at its failure OBSERVE. Whether hh4 ABANDON and dh4
  clear them has never been seen. If not, T10 and T11 are unrun, as the
  sheet says.
- **Q4 other first runs:** T1's release, the T2-T4 cases (T3's peer-rename
  guard and T4's link(2) and READDIR included), T6, T7, and T8 to T11 after
  a passed matrix have never run. The dry run uses stubs for the guest,
  host and daemon, so it shows that the commands fit together, not how real
  services behave. In-case recall counts above zq3-r27's have not been
  tried.
- **Q5 the daemon `6d8719af…` and kernel `1817bbb3…` have never run on f3
  or Rocky.** Phase 4 step 1a must pass first. No harness runs the guest's
  `hfs_iterate` on a host-built page or models 3q4/5q4's recall.
- **Q6 the guard budget.** The worst cases (5025 s) do not fit the 3600 s
  guard, so a slow run stops early. `basewait` uses existing slack.
- **Q7 T5 is deferred**, so the run cannot complete zq3 acceptance.
- **Q8 iormesh VMs.** All were Stopped at the facts. The sheet never starts
  or stops one; if one runs, stop and coordinate.
- **Q9 drift:** any Rocky restart changes the UEFI vars, the PID and the
  boot ID, and means a refill. A workstation ssh update is caught by Phase
  0.
- **Q10 the zq3-r27 sheet** records no fill review result.
