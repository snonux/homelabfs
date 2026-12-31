# Review of ad5: a daemon started again in its guest, lost floors, two disks

2026-12-31, independent, of `ac9176ac4` against `4d430c6ef`. Attack tests: `review_ad5_restart*_test.go` in `cluster`, `normalnode`, `fencebroker/filestore`, `daemoncli`.

**Verdict: PASS with conditions.** The route is sound: nothing was found by which a launch that acts is called over with one control root and its lock in order, and no doubt
about lost memory goes away with it. R1, R2 and R3 are due before the merge.

## Findings

| # | Severity | What | Due |
| --- | --- | --- | --- |
| R1 | medium | A test that is there turns red: `TestTheNodeThatCameBackStartsAgain` | before the merge |
| R2 | medium | The order for a new key loses acknowledged writes, as written | before the merge |
| R3 | low | `NeedsCold` sends the operator to stop a healthy guest; three texts are out of date | before the merge |
| R4 | low | The lifetime lock is on the file `node.json`, not on the directory | before a real use |
| R5 | low | The log of the closes says that the dead launch answered | before a real use |
| R6 | low | Two device names can be one device | before a real host |

**R1.** `takeoverback_again_linux_test.go:60` waits for `CANNOT_FENCE` after A's daemon (back under the successor) was started again in its guest. The new route takes that command, so
the test times out after 5 minutes (red here in 312 s; green on the base in 29 s, same machine). The behaviour is right: `TestReviewRestartOfTheNextPairBehindATakeover` ends it with `FINISHED`.
*Cure:* turn that part round, as was done with the two others, and correct the comment above it. Keep the rest: the new guest without `--stops-recorded`, and the start in the middle of the attempt.

**R2.** Part 21, "A lost floor, and a new key of the broker": step 1 takes the snapshot set, step 2 ends the daemons, and the text says "with the volume out of use from step 2 on". Step 5
rolls back to that set. So every write that a client was told of between the capture and step 2 is lost. `rollback-approve` shows the number, but the order gives no hint that it can be other than 0.
*Cure:* a step before the set: stop every client and unmount, then take the set; and in step 5: `slots_lost_at_most` has to be what the set's own check explains, else stop.
Two more things in the same order: (a) `docs/lab/Fence-store.md` says twice that a new store is "an own slice", and for a damaged store that only guests with **new VM UUIDs** are the safe direction. The order takes the
old guests and does not say why that is fine here (all three are seen to be down, new control directories, a new key). Say it, or take new UUIDs; and point both places at the order.
(b) Between 4 and 5 the guests run with the old control directories and the new allowlist: say that no daemon is started on those.

**R3.** `takeover.NeedsCold` is what a refused operator reads after B was started again. It names two cases for `--cold` (stops by the broker, a restart of the host), and "Else have the broker stop the guest first". For a B that
was started again in its guest this is now wrong: `--cold` alone is right, and the advice costs a stop of a healthy guest of the pair and a grant. *Cure:* one sentence. Also out of date: Rollback-in-the-daemon.md, "A disk that is lost"
("A cold start wants a recorded stop for each"; the rule itself still holds, as `C4` closes each launch); and part 21 says "the join records of all nodes have", but the records of the two nodes of the pair are read, and one record is enough.

**R4.** `cluster.Start` locks `node.json`. If somebody replaces that file, as `nodeError` advises for a lost one, a second start gets a lock of its own beside the first. While the first daemon lives, the locks of
the stores (`participant-v1`) still refuse it: `TestReviewRestartAReplacedIdentityBesideADaemonThatRuns`. But after an end that was *not certain* (`Node.Close` with an error, process still there) those are released, and the
next daemon calls the first one over: `TestReviewRestartAReplacedIdentityBesideAnUncertainEnd`. It takes a hanging process and a person who replaces the file, so it is low. Fact 1 in part 21 has no such exception.
*Cure:* `Start` and `HoldNode` lock the directory too (`vfs.LockDir`), or fact 1 names it beside the copied root.

**R5.** `withEnded` makes a `Reply` in the name of the launch that is over. The record is `COOPERATIVE`, which `closer.go` and `Reply` define as the answer of the domain's "exact launch".
No code draws anything from it: outside of the codec and `ended.go` nobody reads `Method`. But a person who reads the log later sees an answer that never was, and `S3` lists no evidence for that launch.
*Cure:* a line in the daemon's log and in the status when a launch is closed so (which launch, by whose word), and the comments at `Cooperative` and `Reply`. A method of its own is cleaner, and would need a build order.

**R6.** The check of `store-check` compares names. Two paths to one disk (`da0`, `da4` without gmultipath), two volumes of one RAID card, two namespaces of one NVMe device and a LUN that the host exports from its own first
pool pass it: `TestReviewRestartKnownGapTwoNamesOfOneDevice`. Fence-store.md says "`store-check` enforces it". *Cure:* name these four there and in the lab sheet, where the operator names the device anyway; or compare the ident of `diskinfo -s`.

## Cured (author, 2026-12-31)

- **R1**: that part is out of the test, and `TestReviewRestartOfTheNextPairBehindATakeover` has it. **R2**: clients stop before the set; the order says why the same guests will do, and that no daemon starts on an old directory; the lab sheet points to it.
- **R3**: all four texts. **R4**: the lock is on the directory too, for a start, `HoldNode` and `HoldStopped`; both tests were turned round. **R5**: part 21 and the comment at `Cooperative` say whose word it is; no method of its own, as no code reads it. **R6**: named in both texts.

## What was attacked

**Can a launch that acts be called over?**

