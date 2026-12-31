# Ownership, fencing and takeover, part 20: a return above a floor

> **What:** how an origin comes back with its data while A forgets what a checkpoint covers: the
> floor, the report that starts there, and what A compares. **When:** before changing
> `retainedReport`, `SerialHistory`, `LifetimeReport`, or what `client_retire.go` lets go.
> **Sections:** 1 the floor; 2 when it moves; 3 the report; 4 what C proves; 5 what A checks;
> 6 the graph; 7 what stays; 8 the model; 9 limits and decisions. The text decides, not this block.

Status: 2026-12-30, model, text and code (task `9d5`, only the lab restart of node C), off by default. It adds to
[part 2](02-r17-streams-reconciliation.md#origin-only-and-replica-only-reconciliation), for the one
origin C of a lab mount ([Lab mount](../../design/Lab-mount.md#node-c-comes-back)). Without a floor all is as there.

1. **The floor.** A return compares every frame of C's journal with A's memory. A volume that goes on
   takes frames out of that memory (`client_retire.go`), so the comparison must start later. Let `K`
   be the slot of a proven checkpoint through which A retired its claims. A keeps all frames of `K`
   and later slots. The floor is the place right before the first of them, in both streams:
   - in C's stream: `Through`, the position before the fragment of `K`; `Last`, the frame there;
     `Prefix`, the SHA-256 over the SHA-256 of each frame `1..Through` in order;
   - in A's stream: the position before the grant of `K`. That grant names its predecessor, so it
     gives the cut that the history starts from.

   The frame at `Through` can be a result, a sync, or the report of a return in which the successor
   staged `K` itself. `K` is at least 2.
2. **When it moves.** Only at the end of a checkpoint pass, together with the forgetting: one step
   under one lock. This A has read from its **own disk** C's stream up to the result of `K` (`Prefix`
   is made of those bytes, never of the frames in memory), and A's stream up to the cut: what an earlier pass
   read is not read again for it ([what a pass reads](../Checkpoints-W3-producer.md#what-a-pass-reads)). It moves only if
   - each frame that A's memory has at or below the new place, in either stream, was read in **this** pass
     with the same reference; a report of an earlier return at or below it in this or an earlier one;
   - from the fragment of `K` to its result the copy has only the frames of `K` and reports.

   Then A forgets exactly the frames at or below the two places. What lies above stays, of whatever
   slot. If a condition fails, the floor and the frames stay; the claims may go all the same.

   **From A's first answer to a returning C on, the floor stands still** until that return is
   complete. A failed return is final, so then it stands still for good.
3. **The report.** `LifetimeReport` gets one more field behind `Exclusion`: `Floor`, `Slot u64` (that is
   `K`), `Through u64`, `Last NormalRef`, `Prefix Hash`. A report with it has minor 6 of `HFSNREC`,
   and the floor stands behind the old payload in its fixed size, without a presence byte. One without it keeps
   minor 1 and its bytes. An older program answers `Unsupported` to minor 6.
   With a floor `Fragments`, `Choices` and `Results` name all frames of `Old` **above** `Through`, and
   none at or below it. `1 <= Through < VerifiedThrough`, `Last` is of this stream at `Through`.
   `VerifiedThrough` still counts from 1.
4. **What C proves.** A gives its floor in the first answer on the restart connection, behind the latch
   that ends the old launch. C reads its whole journal, also below the floor. If it does not reach
   `Through`, or its own digest up to there or the frame at `Through` differs, C stays out. Its report repeats A's floor.
   C never picks one: with a floor of its own choice a loss below it would look like retired data.
5. **What A checks.** The floor in the report equals A's, byte for byte. Above it all of part 2 holds, with A's
   stream read from the grant of `K` on. A return whose seal or report lies above
   its floor is compared whole; one below both is covered by `Prefix`. In addition:
   - A's own copy of C's stream does not end behind `VerifiedThrough`, and its last frame is one
     that C has. C may have sent a frame to the copy whose `DURABLE` A never saw. Were it
     missing on C's disk, C's next launch would write another one in its place;
   - what C once called durable (`statedDurable`) is compared as before if it lies above the floor. At or
     below it `Prefix` covers it: a return can have ended `K` itself, and then no `DURABLE` named its frames;
   - a dropped sync is kept in memory as before. It goes below a floor like any other frame.
6. **The graph.** The dependency check of part 2 runs over the frames above the floor. A
   reference that is at or below it, in one of the two streams, and whose frame is not at hand ends the graph there. Every rule that needs a
   frame to decide something still demands it: a choice its fragment and grant, a
   selection its choice and acceptance, a DECLINE of a successor its seal. A's stream may have
   checkpoint frames of its receivers in it; they belong to no slot and are passed over.
7. **What stays.** The limits of part 2 hold for what lies above the floor. The seal lists
   grants and acceptances above it only; `IssuedThrough` counts from 1. The floor gives no
   right to trim a journal: C's frames below it stay on C's disk, and are read at each return.
8. **The model.** [ReturnFloor.tla](../../../spec/tla/ReturnFloor.tla), one stream with crashes, unsaved frames, a
   damaged or shortened disk, retirement and up to four returns. An admitted C has every frame it called
   durable; the floor is a prefix of A's copy; the copy never has more than an admitted C; A's memory reaches from
   the floor on; and an undamaged C is never refused. Leaving out one rule breaks one of
   these: the digest (`NegativeDigest`), A's choice of the floor (`NegativeFloorOfC`), the copy as its source
   (`NegativeNoCopy`), its standing still (`NegativeThaw`), what C called durable (`NegativeStated`), the end of the
   copy (`NegativeCopyEnd`). To ask for the frame that C last called durable also at or below the floor refuses a healthy C (`NegativeStatedAbove`). The last rule was found by the model. Results: [AllOrigin-results.md](../../../spec/tla/AllOrigin-results.md#return-above-a-floor-2026-12-30-unpinned-tlc-development-evidence).
   A model is no evidence about the code. It has no A stream, no syncs and no checkpoint that fails half-way.
9. **Limits and decisions** (safest default, 2026-12-30):
   - C only sends its stream to A. It takes no copy of others, and B none of C's: with a session between B and C the
     restart would have to end the old launch at B too. So C's data is on two disks, C's and A's.
   - No writes of B, no takeover, one volume, as in part 2.
   - C reads its journal from the first frame at each return, so a return takes longer as the volume
     ages. The volume's own end (256 MiB of A's stream or the copy) bounds that. The digest is made in one pass;
     later looks of the same return compare the metadata of the files below the floor and read those above.
   - A step of the return interrupts a retention or checkpoint pass that has A's authority lease. A refusal would be
     final for C, and waiting for the pass can take longer than the step may.
   - Between A's latch and the end of the return A's receiver writes no checkpoint frame into A's stream: the seal must
     stay its last frame until it is installed.
   - A report above the floor can list fragments below it, of an older floor. Their slots are published.
   - A checkpoint may take a slot that the successor staged and declined, if it has A's seal: made by the sequencer of the cut,
     of its authority, in A's stream between grant and selection, with the grant unresolved, for exactly that launch.
     This holds for ordinary checkpoints. A mixed one ([Transactions part 12](../Transactions/12-a-checkpoint-while-a-runs.md)) is refused
     in an authority in which A has sealed a return, whatever C had open.
