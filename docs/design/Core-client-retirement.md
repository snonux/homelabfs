# Retirement beside the clients (task 9d5, slice 6c)

> **What:** how A gives up the memory of finished mutations, so that the limits of 63
> mutations and 128 objects per authority fall: what goes when and by whose word, what a
> retired claim still answers, the ID ledger, checkpoint and Restore, failures, limits,
> and eight sub-slices with their tests. A full ledger ends all writing on a volume, without a way
> out: for tests only until sessions have a floor. Design; what is built, Core-client-io.md says.
> **When:** before changing `Store.Retire`, `memory.Recipient.Release`, the claim ledger,
> the baseline format or the checkpoint producer's use by clients. **Sections:** Three
> findings; What is retired and by whose word; What a retired claim still answers; The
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

**What the review of 6b asks before a retirement** (its findings F1 to F4; F5, a new
authority over an old store, waits for 6e). Sub-slice 6c0 does it, and retires nothing:

- *F1: published is not readable.* `closurestore.Open` compares an artifact's size only.
  One changed byte goes unnoticed, and once the view gave its claims up by that file, every
  later checkpoint is refused. So a checkpoint counts only when it is **proven**: its manifest,
  its predecessor's (without it nobody can verify the manifest), the baseline and, last, `CURRENT`
  were read back from the disk and verified, in this lifetime. That happens
  after each publication and for the one found at the first open. One that fails is reported, and
  the next slot makes a new one due: the view still has every claim, so the new one has all that
  the damaged one had (from 6c4 on see D6, "Claims written once"). 6c5 reads it back once more right
  before it retires.
- *F2: the pause is blind.* Only a failure that began to write doubles the pause; "a slot is
  under way", "the copy is behind" and "no catch-up round yet" wrote nothing and
  are tried again after one interval. And with 32 published slots that no proven checkpoint has,
  each new slot allows one more try within a second, whatever the pause. A full view makes no new
  slot, so after a failure of the store's disk there is also a try every 2 s while the room is low.
