# PASS with conditions: review of way 1, the origin sends from a torn journal

> **What:** independent review of `9d5-lost-way1` at `15b4ce68`: `SharedJournals.Torn`, the durable note of a loss, witness
> format 3, and P1 to P7 in the text. **When:** before the merge, and before `journal-repair-tail` is used on data that
> matters. **Sections:** Verdict, Findings, The points, Mutants, Not checked, Tests; then the second look at `77967f70`
> (PASS with conditions, findings 5 to 8); then the last look at `1f737d05` (PASS with conditions, finding 9).

## Verdict

**PASS** for the merge: way 1 itself is right. The torn journal is only read, its cut end stays, the loss ends only with
the confirmed hash, and for the journal in question the note does what P3 asked.

**Conditions:**

| | What | When |
|---|---|---|
| C1 | Finding 1: a loss in another journal of the same disk must count too | before the repair is used on data that is not disposable. It is as old as the repair and this change does not make it worse, so it does not stop this merge |
| C2 | Finding 2: a checkpoint store that cannot be read at the open | together with C1, the same place in the code |
| C3 | Findings 3 and 4: three sentences in the spec | with this merge |

A is the sequencer, B the origin of the torn journal, C the third node. "Frame 6" is B's cut frame, whose write may
be acknowledged: that needs only B's synced frame and A's memory.

## Findings

### 1. High for the repair, older than this change: a loss in another journal does not count (tried)

The spec leaves this open. It is not safe. `TestRway1LossInAnotherJournal`:

1. B's and C's earlier journals have 5 frames, and A confirmed all of them. B writes frame 6; A has it too, but no
   checkpoint names it yet. The write is acknowledged. C does not have it yet.
2. A power cut takes synced bytes from two disks: B keeps half of 6. A loses the end of two copies, frame 6 of B's
   journal and frame 5 of C's.
3. A starts, sees that C's frame 5 is gone, writes the note for C's journal, and gets the frame back.
4. A's witness for B's journal: "up to frame 5", which is all that A confirmed, and no note. The plan is made, it is
   confirmed, and **frame 6 is set aside**. A's disk has a durable note that it lost data in the same moment.

It is the same double fault as in P3. In P3 A happened to lose a confirmed frame of the same journal too. The last
frame, not yet confirmed, is just the one that matters, and for it only the loss next to it can speak.

The plan is also made before step 3, when no daemon has seen the loss: the repair compares what A confirmed with what
A has only for B's journal.

*Cure, first half, tried and taken back:* when the open of the copies finds a loss in one, it writes the note for **every**
copy that the disk has at that moment. Then the repair refuses in my test, and the other tests of way 1, of the repair and
of my earlier reviews in `daemoncli` still pass. It needs no new format.
*Second half, not tried:* the witness also says if any copy on its disk ends before what this node confirmed of it.

*The price is small.* A note on a whole journal costs nothing: only a torn one asks for it. Journals that begin later have
none. To refuse for any note on the disk, whatever the journal, would be simpler, but then one loss would stop every later repair for ever.
A copy whose directory is gone and of which nothing was confirmed gets no note either way. That is the known limit of a
node that has no word at all.

### 2. Low: the store cannot be read at the open, and the loss leaves no note (tried)

`TestRway1StoreUnreadableAtTheOpen`. Only A's closure checkpoint shows that a covered frame is gone; the read of the
store fails once, as the round opens. `noteLost` drops that error, the copy takes the frame again, no note is written, and the next
start finds everything whole. A's witness is clean from then on. With a store that can be read, the note is there.

It needs one more fault than finding 1: A's own journal must have lost its checkpoints about that frame, and nobody else
may have a copy of them, or the repair refuses for that. While the store stays unreadable, the witness refuses as well.
If the last frame is cut and not gone, the copy stays closed, which is right.

*Cure:* an unreadable store counts as a possible loss, with the notes of finding 1. Or the copies take no frame until the
store was read once.

### 3. Low, text: a node with the older program leaves no note (read)

If B runs the new program and A still the older one, B sends its whole frames, A takes them, and nothing is noted. After A's update its
witness has format 3 and is clean: the case P3 again. Neither side checks the other's version. *Must say:*
replication stands still on all nodes until every one of them has the new program. Nothing runs that way today.

### 4. Low, text: two places in `Checkpoints-W3-daemon-retention.md`

- The new item in the list "Refused" was put into the middle of another one. "A last frame that is itself cut excepted"
  belongs to "a file that cannot be read, decoded or placed", and now stands behind the note of a loss.
- "Limits" names the frame that is put back by hand, but an operator is not told to leave it. *Must say,* where the steps
  of the repair are: never copy files into `normal-journal`, from a snapshot either.

