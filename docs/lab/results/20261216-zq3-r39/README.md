# zq3-r39: the new r39 daemon reached READY; T1-T4 passed and were released, T9 reached its expected classification, T10 FENCED, T11 first counted as K04 (host-exchange, weaker), T8 passed; T7 failed on oversized audit evidence and T6 was unrun; Rocky was restored (2026-12-16)

Run sheet: [filled plan](../20261216-zq3-r39-filled-plan/run-sheet.md)
(r39 candidate `9cd7f951…`, tools pin `3a1d23e1`; **new daemon
`597d6ad7…`** (R38-3 fix w35), never run on the lab before this run;
guest kernel `6.1.190-hfs-xz3` build ID `04b09fb2…` and exporter
`4be8a0b9…` reused from r38; Fable 5.2 fill review at effort medium:
round 1 GO after B1 (`9279303b`), round 2 GO-READY
([review](../20261216-zq3-r39-filled-plan/REVIEW-zq3-r39-fill.md));
merged on `main` `e727bc2e`). Live family mode (`LiveFamilies` 92).
Fresh volume `34ca8a6a-01c0-4c55-9003-94344e3afc4b`.
Earlier run: [zq3-r38](../20261216-zq3-r38/README.md).

Times are UTC. **Only this README is published.** Everything else stays
private on the workstation (see [Private evidence](#private-evidence)).

**zq3 is not complete.** T5 `mapped-pressure` is still deferred (re-plan
pending), T7 has not passed yet, and T11 counts only on the weaker
host-exchange basis. No correlator record is acceptance.

## High-water mark and stop classification

- **High-water mark.** The mark did not move: it stays r36's T1-T4, T6,
  T8-T10. The mark is per run (docs/Direction.md); the union of tests
  across runs below is not a mark.
  **This run is the first to count T11**, as "K04 (host-exchange,
  weaker)". In one run r39 reached **T1-T4, T8, T9, T10 and T11
  (weaker)**, but not T6, which was unrun because T7 failed. Across runs
  the shown set is now T1-T4, T6, T8-T10 and T11 (host-exchange, weaker).
  T7 has not passed and T5 is deferred.
- **This run, in short:**
  - Phases 0-9 passed. The new daemon `597d6ad7` passed step 1a, READY
    (37 s after launch) and `usable`.
  - **T1-T4 passed and were released** (`syscall_batch_success` True).
    **R37-1 did not recur.**
  - **T7 ran and failed, but only on its audit evidence.** Both containers
    started as `container_t` and w1 joined w0, so R38-1 is fixed. `sit0`
    was accepted in both namespaces, so R38-2 is fixed. The only failure
    was "audit: AVC evidence incomplete (rotated, unreadable or
    oversized)" (R39-1, a harness defect).
  - **T6 was unrun** because `t7_pass` printed `False`.
  - **The T9 precondition held**: no T7 container was running, and the
    pre-ARM OBSERVE was `quiesced` with `Leases` 0.
  - **T9 reached `dropped-reply-effect-committed-and-visible`** with
    `armed_domain_blocked` true and `errno_findings` []. m1's re-read
    succeeded, so **R38-3 did not recur.**
  - **T10 FENCED** as accepted. Its post-quiesce OBSERVE showed `Leases`
    0, `Recall` false and `Fenced` null.
  - **T11 is counted as "K04 (host-exchange, weaker)"**: `k04_basis`
    `host-exchange` on m1's VIEW_WAIT. The after-loss probe was
    `vacuous`, as designed.
  - **T8 passed**: m1 unmounted normally (rc 0, 1 s), and the lock probe
    gave the exact refusal with rc 10.
- **eagain-exit:** there is no `eagain-exit` line in any guest capture. The
  full Phase 11 dmesg starts at `[    0.000000]`, so the ring did not wrap,
  and it has 0 such lines. No `-internal` site printed either. The only
  evidence file with the string is `p0-p10-dryrun.json`, the dry run's
  pattern list, which is not a kernel line.
- **Stop classification:** the run was not stopped. Every block ran to
  its own written end, and Phases 11 and 12 ran in full. The only failed
  case, T7, failed on a **harness defect** (R39-1). The case's own checks
  all passed; only the fixture's audit-evidence bound failed closed.
  **No product defect was found in this run.**
