# Cross-volume transactions, part 12: a checkpoint while A runs (r15 slice 6)

> **What:** how a history with transactions gets a checkpoint, and later a trim, while its
> authority goes on; what the format of today cannot hold; the steps that are left.
> **When:** before changing `origintxn.RecoverPrefix`, a start inside an authority (version 3 of
> `record.MixedChain`), the history digest, the producer of a 3.5 checkpoint, or anything that
> trims a chain with phase slots.
> **Sections:** 1 why; 2 the prefix; 3 the history digest; 4 who proves; 5 what the format cannot
> hold; 6 the steps; 7 what was looked at and not taken; 8 the start inside an authority;
> 9 its images; 10 the next one in the same authority; 11 the evidence of each takeover;
> 12 the table of operations; 13 the store of proven starts; 14 how a node makes and proves one;
> 15 how the nodes agree on them; 16 the recovery that begins at one; 17 the trim below it.

Status: 2026-12-30. Items 2, 3 and 8 to 17 are built, off by default, in Go only. No daemon sets them.
The rest is a plan.

1. **Why.** [Part 11](11-start-at-a-checkpoint.md) lets a recovery begin behind an authority that
   ended, and [part 10](10-one-order-mixed-chain.md), item 7, 5f, proves a checkpoint inside an
   authority once its disks are sealed. Both need a dead A. An authority lives as long as nothing
   fails, so with these two alone a journal grows until the next takeover. A trim needs a
   checkpoint that is made and proven while A goes on.

2. **The prefix** (`origintxn.RecoverPrefix`). It reads the history up to one slot K of the
   authority that runs, from the evidence that this authority began from and from the frames of
   its own streams up to a source cut each. It asks for no seal and waits for no node.
   - *Why that is safe.* A seal answers one question: can there be something that nobody showed
     us? Up to K there cannot. The slots have no gap, and each has its grant, the choice of its
     origin, A's certificate of that choice and a result that names that certificate, all
     durable at whoever reads, and each grant names the certificate before it. What is unseen is
     of a later slot, and the prefix says nothing about those. So it is no evidence for a takeover,
     and it starts no successor. The authorities before are another matter: item 4.
   - *What it refuses:* an admitted node of which no journal is handed in, if only an empty one; a
     stream that is left out, or that has a hole up to its cut; a cut that takes in a grant,
     choice, fragment, certificate or result of a slot behind K (as 5f does); a slot of which one
     of the frames above is missing or does not fit the others; a place between the halves of the
     closure's affinity; and a transaction that is open at K. A may be inside its run, and a
     start could not carry it (part 11, item 5). While A waits for B's word with a transaction
     open there is therefore no checkpoint. That is the price of part 10, item 5, once more.
   - *What it gives:* the history of a recovery behind an A that died at K: the facts of a
     checkpoint and the effects, with which `fsservice` can make the images. Checked by
     `TestThePrefixOfARunningAuthorityIsTheHistoryThere`: each history runs twice, once with A
     dead at K and once going on. It may begin at a start itself, and then it gives the history
     and the effects but no `CheckpointFacts`: those are version 0, which no capture takes.
   - *The start that it gives* (`StartFacts`) is one inside the authority, item 8, and never one
     of version 2: that would skip the whole authority, and the slots behind K would be lost. A
     prefix also does not know every node that was alive under the authority (`Alive`): one that
     wrote nothing but holds copies has left a trace on its own disk alone. So the start says "at
     least these", and the seal adds the rest.

3. **The history digest is a chain.** The digest that a successor's grants name (`Baseline`) and
   that a checkpoint carries (`History`) was one hash over all slots of an authority. It has now
   one link for each slot: the digest before it, its serial, its grant and its outcome. So
   the `History` of a checkpoint at K is all that a recovery needs to go on behind K inside the
   same authority. The value differs from that of a build before 2026-12-30. That breaks nothing:
   it is read only with `runs`, which no daemon sets.

4. **Who proves** (default taken; built, items 14 and 15). Each node that may lead a recovery proves for
   itself: it reads the prefix from its own disk, its own journal and its copies of the others',
   from the last start that it proved. It makes the checkpoint from that, and writes the digest
   down durably. A does the same and takes nothing from its running state. Two things must be
   handed to every such node first, durably. Item 11 has the record and the store; nothing carries
   it to a third node yet:
   - *What lies before the running authority.* Its history needs the sealed disks of all admitted
     nodes, or a start behind that authority. A start that was proven inside it does not help once it
     has ended, since what came behind that place needs the seals again. Only the node that led
     the takeover has them. So the evidence of each takeover, or the start that comes of it,
     goes to every such node.
   - *One agreed set of it.* A grant that nobody chose changes no history, but it is in the
     highest serials and in `Alive`. Two nodes of which one saw it have one history digest and
     two checkpoints.

   And all of them must begin at the same start. The digests of the images take in the receipts,
   and those of operations below a start keep their epoch (item 9). So two nodes that begin at
   different starts find the same files and two checkpoints
   (`TestReview6bImagesOfStartsOfEveryKindInARow`), and that would stop the trim for good.
   Default: the checkpoint names the start by its digest, as its predecessor (item 10), and a node that missed a checkpoint
   proves the missed ones first, in their order. It still can: nothing is trimmed below a
   checkpoint before every such node has it, so each has what lies behind its own last start.

   With that
   - no node trusts a digest that another one made. A compares the digests before it trims, and
     two that differ stop the trim, by name;
   - the producer of a 3.5 checkpoint needs no second bookkeeping of sessions, answers and floors
     beside the engine's, which could drift from it;
   - the cost is one replay of the slots since the last start, on each such node.

