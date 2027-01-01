# Review of ad5: the late copies of a stopped node, and two more places

> **Summary (not normative; the text below decides).** What: the independent review of "Bound the late copies of a stopped node,
> and look at two more places". When: before work on the catch-up of a stopped node, on `S2`, or on the look at free space.
> Sections: Findings, The questions, What ran, Not checked, What the author did, Second look.

Review of 2027-01-01 of commit d52b5d75a, on 4d45f7435. Report and tests only, no product code changed. The tests are in
`internal/normalnode/review_ad5_late_copies_test.go`. Both fail today and hold what should be, so they go in with the cure.

**Verdict: BLOCK, until findings 1 and 2 are cured.** I found no confirmed write that is lost. But the new limit also stops `S2`, behind
`C1`, where the volume is closed: that is the harm which it is there to prevent, and in cases that worked before. The look at the fence
directory and the owner of the launch file pass.

## Findings

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | **High** | **`S2` is refused by the limit for late copies.** At a stopped node that lives, the round of the catch-up stays (`still()` is false), so `takesCopiesOf` gives `S2` the function `CatchUp.ingest`, and its frames pass `Pinned` and `appended` like those of A. They are refused once 8 MiB came, and count too. `D1` and `D5` had let them through: they add what each node lacks, up to 256 MiB. So every node that lacks more than 8 MiB of A's journal is held behind `C1`, for example one that an earlier attempt stopped while A and C went on, or one whose copy was far behind. The controller waits for good and says "this node has no room for the frames that it lacks", which is not so. `TestReviewAd5S2BringsMoreThanTheLateFrames`: three tries refused; with a larger limit and nothing else changed it goes through. By reading, a way out is to start that daemon again: then the report opens copies of its own, which have no limit. The comment of `takeover_late_copies.go` says that the other node "brings it with S2"; that is the part that fails | **before the merge** | Bound only what comes by the catch-up: from the transport and from `copy_fill.go`. `takesCopiesOf` gets a way in that neither refuses nor counts, for example a mark in the context that `lateFull` and `appended` heed |
| 2 | **Medium** | **A is asked for the refused frames at every step.** `roomAgain` says no for a full partner pin, for just this reason, and not for a full late count. So the node says "room again", A begins anew, the frame is refused, and so on: 180 and 193 times in 300 steps in two runs, each with a report "not taken" (`TestReviewAd5ARefusedFrameIsNotAskedForAgain`). It ends at `C1`. If the attempt ended between `D3` and `C1` it goes on as long as both daemons run, and costs a healthy A its network and disk. The log of the daemon holds most of these lines back. "Reports it once" in part 13 is so for `late frames refused` alone | **before the merge** | `roomAgain` is false while the late count of this stream is full |
| 3 | Low | **The check and the count are two steps.** `lateFull` runs under the lock of the receiver, `appended` behind it. Two frames of two connections can both pass the check, so the limit can be passed by a frame for each connection. By reading. The margin of `D5` is as large as the limit, so there is no slack for it | with finding 1 | Reserve in `lateFull` and give back if the append fails, or take some frames off the limit |
| 4 | Low | **The count is for the authority, not for the attempt.** A second attempt has a new `D5`, which counts the disk anew and leaves 8 MiB again. The node gives only what is left of the first 8. That is the safe side for late frames | with the next change here | Say it in the comment, or begin anew at a `D5` that lets through |
| 5 | Low, text | **An attempt that ended with one node stopped leaves its copy behind.** A and C go on, and B now takes 8 MiB of A and then nothing. Before, it took all. So what A and C write then is on two disks and not three, and the only sign is one line in the log | with finding 1 | Say it in part 13, and name in the runbook that such an attempt has to be given again soon |
| 6 | Low | **A fence directory on the file system of another place adds nothing.** `spaces` skips a device that it has seen, and the first place wants the sum. But `needs` adds the 8 MiB for the fence only where it is alone. The comment of `spaceSteps` does not name the request and the answer (4 MiB each at most, `brokerfiles.maxFile`) | with the next change here | Add them to the first place if there is a fence directory, or say that the 8 MiB hold both |

## The questions

- **Can a confirmed write be lost?** I found no way. Behind `D3` a stopped node accepts no write, so a frame that it refuses was confirmed by
  a node that was not stopped yet, or by nobody. That node has it, and `S2` brings it, once finding 1 is cured. With both stopped A
  confirms nothing more. A frame that was confirmed by the memory of B before its stop, and is refused on B's disk later, is the
  case of a power cut at A: the attempt waits for it (`own-writes`) and does not drop it.
- **Can a refused frame hold a healthy node?** Yes: findings 1 and 2. The refusal does not cap the copy and does not hold the streams of B and C.
- **Other ways of that stream to the disk of a stopped node.** Through `ingest`, and so counted: the transport, the filling of a copy
  from another node, `S2` and the journals that an operator hands in; the last two should not be. Past it: `openCopies`, when no round
  is there. That is right, as it has only what `D1` and `D5` counted.
  Frames that B takes from C's copy count as late, though the sum of both nodes does not grow by them. That is harmless with finding 1 cured.
