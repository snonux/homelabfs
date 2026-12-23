# W3 lease holder in the daemon (task hb5): design

> **Summary (not normative; the text below decides).** What: a proposal, not
> built: who may allow a trim in `replication-serve`, what must exist first and
> in which order, the five rules for a successor beside a cut-off node, what hc5
> must deliver, and the rule for the checkpoint budget (sc5). When: before
> building hb5, hc5, sc5 or qb5, or the room for a snapshot set. Sections: what
> hb5 delivers, the open points, order, the one-way door, a restart of A or B,
> survey, archive, free space, a successor beside a cut-off node, hc5, sc5,
> snapshot sets, decisions, open.

2026-12-23. [Part 2 of the second gb5 review](https://github.com/snonux/homelabfs/blob/gb5-review-2/REVIEW-gb5-2.md)
is worked in. Steps 1 to 6 below may be built; **step 8, the first real trim, is
blocked** until the rules are in the code. Their simulation exists and passes. sc5 is
built on `sc5-quiet-receiver`, not reviewed yet.

## What hb5 delivers

A new key, `all_origin_reclaim`, off by default. It needs `all_origin_retention`
and `all_origin_snapshot_holder` (the producer needs the barrier's gate). It has two
values: `report` shows what would go, `trim` deletes. With it

1. A runs the [checkpoint producer](Checkpoints-W3-producer.md);
2. every replica holds the published checkpoint and its archive;
3. every node has a `RetentionLeaser`, so gb5's trims run on each stream it holds;
4. `replication-lag` names the category or node that holds a stream back.

**Not in hb5:** resync, trims after a change of S or R, more than one volume. The key
is refused together with `all_origin_transition`, `all_origin_accept_loss` and
`all_origin_emergency_apply`: each can start an obligation that no survey sees.

**All nodes or none.** A alone cannot trim for long. Its release needs a
checkpoint from B and C, and theirs stop when their own streams are never
trimmed. So the first useful step trims at every node.

## The open points, and which hb5 needs

Numbers are those of
[Before any lease holder](Checkpoints-W3-daemon-wiring.md#before-any-lease-holder).

| Point | Needed | Why |
|---|---|---|
| 16 F7, a copy's directory | **done** on `gb5-f7` | rule 2 relies on what a copy confirmed. The evidence directories named there come before step 8 |
| 1 survey | **first** | without a source nothing goes; with a wrong one the wrong frames go |
| 2 installs excluded | on the trimming node: there already | every pass holds the `authorityLease` (`retentionGC.passOn`). Other nodes: the [five rules](#a-successor-beside-a-cut-off-node) |
| 3 archive on more than A | **first** | else each node trims against one disk |
| 4 producer 2, 3, 7, 10 | **first** | inventory and promise; distribution; where a guest's write waits; a stream full at an install |
| 4 **producer 4** | **first** | without it [every restart of A or B](#a-restart-of-a-or-b) ends all trims |
| 9 denials reach the origin | **first** | each `BUSY` of a capture keeps room at its origin until the origin's stream is full |
| 9 room for a snapshot set | **first** | [below](#room-for-a-snapshot-set) |
| 10 sc5 | **first** | [below](#sc5-the-checkpoint-budget) |
| 10 hc5 | **first** | it must remove the limit of 64 restarts, not only name it: [below](#what-hc5-must-deliver) |
| 11 qb5 | **first** | the current stream: after a snapshot A's own stream keeps everything. Earlier streams: with hc5 |
| 12 torn earlier journal | **before the crash tests** of step 8 | any kill in the middle of an own frame leaves one, and it stops all trims |
| 14 F6; back to no key | step 5, again after step 8 | the way back changes with the first trim: [below](#the-first-trim-is-a-one-way-door) |

## Order

| Step | Content | Proves |
|---|---|---|
| 0 | F7 | a confirmed copy survives a kill and a power cut |
| 1 | sc5 | a quiet replica confirms on, within a bound |
| 2 | room for a snapshot set; qb5 for snapshot records | a set that began can end; A's stream can be trimmed afterwards |
| 3 | hc5 as listed below; a way out for a torn journal | any number of restarts, also after a kill inside a frame |
| 4 | denials to the origin; the write's wait at the frontend; the producer goes on after a restart of A or B | a capture costs no room and no I/O error; checkpoints do not end with a restart |
| 5 | producer behind the key, archive on every replica, free-space limit, **no lease** | checkpoints verify on three nodes, after restarts too; key off again: as before |
| 6 | survey behind the key, `report` only | what would go and what blocks it; still nothing deleted |
| 7 | **simulation** of the five rules (built); the named refusal of trimmed streams | nothing a successor needs is lost; red with each rule undone |
| 8 | the lease: first current own streams, then earlier ones, then copies | trims on three nodes; crash and failed sync at each step; key off again |
| 9 | lab run, disposable volumes | a real disk and a real crash |

Steps 1 to 4 do not depend on each other. Nothing deletes before step 8. The
simulation needs none of the steps before it, so it was built first; the lease of step 8 has to pass it in place of
the model.

## The first trim is a one-way door

`recovery.ScanStream` reads every stream from frame 1. On a trimmed stream it fails.
That loses nothing, but takeover, the restart driver's scan and loss handling then
do not work for this volume, **also after the key is turned off again**. Refusing
the keys together is not enough. Before the first trim there must be:

1. **A named refusal.** Each reader that starts at frame 1 returns one error, "this
   volume was trimmed", and changes nothing. The mark must outlive the streams, since
   hc5 removes whole ones. `origin-reclaim-v3/` is made durable before the first trim
   and never removed, so its presence is the mark; `report` must not create it.
2. **A start at the anchor.** Later, and before the key may stand beside the
   transition keys: recovery reads up to the anchor from the archive and the rest from
   the stream, and checks the join against the anchor's `LastHash`. Not part of hb5.
3. **The operator is told first.** `trim` is refused on a volume that has not run with
   `report` before. The report and the key's text both say that the way back is
   closed.
4. **A test of the way back**: key off at step 5 (nothing trimmed: everything as
   before) and again after step 8 (the daemon starts and serves; recovery refuses by
   name).

## A restart of A or B

An authority names the launches of A and B, so each restart of one needs a new
authority with another hash. As things are, no trim ever runs after it:

- the producer does not succeed a checkpoint of another authority
  (`errCheckpointLineage`), so it publishes nothing more;
- a survey that answers `MEMBERSHIP` and `REPLICA` for removed nodes only "under the
  first authority" answers `UNKNOWN` from then on.

**The rule for both.** A checkpoint may be succeeded, and both categories are `NONE`,
when **S, R(v), the generation, the configuration and the epoch are unchanged in
every authority from the first one to the installed one.** The proof is the chain of
authorities. **It does not exist yet:** a `NormalAuthority` does not name the one
before it, and a node keeps only the installed file. So step 4 also needs a record,
written durably at every install before the authority is used: the new authority, whole,
and the hash of the one before. A node that missed an install has a gap and asks the
others for that record. A gap that nobody fills, or a change in any link, is `UNKNOWN`.

The producer must also show that A's new view continues the old checkpoint: it
starts at the committed baseline of the new authority, which must include the old
cut. `closure.Capture` starts at K + 1 there, where the verifier wants 1 (producer,
"Not done" 4). Tests: A alone, B alone and both restart, before and after a trim,
and the next checkpoint and trim follow.

## Survey

`CheckpointLeaser` answers for A's current own stream. What is missing is an
answer from **every node of S**, for each stream and category:

- The trimming node asks each node of S. The answer names the asker, its launch,
  the authority hash, the checkpoint D and, per stream, eleven floors. A missing
  answer, or one for another launch, authority or D, is `UNKNOWN`.
- **`NONE` only after looking, in this launch.** What lives on the disk is looked for
  there; what lives in memory needs a live answer of the part that has it. A failed
  look is `UNKNOWN`. A constant `NONE` in the code is not allowed: it would stay
  when somebody wires the feature.
- **Nobody is asked while the own stream's lock is held.** The survey and the wait for
  A's lease end before `Exclusive` begins. Otherwise a lost connection stops every
  write of that node.

| Category | Own stream, current | Own stream, earlier | Copy | From what |
|---|---|---|---|---|
| ORIGIN | the node | the node | the stream's creator | its sender's live view: what it still owes |
| REPLICA, present ones | the node | the node | the node | the replicas' checkpoints it holds |
| REPLICA, removed ones; MEMBERSHIP | A | A | A | the chain of authorities ([above](#a-restart-of-a-or-b)) |
| CATCHUP, transfer | every node | every node | every node | **live**: delivery sessions, stage holder; and stages on the disk |
| HOME, TRANSACTION, RESULT | A | A | A | A reads every frame up to N in its own stream or its copy, and its baseline |
| SNAPSHOT, BACKUP | A | A | A | `snapshotServe.Pins` |
| PITR | every node | every node | every node | its place on the disk: anything there is `UNKNOWN` |
| RECOVERY | the node | the node | the node | own-stream evidence; for a copy its own checkpoint of it |
| RECOVERY, holds | every node | every node | every node | **live**: takeover, resync; and their logs on the disk |
| CHECKPOINT | A | A | A | its authority lease: no capture runs |

One transaction frame stops the trims of its stream for good, since no baseline says
that it is settled (`plainFrame`). The report must name it, with its sequence.

**Between the answer and the last unlink** something could begin that needs the
frames. No lock is held across nodes, since a lost session would leave it in
doubt. In hb5's scope only A begins such work (a capture, a snapshot, an install),
so A gives out the lease for all nodes, one at a time, inside its own authority
lease. For a node that no longer answers, the five rules hold.

## Archive

E1 says that the archive holds the frames, not where. **E1 itself must be changed:**
before a node unlinks, the checkpoint D and every artifact it names for that stream
are durable on every replica of the volume, and each has verified them there. With a
replica away nothing is trimmed, which is so already: it cannot discharge the
release.

- Transfer: the staging protocol of the receiver (`StageRequest`, `StageChunk`,
  `NewStageHolder`) already pulls the artifacts of D by digest and resumes. It
  has no transport yet; the bulk connections of gb5 carry it.
- Each replica keeps them in its own `closurestore`, with the same rule: a pointer
  never names bytes that are not durable. It answers "D held" for its present
  launch only, after reading the bytes back.
- `VerifyArchive` runs on the trimming node, against its own disk.

**What may ever be removed.** Archive artifacts: never, without a new rule for
compaction, since they are the only source of trimmed frames. Old manifests: never
either, since `VerifyArchive` walks back through them. Later, by each node on its own
disk: old baselines, `tmp-` files, and artifacts that no manifest names; but none
that a release, a snapshot set or a running stage names. Not in hb5.

**Two new control messages**, the survey's question and answer and the frame for a
stage piece, are an exception in [Direction](../Direction.md), item 5, and need their
line there when they are built. Exactly these two; not hidden in PROGRESS. Each has a
version and a strict decoder; an answer is bound to asker, launch, authority and D;
pieces go on the bulk connection; nothing is sent to a node that has not shown that it
knows them, since an unknown message ends the session (F2).

## Free space

A trim bounds the streams, not the disk: each frame then lies in the archives of
three nodes for good. Archives and journals share a disk, so the archive must stop
before it takes the room for writes.

- **The limit.** Before each capture A asks for the free space of the file system that
  holds the journals. The producer stops when less than the limit would be left after
  the artifacts of this capture. Default: 10 % of the file system, at least 4 GiB. An
  unknown value stops it too.
- **On every node.** A replica checks the same before it takes a stage piece. If it
  refuses, "D held" is never answered and nothing is trimmed against D.
- **Named.** `replication-lag` shows `free_space` as the reason, the node, and both
  numbers.
- **A snapshot set** is refused before `REQUESTED`, not at its capture.
- **The way out** is more disk. Trims against checkpoints that every replica holds go
  on; they need no new artifact.

## A successor beside a cut-off node

A successor authority **can** be installed while a cut-off C still trims under the
old one: a restart of A and B with a new authority file is enough, and C may have its
lease and every confirmation by then. No message can stop it. So a trim must take
nothing that a successor could need. That holds with these rules, each of them
needed:

1. **Archive first.** No unlink before D and its artifacts for that stream are durable
   and verified on every replica.
2. **Release confirmed first.** No unlink before every replica has confirmed the
   release frame (`ErrNotDischarged`). So each old replica has C's release durably in
   its copy of C's stream before the first frame goes, and a successor can find out
   what may be gone without asking C. A confirmation counts only in the authority of
   the lease: after the cut C gets no new one from a successor. The sessions do this
   already, since both sides' manifests must name one authority (`PeerManifest`).
3. **A successor reads the releases first.** Before it captures, begins a snapshot set
   or serves a takeover, it treats every frame up to the highest release in its copies
   as gone at that node. It takes such a frame from its own archive, or refuses. A pin
   at or below a release is refused. **A copy that was trimmed itself has lost
   releases**, so then everything that the own archive covers counts as gone.
4. **A forgets nothing when C is silent, and does not wait for it.** A frees its own
   lease, else one cut-off node blocks every install. It counts everything it granted
   as released. This is needed while A goes on in the same authority: C may come back
   there with its old lease and still get its confirmation. The memory need not be
   durable, since after a restart rules 2 and 3 give it. The daemon's pass uses only
   confirmations from before its lease (`gcTrim.config`), and then this memory is a
   second guard. The rule stays, so that nobody has to know about that detail.
5. **A node without the old copies or the archive** (a new member, a replaced disk)
   counts as a replica only after a resync from an archive. Until then all trims stop
   and it begins none of the work of rule 3. After the resync everything that this
   archive covers counts as gone: it has the archive, but not the releases.

Three parts go beyond the review's text and came up with the simulation: the authority
of a confirmation (2), a trimmed copy (3), and what a resynced node may believe (5).

**The simulation:** `internal/retention/successor_test.go`. Streams, receivers, closure
stores and `retention.Trim` are the real ones, on disks that lose whatever was not
synced. The lease, the successor and its reads are models of the rules.

- C trims its own stream or its copy of A's, and is cut off at each step: every
  message, every change of its disk. A goes on, or A and B restart under a successor,
  killed, with a power cut at one or both, or with a new disk at one. A capture and a
  snapshot set begin at once. C comes back at a later step, alive or after a power cut.
- **The oracle knows no rule.** What a node counts on in C's stream must be there, what
  it takes from its archive must verify, nothing waits for C, and C can finish at the
  end.
- **Each rule undone fails**, the three added parts too. The grant's memory (4) and the
  authority of a confirmation (2) are needed only where a pass waits for confirmations
  under its lease.
- By default the return is sampled; `HFS_SUCCESSOR_FULL=1` tries every pair of steps.
- **Not shown:** the content of a baseline, a resync of the copies (with a new disk the
  trims stay stopped), earlier own streams, trims at A and B at the same time, more
  than one checkpoint in flight, a change of S or R, real sessions.

## What hc5 must deliver

hb5 needs **the limit removed**. A name for the state is not enough: an earlier
journal keeps its evidence for good and never goes, so on main the 65th restart stops
all trims whatever is reported.

**State of `hc5-many-journals` at `55161e2d`** (from reading its documents, not
reviewed): items 1 and 5 are done, and of item 2 the checkpoints of present origins,
LOST included. **Missing: the rest of item 2, items 3 and 4, and the proof with
restarts of every node.** The limit is so moved, not removed: from 64 journals of a
node to 4096 streams of all nodes in an epoch, with an alert. At 4096 all trims stop
again. Its room for a snapshot set is what step 2 asks for.

1. **No fixed number of earlier journals.** `maxEarlierJournals` (64) no longer
   refuses one. How many are open at once may stay bounded; each is still opened,
   delivered and trimmed in turn. One that cannot be read still refuses all trims.
2. **The evidence moves to the current own stream**, for each kind that pins an earlier
   one ([list](Checkpoints-W3-daemon-retention.md#own-stream-evidence)): the latest
   checkpoint of each foreign stream, also of an origin that left S; the `ReplicaPolicy`
   chain; snapshot records that the book does not hold durably. The old frame may go
   only when the new one is durable.
   - **LOST must survive the move.** The first new checkpoint of a short copy names
     what is still there. Until the copy has its frames back, the higher claim has to
     stay, in the old place or the new one.
   - A cut trim is finished before the release that it needs can go (F6).
3. **An earlier journal can end.** Its last instance has no seal, so no archive holds
   it and no trim takes it. The next lifetime seals it. Once all of it is archived and
   released, the whole directory goes, at the creator and in each copy, and a crash at
   any step leaves the old state or the new one.
4. **Its name can end too.** A capture is refused when a stream that the last
   checkpoint covers is no longer in the inventory, and a manifest lists at most 4096
   streams. So an ended stream needs a rule by which it leaves both, and one by which
   nobody creates it again.
5. **The three findings of ib5** ([text](Checkpoints-W3-cleanup.md#room-for-receiver-checkpoints)):
   N9, a stream that lives on spare room counts in `closed`, `NoCheckpoints` and
   `Earlier`, and the state below the capacity gets a cure or at least a name; N10,
   the first frame of a new journal always has room; N12, the number of streams that
   still fit, with an alert.
6. **Proof.** At least 200 restarts of each of three nodes in random order, with
   writes, trims and power cuts between: trims go on at every node, the number of
   directories and files stays bounded, no confirmed frame is lost, and a LOST copy
   stays LOST. The bound over all journals that sc5 needs is the one shown here.

The torn earlier journal (point 12) belongs to the same step. If hc5 does not take
it, it is a task of its own before step 8.

## sc5: the checkpoint budget

**Today.** A receiver may fill 1/8 of each own instance with checkpoints: 512 of
4096. Only own writes begin the next instance. A node that only receives stops
after 512, with more than 4 million places free.

ib5's exception helps only on a stream that is trimmed, and only for a checkpoint
that a trim waits for. Before the lease, and for all other progress, the stop
stays: the creators never see that their frames are safe.

**Proposal.** Keep the budget per instance. Add one **loan per stream**: 1/32 of the
stream.

- An instance's *excess* is the number of its checkpoints above its own budget.
- A checkpoint may be written when it fits the instance's budget, **or** when the
  excess of all retained instances, this one included, stays within the loan. The
  same holds for bytes.
- An instance may so fill with checkpoints and the next one begins by itself.
- The excess is counted from the retained frames when the stream is read, so opening
  the same journal again does not renew it. A trim that frees an instance gives its
  part back.
- When the loan is used up, the rule is today's, and `checkpoints_blocked` says so.

**Bound.** At most 1/8 + 1/32 = 5/32 of a stream is ever checkpoints; 27/32 stays for
own writes. By default the loan is 131,072 checkpoints: with two foreign streams at
one per second each, about 20 hours with the budgets instead of less than 5 minutes (calculated). Each
frame is a file, and every open and every reopen after a trim reads them all. So the
loan starts small and is raised only after the time to open was measured.

**A restart of the daemon does renew it**, since each lifetime writes a new journal
with a loan of its own. Each stream stays within its bound; the bound over all
journals comes from hc5.

**The failure it must survive.** No trim makes room, because C is away for days.
A writes on, and B, which only receives, loses power again and again. Then:

1. B goes on confirming what it has synced, until the loan is used up;
2. after each crash B claims nothing that its copy does not hold;
3. opening the journal again does not renew the loan, so it never fills with
   checkpoints and B can still write when it becomes the writer;
4. when C is back, a checkpoint that a trim waits for is written although the loan
   is used up (ib5), the trim runs, and the loan comes back.

**Built** as proposed on `sc5-quiet-receiver`, with a test for each of the four points.
Its three-node model added one condition: a trim takes sealed instances only, so the
loan must be larger than what the last two instances can borrow. That needs 56
instances; the default is 1024. A used-up loan has a price: about 150,000 files that
every start reads, and that a peer gets before the next frame of this node (about 10
minutes, calculated).

**Rejected.** *Sealing an instance early* uses up the 1024 instances, 512 frames
each. *No budget* lets checkpoints fill the stream: the test then ends in
`ErrNoRoom`. *A longer interval* only delays the stop, and lag looks worse than it
is. *Checkpoints outside the stream* would remove the limit, but need a new store
and give up that a checkpoint is a frame everybody can verify.

## Room for a snapshot set

`REQUESTED` is new work, so a full stream can take it and then refuse the `CUT`,
the hold-acks or the end. Admission is closed by then and only the end opens it.
The end waits for a trim, and the trim for the pins.

**Proposal.** `REQUESTED` counts the room of its whole set, as a grant does for its
slot, else it is refused before admission closes: one `CUT`, one hold-ack per
allowlist entry (at most 256), one end. The number is known then, because the
allowlist is. A `CUT` has at most 4096 floors; its real size is not, so the largest
encoding counts. Each record gives back its part, and the end the rest.

**Also the release.** Only a kind 26 record ends the pins of a set. If a full
stream refuses it, no trim can ever run (from reading, not tested). So a `CUT`
holds room for two of them, `REPLACE` and `RETIRE`, until the set has no pins.

**qb5, the part for the current stream.** The records themselves pin the stream
because a save of the record book may have failed. Proposal: the pin ends at the first
record that the book does not hold durably, which the book can say after a sync of its
own.

## Decisions (safest default, no question asked)

- One key for producer and lease, refused with every key whose work no survey sees;
  `trim` only after `report`.
- An archive on **every** replica, not on two nodes; nothing in it is removed.
- `UNKNOWN` for anything that was not looked at in this launch.
- A trimmed volume is refused by recovery with a name. Recovery from an anchor is work
  of its own.
- Deleting comes last, after two steps that only report and one that simulates.
- sc5 keeps a hard end, at 1/32, instead of guessing that a trim will come.
- The free-space limit stops the producer at 10 %, at least 4 GiB, and on an unknown
  value.

## Open

- Whether recovery from an anchor and the archive is worth building, or a trimmed
  volume stays refused.
- A rule for compacting archives. Until then the free-space limit ends the producer
  one day.
- The size of sc5's loan, after a measurement on a real disk.
