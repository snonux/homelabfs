# Review of ad5: what a node prepares before the commit

Independent review, 2026-12-30: the four commits behind 858a9545d. Spec: [part 21, "Before the commit"](../spec/Takeover/21-a-node-that-comes-back.md#before-the-commit).

**Verdict: PASS with conditions.** I found no order in which a disk that keeps what it synced loses a confirmed write, and none in which two authorities act. Findings 1 to 3 are due before the merge; each cure is a few lines.

## Findings

### 1. An empty journal still closes the volume for good (medium, before the merge)

`passesAbsent` returns if one own journal has no frame (`through == 0`), and `openedUnder` reads frame 1 of every own journal and fails at the first that has none. `SharedJournals.Journal` makes the directory before the first frame is written. So a launch leaves an empty journal, or one with a cut first frame, if

- C's node ends at `S1` of the next takeover, between the directory and the first frame of its report, or the disk has no room for that frame and the daemon is then started again;
- A's node ends right behind its start under the successor.

Then every `takeover-start` is refused by `WAITING(discovery)`. If it is at C, no other node can lead either, as C's disk is needed. B is lost, so nobody serves. For A's empty journal the command at C should still work (not run). It is refused before anything is stopped, so it fails closed; but it is the end that this change was made to remove. Removing the directory under the running daemon did not help within 30 s; I did not look for the reason.

*Shown by* `TestReviewCommitAnEmptyJournal` (real daemons and etcd; the test makes the directory, I did not cut a daemon there) and `TestReviewCommitAnEmptyJournalIsPassedOver`.

*Cure:* both pass over an own journal that was read without an error, begins at 1 and has no whole frame, also with a cut first one. At least one with a frame has to be left. `Earlier` does the same already ("a lifetime that wrote nothing").

### 2. The journal of the named launch can be gone, and nobody says so (medium, before the merge)

`passesAbsent` wants some own journal, not the one of the launch that the authority names. Suppose that C served and went down, a later launch of C wrote a report for an attempt that ended, and then the disk loses the journal of the named launch and the copies of B's. The later journal has idle frames alone, so the missing copy is passed over, and the plan says that everything is there. Writes that C's clients were told of are gone without a word. Before this change the missing copy stopped it. `ErrNoOwnJournal` does not help: it asks only whether there is any journal.

This takes a disk that lost two things that it had synced. But the text says "no rule is weaker for a lost journal", and that is not so here. Since `I3` the named launch always has a frame, so the proof costs nothing.

*Shown by* `TestReviewCommitTheJournalOfTheNamedLaunchIsGone`.

*Cure:* `passesAbsent` also wants a frame by the launch that the authority names for this node (`facts.launches` has it).

### 3. An older build answers `I3` and prepares nothing (low, before the merge)

`I3` means more now, but `AsksLast` was not raised, though its comment says "whoever changes what an ask means raises it". A new controller takes the answer of an older C, commits, and the old hole is there, without a line in the plan. The other way round, and for an older B, I found no harm: the next takeover reads C's disk and A's, and an older node takes a promise with `OriginOpen`, as only the controller looks at the kind. By reading; no two builds ran.

*Cure:* raise `AsksLast` by one. Then the look refuses with `OLDER_BUILD` before anything is stopped.

### 4. Text (low)

- Part 21: "without the room nothing is committed" is true, but the volume is closed since `C1` then, and waits until a person makes room. The old text said that nothing looks for that room early, as an open point. That is still open.
- `SaveBase` in `successor_base.go` still says that the file has been there since `V1`.

## The questions

1. **A write that is passed over.** Only C serves clients under a successor, and its own frame of a write is synced before the answer. That kind, a grant, an acceptance, a selection, a barrier, a checkpoint release and every transaction kind count as acted, and an unknown kind too. `NormalFrontier` is idle, though by it C confirms frames of B. That is caught elsewhere: `compareWords` names the stream in a node that is still (`TestReviewCommitAConfirmedCopyIsGone`), and an open receiver leaves the trace of a loss, which is a block of its own (by reading). A trimmed journal begins behind 1 and is not passed. A's node had no such line before either.
2. **What an attempt without `I4` leaves.** Journals and join records are read for one authority and one epoch alone, and the epoch is of one attempt. The choice at a start wants the hash that etcd names. The store of join records takes 1,024 authorities, and the 16 files end it long before.
3. **Crashes within `I3`.** The frame is last, and the look of a repeat wants all three. A failed sync of the base is made good by the repeat, as the frame is not there yet. An uncertain write of the frame closes that journal until a restart, which ends the attempt: before `I4`, so the next one can go on. A frame that found no room is tried again.
4. **The promise.** It changes no cut: the recovery only names the frame. Both `beganWith` and the controller refuse it under a first authority. The bytes are stored once for each attempt.
5. Finding 3. 6. Findings 2 and 4.

**The small cures.** A dead socket of any mode: the lock, the owner, the private directory and the refused connection are still asked, and the mode was no proof of anything. A cut first frame names its journal: right. The etcd test: the rights were given twice, the cure is right, and the message of the gate says more now.

## What ran

`TestReviewCommit*` in `normalnode` (also with the race detector) and in `daemoncli` (plain; `TestReviewCommitCStartsTwice` passes: two starts of C before A is back). `go vet` for FreeBSD on `admin` and `normalnode`, the linter. The three tests of findings 1 and 2 passed then because the findings were open.

**Not checked:** a real broker, guest or FreeBSD host; a full disk; two builds; an end of a daemon within `I3` or `S1`; the author's tests, which I did not repeat; whole packages.

## The cures

2026-12-30, by the author.

- **1:** both pass over an own journal without a whole frame, also with a cut first one, if another one has a frame. The tests are turned round: `TestReviewCommitAnEmptyJournalIsPassedOver`, `TestReviewCommitAnEmptyJournal` (C's and A's, each to `FINISHED`).
- **2:** the launch that the authority names for the node has to have a frame: `TestReviewCommitTheJournalOfTheNamedLaunchIsGone`. A's node has none that is named.
- **3:** `AsksLast` is one higher.
- **4:** part 21 and the comment say it. That no early look asks for the room of a base stays open.

## Second look

By the reviewer, 2026-12-30: commit dd4d504bf alone. **Verdict: PASS.** Findings 1 to 3 are cured. Nothing is due before the merge.

- **Is a disk that lost something passed over as empty now?** Not by the rule for empty journals. Only the launch that the authority names can have acted, and it has to have a frame here. If its journal is gone, empty, cut or damaged in the first frame, or begins later, the missing copy counts. A trimmed journal begins behind 1, and one that was not read in time has an error: both count too. What does pass is a *later* launch's journal that lost all its frames. That launch had no right, so no client was told of anything in it. New: `TestReviewCommitAJournalThatLostItsFrames`, seven cases.
- **The limit that stays:** a disk set back to just behind `I3` has the first frame of the named launch and nothing else, and looks like one that never served. That is the limit of part 21, "as long as a disk keeps what it synced".
- **`openedUnder`:** right. It also skips a journal of which a trim took every frame, which its comment does not say. The promise proves nothing by the frame, so no harm.
- **`AsksLast`:** right. Low, older than this change: part 18 explains the numbers up to 15 only.
- **The turned tests** ask for what the cure promises. `turns` still keeps the order: the second one waits until the first was handled. `cutsNext` passes over a journal with one frame; the new case "I3, and its own frame" cuts that one, so nothing is lost by it.
- **Text, low:** part 21 names `ErrNoOwnJournal` for a journal without a frame. That error is for no journal at all; one that is only empty is refused by the plan (`WAITING(discovery)`, or no frame for `C2`). Both refuse.

**Ran:** the new test, plain. **Not checked:** the runs of the author, real daemons, two builds.
