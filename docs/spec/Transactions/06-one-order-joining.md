# Cross-volume transactions, part 6: the joining of the one order (r15 slice 4d)

> **What:** how runs of phase slots and ordinary writes join in A's one order, and what B must say
> first. **When:** before changing B's word, the joining, or the key that turns runs on.
> **Sections:** 1 B's word; 2 the messages; 3 no word; 4 B does not answer; 5 B is lost; 6 who
> answers a write that cannot be proved; 7 the joining; 8 the parts, with the key's conditions;
> 9 not solved here.

Status: text of 2026-12-24, corrected after its review and that of 4d-1 the same day. It fills in 4d of
[part 5](05-one-order.md), whose words it uses. *Owner* marks what the owner decided; the rest is decided under the
owner's delegation, and the owner may override.

1. **B's word.** A feature bit alone cannot be it. Two nodes have a session only if their
   bits are equal ([Transport](../Transport.md)), so a B of an old version would have no
   session, not one without runs. So there are two things:
   - *Feature bit 3* says that a node knows the two messages of item 2. It needs bit 2, so
     the descriptor goes from 7 to 15. No key offers it before 4d-6; until then the bytes
     are those of today. All nodes change together, as with any wire change.
   - *The word* is a message of B for one authority and one launch. *Owner:* it is tied to
     B's two roles really sharing one order. One function builds the order and both roles,
     and only what it returns can make the word; no setting and no other code can. The
     daemon builds no memory role on B today, so it gives no word until 4d-4b.
   - *Before the install* there is no authority at B and no role, so nobody can give the word
     then. A launch says "I build both roles over one order" as a plain property of the
     launch, like its version. The choice of B reads that; the word itself comes after.
2. **The messages.** Both are control kinds of the class Live, only between A and B, and an
   Authorizer refuses them from anyone else. The grant and fragment frames stay as they are.
   - *47 `OrderKnown`, B to A:* authority hash, `Order`, a random identity made with B's order,
     and `Last`, the last slot whose certificate B took. The first one is the word, each
     later one the answer to 48. B sends it after each READY, so a lost one comes again with
     the next session. An empty `Last` says "none, or a slot is open now": with the `Order`
     that A knows, or beside an open slot of B at A, it changes nothing. A `Last` that names
     A's own slot, selected and not yet protected, is right: B took the result, and A did not
     hear it. It has a third field, *lost*: the word is taken back (item 5). B sends that at
     once, not only after a READY. A word never overtakes an acceptance on its connection.
   - *48 `OrderCertificates`, A to B:* authority hash and 1 to 256 certificates, oldest first
     and without a gap. One is about 1 KiB. The encoder also ends a message at 1 MiB.
   - *With a grant:* A sends 48 on the same connection directly before the fragment or the
     phase grant whose M is B, and does not wait for the answer. Neither the engine's message
     nor `Prepare` carries certificates. After each READY A sends again all its messages of the run's open
     slot, B's behind its word, but only while that run holds the slot: the grant of an ended run
     would undo B's or O's work on the next slot.
   - *Both again although the grant came through* (C5): B has the slot open then. Certificates
     that end at or below the predecessor of that slot are known, and `Learn` changes nothing
     and gives no error. Any other row beside an open slot is refused. B's role answers the
     repeated grant as before, and a B that took 48 only says so at READY and gets no 48 again.
   - *Phase frames* (N5): a grant and its answers go as live DATA, each frame once and only from
     its creator; the receiver keeps those of the newest four slots and builds the engine's messages.
     A frame from another node than the slot's party ends that node's session. An origin sends a choice or
     result only after its sync, also on a repeat, so the frame itself says that it is durable (a `DURABLE` could be overtaken).
   - *Ahead:* A sends 48 at the latest when 128 certificates wait, so that the answer can be
     back before 256, and as soon as a write waits for room, so that a B that is well owes
     nothing after 5 s. While B has a slot open, A sends none.
