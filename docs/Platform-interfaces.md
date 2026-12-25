# HomelabFS platform interfaces

> **What:** The shared Go core with its FreeBSD and Linux FUSE adapters, and
> how volumes are mounted. **When:** When touching an adapter or the mount
> path; the 9p parts are history. **Sections:** Shared core with FreeBSD and
> Linux interfaces; Mounting on FreeBSD. This summary is not normative; the
> text below decides.

> **2026-12-17:** the f3s guest path moves from virtio-9p to a local NFS mount
> ([plan](NFS-guest-path.md)). The 9p sections below are history; the shared core
> and the FUSE adapters are unchanged.

**Live PoC:** stock Rocky 9 lacks 9p support and the matching-source module build failed. A one-time boot of ELRepo kernel-lt enabled 9p; basic I/O and SQLite WAL passed with cache=mmap. A minimal Go FUSE loopback now passes the initial 9p/FUSE functional suite; [results and remaining gates](PoC-fuse-and-benchmarks.md) distinguish this from production validation. See [f3 / Rocky PoC findings](PoC-f3-rocky.md).

[Architecture overview](Architecture.md)

Shared implementation boundaries, FreeBSD and Linux FUSE adapters, the planned NFS guest path, and the former bhyve virtio-9p path.

## Shared core with FreeBSD and Linux interfaces

FreeBSD and Linux are both first-class frontend targets from the beginning. Use two platform-specific FUSE adapters implementing one shared filesystem contract, with shared callback glue where a common library permits it. Do not maintain two independent filesystems or duplicate the replication state machine.

Basic FUSE portability is feasible: FreeBSD documents portable FUSE APIs, and libfuse lists Linux support and best-effort BSD support. The harder work is matching observable semantics for caching, mmap, permissions, locks, sync, interrupted requests, and failure recovery. Treat basic mounting as moderate integration work and production-quality cross-platform behavior as substantial validation work. Go is the selected implementation language. [ADR 0001](adr/0001-fuse-library.md) selects go-fuse v2.9.0 for the initial adapters and records the remaining native capability gates.

### Go implementation

Implement the shared filesystem service, journal/replication state machine, recovery controller, administration tools, and platform adapters in Go. The etcd Go ecosystem is a good integration fit; keep its client behind a coordination interface and outside the per-operation data path. This language choice does not imply embedding etcd into the HomelabFS daemon.

