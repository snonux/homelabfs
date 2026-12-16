# zq3-r40: the whole planned matrix ran in one run; T7 passed for the first time, T6 passed, and T1-T4, T8, T9, T10 (FENCED) and T11 (host-exchange, weaker) held; Rocky was restored (2026-12-16)

Run sheet: [filled plan](../20261216-zq3-r40-filled-plan/run-sheet.md)
(the r39 candidate `9cd7f951…` reused byte for byte: daemon `597d6ad7…`,
guest kernel `6.1.190-hfs-xz3` build ID `04b09fb2…`, exporter
`4be8a0b9…`; tools pin `8eca67b0` with z35's `pod_fixture.py`
`56a76ffa…`, 045's 2x T6/T7 limits and 145's guard gate order; Fable 5.2
fill review at effort medium: round 1 GO AFTER B1/B2 (`2ab23b4c`), round 2
GO-READY ([review](../20261216-zq3-r40-filled-plan/REVIEW-zq3-r40-fill.md));
merged on `main` `5115541d`). Live family mode (`LiveFamilies` 92). Fresh
volume `864d5558-4f27-42b2-908f-b3a3a0f26bfb`.
Earlier run: [zq3-r39](../20261216-zq3-r39/README.md).

Times are UTC. **Only this README is published.** Everything else stays
private on the workstation (see [Private evidence](#private-evidence)).

**zq3 is not complete.** T5 `mapped-pressure` is still deferred (re-plan
pending), and T11 counts only on the weaker host-exchange basis. No
correlator record is acceptance.

## High-water mark and stop classification

- **High-water mark: T1-T4, T6-T10 and T11 (host-exchange, weaker), in
  this one run.** The old mark was r36's T1-T4, T6, T8-T10. r40 adds T7
  (its first pass) and T11 in its weaker form. Every planned step except
  the deferred T5 ran and held in one run.
- **This run, in short:**
  - Phases 0-9 passed. The daemon `597d6ad7` was qualified again in
    Phase 4 step 1a. READY came 38 s after the launch, and `usable`
    passed.
  - **T1-T4 passed and were released** (`syscall_batch_success` True).
    **R37-1 did not recur.**
  - **T7 passed for the first time** (`t7_pass` True). Both containers
    ran as `container_t`, w1 joined w0's IPC, network, PID and UTS
    namespaces, `sit0` was accepted in both, and `audit_avc` was `[]`.
    The fixture removed both containers and the pod payload. **R39-1 did
    not recur** (z35's fixture).
  - **T6 passed** (`rc=0`, all ten lock checks). It ran after T7 printed
    exactly `True`.
  - **The T9 precondition held**: no T7 container was running, and the
    pre-ARM OBSERVE was `quiesced` with `Leases` 0.
  - **T9 reached `dropped-reply-effect-committed-and-visible`** with
    `armed_domain_blocked` true and `errno_findings` []. m1's re-read
    succeeded, so **R38-3 did not recur.**
  - **T10 FENCED** as accepted. Its post-quiesce counts were all 0.
  - **T11 is counted as "K04 (host-exchange, weaker)"**: `k04_basis`
    `host-exchange` on m1's VIEW_WAIT. The after-loss probe was
    `vacuous`, as designed.
  - **T8 held**: m1 unmounted normally (rc 0, 0 s), and the lock probe
    gave the exact refusal with rc 10.
- **eagain-exit:** there is no `eagain-exit` line in any guest capture. The
  full Phase 11 dmesg starts at `[    0.000000]`, so the ring did not wrap,
  and it has 0 such lines. No `-internal` site printed.
- **Stop classification:** the run was not stopped. Every block ran to
  its own written end, and Phases 11 and 12 ran in full. No case failed.
  **No product defect and no harness defect was found.** One observation
  is recorded as a finding by the sheet's own rule (R40-1, below), with
  no effect on any case.
- **w35's fence did not fire.** `Fenced` was null in every OBSERVE before
  RESTART, and `p11-fence.json` shows `fenced` false with `db_rows` [].
  All 22 recalls COMPLETED. As in r39, this neither confirms nor refutes
  the w35 fence path.

## Authority and GO conditions

No per-run GO was needed: Paul's standing approval of 2026-12-13
(AGENTS.md). The run stood on the reviewed fill (round 1 GO AFTER B1/B2,
round 2 GO-READY) and on the brief's answers. Each was met as follows:

- **(a) Helper-refusal rule:** no helper refused a sheet line.
- **(b) Memory rule:** the Phase 5 re-estimate was recorded only (margin
  +477,920,000 bytes, `short_of_bar` False). The Phase 6 bar, the hard
  gate, passed with margin +398,596,912 bytes.
- **(c) Live family mode:** `Bounds.LiveFamilies` 92 was true in both the
  proposal and the signed enrollment (rc 0 each).
- **(d) Candidate:** `9cd7f951`, tools pin `8eca67b0`. Phase 4 step 1a
  showed `sha256` `597d6ad7…`. Phase 9 showed `6.1.190-hfs-xz3`,
  Enforcing and two mounts.
- **(e) Fill review:** merged at `5115541d`, with no drift on run day
  (`origin/main` was `5115541d`, and the private sheet was `cmp`-equal to
  the published one). The run-day comparison was the orchestrator's (19:04Z,
  rc 0, 0 CHECK lines). It was not reused as a Phase 1 record.

Review RUN-DAY items:

1. **Capped lines.** T7's run line ran in the capped `nohup` form with
   CAP 750, and T6's with CAP 460. Both printed `wrapper rc=0`, so
   neither was cut. T7 ran 19:51:37-19:56:05 (268 s), T6
   19:56:16-19:58:01 (about 105 s).
2. Each capped line's `bg-NAME.out` has its `wrapper rc=` line, so no
   `poll rc=0` without it occurred.
3. **PM:** measured `f1f26bd352d32d2d3bfa8dc098c8ec1c5e8f6a4ac99469714a83e70081552d40`,
   equal to the prediction (83 entries). It was compared before `build`.
4. **T7alone:** `gbudget T7early` said GO, so block 8 ran and the T7alone
   path did not.
5. T7 was decided only on `jf $E/t7-pod.json t7_pass`, which printed
   exactly `True`.
6. **Tool timeouts:** the Phase 1 dispatch (about 8 min), the Phase 3
   hold (480 s) and every line over the tool's limit ran in the `nohup`
   form, each with its own unbounded child and bounded polls. T7 and T6
   used the capped form. The pods wait was not needed. The w35 wait ran
   in the foreground (64 s).
7. **T7-cut wait:** not run (T7 was not cut).
8. **Preserved resources:** `hfs-zq3-zq3-r38-w0` and
   `hfs-zq3-zq3-r39-w0`/`-w1` were never touched. The T9 pods check
   filters on `hfs-zq3-zq3-r40-` only.
9. **Phase 5 by 21:25Z:** `stop-rocky` ran at 19:30:24Z. Rocky was still
   PID 19070 (lstart 14:42:11Z), and f3's boottime was unchanged, at
   Phases 1, 4, 5 (twice) and Checklist B.
10. gitleaks ran from a checkout of current `main`
    (see [Commit](#commit-checks)).

Carried rules:

- **T9 precondition:** the pods block ran before block 9. The pre-ARM
  lease summary was `{"seq":20,"leases":{"Leases":0,"LeaseKinds":null,"LeasesOmitted":null,"rows":[]}}`.
  ARM was never run with an empty `ARM`.
- **eagain-exit:** none.
- **`no-hfs-block` cross-check:** the full dmesg did not wrap.
- **T6:** ran only after `t7_pass` printed exactly `True`.
- **T11 wording:** "K04 (host-exchange, weaker)".
- **Release tokens:** no `ctrl-run/*/stdout.log` was opened. Only the
  sheet's `p10-admission.py` read them.
- **D-4:** T9's re-read went through `tee`, as written.
- **N1:** other-netns PID 766 at Phase 0 and Phase 5, as the sheet
  records.

Time limits:

- The last step (T8) started at 20:00:56Z, before the 22:15Z cutoff.
- No fallback was needed.
- The guest powered off at 20:02:31Z, before 22:45Z.
- The inhibitor `homelabfs-zq3-r40` was listed before Phase 4, before
  `select` and before `stop-rocky`.

## Guard budget verdicts and the chain taken

The launch intent was at 19:30:49.24Z, so the guard's end was 20:30:49.24Z.
Every `gbudget` line printed GO with rc 0:

| Gate | Now | Latest start |
|---|---|---|
| phase9 | 19:32:30Z | 20:22:14Z |
| T1 | 19:33:42Z | 20:08:03Z |
| T2 | 19:39:37Z | 20:08:03Z |
| T3 | 19:43:53Z | 20:08:03Z |
| T4 | 19:48:21Z | 20:07:28Z |
| T7early (charges T7 and T6late) | 19:51:30Z | 20:04:13Z |
| T6late | 19:56:14Z | 20:18:09Z |
| T9 | 19:58:10Z | 20:09:19Z |
| T10 | 20:00:08Z | 20:19:19Z |

The chain was T1-T4, then block 8 (T7, GO), the T6-after-T7 check
(`True`), block 7 (T6), the T9 precondition (met), T9, T10 (FENCED), T11,
and T8. The `gbudget T8` line was skipped, as the sheet says after a
FENCED T10. The matrix ended at about launch + 1821 s (T8 at 20:01:10Z).

## Timeline

| UTC | Event |
|---|---|
| 19:05 | Pre-checks: `origin/main` `5115541d`, sheet `cmp`-equal, two agent keys, inhibitor listed |
| 19:07-19:09 | Phase 0 pass; iormesh check clean |
| 19:09 | Phase 0b: skip (swap 0 used) |
| 19:09-19:18 | Phase 1 (dispatch rehearsal 19:09:40-19:17:49, memgate p1 mem-ok, nightly GO) |
| 19:18 | Phase 1a: fusefs (id 34) and fdescfs (id 33) unloaded |
| 19:18-19:19 | Phase 2 pass; Phase 3 kernel install, observer stage, PM check, pod build |
| 19:19-19:28 | Phase 3 rehearsals (lock, two-container preflight, hold 480 s, snapshot) pass |
| 19:28-19:29 | Phase 4 pass (memgate p4, unsupported-before, observer `597d6ad7`, window, observer key, phase-probe) |
| 19:29-19:30 | Phase 5: gate GO, estimate, one drain, re-estimate, Checklists A and B, select once (19:30:08) |
| 19:30:24 | stop-rocky sent (**Rocky downtime starts**); Stopped by 19:30:28 |
| 19:30:36 | Phase 6 idle and bar pass |
| 19:30:40 | Phase 7 (tap100, volume `864d5558`, k04-baseline) |
| 19:30:48 | Phase 8 bootstrap launched (launch intent 19:30:49.24) |
| 19:31:27 | READY seen; summary `ready` at 19:32:10 |
| 19:32:30-19:33:14 | Phase 9 pass |
| 19:33:42-19:39:31 | T1 `credentials` pass, released |
| 19:39:37-19:43:49 | T2 `sync` pass, released |
| 19:43:53-19:48:16 | T3 `metadata` pass, released |
| 19:48:21-19:51:23 | T4 `namespace` pass, released; status and tick line |
| 19:51:30-19:56:10 | T7: GO, request upload, run (19:51:37-19:56:05), **pass** |
| 19:56:14-19:58:01 | T6 **pass** |
| 19:58:07 | T9 precondition (a) met |
| 19:58:10-19:59:55 | T9: (b) quiesced, ARMED, CALL (`EPROTO` 71), w35 wait 64 s, re-read, classification |
| 20:00:08-20:00:27 | T10: quiesce, post-quiesce OBSERVE, RESTART **FENCED** |
| 20:00:36-20:00:46 | T11: receipt on try 1, after-loss, K04 (host-exchange, weaker) |
| 20:00:56-20:01:10 | T8: m1 unmount rc 0, lock probe rc 10, m1 empty |
| 20:01:20-20:02:59 | Phase 11: evidence, m0 unmount, observer removal, poweroff 20:02:31, child gone 20:02:44, host cleanup, native unmount, window restore |
| 20:03:05-20:03:24 | Phase 12: start-rocky, bhyve 20:03:06, SSH up 20:03:24 (**Rocky downtime ends**) |
| 20:03:32-20:03:58 | Stock check, U2 kernel remove, final f3 state, iormesh VMs, operator key removed |

## Results by phase

- **Phase 0:** pass.
  - argv verify, check-argv, bootstrap check (plan `13ec0bdb`), synthetic
    shape check, 15 pinned hashes, csh lint and fill-helper-pins
    (25 helpers, 4 pins, 0 findings) all passed.
  - p10-dryrun: 49 lines, 0 findings.
  - iormesh: clean (144 processes read, 12 eBPF programs, all systemd's).
- **Phase 0b:** skipped, as the sheet allows. Swap was 0 KiB used on one
  device, with 9,373,274,112 bytes free.
- **Phase 1:** pass.
  - Launch facts, f3 boottime, Rocky PID and lstart, `/dev/vmm` all as
    pinned.
  - Rocky on 741.35.1 (= grub default), Enforcing, keys `48ca9084`.
  - dnf newest #81 (unchanged); nightly gate GO; pod runtime unchanged.
  - Rehearsal dispatch: verdict pass, hold 480 s survived.
  - memgate p1: mem-ok on reading 1.
- **Phase 1a:** `fusefs` (id 34) and `fdescfs` (id 33) unloaded.
- **Phase 2:** pass.
- **Phase 3:** pass.
  - BLS entry `…-6.1.190-hfs-xz3` installed; `next_entry` empty;
    `check --expect stock` ok.
  - PM `f1f26bd3` = prediction; build 83 entries.
  - Lock rehearsal rc 10 (the exact refusal; pass).
  - Two-container pod preflight: w0 and w1 rc 0.
  - SELinux query: `unavailable` (no `seinfo`), as expected.
  - Hold 480 s: pass (480.036 s). Snapshot: pass.
- **Phase 4:** pass.
  - libs, F1 and Rocky pin.
  - memgate p4: mem-ok on reading 1.
  - unsupported-before: PASS.
  - Process observer PASS for `597d6ad7…` (groups [0,0,5]).
  - Window plan `40bb244c`, setup and qualify.
  - Descriptor: fdescfs supported. The window reloaded fdescfs (id 34)
    and fusefs (id 35).
  - Observer key enrolled (authorized_keys `48ca9084` to `c0520951`).
  - Phase-probe rehearsal: pass.
- **Phase 5:** pass.
  - Estimate +328,435,376 bytes (drain recommended).
  - One drain freed 36,980 pages (about 151 MB).
  - Re-estimate +477,920,000 bytes, `short_of_bar` False, `p0b-skipped`.
  - Checklist A: iormesh clean at 19:30Z.
  - Select once: `next_entry` = the hfs entry.
  - Checklist B: all pass.
  - stop-rocky (rc 0, no `tee`).
- **Phase 6:** idle pass; bar pass (+398,596,912 bytes); descriptor equals
  owned.
- **Phase 7:** tap100; volume `864d5558` initialised; k04-baseline rc 0.
- **Phase 8:**
  - READY at 19:31:27 and outcome `ready` (L=2).
  - Both signatures by the watcher (`sign-enroll`, `sign-bind`).
  - `LiveFamilies` 92 true in both the proposal and the enrollment.
  - Batch fill: boot `37c62bab`, mount IDs 416 and 473; batch plan
    `39addfb8`; requests written.
- **Phase 9:** OBSERVE seq 3 pass.
  - Claims Open 0 on both sessions; `probe_retries` 0.
  - Two 9p mounts with `hfs_fdattr`.
  - Enforcing, `6.1.190-hfs-xz3`, LSM and SELinux init lines, no hfs block
    line.
  - m0 label `nfs_t`; `virt_use_nfs` on.
  - Guest tick ratio 1.0001 (verdict ok, one-shot tick, HZ 250).
- **Phase 10:** see [Cases](#cases).
- **Phase 11:** FENCED branch, steps 0-10, all complete.
  - Final 984 timing: 20 samples, net median 0.357 s, max 0.737 s,
    `failed_calls` [].
  - ETIMEDOUT scan: none in any file.
  - Both evidence tars complete on the first try (52 and 18 members).
  - Tick join: ratio 1.0000 over 1118.9 s.
  - Guest unmounts: m0 rc 0 in 0 s (m1 was unmounted by T8); no new
    block line.
  - Observer key removed on Rocky (`restored_pre_run` true, `48ca9084`).
  - `next_entry` empty.
  - AVC: `<no matches>`.
  - Full dmesg starts at `0.000000` (486 lines).
  - Guest gone 13 s after the poweroff.
  - `host.py cleanup`: tap and vmm destroyed; UEFI vars unchanged
    (`715d4bee`).
  - Native unmount rc 0; `p11-unmounted`.
  - f3 observer key removed (only `rocky-known_hosts` left).
  - Window restore: `mount_restored` true, fusefs retained by plan.
- **Phase 12:** pass.
  - Rocky up on stock `5.14.0-741.35.1.el9_9`; `check --expect stock` ok.
  - No relabel reboot (vm-bhyve run 1 only; `/.autorelabel` absent).
  - U2 removed every `6.1.190-hfs-xz3` file and
    `/etc/homelabfs/installed-admission-v1.json`; `kept` [].
  - Operator key copy removed.

## Cases

| Case | Result | Key facts |
|---|---|---|
| T1 `credentials` | **pass, released** | baseline seq 4; probe 201.58 s; retained seq 5 (no wait); correlate accepted; release 116.36 s; post-release seq 7, m0 Open 0, Holds null; 8 recalls (all RELEASE, DOMAIN), 98 advances, 9 self-admissions |
| T2 `sync` | **pass, released** | next 127.71 s; release 94.36 s; one ALL-scope RELEASE recall (19:40:53, acks 10, max_blocked 1.05 s) COMPLETED |
| T3 `metadata` | **pass, released** | next 154.82 s (incl. the `hfs_fdattr` peer rename); release 78.13 s |
| T4 `namespace` | **pass, released** | next 56.53 s; release 59.31 s; sequences 4-19 as expected; `syscall_batch_success` True |
| T5 `mapped-pressure` | **deferred** | re-plan pending; not run |
| T7 pod | **pass (first time)** | 19:51:37-19:56:05 (268 s); `t7_pass` True, `failures` [], `audit_avc` []; w0 and w1 `container_t:s0:c731,c914` (memory.max 268435456, pids.max 64, no swap limit file, swap off); w1 shares w0's ipc, net, pid and uts namespaces; `sit0` accepted in both (`IPV6_SIT=y`, DOWN, no address); after: enforcing, rootfs unchanged; cleanup removed both containers and the payload |
| T6 lock | **pass** | `rc=0`, verdict pass; all ten checks run; no crashes and no close errors |
| T9 lost reply | **expected classification** | precondition: running=0 conmon=0; pre-ARM seq 20 `quiesced` true (Leases 0, Reservations 0, Recall false, Matches true, lease rows []); ARMED seq 21 at 19:58:19; CALL 5.95 s, `mkdir` errno 71 (not retried); post-CALL seq 22 Leases 0, Recall false, m0 Entries 4, Holds null; w35 wait 64 s (call end 19:58:25, re-read 19:59:36); re-read 13.74 s: m1 directory present, listing match; m0 `lstat` and listing errno 13; `dropped-reply-effect-committed-and-visible`, `armed_domain_blocked` true (errno 13), `errno_findings` [] |
| T10 restart | **FENCED (accepted)** | quiesce completed 5.44 s (m0 open errno 13, m1 open and syncfs 0); post-quiesce seq 23: Leases 0, Reservations 0, Tickets 0, Recall false, Matches true, Fenced null, lease rows []; m0's VIEW_WAIT block line present (not needed: the RESTART was not refused); RESTART seq 24 FENCED (step suspend, UNAVAILABLE); runtime stderr "controlled C9 restart fenced the native owner" |
| T11 after loss | **K04 (host-exchange, weaker)** | receipt on try 1: `runtime_exit` 1, runtime not running at guard exit, exporter 49442 alive, `breach` null, 1779.2 s; after-loss 0.75 s: m1 `lstat`, listing and create all errno 13 (`io_refused` true); m1 block line `VIEW_WAIT (-112), exporter ERROR 5` at guest 1771.07 s; `k04_refusal_observed` true, `k04_basis` `host-exchange` (VIEW_WAIT, reached the exporter, valid), probe validity `vacuous` |
| T8 lock refusal | **pass** | m1 listed; `umount` rc 0 in 0 s; no new block line; probe rc 10, "Refused: exact mountpoint, 9p source and mount ID required", ten checks not run; `ls -A m1` empty |

Recalls (whole run): 22, all COMPLETED: 21 `RELEASE/VIEW_RELEASE` (20
DOMAIN, one ALL in T2) and one `CALL_CONFLICT/MKDIR` (ALL, in T4; R40-1).
There were 285 advances and 45 self-admissions, and no `EXPECTED_TARGET`.
Admission times: T1 6.9 s, T2 9.7 s, T3 7.4 s, T4 7.5 s. No
`deadline_hit` and no `ETIMEDOUT`. The guest tick ratio was 1.0001 before
T1, 0.9999 after T4 and 1.0000 joined; the clock pair agreed within
0.02 s (guest 1088.817 s against workstation 1088.833 s).

## Findings

### R40-1: one CALL_CONFLICT recall in T4 with no qualifying peer re-check line (observation by the sheet's vj4 rule; no effect on any case; a vj4 self-exemption failure is not excluded, see the [R40-1 note](../../R40-1-call-conflict-in-T4.md))

Facts:

- `recalls-p11.txt` lists one `CALL_CONFLICT/MKDIR` recall, ALL scope,
  requesting domain m0 (`8bb5c73c…`), started 19:48:41.54Z, COMPLETED
  after 6.27 s with acks 10 and `max_blocked_us` 0.
- It fell inside T4's `next` (dispatched at 19:48:31Z by the RUN-LOG entry of the `bg-t4-next.sh` `nohup` line, one second resolution; 56.53 s). T4
  passed and was released.
- Mapped to guest uptime with T3's release clock sample (guest boot at
  about 19:30:56.28Z), the window from the start to 1 s after the end is
  1065.26-1072.53 s. The full guest dmesg has no `9p-hfs` line between
  991.79 s and 1171.78 s. So neither session logged an `attribute
  re-check failed` or `observation re-check failed (view moved past the
  granted lease)` line in that window.
- The sheet's rule: a CALL_CONFLICT recall is expected only with such a
  line from the other session; without one it is a finding against vj4,
  and the rule can only over-report.
- r39 had no CALL_CONFLICT recall.

Analysis (task 745, [note](../../R40-1-call-conflict-in-T4.md)): the
`namespace` case runs entirely on m0 and has no cross-domain step; the
MKDIR is its leaf `mkdir-exclusive`, the first mutation after the
admission. The conflicting lease was most likely m1's observation lease
from the admission's own `stat-root[1]`, with its release still queued
(no guest line). Not proven: it cannot be told apart from a vj4
self-exemption failure (m0's own admission lease) without a recall-history
field naming the conflicting lease, which is deferred. The sheet's rule
stays unchanged and R40-1 stays a finding.

Classification: an observation recorded by rule. It is not a product or
harness defect as far as this run shows, but a vj4 self-exemption failure
is not excluded; see docs/lab/R40-1-call-conflict-in-T4.md
([note](../../R40-1-call-conflict-in-T4.md)). R40-1 stays an open finding.

### Every eagain-exit line

None. Checked in:

- each release's dmesg (T1-T4: 0 eagain or blocked lines);
- `t8-block-*` and `p11-block-*` (only the four expected T9/T11 block
  lines);
- the full Phase 11 dmesg: it starts at `[    0.000000]` and has 0
  `eagain-exit` lines.

No `-internal` site printed.

### Not findings (recorded)

- **Four guest block lines, all expected:**
  - m0 at guest 1649.02 s: "blocked by uncertain control result on CALL
    (-71), exporter ERROR 1", plus the worker-stopped line at VIEW_WAIT
    (-112, exporter ERROR 1). This is T9's armed lost reply.
  - m1 at 1771.07 s: "VIEW_WAIT (-112), exporter ERROR 5", plus the
    worker-stopped line. This is T11's loss, and the K04 basis.
- **Peer re-check lines during T1-T4** (18 lines, all m0's session):
  "attribute re-check failed (target moved / recall completed at the same
  target)", "observation re-check failed (view moved past the granted
  lease); acquiring again", and one "VIEW_ACQUIRE GRANTED at fence 9 is
  not current (mount fence 8, view LIVE); querying again" at 573.10 s.
  These are the designed retry paths, and every case passed.
- **Two dmesg lines at T7's container starts** (guest 1245.27 s and
  1252.61 s): "SELinux: mount invalid. Same superblock, different security
  settings for (dev cgroup2, type cgroup2)". There was no AVC, and the
  containers ran (as in r39).
- **`systemd-tmpfiles-clean`** ran at guest 900.0-905.4 s, during T2's
  run. No recall window lines up with it.
- **T10's RESTART returned `refresh_error` UNAVAILABLE**, as FENCED does.
- **R37-1 did not recur** (T1 passed with no guest `EAGAIN`).
- **R38-3 did not recur** (m1's re-read succeeded, `Recall` stayed false,
  and T10 FENCED).
- **R39-1 did not recur** (`audit_avc` [], no T7 failure).

## Memory margins

| Point | Reading |
|---|---|
| memgate p1 (19:17:52) | mem-ok on reading 1: free 2,288,382 pages (margin 2,026,238), counted 3,576,245 (sum margin **2,658,741 pages**); ARC 4,197,683,440, c_min 527,494,912 |
| memgate p4 (19:28:55) | mem-ok on reading 1: free 2,246,807 (margin 1,984,663), counted 3,531,735 (sum margin **2,614,231 pages**) |
| Phase 5 estimate (19:29:43) | active_based 15,092,385,456 bytes, margin **+328,435,376**, drain recommended |
| Phase 5 drain (19:29:49) | free +36,980 pages (about 151 MB); wired 1,230,464 to 1,194,745; uma_free 239,326,926 to 93,026,246 |
| Phase 5 re-estimate (19:29:52) | 15,241,870,080 bytes, margin **+477,920,000**, `short_of_bar` False |
| Phase 6 bar (19:30:36) | reclaimable 15,162,546,992 vs 14,763,950,080, margin **+398,596,912 bytes** (hard gate, pass) |
| Guard peaks (T11 receipt) | runtime RSS 56,582,144; exporter RSS 477,454,336; disk 37,429,760; `breach` null |
| Rocky after restore | free 11,176 MiB of 11,697, swap 0 used |

Swap on f3 stayed at 0 throughout.

## Rocky downtime

- ACPI shutdown sent at **19:30:24Z**; vm-bhyve logged the exit at
  19:30:27Z; Stopped by 19:30:28Z.
- bhyve started at 20:03:06Z (run 1 only, no relabel reboot); SSH up at
  **20:03:24Z**.
- **Downtime: 33 min 00 s** from the stop request to SSH (32 min 39 s
  with no Rocky bhyve process).

## Final state (20:03:58Z)

- **Rocky:**
  - Running, bhyve PID 60974 (lstart 20:03:06Z), boot ID
    `c8b44230-c53d-4f6e-909c-e188d6f8afa2`.
  - Release `5.14.0-741.35.1.el9_9`; grub default 741.35.1;
    `saved_entry` stock; `next_entry` empty.
  - `check --expect stock` ok (problems []); U2 then removed every
    `hfs-xz3` file.
  - Enforcing; `/.autorelabel` absent.
  - authorized_keys `48ca9084` (pre-run).
  - Nothing was written to Rocky `/home`.
  - r38's and r39's preserved T7 containers are untouched. r40's T7
    containers were removed by the fixture itself after its pass.
- **f3:**
  - Same boot, `boottime` 1796721150.
  - `vm list`: rocky Running (60974); freebsd, iom1-3 and hfs-test0-2
    Stopped.
  - `/dev/vmm` rocky only; tap100 gone; no fdescfs or fusefs mount.
  - `fdescfs.ko` (id 34) and `fusefs.ko` (id 35) stay loaded by the
    reviewed plan, so a later run in this f3 boot meets D1 again.
  - zroot ONLINE, 340G free.
  - The observer directory holds only `rocky-known_hosts`.
  - Left as evidence: `/var/tmp/hfs-validation-xz3/zq3-r40`,
    `/var/tmp/hfs-20261216-zq3r40-fdq` and
    `/var/tmp/hfs-fdescfs-windows/zq3-r40`.
- **Rocky leftovers (as the sheet says):** `/root/hfs-zq3-zq3-r40-*`,
  `/var/tmp/hfs-zq3-zq3-r40` and the kernel state journal.
- **Operator key copy:** removed at 20:03:58Z (`rm` rc 0; directory
  empty). It was never read, printed, copied or committed.
- **iormesh:** VMs Stopped at Phase 1, Phase 5 and Phase 12; never
  started or touched by the run. No iormesh session was reachable
  (recorded as the brief says); the orchestrator tells it that the
  window is over.
- **Received sink:** never touched.

## Deviations (operator)

- **OD-1: `L` was not persisted at first.** My per-line wrapper persists a
  plain `VAR=…` line into `vars.env`, but it skips lines that write
  `vars.env` themselves. The `L=` line's comment names `vars.env`, so it
  was skipped. `seqinit` then refused with an empty `L` (`p10-seq:
  refused`, nothing written). I persisted `L=2` from the same helper and
  ran `seqinit` once more, as the sheet allows ("obs-seq.log starts at
  2"). The `p10-requests.py` line, which does not use `L`, had already run
  between the two `seqinit` lines.
- **OD-2: Phase 3 block 4 line numbers.** I fed the block's BEGIN comment
  to the wrapper (a no-op) and ran `hold-source` through the `nohup` form
  under the name `p3-hold` (rc 0). The hold line itself then ran as
  `p3-hold2`. Each line ran exactly once; only the background job's name
  shifted (RUN-LOG 19:20Z).
- **OD-3:** one prose line of the sheet (Phase 12) was fed to the wrapper;
  bash refused it with a syntax error, and nothing ran.
- **OD-4:** the wrapper also wrote T9's local helper variable `c` (the
  CALL file's mtime) into `vars.env`. It is harmless and no later line
  uses it.
- **Long lines ran under `nohup`** through the same per-line wrapper, with
  bounded foreground polls (each 160 s at most): the rehearsal dispatch,
  the 480 s hold, every `basewait`, probe or `next`, `retainwait` and
  release, the lifecycle steps, both guest unmounts, the child wait and
  `rockywait`. T7 and T6 used the capped form. No Monitor, timer or
  notification was waited on. The Phase 8 launch ran in the shell tool's
  background mode, as written; its completion notice arrived after the
  summary wait and was not used.
- **Phase 8 block 2a** ran with its full bounds (540 s and 300 s) in the
  foreground; they returned in 35 s and 40 s.

## Gaps

- T5 is deferred, so zq3 is not complete.
- T11 counts only on the weaker host-exchange basis: a refused VIEW_WAIT,
  not a refused guest write reaching the host. The after-loss probe was
  `vacuous`, as designed.
- w35's fence path was not exercised: no recall waited on a silent
  participant.
- R40-1's source is most likely m1's admission lease but not proven
  (task 745): the recall history does not name the conflicting lease.

## Next steps (not started; each needs its own review)

1. **T5 re-plan** (mapped-pressure), the last unrun planned step.
2. **A stronger T11 basis** (a refused guest write reaching the host), if
   K04 is to count without "weaker".
3. **R40-1:** done by task 745 ([note](../../R40-1-call-conflict-in-T4.md)):
   no rule change. Settling it needs a deferred recall-history field naming
   the conflicting lease.

## Commit checks

The staged diff was scanned for the two private-key header strings (none
found). gitleaks ran on the staged diff with `.gitleaksignore` from a
checkout of current `main`. Files were staged by exact path.

## Private evidence

Nothing below is published. All of it is on the workstation under
`/home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/`:

- `evidence/`:
  - `RUN-LOG.md`;
  - every pass, reading and OBSERVE (`observe-p9.json`, `obs-*.json`,
    `t9-*.json`, `t10-*.json`);
  - `t7-pod.json`, `t7-sit.json`, `t6-lock.*` and `t9-pods-1.txt`;
  - `t11.json`, `t8-*`, `recalls-*`, `p10-*`, `p11-*` (including
    `p11-guest-dmesg.txt`) and `p12-*`;
  - `bg-*.sh`, `bg-*.out` (the `nohup` and capped lines);
  - `f3-evidence.tar` and `f3-window-evidence.tar`;
  - the tick-rate files;
- `bootstrap-run/`, `ctrl-run/` (its `stdout.log` files hold release
  tokens and were never opened), `vars.env`, and the `p0-`/`p5-iormesh-*`
  checks.
