# HomelabFS Kubernetes integration and canary volumes

[Architecture overview](Architecture.md)

Canary persistent-volume placement and the selected f3s guest access path. The filename is retained for existing links; production migration and NFS retirement are outside this project.

## Kubernetes persistent volumes

The validation use case is disposable Kubernetes test pods mounting dedicated canary persistent volumes on one worker, then being recreated on another worker after failure. Map each independent HomelabFS volume to a managed workload directory and replication group. HomelabFS is all-origin: every admitted host may serve every volume once it is ServingReady. Whether a volume may be published on several workers at once depends on the access mode and on guest cache-domain fencing: by default only read-only publication spans workers, and only while no staged guest mount anywhere, including another view in the same guest, holds the volume RW. Several pods on the same worker share one staged guest mount and its lock domain. Which CSI access modes are offered, including writers on several workers (RWX) independent of the preferred owner, is defined in the [CSI spec](spec/CSI.md#access-modes).

In f3s, worker r0 is colocated with storage host f0, r1 with f1, and r2 with f2. A pod scheduled on r1 must use the HomelabFS copy on f1 over the host-only NFS connection, with Rocky's stock kernel client ([plan](NFS-guest-path.md); the daemon's `nfs-serve` passed the [guest gate](lab/results/20261223-guest-gate-r9/README.md) on f3 with a mount made by the gate's tools; the CSI node's mount code, `internal/nodemount`, is not in use). Publication never moves ownership: f1 originates the pod's operations itself, and the preferred owner A is only a locality choice ([Preferred owner](spec/Preferred-owner.md)). No permanent node pinning is required.

Desired recovery flow:

1. Kubernetes recreates the failed workload on a surviving worker. No placement constraint follows from storage ownership.
2. The CSI node service asks only the destination's colocated host whether every required view is ServingReady for the exact closure authority and incarnation. It does not request ownership. If a storage transition is in progress (for example the failed worker's host was the preferred owner A or its partner), HomelabFS runs its own fenced recovery; publication simply waits for ServingReady.
3. For a single-writer (RWO) volume, the old publication must end positively first: a cooperative release confirmed by the old host, or an attested fence of the old guest. Pod deletion from the API is not evidence: the old pod may still run on a partitioned worker. On the shared f3s hosts no guest fence mechanism is approved, so a partitioned RWO move stays blocked.
4. Only then does publication complete, generation-scoped and idempotent, and the replacement pod gain access to the same volume identity and contents at its normal mount path.
5. A returning former owner rejoins RECOVERING and catches up without reclaiming the workload or preferred ownership.

