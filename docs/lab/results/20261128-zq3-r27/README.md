# zq3-r27: zp4 gets T1 through its whole guest probe, READDIR included; then the correlator refuses the case because in-case recalls raised m0's domain fence (2026-11-28)

Run sheet: [filled plan](../20261128-zq3-r27-filled-plan/run-sheet.md)
(fill merge `107efd2`; tools snapshot `a10730c`).

Candidate: the r27 rebuild `63b9060b…` ([xz3-20261128-r27](../../../../tools/integration/artifacts/evidence/xz3-20261128-r27/README.md)):
- the go1.27.4 zp4 daemon `3e7dc2a2…` (a READDIR result carries the listed directory's attributes; `guestbridge` refuses one without them), first run;
- the window artifacts rebuilt with it (`controlledruntime.test` `0ca744a0…`, `fdescfs-namespace` `972428f0…`);
- the guest kernel, build ID `899cc101…`, byte-identical to zq3-r26's;
- the exporter `8cadae40…` (zq3-r21's bytes, seventh run).

`hfs_fdattr` was enabled on both mounts. Times are UTC. Private evidence:
`/home/paul/tmp/claude/hfs-xz3-20261128-r27/zq3-r27-fill/evidence` (run log `RUN-LOG.md`).

## Before the run

- Paul gave the final GO at about 15:02Z ("GO now + copy key"): run today with no refresh. That covered A1-A8, including the Phase 1a unload, T7, the Rocky stop, the controlled launch and both signatures by Claude through the watcher. The fill's facts are from 14:28:45Z, after the 2026-11-27 22:55Z nightly dnf run (no new transaction, #69). T5 stays deferred.
- The operator key was in the fill's `operator/` before the run. Only `sign_watch.py` used it, through the signer. The operator checked only its mode, owner, link count and size (`600 paul 1 119`), and never read it.
- Rocky ran zq3-r26's Phase 12 incarnation (PID 98423, boot `38450180-…`).
- iom1-3 were Stopped through the whole run, and the sheet never touched them.
- f3 swap was 0, so there was no Phase 0b.
- `main` had moved from `a10730c` to `107efd2`; over the pinned tool paths the diff touched only two README files, so no pin changed.

## Outcome

Phases 0 to 9 passed. Phase 4 step 1a qualified the new zp4 daemon, and Phase 9 started 66 s after READY. **T1 (`credentials`) ran its whole guest probe for the first time in any zq3 run.** Every probe syscall returned what the case expects, every retention `lstat` passed, and **the inventory's `os.listdir` of the leaf, the READDIR that failed in zq3-r26 (R26-1), returned the four payload names**. guest.py reported `syscall_success: true` and `payload-retained-awaiting-correlation`. No `malformed READDIR page` line appeared, no READDIR claim was left open, and no charge-pressure round ran. **zp4 fixed R26-1.**

The host correlation step then refused the case: `correlate.py case` stopped with **"admitted domain phase/fence changed between baseline and retained"**. During T1, four recalls on m0's domain raised its admitted fence from 1 to 5 (revision 4 to 40). The correlator requires each domain's `(session, phase, fence)` to be unchanged between the case's two OBSERVEs (**R27-1**, new, a correlator rule). Per the sheet, a correlator refusal leaves the payload retained and stops the matrix. T1 was neither correlated nor released, and T2 to T11 did not run. Phase 11 took the guard-SIGTERM branch, and restoration was clean. **Rocky was down for 9 min 13 s** (9 min 29 s to SSH; zq3-r26: 9 min 19 s). T1's probe ran 193.6 s of that.

| Phase | UTC | Result |
|---|---|---|
| 0 | 17:29:40-17:30:16 | passed |
| 1 | 17:30:19-17:30:43 | passed (nightly gate GO at 17:30Z) |
| 1a | 17:30:59-17:31:08 | passed (fusefs id 44, fdescfs id 43, `rc 0` each) |
| 2 | 17:31:12-17:31:28 | passed |
| 3 | 17:31:38-17:32:58 | passed (non-default kernel entry, PM `34a71569…`, 82 entries) |
| 4 | 17:33:04-17:34:29 | passed (step 1a qualified `3e7dc2a2…`, pid 38073) |
| 5 | 17:34:48-17:35:40 | passed (gate GO at 17:34Z, UMA drain, one-shot select, Rocky stopped 17:35:32-17:35:36Z) |
| 6 | 17:35:47-17:35:53 | passed (margin 0.24 GB) |
| 7 | 17:35:58-17:36:04 | passed |
| 8 | 17:36:09-17:37:52 | passed (launch 17:36:16Z, READY 17:36:50Z, `usable`, L = 2) |
| 9 | 17:37:56-17:38:11 | passed |
| T1 `credentials` | 17:38:20-17:41:55 | **guest probe passed** (`syscall_success` true, inventory `listdir` passed); **correlation refused** (R27-1); not released |
| T1 case-failure capture | 17:42:07-17:42:39 | completed (failure OBSERVE seq 6, `fenced: false`, owner snapshots complete) |
| T2 `sync`, T3 `metadata` (s64 peer-rename guard), T4 `namespace` | - | unrun (T1 not correlated) |
| T5 `mapped-pressure` | - | unrun (deferred, re-plan pending) |
| T6, T7 (pod), T9, T10, T11, T8 | - | unrun (T1 not correlated) |
| 11 | 17:42:55-17:44:38 | completed (guard-SIGTERM branch) |
| 12 | 17:44:42-17:45:27 | completed; Rocky on stock 741.27.1, custom kernel removed |

The times come from the wrapper's per-line UTC stamps and the evidence files. Every wait was a bounded loop in the foreground. The nightly gate gave GO at 17:30Z and again at 17:34Z, far ahead of the 21:25Z bound.

**What held:**
- **Phase 0:** all pins passed, and so did `argv.py verify`, `check-argv`, `bootstrap.py check` and the synthetic batch check (four cases, `mapped-pressure` deferred, `fd_attr` true). The workstation ssh was still `d4c70b09…`.
- **Phase 1:** every fact matched the 14:28:45Z facts:
  - f3 boot `1794574308`, Rocky PID 98423 (lstart Sat Nov 28 10:38:08 2026), boot `38450180-…`, UEFI vars `7c270026…`, swap 0;
  - iom1-3 Stopped, no k3s VM, `/dev/vmm` = `rocky`;
  - Rocky runs `741.27.1` = grub default = `saved_entry`, with `next_entry` empty;
  - stamp `2026-11-28`, dnf #69 (`dnf_unchanged: true`), `pod-runtime-unchanged: True`.
- **Phase 3:** the kernel entry `b26c0ac5…-6.1.190-hfs-xz3` was added as a non-default entry, and `check --expect stock` passed. The pod rootfs manifest is the predicted `34a71569…` (82 entries).
- **Phase 4:**
  - **step 1a qualified the new zp4 daemon `3e7dc2a2…` on its first f3 run** (`p4-observer.py` `pass: true`: uid/gid 0, groups `[0,0,5]`, pid 38073, stderr empty);
  - the window plan `2d9798e1…` was set up and qualified, and fdescfs was supported;
  - fusefs was loaded (fdescfs id 44, fusefs id 45);
  - the observer key was enrolled (`EA` `6cd64dab…`).
- **Phase 5:** the estimate margin was +0.10 GB, so the UMA drain ran and freed about 0.22 GB. `select` set only the one-shot `next_entry`, and the stock default stayed. `stop-rocky` ran from 17:35:32Z to 17:35:36Z.
- **Phase 6:** passed with a 0.24 GB margin (15,008,633,984 bytes).
- **Phase 8:**
  - launch at 17:36:16Z, READY at 17:36:50Z (34 s);
  - both signatures by the watcher (`"watcher": "signed"` ×2);
  - mounts 391 and 408;
  - `usable` passed with L=2;
  - the exporter launched cleanly, and `exporter.stderr` and `runtime.stderr` stayed empty.
- **Block 2a (R22-2 stays fixed):** the driver started in the background at 17:36:13Z. The bounded `grep READY` poll returned at 17:36:53Z, and READY was logged as seen at 17:36:57Z. The `summary.json` wait returned at 17:37:36Z, and Phase 9 started at 17:37:56Z (`late_after_ready: false`). The background task's completion notice was never waited for.
- **`hfs_fdattr`, seventh VM run:** both mountinfo rows read `rw,cache=mmap,hfs_fdattr,msize=65536,trans=virtio,version=9P2000.L.hfs1.4`.
- **Phase 9:** passed, with 3499 s of guard budget left (guard end 18:36:16Z):
  - OBSERVE seq 3, `Open 0` on both providers, view controller Leases 0 and Tickets 0;
  - Enforcing, enforce 1, and `SELinux:  Initializing.` present (the `LSM: initializing` grep matched nothing, as before);
  - `no-hfs-block`.
- **T1's guest probe passed end to end** (zp4, hp4, gn4, km4, sj4, s64). Admission took 8.91 s, with the largest gap 2.06 s at `open-root[0] → stat-root[0]`. All 27 probe syscalls returned 0, and the six access children gave their designed outcomes:
  - child 1 (uid 41001, groups `[42001,42002,42003]`) read `group-secret`; child 2 got `EACCES` (`"syscall": "open"`, designed);
  - **the 1024-group child (pid 2735, uid 41001, 1024 groups) read `full-group-tail`, status 0** (the R23-1/R24-1 point, passed again);
  - the next child got `EACCES` opening `group-tail` (designed);
  - the `setgid` child reported `[41001, 42002, 416]`;
  - the `sticky` child's `unlink` of `owned` got `EPERM` (designed);
  - the s64 fd-based `fstat`, `chmod-special-bits`, `chown-clears-special-bits` calls returned 0;
  - **the retention inventory passed:** every payload `lstat` (6 entries), the leaf `fstat`, and **the `listdir` of the leaf, which returned `["group", "group-tail", "setgid", "sticky"]`**;
  - guest.py's terminal record: `syscall_success: true`, `payload_retained: true`, no uncertain children. The controller recorded `payload-retained-awaiting-correlation` after 193.6 s.
- **zp4 did what it was built for.** No `malformed READDIR page` line, no `QUERY timeout on READDIR` line and no READDIR claim left open: both provider ledgers showed `Open 0` and an empty `Pending` at the retained (seq 5) and failure (seq 6) OBSERVEs. The forwarder's retained log no longer held the READDIR reply by then (it keeps only the most recent entries: 4 PROCESS_EXIT and 2 LOOKUP), so the reply's attributes could not be read back directly. The guest's successful listing is the evidence: `hfs_iterate` decodes the directory attributes before any entry, so a null would have blocked the session as in zq3-r26.
- **hp4 and gn4 held again.** No `retired under charge pressure` line, so no `view retire` errno of any kind, no `charge still failed after the retry` line and no ENOSPC. The view controller held **Leases 0 and Tickets 0** at every OBSERVE around T1 (seq 3, 4, 5 and 6; zq3-r26: 1/4 at its failure OBSERVE, from its blocked session).
- **xf4 and vj4 still work, with one exception (R27-2).** `recalls.py` reported:
  - `advances` 34 and `self_admissions` 11 (zq3-r26: 33 and 4);
  - 6 recalls, all DOMAIN and COMPLETED: the 2 bootstrap `RELEASE/VIEW_RELEASE` recalls (17:36:37Z on m0 `e13fba3f`, 5.2 s; 17:36:43Z on m1 `b9616211`, 6.2 s), then during T1 on m0 three `RELEASE/VIEW_RELEASE` (17:39:23Z 8.5 s, 17:39:39Z 8.6 s, 17:40:46Z 7.5 s) and **one `EXPECTED_TARGET/VIEW_ACQUIRE`** (17:39:32Z, 5.1 s);
  - no CALL_CONFLICT recall.
- **No guest WARNING or BUG, no AVC, no host fence.** `t-fail-fence.json` and `p11-fence.json` both report `fenced: false`, and `runtime.stderr` and `exporter.stderr` are empty.
- **Unmounts after the guard stop:** m0 `rc 0` in 1 s, m1 `rc 0` in 1 s, with no new block line (R13-1 stays fixed).
- **Phase 12:** Rocky started on stock `741.27.1`, with one vm-bhyve run and no relabel. U2 removed the test kernel.

## R27-1 (new): the correlator refuses a passed case because in-case recalls raised the domain fence

**What happened.** The baseline OBSERVE (seq 4, 17:38:22Z) and the retained OBSERVE (seq 5, 17:41:52Z) were both `OBSERVED`, `complete` and `SERVING` on the same runtime, cut and epoch. Both had one unfenced admission with the plan's boot ID and provider nonce. The admitted domains differed:

| OBSERVE | m0 `e13fba3f` (phase, revision, fence) | m1 `b9616211` |
|---|---|---|
| Phase 9, seq 3 | REOPENED, 4, 1 | REOPENED, 4, 1 |
| T1 baseline, seq 4 | REOPENED, 4, 1 | REOPENED, 4, 1 |
| T1 retained, seq 5 | **REOPENED, 40, 5** | REOPENED, 4, 1 |

`correlate.py` (`d20f9753`) `check_pair` compares `admission_of` for both OBSERVEs, and `admission_of` returns each domain as `[session, phase, fence]`. A fence change therefore raises `Refused("admitted domain phase/fence changed between …")` before any other check runs. The controller state was not changed: `release` was never run, so the payload stays in the leaf `zq3-zq3-r27-credentials` on the run's disposable volume on f3 (under `/var/tmp/hfs-validation-xz3/zq3-r27`), kept as evidence.

**Why the fence moved.** The fence rose by exactly the number of recalls on m0's domain during T1: three `RELEASE/VIEW_RELEASE` and one `EXPECTED_TARGET/VIEW_ACQUIRE`, all COMPLETED. The bootstrap recall gave each domain fence 1 before Phase 9. A completed recall reopens the domain under a raised fence. That is the designed behaviour, not a fault: the domain stayed `REOPENED`, the admission stayed unfenced, and every claim reached `TERMINAL`.

**What the evidence shows:**
- **This is the first time `correlate.py case` ran on a real case.** No earlier zq3 run got T1 through to `payload-retained` (zq3-r7 to zq3-r26 all stopped inside T1 or earlier). The equality rule dates from before recalls existed during cases. Since je4, lease releases start RELEASE recalls during cases: zq3-r25 and zq3-r26 also had 2 in-case recalls on m0, so they would have met the same refusal.
- **T1's guest side passed on its own terms.** Every syscall, every retention check and the READDIR passed. The refusal is a host-correlation rule, before the correlator compared journal positions, ledgers or the transport.
- **No host fault.** No fence, no stderr, no block line during T1, `Open 0` on both providers, and view controller Leases 0 and Tickets 0.

**Effect.** T1 has no correlation record and was not released. T2 to T11 did not run. The T3 s64 peer-rename guard, T4's link(2) and READDIR, T7 (pod) and hh4/dh4 in T9-T11 still have no real run.

**For the fix (task to file):** decide what the correlator should accept for an admitted domain across one case. One option is the same sessions and boot/provider, `fenced` false, the phase `REOPENED` at both ends, and the fence non-decreasing, rising by exactly the number of COMPLETED recalls for that domain that the retained OBSERVE's `controller.recalls` history places between the two OBSERVEs. Then add a red-first test from this run's two OBSERVEs (`obs-credentials-baseline.json`, `obs-credentials-retained.json`). The same rule applies to the release check and to the next case's baseline (`check_pair` is shared). This is a design decision for review, not a run-time edit.

**Follow-up (task 2q4, decided rule).** `check_pair` now always checks the admitted domains against the recall history, also when nothing moved: an unchanged admission after completed recalls on a domain would be a stale observation (review round 1). Every domain must keep its session and phase. A moved fence needs `REOPENED` at both ends and may only rise. Each domain's fence change must equal the number of recalls that completed with that domain as a participant between the two OBSERVEs. A completed recall advances exactly its participants' fences by one (viewcontrol `advanceFences`). Both OBSERVEs must carry `controller.recalls`, which every admitted daemon has (ce4). The recalls in between are the retained history's last records, as many as the `total` difference. The record before them must be the baseline history's newest, so no omitted or evicted record can hide a recall. It refuses when a recall was OPEN at the baseline, or when one in between was not COMPLETED or fenced a participant. It also refuses a fence that rose further, rose without a recall, or fell, and a completed recall with no rise. Revisions and absolute fence values are not compared. The record's summary adds `admission_retained` and `recalls_completed`. With this run's two OBSERVEs, the correlator now writes the case record (m0 four recalls, fence 1 to 5; m1 none, fence 1), and the controller's `release_request` binds the record (checked offline on a scratch copy; nothing was dispatched). The red-first tests use `tools/lab/retained9p/testdata/r27/observe-domains.json`, which holds only these domains and recall histories, with the session and recall UUIDs replaced by placeholders. `correlate.py` changed, so the next fill must re-pin it.

## R27-2: one EXPECTED_TARGET recall during T1 (xf4)

`recalls.py` found one `EXPECTED_TARGET/VIEW_ACQUIRE` recall on m0 (17:39:32Z, scope DOMAIN, 5.1 s, COMPLETED, 5 ACKs, no BLOCKED wait). The sheet records an EXPECTED_TARGET recall as a finding against xf4 (tj4/wj4). zq3-r21 to zq3-r26 had none. It lines up with this sequence of m0 guest lines (printk seconds):

| printk s | Line (session `e13fba3f`, m0) |
|---|---|
| 189.413372 | `observation VIEW_ACQUIRE advance not adopted (view moved or not a candidate); releasing that lease and acquiring without advance` |
| 189.413382 | `observation re-check failed (view moved past the granted lease); acquiring again before releasing it` |
| 195.202440 | `observation re-check failed (VIEW_ACQUIRE BLOCKED for the target before a reinstall); acquiring again at once` |
| 205.679190 | `attribute re-check failed (recall completed at the same target); re-stamped` |

Every one of these was handled: no errno reached the probe, and the case continued. The recall cost about 5 s, so this is a minor finding: record it, not a stop. The other four `9p-hfs` lines in the boot are the expected post-guard-stop pairs for both sessions (`blocked by uncertain control result on VIEW_WAIT (-112), exporter ERROR 5` and `view control worker stopped, error -112, exporter ERROR 5`, printk 401.05 s).

**Cause (task 3q4, from this evidence and the code).** The guard SIGTERM (17:43:03Z) and the guest's `-112` lines (printk 401.05) put printk 0 at about 17:36:22.5Z, within a second. On that clock the four lines fall at about 17:39:31.9, 17:39:31.9, 17:39:37.7 and 17:39:48.2Z. Against the recall history (`recalls-p11.json`):

1. **Before 189.4 s:** an m0 observation captured its cacheless view and sent `"advance": true` while the `RELEASE/VIEW_RELEASE` recall `d7cf0f38` (17:39:23.7-17:39:32.2Z) ran. With a recall running, the host does not advance (xf4 condition 2, `internal/viewcontrol/advance.go`). The ticket stayed PENDING without starting its own recall.
2. **189.413 s:** the recall reinstalled m0's view, and the readmitted ticket was granted by advance on the then-current cut. The cut had moved again after the recall's INSTALL_FINAL, so the grant matched neither the request's expected target nor the view's new one. The guest correctly refused to adopt it (`-EXDEV`, unadopted, never published). But `hfs_mmap_observe_lease` then set `attempts->no_advance` for the rest of the syscall (line 1).
3. **189.413 s, the retry:** it captured the reinstalled view and went without advance (line 2 is the ie4 note for the held unadopted lease). Its expected target, the recall's install, was already stale, so the host ran the mismatch recall `d2901add` (EXPECTED_TARGET, 17:39:32.7Z, 5.1 s). It then answered BLOCKED for the old expectation: `controller.recalls.blocked` holds exactly one `EXPECTED_MISMATCH` (17:39:37.87Z, ticket `…/3`).
4. **195.2 s:** the 1h4 path saw the reinstall and acquired again at once (line 3), and that acquisition was granted.
5. **205.7 s:** the next `RELEASE/VIEW_RELEASE` recall `0e166457` (17:39:39.6-17:39:48.2Z) ended at an unchanged target, and an attribute re-check re-stamped (line 4, as designed).

**Defect, not an over-count.** The refusal at 189.4 s was right: adopting the grant needs the view to still hold the expected target at the captured revision, and the recall had reinstalled it. The defect is step 3. `no_advance` exists so that a persistent refusal costs one round trip, not a loop of advance grants. A refusal caused by a reinstall since the capture is not persistent, because the retry captures the new view. At 17:39:32.7Z the host would have advanced that retry: no recall was running, the recall it ran instead was DOMAIN-scoped (so wf4's scope condition held), and m0 held no PAGE/OBJECT lease. The host's own comment for this case ("merely one wasted grant") assumed that. So xf4 should have prevented this recall, and the sheet rule ("an EXPECTED_TARGET recall is a finding against xf4") counted it correctly. The rule stays unchanged.

**Fix (3q4, guest patch 0004 only).** `hfs_mmap_advance_refused` leaves `no_advance` clear when `hfs_mmap_reinstalled` shows the view moved since the capture, and logs `advance not adopted (view reinstalled since the capture); releasing that lease and acquiring again with advance`. Any other refusal keeps the old behaviour and the old line. The red-first test is `view --pressure` `retry_advance_refused(HOOK_ADVANCE_REINSTALLED)`, which failed on the retry's missing advance. The negative test, `retry_advance_refused_unmoved`, shows that a refusal on an unmoved view still sets `no_advance`. See the [3q4 section](../../../tools/integration/linux9p/README.md#an-advance-refused-after-a-reinstall-is-requested-again-3q4) of the linux9p README. With the fix, the same sequence would cost one wasted grant and no EXPECTED_TARGET recall.

**What the next candidate needs:** a kernel rebuild with the new 0004. The daemon, exporter and fdescfs window are unchanged by 3q4. A later run should show no EXPECTED_TARGET recall. If a readmitted advance is refused again, the guest should log the new `view reinstalled` line and no `acquiring without advance` line for it.

## R27-3 (operator, record only)

- The shell tool moved the T1 `probe` line to the background after 180 s, even though the line had a 330 s timeout (as in zq3-r25 and zq3-r26). Its result was read from the line's own output file through a bounded foreground `grep` loop. The probe ended at 17:41:43Z, and no wait depended on the completion notice.
- The workstation harness refused to run block 2b's two compound retry lines (the `test … || { …; }` forms). They were not needed: the first `owner-after` snapshot was complete (`rc 0`, `tar -tf` ok). The outcome was recorded with plain tests (`no-retry-needed`, `no-retry-taken`), and the owner listing shows only complete archives.
- `recalls-p11.txt` holds only the summary line, because the line was piped through `head -1`. The full history is in `recalls-p11.json` and `recalls-t1.txt`, which hold the same six recalls.

Nothing on the hosts was affected.

## gn4 / 9n4 / km4 / hp4 / zp4 log-line observations

- No `retired under charge pressure` line, so no `view retire <errno>` at all.
- No `charge still failed after the retry` line.
- No 9n4 line (`a concurrent round freed requests` or `nothing freed, the charge fails`).
- No `blocked by uncertain control result on VIEW_RETIRE (-110)` line (R22-1 did not recur), no `blocked by … (-28)` line and no `WARNING`/`BUG`.
- **zp4:** no `malformed READDIR page` line, no `QUERY timeout on READDIR` line, and no READDIR claim left `PREPARING` (both ledgers `Open 0`, `Pending` empty).
- The 4h4/ie4/1h4 lines are the four listed under R27-2.

## Host events and facts

- **f3:** boot `1794574308` unchanged. iom1-3 were Stopped at Phase 1, at Phase 5 step 1 and at Phase 12, and no k3s VM was listed.
- **N1:** stamp `2026-11-28`, dnf #69 unchanged. The nightly gate printed GO at 17:30Z and 17:34Z. The run ended at about 17:45Z.
- **Rocky:**
  - before the run: PID 98423 (Sat Nov 28 10:38:08Z), boot `38450180-…`;
  - `stop-rocky` at 17:35:32Z (`Stopped` by 17:35:36Z);
  - started at 17:44:45Z: **PID 44050** (lstart Sat Nov 28 17:44:45 2026 UTC), **boot `17c39c99-1a29-4aa9-8539-d7376bcf9989`**;
  - pinned SSH answered at 17:45:01Z on the second try (one banner timeout);
  - **down 9 min 13 s** (9 min 29 s to SSH).
- **Run values:**
  - window plan `2d9798e1…`;
  - observer EA `6cd64dab…`, removed (`restored_pre_run: true`, `authorized_keys` back to `e08542dc…`);
  - volume `2cf70f41-…`;
  - B `d2005d2e…`, U `e8970980-…`;
  - guest boot `e5739d75-…`;
  - installed admission manifest `9fe5a247…`.
- **Guard:** one SIGTERM at 17:43:03Z to the root guard PID 40067, gone by 17:43:05Z (first check). `runtime_running_at_guard_exit` False, runtime exit 0, exporter pid 40078, no `stop-uncertain.json`.
- **984 timing:** ssh-noop median 0.218 s; OBSERVE net median 0.533 s, max 0.802 s over 4 samples (`net_max_below_984_bound: true`).
- **Phase 11:**
  - the guest powered off at 17:44:02Z, and the child was gone at 17:44:14Z (second try, pattern `[h]fs-zq3-r27`);
  - host cleanup destroyed the tap and the vmm, and the UEFI vars stayed unchanged (`7c270026…`);
  - the native fusefs mount was unmounted normally;
  - the f3 observer key was deleted;
  - the window was restored (`mount_restored: true`).
- **Restore proof (final state):**
  - Rocky runs the stock `5.14.0-741.27.1.el9_9` = grub default = `saved_entry`, with `next_entry` empty (`check --expect stock` ok);
  - Rocky is Enforcing, with no `/.autorelabel`, one journal boot and Rocky swap unused;
  - no `hfs-xz3` file in `/boot`, and no `/lib/modules/6.1.190-hfs-xz3` or `/etc/homelabfs` (U2);
  - on f3, Rocky is the only running VM, `/dev/vmm` holds only `rocky` and swap is 0;
  - no fdescfs/fusefs mount; `fdescfs.ko` (44) and `fusefs.ko` (45) stay loaded by the reviewed plan, so the next run needs Phase 1a again;
  - the f3 observer directory holds only `rocky-known_hosts`, and Rocky's `authorized_keys` is back to `e08542dc…`.
- **Operator notes:**
  - every line ran through a bash wrapper that sourced `session.sh` and `vars.env`, with stdin from `/dev/null`; zsh never ran a session line;
  - every wait (READY, `summary.json`, the T1 output file, guard-gone, child-gone, `rockywait`) was a bounded foreground loop, and no Monitor, timer or notification wakeup was armed (R23-2 check);
  - the case-failure block's OBSERVE used `N = L+4 = 6`, because T1's retained OBSERVE had already taken L+3;
  - Phase 11's ETIMEDOUT scan line found no release or T6-T11 file to scan (the helper printed its usage), as in zq3-r21 to zq3-r26;
  - the Phase 9 `LSM: initializing` grep matched nothing again (`SELinux:  Initializing.` was present).

## Follow-up

- **R26-1 is fixed (zp4):** T1's inventory `listdir`, the first hfs READDIR to pass in a zq3 run, returned the payload names. No block line appeared, and no claim was left open.
- **R27-1 (new, blocks T2-T11):** `correlate.py case` requires each admitted domain's fence to be unchanged across a case. In-case recalls raise it by design, so no case with a recall on its domain can be correlated. This needs a reviewed correlator rule (above) and a red-first test from this run's OBSERVEs before the next run. Nothing in the daemon, kernel or exporter needs to change for it. **Rule decided (task 2q4):** each fence must change by exactly the completed recalls on that domain between the two OBSERVEs, checked always, and may rise only at `REOPENED` (see R27-1 above). The next fill must re-pin `correlate.py`.
- **R27-2 (fixed in 3q4, needs a kernel rebuild):** one EXPECTED_TARGET recall during T1 (xf4/tj4/wj4), 5.1 s, which the guest's re-check paths handled. The advance at printk 189.4 s was correctly not adopted: a recall had reinstalled the view while the ticket was PENDING. The guest then wrongly dropped advance for the retry (`no_advance`), and the host paid the mismatch recall. 3q4 keeps advance for a retry after a reinstall (guest patch 0004). The sheet rule stays as it is.
- **R27-3:** operator notes; record only.
- **Validated by this run:**
  - the zp4 daemon's process-observer qualification (first f3 run), its launch and its READDIR page;
  - T1's complete guest probe: every syscall, the 1024-group child, setgid/sticky semantics, the s64 fd calls, every retention `lstat` and the `listdir`;
  - hp4/gn4 (no charge-pressure round; Leases/Tickets 0/0 around T1), km4, tj4/wj4 (advances 34), vj4 (self_admissions 11);
  - block 2a (Phase 9 66 s after READY) and the R23-2 wait rule;
  - the `8cadae40` exporter launch, the `hfs_fdattr` mount options, and R13-1 (both unmounts `rc 0` after the guard stop).
- **Still without a real run:** T1's correlation and release, and T2-T11 (the s64 peer-rename guard, T4's link(2) and READDIR, T7, hh4/dh4 in T9-T11). T5 stays deferred.
- **The iormesh session can be told that f3 is free** (run over at about 17:45Z).
