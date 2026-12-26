# Ninth review of cl5: cl5-traces, slice A at 0912329e and slice B at ae5cda23

**What:** part 1, the cures of U1 to U6 and the second look (`receiver/secondlook.go`); part 2, the note of the ends and the list of losses. 2026-12-26.

| Question | Verdict |
|---|---|
| **May 0912329e be merged?** | **Yes. PASS with conditions**, none of them due before the merge |
| May ae5cda23 be merged? | **PASS with conditions**: X2 and X3 before the merge |
| May the list go to the owner? | **BLOCK**: case 3 promises too much (X1), one case is missing (V5), case 5 is too mild (V6) |
| The tool on data that is not disposable | stays forbidden |

**Tests:** branch `cl5-review-9-tests`, `cl5_review_9*_test.go`. Names with W or X are findings and red; the others are guards. No product code changed.

# Part 1: slice A

U1 to U6 are cured. I looked for a loss that the second look spares: each file of a copy lost or changed in six ways, before five kinds of end, under five conditions (as it is, an own journal cut too, no room, both, one failed read of the store), for whole and for trimmed copies with 7 to 10 frames. **Every lost or changed frame and anchor left a trace before another copy took a frame** (`TestRcl9EveryLossBeforeEveryEnd`). A copy that stays closed is always in `Refused`, which the status shows.

| | What | Due |
|---|---|---|
| W1 | A lost seal is damage, not a limit | before the owner is asked |
| W2 | The second look asks the closure checkpoint twice also if the open did not ask | before the owner is asked |
| W3, W4 | Cured, or named in the spec | before the owner is asked |

**W1 (medium). The disk's error that passes for a limit.** The last seal of a full instance is lost or halved, 80 synced bytes. The read runs into the next instance, and `verify` says `ErrLimit`. So there is no trace, for a copy (also before this slice) and, new since U4, for an own journal; shown there with the daemon's own limits (4096 frames). Then the own journal's words about copies are not known either. It fails to the safe side while the file is missing, since no such disk can be read as a whole. *Cure:* with the largest limits, more frames than one instance holds without a seal are `ErrCorrupt`.

**W2 (medium). U2 once more.** The comment says "cannot be asked, twice". That holds only if the open asked. With an own journal cut in the same power cut, or with zeros at the end, the open does not ask. The second look then asks for the first time, and one failed read marks a healthy disk for good. *Cure:* ask twice there. I do not hold the merge for it: it takes a power cut and a failed read together, a trace stops nothing in the daemon, and no disk that matters has this code.

**W3 (low). A short copy and one failed read.** The first look fails once, the copy reads whole a moment later, but it ends before a confirmed frame. The look does not compare it with the checkpoints then. Another copy takes a frame without a trace; the next start makes it. `fitsBefore` already has the comparison.

**W4 (low). U5 for a seal.** A power cut within the write of a seal, on a disk that keeps the length and zeros: 45 of 60 cuts leave a trace. The spec says that the last file is spared; it means the last frame file. Not on ZFS.

# Part 2: slice B

| | What | Due |
|---|---|---|
| X2 | The note names only frames that are synced | before the merge |
| X3 | A read error at the note or at a copy does not keep the node from starting for good | before the merge |
| X1 | The note goes only when the start counts, or case 3 says that it can be gone | before the owner is asked |
| X4 | The note also says whether the disk had the trace, or this is named | before the owner is asked |
| V5, V6 | The list names them | before the owner is asked |
| W1 to W4 | As in part 1 | before the owner is asked |
| FreeBSD | S1, S3, Z1, the note and one whole repair on FreeBSD's ZFS | before the tool is used |

## The note of the ends

What you asked me to attack first holds. The note is compared before it is removed, and removed before the first frame. It is gone while a daemon runs, and over three starts and stops with new frames it was never against its own node (`TestRcl9TheNoteFollowsTheDaemon`). A note that is older than its journal does no harm: only "shorter" counts, and journals grow. A stop that ends with an error writes none. On real ZFS a rollback to the state of the stop fits, and a missing last frame is told.

**X1 (high for the list). A refused start takes the note away, and then nothing tells the rollback.** The look comes first in the start; the incarnation, by which the birth record tells a rollback, comes later. Between them a start can be refused, for example for a missing emergency file. Shown with the real daemon: B stops cleanly with frame 6, one start is refused, B's journal is set back alone, and **the repair throws frame 6 away**. The other order is worse (X1b): the refused start finds the rollback and makes the trace, but the trace lies in the journal. One more rollback removes it, and the note is gone. The spec has a sentence on this, below the list. The list itself says "a clean stop notes where the journals end, and that tells it". *Cure:* compare early, and remove the note in the `Launched` hook, once the incarnation is durable; no frame is written before that.