Recommended integration target: a CSI driver coordinating volume publication with the HomelabFS daemons. The [CSI spec](spec/CSI.md) (its decisions D1–D8 are defaults in force; the host side is in the daemon, off by default, and the driver `homelabfs-csi` is built and [not in use](spec/CSI-deployment.md#state-of-the-command); neither ran on the lab) defines the controller and node roles, access modes, the colocated-host publication API, generation-scoped publish/unpublish, multi-volume pods and K01–K05 restart handling. The node component runs in the Linux worker, while data stays on its colocated FreeBSD host; the guest filesystem transport is the [local NFS mount](NFS-guest-path.md), one export and one staged mount per (volume, view). Existing hostPath-backed PVs alone provide neither readiness gating nor fencing.

Failover means automatic workload restart with the same persistent data, not migration of a running process, its memory, or its open file descriptors. Kubernetes detection/rescheduling, storage recovery, and application startup all contribute to interruption.

Any replica, including the asynchronous one, is eligible to become the preferred owner A (the sequencer) after a crash transition. It recovers with workload I/O gated, obtains the authoritative recovery boundary from the surviving nodes, and fetches and applies its missing history. Its local checkpoint alone cannot reveal updates it never received; lack of evidence of a gap is not proof of freshness. After reconciliation, fencing, local application and partner readiness, the affected closures become ServingReady again on each host. Kubernetes may wait for volume publication rather than start a pod with a usable mount; if a mount already exists, its I/O stays gated during the transition. Do not return stale reads or acknowledge new writes while recovering.

If no surviving source can provide the required history, recovery remains blocked rather than silently accepting data loss. Fetching recovery data from another storage node is replication; workload operations keep originating at each pod's colocated host.

Partner roles (memory recipient M and replica partner B) are relative to A and to each write's origin. Partner replacement is a fenced configuration change with catch-up, not an arbitrary choice of whichever node answers first.

## FreeBSD host to Linux workload access

The f3s workloads run in Rocky Linux bhyve guests r0/r1/r2 on FreeBSD f0/f1/f2. Existing persistent paths are predominantly hostPath PVs below `/data/nfs/k3svolumes`, backed by NFS. A FreeBSD FUSE mount alone is not visible inside the guests.

Selected transport since 2026-12-17: the colocated Rocky guest mounts HomelabFS over a host-only NFS connection, served by the HomelabFS daemon on its own FreeBSD host ([plan](NFS-guest-path.md)). It replaces virtio-9p. Kubernetes publishes each view from its own staged mount only after the colocated host reports ServingReady; publication never requests ownership. The existing CARP-backed remote NFS path is not the intended HomelabFS data path. Exporting raw ZFS backing directories would bypass coordination and is forbidden. Pass the NFS guest gate on a host pair before deploying workloads there: it passed on f3 on 2026-12-23; f0 to f2 with r0 to r2 have not run it.

Compatibility testing must cover the full path from a Linux pod through the guest transport to HomelabFS and ZFS, including credentials, locks, caching, sync, and workload rescheduling. Existing ReadWriteOnce hostPath declarations are not a replacement for storage-level fencing. Keep k3s and HomelabFS coordination storage independently bootstrappable.

## Representative patterns and isolation

The [canary volume mapping](Canary-volumes.md) assigns seven bounded canonical
volumes, their RW/RO views and complete placement sets to P1–P4. It records P5
parent aggregation as unsupported and defines fresh run identities, collision
preflight and manifest-bound cleanup. It creates no volumes and admits no profile.

Use selected f3s workload patterns to design synthetic fixtures, not to map or
move production data. Examples include a shared music reader/writer group,
Player-like multi-volume readers, aliases to one video directory, and nested
parent/child namespaces. Define supported placement or explicit rejection for
each fixture. Test multi-volume publication with every member ServingReady at
the pod's colocated host; a common owner is not required
([CSI decision D3](spec/CSI.md#decisions)). Never expose a replica that is not
ServingReady as a current read-only copy. Remote earth access is
context for future design, not a required replacement service in this project.

Create fresh canary PVs/PVCs, test pods, namespaces or labels, volume UUIDs,
datasets and mount/export paths. None may alias `/data/nfs/k3svolumes`, an
existing workload PV, backing path or replication identity. Use synthetic test
data only. Cleanup acts on a durable run-owned manifest and checks identities.
Keep existing NFS, stunnel, CARP, mount monitors and workload mappings unchanged.
Canary installation on shared hosts needs a separately reviewed plan that
accounts for resources and possible effects on existing services, and waits for
the NFS guest gate on that host. The guest keeps its stock kernel.

## Canary acceptance

After native FreeBSD gates pass, deploy the selected canary artifacts under a
separately reviewed plan and run the [Stage 2 smoke tests](Live-smoke-tests.md)
(no per-run approval since 2026-12-13; the hard rules in AGENTS.md apply).
The baseline is bounded I/O on fresh canary volumes through the real Rocky path.
Exercise CSI with disposable pods/PVCs when that profile is selected. Record
versions, data integrity, replication progress, limits and cleanup results.
Disruptive guest/host fencing, power and restore exercises belong to
isolated infrastructure, not the live production workload hosts.
Document untested properties honestly; a canary pass is not production readiness.

## Possible future project

Production consumer inventory, data sizing, hardware expansion for full data,
application changes, remote-client replacement, migration/cutover/rollback and
NFS retirement belong to a separate project. Current evidence may inform it,
but no canary result authorizes those actions. Existing NFS remains operational.
