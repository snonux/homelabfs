# R38-3: m1's recall waited for the blocked m0 (task w35, 2026-12-16)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


This is a follow-up to zq3-r38 finding R38-3. The run record is
`docs/lab/results/20261216-zq3-r38/README.md` on branch `zq3-r38-record`.
The task had no lab access. Everything here comes from the record, the
code and local tests.

**Status: the cause is in the daemon (`internal/viewcontrol`) and is fixed
there. The guest kernel is unchanged. The fix has not run on f3.** The next
zq3 run needs a new candidate (a daemon rebuild) and a re-pinned fill.

## What happened in r38 (facts from the record)

- T9's armed CALL blocked m0 at 08:37:36.93Z. m0's view worker stopped at
  VIEW_WAIT 0.1 s later.
- The post-CALL OBSERVE showed view **Leases 2**.
- At 08:37:42.37Z m1's re-read requested an `EXPECTED_TARGET/VIEW_ACQUIRE`
  recall with scope ALL. It stayed OPEN with acks=1.
- m1's `lstat`, listing and later `open-root` each ended at the 30 s reply
  bound (errno 110). `Recall` stayed true and T10's RESTART was refused.
- In zq3-r36, with the r35 candidate, the post-CALL OBSERVE showed
  **Leases 0**. The run had no EXPECTED_TARGET recall at all, T9 reached
  its classification and T10 FENCED.

## Cause

**R38-3 is not a regression of the r38 daemon. It is timing: whether m0
still held a lease at the moment it blocked.** The evidence:

- `git diff 5ecabfd8 43fbbcf5 -- internal/viewcontrol` is empty.
- `git diff 5ecabfd8 43fbbcf5 -- internal/controlledvalidation
  internal/guestbridge` shows only e25 (`reserve_hold.go`,
  `evidence_claims.go`, one test hook) and a README line.
- The two runs differ in one recorded number before the recall: the
  post-CALL `Leases` (r36: 0, r38: 2).

`internal/viewcontrol` is byte-identical in the two daemons (`5ecabfd8` and
`43fbbcf5`). Between them the daemon changed only in e25
(`controlledvalidation`: `pendingHolder` stops at the first holder, the
`HSt` field is gone) and in the off-by-default R10/R11 wiring. Neither
touches recall scope or ACK accounting. So this is not a regression of the
r38 daemon. The path has existed since vj4 and was first reached in r38:

1. m0 held two leases (kinds not recorded) after its MKDIR CALL. One way
   to get there, and the one the tests replay: m0 holds its own
   observation leases (Targeted DOMAIN READ) when the CALL is admitted.
   Since vj4 a CALL does not conflict with its own observation leases
   (`self_conflict.go`), so they stay active on the pre-MKDIR cut, and the
   design expects the guest's queued release to end that window. Inference
   in favour: an own PAGE, OBJECT or untargeted lease held at admission
   would have started a CALL_CONFLICT recall, and r38 records none (22
   recalls: 16 RELEASE, 6 EXPECTED_TARGET). It does not cover a lease taken
   during the 38 s the CALL was in flight.
2. The lost reply blocked m0. A blocked guest never sends those releases:
   its view worker stops, and `hfs_mmap_cleanup` keeps its leases once
   `control->error` is set (patch 0004; r35 pre-mortem PM-7). That is the
   Leases 2.
3. m1's re-read expected its installed, pre-MKDIR view, so its
   VIEW_ACQUIRE hit `expectedMismatch`. `mismatchRecallScope` scopes that
   recall to the requester only when every active peer lease is on a cut
   observably equal to the current one. At least one of m0's two leases
   failed that check (on the older cut, or untargeted), so the recall was
   **all-domain**.
4. An all-domain recall waits in RECALL for every participant's STOPPED.
   m0 could not send one. The participant fence (0a4) does not apply: it
   needs the session's certified STOPPED and no active lease. So the recall
   never ended.

Why r36 passed: m0 had released its leases before it blocked (its CALL
took 8.0 s, against 38.0 s in r38), so step 3 found an idle peer and no
all-domain recall was needed (r36 records no EXPECTED_TARGET recall). Why m0 still held leases in r38 is not known from the record. The next
section weighs the two candidates.

## The T7 confound (r38 ran T7 before T9; r36 did not run T7)

The candidate is not the only difference between r36 and r38. Facts from
the record:

- r38 used the T7-early order. T7's run line ran 08:36:25-08:36:50 and
  ended about 18 s before T9's ARM. w0 started (PID 13982) with m0 bound
  into it; w1 was refused (R38-1).
- After the failed T7 the containers and `$G/pod` were preserved and
  nothing was killed. w0's workload has its own 240 s deadline, so it
  could have run until about 08:40:45. That covers T9's CALL
  (to 08:37:36.93Z), m1's recall start (08:37:42Z), the re-read and T10's
  quiesce (to 08:39:54Z).
