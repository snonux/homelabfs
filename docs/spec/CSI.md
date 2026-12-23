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
from the 9p draft of 2026-12-13 (`SN26`). **Not in use.** The
host side runs in the daemon since task `sa5`, off by default
([`nfs_csi`](Configuration.md#nfs-csi)): the [records and claims](#record-bytes-and-claim-steps)
(`qa5`), the [host API](#host-api-security) (`ra5`) and the backend between them and the
export (`internal/csihost`). Nothing starts the guest side, the command
[`homelabfs-csi`](CSI-deployment.md#state-of-the-command) (`sb5`): the [driver's services](CSI-driver.md)
(`va5`) and the node's mount library (`internal/nodemount`, `ua5`). The choices in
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
| Controller service | One Deployment in the driver's own namespace ([manifests](CSI-deployment.md)) | Validates static canary PVs (`volumeHandle` = canonical volume UUID + view ID from the [canary mapping](../Canary-volumes.md)) and volume capabilities against the access modes | Creates or deletes volumes, datasets or exports (no `CreateVolume`); talks to a guest or a host API; holds host API, host admin, replication, etcd or broker credentials; submits or relays a fence |
| Node service | DaemonSet on canary workers, one per Rocky guest; its pod starts the service as a [unit of the guest](CSI-deployment.md#the-node-service) | `NodeStageVolume`: one NFS mount per (volume, view) per guest; `NodePublishVolume`: bind mount into the pod target; the [umount rule](#unmounting-bounded-retry-never-forced); asks only the colocated host for readiness, the endpoint and the [RWO claim](#rwo-exclusivity-and-the-old-guest) | Mounts from any other host or the production NFS server; infers readiness from etcd, Kubernetes or a successful `mount`; forces or detaches a mount; loads a kernel module; edits firewall rules |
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

ROX and RWX are refused with `FAILED_PRECONDITION`, any other mode with
`INVALID_ARGUMENT` ([all codes](CSI-driver.md#error-codes)).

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
| Stage record current, for RW the claim held, ServingReady, and [no IO before](CSI-records.md#lost-claim-answers) in this daemon's life | Served | Normal |
| Recovering, or the stage record or claim not verified yet after a restart | `NFS3ERR_JUKEBOX` | I/O waits, then continues |
| Stage record retired, claim held by another worker, or no stage record at all | `NFS3ERR_IO` | Clear failure; a leftover mount can be unmounted, but if the claim was lost to another, [only by hand](CSI-records.md#lost-claim-answers) |
| Volume blocked for good | `NFS3ERR_IO` (`FinalRefusal`); a write admitted on a volume blocked by space gets `NFS3ERR_NOSPC` | The same; wins over JUKEBOX |

The front end can answer so since task `pa5` (`internal/nfsfront/claim.go`), and
the daemon does under `nfs_csi`. A lost claim (missing, unreadable, or free and older
than the stage) answers JUKEBOX until an operator acts: IO would drop the guest's
unwritten pages. A free claim that may have passed on [answers IO](CSI-records.md#lost-claim-answers).
If a running host learns that its claim is gone (`Stage`, `ClaimStatus`, `Publish`), it withdraws the export at once. A stage that is not complete or is ending has no
mount to serve and answers IO. Each view has its own claim source, a local
in-memory answer: current, refused, or unknown, which is also the default. A
refused view answers IO even while its authority is revoked, and leaves the
volume's other views serving. To take a view's right away, the host first
changes the source, then revokes the authority, and gives up the claim only
after `Revoke` returned nil. The source alone does not stop a call already
admitted.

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
the daemon exited or cannot open the volume. The only gap allowed is a daemon
restart. The [export supervisor](CSI-supervisor.md) (`nfs-supervise`, `ta5`) does
that; the [NFS7 window plan, §5 and §5a](../lab/NFS7-window-plan.md#5a-the-mount-pin)
shows the need. A Rocky or f3 stop while stage records exist is refused or
drained first by the operator's procedure, never answered by a forced umount.

**Volume health.** `NodeGetVolumeStats` asks the host first and calls `statfs`
only while ServingReady holds, with at most one outstanding `statfs` per
volume, because a hard mount can block it. Otherwise it fails with the host's
reason. `NodeGetVolumeHealth` reports that reason, a blocked `statfs` and a umount
that gave up as the volume's health. (CSI v1.13 removed `VolumeCondition`, which
this section named before, for that call; Kubernetes support for it is alpha.)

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
  subtree, on every call, or up to four while the subtree changes. As long as
  entries anywhere in the subtree keep changing, such a call may answer JUKEBOX
  every time and never STALE, so a hard mount repeats it without end. This fails
  closed. An answer for a handle inside the view rests only on the directories
  of its own path once that path is known; until then, for example after a
  restart, it needs the same search. FSSTAT reports the whole volume.
- **Moves during a call.** No RENAME, REMOVE or RMDIR through a view of the same
  `ViewSet` runs between the check of a call and its reply. A change that does
  not come through that `ViewSet` (a FUSE mount or another server on the same
  service, another origin of the volume) can still land there. If it moves the
  object out of the view just then, that one call still reads or changes it
  outside the view; the next one answers STALE.
- **Subtree identity.** The view is bound to the directory's object, not its
  path. The host resolves the canary mapping's path once, at `Stage`; a renamed
  directory stays exported, a deleted one answers STALE.

The daemon serves one view per volume, the RW volume root, as a `ViewSet` of one.
The allowlist is fixed at start and the view's listener is always open, answering
IO without a stage, so `Stage` and `Unstage` change only the view's authority and
claim source. Until the daemon serves the others, the host **refuses every view that is RO
or a subtree** with reason `view-enforcement-missing` (D8). Of the canary mapping only
`music-writer`, `music-state`, `sync-config`, `sync-data` and `video-rw` can
be published then; P2, the P1 reader and the P4 alias cannot.

### Mount options

`vers=3,proto=tcp,port=P,mountport=P,mountproto=tcp,nolock,hard,timeo=600,retrans=2`,
source `<host-only address of f<n>>:/`, plus NFS6's cache options
`actimeo=1,lookupcache=positive` ([result](../NFS6-result.md)), plus `nosuid,nodev`, which every bind mount
names too: a pod's setuid file or device node must mean nothing in the guest. These are cluster configuration, not
PV or StorageClass `mountOptions`: a PV that names mount options is refused, so no PV can ask
for `soft`, `noresvport` or another server. `P` and the address come from the host API. The
guest uses the stock kernel and stock `nfs-utils`; rpcbind and rpc.statd are not needed.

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
   first; if it stays, `UNAVAILABLE`. The node's own record of a mount of the
   same volume and view counts too, whatever port the host names now. The
   port is not known before step 3. So any mount or superblock of the host's
   address that no record of another view explains blocks staging, also one
   that somebody mounted by hand.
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

Pods must not reach any export or the host API. For both, the host admits one
client address and only reserved source ports (below 1024), which an
unprivileged process on the guest cannot bind; the guest's filter rules (NFS7) drop pod
traffic to the host-only network. The node service checks before staging and publishing that
those rules are present and refuses with `guest-filter-missing` if not
([check](CSI-driver.md#the-guest-filter-check)). It never installs them. A pod with `hostNetwork` or privileged rights is outside
this protection, so the canary namespaces admit none. The driver has its own.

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
   most **15 s from that first attempt**. There is one window per mount and server restart. It is
   recorded durably, so neither a kubelet retry nor a driver restart opens it again. Measured in `xa5`:
   behind the guest's filter rules one attempt on a staged mount takes 10.5 s ([open](#open)).
4. **No restart, no window.** `EBUSY` without a server restart means that
   something uses the mount: one attempt per CSI call.
5. **After the window**, the call returns `INTERNAL` with reason
   `umount-busy`, the volume is reported abnormal, and mount, records, claim
   and export all stay for inspection. Each later kubelet call makes one
   normal attempt. If one succeeds the unmount is complete, and the overrun
   stays on record.
6. **A umount that does not return** is not killed and not doubled. The call
   returns `DEADLINE_EXCEEDED` after 15 s, and later calls join the running
   attempt. An unmount that waits for a running `mount` or for the host (rule 2) is on record first: that generation
   then only ends (`UNAVAILABLE` if asked for). A repeated stage or publish ends it first and gets a new one.
   One that times out behind another call (`call-running`) leaves no record.
7. **Record every wait**: volume, view, `s`, number of attempts, seconds from
   the first attempt to the end of the umount (the target is free) or to
   giving up, and how the server stopped (clean, killed or unknown), in the
   node's durable record, the log and a metric. A wait of 0 is recorded too.
   The 15 s of rule 3 and gate G8 mean this end of the umount. When the
   [superblock was gone](#proof-that-a-view-is-gone) is recorded apart from it:
   the unmount succeeds only then, but a late page is not an overrun. Without a
   defect, three cases are inconclusive for G8, neither pass nor failure: an overrun
   marked unproven (a pause, an unseen end, no busy answer from 15 s on), an unconfirmed
   attempt (the driver died before it could say that its umount started), and a wait
   that ended as `superseded` or `ended-with-reboot`. An overrun or a defect is
   reported when the umount or its wait ends, or by the next driver.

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
  returns the same `g` and mount; the host only
  [moves the authority](CSI-host-api.md). A different `P` with the
  same target path is refused. The record is synced before the bind mount
  appears.
- **Daemon restart or authority transition.** `s` and `g` stay valid, because
  the mount does. The host re-adopts the records under the new export
  authority ([above](#servingready-and-what-the-export-answers)). An
  answer or record update under an older authority than the installed one is
  refused.
- **Guest reboot.** The boot ID differs, so `s` and every `g` under it are
  stale. New calls allocate new ones; the old `s` keeps its obligations (K01).
  The new boot cannot end the old `s` or its `g`: a reboot is not an umount.
- **Unpublish** names `(P, g)`, **unstage** names `(volume, view, s)`, both with
  the caller's boot ID, which must be that of `s` while `s` is current. Both
  are successful no-ops if that generation is retired or older than the
  current one: a stale call never revokes a newer valid mount. Kubernetes
  passes no generation, so the node service reads it from its own durable
  record for the path. If that record is missing, it asks the host. If
  something is mounted there that neither knows, it refuses and preserves it.
- **Unstage with live publications** of the same `s` is refused.
- **Interrupted calls.** Every step persists its intent first, as the
  [step rule](Takeover/10-v1-controller-and-validation.md#durable-controller-state-and-resumable-steps)
  says. A lost reply is resolved by repeating the request under the
  authority that `Status` reports.

The host's bytes and step order: [Record bytes](#record-bytes-and-claim-steps). The
node's own records are JSON files, one per target and generation
(`internal/nodemount`, format 1).

## Multi-volume pods (K05, gv3 P2)

The [P2 client](../Canary-volumes.md#views-and-complete-placement-constraints)
needs six views over four UUIDs, with RO views nested over reserved mountpoints
under `/media`. Each view is its own static PV and its own NFS mount.
Kubernetes starts no container until every volume of the pod is published, so:
- A pod starts only when every required view is ServingReady **at its own colocated host**. A member that is
  not ready leaves the pod in `ContainerCreating`; no container sees an empty underlying mountpoint.
- Publication never requests ownership, so it cannot deadlock on a transfer.
- **RWO claims can wait on each other.** Two pods that need the same two RWO volumes on two workers may each hold
  one. A call never waits while holding a lock or a host resource; it returns `UNAVAILABLE`. The claims are not taken
  away. The pods stay in `ContainerCreating` until one is deleted, and its normal unstage releases the claim.
- Nothing implies a cross-volume transaction or a shared failover epoch.
- Nested mountpoints are reserved directories inside the parent view, created by the fixture, mode 0555, owned by root,
  and listed in the parent PV's attributes. A missing one refuses the parent's publication. Not built: the driver
  refuses every PV attribute.

**A driver that knows several host APIs (`lc5`, off by default).** A daemon serves one volume and has its own host API.
In place of `--host-api`, `homelabfs-csi node` takes a list with one API for each volume ([form](CSI-deployment.md#several-volumes-on-one-worker)):
- **The volume alone chooses the API.** One not in the list is `NOT_FOUND` (`view-not-allowed`), and no API is asked.
  A volume or API that is there twice stops the start: nothing is guessed.
- **Each API is checked by itself**: its own credentials, without a fallback, and exports only at its own address. All
  are at the host's one address, for which every new mount checks the guest's filter.
- **Silence belongs to one API.** Its volume's calls fail. A call for another volume can lose the 5 s of one
  [later look](CSI-driver.md#interrupted-calls) at it, at most once a minute.

With one `--host-api` nothing changes: a second volume is `NOT_FOUND`, so no pod can have two. P2 also needs RO and subtree
views, which the daemon does not serve yet (D8), and its `player-music` and `player-sync` read UUIDs that P1 and P3 write (D7).
Dependent sets need no common owner ([Volumes](Volumes.md#proposed-initial-sharing-policy-and-the-five-patterns)). Under
all-origin, colocating their preferred owners is a locality choice, not a publication precondition (D3).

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

How a host stores its stage records, how it takes and gives up a volume's RWO
claim, and in which order: [CSI records and claims](CSI-records.md) (task `qa5`,
`internal/csirecord`). The claim's bytes: [Coordination](Coordination.md).

## Host API security

The one server through which a node service asks its colocated host to stage and
publish: mutual TLS, one worker per host, a view allowlist, exactly eight
operations, fixed bounds and security events. What it checks and answers, and
what the node service must do: [CSI host publication API](CSI-host-api.md) (task
`ra5`, `internal/csihostapi`).

## Restart handling (K01–K05)

| Case | What ends | Required handling |
|---|---|---|
| K01 pod crash | The containers | The bind mount stays; repeated calls are idempotent. No host or cluster action |
| K01 driver pod crash | The node service | Mounts stay (root namespace). It reloads its records, compares them with `mountinfo`, and joins or finishes interrupted steps. An umount window is not renewed |
| K01 HomelabFS daemon crash | The server; no mount | The [supervisor](CSI-supervisor.md) answers `NFS3ERR_IO` until an operator brings the daemon back (SIGHUP). The guest drops unwritten pages and reports the error; data answered by `fsync` survives (G3). Then as for a planned restart. Until then no host API answers: stage, publish and unpublish are `UNAVAILABLE`, and nothing is unmounted. If the daemon cannot come back, pods stay in `Terminating` ([open](CSI-supervisor.md#open)); one that is back but refuses lets them end by a normal unmount |
| K01 HomelabFS planned daemon restart | The server; no mount | The hard mounts wait and get no `NFS3ERR_IO`. The daemon restarts through RECOVERING, answers JUKEBOX, re-adopts the records, then serves. No remount, no pod restart, no promotion. This rests on G8 |
| K01 Rocky guest or bhyve crash | All mounts and caches in that guest; unsynced data is lost, as in any crash | After boot the same worker may stage again under a new boot ID and `s`, once ServingReady and once the host itself sees that the old VM process ended. The daemon is unaffected. The old `s` stays recorded as ended without proof, also after the new one is unstaged, and keeps blocking **another** worker wherever it conflicts (D7, RWO): a reboot claim is not [exclusion](Takeover/04-rc14-rc15-rc04-accept-loss.md#exclusion-after-a-cold-reboot), and no approved proof of the old launch's end exists for Rocky (D5) |
| K02 old pod survives a partition | Nothing | Only [cooperative release or a fence](#rwo-exclusivity-and-the-old-guest); otherwise blocked |
| K03 repeated, interrupted or stale calls | — | [Generation rules](#generation-scoped-idempotent-publish-and-unpublish-k03) |
| K04 NFS mount removed, or daemon stopped | Mount gone: an ordinary directory lies underneath. Daemon paused or hanging: the mount stays and I/O waits. Daemon gone: K01, I/O fails | [Identity check](#steps-of-nodestagevolume) before each stage and publish and on the target; mismatch refuses (`mount-gone`, `stacked-mounts`). The way back is a normal unpublish of every pod, unstage and stage. A bind mount keeps the NFS mount alive even if the staging path is unmounted. Matches gate G10 |
| K05 several volumes, uneven readiness | — | [Multi-volume rules](#multi-volume-pods-k05-gv3-p2) |

K01–K05 run on hosts only on isolated infrastructure under a reviewed plan
([Deployment tests](../Deployment-tests.md#deployment-and-physical-host-acceptance)), not in the native three-guest matrix.
Off the lab, `tools/integration/csi-nfs.sh` runs all but the guest's reboot on one machine ([how](../Test-automation.md#local-nfs-runs-task-665)). It does not show: a cut link between worker and host (K02 kills the processes instead), a retry window that a driver restart does not renew, and a wait on a *hard* mount, except with `HFS_CSI_HARD=1` in a VM.

## Decisions

D1–D6 were first decided on 2026-12-13 and are restated here for NFS. D7 and D8
are new (2026-12-22). All are defaults taken under Paul's standing rule
(`AGENTS.md`: the safest sensible default, without asking), not his words.

| | Question | Default | Alternatives and why not |
|---|---|---|---|
| D1 | Access modes | RWO and ROX | RWX: [no recall between guests](#access-modes); the plan excludes it. RWO only: ROX costs little more once D8 is built |
| D2 | Host API transport | mTLS on the host-only network, bound to the host's address there, on its own port; no LAN or WireGuard listener | SSH forced command: latency per call, keys in the guest. vsock: bhyve support and identity binding unproven |
| D3 | Same-owner coupling for dependent sets | Dropped: every member ServingReady at the colocated host is enough. Colocating A stays a placement preference | Keeping it brings back the ownership move and a placement deadlock. Volumes and Canary-volumes follow it since `za5`, Canary-patterns since `0b5` |
| D4 | Is CSI required for the canary? | No for the Stage 2 baseline (bounded I/O through the real Rocky NFS mount); yes for any K01–K05 profile | Always: the baseline would wait for CSI, the host API and credentials |
| D5 | Moving RWO off a worker that does not cooperate | (a) Not possible on shared hosts; stays blocked | (b) Design a guest-plus-host fence: the only way to complete K02, but needs a mechanism, inventory, approval and evidence, and may stop Rocky. (c) Accept host-side revocation as the fence: it proves that X's guest gets no later successful write, but its processes and cached reads go on, and the plan requires a clean unmount or a fence |
| D6 | Who submits a fence for a CSI move | Only the HomelabFS recovery controller; CSI asks through the host API | A broker principal for the CSI controller: gives a Deployment fencing authority, and it cannot bind the request's fields |
| D7 | RO mounts while another mount holds the UUID RW | Refused | Allow with a stated staleness bound: matches the plan; reconsider when D8 is built and the bound is measured between two guests (`955`: about 1 s, on one host) |
| D8 | RO and subtree views | Refused until the daemon serves them with the front end's enforcement (built in `oa5`), one listener per view | Guest `ro` flag and guest bind of a subtree: enforced only by the guest. One export for all views: NFS calls name no view, so the host could not tell an RO view's mutation from an RW view's |

## Open

- RO and subtree views in the daemon (D8): several views per volume in one
  `ViewSet`, the subtree's path resolved at `Stage`, and a claim and record
  format that holds them.
- A guest that keeps using a handle from outside its subtree makes every such
  call search the subtree. The search holds the `ViewSet`'s shared lock, so it
  delays every RENAME, REMOVE and RMDIR of the volume, through any view: with 300
  directories and four such callers the worst RENAME took 235 ms, against 16 ms
  when quiet, and it grows with the subtree. While the subtree keeps changing the
  guest also repeats the call without end (JUKEBOX, see Subtree above). A limit
  or a short negative cache is worth deciding before the daemon serves views.
- [Provisioning a claim](CSI-records.md#provisioning-a-claim-yb5) has a command;
  restoring a lost one has none. Certificates are files that a daemon restart rereads;
  who issues and renews them is open.
- One daemon serves one volume, so each volume has its own API port and records. D7 between two
  volumes does not arise. A driver can [know several APIs](#multi-volume-pods-k05-gv3-p2) (`lc5`).
- **A slow umount.** `umount.nfs` first asks the server's portmapper (TCP 111, unreserved source port). The filter rules drop
  that, so it waits 10 s before the umount itself (a pod's bind mount: 0.3 to 1.2 s in all). A retry window holds only the start of a second attempt: from about 11.5 s to 22 s. So after a server restart every `EBUSY` on a staged mount ends as an overrun, a harmless one too, which matters for G8. `umount -i` skips the helper (0.14 s). Not changed yet.
- The [supervisor's open points](CSI-supervisor.md#open): no host API while it refuses,
  and a daemon that hangs is not detected.
- A privileged process on the guest without a certificate can keep the 4
  handshake places busy and so delay new connections, not open ones. A pod's port
  can become a reserved one through source NAT, so the guest's filter rules stay the protection.
- **The [observer of the guest's VM process](CSI-records.md#the-guests-vm-process-xb5)**
  has never run on FreeBSD, and its key `guest_vm` is refused at the start until task `cc5` is done. The backend ends an old boot's stage
  when it saw that process end, also for a `Stage` that was still running then, and
  finishes an `Unstage` that was already recorded (tested). Without `guest_vm`, a guest
  reboot blocks the volume, for its own worker too, until an operator acts.
- Decided in `sa5`: a panic in a backend call stops publication until the daemon
  restarts, not the daemon: ending it would stop the data path of running pods.
  A failed record store does the same; in both cases the export keeps its state.
- A way to remove an unproven stage from a claim after a fence, and to resolve a
  claim that contradicts the host's records.
- A nearly full record file: readoption, and so `Unpublish`, could fail; reserve space in `Publish`.
- **A late page can take about 30 s.** After a umount returned, Linux may leave
  a page dirtied through a mapping to its periodic writeback (measured: 28.8 s
  on 7.3.4). `NodeUnstageVolume` then answers `superblock-alive` and succeeds on
  a later call. Flushing before the umount would shorten this, but can block.
- **Pod stop kills children.** A container runtime kills every process of a stopped
  pod, mount children too. So the driver runs [outside the pod's cgroup](CSI-deployment.md#the-node-service): designed, not tried on Rocky.
- Retired node records are never deleted; a retention rule is needed before
  long use.
- For the driver: the [image](CSI-deployment.md#what-the-command-must-provide) that the
  manifests name.
- NFS6 (`955`) measured about 1 s of staleness on one host, not between two
  guests; D7 can be reconsidered once that is measured and D8 is built. NFS8 (`b55`): G7
  (SELinux), G8 and G10 on Rocky's kernel.
- A positive proof that an old Rocky launch ended, for K01 and D5.