- **The sum of both nodes.** Each takes up to 8 MiB. Of one journal the longer copy counts, so it grows by 8 and not 16. Only if B and C take
  different journals of A, of two launches, can it be more; by reading, and rare.
- **Locks.** `lateFull` runs under the lock of the receiver and the shared one of the catch-up. `Store.Held` takes only the lock of what it
  shows, for no disk access. The `Report` of the daemon goes to its log of faults, which takes neither. I found no circle.
- **Before the stop is answered** (`ErrGatesUnanswered`) nothing counts. That is right: `D5` comes later and reads the disk.
- **A restart** loses the count. Such a node does not install the authority again, so it has no round and no receiver for it. **Another authority**
  has another hash and begins at zero.
- **What A and the other node see.** A has the frames as owed, as with a full disk. C only sees that B's copy stands. No message has a new field.
- **One place more.** `placeFence` is in no `FactsSpace` and only its name is in a block, as text. An older node or controller shows that text. A
  place that is not known has no name in an older build, but it never gets one to name.
- **`ReadGuest`.** The service writes the file as root, so nothing changes there. `fence-statement` reads it
  by the same rule, and is run as the user of the daemons (part 11), so the two agree. Run as root beside daemons of another user that own the file, it would
  refuse: that closes, and only the text ("the user that this daemon runs as") is then a little off.

## What ran

- `go test -count=1 -p 1 -run '^TestReviewAd5(S2BringsMoreThanTheLateFrames|ARefusedFrameIsNotAskedForAgain)$' ./internal/normalnode`: both FAIL, as above.
- `go vet` of that package, also for FreeBSD, and `golangci-lint` of the new file: clean.

## Not checked

- No run with real daemons or VMs, and no race run: a VM run had the machine. Both faults are shown with the real receiver and the
  simulated network of the package.
- Findings 3 to 6, and the way out of finding 1 by a restart, are by reading.
- The author's tests were not repeated.

## What the author did (2027-01-01)

Findings 1 to 6, each at its place:

1. The limit is not in the receiver any more. `ingestSent` (the transport) and `ingestOwn` (the filling from this node's memory) ask it; `CatchUp.ingest`, which `S2` and the journals from a person use, neither asks nor counts.
2. `roomAgain` is false for the stream while the count is full.
3. The room is taken before the write and given back if nothing was written (`TestTheRoomForLateCopies`). Behind the first refusal each later frame is refused too.
4. Said in the comment of `lateCopies`.
5. Said in part 13. Runbook 06 says already that there is no way back behind `D2`, and that the command has to be given again.
6. Said in the comment of `spaceSteps` and in part 21: beside another place the files of the fence are some KiB, and nothing is added for them.

## Second look

2027-01-01, commit 6c81dfcde. **PASS.** Findings 1 and 2 are cured, and the limit outside of the receiver opens nothing that can lose a write or
hold a takeover. The tests are in `internal/normalnode/review_ad5_late_second_test.go`; the second one is red until finding 7 is cured.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 7 | Low | **A frame that the receiver rejects keeps its room.** Nothing is given back behind any error. That is right for a write that failed, but behind `ErrRejected` and `ErrReleased` nothing was written. Each costs its size, and as a full count stays full, enough of them end the late copies before 8 MiB came. Only the safe side: fewer late frames, and `S2` does not ask the count. A rejected frame also ends its connection, so they come slowly. `TestReviewAd5ARejectedFrameTakesNoRoom`: five took 6,480 bytes | with the next change here; until then the test stays out | Give back behind these two errors too |
| 8 | Low | **A frame under way at the stop is not counted.** `isStopped` is asked before the write, where the commit before this asked behind it. A frame that waits for a slow disk while the stop is answered can land behind the look of `D5`: one for each connection, 1 MiB at most. By reading | with finding 7 | Say it in the comment, or ask again behind the write and count it then |
| 9 | Low, text | The `Blocked` of `ingestLate` has no `Through`, so the log says "not taken after 0" | with finding 7 | Put `has` in it |

- **`Blocked` in the transport:** the stream becomes `copyFull` and its frames are dropped, as with a full disk; the other streams go on. `roomAgain` is false, so
  nobody asks A. A new connection costs one refused frame.
- **In the filling of a copy** it cannot come: that runs at the sequencer, for the streams of others, and only the sequencer's own is late.
- **At or below `Through`:** the receiver still sees the frame, so a duplicate is one and a conflict is found, also with a full count and behind `S2` (`TestReviewAd5FullCountBesideS2`).
- **A hole:** its room is given back. With a full count it is `Blocked`, which ends no connection.
- **No room on the disk:** given back, and `roomAgain` decides as before, as the late count is not full.
- **Beside another connection:** the same frame twice holds its room twice for a moment, and a refusal in that moment stays. So the count can be full
  too early by what is under way, never too late. `gives` of an earlier authority changes nothing.
- **Another authority:** `roomAgain` asks with the hash of the new round, so a stream that was full goes on.

Ran: these two tests by name, three times each (the first passes, the second fails as said), and `go vet` of the package. No race run, no VMs, and
none of the author's runs again.

**The author, the same day:** 7 and 9 are cured as proposed (`TestReviewAd5ARejectedFrameTakesNoRoom` is green), 8 is said in the comment of `ingestLate`.
