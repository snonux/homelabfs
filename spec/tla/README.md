# Fixed-owner replication model

This is the `fq3` bounded normal-mode model of
[Replication-protocol.md](../../docs/spec/Replication-protocol.md), with the
successful-return contract from [Durability.md](../../docs/spec/Durability.md).
It models one volume and three fixed roles: owner A, synchronous partner B,
asynchronous replica C. It is neither HomelabFS implementation evidence nor a
proof for arbitrary bounds. No lab, SSH, FUSE or VM operation is involved.

Run from the repository root with Java and Mage installed:

```sh
mage tla
mage tlaNegative
```

The runner executes real exhaustive TLC checks sequentially, checks the process
exit status, and leaves logs/metadata below `.cache/tla/`. Each checker uses one
worker and a 2 GiB maximum JVM heap. It does not turn a timeout into success.
The initial safety and partner-restart liveness runs used 512 MiB; TLC warned
that the latter's complete temporal graph was low on memory. The runner's 2 GiB
cap addresses that measured limitation, with one checker at a time.
`-lncheck final` runs temporal cycle checking on the completed graph, avoiding
repeated cycle checks on partially explored graphs; it does not disable liveness.
Negative checks succeed only when TLC reports the expected `Safety` invariant
violation and exit code 12; normal checks require exit code zero. A negative
counterexample is an intentional model mutation, not a defect found in the
written protocol.

