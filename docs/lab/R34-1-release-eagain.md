# R34-1: the zq3-r34 T2 release `EAGAIN` (task 225)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


This is a follow-up to [zq3-r34 R34-1](results/20261214-zq3-r34/README.md#r34-1-t2-sync-release-failed-with-eagain)
and to [r35 pre-mortem PM-1](r35-premortem.md). It adds only the token-free
transport fields to the r34 record. The task had no lab access; everything here comes from reading the
code and running local tests. The one exception is the r34 release
evidence, whose token-free fields the orchestrator read.

**Status: R34-1 is not fixed. Its cause is unproven.** Task 225 adds
diagnostics so that a recurrence in r35 can be attributed. It also makes
the release stop at the first `EAGAIN` without retrying, so nothing can
hide one.

**Status after task z25 (2026-12-15): the cause of R34-1 and R37-1 is still
unproven.** z25 changes the guest kernel patches:

- Every silent `-EAGAIN` exit now logs a rate-limited `eagain-exit` line
  (PM-1), so the next occurrence names its exit.
- Two defects of this class were found by reading the code and are fixed.
  Neither is shown to be what r34 or r37 hit.

See [Task z25](#task-z25-the-kernel-line-the-exits-and-two-fixes-2026-12-15).
The next zq3 run needs a new candidate: a kernel rebuild and a re-pinned
fill.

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

- **Needs a guest kernel rebuild (done in the patches by z25; the rebuild
  and fill are still to do).** Add PM-1's rate-limited kernel log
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
  still not built, so the path stays unproven. Task z25 owns both; see
  [its section](#task-z25-the-kernel-line-the-exits-and-two-fixes-2026-12-15)
  for the line and the ranking.
- **e25 boundary.** Task e25 (merged after r37) changed `guest.py`'s
  `payload_index` order and `pendingHolder`'s scan. Release evidence from
  runs before and after e25 does not cross that `guest.py` boundary: its
  probe digest moves, and z15's resume rule resets credit.

## Task z25: the kernel line, the exits and two fixes (2026-12-15)

z25 had no lab access. Everything here comes from reading the guest patches
and the r34 and r37 records, and from local harness and build runs.

### The line

Every exit below that had no log line now prints one:

```
9p-hfs: session <uuid> eagain-exit op=<OP> site=<site> number=<n> (-EAGAIN)
```

- `op` is the opcode or control operation. Where no opcode is known yet it
  is `observation`, `mutation` or `inode`.
- `site` is the exit, from the table below.
- `number` is the claim, ticket or cell number the exit concerns, or 0.
- Grep for `eagain-exit`. The
  [run plan's guest-log rule](zq3-run-plan.md#guest-log-findings-z25) makes
  every such line a finding.
- **Rate limit.** Each `site=` value has its own limit (printk's default,
  10 lines per 5 s), so a burst at one site cannot hide another site.
  Different operations at the same site share its limit.
- **Sites go by whom the failed step serves, not by its wire name.** A
  syscall's exits and a worker's retried ones never share a site. The event
  executor retries a `DIRTY_FREEZE` exchange every 10 ms with no bound, and
  its rounds use the same wire name as a syscall's lease round
  (`VIEW_QUERY`). Such retried steps print at the `-internal` sites, or
  not at all. Review round 1 found sites sharing one limit, and round 2
  found the wire-name mix-up; tests pin both.
- **A fault and the mount bootstrap count as retried steps.** A page
  fault's lease exchange (`VIEW_ACQUIRE`, `DIRTY_RESERVE`) is retried, and
  so is the mount bootstrap's `VIEW_ACQUIRE` (for 30 s). Both print at the
  `-internal` sites, although a user access or `mount(2)` caused them. A
  `mount(2)` that ends `EAGAIN` has only those lines. A fault's `READ`
  call is the exception: it prints at the syscall sites with `op=READ`.
- **`close(2)` and the cleanup calls print at the syscall sites.**
  `DESCRIPTION_CLOSE` is `close(2)`'s own call, and no cleanup call
  (`DESCRIPTION_RELEASE`, `FORGET`, `PROCESS_EXIT`) is retried: their
  workers block the session on an error. Review round 3 found them
  wrongly classed as retried.
- **No line for two worker retries.** The poll worker re-posts a refused
  `VIEW_WAIT` every 10 ms and prints `view control worker stopped` after
  its retry bound. The event executor retries a refused `VIEW_ACK` every
  10 ms and never gives up, so a stuck ACK leaves no line of its own. The
  syscalls waiting for that recall print their `-ETIMEDOUT` lines after
  30 s.

### The exits (audit of patches 0003 and 0004)

These are all the places where `-EAGAIN` can reach a syscall without
another log line. One syscall can print two or three lines, inner exit
first.

| Site | Where | What it means | `number` |
|---|---|---|---|
| `provider-enter` | `hfs_begin_cap` → `provider->enter` | The provider's operation cookies are used up. A blocked or closing session also ends here, after its own line | 0 |
| `view-retired-id` | `hfs_view_exchange_round` | The host answered a round of a syscall's lease exchange `RETIRED_ID` (candidate 1) | ticket |
| `view-round-refused` | `hfs_view_exchange_send` | A round of a syscall's lease exchange (`VIEW_ACQUIRE`, then `VIEW_QUERY`) was refused before an answer: no free cell, or a refused charge | ticket |
| `lease-exchange` | `hfs_lease_acquire_ex` | A syscall's `VIEW_ACQUIRE` exchange ended `-EAGAIN` and it was not the host's terminal BLOCKED. One of the two lines above usually precedes it | ticket |
| `observation-begin` | `hfs_mmap_attempt` | The syscall's lease acquisition returned `-EAGAIN` "at once" (candidate 1's exit to userspace) | 0 |
| `call-fence-earmarked` | `hfs_call` admission | The allocation fence is held by an earmarked owner (candidate 2) | owner's claim |
| `call-fence-failed`, `call-fence-uncertain` | `hfs_call` admission | The fence owner's ALLOCATE failed, or its outcome is unknown | owner's claim |
| `call-fence-closing`, `call-fence-pending` | `hfs_call` admission | The session is closing, or the fence was still held at the 30 s deadline or on a fatal signal | owner's claim |
| `call-view-unbound` | `hfs_call_view_wait` | The request could not be stamped because the view is UNBOUND (no recall to wait for) | 0 |
| `allocate-refused` | `hfs_request_run` | The caller's own ALLOCATE was refused before or without an answer. It leaves a failed fence | claim |
| `call-refused`, `query-refused` | `hfs_request_run` | The CALL or a QUERY poll was refused before an answer: no free cell, or a refused charge | claim |
| `call-rejected` | `hfs_request_run` | The host answered CALL `REJECTED` `WouldBlock` (candidate 3, the `Reserve` hold) | claim |
| `terminal-result` | `hfs_request_run` | The TERMINAL result has code `WouldBlock` (candidate 3) | claim |
| `call-exit` | `hfs_call` | `hfs_call` returns `-EAGAIN` with no fence set. An inner line usually precedes it | 0 |
| `inode-register-unbound` | `hfs_inode_get` | A new inode could not be registered because the view is UNBOUND | 0 |

The sites above are a syscall's (or a fault's `READ`). These are the
`-internal` sites. They are printed for retried worker, fault and mount
bootstrap steps, and for the executor's one-shot `DRAIN_WRITE`:

| Site | Where | What it means | `number` |
|---|---|---|---|
| `view-round-refused-internal`, `view-retired-id-internal` | `hfs_view_exchange_send`, `hfs_view_exchange_round` | The same two round exits for any other ticket: the executor's `DIRTY_FREEZE`, the cleanup worker's `VIEW_RELEASE`, a fault's `VIEW_ACQUIRE` or `DIRTY_RESERVE`, the mount bootstrap's `VIEW_ACQUIRE` | ticket |
| `control-cells-busy-internal`, `ordinary-cells-busy-internal` | `hfs_control_request` | Every control cell of the class is in flight, for an operation no syscall sends directly (retirement, release, dirty, cleanup, gap and abandon exchanges). A fault's `DIRTY_RESERVE` prints `ordinary-cells-busy-internal` | next cell |
| `drain-write-internal` | `hfs_request_run` | The executor's `DRAIN_WRITE` ended `-EAGAIN` at any stage (ALLOCATE, CALL, QUERY, REJECTED or TERMINAL `WouldBlock`). `DRAIN_WRITE` never goes through `hfs_call`, and it is not retried: the worker then stops with `view control worker stopped, error -11, ... at DRAIN_WRITE` | claim |

`hfs_control_request` prints nothing for `VIEW_ACQUIRE`, `VIEW_QUERY`,
`ALLOCATE`, `CALL` and `QUERY`: it sees only the wire name, so the rows
above print for it.

Two exits are no longer `-EAGAIN` at all (the fixes below). When their wait
runs out they return `-ETIMEDOUT` with a line of their own:

- `... <OP> not sent: the view did not settle before its request could be
  stamped (-ETIMEDOUT)`
- `... result committed but its new inode's registration timed out behind a
  recall (-ETIMEDOUT); result retained unadopted, retirement floor pinned`

Internal `-EAGAIN`s that never reach a syscall got no line: the transport's
send retry, a `VIEW_ACK` BLOCKED, retirement rounds, the cleanup worker,
fault retries, the bootstrap bind and `hfs_attr_enter` (handled by a
restamp).

### Two defects found and fixed

A recall's STOP waits only for admitted view tokens. It does not wait for a
syscall that has published its observation and is past `hfs_begin`. So the
view can leave LIVE in the middle of a syscall. Two later steps of the same
syscall need a LIVE view, and both returned `-EAGAIN` to userspace at once,
with no log line:

1. **The request's view stamp** (`hfs_call_prepare` →
   `hfs_view_snapshot_target`). This runs before the request is numbered,
   so the host never sees a claim. That matches r37's "no host claim names
   the file".
2. **A new inode's registration** (`hfs_inode_get` →
   `hfs_view_register_inode`). This runs after the host answered the LOOKUP
   or CREATE. The host has a claim, and for a CREATE the file exists.

