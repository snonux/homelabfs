# zq3-r28: T1 to T4 pass, are correlated and released for the first time; during T6 a charge on m0's guest ordinary lane fails at 501 of 512 slots and m0 blocks (2026-11-30)

Run sheet: [filled plan](../20261129-zq3-r28-filled-plan/run-sheet.md)
(main `44fdfc1`, review round 4 passed at `a0c911f`; tools snapshot `8ecb7d8`).
Candidate: the r28 rebuild `86bc0cb7…`: daemon `6d8719af…` (1q4/7q4), guest
kernel build ID `1817bbb3…` (3q4/5q4), exporter `8cadae40…` (reused).
`hfs_fdattr` was on for both mounts.

Times are UTC. Private evidence, with each line's command, times, output and
exit status (`RUN-LOG.md`):
`/home/paul/tmp/claude/hfs-xz3-20261128-r28/zq3-r28-fill/evidence`.

**zq3 is not complete.** T5 `mapped-pressure` stays deferred and did not run.
T6 is uncertain, and T7 to T11 did not run. No correlator record here is
acceptance.

## Outcome

- **T1 to T4 all passed, were accepted by the full correlator and were
  released.** No case had been correlated or released before. R27-1 (2q4)
  did not recur: completed recalls explain every fence change exactly.
- **T6 (same-mount locks on m0) is uncertain.** The probe crashed and lost its
  report after the guest blocked m0 (**R28-1**). The matrix stopped there.
- **Rocky and f3 were restored cleanly.** Nothing was forced. Rocky was down
  for 23 min 50 s (24 min 10 s until SSH answered).

## The GO conditions and how each was met

Paul's GO (2026-11-30, shortly before 08:20Z, "GO with conditions") was
relayed by the coordinator. It covered main `44fdfc1` and candidate
`86bc0cb7…`. Before the first step, the private sheet matched the committed
one (`cmp`), and the sheet's drift check from `8ecb7d8` to `44fdfc1` was empty.

1. **New Phase 1 after the GO: met.** `p1begin` ran at 08:27:43Z. Every item
   matched, and Phase 1a followed straight away. Nothing from an earlier
   attempt was used.
2. **Checklists A and B: met.** Every item passed. Block 5 (the repeat of A)
   passed, and so did all nine lines of block 7 (B). There was no pause
   before `select` or `stop-rocky`, so no extra repeat was needed.
3. **Re-estimate after the drain: met.** Every line exited 0: `hpin` printed
   nothing, then `new-names-free`, then exactly `False`. Phase 6 still made
   the final decision.
4. **Block 8 rules out block 9: met.** No line of block 8 ran.
5. **Limits: met.** There was no extra reboot, no lowered limit and no memory
   freed for the Phase 1 or 4 check. The one reviewed drain ran once. Rocky
   stopped and started once, by the sheet's own steps.

The operator read only the operator key's metadata (`600 paul 1 119`). Only
the signer, run by `sign_watch.py`, used the key. The sleep inhibitor was
present before Phase 4, `select` and `stop-rocky`, with 168, 165 and 164
minutes left. Load was 1.05 before Phase 4 and 1.34 before Phase 8.

## Timeline

| Phase | UTC | Result |
|---|---|---|
| 0 (rerun) | 08:27:23-08:27:38 | passed |
| 1 | 08:27:41-08:28:22 | passed: dnf #70, stamp `2026-11-30`, gate GO, Rocky PID 54016 and boot `23ba7631-…` |
| 1a | 08:28:31-08:28:42 | passed: fusefs 45 and fdescfs 44 unloaded, exit 0 each |
| 2 | 08:28:49-08:29:08 | passed |
| 3 | 08:29:13-08:30:31 | passed: non-default kernel entry; `PM` `34a71569…` as predicted, 82 entries |
| 4 | 08:30:38-08:32:25 | passed: see below |
| 5 | 08:32:32-08:34:40 | passed: one drain, `select` 08:34:04, `stop-rocky` 08:34:33-08:34:37 |
| 6, 7 | 08:34:42-08:35:05 | passed |
| 8 | 08:35:07-08:37:02 | launch 08:35:17, READY 08:35:51, both requests signed, `usable` passed, L = 2, mounts 391 and 408 |
| 9 | 08:37:05-08:37:28 | passed, 74 s after READY |
| T1 to T4 | 08:37:45-08:53:08 | passed, correlated, released |
| T6 | 08:53:27-08:55:08 | **uncertain** (R28-1, R28-2) |
| T6 evidence | 08:55:39-08:56:16 | saved; OBSERVE 12; no transport fence |
| 11 | 08:56:19-08:58:15 | completed (guard-SIGTERM branch), except one incomplete archive (R28-6) |
| 12 | 08:58:20-08:59:09 | Rocky on stock `741.28.1`, U2 done |