- *F2, second half: an origin that is gone right after its acknowledged write.* A's copy of its
  stream never reaches the cut. **Answer: fail closed.** A does not checkpoint past the
  gap, does not retire, and names the node and how far its copy is. The view fills up
  and refuses before a grant. Nothing is lost: the frames are on O's disk and in A's memory,
  which is why A must not give that memory up. It goes on when O's frames arrive; if O never comes
  back, the way out is `ad5`. A checkpoint below the gap would free room once and end
  at the same slot. That A writes the frames it retains into its own copy is
  possible only if they join it without a gap, and O's stream also has frames that A never
  got (O's checkpoints of other copies). It stays open, item 5.
- *F3: a hang is silent.* A pass that takes longer than 30 s (its own waits are 2 s and 10 s) is
  reported while it runs, and again every hour; the observation shows since when. Each new hang has a
  line in the log, whatever used up the log's limit before.
- *F4:* the current checkpoint is taken from the store, never from the counter of the
  publications: after an uncertain rename the two differ.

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
the coverage reaches the result, with the same frame if it ends there. Missing is the
`CoverageVerifier`. It answers only from A's receiver: the copy of exactly this stream, in
state OK, durable at least through that sequence, and the frame there has the hash that the
memory role holds. Then two disks have the frames, O's and A's, where before it was
O's disk and A's RAM. No other node's assertion is taken.

A releases in two places: after its receiver synced frames, and before it takes a new grant's
reservation. The second makes the first an optimisation: what may go is gone
before the room is needed.

**Retirement 2.** One pass of the producer goes on after `Publish`:

1. *Outside the lock:* the store's `Current` names D; the baseline and the
   claim artifacts are read back and decoded, in this pass (6c0); the manifest verifies against
   its inputs. The result is a list in memory: slot, claim ID and the hash of the *whole claim* in its
   encoded form, for each claim up to K; and the hash of the image at K.
2. *In one turn under A's stream lock:* the authority is the same; K is still a cut the view
   keeps, and its version there has the image's hash; each claim to retire is in the list, the view's
   claim in encoded form has the same hash, and its memory holding is gone. Then `MarkBacking(K, installed)`, `MarkBacking(K, durable)`,
   `Retire(K, claims)`.
3. Claims that fail a condition stay for the next pass. A hash that *differs* is not "later":
   it is a contradiction, the producer stops for good and says so.

`Claim.Digest` is not enough for this: it covers slot, intent and redo (`digestStage`), but not the
result, the evidence and the sources. A checkpoint with the right stage and another certificate would pass, and
the view's copy is the last one in memory.

The turn is memory only, as the capture of 6b. The view's side is encoded and hashed before it, on
what the capture took: a published claim and a kept version never change. It needs no moment between two slots:
an open slot K+n builds on the visible cut, which the view keeps.

*The proof* is D. The view asks its trust delegate; today `clientTrust` refuses all three
phases. A wrapper in `normalnode`, built only with the new key, accepts exactly the cut, the
claims and the D of the pass that is running, and refuses everything else. It reads no disk
in the lock. `clientTrust` itself stays as it is.

*Again after a half pass:* the three calls each change everything or nothing. The marks may be
repeated. A second `Retire` through the same K answers `Stale` if K is no longer kept, so the
pass asks the view what is still there; it does not repeat a call blindly.

**What goes with it.** Versions below K that no reader pins; the claims; in A's `FrameStore`
the frames of slots below the newest retired one (today it never forgets, 6 to 38 KB per
mutation). The verifier needs only the frames of the slot in work.

**What stays in memory:** the selected and visible cut, K, the ledger, the answers table.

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
| A request with a known ID (same or changed intent) | never a second effect. Today the ledger is asked *inside* planning, after permissions and names, so a repeated create of a file that exists gets `Exists`: a known failure for a write that succeeded. No client reaches that, since each call has a new ID. 6c3 asks the ledger **first**; the answer is `Stale`, sent as DENIED. The spec's `RETIRED_ID` waits for the clients' own request IDs | ledger |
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

**A refused request costs no entry.** `LogicalPlanner.plan` reserves the ID and the object today, and only
then `View.Stage` finds the view or the volume full. The reservation stays. With a permanent ledger one
client that repeats a refused write would fill it with nothing done, and then deletes are refused too.
So the order becomes: ask the ledger for the ID; check the room of ledger, view and volume for this
plan; only then reserve. The entry is **not** freed after a refusal instead: that would make a refused ID
new again. A request that passes the check and is refused all the same (a holder that declines, a
grant that finds no room in the journal) keeps its entry; that is counted and shown.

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
lifetime of A's view, also when a lifetime starts above it. At one write a second 50 % leaves about four and a half
hours, 95 % about 27 minutes. The clients get `NoSpace`, as for a full volume: only the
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

**Claims written once.** Each checkpoint writes one artifact with the claims after the K of the
last **proven** checkpoint and names it together with the earlier ones of that one (D6). Not after the
predecessor's K: that checkpoint may be the damaged one. Example: 16 is proven, the
artifact for 17 to 32 of the checkpoint at 32 is damaged, slot 33 comes. The new artifact has 17 to 33,
other bytes and so another name, and the manifest names 1 to 16 and 17 to 33. The damaged file is named no
more. With "after the predecessor's K" the producer would need 17 to 32 from it and refuse for ever, although
the view has these claims. That it still has them is certain: only a proven checkpoint retires.
Without a proven one the range starts at 1. In a new lifetime of the
producer the current checkpoint is proven first; if it fails, the last proven one is looked for back along the
predecessors, each read back whole. If none is found and the view has retired claims already, the producer
stops and says so: nobody else has them. The manifest's predecessor stays the current checkpoint in any case.

*For each authority* the ranges must join
without a gap from 1 to its last slot, and for the current one that is K; that is the rule "every slot has
its claim" of 6b, now checked over ranges. The next authority starts again at slot 1, so a range without
its authority would need another format as soon as 6e puts two into one chain. The order of the authorities is
that of the fence lineage. IDs and objects of the ledger go over to the next authority unchanged; they belong
to no range. The producer takes new claims only from the view and earlier ones only from artifacts
that it read and verified in this lifetime. The check of the ranges compares with the proven checkpoint's; the
slot chain in the manifest still follows the predecessor.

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
| Claim artifact and baseline written | none | unnamed files stay; CURRENT is the old one | the pass fails; nothing is retired |
| CURRENT moves | none | old or new, both complete | `ErrUncertain`: the store refuses everything, and this pass retires nothing. The next pass opens it again, in the same lifetime. That is safe: `Open` syncs the directory before it reads `CURRENT`, so what it finds is durable, and it is proven anew |
| Read back and verified, `CURRENT` too | none | nothing retired yet | a wrong byte: not proven, nothing retired; the next slot makes a whole new one (D6). With a full view there is none: the files are put back (D7) |
| Marks and `Retire` | none | RAM only; the checkpoint is on the disk | needs no disk |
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
  claim. It needs a disk that takes a checkpoint, damages it, and did not deliver a proven one in the 31 slots
  before. **To be cured in 6c5, before it retires anything** (D7), see below. Until then it is reported.

**The cure (D7): the store puts the right bytes back under the name.** A second checkpoint at the same cut with
a new ID does not help. The ID is in the manifest alone; the baseline and the claim artifact of the same
cut have the same bytes and so the same name, and `Put` finds the damaged file there and refuses. Nor
could it follow the last proven one, since `Publish` takes only a successor of the current checkpoint.
Instead:

- `Put`, and `Publish` for a manifest (also of the current checkpoint, where it does nothing today), compare
  an existing file. If its bytes do **not** match
  its name, the store writes the caller's bytes to a temporary file, syncs it, renames it over the
  name and syncs the directory. If they match, nothing is written.
- It is safe because the name fixes the content: the caller's bytes are hashed first and are the only
  ones that may stand there. A reader finds the damaged file or the right one, never a mixture. A failed rename is
  `ErrUncertain`, as always.
- Only bytes that were *read* and differ (also a wrong length) allow it. A read error is no proof: the
  file stays, and the pass fails. A wrong mode, a second link or another kind of file also stays refused: that is
  not the disk's damage.
- The current checkpoint stays the current one, with its ID and predecessor: the producer makes the
  same artifacts from the view again, puts them, and proves that checkpoint anew. Baseline and claims at a cut
  must therefore encode to the same bytes each time (they do today; a test holds it). If the bytes
  come out with another name, nothing is replaced and the producer reports it.
- A damaged `CURRENT` has no such name. It is written again from the current checkpoint that the open
  store knows, once its files are proven. After a restart that knowledge is gone: the store stays shut, as today.
- *Only while the view still has every claim that the file holds.* The producer never asks for it for an
  artifact from before the last proven checkpoint. An old artifact stays as decided under "Restore".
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
| Mutations between 6c5 and 6c6 | about 460, less with more files | 6c6 |
| **IDs; objects, deleted ones too** | 32,768 each, then **every write and delete is refused for ever, without a way out, not even `ad5`**; about nine hours at one write a second ("The ledger") | IDs: a floor per session, open. Objects: nothing yet |
| Objects that exist | 4,096 per volume | stays |
| A named node without a copy of its stream at A | all writes stop at 63, also if it never wrote | its frames, or `ad5` |
| A's own stream in one capture | 256 MiB: about 7,000 writes of 16 KiB at 38 KB each, or 44,000 tiny ones (calculated); then no checkpoint and so no retirement | a capture that starts at the checkpoint before; open |
| Open work | 63 unretired mutations | stays, on purpose |
| Speed over a long time | at most 63 mutations per pass; a pass waits for A's own copy, delivered once a second | stays |
| Journals and store | only grow. The ledger is written whole each time: up to 2 MB per checkpoint, 1 to 2 GB over a full ledger (calculated) | W3's trim, `hb5` |
| Each pass reads A's whole stream | grows with the history | as the 256 MiB |
| One volume per authority; a killed holder; data not served after a restart | as before | `ad5`, 6d, 6e |

After full retirement the view holds no claims, so `Close` and the install of another authority
no longer end in `Busy` (W3, item 16). 6a still refuses an empty view over the data.

## Sub-slices

In this order, the smallest first. Each can be reviewed and merged alone. The new key is
**`all_origin_retirement`**, only with `all_origin_checkpoints`, off by default; off means the
behaviour of 6b, to the byte on the wire and on the disk, with its limit of 128 IDs. 6c1 and 6c3 change
how A stores what it knows, not what it answers; 6c1 lies below the key of the client path
(`all_origin_client_io`, off by default). The ledger's 32,768 of 6c3 come only with the new key. 6c0 changes
the producer of 6b, below its key. 6c0 to 6c4 lift no limit.

The two reviews of this page (findings D1 to D7) are worked in: D1 in 6c2, D2 in 6c3, D3, D5 and D6 in
6c4, D4 and D7 in 6c5. None touches 6c1.

**6c0: a checkpoint one may rely on.** F1 to F4 of the review of 6b. Retires nothing.
- `TestClientCheckpointProven`, `TestClientCheckpointProvesThePointer`: one changed byte in the baseline,
  manifest or `CURRENT`, found after the publication and at the first open; reported; the next slot replaces it.
- `TestClientCheckpointPauses`, `TestClientCheckpointRetryWhileTheRoomIsLow`: which failures double the
  pause, and that room running out ends it, also without a new slot.
- `TestClientCheckpointLostOrigin`: the report names the node; nothing is published past the gap;
  it goes on when the frames come.
- `TestClientCheckpointHangIsReported`, `TestClientCheckpointCurrentAfterUncertainRename`.
- In the daemon: each new hang is in A's log, after any number of other failures.

**6c1: the answers table.** Replaces the maps of `published.go`; nothing is released.
- `TestAnswersRepeatedResultIsTheSame`: PUBLISHED and RESULT_ACCEPT equal the first ones byte for byte.
- `TestAnswersOtherBytesConflict`, `TestAnswersOldCutOfAReader`, `TestAnswersUnknownSerial`.
- `TestAnswersAcceptanceUnreadable`: A's journal cannot be read, and the answer is the same. An entry that
  does not give the exact bytes ends the session and invents nothing.
- `TestAnswersRepeatIsNotKept`: a repeated frame of a published slot brings nothing back into memory.
- `TestAnswersOnlyPublished`: a slot whose `Publish` failed is not in the table.
- The seeded model of slice 2a runs unchanged.

**6c2: the memory role releases.** The `CoverageVerifier` and the key. Needs 6c1.
- `TestReleaseOnlyOnOwnDurableCopy`: received but not synced, another stream, another hash,
  a failed copy, O's or B's word: each refuses.
- `TestReleaseOnlyPublished` (D1): a `Publish` that fails once after the result was accepted, with O's frame
  already in A's copy: nothing is released, O's repeat ends the slot, and only then is it released.
- `TestReleaseBeforeReservation`: the memory role is never full while the view has room.
- `TestReleaseKeepsTheCopy`: a retention pass does not trim a copy that no checkpoint covers; after
  the release it is one of two.
- `TestReleasedSlotRepeats`: result, choice, fragment, CANCEL and DURABLE after the release.
- `TestReleaseKeyOff`: the role holds everything, as today.

**6c3: the compact ledger.** In `logicalview`, with Restore for state 3. Independent of 6c2.
- `TestLedgerKnowsEveryReservedID`: selected, refused, declined and retired ones, after any mix.
- `TestLedgerRefusedRequestCostsNothing` (D2): with a full view, a full volume and a full ledger, any number of
  refused writes and creates leaves the ledger as it was; a delete still works on the full volume.
- `TestLedgerAskedFirst`: a repeated create of an existing file gets `Stale`, not `Exists`.
- `TestLedgerNeverGivesAnObjectTwice`, `TestLedgerFullRefusesBeforePlanning`: deletes are refused, reads go on.
- `TestLedgerLevels`: each level once in the log, the states in the status, also after a start above it.
- `TestLedgerKeyOff`: without the key the limit is 128.
- The look of the capture under the stream lock copies up to 65,536 entries: measured at a full ledger.
- `TestLedgerAgainstTheOldMaps`: random steps against a plain map as the model.
- `TestLedgerFitsTheArena`, with the limits of the daemon; `TestRestoreRetiredIdentities`.

**6c4: claims written once. Built.** Baseline version 2, claim artifacts, Restore. Needs 6c3; with the key.
The bytes are in [the producer's spec](../spec/Checkpoints-W3-producer.md#version-2-and-its-claim-artifacts). What differs from the text above, or was decided:
- *The last whole one instead of the last proven one.* The range starts after the newest checkpoint whose baseline and
  claims are read back whole **in this very pass**, also if it was proven before. Its manifest need not be provable: a
  damaged manifest also keeps the one *after* it from being proven (6c0), and nobody can walk back past it. With D6 to the letter
  one damaged manifest after a retirement would have ended the store, with every claim whole on the disk
  (`TestClaimsBehindADamagedManifest`). What may be *retired* does not change: only what a proven checkpoint holds.
- *A checkpoint that goes bad after its proof* loses the proof at the next pass that builds on it, and the log says so once.
- *Each pass reads all claim artifacts twice*, before it writes and in the proof: 20 artifacts of 210 KB in 0.07 s. It grows
  with the history: near a full ledger, about 430 MB each time (calculated).
- *The claims in Restore* are checked as the view would check them, and only those of K's own authority: the limits and rules of an
  earlier one are not known there. The answers table is built by `restoreAnswers`; nobody but tests calls it.
- *The receipt floor* is in the format and must be zero. The rule of D3 is `Baseline.ReplayFloor`.
- *The memory of a pass* is reserved, and V3 is in: [the ledger's page](Core-client-ledger.md).

Its tests, beside those for the memory, V3 and the seeded model:
- `TestBaselineV2RoundTrip`, `TestBaselineV1StillReads`, `TestBaselineChainOfBothVersions`.
- `TestProducerWithoutTheKeyOverV2`: it refuses the store by name and writes nothing; 6b's format could not
  carry the earlier claims. The status says that the key is missing.
- `TestClaimArtifactMissing`, `TestClaimArtifactOtherBytes`, `TestClaimRangesGap`: publishing and Restore refuse.
- `TestClaimRangeAfterTheLastProven` (D6): proven at 16, the artifact of 17 to 32 damaged, slot 33: the new one has
  17 to 33, is proven, and Restore works from it. The same with two damaged checkpoints in a row, with none
  proven yet, and with a new lifetime of the producer in between.
- `TestClaimRangesOfTwoAuthorities` (D5): both start at slot 1 in one chain; a gap in either is refused.
- `TestRestoreDropsReceiptsUpToK` (D3): the rule in the format, tried with a floor that the test sets.
- `TestCheckpointCostStaysFlat`: a checkpoint writes the new claims only, at slot 32 and at 320.
- `TestClientCheckpointKilledAtEachWrite` with the new file: CURRENT is always complete.
- `TestRestoreMoreClaimsThanTheView`: 200 mutations, equal files, ledger and answers.

**6c5: the view retires.** Trust wrapper, marks, `Retire`, `FrameStore`, the wake-up and
`Unavailable`. Needs 6c1 to 6c4. **63 and 128 fall.**
- `TestRetireOnlyPublished`: written but not current, `ErrUncertain`, not read back, another D,
  another cut: nothing is retired.
- `TestRetireComparesTheWholeClaim` (D4): the same stage with another result, certificate, evidence or source, and
  another image at K: each is a contradiction.
- `TestRetireAfterReopenedStore`: `ErrUncertain`, the store opened again and proven, then it retires.
- `TestClientCheckpointAgainAtTheSameCut` (D7): a damaged baseline, claim artifact, manifest or `CURRENT` of the
  checkpoint at the last slot of a full view: it is whole and proven again without a new slot, and then it retires.
- `TestPutReplacesDamagedBytes` (D7): only other bytes than the name says; a read error, a wrong mode, a second link and
  whole bytes change nothing; a failure and a kill at each step leave the damaged file or the right one.
- `TestCheckpointBytesAreTheSameAgain`: baseline and claims of one cut, encoded twice, have the same names.
- `TestOldClaimArtifactDamaged`: publishing stops, file and range are named, nothing is written again.
- Each pass reads every artifact back: measured at 1,000 mutations.
- `TestRetireWaitsForTheMemoryRole`, `TestRetireBesideAnOpenSlot`, `TestRetireContradictionStops`.
- `TestRetireKeepsTheReadersVersion`, `TestRetireRepeatedAfterHalfAPass`.
- `TestClientBeyond63`: 300 mutations with 200 creates and deletes; every file correct, memory flat.
- `TestClientFullViewIsUnavailable`, `TestClientFullViewAfterAFailedPassIsNoSpace`: no grant in A's journal.
- `TestRetirementModel`: the seeded model of 2a and 6b, and in addition at random: retirement, repeats
  of old frames, lost sessions, disk errors, kills. After each seed: each acknowledged
  mutation once, no second effect, each checkpoint complete.
- `TestRetirementKeyOff`; the exit without `Busy`.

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

Each slice also proves its guards: with the condition removed, the named test fails. 6c5 and 6c6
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
- A node that never wrote is not left out of a checkpoint.
- `Unavailable` only when a retirement is under way; otherwise today's `NoSpace`.
- The table is per authority and in RAM; it is no new file.
- The interval of 16 slots stays. The wake-up at 32 and the ledger's cap are constants, not keys.
- Nothing is deleted from journals or store, although a retired claim would allow the next step.

## Still open

0. *From 6c4.* The order of two authorities in the ranges, and whether an earlier one had more slots than its ranges say,
   cannot be checked: the lineage has fence hashes, not authority hashes. For 6e; until then the producer refuses another
   authority's store. And reading everything twice in each pass is for 6c5 to weigh against its measurement.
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
