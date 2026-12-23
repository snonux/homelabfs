PASS

(P1, rc5-small-code2 at f65bc734, at the end: PASS. Linear C6, rc5-small-code at
e8a38ba9: PASS. Reuse, second look at
74f157fc: PASS; R1 is closed at its cause and
R2 is in the spec. The first look at 36f22464 was BLOCKED on R1, a write into the
kept store under the text "Nothing was changed". Round 2 at ec777f81 was PASS; round 1
at 6441bab6 was PASS with conditions.)

# Durability review: the torn tail repair as built (9c5-repair, 6441bab6)

> **What:** an independent review of the code of `volume-repair-tail`: the four
> commits eb5a4f31, 54c02f21, b971c2e7 and 6441bab6 against main b1367070,
> read as `b1367070...6441bab6`. **When:** before 9c5 is merged, or when its C5,
> C6 or the cut change. **Sections:** Verdict; Findings; The eight questions;
> What I ran.

## Verdict

**PASS with conditions.** Under the fault model of the design (a kill, a power
cut, a write to a full dataset) I found no way to cut a whole or acknowledged
frame. I found none to report "done" before the cut and the evidence are
durable, or to leave a state that the next call or a start cannot go on from.

Two conditions, both small:

- **K1 (C6):** a whole, acknowledged last frame whose two length fields are
  damaged alike and that is followed by the first bytes of the next frame is
  cut. It takes a correlated two-field fault, but it is the one case in which
  this command removes an acknowledged frame without the operator's checklist
  pointing at it. Either close it in C6 or name it under "Not told apart".
- **K2 (operator page):** the refusal `C10: the tail was not cut: …` has no row,
  and neither do the errors without a C-number.

The changes to normal operation (question 7) change no start, stop or trim.

## Findings

### K1: a damaged last frame followed by part of the next is cut (condition)

**Reproduce:**
`go test ./internal/journal/segment/ -run TestReviewDamagedLastFrameThenPartial`
on `9c5-code-review-tests` (864e0808). It passes by asserting the plan.

**Setup:**

1. Frames 1 to 4 are whole; frame 4 was synced and acknowledged.
2. A kill inside frame 5 leaves its first 200 bytes.
3. Both length fields of frame 4 (bytes 20 to 27) are raised alike by 2048.

**What happens:**

1. `Recover` sees frame 4 claim more bytes than the file has, and reports a torn
   tail at the end of frame 3.
2. C5 passes: header bytes 0 to 143 are frame 4's own, and both lengths agree,
   fit the segment and exceed the tail.
3. C6 tries the whole tail as one frame, with its lengths set to the tail's
   length. That fails, because the 200 bytes of frame 5 are behind frame 4.
4. C6 then looks for whole frames at every later magic. Frame 5 is not whole.
5. `InspectTail` returns a plan that cuts frames 4 and 5. Frame 4's payload and
   checksum are intact.

The author's own `TestInspectTailWholeFrameInside` (sequence 3) shows the same
case with other trailing bytes, and calls frame 4 "not whole here".

**Why it is a condition and not a block:**

- One flipped bit in either length field alone is refused at every bit
  (`TestReviewSingleLengthFlip`).
- On ZFS a damaged block reads as EIO, not as other bytes. Only a fault before
  the checksum was taken (memory) gives two length fields damaged alike.
- The design's C6 row ("no complete frame … inside the tail") is not false
  read strictly: frame 4 does not decode. But the comment on `checkNoWholeFrame`
  says the damaged frame "may … be a whole frame itself", and that holds only
  when nothing follows it.

**Fix, either:**

- (a) In C6, also try `tail[:at]` as frame n, with both lengths set to `at`,
  at every magic `at` that it already visits. One more `record.Decode` per
  magic. To bound a tail full of magics, take the first few, or combine CRCs.
- (b) One more line under "Not told apart" in As built, and one in the
  operator's checklist (ECC, `zpool status`).

### K2: refusals without a row on the operator page (condition)

`docs/NFS-guest-path.md`, "Every other answer":

- **`torn tail repair refused: C10: the tail was not cut: … The journal was not
  changed; keep the volume.`** This is `carryOut` when `CutTail` fails before
  the file is shorter. Causes:
  - the dataset stays full for 15 s, the truncate returns EDQUOT, and the size
    is unchanged;
  - a truncate fails with EIO;
  - the tail changed after the second look;
  - the evidence was replaced.

  The first wants "make room, then step 2"; the others want "keep the volume and
  ask". The operator finds neither.
- **`C2: the service configuration is not admitted: …`.** It is close to the
  existing C2 row; add it to that row's list.
- **Errors without a C-number**, which are not `TailRefused`: a missing
  `volume.json` (the `inspect` text), a configuration that does not load, the
  NFS settings, `vfs.NewOS`. One line, "any other error: nothing was changed;
  fix what it names, then step 2", would close the table.
- **A command that hangs** on a suspended pool holds the lock; a start then
  says C1. Worth half a sentence in step 5: wait for `zpool status`, do not kill
  the volume's processes at random.

The rows that exist are right. No row tells the operator to delete anything
inside the volume, and "Making room" forbids it. The dead ends say "keep the
volume and ask":

- C2, replication or closures;
- C3;
- C7, with an index record, or with the REUSE pointer;
- C8;
- "the cut is durable, but …".

Those are the intended ones.

### N1: C4 sends transient errors to a restore (non-blocking)

