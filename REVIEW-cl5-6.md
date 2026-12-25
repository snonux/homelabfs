# Sixth review of cl5: cl5-l1 at 9957281b

*Part 1 is the review; [part 2](#part-2-step-1-of-the-cures-cl5-l1-at-3d3295d9), at the end, is the check of the first cures.*

**What:** the rule turned round (`docs/spec/Checkpoints-W3-noted-disks.md`), commits f4ee1b7c, 4a8903f7 and 9957281b, against abc0c263. 2026-12-25.
**Verdict: PASS with conditions.** The new rule is simpler and closes P1 to P3. The command stays forbidden on data that is not disposable.
**Is there any other history in which it cuts a frame that a node had secured? Yes, four:** Q1, Q3, Q4, and a disk on which an older build ran. In Q1 and Q4 B's daemon *said* that something was wrong and left no trace. **So the list of three ways is not complete.**
**Tests:** branch `cl5-review-6-tests`: `cl5_review_6_test.go` in `internal/daemoncli`, `internal/replication/receiver` and `internal/recovery/tornwitness`. `TestRcl6Q<N>_*` are findings and red, and so is one line of `TestRcl6DisksThatNoRowBuilds` (Q4); the others are guards. No product code changed.

## Conditions

| | What | Due |
|---|---|---|
| Q4 | A file named `replica-lost-v3` makes the disk unreadable for the scan, as row 7 says, and no text says to move *that* file away | with the merge of cl5-l1 |
| Q5 | The texts that still promise a repair after a mark, or a narrower refusal, say what the rule does (list below) | with the merge |
| List | The spec's section "The loss without a trace", and `journalStake`, name all the ways, as worded below | with the merge |
| Q1 | An own earlier journal that is damaged in another way than by a cut end is a doubt, and is noted as one | before use on data that is not disposable |
| Q2 | If the noting of a loss fails, no copy takes a frame in that launch, not only the one that lost; or the spec stops saying so | before use on data that is not disposable |
| Q3 | A witness of a node that has starts and no journal of its own is refused | before use on data that is not disposable |
| Q6 | Decide: a copy that is damaged within is a doubt too, or the spec names it | before use on data that is not disposable |
| Q7 | The refusal for a trace on the origin still prints the `journal-witness` line | before use on data that is not disposable |

## Findings

**Q4 (high). A file in the place of the trace counts as a healthy disk.** Row 7 says "the disk cannot be read". But the scan takes a file at the root as one of unknown form; without the journal's ID in it nothing is found, and the disk is a clean witness. History with the real daemon and commands: B lost A's journal with frame 6. B's closure store cannot be read, so it is in doubt; the file is in the way, the noting fails, and B says so and takes no frame. At the next start the store can be read, there is no doubt any more, the copy comes again, and **frame 6 is set aside after `--confirm`**. No row of `TestCl5AllRows` is a row 7.
*Cure, tried in a copy:* `scan.file` refuses that name. Beware of the text: `whatToDo` tells a person to move what lies in the way out of the root and to start again. For this one file that makes the false witness by itself, so there an empty directory has to be put in its place.

**Q1 (high). A doubt that is said and not noted.** An earlier journal of B's own has a frame missing within. The daemon reports it, and the code has the words: "this node does not know all that it confirmed". Its copies take frames all the same, and nobody calls `NoteDoubt`: only an unreadable closure store does. The spec says that the trace is durable before a frame is taken "in a doubt". While the damaged journal lies there, the scan refuses. If a second loss takes it whole, and no other node ever had it, the disk is clean and **frame 6 is set aside**.
*Cure, tried in a copy:* `CatchUp.noteLost` notes a doubt if an own journal neither opens nor ends in a cut end. A cut end alone must not count, else every power cut ends every repair. The tests of `normalnode`, `receiver` and `daemoncli` that concern this stay green with it.

**Q3 (medium). An empty directory says "I never had it".** B's `normal-journal` is a dataset that is not mounted, and its empty mount point is there. Nothing was lost: B has frame 6. If any other disk has a journal of B, the plan refuses (guard `TestRcl6AnEmptyJournalDirectoryIsContradicted`); that is the usual case. If none has, **frame 6 is set aside**, although B's witness shows its starts and no journal of its own. A replaced or emptied disk looks the same. `journalStake` asks about "replaced, emptied or set back"; it does not say "not mounted".

**Q2 (medium). The second way is not true as it is written.** "Then no copy took a frame in that launch" holds for a doubt. For a *loss* whose noting fails, only the copy that lost is closed; another copy took a frame, without a trace. The loss itself stays visible to the next start, so it takes one more loss to do harm. *Cure, tried in a copy:* a failed noting of a loss closes all copies, as in `NoteDoubt`, and sets `doubt`.

**Q6 (low). A copy that is damaged within** is reported and closed, and the other copies go on without a trace. The scan refuses while the damage lies there. To note it always has a price: with a torn own journal, a copy with an honest cut end does not open either.

**Q7 (low, place 3). Nobody is told to ask the others.** With the trace on the origin the first run refuses before it prints the `journal-witness` line, and only that line gives `--end` and `--origin-starts`. If another node has the whole frame, which is a write that the origin lost, nobody learns it. The answer opens no repair, but a person needs it to save the frame.

**Q5 (low, place 6). Texts that still promise more:**
- `--mark-lost`, after it succeeded: "Journals that this node begins from now on can be repaired, while the marked journal has not lost more", and the comment at the head of `repair_journal_mark.go`. The question before the mark is right.
- `repair_journal.go`: the plan's line "it is left out while it ends there" and the comment of `shorter`; `scan.go`: the comment of `Marked`.
- `journalStake`, the part "OPEN": it still describes the state before the turn, and names one of the ways only.
- `Checkpoints-W3-daemon-retention.md`: under "Refused", "unless that journal is marked" and "while it had this one"; under "Limits", "if a node ever lost a confirmed frame ... while it had this one". The rule refuses for every journal.

## The list of ways, and whether an owner can decide on it

The three ways are true but for Q2's sentence. They are not complete, and the first and second are worded for a developer. The first also says "no daemon saw the loss", which leaves out what a daemon saw and did not note. Missing are:

1. **An older build.** A daemon from before the notes (before 534fc9c0) saw the loss, reported it, took the frames back and noted nothing. I ran the build 529d5aad so and scanned its disk with 9957281b: clean. The parent spec says it under "All nodes need this program"; the list and the plan do not.
2. **The witness did not read the node's disk:** not mounted, replaced, emptied, or set back to a snapshot or to the copy on f2. Only the plan's check list has a part of it.
3. **What only a memory held** when all nodes failed. The plan says it, the list does not. It is no secured frame by the rule's word, but the write can have been acknowledged.
4. **A doubt that passes** (part of the second way): the next start "must see the doubt again" reads like a safeguard. It is the hole: if the store can be read then, nothing is noted for good.

*A way to close most of them at once, a task of its own:* ask for a sign that is there, not for one that is absent. A new data directory gets a birth file from a build that notes, before its first frame; only a disk with it and without a trace counts. Older builds, an unmounted dataset and a tree that is gone with everything in it would then refuse. A disk that a new daemon began again after a replacement, and a snapshot, would not.

## What the owner would have to accept, in writing

After Q1 to Q4 are cured:

1. If a node's disk loses data without its daemon noticing or managing to write that down, or later loses that record too, the repair can throw a write that was confirmed as safe out of the journal for good; only the half of it that is left is kept aside.
2. The same can happen if an older version of the program ever ran on that disk after a loss.
3. The same can happen if a disk was replaced, emptied, not mounted or set back to a snapshot when it was asked, and no program can tell; I check that by hand on every node before I confirm.
4. If all nodes fail at the same moment, a write that was acknowledged from memory alone can be the one that is thrown out.
5. A node that once noted a loss, a doubt or a mark takes part in no repair any more, and until it gets a new data directory, which is not built, the torn journals of all nodes stay and the disks are not trimmed.

## The six places

1. **Durable first?** In the receiver, yes, for the copy that lost: the power goes at each step of a start that sees the loss and takes the frame back; 972 places, 27 with the frame, each with the trace. `MarkLost`, `NoteLost` and `NoteDoubt` go through the same first step. No for other copies (Q2, Q6) and not at a daemon's open (Q1). By reading, two more losses are seen or can be seen and not noted, and stay visible to the scan: an own journal that is shorter than the closure checkpoint, and the copy of a node that left. Taking the explicit first `mkdirAll` and sync out of `noteAllNow` made no receiver test that I ran fail; the guard `TestRcl6ADoubtOnAnEmptyDisk` does.
2. **Can anything remove it?** No, by reading: every `Rename`, `Unlink`, `Rmdir` and `RemoveAll` in `internal` and `cmd` works in other trees or on names of its own; resync cleanup is bound to `replica-gated-v3` and the spool. `DirPreserver` of the emergency code moves a path that its caller gives, and no command calls it today: whoever wires it must not give it the journal root. What is left is a person, a snapshot and a new data directory. A new receiver over an old directory keeps it.
3. **The origin.** Q7. No other text is lost: what names the frame is said beside the trace if witnesses are given.
4. **`honest()`.** New rows, on a real file system: a link to an empty directory or to nothing, a directory without rights (as root and as another user), the tree of a later version, a stray frame in the tree, the tree under another name in the root: none counts. A *file* counts (Q4). The unmounted dataset is Q3.
5. **The turned-round tests.** I read the changes in `daemoncli`, `normalnode`, `receiver` and `tornwitness`. They ask enough. One is weaker than it looks: `TestRcl5cM1_TheNotesWereCutOff` looks for a wrong plan only if the witness shows a trace, so a scan that misses the trace passes it. `TestCl5AllRows` covers that: with a scan that overlooks the empty directory it fails. A plan that does not ask the origin for its trace fails four tests.
6. **`--mark-lost`.** Q5. That it opens nothing is the safe side; I agree.

## Runs

- golangci-lint 2.15.0 and shellcheck 0.11.0 were installed first. Quick set of 222cfa2e against abc0c263, 426 s: every step passes but those that hold my red tests, and only those are red.
- `-race` over all `TestRcl6*`: no data race.
- The cures of Q1, Q2 and Q4 were tried as overlays and are on no branch. Q3, Q5, Q6 and Q7 have no tried cure.
- Q1, Q3, Q4 and Q7 run the real daemons and commands in one process on real files. The losses and the unmounted dataset are made by removing and renaming files; the older build ran in its own worktree.
- Not run: btrfs, ZFS, a real unmount or full disk, the long histories, the guards with `HFS_CL5_OLD`, the full suite, today's `origin/main`. No lab host was contacted.

# Part 2: step 1 of the cures, cl5-l1 at 3d3295d9

**What:** a small check of commit 3d3295d9 (Q4, Q5 and the list), not a full review. 2026-12-25.
**Verdict: PASS with conditions.** Q4 and the list are met. Q5 is met in all that the program prints; four sentences in the specs are left. No cure lets a disk count that did not count before.
**Tests:** branch `cl5-review-6b-tests`, `internal/daemoncli/cl5_review_6b_test.go`: two guards, and `TestRcl6bR1_*`, which is a finding and red. No product code changed.

| Due with the merge | |
|---|---|
| Q4, a file is no healthy disk | **met** |
| Q4, nobody is told to move it away | **met in the program**; one spec line is left (T1) |
| Q4, each row on a real directory | **met** |
| Q5, texts that still promise a repair | **met in the program**; T2 is left in the spec |
| The list, complete and in the owner's words | **met**; the rule above it contradicts it (T3) |

## Conditions

| | What | Due |
|---|---|---|
| T1 | `Checkpoints-W3-daemon-retention.md`, "A noting that cannot be written": still "move what lies in the way out of the journal root, keep it, and start again", without the exception for `replica-lost-v3` itself. It is the advice that makes the false witness | with the merge |
| T2 | Same file, "An own journal that is short": a journal shorter than its mark "refuses, until it is marked again"; and "Two marked nodes are no witnesses for each other, so then no journal of theirs is repaired", as if one marked node were better off | with the merge |
| T3 | `Checkpoints-W3-noted-disks.md`: "The trace", and rows 1 and 6, say that the trace comes before any frame after a loss or in a doubt, and that no copy takes a frame if a noting fails. Case 2 of the list says the opposite, and it is right. A pointer to case 2 is enough until Q1, Q2 and Q6 are cured | with the merge |
| T4 | One sentence that Q7 is open | with the merge |
| R1 | The refusal names the entry that is in the way | with step 2 |

## What I looked at

**Q4.** In the place of the trace I put a fifo, a socket, a file without rights, a whole frame of a journal, a link to a real trace and a link to `origin-v3`. None counts, each refusal asks for the empty directory, and `--mark-lost` refuses with the same words and writes nothing. Then I did to the letter what the refusals of rows 5, 6 and 7 say: the disk counted at no step, for one row 7 also not after a start of the daemons. With the scan of before the cure, the author's row test, his receiver test and mine fail, so they hold it. The row test makes all seven rows, on a witness and on the origin.

**R1 (low), new with the cure.** The scan knows a link in the place of the trace by looking for the name in the text of the error. A link `replica-lost-v3-old` beside a real trace matches too: the refusal then says that `replica-lost-v3` "is no directory" and has the person move the real trace away and put an empty one there. The notes and a mark leave the disk's root, and the link is still in the way. The disk stays out of every repair, so nothing is lost by it. *Cure, not tried:* name the entry whose `fstatat` failed.

**The other new refusal,** a file with the name of another tree of the root, only refuses more. The mark in `TestCl5AllRows` was not valid before; that is put right.

**Q5.** The text after the mark, the question before it, the plan's line, `journalStake` and the comments that I named are right now, and so are "Refused" and "Limits" in the spec.

**The list.** Each open item of part 1:

| | Where |
|---|---|
| Q1, Q2, Q6, a doubt that passes | case 2 |
| Q3, a disk replaced, emptied or set back | case 4 |
| An older build | case 3. By reading, the builds since 534fc9c0 make the directory before they take a frame, so the border is right |
| What only a memory held | case 5 |
| The trace lost later | case 1 |
| Q7 | not in the list, which is right: nothing is cut there. But no other text says that it is open (T4) |

An owner can accept or refuse each case as it is worded, and the plan prints the same five. Two things that part 1 found by reading are not named in case 2 and belong to step 2: an own journal that is shorter than the closure checkpoint, and the copy of a node that left. Both leave no trace, and the scan refuses while their evidence is there.

**The tests of Q1, Q2, Q3, Q6 and Q7** pass now while the finding is open and fail once it is cured. That is honest, since each says OPEN and what to do then; step 2 must turn them round and not delete them.

## Runs

- golangci-lint 2.15.0 and shellcheck 0.11.0 were there. Quick set of 7ce70c5e (3d3295d9 with my two guards) against `origin/main` 2f85b5d5: PASS, 391 s; 3 tests skipped, since `HFS_CL5_OLD` names no binary. R1 was added after that, with lint and its own run.
- `-race` over `TestRcl6*` and `TestCl5EachRowOnARealDirectory`, before R1: pass, no data race.
- Not run: older builds, ZFS or btrfs, a real full disk or unmount, the full suite. No lab host was contacted.
