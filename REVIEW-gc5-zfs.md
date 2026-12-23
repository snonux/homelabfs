BLOCKED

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