- The record says whether w0 was still running during T9 is unknown.
- Phase 11's normal m0 unmount (after 08:41:20Z) was not busy, rc 0 in 1 s.
- T9's CALL took 38.0 s in r38 and 8.0 s in r36. After it, m0 had Open 1
  (`DESCRIPTION_RELEASE` 739 ALLOCATED) and view Leases 2.

Could a lingering w0 explain the ALL-scope recall? **Yes, and it is the
more likely source of the two leases.** Any w0 syscall on m0 takes a lease
in m0's session, and a lease held when the session blocks is kept (PM-7).
m1's mismatch recall is all-domain as soon as m0 holds one active lease on
an older cut, whoever in the guest took it. A w0 process that was reading
m0 when the CALL's reply was lost fits Leases 2, Open 1 and the slower
CALL. Without T7, r36's m0 was idle when it blocked.

Could it explain the missing ACK? **No, and it does not need to.** The ACK
is missing because m0's view worker stopped when the session blocked. That
happens in every T9, with or without T7. A lingering handle or mapping
only decides whether there is a lease for the recall to wait on.

What the record rules out:

- A daemon regression in recall scope or ACK accounting: the code is
  byte-identical.
- An open handle or mapping on m0 at the Phase 11 unmount: it was not busy.

What the record cannot rule out:

- That w0 was running and using m0 during T9 and T10. The unmount came
  after w0's 240 s deadline, so "not busy" says nothing about 08:37Z.
- That the two leases were **not** observation leases. The public record
  gives the count, not the kinds. A w0 `mmap` of a file on m0 would hold a
  PAGE lease. The kinds are in the private post-CALL OBSERVE
  (`t9` evidence, seq 22), which this task could not read.