The fix is the same for both. The syscall waits for the view to settle
(`hfs_view_live_wait`, at most `HFS_VIEW_ENTER_WAIT_MS`, 30 s) and then
repeats the step. The first case drops its request and reservation before
it waits and starts the call over, so nothing is numbered or sent twice.

What the waits cost:

- **Up to 60 s for one new inode.** The registration can wait 30 s, and
  the attribute install right after it has its own 30 s wait (it had that
  before z25).
- **A page fault can wait too.** A fault's READ goes through `hfs_call`, so
  it can now wait up to 30 s for the recall, holding `mmap_lock` for read.
  The review found no deadlock. The wait does not help that fault: its
  page's stamp predates the recall, so its grant fails `-ESTALE` afterwards
  anyway. It was left as is (one rule for every call); failing fast in
  fault context is a possible follow-up.
- **Two fence transitions do not wake the wait** (a view revision at
  `U64_MAX`, which cannot happen in practice), and a transport failure is
  not a view refusal. A waiter then gets `-ETIMEDOUT` after 30 s instead of
  `-ESTALE` at once. The existing attribute-install wait behaves the same.

Defaults taken (Paul's "always assume the default" rule):

- **Wait only for a recall.** An UNBOUND view keeps the old `-EAGAIN`, now
  with a line. A fenced or failed view returns `-ESTALE`.
- **Bounded.** The wait ends with `-ETIMEDOUT` and a line. It never blocks
  the session.
- **No retry of an effect.** Nothing is re-sent after the host committed.
  The second fix only repeats the local registration.

Test: `tests/controlled_received/z25_test.inc` and the z25 steps in
`et4_test.inc`'s inode sites (the inode is checked to be on the view's
recall inventory after the wait). Red first, against the unfixed code:
`z25 call during a recall gave -11 after 0 ms, want -12 after the reopen`
and `et4 inode sites line 680: LOOKUP present gave -11, want 0`.

