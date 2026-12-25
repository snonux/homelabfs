**PASS with conditions: K1 and K4 before the merge** (independent review of cl5, journal-repair-rest c7116983 against main ba69f72f, 2026-12-25)

# Review of cl5: the rest of journal-repair-tail

**What:** the mark of a short own journal (C7), the refusal of what the emergency tools leave (C8), the status, the text on zeros.
**When to read:** before cl5 is merged, and before the repair is used on data that is not disposable.
**Sections:** conditions, findings, what held, rule text against code, runs.
**Tests:** branch `cl5-review-1-tests`, 03662cff, `internal/daemoncli/cl5_review_test.go`. `TestRcl5K<N>_*` are findings and red until settled, the other `TestRcl5*` are guards. No product code changed.

A is daemon 0, B 1, C 2. The *mark* is `--mark-lost JOURNAL --ends-at N`, a *note* is `replica-lost-v3/<stream>/lost`.

## Conditions

| | What | Due |
|---|---|---|
| K1 | A copy that a marked node makes again after the mark, of a journal that began before it, does not count as a clean witness | before the merge |
| K4 | The status calls `FitLag` after it added the marks | before the merge |
| K2, K3 | A way out, or a refusal that says there is none, for a short journal that is also torn and for one that is gone whole | before the repair is used on data that is not disposable |
| K5 | A mark on the disk counts, also if the journal has more frames now | with K2 |
| K6 | The witness format goes to 5 | before an emergency tool is wired into a command |
| K7 | The status leaves `tmp-*` out, goes on behind a directory that it cannot read, and checks which journal a mark names | before an operator or a monitor relies on the list |
| T | The three sentences below | with the merge |

## Findings

**K1. High: following the refusals sets a frame aside that another node had synced (tried).** `TestRcl5K1_*`:

1. B has A's journal up to frame 6, synced. With A's memory that acknowledges the write. No checkpoint names the journal yet.
2. A power cut hits A and B. A keeps half of frame 6. B's disk loses its last moment: frame 5 of an own journal, and the copy of A's journal with its directory.
3. The repair of A's journal refuses because B is short, and prints the mark. **Before cl5 it ended here, for good.**
4. The mark on B is made as printed. B's copy is not there, so no note is written for it. The repair refuses: "Replication has to run again first".
5. Replication runs. A sends its whole frames, so B has 1 to 5 again, without a note.
6. The repair makes the plan, `--confirm` takes it, and **frame 6 is moved into the evidence**.

The spec has the gap as a limit ("a copy that is gone with its directory ... has no note") and says next to it "A journal that begins later has no note and can be repaired". The code does not ask whether a journal began later; it asks only whether there is a
note. The short journal was the one trace of the fault, and the mark takes it away. The bytes are kept as evidence, so they are not destroyed, but the repaired journal no longer has the write. The same goes, by reading, for a journal that A still writes while B is marked.
*Cure, not tried:* the mark leaves a doubt behind, as `NoteDoubt` does: on a node with a mark each copy that is made new gets a note, unless its journal is known to have begun after the mark. It has to hold for later rounds too, since A can be
down in the first. Until then "Replication has to run again first" may not be printed as the way on.

**K2. Medium: short and torn has no way out (tried).** B's disk lost the second half of frame 5 and A has it whole. The refusal prints the mark. The mark refuses: "a cut end, which the repair itself looks at". The repair refuses, since A has the frame. So no journal of B is
repaired and B is no witness: finding 9 again, for half a frame in place of a whole one. Nothing is lost by it. `TestRcl5K2_*`.

**K3. Medium: a journal that is gone whole (tried).** After a rollback to a snapshot from before the journal began, the refusal prints `--ends-at 0`. The flags refuse that as if it were not given, and the command wants a journal that is on the disk. Same
end as K2. If 0 is let in, K1 weighs more, since such a disk lost whole copies too. `TestRcl5K3_*`.

