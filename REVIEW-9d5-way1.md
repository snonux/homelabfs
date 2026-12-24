# PASS with conditions: review of way 1, the origin sends from a torn journal

> **What:** independent review of `9d5-lost-way1` at `15b4ce68`: `SharedJournals.Torn`, the durable note of a loss, witness
> format 3, and P1 to P7 in the text. **When:** before the merge, and before `journal-repair-tail` is used on data that
> matters. **Sections:** Verdict, Findings, The points, Mutants, Not checked, Tests.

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
