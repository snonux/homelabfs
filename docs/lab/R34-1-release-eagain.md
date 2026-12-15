# R34-1: the zq3-r34 T2 release `EAGAIN` (task 225)

This is a follow-up to [zq3-r34 R34-1](results/20261214-zq3-r34/README.md#r34-1-t2-sync-release-failed-with-eagain)
and to [r35 pre-mortem PM-1](r35-premortem.md). It adds only the token-free
transport fields to the r34 record. The task had no lab access; everything here comes from reading the
code and running local tests. The one exception is the r34 release
evidence, whose token-free fields the orchestrator read.

**Status: R34-1 is not fixed. Its cause is unproven.** Task 225 adds
diagnostics so that a recurrence in r35 can be attributed. It also makes
the release stop at the first `EAGAIN` without retrying, so nothing can
hide one.

## Which call failed (fact)

The orchestrator read r34's private
`evidence/t2-release-transport.json` token-free on 2026-12-14. It shows:

- `stdout_events` 12
- `outcome` exited, `returncode` 1
- `guest_seconds_first_to_last_event` 32.19
- `last_progress.event` `terminal`, with `syscall_success` false

The committed source for these values is the
[r34 record](results/20261214-zq3-r34/README.md#outcome).

**The release failed at the payload `stat`**, before the retention record
was consumed. The leaf and the record were complete when the release
stopped. Two facts pin it:

- **The count of 12.** It narrows the failure to the authentication
  inventory, before consumption (see the mapping below).
- **The published `'sync'` detail.** The r34 record
  (`results/20261214-zq3-r34/README.md:52-53`) gives the failure as
  `BlockingIOError [Errno 11] … 'sync'`.

The count alone does not pin the stat. A failed inventory `open-leaf`
gives 8 + 2 + 2 = 12 as well: its `invoke` and its errno `reply`, then
`failure` and `terminal`. So would a failed bare `fstat` or `listdir` of
the leaf. Those three would not name `'sync'`:

- the leaf open would name `zq3-<run>-sync`;
- `fstat` and `listdir` act on a descriptor and name no path.

Only the stat of the payload named `sync` matches both facts, so the
failing call is called the payload stat on that basis.

The count of 12 can be mapped to a call by reading r34's `guest.py`. It has
not changed between the r34 pin `207720b0` and `e2a9a17`; the line numbers
below are from `e2a9a17`.

- **Admission: 8 events.**
  - `admit` (`guest.py:322`) emits `admission_step("identity-checked")`
    (:362), one event per `admission_step` (:365).
  - `open_domains` emits `open-root` (:394), `stat-root` (:400) and
    `root-admitted` (:403) for each of the two domains, which is 6 events.
  - It then emits `admitted` (:406).
- **`Retention.release`** (:768) calls `authenticate(read_record(run))`
  (:772). `authenticate` calls `current_inventory` (:762, :709), which opens
  the leaf through `Probe.open_leaf` (:533). That is a `Probe.call` with an
  `invoke` (:499) and a `reply` (:511), so **2 events**.
- **`Retention.inventory` stats each payload name with a bare `os.stat`**
  (:698). This is not a recorded call and emits nothing. `sync` is the
  second name.
- **If that stat fails**, `main` emits `failure` (:1315) and `terminal`
  (:1353). The total is 8 + 2 + 2 = **12**.
- **If the unlink at :782 fails instead**, the count is 18:
  - 8 admission events;
  - the inventory `open-leaf` (2);
  - the release `open_leaf` (:780) (2);
  - the `ordinary` unlink's `invoke`/`reply` (2);
  - the `sync` unlink's `invoke`/`reply` (2);
  - `failure` and `terminal` (2).
- The local tests agree, and the cloud review of 6556fef confirmed them
  against r34's `guest.py`. With admission mocked, a failed stat gives 4
  events and a failed unlink gives 10. Adding the 8 admission events,
  r34's 12 is in the inventory, and the `'sync'` detail makes it the
  stat.

**From r35 on, the 12/18 rule no longer applies.** The new `guest.py`
records the inventory's `stat`, `fstat` and `listdir` as calls, which
changes the counts. The failing syscall is read directly from
`last_failure` (syscall, role, `record_consumed`, `payload_index`,
`wall_ns`) and `last_failed_reply` instead.

How to read `last_failure`:

- **`record_consumed` false** means the record was not renamed. The leaf
  and the record are intact, as in r34.
- **`payload_index`** counts in one order for every syscall (e25; before
  e25 the inventory `stat` walked the directories first, so the same index
  could name different payloads for a `stat` and an `rmdir`):
  - the files are indexes 0 to `len(files)-1`, the case's payload
    directories `len(files)` onward (`payload_entries` in `guest.py`);
  - the inventory `stat`s and the release `unlink`s and `rmdir`s walk
    that list, so an index names the same payload in either step.

  `test_rmdir_failure_index_is_offset_by_the_files` and the three
  `*_index_*_matches_*` tests in `test_release_eagain.py` pin it.

## Where the `EAGAIN` came from: candidates, none proven

**Facts from the code:**

- A payload `stat` is an *observation*: a LOOKUP or GETATTR. It goes
  through `hfs_begin` → `hfs_mmap_begin` and takes a DOMAIN lease. It backs
  off on BLOCKED (re4/1h4/qe4).
- Every logged give-up prints a line, and r34's guest printed none. So the
  `EAGAIN` came from a silent exit.
- PM-1 lists the silent `-EAGAIN` exits ([r35-premortem.md:57-63](r35-premortem.md)).
  Because the failed call was a stat, these are the **leading
  candidates**:
  1. a **`RETIRED_ID` or local `-EAGAIN` on lease acquisition**
     (0004, about 8228);
  2. the **allocation fence held by an earmarked owner** (0003:3489-3492),
     which fails at once for a caller that holds VFS locks;
  3. a host **CALL or TERMINAL result with code `WouldBlock`**, which
     `hfs_result_code` maps to `-EAGAIN` without a log line (0003:2387,
     3043-3112).
- The failure came about 0.1 s after recall `909555ea…` on m0's domain
  completed. That timing fits a lease that was re-acquired across a recall
  (candidate 1), but it does not show it.

**Candidate 3, the daemon `Reserve` hold, is unproven.**

- `Claims.Reserve` has one `WouldBlock` source: `checkPendingStage`
  (`controlledvalidation/claims.go`, `ledger.go`). It refuses a new CALL
  while another operation of the same guest session is PENDING with a
  protected plan. `guestbridge.Service.call` answers it `REJECTED`
  `"WouldBlock"`, and the guest turns that into `EAGAIN`.
- CALL and QUERY-resume both hold `resultMu` (`service.go:210-212`,
  `validation_state.go:131-140`). So no natural path has been shown to
  leave a PENDING claim visible to a later CALL.
- To be testable, the guess needs one specific holder. The holding scope
  is the whole guest session (`Context.Session`, m0's mount), not one
  process. When the `sync` stat's LOOKUP/GETATTR reached `Reserve`, that
  session needed another operation that was `PENDING` with a plan and
  `BridgeState`: its effect applied, its outcome not yet recorded. The
  likeliest holders are:
  - the release's own inventory leaf OPEN (`open-leaf`, the CALL just
    before the first payload stat);
  - the record OPEN/READ;
  - an operation of the session resumed after recall `909555ea…`'s REOPEN.

  `TestReserveHoldIsRecordedInObserve` builds the first shape with an OPEN
  left PENDING by the `effect-before-outcome` failpoint. In r35, OBSERVE
  `Holds.HOp`/`HNo` would name the holder.
- The answer path is unchanged. It is now counted in OBSERVE (below).

**A daemon-side hold was tried and reverted.** The first version of this
task turned that `Reserve` `WouldBlock` into a transport retry, so the host
would hold the CALL instead of refusing it. That hold is **not harmless**,
and was reverted:

- The guest waits at most 30 s for a CALL (`hfs_transport`,
  `deadline = jiffies + 30 * HZ`, 0003:1679).
- When that deadline passes, `hfs_transport_stop` (0003:1496-1501) calls
  `hfs_transport_failed` (0003:1435-1439) unless `HFS_TRANSPORT_ALLOCATE`
  is set. That function sets `session->transport_failed`.
- So a hold that outlasts 30 s would fail the guest's whole session
  transport, not one syscall. That is worse than an `EAGAIN`.
- The cloud review of 6556fef raised a related point. A session held for
  good (`mergeExited`'s over-credit case) would then cost every CALL a 30 s
  guest timeout. That trade-off would have needed a lab check, and the
  revert makes it moot.
- `internal/guestbridge/service.go` is unchanged from main. So
  `mergeExited`'s comment, that every CALL of the session "is rejected
  WouldBlock" (`TestExitMarkerOverCreditFailsClosed`), is true again
  (review B3), and so are the three tests that pin `REJECTED`.

## What task 225 changes

1. **The daemon records Reserve holds, visible in OBSERVE**
   (`internal/controlledvalidation/reserve_hold.go`):
   - Each `Reserve` refused `WouldBlock` behind a PENDING operation is
     counted. The latest refusal is kept in memory and carried as
     `ClaimEvidence.Holds`:
     - `Count`: refusals since start, saturating;
     - `Op` and `No`: the refused CALL's opcode and claim number;
     - `HNo` and `HOp`: the holding claim's number and opcode (e25
       dropped `HSt`, the holder's status: it was always `PENDING`);
     - `LastMs`: the Unix ms of the latest refusal;
     - `HeldMs`: how long the same holder has held new CALLs back.
   - The answer is unchanged (`REJECTED` `"WouldBlock"`).
   - `MaxClaimEvidenceBytes` is now 4715; the worst case is 4709 (4744
     and 4738 with `HSt`, as pinned for r35 and r36). The
     OBSERVE reply budget still fits 16 providers
     (`TestObserveClaimEvidenceFitsReply`).
   - How to read it:
     - `Holds` covers only the `Reserve` part of candidate 3. It does not
       see:
       - a TERMINAL result `WouldBlock`;
       - a CALL rejected by `credentials()` before `Reserve`
         (`service.go:217-218`).
     - If r35's OBSERVEs show `Holds` absent or unchanged across a release
       `EAGAIN`, the `Reserve` hold is ruled out for that event. The other
       parts of candidate 3 are not.
     - If `LastMs` matches the failure instant, the `Reserve` hold is
       confirmed.
     - `Holds` lives in memory only. A daemon restart between the failure
       and the next OBSERVE loses it, so read it from the OBSERVE nearest
       the failure, in the same daemon incarnation.
2. **`guest.py`'s release never retries** (B2). The first version retried
   an `EAGAIN` after 0.5, 1, 2 and 4 s, which could have hidden a
   recurrence. That retry is gone:
   - Any `EAGAIN`, or any other errno, ends the release at once as a
     failure. The release transport exits 1, and `controller.py` leaves the
     case `release-dispatching-uncertain` and raises, so the run stops at
     the finding.
   - `test_release_eagain.py` checks this for the stat, the unlink and the
     leaf open: no `sleep`, no `release-retry` event, one syscall per name,
     record and leaf preserved.
3. **Token-free attribution:**
   - On the release, the inventory's `stat`, `fstat` and `listdir` are
     recorded `Probe.call`s (`stat-retained-payload`, `fstat-retained-leaf`,
     `listdir-retained-leaf`). `retain()` is unchanged.
   - `main`'s failure event carries:
     - `syscall`;
     - `role` (`payload`, `leaf`, `record` or `run-directory`, never a
       name);
     - `record_consumed`;
     - `payload_index`;
     - `wall_ns`, the failure instant on the guest's `CLOCK_REALTIME`.
   - `controller.py` projects these into the release's `transport.json` as
     `last_failure`, and adds `last_failed_reply`, the last `reply` with a
     non-zero errno.
   - r34's `transport.json` kept only the terminal.

## Failure-instant capture: what can and cannot be had

- **Guest side.** `wall_ns` stamps the failure at the instant it happens.
  It can be lined up with the host's UTC recall history and with
  `Holds.LastMs`.
- **Host side.** `Holds` is written when the refusal is made, not when the
  next OBSERVE runs. That covers the `Reserve` part of candidate 3 at the
  right instant, unless the daemon restarts first (it is in memory only).
- **What cannot be captured.** The guest and controller cannot snapshot the
  host's recall or claim state at the failure instant. The controller only
  sees the exit, and it reaches the daemon only through the run's later
  OBSERVEs. Candidates 1 and 2 are kernel-internal and leave no host
  trace. They need the kernel line below.

## r35 obligations (not implemented here)

- **Needs a guest kernel rebuild.** Add PM-1's rate-limited kernel log
  line on every silent `-EAGAIN` exit: the `RETIRED_ID`/local exit on lease
  acquisition, the earmarked allocation fence, and a TERMINAL or CALL
  `WouldBlock` result. Each line should name the opcode, the exit and the
  lease/claim number. Without it, candidates 1 and 2 cannot be told apart.
- **Needs a test.** A guest-side test of an observation across a
  completing recall in live family mode.
- **Run rule.** Any `EAGAIN` in a release is a finding and stops the run,
  as the code above enforces. Attribute it from `last_failure.wall_ns`,
  OBSERVE `Holds` and the kernel line.

## After zq3-r37 (2026-12-15)

- **R37-1 is the same class, outside a release.** r37's T1 `credentials`
  failed with a guest `EAGAIN` on `create-exclusive` `group-tail`, about
  0.1 s after an m0 RELEASE recall completed, with no host claim naming the
  file and no `Holds` entry ([r37 record](results/20261215-zq3-r37/README.md#r37-1-t1-credentials-failed-with-a-guest-eagain-on-create-exclusive-group-tail-about-01-s-after-an-m0-recall-completed)).
  The absent host claim argues against candidate 3 (a `Reserve` hold) and
  for a kernel-internal exit (candidates 1 or 2). PM-1's kernel line is
  still not built, so the path stays unproven. Task z25 owns both.
- **e25 boundary.** Task e25 (merged after r37) changed `guest.py`'s
  `payload_index` order and `pendingHolder`'s scan. Release evidence from
  runs before and after e25 does not cross that `guest.py` boundary: its
  probe digest moves, and z15's resume rule resets credit.

## Pins

- `guest.py` and `controller.py` change, so their sha256 pins move in the
  next fill. Under z15's resume rule (PM-9), this resets resume credit.
- The OBSERVE `Holds` record is in the daemon. Getting it in r35 needs a
  daemon rebuild. It is diagnostic only, and changes no answer.
- The guest kernel patches are unchanged.