## The points

**A frame put back by hand before a daemon saw the loss.** Yes, frame 6 is then set aside (`TestRway1PutBackByHand`). Before the
frame is back the repair refuses. No program can see it afterwards. It takes two disk faults and a wrong hand, so a
sentence is enough: finding 4.

**A store that cannot be read at the open.** Finding 2.

**A torn note.** Safe. The file's name counts and not its bytes, and an unfinished one counts too. No frame comes back before the
note is durable, so a directory without a file means that the frames are still missing, and then the repair refuses for that.

**A note that is lost with the disk** (`TestRway1NoteGoesWithTheDisk`). A's journal root set back to a snapshot from before
the note, or empty, and then filled again by way 1: the repair refuses both times. The note is gone, but others have more of A's own journals than A.
That holds if A's journals had reached one of them. Without that nobody knows anything about A, as before.

**A note that a snapshot copies.** A snapshot of the whole root that has the frame back also has the note, since the note
was synced first. On another node's disk the note would only refuse more.

**The scope.** Finding 1.

**Witness format 2.** No file of it is in the repository, and the program keeps none: a witness is made for one question and is out of date
after the next start of the origin. A node with the older program cannot give a witness that counts; it runs, sends and takes frames as
before. If it has notes of a newer program on its disk, its own `journal-witness` refuses, since it does not know the directory (read).
So it loses only the ability to help a repair. What it lacks beyond that is finding 3. A file of format 2 with a right
check is refused, and asking the same disk again is enough (`TestRway1WitnessOfTheOlderFormat`).

**The origin sends while an operator repairs.** Cannot happen. The commands take the lock of the journal directory, and a running
replication holds it. I ran both commands again and again while B sent frames 2 to 5: each one refused, B's files
did not change, and the witnesses from before the start did not count afterwards (`TestRway1RepairWhileTheOriginSends`). The other way round, a start fails
while a command holds the lock (read).

**My two changed tests.**

| Test | As strong as before? |
|---|---|
| `Review2R45RepairForgetsTheLoss` | **Yes, and turned round as it should be.** It stated the fault; now it wants the refusal with the reason, after two starts. It lost the case "put back by hand", which my new test has |
| `Review2Hb5LostCopyOfATornJournal` | **Yes.** It wanted the two to wait for each other. Now the copy must heal in both halves, and the repair must refuse for the note, not for the missing frame |

**P1 to P7** are all in the text, with the meaning that I gave them. P3 is narrower there than its reason: "a disk that lost
frames of a journal" speaks of that journal only. With C1 it should say "of any journal".

## Mutants

| Change | Caught by |
|---|---|
| the open writes no note | three tests of the author, three of mine |
| the witness format is not compared | only mine |

## Not checked

A real power cut, ZFS snapshots (I copied directories), a loss during a takeover, sockets, the full suite. The trial
cure of finding 1 passed all of `receiver`, and the tests of `daemoncli` and `normalnode` about copies, losses, cuts
and the repair. A run of the whole `normalnode` with it ended at the limit of 10 minutes and says nothing.

## Tests

On `9d5-review-way1-tests`, merged with `origin/main`: `internal/daemoncli/rway1_test.go` (five) and
`internal/normalnode/rway1_test.go` (one). All pass. The two about findings 1 and 2 state what the code does **today**:
with the cures they turn red, and each says so. Quick set of `cfacb7b9`
against `origin/main` `aa6b4a84`: PASS, 212 s.

# Second look: 77967f70

Reviewed: `534fc9c0` and `77967f70`, the cures of findings 1 to 4. Tests: `9d5-review-way1-look-tests`, on top of it and merged
with `origin/main` `569e523b`.

**Verdict: PASS with conditions.** All four findings are cured. The new rule for the origin's own disk is right, but only half there (finding 5).

| | Condition | When it is due |
|---|---|---|
| C4 | Finding 5: the origin's own journals are compared with the copies of them too. One line, tried | before the repair is used on data that is not disposable. The gap is older than this change, so it does not stop the merge |
| C5 | Finding 6: the witness format becomes 4 | with this merge |
| C6 | Finding 7: a failed read of the closure store is repeated before it counts as a doubt | before trims are relied on for a volume that is to last |

## The cures

| | Result |
|---|---|
| 1, a loss in another journal | **cured, both halves.** Seen by a daemon: every journal on the disk has its note before a frame comes back. Not seen: the witness compares every journal with what its node confirmed |
| 2, the store cannot be read | **cured.** The price is finding 7, a small rest is finding 8 |
| 3, a node with the older program | **cured,** as a rule in the spec |
| 4, the two places in the text | **cured** |

## Findings

### 5. High for the repair, older than this change: the origin lost frames of its own journals (tried)

