# Review of 3d5: NFS reads without a durable pin

> **What:** independent durability review, round 1, of
> `origin/3d5-reads-without-pins` at `97eaf7ce`, its own commits only
> (`82f15b55`, `5de3034d`, `a4fa17b6` and the merges). Report only, no code
> changed. **When:** before 3d5 is merged.
> **Sections:** Verdict; Findings; The questions; Measurements; Mutants; Checks
> run; Not checked.

## Verdict

**PASS.** I found no way to make a read return wrong, torn or another file's
bytes, to lose a file that still has a name, or to give a client `STALE` where
it got data before. The default path is unchanged.

## Findings

Blocking: none.

Non-blocking:

- **N1. One half of the service's guard has no test.** `onlyReads` refuses the
  mark for an open that truncates. Without `&& !c.Flags.Truncate` all tests
  pass. The code is right, and the NFS front end never sends such an open. Add
  an open with read-only access and `Truncate` to `TestUnpinnedIsOnlyForReaders`.
- **N2. The running daemon does not say whether the setting is on.** Neither its
  ready line, its log nor `nfs-status` shows `nfs_unpinned_reads`. For a gate
  run, only the configuration file proves which way was measured. One field or
  one log line would do.

## The questions

### 1. What the pin protected

| Case | With the setting | What the client sees |
|---|---|---|
| Opened, then unlinked by this client | Linux renames the open file (`.nfs…`), so it keeps a name and is never reclaimed | data, as before |
| Unlinked by another client or on the server | the front end answers `STALE` for every object without a name | `STALE`; also before 3d5, and also with a pin |
| Reclaim beside a running read | the service has one worker, so a read and a reclaim never overlap; a reap skips every object with a lifetime in memory and then asks the front end what it holds | no difference |
| Restart in the middle of a read | the file has its name: the same handle works again. It has none: it is reclaimed at the start | data, or `STALE` as before |
| Handle kept for hours, its reference dropped long ago | object IDs are never used again, so it leads to its own file or to `STALE` | as before |
| WRITE through such a handle | the open for writing journals a pin first, which then covers the readers too | as before |
| COMMIT, SETATTR | work on the object, need no reference | as before |
| Snapshot, trim | neither reads handle pins of an NFS volume; a trim removes only segments behind a checkpoint | as before |

`STALE` for a removed file is what NFSv3 asks for. Pods and SQLite on one mount
do not meet it, because of the rename above. After a crash the pin of a nameless
file kept only its space, not its use: 11 to 16 such leftovers per volume after
ten kills with the setting, 23 to 25 without.

The gate G1–G10 expects nothing else. No workload gets a new answer. The number
of empty files in G4 stays at 2,867 (window 2,839 to 2,895), because a create
keeps its pin.

A live handover or a second node that serves these reads needs the setting off.
The design says so, and neither exists today.

### 2. Wrong, reclaimed or torn bytes

None found. The stress ran six volumes over NFS, four with the setting. Each had
four clients at once, room for only 5 references and 3 open handles, and 10
SIGKILLs. Every block names its file and version. In 27,000 reads, among 2,700
renames over a file and 1,100 removes, there was no wrong byte, no read of a
removed file, no `STALE` for a file with a name and no lost acknowledged write.
It also passes with `-race`. Blocks cannot be used again during a read, because
the reclaim that frees them waits for the same worker.

### 3. Other front ends and the default

- The switch is the daemon key `nfs_unpinned_reads`, false by default. It
  reaches only the NFS front end, which marks LOOKUPs that take a reference and
  opens for reading only.
- The service refuses the mark (`EINVAL`) for every other operation and under
  controlled views. FUSE and the 9p bridge never set it.
- Default unchanged: 12 random runs, with and without a reclaim policy, wrote
  byte for byte the same journal and gave the same answers as main at
  `bc809382` (Trim off; with Trim on the frames cannot be compared).

### 4. Crashes, model, mutants

- **Power cut at every step.** A file is read without a pin, unlinked, read
  again, optionally opened by a writer late, and released; the power fails at
  each changing I/O step in turn. 1,376 cuts, with unsynced data lost, kept or
  mixed, half of them with the setting. After each restart the file had its name
  and its bytes, or it was gone. A removal that had been synced never came back.
  A file that was only read never stayed behind as an orphan. In 82 of the
  cuts the start refused a torn journal tail; that is the design, and it happens
  with and without a pin.
- **The branch's random model** with 60 volumes instead of its default: ok.
- **Mutants:** below.

### 5. A volume of an older version

Main at `bc809382` and the branch, with and without the setting, took turns on
the same volume: 36 stages, each ended by a kill or a clean stop, Trim off and
on. Every start worked in both directions, every file was right and removed files
were `STALE`. An old pin that a crash left active still turns its file into an
orphan when the file is removed later. That is the known limit D45-1; the setting
adds none and does not clean up old ones.

## Measurements

Over NFS with the daemon's own limits (64 MiB, 16,384 operations), Trim off, a
volume filled with empty files until refused, then LOOKUP and READ of every file
after each of three restarts, then removes:

| Setting | Files | Refused reads | Frames of the three copies | Removes after |
|---|---|---|---|---|
| off | 2,867 | 0 | 770, 0, 0 | 256 |
| on | 2,867 | 0 | 0, 0, 0 | 1,024 |

## Mutants

28 mutants of `execute.go`, `lifetimes.go`, `journal_budget.go`, `service.go`,
`mutation.go`, `controlled.go`, the front end and the daemon keys. The branch's
own tests kill 25. The three survivors:

- `onlyReads` without the truncate check: N1.
- The controlled apply asking without a pin: no effect, its pin is there already.
- `referenced` without `|| need == unpinned`: no effect, the result is the same.

A reap that ignores readers without a pin is killed by the branch's model, by my
power cuts and by my stress.

## Checks run

- On the branch: `fsservice` (453 s alone), `nfsfront`, `daemoncli`,
  `nfsbudget`, `storage`, `fsapi`, `metrics`, `admin`: ok. `fsservice` first hit
  Go's default limit of 10 minutes, in the small-limits tests of ub5, while my
  probes ran beside it. A slow machine needs `-timeout`.
- `-race`: the branch's new tests and my stress: ok.
- `go vet` of `fsservice`, `nfsfront`, `daemoncli`, `fsapi`, for Linux and
  FreeBSD: ok.
- Trial merge with `origin/main` at `64ec2e13`: no conflict.

## Not checked

FreeBSD and ZFS runs, the lab, a real Linux NFS client (the rename of open files
is known client behaviour, not tested here), a power cut below a real NFS server
(the cuts run on simulated disks under the service, the NFS runs use SIGKILL),
and `crap-check.sh` (not available here).
