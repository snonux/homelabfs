# CSI publication for canary volumes

> **What:** The draft CSI publication model for canary volumes: roles, access
> modes, publish and restart rules. **When:** Before CSI or Kubernetes
> publication work; 9p text is history. **Sections:** Model; Roles; Access
> modes; Guest cache and permission generations; ServingReady at the colocated
> host; Generation-scoped idempotent publish and unpublish (K03); Multi-volume
> pods (K05, gv3 P2); RWO exclusivity and the old guest; and 4 more. This
> summary is not normative; the text below decides.

> **2026-12-17:** 9p, the custom kernel and zq3 are frozen. The guest path is now
> [local NFS](../NFS-guest-path.md). Text about 9p below is history until task
> `c55` has aligned it. Open no zq3 window from this document.

Status: `SN26` (parent `ur3`) draft, 2026-12-13. **Unimplemented. Decision gate
open:** the owner's choices in [Decisions](#decisions-for-the-owner) are
unanswered. Each has a recommended default marked "decided 2026-12-13 under the
owner's delegation; the owner may override". Nothing here grants installation,
a host or guest listener, credential issuance, a VM lifecycle window, a fence
enrollment or a lab run. Scope is disposable canary volumes with synthetic data
([Kubernetes integration](../Kubernetes-and-migration.md)); production PVs,
`/data/nfs/k3svolumes` and existing consumers stay unchanged.

## Model

