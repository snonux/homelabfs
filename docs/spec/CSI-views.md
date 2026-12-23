# CSI views: read-only and subtree

> **What:** What a read-only or subtree view of a volume promises, what the NFS front end
> enforces of it, how the daemon serves a read-only view, and the design for subtree
> views, which nothing serves. **When:** Before work on a view in the front end, the
> host API, the driver or the records, or before a volume is switched to its read-only
> view. **Sections:** What the front end enforces; Read-only views; Subtree views: design
> only; Open. This summary is not normative; the text below decides.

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

**One view at a time.** The daemon still serves one view of its volume, as a `ViewSet`
of one, and with the key that is the read-only whole volume. No more is needed while D7
forbids a reader beside a writer. Its listener is always open and answers IO without a stage.

| Part | What it does |
|---|---|
| Front end | Enforces it, as above. A guest that remounts read-write, or sends calls of its own, still cannot write |
| Backend | Takes "read-only" from the front end itself, not from the configuration, and reports it in `Status` |
| Host API | Stages and publishes the view only as `MULTI_NODE_READER_ONLY`, else `access-mode-refused`. That mode at any other view is `view-enforcement-missing`. A `Status` whose kind differs from the allowlist's is an internal error |
| Records | The stage has `ReadOnly`. All its publications are read-only, and neither changes to the other kind |
| Driver | Compares the PV's mode with `Status` before it asks for anything. Mounts and binds `ro`, also for a pod that did not ask for it |

- **The claim is a writer's.** A read-only stage takes the volume's one exclusive claim. So
  no writer stages beside a reader or the other way round, on any worker (D7), and a second
  worker's stage waits with `claim-held`. **ROX on several workers is not built**, although
  the mode's name says so. It needs a claim format in which several workers hold a volume
  as readers, and a host that has the volume there.
- **The kind never changes under a stage.** If the key was changed while a stage is
  recorded, the daemon refuses the start, in both directions: a mount that promised
  read-only would become writable, or a writer would lose its data to `ROFS`. For the
  supervisor the key is part of the export's identity, so SIGHUP refuses it and the daemon
  that serves goes on.
- **To switch a volume:** unpublish and unstage it everywhere, stop the supervisor (it
  refuses while a stage is recorded), change `view` and `read_only`, and start it. The
  new view needs its own PV and its own line in [`views.json`](CSI-deployment.md). A
  change made too early is undone by restoring the file. If the supervisor was itself
  started with the wrong key it has to be started again too, and the guest gets IO until then.
- **Mixed versions fail closed.** A driver from before this takes the `Status` of a
  read-only view for malformed and mounts nothing. A daemon from before it refuses the
  key, and a record file with a read-only stage. A new driver treats an old daemon's
  view as read-write.
- **Going back** to an older daemon: unstage first, then remove the key.

Of the [canary mapping](../Canary-volumes.md) this adds the P1 reader and the P4 alias, each
only while its volume has no writer. P2 needs subtrees, and D7 to be decided anew.

## Subtree views: design only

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
"not found" is a proof although others create and write, and STALE no longer waits for the
subtree to be quiet. In addition, one search at a time for each view.

**Several views of one volume in one daemon** stay refused under D7, except readers beside
readers. They would need a listener, an authority and a stage for each view, records with
more than one stage for a volume, and the claim format above. The subtree slice does
not need them: like the read-only one, it has one view.

**Tests before it is served:** each row of the table over the wire, with a guest that ignores
its mount; a rename out of the view and back between two calls and during one; the
path replaced by a link or by another directory before `Stage` and under a stage; a kill
after each of the steps 2 to 4; handles of another stage; the worst RENAME while four
callers send bad handles.

## Open

- A guest that keeps using a handle from outside its subtree makes every such
  call search the subtree. The search holds the `ViewSet`'s shared lock, so it
  delays every RENAME, REMOVE and RMDIR of the volume, through any view: with 300
  directories and four such callers the worst RENAME took 235 ms, against 16 ms
  when quiet, and it grows with the subtree. While the subtree keeps changing the
  guest also repeats the call without end (JUKEBOX, see Subtree above). This must be
  bounded before the daemon serves a subtree; the proposal above is not tried.
- Readers on several workers: the claim format.
- A read-only view of a volume that somebody writes (D7): the staleness between two
  guests is not measured.