The ADR compares [go-fuse](https://github.com/hanwen/go-fuse), whose releases include FreeBSD support, and [cgofuse](https://github.com/winfsp/cgofuse), which supports Linux and FreeBSD through libfuse. The initial go-fuse selection does not establish all required operations, cancellation, cache controls or recovery behavior on either kernel; those remain adapter acceptance gates. If a future adapter uses cgo, confine native dependencies and memory ownership to that boundary.

Use explicit Go interfaces for storage, coordination, replication transport, and filesystem requests. Isolate OS-specific syscalls with platform files/build constraints. Bound goroutines, queues, and retained write buffers; profile allocations and tail latency under replication load. Runtime or scheduler pauses must not violate serving authority or fencing. Keep journal and network encoding independent of Go's in-memory layouts.

### Component boundaries

| Component | Responsibility |
|---|---|
| Shared filesystem service | Stable object IDs, namespace operations, open handles, Unix metadata, application lock model, ordering, request results, and I/O gating during recovery |
| Shared replication core | Journal format, commit/replay state, epochs, replica configuration, catch-up, emergency mode, and admission rules |
| FreeBSD FUSE adapter | FreeBSD session/mount lifecycle, capability negotiation, native request/reply conversion, credentials, invalidation, and interruption handling |
| Linux FUSE adapter | Linux session/mount lifecycle and corresponding conversions, capabilities, invalidation, and interruption handling |
| Backing-storage interface | Local file operations, journal durability, apply/checkpoint operations, and OS-specific syscall behavior; ZFS remains the intended storage substrate |
| Service dispatch | Shared in-process filesystem calls behind either FUSE adapter; f3s guest access is to use an [NFS front end](NFS-guest-path.md) on the same service |
| Platform integration | FreeBSD rc and Linux service management, mount permissions, logging, packaging, and Kubernetes CSI lifecycle |

The shared core must not depend on native FUSE structs, syscall flag values, native errno numbers, or OS-specific stat layouts. Define explicit internal types for object IDs, metadata, credentials, open flags, lock owners, durability requests, cancellation, and errors. Translate at the adapters. Journal and network formats must be versioned and platform-independent. Keep semantic decisions shared; platform differences belong at the boundaries.

Define an asynchronous request/completion interface so catch-up and replication do not exhaust a pool of blocked FUSE workers. Reply exactly once, preserve buffer/request lifetime, and distinguish cancellation of a wait from rollback of an already accepted mutation. Define inode lookup/forget lifetimes separately from open handles; stable IDs must survive rename and must not be confused with native ZFS inode numbers on another replica.

### Capability and semantic contract

Negotiate supported kernel/library capabilities and maintain a tested matrix per supported OS release. Define required behavior and explicit fallbacks for cache invalidation, attribute and entry caching, direct/writeback I/O, sync, mmap, advisory locks, permission enforcement, supplementary groups, and directory operations. Use the selected OS contract for platform-specific behavior while preserving the same distributed consistency guarantees.

Do not enable an optimization that lets the kernel acknowledge a write before HomelabFS's promised durability/replication boundary. Start with conservative verified cache settings; writable mmap and its writeback path need explicit tests. If required semantics cannot be provided by an adapter, reject the unsupported configuration or operation explicitly rather than silently weakening correctness. Match permissions using caller credentials, not the daemon's identity.

### Unix permission enforcement boundary

The service implements the shared version-one Unix policy described in
[Filesystem service](spec/Filesystem-service.md). The adapter must construct each
`fsapi.Request` from the requesting effective UID, primary GID and complete
supplementary groups, never the daemon's identity or a PID-only account lookup.
FUSE headers alone do not carry a supplementary-group vector: a platform adapter
must obtain a trustworthy request-bound snapshot, or reject configurations whose
required group credentials cannot be established. The 9p layer must preserve the
same numeric identity; transport validation remains a separate acceptance gate.

The selected initial mount policy is FreeBSD `default_permissions` enabled,
with the service policy also mandatory. Kernel checks cover pathname traversal,
execute permission and native vnode/descriptor checks; the service checks fresh
logical modes, namespace changes, sticky restrictions, ownership, special bits,
and timestamps before journaling. A kernel allow cannot replace service checks.
The kernel's privilege, mount restrictions and descriptor behavior may further
restrict access. The daemon treats only requesting UID zero as privileged;
platform jail/capability restrictions must still be enforced at the adapter/kernel
boundary. The Linux adapter must preserve the same shared rules and explicitly
handle any native mismatch.

Initially disable reusable entry/attribute permission caches and writeback paths
that bypass per-request credential capture. A future cache optimization requires
proven invalidation and group/credential scoping after committed chmod/chown.
Every new open is checked against fresh applied file metadata. The object-ID
Open API has no selected hard-link pathname or ancestor vector; the adapter must
revalidate ancestor search during each pathname walk, including cached dentries
and previously returned lookup IDs after directory chmod. An old lookup is not
permanent path authorization. Kernel `default_permissions` must use fresh
attributes or proven invalidation for those ancestor checks. These trusted
in-process APIs must not expose caller-selected raw object IDs as an alternate
unrestricted pathname interface. Already granted handle access survives chmod.
The actual FreeBSD `default_permissions`, supplementary groups, exec, cache and
descriptor behavior still require native P02 validation.
These decisions and local service tests do not establish kernel, FUSE or 9p
compatibility. The reviewed FreeBSD source is pinned to the recorded 15.1 lab
revision `96841ea08dcf`: additional kernel checks are in
[fuse_vnops.c](https://github.com/freebsd/freebsd-src/blob/96841ea08dcf/sys/fs/fuse/fuse_vnops.c),
and traditional chmod/chown restrictions in
[ufs_vnops.c](https://github.com/freebsd/freebsd-src/blob/96841ea08dcf/sys/ufs/ufs/ufs_vnops.c).
This reference does not assert current guest state.

### f3s deployment consequence

The f3s deployment runs the HomelabFS daemon on FreeBSD. It is to serve NFSv3 itself to
the Rocky guest on the same host ([plan](NFS-guest-path.md); implemented as the off-by-default `nfs-serve`; its first [lab window](lab/results/20261223-nfs7-r8/README.md) and the [guest gate](lab/results/20261223-guest-gate-r9/README.md) passed). The guest uses
its stock kernel NFS client and runs no HomelabFS daemon. Validate credentials, sync,
restarts and fencing in the [guest gate](NFS-guest-path.md#guest-gate-replaces-zq3).

```mermaid
flowchart LR
    POD[Rocky Kubernetes pod] --> G[Linux kernel NFSv3 client, stock kernel]
    G -->|host-only network| N[NFS front end, off by default]
    subgraph HOST[HomelabFS daemon on the same FreeBSD host]
        N --> S[Filesystem service]
    end
    S --> Z[Local ZFS]
    S --> R[Replica daemons]
```

The FUSE mount is not part of this path. Never export the raw ZFS backing directory.

The Linux FUSE adapter remains a first-class portability target for other deployments. Share its filesystem contract and replication logic with FreeBSD; Linux storage-backend support requires its own validation. It is not a dependency of the f3s guest access path.

### bhyve directory sharing without guest FUSE

*History: the 9p path, superseded on 2026-12-17.*

bhyve supports host directory sharing through virtio-9p. A Linux guest with the 9p filesystem and virtio transport drivers can mount that share using its kernel client, without running a Linux FUSE daemon. This is directory sharing through a protocol, not simultaneous direct mounting of the host ZFS pool inside the guest.

Former f3s path:

```mermaid
flowchart LR
    POD[Rocky Kubernetes pod] --> G[Linux kernel 9p mount]
    G --> V[bhyve virtio-9p]
    V --> H[FreeBSD HomelabFS FUSE mount]
    H --> D[HomelabFS daemon]
    D --> Z[Local ZFS]
    D --> R[Replica daemons]
```

Export the HomelabFS mount, not its raw ZFS backing directory: otherwise writes bypass journaling, ownership, and replication. A minimal Go passthrough has now exercised this layered path on f3/rocky; the distributed HomelabFS implementation and full workload/failure semantics remain unvalidated. Verify the installed bhyve release and Rocky kernel support for CONFIG_9P_FS, CONFIG_NET_9P, and CONFIG_NET_9P_VIRTIO; generic Linux support does not establish that the deployed Rocky kernel includes those drivers.

Prototype permissions/UID mapping, fsync propagation, locking, mmap, caching, file identity, and host-daemon restart behavior through the complete 9p-to-FUSE stack. Confirm loss of HomelabFS cannot expose the underlying mountpoint directory as an accidental writable fallback. Treat these checks as acceptance gates for the selected transport; any failure requires an explicit design revision rather than silently changing the guest access path. Do not assume virtio-9p is virtio-fs; they are different interfaces.

### Accepted 9p lock scope, 2026-10-30

*History for 9p. The same scope carries over to NFS: with `nolock`, locks hold
between processes in one guest only.*

Paul accepted the client-side locking tradeoff and retained the selected 9p path:
“thats fine then, a fair tradeoff. but document it! we can continue to use 9p.”
The [installed lib9p investigation](lab/Deployed-9p-boundary.md#installed-code-and-source-binding)
proves successful no-op server lock replies; it supplies no server enforcement.
Pinned Linux 6.1.190 source shows local POSIX/flock conflict handling before the
wire request. This is source evidence, not a live exact-target lock pass.

The accepted advisory lock scope is cooperating processes using the **same 9p
mount in the same guest, with the same kernel inode/lock domain**, including pods
sharing that underlying mount through bind mounts. Separate 9p mounts even
within one guest, separate guests and direct host access have no shared-lock
guarantee. This application-lock limitation does not prohibit independent
HomelabFS daemons from accepting writes to the same volume. HomelabFS must
coordinate ordering, commitment, read coherence and stale-client fencing itself;
flock on separate guest mounts cannot provide those controls. The earlier
exclusive-consumer restriction was not the user's decision and is superseded.
Native FreeBSD/Linux FUSE and the shared service retain their scoped lock semantics.

[Deployment tests](Deployment-tests.md#early-compatibility-gates) must prove local
contention and lifetimes in this scope. This lock-only concession does not waive
request-bound UID/GID/groups or process identity, synchronous-open/sync semantics,
cache/generation recovery, K04, fencing or normal-publication restrictions. Those
prerequisites remain open; `zq3` ended incomplete and is superseded. The
[earlier Linux frontend/RPC recommendation](lab/Publication-boundary-options.md)
is superseded and is not the selected f3s architecture.

The [selected retained 9p repair design](lab/Retained-9p-compatibility.md) specifies
request-bound credential delegation, an exporter-only FUSE control endpoint,
atomic metadata operations and acknowledged guest view-token recalls. It is
unimplemented. Paul explicitly selected the scoped guest-kernel/root trust and
maintained Linux 9p/lib9p work on 2026-10-31. It preserves concurrent
admitted filesystem clients and the narrower advisory-lock concession above.
Neither host-account group mirroring nor a root attach solves dynamic groups,
atomic creator metadata or mmap coherence. Current real-daemon publication
refusal remains; design selection grants no installation, run or normal admission.

Linux 9p no-cache mode disables mmap, while documented mmap mode includes
writeback. Exact-version cache behavior and daemon barriers still need proof;
a successful local lock test would not close those gates.

The two-platform FUSE architecture remains a portability requirement; f3s runs the FreeBSD daemon and reaches its guests over NFS. Passing a ZFS zvol as a virtual disk is a separate block-storage design and does not expose the host's existing HomelabFS directory semantics.

References: [bhyve device and 9p backend documentation](https://github.com/freebsd/freebsd-src/blob/main/usr.sbin/bhyve/bhyve.8), [libvirt bhyve directory sharing](https://www.libvirt.org/drvbhyve.html#virtio-9p-filesystem), [Linux 9p client](https://docs.kernel.org/filesystems/9p.html).

### Validation and implementation order

Build the smallest real mount on both OSes before substantial replication implementation. Run the same behavioral suite on real FreeBSD and Linux kernels: permissions and multiple users; create/read/write/truncate; append and exclusive create; rename and hard links; unlink with open handles; locks; fsync and directory durability; mmap; cache invalidation; interrupt/unmount; daemon crashes and reconnect. Run native replication fault scenarios in the disposable FreeBSD VM suite, with Linux-adapter portability tests separately. After deployment, use the separately approved Rocky-to-FreeBSD live smoke suite for end-to-end checks. Include SQLite/PostgreSQL recovery and actual f3s workloads before declaring compatibility.

A portable backend unit test is insufficient for kernel semantics. Maintain FreeBSD VM/host CI and Linux CI from the first working prototype. Keep performance benchmarks separate from correctness tests and measure the guest transport overhead.

```mermaid
flowchart TD
    FK[FreeBSD kernel fusefs] --> FA[FreeBSD FUSE adapter]
    LK[Linux kernel FUSE] --> LA[Linux FUSE adapter]
    FA --> API[Shared filesystem contract]
    LA --> API
    API --> DISPATCH[Shared in-process service dispatch]
    DISPATCH --> FS[Shared filesystem service]
    FS --> CORE[Shared replication and recovery core]
    FS --> STORE[Backing-storage interface]
    CORE --> STORE
    STORE --> BSD[FreeBSD file and journal backend]
    STORE -.-> LINUX[Future Linux storage backend]
    BSD --> ZFS[Local ZFS]
    CORE --> PEERS[Peer replication]
```

References: [FreeBSD fusefs manual source](https://github.com/freebsd/freebsd-src/blob/main/share/man/man4/fusefs.4), [libfuse APIs and platform support](https://github.com/libfuse/libfuse), [Linux FUSE interface](https://docs.kernel.org/filesystems/fuse/fuse.html).

## Mounting on FreeBSD

Recommended first implementation: a userspace HomelabFS daemon using FreeBSD's existing fusefs kernel module. A custom HomelabFS kernel module is not required for this approach. FreeBSD supplies the kernel bridge; the daemon implements filesystem operations and coordinates local storage and replication.

The real FreeBSD setup commands are:

```sh
kldload fusefs
sysrc kld_list+=fusefs
mkdir -p /mnt/homelabfs
```

The implemented local CLI uses `homelabfs mount --config FILE
--disposable-validation --self-client`; see [configuration and lifecycle](spec/Configuration.md).
It admits only the executable's controlled disposable client. Normal workload
publication remains unsupported, and native FreeBSD mounting remains a validation
gate. The selected FUSE library handles the native interface and mount helper.

Keep backing files and the journal in a private ZFS location outside the exported mount, for example `/var/db/homelabfs`. Workloads must not bypass HomelabFS by modifying those files directly.

Evaluate a FUSE library for actual FreeBSD support before choosing a language or binding. Start with explicit caching behavior, then test read coherence, fsync, rename, open-file deletion, permissions, mmap, and application locking against the intended workloads. A custom kernel implementation can be reconsidered if measured performance or missing semantics justify it.

References: [FreeBSD filesystem handbook](https://docs.freebsd.org/en/books/handbook/filesystems/), [mount_fusefs manual](https://man.freebsd.org/cgi/man.cgi?query=mount_fusefs&sektion=8).

The [native FreeBSD lab](FreeBSD-test-lab.md) deliberately excludes the guest path; [live smoke tests](Live-smoke-tests.md) validate that additional layer after deployment. Both stages require [explicit approval](Test-automation.md) and scripted execution.