5. **What the format of today cannot hold.** Each is refused by name, so nothing is lost, but a
   volume in use passes the first three soon:
   - *4096 identities* over the whole history, one for each write and transaction ever made, also
     after retirement (part 10, item 7, 5c). For a start this is solved, item 12. A checkpoint of
     version 1, which a handoff carries, still has the list in its frame. It is no start, needs
     every journal from the first baseline, and meets the next limit long before.
   - *About 512 slots* in one checkpoint. The capture verifies the graph of all frames that it
     reads, and that holds 4096 frames; a slot has 8 in the simulated closure
     (`TestReview6aHowManySlotsACaptureHolds`). The list of slots itself holds 4096. So a
     producer has to make the next one before that. Behind a start inside the same authority it
     has only the slots and the frames after that start (item 10), and the count begins again.
   - *4096 floors* of one session. Each floor ever made is carried, also behind a start, and a
     successor issues each again. A client that keeps its session needs a rule by which old
     floors become one.
   - *A return that A sealed* ([Takeover part 20](../Takeover/20-return-above-a-floor.md)). From then on no mixed checkpoint can
     be made in that authority, from the baseline or behind a start: the capture gives the graph
     rules no installed authorities, and they refuse every seal without them. If the node that
     returned had staged a write that A then declined, the prefix and a recovery refuse as well
     (`a fragment encloses another origin's grant`). Both fail closed. No daemon can get there: a
     return with data needs the client's `Sync`, and a node refuses that beside `runs`. Whoever
     lifts that refusal has to solve this first.
   - *4096 sessions,* closed ones too, and *4096 answers* that no floor has retired. The second is
     the client's to bound. The first needs a rule for when a tombstone may go; until then it is
     refused as today.

6. **The steps,** each off by default and with its review:
   - *6a:* the prefix and the digest as a chain. Built.
   - *6b, a start inside an authority.* Built, item 8, with its images, item 9, and with
     the next one behind it in the same authority, item 10.
   - *6b2, handing on what lies before* (item 4), before any producer. The record, its store and
     A's part are built, item 11. The way to a third node belongs to whoever runs a recovery in a
     daemon.
   - *6c, the identities outside the frame.* Built for a start, item 12.
   - *6d, the producer:* A chooses K, each such node proves (item 4), and each keeps the digest,
     the checkpoint, the table and the images. This replaces the older plan of facts from a
     running A. Built: a node makes or proves a start from its own frames (item 14) and keeps it
     (item 13), and the catch-up joins the nodes (item 15). None of the starts is installed where B's
     pin (part 9, item 4) reads what a checkpoint covers: that would release frames before 6e.
   - *6e, the trim below a start:* only once every such node has all of 6d durably, with a power
     cut test between each two steps (part 11, item 6). A keeps its start before anybody compares, so its
     last one can be one on which the nodes differ. So a trim and a recovery rest on the last
     *agreed* one (item 15). A recovery has to take the highest agreed one of all the disks that it
     reads, since one node learns of it later than another. For the same reason no agreed start goes
     before every node has noted a later one. It must not trust the fields that no
     recovery proves (part 10, item 7, 5f). In each journal the frame at the cut stays, own
     journal or copy (item 8). A node that trims its copies of an authority keeps durably that it
     had some: the seal of its disk is all that says that it was alive.

   Who runs a recovery in a daemon is not here: `9d5` and `ad5`.

7. **Looked at and not taken.**
   - *A new authority for each trim:* a planned handoff ends the old one, and parts 10 and 11 do
     the rest. But each handoff stops all writing for a recovery, and item 5 would ask for one
     every few hundred slots.
   - *Facts from A's running engine,* which B fetches: B could compare them with nothing.

