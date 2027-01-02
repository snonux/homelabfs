# The shared volume on a kernel NFS client (lab mount)

Built 2026-12-27 for task `9d5`, off by default, for disposable data only. A stock
Rocky kernel mounts one volume of three nodes at A and at C, in VMs. Never on the lab.
Node C can come back with its data (once since 2026-12-29, again and again since 2026-12-30, also on a volume that goes on) ([below](#node-c-comes-back)).

It extends [M1](Core-client-io.md#m1-for-one-disposable-volume), whose export takes
only the project's own test client.

> **What:** how two guests mount one shared volume with a kernel NFS client, and how a node's own
> copy of it is rebuilt and compared. **When:** before work on the lab mount or on the check of the
> replicas (L08). **Sections:** switch it on, how a call travels, durability, doubt, a larger volume, a volume that goes on, node C comes back, over a takeover, what a node says of its export, what a client sees,
> file handles, limits; the view of a replica at one slot, also behind a takeover; inspect a replica.

## Switch it on

Set `all_origin_nfs_lab_mount` beside the three keys of `all_origin_nfs_lab`, on all
three nodes or on none. Everything the lab key demands stays: a new empty volume,
one client address ([or two](#two-guests)), a node that ran before does not start again. The log says
`lab NFS export ready` on A and C. The mount options of the test:

```
vers=3,proto=tcp,port=PORT,mountport=PORT,mountproto=tcp,nolock,hard,timeo=600,retrans=2,noac,lookupcache=none
```

A client can also take [the profile of a guest](../NFS6-result.md#2-chosen-profile), `actimeo=1,lookupcache=positive`:
faster, and [up to about a second old](#with-an-attribute-cache).

`tools/cloud/three-nodes.sh` runs it (`TestLabMountThreeVMs`, `TestLabMountGoesOnThreeVMs`, `TestLabMountCachedThreeVMs`, `TestLabRestartThreeVMs`, `TestLabRestartUnderLoadThreeVMs`,
`TestLabRestartGoesOnThreeVMs`, and
`TestSnapshotThreeVMs` with snapshots).

## How a call travels

- **C** runs the ordinary NFS front end (`internal/nfsfront`) over
  `normalnode.LabMount`, which hands every call to C's client path. A permits, orders
  and publishes, as for M1.
- **A** answers MOUNT and NULL itself. It sends each NFS call as one whole record to C
  over their READY session (feature 67, wire tags 4 and 5) and hands C's answer on.
- **B** does not listen. It may stop; both mounts go on. With `all_origin_nfs_lab_partner` it serves too, and A's calls go to it [while C is gone](Lab-mount-without-C.md).
- C changes the mode of the root once at the start, to 0755. Before a first published
  change A can name no cut, and then not even GETATTR has an answer.
- The daemons keep no read cache. Each READ and GETATTR asks A for its newest cut.
- There is no receipt of the client as in M1: a kernel sends none.

## Durability

WRITE and COMMIT answer after a barrier: the change is on C's disk and in A's memory.
One barrier runs at a time, and one that started after the last change serves every
waiting call. So there are never more barriers than changes.

## Doubt ends the run

These end the export at both ends for good: a change whose outcome is unknown, a failed
barrier, a lost A-C session, C that cannot listen, and a call from A that has no answer
after 30 s. From then on every call gets `NFS3ERR_IO`. It is never an endless
JUKEBOX, because a hard mount would hang on that. Nothing is sent twice.

With `all_origin_nfs_lab_restart` a lost session ends only C's export, and the run goes
on when C comes back. The call that was under way gets `NFS3ERR_IO` all the same.

With `all_origin_nfs_lab_takeover` a lost session ends nothing at C: [over a takeover](#over-a-takeover).

## A larger volume

The key `all_origin_nfs_lab_large`, off by default, on all three nodes or on none, gives the
volume 512 KiB instead of 64 and room for 255 changes instead of 63. It needs
`all_origin_nfs_lab_mount` and excludes the snapshot barrier and the
takeover, whose bounds nobody has compared with it. Since 2026-12-30 it goes with [C's return](#node-c-comes-back):
the seal and the reports name each change of the run, 255 at most, in one message of up to 1 MiB. `authority-first` refuses nodes of which only some have it; so
the file of `authority-first-identity` has a field for it, and all three files must come from
one version of the program. Nobody compares the key again later, for instance in `authority-install`. If the nodes then differ, the
smaller limit of A and C ends the writes with `NFS3ERR_NOSPC`, and a node without the key refuses to inspect
a slot beyond its own limit. The smoke check L06 needs this room.

- **What sets the limit.** Constants of the daemon (`serveViewLimits`, `largeViewLimits`). A keeps
  a version and a claim of every change until the run ends, unless it [retires](#a-volume-that-goes-on).
  The bounds on versions (`logicalview.Limits`, at most 256) and on barriers follow.
- **What it costs.** A's view reserves 172 MiB of its budget, and 649 MiB for its recovery; a node that
  inspects its replica reserves the same once more, in a budget of its own. That is accounting: three daemons in one process with 255 changes and 385 KiB had 300 MiB
  of heap together. A change took no longer at the end than at the start; `replica-inspect` of slot 255 takes
  some seconds.

## A volume that goes on

Since 2026-12-30 the mount goes with `all_origin_checkpoints` and `all_origin_retirement`, off by
default. The limit of 63 or 255 changes is then one on the changes since the last checkpoint, and no
longer one on the life of the volume. `all_origin_nameless_end` may be on too, so that removed files give their
space back; set it on all three nodes or on none.

- **What goes, and when.** A change goes as [without the mount](Core-client-retirement.md): once a checkpoint
  on A's own disk holds it. New is that a sync goes too. C's origin forgets one that A attested or
  refused, before its next operation. A lets one go once A's own copy of C's stream has its frame
  (`releaseSyncs`), and its frame with those of the slots below a checkpoint (`framedSlot`). A sync
  without an answer stays at C, and one that A's copy lacks stays at A.
- **Nothing is deleted from a disk.** The journals and the checkpoints of all nodes only grow.
- **Why the syncs do not end the run.** C sends one only behind a change that no earlier one covers. While
  A holds a sync its copy lacks it, so A keeps the changes behind it as well. Only changes that were in C's queue before the
  oldest held sync may be gone. A has room for a sync of each change in the view and for 128 more, so a full view refuses the change first (`keptSyncs`).
- **A full view.** A change waits up to 5 s for room, then the client is told to come again
  (`NFS3ERR_JUKEBOX`) and does so by itself. A checkpoint starts within a second once 32 changes have none, so a
  client that writes one change after the other hardly meets it. After a checkpoint that failed, or
  that takes over 30 s, the answer is `NFS3ERR_NOSPC` at once, [as without the mount](Core-client-release.md#the-frames-go-and-a-full-view-says-later-6c5e),
  until one succeeds. A program sees that as a full disk, and what it saved before is safe.
- **When it ends all the same,** for good, with `NFS3ERR_NOSPC`. First when A's own stream has 256 MiB: a checkpoint reads all of it
  and takes no more. A synced change of 4 KiB leaves 14 KB there and one of 12,000 bytes 30 KB (measured 2026-12-30), so that is
  about 18,900 or 8,900 changes. Else after 32,768 changes or files ever made ([ledger](Core-client-ledger.md)), or when A's
  disk has [no room for a checkpoint](../spec/Configuration.md#what-a-full-disk-does). A checkpoint also takes longer the longer that stream is.
- **B may be away,** once A has a copy of its stream. Before that no checkpoint is made.
- **What it costs.** With the larger volume A reserves 73 MiB more, and 20 MiB more for its recovery. Three daemons in one process went up and down between 80 and 126 MiB of heap
  from the 1,600th of 2,400 changes on.
- **A node that fell behind** can fetch a checkpoint while clients write: key `all_origin_replica_resync`, [command and rules](../spec/Checkpoints.md#ask-a-replica-to-resync),
  off by default, not together with C's return or `all_origin_nameless_end`. A write needs A's memory and C's disk, never a copy at B or C. So nobody waits for
  a node that lags, and its resync holds no lock that a write needs. It shares the disk and the network, though. The checkpoint has every change of the volume, about 10 KB for each (measured 2026-12-30 with small writes). At B or C it takes twice that room, and
  after a second one four times until the older stage is removed. The order stays in A's journal, which nothing trims here. The volume
  went on for 4,000 changes behind one. It cures only a lag: a copy that stopped for a disk error stays stopped until its daemon starts again, which B and C do not do here.
- **Node C can come back** beside this ([how](#on-a-volume-that-goes-on)). **Not with** the snapshot keys or trim (without C's return a [snapshot barrier](../spec/Checkpoints-W3-producer.md#a-set-beside-clients) goes), and with `all_origin_takeover` only by [its key](#over-a-takeover).
  The keys stay on for the life of the volume, as [without the mount](../spec/Configuration.md). `authority-first` refuses
  nodes of which only some have `all_origin_retirement` or `all_origin_nameless_end`.

## Node C comes back

The key `all_origin_nfs_lab_restart`, off by default, on all three nodes or on none. C
stops, also by a power cut, boots, starts with `--restart` and serves the same files. A
and B run on, and a client that mounts A waits meanwhile and then goes on.

**Setup.** The key needs the mount's keys, `all_origin_readiness`, `all_origin_promises`
and the etcd keys, and every start of every node has the same
`--ordered-restart-port PORT`. It takes `all_origin_retention`, `all_origin_checkpoints` and `all_origin_retirement` [together or not at all](#on-a-volume-that-goes-on), and excludes the snapshot keys, `all_origin_replica_inspect` and `all_origin_replica_resync`. The first start is the
[ordered first launch](../spec/Replication-protocol-W1-config.md#ordered-first-launch),
with the file of [`authority-first --ordered`](../spec/Static-cluster.md#the-first-authority-of-an-ordered-formation)
and `authority-register`, as the VM tests do.

**What happens.** The machinery is the ordered restart
([restart driver](../spec/Replication-protocol-W1-config.md#restart-driver-355)). C proves
by its new boot ID that the old daemon is gone, and sends A a report of its journal. A
compares it with its own memory: every frame of every write must be the same and
published, but for one that C left open, and there must be as many syncs as A completed.
A never sees the bytes of those, so C checks its own before it reports. Only then does A take the new launch of C.
A passes calls on after C has asked A for something: before that C would refuse
one, which would end the session. C does not touch the root's mode again.

**What C left open.** One change or one sync can be under way when C stops. It ends before
C serves again, on the same connection:

| C's disk has of the change | Then |
| --- | --- |
| nothing | It never happened. A sends its grant with the seal. C's new launch writes that down behind its report, and a DECLINE ([stage-then-DECLINE](../spec/Takeover/02-r17-streams-reconciliation.md#stage-then-decline)) |
| its content only | It never happened. C's new launch writes a DECLINE behind its report |
| also C's decision for it | It happened. A selects it, if it had not, and C's new launch writes the result |
| also the result | It happened. A publishes it, if it had not |

A gets the last frames of C's journal with the report, as it may lack them, and takes them
only if they are the ones that the report names. C's new launch never decides for a change.
A last frame that is on the disk only in part, or an empty file, as after a power cut, counts
as never written: C sets it aside once A's seal names it, unless A knows that it was durable.
A sync that was open is dropped, since nobody was told that it ended. The client sends its
call again, as after the restart of any NFS server. If one of these steps fails, C stays out.

On the wire status tag 3 replaces the ordered restart's tag 1 and also carries these last
frames. The answer is the seal, and A's grant if C's disk has nothing of the open change. If a
change is open, tag 4 replaces tag 2: C may add what it wrote for it, and A answers with
the digest of its seal and its certificate for the decision. C sends the durable result with
tag 5, and only then A admits it.

**Again.** C may come back again after each return that was completed: A has admitted that launch,
and everything of the launches before it is published. A return that failed is C's last.

- C goes on in its one journal. Each return adds one report, by the new launch about the one right
  before it. C sends the reports of its earlier returns along with the last frames.
- A keeps the seal and the report of each completed return, and every frame. It compares the
  reports byte for byte, and checks C's whole journal again from its own memory. The new seal
  has only the changes of the last launch.
- A never takes a launch again that has left, and waits a limited time from the moment that a new
  one has greeted it.
- The model has two returns in a row ([results](../../spec/tla/AllOrigin-results.md)); the
  daemon's test has 64.

**The operator.**

1. After a crash remove `control/serve-admin.sock` on C, once no daemon runs there. The daemon
   [never deletes one](../spec/Administration.md).
2. Reboot C. Then start it with `--restart`.
3. C's log says `lab NFS export ready`, A's `node C is back with its data`.

These starts are refused before they count: no reboot, an old socket, a port of C that is
taken, A or the etcd silent, a start without `--restart`, node A or B, a start after one that did not
come back (C's journal has no report of it), a second journal, and the 65th return.

After a power cut A can take up to 30 s to notice that the old session is gone, and up to a minute for the exchange of the return before. C asks again for 90 s.

**Limits.**

- 64 returns, each after a completed one. If a launch of C reached A and is not admitted within three
  minutes, every call gets `NFS3ERR_IO` from then on.
- A start that passes these checks and then fails for another reason, such as a full disk,
  a disk so slow that reading and syncing C's journal takes over a minute (each return reads and
  syncs the files of the whole run, some 1,100 in the larger volume),
  or an A that stops at that moment, was C's last. So was a start that counted and stopped before it reached A.
- C stays out if its disk lacks or damaged a frame that it had once told A to be durable, as
  after a disk that lies about a sync, or if its last frame has the full length and wrong bytes. C's log says that the restart driver stopped, and
  A's clients get `NFS3ERR_IO` after three minutes. The data stays on C's disk.
- If C never reaches A again, A's clients wait until A is stopped.
- No copies, unless the volume goes on: a confirmed change is then on C's disk and in A's memory only. If A stops
  while C is away, nothing serves the volume again, with copies or without.
- The room for changes is that of the whole run, all launches of C together.
- A directory listing that was under way starts again (`BAD_COOKIE`).
- A client can send a call again that the old launch answered, when it did not get that
  answer. C's new NFS server does not know it, as after the restart of any NFS server: a
  repeated REMOVE says that there is no such file.
- A and B do not come back.

### On a volume that goes on

Since 2026-12-30, off by default: `all_origin_retention`, `all_origin_checkpoints` and `all_origin_retirement` beside the key, all
three and on all nodes, or none. The rules are in [Takeover part 20](../spec/Takeover/20-return-above-a-floor.md); in short:

- **The floor.** A forgets the frames that its checkpoint covers. It keeps one place in C's journal instead: right before the
  first change that it still has, with the hash of all frames up to there, made from A's own copy on its disk. A returning C
  gets that place with A's first answer. It reads its whole journal, compares, and reports only what lies above.
  If its disk lost or changed something below, also as a whole and tidy older state, it stays out.
- **While C is away** A's floor stands still from that answer on. The volume does not go on then: each change needs C.
- **C only sends.** Its stream goes to A, which has the only copy. C keeps no copy of others and B none of C's, so there is
  no session between B and C.
- **A checkpoint and a return do not wait for each other.** A step of the return interrupts a checkpoint that is being written.
  The next one covers the same. A checkpoint that failed while C was away does not make clients see a full disk after the return.
- **What C declined.** A checkpoint takes a change that C's new launch wrote down and declined, with A's seal as proof.
- **How long it takes.** C reads its journal twice, from the first frame on: before its start counts, and after A's first answer. A waits
  one minute for the second. That is about 75 µs for each frame on a memory disk (measured 2026-12-30), and a synced change
  has four frames. The most that the volume can take, about 75,000 frames, is then 6 s; a disk that needs over
  0.8 ms for each would be too slow for a journal of that length, and C stays out for good.
- **The keys** have to be the same on all nodes. `authority-first` checks it once. A C whose keys were changed later
  refuses A's floor only after its start has counted.
- **Not** with a takeover, and not after a stop of A or B.

Tests: `TestLabRestartGoesOn*` with real daemons, `TestLabRestartGoesOnThreeVMs` with power cuts in VMs, `TestReturnAboveAFloor` with every message of a write.

## Over a takeover

The key `all_origin_nfs_lab_takeover`, off by default, on all three nodes or on none. When A is
lost, the mount at C does not end: its clients wait, and go on once a
[takeover](../spec/Takeover/19-the-successor.md) is done. It needs `all_origin_nfs_lab_mount`
with [retirement](#a-volume-that-goes-on) or [transactions](../spec/Transactions/16-the-takeover-of-a-daemon.md) (item 11 there says who knows an outcome then), and the [two keys of a whole takeover](../spec/Takeover/19-the-successor.md#the-keys-of-a-whole-takeover),
and excludes `all_origin_nfs_lab_restart` and `all_origin_nfs_lab_large`.

| A call at C while no node leads | What its client sees |
| --- | --- |
| It had no effect: a read, or a change that did not leave C | `NFS3ERR_JUKEBOX`; the client asks again |
| A change that A may have done | no answer until the outcome is known, and then that one |
| A sync, alone or behind a WRITE | no answer until it is done |

- **Who knows the outcome.** On a new session with the same A, A says it. Behind a takeover the view that
  the successor inherited has the answer of each operation of the lost A. One that has none there was never done and
  never will be, so the client is told to ask again, and the new request does it once.
- **A change that A did, and C could not answer** as its etcd gate had closed, is such a call in doubt too (2026-12-31; before, it ended the mount). If the successor
  does not have it, its client gets `NFS3ERR_IO`: it was done, and must not be done again.
- **If B is the lost node** and [A stays](../spec/Takeover/23-a-new-partner.md), the mount at C goes on in the same way. With transactions the plan refuses such a takeover, and no change ends before B is back.
- **If C is the lost node** and [A and B stay](../spec/Takeover/25-a-third-node-given-up.md), B opens its export by itself behind it. C's clients mount there. A's export ends with its session to C, unless it has [the key](Lab-mount-without-C.md).
- **A sync is asked for again inside the daemon.** The front end calls it behind a change within one NFS
  call. A client that asked again would send the change a second time.
- **What still ends the mount at C:** a change or a sync that failed on C's own disk (an error, or for a sync no room), that C leads itself, and a call in doubt of which nobody can say what became of it.
  Then every call gets `NFS3ERR_IO`, as [without the key](#doubt-ends-the-run).
- **The handles go on.** A takeover keeps the [recovery generation](#file-handles) that they carry.
- **A daemon that stops** answers the calls that wait with `NFS3ERR_IO`, else it could not end.
- **A's clients** had their answers from C, through A. Their mount ends with A. They mount anew at C, and find
  all that they were told. If A lives and only the session ended, the same: a call that A passed on begins no change after that. B passes no calls on: it leads now and does not listen ([with a key](Lab-mount-without-C.md#when-b-leads) it does).
- **A comes back** ([how](../spec/Takeover/21-a-node-that-comes-back.md)) and keeps copies, and serves no client.
  If B is lost next, C leads and its mount ends; A serves the clients instead, and a client mounts there.
- **The log** at C says `there is no session with a leading node`, and later `this node has a leading node again, and serves`.
  `status` says `BLOCKED` in between. Nobody starts a takeover by itself: a person does.
- **It waits without an end** if nobody does. A hard mount hangs so long; `umount -f`, or a stop of the daemon, ends that.
- **A fourth node** has an export too, [with conditions](Fourth-node.md#slice-4).
- **A daemon that stops while a node leads** gives the calls that run up to 2 s for their true answers.
- **A node that starts again** starts, but the authority names its earlier launch (`ErrSuccessorLaunch`), or for C none. So it serves and
  writes nothing until a takeover names the new one: [nodes that start again](../spec/Takeover/22-nodes-that-start-again-under-a-mount.md).

Tests: `TestAMountGoesOnOverATakeover` (A falls silent in one direction while two clients at C and one at A write; each change is
one that fails if it is done twice), `TestAMountOverASecondTakeover`, `TestLabMountOverALostSession` (the session is lost at each
message of a CREATE), `TestToldByTheLostSequencer`. With a Linux client in VMs: `TestLabTakeoverMountThreeVMs`, passed 2026-12-30: the client waited 397 s for one round of file work over the takeover, and went on.

## What a node says of its export

With `all_origin_admin` beside `all_origin_nfs_lab_mount` a node answers the three commands that
also go to `nfs-serve`, from memory and without a change. No key of its own; without the mount all
is as before.

| Command | A and C, and B once [C was given up](../spec/Takeover/25-a-third-node-given-up.md) | B else |
|---|---|---|
| `nfs-status` | The address, the client (`second_client` too, if there is one), the epoch, `serving`, the counts of the connections, the inode number of the root, the SHA-256 of the running program, `logical_bytes` 65536, or 524288 [with the key](#a-larger-volume) | `enabled` false |
| `status` | The volume with its generation, profile `disposable-lab-mount`, `SERVING`, or `BLOCKED` with the reason: not started, C is gone, closed, or over | The command fails: `admin status target mismatch` |
| `inspect` | Node, volume, generation and configuration, from the installed authority on the disk; it needs no daemon | The same |

- Until the authority is installed the socket names no volume, because `authority-first` takes only a node that has none. So the command `status` fails there as on B. `nfs-status` then has the addresses, the size, and `serving` false; B too says `enabled` true until it knows that it is B.
- `source_position` is at C the newest slot that A named to it. At A the sequence is always 0; it does not mean an empty volume.
- `nfs-status` also has [the members on use and host](../spec/Observability-daemon-wiring.md#what-the-daemon-says-of-its-use-and-its-host): `host` and the disk space on all three nodes, from the start on. `used_bytes` is
  only at A, once its export has started: the size of the files in A's committed view, with their catalog and receipts, which is what A compares with `logical_bytes` before it
  answers `NFS3ERR_NOSPC`. B and C do not know it and leave it out. The metrics of these daemons do not have these members.

## What a client sees of the other one

- After an answer, a new open at the other mount finds the change (close-to-open). This
  needs `noac` and `lookupcache=none` for every look; [the profile of a guest](#with-an-attribute-cache) keeps it for an open.
- **A client that keeps a file open for writing can go on reading its old pages**, also
  with `noac`: measured on Rocky 5.14.0-741. NFS promises no more. The page cache of a
  guest is outside the guarantee
  ([cache domain rule](../NFS-guest-path.md#cache-domain-rule)). Two clients that write
  one file at the same time need locks, and there are none.
- `nfsfront.Config.Shared` keeps the server from making this worse. The answer to a change
  has no attributes of the file or directory that it changed: Linux would take them for
  its own change and could keep an old page or name after the next open too. The attributes of a READ are taken before its data.
  Both are proven by tests of the answers. The VM test passes without `Shared` too, so
  it does not prove the need for it.

This is no proof of G-08. FUSE mounts of a shared volume stay refused.

### With an attribute cache

Measured 2026-12-30 by `TestLabMountCachedThreeVMs` with the profile of a guest: one mount at A changes
something while the other, at C, looks at it all the time, then the other way round, also after B has
stopped. The daemon does nothing for this; it is the rule of the Linux client.

| What the other client does | Oldest answer, in s after the change returned | It may rely on |
| --- | --- | --- |
| Opens the file and reads it, asks for a name that did not exist | 0 | the change is there |
| Opens a name that another file was moved to, lists the folder | 0, with the control too | no more than a second |
| `stat`, reads a file that it had open, looks at a name that was removed | 0.08 | no more than a second |

- On these emulated machines a change takes about a second, and most cached answers have run out when it
  returns. So 0.08 s is not the worst case; that is the second of `actimeo=1`. The control shows that the test sees old answers: with `actimeo=4` they were up to 3.06 s old.
- Rename, removal and `stat` are thus no signal between two clients within that second. Use a new open.
- Both mounts are on one guest, each with its own cache.

### Two guests

`all_origin_nfs_lab_second_client` is the address of a second guest, beside `all_origin_nfs_lab_client`
and by the same rules. It needs `all_origin_nfs_lab_mount` and is off by default. Each node checks its own
list, so set the same two on all three: a guest that only one of them names gets no answer at the other.
Either guest may mount A, C or both. There is no third.

- **Both are trusted alike.** AUTH_SYS lets each of them claim any user, and nothing in the volume is one guest's alone.
- **Each guest gets its own answers.** A client that hears nothing sends a call again under the same number, and the
  front end then gives the first answer again. It tells the guests apart by address. C does not see who asked at A, so it
  keeps no answers for those calls; A's front end does, for every call that changes something. Until 2026-12-30 C kept
  them all under one name, and the second of two guests with the same call and number could have got the first one's answer.
- **Tested** with two Rocky kernels at A and C by `TestLabMountTwoGuestsThreeVMs` (five VMs, so not in `three-nodes.sh`).
- **One guest makes a file.** Of two that create one name with `O_EXCL` at the same time, at most one gets it, whatever node each uses.
  Neither does if C stops just then: the guest whose call was under way may find its own file there.
- **An open file of the other guest.** Removing it leaves the other with `ESTALE`. Linux keeps such a file as `.nfs…` only for its own programs.
- **Connections:** four for each address, counted together. A guest that takes all eight, as with `nconnect`, locks the other out.
- **Not more than that.** No locks between guests, and [the rules above](#with-an-attribute-cache) on what is seen when.
  Two guests must not write one file at the same time.
- **A slow call of one guest at A holds up the other there:** A passes on one call at a time.

## File handles

Since 2026-12-31 every file handle of this mount carries the recovery generation of the volume, always; no key. 52 bytes: `"HFS" 0x02`, the volume,
the object, the generation. MOUNT at A and at C, LOOKUP, CREATE and the like and READDIRPLUS all give the same one.

- **Why.** After a [rollback](Rollback-in-the-daemon.md#what-keeps-the-old-history-out) the volume and its files keep their IDs. The kernel of a
  client that never unmounted would send its unwritten pages again.
- **A handle of another generation, or without one,** is `NFS3ERR_STALE` for every call, and has no effect. A malformed one is `NFS3ERR_BADHANDLE`, as ever.
- **It is fixed before the export listens.** The front end starts under an installed authority and takes its generation. A daemon never gets
  another one, so a call that waits over a takeover is checked too, and before it waits.
- **An older build** gave handles without a generation. A client that was mounted then has to mount again.
- **Not here:** `nfs-serve` and the M1 export without `all_origin_nfs_lab_mount` keep [the first layout](../NFS4-result.md), 36 bytes. A rolled-back volume cannot
  have the M1 export: `all_origin_restored` needs takeovers, and that export excludes them.

Tests: `TestAHandleOfAnotherGenerationIsStale` and its neighbours (the front end), `TestAMountGoesOnOverATakeover`, `TestAHandleOfBeforeARollbackIsStale`.

## Limits

| What | Limit |
| --- | --- |
| Changes in the life of the volume | 63 of the clients and the first one of C, then `NFS3ERR_NOSPC`; 64 barriers. [Larger](#a-larger-volume): 255 in all, 256 barriers. [With retirement](#a-volume-that-goes-on): some thousands, by size, at most 32,768 |
| Volume | 64 KiB, or 512 KiB [with the key](#a-larger-volume); [removed files keep their space](Core-client-io.md#defaults-taken) |
| One READ or WRITE | 16 KiB |
| Clients | one address, or [two](#two-guests); 4 connections, or 8 |
| Locks | none (`nolock`) |
| `df` | not supported, so a FreeBSD guest cannot mount: it asks for the room while mounting (FSSTAT). Linux goes on without |
| CREATE | an exclusive one is not supported; Linux then uses a guarded one |
| Times "now" (`touch`) | for the owner and root; others who may write: not supported |
| Restart of a node | C, with its own key ([above](#node-c-comes-back)), or a node that comes back [behind a takeover](#over-a-takeover), as a keeper of copies, or B and C [before one](../spec/Takeover/22-nodes-that-start-again-under-a-mount.md), to serve behind it; any other stays out, its data is on its disk, but not served |
- **Snapshots.** With the [snapshot keys](../spec/Checkpoints-W3-producer.md#beside-clients) too, a change
  during a snapshot is told to come again and has no effect; the client waits until the
  release. Each change is held for up to 3 s first, and a read behind it on the same
  connection, or on A behind any change, waits with it. While a new file waits, Linux
  also keeps back `ls` and every look at a name in its directory, [until the release](../lab/results/20261229-snapshot-s01-vm/README.md#what-a-linux-client-feels).

## The view of a replica at one slot

Built 2026-12-29 in `internal/normalnode/replica_view.go`, for the
[digest of the replicas](../Live-smoke-tests.md#the-inspected-side). `replicaView` changes
nothing on the disk, serves nobody and releases nothing.

**What it does.** A node of the volume rebuilds the committed view at exactly one asked slot, from its
own disk: its copies of the other nodes' journals, and its own journal. It works on B and C, and in the
same way on A. It is for a volume without trims and restarts with data. Only tests call the older
`rebuildReplica`: that one goes only to A's newest word, needs `runs`, and takes B's receipts from RAM too.

**Where it starts** (`replica_start.go`). It repeats every write behind the start, up to the slot:

| Node | Start |
| --- | --- |
| B or C that [installed a checkpoint](../spec/Checkpoints.md) | That checkpoint. The frames before it are gone, so a slot below its cut is refused. A slot at the cut repeats nothing |
| B or C without one | The empty volume, also where A publishes checkpoints |
| A with `all_origin_retirement` | Its published checkpoint, if the slot is not below the cut. Otherwise the empty volume: A's journals are whole |
| A without `all_origin_retirement` | The empty volume. Its checkpoints hold their claims in a form that no replay goes on from |
| Any node, where the table says the empty volume, under an authority that came of a takeover | [What that authority began with](#behind-a-takeover) |

A view takes only so many writes behind its start: 63 with the limits of the lab. So a B or C that never installed
a checkpoint tells no slot above 63 on a [volume that goes on](#a-volume-that-goes-on), and one that did tells none
more than 63 behind it. The error names the start and the limit.

### What A must have said

A copied journal shows what A selected, not what it published. Only A's own word does. It is the newest of:

- the cut in A's manifest of the present READY session;
- the answers to this node's own writes;
- the cuts of A's replies to reads of this node.

If the word does not reach the slot, the node reads the root from A once, as any client does, and takes the
cut of the reply. This is how a node that only listens hears anything new. On A the word is what
its view shows, as in its manifests. A word that is still older is the error `errViewBehind`.
Before its first publication A answers no read, so there the call ends with `Unavailable` after the read's
time limit (5 s).

The certificate of the slot is then found **from the word backwards**: each certificate names the exact one
before it, and A publishes in the order of the slots. No certificate counts because it lies in a journal. Two
different ones for a slot are an error.

The node keeps that word for a retry: one that writes hears of each new cut before its copies have the frames.

### What is checked

- **Baseline.** Every node can make the empty volume of an authority (`EmptyBaseline.Shared`). Its hash must
  be the one in every grant that is repeated.
- **Each slot**, slot 1 too, with the code for the writes behind a checkpoint: `CheckReplicaPublications` and
  `CheckGenesisPublications` share it. That is the real verifier over grant, fragment, choice, receipts,
  certificate and result; one use of each journal position; one journal for each lifetime; and the storage
  operation, computed again from the grant on the image before it. The cut before the first slot is the only difference:
  a checkpoint names it, and slot 1 must have none.
- **An installed checkpoint** is read as at a restart (`RestoreInstalled`): the pointer, the manifest, the baseline and
  the claims from slot 1 on, each by its digest. The policy is the frame that the pointer names, read from the copy of A's journal; later
  ones do not matter. The manifest may name a predecessor that nobody has any more: it was checked beside that one
  before the install, and this is not repeated.
- **A's own checkpoint** is read in the same way, and beside its predecessor.
- **The frames behind it.** The copy of a journal may begin where the checkpoint ends, never later.
- **The view itself** has the same verifier. Its delegate allows only the baseline and reads.
- **At the end** the same install must still be in place, and the same installed checkpoint or still none.
- A slot without an effect (DECLINE) is a slot like any other: the files stay, the cut moves.

### What is refused

| Case | Error |
| --- | --- |
| Slot 0 | `Invalid` |
| A did not publish the slot, as far as it told | `errViewBehind` |
| A frame is missing, damaged or not here yet; the disk lost frames before | `Unavailable` or the read's error |
| Another certificate, another baseline, a frame that does not fit | `Stale` or `Invalid` |
| A slot below the cut of the installed checkpoint; a trimmed journal; a copy that begins behind the start; a disk that lost confirmed frames; `runs`; a baseline that only A knows | `errViewStart` (`Unsupported`) |
| A checkpoint of another authority, or of a time when the node had another role | `errViewStart` (`Unsupported`) |
| The installed checkpoint, or its pointer, is damaged | The read's error, no other start |
| A published twice while its checkpoint was read, in the second try too | `errViewMoved` (`Unavailable`) |
| A slot of a transaction, a launch that ended, a second journal of one launch | `Stale` |
| A slot that a later launch of its origin finished, or its own in the same journal, without [A's proof](../spec/Takeover/02-r17-streams-reconciliation.md#a-finished-slot-in-the-replay-of-a-replica) | `Invalid`, or `Unavailable` if a frame of the proof is not here |
| More slots than the node's view takes | `logicalview.ErrFull` (`NoSpace`) |
| Another install or another installed checkpoint during the rebuild or the inspection, no session with A | `ErrNotReady` |

On a node that restarted, the rebuild does not use its own earlier journals. If a slot needs one, the rebuild is refused.

### Room, time and locks

- One rebuild runs at a time on a node. A second one waits as long as its context.
- It has a budget of its own for one view with the limits of the node's roles. With those of the lab (64 writes,
  64 KiB) that is 14 MiB, and 50 MiB for the recovery that every view reserves. It takes nothing from the view
  that serves. The [larger volume](#a-larger-volume) takes 172 and 649 MiB. `Close` gives all of it back. Until then the next rebuild is refused with `NoSpace`.
- The view takes no further write. Its claims are copies, so they do not hold back `Close`
  (`logicalview.ReplayGenesis`).
- The budget holds the view. Beside it a rebuild from a checkpoint holds the decoded baseline until the view is there, and one
  part of the claims at a time. With a baseline of 32 MiB that was 96 MiB (measured in the review), where the budget
  reserved 2320 MiB. A file above the bound for a checkpoint of this volume is refused before it is read.
- It holds no lock of a journal while it reads, so frames keep arriving. An install of the authority does not
  wait for it. The end of the catch-up round cancels it and waits for one frame or one step of the replay.
- A rebuild from an installed checkpoint and a resync wait for each other, each no longer than its own context. So
  no rebuild mixes two checkpoints. One from the empty volume holds nothing back: a resync during it ends it with `ErrNotReady`.
- At A nothing waits: no lease, and the producer goes on. If a file is gone because A published again, the
  rebuild starts once more from the newer checkpoint.

### Behind a takeover

Built 2026-12-30 (`internal/normalnode/replica_base.go`). The authority of a successor does not begin with the empty volume, but with
[what the one before left](../spec/Takeover/19-the-successor.md): its files, its ledger and its last slot. Its own slots begin at 1 again.

**The start** is the file `<authority file>.base-<hash>` on this node's own disk, read again for each rebuild:

- B and C each make it from their own disk, agree on its digest, and write it before they serve. A node that
  [came back](../spec/Takeover/21-a-node-that-comes-back.md) gets it with `takeover-base`.
- Its digest is computed again. It must be that of the view which this node took for this authority.
- Each grant of the authority names the hash of the files that its first slot rests on. The files of the base must have that
  hash. The grants do not name the ledger and the last slot: those rest on the digest alone, so [the answer](#request-and-answer) has it as `base`, to be compared.
- Then comes every write of this authority, or this node's checkpoint under this authority and the writes behind it, checked
  [as above](#what-is-checked). A checkpoint of an authority that this one came of, as this node's kept activation
  says, is passed over: the base has all that it had. One of any other authority is refused.

**A's word at a node that only keeps copies.** A answers such a node no read. But A makes the grant of a slot only once
it has published the slot before, and names that one in it. So the grant in the copy of A's journal is the word. The newest
slot has none before the next change: `errViewBehind`, "from A's next one".

**Refused**, always without a digest:

| Case | Error |
| --- | --- |
| This node took no base (a returned node before `takeover-base`), or the file is gone | `ErrNoBase` |
| The file is damaged, or is another one than this node took | `ErrBaseFile` |
| The files in it are not those that A's grants name | `Stale` |
| A takeover of the authority began at this node: it is closed, or the node answered a step | `ErrNotReady` |
| B or C whose daemon started again under this authority: it has no session and no catch-up round until the next takeover | `ErrNotReady` |

**Beside a takeover.** Nothing of a takeover waits for a rebuild: the base is read without the lock of the takeover's files and
without a sync, and the rebuild has [its own budget](#room-time-and-locks). An inspection looks every 20 ms whether a takeover began here. If
so it ends and gives its memory back, before the report needs it. It asks once more at its end, so no digest is told from then on.

## Inspect a replica

For the smoke check L08 (`cw3`, `hb5`), off by default: a running `replication-serve`
rebuilds the volume at one slot from its own disk and tells its digest.
[What the digest covers](../Live-smoke-tests.md#the-digest-of-the-replicas-l08-slice-a6).

`all_origin_replica_inspect` (bool) needs `all_origin_client_io`, which brings the copies, the
admin socket and an empty volume that every node knows. It goes with `all_origin_nfs_lab`
and `all_origin_nfs_lab_mount`, not with `all_origin_nfs_lab_restart`. Each node may have it on or off.

It also goes with `all_origin_checkpoints`, `all_origin_retirement` and `all_origin_replica_resync`:
the rebuild [starts at a checkpoint](#the-view-of-a-replica-at-one-slot) and needs every frame behind that. The key excludes
`all_origin_nameless_end` (its checkpoints have another format, and no test has shown a rebuild from one), `all_origin_snapshot_holder`,
`all_origin_emergency`, `all_origin_transition`, `all_origin_accept_loss` and `trim`, and with them every key that needs one of these.

It goes with `all_origin_takeover` and its two fence keys, so that a person sees that all nodes have the same data
[after a takeover](#behind-a-takeover), a second one and a cold start: ask B, C and a returned node for the same slot, and compare
`digest`, `certificate` **and** `base`. With another `base` a node shows the same files, and the next takeover does not take it as it is. Slots begin at 1 again under each authority, so the slot alone does not say which write it is.

Without the key the request is refused as on a daemon that does not know it: `invalid request`.

### Request and answer

```
homelabfs replica-inspect --config FILE --volume UUID --slot N
```

It asks the [replication-serve socket](../spec/Administration.md#replication-serve-socket-155) of the configured node and prints
`replica_inspection`, or prints nothing and ends with an error. On the wire, in one line each:

```
{"version":1,"operation":"replica-inspect","volume":"UUID","slot":N}
{"version":1,"replica_inspection":{"node":"UUID","volume":"UUID","slot":N,
 "certificate":{"stream_origin":"UUID","stream_journal":"UUID","sequence":S,"sha256":"HEX"},
 "received":N,"durable":N,"applied":N,"journal_received":F,"journal_durable":F,
 "digest":"HEX","objects":O,"bytes":B,"checkpoint":{"sha256":"HEX","slot":K},"base":"HEX"}}
```

The request has exactly these four fields, and N is above 0. `checkpoint` is there only if the view began at one, and
`base` only under an authority that a takeover made.

| Field | Meaning |
|---|---|
| `received` | A **slot**: this node's disk has A's journal without a gap up to the slot's certificate. That and every other journal of the volume on this disk is read now, from its first frame to its end, or from the end of the `checkpoint` on; one frame that is gone or damaged is an error, also if the slot does not need it |
| `durable` | A **slot**: this daemon also confirmed that prefix, with a synced receiver checkpoint in its own journal, which is read now. At A, whose journal it is, an append is synced before it counts |
| `applied` | A **slot**: the view was rebuilt up to exactly here. Only this covers the frames that the slot needs from other nodes' journals |
| `certificate` | The frame of A's journal that selected the slot |
| `journal_received`, `journal_durable` | **Frame numbers** of A's journal, where the two prefixes end. Never compare them with a slot: they are far higher |
| `objects`, `bytes` | Only for a person who looks for a difference |
| `checkpoint` | The checkpoint that the view began at, and the last slot that it covers (K is at most N). It was read whole now. At B and C it is the installed one, and stands for the frames before it: `received` and `durable` say nothing of those |
| `base` | The digest of what the authority [began with](#behind-a-takeover): files, ledger and last slot. Read again behind the rebuild, also if that began at a checkpoint; without it there is no answer |

The three slots compare with the checkpoint of L07. Each means "at least". In an answer all three
are the slot that was asked for: this node looked at no later one, and a node that is not there answers an error.

### Limits of an inspection

- A replica that was restarted alone gets no session under the same authority, so it answers an error.
- After a takeover a node that only keeps copies tells the newest slot only once the next change is there. And `all_origin_replica_resync`
  does not go with `all_origin_takeover`, so there only A begins at a checkpoint. Every other node tells slots 1 to 63 of each authority, none above.
- The [smoke adapter](../Live-smoke-tests.md#the-inspected-side) looks for the newest slot from slot 1 on. A node with an
  installed checkpoint refuses that slot, so the adapter cannot use such a node yet.
- Read level, for the daemon's UID, not audited. It writes nothing to the disk.
- 30 s for the rebuild and the digest, instead of the 2 s of other requests. A disk that hangs longer
  than that still holds the one place.
- A copy that this node may not rest on (in conflict, or once ended before what was confirmed) is an error for
  every slot. So is a copy that has no room left.
- One at a time. A second request gets `busy: ...` at once. A caller that goes away does not end
  the inspection; the stop of the daemon does.
- An error is a text and never stands beside a digest. While a replica catches up, the answer is an error
  too: the slot, or this node's word that it is durable, is not here yet. Who waits for it asks again until its own deadline.