**Phase 4:**
- `unsupported-before` passed and was not skipped: the saved file was 105
  bytes, then `native-unsupported-test: PASS` and `rc=0`. The guard reported
  `error` null and `exit` 0.
- Step 1a qualified the new daemon `6d8719af…`: uid and gid 0, groups
  `[0,0,5]`, pid 42362.
- Window plan `2b27af4c…` was set up and qualified. No `p4ok` line refused.

**Phase 8:** block 2a used only bounded foreground waits (R22-2 and R23-2 did
not recur). **Phase 9:** both mounts had the exact option tuple, SELinux was
Enforcing, there were no block lines and both providers showed `Open 0`. The
`LSM: initializing` line was missing from `dmesg`. The sheet records this
but does not stop for it.

## Memory margins

| Check | Margin |
|---|---|
| Phase 1 (free + inactive floor) | +407,476 pages (free floor alone: +590,921) |
| Phase 4 (same floor) | +335,344 pages (free floor alone: +535,098) |
| Phase 5 estimate, before the drain | +63,250,984 bytes |
| Phase 5 estimate, after the drain | +301,177,880 bytes |
| **Phase 6 (the final decision)** | **+229,523,976 bytes** (14,993,474,056 reclaimable) |

The drain raised free memory by 58,507 pages (about 0.24 GB). Swap use was 0
at every check. Phase 6 measured 71,653,904 bytes less margin than the
re-estimate had predicted.

## Cases

| Case | Guest time | Correlator | Release time | Status |
|---|---|---|---|---|
| T1 `credentials` | 171.7 s | accepted | 116.9 s | passed, released |
| T2 `sync` | 109.3 s | accepted | 84.6 s | passed, released |
| T3 `metadata` | 144.5 s | accepted | 93.8 s | passed, released |
| T4 `namespace` | 46.6 s | accepted | 59.4 s | passed, released; the controller's scope is `refusal-boundary-only` |
| T5 `mapped-pressure` | - | - | - | **unrun (deferred, re-plan pending)** |
| T6 locks on m0 | 101 s (whole line) | - | - | **uncertain** (R28-1, R28-2) |
| T6b locks across m0/m1 | - | - | - | unsupported, not run (by plan) |
| T7, T9, T10, T11, T8 | - | - | - | unrun (stopped after T6) |

After T4, `syscall_batch_success` was `True`. Every `basewait` and
`retainwait` passed on its first OBSERVE, and no `caseok` refused. OBSERVEs
used sequences 3 to 12 with no gap, and none failed. The gates before T1 to
T4 and T6 all said GO (2,513 s left at T6). T1's inventory `listdir`, part of
its passing probe, passed again. There was no malformed READDIR line. T3's
controller result was `syscall_success: true`. The sheet says this case
includes the s64 peer-rename check; that part was not read separately.

**Admission** took 6.4, 8.1, 7.9 and 8.4 s in T1 to T4, and 9.0 to 11.0 s in
the releases. No file shows `deadline_hit` or `etimedout`.

**OBSERVE timing (984):** net median 0.561 s, maximum 0.749 s over 10 samples
(limit 2.4 s); SSH no-op median 0.211 s.

### Fences, recalls, leases and claims

Fences are the correlator's values, baseline to retained. Recalls are those
completed between the two OBSERVEs, per domain. They match exactly:

| Case | m0 fence | m0 recalls | m1 fence | m1 recalls |
|---|---|---|---|---|
| T1 | 1 to 3 | 2 | 1 to 1 | 0 |
| T2 | 5 to 6 | 1 | 1 to 2 | 1 |
| T3 | 7 to 9 | 2 | 2 to 3 | 1 |
| T4 | 11 to 11 | 0 | 4 to 4 | 0 |

