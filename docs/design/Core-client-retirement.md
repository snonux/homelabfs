# Retirement beside the clients (task 9d5, slice 6c)

> **What:** how A gives up the memory of finished mutations, so that the limits of 63
> mutations and 128 objects per authority fall: what goes when and by whose word, what a
> retired claim still answers, the ID ledger, checkpoint and Restore, failures, limits,
> and the sub-slices with their tests. 6c0 to 6c5a are built, the rest of 6c5 (the first that gives frames up) is a
> design. A full ledger ends all writing on a volume, without a way out: for tests only.
> **When:** before changing `Store.Retire`, `memory.Recipient.Release`, the claim ledger,
> the baseline format or the checkpoint producer's use by clients. **Sections:** Three
> findings; What is retired and by whose word; The view retires (6c5); What a retired claim still answers; The
> ledger; Checkpoint and Restore; Each step and its failures; When the view is full;
> Limits that stay; Sub-slices; Defaults taken; Still open. This summary is not normative;
> the text below, and above it the specs, decide.

2026-12-24. It continues [Core-client-io.md](Core-client-io.md), slice 6, on the state with
6b. Roles as there: **A** sequencer, **B** owner partner, **O** the node with the call,
**K** the cut of a checkpoint. O is never A here: A takes no client calls until slice 3.

The rules it must keep:

- "Retirement requires an explicit verified equivalent durable replacement; a client reply
  or disk apply alone cannot delete them. Permanent identity/allocation ledgers remain after
  claim retirement, and finite exhaustion gates new planning."
  ([Logical views](../spec/Logical-views.md))
- "Compacting the payload state is not permission to erase permanent identity/decision
  evidence." ([Checkpoints](../spec/Checkpoints/01-closure-checkpoint-and-release.md))
- No second authority, and no time limit that decides a commitment.
- **Nothing is deleted from a disk.** Only memory is freed. Every frame stays in the
  journals, every checkpoint in the store.

## Three findings

Measured on 2026-12-24 with throwaway tests in memory, not in the repository.

1. **After 63 and 128 comes a limit at about 460.** An image carries one receipt per
   mutation, for ever (`storage/image.go`: as many receipts as the position's sequence).
   They count as bytes of the volume, and those are 64 KiB. With one small file and every
   claim retired at once, write 461 gets `NoSpace`. Retirement alone therefore moves
   the limit from 63 to about 460. Sub-slice 6c6 removes it.
2. **Carried claims make the store grow with the square of the history.** A claim takes
   about 13 KB in the baseline for a tiny write and 70 KB for one of 16 KiB, and 6b
   writes all of them again at each checkpoint. At one checkpoint per 16 slots, 3,800 writes
   of 16 KiB would fill the format's 255 MiB of ledgers and would have written about 32 GB
   (calculated). So the claims must be written once: 6c4, *before* the view retires.
3. **The memory role comes first.** A memory role that is full refuses *after* the grant,
   and that slot then stays open for ever. Today the view refuses earlier, because
   the memory role holds three acceptances for each claim of the view (`memoryLimits`).
   A view that retires first would break this. Rule: **the view retires a claim only
   after the memory role has released it.**

Nothing was found that loses or falsifies acknowledged data in what is built.

**What the review of 6b asked before a retirement** (F1 to F4, built in 6c0; F5, a new authority over an old store, waits for 6e):

- *F1: published is not readable.* A checkpoint counts only when it is **proven**: its manifest, its predecessor's (without it
  nobody can verify the manifest), the baseline with its claim artifacts and, last, `CURRENT` were read back from the disk and verified, in this
  lifetime. One that fails is reported, and the next slot makes a new one due.
- *F2: pauses.* Only a failure that began to write doubles the pause. A full view makes no new slot, so after a failure of the store's disk there is
  also a try every 2 s while the room is low.
- *F2: an origin that is gone right after its acknowledged write.* A's copy of its stream never reaches the cut. **Fail closed:** A does not
  checkpoint past the gap, does not retire, and names the node. The view fills up and refuses before a grant. Nothing is lost: the frames are on
  O's disk and in A's memory, which is why A must not give that up. If O never comes back, the way out is `ad5` (Still open, item 5).
- *F3: a hang is reported,* after 30 s and each hour. *F4:* the current checkpoint is taken from the store, never from a counter.

## What is retired and by whose word

| | 1. A's memory role | 2. A's view |
|---|---|---|
| Holds today | fragment, choice, result and three acceptances per slot, in RAM | versions, claims with redo and evidence, IDs |
| May go when | the slot is **published**: it is in the answers table; and A's **own disk** holds O's stream through its result frame | A's **own published checkpoint** has a cut K at or above the slot, and the memory role has released the slot |
| Whose word | A's receiver, from what it synced itself | the store, read back from the disk, and `closure.Verify` |
| Never enough | an accepted result, a reply, the message PUBLISHED, an empty queue, B's or O's word, a frame received but not synced, a time | the same, and: a checkpoint written but not current, `ErrUncertain`, a baseline not read back |
| Code | `memory.Recipient.Release` | `MarkBacking` installed, then durable, then `Store.Retire` |

**Retirement 1.** *Published, not only accepted.* A's memory role accepts the result first, and only
then `Machine.Protect` publishes it. That can fail (a read stays open for more than 5 s, or the call's
context ends), and then the slot stays *selected* until O repeats its result. If the holding were gone by
then, the memory role would answer `ErrState`, `Protect` would never be called again, and the slot would
never end: every write of every client refused, O's in doubt. The answers table has a slot only
after the view published it, so A asks the table, and nothing else, whether a slot is done.

