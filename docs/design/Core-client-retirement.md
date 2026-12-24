# Retirement beside the clients (task 9d5, slice 6c)

> **What:** how A gives up the memory of finished mutations, so that the limits of 63
> mutations and 128 objects per authority fall: what goes when and by whose word, what a
> retired claim still answers, the ID ledger, checkpoint and Restore, failures, limits,
> and eight sub-slices with their tests. Design only; 6c0 alone is built, on its own branch.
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
  its predecessor's (without it nobody can verify the manifest) and the baseline were read
  back from the disk and verified, in this lifetime. That happens
  after each publication and for the one found at the first open. One that fails is reported, and
  the next slot makes a new one due: the view still has every claim, so it replaces the
  damaged file completely. 6c5 reads it back once more right before it retires.
- *F2: the pause is blind.* Only a failure that began to write doubles the pause; "a slot is
  under way", "the copy is behind" and "no catch-up round yet" wrote nothing and
  are tried again after one interval. And with 32 published slots that no proven checkpoint has,
  each new slot allows one more try within a second, whatever the pause.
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
  reported while it runs, and the observation shows since when.
- *F4:* the current checkpoint is taken from the store, never from the counter of the
  publications: after an uncertain rename the two differ.

## What is retired and by whose word

| | 1. A's memory role | 2. A's view |
|---|---|---|
| Holds today | fragment, choice, result and three acceptances per slot, in RAM | versions, claims with redo and evidence, IDs |
| May go when | the result of the slot is accepted, and A's **own disk** holds O's stream through that result frame | A's **own published checkpoint** has a cut K at or above the slot, and the memory role has released the slot |
| Whose word | A's receiver, from what it synced itself | the store, read back from the disk, and `closure.Verify` |
| Never enough | a reply, PUBLISHED, an empty queue, B's or O's word, a frame received but not synced, a time | the same, and: a checkpoint written but not current, `ErrUncertain`, a baseline not read back |
| Code | `memory.Recipient.Release` | `MarkBacking` installed, then durable, then `Store.Retire` |

**Retirement 1.** `Release` checks already that the holder is not O, is admitted, and that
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
   its inputs. The result is a list in memory: slot, claim ID and digest of each claim up to K.
2. *In one turn under A's stream lock:* the authority is the same; K is still a cut the view
   keeps; each claim to retire is in the list with an equal digest, has evidence, and
   its memory holding is gone. Then `MarkBacking(K, installed)`, `MarkBacking(K, durable)`,
   `Retire(K, claims)`.
3. Claims that fail a condition stay for the next pass. A digest that *differs* is not "later":
   it is a contradiction, the producer stops for good and says so.

The turn is memory only, as the capture of 6b. It needs no moment between two slots:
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

A keeps an **answers table**: one entry per published slot, about 170 bytes, no payload. It has
the serial, and position and hash of the certificate, the result, the grant and A's
acceptance of the result. It replaces the two maps of `published.go`, which hold more and never shrink.

| Who asks | Answer | From |
|---|---|---|
| A request with a known ID (same or changed intent) | refused before planning, never a second effect. Today's answer stays (`Stale`, sent as DENIED). The spec's `RETIRED_ID` waits for the clients' own request IDs | ledger |
| O repeats the result frame and DURABLE: PUBLISHED was lost | the same RESULT_ACCEPT and PUBLISHED again. The acceptance is read from A's own journal, outside the lock; PUBLISHED is computed again from the entry | table, A's journal |
| The same position with other bytes | conflict, the session ends, as today | table |
| O repeats a fragment or choice of a retired slot | refused. A correct O does not: after its result it repeats only that. It cannot open or change a slot | table |
| O sends a late CANCEL | UNKNOWN, as today for a finished slot; never WITHDRAWN | no open slot |
| A DURABLE for a retired result | handled with its frame; not parked as "too early", or 64 of them would end the session | table |
| A new holder asks for the next slot | nothing special: its grant names the visible cut, which is kept | view |
| A reader names an old cut (`AtLeast`) | served from the visible cut, as today. An unknown serial or another cut under this serial: `Invalid` | table |
| A reader in the middle of a read | goes on with its version: it is pinned, at most 8, already in the budget | view |
| B or C catch up | from the journals; retirement took no frame | disk |

