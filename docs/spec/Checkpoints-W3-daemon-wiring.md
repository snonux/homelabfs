# W3 retention wiring in replication-serve (task gb5)

> **Summary (not normative; the text below decides).** What: the key
> `all_origin_retention` (off by default): rolling journals, delivery between
> all nodes, copies, trims of every stream a node holds, and what the admin
> socket shows; the rule for the archive and its limit. **The key delivers and keeps copies; it deletes nothing**,
> because no daemon has a lease holder. When: before changing
> `internal/normalnode/catchup*.go`, `shared_journals.go`, `earlier_streams.go`,
> `retention_streams.go` or `internal/daemoncli/retentionserve.go`, or before
> giving the daemon a lease holder. Sections: what the key does, one writer,
> earlier streams, transport, a round, trims, observation, a denied request,
> the archive and its limit, the write floor, before any lease holder, limits, operation, default path, tests, not done.

2026-12-23. Slice 3 of W3, after the
[retention GC](Checkpoints-W3-daemon-retention.md), its
[cleanup](Checkpoints-W3-cleanup.md) and the
[producer](Checkpoints-W3-producer.md). Unit and loopback tests only: no lab
run.

## What the key does

`all_origin_retention` needs `all_origin_promises` and `all_origin_admin`. The
node then

- writes its own stream as a rolling journal (`SharedJournals`);
- opens sessions with every admitted node, not only with those it depends on;
- sends its own streams, those of earlier lifetimes included, to every replica;
- on a node of R(v), holds a copy of every other node's stream and writes
  receiver checkpoints into its own stream;
- answers `replication-lag` on the admin socket.

## One writer of the own stream

`SharedJournals` keeps one open source per own stream and lifetime. Roles,
receiver checkpoints, snapshot records and release frames all append under
`SharedJournal.Exclusive`, and each reads its next position inside it. A source
that failed stays refused until the daemon restarts, also after a re-install.
Nobody else may open one of these streams for writing.

## Earlier streams

Each lifetime writes a new journal, so after a restart the last one is an
earlier stream. They are found by directory and then **opened**: the open syncs
the stream directory and the spool, and only then may anyone act on what they
show (review 105-3, P2). A stream that does not open or a foreign name is
reported; their number has no bound (hc5). Those that open are delivered;
**nothing is trimmed** while one is unknown, since it may hold what forbids it.

## Transport

- **Frames** go on one bulk connection per direction, dialed by the creator on
  the live session. Only the creator sends its stream; a copy is not forwarded.
  A frame of another session, launch or creator ends the connection.
- **PROGRESS** goes on control: the exact checkpoint frame from the replica's
  own stream, once durable. The trim of a copy needs every replica's, not only
  the creator's, so it goes to every node that takes it: one whose present
  lifetime has opened a bulk connection here, on this session or an earlier one.
  Every node with the key opens one to each replica. A node without the key
  opens none and would close the session on a PROGRESS (review F2).
- **No frame is acknowledged alone.** A gap ends the bulk connection and the
  creator starts again behind the last checkpoint it knows. Without one it
  starts at frame 1, so frames can arrive twice.
- **A frame below the base of a trimmed copy** cannot be compared any more. The
  receiver refuses it by name (`receiver.ErrReleased`), nothing changes, and the
  connection goes on to the frames the copy needs.
- **A copy that takes nothing more** (conflict, limit, failed disk) does not hold
  up the creator's other streams. Its frames stay owed.
- **A full copy that has room again** goes on, on the same connection (review
  F3). The replica sends its last PROGRESS a second time. That is never done
  otherwise and asks the creator to start again behind it; what was still on the
  way is skipped.
- Bulk reads never run on the carrier's worker. A PROGRESS does, and only updates
  a table.
- **A push is paced** (hc5 review, H3): 128 PROGRESS per step (1 s) and peer, an
  eighth of the peer's inbox, since nothing acknowledges one and a full inbox ends
  the session. The next step goes on behind the last one sent, also in a new
  session. Before these goes the one of the journal that the peer writes now, if it is
  due (hb5 review, F5). So 4096 checkpoints take 33 s, and with two peers that push, a worker
  that is held for more than about 4 s can still lose the session.
- **The own stream is held in turns** (H1): a flush pass writes at most 16
  checkpoints before other appends get their turn. Before each it asks whether the
  authority is still open, and ends if not (hb5 review, F2). With 4000 copies the longest
  turn took 35 ms on a simulated disk; on a real one add 16 syncs, and for a
  departed origin the reading of its copy.

## A round

The catch-up service runs one round per install: the receiver, the delivery loop
and the trims. An install ends the round before it builds the next, so no two
receivers have one copy open. A replica whose lifetime is not known yet is not
guessed: nothing is sent to it, and every trim waits.

