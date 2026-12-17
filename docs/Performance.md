# HomelabFS concurrency and performance

[Architecture overview](Architecture.md)

Design for parallel independent workloads from the start, with bounded resources and configurable connection counts. Add concurrency when measured bottlenecks justify it; do not weaken ordering, durability, or fencing to improve throughput. No distributed HomelabFS performance measurements have been made yet; transport-only PoC measurements are listed below.

## Write cost must not grow with stored data (Paul, 2026-12-17)

Paul: "writes should not be slower the more data is stored".

The work for a write of a given size, including its commit, must not grow with
journal history, the size of the file, the number of files or the total data on
the volume. Lookup costs that grow logarithmically (trees, indexes) are
acceptable, as is bounded background work such as checkpoints, if it does not
hold up writes. ZFS itself may slow down on a nearly full pool; that is outside
this rule.

**Not met today.** Task `455` measured, directly on the service, 9.7 ms per 4 KiB
write in a 64 KiB file and 76 ms in a 4 MiB file, and an average of 7.6 ms over
10 writes against 35.9 ms over 160. Task `i55` measured all four dimensions
(below; all four grow) and keeps regression tests; `f55` fixes history, `g55`
fixed the file-size part (storage step S3, below; the time still grows with
the history of writing the file), and files and total data need new tasks. Durability
and recovery checks may not be weakened for this. The NFS guest gate waits for it.

### Measured per dimension (task i55, 2026-12-17)

Cloud container, `os` backend, local validation service, directly on
`fsservice` (no NFS). One unit is a 4 KiB overwrite plus a `FileDurability`
sync (the unit of task 455), averaged over 5 units. Counters per unit:
SHA-256 input (of it, stored file payload), encoded bytes (journal records and
catalog images), journal records and bytes read back (by the `Recover` scan
and by `segment.Reader`, so each frame counts twice), catalog items visited by
whole-catalog passes, physical bytes read and written and fsyncs over all
roots. Time is indicative only; the bounds are on the counters. Files (c)
are empty, created one command each, so their history grows too; stored data
(d) sits in other files of up to 4 MiB beside a 64 KiB target.

| Dimension | Point | Hashed (payload) | Encoded | Reread records / bytes | Visited | Read | Written | fsyncs | Time |
|---|---|---|---|---|---|---|---|---|---|
| (a) history | 10 commits | 1.0 MiB (192 KiB) | 450 KiB | 74 / 274 KiB | 17 | 466 KiB | 14 KiB | 38 | 9 ms |
| | 160 commits | 5.4 MiB (192 KiB) | 2.7 MiB | 674 / 1.7 MiB | 17 | 1.9 MiB | 34 KiB | 38 | 59 ms |
| | 1000 commits | 30.2 MiB (192 KiB) | 15.4 MiB | 4034 / 9.8 MiB | 17 | 10.0 MiB | 147 KiB | 38 | 260 ms |
| (b) file size | 64 KiB | 740 KiB (192 KiB) | 295 KiB | 34 / 175 KiB | 17 | 367 KiB | 13 KiB | 38 | 5 ms |
| | 1 MiB | 9.2 MiB (3 MiB) | 3.1 MiB | 34 / 2.0 MiB | 17 | 5.0 MiB | 13 KiB | 38 | 20 ms |
| | 4 MiB | 36.2 MiB (12 MiB) | 12.1 MiB | 46 / 8.1 MiB | 17 | 20.1 MiB | 13 KiB | 38 | 50 ms |
| (c) files | 1 | 753 KiB (192 KiB) | 304 KiB | 40 / 178 KiB | 28 | 370 KiB | 15 KiB | 56 | 6 ms |
| | 100 | 1.9 MiB (192 KiB) | 1.2 MiB | 634 / 498 KiB | 1117 | 690 KiB | 194 KiB | 1838 | 87 ms |
| | 1000 | 12.7 MiB (192 KiB) | 9.3 MiB | 6034 / 3.3 MiB | 11017 | 3.5 MiB | 1.8 MiB | 18038 | 932 ms |
| (d) stored data | 64 KiB | 1.3 MiB (384 KiB) | 500 KiB | 44 / 308 KiB | 28 | 692 KiB | 15 KiB | 56 | 10 ms |
| | 4 MiB | 36.8 MiB (12.2 MiB) | 12.3 MiB | 56 / 8.2 MiB | 28 | 20.4 MiB | 15 KiB | 56 | 62 ms |
| | 32 MiB | 289 MiB (96 MiB) | 96.5 MiB | 218 / 64.3 MiB | 105 | 160 MiB | 32 KiB | 182 | 369 ms |

