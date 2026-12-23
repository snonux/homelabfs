# PASS with conditions for the merge: durability review of qb5 (a quiet own stream)

> **What:** independent review of `qb5-quiet-stream` (f156e393) against hc5 (30108572); report only. **When:** before merging qb5, and before a record book is passed as `CatchUpRetention.Records`. **Sections:** Verdict, Default path, Questions 6 to 9, Findings, Mutants, Race runs, Before a lease holder, Reproduce.

## Verdict

**PASS with conditions: merge after hc5, and leave `Records` nil until Q1 is
solved.** Wiring the record book is blocked.

- With the keys off, nothing changes that I could observe.
- The move of a departed origin's checkpoint is sound.
- Q1: once a trim relied on the record book, the loss of that one file can make a
  node forget a snapshot set, and it says nothing. The daemon passes no book
  today (`Records` is nil), so the merge exposes nobody.

"Shown" means that a test or probe ran. "By reading" means that it did not.

## Default path

The picture of `REVIEW-hc5.md`, 15 times each for main, hc5 and qb5. The start race
has two outcomes for who dials whom, and both occur on all three. Without the
lines of that race, and with the sizes of the audit files left out, all 45
pictures are identical byte for byte.

## Question 6: the checkpoint of a departed origin moves

**No moment without a durable copy.** The receiver first verifies the copy in
full. It then appends the checkpoint to the present stream, which syncs it. Only a
later pass finds it there and lets the earlier one go.
`TestDepartedCheckpointFailedMove` fails each step, with and without a crash. I
read it and agree.

**No two that disagree.** While both exist, the higher one counts, and a lower one
in the present stream releases nothing. Both name the exact last frame.

**The origin comes back.** Shown, with the earlier streams taken away entirely:

- whole copy: OK at 4 of 4, and it takes the next 30 frames;
- copy that lost its last frame after the move: LOST at 3 of 4 and listed by
  `Lost()`; it gets the frame again and is OK.

Cost: every start verifies all departed copies again, inside the first `Flush`
and under the lock of the own stream. It is linear: 0.16 s for 200 and 0.6 s for 512
copies of 20 frames each, in memory. Large copies on a real disk take far longer.

## Question 7: records pin until the book holds them

**"Holds" is durable at that moment.** `Durable` counts what was appended with a
sync, or read by an open that syncs. A failed save is tried again and does not
count if it fails again; a write in doubt does not count. Shown by the tests and
the mutants, including one that removes the sync at open.

**But it does not stay true.** See Q1.

## Question 8: a departed copy that is short, damaged or gone

The behaviour is right: the old checkpoint stays, because it is the only proof of
the loss. **It is not said by name** (Q2). Shown: with a short copy, appends
stopped after 64 of 400 frames and no trim ran.

**There is a way out, but it is not documented.** A restart begins a new journal, and
all 400 frames went through with 13 trims. The checkpoint then holds only its own
earlier stream, for good. The resync that the text names cannot happen while the
origin is not in S, because nobody delivers it.

## Question 9: the simulation

`TestStreamGoesOnWithQuietAndDepartedOrigins` shows what its comment claims: the
present stream is trimmed on and on, and checkpoints of quiet and departed origins
do not pin the earlier ones. It does not show more than that:

- The model never trims an earlier stream. It only checks that no pin is left.
- When the origin is back, the earlier streams are still there. The last check
  would pass without the move. My variant takes them away, and it holds.
- No snapshot record, policy frame, damaged copy or full `Flush` occurs in it.
- The origin that comes back writes nothing more.

## Findings

### Q1 (high; blocks the wiring): after a trim the book is the only copy, and its loss is silent

Until qb5 the own stream kept every record, and `Scan` put back what the book had
lost. Now a trim may remove them. `barrier.OpenLog` creates a missing file as an
empty one, and drops a damaged **last** entry as a torn tail. Both are harmless
only as long as the stream repairs them.

Shown by `TestZZBookLostAfterTheTrim`, one record, the next service on A:

| Book of A | Stream kept (before qb5) | Trimmed, same B that had the record | Trimmed, B never got it | Trimmed, new B |
|---|---|---|---|---|
| sound | 1 of 1 | 1 of 1 | 1 of 1 | 1 of 1 |
| gone | 1 of 1 | 1 of 1 | **0 of 1** | **0 of 1** |
| last entry damaged | 1 of 1 | 1 of 1 | **0 of 1** | **0 of 1** |
| older than the journal | 1 of 1 | 1 of 1 | **0 of 1** | **0 of 1** |