There were 13 recalls, all completed: 2 during bootstrap, 5 during cases
and 6 during releases. None happened during T6.
- 11 were `RELEASE/VIEW_RELEASE`: 10 with `DOMAIN` scope and one with `ALL`
  (in T2);
- one was `EXPECTED_TARGET/VIEW_ACQUIRE` (R28-3), and one was
  `CALL_CONFLICT/UNLINK` (R28-4);
- the longest took 8.25 s. The last count showed 142 advances and 34 self
  admissions.

Leases, Reservations and Tickets were 0 in every OBSERVE from sequence 3 to
12, so each case had 0 before it ran and while its payload was held. Both
providers showed `Open 0` each time. At OBSERVE 12, the host had retired all
783 of m0's claims and all 97 of m1's.

## Findings

### R28-1: m0 blocked in T6 after an ordinary-lane charge failed at 501 of 512 slots

**Facts:**
- The guest logged 18 `retired under charge pressure` lines, all for m0 on
  the **ordinary** lane, from 1121.5 s to 1184.1 s. Comparing guest and UTC
  times puts all of them in T6. T1 to T4 logged none.
- Over the first 12 of those lines, slot use rose unevenly from 397 to 501 of
  512. Memory was not short: at 501 slots, the lane used 36,852,957 of
  536,870,912 bytes.
- `view retire` was 0 on 3 lines and -11 on the other 15. No line had another
  value. Four rounds ended with `a concurrent round freed requests`.
- At 1184.0397 s, the guest logged `charge still failed after the retry:
  error -28` (501 of 512 slots). **This line is always a finding.** Two
  `nothing freed, the charge fails` lines followed. At 1184.0483 s, m0 was
  `blocked by DESCRIPTION_RELEASE failure on DESCRIPTION_RELEASE (-28)`.
  Four more `nothing freed` lines followed, six in all. Its view worker
  stopped with `-112` at 1184.0512 s. Any block or stopped-worker line
  before T9 is also a finding.
- The host still had nothing outstanding for m0 (previous section). There
  was no transport fence, and `runtime.stderr` was empty.
  `exporter.stderr` in the incomplete archive (R28-6) was also empty.
- The logs give no control-lane usage, because every charge-pressure line
  names the ordinary lane. m1 did not block until after the guard stopped
  (R28-5).

**Not known:** which guest objects held about 500 slots, why retiring them
returned so few slots and which lock-probe call started it. The run also does
not show whether the probe alone caused this or slots left by T1 to T4
helped. The rule for `ENOSPC` on the ordinary lane points to R21-1 and R23-1.
Both the shared symptom and the link are only leads: r28's record shows
**slots** nearly full with plenty of bytes left, unlike R21-1, where the byte
budget was full. A root cause needs its own analysis.

**Follow-up (2026-11-30, task 8r4, from the saved ledgers, the code and a
harness replay; the facts above are unchanged):**
- **Proved cause of the slot pressure:** one ordinary call needs 18 slots,
  so it fails from 495 used; nothing reserves 11 slots. A retired request's
  package kept all 17 of its slots while any capability from its reply was
  held. The host grants saved about 45 s after the block came from 22
  replies, 15 on m0 and 7 on m1. With one package per reply (from the
  code), that is 374 slots. T1 and T3 left six of the m1 grants (102
  slots), so earlier cases helped.
- **Likely:** the other 4 packages are the dentries of T1 to T4's removed
  leaves. The first call that failed was the flock holder's fstat after its
  reopen: it held a cookie, and the last host claim was that OPEN. The log
  names neither. The call's failure made the probe clean up, and one of
  those releases then could not get its 18 slots. A replay with these
  leftovers is at exactly 500 slots after the reopen and shows the same -28
  block.
- **Fix:** 8r4 makes a closed package return its unused slots. In the
  replay, use after the reopen (all requests retired) drops from 500 to 160
  slots, and the fstat and the release succeed. The replay's peak, counting
  each call's 18 in-flight slots, drops from the full 512 slots / 81
  Received (the refused charge) to 178 / 29; from a clean start, from 296 /
  51 to 85 / 19. The replay leaves out the dcache, the cookie, `hfs_flush`'s
  DESCRIPTION_CLOSE, leases and separate processes, so these numbers do not
  predict a real T6 run. **Cleanup calls still have no reserved capacity.**
  That needs Paul's decision, so a full lane can still block a mount.
