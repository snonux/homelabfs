# Cross-volume transactions, part 12: a checkpoint while A runs (r15 slice 6)

> **What:** how a history with transactions gets a checkpoint, and later a trim, while its
> authority goes on; what the format of today cannot hold; the steps that are left.
> **When:** before changing `origintxn.RecoverPrefix`, the history digest, the producer of a 3.5
> checkpoint, or anything that trims a chain with phase slots.
> **Sections:** 1 why; 2 the prefix; 3 the history digest; 4 who proves; 5 what the format cannot
> hold; 6 the steps; 7 what was looked at and not taken.

Status: 2026-12-30. Items 2 and 3 are built, off by default, in Go only and with no caller. The
rest is a plan.

1. **Why.** [Part 11](11-start-at-a-checkpoint.md) lets a recovery begin behind an authority that
   ended, and [part 10](10-one-order-mixed-chain.md), item 7, 5f, proves a checkpoint inside an
   authority once its disks are sealed. Both need a dead A. An authority lives as long as nothing
   fails, so with these two alone a journal grows until the next takeover. A trim needs a
   checkpoint that is made and proven while A goes on.

2. **The prefix** (`origintxn.RecoverPrefix`). It reads the history up to one slot K of the
   authority that runs, from the evidence that this authority began from and from the frames of
   its own streams up to a source cut each. It asks for no seal and waits for no node.
   - *Why that is safe.* A seal answers one question: can there be something that nobody showed
     us? Up to K there cannot. The slots have no gap, and each has the choice and the result of
     its origin and A's certificate, all of them durable at whoever reads. What is unseen is
     of a later slot, and the prefix says nothing about those. So it is no evidence for a takeover,
     and it starts no successor.
   - *What it refuses:* a stream that is left out, or that has a hole up to its cut; a cut that
     takes in a grant, choice, fragment, certificate or result of a slot behind K (as 5f does); a
     slot without a result; and a transaction that is open at K. A may be inside its run, and a
     start could not carry it (part 11, item 5). While A waits for B's word with a transaction
     open there is therefore no checkpoint. That is the price of part 10, item 5, once more.
   - *What it gives:* the same as a recovery behind an A that died at K: the facts of a
     checkpoint, those of a start, and the effects, with which `fsservice` can make the images.
     Checked by `TestThePrefixOfARunningAuthorityIsTheHistoryThere`: each history runs twice,
     once with A dead at K and once going on. It may begin at a start itself.

3. **The history digest is a chain.** The digest that a successor's grants name (`Baseline`) and
   that a checkpoint carries (`History`) was one hash over all slots of an authority. It has now
   one link for each slot: the digest before it, its serial, its grant and its outcome. So
   the `History` of a checkpoint at K is all that a recovery needs to go on behind K inside the
   same authority. The value differs from that of a build before 2026-12-30. That breaks nothing:
   it is read only with `runs`, which no daemon sets.

4. **Who proves** (default taken, not built). Each node that may lead a recovery proves for
   itself: it reads the prefix from its own disk, its own journal and its copies of the others',
   from the last start that it proved. It makes the checkpoint from that, and writes the digest
   down durably. A does the same and takes nothing from its running state. So
   - no node trusts a digest that another one made. A compares the digests before it trims, and
     two that differ stop the trim, by name;
   - the producer of a 3.5 checkpoint needs no second bookkeeping of sessions, answers and floors
     beside the engine's, which could drift from it;
   - the cost is one replay of the slots since the last start, on each such node.

5. **What the format of today cannot hold.** Each is refused by name, so nothing is lost, but a
   volume in use passes them within minutes or hours:
   - *4096 identities* over the whole history, one for each write and transaction ever made, also
     after retirement (part 10, item 7, 5c). The checkpoint of today's ordinary chain keeps the
     same list outside its frame, in the baseline artifact, bounded by the view's ledger
     (up to 2^20). A 3.5 checkpoint must do so too: the frame has the number and the
     hash of the table, and whoever starts there gets the table with the images.
   - *4096 slots* in one checkpoint, because a mixed one may name no predecessor. Behind a start
     inside the same authority it must list only the slots after it, and name it.
   - *4096 sessions,* closed ones too, and *4096 answers* that no floor has retired. The second is
     the client's to bound. The first needs a rule for when a tombstone may go; until then it is
     refused as today.

6. **The steps,** each off by default and with its review:
   - *6a:* the prefix and the digest as a chain. Built.
   - *6b, a start inside an authority.* `Start` gets the place in it: its serial, the digest that
     the authority itself began from (its later grants name that one), and for each session the
     frame under which this authority opened it, since later floors name it. A recovery then
     reads only the frames behind the source cuts. The next checkpoint names the start as
     its predecessor and lists the slots behind it.
   - *6c, the identities outside the frame* (item 5).
   - *6d, the producer:* A chooses K, each such node proves (item 4), and each keeps the digest,
     the checkpoint, the table and the images. This replaces the older plan of facts from a
     running A.
   - *6e, the trim below a start:* only once every such node has all of 6d durably, with a power
     cut test between each two steps (part 11, item 6). It must not trust the fields that no
     recovery proves (part 10, item 7, 5f).

   Who runs a recovery in a daemon is not here: `9d5` and `ad5`.

7. **Looked at and not taken.**
   - *A new authority for each trim:* a planned handoff ends the old one, and parts 10 and 11 do
     the rest. No code would be missing. But each handoff stops all writing for a recovery, and
     item 5's 4096 slots would ask for one every few minutes.
   - *Facts from A's running engine,* which B fetches: B could compare them with nothing.
