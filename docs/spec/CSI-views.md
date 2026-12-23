# CSI views: read-only and subtree

Part of [CSI](CSI.md), whose section "One export per view" it details: what the front
end enforces for a read-only or subtree view, what the daemon serves of it, and the
design for subtrees.

## What the front end enforces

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

## What the daemon serves

The daemon serves one view per volume, the RW volume root, as a `ViewSet` of one.
The allowlist is fixed at start and the view's listener is always open, answering
IO without a stage, so `Stage` and `Unstage` change only the view's authority and
claim source. Until the daemon serves the others, the host **refuses every view that is RO
or a subtree** with reason `view-enforcement-missing` (D8). Of the canary mapping only
`music-writer`, `music-state`, `sync-config`, `sync-data` and `video-rw` can
be published then; P2, the P1 reader and the P4 alias cannot.

## Subtree views: design only

To be written with the read-only slice.

## Open

- A guest that keeps using a handle from outside its subtree makes every such
  call search the subtree. The search holds the `ViewSet`'s shared lock, so it
  delays every RENAME, REMOVE and RMDIR of the volume, through any view: with 300
  directories and four such callers the worst RENAME took 235 ms, against 16 ms
  when quiet, and it grows with the subtree. While the subtree keeps changing the
  guest also repeats the call without end (JUKEBOX, see Subtree above). A limit
  or a short negative cache is worth deciding before the daemon serves views.
