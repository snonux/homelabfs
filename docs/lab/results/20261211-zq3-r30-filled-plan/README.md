# zq3-r30 filled run inputs (2026-12-11)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r29 fill](../20261205-zq3-r29-filled-plan/README.md) ·
[zq3-r29 record](../20261206-zq3-r29/README.md) ·
[r30 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261211-r30/README.md)

These are the run inputs for `zq3-r30`, the thirtieth attempt of zq3:
Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on the
workstation from the pin commit `4d664f4` (on `main` `31e7803`). The tools
snapshot is the pin commit itself. **The candidate's baseline is
`31e7803`**; no unmerged branch is in it (branch rx4 is not part of this
run).

**The run took place on 2026-12-11 and was partial:
[zq3-r30 record](../20261211-zq3-r30/README.md).** T1 to T4 passed; T6 to
T11 and T8 did not run because of a defect in this fill (R30-1, see the
[last addendum](#addendum-after-the-run-2026-12-11)). The text below is
the fill as it was reviewed.

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was one set of read-only observations (the facts below). No
VM state changed, nothing was written on a host, and the operator key was
never touched. A separate reviewer checks this fill, and a separate
operator runs it.

**Purpose of the run:** rerun T2 `sync` with ou4's daemon fix (finding
R29-4), measure the guest tick rate (fv4), and run the rest of the matrix
as far as it gets.

| | |
|---|---|
| Cases that run, in order | T1, T2, T3, T4, T6, T7, T9, T10, T11, T8 |
| Deferred | T5 `mapped-pressure` (z64): it runs zero times. T6b stays recorded as unsupported |
| Family mode | legacy: no spec, template or line sets `LiveFamilies` (live retirement, tx4, is a later run) |
| Volume | new: the bundle was generated for this fill, and the sheet refuses an existing staging prefix (lv4, below) |

**Paul's GO.** Paul gave a GO for this run on 2026-12-11, before this fill
existed. Whether that GO stands for this reviewed fill, or is asked again,
is the orchestrator's and Paul's call. The sheet's Phase 0 says the same.
It also lists what the GO must cover, including Phase 0b's swap cycle,
which this time is expected to run (f3 has swap in use).

## Candidate

Package `/home/paul/tmp/claude/hfs-xz3-20261211-r30/package`, built on
2026-12-11 from `main` `31e780378c347a9d33e0f2abdc4f292dcf5b180a`, which
is also its repository baseline (no `inputs/repository-changes.patch`).

| Part | SHA256 | Since the r29 candidate `f4669d5f…` |
|---|---|---|
| Manifest | `3b349df5572852fab13f0962b97d1be8ab3c5dada31bd864c11f745487d1a3e6` | new |
| Guest kernel `linux/bzImage` (`6.1.190-hfs-xz3`) | `92901308d09be29d8f5501e171a70307c8f552295fa4ba16f2e79bccd1ed1b25` | rebuilt: patches 0003, 0004, 0005 (dt4, bu4, bt4, ct4, sv4) |
| `linux/vmlinux` (GNU build ID `d121fed2c854e512b8f335c100b6906acac33cd5`) | `e7cb95ed77b93fc3bd7ba74448a67f07ed311e616f3091d24576316bbc4dfe31` | r29 build ID `162a8334…` |
| `linux/System.map` | `c7b3ce621521abd63f388b21392d4e3e31be90994503f0618ab6468b48066f04` | changed |
| `linux/Module.symvers` | `0d3da6151327c5bfec10a9d7bdeec6753296d27c7edbf5c472683468027b09ae` | the CRCs of twelve `hfs_*` exports changed; no export added or removed |
| `linux/config` | `692ed3fa048ec59704f554e3ddcea11b66e3f420e23489022b25387302fc1f6c` | the same; the five modules are the same too |
| CGO daemon `freebsd/hfs-controlled-runtime` | `26d1f3a7b1fd1206611b0eb96b17f4d45470e0652ede07db67a886c63a19c5f5` | rebuilt: ou4, rt4/8u4, mv4, sv4, uv4, tv4, px4 S2 (r29 `1ff46ea3…`) |
| Native exporter `freebsd/bhyve` | `4be8a0b9f4c61ed204f8ed7b306f5d6196ec19e4e3e6b2ecff5d3c9a5d51448e` | reused byte for byte (no owned lib9p input changed) |
| Window test `controlledruntime.test` | `e0516ce188b7dd02a97656b7b65011c502f2ef43b4d1166c76e5aeeeae0f3a6b` | rebuilt with the daemon |
| Window helper `fdescfs-namespace` | `a8deca4e86fb67784afc1a4c0067f6935fde932547aeb1b25086b476311ba3ce` | rebuilt; stripped it is still `7872b1b4…` |

- **Two kernel builds at the same O path were byte-identical**
  (`compare_kernel.py`), and the ABI negative controls refused.
- **Two forced daemon builds and the window build's cross-check gave the
  same daemon bytes.** The two window builds were byte-identical.
- **3u4:** the window recipe ended with exit 0. Its `toolchain.sha256` has
  five lines (`freebsd-cc`, `go`, `clang`, `ld.lld` and the sysroot's
  `capture.json` `c16fdc1c…`), and it verified the 3,109 captured sysroot
  files before and after the builds.
- `assemble.py` admitted the manifest, the independent `admit.py` passed,
  and `check_candidate.py` refused every mutation (26 controls, each refused for the expected reason).
- **Build finding (no effect on the bytes):** the first kernel build's
  `vmlinux` stage hit `kernel.py`'s 1190 s bound, because the laptop load
  was 20 to 25 from other sessions' tests. The scripted handling ran: the
  make process group was gone (settle waited 0 s), and one resume on the
  same O tree finished the stage. The repeat build needed no resume.
- The details are in the
  [candidate evidence](../../../../tools/integration/artifacts/evidence/xz3-20261211-r30/README.md).

## What changed since the zq3-r29 fill4 sheet

Each row names the finding or task it answers. The sheet's own section
"New for zq3-r30" has the operator's view of the same list.

| Change in the sheet | Answers |
|---|---|
| Candidate `3b349df5…`: new kernel and daemon, exporter reused. Phase 4 step 1a must qualify the new daemon `26d1f3a7…`; `p4-observer.py` pins it | R29-4 (ou4), and every fix merged since `3564a52` |
| **T2 is the purpose.** The T2 section says what to record if it fails again (syscall and errno, the `9p-hfs:` lines, the newest recall's trigger, scope, phase and ACK count, an open DRAIN_WRITE claim) | R29-4, ou4 |
| **Step 8 gate at every window restore.** Step 8 is four lines (check, unmount if listed, recheck into `p11-native-recheck.txt`, `pgrant p11-unmounted … no-native-mount`), and every restore is `pneed p11-unmounted && f3 "… $W restore"`. The eight places of [Run-sheet passes](../../Run-sheet-passes.md#phase-11-step-8-gate-pu4-r29-5) are six blocks here: Phase-4 block 7, Phase-5 block 1a, Phase 5 block 8 step 5a (the mismatch path uses the same lines), Phase-6 block 2 (the swap rule and the bar failure share it), Phase-7 block 2 and Phase 11 block 3 | R29-5, pu4 |
| **f3 strings are csh-safe.** `f3-csh-lint.py` exits 0 on the sheet and on `session.sh`; Phase 0 runs it again | R29-2, cu4 |
| **Window recipe record.** `toolchain.sha256` has the five lines the recipe now verifies; the build record says so | 3u4 |
| **Guest tick rate.** Three verbatim lines: the end of Phase 9's block 1, the end of T4's block, and the join in Phase 11 step 1c (where the second guest line also runs if the matrix stopped before T4's release). The tool `guest-tick-rate.sh` (`eba8b9d8…`) is in the tools snapshot and pinned in Phase 0; Phase 8 checks that the three evidence names are absent. Budgets: Phase 9 215 s (was 180), T4 1101 s (was 1066), in `sh/guard-budget.py`; the worst-case sum is 6719 s. No verdict of these lines stops a step | fv4, ev4 |
| **`SourceBytes` is a lifetime budget.** The header and Phases 2 and 7 say how a fresh volume is guaranteed: a new bundle (new sessions, new volume ID, never zq3-r29's `d2539fd9-…`), the staging prefix must be absent (pass `p2-absent`, which the extraction needs), and Phase 7 initialises the volume (`status` exactly `initialised`, pass `p7-volume`). T5 runs zero times; a later sheet that runs it runs it once per volume | lv4 |
| **Observation points, no new gate and no new step:** what to read after the run for ou4, dt4, bt4, bu4, ct4, sv4 and mv4/uv4/tv4, each from a file the sheet already saves (`p11-guest-dmesg.txt`, `runtime.stderr`, the OBSERVEs, `recalls-*.txt`) | sv4, mv4, tv4, uv4, bt4, ct4, bu4, dt4 |
| **Family mode stays legacy.** Stated in the header; nothing sets `LiveFamilies` | px4 (tx4 is a later run) |
| **Phase 1a unloads nothing.** f3 rebooted on 2026-12-08, so `fdescfs.ko` and `fusefs.ko` are not loaded. The block records `kldstat` and the mounts and grants `p1a-unloaded` behind `p1ok`. A module loaded at Phase 1 is a stop for a reviewed update. **These lines are new and have not run** | fact (f3 reboot) |
| **Phase 0b is expected to cycle swap.** 851,316 KiB were in use at the facts. The cycle path (`sh/p0b-cycle.sh` through `doas -n sh -s`) has never run to its end | fact; R29-2's fix is first used here |
| **iormesh in Rocky.** A new read-only helper `sh/p0-iormesh.sh` (the 25th pinned helper) runs in Phase 0 and again as the first line of Phase 5 block 5. The orchestrator agrees the window with the iormesh session before the GO is used. The sheet never touches `/opt/iormesh-zw4` | coordinator's message of 2026-12-11 |
| **Rocky's stock kernel is `5.14.0-741.33.1.el9_9`** in the kernel plan, `session.sh` (`STOCK`), Phase 5, Phase 12 and U2's checks. Reported by the peer session iormesh-fb and confirmed by this fill's own observation | fact (dnf #78, Rocky restarted 2026-12-11) |
| N1 gate expects dnf **#78**; Rocky PID 70196 and lstart in `NG`, `p5-recheck.py`, `p5-estimate.py`; f3 boot time 1796721150; UEFI vars `33cdc3e8…` | facts |
| Rocky `authorized_keys` pin stays `48ca9084…` (two keys; the `paul@zen` key stays) | R29-3 |
| `p4-libs` compares against this fill's own reading of the five python3.12 libraries, which equals zq3-r29's run-day reading | R29-1 |
| The Phase 3 pod digest is not predicted (python3.9 changed again: `f52d9acc…`) | fact |
| Evidence directory is `$D/evidence` again (a new run ID, so no `evidence-fillN`) | R29-2's rule, kept |
| Execution notes from the zq3-r29 run, and the run-log template lines for the new steps | R29-1 to R29-5 |

**Not changed:** the pass functions (lq4), T6 and T8 lines (9r4), the
Phase 11 archive functions (br4) and `evpick` (1u4), the au4 memory rule,
the dnf stop, the guard, and every case's command lines other than the
ones above.

## Phase 1 facts (2026-12-11 10:30:53Z)

Read-only, with pinned host keys (`docs/lab/f3-known_hosts`),
`StrictHostKeyChecking=yes`, no global known_hosts, one bounded batch per
file. Nothing was written on f3 or Rocky. No peer session held f3 for a
window at that time. The [public facts](facts/) are zq3-r29's set plus
the Phase 4 system hashes and the iormesh reading; the Rocky Phase 1
batch and the stderr files stay private.

**f3:**
- **boot `1796721150` (2026-12-08 09:12:30 UTC): f3 rebooted after
  zq3-r29**; `rocky` Running (PID 70196); every other VM Stopped;
- **no `fdescfs.ko` or `fusefs.ko`** (`kldstat` ids 1 to 24), no fuse or
  fdesc mount: Phase 1a unloads nothing;
- **swap 851,316 of 2,097,152 KiB used (41 %)**: Phase 0b's cycle path;
- memory: free 1,914,943 pages, inactive 863,956, active 335,427, wired
  870,818; ARC 2,555,054,040 bytes (`c_min` 527,494,912). Free is above
  the 262,144-page floor; free + inactive + reclaimable ARC is 2,356,404
  pages above the 917,504 floor (1,861,395 above it without the ARC);
- the r30 staging, window and guard-root paths are absent; f3
  `/usr/bin/ssh` `6a9e5573…`, unchanged;
- **UEFI vars `33cdc3e8…`** (`43edae46…` at the zq3-r29 fill);
  `rocky.conf` `c101adf1…` unchanged;
- the five python3.12 library hashes equal zq3-r29's run-day reading
  (file hash `4a3141d6…`).

**Rocky:**
- **PID 70196, lstart `Fri Dec 11 06:31:31 2026` UTC**, boot ID
  `bf91e435-8413-4abe-81a7-1115c360df8d`. Rocky was restarted by someone
  else that morning (reported by iormesh-fb, confirmed here);
- **running kernel = grub default = `saved_entry` =
  `5.14.0-741.33.1.el9_9`**, `next_entry` empty, `boot_indeterminate=0`,
  `needs-restarting -r` rc 0;
- Enforcing; no `hfs-xz3` boot file or `/etc/homelabfs`;
  `authorized_keys` `48ca9084…` (657 bytes, two keys);
  **python3.9 `f52d9acc…`** (zq3-r29: `592ccc3a…`);
- stamp `2026-12-11`. dnf **#78** (2026-12-11 00:55 EET, 40 packages)
  installed kernel `741.33.1`, removed `741.28.1` and upgraded glibc,
  openssl, rpm and kernel-tools; #77 had 22 packages, #76 had 6. The pod
  runtime hashes and NEVRAs equal zq3-r29's, so the pod pins did not move;
- **iormesh:** `/opt/iormesh-zw4` exists; at the reading no iormesh
  process ran, there was no network namespace, and the 15 loaded eBPF
  programs were systemd's.

**Refreshed by the fill:** every fact above. **Left to the operator at
Phase 0 and Phase 1:** all of them again, as the sheet's run-day order
says (they can change any night, or with another restart), plus the
iormesh check.

## Run-day refresh

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat 4d664f4 <main>` over the tools: it
   must be empty, or show tests and docs only.
3. **Read-only facts, for comparison only,** against the 10:30:53Z ones.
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

What a difference means:
- **dnf #79 or later:** stop for a reviewed update, even if nothing pinned
  changed. Update `n1-gate.py`'s expected transaction and the sheet's N1
  lines, then its hpin in `session.sh`, then `session.sh`'s hash in the
  Phase 0 list and `pins.json`. hpin refuses a stale pin. **Rocky's dnf
  runs every night at 22:55 UTC, so a run on a later day than 2026-12-11
  meets this rule unless that night's run changed nothing.**
- **The running kernel differs from the grub default (the kernel split):**
  Paul must approve a reboot. Then come a new fill and its review.
- **A Rocky restart, an f3 reboot or changed UEFI vars:** a new fill and
  its review. Changed UEFI vars also need a new argv record.
- **A changed pod runtime or f3 `ssh`:** update the affected template or
  plan and its pins, then get it reviewed.
- **Changed tools or workstation `ssh`:** follow the sheet's plan-revision
  or refill rule, then get it reviewed.
- **A module loaded on f3:** stop for a reviewed update (this sheet has no
  unload line).
- **iormesh VMs on f3, or an iormesh run inside Rocky:** the run waits and
  the orchestrator coordinates. The sheet never touches them.

A second Phase 1 needs `p1begin` and a new label. Never reuse passes, `EA`,
window plans, boot entry IDs or readings from an earlier attempt.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the nightly
run. Phase 2 does not start before then either (23:30 UTC). **The sheet's
fixed UTC cutoffs assume winter time (EET, UTC+2).**

## Inputs

[pins.json](pins.json) holds the full hashes. The main ones:

| Input | SHA256 |
|---|---|
| Candidate manifest | `3b349df5572852fab13f0962b97d1be8ab3c5dada31bd864c11f745487d1a3e6` |
| `hfs-runtime-prep` / signer | `d9aa03ce…` / `0931ae71…` (go1.27.4 at `4d664f4`, `vcs.modified=false`; two builds of each were identical) |
| `controller.py` / `rocky_kernel.py` / `correlate.py` | `35b584bd…` / `15e63e68…` / `8e685ac8…` |
| `guest.py` (the batch `probe_sha256`) | `e436ae72…`, unchanged |
| `argv.py` (exporter pin) | `361999e4…`, unchanged |
| Spec | `4a23fba2…` (zq3-r29's, renamed; no `LiveFamilies`) |
| Bundle: runtime config / request template / volume-init | `b6a97561…` / `13f8159a…` / `584da07a…`; sessions hfs0 `3efaf3d2-…`, hfs1 `8747ae66-…`; volume `dfec4635-…` |
| Argv record | `6f8fecd5…`, args `cd7194dc…` (UEFI vars `33cdc3e8…`) |
| Kernel plan | `7ec69ab6…` (stock default `741.33.1`) |
| Bootstrap template / filled plan | `5fb5778f…` / `3baedf75…` |
| Batch template / synthetic check copy (not a pin) | `269e75b8…` / `e20648da…` |
| Guard argv | `425d2c25…` |
| Pod template | `dd876f7e…` (runtime pins equal zq3-r29's) |
| Lock-probe templates m0 / m1-T8 | `38829c48…` / `47615d48…` (`guest-lock-probe.py` `5c594ab9…`) |
| Window pins | `4f8eb62b…` |
| Tools snapshot `$S` | `git archive` of the pin commit (`repo_commit` in pins) |
| `sheet-pass.py` / `f3-csh-lint.py` / `guest-tick-rate.sh` | `506c67d0…` / `f3ef59e3…` / `eba8b9d8…` |
| `native-test-guard.py` | `ab646cf9…`, unchanged |
| Staging tarballs f3 / Rocky | `efa42465…` / `f5951908…` |
| `session.sh` / watcher | `7ec58af5…` / `7b7a0fdc…` |
| `p0-iormesh.sh` (new) / `p1-f3.sh` | `4e463d1d…` / `28f7113a…` |
| `p0b-swap.py` / `p0b-cycle.sh` | `c0f5e4dd…` / `4168c7ba…` |
| Rocky `authorized_keys` (R29-3) / its facts excerpt | `48ca9084…` / `d2692098…` |
| `n1-gate.py` / `p4-observer.py` / `p5-recheck.py` / `guard-budget.py` | `61d38916…` / `f0836b0a…` / `09b29b28…` / `6a7b816c…` |

The private keys, the runtime config and the tarballs are never committed.

## Signing and run-time fills

As in the [zq3-r29 fill](../20261205-zq3-r29-filled-plan/README.md#signing-and-run-time-fills),
with these values:
- the watcher `7b7a0fdc…` signs only the two exact commands in
  `pins.json` (`bootstrap.signer_enroll` and `signer_bind`), and only with
  the signer `0931ae71…`;
- the operator key path is
  `/home/paul/tmp/claude/hfs-xz3-20261211-r30/zq3-r30-fill/operator/operator-signing-key`.
  **The directory is empty.** The fill never opened a key. The operator
  copies the key only after the fill review and the run GO, and uses it
  only through `sign_watch.py`.

The run-time fills are zq3-r29's, with stock `741.33.1`, dnf #78, no
module ids to unload, the 06:31:31Z incarnation, and daemon `26d1f3a7…` in
F3a (**required**). F1 (`6a9e5573…`) and F24 (`hfs_fdattr`) are filled.
**`PM` is not predicted** (python3.9 changed again).

## Checks

All ran on the workstation, with no host contact, under memory-capped
scopes (Python 2G, Go 6G, kernel 4G). No scope was killed.

- **Tools at the pin commit:** `tools/lab/retained9p` 461 OK,
  `tools/lab/directlaunch` 26 OK, `tools/lab` 527 OK (3 skipped), and
  `go test -p 1 ./internal/runtimeprep/... ./cmd/hfs-runtime-prep/...` ok.
- **`tools/integration/artifacts`: 61 of 62.**
  `OwnedInputPinTests.test_every_pin_matches_its_file` fails, and it fails
  the same way on clean `main` `31e7803`. `lib9p/owned-inputs.json` still
  pins the pre-bv4 `linux9p/tests/controlled/build.py` and the pre-nx4
  `tests/restart_child.c`. Neither file is an exporter build input, and the
  11 packaged owned sources match their pins. This fill did not touch the
  pin file: it is a finding for the orchestrator (open risk R11).
- **Step 8 gate (pu4):** `scratch/step8-sheet30.py` ran the repository's
  `tools/lab/test_sheet_pass_step8.py` on this sheet's Phase 11 block 3:
  **16 OK**. All six restore lines in the sheet are gated, none is not.
- **csh lint (cu4):** `f3-csh-lint.py run-sheet.md session.sh` exits 0
  with no finding. The sheet's own Phase 0 block 1 ran as written
  (`scratch/p0-run.sh`): every line passed, including the lint, `hpin`,
  `okpin` and the eight-file `sha256sum` list.
- **Plans and negatives:** `argv.py verify` and `check-argv` pass on the
  record. The kernel plan passes; the r29 package (`f4669d5f`) refuses
  (rc 2). The bootstrap template refuses and the filled plan passes; the
  r29 manifest and kernel plan, a missing manifest and the r29
  (`1ff46ea3`) and six older daemons refuse. The batch template refuses as
  designed and the synthetic copy passes; `f4669d5f` (r29), `86bc0cb7`
  (r28) and older candidates refuse with "use the r30 rebuild". Guard argv
  equals `bootstrap.py`'s; the pod template passes and its seven malformed
  variants refuse.
- **Legacy mode:** `LiveFamilies` occurs zero times in the spec and in
  every bundle JSON file.
- **Fresh volume (lv4):** `make-pins.py` stops if the bundle's volume ID
  or a session ID equals zq3-r29's. They differ.
- **Window (synthetic fills):** zq3-r8's real facts with the r30 hashes
  fill; the r29 to r20 and xc4 artifact hashes and facts with both modules
  loaded refuse.
- **Staging:** `build-stage.sh` built both tarballs; all 35 extracted
  hashes matched their pins. Against zq3-r29, ten sources changed:
  - **f3:** the daemon, the two window artifacts, the argv record,
    volume-init and the runtime config;
  - **Rocky:** bzImage, System.map, the kernel plan and `rocky_kernel.py`.
- **N1 gate:** 24 fixed-time checks, all as expected. The real #78 facts
  give `dnf_unchanged` true; a #75 record (zq3-r29's expectation), a #77
  record and a synthetic #79 give false (`phase1` rc 3, `gate` STOP);
  zq3-r29's own gate reports false on the #78 facts.
- **Guard budget:** 31 cases on zq3-r29's real attempt-4 journal, all as
  expected: its real Phase 9 and T1 checks stay GO, Phase 9 is 215 s and
  T4 1101 s, and every step is GO at its latest start and STOP one second
  later.
- **Helpers on zq3-r29's real attempt-4 records:** the process observer
  (renamed, with `26d1f3a7…` substituted, passes; with its own
  `1ff46ea3…` or unrenamed it refuses), the fence on the Phase 11
  evidence and on T2's owner snapshot (`fenced: false`), recalls (4;
  advances 35), READY and batch fill (refuse the r29 run), admission
  (T1 7295 ms without failure; the failed T2 is reported with its
  ETIMEDOUT line), `p5-recheck` (zq3-r29's boot time and lstart refuse;
  this fill's pass), `p5-estimate` (byte for byte), the lock-probe
  templates and the `NG` line. The watcher signed only the two exact
  requests with a fake signer, and the real pin refused the fake one.
- **Phase 0b and Phase 1a** (`scratch/p0b-swap-tests.py`, 28 OK): ported
  to this sheet. Phase 1a's guarded line is now the `p1a-unloaded` grant.
  It is refused after a failed swapoff, swapon or post check, without
  Phase 0b, and with a forged or stale skip; it is granted after a
  complete cycle or a valid skip. The tests also check that Phase 1a holds
  no `kldunload` line, and that this fill's own reading (851,316 KiB used,
  7.3 GiB free) passes the pre-check.
- **`mem-floor.py`** 9 OK; **`evpick`** 11 OK.
- **zq3-r29's finding tests, ported to this sheet** (private, no network,
  2G scopes):
  - R29-1 (library pins) 8 OK: the expected file is this fill's reading,
    and it equals what zq3-r29's attempt 4 read in Phase 4;
  - R29-2 (tcsh and the lint, with the merged `f3-csh-lint.py`) 12 OK;
  - R29-3 (the two-key file through enrolment and both removals) 7 OK.
- **zq3-r28's text tests, ported again** (`text3-tests.py` 15 OK on the
  finished sheet and this README; `text4-tests.py` 12 OK). The port
  changed the run values, the fill day, the dnf rule (`#79 or later`) and
  three expectations that this sheet changes on purpose: step 8's four
  lines before the restore in Phase 5 block 8, the iormesh line in Phase 5
  block 5, and the new file `p11-native-recheck.txt`.
- **Guest harness suites on the r30 tree** (6G scopes, under the shared
  harness lock): `view`, `view-pressure`, `capture`, `requests`, `dirty`,
  `controlled`, `object-check` and `controlled-provider` all exit 0.
  `controlled_received --scenario both` had not run when the fill was
  committed (R7); it passed afterwards, see the addendum at the end.
- **Secret scan** of the public directory: no finding. `gitleaks` on the
  branch reports four `generic-api-key` hits, all SHA-256 digests of
  public files (see the addendum).

## Open risks

- **R1 Rocky's incarnation may change before the run.** The fill pins PID
  70196, boot `bf91e435-…`, dnf #78 and UEFI vars `33cdc3e8…`. The
  nightly dnf at 22:55 UTC makes a run on a later day need at least the
  reviewed N1 update. The iormesh task zw4 works inside Rocky, and Rocky
  was already restarted once outside the lab on 2026-12-11. Any restart
  needs a new fill.
- **R2 iormesh.** The window stops Rocky. Phase 0's check is read-only and
  only reports; the agreement with the iormesh session is the
  orchestrator's.
- **R3 Phase 0b's cycle path runs to its end for the first time.** It is
  class A. Free pages cover it at the facts (7.84 GB against 1.95 GB
  needed). If swapoff fails, the run stops and nothing is forced.
- **R4 f3's memory is unlike earlier runs** (rebooted three days ago, a
  small ARC). Phase 5's estimate and Phase 6's bar decide at run time. By
  the facts, `active_based` is only 0.02 GB above the bar
  (14,783,838,424 against 14,763,950,080 bytes), so Phase 5 or Phase 6 may
  stop the run before the launch. That is a clean stop with its own
  restore block.
- **R5 new sheet lines that have never run:** Phase 1a without an unload,
  the Phase 0 iormesh block, the five failure-path restore blocks (they
  run only if a phase fails), the three tick-rate lines and Phase 8's
  absence check for their files. The step 8 lines themselves pass the
  repository's sixteen tests on this sheet's block.
- **R6 the daemon `26d1f3a7…` and the kernel `d121fed2…` have never run.**
  Phase 4 step 1a qualifies the daemon. T3, T4, T6 after kt4/8r4, T7 and
  T8 to T11 have never run after a passed T2.
- **R7 `controlled_received --scenario both` has not run on this
  candidate.** The other eight guest suites passed. This one needs about
  75 minutes on a quiet laptop (the r29 fill's first try failed at load 17
  to 22), and the load stayed at 8 to 25 from other sessions' tests. A
  bounded wait for a quiet window was still open when this fill was
  committed. The reviewer or Paul decides whether the run waits for it.
- **R8 the Phase 3 pod digest is not predicted.** The operator explains it
  against zq3-r29's `p3-pod-manifest.json` before `build`.
- **R9 Paul's GO predates this fill** (above).
- **R10 the tick-rate lines cost guard time.** Phase 9's latest start
  moves to 51:25 and T4's to 36:39 into the guard hour. A matrix that is
  slower than zq3-r29's may now stop one case earlier.
- **R11 `main` is red in one artifacts test** (Checks, above). It does
  not touch the candidate's bytes, but it should be fixed on `main`.
- **R12 the laptop was loaded during the build.** The first kernel build
  timed out in one stage and was resumed (Candidate, above). The two
  builds are still byte-identical.
- **R13 `main` moved on during the fill** (`1f79af3`, task ox4). Against
  the candidate's `31e7803` it changes Go tests, the guest harness and
  docs only: no product code and nothing under `tools/lab`. So the
  candidate is still every merged product fix, and the sheet's Phase 0
  tool diff stays empty after the merge. The reviewer should confirm that
  on the merge result.

## Reviewer checklist

1. **Candidate:** the manifest and part hashes above equal `pins.json`
   and the [candidate evidence](../../../../tools/integration/artifacts/evidence/xz3-20261211-r30/README.md);
   the baseline is `31e7803`; `controller.py` and `rocky_kernel.py` admit
   only `3b349df5…` and refuse `f4669d5f…`.
2. **Pin commit `4d664f4`:** only pins, their tests and docs changed
   against `31e7803`; no Go source changed.
3. **Sheet, pu4:** every `$W restore` line starts with
   `pneed p11-unmounted && ` and has step 8's four lines before it in its
   block (six blocks for the eight places). Check that the Phase 5
   mismatch path and Phase 6's two paths point at a gated block.
4. **Sheet, cu4:** `python3 -I -B tools/lab/f3-csh-lint.py run-sheet.md`
   exits 0.
5. **Sheet, fv4:** the three lines equal
   [Run-sheet passes](../../Run-sheet-passes.md#guest-tick-rate-fv4)
   byte for byte; budgets 215 and 1101 in `sh/guard-budget.py`'s table in
   the sheet; no step depends on their result.
6. **Sheet, lv4:** the fresh-volume statement, `p2-absent`, `p7-volume`,
   and T5 not in the case order.
7. **Sheet, legacy mode:** `LiveFamilies` appears only in statements that
   it is not set.
8. **Sheet, T2:** the purpose text and the failure record list.
9. **Phase 1a:** the three lines read only; the grant is behind `p1ok`;
   the stop if a module is loaded.
10. **Phase 0 iormesh block:** read-only; it never touches
    `/opt/iormesh-zw4`; the Phase 5 line and the Phase 12 message.
11. **Facts:** Rocky PID, lstart, stock kernel, dnf #78, UEFI vars, f3
    boot time in `pins.json`, `session.sh` and the helpers agree with
    [facts/](facts/).
12. **`authorized_keys` pin is `48ca9084…`** everywhere (R29-3).
13. **No key material** in the commit; `operator/` was never opened.
14. **The GO:** decide with Paul whether the GO of 2026-12-11 stands
    (R9), and that it covers Phase 0b's cycle.

## Addendum after the fill review (2026-12-11)

Added by the orchestrator when the fill was merged; the sheet, pins and
facts are unchanged from fill commit `082eb1c`.

- **Fill review round 1: no blocker.** Verdict: GO after
  `controlled_received --scenario both` passes on the r30 tree and after the
  iormesh session has agreed the Rocky stop. Both are met.
- **R7 is closed.** `controlled_received --scenario both` ran once on the
  r30 tree from 12:27:05Z to 13:22:10Z and exited 0 (3305 s, load 3.18 at
  the start and 2.35 at the end, one foreign `go test` at the start).
- **iormesh.** At 12:25Z the iormesh session reported its queue ended and
  `/opt/iormesh-zw4` removed, with no objection to the stop. The operator
  judges the Phase 0 iormesh block by its content: `sh/p0-iormesh.sh`
  always exits 0 and matches only processes with "iormesh" in the command
  line. Anything found is reported to that session, not removed.
- **gitleaks.** The four hits are the digest of `observer_key.py` in
  `pins.json` (twice) and the two `libvmmapi*.a` digests in `reuse.json`;
  the same values are already published by earlier fills.
- **Paul's GO** (2026-12-11, typed): the run may start. He left the Phase 5
  re-estimate rule to the orchestrator ("if we use swap is fine as long as
  it is not OOMing"). For r30 only: a Phase 5 re-estimate that is short of
  the bar after the Phase 0b swap cycle does not stop the run; Phase 6
  remains the hard gate. The other four r29 conditions apply unchanged.
- **Reviewer's notes for the next fill:** the run-log template still names
  loaded `fusefs.ko`/`fdescfs.ko` (in r30 a loaded module is a stop); the
  session summary says twenty-four helpers where `hpin` lists 25;
  `owned-inputs.json` (task xx4) is refreshed after the run, not before.

## Addendum after the run (2026-12-11)

Added with the [run record](../20261211-zq3-r30/README.md); the sheet, pins
and facts are still those of fill commit `082eb1c`.

- **The run was partial.** T1 `credentials`, T2 `sync`, T3 `metadata` and
  T4 `namespace` passed, were correlated and released. T6, T7, T9, T10,
  T11 and T8 did not run. Rocky was down from 13:30:18Z to 13:51:50Z.
- **This fill had a defect (R30-1, task 0y4).** The pinned helper
  `sh/p10-requests.py` still carried zq3-r29's three template pins
  (`0dde5150…`, `7e145157…`, `636b7196…`), while this fill's templates
  are `38829c48…`, `47615d48…` and `dd876f7e…`, as the pins table above
  and `pins.json` say. The helper refused in Phase 8, inside the window.
  The check list above did not cover it: no fill-time test runs that
  helper, and `pins.json` records the helper's hash and the templates'
  hashes separately. The record has the full reading.
- **Do not reuse this fill.** A later run needs a new fill: Rocky's boot,
  PID and start time changed, f3 now has `fdescfs.ko` and `fusefs.ko`
  loaded (so "Phase 1a unloads nothing" no longer holds), and the helper
  must be fixed and tested first.
- **Lines that were new here and ran as written:** Phase 0b's swap cycle
  (809,056 KiB to 0), Phase 1a without unloads, the iormesh block, the
  three tick-rate lines and the step 8 gate.
