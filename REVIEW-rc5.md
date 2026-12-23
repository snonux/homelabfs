# Durability review of rc5 (the key `trim`)

> **What:** independent review of `origin/rc5-trim-key` 89687880, merge base with
> `origin/main` 2a268269. **When:** before rc5 is merged, and before the key is set
> anywhere. **Sections:** Verdict; Blocking; Not blocking; The five questions; Tests;
> Not checked; Round 2 (the cures, at 3c27ddcf).

**Current verdict, round 2 at 3c27ddcf: PASS for the merge, with the key off by
default.** The acceptance of N1 can stay. N7 and N8 have to be closed before the key is
set anywhere. See [Round 2](#round-2). The verdict below is that of round 1.

## Verdict

**FAIL: one blocking finding (B1), narrow, with a small fix.** With B1 fixed and its
test green I would pass the merge, with the key off by default.

- **B1 blocks.** With the key off, a start over a trimmed volume removes the record's
  second anchor. If the index had lost its newest commit, that start works and every
  later one is refused, with any key. The journal's beginning is gone by then.
- Everything else held: 180 real SIGKILLs with the key changed at random, the bound,
  off as today, and the runbook's main path with NFS limits.
- N1 to N6 do not block the merge. N1, and N4's missing warning, should be done
  before the key is set anywhere.

Nothing was fixed. Tests: branch `rc5-review-tests`.

## Blocking

### B1. Key off after a lost index commit: one start works, the next never does

**Rule broken.** D4 and R2: the floor trails by one record, so that a volume whose
newest index commit is lost still starts, from the older record's `next_floor`. I7:
the commit of a redo keeps that `next_floor`. With `trim` on both hold.

**Cause.** `chooseFloor` (`internal/storage/committer.go:487`) asks `!Trim` before it
asks `job.redo`, and writes `NextFloor` as none. The redo commit of the first start
with the key off therefore replaces the record (floor F, next_floor N) by (floor F,
none), while the journal starts at N+1.

**Sequence** (`TestRC5ReviewLostCommitThenKeyOff`, the same in every run):

1. Record P has floor 582 and next_floor 596. Commit P+1 raises the floor to 596, and
   its trim drops the journal up to 596.
2. Commit P+1 is lost: the index is at P again.
3. A start with the key off works and serves everything.
4. The next start, with the key off or on, is refused:
   `the journal starts at 597, after neither the floor 582 nor the next floor 0 of the
   kept checkpoint: stale index`.

| Keys of the starts after the loss | Result |
|---|---|
| on, on, on | all serve |
| on, off, off | all serve |
| off, off | the second is refused |
| off, on | the second is refused |

**How likely.** Rare. It needs a commit lost after its fsync: storage that lied about
a sync, or a damaged newest meta page of the index. A SIGKILL alone does not do it.
But this is the case D4 exists for, and an operator whose machine just had a storage
fault is likely to switch the key off.

**Why it blocks.**

- The first start turns a volume that would start into one that does not. It also
  overwrites the only copy of the mark at N (its chain digest and slot count).
- The text of the branch promises the opposite: "the volume still starts from its kept
  workspace" (runbook, Switch it off again).
- The line in `committer.go` is older than rc5. Until now only `nfsdev.OpenReusing`
  reached it; the key gives it to every operator.

**Direction.** Keep the previous `next_floor` in records written with the key off. As
a trial I did only that, and all four sequences passed; the change is not committed.
It touches the rule "no record written with Trim off authorizes a trim"
(`TestTrimFloorTrailsByOne` pins it), so the spec needs a sentence. No trim can run
while the key is off. I did not check the first floor choice after the key comes back
beyond the "off, on" case.

## Not blocking

### N1. The same loss at the very first trim is refused with both keys

`TestRC5ReviewLostCommitOfFirstTrim`. Record P has floor 0 and next_floor 11, and the
first trim dropped the journal up to 11. If commit P+1 is lost, `chooseAnchor`
(`internal/fsservice/trim.go:266`) sees floor 0, returns "genesis" and never looks at
`next_floor`. The start says `segment gap/overlap at ...`.

- Older than rc5, and independent of the key.
- It fails closed and changes nothing: the record still names 11, so a later version
  can start the volume. That is why it does not block the merge.
- It belongs on the check list before the key is set: every volume passes its first
  trim once.

### N2. A trimmed volume that does not start: the runbook lacks the likely messages

The page says it is for "when a trimmed volume does not start". It has only the
message for a suffix over the bound. Missing are:

- `journal stream corruption: segment gap/overlap at SEGMENT`: what a missing `REUSE`,
  a damaged `index.db` or N1 give. It reads like a damaged journal, and the journal
  is whole.
- `the journal starts at N, after neither the floor N nor the next floor N of the kept
  checkpoint: stale index`: B1.

In both of my cases (pointer gone, index zeroed) the starts with the key on and off
were refused, the first segment stayed, and with the file put back the volume served
everything (`TestRC5ReviewLostPointerOrIndex`). So the behaviour is right and only the
advice is missing. A tired operator may start to "repair" the journal.

### N3. Replication: two ways past the refusal

- **A race.** `replication-serve` looks for `REUSE` only when it reads its
  configuration, and takes no lock of the volume. The first start with `trim` looks
  for `normal-journal` early and writes `REUSE` at its end, after the whole replay.
  A `replication-serve` with a second configuration file, started in between, passes,
  and both run (`TestRC5ReviewReplicationStartsDuringFirstTrimStart`; it makes the
  journal root by the daemon's own function and does not start the whole server).
- **The pointer decides, not the journal.** If `REUSE` was removed, against the
  runbook, `all_origin` is accepted for a volume whose journal starts at frame 259
  (`TestRC5ReviewReplicationWithoutPointer`).

Neither loses data today: `replication-serve` never opens the volume's own journal,
and the next start with `trim` is refused. It matters as soon as replication reads
that journal. A second look from `replication-serve` after it made `normal-journal`,
and a look at the first segment, would close both.

### N4. Runbook: "go back to the snapshot" does not say what that costs

Refusals, last row: "Keep it, or go back to the snapshot". The snapshot is from before
the first trim. Going back discards **every write acknowledged since**, possibly weeks,
where only half a frame is torn. `zfs rollback -r` also destroys newer snapshots, and
the lab's replication owns some. The row should say so, say "keep it" first, and say
to clone the snapshot instead of rolling back. This is the one place where following
the page loses data.

### N5. Runbook: small mismatches, all on the safe side

- Step 4, "Creates are still refused": with NFS limits a create worked at once after
  2,867 creates and removes, and after one change after 14,333 one-byte writes. The
  replay already frees most operations.
- The author's tests of the page open the volume with `serve`'s limits (4,096 frames),
  not those of `nfs-serve`, for which the page is mostly written.
- A volume that removes filled over NFS limits did not log `a trim may never come`,
  and it recovered within 100 changes. "If it stays full" is a case of `serve`.

### N6. `REUSE` as a link to nothing: attacked, and it holds

Known to the author and to be fixed after this report: `reuseptr.Read` takes such a
link for "no pointer". Can the volume then start fresh, or rebuild from a trimmed
journal? No (`TestRC5ReviewDanglingPointerTrimmed`, `TestRC5ReviewDanglingPointerWhole`):

- **Trimmed journal:** refused with the key on and off, by the gap at the journal's
  start. The first segment and the link stay, and with the target back the volume
  serves everything. The message is the misleading one of N2, and each try leaves one
  more new workspace.
- **Whole journal:** the start is fresh, which is right there. With the key off the
  link stays, so the old pointer can come back behind the volume. After 299 more writes
  it did, and starts with the key on and off both served the last one.

The fix is still worth making: only the gap in the journal stands behind this check.
I did not look for the second reader of `REUSE`.

## The five questions

1. **Off is today: yes**, by reading each changed line and by the author's assertions.
   Without `REUSE` the start only tries to read that file. No pace, wait, cut, pointer
   or log line follows, and the new ready field is absent.
   - "Trimmed once" is told twice: the start looks at `REUSE` and at the first
     segment; the pace looks at the floor of the kept record.
   - Wrong towards "trimmed": harmless. A kill between the first floor and the first
     unlink leaves a floor and a whole journal. With the key off the volume is rebuilt
     from genesis, and the pointer goes only once that start can serve.
   - Wrong towards "never trimmed": N1, or a missing pointer or index. All are refused.
     I found no start that serves and forgets the pace.
2. **The redo bound holds.** A step waits for the pending commit, and the start commits
   its own suffix before it appends. Kills in the start add nothing up.
   - The soak: four volumes, 45 SIGKILLs each, a bound of 2.5 MiB, 64 KiB bursts and
     small frames, half of the runs with slow commits, the key random at every start.
     Of the kills 38 fell into a start; 63 starts ran with the key off over a trimmed
     journal. Nothing was refused and no acknowledged write was missing.
   - It can fail: without the new pace three of the four volumes end refused.
   - Hung and failed commits I judged from the code and the author's tests, and did not
     repeat them.
3. **Replication:** refused for both keys, for old replication data, by the controlled
   runtime and by `configure`; `nfs-supervise` reads the same check. Gaps: N3.
4. **On, off, on:** no start rebuilt from a trimmed journal. The fallback to a rebuild
   is closed by the floor, and without a floor by the gap at the journal's start. The
   exception to "everything is served" is B1.
5. **The runbook:** its order is right (stop, snapshot, key), and its main path works
   with NFS limits. No step of the main path loses data; N4 does. Without room for a
   checkpoint the volume blocks and nothing is dropped (code and the author's test).

## Tests

On `rc5-review-tests`, over 89687880, on Linux:

| Test | Result | Time |
|---|---|---|
| `TestRC5ReviewLostCommitThenKeyOff` | **red**: B1 (two of four sequences) | 3 s |
| `TestRC5ReviewLostCommitOfFirstTrim` | **red**: N1 | 1 s |
| `TestRC5ReviewReplicationStartsDuringFirstTrimStart` | **red**: N3 | 1 s |
| `TestRC5ReviewReplicationWithoutPointer` | **red**: N3 | 1 s |
| `TestRC5ReviewLostPointerOrIndex` | green, logs the messages of N2 | 2 s |
| `TestRC5ReviewDanglingPointerTrimmed`, `...Whole` | green: N6 | 3 s |
| `TestRC5ReviewKeyChangedKills` | green; red without the pace | 110 s |
| `TestRC5ReviewRunbookCountOverNFS` | green | 120 s |
| `TestRC5ReviewFilledByRemovesOverNFS` | green, N5 | 62 s |

The last three are too slow for the quick set. A trial merge with `origin/main`
bb8bc37a has no conflicts.

## Not checked

- 1b4d55d5, the branch after it merged `main` 43700adb: this review is of 89687880.
- FreeBSD, ZFS, a power cut, a really full dataset: no lab host was used. o55 decides.
- A real NFS or FUSE mount: the tests call the service with `nfs-serve`'s limits.
- `nfs-supervise` as a running process: its check was only read.
- The full suite and the race detector.
- The author's tests were read, not run again.
- A torn frame at the journal's end after a trim (9c5): known, open, and on the
  branch's own check list.

## Round 2

Review of 3c27ddcf (cures b8cebd7a, dd017f52, 3c27ddcf).

**PASS for the merge, with the key off by default. No blocking finding.** B1 is cured.
The acceptance of N1 is shown below to need no knowledge of what was lost, so it can
stay. Two new findings, N7 and N8, are wrong refusals, not loss. They do not block the
merge and must be closed before the key is set anywhere. Nothing was fixed.

### 1. N1: is every missing frame in the store? Yes

The start decides from two things that are on disk now: the kept record P and the
journal. How they came about does not enter, so no order of lost commits or removals
has to be listed. Let `next` be P's next_floor and `T` its mark (`Through`).

1. **`next` is below `T`.** `cut` takes next_floor from the SEAL known at the cut
   before. `recoverInto` checks it again: it refuses if `T` is at or below the anchor.
2. **The store holds the effect of every frame up to `T`.** That is what P means:
   payloads are synced before P is written (C1), and names and sums are in P's own
   index. It does not depend on the journal, on the floor or on later commits.
3. **From `next`+1 to the end nothing is missing.** With the anchor at `next` the first
   segment read must begin at `next`+1, and its OPEN must name that SEAL by its hash.
   The SEAL's hash covers its segment and, through each OPEN, all before it. So another
   history does not fit. Every later segment has to join without a gap.
4. **Store and journal are of one history.** The frame at `T` must be in this journal,
   with P's hash and P's chain digest.

So what is missing is at or below `next`, by 1 below `T`, and by 2 in the store. The
code relies on the first file's name only to choose the anchor. A wrong choice ends in
a refusal at 3 or 4. The cases of the question:

| Case | Why it is safe |
|---|---|
| any commits lost, any removals lost, undone or reordered | leftovers up to `next` are skipped; one missing above it is a gap |
| a store older by several checkpoints | its own `next` counts; a journal trimmed past it is refused |
| a store of another epoch, or of a history that parted | 3 or 4 fails, unless the common part covers `T`, and then the store is right |
| only the store restored | as an older store |
| only the journal restored | refused if it ends before `T` |
| first segments removed by hand | up to `next` they are in the store; further is refused |

`volume-repair-tail` uses the same choice, reader and check of `T`.

**The attack.** `TestRC5Review2MixedParts` builds volumes from the index of one moment,
the payloads of a second and the journal of a third, with any subset of the segments
that ever existed, over two histories that parted and one volume that ran on with the
key off. In 2,800 mixtures (four seeds):

| Journal without its beginning, record without a floor | Count |
|---|---|
| refused | 1,638 |
| served, and every byte right | 495 |
| served, and a read fails with an error (payloads of another moment only) | 100 |
| **served, wrong** | **0** |

No repair plan was given where the start had found the journal gapped, stale or foreign.
With only segments up to `next` left, no start serves (`TestRC5Review2EndLost`).

**Limits of this proof.**

- It takes P at its word. Storage that kept P and lost payloads which it had confirmed
  before P breaks premise 2. A changed or missing block then fails its checksum and is
  not served; that is the same with every trimmed volume.
- If the journal's **end** is lost beyond `T`, nothing shows it. That is so on every
  volume and is not new.
- I tried one mutant of the segment reader that lets a journal begin too late. The test
  stayed green, because other checks still refused. So the test shows no single check
  to be necessary; the argument above carries the verdict, not the count.

### N7. A volume accepted by N1 dies at the next ordinary kill, with the key off

`TestRC5Review2AfterFirstTrimLostThenKill`, red. **Does not block the merge. Close it
before the key is set anywhere.**

1. The commit of the first trim is lost. The start accepts the journal and serves.
2. Its records keep floor 0 for as long as the key is off (here 480 records later).
3. A kill between the write of part of a block and its checksum leaves a torn block.
4. Every later start, with either key, is refused: `redo source sequence 849: IO:
   payload block checksum mismatch: block 0`.

- **Cause.** The rule that takes such a block (S6b) needs a floor in the record. A
  volume without a floor is rebuilt from genesis instead, and this one has no genesis.
- With the key on, the same kill was survived once a commit had raised the floor. Until
  that commit the gap is open there too (by reading). After a later lost trim (the case
  of B1) there is a floor, and both keys survived.
- Nothing is served wrong and the files stay. But writes acknowledged after step 1
  cannot be reached, and nobody was told that the volume is in this state.
- The spec has half of it: "the redo is then unguarded, so a torn block refuses the
  start". It speaks of that one start, not of every later one.
- **Direction.** Let the redo's commit after such a start write the anchor it used as
  the floor. The missing frames are below its mark, so it is true. That is an exception
  to I7 and needs its own look. Otherwise log a warning at such a start, tell the
  operator to keep the key on, and reopen point 5 of the check list, which says
  "Closed".

### 2. B1: cured

- A carried next_floor stays true: it is at or below the mark of the record that first
  named it, and marks never go back. The argument of part 1 does not ask for its age.
- With the key on again the next commit raises the floor to the old next_floor, whose
  frames are gone or no longer needed, and new SEALs follow.
- The mixtures of part 1 include a volume with many records written with the key off.

### 3. N3: the race is closed, and it leaves a mark

- **Both orders:** each side makes its mark before it looks, so at least one stops. Both
  may stop. No order lets both run.
- **Trim marked, then killed or stopped:** `REUSE` stays and nothing was dropped. A start
  with neither key serves and removes it, and then either key is accepted
  (`TestRC5Review2TrimStartKilledAfterMark`).
- **Refused for good with neither?** A volume with neither key is never refused by these
  checks. But one that never replicated can lose `trim` for good:

**N8. A replication that is refused leaves an empty `normal-journal`**
(`TestRC5Review2RefusedReplicationLeavesMark`, red). It read its configuration before
`REUSE` was there, made its directory, saw `REUSE` and stopped. The same comes from a
kill between its mark and its look. From then on every start with `trim` is refused:
"holds the data of a replication ... do not remove the data". The directory is empty. A
service that trims now does not come back after its next stop, until the operator
removes the key, and then its history fills up. Does not block: it needs that race,
and nothing is lost. **Direction:** remove the directory if this start made it and it
is empty, or have the runbook say that an empty one may be removed with `rmdir`.

### 4. The runbook again (N2, N4, N5)

N4 is cured: the cost of going back is stated before the snapshot is needed, and the way
that keeps the writes comes with it. N5 is cured. N2 is cured for the messages I had
named. Left, all small, none blocks:

- The table's heading says of the first three rows "its journal is whole". The first row
  ends with "the journal itself has a gap". Say "except where a row says otherwise".
- A stale index whose record has no floor gives the first row's message, not the second
  one's: `REUSE` and `index.db` are both fine then. The advice is safe, the cause wrong.
- Missing: the message of N7, and a last row "any other message: change nothing, keep
  the volume and ask".
- The row for `all_origin` beside `REUSE` says "As it says". If nothing was dropped, a
  start with neither key is the way out; only another row tells that.

### 5. The change to my test is right

`TestRC5ReviewDanglingPointerWhole` had pinned what I saw, a fresh start that leaves the
link. Refusing is stricter and safer, and the point of the test is still there: the old
pointer comes back behind the volume and no start serves the old state. The other key
is covered by `TestDanglingPointerRefusedAtOnce`. The price: a volume with its whole
journal is now refused too while the target is away. That is a wrong refusal of the
harmless kind.

3c27ddcf refuses a later trim that was cut short and lost its commit. By part 1 it could
be accepted as well. Refusing it is safe, and the spec says so.

### Tests of round 2

On `rc5-review-tests`, over 3c27ddcf, on Linux. `MixedParts` is committed with two seeds
of 150 mixtures; the numbers above are from four seeds of 700.

| Test | Result | Time |
|---|---|---|
| `TestRC5Review2MixedParts` | green | 60 s |
| `TestRC5Review2EndLost` | green | 1 s |
| `TestRC5Review2AfterFirstTrimLostThenKill` | **red**: N7 (first trim, key off) | 8 s |
| `TestRC5Review2RefusedReplicationLeavesMark` | **red**: N8 | 1 s |
| `TestRC5Review2TrimStartKilledAfterMark` | green | 1 s |

### Not checked in round 2

- FreeBSD, ZFS, real power cuts; a lost commit was made by mixing copies of files.
- The kill of N7 is a copy of the files at that point, not a SIGKILL.
- `replication-serve` as a whole: its mark and its look were called in its order.
- The full suite, the race detector, and the author's tests, my round 1 tests among
  them: not run again.
- The merge with `main` d0043b91, and 9c5 beyond the choice of the anchor.
