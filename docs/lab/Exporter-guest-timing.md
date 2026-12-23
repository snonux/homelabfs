# Exporter and guest recall timing records (task f45)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


Status: implemented, 2026-12-17, cloud container (`uname -n`: `vm`). No lab
access. Not yet in a candidate: it needs a new exporter (bhyve) build and a
new guest kernel. Preparation for d45, which attributes e45's candidates 5-7
([Recall-phase-trace.md](Recall-phase-trace.md)).

## What it adds

Additive, bounded timing records in the two places c45 (daemon code) cannot
reach:

- the **host 9p exporter** (`tools/integration/lib9p/src/hfs9p.c`, inside
  bhyve on f3): endpoint mutex refusals and holds, guest-order holds
  (`HFS9P_ORDER_HOLD_MS`), VIEW_WAIT to native VIEW_POLL conversions, the
  exporter snapshot protection with its write and fsync split, and each
  native FUSE `pwrite`/`pread`;
- the **guest kernel** (Linux patches 0004 and 0005): per recall phase, when
  the EVENT arrived, when the event executor started it, how long
  `hfs_view_stop` waited for in-flight view users, when the VIEW_ACK was
  sent and answered, and the outcome.

No behaviour change: same locking, same order hold, same retries, same
replies. Recording never blocks, allocates, sleeps or fails an exchange or
a recall. Every structure has a fixed size: counters, log2 histograms and
overwriting rings.

| Candidate (e45) | Records that prove or exclude it |
|---|---|
| 5, exporter mutex contention | `mutex_refused_*`, `mutex_refused_holder_*`, `mutex_refused_hold_age`, `mutex_hold_*`, `long_hold` events, `snapshot_protect`, `ledger_fsync_*`, `native_write` |
| 6, guest-order hold (1000 ms) | `order_hold_started`, `order_hold_end_*`, `order_hold` histogram and events (with guest cell and wall time) |
| 7, STOPPED quiesce wait | guest `stop_wait` histogram and each RECALL record's `stop_wait_us` |
| 4, delivery (bonus) | exporter `wait_event` events (native cell of the poll that returned EVENT, polls used), guest `arrival_real_us` and `queue_us` |

## Read-out

Both are plain text, token-free: counters, durations, cell numbers,
sequence numbers and session UUIDs (the same UUIDs the guest's existing
`pr_warn` lines print). No claim bytes, keys, receipts or release tokens.

### Exporter: `forwarder/timing` file

- Path: `$R/runtime/owner/forwarder/timing` on f3, beside the forwarding
  ledger (`forwarding`, `issued`). The Phase 11 evidence tar of
  `runtime/owner` already collects it; nothing in the sheet needs to change
  for that. During a run: `doas -n cat .../forwarder/timing`.
- Created once at exporter start (0600, `O_EXCL|O_NOFOLLOW`). A failed
  create or write is ignored: the exporter runs exactly as without it.
- Rewritten in place by the supervisor's existing 1 s heartbeat thread,
  only when a record changed, outside every lock (`lseek` to 0 and one
  `write`, no fsync, no rename). Always exactly 32768 bytes: text, padded with spaces,
  last byte `\n`.
- Read it with one `read` of at least 32768 bytes: `cat` (FreeBSD's uses
  a larger buffer) or `dd bs=32k count=1`. On f3 one `write` holds the
  vnode lock and one read of the whole file is atomic against it, so such a
  copy is never torn.
- Torn read check: the first line's `generation=G` and the last text line's
  `end generation=G` must match; otherwise read again. A mismatch proves a
  torn copy, but a match does not prove an intact one: a reader that copies
  in small chunks can be overtaken twice and see an old head, a new middle
  and an old tail with equal generations. Hence the single read above.
  Within one intact copy the counters are not a snapshot either: they are
  read one by one after the header's generation, so they can be slightly
  newer than G.