`tla2tools.jar` version 1.8.0 comes from the
[official tagged GitHub release](https://github.com/tlaplus/tlaplus/releases/tag/v1.8.0).
The runner checks SHA-256
`fc6878c603f0fdc18b9fe3e5bf51860cb90ab5b1154e3c371660c036d6bdd63e`
on both downloads and cache hits. Its bytes also match the release's published
SHA-1 `bdfd4b754eee174f0bcdeaaffb96fa4d04bfbda8` (checked when pinning).
The cache, jar, logs and checker state are gitignored. A mismatching existing
jar fails closed for inspection; the runner never silently executes it.

## Recorded verification

Local checks on 28–29 October 2026 completed with no reported errors, zero queued
states and Java exit status zero for each positive profile:

| Configuration | Generated states | Distinct states | Depth | Checked properties |
| --- | ---: | ---: | ---: | --- |
| `Safety` | 29,327,420 | 2,970,447 | 52 | `Safety`, both fault budgets |
| `Liveness` | 6,558,693 (resumed) | 992,091 | 52 | `Safety`, `AsyncCatchup`, `Completion` |
| `LivenessOwner` | 7,074,239 | 631,009 | 45 | `Safety`, `AsyncCatchup`, `Completion` |
| `Ordered` | 3,165,837,794 | 186,525,073 | 77 | `Safety`, two operations |

These are completed per-profile runs, not a claim that one uninterrupted
`mage tla` invocation passed. Safety used 512 MiB; the other positive completions
used 2 GiB, one CPU/worker and final-only temporal checking. Safety's `Init`,
`Next`, invariant and configuration were unchanged by the later liveness-only
fairness refinement. The partner-restart liveness check used supported TLC
checkpoint recovery, restoring 483,225 examined states and 79,438 queued states;
its generated count above covers resumed work. Both temporal branches completed
in 22 min 49 s. Ordered completed in 8 h 58 min.

The retained successful logs are `Safety-3364523667/output.log`,
`live-b-clean-20261029-1958.log`, `live-owner-2048.log` and `ordered-2048.log`,
all below `.cache/tla/`. The latter three have explicit `.exit` files containing
zero. Early temporal attempts ran out of heap or were interrupted and are not
passes. One earlier recovered B run printed full success output but its outer
tool status was an unexplained 143; the unchanged copied-checkpoint recheck above
supplies the clean Java exit receipt without treating that anomaly as resolved.

TLC uses finite fingerprints, so exhaustive exploration is conditional on no
distinct states colliding. Ordered reported collision-probability estimates of
`.030` (calculated optimistic) and `.0012` (based on actual fingerprints); these
are verification limits, not a collision-free mathematical proof. The other
profiles' estimates are retained in their logs.

`mage tlaNegative` completed all three expected `Safety` violations with TLC exit
12: gap acknowledgment (38 distinct states), stale incarnation (409), and double
application (2,745). The runner returned success only after checking those
expected failures. Tagged Mage compilation, `go vet` and `errcheck` also passed.

## State and checked contracts

Each operation has a fixed identity and immutable intent. Its three owner-stream
positions are MUTATION, COMMIT, ORDINARY_RESULT. SESSION/REQUEST_CLAIM and their
protected immutable association are assumed installed before this suffix.
Commit's reporter ACCEPT is a separate typed control message, with its own
partner incarnation; it does not allocate an owner-stream position. Full reporter
stream segmentation and graph transfer are abstracted by that message and the
complete evidence embedded in the later result.

`tail` and `durable` separate A's complete local append and sync. B/C retain sets
of complete exact frames: receiving position n+1 first cannot advance `R` over n.
B's durable prefix and durable acceptance set are independent of received state;
ACCEPT can precede A sync and B sync. Chosen state requires A's covering sync and
a current-incarnation ACCEPT; a plain prefix receipt cannot choose COMMIT.
ORDINARY_RESULT is appended after choosing and needs its own durable/receipt cut
before reply. `decided` and `applied` remain distinct ordered operation prefixes.

The network has one bounded slot per A-to-B and A-to-C data channel, plus a
separate B-to-A control slot. Send chooses any existing frame, including later
positions first. Delivery keeps the slot available for duplicate delivery; drop
removes it; the journal remains the retry source. Thus loss, duplication and
reordering can recur arbitrarily, without an unbounded message queue. This is a
small transport abstraction, not a connection/credit implementation.
New sends are limited to three positions beyond the receiver's contiguous cut,
an explicit bounded out-of-order window. Earlier positions may always be resent.

B restart discards volatile frames and ACCEPTs, keeps its verified durable
coverage, increments its incarnation, clears A's learned current receipts and
closes readiness. A retained in-flight old control message remains in the graph.
Those gate/receipt changes at A happen in the same model step as B's RAM loss:
this is a synchronously observed restart abstraction, not a remote crash detector.
Reconciliation restores A's durable prefix before readiness; old control messages
cannot count as fresh receipts. Same-term exact historical bytes can be resent.
Owner crash loses its unsynced tail and current collected receipts; restart keeps
the same owner, authority and intact disk. Already durable operation identities
and deterministic exact candidates are never replaced with opposite outcomes.

`decided`, `applied` and `effects` survive modeled daemon/B RAM restarts as an
abstraction of reconstructing the same selected history and idempotent semantic
effects. This does not prove that volatile decision/apply metadata survives a
real restart, that payloads/checkpoints are durable, or that a physical storage
crash is safe. At A, fresh partner acceptance is required before newly appending
a result or applying; passive apply requires the complete result prefix restored
in current retained bytes. Physical storage loss and checkpoint reconstruction
are excluded from these restart transitions.

`chosen` and `replyWitness` are monotone external-oracle history. Reply witnesses
capture the actual local durable cut, B retained cut and exact acceptance,
result receipt and authority at the reply transition. Later legitimate RAM loss
does not retrospectively invalidate a previously protected reply. These ghost
variables do not grant a new acceptance, reply, or data-transfer right.
The reply-time physical B-retention witness is conditional on the observed-restart
abstraction above. A real authenticated receipt is historical retention evidence;
it cannot instantly reveal a later remote RAM loss.

`Safety` checks:

- Every partner ACCEPT covers the complete contiguous COMMIT prefix.
- Fresh learned ACCEPT/receipt state is backed by current partner retention.
- Every historical successful reply had authority, a durable local result prefix,
  B's retained result prefix and actual acceptance of its COMMIT.
- Decisions and complete ordered apply are restricted to chosen operations.
- Per-node observable semantic effect counts equal one for applied IDs and zero
  for all others, even after duplicate delivery and exact-ID apply retries.

Apply is an atomic exact-ID redo/cache-barrier transition. The conservative
profile waits for owner apply before success. Repeated apply cannot increment
the semantic effect count. This verifies the abstract dedup guard, not a real
journal/checkpoint dedup implementation or arbitrary syscall retry identity.
Retries at/below the applied prefix are semantic no-ops; actual payload byte
values, exact redo implementations and checkpoint reconstruction are not modeled.

## Bounds and fairness

`Safety.cfg` allows one operation (three owner frames), one B RAM-loss restart,
and one owner crash/restart, in either order and at any enabled phase. Fault
budgets are maxima, not obligations: zero faults and every shorter execution are
included. `Ordered.cfg` raises the bound to two operations (six frames), with
no crashes, to check inter-operation ordering. There are no state constraints,
depth cutoffs or simulation-only passes.

`Liveness.cfg` permits one B RAM-loss restart and keeps A running.
`LivenessOwner.cfg` permits one owner crash/restart and keeps B's incarnation
stable. Each has one operation and checks both liveness properties. Splitting
these two fault probes bounds the temporal graph; combined-fault liveness is not
claimed. Both faults together remain in the safety configuration.

Liveness uses the same safety transition system with explicitly fair workers and
delivery. `AsyncCatchup` requires every chosen operation eventually be applied on
C; `Completion` requires every locally durable candidate eventually receive its
protected successful reply. This is stronger than receipt-only catch-up.
Both are conditional on:

- Fixed authorized owner/pair and intact owner durable storage/history.
- Finite admitted load, with complete redo/dependency bytes retained forever in
  this bounded model; no GC, capacity exhaustion or storage errors.
- Finite faults and eventual running owner/reconciled partner.
- Weak fairness of enabled local sync, acceptance, choose, result, apply, reply,
  restart/reconciliation and channel-clearing workers.
- Fair transmission opportunities: on each channel, a persistently missing next
  frame must recur in its wire slot; a pending ACCEPT or current prefix receipt
  must likewise recur in the current-incarnation control slot. These predicates
  refer to queued messages, never eventual receipt, reply, choose or apply.
- Strong fairness of delivering the **next missing contiguous frame**, each
  operation's ACCEPT and current prefix receipts. A frame may be lost arbitrarily
  often, but recurrent delivery opportunities cannot starve it forever. Later
  frame reordering and duplicate traffic remain allowed.
- Functioning complete apply/cache barriers, abstracted by enabled apply actions.

No fairness is placed on admission, and neither property requires all possible
operations to be admitted. Reachable successful/chosen executions also exist;
the negative controls exercise the same graph rather than an empty workload.
Without these liveness assumptions the safety checks still allow indefinitely
lost messages, blocked workers and unavailable peers. No finite latency or loss
window is established.

The finite stream and finite fault budgets eventually stabilize the desired next
frame/incarnation whenever progress is blocked. Weak fairness of slot clearing
and recurrent queuing then supply infinitely recurring delivery opportunities;
strong fairness of delivery forces actual retention. Repeating this argument
advances the finite contiguous prefix. The same argument carries pending ACCEPTs
and receipts. Fair workers then choose, append results and apply. This explicit
queue-opportunity formulation avoids TLC's expensive branching over separate
strong-fair send actions while preserving the missing-prefix retry obligation.

## Negative schedules and explicit limits

`NegativeGap.cfg` incorrectly accepts a COMMIT received across a gap.
`NegativeSession.cfg` incorrectly permits old-incarnation control messages after
restart/reconciliation. `NegativeDedup.cfg` incorrectly increments an already
applied operation's semantic effect count. TLC must reject all three. Their logs
preserve the concrete schedules for inspection.

The protocol document lists obligations wider than this baseline. In particular,
this model **does not establish**:

- Delayed or unobserved B restart, an ACK sent before RAM loss but processed
  afterward, or RAM loss between receipt and client reply. A is informed of B's
  restart atomically here; no physical failure detector or instantaneous remote
  retention guarantee is proved.
- Higher-term promises, accept-versus-promise races, majority recovery selection,
  positive fencing, owner storage loss, or safe ownership/partner changes. The
  fixed owner may restart, but no alternate owner is activated. The `gq3` takeover
  model below checks a bounded subset separately; wider protocol obligations
  and policy/physical-fence validation remain open.
- Loss-free recovery after owner-storage loss plus B volatile-tail loss. Such
  storage loss is excluded from liveness, not turned into successful recovery.
- Transactions, cross-volume visibility, immutable cross-group anchors/bindings,
  session floors/retirement, conflicting canonical requests, path resolution or
  complete syscall retry semantics. Unique fixed IDs/intents are the baseline.
- Real hash/codec validation, missing external graph/payload dependencies, partial
  frames/torn disk tails, mutable sender buffers, reporter-prefix holes, segment
  boundaries or actual authenticated session handshakes. A frame/control record
  denotes complete immutable verified bytes and required evidence.
- GC/checkpoint/snapshot/transfer pin correctness, offline replica reassignment,
  C durable coverage or progress-record persistence. Source history is retained
  throughout, so restart cannot erase the async obligation; no memory receipt
  authorizes deletion in this model.
- Partial namespace apply, read-cut races, cached aliases, mmap, permissions,
  invalidation failure or runtime cache/fence enforcement. Apply/barriers are
  atomic abstract actions and the initial owner/profile are already authorized.

Consequently the larger negative schedules in Replication-protocol remain runtime
and future model obligations. Passing this single-volume normal model cannot
close the takeover, transaction, storage or kernel capability gates.

## Bounded ownership transfer model

`Takeover.tla` is the `gq3` single-volume ordinary-operation model of
[Takeover.md](../../docs/spec/Takeover.md). It is separate from `Replication.tla`:
the fixed-owner model and its recorded nine-hour Ordered check are unchanged.
Run only the takeover profiles with:

```sh
mage tlaTakeover
mage tlaTakeoverNegative
mage tlaTakeoverCoverage
```

The takeover runner uses one checker at a time, one CPU/worker and a 512 MiB
maximum heap. The original replication targets retain their 2 GiB cap. There are
no state constraints, depth cutoffs, symmetry reductions or simulation-only
passes. Fault bounds are maxima; every shorter and fault-free schedule remains
in the state graph. Every positive check requires Java exit zero. Deliberate
protocol mutations require `Safety` violation and exit 12. Coverage controls
instead require `WitnessAbsent` violation and exit 12; an unrelated safety
failure cannot satisfy a coverage control.

The finite scope is one already discovered independent closure member, fixed
admitted membership A/B/C, one immutable old candidate and one successor
mutation. A initially owns the volume; B is its synchronous partner; C starts
without the old bundle and may become owner only through the same B/C recovery
barrier. Either B or C may be selected as successor, with the other as partner.
There is at most one B RAM-loss restart before activation and one controller
crash/restart. The controller crash can occur before allocation or after any
durable step, including activation. An incarnation mismatch abandons the old
allocation and requires a higher allocated epoch, repeated promises and a new
attestation binding. Two epochs suffice for this one-restart bound. The selected
old outcome survives controller restart and abandoned attempts.

Each candidate denotes a complete verified immutable redo/result/dependency
bundle. Old proposals may be delivered repeatedly, after arbitrary delay,
after B restarts and after promises. A proposal accepted before B's promise is
captured and persisted by that promise; one arriving afterward is rejected.
Promise floors survive every modeled restart. An emitted ACK remains deliverable
after B loses RAM, and A is **not** atomically notified of that loss. Its durable
local bundle protects any historical successful completion; this model does not
prove instantaneous knowledge of remote retention or fresh sessions after an
unobserved crash. An empty restarted B has unknown continuity and cannot prove
absence. Explicit recovery of complete closed A history can restore continuity;
an unreachable intact A is distinct from permanent loss of its storage.

The **native-vm-stop-v1 assumption** is explicit: an authorized external broker
controls all launches of the enrolled native cache domain, persists inhibition
before signaling a graceful stop, positively observes the exact launch's exit
and attests continuing inhibition for the allocated attempt. `GracefulStop` is
disabled while the guest is paused or management is unreachable. The old cache
domain survives daemon gating, coordination/data partitions and arbitrarily long
pauses; no lease expiry, timestamp, timeout or UUID revokes it. No action resumes
an inhibited old launch. A fresh former-owner return remains recovery-only and
cannot reclaim ownership, including after passive catch-up. This is an assumed
broker contract, not proof that bhyve, launch guards or kernel caches implement it.

Selection follows B/C durable promises and a verified fence. It adopts actual
complete history or proves absence from a continuous captured tail. Recovery
only reads immutable durable owner history after `ReturnFormerOwner` establishes
a fresh recovery-only launch. `old.running` always refers to the revoked old
launch/cache domain; return cannot set it true. `ownerReachable` is source
availability, not evidence that a stopped old guest can answer SSH or resume its
cached workload. Before voluntarily stopping a
source, its unique proposed bundle must be durable on A or B. Selected bytes,
results and dependencies become durable on **both** prospective nodes in
`ProtectPair`; `pairDurable` abstracts that complete two-node transfer/persistence
barrier. It is not a per-frame transport or reporter-graph proof. C's lag is
represented by the missing pair barrier until this step; owner labels B/C share
the same pair, selection and publication rules.

Configuration install, apply/view freshness and activation authorization are
separate steps. A controller crash preserves their durable evidence and gates
further controller work until restart. A successor read observes the selected
cut; a successor mutation abstracts the already specified owner-durable plus
partner-retained ordinary commit and view barrier. Old cached reads bypass the
daemon admission flag and are checked independently. The safety invariant checks
activation exclusion, stale reads/epochs, preservation of acknowledged and
retained accepted values, pair readiness and no failback. The temporal safety
property `DurableStateNeverRegresses` checks monotonic promises/epochs, immutable
selection and persistent stop/inhibition/acknowledgement facts across every step.

`DeclaredGap` requires permanent A storage loss **and** loss of B's accepted RAM
tail before persistence. A timeout or reachability change cannot set it. Even
this gap does not permit an older automatic selection: incomplete evidence
leaves selection and activation blocked. Explicit authorized LOSS_RECOVERY into
a new generation is outside the model. Old excluded owner-only candidates stay
quarantined rather than being imported by continuity restoration.

Liveness profiles check eventual activation and passive former-owner catch-up.
They retain the same transition system and assume eventual stable coordination,
management and source access with an unpaused stoppable target; finite faults;
intact A durable storage; and weak fairness of concrete enabled allocation,
restart, promise, fence, owner-sync, recovery, install, apply and catch-up workers.
They assume neither eventual activation nor a successful selected outcome.
Safety profiles make no fairness or eventual-availability assumption. There is
no liveness claim for permanent source loss, a permanently paused VM or missing
management. Fault+environment liveness together remains outside the separate
temporal profiles; combined schedules are checked for safety.

### Takeover verification and counterexamples

On 29 October 2026, local exhaustive checks completed with zero queued states,
no reported errors and explicit Java exit zero for every positive profile:

| Profile | Generated | Distinct | Depth | Fault scope |
| --- | ---: | ---: | ---: | --- |
| `TakeoverPreflight` | 4,458 | 1,081 | 22 | One epoch, no faults |
| `TakeoverFaults` | 211,048 | 41,247 | 29 | Two epochs, controller crash, B RAM loss, A storage loss |
| `TakeoverEnvironment` | 1,222,405 | 63,264 | 25 | Controller crash; all coordination/source/management/pause combinations |
| `TakeoverCombined` | 15,157,649 | 744,528 | 30 | All bounded faults and environment changes together |
| `TakeoverLiveness` | 113,996 | 23,946 | 28 | Two epochs, controller crash and B RAM loss; intact A |
| `TakeoverLivenessEnvironment` | 400,061 | 21,088 | 23 | Arbitrary environment changes followed by stable availability |

All runs used 512 MiB maximum heap, one CPU/worker and final-only temporal
checking; the combined safety graph completed in 101 seconds. The checked
`Takeover.tla` SHA-256 is
`86f634a164e01a7fd4dde968aed552e21af6f7082cb837cb617db048d25d2002`.
The evidence directories below `.cache/tla/` contain `output.log`,
`java.exit`, exact source/config copies, SHA-256 hashes and command arguments:
`TakeoverPreflight-_qsp9ahn`, `TakeoverFaults-pzspk3vn`,
`TakeoverEnvironment-s93kxpxz`, `TakeoverCombined-qmr2vzhp`,
`TakeoverLiveness-6736dtg9` and
`TakeoverLivenessEnvironment-ygqxta18`.

All three protocol mutations produced the required `Safety` counterexample and
exit 12: `TakeoverNegativeFence` allows publication without positive VM exclusion
(double activation), `TakeoverNegativeEpoch` accepts an old proposal after a
promise/restart, and `TakeoverNegativeAbsence` treats a restarted empty tail as
absence (discards acknowledged old history). Their evidence directories are
`TakeoverNegativeFence-1vp2mdo3`, `TakeoverNegativeEpoch-moj5itl7` and
`TakeoverNegativeAbsence-565oplsf`. These are intentional mutations, not defects
discovered in the approved written protocol.

Four additional coverage profiles refuted `WitnessAbsent` while `Safety` held:

- `TakeoverWitnessSync`: actual old successful reply, B RAM loss, adoption of that
  old committed bundle, B promotion, successor write/read and former-owner catch-up.
- `TakeoverWitnessAsync`: actual old successful reply, adoption of that bundle,
  lagging C promotion through the durable pair barrier, successor write/read and
  former-owner catch-up.
- `TakeoverWitnessGap`: successful old reply precedes B volatile-tail loss and
  permanent A storage loss; even with fence and promises complete, no source or
  continuity exists and selection remains blocked.
- `TakeoverWitnessIntactWait`: successful old reply precedes B volatile-tail loss;
  A's durable storage survives but its recovery source is unreachable, so a
  complete fence/quorum still cannot authorize stale selection.

The four concrete traces are retained in `TakeoverWitnessSync-wjmqxxp4`,
`TakeoverWitnessAsync-wbusi78b`, `TakeoverWitnessGap-0wfrebhn` and
`TakeoverWitnessIntactWait-4q8f1qis`. They establish reachability of useful and
deliberately unavailable schedules; their truncated searches are not exhaustive
positive safety passes.

An earlier liveness run found a missing model action: after B restarted empty,
the model could not reconcile even a fully available, closed, intact A history.
`RecoverFromOwner` now models the equivalent-complete-history recovery already
required by the protocol. The original temporal counterexample is preserved in
`TakeoverLiveness-ftosyblc`; it was model undercoverage, not a written-protocol
defect, and is not counted as a pass.

Tagged Mage compilation (`go test -p 1 -tags mage -run '^$' .`), tagged `go vet`
and `errcheck`, `mage -l`, `mage tlaTakeoverNegative` and
`mage tlaTakeoverCoverage` also passed. Their logs and explicit exit receipts
are in `.cache/tla/takeover-mage-checks-doi4y1cb/`. Positive verification above
consists of the completed individual profiles; it does not claim a separate
one-shot `mage tlaTakeover` invocation or rerun the normal replication profiles.

This bounded model does not prove the entire Takeover.md contract. In particular
it excludes multi-volume closure discovery/partial joins, transactions and bound
anchors, competing overlapping allocations, multiple active transfers,
highest-term conflicting values, arbitrary B/C link failures or partial pair
barriers, membership replacement, retaining A as owner while replacing its
partner, prospective-node faults after activation, all-node
reboots, storage snapshot rollback, broker/host crashes or lost guard continuity,
attestation authentication/wrong-target coverage, streaming holes/partial payloads,
request deduplication and retention/GC. Actual broker enrollment/launcher guard,
kernel/cache/FUSE and VM validation remain separate gates with per-run approval.

## Bounded takeover during transaction recovery

`TakeoverTransactions.tla` is task `sx3`'s combined projection of
[Takeover.md](../../docs/spec/Takeover.md) and
[Transactions.md](../../docs/spec/Transactions.md). Unlike the separate models
below, allocation, promises, decision recovery, participant replay and successor
activation share one state graph. Its deliberately small first milestone fixes
the already discovered closure to two volumes A/B and one protected immutable
claim/binding, with node N0/N1 as the old pair and N1/N2 as the prospective pair.
The anchor and bound coordinator are A. They remain unchanged across ownership
transfer, as do the exact original request, result/object identity and positions.
It models one old decision term and one successor transfer, with two controllers
proposing from the same predecessor. It does not compose all the earlier models
or establish a refinement proof.

```sh
mage tlaTakeoverTransactions
mage tlaTakeoverTransactionsNegative
mage tlaTakeoverTransactionsCoverage
```

Every profile uses the existing pinned TLC 1.8.0 runner with one worker/processor,
a 512 MiB heap and a three-minute wall timeout. It executes private source/config
snapshots and retains their hashes, exact argv, log, bounds and exit receipt under
`.cache/tla/TakeoverTransactions*/`. Positive profiles require exhaustive exit
zero; negative controls require `Safety` violation/exit 12; reachability controls
require `WitnessAbsent` violation/exit 12 while `Safety` holds. No state/depth
constraint, symmetry reduction or simulation cutoff supplies a passing result.

The finite inputs start from a protected claim/binding with a pending decision,
a synced COMMIT candidate awaiting ACCEPT, an old protected COMMIT with neither,
only A or only B privately applied, or its complete terminal result. The pending
profile explores separate owner prepare, partner retention,
candidate, local sync and partner ACCEPT actions. Promise/ACCEPT ordering occurs
at the coordinator replica; every volume has separate durable majority promises
and reports. A promise captures prior acceptance and persists that volume's exact
retained dependencies before reporting. Restart can remove unpersisted prepare
or decision tails, without notifying the old owner or proving absence.
Owner storage loss is independent. The historical protected-outcome oracle never
supplies operational recovery bytes.

The faulted inputs start with the older claim/binding prefix already durable on
the common partner. Background ACCEPT persistence is independent of each
volume's prepare persistence: a restarted node can retain an accepted decision's
references while lacking a referenced prepare. It must then wait for the missing
source. The pending-prefix input explores the earlier claim/binding memory
retention and per-volume promise persistence, without faults in that prefix.
The pending-prefix profile has no injected faults. Each faulted profile fixes
its old private install/apply cut and freezes further old INSTALL/apply/COMPLETE
work, while still interleaving old ACCEPT/protection with promises where enabled.
This separates the old-prefix/fault product into explicit finite inputs; it does
not check faults during every old-prefix phase. All profiles independently
interleave the successor's complete recovery/installation/publication steps.
Faulted inputs use COMMIT; ABORT recovery is explored by the pending no-fault
graph and the valid-absence witness.

Both controllers propose independently. Allocation reserves the entire fixed
closure against their common predecessor; the loser records rejection. No
allocation grants publication. Durable inhibition, positive old-domain stop,
attempt-bound attestation, per-volume reports and selected decision precede
separate per-volume/per-node durable graph copies. INSTALL, redo application,
cache/drain barrier, COMPLETE/result reconstruction, every pair-member
CONFIGURATION, activation registration and serving activation are separate
actions. A controller crash preserves durable progress but disables its workers
until restart. Allocation binds the prospective incarnation: a subsequent partner
restart cannot silently edit it or activate that attempt. Reallocation after that
restart is outside this one-transfer projection and remains safely blocked.

Safety checks complete prepares at COMMIT selection, preservation of every known
protected outcome, complete closure replay and pair durability before any member
serves, immutable claim/binding/result identity, rejected delayed old acceptance,
and at most one activated successor from competing proposals. Retries occur after
an actual successor reply and return that same result/identity without admitting
a second operation. Result reconstruction represents exact complete retained
request/prepare/decision evidence; it grants no result from an unavailable graph.

The intentional controls remove prepare completeness, continuous-tail absence,
identity preservation, exact terminal result reconstruction, closure publication
readiness, predecessor exclusivity at allocation, or old-term acceptance exclusion. They are controls,
not protocol findings. Planned reachability obligations demand actual successful
COMMIT recovery and retry, takeover while only A was privately applied, competing
proposals with a rejected loser, controller/partner restart, preservation of an
already protected terminal result, old accepted COMMIT followed by promise and
late rejection, the accepted multi-failure gap remaining blocked, a durable
accepted decision with missing prepare dependencies remaining blocked, and valid
continuous-tail absence ABORT.

Remaining bounds: fixed complete closure discovery and compatible placement;
one request/decision and successor transfer; one partner restart before graph
copying; one owner disk loss; one controller crash; no prospective storage faults
after copying begins. An unlost old-owner disk is an available complete recovery
source; read-only source launch, authentication and network availability are
external. Full transitive discovery/partial affinity joins, closure
growth and coordinator changes, faults during the earlier volatile claim/binding
prefix, arbitrary competing higher terms, overlapping
but unequal closures, later transfers/reallocation, membership changes, checkpoint
replacement/GC, byte transport and physical broker/cache/kernel correctness
remain separate obligations. Positive stop and cache-barrier actions assume the
external mechanisms succeed; this projection does not assert their availability.
There is no temporal/liveness claim. The independent Takeover model still checks
management/pause environments and conditional progress.

The current `internal/transactions` ledger checks immutable binding/operation,
selected prepare and result preservation and complete same-ballot INSTALL/COMPLETE
graphs. Its mandatory recovery verifier owns allocation, external fence and
majority authenticity. `internal/coord` provides per-volume allocation CAS, not
closure activation. The whole-closure controller, graph-copy durability barrier
and serving publication represented here remain integration work; passing this
model cannot make the existing per-volume API a closure allocator.

### Recorded composition verification

On 2026-10-30, all six final-source positive graphs exhausted with zero states
left on their queues. Seven mutations produced actual `Safety` counterexamples;
nine witnesses produced actual `WitnessAbsent` counterexamples while `Safety`
held. The model SHA-256 is
`a75047c0e732aef3a01bde5d5c58724f27f0516473ed2282ebebe8bd47886d92`.
All profiles execute `TakeoverTransactions.tla`; table names omit the common
`TakeoverTransactions` configuration prefix.

| Profile | Generated | Distinct | Depth | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `Safety` | 6,318,633 | 1,124,044 | 49 | 0 |
| `Faults` | 1,877,933 | 445,904 | 43 | 0 |
| `Partial` | 2,669,377 | 651,904 | 43 | 0 |
| `PartialB` | 2,669,377 | 651,904 | 43 | 0 |
| `Complete` | 1,877,933 | 445,904 | 43 | 0 |
| `Race` | 4,872,957 | 1,147,120 | 45 | 0 |
| `NegativePrepares` | 1,654,923 | 384,511 | 18 | 12 |
| `NegativeAbsence` | 1,559,587 | 367,657 | 17 | 12 |
| `NegativeIdentity` | 43,214 | 8,636 | 16 | 12 |
| `NegativeResult` | 44,768 | 9,125 | 25 | 12 |
| `NegativePublication` | 24,104 | 5,581 | 11 | 12 |
| `NegativeReservation` | 143 | 82 | 5 | 12 |
| `NegativeEpoch` | 2,421 | 991 | 6 | 12 |
| `WitnessCommit` | 6,311,385 | 1,121,486 | 41 | 12 |
| `WitnessPartial` | 45,931 | 9,508 | 33 | 12 |
| `WitnessContention` | 46,014 | 9,546 | 35 | 12 |
| `WitnessRestart` | 1,869,180 | 442,945 | 36 | 12 |
| `WitnessResult` | 45,931 | 9,508 | 33 | 12 |
| `WitnessAccept` | 4,835,935 | 1,135,046 | 36 | 12 |
| `WitnessGap` | 1,590,526 | 373,343 | 18 | 12 |
| `WitnessDependencies` | 1,556,657 | 367,186 | 17 | 12 |
| `WitnessAbsence` | 6,215,103 | 1,089,959 | 31 | 12 |

Actual public `mage tlaTakeoverTransactions`,
`mage tlaTakeoverTransactionsNegative` and
`mage tlaTakeoverTransactionsCoverage` returned zero in 268.593, 46.262 and
290.077 seconds respectively. Their outer argv, environment, working directory,
logs and terminal receipts are
`.cache/tla/TakeoverTransactions-mage-checks-eek68_wa/`. The checked index
`.cache/tla/takeover-transactions-sx3-receipts.json` maps every row to its private
execution directory. Each contains the exact executed source/configuration,
checker/source/configuration hashes, argv, bounds, Java exit and trace/log.
All 22 snapshots and configurations match the final source/configuration bytes;
the index verification independently checked their hashes and outcomes. Depths
for deliberately stopped controls describe the searched prefix, rather than an
exhausted graph. TLC fingerprint collision limits apply; these are finite model
results, not an arbitrary-size proof.

Trace inspection confirms both proposals precede the winning allocation in the
contention witness; the loser is explicitly rejected. The partial witness still
has only A privately applied on the old owner after full successor publication.
The restart trace loses the partner's volatile tail before allocation, selects
and persists the recovered pair, then actually crashes and restarts the controller
before activation and retry. The ACCEPT trace delivers the old proposal before
its coordinator promise, explicitly rejects it afterward, loses old-owner storage
before selection, and copies the surviving partner's exact graph to both new
replicas. The gap witness retains complete identity and prepare sources but loses
the decision and tail continuity; the dependency witness retains a durable
accepted decision but lacks its prepares. Both have complete allocation,
promises/reports and positive fence evidence, and neither selects or activates.
The terminal-result witness begins with an actual protected original result and
returns that same identity/object/positions through the successor.

Earlier runs remain evidence of model preparation, not substituted final passes:

- `.cache/tla/TakeoverTransactions-mage-checks-_4fzugwn/` exposed a TLC evaluation
  error (Java exit 76) when comparing a tuple result to a string sentinel. Uniform
  result records corrected the representation.
- `.cache/tla/TakeoverTransactions-mage-checks-nx5ktr6y/` contains the oversized
  old-prefix/fault product. Its pending profile exhausted, but its fault profile
  reached the real three-minute cap with 1,696,249 distinct states and 287,292
  still queued at the last progress report; it was not a pass. The explicit
  starting cuts above replaced that oversized product, without a state cutoff.
- `.cache/tla/TakeoverTransactions-mage-checks-z5ce45cz/` exhausted all six refined
  positives, but `NegativePrepares` exhausted with exit zero instead of finding
  its required violation. Inspection exposed coupled older-anchor/prepare
  persistence and missing independent background ACCEPT persistence. The model
  now represents a durable decision with unavailable referenced prepares, and
  both the negative control and safely blocked dependency witness reach it.
- `.cache/tla/TakeoverTransactions-mage-checks-vhzwt57p/` passed its public targets,
  but trace inspection found weaker restart and owner-loss witnesses: controller
  crash could occur after completed retry, and owner loss after selection.
  Separate observation fields now require resuming a selected still-gated
  recovery and old-owner storage loss before selection. The final 22-profile
  results above include those tightened conditions.

These were representation, finite-input and witness-coverage issues, not protocol
findings. Comparison with the actual transaction ledger's immutable-binding,
selected-prepare, result and INSTALL/COMPLETE checks established no genuine
protocol or implementation defect requiring an `internal/` change.

Tagged Mage compilation (`go test -tags mage -run '^$' .`), tagged `go vet`,
`errcheck` and Mage discovery passed under `GOMAXPROCS=2`, `GOFLAGS=-p=1` and
private `/tmp` Go temporary roots. Their exact argv/environment and zero exits
are in `.cache/tla/TakeoverTransactions-mage-checks-vhzwt57p/`; the Go runner
bytes were unchanged by the final observation-only model refinement. No service
runtime suite, unrelated model rerun, lab, VM, SSH, FUSE or power operation ran.

## Bounded cross-volume transactions

`Transactions.tla` implements task `5w3` as separate finite projections of
[Transactions.md](../../docs/spec/Transactions.md). Existing replication and
takeover sources/configurations are unchanged. Run only these profiles with:

```sh
mage tlaTransactions
mage tlaTransactionsNegative
mage tlaTransactionsCoverage
```

The runner checks sequentially with one CPU, one worker and a 512 MiB JVM heap.
Each transaction run executes a private copy of its source/configuration and
retains those copies, SHA-256 hashes (including the pinned checker), exact
argument vector, output, TLC metadata/counterexample and Java exit receipt below
`.cache/tla/Transactions*/`. Positive profiles require exit zero; mutations
require `Safety` violation and exit 12; reachability controls require
`WitnessAbsent` violation and exit 12. A timeout, parse error, unrelated invariant
failure or incomplete search cannot satisfy these controls. There are no state
constraints, depth cutoffs, symmetry reductions or simulation-only passes.
`CHECK_DEADLOCK FALSE` permits specified safely blocked states; it does not
suppress the temporal properties.

### Bounds and composition

The profiles share the contract boundaries below, rather than multiplying every
unrelated lifetime/retention/claim state by every protocol fault state:

| Projection | Explicit finite state | Contract boundary |
| --- | --- | --- |
| `Authority` | Four groups; initially disjoint endpoint closures `{3,4}` and `{1,2}`; immutable anchor 3; one anchored request number; two different exact canonical requests; compatible, split-owner, split-partner or split-membership placement; one anchor restart | A protected claim precedes resolution; complete per-member affinity manifests precede immutable binding; binding includes the anchor. The integrated suffix uses that binding's participant vector for prepare, decision, install, apply, cache, publication and result. |
| `Protocol` | Two participant groups, three replicas A/B/C; A/B normal pair; B/C recovery majority; one decision slot; terms 1 and 2; one B volatile-tail loss and one A storage loss, independently optional; six group/replica durable checkpoint bits | Starts with the protected claim/binding and compatible joined closure established. Prepares denote the exact bound participants' complete immutable graphs. A selected decision authorizes installation and the shared visibility generation. |
| `Namespace` | Two directory nodes plus fixed roots; opposing move requests, one home-owned regular file, two names, one handle, one data update, home-version cuts 0..4, six current durable coverage bits and snapshot/catch-up pins | Moves hold closure serialization and revision/permission validation through prepare/decision/apply. Link/unlink denote already selected atomic logical redo; original home references and handle pins govern payload reclamation. |

Groups have distinct positions and promises even though the common membership,
owner and partner are shared. `JoinMember`, prepare sync/receipt, per-group
promises, INSTALL and apply can complete in different orders. A partial join
cannot bind; a partial install/apply cannot publish. Per-member affinity records
are protected atomic records, not an implementation of distributed persistence.
Later closure growth conservatively adds members and changes the current minimum
UUID while preserving the original request's coordinator binding.

The integrated witness is part of `Authority`'s exhaustive safety graph. It
requires claim and immutable binding, **every** bound prepare, selected COMMIT,
every install/apply, cache barrier, publication, protected anchor result, source
removal, a merge that changes the current minimum UUID from 3 to 1, and a retry
*after that merge* returning the original binding/result without a second effect.
It checks these interfaces on one complete execution; the separate projections
are not a refinement/composition proof for all combinations of their state.

### Decision evidence, faults and observation

A prepare bit represents complete exact immutable redo/payload/authorization and
predecessor graph bytes for that group's distinct position. Owner sync and B
owned retention are separate actions. Decisions have one designated old writer
and one candidate per term. B accepts independently of A's sync. Old acceptance
can race each group's durable higher promise; the coordinator promise captures
its prior acceptance and complete graph before reporting success. Any B promise
also preserves its retained dependencies. A delayed pre-promise candidate after
the coordinator promise is rejected, as is its obsolete session after B restarts.

Fenced recovery consults the B/C majority for **both** groups. This two-term bound
contains at most one old accepted term, so highest-accepted selection reduces to
preserving that old value; it does not explore three competing accepted terms.
Complete captured B history, or the positively fenced A durable source, supports
adoption. A continuous empty B tail can support absence ABORT. Restarted empty B
has unknown continuity and cannot prove absence. Unavailable commit dependencies
block selection. Re-protection installs the selected complete cut durably on both
prospective nodes before recovery installation/publication; ordinary successful
records retain the owner-durable plus B-memory boundary.

`chosen` and prepare witnesses are external historical oracle state. They never
supply a source or decision to recovery. Loss of A storage and B memory may remove
all operational decision/dependency sources while the oracle remembers an old
COMMIT; the gap witness demands precisely this safely blocked state, not a
fabricated ABORT or a partially served namespace. Later valid replacement
checkpoints supply the original decision and dependencies after source pruning.
A result/reply lost on the wire is represented by stopping before the next action
and retrying the anchor; there is no timeout-driven cancellation/rollback.

Protected claim/bind/manifest/install/COMPLETE/result/checkpoint records are
indivisible complete-record operations at their specified boundary. This model
does not re-prove their per-frame transport/codec or local persistence. Their
referenced graph is acyclic by construction: prepares precede decisions,
acceptance precedes installs, installs/apply precede COMPLETE/publication, and
anchor results follow visibility. Arbitrary graph corruption, torn bytes, hashes,
reporter stream holes and a transport message queue are outside these bounds.
Lost messages are arbitrary stuttering; duplicate exact installs/apply are
idempotent set updates/stuttering. Independent group actions represent reordering.
These abstractions do not establish transport retry implementation correctness.

`Fence` assumes positive revocation of the entire old execution/cache domain and
inhibition of its relaunch. It is the takeover contract's external fence
assumption, not a lease, timeout or physical fence implementation. `CacheBarrier`
is a separately schedulable successful invalidation/drain barrier. It may remain
unavailable forever in safety; committed work then remains gated. There is no
claim that FUSE, FreeBSD, Linux, mmap or Rocky/9p supplies that barrier. Success
for real kernels/guest paths remains blocked by their independent capability and
approved runtime tests.

### Checked obligations and remaining limits

| Obligation | Checked state/actions | Limit |
| --- | --- | --- |
| Conflicting same IDs on disjoint endpoint closures | Both digests meet at anchor 3 before resolution; immutable `everClaims` oracle permits one protected claim; placement rejection has no effects | One principal/session/request number; canonical byte equality is represented by distinct symbols, not a hash implementation |
| Retry/source removal/coordinator change/floors | Integrated witness, immutable binding, unknown anchor-history restart gate, terminal-only retirement, compacted claims, closed tombstone and anchor retirement | One floor advance; durable registration/claim history itself is an atomic graph, not a checkpoint decoder |
| Affinity joins and partial fan-out | Per-member manifest subsets, complete join before bind, anchor-inclusive members, incompatible placement outcomes | Complete four-group membership is fixed; reconfiguration and verified splitting are separate protocols |
| Complete prepares and irreversible decisions | Separate owner/B prepare cuts, candidate/sync/ACCEPT, captured promises, selected pair, historical chosen values | Two coordinator terms; invalid/corrupt same-term candidates are excluded by exact single-writer input contract, not quarantined by an implemented parser |
| Partial apply/visibility/cache failure | Separate participant INSTALL/apply, one publication flag/generation, delayed cache barrier, result/reply gates | One transaction visibility advance, no unsynchronized multi-call snapshot guarantee |
| Directory cycles/authorization | Opposing moves serialized; ancestry test and revision/permission state locked through decision | Two directory nodes; fixed roots and one boolean permission version. Full Unix/sticky/view checks, replacement object IDs and symlink/path parsing remain simulator/runtime obligations |
| Object homes/link counts/handles/data aliases | Names reference the same single payload, exact link count, source-name removal, open handle, immutable group affinity and home-reclaim pins | One regular file and one write. No independent per-alias caches, byte ranges, mmap/lock implementation, replacement race or directory-payload reclamation proof |
| GC/checkpoints/snapshots/catch-up | Every group/replica replacement bit and snapshot release precede original graph GC; unresolved transactions cannot meet that barrier; namespace payload reclaim requires no names/handles/pins and complete coverage of the current home-version cut | Replacement bits mean verified compatible complete manifests, not independent snapshot timestamps. No external ZFS snapshot administration, volume split or received-sink modification |
| Accepted multi-failure gap | Independent A storage loss+B RAM loss, missing graph/continuity blocking, concrete gap witness | Explicit operator data-loss recovery/new generations are deliberately not automatic model actions |

Safety profiles include optional zero, one and combined declared faults; fault
budgets are maxima, not obligations. The namespace home flag describes the
regular-file payload, not the entire group or its directory objects. Reclaiming
that dead file cannot forbid later unrelated directory transactions. An initial
namespace oracle incorrectly required this and produced a counterexample; it
was corrected to check actual file lifetime obligations. That failed run remains
preserved as model-overconstraint evidence, not a protocol finding.

### Conditional progress

`Liveness` uses the same protocol transitions with faults disabled and retained
history. Once a candidate exists it must eventually receive a reply. Weak
fairness is assigned to concrete disk, partner, designated-decision, install/apply
and publication worker unions. Each successful action consumes finite pending
work; the unions cannot make infinitely many unrelated state changes to starve a
required phase. Fairness is not assigned to `chosen`, visible, reply predicates or
the eventual outcome. COMMIT and ABORT are both possible; neither candidate
admission nor COMMIT is required by fairness.

`RecoveryLiveness` includes both declared faults and adds a fair worker for the
finite per-group promises, selection and recovered-pair protection. It checks:
if complete history and positive fenced authority eventually remain continuously
available, this single transaction eventually has a successful terminal reply.
The accepted permanent multi-failure gap can violate that antecedent and remains
explicitly blocked in safety. The concrete recovery witness separately establishes
that successful COMMIT recovery is reachable; the property alone is conditional.

Both temporal projections pin complete history (`RetainHistory = TRUE`), omitting
checkpoint/GC actions while recovery is pending. Full checkpoint/GC interleavings
remain in `Protocol` safety. Progress additionally assumes ready storage/capacity,
working cache barriers, a ready pair and fair local workers. Those conditions are
represented by enabled workers rather than an error/latency implementation. No
finite completion latency, permanent-failure availability, automatic emergency
mode or real cache-fence progress is proved.

### Mutation and reachability controls

`NegativePrepare` permits COMMIT proposal/acceptance with missing prepares;
`NegativeFence` permits the delayed old acceptance after a durable coordinator
promise; `NegativeDedup` permits both canonical requests to be protected at one
anchor; `NegativeVisibility` opens visibility before install/apply/cache completion;
`NegativeRetention` deletes the original graph while dependencies or snapshot
obligations remain. Each removes an actual safety gate and must produce its own
real `Safety` counterexample. `NegativeHomeCoverage` separately removes the
namespace invalidation/catch-up update on a same-file mutation; its counterexample
reclaims a newer file state using an older checkpoint cut.

Coverage controls demand the integrated retry path, fully published recovered
COMMIT after owner storage loss, the declared unresolvable gap, a safely hidden
partial install/apply, and opposing directory moves with one cycle rejection plus
foreign alias write/source-name removal/open-home retention. Two additional
home-coverage controls require a stale checkpoint to lose reclamation authority
after a file mutation and complete current-cut coverage to permit reclamation.
They require
`WitnessAbsent` counterexamples while retaining `Safety` first, so an unrelated
safety failure cannot be mistaken for coverage.

### Recorded transaction verification

The initial fifteen-profile batch below completed locally on 29 October 2026
against module
SHA-256 `cfbd97b84e0a23fc88cfb58d2a914e08cd35bf1cb5ce440934c5daccca47c98e`,
with the pinned TLC 1.8.0 jar, one CPU/worker and 512 MiB heap. The complete
positive checks had zero queued states; expected negative/witness searches stop
at the demonstrated counterexample. Full positive Protocol took approximately
11 seconds; recovery coverage approximately 6 seconds. No profile timed out or
required a heap increase.

| Configuration suffix | Generated | Distinct | Depth | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `Authority` | 3,720 | 1,430 | 30 | 0 |
| `Protocol` | 2,554,533 | 436,166 | 40 | 0 |
| `Namespace` | 136,744 | 27,363 | 19 | 0 |
| `Liveness` | 324 | 190 | 17 | 0 |
| `RecoveryLiveness` | 28,914 | 10,168 | 31 | 0 |
| `NegativePrepare` | 412 | 218 | 5 | 12 |
| `NegativeFence` | 2,992 | 1,122 | 9 | 12 |
| `NegativeDedup` | 33 | 33 | 4 | 12 |
| `NegativeVisibility` | 4,442 | 1,611 | 10 | 12 |
| `NegativeRetention` | 930 | 413 | 7 | 12 |
| `WitnessIntegrated` | 2,259 | 926 | 20 | 12 |
| `WitnessRecovery` | 1,395,674 | 254,324 | 23 | 12 |
| `WitnessGap` | 34,169 | 11,094 | 16 | 12 |
| `WitnessPartial` | 6,236 | 2,232 | 11 | 12 |
| `WitnessLifetime` | 40,346 | 11,463 | 10 | 12 |

The receipt index `.cache/tla/transactions-5w3-receipts.json` gives every exact
`Transactions*-verified-*` evidence directory. Positive directory suffixes are
`Authority-verified-p5__48hg`, `Protocol-verified-z2ws1rb8`,
`Namespace-verified-2louw4nj`, `Liveness-verified-bvqbqa2p` and
`RecoveryLiveness-verified-z39spenl`, all prefixed by `Transactions` below
`.cache/tla/`. Each contains the executed source/configuration, checker/source
hashes, exact argument vector, output and explicit exit status. Initial preflight
and superseded-source checks remain separately named; they are not substituted
for final-source receipts. The initial overconstrained namespace failure is
`TransactionsNamespace-final-o7ecfqvx` and remains available for inspection.

Final mutation traces specifically demonstrate COMMIT without prepares, delayed
old COMMIT accepted after a durable promise, two incompatible protected canonical
claims, COMMIT visible with missing INSTALL/apply/cache barriers, and removal of
unresolved COMMIT graph evidence while a snapshot pin remains. Earlier ABORT-first
mutation traces remain preserved, but the table uses these stronger COMMIT cases.
As with the other TLC checks, exhaustive results are conditional on finite
fingerprinting without distinct-state collision; they are bounded model evidence,
not a mathematical proof for arbitrary cluster/request bounds.

Tagged Mage compilation (`go test -tags mage -run '^$' .`), tagged `go vet`,
`errcheck`, Mage discovery and actual `tlaTransactionsNegative` /
`tlaTransactionsCoverage` target invocations also passed sequentially with
`GOMAXPROCS=2` / `GOFLAGS=-p=1`. Their outer logs/exit receipts are in
`.cache/tla/Transactions-mage-checks-5cct1svv`; those target invocations additionally
retain the runner's private snapshots, `argv.txt`, hashes and `exit.txt` for each
child. No normal/takeover model rerun, broad runtime Go test suite, lab, VM, SSH,
FUSE, snapshot or network operation was used for these checks. The positive
target was discovered/compiled; its profiles were run directly with the same
pinned TLC arguments and retained per-profile receipts above, rather than claimed
as a second full Mage invocation.

### Same-file coverage refinement

Root self-review then identified an additional model defect: namespace checkpoint
bits could survive Link/WriteAlias/Unlink and incorrectly authorize reclaim of a
newer file state. This was model undercoverage of the GC/home-lifetime contract,
not evidence that such stale checkpoints are safe. Every same-file mutation now
increments a bounded home version, clears current coverage and restores the
assigned-replica catch-up obligation. It preserves an already released snapshot
hold as released. Unrelated directory operations do not invalidate this file's
coverage or resurrect it. Once all six group/replica replacements cover the
current cut, `replacementVersion` records that cut; reclamation's independent
oracle requires it to equal `homeVersion`.

The following impacted profiles were run against final namespace module SHA-256
`c52858cddb7279ee0cfecbcc1b1d5274169c71cc90e3f08bde9de50dd6cf4433` with the
same 512 MiB/one CPU/worker bound. They supersede the earlier Namespace and
WitnessLifetime rows for this projection; the earlier executed source and
receipts remain preserved without relabeling.

| Configuration suffix | Generated | Distinct | Depth | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `Namespace` | 543,043 | 115,500 | 26 | 0 |
| `WitnessLifetime` | 39,012 | 11,468 | 10 | 12 |
| `WitnessStaleCoverage` | 38,651 | 11,355 | 9 | 12 |
| `WitnessReclaim` | 466,633 | 106,024 | 20 | 12 |
| `NegativeHomeCoverage` | 56,110 | 15,288 | 10 | 12 |

`WitnessStaleCoverage` completes a checkpoint and releases its pins, then links
the file: snapshot stays released, while coverage becomes empty and catch-up is
required again. `WitnessReclaim` reaches a file that has been linked, written and
unlinked at both names, then reclaims it only after all six replacement bits
cover home version 4. `NegativeHomeCoverage` actually deletes the home with
home version 1 but replacement version 0. These controls make both blocked stale
coverage and successful current-cut reclamation nonvacuous.

Evidence directories are `TransactionsNamespace-home-fix-b8c2xsfv`,
`TransactionsWitnessLifetime-home-fix-bprayypm`,
`TransactionsWitnessStaleCoverage-home-fix-_gticqpe`,
`TransactionsWitnessReclaim-home-fix-irq81bnj` and
`TransactionsNegativeHomeCoverage-home-fix-_4vmyfu_`, below `.cache/tla/`.
The receipt index retains these plus the initial full-batch source hashes.
The Authority/Protocol prefix through `ProtocolWitness` is byte-for-byte unchanged
(SHA-256 `8bd7ad0fc487d3d6a0dc9b3ea1dee0224e100272075b75b9bafcc5556f4a354d`),
as is the common dispatch/fairness suffix beginning `Init == CASE Profile`
(SHA-256 `4a25d42d5c7a5a23bfe3e768d6e104bb84ceaadf6b033b41261b79b1253764ab`).
Their earlier positive/liveness receipts therefore apply to unchanged selected
transition systems; they were executed against the explicitly listed initial
module bytes, not falsely reported as runs of the final namespace source.

After adding the three controls to the public target mappings, tagged Mage
compilation/vet/errcheck/discovery and both actual negative/coverage targets were
checked again sequentially with `GOMAXPROCS=2` / `GOFLAGS=-p=1`; all passed.
Their outer receipts are in
`.cache/tla/Transactions-home-mage-checks-14vzipiz`. The targets now require six
negative counterexamples and seven distinct coverage witnesses. Each child run
also retains the runner's exact final module/config snapshots and exit receipt.

## Emergency activation and exit (`nx3`)

`Emergency.tla` checks the single cluster-wide state in
[Emergency.md](../../docs/spec/Emergency.md) and the singleton/frontier and exit
contracts in [Emergency-format.md](../../docs/spec/Emergency-format.md). It is
TLC-only evidence; it supplies no emergency implementation or infrastructure
permission. Run these targets sequentially:

```sh
mage tlaEmergency
mage tlaEmergencyNegative
mage tlaEmergencyCoverage
```

Every emergency invocation verifies the pinned TLC 1.8.0 jar above and retains
private module/configuration snapshots, hashes, `argv.txt`, `bounds.txt`, output,
checker metadata and an explicit `exit.txt` below `.cache/tla/`. Each profile has
one CPU/worker, 512 MiB heap and a three-minute wall limit. A killed, timed-out,
syntax-failing or incompletely explored positive graph is a failure. There is no
depth/state constraint or symmetry reduction hiding reachable boundary states.
The finite model bounds, rather than an exploration cutoff, bound its state.

### State, faults and assumptions

The integrated graph contains three enrolled nodes A/B/C, two members x/y of one
complete dependency closure, one initial normal generation/configuration/history
vector, one emergency activation and its explicit exit. Two independently
approved plans designate A or B and compete against the same exact predecessor.
Three invalid plans separately carry a different predecessor history, reused
generation/transition IDs, or mismatching approved canonical bytes. Identity and
digest symbols stand for exact bytes, not ordered UUIDs, timestamps or a hash
implementation. Exit retains the emergency generation and binds a distinct exit
transition, exact predecessor, complete configuration/history and final-cut vector.
There is no bound-independent proof of repeated generation allocation.

`BeginCAS`, external frontier publication and host CURRENT publication are
separately scheduled. A durable pending operation excludes a competing runner.
Registry crash can occur between any of them; a restored genesis CURRENT cannot
lower the independent enrolled frontier. Exact reconciliation can resume its
published candidate. Losing that independent continuity permanently blocks all
fresh registry/launch/publication authority in this graph; it is not repaired by
restarting a process, resetting an etcd revision or making another registry copy.
The model assumes one authenticated enrolled registry/lock and independently
retained frontier. It does not implement their storage isolation, signatures,
OS credentials, approval windows or byte codec. Rejection observations retain
only invalid-versus-conflicting categories; the exact per-plan comparisons are
still evaluated separately on every attempted CAS.

Old launches initially retain real read/cache rights, one normal writer/owner,
and normal rejoin eligibility. Intent alone does not atomically revoke them.
Each launch independently progresses through durable inhibition, positively
supervised stop, durable exact-launch attestation and controller receipt. All
three old domains, including the designated survivor's previous domain, must be
excluded. Historical inhibition/stop/acknowledgement oracles check that restart
and restored CURRENT never remove facts. Stop represents the successful
`native-vm-stop-v1` contract; failed/hung/unreachable stop is arbitrary stuttering,
not timeout-based exclusion. Its ACPI/broker/kernel implementation is unproved.

Fresh launches separately bind the winning intent, designated versus
recovery-only role, exact registry pointers/continuity, incarnation and every
prior launch's retained stop/inhibition evidence. Gates for reads, writes,
ownership and rejoin are actual per-node state. A named peer can copy/replay and
report recovery receipts while remaining barred from workload/normal roles.
Its initial grant binds the prospective incarnation. After a crash, durable
old-grant revocation and a separate manual fresh grant precede relaunch; changing
a handshake incarnation cannot inherit or edit the old grant. Grant creation
and revocation each abstract one successful authenticated durable registry CAS;
their internal record/pointer writes are not separately refined here.
The third node stays barred and its offline obligation stays pinned after exit.
There is no membership removal, fourth-node replacement or automatic failback.
The all-origin entry and exit composition (outside origin W, issued-grant
frontier, W+A / A+B exit) is checked separately by `EmergencyAllOrigin.tla`
below.

`EmergencySafety` permits zero crashes. `EmergencyFaults` permits **at most one**
optional fault in total: registry crash (optionally restoring genesis CURRENT),
controller crash, crash of either freshly launched node, or permanent loss of
registry continuity. Each can occur at every enabled transition edge. A crashed
launch can receive a positive stopped-domain attestation and a fresh recovery
launch; each node's incarnation is bounded by old 0 and fresh 1/2. Durable graphs,
mode requirements and historical facts survive, while live installation/cache
readiness and receipts are invalidated. Controller receipt loss is separate from
retained host attestations. Multiple independent crash combinations, storage
loss and continuity reconstruction are outside these checked bounds. Crash or
maintenance after completed exit is outside this transition system.

The old graph contains a protected ordinary COMMIT, transaction COMMIT, exact
claim/binding/result, retirement/rejection mappings and foreign home. Selection
must preserve all of it; no missing-partner ABORT is invented. Symbolic complete
graphs stand for verified payload/redo/anchor/home dependencies; this model does
not re-prove transaction consensus, dependency discovery, directory operations,
loss selection/identity namespaces, checksums or arbitrary graph corruption.
One new emergency request progresses separately through protected claim, local
COMMIT sync, acknowledged durable result and optional terminal retirement. Its
historical chosen/acknowledged/retired oracles cannot be used as recovery sources.
Retries consult retained operational identity state before any new execution.

Each x/y copy, installation and per-node cache barrier is independently
scheduled. Activation needs the complete survivor vector. This bound schedules
peer catch-up at the frozen final cut, and survivor replay after restart; it
abstracts background streaming of intermediate cuts while writes continue.
The survivor's finite accepted work must finish before that cut is captured.
Both actual prospective nodes durably copy/install the complete cut, report
incarnation-bound receipts and independently install `NORMAL_REQUIRED` before
exit CAS. Coordination reconstruction is a separate required action; its one bit
means successful exact new-lineage validation, not trust in an old etcd quorum.

Immutable exit receipts survive a subsequent crash; live readiness does not.
A published durable exit certificate is not an assertion that both processes
remain running forever. Actual gate release revalidates the entire pair's fresh
readiness/receipts, normal requirement, coordination and registry continuity.
A crash after partial `NORMAL_REQUIRED` can leave this bound permanently gated;
there is no automatic local-only fallback. The model checks safety and concrete
reachability, with no fairness, eventual-exit or finite-latency claim. Capacity,
archive verification, arbitrary GC/checkpoint replacement, normal operations
after exit, FUSE/cache capabilities and runtime fence progress remain separate
implementation/model/runtime obligations.

### Invariants, mutations and witnesses

`RegistrySafety` checks one authorized emergency intent, exact predecessor and
fresh identities/approved bytes, role/designation/registry binding at each fresh
launch, and permanent prior-launch exclusion. `DurableFacts` checks independent
historical inhibition/stop/attestation facts. `Preservation` checks selected old
COMMIT/claim/result/retirement/home evidence, new protected/acknowledged outcomes,
terminal retirement and absence of duplicate retry execution. `AdmissionSafety`
checks every node's read/write/ownership/rejoin gates, no normal role before exit,
and no regression from `NORMAL_REQUIRED`. `ExitSafety` checks the retained
normal successor lineage, complete pair cut, durable graph, mode vector,
coordination and exact immutable exit receipts.

| Negative configuration suffix | Removed gate and required real `Safety` violation |
| --- | --- |
| `Registry` | A restored old host pointer allocates a second intent despite the current independent frontier |
| `Lineage` / `Fresh` / `Approval` | CAS accepts the wrong predecessor history, reused generation/transition, or unapproved canonical plan bytes |
| `Launch` | A fresh launch accepts stale/mismatching registry continuity/pointers |
| `Facts` | Restoring old control erases durable inhibition/stop/acknowledgement facts |
| `Fence` | Emergency activation asserts readiness without complete old-domain exclusion |
| `Commit` / `Claim` / `Retirement` | Selection drops protected decision, exact identity/result, or retirement/rejection graph evidence |
| `Peer` | A recovery-only launch escalates to read/write/ownership/rejoin privileges |
| `Regrant` | A restarted peer launches using the previous incarnation's grant |
| `Exit` | Exit CAS proceeds without its complete pair/normal-mode/coordination barrier |
| `Failback` | An excluded node reacquires workload/ownership/rejoin rights before explicit exit |

Each witness keeps `Safety` first and must fail only `WitnessAbsent` with Java
exit 12. `Exit` reaches acknowledged and retired emergency work, an old-ID retry,
completed exit and both normal read gates. `Restore` requires acknowledged work
**before** old-CURRENT restore and then a complete exit preserving that work.
`Restart` requires acknowledged work **before** survivor crash, a positively
excluded previous launch, fresh incarnation 2, replay and emergency publication.
`PeerRestart` reaches an explicitly revoked old recovery grant, a separately
authorized new grant and fresh peer incarnation 2 with every workload/rejoin
permission still closed. `Partial` reaches one durable `NORMAL_REQUIRED` installation with all workload
gates closed. `Conflict` reaches active service with rejected incompatible and
invalid plans. `Ambiguous` reaches external publication followed by registry
crash before CURRENT or any fresh launch. `Continuity` reaches acknowledged work
followed by lost registry continuity, retaining the old outcome and no fresh
exit authority. These are reachability searches, not exhaustive positive checks
or additional genuine protocol findings.

### Recorded emergency verification

Exploratory receipts preserve initial parse/type errors, two 90-second wall-capped
positive searches and a failed fault invariant that incorrectly equated a
durable exit certificate with processes remaining alive. None is a positive
pass or a protocol finding. The corrected model separates immutable receipts
from fresh publication readiness. Self-review also found that peer relaunch had
folded fresh grant authorization into launch; the final graph requires separate
revocation/regrant and has independent negative/reachability controls. These are
model corrections to existing specification requirements, not new protocol
requirements. No genuine protocol defect was found by these bounded checks.

All 24 final profiles completed locally on 30 October 2026 against module
SHA-256 `ebfbbef8c7c188c2b4f511a35fb2721cee6296cac66838411a0b15a63b4819d5`.
Every private module/configuration snapshot was checked against the final source;
no model/configuration edit occurred during this final batch. The actual public
`mage tlaEmergencyNegative`, `mage tlaEmergencyCoverage` and `mage tlaEmergency`
invocations all exited zero, taking 25.18, 143.26 and 113.49 seconds respectively.
Each Java child used the pinned jar, one CPU/worker and 512 MiB heap. The complete
fault-positive child took approximately 108 seconds, within its three-minute cap.
Both positives exhausted their finite graph with zero queued states and Java
exit zero; negative/witness searches stop at their required real counterexample.

| Configuration suffix | Generated | Distinct | Depth | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `Safety` | 75,962 | 11,318 | 56 | 0 |
| `Faults` | 3,528,138 | 461,540 | 63 | 0 |
| `NegativeRegistry` | 817 | 262 | 7 | 12 |
| `NegativeLineage` | 21 | 11 | 3 | 12 |
| `NegativeFresh` | 26 | 11 | 3 | 12 |
| `NegativeApproval` | 26 | 11 | 3 | 12 |
| `NegativeLaunch` | 46,230 | 7,595 | 19 | 12 |
| `NegativeFacts` | 667 | 234 | 7 | 12 |
| `NegativeFence` | 134 | 47 | 6 | 12 |
| `NegativeCommit` | 5,892 | 1,008 | 17 | 12 |
| `NegativeClaim` | 5,892 | 1,008 | 17 | 12 |
| `NegativeRetirement` | 5,892 | 1,008 | 17 | 12 |
| `NegativePeer` | 6,533 | 1,147 | 27 | 12 |
| `NegativeRegrant` | 68,270 | 12,052 | 31 | 12 |
| `NegativeExit` | 8,191 | 1,521 | 31 | 12 |
| `NegativeFailback` | 6,388 | 1,108 | 25 | 12 |
| `WitnessExit` | 75,699 | 11,289 | 54 | 12 |
| `WitnessRestore` | 3,463,714 | 452,667 | 52 | 12 |
| `WitnessRestart` | 517,384 | 90,976 | 39 | 12 |
| `WitnessPeerRestart` | 91,012 | 16,659 | 33 | 12 |
| `WitnessPartial` | 21,600 | 3,901 | 37 | 12 |
| `WitnessConflict` | 6,469 | 1,131 | 27 | 12 |
| `WitnessAmbiguous` | 50 | 29 | 4 | 12 |
| `WitnessContinuity` | 58,400 | 9,979 | 29 | 12 |

The receipt index `.cache/tla/emergency-nx3-final-receipts.json` records all 24
exact private evidence directories, source/configuration hashes, counts and exit
codes. Outer command logs/exit receipts are in
`.cache/tla/Emergency-mage-final-fsk0m7j9`; each listed child also contains the
executed source/configuration, jar/source hashes, exact argument vector, resource
bounds, output and explicit exit receipt. Exploratory source/exit history is
indexed separately in `.cache/tla/emergency-nx3-development-history.json`.
Earlier development and the superseded public batch are preserved, not relabeled
as final-source verification. As with the other models, exhaustive exploration
uses finite fingerprints: the final fault graph reported collision-probability
estimates `7.7E-8` calculated and `2.0E-8` based on actual fingerprints. This is
conditional bounded checking, not a collision-free mathematical proof.

Tagged Mage compilation (`go test -tags mage -run '^$' .`), tagged `go vet`,
`errcheck`, Mage discovery and `git diff --check` passed. Go/Mage commands ran
sequentially with `GOMAXPROCS=2`, `GOFLAGS=-p=1` and fresh private `/tmp` directories
for each command. No broad runtime Go suite, unrelated TLC model, lab, VM, SSH,
FUSE, power, snapshot, production-data or infrastructure operation was run.

### All-origin entry and exit (`EmergencyAllOrigin.tla`, EM10)

`Emergency.tla` has one fixed Owner and predates the all-origin model.
`EmergencyAllOrigin.tla` checks the composition in
[Emergency.md](../../docs/spec/Emergency.md#all-origin-normal-history-composition-gz3)
l.23–41 (entry) and l.52–61 (exit), plus the cross-flow `loss_hold` exclusion in
[Takeover.md](../../docs/spec/Takeover.md) l.1506–1524. It leaves the singleton
registry, launch, fencing-evidence and recovery-only-grant detail to
`Emergency.tla`. Its 14 profiles run inside the same three Mage targets above
(`mage_tla.go` routes the `EmergencyAllOrigin` prefix to this module), with the same
pinned jar, snapshots, receipts and 512 MiB / one worker / three-minute bounds.

**State.** A is the designated survivor and normal owner, B its failed
owner-origin partner, W an outside admitted origin. Before emergency, W's COMMIT
`c1` is durable only on W, and A holds it only in RAM. A's durable issued-grant
frontier names `g1` (answered by `c1`) and `g2`. While W still runs it can
durably COMMIT or DECLINE `g2`. Fencing an old domain, A's previous one
included, erases its RAM. Activation needs every old domain fenced, every
non-survivor origin inventoried and an installed emergency policy without
`loss_hold`. An origin counts as inventoried after a sealed survey (after its
fence) or after positive exclusion plus an exact durable equivalent on A. The
selection adopts every surveyed COMMIT. It resolves `g2` from W's sealed ledger:
adopted COMMIT, durable DECLINE, or closed absence. The survivor then
materializes that selection. A loss of W's disk before the survey gates the
closure: there is no activation, and loss selection is outside this model. B is
admitted recovery-only and copies the whole graph. Exit freezes the cut and needs
it on A and on B, and W's sealed evidence retained. It installs an explicit
restored S = {A, B, W}. After exit, a remote W write completes only with W
durable plus A RAM, and an owner-origin A write only with A durable plus B RAM.
`EmergencyAllOriginFaults` allows up to two faults: loss of W's disk before
exit, and a crash of B or W after exit.

**Cross-flow exclusion, decided 2026-12-13 under the owner's delegation; the
owner may override.** The model fixes the emergency-side check that Takeover.md
l.1517 leaves open. Emergency preview reads the coordination policy, binds its
revision and `loss_hold` into the plan, and refuses while `loss_hold` names the
closure. Registering the host-side intent has no joint CAS with coordination.
Installing the emergency policy is a coordination CAS against the plan's bound
revision, and it also refuses `loss_hold`. The loss side is RC04 as written:
`L2` needs a normal policy, sets `loss_hold` and bumps the revision, and every
later step halts when an intent exists. If an intent and `L2` race, both flows
stall: the halted loss keeps `loss_hold`, and the stale plan fails its CAS.

**Open: who breaks the race tie.** In the stalled state no action of either flow
is enabled. Preview needs no intent and no `loss_hold`. The loss resumes only
"after the emergency workflow ends" (Takeover.md l.1480–1481), and Emergency.md
defines no abandon for a PLANNED intent (l.410 covers abandoning exit only).
The model has no supersede or abandon action. There are two candidate rules:
an explicit, approved abandon of a PLANNED intent whose policy was never
installed, or a superseding loss plan allowed while the intent is PLANNED and
uninstalled. This must be decided, by the owner or by EM01/EM11 under the
delegation, before those tasks encode the binding. The Plan field that carries
it (gap G4) and the Takeover.md wording also belong to EM01/EM11.

**Invariants.** `EntrySafety`: every durable old COMMIT of any origin is in the
selected graph and on A. `FrontierSafety`: `g2` has exactly one resolution, and
the resolution is true on W's ledger. `HoldSafety`: no emergency policy and no
serving under `loss_hold`, and no intent whose plan saw a hold. It also checks,
through a history flag, that no loss step after `L2` ran while an intent existed
(RC04 check 2). `AdmissionSafety`: serving implies every old domain is fenced,
A's previous one included, and there is no normal role and no remote or owner
write before exit.
`ExitSafety`: the cut is on A and B, S is explicit, and completed post-exit
writes met their all-origin gate. Both write proofs are computed from state
when the write completes: W disk plus A RAM for the remote write, and A disk
plus B RAM for the owner write.

| Negative configuration suffix | Removed gate and required real `Safety` violation |
| --- | --- |
| `Unique` | Activation does not inventory W and ignores W's unique COMMIT (`EntrySafety`) |
| `Frontier` | W is surveyed before its fence; W then decides `g2` and closed absence is false (`EntrySafety`) |
| `SingleCopy` | Exit installs normal with the cut only on A, and owner writes complete without B RAM (`ExitSafety`) |
| `Hold` | Emergency preview and policy install ignore `loss_hold` (`HoldSafety`) |
| `RemoteMemory` | A remote W write completes after W's disk write without A's retained RAM copy (`ExitSafety`) |
| `Recheck` | Loss steps after `L2` skip the emergency-intent recheck (`HoldSafety`) |

Witnesses must fail only `WitnessAbsent`. `Entry`: active with `c1` and an
adopted `g2` COMMIT on A, and A's RAM empty. `Absence`: active with `g2` resolved
by closed absence. `Exit`: exited, with the remote and owner writes complete and
`e1`/`c1` on B. `Remote`: B crashed after exit, so the remote W write completes
while the owner write waits. `Blocked`: W's disk lost before its survey, all
domains fenced and the emergency policy installed, still not active. `Race`: an
intent, a halted loss with `loss_hold`, and a normal policy.

**Recorded verification (2026-12-13, not under the pinned jar).** The
release URL for v1.8.0 now serves a rolling build (manifest
`Implementation-Version: 2.0 2026-12-12`, revision `3ebc60c`, SHA-256
`60f4f0a3…0875f`). It does not match the pin above, so `mage` correctly refused
it, and the pinned jar could not be obtained. The pin is unchanged. The three
public targets ran in a scratch copy of the tree in which only `tlaSHA256` named
that build. `mage tlaEmergencyNegative`, `tlaEmergencyCoverage` and
`tlaEmergency` exited zero in 31.0, 179.0 and 136.6 seconds (review round 1
re-run). All 24 existing
profiles reproduced the generated/distinct/depth/exit values of the table above
exactly, against the unchanged module hash `ebfbbef8…`. The new profiles ran
against module SHA-256
`2b5fb4e8e034568e06018dc205ec348a415e78ab7774f9f5b6a888fe3b95377a`. A re-run
under the pinned 1.8.0 jar is still owed. Before the routing change, an
`EmergencyAllOrigin` profile ran against `Emergency.tla`: `WitnessEntry` exited 0
with no witness (red first). In review round 1, the reviewer's mutant m4
(`RemoteDone` without the W disk or A RAM check) passed `Faults` with exit 0
before the fix, and violates `Safety` (exit 12) after it. Mutants m9 (`LossFinish`
ignores the intent) and m16 (activation without fencing A's old domain) are now
killed as well. The receipts were in the session scratch space and
are not retained in the repository.

| Configuration suffix | Generated | Distinct | Depth | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `AllOriginSafety` | 2,227 | 1,107 | 26 | 0 |
| `AllOriginFaults` | 9,520 | 4,326 | 28 | 0 |
| `AllOriginNegativeUnique` | 596 | 266 | 8 | 12 |
| `AllOriginNegativeFrontier` | 3,620 | 1,062 | 10 | 12 |
| `AllOriginNegativeSingleCopy` | 1,204 | 469 | 11 | 12 |
| `AllOriginNegativeHold` | 34 | 18 | 4 | 12 |
| `AllOriginNegativeRemoteMemory` | 1,478 | 659 | 16 | 12 |
| `AllOriginNegativeRecheck` | 58 | 33 | 5 | 12 |
| `AllOriginWitnessEntry` | 1,067 | 416 | 10 | 12 |
| `AllOriginWitnessAbsence` | 869 | 355 | 9 | 12 |
| `AllOriginWitnessExit` | 2,005 | 991 | 21 | 12 |
| `AllOriginWitnessRemote` | 4,208 | 1,887 | 19 | 12 |
| `AllOriginWitnessBlocked` | 1,073 | 431 | 8 | 12 |
| `AllOriginWitnessRace` | 50 | 33 | 5 | 12 |

Limits: one closure, one outside origin, one pending grant, and one write of each
kind after exit. Some guards are inert at these bounds. W never takes the
"positive exclusion plus exact durable equivalent" route, because `c1` never
reaches A's disk before activation. B always takes that route, because B's disk
is `{c0}`. Activation's `~loss_hold` guard is already implied by the policy
install. A variant in which A durably holds `c1` before the emergency would
exercise the equivalence route. There is no fourth placement replica, membership change or joint
configuration (EM18–EM21), and no byte format. The positive graphs are small
because registry and fencing detail stays in `Emergency.tla`. The model claims
safety and reachability only, with no liveness.

### Placement transition with a fourth node (`Placement.tla`, EM19)

`Placement.tla` checks the [joint node and replica-set admission
section](../../docs/spec/Takeover.md#joint-node-and-replica-set-admission-nr3)
(nr3, EM18): four nodes, S strictly larger than R after admission, admission
of D, a one-volume move X to D with catch-up, readiness, the I6 point of no
return and the I4 fenced switch, crashes during catch-up and at the switch,
and the F05 races (promotion, partner replacement, re-install, admission, a
second plan, kz3 handoff) serialized on the closure reservation. It is a
separate module; `AllOrigin.tla` is unchanged. Run
`python3 spec/tla/check_placement.py --group all --seconds 1800` (pinned jar; `PlacementRace` takes about 16 minutes) or with
`--unpinned-jar <jar>` for development evidence. 5 safety graphs, 8 negatives
(arbitrary pair, empty D as replica, activation before D durably holds the
cut, dropped outside-origin stream, two live attempts, no I6 quiesce, replica
receipts accepted outside R, moved X keeping its replica role) and 12
witnesses all pass under an unpinned TLC build; the pinned re-run is owed. Model,
bounds, receipts and limits: [Placement-results.md](Placement-results.md).

## Coordination allocation model

Task `ox3` adds `Coordination.tla` for
[Coordination.md](../../docs/spec/Coordination.md) and `internal/coord`. Run
`mage tlaCoordination`, `mage tlaCoordinationNegative` and
`mage tlaCoordinationCoverage`. Each profile uses the pinned TLC 1.8.0 jar above,
one CPU/worker, 512 MiB heap and a three-minute wall deadline. Every invocation
retains a private executed module/configuration, SHA-256 hashes, exact Java
arguments, output and exit receipt in `.cache/tla/Coordination*-*/`. A killed,
timed-out, parser-error or incomplete search is a failure, never evidence of a
pass. Positive checks require exit zero; mutation and witness checks require
exit 12 for `Safety` and `WitnessAbsent`, respectively. Witness configurations
check `Safety` first.

The finite profiles separate policy CAS, allocation interleavings, controller
crashes and offline restore. There are two controllers, two volumes (one for
restore), three configuration identities, epochs up to 4 and coordinator terms
up to 5 from at most three allocations. Policy candidates use registry revisions
1..3 and installed epoch floors 1..2. Expected modification revisions include
zero and stale revisions 0..5; they are independent of registry revisions.
`Safety` allows two allocations and one concurrent policy replacement; `Policy`
allows two replacements; `Crash` permits two allocations and one crash/restart
per controller. Restore profiles allow three allocations, one offline restore,
and at most one policy creation after a fresh namespace is restored. Restore
projections omit pre-restore policy replacements; the separate Safety/Policy
profiles cover those interleavings. Budgets are maxima, not
required faults. The state space has no fairness or liveness claim.

A controller snapshots the exact policy and per-volume predecessor before an
independently scheduled commit. The atomic transaction rechecks both revisions
and reservation absence, then writes a latest grant and the same complete
immutable reservation. Records include volume, candidate and incarnation;
epoch and coordinator term each exceed the maximum of policy and predecessor
floors. Two requests against one predecessor have at most one winner; a newer
allocation supersedes the latest record without erasing its predecessor's
reservation. Deliberately choosing a previously used configuration identity
exercises collisions. Reply loss follows commit; a separate quorum-read action
reconciles the actual current grant. Crash drops pending controller state and
restart gets a new incarnation. Reads/commits assume a working linearizable
store; unavailable requests and dropped messages have no state effect.

Restore is deliberately different from normal CAS history: an operator stops
both controllers, abandoning in-flight requests, before replacing etcd with the
initial policy-only snapshot at revision 1 or a fresh revision-0 namespace.
That offline controlled-recovery precondition comes from the coordination and
takeover contracts; this model does not prove an implemented recovery tool or
safe live restore with pending requests. etcd epochs, registry revisions,
configuration reservations and modification revisions may roll back at this
boundary. Their monotonicity/uniqueness invariants are scoped to each uninterrupted
namespace lineage. Durable storage promises survive independently; an older
post-restore allocation is only an attempted takeover and is rejected against a
higher promise. Neither a fresh revision nor an arbitrarily large etcd revision
can lower that floor. Serving stays closed and the old serving/cache domain
stays present throughout: allocation never proves their exclusion or expiry.
The separate Takeover model checks the additional positive fence/recovery gates.

Safety checks exact policy CAS (including create-only zero), strictly increasing
registry revisions, exact allocation-policy revision, one winner per volume and
predecessor, epoch/term growth, configuration uniqueness, atomic matching
reservation, immutable complete history, storage-floor preservation and no
serving/cache authority. Eight negative controls independently remove policy
CAS, registry monotonicity, allocation-policy compare, grant compare, reservation
absence, predecessor epoch floor, the no-serving boundary, or restore's retention
of storage promises. They are intentional mutations, not protocol findings.
Six witness controls demand contention with a stale pending predecessor,
committed-lost-reply reconciliation, an allocation after restart, both reduced
and fresh restore with a lower allocation blocked by a higher storage promise,
and a successful increasing policy replacement.

These are bounded API/contract abstractions, not refinement evidence for etcd,
Raft, TLS/RBAC, canonical bytes, UUID randomness, counter exhaustion, policy
validation, watch/compaction behavior or real storage promise persistence. The
installed configuration UUID lies outside the finite candidate pool. One
fixed recovery generation and admitted placement are assumed. Storage promise
handling is an external boundary with one scalar floor per volume, not a
majority, exact-history conflict check or takeover implementation. Arbitrary
snapshot contents, repeated restores, generations, dependent volume closures,
policy emergency transitions and runtime cache/fence behavior remain outside
these bounds. Exhaustive TLC results also rely on finite fingerprints without
distinct-state collisions.

### Recorded coordination verification

All nineteen final profiles completed locally on 30 October 2026 against module
SHA-256 `55be1c1a9b883a6e7f17db2b271ed5af8b8106baf0906c25d15a9f123d898d87`, using the pinned jar,
512 MiB heap, one CPU/worker and three-minute per-profile deadline. All five
positive graphs were exhausted with zero queued states. Their runtimes were
30 s, less than 1 s, 15 s, 45 s and 61 s respectively; none timed out. Negative
and witness runs stop at the required counterexample, so their queued states
need not be zero. Depth means complete graph depth for positives and trace
length for intentional counterexamples.

| Configuration suffix | Generated | Distinct | Depth/trace | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `Safety` | 1,846,073 | 431,309 | 10 | 0 |
| `Policy` | 9 | 7 | 3 | 0 |
| `Crash` | 903,109 | 217,161 | 13 | 0 |
| `Restore` | 2,891,581 | 700,704 | 18 | 0 |
| `FreshRestore` | 3,724,729 | 967,680 | 19 | 0 |
| `NegativePolicyCAS` | 2 | 2 | 2 | 12 |
| `NegativeRegistry` | 2 | 2 | 2 | 12 |
| `NegativePolicyRace` | 780 | 480 | 4 | 12 |
| `NegativeGrantCAS` | 894 | 432 | 5 | 12 |
| `NegativeReservation` | 862 | 421 | 5 | 12 |
| `NegativeEpoch` | 848 | 494 | 5 | 12 |
| `NegativeAuthority` | 20 | 20 | 3 | 12 |
| `NegativeRestore` | 53,333 | 21,450 | 9 | 12 |
| `WitnessCompeting` | 9,462 | 4,638 | 7 | 12 |
| `WitnessUnknown` | 160 | 124 | 4 | 12 |
| `WitnessRestart` | 3,138 | 1,545 | 5 | 12 |
| `WitnessRestore` | 1,110,597 | 344,441 | 13 | 12 |
| `WitnessFreshRestore` | 1,731,235 | 496,958 | 14 | 12 |
| `WitnessPolicy` | 2 | 2 | 2 | 12 |

Actual `mage tlaCoordination`, `mage tlaCoordinationNegative` and
`mage tlaCoordinationCoverage` invocations all exited zero. The mutation target
verified all eight `Safety` violations; the coverage target verified all six
`WitnessAbsent` violations with `Safety` retained first. Tagged Mage compilation,
vet, errcheck and target discovery also passed sequentially using
`GOMAXPROCS=2`, `GOFLAGS=-p=1` and a private `/tmp` directory. Their outer argument,
log and exit receipts are in `.cache/tla/Coordination-mage-checks-6_imjq98`.
`.cache/tla/coordination-ox3-receipts.json` indexes every exact final child
snapshot/log/hash/argument/exit directory; the public target logs also list them.

The initial public positive invocation is preserved separately in
`.cache/tla/Coordination-mage-checks-zpf1j83h`. Its larger fresh-restore projection
allowed an unrelated pre-restore policy replacement and hit the fixed 180-second
wall deadline. `.cache/tla/CoordinationFreshRestore-2527002942` retains that exact
source/configuration, state, log and Java exit `-1` (`signal: killed`), with no
pass claimed. The last emitted progress showed 2,746,039 distinct states and
1,381,458 queued states. The final restore projection omits that pre-restore
policy-write cross-product; Safety/Policy still cover it. All nineteen final
profiles were then rerun together against the same final module bytes above.
This resource-bound projection adjustment is not a protocol finding. No genuine
protocol defect was identified, and no `internal/coord` behavior was changed.
No live etcd, lab, VM, SSH, FUSE, fence, snapshot or production operation occurred.

## Immutable local checkpoints (`qx3`)

`Checkpoints.tla` models the implemented local publication/reclamation contract in
[Checkpoints.md](../../docs/spec/Checkpoints.md). It grants no service integration,
retention authority or infrastructure permission. Run sequentially:

```sh
mage tlaCheckpoints
mage tlaCheckpointsNegative
mage tlaCheckpointsCoverage
```

Each invocation uses the pinned TLC 1.8.0 jar and preserves private executed
module/configuration snapshots, hashes, exact arguments, resource bounds, output
and actual Java exit receipts under `.cache/tla/`. Each profile uses one worker,
one active CPU, 512 MiB heap and a three-minute wall limit. Positive profiles must
exhaust the finite graph: no depth/state constraint, symmetry reduction or
incomplete-search pass is used. Negative profiles require actual `Safety`
violations with exit 12; witnesses keep `Safety` first and require only
`WitnessAbsent` to fail with exit 12.

The source has two closed segments and one open required suffix, with 17 exact
symbolic frame bytes. The first cut ends at SEAL 11, the second at SEAL 15.
VOLUME_INIT and INSTALL represent selected effects; allocation/create attempts,
request/session claim, prepare/decision, configuration/authority and released
lifetime evidence are independently named unselected bytes. Every frame,
including both OPEN/SEAL chains, remains in the baseline's exact genesis prefix.
UUID and payload symbols denote exact identities/bytes, without a hash collision
or cryptographic implementation claim. The structural chain and SEAL verification
are trusted input predicates here; the journal codec/chain scanner is not
reimplemented. Source append, arbitrary corruption, payload I/O, cross-home
closure and distributed replication are outside this model.

The transition system permits at most two capture/publication attempts and two
crashes. Capture, independent baseline durability, manifest durability, CURRENT
rename, CURRENT parent sync, fresh retention acquisition, durable reclaim boundary,
ordered unlink and each unlink directory sync are separate actions. A crash at
any edge independently keeps or loses an unsynced CURRENT rename and the pending
unlink, preserves completed barriers and drops the live lease. Retrying requires
a fresh lease; CURRENT is re-synced before a reclaim boundary becomes durable.
Immutable orphan/artifact bodies are abstracted to retained values and do not
authorize reclamation. This is syscall barrier ordering, not FreeBSD/ZFS power
loss evidence. No fairness, liveness or arbitrary repeated-checkpoint proof is
claimed.

`Safety` checks complete byte-identical sealed published archives and matching
payload/catalog bytes, durable published coverage before even an unsynced unlink,
ordered removal, independent allocation exclusion for archived segment IDs and
permanent object reservations, accepted suffix identity uniqueness and genesis
preservation for the separate `fsservice.New` startup mode. Complete retention
and authority are trusted successful external lease actions; an unavailable or
unknown provider has no acquisition transition. Selection authority, proof
authentication, lease expiry/concurrency, resource admission and external evidence
validation remain implementation obligations. The explicit genesis profile may
publish checkpoints but cannot trim its original source stream.

| Negative suffix | Deliberately removed requirement |
| --- | --- |
| `Coverage` | Unlink after capture, before durable publication/retention |
| `Archive` | Preserve only selected effects, dropping original evidence bytes |
| `Segment` | Allocate a segment ID after its original file was trimmed |
| `Reservation` | Reuse an external or unselected creation-attempt reservation |
| `Payload` | Accept independent payload bytes differing from the catalog |
| `Seal` | Accept a Through cut ending on the open suffix's write |
| `Genesis` | Trim a source still consumed by genesis-only startup |
| `SourceIdentity` | Accept an imported suffix reusing an archived segment ID |

Witnesses cover complete two-segment reclamation, restart after capture, restart
at the unsynced CURRENT rename, restart at the first unsynced unlink followed by
complete reclamation, two publications with an extending second cut, successful
fresh allocation after trimming while archived/external collisions stay excluded,
and checkpoint publication with genesis source intact. These searches establish
concrete reachability, not positive exhaustion.

### Confirmed implementation finding

Code inspection and a real focused regression exposed a missing archive/suffix
identity check in `segment.checkpointSource`. `VerifyFrames` rejected duplicate IDs
inside the archive, and `Recover` rejected duplicates inside the surviving source,
but after a trimmed file disappeared those independent scans could accept its ID
again in a later suffix OPEN. A valid predecessor SEAL and unchanged overlapping
bytes did not detect that reuse. `VerifyCheckpointSource` now compares each
surviving OPEN's ID and first position against the archive before returning;
`OpenCheckpointSuffix`, checkpoint Publish/Recover/Trim share this check. An
identical surviving archived segment remains legal. The specification explicitly
states the check. Allocators must still exclude archived IDs before writing.

`TestCheckpointRejectsArchivedSegmentIdentityReuse` constructs a real sealed
archive, durably unlinks its source segment, creates a valid predecessor-linked
suffix with the same segment ID, and checks both public verification entry
points. Against the original implementation it failed with exit 1 because
verification returned nil; after the fix it passed with exit 0. Evidence is in
`.cache/tla/Checkpoints-identity-baseline-1uh1_olg` and
`.cache/tla/Checkpoints-identity-fixed-xuwmnjbk`. These commands used cached Go
dependencies, `GOMAXPROCS=2`, `GOFLAGS=-p=1` and a fresh private `/tmp` TMPDIR.
This bug is in checkpoint-aware local recovery, not the current genesis-only
`fsservice.New` path; fresh-genesis native fixtures do not exercise it. There is
no daemon checkpoint/trim integration added here. Intentional mutation controls
are not additional protocol findings.

All 18 final profiles completed locally on 30 October 2026 against module
SHA-256 `ce73aa834eb3174e1e858a8e5903e048ff625130fe1eb34f8c7cb47ea51a644e`.
Every private source/configuration snapshot matches the final checked source.
The actual public negative, coverage and positive Mage targets exited zero,
taking 8.23, 8.61 and 5.32 seconds respectively. The positive profiles exhausted
their finite graphs with zero queued states and Java exit zero. Controls and
witnesses stopped at their required counterexamples with Java exit 12.

| Configuration suffix | Generated | Distinct | Depth | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `NegativeCoverage` | 7 | 7 | 3 | 12 |
| `NegativeArchive` | 34 | 21 | 5 | 12 |
| `NegativeSegment` | 224 | 97 | 9 | 12 |
| `NegativeReservation` | 5 | 5 | 2 | 12 |
| `NegativePayload` | 34 | 21 | 5 | 12 |
| `NegativeSeal` | 64 | 37 | 5 | 12 |
| `NegativeGenesis` | 114 | 64 | 8 | 12 |
| `NegativeSourceIdentity` | 188 | 99 | 9 | 12 |
| `WitnessReclaim` | 2,147 | 879 | 11 | 12 |
| `WitnessCaptureCrash` | 46 | 23 | 4 | 12 |
| `WitnessRenameCrash` | 282 | 123 | 7 | 12 |
| `WitnessUnlinkCrash` | 7,651 | 2,966 | 14 | 12 |
| `WitnessSecond` | 15,094 | 5,522 | 17 | 12 |
| `WitnessCollision` | 3,336 | 1,360 | 12 | 12 |
| `WitnessGenesis` | 211 | 93 | 6 | 12 |
| `Safety` | 2,957 | 1,036 | 22 | 0 |
| `Faults` | 115,221 | 32,128 | 30 | 0 |
| `Genesis` | 6,117 | 2,064 | 19 | 0 |

The final receipt index is `.cache/tla/checkpoints-qx3-final-receipts.json`;
the actual public target outer logs/exit receipts are in
`.cache/tla/Checkpoints-tlc-final-0bprpl6m`. Each indexed child retains its exact
executed source/configuration, jar/source hashes, arguments, resource bounds,
output and actual Java exit. Earlier exploratory negative runs are preserved in
`.cache/tla/checkpoints-qx3-development-history.json`. That first batch correctly
failed when TLC rejected a model representation error: empty payload symbols were
strings while populated payload symbols were tuples, causing exit 76 during set
comparison. The corrected model uses tuples consistently. This was a model
correction, not a protocol finding or successful negative control.

The final owning-package tests (`internal/journal/segment`, `internal/checkpoint`,
`internal/apply`), tagged Mage compilation, tagged vet, tagged errcheck and actual
Mage discovery all passed; outer logs and exit receipts are in
`.cache/tla/Checkpoints-final-commands-ennqf3h0` (commands 00–04; command 05 is the
superseded failed negative batch). The updated segment regression additionally
checks that an unchanged surviving archived segment is still accepted.
Go/Mage commands ran sequentially with `GOMAXPROCS=2`, `GOFLAGS=-p=1` and a fresh
private `/tmp` TMPDIR per command. `git diff --check` passed. No broad runtime Go
suite, unrelated model, lab, VM, SSH, FUSE, snapshot, production-data or
infrastructure operation ran. Exhaustive TLC evidence remains conditional on
finite fingerprints, not a collision-free proof for arbitrary bounds.

The merged checkpoint change also passed the full root-module Go suite
(`go test -p 1 -count=1 -timeout=120s ./...`), Linux/FreeBSD Mage builds,
whole-module FreeBSD cross-build, vet, errcheck, lint and tagged Mage checks.
All nine command receipts record exit zero in
`.cache/tla/Checkpoints-main-merge-gates-tok4u8k6`; the full Go suite completed
in 190.85 seconds using private `/tmp` scratch directories. The checkpoint
TLC/development/regression evidence was retained under the main `.cache/tla/`
with its original directory names. These local checks confer no native mount
or infrastructure acceptance.

## Handle lifetime and reclamation model (`px3`)

`Handles.tla` models the local service contract in
[Handles-and-locks.md](../../docs/spec/Handles-and-locks.md). The projections run
with `mage tlaHandles`, deliberate defects with `mage tlaHandlesNegative`, and
reachability controls with `mage tlaHandlesCoverage`. Each handles profile has a
three-minute wall limit, one worker/CPU and 512 MiB maximum heap. The runner
retains the executed module/configuration snapshots, exact argv, source/checker
hashes, log and exit receipt in a private `.cache/tla/Handles*` directory. It uses
the pinned TLC 1.8.0 jar described above. A timeout is a failure.

`Lifetime` checks one regular object with one independent lookup and open
obligation, sharing a protected exact home pin. `Recovery` adds up to two crashes
and three serving generations. `Namespace` checks two initial regular objects, a
hard-link alias, rename replacement, unlink and creation of a fresh third object
at the old name, without crash. `NoVerifier` separately fixes the policy to absent
and checks that no sweep can obtain retirement authority. The root is separate
and permanently retained.
Acquisitions are bounded to one lookup/open per object/generation, and a drained
pin cannot be acquired again in that generation. The `WitnessPriorNew` search
uses the same three-generation bound to demonstrate selected prior release
references together with a new positively fenced release in one RECLAIM. These
are bounded projections, not an exhaustive combined namespace/two-crash model.

Append, protection/selection and apply are separate release and reclaim states.
A final combined drain retains its pin through protection; forgetting lookup
references cannot close an open, and closing an open cannot forget a lookup.
An unprotected append supplies no replay authority. Restart replays the exact
selected records, retains active old pins and their external obligations, and
changes the serving generation without fencing any old descriptor/cache path.
Only independent positive exclusion clears those old obligations. The retirement
lease serializes one cleanup against namespace/lifetime changes. Its proof binds
the current generation and metadata revision; object and reference-ledger
revision advances are represented by one shared counter in this projection.

Namespace names retain revision history even when their targets are removed.
Object allocation reservations and retirement tombstones survive payload deletion.
The safety oracle requires the original allocation payload tag, immutable handle
targets, nonreused IDs, unambiguous name revisions, complete selected release
references, no remaining pins/lookup/open obligations, zero links and an empty
reference ledger before reclamation. Here link counts and ledgers are derived
from the same protected namespace image. Foreign-home ledgers, directory payload
reclamation, real journal decoding and checkpoint/source trimming are outside
this model.

Busy and WouldBlock responses retain the payload and pins. With an absent
verifier, authorization is disabled for the entire profile; a dedicated witness
requires an old pin and payload to remain retained after a sweep request.
Uncertain append/protection/apply failures block the service and preserve state;
recovery uses a fresh image rather than synthesizing an empty payload. The model
represents retirement authentication, retention coverage and old-cache fencing as
trusted inputs, not implementations. It does not prove a production retirement
verifier, distributed serving/fencing authority, real FUSE/9p/mmap/lock behavior,
POSIX credentials, byte I/O, write/access-mode/chmod behavior, filesystem crash
consistency, arbitrary reference counts or progress under failures. No liveness
property is claimed.

Mutation controls remove the combined-drain guard, old-generation fence,
protection-before-release, prior-release inclusion, stable rename handle target,
allocation tombstone, monotonic name revision or preservation on uncertain
cleanup. They must produce `Safety` violations with exit 12. Witness controls
retain `Safety` first and require `WitnessAbsent` violations for independent
reference drains, retained Busy/WouldBlock/no-verifier resources, replacement
with both old descriptors open, old pins after restart, prior plus new releases,
release-only crash orphans, later authorized orphan cleanup and all four sides
of release/reclaim protection. Intentional mutation failures are controls, not
protocol findings.

### Recorded handle verification

All 23 final-source profiles completed locally on 30 October 2026 against module
SHA-256 `7e94cff21444f53c3349f5c3358c5498a4d30aa0881a281203ecff23ca8e2d3c`,
using the pinned TLC 1.8.0 jar and the 512 MiB/one CPU/worker bound. The four
positive profiles exhausted their queues with no errors. Eight negative controls
produced their expected `Safety` violation and eleven reachability controls
produced their expected `WitnessAbsent` violation, all with Java exit 12. No
profile timed out or required a heap increase.

| Configuration suffix | Generated | Distinct | Depth | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `Lifetime` | 281 | 250 | 14 | 0 |
| `Recovery` | 490,022 | 365,437 | 34 | 0 |
| `Namespace` | 114,811 | 79,470 | 31 | 0 |
| `NoVerifier` | 3,403 | 2,493 | 16 | 0 |
| `NegativeDrain` | 38 | 32 | 5 | 12 |
| `NegativeFence` | 782 | 596 | 8 | 12 |
| `NegativeProtection` | 17 | 14 | 4 | 12 |
| `NegativeReleaseProof` | 170 | 147 | 9 | 12 |
| `NegativeRetarget` | 24 | 21 | 3 | 12 |
| `NegativeReuse` | 4,959 | 2,758 | 7 | 12 |
| `NegativeNameRevision` | 46 | 32 | 3 | 12 |
| `NegativeFabrication` | 17 | 14 | 4 | 12 |
| `WitnessDrains` | 1,235 | 937 | 9 | 12 |
| `WitnessRetain` | 358 | 292 | 7 | 12 |
| `WitnessNoVerifier` | 130 | 111 | 6 | 12 |
| `WitnessReplacement` | 1,066 | 575 | 6 | 12 |
| `WitnessOldPin` | 162 | 140 | 6 | 12 |
| `WitnessPriorNew` | 199,384 | 138,046 | 18 | 12 |
| `WitnessOrphan` | 342 | 281 | 7 | 12 |
| `WitnessSweep` | 3,710 | 2,810 | 11 | 12 |
| `WitnessBeforeRelease` | 59 | 52 | 5 | 12 |
| `WitnessBeforeReclaim` | 209 | 172 | 6 | 12 |
| `WitnessAfterReclaim` | 440 | 347 | 7 | 12 |

Actual public `mage tlaHandles`, `mage tlaHandlesNegative` and
`mage tlaHandlesCoverage` invocations returned zero in 38.78, 9.19 and 25.43
seconds respectively. Their outer command, environment, log and exit receipts
are `.cache/tla/Handles-mage-checks-mtrihclx`; each child also retains its exact
executed source/configuration, hashes, argv, log and explicit exit status. The
index `.cache/tla/handles-px3-receipts.json` maps every table row to its private
`Handles*` evidence directory. Depths for deliberately stopped controls describe
the searched prefix, rather than an exhausted graph. TLC fingerprint collision
limits apply as described above; these are bounded model results, not an
arbitrary-size mathematical proof.

The final retention witnesses acquire an open, unlink, crash/restart with its
old pin intact, then receive Busy/WouldBlock or an absent-verifier response while
the pin is actually present. The orphan witness unlinks before protecting the
final release, crashes before RECLAIM and recovers the retained orphan. Its
separate sweep witness then obtains new retirement authority and reclaims it.
The prior/new witness reaches generation 3 with one previously selected release
and a second active old pin, positively fences that pin, protects its release
and includes both exact references in RECLAIM. The replacement witness keeps
both source and replaced descriptors open while alias/rename/new-name creation
preserve the original allocation targets and payloads.

Initial verification against module SHA-256
`9ae665c03360df5fa33703d76fcdd0548a6fa1f774c7a27afe1fce2e7c36ee40`
also passed its public targets, but post-run trace inspection exposed witness
undercoverage: retention responses could precede pin acquisition, and the orphan
predicate permitted unlink after restart. Observations now record pins present
at the response, and the orphan predicate requires an actual recovered orphan.
Those historical snapshots and weaker traces remain in
`.cache/tla/Handles-mage-checks-vz2c3d2o` and
`.cache/tla/handles-px3-initial-receipts.json`; they are not substituted for the
final-source results above. An earlier preparation refinement also separated the
fixed absent-verifier profile from a nondeterministic response alongside enabled
authorization. These were model coverage issues, not protocol findings.

Tagged Mage compilation (`go test -tags mage -run '^$' .`), tagged `go vet`,
`errcheck` and Mage discovery passed with `GOMAXPROCS=2`, `GOFLAGS=-p=1` and
private `/tmp` Go temporary roots. Their exact commands and terminal zero exits
are retained in `.cache/tla/Handles-mage-checks-vz2c3d2o`; the Go runner bytes were
unchanged by the subsequent model-only refinement. No service runtime suite,
normal/takeover model rerun, lab, VM, SSH, FUSE or kernel operation was performed.
Comparison with the existing service/storage/apply implementation established no
genuine protocol or implementation finding requiring a change to
`Handles-and-locks.md` or `internal/`.

## Transport Endpoint incarnation model

Task `rx3` adds `Transport.tla` for
[Transport.md](../../docs/spec/Transport.md) and `internal/transport`. Run
`mage tlaTransport`, `mage tlaTransportNegative` and
`mage tlaTransportCoverage`. The runner uses the pinned TLC 1.8.0 jar and SHA-256
above, one CPU/worker, 512 MiB heap and a three-minute wall deadline per profile.
Private executed module/configuration snapshots, hashes, exact arguments,
bounds, output and explicit exit receipts remain in `.cache/tla/Transport*-*/`.
Positive graphs must finish with exit zero and no queued states. Negative
controls require exit 12 for `Safety`; witnesses retain `Safety` first and
require exit 12 for `WitnessAbsent`. Parser errors, timeout, launch failure and
incomplete searches are not passes.

The model has one local Endpoint, one admitted peer, two symbolic nonzero peer
incarnation UUIDs, two concurrent incoming handshake slots, and control/live/bulk
classes. UUIDs have no order. `CheckHello` and final `Install` are independently
scheduled mutex-protected steps. A checked handshake can be abandoned before
installation and has not yet pinned the peer. Each incoming data handshake names
the exact control session it started with. Losing control closes all established
classes and identified handshakes; losing live/bulk leaves control intact.
Raw incoming sockets can remain unidentified across a peer-specific operation,
then must pass current admission, incarnation and session checks. Registry
replacement and a new Endpoint close every pending socket.

`TransportSafety` permits at most two successful control installations, one
expectation installation and one strictly newer same-cluster registry
replacement, in any order; it does not restart the Endpoint.
`TransportRestart` permits two successful control installations, one expectation
installation and one new Endpoint, without registry replacement. These budgets
bound the entire search rather than resetting on restart. Data sockets may be
opened/lost repeatedly in the finite graph. One representative established
socket per class projects class-wide closure; arbitrary counts of duplicate
live/bulk sockets and interactions between different peers are outside the
checked bounds. There is no depth/state cutoff, fairness or liveness claim.

An independent reference pin changes only on first successful installation,
explicit externally reconciled `ExpectIncarnation`, or a new Endpoint. Connect,
disconnect and registry replacement must preserve it. Every open class must
match that reference, the current control session and the latest expectation
installation, including when the expected UUID is unchanged. Revocation must
survive connect, disconnect and `ExpectIncarnation`. As explicitly allowed by
`Endpoint.InstallRegistry` and Transport.md, a valid newer registry resets
revocation; a new Endpoint also starts without in-memory revocations. Thus the
revocation invariant is scoped to the registry/Endpoint authority context,
not an assertion that administrative registry replacement preserves revocation.

No transport operation grants serving rights. A separate modeled `Reconcile`
action represents successful external protocol reconciliation, whose correctness
is assumed here. A new Endpoint clears that result and remains RECOVERING even
after a successful handshake until that separate action occurs. The restart
witness deliberately accepts incarnation 1 after the previous Endpoint pinned
incarnation 2: UUIDs are not ordered and the new Endpoint has no durable evidence
of prior peer lifetimes. This demonstrates the in-memory pin's anti-rollback
limit; it does not model durable promises, accepted history, fencing or safe
protocol recovery.

Seven deliberate mutations allow a connecting UUID to overwrite a known pin,
forget a pin on disconnect or registry replacement, retain old classes across
an expectation installation, clear revocation on expectation installation,
grant serving on expectation installation, or grant serving on Endpoint restart.
They must produce real safety counterexamples and are controls, not findings.
Seven witnesses require: a fresh same-incarnation session after disconnect and
rejection of a different UUID; registry replacement after revocation retaining
the pin while resetting revocation; all three classes followed by a changed
expectation, old-incarnation rejection and new control; all classes closed even
for an unchanged expectation; revocation surviving expectation installation;
new-Endpoint forgetting followed by authentication and separate protocol
reconciliation; and an identified pending handshake invalidated before the new
expected incarnation connects.

Exact envelope parsing is intentionally left to the existing Go decoder,
header/identity/class/length/trailing-byte tests and decoder fuzz target.
A symbolic invalid-frame action would repeat those local tests without adding
state-machine coverage. This model assumes validated static admission,
addresses, cluster/registry greetings, finite limits and full handshake bytes;
it does not prove encoding, sockets, cancellation/deadline scheduling, writers,
queues, callbacks, cryptography, deployment WireGuard assumptions or arbitrary
network faults. It abstracts a completed local socket closure as one transition.
No socket, lab, VM, SSH, WireGuard, FUSE or production operation is involved.

### Recorded transport verification

All sixteen final profiles completed locally on 30 October 2026 against module
SHA-256 `b6eebc97e3195dc7c5bcaeb1fff992b4ae27ae5c8edd7fabec0e43c1f51d1b6d`.
Every executed module/configuration snapshot was compared with the final source;
the source was frozen for this entire batch. Actual `mage tlaTransportNegative`,
`mage tlaTransportCoverage` and `mage tlaTransport` invocations all exited zero,
taking 7.28, 9.44 and 5.08 seconds respectively. Each child used the pinned jar,
one CPU/worker and 512 MiB heap, with a three-minute wall deadline. Both positive
graphs finished with zero queued states. Negative and witness profiles stop at
the required counterexample; their queued states need not be zero. Depth is the
complete graph depth for positives and trace length for controls.

| Configuration suffix | Generated | Distinct | Depth/trace | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `NegativeOverwrite` | 310 | 102 | 5 | 12 |
| `NegativeDisconnect` | 131 | 48 | 5 | 12 |
| `NegativeRegistry` | 186 | 68 | 5 | 12 |
| `NegativeClasses` | 260 | 91 | 5 | 12 |
| `NegativeRevocation` | 41 | 29 | 3 | 12 |
| `NegativeAuthority` | 7 | 7 | 2 | 12 |
| `NegativeRestart` | 7 | 7 | 2 | 12 |
| `WitnessDisconnect` | 6,774 | 1,466 | 10 | 12 |
| `WitnessRegistry` | 21,032 | 4,042 | 11 | 12 |
| `WitnessExpect` | 100,343 | 13,833 | 16 | 12 |
| `WitnessSame` | 21,095 | 3,434 | 11 | 12 |
| `WitnessRevoked` | 272 | 100 | 5 | 12 |
| `WitnessRestart` | 9,464 | 2,012 | 9 | 12 |
| `WitnessPending` | 1,601 | 610 | 7 | 12 |
| `Safety` | 214,047 | 23,560 | 20 | 0 |
| `Restart` | 221,780 | 24,594 | 20 | 0 |

The receipt index `.cache/tla/transport-rx3-final-receipts.json` records every
exact final child directory, module/configuration hashes, counts and Java exit.
Outer argument, environment, log and exit receipts are under
`.cache/tla/Transport-mage-final-n8hq5wla/`; each indexed child retains executed
source/configuration, jar/source hashes, arguments, bounds, output and exit.
Tagged Mage compilation, tagged vet, errcheck, target discovery, gofmt and
`git diff --check` passed. Go/Mage commands ran sequentially with
`GOMAXPROCS=2`, `GOFLAGS=-p=1` and a fresh private `/tmp` directory per command.
No runtime Go test or unrelated TLC model was run for this task.

Development receipts are preserved separately. The first negative batch in
`.cache/tla/Transport-mage-final-7fzv7_az/` stopped at an under-specified successor
(Java exit 75) caused by a missing pair of parentheses in the serving mutation.
It is not a passing batch. The corrected intermediate batch under
`.cache/tla/Transport-mage-final-1uky4w07/` passed, then self-review strengthened
the changed-expectation witness to require all three classes still belong to
incarnation 1 immediately before expecting 2. The former event sequence could
also witness an unchanged 2-to-2 installation. Likewise, the final pending and
same-expectation witnesses require their relevant resources still present at the
expectation call. These are model corrections/coverage improvements to existing
requirements, not genuine protocol findings. All sixteen profiles were rerun
against the final source after the last change. No transport implementation or
normative specification behavior was changed because no actual defect was found.

These are bounded contract checks, not a refinement proof of the Go code or a
claim of distributed service readiness. As with the other TLC models, exhaustive
exploration relies on finite fingerprints without distinct-state collisions.

## Successor all-origin commitment model (`dz3`)

`AllOrigin.tla` is a separate bounded model of the coordinated all-origin
contract in [Replication-protocol.md](../../docs/spec/Replication-protocol.md).
The v1 modules, configurations, golden bytes and recorded results above keep
exactly their old scope. This model supplies no implementation, lab, FUSE,
production-readiness or arbitrary-bound proof.

Run selected profiles, or one sequential group, from the repository root:

```sh
python -B spec/tla/check_all_origin.py AllOriginOverwrite AllOriginNegativePrepare
python -B spec/tla/check_all_origin.py --seconds 1200 --group safety
python -B spec/tla/check_all_origin.py --group negative
python -B spec/tla/check_all_origin.py --group witness
```

The standard-library runner requires the existing SHA-256-pinned TLC 1.8.0 jar
above; it does not download or install anything. `--unpinned-jar PATH` runs
another TLC jar for development only: every receipt then records `pinned:
false` and the jar's actual SHA-256, and such a run is never pinned evidence.
(On 2026-12-12 the upstream `v1.8.0` asset URL served a rolling nightly with a
different hash, so the pinned jar could not be fetched in the cloud.) Each process uses one worker,
one active processor and a 1 GiB heap. Its default 180-second wall limit is a
failure bound, never a state/depth cutoff or successful partial result. The
recorded three-origin and staged-recovery graphs need larger wall caps on this
host; the safety-group command above allows 1,200 seconds per profile. Sources,
configuration, command, source/config hashes, tool pin, counts, elapsed time and
actual process exit are saved together under `.cache/tla/AllOrigin-*`.
A positive profile requires completed exploration, exit zero and an empty queue.
A deliberate guard mutation requires a `Safety` counterexample and exit 12.
A reachability control requires a `WitnessAbsent` counterexample and exit 12;
that demonstrates one execution, not safety or fair eventual progress.

The installed admitted set is exactly S={A,B,C,X}; replica placement is
R={A,B,C}, so X is an outside origin. A is the sequencer, and B is the distinct
memory recipient for A-origin writes. Normal two-operation profiles use B/X as
origins; owner-origin profiles use A/X. `AllOriginThird` uses three origins
B/C/X, each with its own local sequence one. Ordered slots are assigned
independently of origin fragment identities. The local-position operators in
the module are explanatory notation; transition state represents each complete
origin fragment atomically. Per-frame contiguous append/sync, stream codecs and
segment integrity are assumed component boundaries, not newly proved here. No current normal-I/O path requires
remote-origin writes to become durable at A or B before publication.

The normal profiles exhaust the finite transition graph for overlapping writes,
two append orders and their fixed offsets, create/create, rename/unlink,
overwrite/truncate/zero-extension, chmod/write, and one atomic foreign-home
transaction bundle followed by a closure barrier/chmod. Most profiles contain
exactly two immutable requests. Truncate and third-origin profiles contain
exactly three; truncate fixes the causal overwrite/truncate/extend order.
Requests can otherwise win either grant order. The byte-sequence symbol `"0"`
denotes an abstract NUL byte for zero-fill. The model has one outstanding
grant, durable COMMIT or DECLINE, candidate/commit/result retention, selected
certificates, separately protected results, positive publication barriers and
reply delivery. An unresolved grant has no deadline or implicit abort action.
An exact request retry does not allocate a second identity/grant; conflicting
intent is recorded as a rejected observation.

The logical read oracle recomputes the selected prefix from the initial state
and immutable request semantics. Planning uses the published RAM view; backing
apply at old owner A and prospective owner C advances independently and may lag
every published write. Passive B/X apply is outside this small graph; their
frontends route reads to the owner. An optional async full-fragment copy to C
supplies one independent durable replacement source.
Observational flags are enabled only in witness configurations that need them;
semantic read checks still execute in every safety/negative graph.
Reads are observations from two admitted frontend domains, not reads from an
origin's stale backing tree. Publication requires both positive domain barriers;
the second domain additionally requires a positive writable-map exclusion.
Read/cache and foreign-transaction actions are abstract complete barriers and
complete bundles: this is not a proof of kernel invalidation, mmap exclusion,
transaction prepare graphs, namespace syscall coverage or cross-volume runtime
atomicity. Missing modeled foreign dependencies gates retention and recovery.

`sent`, `emitted` and `learned` keep source durable assertions, ACK emission and
ACK observation separate. Emission owns the exact candidate bytes; delivery may
be delayed indefinitely, duplicated or never scheduled. Loss is represented by
continued nondelivery, not a bounded reliable queue. Selected/result/publication
and final replies may likewise remain unobserved indefinitely. RAM loss never
atomically clears another node's learned receipts or network ACKs. Only the
explicit later knowledge/pin checks reject discontinuous sessions. Remote A
selects from its own retained commit; owner-origin selection uses B's historical
ACK. An ACK does not establish current physical remote RAM after an unobserved
crash. The lost-RAM-plus-origin-disk-loss control intentionally reaches a chosen
history with no surviving source; safety does not falsely assert loss-free
recovery in that accepted durability gap.

`AllOriginOwner`, `AllOriginOwnerLoss`, `AllOriginRestart` and
`AllOriginOutsideLoss` bound one
configured RAM loss, at most one configured disk loss and one X-origin restart.
Restart never makes a new UUID sufficient: X needs positive exclusion of its
old lifetime, preserved disk, the still-running A ledger, reconciliation and an
explicit new incarnation pin before normal participation. Replacing A or its
bound B uses the closure transition instead. The fault budgets are maxima;
all shorter and fault-free executions remain included.

Crash recovery and cooperative handoff are separate bounded component graphs,
with the following initial fixtures. Slot 1 is B-origin, COMMIT, selected,
result-protected and published; slot 2 is X-origin. Source fragments remain at
their original origins, A owns the RAM projection and both A/C backing cuts are
zero. The published and replied fixtures also include slot 2 in that projection.

| Seed / recovery profile suffix | X's durable choice/fragment | Selected cut | Visible cut | External reply history |
| --- | --- | ---: | ---: | --- |
| `staged` / `Staged` | Grant only; no durable choice | 1 | 1 | None |
| `decline` / `Decline` | Durable DECLINE; result absent | 1 | 1 | None |
| `pending` / `Pending` | Durable COMMIT; selection/result unknown | 1 | 1 | None |
| `result` / `Result` | Durable COMMIT and protected result | 2 | 1 | None |
| `published` / base `Recovery` | Complete COMMIT/result | 2 | 2 | Lost/unobserved |
| `replied` / `Replied` | Complete COMMIT/result | 2 | 2 | Both replies completed |

The result-protected-but-unpublished boundary is checked separately rather than
assumed equivalent to either published or uncertain COMMIT. Witnesses require
actual A RAM loss at each specified boundary, actual positive exclusion and A
recovery-only reporter restart, followed by a read on the activated owner.
Undecided absence resolves only after X's sealed report, while DECLINE preserves
its exact irrevocable NO_EFFECT result. COMMIT is adopted and reprotected even
when selection/result was unobserved. Historical chosen/replied state is an
external oracle; it cannot supply replacement source coverage.

These fixtures check only the displayed B-then-X incoming states and their full
subsequent finite closure graphs. Normal and fault profiles separately explore
the complete fresh grant-to-reply pipeline and phase-arbitrary configured losses.
Their conjunction is **not a full ordinary-to-recovery composition proof** for
all incoming states, all origin orders or arbitrary operation/dependency graphs.
Establishing the mapping from every runtime incoming state to such boundary
classes remains a refinement/composition obligation.

The transition graphs use the same complete S inventory,
positive old-domain exclusion and sealed reports. A missing report is replaceable
only with a sealed complete issued-grant frontier plus exact surviving coverage
of every grant/choice/dependency for that origin. Silence, a placement majority,
a selected-cut maximum, new epoch or physical fence alone does not supply these
facts. `archive` means a verified complete durable collector/source copy on B,
separate from C's storage state. Sealed reports preserve their exact bytes and
RAM obligations can be persisted there before a voluntary close. Reports are
not empty-tail inferences from an unavailable host. After positive exclusion,
an intact disk may be surveyed by an explicit fresh recovery-only reporter;
that does not restore normal eligibility or A's lost RAM grant frontier.
A missing origin's own unreported disk cannot count as its equivalent source. Recovery can conservatively adopt a durable COMMIT whose
selection/result was unobserved, and resolve a closed proven unchosen grant to
NO_EFFECT. New grants and owner publication stop when the sequencer acknowledges the
transition gate (or is already physically down). Existing origin choices,
receipts and old PUBLISHED replies can still complete until that origin's own
positive close or known session revocation; a global flag does not stand in for
remote crash knowledge. Crash activation materializes the recovered graph durably
at distinct B/C. Cooperative handoff transfers the complete projection and preserves closed
origin/source coverage; it can serve on C before C has persisted/applied the
new suffix. This model stops issuing new grants after that one activation.
Demand counters, policy hysteresis and continued new-authority operation belong
to the later handoff/runtime tasks.

There are no state constraints, symmetry reductions, depth cutoffs or
simulation-only passes. No liveness, finite latency, failure detector, arbitrary
membership, real codec/hash/credential validation, torn-write recovery,
checkpoint/GC or unbounded workload proof is claimed. Complete finite TLC
exploration remains conditional on fingerprint collisions not hiding a state.
The `*Witness*` controls establish that the positive graph actually serves two
origins from RAM before disk apply, preserves concrete append/permission/truncate
results, permits protected decline, excludes staged data, retains uncertain
retries, admits delayed ACKs after unobserved loss, blocks incomplete surveys,
recovers complete distributed sources and permits handoff before new-owner disk.
The `*Negative*` controls independently remove prepare/commit, result, barrier,
read-cut, planning-cut, single-grant, distinct-host, dependency, positive-close
and survey gates. The survey mutation requires actual A RAM loss, X disk loss
and all physical exclusions before it tries to invent missing recovery data.

`AllOriginBlockedRecovery` pairs the general blocked-survey reachability control
with a complete safety graph for the published B/X seed, one possible A RAM
loss, one possible X disk loss, crash exclusion/report/reporter-restart races,
and `Bug="none"`. The fault bounds are maxima, so all fault-free/shorter paths
are also included. `AllOriginWitnessBlocked` alone can show an incomplete survey
before either configured fault occurs; it is not evidence that both faults
actually happened or that all other reports had already arrived. The paired
positive profile supplies exhaustive checking of that exact component fault
scope, including missing X coverage and independently preserved equivalents.

### RC06 extension (`kz4`): pair choice, partner replacement, return, cold boot, loss

Task `kz4` (RC06 of the recovery split, 2026-12-12) adds two constants and five
component graphs for the `fr3` and `gr3` addenda in
[Takeover.md](../../docs/spec/Takeover.md#promotion-partner-replacement-and-returning-owner-fr3).
Every pre-existing configuration sets `PairA = "atomic"` and `After = "none"`,
which keeps its dz3 behavior exactly: the new actions are disabled and the
modified guards reduce to the old ones. The regression runs reproduce the
recorded generated and distinct counts of all 21 old positive graphs.

- **`PairA`** is the prospective A'. `"atomic"` is the dz3 abstraction (B and
  C receive the selected graph inside `Activate` and serve at once). `"B"` or
  `"C"` orders the pair: `Activate` installs the selected graph but copies
  nothing; `Materialize(n)` makes each of A' and B' durable from the surveyed
  sources, and `ApplyNew` applies at A' from its own copy. Reads at the new
  owner are gated on `ServeReady` (both pair members durable, A' applied) and
  observe A''s applied tree, not the abstract view. The old A is never
  eligible as A'. This replaces the fixed B/C write at the old line 572.
- **`Transition = "partner"`** is the partner replacement profile with a
  continuous A: B loses RAM, A gates owner-origin grants once it knows, and
  `InstallPartner` installs B' = C only when every unpublished slot is
  owner-origin with A's durable choice. B' receives A's durable ledger for the
  head slot, and old-B acceptances (learned, emitted, stamp) stop counting, so
  selection and publication of the head need B''s own retention. `Memory`
  reads the `partner` variable for this reason only.
- **`After = "return"`** lets the former A rejoin after activation:
  `ReturnA` (RECOVERING), `ClassifyReturn` (records its divergent suffix: staged
  owner-origin frames the successor resolved NO_EFFECT), `CatchUpReturn` (only
  after the new pair is ready). It ends as a passive replica.
- **`Transition = "reboot"`** is a cold boot of every node at once
  (`RebootAll`: RAM lost everywhere, disks intact, A's grant frontier lost).
  The restart order is the free interleaving of `Exclude`, `RecoverReporter`
  and `Report`, recorded in `bootOrder`, so TLC checks all 24 orders and every
  partial order of reports. Activation still needs the complete survey; the
  cut is a function of the evidence only.
- **`After = "loss"`** adds `AcceptLoss`: only from a survey that cannot
  activate, with every old launch excluded. It selects the longest recoverable
  prefix of the grant order, records the rest in `lostOps` without changing
  their choices, resets any applied tree past the cut (preserved aside, fresh
  root), and installs generation 1 in storage (`gen`) and in the registry
  (`regGen`). `RestoreRegistry` rolls the registry back to generation 0, as an
  etcd snapshot restore can. `OldRequest` presents an old-generation (tag-1)
  identity; it must be refused for good.

`ExtSafety` (part of `Safety`) adds: no old-generation identity admitted after
a loss; lost slots only in generation 1 and never selected; after activation
the old A never serves; the preserved divergent suffix stays on A's disk and
unadopted. The read check additionally requires the pair to be durable.
`AcceptLoss` also records an oracle in `extOK`, separate from its guard:
every old launch excluded (Takeover L4) and every selected slot recoverable
(L5).

**Model restriction (stricter than the spec).** `ExtSafety`'s "after
activation the old A never serves" and the A' ranges {B, C} also apply under
`Transition = "reboot"`. Takeover.md bars only the node whose loss caused the
transition, and a cold boot replaces nobody, so the spec would allow the
former A as A' after a cold boot. The model does not check that case.

| Profile | Fixture | Checks |
| --- | --- | --- |
| `AllOriginRecoveryOwnerOrigin` | fresh, owner-origin A/X, A RAM loss, crash, A' = B | R01 owner-origin variant, ordered pair |
| `AllOriginPairChoice` | published seed, A RAM loss, crash, A' = C | R04: lagging C as A' |
| `AllOriginPartnerReplace` | fresh, owner-origin A/X, B RAM loss, partner profile | R06 lost-B part, unretained head slot |
| `AllOriginReturn` | fresh, owner-origin A/X, A RAM loss, crash, A' = B, return | R07 |
| `AllOriginReboot` | replied seed, cold boot, A' = C | R09 restart orders |
| `AllOriginLossGeneration` | published seed, A RAM and X disk loss, crash, accept-loss | R08 shape, old-ID rejection after registry rollback |

Witnesses (`WitnessAbsent` expected): `AllOriginWitnessPairChoice` (C lagged
at activation, then served after both pair members were durable),
`AllOriginWitnessPartner` (head slot unretained at install, then published
through B'), `AllOriginWitnessReturn` (A lost RAM, returned, a divergent suffix
preserved, caught up), `AllOriginWitnessReboot` (all four restarted, original A
last, then served) and `AllOriginWitnessLossGeneration` (loss, registry
rollback, old identity refused, read in the new generation).

Mutations (`Safety` violation expected): `AllOriginNegativeLaggingServe` serves
at A' before materialization and apply; `AllOriginNegativeFailback` lets the
returned former A take the A role by itself; `AllOriginNegativeMaxSequence`
promotes, after a cold boot, the first-two reporter (never A) with the longest
durable coverage and serves its prefix; it uses `PairA = "atomic"`, so reads
see the selected view and only the cut can fail (the same action with the
full grant order as cut passes, see the results file); `AllOriginNegativeOldID` checks old identities
against the registry instead of storage; `AllOriginNegativeLossUnexcluded`
accepts loss without excluding every old launch; `AllOriginNegativeLossPastCut`
selects past the recoverable prefix. `NegativeFailback` and `NegativeOldID` are
smoke tests: each mutation writes the state its invariant forbids.

Known gaps: no cfg shows that the partner profile's "A's durable choice"
precondition or the owner-origin grant gate is necessary (removing either
leaves `AllOriginPartnerReplace` green; the gate is vacuous in that fixture,
because an ungated owner-origin grant can never be selected before B' exists).

Limits: one closure, one pair choice per profile, no multi-closure
composition, no `kz3` (failback is simply absent), no evidence-report bytes, no
approval/plan digests (approval is the `AcceptLoss` step itself), no
controller crash between `L0`–`L7` steps, and the return path starts from A's
recovery-only reporter launch because the model's grant frontier comes only
from A's report. B' is fixed to C in the partner profile.

The [RC06 rerun](AllOrigin-results.md#rc06-rerun-kz4-2026-12-12-unpinned-tlc-development-evidence)
covers all 68 profiles on one source with an unpinned TLC build: 25 completed
safety graphs, 17 expected `Safety` violations, 24 expected `WitnessAbsent`
controls, and two new graphs (`AllOriginRecoveryOwnerOrigin`,
`AllOriginReturn`) stopped incomplete at the time cap. The dz3
[recorded final checks](AllOrigin-results.md) contain all 51 exact-source
outcomes: 21 completed finite safety graphs, 11 expected `Safety` violations and
19 expected `WitnessAbsent` reachability controls. Every successful safety row
has actual exit zero and an empty queue. The results retain the incomplete
180/600-second attempts and the successful larger wall caps without treating
an incomplete search as evidence.