8. **The start inside an authority** (6b). `MixedChain` version 3 is version 2 with `Inside`. A
   recovery that begins there passes over the authorities before, as part 11 has it, and reads of
   the authority P that the start is inside of only what lies behind the source cuts. The frames
   of P below the cuts may be gone or there still. One that is there is held
   against the place and then left out.
   - *What the checkpoint adds.* `Inside.Baseline`: the history that P itself began from, which
     each grant of P names, also behind K. `Inside.Opened`: the frame of each session that P
     opened, since a later floor names the session by it. All else is in the checkpoint already:
     the place, the source cuts with the frame at each, the history digest at K, the highest
     serial and the nodes alive under P, at least those that the prefix shows.
   - *What the recovery does with it.* The slots go on at K+1, and the digest goes on from the
     one at K. The slot K+1 must rest on K as the start names it. The source cuts count as
     read, so a choice that depends on something below them is whole. What a disk says of a frame
     below a cut is taken for "up to there" alone, since the frame may be gone.
   - *The frame at each cut must stay.* The sealed disk of each node must show its own journals up
     to the cuts. One that ends before is in an older state than the start, and one of which the
     trim took everything looks the same: the disk reader says "ends at zero" of both. The
     recovery waits then, and for good if the end does not come back. For another node than A it
     goes on if A sealed a copy for that node. A's certificates alone do not stand for such a
     journal, though a full replay may take them (part 10, item 2): they count only next to a disk
     that says how far A's stream went, and this one is known to be old. If A's disk is old too,
     answered writes would be lost without a word. For A's own disk nothing stands, since no copy
     has its grants.
   - *What it refuses behind a cut:* a grant, fragment, choice, certificate or result of a slot at
     or below K, since each is a second one and nothing here writes a second one; another frame at
     the cut than the start names; a grant in the ledger that is on the other side of the cut than
     its slot. A full replay takes a certificate that is there twice with the same words. An
     acceptance of such a slot is not refused and not counted: A may have written it behind the
     cut.
   - *What it refuses below a cut:* a fragment, choice or result of a slot behind K. The start's
     sources have none there, so that journal lost its end and was written on.
   - *What vouches for it.* `Start.Digest` alone, as in part 11, item 1, but no recovery proves
     this one later. `Recovered.StartInside` gives the start, and it holds the checkpoint against
     the caller's own prefix (item 4): the place, every source cut and every fact. A capture that
     read further than the prefix is refused there; the capture also refuses facts of another
     slot, and the recovery a manifest with a slot behind its place. The other fields of the
     manifest are not proven, `Slots`, `Graph` and `Results` among them, and a recovery that
     begins there reads none of them. P's grants behind K name P's own baseline and not the
     history at K, so a wrong history at K would be found only by a later authority that granted
     something.
   - *Kept evidence.* A copy for P is handed on byte for byte as without the start, with all that
     there still is of it below the cuts: a start releases nothing.
   - *Refused by name:* a checkpoint of P or before it to prove, and a version 3 as
     `RecoverInput.Checkpoint`.

   Checked by `TestAStartInsideAnAuthorityReadsTheHistoryOfTheFullReplay`: at every slot of random
   histories that a prefix takes, a recovery from there with nothing left below, with all left
   below, and with the authority dead right there gives what the full replay gives, the next
   start to the byte. By `TestReview6bRandomEvidence` over disks, copies and ends that are lost,
   and by `TestReview6bAChainOfStarts`. Refusals: `TestRefusedStartsInsideAnAuthority`,
   `TestStartInsideHoldsTheCheckpointAgainstThePrefix`.

9. **The images of a start inside** (6b). `fsservice.RecoverTransactionPrefix` replays the effects
   of the prefix over the images that its evidence begins at, as a successor does.
   - *At which epoch.* That of P, the authority that runs, for the image and for the receipt of
     each operation above the base. A start behind an ended authority is different: its images are
     the successor's, and their receipts are in the successor's epoch. The recovery that begins
     inside P then moves the images to its own epoch.
   - *Not the view that A shows.* That one has the same files, but it binds the operations as A
     published them, and its receipts of older operations are in another epoch. So a producer must
     not take its running view for them. It replays, and so does each node that proves (item 4):
     the same prefix from the same start gives the same bytes. From another start the receipts of
     the operations below it keep their epoch, as in part 11. In a daemon there are none
     ([part 15](15-memory-below-a-start.md), item 8).
   - *What holds the pair together.* `StartFacts` puts the digests of the images into the
     checkpoint. `TransactionPrefix.StartInside` gives a start only for a checkpoint that names
     these images and stands every check of item 8. A recovery refuses other images than the start
     names. No later recovery proves them, so a producer must have the images, the checkpoint and
     the start's digest durable before it trims anything.
   - *Not every prefix makes a start.* The capture refuses a place where a
     volume has no finished slot yet. A producer has to choose another K then (item 14).
   - *What a prefix does not do.* It proves no other images and keeps no evidence for a later
     recovery, so it refuses `Offered`, `Captured`, `Retain` and `Accept`.

   Checked by `TestServiceStartsInsideAnAuthority`: at every slot that gives a start, in a first
   authority and in one behind a takeover, the recovery from there with nothing left below has the
   files of the full replay, and the service that goes on from it answers an old request as
   before. By `TestReview6bImages…` over random histories of two volumes and of real nodes, with
   wrong images of every kind refused. Over the disks of real nodes, with writes of C and of A's own on both sides of the place:
   `TestARecoveryStartsInsideAnAuthorityOfRealNodes`.

