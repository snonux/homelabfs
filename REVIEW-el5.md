PASS with conditions (790eac20); second look at 164e2ad9 below: PASS with conditions

# Independent review of el5-full-dataset 790eac20

**What:** the reserve of a full dataset for `nfs-serve` on one node, against
`docs/spec/Durability/05-full-dataset.md` and 5.3 "Short of space". No product code was
changed. **Tests:** branch `el5-review-tests`, afd1934e: `internal/fsservice/el5_review_test.go`
and `internal/daemoncli/el5_review_test.go`. `TestReviewEl5F<N>_*` are the findings and red;
the others are guards and green. Run on tmpfs and on ext4 in a loop device. **There was no
ZFS here:** what this report says about ZFS is worked out, except "Measured on ZFS
afterwards", whose numbers were reported to this review and not made by it.

The core holds. Growth stops with `NO_SPACE` before anything is written, the sum does not
drift, nothing acknowledged was lost, and a full disk no longer stops the volume in the
middle of a write. The findings are about the start after that.

## Conditions

| | What | Due |
|---|---|---|
| C1 (F3) | A refused start needs a way past the bound: an explicit key or flag, or a start that tries and takes its own part of a workspace away again if it fails | before the merge |
| C2 (F1, F2, F4) | Three sentences of the text are not true and are corrected (below) | before the merge |
| C3 (F1) | A truncate may not use up the part for the next start without giving room back | before a lab window that fills a dataset |
| C4 (F2) | Old workspaces are removed, or a dataset with a tight quota is used only with `trim` | before a lab window that fills a dataset without `trim` |
| C5 | The payload's bound is corrected: on ZFS it is too low (below). Then measured on ZFS, as the small files were: a few large files, long names, `copies=2`, a snapshot. The text says that the frame's bound has 7 % to spare on ZFS, not twice the most measured, and names `copies` over 1 as not covered until it is | the bound and the text before the merge; the rest before the reserve counts as proven for the lab |

## Findings

**F1. One client can use up the room of the next start.** Truncate to smaller is a
removing command, so it may go below the part for the start. It costs two frames and their
index and gives back nothing when it cuts one byte. On a full volume in 48 MiB, 5,912 cuts
of one byte left 17.2 MB free; a start then needs 29.9 MB. The volume serves on, but after
the next stop or kill it is refused. The text says that this part "is used up only if others
fill the pool": not so. Unlinks are bounded by the number of names; truncates are not. A
cure: a truncate that frees less than it costs stops at the pins' threshold.
`TestReviewEl5F1_TruncatesEatTheRoomOfTheNextStart`.

**F2. Without `trim` a full volume opens again once, not twice.** Every start leaves its
workspace behind (three starts of the daemon, three more workspaces), and the reserve has
room for one start. In 64 MiB: filled, stopped, started; the second start needs 24.3 MB and
12.6 MB are free. So two restarts, or one supervisor that restarts twice, end in a refused
start. Before el5 the volume did not open even once, so this is no step back, but the text and
`NFS-guest-path.md` say "the volume opens again" without the limit. Emptying the volume after
the first start helps the next start, but not the client: with 30.0 MB free and no file left,
a write of 1,000 bytes gets `NO_SPACE`, because the reserve follows the highest payload ever
held and never falls. `TestReviewEl5F2_*`, `TestReviewEl5EachStartLeavesAWorkspace`.

**F3. A volume that starts today can be refused.** The bound is 1.1 to 2.5 times what a
start really takes (table below). A volume of 60 files of 129 KiB, filled without the
reserve, started, read back whole and stopped cleanly with 12.0 MiB free, 2.8 MiB left over.
The bound is 16.8 MiB and refuses it. The text admits this and calls it the safe side. That
is right as a default, but nothing overrides it: whoever cannot raise the quota cannot reach
his data, though the start would work. 5.3 says that a volume is never refused for being
small. `TestReviewEl5F3_AStartThatFitsIsRefused`.

