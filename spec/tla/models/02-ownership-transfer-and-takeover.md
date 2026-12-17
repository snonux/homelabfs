# Fixed-owner replication model, part 2 of 6: Ownership transfer and takeover during transactions

> **What:** part 2 of 6 of [Fixed-owner replication model](../README.md),
> lines 246-634 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the bounded ownership transfer model and takeover
> during transaction recovery. **Sections:** Bounded ownership transfer model;
> Bounded takeover during transaction recovery. This summary is not normative;
> the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Bounded ownership transfer model

`Takeover.tla` is the `gq3` single-volume ordinary-operation model of
[Takeover.md](../../../docs/spec/Takeover.md). It is separate from `Replication.tla`:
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
[Takeover.md](../../../docs/spec/Takeover.md) and
[Transactions.md](../../../docs/spec/Transactions.md). Unlike the separate models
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

