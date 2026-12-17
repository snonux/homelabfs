# D45-3: exporter mutex holds in the d45 evidence (task p45)

Offline analysis of zq3-d45-1 (2026-12-17), a diagnostic run, not a zq3
run. The run record is the `README.md` in this directory (on branch
`d45-record`, `2af1d29a`, until it is merged). Inputs: the nine f45
exporter `forwarder/timing` copies (`xread` p8-ready, p9, t1-t4, diag,
p11), the six guest `recall_timing_v1` copies, and c45's
`controller.recalls` and `recall_timings` from the last OBSERVE (seq 21,
all 17 recalls, nothing omitted). No lab or host access. Only
aggregated numbers are given here; the evidence stays private.

Times are UTC. "Hold" means the exporter's endpoint mutex
(`Hfs9p.mutex` in `tools/integration/lib9p/src/hfs9p.c`).

## 1. What `long_hold` is, and the "22,866 entries, >= 457 s" reading

From the code (`_timing_hold_begin`, `_timing_hold_end`,
`HFS9P_TIMING_LONG_HOLD_US`):

- **Per acquisition:** one `long_hold` record for each timed hold of the
  endpoint mutex that lasted **>= 20,000 us (20 ms)**, taken with
  `CLOCK_MONOTONIC` from just after a successful `trylock` to just before
  the matching unlock. It is not a sample.
- **Which holds are timed:** a guest SEND exchange, a guest FETCH
  exchange, and a wait-worker pass that stepped at least one VIEW_WAIT.
  Idle worker passes (every 4 ms), session setup, snapshots and pause are
  not timed and never enter `long_hold`.
- **Counted cumulatively since exporter start:** each record's `n` is its
  zero-based number since the exporter started. The ring keeps only the
  newest 32. This exporter started at **10:01:31Z** (process start time in
  the run log, Phase 8 launch at 10:01:30.94Z).
- **What 22,866 is:** the join's `exporter.gaps.long_hold` list. It
  counts the `n` values that are **missing between the copies the join
  read** (p9, t1-t4, diag), that is, records overwritten in the ring. It
  is not the number of long holds. The copies span **`n` 1,495-24,552,
  that is 23,058 long holds**, of which 6 x 32 = 192 were still in a ring
  when read; 23,058 - 192 = 22,866. Up to 32 of them (`n` 1,495-1,526,
  p9's ring) came before p9's read at 10:03:26.7Z; the count inside the
  p9-diag window (to 10:24:32.8Z, 1,266 s) is about 23,026.
- **Totals:** 24,948 long holds over the exporter's life (to 10:25:00Z).
  The reading's lower bound holds: about 23,026 x 20 ms = **at least
  460 s** of long holds in the p9-diag window. The f45 histograms give the full
  figure, and it is much larger: all timed holds in that window add up to
  **1,230 s in 1,266 s of wall time (97.2 %)**. Over the exporter's life
  it was 1,350.5 s in about 1,409 s (95.8 %). Holds of one mutex cannot
  overlap, so **the mutex was held 94.6 % or more of the time in every
  window between two reads** (table in section 2).
- **Not recall delay:** these holds are the mutex's total busy time
  across all guest traffic and polling. They cannot be added to a
  recall's duration (section 3).
- **Why the join "confirmed" candidates 5 and 6:** neither verdict used
  `long_hold`. Candidate 5 was confirmed by the refusal rule:
  124,441 refusals x 11 ms / 100 daemon rows = 13.7 s per phase, at or
  above 0.25 s. That rule charges every refusal of the run, idle polling
  included, to the 100 rows, so it overstates the cost per phase. Its
  fsync branch was false: ledger fsyncs were 31.7 s, far from half of the
  worker's 386 s of holds (both cumulative since exporter start, from the
  diag copy the join read; section 2's 339.4 s worker figure is the
  p9 -> diag difference). Candidate 6 was confirmed by
  `order_hold_end_expired` = 5 > 0.

## 2. What runs under the mutex

Code paths that take the endpoint mutex with `trylock`:
`hfs9p_exchange` (guest SEND or FETCH), `_wait_worker_cb` (every 4 ms),
session add, connection setup, snapshot and recovery pause.