- That the r38 kernel (z25's changes to patches 0003 and 0004) changed
  when m0 releases its leases. No evidence points there, and none
  excludes it.

Consequences:

- The daemon defect is real either way: an all-domain recall waited
  without a bound for a domain that could not answer. The fix covers the
  case where that domain holds only observation leases.
- If the two leases included a PAGE or OBJECT lease from w0, the fix
  deliberately does **not** fence m0, and the recall still waits. T9 then
  needs the harness to make sure no T7 container is left before T9 arms
  (wait out w0's deadline or remove the containers on a failed T7). That
  is a harness change for the next fill, not part of this task.
- The next fill should record the lease kinds from the post-CALL OBSERVE
  and whether any T7 container is running at T9's ARM, so the next run
  settles this.

## Fix (`internal/viewcontrol/unstopped_fence.go`)

A first draft of this task only left the silent m0 out of m1's recall and
kept m0's lease valid. Review rejected that as failing open: a peer that
is only paused could come back and read under a lease the recall had
skipped. The fix below never skips a domain whose lease stays valid.

**A participant that is silent in RECALL is fenced, and its observation
leases are revoked in the same protected write.** All of these must hold:

- the recall is in RECALL and the session owes its STOPPED;
- every active lease of the session is an observation lease (Targeted
  DOMAIN READ). Such a lease authorizes no PTE and publishes no cache that
  STOP must revoke; its holder reads through RPCs. je4's recall-free
  release and vj4's self admission already rest on that;
- the session has no open reservation;
- its view worker has sent no VIEW_POLL and no VIEW_ACK for
  `StalledParticipantBound` (60 s, the 0a4 bound of two guest transport
  windows; a live worker reposts VIEW_WAIT every 10 ms). The time counts
  from its last such request if this daemon saw one, else from the daemon's
  first sight of the phase.

Why this is fail-closed:

- From that write on, every request of the session is refused with
  `ErrSessionFenced`, for good: its poll, its acquisitions and every CALL
  (GETATTR, LOOKUP and READ included). Its leases are inactive. So a guest
  that was only paused cannot serve a read from its old cut when it
  resumes: an observation holds no PTE and no cache, and every read it
  tries is refused by the host.
- A session holding a PAGE, OBJECT, EXCLUSIVE_DIRTY or untargeted lease, or
  an open reservation, is **never** fenced this way. Those can carry PTEs,
  cache or dirty bytes, and the guest says its block is "not a declaration
  of physical STOPPED" (`hfs_mmap_fail`). The recall keeps waiting for it,
  and only the operator can end that.
- A wrong guess (a live guest starved for 60 s) costs that guest its
  session. It is safe, and it is recorded: the ledger's `Fenced` row (phase
  RECALL, the revoked lease IDs), the recall history's `fenced` row and
  OBSERVE's `Fenced` count.
- The runtime Facts check the fence on their own (`controlledruntime`
  `validFenced`): without an archived STOPPED they accept it only for phase
  RECALL, with every revoked lease still in the ledger an inactive
  observation lease of that session and no open reservation of it.
- A daemon before this change refuses a ledger that holds such a fence.

**No explicit block state is used, because the host has none.**
`hfs_session_block` is guest-local (hh4 design: "The host sees nothing").
The only host-bound sign is ABANDON, which goes to the per-session claims
provider, is sent only when the guest has stranded claims, and is recorded
only when a claim was declined. Default taken under "always assume the
default": keep the 0a4 silence criterion and make it safe by fencing.
Feeding ABANDON to the view controller as an immediate block signal is a
possible follow-up; it would remove the 60 s wait.

## Tests

`internal/viewcontrol/zq3_r38_blocked_peer_replay_test.go`:

- `TestZQ3R38BlockedObserverIsFencedOutOfRecall` replays the r38 shape: m0
  holds an observation, its own MKDIR is admitted beside it, m0 goes
  silent, 5.3 s later m1's re-read starts the ALL recall and m1
  acknowledges STOPPED (acks=1). Red first (fence switched off): `m0 not
  fenced (recall … Phase:RECALL …)`. Now m0 is fenced at exactly 60 s of
  silence, not 1 ms earlier, its lease is revoked, the recall completes
  with m1 alone, m1's next observation is granted and only m1's fence
  advances.
- `TestZQ3R38ResumedObserverCannotReadOldCut`: the silent m0 comes back.
  Its poll, an observation expecting its old view, a GETATTR and another
  CALL each get an Unavailable error, also after a controller reopen, and a
  later recall issues it no event.
- `TestZQ3R38SlowLiveObserverIsNeverFenced` (negative): a loaded m0 that
  gets one poll through per 59 s is never fenced over five bounds; the
  recall keeps both participants, m0's lease stays active, and m0's late
  STOPPED completes the recall with both domains.
- `TestUnstoppedFenceConditions` (negative): with an untargeted, PAGE,
  OBJECT or EXCLUSIVE_DIRTY lease, or an open reservation, m0 is not fenced
  after ten bounds and the recall still waits.
- `TestUnstoppedFenceLedgerValidation` and, in `controlledruntime`,
  `TestFactsVerifyUnstoppedFence`: a fence without an archived STOPPED is
  accepted only in the shape the controller writes.

## What the next fill's T9 and T10 expect

- **Timing rule for T9:** start the re-read at least **70 s** after the
  CALL step returns (60 s bound plus margin; add an explicit wait after
  the post-CALL OBSERVE). The guard budget has room: T9 with T10 is
  charged 990 s and used 92 s in r36.
- **T9, m0 holding observation leases when it blocks (the r38 shape):**
  m1's re-read starts an `EXPECTED_TARGET/VIEW_ACQUIRE` recall with scope
  ALL. m1's first poll after its STOPPED fences m0. The recall ends
  COMPLETED with a `fenced` row for m0 in phase RECALL. m1's `lstat` and
  listing return without errno 110, and the expected classification is
  `dropped-reply-effect-committed-and-visible` with `armed_domain_blocked`
  true.
- **If the re-read starts earlier than 60 s after m0's stop** (r38: 5.3 s):
  the ALL recall stays OPEN with acks=1 until m0's silence reaches 60 s,
  then completes. m1's reply waits that began more than 30 s before that
  moment end at errno 110, so T9 is `inconsistent` again, but `Recall` is
  false afterwards. Record that as a timing miss of the fill, not as a new
  finding.
- **T9, m0 holding no lease (the r36 shape):** unchanged; no ALL recall.
- **Before T9's ARM:** record whether a T7 container is still running, and
  record the lease kinds of m0 from the post-CALL OBSERVE. A PAGE, OBJECT
  or untargeted lease on a blocked m0 means the recall will wait; do not
  expect the classification then.
- **T10:** the post-quiesce OBSERVE shows `Recall` **false** and
  `Fenced` 1. m0's two lease rows are inactive but stay in the ledger
  until an operator retirement, so `Leases` is expected to be non-zero and
  `correlate.py command --operation restart` still refuses, now for that
  one reason. That is the PM-7 outcome (run-plan rules 1 to 5): T10 and T11
  unrun. Whether `quiesced` should accept inactive rows of a fenced
  session is a harness question for the next fill review; this task does
  not change `correlate.py`.
- **Still a finding:** an OPEN ALL-scope recall that waits more than 60 s
  for a silent domain. With this fix that means the domain holds a
  non-observation lease or an open reservation.

## Gaps

- Not run on f3. The tests model the host side only; the guest's block is
  modelled as silence.
- The silence clock counts only requests the daemon has absorbed. If the
  daemon process itself stalls for 60 s or more (host load, as in c35), a
  live guest's queued VIEW_WAITs are not yet counted when the other
  participant's first poll after the stall runs the check, so a live guest
  can be fenced spuriously. That fails closed, but it loses the session.
- Why m0 held two leases at block time in r38 is unproven. A preserved T7
  w0 is the likely source; the record cannot confirm it or give the lease
  kinds (see the T7 confound). If one was a PAGE or OBJECT lease, this fix
  does not apply and T9 needs the T7 containers gone first.
- The 60 s wait is longer than the guest's 30 s reply bound, so T9 needs
  the timing rule above. An explicit block signal (ABANDON) would remove
  it.
- A recall that must wait for a silent domain with a non-observation lease
  still waits without a bound. That is the fail-closed default.