The author's reason for the origin's disk is right: if it lost data, the cut frame can have been whole. But the rule looks only at its *copies*, and at
its own journals only as far as its own closure checkpoints cover them. `TestRway1bOriginLostItsOwnFrames`:

1. B has two earlier journals. A and C have both up to frame 5. B syncs frame 6 of the first, and the write is acknowledged with A's *memory*.
2. The power goes everywhere. A and C lose nothing that they had synced. B's disk drops synced bytes: half of frame 6, and frame 5 of the second journal.
3. A and C still have frame 5 of the second journal. A daemon sends only synced frames, so their disks prove that B's disk lost one.
4. The repair makes its plan for frame 6. It still does after another start of B.

This needs **one** faulty disk; finding 1 needed two. For a witness's own journals the check exists (`shorter`), but not for the origin.
*Cure, tried and taken back:* call `shorter` for the origin's node and disk too. The repair then refuses, and the other tests of way 1, of the repair and of my reviews in `daemoncli` pass.

### 6. Low: a witness of the earlier branch state is believed (tried)

`TestRway1bWitnessOfTheEarlierBranchState`. The program at `15b4ce68` writes format 3 without looking for a loss that no daemon has seen. The new field
is left out when it is empty, so "did not look" and "found nothing" are the same file with the same check. A had lost C's frame 5: its old witness is
taken and the plan is made, while the same disk refuses with the present program.

That program was never on `main`, so this needs somebody who ran the branch. But one digit closes it. Its notes have the same limit, which no format can cure: a disk on
which that program healed a loss has the note for one journal only. The rule of finding 3 covers it.

### 7. Medium, cost: one failed read stops the trims of other nodes for good (tried)

`TestRway1bCostOfOneFailedRead`: nothing is lost anywhere, A's store cannot be read at one start, and the next start is healthy.

| B's journal, torn at some later time | Repair |
|---|---|
| from before the failed read | refused for good |
| the one that B writes during that start | refused for good |
| one that begins later | possible |

The second row is the one that hurts. B's current journal is the one that the next power cut tears, and one torn journal stops **all** trims of B, not only its own. So one read error on A
and one ordinary power cut on B, and B's disk only grows until way 4 is built. No data is at risk, and to refuse is the right side.

*Cure:* repeat the read some times over a few seconds before it counts. Today only what looks like a write by the producer is read again; every other error counts at once.
A store that stays unreadable is a real doubt, and then the notes are right. The status should also say that the notes were written and why: today it is one line in the log.

### 8. Low: a failed doubt and a copy that is made afterwards (tried)

`TestRway1bFailedDoubtAndANewCopy`. The store cannot be read **and** the notes cannot be written. The open copies then take no frame, which is right. But a copy that is made after that, since its
directory was gone, writes its own note alone and takes its frames. The next start reads the store, finds nothing missing, and the other journals have no note: finding 1 again. It takes
four faults at once, so it is no condition. *Cure:* in a doubt, such a copy asks for all notes and not for its own one (`noteOpened` calls `noteAll`).

## The points asked for

- **A loss that no daemon has seen.** Right for every disk that is asked. I looked for a loss that the witness overlooks: it counts whole frames, trims and archives, and only the word of the disk's
  own node. If the own journal lost that word too, the others have more of it, and the repair refuses for that. Finding 5 is the same case on the origin.
- **Kills between the notes.** Right. The lost frame comes back only after all notes are durable, so the next start finds the loss again; and until then the witness refuses without any note (read; the author's sweep
  covers the steps, and I did not repeat it).
- **An honest disk is never marked.** I cut the power at every step of an ordinary run with two copies and their checkpoints, with three kinds of loss of what was not synced
  (`TestRway1bAPowerCutIsNoLoss`): no scan finds a short journal, and no later start writes a note. This was my main worry about the cost.
- **A stop in the middle of the open** fails the read and then the notes too, since both ask the same ended context. So a stop marks nothing (read).
- **The rule on the origin's disk.** Keep it. After a daemon healed the copy, B's note for its own torn journal still refuses (`TestRway1bOriginHealedItsCopy`). Finding 5 is what it lacks.

## Not checked

A real power cut and ZFS, trims in running daemons beside the new comparison (read only), a loss during a takeover, the full suite.

## Tests

`internal/daemoncli/rway1b_test.go` (four) and `internal/replication/receiver/rway1b_test.go` (two), all pass. Those about findings 5, 6 and 8 state what the code does **today**, and say so when they turn
red. Quick set of `ac4b0bdd` against `origin/main` `569e523b`: PASS, 217 s.

# Last look: 1f737d05

