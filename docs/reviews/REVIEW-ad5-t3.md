# Review of ad5, T3: the plan of a takeover

Independent safety review of f6c2bd38 against 42c877fd, 2026-12-27. Report only: no product code or text changed. Read it before `takeover-plan` is merged or changed. Tests: `review_ad5_t3_test.go` in `internal/normalnode`, `internal/admin` and `internal/journal/segment`, `review_ad5_t3_linux_test.go` in `internal/daemoncli`. A test with `Shows` in its name passes **while the finding is there**; the cure turns it round.

**Verdict: PASS with conditions.** Findings 1, 2, 3 and 8 are due before the merge. The plan writes nothing, opens nothing and no program decides by it, so none of them can lose a write. But three of them let it say `NO_BLOCK_FOUND` where it does not know or where it saw a contradiction, and that is the one thing that it is for.

Today every plan away from A has the block `REFUSED(all_origin_nameless_end)`, unless a checkpoint of A was copied there by hand. So nobody meets the wrong verdict before T7 puts the setting into the authority. **The wrong lines beside it are met now.**

**After the cures (2026-12-27):** 1, 2, 3, 6, 7, 8, 10 and the lint are cured, and their tests turned round, so without `Shows` in the name. 4, 5, 9 and the memory are open, with their dates in [part 15](../spec/Takeover/15-the-status-of-a-takeover.md#the-plan-of-a-takeover).

## Findings

| | Finding | Severity | Due |
|---|---|---|---|
| 1 | An error of the disk that comes after the 12 s is thrown away | medium | before the merge |
| 2 | At a disk that hangs the plan never ends, and holds up the end of the daemon | medium | before the merge |
| 3 | The grant of another node and launch passes | medium | before the merge |
| 4 | The plan holds the lock of the catch-up round while it reads the disk | medium | before the key is set on a volume in use |
| 5 | Journals of another install count for the authority of the plan | low | before T9 |
| 6 | The policy can be older than the rest | low | before T9 |
| 7 | Control characters from U+0080 to U+009F reach the terminal | low | with the next change here |
| 8 | A frame that was not read is no block, and a long journal is never read | medium | before the merge |
| 9 | A checkpoint counts as cover for any trimmed stream | medium, not reachable today | before T7 |
| 10 | The proof of "writes nothing" misses a file that the first plan makes | low | with the next change here |

**1.** `planDisk.read` takes each error for `errPlanTime` once the context is over. A failing disk retries for seconds, so its `EIO`, or a frame that does not verify, comes just then. It is in no line of the answer; `onlyLate` is true, there is no `WAITING(discovery)`, and the advice is to ask when the disk is less busy. The same error in time is a block. *Cure:* only an error that **is** the end of the context counts as late; any other is kept. Test: `ShowsALateDiskErrorIsTakenForBusy`.

**2.** `vfs.OS` asks the context before a call to the disk, not during it. So `planFacts` waits in `wg.Wait` for as long as the disk hangs. Then: no answer; each later plan is refused with *ask again*, for good; and `replicationServe.run` waits in `s.admin.close()` without a limit, so SIGTERM does not end the daemon. The comment at `takeoverPlanHook` promises the opposite. No other read of this socket goes through journals and checkpoints, and an outage is when a person asks. *Cure:* the disk part runs by itself and hands over a value; the plan leaves it behind at its time and says so as a block; no second one starts while one is left behind; the end does not wait for it. A smaller matter with it: an asker who gives up leaves the plan running, and the next one is refused for up to 12 s. Tests: `ShowsAPlanHangsWithTheDisk`, `ShowsAPlanThatHangsHoldsTheEnd`.

**3.** `recordBlocks` compares only the history of the grant. `Owner` and `Incarnation` are not looked at, though part 15 says *for exactly this authority* and F3 asks for it. Somebody who wrote a grant for C beside an activation for A gets no block. The good case of the author's own tests has a grant without any owner. *Cure:* compare both with the sequencer. Test: `ShowsAGrantOfAnotherOwnerPasses`.

**4.** `CopyExtent` holds `CatchUp.mu` for reading while it reads `CURRENT`, manifest, the whole baseline and a frame, once for each copy. The plan is its first caller in a daemon. An install that needs the lock meanwhile waits, and as Go lets no new reader pass a waiting writer, every frame of a peer (`ingest`) waits behind it: acknowledgements stop for as long as the read takes. Without an install at the same time nothing waits. *Cure:* read the cuts once and without the lock, then compare under it. Test: `ShowsAPlanHoldsUpAnInstallAndTheFrames`.

**5.** `planStreams` does not compare the round's generation with that of the authority that `planFacts` or `Discoverer` read before. Its copies are judged against what is installed **now**. After an install in between, the journals of the new round are read for the slots of the old hash, and nothing is in doubt. etcd shows another activation then, so a plan is blocked; `D1` reads no etcd and gives its evidence. *Cure:* carry the generation along; another one is unknown. **Cured in T9,** before and after the read. Test: `JournalsOfAnotherInstallAreUnknown`.

**6.** Grant and activation are of one revision. If an attempt is reserved, or is activated, between any two reads, the plan has `ATTEMPT_LIVE`, `OTHER_GRANT` or `OTHER_ACTIVATION`. But an emergency or a new policy written right after the first read is not seen, so the plan can join facts that were never true together. *Cure:* read the policy again at the end, or all four keys in one read, and refuse if it changed. Test: `EtcdChangesBetweenTheReads`.

**7.** Reasons are cut to 400 bytes and the JSON quotes what is below 0x20, but U+009B (one character that begins a terminal command) goes out as it is. It needs a hostile etcd or peer. *Cure:* replace what is not printable in `planText`. Test: `TextOfOthers`.

**8.** For the same facts `D1` says `WAITING(discovery)` and the plan `NO_BLOCK_FOUND`, exit code 0. Part 15 says so openly, but a script reads the exit code. It is also no rare case: here 12 s were enough for about 150,000 frames on a RAM disk, and on a disk with writes beside it for less than half, and a stream may have 4 million. Such a node says it in each plan, and its advice never helps. *Cure:* a block of its own, or at least no exit code 0; and the advice names the number of frames. Test: `ShowsThePlanPassesWhatD1Refuses`.

**9.** `readAll` takes a stream whose first frames were released for known as soon as **any** checkpoint can be used; whether its cut reaches the first frame left is not asked. The last case of `TestPlanReadsStreams` has just this: first frame 7, a checkpoint of slot 3, and all is known. Frames in the gap can have a transaction. *Cure:* keep the cuts of the manifest; a stream is covered only if its cut goes to `first-1` or further. By reasoning; a real gap needs a checkpoint older than the trim.

**10.** `readsOnly` takes its first picture after a dozen plans have run. I had the hook write a file: with bytes that change the test fails, with the same bytes each time it passes. *Cure:* the picture before the first plan.

**Lint**, which the quick set runs too, names two lines of the change: `takeover_plan_blocks.go:224` (ST1005) and `takeover_plan_disk.go:140` (QF1001). Due with the merge.

## The questions

| Question | Answer |
|---|---|
| Does it say "no block" where it does not know? | Yes: 1, 3, 8; later 5, 6, 9. What only A, the broker or the other node knows is always in `not_known` |
| Does it delay writes? | Not by a lock of a journal: it is taken for a moment, and frames are read without it. By the load: an append on a real disk had a median of 0.9 ms beside a reader, and 0.6 ms alone; the worst was 3.6 ms and 3.4 ms. With an install at the same time: 4 |
| A `D3`, an install, the end? | Three real daemons made 27 plans without a pause: 16 writes in 0.6 s, the steps of a controller in 10 ms, three ends in 12 ms; also with `-race`. An install: 4. The end at a disk that hangs: 2 |
| Many callers? | One plan at a time. 40 askers beside one were refused at once and `status` answered. A loop of plans keeps the disk busy without a break; only the daemon's own user can do that |
| Is it read only? | Yes. A disk that notes each call which is no plain read saw none, over real journals and copies. For etcd it has three reads; the client of a daemon refuses each write by its capability, before the certificate does. See 10 |
| Are the reads of etcd consistent? | Grant, activation and reservation: no mix without a block. The policy: 6 |
| Who can ask? | The user of the daemon, and with a policy only who has `Read`. That is asked before anything is read |
| Is text of others bounded? | Yes, by length and in all; the largest answer that I could make fits into 128 KiB, and a larger one is an error, never a part. Quoted: but for 7 |
| Without the key? | As before. Five requests, with and without the loss operations, get the same bytes as from 42c877fd and the same audit events; `status` has no new field. Only the usage text of the program has a new command |

## What ran, and what was not checked

The tests above, each also with `-race`; `go vet` for Linux and FreeBSD on the four packages. The author's tests were not repeated, but for `TestTakeoverPlanRefusals` with the planted writes. No quick set and no suite.

Not checked: a real disk that hangs, below a real daemon (by the code, and in two halves); FreeBSD at run time; ZFS; memory with a large checkpoint. The last matters on a node with 2 GiB: a plan holds a whole baseline, up to 1 GiB by the format, beside that of the producer, and a daemon that is killed for its memory at B ends the takeover that was planned. Measure it before T9.

## Second part: the cures (6dc46cb4 to cf215fe8)

**Verdict: PASS. Nothing is due before the merge.** Findings 1, 2, 3, 6, 7, 8 and 10 are cured. 4, 5 and 9 stay as dated above. One new finding:

**11 (low, before T9).** `planLooks.begin` hands over the value first and counts the look as over after it. Who asks at once again can hear `DISK_HANGS` at a healthy disk: 1.3 % of 200,000 looks back to back. A plan by hand hardly meets it; `Verify` right behind `Perform` of `D1` does. It blocks too much, never too little. *Cure:* close `done` first, then send (`out` has room for one). **Cured.** Test: `AHealthyDiskNeverHangs`.

| Question on 4312b74d | Answer |
|---|---|
| A daemon without the key | Ends as before: `EndSteps` returns at once, and the server has one more channel that nobody waits on |
| With it and a healthy disk: something unclosed? | No, a look ends with the frame that it reads. Only one single read or decoding that takes longer than an ask (20 s), as of a very large checkpoint, ends the process as a crash; that is safe, and one more reason to measure before T9 |
| A store used after its close? | No. `EndSteps` lets no look begin and waits for the one that runs, before anything closes; if it cannot, nothing is closed. What the server leaves behind then has only RAM, the etcd client, which counts its readers and is closed by the last, and the emergency look, which has handles of its own |
| An answer after the close? | No. `Close` still waits for each connection; the asker of a plan hears *the daemon ends* before it returns. One who does not read holds it up for 5 s |
| Counted twice? | No. The next plan cannot begin before the one left behind returns, and `leave` names its own by number |
| Another hook left behind? | No. Only `planInTime` hears `closing`. A status that runs is waited for, with and without the plan's hook (`TheEndStillWaitsForOtherHooks`); snapshot, emergency and fault hooks take the same way by the code |

Ran: all `TestReviewT3` of `internal/normalnode`, `internal/admin` and `internal/daemoncli`, also with `-race`; the three real daemons that end amid plans six times with `-race`, each time in under 50 ms. Not run: a real daemon at a disk that hangs, and the author's tests.