Every `InspectTail` error that is not a refusal becomes C4. The row says
"damaged … Restore from a snapshot". That also covers:

- an EIO;
- a permission error on the directory;
- `ErrLimit`;
- a short read.

It is safe, because it keeps the volume, but it sends a tired operator to a
restore for a retryable error. Suggestion: "C4 with `input/output error`:
check `zpool status`, then step 2".

### N2: the replication refusal rests on the configuration (non-blocking, see question 6)

### N3: nfsdev.RepairTail (non-blocking, see question 8)

## The eight questions

### 1. Can it cut anything whole, acknowledged, or damaged otherwise?

The rule: a tail exists only if `Recover` saw a frame claim more bytes than
the file has (`record.Torn`), in the last segment, which is open, after at
least one whole frame. An acknowledged frame was synced, so the file's size
covers it. A frame that is shorter than its claim was not durable in full.

| Case | Result | Evidence |
|---|---|---|
| Bit flip in a checked header byte of the tail | refused C5 at every length at which it is there | `TestInspectTailHeaderBytes` |
| Bit flip in the free fields (operation, observed time) | taken; any value is right there | same |
| One length field flipped, any bit | refused | `TestReviewSingleLengthFlip` |
| Both length fields damaged alike, nothing behind | refused C6 (As built) | `TestInspectTailWholeFrameInside` |
| Both damaged alike, whole frame n or later behind | refused C6 | same |
| Both damaged alike, part of the next frame behind | **cut** | K1 |
| Damage in the frame before | `Recover`: CRC, so C4; if its lengths grew alike, as the two rows above | read |
| A short read | `readTail` wants every byte | read |
| A tail longer than one frame | only with damaged lengths, see above | read |
| A sealed segment, a second open one | `Recover`: "closed/interior truncation", "interior open segment", so C4 | read |
| A sparse tail | bytes like any; zeros at offset 0 fail the magic (C5) | `TestInspectTailRefusesGarbage` |
| Header, then zeros, shorter than the frame | cut ("Not told apart") | `TestReviewHeaderThenZeros` |
| Header, then zeros, at full length | refused (CRC, C4) | same |

**Header then zeros on ZFS.** For an acknowledged frame the fsync put its write
in the intent log, together with the file's new size. A block lost later reads
as EIO, not as zeros. If the size came back short, the sync did not keep what
it reported: that is C7's lying sync, which no file shows. The command prints
that stake (`tailStake`) before every confirmed cut. So cutting is right
within the design's premises.

One case I could not settle by reading: a large write logged as `WR_INDIRECT`
whose block a lying flush lost. It would read as EIO or a checksum error,
never as a short file, so it would be refused, not cut.

### 2. The dry run against the confirmed run

The confirmed run does not trust the dry run:

1. It takes the lock.
2. It computes the whole plan again and compares the digest.
3. It runs J0 over the whole journal.
4. It computes the plan once more and compares again.

The digest covers:

- the volume UUID;
- the segment path, both sizes and both hashes;
- the torn sequence;
- the last whole frame;
- the evidence path;
- the index record.

| Between the runs | Result |
|---|---|
| A plan of another volume | other volume UUID and segment path, so C10 |
| A plan used twice | after the first cut: "no torn tail" |
| A daemon started in between | its start refuses the tail and writes no frame, so the journal is unchanged and the plan holds; if it is still running: C1 |
| Two operators at once | `LOCK_NB` flock on `volume.json`, the lock the daemon and `nfs-serve` take, so C1 |
| One operator cuts between the other's two runs | the second gets "no torn tail" |
| The tail changes after the second look | `CutTail` compares size, bytes and evidence once more |

The lock is taken before the first read and held to the end. The dry run takes
it too, and writes nothing: `flockVolume` does no directory syncs.

### 3. A kill or a power cut at every step, and a failing storage

The order: J0, the second look, the note, the evidence (spool, sync, read back,
rename), the directory syncs, then the cut. `TestTailRepairOrder` checks it;
I read it again in `PreserveTail`, `PublishFile` and `privateDirs`.

| Where it stops | State | Next |
|---|---|---|
| Before the evidence is durable | journal unchanged; maybe a `.tmp` or a note alone | the next run unlinks a stale `.tmp` (`writeTemp`) and writes again |
| After the evidence, before the truncate | journal unchanged; evidence complete | the next run finds the same bytes, syncs them again, and cuts |
| Truncate made, not synced | the cut may come back after a power cut | it comes back with the same bytes as the evidence: the start refuses and the next run cuts; or it stays, and the next run says "no torn tail" |
| A sync that fails after the truncate | `ErrCutNotDurable`, "NOT done" | as the row above; the start's owed truncate (gc5 `logSize`) comes before any frame |
| Truncate cuts but returns EDQUOT | repeated every second for 15 s; nothing synced before one succeeds; then "NOT done" | `TestCutTailFullDataset`, `TestCutTailStaysFull` |
| Full from the first step | the evidence cannot be written, so C10 "the evidence is not durable: no space left" and the journal is unchanged | make room (page), then step 2 |
| Truncate refused, size unchanged after 15 s | C10 "the tail was not cut" | K2: no row |
| The file system does not answer | the command hangs and holds the lock; Ctrl-C does not end a call in the kernel | K2, last point |

The author's `TestTornTailKilledRepair`, `TestTornTailRepairPowerCut` and
`TestTornTailSyncFails` pass here.

### 4. "done" and "NOT done"