3. **No word: runs stay off, and writes go on.** *Owner:* no write waits for the word. That
   holds for the writes of the others. A's own writes, whose M is B, are refused
   `UNAVAILABLE` by name before their grant while B lacks a slot, for B would refuse them
   after it: before the word from the first slot on whose M was A.
   - No word is no answer: the rule and the end are those of item 4, and a late word works.
   - A new transaction or session is answered `UNAVAILABLE`, by name (`WAITING(order-word)`).
   - *A successor's first run* holds the setup records of the old chain. Without the word it
     is taken back after `slotHolderWait` (5 s). Runs are then off for this authority for good,
     also if the word comes later, but only runs: with the word B gets what it lacks, and A's
     own writes go on: a run without the old sessions and floors before it is what
     part 5 forbids. Those 5 s count only while a write or a barrier waits
     behind that run (`Machine.NoHurry`, asked with each look at the slot; n15, 2027-01-01): B's
     session may come later than that behind a takeover, and then nobody had any use of its end.
     A transaction behind it waits for the word, or until its caller gives up. Once runs are off,
     `replication-lag` says it at A: `transactions`, `off`. The adopted transactions without a COMMIT decision give up the view's
     reservation; the next `Recover` aborts them, which has no effect. Nothing of the old
     chain is lost: it stays, unanswered here, and the next `Recover` must read past an
     authority without phases (slice 5).
   - *The exception: a COMMIT decision without a protected RESULT.* `Recover` knows it, and
     each crash of A between the two leads there. An ordinary write would build on an image
     without that rename, and somebody may have read it already. So this first run is never
     taken back, and it starts when the word comes, however late. Until then A answers each
     write and each new transaction `UNAVAILABLE` at once, and it refuses reads and barriers.
   - *The way out of the exception,* if no word comes: a new authority with another B, by an
     operator's command. *Owner:* there is no automatic transition. Today `authority-install`
     makes only a first install and refuses to replace one, so this command is still to be
     built (4d-5), and no key may come before it. The status says
     `WAITING(order-word)`, which B is asked, since when, the identity of the transaction, and
     that an operator is needed for a new authority. If no launch has the property of item 1,
     it says that nobody can be chosen.
   - *The key switched off:* a node without it refuses a chain with phase slots by name, and
     writes nothing after it. The key may go off only after a clean end: no open transaction,
     and a new authority whose base holds no phase slot. The way back is the key.
4. **B does not answer.** After 256 slots without an answer A gives out no further run. The run
   that holds the closure goes to its end. Queued runs are refused `BUSY`; the writes of others
   go on, and A's own are refused as in item 3. There is no "for good": the first answer that
   brings the row below 256 lets runs and A's own writes begin again.
   - *Reading back:* A keeps at most the newest certificates in RAM, and for each 128 older
     ones the name of the last. It reads such a part back from its own streams, from its last
     to its first, as each names the one before it, and sends the parts oldest first. No part
     is read twice for another one. A trim stops before the oldest certificate that B lacks.
     An error of the reader changes nothing, nor do bytes that are no whole frame, and the
     next call reads again. Only a proof that
     A's streams do not hold a certificate (gone below the trim, or another frame in its
     place) turns runs and A's own writes off at once.
   - *A run without room* in another volume's stream is refused `BUSY`, and B is asked until its
     next answer, for the trim there may wait for it.
   - *The end, owner:* when A's stream is about to run out of room, A gives the row up, lets the
     trim go on and turns runs off for this authority. That is when a write finds no room and
     B owes 256 slots; or fewer, and the write has waited 5 s. Then a write that cannot go on,
     staged or not, is refused by name (it has no grant, and the view drops its candidate):
     `BUSY` for the one that waited, `UNAVAILABLE` for those behind it. None is left
     without an answer. The price is that of "no word": A's own writes are refused, for the life of the
     authority, even if B owes one slot only and was away for just 5 s.
   - With runs disabled a write without room waits, as today.
