# Old workspaces on a local pair of VMs (old-pair-20261226-r3)

**Local pair, not f3.** 2026-12-26, task fl5, condition D6 of
[old workspaces](../../../spec/Durability/06-old-workspaces.md#not-done). The rules and the steps are those of the
[run sheet](../../Old-workspaces-pair.md). FreeBSD with ZFS and Rocky ran as two VMs on one laptop: `nfs-serve` in a jail under
`nfs-supervise`, a dataset with a quota of 256 MiB, `"remove_old_workspaces": true`. Program: commit `658db510d846eeb593a79b05af078a2d926272cc`.

**Verdict of `old_workspaces_judge.py`: PASS.** 287 files with 71902799 bytes were acknowledged before the volume got `ENOSPC`.
All of them had their SHA-256 after each start.

- DATA AND EVIDENCE right: no file is lost, and what had to go or to stay did
- TIME within 15 s at each start but those that are only measured
- TIME second-kill, measured: served after up to 13 s, within 15. The older evidence was gone up to 8.3 s after the first signal

| Start | PID | Workspaces before, after | Free MiB when it serves, when settled | Stop, at most s | Start, at most s | CPU s | Waiting for the disk | Removed, by the log | Files the same |
|---|---:|---|---|---:|---:|---:|---:|---|---:|
| `begin` | 1576 | 0, 1 | 256.0, 255.9 | - | 1 | 0.1 | 0.0 | - | - |
| `clean-1` | 2148 | 1, 1 | 32.1, 108.0 | 2 | 5 | 2.1 | 0.2 | UUID-1 (STOPPED) | 287 |
| `clean-2` | 2863 | 1, 1 | 31.9, 107.7 | 1 | 6 | 2.0 | 0.2 | UUID-2 (STOPPED) | 287 |
| `clean-3` | 3570 | 1, 1 | 32.0, 107.7 | 1 | 6 | 2.0 | 0.2 | UUID-3 (STOPPED) | 287 |
| `kill` | 4309 | 1, 2 | 31.9, 31.7 | - | 5 | 2.0 | 0.2 | - | 287 |
| `clean-4` | 4992 | 2, 1 | 31.9, 107.7 | 1 | 6 | 2.1 | 0.2 | UUID-4 (WORKSPACE), UUID-5 (STOPPED) | 287 |
| `snapshot` | 5700 | 1, 1 | 31.4, 31.6 | 1 | 5 | 2.0 | 0.2 | UUID-6 (STOPPED) | 287 |
| `freed` | 7630 | 1, 1 | 31.7, 107.7 | - | 5 | 1.9 | 0.2 | UUID-7 (STOPPED) | 287 |
| `first-kill` | 8361 | 1, 2 | 31.7, 31.7 | - | 6 | 2.0 | 0.2 | - | 287 |
| `second-kill` | 9085 | 2, 2 | 32.2, 31.7 | - | 13 | 2.0 | 0.1 | UUID-8 (WORKSPACE) | 287 |
| `written` | 11795 | 2, 2 | 299.8, 370.9 | - | 8 | 4.1 | 0.0 | UUID-9 (WORKSPACE) | 287 |
| `clean-5` | 12857 | 2, 1 | 284.4, 457.5 | 3 | 8 | 4.1 | 0.0 | UUID-10 (WORKSPACE), UUID-11 (STOPPED) | 287 |

Times count one second more than was read, since the clock has whole seconds. The limits are 15 s for a stop and 15 s for a start.
CPU is the daemon's own time by `ps` when it began to serve; disk is what `zpool iostat` counted as waiting on the disk in that time. The VM has 2 CPUs, and SHA-256 of 256 MiB took it (user, system) 0m0.923s 0m0.049s.

What else ran, at the start and the end of each step. The VMs' own load does not show what the laptop did beside them; the CPU time that was taken from them does:

- LOAD begin: laptop 0.6 to 0.8, freebsd 0.2 to 0.2, rocky 0.0 to 0.2, 0.0 s stolen from Rocky, 0.1 s both VMs waited for a CPU of the laptop
- LOAD full: laptop 0.8 to 0.7, freebsd 0.2 to 0.2, rocky 0.2 to 0.2, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD clean-1: laptop 0.7 to 0.8, freebsd 0.2 to 0.4, rocky 0.2 to 0.1, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD clean-2: laptop 0.8 to 0.6, freebsd 0.4 to 0.3, rocky 0.1 to 0.1, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD clean-3: laptop 0.6 to 0.8, freebsd 0.3 to 0.3, rocky 0.1 to 0.1, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD kill: laptop 0.8 to 0.7, freebsd 0.3 to 0.2, rocky 0.1 to 0.1, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD clean-4: laptop 0.7 to 0.7, freebsd 0.2 to 0.2, rocky 0.1 to 0.0, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD snapshot: laptop 0.7 to 0.5, freebsd 0.2 to 0.1, rocky 0.0 to 0.0, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD held: laptop 0.5 to 0.4, freebsd 0.1 to 0.1, rocky 0.0 to 0.0, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD freed: laptop 0.4 to 0.3, freebsd 0.1 to 0.2, rocky 0.0 to 0.0, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD first-kill: laptop 0.3 to 0.4, freebsd 0.2 to 0.1, rocky 0.0 to 0.0, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD second-kill: laptop 0.4 to 0.4, freebsd 0.1 to 0.1, rocky 0.0 to 0.0, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD room: laptop 0.4 to 0.4, freebsd 0.1 to 0.1, rocky 0.0 to 0.0, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD writes: laptop 0.4 to 1.0, freebsd 0.1 to 0.3, rocky 0.0 to 0.4, 0.0 s stolen from Rocky, 0.1 s both VMs waited for a CPU of the laptop
- LOAD written: laptop 1.0 to 1.0, freebsd 0.3 to 0.3, rocky 0.4 to 0.3, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD clean-5: laptop 1.0 to 1.2, freebsd 0.3 to 0.5, rocky 0.3 to 0.3, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop
- LOAD end: laptop 1.2 to 1.2, freebsd 0.5 to 0.5, rocky 0.3 to 0.3, 0.0 s stolen from Rocky, 0.0 s both VMs waited for a CPU of the laptop

`held` is the second start after a snapshot. It is refused, as the spec says: the snapshot holds the space of what was removed. Without the
snapshot the next one, `freed`, serves. **So with the key on, a dataset that a snapshot job covers needs room for what the snapshots hold.**

`second-kill` is the slowest start there is: two killed workspaces, no room, and nothing free to go. The start waits 7 s before it takes the older one.
Its time is measured and makes no FAIL, as the sheet says; for the key it counts all the same. If the verdict says REFUSED, the export did not come back by itself.

`writes` is a kill while Rocky writes, on a larger quota, since a full volume takes no write: 2292 writes were acknowledged before it, and the next one was not.
`clean-5` removed the workspace of that daemon, after the question whether the journal has all that it knows.

**What it does not show:**

- **f3's disk speed**, and its pool that others use too. The times above are of a laptop's disk;
- **a removal at the dataset's own quota**: "full" here means that no command that grows the volume gets in. The reserve was still there when
  each removal began, so the way without a free block (`progress` instead of the rename) never ran. `TestZFSFullDatasets` has that way;
- a start after a kill **and** a snapshot, which the spec says is refused; bhyve, `pf` and a VNET jail; a power cut; a full history; other sizes of volume.

The key stays off by default. Whether this pair counts as D6's window is for the independent review to say.
