# Review round 3 for bb5

> **What:** independent durability review of fix `a56ba296` and merge
> `8d4dcbe9` on `bb5-fix`. **When:** before merging bb5. **Sections:** Result;
> Checks run; Blocking; Non-blocking; Answers; Verdict; The model.
> Drop this file at merge.

No code was changed and no lab host was contacted. Commit messages were read
as claims.

## Result

B3 and B4 are fixed, and so are N1, N2 and N4 of round 2. I found no order of
single faults after which no pair opens a service. One clean-up is worth doing
before the merge (N1 below): the reason for a `BUSY` book is logged nowhere.

## Checks run

| Check | Result |
|---|---|
| Round 2's B3 probe | all 6 pairs open, twice round |
| Round 2's B4 probe | the next install knows the set and ends it `ABORTED`; the second request is refused (`set-reused`). The probe then stops, because it expected that request to pass |
| Round 2's daemon probes (split, uncertain write, hung book) | pass; with a hung book B is READY after 26 ms, not only when the disk goes on |
| My own model, see below | 12,000 runs, 13 min, no failure: 3,193 sets `RELEASED`, 28,188 `ABORTED`, 691,795 services opened, 10,061 uncertain writes, 4,028 sets requested twice |
| Three mutants under that model | all found |
| B shuts down while its book hangs, 3 runs, `-race` | the carrier closes at once; `Book.Close` waits for the write; the next start has the record |
| 500 asks while the book hangs | all `BUSY`; 7 goroutines before and after |
| `-race` tests of `snapshot/...`, `journal/record`, `recovery/...`, `normalnode`, `daemoncli` | the project's tests pass |
| Merge with `origin/main` (`4db45f14`) | no conflict; vet clean for linux and freebsd; tests of `snapshot/...`, `journal/...`, `recovery/loss`, `recovery/promise`, `simtest`, `normalnode`, `daemoncli`, `fsservice` pass |
| `golangci-lint` of `barrier`, `book`, `promise`, `record`, `normalnode`, `daemoncli`; doc index check | no issue in the branch's files; OK |

**Not run:** `crap-check.sh`, the other doc checks, `controlledruntime`, the
rest of the test suite on the merge, a real disk error under a daemon, and the
merges with q15 and ab5.

**The branch moved during the review.** `b2b23941` has the driver look for a
waiting abort after it holds the machine, not before, and halves the seeds of
`TestLifetimes`. I read it and found no problem: with an abort waiting, the
driver gives the machine back at once and tries again after 50 ms. Merged with
`main` at `2d7ceba0` there is no conflict, vet is clean, `TestService*` pass 10
times with `-race`, and so do `snapshot/...`, `normalnode` and `daemoncli` once.
My model did not run on it; it uses the machine without this driver.

## BLOCKING

None.

## NON-BLOCKING

- **N1. The reason for `BUSY` on B is not visible.**
  `internal/normalnode/snapshot_partner.go:85` puts the error into the
  carrier's `lastErr`, and only tests read `LastError`. If B's stream stays
  unreadable, A logs `snapshot book: B returned no item 0` once, and B logs
  nothing. Admission stays closed, and the operator does not learn which disk
  to look at. If A's own stream is unreadable, A does log the cause. Report the
  error on B as well.
- **N2. One lookup reads the whole stream.** `settleLocked`
  (`internal/snapshot/book/book.go:290`) verifies every frame of the stream
  and then reads each one again, all under the book's lock. The format allows
  1,024 instances of 64 MiB. Admission stays closed for that time. On B the
  first ask runs into its 5 s limit; the lookup goes on, and a later try finds
  it done. The frame has its own file, so reading that one could be enough. By
  reading.
- **N3. "Does not exist" is taken for "not written" too widely.**
  `book.go:294` accepts `fs.ErrNotExist` from anywhere in the scan. If a trim
  removes a file during the scan, a frame that is there can be dropped. The
  next start finds it. For kinds 24 and 25 that is harmless, see answer 2. For
  a kind 26 `REPLACE` it would not be: a second one is refused at replay for
  good (`replay.go:278`). Nothing writes kind 26 yet, but ab5 will. Accept only
  a missing stream directory. By reading.
