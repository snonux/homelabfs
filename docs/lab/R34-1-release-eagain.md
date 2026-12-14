# R34-1: the zq3-r34 T2 release `EAGAIN` (task 225)

This is a follow-up to [zq3-r34 R34-1](results/20261214-zq3-r34/README.md#r34-1-t2-sync-release-failed-with-eagain)
and to [r35 pre-mortem PM-1](r35-premortem.md). It does not change the
r34 record. No lab access was used: everything below comes from reading the
code, plus local tests.

## Which call failed (facts)

- Two calls in r34's `guest.py` release can raise
  `BlockingIOError [Errno 11] … 'sync'`:
  - `os.stat("sync", dir_fd=leaf)` in `Retention.inventory`, called from
    `authenticate`. It runs **before** the retention record is consumed.
  - `os.unlink("sync", dir_fd=leaf)`, the second payload unlink. It runs
    **after** the record is consumed.

  `sync` is the second name in both loops, and the leaf is named
  `zq3-<run>-sync`, so the leaf itself is ruled out.
- r34's `release/transport.json` can tell the two apart without any token:
  **`stdout_events` 12 means the `stat` failed** (8 admission events, 2
  `open-leaf`, the failure, the terminal) and **18 means the unlink
  failed**. The `stat` was not a recorded call, so it emitted no
  `invoke`/`reply` pair. PM-1 counted this, and the local red runs agree:
  with admission mocked, a failed `stat` gives 4 events and a failed unlink
  gives 10, a difference of 6.
- If the count is 12, the record was not consumed and the leaf is complete.
  The `release-dispatching-uncertain` state is then more cautious than the
  facts require, but only an allowed reader of the private evidence can
  check the count.

## Where the `EAGAIN` came from

**Facts from the code:**

- Every VFS operation goes through `hfs_begin` → `hfs_mmap_begin`. The
  BLOCKED retry (re4, 1h4, qe4) depends on the kind of operation, not on
  case versus release. An observation (`stat`'s LOOKUP/GETATTR) takes a
  DOMAIN lease and backs off on BLOCKED. A mutation (UNLINK) takes no lease
  and never meets that retry. So r34's guess, "the release lacks the case
  path's retry", does not match the code.
- Every give-up after a BLOCKED answer logs a line. r34's guest logged none,
  so the `EAGAIN` came from a silent exit. The silent exits are a
  `RETIRED_ID` or local `-EAGAIN` on a lease acquisition, an allocation
  fence held by an earmarked owner, and **a host CALL answer
  `REJECTED`/`WouldBlock`**, which `hfs_result_code` maps to `-EAGAIN`.
- The daemon produced that last answer for a transient condition.
  `guestbridge.Service.call` answered every `Claims.Reserve` error with
  `REJECTED <code>`. `controlledvalidation.Provider.Reserve` returns
  `WouldBlock` from `checkPendingStage` while another operation of the same
  guest session is PENDING with a protected plan. The same hold in
  `execute`/`loadExact` is treated as uncertain (the claim stays RESERVED
  and the guest's QUERY resumes it). At `Reserve`, however, it became a
  definite refusal that reached user space as `EAGAIN`. Both candidate
  calls send CALLs that go through `Reserve`: the `stat` sends
  LOOKUP/GETATTR, the unlink sends UNLINK.

**Guesses (not verified):**

- Recall `909555ea…` on m0's domain completed about 0.1 s before the
  failure. After its REOPEN, the claims of m0's session that were held
  during the recall resume together. One was PENDING when the next CALL's
  `Reserve` arrived, which returned `WouldBlock`, then `REJECTED`, then
  `EAGAIN`. The other silent exits (a `RETIRED_ID` in live family mode, an
  earmarked fence) are not ruled out.

## Fix

1. **Product (daemon), `internal/guestbridge/service.go`:** a `WouldBlock`
   from `Claims.Reserve` is returned to the transport as an Execute error.
   `Reserve` wrote nothing, so the transport's retry ring re-runs the
   identical cell every 10 ms while the guest polls within its own 30 s
   request window. A held cell that never clears ends in the guest's
   `ETIMEDOUT`, which is uncertain, never `EAGAIN`. Definite refusals
   (`Stale`, `Permission`, `NoSpace`, …) stay `REJECTED`. Lock conflicts are
   not affected: TryLock's `WouldBlock` is an execution result, not a
   `Reserve` error, so T6's lock semantics are unchanged. This covers every
   tool that issues CALLs (T3-T11, `guest-lock-probe.py`, `pod_workload.py`),
   not only `guest.py`. Three controlledvalidation tests pinned the old
   `REJECTED` answer. They now pin the property that still holds: the held
   CALL gets no answer, is never admitted, and its gap still resolves
   (`TestBridgePendingOpenBlocksNewSnapshotUntilExactRecovery`,
   `TestBridgePendingExitCannotLoseExitedMarker`,
   `TestExitMarkerOverCreditFailsClosed`). Trade-off: a hold that never
   clears now costs the guest its 30 s request window and ends in
   `ETIMEDOUT` (uncertain, abandon path) instead of an immediate `EAGAIN`.
2. **`guest.py` release (defence in depth, visible):** each release step is
   named. The inventory's `stat`/`fstat`/`listdir` are recorded
   `Probe.call`s, used on the release only, so `retain()` is unchanged. An
   `EAGAIN` is retried after 0.5, 1, 2 and 4 s, and never into the last
   10 s of the request. Every retry emits a token-free `release-retry`
   event. The safety rules still hold:
   - the record is consumed once, before the first unlink, and never
     replayed;
   - a retried unlink or rmdir that succeeds shows that the earlier attempt
     had no effect;
   - `ENOENT` on a retry after an `EAGAIN` fails the release with
     `after_eagain: true`, so it stays uncertain and is never read as a
     success.
3. **Token-free evidence:** `main`'s failure event carries `syscall`,
   `role` (`payload`, `leaf`, `record` or `run-directory`, never a name),
   `record_consumed`, `attempt`, `after_eagain` and `payload_index`.
   `controller.py` projects these into the release's `transport.json` as
   `last_failure`, adds `last_failed_reply` (the last `reply` with a
   non-zero errno) and `release_retries`. r34's `transport.json` kept only
   the terminal.

## Pins and open points

- **Candidate rebuild needed (daemon only).** The fix that removes the
  `EAGAIN` is in the daemon (`guestbridge`). The guest kernel patches are
  unchanged. `guest.py` and `controller.py` change, so their sha256 pins
  move in the next fill. Under z15's resume rule (PM-9) this resets resume
  credit.
- **Not done (needs a guest kernel change and rebuild):** PM-1's
  rate-limited line on every silent `-EAGAIN` exit (the `RETIRED_ID`/local
  exit and the earmarked fence), and a guest-side test of an observation
  and a mutation across a completing recall in live family mode.
- With the daemon fix in place, `release_retries` > 0 or any `EAGAIN` in a
  release is a finding. It would point to one of the kernel-side silent
  exits above.