- **"done"** is printed only after all of these:
  - `PreserveTail` returned: both files synced, renamed, the directory synced,
    and the parents synced;
  - the truncate succeeded and file and directory are synced;
  - `Recover` read the journal again to the expected end.
- **"NOT done"** comes only with `ErrCutNotDurable`. The next call then says
  "no torn tail", and the start's owed truncate makes the size durable before
  any frame (gc5). If a power cut brings the tail back first, the next call
  finds the same evidence and cuts again.
- **A refusal before the cut** says "The journal was not changed", with the
  evidence flag. That is true in every path I traced: `CutTail` returns a
  plain error only while the size is still the old one.

### 5. The operator page

The main path works:

1. stop;
2. dry run;
3. check the four points;
4. confirm;
5. start;
6. after a kill, back to step 2.

"Do not edit or delete anything by hand" and "Nothing inside a stopped volume
can be deleted" keep the operator from deleting the evidence or the journal.
The gaps are in K2 and N1.

### 6. Replicated volumes

- **fsservice** refuses `Protocol != nil` or `Validation == nil` (C2), a stream
  kind other than 1, and closures.
- **The daemon** refuses `all_origin` before it takes the lock.

**With the replication key taken out:** the daemon never replicates the owner
journal in `volume_dir`:

- `daemoncli` sets no `fsservice.Protocol` anywhere;
- the all-origin node keeps its own journals in `control_dir/normal-journal`;
- `checkAllOrigin` and the W1 keys refuse overlap with `volume_dir`.

So a configuration without the key repairs a journal that no partner has seen.
That is correct today.

**N2:** the volume carries no durable mark of having been replicated, so the
refusal rests on the configuration and on the code today. Once a daemon
replicates an owner journal, C2 needs a mark in the volume (for example in
`volume.json`), not a configuration key.

### 7. Changes to code that runs in normal operation

- **`trim.go` `startAnchor`, split into `chooseAnchor` plus a reader.** I
  compared it branch by branch with the old code: Reuse off; no store; an
  unreadable store; no record; floor 0; a floor with an error from
  `FirstRetained`; the stale index; floor or next floor; the validation check.
  Every branch gives the same anchor, the same `trimmedStart`, the same J0
  argument and the same error.
- **`lifecycle.go`.** `lockVolume` is now `flockVolume` plus the two directory
  syncs. The lock is still closed on a failed sync, now explicitly instead of
  in the deferred function.
- **`service.go`.** `discover` wraps a `*TornTail` with the page's name, in the
  disposable profile only. It uses `%w`, so `errors.As` and `errors.Is` work as
  before; only the text grows.
- **`failpoint/names.go`.** Five names are added to `known`, and none to the
  standard or storage lists. No failpoint is hit outside the repair:
  `repairFailpoints` is nil outside tests, and so is `Storage.Failpoints`.

The packages' anchor, trim, reuse, guard and torn tests pass.

### 8. nfsdev.RepairTail

**Recommendation: leave it out.** It is the only entry point that reads a kept
index through a `workspaces/REUSE` pointer. But:

- no command calls it;
- the fsservice functions that it wraps are tested with a kept index in
  `storagecrash` (`TestTornTailRecordNamesIt`);
- an uncalled function that removes bytes from a journal is a standing
  invitation to a caller that skips the daemon's checks.

When an nfsdev command needs it, it can come back with that command and its
page. If it stays, mark it "no caller, tests only" in its comment.

## What I ran

All at 6441bab6 plus my test file. No full suite, no lab host.

- `go test ./internal/journal/segment/ -run 'TestReview(Damaged|HeaderThen|SingleLength)' -v`:
  three pass. The first asserts the K1 cut.
- `go test ./internal/journal/segment/ ./internal/failpoint/ ./internal/nfsfront/nfsdev/ -run 'Tail|Torn|Cut|Review|Name|Known|Repair'`:
  ok.
- `go test ./internal/storage/storagecrash/ ./internal/daemoncli/ -run 'Torn|RepairTail|RepairChild|StopSeeds'`:
  ok (44 s, 11 s).
- `go test ./internal/fsservice/ -run 'Anchor|Trim|Reuse|Floor|Guard|Torn'`: ok
  (74 s).
- `python3 tools/docs/check_doc_size.py` in the branch's tree: OK.

Tests: `internal/journal/segment/review_9c5_test.go` on `9c5-code-review-tests`
(864e0808).

## Round 2 (6441bab6..ec777f81, only ec777f81)

**Verdict: PASS.** K1 and K2 are closed, N1 is settled, and `nfsdev.RepairTail`
is gone. Nothing new blocks. One note on run time (R2-N1) and one on the
page's 15 s figure (R2-N2).

### 1. Is K1 closed? Can the new search refuse an ordinary half frame?

**K1 is closed.** `checkNoWholeFrame` now tries frame n as ending at three kinds
of place:

- every later magic;
- the first 1 to 7 bytes of a magic at the tail's end;
- the tail's end itself.

At each, `endsAt` sets both length fields to that end and compares CRC32C. My
`TestReviewDamagedLastFrameThenPartial` is refused with C6. The author's
`TestInspectTailWholeFrameThenPart` covers every length of the following frame
5, from 0 bytes to all but its last.

**What is still not told apart** is now written in As built, and step 3 of the
page and the command's stake require a look at the system log for memory and
disk errors:

- a header followed by zeros;
- a damaged frame followed by bytes that do not begin a frame.

No kill, power cut or full dataset produces either.