**X2 (medium). The note names a frame that was never synced.** The program looks at the context before the sync. So a stop between the write and the sync leaves a whole frame that nobody confirmed. `noteEnds` reads it as whole and syncs only the note. If the power goes in the next seconds, the disk has the note and not the frame: **a healthy disk is out for good.** Shown on ext4, on btrfs and on real ZFS (there with the interval of the transaction groups raised from 5 to 60 s, so that the test hits the window). *Cure:* sync the last file and its directory before noting it.

**X3 (medium). A read error stops the node.** `compareEnds` refuses the start on every error but "shorter". An `EIO` at the note was shown; by reading, one at the last frame or at the directory of one copy does the same. Before this slice such a node started with that one copy closed. Now it does not start, each time, until a person removes the note, and the text does not say that. *Cure:* an error of the disk that comes twice makes the trace, and the node starts; only `segment.NotTheDisk` refuses.

**X4 (low). The note does not know the trace.** B noted a loss, stops cleanly, and its journal is set back to a snapshot with the same last frames but without `replica-lost-v3`. Nothing tells it. In most cases the scan still finds the short copy. *Cure:* one more field.

## The list of losses

V1 to V4 of the eighth review are in the list, and Z1 is named fairly as a price. Cases 1, 2 and 4 are true. What is wrong:

- **Case 3 promises too much:** X1 and X4. Also a stop whose note could not be written (full disk) counts as clean for the person; it is only in the log.
- **V5 (medium), missing: somebody changes the journal by hand.** Whoever removes `replica-lost-v3`, or a frame file while no note is there, makes a disk that looks clean. The spec calls it "the one thing never to do", but the list, which the owner signs, leaves it out. A U5 copy stays closed with no command to help, so a person is tempted to.
- **V6 (medium), too mild: case 5.** "All nodes failed at the same moment" sounds like one rare accident. By the contract a write counts with one disk and the memory of one other node. That memory goes at **every** end of that daemon, also at the clean stop that this repair asks for first. By reading, this matters only if the one disk also lost the write, or where the owner node is itself the origin, which is not built.
- **A disk that says "written" and has not** is only among the checks ("bhyve virtual disks: not verified"). It belongs in case 1, since the lab runs on such disks.
- **For somebody who is no programmer** the list never says what a loss looks like. "Throw a write out of the journal" should be: "A file that a program was told is saved can be missing or old afterwards. All nodes agree on it, and no message says so."

Proposed changes:

> 1\. (add) Or the disk, or the host below it, reported data as written that it had only in a buffer. This is not checked for the lab's virtual disks.
>
> 3\. (instead of the bracket) After a clean stop the node usually notices that its journal alone was set back. It does not if a start was tried and refused in between, if the note could not be written, or if the journal was set back twice.
>
> 5\. A write was saved on one disk and otherwise only in the memory of another node. That memory is gone whenever that node's program ends, also at a normal stop. If the one disk did not keep the write, it can be the one that is thrown out.
>
> 6\. Somebody removed, moved or changed files in the journal by hand, above all `replica-lost-v3`.

## What is still between this and the question to the owner

1. X1 cured, or case 3 changed as above. I recommend the cure: it moves one call.
2. Cases 1, 5 and 6 and the sentence on what a loss looks like, the same in the plan and in the spec.
3. X4 and W1 to W4 cured or named, and X2 and X3 done with the merge.
4. A short look at exactly that text. Nothing else, and no new mechanism.

FreeBSD's ZFS is not in the way of the question, but of the first use. The list should say that it was not tried there.

# Runs

- golangci-lint 2.15.0 (all issues shown) and `go vet` for FreeBSD: nothing in the new tests. shellcheck 0.11.0 was there; no script changed.
- Part 1, at 0912329e with my tests: `receiver`, `journal/segment`, and the tests of this task in `normalnode` and `daemoncli`. Only my W tests are red.
- Quick set of 018d94f3 (ae5cda23 with my tests) against `origin/main` 4d5fc38d: only my W and X tests are red.
- The 15 packages of the last review and `journal/segment`, whole and without `-race`: my W and X tests are red, all `TestWho*` in them are green, and one more test failed once, `TestR9d56c5aTheSameAuthorityAgain`. **That one is not from this branch:** it also fails on `main` (once in 300 runs). Its helper reads the files of a running daemon while the checkpoint store renames a temporary one.
- `-race` under load, 200 times: `TestRcl9TheNoteFollowsTheDaemon` green each time, X1 and X1b red each time, as they are meant. No data race. The other new tests start no goroutine of their own.
- ZFS: Ubuntu's ZFS 2.2.2 in a local virtual machine, one run of each state (`TestRcl9OnAnotherFileSystem`). The start script is on no branch.
- **Not run:** FreeBSD, the daemon on ZFS, an `EIO` at a frame or a directory at the look of a start. No host was contacted.

# Attack first in the next look

The cure of X1: `Launched` returns no error today. If the note cannot be removed there, the start has to end before the first frame, or an old note lives beside a running node.
