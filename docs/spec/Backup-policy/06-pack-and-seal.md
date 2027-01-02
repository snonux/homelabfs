# Pack and seal a set (or3, R8)

> **What:** how a captured set becomes a directory that `rollback-check` takes: `homelabfs snapshot pack` on each host, `snapshot seal` where the set is
> kept, `snapshot key` for its signer. **When:** before a set is kept, or when `internal/snapshot/setpack`, `internal/recovery/rollback/layout.go` or
> `internal/daemoncli/snapshotpack.go` changes. **Sections:** Use; What is checked; Again after a failure; Limits.

Status: implemented 2026-12-31, `pack` only with `all_origin_snapshot_holder` (off by default). *Decided under the owner's standing rule (fail closed,
smallest scope); the owner may override.* None of the three changes a dataset, a daemon or etcd.
Shown with three real daemons, a real etcd and a model of ZFS in one process, and in three FreeBSD VMs with real ZFS (`TestLabRollbackThreeVMs`).

## Use

The set is `RELEASED` and `CAPTURED`, by [the hold tool](05-hold-tool.md). The daemons may serve or be down.

1. Once, on the host that keeps the sets: `homelabfs snapshot key --out SIGNER`. It prints `signer`, the public key. Write that down apart from the sets:
   whoever checks a set has to have it from elsewhere. `SIGNER` belongs to the operator and to no node, and leaves this host again behind `seal` and [`bundle`](07-recovery-bundle.md#keep-a-set).
2. On every host, as the user of the daemon there:
   `homelabfs snapshot pack --config FILE --set UUID --allowlist FILE --entries DIR --out PACKS`, with the `--out` of the hold tool as `DIR`. On A or on B also `--papers`.
   `PACKS` is a private directory (0700) on no dataset of the set. For each dataset it gets an archive and a slip, and with `--papers` one file more: the allowlist, the
   records of the set, the authority that made it, and an export of etcd.
3. Carry all of it into one directory on the host that keeps the set.
4. There: `homelabfs snapshot seal --set UUID --packs PACKS --key SIGNER --destination NAME --out SET`. `SET` is a new directory; `NAME` is what the inventory calls the place.
   Then the volume can [go back to it](../../design/Rollback-in-the-daemon.md#the-commands-in-order). What else to keep for the loss of all hosts: [the recovery bundle](07-recovery-bundle.md).

**The archives have the files of the volume in clear,** also where the dataset is encrypted. Keep them, `SET` and `SIGNER` private, and remove `PACKS` when `SET` is there.
The holds of ZFS stay until the operator lifts them.

## What is checked

| Claim | How it is known |
| --- | --- |
| An archive has the held snapshot | Before and after the reading, the hold is there, GUID and `createtxg` are those of the storage entry, and the directory below `.zfs/snapshot` is on exactly that snapshot. An archive of an earlier run is read again and compared with its slip |
| The entry is that of the barrier | `seal` finds its digest in a hold-ack, and the `RELEASED` record names that one |
| It arrived whole | `seal` compares SHA-256 and length of the whole archive with the slip, and the papers with the sum in them. That is what `RECEIVED_VERIFIED` says in the inventory. The export of etcd has to be one of this cluster, at the revision that the papers name |
| It writes nowhere else | Only files and directories below the new directory, each name once. A link or a device is refused when it is packed too; sockets are left out |
| The papers are whole and of this set | One `CUT`, one `RELEASED` (written twice it counts once), and all the hold-acks that it names. An `INCOMPLETE` set has no papers. The allowlist and the authority have the hashes that the `CUT` names. Behind a takeover the successor's file is found beside the installed one, and a set of before can still be packed; the new daemons of a rollback have no older set |
| The volume comes back out of it | The whole check of `rollback-check --content`, under a key that is thrown away. Only then `SIGNER` signs, and only then the directory gets its name |

**What `seal` cannot see.** Slips, papers and records are not signed: they find damage on the way, not a person who changes all of them together. The way from the
hosts to `seal` has to be trusted. And the check proves that the volume comes back out of the set, not that every copy is there: it takes each stream from
one node. `control` and `data` are compared with their slips alone; a rollback reads neither of the two.

The manifest's sections of [completeness](01-policy.md#manifest-completeness-and-trust) say `"covered": false`: nothing fills them yet.

**The export of etcd** (`homelabfs.coordination-export/1`) is every key that a daemon may read, at one revision, taken as the papers are written and not under the barrier.
It is evidence. Nothing puts it back: an older etcd is refused, and a rollback writes new records.

## Again after a failure

`pack` can run again with the same `PACKS`: an archive with a slip of the same entry stays, one without a slip is made again and has the same bytes. The papers are
not written over: remove them first. `seal` leaves `SET.part` behind when it refuses. That is no set, also with a `seal.json` in it, which a run leaves that died at its very end. Look at it, remove it, and call `seal` again.

## Limits

- A set of one volume, with transactions or without, as [the rollback](../../design/Rollback-in-the-daemon.md#what-is-refused) has it.
- **Room.** The archives are as large as the files, without the compression of ZFS, and `seal` needs that once more. `pack` does not look at what is free: put `PACKS` on another pool than the daemon's, or it can fill that. Sparse files come back full.
- `components.json` has the GUIDs of the storage entries, as nothing was received by ZFS. That check of the rollback says nothing here.
- It does not send `backup-release`: the pins of the set stay until [a DISCARD](07-recovery-bundle.md#let-the-daemon-forget-a-set).
- A set that was received by `zfs receive` is not laid out by it.
