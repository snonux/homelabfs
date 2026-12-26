# Review: a start reads the journal 4 times and not 11 (6m5, `a835754e`), and the proposal to sync less

> **What:** independent review, storage-critical, of branch `start-time` at `a835754e` against `87ad30d6`; and, as a second part, of
> the proposal in words on `start-syncs` at `335990ad`. **When:** before the merge of 6m5, and before anybody takes the proposal.
> **Sections:** second look at `85972d37`; verdict and conditions; findings; the eight questions; the golden file; the proposal; what was run; what is not shown.
> Tests: branch `start-time-review-tests`. No product code was changed.

## Second look, at `85972d37`: it may be merged, yes

C1 and C2 are met. `main` (`4d5fc38d`) is contained in it.

- **The cure is better than the one proposed below.** It does not compare names and sizes: what the first scan found is forgotten only if `Recover`
  repaired something in exactly the segment and at exactly the offset where the scan had found something unfinished.
- **A repair that leaves names and sizes unchanged:** each end that a writer can leave (972: the last segment cut at each byte, a torn or
  missing OPEN, a SEAL whose name is not published) gives the result, the error and the frames of `Recover` and a Reader. No journal is refused that was taken before.
- **One wrong answer of the disk at each single call** of a verification, over 28 such ends: 1,104 I/O errors and 1,723 wrong bytes. None is
  forgotten by the rebuild.
- **Whole starts and the commit path:** one I/O error at each look at the journal, in all four kinds of start and in a commit that verifies everything
  anew. Nothing that a complete verification finds is forgotten. `87ad30d6` forgets no fewer.
- **A frame that differs from the applied history** is refused by the last reading in each kind of start and in a commit; the
  author's `TestTheLastCheckOfAStartComparesWithTheHistory` and `TestTheLastCheckOfACommit` show that, read and run here.
- **The sentence of a removal** is right at each cut, before its first step and after its last.

**One thing found that is older than 6m5, no condition:** `abandonedOpen` (`recovery.go`) takes an I/O error for "this segment is not abandoned" and the segment
is read again. If that reading is good, the error is gone. The cure is to return each error that is not a `record.Error`; tried, the
package passes with it. Worth a task.

Tests: `review_once_everywhere_test.go` in `internal/journal/segment` and `internal/fsservice`, on `start-syncs-review-tests`; both pass at `85972d37`. The quick set of that commit was not
repeated here. The rest of this report is about `a835754e`, as it was.

## Verdict on `a835754e`: PASS with conditions

Damage that is on the disk and stays there is refused as before, with the same words, and leaves the same files. No old workspace goes
before the reading that justifies it has ended well. Nothing is served that was not read whole and found good.

One part of the claim does not hold: **an error that only the last full check meets is dropped in silence, and the volume serves.**

| | Condition | Due |
|---|---|---|
| C1 | `Cursor.rebuild` returns what its first scan found, unless the recovery repaired something (F1) | merge |
| C2 | The sentence about a removal that was cut says only what holds at each cut (F2) | before the key `remove_old_workspaces` is on by default |

`aba3de75` (main merged, one test turned round) has the same change of product code as `a835754e`: the diffs of all Go files but tests,
each against its own merge base, are equal. The verdict holds for it.

## Findings

**F1 (medium). The last full check forgets an error.** `Cursor.rebuild` (`internal/journal/segment/cursor.go`) scans, and on **any**
error it calls `Recover` and scans again. If both are good, the error of the first scan is gone: no refusal, no line in the log.

- **Shown** for an I/O error and for a wrong checksum in a sealed segment that one reading meets and no other, in all four kinds of
  start (replay, kept store, refused kept store, trim): one of the readings that meet it serves all the same. The code of `87ad30d6`
  refuses in every reading, in the same test (`TestReviewDamageInOneReadingOnly`, with `swallowed = 0` there).
- **By the code, not tested:** the same holds for `ErrPrefixChanged`, a frame that differs from the applied history, and for the
  path of a commit that has to build its tail anew (`rebuildTail`).
- **What it does not do:** serve wrong bytes. What is pinned was read whole afterwards and compared with the applied history.
- **Why it is a condition all the same:** a disk or a memory that answers wrongly once is what a start noticed before, and
  "refused with the same error" is the claim of this change. This reading is the only one left that compares the disk with what was applied.

**The smallest change**, tried here and not pushed: list the names and sizes of the segments before the first scan and after `Recover`.
If they are equal, nothing was repaired or published, so return the error of the first scan; else scan again.
`internal/journal/segment` whole, `TestStartReadings`, `TestDamagedJournals` and the tests of this review with `swallowed = 0` passed with it.
Whoever makes the change sets `swallowed` to 0.

**F2 (low, text). "The time ended a removal that had begun; the next start goes on with it"** is not true at both ends of a removal.
After the marker is gone (6 of the 50 cuts tried) nothing goes on: an empty directory stays, as the spec says, or nothing is left. Between the
rename to `REMOVING` and its sync the removal may have begun on the disk, and the sentence is missing. It is never said of a whole workspace. The old
code said it at every cut, so this is better than before.