- Phase 11's tar copies the file while the exporter may still rewrite it.
  The size never changes, so the tar cannot cut it, but its copy can be torn
  (a mismatch flags the common case). Prefer a `cat` taken during the run
  or after the exporter has stopped; treat a tar copy whose generations
  differ as unusable.
- It survives the exporter's exit (the last write stays). It is per
  exporter process, from its start.

Lines, in this order:

```
hfs9p_timing_v1 generation=G realtime_us=R monotonic_us=M bytes=32768
counter mutex_refused_send N        SEND packets refused CAPACITY on trylock
counter mutex_refused_fetch N       FETCH packets refused AGAIN on trylock
counter mutex_worker_skipped N      wait-worker passes that found the mutex held
counter mutex_refused_holder_none N    refusals while an untimed holder had it
counter mutex_refused_holder_send N    ... while a guest SEND had it
counter mutex_refused_holder_fetch N   ... while a guest FETCH had it
counter mutex_refused_holder_worker N  ... while the wait worker had it
counter order_hold_started N        guest-order holds begun
counter order_hold_end_gap N        ended: the missing lower cell arrived
counter order_hold_end_expired N    ended: HFS9P_ORDER_HOLD_MS ran out
counter order_hold_end_late N       ended: the session's order passed the cell
counter wait_reposts N              VIEW_WAIT -> native VIEW_POLL reposts
counter wait_final_event N          VIEW_WAITs answered EVENT
counter wait_final_empty N          VIEW_WAITs ended EMPTY at the 1000 ms deadline
counter snapshot_bytes_last N       size of the last protected exporter snapshot
counter snapshot_bytes_max N
dist wait_polls_at_final c0,...,c16  VIEW_WAITs that ended after n native polls
hist mutex_hold_send ...            mutex held by one guest SEND exchange
hist mutex_hold_fetch ...           ... by one guest FETCH exchange
hist mutex_hold_worker ...          ... by one wait-worker pass that stepped a wait
hist mutex_refused_hold_age ...     at a refusal: how long the timed holder had held it
hist order_hold ...                 guest-order hold durations
hist wait_duration ...              VIEW_WAIT parsed -> EVENT or EMPTY
hist wait_repost_late ...           repost time minus its due time (next_poll)
hist snapshot_encode ...            _snapshot (serialize the exporter state)
hist snapshot_protect ...           protect_cb: the whole durable ledger write
hist ledger_load ...                its read-back of the previous ledger
hist ledger_write ...               its write of the new .next file
hist ledger_fsync_file ...          its fsync of that file
hist ledger_fsync_dir ...           its rename plus directory fsync
hist native_write ...               one native FUSE pwrite (synchronous daemon write)
hist native_read ...                one native FUSE pread
event long_hold n=K at_us=T duration_us=D holder=send|fetch|worker
event order_hold n=K at_us=T duration_us=D session=S guest_cell=C end=gap|expired|late
event wait_event n=K at_us=T duration_us=D session=S guest_cell=C native_cell=X polls=P
end generation=G
```

A `hist` line is `hist NAME count=N sum_us=S min_us=A max_us=B
log2_us=b0,...,b23`. Bucket 0 counts 0 us; bucket i (1-22) counts values
in [2^(i-1), 2^i) us; bucket 23 counts everything from 2^22 us (about
4.2 s). Ledger split values are at least 1 us for every reached step. Rings: `long_hold` (holds of 20 ms or more) and `order_hold` keep
the newest 32, `wait_event` the newest 64, printed oldest first; `n` is the
record's number since start, so a gap in `n` means overwritten records.
`session` is the exporter's session index (0-15), not a UUID.

Clocks: durations are `CLOCK_MONOTONIC`; every event `at_us` is
`CLOCK_REALTIME` microseconds taken when the record was made (hold end,
wait end). The exporter runs on f3 like the daemon, so an event's `at_us`
compares directly with a daemon recall's `started_utc` plus its `at_us`.
`wait_event`'s `native_cell` is the native cell number of the VIEW_POLL that
returned EVENT, the cell the daemon's transport saw.