5. **B is lost.** The process keeps the order and both roles by authority hash, as A keeps
   `errSpent`: a second install of the same authority gets the same objects.
   - *Owner:* a B whose order was made again counts as lost, and nothing heals it. One object
     of the process builds the partners and knows for which authorities there was one. A
     second one refuses each slot, and `Seal` says `ErrLost`, not "nothing accepted".
   - A B whose phase role lost its copies or was sealed is lost too. So is one whose right a takeover stopped, but that one keeps its copies. In each case B tells A at
     once, and A counts another `Order` as lost also if B does not say so.
   - Then runs and A's own writes are off until a new authority, and the writes of others go on.
   - *A run with work of A's own,* also if that comes later in it, is taken back if it was granted nothing. After a grant its slot stays
     in the chain, and the run ends by name: the engine fails with `WAITING(order-lost)`, and
     whoever asked for it gets `INDETERMINATE`, for the next `Recover` decides it. All that is
     or comes behind is refused `UNAVAILABLE` at once, until a new authority (item 3).
   - *An ordinary slot of A's* open at B: the same for what is behind it, but the slot ends as
     usual if B's ordinary role is well, and the writes of others go on then. That role may
     not have the grant yet, so A keeps the certificates and the trim's stop until the slot
     ends, and sends both again. *The price:* writes and barriers of others are refused also
     for a slot that ends in normal time, even while only its PUBLISHED is missing. A cannot
     tell that case from an order made again, where the slot never ends; the word has one bit.
   - *A first run with a decided COMMIT* is not taken back: it is the exception of item 3.
6. **Who answers a write that cannot be proved** (C1 of 4b): `checkHolder`, as part 5 says.
7. **The joining.** The Machine is the only giver of serials.
   - The view has one pending thing: an ordinary candidate or a reserved transaction, else `BUSY`. Both need the Machine's turn, so they never meet; the check stays as a second lock.
   - `Config.Order` and `Memory.Share` are mandatory; tests and the simulator have `Alone`.
   - A run that the order refuses is answered `UNAVAILABLE` and may come again. A recovered request or session
     stays, `INDETERMINATE`, and the resumption is not over. A missing affinity waits for this chain's first protected slot.
   - `NewWithRuns` returns the Machine only after the service submitted a successor's first run.
   - All calls of the engine, of both roles and of `Machine.Last` run under A's one stream lock.
   - `normalnode.RunGate` asks for the room at M, in the view, on A's disk and in the domains, and
     refuses, never waits; `KeepRun` holds A's journal. It refuses a run of another node, whose journal A cannot see. A cache
     domain is made clean by its own front end (stop, give up unwritten data, or unmount), never by a write through A.
