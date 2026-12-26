# Old workspaces on a local pair of VMs (old-pair-20261226-r1)

**Local pair, not f3.** 2026-12-26, task fl5, condition D6 of
[old workspaces](../../../spec/Durability/06-old-workspaces.md#not-done). The rules and the steps are those of the
[run sheet](../../Old-workspaces-pair.md). FreeBSD with ZFS and Rocky ran as two VMs on one laptop: `nfs-serve` in a jail under
`nfs-supervise`, a dataset with a quota of 256 MiB, `"remove_old_workspaces": true`. Program: commit `ff4b05421dfb9c65747ce9651a95e743e25550e5`.

**The times of this run are not reliable (added by hand after the run).** The laptop was not quiet: about 13 forgotten loops of
other tests ran beside both VMs (load 11 to 12 on 8 cores). So the starts of 50 to 55 s are no measure of the product, and the `READS` lines
below cannot tell the product's work from that load. What the run shows of the data, the removal and the logs does not depend on it.
The run is to be repeated on a quiet laptop.

**Verdict of `old_workspaces_judge.py`: FAIL.** 289 files with 72206896 bytes were acknowledged before the volume got `ENOSPC`.

- WRONG clean-1: the start took up to 55 s, over 15
- WRONG clean-2: the start took up to 50 s, over 15
- WRONG clean-3: the start took up to 50 s, over 15
- WRONG kill: the start took up to 50 s, over 15
- WRONG clean-4: the start took up to 51 s, over 15
- WRONG snapshot: the start took up to 50 s, over 15
- WRONG freed: the start took up to 51 s, over 15
- READS clean-1: 55 s, of them 34.7 s CPU of the daemon, VM idle 48%, 0.4 operations waiting for the disk on average: the product's own work on the CPU, which grows with the volume; compare the CPU of this VM (cpu_of_sha256_256mib)
- READS clean-2: 50 s, of them 35.2 s CPU of the daemon, VM idle 45%, 0.3 operations waiting for the disk on average: the product's own work on the CPU, which grows with the volume; compare the CPU of this VM (cpu_of_sha256_256mib)
- READS clean-3: 50 s, of them 34.6 s CPU of the daemon, VM idle 46%, 0.3 operations waiting for the disk on average: the product's own work on the CPU, which grows with the volume; compare the CPU of this VM (cpu_of_sha256_256mib)
- READS kill: 50 s, of them 35.1 s CPU of the daemon, VM idle 44%, 0.3 operations waiting for the disk on average: the product's own work on the CPU, which grows with the volume; compare the CPU of this VM (cpu_of_sha256_256mib)
- READS clean-4: 51 s, of them 35.6 s CPU of the daemon, VM idle 45%, 0.3 operations waiting for the disk on average: the product's own work on the CPU, which grows with the volume; compare the CPU of this VM (cpu_of_sha256_256mib)
- READS snapshot: 50 s, of them 35.4 s CPU of the daemon, VM idle 45%, 0.3 operations waiting for the disk on average: the product's own work on the CPU, which grows with the volume; compare the CPU of this VM (cpu_of_sha256_256mib)
- READS freed: 51 s, of them 35.7 s CPU of the daemon, VM idle 45%, 0.3 operations waiting for the disk on average: the product's own work on the CPU, which grows with the volume; compare the CPU of this VM (cpu_of_sha256_256mib)

| Start | PID | Workspaces before, after | Free MiB when it serves, when settled | Stop, at most s | Start, at most s | CPU s | Waiting for the disk | Removed, by the log | Files the same |
|---|---:|---|---|---:|---:|---:|---:|---|---:|
| `begin` | 2339 | 0, 1 | 256.0, 255.9 | - | 1 | 0.2 | 0.1 | - | - |
| `clean-1` | 3099 | 1, 1 | 30.5, 107.1 | 5 | 55 | 34.7 | 0.4 | UUID-1 (STOPPED) | 289 |
| `clean-2` | 7168 | 1, 1 | 30.7, 107.1 | 1 | 50 | 35.2 | 0.3 | UUID-2 (STOPPED) | 289 |
| `clean-3` | 10879 | 1, 1 | 30.7, 107.1 | 1 | 50 | 34.6 | 0.3 | UUID-3 (STOPPED) | 289 |
| `kill` | 14683 | 1, 2 | 30.7, 30.7 | - | 50 | 35.1 | 0.3 | - | 289 |
| `clean-4` | 18249 | 2, 1 | 30.7, 107.1 | 1 | 51 | 35.6 | 0.3 | UUID-4 (WORKSPACE), UUID-5 (STOPPED) | 289 |
| `snapshot` | 22048 | 1, 1 | 30.3, 30.7 | 1 | 50 | 35.4 | 0.3 | UUID-6 (STOPPED) | 289 |
| `freed` | 27550 | 1, 1 | 30.7, 107.1 | - | 51 | 35.7 | 0.3 | UUID-7 (STOPPED) | 289 |

Times count one second more than was read, since the clock has whole seconds. The limits are 15 s for a stop and 15 s for a start.
CPU is the daemon's own time by `ps` when it began to serve; disk is what `zpool iostat` counted as waiting on the disk in that time. The VM has 2 CPUs, and SHA-256 of 256 MiB took it (user, system) 0m2.210s 0m0.816s.

`held` is the second start after a snapshot. It is refused, as the spec says: the snapshot holds the space of what was removed. Without the
snapshot the next one, `freed`, serves. **So with the key on, a dataset that a snapshot job covers needs room for what the snapshots hold.**

**What it does not show:**

- **f3's disk speed**, and its pool that others use too. The times above are of a laptop's disk;
- **a removal at the dataset's own quota**: "full" here means that no command that grows the volume gets in. The reserve was still there when
  each removal began, so the way without a free block (`progress` instead of the rename) never ran. `TestZFSFullDatasets` has that way;
- a start after a kill **and** a snapshot, which the spec says is refused; bhyve, `pf` and a VNET jail; a power cut; a kill while a client
  writes; a full history; other sizes of volume.

The key stays off by default. Whether this pair counts as D6's window is for the independent review to say.
