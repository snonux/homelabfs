# zq3-r36: the whole planned matrix ran except T7. T1-T4 passed and were released, T6 and T8 passed, T9 reached its expected classification, T10 FENCED, and T11 observed the K04 refusal. T7 went unrun on the guard budget and T5 stays deferred. Rocky was restored (2026-12-15)

Run sheet: [filled plan](../20261215-zq3-r36-filled-plan/run-sheet.md)
(pin commit `2eb1b46d`, candidate `9d4d5af8…` reused: daemon `dd18f811…`,
guest kernel `feefd6ba…`, exporter `4be8a0b9…`; full review GO after B1/B2
and a delta check PASS, GO-READY
([review](../20261215-zq3-r36-filled-plan/REVIEW-zq3-r36-fill.md)); merged
on `main` `55e8b926`). Live family mode (`LiveFamilies` 92). Earlier run:
[zq3-r35](../20261215-zq3-r35/README.md).

Times are UTC. **Only this README is published.** Everything else stays
private on the workstation (see [Private evidence](#private-evidence)).

**zq3 is not complete.** T5 `mapped-pressure` is still deferred (re-plan
pending), and T7 has never run. No correlator record is acceptance.

## Correction (2026-12-15, task w25): T11 was vacuous

This section corrects the record below, which stays as written. **T11 did
not observe the K04 refusal: its probe never reached the host.** The
high-water mark after this run is **T1-T4, T6, T8, T9 and T10**; T11 counts
as run but vacuous, not as a pass.

Evidence (private, under `zq3-r36-fill/evidence/`; guest dmesg times
converted with the guest boot time 1797323747.54-.55 s, which every
`t1`-`t4-release-clock-*.txt` file gives as wall clock minus uptime):

- `t8-block-before.txt` and `p11-guest-dmesg.txt` line 471: `[1751.680913]
  9p-hfs: session 3879ed6e-… blocked by uncertain control result on
  VIEW_WAIT (-112), exporter ERROR 5; later operations on this mount fail
  with EACCES or EHOSTDOWN`, followed by its view worker stop line at
  `[1751.680925]`. Session `3879ed6e` is m1 (`RUN-LOG.md`, T8). Guest
  1751.68 s is **09:04:59.2Z**.
- `RUN-LOG.md`: RESTART → FENCED at 09:04:58Z; the after-loss step at
  **09:05:08Z** (0.66 s), m1 lstat, listdir and create all errno 13.
  So m1 was blocked about 9 s before the probe.
- Clock cross-checks: m0's T9 block line `[1679.232804]` maps to
  09:03:46.8Z, the end of T9's CALL (09:03:38Z-09:03:46Z), and the two
  quiesce `drop_caches` lines `[1735.745206]`/`[1737.759906]` map to
  09:04:43.3Z/09:04:45.3Z, inside T10's quiesce (09:04:36Z-09:04:45Z).
- `t11.json`: `blocked_evidence` `[]` and `probe_reached_host` true. The
  correlator then looked only for `EHOSTDOWN` on m1 and had no block
  capture, so it could not see the block.

Reading: a blocked session refuses userspace captures (lstat, listdir,
open) with `EACCES` without sending them (the u25 model; the block line
says so). The three `EACCES` were m1's local refusals, and the host path
checks (marker absent, raw directory unchanged) say nothing about K04. The
block was caused by the FENCED RESTART: m1's VIEW_WAIT got exporter ERROR 5
(UNAVAILABLE) about 1 s later. That ERROR 5 shows that the host-side
exporter refused m1's control call after the loss. It is not the T11 data
probe, though, and is not counted as K04. A FENCED T10 may block m1 this way
every time, so T11 as designed may always come out vacuous.

Fix: `correlate.py k04` now fails closed (w25). The errno never decides.
The probe is `valid` only with a guest block capture that has no m1 block
line, `vacuous` with an m1 block line, and `unproven` without a capture. This
run's shape is a test fixture: with its block lines it is `vacuous`, and
without them `unproven`. The [run plan](../../zq3-run-plan.md)'s T11 row and
"What the next fill must do (w25)" carry the sheet change. Superseded below:
the T11 bullets under "High-water mark", "Cases" and "Results by phase",
and the T11 part of the title.

## High-water mark and stop classification

- **zq3 high-water mark after this run: T1-T4, T6, T8, T9, T10 and T11.**
  Before this run it was T1-T4 (r28, r30).
  - T1-T4 passed, were correlated and released, and
    `syscall_batch_success` is True. This is the first T2 release since
    R34-1, with no `EAGAIN`.
  - T6 passed (`rc=0`, all ten lock checks). It is the first T6 pass and
    the first real run of the 9r4 form.
  - T9 reached `dropped-reply-effect-committed-and-visible`, its expected
    classification (by design never a pass).
  - T10's RESTART returned FENCED, which is Paul's accepted behaviour. It
    is the first run ever to reach T10.
  - T11 shows `k04_refusal_observed` true, and the probe was not vacuous.
  - T8 passed: the exact refusal with `rc=10`.
- **Not reached:** T7 is unrun, because it yielded to T9 on the guard
  budget. T5 is deferred. T6b is unsupported (by plan).
- **Stop classification: no stop.** The run went through Phases 0-12 as
  written. The only unrun step, T7, was a guard-budget decision of the
  harness (725): `gbudget T7` said STOP, then T9, 35 s past its latest
  start. That is neither a product defect nor a procedure mistake. No
  product defect showed.

## Authority and GO conditions

- **Paul's standing approval (2026-12-13):** no per-run GO. These answers
  stand:
  - (a) the helper-refusal rule. It was not needed: no helper refused
    inside the window;
  - (b) the memory rule. It was not needed: the Phase 5 re-estimate was
    not short;
  - (c) live family mode, `LiveFamilies` 92. Proposal and signed
    enrollment both printed `true`;
  - (d) candidate `9d4d5af8…` unchanged, tools pinned at `2eb1b46d`. The
    hpin and okpin checks and the 14 sha256 pins passed in Phase 0,
    Phase 4 and before every pinned step;
  - (e) the review passed GO-READY.
- **Run-day items:**
  - **R1:** `PM` was `4591e6a2…` with 83 entries, as predicted. The build
    had 83 entries.
  - **R2/R3:** both unloads returned rc 0 with `p1ok` GO each time, and
    the final kldstat listed neither module. Block 2 was not needed.
  - **R4:** `pass p9-virt-use-nfs` printed at 08:37:43Z, before T1.
  - **R5:** the `rh-selinux` verdict was `unavailable`, as expected.
  - **R6:** w1's argv and the `/etc/mtab` label were not seen, because T7
    did not run.
  - **R7:** no post-release OBSERVE failed. Every `gbudget` verdict was
    read. There was no second Phase 1.
  - **R8:** the orchestrator's run-day comparison at 08:12:42Z returned
    rc 0 with six verdicts OK.
- **N1 nightly gate:** GO at 08:33Z, again at 08:34Z (Checklist A) and
  at 08:34:41Z (Checklist B). `stop-rocky` was at 08:34:54Z, well before
  the 21:25:00Z limit. dnf #80 was the newest transaction, the stamp read
  2026-12-15, and `dnf_unchanged` was true.
- **Time limits:** the last new step (T8) started at 09:05Z, against the
  22:15Z limit. The guest powered off at 09:06:55Z, against 22:45Z.
- **Laptop:** the `homelabfs-zq3-r36` inhibitor was listed before
  Phase 4, before `select` and before `stop-rocky`.
- **iormesh:** no session was reachable (recorded). The Rocky check was
  clean at Phase 0 (08:15Z) and Phase 5 (08:34Z): 12 eBPF programs, all
  systemd's. iom1-3 were Stopped throughout and never touched.
- **R34-1 rule (225):** no release failed, so the Recent-claims rule (N5)
  had nothing to decide.

## Timeline

| UTC | Event |
|---|---|
| 08:14-08:15 | Phase 0 again: all checks passed; p10 dry run 43 lines, findings `[]` |
| 08:15 | Phase 0b: swap used 0, skip (`p0b-pre`, `p0b-skip`, `p0b-post`) |
| 08:15:49-08:22 | New Phase 1: launch facts, the 025 dispatch rehearsal (08:16:07-08:21:29), `memgate p1` mem-ok, Rocky facts, N1 phase1/gate GO |
| 08:22 | Phase 1a: fusefs (29) and fdescfs (30) unloaded normally, `p1a-unloaded` |
| 08:22:37-08:23 | Phase 2 f3 staging |
| 08:23-08:30 | Phase 3: Rocky staging, test kernel entry, PM `4591e6a2…`/83, rehearsal lock (rc 10), **pod preflight passed with h25's argv** (`preflight_pass` true, podman rc 0), hold 320 s, snapshot |
| 08:31-08:33 | Phase 4: host pins, window plan `4ead07b4…`, unsupported-before PASS, process observer PASS for `dd18f811`, window set up, fusefs loaded, observer key enrolled, phase-probe rehearsal pass |
| 08:33-08:34:47 | Phase 5: gate, rechecks, estimate, one drain, re-estimate, Checklist A, `select`, Checklist B |
| **08:34:54-08:34:58** | **`stop-rocky`** (clean ACPI shutdown) |
| 08:35:06-08:35:28 | Phase 6 bar pass; Phase 7 host setup, fresh volume `de75b388…`, K04 baseline |
| 08:35:40 | Phase 8 launch (guard end 09:35:40); READY 08:36:12; `usable` ok 08:36:57 |
| 08:37:25-08:38:18 | Phase 9 pass |
| 08:38:44-08:44:53 | T1 `credentials` pass |
| 08:45:01-08:49:24 | T2 `sync` pass |
| 08:49:30-08:55:11 | T3 `metadata` pass |
| 08:55:17-08:59:47 | T4 `namespace` pass, status, timing, tick-rate |
| 09:00:01-09:03:14 | T6 pass |
| 09:03:19 | `gbudget T7`: STOP, then T9 (T7 unrun) |
| 09:03:26-09:04:21 | T9: ARMED, CALL, reread, classification |
| 09:04:34-09:04:59 | T10: quiesce, counts 0, RESTART → FENCED |
| 09:05:03-09:05:13 | T11: guard receipt, after-loss, K04 record |
| 09:05:24-09:05:45 | T8 pass |
| 09:05:59-09:07:27 | Phase 11 (FENCED branch), window restored |
| 09:07:43-09:08:03 | `start-rocky`, pinned SSH up |
| 09:08:06-09:08:18 | Rocky checks, U2, f3 final state, iom state |
| 09:08:22 | operator key copy removed |

## Results by phase

- **Phase 0:** all passed:
  - argv verify `2a2afd2f`, bootstrap plan `57fb87f3`;
  - the synthetic batch plan: four cases, mapped-pressure deferred;
  - 14 pins; csh lint; `fill-helper-pins` (24 helpers, 4 pins, 0 findings);
  - requests; `LiveFamilies`; p10 dry run.
- **Phase 1:**
  - f3: boottime `1796721150`. Rocky was bhyve PID 27, started
    `Tue Dec 15 05:30:56 2026`, and every other VM was Stopped. Swap used
    0. `vm-public` 10.20.0.133.
  - Rocky: boot `fe834313…` on stock `5.14.0-741.35.1.el9_9`, which was
    also the default and `saved_entry`. Enforcing; `authorized_keys`
    `48ca9084…`; the pod runtime unchanged.
- **Phase 3:**
  - test kernel entry `b26c0ac534534d7fb81b3e0698558bc3-6.1.190-hfs-xz3`,
    never Rocky's default;
  - observer probe `a9854c20`;
  - the pod preflight passed on stock Rocky with h25's argv, which
    confirms the R35-1 fix.
- **Phase 4:**
  - window descriptor `fdescfs`, supported;
  - fdescfs id 30, fusefs id 31;
  - observer enrolled: `authorized_keys` `48ca9084…` → `8722612a…`.
- **Phase 8:** every bootstrap step ok.
  - READY at 08:36:12Z, 32 s after launch. `usable` ok at 08:36:57Z,
    with `observe_sequence_last` 2.
  - Batch plan `5272a648…`, runtime `1fb4d9a6…`, cut `6ae559d3…`.
- **Phase 9:**
  - OBSERVE seq 3 passed. Both domains were REOPENED, and claims per
    provider were Allocated 6, Retired 4, Open 0.
  - Exactly two 9p mounts, each with
    `rw,cache=mmap,hfs_fdattr,msize=65536,trans=virtio,version=9P2000.L.hfs1.4`.
  - Enforcing, enforce 1, `6.1.190-hfs-xz3`, both LSM and SELinux lines,
    `no-hfs-block`.
  - m0 label `nfs_t`; `virt_use_nfs` on.
  - Probe retries 0.
- **Phase 11:** FENCED branch, steps 0-10 in order.
  - Both evidence archives were complete on the first try.
  - `p11-fence`: `fenced` false. The FENCED at T10 is the lifecycle
    fence; there is no transport-fence record.
  - Guest unmounts: m1 rc 0 in 0 s (in T8), m0 rc 0 in 1 s. No new block
    line.
  - Observer removed; `restored_pre_run` true.
  - `next_entry` empty. No AVC denials (`<no matches>`).
  - Poweroff to child-gone: 12 s (2 tries).
  - Host cleanup: tap and vmm destroyed.
  - The native FUSE mount was listed, unmounted rc 0, and the recheck
    showed `no-native-mount`.
  - Observer key pair removed on f3.
  - Window restore: `mount_restored` true; fusefs kept by the plan.
- **Phase 12:**
  - Stock boot, run 1 only. No relabel.
  - `check --expect stock` ok.
  - U2 removed the test kernel and its modules.

## Cases

| Case | Dispatch | Release | Result |
|---|---|---|---|
| T1 `credentials` | probe 203.5 s | 115.1 s, released | **pass** |
| T2 `sync` | next 129.6 s | 88.9 s, released | **pass** (no R34-1 `EAGAIN`) |
| T3 `metadata` | next 158.5 s | 142.5 s, released | **pass** (s64 rename-fallback guard inside the case) |
| T4 `namespace` | next 88.8 s | 106.6 s, released | **pass** |
| T5 `mapped-pressure` | - | - | **unrun (deferred, re-plan pending)** |
| T6 locks on m0 | 188 s | - | **pass**, `rc=0`, ten checks, `t6-lock.check` `rc=0` |
| T6b across m0/m1 | - | - | unsupported, not run (plan) |
| T7 pod | - | - | **unrun** (guard budget; yielded to T9) |
| T9 lost reply | CALL 8.0 s, reread 19.4 s | - | `dropped-reply-effect-committed-and-visible` (expected; never a pass) |
| T10 restart | quiesce 8.6 s | - | **FENCED** (expected) |
| T11 K04 host side | after-loss 0.7 s | - | `k04_refusal_observed` true |
| T8 K04 guest side | umount m1 rc 0, 0 s | - | **pass**: `rc=10`, exact refusal, ten checks unrun, m1 empty |

Details:

- **Every case:** `basewait` was baseline-ready on the first OBSERVE.
  `retainwait` was retained-ready on the first retained OBSERVE (open
  null, `applied_moved_during_wait` false). The correlator accepted every
  case. OBSERVE sequences ran 3-19 without a gap, as the table expects.
- **Admission:** 7.2 s, 6.9 s, 8.3 s and 16.9 s for the four cases. The
  largest gap was T4's `open-root[0]` → `stat-root[0]`, 5.1 s.
  `deadline_hit` and `etimedout` were false everywhere, releases
  included.
- **Release evidence (225):**
  - The guest−f3 offset was +50 to +223 ms, with an uncertainty of about
    ±0.5 s.
  - m0's `Holds` was null before and after every release.
  - After each release m0's `Open` was 0, and `Recent` ended in TERMINAL
    `PROCESS_EXIT`, `DESCRIPTION_RELEASE`, `DESCRIPTION_CLOSE` and
    `FORGET`.
- **T9:**
  - The fixture was ARMED. The CALL's `mkdir` errno was 71. m1 sees the
    directory. m0's reread gets errno 13 (EACCES).
  - Correlator record: `armed_intent` and `dropped_opcode` MKDIR,
    `committed_since_arm` true, `visible` true, `decided_by_domain` 1,
    `armed_domain_blocked` false.
  - Post-CALL counts: view Leases 0, Reservations 0, Tickets 0, Recall
    false, Matches true. m0: Open 0, Entries 4.
  - Guest: m0 `blocked by uncertain control result on CALL (-71),
    exporter ERROR 1; later operations on this mount fail with EACCES or
    EHOSTDOWN`, and its view worker stopped at VIEW_WAIT (-112). See R36-2.
- **T10:**
  - Post-quiesce counts were all 0 with Matches true, so the RESTART
    precondition held. hh4 and dh4 left no lease behind T9's blocked m0.
  - `t10-view-wait.txt` holds m0's VIEW_WAIT stop line.
  - RESTART at seq 24 returned FENCED (step `suspend`, "transport
    suspension: UNAVAILABLE", epoch 2).
  - Guard receipt: runtime exit 1, not running at guard exit, no breach.
  - Afterwards m1 shows the expected `(-112), exporter ERROR 5` block
    line.
- **T11:** m1's lstat, listdir and create all failed with errno 13. The
  marker is absent, the raw directory is unchanged, the probe reached
  the host, and `blocked_evidence` is `[]`.
- **T8:**
  - The T8 unmount added no block line (R10-2/1a4 check clean).
  - Lock probe: `rc=10`, error exactly `Refused: exact mountpoint, 9p
    source and mount ID required`, all ten checks in `checks_not_run`.
  - `ls -A m1` was empty.
- **Recalls (ce4, Phase 11):** 18 in all, every one COMPLETED and
  unfenced:
  - 17 RELEASE/VIEW_RELEASE. One of them, during T2, had scope ALL;
  - one CALL_CONFLICT/UNLINK during T3 (below).

  There were 233 advances and 36 self-admissions. After T1 alone: 8
  RELEASE recalls, 99 advances, 8 self-admissions. There was no
  EXPECTED_TARGET recall.

  The CALL_CONFLICT recall started at 08:50:55.9Z and lasted 8.2 s. m1's
  `attribute re-check failed (recall completed at the same target)` line
  came at guest uptime 917.26 s, about 08:51:04Z, inside the recall.
  Rocky's `systemd-tmpfiles-clean` had run at guest uptime 900.09-917.22 s.
  By the sheet's rule this is an **expected peer conflict**; its likely
  source is the tmpfiles timer, not vj4.
- **Guest log:**
  - Expected lines: 11 `attribute re-check failed … re-stamped` and 7
    4h4 `observation re-check failed` lines.
  - Never seen: `charge still failed`, `nothing freed`, `claim window
    full`, a malformed READDIR, `retry limit` or a
    DESCRIPTION_RELEASE/FORGET/process-exit failure.
  - No block line before T9.
- **984 timing:** ssh-noop median 0.225 s. Over 20 OBSERVEs the net median
  was 0.570 s and the max 1.216 s (seq 22, T9 post-call), all below the
  2.4 s bound.
- **Tick rate:** 1.0000 before T1, 0.9999 after T4, and 1.0000 for the
  join over 1,319 s; every verdict was ok. Every CPU ran the one-shot
  hrtimer. The workstation and guest clock deltas agree within 0.009 s.

## Findings

### R36-1: T7 still never ran; the guard budget cut it by 35 s

Facts:

- `gbudget T7` ran at 09:03:19.7Z. Its latest start was 09:02:44.3Z
  (launch + 1624 s), so it said STOP, then T9.
- T1-T4 took 1,263 s, from the T1 budget line at 08:38:44Z to the end of
  T4's block (08:59:47Z). T6 took 188 s of its 300 s budget.
- T9, T10, T11 and T8 then finished by 09:05:45Z, about 30 minutes
  before the guard end of 09:35:40Z.

Reading (inference):

- T7's charge (T7 615 s, plus the largest measured gap of 71 s, plus T9
  with T10 990 s) is conservative. T9 and T10 actually needed about 95 s.
- A resumed run (z15) that starts after the released cases would give
  T7 its own window. Re-sizing 725's T9/T10 charge from this run's
  measurements is a harness question, not a product one.

### R36-2: T9's m0 errnos differ from the sheet's EHOSTDOWN wording

Facts:

- The CALL's `mkdir` failed with errno 71 (EPROTO). m0's reread and
  quiesce open failed with 13 (EACCES).
- The guest logged the m0 block line, "blocked by uncertain control
  result on CALL (-71), exporter ERROR 1; later operations on this mount
  fail with EACCES or EHOSTDOWN".
- The correlator reports `armed_domain_blocked` false with
  `armed_domain_errno` 13, and still classifies
  `dropped-reply-effect-committed-and-visible`.

Reading (inference):

- The sheet's "m0 blocked with `EHOSTDOWN`" expectation predates the
  guest's EACCES path for a blocked session.
- The correlator's `armed_domain_blocked` appears to look for EHOSTDOWN
  only, so it reads false although the session is blocked.
- Neither changes the classification. The wording and that field should
  be checked before the next T9 run; there is no product defect.

### Not findings (recorded)

- **CALL_CONFLICT/UNLINK during T3:** an expected peer conflict (above).
- **m1's ERROR 5 block line after T10:** the expected pc4 consequence of
  FENCED.
- **`full_original_system_state_restored` false in the restore
  summary:** the plan-declared fusefs.ko stays loaded (expected).

## Memory margins

- **Phase 0b:** free 8,584,720,384 B, swap used 0.
- **Phase 1 `memgate p1`, 08:21:40Z:** free 2,095,864 pages. Free margin
  1,833,720 pages; sum margin 2,641,629 pages.
- **Phase 4 `memgate p4`, 08:31:44Z:**
  - free 2,058,980 pages, free margin 1,796,836 pages;
  - sum 2,730,779 pages, sum margin 2,588,572 pages;
  - reclaimable ARC 775,297 pages.
- **Phase 5 estimate, before the drain:**
  - active-based 14,975,475,728 B against the bar 14,763,950,080, so
    **+211,525,648 B**;
  - `drain_recommended` true;
  - Rocky RSS 1,019,200 KiB.
- **Drain (once):**
  - free rose from 2,057,092 to 2,120,492 pages (+63,400, about 0.26 GB);
  - wired fell by 62,150 pages;
  - UMA free bytes fell from 362,486,086 to 110,209,686.
- **Phase 5 re-estimate:** active-based 15,233,663,336 B, so
  **+469,713,256 B**. `short_of_bar` False.
- **Phase 6, Rocky stopped:**
  - reclaimable 15,170,500,032 B against the bar, so **+406,549,952 B**;
  - free 2,856,356 pages, ARC 3,701,892,288 B;
  - pass.
- **Run peaks (guard receipt):** exporter RSS 305,573,888 B, runtime RSS
  52,039,680 B, disk 33,232,384 B.

## Rocky downtime

- **ACPI shutdown sent at 08:34:54Z.** Rocky was Stopped by 08:34:58Z.
- **bhyve started again at 09:07:44Z: 32 min 46 s down.**
- **Pinned SSH was up at 09:08:03Z: 33 min 05 s from Stopped.** That is
  33 min 09 s from the stop command.
- One clean stop and one start. Rocky was never force-killed and had no
  extra reboot.

## Final state (09:08Z)

- **Rocky:** running as bhyve PID 32615, started `Tue Dec 15 09:07:44 2026`.
  - Boot `2b65781e-a0ba-477c-98c6-c4098555f377`.
  - The running kernel, grub default and `saved_entry` are all stock
    `5.14.0-741.35.1.el9_9`; `next_entry` is empty.
  - Enforcing; `authorized_keys` `48ca9084…`, the pre-run file with both
    keys.
  - The test kernel is removed (U2).
  - 11.2 GiB free, swap used 0.
- **f3:**
  - rocky `Running (32615)`; iom1-3, freebsd and hfs-test0-2 Stopped;
  - `/dev/vmm` holds rocky only, and `tap100` is gone;
  - no fdescfs or fusefs mount;
  - **fdescfs.ko (id 30) and fusefs.ko (id 31) are loaded**, as after a
    normal run;
  - zroot ONLINE.
- **Operator key copy:** removed at 09:08:22Z (Phase 12 block 3, rm rc 0).
  `$D/operator` is empty. Its content was never read.
- **Left in place as evidence** (disposable, run-owned):
  - f3: `/var/tmp/hfs-validation-xz3/zq3-r36` (no observer key),
    `/var/tmp/hfs-20261215-zq3r36-fdq` and
    `/var/tmp/hfs-fdescfs-windows/zq3-r36`;
  - Rocky: `/root/hfs-zq3-zq3-r36-*` and `/var/tmp/hfs-zq3-zq3-r36`.

## Deviations (operator)

- **Background runs:** the shell tool moves a foreground call to the
  background after 180 s. So the long lines ran in the background, and
  their results were read with bounded foreground loops of at most 170 s
  on the wrapper's end line. The long lines were the dispatch rehearsal,
  the hold, the Phase 8 driver, `basewait`, `probe`/`next`, `retainwait`,
  `release`, T6, T8, the lifecycle steps and the unmounts.
  - No notification was used as a signal.
  - READY was found by polling the journal.
  - No line ran twice.
- **Persisted variables:** some sheet lines set a variable that the next
  line needs, and each line runs in its own bash. For `C`,
  `CTL`/`CR`/`OUT`, `ARM`, `RST` and `XP`, the operator appended
  `printf '%s=%q\n' … >> $D/vars.env`, as the sheet does for `U`, `L`,
  `B`, `N`, `RT` and `W`. The values were unchanged.
- **The T11 receipt loop:** the sheet's "repeat every 10 s, at most 30
  times" ran as one bounded loop. It found the receipt on the first try.
- **Phase 0:** two read-only lines (csh lint, helper-pins check) ran in
  one tool call, in sequence. Every later line had its own call.
- **A wrong task note:** a task annotation at 08:49Z called T2's pass
  "the first T2 pass". It is the first since R34-1. T2 also passed in
  r28 and r30.

## Gaps

- **T7 has never run.** So the h25 argv in the window, w1's argv and the
  `/etc/mtab` label under enforcing SELinux (R6), and a25's cgroup-BPF
  question are still unseen.
- **T5 is deferred.** zq3 acceptance is incomplete.
- **R34-1 is not reproduced.** No release failed, so 225's failure
  evidence and the Recent-claims rule were never exercised. PM-1's guest
  kernel line and a kretprobe are not in this kernel (known gap).
- **Live-family ledger rows** (Families per session) were not read from
  the view ledger copies in this record. `f3-evidence.tar` holds one
  checkpoint, which is "not determinable from one checkpoint".

## Next steps (not started; each needs its own review)

1. Run T7, either through z15's resume after the released T1-T4, T6 and
   T8-T11, or in a fill that orders it earlier. Check 725's T9/T10 charge
   against this run's measurements (R36-1).
2. Align T9's expected m0 errno text and the correlator's
   `armed_domain_blocked` with the guest's EACCES path for a blocked
   session (R36-2).
3. Re-plan and size T5 `mapped-pressure` for the 4 GiB host budget.
4. The next fill's facts: Rocky PID 32615, boot `2b65781e…`, and fdescfs
   30 / fusefs 31 loaded on f3.

## Private evidence

Nothing below is published. All of it is on the workstation under
`/home/paul/tmp/claude/hfs-xz3-20261215-r36/zq3-r36-fill/`:

- `evidence/`:
  - `RUN-LOG.md`;
  - every pass, reading and OBSERVE (`observe-p9.json`, `obs-*.json`,
    `t9-*.json`, `t10-*.json`);
  - the correlator records `corr-*.json`, `t9.json` and `t11.json`;
  - `t6-lock.*` and `t8-lock-refusal.*`;
  - the release clock and dmesg files `t1`-`t4`;
  - `f3-evidence.tar` and `f3-window-evidence.tar`;
  - `p11-*` and `p12-*`;
- `bootstrap-run/`, `ctrl-run/` (its `stdout.log` files hold release
  tokens), `vars.env`, and the `p0-`/`p5-iormesh-*.txt` checks.
