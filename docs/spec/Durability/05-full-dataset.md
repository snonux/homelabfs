# Durability and read freshness, part 5: a full dataset (el5)

> **What:** part 5 of [Durability and read freshness](../Durability.md), new in task el5
> (2026-12-24): what `nfs-serve` does on one node when the volume's dataset runs short of
> space. It builds [5.3 "Short of space"](../../design/Storage-core/02-formats-commands-checkpoint.md)
> (D13) for the single node. **When:** before changing what is refused on a full disk, how a
> start makes its workspace, or what a write costs on disk; and when a volume says that it is
> short of space. **Sections:** The rule; The reserve; The start; Snapshots; What is decided
> otherwise than in 5.3; Tests; Not done. This summary is not normative; the text below
> decides.

## The rule

Before el5 the first write that met the end of a quota failed in the middle. The volume
stopped with `NFS3ERR_IO`, and no start had room for its new workspace. Now each command
asks the file system how much is free, before anything of it is written, the reservation
file of a new identity included:

| Command | When there is too little |
|---|---|
| Growing: create, mkdir, symlink, link, rename, write, truncate to larger | `NO_SPACE` (`NFS3ERR_NOSPC`) below the whole reserve |
| setattr; the pin of a file that is opened or looked up | the same, 1 MiB later. NFS reads then go on without a pin ([part 4](04-reads-of-a-full-history.md)) |
| unlink, rmdir, truncate to smaller | only when the commit and the stop have no room |
| release, reclaim, commit, stop | never by this rule |

It is on for every volume with an NFS budget (`nfs-serve`, also under `nfs_csi`) and has no
key. `serve` and `mount` are unchanged. If the free space cannot be read, such a command
gets `IO` and nothing is written. The log says once that the disk is short of space, and
once that it has room again.

## The reserve

It is worked out from what the volume holds (`internal/fsservice/disk_reserve.go`), so a small
volume has a small one. The parts, with the bounds they use:

| Part | Size |
|---|---|
| Commit of both layers, the journal's end, a clean stop | 4 MiB, 1 KiB for each frame of the journal (with `trim`: for each record of the catalog), and the releases and reclaims owed |
| One start with its new workspace; 0 with `trim`, which goes on from the kept one | 1 KiB for each frame, 16 KiB for each object that ever was, and the most that all payloads took at once |
| One remove of every name | 10 KiB for each name |
| For setattr and pins | 1 MiB |

A payload counts by its size, holes included, in blocks of 4 KiB, and in records of 128 KiB
once it is larger than one.

Measured on tmpfs (`TestZFSSmallFiles`, below): 4.1 KiB for each object, and in the index
635 bytes for each frame with empty files, 879 with files of 4 KiB and 964 with new
directories whose names have 250 bytes. So the bound for an object is wide there, and the one
for a frame has only 6 % to spare.

**What it costs.** Without `trim` the dataset must hold the payload three times: in the
journal, in the workspace and in the reserve, besides older workspaces, which nobody deletes.
Measured on tmpfs: 13.4 MiB of data fit in 48 MiB, 57 files of 300 KiB in 64 MiB, and only 890
empty files in 40 MiB, of which 36 MiB stayed in reserve. With `trim`: 69 files of 300 KiB in
48 MiB, with a reserve of 6.4 MiB.

`homelabfs nfs-status` has the number as `reserve_bytes`: what must be free for a growing
command, besides what the command itself takes. It is as of the last command, is answered
without the worker or a disk, and is absent while it is not known. What is left to grow is
the free space of the file system less this. The log of a start has all three numbers.

## The start

A start that needs a new workspace first compares the free space with a bound of what it will
take. With less than that it changes nothing in the volume and says

```text
not enough free space for a start: DIR has N bytes free and a start needs up to N for a new workspace, so N more: raise the quota or free space in the pool, and start again; nothing was changed, and all acknowledged data is in the journal
```

The bound is the second row of the table and 256 KiB; it is read from the journal, and only
when less than 1 GiB is free. Room to stop or to grow is not in it: no volume is refused for
being small, and one without room to grow starts and answers growing commands with
`NO_SPACE`. The bound is higher than what is really used, up to about twice for many small
files. So a volume that was filled by an older binary can be refused although the start might
just have fitted. That is the safe side: a start that fails in the middle leaves a part of a
workspace behind, and the next one has less room.

## Snapshots

What a snapshot holds does not become free. `statfs` counts it as used, so on a dataset with
snapshots a remove gives nothing back at first, and itself takes about 10 KiB. Growing
commands get `NO_SPACE` until the snapshots that hold the blocks are gone; nothing here
destroys one. The reserve has room for one remove of every name for that case. If others
take that too, removes get `NO_SPACE` as well, the volume keeps serving reads, and it needs
space from outside. Without `trim` the journal and the old workspaces keep their space too, so
a remove frees only the payload in the present workspace.

## What is decided otherwise than in 5.3

- The size follows the content and not the hard limits of a layer. 5.3 shrinks the commit
  interval for a small volume; here nothing else changes with the size.
- There is one threshold for the dataset, not one for each of a journal and a store dataset.
  If somebody mounts two file systems, each must hold the whole reserve.
- Removes may use the part for the next start. Growing commands never do, so it is used up
  only if others fill the pool; then a remove is all that a client can do.

## Tests

`disk_reserve_test.go` in `internal/fsservice`: a tmpfs filled with large, empty and long-named
files, stopped or killed, started on the same disk and emptied; the same with a disk that
takes back whatever is freed, as a snapshot does; others that fill the disk; `EDQUOT` at each
single write of a start, commands and a stop; a tmpfs that ends at each of 48 sizes, so that
the index meets it too; `trim`. `start_room_test.go` in `internal/daemoncli`: the same over NFS
with the real daemon, and the refused start, which leaves every name, size and time as it was.

`TestZFSSmallFiles` (`internal/daemoncli`) is run by hand on an empty ZFS dataset
([how](../../Test-automation.md#small-files-on-a-full-zfs-dataset-task-el5)). It fills the volume
with small files, opens it again, reads all back, and prints what each object and frame took
beside the bounds. The normal tests run the same on a small tmpfs.

## Not done

- **On ZFS one run is reported**, by the maintainer with `790eac20` (FreeBSD 15.1, quota of
  96 MiB): `NFS3ERR_NOSPC` after 30,015,488 bytes, and the volume opened again on the full
  dataset with every acknowledged byte. The bounds for an object and a frame are worked out
  for its records and metadata, and not measured there. Near a quota's end `statfs` was at most about 0.12 MiB late with synced appends;
  far from it up to 39 MiB, which matters only if others fill the pool at once.
- Others can take the space between the question and the write. Then the volume stops as
  before; it loses nothing, and opens again with room.
- `NO_SPACE` does not tell the client which limit it met; the log does.
- `serve`, `mount` and the distributed core do not have this reserve.
