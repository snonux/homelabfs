# The proof that a cut frame was never secured, and its check (task cl5)

Part of [W3 daemon retention](Checkpoints-W3-daemon-retention.md#a-disk-with-the-trace-of-a-loss-is-no-witness).
Read this before changing `tornwitness.Scan`, `Result.Unproved`, the receiver's notes of
a loss or the plan of `journal-repair-tail`. 2026-12-25, task cl5-l1 (`REVIEW-cl5.md`,
parts 2 to 5, and the owner's order of that day to turn the question round); **OPEN until
reviewed**, and the repair stays for disposable data only.

> **Summary (not normative; the text below decides).** What: the one rule by which
> `journal-repair-tail` cuts a half frame, and why every other disk is refused.
> When: before a change to the scan, the notes of a loss, the birth record or the plan.
> Sections: the rule; the table of what a disk can hold; the loss without a trace (five
> cases for the owner); the birth record; the places that learn of a loss or of damage
> (one table, checked against the program text); the checks.

## The rule

**Frame n at the cut end of a node's own journal was never secured by any node if all of
this is shown, and `journal-repair-tail` cuts only then: every node of the cluster gave a
witness of this build's format, read from its whole disk with replication stopped; the
origin's disk has frame n only as the half frame that ends the journal; no disk names
frame n or a later one of that journal, as a file, a confirmation or in a checkpoint; no
disk, the origin's own included, has the directory `replica-lost-v3`; and every disk, the
origin's own included, has a whole birth record that names every start of its node
([the birth record](#the-birth-record), task `cl5-traces`).**

Everything else is refused, also where a repair would be possible, and no flag changes
that. The rule does not ask what a disk lost. It asks for the one state that a node leaves
which never saw a loss, a doubt or a mark, since only that node's "I have no such frame"
means "I never had it".

- **The trace.** Before a daemon takes a frame for a copy after a loss or in a doubt, and
  before `--mark-lost` writes anything else, `replica-lost-v3` is made and synced into the
  journal root. Nothing ever removes it. So it is there from the first durable change of
  any noting, whatever a power cut or a later loss leaves of the notes below it. Since
  `cl5-traces` every place that learns of damage comes there
  ([the places](#the-places-that-learn-of-a-loss-or-of-damage)): also an earlier journal
  of the node itself that is damaged within (Q1) and a copy that is (Q6); and after a
  noting that failed no copy takes a frame in that start, also not the others (Q2). What
  is left of it is case 2 of [the loss without a trace](#the-loss-without-a-trace). With
  a trace on the origin the plan still prints the `journal-witness` line, and says that
  it is to find the frame and not for a repair (Q7).
- **What goes out with this rule** (it was on `cl5-l1` only, never on `main`): the proof
  that a copy is younger than a noting, the list `noted-own`, the start that finished a
  noting, and the order of notes that the list needed. Each look of the review found one
  more state in which that proof was wrong.
- **What the rule leaves to repair.** A cut end on a cluster whose disks never noted
  anything: the common case of one power cut. On a node that once noted a loss or a doubt,
  or was marked, nothing: not its own journals, and no journal of another node that asks
  it as a witness, for as long as that data directory lives. The mark
  (`--mark-lost`) therefore opens no repair any more; it stays as the operator's record
  that a journal is short, which the status shows.
- **What a person does after a refusal.** Nothing to the journal: the cut end stays as
  it is, and what was refused is not made possible by a flag. A way to make such a node
  count again is not built; it would be a new, empty data directory for that node, with
  the old one kept, and is a task of its own. Moving `replica-lost-v3` away by hand
  makes a false witness and is the one thing never to do.

## The table: what a disk can hold, and what each says

The check of the rule. "Start" is `receiver.Open` and what the daemon does then, "mark" is
`journal-repair-tail --mark-lost`, "repair" is the plan's answer to this disk, as the
origin or as a witness.

| # | In the journal root | Scan | Start | Mark | Repair |
|---|---|---|---|---|---|
| 1 | no `replica-lost-v3` | no trace | nothing; a loss or doubt makes row 2 before a frame is taken (what is left: case 2 below) | makes row 2, notes, then the mark | **counts** |
| 2 | the directory, empty (a noting cut after its first step; every note lost later) | trace | nothing | notes, then the mark | refuses for good |
| 3 | notes of some journals, whole, as a temporary file only, or as an empty directory | trace (and `lost` for the journal in question) | nothing; the next loss or doubt notes the rest | notes the rest, then the mark | refuses for good |
| 4 | notes and a whole mark | trace, `marked` | nothing | says that it is marked | refuses for good |
| 5 | a mark that cannot be read | the disk cannot be read | nothing | refuses | refuses, by the file's name: move it away, keep it, mark again; row 3 after that |
| 6 | a file where a note's directory belongs, or any other file that is no note | the disk cannot be read | a noting fails, no copy takes a frame in that start (Q2), and the error says what to do (P2) | refuses with the same words | refuses, by the file's name |
| 7 | `replica-lost-v3` is a file or anything else that is no directory | the disk cannot be read (Q4) | as 6, and the error says not to move it away alone | as 6 | refuses, by its name: move it away, keep it, and put an empty directory in its place, which is row 2 |

What else lies on the disk (own journals, copies, whole, older, half or missing; one loss
or two) changes no row: the rule does not look at it for this question. The other
refusals of the repair (a disk that names the frame, a short copy, a file that cannot be
read) stay as they are and only refuse more.

## The loss without a trace

One state holds a loss and counts all the same, because no byte on the disk tells it from
an honest one: **row 1 after a loss**. In each case below the repair can throw a write
that was confirmed as safe out of the journal for good; only the half of it that is left
is kept aside. The owner of the data has to accept each of them in writing before the
repair is used on data that is not disposable (`REVIEW-cl5-6.md`; the plan prints the
same list):

1. **A disk loses data and nothing is written down.** The node's program does not notice
   the loss, because the files that are left look whole; or it notices, and the power
   goes or the disk is full before the record is safe; or the disk later loses that
   record too (`replica-lost-v3` with all in it) and keeps its birth record.
2. **The program notices, cannot write it down, and the damage is gone at the next
   start.** Since `cl5-traces` every place that learns of damage writes the record before
   a copy takes a frame, or no copy takes one in that start
   ([the places](#the-places-that-learn-of-a-loss-or-of-damage)). If the record cannot be
   written and the next start reads everything again, nothing is ever recorded.
3. **The disk that was asked is the node's disk set back in time:** to a snapshot of the
   journal and of the node's control directory together, or the copy of both on another
   host made with a tool that keeps file numbers (`zfs send`). The birth record is set
   back with it and fits. The operator checks on every node by hand that this did not
   happen.
4. **The node was set up again under its old name:** its control directory and its
   journal were both removed and made new. That is a new node for the program, with a
   birth record of its own, and the others still hold what the old one confirmed.
5. **All nodes fail at the same moment.** A write that was acknowledged from memory
   alone can be the one that is thrown out.

Closed by the birth record, and no loss without a trace any more: an older version of
the program that ran on the disk (it takes lost frames back and writes nothing, before
534fc9c0), a disk that was replaced or emptied, a journal dataset that is not mounted
(Q3), and a copy of the journal made file by file.

And the price of the rule, which is no loss: a node that once recorded a loss, a doubt or
a mark, or whose disk has no whole birth record, takes part in no repair any more. Until
it gets a new data directory, which is not built, the torn journals of all nodes stay and
their disks are not trimmed. **Every disk that was begun before `cl5-traces` has no birth
record, so on a cluster of today nothing is repaired.**

## The birth record

The rule above asked for a sign that is absent (no `replica-lost-v3`), and a disk that
was emptied, replaced or not mounted lacks it as well. So the repair also asks for a sign
that is there (`REVIEW-cl5-6.md`, Q3, and the owner's order of 2026-12-25).

- **What it is.** The directory `birth-v1` in the journal root, with the file `born` and
  one empty file `launch-<incarnation>` for each start of the daemon on this disk.
  `born` names its format (`homelabfs.journal-birth/1`), the cluster, the node, the
  number of the file itself on its file system, and a check sum.
- **When it is made.** `replication-serve` makes it once: the journal root had no entry
  when this start opened it, and this start's incarnation is the only one in the node's
  control directory. It is made after that incarnation is durable and before the node
  takes or writes a frame, written to another name, synced and renamed, and the
  directories are synced. A start that finds a whole `born` of its own node adds its
  `launch` file in the same place. No other program writes there, and nothing removes it.
- **A start that may not make it writes none.** A journal root with entries, or a node
  that started before, gets no birth record, ever: a disk of an older version, a tree
  that is gone or begun again, a dataset that was not mounted (the empty directory in
  its place gets the record only if the node never started, and then the dataset has
  none). A daemon that begins again after a loss therefore writes nothing that could
  count. Also a first start that died between its incarnation and `born`: the next one
  finds an earlier incarnation. That refuses a healthy disk for good; it is the safe side.
- **What counts.** `tornwitness.Scan` reads `birth-v1`; `journal-witness` and the plan
  compare it with the node (`stoppedJournal.checkBirth`). A disk counts only if `born`
  is whole, names this cluster and this node and its own file number, and the `launch`
  files are exactly the incarnations of the node's control directory. Anything else in
  `birth-v1` makes the disk one that cannot be read.
- **What each part is for.** The file number: a copy made file by file (`cp`, `rsync`,
  a restore from a backup) has another number, so it is worth nothing. Cluster and node:
  the record of another node's disk is worth nothing. The launches: a start on another
  disk (the dataset not mounted, the journal set back to a snapshot alone) or by an
  older version leaves an incarnation without a `launch` file, and the disk refuses for
  good. What no program can tell is cases 3 and 4 above.
- **An older version** does not know `birth-v1`. Its daemon writes nothing there and
  removes nothing; on a root that has the record and no frame yet it installs no
  authority (it takes the record for earlier data and waits), on one with frames it runs.
  Its `journal-witness` and `journal-repair-tail` cannot read such a disk ("a directory
  that this version does not know"). After it ran, the disk is told apart by the missing
  `launch` file. *Not tried:* an older daemon on such a root; this is by its program text. The witness format is 9; a build
  before it refuses that, and this build refuses format 8, which did not ask.
- **The operator's text.** A refusal says that the disk has no whole birth record or
  that it does not fit, that disks begun before this version have none, that the cut
  end stays, and never to make or change `birth-v1` by hand.

## The places that learn of a loss or of damage

One table of every function in the product that learns that a journal, a copy or a
whole disk is not what was written, with what it does about the trace and before what.
`TestCl5EveryPlaceThatLearnsOfALossIsInTheTable` reads the program text of the packages
that hold journals and fails on a function that uses one of the program's words for
loss or damage (its list `cl5LossWords`) and is in no row here, and on a row whose
function uses none any more. "Trace" is `replica-lost-v3`, synced; "closed" means that
the copy takes no frame until the next start.

| Functions | What is learned | Who notes it, and before what |
|---|---|---|
| `receiver.Receiver.noteOpened`, `receiver.Receiver.noteLoss`, `receiver.copyState.unnoted` | a copy ends before a frame that this node confirmed | the receiver: trace and notes before the copy takes a frame; if that fails, every copy is closed and each later copy repeats the noting (Q2) |
| `receiver.Receiver.load`, `receiver.Receiver.noteDamaged` | a copy does not open or does not fit its checkpoints: damaged within | the receiver: trace before any copy takes a frame, the damaged one stays closed (Q6); if the trace fails, as above |
| `receiver.Receiver.NoteLost`, `receiver.Receiver.NoteDoubt` | the caller saw a loss in a closure checkpoint, or cannot read what the node confirmed | the receiver: trace before the caller lets a frame in; a failed doubt closes every copy |
| `receiver.MarkLost`, `daemoncli.stoppedJournal.markLost` | the operator says that an own journal is short | `--mark-lost`, node stopped: trace first, then notes and mark |
| `receiver.Receiver.openHeld`, `receiver.Receiver.releaseHeld` | the end of a copy is a cut write, with or without a confirmed frame behind it | cut and not confirmed: set aside, no loss; confirmed: `noteOpened` has made the trace before; other bytes come: the copy is closed |
| `receiver.Receiver.apply`, `receiver.Receiver.conflict` | a frame that came does not follow or contradicts the copy | no loss of this disk is shown: the frame is refused or quarantined, the copy closed on a write error; the next start's `load` judges the disk |
| `receiver.Receiver.TrimCopy`, `receiver.Receiver.trimmable`, `receiver.Receiver.loadDeparted` | a trim or the copy of a node that left failed | the copy is closed; nothing is taken after it; the next start's `load` judges the disk |
| `receiver.Receiver.readManifest`, `receiver.decodePointer` | a resync stage or a checkpoint pointer does not decode | the open fails: `load` notes the damage; a stage is not installed |
| `receiver.Receiver.Copy`, `receiver.Receiver.reaches`, `receiver.Receiver.Lost`, `receiver.Receiver.Refused` | readers ask what a copy that lost or was closed still gives | they report and refuse to read; the trace was made where the loss was learned |
| `normalnode.CatchUp.begin`, `normalnode.CatchUp.openReceiver`, `normalnode.CatchUp.noteLost`, `normalnode.SharedJournals.Damaged`, `normalnode.SharedJournals.Torn` | an earlier journal of this node does not open, or a closure checkpoint covers more than a copy has | the round: `NoteLost` for each short copy; `NoteDoubt` if the node's confirmations cannot be read, and if an own journal neither opens nor ends in one cut write (Q1); all before the receiver is given to the round, so before a frame |
| `normalnode.CatchUp.CopyExtent`, `normalnode.CatchUp.holds`, `normalnode.CatchUp.refusedCopies`, `normalnode.retiredState.refusedCopies`, `normalnode.CatchUp.adminCopies`, `normalnode.CatchUp.refusals`, `normalnode.CatchUp.inventory` | the round does not know all that the node confirmed, or a copy lost frames | they refuse to release, retire or serve and show it in the status; the trace was made at `begin` |
| `normalnode.CatchUp.trimAll`, `normalnode.CatchUp.holdBut`, `normalnode.heldRoom.release`, `normalnode.heldRoom.sparesTrim` | the same, asked by retention | nothing is trimmed and room is held; no trace of their own |
| `normalnode.damaged`, `normalnode.checkpointer.retire`, `normalnode.contradiction` | a closure checkpoint on the disk is damaged or contradicts the node's view | this node publishes and retires nothing any more in this start; no trace: the checkpoint store is no journal, and a witness reads it whole or cannot be read |
| `normalnode.Node.installAtStart`, `normalnode.Node.lookForEarlierData`, `normalnode.earlierScan.frame`, `normalnode.earlierScan.refusal`, `normalnode.slotOf`, `normalnode.heldReason`, `normalnode.recoveryRefused`, `normalnode.roleState.begin` | the start finds data on the disk that the authority to be installed does not cover, or a frame that does not decode | the authority is not installed, so no frame is taken; no trace |
| `normalnode.diskLook.file`, `normalnode.diskLook.frames`, `normalnode.sealedDisk.read`, `recovery.Machine.verify`, `recovery.ScanStream`, `recovery.readFrame` | the takeover's survey reads a journal that is damaged or of an unknown authority | the survey fails and nothing is taken over; no trace: the node writes no frame from it |
| `daemoncli.runRepairTail` | the older tail repair finds an end that is no cut write | it refuses; node stopped |
| `daemoncli.stoppedJournal.cutOf`, `daemoncli.stoppedJournal.shortJournal` | `journal-repair-tail` looks for the cut end of an own journal, for the plan or for the mark | an end that is more than one cut write is refused; node stopped, and only `--mark-lost` writes (the trace first) |
| `tornwitness.unread`, `daemoncli.stoppedJournal.controlRecords`, `daemoncli.stoppedJournal.promises`, `daemoncli.incarnations` | the witness or the plan cannot read or place something on the disk | no witness and no plan: the disk is in no repair while that is so; node stopped, nothing written |
| `daemoncli.replicationServe.launched`, `daemoncli.giveBirth`, `daemoncli.noteLaunch` | a start on a journal root that is new, or that is not (begun again, emptied, not mounted, of an older version) | the start: `born` on a new root only, `launch` only beside a whole `born`, both before a frame; else nothing, and the disk refuses by itself |
| `tornwitness.scan.birth`, `daemoncli.stoppedJournal.scan`, `daemoncli.stoppedJournal.checkBirth` | the disk has no birth record, or one that does not fit the node | the witness and the plan refuse the disk, with the operator's text |

Not in the program text, so in no row: a loss that leaves whole files (case 1 above).

## The checks

- `TestCl5AllRows` (`internal/recovery/tornwitness`) builds every disk that these parts
  give: each note (missing, whole, a temporary file only, an empty directory) of an own
  older journal, an own later one, a copy and the journal in question; a stray list file
  (missing, whole, half, as a temporary file); the mark (missing, whole, half); the own
  later journal (whole, cut end, empty directory, missing); the copy (with a frontier that
  names the own journal, with frontier 0, without, missing); the empty directory. A disk
  counts only if nothing of these is there.
- `TestCl5TraceHistories` (`internal/replication/receiver`) is the generated search: random
  orders of start, doubt, noted loss, mark, a new copy, the loss of each file below
  `replica-lost-v3` alone, two losses, and a power cut at a random step of each. After
  every step it asks the scan: once the trace was durable it is there for good, and a
  copy took a frame in a doubt or after a loss only with the trace durable.
- `TestCl5EachRowOnARealDirectory` (`internal/daemoncli`) makes each row of the table in a
  real journal root, with links and files in the place of the tree, and asks the real
  commands: the witness of that node, the plan that asks it, and the plan of a node that
  holds the row itself. It fails if a row of the table is not made (Q4).
- The real commands: `TestCl5*`, `TestRcl5*`, `TestRcl6*` in `internal/daemoncli`; the tests that asked
  for a repair on a noted or marked node are turned round and say so. Format 9 against the
  builds before it, both ways, on disks with the birth record and without:
  `TestCl5Format8AndOlderBuilds` and the three older guards (`HFS_CL5_OLD`).
- The birth record (`cl5_birth_test.go`): `TestCl5TheFirstStartMakesTheBirthRecord` (the
  real start, and a repair on what it made), `TestCl5AStartThatIsNotTheFirstMakesNoBirthRecord`
  (a root with entries; an empty root of a node that started before, which is Q3 with a
  start), `TestCl5DisksWithoutABirthThatCounts` (thirteen disks, each as a witness and as
  the origin). The fixtures of all other tests get their record from the product's own
  function (`catchUpCluster.born`), and a test that sets a root back by copying it writes
  the record for the new file (`cl5SameDisk`), which stands for the same disk.
- The places: `TestCl5EveryPlaceThatLearnsOfALossIsInTheTable`. The cures:
  `TestRcl6Q1_*`, `TestRcl6Q2_*` (Q2 and Q6), `TestRcl6Q3_*`, `TestRcl6Q7_*`,
  `TestRcl6bR1_*`, in the reviewer's form again.