**False refusal of a real half frame.** The new search refuses an honest torn
frame only if, at some magic in its payload, the 4 bytes before it happen to
equal the CRC32C of the prefix with lengths set to that point. That is a 32-bit
match per candidate, about `(magics + 8) / 2^32`. For a 1 MiB tail made of
nothing but magics (131 055 candidates) that is about 3 in 10^5.

A payload that is a copy of this journal does not raise it. The bytes before
each embedded magic are the CRC of the embedded frame, not of our prefix. So a
half frame whose payload is the journal up to the last whole frame is still cut
(`TestReviewC6EmbeddedJournalKeepsItsCut`).

A user who wanted to force the match would have to predict the header: the
sequence, the operation ID, the observed time and the incarnation. The
consequence would be a refusal, never a cut.

A copy that holds a frame with the torn sequence or a later one is refused.
That is the older C6 rule (whole frames n and up), unchanged since round 1, and
such a copy cannot normally exist: frame n is written for the first time.

**Is the way out named?** Yes. The C6 row now names both messages and says "As
C4". C4 means:

1. `zpool status` first;
2. then a second look;
3. only after a healthy pool gives the same answer, a restore from a snapshot,
   keeping the volume.

For the 2^-32 case that is a restore, so the volume loses its writes since the
snapshot, but it is a named path, and the refused volume is kept.

### 2. Is the time bounded for the largest frame?

Bounded, but quadratic. Each magic costs a CRC over the prefix before it, so a
tail of L bytes full of magics costs about L²/16 bytes of CRC.
`TestReviewC6TimeOfTheSearch`, here on one core of this container:

| Tail | Magics | C6 |
|---|---|---|
| 64 KiB | 8 175 | 13 ms |
| 256 KiB | 32 751 | 190 ms |
| 1 MiB | 131 055 | 3.2 s |
| 8 MiB (`record.MaxFrame`) | 1 048 558 | 3 min 47 s (measured, `REVIEW_C6_MAX=1`) |

C5 limits a tail to the OPEN's `MaximumBytes`. The daemon and `nfsbudget`
create 1 MiB segments, so on today's volumes the worst case is about 3 s per
look. A confirmed run looks three times (the plan, the plan after J0, and once
more in `CutTail`, which reads but does not search), so C6 runs twice: about
6 s here. A slower guest CPU may take several times that.

Only a segment that some other configuration made larger than 1 MiB comes near
minutes. The format allows that, but no command of this branch does.

**R2-N1 (non-blocking):**

- `endsAt`'s comment ("quick for the frames of at most 64 KiB that the service
  writes") is true for frames but not for tails: C5 admits a tail up to the
  segment's maximum.
- A cheap bound: try at most the last K magics, or skip `endsAt` once `at` is
  past the largest frame the writer can produce. Alternatively, combine CRCs
  incrementally: one pass, O(L).

Not needed for today's 1 MiB segments.

### 3. Is the changed test right?

Yes. It plants the same state as before and now requires a C6 refusal. The
200 bytes of frame 5 are not a whole frame, so the refusal can only come from
the new `endsAt` at the magic of frame 5: the old "whole tail as one frame"
check fails there, as round 1 showed.

It does not check which C6 message comes. That would pin the path; it is
optional, because `TestInspectTailWholeFrameThenPart` covers the same ground
with every length.

### 4. K2 and N1

**K2 settled.**

- **`C10: the tail was not cut`.** Two rows:
  - "the dataset stayed full for 15s": make room;
  - any other cause, or the evidence holding other bytes: stop and ask.

  The texts match the code: `undoLimit` prints as `15s`, and `carryOut` wraps
  it with "the tail was not cut:".
- **`C2: the service configuration is not admitted`** is now in the C2 row.
- **Errors without a C-number** have a row. It says nothing was changed,
  "do not create a missing file by hand", fix what is named, then step 2.
- **A command that does not come back** has its own section:
  - `zpool status -x`;
  - do not remove `volume.json`;
  - Ctrl-C and `kill -9` do nothing while the call is in the kernel;
  - otherwise leave everything and ask.

  `daemoncli` has a new test for the C10 path in which the evidence is replaced
  at the last moment.

**N1 settled.** C4 now sends the operator to `zpool status` and a second look
before a restore.

**N3 done.** `nfsdev.RepairTail` and its test are removed, and As built and the
implementation order say so.

**R2-N2 (non-blocking):** the hang section says "up to 15 seconds on a full
dataset is normal … if it stays longer, the pool probably does not answer". A
large torn frame full of magics can take several seconds of CPU in C6 alone,
per look. The advice that follows (look at `zpool status`, otherwise wait and
ask) is harmless, so this is wording only: "or the CPU is busy with a large
tail".

### What I ran (round 2)

All at ec777f81 plus `review_9c5_round2_test.go` (8cc55442 on
`9c5-code-review-tests`).

- `go test ./internal/journal/segment/ -run 'TestReview|TestInspectTail' -v`:
  all pass. That includes the changed `TestReviewDamagedLastFrameThenPartial`,
  `TestInspectTailWholeFrameThenPart` and `TestReviewC6EmbeddedJournalKeepsItsCut`.
- `go test ./internal/journal/segment/ -run TestReviewC6Time -v`: the table
  above; the 8 MiB case with `REVIEW_C6_MAX=1` (230 s in all).
- `go test ./internal/daemoncli/ ./internal/storage/storagecrash/ -run 'RepairTail|Torn|RepairChild'`:
  ok (11 s, 23 s).