**F4. Rename and overwriting in place are refused; 5.3 counts them as not growing.** An
NFS client turns the unlink of a file it has open into a rename to `.nfsXXXX`, so on a full
volume `rm` of an open file fails with "no space". A rename over an existing file, which
frees one, fails too. The journal's own limits draw the line in the same place, so it is a
defensible choice (each of them does take journal), but it is missing from "What is decided
otherwise than in 5.3". `TestReviewEl5F4_WhatAFullVolumeRefuses`.

Small, no condition:

- "The log says once" is not exact: a small and a large write in turn at the edge give two
  lines for each pair (22 lines for 11 pairs), because the threshold contains the command.
- `df` on the client shows only what is left of the logical budget, not the reserve: it can
  show free space while every write gets "no space". It was so before.
- A new volume took its first small file on 1 MiB; it now needs about 5.5 MiB.

## The questions

**Can an existing volume be refused or stop serving?** Refused at its start: yes, F3 and
F2. Stop serving: no; it answers reads and removes. But growth ends earlier than before,
and without `trim` after some restarts for good (F2).

**The bounds.** What a start took at the most, looked at every 0.2 ms, against `StartDisk`,
on ext4:

| Volume | Taken, KiB | Said, KiB | Times |
|---|---:|---:|---:|
| 400 empty files | 4,744 | 8,276 | 1.7 |
| 400 files of 2 bytes | 7,696 | 10,678 | 1.4 |
| 400 files of 5,000 bytes | 9,292 | 12,280 | 1.3 |
| 60 files of 129 KiB | 9,024 | 17,210 | 1.9 |
| 20 files of 600 KiB | 12,608 | 13,900 | 1.1 |
| 60 files of 512 KiB, each removed again | 1,268 | 3,190 | 2.5 |

It was never too low there. On ZFS with 4 KiB sectors, worked out:

- *An object:* a directory (one block, metadata twice) 8 KiB, the identity 4 KiB, up to three
  dnodes twice 3 KiB: about 15 of the 16 KiB. A file over one record has an indirect block as
  well, 8 KiB, so about 23 KiB; the frames' 1 KiB and the rounding to whole records must
  carry the rest. (Measured afterwards: far less, see below.)
- *8 KiB sectors* roughly double the small blocks: over the bound for many small files.
- *`copies=2` or 3* takes everything twice or three times, the payload too, while `statfs`
  gives the space before the copies. The reserve is then too small by that factor. The text
  does not say so.
- *Compression* only makes the need smaller; the payload counts without it.
- *128 KiB records* are in the payload's rounding. Many small overwrites in different records
  within one transaction group can hold old and new records at once; a command is charged
  256 KiB, which covers it. The author's measurement has no unsynced writes beside, and the
  payload is written so.

**Measured on ZFS afterwards** (reported to this review for f9c5d472, `TestZFSSmallFiles`;
FreeBSD 15.1, quota 96 MiB, 128 KiB records, `compression=off`; not repeated here, and that
commit was not reviewed):

| Files until `NO_SPACE` | Object, of 16,384 | Frame, of 1,024 | Payload used, bound | Start took, bound |
|---|---:|---:|---:|---:|
| 1,574 of 4 KiB | 772 | 956 | 7,252,992, **6,447,104** | 17.5 MB, 42.2 MB |
| 2,457 empty | 588 | 533 | 1,257,984, **0** | 8.0 MB, 50.6 MB |

Both volumes opened again on the full dataset with every file as acknowledged. What follows:

- *The payload's bound is too low*, by exactly 512 bytes for each file in both rows. That is
  the size of a dnode, so probably that of the payload file, which nothing counts. It
  belongs to the object, not to the size.
- *The whole still holds for small files*, because an object takes under 1 KiB of its 16.
  My estimate of 15 KiB above was far too high.
- *The frame is the thin one:* 956 of 1,024. The text's "twice the most that was measured"
  is true of tmpfs only. Longer names were not measured on ZFS.
- *A few large files have no such cushion.* There the 512 bytes hardly matter, but the
  indirect blocks do: about 128 bytes for each record, perhaps twice, so up to 256 KiB for
  128 MiB of payload. That is all of a start's fixed slack of 256 KiB. Worked out; it needs
  the measurement in C5.