- *The lock.* It goes only with the process or behind a certain drain; an uncertain one keeps the `Lifetime` in a global list, so the garbage collector does not close it either. A thread that hangs in the disk keeps the file open. R4 is what is left.
- *A start that died half way* is in the history before it does anything, so naming it costs nothing. The history is never trimmed. Beyond 4096 starts `Launches` is an error: `WAITING(discovery)`, on the safe side,
  and a start of the guest through the guard is a way out, as nobody is asked then.
- *Another control root for the same node:* the start is not in its history, so it is not said: `TestReviewRestartOnAnotherControlRoot`. *A moved root* keeps its lock. *A copy* is named in the text.
- *A stale guest file:* on the same root the launch is over all the same. A clone of the whole disk with a hand-carried guest file is a copy too.
- *Launches from before the option* have no join record and stay open, as before. A later launch than that of the pair can answer, and what it says is true; the attempt then ends by `other-launch`.
- *An answer for another authority* is refused in `DecodeJoins`. *An older build* is `OLDER_BUILD` at `D1`.

**Is a doubt about lost memory gone?** No. That B's memory is lost is told from the launch that the authority names against the one that answers (`launches`, `coldPair`), and that did not change: without `--cold` the command is
refused, also in the middle of an attempt in which B1 had promised (`TestReviewRestartOfThePartnerBehindItsOwnPromise`). `Equivalents` rests on `Cold` and `noOwnClients`, and on the kept word with transactions. Neither, nor the survey, the
manifest or the selection, asks how a launch was closed; they ask only that it is. A stop of the guest gave no knowledge that is missing now.
One thing is really different: a guest that lives still has unsynced pages of the dead daemon. The report syncs each journal and copy before it calls a frame durable (`segment.SyncDirectory`), the stores sync what they
read (`participant/tree.go`), and an open does (`verify`, `syncExisting`). So nothing is reported that only the page cache has.

**A sequencer.** The pair never has one but where the owner stays, in the launch that the authority names. The filter in `ended` and the missing gate in `withEnded` each hold alone. A former sequencer, back under a successor and
started again, has no gate there: tested, led by it and by C. The comment "as no node of the pair was one" is not true for an owner that stays.

**Attempts.** Two attempts, each behind a new start of the controller; B alone started twice beside a C that ran on; C started again beside an owner that stays: all `FINISHED`, with exactly the stop of the lost node, and every write that a client was told of (where the lab checks it).
`I5` and `V1` read the closes from the log, so a node that is away then holds nothing up.

**`--node-gone`.** A false word leaves this node with the lower floor. The higher one is still taken later, and it is never lowered; with `--new-guests` beside it a floor of the third node wins over the word (`TestReviewRestartAFalseWordThatANodeIsGone`).
"It costs no proof" holds for what the node checks: each answer is bound to a fresh nonce and to one launch. What is lost is the notice of a store that was put back, as the text says.
The refusal while NODE answers is a help and no guard: a daemon that is down for a minute counts as gone.

**`zpool list`.** Headings of each class, spares in use, replacing, removed and missing vdevs, dRAID, more columns: all errors (`TestReviewRestartZpoolLinesThatAreNotUnderstoodAreErrors`). A degraded pool therefore fails the check, on the safe side.

## Runs

New tests: all pass, those outside of `daemoncli` with `-race` too. The packages `exclusion`, `takeover`, `participant`, `filestore` and `admin` whole, once: pass. Beside them `TestAnOwnerStaysWithACThatWasStartedAgain`,
`TestReviewT15BesideACThatLives` and `TestReviewGuardOnlyA/d`: pass. `TestTheNodeThatCameBackStartsAgain`: red (R1).

**Not checked:** the author's runs, also those in VMs and on real pools; a process that is killed (only daemons that end in one process); FreeBSD but for `go vet`; the real broker with a store that was put back; the order for a new key as a whole;
the rest of `daemoncli` and `normalnode`, so more tests that expect the old refusal are possible, though a search for `CANNOT_FENCE` finds no other one.

## Second look

2026-12-31, by the same reviewer, of the cures only (`54d259b36`). **PASS.** Nothing is due before the merge.

- **The lock (R4) is right.** The file comes first and then the directory, and `Close` gives them back the other way round, so whoever has the file finds the directory free. A failure half way gives back both.
  Nothing else in the code locks the control directory itself: the stores and the journals lock directories below it, `nfs_csi` its own one. No process takes the lock of one directory twice that could do so before. Both descriptors are close-on-exec.
  A symlink was refused before too (`checkControl`). `shut.go` still reads, compares and names `node.json`, as the file is embedded. FreeBSD: the same `flock` on a directory is what `vfs.LockDir` does there for each store; read, not run.
- **S1, low, before a real use, text only.** A daemon of a build from before this lock holds only `node.json`. If such a one hangs at the upgrade and `node.json` is replaced, the new build still starts beside it and calls it over.
  The comment at `lockNode` hints at it; fact 1 of part 21 says "frees nothing" without that exception. *Cure:* half a sentence there.
- **The order for a new key (R2)** loses nothing any more: the clients stop first, the daemons still run for the capture, and a number of lost slots that nobody can explain stops it. The reason for the same guests holds.
- **R1, R3, R5, R6:** cured as said. The comment at `Closer.Reply` ("the domain's exact launch") could get the same half sentence as `Cooperative`.
- **Ran:** `internal/cluster` whole, once: pass. **Not run,** as the machine was busy: `TestTheNodeThatCameBackStartsAgain` as changed, and the turned test in `normalnode`. Both belong into the next batch.