10. **The next one in the same authority** (6b). `RecoverPrefix` may begin at a start that is
    inside the very authority P that runs. It then reads P behind that start alone, up to a later
    slot K, and nothing of the authorities before.
    - *What it reads.* Each stream from the frame at the start's cut on: `SourceCut.Anchor` is that
      frame, and 1 for a stream that the start does not have. The frame must be there, since no
      trim takes it (item 8), and must be the one that the start names. A stream of the start may
      not be left out. Between the start and K the rules of item 2 stand as they are, and the
      first slot rests on the start's.
    - *What it gives.* The facts that the prefix from the baseline gives, to the byte. The images
      are the same bytes too, since both have the epoch of P.
    - *Its manifest* has the slots after the start and no others. `Predecessor` is the digest of the
      start, facts and images included, so it says from where it was proven. An ordinary manifest
      names the digest of the manifest before it. `StartInside` refuses one that names another
      start than its own prefix began at, or none. A start inside an earlier authority, or at the
      end of one, may be named and need not be; a producer names it always (item 4).
    - *It may have only ordinary slots.* So may the first start inside an authority, before any session.
      Only a mixed checkpoint that is no start (version 1), or one behind a whole authority, needs a
      phase slot, or it could be an ordinary one.
    - *The typed graph* (`record.VerifyJournalTxnGraphBehind`) has the frames behind the start.
      What they name below it is held against what the start says: the session of a claim, a floor
      or a close, the results that a floor lists (each answer that it retires, and no other), the
      affinity of a bind, and the start's slot. No grant may have the operation of a transaction
      from below, or of a write that took effect there. A start does not name declined writes: a
      client may ask for one again under a successor (part 9, slice 3b). An acceptance that a
      memory holder wrote later for a slot of the
      start is left out.
    - *What is checked less than from the baseline.* The start does not say it, so a fault of A in
      one of these passes: which frame a floor or a close names as the one before (its number is
      checked, by the prefix); which copy of the affinity a bind names; any other dependency on a
      frame below; and a session, a floor, the request number of an ordinary write or the operation
      of a declined one that was used below already. No recovery reads the first three,
      and A's own tables refuse the last. The list is held by `TestReview6bNextAnotherValueInAFrame`.
    - *Each link trusts the one before.* Without a start each checkpoint in P is derived anew from
      P's first frame. With one, an error in its facts goes on through every later link, and most
      such errors nothing notices (`TestReview6bNextAMistakeInAStart`). Only item 4 stands against
      it: each node proves for itself, and A compares the digests. An error that all nodes make
      alike is not found.

    Checked by `TestTheNextStartInsideTheSameAuthority`: over random histories, from earlier starts
    and in chains of up to 21, the same facts as from the baseline, and a recovery from the last of
    the chain has the history of the full replay. The images by `TestServiceStartsInsideAnAuthority`.
    Three in a row over the disks of real nodes by `TestARecoveryStartsInsideAnAuthorityOfRealNodes`.
    Refusals: `TestRefusedNextStartsInsideTheSameAuthority`. Attacks: `TestReview6bNext…`.

11. **The evidence of each takeover** (6b2). `origintxn.Takeover` is all that one recovery began
    from: the successor, the authorities before it, the first baseline or the digest of its
    start, each node's journals, the copies, the launches that ended, and what each sealed disk
    says. It has one encoding, and the hash of that is its name on every node
    (`keepstore.Takeovers`, a directory of its own).
    - *Who keeps it, and when.* The A that led the takeover, once its recovery was right and before
      it serves: first on B's disk, then on its own (`runEvidence.Takeovers`). Any other node that is
      to prove takes the same record over from either, any time before its first proof. That it has it is a
      condition for every checkpoint of that authority (6d) and for the trim (6e).
    - *One set for each authority.* A second try of the same A, and B, begin from the record that
      is there and not from what they read now: the first try has kept copies since, so it would be another set.
      A store refuses another record for a successor that it knows (`ErrDiffer`). Before the first
      write A asks that no authority before can be installed on its node any more, as before it
      keeps a copy (part 10, W1).
    - *What it gives.* `Takeover.Evidence` is the input of the same recovery. `OwnWrites` and
      `OthersWrites` are not in it: they are the reader's own, and one that lacks them refuses, or finds the
      same history if there is no such write.
      `Takeover.Running` is that of a prefix of the successor: a node adds the successor's own
      frames from its own disk and nothing else. A frame of an earlier authority from its disk is
      refused, since the set is one for all.
    - *A list that lacks an authority.* The journals show it only once a later authority has a
      chosen grant, which names the history that it began from. The records show it once one of them has
      the authority, and the first short list is kept unnoticed: of two takeovers of one closure the later one has the earlier successor in its list, behind exactly that one's
      own list. A store refuses a record that does not fit all it has. So the list must have every
      authority that the control root ever decided, also one that no node ever installed. **A
      list that lacked one and is in a record refuses the right list too, for good,** also for
      every later authority (`TestReview6b2AShortListIsKeptForGood`). No way out of that is built;
      whoever reads the root for a daemon must not make that mistake, and a way out is to be
      decided there.
    - *One store for each closure.* A takeover of another closure in the same directory is refused
      as one that does not fit.
    - *What it is not.* No proof: whoever takes it over trusts the leading A for having read the
      disks as they were, and for nothing else. An error in the reading is the same on all nodes, and
      the comparison of the digests of item 4 does not find it.
    - *Its size.* Without a start each record has the whole history again. The store takes 1 GiB by default and then refuses, and with it the takeover, by name.
      A record was 2.2 times as large as the journals in it on a small history of real nodes, since it
      has the grants of A twice and a reference for each frame. So a history of 50 MB fills the
      store after about 9 takeovers without a start, and one takeover over 480 MB of journals does
      not fit at all, though the recovery reads up to 256 MiB from each disk. `Keep` and `Load`
      also hold the bytes in RAM beside the evidence. That is to be settled before a daemon sets it.
      Once a producer makes starts, a takeover begins at the last one and is short. Old records
      go once the nodes agree on a start of a later authority ([part 13](13-what-goes-behind-a-start.md)).

    Checked by `TestTheEvidenceOfATakeoverIsHandedOn` and `TestAPrefixFromHandedOnEvidence` over
    simulated histories, from the first baseline, from starts, and with a copy in place of a disk;
    by `TestLivesThatHandOnTheirTakeovers` over the disks of real nodes with a power cut at each
    sync of A's store, and `TestASecondTryBeginsFromWhatTheFirstOneKept`; and by the tests of
    `keepstore`: power cuts, damaged files, lists that do not fit.