8. **The parts.** Each is switched off and can be merged alone.
   - *4d-1, the smallest one:* in the library, no wire. The function of item 1 with the word as
     a value (authority, launch, `Order`, `Last`), which replaces the bare launch in
     `PartnerKnowsOrder`; the limits and answers of items 3 to 5 in the Machine; `Learn` of
     C5. What it cannot have itself, its caller hands in, and tests hand in doubles: the reader
     of A's streams, the trim's stop, and the clock. `Machine.AnswerOverdue` does what is due after 5 s.
   - *4d-2, the wire:* bit 3, kinds 47 and 48, the Authorizer, and items 2 and 5 over a
     connection (`orderwire`); the service answers `Stuck` with `INDETERMINATE`.
   - *4d-3, the joining:* item 7 but its last point, and crashes, restarts and failed syncs of A, B and O in a run over the real carrier.
   - *4d-4, the daemon's parts:* `Gate`, `KeepRun`, both roles on B, kept by authority hash (item 5); the
     reader of A's streams, the trim that stops (item 4); `checkHolder` calls `AnswerOverdue`; no reads in the
     exception until its run has ended, and the status. *4d-4b:* the daemon's roles build all this and the `End`, and call `Opened`,
     `CertificatesAhead` and `Recheck` (`RoleConfig.runs`, which only tests set). *4d-4c:* the service over the roles, for a chain without history: its log
     is A's journal, runs wait for every node's word on earlier data as writes do, and the cache domains bring word, barrier and proof.
     *4d-4d:* each install looks at the whole disk, and A and B begin from what `Recover` proves of the evidence that the caller hands in; all else stays refused. *4d-4e:* the cuts of transactions in `PublishedLog` ([part 7](07-one-order-visible-cuts.md)). *4d-4f:* the conditions of the reviews ([part 7](07-one-order-visible-cuts.md), items 8 to 10). *4d-4g:* B's ordinary role for A's own writes ([part 8](08-one-order-own-writes.md)). *Open:* who asks the service, and who hands in the evidence.
   - *4d-5, the choice of B:* the property of item 1 at each launch, the transition that reads
     it, the operator's command of item 3, and the refusal of a chain with phase slots by a node without the key. Needs 4d-4f.
     *First step, built, in the library:* the property is `Replication.BuildsOneOrder`, true exactly
     where the roles would build the order (`RoleConfig.runs`), so every launch of a daemon says no.
     The transition's choice of the pair (M1) reads it as `NodeStatus.OneOrder`, only with
     `MaterializeConfig.OneOrder`, which no daemon sets: B is then an eligible launch that has it. A
     pair of two that have it is taken first (C1 below); if only one has it, it is B, and A is the first
     of the others. Without the option the choice ends at the second eligible launch and asks no
     candidate behind it, as before (D2 of the review). If none has it, nobody is chosen (`order-partner-unavailable`), and a recorded pair
     is verified again against the launch that answers now. Default taken: only B needs the property,
     as item 1 says; A builds its own order as M in any case. Nothing carries the property from a
     launch to the transition yet: no daemon runs a transition.
     *Second step, built: the refusal.* The look for earlier data (`lookAtEarlierData`) names phase
     slots. Over another authority's chain it read the whole disk already; its refusal now adds
     `ErrPhaseSlots` with the first such file and slot, by default. Over the node's own chain the
     look ends at the first frame of that authority, so it sees no phase slot behind it; with
     `Node.phaseLook` it reads the whole disk and refuses the own chain too
     (`UNSUPPORTED(phase-slots)`, kept like every finding; nothing is installed, so nothing is
     written). Defaults taken: `phaseLook` is off, as it costs a read of every frame at each install
     and no daemon can write a phase slot today; the key (4d-6) must set it on every node without
     runs, which is one more of its conditions. A frame of the own chain that cannot be decoded is
     no phase slot to the look, as it is no refusal without it: a power cut leaves such a frame, and
     the journal's readers decide on it.
     *Third step, built: the operator's command,* `authority-replace --config FILE --authority SRC
     --cluster UUID --replaces HASH`, switched off (`authorityReplaceOn`, which only tests set; the
     key turns it on). It replaces the installed authority file by a successor that the operator
     hands in (`normalnode.ReplaceAuthorityFile`) and keeps the replaced one beside it. It changes
     that file and nothing else, offline: the node's next start installs the successor over the
     disks, or refuses. Defaults taken: the operator states the hash of the authority to replace,
     and another one in the file is refused; the successor has the same cluster, registry and
     closure, the next manifest version, no older registry revision, the same volumes each in a
     later epoch, every node of before, and a B that is another launch than the B of before
     (another launch of the same node counts: B is a launch) and not on A's node. A file cannot
     show that the old launches are fenced; that stays with the install's recovery. Why off: a
     daemon of today refuses every authority over another one's data, so a replaced file would
     only keep the node from starting. *Open:* nothing in a daemon builds the successor for the
     operator, and the status of item 3 (`WAITING(order-word)` with the operator's hint) is not
     at the admin socket.
   - *4d-6, the key:* off by default, built as [part 17](17-the-key.md) says; its item 6 lifts the condition of the resync below. It offers bits 2 and 3 and calls `allowRuns`. Not before
     slice 5 reads a mixed chain and a checkpoint carries phase slots, as part 5 demands. And not
     before the resync of a replica (Checkpoints E5) brings A's checkpoint to B's disk: without it
     nothing ends B's pin of its copy of A's stream but a takeover, and every B with runs reaches
     `PIN_FULL` (part 9, item 4, P4). Task 4m5 requires `RoleConfig.runs` and a matching capacity
     policy for the installed authority. No daemon supplies them. The connection needs no
     larger messages for it: a chunk travels in pieces, so the daemon's limits do
     (`TestReplicaCheckpointAcrossBulk`). A single phase
     frame fits too: the format allows 8 MiB, but with all that its producers can put in it has at
     most 334,722 bytes (`TestTheLargestPhaseFrameFitsTheDaemonsMessage`), and the certificates
     are cut below 1 MiB. The resync that an operator
     asks for (`all_origin_replica_resync`) does not meet this: it excludes runs, and A writes no
     checkpoint of a chain with phase slots yet (`errCutRuns`).
     Two more from the review of that pin, before the key:
     *N1, cured (4m5):* a launch of B's node that finds its copy of A's stream empty at its first
     look notes nothing of that empty copy. Once the copy has frames, it pins the whole copy, under
     the old authority and under the successor
     (`TestALaunchThatFoundAsStreamEmptyStillPinsWhatItCopiesLater`).
     *W1, cured:* the status is at the admin socket: `replication-lag` has `transactions` on a node
     with runs, with `partner_wait` (A's `PartnerWait`), `partner_pin` (B's pin, with `PIN_FULL`)
     and `restart` (`RestartWait`); without runs the reply is as before. `PartnerWait` had three
     faults: it was silent on an A without the client path (such a node now looks at the slot by
     the clock, for the status, `startOwnSlotWatch`, and sweeps an A whose right is gone; only tests have such an A with runs,
     as an install with runs needs the room of the client path); at a stopped A, or behind an origin
     gated for good, it still named B (now only `RestartWait` speaks there); and it compared with
     a constant (now with `ClientOptions.HolderWait`, where that is set). A cannot tell whether its wait ends by itself: not if B is another launch by
     now, nor if A's origin does not come back to it, and the text says so. Not there yet:
     `WAITING(order-word)` of item 3.
     From the review of 4d-5, before the key sets `MaterializeConfig.OneOrder`:
     *C1, cured (4d-6, first step):* if two eligible launches build the one order, they are the
     pair, the first of them A. If only one does, it is B and A is the first of the others; under
     such an A runs stay off, and over a chain with phase slots it must refuse that chain.
     *V1, cured (4d-6, first step):* with the option a recorded pair is read again whole: each of
     A and B must be the launch that answers now and still eligible, and B must build the one
     order.
     *D1:* by default a disk with phase slots is taken in silence whenever it holds a frame of the
     authority that is asked for: A's disk under the old authority and under the successor, and
     B's disk with a copy of A's journal under the old one. `phaseLook` cures that only in a build
     that has it and sets it. So the key needs `phaseLook` on in every build that can meet such a
     disk, and it needs something that a build before it already refuses, for an older build
     cannot have the look.
     *D1, cured:* a node whose journals may hold phase slots notes it in its `cluster.json`
     before the first install of its launch: version 2 with the fields of version 1
     (`cluster.Lifetime.MarkPhaseSlots`, `Node.markPhaseSlots`). Every build before it takes no
     version but 1, and its daemon ends its start there, whatever keys it has; `8203bd29f` and
     `7328e78dc` were tried. A build that knows the mark sets the whole look by it, with no key; a marked
     node with neither runs nor a look takes no authority. A node says the mark to A with its look
     (rule 4 beside its own in `EarlierDataChecked`), and an A with runs grants nothing, no
     ordinary write either, before every node that the authority names said it. Defaults taken: a
     node with runs marks itself, one without them in such a cluster needs an option of its own
     (`ReplicationConfig.phaseSlots`, which the key sets); the mark is written at the start
     and not at the first run; nothing takes it back. So the key goes on only when every node has
     a build that knows the mark, and from then on no node goes back to an older one.
     *What it does not cover:* a `cluster.json` that somebody puts back from an older copy has no
     mark. The offline commands of an older build (`journal-repair-tail`, `journal-witness`,
     `authority-replace`) do not read it. And an unmarked node that a later authority brings in,
     of an older build or of a new one without the key, gets copies of A's older frames
     before it said anything: A grants nothing while it is silent, but its own disk has no
     mark, so its next launch looks as before. So the key must be on at a node before an
     authority names it.
     *What one sees of a mistake:* an A of an older build cannot decode the word of a marked node,
     and their session ends each time after it was ready. A marked node without the key in an
     ordered or replica-only boot, which has no look, takes no authority and says so.
     From the review of 4d-6, with the whole look (`phaseLook`), which the key sets on every node
     without runs; the look was the default for one commit and went behind its switch again:
     *K1, cured (4d-6, second step):* a start read every frame of its journal root twice, and a node
     that something else held back read them all again at every try, each second. Now a whole look
     that passed holds for its authority until the next try to install (`wholePass`), and only until
     this process has installed its first authority, since what one started can write a last frame
     after it is gone; until then each further look is the short one of before, which still asks
     whose data the disk holds. One read of every frame per start stays, and one per try after an
     authority that is gone. *For whoever adds one:* a way that
     writes frames of a chain to this node's disk without an install must drop that pass.
     *S1, cured (4d-6, second step):* a stop ends the look. The daemon installs with
     `InstallAuthorityWithin(ctx)`, and the context goes on into the install's own look, up to its
     lock. A stop is no finding, no fault in the log, no reason that holds the node, and fails no start.
     *U1, cured (4d-6, second step):* a file that does not decode is no refusal, for a power cut
     leaves such a file on a healthy node; the look passes and says how many there are and names the
     first (`Node.LookGap`, in the daemon's log as `phase slots`). What the disk fails to read is
     refused beside the own chain too, and looked at again after a pause like every read error:
     default taken, since the next look can still show a phase slot. So with the whole look a bad
     sector in the journal root keeps a node from starting. A name that a trim took away under the
     look is neither; if that ended the listing of its directory, the directory is listed again.
     Before `authorityReplaceOn` is set outside tests:
     *R1, cured (4d-6, second step):* the file's rule took more than the same closure with another B.
     Now the successor also has the same recovery generation and admitted nodes, each volume with
     the same generation and replicas, every fence of before, and A on the same node, in any launch.
     A volume's configuration may be another: each reservation at the coordination service gives a
     new one. Default taken for the epoch: every volume in the one after the highest of the
     closure, which is what the first reservation gives. If that one went to an attempt that
     failed, the command refuses; whoever builds the successor for the operator decides that.
     *R2, cured (4d-6, second step):* a power cut between the two renames left the old file and the
     kept copy, and the same command then did nothing. It now takes a copy that holds the same and
     loads as an authority file does, and goes on; anything else under that name is refused, named
     and left there. The copy is durable before the file is replaced.
     *R3, cured (4d-6, second step):* the command holds the node's lifetime lock (`cluster.HoldNode`)
     from the look at the file to its end. It refuses beside a daemon of the node and beside another
     such command, and starts no launch.
9. **Not solved here:** the six points before a key offers bit 2 (who checks the asker of
   Cancel and Status first), and a closure of more than one volume in the daemon, without
   which no rename crosses volumes there.