Inside a timed hold:

- `_verify` at the start of every exchange. It does 3 `fstat` calls on
  the native FUSE fds, then `verify_cb`, which takes the supervisor's
  mutex and runs `_verify_locked`:
  - `_observe`: `fstat`, `fstatfs`, two `fcntl`, `cap_rights_get` and
    `cap_fcntls_get` on each of the 3 fds;
  - a VERIFY request and reply over the control socket to the Go
    runtime;
  - for each session with features 32767, `controller_cb`, which runs
    that observation and round trip again.
- `_send`, `_fetch` and `_wait_step`, which call `_forward` and
  `_response`:
  - `_forward_protect`, then `_protect_snapshot`, which encodes the whole
    exporter state and calls `protect_cb`: ledger load, write,
    `fsync` of the file, then rename and `fsync` of the directory;
  - `_native_write`: one FUSE `pwrite` per chunk into the daemon;
  - `_response`: two FUSE `pread` calls (header, then body);
  - every VIEW_WAIT repost (`_wait_step`) is a new `_forward`, so it pays
    for one more protected snapshot, write and read pair;
  - between reposts, every worker pass (about every 4 ms when the mutex
    is free) steps each waiting entry again: `_forward` returns at once
    (already issued) and `_response` retries the native header `pread`
    until the reply is ready, each attempt with a full `_native_begin`.
    In p9 -> diag there were 50,635 native reads against 18,433 protected
    snapshots (one per forwarded cell), about 2.7 reads per forward, so
    these retried reads are a measurable part of ranks 1 and 2.
- `_native_begin` before **every** native `pwrite` and `pread` chunk. It
  calls `_verify` again (everything above), then `begin_io_cb`, which runs
  `_verify_locked` once more and keeps the supervisor's mutex until
  `end_io_cb`.

f45 times the snapshot encode, the protect (with its split), and each
`pwrite` and `pread`. It does **not** time `_verify`, `_native_begin` or
the VERIFY round trips. The daemon answers `fstat` and `fstatfs` on these
private nodes through `PrivateControl.GetAttr` and `StatFs`. Each call
authenticates the caller (`native`), and `GetAttr` returns no attribute
validity time. So, unless FreeBSD's fusefs caches these attributes
(**not verified on f3**), each `fstat` and `fstatfs` is a FUSE round trip
into the same daemon.

### Hold time by part (f45 histograms, sums)

| Window | Wall | Held | Busy | Encode | Protect (of it fsync) | Native write | Native read | Timed parts | Untimed rest |
|---|---|---|---|---|---|---|---|---|---|
| p9 -> diag | 1,266.1 s | 1,230.2 s | 97.2 % | 28.6 s (2.3 %) | 78.2 s (29.7 s, 2.4 %) | 82.0 s (6.7 %) | 159.4 s (13.0 %) | 348.2 s (28.3 %) | **882.0 s (71.7 %)** |
| exporter life | about 1,409 s | 1,350.5 s | 95.8 % | 31.1 s | 85.1 s (32.2 s) | 90.1 s | 175.2 s | 381.6 s (28.3 %) | **968.9 s (71.7 %)** |

Split by holder (p9 -> diag): FETCH 705.6 s (23,467 holds), worker 339.4 s
(7,946), SEND 185.2 s (7,462). Refusals: 124,441 (28,615 SEND,
95,826 FETCH), seen while the holder was the worker (72,297), a FETCH
(40,131), a SEND (10,963) or untimed (1,050). There were 10,971 VIEW_WAIT
reposts.

**The untimed rest scales with native I/O.** In every window between two
reads it comes to 12.0-13.7 ms per native `pwrite` or `pread`, including
the windows with no case running:

| Window | Wall | Busy | Native ops | Rest | Rest per native op |
|---|---|---|---|---|---|
| p8-ready -> p9 (no case) | 25.2 s | 95.1 % | 1,271 | 17.4 s | 13.7 ms |
| p9 -> t1 (T1) | 445.4 s | 97.4 % | 23,736 | 315.3 s | 13.3 ms |
| t1 -> t2 (T2) | 277.0 s | 97.3 % | 15,064 | 193.7 s | 12.9 ms |
| t2 -> t3 (T3) | 281.6 s | 97.5 % | 15,779 | 195.5 s | 12.4 ms |
| t3 -> t4 (T4) | 148.1 s | 96.8 % | 8,395 | 101.0 s | 12.0 ms |
| t4 -> diag (diagnostic) | 113.9 s | 95.6 % | 6,095 | 76.5 s | 12.6 ms |
| diag -> p11 (no case) | 27.3 s | 94.6 % | 1,349 | 17.9 s | 13.3 ms |

Each native op carries at least 2 VERIFY round trips and 15 `fstat` or
`fstatfs` calls (more with controlled sessions). Each exchange adds 1
round trip and 9 calls. At that rate the rest works out to 0.3-0.7 ms
per hidden call. That is plausible for an authenticated FUSE metadata
call or a local socket round trip on a loaded f3. It is an inference:
nothing times these calls.

## 3. How much of the slow cases the holds can explain

**The slow cases are mostly not recall time.** Case wall time below is
probe/next plus release. Recall time is the sum of the case's recalls'
`end_us`.

| Case | Case wall | Recalls | Recall time (sum of `end_us`) | Daemon SSH probe (c45 `prepare_us`, summed per ACK) | Guest ACK round trip (`ack_rtt`, summed per ACK) | ACK transport, summed per ACK = round trip - probe | Wall-time bound: min(transport, recall time - probe) | Order holds expired (1 s each) |
|---|---|---|---|---|---|---|---|---|
| T1 credentials | 338.1 s (208.7 + 129.4) | 6 (30 ACKs) | 46.3 s | 27.8 s | 44.7 s | 16.9 s (0.56 s per ACK) | **16.9 s** (5.0 % of case wall) | 1 |
| T2 sync | 220.9 s (130.8 + 90.1) | 4 (25 ACKs, one ALL) | 31.9 s | 19.8 s | 32.3 s | 12.5 s (0.50 s) | **12.1 s** (about 5.5 %, see note) | 0 |
| T3 metadata | 238.8 s (157.8 + 81.0) | 4 (30 ACKs, two ALL) | 33.7 s | 20.6 s | 48.6 s | 28.0 s (0.93 s) | **13.0 s** (about 5.5 %, see note) | 4 |
| T4 namespace | 102.4 s (49.4 + 53.0) | 1 (5 ACKs) | 5.5 s | 4.2 s | 5.4 s | 1.3 s (0.26 s) | **1.3 s** (1.3 %) | 0 |
| bootstrap (before T1) | n/a | 2 (10 ACKs) | 9.0 s | 6.6 s | 8.9 s | 2.3 s (0.23 s) | 2.3 s | 0 |

How the columns are derived:

- The ACK round trip is the guest's view: from VIEW_ACK handed to
  `hfs_control` to its return. It covers the SEND through the exporter,
  the daemon's handling (the SSH phase probe included) and the FETCH
  polls for the reply. Its histogram difference between two `gread`
  copies gives one case. Record counts match the daemon's ACK counts
  (30, 25, 30, 5).
- Minus the daemon's `prepare_us` (almost all of it the SSH probe,
  which runs outside the exporter), the rest is the time the exporter
  and the transport can account for, **summed over ACKs**. ACKs of one
  ALL recall run in parallel (T2 has one ALL recall, T3 two), so for T2
  and T3 the summed column is not wall time: T3's summed ACK round trips
  (48.6 s) exceed its recall time (33.7 s). The wall-time bound is
  therefore min(summed transport, recall time - summed probe). For the
  DOMAIN-only cases (T1, T4) it is exact as a bound; for T2 and T3 the
  probe sum also overlaps, so their bound is approximate.
- T4's figures from unrounded inputs: round trip 5.44 s, probe 4.15 s,
  transport 1.29 s, probe share of recall time 75.2 %.
- Daemon saves were 0.03-0.26 s per case, and the guest queue and stop
  waits were negligible: `stop_wait` max 7 us, all queue waits 1.35 s
  for the whole boot. Candidate 7 stays excluded.
