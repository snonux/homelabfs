# Review: a takeover that gets longer with each write (ad5)

Independent review of 2027-01-01 of `8aa04af5a` (one walk down a path) and `05a152a88` (a journal is decoded once), base `7cfdb707b`.
No product code was changed. Attacks: `internal/normalnode/review_ad5_length_test.go`.

**Verdict: PASS with conditions.** Before the merge: 1, 2, and the text of 3 to 5. I found no way to lose an acknowledged write, to let two
authorities act or to serve stale. The claim "no ask answers what a new look would not" has two small holes, 1 and 2. In both of them the
digest of `S5` stops an attempt that would choose from something else.

## Findings

| # | Severity | Due | What |
| --- | --- | --- | --- |
| 1 | Low | before the merge | the agreed start is not asked for again |
| 2 | Low | before the merge | a frame that no look kept is not held against its seal |
| 3 | Medium | text before the merge, the rest before the keys are offered | 0.4 to 0.7 GiB stay in use between the asks, and for good once an attempt ended |
| 4 | Low | text before the merge | trimmed journals and cut ends are decoded at each ask as before |
| 5 | Low | text before the merge | `SurveyedPair` says "It keeps no result" |
| 6 | Low | with the next change there | `planKept.took` counts bytes that are gone |
| 7 | Info | none | the walk names another path for a directory that cannot be read |

### 1. The start is not asked for again

`both` returns the kept survey before `r.startOf(says.Start)`. That asks the store of starts, which can say "I do not keep it any more" or "I
cannot be used" (`Starts.err`). A new look ends the ask with that, one from memory says yes. The start is in the digest by number and
SHA-256, so nothing wrong is chosen. **Red test:** `TestReviewAd5TheStartIsAskedForAgain`.
**Cure:** call `startOf` before `surveyed`, and compare what it gives with `had.both.Start`. It reads no disk.

### 2. A frame that no look kept

`unchanged` compares the frames **in a span**. A source that is verified can have frames in none: `settle` drops a span with more than 256
names, and a look whose time ends behind the verification has not read them yet. `StillSealed` is true, `Look` gives the verified source, and
the frame is read from the disk and decoded, but nobody holds it against the seal of its instance. A new look does. A rotten frame is still
found, as its own sum is wrong. It takes another whole frame with a right sum in that place. **Red test:** `TestReviewAd5AFrameNobodyKept`,
where the test takes the span away. I did not get there by time alone with that small disk.
**Cure:** `unchanged` is false if the spans of a stream that `looks` verified do not have every frame from its first to its last.

### 3. Memory

Measured with `TestReviewAd5Heap` and, for the base, `TestAChoiceOfManySlots`: a simulated disk, 2 CPUs, one node, above what the world has.

| Volume | Most, base | Most now | Between asks now | Same ask again, base and now |
| --- | --- | --- | --- | --- |
| 4,096 slots of 11.5 KB (249 MiB of work) | 450 MiB | 470 to 482 MiB (`L1`) | 401 MiB | 7.6 s, 1.2 s |
| 15,000 slots of 12 bytes (257 MiB of work) | 814 MiB | 876 MiB (`L1`) | 729 MiB | 33 s, 10 s |

- **The most grows by 20 to 60 MiB, 7 in 100.** That fits the limit of 1.25 GiB. **One case has more:** if a file of a copy behind `S5` is
  another file with the same bytes, the survey keeps the old bytes and the look the new ones: 610 MiB at most and 581 between asks, for the first
  volume. No step does that, only a hand on the disk. Before `S5`, as behind `S2`, both are there for one look alone, without a survey.
- **Between asks it was nothing before.** The frames are the small part (217 and 140 MiB). The rest is the decoded survey (`keptSurvey.both`).
- **"An hour ends it too" is not so.** `since` is looked at by the next ask alone. An attempt that ends before `V1` (`NEEDS_OPERATOR`, or the
  controller is gone) leaves all of it in use until another attempt asks this launch, or the daemon ends.
- **Cure:** say both in part 13. Before the keys are offered for real volumes: a timer that takes the lock of the report and drops it after an
  hour, or a shorter time without an ask.

### 4. What is still decoded at each ask

Part 13 says that a later ask reads each file once and decodes all anew only if one is not the same. Measured, the second of two same asks:

