# Deployment compatibility tests

> **2026-12-17, aligned by task `c55`:** the guest path is now a local NFS
> mount from the HomelabFS daemon on the guest's own FreeBSD host, with the
> stock Rocky kernel ([plan](NFS-guest-path.md)). 9p, the custom kernel and
> zq3 are frozen; zq3 is superseded, not passed (best run r40). Text marked
> *Historical (9p)* describes the frozen path and stays as record. Nothing on the
> NFS path is implemented or tested yet. Open no zq3 window from this document.

[Stage 1: native integration](Integration-tests.md) · [Stage 2: live smoke tests](Live-smoke-tests.md)

These checks cover the f3s-specific guest transport and Kubernetes integration. They are separate from the three-FreeBSD-VM native HomelabFS suite. The routine post-deployment live smoke suite is bounded and non-disruptive. Destructive guest, mount, and pod lifecycle tests below require an isolated deployment test environment; do not run them automatically against production workloads.

## NFS guest gate (2026-12-17)

The guest gate G1-G10 of the [NFS plan](NFS-guest-path.md#guest-gate-replaces-zq3)
replaces zq3 and the early 9p gates below. Task `b55` (NFS8) runs it on f3 and
Rocky with the real single-node daemon and the stock kernel:

| Gate | Shows |
|---|---|
| G1 | Mount, read, write, unmount; stock kernel, no added module |
| G2 | uid, gid, groups and permission errors |
| G3 | Data answered by `fsync`/`O_SYNC` survives `kill -9` of the daemon |
| G4 | Create, rename, link, unlink, large directories |
| G5 | mmap with `MS_SYNC` on a 4 MiB file within a stated time (the old T5) |
| G6 | flock and POSIX locks between processes in one guest |
| G7 | Two pods with SELinux enforcing on one mount |
| G8 | Daemon restart with open files: I/O waits, then continues or fails clearly |
| G9 | SQLite WAL workload with integrity check, across a restart |
| G10 | Daemon stopped or authority lost: no access to the directory below, no successful write |

The table is copied from the plan; the plan is authoritative. What the NFS path
gives up compared with 9p:

- Locks are `nolock`: POSIX and flock locks stay inside one guest, the same scope
  accepted for 9p on 2026-10-30. There are no locks between hosts.
- There is no recall of guest caches. A program on another node can briefly read
  old data; NFS6 measures this and fixes the mount options. Sharing one file for
  writing between guests, databases included, is not a supported pattern. One
  writing guest at a time with failover is.
- More than 16 supplementary groups are not supported (AUTH_SYS).

Still required: data acknowledged by `fsync` survives a daemon or host crash; a
guest whose host lost authority gets no successful write; the guest never falls
back to an ordinary directory below the mount point.

Open, see [NFS-guest-path.md](NFS-guest-path.md): the exact mount options and
cache settings (NFS6), and the remount, workload-restart or VM-restart action
after a daemon restart beyond what G8 shows.

## Early compatibility gates (*historical (9p)*)

*Historical (9p), frozen 2026-12-17.* Kept as record; the NFS guest gate above
replaces these gates.

Before implementing extensive replication, validate the selected FreeBSD FUSE → bhyve virtio-9p → Rocky → pod path on the actual supported versions.

- Confirm guest 9p modules, protocol dialect, mount lifecycle, UID/GID handling, and application-visible errors.
- Exercise the [ordinary rootful pod namespace profile](lab/Retained-9p-fixtures.md#ordinary-pod-namespace-profile): actual separate mount/PID/network/UTS/IPC namespaces in `init_user_ns`, pinned isolated runtime/image, numeric IDs/full groups, SELinux enforcing and bind-sharing one guest mount. Config admission or a foreign-userns refusal alone cannot pass this gate. VFS storage/private loopback networking does not claim CNI, overlay or Kubernetes scheduler compatibility.
- Verify write acknowledgement and sync propagation at the syscall boundary. A normal buffered write and a writable mmap store are different operations; define the promised persistence boundary for each. Kernel buffering must not silently contradict the chosen write contract.
- Apply the [2026-10-30 accepted lock scope](Platform-interfaces.md#accepted-9p-lock-scope-2026-10-30): prove real POSIX byte-range locks and flock contention between cooperating processes in the same guest 9p mount/kernel inode domain, including pods sharing that mount. Check blocking waits and wakeups, nonblocking conflicts, POSIX GETLK results, close/exit cleanup and the distinct POSIX process/flock open-description lifetimes.
- Record duplicate/independent mounts (including within one guest), separate guests and direct host access as unsupported shared-lock domains, never as locking passes. Separately prove concurrent admitted clients observe the coordinated multi-origin commit/read contract, and stale consumers, including cached access, are fenced when their authority ends. A missing shared flock domain does not forbid multiple filesystem writers.
- Verify cache behavior for data, metadata, permissions, negative lookups, and existing mmap pages through failover and daemon restart.
- Verify recovery of the 9p share after FUSE restart. A fresh host mount need not repair already-open bhyve file handles automatically. Determine whether remount, workload restart, or VM restart is required and automate the smallest safe action.

*Historical (9p).* The [installed lib9p machine-code investigation](lab/Deployed-9p-boundary.md#installed-code-and-source-binding)
proves lock success without host locks and getlock reporting unlocked. Pinned
Linux candidate source supports local conflict handling; it is not a live
exact-target pass. Paul retained 9p on 2026-10-30 with the single-mount advisory
lock limitation above. This does not waive credentials/groups/process identity,
O_SYNC/O_DSYNC and other sync propagation, cache/generation recovery, K04,
fencing or normal-publication restrictions. `zq3` remains incomplete and `4r3`
blocked. Linux's [9p cache documentation](https://docs.kernel.org/filesystems/9p.html)
also makes clear that disabling caches is not automatically a solution for mmap;
validate the selected version and its actual daemon barriers.

If a required property fails, stop acceptance of the affected canary profile and revise or repair the selected transport explicitly. Do not hide missing semantics behind a successful mount or filesystem benchmark.

*Historical (9p).* The selected [retained 9p repair design](lab/Retained-9p-compatibility.md)
provides concrete prerequisites: negotiated per-request guest credentials,
atomic metadata through an exporter-only FUSE control inode and acknowledged
view-token recalls that stop mapped access and drain dirty data before a
conflicting grant. Paul approved its guest-kernel trust and maintained
Linux 9p/lib9p implementation direction on 2026-10-31; stock cache options are
not that implementation, and installation/run/publication gates remain.
Base `zq3` covers the real-daemon single-node transport, dynamic Unix metadata,
sync, mmap and K04 profile after those repairs. Distributed SAME-volume writers,
owner RAM reads before disk apply and independent guest cache-domain barriers
belong to `ov3`/`pv3` after the core protocol, not a prerequisite cycle through
the base gate. Use the design's positive/negative matrix and bounded external
oracle; no source assessment or native-only result is a guest acceptance pass.

## Kubernetes lifecycle scenario families

Preserve these IDs for existing references. They are not part of the 36 native Stage 1 families and are not all routine live smoke tests.

| ID | Fault or action | Required result |
|---|---|---|
| K01 | Crash only pod, Rocky guest, bhyve process, or HomelabFS daemon (FUSE daemon on the 9p path) in separate runs | Use the appropriate restart/remount/recovery path; no unnecessary cluster-wide promotion |
| K02 | Delete/recreate pod while old process survives a partition | New volume publication waits for actual fencing; API deletion is not evidence of old process death |
| K03 | Repeat or interrupt CSI publish/unpublish, including stale requests after promotion | Requests are idempotent and scoped to volume/session/generation; stale unpublish cannot revoke a newer valid mount |
| K04 | Remove the guest NFS mount or stop the daemon (9p path: FUSE mount or guest 9p mount); leave ordinary directory underneath | No workload writes to an empty/raw fallback directory; readiness fails clearly |
| K05 | Pod uses multiple persistent volumes; destinations reach readiness at different times | Start only when all required mounts are ready; no deadlocked ownership transfer; no implied cross-volume transaction guarantee |

Test isolated application instances with synthetic data through the guest mount and canary Kubernetes publication path. Do not attach existing workload PVs or copy production data. A native FreeBSD database test cannot replace application-specific validation in Rocky. Include metrics/log storage and dependency ordering of PV/PVC creation, mount readiness, and workload startup.

## Deployment and physical-host acceptance

Run K01–K05, cached-descriptor/mmap fencing, physical-host loss, shutdown/cold
start and independent restore only on isolated test infrastructure under an
explicit approved plan. Use disposable volumes, an external oracle, bounded
faults and recorded restoration. Do not extend live shared-host smoke into
production host/guest fault injection or production power-automation changes.

Report these profiles separately from Stage 1 and routine Stage 2. Missing
physical infrastructure means a physical case is not run and the corresponding
claim remains unproven; it does not require disrupting production to finish a
bounded live canary smoke run. All selected cases must pass for their profile.
See [canary readiness](Deployment-readiness.md). No outcome here authorizes
production migration or NFS retirement.
