# Cross-volume transactions, part 5: one order for ordinary and phase grants (r15 slice 4)

> **What:** how ordinary writes and the phases of a cross-volume transaction share one order of a closure.
> **When:** before you change `sequencer.Machine`, `origintxn`, the memory roles, or what reads the visible cut.
> **Sections:** items 1 to 7 are the rules (place, head and visible cut, waiting, no deadlock, half-given order, M, runs disabled); item 8 is the cut into parts 4a to 4d and slice 5, with what was decided while building.

Status: text of 2026-12-24 with the wording of its reviews (F1 to F8, C1 to C5);
parts 4a, 4b and 4c are built, switched off and used by nothing. Until 4d [W7 item 3](03-sn20-schemas-sn23-phases.md#filesystem-service-w7-addendum)
holds. Each choice is
*decided under the owner's delegation; the owner may override.*

1. **The place.** `replication/sequencer.Machine` alone gives out a closure's
   order: serial, predecessor and the one reservation, which is the mutating
   lease of its `admission.Budget`. Its holder is an ordinary slot, a closure
   barrier or, new, a *run*: a whole transaction or setup records (session,
   floor, affinity copy). `origintxn` keeps the phases, but takes its first serial
   and predecessor from the Machine, returns its last cut and the durable coverage
   of its origins, and appends through the Machine, whose ledger then has one
   stream of A for each member volume, each with its own next position, all under
   the one stream lock; a failed append in one of them stops all. Turns are the
   budget's, fair by volume and origin; that replaces the FIFO of SN23 item 4
   between runs that do not need each other. What does need an order is one run:
   all that a successor protects again, with its open transaction, is a single run
   and the Machine's first turn, and a session is one run with the affinity copies
   that it brings.
2. **Head and visible cut.** The *head* is the last protected slot. After a run it
   is above the visible cut. The next grant and a barrier name the head, never
   the visible cut. A run, queued or holding, makes `Quiescent` false, and one that has
   a grant makes `Between` false. One that has its turn but no grant can be taken back,
   except a successor's first. Until they can carry phase slots, a checkpoint, a
   snapshot cut and a transfer export refuse once this Machine has given out a run;
   none of them may leave one out. So nothing with a bounded stream is wired before
   the checkpoint can. The view plans on its visible image and accepts the head as
   `Previous` only if the verifier has proved, once for each slot, that no slot
   between them changed an image. A generation is a base plus a serial: the slot's
   own, or the `TxnViewBarrier`'s. The base is 0 for the first authority; for a
   successor it is the old base plus the highest serial that the old chain
   resolved, of any kind.
3. **What an ordinary write waits for.** In the same closure, for the holder and
   the turns before its own. A committed transaction of n participants is 6 + 3n
   slots, a refused one two. The rule that demands it, for writes of other objects
   too: "Hold the closure gate through the entire transaction" (part 1, Ordering)
   and the reservation of the
   [phase rule](03-sn20-schemas-sn23-phases.md#the-phase-rule). It is planned only on its turn, so
   never on an image that the transaction then changes. It never waits for a
   transaction in another closure, one still queued behind it, or a client. A
   barrier waits like a write, so an `fsync` waits for the whole run.
4. **No deadlock.** There is one reservation and nobody asks for a second. Before
   its first grant a run reserves room for all its slots, reissues included, in
   every stream of A, O and M that it writes, and in M's credits and the view;
   without it, it is refused and nothing was claimed. After that a holder waits only
   for O, M, open readers and cache domains, and none of them may need a grant to
   answer. So every domain of the closure first stops new dirtying and drains,
   before the transaction asks for its turn, and stays so until the run ends. On its
   turn, before the claim, each domain confirms that it has none; one that cannot
   ends the turn, and nothing was claimed. After a COMMIT no domain may refuse
   because of dirty data. A lost O or M, or a silent or refusing domain, stops the
   closure's writes, as one lost slot does today: no timeout ends a holder. Queued
   writes may only be refused.
5. **Half-given order.** A serial without an installed grant is nothing: the next
   grant takes it. An installed grant is resolved only by O's durable choice.
   - *The same authority:* a Machine that gave out any slot, a run's included, has
     no successor under its authority; only a new authority goes on.
   - *Restart of A, new authority:* order, queue and head were RAM. The successor
     starts at serial 1; its setup records and open transactions go first, and no
     ordinary grant goes out before that run has ended or, without B's word, was taken
     back ([part 6](06-one-order-joining.md), item 3). Queued writes had no effect.
     Until slice 5, `Recover` refuses a chain with kind 3 (`UNSUPPORTED`), so
     nothing may be wired before it.
   - *Poisoned Machine:* an append of either path whose outcome is uncertain, or an
     error of the phase engine itself, poisons it for both. A refusal for want of
     room and a refused message from a peer do not. No grant follows, the
     reservation stays held, a shut reader gate stays shut and the service answers
     INDETERMINATE.
6. **M.** With runs enabled M accepts another predecessor only with proof that it
   descends from the last slot M retained, in either memory role, ordinary or phase
   (from serial 1 if it has none): if M is A, the predecessor is exactly the
   Machine's head; if M is B, A sends the certificates between, each naming the one
   before. Another certificate at M's own last serial is refused, and a second grant
   for a serial that either role has seen as well. The phase role checks the same. A
   gives out no run before B has said that it knows this rule.
7. **With runs disabled, the default,** no run was ever given out, the head is the
   visible cut and every check above is today's. Proof: a fixed history gives the
   frames, events, replies and errors recorded from the commit before the change.
8. **The cut.** Runs are one switch, off by default. `Machine.allowRuns` is not
   exported and only tests call it, so no other package can set it before 4d.
   - *4a, the order:* runs, head, barriers and coverage in the Machine; the phase
     engine as a holder (`origintxn.Config.Order`); the refusals inside the Machine.
     Alone it is safe because nothing outside its tests can switch it on.
     Decided while building: all calls go from the engine to the Machine, which
     never calls back; after a step its caller calls `Advance`. `Config.Gate` stands
     for the room at O, M and the view and for the domains' word, and has no real
     implementation yet; neither has `Reserver` for A's own streams. A successor's
     first run is not refused for want of room: it waits, and nobody goes before it.
     Without B's word it may be taken back ([part 6](06-one-order-joining.md), item 3).
     A close beside a floor under way is refused, as two runs could change places.
     Several setup records become one run through `Sequencer.Together`; the service
     must use it for a session and its affinity copies.
     Cured after the review: a run without a grant is taken back by `DenyWaiting`
     and by the end of its session (`RunRequest.Session`); one of several sessions
     belongs to none. A run that is taken back is answered at once, also behind a
     stuck one, and `Gate.Leave` then ends a wait too. The room is counted in bytes
     by what the frames say (`origintxn/room.go`), not by `MaxFrame`: 2.2 MiB in
     each stream for a small rename over two volumes, 6.6 MiB for the largest. A plan that needs more is
     rejected with `ResourceLimit` before it is bound, and the Machine refuses a frame
     beyond the room.
     *Whoever builds `Reserver`* counts these bytes, with the largest frame of each
     kind and not `MaxFrame`, and answers `ErrNeverFits` for a run that is larger than
     the whole stream: a successor whose first run can never fit says so as an error
     and does not wait.
   - *4b, who reads the visible cut:* the proof of item 2 in the verifier, up to
     the claim's own predecessor, and the view's `Previous`; the refusals of
     `closure.Capture`, checkpoint and snapshot; `normalnode`
     asks `Spent()` before it lets a Machine go, remembers a yes for the life of the
     process, and builds no second Machine under that authority, after any slot and also
     when the closure was dropped (item 5); its two copies of the generation take the
     base. Needs 4a. Without a run each keeps today's result.
     Decided while building: the switch is `verify.Transactions.Runs`, off by default;
     a verifier without it answers `STALE` for a predecessor above the visible cut. The
     view asks through `logicalview.Descender`. The proof (`record.VerifyTxnUnseen`)
     lists the phases without an effect; what it does not know counts as an effect.
     Where evidence is missing or a commit is not in the view, the write keeps its place
     and each `Step` gives an error; nothing is granted, and only `DenyWaiting` answers it (4d says when). If the view moved
     between plan and candidate, the write is answered `BUSY`. `Capture` refuses any
     phase grant, also below the cut. `errSpent` holds after a poisoned Machine too, and
     it is the one new rule that acts with runs disabled: it refuses a second Machine
     also where `errHeld` and `errGone` no longer do.
     *Not in 4b:* one view that takes both ordinary candidates and transactions (4d); a
     restored view whose claims follow phase slots, and the base of a restored table of
     answers (slice 5).
   - *4c, M:* item 6 in both memory roles, and B's word that it knows it. Needs 4a.
     `memory.checkOrder` stays as it is with runs disabled.
     Decided while building: `memory.OneOrder` is one object for both roles of a node,
     set in `memory.Config.OneOrder` and by `origintxn.Memory.Share`, nil by default. It
     knows the last slot and the one that is open, and refuses a second slot beside an
     open one of either role. A gives it `Machine.Last`, which is the predecessor also in
     the middle of a run. B gets with a grant the certificates after the last
     slot that it knows, oldest first and without a gap; one too few refuses. It skips those
     that it knows already, for its answer may be lost. They may go ahead in parts
     (`Learn`); the answer names the last one that B took (`Taken`, `PartnerLearned`), so
     that one that comes twice drops nothing. A keeps them in RAM until B has them. A
     barrier is refused beside an open slot of either role; on A it names the Machine's
     last slot, on B it may be above what B knows, as today. Without B's word
     (`PartnerKnowsOrder`, for the life of its launch) a run is refused `BUSY`, and a
     successor's first one waits. A phase role that is not shared refuses a serial it has
     seen and a fork of its last slot; it knows nothing of the other M's slots and
     ignores certificates, so a B gives its word only once its roles share one order.
     *Left to 4d:* the wire: a feature bit for B's word, and the certificates beside a
     grant and ahead of one. A sends them ahead at the latest after 256 slots, so that
     neither its RAM nor one message grows without a bound while B is the M of nothing.
   - *4d, the joining* ([part 6](06-one-order-joining.md) decides the details): the exported switch, `ClaimTransactionOrder` no longer shuts
     out ordinary writes, and the engine's own serials go in the same merge; the
     simulation of mixed histories. The service names the session of each request, and
     4d says who keeps a successor's Machine from granting a write before its first run
     is submitted. A write at the head that gets an error at each `Step` (4b) is answered
     by A's own look at the holder (`normalnode`, `checkHolder`), also when nothing drains:
     `slotHolderWait` (5 s) after it first failed, plus at most a tenth, it gets `BUSY`
     through `DenyWaiting`, and what is queued behind it `UNAVAILABLE`. None of them had a
     grant. After that a new write is tried once and refused at once, until a proof
     succeeds, and `SlotWait` names the reason. With runs disabled nothing of this acts,
     and a write that waits for room waits as today. Needs 4b and 4c.
   - *Slice 5:* `Recover` reads a mixed chain, chooses its one `Baseline` and gives
     the successor's base. Until then a base below the recovered generation is
     refused.