HomelabFS is all-origin ([Preferred owner](Preferred-owner.md)): every admitted
normal origin O can read and write every volume, subject to installed
authority, permissions and readiness. The preferred owner A changes locality,
never the right to originate. CSI therefore **never requests, moves or waits
for ownership**. A pod on worker r*n* uses the HomelabFS daemon on its colocated
FreeBSD host f*n* through bhyve virtio-9p and the Rocky kernel 9p client
([Platform interfaces](../Platform-interfaces.md#bhyve-directory-sharing-without-guest-fuse)).
Publication is a local decision at that host, taken only from its
**ServingReady** condition for the exact closure authority and incarnation
([Takeover.md:264](Takeover.md#restart-phases-and-readiness-mapping-g-05)).

Publication is not fencing and fencing is not publication. A deleted pod,
a NotReady node, a deleted VolumeAttachment or a missing heartbeat is never
evidence that the old process, guest or its caches stopped (K02).

## Roles

| Component | Runs | Responsibility | Never |
|---|---|---|---|
| Controller service | One Deployment in the canary namespace | Validates static canary PVs (`volumeHandle` = canonical volume UUID + view ID from the [canary mapping](../Canary-volumes.md)) and volume capabilities against the selected access modes | Creates or deletes volumes, datasets or backing paths (no `CreateVolume`); talks to a guest or a host API; holds host API, host admin, replication, etcd or broker credentials; submits or relays a fence |
| Node service | DaemonSet on canary workers, one per Rocky guest | `NodeStageVolume`: one guest 9p mount per (volume, view) per guest; `NodePublishVolume`: bind mount into the pod target; asks only the colocated host for readiness, the [RWO claim](#rwo-exclusivity-and-the-old-guest) and the exclusion status of an old publication | Mounts a raw backing path; publishes from a non-colocated host; infers readiness from etcd, Kubernetes or another host |
| Host publication API | Each FreeBSD host f0–f2, beside the HomelabFS daemon | Authorizes the caller and the (worker, volume, view) association; reports per-closure ServingReady; durably records publication generations and RWO claims; opens and retires 9p export session generations; reports the guest cache-domain generation | Grants admin, emergency, membership, snapshot or recovery actions; serves a volume the daemon has not marked ServingReady; submits a fence itself |

There is no dynamic provisioning: the canary mapping "creates no volumes"
([Kubernetes integration](../Kubernetes-and-migration.md)), and allocation stays
a separately approved admin step. The controller advertises no
`PUBLISH_UNPUBLISH_VOLUME` capability: every publication decision, including
the RWO claim, is taken by the destination worker's node service at its
colocated host. Decided 2026-12-13 under the owner's delegation; the owner may
override. Reasons: the controller Deployment can run on any worker, so under
D2(a) it could reach only that worker's host; and a Kubernetes-side controller
cannot bind the recovery, serving-generation, view and authorization fields of
a fence request (see [the old guest](#rwo-exclusivity-and-the-old-guest)).

The node service follows the accepted 9p lock scope
([Platform interfaces](../Platform-interfaces.md#accepted-9p-lock-scope-2026-10-30)):
pods on one worker share the staged guest mount through bind mounts, so they
share one kernel inode and lock domain. Pods on different workers, or two staged
mounts in one guest, have no shared advisory-lock guarantee. Staging therefore
keeps exactly one guest 9p mount per (volume, view) per guest.

## Access modes

| CSI mode | Meaning here | Status |
|---|---|---|
| `SINGLE_NODE_WRITER` / `SINGLE_NODE_MULTI_WRITER` (RWO) | Writers on one worker at a time; pods on that worker share one staged mount and its lock domain | Default (D1) |
| `MULTI_NODE_READER_ONLY` (ROX) | RO views published on several workers, each from its own colocated host | Default (D1); RO is enforced by the host per view ([Volumes.md](Volumes.md)), not by pod intent |
| `MULTI_NODE_MULTI_WRITER` (RWX) | Writers on several workers at once, each through its own colocated host as origin O | Option (D1); refused until the gates below |

RWX across hosts is **independent of the preferred owner**: each worker's host
originates its own writes and A only orders them. It needs no placement change
and no same-owner coupling. It is still refused by default, because
cross-guest cache-domain barriers and distributed same-volume writers belong to
`ov3`/`pv3` ([Deployment tests](../Deployment-tests.md#early-compatibility-gates)),
the guest view-token recall below is unimplemented, and advisory locks do not
span guests. Selecting RWX must state that applications get no cross-worker
lock guarantee.

The same cache gate applies to ROX: a volume may be published in a second
[cache domain](#guest-cache-and-permission-generations) while any domain holds
it RW only once the generation mechanism exists. Until then a ROX publication
is refused while an RW publication of the same UUID is live in another cache
domain, in another guest or in the same one.

## Guest cache and permission generations

Two writers through HomelabFS are ordered and committed by the filesystem, but
that does not make a second cache domain safe.

**Cache domain.** A cache domain is one staged guest 9p mount: one 9p session
from one guest to its colocated host for one (volume, view), with its own
inodes, cached pages, dentries and permissions. A guest holds one cache
domain per staged mount, so it may hold several. Pods on one worker that bind
the same staged mount share its domain; two staged mounts in one guest do not,
even for the same UUID. This follows the design's scoping of the inode domain
to "same-guest same-mount" and its "collateral volume domains in a shared
guest" ([Retained-9p-compatibility.md:144,246](../lab/Retained-9p-compatibility.md#concrete-view-token-and-mmap-protocol)),
and the lock scope in which separate 9p mounts in one guest share nothing
([Platform interfaces](../Platform-interfaces.md#accepted-9p-lock-scope-2026-10-30)).
Ending a guest (crash, stop or fence) ends every cache domain it holds.

A cache domain can serve stale cached pages, dentries and permissions, and
the documented 9p mmap mode includes writeback, so a paused guest that resumes
can write back stale dirty pages
([Platform interfaces](../Platform-interfaces.md#accepted-9p-lock-scope-2026-10-30)).
The host can close its own 9p session but cannot invalidate a paused guest's
kernel cache. HomelabFS must coordinate read coherence and stale-client fencing
itself; this is a filesystem safety requirement, not only an RWO contract.

So every publication is bound to its staged mount's **cache-domain generation**: the
generation-bound view tokens of the
[retained-9p repair design](../lab/Retained-9p-compatibility.md#concrete-view-token-and-mmap-protocol)
and the [bridge 1.1 view leases](Retained-9p-view-leases.md), recalled through
`VIEW_WAIT` and acknowledged STOPPED then DRAINED. Its **permission
generation** is the 9p export session generation, to which bridge 1.0 binds
the guest's UID, GID and groups ([Security](../Security.md#filesystem-and-guest-isolation)).

- A publication record binds both generations. Publication or republication
  under an older generation is refused.
- A conflicting grant (a mutation another domain caches, a permission change,
  an RWO move) completes only after every conflicting domain returned DRAINED
  for the current generation, or that domain was positively ended (fence).
  A missing connection is never an acknowledgement; the closure stays gated.
- A cache domain whose tokens are outstanding cannot receive a new
  publication of that closure until it has acknowledged or been ended.

The token engine (`k04`) and the Linux cache/PTE barriers (`vz3`) are
unimplemented. Until they exist, whatever access mode is selected:

- A UUID is held RW by at most one cache domain, and while it is, no other
  cache domain holds any view of that UUID, in another guest or in the same
  guest. Several RO-only cache domains of one UUID may coexist while no domain
  holds it RW.
- **Several views of one UUID in one guest** therefore publish only if all of
  them are RO. A second view of a UUID that some staged mount in that guest
  holds RW, or an RW view of a UUID that another staged mount in that guest
  holds, is refused with a cache-domain-conflict reason. With the canary
  mapping this refuses P4 (`video-rw` and `video-ro`, same UUID, one pod,
  [Canary-volumes.md:167](../Canary-volumes.md#views-and-complete-placement-constraints)),
  P2 `player-sync` (sync-data RO) in a guest that stages P3 `sync-data` RW, and
  P2 `player-music` or P1 `music-reader` (music RO) in a guest that stages P1
  `music-writer` RW. They wait for `k04`/`vz3`.
- Writable shared mmap stays refused.

Decided 2026-12-13 under the owner's delegation; the owner may override. The
alternative, staging one guest mount per UUID and making views guest bind
mounts of its subtrees, would give one cache domain per UUID per guest. It is
not chosen: a guest bind mount's RO flag is enforced by the guest kernel, but
the canary mapping requires RO "enforced at publication and for every
mutation" ([Canary-volumes.md:158](../Canary-volumes.md#views-and-complete-placement-constraints)).
A single staged mount per UUID carries no view in its requests, so the host
could not tell an RO view's mutation from an RW view's.

## ServingReady at the colocated host

The node service asks only its colocated host. The host answers from the
daemon's per-closure readiness (Alive, RecoveryReady, ServingReady; the
`recovery.Status.Readiness` triple and the `fence.ServingGate`), bound to:

`(volume UUID, view ID, closure authority vector, daemon incarnation, export session generation, guest cache-domain generation)`.

- `NodeStageVolume` and `NodePublishVolume` succeed only while ServingReady
  holds for that exact tuple. Otherwise they return `UNAVAILABLE` with the
  host's reason, and kubelet retries; no partial mount is left behind.
- RecoveryReady alone never publishes. A readiness answer carrying a different
  authority, incarnation, session generation or cache-domain generation is a
  refusal, not a retry hint.
- After publication, losing ServingReady gates I/O at the host
  ([Takeover.md](Takeover.md#restart-phases-and-readiness-mapping-g-05)); the
  node service does not unmount a live pod. It reports an abnormal
  `VolumeCondition` through `NodeGetVolumeStats`.

## Generation-scoped idempotent publish and unpublish (K03)

Every publication carries an identity
`P = (volume UUID, view ID, worker, pod UID, target path, access mode)` and a
**publication generation** `g`, allocated by the host when it durably records
`P`. The record also binds the closure authority, the daemon incarnation, the
9p export session (permission) generation and the guest cache-domain
generation it was published under.

- **Publish.** An identical request for a recorded `P` returns the same `g` and
  mount, with no new effect, while the record's authority, incarnation and both
  generations are current. After any of them changes, the record is stale (see
  below) and an identical request allocates a new `g`. A request for a different `P` with the same target
  path is refused. The record is synced before the bind mount appears.
- **Unpublish.** It names `(P, g)`. It succeeds as a no-op if `g` is already
  retired or older than the current generation for `P`: a stale unpublish never
  revokes a newer valid mount. Kubernetes `NodeUnpublishVolume` carries no
  generation, so the node service reads `g` from its own durable record for
  the target path and sends that.
- **After a transition.** A record whose authority or incarnation is older
  than the installed one is stale. The host neither serves through it nor lets
  it revoke a newer one; it is retired when the newer publication for `P`
  is recorded.
- **Interrupted calls.** Every step persists its intent first, as the v1 step
  rule says ([Takeover.md](Takeover.md#durable-controller-state-and-resumable-steps)).
  A lost reply is resolved by repeating the identical request.

The byte schema of the record and the host-local store are later work
(after D2); this section fixes only the semantics.

## Multi-volume pods (K05, gv3 P2)

The P2 client ([Canary-volumes.md:165](../Canary-volumes.md#views-and-complete-placement-constraints))
needs six views over four UUIDs, with RO views nested over reserved mountpoints
under `/media`. Each view is its own static PV. Kubernetes calls
`NodePublishVolume` once per volume and starts no container until every volume
of the pod is mounted, so:

- A pod starts only when every required view is ServingReady **at its own
  colocated host**. A member that is not ready leaves the pod in
  `ContainerCreating`; no container sees an empty underlying mountpoint.
- Publication never requests ownership, so it cannot deadlock on a transfer.
- Nothing implies a cross-volume transaction or a shared failover epoch.
- Nested mountpoints are reserved directories inside the parent view, created
  by the fixture, mode 0555, owned by root; a missing mountpoint refuses the
  parent's publication with a clear reason.

The same-owner requirement for dependent sets
([Volumes.md:176-185](Volumes.md), the closure A pin in
[Canary-volumes](../Canary-volumes.md#views-and-complete-placement-constraints))
was written for the fixed-owner model. Under all-origin it is a locality
choice, not a publication precondition; D3 decides.

## RWO exclusivity and the old guest

An old pod on a partitioned worker X is two problems. Its staged mount is a
stale cache domain ([cache and permission generations](#guest-cache-and-permission-generations)),
and an application that asked for one writer (RWO) must not get two. Moving an
RWO publication from X to worker Y therefore needs positive proof that X's
publication and cache domain ended. Y's node service asks its colocated host;
that host holds the RWO claim (claim store key open, see below) and finds
the claim held by `(P_X, g_X)`. Then one of two routes must complete:

1. **Cooperative release.** X's host confirms `(P_X, g_X)` retired, its 9p
   export session generation closed, and X's guest returned DRAINED for the
   current cache-domain generation. Closing the host side of the session alone
   is not enough: it cannot invalidate a paused guest's kernel cache. While the
   token engine is unimplemented and G-08 (mounted-domain cooperative close) is
   open, this route covers only guests whose mounts the host saw unmounted
   ([Takeover.md](Takeover.md#rc08-implementation-notes)).
2. **Fence.** Only the HomelabFS recovery controller submits a fence: a form-1
   request (`internal/fencebroker/codec.Request`, `Target{VM, Launch:
   NodeLaunch}`) carries the recovery UUID, serving generations, views and an
   authorization artefact that only it can bind, as eq3 decided. CSI reaches it
   only indirectly: Y's node service calls `RequestExclusion(P_X, g_X)` at its
   colocated host, which hands the request to the HomelabFS controller, and
   then polls `ExclusionStatus`, which returns the FENCE attestation reference
   once the `codec.Verifier`, as a `fence.Verifier`, accepted it for that exact
   launch and view set. An identical request resumes the same broker operation,
   so a retried CSI call never fences twice. **Route 2 has no caller today:**
   `RequestExclusion` is refused until SN19 defines the broker operations and
   D5(b) selects an approved guest-plus-host mechanism (D6).

Until one of them completes, Y's publication returns `UNAVAILABLE` (not
`FAILED_PRECONDITION`) and kubelet keeps retrying. Silence, timeouts and API
deletion never complete it.

**Profile limit.** The only approved mechanism, `native-vm-stop-v1`, targets
only `hfs-test0..2`
([Takeover.md](Takeover.md#approved-isolated-fence-policy-native-vm-stop-v1)).
A Rocky worker guest with its host-side 9p server is the "isolated
guest-plus-host/9p deployment" profile, which stays blocked
([Takeover.md:3414](Takeover.md#profiles-and-reserved-decisions)). So on the
shared f3s hosts only route 1 exists, K02 cannot complete, and a partitioned
RWO publication stays blocked. That is the intended outcome, not a failure to
fix in CSI.

## Host API security (Security.md:75)

The host API follows [Security.md:75](../Security.md#administration-and-etcd):
authenticated service credentials, narrowly scoped to volume publication,
preferably mutual TLS.

- **Identities.** One client certificate per worker node service, whose
  identity names the worker. The controller service has no host API
  credential. No per-pod credential. Workload pods never receive one.
- **Authorization at the host.** A node service may call only its colocated
  host (r0→f0, r1→f1, r2→f2), only for views in the canary allowlist, and only
  `Status`, `Stage`/`Unstage`, `Publish`/`Unpublish`, `ClaimStatus`,
  `RequestExclusion` and `ExclusionStatus` (`RequestExclusion` refused until
  D6 is enabled). It is refused admin, emergency, membership, snapshot,
  recovery and replication operations (SEC06); `RequestExclusion` only asks the
  HomelabFS controller and grants no broker access.
- **Kubernetes side.** The node and controller services each run under their
  own service account with RBAC limited to what the CSI sidecars need (read
  PVs, PVCs, nodes, VolumeAttachments and CSINode; update their own status and
  events). No workload namespace gets access to the driver's secrets; the node
  service's certificate is mounted only into the DaemonSet.
- **Separation.** These credentials are distinct from replication transport,
  etcd and fence broker keys. Replication membership grants no host API
  right, and a host API certificate grants no replication session.
- **Bounds.** Fixed connection cap, per-request deadline and request size cap;
  oversize or malformed requests are refused before decoding (SEC07). Expiry
  fails closed for new requests and never ends a published mount on its own.
- **Events.** Refusals are logged through `internal/secevent` without file
  contents or credentials, and the SEC coverage map in
  [Security.md](../Security.md) gains host-API rows when the API exists.

The transport choice is D2.

## Restart handling (K01–K05)

| Case | Path | Required handling |
|---|---|---|
| K01 pod crash | Container restarts on the same worker | The bind mount stays; any repeated `NodePublishVolume` is idempotent. No host or cluster action |
| K01 Rocky guest crash | All 9p mounts and guest caches in that guest end | The host retires every export session generation of that guest launch. The old guest's view tokens are not acknowledged by its disappearance: they stay outstanding and conflicting grants stay gated until a defined positive end of that launch exists (D5/D6), so on the shared hosts other guests' conflicting work on those closures blocks. On boot the node service stages again under new session and cache-domain generations, only after ServingReady. No promotion: the host daemon is unaffected |
| K01 bhyve process crash | Guest and its lib9p server end together | As the guest crash. The host records the old launch's sessions retired before admitting a new launch |
| K01 FUSE daemon crash on the host | The 9p share loses its FUSE mount | The export must not fall through to the empty directory beneath (K04). The daemon restarts through RECOVERING; the node service reports the volume abnormal; it never remounts silently under a live pod. Pods are restarted to get a fresh staged mount. A host-local crash is not a closure-wide transition unless the restart protocol needs one |
| K02 old pod survives a partition | Two workers, RWO | Only [cooperative release or a fence](#rwo-exclusivity-and-the-old-guest); otherwise blocked |
| K03 repeated, interrupted or stale calls | Any | [Generation rules](#generation-scoped-idempotent-publish-and-unpublish-k03) |
| K04 FUSE or 9p mount removed | Ordinary directory left underneath | Before every stage and publish, the node service checks that the path is a 9p mount of the expected tag and that the host's per-session root identity matches the record; the host checks its export root is the live HomelabFS mount. Mismatch refuses with a clear reason. Mountpoint directories are mode 0555 root-owned and empty, so a fall-through cannot be written by the pod's UID |
| K05 several volumes, uneven readiness | One pod | [Multi-volume rules](#multi-volume-pods-k05-gv3-p2) |

K01–K05 run only on isolated infrastructure under an approved plan
([Deployment tests](../Deployment-tests.md#deployment-and-physical-host-acceptance)).
None runs in the native three-guest matrix.

## Decisions for the owner

Each default below is decided 2026-12-13 under the owner's delegation; the
owner may override. **Owner's answer: pending** for all six.

**D1. Access modes.**
(a) RWO + ROX only; (b) also RWX across hosts; (c) RWO only.
RWX gives the all-origin benefit to applications but has no cross-guest lock or
cache-barrier guarantee before `ov3`/`pv3`. ROX is cheap: RO is enforced at the
host. **Default: (a).** RWX is specified above and stays refused until the
owner selects it and its gates pass.

**D2. Host API transport.**
(a) mTLS over the worker↔host network, worker certificate per node service;
(b) SSH forced command per operation, like the fence broker;
(c) a control channel over virtio (vsock or a dedicated 9p control file).
(a) matches Security.md:75 and supports streaming status, but adds a listener
reachable from the guest. (b) reuses an existing pattern, with per-call
latency and key handling on the guest. (c) has no network listener, but bhyve
vsock support and its identity binding are unproven and (c) widens the 9p
surface. **Default: (a)**, bound to the host's guest-bridge address only, no
WireGuard exposure. Under (a) each node service reaches only its colocated
host; this is why the controller service makes no host API call.

**D3. Same-owner coupling for dependent sets.**
(a) Drop it: publish when every member is ServingReady at the colocated host;
keep A's colocation as an `lz3` placement preference; (b) keep it: publish only
when every member's preferred owner is the colocated host, as
Volumes.md:176-185 says today.
(a) fits all-origin and avoids placement deadlock (K05); reads then come from
a non-owner host, so they depend on the M=A memory path. (b) keeps
reads local but couples publication to placement and reintroduces the
ownership-move this spec removes. **Default: (a).** If chosen, a later task
amends Volumes.md:176-185 and the Canary-volumes placement text; this task
touches neither.

**D4. Is CSI required for the canary?**
(a) No for the Stage 2 baseline (bounded I/O through the real Rocky path
without Kubernetes publication); yes for any K01–K05 profile; (b) yes for every
canary run; (c) defer CSI entirely.
(b) tests the real path earlier but makes the baseline wait on CSI, the host
API and credentials. **Default: (a)**, matching
[Kubernetes integration](../Kubernetes-and-migration.md#canary-acceptance)
("when that profile is selected").

**D5. Fence route for RWO moves on shared hosts.**
(a) Cooperative release only; a partitioned RWO move stays blocked;
(b) also design a guest-plus-host/9p fence mechanism now.
(b) is the only way K02 can complete, but needs a new mechanism UUID,
inventory, approval and evidence (Takeover.md:3414), and possibly stopping
Rocky guests. **Default: (a).**

**D6. Who submits a fence for a CSI move.**
(a) Only the HomelabFS recovery controller; CSI asks through the host API
(`RequestExclusion`) and reads the attestation reference; (b) the CSI
controller holds its own broker principal and builds the request.
(b) is shorter but gives a Kubernetes Deployment broker authority, and it
cannot bind the recovery UUID, serving generations, views and authorization
artefact that the form-1 request needs (`codec/types.go`). (a) keeps one
fencing authority, as eq3 and SN18 assume. **Default: (a).** Under either,
route 2 has no caller until SN19 merges and D5(b) is chosen.

## Open after SN26

- SN19 broker interface names: this spec names the SN18 codec types only and
  binds to the SN19 request/query operations when they merge.
- Host publication record bytes, the host API schema and the RWO claim key in
  [Coordination](Coordination.md) (after D1/D2).
- G-08 mounted-domain close limits route 1 to observed unmounts.
- The view-token engine (`k04`) and Linux cache/PTE barriers (`vz3`) that the
  cache-domain generation depends on.
- `ov3`/`pv3` gates for RWX.
