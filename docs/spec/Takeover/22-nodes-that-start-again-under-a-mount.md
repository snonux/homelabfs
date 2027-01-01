# Ownership, fencing and takeover, part 22: nodes that start again under a mount

> **What:** how the lab mount at C goes on when C, B or all three nodes started again before the
> takeover. **When:** before giving `takeover-start` after a reboot, or changing `mountsHere`.
> **Sections:** 1 the steps of the operator; 2 a call that was under way; 3 refused; tests. The text decides, not this block.

It adds to [the mount over a takeover](../../design/Lab-mount.md#over-a-takeover).

Since 2026-12-31 (`hb5`), with the same key. C alone, B alone or all three nodes reboot, a person gives `takeover-start`, and the
volume and the export at C go on with every confirmed write. The mounts at C go on by themselves: the root and each file keep their
handles. **Until then nothing is served there**: the new daemon runs, its export stays closed, and a hard mount
hangs, without an end if the operator forgets the command. Its log says so at the start, and `status` says `BLOCKED` with the reason.

**The operator:**

1. Have the guest of each node that was down stopped with [a record of the broker](../Fence-store.md#recorded-stop), and start it again under
   its grant. After a power cut of the whole host [the boot of the host](04-rc14-rc15-rc04-accept-loss.md#the-host-boot-route-as-built) is the proof.
   If only the daemon of B or C ended and its guest runs on, leave the guest: [the new daemon closes the one before](21-a-node-that-comes-back.md#a-daemon-that-was-started-again-in-its-guest)
   (until 2026-12-31 this was refused). For A alone nothing is needed either: the takeover stops its guest.
2. Start the daemons of B and C, without `--ordered-formation-dir`.
3. At C give `takeover-start` with the lost node A and the authority, as for [any takeover](19-the-successor.md): with
   `--stops-recorded` if B runs on in its first launch (the guest of C, of A or of both was started again), with `--cold` if B was started again. Write the approvals that the status asks for.
4. C's log says `lab NFS export ready`. Then mount the clients of A at C.

- **A that lives is stopped by the takeover**, with an approval. Its export ends before that, when C goes: every call there gets `NFS3ERR_IO`, and
  once A is stopped a hard mount there hangs. `umount -f` it. What these clients were told is there at C.
- **B alone started again:** B has no export (or [one that stays closed](../../design/Lab-mount-without-C.md)), and the mount at C goes on under A, so nothing is to do while the two serve (not [with transactions](../Transactions/16-the-takeover-of-a-daemon.md), item 11: there all changes wait then). But the next takeover needs `--cold`.
- **A alone started again:** the mount at C waits, and goes on behind the takeover (`--stops-recorded`). A's clients mount at C.
- **Before the volume was open.** A second start of a node *without an authority file* is refused. With the file, but before C's log first said `lab NFS export ready`,
  the node starts, and `takeover-start` names `no-selected-slot`: nothing was ever written, and no takeover will be possible. In both cases a new run with a new
  `control_dir` on every node is what is left; keep the old ones. Once the export was open, a takeover works, also if no client wrote.
- **A second reboot before the takeover** changes nothing but the number of stops to record. One in the middle of an attempt needs a new
  command with `--supersede`. One between the commit and the first write of the successor
  [closes the volume for good](21-a-node-that-comes-back.md#the-cold-start).
- **A reboot of C behind the takeover:** the next pair is C's node and A's, so A has to be [back](21-a-node-that-comes-back.md#the-return) first. C leads then, and clients mount at A.

**A call that was under way when C stopped** was done once or never. What the client is told:

| When C stopped | Then |
| --- | --- |
| In good order, while A led | The true answer; if it takes over 2 s, `NFS3ERR_IO`. The next call waits for the new daemon |
| In good order, while no node led | `NFS3ERR_IO` for a change or sync that waited: nobody knew. The program has to look. A read, or a change that did not leave C, is asked again |
| By a crash or a power cut, or the answer was lost | No answer. A hard mount sends the same call to the new daemon, which does not know what the old one did |

**The last row is not cured.** The list of answered calls is in memory only, as in other NFS servers. What the repeated call gets if the first one was done:

| Call | The client is told |
| --- | --- |
| WRITE, SETATTR without a guard, CREATE that takes an existing file | the same as before. But it takes back what another client changed there since |
| MKDIR, SYMLINK, LINK, exclusive open (a guarded CREATE) | `EEXIST`, though it made the thing itself |
| REMOVE, RMDIR, RENAME | `ENOENT`, though it did it itself. If another client made that name anew since, that one is removed or renamed. A repeated RENAME then also destroys the file that the first one moved: the other one takes its place |

A program that must be sure looks after such an error. *A cure* would keep the number of the call and its answer with the change in the journal.

**Still refused:** `all_origin_nfs_lab_restart`, `all_origin_nfs_lab_large` and `all_origin_replica_resync` beside this key.

Tests: `TestAMountComesBackWithOnlyC` (one and two reboots), `TestAMountComesBackFromAColdStart`, `TestAMountComesBackWithAChangeInDoubt`, `TestAMountGoesOnBesideANewB`,
`TestAMountComesBackInALivingGuest`, `TestASecondLaunchThatPassesForTheFirst`, `TestAStopBeforeAClientWrote`, `TestReviewGuard*`, `TestARepeatedCallMeetsTheNextLaunch`: real daemons and a real etcd in one process,
which stop in good order. A power cut under a Linux client: `TestLabTakeoverMountBackThreeVMs`,
passed 2026-12-31 in emulated VMs: C alone lost its power (`FINISHED` 3m41s after the command, the longest round of the client 330 s), and all three nodes (2m55s, 363 s). Only the daemons of B and C: [part 21](21-a-node-that-comes-back.md#a-daemon-that-was-started-again-in-its-guest).