Two details that decide whether this is safe:

- A repeated frame of a retired slot is **compared, not kept**. `inbound.data` retains a frame
  first today; it must ask the table before, or each repeat brings the memory back.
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

**How it bounds itself.** By a stop, not by forgetting: at most 32,768 IDs and 32,768 objects,
about 2 MB. A full ledger answers `NoSpace` before planning; reads go on. It never
drops the oldest: a dropped ID would let a repeated request act twice, and a dropped
object ID could be given out again.

The arena is reserved when the view is made. The recovery arena counts four times; today it takes
52 of 67 MB. The ledger's 2 MB, four times, fits. Raising `Identities` instead does not: it
costs 1 KB per entry, so 32,768 would need 128 MB.

A *real* bound needs a floor per session: "every request number up to n of this session is finished".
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
| The list of claim artifacts: name, length, hash, first and last slot | ledgers section |
| Coverage, predecessor | manifest, as today |

**Claims written once.** Each checkpoint writes one artifact with the claims after the
predecessor's K and names it together with the earlier ones. The ranges must join without a gap
from 1 to K; that is the rule "every slot has its claim" of 6b, now checked over
ranges. The producer takes new claims only from the view and earlier ones only from artifacts
that it read and verified in this lifetime.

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
- The frames after K are replayed on top (6e, `ad5`). A slot after K is never in the baseline.
- The answers table is built again from the claims and A's own journal. If it cannot be complete,
  the restored A does not serve.

## Each step and its failures

"Nothing lost" means: beyond what the design before 6c loses in the same case.

| Step | Lost message | Kill of A | Full or failing disk at A |
|---|---|---|---|
| O's frames reach A's copy | sent again by delivery; no release until then | the copy continues from its disk | no copy, no release, no checkpoint; at the end requests are refused before a grant |
| Memory role releases | no message is involved | RAM is gone anyway; the frames are on O's and A's disk | needs no disk |
| Claim artifact and baseline written | none | unnamed files stay; CURRENT is the old one | the pass fails; nothing is retired |
| CURRENT moves | none | old or new, both complete | `ErrUncertain`: the store stops, nothing more is retired in this lifetime |
| Read back and verified | none | nothing retired yet | a wrong byte stops the producer; nothing retired |
| Marks and `Retire` | none | RAM only; the checkpoint is on the disk | needs no disk |
| Table answers a repeated result | the answer is lost: O repeats on the next session, same answer | A is fenced after a restart; O stays in doubt, as today (6e) | the acceptance cannot be read: that session ends, no invented answer |
| A new request | REQUEST lost: O withdraws, as today | as today | no room in the journal: waits before the grant, as today |

A kill of **O** changes nothing here: A has the slot published, or it is open and is not
retired. An open slot also leaves no cut (6b): behind a killed holder no checkpoint
appears and nothing more retires. The way out is `ad5`.

A kill of **B or C**: A publishes only with a copy of every named node's stream. One that is
already there is enough; A needs no live B or C. If a copy is missing or failed, nothing
is retired, and the view fills up.

No start reads a checkpoint before 6e. So 6c cannot make a restart worse: after it the
data is kept and not served, as now.

## When the view is full

Today the 64th mutation gets `NoSpace`, for ever. With retirement a full view is mostly
short. The producer looks once a minute, too seldom for that:

- With 32 slots that no proven checkpoint has, the producer looks within a second (6c0). It asks
  its own memory for that; the client path calls nothing.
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
| IDs; objects, deleted ones too | 32,768 each; a volume holds at most 4,096 objects | a floor per session, open |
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
behaviour of 6b, to the byte on the wire and on the disk. 6c1 and 6c3 have no switch: they
change how A stores what it knows, not what it answers. 6c0 changes the producer of 6b, below
its key. 6c0 to 6c4 lift no limit.

**6c0: a checkpoint one may rely on.** F1 to F4 of the review of 6b. Retires nothing.
- `TestClientCheckpointProven`: one changed byte in the baseline or manifest, found after the
  publication and at the first open; reported; the next slot replaces it.
