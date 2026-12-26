# Review: a start without trim syncs no object (6m5 point 4, `4d8bda2a`)

> **What:** independent review, storage-critical, of branch `start-syncs` at `4d8bda2a` against `start-time` at `85972d37`. **When:**
> before its merge, and before the real power cuts on ZFS. **Sections:** verdict and conditions; findings; what was attacked; the
> power cuts wanted on ZFS; what was run; what is not shown. Tests: branch `start-syncs-review-tests`. No product code was changed.

## Verdict: PASS with conditions. `4d8bda2a` may be merged: yes

No condition holds the merge. The attacks ran on `46aa78bf`; `4d8bda2a` changes only one text after it (how long a start takes), which I read, with its sums done again: they are right.

No cut was found after which a start misses an acknowledged byte, takes a half-written workspace for a whole one, or removes the
evidence of a workspace that `LAST`, `WORKSPACE` or `STOPPED` names, on a disk that keeps the order of its writes. The one sync of
the index does what the condition of the first review asked for.

| | Condition | Due |
|---|---|---|
| D1 | The spec says that on a file system that reorders writes a cut in a commit **after** `LAST` can still take the evidence, and that the directories spoke for it before (F1) | text only; before D2's build serves a volume |
| D2 | The real cuts [below](#the-power-cuts-wanted-on-zfs), cases 1 to 4 | before a build with this change serves a volume with the key `remove_old_workspaces` |
| D3 | The same, case 5 | before a build with this change serves a volume with `trim` |

`85972d37`, which it is built on, may be merged by itself: see `REVIEW-start-time.md` on `start-time-review`.

## Findings

**F1 (low; text). After `LAST` the evidence is as good as the index, and the index is good only until its next commit.** Later commits are not
synced while the daemon runs. If a cut keeps the newest meta page and loses other pages, older pages lie in their place that are good in
themselves. Of 58,000 such mixtures, taken from the writes of the real daemon with an index that commits often, 39,205 do not read, so the
workspace stays, and **2,644 (4.6 %; 2.6 % in a second run) say less than they did at `LAST`** (`TestReviewAnIndexThatLosesPagesAfterLAST`). Then question 6 finds nothing ahead.
Before this change the synced directories of the objects caught that.

- The spec knows the gap ("since the index is synced before `LAST`, only commits after the start can be hit so"), but "What it costs" names only
  the cut before `LAST`, and does not say that a second witness is gone.
- The spec measured the same kind of damage, and says why it is not cured. **ZFS keeps the order, so this does not happen there.** It takes a file system that reorders, a cut, and a journal that lost synced frames. So text is enough.
- If more is wanted: sync `objects` and the at most 256 directories in it once before `LAST`. That is a fixed number for any size of volume, and gives the
  names of the replay's objects back as a witness. Not tried, not asked for.

**F2 (low; a note, no condition). `Export` now syncs every retired object at each call too,** in the store's lock. It already did so for all live ones, so a call was
never cheap; but retired descriptors are never removed (`internal/storage/catalog.go`), so the cost now grows with all files that were ever deleted. `ControlledCut.Image`, `sourceBytes` and
`captureState` call it for single operations, `nfs-serve` never does. Those already durable could be remembered. By reading, not measured.

**Nits.** The comment of `oldspace.Proven` still says that nothing in the workspace is synced, "for no start reads them"; the caller syncs the index now. The
warning of `withoutMarker` says that the disk refused the *marker*, also when it refused the sync of the index; the error behind it is right.

## What was attacked

**The power goes after each system call of the real daemon** (`TestReviewPowerCutAtEachCall*`). `strace` records a daemon that starts, makes two
files, stops cleanly, starts again, removes what the starts before left, makes two more and stops. A model of the disk knows what was synced: a file
has the bytes of its last sync, a directory the names of its last sync. At the end the model equals the real directory, byte for byte. After each call the
power goes in six ways: what was not synced is lost, kept, only its names or only its bytes are lost, or it is mixed, the bytes in pages of 4 KiB.
Each different disk is written out and started again, twice.

| Recorded daemon | Calls | Different disks | Result |
|---|---|---|---|
| With the key, index commits often | 455 | 1,392 | every acknowledged byte is there |
| Without the key | 345 | 993 | the same |
| `trim` set after two starts without it: a new kept store, then its reuse | 275 | 411 | the same |
| With the key, then the journal loses its end, in four variants | 411 to 455 | 1,220 to 1,378 each | the evidence was to stay 925 to 1,399 times, and stayed each time |

So a start, its commands, a clean stop and a removal are all cut at each step. In the evidence runs the journal is once that of one file, so that only
the replay knows more, and once that of two, so that only the new commands do.

**Does the test see anything?** Three changes in a scratch copy: without the sync of the index evidence goes after `LAST`; with a
kept store that is not synced either, a start with `trim` loses files; if the commands do not sync
their objects either, it sees **nothing**: the next start builds from the journal, and it does not ask the objects. So it is no test of those syncs (the author's `TestPowerCutAtEachChangeOfAStart` watches those).

**The disk built by hand** (`TestReviewQuestionSixNeedsTheSyncsOfTheReplay`): its fourth row still loses the evidence when it is built. Nothing after `LAST`
leaves that disk on a file system that keeps the order; the runs above and the author's `TestAPowerCutAfterLASTLeavesTheIndex` show it.

**By reading, without a result:**

- *The order in a start:* `VerifyIndex` commits the whole replay, then the index is synced, then its name with the directory `data`, then `LAST`, then
  `WORKSPACE`. If the sync fails, `LAST` stays, the marker goes, and nothing is removed. If only `LAST` fails, a workspace without a readable index stays.
- *A clean stop without a marker:* `STOPPED` can be durable before the name of the index is. Then there is no index to ask, and the workspace stays.
- *A file made after the replay* in a directory that the replay made: it syncs that directory and those above it.
- *Reuse:* a kept store that is refused is built anew with `Reuse` on, with all syncs. `REUSE` never names a workspace built without them.
- *Takeover, checkpoints, `Resume`:* a takeover rebuilds from the journal; the others build with `Restore` and `Advance`, which sync as before. `repair-tail` opens
  only what `REUSE` names.
- *A replay that fails* ends the leave-out as well, and the store is given up.

## The power cuts wanted on ZFS

Each with this build, `sync=standard`, cuts spread over at least 10 s, as ZFS writes a group of changes every few seconds. After each: the volume starts,
every acknowledged byte is there. A dozen rounds each; for 1 and 2 a volume of 3500 small files, so that the replay is long.

1. **In the replay, before `LAST`**, with the key. Then the next start, a clean stop, one more start: the `STARTING` workspace goes, nothing else does.
2. **From 0 to 10 s after `LAST`**, while files are made and written, with the key. Before the next start keep a copy of the journal from before the last few files,
   and once put that in its place: the workspace of the cut must stay, with the error "the journal has lost its end". This is the case that matters most:
   it shows that the synced index is there and reads.
3. **In a clean stop**, between the last commit and `STOPPED`, and just after it, with the same exchange of the journal.
4. **In a removal** of a workspace that was built without these syncs, at the dataset's quota too: there the start's own sync of the index must succeed, or `LAST`
   stay and the log say so.
5. **`trim` set on a volume that ran without it:** in the first start with `trim`, just after `REUSE` is written, and in the next. The kept store is taken, or refused
   and built anew; it is never short of a file. The power cut runs of `internal/powercut` with a daemon cover the later rounds.

A pool on a slow disk is worth one start of case 1 without a cut, for the time.

## What was run

All on Linux (ext4), on `46aa78bf` with my tests on top (`16550661`):

- The quick set, measured from `85972d37`: PASS. Both skips are named by it: a ZFS dataset, and the child of my own test.
- Once without `-race`: all packages whose code or tests use `apply`, `storage` or `daemoncli`, and `oldspace`: ok (`normalnode` alone 23 minutes). All `TestWho` tests: ok.
- The cuts after each call, all disks of the table, twice: without `-race`, and with it: ok. By default the test cuts after each fifth call, which takes 2 minutes;
  `HFS_REVIEW_EVERY_CALL=1` cuts after each.
- **My tests that start the daemon ran 20 times (`TestReviewOneError*`) and once (the cuts, some 8,000 disks and two starts of each) with `-race`, not 200 times:** 20 runs took 27
  minutes. They have no goroutines of their own.
- `strace` is needed for the cuts. Without it they skip, and say so. A skip is not a pass.

**Measured by the coordinating session, not here:** FreeBSD with ZFS, a quiet VM. 3500 files of one byte: 16,486 ms at `335990ad` with all syncs, 3,796 ms at `46aa78bf`; the sync of the
index took 19 ms. That meets the condition S4 of the first review, and the text of `4d8bda2a` has the numbers. That session also reports a run of 32 dependent packages joined with
`main`; I have not seen its result, and did not try the join myself.

## What is not shown

- A real power cut, and anything on FreeBSD or ZFS.
- The model takes a file's name as lost until its directory is synced, and lets each directory have its old or its new names. It does not know that ZFS writes in
  order, so it is harder than ZFS; and a disk that lies about a sync it does not know either.
- Below `source` and `reservations` bytes are lost or kept and never torn: a torn frame is a matter of `repair-tail`.
- The recorded volume has six files. A replay with many commits is imitated by an index that commits often.
- The controlled runtime and two real nodes.

## What a next reviewer should attack first

The model of the disk (`review_disk_model_test.go`): what it calls durable decides all of this. Then case 2 on real ZFS.
