# Old workspaces on a local pair of VMs (old-pair-20261226-r2)

**Local pair, not f3.** 2026-12-26, task fl5, condition D6 of
[old workspaces](../../../spec/Durability/06-old-workspaces.md#not-done). The rules and the steps are those of the
[run sheet](../../Old-workspaces-pair.md). FreeBSD with ZFS and Rocky ran as two VMs on one laptop: `nfs-serve` in a jail under
`nfs-supervise`, a dataset with a quota of 256 MiB, `"remove_old_workspaces": true`. Program: commit `ff4b05421dfb9c65747ce9651a95e743e25550e5`.

**The laptop was quiet (added by hand after the run):** its load, read every 5 s, was at most 0.64 on 8 cores. The run before,
r1 of the same day with the same program, had a load of 11 to 12 beside it and starts of 50 to 55 s; its times count for nothing.

**Verdict of `old_workspaces_judge.py`: PASS.** 289 files with 71923279 bytes were acknowledged before the volume got `ENOSPC`.
All of them had their SHA-256 after each start.

| Start | PID | Workspaces before, after | Free MiB when it serves, when settled | Stop, at most s | Start, at most s | CPU s | Waiting for the disk | Removed, by the log | Files the same |
|---|---:|---|---|---:|---:|---:|---:|---|---:|
| `begin` | 1741 | 0, 1 | 256.0, 255.9 | - | 2 | 0.1 | 0.0 | - | - |
| `clean-1` | 2312 | 1, 1 | 31.8, 107.8 | 1 | 9 | 6.8 | 0.1 | UUID-1 (STOPPED) | 289 |
| `clean-2` | 3454 | 1, 1 | 31.7, 107.8 | 1 | 9 | 6.8 | 0.1 | UUID-2 (STOPPED) | 289 |
| `clean-3` | 4472 | 1, 1 | 31.7, 107.8 | 1 | 9 | 6.7 | 0.1 | UUID-3 (STOPPED) | 289 |
| `kill` | 5503 | 1, 2 | 32.1, 31.7 | - | 9 | 6.7 | 0.1 | - | 289 |
| `clean-4` | 6488 | 2, 1 | 31.7, 107.8 | 1 | 9 | 6.9 | 0.1 | UUID-4 (WORKSPACE), UUID-5 (STOPPED) | 289 |
| `snapshot` | 7516 | 1, 1 | 31.3, 31.7 | 1 | 10 | 6.9 | 0.1 | UUID-6 (STOPPED) | 289 |
| `freed` | 9916 | 1, 1 | 32.0, 107.8 | - | 9 | 6.8 | 0.1 | UUID-7 (STOPPED) | 289 |

Times count one second more than was read, since the clock has whole seconds. The limits are 15 s for a stop and 15 s for a start.
CPU is the daemon's own time by `ps` when it began to serve; disk is what `zpool iostat` counted as waiting on the disk in that time. The VM has 2 CPUs, and SHA-256 of 256 MiB took it (user, system) 0m0.898s 0m0.104s.

`held` is the second start after a snapshot. It is refused, as the spec says: the snapshot holds the space of what was removed. Without the
snapshot the next one, `freed`, serves. **So with the key on, a dataset that a snapshot job covers needs room for what the snapshots hold.**

**What it does not show:**

- **f3's disk speed**, and its pool that others use too. The times above are of a laptop's disk;
- **a removal at the dataset's own quota**: "full" here means that no command that grows the volume gets in. The reserve was still there when
  each removal began, so the way without a free block (`progress` instead of the rename) never ran. `TestZFSFullDatasets` has that way;
- a start after a kill **and** a snapshot, which the spec says is refused; bhyve, `pf` and a VNET jail; a power cut; a kill while a client
  writes; a full history; other sizes of volume.

The key stays off by default. Whether this pair counts as D6's window is for the independent review to say.
