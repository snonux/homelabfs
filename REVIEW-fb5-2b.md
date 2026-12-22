# Review fb5-2b: checkpoint producer, slices 1 to 3, round 2

> **Summary.** Independent durability review of head 851d18c7 of
> `origin/claude/fb5-checkpoint-producer`; new since round 1 (REVIEW-fb5-2.md):
> a3666450, 894f70cc, 952ce066, c45147c1, 851d18c7. One blocking finding: a new
> test fails under `-race`. No durability failure found. The N2 decision is
> unsafe at the place the spec names. Report only: no code changed.
## BLOCKING

**B1. The branch fails its race run: `TestCheckpointAdmissionBound`
(`internal/normalnode/checkpoint_test.go:895`).**
`go test -race -count=5 -run TestCheckpointAdmissionBound ./internal/normalnode`
reports a data race and fails; so did the full race run of the package, where it
was the only failure. `ended` is a plain int: the timer's goroutine writes it
(line 898) after the test read it (line 901), and the `time.Sleep` between them
orders nothing for the detector. The product code is not at fault. It blocks
because `docs/Test-automation.md` requires one passing `-race` run of the final
commit. Fix: an `atomic.Int64`.

## NON-BLOCKING

Ordered by weight. 1 to 3 should be settled before anything is wired.

1. **N2, "wait at admission": unsafe where the spec puts it.** See its section.
2. **A hung read of A's own journal still stops all writes, with the gate open.**
   `OriginSource` holds its mutex over the file read (`Cursor.Next`,
   `lockedFrame`), and `Append` needs that mutex. A request admitted meanwhile
   takes the stream lock and blocks in `Append`; everything behind it waits,
   without a bound and without `BUSY`. Seen in a stack: the archive read in
   `prepare` against `Request` -> `issue` -> `Append`. The mutex is older than
   this branch, a disk that hangs a read may well hang the append too, and a slow
   disk costs one frame's read at a time. But N1's effect, "writes stop as long as
   the disk hangs", is bounded only for the gate. The spec should say so, or the
   read should not hold the mutex.
3. **The copy of the view does not ask whether the gate is still held**
   (`checkpoint.go:458`). The spec and the comment of `capture` say that a capture
   which finds the gate open refuses. Only `cut` does. If the timer fires between
   `cut` and `CheckpointState`, the capture goes on and publishes. A later request
   that is outstanding or published is caught (`BUSY`, `STALE`). One between Plan
   and Stage is not: its identity and allocation are then in the baseline of K.
   Shown with a pause between the two calls and the planner's reservation made
   by hand; in a separate loop of copies beside real requests, most copies met
   that moment. I found no wrong recovery from it: recovery must keep such a
   reservation anyway, and `Stage` accepts it for the same claim (from reading).
   Fix: check `held(holdCheckpoint)` after `CheckpointState`, before `captured()`.
4. **Guards without a test** (the mutant survives the branch's tests):
   - `openAfter(p.o.Drain, ...)` in `capture` with an hour in place of `Drain`.
     So the bound that N1 added is tested as a helper, not where it is used. A
     test needs a stream lock that is taken after the drain.
   - `Next()-1` in `cut`: the end of A's own stream one frame short.
   - `Quiescent()` in `cut`.
   - `context.WithTimeout(ctx, p.o.Drain)` with 30 s: the drain test asks for
     the error, not for the time.
   - `CheckpointObservation.ChangesWaiting` is never set.
   - `create` without the directory sync, and a zero digest with a nonzero length.
5. **Two stores on one directory still overwrite each other's pointer** (round 1,
   N10, second half). A stale store published over a newer checkpoint; the proof
   through 12 was then refused. The spec says "one process has it open once", but
   nothing enforces it and "Not done" does not list it. A directory of mode 0777
   is also still accepted.
6. a3666450 changes the reported cause and has no `Red first:` note.
7. Spec, "reads and writes no checkpoint or journal file with the gate closed":
   the drain itself lets A append the frames of the accepted work. True only for
   what the capture adds.

## Round 1 findings

| Finding | State | Test that fails when the fix is reverted |
| --- | --- | --- |
| N1 gate closed during A's own read | closed for the gate; see 2 and 4 | `TestCheckpointPublishesClosure` (own read moved back before the opening); the timer in `capture`: none |
| N2 `BUSY` | open by decision; see below | not built |
| N3 Close ignores a barrier's capture | closed | `TestCheckpointCloseEndsABarrierCapture`; without the wait the package hangs to its timeout |
| N4 barrier captures with admission closed | documented | text only |
| N5 4096 slots, N6 rebuilt copy, N7 damaged archive, N12 growth | open, listed in "Not done" | none, as stated |
| N8 anchor in `VerifyArchive` | closed | `TestVerifyArchiveHoldsReferencesToTheirBytes`, `TestOverlappingArchivesAreNotContiguous` |
| N9 restore generation | closed | `TestCheckpointStateRestoresFromBaselineArtifact` |
| N10 lost `CURRENT` | closed; lock and mode are not (5) | `TestLostPointerIsNotANewStore` |
| N11 eleven untested guards | closed: all eleven mutants are killed now | several |
| N13 observation waits for the disk | closed | `TestCheckpointObservationWhileTheDiskHangs` |
| N14 no `Red first:` | closed for three commits; see 6 | |