**Drift.** None found. 900 random commands each for three seeds, with and without `trim`:
create, truncating open, rename over, unlink with an open handle, truncate up and down, writes
with holes, refused commands, kills and starts. The sum equalled the sizes of the payload
files at every look, and their blocks never exceeded it. After a disk that ended in the
middle, also with `trim`, where the kept workspace is the only way in, the volume opened and
held all that was acknowledged (48 sizes, 27 of them blocked).

**Removes, a kill, a start.** Unlinks leave the start its room; truncates do not (F1).

**Many clients.** One worker asks and writes, so nothing gets between the question and the
write but others on the same pool. 24 clients at once up to the end: the service stayed up and
the next start had room.

**`statfs`.** By reading and by what is known of ZFS: the free space it gives already
honours the quota and the reference quota, the parents' quotas and an own reservation or
reference reservation, and leaves out the pool's slop. So the question is right in all these
cases; user and project quotas are not in it. How late it is: the author's own numbers are
at most 1.8 MiB with 16 to 64 MiB left, which 4 MiB of slack covers. The 40 MiB were seen
only gigabytes from the end.

**Cost.** 8 to 57 microseconds for a command (question and the published number together), not
growing with the history up to 9,000 frames. Nothing beside a synced write. A start reads the
journal once more, only below 1 GiB free.

**A reserve that follows the content, instead of fixed sizes: right.** 5.3's sizes are
for a store that is kept, where a start needs next to nothing. Without `trim` a start needs
the whole payload and history again, which no fixed size covers, and 40 MiB of a 64 MiB
budget would be too much for a small volume. The price is that the number moves with what
the client does (F1) and without `trim` only upwards (F2). With `trim` both 5.3 and this one
agree in kind, and `trim` is the setting in which a full dataset really is harmless.

## Runs

The quick set on afd1934e against 3325fdff took 296 s: every step passes but the changed
tests of `internal/fsservice`, where exactly the red tests of F1 to F4 fail. The author's
tests there pass. No full suite was run.

# Second look: 164e2ad9

**PASS with conditions.** Tests: branch `el5-review-2-tests`, 90eaa298, `el5_review2_test.go` in
`internal/fsservice` and `internal/daemoncli`. `TestReviewEl5G<N>_*` are the findings and
red, the others are guards and green. tmpfs only; the ZFS numbers are the maintainer's.

F1, F4 and the payload's bound are cured, F3 has its way out, and F2 is written down as a known gap.
In no attack was an acknowledged byte lost.

| | Condition | Due |
|---|---|---|
| D1 (G3) | The text and the flag's description say that after a forced start removes are usually refused, or removes get room there | before the merge |
| D2 (G2) | The text says what a long history costs a small dataset without `trim`: 8 KiB of the reserve for each small write. Or the bound for a frame follows what the index really holds | the text before the merge; the bound before a dataset under 1 GiB is used without `trim` |
| D3 (G1) | A cut counts as giving back only what the disk gave back, or the text names holes beside snapshots | before a lab window that fills a dataset |

## Findings

**G1. Cuts in holes still get below the start's line.** A cut is judged by the size of the file, not
by what it has on the disk. In 88 MiB a client made 421 sparse files of 128 KiB, cut each by
16 KiB at a time (3,368 cuts) and removed them all. Then 82.9 MB were free and a start asks for
85.7 MB: refused. It is far milder than F1. The number of cuts is bounded by the logical size,
and the start really took 4.2 MB, because the bound counts holes as data; the flag lets it
through. But "by clients alone it is not used, but for cuts under a snapshot" is not true.

