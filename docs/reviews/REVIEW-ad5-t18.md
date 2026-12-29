# Review of ad5, slice T18: the successor authority on disk

> **Summary (not normative; the text below decides).** What: five independent reviews of slices of task `ad5`. When: before
> work on one of these slices, for what is still due. Sections: T18, the successor authority on disk (up to "What ran, what
> did not"); T17, the first authority in etcd; T19, the close; T9c-2, a node that opened no journal; the
> cures of T9c, T9d and T19, and two of 9f.

Independent safety review of 2026-12-27, commit ae40937f (`ad5-t18`) against its parent. Report only: no product code or
spec text changed. My tests: `internal/normalnode/review_ad5_t18_test.go`. Where one names a finding it holds what the
code does today, and the cure turns it round.

**Verdict: PASS with conditions.** The merge needs none of them, as no daemon calls the library. T12 needs findings 1, 2, 3,
4, 6 and 9. I found no way in which a start takes the installed authority without etcd naming it, and none in which a crash or
a power cut makes it take something else than what etcd names.

## Findings

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | **High once wired** | **The lineage rule does not see a skipped authority.** The installed file stays the first authority for good, and naming it counts as descent for ever. After S1 was activated and chosen, a second takeover that names the *first* authority as predecessor passes `Reserve`, `Store` and `Activate`, and `Choose` takes it. What was acknowledged under S1 is in no survey. A stored predecessor is not compared with the installed file either, so once that file is replaced an older one beside it vouches for a fork | before T12 calls `Store` | [Part 01](../spec/Takeover/01-recovery-unit-and-restart.md#owner-and-authority-discovery-g-06) asks for the authority **and its activation evidence**; only the first is kept. Keep the activation that a start or `I5` saw, synced, with its lineage. `Store` and `Choose` then want a chain back to the last one that was activated. `D1` compares its predecessors with etcd's activation too; no `D1` for a crash takeover is built yet, and `Reserve` does not do it |
| 2 | **Medium** | **The bound is a trap.** Files of takeovers that succeeded count too. After 16 takeovers, or restarts of A, which are takeovers, the next is refused at `I3`: behind `C1`, so the old authority is closed and the volume stands until a person deletes files. The error says that an operator must look, and no text says which may go. Deleting the predecessor of the active one holds the node | before T12 | Ask for room before `D2`. Remove, in `Store`, what has a lower epoch than the activated one and is not named by its lineage (tested by hand: enough, and the node goes on). Leftovers above it may go only if etcd's reservation is not theirs |
| 3 | Medium | **A damaged predecessor holds a node whose named successor is whole.** It may: this is the safe side, and G-06 asks for the descent. But the hash that etcd gives proves the successor's bytes, and `I3` had compared the predecessor, so the hold protects little. No text gives the way out, and a repeated `I3` never cures it, though it brings the right bytes | before T12 | Text and status: move the file away, store the same bytes again from another node (tested). Or `Store` does it itself, keeping the damaged file under another name |
| 4 | Medium | **The choice can be old when it is used.** `Choose` reads etcd once and returns no revision. If the floor was completed before `I4` and the choice made before it too, the floor lets the old authority act at a node that had no `C1` | before T12 | T12 completes the floor from a grant that is read **after** the choice, and chooses again when the floor refuses. Return the attempt and revision, so that the caller can compare. What is left between that read and the install is closed by `C2` or `C3` only |
| 5 | Low | The text says that after a failed sync this process stores nothing more. After the failed sync of a *new* file's bytes it does. That is safe: the next try writes another file | with T12 | the text |
| 6 | Medium | `follows` compares neither `FenceLineage` nor `ManifestVersion`. A successor that lost its predecessor's fences is stored and chosen. `origintxn` relies on it that each successor inherits them all; without that a node that came back can count as fenced, which its own comment calls a lost commit. No code checks it, `checkSuccessor` (`I1`) included | before T12 | the predecessor's fences are a subset, the manifest version is higher; also in `checkSuccessor` |
| 7 | Low now | A node that one authority left out, or that was away at its `I3`, can store no later one: it may not store the one that it missed, and without it the next has no known predecessor. `SEQUENCER` waits for every node of S, so not in the first version. `PARTNER`, `PLACEMENT` and `ADMIT` let such a node come later | before T14 | a chain of authorities from a peer, each proved by the hash in the next one's activation |
| 8 | Low | The new names are 75 bytes longer than the authority file's. An authority file name that leaves no room is found out only at `I3` | with T12 | refuse it in `NewSuccessorFiles` |
| 9 | **High once wired** | After an `I3` without `I4` the node refuses each later attempt: the report of the second session, below | in T12 | below |

Text, with T12: the table in part 06 has no row for a named successor that does not descend. G-06 says `QUARANTINED` there;
the comment in `successor_choice.go` calls every error a wait. `ErrActivationMixed` is called refused, but it also comes from an
`I4` between two reads and then passes at the next look (tested), so T12 has to look again.

## The questions

- **Does the lineage rule hold across a second takeover?** If each names the activated one before it: yes. If not, nothing
  notices (finding 1). **A superseded attempt:** its leftover holds nothing and cannot be activated. It is accepted as a
  *predecessor*, though, as the disk does not know that it never was one.
- **The bound of 16:** yes, a trap (finding 2).
- **A damaged predecessor:** it may hold the node, but not without a written way out (finding 3).
- **Between the read of etcd and the use:** yes, it can change (finding 4).
- **A new process after a failed fsync:** it is told that all is synced and answers `I3`, though the name may be lost. After a power
  cut the node then waits with `ErrSuccessorAbsent`; it never takes the old one, and the same bytes stored again end it. The bytes are not
  at risk, as they were synced before the name existed. ZFS does not fail a sync in that way. Accepted.
- **Grant and activation:** they need not be compared here. `I4` writes both in one transaction, and the floor holds the grant's
  epoch against the authority. That is only true with the order of finding 4.

## The report about rule 3 of part 16

**True, with a test** (`TestReviewAd5T18AnAttemptThatDiedBehindI3`, `TestReviewAd5T18NoOtherNameHelps`). After `C2` and `I3`, and without
`I4`, a node answers `D3`, `D4`, `C1` and `C2` of the next attempt about the old authority with `PERSON(unknown-predecessor)`. The rights that
`I3` made under the successor admit; the readiness gate stands before clients, but no step closes these rights. To name the successor helps only where
`I3` came, and both names in one ask are refused. "For good" is not quite right: after a restart the node has the old authority from its disk, is held by its
promise, and answers. But that is a new launch, and the one before it then needs a proof of its end.

**T18 has nothing to solve; T12 has.** T18 gives the means: if `I3` only *stores* the successor, the same node answers the next attempt, and there
are no rights under the successor (the second half of the same test). So for T12:

1. `I3` stores and answers. The successor goes into the roles only after a read that shows `I4`, by `Choose`.
2. Rule 3 says that a predecessor is gone since its successor is here, "so its attempt has ended or is wrong". That is true only of an *activated*
   successor. The text has to say so.
3. Then the other side: `I4` was written and the controller died. The next attempt names the successor, and a node that still has the old one in its
   roles does not know it. Such an ask has to make the node look at etcd again, not answer `PERSON`.
4. If T12 keeps the install at `I3`: `C2` about the old authority must also close every right of this launch under a successor that was never activated.

## Attacks that found nothing

A rename that is cut between link and unlink (UFS): the start refuses two links, the repeated `I3` cleans up. I4 between the reads of two
volumes, with and without an activation before. The way of two attempts with the coordinator's own records. Read only: links, pipes and
directories at the names; a successor that names itself; two `Store` at once.

## What ran, what did not

My 14 tests, once plain and once with `-race`; `go vet` for Linux and FreeBSD. Not run: the author's tests, any whole package, a FreeBSD
VM, a real power cut, a real etcd. Not judged: who brings the bytes to a node, the recovery of `repair-journal`, which refuses the new names today (the author says so, and
`journal_control.go` shows it), and a full disk at `I3`.

## Part T17: the first authority in etcd

A second independent review, of 2026-12-27, commit c69cd1a1 (`authority-register`) alone. It stands here because the index is full.
Report only. My tests: `review_ad5_t17_test.go` and `review_ad5_t17_linux_test.go` in `internal/coord` and `internal/daemoncli`. Where one names a finding it
holds what the code does today.

**Verdict: PASS with conditions.** Before the merge: the text of findings 3 and 4. Before T9: findings 1 and 2. I found no way in which the command
replaces anything in etcd, and none in which two authorities act through it.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | **Medium** | **`Allocate` can now go over an activated authority.** A volume with an activation always had a reservation, and that closes the per-volume `Allocate`. A registered first authority has none. `Allocate` then writes a grant of epoch 2 beside the activation of epoch 1 (tested). By the rule of the floor, each node that starts later closes the only authority there is, without a successor. Only the simulator calls `Allocate` today | before T9, the first process with the controller's rights | `Allocate` compares `activations/<volume>` absent too; the text "Allocate while reserved" says so |
| 2 | **Medium** | **The command does not ask the node's own promise.** It looks for a stored successor, which comes at `I3`. From `C1` on, the control root of B and C holds a promise that closes the first authority. With an etcd that was set up anew the command still accepts there (tested), and etcd names a closed authority as the active one. Nobody serves by it, but the next attempt gets counters that were used before | before T9 | read the floor in `control_dir` and refuse if it is above epoch 1 or cannot be read; also a grant of a later epoch is found so |
| 3 | **Medium** (a trap) | **One cluster ID takes one file, for good.** After a crash behind the policy, or a registration whose formation then failed (A started again before the installs), a file that was built again is refused, as each build draws a new configuration. A second volume of the same cluster is refused too (both tested). No command changes the policy. "Run once for each formation" and "it may hold more volumes" sound like more | text: before the merge | say it, with the way out: a new formation needs a new cluster ID, so new control directories. A second volume needs a command that does not exist |
| 4 | **Medium** | **The wrong order costs the formation, not only "the ordered restart of C".** With the installs first, no floor has the grant while the daemons run, `CheckActivation` refuses at each step, and an ordered formation never even attests (tested). It is for a first launch only, and a new launch of A is not the A of the file, so "the next start" does not help. Then finding 3 holds. **And no tool makes the file for it:** `authority-first` wants client I/O and refuses readiness; an ordered formation and `all_origin_takeover` need readiness. "With it an ordered formation reaches `SERVING`" is true for the test's own file only | text: before the merge; the tool: before T9 is used outside a test | correct both texts; name the missing builder as an open item |
| 5 | Low | A file of another recovery generation than `all_origin_promise_generation` is registered (tested), though every daemon refuses to install it. Only a file made by hand has one | with 2 | one comparison in `firstInEtcd` |
| 6 | Low | The text does not say who runs it. The key check of the configuration wants the daemon's UID, so the key with both rights has to be readable for the daemon | with 3 | say it, and that the key leaves the node afterwards |
| 7 | Low | `ErrOtherAuthority` says "Nothing was written". The call may have made the policy just before. After a lost answer and then an attempt it also says "another history" of what is exactly this authority | with 1 | the comment; name the attempt in the error and say whether the activation is this file's |

### The questions

- **Can etcd name a wrong authority?** Not in an etcd that kept its data: grant, activation and reservation are compared in the transaction. *Late commit:* behind a
  reservation, a whole takeover, a repeat or another policy it fails; inside a `Reserve` that saw no grant, that `Reserve` fails. *An attempt in between:* it wins, with epoch 2,
  and the command is refused. *Two operators:* one policy is created, and one transaction wins. *An etcd set up anew or an old copy:* yes, see finding 2. The node that missed the
  takeover cannot know it, and there the command accepts. It is safe since B and C hold promises, and since a new launch of A is not the one in the file. After it the next
  `Reserve` gives used counters, and `C1` answers `CONFLICT`: a person.
- **The policy left alone:** gives no right. It is a trap (finding 3).
- **The readers:** the floor, `restart_hint.go`, `restart_activate.go`, `successor_choice.go`, the etcd watch, handoff, placement, the simulator and the emergency exit take
  the records. Each compares `Attempt` only with its own attempt, or volumes with each other; none looks up `transitions/` or a manifest from an activation. So the invented names
  mislead nobody today. `Lineage` holds a seed and no authority; `Choose` reads it only for a successor. A future reader has to know this; the text says it.
- **A node that ran before the registration:** now nothing changes for it. At its next start the first try writes the floor (1, 1) and is refused, and the
  next try installs, as 1 is not below 1 (tested with C). Term 1 lets a takeover promise (2, 2). The floor keeps the grant's revision: if etcd is set up anew
  and the file registered again, the floors do not match and the ordered restart of C stays refused. Safe.
- **Certificates:** with a real etcd and RBAC one user with both roles succeeds; daemon, controller or operator alone is refused, and the operator alone
  leaves the policy, which the right certificate then uses. A link, another owner and an open mode of the key are refused by the check. No error printed a secret: key
  given as authority, as certificate, swapped, or of another pair.
- **The documented order:** works with the real commands, three daemons with client I/O in one process and a real etcd, up to A's first write; registered from A and again from C.

### What ran, what did not

My 11 tests, once with `-race`; `go vet` for Linux and FreeBSD. Not run: the author's tests, any whole package, daemons as processes of their own, FreeBSD, etcd killed around
the transaction, a real restore of an etcd snapshot. By reading only: the links and owners of the key file, two operators, the readers, the floor after finding 1.

## Part T19: the close

An independent review of 2026-12-29 at a665fc46: `C1` with `C2`, and `C4`, with their merge with 9c and 9d. Report only. My tests: `review_ad5_t19_test.go` in
`internal/recovery/takeover` and `internal/normalnode`. A test of a finding holds what the code does today.

**Verdict: PASS with conditions.** Off in every daemon. I found no way in which two authorities act. Before the merge: the text of 1, 2 and 3. Before T10: all but 7.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | **High** (it stops, it does not lose) | **With real nodes no attempt comes to `C3`, and after `C1` none ever will.** Behind `C1` a node says `STOPPED_HERE`, as its floor is closed, and its next launch `NOT_INSTALLED` (tested at a real node). The look before `C3` and at each `C4` takes that for a block: `NEEDS_OPERATOR(STOPPED_HERE)`, and the next command is refused too (tested in the model). 9c left this to T19, T19 did not decide it, and its model of a node never says it. So one restart of the controller behind `C1` is for good, though the text shows it as a way that works | text: before the merge; code: before T10 | in the facts a floor is no block if it was closed by a promise about this authority, of an attempt in *answered*. Retired, quarantined or unreadable stays one. The model has to say what the node says |
| 2 | **Medium** | **An old launch can be missing with nothing said.** (a) Rule 9 of 9a lets a person move a damaged directory out of `asks-v1` and says that it costs one more round. At B it can be the only record of the launch of C in that pair: C starts again, the next attempt is complete at `C4` without the launch before (tested). (b) C began an attempt before `D2`, was started again and began another: B finds only the second in etcd (tested) | text: before the merge; code: before T10 | (a) keep the pair in the header of the attempt log too, or let `C4` wait if the log of an attempt against the authority has no *found*. (b) the facts of a node say which launches its own logs know |
| 3 | **Medium** | **Rule 4 names only C.** `Rights` gives a later launch of **A** the choice right as well. If A was started again under the authority and `Domains` does not say so, `C4` is complete with it alive (tested; named, it is missed). An empty answer is believed | text: before the merge; T10 | name A in rule 4. `Domains` has to give at least the launches that this node knows already; else it is `WAITING(discovery)` |
| 4 | **Medium** | **A reply that `C3` brings closes any right,** also the grant gate of A, without an attestation (tested). `Proofs` says "the answers of views", and nothing checks it | before T10 | take from `Proofs` only replies about a view |
| 5 | **Medium** | **A damaged log of an old attempt is first read at `C4`:** A is stopped, B and C are closed, and then the attempt ends with `attempt-log-damaged` (tested). The start does not see it | before T10 | read the old launches in the look, so at the start, at `D1` and before `C3` |
| 6 | Low | One closing answer with other bytes hides an exclusion that covers the launch: `C4` closes a part by the answers and waits (tested). Rule 5 says "in one way" | before T10 | count an answer only with the bytes of the promise |
| 7 | Low (by reading) | *No last frame*, or all frames trimmed, is known at a node before `D3`, and is found at `C2`, when both nodes have promised. A selected slot that only a checkpoint has passes the look | before a command goes past `D5` | the facts say it as a block |

### What was done

2026-12-29; none of it was cured by 9e or 9c-2 before. A test that held the faulty behaviour was turned round.

| # | What was done | Commit | Test |
| --- | --- | --- | --- |
| 1 | cured as proposed. Whatever else closed the floor, and a grant above the authority, stays a block. The model says what a node says | `5cf880ba` | `TestReviewAd5T19ANodeSaysItsOwnPromiseIsNoBlock`, `TestReviewAd5T19ThePromiseDoesNotBlockItsOwnAttempt`, `TestOnlyAPromiseOfAnAnsweredAttemptIsNoBlock` |
| 2 | both cured. (a) the first record of an attempt log names the pair, and an attempt whose `D1` finds another one ends. (b) the facts have `Launches`, of the logs, the answers and the sessions of a node | `6a7b8f2b` | `TestReviewAd5T19AMovedAskLogLosesNoLaunch`, `TestReviewAd5T19ALaunchOnlyTheOtherNodeKnows`, `TestOwnFactsHaveTheLaunchesOfTheLogs`, `TestAPairOtherThanInTheAttemptLogEndsIt` |
| 3 | cured as proposed, `WAITING(discovery)`, with A in rule 4. **Left for T10:** a launch that no log, no session and not `C3` knows is still missed | `6a7b8f2b` | `TestReviewAd5T19ALaterLaunchOfA` |
| 4 | cured as proposed. A refusal counts as before | `2760a7d1` | `TestReviewAd5T19AReplyOfC3ClosesNoRightOfA` |
| 5 | cured as proposed. The chain of attempts in etcd is still read at `C4` only | `831f1d6a` | `TestReviewAd5T19AnOldDamagedLogIsFoundBeforeTheStop` |
| 6 | cured as proposed | `2760a7d1` | `TestReviewAd5T19AWrongAnswerHidesNoExclusion` |
| 7 | the first half: no frame in the own journals is `NEEDS_OPERATOR(no-last-frame)` in facts and plan. **Left for whoever builds `Selected`:** a slot that only a checkpoint has must be *none* there | `ef7181d4` | `TestFactsWithoutAFrameOfItsOwn`, `TestPlanBlocksOfTheDisk` |

### The questions

- **`C4` without a real exclusion:** by findings 3 and 4. A proof of another launch, a refused one, or a record without its proof closes nothing (tested). An attestation has no attempt in it and the verifier is not told one: that it belongs to this attempt is up to `Proofs` (T10).
- **Promise bytes:** by reading, changed, missing or late bytes are never sent. They are synced before the INTENT and compared before each repeat. Other bytes under a key are refused.
- **D5 without `Config.Close`:** not possible. `Run` is the only caller of the steps, looks at the end before each step, and `ask` refuses `C1` and `C2`. Only tests set `Close`.
- **Two attempts racing:** a younger promise at each of the eight asks ends the older one as superseded, never quarantined, and `C3` is not asked (tested).
- **Old and new logs:** by reading, a build before refuses the new kinds 8 and 9 and class 7 as damage, by name. This build reads the old ones unchanged, as no old build wrote an INTENT of `C1`.
- **`QUARANTINED`:** not by a lost message or a restart. It takes another promise at equal counters, bytes that are gone, or a damaged log of the asks. That can be the directory of another attempt, seen after any write that failed. What a healthy cluster does meet for good is finding 1.
- **C14 elsewhere:** `simtest` stops at such an answer as before, `loss` and the broker's tests give none, and `handoff` uses it in tests only. Their tests pass.

### What ran, what did not

My 10 tests, plain and with `-race`; the packages `fence`, `handoff`, `loss` and `fencebroker`; `TestFenceF0` of `simtest`; `go vet` for Linux and FreeBSD; the linter. Not run: the author's tests, a real
node behind a controller up to `C2`, a real disk, power cut or etcd, FreeBSD, the build before on a new log. The power cuts at the nodes were not attacked: T19 does not change their code.

## Part T9c-2: a node that opened no journal

An independent review of 2026-12-29 at ee7cbfaf: commits f3e24510 and d2833ad3, and the merge of `closureCuts`. Report only. My tests:
`internal/normalnode/review_ad5_t9c2_test.go`. One with *Shows* in its name holds what the code does today, and the cure turns it round.

**Verdict: PASS with conditions.** Before the merge: the text of 1. Before 9f: the code of 1. I found no way in which the look writes, stays beside a
writer, or calls a disk whole that an open would refuse. What it does not see, an open does not see either.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | **Medium** | **A disk that is known to be set back is called whole.** The words of a node about its copies lie on the same disk. If own journals and copies were set back together, nothing is missing. After a clean stop the next start does see it, by the note of the ends, and writes `replica-lost-v3`. The look never asks for that directory: the facts say that every frame is known, and no line names the trace (tested). An open round does not ask either. No write is lost by it here, as [part 01](../spec/Takeover/01-recovery-unit-and-restart.md#t2-short-seal), rule 3, wants the mark in the report of the node. But it is then found behind `C1`, with B and C closed, and only a person ends that wait. The text says *what a disk lost is not taken for all there was* | text: before the merge; code: before 9f | the facts and the plan name the trace, of an open round too, as a wait or block of its own, so before `D3`. Text: only what a word that is still on this disk names is compared |
| 2 | Low now | **A word about a node that left S is a wait for good.** The look skips the copies of such a node, as an open does, but keeps the words about them: *confirmed frames of it, and nothing of it is here*. An open of the same disk is content (tested). The first version wants three admitted nodes, so nothing meets it today | before a set of nodes can shrink | in `compareWords` drop the words whose origin is not in `Admitted`, as is done for `covered` |
| 3 | Low | **A released beginning that the checkpoint does not cover counts as read.** `readAll` asks only whether there is a checkpoint, not whether it covers the stream up to its first frame (tested, for the look and for an open round). It takes a checkpoint older than the trim. `planDisk` can hand over one: it reads the checkpoint before it asks `still`, so a round that ends in between leaves an old one (by reading). For a stream that the checkpoint does name the comparison of the words notices it | before T11 | want `Through` of the cut at or above `first - 1`; ask `still` before the checkpoint is read |
| 4 | Low | **A C that was resynced once waits for good,** until a later release puts another anchor there, also if the install was finished long ago. The text says it, and rule 11 leaves C no other way on | with T11 | compare the anchor with the root pointer, as `resyncBase` does; that only reads |
| 5 | Low | **The look has less time than the text says.** It opens each frame's file three times, five times in a journal with a cut end, against two in an open round (counted). 3,900 small frames took 0.7 s here from the cache. *At least twice* is true, but a journal that an open round just reads in its 12 s is a wait for good at a node that was restarted | text, with 1 | say three and five. Later: take slots, words and transactions in the pass that verifies |

**Done** (2026-12-29). The names in the text of a finding are those of the review; a test that held the faulty behaviour was turned round.

| # | What was done | Test |
| --- | --- | --- |
| 1 | cured, text and code: the trace is the block `NEEDS_OPERATOR(replica-lost)` of the plan and of the facts, of an open round too. A block and no wait, as nothing that passes takes it away | `TestReviewT9c2ADiskThatWasSetBackIsNotCalledWhole`, `TestReviewT9c2AnOpenRoundNamesTheTrace` |
| 2 | cured as proposed | `TestReviewT9c2AWordAboutANodeThatLeftIsNoWait` |
| 3 | cured as proposed, both halves: the cut has to reach the first frame left, and `still` is asked before the checkpoint is read. The second half by reading, without a test | `TestReviewT9c2AReleasedBeginningThatNoCheckpointCovers`, `TestPlanReadsStreams` |
| 4 | open, with T11 | none |
| 5 | the text says three and five | none |

### The questions

- **Does the look agree with an open?** 3,000 disks with one to three random faults each (shortened, flipped, zeroed, removed or foreign files, a stream set back, a cut
  write, a directory gone, another mode), over two earlier launches of which the second confirmed more: wherever the look knew all, a real `receiver.Open` over a copy of that disk found no loss
  and the same last frames; wherever the open was content, the look was too. The one difference is meant: copies without an own journal are a wait. Without the comparison of the words the test fails.
- **A healthy node that was trimmed** (both own journals and a copy, by the real trims) does not wait, and has the bounds of the open round.
- **Beside a writer:** an install that is over again, and a round that is over again, at each single call to the disk: thrown away each time, with nothing kept. A `D4` at each call: the result is whole. By reading: the
  number of installs rises under the lock before any role gets rights, and a round counts itself before its first directory. The repair commands are kept out by the lock on the directory.
- **Does it write?** No write, sync or directory in any of those disks. The backend below it refuses each such call.
- **Open files:** none, with the time ending at each of the calls to the disk; that was never called damage, and never whole.
- **Frames that were never synced** are counted, and the text says so. It is safe as long as facts are only facts. Whoever takes a frame of a *copy* from this look as durable, as `Config.Close.Selected`
  may, has to sync it first: `D4` syncs the own journals only. Due with 9f.
- **Memory and bounds:** one frame at a time, 4,096 streams, and one look at a time. By reading.
- **An ordinary daemon:** `OpenRollingOriginSource` makes the same calls in the same order as before. `begin` takes one more short lock, which waits for no disk, as there is no round then. By reading.
- **The merge of `closureCuts`** is right. `CheckCurrent` verifies the same bytes as `ReadCurrent`, which did not decode the baseline either. The memory of a readback is used only for the installed checkpoint, and only by the
  one caller that asks for it. By reading.
- **FreeBSD and ZFS:** the same calls as an open. A dataset that was rolled back is finding 1.

### What ran, what did not

My 8 tests, plain and with `-race` (400 disks there); `TestCl5EveryPlaceThatLearnsOfALossIsInTheTable`; `go vet` for Linux and FreeBSD; the linter. Not run: the author's tests, any whole package, a daemon, a FreeBSD VM, a real power
cut, a slow disk, a real set-back through the start of a daemon (I wrote the trace by the function that the start calls). Not attacked: a store with a checkpoint of its own beside the look, other than by a cut handed to it.

## The cures

An independent review of 2026-12-29 at cf33ddfd: `5cf880ba`, `6620ac8d`, `4145cb9b`, `831f1d6a`, `2760a7d1`, `6a7b8f2b`, `d9d71570`, `ef7181d4` (findings 19 to 26 of
[T9c and T9d](REVIEW-ad5-t3.md#t9c-and-t9d), 1 to 7 of T19), `e3db06ff`, `b725bda3` and `f43a556c` of 9f, and their merge in `takeover_facts.go`. Report only. My tests: `review_ad5_cures_test.go` in
`internal/normalnode`, `internal/recovery/takeover` and `internal/recovery/transition`. One with *Shows* in its name passes while the finding is there.

**Verdict: PASS with conditions.** Before the merge: the text of 1 and 2. Before T10: the code of 1 to 4. Each of the findings 19 to 26 and 1 to 6 is cured, and 7 in the half that was promised. I found no way in which a
closed floor hides a grant, a damaged store or somebody else's promise, and none in which two authorities act.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | **Medium** | **The next command forgets a launch that the last one missed.** What the nodes told of launches is only in the RAM of the attempt. B has a session with a later launch of A; `C4` waits with `WAITING(discovery)` and names it. The session ends, and a person gives the command again: that attempt comes to the end of `C4` with the launch alive and nothing said (tested). *Nothing here can tell* is not true then: it was told, and thrown away | text: before the merge; code: before T10 | write what a look told into the log of the attempt before `C4` relies on it, as the pair is, and have `Launches` read it. Until then rule 4 says: a wait for a launch by name is not to be ended by another command |
| 2 | **Medium** | **Advice that loses a pair.** The facts have a block that tells a person to move the damaged log of an attempt away **at the other node**. Then the pair of that attempt is only in the log of the asks there, and the facts do not read it: the controller is not told of the launch, and the block is gone (tested). At the node of the controller all is well, as `C4` reads both logs. Rule 14 (*nothing is lost by it that a later attempt relies on*) is true only there. What helps in most cases: a C that answered a step has its launch in its own answers | text: before the merge; code: before T10 | `factsLaunches` takes the log of the asks of its node too. If that one is damaged, a block |
| 3 | Low (it stops, it does not lose) | **One try to install beside `C1` ends the attempt.** A C that was started again behind its answer tries every 5 s. A try that meets the write of the promise finds the store in use, and until the next one `BEING_ASKED` stands beside `GATES_STOPPED`. The facts then say `NOT_INSTALLED`, *only a successor helps*, and the look right before `C3` ends the attempt, with both nodes closed (tested with the real door). A later command goes on. It is the same fault as the one that `b725bda3` cures for the floor | before T10 | `BEING_ASKED` and `BEING_INSTALLED` beside a reason that passes are none, or a wait |
| 4 | Low | **A whole log can be called damaged.** The facts read the attempt logs by a second `transition.Store`, over a second handle of the control root, so no lock keeps them from the controller of this node. (a) A record that gets its name meanwhile is *no such file*: a wait that says *see to the disk* (seen often). (b) In a long log (300 records in the test), two records written between two reads of the directory can look like a hole: `NEEDS_OPERATOR(attempt-log-damaged)`, which ends the attempt of the other node and tells a person to move a log that is whole and in use (tested on ext4, with the two writes put there; not seen by chance) | before T10 | give the node the store of `takeoverControl`, which says itself that there must be no second one. Or look once more before either is said |
| 5 | Low | **A denied floor is a wait for etcd now.** If etcd refuses the certificate of a held C, the facts said `NOT_INSTALLED`. Now it is `WAITING(discovery)`, *etcd must answer this node*; but etcd did answer, and an attempt behind `D3` waits until a person acts (tested). The reason has the right name | next change | *Needs* as `heldNeeds` has it for that state |
| 6 | Trivial | **An attempt log without the pair says nothing** (tested). No released build wrote one, so it is for the lab of a developer only | with 1 | such a log is a wait, unless the log of the asks has the attempt |
| 7 | Trivial (by reading) | *Full* is counted at 4,096 answers exactly. With one place left the look passes, and `D4` finds none. If `C2` took the last one, the look before `C3` ends the attempt, though nothing more is to be stored | with a way to make room | want room for four at the start and at `D1`, none behind `C2` |
| 8 | Trivial (by reading) | `lastReserved` speaks also if the attempt that had the volume is *finished*, as then nobody has it: the status would say `controller-restarted`, *a person*, after a takeover that went well | with T13 | not for an attempt whose own log is over |

### What was done with the cures

On `ad5-pret10`; each test that showed a finding is turned round. L1 to L3 are those of the [second look](REVIEW-ad5-t3.md#second-look-at-the-last-cures).

| # | Done | Commit |
| --- | --- | --- |
| 1 | A launch that the attempt does not name goes into the log of the asks (*Told*), and every later attempt reads it. What a refused command heard is kept too, by the process and by the next attempt | `c9177e9e` |
| 2 | A node reads both logs. One that it cannot read is a block of its own, `ask-log-damaged` | `ff0dfdc4` |
| 3 | A try to install beside `C1` is a wait, not *none* | `ff0dfdc4` |
| 4 | An error counts only if a second look finds it too. Beside a controller the facts read through its own stores | `c9177e9e`, `ff0dfdc4` |
| 5 | *Needs* names the certificate. It stays a wait | `ff0dfdc4` |
| 6 | A log without the pair is a wait, unless the log of the asks has it | `c9177e9e`, `ff0dfdc4` |
| 7, 8 | Open, as due | |
| L1 | A stand without an attempt: `NEEDS_OPERATOR(attempt-unknown)`, and *not known who was stopped* | `fc8005c8` |
| L2 | That word is added to each of the others | `fc8005c8` |
| L3 | The text of 9e | `65c5a969` |

**Left:** if both directories of an attempt are moved away, its pair is unknown and nothing refuses for it, else no takeover would ever begin again. The status says so. `C3` (T10) has to cover it.

### The questions

- **A closed floor that is no block.** The promise has to name exactly the authority of this node, and its attempt has to be among the answered ones. Only the highest promise is looked at: a lower one of somebody else is superseded by it.
  A grant above the authority blocks whatever the promise says, as it is compared with the authority and not with the promise. With two volumes the first one ends the check of the store, but each floor is read by itself: a grant above, or damage, at the
  second one only is still a block (tested). A loss record there is one by the floor itself (by reading). A store that failed or cannot be read is never *closed*, so it goes the old way.
- **In the merge** a held node passes only if each thing that holds it passes. The floor that is not complete has its own line. A promise that comes while the look is at the disk is seen, as the answers are read behind the floors.
- **`Launches` that are cut, missing or wrong.** More than 1,024 are a block, and never cut in silence. An error is a wait or a block. A name too many makes `C4` wait for good, and never pass. A node that leaves one out is believed, as in all it says. What `C3` leaves out is found only if
  somebody here knows it: 1, 2 and 6.
- **Across builds.** `main` has no kind 53 yet, so there is no build with the form without `Launches`; the text needs no word for it. The first record of the attempt log keeps its format: a build before reads the pair as evidence that it does not look at (by reading, as the codec did not change). An
  old log is finding 6. The largest message is far below the limit of the session.
- **The third class of the emergency.** Only a record of the registry that is another one, or that was unreadable at the start, gives it, and no later look takes it back. A slow or torn read stays *unknown*. An emergency that is there comes first. It refuses a command before `D3` too.
- **The opening that is left behind.** 1,500 commands with openings about as long as their patience, some that fail, also with `-race`: every client is closed in the end, no command gets a closed one, no goroutine stays. At a disk that hangs one goroutine stays, and one only. The second client,
  with the certificate of the daemon, is closed with the first, also if the second opening fails (by reading).
- **An etcd without access control** is refused for every command, by etcd's own answer. An etcd that does not answer, or a daemon's certificate that it does not take, is a refusal with its own name. Nothing is written by the question. A right to one single key that no controller writes is not found, and need not be.
- **The hook of 9f** has two fields that only code of the package can set. No key, flag, environment variable or build tag leads there, and the test counts each place in the source. In a release both are nil, and the disk and the asks are the very ones of before.
- **`C3` replies, and other bytes:** a right is closed only by the answer that the log of the asks has, or by an attestation. An answer with other bytes is dropped, a refusal never.
- **No frame of its own.** The facts block exactly where `C2` would say *none* or *trimmed*: a frame of any launch of the node under the authority is enough for both (by reading).
- **The look reads the old attempt logs without the time of a look.** At a control root that hangs, `Start` and `Run` stay, as before by the read of the owner. The command of the daemon still returns (9e). The message of `831f1d6a` promises more; the text does not.

### What ran, what did not

My nine tests, plain and with `-race`; `go vet` for Linux and FreeBSD; the linter. Not run: the author's tests, any whole package, a real etcd (its refusals by reading), daemons as processes of their own, FreeBSD and ZFS, where the order of names in a directory is another one (4). Not judged: the cures of T9e and T9c-2,
which are made on another branch now.