**Nits, no condition.** The parameter of `internal/apply` is an interface now, so `source == nil` no longer catches a nil `*segment.Reader`;
no caller passes one. A journal of more than 65,536 frames costs one more partial reading before it is refused.

## The eight questions

1. **Frames before the end is read.** Both callers of `ReadVerified` only collect. `discover` returns the error before anything is
   replayed, and `readJournal` gives no look at the journal, so nothing is removed. `TestReviewNoRemovalBeforeTheReadingEnds` ends the reading
   at many points: no workspace goes.
2. **Right for the scan, wrong for the recovery.** None found. 6,000 journals with 1 to 3 random damages, sealed again so
   that the damage is not only a wrong checksum: 1,102 read and 4,898 refused. Texts, frames and files left are byte for byte those of the old
   code (`TestReviewRandomDamagesAsBefore`; the hashes were written by `87ad30d6`). The other direction is F1.
3. **Frames in memory, a refused store, a disk that changes its mind.** Damage from the n-th reading on is refused for each n
   and each kind of start. A last frame that is another one but right in itself is refused by the comparison with the applied history.
   Nobody changes a held frame. After a refused store the frames are let go, J0 syncs the whole journal, and it is read again.
4. **The hash from the SEAL.** It is compared with the digest of the bytes just read, each time. A SEAL that is right for other bytes is refused.
5. **Bit rot in old, sealed segments** is noticed as before. None of the readings that went away was found to be the only one that
   checks something; what was lost is the error of one that stayed (F1).
6. **Torn tails and power cuts.** `storagecrash` and `powercut` passed whole, and 600 seeds of each of the three `TestCrashSeeds*`. The partner's side and a
   takeover get a `*segment.Reader` as before; their packages passed.
7. **Memory and time**, Linux VM, on tmpfs, old to new:

   | Files | Start | Alive | Resident |
   |---|---|---|---|
   | 72 | 1.6 to 0.5 s | | |
   | 289 | 6.8 to 1.9 s | 160 to 160 MiB | 375 to 370 MB |
   | 1,780 (446 MB of payload) | 41.4 to 13.1 s | 950 to 951 MiB | 2.03 to 2.03 GB |

   A refused kept store with 100 MB: 229 to 214 MiB alive, 7.7 to 2.3 s. It is worse nowhere. But **2 GB resident for a journal of
   about 450 MB is as much as a guest of 2 GiB has**: old, not from this change, and worth a task. A journal of the full 512 MiB
   was not reached; the volume answered `NO_SPACE` before.
8. **`oldremoval.go`.** The sentence: F2. The shared reading: the removal starts only after it ended well, and with an
   error nothing goes.

**`damaged-journals.golden`:** all its cases were run against the product code of `87ad30d6`: equal.

## The proposal `start-syncs` (`335990ad`): take it, with one more sync; not as it is written

**My word: yes, on condition P1.** It is right that no start reads such a file, and with its new section on time it is no matter of comfort:
at 10 ms for a sync 3500 files take 250 s, and the restart after a kill has a fixed 120 s. But one of the three
sentences to refute falls: **the removal's comparison does rely on the directories that the replay syncs.** One sync of the index, before
`LAST`, cures that. Until that is in the code, the syncs stay.

| To refute | Result |
|---|---|
| No start and no other reader relies on such a file after a power cut | Holds for starts, `trim`, kept store, checkpoints, and for a suspend with the change of `Export` (P2). **Falls for the removal** (P1). Evidence gets poorer, as the text says |
| The comparison cannot take a half-written workspace for the proof that an older one is not needed | Holds for the older one: its own contents are asked, and the journal, never the newer workspace. **But the half-written one itself goes, with its evidence** (P1) |
| A disk that refuses a sync is noticed before a client is told that something is durable | Holds (P3) |

**P1 (medium). Question 6 loses its only durable witness.** After a power cut the directories of the objects, which are synced, are today the
only synced thing about its contents in such a workspace that says what the journal had. The index is never synced while the daemon runs, so after a cut on
a file system that reorders writes it can be one of an earlier commit of the same replay, or empty. If the journal has lost its end too:

| After the cut | Today | As proposed |
|---|---|---|
| The index is that of the end | stays | stays |
| The index is of an earlier commit | **stays, by its directories** | **removed after the next clean stop**, without a word |