**PASS** for the merge, with two conditions for later. Findings 5, 6 and 7 are cured. I found no honest origin that the daemon's own steps make short, and
the repeated read holds up nothing but A's copies and A's own delivery. Finding 9 costs repairs, not data.

| | What | When |
|---|---|---|
| C7 | Finding 9: say in the spec that one lost frame of an own journal stops every later repair of that node's journals, and all those that need it as a witness; or cure it | before the repair is used on data that is not disposable |
| C8 | The emergency tools set whole frames of an origin aside, or give a copy a new start (below): the rule must know both | before those tools are wired into a command |

## The cures

- **Finding 5: cured.** The rule for the witnesses now asks the origin too. My test is turned round and as strong as before: it asks for the refusal with its text, for frame 6 still in place, and for the same after another start of B.
- **Finding 6: cured.** Format 4; files of format 2 and 3 are refused, with a right checksum too.
- **Finding 7: cured** for a read that fails for up to four seconds. A store that stays unreadable is still noted for good, which is right. That the status does not say so is
  now written down as open; it was part of my cure, and no condition.

## Is an honest origin ever called short?

| Case | Answer |
|---|---|
| A crash between its sync and the copies | No. The end of the journal moves on only after the frame is durable, and the delivery reads only up to that end. So the origin has more than the copies, never less (read; the author's sweep cuts at each step, and I did not repeat it) |
| A trimmed origin | No (tried). `TestRway1cATrimmedOriginIsNotShort` cuts the power at every step of a real trim, with four kinds of loss of what was not synced. 126 of the cuts came after a frame was removed. The scan counted all 8 frames each time, before and after the next open |
| A trimmed copy | No (read). Its anchor counts the frames before it, which the origin had synced |
| A resynced copy | Not possible today (read). Its anchor counts up to the checkpoint, also above what the origin's disk has. Only the emergency packages make one, and no command uses them: C8 |
| A copy that holds a frame which its origin set aside in an earlier repair | After an ordinary repair no copy has it, and the next repair is planned (tried, `TestRway1cAfterAnEarlierRepair`). If a copy with the *whole* frame turns up later, all later repairs refuse. That is right: the frame was synced at the origin, whose disk did lose the rest of it, and the earlier repair was wrong |

The emergency tools also have a step that moves whole, synced frames of an origin aside (`QuarantineOriginSuffix`). A copy that still has them would make this honest origin short for good. It is C8 too, read and not tried.

## Does the repeated read hold anything else at the open?

Tried with three daemons and a store of A that stays unreadable (`TestRway1cWhatWaitsForTheStore`): writes through B and C were acknowledged 0.14 s after the start, while A's
copies were still closed. A had B's frames after 4.1 s.

- **What waits, four seconds at most for each new round:** A takes no frame into its copies, and does not send its own frames. So for that time an acknowledged write through B is on B's disk and in A's memory, as
  the acknowledgement promises, and its copy on A's disk comes later. C still gets it from B.
- **What does not wait:** the grants, the client path and the start of the daemon. The wait holds no lock (read).
- **A stop** ends the wait and leaves no note (`TestRway1cStopWithinTheWait`, in a real daemon).
- **A new authority during the wait** is looked at only when the round is open. The receiver itself asks whether the authority is closed before it appends, so nothing is written under the old one (read, not tried).

## Finding

### 9. Low to medium, cost: a lost frame of an own journal stops all later repairs of that node (tried)

`TestRway1cShortForGood`:

1. B's disk loses frame 5 of an old journal of its own. A and C have it.
2. B starts again. Nobody gives an origin its own frame back, so B stays short.
3. B begins a new journal. It cannot have lost anything at that time.
4. A power cut tears the new journal. The repair refuses because of the old one, and so does every later repair of a journal of B, and every one that needs B as a witness.

A note counts only for the journals that were on the disk at the loss ("one loss does not stop every later repair", says the spec). This rule has no such limit, and the spec does not say so. It refuses, so no
data is at risk. Until the copies let the old journal go, or for good if they do not, a torn journal of B stays as it is. Way 1 still sends its frames.

*Cure, if wanted:* when a daemon opens and finds an own journal behind a copy's checkpoint, it writes the same notes; the rule then leaves out a journal that is already noted. *Else:* one sentence in the spec.

## Not checked

A real power cut and ZFS, a new authority during the wait, the emergency tools, the full suite.

## Tests

On `9d5-review-way1-last-tests`: `internal/daemoncli/rway1c_test.go` (four) and `internal/retention/rway1c_test.go` (one), all pass. `TestRway1cShortForGood` states what the code does **today**, and says so
when it turns red. Quick set of `721e2eed` (`1f737d05` with `main` merged) against `origin/main` `2b64b688`: PASS, 241 s.
