# S01 in VMs: a snapshot set of a live volume (cb5)

Status, 2026-12-29: steps 1 to 3 and 7 of
[S01](../../../spec/Simulation/05-placement-and-snapshots.md#s01-restore-one-old-replica-versus-intentional-whole-closure-rollback)
pass in VMs, except for the last part of step 7. **The row S01 of the
[matrix](../../../Integration-tests.md) is not shown:** its two restores are steps 4 and 5,
which need `9d5` and `ad5`. Nothing ran on the lab.

**The test:** `TestSnapshotThreeVMs`, run by `tools/cloud/three-nodes.sh`. Three FreeBSD 15.1
VMs, each with its own pool and a dataset for control, journal and data; a Rocky 9 VM whose
stock kernel mounts the volume at A and at C ([Lab mount](../../../design/Lab-mount.md)); one etcd
on the host. The daemons run as a user of their own, so root can be the recovery
administrator. The [hold tool](../../../spec/Backup-policy/05-hold-tool.md) runs as that user on every host.

| Step | What happened | Seen |
| --- | --- | --- |
| 1 | A set was requested right after two programs had begun to write, one at each mount | A's records: REQUESTED, CUT, nine hold-acks, RELEASED. The set brings back every file that a program was told is done before the gate closed, none that was begun under HELD or later, no gap and no wrong text; the last file of a program may be there and still be empty. The gate closed in the middle of both programs; they went on by themselves after the release, and so did two writes begun under HELD |
| 2 | The nine held snapshots were copied off the hosts, checked by `restore.Validate` as after the loss of all nodes, sealed, and released to that backup by root (REPLACE) | The release record (kind 26) moves the pins to the backup at the floors of the cut; A and B both have it, and A still reports the set as pinned. The table of pins itself was not looked at. Refused: the daemon's own user, and an inventory that lacks a component |
| 3 | Two more files after the cut, through A and through C | Both mounts show all files; the set has neither. After the power cut below, A's newest checkpoint has both |
| 7, deadlines | `gate_ms` 1, `cut_ms` 1, `hold_ms` 2,000; and an abort by the operator | Each ends ABORTED with its reason, and a client writes again. Pins stay only where a CUT was written, until a DISCARD with its approval. Refused: a late hold-ack, a REPLACE of an aborted set, a used set with another request, a barrier beside two pinned sets |
| 7, crash | A's VM lost its power under HELD, with three hold-acks sent and a write waiting at C | The write ended with an I/O error, not as done. A's pool is healthy, all nine snapshots are held and can be read. A and B have REQUESTED and CUT and no end |

**Not shown:**

- **The end of a set after a crash of A.** Only the next sequencer writes ABORTED (`restart`),
  and a node that ran before stays out of this volume until `9d5` and `ad5`. The simulator has it.
- **A crash in the other phases.** They last a fraction of a second. The deadline tests stop there, a crash did not.
- Step 3 asks for the later writes on all three nodes. Looked at were A's checkpoint and both mounts, not B's disk.
- Time: the VMs are emulated, on one machine with one disk. A power cut there loses the VM's memory, not the host's.

## What a Linux client feels

One run: HELD 3 s after the request, all nine snapshots held after 14 s, RELEASED after 19 s.

- **A new file waits until the release**, here 10 to 20 s; the kernel asks again every 5 s or so.
- **Names in a directory wait too, while a new file is waiting in it.** Linux holds the
  directory's lock until its CREATE has an answer (seen in the kernel stack of `cat`:
  `open_last_lookups`). In a run whose set was left to its deadline, `cat` waited the whole 2 minutes.
  It is so with any NFS server that delays a CREATE. The mount's options decide about names
  that the client looked up before (Rocky 9, under HELD):

  | Command in that directory | The test's options (`noac,lookupcache=none`) | Default options |
  | --- | --- | --- |
  | `cat` or `stat` of a name looked up before | waits for the release | goes on |
  | `cat` of a name not looked up before | not tried | waits |
  | `ls` | waits | waits |
  | `stat` of the directory itself | goes on | goes on |

  That is no advice to use the default options: whether A's and C's clients then see each other's
  changes in time was not tested.
- **A file that is open can be read on**: 11 reads under HELD at each mount, the slowest 3 s, behind a waiting change.

So the time under HELD is a pause for programs that open or list files. Keep it short: have the hold
tool ready on every host before the barrier, and set `hold_ms` to what it needs, not to the cap.
