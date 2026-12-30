# The proof that a cut frame was never secured, and its check (task cl5)

Part of [W3 daemon retention](Checkpoints-W3-daemon-retention.md#a-disk-with-the-trace-of-a-loss-is-no-witness).
Read this before changing `tornwitness.Scan`, `Result.Unproved`, the receiver's notes of
a loss or the plan of `journal-repair-tail`. 2026-12-25, task cl5-l1 (`REVIEW-cl5.md`,
parts 2 to 5, and the owner's order of that day to turn the question round); **OPEN until
reviewed**, and the repair stays for disposable data only.

> **Summary (not normative; the text below decides).** What: the one rule by which
> `journal-repair-tail` cuts a half frame, and why every other disk is refused.
> When: before a change to the scan, the notes of a loss, the birth record or the plan.
> Sections: the rule; the table of what a disk can hold; the loss without a trace (six
> cases for the owner, the note of the ends, the price); the birth record; the places
> that learn of a loss or of damage
> (one table, checked against the program text); the checks; the runs on FreeBSD's ZFS
> (results, how to repeat them).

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
  `cl5-traces` the places in
  [the table of places](#the-places-that-learn-of-a-loss-or-of-damage) come there: also
  an earlier journal of the node itself that is damaged within (Q1) and a copy that is
  (Q6, S2, S6, S7); and after a noting that failed no copy takes a frame in that start,
  also not the others (Q2). What is left of it is case 2 of
  [the loss without a trace](#the-loss-without-a-trace). With a trace on the origin the
  plan still prints the `journal-witness` line, and says that it is to find the frame
  and not for a repair (Q7).
- **What is no damage** (`REVIEW-cl5-7.md`, S2, S4, S5; `REVIEW-cl5-8.md`, U1 to U6; the
  owner's decision of 2026-12-26). A trace is for good, so it is made only for what a
  power cut and a fault of the process cannot leave.
  - *A power cut.* A journal of the node or a copy, or both in the same moment, that
    ends in the beginning of one frame or of one seal, of any length. For a copy also a
    last frame file of any content (some file systems keep the length of a cut write and
    zeros in it), and such a file in the place of the seal behind the last frame (W4
    of `REVIEW-cl5-9.md`). For a copy this holds only if nothing that this node confirmed lies
    in or behind that end, and every frame before it is there, whole, and the one that
    the node's checkpoints name: a cut end behind a loss is damage
    (`TestCl5ACutEndAndALossBeforeItIsStillMarked`). It does not matter why the start
    left the end in place: it repairs none (an own journal is cut too), there was no
    room to set it aside, or the closure checkpoint failed one read, whoever asked
    it first (W2). A later start
    sets a cut write aside and opens the copy. A last file of other content it does
    not: only the trace is spared, and that copy stays closed, since no command that
    sets such a file aside is built.
  - *Not the disk's.* An earlier start that wrote no frame. A limit that the journal
    exceeds; but an instance of a rolling journal that is full and has no seal before
    the next frame is no limit: its seal, which was synced, is gone (W1). A stop of
    the daemon. No file, no memory or no room left, and no right to
    read (`segment.NotTheDisk`): nothing is recorded, the copy or journal stays closed
    in that start, the next start looks again, and the tool refuses meanwhile.
  - *A passing fault.* One read or one listing that fails and passes when it is
    repeated a moment later. A copy that reads whole then is still compared with what
    this node confirmed: one that ends before a confirmed frame is damage (W3).
  - *Asked for what the copy need not have.* A frame that a trim took on purpose, and
    a frame of another hash than the whole one that lies there (`Holds`).

  Everything else that makes a journal or a copy not open, or a frame not read again,
  is damage and makes the trace: a changed byte, a missing or shortened file within, a
  read that fails twice, and an end at or before a frame that a checkpoint which the
  start can read confirms (`TestCl5HalfOfAConfirmedFrameIsDamage`).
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
is kept aside. What that looks like: A file that a program was told is saved can be
missing or old afterwards. All nodes agree on it, and no message says so. The owner of the data has to accept each of them in writing before the
repair is used on data that is not disposable (`REVIEW-cl5-6.md`; the plan prints the
same list):

1. **A disk loses data and nothing is written down.** The node's program does not notice
   the loss, because the files that are left look whole. Or it notices, and the power
   goes or the disk is full before the record is safe. Or the disk later loses that
   record too (`replica-lost-v3` with all in it) and keeps its birth record. Or a loss
   falls together with a power cut that also cut the node's own journal: the node then
   cannot read all that it confirmed, and half of a frame that it had confirmed looks
   like what the power cut left. That is recorded only at the first start that can
   read all its own journals again. Or the disk, or the host below it, reported data
   as written that it had only in a buffer. This is not checked for the lab's
   virtual disks.
2. **The program notices damage, and it is gone again before a record is made.** A file
   cannot be read once and can be read a moment later: that is taken for a passing
   fault, and nothing is written down. Or the damage is seen by a part of the program
   that writes no record: the takeover's look at the journals, a start that installs
   no authority, or `journal-witness` and `journal-repair-tail` themselves, which only
   refuse for as long as the file cannot be read. Or the record cannot be written. If
   the next start of the node then reads everything, nothing is ever recorded.
3. **A node's disk was set back in time or is a copy, by any means that keeps file**
   **numbers and times:** a snapshot, a clone, `zfs send`, a pool rewound at its import,
   or the disk of a virtual machine set back or copied by its host (the lab's own
   recovery works that way). Its journal and control directory together, from any
   time. Or its journal alone, from after the node's last start. After a clean stop
   the node or this command notices that its journal alone was set back. It does not
   if the node was killed, crashed, lost power or ended with an error before, or if the
   stop could not write its note (a full disk; that is only in the node's log). Often another node's copies
   show it, because the plan refuses a journal that is shorter than a copy of it; not
   always: the node can have confirmed a frame of which no other disk still has
   anything that came later. In each the birth record fits. The operator checks on every node by hand that
   none of this happened: the snapshots and the history of every pool, and of the
   host below it.
4. **The node was set up again under its old name:** its control directory and its
   journal were both removed and made new. That is a new node for the program, with a
   birth record of its own, and the others still hold what the old one confirmed.
5. **A write was saved on one disk and otherwise only in the memory of another node.**
   That memory is gone whenever that node's program ends, also at a normal stop,
   which this repair asks for first. If the one disk did not keep the write, it can be
   the one that is thrown out. (By the contract a write counts with one disk and the
   memory of one other node; all nodes failing at once is only the plainest way.)
6. **Somebody removed, moved or changed files in the journal or in the control directory**
   **by hand, above all `replica-lost-v3` and `journal-ends-v1`.** Without the trace, or without a frame while no note of the
   ends is there, the disk looks clean. A copy that stays closed with no command to
   help (a last file of other content, above) tempts a person to.

On FreeBSD's ZFS only this was tried, in test VMs: power cuts on a disk that keeps
every flush, and a journal alone that was rolled back, cloned, sent or copied. The other
cases were not, and nothing was tried on the disks of this node.
[What was tried](#on-freebsds-zfs), 2026-12-27.

Closed by the birth record, and no loss without a trace any more: an older version of
the program that ran on the disk (it takes lost frames back and writes nothing, before
534fc9c0), a disk that was replaced or emptied, a journal dataset that is not mounted
(Q3), a journal set back to a snapshot from before the node's last start, and a copy of
the journal made file by file (`cp -a`, `rsync`, `tar`, a restore from a backup; S3).
The last is closed by the time at which the file `born` last changed, which no such
tool can set. That time is compared as the file system gives it, so whole seconds
(ext4 with small inodes) fit as nanoseconds do. *Tried by the reviewer on tmpfs, ext4,*
*btrfs and ZFS 2.2 on Linux (`REVIEW-cl5-8.md`), and with `cp -a` and `tar` on ZFS of*
*FreeBSD 15.1 in a VM ([below](#on-freebsds-zfs)).*

**Earlier builds of this branch** (V4): none was released or ran on a lab disk. A
disk that one of them began has a record without the file `since` and is refused
like a disk without a record.

### The note of the ends (S1, the owner's decision of 2026-12-26)

A journal dataset set back alone, to a snapshot from after the node's last start,
keeps a fitting birth record. For the usual way to it, a clean stop first, the node
keeps a sign outside the journal:

- **At a clean stop** `replication-serve` first syncs the last frame file of every
  directory of frames below `normal-journal` (own journals and copies) and that
  directory: a stop can come between the write of a frame and its sync, and the note
  must name nothing that a power cut still takes (X2 of `REVIEW-cl5-9.md`). Then it
  writes one file, `journal-ends-v1`, into the control directory: for each such
  directory the number of its last whole frame, whether the disk had the trace of a
  loss already (X4), and a checksum. A stop that ends with an error writes none.
- **At a start** `replication-serve` compares before anything is written to a
  journal. If a directory of the note is gone or ends before its noted frame, if the
  note names the trace and the disk has none, or if the note is there and cannot be
  understood, the disk gets the trace before the node runs; if the trace cannot be
  written, the start is refused.
- **The note goes when the start counts** (X1): in the hook that runs once the start's
  incarnation is durable and its launch is in the birth record, and before the first
  frame. A start that is refused before that leaves the note for the next look; one
  that is refused later is told by the birth record. If the note cannot be removed
  there, the start ends before it writes a frame: no old note lies beside a node
  that runs (`TestCl5ANoteThatCannotBeTakenAwayEndsTheStart`).
- **`journal-witness` and `journal-repair-tail`** do the same comparison when the note
  is there, make the trace and refuse. They leave the note in place; the half frame
  that the tool sets aside is no whole frame, so the note stays true.
- **A disk that does not give the note or a journal's last file** (X3): one failed read
  is nothing. If the second fails too, nobody can say that the disk was not set back:
  it gets the trace, whose text says that it could not be read, and the node starts
  as it did before there was a note. No start is refused for it.
- An error that is not the disk's (`segment.NotTheDisk`: no file, no memory, no right
  to read) refuses the start or the tool and records nothing; the note stays.
- A stop whose note cannot be written says so in the log and stops; the next start
  then has nothing to compare.
- An older build does not know the name `journal-ends-v1` and reads nothing in such
  a control directory, by its rule for names that it does not know.

What the note cannot tell stays in case 3: a journal set back after a kill or a
power cut (there is no note), after a stop that could not write its note, a journal
set back to a state that ends where the note says and has the trace as the note says
(nothing was lost by it), and the control directory set back or copied together with
the journal. `TestCl5TheEnds*`, `TestRcl7S1_*`, `TestRcl9X*`.

And the price of the rule, which is no loss: a node that once recorded a loss, a doubt or
a mark, or whose disk has no whole birth record, takes part in no repair any more. Until
it gets a new data directory, which is not built, the torn journals of all nodes stay and
their disks are not trimmed. A healthy disk comes there too, for good:

- if a start could not write its file into the record: the dataset was full, or the
  first start was killed before the record was whole;
- **if the power goes in the first seconds after the record was made, on ZFS** (Z1,
  `REVIEW-cl5-8.md`): at the next import ZFS writes its log again, the rename of `born`
  among it, and that gives the file a new time. About one transaction group later
  (5 s) the time is safe. Not cured: `fsync` and `sync` only write that log, and a later
  start cannot tell this from a copy made file by file. ext4 and btrfs keep the time;
- if somebody changes the owner, the mode or the links of `born` (a hard link made and
  removed is enough), or a backup program puts its read time back
  (`tar --atime-preserve`), or the journal is restored from a backup;
- if a power cut leaves zeros in a frame of a copy that is not in its last file,
  which ext4 and xfs can do in theory and ZFS does not (U5; zeros in the last
  file are no damage);
- if the note of the ends in the control directory is damaged or the disk does not
  give it, or the last file of a journal, at two reads in a row, or the control
  directory alone was set back to an older clean stop.

**Every disk that was begun before `cl5-traces` has no birth
record, so on a cluster of today nothing is repaired.**

## The birth record

The rule above asked for a sign that is absent (no `replica-lost-v3`), and a disk that
was emptied, replaced or not mounted lacks it as well. So the repair also asks for a sign
that is there (`REVIEW-cl5-6.md`, Q3, and the owner's order of 2026-12-25).

- **What it is.** The directory `birth-v1` in the journal root, with the file `born`,
  one empty file `since-<time>` and one empty file `launch-<incarnation>` for each start
  of the daemon on this disk. `born` names its format (`homelabfs.journal-birth/1`), the
  cluster, the node, the number of the file itself on its file system, and a check sum.
  `since-<time>` names the time at which `born` last changed (its ctime, in
  nanoseconds), as the file system gave it when `born` had got its name.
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
  count. Also a first start that died between its incarnation and the end of the
  record, and any start that could not write its `launch` file (a full dataset): the
  next one finds an incarnation without a file. That refuses a healthy disk for good; it
  is the safe side (`TestRcl7AFirstStartThatDied`).
- **What counts.** `tornwitness.Scan` reads `birth-v1`; `journal-witness` and the plan
  compare it with the node (`stoppedJournal.checkBirth`). A disk counts only if `born`
  is whole, names this cluster and this node and its own file number, there is one
  `since` file and it names the time that the file system gives for `born` now, and the
  `launch` files are exactly the incarnations of the node's control directory. Anything
  else in `birth-v1` makes the disk one that cannot be read.
- **What each part is for.** The time: a copy made file by file (`cp`, `rsync`, `tar`,
  a restore from a backup) makes the file anew, and no such tool can give a file its
  old change time; a change of its owner or mode moves the time too. The file number
  alone does not tell such a copy: a new, empty file system gives the same numbers in
  the same order (S3). Cluster and node: the record of another node's disk is worth
  nothing. The launches: a start on another disk (the dataset not mounted, the journal
  set back to a snapshot from before the node's last start) or by an older version
  leaves an incarnation without a `launch` file, and the disk refuses for good. What no
  program can tell is cases 3 and 4 above: a snapshot that was made since the last
  start has every launch, and `zfs rollback` and `zfs send` keep numbers and times.
- **An older version** does not know `birth-v1`. Its daemon writes nothing there and
  removes nothing. On a root that has the record and no frame yet it installs no
  authority, for good ("found 1 files (birth-v1 1)"): going back to an older version
  between the first start and the first write stops that node, and the way on is this
  version again. On a root with frames it runs, and the disk is then told apart by the
  start without a `launch` file. Its `journal-witness` and `journal-repair-tail` cannot
  read such a disk ("a directory that this version does not know"). The reviewer ran
  the daemon of 81f0d797 on such roots (`REVIEW-cl5-7.md`, question 5); no test here
  does. The witness format is 10; a build before it refuses that, and this build
  refuses format 9, which did not ask for the time, and 8, which did not ask for the
  record.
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
| `receiver.Receiver.load`, `receiver.Receiver.noteDamaged`, `receiver.Receiver.spared`, `receiver.Receiver.fitsBefore` | a copy does not open or does not fit its checkpoints | the receiver looks a second time, reading only (`secondlook.go`). No damage, and the copy stays closed without a trace: an error that is not the disk's; a copy that reads whole now; and a last file that nobody confirmed (a cut write, or any content) behind frames that are all there and are the confirmed ones (S5, U1, U2, U5). Everything else is damage (a changed byte, a missing frame, a read that fails twice, an end behind a loss; S2): trace before any copy takes a frame, the damaged one stays closed (Q6); if the trace fails, as above |
| `receiver.Receiver.loadDeparted` | the copy of a node that left does not open, or ends before a frame that this node confirmed | the receiver, when it first looks at that copy in a start: trace as for `load` and `noteLoss`, before the next frame of any copy (S6); such a copy takes no frame itself |
| `receiver.Receiver.Holds`, `receiver.Receiver.noteReadAgain` | a frame that an open copy took does not read any more: gone or changed | the receiver reads it once more; if that fails too, with an error of the disk, for a frame that the copy still has to have (not trimmed, no whole other frame in its place; U6): trace before the next frame of any copy (S7). The copy stays open; the next start's `load` closes it |
| `receiver.Receiver.discover`, `receiver.Receiver.copiesUnlisted` | a directory of copies cannot be listed at the start, so its copies are not opened | the receiver lists it once more; if that fails too, with an error of the disk: trace before any copy takes a frame. A file in that place is a stray name and no damage |
| `daemoncli.replicationServe.compareEnds`, `daemoncli.checkEnds`, `receiver.MarkDoubt` | a journal or a copy is shorter than the note of the last clean stop says, the note names a trace that is gone (X4), the note cannot be understood (S1), or the disk does not give the note or a journal's last file at two reads (X3) | trace before the node runs, or before the scan of `journal-witness` and `journal-repair-tail`, which then find it; if the trace cannot be written the start or the tool refuses. An error that is not the disk's: refused, nothing recorded |
| `receiver.Receiver.NoteLost`, `receiver.Receiver.NoteDoubt` | the caller saw a loss in a closure checkpoint, or cannot read what the node confirmed | the receiver: trace before the caller lets a frame in; a failed doubt closes every copy |
| `receiver.MarkLost`, `daemoncli.stoppedJournal.markLost` | the operator says that an own journal is short | `--mark-lost`, node stopped: trace first, then notes and mark |
| `receiver.Receiver.openHeld`, `receiver.Receiver.releaseHeld` | the end of a copy is a cut write, with or without a confirmed frame behind it | cut and not confirmed: set aside, no loss; confirmed: `noteOpened` has made the trace before; other bytes come: the copy is closed |
| `receiver.Receiver.apply`, `receiver.Receiver.conflict` | a frame that came does not follow or contradicts the copy | no loss of this disk is shown: the frame is refused or quarantined, the copy closed on a write error; the next start's `load` judges the disk |
| `receiver.Receiver.TrimCopy`, `receiver.Receiver.trimmable` | a trim of a copy failed | the copy is closed; nothing is taken after it; the next start's `load` judges the disk |
| `receiver.Receiver.readManifest`, `receiver.decodePointer` | a resync stage or a checkpoint pointer does not decode | a stage is not installed. For the installed one see the next row |
| `receiver.Receiver.breaks`, `receiver.Receiver.place`, `receiver.Receiver.keepPointer` | the installed checkpoint of a resync does not read | without `Config.Mends` the open fails. With it `breaks` makes the trace after a second read, before a copy takes a frame, unless the error is not the disk's; if the trace fails, as in the first row. Copies that rest on it confirm nothing until it is mended or replaced |
| `receiver.Receiver.replaceable` | a resync meets a copy that does not open | after a second look and only behind a durable note the copy is set aside whole and begun anew; else the install stops |
| `receiver.NewStageFiles`, `receiver.StageFiles.read`, `receiver.StageFiles.scan`, `receiver.StageFiles.chunk` | a file of a checkpoint that this node serves to a replica is damaged or gone | the part is `NOT_HELD` and one report names it. No journal trace: the checkpoint store is no journal |
| `receiver.Receiver.Copy`, `receiver.Receiver.reaches`, `receiver.Receiver.Lost`, `receiver.Receiver.Refused` | readers ask what a copy that lost or was closed still gives | they report and refuse to read; the trace was made where the loss was learned |
| `receiver.Receiver.ReopenCopy` | the copy of A's journal is closed, and B's resync wants to go on | the disk is judged as at a start (`load`, with its traces); a copy that lost something stays closed and the resync ends with the reason |
| `normalnode.CatchUp.certified`, `normalnode.CatchUp.readJournals` | an inspection of this node's replica reads every journal whole: one is unknown, refused, gone or damaged | no answer, only the error; it writes nothing and makes no trace. The receiver learns of the same frame by `Holds` or at the next start |
| `normalnode.CatchUp.planStreams`, `normalnode.CatchUp.lookUnopened`, `normalnode.CatchUp.compareWords`, `normalnode.Node.planDiskFrom`, `normalnode.Node.diskInTime`, `normalnode.planDisk.all`, `normalnode.planDisk.doubt`, `normalnode.planDisk.onlyLate`, `normalnode.planDisk.ownDoubt`, `normalnode.planDisk.readAside` | the plan of a takeover, or what a node says of itself for one, cannot read or place a journal or a copy, or finds the trace of a loss (`CatchUp.lostFrames`) or an end set aside | a wait or a block by its name, never *no block*. It writes nothing and makes no trace. The trace for what a round does not know was made at `begin`; the receiver learns of the same frame by `Holds` or at the next open, before a copy takes a frame |
| `normalnode.CatchUp.begin`, `normalnode.CatchUp.openReceiver`, `normalnode.CatchUp.noteLost`, `normalnode.SharedJournals.Damaged`, `normalnode.SharedJournals.Torn` | an earlier journal of this node does not open, or a closure checkpoint covers more than a copy has | the round: `NoteLost` for each short copy; `NoteDoubt` if the node's confirmations cannot be read, and if an own journal does not open and a look for its cut end fails twice with an error of the disk (Q1; a cut end, a journal without a frame, a limit and an error that is not the disk's are no damage: S4, U3, U4); all before the receiver is given to the round, so before a frame |
| `normalnode.CatchUp.copyExtent`, `normalnode.CatchUp.holds`, `normalnode.CatchUp.refusedCopies`, `normalnode.retiredState.refusedCopies`, `normalnode.CatchUp.adminCopies`, `normalnode.CatchUp.refusals`, `normalnode.CatchUp.inventory` | the round does not know all that the node confirmed, or a copy lost frames | they refuse to release, retire or serve and show it in the status; the trace was made at `begin` |
| `normalnode.closure.writeFirstSeal` | the just-synced seal differs on readback | no durable reply, installation or release. Only a test caller exists. It preserves the journal and makes no repair trace. A live caller needs durable damage reporting before use |
| `normalnode.Node.gatedInventory`, `normalnode.CatchUp.checkGatedCopies` | a gated survey cannot establish a complete, usable inventory or read the covered ends | refuse capture. The receiver notes loss on open and repeats failed frame reads in `Holds` as above. An unreadable closure store alone stops the survey without a journal trace. No trim on this path |
| `normalnode.CatchUp.trimAll`, `normalnode.CatchUp.holdBut`, `normalnode.heldRoom.release`, `normalnode.heldRoom.sparesTrim` | the same, asked by retention | nothing is trimmed and room is held; no trace of their own |
| `normalnode.damaged`, `normalnode.checkpointer.retire`, `normalnode.contradiction` | a closure checkpoint on the disk is damaged or contradicts the node's view | this node publishes and retires nothing any more in this start; no trace: the checkpoint store is no journal, and a witness reads it whole or cannot be read |
| `normalnode.Node.installAtStart`, `normalnode.Node.lookForEarlierData`, `normalnode.earlierScan.frame`, `normalnode.earlierScan.refusal`, `normalnode.earlierScan.phaseRefusal`, `normalnode.earlierScan.unreadRefusal`, `normalnode.slotOf`, `normalnode.heldReason`, `normalnode.recoveryRefused`, `normalnode.roleState.begin` | the start finds data on the disk that the authority to be installed does not cover, a frame that does not decode, or a file that cannot be read beside the chain of that authority | the authority is not installed, so no frame is taken; no trace |
| `normalnode.diskLook.file`, `normalnode.diskLook.frames`, `normalnode.sealedDisk.readAll`, `recovery.Machine.verify`, `recovery.Scan.above`, `recovery.scanFrame`, `recovery.readFrame` | the takeover's survey reads a journal that is damaged or of an unknown authority | the survey fails and nothing is taken over; no trace: the node writes no frame from it |
| `normalnode.nodeReport.read`, `normalnode.nodeReport.readStream`, `normalnode.nodeReport.readTorn` | `S1` of a takeover: a journal or copy here cannot be read whole, or an own one has a cut end | what does not read gives no report. A cut end gives one that is UNKNOWN by its mark, but for one behind a seal of a report: that is no work, and the report has no mark. No trace: `begin` made it. In a launch that installed nothing no `begin` comes before the frames of the report, and then the report itself says it |
| `normalnode.Node.streamPromises` | an own journal that can name a promise does not read | the floor is not complete and nothing is installed, unless etcd shows that no attempt can have asked. No trace: `begin` opens the same journal before a frame |
| `normalnode.nodeReport.lookForSources`, `normalnode.nodeReport.readFrames`, `normalnode.nodeReport.openCopies` | `S2` of a takeover: a journal or copy here cannot be read whole, or has another frame than the asker names | the controller gets no list and no frames, and waits; another frame is a conflict that a person ends. No trace of their own: the report of `S1` has the mark of the disk |
| `normalnode.endOfChoice`, `normalnode.nodeReport.choice`, `normalnode.nodeReport.appendsOwn`, `normalnode.nodeReport.installs` | `L1` to `I3`: a journal here is damaged or contradicts itself | the attempt ends by name; no trace, as for `S2` |
| `daemoncli.runRepairTail` | the older tail repair finds an end that is no cut write | it refuses; node stopped |
| `daemoncli.restartCopies.verify`, `daemoncli.restartDisk.traceLoss` | a received copy is partial, absent despite a confirmation, or disagrees with a confirmed frame | ordered startup. After local quarantine the daemon repeats the inventory for a disputed confirmation. The same confirmation contradicted again requires a synced trace. A partial file alone gets none. Inspection writes no frame and excludes catch-up through shutdown |
| `normalnode.orderedLocalDisk.checkAuthors` | the local journal contradicts its launch order or a report contradicts its verified prefix | ordered tests only, local evidence quarantined. No frame written. Before live use, trace repeated damage before a copy advances |
| `daemoncli.restartBudget.Open`, `daemoncli.restartDir.ReadDir`, `daemoncli.restartFile.ReadAt` | a duplicate entry, a private frame or seal that changed, or a read inconsistent with inspection | Ordered LOCAL_VERIFY refuses without writes. Live installation excludes any received copy and all nonempty origins. Repeated damage needs a synced trace before any copy can advance |
| `daemoncli.stoppedJournal.cutOf`, `daemoncli.stoppedJournal.shortJournal` | `journal-repair-tail` looks for the cut end of an own journal, for the plan or for the mark | an end that is more than one cut write is refused; node stopped, and only `--mark-lost` writes (the trace first) |
| `tornwitness.unread`, `daemoncli.stoppedJournal.controlRecords`, `daemoncli.stoppedJournal.promises`, `daemoncli.incarnations` | the witness or the plan cannot read or place something on the disk; the scan reads every file of every journal and copy whole | no witness and no plan: the disk is in no repair for as long as any file cannot be read at that moment; node stopped, nothing written, so no trace (case 2) |
| `daemoncli.replicationServe.launched`, `daemoncli.giveBirth`, `daemoncli.noteLaunch` | a start on a journal root that is new, or that is not (begun again, emptied, not mounted, of an older version) | the start: `born` and `since` on a new root only, `launch` only beside a whole `born`, all before a frame; else nothing, and the disk refuses by itself |
| `daemoncli.stoppedJournal.attempts`, `daemoncli.stoppedJournal.reportSeals` | the plan of `journal-repair-tail` cannot read a log of the takeover, or the seal of a report, in the control directory | as above: no plan, node stopped, nothing written |
| `daemoncli.showDamage`, `normalnode.planFacts.factsOfDisk` | a log of the takeover's controller, or of its asks, is damaged | the status, or what the node says of itself, names the directory to move away. No journal trace: the log is no journal |
| `tornwitness.scan.birth`, `daemoncli.stoppedJournal.scan`, `daemoncli.stoppedJournal.checkBirth` | the disk has no birth record, or one that does not fit the node or the file | the witness and the plan refuse the disk, with the operator's text |
| `daemoncli.firstBirth` | `authority-first`: a running node's journal root is not exactly a fresh birth record (more, less or unreadable), or the record does not fit the node, its one launch or the file | no authority source is written, for any node. The check only reads and lets no frame in, so it leaves no trace. What lies there is not judged |

**What this table and its test cannot find.** The test knows a place by the words that
the program uses for loss and damage. A function that reads a journal or a copy again,
gets an error and passes it on in other words is in no row, and nothing tells: `Holds`
and `discover` were two such (`REVIEW-cl5-7.md`, S7), and are found now because they call
a function of the list. Nor can a list of words tell whether a row's last column is
true: that is what the tests named under [the checks](#the-checks) ask, row by row,
and a row without such a test says only what its author read. And not in the program
text at all, so in no row: a loss that leaves whole files (case 1 above).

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
  for a repair on a noted or marked node are turned round and say so. Format 10 against the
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
- The seventh review (`TestRcl7*` in `daemoncli`, `normalnode` and `receiver`): S2 (a
  changed byte and a read that fails, every file of a copy in turn), S3 (`cp -a` onto a
  new file system; it needs the right to mount and is skipped without), S4, S5, S6, S7,
  and a first start that died. `TestRcl7S1_*`: the journal alone set back within the last
  start is refused after a clean stop (the note of the ends), and after a kill it is
  repaired, where the test asks that the plan names it (case 3).
- The eighth review (`TestRcl8*`): U1 to U6 in the reviewer's form; and
  `TestCl5ACutEndAndALossBeforeItIsStillMarked` (`receiver`): eight losses before a cut
  end, each with an own journal cut, without room, with one failed read of the closure
  checkpoint, and with an end of zeros. `TestRcl8Z1_*` is turned round: the rename done
  again refuses a healthy disk, which is a price, and the refusal names the cause.
- The note of the ends: `TestCl5TheEndsOfAllJournalsAreNotedAndCompared`,
  `TestCl5TheEndsAndAnErrorThatIsNotTheDisks`, `TestCl5TheNoteOfTheEndsIsOneFile`
  (`daemoncli`), `TestRcl7S1_*`, `TestRcl8S1_*` both ways and `TestRway1PutBackByHand`
  with the real daemons. A real `zfs rollback`, clone and send: `TestCl5OnRealZFS`, by hand
  on a dataset. Not tested: a real kill of the process between the look and the first frame.
- The ninth review (`TestRcl9*`): W1 to W4 and X1 to X4 in the reviewer's form, with
  the guards `TestRcl9EveryLossBeforeEveryEnd`, `TestRcl9NoLossBeforeAnyEnd` and
  `TestRcl9TheNoteFollowsTheDaemon`; `TestCl5TheEndsAndAFrameThatDoesNotRead` (X3 at a
  frame), `TestCl5ANoteThatCannotBeTakenAwayEndsTheStart` (X1), and
  `TestCl5ThePlanAndTheSpecNameTheSameLosses` (the list, word for word in both).
  X2 needs the right to mount ext4 and btrfs images and is skipped without; on ZFS
  `tools/lab/cl5_cuts.py` cuts the power there.
- An honest power cut is no damage: `TestCl5APowerCutAtEveryByteOfACopyIsNoDamage`
  (`receiver`: every byte of a cut frame and of a cut seal, with the node's own journals
  known and not, two starts), `TestRcl7EveryCutOfAnOwnJournalIsNoDamage` (`normalnode`),
  and `TestCl5AnHonestPowerCutOfBoth` (`daemoncli`: the real daemons, both cut, with an
  earlier start that wrote nothing; 4 pairs of lengths, 16 with `HFS_CL5_LONG=1`; no
  seal there).
- A read that fails: `TestLossKnownToTheCallerOnly` (once: no trace),
  `TestRcl7S2_ADamagedBlockLeavesNoTrace` (each time: trace),
  `TestCl5ADirectoryOfCopiesThatCannotBeListed`, and `TestCl5AFileThatCannotBeReadRefuses`
  (`tornwitness`: the tool refuses while any file of a journal or copy does not read).
- The time of `born`: `TestCl5TheScanReadsTheBirthRecord`,
  `TestCl5BirthRecordsThatDoNotCount` (`tornwitness`), and the real start in
  `TestCl5TheFirstStartMakesTheBirthRecord`.

## On FreeBSD's ZFS

What copies, rollbacks and power cuts do to these records on real ZFS, 2026-12-27. **All of it
ran in emulated FreeBSD 15.1 VMs in the cloud (ZFS 2.4.2), not on the lab's disks.** The tool
stays for disposable data until the owner accepts its six named losses in writing.

### Results

| What was asked | Answer |
|---|---|
| S1: the journal alone rolled back, cloned or sent and received, after a clean stop | Refused, with the trace. |
| The same after a kill (played by taking the note away) | Planned: loss 3, as named. |
| Rolled back to before the last start; the dataset not mounted | Refused. |
| S3: copied with `cp -a` or `tar` | Refused, by the file number of `born` or by its change time. |
| Z1: the power goes in the first seconds after the birth record | The disk is refused for good, and the refusal names it. Behind those seconds no cut did this. |
| X2: a note that names a frame nobody had synced yet | Wherever the note was there, so was the frame that it names. Without the sync in `noteEnds` 8 of 11 cuts within that step were red, so the test can tell. |
| Cuts anywhere in a run of three daemons: starts, writes, stops, repairs | 57 cuts, half of each kind, none red: 50 disks were repaired, 4 had nothing to repair (cut in the first start), 3 were refused by Z1. All started again and delivered. No frame and no repair that had been reported as done was lost. |
| What ZFS leaves of a frame that was cut while it was written | No file, an empty one, or its first 128 or 256 KiB, which is whole records of the file; never zeros. |
| A whole repair of such ends, and of half a frame and half a seal made by hand | Done at the first try, also in the 10 cuts that fell into a repair. |

Half a frame is rare on ZFS: a write of a frame larger than a record must meet the end of a
transaction group. So one run had `zpool sync` going all the time, and it was cut just before
the sync of a frame (`--storm`, `--before-sync`): 3 half frames and 2 empty ones in 42 cuts.
The 3 and one of the empty ones were then repaired; the other was only looked at. Half a seal was never left: it is 80 bytes long.
A daemon that lost its power leaves its admin socket, and its next start is refused until that
file is removed ([Administration](Administration.md)); that is known and costs the disk nothing.

### Copies and rollbacks

`TestCl5OnRealZFS` (`internal/daemoncli/cl5_zfs_test.go`) needs a dataset for itself, as root.
It makes everything below that one and removes it again. About 80 s in an emulated VM.

```text
GOOS=freebsd CGO_ENABLED=0 go test -c -o daemoncli.test ./internal/daemoncli
zfs create -o mountpoint=/cl5z POOL/cl5
HFS_CL5_ZFS=POOL/cl5 ./daemoncli.test -test.run '^TestCl5OnRealZFS$' -test.v
```

### Power cuts

One run of three real daemons is recorded with every write and every flush of its disk (QEMU's
`blklogwrites`). Any number of power cuts is then taken from that one record, each at one entry:

- `kept`: the disk kept every write before the cut;
- `dropped`: it kept what the last flush covers, and of each later write nothing, all of it or
  its first sectors.

The run writes a mark to a raw partition of the same disk before and after each step, so a cut
knows what the program had already reported as done. The two halves of the test, and the five
things that must hold, are in `internal/daemoncli/cl5_cut_disk_test.go`; the disks are built by
`tools/lab/disk_log.py`, which has its own unit tests.

```text
tools/cloud/vm.sh make freebsd n0 2401 && tools/cloud/vm.sh make freebsd n1 2411
python3 tools/lab/cl5_cuts.py prepare n0 n1
python3 tools/lab/cl5_cuts.py record n0 --run r1
python3 tools/lab/cl5_cuts.py look n0 n1 --run r1 --cuts 60 --seed 2
```

`record` takes 2 to 3 minutes. A cut takes 10 s to 2 minutes, since the VM is emulated. The
same `--seed` takes the same cuts. A red cut keeps its disk and all that the test said in
`~/hfs-cl5-cuts`; `one VM ENTRY kept|dropped --run r1` does it again. For another record stop
the VM (`vm.sh stop`) and `prepare` it again. Every normal suite runs both halves behind each
other, without a cut between them.

### What this does not show

- A disk or a host that reports a flush and does not do it (loss 1 above).
- Journal and control directory set back together, a pool rewound at its import, or the disk of
  a VM set back by its host (the rest of loss 3); losses 2, 4, 5 and 6.
- A pool of several disks or with a log device, and a control directory in another pool than
  the journal.
- The record is a little softer than a disk: a write in flight at the cut is missing from it,
  and one that was completed while a flush ran counts as covered by that flush.
- Within a write only its first sectors are kept, never a later part alone.
