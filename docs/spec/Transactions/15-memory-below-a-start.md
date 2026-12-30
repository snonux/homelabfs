# Cross-volume transactions, part 15: the memory below an agreed start (r15 slice 6f)

> **What:** what A's view, its frames and the memory roles of A and B forget once all nodes agree on a start.
> **When:** before changing `normalnode/run_retire.go`, `CatchUp.holds` or what makes a start due.

Status: 2026-12-30. Items 1 to 5 are built, off by default: no daemon sets `runs`.
[Part 12](12-a-checkpoint-while-a-runs.md), items 15 to 17, has what this rests on.

1. **Why.** A's view keeps a claim for each write and a version for each write and transaction. It has room for few, and then
   takes no write any more (`NO_SPACE`). Without transactions a published checkpoint lets them go
   ([Core-client-retirement](../../design/Core-client-retirement.md)). With them A publishes none, so an agreed start takes its place.

2. **What the view gives up** (`CatchUp.retireBelow`, at A, once for each agreed start of the authority that runs in each round of the catch-up). All claims up to the start's cut K and the versions
   before the one that the view had at K, or nothing. K may be a slot without an effect; then the version is the newest one before it.
   All of this holds, or it is tried again after a second:
   - A noted that all agree, and reads the start whole from its own disk right before.
   - The files at K are those of the start, apart from the receipts, whose epochs may differ (part 12, item 9). The start names the operation of
     each claim that took effect.
   - A's answers table has the whole answer of each slot, and A's memory role has let each slot of another origin go. A's own writes go too:
     every node has them in the start, which is more than B's memory.
   - Nobody took the closure from A. The turn runs under A's stream lock and with A's right.

   The operations stay in the view's ledger, so a repeated request is refused as before. A's frames below that version go too, but for the certificate of a slot directly before a phase slot: the check of each later transaction reads the one before its session's. A reader or an origin that
   asks for an older slot gets what the answers table has.

3. **A difference ends it.** If the start has other files than the view, or lacks an operation that took effect, clients read something else than a recovery
   would find. Then A gives nothing up and makes no more starts under this authority, and reports it at each step. So no trim goes beyond this start,
   on which all agree already. A new round of the catch-up looks again, and finds the same.

4. **The memory roles and the trim.** A role lets a slot go once this node's own copy has its frames. A trim may take
   those first, and then the copy could never prove them: for that reason a trim and the retirement exclude each other without starts. Below an agreed start a frame
   that a trim took counts as held (`beyondStart`), at A and at B, also if the trim took only a part of the slot. What it was cannot be compared any more, and the agreed start decides there.
   A frame that is still there is read as before, so another one at its place is an error, and the frame at the cut always stays.

5. **When a start is due.** Also when half of the view's claims or versions are taken and something was published behind the last start, however
   little A's stream grew. A full view says "not yet" (`UNAVAILABLE`) and not `NO_SPACE`, to a write and to a transaction, while a start may still come. It says `NO_SPACE`
   once the last step failed: a node has not answered for a minute, frames are missing, the start cannot be read, or something kept the claims for a minute. Any other error of the turn says it at once; damage to the frames of a later slot is only reported.
   Each start writes the images anew where they changed, so a view with room for few claims makes many. A daemon's 64 give one for each 32 writes.

6. **What still grows.** The view's ledger of operations and the answers table, one small entry for each slot, as without transactions; and the certificates kept by item 2. The phase frames in
   A's engine and in B's phase role: B takes 64 MiB of them under one authority and then no transaction any more. B's receipts of A's own writes: 4096, and then B's role fills.
   The next step.
