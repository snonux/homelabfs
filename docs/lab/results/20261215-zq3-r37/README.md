# zq3-r37: READY and `usable` in live mode, then T1 `credentials` failed with a guest `EAGAIN` after 49 s (R37-1), so the matrix stopped; Rocky was restored (2026-12-15)

Run sheet: [filled plan](../20261215-zq3-r37-filled-plan/run-sheet.md)
(pin commit `fe4079d5`, candidate `9d4d5af8…` reused: daemon `dd18f811…`,
guest kernel `feefd6ba…`, exporter `4be8a0b9…`; t25's T7-early order;
Fable 5.2 review at effort medium: GO after B1, text fix `31d9440b`, delta
PASS, GO-READY
([review](../20261215-zq3-r37-filled-plan/REVIEW-zq3-r37-fill.md)); merged
on `main` `20013916`). Live family mode (`LiveFamilies` 92). Earlier run:
[zq3-r36](../20261215-zq3-r36/README.md).

Times are UTC. **Only this README is published.** Everything else stays
private on the workstation (see [Private evidence](#private-evidence)).

**zq3 is not complete.** T5 `mapped-pressure` is still deferred (re-plan
pending), and T7 has still never run. No correlator record is
acceptance.

## High-water mark and stop classification

- **The zq3 high-water mark did not move: it stays T1-T4, T6 and T8-T11**
  from [r36](../20261215-zq3-r36/README.md), with the w25 caveat on T11
  (T11's three EACCES refusals may have been the blocked guest's own
  local refusals, so whether its probe reached the host is unproven
  until w25 re-checks r36's evidence).
  **Correction (2026-12-15, w25):** r36's T11 was vacuous, so the mark is
  now T1-T4, T6, T8-T10 (see the [r36 correction](../20261215-zq3-r36/README.md)).
- **This run:** Phases 0-9 passed. Rocky stopped cleanly, READY came
  about 32 s after the launch in live mode, both signatures came from the
  watcher, `usable` passed (L = 2) and Phase 9 passed. Then **T1
  `credentials` failed**: the case ended `dispatching-uncertain` after
  49.1 s. Inside the guest, `create-exclusive` of `group-tail` failed
  with `EAGAIN` (errno 11). Per the sheet the matrix stopped there. T2,
  T3, T4, T7, T6, T9, T10, T11 and T8 are unrun, and T5 is deferred.
- **Stop classification: probably a product defect (R37-1), not a
  harness or procedure defect.** Every harness step worked as written:
  the dispatch ended normally (exit 1, no ssh error, no controller
  kill) and there was no fence, no guest block line and no deadline. The
  failing call is a syscall of the case workload itself. That it is a
  product defect is an inference. Its likely place in the stack is in
  R37-1 below.

## Authority and GO conditions

- **Paul's standing approval (2026-12-13):** no per-run GO. These answers
  stand; how each was met:
  - (a) the helper-refusal rule. It was not needed: no helper refused
    inside the window;
  - (b) a short Phase 5 re-estimate does not stop the run; Phase 6 is the
    hard gate. It was not needed: after the one drain the re-estimate was
    +483,709,584 B, `short_of_bar` False (path `p0b-skipped`). Phase 6
    passed by +409,677,792 B;
  - (c) live family mode, `LiveFamilies` 92. The proposal and the signed
    enrollment both printed `true` with `rc=0`;
  - (d) candidate `9d4d5af8…` (daemon `dd18f811…`, kernel `feefd6ba…`,
    exporter `4be8a0b9…`), tools pinned at `fe4079d5`. origin/main was
    `20013916`. Phase 0 passed the 14 sha256 pins, the fill-helper pins
    (24 helpers, 4 pins, 0 findings) and the p10 dry run (43 lines,
    findings `[]`). `hpin` and `okpin` passed before every pinned step.
    Step 1a qualified daemon `dd18f811…`;
  - (e) the fill review: Fable 5.2 at effort medium, GO after B1, text fix
    `31d9440b`, delta PASS, GO-READY. Only that reviewed fill ran.
- **The orchestrator's run-day comparison:** at 11:16:00Z, rc 0, 0 CHECK
  lines and six verdicts OK.
- **Run-day items D1-D7:**
  - D1 (T7's tool timeout 420-600 s), D2 (T7 expected to fail at w0's
    start) and D4/D5 (T7's cleanup and timeout notes) did not apply. T7
    never started: the matrix stopped at T1, before `gbudget T7early`.
  - D3 (read the pod stderr read-only after Phase 12): at 11:45:05Z, on
    stock Rocky, `/var/tmp/hfs-zq3-zq3-r37/pod/evidence/` did not exist.
    `pod/` holds only `rootfs` and `rootfs-manifest.json`. There was no
    `w0`/`w1` stderr and no `verdict.json`.
  - D6 (T11 with its errnos and the w25 caveat): T11 is unrun in r37. The
    mark keeps r36's T11 with the w25 caveat (above).
  - D7 (r36 review R1-R8, R36-2 known at T9):
    - R1: `PM` was `4591e6a2…`, 83 entries, as measured in r36. The build
      had 83 entries.
    - R2/R3: both unloads ran with `p1ok` GO each time and rc 0. The
      final kldstat listed neither module, so block 2 was not needed.
    - R4: `pass p9-virt-use-nfs` printed at 11:39:21Z, before T1.
    - R5: the `rh-selinux` verdict was `unavailable`.
    - R6: not seen; T7 did not run.
    - R7: no post-release OBSERVE ran (no release). Every `gbudget`
      verdict was read. There was no second Phase 1 in this attempt.
    - R8: the comparison above.
    - R36-2: T9 was not reached.
- **N1 nightly gate:** GO at 11:25Z (Phase 1), 11:35Z (Phase 5 step 0),
  11:36:18Z (Checklist A) and 11:36:34Z (Checklist B). It was the last GO
  before `stop-rocky` at 11:36:46Z, well before the 21:25:00Z limit. dnf
  #80 was the newest transaction, the stamp read 2026-12-15, and
  `dnf_unchanged` was true.
- **Time limits:** the last new step (T1) started at 11:40:38Z, against
  the 22:15Z limit. The guest powered off at 11:43:48Z, against 22:35Z
  and 22:45Z.
- **Laptop:** the `homelabfs-zq3-r37` inhibitor was listed before Phase
  4 (11:33:30Z), before `select` (11:36:26Z) and before `stop-rocky`
  (11:36:44Z).
- **iormesh:** no session was reachable (recorded). The read-only Rocky
  check was clean at Phase 0 (11:18:22Z) and Phase 5 (11:36:12Z): 142
  and 143 processes, 12 eBPF programs, all systemd's. iom1-3 were Stopped
  throughout and never touched.
- **Operator key:** used only by `sign_watch.py` (two signatures in Phase
  8). It was never read, printed, copied, moved or committed. **It was
  removed at 11:44:58Z** (Phase 12 block 3, rm rc 0). `$D/operator` is
  empty.

## Timeline

| UTC | Event |
|---|---|
| 11:16:00 | the orchestrator's run-day comparison: rc 0, six verdicts OK |
| 11:17:36-11:18:22 | Phase 0 again: every check passed; iormesh clean |
| 11:18:33-11:18:54 | Phase 0b: swap used 0, skip (`p0b-pre`, `p0b-skip`, `p0b-post`) |
| 11:18:58-11:25:05 | New Phase 1 (`p1begin` first): launch facts, f3 facts, the 025 dispatch rehearsal (11:19:14-11:24:36), `memgate p1` mem-ok (11:24:45), Rocky facts, N1 GO, pod runtime unchanged |
| 11:25:08-11:25:20 | Phase 1a: fusefs (31) and fdescfs (30) unloaded normally, `p1a-unloaded` |
| 11:25:37-11:25:59 | Phase 2: f3 staging, hashes and modes |
| 11:26:02-11:33:29 | Phase 3: Rocky staging, test kernel entry, observer stage, PM `4591e6a2…`/83, pod build, rehearsal lock (rc 10), pod preflight pass, SELinux `unavailable`, hold 320 s, snapshot |
| 11:33:35-11:35:16 | Phase 4: host pins, window plan `d0874353…`, unsupported-before PASS, process observer PASS for `dd18f811`, window set up, fusefs loaded, observer key enrolled, phase-probe rehearsal pass |
| 11:35:36-11:36:37 | Phase 5: gate, rechecks, estimate, one drain, re-estimate, Checklist A, `select`, Checklist B |
| **11:36:46-11:36:50** | **`stop-rocky`** (clean ACPI shutdown) |
| 11:36:58-11:37:14 | Phase 6 bar pass; Phase 7 host setup, fresh volume `d0025573…`, K04 baseline |
| 11:37:22 | Phase 8 launch (guard end 12:37:22); READY seen 11:37:58; `usable` ok, summary 11:38:39 |
| 11:38:50-11:38:58 | `LiveFamilies` checks, batch fill and check, READY admission, `seqinit`, requests |
| 11:39:03-11:39:55 | Phase 9 pass, tick rate before T1 |
| 11:40:32-11:41:27 | T1 `credentials`: baseline ready, probe → `dispatching-uncertain` (49.1 s) |
| 11:41:38-11:41:56 | case-failure block 2 and 2b |
| 11:42:14-11:44:13 | Phase 11 (guard-SIGTERM branch), window restored |
| 11:44:17-11:44:39 | `start-rocky`, pinned SSH up |
| 11:44:41-11:44:56 | Rocky checks, U2, f3 final state, iom state |
| 11:44:58 | operator key copy removed |
| 11:45:05 | D3 read (no pod evidence: T7 never ran) |

## Results by phase

- **Phase 0:** every check passed:
  - argv verify `443e56df`, `check-argv`, bootstrap plan `34c37ded`,
    run_id zq3-r37;
  - the synthetic batch plan: four cases, mapped-pressure deferred,
    `fd_attr` true;
  - f3 ssh `d4c70b09…` pin, the 14 pins, csh lint rc 0, fill-helper-pins
    (24 helpers, 4 pins, 0 findings), requests, `LiveFamilies`;
  - p10 dry run: rc 0, 43 lines, findings `[]`, no `__pycache__`.
- **Phase 1:**
  - f3: boottime `1796721150` (2026-12-08). Rocky was bhyve PID 32615,
    started `Tue Dec 15 09:07:44 2026`, and every other VM was Stopped.
    Swap used 0. `vm-public` 10.20.0.133. fdescfs id 30 and fusefs id 31
    loaded, with no fuse or fdesc mount.
  - Rocky: boot `2b65781e…` on stock `5.14.0-741.35.1.el9_9`, also the
    grub default and `saved_entry`; `next_entry` empty. Enforcing;
    `authorized_keys` `48ca9084…`; python3.9 `f52d9acc…`; no `hfs-xz3`
    file in `/boot`; the pod runtime unchanged (podman 5.8.5-5, crun
    1.29.1-1).
  - The 025 dispatch rehearsal passed: the dispatch was refused ("guest
    boot changed", as designed), and the hold ran 320 s.
- **Phase 3:**
  - test kernel entry `b26c0ac534534d7fb81b3e0698558bc3-6.1.190-hfs-xz3`;
    `check --expect stock` ok;
  - observer `2e1449dd`, probe `a9854c20`;
  - pod manifest `4591e6a2…`, 83 entries, built;
  - rehearsal lock probe: `rc=10`, the exact refusal, all ten checks not
    run;
  - pod preflight: `preflight_pass` true, podman rc 0, no AVC, container
    removed;
  - hold-check and snapshot-check passed.
- **Phase 4:**
  - the 14 system hashes equal the 10:34Z facts, and the python3.12
    library closure matches;
  - window plan `d0874353…`, which expires 12:28:54Z; descriptor
    `fdescfs`, supported;
  - fdescfs id 31 (loaded by `setup`), fusefs id 32;
  - observer enrolled: `authorized_keys` `48ca9084…` → `be7be05d…`;
  - phase-probe rehearsal pass.
- **Phase 8:** every bootstrap step was ok. Both `sign-enroll` and
  `sign-bind` were `"watcher": "signed"`.
  - READY was seen at 11:37:58Z, about 32 s after the launch. `usable`
    was ok, with `observe_sequence_last` 2.
  - Batch plan `45bfe7b4…`; boot `833e9f33…`; nonce `48767ee9…`; manifest
    `dcfc2faf…`; mounts 391 (m0) and 408 (m1); runtime `02563d5a…`; cut
    `f6c20123…`, epoch 1.
- **Phase 9:**
  - OBSERVE seq 3 passed. Both domains were REOPENED, and claims per
    provider were Allocated 6, Retired 4, Open 0. `transport_high` was
    1174.
  - Probe retries 0, `fenced` false, `refresh_error` null.
  - Exactly two 9p mounts, each with
    `rw,cache=mmap,hfs_fdattr,msize=65536,trans=virtio,version=9P2000.L.hfs1.4`.
  - Enforcing, enforce 1, `6.1.190-hfs-xz3`, both LSM and SELinux lines,
    `no-hfs-block`; m0 label `nfs_t`; `virt_use_nfs` on.
- **Phase 11:** the guard-SIGTERM branch, then steps 0-10 in order:
  - The guard (PID 49344) took one SIGTERM at 11:42:20Z and was gone by
    11:42:31Z. Receipt: runtime exit 0, not running at guard exit, breach
    only `guard-interrupted` SIGTERM.
  - Both evidence archives were complete on the first try. `p11-fence`:
    `fenced` false. GUEST_PROBE classes: none.
  - Guest unmounts: m0 rc 0 in 1 s, m1 rc 0 in 1 s. The block lines in
    the guest log (both sessions, `(-112), exporter ERROR 5` at
    VIEW_WAIT, guest uptime 291.8 s) came after the guard SIGTERM, when
    the host was gone. That is the expected oc4/R13-1 form, not a T1
    line. No new line followed the unmounts.
  - Observer removed (`restored_pre_run` true). `next_entry` empty. No
    AVC denials (`<no matches>`). Poweroff to child-gone in 2 tries.
  - Host cleanup with child PID 49355: tap and vmm destroyed, UEFI vars
    original unchanged.
  - The native FUSE mount was listed, unmounted rc 0, and the recheck
    showed `no-native-mount`.
  - Observer key pair removed on f3. Window restore: `mount_restored`
    true, fusefs kept by the plan.
- **Phase 12:**
  - Stock boot, run 1 only, no `/.autorelabel`: no relabel.
  - `check --expect stock` ok.
  - U2 removed the test kernel, its modules and
    `/etc/homelabfs/installed-admission-v1.json`.

## Cases

| Case | Dispatch | Release | Result |
|---|---|---|---|
| T1 `credentials` | probe 49.1 s | - | **fail**: `dispatching-uncertain`, guest `EAGAIN` on `create-exclusive` `group-tail` (R37-1) |
| T2 `sync` | - | - | unrun (the matrix stopped at T1) |
| T3 `metadata` | - | - | unrun (the matrix stopped at T1) |
| T4 `namespace` | - | - | unrun (the matrix stopped at T1) |
| T5 `mapped-pressure` | - | - | **unrun (deferred, re-plan pending)** |
| T7 pod | - | - | unrun (the matrix stopped at T1; `gbudget T7early` never ran) |
| T6 locks on m0 | - | - | unrun (the matrix stopped at T1; the T6-after-T7 check was not reached) |
| T6b across m0/m1 | - | - | unsupported, not run (plan) |
| T9 lost reply | - | - | unrun |
| T10 restart | - | - | unrun |
| T11 K04 host side | - | - | unrun |
| T8 K04 guest side | - | - | unrun (Phase 11 unmounted m1) |

T1 details:

- `basewait` was baseline-ready on the first OBSERVE (seq 4, no recall
  in flight).
- Admission took 9,144 ms. The largest gap was `stat-root[1]` →
  `root-admitted[1]`, 2,783 ms. `deadline_hit` and `etimedout` were
  false.
- The failure came 44.9 s after the start of the case and the terminal
  record 48.5 s after it. Failure: `BlockingIOError`, errno 11,
  `[Errno 11] Resource temporarily unavailable: 'group-tail'`.
- `transport.json` (y15): outcome `exited`, returncode 1,
  `ssh_error_exit` false, `killed_by_controller` false, 49.094 s
  dispatch to end, 0.044 s silent before the end. `last_failed_reply`
  was `create-exclusive`, step sequence 8, errno 11. `last_failure`
  `wall_ns` was 1797334883844466681 (guest clock 11:41:23.844Z).
- The failure OBSERVE (seq 5): no fence, `refresh_error` null, probe
  retries 0. m0 had Open 0, Pending `[]`, Allocated 53, Retired 51 and
  `Holds` null. m1 had Open 0, Allocated 13, Retired 10.
- `runtime.stderr` was empty, and the guest logged no block line
  (11:41:46Z: `no-hfs-block`).
- **984 timing:** ssh-noop median 0.215 s. Over 3 OBSERVEs the net
  median was 0.52 s and the max 0.57 s, below the 2.4 s bound.
- **Tick rate:** 0.9998 before T1, 1.0000 in Phase 11, and 1.0000 for
  the join over 239.5 s; every verdict was ok, and every CPU ran the
  one-shot hrtimer. The guest and workstation deltas agree within
  0.38 s (ssh start delay), so the guest clock does not drift.

## Findings

### R37-1: T1 `credentials` failed with a guest `EAGAIN` on `create-exclusive` `group-tail`, about 0.1 s after an m0 recall completed

Facts:

- T1's probe ended `dispatching-uncertain` after 49.1 s. The case's
  `create-exclusive` of `group-tail` failed with errno 11 (`EAGAIN`).
  The guest workload stopped at that first errno, as designed.
- No guest kernel line was logged for it. The block grep was clean at
  11:41:46Z, and the full Phase 11 `dmesg` has no `9p-hfs` line before
  the guard's SIGTERM.
- The host showed nothing for it either:
  - no transport fence;
  - an empty `runtime.stderr`;
  - m0's `Holds` null in the failure OBSERVE, so no `Reserve`
    `WouldBlock` hold was counted (225);
  - Open 0 and nothing pending on either provider.
- The owner snapshot taken after the failure was searched (read-only).
  No claim names `group-tail` (plain or base64) in either provider
  ledger, the transport database or the view control database. The
  case's earlier claims are still there: claims naming the case
  directory `zq3-zq3-r37-credentials` and `group`, all with code OK.
- recalls.py lists three recalls, all `RELEASE/VIEW_RELEASE`, scope
  DOMAIN, COMPLETED and unfenced, with `max_blocked_us` 0. The third
  started at 11:41:15.160Z on m0's domain (`a25163de…`) and lasted
  8.59 s, so it ended at about 11:41:23.750Z. The failure's
  `wall_ns` is 11:41:23.844Z by the guest clock. No clock sample was
  taken for T1 (no release ran); r36 measured the guest−f3 offset at
  +50 to +223 ms.
- The OBSERVE history shows 10 advances and 1 self-admission. There
  was no CALL_CONFLICT and no EXPECTED_TARGET recall.

Reading (inference):

- The `create-exclusive` seems never to have reached the host as a
  claim. If so, the `EAGAIN` came from the guest kernel itself. That
  is the same class as R34-1's candidates 1 and 2: a silent kernel-local
  `-EAGAIN` exit, which PM-1's kernel line was meant to name. That line
  is not in this kernel. Caveat: if the ledgers prune retired claims,
  an absent claim does not prove that none was sent. The case's other
  claims were kept, so pruning looks unlikely.
- The failure falls within about 0.1 s of the end of an m0 RELEASE
  recall, within the offset uncertainty. That points at an
  attribute or view-reinstall path right after a recall (for example
  an `EAGAIN` returned while the view is reinstalled after REOPEN)
  rather than at load or memory pressure. This is a hypothesis to check
  in the guest code. It is not shown by the evidence.
- r36 passed the same T1 with the same candidate (probe 203.5 s), so the
  defect depends on timing, not on the case logic.
- **Classification:** most likely a product defect in the guest 9p-hfs
  path, not a harness or procedure defect. It is the second guest
  `EAGAIN` after R34-1 (r34, at a release's `stat`). Here it hit a case
  syscall.

Correction (2026-12-16, task r35; the text above is kept as written):

- **Timing premise.** `last_failure.wall_ns` (11:41:23.844Z) is stamped by
  the probe's `failure` event, after its fd cleanup, not at the errno.
  An observer session reported, from `ctrl-run/credentials/stdout.log`
  (not opened by r35, not verified here), that the `create-exclusive`
  reply with errno 11 came 8.394 s earlier, at about 11:41:15.450Z guest
  clock. With r36's +50 to +223 ms offset, that is about 0.07 to 0.24 s
  after recall `7503bb72` **started** (11:41:15.160Z; its STOPPED ACK
  came at +2.80 s), not 0.1 s after it ended. No token-free file holds
  the reply time.
- **"Pruning looks unlikely" is wrong.** The failure OBSERVE shows m0's
  ledger at Allocated 53, Retired 51, Entries 2 (8 and 6 at the
  baseline): retired claims are recycled. "No claim names `group-tail`"
  therefore proves little by itself.
- Updated reading: very likely, not proven, the view stamp during a
  recall (z25's rank 2, fixed by z25). See
  [R34-1-release-eagain.md](../../R34-1-release-eagain.md#observer-analysis-2026-12-16-task-r35).

### Not findings (recorded)

- **The `(-112), exporter ERROR 5` block lines on both sessions**: they
  appeared after the guard SIGTERM, with the host gone: the expected
  oc4/R13-1 form. Both unmounts took 1 s.
- **`full_original_system_state_restored` false in the restore
  summary:** the plan-declared fusefs.ko stays loaded (expected).
- **The etimedout scan printed only its usage line:** no release,
  lifecycle, T6, T7 or T8 file existed to scan.

## Memory margins

- **Phase 0b:** free 2,416,209 pages, swap used 0.
- **Phase 1 `memgate p1`, 11:24:45Z:** free 2,416,133 pages, free margin
  2,153,989 pages; sum margin 2,612,257 pages (inactive 299,821,
  reclaimable ARC 813,807).
- **Phase 4 `memgate p4`, 11:34:16Z:** free 2,337,358 pages, free margin
  2,075,214 pages; sum 2,637,626 pages, sum margin 2,531,296 pages;
  reclaimable ARC 811,174 pages.
- **Phase 5 estimate, before the drain:**
  - active-based 15,016,939,368 B against the bar 14,763,950,080, so
    **+252,989,288 B**;
  - `drain_recommended` true;
  - Rocky RSS 859,736 KiB.
- **Drain (once):**
  - free rose from 2,335,336 to 2,391,978 pages (+56,642, about 0.23 GB);
  - wired fell by 55,320 pages;
  - UMA free bytes fell from 331,810,822 to 105,290,438.
- **Phase 5 re-estimate:** active-based 15,247,659,664 B, so
  **+483,709,584 B**. `short_of_bar` False.
- **Phase 6, Rocky stopped:**
  - reclaimable 15,173,627,872 B against the bar, so **+409,677,792 B**;
  - free 2,815,875 pages, inactive 76,840, ARC 3,852,562,144 B;
  - pass.
- **Run peaks (guard receipt):** exporter RSS 233,492,480 B, runtime RSS
  39,866,368 B, disk 26,336,768 B.

## Rocky downtime

- **ACPI shutdown sent at 11:36:46Z.** Rocky was Stopped by 11:36:50Z.
- **bhyve started again at 11:44:20Z: 7 min 30 s down.**
- **Pinned SSH was up at 11:44:39Z: 7 min 53 s from the stop
  command.**
- One clean stop and one start. Rocky was never force-killed and had no
  extra reboot.

## Final state (11:45Z)

- **Rocky:** running as bhyve PID 52670, started `Tue Dec 15 11:44:20 2026`.
  - Boot `d511a499-d68c-42fd-b363-693123583785`.
  - The running kernel, grub default and `saved_entry` are all stock
    `5.14.0-741.35.1.el9_9`; `next_entry` is empty.
  - Enforcing; `authorized_keys` `48ca9084…`, the pre-run file with both
    keys.
  - The test kernel is removed (U2).
  - 11,169 MiB free of 11,697, swap used 0.
- **f3:**
  - rocky `Running (52670)`; iom1-3, freebsd and hfs-test0-2 Stopped;
  - `/dev/vmm` holds rocky only, and `tap100` is gone;
  - no fdescfs or fusefs mount;
  - **fdescfs.ko (id 31) and fusefs.ko (id 32) are loaded**, as after a
    normal run;
  - zroot ONLINE.
- **Operator key copy:** removed at 11:44:58Z (Phase 12 block 3, rm rc 0).
  `$D/operator` is empty. Its content was never read.
- **Left in place as evidence** (disposable, run-owned):
  - f3: `/var/tmp/hfs-validation-xz3/zq3-r37` (no observer key),
    `/var/tmp/hfs-20261215-zq3r37-fdq` and
    `/var/tmp/hfs-fdescfs-windows/zq3-r37`;
  - Rocky: `/root/hfs-zq3-zq3-r37-*` and `/var/tmp/hfs-zq3-zq3-r37`. T1's
    payload directory is in the volume, which was never released.

## Deviations (operator)

- **Background runs:** the shell tool moves a foreground call to the
  background after 180 s. So the long lines ran in the background into
  a file:
  - the dispatch rehearsal and the 320 s hold;
  - `stop-rocky`;
  - the Phase 8 driver;
  - T1's `probe`;
  - `rockywait`.

  Their results were read with bounded foreground loops of at most
  170 s on the wrapper's end line. No notification was used as a signal.
  READY was found by polling `p8-bootstrap.jsonl`. No line ran twice.
- **Shorter bounds:** the ready-wait and summary-wait lines used
  `timeout 170` instead of 540 and 300, so each fits one tool call. Both
  returned rc 0 well inside the bound, at 11:37:54Z and 11:38:43Z. The
  step-6 child wait used at most 15 tries instead of 90 and ended on try
  2. The guard-gone wait was one bounded loop of 10 s polls and ended on
  its second poll.
- **Persisted variables:** some sheet lines set a variable that the next
  line needs, and each line runs in its own bash. For these the operator
  appended `printf '%s=%q\n' … >> $D/vars.env`, as the sheet does for
  `U`, `L`, `B`, `N` and `RT`: `PM`, `F3_NOW`, `WP`, `W`, `EA`, `P`, `C`,
  `CTL`/`CR`/`OUT`, `XP` and `CASE`. The values were unchanged.
- **Several read-only lines in one tool call:** Phase 0's
  `check-retained9p` check and `sha256sum` of ssh ran in one call, in
  sequence. Later, the five Checklist B `jf` lines, the block 2b lines
  and the Phase 11 step 1 `evtar`/`evcheck` lines each ran as their own
  wrapper call inside one tool call, in order, each result read before
  the next decision.
- **Additions, both read-only:**
  - Phase 12's `check --expect stock` line also wrote its output to
    `p12-check.txt` with `tee`.
  - D3 ran a read-only `ls` of `$G/pod` on Rocky.
- **Analysis copies:** for R37-1, the ledger databases were extracted
  from `credentials-owner-after.tar` into the operator's private scratch
  directory on the workstation and searched with `strings`. Nothing was
  read from `ctrl-run/*/stdout.log` (release tokens) by hand; only the
  sheet's `p10-admission.py` read it.

## Gaps

- **T7 has never run**, so h25's argv in the window, w1's argv, the
  `/etc/mtab` label under enforcing SELinux (R6) and a25's cgroup-BPF
  question (D2) are all still unseen.
- **T5 is deferred.** zq3 acceptance is incomplete.
- **R37-1's cause is unproven.** The test kernel has no PM-1 line for a
  silent `-EAGAIN` exit and no kretprobe, so the evidence cannot name
  the kernel path. No T1 clock sample exists, so the 0.1 s alignment
  with the recall's end rests on the uncorrected guest clock.
- The run gave no new data on R34-1's release path: no release ran.

## Next steps (not started; each needs its own review)

1. Find R37-1's `-EAGAIN` source in the guest 9p-hfs create/lookup path
   right after a domain RELEASE recall completes (REOPEN and view
   reinstall), together with R34-1. PM-1's kernel line for every silent
   `-EAGAIN` exit would name the path in the next run (needs a guest
   kernel rebuild).
2. Rerun the matrix with the same candidate. T1-T4 must pass again
   before the resume rule (z15) can start after released cases; this
   run released none.
3. Run T7 (t25's T7-early order is unchanged) and re-plan T5.
4. The next fill's facts: Rocky PID 52670, boot `d511a499…`, started
   `Tue Dec 15 11:44:20 2026` UTC; fdescfs 31 and fusefs 32 loaded on f3;
   new UEFI vars from this start.

## Private evidence

Nothing below is published. All of it is on the workstation under
`/home/paul/tmp/claude/hfs-xz3-20261215-r37/zq3-r37-fill/`:

- `evidence/`:
  - `RUN-LOG.md`;
  - every pass, reading and OBSERVE (`observe-p9.json`, `obs-*.json`);
  - T1's failure files: `p10-admission-credentials.json`,
    `t-fail-*.json`/`.txt`, `credentials-owner-live.tar`,
    `credentials-owner-after.tar`, `recalls-t1.*`;
  - `f3-evidence.tar` and `f3-window-evidence.tar`;
  - `p11-*` and `p12-*`, the tick-rate files and `d3-pod-evidence-ls.txt`;
- `bootstrap-run/`, `ctrl-run/` (its `stdout.log` files hold release
  tokens), `vars.env`, and the `p0-`/`p5-iormesh-*.txt` checks.
