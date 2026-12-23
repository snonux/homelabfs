PASS

(Round 3 at 0c0ca26d, at the end: PASS; R2-B1 is fixed. Round 2 at 4f75ba66
was BLOCKED on R2-B1; round 1 at 4727e20b was BLOCKED on B1 and B2.)

# Durability review: gc5 on a full ZFS dataset (gc5-zfs-full, 4727e20b)

Report only: nothing on the task branch is changed. The base is `origin/main`
(11 files, +974/-66). I ran no full suite and used no lab host. The tests are
on `gc5-zfs-review-tests` (c60da6c1).

**Verdict: BLOCKED.** Two findings block.

- **B1 (behaviour and doc).** A start on a dataset that is still full can
  leave corruption behind an acknowledged frame, where the spec promises a
  torn tail. The case is narrow and the fix is about five lines.
- **B2 (doc).** Journal-format part 2 still says that the undo syncs before
  it reports.

The rest holds up. The background cut touches only the failed writer's own
descriptor, and Close ends it before that descriptor goes. Nobody acts on the
error as if the cut were done, and I found no data race. The model is
harsher than the measurements in most points; where it is kinder is listed
under question 7.

## Findings

### B1: a start on a still-full dataset leaves corruption, not a torn tail (BLOCKING)

**Sequence:**

1. A frame fails on a full dataset, and its undo cuts it without logging the
   cut.
2. Within the same transaction group the process stops and starts again,
   still on the full dataset.
3. J0 syncs the open segment. That logs the half frame's writes.
4. `logSize` fails with EDQUOT, and its error is ignored (`undo.go:152-157`),
   so no size is logged behind those writes.
5. Room comes back (an operator raises the quota, a trim, some other freeing),
   and a short frame is appended and acknowledged.
6. Power is lost before the cut's transaction group is written.

**Result.** The intent log replays the half frame's writes, then the new
frame over the start of them. The rest of the half frame follows the
acknowledged frame without a frame start.

- `Recover` refuses with `…-open.hfj at 642: journal format 2: magic`. That
  is corruption, not a `TornTail`.
- Journal-format part 2 forbids calling it a torn write and erasing it, so
  neither 9c5's command nor any start gets past it.
- No acknowledged byte is lost, but the volume stays shut, which is
  stronger than the refused torn tail the spec promises.

**The spec.** Durability part 3, "What is left", says: "The same holds for a
start within those seconds on a dataset that is still full". "The same" is
the half frame coming back as a torn tail. That is not what happens. The
author's own `TestStartAfterFullLogsTheSize` names exactly this outcome
("garbage behind an acknowledged one"). It covers only the case where room
came back before the start.

**Reproduce:**

```
go test ./internal/journal/segment/ -run TestReviewStillFullStartThenRoom
```

On `gc5-zfs-review-tests` it fails on 4727e20b with the line above.
`TestReviewStartOnStillFullDataset` passes: the start itself works and serves
every acknowledged record.

**Fix (checked in a throwaway tree, not committed):**

- `logSize` records that its truncate failed.
- `write` repeats the same-size truncate before the writer's first
  `WriteAt`, and fails as the write would if it still fails.

