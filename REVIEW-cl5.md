**Part 5, cl5-l1 2cfe3723: PASS with conditions; it can be merged with P1 cured, and the repair stays for disposable data only** (fifth look, 2026-12-25; see [Part 5](#part-5-cl5-l1-2cfe3723))

**Part 4, cl5-l1 acc4d0da: PASS with conditions; N1 and N1s with the merge, N2 and N3 before non-disposable data** (fourth look, 2026-12-25; see [Part 4](#part-4-cl5-l1-acc4d0da))

**Part 3, cl5-l1 56af2482: PASS with conditions; M1a and M2 with the merge, M1b and M3 before non-disposable data** (third look, 2026-12-25; see [Part 3](#part-3-cl5-l1-56af2482))

Part 2: **5266d692: PASS with conditions; one sentence of spec (L1a) with the merge, the rest before non-disposable data** (second look, 2026-12-25; see [Part 2](#part-2-5266d692))

Part 1, for c7116983: **PASS with conditions: K1 and K4 before the merge** (independent review of cl5, journal-repair-rest c7116983 against main ba69f72f, 2026-12-25)

# Review of cl5: the rest of journal-repair-tail

**What:** the mark of a short own journal (C7), the refusal of what the emergency tools leave (C8), the status, the text on zeros.
**When to read:** before cl5 is merged, and before the repair is used on data that is not disposable.
**Sections:** conditions, findings, what held, rule text against code, runs; then part 2 with the same for the cure, part 3 for the cure of L1, part 4 for the cure of M1, and part 5 for the cures of N1 to N3.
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

# Part 2: 5266d692

**What:** second look at the author's cure (c5de41e7, 4cb40cf4, 5266d692), 2026-12-25. **Verdict: PASS with conditions**, none of which holds up the merge but one sentence of spec (L1a).
**Tests:** branch `cl5-review-2-tests`, 5e6b1cc8, made from 5266d692: `internal/daemoncli/cl5_review_2_test.go`. `TestRcl5bL<N>_*` are findings and red, the other `TestRcl5b*` are guards. No product code changed.

## Conditions of part 2

| | What | Due |
|---|---|---|
| L1a | The spec says that K1's loss is open where a daemon *noted* it and nobody marked the disk | with the merge of cl5 |
| L1b | A disk with the note of a loss is no witness for another node's journal of which it cannot prove that it is younger | before the repair is used on data that is not disposable |
| L2 | The mark asks first: a dry run and a `--confirm`, as the repair has, or the witness of the disk that has more | before the repair is used on data that is not disposable |
| L3 | The refusal of a disk with a damaged mark says what to do | before the repair is used on data that is not disposable |

## The findings of part 1

| | State |
|---|---|
| K1 | Settled for a marked disk, in every order that I tried (below). The same loss without a mark is L1 |
| K2, K3 | Settled. The printed command works for half of frame 5, half of frame 1, an empty directory and no directory, and the journal that begins after it is repaired |
| K4 | Settled. A reply filled by its text, and one filled by its lists: both fit. In the second the marks stay and what gave way is counted; the first can lose the marks, which is what the code says of itself |
| K5 | Settled |
| K6 | Settled, with a real binary of ba69f72f |
| K7 | Settled, the unreadable directory as a user that is not root |
| T | Settled |

One point of part 1 stays open, and the spec says so with its date: without an authority the status says nothing of the marks.

## L1 (high, older than cl5): the loss of K1, noted by a daemon

`TestRcl5bL1_ANotedLossThatTookAWholeCopy`. B had A's young journal up to frame 6, synced, so the write could be acknowledged. B's disk loses its last moment: the copy of A's journal with its directory, and frame 5 of its copy of C's journal, which B had confirmed.
Before B's daemon starts, the repair refuses, rightly: "up to frame 4, and confirmed it up to frame 5". Then B's daemon starts, sees that loss and notes every journal *that it has*. A's is not among them. It comes again, frames 1 to 5, without a note.
The repair on A now sets frame 6 aside. **A secured write is cut**, and nobody did anything but start the daemons.

- It is no regression: the same steps give the same plan on main ba69f72f. So it does not hold up cl5, and it needs a torn end on A and the loss on B at once.
- The argument of the cure holds here word for word: nothing on the disk tells a journal that began after the loss from a copy that was made again. The spec still says "A journal that begins after the loss has none, so one loss does not stop every later repair", and its Limits name the missing note, but not that a repair then cuts the frame.
- The safe rule is the one of the mark: a disk with any note is no witness for another node's journal. The price is that one noted loss ends those repairs for good. A record in the note of what the other disks held then would make it smaller.

## L2 (medium): one command, without a question, ends a node's word for good

`TestRcl5bL2_AMarkOfAWholeJournal`. `--mark-lost` takes a journal that is whole and that no other disk has more of. It cannot see that, and says only "an operator says that another disk has more of it". Part 1 named it as small. Since the cure of K1 it costs more: no journal of any other node is repaired again, and nothing takes a mark back.
`--ends-at 0 --stream NAME` goes further: by reading, it takes a name of this node and volume that never was a journal. The loss is of repairs, never of frames.

## L3 (low): a damaged mark is a dead end without a word

A mark that is half, empty, zeros, twice, of a later format or not readable makes the disk unreadable, for a witness and for the mark itself: "no whole mark of this journal". That is the safe side. But the refusal names only the file, and making the mark again is refused with the same words. The writer publishes the mark whole, so it takes a damaged disk to get there.

## What held

- **Random histories** (`TestRcl5bRandomHistories`): 32 histories, 341 steps: starts, losses, marks, sessions between some of the nodes, repairs, on one node or on several, also two nodes marked at different times. Marks (54) and repairs (35) were cut off at one of their changes, with the last new file empty, and losses took the notes and marks with them. After each step every cut end was asked for a plan. Of 147 plans none was for a frame that another node had synced or a client was told; 38 were on a marked node, for its own later journals.
  With the rule of c7116983 put back the same histories find K1, also behind a cut mark: `start, cut repair, loss B, cut mark B, mark B, catch up`.
  The cuts are of the names, not of bytes that were not synced; for those I rely on the author's and the older sweeps in `receiver` and `segment`.
- **Damaged marks:** nine forms, none makes B a witness. If only the mark is gone and the notes stay, B is short again and the mark can be made again.
- **Older binaries** on the disks of K1: ba69f72f on A, on B and on both, c7116983 on A and on B. All refuse. c7116983 on both still has K1; it was never merged.
- **Right repairs:** the marked node's own later journals are repaired. Every journal of the *other* nodes is refused from the mark on, for good, and the refusal says that there is no way out. That is a hard price and an honest one: the torn journal stays as it is and no frame is lost.

## Runs of part 2

ext4 as root, btrfs as a user that is not root, and `-race` (there one of the four parts of the histories): the same result, no data race. The merged tests of part 1 pass as that user on btrfs. golangci-lint 2.16.0.

Quick set of 5e6b1cc8 against ba69f72f, 427 s: all pass but the two red tests L1 and L2.
The changed tests of `internal/daemoncli` took 259 s of the 280 s that the set gives them, some 60 s of it `TestRcl5bRandomHistories`. Whoever merges these tests lowers its number of histories (`rcl5Histories(t, part, 8)`) if that gets too close; the old rule must still turn it red then.

# Part 3: cl5-l1, 56af2482

**What:** third look, at the cure of L1 to L3, from b5e1dd4c, 2026-12-25. **Verdict: PASS with conditions.** L1 as it was found is cured, and the branch is safer than what it is merged into in every case that I tried. But the proof can be false (M1), and then a secured frame is still cut.
**Tests:** branch `cl5-review-3-tests`, 14639c78, from 56af2482: `internal/daemoncli/cl5_review_3_test.go`. `TestRcl5cM<N>_*` are findings and red, the other `TestRcl5c*` are guards. No product code changed.

## Conditions of part 3

| | What | Due |
|---|---|---|
| M1a | The spec does not say that L1 is closed while M1 is open: "That is closed by the rule above" and "a note is written for every journal" are not true of notes that were cut off. The warning "OPEN" in the plan stays | with the merge of cl5-l1 |
| M2 | A disk without a note is not said to have noted a loss | with the merge of cl5-l1 |
| M1b | The proof rests on something that says that the notes are complete. Without it, as on every data directory of today, there is no proof | before the repair is used on data that is not disposable |
| M3 | The way out of a damaged mark holds for a journal that is gone whole | before the repair is used on data that is not disposable |

## M1 (high): a journal without a note is taken for a young one, and it can be an old one whose note is missing

The proof: a frame of A's copy names a journal of B that has no note, so that journal began after the loss. It takes the *absence* of a file as evidence. `noteAll` writes the notes one by one, B's own journals **last**, and nothing says how many there should be.

- **Notes that were cut off** (`TestRcl5cM1_TheNotesWereCutOff`, with the daemon's own `noteAll`). B had synced frame 6 of A's journal, whose frame 2 names B's journal of that time. B's disk loses that copy with its directory. B's daemon cannot read its closure store and notes all journals in doubt (`NoteDoubt`). It is killed between two notes, or one of them fails. The next start reads the store, sees no loss and writes no more notes. A's journal comes again. The plan prints that B's old journal "began after that", and **frame 6 is set aside**.
  The power cut was tried at each of the 41 changes that the notes make; at 20 of them the disk has notes and the proof is false.
  After a loss that a *checkpoint* shows this cannot happen: the short copy takes no frame before all notes are there, so the next start finds the loss again and goes on. The histories below went through that.
- **One note is gone** (`TestRcl5cM1_OneNoteIsGone`). Three notes are there and say that B lost data; the one of B's own old journal is not. The same plan. It takes a second loss that hits this file and leaves no other trace. The notes are then among the youngest files on the disk.

By reading, b5e1dd4c makes the same plan of these disks, so it is no regression. What is new is that the plan says it has a proof.

*A cure that I would accept:* `noteAll` writes one more file, last, that names the own journals which it noted. The proof wants that file whole, and a journal that is not in it. Notes of today's builds have no such file, so they prove nothing and the disk is refused.

## M2 (low): "it noted a loss (0 journals)"

`TestRcl5cM2_*`. The scan looks for the proof also on a disk without a note, and the plan prints what it finds: "it noted a loss (0 journals); frame 2 of its copy names its own journal …, which began after that". Frames of daemons name such journals all the time, so the ordinary plan of a cluster that lost nothing says this.

## M3 (low): L3's way out, for a journal that is gone whole

`TestRcl5cM3_*`. The refusal prints `--mark-lost JOURNAL --ends-at N`, "with the journal's last whole frame". That is 0 here, and the command then wants `--stream NAME`, which the refusal does not print. Once the damaged mark is moved away, the repair's own refusal prints the whole command, so nobody is locked out.
By a run as a user that is not root: a mark whose *file* cannot be read gives the system's error with the file's name, and not the advice.

## The findings of part 2

| | State |
|---|---|
| L1 | The case that was found is cured, in all orders that I tried. What is left of it is M1 |
| L2 | Settled. The mark asks, writes nothing, and the command that it prints works |
| L3 | Settled for half a mark, an empty one and one of a later format, to the letter; else M3 |

## What held

- **Random histories** (`TestRcl5cNotedHistories`): 32 histories, 287 steps, three nodes, losses on one node or on two at different times, once or more often; whole notes, notes that were cut off, notes that failed while other copies went on; copies that came back before the notes; marks, repairs cut off; frames that name an old or a new journal of the others. 113 plans, 24 of them on the word of a disk that noted a loss. None was for a frame that another node had synced or a client was told.
  With the old rule put back they find L1: `start, loss B, catch up`. With a proof that does not look at the notes they find the same.
  Every loss in them leaves the trace that a daemon sees. A loss without any trace stays uncovered, as the spec says; it is the larger limit of the command.
- **Torn notes:** empty, zeros, only the temporary file: each counts. A directory of notes that cannot be read makes the disk unreadable.
- **Older builds:** real binaries of af8560b3 (main) and b5e1dd4c. Their witness is refused for its format, and they refuse the new one. The code that writes a daemon's notes is the same in all three, so their notes count as today's do, with M1.
- **Clocks:** no time goes into the proof. The rule compares names and notes alone.
- **Right repairs, with the real daemons:** a cluster that lost nothing repairs on each node; two nodes that are new and have no copy are witnesses as before. After a noted loss of B, B's own later journals are repaired, and A's are too **once A wrote a `NormalFrontier` about B's new journal**. So daemons do write the proof, which the spec has as not shown. It came after 0 to 6 more frames of B. In one round of an earlier run it did not come within 20 s and 40 frames, and I did not look for the reason; the journal is refused then, which is safe. By reading, a journal that A had open at B's loss can prove itself the same way later.

## Runs of part 3

- ext4 as root, btrfs as a user that is not root, and `-race` (there one of the four parts of the histories): the same results, no data race. The numbers of the histories are of the long run, `HFS_CL5_LONG=1`; by default each part has three histories instead of eight, and still finds L1 with the old rule.
- The packages that use a changed package only in their tests, once and without `-race`: `replication/receiver` (234 s), `replication/sequencer` (434 s) and `retention` (44 s) pass. `normalnode` reached my limit of 1700 s, beside other runs, at test 1114 of 1117, with no failure up to there; the last four and the six that run in parallel then passed on their own.
- Quick set against af8560b3, twice (3154fca4 and 14639c78): **red, by time**. All steps pass but "changed tests internal/daemoncli", which was stopped at its 280 s. The same tests alone on the machine take 205 s, and only the four tests of M1 to M3 are red.
  Of these 205 s, `TestCl5K1AllOrders` takes 98 s and `TestCl5L1AllOrders` 70 s, and mine some 19 s. So the branch itself is close to the limit on a busy machine. I would make those two smaller in the quick set before the merge; that is advice, not a condition.

# Part 4: cl5-l1, acc4d0da

**What:** fourth look, at the cure of M1 to M3: everything from 56af2482 to acc4d0da, 2026-12-25. **Verdict: PASS with conditions.** The list of the noted own journals is the right cure, and it holds against a single power cut during a noting. But a second loss followed by a cut (N1), and a doubt that could not be noted (N2), still give a false proof. With N1 a secured frame was cut with the real tools.
**Tests:** branch `cl5-review-4-tests`, from acc4d0da: `internal/replication/receiver/cl5_review_4_test.go` and `internal/daemoncli/cl5_review_4_test.go`. `TestRcl5dN<N>_*` are findings and red, the other `TestRcl5d*` are guards. No product code changed.

## Conditions of part 4

| | What | Due |
|---|---|---|
| N1 | A noting writes first the own journals that the list does *not* name, then those that it names, then the copies | with the merge of cl5-l1 |
| N1s | The spec: "A power cut from the first change of (1) to the end of (3) leaves a noted own journal that the file lacks, or no file" is not true today. It is once N1 is cured, except for N2, which it has to name. "OPEN" stays in the plan and in the spec | with the merge of cl5-l1 |
| N2 | After a doubt that could not be noted whole, no new copy takes a frame in that launch either | before the repair is used on data that is not disposable |
| N3 | Scan, start and mark have one rule for what is an own journal | before the repair is used on data that is not disposable |

## N1 (high): the noting destroys the sign of the loss before it has replaced it

`TestRcl5dN1_TheSignOfALossIsWrittenOver`, `TestRcl5dN1_ASecuredFrameIsSetAside`. It answers place 2, and it is a state that place 1 does not name.

1. B's noting is whole: the list names its journal 62. Journal 63 begins later and has no note. A's frame 2 names 63. B syncs A's frame 6.
2. B's disk loses A's copy and the note of 62. The scan sees it: "names journal 62, and the note of that journal is gone". No proof. Right.
3. B starts. `finishNoting` runs `noteAll`, which takes the own journals by name. It writes the note of 62 again, and **now the disk looks whole**. The power goes before the note of 63.
4. The next start sees a whole noting and does nothing. 63 is older than the loss and has no note, so it proves, for good.

189 of 633 places of the cut (all steps of a start, three kinds of loss) leave the false proof, and the next start leaves all 189. With the mark in place of the start: 189 of 1305. With the commands and files on a real disk: 10 of 48 places, and after `--confirm` **half of frame 6 is gone from A's journal, although B had synced the whole frame**. The plan says that 63 "began after that".
Journal names are random, so with one noted and one later journal it happens in about half of the orders. It is no regression: 56af2482 makes the false proof in step 2 already.

*Cure, tried in a copy:* sort the own journals that are not in the list before the ones that are. The note of 63 then comes first, and as long as the list lacks it the disk is not whole. All N1 tests and the author's `TestNotedOwn*` pass with it.

## N2 (medium): a doubt of which only a new copy has a note

`TestRcl5dN2_ADoubtThatOnlyANewCopyNoted`. The list is whole from before. The closure store cannot be read, and the first note cannot be written, as on a full disk. `NoteDoubt` closes the open copies, but the daemon goes on. When there is room again, a copy that it makes new writes its own note alone (`noteOpened`). So something of the doubt is durable, the list is whole, and journal 63, older than the doubt, proves, also after the next start. The new copy itself is safe, since it has a note; the word about every *other* copy is not.
The spec has the case as "still open (four faults at once)", but not that it gives a false proof. By reading, a build before the list that notes on such a disk and is killed after the copies leaves the same state.
*Cure, tried in a copy:* `noteOpened` calls `noteAll` while there is a doubt, and the copy takes no frame if that fails.

## N3 (low): an own tree with the journals of another node

`TestRcl5dN3_TheOwnTreeOfAnotherNode`, place 3. The scan takes every origin below `origin-v3` as own, the receiver only its configured node. After a whole noting and three starts the scan still says "the noting was cut off", and the refusal says that a start ends that. It fails closed when the noting ends. By reading it does not when it is cut: the receiver notes the stranger's journals *behind* the copies, so a list from before can look whole. I found no way there but a new identity on a kept journal root. *Cure:* the receiver takes the origins of the own tree as own too, as `MarkLost` does.

## The four places

1. **The gap that stays. It may stay, also for data that is not disposable, but it is not the only state.** N1 and N2 are two more. The gap itself is the same as a loss that left no trace: a disk without any note gives the same plan after it, so the list makes nothing worse. No file can close it, since the doubt comes before the first write. It is also longer than a power cut: a noting that *fails* at its first change is forgotten by the next start (`TestRcl5dTheGapThatStays`). Whoever lets the repair onto other data accepts losses without a trace as a whole, and the spec should name this one there.
2. **`finishNoting`.** N1. An own journal of which an empty directory survived gets no note and cannot prove, since the scan wants a file of it (`TestRcl5dEmptyDirectories`). The empty directory of a note counts as the note on both sides, which refuses.
3. **Own by the tree or by the node.** N3.
4. **`MarkLost`.** Taking the node from the own tree holds. The command checks that the journal is of the configured node; if the own tree is gone, nothing on the disk can prove until a daemon begins a journal. It has N1, as above, up to the mark itself; a marked disk is no witness.

## M1 to M3, and the author's changes to tests

- M1 as found is cured: notes cut off, one note gone, and every data directory of today. M2 and M3 are settled.
- `TestRcl5cTornNotes` as a list asks the same three things. The map was my mistake.
- `TestRcl5cOlderBuilds` may take the refusal of the old build: nobody takes B's word, which is what I asked. That an old witness is refused for its format is then no longer seen there; `TestRway1WitnessOfTheOlderFormat` has it, with 6. I did not run it with old binaries again.
- The all-orders tests cover the same orders. Run at 14639c78 and at acc4d0da, all four walks have 360 orders each and the same numbers of states (253, 349, 187, 206), plans by node and refusals.

## What held

- **Random histories of one disk** (`TestRcl5dHistories`): starts, doubts, naming frames, the loss of a note or of the list, cuts at any step of the receiver. With the cures of N1 and N2: 1000 histories, 4739 looks with a proof, 4183 with a noting that is not whole, 6028 cuts, no journal that was older than a shown loss proved. Without them the default 80 histories find N1.

## Runs of part 4

- Tests: 26a25f53. `HFS_CL5_LONG=1` gives the 1000 histories. The cures were tried as an overlay of `lostnote.go` and are not on any branch.
- Quick set against main, golangci-lint 2.15.0: every step passes but the three that hold my red tests (package `receiver` 236 s, its changed tests, changed tests of `daemoncli` 170 s). In them only `TestRcl5dN1` to `N3` and the histories, which find N1, are red. So `daemoncli` is back within its 280 s. `receiver` with my tests is near that limit.
- `-race`, the receiver tests with both cures: no data race; only N3 is red.
- Not run: btrfs, a user that is not root, the packages that use a changed package only in their tests, a real daemon with a store that cannot be read (N2 is shown in the receiver).

# Part 5: cl5-l1, 2cfe3723

**What:** fifth look, short, at the cures of N1 to N3: 26a25f53 to 2cfe3723, 2026-12-25. **Verdict: PASS with conditions.** N1, N1s, N2 and N3 are cured. **Does the repair keep every acknowledged write in every history? No**: not after a second loss that takes all the notes and leaves the list (P1), nor, as the spec says, after a loss that left no trace. P1 is no regression; it was there in acc4d0da and I missed it.
**Tests:** branch `cl5-review-5-tests`, from 2cfe3723: `cl5_review_5_test.go` in `internal/replication/receiver`, `internal/daemoncli` and `internal/normalnode`. `TestRcl5eP<N>_*` are findings and red, the other `TestRcl5e*` are guards. No product code changed.

## Conditions of part 5

| | What | Due |
|---|---|---|
| P1 | The list alone, whole or not, counts for the scan as a noting: such a disk has to prove, and with its notes gone it cannot | with the merge of cl5-l1 |
| P2 | A noting that cannot be written says what a person can do, at the doubt, at the copy and at the start | before the repair is used on data that is not disposable |
| P3 | Only a frontier with a durable frame counts as naming a journal | before the repair is used on data that is not disposable |

**The ban on `journal-repair-tail` for data that is not disposable stays after the merge.** It can go when P1 to P3 are cured and looked at, *and* the owner has accepted in writing that a loss without a trace can cost a secured frame: a disk that lost a whole copy and shows nothing of it, and a doubt that could not be noted at all. No file on the disks can close that. "OPEN" stays in the plan until then.

## P1 (high): all notes are gone, the list is there, and the scan says that nothing was lost

`TestRcl5eP1_*`. The list names journal 62. If the note of 62 alone is gone, the scan says that the noting is not whole. If *all* notes are gone it says nothing: `younger` returns at "no note" before it looks at the list, and `notedWitness` asks for a proof only if there is a note. So more loss makes a cleaner witness. B had synced frame 6 of A's journal; with the real commands the plan is made without a word of a loss, and after `--confirm` **the end of frame 6 is gone from A's journal**.
It takes a loss that hits all notes and spares the list, before the next start; that start sees it and notes everything. *Cure, tried in a copy:* a list, whole or damaged, counts like a note, in `younger` and in `notedWitness`. The witness then needs a new format, since a silent one of format 7 would read as healthy.

## P2 (low): a note that can never be written

`TestRcl5eP2_*`, place 2. A plain file lies where the directory of a note belongs (a file system that is read-only below `replica-lost-v3` does the same, by reading). In a doubt no copy of any journal takes a frame, old or new. Since N2's cure new copies are blocked too, which is right. If anything of the noting is on the disk, every later start fails too (`ErrNotingUnfinished`) and the node opens no copy at all.
The errors name the path, but only a damaged *list* says what to do. The spec promises it for both. The way out is to stop the node, to move that file out of the journal root and keep it, or to make room, and to start again. A failure that passes, such as a full disk, needs nothing: the next new copy or the next start repeats the noting.

## P3 (low): a journal is named before its first frame

`TestRcl5eP3_*`. The spec says "nobody can name it before it began". But a node that holds nothing of a journal confirms it up to 0 (`Need`), and that frontier names it. If B's disk then loses a copy while the daemon runs, and the *same* launch opens a new round in doubt, the noting passes B's present journal over, since it has no file, and the frontier 0 proves later. Across a restart it cannot happen: a journal without a file dies with its launch. *Cure, tried in a copy:* the scan passes over frontiers with `Durable` 0.

With both cures all tests of cl5 in `daemoncli` and of `tornwitness` pass, and in the receiver only P2 stays red.

## The four places

1. **N1's order without a list.** Holds. With no list every own journal is unlisted, and until the new list is written, last, there is no proof by its absence. With half a list a start refuses and changes nothing; after the file is moved away, as the text says, cuts at 2898 places leave no false proof (`TestRcl5eTheListIsMissingOrHalf`).
2. **N2.** Holds: 1026 places where the repeated noting is cut, no false proof, and no frame of the new copy before the note of the older journal. The state that lasts is P2. **A real daemon can come into N2's state**: with the code that it runs at the open of a round, an unreadable closure store and a quota that is full at the first note, it reports both and goes on, and a new copy comes later in the same round. With acc4d0da's `lostnote.go` that leaves the false state, with 2cfe3723's it does not (`TestRcl5eTheStateOfN2InADaemon`). The faults were injected; I did not run a whole daemon process into it.
3. **N3.** Holds. 864 states of a stranger's journals (own tree, copy, notes, list; a node of the cluster or an unknown one), each with a start and with the mark: scan and receiver agree each time, and every own journal with a frame has a note after it.
4. **The guards for older builds.** They still fail when they should. I built two false builds from 2cfe3723. One believes every witness: both guards fail. One hides notes and mark in its witness of today's format: `TestRcl5cOlderBuilds` fails. `TestRcl5bOlderBinaries` passes with it, rightly: there the short journal of B refuses the plan without B's word. A refusal that names the list gives no witness, so taking it is right. `TestRcl5K6_*` sees only the first binary of the list, so the oldest has to come first.

## Runs of part 5

- Tests: e50ba4ba. `HFS_CL5_LONG=1` gives both sweeps of place 1. The cures of P1 and P3 were tried as an overlay and are on no branch.
- **`-race`, no data race:** the tests of `daemoncli` that start daemons for the repair, the marks and the losses (63 pass, only P1 red), those of `normalnode` on copies, catch-up, losses and the unreadable store (84 pass), and the whole package `receiver` with `-short` (only P1 to P3 red). `TestCl5K1AllOrders` was not among them.
- The long histories of parts 2 and 3 at 2cfe3723, without `-race`: 113 plans in the noted ones, 24 on the word of a noted disk, none wrong.
- Quick set against main at 4fe8c0ba, golangci-lint 2.15.0: only P1 to P3 are red. The package `receiver` took 277 s of its 280 s; I then moved one of my sweeps to the long run and did not repeat the quick set. The author's branch alone was not timed.
- Not run: btrfs, a user that is not root, the real older binaries, the packages that use a changed package only in their tests.