## The admission hold

- **A frame it did not verify, or one it misses:** none found. The end of A's
  stream is noted under the stream lock at a drained Machine, the lease excludes a
  trim, and frames below the end never change. In 89 captures with a request
  submitted while one step hung, each published source named exactly the frame
  that the live journal holds at that position.
- **Authority lost in between:** a promise, an uninstall and an install, each at
  every one of 28 journal reads: nothing was published. The store steps are
  covered by the author's tests. The window that remains is the pointer's own
  rename, as documented.
- **Does admission reopen?** The gate, yes, in every case tried: each of 47 journal
  reads, 40 store steps, the inventory and the promise callback, and the stream
  lock held during the drain and during the cut. A late timer did not end a
  barrier's hold. In 336 random passes with faults, installs, crashes and barrier
  holds the producer's hold never stayed. Whether requests then get through is
  another matter: see 2.
- **The survey** is not built. The inventory callback runs before the hold.

## N2: is the recorded decision safe?

**The rule is sound; the place is not.** The spec says that it "changes one place,
the refusal in `Replication.Request`", outside the stream lock. That is not enough.
`SessionCarrier.run` is one worker for all sessions of A and calls `Request`
inline. A request that waits there holds back the DATA and DURABLE messages behind
it, which the drain is waiting for.

Shown over the real carrier in the in-memory world: one granted request whose
grant is on its way, then a drain under the producer's hold, then a second
request, then the evidence of the first:

| | drain (bound 500 ms) | second request |
| --- | --- | --- |
| code as it is | done after 36 ms | `BUSY` |
| wait in `Request` (prototype) | **fails at the bound, 501 ms** | waited until the hold ended, then admitted |

So a pass that meets this case stops A's traffic for all of `Drain` and publishes
nothing, and under steady load that can repeat with each pass. No data is lost,
but the producer starves, and reads and session control wait too. Before it is
built:

- Park the request outside the carrier's worker, in a bounded queue; `BUSY` when
  the queue is full. Keep the order of one origin's requests.
- One deadline per request from its arrival. A later pass must not extend it.
- After the wait run admission again from the start, inside `Sequence`: session,
  authority, holds, `InUse`. A barrier or install that came meanwhile means `BUSY`.
- An ended session, `Close` and an install release the parked requests.

`BUSY` at once for a barrier or an install is safe.

## The store

120 random histories with faults, crashes and torn or lost names (1680
publications tried, 975 acknowledged, 233 uncertain, 780 crashes): the disk always
showed the acknowledged chain or its one successor, read by a separate oracle.
In 37293 archive proofs over random ranges the last frame was in the archives,
byte for byte. A lost `CURRENT` is refused.

24 random histories with commands running during the capture: the state restored
from the disk equals A's at K, and 101 later slots replay to A's state. One first
pass did not drain in time; the next one published.

## Default path

Unchanged. `Checkpoints` is set in no file of `cmd` or `internal/daemoncli`;
nil builds nothing (`TestCheckpointsAreOffByDefault`). daemoncli's differences
since round 1 are the placement key from the merged main. For a snapshot barrier,
which is off by default too, A's stream is now read a little later, still under
the barrier's own hold. The rest of the merge from main was not reviewed here.

## Checks

- `go test -race` of checkpoint, logicalview, journal, normalnode, retention,
  snapshot, promise, authz, daemoncli: **normalnode FAILS (B1)**, the rest pass.
- `go test -race` of recovery, emergency, sequencer, delivery, snapshot, cmd: pass.
- Own probes in normalnode under `-race`: pass.
- linux and freebsd `go build ./...`; `go vet` of the changed packages for both:
  clean. gofmt clean; golangci-lint on checkpoint, normalnode, logicalview,
  journal: 0 issues.
- Docs checks pass, except that this report is in no index (as in earlier reviews).
- crap-check.sh is not available here.
- simtest without `-race`: pass (165 s). It did not run under `-race`.
- 50 mutants of the fixes, the new guards and the eleven survivors of round 1:
  the survivors are those of item 4. One was a no-op and two did not compile;
  these three say nothing.

## Verdict

BLOCKED (B1)
