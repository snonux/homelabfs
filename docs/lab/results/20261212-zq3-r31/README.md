# zq3-r31: T1 passed; T2 `sync` failed on a VIEW_ACK that the host could not answer (R31-1), so T3 to T11 did not run; the guest tick rate is now 1.0000; Rocky restored (2026-12-12)

Run sheet: [filled plan](../20261211-zq3-r31-filled-plan/run-sheet.md)
(fill and run-day update on `main` `d6cd8e3`; tools snapshot and pin
commit `6302d38`).
Candidate: the r31 rebuild `b30c2d27…` from `main` `bf7cfd2` (guest
kernel `6.1.190-hfs-xz3` with the one-shot tick, GNU build ID
`feefd6ba…`; daemon `26d1f3a7…`, zq3-r30's bytes; exporter `4be8a0b9…`
reused; [candidate evidence](../../../../tools/integration/artifacts/evidence/xz3-20261211-r31/README.md)).
Legacy family mode: nothing in the fill set `LiveFamilies`, and the
candidate has neither qx4 nor its N3 fix.
Earlier run: [zq3-r30](../20261211-zq3-r30/README.md).

Times are UTC. **Only this README is published**, as in zq3-r25 to zq3-r30.
Everything else stays private on the workstation (see
[Private evidence](#private-evidence)).

**zq3 is not complete.** T1 `credentials` passed, was accepted by the
correlator and released. T2 `sync` failed (R31-1). As the sheet requires,
the matrix stopped there: T3, T4, T6, T7, T9, T10, T11 and T8 did not run
on this candidate. T5 `mapped-pressure` stays deferred.

## Outcome

- **T2 `sync` failed.** Its `msync(MS_SYNC)` got EPROTO (71) after 7.2 s.
  The run's only ALL-scope recall stayed OPEN at WAIT_DRAINED, and both
  guest sessions blocked on `uncertain control result on VIEW_ACK (-71),
  exporter ERROR 1`. The controller refused the case as
  `dispatching-uncertain` ("missing complete guest terminal; remote state
  uncertain"). The payload stays in the 9p volume. See
  [T2 in detail](#t2-sync-in-detail) and [R31-1](#r31-1-t2-failed-on-a-view_ack-the-host-answered-with-an-error).
- **What the host did (read from the evidence and the code after the
  run).** The transport ledger holds the first refused VIEW_ACK: m1's
  DRAINED, class `UNCLASSIFIED:*fmt.wrapError`. The code points to a
  failed guest phase probe as the only live source of that class, and
  any probe failure fences the guest admission for good. After it, m0's
  DRAINED and every view poll and query got `UNAVAILABLE`. A blocked cell reaches the guest as
  ERROR INVALID (1), which the guest maps to -EPROTO. Why the probe
  failed is not recorded: the runtime throws its stderr away.
- **T1 passed:** probe 193.5 s, 27 replies with errno 0, correlated
  (`99710441…`), released in 176.4 s.
- **The guest tick rate is fixed.** The one-shot tick kernel measured
  1.0000 before T1, 1.0001 in Phase 11 and 1.0000 over the 725.8 s
  between them, all `verdict=ok`. zq3-r30's periodic kernel measured
  0.8490, 0.9484 and 0.6776. The workstation clock agrees with the
  guest's: 695.661 s against 695.791 s.
- **Rocky was down for 16 min 45 s**, from the ACPI stop at 06:11:42Z to
  the bhyve start at 06:28:27Z. It is back on its stock kernel
  `5.14.0-741.33.1.el9_9` (bhyve PID 9454, boot
  `bdc47857-cc9f-461b-bbd6-2d2bc866929d`), Enforcing. SSH answered at
  06:28:48Z. No relabel reboot occurred. U2 removed the test kernel.
- **No sheet line was changed, skipped or retried** beyond the lines the
  sheet marks conditional. The operator recorded four small deviations
  ([below](#deviations-operator)).

## Authority and Paul's GO

Paul gave the GO for zq3-r31 on 2026-12-11 at 21:19 UTC, after the fill
review (typed "GO for the run. tand all what you recommend."; relayed by
the orchestrator and recorded in the
[fill README's run-day update](../20261211-zq3-r31-filled-plan/README.md#run-day-update)).
It covers the reviewed sheet and candidate `b30c2d27…`, with four
answers:

- **(a) The rule for a pinned helper that refuses inside the window:
  confirmed.** It was not needed: no helper refused (the run log's
  "Helper refusal inside the window: none").
- **(b) GO condition 3, the memory rule: confirmed and extended to the
  swap-skip path.** A Phase 5 re-estimate short of the bar stops nothing
  after either Phase 0b path; Phase 6 stays the hard gate. It was not
  needed: Phase 0b took the skip path, and both Phase 5 estimates reached
  the bar ([Memory](#memory)).
- **(c) A fresh review of the run-day update: done.** The reviewer
  answered OK FOR THE RUN with no blocker (orchestrator's relay). dnf was
  still at #78, so no pin changed.
- **(d) The candidate as built (`b30c2d27…`): used.**

The GO was used at run-day step 6, after the second Phase 0 (its last block ended at 06:04:51Z),
and was not asked again.

Before the first step `origin/main` was `d6cd8e3`. The private
`run-sheet.md`, `pins.json` and `README.md` were byte-identical to the
published ones (`cmp` at 06:01Z). The drift check from `6302d38` to
`d6cd8e3` over the sheet's paths listed docs, tests, test data and one
comment-only hunk in `tools/lab/retained9p/controller.py` (tx4).
Outside the sheet's paths `main` also carries qx4, 6y4, 8y4, sx4 and tx4
source; the candidate does not contain them (it is built from
`bf7cfd2`).

Also met: Rocky's `systemd-tmpfiles-clean` timer was not touched, no host
key was accepted, the backuprestoretest VM and the hfs-test guests were
not touched, and nothing was forced.

**The operator key.** The orchestrator placed the key copy at 06:00:41Z
(a time relayed by the orchestrator and written into the run log; no
transcript block records the placement),
after the GO. The operator's log records only a `stat` of it (mode 600)
and both bootstrap signatures as signed through `sign_watch.py`. Phase 12
block 3, new in this sheet, removed it at 06:29:16Z (`rm` rc 0; the
directory listing shows no key file). This record did not open the key
directory.

**iormesh.** The iormesh session (iormesh-fb, relayed by the
orchestrator) agreed not to use f3's bhyve, Rocky, fusefs, fdescfs or swap
from 06:00 to 21:25 UTC. The repository's `rocky-iormesh-check.sh` ran
three times (Rocky's `date` in its output: 06:03:50Z, 06:04:49Z and
06:11:00Z), each rc 0 with
`iormesh-check: clean`. Telling the iormesh session that Rocky is back was
left to the orchestrator; the evidence holds no record of that message.

## Timeline

Times of run steps come from RUN-TRANSCRIPT.txt: each row runs from the
first block's `### <start>` line to the last block's `### end <end>` line.
RUN-LOG.md write times are later and are not used for those rows. The
pre-run checks and run-day steps 1, 3 and 4 have no shell block of their
own; their times are RUN-LOG.md entry times.

| UTC | Step | Result |
|---|---|---|
| 06:03:15 | Pre-run checks | `origin/main` `d6cd8e3`; sheet, pins and README identical to the published copies; drift tests, docs and one comment |
| 06:03:20 | Run-day step 1 | stamp 2026-12-12, dnf newest #78 (from the 23:10:04Z run-day facts; Phase 1 checks both again) |
| 06:03:18 to 06:03:53 | Run-day step 2 (Phase 0) | all lines passed; `fill-helper-pins.py check` 24 helpers, 4 pins, 0 findings; `requests` pass with the three request names; iormesh check clean |
| 06:04:15 | Run-day steps 3 and 4 | the 23:10:04Z read-only facts show no difference; nothing to update |
| 06:04:27 to 06:04:51 | Run-day step 5 (Phase 0 again) | all lines passed again |
| 06:05:00 | Run-day step 6 | Paul's GO used |
| 06:05:00 to 06:05:25 | Phase 0b | skip path: 1 swap device, 0 KiB used; cycle not run |
| 06:05:32 to 06:06:10 | Phase 1 | all checks passed; memgate `mem-ok` |
| 06:06:23 to 06:06:36 | Phase 1a | `fusefs.ko` (26) and `fdescfs.ko` (25) unloaded; `p1a-unloaded` granted |
| 06:06:44 to 06:06:56 | Phase 2 | 17 hashes passed; staging prefix and guard root absent before |
| 06:07:03 to 06:08:26 | Phase 3 | test kernel entry installed, stock stays default; pod manifest `add5bdcc…` (as expected); pod build 82 entries |
| 06:08:37 to 06:10:10 | Phase 4 | window plan `1f45fc5a…`; unsupported-before PASS; daemon `26d1f3a7…` qualified; window set up; `fdescfs.ko` id 26 and `fusefs.ko` id 27 loaded; observer enrolled |
| 06:10:22 to 06:11:34 | Phase 5 | estimate +354,006,648 B; drained once; re-estimate +481,678,464 B; Checklist A passed; `select`; Checklist B passed |
| 06:11:42 | **Window opens:** `stop-rocky` | ACPI shutdown; `Stopped`, rc 0 at 06:11:46Z |
| 06:11:55 to 06:11:56 | Phase 5, after the stop | `p5-stopped` granted |
| 06:12:04 to 06:12:19 | Phases 6 and 7 | hard gate passed (+417,359,664 B); host set up; volume initialised |
| 06:12:26 to 06:14:09 | Phase 8 | launch line 06:12:33Z, driver launch 06:12:34Z; READY 06:13:09Z, 35 s after launch; batch plan `78e6c2ab…`; requests written |
| 06:14:17 to 06:15:05 | Phase 9 | budget GO; OBSERVE sequence 3 passed; 2 mounts with `hfs_fdattr`; Enforcing; tick rate before T1: 1.0000 |
| 06:15:36 to 06:22:20 | **T1 `credentials`: PASS** | probe 193.5 s; correlator accepted (`99710441…`); release 176.4 s |
| 06:22:20 to 06:23:59 | **T2 `sync`: FAILED** | `MS_SYNC` errno 71 at about 06:23:58Z; `dispatching-uncertain` (R31-1) |
| 06:24:27 to 06:24:56 | Case-failure blocks 2 and 2b | failure OBSERVE (sequence 7), live and after owner snapshots, fence record |
| 06:25:11 to 06:28:16 | Phase 11 | guard SIGTERM 06:25:18Z; archives complete; tick rate 1.0001 and join 1.0000; guest unmounts rc 0; poweroff 06:27:39Z; host cleanup; step 8 unmount; window restored |
| 06:28:25 to 06:28:26 | Phase 12: `start-rocky` | bhyve start 06:28:27Z; SSH at 06:28:48Z; `--expect stock` ok |
| 06:28:32 to 06:29:16 | Phase 12, rest | `rockywait` to 06:28:48Z; U2 kernel removal; final state checks; key copy removed 06:29:16Z |
| 06:29:16 | **Window closed** | |
| 06:29:23 | After the window (not a sheet line) | read-only f3 swap and `/var/log/messages` pkg/restart check |

## Results by phase

**Run-day facts.** The orchestrator took read-only facts at 23:10:04Z on
2026-12-11, after Rocky's nightly dnf run, and found no difference from
the fill apart from times, memory, disk, process fields and the PIDs of
f3 services that restarted after an f3 `pkg upgrade` at 22:15:16Z (R31-5).
Phase 1 checked the same facts again at 06:06Z.

**Phase 0.** Every line passed, both times. This was the first real run
of the 0y4 lines (`fill-helper-pins.py check` and `requests`) and of the
repository's `rocky-iormesh-check.sh` against Rocky. The iormesh check
read 141 and 142 processes, found no iormesh directory or process, and
counted 12 eBPF programs, all systemd's (15 at the fill's facts). It
recorded one process in another network namespace (PID 771), not judged.

**Phase 0b.** The pre-check found one swap device with 0 KiB used and
10,275,307,520 B free against 1,073,741,824 B needed, `rocky` the only
running VM. So `p0b-skip` was granted and the cycle line and its rc line
were skipped, as the skip line says. Swap stayed at 0 used.

**Phase 1.** All checks passed. f3 boot `1796721150` unchanged; `rocky`
`Running (20270)`, lstart `Fri Dec 11 13:51:50 2026`; every other VM
`Stopped`; `/dev/vmm` holds only `rocky`; `fusefs.ko` (id 26) and
`fdescfs.ko` (id 25) loaded with no fuse or fdesc mount, as the facts
said. Rocky: boot `c714e3c6-e888-472d-b530-447be8e6562b`, running kernel
= grub default = `saved_entry` = `5.14.0-741.33.1.el9_9`, `next_entry`
empty, Enforcing, `authorized_keys` `48ca9084…`, python3.9 `f52d9acc…`,
pod runtime unchanged, dnf newest #78 with stamp 2026-12-12. Memgate
reading 1 was `mem-ok`.

**Phase 1a.** Both modules were unloaded behind `p1ok`. The `kldunload`
lines print nothing and no rc; the `kldstat` taken afterwards listed ids
1 to 24 with neither module, so `p1a-unloaded` was granted. All three
`p1ok` lines printed GO; the third one, before the grant, was new in this
sheet.

**Phases 2 and 3.** Phase 2 staged the candidate on f3 (17 hashes). Phase
3 installed the boot entry
`b26c0ac534534d7fb81b3e0698558bc3-6.1.190-hfs-xz3` on Rocky with the stock
kernel kept as default. The pod manifest was `add5bdcc…`, zq3-r30's, as
the fill expected.

**Phase 4.** The five f3 library hashes equal the facts. The window plan
`1f45fc5a…` was uploaded (plan expiry 07:03:47Z). The unsupported-before
test passed. Step 1a qualified the daemon `26d1f3a7…` under the process
observer again (uid and gid 0, stderr empty). The window was set up and
qualified; the descriptor record shows fdescfs supported. The window
loaded `fdescfs.ko` as id 26 and `fusefs.ko` as id 27. The observer key
was enrolled on Rocky (`48ca9084…` to `2d00534e…`). Memgate `mem-ok`.

**Phase 5.** See [Memory](#memory). `select` set `next_entry` to the test
kernel entry; Checklists A and B passed.

**Phases 6 and 7.** `stop-rocky` sent the ACPI shutdown at 06:11:42Z;
Rocky was `Stopped` with rc 0 at 06:11:46Z. Swap 0, all VMs stopped, no
vmm; the bar passed. The volume `6b2e977a-33d6-4f99-8626-9f3644527cbe` is
new (`status` `initialised`).

**Phase 8.** The driver launched at 06:12:34Z (guard end 07:12:34Z).
READY came at 06:13:09Z on guest boot
`55acc4a3-7571-4d0e-b73f-3103637da61c`; the operator polled the bootstrap
log for it. The batch plan `78e6c2ab…` holds the four cases with
`mapped-pressure` deferred (mount ids 404 and 456). The six tick and
clock files were absent before, as the new check requires.
`p10-requests.py` wrote `lock-m0.json`, `lock-m1-t8.json` and
`pod-request.json` this time; nothing used them.

**Phase 9.** Budget GO with 3,496 s left. OBSERVE sequence 3 passed: both
domains REOPENED at fence 1, no claim open. Both mounts were `9p` with
`rw,cache=mmap,hfs_fdattr,msize=65536,trans=virtio,version=9P2000.L.hfs1.4`.
SELinux was Enforcing, with no hfs block line. The `LSM: initializing`
line was missing again (R31-4). The first tick-rate line read 1.0000.

**Case failure, blocks 2 and 2b.** See [T2 in detail](#t2-sync-in-detail).
The live owner snapshot (4,915,200 B) and the after snapshot (complete, no
retry) were taken; the runtime's stderr was empty; `p11-fence.py` reported
`fenced` false.

**Phase 11.**

- **Guard:** exactly one root guard (PID 3502), sent one SIGTERM at
  06:25:18Z. The check right after the kill, also 06:25:18Z, still listed
  the guard; it was gone at the first 10 s recheck, 06:25:34Z. No
  `stop-uncertain.json` (an extra read-only check).
- **Receipt:** `runtime_exit` 0, `runtime_running_at_guard_exit` false,
  the exporter (PID 3513) alive at exit, guard time 765.3 s. Peaks:
  exporter RSS 278,740,992 B, runtime RSS 43,823,104 B, disk
  28,201,984 B.
- **Archives:** `f3-evidence.tar` complete (53 members, 5,918,720 B) and
  `f3-window-evidence.tar` complete (18 members), with no retry.
- **Fence record:** `fenced` false, no transport.db failure row, runtime
  stderr empty (R31-2).
- **Recalls:** 10 in all, every one `RELEASE/VIEW_RELEASE`: 9 DOMAIN
  recalls COMPLETED with `max_blocked` 0, and the ALL-scope recall
  `e38fc79f` OPEN at WAIT_DRAINED (R31-1). 113 advances, 18
  self-admissions.
- **Tick rate:** the second line read 1.0001, the join 1.0000
  ([Guest tick rate](#guest-tick-rate-and-clocks)).
- **Guest block lines before the unmount:** only the four lines at guest
  time 677.5 s (R31-1). No `-112` or ERROR 5 line: the host stop added
  none, because both sessions were already blocked.
- **Guest unmounts:** m0 and m1 each returned rc 0 in 0 s; the mount count
  went to 0; no new block line after them.
- **Observer removal:** `restored_pre_run` true (`48ca9084…`).
- **Guest state before poweroff:** `next_entry` empty; `ausearch` found no
  AVC; dmesg 452 lines (the file has 455: 3 are ssh post-quantum warnings
  captured by `2>&1`); the tmpfiles journal had no entries this boot.
- **Poweroff:** 06:27:39Z; the child was gone after 2 tries, at 06:27:50Z.
- **Host cleanup with `--child-pid 3513`:** tap and vmm destroyed, no
  nmdm, the original UEFI vars file unchanged (`f14ad925…`), the copy kept.
- **Step 8:** the check listed the native FUSE mount (expected since
  2y4), the unmount returned rc 0, the recheck printed `no-native-mount`
  and `p11-unmounted` was granted.
- **Window restore:** `restoration-summary.json` has `mount_restored`
  true and `module_retained_by_reviewed_plan` true (`fusefs.ko` id 27).

**Phase 12.** `start-rocky` at 06:28:26Z; vm-bhyve logged one start (run
1). SSH answered at try 2, 06:28:48Z. `--expect stock` ok: running
`5.14.0-741.33.1.el9_9` = default = `saved_entry`, `next_entry` empty, new
boot `bdc47857-cc9f-461b-bbd6-2d2bc866929d`, Enforcing, key `48ca9084…`,
no `/.autorelabel`, one boot in `journalctl --list-boots`. New bhyve PID
9454, lstart `Sat Dec 12 06:28:27 2026` UTC. U2 removed the test kernel
(the four `/boot` files, `/etc/homelabfs/installed-admission-v1.json` and
`/lib/modules/6.1.190-hfs-xz3`; none kept). On f3 Rocky is the only
running VM and the only `/dev/vmm` entry; iom1 to iom3, freebsd and
hfs-test0 to hfs-test2 are `Stopped`; no fdescfs or fusefs mount; zroot
ONLINE; swap 0 used.

## Cases

| Case | Result | Probe | Release | Correlation record | Admission |
|---|---|---|---|---|---|
| T1 `credentials` | **pass**, correlated, released | 193.5 s, 27 replies, errno 0 | 176.4 s, 9 replies, errno 0 | `99710441…` | 7,843 ms (release 19,499 ms) |
| T2 `sync` | **FAILED**, `dispatching-uncertain` (R31-1) | 22 replies (21 errno 0, `MS_SYNC` errno 71), then PermissionError (13); no terminal line | not run | none | 8,593 ms |
| T3 `metadata`, T4 `namespace` | **not run** (the matrix stops at a failed case) | | | | |
| T5 `mapped-pressure` | deferred, unrun | | | | |
| T6, T7, T9, T10, T11, T8 | **not run** | | | | |

For T1 the baseline OBSERVE (sequence 4) had no recall in flight, and the
retained OBSERVE (sequence 5) was ready at the first try, with the applied
sequence moved from 0 to 74 and not moving during the wait. In T1's probe
and release logs no deadline was hit, `etimedout` is false and
`identity_checked` is true. The release admission's largest gap was
9,600.6 ms (`open-root[0]` to `stat-root[0]`). During T1's probe three
DOMAIN recalls ran (06:16:27Z, 06:17:25Z, 06:18:05Z) and three more during
its release; all COMPLETED.

The five OBSERVEs took at most 0.665 s net (median 0.583 s), under the
2.4 s bound. That figure is evidence only. The controller's final status
has `syscall_batch_success` false and `zq3_acceptance_complete` false.

### T2 `sync` in detail

The baseline OBSERVE (sequence 6) was SERVING with no recall in flight.
Admission took 8,593 ms. The guest then ran 22 calls (guest times; the
mapping to UTC below uses the two clock pairs and is good to about
0.3 s):

| Calls | Time per call |
|---|---|
| `mkdir-exclusive`, `open-leaf` | 4.2 s, 7.7 s |
| three rounds of `create-exclusive`, `pwrite`, `fdatasync`, `fsync`, `pread` | create 3.4 to 6.0 s; the second `pwrite` 8.0 s (during the DOMAIN recall `81bfae4b` at 06:23:16Z); the others 0.8 to 2.4 s |
| `directory-fsync` | 2.2 s |
| `create-exclusive`, `ftruncate`, `mmap` | 5.4 s, 0.7 s, 2.1 s |
| **`MS_SYNC`** | **7.2 s, errno 71 (EPROTO)** |

`MS_SYNC` started at guest time 670.56 s (about 06:23:51.4Z). At
06:23:52.0Z the controller started recall `e38fc79f`, `RELEASE/VIEW_RELEASE`
with scope ALL; its history names domain `fc575e67` (m1). It was the run's
only ALL-scope recall; the nine DOMAIN recalls before it had completed. It
went through RECALL (3.45 s), DRAIN (0.60 s) and INSTALL_DRAIN (0.82 s)
with 4 ACKs (each session's STOPPED and INSTALLED_DRAIN) and reached
WAIT_DRAINED at about 06:23:56.9Z. It never left it.

At guest time 677.53 s (about 06:23:58.3Z) m0's session `8f8a9ac1`, and
55 ms later m1's session `fc575e67`, logged:

```text
9p-hfs: session … blocked by uncertain control result on VIEW_ACK (-71), exporter ERROR 1; later operations on this mount fail with EACCES or EHOSTDOWN
9p-hfs: session … view control worker stopped, error -71, exporter ERROR 1, at DRAINED (event INSTALL_DRAIN, ack DRAINED, host status -, view phase DRAINED, recall e38fc79f-3f4f-4485-9fe6-686fe8fee72d); later operations on this mount fail
```

So each session's DRAINED ACK got an error instead of a reply (`host
status -`). `MS_SYNC` returned EPROTO 0.2 s later. guest.py then hit
PermissionError (13) on the blocked mount, emitted its `failure` line,
and raised a second PermissionError from `os.close` of a root descriptor
in its `finally` block (traceback lines 1320 and 1340 of the pinned
`guest.py`, `e436ae72…`), so its `terminal` line was never written. That
is why the controller refused with "missing complete guest terminal;
remote state uncertain".

The failure OBSERVE (sequence 7) showed the service still SERVING, applied
sequence 139 through 178, both domains at INSTALLED_DRAIN (fence 9 for m1,
2 for m0), the controller with 1 lease, 4 tickets and a recall in flight,
and `admissions[0]` with `refresh_error` UNAVAILABLE and `fenced` true
(R31-2). No claim was open: m0 had allocated and retired 36, m1 340 and
338. The guest log has no QUERY timeout, no `-110`, no ETIMEDOUT and no
DRAIN_WRITE block line in the whole run.

**What this shows and what it does not.** T2 failed at the same step as in
zq3-r29 (`msync` behind an ALL-scope recall), but by another route: in
zq3-r29 the recall stayed in DRAIN and the guest timed out (R29-4); here
the recall reached WAIT_DRAINED and the host refused both DRAINED ACKs.
zq3-r30 passed the same step once on the periodic kernel. One failure and
one pass do not say how often each happens.

## Memory

| Check | Result |
|---|---|
| Phase 0b pre-check | 10,275,307,520 B free against 1,073,741,824 B needed; 0 KiB of swap in use; skip path |
| Phase 1 memgate | `mem-ok`: free margin +2,246,448 pages, sum margin +2,722,175 pages |
| Phase 4 memgate | `mem-ok`: free margin +2,231,579 pages, sum margin +2,685,053 pages |
| Phase 5 estimate (before the drain) | **+354,006,648 B**, `short_of_bar` false, drain recommended (laundry 4,224 pages) |
| Phase 5 drain (once) | free 2,489,708 to 2,522,176 pages; wired 884,882 to 853,655 pages; UMA free 262,265,942 to 135,320,630 B |
| Phase 5 re-estimate | **+481,678,464 B**, `short_of_bar` false |
| Phase 6 bar (hard gate) | **+417,359,664 B** (reclaimable 15,181,309,744 B against the bar 14,763,950,080 B) |
| Guard peaks | exporter RSS 279 MB, runtime RSS 44 MB, disk 28 MB |

With no swap to page back in, the laundry queue held only 4,224 pages, and
the Phase 5 estimate reached the bar on its own (zq3-r30: −790,573,800 B
after the swap cycle). So GO answer (b) was not used. Swap was at 0 used
in Phases 1, 5, 6 and 12. The guard's receipt has no breach other than the
operator's SIGTERM.

## Guest tick rate and clocks

Measured with `tools/lab/guest-tick-rate.sh` (fv4), `source=times`, 30 s
samples. The kernel line reads `CONFIG_TICK_ONESHOT=y CONFIG_HZ_PERIODIC=n
CONFIG_NO_HZ_IDLE=y CONFIG_HIGH_RES_TIMERS=y CONFIG_HZ=250`. The
clocksource was `hpet`. Every CPU's tick device was `lapic` in `mode=1`
with `handler=hrtimer_interrupt`, the broadcast device `pit` with
`tick_handle_oneshot_broadcast`, and every CPU had `hres_active=1` and
`nohz_mode=2`. That is the expected one-shot state (1y4).

| Sample | Interval | Jiffies | Ticks per second | Ratio | Verdict |
|---|---|---|---|---|---|
| Before T1 (after READY, idle) | 30.061 s | 7,515 | 249.995 | **1.0000** | ok |
| Phase 11 step 1c (after T2's failure) | 30.038 s | 7,510 | 250.017 | **1.0001** | ok |
| Join: before T1 to Phase 11 (T1 and T2 between them) | 725.829 s | 181,460 | 250.004 | **1.0000** | ok |

zq3-r30's periodic kernel measured 0.8490, 0.9484 and 0.6776 on the same
host with the same lines. The difference is the kernel config of the r31
build (`feefd6ba…`), which computes jiffies from the clocksource. On a
one-shot kernel `cpu0_ticks_per_s` and `loc0_per_s` no longer follow the
jiffies (230.0 and 110.6, then 249.4 and 21.6), as expected: an idle CPU
stops its tick.

The second line ran in Phase 11 step 1c, because the matrix stopped
before the place after T4 where the sheet puts it. So the join covers T1
and T2, not T1 to T4.

**The clock check.** The ratio compares jiffies with the guest's own
clock, so the sheet pairs it with the workstation clock:

| | Workstation (`date +%s.%N` before the line) | Guest (`t0_ns` of the line) |
|---|---|---|
| Before T1 | 1797056074.882 | 114.084 s |
| Phase 11 step 1c (`tick-wall-after-t5-p11.txt`) | 1797056770.543 | 809.874 s |
| Difference | **695.661 s** | **695.791 s** |

They agree to 0.13 s over 11.6 minutes, which is within the ssh start
delay of the two lines. So the guest's `hpet` clock kept the workstation's
time. `tick-wall-after-t5-p10.txt` was correctly not written, because the
T4 block never ran.

**OBSERVE timing** (984, evidence only): ssh-noop median 0.199 s over
three samples; five OBSERVEs, net median 0.583 s, max 0.665 s.

## Findings

### R31-1: T2 failed on a VIEW_ACK the host answered with an error

**What happened** (verified against the evidence). See
[T2 in detail](#t2-sync-in-detail). The ALL-scope recall `e38fc79f`
reached WAIT_DRAINED; both sessions' DRAINED ACKs got an error, both
sessions blocked with `-71, exporter ERROR 1`, and `MS_SYNC` got EPROTO.
The recall stays OPEN at WAIT_DRAINED with 4 ACKs.

**Root-cause reading** (after the run, from the guest logs, the owner
snapshot and the candidate's source at `bf7cfd2`; nothing was rerun and
nothing is fixed here):

- **Verified: the host's transport ledger names the refused cells.** The
  after snapshot's `transport/transport.db`, read with a read-only bbolt
  reader on a copy, has six cells with `JobPhase` `blocked`, in this
  order: cell 8888, m1's `VIEW_ACK`, class `UNCLASSIFIED:*fmt.wrapError`;
  cell 8901, m0's `VIEW_ACK`, class `UNAVAILABLE`; then two `VIEW_POLL`
  and two `VIEW_QUERY` cells, all `UNAVAILABLE`. Every other cell
  responded. The order comes from the cell numbers; the ledger records no
  times.
- **Verified: why the guest saw -71 and ERROR 1 for both.** A cell whose
  Execute fails with anything but a retryable WouldBlock or NoSpace
  becomes `blocked`, and `Transport.Read` answers a blocked cell with
  `fsapi.IO`, whatever its class (`internal/guestbridge/endpoint.go`,
  `recordExecuteFailure` and `Read`). The exporter maps EIO to ERROR
  INVALID (1) (`_error_reason` in `tools/integration/lib9p/src/hfs9p.c`),
  and the guest maps INVALID to -EPROTO (patch 0002, `HFS_ERROR_INVALID`).
  So the guest cannot tell the m0 cell's `UNAVAILABLE` from m1's first
  failure: both arrive as ERROR 1.
- **Read from the code (strongly supported, not proven): the first cell
  failed in the guest phase probe.** The class is the Go type of the error
  when its chain holds no `fsapi` errno (`blockedErrorClass`). The view
  controller's own VIEW_ACK refusals (`viewcontrol` `acknowledge` and
  `ackRefusal`) are `fsapi` errnos or `guestbridge.Final` wraps of them.
  `FinalError` has an `Unwrap`, so a `Final` around an `fsapi` errno shows
  as that errno's class, not as `UNCLASSIFIED`. None of them yields
  `UNCLASSIFIED:*fmt.wrapError`. On a
  live VIEW_ACK the remaining source is the verification step before the
  controller: `Producer.Prepare` (`internal/controlledruntime/producer.go`)
  refreshes the guest admission for a VIEW_ACK whose bytes no recent probe
  recorded, and `GuestObserver.runProbe` (`guest_observer.go`) returns
  `fmt.Errorf("installed guest observation: %w", err)` when the SSH probe
  command fails. A search of the candidate's non-test Go code in
  `guestbridge`, `viewcontrol`, `controlledruntime` and
  `controlledvalidation` found no other wrap of a non-`fsapi` error that a
  live VIEW_ACK reaches, apart from a failed `/dev/fd` check in the same
  function (fdescfs stayed mounted). bbolt has such wraps only for a failed
  file stat or a failed mmap whose rollback also fails, and those would
  not fence the admission, which the failure OBSERVE shows fenced.
- **Verified: one probe failure fences the admission for good, and that
  explains the rest.** `Admission.commit` sets `fenced` on any probe error,
  and from then on `refreshSince` and `check` answer `fsapi.Unavailable`
  ("Any failure … fences the admission permanently"). That is m0's
  `UNAVAILABLE` VIEW_ACK, the `UNAVAILABLE` polls and queries, and the
  failure OBSERVE's `refresh_error` UNAVAILABLE with `fenced` true. The
  failure OBSERVE's installed observation still shows both domains at
  INSTALLED_DRAIN: the DRAINED phase that the guest had published (`view
  phase DRAINED`) was never measured.
- **Verified only if a probe failed (the point above): that probe was
  fast.** The timing itself is verified: the failure fell between the
  start of INSTALL_DRAIN (about 06:23:56.1Z, when the first DRAINED could
  be sent) and the guest's block (about 06:23:58.3Z). So if the first cell
  failed in a probe, that probe ended within about 2.3 s, which rules out
  the probe's 10 s timeout and its 8 s alarm. Whether a probe failed at
  all is itself strongly supported, not proven.
- **Hypothesis: why the probe failed.** The runtime sends the probe's
  stderr to `io.Discard` and keeps only the error type, so the cause is not
  in the evidence. Candidates: (a) the guest-side probe raised and exited
  non-zero. `probe/installed.py` raises `unstable observation` when
  `/sys/kernel/homelabfs/admission_v1` differs between its two reads. In an
  ALL-scope recall both domains publish their phases at about the same
  time (here both sessions were at DRAINED within 55 ms), unlike the DOMAIN
  recalls, where the other domain stands still. This is the leading
  candidate, but the window between the two reads is short. (b) `ssh`
  itself failed (exit 255). Nothing in the evidence decides between them.
- **Verified: the guest tool turned the block into "uncertain".** guest.py
  closes its root descriptors in `finally` before it writes its terminal
  line; on the blocked mount that close raised EACCES, so no terminal was
  written.

**Changes merged on `main` since `bf7cfd2`** (checked against the diff
`bf7cfd2..origin/main`): none touches `guest_observer.go`, `producer.go`,
`probe/installed.py`, `endpoint.go`, the guest patches or the exporter.

| Change | Addresses R31-1? | Evidence |
|---|---|---|
| qx4 / N3 `mergeExited` | **no** | live-mode family retirement and the provider's exit read (`controlledvalidation/ledger.go`, `viewcontrol/family_retirement.go`); this run was legacy mode, and the failing path is the guest admission probe |
| 6y4 (ErrFamilyBound final, the guest gets -EPROTO) | **no** | only the family-bound refusal of a new ticket (`family_bound.go`); it wraps `fsapi.NoSpace` and would show as that errno's class, not `UNCLASSIFIED:*fmt.wrapError`, and it refuses ticket admission, not a VIEW_ACK |
| 8y4 (`admitMapping` answers Unavailable when the transport is closed) | **no** | mapped (minor 4) admission only (`guestbridge/mapping.go`); the transport here was open and had no failure row |
| sx4 | **no** | docs and specs only |
| tx4 | **no** | the zq3 spec signs `LiveFamilies` 92, plus a comment in `controller.py`; it changes the family mode of the next candidate, not the probe |
| 5y4 (vv4 S3 and S4 past the bound in the guest harness) | **no** | guest harness tests and docs only (`tools/integration/linux9p/tests/controlled_received/`, `tools/integration/linux9p/README.md`, `README.md`) |
| ay4 (legacy-mode smoke at the zq3 spec bounds) | **no** | `viewcontrol` tests only (`read_open_test.go`, `recycling_test.go`, `zq3_bounds_test.go`) |

**Follow-up:** R31-1 is filed as two tasks. **by4:** diagnostics (record
the probe's exit status and stderr), a retry in `probe/installed.py` so a
transient unstable read is not taken as an identity change, and a
guest.py terminal line after a failed close; the fail-closed rule is
kept. **cy4:** parked for Paul: whether a probe that did not run should
still fence the admission permanently.

### R31-2: the failure OBSERVE says `fenced` true, `p11-fence.py` says `fenced` false

The failure OBSERVE (sequence 7) shows `admissions[0]` with `refresh_error`
UNAVAILABLE and `fenced` true, while the service reports SERVING.
`p11-fence.py` reports `fenced` false, with no transport.db failure row and
an empty runtime stderr.

**Reading (verified in the code): they are two different fences, and the
first follows from R31-1.** The OBSERVE's `fenced` is the guest
admission's flag (`Admission.fenced`), which the failed probe set.
`p11-fence.py` reads the transport fence: a failure row in `transport.db`,
written when the transport itself fails. The transport never failed. It
answered each refused cell as blocked and kept serving, so there is no row
and the service stays SERVING. Nothing disagrees; the sheet's fence line
just does not look at the admission.

### R31-3: two expected guest lines before the block, during T1's release

At guest time 548.98 s (about 06:21:49.8Z) session `fc575e67` logged
`observation VIEW_ACQUIRE advance not adopted (view left LIVE since the
capture); releasing that lease and acquiring again with advance`, the line
3q4 and 5q4 expect. At 554.40 s it logged `VIEW_ACQUIRE GRANTED at fence 8
is not current (mount fence 7, view LIVE); querying again once the view
settles` (2f4's path). Both fall in T1's release, around the DOMAIN recall
`93d5970e` (06:21:50.2Z to 06:21:55.7Z). No `EXPECTED_TARGET` recall
followed, so this is not R27-2. T1's release passed. The other `9p-hfs:`
lines before the block are four `observation re-check failed (view moved
past the granted lease)` lines (289.8 s, 404.5 s, 514.0 s and 548.98 s)
and one `attribute re-check failed (recall completed at the same target);
re-stamped` (331.4 s), all of session `fc575e67`: retries that
succeeded. Recorded for R31-1's analysis; no sign that they caused it.

### R31-4: the Phase 9 `LSM: initializing` check cannot match this kernel

Phase 9's dmesg had no `LSM: initializing` line, as in zq3-r29 and
zq3-r30. **Explained after the run.** The full dmesg saved in Phase 11 has
`[0.260173] LSM: Security Framework initializing` (zq3-r30's has it too, at
0.256720 s). In the pinned Linux 6.1.190 source (`security/security.c`)
that is the line printed at every boot; `initializing <lsm>` is printed
only with `lsm.debug`. The sheet's pattern `LSM: initializing` therefore
never matches on this kernel. `SELinux:  Initializing.` was present and
SELinux was Enforcing. The next sheet should grep for
`LSM: Security Framework initializing`.

### R31-5: outside the run: f3's zrepl job and an unclaimed `pkg upgrade`

- **zrepl f3→f2.** At 05:02:01Z f3's messages show the
  `f3_to_f2_freebsd` job's `cannot connect … i/o timeout` to f2's zrepl
  port. The run day's read at 06:04Z saw only that line and the last 15
  lines. At 06:03:12Z those showed the same job finishing `pruning
  receiver` and waiting for wakeups, which needs the receiver. So
  replication failed at least once; whether it is failing now is not
  established. Not touched (see [Lab replication](../../../Lab-replication.md)).
- **An f3 `pkg upgrade` at 22:15:16Z on 2026-12-11** upgraded
  `node_exporter` (1.11.0_10 to _11) and `zrepl` (0.7.0_11 to _12). The
  run-day facts at 23:10Z show f3's `sshd` listener, `node_exporter`,
  `dserver`, `wg-quick` and `uptimed` with new PIDs since the fill (f3 did
  not reboot). Nobody has said who started the upgrade. There was no pkg
  or restart line during the run (checked at 06:29:23Z).

## Deviations (operator)

- **D-1:** the `stop-rocky` line had `; echo "stop-rocky rc=$?"` appended
  (a read-only echo).
- **D-2:** the harness moves a foreground line past 180 s to its
  background. T1's probe line was moved and waited for with a bounded
  foreground poll. The later long lines (T1's release, T2, the unmounts,
  the child wait, `rockywait`) ran as written through a background wrapper
  with bounded foreground polls (at most 170 s each).
- **D-3:** extra read-only lines: `test -e guard/stop-uncertain.json` on
  f3; local reads of T2's `stdout.log` and `stderr.log` and of the failure
  OBSERVE; a final f3 `swapinfo` and messages grep; reads of the sheet.
- **D-4:** the `kldunload` lines print no rc; success was judged from the
  `kldstat` line, as the sheet does.

No sheet line was changed, skipped or retried, apart from the lines the
sheet itself marks conditional (the Phase 0b cycle, the `recalls.py` T1
line after a failure, and the `-2` retries that were not needed).

## Lines that ran for the first time

| Line | Behaviour |
|---|---|
| Phase 0 `fill-helper-pins.py check` and `requests` (0y4) | rc 0 both times; 24 helpers, 4 pins, 0 findings; the three request names |
| Phase 0 and 5 `rocky-iormesh-check.sh` from the snapshot | rc 0, `iormesh-check: clean`, three times |
| Phase 0b skip path | `p0b-skip` granted; the cycle and its rc line not run, as written |
| Phase 1a's third `p1ok` line, before the grant | GO, as written |
| Phase 8's check of six absent tick and clock files | count 6 |
| Workstation clock lines (1y4) | `tick-wall-before-t1.txt` and `tick-wall-after-t5-p11.txt` written; `-p10` correctly not written |
| Tick-rate lines on a one-shot kernel | `verdict=ok`, `mode=1`, `hrtimer_interrupt`, as the sheet expects |
| Step 8 as a required step (2y4) | the check listed the mount; unmount rc 0; `p11-unmounted` granted; restore `mount_restored` true |
| Phase 12 block 3, the key copy removal | `rm` rc 0; the listing shows no key |

**Never reached, so still unrun on a real host:** T3 and T4 on this
candidate, T6's and T8's `guest-lock-probe.py` lines with their status,
verdict and check files (9r4), and everything in T7 and T9 to T11.

## Final state

- **Rocky:** running, bhyve PID 9454 (lstart `Sat Dec 12 06:28:27 2026`
  UTC), boot `bdc47857-cc9f-461b-bbd6-2d2bc866929d`, stock
  `5.14.0-741.33.1.el9_9` = grub default = `saved_entry`, `next_entry`
  empty, Enforcing, `authorized_keys` `48ca9084…`, no `/.autorelabel`, no
  `hfs-xz3` entry in `/boot`. **Its boot ID, PID and start time changed
  with this run**, so the next fill's facts must be taken anew.
- **f3:**
  - `rocky` the only VM running and the only `/dev/vmm` entry;
  - swap `/dev/ada0p3` at 0 used;
  - **`fdescfs.ko` (id 26) and `fusefs.ko` (id 27) are loaded** and stay
    loaded, as the reviewed plan says; the ids moved up by one from the
    fill's 25 and 26 because Phase 1a unloaded them and the window loaded
    them again. The next run in this f3 boot needs Phase 1a's unload lines
    again, with these ids;
  - no fdescfs or fusefs mount.
- **Left on f3 as evidence**, as the sheet lists: the staging prefix
  `/var/tmp/hfs-validation-xz3/zq3-r31`, the guard root
  `/var/tmp/hfs-20261211-zq3r31-fdq`, the window directory
  `/var/tmp/hfs-fdescfs-windows/zq3-r31` (with its
  `restoration-summary.json`), and the earlier runs' directories. T2's
  payload stays in the run's volume, unreleased.
- **Left on Rocky:** `/var/tmp/hfs-zq3-zq3-r31` and
  `/root/hfs-zq3-zq3-r31-*` (retention records, pod rootfs and evidence),
  the kernel state journal, and the earlier runs' leftovers.
- **Not touched:** Rocky's tmpfiles timer, the hfs-test guests,
  backuprestoretest, `/opt/iormesh-*`, f3's zrepl. Nothing was forced.

## What the run proves and what it does not

**It shows:**

- On candidate `b30c2d27…`, T1 passes, is correlated and is released on
  the real lab path (Rocky, virtio-9p, the real single-node daemon on f3).
- The one-shot tick kernel (1y4) keeps the guest's jiffies at the
  clock's rate under bhyve (1.0000 idle and across T1 and T2), and the
  guest clock follows the workstation's to 0.13 s over 11.6 minutes.
- A VIEW_ACK in an ALL-scope recall failed on the host, and once the
  guest admission was fenced it stayed fenced for the rest of the runtime
  (R31-1; the fence and its effects are verified). That the failure came
  from the host's verification step, the guest phase probe, is read from
  the code: strongly supported, not proven.
- Phase 0's helper-pin lines, the iormesh check, Phase 0b's skip path,
  the clock lines, the required step 8 and the key removal work on the
  real hosts.

**It does not show:**

- **zq3 acceptance.** It is not complete.
- Anything about T3, T4, T6, T7, T9, T10, T11 or T8 on this candidate.
  They did not run. T3 and T4 last passed in zq3-r30 on the r30
  candidate; T6 last ran in zq3-r28, where it blocked (R28-1).
- Anything about T5, which stays deferred.
- Why the guest phase probe failed (R31-1): its stderr was discarded.
- That T2 passes or fails reliably on this candidate: one sample.
- Live family mode, qx4 or the N3 fix: the candidate has none of them.
- Any distributed behaviour. Nothing here concerns replication, commit
  ordering, fencing or failover.

## Differences from the sheet, operator notes and gaps

- **Deviations D-1 to D-4** (above).
- **Workstation tooling, not the sheet.** A wrapper ran each sheet line in
  bash after sourcing `session.sh` and `vars.env`, inside a 2G
  `systemd-run --user --scope`; zsh never ran a sheet line. Every wait was
  a bounded foreground loop; no harness notice was relied on.
- **Operator log corrections, applied here.** The log's T1 release time
  "about 170 s" is 176.4 s in `t1-release.json`. The log's step 1c note
  first compared `t0` with `t1`; its later template line corrects it to
  the paired `t0` values (695.791 s), as above.
- **Gap (sheet):** the Phase 9 LSM pattern cannot match this kernel
  (R31-4), and the fence line reads only the transport fence (R31-2).
- **Gap (tooling):** guest.py writes no terminal line when closing a root
  descriptor fails (R31-1), and the runtime discards the probe's stderr.

## Next steps (not started; each needs its own review)

1. **R31-1's tasks by4 and cy4** (see the follow-up above): by4 adds the
   diagnostics, the `installed.py` retry and the guest.py terminal line
   and keeps the fail-closed rule; cy4 is parked for Paul's decision on
   whether a probe that did not run should still fence permanently.
   Without by4, a VIEW_ACK in an ALL-scope recall can end a run again.
2. **A new fill** for the next run. It must take new facts (Rocky's boot,
   PID and lstart changed; f3's modules are loaded as ids 26 and 27), fix
   the Phase 9 LSM pattern, and choose the candidate: the next candidate
   built from `main` runs live family mode (tx4) and carries qx4 and N3.
3. **The tick-rate lines** reached 0.98 or more, the condition under which
   [run-sheet passes](../../Run-sheet-passes.md#guest-tick-rate-fv4) let a
   fill drop them. Whether to keep them as a check is the next fill's
   choice.
4. **The next run** then starts the matrix again. It needs its own GO.

## Private evidence

Nothing below is published. All of it is on the workstation under
`/home/paul/tmp/claude/hfs-xz3-20261211-r31/`:

- `zq3-r31-fill/evidence/`: the operator's `RUN-LOG.md`, the transcript
  of every line (`RUN-TRANSCRIPT.txt`), every pass, marker and reading,
  the five OBSERVEs (among them `obs-sync-fail.json`), T1's correlation
  record (`corr-credentials.json`), the recall histories
  (`recalls-t1.txt`, `recalls-p11.txt`), the tick-rate and clock files,
  the guest dmesg (`p11-guest-dmesg.txt`), the archives `f3-evidence.tar`
  and `f3-window-evidence.tar`, and the owner snapshots
  `sync-owner-live.tar` and `sync-owner-after.tar` (R31-1's transport
  ledger reading used a copy of the latter).
- `zq3-r31-fill/ctrl-run/`: the controller's state and each case's
  `stdout.log` and `stderr.log` (T2's in `ctrl-run/sync/`). **The probe
  `stdout.log` files hold the release tokens** and are not published in
  any form; this README quotes only counts, call names, errno values and
  times from them.
- `zq3-r31-fill/bootstrap-run/`: the bootstrap driver's output.
- `zq3-r31-fill/facts-runday/` and the `p0-iormesh-*.txt`,
  `p5-iormesh-*.txt` and `runday-f3-messages-*.txt` files beside the
  sheet: the run-day facts and checks, outside `$E` as the sheet requires.
- `zq3-r31-fill/sh/` and `zq3-r31-fill/scratch/`: the pinned helpers and
  the fill-time scripts.

No key material, token, signature, host key or private address is in this
README. Hashes are shortened as in earlier records, except identifiers
that earlier records also give in full (boot IDs, the volume ID, session
and recall UUIDs).