- Event delivery, from phase start to the first VIEW_POLL that took the
  event, was 45 ms median, 266 ms p90 and 1.15 s max (80 deliveries,
  9.6 s in total). Reposts ran about 67 ms late on average (each window
  60.6-69.4 ms against a 67 ms period), so native polls ran at about half
  their planned rate.

What this means:

- Recall time is 14 %, 14 %, 14 % and 5 % of the T1-T4 case wall time.
  The exporter-attributable wall time of it is at most 16.9, about 12.1,
  about 13.0 and 1.3 s (the bound column), that is at most about 5 % of
  T1-T3's and 1.3 % of T4's case wall time.
- Per ACK, the transport time grows under case load: 0.23-0.26 s at
  bootstrap and in T4, 0.50-0.56 s in T1 and T2, 0.93 s in T3. These are
  per-ACK figures; T3's includes at least 4 s of expired order holds
  over its 30 ACKs.
- **The bigger share is outside recalls.** The rest of each case (about
  290 s of T1's 338 s) is the guest's own syscalls. Each one is a SEND
  and FETCH exchange through the same mutex. During T1 a granted SEND
  or FETCH held the mutex for 29 ms on average, about 72 % of it in the
  untimed rest. Guest packets were refused 3.8 times per granted
  exchange (about 100 refusals per second in every window), each refusal
  followed by a 10-12 ms guest sleep. That is roughly 70 ms per exchange
  as the guest sees it. Without
  per-syscall guest timing (not recorded in d45), the share of case time
  this explains cannot be measured. A case that needs N exchanges in
  sequence pays roughly N x 70 ms. The case admission times
  (7.3-18.5 s, with single gaps of 1.6-12.1 s) fit that, but do not prove
  it.
- Mutex saturation alone does not set latency. The mutex was about 95 % busy
  at bootstrap and in idle windows too, where the ACK transport was only
  0.23 s. What grows under case load is the number of guest threads
  competing for the lock. The saturation itself is the steady polling
  load (next section).

## 4. Ranked causes

| Rank | Cause | Evidence | Strength |
|---|---|---|---|
| 1 | **Untimed endpoint verification inside every hold**: `_verify` per exchange; `_verify` plus `begin_io_cb` again before every native chunk, each with `fstat`/`fstatfs` on 3 FUSE fds and a VERIFY round trip to the runtime | 71.7 % of all hold time is outside f45's timed parts; that rest is 12.0-13.7 ms per native op in every window, busy or idle; the code path runs under the mutex every time | **Medium**: the residual is measured and stable, the attribution comes from reading the code. One timer around `_verify` and `_native_begin` would settle it |
| 2 | **Polling keeps the mutex saturated**: the wait worker reposts each VIEW_WAIT as a native VIEW_POLL every 67 ms, and FETCH polls for unready replies; each repost is a full `_forward` (protected snapshot with 2 fsyncs, FUSE write, 2 FUSE reads, verification), and between reposts each worker pass retries the response `pread` with a full `_native_begin` | Busy 94.6-97.5 % in every window, also with no case running; worker holds are 27.6 % of hold time and the worker held the mutex at 58 % of refusals; protected snapshots equal native writes 1:1 (19,772 through diag); repost lateness about 67 ms | **Strong** (counters and histograms) |
| 3 | **Trylock refusal and guest sleep** instead of a queue: about 100 refusals/s, 3.8 per granted exchange in T1, 10-12 ms sleep each | Refusal counters; `mutex_refused_hold_age` mean 26-39 ms | **Strong** that it happens; its share of case time is **inferred**, since there is no per-syscall guest timing |
| 4 | **Guest-order hold expiries** (candidate 6): 5 holds ran the full 1000 ms (1 in T1, 4 in T3); 251 holds, 50.2 s in total, mostly ended by the missing cell arriving | `order_hold_end_expired` 5; T3's ACK transport is the highest (0.93 s per ACK). Refusals let a later cell overtake an earlier one that is sleeping, so rank 3 probably feeds this; that link is not measured | **Strong** for occurrence; **at least 5 s** direct cost, the rest **weak** |
| 5 | Native FUSE write and read themselves (the daemon's synchronous transport) | 6.7 % + 13.0 % of hold time; means 4.5 ms per write and 3.2 ms per read | **Strong** (measured), moderate size |
| 6 | Snapshot protect and its fsyncs | Protect 6.4 % (fsyncs 2.4 %), encode 2.3 % of hold time | **Strong** that it is **minor**; not the lead the e45 trace expected |
| outside the exporter | Daemon SSH phase probe per ACK | 60 % (T1), 62 % (T2), 61 % (T3), 75.2 % (T4) of recall time, 0.6-1.0 s per probe | **Strong** (c45) |

## 5. What an exporter fix would look like (scope only, not implemented)

**Decision (observer, 2026-12-17, under Paul's standing "assume the
default" rule):** no exporter redesign now, because the 9p guest path is
transitional. The ranked findings above stand as a known limit, and the
"authenticate on every I/O" rule stays. Only cheaper VIEW_WAIT re-sends
(item 3 below) are filed, as low-priority task **t45**; the daemon's SSH
probe cost, the larger share of recall time, is task **r45**. Items 1, 2,
4 and 5 are recorded scope, not filed.

Measure first, then fix:

1. **Measurement (small, no behaviour change):** add f45 histograms for
   `_verify`, `_native_begin` and `begin_io_cb`, with the VERIFY round
   trip and the `fstat`/`fstatfs` calls timed separately. Then rank 1 is
   measured instead of inferred. It needs a new exporter build and
   candidate.
2. **Drop the duplicate check per native I/O (rank 1), keeping the
   rule:** the rule "authenticate the actual supervised exporter/FUSE
   tuple on every I/O" is in `tools/integration/lib9p/README.md:96`
   (also line 53, "on every native read/write", and
   `docs/lab/Controlled-runtime-integration.md:161`). The default fix
   keeps it: drop only the `_verify(h)` call in `_native_begin`. That
   call repeats the 3 `fstat` calls and a full `verify_cb` /
   `_verify_locked` right before `begin_io_cb` runs `_verify_locked`
   itself on the same `_matches` fds. Dropping it keeps one authenticated
   check per native I/O and removes 9 of the 15 hidden calls and 1 of the
   2 round trips per op (the exchange-level `_verify` stays). Verifying
   only once per exchange or per worker pass would break the rule and
   needs a spec change and review first. Giving the private endpoint
   nodes an attribute validity time (fewer FUSE round trips per check)
   is a separate option with its own review.
3. **Cut the polling cost (rank 2):** do not take a fresh protected
   snapshot for a VIEW_WAIT repost whose only change is the poll index,
   or protect it more cheaply; lengthen or adapt the 67 ms repost
   period; do not run idle worker passes under the endpoint mutex.
   **t45 outcome (2026-12-17): nothing implemented.** No variant of this
   item is both small and provably semantics-preserving (reasons below).
4. **Queue instead of refusing (ranks 3 and 4):** a bounded wait for the
   mutex, or a FIFO ticket per session, in place of `trylock` plus a guest
   sleep. Guest cells would then arrive in order, which should remove most
   guest-order holds. This changes the SEND/CAPACITY backpressure
   contract with the guest (`i04`), so it is a larger, reviewed change.
5. **Larger and later:** drop the endpoint mutex during native FUSE I/O.
   The sole-writer and protect-before-write ordering make this the most
   invasive option. Not recommended before 1-3.

Ranks 1-3 would cut the mutex's busy time and the queueing time of every
guest exchange. This would affect T1-T4's non-recall syscall time more
than recall time. Recall time is mostly the daemon's SSH probe, which no
exporter change touches.

### t45: why cheaper VIEW_WAIT re-sends were not implemented

Task t45 (2026-12-17) read the wait worker (`_wait_worker_cb`), the
repost path (`_wait_step`, `_forward`, `_forward_protect`,
`_forward_write`, `_forward_issued`, `_response`), the snapshot
(`_snapshot`, `_protect_snapshot`) and its restore (`_restore_bytes`).
Condition: the same replies, ordering, crash and restart recovery and
fail-closed behaviour, with every native I/O still authenticated. Each
option fails that condition or is not small:

- **Skip the repost's snapshot.** A repost is not "the same cell with a
  new poll index". It takes a new native number (`h->high + 1`) and new
  bytes: `poll_index` goes up and `reclaim` becomes the internal ACK of
  the previous poll, which releases that poll in the runtime once it is
  admitted. `_forward_protect` persists this exact candidate as
  `pending`, with the poll trail, before the `pwrite`. That is what lets
  recovery replay the identical bytes under the same number after a
  crash between write and receipt (README "Durable transport ledger":
  recovery "retries that protected candidate unchanged rather than
  guessing"). Without it the last durable state is the previous poll,
  still pending. After a restart the exporter would replay a poll the
  runtime may already have released, and it would decide again whether
  to repost. That decision depends on the clock (`deadline`,
  `next_poll`), so it can now end the wait EMPTY while the runtime holds
  an admitted repost under a number the exporter no longer knows. The
  next cell then takes that number with different bytes and is refused,
  so it is pinned or failed back. That changes both recovery and the
  replies. The snapshot also makes durable in-memory state that waits
  for the next snapshot. The previous poll's issue commit
  (`_forward_issued`: `h->high`, `pending = -1`, `issued`,
  `poll_count`, `polls->acknowledged`) is in memory only until then,
  and for a waiting entry with no other forward in between, that next
  snapshot is the repost's.
- **Protect the repost more cheaply** (no fsync, a delta record, a
  separate poll journal). Without fsync the protection is not durable,
  which is the failure above. A delta or journal changes the ledger
  format, its restore checks and the host-ledger reconciliation. That
  is a reviewed format change, not a small one. The gain is also small:
  encode plus protect is 8.7 % of hold time (rank 6), of which reposts
  are 10,971 of 18,433 snapshots in p9 -> diag.
- **Longer or adaptive repost period.** VIEW_WAIT has a fixed 1000 ms
  deadline and at most 16 ordered VIEW_POLLs (lib9p README, polling
  thread). The period sets when an event can be seen. A longer or
  adaptive period sees an event later, and if the event comes in the
  last part of the window, after the deadline. The reply is then EMPTY
  where it is EVENT today. Replies change, so this needs a spec change.
- **Fewer response retries between reposts.** Every retried header
  `pread` must keep its `_native_begin` (the per-I/O authentication
  rule; dropping its `_verify` also moves a check failure from latching
  `h->revoked` to fencing the supervisor, so t45 does not touch it).
  Rate-limiting the retries only delays when a reply is read. An EMPTY
  read after the deadline ends the wait EMPTY, where an earlier read
  would have reposted and could still have seen an EVENT, so replies
  can change at the edge. The gain is also small: of about 2.7 native
  reads per forward, 2 are the baseline header and body of each
  successful `_response`. At most about 0.75 are retries or extra
  chunks, and they are shared with guest FETCH retries of unready
  replies, so the worker's own retries are only part of that.
- **Idle worker passes off the mutex.** These are not re-sends, do no
  native I/O and are not timed. They are outside t45's scope. Between
  reposts, a pass on a waiting entry whose response was already read
  (`responded`, before `next_poll` and the deadline) also does no native
  I/O. It still re-parses `response_guest` under the mutex and counts as
  a timed hold (`stepped`). Skipping it would return the same EAGAIN and
  save only a JSON parse, so the conclusion stands.

Taking any of these needs a spec change and review (item 3 stays
recorded scope). Since the 9p path is transitional, t45 leaves the
exporter unchanged.

## Gaps

- No direct timing of `_verify` or `begin_io_cb`, so rank 1's cause is
  inferred from the residual.
- No per-syscall guest timing, so the share of case time spent in the
  exporter cannot be measured. Only its order of magnitude is bounded.
- Whether FreeBSD fusefs caches `fstat`/`fstatfs` for these nodes was not
  checked on f3.
- The number of sessions with features 32767 (extra `controller_cb`
  round trips) was not established. It only changes the per-call
  estimate (0.3-0.7 ms), not the residual.
- Case windows are approximated by the intervals between `xread` copies,
  which also include the OBSERVE and bookkeeping time around each case
  (43-107 s more than the case wall time).