With that change `TestReviewStillFullStartThenRoom` passes ("the journal
opens"), and all undo, full, J0 and start tests stay green. This adds no new
way to fail: on a dataset where that truncate fails, the write fails too.

### B2: Journal-format part 2 says the undo syncs, then reports (BLOCKING, doc)

`02-record-kinds-and-segments.md` l.225-229 says the writer "truncates the
open file to where that write began, syncs it, and then reports the error".
On a full ZFS dataset, which this change is about, it now reports at once and
syncs later in the background, after a truncate succeeds. The sentence added
at l.239 ("The file's size decides …") does not correct it.

**Fix:** "… truncates the open file to where that write began and reports
the error; the cut is synced before the report, or, if the truncate returned
an error, in the background once one succeeds (Durability part 3)."

**Reproduce:** read l.225-241 next to `undo.go:60-73`.

### N1: Close is the only guard against the background cut (non-blocking)

`redoLater` cuts a file that nothing in the package locks. A second writer on
the same stream in the same process, opened before the first failed writer is
closed, gets its acknowledged frame cut away by the first one's repetition.

I found no production path that does this: `fsservice` closes its writer on
every error path and in `Close`, `nfsdev` holds its volume lock, and the
daemon holds its flock. So this does not block. The guarantee rests on the
comment ("Close ends the repetition before it returns"), not on code.

**Reproduce:** the probe below (not committed). It reports "1 records
readable, 2 acknowledged".

```go
w1, before, _ := fullWriter(t, z, s, 3, false) // repetition running
z.setQuota(false, 0)
w2 := mustWriter(t, z, s, bigOptions(s, 50))
mustAppend(t, w2, s); _ = w2.Close()
time.Sleep(2 * undoEvery)                       // w1's cut lands
// records(readAll(t, z, s)) == records(before), not +1
```

**Suggestion:** have `NewWriter` refuse a stream whose earlier writer in the
process still repeats a cut (a small package registry), or have the
repetition check the size it expects before it truncates.

### N2: a stalled truncate makes Close hang without end (non-blocking)

`Close` holds `w.mu` and waits in `redo.end()` for the last try. If the pool
suspends during those 15 s (failmode=wait), `Truncate` blocks, and so do
`Writer.Close`, `Usage` and `End`. `Service.Close` blocks too, with
`sourceCut` held.

Before this change `Writer.Close` did no I/O. `Service.Close` already hangs
on a suspended pool in `CloseClean`, so the daemon is no worse off, but the
claim "a stop makes one last try" is unbounded.

The other cases are bounded:

- **Space never returns:** the repetition gives up at 15 s plus one tick.
- **Stop at once:** exactly one truncate, then Close returns.

**Reproduce:** a backend whose `Truncate` blocks on a channel after the
fault; `Close` does not return until the channel is released.

### N3: the repetition's outcome is reported to nobody (non-blocking)

On the ZFS path the error no longer carries "undo of the failed write" (good:
the file is right). But nothing reports that the cut is not yet durable, or
that the repetition gave up after 15 s. The operator learns only at the next
start, which refuses.

No code parses the text (grep: no consumer), and the writer is sticky either
way. One log line or counter for "cut deferred / durable / given up" would
make o55's evidence and an operator's diagnosis possible.

### N4: other syncs can commit the half frame's writes (non-blocking, doc)

Inside the process nothing else syncs the open segment between the failed
truncate and a successful one:

- the writer is sticky, and `Flush` and `Seal` refuse;
- the trim syncs directories, which on ZFS commit only the directory's own
  log records;
- the store never syncs journal segments.

Outside the code, by my reading of the OpenZFS FreeBSD source (to be
measured):

- `sync(2)` / `sync(8)` from any process calls `zil_commit(zilog, 0)`, which
  commits every file's pending writes;
- a dataset with `sync=always` logs the half frame's writes as they are
  written;
- any other process that fsyncs the file does the same.

Each has J0's effect. Without a later append, that is the documented torn
tail; followed by a start and an append within the window, it is B1. A
`zfs snapshot` forces the transaction group out, which makes the cut durable,
so it helps.

**Suggestion:** name `sync(8)` and `sync=always` next to J0 under "What is
left". `tools/lab` should not run a dataset-wide `sync` during o55's undo
case.

### N5: o55's `segment.undo-synced` point may not be reached (non-blocking)

`powercut` needs one cut at each of the three undo points (`judge.go:57`). On
the ZFS path `undo-synced` fires only in the background, and only if a
truncate succeeds within 15 s. An undo volume whose quota is not freed then
never reaches it, and that point stays INCONCLUSIVE.

A held failpoint in the goroutine also makes the job's `Close` wait until
the cut, which is harmless. Check `round.go:188-190` once on the lab.

### N6: the 9c5 marker proposal is not on this branch (no verdict)

Neither `gc5-zfs-full` nor `origin/9c5-design` holds a marker proposal; grep
finds no "marker" in the journal docs. I cannot judge it.

One requirement follows from B1: a marker that only marks "a frame was being
written here" does not help if bytes from a half frame can also follow an
acknowledged frame. Fix B1 so that this cannot happen, or the marker must
cover that case as well.

## Answers to the seven questions

**1. The background goroutine.** It has the failed writer's own descriptor
and offset, passed by value (`undo.go:108`), and never takes `w.mu`.

- **Later writer or second start in the same process:** `Close` waits for it
  (`redo.end`) before `file.Close`, so it cannot cut a later writer's frames
  if callers close, and they do. See N1 for the case where they don't.
- **Sealed or renamed segment:** a segment is renamed only after a
  successful SEAL write and sync. After a failed write the writer is sticky,
  so the descriptor always names the file it cut.
- **Trim:** trims remove only closed segments.
- **Undo running twice:** it cannot run twice on one writer, because the
  first failure makes the error sticky, so `w.redo` is never overwritten.
- **Reused descriptor:** `end` runs before `file.Close`, so the descriptor
  cannot be closed and reused while the goroutine holds it.
- **Leak:** at most 15 s if `Close` never comes.
- **Panic:** only vfs calls; a panic there ends the process.
- **Races:** `go test -race -run 'Undo|Full|ZFS|J0|StartOnly'` passes. The
  failpoint package is atomic.
- **Redo:** the goroutine is the undo's own repetition, not the start's
  redo. A start's redo comes only after `Close`.

**2. Acting on the error.** The writer is sticky (`fail`).

- `End()` returns `ok=false`, so `cleanEnd` names 0 and the S6b guard stays.
- `fsservice` blocks and opens no fresh writer (the only `NewWriter` is in
  `New`).
- Nothing acknowledges, seals, publishes, checkpoints or trims on the
  belief that the undo is done.
- A restart is the one actor, and its only gap is B1.
- The lost text hides nothing from code (N3).

**3. Other syncs meanwhile.** In the process: none (N4). Outside it: J0 of
a start (documented), `sync(8)`, `sync=always` and other processes (N4).

**4. logSize.**

- **Cutting acknowledged bytes:** it cannot. It truncates only to the size
  that `Stat` reports and that equals the verified end. `Stat` and truncate
  run in one process under the writer, the path is the recovered segment's,
  and other appenders are kept out by the volume and daemon locks.
- **Ignoring its error:** right for the start, which must not be refused.
  An EIO would come back from the next sync anyway.
- **A start on a still-full dataset:** works and serves every record
  (`TestReviewStartOnStillFullDataset`).
- **But:** ignoring the error opens B1.

**5. 15 s and 1 s.**

- **Space never returns:** it gives up silently (N3), and the torn tail
  stays, refused, as documented.
- **Stop at once:** one try.
- **Suspended pool:** `Close` hangs (N2).
- **Late transaction groups:** on a full or busy pool a group can take
  longer than 5 s to be written (open plus syncing). 15 s is argued, not
  measured. Giving up early only leaves the documented gap, because the cut
  still reaches disk with its group.

**6. The specs.**

- The Durability section is right about the mechanism, the writer and the
  next start's truncate. Its "What is left" is wrong for the still-full
  start (B1) and leaves out `sync(8)` and `sync=always` (N4).
- Journal-format part 2 is stale (B2).
- The claim that other truncates and failed writes need no change is argued,
  not tested. I did not check reads served by a blocked service whose
  payload file a failed truncate shortened in memory; that is worth a
  sentence.
- Marker proposal: see N6.

**7. The model (`undo_full_test.go`) against the measurements.**

Harsher than reality:

- a half frame at any offset and length, where only aligned frames were
  measured;
- room returns only at the next group (5 s), where 1 to 3 s was measured;
- an fsync behind a failed truncate commits the half frame (fits "2 of 2").

As measured: EDQUOT with 0 bytes, the truncate that shortens and still
fails, the cut that holds after a successful truncate and sync, and the
cut's group making it durable.

Kinder than reality:

- **One group at a time.** The model has one transaction group, written at
  exactly 5 s. ZFS has open, quiescing and syncing groups, and writing one
  can take longer, so "next group" at 7 s is optimistic.
- **Only the writer's fsync.** The model has no `sync(8)`, `sync=always` or
  other syncer (N4).
- **Quota only.** A full pool (ENOSPC, slop space) is not modelled.
- **Never stalls.** Its truncate and sync never block (N2).

None of these makes a model test pass where reality would lose data. B1 was
found with the model itself.

## TestZFSFull: reaching the inside of a frame on purpose

1 MiB plus a header is never a multiple of 128 KiB, and the offsets drift,
so the test never hit the only measured shape. On `gc5-zfs-review-tests`:

- **`sized(t, w, s, n)`** builds a write record whose encoded frame is
  exactly `n` bytes. It encodes with the writer's next sequence and corrects
  the data length, in at most a few rounds.
- **`alignZFS(t, w, s)`** appends one frame that ends on a 128 KiB boundary,
  at least 4 KiB long.
- **`fillZFSFull`** aligns once, then appends frames of exactly
  `sized(8*zfsRecord)` = 1 MiB.
- **`TestAlignedFrames`** checks on the simulator that every frame then
  begins and ends on a record.

Measured odds for that shape were about 1/3 on a quota and 5/8 on a full
pool, so a few runs should give one half frame. A frame can still fail
exactly between two frames (about 1 in 8), and the ballast retry stays for
that.

## What I ran

- `go test -race ./internal/journal/segment/ -run 'Undo|Full|ZFS|J0|StartOnly'`
  on 4727e20b: ok.
- On `gc5-zfs-review-tests`, the new tests:
  - `TestReviewStartOnStillFullDataset`: PASS;
  - `TestAlignedFrames`: PASS;
  - `TestReviewStillFullStartThenRoom`: FAIL, by design; it reproduces B1;
  - `TestZFSFull`: SKIP (no dataset).
- B1's fix in a throwaway tree (not committed): the B1 test and every undo,
  full and start test pass.
- N1 probe in a throwaway tree: it shows the cut acknowledged frame.

## Round 2 (4727e20b..4f75ba66)

Scope: only this range. It fixes B1, B2 and N1 to N6 of round 1, merges
`gc5-zfs-review-tests` (c60da6c1) and brings the 9c5 design
(`docs/design/Torn-tail-repair.md`).

**Verdict: BLOCKED** on one doc finding, R2-B1: the spec promises a lock the
code can release. The fix is one sentence, or three lines in the two places
that release the lock.

The rest:

- Round 1's B1 and B2 are fixed.
- N1, N3 and N4 are resolved.
- N2 is resolved, with one limit pinned by a test (R2-N1).
- N5 and N6 are answered.

### Round 1 findings now

| Finding | Status | Evidence |
| --- | --- | --- |
| B1 | **fixed** | `logSize` keeps the error in `w.owed`. `settle` repeats the same-size truncate in `Append`, `Seal` and `Ready`, under `w.mu`, before any frame. My `TestReviewStillFullStartThenRoom` now passes. The author's `TestOwedTruncateComesFirst`, `TestNotReadyIsNoFailure` and `TestStartOnFullPool` pass. |
| B2 | **fixed** | Journal-format part 2 l.226-230: the cut is synced before the report, or in the background once a truncate succeeds. |
| N1 | **resolved, gap stated** | Size check before each repeated truncate; see question 2. |
| N2 | **resolved, one limit** | `Close` waits at most 5 s, without `w.mu`, and reports `ErrUndoRunning`; see question 3 and R2-N1. |
| N3 | **resolved** | Log lines for put off, durable and given up (`TestUndoIsLogged`). |
| N4 | **resolved** | `sync(8)`, other fsyncs and `sync=always` are named, as read from the source, not measured. |
| N5 | not addressed (lab) | Still to be checked once on the lab: o55's `undo-synced` point needs room to come back within 15 s. |
| N6 | **answered** | The marker proposal is in Torn-tail-repair "Still open"; see question 4. |

### Question 1: does anything write behind the open segment before the owed truncate?

**No path found.**

- **Writer.** Only `Append` and `Seal` write frames, and both call `settle`
  first, under `w.mu`. The OPEN of a rotation, its SEAL and the rename all
  follow from `Append` after `settle`.
- **NewWriter** writes nothing after `logSize`, only its sync of the file and
  of the directory. A stream recovered ending in a SEAL owes nothing: its
  next OPEN goes to a new file. `TestNewSegmentOwesNothing` covers the OPEN
  that failed after a SEAL.
- **Flush** writes no frame. `owed` is set only at a start, so no later
  failure can create a new debt.
- **Trim** removes closed segments only, and syncs directories. It never
  touches the open file.
- **Receiver, origin, snapshot.** None of them uses a `segment.Writer`
  (grep: the only users are `fsservice`, `transactions`, `nfsdev` Init and
  `daemoncli` init).
  - The two init paths make new streams, which owe nothing.
  - `origin_source` and `storage/snapshot` write files of their own, not the
    open segment.
- **fsservice.** Every journal write goes through `journalProtected`, then
  `admitPaced`, then `admitJournal`. `admitJournal` asks `Ready` before
  anything. The pace's step (`takeStep`, a SEAL) comes only after that
  admission.
- **Start sweep and recovered plans** go the same way. The sweep takes
  NoSpace as "try later" (`lifetimes.go:286`).

**Is NoSpace the right answer?** For a full dataset, yes. NFS sees ENOSPC,
reads go on, and the first command after room returns settles the truncate.
`TestStartOnFullPool` shows create, unlink, create refused, reads served, no
block, then a create that is kept across a crash. See R2-N2 for the case
where the truncate fails for another reason.

**Does a refused command leave anything behind?** No.

- `reserve` asks `Ready` before it makes the reservation file, so a refusal
  there leaves no file. `refused()` then calls `released`, which finds no
  entry and returns, and `unused` gives the operation ID back.
- `admitJournal` refuses before the first append.
- A passing `Ready` clears `owed` for good. So a reservation made after it
  cannot be refused by the debt later in the same command.
- In `transactions`, which is not a daemon path, `Append` returns
  `ErrNotReady` as a plain error. That error is not sticky, so nothing is
  left half done there either.

### Question 2: the size check before the repeated truncate (N1)

`try` looks at the size and, if it differs from the size the repetition
began with (`seen`), stops with `errOvertaken`. The probe from round 1 (a
second writer appends while the first is still open) now keeps both frames.

The gaps left:

1. **Look, then cut.** A second writer that appends between the look (`Stat`)
   and the truncate is not seen. The code comment says so and refers to
   `NewWriter`'s precondition.
2. **No size at the start, no check.** If the `Stat` in `redoLater` fails,
   `seen` is -1 and every check is skipped, as in round 1. That is rare, an
   EIO on a stat.
3. **Size, not identity.** A second writer whose own failed append is undone
   back to exactly `seen` looks unchanged. That is harmless: its frame was
   never acknowledged, and the cut goes to the same size.
4. **The precondition.** It is kept by the flock and one service per volume,
   not by code. That is sufficient for the product.

None of these blocks.

### Question 3: can a truncate that hangs past Close cut a new writer's file? (N2)

**In code: yes, nothing stops it.** After `ErrUndoRunning` the goroutine
keeps the descriptor; it is closed only when the call returns, so the number
is not reused. A truncate that is already past `try`'s look and its `gone`
check goes through when the pool answers. A `Stat` that hangs is harmless:
`gone` is checked after it.

**On FreeBSD/ZFS, very likely not**, by the kernel's order:

- `zfs_setattr`, then `zfs_freesp`, then `zfs_trunc` hold the vnode lock and
  the file's range lock while they wait for a transaction.
- A new writer's recovery reads, `Stat`, writes and syncs of that file wait
  behind them, in this process or any other.
- So the truncate is carried out before anything the new writer does.
- On the ZFS path the file is already short (`seen` equals `size`), and that
  truncate cuts nothing.

This is argued from the source, not measured.

**Pinned:** `TestReviewNoGuardAfterGivingUp` on `gc5-zfs-review-tests`
(2417d582). On a model file system that does not order calls to one file,
the late truncate cuts the new writer's acknowledged frame. The test passes
by asserting that loss and must change if a guard is added. The cheap guard
is to keep the volume's flock while a writer reports `ErrUndoRunning`
(R2-B1).

### R2-B1: the lock is not held as the spec says (BLOCKING, doc)

Durability part 3 ("A stop") says: "The stop still waits in the store's last
commit, as before gc5. The process cannot exit before the pool answers, so
the volume's lock stays held until then." `undo.go`'s `end` comment says the
same.

**What the code does:**

- `nfsdev.Volume.Close` (volume.go:387-401) and the daemon's lifecycle
  (lifecycle.go:155) close the flock after `Service.Close`, whatever it
  returned.
- `Service.Close` waits in the store only while the store still serves:
  `Store.Close` commits only if `ready && idx != nil && cat.err == nil`
  (blocks.go:259).
- A store whose commit failed earlier, for example with ENOSPC on the same
  full dataset, does no I/O on close.

**Result.** The service returns `ErrUndoRunning`, and the volume releases its
flock while the truncate still hangs. Another process can then take the
volume. Its safety then rests on the kernel's order from question 3, not on
the lock. The process may indeed hang in exit, but the lock is already gone.

**Reproduce (by reading):**

1. A store commit fails with ENOSPC (`cat.err` is set).
2. A journal write fails, and its cut is repeated in the background.
3. The pool suspends.
4. `Volume.Close`: `Writer.Close` returns `ErrUndoRunning` after 5 s,
   `Store.Close` skips its commit, and `v.lock.Close()` runs.

**Fix, either:**

- (a) `nfsdev` and the daemon keep the lock, and do not close the
  descriptor, while `errors.Is(err, segment.ErrUndoRunning)`, so the process
  holds the lock until it exits; or
- (b) the spec and the comment state the kernel-order argument instead of
  the lock.

(a) is the stronger fix and about three lines in each place.

### R2-N1: a hang inside Append still holds w.mu (non-blocking)

If the pool suspends inside the synchronous first cut, or in `settle`'s
truncate, the call hangs holding `w.mu`. `Close` (which takes `w.mu` first),
`Usage`, `End` and `Ready` then hang too. `Service.Close` waits for the
worker before it gets that far, so the daemon is no worse than before gc5.
But "Close waits at most 5 s" holds only for the background repetition.
Worth half a sentence.

### R2-N2: a truncate that keeps failing for another reason reads as a full disk (non-blocking)

`settle` turns any error into `ErrNotReady`, which fsservice answers as
NoSpace: an EIO, a size that differs from the verified one, or a read-only
dataset. That goes on for as long as the error stays. The service does not
block, clients see ENOSPC, and the log has one line at the start: a failed
retry is not logged again (only success is).

A size mismatch should not happen after recovery verified the size, but if
it did it would not go away by itself. **Suggestion:** map only EDQUOT and
ENOSPC to `ErrNotReady`. Treat anything else as a failure that blocks, or at
least log each failed retry at a limited rate.

### R2-N3: the 9c5 design carries stale statements about gc5 (non-blocking)

Nothing in `Torn-tail-repair.md` reads as built:

- the summary says "Design only";
- Decision 6 says "Nothing is built before gc5 is merged and the o55 power
  cuts";
- the test plan is "written first against a stub";
- the marker is "not decided, not built".

`Index.md` has its line, and Durability and Journal-format name no 9c5 code.

Stale statements, written before gc5 existed:

- l.31-35: gc5 is "not yet pushed", and "The writer truncates …, syncs it,
  and stays failed". On a full ZFS dataset it now reports before the sync.
- l.389-393, "Not verified": "that a truncate works on a full pool come[s]
  from … general knowledge, not from a run". Now measured: it cuts and
  returns EDQUOT, and the cut is not logged.
- l.397: "gc5 was not readable yet".
- l.12-14: "(0c5) exist only there". Those branches are merged now.

A dated note at the top ("written before gc5; see Durability part 3 for
what gc5 does") would do. The design is not normative, so this does not
block.

### Question 4: the 9c5 marker proposal (round 1's N6)

The marker is sound as a direction:

- an unlink on a full ZFS dataset frees space, so it can still run;
- a directory sync commits the directory's log records, not the file's
  writes;
- "marker gone plus a torn tail at B" then shows that the tail came from a
  write that failed while the process lived;
- it rightly excludes bytes behind an acknowledged frame, which `Ready` now
  prevents.

Conditions it must add before it is decided:

1. **A new marker is durable before the first frame.** The new marker (file
   and directory sync) must be durable before the first frame of its
   segment, after `settle`. Otherwise a crash in between leaves a later
   kill's tear without a marker, and a start would cut a tail it cannot
   prove.
2. **A lying fsync.** It does not answer C7: a torn acknowledged frame with
   the marker present still refuses, as today. That should be said.
3. **One marker per open segment, with its life cycle.** The marker is made
   before the OPEN and removed after the SEAL is published. Both steps are
   new crash points for the harness.
4. **Unmeasured basis.** "Unlink works and is logged on a full dataset" is
   read from the source; o55 or TestZFSFull should measure it.

### What I ran (round 2)

- `go test -race ./internal/journal/segment/ -run 'TestReview|TestAligned|Owed|Undo|Full|Ready'`
  on 2417d582: ok. My round-1 B1 test passes now.
- `go test ./internal/storage/storagecrash/ -run 'TestStartOnFullPool|TestFullPoolPowerLoss|TestKilledBeforeUndoRefuses|TestDefaultStartOnlyAddsJ0'`:
  ok.
- `go test ./internal/fsservice/ -run 'NoSpace|Full|Reserv|Remove'`: ok
  (96 s).
- Probes in a throwaway tree: the round-1 N1 probe now keeps both frames;
  the stuck-truncate probe became `TestReviewNoGuardAfterGivingUp`.

## Round 3 (4f75ba66..0c0ca26d)

**Verdict: PASS.** R2-B1 is fixed, and nothing new blocks.

Scope: only the gc5 part of this range:

- `segment` (`undo.go`, `undo_lock.go`, `writer.go`, `types.go`);
- `fsservice` (`service.go`, `status.go`);
- `nfsdev/volume.go` and `daemoncli/lifecycle.go`, with their
  `undo_lock_test.go`;
- `undo_look_test.go`;
- the gc5 parts of Durability part 3 and `Torn-tail-repair.md`.

The range also brings unrelated work from main (`normalnode`, earlier-data
and others), which I did not review.

### R2-B1: fixed

`Writer.Close` now returns `UndoRunning{Done}`, an error that is
`ErrUndoRunning` and carries a channel. That channel is closed only after
the hanging call has returned and the descriptor is closed.

`segment.CloseLock(lock, cause)` keeps the volume's flock until `Done`
closes, whenever `cause` contains an `UndoRunning`. This does not depend on
the store: it works also when `Store.Close` does no I/O, the gap of
round 2.

Every path that ends a writer passes that error on:

- `Service.Close`, through `errors.Join`;
- `New`'s error paths, through `closeWriter`;
- `workspaceReady`, through `reuse.go:163`;
- `NewWriter`'s failed OPEN.

Both owners of the lock use it:

- `nfsdev.Volume.Close` and a failed `open`;
- the daemon's `localService.close` and a failed `openLocalWith`.

I found no other `Writer.Close` whose error is dropped on a path that holds
the lock. The `w.Close()` calls left are in `nfsdev.Init` and `daemoncli`
init, on new streams.

Tests, which pass with `-race`:

- `TestStuckUndoKeepsTheLock` (nfsdev) and `TestStuckUndoKeepsTheLifecycleLock`
  (daemoncli): a stuck disk with a store that does not wait. Close returns,
  the volume stays locked, and it opens once the truncate returns.
- `TestFailedOpenKeepsTheLock` and `TestFailedStartKeepsTheLifecycleLock`:
  the same after a failed open, and the lock is freed at once for any other
  error.

### The questions of this round

- **Held for ever although nothing hangs?** No. `Done` closes as soon as
  `run` has returned. After `stop` it returns right after its one last try,
  so the lock outlives Close only for as long as a call into the file system
  really lasts. A slow call that returns at, say, 6 s frees the lock at 6 s.
  `kept` loses its entry at the same moment.
- **Released twice?** No. `CloseLock` closes the descriptor either at once
  or once in its goroutine, never both. Both owners set their field to nil
  afterwards, so a second `Close` finds no lock. A second `Writer.Close`
  returns the same `UndoRunning` or nil; `once` and `leave` guard the
  channels.
- **A normal stop?** It is not delayed. `CloseLock` never waits, and Close
  waits at most 5 s for the repetition, as in round 2. With nothing hanging,
  nothing changes.
- **The process's exit?** The goroutine that holds the lock keeps nothing
  alive: Go exits without it. What can hold the exit is the hanging call
  itself, as before this round. If the kernel lets the process die without
  the call, the truncate is not done and the lock goes with the process; if
  not, both end together. Either way it is safe.
- **A service manager's restart.** The new process is refused by the flock
  until the old one has gone. It then sees only the plain text ("volume in
  use: resource temporarily unavailable" / "exclusive volume lifecycle: …").
  The clear reason is in the old process's log ("the file system has not
  answered for 5s"). A supervisor that waits for its child (`cmd.Wait`)
  waits as long as the child cannot exit, as with any hang in the kernel.
  See R3-N1.
- **A second start in the same process?** Refused, with a clear text.
  `LockRefused` matches the new descriptor against the locks that are kept,
  by `os.SameFile`, and says "this process still holds the volume: a
  truncate of its journal has not returned from the file system (is the pool
  suspended?) …". nfsdev and the daemon lock the same file (`volume.json`).
  `requireKept` checks both parts of the text.

### The size check when the first look fails (round 2, question 2, gap 2): fixed

If the first look at the size failed, `try` now truncates only a file that
already has the target size. That cuts nothing; it only logs the size. A
longer file ends the repetition with `errUnseen`. That truncate is still
done after a look (`TestBlindUndoCutsNothing`). Gap 1, an append between
the look and the truncate, remains, under `NewWriter`'s precondition and now
under the kept lock as well.

### R2-N2: addressed

The refusal now names its reason (`dataset-full`, `size-mismatch`,
`truncate-failed`) in `Status.WritesRefused` and in the admin status. It is
logged once per new reason. Clients still get NoSpace for all three, a
choice the spec now states: reads go on, and only the first reason ends by
itself. Covered by `TestRefusalNamesItsReason`.

### Measurements and the 9c5 text

The table in Durability part 3 agrees with what you reported:

- 8 of 8 runs passed, with 131072 bytes, which is one record of the aligned
  frame, and the cut after 1.0 s;
- power off right after the undo: the volume starts (4 of 4);
- power off right after the failed write: refused (2 of 2), the gap that is
  documented;
- power off a few seconds later: the volume starts.

`Torn-tail-repair.md` has its stale statements corrected: the branches are
merged, gc5's sync can come after the report, and "Not verified" now quotes
the measurement and names what is still unmeasured. The marker's
conditions from round 2 are added. It still reads as a design only, and
nothing in it claims code.

### R3-N1: across processes the refusal is plain (non-blocking)

The clear text exists only inside the process that keeps the lock. A
restarted daemon sees "resource temporarily unavailable", and the reason is
in the old process's log.

**Suggestion:** one sentence in the runbook or in Durability: "volume in use
after a stop that logged 'the file system has not answered': wait for the
pool (`zpool status`), do not remove the lock file".

### What I ran (round 3)

- `go test -race ./internal/journal/segment/ -run 'Undo|Full|Owed|Look|Lock|Review|Ready'`
  at 0c0ca26d: ok, including `TestReviewNoGuardAfterGivingUp` and my round-1
  B1 test.
- `go test -race ./internal/nfsfront/nfsdev/ ./internal/daemoncli/ -run 'Undo|Lock'`:
  ok.
