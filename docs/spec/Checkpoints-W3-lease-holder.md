# W3 lease holder in the daemon (task hb5): design

> **Summary (not normative; the text below decides).** What: a proposal, not
> built: who may allow a trim in `replication-serve`, what must exist first and
> in which order, and the rule for the checkpoint budget (sc5). When: before
> building hb5, sc5 or qb5, or the room for a snapshot set. Sections: what hb5
> delivers, the open points, order, survey, archive, sc5, snapshot sets, what can
> be coded now, decisions, open questions.

2026-12-23, on `gb5-retention-wiring` (`cef220f8`). The only code is the red test
`TestQuietReplicaKeepsConfirming`. The task text of hb5 is not in this
repository; its scope here is what the W3 documents leave to the lease holder.

## What hb5 delivers

A new key, `all_origin_reclaim`, off by default. It needs `all_origin_retention`
and `all_origin_snapshot_holder` (the producer needs the barrier's gate). With it

1. A runs the [checkpoint producer](Checkpoints-W3-producer.md);
2. every replica holds the published checkpoint and its archive;
3. every node has a `RetentionLeaser`, so gb5's trims run on each stream it holds;
4. `replication-lag` names the category or node that holds a stream back.

**Not in hb5:** resync, trims after a transition, more than one volume. The key is
refused together with `all_origin_transition`, `all_origin_accept_loss` and
`all_origin_emergency_apply`: each can start an obligation that no survey sees.

**All nodes or none.** A alone cannot trim for long. Its release needs a
checkpoint from B and C, and theirs stop when their own streams are never
trimmed. So the first useful step trims at every node.

## The open points, and which hb5 needs

Numbers are those of
[Before any lease holder](Checkpoints-W3-daemon-wiring.md#before-any-lease-holder).

| Point | Needed | Why |
|---|---|---|
| 1 survey | **first** | without a source nothing goes; with a wrong one the wrong frames go |
| 2 installs excluded | on the trimming node: there already | every pass holds the `authorityLease` (`retentionGC.passOn`). Other nodes: question 1 |
| 3 archive on more than A | **first** | else each node trims against one disk |
| 4 producer 2, 3, 7, 10 | **first** | inventory and promise; distribution; where a guest's write waits; a stream full at an install |
| 9 denials reach the origin | **first** | each `BUSY` of a capture keeps room at its origin until the origin's stream is full |
| 9 room for a snapshot set | **first** | [below](#room-for-a-snapshot-set) |
| 10 sc5 | **first** | [below](#sc5-the-checkpoint-budget) |
| 10 hc5 | **first** | every daemon restart is a new journal, and the state it causes is not named |
| 11 qb5 | in part | after the first snapshot A's own stream keeps everything, so A never trims it again |
| 12 torn earlier journal | before the lab | it stops all trims for good, but loses nothing |
| 14 F6, back to no key | tests with the wiring | a stall; the way back must be known before a lab run |

## Order

| Step | Content | Proves |
|---|---|---|
| 1 | sc5 | a quiet replica confirms on, within a bound |
| 2 | room for a snapshot set; qb5 for snapshot records | a set that began can end; A's stream can be trimmed afterwards |
| 3 | hc5 | many restarts are named before work stops |
| 4 | denials to the origin; the write's wait at the frontend | a capture costs no room and no I/O error |
| 5 | producer behind the key, archive on every replica, **no lease** | checkpoints verify on three nodes; still nothing deleted |
| 6 | survey behind the key, as a report only | what would go and what blocks it, in `replication-lag`; still nothing deleted |
| 7 | the lease | trims on three nodes; crash and failed sync at each step |
| 8 | lab run, disposable volumes | a real disk and a real crash |

Steps 1 to 4 do not depend on each other. Nothing deletes before step 7.

## Survey

`CheckpointLeaser` answers for A's current own stream. What is missing is an
answer from **every node of S**, for each stream and category:

- The trimming node asks each node of S. The answer names the asker, its launch,
  the authority hash, the checkpoint D and, per stream, eleven floors. A missing
  answer, or one for another launch, authority or D, is `UNKNOWN`.
- A node answers `NONE` only after looking. For a feature this daemon does not
  wire (staging, transfer, recovery points), the look is at its place on the
  disk: nothing there means `NONE`; anything there, or a failed read, means
  `UNKNOWN`. A constant `NONE` in the code is not allowed: it would stay when
  somebody wires the feature.
- `REPLICA` for removed nodes and `MEMBERSHIP` are `NONE` only under the first
  authority of the volume, which has no predecessor. After a transition they are
  `UNKNOWN` until an authority lists whom it removed.
- `SNAPSHOT` and `BACKUP` come from A (`snapshotServe.Pins`) for every stream.

**Between the answer and the last unlink** something could begin that needs the
frames. No lock is held across nodes, since a lost session would leave it in
doubt. Instead a release moves frames into the archive for good: the durable
`SourceRelease` says which. Whatever begins later must take frames up to there
from the archive, or refuse. In hb5's scope only A begins such work (a capture, a
snapshot, an install), so A gives out the lease for all nodes, one at a time,
inside its own authority lease.

## Archive

E1 says that the archive holds the frames, not where. Proposed addition: **before
a node unlinks, the checkpoint D and every artifact it names for that stream are
durable on every replica of the volume, and each has verified them there.** With a
replica away nothing is trimmed, which is so already: it cannot discharge the
release.

- Transfer: the staging protocol of the receiver (`StageRequest`, `StageChunk`,
  `NewStageHolder`) already pulls the artifacts of D by digest and resumes. It
  has no transport yet; the bulk connections of gb5 carry it.
- Each replica keeps them in its own `closurestore`, with the same rule: a pointer
  never names bytes that are not durable. It answers "D held" for its present
  launch only, after reading the bytes back.
- `VerifyArchive` runs on the trimming node, against its own disk.
- **The cost:** each frame then lies in the archive of three nodes and nothing
  there is ever removed (producer, "Not done" 5). A trim bounds the streams, not
  the disk. That is E1's rule, but it must be decided before a long run.

## sc5: the checkpoint budget

**Today.** A receiver may fill 1/8 of each own instance with checkpoints: 512 of
4096. Only own writes begin the next instance. A node that only receives stops
after 512, with more than 4 million places free.

ib5's exception helps only on a stream that is trimmed, and only for a checkpoint
that a trim waits for. Before the lease, and for all other progress, the stop
stays: the creators never see that their frames are safe.

**Proposal.** Keep the budget per instance. Add one **loan per stream**, as large
as all those budgets together: 1/8 of the stream.

- An instance's *excess* is the number of its checkpoints above its own budget.
- A checkpoint may be written when it fits the instance's budget, **or** when the
  excess of all retained instances, this one included, stays within the loan. The
  same holds for bytes.
- An instance may so fill with checkpoints and the next one begins by itself.
- The excess is counted from the retained frames when the stream is read, so a
  restart does not renew it. A trim that frees an instance gives its part back.
- When the loan is used up, the rule is today's, and `checkpoints_blocked` says so.

**Bound.** At most 1/8 + 1/8 = 1/4 of a stream is ever checkpoints; 3/4 stays for
own writes. By default the loan is 524,288 checkpoints: with two foreign streams at
one per second each, 3 days instead of less than 5 minutes (calculated). With
trims it has no end. Without a lease holder it still has one.

**The failure it must survive.** No trim makes room, because C is away for days.
A writes on, and B, which only receives, loses power again and again. Then:

1. B goes on confirming what it has synced, until the loan is used up;
2. after each crash B claims nothing that its copy does not hold;
3. crashes do not renew the loan, so B's stream never fills with checkpoints and
   B can still write when it becomes the writer;
4. when C is back, a checkpoint that a trim waits for is written although the loan
   is used up (ib5), the trim runs, and the loan comes back.

The red test covers 1 to 3 with 8 instances of 16 frames. Today it fails at frame
3 with 125 of 128 places free. A throwaway version of the rule passed it, and so did
the replication simulation and the checkpoint, trim and full-stream tests of
`normalnode`. Without the bound, or with the excess counted in memory only, the
test fails. Point 4 needs the three-node model and comes with the code.

Two tests describe today's limit and must use up the loan first:
`TestCheckpointBudgetBlocksUntilRollover` and
`TestBlockedCheckpointWrittenAfterOwnRollover`.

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

**qb5, the part hb5 needs.** The records themselves pin the stream because a save
of the record book may have failed. Proposal: the pin ends at the first record that
the book does not hold durably, which the book can say after a sync of its own.

## What can be coded now

The second review of gb5 covers the merges and F1 to F3: `normalnode/catchup*.go`,
`progress.go`, `retention*.go`, and `receiver/own.go`, `earlier.go`, `keep.go`,
`receiver.go`. These stay untouched until it has passed.

| Now | Where | Off by default because |
|---|---|---|
| Room for a snapshot set | `segment/origin_source_slots.go`, a new file beside it | counts only after `ReserveRelease` |
| The book says up to where it is durable | `snapshot/book` | nobody asks |
| hc5: streams without own room count; streams that still fit | `segment/origin_source_ckroom.go` | the same reserve |
| The survey's answer: type, checks, joining of answers | a new package | no caller |
| **After the review:** sc5 | `receiver/own.go` | the receiver runs only with `all_origin_retention` |
| **After the review:** steps 5 to 7 | `normalnode`, `daemoncli` | the new key |

## Decisions (safest default, no question asked)

- One key for producer and lease, refused with every key whose work no survey sees.
- An archive on **every** replica, not on two nodes.
- `UNKNOWN` for anything that was not looked at in this launch.
- Deleting comes last, after two steps that only report.
- sc5 keeps a hard end instead of guessing that a trim will come.

## Open questions for the review

1. **A successor authority without this node's promise.** The others may install
   one while a cut-off node still trims under the old authority. The argument above
   says that a takeover finds the frames in the archive. Takeover does not read
   archives today. Until that is shown in the simulation, step 7 must not start.
2. Is 1/4 of a stream for checkpoints acceptable, or should the loan be smaller?
3. Who removes superseded archives, and when?
4. The survey's question and answer and the frame for a stage piece are new control
   messages. [Direction](../Direction.md), item 5, wants no new codec work, with
   named exceptions. These two would need to become one.