Every dimension grows. Causes, from the counters and the code:

- **History (f55).** After each commit the service opens a fresh reader
  from sequence 1 (`Service.reader`). Opening it runs `segment.Recover` over
  the whole stream, then `apply.Advance` reads the whole stream again through
  `segment.Reader`: two full passes. Each pass hashes every frame (segment
  digest) and re-encodes and hashes it (`record.ReferenceTo`); `Advance`
  adds the history digest, and `effectIdentity` re-encodes and hashes every
  earlier effect. One unit rereads about four records per earlier commit
  (two frames per commit, each read by both passes).
- **File size (g55).** Write data travels in journal records, so a large
  file is also a large history (above). In addition `storage.Export`, which
  runs three times per unit (planning the write, planning the sync, and in
  `Advance` after the commit), hashes the full payload of every regular file:
  3 x 4 MiB for a 4 MiB file.
- **Number of files (new task).** Every `Export` fsyncs each object's two
  files and four directories (6 fsyncs per regular file, 5 per directory,
  per export) and copies the
  whole catalog; `newPlan` (plan.go:31, :34) and `admitPlan` visit every
  object and entry; each commit encodes and writes a whole catalog image to
  the progress root. These images are never removed and count against
  `apply.Config.MaxProgressBytes` (256 MiB, cumulative per service), so a
  volume with a few hundred files stops with NO_SPACE: creating files one
  by one failed at the 378th file. The measurement raises that budget.
- **Total stored data (new task).** `Export` hashes the payload of every
  file on the volume three times per unit, and the data's journal records
  are reread as history.

Regression tests (`internal/fsservice/write_scaling_test.go`, counters in
`internal/workstats`): `TestWriteWorkBoundedByHistory` (10 vs 100 commits),
`...ByFileSize` (64 KiB vs 4 MiB), `...ByFiles` (1 vs 50 files) and
`...ByStoredData` (64 KiB vs 16 MiB) allow every counter at most twice the
small point plus a small constant. Three are marked known failures (they
skip, naming f55 or "new task needed"); `...ByFileSize` runs without skip
since g55 (below). A marked test that comes
within its bound fails until its mark is removed, so the bound turns on.
`TestWriteWorkCountersAllCounted`, `TestPlanPassesCountVisited` and
`segment.TestReadBackCountsRecoverAndReader` pin every hook, so a lost hook
cannot make a dimension look bounded.
`HFS_I55_MEASURE=1 go test ./internal/fsservice -run TestWriteScalingMeasure -v`
prints this table.

### File size after storage step S3 (task g55, 2026-12-17)

Store 3.0 keeps one SHA-256 per 4 KiB block in `data/index.db` (bbolt, 64 per
2 KiB record). A write hashes only the blocks it writes and one record per
256 KiB group it touches; `Export` takes the payload digest from the cached
group digests and reads no payload; every read verifies its blocks
([design](design/Storage-core.md) step S3, [layout](spec/Backing-store.md)).
Same cloud container, same unit, 20 units averaged, run alternately against
`main` (before) and the S3 branch (after), the i55 setup (file written in
1 MiB commands, so the history grows with the file):

| File | | Hashed (payload) | Encoded | Reread bytes | Read | Index records | Time |
|---|---|---|---|---|---|---|---|
| 64 KiB | before | 967 KiB (192 KiB) | 411 KiB | 249 KiB | 441 KiB | - | 9.5-11.3 ms |
| | after | 781 KiB (**4 KiB**) | 411 KiB | 249 KiB | 249 KiB | 2 | 10.0-11.1 ms |
| 1 MiB | before | 9.4 MiB (3 MiB) | 3.2 MiB | 2.1 MiB | 5.1 MiB | - | 26.6-28.1 ms |
| | after | 6.4 MiB (**4 KiB**) | 3.2 MiB | 2.1 MiB | 2.1 MiB | 2 | 22.8-24.8 ms |
| 4 MiB | before | 36.4 MiB (12 MiB) | 12.2 MiB | 8.1 MiB | 20.1 MiB | - | 63.3-65.9 ms |
| | after | 24.4 MiB (**4 KiB**) | 12.2 MiB | 8.1 MiB | 8.1 MiB | 2 | 51.4-58.2 ms |

The file-size part is gone: payload hashed per unit is 4 KiB at every size
(it was three full files), payload read is zero (it was three full files),
and the index work is one record read and one written. **What still grows is
history**: writing a 4 MiB file put 4 MiB into the journal, and each unit
rereads, re-encodes and rehashes the whole journal (dimension (a), task
`f55`). So the user-visible time of task 455 (9.7 ms at 64 KiB against 76 ms
at 4 MiB) is now about 10 ms against 51-58 ms here, and needs `f55` to become
flat.

