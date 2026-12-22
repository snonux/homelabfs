# CSI publication for canary volumes

> **What:** The draft CSI publication model for canary volumes over the local
> NFS guest path: roles, access modes, mount, umount and restart rules.
> **When:** Before CSI or Kubernetes publication work. **Sections:** Model;
> Roles; Access modes; Guest cache domains and generations; ServingReady and
> what the export answers; Staging: the NFS mount; Unmounting: bounded retry,
> never forced; Generation-scoped idempotent publish and unpublish (K03);
> Multi-volume pods (K05, gv3 P2); RWO exclusivity and the old guest; and 5
> more. This summary is not normative; the text below decides.

Status: task `ur3`, reworked 2026-12-22 for the [local NFS guest path](../NFS-guest-path.md)
from the 9p draft of 2026-12-13 (`SN26`). **Not in use.** Two parts exist and
nothing calls them: the node's mount library (`internal/nodemount`, task `ua5`)
and the host's [records and claims](#record-bytes-and-claim-steps) (task `qa5`). The choices in
[Decisions](#decisions) are the defaults in force under Paul's standing rule;
he may override each. Nothing here grants an installation, a listener, a
credential, a VM window, a fence enrollment or a lab run. Scope is disposable
canary volumes with synthetic data; production PVs, `/data/nfs/k3svolumes`,
the production NFS server and existing consumers stay unchanged. Use on
shared hosts and canaries waits for the NFS guest gate (`b55`).

## Model

HomelabFS is all-origin ([Preferred owner](Preferred-owner.md)): every admitted
normal origin O can read and write every volume, subject to installed
authority, permissions and readiness. The preferred owner A changes locality,
never the right to originate. CSI therefore **never requests, moves or waits
for ownership**. A pod on worker r*n* uses the HomelabFS daemon on its
colocated FreeBSD host f*n*:

```
pod → bind mount → staged NFSv3 mount (stock Rocky kernel) → host-only network
    → NFS front end in the HomelabFS daemon on f<n> → filesystem service
```

Publication is a local decision at that host, taken only from its
**ServingReady** condition for the exact closure authority and incarnation
([Takeover](Takeover/01-recovery-unit-and-restart.md#restart-phases-and-readiness-mapping-g-05)).

Publication is not fencing and fencing is not publication. A deleted pod, a
NotReady node, a missing heartbeat or a closed TCP connection is never evidence
that the old process, guest or its page cache stopped (K02).

NFSv3 shapes the rest of this document in four ways:

- **It has no session.** A client reconnects at will, and `UMNT` is a no-op in
  our server. The host cannot see from the protocol whether a guest still has
  the volume mounted, nor which mount a call comes from.
- **The guest cache cannot be recalled.** There are no view tokens and no
  drain acknowledgement ([cache domain rule](../NFS-guest-path.md#cache-domain-rule)).
- **The mount is `hard`.** It survives a daemon restart, and a call that gets
  no final answer waits without end. Something must keep answering as long as
  a mount exists.
- **AUTH_SYS trusts the guest.** Whoever reaches the port can claim any uid. More
  than 16 groups are not supported.

## Roles

| Component | Runs | Responsibility | Never |
|---|---|---|---|
| Controller service | One Deployment in the canary namespace | Validates static canary PVs (`volumeHandle` = canonical volume UUID + view ID from the [canary mapping](../Canary-volumes.md)) and volume capabilities against the access modes | Creates or deletes volumes, datasets or exports (no `CreateVolume`); talks to a guest or a host API; holds host API, host admin, replication, etcd or broker credentials; submits or relays a fence |
| Node service | DaemonSet on canary workers, one per Rocky guest | `NodeStageVolume`: one NFS mount per (volume, view) per guest; `NodePublishVolume`: bind mount into the pod target; the [umount rule](#unmounting-bounded-retry-never-forced); asks only the colocated host for readiness, the endpoint and the [RWO claim](#rwo-exclusivity-and-the-old-guest) | Mounts from any other host or the production NFS server; infers readiness from etcd, Kubernetes or a successful `mount`; forces or detaches a mount; loads a kernel module; edits firewall rules |
| Host publication API | Each FreeBSD host f0–f2, beside the HomelabFS daemon | Authorizes the caller and the (worker, volume, view) association; reports per-closure ServingReady; durably records stage and publication generations and RWO claims; opens and closes the view's export; keeps an export answering while a stage record exists | Grants admin, emergency, membership, snapshot or recovery actions; admits calls on a volume the daemon has not marked ServingReady; submits a fence itself |

There is no dynamic provisioning: the canary mapping creates no volumes, and
allocation stays a separate reviewed admin step. The controller advertises no
`PUBLISH_UNPUBLISH_VOLUME`: every publication decision, the RWO claim
included, is taken by the destination worker's node service at its colocated
host. Reasons: the controller can run on any worker, so under D2(a) it could
reach only that worker's host; and it cannot bind the fields of a fence
request (D6).

The `CSIDriver` object therefore sets `attachRequired: false` (there is no
VolumeAttachment), `podInfoOnMount: true` (the pod UID is part of the
publication identity) and `fsGroupPolicy: None` (no recursive `chown` through
the mount). SELinux labelling follows gate G7; until it has passed,
`seLinuxMount` stays off and the driver relabels nothing.

**Lock scope.** With `nolock`, POSIX and flock locks hold between processes on
one staged mount only. Pods on one worker share it through bind mounts, so
they share its locks. Pods on different workers, or on two staged mounts in
one guest, have no shared lock.

## Access modes

| CSI mode | Meaning here | Status |
|---|---|---|
| `SINGLE_NODE_WRITER` / `SINGLE_NODE_MULTI_WRITER` (RWO) | Writers on one worker at a time; pods there share one staged mount and its locks | Default (D1) |
| `MULTI_NODE_READER_ONLY` (ROX) | RO views published on several workers, each from its own colocated host | Default (D1), refused until the daemon serves RO views ([exports](#one-export-per-view)) |
| `MULTI_NODE_MULTI_WRITER` (RWX) | Writers on several workers at once, each through its own colocated host as origin O | Refused (D1) |

Any other mode is refused with `INVALID_ARGUMENT`.

**RWX and all-origin.** Several hosts may write one volume at once; that is the
HomelabFS core's contract and nothing here takes it back. RWX is refused
because of the guest, not the owner: dirty pages of one guest can overwrite
newer data of another, and there is no recall. The NFS plan supports
[one writing guest at a time](../NFS-guest-path.md#what-changes-compared-with-9p).
The records below are keyed by worker and never by owner, so enabling RWX later
would need no placement change and no ownership move. It would need a decision by
Paul and an application contract that says: no file written from two workers,
no locks between workers, stale reads for the time NFS6 (`955`) measured, confirmed between two guests.

**RO beside RW.** The plan allows readers elsewhere "short delays" while one
guest writes. `955` measured about 1 s between two mounts on one host, but
nothing between two guests, so the default (D7) refuses it:
while any staged mount holds a UUID RW, no other staged mount holds any view of
that UUID, in another guest or in the same one. Several RO mounts may
coexist while nothing holds the UUID RW.

## Guest cache domains and generations

**Cache domain.** One staged NFS mount in one guest: its page cache, attribute
and name caches, and locks. Pods that bind the same staged mount share it. Two
staged mounts in one guest count as two domains even for one UUID; whether the
kernel shares a superblock between them is not relied on. Ending the guest
ends all its domains.

What each side can prove:

| Fact | Who proves it | How |
|---|---|---|
| No successful reply leaves under the old authority | Host | The view's front-end `Revoke` returns nil, which is `Quiesced()` ([NFS4](../NFS4-result.md)). `ErrNotClosed`, a timeout or a dead socket is not a close |
| The guest holds no mount of the view | Node service, trusted like the guest kernel | A normal umount returned success, **and** no mount namespace in the guest lists the view's source and port any more (`mountinfo` of every task), **and** `/proc/fs/nfsfs/volumes` has no row for them ([why](#proof-that-a-view-is-gone)) |
| The guest's page cache is empty | Nobody | Outside the guarantee while the mount exists |

<a id="proof-that-a-view-is-gone"></a>**Proof that a view is gone.** Two corrections
from the implementation (`ua5`, 2026-12-22):

- The source alone (`<address>:/`) is the same for every view of one host. The
  port, which `mountinfo` shows as `port=P`, tells them apart. An entry of
  that source without a port counts as a match.
- **A umount can return success while the guest still has data to write.** On
  Linux 6.8 a page dirtied through a mapping after the last close kept the
  NFS superblock alive: no namespace listed the mount, and the WRITE reached
  the server only later. Revoking the export at that point loses the page. So
  the superblock must be gone too. While it is not, the unmount is
  unfinished: `UNAVAILABLE`, reason `superblock-alive`. A new stage of the
  view waits for it as well, because it would share that superblock. Not yet
  seen on Rocky's 5.14 kernel; the check is the same there.

The front-end close is enough for a **HomelabFS authority transition**
([Takeover P6](Takeover/08-rc01-close-and-notes.md#per-domain-close-handshake-p6)):
dirty guest pages arrive later as new WRITE calls under the new authority. It
is not enough to give **another guest** the volume for writing: that needs the
umount above or a [fence](#rwo-exclusivity-and-the-old-guest).

Three values are kept apart, because NFS mounts outlive daemon restarts:

- **Stage generation `s`**: one per staged mount, allocated by the host,
  bound to (volume, view, worker, guest boot ID). It changes only with a new
  mount.
- **Publication generation `g`**: one per pod target, bound to one `s`.
- **Export authority**: the pair (daemon incarnation, front-end epoch), plus
  the closure authority vector. It changes on every daemon restart or
  takeover, without a new mount. The epoch alone is not unique: `nfs-serve`
  starts at 1 in every lifetime.

An NFS call carries none of these. The host cannot tell a call of an old
staged mount from one of a new mount of the same view in the same guest. So
the node service stages a view only after proving, as in the table, that the
guest has no older mount of it.

## ServingReady and what the export answers

The node service asks only its colocated host, which answers from the daemon's
per-closure readiness, bound to
`(volume UUID, view ID, closure authority vector, daemon incarnation, front-end epoch)`.

- `NodeStageVolume` and `NodePublishVolume` succeed only while ServingReady
  holds for that tuple. Otherwise they return `UNAVAILABLE` with the host's
  reason, kubelet retries, and no partial mount is left behind.
- RecoveryReady alone never publishes.
- **A successful `mount` is not readiness.** The server answers NULL and MNT
  while it is not serving. Readiness is asked first, through the host API.
- Losing ServingReady after publication gates I/O at the host. The node
  service does not unmount under a live pod.

What a view's export answers to volume calls:

| State of the view at the host | Answer | Effect in the pod |
|---|---|---|
| Stage record current, for RW the claim held, ServingReady | Served | Normal |
| Recovering, or the stage record or claim not verified yet after a restart | `NFS3ERR_JUKEBOX` | I/O waits, then continues |
| Stage record retired, claim held by another worker, or no stage record at all | `NFS3ERR_IO` | Clear failure; a leftover mount can be unmounted |
| Volume blocked for good | `NFS3ERR_IO` (`FinalRefusal`) | The same; wins over JUKEBOX |

So the **export itself enforces the claim**: under all-origin, X's host is a
valid origin even after the volume moved to Y, and nothing else would stop X's
old mount from writing. After a daemon restart the host re-adopts its durable
stage records, checks each RW claim against the claim store, and only then
admits calls. If the store cannot be reached the answer stays JUKEBOX. No
per-call check of the store is needed, because a claim never moves away from a
running host before that host has revoked the view
([both routes](#rwo-exclusivity-and-the-old-guest)).

**Always answering.** While a stage record exists, the host keeps a server
answering on that view's address and port: the daemon, or a refuse-all one if
the daemon cannot open the volume (`nfs-serve --refuse-all`, task `865`). The
only gap allowed is a daemon restart. Who supervises that is open; the
[NFS7 window plan, §5 and §5a](../lab/NFS7-window-plan.md#5a-the-mount-pin)
shows the need. A Rocky or f3 stop while stage records exist is refused or
drained first by the operator's procedure, never answered by a forced umount.

**Volume health.** `NodeGetVolumeStats` asks the host first and calls `statfs`
only while ServingReady holds, with at most one outstanding `statfs` per
volume, because a hard mount can block it. Otherwise it reports an abnormal
`VolumeCondition` with the host's reason.

## Staging: the NFS mount

### One export per view

Each (volume, view) gets its own listener, one address and port on the
host-only network, with its own front-end authority. The front end enforces
the view: an RO view answers `NFS3ERR_ROFS` to every mutation, and a subtree
view confines lookups (`..` included) and handles to its subtree. The guest's
`ro` mount flag is set too, but is never the enforcement: the canary mapping
requires RO ["at publication and for every mutation"](../Canary-volumes.md#views-and-complete-placement-constraints).

The front end can enforce this since task `oa5` (`internal/nfsfront`:
`Config.View`, `ViewSet`), exactly as follows:

- **RO.** SETATTR, WRITE, CREATE, MKDIR, SYMLINK, MKNOD, REMOVE, RMDIR, RENAME,
  LINK and also COMMIT answer `NFS3ERR_ROFS`, whatever their arguments; ACCESS
  offers no write. A view that is not serving answers JUKEBOX or IO first.
- **Subtree.** The subtree's directory is the export's `/` and its own `..`. A
  handle of an object that is not below it at any moment of the call answers
  `NFS3ERR_STALE`, for uid 0 too; so does `..` of a directory that has left.
  A path that keeps changing during the check answers JUKEBOX. The check needs
  no state from before a restart. A handle from outside costs one search of the
  subtree, on every call. FSSTAT reports the whole volume.
- **Moves during a call.** No RENAME, REMOVE or RMDIR through a view of the same
  `ViewSet` runs between the check of a call and its reply. A change that does
  not come through that `ViewSet` (a FUSE mount or another server on the same
  service, another origin of the volume) can still land there. If it moves the
  object out of the view just then, that one call still reads or changes it
  outside the view; the next one answers STALE.
- **Subtree identity.** The view is bound to the directory's object, not its
  path. The host resolves the canary mapping's path once, at `Stage`; a renamed
  directory stays exported, a deleted one answers STALE.

The daemon does not use it yet: `nfs-serve` has one export, `/`, always the RW
volume root. Until it serves views, the host **refuses every view that is RO
or a subtree** with reason `view-enforcement-missing` (D8). Of the canary mapping only
`music-writer`, `music-state`, `sync-config`, `sync-data` and `video-rw` can
be published then; P2, the P1 reader and the P4 alias cannot.

### Mount options

`vers=3,proto=tcp,port=P,mountport=P,mountproto=tcp,nolock,hard,timeo=600,retrans=2`,
source `<host-only address of f<n>>:/`, plus NFS6's cache options
`actimeo=1,lookupcache=positive` ([result](../NFS6-result.md)). These are cluster configuration, not PV or StorageClass
`mountOptions`: a PV that names mount options is refused, so no PV can ask for
`soft`, `noresvport` or another server. `P` and the address come from the host
API. The guest uses the stock kernel and stock `nfs-utils`; rpcbind and
rpc.statd are not needed.

The mount is made in the guest's root mount namespace, so it does not depend
on the driver pod's lifetime. A driver restart changes no mount. The process
that mounts must be in the guest's root mount and network namespaces and its
initial PID namespace: otherwise `/proc` shows only some of the guest's
mounts and superblocks. The library refuses to start anywhere else.

### Steps of `NodeStageVolume`

1. Ask the host for ServingReady and the view's `Status`. Not ready:
   `UNAVAILABLE`, nothing done.
2. Prove that no older mount of this view exists in the guest, by
   [source, port and superblock](#proof-that-a-view-is-gone). One that
   matches the current stage record in every point of step 5 is reused
   (idempotent). Any other mount of the view goes through the umount rule
   first; if it stays, `UNAVAILABLE`.
3. `Stage` at the host: it durably allocates `s`, takes the claim for that `s`,
   records the stage as complete, grants the front end, and returns address,
   port and the expected root `fileid`. A claim held elsewhere: `UNAVAILABLE`, see
   [RWO exclusivity](#rwo-exclusivity-and-the-old-guest).
4. Sync the node's own record of `s`, then run `mount` as one tracked child. A
   mount attempt can block if serving stops meanwhile. After its deadline the
   call returns `DEADLINE_EXCEEDED`; the child is not killed, and a repeated
   call joins it instead of starting a second one, also after a driver restart
   (the child holds a file lock that the next driver finds). A mount that
   failed, or was refused in step 5 and is gone, may be tried again under
   the same `s`, with corrected parameters from the host.
5. **Verify identity**: filesystem type `nfs`, source, port and options as
   requested, a device number different from the parent's, and a root inode
   number equal to the host's `fileid`. A mismatch is unmounted by the umount
   rule and refused.

`NodePublishVolume` repeats steps 1 and 5 on the staged mount, records the
publication, makes the bind mount, and repeats step 5 on the target before it
returns success. So no container starts on the directory below. Staging
directories are empty, root-owned and mode 0555. That does not stop a pod
running as uid 0, which is why the check on the target, not the mode, is the
guarantee.

### Keeping pods off the port

Pods must not reach any export or the host API. The host admits one client
address and reserved source ports; the guest's filter rules (NFS7) drop pod
traffic to the host-only network. The node service checks before staging that
those rules are present and refuses with `guest-filter-missing` if not. It
never installs them. A pod with `hostNetwork` or privileged rights is outside
this protection, so the canary namespace admits none but the driver.

## Unmounting: bounded retry, never forced

This applies to every umount the node service does: pod targets, staged
mounts, and mounts that failed verification. It is the rule task `ur3`
records from finding NFS1-F1 ([NFS3 result, section 4](../NFS3-result.md#4-nfs1-f1-result-clean-shutdown-and-the-g8-rule)):
after a server restart a normal umount can answer `EBUSY` for a few seconds
(seen: up to 3.4 s).

1. **Only a normal umount.** Never `umount -f` or `-l`, `MNT_FORCE` or
   `MNT_DETACH`, and no library helper that falls back to them. Never kill a
   process to free a mount, and never end a mount namespace with a mount
   inside it.
2. **Only against an answering export.** Before the first attempt the host
   must report that the export serves or answers `NFS3ERR_IO`. While it
   answers JUKEBOX or nothing, the umount of a staged mount could block on
   dirty pages: return `UNAVAILABLE` and try nothing.
3. **Retry window.** If the first attempt answers `EBUSY` and the export
   authority has changed since the mount was made or since the last window
   (the server restarted), retry the same normal umount once a second for at
   most **15 s from that first attempt**. There is one window per mount and
   server restart. It is recorded durably, so neither a kubelet retry nor a
   driver restart opens it again.
4. **No restart, no window.** `EBUSY` without a server restart means that
   something uses the mount: one attempt per CSI call.
5. **After the window**, the call returns `INTERNAL` with reason
   `umount-busy`, the volume is reported abnormal, and mount, records, claim
   and export all stay for inspection. Each later kubelet call makes one
   normal attempt. If one succeeds the unmount is complete, and the overrun
   stays on record.
6. **A umount that does not return** is not killed and not doubled. The call
   returns `DEADLINE_EXCEEDED` after 15 s, and later calls join the running
   attempt.
7. **Record every wait**: volume, view, `s`, number of attempts, seconds from
   the first attempt to success or to giving up, and how the server stopped
   (clean, killed or unknown), in the node's durable record, the log and a
   metric. A wait of 0 is recorded too.

Gate G8 is stricter than this rule and unchanged by it: after a **clean** stop
the first attempt must work. The driver still retries then, because it cannot
always know how the server stopped, but it reports such a wait as a defect
(`umount-retry-after-clean-stop`), and an acceptance run fails on it. The 15 s
allowance in G8 also has two open conditions (`hard` on Rocky 5.14, no data
loss); if they fail, this section changes with G8.

`NodeUnstageVolume` order: normal umount (done already if nothing is mounted), the
[mount-namespace and superblock check](#proof-that-a-view-is-gone), then
`Unstage(s)` at the host, which revokes the front end, waits for nil, retires
`s` and only then releases the claim. The export stops answering last, never
before the umount.

## Generation-scoped idempotent publish and unpublish (K03)

A publication's identity is
`P = (volume UUID, view ID, worker, pod UID, target path, access mode)`. The
host allocates `g` when it durably records `P` under the current `s`.

- **Publish.** An identical request for a recorded `P` under the current `s`
  returns the same `g` and mount, with no new effect. A different `P` with the
  same target path is refused. The record is synced before the bind mount
  appears.
- **Daemon restart or authority transition.** `s` and `g` stay valid, because
  the mount does. The host re-adopts the records under the new export
  authority ([above](#servingready-and-what-the-export-answers)). An
  answer or record update under an older authority than the installed one is
  refused.
- **Guest reboot.** The boot ID differs, so `s` and every `g` under it are
  stale. New calls allocate new ones; the old `s` keeps its obligations (K01).
- **Unpublish** names `(P, g)`, **unstage** names `(volume, view, s)`. Both
  are successful no-ops if that generation is retired or older than the
  current one: a stale call never revokes a newer valid mount. Kubernetes
  passes no generation, so the node service reads it from its own durable
  record for the path. If that record is missing, it asks the host. If
  something is mounted there that neither knows, it refuses and preserves it.
- **Unstage with live publications** of the same `s` is refused.
- **Interrupted calls.** Every step persists its intent first, as the
  [step rule](Takeover/10-v1-controller-and-validation.md#durable-controller-state-and-resumable-steps)
  says. A lost reply is resolved by repeating the identical request.

The host's bytes and step order: [Record bytes](#record-bytes-and-claim-steps). The
node's own records are JSON files, one per target and generation
(`internal/nodemount`, format 1).

## Multi-volume pods (K05, gv3 P2)

The [P2 client](../Canary-volumes.md#views-and-complete-placement-constraints)
needs six views over four UUIDs, with RO views nested over reserved mountpoints
under `/media`. Each view is its own static PV and its own NFS mount.
Kubernetes starts no container until every volume of the pod is published, so:

- A pod starts only when every required view is ServingReady **at its own
  colocated host**. A member that is not ready leaves the pod in
  `ContainerCreating`; no container sees an empty underlying mountpoint.
- Publication never requests ownership, so it cannot deadlock on a transfer.
- **RWO claims can wait on each other.** Two pods that need the same two RWO
  volumes on two workers may each hold one. A call never waits while holding
  a lock or a host resource; it returns `UNAVAILABLE`. The claims are not
  taken away. The pods stay in `ContainerCreating` until one is deleted, and
  its normal unstage releases the claim.
- Nothing implies a cross-volume transaction or a shared failover epoch.
- Nested mountpoints are reserved directories inside the parent view, created
  by the fixture, mode 0555, owned by root, and listed in the parent PV's
  attributes. A missing one refuses the parent's publication.

P2 is blocked today on two counts: it needs RO and subtree views, which the
daemon does not serve yet (D8), and
its `player-music` and `player-sync` read UUIDs that P1 and P3 write (D7).

The same-owner requirement for dependent sets ([Volumes](Volumes.md#proposed-initial-sharing-policy-and-the-five-patterns))
was written for the fixed-owner model. Under all-origin it is a locality
choice, not a publication precondition (D3).

## RWO exclusivity and the old guest

A volume held RW has one **claim**: (volume UUID, worker, `s`), durable at the
holder's host and in a shared claim store with atomic compare-and-set
([key and bytes](Coordination.md#publication-claims-qa5)). To move it from worker X to Y, Y's
node service asks its host, which finds the claim held by X. One of two routes
must complete:

1. **Cooperative release.** X's node service unmounted normally and found no
   mount in any namespace and no superblock of it; X's host revoked the view's front end (nil), retired
   `s` and released the claim. This is ordinary `NodeUnstageVolume`. X's
   guest kernel is trusted for its part, as AUTH_SYS already trusts it. Host-side
   revocation alone is not a release. HomelabFS's own mounted-domain close
   (G-08) stays open and is not claimed here.
2. **Fence.** Only the HomelabFS recovery controller submits a fence, because
   the request carries the recovery UUID, serving generations, views and an
   authorization artefact that only it can bind (`internal/fencebroker/codec`).
   Y's node service calls `RequestExclusion(volume, X, s)` at its host and
   polls `ExclusionStatus`, which returns the attestation reference once the
   verifier accepted it for that exact launch and view set. A fenced guest
   does not stop its host, so the claim moves only when X's host has also
   confirmed the revocation, or the attestation covers X's host too. `s` is
   then retired in the claim store, so X's host refuses it when it re-adopts.
   An identical request resumes the same operation. **Route 2 has no caller today:** `RequestExclusion` is
   refused until D5(b) selects an approved mechanism.

Until one completes, Y's stage returns `UNAVAILABLE` and kubelet keeps
retrying. Silence, timeouts, API deletion and a node's own claim that it
rebooted never complete it.

**Profile limit.** The only approved mechanism, `native-vm-stop-v1`, targets
only `hfs-test0..2`. The broker refuses the shared canary, Rocky and
guest-plus-host [profiles](Takeover/09-v1-authority-and-fence.md#profiles-and-reserved-decisions).
So on the shared f3s hosts only route 1 exists, K02 cannot complete, and a
partitioned RWO publication stays blocked. That is the intended outcome, not a
failure to fix in CSI.

## Record bytes and claim steps

Implemented by task `qa5` in `internal/csirecord`, with defaults and no caller.

**Host record file.** One file `records` in its own directory, at most 1 MiB, holds
all records of one worker: a line `homelabfs.csi-records/1 ` plus the lowercase hex
SHA-256 of the rest, then one canonical JSON object without a final newline. A
reader accepts only the exact bytes the writer makes; unknown, missing, duplicate,
reordered or respelled fields and `null` lists are refused. UUIDs are lowercase
and hyphenated, counters are JSON integers up to 2^64-1.

| Object | Fields in order |
|---|---|
| File | `Format` (1), `Cluster`, `Store` (random ID of this file, made once), `Worker`, `LastStage`, `LastPublication`, `Stages` (ascending by volume, at most one per volume: D7) |
| Stage | `Volume`, `View`, `Boot`, `Generation` (`s`), `State`, `End`, `Authority`, `Publications` (ascending by generation) |
| `Authority` | `Incarnation`, `Epoch`, `Closure` (hex SHA-256 naming the closure authority vector) |
| Publication | `Generation` (`g`), `Pod`, `Target` (clean absolute path, unique in the file), `Mode` |

Format 1 holds RWO stages only; ROX and RWX are refused (D1, D8). Every change
replaces the file: temporary file, file sync, rename, directory sync. After a
failed write the outcome is unknown, so the store refuses every call until it is
opened again, except the listings `Current` and `Stages`, which answer from the
last state known to be durable. Opening writes the file back before trusting it: a
killed process can leave a visible change that is not durable. A missing file is
refused; creating one is a separate setup step.

| Stage state, durable before the next action | Meaning | Next action |
|---|---|---|
| `claiming` | `s` allocated, claim outcome unknown; never returned to a caller, so nothing is mounted | Compare-and-set the claim to `s` |
| `staged` | The claim names `s` | Serve, publish |
| `closing` | `End` decided: `unmounted`, `rebooted`, or `abandoned` (from `claiming`); no publications left | Revoke the front end, wait for nil |
| `releasing` | `s` retired | Release the claim, then remove the record |

- **Generations.** `s` is one above both `LastStage` and the claim's `Highest`,
  as read before the claim is taken. An `s` that `Stage` **returned** for a volume
  is never returned for another stage of it, by any worker, even after a rollback
  of the host's file, as long as the claim store itself is not rolled back. An `s`
  that was only allocated can be in two hosts' records, so (volume, `s`) without
  the worker is not a unique key. Retired generations need no record.
- **Abandoning** rewrites an unchanged claim, because a claim write with a lost
  reply can still commit later. The rewrite makes it lose.
- **Restart.** A stage accepts calls only after readoption under the new export
  authority, which reads the claim. An unreachable store means JUKEBOX; a claim of
  another worker, or one that contradicts the records, `NFS3ERR_IO`. Records stay.
- **Guest reboot.** `rebooted` needs the host's own observation that the old VM
  process ended. The old `s` moves to the claim's `Unproven` list, which keeps every
  other worker out; at 128 entries this worker too. Nothing removes an entry yet:
  that is route 2, which has no approved mechanism (D5).
- **Lost or replaced record file.** The claim also names `Store`, so a new file does
  not hold the old claim; an operator must resolve it. A new file knows no old
  generation: a stale `Unstage` or `Unpublish` can be refused as unknown or
  mismatched, instead of being the no-op of K03.
- **Rolled-back record file.** If the claim still names the file's stage,
  readoption accepts it. Later publications are then missing, their `g` can be
  issued again, and `Unstage` does not see them: only the node's `mountinfo`
  check protects those mounts.
- **Limit for D8.** The claim records RW stages only. RO views need a new claim
  format that shows RO stages to other hosts, or D7 cannot hold between guests.

## Host API security

The host API follows [Security](../Security.md#administration-and-etcd):
authenticated service credentials, narrowly scoped to volume publication,
preferably mutual TLS.

- **Identities.** One client certificate per worker node service, whose
  identity names the worker. The controller service has none. Workload pods
  never receive one.
- **Authorization at the host.** A node service may call only its colocated
  host (r0→f0, r1→f1, r2→f2), only for views in the canary allowlist, and only
  `Status`, `Stage`/`Unstage`, `Publish`/`Unpublish`, `ClaimStatus`,
  `RequestExclusion` and `ExclusionStatus`. It is refused admin, emergency,
  membership, snapshot, recovery and replication operations (SEC06).
- **The API does not protect the export.** NFS calls carry no certificate.
  Reaching the NFS port is what grants data access, hence
  [the port rules](#keeping-pods-off-the-port).
- **Kubernetes side.** Node and controller services each run under their own
  service account, with RBAC limited to what the CSI sidecars need (read PVs,
  PVCs, nodes and CSINode; write events). No workload namespace gets access to
  the driver's secrets; the certificate is mounted only into the DaemonSet.
- **Separation.** These credentials are distinct from replication transport,
  etcd and fence broker keys; none grants the rights of another.
- **Bounds.** Fixed connection cap, per-request deadline and request size cap;
  oversize or malformed requests are refused before decoding (SEC07). Expiry
  fails closed for new requests and never ends a published mount.
- **Events.** Refusals are logged through `internal/secevent` without file
  contents or credentials, and the SEC coverage map in
  [Security](../Security.md) gains host-API rows when the API exists.

## Restart handling (K01–K05)

| Case | What ends | Required handling |
|---|---|---|
| K01 pod crash | The containers | The bind mount stays; repeated calls are idempotent. No host or cluster action |
| K01 driver pod crash | The node service | Mounts stay (root namespace). It reloads its records, compares them with `mountinfo`, and joins or finishes interrupted steps. An umount window is not renewed |
| K01 HomelabFS daemon crash or restart | The server; no mount | The hard mounts wait. The daemon restarts through RECOVERING, answers JUKEBOX, re-adopts the records, then serves. No remount, no pod restart, no promotion. Data answered by `fsync` survives (G3). This rests on G8. If the volume cannot serve again: `NFS3ERR_IO`, and pods are restarted after a normal unmount |
| K01 Rocky guest or bhyve crash | All mounts and caches in that guest; unsynced data is lost, as in any crash | After boot the same worker may stage again under a new boot ID and `s`, once ServingReady and once the host itself sees that the old VM process ended. The daemon is unaffected. The old `s` stays recorded as ended without proof, also after the new one is unstaged, and keeps blocking **another** worker wherever it conflicts (D7, RWO): a reboot claim is not [exclusion](Takeover/04-rc14-rc15-rc04-accept-loss.md#exclusion-after-a-cold-reboot), and no approved proof of the old launch's end exists for Rocky (D5) |
| K02 old pod survives a partition | Nothing | Only [cooperative release or a fence](#rwo-exclusivity-and-the-old-guest); otherwise blocked |
| K03 repeated, interrupted or stale calls | — | [Generation rules](#generation-scoped-idempotent-publish-and-unpublish-k03) |
| K04 NFS mount removed, or daemon stopped | Mount gone: an ordinary directory lies underneath. Daemon stopped: the mount stays and I/O waits | [Identity check](#steps-of-nodestagevolume) before each stage and publish and on the target; mismatch refuses. A bind mount keeps the NFS mount alive even if the staging path is unmounted. Matches gate G10 |
| K05 several volumes, uneven readiness | — | [Multi-volume rules](#multi-volume-pods-k05-gv3-p2) |

K01–K05 run only on isolated infrastructure under a reviewed plan
([Deployment tests](../Deployment-tests.md#deployment-and-physical-host-acceptance)).
None runs in the native three-guest matrix.

## Decisions

D1–D6 were first decided on 2026-12-13 and are restated here for NFS. D7 and D8
are new (2026-12-22). All are defaults taken under Paul's standing rule
(`AGENTS.md`: the safest sensible default, without asking), not his words.

| | Question | Default | Alternatives and why not |
|---|---|---|---|
| D1 | Access modes | RWO and ROX | RWX: [no recall between guests](#access-modes); the plan excludes it. RWO only: ROX costs little more once D8 is built |
| D2 | Host API transport | mTLS on the host-only network, bound to the host's address there, on its own port; no LAN or WireGuard listener | SSH forced command: latency per call, keys in the guest. vsock: bhyve support and identity binding unproven |
| D3 | Same-owner coupling for dependent sets | Dropped: every member ServingReady at the colocated host is enough. Colocating A stays a placement preference | Keeping it brings back the ownership move and a placement deadlock. Volumes and Canary-volumes follow it since `za5` |
| D4 | Is CSI required for the canary? | No for the Stage 2 baseline (bounded I/O through the real Rocky NFS mount); yes for any K01–K05 profile | Always: the baseline would wait for CSI, the host API and credentials |
| D5 | Moving RWO off a worker that does not cooperate | (a) Not possible on shared hosts; stays blocked | (b) Design a guest-plus-host fence: the only way to complete K02, but needs a mechanism, inventory, approval and evidence, and may stop Rocky. (c) Accept host-side revocation as the fence: it proves that X's guest gets no later successful write, but its processes and cached reads go on, and the plan requires a clean unmount or a fence |
| D6 | Who submits a fence for a CSI move | Only the HomelabFS recovery controller; CSI asks through the host API | A broker principal for the CSI controller: gives a Deployment fencing authority, and it cannot bind the request's fields |
| D7 | RO mounts while another mount holds the UUID RW | Refused | Allow with a stated staleness bound: matches the plan; reconsider when D8 is built and the bound is measured between two guests (`955`: about 1 s, on one host) |
| D8 | RO and subtree views | Refused until the daemon serves them with the front end's enforcement (built in `oa5`), one listener per view | Guest `ro` flag and guest bind of a subtree: enforced only by the guest. One export for all views: NFS calls name no view, so the host could not tell an RO view's mutation from an RW view's |

## Open

- Front-end work that this needs and that does not exist: the daemon serving
  a `ViewSet` (D8; one listener and authority per view, with
  `ViewSet.Holds` as the reclamation policy's reference check), a final
  refusal per view rather than per volume, and claim-gated admission.
- A `ViewSet` is fixed when it is built, but `Stage` and `Unstage` open and
  close views. The daemon needs to add and remove one while the others serve.
- A guest that keeps using a handle from outside its subtree makes every such
  call search the subtree. A limit or a short negative cache is worth deciding
  before the daemon serves views.
- The host API, first caller of the records. It must provision each volume's claim.
- A way to remove an unproven stage from a claim after a fence, and to resolve a
  claim that contradicts the host's records.
- A nearly full record file: readoption, and so `Unpublish`, could fail; reserve space in `Publish`.
- **A late page can take about 30 s.** After a umount returned, Linux may leave
  a page dirtied through a mapping to its periodic writeback (measured: 28.8 s
  on 7.3.4). `NodeUnstageVolume` then answers `superblock-alive` and succeeds on
  a later call. Flushing before the umount would shorten this, but can block.
- **Pod stop kills children.** The library never kills a mount or umount
  child, but a container runtime kills every process of a stopped pod. The
  driver's packaging must start it, or its children, outside the pod's cgroup.
- The front end does not report its root `fileid`, which `Stage` must return.
- Retired node records are never deleted; a retention rule is needed before
  long use.
- A revoked view keeps its service references (lookups and cached handles)
  until its next grant or the daemon's exit, because nothing reaches the
  service while it is revoked. `Unstage` needs a way to drop them, or they
  count against the volume's limits and keep unlinked files' space.
- Who keeps a refuse-all server up when the daemon is gone.
- NFS6 (`955`) measured about 1 s of staleness on one host, not between two
  guests; D7 can be reconsidered once that is measured and D8 is built. NFS8 (`b55`): G7
  (SELinux), G8 and G10 on Rocky's kernel.
- A positive proof that an old Rocky launch ended, for K01 and D5.