Holder attribution edges (known, bounded, not corrected):

- A refusal between another exchange's successful trylock and its
  `_timing_hold_begin` (a few instructions) counts as `holder_none`, and
  its age is not recorded.
- Every wait-worker pass sets the holder to `worker`, including idle passes
  that step no wait. A refusal during an idle pass counts as
  `holder_worker` (with its age), although idle passes are not in
  `mutex_hold_worker` and never enter `long_hold`.
- `wait_repost_late` uses the due time `next_poll`, kept in milliseconds,
  times 1000, so each value can read up to 1 ms high.
- A VIEW_WAIT restored from a snapshot after an exporter restart has no
  start time: it adds no `wait_duration` sample and its `wait_event`
  record shows `duration_us=0`.

### Guest: `/sys/kernel/homelabfs/recall_timing_v1`

- A read-only kernfs file (0400 root) beside `admission_v1`, created with
  `provision_v1` and `bind_v1` (CONFIG_9P_FS_HOMELABFS_CONTROLLED only,
  which zq3 builds). A failed create is ignored.
- The records are not compiled out: every build with the 0004 patch keeps
  them (a static ring of about 20 KB plus the histograms, written on each
  finished event). Only the file that reads them is controlled-only, so a
  non-controlled build records but cannot show them. Read on Rocky:
  `sudo cat /sys/kernel/homelabfs/recall_timing_v1`.
- Boot-scoped: one ring for all mounts of this boot, **lost at reboot**.
  d45 must read it before Rocky is restored to the stock kernel, ideally
  after each recall test.
- Read side copies the state under a spinlock, then prints. The executors
  take that spinlock once per finished event to copy one record in.

```
hfs_recall_timing_v1 records=N failed=F retries=R realtime_us=T monotonic_us=M
hist queue ...       arrival -> executor start
hist stop_wait ...   hfs_view_stop's wait for in-flight users (RECALL records only)
hist ack_rtt ...     VIEW_ACK handed to hfs_control -> it returned (last attempt)
hist total ...       arrival -> executor done
record n=K session=UUID sequence=Q event=PHASE ack=ACK status=STATUS result=E arrival_real_us=W queue_us=A stop_wait_us=B ack_send_us=C ack_reply_us=D done_us=Z attempts=J
end records=N
```

`hist` lines have no `min_us`; otherwise as the exporter's. The ring keeps
the newest 128 records. One record per host event the executor finishes
(RECALL, INSTALL_DRAIN, INSTALL_FINAL, REOPEN) and one per DRAINED ACK
(`event=INSTALL_DRAIN ack=DRAINED`; its "arrival" is when the DRAINED work
was queued after INSTALLED_DRAIN was accepted). `queue_us`, `ack_send_us`,
`ack_reply_us` and `done_us` are microseconds after arrival; 0 means not
reached. `attempts` counts executor runs (an EAGAIN/EBUSY retry 10 ms later
is one more); the ACK times are the last attempt's. `result` is 0 or the
errno the executor stopped on (then `hfs_mmap_fail` logs as before).
`sequence` is the host event sequence, as in the daemon's ACK rows.
`arrival_real_us` is the guest's wall clock: align it with f3 only after
estimating the guest's clock offset (for example from chrony on Rocky).

## How d45 attributes candidates 5-7

- **5 (mutex):** refusal counts per holder kind and `mutex_refused_hold_age`
  say how often a guest packet met the held mutex and behind whom; with
  10-12 ms guest sleep per refusal, `mutex_refused_send` + `_fetch` bounds
  the added time. `mutex_hold_worker` with `snapshot_protect`,
  `ledger_fsync_*` and `native_write` says what the worker's hold costs.
  `long_hold` events place long holds in wall time against recall phases.
- **6 (order hold):** `order_hold_end_expired` > 0 means the full 1000 ms
  hold fired; each `order_hold` event gives its wall time, length and guest
  cell, to match against the daemon's ACK `at_us`.
