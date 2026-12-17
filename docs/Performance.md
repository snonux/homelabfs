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

**Not met today** (journal history fixed by `f55`, see below). Task `455` measured, directly on the service, 9.7 ms per 4 KiB
write in a 64 KiB file and 76 ms in a 4 MiB file, and an average of 7.6 ms over
10 writes against 35.9 ms over 160. Tasks: `i55` measures all four dimensions and
keeps a regression test, `f55` fixes history, `g55` fixes file size. Durability
and recovery checks may not be weakened for this. The NFS guest gate waits for it.

**History: journal reread fixed (task `f55`, 2026-12-17).** Before, every
protected mutation (`fsservice.journalProtected`) opened a fresh
`segment.Reader`, which ran `segment.Recover` over the whole owner stream.
`apply.Advance` then decoded every frame again and compared it with the history
already in memory. A CPU profile at 1000 commits put 96 % of the time there
(35 % `Recover`, 60 % `Advance`). Now each commit reads back only the frames it
appended (verified journal tail). The complete verification moved to open,
errors, an unexpected tail, takeover and checkpoints, and a paced background
check rereads old bytes (default one pass per 5 minutes). What this weakens is
in [Durability](spec/Durability.md#journal-prefix-verification-task-f55-2026-12-17).

Counted by `TestCommitRereadBoundedByHistory` (simulator source, one Write plus
a FileDurability Sync, largest of the ten commits ending at each point). Times
before are one sample; times after are the mean of those ten commits:

| Earlier commits | Bytes reread before | Bytes reread after | Time before | Time after |
| --- | --- | --- | --- | --- |
| 10 | 26,054 | 1,466-1,752 | 5.0 ms | 1.2-1.4 ms |
| 160 | 347,302 | 1,466 | 64 ms | 1.4 ms |
| 1000 | 2,141,794 | 1,466 | 312 ms | 3.8 ms |

**Still growing with history, not part of f55:** the remaining time at 1000
commits is `apply.applyNew`. It exports and encodes the whole catalog image
twice per applied effect, and writes it to the progress root. The image keeps
one receipt per applied slot forever (`storage` catalog `Receipts`), so its size,
the per-commit encode time and the cumulative progress budget
(`MaxProgressBytes`, 256 MiB) all grow with history. Fixing that changes the
image or progress format and needs its own design. Also growing without a trim:
the verified history kept in memory (every frame's bytes) and the restart time
(complete verification and replay).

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