| Node | Frames | Read | Decoded |
| --- | --- | --- | --- |
| trimmed nothing | 307 | 310 | 28 |
| trimmed below an agreed start | 231 | 233 | 2,412 |
| own journal with a cut end | 30 | 46 | 45 |

`StillSealed` is never true with an anchor, so a node that trimmed gains nothing but the walk and the one read. `readTorn` verifies a journal
with a cut end from its first frame. Both are safe. **Cure:** one sentence in part 13.

### 5. `SurveyedPair`

Its comment says that it keeps no result, and that with long journals each call is BUSY for good. Now the node keeps the result, and the caller
gets **the same memory**, outside of the lock. Only tests call it. **Cure:** say so, and that nobody may change what it gives.

### 6. `took`

`about` clears `streams`, and `begins` deletes a stream without spans. Neither takes the bytes of its frames off `took`. So a journal whose
spans are always dropped fills the count, and then no frame is kept with its bytes: each ask reads the disk twice. Never more memory, and no
wrong answer. By reading only. **Cure:** one function that drops a stream and its bytes, for all three places.

### 7. The walk

I ran 31 names with 19 calls each on the base and on the head, as root and as `nobody`, over links, a dangling one, a FIFO, a socket,
directories without `r` or without `x`, bad flags, bad modes, a closed root, and compared error, `Op`, `Path` and `File.Name`. **The only
difference:** below a directory that may not be read, the error was `statat noread/file` and is `openat noread`. Nobody in the code
looks at `Path` or `Op`. The refusal is the same. `place.go` opens the root alone, and the other users of `checkPath` go on with the whole name
as before. *By reading:* `Root.OpenRoot` has no `O_DIRECTORY`, so a FIFO that takes the place of a directory between the look and the open would
block under `namespaceMu`; the old walk refused it. Only another process can do that, and the contract excludes one.

## What held

- **Every file** of the data and the control disk in turn rots, is cut, gets longer, goes, or is a new file with the same bytes; new frames,
  foreign names, set-aside ends and quarantined files come. About 900 changes in four states: a plain node, one with a cut end, one with sealed
  instances, one that trimmed. Memory and a new look said the same, word for word, and the old bytes brought the survey back. In the two
  states with instances only a sample of the frames (`TestReviewAd5EveryFile*`).
- **From `S5` to `I5`** what memory gives is a new look in every field, and nobody changed what is shared (`TestReviewAd5MemoryIsAFreshLook`,
  also with `-race`). Nothing in `survey`, `selection` and `resolved` sorts or writes in place what it was given.
- **Time that ends at any open** of the compare gives no answer, and the next ask all (`TestReviewAd5TimeEndsInTheCompare`). It drops the memory, which
  costs time alone.
- **Read at each ask, not from memory:** the baseline, the note of a loss, the list of own journals, set-aside ends, quarantine, the seals of
  the reports, the start records, `.said`, the cut end. `began` and `starts` of `planKept` are used by the plan alone.
- **The lock:** every use of `reportMemory.disk` is between `reportFor` and its `done`; `inherits` drops it before `done` runs.
- **A source that was closed or replaced** with a weak pointer that still resolves: `of` compares it with the source of this look, and the bytes
  were read from the disk in this ask.
- **Frames of its own** behind the report: `OnlyGrew` takes only kinds of a recovery in own journals, and `Set.cut` leaves out just those.

## Not checked

FreeBSD beyond `go vet`; real disks and VMs; a whole daemon at the limit of memory; two attempts in a row with little memory; the heap of a node with
21 MiB reports; the change of `takeover_vms_linux_test.go`; the times in `Local-io.md`. No whole package and no quick set ran.

## What the author did

- **1** The start is asked for first, and the kept survey has to have the same one.
- **2** `unchanged` is false unless every frame of a journal that the look verified is in a span.
- **3** What is kept goes ten minutes behind the last ask (`letsGo`), on its own. Part 13 has the numbers.
- **4** A journal with anchors can go on too: what lies below the first frame, and the basis of each anchor, is verified as a look does it
  (`planStands`, `TestStillSealedWithAnchors`). A journal with a cut end is still read once more.
- **5** The comment says what it is now. **6** One function drops a stream with its bytes (`drops`).
