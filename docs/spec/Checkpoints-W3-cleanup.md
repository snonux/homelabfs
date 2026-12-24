# W3 bounds and cleanup (task ib5)

> **What:** the room a trimmed stream holds back so that open grants can finish
> and it can be trimmed, and what is removed after a trim. **When:** before you
> change what an own stream accepts, or what a trim leaves behind.
> **Sections:** Room (classes, what a slot owes, proof, limits, what callers
> get), Room for receiver checkpoints, How many journals an epoch has room for,
> Room for a snapshot set, Resync install at the bounds, Receiver on a trimmed own stream, What is
> removed, Anchor compaction, Superseded resync stages, Default path, Not done. Not normative; the text below decides.

Part of [W3 daemon retention](Checkpoints-W3-daemon-retention.md), first slice,
2026-12-22: what keeps a trimmed stream inside its bounds, and what is removed
after a trim. Off by default with the rest of retention. Unit tests only: no
lab run, no daemon command starts it.

## Room

A trim must append a `SourceRelease` before it frees anything, and nothing is
trimmed while the checkpoint lists a grant as unresolved. So a trimmed stream
must always have room for the frames that finish what is open and for the
release frame, and for the receiver checkpoints that other nodes' trims wait
for ([below](#room-for-receiver-checkpoints)). `OriginSource.ReserveRelease`
holds all three back.
`startRetention` turns it on for the trimmed stream; it lasts for that lifetime,
across `Reopen`.

### Classes

The class comes from the frame's bytes (kind, and the grant it names), never
from the caller. Only `AppendSpooled`, the trim's own writer, is a class of its
own; it takes nothing but a trim's frames.

| Frame | Accepted when |
|---|---|
| owed by an open slot | always: its room was counted when the slot opened |
| finishes something, but not counted (an acceptance or fragment that begins a slot here; transaction result, install, view barrier, complete; recovery; what comes before the install of an authority) | everything owed, what it opens itself, the checkpoint room and 1 release frame still fit |
| release frame | everything owed still fits; in a stream that is Short, always |
| new work: every other kind, a grant included | everything owed, what it opens itself, the checkpoint room and 16 release frames still fit |
| receiver checkpoint | as new work; else, if its stream, or the spare room of its peer, has room left, when everything owed and 1 release frame still fit |

A release frame counts 1024 bytes. If an instance holds fewer than 16, it is as
many as one instance holds.

### What an open slot owes

| First frame in this stream | Later frames counted |
|---|---|
| grant, origin is this stream (O = A) | fragment, choice, selection, result |
| grant, remote origin (M = A) | acceptances of PREPARED, CHOICE and RESULT, selection |
| fragment of another node's grant (O) | choice, result |
| PREPARED acceptance of another node's grant (M = B) | acceptances of CHOICE and RESULT |
| CHOICE acceptance without one before it (DECLINE) | acceptance of RESULT |

- Each counts as the size of the first frame plus 4096 bytes. The result, or the
  RESULT acceptance, closes the slot. A DECLINE skips a frame; its room is free
  again when the slot closes.
- `ReserveRelease` reads the retained stream once, so slots that were open when
  retention was turned on count too. A slot whose first frame a trim passed is
  dropped at `Reopen`: the checkpoint had it resolved.
- A remote origin has no frame in its stream when it asks for a grant.
  `ExpectGrants(n)` announces n such operations; each counts 3 frames of the
  largest size (8 MiB, or an instance if smaller). `Origin.Submit` announces the
  operation before it sends it, and its fragment takes the place of the
  announcement. This is the one number a caller supplies. If it is too low, the
  fragment is still only taken with room for its choice and result; if it is too
  high, new work waits.

### Bound and proof

A set of n frames of at most B bytes together and b bytes each needs, behind an
open instance of c frames and u bytes (S frames and L bytes are its limits), no
new instance if it fits it, else at most
`min(n, (c+n-1)/S + (u+B-1)/(L-b))`: an instance is left only when it has S
frames or more than L-b bytes. "Fits" means that this many instances, or as many
as the set needs from a fresh instance on, are left.

1. *It is kept.* Writing a frame of the set takes one off n and its size off B.
   A frame that rolls lowers the bound by at least one instance; one that does
   not leaves c+n and u+B no larger. So the rest still fits.
2. *Nobody else breaks it.* Every other frame is accepted only when the whole
   owed set still fits behind it.
3. *So every open slot finishes*, in any order and mixed with other frames, and
   then nothing is owed.
4. *Then a trim works.* New work left room for 16 release frames and finishing
   frames for one, so a release frame fits. If small new work is refused at that
   point, at least one instance is sealed, and the trim frees it. The start is
   refused with `ErrLimit` for the limits where that would not hold (for the peers
   it is given; see Limits of the checkpoint room): when the held-back room and the one frame that seals the first instance need as many
   instances as there are; and instances that do not hold two release frames
   (one frame, or less than 2 KiB), where each release seals the one before it
   and so never gets rid of the last.

`TestDemandFitsIsSoundAndKept` checks 1 against the packing itself.
`TestReserveModelAlwaysFinishesAndTrims` walks 200 random streams with real
frames and trims: as sequencer with a remote and with its own origin, and as
remote origin; retention turned on at a random point, restarts, replicas away.
From the states where new work is refused, and from random others, it finishes
the open slots, trims, and needs an instance back and new work accepted.

The proof assumes that the replicas discharge the release and that the lease
holder's checkpoint covers the finished slots.

### Limits

- **Short.** A stream that was already so full that its open slots do not fit
  cannot be helped by a rule. Retention starts all the same, and `Reserve.Short`
  says so. Remedy: a higher instance bound (hard maximum 1024), or finish the
  slots in a lifetime without retention.
- **TooSmall.** With small limits a grant can be refused however much is
  trimmed. `Reserve.TooSmall` says so for a grant of 4096 bytes; a larger or an
  announced one needs more.
- **The recipient (M = B)** of another node's grants does not choose their
  number. Its first acceptance can be refused when the stream is full, and the
  grant then stays open at A and O. This role is not wired; A must get a promise
  of room from B before it grants.
- **Transactions** are classed but not counted. Nothing writes them to an own
  stream yet; whoever does must add their steps to `classify`.
- An operation that A denies keeps its room until its `Origin` is replaced,
  because denials do not reach the origin yet.
- A lease holder that names a new checkpoint in every pass uses up the 16
  frames: each release is discharged and then not reused. The holder must keep a
  checkpoint for two passes (stated at `RetentionLease`); `CheckpointLeaser` does
  ([producer](Checkpoints-W3-producer.md), "The survey").
- A trim's release frame moves the source on, but `Origin` and `StreamAllocator`
  keep their own next position. Used on a trimmed stream they would encode an
  old one and gate. This predates the reserve and must be solved before roles
  and retention run on the same stream.

### What the caller gets

`segment.ErrNoRoom` (it is also `ErrLimit`) is returned only before a write.
The source is not poisoned and the position stays free. All other errors of an
append stay uncertain. `Admits` and `ExpectGrants` tell the two apart: on a
source or allocator that an earlier append left torn they return that error,
full or not, because no trim helps there. So `Machine` stops with it instead of
waiting.

- `StreamAllocator` returns it and stays open for both roles.
- `Machine` asks before it stages a grant. Without room it reports `Waiting`
  and keeps the request at the head; the next `Step` tries again. It is not
  told when a trim made room. Until then the whole closure waits behind that
  request, also for a grant that is too large ever to fit. Only a closing
  snapshot gate ends the wait: it answers the request `BUSY`, so that the
  checkpoint which lets a trim make room can be captured. A refused selection does not poison it; `Choose`
  can be repeated.
- `Origin` returns `ErrFull`. At `Submit` the operation was not registered or
  sent. Later the operation keeps the state of its durable frames (`Status`
  shows it): not committed, not lost, not finished, nobody gated. The
  redelivered message, or `Cancel`, tries again.
- `SubmitBarrier` asks for room too, for a body with one source per volume and
  admitted origin, and returns `ErrFull` before A hears of the barrier: A holds
  the whole closure until O's frame is durable. The room is asked for, not
  kept. If other new work takes it first, or A's body is much larger,
  `HandleBarrier` returns `ErrFull`, the barrier stays submitted and the
  closure waits for a trim, which can run, since no slot is open then.
- `Origin` asks for room before a fragment is sent to M ahead of its sync. If
  the stream still refuses after the send, that is uncertain and gates, since M
  may hold a frame that the stream does not.

This also holds without retention, at the hard bound of the stream.

### How much is withheld

`RetentionObservation.Reserve`, from the start on and after each pass, holds
the open slots and owed frames, `Full` (new work is refused now), `Short`,
`TooSmall`, the checkpoint room with its `Peers`, `Unlisted`, `Earlier`, `UsedUp`,
`PeersUnknown`, `NoCheckpoints`, `TooManyJournals` and `Spent` (Room for receiver
checkpoints), and `Withheld`: how
many frames of the last instance new work can never use for releases alone. That is 16, or the whole instance if it holds no more than 16 frames
or 16 KiB. With few small instances this is a large part of the stream.

If the start fails after `ReserveRelease`, or the node closes, the caller's
source keeps the reserve. To use it without retention, open it anew.

### One undischarged release

Trim appends no release frame while the newest one of the stream, whatever
prefix or checkpoint it names, is undischarged; it reports `ErrNotDischarged`
for that frame. A replica that misses it would miss a later one too, so nothing
is delayed. Without this a replica that is away would cost one frame per new
checkpoint.

## Room for receiver checkpoints

Tasks ib5 and qb5 (N1 of the fb5 review), designed together. A trim of one
stream needs checkpoints in others: each replica discharges the release by one
in its own stream, and this node's latest checkpoint of every foreign stream is
pinned, because a restarted receiver reads it back from here. Two things went
wrong. A **quiet** foreign stream pinned the journal at its last checkpoint, so
the stream was never trimmed again. And when several streams were **full** at
once, none took the checkpoint that another one's trim waited for.

**The room.** Per foreign **stream**, 4 checkpoints of at most 2048 bytes are
held back between two trims: one moves the pin, one discharges the origin's
release, two are for a release that a new closure checkpoint replaces and for the
re-assertion after a restart. The class comes from the frame. A trim that freed
an instance starts the count again. A stream counts when it has a checkpoint
here, or when the receiver found a copy of it as it opened (`ExpectCopies`).

**The peers.** A *peer* is each other node in S of the installed authority,
replica or not. For each one two rooms are held from the start: one for its first
stream, also before that has a checkpoint here, and a spare one for the streams
it begins later. Without the first, two streams that fill before they hold a
checkpoint of each other would stop for good (review round 3, B1). The caller
names the peers (`ReserveRelease`, `ExpectPeers`). The retention loop takes them
from the installed authority, at the start and after every change of it.

- Unknown peers fail closed: no new work is taken (`Reserve.PeersUnknown`). So
  a node with retention and no installed authority writes no new work. What a
  participant writes **before** it installs one (promise, placement readiness,
  placement or transition manifest) is let through, else that install would never
  come (review round 4, N7). These frames count as finishing, and their number is
  not counted: whoever writes them to an own stream first must add that.
- A larger set holds at once. If its room is not there, new work waits for a
  trim (`Full`). If the limits can never hold it, new work stops until the bound
  is raised (`NoCheckpoints`, below).
- A stream whose origin is no peer but which has a checkpoint here, such as one
  that left S, keeps its room while that checkpoint is retained
  (`Reserve.Unlisted`). The first checkpoint of an origin that nobody named is
  new work: refused in a full stream, and always when the limits have no room
  for one stream more.

**Earlier journals of a peer.** The daemon begins a new own journal in every
lifetime and keeps the earlier ones. The receiver has a copy of each, and each
latest checkpoint is pinned. So each restart of a peer adds one stream and 4
places here. With one room per origin, 4 earlier journals stopped a full stream
for good (review round 4, B2).

- *A new one while this stream is full* takes the spare room of its peer, and has
  its own after the next trim, or after a restart, when its copy is found.
- *When one stops to count.* **Not within an epoch:** nothing retires a copy, and
  its checkpoint is the only proof of what the copy once held. It ends with the
  volume's history. A successor authority has a higher epoch. The epoch is part
  of every stream's name, so each node then begins a new own stream. Its receiver
  takes, finds and checkpoints only streams of the new epoch, so nothing of the
  earlier ones is pinned or counted there. The old own stream keeps its pins as
  long as it is retained. The loop trims only the stream it was started with and
  refuses one of another epoch, so it goes on with the new one after a restart.
- *What the operator sees.* `Reserve.Earlier` is the number of streams beyond one
  per peer; it grows with every restart of a peer. When the limits have no room
  for the streams that are counted, `NoCheckpoints` and `TooManyJournals` are set
  and new work stops (`Full`). `TooManyJournals` means that one stream per peer
  would fit. How many more fit: [below](#how-many-journals-an-epoch-has-room-for).
- *Way out:* a higher instance bound (`OriginLimits.Instances`) and a restart, or
  a new epoch and a restart. A trim alone does not help.

**Writing again.** On a stream with the reserve, `Receiver.Flush` writes a
checkpoint again, with the same claim, when it lies 2 instances behind the open
one (1, with fewer than 4 instances), or in the oldest instance of a full
stream. The pin follows, as it is always on the newest. In the first case more
frames than there are foreign streams must follow it, so re-writing never makes
itself due again and an idle volume still falls silent.

**In a full stream** only a checkpoint that a trim waits for is written: one to
write again, one that discharges a `SourceRelease` in the copy, or the first of
a launch. Other progress waits as CHECKPOINT_BLOCKED.

**The budget** of one eighth per instance does not hold those checkpoints back.
A node that writes nothing itself fills its instance with checkpoints only up to
that budget, so it never begins another instance. After 512 checkpoints it would
have stopped every other node's trims for good (found by the three-node model). Other progress has a [loan](Checkpoints-W3-daemon-wiring.md#limits) (sc5).

**An origin that left S.** Its stream is delivered no more, but the origin may
come back under the same stream, and the checkpoint is the only proof of what
the copy once held. When it must move, the receiver opens the copy, verifies it
in full and writes the checkpoint again if everything it claims is there. If the
copy is shorter, damaged or gone, the old checkpoint stays and keeps the stream
from being trimmed: `Status` reports LOST or FAILED with Blocked. Nothing is
created and no frame is taken. That fails closed; a human or a resync must
settle it.

**Why no set of full streams blocks itself.** Say that Q's epoch begins with its
last trim, or with its stream if it was never trimmed ("epoch" only in this
paragraph). Q's own pins move, since every stream with a checkpoint here has room
of its own for that. P waits for Q when Q cannot checkpoint P's release. If Q
knew P's current stream at the beginning of its epoch, or none of P's, it held a
room for it. So Q used all of it, and P released at least 3 times in Q's epoch.
Otherwise P began that stream in Q's epoch, and it uses P's spare room: one
checkpoint for each stream like it, and one for the release. With at most 3 of
them, that fits. A stream has one release outstanding, or two when the lease holder changed its
checkpoint, so P was trimmed inside Q's epoch: P's epoch began later than Q's.
Around a circle of waiting streams each epoch would begin later than the one
before it, which cannot be. This assumes

1. that every node names the same peers, and all of them;
2. a lease holder that keeps its checkpoint for two passes;
3. an instance that holds 4 checkpoints per stream;
4. between two trims of a full node, at most one restart or one change of the
   holder's checkpoint, not both;
5. between two trims of a full node, at most 3 new journals of one peer.

Without the 4th or the 5th it is **false**: see the next two paragraphs. Without
the 3rd the argument does not hold; there only tests show that trims go on ([many
journals](#how-many-journals-an-epoch-has-room-for)).
`TestFullStreamsBeforeFirstCheckpoint` fills one, two and three streams before
the first round, and cuts two nodes off from each other, with 2 to 16 instances.
`TestFullStreamsWithEarlierJournals` does it with 0 to 8 earlier journals of one
peer, and of all, with 5 and 16 instances; `TestPeerRestartsWhileFull` lets one or
two nodes begin up to 3 new journals while all are full. `TestFullStreamModel`
and `TestFullStreamModelWithNewJournals` walk three nodes with real receivers,
pins and trims at random, with absences and restarts (24 and 12 seeds).

**Unseen journals of full nodes: a limit that remains.** Two or three nodes
restart 4 times or more, each time with a new journal that the others have not
seen, and then all streams fill before the next round. They use up each other's
spare room with first checkpoints. None is left for the one that discharges, and
all of them stay full. One looping node alone does no harm, nor do several without
that burst. The earlier journals need not be full: one frame in each is enough. So
a common cause, such as a power fault or a bad update, can do it.

- *How it shows:* `Full` with `Reserve.UsedUp` above 0 on each of them, and it does
  not end. For a short time that is normal: `UsedUp` counts the rooms that wait for
  a trim.
- *Way out:* restart, with the same limits, **all looping nodes but one**: one of
  two (`TestUnseenJournalsOfFullNodes`), **two of three** (review round 5, N11). A
  restarted node finds all copies, and each has its own room.

**Restarts of full nodes: a limit that remains.** After a restart, only a
checkpoint of the new launch discharges a release (D6). So each restart writes
one checkpoint per stream into a full stream, and no trim gives that room back
while a third node is away. In the model (two peers, one stream each) two full
nodes survive 26 restarts each; after 28 both stay **full for good**, also when
everybody is back. More instances do not raise that number. **26 is the good case,
not a safe number:** in the reviewer's model, where the nodes were trimmed once
before, 14 were fine and 16 were not. Earlier journals lower it further, since each
of their streams is asserted again too.

- *How it shows:* `Reserve.Spent` with `Full` on both nodes, and `Status`
  reports the checkpoints as Blocked. `Spent` on one node alone ends by itself:
  the others can still discharge its release.
- *Way out:* a higher instance bound (`OriginLimits.Instances`) and a restart, on
  each of them. `TestRestartsOfFullNodes` does it with two more.
- *Prevention:* do not restart full nodes again and again while a node is away.
- Two remedies were tried or ruled out. Counting the used room over a restart
  makes it worse: with one room per peer it was 4 restarts instead of 10 to 12,
  because the count only withholds what the re-assertions need. Writing none when an
  equal checkpoint stands would leave the release undischarged after a single
  restart. A real cure needs a discharge that is no frame in a full stream.

**Limits.**

- **Too small.** The room plus the frame that seals the first instance must need
  fewer instances than there are; else new work stops before anything is sealed
  and the stream is never trimmed. `ReserveRelease` refuses such limits for the
  peers it is given. **A node gives it none**, since the authority is installed
  later: its start is refused only for limits that are too small without any
  peer. For its real peers, for more that come later and for the streams it
  already covers it starts, sets `Reserve.NoCheckpoints` and takes no new work: it
  means "might never be trimmed again". Remedy: a higher instance bound. With two
  peers of one stream each 33 frames are needed: 33 x 2 and 17 x 3 are enough,
  32 x 2, 16 x 3 and 8 x 4 are not; the default (4096 frames) is far from this.
- A copy that is LOST under its own launch, or unreadable, cannot be asserted
  again before the next launch, and pins until then.
- `ReplicaPolicy` frames stay pinned from the first one on. No node writes them
  yet; a checkpoint that names the latest ones is still missing.
- The recipient role (M = B) is not covered (above).

## How many journals an epoch has room for

Task hc5. Every restart of a node begins a journal, and none stops to count within
an epoch. Two bounds end that. `homelabfs_journals_left` says how many more fit,
and `HomelabFSJournalsLeftLow` warns below 16 and pages at 0.

| `limit` | At 0 | Way out |
|---|---|---|
| `checkpoint_room` (`Reserve.StreamsLeft`; only with the reserve) | this node takes no new work (`Full`, `NoCheckpoints`, `TooManyJournals`) | higher `OriginLimits.Instances` and a restart, or a new epoch |
| `streams`: 4096 in one closure checkpoint, those of all nodes together | no checkpoint can be written, so nothing is trimmed any more | a new epoch |

With the default limits `streams` comes first: 4096 streams need a small part of
the 4 million places. A crash loop with a restart every 10 seconds needs about 11
hours (calculated).

**What counts for the room** (review round 5, N9). A stream that found only the
spare room of its peer counts like the others. If the latest checkpoints of all
streams do not fit in one instance, a trim cannot free them. Then those frames and
one more instance count too. So new work stops earlier than before, but by name.

**A trim uses the release it has.** With many streams a release was discharged only
after the prefix that could go had moved on. The next pass wrote a new one, until
each peer had used its 4 checkpoints. Now the newest discharged one that is still
allowed is used first, also a shorter one ([rule](Checkpoints/01-closure-checkpoint-and-release.md)).

**A new journal in a node with too many copies** (N10). The first frame of a stream
leaves no checkpoint room, so the node can begin its journal, write checkpoints and
let the others trim. It still takes no new work.

Measured with three nodes, one of which restarts again and again with four rounds
between (`TestManyJournalsStopByName`). In every case the node named the end:

| Limits | Stops after | Limits | Stops after | Limits | Stops after |
|---|---|---|---|---|---|
| 33x2, 17x3 (minimum) | **1** | 64x4 | 40 | 12x16 | 28 |
| 16x5 | 8 | 128x3 | 56 | 16x12 | 26 |
| 48x5 | 40 | 8x16 | 18 | 24x8 | 23 |
| | | 16x16 | 38 | | |

A node that holds more streams than fit in its instances keeps writing their
checkpoints again and trimming, also when nobody writes. That costs disk writes, no
room.

**No bound on the earlier journals of a node.** There was one of 64. The 65th
restart then left a journal unknown, which stops every trim for good. Now all are
opened. Each costs memory and a scan per delivery pass.

**Evidence moves to the present stream.** This node's latest checkpoint of a
foreign stream is pinned also in the stream of an earlier lifetime, to which nobody
appends. It would hold that stream for good. A pass over an earlier stream now lets
it go when the present own stream holds one for the same foreign stream that is
**at least as high** (`withoutSuperseded`). The next lifetime takes the highest of
all, so it still sees a loss (`TestEarlierEvidenceMovesToTheOwnStream`). A lower one
replaces nothing: the copy lost frames since.

What stays in an earlier stream: policy frames, what
[qb5](Checkpoints-W3-daemon-retention.md#own-stream-evidence) keeps, and the last
instance, which is never sealed. So the directory stays and counts in `streams`.

## Room for a snapshot set

Task hc5, kinds 24 to 26. Admission closes behind `REQUESTED`, only the end of the
set opens it, and only a release (kind 26) ends its pins. If a full stream refused
one of these, no trim could make room for it. So with the reserve on, `REQUESTED`
counts all of them, or it is refused before anything is closed.

| Counted | Number | Largest size |
|---|---|---|
| `CUT` | 1 | 480 KiB |
| hold-acks | 256 | 20 KiB each |
| end (`RELEASED` or `ABORTED`) | 1 | 48 KiB |
| release: `REPLACE` and `RETIRE`, or `DISCARD` | 2 | 900 KiB each |

- Together that is 260 frames and about 7.3 MB. The frame has only the digest of
  the allowlist, so the largest number of hold-acks counts.
- Each record gives back its part. After `RELEASED` two releases stay counted, after
  `REPLACE` one, after `ABORTED` one if there was a `CUT`, else none. `DISCARD` and
  `RETIRE` end the set. An open set survives a trim and a restart of the reserve
  (`Reserve.Sets`).
- **Limits below that refuse every set**: fewer places than the set needs, or
  instances under 900 KiB.
- A refused `REQUESTED` changes nothing. The request ends with `no-room`, the record
  book of the install goes on, and an earlier set can still be discarded. A later
  record that is refused all the same still ends the book, as before.
- **A set of an earlier lifetime has no counted room here.** Its end or release goes
  to the present stream as a frame that finishes something: it needs what is owed,
  the checkpoint room and one release frame to stay free.
  A sequencer moves only with a new epoch, and so to new streams (H4): the room that
  an open set holds in the old one takes nothing from new work.

## Resync install at the bounds

`InstallResync` returns `ErrLimit` before it writes when the copy already holds
the maximum number of anchors, or when its short seal would be one seal more
than the opener accepts. The copy stays usable and opens as before. A copy at
the anchor bound cannot be resynced in place until a release of it was trimmed
and its anchors compacted (Anchor compaction); copies are not trimmed yet.

## Receiver on a trimmed own stream

A cursor below the base of its source returns `segment.ErrReleased`; it no
longer reads a missing file or a lower run. `Receiver` then goes on from the new
base. The frames it skips are other writers' frames. Its own checkpoints are
scanned right after they are appended, and one that was not is still pending,
so nothing is overstated. A `Flush` that reads while a trim is unlinking can still
fail once, unless `Exclusive` also excludes the receiver, which it must for the
receiver's appends anyway.

## What is removed, and when

The loop cleans up at the start of a pass, before any trim of that pass: once
per lifetime, after each pass that called `Trim`, and after a failed cleanup.

| Files | Removed when | Kept |
|---|---|---|
| `reclaim-<lease>` intents | nothing is left below the authoritative RELEASE anchor, and the intent's release frame is older than that anchor's | the intents of the current anchor's release; torn, renamed or foreign files; intents of another stream or origin journal |
| anchors `a<index>.anchor` below the authoritative one | it is a RELEASE anchor and nothing else is left below it (Anchor compaction) | all, while a lower instance or a remnant is left |
| `origin-spool-v3/tmp-<lease>-release` and `-anchor` | always: every earlier trim is settled, because the source was opened or reopened after it | every other name, so also the files of a resync install, which may be running (see below) |

- An intent is evidence and never permission, and nothing reads one to decide.
  Removing one changes no trim.
- An intent that could not be written whole is removed at once, best effort:
  its trim stopped before the anchor. So a full disk does not pile them up. A
  crash can leave a torn one, which stays.
- A cleanup failure is reported in `RetentionObservation.Cleanup.Err`, never in
  `Err`, and does not hold up the trim. A file that cannot be read stays and
  does not hold up the others.
- `RetentionOptions.Intents` must be able to list the directory
  (`segment.Backend`). Otherwise every intent is kept and `Cleanup.Err` says so.
- One trimmer per backend: a second loop on the same spool could lose a file
  in use. `RetentionOptions` states it. The
  [daemon wiring](Checkpoints-W3-daemon-wiring.md) trims all streams, copies
  included, on one goroutine.

## Anchor compaction

A trim leaves one anchor per release, and the opener accepts at most 4096.
`OriginSource.CompactAnchors`, called by the cleanup above, unlinks those below
the authoritative one, so the bound no longer counts releases.

- **Why they can go.** A lower anchor explains which files may be missing below
  the next one. When no instance and no remnant is left there, the authoritative
  anchor alone explains the whole gap. Nothing else reads a lower anchor of a
  RELEASE-anchored stream: the sender, the receiver and the trim start at the
  authoritative one.
- **Crash.** The opener accepts every subset of them
  (`TestCompactAnchorsEverySubsetOpens`), so the order does not matter and one
  directory sync at the end is enough.
- **Failed sync.** The names are gone but a crash can bring them back. They
  count against the bound until a later sync worked; otherwise the next anchor
  could be number 4097 after a crash, and the stream would not open.
- **RESYNC on top.** Nothing goes. A copy whose install is not published yet
  reports the position before it from the lower anchors, and only the receiver
  knows whether it is published. So 4096 resyncs of a copy without one trim of
  it still end in `ErrLimit`.
- The source stays usable after a failure; the loop reports it in
  `Cleanup.Err` and tries again in the next pass. Only a trim that needs an
  anchor beyond the bound waits for it (`ErrAnchors`).

## Superseded resync stages

`Receiver.RetireResync` removes them. Nothing calls it yet, as nothing in the
daemon runs a resync; whoever wires resync calls it after an install and once
after a start.

A stage goes, together with its install root `root-<D>`, when the root pointer
names another stage and the policy in that stage's `INTENT` has a **higher
serial**. The serial counts per volume and replica and across promotions. E5
allows this from `INSTALLING` on; waiting for the pointer is stricter, because
until then the older stage is the one that a crash comes back to. So the
pointer's directory is synced first: after a failed sync the new pointer can be
visible and still be undone.

| Files | Removed when | Kept |
|---|---|---|
| stage `<D>/` and `root-<D>/` | superseded as above | the installed stage and its root; an equal or higher serial; a stage in `Kept` |
| `tmp-*` in the gated directory | a pointer exists | |
| `tmp-*` in a stage or install root | with the stage; also from a directory without `INTENT`, which is no stage yet | those of a stage that stays |
| `origin-spool-v3/tmp-<32 hex digits>` | always: installs hold the same lock | files of a trim (other names), unknown names |

- **Order:** install root, chunks, tables and `STAGED`, manifest, `INTENT`, with
  a directory sync after each group. After a crash the rest is a stage that
  lacks parts, and the next call finishes it.
- **Kept and reported.** Every file is checked before the first one goes. A
  stage with a damaged file (`STAGING_BLOCKED`), a file no stage writes, or one
  that cannot be checked any more because its table or manifest is missing,
  stays whole and is listed in `Kept` for the operator. This reads the whole
  stage once.
- If the pointer, its manifest or its `INTENT` cannot be read, or they name
  different policies, no stage is removed.
- A stage that is pinned again later is staged from nothing.
- A second receiver that installs on the same backend could lose a spool file;
  its install fails before the pointer and is repeated.
- A backend without `Rmdir` keeps the emptied directories.
- Nothing serves an old checkpoint from its stage or install root today. A
  holder that does must keep it from being retired while D is advertised.

## Default path

With `Retention` nil nothing calls `ReserveRelease` or the cleanup, and nothing
at all calls `RetireResync`. Every append
then checks one boolean more, and every written frame one counter; a cursor compares its position with the base,
which is 1 without an anchor. The changed error handling at the hard bound
("What the caller gets") applies there too.
An install of an authority looks at one empty list of hooks more.
A `Receiver` on a stream without the reserve writes the same checkpoints as
before; it only notes, in memory, the latest one of an origin that left S, and
the names of the copies it found.

## Not done

1. A caller for `RetireResync`: it comes with the wiring of resync itself.
2. Compaction of the anchors of a copy with a RESYNC anchor on top.
3. **A replica floor in the v1 local trim stays open.** It would be one more
   `storage.FloorHolder` that keeps v1 journal frames until every replica has
   their content. A replica's checkpoint speaks about v3 origin sequences, and
   nothing records which v1 frame a v3 frame came from or went into, so no
   sound v1 position can be computed from it. Guessing one by time, count or
   payload could release a frame that a replica still lacks. A floor of "keep
   everything" would be safe but switches the v1 trim off. It becomes possible
   when the v1 commit and the v3 frame are written with a common, durable
   reference. Until then the two journals are trimmed each by its own evidence,
   and the v1 trim must not be taken as replica-aware.
4. Room for the recipient role (Limits).
5. The next position of `Origin` and `StreamAllocator` after a trim (Limits).
6. **Nothing sends a refused message again** (review round 2, N3).
   `Machine.Resend` has no caller outside the tests, and nothing tells the
   `Machine` when a trim made room. Until then an operation refused after its
   grant stays open, and `Origin.Wait` ends only with its context. Due when
   roles and retention are wired together.
7. Removing the directory of an earlier journal that holds nothing any more. Its
   last instance is never sealed, so it is never trimmed. Until then an epoch ends
   at 4096 streams.
8. **Denials do not reach the origin** (review round 2, N5). Each denied request
   keeps its announced room until the `Origin` is replaced. On an empty stream
   with 64 MiB instances 4 of them fill 2 instances, 9 fill 4 and 37 fill 16;
   then every `Submit` is `ErrFull`. A denial is an everyday answer, so this is
   **required before roles run with retention**. It is not a small change: it
   needs a final state for a denied operation, the reply routed from the carrier
   (`Observe` drops it today) and bound to its session, and a rule for `BUSY`,
   after which A may still grant a repeated request.
9. Counted room for a snapshot set that an earlier lifetime began (Room for a
   snapshot set).
