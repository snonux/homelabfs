# The proof that a cut frame was never secured, and its check (task cl5)

Part of [W3 daemon retention](Checkpoints-W3-daemon-retention.md#a-disk-with-the-trace-of-a-loss-is-no-witness).
Read this before changing `tornwitness.Scan`, `Result.Unproved`, the receiver's notes of
a loss or the plan of `journal-repair-tail`. 2026-12-25, task cl5-l1 (`REVIEW-cl5.md`,
parts 2 to 5, and the owner's order of that day to turn the question round); **OPEN until
reviewed**, and the repair stays for disposable data only.

## The rule

**Frame n at the cut end of a node's own journal was never secured by any node if all of
this is shown, and `journal-repair-tail` cuts only then: every node of the cluster gave a
witness of this build's format, read from its whole disk with replication stopped; the
origin's disk has frame n only as the half frame that ends the journal; no disk names
frame n or a later one of that journal, as a file, a confirmation or in a checkpoint; and
no disk, the origin's own included, has the directory `replica-lost-v3`.**

Everything else is refused, also where a repair would be possible, and no flag changes
that. The rule does not ask what a disk lost. It asks for the one state that a node leaves
which never saw a loss, a doubt or a mark, since only that node's "I have no such frame"
means "I never had it".

- **The trace.** Before a daemon takes a frame for a copy after a loss or in a doubt, and
  before `--mark-lost` writes anything else, `replica-lost-v3` is made and synced into the
  journal root. Nothing ever removes it. So it is there from the first durable change of
  any noting, whatever a power cut or a later loss leaves of the notes below it.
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
| 1 | no `replica-lost-v3` | no trace | nothing; a loss or doubt makes row 2 before a frame is taken | makes row 2, notes, then the mark | **counts** |
| 2 | the directory, empty (a noting cut after its first step; every note lost later) | trace | nothing | notes, then the mark | refuses for good |
| 3 | notes of some journals, whole, as a temporary file only, or as an empty directory | trace (and `lost` for the journal in question) | nothing; the next loss or doubt notes the rest | notes the rest, then the mark | refuses for good |
| 4 | notes and a whole mark | trace, `marked` | nothing | says that it is marked | refuses for good |
| 5 | a mark that cannot be read | the disk cannot be read | nothing | refuses | refuses, by the file's name: move it away, keep it, mark again; row 3 after that |
| 6 | a file where a note's directory belongs, or any other file that is no note | the disk cannot be read | a noting fails, no copy takes a frame, and the error says what to do (P2) | refuses with the same words | refuses, by the file's name |
| 7 | `replica-lost-v3` is a file, not a directory | the disk cannot be read | as 6 | as 6 | as 6 |

What else lies on the disk (own journals, copies, whole, older, half or missing; one loss
or two) changes no row: the rule does not look at it for this question. The other
refusals of the repair (a disk that names the frame, a short copy, a file that cannot be
read) stay as they are and only refuse more.

## The loss without a trace

One state holds a loss and counts all the same, because no byte on the disk tells it from
an honest one: **row 1 after a loss**. The owner of the data has to accept it before the
repair is used on data that is not disposable. It comes about in three ways:

- no daemon saw the loss, and nothing that is left names what is gone;
- a daemon saw it, and the power went, or the disk was full, before `replica-lost-v3`
  was durable: then no copy took a frame in that launch, and the next start must see
  the loss or the doubt again to note it;
- a later loss took `replica-lost-v3` itself, with everything below it.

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
- The real commands: `TestCl5*`, `TestRcl5*` in `internal/daemoncli`; the tests that asked
  for a repair on a noted or marked node are turned round and say so. Format 8 against the
  builds before it, both ways: `TestCl5Format8AndOlderBuilds` and the three older guards
  (`HFS_CL5_OLD`).