- **w35's fence did not fire.** `Fenced` was null in every OBSERVE before
  RESTART. `p11-fence.json` shows `fenced` false and `db_rows` []. All 19
  recalls COMPLETED. The fence was not needed: before ARM, m0 held no
  lease (`Leases` 0), and no recall waited on the blocked m0. So this run
  neither confirms nor refutes the w35 fence path itself.

## Authority and GO conditions

No per-run GO was needed: Paul's standing approval of 2026-12-13
(AGENTS.md). The run stood on the reviewed fill (Fable round 1 GO after
B1, round 2 GO-READY) and on the brief's answers. Each was met as follows:

- **(a) Helper-refusal rule:** no helper refused a sheet line.
- **(b) Memory rule:** the Phase 5 re-estimate was recorded only (margin
  +477,302,696 bytes, `short_of_bar` False). The Phase 6 bar, the hard
  gate, passed with margin +405,386,616 bytes.
- **(c) Live family mode:** `Bounds.LiveFamilies` 92 was true in both the
  proposal and the signed enrollment.
- **(d) Candidate:** `9cd7f951`, tools pin `3a1d23e1`, new daemon
  `597d6ad7`. No swap to the r38 daemon. Kernel `04b09fb2` and exporter
  `4be8a0b9` were reused.
- **(e) Fill review:** merged at `e727bc2e`, with no drift on run day
  (`origin/main` was `e727bc2e`, and the private sheet was `cmp`-equal to
  the published one).

Review RUN-DAY items:

1. The T9-precondition pods block ran before block 9: (a) `running=0
   conmon=0`, (b) `quiesced` true.
2. The pods wait line was not needed and did not run (0 times).
3. The w35 wait ran right after the post-CALL OBSERVE and its `jq` line
   (`waited_s` 59, `reread_start` 14:38:10Z, call end 14:36:59Z).
4. (b) did not fail, so this item did not apply. ARM was never run
   empty.
5. T7's line was not cut: it ran 195 s under `timeout 600`, and
   `t7-pod.json` was complete.
6. Phase 11: `rockyt umount m0` gave rc 0 in 0 s. m1 was already
   unmounted by T8, so its line was skipped, as the sheet says to when m1
   is not listed.
7. Phase 5 finished at 14:11Z, well before 21:25. There was no Rocky
   restart and no f3 reboot between the fill and the run (PID 71172,
   lstart 08:43:08, f3 boottime unchanged).