**G2. A long history ends a small volume while its disk is nearly empty.** One file of 4 KiB in
48 MiB, written over in place one byte at a time: write 4,967 gets `NO_SPACE` with 45.6 MB, 90 % of
the disk, free. In 96 MiB it was write 10,320. Each write is two frames, and each frame takes 2 KiB twice,
for the stop and for the start. The start after it took 1.3 MB where 20.7 MB are asked for. So yes: a small
volume that works today without the reserve can be refused at once. By calculation, on 48 MiB its
writes are refused from about 5,000 small ones on, and its start from about 11,000. With 1 KiB for
a frame it would be about twice as many. The doubling is right for new names (1,185 bytes on
ZFS) and wrong for overwrites, which leave about 130 bytes for a frame. At 4 GiB it does not matter:
the most frames that a journal may have take about 0.5 GiB. With `trim` the catalog counts, not the
frames (by reading).

**G3. After a forced start nothing can be removed.** The text says that such a volume "serves reads and
removes". With 100 files of 32 KiB, four starts between 4.5 and 6 MiB of free space needed the flag
and worked. In all four the first remove got `NO_SPACE`, because a remove must leave 4 MiB and
more. So whoever "has no more space to get" can copy the data out, and cannot make room. The stop
worked each time.

Small, no condition:

- A remove of a symlink with 4 KiB of text and a name of 255 bytes takes 14,520 of its 14,336 bytes (disk, and
  the next start's part for its frames). The fixed 4 MiB cover that for over 20,000 of them.
- `TestReviewEl5TheLogAtTheEdge`, mine, no longer tests anything: its small write is now in place,
  does not grow, and so gives 0 lines. It needs a write that grows.

## The questions

**The line for what frees nothing.** Six volumes on 40 MiB, filled with files of 0 bytes to 1 MiB, then 6,000
random commands each: renames, also over names, to `.nfs` and back, cuts and growth of up to 20 KiB, links,
truncating creates, writes in place, opens, releases, a few unlinks. At each look, every 500 commands, the start had
room, at the end 8 MB or more over its bound. A name gets into the `.nfs` part once: the way back stops at
the higher line. Only holes get through (G1).

**`--start-with-less-space`, and the space ends in the middle.** Ten volumes, with and without `trim`, 300 KiB
to 4 MiB free, four tries in a row on the same disk, so that each has the rest of the one before it: 25 tries
failed and 15 worked. With room all files were there. The next start does know: it counts what is free now, and
an ordinary start in between was refused and added no file. With `trim` a workspace that was cut off is never
taken for the kept one, because it is named only once it is ready.

**An older build after this one.** By hand, with a binary of 3325fdff on 48 MiB: this build filled the volume
(245 files), the older one opened it, wrote on into the start's room until `IO` with nothing free, and the
volume stopped, as before el5. A second start of the older build failed. This build then refuses and says how much
is missing. With room it opened, and all 519 and 520 acknowledged files were whole. The new code writes no new
format or key. So going back loses nothing, but it uses up the reserve.

**93 % for large files is no thin margin: the reasoning holds**, for new files written once. The data is
counted in whole records, exactly, and the estimated rest had 9 to 16 times what it took. The bound has
grown since (1/32). For 8 KiB records 1/32 is just what two copies of the pointers need, without air but for the
fixed 16 KiB; ZFS compresses them, so in fact less. *Not measured:* a history that writes the same large
file over many times. A start writes all of it again, and ZFS gives old records back only some
seconds later. As I know ZFS, it then waits and does not fail, but nobody has seen it here. One case more in
`TestZFSFullDatasets` would show it, best before the reserve counts as proven for the lab.

**My changed tests: right.** The drift test now takes the product's own function for the size of a payload. That is
sound: the sizes still come from the files, and the blocks on the disk are still compared with the sum. The F3 test
only logs now. That is fair, since the bound stays by choice, and `TestStartWithLessSpace` has the
way out. The two F2 tests assert the gap and turn red when it is closed.

## Runs

Quick set on 90eaa298 against 164e2ad9, 144 s: build, vet, lint and the fixed tests pass; among the changed tests
exactly G1, G2 and G3 fail. The run by hand is `TestEl5ByHandWithAnOlderBuild`. No full suite.

**What a reviewer should attack first:** the cure of G1, if it asks the disk for the blocks of a file: ZFS says that
late. Then, once fl5 removes old workspaces: that it never removes the kept one or the only whole one.
