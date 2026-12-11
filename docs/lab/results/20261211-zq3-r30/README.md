# zq3-r30: partial run. T1 to T4 passed, T2 `sync` among them (R29-4 is fixed); a fill defect in a pinned helper left T6, T7 and T8 without their requests, so T6 to T11 did not run; the guest tick rate measured slow; Rocky restored (2026-12-11)

Run sheet: [filled plan](../20261211-zq3-r30-filled-plan/run-sheet.md)
(fill commit `082eb1c`, unchanged at `main` `06b1e92`; tools snapshot and
pin commit `4d664f4`).
Candidate: the r30 rebuild `3b349df5…` from `main` `31e7803` (daemon
`26d1f3a7…`, guest kernel `6.1.190-hfs-xz3`, exporter `4be8a0b9…` reused;
[candidate evidence](../../../../tools/integration/artifacts/evidence/xz3-20261211-r30/README.md)).
Earlier run: [zq3-r29](../20261206-zq3-r29/README.md).

Times are UTC. **Only this README is published**, as in zq3-r25 to zq3-r29.
Everything else stays private on the workstation (see
[Private evidence](#private-evidence)).

**zq3 is not complete.** T5 `mapped-pressure` stays deferred and did not
run. T1 `credentials`, T2 `sync`, T3 `metadata` and T4 `namespace` passed:
each was accepted by the correlator and released. T6, T7, T9, T10, T11 and
T8 did not run on this candidate (finding R30-1).

## Outcome

- **T2 `sync` passed.** This was the purpose of the run. In zq3-r29 the
  case failed at `msync(MS_SYNC)` with ETIMEDOUT behind an ALL-scope recall
  that never finished draining (R29-4). With ou4's daemon fix all 25
  syscall replies had errno 0, `MS_SYNC` returned after 8.0 s, and the one
  ALL-scope release recall of the case completed with 10 of 10 ACKs. See
  [T2 in detail](#t2-sync-in-detail).
- **T1, T3 and T4 passed too**, so this is the second run after zq3-r28 in
  which T1 to T4 all passed, were correlated and were released.
- **The matrix stopped before T6** because of a defect in the fill, not in
  the candidate: the pinned helper `sh/p10-requests.py` refused inside the
  window, so the T6, T7 and T8 request files were never written (R30-1).
- **The guest tick rate is slow** in all three samples: 0.8490 before T1,
  0.9484 after T4 and 0.6776 over the 991 s between them (R30-3).
- **Rocky was down for 21 min 32 s**, from 13:30:18Z to 13:51:50Z, and is
  back on its stock kernel `5.14.0-741.33.1.el9_9` (bhyve PID 20270, boot
  `c714e3c6-e888-472d-b530-447be8e6562b`). SSH answered at 13:52:07Z. No
  relabel reboot occurred.
- **Operator deviation, to be judged:** after R30-1 at 13:32Z the operator
  ran Phase 9 and T1 to T4 before going to Phase 11 at 13:50Z. See
  [The deviation](#the-deviation-running-t1-to-t4-after-r30-1).

## Authority and the GO conditions

Paul gave the GO for this run on 2026-12-11 (typed; relayed by the
orchestrator and recorded in the
[fill README's addendum](../20261211-zq3-r30-filled-plan/README.md#addendum-after-the-fill-review-2026-12-11)).
It covers the reviewed sheet of fill commit `082eb1c` and candidate
`3b349df5…`. The fill review's round 1 ended with GO after
`controlled_received --scenario both` had passed on the r30 tree; it passed
(12:27:05Z to 13:22:10Z, exit 0).

Before the first step `origin/main` was `06b1e92`. The private sheet and
`pins.json` were byte-identical to the published ones. The drift check from
`4d664f4` to `06b1e92` over the sheet's paths listed tests and docs only.

The five conditions are zq3-r29's. **Condition 3 was changed for zq3-r30
only.**

1. **Run-day steps 1 to 5 first, and any difference stops: met.** No
   difference was found (below).
2. **Checklists A and B: met.** Both passed; A passed again after the
   drain.
3. **The re-estimate after the drain: changed, and the change was used.**
   In zq3-r29 a re-estimate short of the bar stopped the run. For zq3-r30
   the orchestrator changed the rule on Paul's word ("if we use swap is
   fine as long as it is not OOMing"): a Phase 5 re-estimate that is short
   of the bar after the Phase 0b swap cycle does not stop the run, and
   Phase 6 stays the hard gate. The re-estimate was short by
   471,912,648 B, the run went on, and Phase 6 passed with
   +413,060,848 B. See [Memory](#memory).
4. **Block 8 rules out block 9: met.** Neither recovery block was needed.
5. **No extra Rocky reboot, no freeing memory, no lower limits, one Phase
   0b cycle only: met.** Phase 0b cycled swap once, behind its once
   marker. Phase 5 drained once, as the sheet allows.

Also met: Rocky's `systemd-tmpfiles-clean` timer was not touched, no host
key was accepted, the backuprestoretest VM and the hfs-test guests were not
touched, and nothing was forced.

**The operator key.** The operator's log records only a `stat` of the key
(mode 600) and that both bootstrap signatures came back as `watcher:
signed`, so the key was used through `sign_watch.py` and never read by the
operator. The orchestrator reports that it removed the key copy after the
run. This record did not open the key directory and cannot confirm that
from evidence.

**iormesh** (another of Paul's agent sessions, which uses the Rocky guest).
The fill README's addendum records that the iormesh session agreed the
window at 12:25Z. The sheet's read-only iormesh block found no iormesh
process in Rocky at 13:25:08Z, at 13:25:57Z and at 13:29:57Z, before the
stop. The
orchestrator reports that it told that session before the stop and after
Rocky's return; the evidence holds no record of those two messages.

## Timeline

| UTC | Step | Result |
|---|---|---|
| 13:24:56 | Pre-run checks | `origin/main` `06b1e92`; sheet and pins identical to the published copies; drift tests and docs only |
| 13:25:01 | Run-day step 1 | Rocky stamp `2026-12-11`; dnf newest #78 |
| 13:25:10 to 13:25:19 | Run-day step 2 (Phase 0) | all lines passed; csh lint rc 0; iormesh block clean |
| 13:25:25 | Run-day step 3 | read-only facts `20261211T132525Z`, equal to the fill's on every compared item |
| 13:25:56 to 13:25:58 | Run-day step 5 (Phase 0 again) | all lines passed again |
| 13:26:19 to 13:26:29 | Phase 0b | swap cycle ran once: 809,056 KiB used before, 0 after |
| 13:26:29 to 13:26:38 | Phase 1 | all checks passed; memgate `mem-ok` |
| 13:26:51 | Phase 1a | nothing to unload; `p1a-unloaded` granted |
| 13:26:56 to 13:27:08 | Phase 2 | 17 hashes passed; staging prefix absent before |
| 13:27:13 to 13:28:34 | Phase 3 | test kernel entry installed, stock stays the default; pod manifest `add5bdcc…`; pod build 82 entries |
| 13:28:40 to 13:29:19 | Phase 4 | window plan `354adeca…`; unsupported-before PASS; daemon `26d1f3a7…` qualified; window set up; `fdescfs.ko` id 25 and `fusefs.ko` id 26 loaded; observer enrolled |
| 13:29:25 to 13:30:17 | Phase 5 | estimate short, drained once, re-estimate short (condition 3 as changed); Checklists A and B passed; `select` |
| 13:30:18 | `stop-rocky` | ACPI shutdown; `Stopped` by 13:30:24Z |
| 13:30:29 to 13:30:38 | Phases 6 and 7 | hard gate passed (+413,060,848 B); host set up (tap100); volume initialised; K04 baseline taken |
| 13:30:45 to 13:32:18 | Phase 8 | launch 13:30:46Z; READY 13:31:19Z, 33 s after launch; both signatures signed; batch plan `161b5c96…`; **`p10-requests.py` refused at 13:32:18Z (R30-1)** |
| 13:33:09 to 13:33:59 | Phase 9 | budget GO (guard end 14:30:46Z); OBSERVE sequence 3 passed; 2 mounts with `hfs_fdattr`; Enforcing; tick rate before T1 |
| 13:34 to 13:39:33 | **T1 `credentials`: PASS** | probe 191.9 s; correlator accepted (`e540ab86…`); release 121.5 s |
| 13:39 to 13:43:14 | **T2 `sync`: PASS** | probe 115.3 s; correlator accepted (`ab15aec4…`); release 85.1 s |
| 13:43 to 13:47:13 | **T3 `metadata`: PASS** | probe 136.6 s; correlator accepted (`535307fe…`); release 83.1 s |
| 13:47 to 13:49:16 | **T4 `namespace`: PASS** | probe 48.0 s; correlator accepted (`9581cd7e…`); release 61.0 s |
| 13:49 to 13:50:10 | Tick rate after T4 | ratio 0.9484 |
| 13:50:10 | Stop before T6 | `lock-m0.json` does not exist (R30-1) |
| 13:50:27 to 13:51:46 | Phase 11 | guard-SIGTERM branch; archives complete; guest unmounts rc 0; poweroff; host cleanup; step 8 unmount (R30-2); window restored |
| 13:51:50 | `start-rocky` | SSH at 13:52:07Z; `--expect stock` ok at 13:52:11Z |
| 13:52:11 to 13:52:33 | Phase 12 | U2 kernel removal; final state checks; run ended 13:52:33Z |

## Results by phase

**Run-day facts (step 3).** Taken read-only at 13:25:25Z and compared with
the fill's facts of 10:30:53Z:

- **f3:** boot `1796721150` unchanged; `rocky` `Running (70196)` with
  lstart `Fri Dec 11 06:31:31 2026`; every other VM `Stopped`; `/dev/vmm`
  holds only `rocky`; neither `fdescfs.ko` nor `fusefs.ko` loaded and no
  fuse or fdesc mount; the r30 paths absent; `/usr/bin/ssh` `6a9e5573…`;
  the Phase 4 system and library hashes byte-identical; the launch facts
  identical apart from the fact batch's own PIDs.
- **Rocky:** boot `bf91e435-8413-4abe-81a7-1115c360df8d`; running kernel =
  grub default = `saved_entry` = `5.14.0-741.33.1.el9_9`; `next_entry`
  empty; Enforcing; `authorized_keys` `48ca9084…`; python3.9 `f52d9acc…`;
  pod runtime identical; dnf newest #78; stamp `2026-12-11`.
- **Changed, not pinned:** f3's swap in use was 809,056 KiB (851,316 KiB
  at the fill), and `/opt/iormesh-zw4` was gone from Rocky (removed by the
  iormesh session, as announced).

**Phase 0b.** The pre-check passed: 7,722,565,632 B free against
1,902,215,168 B needed (swap in use plus 1 GiB), `rocky` the only running
VM. The cycle ran once through `sh/p0b-cycle.sh` and exited 0
(`swapoff=0 swapon=0`). Afterwards `/dev/ada0p3` showed 0 KiB used. This
is the first time the script form (R29-2's fix) ran to its end.

**Phase 1.** All checks passed. Memgate reading 1 was `mem-ok` (below).

**Phase 1a.** `kldstat` listed ids 1 to 24 with neither module, and there
was no fuse or fdesc mount, so nothing was unloaded. These lines were new
in this sheet and worked as written.

**Phases 2 and 3.** Phase 2 staged the candidate on f3 (17 hashes; the
staging prefix and guard root were absent before, which the fresh volume
needs). Phase 3 installed the `6.1.190-hfs-xz3` boot entry on Rocky with
the stock kernel kept as default. The pod manifest `add5bdcc…` was not
predicted. Against zq3-r29's manifest (`691da17e…`) it differs only in
python3/python3-libs (`3.9.25-17.el9_9` to `-17.el9_9.1`) and glibc
(`2.34-290.el9_9` to `290.el9_9.2`) and their package rows, which the
sheet allows.

**Phase 4.** The five f3 library hashes equal the facts. The window plan
`354adeca…` was uploaded. The unsupported-before test passed. Step 1a
qualified the new daemon `26d1f3a7…` under the process observer (uid and
gid 0, stderr empty). The window was set up and qualified; the descriptor
record shows fdescfs supported (`mount_id` `5900ff01:00000059`). The
observer key was enrolled on Rocky (`48ca9084…` to `e6bd94ce…`).

**Phase 5.** See [Memory](#memory). `select` set `next_entry` to the test
kernel entry; Checklist B passed; `stop-rocky` sent the ACPI shutdown.

**Phases 6 and 7.** Swap 0, no vmm; the bar passed. Host setup used
tap100. The volume `dfec4635-e981-46e8-b0fd-06a4c04b0603` is new
(`status` `initialised`).

**Phase 8.** The driver launched at 13:30:46Z. READY was seen at
13:31:19Z, 33 s after launch, on guest boot
`98b091f0-fb64-4974-9eeb-204c31f140bd`. The operator polled the bootstrap
log for READY and waited for no task notice. The batch plan
`161b5c96…` holds the four cases, with `mapped-pressure` deferred. The
block's last line, `p10-requests.py`, refused (R30-1).

**Phase 9.** Budget GO with 3,456 s left. OBSERVE sequence 3 passed: both
domains REOPENED at fence 1, and each provider had 6 claims allocated, 4
retired and 0 open. Both mounts were `9p` with
`cache=mmap,hfs_fdattr,version=9P2000.L.hfs1.4`. SELinux was Enforcing and
there was no block line.

**Phase 11.**

- **Guard:** exactly one root guard (PID 12257), stopped by one SIGTERM at
  13:50:27Z and gone by 13:50:38Z.
- **Receipt:** `runtime_exit` 0, `runtime_running_at_guard_exit` false,
  the exporter (PID 12268) alive at exit, guard time 1,182 s. Peaks:
  exporter RSS 297,783,296 B, runtime RSS 51,568,640 B, disk
  32,214,528 B.
- **Archives:** `f3-evidence.tar` complete (53 members, 6,932,480 B) and
  `f3-window-evidence.tar` complete (18 members), with no retry.
- **Fence record:** `fenced` false; runtime stderr empty.
- **Recalls:** 16 in all, every one COMPLETED with `max_blocked` 0: 15
  `RELEASE/VIEW_RELEASE` (one of them ALL scope, in T2) and 1
  `CALL_CONFLICT/MKDIR` (ALL scope, in T1). 213 advances, 32
  self-admissions.
- **Guest block lines before the unmount:** four lines at guest time
  1174.58 s, both sessions `blocked by uncertain control result on
  VIEW_WAIT (-112), exporter ERROR 5`. That is the host stop and is
  expected. No new line appeared after the unmounts.
- **Guest unmounts:** m0 and m1 each returned rc 0 in 0 s; the mount count
  went to 0.
- **Observer removal:** `restored_pre_run` true (`48ca9084…`).
- **Guest state before poweroff:** `next_entry` empty; no AVC denial;
  dmesg 472 lines.
- **Poweroff:** 13:51:16Z; the child was gone after 2 tries.
- **Host cleanup with `--child-pid`:** tap and vmm destroyed, no nmdm, the
  original UEFI vars file unchanged (`33cdc3e8…`).
- **Step 8:** the check listed the native FUSE mount (R30-2). The unmount
  returned rc 0, the recheck printed `no-native-mount`, and the pass
  `p11-unmounted` was granted. This is the first real use of the step 8
  gate that R29-5 led to (pu4), and it did what it was built for.
- **Window restore:** `restoration-summary.json` exists this time, with
  `mount_restored` true and `module_retained_by_reviewed_plan` true.

**Phase 12.** `--expect stock` ok, Enforcing, key `48ca9084…`, no
`/.autorelabel`, and the vm-bhyve log shows run 1 only after the start.
U2 removed the test kernel (23 files and 10 directories, none kept). On
f3 Rocky is the only running VM and the only `/dev/vmm` entry; iom1 to
iom3, freebsd and hfs-test0 to hfs-test2 are `Stopped`; there is no
fdescfs or fusefs mount; zroot is ONLINE; swap is at 0 used.

## Cases

| Case | Result | Probe | Release | Correlation record | Admission |
|---|---|---|---|---|---|
| T1 `credentials` | **pass**, correlated, released | 191.9 s, 27 replies, errno 0 | 121.5 s | `e540ab86…` | 8,549 ms |
| T2 `sync` | **pass**, correlated, released | 115.3 s, 25 replies, errno 0 | 85.1 s | `ab15aec4…` | 8,863 ms |
| T3 `metadata` | **pass**, correlated, released | 136.6 s, 22 replies (21 errno 0, 1 expected ENOENT) | 83.1 s | `535307fe…` | 9,244 ms |
| T4 `namespace` | **pass**, correlated, released | 48.0 s, 4 replies, errno 0 | 61.0 s | `9581cd7e…` | 10,540 ms |
| T5 `mapped-pressure` | deferred, unrun | | | | |
| T6 | **not run** (R30-1: `lock-m0.json` missing) | | | | |
| T7 | **not run** (R30-1: `pod-request.json` missing; also after T6) | | | | |
| T9, T10, T11 | **not run** | | | | |
| T8 | **not run** (R30-1: `lock-m1-t8.json` missing) | | | | |

For each of T1 to T4 the baseline OBSERVE had no recall in flight, the
retained OBSERVE was ready at the first try, and the applied sequence did
not move during the wait. In all four probe logs and all four release logs
`etimedout` is false, no deadline was hit and `identity_checked` is true.
The controller's final status has `syscall_batch_success` true and
`zq3_acceptance_complete` false.

T3's one ENOENT is its `stat-old-name` call. The probe reported
`syscall_success` true with it, so the case expects that reply.

The nine OBSERVEs took at most 0.768 s net (median 0.544 s), under the
2.4 s bound. That figure is evidence only.

The release admissions were slower than the probes' for T3 and T4
(21,003 ms and 17,409 ms, against 8,733 ms for T1 and 7,878 ms for T2).
Nothing bounds them here; it is recorded for the tick-rate follow-up.

### T2 `sync` in detail

The baseline OBSERVE (sequence 6) had nothing in flight. Admission took
8,863 ms. The guest then ran 25 calls, and every reply had errno 0:

| Calls | Time per call |
|---|---|
| `mkdir-exclusive`, `open-leaf` | 4.2 s, 5.8 s |
| three rounds of `create-exclusive`, `pwrite`, `fdatasync`, `fsync`, `pread` | create 3.1 to 5.4 s; the others 0.6 to 1.9 s |
| `directory-fsync` | 0.7 s |
| `create-exclusive`, `ftruncate`, `mmap` | 14.2 s, 1.0 s, 0.7 s |
| **`MS_SYNC`** | **8.0 s, errno 0** |
| `mapped-fsync`, `pread`, `open-leaf` | 1.7 s, 0.7 s, 4.2 s |

In zq3-r29 the same `msync(MS_SYNC)` returned ETIMEDOUT after about 40 s.

The host side shows why it passed. During T2 the recall history has one
ALL-scope `RELEASE/VIEW_RELEASE` recall, `5a325f6c`, at 13:40:50.8Z. It is
the same kind of recall that stayed OPEN in DRAIN in zq3-r29. Here it
completed in 6.5 s with 10 ACKs (5 for each of the two sessions) and
`max_blocked` 0: RECALL 1.38 s, DRAIN 0.29 s, INSTALL_DRAIN 1.57 s,
WAIT_DRAINED 0.85 s, INSTALL_FINAL 1.04 s, REOPEN 1.41 s.

The guest log has no QUERY timeout, no `-110` and no DRAIN_WRITE line in
the whole run. Its only `9p-hfs:` lines before the host stop are ten
`observation re-check failed (view moved past the granted lease);
acquiring again before releasing it` lines and two `attribute re-check
failed (recall completed at the same target); re-stamped` lines, all for
session `3efaf3d2…`. They report a retry that succeeded.

The retained OBSERVE (sequence 7) was ready at once, with the applied
sequence moved from 119 to 151. The correlator accepted the case. The
release ran 7 calls, all errno 0, in 85.1 s.

**What this shows and what it does not.** One run of T2 passed on the
candidate that carries ou4, with the recall that failed before now
completing. It is one sample. It does not show that the R29-4 window
cannot recur under another load.

## Memory

| Check | Result |
|---|---|
| Phase 0b pre-check | 7,722,565,632 B free against 1,902,215,168 B needed; 809,056 KiB of swap in use |
| Phase 0b cycle | ran once; 0 KiB used afterwards |
| Phase 1 memgate | `mem-ok`: free margin +1,620,461 pages, sum margin +2,199,549 pages |
| Phase 4 memgate | `mem-ok`: free margin +1,600,216 pages, sum margin +2,184,485 pages |
| Phase 5 estimate (before the drain) | **−790,573,800 B**, `short_of_bar` true, drain recommended |
| Phase 5 drain (once) | free 1,858,247 to 1,937,539 pages; wired 920,177 to 842,262 pages; UMA free 448,964,554 to 134,343,746 B |
| Phase 5 re-estimate (condition 3) | **−471,912,648 B**, `short_of_bar` true |
| Phase 6 bar (hard gate) | **+413,060,848 B** (reclaimable 15,177,010,928 B against the bar 14,763,950,080 B) |
| Guard peaks | exporter RSS 298 MB, runtime RSS 52 MB, disk 32 MB |

**Why Phase 5 was short and Phase 6 was not.** The Phase 0b cycle paged
809,056 KiB back in from swap. At the Phase 5 estimate those pages sat in
the laundry queue: 231,339 pages, which is 947,564,544 B. The estimate's
`active_based` figure does not count laundry pages. Adding them to the
re-estimate gives +475,651,896 B. That sum is this record's arithmetic
from `p5-estimate-2.json`, not a tool's output. Once Rocky had stopped,
Phase 6 measured the real free memory and passed.

The Phase 5 estimate is advice (`p5-estimate.py` always exits 0), and
Phase 6 is the gate. Condition 3 as zq3-r29 had it would have stopped
this run at 13:29Z. Swap was at 0 used at Phase 6 and again at Phase 12.
The evidence shows no out-of-memory kill: the guard's receipt has no
breach other than the operator's SIGTERM, and the runtime and the exporter
both ran until then.

## Guest tick rate

Measured with `tools/lab/guest-tick-rate.sh` (fv4), `source=times`, 30 s
samples. The test kernel has `CONFIG_HZ=250`, `CONFIG_HZ_PERIODIC=y`, no
`NO_HZ` and no `HIGH_RES_TIMERS`. The clocksource was `hpet` (the guest
marked `tsc` unstable 13.6 s after boot), and every CPU's tick device was
`lapic` with `tick_handle_periodic`.

| Sample | Interval | Jiffies | Ticks per second | Ratio | Verdict |
|---|---|---|---|---|---|
| Before T1 (after READY, idle) | 30.059 s | 6,380 | 212.248 | **0.8490** | slow |
| After T4 (idle again) | 30.050 s | 7,125 | 237.102 | **0.9484** | slow |
| Join: before T1 to after T4 (under the cases' load) | 991.340 s | 167,938 | 169.405 | **0.6776** | slow |

In the two single samples the cross-checks agree with the jiffies count
(`cpu0_ticks_per_s` and `loc0_per_s` 212.2 and 212.1, then 237.0 and
237.0).

**Reading.** The guest's jiffies ran behind `CLOCK_MONOTONIC` in every
sample, and furthest behind under load. Over the cases a guest timeout
written as 30 s of jiffies lasted about 44 s of real time
(30 / 0.6776). ev4 inferred about 40 s (ratio 0.75) from zq3-r29's logs,
so the inference is confirmed and the measured rate is somewhat lower.
fv4's decision rule (ratio below 0.98) applies; its recommendation is the
kernel config change. Task 1y4 holds that work (R30-3).

Not established: why the idle rate differs between the two single samples
(0.849 and 0.948), and how much of the loss comes from the f3 host's own
load. No verdict of these lines gates a step.

## Findings

### R30-1: a pinned helper carried zq3-r29's template pins (fill defect) — task 0y4

**What happened.** Phase 8 block 4's last line ran
`sh/p10-requests.py` at 13:32:18Z. It refused with `pinned input changed:
…/run-inputs/lock-probe-m0.TEMPLATE.json` and wrote nothing. So
`lock-m0.json` (T6), `lock-m1-t8.json` (T8) and `pod-request.json` (T7)
never existed, and `p8-requests.json` is empty.

The helper is itself a pinned gate input (`hpin` checks its hash
`1af3ab10…`). The operator did not edit it and did not make a request by
hand.

**Root cause (read from the fill's private files; not fixed here).**

- `sh/p10-requests.py` checks each template against a SHA-256 written in
  the helper's own `TEMPLATES` table. In the r30 helper the three values
  are `0dde5150…`, `7e145157…` and `636b7196…`. Those are zq3-r29's
  templates: they are the hashes of the three r29 template files, and the
  r29 fill's `pins.json` and README publish them.
- The r30 fill's templates hash `38829c48…`, `47615d48…` and `dd876f7e…`,
  as the r30 `pins.json` and fill README say. They differ from r29's in
  the run ID, and the two lock templates also in the mount path.
- A diff of the r29 and r30 helpers shows only three changes: the run ID
  in the docstring (two places) and the fill path `D`. The pins were not
  touched.
- The helpers under `sh/` are made by copying the earlier fill's and
  editing them with a fill-time script. zq3-r29's script
  (`refill-helpers.py`) had an entry for `p10-requests.py` that replaced
  each old template hash with the hash **computed from the new template
  file**. The r30 script (`refill-helpers30.py`) was rewritten: its list
  of "helpers that carry facts" names seven helpers and leaves
  `p10-requests.py` out, so that helper got only the common renames.
- The order made a computed pin impossible at that point anyway: the r30
  helpers were written at 10:50Z, and `derive-templates.py` wrote the
  three r30 templates at 11:35Z (file times, 12:50 and 13:35 local,
  UTC+2).

**Why the fill-time checks did not catch it.**

- No fill-time test runs `p10-requests.py`. The fill's helper tests
  (`scratch/helper-tests.sh`) run `p4-observer.py`, `p11-fence.py`,
  `recalls.py`, `p9-ready.py`, `p10-admission.py`, `p5-recheck.py` and
  `p5-estimate.py` on
  zq3-r29's real records. `p10-requests.py` is not among them, and none
  of the fill's other test scripts names it. The same was true of the r29
  fill; there the helper was right because the pins were computed.
- The lock-probe templates are tested (`lock-probe-check.py`), but
  against `guest-lock-probe.py`, not through the helper.
- `make-pins.py` computes the template hashes from the files and the
  helper's hash from the helper. Both are self-consistent, so
  `pins.json`, the `hpin` line and Phase 0 all passed. Nothing compares
  the pins **inside** the helper with the templates.
- The fill review read the sheet, pins and README; the stale values are
  three hex strings inside a private helper that is not published.
- The helper first runs in Phase 8, after Rocky has been stopped, so the
  first check of these pins was inside the window.

**For the fix (task 0y4, not done here):** a fill-time test that runs
`p10-requests.py` on a synthetic checked batch plan and expects the three
request files, and a Phase 0 line that does the same or compares the
embedded pins with `pins.json`, so that the refusal can never first
appear inside the window.

### R30-2: the runtime exited 0 on SIGTERM but its FUSE mount was still listed — task 2y4

After the guard's SIGTERM the receipt shows `runtime_exit` 0 and
`runtime_running_at_guard_exit` false. Phase 11 step 8's check at
13:51:30Z, about a minute later, still listed the native mount
`/dev/fuse` on `$R/runtime/mnt` (`fusefs.homelabfs`). The sheet's unmount
returned rc 0 at 13:51:33Z, the recheck printed `no-native-mount`, and the
window restore then passed.

zq3-r29's step 8 check listed the same mount after the same branch, so
this is not new with this candidate.

Not established by the run: whether a clean exit that leaves the mount
behind is expected for this runtime or a shutdown defect.

Answer from task 2y4 (code reading after the run, nothing new run on f3):
it is expected. The runtime's SIGTERM stop blocks admission and closes its
local owners; no code in it unmounts, so exit 0 always leaves the mount
([shutdown path](../../../../internal/controlledruntime/runtime.md#what-sigterm-leaves-behind-task-2y4-r30-2)).
The run agrees: the runtime's stderr was empty (no unmount error), and the
mount was still listed about a minute after the exit (no slow unmount).
Step 8's unmount is therefore a required step of every run that reached
the mount.

### R30-3: the guest's ticks are slow under bhyve — task 1y4

See [Guest tick rate](#guest-tick-rate): ratios 0.8490, 0.9484 and 0.6776
with HZ 250, periodic lapic ticks and clocksource hpet. Every guest bound
counted in jiffies ran long by the inverse of those ratios.

### R30-4: minor observations

- **`journalctl --list-boots` lists only the new boot.** After the
  return it showed one entry, boot `c714e3c6…`, first entry 13:51:58Z.
  The test-kernel boot (`98b091f0-…`) is not in the list. Not
  investigated.
- **`LSM: initializing` is missing from the test kernel's dmesg**, as in
  zq3-r29. `SELinux:  Initializing.` is present and SELinux was
  Enforcing. Recorded, not a stop.
- **The guest's `systemd-tmpfiles-clean` ran during the cases.** It
  started at guest time 900.2 s and finished at 913.7 s (about 13:46Z,
  during T3), using 2.4 s of CPU. T3 and T4 passed. The timer was not
  touched.

## The deviation: running T1 to T4 after R30-1

The sheet says of Phase 8 block 4: "If any of these lines refuses, nothing
was written and the runtime keeps serving under the guard's bounds. A
wrong argument (path, pin) may be corrected and the line rerun. A mismatch
in the evidence itself is a run finding: never hand-edit a plan or request
around it; go to Phase 11."

The refusal at 13:32:18Z was neither of the two cases the sheet names. It
was not a wrong argument on the line, and it was not a mismatch in run
evidence: it was a stale pin inside the pinned helper. The operator
judged that Phase 9 and T1 to T4 need none of the three missing files,
ran them exactly as written, stopped before T6, and went to Phase 11 at
13:50Z. The operator recorded this as a deviation at the time.

**A strict reading would have gone to Phase 11 at 13:32Z.** That would
have ended Rocky's downtime about 18 minutes earlier. It would also have
left the run without its T2 result and without the tick-rate
measurement, which were its two purposes.

Nothing was hand-made or edited to get there: the helper was not changed,
no request was written by hand, and T6, T7 and T8 were not attempted.
Whether T9 to T11 may run past an unrunnable T6 is not written in the
sheet, so the operator did not start them.

This record does not judge the decision. It is Paul's to judge. A later
sheet should say what a refusal of this third kind means.

## Lines that ran for the first time

| Line | Behaviour |
|---|---|
| Phase 0b cycle through `sh/p0b-cycle.sh` (R29-2's fix) | ran to its end in about 1 s, rc 0; swap 0 afterwards |
| Phase 1a with nothing to unload | recorded `kldstat` and the mounts, granted `p1a-unloaded`; worked as written |
| Read-only iormesh block (`sh/p0-iormesh.sh`) | ran three times, found no iormesh process, rc 0 |
| Tick rate before T1, after T4, and the join (fv4) | all three rc 0 and one line each, as written |
| Step 8 gate before the window restore (pu4) | the check listed the mount, the unmount and recheck ran, the pass was granted, the restore wrote its summary |

**Never reached, so still unrun on a real host:** T6's and T8's
`guest-lock-probe.py` lines with their status, verdict and check files
(9r4), and everything in T7 and T9 to T11.

## Final state

- **Rocky:** running, bhyve PID 20270 (lstart `Fri Dec 11 13:51:50 2026`
  UTC), boot `c714e3c6-e888-472d-b530-447be8e6562b`, stock
  `5.14.0-741.33.1.el9_9` = grub default = `saved_entry`, `next_entry`
  empty, Enforcing, `authorized_keys` `48ca9084…`, no `/.autorelabel`,
  no `hfs-xz3` entry in `/boot`. **Its boot ID, PID and start time
  changed with this run**, so the next fill's facts must be taken anew.
- **f3:**
  - `rocky` the only VM running and the only `/dev/vmm` entry;
  - swap `/dev/ada0p3` at 0 used;
  - **`fdescfs.ko` (id 25) and `fusefs.ko` (id 26) are loaded** and stay
    loaded, as the reviewed plan says. At the fill they were not, so the
    next run in this f3 boot needs Phase 1a's unload lines again;
  - no fdescfs or fusefs mount.
- **Left on f3 as evidence**, as the sheet lists: the staging prefix
  `/var/tmp/hfs-validation-xz3/zq3-r30`, the guard root
  `/var/tmp/hfs-20261211-zq3r30-fdq`, the window directory
  `/var/tmp/hfs-fdescfs-windows/zq3-r30` (with its
  `restoration-summary.json`), and the earlier runs' directories.
- **Left on Rocky:** `/root/hfs-zq3-zq3-r30-*` and
  `/var/tmp/hfs-zq3-zq3-r30` (retention records, pod rootfs and evidence),
  the kernel state journal, and the earlier runs' leftovers.
- **Not touched:** Rocky's tmpfiles timer, the hfs-test guests,
  backuprestoretest, `/opt/iormesh-*`. Nothing was forced.

## What the run proves and what it does not

**It shows:**

- On candidate `3b349df5…`, T1 to T4 pass, are correlated and are
  released on the real lab path (Rocky, virtio-9p, the real single-node
  daemon on f3).
- T2 `sync` passes with ou4's fix, and the ALL-scope release recall that
  hung in zq3-r29 completes.
- The new daemon `26d1f3a7…` qualifies under the process observer on f3.
- The guest's jiffies run slow under bhyve with the test kernel's
  periodic tick, by the measured ratios.
- Phase 0b's cycle script, Phase 1a's no-unload path and the step 8 gate
  work on the real hosts.

**It does not show:**

- **zq3 acceptance.** It is not complete.
- Anything about T6, T7, T9, T10, T11 or T8 on this candidate. They did
  not run. T6 last ran in zq3-r28, where it blocked (R28-1).
- Anything about T5, which stays deferred.
- That R29-4 cannot recur: T2 passed once.
- tv4's host fix (a process that exits while holding a view lease) on
  the lab path: no case in T1 to T4 is known to exercise it, and this
  record did not look for it in the evidence.
- Any distributed behaviour. Nothing here concerns replication, commit
  ordering, fencing or failover.

## Differences from the sheet, operator notes and gaps

- **The deviation above.**
- **Condition 3** was used as changed for zq3-r30 (above).
- **Waits.** The tool moved T1's probe line to the background after
  180 s; the operator read its result from the transcript with a bounded
  foreground wait. No step started early.
- **Workstation tooling, not the sheet.** A wrapper ran each sheet line
  in bash after sourcing `session.sh` and `vars.env`, inside a 2G
  `systemd-run --user --scope`; zsh never ran a sheet line. A laptop
  sleep inhibitor ran for the window. Laptop load was 2.1 before the run
  and 0.5 at Checklist A (operator's log).
- **Gap (fill):** R30-1.
- **Gap (sheet):** the sheet has no step that removes the operator key
  copy, and no rule for a helper refusal that is neither a wrong argument
  nor an evidence mismatch.
- **Reviewer's notes carried over from the fill** (its addendum): the
  run-log template still names loaded modules, and the session summary
  says twenty-four helpers where `hpin` lists 25.

## Next steps (not started; each needs its own review)

1. **Task 0y4:** fix R30-1 with a fill-time test, so the next fill's
   `p10-requests.py` is run before the window.
2. **A new fill** for the next run. It must take new facts (Rocky's boot,
   PID and lstart changed; f3 now has both modules loaded, so Phase 1a
   needs its unload lines again), keep the tick-rate lines, and say what
   a third kind of helper refusal means.
3. **Task 1y4:** the test kernel's tick config (R30-3). A new kernel
   means a new candidate.
4. **Task 2y4:** read the runtime's shutdown path (R30-2). Done: the
   leftover mount is intended; the next sheet words step 8 as required.
5. **The next run** then starts the matrix again and goes on to T6 to
   T11 and T8. It needs its own GO.

## Private evidence

Nothing below is published. All of it is on the workstation under
`/home/paul/tmp/claude/hfs-xz3-20261211-r30/`:

- `zq3-r30-fill/evidence/`: the operator's `RUN-LOG.md`, the transcript
  of every line (`RUN-TRANSCRIPT.txt`), every pass, marker and reading,
  the nine OBSERVEs, the four correlation records
  (`corr-credentials.json` and so on), the recall histories, the three
  tick-rate files, the guest dmesg, and the two archives
  `f3-evidence.tar` and `f3-window-evidence.tar`.
- `zq3-r30-fill/ctrl-run/`: the controller's state and each case's
  `stdout.log` and `stderr.log` for probe and release. **The probe
  `stdout.log` files hold the release tokens** and are not published in
  any form; this README quotes only counts, call names, errno values and
  times from them.
- `zq3-r30-fill/bootstrap-run/`: the bootstrap driver's output.
- `zq3-r30-runday-20261211/`: the run-day comparison facts, outside
  `$E` as the sheet requires.
- `zq3-r30-fill/sh/` and `zq3-r30-fill/scratch/`: the pinned helpers and
  the fill-time scripts that R30-1's reading used.

No key material, token, signature or host key is in this README. Hashes
are shortened as in earlier records, except identifiers that earlier
records also give in full (boot IDs, the volume ID).