`Release` checks already that the holder is not O, is admitted, and that
the coverage reaches the result, with the same frame if it ends there. The
`CoverageVerifier` answers only from A's receiver: the copy of exactly this stream, in
state OK, durable at least through that sequence, and the frame there has the hash that the
memory role holds. Then two disks have the frames, O's and A's, where before it was
O's disk and A's RAM. No other node's assertion is taken.

A releases at each step of its catch-up ([built](Core-client-release.md)).

## The view retires (6c5)

**Is it safe without 6d and 6e? Yes, if condition 1 below is built first.** 6c5 frees memory only: no disk has less after
it. A restarted A serves nothing today and serves nothing then (6e), and an O with a new launch gets no answer for its old one (6d).
But one guard of today goes with the claims: a released view that still has claims answers `Busy`, and *only that* keeps A from
building a second, empty view over the data in the same lifetime.

### 1. When a frame, a claim and an entry may go

A **pass** is one run of the producer on the A that sequenced the slots, in the same lifetime. "Read in the pass" means from A's disk, by
the producer. A read may come from the machine's cache; no step here can tell.

| Evidence | On whose disk | Read back by whom, when |
|---|---|---|
| E1 The slot is published, with a complete entry in the answers table | nobody's: A's memory, which made it | the memory role's release (6c2); again in the turn |
| E2 O's fragment, choice and result | A's, in its copy of O's stream. O's own disk had them first; its word is not asked | A's receiver, each file and hash, at the release; the capture, in the pass |
| E3 A's grant, three acceptances and selection | A's, in its own stream | the capture, in the pass |
| E4 The checkpoint D with cut K at or above the slot: claims, baseline, manifest, the predecessor's manifest, `CURRENT` | A's, in the store | the producer, in the pass, every byte: what is new after it was written, older claim artifacts before (5) |
| E5 The *whole* claim in encoded form has the hash of the one in D; the image at K has the hash of the view's version | A's, in D | decoded from the bytes of E4 |

- **A claim** goes if E1, E2, E4 and E5 hold, the memory role has released the slot, the slot is at or below K, its origin is not A, and in
  *one turn* under A's stream lock the authority is the same, A is not fenced, K is still a cut the view keeps, and the pass's store has no
  `ErrUncertain`. Then `MarkBacking(K, installed)`, `MarkBacking(K, durable)`, `Retire(K, claims)`. Older versions go with it, unless pinned.
- **All claims at or below K, or none (Z1).** If one of them may not go, the turn calls nothing, no mark either. `Retire(K, ...)` drops K's
  version as soon as a newer one is visible, whatever claims it got; after that K answers `Stale`, and the rest could go only with a higher K.
  With 48 claims left over the view fills up before 16 new slots make a checkpoint due, and all writing stops for good (`TestR9D56C5LeftoverClaims`).
  So the pass runs the memory role's release itself right before the turn, and **a proven checkpoint with claims at or below its K still in the
  view makes a pass due**, with or without new slots.
- **A frame** goes from A's `FrameStore` if its claim is retired, its slot is *below* K, and its exact reference (stream, number, hash) is among
  those that the capture of *this* pass read from A's disk (E2, E3). A frame that is not among them stays.
- **An entry of the memory role** goes as in 6c2. **An entry of the ledger or the answers table never goes**; a claim's ID gets state 3.

Hashes are made before the turn: published claims and kept versions never change. A claim that is left for a later pass lies in an artifact that is
not decoded again (5), so the producer keeps the hash of each whole claim that is not retired yet, made when it decoded the artifact.
The turn reads no disk. A failed condition means "next pass".
A hash that *differs* is a contradiction: the producer stops for good and says so. The view asks its trust delegate; `clientTrust` goes on
refusing, and a wrapper built only with the key accepts exactly the cut, the claims and the D of the running pass.