- **N4. The spec names cases that I could not reach.**
  `04-how-a-set-ends.md` says that several chains of a set can each have a
  `CUT`. A needs B's copy of `REQUESTED` before it gates, so a later pair knows
  that request. The model saw no set with two `CUT` records. Keep the rule as a
  guard, but call it one.
- **N5. A failed write needs a new epoch.** Installing the same authority again
  does not help; the spec says so. Admission stays closed until somebody makes
  a new authority. The operator should find that next to the error message.
- **N6. Add the completeness check to `TestLifetimes`.** See answer 5.

## Answers to the questions

1. **Ranking and refusals.** I found no single fault that leads to either.
   - *Ended differently:* a terminal record exists only after both nodes hold
     its decision. Every later pair has one of them, reads that decision and
     repeats the same end, `Previous` included. So a second chain cannot end
     another way.
   - *Decision after an unknown record:* a node takes a decision only when it
     holds the records that it names, and it sends its items in order. So a
     node with the decision has them too.
   - Damage to the book's last entry remains the known two-fault case of
     round 2.
2. **The frame in doubt.**
   - The answer is final: the allocator and the source both stop after a failed
     write, and a new epoch has a new stream. A torn or empty last file counts
     as absent, so a full disk does not block the book.
   - A stream that stays unreadable means `BUSY` for good for every pair with
     that node. The two other nodes can still serve, unless they miss records.
     On A the cause is logged, on B it is not (N1). A restart then refuses to
     start, with the cause.
   - A frame found later than it was judged absent: a late `REQUESTED` is a
     second chain, which the ranking handles. A late `CUT`, hold-ack or terminal
     record fits the end that was decided. Only kind 26 is at risk (N3).
3. **`VerifyNormalLoss`.** I found no legitimate recovery that it refuses. The
   promise at `L4` already needs an epoch above that of every predecessor
   (`recovery/promise/order.go:156`), and the exit from emergency mode asks for
   the same. The new check runs later, at `L6`. It could only refuse a plan
   whose promise and successor name different epochs. The daemon has no code
   that builds such a plan yet.
4. **Answering beside the worker.**
   - *Order:* A waits for each answer. A late decision or read is checked again
     under the book's lock, so an old sequencer gets nothing. A late record
     only adds what is true.
   - *Second ask:* `BUSY`, and A tries again. After a slow write the repeat
     finds the item stored.
   - *Shutdown:* the carrier closes at once. `Book.Close` waits for the disk
     without a limit, so the daemon does not stop while the disk hangs. The
     write is not cut short. An ask that runs after `Close` gets `BUSY`.
   - *Memory:* one store call at a time, and no growth in 500 asks.
5. **The random model.** Mine finds a missing B4 fix within a second, but only
   through one extra check: after each successful open, A knows every barrier
   record in the streams of A and B. Without that check it passes 800 runs on
   the broken code, as theirs does. So with the new ranking, a forgotten frame
   of kind 24 or 25 no longer ends in two outcomes or a blocked service. The
   lookup still matters: without it the spec's promise is broken, and kind 26
   would block.

## Verdict

PASS, for `a56ba296` and for `b2b23941` on top of it.

## The model

It uses the real books, streams and barrier machines of `ends_test.go`. Beyond
`TestLifetimes` it has:

- one stream per epoch in one journal, as in the daemon;
- failed writes that leave a whole, an unsynced, a torn, an empty or no frame;
- streams that cannot be read for a while;
- installs of the same authority after a failed write.

Each run has 60 random steps. Then the faults stop. The two nodes that are left
must serve or report missing records. After that all 6 pairs must serve, twice
round, and again after a restart of each node. It also checks that B alone
keeps every pin that A's service holds.

| Mutant | Found by |
|---|---|
| A frame in doubt is never kept | completeness, within 1 s |
| An unreadable stream counts as "not written" | completeness, within 10 s |
| A chain with a `CUT` ranks first (round 2's B3) | liveness, within 19 s |