**K4. Medium: a full reply is refused whole because of the marks (tried).** `markedLag` is the outermost hook and does not call `FitLag`, whose comment asks for just that. If the reply already fills the frame, the count of the marks left out makes it too long, and the operator gets
"replication lag exceeds admin bound" and nothing else. That is a node in trouble, the one that has marks. `TestRcl5K4_*`.

**K5. Low: a frame that is put back hides the mark (tried).** B is marked at 4 and somebody copies frame 5 back, against step 1 of the text. `shorter` then no longer calls B marked, and B counts as a clean witness for a journal of which it has no copy. `TestRcl5K5_*`.

**K6. Low today: a witness of an older binary hides what an emergency tool left (tried).** A binary of ba69f72f made the witness of a disk with a resynced copy. It has format 4 and no word of it, and this build made the plan. The comment on `witnessFormat` names this very case. For the marks
no new format is needed, as the text says: an older reader refuses the unknown field. `TestRcl5K6_*`; `HFS_CL5_OLD` names the older binary, and without it the field is taken out.

**K7. Low: the status says less, or more, than is true (tried).**

- One directory that cannot be read ends the walk: 0 of 6 marks shown, and none counted as left out. `marked_journals_unread` does name the directory. As a user that is not root.
- While a note is written its `tmp-*` file counts too. In a tight loop of writes about half of the replies had one journal twice, and 3 % said that a file "is no note", since it was renamed in between. What a cut write left stays in the list for good.
- A `short` file that names another journal than its directory is shown as this journal's mark. The command calls that disk unreadable.
- By reading: without an installed authority the hook fails, and the status says nothing of the marks.

## What held

| Attack | Result |
|---|---|
| A wrong N, the journal of another node, a running node | Refused, nothing written |
| The mark on another, whole journal of B | The short journal still refuses. The cost: all journals on the disk have a note for good, from one command without a dry run |
| Frames lost behind the mark | "It lost more since". The printed second mark works, writes the new notes first and replaces the old mark |
| A mark cut by a power-off | The author's sweep cuts at every step and checks both halves of the claim. I read it, ran it with `-race` and did not write my own |
| A and B both short, each the other's witness | Each needs its mark. Journals that began before stay refused, later ones are repaired in both directions |
| A marked witness whose copy is torn at the frame in question | A finding, as before (read) |
| A torn journal that begins after the mark | Repaired; its frames count like those of any other |
| The real `InstallResync` and `QuarantineOriginSuffix` | Seen: a copy resynced behind frame 3, whole frames set aside at the origin and at a witness, and the same cut off between two frames |
| Links: `replica-lost-v3`, the mark, `divergent-evidence` | Nothing read or written outside. The commands refuse, and the status says what it did not read |
| An older reader | It refuses a witness with a mark |

## Rule text against code (T)

1. "A journal that begins later has no note and can be repaired": true, but the reverse is not. A journal without a note need not have begun later (K1).
2. "Nothing ends that for such a disk": a later trim does. `CompactAnchors` unlinks the anchors below a RELEASE anchor, the RESYNC one too, and the scan then sees a trimmed copy (read).
3. "The way out is a mark, which the refusal prints": not for K2 and K3.

Two small things in the code: the comment of `cutJournal` now stands on the constant `zerosStay`, and `DecodeShortMark` "reads a file of Encode and nothing else" but takes what follows it. The rest of the text agrees with the code. The refusal of zeros and its reason are as decided.

## Runs

The author's `TestCl5*` and mine, each on ext4, on btrfs, as a user that is not root, and with `-race`: the author's all pass, mine have the same result everywhere, and there was no data race. The tests of `tornwitness`, the lag tests of `admin` and `TestMarkLost*` pass with `-race`.
Quick set on 03662cff against ba69f72f, so with the author's changes: 412 s, all passes, lint with 2.16.0 too, but the eight red tests of K1 to K7. A ninth, `TestRcl5K7_OneUnreadableDirectory`, is left out for root and red for another user.
golangci-lint 2.16.0 names one line in `internal/daemoncli`, `supervise_refuse.go:134` (errcheck). This branch does not touch it. No full suite, no lab host.
