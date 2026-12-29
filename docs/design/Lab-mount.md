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

`tools/cloud/three-nodes.sh` runs it (`TestLabMountThreeVMs`).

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

## Inspect a replica

For the smoke check L08 (`cw3`, `hb5`), off by default: a running `replication-serve`
rebuilds the volume at one slot from its own disk and tells its digest.
[What the digest covers](../Live-smoke-tests.md#the-digest-of-the-replicas-l08-slice-a6).

`all_origin_replica_inspect` (bool) needs `all_origin_client_io`, which brings the copies, the
admin socket and an empty volume that every node knows. It goes with `all_origin_nfs_lab`
and `all_origin_nfs_lab_mount`. Each node may have it on or off.

The rebuild needs every journal from its first frame. So the key excludes
`all_origin_checkpoints`, `all_origin_retirement`, `all_origin_snapshot_holder`,
`all_origin_takeover`, `all_origin_emergency` and `trim`, and with them every key that needs one of these.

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
 "digest":"HEX","objects":O,"bytes":B}}
```

The request has exactly these four fields, and N is above 0.

| Field | Meaning |
|---|---|
| `received` | A **slot**: this node's disk has A's journal without a gap up to the slot's certificate, which is read now |
| `durable` | A **slot**: this daemon also confirmed that prefix, with a synced receiver checkpoint in its own journal. At A, whose journal it is, an append is synced before it counts |
| `applied` | A **slot**: the view was rebuilt up to exactly here. Only this covers the frames that the slot needs from other nodes' journals |
| `certificate` | The frame of A's journal that selected the slot |
| `journal_received`, `journal_durable` | **Frame numbers** of A's journal, where the two prefixes end. Never compare them with a slot: they are far higher |
| `objects`, `bytes` | Only for a person who looks for a difference |

The three slots compare with the checkpoint of L07. Each means "at least". In an answer all three
are the slot that was asked for: this node looked at no later one, and a node that is not there answers an error.

### Limits of an inspection

- Read level, for the daemon's UID, not audited. It writes nothing to the disk.
- 30 s for the rebuild and the digest, instead of the 2 s of other requests. A disk that hangs longer
  than that still holds the one place.
- One at a time. A second request gets `busy: ...` at once. A caller that goes away does not end
  the inspection; the stop of the daemon does.
- An error is a text and never stands beside a digest. While a replica catches up, the answer is an error
  too: the slot, or this node's word that it is durable, is not here yet. Who waits for it asks again until its own deadline.
