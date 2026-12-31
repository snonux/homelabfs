# A node comes back on an older disk: fill it first

> **What:** how a node whose disk was set back (a snapshot, a clone, the restore of one replica) gets its later frames again before it starts,
> by the offline command `disk-fill`. **When:** before you use it, and before work on step 4 of `S01`, `BlockSetBack` or `internal/recovery/diskfill`.
> **Sections:** The problem; For the operator; The rule; The three disks of a mistake; The pictures; A run; What it refuses; What it leaves; Tests; Open. The text decides.

Task `cb5`, 2026-12-31. **Built, off by default:** nobody but the operator calls it, and it needs `all_origin_takeover`. *Decided under the owner's
delegation, the safest default each time; the owner may override.* Roles: **A** sequencer, **B** its partner, **C** the third node, whose disk is older.

## The problem

Every restart of C needs `takeover-start` at C. With an older disk in place it finds at `S2` or `S4` that C lacks frames, and by then the volume is closed
for good. Since `cb5` it [compares that before anything is stopped](../spec/Takeover/15-the-status-of-a-takeover.md#known-before-anything-is-stopped) and
refuses by `NEEDS_OPERATOR(disk-set-back)`. A and B go on, but C is out. This command is its way back.

## For the operator

1. Stop C, and leave it down. Keep every disk that C ever ran on.
2. **After that** take a picture of the control directory of A, with `normal-journal`, and one of B's: a ZFS snapshot of both datasets, or a copy. Their daemons may
   run on. If A or B is down too, take it from after its stop.
3. At C: `homelabfs disk-fill --config FILE --a DIR --b DIR`. It changes nothing and says what is missing. If C ran on more than one disk, add each other
   one by `--own DIR`.
4. The same with `--confirm`. If it is stopped in the middle, give it again; until it is through no daemon starts there.
5. Start C's replication, and bring it back by [`takeover-start --stops-recorded`](../spec/Takeover/22-nodes-that-start-again-under-a-mount.md).
6. Never start C on one of its other disks again.

If C's last disk is still whole, and C did not run on another one since, that disk goes back in its place and nothing has to be filled.

## The rule

Each frame is a file with the same bytes in the journal of its writer (`origin-v3`) and in each copy (`replica-v3`). A disk is filled when it has, for every journal
of the authority, each frame that one of the disks has. Both kinds are filled, its own journals and its copies.

**Why nothing is lost that a client was told of.** C tells its client of a change only once it has A's certificate for it. A writes that certificate to its own
journal before it sends it, and it names C's choice, the last frame of the write; the others lie before it in the same journal. So:

- **Each frame that a certificate names has to be there after the fill.** This is checked, not taken for granted. One that no disk has refuses all of it.
- The same holds for each frame that a node confirmed: C's receiver checkpoints name frames of A and B. Without them the disk would look as if it had lost them.
- What only C's lost disk had was never certified. No client was told of it, and it has no effect (`S4`).

**So both A's disk and B's are needed.** If A's is lost for good, an older disk of C cannot be shown to be complete: it stays out.

**A completes its copy at once when C is gone.** A keeps the last frames of C in RAM first and used to write them down with the next traffic. With C away for two seconds, A's catch-up
round now writes what it still holds (`copyFiller.fillGone`), so a picture from a moment later has them. If A lost its power in that moment, the check above says so.

## The three disks of a mistake

C ran on disk 1, was started on the older disk 2 by mistake, and maybe there is disk 3, from before both. Each start of C has its journal only on the disk it ran on, and in the
copies of A and B as far as they came.

- **The one to fill is the disk that C ran on last,** here disk 2, with `--own` disk 1. The promises and answers that C gave to a takeover lie there. A disk of `--own` that has one
  which the filled disk lacks is refused, with the words to swap them.
- A disk from before the mistake can be filled too, with each later one as `--own`, as long as none of those has a promise or an answer that it lacks.
- **A start without a journal:** the disk gets the record of the start (`incarnations`), and the command prints it. It is allowed only if A granted that start nothing. With a grant the
  journal has to be on some disk.

## The pictures

A picture of A from *before* C's stop can lack the last certificates, and then the check does not know that they exist. The command cannot see when a picture was made, so the order is the operator's.
Two things stand behind it:

- C's own disk, or a newer copy at B, names frames that such a picture lacks: refused as missing.
- The comparison before `C1` is made again when C comes back, against what A or B has at that time. If A certified more than C has now, it refuses, with nothing stopped. Then
  give the command again with a newer picture. If A is lost, `S2` compares with B, and B accepted each write before A certified it.

## A run

In this order, each step synced before the next: the mark `disk-fill-begun-v1`, the starts that the disk does not know, the join records, the frames of each journal in their order
(each from a spool file by rename), then all disks are read once more, whole. Only if nothing is missing then comes `disk-fill-v1` with what was done, and the first mark goes.

The locks of the control directory and of the journals are held, also those of each `--own` disk. While the first mark is there, no daemon of this version starts on the disk
(`cluster.ErrFilling`). An older version does not know the mark; do not start one on it.

## What it refuses

Each with nothing written:

- a disk of another cluster or node, or with another authority. If a takeover came since, C gets the new one by `takeover-base`, and its old journals are over;
- a directory given twice, one whose `normal-journal` is empty (not mounted, or not in the picture), an `--own` disk under a daemon, a disk that was shut, or one that is half filled;
- two disks with different bytes for one frame, a hole, damage, first frames that were released, an end that was set aside, the trace of a loss (`replica-lost-v3`);
- half a frame at the end, unless another disk has that frame whole and beginning with the same bytes;
- a frame that is named and on none of the disks (`ErrMissing`), or a grant to a start whose journal is nowhere;
- a takeover against this authority that A or B answered and this disk does not know: C may have answered it too, on the disk that is gone;
- transactions, `all_origin_nfs_lab_restart`, `all_origin_restored`, starts kept as a chain (`--ordered`) of which one is missing;
- A or B as the node to fill;
- too little room: what is missing and 64 MiB.

## What it leaves

- The birth record does not name the filled frames, and the two marks are names that `journal-repair-tail` and `journal-witness` do not know. So both refuse this disk, as before the fill.
- The snapshot book, the audit log, promises and answers are not touched. **A snapshot set that the book of A or B has and C's does not is printed:** C's part of it may be gone, so nothing is restored from there.
  New sets count C as ever.
- Checkpoints are not copied. C makes its next one itself.

## Tests

- `internal/recovery/diskfill`: a stop behind each write and the command given again; the fill from A and B alone; a journal of several segments; half a frame; about 20 refusals; a start without a journal.
- With real daemons (`internal/daemoncli`): `TestAnOlderDiskIsFilledAndComesBack` (step 4 of [`S01`](../spec/Simulation/05-placement-and-snapshots.md#s01-restore-one-old-replica-versus-intentional-whole-closure-rollback)),
  `TestADiskThatCRanOnByMistakeIsFilled`, `TestTheDiskFromBeforeAMistakeIsFilled`. Each ends with C back over a takeover, every answered write read there, and a new snapshot set that restores.

## Open

- C's daemon could ask A and B itself. That is the online way, some 3,000 lines (`hb5`).