## Reuse (9c5-reuse, 36f22464 against 721945c0)

Scope: commit 36f22464. The other commits in the range are o55 power-cut work,
which I did not review.

**Verdict: BLOCKED** on one finding, R1. The fix is one option.

The rest holds:

- every pointer, store and checkpoint case I tried is refused or planned as a
  start would plan it;
- the store is not changed in any other case;
- a kill at each step followed by a start with Reuse and Trim serves every
  acknowledged file (the author's test);
- the moved code changes no normal start, except one stricter refusal in
  nfsdev (R2).

### R1: the repair writes into the kept store, and says it changed nothing (BLOCKING)

**Reproduce:**
`go test ./internal/daemoncli/ -run TestReviewEmptyIndexStaysEmpty` on
`9c5-code-review-tests` (09ee5b0d). It fails at 36f22464.

**Steps:**

1. Take a trimmed, torn volume (`tornTrimmed`).
2. Truncate the kept store's `data/index.db` to 0 bytes. A crash between the
   creation of the file and bbolt's first meta pages leaves this, and so does
   damage.
3. Run the dry run.

**Result:**

- The command refuses with C7 ("bucket meta missing … Nothing was changed; keep
  the volume").
- `index.db` now has 16384 bytes. bbolt's `Open` without `ReadOnly` calls
  `db.init()` on an empty file: four pages, then fdatasync (bbolt v1.4.3,
  `db.go:267`).
- `index.OpenBolt` opens read-write, also with `Existing: true`, and
  `storage.ReadKeptEvidence` uses it.

**Why it blocks:**

- **False claims.** The page and the plan say "This command only reads it". The
  refusal says "Nothing was changed". `ReadKeptEvidence`'s comment says "It
  changes nothing". On a trimmed volume this store is the only copy of the
  past.
- **Evidence altered.** AGENTS.md says to preserve failed resources. The 0-byte
  file is the evidence of the crash, and the dry run, which promises to change
  nothing, replaces it with an empty valid database.

The outcome of a later start does not change. It refuses the store either way,
and its own read-write open would do the same write.

**Fix.** `ReadKeptEvidence` opens the index with `bolt.Options{ReadOnly: true}`.
That takes a shared lock, opens the file `O_RDONLY`, and can neither initialise
nor commit; on an empty file it returns an error. `checkExisting` and the record
reads are already views. Keep my test as the guard.

No other write: with `ReadOnly` unset bbolt also commits once at open when the
freelist is not synced, but no code here sets `NoFreelistSync`.

### 1. Pointers, stores and checkpoints

| Case | Result | Evidence |
|---|---|---|
| Checkpoint at the torn frame | C7, store unchanged | `TestRepairTailStoreNamesTheTornFrame` |
| Checkpoint behind it, same frame hash | planned; the cut keeps what it names | `TestRepairTailTrimmed` |
| Checkpoint beside it: the frame it names has another hash | C7 (`checkRecord` compares SHA-256) | round 1, unchanged |
| Store of another volume | C7, `mismatching format marker` (new `checkDataMarker`) | `store-of-another-volume` |
| Store of an earlier epoch of this volume | same marker, older record; C3 if the journal begins after its floor and next floor, else the plan a start with that pointer would make | read: `chooseAnchor` is shared with the start |
| One page damaged: the newer bbolt meta | bbolt takes the older meta, an older checkpoint; planned, cut; a start with Reuse and Trim serves all 24 files; store byte for byte unchanged | `TestReviewDamagedMetaPage` |
| Index damaged as a whole, or gone | C7 | `index-damaged`, `index-gone` |
| Index of 0 bytes | C7, but written to | R1 |
| Pointer half written | `PublishFile` writes `REUSE.tmp` and renames; a damaged `REUSE` is C7 | `pointer-garbage`, `pointer-empty` |
| Pointer to nowhere, to a directory, a link, outside | C7 | `pointer-*` |
| Pointer to a store that a crash left behind | the pointer is published only in `WorkspaceReady`, after the store can serve; an empty workspace behind it is C7 ("holds no store") | `store-empty` |
| Two stores | the pointer decides, as for a start; the other is not opened | read |
| Journal trimmed further than the checkpoint | without the segment that ends at the floor: legal, same digest. One more segment gone: C3, with and without `--confirm` | `TestReviewTrimmedFurther` |
| Trimmed journal, pointer gone | C3 "the journal was trimmed and begins at frame N, and workspaces/REUSE names no kept store" | `pointer-gone` |

### 2. Does the command write into the store?

Apart from R1, no:

- `keptstore.Read` reads the pointer.
- `privateDir` only stats.
- `vfs.NewOS` opens a root.
- `checkDataMarker` reads `format.json`.
- bbolt takes an exclusive `flock` on `index.db`. That is a lock, and it changes
  no byte and no mtime. It is released at close.

The author's `requireSameStore` compares every file of `workspaces/` byte for
byte after each step; my tests do the same. Access times may move with
`relatime`; nothing reads them.

### 3. A kill or a power cut at every step, then a start with Reuse and Trim

- **Kills.** `TestRepairTailTrimmedKilled` kills the command at J0, at each
  evidence write and its sync, after the truncate, and at "done". After each it
  compares the store and checks the second plan. At the end it starts twice with
  Reuse and Trim and reads all 24 acknowledged files. It passes here.
- **Power cuts.** The journal side is unchanged from round 1, and the store is
  never written (once R1 is fixed), so a power cut can only bring back the tail.
  The second run then finds the same evidence. That is argued; it is measured
  only with `HFS_ZFS_TAIL_TRIMMED=1` on a lab VM, which I did not run.
- **After the cut**, the guard of the kept checkpoint stays on (C8 demands it
  for a floor), so the start takes the crash path. My damaged-meta test also ran
  that start from an older checkpoint and served everything.

### 4. The moved code

- **`storage/format.go`.** `checkMarkers` now calls `checkMarker` with the same
  fields and limits (`s.config` after `newStore` filled `Limits.FileBytes`): the
  same behaviour. `checkDataMarker` is used only by the repair.
- **`keptstore.Read`.** It is the old `nfsdev.readReusePointer`, with two
  changes:
  - **R2 (non-blocking):** a `REUSE` that is a dangling symlink was "no
    pointer" before, so an nfsdev start made a fresh workspace and published a
    new pointer over the link. Now it is an error and the start refuses. That
    fails closed and is right for a trimmed volume, but it is a change to a
    normal start, and no doc names it.
  - The quoted pointer is cut to 80 characters in the error.
- **`nfsdev/volume.go`** only calls it.
- **Tests.** The nfsdev, storage and storagecrash tests for reuse, pointer,
  marker and torn tail pass.

### 5. The operator page

I found no advice that leads to removing the store:

- The new "A trimmed volume" section says never to touch `workspaces/` or
  `REUSE`. It says to restore only the whole volume directory, from one
  snapshot, to a new place, keeping the old one.
- The C3 row for a missing pointer says "the store is probably still in
  `workspaces/`. Remove nothing there and ask".
- The C7 rows say "do not empty or remove the store", "do not correct the
  pointer by hand".
- "Making room" still says that nothing inside a stopped volume can be deleted.
- The plan and "done" print the store's path with "Never remove, move or empty
  that directory", but only when the floor is above zero. A store without a
  floor is not the only copy, so that is right.

One wording point, which R1's fix resolves: "This command only reads it" is
false today for a 0-byte index.

### What I ran (Reuse)

- `go test ./internal/daemoncli/ -run 'TestReview(EmptyIndex|DamagedMeta|TrimmedFurther)' -v`:
  `TestReviewEmptyIndexStaysEmpty` FAILS (R1); the other two pass.
- `go test ./internal/daemoncli/ ./internal/storage/storagecrash/ -run 'RepairTail|TornTail'`:
  ok.
- `go test ./internal/nfsfront/nfsdev/ ./internal/storage/ -run 'Reuse|Pointer|Marker|Format|Kept|Reopen'`:
  ok.

Tests: `internal/daemoncli/review_9c5_reuse_test.go` on `9c5-code-review-tests`
(09ee5b0d).

### Reuse, second look (36f22464..74f157fc)

**Verdict: PASS.** R1 is closed at its cause, and R2 is in the spec. One
pre-existing point outside the diff (P1) does not block.

**R1 closed at its cause.** `ReadKeptEvidence` now opens the index with
`BoltOptions{ReadOnly: true}`. `OpenBolt` passes `ReadOnly` on to bbolt, so
bbolt opens the file `O_RDONLY` with a shared lock, and can neither initialise,
grow nor commit. My `TestReviewEmptyIndexStaysEmpty` passes now, unchanged:
the dry run on a 0-byte index refuses with C7 ("the file is empty"), and every
file of `workspaces/` stays byte for byte as it was.

**Short and 0-byte files are refused before bbolt touches them.**
`checkWhole` runs before `bolt.Open` and uses only `Stat`, `os.Open` read-only
and `ReadAt`. It refuses:

- a file that is not regular;
- a file of 0 bytes;
- a file with no valid meta page (magic, version, FNV-1a over the first 56
  bytes, the same as bbolt's own);
- a file shorter than `pgid × page size` of a valid meta. It takes the larger
  of the two metas: a short file under the newer meta would otherwise be a page
  fault in the mapping.

The second meta is read at the page size that a valid first one names, or
searched from 1 KiB to 16 MiB as bbolt's `getPageSize` does. I checked the
field offsets against bbolt v1.4.3's `meta`: page size at 8, pgid at 40,
checksum at 56. `index-0-bytes`, `index-one-page`, `index-short` and
`index-damaged` in the author's test refuse with these texts. The volume's lock
excludes a change between the check and the open.

**Other callers of `index.OpenBolt` behave as before.** The change is:

- `Existing = Existing || ReadOnly`;
- `checkWhole` only when `ReadOnly`;
- `ReadOnly` passed on to bbolt.

`ReadKeptEvidence` is the only caller with `ReadOnly`. These keep their
read-write opens: `storage/blocks.go:231`, `reopen.go:99` and `:280`, and
`powercut/block.go:212`. The `index`, `storage` and `powercut` tests that I ran
pass.

**R2.** Durability part 3 now names the dangling `REUSE` symlink that refuses
an nfsdev start, with `TestReuseDanglingPointer`.

**P1 (pre-existing, outside the diff, non-blocking).** A start's own reads of
a kept store still open read-write: `KeptRecord` (reopen.go:280, from
`startAnchor`) and `openKept` (reopen.go:99, R1 of S5).

On a 0-byte `index.db` bbolt fills the file: 16384 bytes, synced.
`KeptRecord` then answers "not found" with no error.
`TestReviewStartFillsEmptyIndex` (storage, e90fb159) pins this. It contradicts
Durability part 3 ("For R1-R5 refusals `index.db` stays byte for byte as it
was") for exactly that file.

It changes no outcome: the start then refuses the store or reads from genesis,
as it would for the 0-byte file. After that the repair's reader refuses the
filled file too, with "no format marker" or "the workspace holds no store".

**Suggestion:** use `checkWhole`, or a read-only open, in `KeptRecord`, and
open read-write in `openKept` only after it has passed. That belongs to a
storage task, not to 9c5.

**Not judged here:** the flakiness of `repair_tail_trimmed_test.go` (two
rotations close together); you handle it. In my run all `RepairTail` and
`TestReview` tests in `daemoncli` passed once.

**Ran:**

- `go test ./internal/daemoncli/ -run 'TestReview|RepairTail' -v`: all pass.
- `go test ./internal/index/ ./internal/storage/ ./internal/powercut/ -run 'ReadOnly|Whole|Bolt|Existing|Kept|Reopen|Block'`:
  ok.
- `go test ./internal/storage/ -run TestReviewStartFillsEmptyIndex -v`: passes,
  and logs the 16384 bytes.

## Linear C6 (rc5-small-code, e8a38ba9 against 43700adb)

**Verdict: PASS.** No finding blocks.

The kept prefix checksums give the same CRC-32C as `crc32.Checksum`, bit for
bit, at every length I tried. The new C6 refused every tail that the old one
refused. It refuses more only where an inner frame of the stream, numbered n or
later, has its right checksum but `record.Decode` does not take it. That is
intended, and I found no ordinary half frame that it newly refuses.

Tests: `internal/journal/segment/review_rc5_test.go` on `9c5-code-review-tests`
(edb3ebfc). They copy the old `endsAt`, `wholeFrame` and `checkNoWholeFrame`
from 43700adb as the reference. Every tail goes through both versions. The test
fails if the new version allows a tail that the old one refused. It also fails
if the new version refuses a tail that the old one allowed and no checksum-only
frame (right checksum, rejected by `Decode`) is in it.

### 1. Old against new

**Hand-made tails (11,647):**

- each of the fixture's four frames at every offset of a tail of 2 KiB plus
  three frames. Frames 1-3 are below n and allowed; frame 4 is n and refused;
- every frame cut off by the end, at every third length;
- frame n inside the payload of an inner frame n+1 (overlapping), at offsets in
  steps of 13;
- frame n ending at a magic, every 5 bytes. Each case is also tried with that
  magic damaged;
- frame n ending at each piece of a magic at the tail's end (0 to 7 bytes),
  with the tail's length at 148, 1023, 1024 and 3072 plus that piece;
- inner headers whose length field says 0, 147, 148, exactly the rest of the
  tail, MaxFrame and 2^32−1, and each of these plus one.

The result: 3,270 refused, 8,377 allowed, and no difference from the old C6.

**A sum of 0.** The checksum field was forced to 0 by solving for four payload
bytes. Frame n ending at 1024, at 1028 and at 1000, and an inner frame across a
kept-sum border, are all refused, by both versions. (An end at 148 leaves no
payload to force, so the test skips it.)

**Random tails (3,000).** Each is 148 bytes to 6 KiB, mixing:

- random bytes, magics, zeros and pieces of magics;
- headers with random sequence and length;
- real frames;
- frames with a right checksum that do not decode;
- frame n ending at a magic.

| Result | Tails |
|---|---|
| Both refuse | 2,005 |
| Only the new one refuses, every time explained by a checksum-only frame | 485 |
| Neither refuses | 510 |
| The old one refuses and the new one allows | **0** |

**8 MiB** (MaxFrame − 1) of random bytes:

- with nothing in it, both versions allow it;
- with a whole frame n at 4 MiB (a kept-sum border) or at the very end, both
  refuse;
- with frame n ending at a magic 8 or 3 bytes before the end, or at the end,
  both refuse.

### 2. The combination of prefix checksums

`TestReviewRC5SumsAreExact` checks `before`, `between` and `replaced` against
`crc32.Checksum`:

- at lengths 0, 1, 1023, 1024, 1025, 3072, MaxFrame − 1 and MaxFrame;
- at ends 0 and the length, at each kept sum ±1, and at 64 random ends;
- for each end, `from` = 0, the end itself (an empty stretch gives 0, which is
  `crc32.Checksum(nil)`), half, one before, one block before, and a random one.

`kept` has exactly `len/1024 + 1` entries, so `before(len)` with `len` a
multiple of 1024 reads `kept[len/1024]` and is in range.

`shiftSum` agrees with two half shifts for every power of two up to 2^61, and a
shift by 0 is the identity. No overflow:

- the lengths are at most 8 MiB, an `int`, and `byteShifts` has 64 entries;
- `mulSums` stays in `uint32`;
- `uint32(end)` in `endsAt` is safe below 2^32.

The combination is `crc(A‖B) = shift(crc(A), |B|) ⊕ crc(B)`, zlib's
`crc32_combine`. The pre- and post-inversion cancel, which the exact
comparisons confirm.

### 3. Without `record.Decode`: can an ordinary half frame be refused?

The new `wholeFrame` refuses an inner frame when four things hold:

- its magic is right;
- its sequence is n or later;
- its identity (volume, generation, configuration, epoch) is this stream's;
- `total` fits and the CRC-32C over `[at, at+total−4)` is right.

That checksum is exactly the one `record.Decode` checks (`frame.go:210`). So
everything the old version refused is still refused, and the new refusals are
frames that are byte-exact apart from what `Decode` checks beyond the checksum,
such as an unknown kind.

**Can the payload of a genuine half frame n hold that?** It would need an image
of a frame of this very stream, numbered n or later, with its right checksum.

- At random, a checksum matches with probability 2^−32 per magic with this
  identity.
- A file that copies this volume's journal from before a rollback (a snapshot
  restore that reuses sequence numbers) would hold real frames. Those decode,
  so the old version refused them too.
- I found no way to get a frame with a right checksum that this code wrote and
  `Decode` rejects.

So no volume that could be repaired at 43700adb is refused now. The design
note's "this refuses more, never less" is true. A frame written by a later
format version (a new kind) would now refuse a tail that the old version cut.
That is fail-closed, and right.

### 4. Memory

- `sumTail` keeps `len/1024 + 1` `uint32` values: 32 KiB for 8 MiB, next to
  the 8 MiB tail that `readTail` already holds. It makes no copy of the tail.
- `endsAt` now builds its header in a 144-byte array on the stack. The old code
  cloned a header on the heap for every magic.
- Time: I did not repeat the timings in the design table.
  `TestReviewC6TimeOfTheSearch` (round 2, rewritten by the author) passes with
  its 60 s limit. My 8 MiB tests take 0.07 s.

**Ran:**

- `go test ./internal/journal/segment/ -run TestReviewRC5 -v`: all four pass
  (0.4 s).
- `go test ./internal/journal/segment/ -run 'TestReviewC6|TailSums|InspectTail|Tail'`:
  ok (1.1 s).

## P1 (rc5-small-code2, f65bc734 against 43700adb)

**Verdict: PASS.** No start decides differently, and a kept `index.db` of
0 bytes now stays at 0 bytes.

**The change.** `reopen.go` now checks the size before bbolt opens the file:

- `openKept` takes the size from the `Stat` it already made. After
  `checkPrivate`, a size of 0 is the refusal `open index: the file is empty`.
- `KeptRecord` treats a size of 0 like a missing file: not found, no error.

Neither passes `index.db` to bbolt any more.

**Does any start decide differently?** No.

- **`KeptRecord`, before.** bbolt filled the file, `checkExisting` failed, and
  my P1 test logged "found false, err nil". That is the answer it gives now
  without opening the file.
- **`openKept`, before.** It filled the file and then refused with
  `open index: index: corrupt record: bucket meta missing`. Now it refuses with
  `open index: the file is empty`. Both are `ErrReuseRefused`, so the fresh
  workspace follows in the same way, or fails closed without one.
- **A second start, before,** found the filled file, which has no buckets, and
  refused the same way. Now it finds the empty file and refuses the same way.

The author's `TestEmptyIndexDecidesAsFilled` (storagecrash) compares the two
directly. It runs two copies of a volume, one with the empty file and one with
the file bbolt makes of it, which is what every start before saw. Each copy is
started twice. The outcomes are equal in every field:

- error;
- refusal reason up to `open index:`;
- `ErrReuseRefused`, reused, fallbacks;
- anchor;
- the latest workspace;
- the files served, and the diff against the acknowledged files.

| Case | Both starts, both copies |
|---|---|
| No floor, Reuse on | refused, then a fresh workspace 2 serves all 4 files. The second start reuses workspace 2 |
| No floor, no fresh workspace | `ErrReuseRefused`, nothing served |
| No floor, Reuse off | fresh workspaces 2 and 3, all 4 files served |
| Trimmed (floor), Reuse on, no fresh workspace, or Reuse off | `journal stream corruption: segment gap/overlap`. No record means a read from genesis, which a trimmed journal fails. Fail-closed, as before |

Without a store at all, the code paths are unchanged: `ErrNotExist` comes first.

**A crash between creating `index.db` and its first commit in a normal fresh
start.**

- bbolt's `Open` creates the file and fills it (`init`, then fdatasync) before
  the store does anything. A crash in between leaves 0 bytes in the new
  workspace.
- nfsdev publishes `REUSE` only in `WorkspaceReady`, so the next start does not
  name that workspace. It starts fresh again and leaves the workspace alone:
  the same as before.
- Where a start does read such a workspace, it is the "no floor" row above:
  the same decision as before.

**Is the file now untouched?** Yes.

- After every start in the table, `fileTree` of the store holding the empty
  file is byte for byte as before (`sameTree`).
- The author's storage-level tests check that `index.db` stays at 0 bytes:
  - `TestReviewStartKeepsEmptyIndex`: `KeptRecord`, then `Reopen` (which
    refuses), then `ReadKeptEvidence`;
  - `TestReviewStartKeepsLoneEmptyIndex`: my P1 case, turned round.
- Durability part 3 ("index.db stays byte for byte" on a refusal) now holds for
  this file.

**Note (pre-existing, outside this change, not blocking).** The starts still
open a short non-empty `index.db` read-write in bbolt, without
`checkWhole`:

- bbolt writes nothing to a non-empty file at open; the freelist commit needs
  `NoFreelistSync`, which no code sets.
- A short file whose meta page is valid can still fault in the mapping, as
  `readonly.go` says.

`TestCutIdentityReopens/*/short` passes, but that case is a short journal cut
identity, not a short `index.db`. Using `checkWhole` here too would close it.

**Ran** at f65bc734, in a detached worktree:
`go test ./internal/storage/ ./internal/storage/storagecrash/ -run 'EmptyIndex|Reuse|Reopen|Kept' -v`.
Both packages pass (0.04 s, 6.7 s).