`TestWriteWorkBoundedByFileSize` therefore runs **without skip** from S3 on,
with two changes to separate the dimensions: every point journals the same
4 MiB of payload history (a smaller target is overwritten until it has), and
the bound covers payload bytes hashed and index records as their own
counters. Before the change it failed (red first): payload-hashed 192 KiB ->
12 MiB, read 8.5 MiB -> 20.1 MiB per unit. After: payload-hashed 4 KiB at
both points; hashed 24.5 MiB at 64 KiB against 24.2 MiB at 4 MiB (the history
of both). The other three dimensions stay marked known failures (history:
`f55`; files and stored data: the S4 work). Stored data (d) lost its payload
part too (full table rerun after S3): at 32 MiB in other files, payload
hashed per unit 96 MiB before, 4 KiB after; hashed 289 -> 193 MiB, read 160 ->
64 MiB, the rest being the history that wrote the data. History (a) and
files (c) are unchanged apart from the payload hashing (192 KiB -> 4 KiB).

## Work scheduling and connections

Goroutines and network connections solve different problems. Goroutines overlap independent work and waits; adding them does not create network bandwidth, disk throughput, or independent TCP streams. Multiple logical volume streams can share one framed connection, but a congested stream can delay traffic behind it.

Recommended initial organization per active peer pair:

| Traffic | Initial handling |
|---|---|
| Authority/session control and replication acknowledgements | Small persistent control connection with bounded priority queues |
| Current synchronous and asynchronous replication | Persistent live-data connection, multiplexed fairly across volumes |
| Historical catch-up and snapshots | Separate bounded bulk connection opened when needed |

This is a starting design to benchmark, not a fixed optimal count. Extra connections use the same WireGuard tunnel; separate tunnels are not required. Give every connection the same membership/session validation, deadlines, revocation behavior, and recovery generation checks. An ACK may arrive on another connection only after the corresponding data has actually been accepted under the protocol.

Allow a capped pool of additional live-data connections when independent volumes queue behind one busy connection. Prefer assigning volumes to stable connections over striping every operation across all sockets. Move a volume only with a defined handoff/barrier or sequence-aware reconnect. Even with ordered TCP, multiple sockets and retries require explicit stream sequence checks. Parallel arrival never permits acknowledging past a missing required prefix.

## Shared Go core

