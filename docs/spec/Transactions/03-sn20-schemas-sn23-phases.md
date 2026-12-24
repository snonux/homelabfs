# Cross-volume transactions, part 3 of 3: SN20 byte schemas and the SN23 phase machine

> **What:** part 3 of 3 of [Cross-volume transactions](../Transactions.md),
> lines 626-961 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the byte schemas and phase rules (SN20) and the
> phase machine (SN23). **Sections:** Byte schemas and phase rules (SN20
> addendum); Phase machine (SN23 addendum); Filesystem service (W7 addendum);
> Restart, resume and takeover (W7 addendum); One order for ordinary and phase
> grants (r15 slice 4). This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Byte schemas and phase rules (SN20 addendum)

Status: specification, task SN20 (`c15`), 2026-12-13. The codec and
`VerifyTxnGraph` are implemented (SN21, `d15`), and the phase machine with its
simulator suite (SN23, `f15`, [addendum](#phase-machine-sn23-addendum)); the
rest is unimplemented. Each
choice here is *decided 2026-12-13 under the owner's delegation; the owner may
override.* The byte layouts are normal3 kinds 40–53 in
[Normal format](../Normal-format.md#transaction-kinds-40-to-54-sn20-addendum). The
codec and `VerifyTxnGraph` are SN21, the public claims SN22, the phase machine
and simulator SN23, and closure takeover and checkpoint `Decisions` SN24. The
fail-closed boundary of the previous section stays in place until those land.

### Record-to-kind map

| Logical record | Kind | Stream volume |
|---|---|---|
| `SESSION` registration, closed-session tombstone | 40 `TxnSession` (OPEN, CLOSED) | anchor |
| Session retirement floor | 41 `TxnFloor` | anchor |
| `REQUEST_CLAIM` | 42 `TxnClaim` | anchor |
| `REQUEST_BIND` | 43 `TxnBind` | anchor |
| `REQUEST_RESULT` | 44 `TxnResult` | anchor |
| Affinity manifest | 45 `TxnAffinity` | every closure member, byte-equal bodies |
| Foreign-home reference ledger | 46 `TxnHome` | object home |
| Object lifetime (link count, handle pins, holds) | 47 `TxnLifetime` | object home |
| `BEGIN` and participant anchors | 48 `TxnBegin` (COORDINATOR, PARTICIPANT) | coordinator; each other participant |
| `PREPARED` | 49 `TxnPrepared` | each participant |
| `DECISION(COMMIT or ABORT)` | 50 `TxnDecision` | coordinator |
| `INSTALL` | 51 `TxnInstall` | each participant |
| `VIEW_BARRIER` | 52 `TxnViewBarrier` | coordinator |
| `COMPLETE` | 53 `TxnComplete` | coordinator |
| Anchor retirement | 54, reserved without layout | — |

Checkpoints carry transaction evidence through `ClosureCheckpoint.Decisions`
(SN24, implemented in `internal/checkpoint/closure`), which names the selected
phase grants of every open transaction. No separate checkpoint kind is added.

### The phase rule

Each record above is one **phase grant** in one slot of the closure's single
sequencer order. It is protected only by this exact sequence of existing
normal3 frames. O is the original origin of the transaction, M=A for O != A
and M=B for O = A:

1. **P1 issue.** A builds the phase grant (`TxnSlot` header and body) in RAM in
   the next serial of the closure's chain, and sends it to O and M.
2. **P2 retain candidate.** M retains it: `MemoryAcceptance` PREPARED_ACCEPT
   (phase 1) targets the phase grant.
3. **P3 origin durable.** O syncs an `OriginFragment` that encloses the exact
   phase-grant bytes, then an `OriginChoice` COMMIT that names the grant, the
   slot and the prepared acceptance.
4. **P4 retain choice.** M retains O's choice: `MemoryAcceptance` CHOICE_ACCEPT
   (phase 2) binds O's durable prefix.
5. **P5 select.** A selects the slot: `SlotSelection` COMMIT.
6. **P6 fix result.** O syncs the `NormalResult` that binds that selection to
   the grant's fixed `Result`.
7. **P7 retain result.** M retains it (`MemoryAcceptance` RESULT_ACCEPT,
   phase 3), and A verifies the RESULT_ACCEPT.

Rules:

- The phase grant is protected only after P7. Protecting an earlier phase
  never protects a later one.
- An origin DECLINE and a NO_EFFECT selection mean that this phase grant has no
  semantic effect. It is neither a transaction ABORT nor a REJECTED result. A
  may issue the same semantic content again in a later slot.
- A reissued `TxnDecision` keeps its `Term` and `Outcome`: a term never
  proposes both values.
- A missing choice, acceptance or result never means DECLINE.
- Every phase grant of one transaction has the same O. A retry through another
  origin reaches A and continues with that O; only a crash transition changes
  who holds the graph.
- Kinds 46 and 47 are index records that A writes as owner origin (O=A, M=B).
  Kinds 40, 41 and 45 use the origin that requested them.

One closure reservation encloses each transaction. It covers the anchor's
closure from `TxnClaim`, and after the bind the bound affinity's closure. It
ends when `TxnResult` is protected. While it is held, A issues no grant of any
other operation, ordinary or phase, in that closure's chain.

| Kind | Requires protected first | Protecting it allows |
|---|---|---|
| 40 OPEN | — | claims under this session |
| 40 CLOSED | the latest floor; every claim terminal and retired | nothing: later numbers and registration retries are rejected |
| 41 | every `TxnResult` in `Terminal` | `RETIRED_ID` for numbers up to the floor |
| 42 | the OPEN session | path resolution, closure join, or a REJECTED `TxnResult` |
| 43 | the claim; the affinity version on every member | the coordinator `TxnBegin` |
| 44 REJECTED | the claim | terminal reply; end of the reservation |
| 44 COMMITTED/ABORTED | `TxnComplete` | terminal reply; end of the reservation |
| 45 | the predecessor manifests | publishing the version, once every member's copy is protected |
| 46 | the home volume's `TxnInstall` | compaction of that install; home-retirement checks |
| 47 | its `Cause` | reclaim (RECLAIMABLE only) |
| 48 COORDINATOR | the bind | participant `TxnBegin` frames |
| 48 PARTICIPANT | the coordinator `TxnBegin` | that volume's `TxnPrepared` |
| 49 | that volume's `TxnBegin` | a COMMIT decision, once every participant's prepare is protected |
| 50 | the coordinator `TxnBegin`; for COMMIT every participant's `TxnPrepared` | `TxnInstall` in every participant |
| 51 | the decision | the view barrier, once every participant's install is protected |
| 52 | every participant's install; positive evidence for every affected domain | `TxnComplete` |
| 53 | the barrier | the visibility advance, then `TxnResult` |

`TxnComplete` is protected **before** A advances the closure's visibility
generation. This keeps the normal result-before-publication rule. `TxnResult`
indexes that already protected outcome after publication. Until it is
protected, terminal replies and the next mutating grant stay gated, and
recovery repairs it from `TxnComplete`. It never turns COMMIT into ABORT.
After the bind, every terminal outcome goes through `TxnComplete`, including
ABORT: participants that never began install ABORT with no `Prepared`.

### Phase names (Gap 13)

The same words appeared in two layers. New text, codecs and code keep them
apart as follows:

| Layer | Names | Encoded in |
|---|---|---|
| Normal acceptance phase | `PREPARED_ACCEPT`=1, `CHOICE_ACCEPT`=2, `RESULT_ACCEPT`=3 | `MemoryAcceptance.Phase`; [Normal format](../Normal-format.md#order-origin-durability-and-protection) spells the values PREPARED/CHOICE/RESULT |
| Origin choice | `COMMIT`=1, `DECLINE`=2 | `OriginChoice.Choice` |
| Slot selection | `COMMIT`=1, `NO_EFFECT`=2 | `SlotSelection.Outcome` |
| Semantic transaction record | `TXN_CLAIM`, `TXN_BIND`, `TXN_BEGIN`, `TXN_PREPARED`, `TXN_DECISION`, `TXN_INSTALL`, `TXN_VIEW_BARRIER`, `TXN_COMPLETE`, `TXN_RESULT` | the kind (40–53) |
| Semantic decision value | `TXN_COMMIT`=1, `TXN_ABORT`=2 | `TxnDecision.Outcome` |
| API outcome | `REJECTED`, `PENDING`, `COMMITTED`, `ABORTED`, `INDETERMINATE`, `RETIRED_ID` | `TxnOutcome` holds only REJECTED, COMMITTED and ABORTED |

The rules:

- A bare "PREPARED" or "COMMIT" in new text names its layer.
- Go identifiers use the `Txn` prefix for semantic records and values, for
  example `TxnPrepared` and `TxnCommit`.
- The upper-case record names of the earlier sections (`BEGIN`, `PREPARED`,
  ...) mean the semantic `TXN_` records.

### Engine decision (Gap 12)

*Decided by the orchestrator on 2026-12-13 under the owner's delegation; the
owner may override.* The all-origin engine is a **new package**. The legacy v1
`internal/transactions` package is neither adapted nor changed:

- It stays a fixed-owner, ballot-based engine on v1 record kinds 16–55 in the
  v1.0 envelope (`internal/transactions/README.md:3-7,73`; kinds in
  `internal/journal/record/union.go`).
- Its tests and `mage simTransactions` keep running unchanged, as evidence for
  their original scope only.
- The previous section forbids feeding the new records through its
  common-owner ledger.

The new package defaults to `internal/origintxn` (SN23 may pick another name
under the same rule). It:

- uses the normal3 kinds 40–53 and the replication roles;
- serves the existing `fsapi.TransactionService` surface
  (`internal/fsapi/transaction_service.go:72-78`) and its outcomes;
- never imports `internal/transactions` or the v1 transaction payloads.

The v1 kinds 16–55 and the normal3 kinds 40–53 are separate number spaces in
separate envelopes.

### Anchor retirement (Gap 14)

Three statements disagreed:

- The contract above allows retiring an anchor behind a permanent tombstone.
- The legacy engine fails closed on it (`internal/transactions/README.md:106`).
- The bounded model assumes registered, unretired sessions and no retirement
  (`spec/tla/OriginTransactions-results.md:55`).

The reconciliation:

- The contract above stays the target semantics.
- No all-origin component implements anchor retirement in this layer. Kind 54
  is reserved without a layout, so the codec rejects it as an unknown kind.
- The phase machine refuses to retire an anchor. A volume that is the anchor of
  any OPEN or CLOSED session cannot retire, because a closed-session tombstone
  keeps its deduplication authority.
- A model extension that explores anchor retirement is the precondition for a
  kind 54 layout.

The bounded model also leaves session floors and closing (kinds 41 and CLOSED
40) unexplored. SN23 may implement them only with simulator cases for:

- a retry at or below the floor, which returns `RETIRED_ID` without path
  resolution;
- a claim racing a floor advance;
- a request or a registration retry after CLOSED.

The single-volume limit of public claims is lifted separately, for
cross-volume claims only, in [Public claims](../Public-claims.md#cross-volume-claims-sn20-addendum).

### Mapping to `OriginTransactions.tla`

Each semantic label of the model is one record kind. Each action is a step of
the phase rule or a non-record event:

| Model label | Record |
|---|---|
| `claim` | 42 `TxnClaim` at the anchor |
| `bind` | 43 `TxnBind`. The model fixes the affinity (`affinity \|-> Volumes`), so 45 is not explored |
| `begin` | 48 `TxnBegin`, coordinator and participant |
| `p1`, `p2` | 49 `TxnPrepared` in volumes 1 and 2 |
| `decision` | 50 `TxnDecision`; `s.choice` commit/abort is `Outcome` |
| `i1`, `i2` | 51 `TxnInstall` in volumes 1 and 2 |
| `view` | 52 `TxnViewBarrier`; `s.readers = Readers` is the `Domains` set |
| `complete` | 53 `TxnComplete` |
| `result` | 44 `TxnResult`. A denied `Resolve` is REJECTED without a bind |
| `effect` | the ordinary operation U: a kind 3 `NormalGrant`, not a transaction record |

| Model action | Records or event |
|---|---|
| `Reserve(op)` | A's closure reservation, held in RAM; visible as the unbroken `TxnSlot.Predecessor` chain |
| `Resolve` | path resolution after the protected claim. Output: the `TxnBind` body, or a REJECTED `TxnResult`. `fixedResult` is the fixed `TxnOutcome` |
| `Stage(label)` | P1: A issues the phase grant |
| `EmitPrepared` | P2: kind 5 PREPARED_ACCEPT |
| `DeliverPrepared` | transport delivery to O; no record |
| `OriginSync` | P3: kind 11 fragment and kind 4 COMMIT, synced at O |
| `EmitAcceptance` | P4: kind 5 CHOICE_ACCEPT |
| `Protect` | P5–P7: kind 6 COMMIT, kind 7 result and RESULT_ACCEPT. The model merges them into one step |
| `Cancel` | the API `Cancel`: an unstaged `TxnDecision` becomes ABORT with code 17 (`AbortRequested`) |
| `Barrier(reader)` | one `TxnDomain` entry of `TxnViewBarrier.Domains` |
| `Publish` | the visibility advance to `TxnComplete.Outcome.Generation` (control `Published`) |
| `Finish` | the reservation ends after `TxnResult` is protected |
| `EmitReply`, `DropReply`, `DeliverReply` | control `RequestReply`; no record |
| `ApplyBacking` | backing apply; no record |
| `Retry(digest)` | anchor lookup of 42 and 44. A different digest is `ID_CONFLICT` (G-T3) |
| `Observe`, `Oracle` | the external oracle only |
| `LoseMemory`, `BeginTransition`, `Report`, `Exclude`, `Materialize`, `Transfer`, `Activate` | existing kinds 10, 12, 13, 15, 17 and 18 and the RC02 controller. Decision recovery uses `TxnDecision.Adopted` (G-T7) |

The negative profiles map to rules:

| Bug | Rule that refutes it |
|---|---|
| `prepare` | G-T5: COMMIT requires every participant's protected prepare |
| `sync` | P3 before P4 |
| `self` | the `TxnSlot` `Recipient` rule |
| `result` | `Finish` requires a protected 44 |
| `visibility` | 53 is protected before publication |
| `survey`, `fence` | transition rules; no transaction kind |

Not modelled: kinds 40, 41, 45, 46, 47 and 54 (registration is implicit, the
affinity is fixed, and there are no homes, lifetimes or retirement). Terms
above the first transition are not modelled either.

### Open choices

These are decided defaults under the owner's delegation; the owner may
override them.

1. **Closure joins.** A join's `TxnAffinity` is ordered under the joined
   `NormalAuthority`. None of the RC02 triggers (SEQUENCER, PARTNER, COLD)
   installs such a join. Until SN23/SN24 define a join transition, the first
   engine admits a transaction only inside one installed closure authority. A
   request that needs a join is REJECTED with `PLACEMENT_CONFLICT` before any
   namespace effect.
2. **Phase request carriage.** No `HFSNCTL` kind carries O's phase content (for
   example `TxnPrepared` redo) to A yet. SN23 allocates it in the control
   number space; the 3.0 `Request` keeps refusing transaction documents.
3. **Anchor retirement.** Kind 54 waits for a model extension (above).

## Phase machine (SN23 addendum)

Status: implemented pre-zq3, task SN23 (`f15`), 2026-12-13, as
`internal/origintxn` with the simulator suite
`internal/replication/simtest/trace_txn_test.go`. Nothing is wired into
`normalnode` or the daemon; the fail-closed boundary above stays. The
filesystem seam is the [W7 addendum](#filesystem-service-w7-addendum).
Each choice below is *decided 2026-12-13 under the owner's delegation; the
owner may override.*

1. **Package.** The engine is `internal/origintxn`, the SN20 default. It never
   imports `internal/transactions`.
2. **Roles.** The merged R05–R07 packages (`replication/sequencer`, `origin`,
   `memory`) accept kind 3 grants only: `memory.parseGrant` refuses a fragment
   that encloses a phase grant, and the sequencer owns its serial chain. SN23
   may not change them. `origintxn` therefore has its own `Sequencer` (A),
   `Origin` (O) and `Memory` (M) for the P1–P7 exchange, using the unchanged
   kinds 4–7 and 11. An ordinary operation enters the same chain through
   `SubmitOrdinary` with a kind 3 grant that its own pipeline builds. Folding
   both into one runtime sequencer is W7.
3. **Phase request carriage (open choice 2).** A builds every phase grant
   from one path resolution (`Planner.Plan`) after the protected claim, so O
   sends no phase content. No `HFSNCTL` kind is allocated. The original
   request, a cancel and a retry are caller messages until W7 defines the
   transaction request wire; the 3.0 `Request` keeps refusing transaction
   documents.
4. **Reservation.** One holder at a time: a transaction from `TxnClaim` to its
   protected `TxnResult`, one ordinary slot, or an ordinary closure barrier
   (no slot, from its captured cut to its completion). Holders queue in the
   order A receives them.
5. **Cancel.** A cancel wins until A issues the `TxnDecision`; the decision is
   then ABORT with code 17 and no prepares. Later it is refused and the
   request waits for its outcome. A reissued decision keeps term 1 and its
   outcome.
6. **View barrier.** A asks every configured domain once all installs are
   protected and issues `TxnViewBarrier` only with positive evidence from all
   of them. Both outcomes use generation `current + 1`, and A advances the
   generation when `TxnComplete` is protected; ABORT publishes no change.
7. **Retry.** A answers a known identity from its claim index before any
   path resolution: the result, `PENDING`, or `ID_CONFLICT` for other bytes.
   The original origin and the single effect stay fixed. A request without a
   protected OPEN session reserves nothing.
8. **Not issued.** Kinds 46 and 47, closure joins (a request
   outside the installed closure or its affinity is REJECTED with
   `PLACEMENT_CONFLICT`) and anchor retirement. Terms above 1 are issued only
   by a successor for adopted transactions. Affinity is one fixed manifest version 1 over all members of the installed authority.
9. **Recovery boundary** (resume itself: the last section below).
   `origintxn.Survey` reads what one origin's durable journal proves. A durable decision whose selection is unknown is reported
   unresolved, never ABORT; adopting it is SN24
   ([Takeover](../Takeover.md#sn24-implementation-decisions)): closure takeover
   selects one verdict per transaction from the recovered cut, and a
   PREPARED but undecided transaction is aborted by the successor's own
   decision in a new term. A known memory loss refuses every later phase.

The simulator suite runs T through an origin outside R (and through A for the
owner profile) against an ordinary request through C, over 8 seeds and 3
rotations, and checks every history with `CheckConcurrentHistory` and the
whole graph with `VerifyTxnGraph`:

| Trace | Model witness |
|---|---|
| rename against chmod, both grant orders | Ordered, Permission |
| link against a write through the original name | Alias |
| rename against an ordinary closure barrier | Barrier |
| lost reply and same-ID retry through other origins; in-flight retry; other bytes | Lostreply, Retry |
| owner origin (O = A, M = B) | Owner |
| second install outstanding | Partial |
| O and M lose RAM after the reply | Crash (journal evidence only) |

| Negative | Refuted by |
|---|---|
| `prepare` | the history oracle (half a rename is visible) and G-T5 |
| `visibility` | the history oracle |
| `result` | the history oracle (a read after the reply shows no effect) |
| `sync` | the history oracle, on the view O's journal proves after O and M lose RAM |
| `self` | the `TxnSlot` recipient rule: no grant can be encoded |
| `survey`, `fence` | transition rules: the SN24 takeover simulation refutes a successor that reverses or half-applies a selected COMMIT; `fence` stays with R10/F01 |

Harness glue: the phase messages travel unchecked on the simtest bus (the R03
authorizer has no rule for them), A's logical view is a two-volume in-memory
namespace that applies the participants' redo, and an origin's journal is an
in-memory log with an explicit sync.

## Filesystem service (W7 addendum)

Status: task W7 (`r15`), 2026-12-22: `fsservice.TransactionService`
implements `fsapi.TransactionService` over `origintxn` and one reservation of
the owner RAM view (`logicalview.ReserveTransaction`). **No daemon path builds
it and no configuration key exists**; `TestNoProductionPathBuildsATransactionService`
holds that. Kind 3 grants still reject foreign-home mutations. Each choice is
*decided 2026-12-22 under the owner's delegation; the owner may override.*

1. **Roles.** The service runs on A for requests A receives (O = A, M = B). A
   request from another origin needs the request wire: its
   [control bodies](../Normal-format/02-control-async-release-transition.md#transaction-request-bodies-r15)
   exist, but nothing offers them and A refuses each ask by name.
2. **Planning.** The claimed request resolves once against the visible images
   of every member, with the redo planner and Unix policy of the ordinary
   paths. Rename needs write and search on both parents and the sticky rule;
   Link needs write and search on the destination parent and, on the source,
   ownership, read and write access, or UID 0. Each path directory needs search.
3. **Publication.** All effects are projected before any bind and become
   visible in one step at the cut of the protected `TxnComplete`, before
   `TxnResult` is issued. The view verifier checks those exact bytes in the
   `TransactionPublished` phase. Verifiers that do not know the phase refuse it.
   `replication/verify` knows it when `Config.Transactions` is set (nothing sets
   it yet). It then proves, with `record.VerifyTxnCommitted`:
   - The slots from the committed claim to `TxnComplete` are one unbroken run
     behind the last visible cut, all of this request, each with its
     RESULT_ACCEPT, under the phase rules G-T4 to G-T7 and G-T11. The session
     and the bound affinity copy are protected before the claim. No older frame
     is needed. What only older history shows (an earlier claim, a floor, the
     other affinity copies) stays with A and `VerifyTxnGraph`.
   - The view's operations are the protected redo: one for each changed home and
     for a rename's object home, by name, and none for any other home. The redo
     itself is not compared with the bound intent; only a wrong A can build two
     that differ.
   - The protected barrier held exactly the view's cache domains, and the
     caller's `Domain` check accepts the evidence of each. Without that check
     only an empty inventory publishes (G-08). Under the
     [cache domain rule](../../NFS-guest-path.md#cache-domain-rule) the domain of
     an NFS export is the front end in the daemon.

   Readers then continue, but the view's reservation stays until the protected
   `TxnResult`, for ABORT and REJECTED too: no export and no next transaction
   before that. The chain takes the view's order for good
   (`ClaimTransactionOrder`): sessions, claims and results use slots the view
   never sees, so it refuses every ordinary stage, before the first publication
   and after any, until one sequencer serves both.
4. **Barrier.** After a protected COMMIT and all installs the view admits no
   new observation, waits for the open ones, then asks each cache domain in
   turn. ABORT changes nothing visible and shuts no gate. A failed domain
   leaves the request PENDING (INSTALLING) and the view shut; a same-ID retry
   asks again.
5. **Failure.** The first journal, engine or publication failure closes the
   service for good: no further message leaves and every caller gets
   INDETERMINATE. The carrier may lose, repeat and reorder messages. A loss only
   stalls: a same-ID retry, a cancel or a repeated registration sends the newest
   message again, and a late duplicate never takes its place.
6. **Outcome positions.** Positions and the decision record carry the closure's
   slot serial as their sequence: the one order all members share.
7. **Closure gate.** The service requires a `TransactionGate`, the admission
   gate of the snapshot barrier. While it is closed, a new session or request is
   REJECTED with `AUTHORITY_UNAVAILABLE` before anything is claimed, so its
   identity stays unused. Known requests and a resumption go on. `Quiescent`
   reports that all of them have ended; a failed service never is.
8. **Session retirement.** One call advances the floor by at most 1024 numbers
   (one `TxnFloor`) and, with Close, protects the CLOSED record behind it. It
   changes nothing and answers PENDING while a covered request is open, a close
   would leave a request above the floor, or another retirement runs. While a
   floor is under way a new number below it is INDETERMINATE; once it is
   protected, and for every number of a CLOSED session, the answer is
   `RETIRED_ID`. A floor frees the requests' index entries, not their frames,
   and names the results of its own chain only: the `Baseline` binds older ones.
   CLOSED sessions count against the session limit for good, over restarts too,
   because every successor protects their records again. A restart with a higher
   limit admits new ones; forgetting tombstones needs a checkpoint.
9. **Empty history.** The constructor of a new chain asks the log itself
   (`TransactionLog.Empty`) and refuses one with any frame or one it cannot read;
   `ResumeTransactionService` serves the others. The caller still asserts what
   the service cannot see (`FreshHistory`): no other log of this authority and
   no other writer.
10. **Not done yet.** Before anything is wired, `TransactionGate` must be the
   closure gate of the snapshot barrier (`normalnode/snapshot_gate.go`); only a
   test gate implements it today. Ordinary operations on the same chain, shared
   locks and handles at a foreign home, and reclaim: a replaced object without
   other names stays in the image as an orphan. The view keeps every published
   version until it is retired, so `Limits.Versions` bounds the transactions.

## Restart, resume and takeover (W7 addendum)

Status: task W7 (`r15`), 2026-12-22: `origintxn.Recover` and `NewSuccessor`,
`fsservice.RecoverTransactions` and `ResumeTransactionService`. A restart of A
and a takeover by another node are the same procedure. Nothing is wired. Each
choice is *decided 2026-12-22 under the owner's delegation; the owner may
override.*

1. **No second journal, no new record.** The evidence is the origin streams:
   fragment (it encloses the exact grant), choice and result. A's selections and
   M's acceptances are RAM and are not needed: a selected slot has a durable
   choice, so with the journal of every admitted origin the chosen slots are
   complete exactly when they have no gap.
2. **A new chain, not a continued one.** A slot names one authority, and a graph
   accepts a phase only behind fully protected parents. The successor therefore
   issues each unfinished record again in its own chain at serial 1, with the
   claimed identity, operation, bound plan, prepared redo and decided outcome
   unchanged, in a term above every term seen. It is the origin of these records
   itself, so resumption waits for no third node.
3. **All authorities are read.** A successor that dies while it protects records
   again leaves a chain that shows "bound, no decision" where an older chain
   holds a durable COMMIT. `Recover` folds the verdicts of
   [SN24](../Takeover/10-v1-controller-and-validation.md) over every authority,
   oldest first. The control root supplies their list: a journal cannot show
   that a journal is missing.
4. **History binding.** The `Baseline` of a successor's chain is the hash of the
   previous baseline, the previous authority and each of its resolved slots with
   the outcome. The next recovery computes it again. Evidence that was lost,
   rolled back or added since is a contradiction and quarantines the closure.
5. **Successor authority.** The same closure and members, a later registry
   revision, no lower manifest version, and a higher epoch on every member.
6. **The memory holder's copy** (`Memory.Seal`), one per authority and origin.
   It is asked for even if the journal is readable: a journal that lost its end
   reads like a shorter one, and an answered COMMIT would become an ABORT. A
   holder that cannot be asked is not gone, so recovery waits. Only a launch that
   is positively ended, or a holder that reports its RAM lost, is listed in
   `Gone`; its origins' journals are then taken at the caller's word. A copy
   names the launch that sealed it. A launch that is not A or B of the authority,
   such as a holder that restarted with empty RAM, has nothing to seal
   (`ErrLost`), and its copy does not count. A copy without the choice of a known
   result is not whole and is refused: M accepts a choice before its result
   exists. A result
   without its choice, or a choice without its fragment, is a visible hole and
   waits as well, unless the copy fills it.
7. **A lost journal.** The copy replaces it. The caller vouches that the
   node is excluded and that the holder kept everything since the authority was
   installed. These frames may exist in RAM only, so `RecoverTransactions` hands
   them to a required `Retain` hook before anything is served, completed with
   each choice that only the journal had: the new baseline includes those too, so
   the kept copies alone give the same history. A disk that
   returns with a choice its holder never accepted does not match the baseline:
   it must rejoin, never supply evidence.
8. **Waiting and quarantine.** Missing evidence decides nothing
   (`UNAVAILABLE`). Conflicting evidence is `STALE` and quarantines. A chain with
   kind 46, kind 47 or an ordinary kind 3 grant is refused (`UNSUPPORTED`).
   Floors and tombstones hold from the successor's first moment, and it issues
   each of them again.
9. **Reads.** The successor's view starts at the first baseline with every
   finished commit replayed. A COMMIT without a result may already have been
   read, so the view admits no reader from the constructor's return until the
   effect is published again. The visibility generation never goes back. An
   adopted transaction, an ABORT too, holds the view's reservation until its
   result is protected again, and the successor's view refuses ordinary stages.
   A view with the permanent ledger (`Limits.Ledger`) refuses an ID it knows; the
   replayed images have no receipt of the open request, so its COMMIT passes and
   takes its place in the ledger again. A ledger that is smaller than before can
   be full then: the constructor fails, and a new recovery needs a larger one.
10. **Receipts.** The result, positions and decision of a finished request name
   the authority that protected them, so its answer is the same after every
   restart.
11. **One start.** A recovered history starts one service, and
    `ResumeTransactionService` refuses a log that already holds a frame of the
    successor's authority (`TransactionLog.Holds`): a second service would not
    know what the first one answered. After a failure the way on is a new
    recovery for a new authority.
12. **Limits.** Recovery replays the whole history from the first baseline; a
    checkpoint of it is not implemented. The history before the last authority
    is on the disks of its origins only, unless `Retain` kept a copy: if the only
    disk is lost after a restart, recovery answers `UNAVAILABLE` for good. The
    caller wires what this code only states: the journals are complete and
    synced, their writers are sealed or fenced, `Gone` is true, a launch builds
    one memory holder for an authority and never a second, the images are
    those of the first baseline, and the list of authorities is complete.

## One order for ordinary and phase grants (r15 slice 4)

Status: text of 2026-12-24, **not implemented**; until then W7 item 3 holds. Each
choice is *decided under the owner's delegation; the owner may override.*

1. **The place.** `replication/sequencer.Machine` alone gives out a closure's
   order: serial, predecessor and the one reservation, which is the mutating
   lease of its `admission.Budget`. Its holder is an ordinary slot, a closure
   barrier or, new, a *run*: a whole transaction or one setup record (session,
   floor, affinity copy). `origintxn` keeps the phases, but takes its first serial
   and predecessor from the Machine, returns its last cut and the durable coverage
   of its origins, and appends through the Machine's `Ledger`. Turns are the
   budget's, fair by origin; that replaces the FIFO of SN23 item 4.
2. **Head and visible cut.** The *head* is the last protected slot. After a run it
   is above the visible cut. The next grant and a barrier name the head, never
   the visible cut. The view plans on its visible image and accepts the head as
   `Previous` only if the verifier has proved, once for each slot, that no slot
   between them changed an image. A generation is the recovered one plus a serial:
   the slot's own, or the `TxnViewBarrier`'s. So it only grows, over both kinds.
3. **What an ordinary write waits for.** In the same closure, for the holder and
   the turns before its own. A committed transaction of n participants is 6 + 3n
   slots, a refused one two. The rule that demands it, for writes of other objects
   too: "Hold the closure gate through the entire transaction" (part 1, Ordering)
   and the reservation of the phase rule above. It is planned only on its turn, so
   never on an image that the transaction then changes. It never waits for a
   transaction in another closure, one still queued behind it, or a client.
4. **No deadlock.** There is one reservation and nobody asks for a second. A
   holder waits only for O, M, open readers and cache domains, and none of them
   may need a grant to answer. So the drain of old dirty writes ends before the
   transaction asks for its turn, and a domain that still has any refuses. A lost
   O or M, or a silent or refusing domain, stops the closure's writes, as one lost
   slot does today: no timeout ends a holder. Queued writes may only be refused.
5. **Half-given order.** A serial without an installed grant is nothing: the next
   grant takes it. An installed grant is resolved only by O's durable choice.
   - *Restart of A, new authority:* order, queue and head were RAM. The successor
     starts at serial 1; its setup records and open transactions go first, and no
     ordinary grant goes out before `Resuming` is false. Queued writes had no effect.
     Until slice 5, `Recover` refuses a chain with kind 3 (`UNSUPPORTED`), so
     nothing may be wired before it.
   - *Poisoned Machine:* a failed append of either path, or an error of the
     phase engine, poisons it for both. No grant follows, the reservation stays
     held, a shut reader gate stays shut and the service answers INDETERMINATE.
6. **M.** `memory.checkOrder` wants the predecessor to be a slot that M itself
   retained. After a run, or after a slot with the other M, it is not. With runs
   enabled M requires A's certificate at exactly serial - 1, not below its own
   last slot; that it is the true one is then proved by the graph, not by M.
7. **Without a transaction** no run was ever given out, the head is the visible
   cut and every check above is today's. Proof owed: a fixed seeded history gives
   the same frames as before the change, with no more allocations per write.