In each bold case a service opens without `ErrMissing`. A set that it does not know
has no pins, so what the snapshot needs may be trimmed next.

Steps:

1. A writes a record; `Durable` says 1, so the stream may be trimmed past it.
2. The file is lost, its last entry is damaged, or an older one is restored.
3. A restarts and joins a partner that does not have the record.
4. `Join` succeeds with no records.

What would close it, any one of these:

- `Durable` counts a record only when B has confirmed it too, **and** a new
  partner cannot serve without one of the two old books;
- the number of records that were let go stays in the own stream, for example in
  the release frame, and `Open` or `Scan` refuses a book that holds fewer;
- the stream keeps the records, as before.

I prefer the second. It turns the silent loss into `ErrMissing`, whatever
happened to the file. The first alone leaves the case of a double loss silent.

### Q2 (medium): the state of a departed copy is said nowhere

The text says that `Status` reports LOST or FAILED with Blocked. That is true, but
nothing asks it for these streams. Shown for a short, a damaged and a missing copy:

- `Lost()` is empty, at open and later, so "copy lost frames" is not reported;
- `Copies()` leaves them out, so `CheckpointsBlocked` in the admin reply is 0.

An operator sees only a full stream. Wanted: a named report, a count in the admin
reply and the metric, and the way out (restart) in the text.

### Q3 (medium): one failed read stops the move until a restart

If a read fails while a departed copy is verified, `loadDeparted` keeps the error
and `Flush` returns nil. Shown: after one injected failure at step 1, 2 or 3, three more
flushes on a sound disk did not try again. The copy stays FAILED and the stream
pinned, without a report. Wanted: return the error, and look again later unless the
copy is really damaged.

### Q4 (low): `Durable` can wait for the own stream

`SnapshotRecords` demands that it must not. But `Durable` takes the book's lock, and
`Book.place` holds that lock while it waits for the own stream. The pass holds the
delivery's lock meanwhile, so all delivery waits as well, for example during a long
`Flush` (H1 of the hc5 review). I found no cycle, so no deadlock (by reading).
`TryLock` with the answer 0 would keep the promise.

## Mutants

24 mutants, 19 killed. Five survived:

| Mutant | Judgement |
|---|---|
| frames of other streams count as records of this one | **A test is missing.** All tests have records in one stream only. The code is right. |
| a checkpoint of an earlier stream replaces the present one | Older than qb5. A test with both present is missing. |
| a gated copy may move | Harmless: `Flush` refuses a gated copy again. |
| a checkpoint of an origin in S also counts as behind | Harmless: it is written anyway, as the text says. |
| a negative count is not caught | Harmless: `Durable` returns none. The test's comment claims that it covers this, but its fake never returns one. |

## Race runs

`-race` on qb5 merged with main bc809382 (no conflict), one package after another:

- ok: `replication/receiver`, `snapshot/barrier`, `snapshot/book`.
- **Not run:** `normalnode` (stopped before it had a result) and `daemoncli`. The
  test rule of today leaves long suites to the common run. qb5 changes `normalnode`,
  so that run must cover it. My mutants ran a part of its tests, without `-race`.

## Before a lease holder exists

1. Q1, before `Records` is set to anything but nil.
2. Q2 and Q3.
3. The way out of question 8 in the text, and what frees the earlier stream of an
   origin that never comes back.
4. Q4, and tests for the first two mutants above.
5. Everything on the list in `REVIEW-hc5.md`.

## Reproduce

The probes are in `docs/reviews/qb5/` as text. Copy each without `.txt` to the
package named here, on f156e393.

| Finding | File | Command |
|---|---|---|
| Q1 | `zz_lost_test.go` | `go test -v -run TestZZBookLost ./internal/snapshot/book` |
| Q2, Q3 | `zz_departed_receiver_test.go` | `go test -v -run TestZZDeparted ./internal/replication/receiver` |
| Questions 6 and 8 | `zz_departed_model_test.go` | `go test -v -run TestZZDeparted ./internal/normalnode` |
| Cost | `zz_many_test.go` | `go test -v -run TestZZManyDeparted ./internal/replication/receiver` |
| Mutants | `mut_qb5.py` | `python3 mutants.py <checkout> mut_qb5.py` (runner in `docs/reviews/hc5/`) |