12. **The table of operations** (6c). A start names every write and transaction that ever took
    effect, retired or not, since nobody may use one of those operations again. The list is not in its
    frame. `MixedStart.Operations` has the number of them and the SHA-256 of the table.
    - *The table* (`record.EncodeMixedOperations`): the magic `HFSOPER` and a byte 1, the number in eight bytes,
      and 48 bytes for each: the operation, and the node and incarnation of its origin, in
      ascending order and none twice. It holds up to 2^20, as a view's ledger does, so at most
      about 50 MB. One more is refused by name.
    - *In memory* a start has the list where it was, in `MixedChain.Identities`. The encoding leaves it out and
      the digest is the same with and without it, so the proof of a start needs no table.
      Decoding gives a start without it, and `record.WithMixedOperations` puts it back, only
      from the very bytes that the start names.
    - *Who needs it.* A recovery that begins there, which hands the list on into the next start,
      and the capture of the next checkpoint in the same authority, which refuses a grant with one
      of those operations. Both refuse a start without its table; the recovery waits.
      A handoff keeps only the frame of its checkpoint, so it refuses a start as `UNSUPPORTED`.
      Behind a start there is no other checkpoint either (version 1 is refused there), so an authority
      whose history begins at a start cannot be handed off, only taken over. That stays so
      ([part 14](14-a-start-for-another-node.md), item 6).
    - *What a producer has to keep* (6d): the frame, this table and the images, all three durable
      before the digest is. Each new start writes the whole table again. Once the journals are
      trimmed nothing can make a lost table again, and a recovery waits for good.
    - *At its limit* all steps grow with the number of operations and none with its square. With
      2^20 of them and a short history one checkpoint took about 1 s and 270 MB of RAM more than
      the start, and a recovery 0.1 s and 50 MB. Each start in RAM has about 48 MB for the list.
    - *The format changed in place.* Versions 2 and 3 of `MixedChain` have the field since
      2026-12-30, and a frame of either from an earlier build is refused. No daemon ever wrote
      one. Version 1 is as it was.

    Checked by `TestTheOperationsOfAStartAreOutsideItsFrame` (up to 100,000),
    `TestAnotherTableOfOperationsIsRefused` and, over a simulated history that goes on behind 5,000
    older operations, `TestAStartBehindMoreThan4096Operations`.

13. **The store of proven starts** (6d). `keepstore.Starts` keeps each start inside an authority that
    this node proved, in a directory of its own. No daemon opens it.
    - *The agreed ones.* In `agreed` is a numbered file for each start of which this node knows that every
      node keeps it (`Agree`, item 15). Only a kept start can be noted, and an older one than the
      last changes nothing. `Agreed` is the last of them and `Last` the last kept one.
    - *What it has.* In `parts` a file for the frame, for the table of operations (item 12), for each
      image and for each payload of an image, each named by its own hash. An image has only the hashes
      of the files' bytes, so without the payloads no recovery could begin there. In `digests` a
      numbered file for each start, with the start's digest and the hash of its frame.
    - *The order.* All parts are durable before the digest is written, and the digest is the commit. A
      power cut leaves the starts of before, or the new one as well and whole. Parts that no digest
      names are left from a `Keep` that was cut, and the next one removes them. Old starts go
      by [part 13](13-what-goes-behind-a-start.md).
    - *Each start goes on from the last one* of its authority: it names that one as its `Predecessor`
      and lies behind it, else `ErrNotNext`. The first start of an authority names any kept one of the
      authorities before, or none. The A of the new authority may have had one less than this node, and
      then the chain goes on without that one. Nothing was trimmed for it, since not all had it. It
      stays in the store. If the new start knows less of an authority than a kept one has, slots
      are lost, and it is refused (`ErrDiffer`).
      Another start at a slot that has one, another closure and another line of authorities are
      refused as `ErrDiffer`. A start behind a whole authority (version 2) is refused.
    - *What vouches for it.* It is the node's own note of what its own prefix proved. `Keep` must get
      only what `StartInside` gave, and no node may take the directory of another one for its own: the
      code cannot see either. On the way back the digest finds damage, no more. Whether the proof was
      right is for the comparison of item 4, for which `Digest` gives the digest of a slot.
    - *Reading.* `Load` gives the last start with its table and images, and `LoadDigest` the one with
      that digest, each hash checked. Damage is an error, by name, and never gives another start.
      Opening reads the digests, frames and images, and looks whether each other part is there. A
      payload that a new start shares with an earlier one is read again before the new start rests on it.
    - *What it cannot see.* The loss of the last digest file looks like a `Keep` that was cut: then
      the start before it is the last one, and the next `Keep` removes the parts of the lost one. If the
      start was agreed, its note is still there and the store is refused (`ErrCorrupt`). So a
      trim that rests on agreed starts alone loses nothing by it.
    - *Its size.* 1 GiB by default over all files, and 4096 starts; more is refused as `ErrFull`, with
      nothing written. A payload or image that did not change is there once. Frame and table are
      written anew each time, so 20 starts with a full table (item 12) fill it. The images and
      payloads of a start are in RAM as a whole, as everywhere in a recovery.

    Checked by the tests of `keepstore` (power cuts at each step, damaged and missing parts, starts
    that do not follow, limits), and by `TestStartsOfAServiceAreKept`: over two authorities each start
    is made from the one that came back from the disk, and a recovery from there with nothing left
    below has the files of the full replay.