**The conditions, numbered.** Each has a test that fails without its guard. 2 to 6 are no conditions of 6c5: they protect the answer to somebody
who asks later how far a copy goes, and nobody does. They stand, with their text, in
[the release](Core-client-release.md#before-6e-before-a-recovery-that-asks-or-before-a-trim), and bind whichever of the three comes first.

- **1. No second view over published data (built, 6c5a).** `reset` holds a closure that cannot close, and `build` refuses beside it. With every
  claim retired it closes, and then `build` would make a new view for the same authority: no claims, no cut, slots from 1. *Cure:* the role
  state remembers that a view of this lifetime published, and `build` refuses from then on, until 6e. The normal exit still ends without `Busy`.
  *Another node* that a transition makes A never published in this lifetime. So 6a's check also runs in `installChanging`, on the way of every
  install: with the client path no node installs a new authority over data. No daemon wires a transition today. 6a lets the *same* authority pass.
- **7. Trimmed frames (U3; built, 6c5a).** There are two ways to a trim: `StartCatchUp` with `Retention`, and `ReplicationConfig.Retention`. Each is
  an error together with `Retirement`, until a trim waits for memory role and view. The daemon's key `all_origin_retention` alone supplies no trim.
- **8. A damaged newest checkpoint of a full view (D7).** *Cure:* the right bytes under the name, see "When the view is full".
- **9. Only a proven checkpoint (6c4),** and only what D itself has. The "last whole" one is good for building the next, never for retiring.
- **10. A damaged newest baseline after a full retirement (new).** The list of claim artifacts is in the baseline. If one bit of it goes bad when the
  view has no claim left, 6c4 can never publish again, though every claim is whole: tried, three new slots, three refusals. *Cure:*
  A keeps the list of the proven checkpoint in memory, *with its cut*, to which the first new claim is held. The next checkpoint takes both
  from there and still reads each artifact.
- **11. Memory role first (D1, third finding).** Otherwise a full memory role refuses after a grant.
- **12. Whole claims are compared (D4), and this is no second safety.** Over a version 2 the producer compares nothing with its base but the joint. Only
  the comparison E5 finds a claim in D that is not the view's. `Claim.Digest` does not do: it leaves out result, evidence and sources.
- **13. The memory of a pass is counted, all of it (Y1; built, 6c4b).** A pass keeps no frame, only what the manifest needs of the new slots, and
  reserves the worst case. Without room it does not start. The hashes of Z1 belong into the reserve.
- **14. The time of a pass (Y2; built, 6c4b),** see 5.

### 2. The steps, and a kill between them

After a kill of A its memory is gone in every row, and A does not serve (6e). So the question is what the disk has.

| # | Step | A killed right after it | Failure instead of a kill |
|---|---|---|---|
| 1 | Cut K; the base, all its claim artifacts, A's stream and all copies up to K are read | nothing new | a copy is behind: pass ends, node named. A damaged old artifact: an older base, or stop with file and range named |
| 2 | Claim artifact, then baseline, written and synced | files that nobody names; `CURRENT` is the old one | nothing published, nothing retired |
| 3 | Manifest written, `CURRENT` moved | the old or the new checkpoint, both complete | `ErrUncertain`: nothing retired; the next pass opens the store anew and reads everything |
| 4 | New claim artifact, baseline, both manifests and `CURRENT` read back: **proven** | the new one | not proven, nothing retired: put again (D7) or the next slot |
| 5 | Release, then compare, marks, `Retire`, in one turn | the new one. Slots after K: only journals, as today | each call does all or nothing. Marks may be repeated; the next pass asks the view what is left |
| 6 | `FrameStore` forgets | as 5 | frames stay until the next pass that reads the streams |
| – | Healing (D7): temporary file, rename over the name, sync | the damaged file or the right one; `CURRENT` unchanged | the pass fails, the store stays open, the next pass repeats it |

If the memory role had not released a slot in 5, nothing goes, and a later pass repeats 4 and 5 without a new checkpoint. O killed: its slot is
published, or open, and then no cut is taken. B or C killed: enough that A has their copies.

### 3. What can be recovered

"Files" are the contents; "claims" are the proofs with IDs and results. Slot s is retired, K at or above it. X is the third node; its copies
usually exist, but nobody proves it, so they count as nothing. No tool rebuilds a volume from any of this before 6e and `ad5`.

| Lost | Before 6c5 | After 6c5 |
|---|---|---|
| O's disk | A's disk: all frames, checkpoint. A's memory too | A's disk: the same. **Less:** the frames and the claim are no more in A's memory, so it is one place |
| A's disk | O's disk: data, choice, result, grant; not A's selection. A's memory: everything | O's disk: the same. **Less:** claim and selection are gone, unless X has a copy of A's stream |
| A's disk fails while A runs, or a frame in A's own stream goes bad | as above, and A's memory has it all | O's disk alone. The bad frame: the selection is also in the claim artifact, on the same disk |
| O's and A's | A's memory while A runs, but no tool writes it out | **Less:** only the current files, readable until A stops. Then slot s is lost, unless X has copies |
| O's and X's | as O's | as O's |
| A's and X's | as A's | as A's, and the selection is gone for certain |

So the *disks* give the same before and after. What goes is a copy in the memory of one running process, which any restart of A ends today.
**Less in one more case:** a file of the store goes bad later. Today the view has the claims and the next checkpoint
heals it. After a retirement a damaged *old* claim artifact ends publishing, and with a full view all writing; the frames are in the journals.

**What A says about it, and what it cannot know (Z5).** The status of A gets one line: the last retired slot, and when a pass last read all copies whole
up to it. If a copy is refused, failed or in conflict, the line names its origin at once, also without a new slot: those slots are, as far as A knows,
on one disk only. *A cannot know* whether O's disk still has them. O said so once, before the retirement; that this disk is gone, or has gone
bad, nobody tells A, and the line says "as read on A's disk", never "two copies". A frame that goes bad on A's disk is found by the next pass that
reads the streams, on a volume without new writes perhaps never. A pass may also read from the machine's cache: E4 is no proof about the platter.

### 4. What it does not give up

| Not given up | How the code refuses | Until |
|---|---|---|
| Anything on a disk | no call that deletes; trims refused (7) | W3's trim with a wait |
| Ledger, answers table | no function forgets an entry | a floor per session |
| Slots above K, open or only selected; K's version while K is the visible cut; pinned versions; frames of K itself | `Retire` and the forget rule | stays |
| Slots of an O that is gone before A has its frames | no checkpoint past the gap | `ad5` |
| The slot of a holder that is gone | open slot: no cut | `ad5`, 6d |
| Anything after a restart of A | not the sequencer; 6a refuses an empty view | 6e |
| The view itself, for another or the same authority | condition 1 | 6e |
| Claims with O = A | the wrapper refuses them | slice 3 |

### 5. Reading all claims once

Built in 6c4b; the rules, what a hash proves and what a disk that changes bytes shows are in
[the producer's spec](../spec/Checkpoints-W3-producer.md#what-a-pass-reads). Each artifact is decoded and checked in full once in a producer's
lifetime, and after that read and hashed once in each pass. The hash proves the bytes, so every check of the bytes alone. The place among the
neighbours, the cut and the IDs in *this* ledger are checked again each time. It says nothing about a single claim: hence the hashes of Z1.

It still grows with the square of the history: 440 GB of reads up to a full ledger (calculated), and one pass near the end reads 430 MB. *Not chosen:*
a part of the artifacts per pass, since "proven" would then rest on an old read. It must be measured on the lab at a full history before the key is offered.

### 6. The limit of 63

The view takes 63 claims. Retired claims count no more, so **63 becomes the bound of the unretired ones**, and stays, on purpose.
The bound of the total is then about **460 mutations** with one small file, less with more: the receipts fill the 64 KiB image. With 6c6 it is
**32,768 IDs and 32,768 objects**, or before that 256 MiB of A's own stream (about 7,000 writes of 16 KiB). All of it holds for one
authority in one lifetime of A.

## What a retired claim still answers

A keeps an **answers table**: one entry per published slot, about 300 bytes, no payload. It has
the serial, position and hash of the certificate, the result, the grant and A's
acceptance of the result, and the three fields of the acceptance that these do not give: operation,
time, and how far O's stream was durable. It replaces the two maps of `published.go`, which hold more.

*No disk read for an answer.* O ends its call only with PUBLISHED **and** the exact RESULT_ACCEPT. Read
from A's journal, one bad sector would keep that node out for ever: it repeats, the session
ends, it repeats. So A encodes the acceptance again from the entry and sends it only if the bytes have the
hash of the first one. If not, that session ends and nothing is invented.

| Who asks | Answer | From |
|---|---|---|
| A request with a known ID (same or changed intent) | never a second effect: the ledger is asked first (6c3), and the answer is `Stale`, sent as DENIED. The spec's `RETIRED_ID` waits for the clients' own request IDs | ledger |
| O repeats the result frame and DURABLE: PUBLISHED was lost | the same RESULT_ACCEPT and PUBLISHED again, both computed from the entry | table |
| The same position with other bytes | conflict, the session ends, as today | table |
| O repeats a fragment or choice of a retired slot | refused. A correct O does not: after its result it repeats only that. It cannot open or change a slot | table |
| O sends a late CANCEL | UNKNOWN, as today for a finished slot; never WITHDRAWN | no open slot |
| A DURABLE for a retired result | handled with its frame; not parked as "too early", or 64 of them would end the session | table |
| A new holder asks for the next slot | nothing special: its grant names the visible cut, which is kept | view |
| A reader names an old cut (`AtLeast`) | served from the visible cut, as today. An unknown serial or another cut under this serial: `Invalid` | table |
| A reader in the middle of a read | goes on with its version: it is pinned, at most 8, already in the budget | view |
| The frame of a request that was refused for room (6c3), a second time | it would be new: A keeps no ID for a refused request (D2), and the grant would go to an O that has forgotten the operation, so the slot would stay open. It cannot happen today: O sends a REQUEST once, on one session. **The clients' own request IDs change that**, so whoever builds them must close this first | nothing |
| B or C catch up | from the journals; retirement took no frame | disk |
| A node with a **new launch** (6d) repeats frames of its old one | refused: they are another sender's. Nobody answers for the old launch any more; its call ended in doubt with it | session |

Two details that decide whether this is safe:

- A repeated frame of a retired slot is **compared, not kept**. `inbound.data` retains a frame
  first today; it must ask the table before, or each repeat brings the memory back. The same for a
  fragment or choice of a published slot that A does not hold: refused, and not kept.
- "O took a later grant, so it no longer doubts the earlier slot" is **not** valid. Several
  mutations of one O can be in doubt at once, one per lost session. So no entry
  is dropped for that reason; the table ends at the ledger's bound.

## The ledger

`identities` and `used` hold 128 each, and an ID refused after its reservation stays there for
ever too. They become two parts:

- **Live**, bounded by the open work: the claims of the view. 128 stays its limit.
- **Permanent**, compact and sorted: every ID ever reserved, and every object ever
  allocated with the claim it belongs to. An entry goes in *at the reservation*, not at the
  retirement, so no moment exists in which an ID is in neither. 17 bytes per ID, 48 per object.

**A refused request costs no entry** (built, 6c3). The ledger is asked for the ID, then the room of ledger, view and volume is
checked for this plan, and only then the ID is reserved. The entry is **not** freed after a refusal instead: that would make a
refused ID new again. A request that passes the check and is refused all the same keeps its entry; that is counted and shown.

**How it bounds itself.** By a stop, not by forgetting: at most 32,768 IDs and 32,768 objects,
about 2 MB. A full ledger answers `NoSpace` before planning. It never
drops the oldest: a dropped ID would let a repeated request act twice, and a dropped
object ID could be given out again. The number belongs to the key `all_origin_retirement`:
without it the ledger ends at 128 as today.

**A full ledger has no way out.** It is the end of writing on this volume, for ever:

- Every mutation of every client is refused, **deletes too**. Reads go on, and nothing is lost.
- `ad5` does not help, nor does a restart: the entries go over to the next authority unchanged, and Restore
  refuses a ledger over its limit. To raise the limit is a change of the software and of the format's bound.
- What stays is to read the files out and copy them into a new volume.
- One client gets there with ordinary writes: at one write a second in about nine hours. No share
  per node changes that; it would only let one node stop earlier.

So retirement is for tests on disposable volumes. **A floor per session (below) is a condition for any
use beyond them**, not an improvement for later.

*What the operator sees.* The status of A has the entries used and the limit, for IDs and objects,
and the percentage of the fuller one, from the first entry on. A's log has one line each when it reaches
**50, 75, 90 and 95 %**: used, limit, and the sentence that writing ends at the limit and cannot be
resumed on this volume. From 90 % on the status says `WARNING(ledger)`. At the limit it says
`STOPPED(ledger-full)`, and the log says once that all writes including deletes are refused, that
neither a new authority nor a restart helps, and that the data can still be read. A level is told once per
lifetime of A's view, also when a lifetime starts above it. The clients get `NoSpace`, as for a full volume: only the
status tells the two apart.

The arena is reserved when the view is made. The recovery arena counts four times; today it takes
52 of 67 MB. The ledger's 2 MB, four times, fits. Raising `Identities` instead does not: it
costs 1 KB per entry, so 32,768 would need 128 MB.

A *real* bound of the IDs needs a floor per session: "every request number up to n of this session is finished".
The wire has the fields (`RequestID.Number`, `Session`), but the client path uses a new random
session for each call. That belongs to "Request IDs" in Core-client-io.md, not here. The
objects have no floor at all: the spec wants allocations that are never used again.

## Checkpoint and Restore

A checkpoint at K must carry:

| Content | Where |
|---|---|
| The files at K | catalog and payload, as today |
| Every ID and object of the ledger, also the refused ones | ledgers section, compact |
| Every claim from 1 to K with redo, result and evidence | **claim artifacts**, each written once |
| The list of claim artifacts: name, length, hash, and the range **(authority, first slot, last slot)** | ledgers section |
| The receipt floor of the image, zero before 6c6 | ledgers section |
| Coverage, predecessor | manifest, as today |

**Claims written once (D6).** Each checkpoint writes one artifact with the claims after the K of its **base** and names it together with the
base's. The base is the newest checkpoint whose baseline and claims are read back whole *in this very pass*, looked for back along the
predecessors. It is not simply the predecessor, which may be the damaged one. It is also not "the last proven one", as D6 first said: a
damaged manifest also keeps the checkpoint *after* it from being proven, so one would have ended the store after a retirement with every claim
whole (`TestClaimsBehindADamagedManifest`; 6c4 deviated here, its review confirmed it). The base's claims are held to every hash, to their
chain and to its cut, and the new checkpoint is proven with all of them. *Retired* is only what a **proven** checkpoint holds.
Example: 16 is whole, the artifact for 17 to 32 of the checkpoint at 32 is damaged, slot 33 comes. The new artifact has 17 to 33, so another name,
and the manifest names 1 to 16 and 17 to 33. Without a base the range starts at 1. If a slot is in neither the view nor the base, the producer
stops and says so: nobody else has it. The manifest's predecessor stays the current checkpoint in any case.

*For each authority* the ranges must join
without a gap from 1 to its last slot, and for the current one that is K; that is the rule "every slot has
its claim" of 6b, now checked over ranges. The next authority starts again at slot 1, so a range without
its authority would need another format as soon as 6e puts two into one chain. The order of the authorities is
that of the fence lineage. IDs and objects of the ledger go over to the next authority unchanged; they belong
to no range. The producer takes new claims only from the view and earlier ones only from artifacts
that it read in this pass. The slot chain in the manifest still follows the predecessor.

`Publish` moves CURRENT only if every artifact is durable. It sees only what the manifest
names, so 6c4 hands it the claim artifacts as well. Until resync copies them too, a baseline of
version 2 must not be offered to another node (nobody does today; `hb5`).

**The format.** Baseline version 2. Version 1 stays readable. Software before 6c4 refuses
version 2 by name. A store may hold a chain of both; the first new checkpoint after a
version 1 writes that one's claims into its first artifact.

**Restore** (`logicalview.Restore`; nobody but tests calls it until 6e):

- Every claim up to K is retired by definition: K is published and durable. So Restore takes the
  IDs with state 3 and **no** live claims. Both refusals named in Core-client-io.md
  ("For 6c") go: state 3, and more claims than `Limits.Claims`.
- It refuses: a claim whose ID is not in the ledger, an object or tombstone in the image that is
  not in it, an allocation of an unknown claim, a gap in the ranges, a missing artifact
  or one with another hash, a ledger over its limit.
- It reads the artifacts one at a time to check them; they never count against the view's arena.
- **It drops the receipts up to K before it replays** (the rule of the format from 6c4 on; it acts from
  6c6). The image *at* K still has the floor of the retirement before, while A raised its own to K for the
  slots after it, and clients then used that room. A replay on the image as it is would carry more
  receipts than A did and refuse an acknowledged write with `NoSpace`. K is proven and A's own floor was
  never higher, so the replayed image is never larger than A's was.
- The frames after K are replayed on top (6e, `ad5`). A slot after K is never in the baseline.
- *One damaged byte in an old claim artifact.* Restore refuses, though image and ledger are whole, and a
  running A stops publishing and then, with a full view, writing. After a retirement each old artifact is
  needed for ever, so this gets likelier with every checkpoint. **Decided for 6c5: A does not write such an
  artifact again.** It names file and range, and stops. A repair is possible later without a new format: an
  artifact's name is the hash of its bytes, so one built again from the frames in the journals either is the
  same file or is refused. That needs its own slice and review (Still open, item 4).
- The answers table is built again from the claims and A's own journal. If it cannot be complete,
  the restored A does not serve.

## Each step and its failures

"Nothing lost" means: beyond what the design before 6c loses in the same case.

| Step | Lost message | Kill of A | Full or failing disk at A |
|---|---|---|---|
| O's frames reach A's copy | sent again by delivery; no release until then | the copy continues from its disk | no copy, no release, no checkpoint; at the end requests are refused before a grant |
| Memory role releases | no message is involved | RAM is gone anyway; the frames are on O's and A's disk | needs no disk |
| The checkpoint and the view's retirement | none | "The steps, and a kill between them" | there too |
| `Publish` after an accepted result | none | A is fenced after a restart, as today | needs no disk. It fails behind a long read: the slot stays selected and its holding stays (D1); O's repeat ends it |
| Table answers a repeated result | the answer is lost: O repeats on the next session, same answer | A is fenced after a restart; O stays in doubt, as today (6e) | needs no disk |
| A new request | REQUEST lost: O withdraws, as today | as today | no room in the journal: waits before the grant, as today |

A kill of **O** changes nothing here: A has the slot published, or it is open and is not
retired. An open slot also leaves no cut (6b): behind a killed holder no checkpoint
appears and nothing more retires. The way out is `ad5`.

A kill of **B or C**: A publishes only with a copy of every named node's stream. One that is
already there is enough; A needs no live B or C. If a copy is missing or failed, nothing
is retired, the view fills up, and **all writes stop at 63**. That holds for a node that never wrote
anything too: without any copy of its stream A does not publish. Its stream could be left out safely, since A
granted it no slot; but A would have to prove that over all authorities of the chain. Default: it is not
left out, and the report names the node. Before a volume gets writes, each named node must have been there
once.

No start reads a checkpoint before 6e. So 6c cannot make a restart worse: after it the
data is kept and not served, as now.

## When the view is full

Today the 64th mutation gets `NoSpace`, for ever. With retirement a full view is mostly
short. The producer looks once a minute, too seldom for that:

- With 32 slots that no proven checkpoint has, the producer looks within a second (6c0). It asks
  its own memory for that; the client path calls nothing. After a failure of the store's disk it tries
  again every 2 s, with or without a new slot, so a full view opens soon after the disk works.
- *A damaged checkpoint at the last slot of a full view* is not cured by that: nothing newer can replace it,
  and the producer only reads it again. Then the writes stop, and nothing is lost: the view has every
  claim. **6c5c cures it, before anything retires** (D7), see below. Until then it is reported.

**The cure (D7): the store puts the right bytes back under the name.** A second checkpoint at the same cut with
a new ID does not help. The ID is in the manifest alone; the baseline and the claim artifact of the same
cut have the same bytes and so the same name, and `Put` finds the damaged file there and refuses. Nor
could it follow the last proven one, since `Publish` takes only a successor of the current checkpoint.
Instead:

- `Put`, and `Publish` for a manifest, compare an existing file. If its bytes do **not** match its name, the store writes the
  caller's bytes to a temporary file, syncs it, renames it over the name and syncs the directory. If they match, nothing is written.
- It is safe because the name fixes the content: the caller's bytes are hashed first and are the only
  ones that may stand there. A reader finds the damaged file or the right one, never a mixture.
- **A failed rename of a healing is not uncertain (Z2):** the name has the damaged file or the right one, and both are allowed. It fails the
  pass and leaves the store open. `ErrUncertain` would open the store anew, and `Open` refuses a damaged manifest, `CURRENT` or a wrong length
  for good (`TestR9D56C5DamagedStoreDoesNotReopen`). Only the rename to a *new* `CURRENT` is uncertain. For that case the producer keeps the last
  known current checkpoint and hands it to the next `Open` of its lifetime, which puts right what differs from it.
- Only bytes that were *read* and differ (also a wrong length) allow it. A read error is no proof: the
  file stays, and the pass fails. A wrong mode, a second link or another kind of file also stays refused: that is
  not the disk's damage.
- **Both manifests are healed (Z3),** the current one and the one before it, without which nobody can verify the current one
  (`TestR9D56C5DamagedPredecessor`). The producer keeps the bytes of both in memory, a few KB, and puts each back under its name.
  Nothing is made again for them, and the current checkpoint keeps its ID and predecessor.
- Baseline and claim artifact are made from the view again, put, and the checkpoint is proven anew. So they must encode to the same bytes at
  a cut each time. **The marks break that (Z4):** the baseline has the view's `Installed` and `Durable`, and `MarkBacking(K)` changes them
  (`TestR9D56C5MarksChangeTheBaseline`). `WithRanges` leaves both out, as it evens out the states of the IDs. That changes bytes of version 2,
  so it comes before anybody uses the key. If the bytes come out with another name all the same, nothing is replaced and the producer reports it.
- A damaged `CURRENT` has no such name. It is written again from the current checkpoint that the open
  store knows, once its files are proven. After a restart that knowledge is gone: the store stays shut, as today.
- *Only while the view still has every claim that the file holds.* The producer never asks for it for an
  artifact from before the last proven checkpoint. An old artifact stays as decided under "Restore". A baseline holds no claims;
  if the ledger has grown since, its bytes come out with another name, and the next slot heals it (condition 10).
- The damaged bytes are gone then. The log first names the file, its length and the hash that it had.
  Today's rule "never replaced" in Checkpoints-W3-producer.md changes with this, for this one case, and so does the
  test that holds it.

- If the view is full while a pass is running or due, a new request gets `Unavailable`
  **before any grant**: it had no effect and may be tried again. `Machine.DenyQueued` does that.
- If the last pass failed, it gets `NoSpace` as today: waiting may not help. A's log and
  the status name the reason.
- A full ledger, volume or journal is not a full view: always the answer of today.

No request waits in A's queue for a retirement. That would be a new wait without a limit
under someone else's slot.

## Limits that stay

| Limit | Value | Falls with |
|---|---|---|
| Volume; one write | 64 KiB; 16 KiB | not in slice 6 |
| Mutations between 6c5d and 6c6 | about 460, less with more files | 6c6 |
| **IDs; objects, deleted ones too** | 32,768 each, then **every write and delete is refused for ever, without a way out, not even `ad5`**; about nine hours at one write a second ("The ledger") | IDs: a floor per session, open. Objects: nothing yet |
| Objects that exist | 4,096 per volume | stays |
| A named node without a copy of its stream at A | all writes stop at 63, also if it never wrote | its frames, or `ad5` |
| A's own stream in one capture | 256 MiB: about 7,000 writes of 16 KiB at 38 KB each, or 44,000 tiny ones (calculated); then no checkpoint and so no retirement | a capture that starts at the checkpoint before; open |
| Open work | 63 unretired mutations | stays, on purpose |
| Speed over a long time | at most 63 mutations per pass; a pass waits for A's own copy, delivered once a second | stays |
| Journals and store | only grow. The ledger is written whole each time: up to 2 MB per checkpoint, 1 to 2 GB over a full ledger (calculated) | W3's trim, `hb5` |
| Each pass reads A's whole stream | grows with the history | as the 256 MiB |
| One volume per authority; a killed holder; data not served after a restart | as before | `ad5`, 6d, 6e |

After full retirement the view holds no claims, so its `Close` no longer ends in `Busy` (W3, item 16). An empty view over the data is
refused all the same: condition 1 of "The view retires".

## Sub-slices

In this order, the smallest first. Each can be reviewed and merged alone. The new key is
**`all_origin_retirement`**, only with `all_origin_checkpoints`, off by default; off means the
behaviour of 6b, to the byte on the wire and on the disk, with its limit of 128 IDs. 6c1 and 6c3 change
how A stores what it knows, not what it answers; 6c1 lies below the key of the client path
(`all_origin_client_io`, off by default). The ledger's 32,768 of 6c3 come only with the new key. 6c0 changes
the producer of 6b, below its key. 6c0 to 6c4 lift no limit.

The findings of the reviews: D1 is in 6c2, D2 in 6c3, D3, D5 and D6 in 6c4, Y1 to Y4 in 6c4b; D4, D7, U3 and Z1 to Z6 are for 6c5. W1, W3, W4, X1 and X2 wait for 6e, a recovery that asks, or a trim.

**6c0 to 6c4 are built**; their tests are in the code, some under other names than planned, and what differs from this page is in
[Core-client-io.md](Core-client-io.md), [the release](Core-client-release.md) and [the ledger](Core-client-ledger.md).

- **6c0, a checkpoint one may rely on:** F1 to F4 of the review of 6b. `client_checkpoint_loop.go`.
- **6c1, the answers table:** replaces the maps of `published.go`. `answers.go`.
- **6c2, the memory role releases.** Needs 6c1. `client_release.go`.
- **6c3, the compact ledger,** with Restore for state 3 and the order "ledger first".
- **6c4, claims written once:** baseline version 2, claim artifacts, Restore. Needs 6c3; with the key.
  The bytes are in [the producer's spec](../spec/Checkpoints-W3-producer.md#version-2-and-its-claim-artifacts). What differs from the text above, or was decided:
  - *A checkpoint that goes bad after its proof* loses the proof at the next pass that builds on it, and the log says so once.
  - *The claims in Restore* are checked as the view would check them, and only those of K's own authority: the limits and rules of an
    earlier one are not known there. The answers table is built by `restoreAnswers`; nobody but tests calls it.
  - *The receipt floor* is in the format and must be zero. The rule of D3 is `Baseline.ReplayFloor`.
  - *Without the key* the producer refuses a store of version 2 by name and writes nothing.

**6c4b, built:** Y1 and Y2 (13, 14), with Y3 (log and status name the missing key also after a restart) and Y4 (a lease does not take a
baseline of version 2 for whole without its claims).

**6c5: the view retires,** in four slices, in this order. The first two retire nothing and lift no limit; each can stay alone on `main`.
There is no 6c5b any more: it moved with the conditions 2 to 6. 6c5e must come before 6c6, since `FrameStore` grows until then.

- **6c5a, the refusals** (conditions 1 and 7). **Built.** Nothing retires.
  `TestNoSecondViewOverPublishedData`: every claim retired, then a failed install, the same authority again, another one, and the way over a
  transition: each refused; the exit is clean. `TestTransitionOverEarlierData`: a node that never published. `TestRetirementRefusesTheTrim`: both ways.
- **6c5c, the store heals the newest checkpoint** (8, 10, with Z2 to Z4).
  `TestPutReplacesDamagedBytes`: only other bytes than the name says; a read error, a wrong mode, a second link and whole bytes change
  nothing; a kill at each step leaves the damaged file or the right one. `TestClientCheckpointAgainAtTheSameCut`: baseline, claim artifact, both manifests, `CURRENT`.
  `TestHealingRenameFails`: once at each file, the store stays open; after an `ErrUncertain` it opens over the damage.
  `TestCheckpointBytesAreTheSameAgain`, also after a mark. `TestRangesFromMemory`: no claim in the view, the newest baseline damaged, the next slot publishes.
  `TestOldClaimArtifactDamaged`: publishing stops, file and range are named, nothing is written again.
- **6c5d, the view retires** (9, 11, 12, with Z1 and Z5). **63 falls here.** Without 6c5e a full view answers `NoSpace` until the pass is done.
  `TestRetireOnlyProven`: written but not current, `ErrUncertain`, not read in this pass, another D, another cut. `TestRetireComparesTheWholeClaim` (D4): another
  result, certificate, evidence, source or image. `TestRetireWaitsForTheMemoryRole`, `TestRetireBesideAnOpenSlot`, `TestRetireContradictionStops`,
  `TestRetireKeepsTheReadersVersion`, `TestRetireAllOrNothing` and `TestLeftoverClaimsMakeAPassDue` (Z1), `TestStatusNamesTheOnlyDisk` (Z5), `TestRetireAfterReopenedStore`, `TestRetireNotForA`, `TestRetireKilledAtEachStep`, `TestRetirementKeyOff`.
  `TestClientBeyond63`: 300 mutations with 200 creates and deletes, every file correct.
  `TestRetirementModel`: the seeded model of 2a and 6b with retirement, repeats of old frames, lost sessions, disk errors and kills: each
  acknowledged mutation once, no second effect, each checkpoint complete, and after a power loss the frames of every retired slot on O's and on A's disk.
- **6c5e, the frames go and a full view says "later".** `TestFramesGoOnlyIfReadInThePass`, `TestFramesOfTheNewestCutStay`: memory flat over 300 mutations.
  `TestClientFullViewIsUnavailable`, `TestClientFullViewAfterAFailedPassIsNoSpace`: no grant in A's journal.

**6c6: receipts leave the volume's bytes.** An image gets a receipt floor: receipts up to the
floor are left out, and their number is sequence minus floor. The floor is at most the K of the last
retirement. It moves only between two slots, and only the *next* candidate gets it: a
version that exists is never changed. An operation at or below the floor is refused; the
ledger knows its ID. The field is left out at zero, so local storage does not change. Needs 6c5.
- `TestReceiptFloorRefusesOldOperation`, `TestReceiptFloorZeroKeepsTheBytes`.
- `TestReceiptFloorSameForPlanAndStage`, `TestReceiptFloorInBaselineAndRestore`.
- `TestReceiptFloorReplayFits` (D3): checkpoint, retirement, the volume filled up, A gone before the next
  checkpoint: the replay takes every acknowledged write.
- `TestClientBeyond460`: 1,000 mutations; the time of one no longer grows with the history.

**6c7: O's memory.** `origin.go` keeps request, grant and grant frame of each operation for
ever. After PUBLISHED it keeps only the newest cut; a late message for an older slot is
dropped quietly, not `ErrRefused`. Needs nothing of 6c, and is last because it lifts no limit.
- `TestOriginForgetsReplied`, `TestOriginLateMessageAfterForget`, `TestOriginKeepsWhatIsInDoubt`.

Each slice also proves its guards: with the condition removed, the named test fails. 6c5a to 6c5e and 6c6
are storage-critical and get an independent review.

## Defaults taken

Each is the one that fails closed or does less.

- An own key, not a part of `all_origin_checkpoints`: whoever publishes today must not start to
  forget by an update.
- A trusts only its own disk for both retirements, though the spec would allow another holder's
  verified coverage.
- Memory role first, then the view; and the claims written once before anything retires.
- A cap with a stop instead of a ledger that forgets, although the stop has no way out. It is
  announced early, and the number comes only with the key.
- Memory is released for *published* slots only; the evidence is compared whole, not by the claim's digest.
- The acceptance is built again from the table and checked by its hash; no answer needs the disk.
- A damaged old claim artifact stops A; it is not written again. Damaged files of the newest checkpoint are,
  as long as the view has all they hold.
- A read error is not damage: nothing is replaced for it.
- 6c5: once a view of this lifetime published, no other is built, not even for the same authority. No node with the client path takes a new
  authority over data, on any way. A trim and a retirement exclude each other. The frames of K stay until the next K. All bytes are read in each pass.
- A node that never wrote is not left out of a checkpoint.
- `Unavailable` only when a retirement is under way; otherwise today's `NoSpace`.
- The table is per authority and in RAM; it is no new file.
- The interval of 16 slots stays. The wake-up at 32 and the ledger's cap are constants, not keys.
- Nothing is deleted from journals or store, although a retired claim would allow the next step.

## Still open

0. *From 6c4.* The order of two authorities in the ranges, and whether an earlier one had more slots than its ranges say,
   cannot be checked: the lineage has fence hashes, not authority hashes. For 6e; until then the producer refuses another
   authority's store. Reading all claims in each pass grows with the square of the history, also with 6c4b.
1. *Request IDs* of the clients: `RETIRED_ID` on the wire, and a floor per session. Without the floor a
   volume ends at 32,768 mutations: a condition for any use beyond tests.
2. *A capture from the checkpoint before* instead of A's whole stream (the 256 MiB).
3. *Resync* must copy the claim artifacts (`hb5`, W3).
4. *A damaged checkpoint after a retirement.* 6c0 finds it before. If a proven file goes bad
   later, publishing and retirement stop, and A says so. The claims are then only in the frames
   of the journals, of which nothing is deleted; no tool rebuilds them yet. To build a claim artifact again
   from there, checked by its name, would be a slice of its own. A read right after a
   write may also come from the machine's cache, not from the platter.
5. *An origin gone for good* after its acknowledged write: A could write the frames it retains into
   its own copy, where they join it without a gap. Until then: `ad5`.
6. *Slice 3 (O is A):* then B is the memory role. It must release by its own copy of A's stream, and
   before a reservation as well; A must know that B has room before it grants. Until
   that is designed, a claim with O = A is not retired.
