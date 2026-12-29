# The shared volume on a kernel NFS client (lab mount)

Built 2026-12-27 for task `9d5`, off by default, for disposable data only. A stock
Rocky kernel mounts one volume of three nodes at A and at C, in VMs. Never on the lab.
Since 2026-12-29 node C can come back once with its data ([below](#node-c-comes-back)).

It extends [M1](Core-client-io.md#m1-for-one-disposable-volume), whose export takes
only the project's own test client.

## Switch it on

Set `all_origin_nfs_lab_mount` beside the three keys of `all_origin_nfs_lab`, on all
three nodes or on none. Everything the lab key demands stays: a new empty volume,
one client address, a node that ran before does not start again. The log says
`lab NFS export ready` on A and C. The mount options of the test:

```
vers=3,proto=tcp,port=PORT,mountport=PORT,mountproto=tcp,nolock,hard,timeo=600,retrans=2,noac,lookupcache=none
```

`tools/cloud/three-nodes.sh` runs it (`TestLabMountThreeVMs`, `TestLabRestartThreeVMs`).

## How a call travels

- **C** runs the ordinary NFS front end (`internal/nfsfront`) over
  `normalnode.LabMount`, which hands every call to C's client path. A permits, orders
  and publishes, as for M1.
- **A** answers MOUNT and NULL itself. It sends each NFS call as one whole record to C
  over their READY session (feature 67, wire tags 4 and 5) and hands C's answer on.
- **B** does not listen. It may stop; both mounts go on.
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

## Node C comes back

The key `all_origin_nfs_lab_restart`, off by default, on all three nodes or on none. C
stops, also by a power cut, boots, starts with `--restart` and serves the same files. A
and B run on, and a client that mounts A waits meanwhile and then goes on.

**Setup.** The key needs the mount's keys, `all_origin_readiness`, `all_origin_promises`
and the etcd keys, and every start of every node has the same
`--ordered-restart-port PORT`. It excludes `all_origin_retention`, and so the snapshot keys. The first start is the
[ordered first launch](../spec/Replication-protocol-W1-config.md#ordered-first-launch),
not `authority-first`: the coordinator must have activated the authority. No program does
that yet; `TestLabRestartThreeVMs` does it by its own code.

**What happens.** The machinery is the ordered restart
([restart driver](../spec/Replication-protocol-W1-config.md#restart-driver-355)). C proves
by its new boot ID that the old daemon is gone, and sends A a report of its journal. A
compares it with its own memory: every frame of every write must be the same and
published, and there must be as many syncs as A completed. A never sees the bytes of
those, so C checks its own before it reports. Only then does A take the new launch of C,
once. A passes calls on after C has asked A for something: before that C would refuse
one, which would end the session. C does not touch the root's mode again.

**The operator.**

1. After a crash remove `control/serve-admin.sock` on C, once no daemon runs there. The daemon
   [never deletes one](../spec/Administration.md).
2. Reboot C. Then start it with `--restart`.
3. C's log says `lab NFS export ready`, A's `node C is back with its data`.

These starts are refused before they count: no reboot, an old socket, a port of C that is
taken, A or the etcd silent, a start without `--restart`, node A or B, a third start.

After a power cut A can take up to 30 s to notice that the old session is gone. C asks
again for 60 s.

**Limits.**

- Once. The ordered restart takes only C's second launch; after another loss every call
  gets `NFS3ERR_IO`. So does every call if that launch reached A and does not serve
  within three minutes.
- A start that passes these checks and then fails for another reason, such as a full disk,
  a disk so slow that reading and syncing C's journal takes over a minute,
  or an A that stops at that moment, has used the return up.
- C that stopped in the middle of a change or a sync stays out: A refuses an open write
  and a sync that it did not complete. C's log says why the restart driver stopped, and
  A's clients get `NFS3ERR_IO` after three minutes. The data stays on C's disk.
- If C never reaches A again, A's clients wait until A is stopped.
- No copies: with the key a confirmed change is on C's disk and in A's memory only. If A stops
  while C is away, nothing serves the volume again.
- The room for changes is that of the whole run, both launches of C together.
- A directory listing that was under way starts again (`BAD_COOKIE`).
- A client can send a call again that the old launch answered, when it did not get that
  answer. C's new NFS server does not know it, as after the restart of any NFS server: a
  repeated REMOVE says that there is no such file.
- A and B do not come back.

## What a client sees of the other one

- After an answer, a new open at the other mount finds the change (close-to-open). This
  needs `noac` and `lookupcache=none`; without them an old answer can last some seconds.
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

## Limits

| What | Limit |
| --- | --- |
| Changes in the life of the volume | 63 of the clients and the first one of C, then `NFS3ERR_NOSPC`; 64 barriers |
| Volume | 64 KiB; [removed files keep their space](Core-client-io.md#defaults-taken) |
| One READ or WRITE | 16 KiB |
| Clients | one address |
| Locks | none (`nolock`) |
| `df` | not supported |
| CREATE | an exclusive one is not supported; Linux then uses a guarded one |
| Times "now" (`touch`) | for the owner and root; others who may write: not supported |
| Restart of a node | C once, with its own key ([above](#node-c-comes-back)); any other stays out, its data is on its disk, but not served |

**Snapshots.** With the [snapshot keys](../spec/Checkpoints-W3-producer.md#beside-clients) too, a change
during a snapshot is told to come again and has no effect; the client waits until the
release. Each change is held for up to 3 s first, and a read behind it on the same
connection, or on A behind any change, waits with it.