- **7 (stop wait):** the RECALL records' `stop_wait_us` against the daemon's
  STOPPED ACK times; the `stop_wait` histogram over the whole boot.

## Decisions taken (standing default, no question asked)

- Read-out: a file beside the forwarding ledger and a guest kernfs file.
  Not an OBSERVE field: that is daemon code in `internal/controlledruntime`,
  which c45 is changing and this task must not touch. Not dmesg: a normal
  phase still leaves nothing in dmesg, and nothing can push the run's
  checked guest log lines out.
- Always on, no switch: the records are passive, bounded and cost a few
  clock reads per exchange. A switch would need configuration plumbing
  through the daemon or the guest mount, which is out of scope.
- The exporter file is written by the existing heartbeat thread, never by
  an exchange; its I/O failures are ignored rather than fencing anything.
- The guest's file is created only in the controlled provider init (0005),
  next to the files that init already creates. The records themselves are
  kept in every build and are only readable in the controlled build.
- Untimed: the terminal path's protection (`_terminal_final`, not on a
  recall path) and the rare mutex holders (session add, snapshot, pause,
  connection setup), which appear as `holder_none`.

## What was built and tested here

- Exporter: `bash tools/integration/lib9p/verify.sh` passes (gcc, ASan and
  UBSan): new `timing_tests` in `backend_test.c` (order holds closed by the
  gap and by expiry, the snapshot and ledger split, native I/O and hold
  histograms, SEND and FETCH refusals with unchanged replies, the fixed-size
  text, ring overwrite, VIEW_WAIT reposts and the EVENT record; review
  round 1 added a late order hold, an EMPTY wait end, a timed SEND holder
  kept 25 ms so a refusal records its holder and age and the hold enters
  `long_hold`), `ledger_test.c` (each protect split value on its own, and
  a failed file fsync that leaves the last two at 0) and `supervisor_test.c` (exclusive
  0600 create, in-place fixed-size rewrite, refused write). Strict clang
  warnings (as FreeBSD's WARNS) report 0 for the three changed sources,
  as before. One gcc ThreadSanitizer run of `backend_test` reports only
  the pre-existing race on the test fixture global `send_reason` in
  `order_concurrent_test`, also present on unchanged main.
- Guest: the pinned upstream v6.1.190 source was taken from kernel.org
  (codeload.github.com is blocked here); all base-file digests in
  `source.json` match it, and the old series reproduced every pinned
  patched-file digest. After the change, patches 0001-0003 regenerate
  byte-identical; 0004 and 0005 and their digests are new. The series
  applies with fuzz 0 to the pristine tree. `fs/9p` and `net/9p` compile
  with CONFIG_9P_FS_HOMELABFS_CONTROLLED=y built in with 0 warnings, and
  `build.py --module-objects` passes both passes (module and controlled)
  with 0 warnings; its receipt lists `fs/9p/hfs_mmap.o`, `fs/9p/hfs_view.o`
  and the controlled `hfs_mmap.o`, `hfs_view.o` and
  `hfs_controlled_artifacts.o`.
  `tests/view/run.py` (both modes), `tests/requests/run.py` and
  `tests/mount_hello/run.py` pass; `tests/view/run.py --pressure` runs the
  real poll worker and event executor and now checks the records
  (`pt_timing`: one record per finished event with its retry, the ring
  overwrite, the kernfs text).

Not done here, for the orchestrator or the lab:

- `native-verify.sh` on FreeBSD (f3) and the bhyve build with the changed
  exporter.
- Booting the guest kernel; reading the kernfs file from a real kernel;
  seeing the exporter file appear under a real run directory.
- The ELRepo-bound guest kernel build (`tools/integration/artifacts`).

This changes a lab candidate: a new exporter and a new guest kernel. Prefer
landing it in the same candidate as c45; otherwise d45 runs without it and
attributes 5-7 by elimination.