- `TestClientCheckpointPauses`: which failures double the pause, and that room running out ends it.
- `TestClientCheckpointLostOrigin`: the report names the node; nothing is published past the gap;
  it goes on when the frames come.
- `TestClientCheckpointHangIsReported`, `TestClientCheckpointCurrentAfterUncertainRename`.
- In the daemon: the hang is in A's log.

**6c1: the answers table.** Replaces the maps of `published.go`; nothing is released.
- `TestAnswersRepeatedResultIsTheSame`: PUBLISHED and RESULT_ACCEPT equal the first ones byte for byte.
- `TestAnswersOtherBytesConflict`, `TestAnswersOldCutOfAReader`, `TestAnswersUnknownSerial`.
- `TestAnswersAcceptanceUnreadable`: a disk error ends the session and invents nothing.
- The seeded model of slice 2a runs unchanged.

**6c2: the memory role releases.** The `CoverageVerifier` and the key. Needs 6c1.
- `TestReleaseOnlyOnOwnDurableCopy`: received but not synced, another stream, another hash,
  a failed copy, O's or B's word: each refuses.
- `TestReleaseBeforeReservation`: the memory role is never full while the view has room.
- `TestReleasedSlotRepeats`: result, choice, fragment, CANCEL and DURABLE after the release.
- `TestReleaseKeyOff`: the role holds everything, as today.

**6c3: the compact ledger.** In `logicalview`, with Restore for state 3. Independent of 6c2.
- `TestLedgerKnowsEveryReservedID`: selected, refused, declined and retired ones, after any mix.
- `TestLedgerNeverGivesAnObjectTwice`, `TestLedgerFullRefusesBeforePlanning` (reads go on).
- `TestLedgerAgainstTheOldMaps`: random steps against a plain map as the model.
- `TestLedgerFitsTheArena`, with the limits of the daemon; `TestRestoreRetiredIdentities`.

**6c4: claims written once.** Baseline version 2, claim artifacts, Restore. Needs 6c3; with the key.
- `TestBaselineV2RoundTrip`, `TestBaselineV1StillReads`, `TestBaselineChainOfBothVersions`.
- `TestClaimArtifactMissing`, `TestClaimArtifactOtherBytes`, `TestClaimRangesGap`: publishing and Restore refuse.
- `TestCheckpointCostStaysFlat`: a checkpoint writes the new claims only, at slot 32 and at 320.
- `TestClientCheckpointKilledAtEachWrite` with the new file: CURRENT is always complete.
- `TestRestoreMoreClaimsThanTheView`: 200 mutations, equal files, ledger and answers.

**6c5: the view retires.** Trust wrapper, marks, `Retire`, `FrameStore`, the wake-up and
`Unavailable`. Needs 6c1 to 6c4. **63 and 128 fall.**
- `TestRetireOnlyPublished`: written but not current, `ErrUncertain`, not read back, another D,
  another cut: nothing is retired.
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
- A cap with a stop instead of a ledger that forgets.
- `Unavailable` only when a retirement is under way; otherwise today's `NoSpace`.
- The table is per authority and in RAM; it is no new file.
- The interval of 16 slots stays. The wake-up at 32 and the ledger's cap are constants, not keys.
- Nothing is deleted from journals or store, although a retired claim would allow the next step.

## Still open

1. *Request IDs* of the clients: `RETIRED_ID` on the wire, and a floor per session.
2. *A capture from the checkpoint before* instead of A's whole stream (the 256 MiB).
3. *Resync* must copy the claim artifacts (`hb5`, W3).
4. *A damaged checkpoint after a retirement.* 6c0 finds it before. If a proven file goes bad
   later, publishing and retirement stop, and A says so. The claims are then only in the frames
   of the journals, of which nothing is deleted; no tool rebuilds them yet. A read right after a
   write may also come from the machine's cache, not from the platter.
5. *An origin gone for good* after its acknowledged write: A could write the frames it retains into
   its own copy, where they join it without a gap. Until then: `ad5`.
6. *Slice 3 (O is A):* then B is the memory role. It must release by its own copy of A's stream, and
   before a reservation as well; A must know that B has room before it grants. Until
   that is designed, a claim with O = A is not retired.