### Cause verdict: unproven

Neither run can be attributed from its record. The guest log was empty in
both, and that is what the new line changes. The candidates, ranked by how
well they fit r37 (create-exclusive, no host claim, no `Holds` entry,
failure within about 0.1 s of the recall's end) and r34 (payload `stat`):

| Rank | Candidate | Next run's site | For | Against |
|---|---|---|---|---|
| 1 | Lease acquisition right after the reopen (candidate 1) | `view-retired-id`, `lease-exchange`, `observation-begin` | A syscall that arrives during a recall waits in `hfs_mmap_begin` and acquires its lease the moment the view reopens. That puts the failure at the recall's end in both runs. It leaves no host claim | By design the guest never sends a retired id. No concrete path is shown |
| 2 | View stamp during a recall (fixed) | none; `-ETIMEDOUT` line if the wait runs out | No host claim, no line: fits r37 | The STOP must land in the short gap between `hfs_begin` and the stamp. The failure would be at the guest's STOP. Whether that is near the host recall's end is not in the record |
| 3 | New inode's registration during a recall (fixed) | none; `-ETIMEDOUT` line if the wait runs out | A wide gap (the whole CALL round trip). Fits r34's `stat` of a path not yet cached | The host would have a claim for the LOOKUP or CREATE. r37 found none naming `group-tail` (its record's caveat: the ledgers may prune retired claims, which looks unlikely there) |
| 4 | Earmarked allocation fence (candidate 2) | `call-fence-earmarked` | Fails at once, silently | Needs a dirty mmap reservation. T1 `credentials` maps nothing. r34's T2 did `msync` |
| 5 | `Reserve` hold (candidate 3) | `call-rejected`, `terminal-result` | Silent on the guest | r37's `Holds` was null and no claim exists |
| 6 | Cells or cookies used up | `view-round-refused`, `call-refused`, `query-refused`, `allocate-refused`, `provider-enter` | Silent | Needs 16 reserved cells or all operation cookies in use at once. T1 runs one process at a time |

One offline check would separate rank 3 from the rest for r37: whether
`group-tail` exists in T1's retained directory. If it does, the CREATE
reached the host. That needs lab access, which z25 did not have.

### What the next run needs

- **A new candidate.** The guest patches changed (0003 and 0004), so the
  kernel must be rebuilt and the fill re-pinned and reviewed before the
  next zq3 run. Under z15's resume rule this resets resume credit.
- **The same rebuild carries a25.** Task a25 changed
  `tools/integration/artifacts/kernel.config` (`CONFIG_BPF_SYSCALL`,
  `CONFIG_CGROUP_BPF`, `CONFIG_CGROUP_DEVICE`, for T7's pod). One kernel
  rebuild bundles that config with the z25 patches.
- **The guest-log rule.** The fill's block grep must include `eagain-exit`
  ([run plan](zq3-run-plan.md#guest-log-findings-z25)).
- **Still open.** A live-family guest-side test of an observation across a
  completing recall (r35 obligation above) is not written. The z25 tests
  drive the two fixed steps with a view put into a recall by hand.

## Observer analysis (2026-12-16, task r35)

An observer session re-read the r37 evidence on 2026-12-16 (its analysis,
not Paul's). Its conclusion: R37-1 was **very likely, not proven**, rank 2,
the view stamp during a recall, which z25 fixes. The call began while the
view was LIVE and failed as the recall's STOP landed. Task r35 checked what
it could without opening a `ctrl-run/*/stdout.log` (those files hold
release tokens).

**Timing (reported by the observer, not verified here).** The observer read
these from r37's `ctrl-run/credentials/stdout.log`:

- `create-exclusive` sequence 8 was invoked at guest monotonic 224.392 s.
  Its errno 11 reply came at 225.759 s.
- The `failure` event that carries `wall_ns` came at 234.154 s, 8.394 s
  later, after the probe's fd cleanup.

So the `EAGAIN` itself was at about 11:41:15.450Z by the guest clock, not
at 11:41:23.844Z. Recall `7503bb72` started at 11:41:15.160Z (host). With
r36's guest−f3 offset of +50 to +223 ms (not measured in r37), the error
came about 0.07 to 0.24 s after the recall started, not 0.1 s after it
ended. The recall's STOPPED ACK came at +2.80 s, so a guest STOP soon after
the start fits.

**Verified here, from token-free files:**

- `transport.json`: `last_failure.wall_ns` is 1797334883844466681
  (11:41:23.844Z). `last_failed_reply` is `create-exclusive`, sequence 8,
  errno 11, and has no timestamp. 11:41:23.844Z minus the observer's
  8.394 s gives 11:41:15.450Z, 0.291 s after the recall started (before
  the clock offset).
- `p10-admission-credentials.json`: failure at +44,876.9 ms, terminal at
  +48,533.6 ms. It has no reply time either. **No token-free file holds
  the errno reply's time**, so the 8.394 s gap is not verified.
- `recalls-t1.json`, recall `7503bb72` (m0, `a25163de…`): started
  11:41:15.159533Z, RECALL phase 2,804,246 µs, STOPPED ACK at
  +2,801,847 µs (11:41:17.961Z), REOPENED at +8,587,012 µs, ended at
  +8,589,860 µs (11:41:23.749Z).
- `obs-credentials-fail.json`, m0's provider ledger (`a25163de…`, the
  observer's "provider-0"): one principal, Allocated 53, Retired 51
  (the observer's High 53 / Floor 51), Entries 2, Open 0, Pending empty;
  Recent 53 `PROCESS_EXIT` and 52 `DESCRIPTION_RELEASE`, both TERMINAL.
  The baseline OBSERVE had Allocated 8, Retired 6. So 45 claims were
  taken during T1, and all but the last two were retired. Read with
  Entries 2, the ledger keeps only the unretired ones: claims are
  recycled (a reading of the counters).
- The code path (item 4 below), at pin `fe4079d5` and on main after z25.

**Not verified here:** claims 48 to 51 (`DESCRIPTION_CLOSE`,
`DESCRIPTION_RELEASE`, `FORGET`, `DESCRIPTION_CLOSE`). The OBSERVE
`Recent` list holds only the last two. The observer's claim that an
unadopted CREATE result would have pinned the floor is its reading of the
daemon and was not checked.

The observer's points:

1. **The "0.1 s after the recall ended" premise is wrong.** It compared
   the recall's end with `last_failure.wall_ns`, which is stamped after
   the fd cleanup. See the timing above.
2. **Rank 3 (registration of a new inode after a committed CREATE) does
   not fit.** m0's ledger retired every claim up to 51 of 53, and an
   unadopted CREATE would have held the floor. Claims are recycled, so
   "no host claim names `group-tail`" proves little on its own, and the
   r37 record's "pruning looks unlikely" is wrong.
3. **Rank 1 loses its main argument**, the timing at the recall's end.
   **Rank 4** needs a dirty mmap, and T1 has none.
4. **The gap between `hfs_begin` and the stamp is not always short.**
   Verified at `fe4079d5`: `hfs_call_once` runs `hfs_call_reserve` →
   `hfs_charge` first. On `-ENOSPC` or `-EAGAIN`, `hfs_charge` can run a
   whole `hfs_retire_shared` exchange before `hfs_call_prepare` stamps
   the view. `hfs_view_snapshot_target` returns `-EAGAIN` for any view
   that is not LIVE, and `hfs_call_prepare` returned that error as is. On
   main (z25), `hfs_call_prepare` maps it to `-HFS_EVIEW`, and `hfs_call`
   waits for the recall and starts over. z25's red test showed the same
   -11 on the unfixed code (`z25 call during a recall gave -11 after
   0 ms`).
5. **r34 fits, but less well.** Reported by the observer, not verified:
   from an r34 `ctrl-run` `stdout.log`, the payload `stat` has
   no reply event. Its failure stamp (guest monotonic 826.241 s) also
   follows the fd cleanup, 12.5 s after the open-leaf reply, with recall
   `909555ea` in between. Verified for r34: `recalls-p11` lists
   `909555ea` (m0, `555ac350…`) at 06:50:53.550Z, 5.63 s, RECALL phase
   0.93 s. The release `transport.json` predates the `last_failure` and
   `last_failed_reply` fields (both null), and RUN-LOG's `p10-admission`
   summary gives only failure +28,271 ms and terminal +32,191 ms. r34
   could be rank 2 or rank 3. z25 fixes both.

The cause stays unproven until a run on a z25 kernel. On such a kernel
rank 2 no longer fails: a recall makes the syscall wait. Time any guest
errno from its reply event, not from `last_failure.wall_ns`
([run plan](zq3-run-plan.md#guest-log-findings-z25)).

## Pins

- `guest.py` and `controller.py` change, so their sha256 pins move in the
  next fill. Under z15's resume rule (PM-9), this resets resume credit.
- The OBSERVE `Holds` record is in the daemon. Getting it in r35 needs a
  daemon rebuild. It is diagnostic only, and changes no answer.
- Task 225 left the guest kernel patches unchanged. **Task z25 changes
  them** (0003 and 0004; `source.json` moves), so the guest kernel pin
  moves in the next fill.
