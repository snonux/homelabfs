# What a disk holds after a loss, and what each tool says (task cl5)

Part of [W3 daemon retention](Checkpoints-W3-daemon-retention.md#a-disk-that-noted-a-loss-proves-or-is-no-witness),
which has the reasons. Read this before changing `tornwitness.Scan`, `Result.Unproved`,
receiver's `noteAll` or `finishNoting`, `receiver.MarkLost` or the plan of
`journal-repair-tail`. 2026-12-25, task cl5-l1 (`REVIEW-cl5.md`, parts 2 to 5); **OPEN until
reviewed**, and the repair stays for disposable data only.

## The rule

**Anything below `replica-lost-v3` says that the disk lost data. Such a disk is a witness for
a journal of another node only if its list names exactly the journals that have a note, and a
whole frame of its copy, before the cut one, is a frontier with a durable frame of an own
journal that is on the disk and has no note. A marked disk is never one.** Everything else
is refused; no flag changes that.

- **A note** of a journal is its directory `replica-lost-v3/<journal>`, with any file or
  none. A power cut can leave any of these, and each was begun because of a loss.
- **The list** is `replica-lost-v3/noted-own`, format `homelabfs.journal-noted-own/2`: every
  journal with a note, own or copy (format 1, of builds that were never merged, named the
  own ones only and reads as a list that is not whole). A noting writes it last.
- **Whole** means: the list can be read, each name in it has a note, each note is named.
- **The order of a noting** (start, doubt, loss, mark): notes of the own journals that the
  list lacks; of the own ones that it names; of the copies; the list; and only then a
  frame for a copy, or the mark.

## The table

"Start" is `receiver.Open`, "mark" is `journal-repair-tail --mark-lost`, "repair" is the
plan's answer to this disk as a witness for a journal of another node. Rows 2 to 9 and 13
can be what one loss and a cut noting leave, or what a second loss leaves of a whole
noting; the tools do not tell these apart and do not have to.

| # | Below `replica-lost-v3` | Scan | Start | Mark | Repair |
|---|---|---|---|---|---|
| 1 | no such directory | no trace | nothing | whole noting, then the mark | **witness** |
| 2 | the directory, empty or with directories that lead to no note | trace, not whole | notes every journal, writes the list | as start, then the mark | refuses: start this build's daemon there once |
| 3 | notes, no list (a build before the list; a cut first noting; the list lost) | trace, not whole | as 2 | as 2 | as 2 |
| 4 | a temporary file of the list, no list | trace, not whole | as 2 | as 2 | as 2 |
| 5 | a list that cannot be read (half, empty, another format, format 1) | trace, not whole: cannot be read | fails, `ErrNotingUnfinished`: move the file away, keep it, start again | refuses with the same words | refuses: move the file away, then start the daemon once |
| 6 | a whole list that names a journal without a note (one note lost, or all: P1) | trace, not whole | as 2, the journals that the list lacks first (N1) | as 2 | as 2 |
| 7 | a note, a note's empty directory or a temporary file in it, of a journal that the list lacks | trace, not whole | as 2 | as 2 | as 2 |
| 8 | list and notes agree; no frame of the copy proves (no copy; no frontier; a frontier with durable 0, P3; one in another tree; it names a journal with a note, of another node, or not on the disk) | trace, whole, no proof | nothing | the mark | refuses: no way out for this cut end; later journals can prove |
| 9 | list and notes agree; a frame proves | trace, whole, `younger` | nothing | the mark | **witness**, and the plan prints the proof |
| 10 | a whole mark, with anything else | `marked` | nothing more | says that it is marked | refuses for good: a marked disk is no witness |
| 11 | a mark that cannot be read | the disk cannot be read | starts (it reads no mark) | refuses | refuses: move the file away, keep it, make the mark again with `--stream NAME` |
| 12 | a note of the journal in question itself | `lost` | nothing | the mark | refuses for good for this journal |
| 13 | a file where a directory belongs, or a file outside a journal's directory other than the list | the disk cannot be read | fails if it has to note, and says: move it away or make room, start again (P2) | refuses with the same words | refuses, by the file's name |

The own journal of row 9 may end in a cut frame; an empty directory of it, or none, is row
8. A temporary file beside a whole list changes nothing. A journal's copy that is missing
on a disk of row 1 is the word of a node that never had it, as before.

## Losses without a trace

Two rows hold data that was lost and are witnesses all the same, because no byte on the
disk tells them from an honest one. The owner of the data has to accept both before the
repair is used on data that is not disposable:

- **Row 1 after a loss.** The loss took a whole copy with its directory, nothing was
  confirmed of it in a checkpoint that is left, and no daemon noted anything; or the loss
  took all of `replica-lost-v3` with it.
- **Row 9 after a later loss that changed nothing below `replica-lost-v3`.** The noting
  for it never made a durable change: no daemon saw the loss; the power went before the
  first change of the noting; or the noting failed at its first write, as on a full disk,
  and the next start could read its closure store and had forgotten the doubt. Then an own
  journal that is older than this loss has no note and proves.

## The test of all rows

`TestCl5AllRows` (`internal/recovery/tornwitness`) builds every disk that these parts
give: the note of an own older journal (missing, whole, a temporary file only, an empty
directory), of the journal that could prove, of another copy and of the journal in
question (each there or not); the list (missing, exact, without one name, with one name
too many, of format 1, half, a temporary file only); the mark (missing, whole, half); the
own journal that the frame names (whole, cut end, empty directory, missing); the copy
(with a durable frontier, with frontier 0, without one, missing); and the empty tree. For
each it asks the predicate that the plan uses (`Result.Unproved`): a disk is a witness only
if it is exactly what an honest node leaves, row 1 or row 9. So a row that was not thought
of is refused, and the two losses without a trace are the only way to a wrong cut.
`TestNotedOwnPowerCuts`, `TestRcl5d*` and `TestRcl5e*` cut the power in the notings that
lead to these rows.
