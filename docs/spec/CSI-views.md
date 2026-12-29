# CSI views: read-only and subtree

> **What:** What a read-only or subtree view of a volume promises, what the NFS front end
> enforces of it, how the daemon serves a read-only view, and the design for subtree
> views, which nothing serves and which is not to be built as written. **When:** Before work on a view in the front end, the
> host API, the driver or the records, or before a volume is switched to its read-only
> view. **Sections:** What the front end enforces; Read-only views; Several views in one
> daemon; Subtree views: design only; Open. This summary is not normative; the text below decides.

Part of [CSI](CSI.md), whose section "One export per view" it details.

## What the front end enforces

Since task `oa5` (`internal/nfsfront`: `Config.View`, `ViewSet`), exactly as follows:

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
  path. A renamed directory stays exported, a deleted one answers STALE.

## Read-only views

Built by `zb5`, off by default: only [`read_only`](Configuration.md#nfs-csi) in the
`nfs_csi` file turns it on. Without the key the daemon serves the read-write whole volume,
and every byte of the records and of the host API is as before.

**One listener unless `nfs_views` is set.** Without that key the daemon still serves
one view of its volume, as a `ViewSet` of one, and with `read_only` that is the
read-only whole volume. Its listener is always open and answers IO without a stage.
[Several views in one daemon](#several-views-in-one-daemon) keep that exclusive stage.

| Part | What it does |
|---|---|
| Front end | Enforces it, as above. A guest that remounts read-write, or sends calls of its own, still cannot write |
| Backend | Takes "read-only" from the front end itself, not from the configuration, and reports it in `Status` |
| Host API | Stages and publishes the view only as `MULTI_NODE_READER_ONLY`, else `access-mode-refused`. That mode at any other view is `view-enforcement-missing`. A `Status` whose kind differs from the allowlist's is an internal error |
| Records | The stage has `ReadOnly`. All its publications are read-only, and neither changes to the other kind |
| Driver | Compares the PV's mode with `Status` before it asks for anything. Mounts and binds `ro`, also for a pod that did not ask for it |

- **The default claim is exclusive.** For a new disposable volume, set
  `shared_readers: true` in each worker's `nfs_csi` file before first provisioning.
  Every view must set `read_only: true`. Leave `guest_vm` unset. Keep this choice
  for the life of the claim. A stage records the choice. Restore it on reload if it was changed. The supervisor checks the ready line and uses the recorded choice to unstage during refusal. A mismatched
  [claim format](Coordination.md#publication-claims-qa5) refuses admission.
  Up to eight workers can stage independently. A writer cannot join even an
  empty shared claim. This only coordinates publication. It supplies neither
  replication nor proof of freshness between hosts. Use identical disposable
  read-only fixtures. Two workers were
  tried [in VMs](../lab/results/20261229-csi-vms/about.txt); the lab is open (`ya5`).
- **The kind never changes under a stage.** If the key was changed while a stage is
  recorded, the daemon refuses the start, in both directions: a mount that promised
  read-only would become writable, or a writer would lose its data to `ROFS`. The
  supervisor compares `view` and `read_only` with the recorded stage before every start and
  on SIGHUP, names the key that is wrong, and lets a daemon that serves go on.
- **To switch a volume:** unpublish and unstage it everywhere, stop the supervisor (it
  refuses while a stage is recorded), change `view` and `read_only`, and start it. The
  new view needs its own PV and its own line in [`views.json`](CSI-deployment.md). Without
  a stage SIGHUP does not switch the view: that takes a new supervisor.
- **A key changed too early.** The guest gets IO if no daemon serves, for example after a crash of
  the host. Restore the file and send SIGHUP, or start again: the stage is served as before,
  also if the supervisor was itself started with the wrong key. Or unstage: the
  host API beside refuse-all has the recorded view, whatever the file says.
  If the daemon is killed while the key is wrong, there is
  [no restart by itself](../design/Restart-after-kill.md#wait-or-io) either.
- **Mixed versions fail closed.** A driver from before this takes the `Status` of a
  read-only view for malformed and mounts nothing. A daemon from before it refuses the
  key, and a record file with a read-only stage. A new driver treats an old daemon's
  view as read-write.
- **Going back** to an older daemon or an older driver: unstage first, then remove the key.
  An older driver cannot unpublish or unstage a read-only view, because it cannot read its `Status`.
- **"Changes nothing" means files**, their attributes and times. A reader's LOOKUP takes a
  reference, which the service journals, and the space of an object that was already
  unlinked can be freed meanwhile.

Of the [canary mapping](../Canary-volumes.md) this adds the P1 reader and the P4 alias, each
only while its volume has no writer. P2 needs subtrees, and D7 to be decided anew.

## Subtree views: design only

**Do not build it as written.** Its security review found the rule and the table sound, but
not the bound on the cost, and the path under a stage is not decided:
[D1 to D4](#what-the-review-found) come first.

Nothing below is built. The host refuses every subtree view with
`view-enforcement-missing`, also a read-only one, and there is no key for one.

**The rule.** Through a subtree view a guest reads and changes only objects that have a
name below the view's directory at that moment. The guest is not trusted: it can send any
handle and any name, at any time.

| Way out | Why it is closed, or what must close it |
|---|---|
| Names | A name is one component: `/` and NUL are refused. `..` at the view's root is the root, and `..` elsewhere is checked again after it ran. MNT knows only `/` |
| Symbolic links | The server follows none: READLINK returns the text, and the guest resolves it among its own mounts, inside the pod. It can lead out of the mount, never to another object of the volume. Any text may be stored |
| Handles from before | A handle names an object and no view, and is valid for ever. So every call checks every handle. That covers handles from the whole volume's view, from another stage and from before a restart |
| Rename across the border | Through the view both directories are checked, so nothing passes in either direction. Another view can move an object out, which then is STALE, or in, which grants it |
| Hard links | LINK checks the file and the directory, so the view cannot give a name inside to an object outside. A file with a second name outside **is** in the view: its content is shared. Whoever may write the whole volume can grant that, and it is not prevented |
| The directory itself | Moved or renamed, it stays the view. Removed, everything answers STALE until the node unstages. It is never looked up again under a stage |
| A change past the `ViewSet` | The gap above. Only a daemon in which every change of the volume comes through one `ViewSet` may serve a subtree. `nfs-serve` is one: it has no FUSE mount and one origin. **Refuse the key together with any other front end or origin** until the check runs inside the service's own step |
| What still shows | FSSTAT and quota errors tell the volume's use, and `nlink` that another name exists. Accepted |

**Finding the directory.**

1. The path is configuration, never a PV field or a request. It is relative and in
   one spelling: no empty component, `.`, `..`, leading `/` or NUL. Anything else refuses the start.
2. `Stage` resolves it, inside the backend's step and before the claim: each component
   from the volume's root with GETATTR and READDIR as uid 0, which take no reference, as
   the front end's check does. Each must be a directory. A
   symbolic link is refused, not followed. If one is missing the answer is
   `subtree-missing` (`FAILED_PRECONDITION`), and there is no record and no claim.
3. The stage record gets `Subtree`, the object's ID, in the same write that makes the
   stage. Like `ReadOnly` it is written only if set.
4. The front end takes the object only while its authority is revoked and quiesced. It
   then drops what it remembers: edges, replies and references. Only then is the authority
   granted. The view is fixed when the server is made today, so this is new code.
5. After a restart the **recorded** object is served, not what the path names now: the
   guest has the old one mounted. If it is gone the view answers STALE.
6. `Status` reports that the view is confined, from the front end, and the host API compares
   it with the allowlist as for `ReadOnly`. `RootFileID` is the directory's, so the
   driver's check after the mount would find a wrong root.

**The cost of handles from outside** must be bounded first ([Open](#open)). Proposal: only
RENAME and LINK can bring an existing object into a subtree, and both pass the `ViewSet`.
It counts them, and a proven "outside" is remembered with that count and holds while the
count is the same. So a repeated bad handle costs one look. LINK must then take the lock
that RENAME takes. With both locked out nothing that exists can enter during a search, so
"not found" is a proof although others create and write. In addition, one
search at a time for each view. **This does not hold yet: D1 to D3.**

**Several views of one volume in one daemon** are built for whole volumes, off by
default ([below](#several-views-in-one-daemon)). They still take one exclusive stage
(D7): a reader beside a writer stays refused, each worker still takes only one stage. The
subtree slice does not need them.

### What the review found

- **D1. The guest itself resets the bound.** It may rename inside its view, so a RENAME and a
  bad handle in turn cost a full search each time. Do not count calls through the
  confined view: both of their directories were checked, so nothing enters by them. With one view for
  each daemon nothing can enter under a stage at all, and a proven "outside" holds until its end.
- **D2. A large directory can keep STALE away.** One of several pages that changes between two
  pages starts the search again. With CREATE alone running, each of three calls gave JUKEBOX and
  never STALE. Go on after the last name instead, or lock CREATE out for one directory.
- **D3. What is remembered needs a limit.** A guest from an earlier stage of the whole volume
  has as many outside handles as the volume has objects, and each one over the limit costs a
  search again. A search also holds the lock against every RENAME for its whole length, even if only
  one runs at a time.
- **D4. The path under a stage is not decided.** A repeated or resumed `Stage` must return the
  recorded object and not resolve again. A changed path must be refused as a changed kind is, by the
  supervisor too. `Status` must say which object is served, not only that the view is confined.
  The host API beside refuse-all has no front end to ask, so it needs the record.

### Tests before it is served

Each row of the table over the wire, with a guest that ignores its mount; a rename out of the view
and back between two calls and during one; the path replaced by a link or by another directory
before `Stage` and under a stage; a kill after each of the steps 2 to 4; handles of another
stage; the worst RENAME while four callers send bad handles. And from the review:

1. A RENAME inside the view and a bad handle in turn; more outside handles than are remembered.
2. A directory of several pages under steady CREATE.
3. Read-only **and** subtree together.
4. `Stage` repeated and resumed after the path names something else; the path changed, then
   SIGHUP, a kill and a start.
5. Refuse-all with a subtree's stage: `Status`, Unpublish, Unstage.
6. An older daemon and driver with the new record field and `Status`, and the way back.
7. A file with names on both sides: each name removed, also during a call; LINK during a search.
8. A repeated call with the same transaction ID after the view's object has changed.
9. A volume restored from a snapshot in which the recorded object is missing.
10. READDIRPLUS, FSINFO, PATHCONF and ACCESS with outside handles; an object unlinked but in use.

## Several views in one daemon

`zb5` adds an optional [`nfs_views`](Configuration.md#nfs-csi) list to the main daemon
configuration beside `nfs_listen`. Without it the daemon serves just the view named
by `view` in the CSI file. The record format and host API are unchanged.

For example, `"nfs_views": [{"view":"reader","port":24000,"read_only":true}]`
adds one reader. At most seven extra views are allowed. Each needs a unique DNS
label and a distinct port from 1024 through 65535, excluding 2049, the primary port
and the host API port. Omitting `read_only` gives a writer. Null values, duplicate
fields, unknown fields and `guest_vm` with multiple views are refused.

The primary view stays `view` and `read_only` on `nfs_listen`. Each extra view is a
whole volume, with its own port on that address, its own front-end authority and its
own enforcement. The host API lists every configured view. A `Status` of one view
does not report another view's stage.

**One stage of the volume.** Records still hold at most one stage per volume (D7).
Staging a second view is `other-stage`. The unstaged views answer `NFS3ERR_IO`. After
the stage ends, another configured view may stage. A restart readopts the recorded
view on that view's port only. A recorded view that is not configured, or whose
`read_only` changed, refuses the start, as for one view. The host API beside
refuse-all still has the recorded view, so the node can unstage.

The multi-view ready line lists `views` in configuration order, primary first
(port zero stands for `listen`). The supervisor checks all names, kinds and ports.
The `nfs` observation reports the active listener's address, epoch and counters,
or the primary listener when all domains are closed. The connection limit applies
to each port. Refuse-all gets every port from the main configuration even if the
CSI file is lost.

Keep the mapping unchanged until unstage and a supervisor stop. Reload refuses a
remap. A cold start cannot detect a port change because stage records contain the
name and kind only.

A reader never serves beside a writer. Subtrees
and certificates are unchanged.

## Open

- A guest that keeps using a handle from outside its subtree makes every such
  call search the subtree. The search holds the `ViewSet`'s shared lock, so it
  delays every RENAME, REMOVE and RMDIR of the volume, through any view: with 300
  directories and four such callers the worst RENAME took 235 ms, against 16 ms
  when quiet, and it grows with the subtree. While the subtree keeps changing the
  guest also repeats the call without end (JUKEBOX, see Subtree above). This must be
  bounded before the daemon serves a subtree; the proposal above [is not enough](#what-the-review-found).
- Concurrent read-only publication from several workers in the lab (`ya5`; in VMs it passed).
- A read-only view of a volume that somebody writes (D7): the staleness between two
  guests is not measured.
