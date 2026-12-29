# The hold tool (9b5)

> **What:** how the storage acknowledges a snapshot barrier: the command
> `homelabfs snapshot hold`, what it checks and what an operator does. **When:**
> before a barrier is run on real ZFS, or when `internal/snapshot/zfshold`
> changes. **Sections:** Use; What an ack proves; Again after a failure; Limits.

Status: implemented, task `9b5`, 2026-12-27, off by default. Tested in process
against a model of ZFS, and on real ZFS in emulated FreeBSD 15.1 VMs: three daemons in
one, and [three hosts with a Linux client](../../lab/results/20261229-snapshot-s01-vm/README.md); not run on the lab. *Decided under the owner's standing rule
(fail closed, smallest scope); the owner may override.*

The sequencer A cannot see ZFS. It believes the
[hold-ack](02-restore-plan-and-barrier.md#external-hold-acknowledgement-record-kind-25)
as far as its fields fit. This tool forms the ack only from what ZFS reported
after the snapshot and its hold were made.

## Use

It runs once on each storage host, as the user of the daemon there, whose
configuration it reads. Without `all_origin_snapshot_holder` it refuses.

1. On A: `homelabfs snapshot barrier …`, then `snapshot status` until the phase
   is `HELD`. Keep that output and carry it, with the barrier's allowlist, to the
   other hosts. All three daemons keep running.
2. On every host:
   `homelabfs snapshot hold --config FILE --set UUID --allowlist FILE --out DIR --status FILE`.
   On A `--status` is not needed: the tool asks the daemon. `DIR` exists and is
   not on a dataset of the set. A repeat takes the same `DIR`.
3. It prints one line for each dataset and leaves two files for each in `DIR`:
   `SET-NODE-ROLE.ack.json`, and `SET-NODE-ROLE.entry.json`, the storage entry of
   the [manifest](02-restore-plan-and-barrier.md#recovery-set-inventory-manifest).
4. Carry the acks to A and send each with `homelabfs snapshot hold-ack`. All must
   arrive within `hold_ms`.

A user other than root needs `zfs allow -u USER snapshot,hold,userprop DATASET`.
That does not let the tool destroy or release anything, and it never tries to.
Releasing the holds stays a step of the operator's
[cleanup plan](01-policy.md#retention-holds-and-bounded-admission).

## What an ack proves

| Claim | How the tool knows |
| --- | --- |
| The snapshot was taken after the cut | It takes one only for a status that says `HELD`, and writes the run, plan, set and checkpoint digest on it as `homelabfs:` properties, in the transaction that makes the snapshot. Nobody knows that digest before the gate is closed and drained |
| It was taken before writes went on | A accepts an ack only while it still holds. An old status therefore gives acks that A refuses |
| It is what the barrier asked for | The allowlist's SHA-256 equals `allowlist_sha256` in A's status |
| It is the approved dataset | GUID and encryption root equal the allowlist's, before and after the snapshot |
| It holds the daemon's data | The daemon's directory for that role (`control_dir`, its `normal-journal`, `volume_dir`) is on exactly that dataset, before and after every run. An unmounted dataset has a valid GUID and an empty snapshot. A dataset or mount below it is refused, since the snapshot would leave it out; only the journal lies in the control directory |
| The daemon writes there, not under a later mount | Its admin socket answers in `control_dir`, and the shared lock it keeps on `normal-journal` is on the directory that the path leads to; another program's exclusive lock there is refused, and only one hold tool runs for a configuration file. `replication-serve` never opens `volume_dir`, so nothing is known of that one |
| The snapshot has the cut | Below `.zfs/snapshot` the held snapshot itself is mounted. On A the held snapshot of the journal is read: its checkpoint pointer names the set's checkpoint. Everywhere `node.json` in the control snapshot is the node's |
| It is held | `zfs holds` names the set's tag after `zfs hold` returned |
| The ack matches the manifest | The entry is synced to `DIR` before the ack is written |

All datasets of the host are checked before the first snapshot. `key_id` and
`host` are copied from the allowlist: ZFS does not know them.

## Again after a failure

The same command can run again. A snapshot that carries the four properties
itself (not inherited from its dataset) is kept, a missing hold is added, and the
ack has the same bytes as before, because A aborts on a second, different one.
The first entry saved in `DIR` counts for `written_bytes`, which changes when an older
snapshot is destroyed. A snapshot with the set's name but without the properties,
or for another checkpoint, is refused and left alone, without a hold.

If `zfs` hangs with its pool, so does the tool. No ack leaves, and A aborts at
`hold_ms`. A snapshot of an aborted set stays, held, for the operator.

## Limits

- `volume-parent` entries are refused: the canary layout has none.
- One volume for each node, as its configuration has.
- A node whose daemon does not run cannot be acknowledged.
- `sync=disabled` on a dataset is not looked for.
- `DIR` needs a file system with hard links; without them the holds are placed and
  no ack leaves.
- FreeBSD only: elsewhere the dataset of a directory is not known.
- Nothing carries files between hosts, and nothing starts the tool by itself.
- A's daemon refuses a barrier until somebody wrote to the volume. With the
  [lab mount](../../design/Lab-mount.md) C itself makes the first change, at its start.
