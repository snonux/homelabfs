# A node comes back on an older disk: fill it first

> **What:** how a node whose disk was set back (a snapshot, a clone, the restore of one replica) gets its later frames again before it starts,
> by the offline command `disk-fill`. **When:** before you use it, and before work on step 4 of `S01`, `BlockSetBack` or `internal/recovery/diskfill`.
> **Is the disk gone,** and the node gets a new, empty one: `--new-disk`, [Takeover part 24](../spec/Takeover/24-a-new-disk.md). The rule is the one below.
> **Sections:** The problem; For the operator; The rule; Which authority; The disk of the partner or of the sequencer; The three disks of a mistake; A damaged journal; The pictures; A run; What it refuses; What it leaves; Tests; Open. The text decides.

Task `cb5`, 2026-12-31. **Built, off by default:** nobody but the operator calls it, and it needs `all_origin_takeover`. *Decided under the owner's
delegation, the safest default each time; the owner may override.* Roles **as they are now**: **A** sequencer, **B** its partner, **C** the third node, whose disk is older. A takeover changes them.

## The problem

Every restart of C needs `takeover-start` at C. With an older disk in place it finds at `S2` or `S4` that C lacks frames, and by then the volume is closed
for good. Since `cb5` it [compares that before anything is stopped](../spec/Takeover/15-the-status-of-a-takeover.md#known-before-anything-is-stopped) and
refuses by `NEEDS_OPERATOR(disk-set-back)`. A and B go on, but C is out. (If C was cut within a write, A grants no other one until a takeover: then they only read, and C's way back is also theirs.) This command is its way back.

## For the operator

1. Stop C, and leave it down. Keep every disk that C ever ran on.
2. Find out who A and B are now. If you give them the wrong way round, the command refuses and names the node of each.
3. **After the stop of C** take a picture of the control directory of **B first, and then of A**, each with `normal-journal`: a ZFS snapshot of both datasets, or a copy. Their daemons may
   run on. A snapshot is of one moment. A copy of a disk in use is not, and can be refused for a frame that came meanwhile: then make another one. If A or B is down, take its disk as it is since its stop. **Never use a snapshot of A or B from before its loss.** The command names a certified frame of B that its picture lacks.
4. At C: `homelabfs disk-fill --config FILE --a DIR --b DIR`. It changes nothing and says what is missing. If C ran on more than one disk, add each other
   one by `--own DIR`, and the one that it ran on last by `--starts DIR` if its journals are [damaged](#a-damaged-journal). If it asks for the files of `takeover-base`, bring them first ([how](../spec/Takeover/21-a-node-that-comes-back.md#the-return)).
5. The same with `--confirm`. If it is stopped in the middle, give it again **with the same pictures or newer ones**; until it is through no daemon starts there.
6. Start C's replication. If the volume was never taken over, bring C back by [`takeover-start --stops-recorded`](../spec/Takeover/22-nodes-that-start-again-under-a-mount.md).
   Behind a takeover C follows the other two by itself. The command says which of the two it is.
7. Never start C on one of its other disks again.

If C's last disk is still whole, and C did not run on another one since, that disk goes back in its place and nothing has to be filled.

## The rule

Each frame is a file with the same bytes in the journal of its writer (`origin-v3`) and in each copy (`replica-v3`). A disk is filled when it has, for every journal
of the authority, each frame that one of the disks has. Both kinds are filled, its own journals and its copies.

**Why nothing is lost that a client was told of.** C tells its client of a change only once it has A's certificate for it. A writes that certificate to its own
journal before it sends it, and it names C's choice, the last frame of the write; the others lie before it in the same journal. So:

- **Each frame that a certificate names has to be there after the fill.** This is checked, not taken for granted. One that no disk has refuses all of it.
- The same holds for each frame that C itself confirmed: its receiver checkpoints name frames of A and B. Without them the disk would look as if it had lost them.
- What A and B say of each other's frames does not count. They write on, and C gets the rest from them as ever.
- What only C's lost disk had was never certified. No client was told of it, and it has no effect (`S4`).

**So both A's disk and B's are needed.** If A's is lost for good, an older disk of C cannot be shown to be complete: it stays out.

**A completes its copy at once when C is gone.** A keeps the last frames of C in RAM first and used to write them down with the next traffic. With C away for two seconds, A's catch-up
round now writes what it still holds (`copyFiller.fillGone`), so a picture from a moment later has them. If A lost its power in that moment, the check above says so.

**The write under way too.** A certifies a write before C gives its result. If C is gone in between, A's disk names C's choice, and nobody was told of the write. A writes that frame down in the
same round, else that name would refuse C's disk for good.

## Which authority

A takeover leaves the installed authority file as it is, and puts the successor and the kept activation beside it. So the command takes **the newest activation that one of the disks keeps**, or the
installed authority if there is none. Each node keeps it before it serves, so no client was told of anything under one that nobody kept. Then:

- the disks of A and B both have to show exactly that one, and every disk has to be of its line. A picture from before a takeover is refused;
- C's disk has to have that authority or the one right before it, and its files. An older one gets them from `takeover-base` first. **A disk from before more than one takeover is refused,** as a node only follows the authority
  right behind its own ([limit](../spec/Takeover/21-a-node-that-comes-back.md)): take a later snapshot of C, or [a new disk](../spec/Takeover/24-a-new-disk.md);
- only the journals under that authority are filled and compared. The ones before it are in the base.

**The disk of the partner cannot be filled,** nor that of the sequencer. Behind a first takeover those are the two nodes that were left, and the third node is the old A. They come back [another way](#the-disk-of-the-partner-or-of-the-sequencer).

## The disk of the partner or of the sequencer

**It needs no fill. The volume is taken over without that node, and it comes back on the older disk as the third one.** What the disk lacks of the old authority is in the base, which the other two made without it, and it never wrote under the new one.
Each start on it, also one by mistake, is over with the old authority. Here **X** is that node.

1. **Do not restart A** if X is the partner. The daemon that the authority names is the only one that can stay the owner. If it ended, X is needed for the next takeover, and its older disk is refused.
2. Stop the daemon of X and leave it down. Keep every disk of X until step 7 is through. If X did not start on the older disk yet, put its last disk back in its place. Then this is no more than a node that was stopped: go on [as for that](../spec/Takeover/21-a-node-that-comes-back.md), for A with the takeover at C.
3. Look at the older disk. Both datasets have to be of one moment, from a snapshot and not from a copy of a disk in use. If it has `normal-journal/replica-lost-v3`, take another one: **nothing clears that trace, and a node with it is never one of the two nodes of a takeover again.**
   A start on a disk of which only the journal was set back writes it too.
4. **Which authority has the disk?** It has to be the one of now, as a node only follows the authority right behind its own. **If the disk is from before the last takeover,** bring it the two files of `takeover-base` now, start X, and wait until `replication-lag` there says `SAME` as `authority` under
   `etcd`: it keeps the authority only when it runs. Then stop it again, and look for the trace of step 3 once more. (`disk-fill` without `--confirm`, given before those files are there, says if the disk is from before the last takeover, and changes nothing.) *Behind step 5 it is too late for that:* etcd names the new authority alone, and X could never come back on this disk. One from before two takeovers cannot be used: take [a new disk](../spec/Takeover/24-a-new-disk.md).
5. The takeover without X. Where the broker has a stop of each earlier start of X's guest, add `--stops-recorded`.
   - *X is the partner B:* at A, [`takeover-start --owner-stays`](../spec/Takeover/23-a-new-partner.md#for-the-operator).
     If it is refused by `frame N … is not in A's memory`, its advice needs B's *last* disk. A and C go on; there is no way to a new partner then.
   - *X is the sequencer A:* at C, `takeover-start` with A as the lost node.
6. When it says `FINISHED`: the two files of the new `takeover-base` to X, then start its daemon ([how](../spec/Takeover/21-a-node-that-comes-back.md#the-return)). Never start X on one of its other disks again.
7. With all three up, `takeover-plan` at X. **Only if nothing stands there against its disk does the volume bear the next loss.** Else X only keeps copies: keep every disk of it.

If X is the partner and A ended before the takeover of step 5 is through, **no command opens the volume again** unless X's last disk is still there and X never started on the older one. What is left is
[accepted loss](../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md). That case is [open](#open). A snapshot set of after the older disk's moment has lost X's part by `zfs rollback -r`; nothing prints that here.

## The three disks of a mistake

C ran on disk 1, was started on the older disk 2 by mistake, and maybe there is disk 3, from before both. Each start of C has its journal only on the disk it ran on, and in the
copies of A and B as far as they came.

- **The one to fill is the disk that C ran on last,** here disk 2, with `--own` disk 1. The promises and answers that C gave to a takeover lie there. A disk of `--own` that has one
  which the filled disk lacks is refused, with the words to swap them.
- A disk from before the mistake can be filled too, with each later one as `--own`, as long as none of those has a promise or an answer that it lacks.
- **A start without a journal:** the disk gets the record of the start (`incarnations`), and the command prints it. It is allowed only if A granted that start nothing. With a grant the
  journal has to be on some disk.

## A damaged journal

*2027-01-01, `br3`.* C's journal is damaged, and that is found as C starts: `WAITING(discovery)`, or `NEEDS_OPERATOR(replica-lost)` with a trace that nothing clears. A disk from before the damage does not know
that start, and a node with `--ordered` keeps its starts as a chain, in which none may be missing. So:

1. Stop C. **Keep the damaged disk,** or a copy of its control directory. `normal-journal` is not needed there.
2. Put the older disk in its place, both datasets of one moment, and fill it with `--starts DIR`, where `DIR` is the damaged one.

Of that disk no journal is read, damaged or whole. It gives the starts, and its join records. What it
ran under (the authority) is compared as of any other disk. Each frame of C that a certificate names still has to be on one of the other disks.

**The chain of starts.** With `all_origin_takeover` only the first start has `--ordered-formation-dir`. Each restart is an ordinary one: it has a record, but no place in the chain, and nothing under that key asks for one. So:
- every start that a disk, a join record, a grant of A or the mark of an earlier fill names has to be on a disk of C that is named, or the fill is refused;
- a start with a place there gets it here too (a node that once ran with `--ordered-restart-port` has more than one). All others are only recorded, also behind an ordinary start on this disk. The next ordinary start goes on; an ordered one is refused behind an ordinary one;
- a chain that is not whole refuses the fill, on this disk and on each that is named: the place can be the last trace of a start. Two chains that went different ways give each other nothing.

*Left (the review's second look):* a disk that was made by `--new-disk` has no chain, and naming a disk with one by `--own` is refused there, with a wrong reason ("from within the first start"). And two named disks whose chains fork, which only a fill by a build of 2027-01-01 can have made, can refuse the fill for good; then begin anew from the same snapshot.

*2027-01-02.* Since 2027-01-01 a fill was refused if the older disk itself had an ordinary start behind it, which `TestLabOlderDiskThreeVMs` found. A single start without a place was then taken for one that was cut off, and got one; the [review](../reviews/REVIEW-jr3-ordinary-starts.md) showed where that led.

**If C gave its word to a takeover there, and the older disk does not have that, the fill is refused:** a promise, an answer to any step, a report that it sealed. Such a word can rest on the damaged journals. **Never leave `--starts` out because it was
refused, and always name that disk if C was started on it:** without it the command cannot know. Two things of the damaged disk are neither compared nor told: what C did there as the *controller* of a takeover (`asks-v1`, `transition-v1`), and its floors
(`fence-floor-v1`, `gate-v1`, the counters in `promise-v1`), which [stay as old as the older disk](#what-it-leaves).

A fill that was stopped needs the same disk again. Its mark names the starts that it wanted to bring, so none is forgotten. If that disk is gone by then, begin anew from the
same snapshot, as the older disk was before the fill.

An undamaged disk is named by `--own` and not by `--starts`, as its frames count, and its starts too. The disk of `--starts` has to be writable, or a copy, for its lock.

## The pictures

A picture of A from *before* C's stop can lack the last certificates, and then the check does not know that they exist. The command cannot see when a picture was made, so the order is the operator's.
What it can see, it refuses:

- **A's own journal ends in A's picture below a copy of it** on another disk. A writes each frame before anybody else has it, so that picture is the older one. This is why B's is made first;
- a frame of C that a certificate names, or one that C's own results and checkpoints name, and that no disk has;
- a journal of A or B that ends below what an earlier fill of this disk knew. Its marks say how far each one goes. C's own journals need no such mark: A's certificates are all there again, and they name what counts.

And when C comes back, `takeover-start` compares its disk with the word of both other nodes before anything is stopped, **also of the one that is given up, if it still answers** (`takeover.setBackByLost`). If A certified more than C
has now, it refuses. Then give the command again with a newer picture.

**What is left:** a picture of A from before C's stop, no copy anywhere that goes further, and A lost for good before C is back. Then nothing shows the gap. B does not close it: for a write of C it is A that accepts, and B gets the
frames about a second later. So keep to the order of the steps.

## A run

In this order, each step synced before the next: the mark `disk-fill-begun-v1`, the starts that the disk does not know, the join records, the frames of each journal in their order
(each from a spool file by rename), then all disks are read once more, whole. Only if nothing is missing then comes `disk-fill-v1` with what was done, and the first mark goes. For a new disk it names every launch of the lost one, for `rollback-state`.

*How long:* each frame is synced on its own. In an emulated VM 3,061 frames (16 MB) took about 3 minutes, more than one of them for the second reading. A disk that lacks a million frames takes hours.

The locks of the control directory and of the journals are held, also those of each `--own` disk. While the first mark is there, no daemon of this version starts on the disk
(`cluster.ErrFilling`). An older version does not know the mark; do not start one on it.

## What it refuses

Each with nothing written:

- a disk of another cluster or node, or of an authority that does not fit ([above](#which-authority));
- a directory given twice, one whose `normal-journal` is empty (not mounted, or not in the picture), an `--own` disk under a daemon, a disk that was shut, or one that is half filled;
- with `--new-disk`: a directory that is not new, or another disk by `--own`;
- two disks with different bytes for one frame, a hole, damage, first frames that were released, an end that was set aside, the trace of a loss (`replica-lost-v3`);
- half a frame at the end of a copy that no other disk has whole, or that begins another frame than the whole one. **At the end of a journal of its own it stays where it is** if nobody has more: it was never written whole, and
  [a takeover leaves it out](../spec/Takeover/13-building-the-messages.md#an-end-that-was-never-written). But if A or B has the beginning of that frame as well, C once had all of it, and the disk is refused;
- a frame that is named and on none of the disks (`ErrMissing`), or a grant to a start whose journal is nowhere;
- a takeover against this authority that A or B answered and this disk does not know: C may have answered it on a newer disk, and that one is to be filled. If it is gone for good, C gets a new one: `--new-disk` [goes on](../spec/Takeover/24-a-new-disk.md#a-disk-that-is-lost-within-a-takeover), up to `I1` of that takeover;
- transactions (`all_origin_transactions`, or a frame of one), `all_origin_nfs_lab_restart`, `all_origin_restored`, a start that is missing on a node with `--ordered`, if no `--own` or `--starts` disk knows it, and a chain of starts that is not whole;
- A or B as the node to fill ([their way](#the-disk-of-the-partner-or-of-the-sequencer));
- too little room: what is missing and 64 MiB.

## What it leaves

- The birth record does not name the filled frames, and the two marks are names that `journal-repair-tail` and `journal-witness` do not know. So both refuse this disk, as before the fill.
- The snapshot book, the audit log, promises and answers are not touched. (The promise of a takeover that A or B knows is brought if the disk lacks it. The mark of a *new* disk names the takeovers that they answered.) **A snapshot set that the book of A or B has and C's does not is printed:** C's part of it may be gone, so nothing is restored from there.
  New sets count C as ever.
- The floors of the guests (`fence-floor-v1`), what the etcd gate saw (`gate-v1`) and the counters that the node read there (`promise-v1/…hfsc`) stay as old as the disk. The gate's word matters only if etcd was set back as well, and a floor only if the store of the broker was.
- Checkpoints are not copied. C makes its next one itself.

## Tests

- `internal/recovery/diskfill`: a stop behind each write and the command given again; the fill from A and B alone; a journal of several segments; half a frame; about 30 refusals; older pictures the second time; a start without a journal;
  the chain of a damaged disk, with a stop behind each write (`TestTheStartsOfADamagedDisk`), what of it is refused (`TestStartsThatDoNotFit`), and ordinary starts on any of the disks (`TestOrdinaryStartsNeedNoPlace`, and the attacks of the review, `TestReview*`, with random disks, stops and second fills).
- With real daemons (`internal/daemoncli`): `TestAnOlderDiskIsFilledAndComesBack` (step 4 of [`S01`](../spec/Simulation/05-placement-and-snapshots.md#s01-restore-one-old-replica-versus-intentional-whole-closure-rollback)),
  `TestTheDiskFromBeforeADamageIsFilled`, `TestADiskThatCRanOnByMistakeIsFilled`, `TestTheDiskFromBeforeAMistakeIsFilled`. Each ends with C back over a takeover, every answered write read there, and a new snapshot set that restores.
  Behind a takeover: `TestAThirdNodeIsFilled`, up to a second takeover that it leads, and `TestAPartnerIsNotFilled`. A cut within a write: `TestCIsGoneInTheMiddleOfAWrite`.
- In three VMs with ZFS (`TestLabOlderDiskThreeVMs`, 30 min, 2026-12-31, passed, and again on 2027-01-02, 16 min): C lost its power under writes, went back by `zfs rollback`, started there and was refused. It was filled in 78 s from received read-only snapshots of B
  and A, which ran on, and led the takeover, `FINISHED` 14.5 minutes behind the command. Every confirmed write was read there.

- The partner and the sequencer: `TestAPartnerOnAnOlderDiskComesBack` (its daemon down, or still running on the older disk; with a fill behind the takeover and without one) and `TestASequencerOnAnOlderDiskComesBack`. Each node then leads a takeover from that disk, with every answered write.
  A partner's disk from before the last takeover, with step 4: `TestAPartnerOnADiskFromBeforeTheLastTakeover`.
- The partner in three VMs with ZFS (`TestLabOlderPartnerDiskThreeVMs` in `tools/cloud/takeover.sh`, 50 min, 2026-12-31, passed): B lost its power under writes, went back by `zfs rollback` and started there; the takeover at C was refused. `--owner-stays` was `FINISHED` 14 minutes
  behind the command. B came back on that disk without a fill, A lost its power, and B led the next takeover in 21 minutes, with every confirmed write.

## Open

- Transactions: `disk-fill` does not know what their frames name.
- A partner that started on an older disk, and an A that ended since. The first step could be a partner whose missing starts are all on its own other disks.
- C's daemon could ask A and B itself. That is the online way, some 3,000 lines (`hb5`).