- Details, gaps and what stays unknown:
  [8r4 in the integration README](../../../../tools/integration/linux9p/README.md#a-closed-completion-package-returns-its-unused-slots-8r4).

### R28-2: the T6 probe crashed and lost its result

**Facts:** `guest-lock-probe.py` closes its root descriptor in `main`'s
`finally`, before it prints its report. That close returned `EACCES` (13) and
was not caught, so the probe ended with a traceback (`os.close(each)`, line
582). `t6-lock.json` is 0 bytes. The sheet pipes this line to `tee`, so its
exit 0 says nothing. The probe's own exit status was not saved.

**Result:** T6 is neither passed nor the sheet's written fail (exit 10 with
an `error`), so "a fail does not block T7" does not cover it. Which lock
checks ran or passed is unknown. Timing suggests that the m0 block caused the
`EACCES`, but no log line links them. The probe may have left files on the
disposable volume.

### R28-3: one `EXPECTED_TARGET` recall in T3 (not R27-2)

**Facts:** it started at 08:47:36Z, asked for by m1, with `ALL` scope, and
took 8.25 s. At 08:47:44.648Z, the host recorded an `EXPECTED_MISMATCH` for
an m1 `VIEW_ACQUIRE`. The guest logged that m1's `VIEW_ACQUIRE` was `BLOCKED
for the target before a reinstall; acquiring again at once` (739.95 s, at
about that time). The guest log has no `advance not adopted` line and reports
no suppressed lines.

The sheet's R27-2 rule needs such a line first, so this is **not** R27-2. It
is a finding against xf4 (tj4/wj4). Its cause is unknown. T1 had none.

### R28-4: one `CALL_CONFLICT/UNLINK` recall in T3's release

It started at 08:50:33Z, asked for by m0, with `ALL` scope, and took 7.42 s.
The release passed. The sheet's T1 rule makes any `CALL_CONFLICT` recall a
finding against vj4. It has no rule for releases, so this is recorded in the
same way. No earlier run had a release to compare with.

### R28-5: m1 blocked with a different error after the guard stopped

After the guard's SIGTERM, m1 logged `blocked by uncertain control result on
VIEW_WAIT (-71), exporter ERROR 2`, and its worker stopped with the same
values. The sheet says sessions usually block here with `-112, exporter
ERROR 5`. Both unmounts still returned `rc=0` in 0 s and added no block
lines, so R13-1 and R10-2 did not recur. Why it differs is unknown. The
R12-1 check looks for a transport fence, and none was found.

### R28-6: the main f3 evidence archive is incomplete

`f3-evidence.tar` ended with `tar: (null)` and exit 1, as in R25-2. It lists
cleanly (35 entries, with `guard/` and `transport.db`) but holds nothing from
`launch/`. Whether any other file is missing or cut short was not checked.
The sheet's one retry covers only owner snapshots, so this archive was not
retried. Both T6 owner snapshots are complete. The staging directories stay
on f3, so a later approved read can save the missing files. That copy would
be from after the cleanup, not from this point in the run.

### Expected lines and other results

- **View changes:** three `observation re-check failed (view moved past the
  granted lease)` lines (m0) and three `attribute re-check failed (recall
  completed at the same target); re-stamped` lines (two m0, one m1).
- **Advance retry (3q4/5q4):** neither new line appeared. The run therefore
  did not exercise those two logged paths.
- **SELinux and kernel:** no AVC. The only `WARNING` in the saved `dmesg`
  file is the SSH client's own notice, not a guest kernel line. There was
  no `BUG`.

## Cleanup and final state

- **Guard:** the only root guard (PID 45097) got one SIGTERM at 08:56:27Z.
  It was gone by 08:56:32Z, and the runtime had stopped.
- **Guest:** m0 and m1 unmounted normally (`rc=0`, 0 s each), leaving no 9p
  mount. The observer key was removed (`restored_pre_run: true`), and
  `next_entry` was empty. After a normal poweroff, the VM's process was gone
  on the first check (08:57:50Z).
- **f3:** host cleanup removed the tap and the VM context and left Rocky's
  original UEFI vars unchanged. The FUSE mount was unmounted normally. The
  observer key was removed from f3. The window was restored
  (`mount_restored: true`).
- **Rocky now:** PID **53863**, started `Mon Nov 30 08:58:23 2026` UTC, boot
  **`993b0fd5-8b8c-4bc0-9f75-ef7be8b9cee4`**. Stock `5.14.0-741.28.1.el9_9`
  is running and is the default. `next_entry` is empty, SELinux is Enforcing
  and `authorized_keys` is back to `e08542dc…`. There was no relabel: the
  vm-bhyve log shows one run, and `/.autorelabel` is absent. U2 removed the
  test kernel and kept none of its files. **The next fill needs new Rocky
  facts and UEFI vars.**
- **f3 now:** the last check showed only Rocky running. iom1-3, freebsd and
  hfs-test0 to 2 were Stopped. There was no fuse or fdesc mount, and zroot
  was ONLINE with 340G free.
- **Left on f3:** `fdescfs.ko` (45) and `fusefs.ko` (46) stay loaded, as
  planned. `/var/tmp/hfs-validation-xz3/zq3-r28`,
  `/var/tmp/hfs-20261129-zq3r28-fdq` and
  `/var/tmp/hfs-fdescfs-windows/zq3-r28` stay as evidence.
- **Left on Rocky:** `/root/hfs-zq3-zq3-r28-*` and
  `/var/tmp/hfs-zq3-zq3-r28`.

**Downtime:** `stop-rocky` was sent at 08:34:33Z and Rocky was confirmed
stopped by 08:34:37Z. The new Rocky process started at 08:58:23Z, and SSH
answered at 08:58:43Z on the second try. That is **23 min 50 s** from the
stop request to the new process (23 min 46 s from confirmed stopped) and
**24 min 10 s** from the stop request to SSH. These times come from the
workstation and f3 clocks.

## Differences from the sheet, operator mistakes and gaps

- **Operator mistake:** the wrapper was saved as scratch `w.sh` and replaced
  an older file of that name. Its 2026-11-27 neighbours suggest it was an
  earlier operator's wrapper. It cannot be restored. No running process used
  it. It was not evidence or a run input.
- **Combined lines:** several sheet lines had a local display, an exit-code
  print or a `vars.env` write added to them. In a few, the added command
  replaced the f3 command's exit status in the log. These are Phase 5's stop
  check, Phase 6's first f3 read and Phase 12's two saved f3 reads
  (vm-bhyve log and final state). They were judged by their saved contents.
  The guard wait was one bounded loop instead of repeated lines. `uptime`
  ran on the same line as the key's metadata check.
- **T6 evidence:** the sheet's case-failure blocks (2 and 2b) name only T1 to
  T4. Their lines that apply were used for T6 with the label `t6`, once each
  and while the runtime served. One sent an OBSERVE (sequence 12). The
  admission line was skipped, because T6 has no controller log, and so was
  the T1-only recall line. The sheet does not name T6 there. The general
  failure rule says to collect evidence, and Phase 11 covers a failed step
  while the runtime serves.
- **Long waits:** the Phase 11 child wait and `rockywait` need longer tool
  limits than the operator's 600 s foreground limit. They ran in the
  background, as Phase 8 does. Their saved results were read in bounded
  foreground loops. No wait depended on a notification.
- **Gaps:** T6's lock results and the probe's exit status are lost. The main
  archive is incomplete. Nothing after T6 has ever run for real, T9's
  lost-reply step included. `hh4` and `dh4` are still unexercised, and so are
  the two 3q4/5q4 retry lines.

## Next steps (not started; each needs its own review)

1. Find the cause of R28-1: what used the ordinary-lane slots, and why
   retiring did not free enough. Do this before another full run.
2. Make the lock probe always print its report, even if a close fails, and
   save its exit status. Say in the sheet what a T6 crash means.
3. Look into R28-3, R28-4 and R28-5.
4. Decide whether a failed main archive gets one read-only retry, and
   whether to save `launch/` from f3.
5. Plan T5. zq3 cannot be complete without it.

Another run needs a new candidate or a decision to reuse this one, a new
fill with new Rocky facts, a review and a new GO from Paul.
