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
10 writes against 35.9 ms over 160. Tasks: `i55` measures all four dimensions and
keeps a regression test, `f55` fixes history, `g55` fixes file size. Durability
and recovery checks may not be weakened for this. The NFS guest gate waits for it.

### Step S2 of the storage design: lazy plan (task `7z4`, `l55` part 1)

No format change. Every command used to export the whole store (copy every
object and name, fsync two files and four directories per object, hash every
regular file) and build its plan over that copy; the budget check then summed
every object. Now:

- The plan reads only the objects and names the command names, from the applied
  store at its installed position (`storage.ObjectAt`, `EntryAt`, `NamesAt`). A
  read after the store moved is refused `Stale`; a store failure during a plan
  blocks serving, as a failed export did.
- Budgets use running totals the store keeps in memory (objects, retired
  objects, names, receipts, an exact 128-bit byte sum) plus the plan's own
  changes. The store changes them with every apply; it rebuilds them by a full
  count when it loads a catalog wholesale (format, open, snapshot, projection).
- READDIR pages and the emptiness check of RMDIR and RENAME seek in a secondary
  in-memory order of the live names (a B-tree keyed by parent and raw name)
  instead of scanning and sorting every name in the volume.
- `Export` has left the planning paths of every command executed by the
  service (writes, syncs and reads). The export after each commit
  (`apply/advance.go`) stays until S3/S4, and so does the full export in
  `reap` (`fsservice/lifetimes.go`) after every UNLINK, RMDIR and RENAME when
  a reclamation policy is configured (none is by default). The controlled and
  logical paths, frozen and off by default, still plan over images.

Every check that ran per command, and where it runs now:

| Check | Before | Now |
|---|---|---|
| Object, name and operation budgets | per command, counts of a full image | per command, running totals plus the plan's changes; same result (test against the former formula at budgets set to the exact current counts) |
| Logical bytes budget | per command, sum over every object | per command, running byte total plus the plan's size changes; same result (same test; the D45 budget tests pass unchanged) |
| Totals are right | implied by the full sum | at open: full recount against the running totals and name order (`VerifyIndex`) and against the open-time export's count; any mismatch refuses to open (`IO`). After a journal replay this checks the per-apply updates of the whole replay. A store opened from an image (the frozen 9p restart) has just rebuilt its index from that image, so there the check covers only the comparison with the export. The random-sequence property test checks the totals after every command. |
| Budgets of the whole catalog at open | full image | unchanged (the open-time export and full-count check stay) |
| Store readable | per command (export) | per command (`Totals`, and every lazy read) |
| Plan reads one cut | implied by the copy | per lazy read: position must not move (new) |
| Per-object file checks of the export (private files, payload size equals the catalog size) and fsync of every object | before every command, after every commit, at open | after every commit and at open, unchanged; no longer before a read or a sync that commits nothing. No command changes the store between two commits, so each plan works on the state the last commit's export checked. A change made outside the service to the data root between two commits is found at the next commit, at the next read of that payload (`Store.Read` checks the payload file), or at restart, not by an unrelated read-only command. The sync's export fsynced payloads the previous commit's export had already synced. |
| Payload SHA-256 of the export | before every command, after every commit | after every commit and at open; on the planning path its result was never compared (Storage-core design, section 1) |

Counted work (i55's counters, applied in a scratch tree on top of this change;
i55 itself is not merged here). Per 4 KiB write plus file sync, small point ->
large point:

| Dimension | Visited before | Visited after | Payload hashed before | after | Syncs before | after |
|---|---|---|---|---|---|---|
| history (10 -> 100 commits) | 17 -> 17 | 6 -> 6 | 192 -> 192 KiB | 64 -> 64 KiB | 38 -> 38 | 16 -> 16 |
| file size (64 KiB -> 4 MiB) | 17 -> 17 | 6 -> 6 | 192 KiB -> 12 MiB | 64 KiB -> 4 MiB | 38 -> 38 | 16 -> 16 |
| files (1 -> 50 others) | 28 -> 567 | 8 -> 106 | 192 -> 192 KiB | 64 -> 64 KiB | 56 -> 938 | 22 -> 316 |
| stored data (64 KiB -> 16 MiB) | 28 -> 61 | 8 -> 14 | 384 KiB -> 48.2 MiB | 128 KiB -> 16.1 MiB | 56 -> 110 | 22 -> 40 |

The plan's own part of Visited is constant (2 for a 4 KiB write, 1 for its
sync; `TestPlanWorkBoundedByCatalogSize` checks every command kind with 2 and
64 other files). What still grows is the export after each commit: its Visited
(every object and name), its fsyncs (every object) and its payload hash (every
regular file, once instead of three times), plus history rereads and image
encoding, which S1 (`f55`) and S3/S4 remove. All four `TestWriteWorkBoundedBy*`
tests therefore still skip as known failures. A READDIR page of 2 names visits 3
index entries whatever the directory size (before: every name in the volume).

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