Use bounded per-volume queues and ordered state machines, with shared workers for independent encoding, transfer, persistence, and replay tasks. Multiple independent dependency closures may run concurrently. The current [normal contract](spec/Replication-protocol.md#serial-grants-and-conflict-resolution) permits **one outstanding mutating grant per closure**, including its transactions. Queuing origins fairly does not permit speculative or pipelined grants within that closure. Do not require one global lock for all workload data.

Assign one framing writer per socket, or otherwise serialize complete messages, so concurrent goroutines cannot interleave message headers and bodies. Go permits concurrent calls on a net.Conn, but does not provide application message framing. Readers dispatch by volume/session/operation identity. Source: [Go net.Conn contract](https://pkg.go.dev/net#Conn).

Reserve credits in bytes and operations before admitting work. Bound global, per-peer, and per-volume queued and in-flight data, worker counts, and open connections. Retained partner data remains owned until safely persisted/transferred; buffer reuse must not invalidate a memory ACK. Slow disk or network applies backpressure rather than unbounded goroutine creation. Cancellation after operation acceptance does not imply rollback.

Increasing workers should respond to sustained queuing and available CPU/I/O/memory headroom. Shrink after an idle period, with hysteresis to avoid oscillation. Start with configurable limits and observability; automatic tuning is optional and must be justified by tests. Scaling down drains work; it must not abandon accepted operations or a required connection handshake.

## Disk and fairness

Run origin-local journal persistence and designated memory-recipient transmission in parallel as required by the write contract. Overlap independent closures while retaining the one-grant rule within each closure. Group commit may combine independent closures' journal appends, but each client waits for its covering durable boundary, protected result and publication conditions. Bound batching delay and preserve fsync barriers. Do not set ZFS sync=disabled or acknowledge unsynced journal data as a performance shortcut.

Prioritize live write latency and control traffic while guaranteeing background catch-up forward progress. Reserve a configurable bandwidth/I/O share for lagging replicas; starving them increases failover time and journal retention. Chunk snapshot transfers so one large transfer cannot monopolize resources. If continuing writes consume all catch-up capacity, throttle admission rather than promise eventual convergence without spare capacity.

Separate datasets do not isolate physical I/O on the same pool. Measure ZFS sync latency, pool saturation, guest NFS overhead, CPU use, allocations/GC, and lock contention before blaming the network. Use Go profiling/tracing and runtime metrics; keep profiling endpoints restricted (local, explicitly enabled debug builds only; metric exposition goes through the admin socket, see [Observability](spec/Observability.md#exposition-and-listener-gap-10-decision)). Sources: [Go diagnostics](https://go.dev/doc/diagnostics), [Go GC guide](https://go.dev/doc/gc-guide).

## Measurement and tests

Measure p50/p95/p99 latency, throughput, queue wait, local sync time, partner receipt time, commit/apply wait, in-flight bytes, memory/GC, connection utilization, and async lag. Break down the entire pod → NFS → journal/replication path. The metric names, labels, cardinality bounds, frontier gauges and alert rules are in [Observability](spec/Observability.md); latency histograms wait for measured bucket boundaries. A rough write lower bound is max(local durable append, synchronous delivery/receipt) plus dispatch and any required commit/visibility work; it is not a latency promise.

Benchmark one and many volumes; small sync writes, metadata operations, sequential transfers, and database workloads; healthy and slow peers; and live traffic during snapshot catch-up. Compare baseline versus extra connections while holding durability, cache settings, workloads, and resource budgets constant. A throughput gain that makes tail latency or catch-up unacceptable is not automatically an improvement.

Additional integration scenarios: change pool size under load; kill one data connection while its control connection survives; deliver ACKs before local processing sees the matching data; reconnect with duplicate frames; pause one volume while others progress; overload the receiver; and scale down with accepted work in flight. Require bounded resources, preserved ordering, fair progress, and no loss of acknowledged operations outside the established durability gap.

## Implemented admission component

Task `6r3` supplies [bounded admission and ownership](spec/Admission.md) in
`internal/admission`. Reservations charge bytes, operations, owner RAM, durable
origin-source space, dependency RAM, workers and connections globally and by
origin/volume. Isolated live, catch-up, recovery, control, dirty-drain and memory
pools have checked summed aggregate caps. A full live pool cannot consume
reserved control/drain/recovery/catch-up capacity. These are capacity and
dispatch guarantees; actual disk/network bandwidth shares require the consuming
I/O scheduler and remain an integration obligation.

Callers reserve the complete lifetime package before copying payloads, issuing
grants or allowing writable PTEs. The owner must include baseline, candidate,
every pinned logical version, source/claim/result dependencies, temporary copies
and separate recovery capacity. An arena retains its reservation through all
those lifetimes. Cancellation, fencing, reconnect and receipt timeouts do not
release an accepted obligation. Finishing a published grant returns its worker
and serial slot while retaining its owned bytes and source-space credits;
accepted release or protected transfer requires external protocol authority.
Raw receipt or RAM acceptance is never durable garbage-collection permission.

The component creates no waiting goroutines. Round-robin dispatch scans past
stalled closures and parked final operations, with separate reserved drain
workers so the final waiter cannot consume the resources required by its drains.
Its bounded component simulation uses owned payloads and synced replacement
files under overload and cancellation. It does not implement or verify normal
replication, physical cache revocation, distributed acknowledgements, source GC
or any live lab profile. The daemon's normal publication remains closed.

## Initial transport measurements

The [f3 / Rocky fio comparison](PoC-fuse-and-benchmarks.md) measures direct host ZFS, host Go FUSE, 9p, and 9p plus Go FUSE using identical buffered jobs. These results establish a preliminary transport baseline; they contain no replication or journal overhead and are not production targets.

## Canary acceptance profiles

The [numeric calibration profiles](spec/Acceptance-profiles.md) define bounded
synthetic latency, throughput, lag and recovery criteria with resource and
evidence requirements. Paul approved these calibration criteria on 2026-10-28;
no profile is calibrated, admitted or measured by that document.

Before canary acceptance, establish Paul-approved numeric profiles following
[deployment readiness](Deployment-readiness.md#release-acceptance-and-independent-recovery):
healthy/degraded p95/p99 latency, throughput, lag, catch-up progress, recovery
stages, and host RAM/CPU/I/O ceilings at a recorded workload size and backlog.
Calibration requires separately approved bounded runs. Record RPO by failure
mode, including the accepted volatile-partner loss window without inventing a
finite bound. Missing targets or measurements block acceptance; a test timeout
does not establish a production SLO. Use the same canary profile in runner assertions and test alert thresholds ([alert rules](spec/Observability.md#alert-rules)). Production RPO/RTO and full-workload sizing belong to the future project.
