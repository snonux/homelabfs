# HomelabFS architecture

**History, 9p PoC:** stock Rocky 9 lacks 9p support and the matching-source module build failed. A one-time boot of ELRepo kernel-lt enabled 9p; basic I/O and SQLite WAL passed with cache=mmap. The combined 9p/FUSE path also passes initial functional checks; see [FUSE and benchmark results](PoC-fuse-and-benchmarks.md). See [f3 / Rocky PoC findings](PoC-f3-rocky.md).

HomelabFS is a distributed filesystem for the f3s homelab, primarily on FreeBSD. Its current purpose is to implement and validate local file access, replication and automatic failover using disposable lab and canary volumes. Production workload migration and NFS retirement belong to a separate future project. The default cluster has three nodes, each providing local ZFS storage and running workloads. Additional nodes can be admitted, including a fourth node. The distributed protocol is only partly implemented (off by default, never run on the lab) and is not proven.


See [Motivation and goals](Motivation-and-goals.md) for the problem HomelabFS aims to solve.

## Agreed direction

- Implement HomelabFS in Go, with a shared core and explicit FreeBSD/Linux platform adapters.

- Validate HomelabFS with isolated canary volumes. Since 2026-12-17 the planned host-to-guest path is a [local NFS mount served by HomelabFS itself](NFS-guest-path.md); it does not use the production NFS server. Existing production NFS, consumers and PVs remain in place.
- In normal mode, any admitted HomelabFS node may accept reads and writes for any volume regardless of ownership, subject to permissions, validated authority and readiness. All origins must participate in a consistent ordering and commit protocol; ownership does not grant exclusive write access.
- The originating writer durably journals each successful mutation locally, and the preferred owner retains its complete ordered committed state in memory. The owner can serve committed state before its own disk persistence. Owner-originated writes require a distinct synchronous partner in memory; a node cannot count itself twice. Receipt alone does not permit uncommitted reads.
- Periodically reconsolidate preferred ownership toward the FreeBSD host with the most original requests for a volume, using a measurement window, hysteresis and a minimum tenure/cooldown. Pod movement does not require immediate ownership movement; non-owners continue accepting reads and writes. Safe handoff and eligibility checks are mandatory. See [the reconsolidation policy](Cluster-and-ownership.md#periodic-ownership-reconsolidation).
- The [all-origin normal contract](spec/Replication-protocol.md) now selects serial per-closure grants, origin-local durable COMMIT/result fragments, distinct-node memory acceptance, explicit selected/publication phases and complete source coverage. It is partly wired behind the off-by-default `all_origin` switch, has never run on the lab and is unproven beyond the bounded `dz3` models. The 2026-10-30 review is complete; earlier owner-only proofs retain their limited scope. Test and lab runs need no per-run approval since Paul's standing approval of 2026-12-13; the hard rules in [AGENTS.md](../AGENTS.md) still apply.
- Support both FreeBSD and Linux FUSE from the start, using two platform adapters around shared filesystem and replication code.
- For f3s, each Rocky bhyve guest mounts HomelabFS over NFS from its own FreeBSD host, with the stock kernel ([plan](NFS-guest-path.md), Paul 2026-12-17). It replaces virtio-9p and the custom kernel, whose code is removed (tag `last-9p`). No HomelabFS daemon runs in the guest.
- History, superseded by the NFS path on 2026-12-17 (the lock scope carries over to one guest's NFS mount): on 2026-10-30 Paul retained 9p and accepted advisory locking limited to cooperating users of the same guest 9p mount and kernel inode/lock domain. Separate mounts (even in one guest), other guests and direct host access have no shared-lock guarantee. HomelabFS must coordinate independent writable clients itself; guest-local flock cannot serialize different hosts. Fence stale clients, including cached access, when required by the authority protocol. This decision changes only application lock scope; [remaining guest-publication gates](Platform-interfaces.md#accepted-9p-lock-scope-2026-10-30) remain open.
- Files and directories support traditional Unix user/group ownership and permission bits.
- Normal file access must support the f3s application portfolio with POSIX-style semantics. Compatibility is a requirement to validate, not a current certification.
- Use ZFS-backed operations where possible, with HomelabFS coordinating mutations and read freshness. Reads must observe the required committed logical state, including an owner memory view when backing-file application lags; incomplete or stale state must wait.
- For a remote origin O, normal success uses O's durable journal and preferred owner A's complete retained RAM graph; an origin outside replica placement is supported without a third mandatory synchronous host. For an owner-origin operation, the second memory host is its distinct configured partner B. Assigned replicas receive persistent asynchronous delivery obligations. Recovery cannot reuse a fixed-placement majority proof: it must establish the complete old origin/grant frontier and durable source graph.
- Async delivery is mandatory and retryable, including metadata operations. Offline replicas retain catch-up obligations; asynchronous means outside the client acknowledgement path, not best-effort delivery.
- A returning node must recover and establish the authority and readiness needed for its serving role. It does not automatically reclaim preferred ownership; normal admitted non-owner writers remain supported.
- Periodic ZFS snapshots are required as an additional recovery layer. Scheduling, retention, and snapshot administration are managed by external FreeBSD-level tools, not HomelabFS.
- Normal f3s operation with HomelabFS requires at least two mutually reachable, usable storage nodes. Each successful normal-mode write requires two distinct hosts: the origin's durable journal entry and a second host's in-memory retention (A's RAM for a remote origin, B's RAM for an owner-origin write). B is not a dependency of remote-origin writes. There is no automatic single-node write mode. Explicit emergency mode is the controlled exception.
- Local persistence and transmission to the memory recipient (A or B) run in parallel.
- The memory recipient may acknowledge receipt in memory and persist afterward. This is an intentional durability tradeoff.
- A replication log lets a node recover changes missed while offline.
- Concurrent writers on different nodes must not create conflicting file versions.
- Require an explicit admitted-node list. WireGuard membership alone grants no HomelabFS access; volume roles and emergency restrictions are authorized separately.
- Explicit emergency mode designates one serving node, permits durable local-only writes, and rejects automatic rejoining. Recovery requires manual peer admission, journal catch-up, and explicit restoration of normal replication.
- Coordination must stay off the steady-state read/write path. etcd was selected earlier; the revised recommendation retains it only for infrequent ownership and configuration changes, subject to the user's latency requirement. HomelabFS enforces ownership and maintains replication progress directly.

## Architecture diagram

The SVG retains the earlier fixed-owner topology and owner-origin write/failover
illustration. Its role-specific panels are historical context; the current
all-origin path and source-aware recovery gates are in [Replication](Replication.md).

![HomelabFS architecture overview](HomelabFS-architecture.svg)

[Open the SVG diagram](HomelabFS-architecture.svg).

## Design documents

| Document | Contents |
|---|---|
| [Cluster and ownership](Cluster-and-ownership.md) | Node admission, per-volume roles, ownership, and etcd |
| [Static cluster](spec/Static-cluster.md) | Implemented immutable membership and durable exclusive node lifetimes; no serving grant |
| [Coordination](spec/Coordination.md) | Implemented etcd and memory backends for policy and takeover allocation; activation and fencing remain separate |
| [Replication](Replication.md) | Write path, journals, catch-up, and failover continuity |
| [Replication transport](spec/Transport.md) | Implemented bounded authenticated sessions and normal-node startup ordering; stream protocol and serving remain external |
| [Core simulation](spec/Simulation.md) | Implemented controlled seeded network, virtual clocks and crashable core fixtures; distributed protocol remains external |
| [History oracle](spec/History-oracle.md) | Implemented external serial history checker and bounded seeded real local recovery scenarios; normal replication and distributed acceptance remain pending |
| [Normal replication protocol](spec/Replication-protocol.md) | All-origin serial grants, local durable choices, ordered owner RAM, distinct memory copies, results and source-survey recovery; partly wired, off by default, never run on the lab, unproven |
| [Journal storage](Journal-storage.md) | Dataset layout, checkpoints, retention, and safe cleanup |
| [Performance](Performance.md) | Bounded concurrency, connection pools, fairness, and measurement |
| [Recovery](Recovery.md) | Automatic recovery, failures, fencing, and manual escalation |
| [Takeover state machine](spec/Takeover.md) | Closure recovery, durable promises, serving gates and approved native VM-only fence policy; implementation and validation pending |
| [Isolated power lifecycle](spec/Power-lifecycle.md) | Quorum-preserving drain, graceful native guest stops, cold start, interrupted steps and simulated deadlines; [a harness](Power-cycle-harness.md) for the full stop and start is tried in VMs |
| [Emergency mode](Emergency-mode.md) | Single-node activation, exclusion, manual rejoin, and exit |
| [Emergency protocol](spec/Emergency.md) | Independent generation/admission, approved native fence, restart, final pair barrier and retention; mandatory format upgrade and implementation pending |
| [Kubernetes canaries](Kubernetes-and-migration.md) | Canary PV publication, pod relocation, guest access and future scope |
| [Filesystem semantics](Filesystem-semantics.md) | POSIX-style behavior, permissions, and f3s applications |
| [Local filesystem service](spec/Filesystem-service.md) | Implemented local namespace/data service, Unix permissions and local handles/locks; normal commit Protocol and daemon publication remain external |
| [Restricted FUSE adapter](spec/FUSE-adapter.md) | Implemented disposable direct-I/O and controlled buffered/mmap frontends; [native single-node gate passed](lab/results/20261030-n18/); normal credential/traversal/cache/fencing remain open; the 9p path is removed |
| [Local daemon configuration](spec/Configuration.md) | Implemented private node/volume initialization, genesis replay and foreground controlled-client validation; normal publication remains closed |
| [Local administration](spec/Administration.md) | Private peer-authenticated Unix status socket, control audit and explicit bounded test hook; no recovery authority |
| [Immutable checkpoints](spec/Checkpoints.md) | Local immutable checkpoint artifacts; distributed acceptance/retention and daemon source-trim integration remain external |
| [Platform interfaces](Platform-interfaces.md) | Shared core, two FUSE adapters, and the earlier bhyve virtio-9p path |
| [NFS guest path](NFS-guest-path.md) | Plan: NFS front end in the daemon, stock guest kernel, gate G1-G10; the front end (`internal/nfsfront`) passed its first [lab window](lab/results/20261223-nfs7-r8/README.md) and the [guest gate](lab/results/20261223-guest-gate-r9/README.md) |
| [Security](Security.md) | Proposed WireGuard transport, node identity, authorization, and encryption |
| [Snapshots and restore](Snapshots-and-restore.md) | External ZFS snapshots and coordinated restore |
| [Integration tests](Integration-tests.md) | 36 native FreeBSD scenario families, assertions, and rollout gates |

Diagrams live with the topics they illustrate: placement in Cluster and ownership; writes and failover in Replication; emergency recovery in Emergency mode; platform and guest paths in Platform interfaces.

## Decisions to make next

1. Use the [five representative synthetic canary patterns](Canary-patterns.md) and [volume and namespace policy](spec/Volumes.md). Paul selected per-volume mounts and cross-volume transaction design before implementation; an explicit transaction API preserves that topology. Ordinary cross-mount rename/link still returns EXDEV. The transaction protocol must be specified before freezing affected API/journal/service implementation. Budget the canary footprint and operational isolation in [Deployment readiness](Deployment-readiness.md); a full production migration inventory is outside this project.
2. Implement the [durability and read-freshness contract](spec/Durability.md): Paul confirmed local durable journal plus partner memory receipt for ordinary daemon writes and fsync on 2026-10-28; two-durable-copy fsync is outside initial scope. Commit/recovery protocol details and actual adapter/NFS validation remain open.
3. Implement, model and validate the approved isolated fence policy in [takeover, fencing and recovery](spec/Takeover.md), including recovery of acknowledged operations. Policy approval alone authorizes no installation or disruptive VM operation.
4. Specify emergency activation/fencing, manual admission and exit, retention limits, and safe group reconfiguration when adding nodes. Implement the failure policies above without automatic acknowledgement downgrades.
5. Use [go-fuse v2.9.0 for the initial adapters](adr/0001-fuse-library.md), selected from source review and Linux/native PoC evidence. Complete the remaining native capability gates and validate the real daemon through the [local NFS guest path](NFS-guest-path.md) and f3s application semantics.

Suggested development order: validate the selected guest transport and both FUSE frontends; specify and exercise the commit/fencing state machine; local filesystem and journal replay; coordinated all-origin replication with fixed placement; bounded queues and restart recovery; then automatic ownership transfer with partition/crash tests and Kubernetes integration. Follow the [integration-test matrix and rollout gates](Integration-tests.md#integration-test-matrix) before accepting canary results. No production workload migration is planned here.

## Packaging and validation

Build validated artifacts once per supported target and reuse them across nodes. Since 2026-12-17 the guest uses the stock Rocky kernel, so no guest kernel or module packages are needed; the earlier plan for kernel/module RPMs through `pkgrepo.f3s.buetow.org` ended with 9p. See [Packaging and rollout](Packaging-and-rollout.md) and the [PoC runbook](PoC-runbook.md). This is planned distribution, not a completed cluster rollout.

## Two-stage validation

Runs need no per-run approval since Paul's standing approval of 2026-12-13; they run only reviewed fills under the hard rules in [AGENTS.md](../AGENTS.md). Scripts handle execution, evidence, and cleanup without an LLM control loop. See [Test automation](Test-automation.md).

1. [Native integration](Integration-tests.md): provision three disposable FreeBSD bhyve VMs, install HomelabFS, and test direct FUSE access with fault injection. Initial placement is three 2 GiB VMs on f3, subject to memory admission and a temporary clean shutdown (covered by the standing approval of 2026-12-13; the hard rules in AGENTS.md still bind)/restoration of its existing Rocky VM. Pausing Rocky does not free its RAM. [Lab lifecycle](FreeBSD-test-lab.md).
2. After separately authorized deployment to real f3s hosts, [live smoke tests](Live-smoke-tests.md): exercise the actual guest-to-host path from the Rocky VMs using dedicated test volumes and bounded I/O. No routine destructive production fault injection.

Guest-path (NFS) and Kubernetes lifecycle tests are tracked separately in [Deployment compatibility](Deployment-tests.md); they are not dependencies of the native FreeBSD integration harness.

## Enforced planning and implementation gates

Read [Deployment readiness](Deployment-readiness.md) before freezing the volume,
fencing or deployment design. Representative test patterns feed volume policy; bounded canary
capacity feeds fixture mapping and acceptance profiles. Guest/host fencing is chosen in
the takeover spec, not postponed to CSI. Since 2026-12-17 all-origin code wiring no longer waits
for a guest gate ([direction](Direction.md), item 4); it stays off by default,
and use on shared hosts and canaries waits for a reviewed plan; the NFS guest gate (`b55`)
passed on 2026-12-23, on f3 only. Old
fixed-owner model success does not satisfy that gate. This is development ordering, not permission to add the guest path to native Stage 1.
Rollout planning may happen before test execution finishes; publication,
canary deployment and test exercises retain their own prerequisites (reviewed
plans and fills, the hard rules in AGENTS.md); per-run approvals ended on
2026-12-13. Disruptive exercises use isolated test infrastructure; production
migration and NFS retirement have no execution tasks in this project.