A checkpoint is written only for frames that are synced. A failed sync in a copy
ends that copy until the next install. If the write of its last frame was cut off, that
install sets the beginning of the frame (or seal) aside, says "copy cut short", and the creator sends the
frame again ([rules](../design/Core-client-release.md#a-copy-whose-last-frame-was-cut-off)).

**A copy that lost frames is reported at the start** (review F1). Every lifetime
writes another own stream, so the receiver also reads its checkpoints in the
earlier ones; the highest counts. A copy that ends below it is LOST: the log
says "copy lost frames" with both numbers, in every lifetime until the frames
are back. The first new checkpoint then names what is still there, and a creator
that has the missing frames sends them again. It stays LOST until the confirmed
frame is there with its hash: no reader, no trim, no `Holds`
([rules](../design/Core-client-release.md#before-6e-before-a-recovery-that-asks-or-before-a-trim), 4 and 5).
One that cannot send them any more does not end it, and no daemon resyncs yet: until then such a copy stays LOST, and on A the volume stops
taking writes once its view is full. `refused_copies` ("Observation") names it, and [a proposal](../design/Core-client-release.md#how-a-loss-ends-way-1-is-built-2-to-4-are-a-proposal)
says how it may end. A stream that does not open is read only if nothing but its last write is cut off ("Earlier streams").

## Trims

With `CatchUpOptions.Retention`, which only tests set, one goroutine makes a
pass over each stream, each under a lease of its own: earlier streams, copies,
then the current own stream. The rules of the
[retention GC](Checkpoints-W3-daemon-retention.md) hold for all of them. The
release frame always goes into the current own stream.

- **An earlier own stream** is trimmed like the current one, own-stream evidence
  included. A checkpoint there stops counting when the current own stream has one as
  high ([rule](Checkpoints-W3-cleanup.md#how-many-journals-an-epoch-has-room-for)).
- **A copy** also keeps the frame that this node's own durable checkpoint of it
  names, and all after it: without that frame the next lifetime reads the copy
  as LOST. It needs a checkpoint of this lifetime, and one from every other
  replica [within the copy](#the-write-floor). The archive may end behind the copy's tail: a copy can lag, and
  nobody owes it trailing checkpoint frames.
- **Order of locks:** the sender (`Maintain`), the own stream (`Exclusive`), the
  receiver. A trim holds them until its reopen has ended.
- **A failed reopen** of a copy ends that copy only. A failed own stream stops
  every trim until the restart.
- **A cut trim of an earlier lifetime** is finished by the next one. When the
  last instance has lost its frames, the anchor's release is read from the
  earlier own stream (`TrimConfig.OtherRelease`). It must name exactly that
  stream and end, otherwise nothing is unlinked.
- **An earlier journal that is not known** refuses all trims.
- `ReserveRelease` starts with the trims, never without them: room that no trim
  frees would only stop the stream earlier. It is turned on once per own stream.
  The peers it holds checkpoint room for follow **every** install at once, also
  between two rounds; without an installed authority the stream takes no new
  work.
- **Superseded anchors** ([compaction](Checkpoints-W3-cleanup.md#anchor-compaction))
  are unlinked under the own stream's lock, those of a copy also inside the
  receiver.
- **A stream whose origin left S** has its checkpoint written again near the tail
  like that of a quiet one. One in an earlier stream is written to the present one
  first, if the copy holds what it claims (qb5).

## Observation

`replication-lag` carries `retention` with the key:

| Field | Meaning |
|---|---|
| `refused` | why no stream at all is trimmed: no lease holder, limits too small for the reserve, an unknown earlier journal, a failed own stream |
| `checkpoints_blocked` | copies whose checkpoint waits for the own stream to roll ("Limits") |
| `streams` | per stream: passes, trims, `through`, and of the last pass what blocked it, which replicas lack the release frame, and the error |
| `omitted` | streams left out |
| `archive` | free space, size and [limit](#the-archive-and-its-limit) of the disk with the journals, and `OK`, `FULL`, `TOO_SMALL` or `UNKNOWN`. `OK`: at least the limit is free, and this node's last checkpoint was not refused for want of room (`refused` says why it was) |

`refused_copies` is there without the key too, on every node, while there is such a copy: one that the node does not read, trim or count on.

| Field | Meaning |
|---|---|
| `stream_origin`, `stream_journal` | whose journal it is. The node's own stream stands for all its copies |
| `reason` | lost frames, a conflict, full, or why it does not open |
| `through`, `confirmed` | the copy has every frame up to `through`; the node once confirmed `confirmed`, if frames are missing |
| `cut_frame` | the beginning of the next frame is there and waits for the whole one |
| `needs` | what ends the loss: usually the frame that the creator must send. Where nothing ends it yet, it says so |

What a person can do today about a lost copy: start the creator with its journals if it is down, and keep all files of both nodes. Nothing else ends it.

To fit one 16 KiB frame a reply has at most 18 lag entries, 6 streams and 3 refused copies. Those entries and streams
that need attention come first, and `omitted` (`refused_copies_omitted`) counts the rest. If it is still too large, since an odd byte of an
error takes six in JSON, the longest list loses its last element until the reply fits, and says how many are missing (also `disconnected_omitted`, `refused_omitted`).
So the reply is never refused for its size.

## A denied request

A capture closes admission at A, so a `BUSY` is an everyday answer. It must cost its origin neither room
nor a false "in doubt". Key: `all_origin_client_io` (needs `all_origin_retention`). Without it A takes no
REQUEST, so nothing is denied. The wire is unchanged.

**Who tells whom.** A tells the one origin (O) that sent the REQUEST, on the session it came on, by
REQUEST_REPLY. No other node hears of it and no journal has it.

| State | When | O takes it as |
|---|---|---|
| `DENIED` with a code | (without a hold) the plan refuses, the view is full, a slot holder is late, a first report is missing, A's ledger knows the ID (`Stale`), the plan is not what was asked (`Unavailable`: look again, then ask again) | final |
| `BUSY` | a hold of a capture or an install, asked before the ledger: under it an ID that the ledger knows hears `BUSY` too, not `Stale`; no room for the request in A's admission budget | final |
| `UNSUPPORTED` | the plan does not know the operation | final |
| `QUEUED`, `BOUND`, `ID_CONFLICT`, `RETIRED_ID` | A never sends them today | nothing: the operation stays in doubt |

A request that breaks the protocol (another launch, a document that no node with the key sends) still ends
the session. So does an ID that A has queued or granted: a denial would deny what may still be done.

**What O concludes:** this submission got no grant and never will. So its room goes back, `Wait` ends,
`Status` has the denial, the same claim again gets the same answer without a message, and `Cancel` sends nothing.

**What O never concludes:**

- that a frame is gone, durable, covered or not needed. A denial names no frame, and no trim, checkpoint,
  release or survey may read one;
- that the *ID* never had an effect: `Stale` says the opposite with the permanent ledger, and without it also of an ID that was refused after its plan. Only this submission had none;
- anything about another operation, or that A has room, now or later.

A grant that comes all the same is a fault of A: O refuses it, which ends the session. The slot stays open, so **the
closure takes no write from any node until a new authority is installed**. No data is at risk. O does not decline
such a grant, as it does for a withdrawn request: its client path forgets a denied operation with the answer. To
decline, O would have to keep every denied ID with its claim, and denials are everyday and unbounded, withdrawals
are not. So the rule is A's: deny only what is not staged, and take it out before the answer.

**A full budget is not silent.** A counts these denials: `admission_full` in `replication-lag`, since the authority
was installed. The log has `WAITING(admission-full)` until a request gets room again.

**Lost.** A cannot send it: A ends the session. O then does not know, and says "in doubt" to its caller. On the
next session it sends CANCEL, never the REQUEST again; A answers UNKNOWN, and the room goes back.
**Repeated:** the first one stands. **Late:** one of another session, of an operation that O forgot, or after a
grant changes nothing. After a CANCEL it is as good as WITHDRAWN.

**An older node.** An older O gives the room back on the same three states; only `Wait` hangs there, and its client
path does not need it. An older A ends the session when its budget is full, which O takes as a lost denial.

**Not here:** the write's wait at the [frontend](Checkpoints-W3-producer.md): a guest sees `BUSY` at once.

## The archive and its limit

Trimmed frames live on only in the archive. Both producers check the limit and `replication-lag` reports it.
**No daemon writes an archive yet.** The disabled replica driver checks free space before INTENT for
chunks, tables, assembled files and controls, including claims named inside the baseline. It rechecks each write
and before changing copies. Overhead, growth and anchors need extra room. Refusal keeps the stage and pin. Reading
ROOT checks each assembled file's size and hash again. This proves local bytes only. Trims stay off.

**What goes in, and when.** Every sealed instance of every stream in A's inventory, before each capture, with
admission open ([format](Checkpoints-W3-producer.md#archive-artifact)). Never the open instance. It is a copy:
the frames stay in the journal until a trim. Before the first trim every *replica* must hold the checkpoint D
and all that it names, read back on its own disk. A replica that is away stops the trim, not the writes.

**The limit.** Archive and journals share a file system, and the archive may not take the room of the journals.
Limit: 10 % of the file system, at most 16 GiB, but always at least **four of the largest checkpoints that this
node can write**. The numbers and their reasons stand in one place, `archiveLimit` in `archive_room.go`:

- *10 %* is room for the journals to grow while somebody sees to the disk.
- *Four checkpoints*, for a small disk: one because its own bytes are not asked for and may go below the limit, one
  for the frames of what a full view still took meanwhile, and half of the limit stays for the write floor, which takes less. The largest is
  worked out from the bounds of the view: 8.8 MB in a daemon, 14.9 MB with `all_origin_retirement`.
- *16 GiB*, because a tenth of 10 TiB would stop checkpoints with 1 TiB free.

| File system | Limit with `all_origin_retirement` | Which rule |
|---|---|---|
| 1 GiB | 102 MiB | 10 % |
| 4 GiB | 410 MiB | 10 % |
| 16 GiB | 1.6 GiB | 10 % |
| 200 GiB | 16 GiB | the cap, from 160 GiB up |
| under 567 MiB | 57 MiB | four checkpoints; without the key 34 MiB, under 336 MiB |

`replication-lag` has `limit`, `free` and `total` under `archive`, and a `state`: `OK`, `FULL` (less than the limit is
free, or this node's last checkpoint was refused), `UNKNOWN` (the disk does not answer), or `TOO_SMALL`: the whole file
system has no more than the limit, so not even an empty one gets a checkpoint. A larger one helps or, on ZFS, room that
others in the pool give back: the total there is what the dataset holds plus what is free.

A capture that would leave less than the limit, counting all it still has to archive, is refused **before it writes
a byte or closes the gate** (the snapshot barrier holds its own gate already). So is one that cannot learn the free
space, and below the limit also one with nothing new to archive. Baseline and manifest are not counted: they may go
below the limit once, and then no other capture follows. The space is asked again before each artifact, so journals
that grow meanwhile stop the capture there.

The producer beside clients (`all_origin_checkpoints`) archives no frames, but it writes a baseline each time and
nothing deletes one. It keeps the same limit, asked once in each pass before it writes. A damaged current checkpoint
is still made whole below it. Without checkpoints a view that retires claims fills up, and A then answers `no space`.

*On ZFS* free is what this dataset may still get, quotas and reservations counted. The total is not the disk's: it
is what the dataset holds plus what is free, and shrinks when others fill the pool. So the limit shrinks with it, in the end
to the four checkpoints, and only those really protect. That is enough for the checkpoints, not for journals that go on
growing: a pool that others can fill **must** have a reservation for this dataset, on all three nodes.

**What may be dropped when it is full.** Nothing goes by itself. A full archive stops; it does not make room.

| What | Dropped |
|---|---|
| archive artifacts, and every manifest of the chain (the proof walks back through them) | never |
| all that a **kept** checkpoint needs: what its manifest names, *and* the claim artifacts, which only its baseline names. Kept are the current one and each that a release, a snapshot set or a running transfer names | never |
| the stores of earlier closures, each in a directory of its own, which nobody opens any more: they may hold the only copy of trimmed frames | never, until a rule of their own |
| `damaged-` files | never by the daemon: they are evidence |
| `tmp-` files | at every open of their store, as today; only A opens one, so on a former A they stay |
| **the rest**: baselines and claim artifacts of superseded checkpoints that no kept baseline names, and what an attempt left that neither a manifest nor a kept baseline names | later, by the dropping rule (step 5 below) |

**What an attempt left** (a crash, or a disk that filled up, between its first artifact and `CURRENT`) belongs to the
rest. Its *archive artifacts* need no room twice: before a capture is refused, A looks for them by their hash and
does not count what it finds. It reads each instance for that once in a daemon's life. The next checkpoint names
them, and from then on they are in the first row. Its *baseline and claims* are of a cut that hardly comes again.
They stay until the dropping rule. Then A's producer may take them, under the authority lease and the store's lock,
since then no attempt is under way. It is not built: the one deletion that exists, of `tmp-` files, goes by the
name alone, but this one has to read every kept baseline first, or it takes what is needed.

A baseline that cannot be read names nothing, so while one of a kept checkpoint cannot be read, no claim artifact
goes. Each checkpoint has a copy of the volume in its baseline, up to 1 GiB, so on a small disk superseded
baselines fill the archive long before the frames do.

**What a full archive does to writes.** At first nothing: they go on while the archive stands still. Without new
checkpoints nothing more is trimmed, so the streams grow, and one of two bounds ends it, both before a write is
acknowledged:

- a stream at its own bound refuses new work unwritten, as today;
- [the write floor](#the-write-floor): a node with less free space takes no new write from its guests, and A
  grants none. The answer is "no space"; what was granted ends.

The way out is more disk. Trims against a checkpoint that every replica holds already go on and need little room.
But on ZFS a trim gives nothing back while a snapshot has the files, and a snapshot set takes that of the journals
too: then the set has to go first.

**A disk that is full all the same** loses no acknowledged write, but it stops the trims of that node. The append
fails with half a frame in the own journal and blocks the origin. After a restart the node takes writes again, in a
new journal, but it cannot open the torn one, so it does not know all its streams and trims nothing. More disk does
not cure that: it takes [journal-repair-tail](Checkpoints-W3-daemon-retention.md#a-torn-earlier-journal), with
replication stopped on every node.

*Does the write floor prevent it? Mostly, not surely.* It keeps HomelabFS itself from filling the disk, copies of other
nodes' frames included. But another dataset, a lower quota or, not on ZFS as measured, [an answer that is
late](#the-write-floor) can still take the last bytes in the middle of an append. So there are two lines:

1. The write floor. It makes the full disk rare.
2. *Proposal, not built.* While less than the *limit* is free, or the free space is unknown, a node appends its own frames through a
   spool: written and synced beside the stream, then renamed into it. A full disk then fails before the rename and the
   journal stays whole, so after a restart it opens and its trims go on.

   **A frame that fails in the spool still ends the stream until a restart**, as a failed append does today, and for
   *every* writer of it: the origin, the receiver's checkpoints and the trims. The frame may have been sent while it was
   being written, so another node may hold *n*. If anybody then wrote another frame *n* here, two nodes would have
   different frames for one number. After the restart the node goes on in a new journal, as after a power cut, and *n* is
   never used again. Only the journal stays whole; the stream does not go on.

   `AppendSpooled` cannot be used for it as it is. After a failure it leaves the stream open, on purpose, for the trim. And
   it takes its room from the [reserve](Checkpoints-W3-cleanup.md) of the trim's own frames: client frames there would use up what the
   release frames need. It takes a writer of its own, with the normal class of each frame. The price is three directory syncs for each
   frame, of the spool's parent, the stream and the spool, but only on a disk that is nearly full.

What stays: a disk that fills from above the limit between two answers, and a power cut in a direct append. For
those the command stays the way out. A seal can go through the spool too: it is sent to nobody, and a journal without one
opens today. **To be settled by the review of the floor:** what the syncs cost on ZFS.

**What may still be asked.** A replica that lacks trimmed frames gets a resync from D, not frames from the
archive. The survey may ask one thing: does this node hold frames *x* to *y* of a stream, verified? Yes needs
every byte read (`VerifyArchive`). A gap, a stream that is not listed or a disk that does not answer is no "yes".
The archive never says that a frame is *not needed*, nor who needs it.

**A crash in the middle.** There is no move: copy, then name, then unlink, each durable before the next.

| Crash | Then |
|---|---|
| while an artifact is written | the journal has every frame; the `tmp-` file goes at the next open |
| artifacts written, `CURRENT` not moved | they prove nothing, so no trim uses them; the next capture finds them by their hash |
| `CURRENT` moved, nothing unlinked | each frame is there twice |
| during the unlinks | the stream's anchor is durable before the first one and decides: from it on read the journal, below it the archive |

A reader takes the journal first. Two different frames for one sequence are `ErrCorrupt`, never a choice, and a
frame in neither is a named gap, never skipped. *No such reader is built.*

**Order from here, and S1.** (1) this limit; (2) the archive on every replica, where one that is *full* stops the
trims of all nodes, like one that is away; (3) the write floor (built); (4) **the cure of S1**; (5) the dropping rule;
(6) the lease and the first trim. Nothing is dropped while a book is in doubt: a forgotten set may name it. S1 of the
[review](https://github.com/snonux/homelabfs/blob/hb5-review-h1h4/REVIEW-hb5-h1-h4.md): a record book that was
healed, or is new on a node that has written before, stays in doubt until every replica's book was read; in
doubt its pins are an error, so no lease is given. It must come before any lease holder with `Records`. The
archive is no substitute: it keeps the frames of a forgotten snapshot set, but not that they belong to one.

A replica that is gone for good would leave the doubt for ever. So an **operator** can end it, by a command and never
the daemon by itself: it names each replica whose book was not read, says that snapshot sets which **no readable
book knows** lose their pins (also those that only this node's own lost book had), and needs the digest of this plan to go on, like
[journal-repair-tail](Checkpoints-W3-daemon-retention.md#a-torn-earlier-journal). The decision stays in the book. If
such a node comes back, its book is read all the same: its sets pin again what is still there, before the next trim, and
one that already lost frames is reported, not taken for whole. *Not built.* Two conditions for whoever builds it:

1. It refuses while a named replica is connected, and once its book could be read after all. A node that is only
   rebooting is not gone for good.
2. The digest covers the state of every book that was read. A set recorded after the plan was printed changes it, so
   the command stops instead of taking that set's pins.

## The write floor

Built, on every node with `all_origin_client_io` (`write_floor.go`); without the key nothing asks. **A node begins nothing that
its journal disk may not have the room to finish.** If a disk fills after the grant, the slot stays open and nobody can write
any more, for good. So the disk is asked before there is a grant:

| Who | When it asks | With too little room |
|---|---|---|
| the origin, B or C | before it sends the request | `NO_SPACE`; nothing was sent, and the other nodes go on |
| A | before it plans a grant | it denies the request: `NO_SPACE` on every node; reads go on |
| any node, for a copy of another node's frame, or a receiver checkpoint | before it writes it | it waits; with trims on, what a trim waits for goes further down (below). The creator still owes the frame and sends it again once there is room. No granted write waits for it |
| the node that trims, for its own release | before it appends it | the release waits for a later pass, and the trim with it; no writing ends |

If the disk does not say how much is free, a new write gets `UNAVAILABLE` and a copy waits.

**How it is computed**, from the bounds of the view and not from the size of the disk, since a write needs no more on a large one:

- *A frame:* 128 KiB for the claim in its grant (twice `MaxClaimBytes`), 4 KiB for what a later frame adds, and 128 KiB for the
  file system, since ZFS writes the last record of a file anew before it frees the old one: 260 KiB.
- *A slot:* eight frames, three of the origin and five of A. In the end every node has all eight, its own or as copies: 2.0 MiB.
- *Kept:* two slots, the open one and one that a lost session left in doubt: 4.1 MiB. Copies and receiver checkpoints stop there,
  so they never take the room of a granted write.
- *What a trim waits for*, only with trims on, goes further down, else one node at the mark would end the trims of all, its own too,
  and only those free room. The open slot keeps its 2.0 MiB; the second one, in doubt, may lose some of it. Each file is asked
  for with the room of all that follows it up to the unlink, as so many files of 130 KiB above the slot: a release of this node 3 (with its intent and
  anchor, not asked for again); a receiver checkpoint that confirms a release, moves an old pin or is the first of its stream
  after a start 4; the copy of a release 5; the copy of a checkpoint in front of one 10: 6 since a copy takes frames in order, and 4 that stay for two low nodes (L2 below).
- *The floor:* twice that, **8.1 MiB**, so that the copies of what was granted before do not stop as soon as new writes do. Each further
  request of this node that is still in doubt adds a slot.

It is less than half of the smallest [limit](#the-archive-and-its-limit), so A stops its checkpoints long before.
`replication-lag` names it as `floor` beside `free`.

**What still gets past it:**

- *Another user of the pool*, a snapshot or a lower quota that takes the last 8 MiB between the look and the last frame of that
  write. Then it is as before: the slot stays open for good. Only a reservation for this dataset, on all three nodes, rules it out.
- Two daemons on one file system: neither knows what the other has granted.
- *This node's own writes, if the disk answers late.* The floor believes each answer. On a file system that counts new blocks only
  seconds later, some 75 writes of 16 KiB pass it, and the slot stays open with nobody else on the disk
  (`TestReviewShowsAnOldAnswerPassesTheFloor`, an answer 5 s old). ZFS does not do that near its limit, see below.
- A disk that fails or hangs. What a write needs from it before it has a slot holds the origin or A's stream as a hanging append. At B or C the
  other nodes go on, at A reads stop everywhere too. **If a write has or gets its slot then, all writes wait** until the disk is back, as if a node
  died with one open. Nothing false is confirmed (`TestLabRowBrokenDiskThreeVMs`).
  **A stop of that daemon waits for the disk as well**, and **its status socket may not answer**.

**How late ZFS answers**, measured on FreeBSD 15.1 with synced appends of 4, 32 and 130 KiB, one and two writers, and `df` after each:

| Really left | Limit | The answer is late by at most |
|---|---|---|
| 4 to 8 MiB | a quota on the dataset | 0.12 MiB |
| 4 to 8 MiB | a small pool that fills up | 0.02 MiB |
| far from the end | either | 39 MiB |

So ZFS counts exactly when the limit is near, and the 4.1 MiB that are kept are far more than it is late. Hence the node does not
add up its own writes (decided 2026-12-24). This holds for what was measured: another file system, another release or a pool
that others write to at the same time was not.

A node that stays below the floor falls behind. Nothing trims yet, so the others keep every frame for it, and only more disk helps. With trims, **a low node trims for itself first**, which needs nothing that it lacks while it is the only low one: the others take the releases of its own streams, and for a copy that lags it keeps the newest checkpoint of each replica that lies within the copy, beside the newest one. With that room it takes the ordinary frames it lacks and the others' releases behind them; until then their trims wait. Three rules of task 8l5 (`trim_hold.go`) hold before the first trim:
**L3: releases that wait are counted.** A release waits from its write until its unlinks, and all that time two files are held for it, its intent and its anchor. Every question above adds two files for each release of this node that waits. Below what is kept a node begins no second release while one waits: the second stands behind the first in the same stream, so no node can confirm it sooner, and it would take the room that L2 needs. A node that has just started does not know which of its releases wait. Until one round of passes over all its streams has ended, it begins no release below what is kept, and what a trim waits for stops at what is kept like any other copy (fail closed). A round counts only when every pass has checked for a waiting release (R2 of the review of 8l5). Finding a waiting release, reaching the write floor in Trim or completing a trim counts as a look. Even known pins can stop a pass before the release search. For a skipped pass the node checks the current journal for a release of that target. If the current journal itself skipped the search, the node checks for any release. Only a complete read proving absence counts in either case. An unknown floor on an earlier own stream or a read error keeps the round uncounted. This lets a low node with a fresh journal progress while it waits for a checkpoint. The daemon still writes a new journal for each lifetime. A release that a pass no longer finds waiting, without having unlinked, keeps its two files, as long as its stream is one that this node trims: each round over all streams forgets the releases of streams that are no target any more (R3 of the review of 8l5), since no pass will ever end them. The refusal "another release of this node waits" names the journal and the node of the stream that holds the room, and how many more do.
**L2: two low nodes free each other.** B's release needs C's copy of it, and C's needs B's. So a node of which a release waits for the others takes what *their* trims wait for without the room of a further release of its own, which could not end before the waiting one: its own checkpoint that confirms a release with 1 file above the slot and what is held, the copy of a release with 2, the copy of a checkpoint in front of one with 3. Without a waiting release the copies of checkpoints stop 4 files higher than the ladder needs (10, not 6). So a node that they brought down to there still writes its release (3 files) and takes the other's with up to four checkpoints in front of it (6 files). One of the two is enough: it confirms, the other unlinks, has room and confirms in turn.
**What stays open, and how it shows.** Two low nodes still wait for each other, and only more disk on one of them helps, if neither had `n + 5` files above the slot when it wrote its release (n: the other's checkpoints in front of its release that this node lacks; so always with n above 4 at a node that copied checkpoints brought down), or if either lacks an ordinary frame of the other. Nothing is lost, no slot stays open and nothing hangs: new writes get `NO_SPACE`, and each pass ends at once with the reason, which `retention` shows for the stream ("waits for room", or "another release of this node waits"). **A stream that found no room is asked for again (task ll5, R1b of that review).** A node that refused the first frames of a stream has no copy of it and so no checkpoint to ask its creator with. Once it has the room of a slot above what is kept, it opens the empty copy, writes the one checkpoint of this lifetime that says "nothing yet", and sends it twice, which asks the creator to start again behind it, at the first frame: the question that every copy asks today, so the wire does not change and a peer of before answers it. It asks once for each time the copy was refused and then had room; a refusal comes back only after that room was seen, so not for each frame. This acts with trims off too, on a node with `all_origin_client_io`: one frame of 2 KiB in its own stream for each such stream, once in a lifetime; without that key no copy is ever refused for room and nothing changes. What it costs (S2): that one frame, and one more that opens the node's own stream if it never wrote, as on a node that only copies. With trims on the empty copy is a target, and its pass says "this lifetime has no checkpoint of it yet" until frames come; no trim, release or acknowledgement rests on it. So after a restart of one of two low nodes, whose releases stand in a new journal, the other one gets that journal once it has freed itself. With three low nodes that is not enough: the new journal begins with ordinary frames, which a node that cannot free itself has no room for, so it is the case of the lacking ordinary frame above. **A node with nothing sealed that a checkpoint covers needs more disk.**
**After a restart** the older checkpoints of the other replicas are gone from memory. If a replica's newest one ends beyond this node's copy, the node reads its copy of that replica's own stream, where a checkpoint is a frame, and takes the newest one of the same lifetime and the same stream that ends within the copy; it is kept in memory from then on (`olderInCopy`). That cures a replica that wrote a frame of its own after the checkpoint, since a checkpoint is not sent alone and an owed frame takes it along: A, which writes for every grant, nearly always. **Open, due before the first trim:** a replica whose checkpoint within the copy never reached this node, or whose copy here was trimmed past it. Then the trim of that copy waits until frames arrive, and a low node needs more disk. **Decided 2026-12-25 (review `REVIEW-8l5-2.md`): the rule "a creator that is asked sends its stream to its last frame, the checkpoints that it does not owe too" is not built, neither now nor as it was written here.** It is safe for the data, but for a node that only copies the tail is every checkpoint of its lifetime, sent whole for each question, and on a low node those copies take the room that L2 needs. **The default is the smaller rule:** the replica sends alone, as PROGRESS, the one checkpoint of its own that ends at or below the asker's checkpoint of that stream. A node of today refuses a PROGRESS that goes back, so this changes the wire: it is built only when the wire changes with a next version for another reason, and behind the key that turns trims on. What the review asks of any such rule holds for it: with trims off nothing new goes over the wire (D1); the replica answers once for a session and stream, since it cannot tell a new question from "room again" (D2); it must not bring a low node down to where `n + 5` fails, which one PROGRESS without a copy cannot (D3); and its tests are those under "What must be tested" there, as far as they apply (D5): a peer of before on either side, the lag vector and "converged" unchanged, a restart or crash of either node after the answer, trims off. **Left open after it:** a checkpoint that the replica itself has trimmed away. A copy *here* that was trimmed past the checkpoint (D4) the smaller rule cures while the replica still has the frame, as it needs no copy; it is kept in memory only, so it is asked for once in each lifetime. The replica has often trimmed it too, since both trims rest on the same confirmations. Sending the stream again would not cure D4, since a creator starts behind this node's checkpoint.

## Before any lease holder

The [durability review](https://github.com/snonux/homelabfs/blob/gb5-review-1/REVIEW-gb5.md)
passed the key as it is and blocks a lease holder until all of this is done:

Lease and archive

1. **A survey with a real source for every category and stream**: own, earlier
   and copies, on every node. It includes the redo, snapshots
   (`snapshotServe.Pins`), barrier records, and takeover and resync as readers of
   copies. Without a source the answer is UNKNOWN, never NONE: the executor does
   not check a wrong lease.
2. **The lease excludes installs** until the last unlink and sync. Otherwise a
   trim that holds the own stream and an install that holds the replication state
   can wait for each other for good.
3. **Checkpoints reach the other nodes, and the archive is proven durable on more
   than A** before anyone trims. Otherwise every node could trim against the one
   archive on A's disk (F4). E1 must say where the archive has to be.
4. The producer's own list ([producer](Checkpoints-W3-producer.md), "Not done" 1,
   2, 3, 7 and 10).

Code

5. F1: done, see "A round".
6. F3: done, see "Transport". Open: a copy is not trimmed while another replica's
   checkpoint names a frame that the copy does not have, since nothing here can
   check that name. A copy that is full before the others' are so stays full. With
   the same limits on every node they fill up together.
7. F2: done, see "Transport".
8. Done: the merge of ib5 slice 2, see "Trims".
9. Denials of A that reach the origin: done, see [A denied request](#a-denied-request). Room for barrier records: done (hc5).
10. **hc5**: done, many journals and the 65th restart. **sc5**: done, the
    checkpoint budget (limit 1).
11. **qb5**: done, [own-stream evidence](Checkpoints-W3-daemon-retention.md#own-stream-evidence).
    The lease holder must pass the daemon's record book as `CatchUpRetention.Records`,
    but **not before the cures of Q1 and of F1 of its review are reviewed** (a lost book, same section). Until
    then limit 4 stays, and with it limit 1 for a node with snapshot records.
12. Done: [a torn earlier journal](Checkpoints-W3-daemon-retention.md#a-torn-earlier-journal),
    which stops every trim, has an operator's command.

Proof

13. Done: tests for the seven rules marked high, the full copy, and rolling
    journals only with the key.
14. Open: a trim of an earlier own stream can remove the release frame that a cut
    trim of a copy needs (F6; a stall, no loss). Going back to no key after a trim.
15. A lab run with disposable volumes, a real disk and a real crash.

16. **F7 covers copies and journal evidence.** A directory may exist even though its
    creator never synced the name. The receiver's `mkdirAll` and the journal's
    `mkdirPrivate` for torn and quarantined tails sync every parent even on reuse
    (`TestConfirmedCopySurvivesKillBeforeDirectorySync`, `TestExistingEvidenceParents`).
    Suffix copies, placement logs and registry objects also sync every parent on
    reuse. They sync the directory before counting an existing frame, record
    or matching object. Registry objects written in place need a successful
    file sync and close first. Transition logs sync parents since `fa666966`.
    Formation now syncs both parents on reuse (`TestFormationSyncsExistingParents`).
    `installRoot` and `DirPreserver.Preserve` sync existing names since `0641e34d`.
    Own journals, the spool, the reclaim intents, the closure store's archives and
    the promises sync every time. `openJournalRoot` syncs nothing itself; the node's
    start syncs the control directory before the first frame.

## Limits

1. **A node that writes little stops confirming after the loan** (sc5). Checkpoints
   may take 1/8 of an own instance (R15), at the default limits 512. One node's
   checkpoints of two busy streams use that up in 257 seconds (simulated), and only
   its own writes began the next instance. A busy node stopped too when it wrote
   less than 7 frames for each checkpoint. Now checkpoints may take 1/32 of the
   whole stream more
   ([rule](Replication-protocol/03-claims-recovery-async-obligations.md), D7). That
   lasts about 20 hours for two busy streams (calculated). **Without trims it ends:**
   then `checkpoints_blocked` rises, no data is lost, and the creators do not
   converge until this node writes, a trim gives the loan back, or the next lifetime
   begins with another journal. The price of a used-up loan: about 150,000 more
   files, which a peer gets before the next frame of this node: about 10 minutes at
   256 frames a second (calculated). A start reads each of them about three times:
   54 s with the files in memory (measured), longer from a cold disk. A
   delivery pass at rest no longer grows with them: 0.05 ms and 11 KB allocated, and
   11 MB of memory stay taken (measured by the author of `splitRuns`; before it 0.65 s,
   636 MB and 210 MB). Every lifetime can use up a loan of its own, and all of them stay.

   *Who gives the loan back:* only a trim of this node's own stream, since the loan is
   counted from the retained instances. What holds an instance holds what it borrowed:
   - today no daemon trims, and beside `all_origin_retirement` a trim is refused
     (`errTrimAndRetirement`), so there the loan lasts one lifetime;
   - a snapshot record holds its instance and all after it until the record book has
     it durably (qb5), so without `Records` nothing comes back from there on
     (`TestSnapshotRecordKeepsTheLoan`);
   - with fewer than 56 instances the last two, which no trim takes, can hold all of
     it. Not cured: the bound of 5/32 is worth more than small limits, and no
     key sets these.

   *What it costs a checkpoint pass of A* (9d5) is in
   [the bounds](../design/Core-client-receipts.md#the-bounds). The room rules of hc5 hold
   as before: a borrowed checkpoint is new work to the reserve and leaves the held room.
2. **4096 streams of an epoch**, those of all nodes together: with more there is no
   closure checkpoint and no trim. The directory of an earlier journal never goes.
   `homelabfs_journals_left` counts down to it
   ([rule](Checkpoints-W3-cleanup.md#how-many-journals-an-epoch-has-room-for)).
3. An own stream keeps policy frames for good, and the checkpoint of a stream whose
   origin left S while the copy does not hold what it claims.
4. **Snapshot records stay** without `CatchUpRetention.Records`, or from the first
   one on that the record book could not save.
5. A trim holds the own stream, and for a copy the receiver, until the reopen
   has read every retained byte. Writes wait meanwhile.
6. A peer that takes nothing can hold up a delivery pass or a PROGRESS for 10 s.
7. Streams of earlier epochs or configurations are not delivered. A torn earlier
   journal waits for the operator (item 12).
8. One volume per authority; more are refused.
9. A lost copy that its creator cannot fill again stays lost: nothing in the daemon ends it.
10. **A disk that hangs in a checkpoint** also holds up `replication-lag` and an
    install, and with the install all session handling of that node (F5).
11. **More than 4096 streams in PROGRESS** (H2): the others are dropped, the session
    stays, and the log says so. Their frames stay owed, also those of a present
    journal. The way out is that of limit 2. One checkpoint can still be written
    just after a promise, which is asked before each write. So a recovery must not take
    the end of this node's stream, read just after its promise, as final.

## Operation

Set the key on every node. A node without it neither takes frames nor sends
PROGRESS, so the others stay BEHIND, but READY stays: nodes may be restarted one
by one. A restart needs a new authority, as before. Copies and rolling journals
need disk space that nothing gives back yet. Turning the key off leaves all
files. The copies are then not used; a daemon that goes back to no key was not
tested.

## Default path

Without the key: `SegmentJournals`, 16 connections, no service, no goroutine, no
bulk connection, no `origin-reclaim-v3/` and `replication-lag` denied, as before.
Default-visible code: roles append through a handle that takes a lock when the
source is shared; the receiver's named refusal below an anchor; two optional JSON
fields that are absent.

## Tests

- `normalnode/shared_journals_test.go`, `earlier_streams_test.go`,
  `catchup_transport_test.go`: one writer, earlier streams, the transport.
- `normalnode/catchup_test.go`: three nodes; one failed step at every point of a checkpoint.
- `normalnode/retention_streams_test.go`: `TestTrimEachKind`;
  `TestTrimFailedStepEachKind`, one failed step at every point of a trim of each
  kind, live and with a crash, then the next lifetime; the service's own loop;
  the refusals.
- `retention/trim_other_test.go`, `receiver/trim_test.go`: the parts alone;
  `normalnode/retention_streams_room_test.go`: peers and anchors.
- `receiver/budget_test.go`, `normalnode/retention_loan_test.go`: the loan alone; three
  nodes for eleven minutes of simulated time; trims give it back; random work.
- `daemoncli/retentionserve_test.go`: three daemons over loopback; the key alone keeps every file.
- `normalnode/catchup_review_test.go`, `receiver/earlier_test.go`,
  `daemoncli/retentionserve_mixed_test.go`: the review's findings F1 to F3, its
  seven high rules, every mix of nodes with and without the key.

## Not done

What is open under "Before any lease holder", and the limits above.
