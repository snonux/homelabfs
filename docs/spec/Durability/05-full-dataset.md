# Durability and read freshness, part 5: a full dataset (el5)

> **What:** part 5 of [Durability and read freshness](../Durability.md), new in task el5
> (2026-12-24): what `nfs-serve` does on one node when the volume's dataset runs short of
> space. It builds [5.3 "Short of space"](../../design/Storage-core/02-formats-commands-checkpoint.md)
> (D13) for the single node. **When:** before changing what is refused on a full disk, how a
> start makes its workspace, or what a write costs on disk; and when a volume says that it is
> short of space or [no longer starts](#a-volume-that-no-longer-starts). **Sections:** The rule; The reserve; The start; Snapshots; What is decided
> otherwise than in 5.3; Tests; Not done. This summary is not normative; the text below
> decides.

## The rule

Before el5 the first write that met the end of a quota failed in the middle. The volume
stopped with `NFS3ERR_IO`, and no start had room for its new workspace. Now each command
asks the file system how much is free, before anything of it is written, the reservation
file of a new identity included:

| Command | It gets `NO_SPACE` (`NFS3ERR_NOSPC`) |
|---|---|
| Growing: create, mkdir, symlink, link, write and truncate to larger | below the whole reserve |
| What neither grows nor frees: setattr, rename, a write in place, a truncate that [gives back](#what-a-cut-gives-back) less than it takes (14 KiB); the pin of a file that is opened or looked up | about 1 MiB later, before the part for renames of open files. NFS reads then go on without a pin ([part 4](04-reads-of-a-full-history.md)) |
| An NFS client's rename of a file that it unlinks while it has it open (to a name that begins with `.nfs`) | later still: only the parts for the removes, the start and the stop are left |
| What frees: unlink, rmdir, rename over an existing name (not of [symlinks with long texts](#the-reserve)), a truncate that gives back more | only when the commit and the stop have no room; after a [forced start](#the-start) without `trim` only when it has none itself |
| release, reclaim, commit, stop | never by this rule |

So nothing that a client can repeat without end uses the room of the next start (review of
el5, F1; under a [snapshot](#snapshots) cuts use some, and their number ends with the data). There are only as many removes as names, and each has its room. The limits of the
journal's history are separate and older: there a rename still counts as growing, so on a
volume whose *history* is full the unlink of an open file is refused.

### What a cut gives back

A cut counts by the data that is stored behind the new end, and not by the size of the file (review of el5, G1):

- Only blocks with data count. A hole gives nothing back, and neither does a block of zeros, which the volume cannot tell from one.
- Only whole records of 128 KiB behind the new end count, unless the file is cut to nothing: ZFS keeps
  the record that the new end is in at its [size](#the-reserve) (measured).

The sums of the blocks in the index tell this. The disk is not asked, because ZFS says late what became free. So a cut that
the disk would have paid for can be refused about 1 MiB earlier than before, and never the other way round, but for snapshots.

### Where the rule is on

It is on for every volume with an NFS budget (`nfs-serve`, also under `nfs_csi`) and has no
key. `serve` and `mount` are unchanged. If the free space cannot be read, such a command
gets `IO` and nothing is written. The log says when the disk becomes short of space and when
it has room again; at the edge, large and small commands in turn can repeat the two lines.

## The reserve

It is worked out from what the volume holds (`internal/fsservice/disk_reserve.go`), so a small
volume has a small one. The parts, with the bounds they use:

| Part | Size |
|---|---|
| Commit of both layers, the journal's end, a clean stop | 4 MiB, the index (below; with `trim`: 2 KiB for each record of the catalog), and the releases and reclaims owed |
| **One** start with its new workspace; 0 with `trim`, which goes on from the kept one | the index once more, 16 KiB for each object that ever was, and the most that all payloads took at once |
| One remove of every name | 14 KiB for each name |
| Renames of open files | 272 KiB, and 12 KiB for each name, for at most 256 names |
| For what neither grows nor frees | 1 MiB |

**The index** counts by what each frame of the journal can leave in it (review of el5, G2):

| Frame | Bytes |
|---|---:|
| A mutation that changes one object that is there and no name: a write, a truncate, a setattr; and its commit | 512 each, and 1/32 of the data of a write, but not over 2,048 |
| Besides, the first write in each 256 KiB of a file, but for its first 256 KiB | 8,192, instead of the part for the data |
| Besides, a mutation of symlinks that are there; when a name goes, only if their texts are over 4,096 bytes together | the texts, twice |
| Every other | 2,048 |

A frame of the first kind puts new records in the place of old ones and leaves its receipt. That is two records of 120 bytes
together for two frames, so 60 for each. Pages that are half empty make 120 of it, and writing them anew without the old ones being free
yet 240. About 130 were measured. The 1/32 is for the sums of new blocks, 32 bytes for each 4 KiB, with the same air.

**Two such frames leave more than that** (review of gl5, J1 and J2). The sums are kept for 256 KiB together, in a record of 2 KiB however few of the
blocks have data, and two of these do not fit in a page of 4 KiB. So the first byte in a hole takes a page, and once more when it is written anew. The
first record of a file is in what its create counts. A symlink has its text of up to 4 KiB in its own record, so each setattr writes that anew. An
unlink does so too and counts nothing: the part for one remove has room for one text (measured by the review: 14,517 bytes with the longest names and texts, of 14,336, and the fixed 4 MiB pay the rest).

**A rename of a symlink over another writes both texts**, 32 to 33 KB with the longest ones (second look, K2). If they are longer together than one can be, 4,096 bytes, they count, and the rename is then
no remove for the rule above: it leaves the room of the next start, so it gets `NO_SPACE` where a setattr does. An unlink still works there, and so does `ln -sfn` with
usual texts. Measured with
the new count, on tmpfs: a byte in each 256 KiB of a file of 127 MiB takes 38 % of the index's bound, and 1,000 symlinks with the longest names
and texts, each changed once, 82 %. On ZFS, in the guest named below and with both sectors, the stop and the start each had just their bound, and all was there: with
two bytes in each 256 KiB of holes the index took 45 % of its bound, and with 400 such symlinks 87 and 89 %. A large file that is written from its start to its end now counts up to 3 % of its size more, twice.

**On ZFS a frame in place has 94 to 165 bytes left of its bound** of 539 to 575, that is 512 and its data: measured in the guest named below, with both sectors, in random histories
of about 900 such frames, of which the parts of the index that are there in any case are a large share. After 28,000 of them on tmpfs a frame took 144.

The start
reads the same from the journal as the running volume counts, so both have one number, and nothing on the disk changed for it.

**A payload** counts by its size, holes included: whole blocks of 4 KiB, or whole records of
128 KiB once it is larger than one, and 4 KiB for what the file system keeps for the file. A
file of more than one record has 16 KiB and 1/32 of its size besides, for its indirect
blocks. **A file that was cut counts by the largest size that it ever had**, up to one record of 128 KiB: 4 KiB alone while it is empty, and that size
again from its first byte on. ZFS keeps the record that large. Measured in a guest here (OpenZFS 2.2.2 on Linux), with sectors of 512 bytes and of 4 KiB,
after a `sync`:

| A file of 128 KiB | `compression=off` | `compression=on` |
|---|---:|---:|
| cut to 64 KiB | 131,584 | 67,072 and 70,144 |
| cut to a byte | 131,584 | 1,536 and 4,608 |
| cut to nothing | 512 | 512 |
| cut to nothing, then a byte written | 131,584 | 1,536 and 4,608 |

So with compression, and on other file systems, a cut file takes less than it counts. The reserve does not ask which of the two it is.
The start and the running volume count this from the journal, and nothing on the disk changed for it.
`TestZFSFullDatasets/cut-files` compares a whole volume. There 217 such files, cut without compression with sectors of 512 bytes, took 24,755,712
of the 25,837,568 bytes that are counted (95 %), and with sectors of 4 KiB 96 %. Before the change they counted by their new size, about a sixth of that.

By calculation the bound of a payload holds for ZFS with records of 8 to 128 KiB and sectors of up to 4 KiB.

**`copies=2` or `3` is not covered.** Everything then takes two or three times as much, and
the reserve does not know it. The start on the full dataset may fail there; the data stays
in the journal and opens with a larger quota. Nor are records over 128 KiB (the end of each
file takes a whole one: a file of 4 MiB and 5,000 bytes takes 5 MiB with records of 1 MiB), records
under 8 KiB, and RAID-Z with small blocks. Compression only takes less.

Measured, in bytes:

| | Object, of 16,384 | Frame of the second kind, of 2,048 | Start at its most, of its bound |
|---|---:|---:|---:|
| ZFS, sectors of 512 bytes (1) | up to 1,856 | up to 1,185 | empty files 10 %, 4 KiB 28 %, long names up to 31 %, 4 MiB 92 % |
| ZFS, sectors of 4 KiB (1) | up to 10,176 | up to 1,102 | empty files 28 %, 4 KiB 45 %, long names up to 47 %, 4 MiB 93 % |
| tmpfs, files of 4 KiB, names of 250 bytes | 4,103 | 1,168 | 40 % |
| tmpfs, symlinks with 4 KiB of text | | 1,849 | |

(1) Reported by the maintainer with `31518231`, all nine cases on each of two pools, which pass:
FreeBSD 15.1, quota of 96 MiB, records of 128 KiB, no compression. With a snapshot no case took
more than without. `copies=2` took 28 % and 41 % of twice the bound.

**Large files fill 98 % of the payload's bound, and that is not a thin margin.** Their data is
counted exactly, in whole records: 29,360,128 of the 29,396,480 bytes measured with sectors of
512 bytes. What is estimated is the rest: 36,352 bytes where the bound had 590,292, and 60,928 of
588,244 with sectors of 4 KiB, so 16 and 9 times as much. Both grow
with the file, so a larger one is no worse. Another record size is: with 16 KiB the pointers can take
1/64 of the data, all that the bound had then, and with 8 KiB 1/32. So the part is 1/32 now.

**What it costs.** Without `trim` the dataset must hold the payload three times: in the
journal, in the workspace and in the reserve, besides older workspaces, which only `remove_old_workspaces` deletes.
For 64 MiB of data on a dataset of 4 GiB the reserve is about 85 MB with 16 files of 4 MiB
(2 % of the dataset; 77 MB before the wider bounds), and about 281 MB with 3,584 files of
16 KiB, where the history ends (7 %; 204 MB before). There it only means that so much must
stay free. On a small dataset it is most of it: of 96 MiB with empty files 1,559 fit on tmpfs,
of 4 KiB 1,091, of 4 MiB 7.

**A long history still costs a small dataset its room, but far less than before** (review of el5, G2). Without `trim` the reserve
counts the index twice, for the stop and for the start, so a small write in place takes 2 KiB of it, and 8 KiB before. One file of 4 KiB on 48 MiB,
written over in place one byte at a time, gets `NO_SPACE` at write 14,136 with 67 % of the disk free; before it was write 4,967 with
90 %. An ordinary start is refused from about 22,000 on (by calculation; before from 11,000). The start took 4.0 MB of the 14.8 MB of its bound.
A history of creates, removes and opens counts as before, 2 KiB for each frame twice: it is right for new names. `trim` ends the matter.
Measured on tmpfs only.

`homelabfs nfs-status` has the number as `reserve_bytes`: what must be free for a growing
command, besides what the command itself takes. It is as of the last command, is answered
without the worker or a disk, and is absent while it is not known. What is left to grow is
the free space of the file system less this. The log of a start has all three numbers.

## The start

A start that needs a new workspace first compares the free space with a bound of what it will
take. With less than that it changes nothing in the volume and says

```text
not enough free space for a start: DIR has N bytes free and a start needs up to N for a new workspace, so N more: raise the quota or free space in the pool, and start again; nothing was changed, and all acknowledged data is in the journal. If there is no more space to get: [...] nfs-serve with --start-with-less-space tries it once. [...]
```

The bound is the second row of the table and 256 KiB; it is read from the journal, and only
when less than 4 GiB is free. With `remove_old_workspaces` the removal has read the whole journal
already, under the same lock, and the bound comes from that reading (task 6m5). Room to stop or to grow is not in it: no volume is refused for
being small, and one without room to grow starts and answers growing commands with
`NO_SPACE`.

**The bound is higher than what is really used**, 1.2 to 3.6 times on ext4. So a volume that was
filled by an older binary can be refused although the start would have fitted. That stays the
default: a start that fails in the middle leaves a part of a workspace behind, and the next
one has less room. No closer bound is proven: the difference is in the records, the sectors
and the index pages, which the journal does not tell. Only directories are not counted as
payload files any more.

**`nfs-serve --start-with-less-space`** lets such a start through (review of el5, F3). Use it when
there is no more space to get, and stop first what restarts the daemon: the flag is for one start,
and no configuration key does it. What may happen:

- It works. The volume serves reads, so the data can be copied out. Growing commands get `NO_SPACE`.
  **Removes work, so that room can be made** (review of el5, G3): unlink, rmdir, a rename over a name and a cut that gives back must leave only what
  they take themselves, 286 KiB, and not the 4 MiB and more for the commit and the stop. This holds until the daemon
  ends, also when the start itself had just enough room. The price: the stop may have no room for its commit, or a remove may meet
  the end of the disk and stop the volume. Either loses nothing that was acknowledged; the next start reads it from the
  journal. **But that next start can fail as well, and a forced one too**: then only more space helps, or what stands under
  [A volume that no longer starts](#a-volume-that-no-longer-starts). So copy out in the same run what you need. Remove large files first: a file under 14 KiB gives back less than its remove takes. What a remove frees is the payload in the present
  workspace. The bound of the next start stays, because it counts the most that was ever held.
  **With `trim` the flag does not do this** (review of gl5, J3): removes leave the room for the stop as always. A start from the kept workspace asks for no room,
  so nobody needs the flag for it, and a stop without room would end that: of 1,500 empty directories 572 could be removed, and then neither start worked.
- It runs out of space in the middle and ends. All acknowledged data is still in the journal. The
  part of a workspace that it leaves takes space, so the next try has less.

It takes away the question and the stop's part for removes, and nothing else: every write, sync and check is as in any start.

**Without `trim` a full volume opens again once, not twice** (review of el5, F2). Every start leaves
its workspace behind, and the reserve has room for one. The second start on the same full
dataset is refused, also after a supervisor's restart. Emptying the volume does not
help the client either: the reserve follows the most that the payloads ever took at once, so a
volume that was full and is empty may still refuse a small write. Use `trim` for a dataset with
a tight quota, or leave room for more starts. The key
[`remove_old_workspaces`](06-old-workspaces.md), off by default, lets each start remove the older workspace: then a full
volume opens again each time, and an emptied one takes writes again, but not as much as a new one.
The next start is still refused when a failed start or an older program left a workspace, or
while a snapshot holds the removed one.

### A volume that no longer starts

After removes with `--start-with-less-space`, without `trim`, a volume can be refused on its own disk though all its files are gone: the start builds a workspace from the whole
history. All that was acknowledged is in the journal. Do not delete anything in the volume by hand. In this order:

1. **Start it with the key [`remove_old_workspaces`](06-old-workspaces.md)**, if the last stop was clean. The start then removes the older workspaces first and has their
   space. With 1.2 MiB free and all files removed the ordinary start is refused, the forced one fails, and this one works. It deletes for good what the
   rule of that key allows. After a stop that failed for want of space it may be refused too.
2. **Raise the quota, or free space in the pool**, by at least what the refusal names. All acknowledged data is there then. The number does not get smaller by removes, so
   lower the quota again only as far as the key's removals gave space back.
3. **Copy the whole volume directory**, with the daemon stopped, to a dataset with more room, and start it there with the new path in the configuration. Keep the old one until
   the copy has served.
4. If nothing in it is wanted any more, make a new volume. This one's history does not get shorter without `trim`.

A forced start again on the same disk is no way out: when it fails it leaves a part of a workspace, and there is less room.

### A volume that an older build filled

**This build can refuse a volume that an older one filled and still opens** (second look at gl5, K1), because it counts a file that was cut by the largest size that it had. On 96 MiB
with 464 files of 100 KiB, each cut to 2 KiB, 45.7 MB were free and it wanted 70.9 MB. It changes nothing, and the older build opens the volume afterwards as before. Then:

- raise the quota, or free space in the pool, by what the refusal names; or
- start once with `--start-with-less-space`, which opened this volume; or
- go on with the older build until there is more space.

On ZFS without compression the new number is the right one, and the older build's start was the danger: there make room first. With
compression, and on other file systems, the start often fits and the flag is enough. So before a volume with cut files gets this build, look at its free space.

### Back to an older build

The builds before gl5 count 2 KiB for every frame. So one of them **can refuse to start a volume that this one filled** (review of gl5, J4): after 5,383 small
writes on 24 MiB it wanted 23.6 MB, and 16.7 MB were free. It changes nothing. With a larger quota it opens the volume with every byte, and so does this build after it.
Before going back on a full volume raise the quota, or use that build's `--start-with-less-space`.

## Snapshots

What a snapshot holds does not become free. `statfs` counts it as used, so on a dataset with
snapshots a remove gives nothing back at first, and itself takes up to 14 KiB. Growing
commands get `NO_SPACE` until the snapshots that hold the blocks are gone; nothing here
destroys one. The reserve has room for one remove of every name for that case. A truncate
that would give back more than it takes goes on too, and under a snapshot it does not, so many
cuts there can use the room of the next start; there are at most as many as there is data in units of 14 KiB. Cuts in holes
do not (they stand at the line of [what frees nothing](#what-a-cut-gives-back)). If others take the room, removes get `NO_SPACE` as well, the volume keeps serving reads, and it needs
space from outside. Without `trim` the journal and the old workspaces keep their space too, so
a remove frees only the payload in the present workspace.

## What is decided otherwise than in 5.3

- The size follows the content and not the hard limits of a layer. 5.3 shrinks the commit
  interval for a small volume; here nothing else changes with the size.
- There is one threshold for the dataset, not one for each of a journal and a store dataset.
  If somebody mounts two file systems, each must hold the whole reserve.
- Removes may use the part for the next start. If others fill the pool, a remove is all that a
  client can do. By clients alone it is not used, but for cuts under a snapshot (above).
- What neither grows nor frees passes as in 5.3, but only until its own small part is used up. 5.3
  lets it use the whole reserve. The unlink of an open file has a part of its own.

## Tests

`gl5_review_test.go` in both packages has the attacks of the review of gl5; `TestTheWaysOutOfAVolumeWithoutFiles` in `internal/daemoncli` holds the first three ways out.

`disk_index_test.go` in `internal/fsservice`: a start on just the bound after thousands of commands in place, and the same number
from the journal and the running volume.

`disk_reserve_test.go` in `internal/fsservice`: a tmpfs filled with large, empty and long-named
files, stopped or killed, started on the same disk and emptied; the same with a disk that
takes back whatever is freed, as a snapshot does; others that fill the disk; `EDQUOT` at each
single write of a start, commands and a stop; a tmpfs that ends at each of 48 sizes, so that
the index meets it too; `trim`. `start_room_test.go` in `internal/daemoncli`: the same over NFS
with the real daemon, and the refused start, which leaves every name, size and time as it was.

`el5_review_test.go` in both packages has the attacks of the independent review. Its
`TestKnownGapFL5_*` tests hold what F2 found, which is so by default. With `remove_old_workspaces` it is
otherwise: `TestReviewEl5F2_*` in `internal/daemoncli/oldworkspaces_test.go`.

`TestZFSFullDatasets` (`internal/daemoncli`) is run by hand on ZFS, all cases in one call
([how](../../Test-automation.md#small-files-on-a-full-zfs-dataset-task-el5)): empty, small and
large files, long names, records of 8 KiB, 16 KiB and 1 MiB, `copies=2` and a snapshot. It fills a volume, opens it again, reads all
back, and prints what was used beside each bound and beside their sum. The normal tests run
the same on a small tmpfs.

`tight_space_test.go` in `internal/daemoncli`: removes after starts with `--start-with-less-space`, down to the end of the space, and the
next start has exactly the rest. `disk_cut_test.go` in `internal/fsservice`: what a cut gives back.

## Not done

- **On ZFS** the maintainer's runs all opened again on the full dataset with every acknowledged
  byte: over NFS with `790eac20` (`NFS3ERR_NOSPC` after 30,015,488 bytes), and the cases above. Not
  measured there yet: records other than 128 KiB, and files over 4 MiB. Near a quota's end
  `statfs` was at most about 0.12 MiB late with synced appends; far from it up to 39 MiB, which
  matters only if others fill the pool at once.
- `df` on the client shows the logical budget, not the reserve: it can show free space while
  writes get `NO_SPACE`. `nfs-status` has both numbers.
- Others can take the space between the question and the write. Then the volume stops as
  before; it loses nothing, and opens again with room.
- `NO_SPACE` does not tell the client which limit it met; the log does.
- `serve`, `mount` and the distributed core do not have this reserve.