14. **How a node makes and proves a start** (6d). `startproof.Make` gives the start at a slot K from the
    node's own frames and from what they are read behind: the first baseline, the evidence of the
    takeover (item 11), or a start with its images. `normalnode.startProver` puts it together with the
    stores. No daemon makes one.
    - *The same on each node.* `origintxn.PrefixAt` ends each stream at its last frame of a slot up to
      K and leaves out a stream that has none. An acceptance does not count, since it can come later.
      So the place does not depend on what else a node has by then, or on what it lost below its start.
      Between those frames lie the checkpoints that a node writes of its copies (`NormalFrontier`), and
      they name frames of other streams. Each stream goes up to those too. They are of no later slot,
      since A grants one only when the result of the slot before is protected. Without that a node
      whose journal has such a checkpoint and nothing else stopped every later start.
      The fields of the manifest that nobody reads of a start (`Checkpoint`, `Baseline`, `Catalog`,
      `Payload`, `Ledgers`) are made of the authority, K, the images and the table. No artifact with
      the name in `Baseline` exists.
    - *A's part* (`make`). It takes the newest slot that gives a start, at most 400 slots and about
      3,000 frames behind the last one (item 5), and keeps the start. Where a transaction is open,
      between the halves of the affinity, and before each volume has a slot there is none
      (`ErrNoPlace`), nor where a frame is not there; it goes back slot by slot then. An A that is
      further behind makes several in a row. If one of several volumes has no slot among the first 400
      of an authority, that authority never gets a start.
    - *A frame that is missing* at A. `make` names the lowest slot that is short of one, beside the start or
      beside `ErrNoPlace`. For the slot that A is in that is as it should be. A frame that is gone for
      good stops every start behind it, and whoever calls `make` has to see that the same slot is
      named again and again. Each such call reads all slots down to it again.
    - *What A has to say* is the authority, K, the start that it began from, and its digest
      (`madeStart`), item 15.
    - *The others' part* (`prove`). A node makes the start at K from its own evidence. If it finds the
      same digest it keeps the start. If not, it keeps nothing and says so by name, with its own
      digest: that is what stops a trim. A node that missed a start waits by name
      (`WAITING(start)`) and proves the missed ones first, in their order. Of an authority that ended
      since it can do so only if it has that one's frames up to there. If it has not, it stays behind for
      as long as the chain goes on from that start. So A goes on from an agreed one alone (item 15).
      A node reads its kept start whole before it gives the digest again.
    - *Behind a takeover* the new A goes on from the last agreed start that it has. A node that has a
      later one of the authority before proves from the one that A names. `WAITING(takeover)`: the evidence
      of the takeover is not on this node.
    - *What the caller has to see to.* The frames that it hands in are durable on this node. One that
      a power cut takes would be missing at the cut of a kept start, and a recovery from there waits.
      And every node reads the same first baseline.

    Checked by `TestEachNodeProvesTheSameStart`: over two authorities and two volumes, at each slot, a
    node that has everything and one that has nothing below its last start and nothing behind K make
    the same bytes, and a recovery from there has the history of the full replay. By
    `TestProveStartWaitsForAWholeSlot`, each frame missing once. Over the frames of real nodes, with a
    takeover, a node that lags and one that is ahead: `TestNodesProveTheStartsOfARunningAuthority`,
    `TestAMakesSeveralStartsWhenItIsBehind`; before any session: `TestStartsBeforeTheFirstSession`.