Shown by `TestReviewQuestionSixNeedsTheSyncsOfTheReplay`, which builds the disk after the cut by hand. The proposal names this gap under "What it costs"
but counts it as three rare things at once. Two of them, the cut and the old index, come together. What stays rare is a journal that
loses synced frames, and that is the very case for which question 6 was made. (A disk that lies about syncs can lose the directories as well,
so today's witness is good, not certain.) It needs the key, which is off by default.

- **What cures it:** one `storage.SyncIndex` before `LAST` is written. `VerifyIndex` has committed the whole replay to the index just before, so
  the index then knows the last operation of the journal. Rows 1 and 2 of the test show that this is enough. It is one sync of one file and not five for each.
  Not measured on ZFS: it writes the whole index.
- **What it does not cure:** a cut **before** `LAST`. Such a workspace is `STARTING`, may have no index, and goes at once. Today its
  directories speak for it. I would accept that loss, but the text must name it.
- On ZFS, which keeps the order, the directories may well be there without their own syncs, as a later sync carries the names along. That
  is from memory and was not tried.

**P2 (closed by `335990ad`).** `Export` syncs the objects that live and not the retired ones, though its image names those too and
`storage.Open` reads the `identity.json` of each. Found here in `6b4aa876` as well, by reading; the new text asks `Export` to sync them, and that is
the right cure. It belongs into the same change: the replay's syncs must not go before `Export` has its own.

**P3. A disk that refuses syncs.** J0 syncs the journal before it is read, each command syncs its frame before the answer, and the marker and `LAST`
are synced. None of these goes. A failed write-back of an object's file is no longer seen at the start, but the bytes of the payloads are not
synced today either, so no promise to a client hangs on it.

**Tried without a result.**

- *`trim` turned on later:* `REUSE` is written only by a start with `Reuse`, so a workspace built without these syncs is never named by it.
- *A refused kept store:* it is rebuilt with `Reuse` on, so it keeps all syncs.
- *New files of commands after the replay:* each syncs its own directory and all above it, also those that the replay had made.
- *`Capture` and checkpoints:* they carry the payload in memory and read no file later. *Takeover and replication* read the journal.
- *The stop:* `STOPPED` syncs the index first, so question 6 has its answer.

**To take it**, each due with the code and not after it:

| | Condition |
|---|---|
| S1 | The index is synced before `LAST` is written, whether the volume has the key or not, as it can be set later. The disk of the test's fourth row can then not come about by a cut after `LAST`; a cut in a test of the start shows that |
| S2 | The text says that a cut before `LAST` leaves a `STARTING` workspace that question 6 may know nothing of |
| S3 | `Export` syncs the retired objects, as the text asks |
| S4 | The tests that the proposal names turn round, and a start on ZFS is measured with the sync of the index in it |

**If it is not taken:** the limit for large volumes stays, and is worth a warning of its own. `nfs_ready_timeout_ms` can be raised, but
[`nfs_restart_after_kill`](docs/spec/CSI-supervisor.md#one-restart-after-a-kill) allows 120 s at most, so on a slow disk such a volume cannot have it.

**The new section on time.** Its form is right: 7 syncs for each file agree with 2034 for 289 and 4057 for 578. The times here on Linux, for
446 MB in 23,444 frames, are 13.1 s; the formula, with its own factor of 0.75 undone, gives about 14.5 s. The part for `s` rests on one laptop, as it says itself.

## What was run

All at `start-time-review-tests`, whose product code is that of `a835754e`; Linux, 4 CPUs, as root.

| What | Result |
|---|---|
| Lint, 2.15.0, all findings, new since `start-time` | 0 |
| Quick set, against `87ad30d6` (before the test of the proposal was added) | PASS, 194 s; 5 tests skipped for 3 reasons |
| All packages that use a changed one, once, without `-race` | all pass, `normalnode` only in the second run |
| `TestWho*`, the whole repository: 11 | all pass |
| New tests with a running service, with `-race`, under load | at least 200 good runs of each: 3 of `daemoncli` 200 times, of `fsservice` 239, 210 and 210 |
| `doc_index.py check` | complains of this file: like other reviews in the root it is not in the index |
| `TestReviewRandomDamagesAsBefore` | once with `-race`; it has no goroutine and its seeds are fixed |

Three runs did not end well, none by the code:

- `normalnode` met my limit of 25 minutes while much else ran. Alone it passed in 36 minutes, 1,284 tests.
- The first 200 repeats of `fsservice` failed 57 times at the end of both processes, all in one stretch in which the disk of this machine was full:
  "no space left on device" in the test's own copy of a volume, and twice an I/O error in the fill. A run needs 229 MB and leaves nothing. The missing
  repeats were made on a file system in memory, without a failure.
- One of the four processes of those was killed for want of memory after 27 good tests.


## What is not shown

- FreeBSD and ZFS: nothing was run there, neither times nor cuts.
- A real power cut. The cuts here are those of `storagecrash`, `powercut` and of files changed by hand.
- `ErrPrefixChanged` in F1, and the commit path: read, not run.
- A journal of the full 512 MiB on this machine, and replication between two real nodes.
- The syncing of the index that P1 asks for: its cost, and the proposal's own numbers, were not measured.

## What a next reviewer should attack first

The cure of F1: a listing that is equal although `Recover` did something, such as a repair that leaves names and sizes alone.
Then P1 on real ZFS.