8. gitleaks ran from a checkout of current `main`
   (see [Commit](#commit-checks)).

Carried rules:

- **eagain-exit:** none.
- **`no-hfs-block` cross-check:** the full dmesg did not wrap.
- **T6:** unrun, because `t7_pass` printed `False`.
- **T7's containers:** never killed and never touched.
- **T11 wording:** "K04 (host-exchange, weaker)".
- **Release tokens:** no `ctrl-run/*/stdout.log` was opened.
- **D-4:** T9's re-read went through `tee`.
- **N1:** the sheet (line about 3278) names other-netns PID 766. The
  facts and Phase 0 show 772 (`net:[4026532197]`). Recorded, not judged.

Time limits:

- The last case (T8) started at 14:40Z, before the 22:15Z new-case cutoff.
- No fallback was needed.
- The guest powered off at 14:41:25Z, before 22:45Z.
- Every `gbudget` returned GO.
- The inhibitor `homelabfs-zq3-r39` was listed before Phase 4, at select
  and at stop-rocky.

## Timeline

| UTC | Event |
|---|---|
| 13:50 | Pre-checks; Phase 0 (13:51-13:53) pass; Phase 0b skip (swap 0) |
| 13:54-14:00 | Phase 1 pass, rehearsal dispatch pass, memgate p1 mem-ok; Phase 1a unloaded fusefs/fdescfs |
| 14:00-14:02 | Phase 2 pass; Phase 3 kernel install (stock default kept), rehearsals pass |
| 14:08-14:09 | Phase 4 pass (memgate p4, unsupported-before, process observer for `597d6ad7`, window setup, observer key enrolled) |
| 14:10-14:11 | Phase 5: gate GO, estimate, drain once, re-estimate, Checklists A and B, select once |
| 14:11:33 | stop-rocky sent (**Rocky downtime starts**); Stopped 14:11:37 |
| 14:11:44 | Phase 6 idle and bar pass |
| 14:11:56 | Phase 7 (tap100, volume `34ca8a6a`, k04-baseline) |
| 14:12:01 | Phase 8 bootstrap launched (launch intent 14:12:02.241) |
| 14:12:39 | READY; summary `ready` at 14:13:23 |
| 14:13:45 | Phase 9 OBSERVE pass |
| 14:15-14:20 | T1 `credentials` pass, released |
| 14:21-14:25 | T2 `sync` pass, released |
| 14:25-14:29 | T3 `metadata` pass, released |
| 14:29-14:31 | T4 `namespace` pass, released |
| 14:33:02-14:36:17 | T7 run: fail (audit evidence oversized) |
| 14:36:28 | T6 unrun (`t7_pass` False) |
| 14:36:35 | T9 precondition met |
| 14:36:54-14:38:33 | T9: ARMED, CALL (`EPROTO` 71), w35 wait, re-read, classification |
| 14:38:53-14:39:14 | T10: quiesce, post-quiesce OBSERVE, RESTART FENCED |
| 14:39:21-14:39:38 | T11: receipt, after-loss, K04 (host-exchange, weaker) |
| 14:39:43-14:40:05 | T8: m1 unmount rc 0, lock probe rc 10, m1 empty |
| 14:40-14:41:55 | Phase 11: evidence, guest unmount, observer removal, poweroff 14:41:25, child gone 14:41:36, cleanup, native unmount, window restore |
| 14:42:10-14:42:30 | Phase 12: start-rocky, SSH up 14:42:30 (**Rocky downtime ends**) |
| 14:42:47-14:42:57 | U2 kernel remove, final f3 state, operator key removed |

## Results by phase

- **Phase 0:** pass.
  - p10-dryrun: 49 lines, 0 findings.
  - iormesh clean (12 eBPF programs, all systemd's).
- **Phase 0b:** skipped, as the sheet allows. Swap was 0 KiB used on one
  device.
- **Phase 1:** pass.
  - dnf newest #81 (unchanged) and gate GO.
  - Pod runtime unchanged (podman `8ff437b3`, crun `659867c7`).
  - Rehearsal dispatch: verdict pass.
  - memgate p1: mem-ok on reading 1.
- **Phase 1a:** `fusefs` (id 33) and `fdescfs` (id 32) unloaded, rc 0.
- **Phase 2:** pass.
- **Phase 3:** pass.
  - BLS entry `…-6.1.190-hfs-xz3` installed; `next_entry` empty;
    `check --expect stock` ok.
  - PM `4591e6a2` matched (83 entries).
  - Lock rehearsal rc 10 (pass).
  - v35 two-container pod preflight: w0 and w1 rc 0.
  - Hold 320 s: pass. Snapshot: pass.
- **Phase 4:** pass.
  - libs, F1 and Rocky pin.
  - memgate p4: mem-ok.
  - unsupported-before: PASS.
  - Process observer PASS for `597d6ad7…` (pid 5171, groups [0,0,5]).
  - Window setup and qualify.
  - Descriptor: fdescfs supported. The window reloaded fdescfs (id 33)
    and fusefs (id 34).
  - Observer key enrolled (authorized_keys `48ca9084` to `73496f03`).
  - Phase-probe rehearsal: pass.
- **Phase 5:** pass.
  - Estimate +184,313,904 bytes (drain recommended).
  - One drain freed 72,030 pages.
  - Re-estimate +477,302,696 bytes.
  - Checklist A: iormesh clean at 14:10:59.
  - Select once: `next_entry` = the hfs entry.
  - Checklist B: gate GO.
  - stop-rocky.
- **Phase 6:** idle pass; bar pass (+405,386,616 bytes); descriptor equals
  owned.
- **Phase 7:** tap100; volume `34ca8a6a` initialised; k04-baseline rc 0.
- **Phase 8:**
  - READY at 14:12:39 and outcome `ready` (L=2).
  - `LiveFamilies` 92 true in both the proposal and the enrollment.
  - Batch fill: boot `6e491d9e`, mount ids 406 and 423.
- **Phase 9:** OBSERVE seq 3 pass.
  - Open 0 on both sessions; `probe_retries` 0.
  - Two 9p mounts with `hfs_fdattr`.
  - Enforcing, `6.1.190-hfs-xz3`, no hfs block line.
  - m0 label `nfs_t`; `virt_use_nfs` on.
  - Guest tick ratio 1.0000 (verdict ok).
- **Phase 10:** see [Cases](#cases).
- **Phase 11:** FENCED branch, steps 0-10, all complete.
  - Final 984 timing: 20 samples, net median 0.492 s, max 0.585 s,
    `failed_calls` [].
  - ETIMEDOUT scan: none in any file.
  - Both evidence tars complete on the first try (52 and 18 members).
  - Tick join: ratio 1.0000.
  - Guest unmounts: no new block line.
  - Observer key removed on Rocky (`restored_pre_run` true, back to
    `48ca9084`).
  - `next_entry` empty.
  - AVC: `<no matches>`.
  - Full dmesg starts at `0.000000`.
  - Guest gone 11 s after poweroff.
  - `host.py cleanup`: tap and vmm destroyed; UEFI vars unchanged
    (`c702b66e`).
  - Native unmount rc 0; `p11-unmounted`.
  - f3 observer key removed.
  - Window restore: `mount_restored` true, fusefs retained by plan.
- **Phase 12:** pass.
  - Rocky up on stock `5.14.0-741.35.1.el9_9`; `check --expect stock` ok.
  - U2 removed every `6.1.190-hfs-xz3` file and
    `/etc/homelabfs/installed-admission-v1.json`; `kept` [].
  - Operator key copy removed.

## Cases

| Case | Result | Key facts |
|---|---|---|
| T1 `credentials` | **pass, released** | probe 205.96 s; release 123.72 s; correlate accepted; 0 eagain/blocked lines; post-release m0 Holds null |
| T2 `sync` | **pass, released** | next 129.01 s; release 92.90 s; one ALL-scope recall (14:22:21, acks 10, max_blocked 4.06 s) COMPLETED |
| T3 `metadata` | **pass, released** | next 147.14 s (incl. the `hfs_fdattr` peer rename); release 75.83 s |
| T4 `namespace` | **pass, released** | next 58.40 s; release 55.73 s; sequences 4-19 as expected; `syscall_batch_success` True |
| T5 `mapped-pressure` | **deferred** | re-plan pending; not run |
| T7 pod | **fail** (R39-1, harness) | 14:33:02-14:36:17 (195 s); only failure: "audit: AVC evidence incomplete (rotated, unreadable or oversized)"; `audit_avc` null; both containers ran as `container_t:s0:c731,c914` (memory.max 268435456, pids.max 64); w1 joined w0 (R38-1 fixed); `sit0` accepted in both, `IPV6_SIT=y` (R38-2 fixed); after: enforcing, rootfs unchanged; containers preserved, never touched |
| T6 lock | **unrun** | `jf t7_pass` printed `False` |
| T9 lost reply | **expected classification** | precondition: running=0 conmon=0; pre-ARM seq 20 `quiesced` true (Leases 0, Reservations 0, Tickets 0, Recall false, Matches true, lease rows []); ARMED seq 21 at 14:36:54; CALL 5.44 s, `mkdir` errno 71 (not retried); post-CALL seq 22 Leases 0, Recall false, m0 Entries 8, Holds null; w35 wait 59 s; re-read: m1 `lstat` 0, listing match, directory present; m0 errno 13; `dropped-reply-effect-committed-and-visible`, `armed_domain_blocked` true, `errno_findings` [] |
| T10 restart | **FENCED (accepted)** | quiesce completed (m0 open errno 13, m1 open and syncfs 0); post-quiesce seq 23: Leases 0, Reservations 0, Tickets 0, Recall false, Matches true, Fenced null, lease rows []; m0's VIEW_WAIT block line present; RESTART seq 24 FENCED; runtime stderr "controlled C9 restart fenced the native owner" |
| T11 after loss | **K04 (host-exchange, weaker)** | receipt try 1: `runtime_exit` 1, runtime not running at guard exit, exporter 7722 alive, `breach` null, 1632.8 s; after-loss: m1 `lstat`, listing and create all errno 13 (`io_refused` true); m1 block line `VIEW_WAIT (-112), exporter ERROR 5` at guest 1625.27 s; `k04_refusal_observed` true, `k04_basis` `host-exchange` (operation VIEW_WAIT, reached the exporter), probe validity `vacuous` |
| T8 lock refusal | **pass** | m1 listed; `umount` rc 0 in 1 s; no new block line; probe rc 10, "Refused: exact mountpoint, 9p source and mount ID required", ten checks not run; `ls -A m1` empty |

Recalls (whole run): 19, all `RELEASE/VIEW_RELEASE` COMPLETED. 18 had
DOMAIN scope and 1 had ALL scope (T2). There were 261 advances and 39
self-admissions, no `EXPECTED_TARGET` and no `CALL_CONFLICT`. Admission
times: T1 8.9 s, T2 11.8 s, T3 9.0 s, T4 12.7 s. No `deadline_hit` and no
`ETIMEDOUT`. The guest tick ratio was 1.0000 before T1, after T4 and
joined; the clock pair agreed within 0.05 s.

## Findings

### R39-1: T7's audit evidence went over the fixture's 256 KiB bound, probably because of the run's own constant SSH logins (inferred, not proven; harness defect)

Facts:

- `t7-pod.json` is complete. `t7_pass` is false, and its only failure is
  "audit: AVC evidence incomplete (rotated, unreadable or oversized)".
  `audit_avc` is null. Every other T7 check passed: the workloads, the
  w1 join, `sit0`, enforcing, and rootfs.
- `pod_fixture.py` `audit_delta()` returns None when the audit log's
  inode changed, when it shrank, or when it grew by more than
  `AUDIT_LIMIT` (256 KiB, 262,144 bytes) since the mark.
- Post-run, read-only lines on the restored Rocky (outside the sheet):
  - In T7's window (14:33:02-14:36:17), `/var/log/audit/audit.log`
    holds 1253 records, **451,878 bytes**, with **zero AVC** records.
  - These are all in the current `audit.log`, so it did not rotate
    during T7 (`max_log_file` 8 MiB, `num_logs` 5, ROTATE).
  - By type: CRYPTO_KEY_USER 459; USER_START, CRYPTO_SESSION and
    CRED_ACQ 92 each; USER_END 90; SYSCALL and PROCTITLE 49 each;
    USER_LOGIN, USER_AUTH, USER_ACCT, LOGIN and USER_ROLE_CHANGE 46 each;
    USER_LOGOUT and CRED_DISP 45 each; BPF 4; SERVICE_START and
    SERVICE_STOP 3 each.
- The 46 logins are all root `pubkey_auth` by sshd, from one address,
  10.20.0.133 (sessions 328-373, about one every 5.5 s).
- The fixture runs its commands as local subprocesses on the guest, so
  it does not open these SSH sessions.
- Root SSH logins per minute over the whole hfs boot (14:12-14:41) are
  10-18, mostly 14-15, in every minute, during T1-T4 as well.
- That background writes about 2.3 KB of audit records per second. Any
  T7 case longer than about 110 s therefore goes over the bound.

Guesses (not proven):

- The logins are the run's own f3-side sessions into the guest: the
  sheet's `rocky` lines plus the guard or observer polling. The address
  is the run's f3 side, but the audit records carry no key fingerprint to
  tell which session is which.
- T7 probably passes once the fixture either bounds only the AVC-relevant
  records (filter while reading, or bound the AVC lines rather than the
  raw delta) or uses a larger limit sized for 600 s of this background.
  Either change must keep failing closed on rotation.

Classification: a **harness defect** in the T7 fixture. It is not a
product defect, and it is not an SELinux denial: `ausearch` found no
AVC, USER_AVC or SELINUX_ERR since boot.

### Every eagain-exit line

None. Checked in:

- each release's dmesg (0 eagain or blocked lines in T1-T4);
- `t8-block-*` and `p11-block-*` (only the four expected T9/T11 block
  lines);
- the full Phase 11 dmesg: it starts at `[    0.000000]`, and `grep -cE
  'eagain-exit|did not settle|registration timed out'` gave 0.

No `-internal` site printed.

### Not findings (recorded)

- **Four guest block lines, all expected:**
  - m0 at guest 1490.54 s: "blocked by uncertain control result on CALL
    (-71), exporter ERROR 1" plus the worker-stopped line at VIEW_WAIT.
    This is T9's armed lost reply.
  - m1 at 1625.27 s: "VIEW_WAIT (-112), exporter ERROR 5" plus the
    worker-stopped line. This is T11's loss, and the K04 basis.
- **Peer re-check lines during T1-T4:**
  - "attribute re-check failed (target moved / recall completed at the
    same target)";
  - "observation re-check failed (view moved past the granted lease);
    acquiring again";
  - one "VIEW_ACQUIRE GRANTED at fence 14 is not current (mount fence 13,
    view LIVE); querying again" at 931.05 s.

  These are the designed retry paths; every case passed.
- **Two dmesg lines at T7's container starts** (guest 1257.16 s and
  1263.67 s): "SELinux: mount invalid. Same superblock, different security
  settings for (dev cgroup2, type cgroup2)". There was no AVC, and the
  containers ran.
- **`systemd-tmpfiles-clean`** ran at guest 900.6-905.7 s, during T2 (the
  ar4 window). No effect was seen.
- **T10's RESTART returned `refresh_error` UNAVAILABLE**, as FENCED does.
- **R37-1 did not recur** (T1 passed with no guest `EAGAIN`).
- **R38-3 did not recur** (m1's re-read succeeded, `Recall` stayed false
  and T10 FENCED).

## Memory margins

| Point | Reading |
|---|---|
| memgate p1 (13:59:55) | mem-ok on reading 1: free 2,333,704 pages (margin 2,071,560), sum 2,742,087 (margin **2,692,431 pages**); ARC 4,082,202,456, c_min 527,494,912 |
| memgate p4 (14:08:51) | mem-ok on reading 1: free 2,236,167 (margin 1,974,023), sum 2,632,270 (margin **2,589,878 pages**) |
| Phase 5 estimate (14:10) | active_based 14,948,263,984 bytes, margin **+184,313,904**, drain recommended |
| Phase 5 drain | free +72,030 pages (about 295 MB); wired 1,242,865 to 1,172,143; uma_free 384,468,750 to 96,640,310 |
| Phase 5 re-estimate (14:10:48) | 15,241,252,776 bytes, margin **+477,302,696**, `short_of_bar` False |
| Phase 6 bar (14:11:44) | reclaimable 15,169,336,696 vs 14,763,950,080, margin **+405,386,616 bytes** (hard gate, pass) |
| Guard peaks (T11 receipt) | runtime RSS 63,107,072; exporter RSS 362,651,648; disk 35,663,872; `breach` null |
| Rocky after restore | free 11,161 MiB of 11,697, swap 0 used |

Swap on f3 stayed at 0 throughout.

## Rocky downtime

- ACPI shutdown sent at **14:11:33Z**; Stopped at 14:11:37Z.
- bhyve started at 14:42:11Z (run 1 only, no relabel reboot); SSH up at
  **14:42:30Z**.
- **Downtime: 30 min 57 s** from the stop request to SSH (30 min 34 s
  with no Rocky bhyve process).

## Final state (14:42:57Z)

- **Rocky:**
  - Running, bhyve PID 19070 (lstart 14:42:11Z), boot ID
    `85d1853c-1a7b-4f2c-861a-fb0a00cb828a`.
  - Release `5.14.0-741.35.1.el9_9`; grub default 741.35.1;
    `saved_entry` stock; `next_entry` empty.
  - `check --expect stock` ok (problems []), checked again after U2;
    0 `hfs-xz3` files in `/boot`.
  - Enforcing; `/.autorelabel` absent.
  - authorized_keys `48ca9084` (pre-run).
  - Nothing was written to Rocky `/home`.
  - r38's and r39's preserved T7 containers are untouched.
- **f3:**
  - Same boot, `boottime` 1796721150.
  - `vm list`: rocky Running (19070); freebsd, iom1-3 and hfs-test0-2
    Stopped.
  - `/dev/vmm` rocky only; tap100 gone; no fdescfs or fusefs mount.
  - `fdescfs.ko` (id 33) and `fusefs.ko` (id 34) stay loaded by the
    reviewed plan, so a later run in this f3 boot meets D1 again.
  - zroot ONLINE.
  - The observer directory holds only `rocky-known_hosts`.
  - Run state stays under `/var/tmp/hfs-validation-xz3/zq3-r39` and the
    window record under `/var/tmp/hfs-fdescfs-windows/zq3-r39`, both
    preserved.
- **Operator key copy:** removed at 14:42:57Z (`rm` rc 0; directory
  empty). It was never read, printed, copied or committed.
- **iormesh:** VMs Stopped at Phase 1, Phase 5 and Phase 12; never
  started or touched by the run. No iormesh session was reachable
  (recorded as the brief says).
- **Received sink:** never touched.

## Deviations (operator)

- **D-1:** memgate p1 ran under an outer `timeout 170` that the sheet
  does not have, because the Bash tool moves calls over 180 s to the
  background. It passed on reading 1.
- **D-2:** the two Phase 8 block 2a wait lines ran with inner bounds of
  160 s and 165 s instead of 540 s and 300 s. Both returned rc 0, in
  35 s and 40 s.
- **D-3:** after T10 I also ran `jf $E/t10-restart.json outcome`, which
  the sheet runs only for `EFFECT_UNREPORTABLE`. It was a local,
  read-only line and gave a KeyError; it had no effect.
- **D-4:** not used in this run (r38's D-4, the T9 re-read through
  `tee`, is a carried rule above, not an r39 deviation).
- **D-5: post-run read-only lines outside the sheet.** After the restore,
  six read-only lines ran: five `rocky` lines collected R39-1's evidence: the audit
  directory listing and config, plus `awk` counts over
  `/var/log/audit/audit.log`, and one f3 `sysctl -n kern.boottime` (1796721150, unchanged). They changed no state.
- **Long lines ran under `nohup`** through the same per-line wrapper, with
  bounded foreground polls of their output (each under 170 s): the
  rehearsal dispatch, the 320 s hold, probes, releases, T7, lifecycle
  steps, unmounts, the child wait and `rockywait`. This was needed
  because of the tool's 180 s auto-background. No Monitor, timer or
  notification was waited on.
- **Cosmetic:** the sheet's `T0` variable shadowed the wrapper's own
  start-time variable in two RUN-LOG headers (T8 and Phase 11 umount
  m0).

## Gaps

- T5 is deferred, so zq3 is not complete.
- T7 has not passed (R39-1), so T6 was unrun in this run. T6 last passed
  in r36.
- T11 counts only on the weaker host-exchange basis: a refused VIEW_WAIT,
  not a refused guest write reaching the host. The after-loss probe was
  `vacuous`, as designed.
- w35's fence path was not exercised: no recall waited on a silent
  participant.
- R39-1's source of the logins is inferred, not proven per session.

## Next steps (not started; each needs its own review)

1. **R39-1 fix (harness, `pod_fixture.py`):** bound the AVC-relevant
   audit records rather than the raw byte delta, or size the limit for
   600 s of the run's SSH background. Keep it failing closed on rotation
   and inode change. Add a test with a 450 KiB non-AVC delta.
2. **The next fill:** rerun with the fixed fixture to get T7 and then T6
   in one run, which would give the first single run at T1-T4 and
   T6-T11 (weaker).
3. **T5 re-plan** (mapped-pressure), still pending.
4. Optionally reduce the run's SSH login rate into the guest, for
   example with connection reuse. This would also shrink audit noise.

## Commit checks

The staged diff was scanned for the two private-key header strings (none
found). gitleaks ran on the staged diff with `.gitleaksignore` from a
checkout of current `main`. Files were staged by exact path.

## Private evidence

Nothing below is published. All of it is on the workstation under
`/home/paul/tmp/claude/hfs-xz3-20261216-r39/zq3-r39-fill/`:

- `evidence/`:
  - `RUN-LOG.md`;
  - every pass, reading and OBSERVE (`observe-p9.json`, `obs-*.json`,
    `t9-*.json`, `t10-*.json`);
  - `t7-pod.json`, `t7-sit.json` and `t9-pods-1.txt`;
  - `t11.json`, `t8-*`, `recalls-*`, `p10-*`, `p11-*` (including
    `p11-guest-dmesg.txt`) and `p12-*`;
  - `post-run-audit-*.txt` (R39-1);
  - `f3-evidence.tar` and `f3-window-evidence.tar`;
  - the tick-rate files;
- `bootstrap-run/`, `ctrl-run/` (its `stdout.log` files hold release
  tokens and were never opened), `vars.env`, and the `p0-`/`p5-iormesh-*`
  checks.