15. **How the nodes agree on the starts** (6d). `normalnode/run_starts.go`, a part of the catch-up, whose
    copies it reads. Only `runsConfig.starts` turns it on, and no daemon sets that.
    - *Who proves.* Every admitted node. In a takeover both survivors recover, each from its own disk,
      and compare (`ad5`), so each may lead one. *Since 2026-12-31* A and B go on while another node is away, and that one proves later
      what it missed ([part 18](18-one-node-away.md)); what follows here is as it stands since.
    - *One at a time.* A makes a start, keeps it, and asks every other node for it: `OrderStart`, control
      kind 58, with the slot, the digest, and the start that it was made from. The node proves it from
      its own disk and answers with its own digest: `OrderStartProven`, kind 59. If the digests
      are the same, that also says that the start is durable there. No answer comes if the node could not keep it.
      A asks again at each step until all have answered, so a lost message costs nothing.
    - *Agreed* is a start of which every node of this authority said A's digest, once each also said that it noted the agreed one of before. A notes
      that durably. The next question names it, and so the others learn that all keep it, and note it too. So a node may lag A by one agreed start.
      A makes the next start as soon as B keeps the last one.
    - *Another digest* ends the starts of this authority. A reports it at each step, by the node's name.
      It takes no second word of that node for the start. A new round of the catch-up asks anew, with the
      same frames, so with the same answer.
    - *A node that comes later* with a new store of starts, or that lost its own, lacks the agreed start.
      Then no start of the authority is agreed, and both sides say `WAITING(start)`. [Part 14](14-a-start-for-another-node.md)
      brings it one.
    - *The next authority* goes on from the last agreed start and not from the last one of its A. So no
      node stays behind for good because A had made one more. The start that its takeover began at (item 11) counts as
      agreed for every node that has that record: the new A may not have heard of it, and what lies before it may be
      trimmed everywhere.
    - *Which frames.* The node's own journal and its copies, as the sources hand them out: all of that is
      durable. Each stream is read from the frame at the cut of the start on, and up to 32 MiB of it is
      kept. The streams are the same on each node, so that bound falls at the same frame. A takes no slot
      whose frames, or what the checkpoints among them name, lie behind it. A node that writes nothing itself
      has only checkpoints of its copies in its stream, which name no slot. Then it is read on, without
      keeping it, up to the next slot.
      A node that proves a start of A also stops at the first frame of a later slot (since 2027-01-01): a node
      that was away would else read all that came since for each start on its way back.
    - *When.* A makes the next one once its own stream has grown by 512 frames. After a try that gave none it
      waits a minute, after one that gave a start it does not, or an A that is behind would stay so.
      It reports if two tries in a row name the same slot as short of a frame, or if none of the slots that are
      read at once gives a start; and a node without an answer after a minute (`WAITING(start)`), until it has
      answered. A node that could not make A's start tries again after a second, and then after twice the time
      each, up to a minute. All this work, the sending too, runs beside the steps of the catch-up and ends
      with its round. A hanging connection to one node holds the questions to the others until its send
      times out. *Since part 18* A asks B apart from the others.
    - *What it does not do.* No recovery begins at one in a daemon. The evidence of a takeover (item 11) has no way to a third node yet: that
      node waits by name (`WAITING(takeover)`), and so does A. A takeover in a daemon refuses a node with
      `runs` altogether, so whoever builds that has to hand the evidence on.

    Checked over three nodes with a catch-up each: `TestTheNodesOfARunningAuthorityAgreeOnStarts` (a power
    cut, the next authority, and a recovery from the last start),
    `TestANodeThatDoesNotAnswer…`, `TestAnotherDigestEndsTheStartsOfAnAuthority`,
    `TestStartsOverABoundedPartOfTheStreams`. The notes by `TestAPowerCutLeavesTheNoteOfBeforeOrTheNewOne`
    and `TestADamagedNoteOrALostAgreedStartIsRefused`. Attacks: `TestReview6d2…`.

