# The shared volume on a kernel NFS client (lab mount)

Built 2026-12-27 for task `9d5`, off by default, for disposable data only. A stock
Rocky kernel mounts one volume of three nodes at A and at C, in VMs. Never on the lab.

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

`tools/cloud/three-nodes.sh` runs it (`TestLabMountThreeVMs`, and `TestSnapshotThreeVMs` with
snapshots).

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
| Restart of any node | the node stays out; the data is on its disk, but not served |
- **Snapshots.** With the [snapshot keys](../spec/Checkpoints-W3-producer.md#beside-clients) too, a change
  during a snapshot is told to come again and has no effect; the client waits until the
  release. Each change is held for up to 3 s first, and a read behind it on the same
  connection, or on A behind any change, waits with it. While a new file waits, Linux
  also keeps back `ls` and every look at a name in its directory, [until the release](../lab/results/20261229-snapshot-s01-vm/README.md#what-a-linux-client-feels).