16. **The recovery that begins at an agreed start** (6e1, `run_begin_start.go`). It comes before the trim:
    once a journal is trimmed, no other recovery can read it. `runEvidence.Starts` are the stores of the starts of all
    nodes whose disks are handed in. Without one the recovery begins at the first baseline, as before.
    - *Which start.* The last agreed one over all stores: by the order of the authorities, then by slot.
      Each node trims only below the agreed start that it knows, and that is never a later one, so no
      journal is trimmed above the chosen one. A start that is kept and not agreed is passed over. Two agreed
      starts at one slot, or one of an authority that the control root does not name, refuse the recovery (`STALE`).
    - *From whom.* From any node that has it whole. Its digest vouches for it and for its images.
    - *What may be missing.* Everything below the frame at the cut in the journals of the start's
      authority; all journals of the authorities before that one. A journal that begins above the cut, or
      that is trimmed without a start, refuses the recovery with `WAITING(start)`, and the refusal asks for the stores.
      It is no sign of a loss, and is not reported as one. A disk that ends below the cut makes it wait, as in item 8.
    - *Copies.* In a copy the frames below a release anchor are left out: a power cut within the trim leaves some
      of them, in no order. That is so without a start too: a copy only adds to what the own journals say. An anchor
      of a resync is not one of these, so a copy with older frames below it has a gap, and the recovery waits. A
      damaged frame in a copy blocks it too. Of the authorities before the start's nothing is read ([part 13](13-what-goes-behind-a-start.md), item 5).
    - *The cut end of a copy* (`run_recovery_cut_copy.go`). A power cut can leave the last frame of a copy half written.
      The receiver sets that aside when it opens the copy, but nobody opens the copies of an authority that is over.
      So the recovery leaves it out itself, by the same rules (`segment.FindOwnCutEnd`), if no receiver checkpoint in
      the node's own journal confirms it and the start does not have it. Else it is damage, and the recovery waits.
      Such an end, also one that the receiver set aside, still says that its origin had the frame. So the origin's own journal has
      to have a frame there that begins so (zeros in the end are parts that were not written back), unless the copy has it by now or the start covers it. If not, that disk is in
      an older state or was not handed in: `WAITING(disk)`.
      It waits too where zeros stand in place of the end of the frame, as the opening of a copy does.
      A seal at the end of a copy says the same, whole or cut or set aside: the receiver seals only with the next frame in its hand. A copy of
      which nobody can tell how it ends puts its disk in doubt.
    - *Serials.* The successor counts on from the highest serial of each authority. What the journals do not say
      any more, the start does (`Highest`).
    - *A second try* takes the start that the kept takeover names (item 11), though the nodes agreed on a later one since.
    - *For the trim (6e2):* a recovery hands on, for the memory holders, what a journal has below the cut too. Two tries
      with a trim in between would hand on other bytes: the store of takeovers refuses those, and `keepstore.Store`
      keeps them as a second record. So a node trims nothing between its seal and the end of the takeover. A
      start that a kept takeover names has to stay as long as that takeover can be tried again.

    Checked over real nodes by `TestARecoveryBeginsAtTheAgreedStart` (two takeovers in a row, each trimmed, also with the
    power cut within the trim, against the full replay), `TestATakeoverGoesOnFromTheStartItBeganAt` and
    `TestTheLastAgreedStartOfAllNodes`. No daemon hands in a store of starts.

17. **The trim below an agreed start** (6e2, `retention_start.go`). It is the trim of every journal and copy
    ([W3](../Checkpoints-W3-daemon-retention.md)) with other evidence: a `startLeaser` in place of the published checkpoint
    and its archive. All else that keeps a frame stays: what the other nodes confirmed, this node's own evidence,
    the delivery lag, the certificates, B's pin, and the pins of the caller's survey.
    - *What lets a frame go.* The last start of which this node noted that all nodes keep it, and only one of the installed
      authority. Each node takes its own store's word, so nobody asks A for a lease. A node that is behind trims
      less. A recovery takes the last agreed start of all stores, so it never begins below.
    - *How far.* To the frame before the one at the start's cut. That one stays: the proof of the next start and the
      recovery read on from it, and a node that has a copy keeps one frame of it, so that it can say that it had one.
      A stream that the start does not list loses nothing. Only the cuts of a start are used, since no recovery
      proves the rest of its manifest.
    - *In place of the archive.* Before a frame goes, this node reads the whole start with its images from its store.
      If it cannot, nothing goes.
    - *What a start stands for:* the categories checkpoint, home, transaction and result. No transaction is open at it, and it
      has each answer that a client may ask for again. The other categories need a survey, or nothing goes.
    - *Two passes, one start.* A release is written in one pass and carried out in a later one, and both must
      name the same evidence. A busy A gets a new start agreed in between. So a pass goes on under the start that this node's
      latest release names, as long as frames of that release are here. It keeps the name alone and rests on the start of now.
    - *B's pin* ends at the last agreed start too: no recovery asks for a slot below it. What B's role still holds in its RAM counts as
      held below such a start ([part 15](15-memory-below-a-start.md), item 4), so B can release a slot whose frames a trim took.
    - *While a takeover runs* a node trims nothing: a pass needs an installed authority, and a sealed or promised
      node has none. A start of an earlier authority lets nothing go under the next one.
    - *What else goes behind a start* (6e3): [part 13](13-what-goes-behind-a-start.md). *A start for a node
      with a new store* (6e4): [part 14](14-a-start-for-another-node.md). A closure checkpoint must not trim on a node with
      transactions, since a recovery there reads only starts: whoever adds the key sees to that.

    Checked over three nodes with real trims, each recovery against the full replay of the untrimmed disks:
    `TestTheNodesTrimBelowTheAgreedStarts` (two authorities), `TestPowerCutInATrimBelowAStart` (the power of one node or of all
    goes before each sync), `TestWhatHoldsATrimBelowAStart`, `TestATrimGoesOnUnderTheStartOfItsRelease`,
    `TestAnAgreedStartEndsBsPin`, and for the cut end `TestARecoveryLeavesOutTheCutEndOfACopy`, `TestASealInACopyShowsWhatItsOriginHad` and
    `TestAnEndSetAsideShowsWhatItsOriginHad`. Attacks: `TestReview6e2…`. In a daemon: [part 20](20-the-trim-in-a-daemon.md).
