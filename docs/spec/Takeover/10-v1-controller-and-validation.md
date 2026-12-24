# Ownership, fencing and takeover, part 10 of 10: v1 appendix: controller state, promises, rejoin, validation

> **What:** part 10 of 10 of
> [Ownership, fencing and takeover](../Takeover.md), lines 4002-4379 of the
> old single file, moved unchanged except rebased links (task v55). **When:**
> for durable controller state, promise and history selection (SN24),
> activation and rejoin, all-node reboot and validation obligations.
> **Sections:** Durable controller state and resumable steps; Promise and
> history-selection rules; Activation, partner changes and rejoin; All-node
> reboot and exceptional recovery; Model and validation obligations. This
> summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Durable controller state and resumable steps

Expose three independent readiness conditions. Their mapping to the all-origin
phases is in the [R17 addendum](01-recovery-unit-and-restart.md#restart-phases-and-readiness-mapping-g-05):

| Condition | Meaning |
|---|---|
| Alive | Process/event loop can report health. Waiting/replay alone is not liveness failure. |
| RecoveryReady | Authenticated, correct format/identity, usable unlocked local storage, bounded capacity and gated staging can receive recovery data. It grants no workload reads or write acceptance role. |
| ServingReady | All activation predicates below hold for the exact current closure/view generation. CSI/publication/workloads consume only this condition. |

The controller has a per-volume durable entry but serializes a transition across
the closure. Its record includes recovery UUID, predecessor/successor vectors,
closure/predecessor manifests, allocation identity, intended roles, highest
promises, source/checkpoint and selected-cut vectors, every acceptance/dependency
and fence reference, pins/retention obligations, durable transfer/apply progress,
visibility generation, activation authorization, state/step completion and wait
reason. Keep resumable intent/evidence outside disposable payload directories;
recovery/coordination/broker roots cannot depend on a serving HomelabFS mount.
Replicated journal evidence is authoritative for protocol facts; a local progress
file cannot override it.

States are RECOVERING -> ACQUIRING -> PROMISING -> FENCING -> SELECTING ->
PERSISTING -> APPLYING -> ACTIVATING -> SERVING, with CATCHING_UP as continuing
background work. Any active state can enter WAITING(reason) without deleting
progress, or NEEDS_OPERATOR(reason) for unresolved history/fence-policy incidents,
or QUARANTINED for corrupt/conflicting evidence. WAITING automatically retries
when prerequisites return; it is not a permanent approval gate. No wait deadline
converts missing data or authority into success.

For each step, persist its intent before side effects, use the same recovery
identity on retry, and record verified completion only afterward. After restart,
query actual storage/broker/etcd state and reconstruct completion from verified
evidence. A lost reply is uncertainty, not rollback. Partial configuration
activation remains entirely gated; never compensate by restoring an old promise.
If a successor controller supersedes an attempt, it carries forward all promises,
selected candidates, pins, configuration predecessors and the inhibition of stopped
launches; the proof of a stop is asked for again
([rule](08-rc01-close-and-notes.md#t2-proof-per-attempt)). Epochs cannot
be reused even when an attempt never served.

| Recovery.md step | Durable transition and completion evidence |
|---|---|
| 1. Stop admissions; obtain authority | Discover/gate the complete closure, preserve admitted requests and results, pin history and register one allocated attempt by predecessor CAS. A partitioned old owner need not cooperate; its exclusion is not yet established. Mark all destinations non-serving. |
| 2. Persist promises and preserve tails | For every closure member obtain a required old-configuration storage majority, serialize acceptance versus promise and collect exact PROMISE/TAIL_REPORT plus complete accepted graphs. Persist promised floors and captured accepted tails/dependencies before replying. Quorum means two of that admitted three-member group, never two arbitrary nodes. Partial vector completion is not activation. |
| 3. Revoke old read/cache paths | Obtain verified FENCE coverage for every prior serving generation and client/cache domain using the approved concrete policy. Preserve the target's unique surviving volatile obligations before voluntary stop. Persist fence references and continue to verify guard continuity. Unknown/failed fencing stays gated. |
| 4. Select authoritative history | Resolve all old ordinary and transaction slots with the rules below, including uncertain replies and bound coordinator terms. Record RECOVERY_SELECT and dependency graphs. Holes, lost continuity or incompatible histories stop selection; do not pick the newest timestamp or largest position. |
| 5. Persist recovered pair | Re-protect selections/results/dependencies in the authorized prospective pair and require **both** owner and new partner to durably hold the complete recovered cut, owner/reporter streams, payload bases and request/session/affinity/fence graph. This mandatory takeover barrier is stronger than ordinary memory ACKs and does not change normal fsync semantics. Persist pair-ready evidence and source pins. |
| 6. Apply and activate | Replay selected redo by immutable identity behind gates, reconstruct metadata/installs/results, satisfy cache/view barriers and one closure visibility generation, verify all activation predicates, and durably install CONFIGURATION with exact predecessors, recovered cut, promises, fences and partner readiness. Register matching activation authority before opening any member. A controller crash at publication requires revalidation; no mount-directory fallback. |
| 7. Catch up remainder | Retain offline replica obligations across old/new epochs and configurations. Transfer exact history or install a pinned compatible paired checkpoint and required suffix. Record durable progress, verify all dependencies and only then release replaced pins. Preserve divergent/failed copies until safe quarantine release under policy. |

The controller has bounded transport attempts, queues and retry backoff with
separate client deadlines; no infinite request wait consumes unbounded buffers.
Expose closure/volume, state, reason, source, selected cut, recovery identity,
epochs/configurations, old-path fence coverage, last verified progress, lag and
operator-action need. A long catch-up keeps Alive and RecoveryReady true where
appropriate; it does not trigger liveness kills that destroy retained tails.

## Promise and history-selection rules

At each replica, acceptance and PROMISE persistence share one serialized state
machine. An acceptance that wins the race is retained with its exact candidate,
term, prefix and dependencies in the report. A promise that wins prevents any
later acceptance below its epoch/term, including delayed old-session work after
restart. Sync accepted memory/evidence captured by the promise before replying
to recovery; sync the promise itself and its name/publication barriers. If a
sync fails, withhold the reply, gate the replica and preserve diagnostic state.
Do not free the accepted arena during this transition.

On restart load the highest durable authorized promise before network acceptance
or workload publication. Checkpoints/replacement catalogs retain promised floors
and all semantic replacement evidence. Restoring an older local disk/snapshot
does not establish a lower legitimate promise: quarantine/recover it against
current authority before participation. Fence broker inhibition is outside that
rollback domain. Administrative rollback of all witnesses/guards is outside
ordinary recovery and needs controlled new-generation reconstruction.

Collect actual full owner/reporter frames and dependencies, not just hashes or
R/D/K/P maxima. Tail continuity is an explicit fact: either the still-live
incarnation retains the complete prior accepted tail or equivalent complete
durable coverage proves it. A restarted partner with a shorter durable prefix
reports false/unknown continuity even if it has no locally visible missing IDs.
No empty report from it proves an unobserved accepted record never existed.

For each ordinary COMMIT or transaction DECISION slot:

1. Locate the immutable request claim and binding first. Use its bound coordinator
   and slot identity even if a closure merge changed the currently lowest UUID.
   Preserve original intent/digest, internal operation association, session floors,
   closed-session/retired-anchor rejection and complete stable results. Never
   assign a retry a new coordinator, anchor or redo because a path disappeared.
2. Reconcile exact accepted candidates/terms from the intersecting fenced
   storage majority. Adopt the highest accepted term/value consistent with any
   known protected outcome; a protected COMMIT/DECISION cannot be reversed.
   Same-term conflicting candidates or incompatible higher evidence quarantine
   the affected closure. Unavailable payload, prepare, home or acceptance graph
   blocks progress rather than authorizes a different outcome.
3. Absence-based abort is allowed only with fenced-majority proof containing the
   old common partner's continuous accepted tail or equivalent complete durable
   history, with no constraining accepted candidate. Missing COMMIT, RESULT,
   COMPLETE or a lagging async copy is insufficient. The promise must close the
   race with a delayed old proposal; an absence claim taken before that cannot
   authorize abort. Preserve partial prepares and all old evidence.
4. A complete owner-only unprotected candidate may be adopted conservatively.
   A candidate ruled out by valid fenced absence cannot revive on old-owner
   return. If not enough evidence exists for either adoption or safe absence,
   wait for the source or stop for an explicit loss decision. A timeout, Cancel,
   etcd expiry or participant vote cannot substitute for this decision.
5. Persist RECOVERY_SELECT with exact promises/reports/fences/dependencies and
   re-protect its selected value or proven abort in the new pair before apply.
   Resume INSTALL/COMPLETE and reconstruct protected anchor/ordinary terminal
   results from complete verified evidence. Loss of a client reply does not
   erase the outcome. All earlier slots must be resolved before a later prefix
   is publishable; no scalar maximum can bridge an unresolved hole.

Selecting a prior COMMIT references its immutable old candidate; copying does
not rewrite its creator authority or incarnation. New recovery records live in
their authorized streams/terms and link the old evidence. A transaction COMMIT
requires every bound protected PREPARED/dependency; a prepared participant never
unilaterally aborts. Selection and publication cover all homes/anchors and the
shared closure visibility generation, preserving the Transactions two-phase
contract. Recovered result reconstruction does not invent an exactly-once
guarantee for arbitrary application syscalls after process restart.

### SN24 implementation decisions

Task `g15` (SN24), 2026-12-13, pre-zq3. The rules above are implemented for
the all-origin format as pure functions that nothing calls outside tests and
the simulator: `selection.PhaseOf` and `selection.SelectTransactions`
(`internal/recovery/selection/txn.go`), `transition.Discover` and
`transition.TransactionDependencies` (`internal/recovery/transition/discover.go`).
The following were **decided 2026-12-13 under the owner's delegation; the
owner may override**:

- **A DECISION slot is an ordinary slot.** In the all-origin format every
  transaction record is one phase grant in one slot (normal3 kinds 40–53), so
  rules 2 to 4 are the existing slot rules of `selection.Select` applied to
  that slot: a durable COMMIT choice of the grant's origin is adopted (rule 4,
  class `pending`), a selected slot is kept (rule 2), and an unchosen grant is
  NO_EFFECT only under its origin's own sealed report with a proven frontier
  (rule 3). `PhaseOf` adapts a phase grant for `Select`. "Accepted
  candidates/terms from the intersecting fenced storage majority" is the v1
  wording; here the evidence is O's durable choice and the sealed reports.
- **Per-transaction verdict.** `SelectTransactions` reads the ready cut and
  every phase grant of the survey and returns one verdict per request
  identity, ordered by first serial:

  | Selected in the cut | Verdict | Successor |
  |---|---|---|
  | no `TxnClaim` | `NONE` | nothing was reserved; a retry is a new request |
  | claim, no `TxnBind` | `CONTINUE` | continues from the claim with the same identity; no redo was fixed |
  | bind, no `TxnDecision` (the transaction may be PREPARED) | `ABORT` | decides ABORT in a term above every term seen, with code 12 (`AUTHORITY_UNAVAILABLE`), and keeps the prepares as evidence |
  | a `TxnDecision` | `RESUME` | the outcome is fixed; resumes INSTALL, view barrier, COMPLETE and the result |
  | the `TxnResult` | `KEEP` | answers a retry from it |

  `ABORT` is the absence-based abort of rule 3: it is reached only through a
  ready cut, which resolved every issued slot of the proven frontier, so no
  decision can exist that the cut does not show. It is never reached by a
  timeout, a cancel, coordination expiry or a participant vote. A prepared
  participant never aborts by itself: the abort is the successor's own
  recorded decision in a new term.
- **Highest term.** Of several selected decisions the highest term is
  adopted. Two selected decisions of one term, or a selected COMMIT and a
  selected ABORT of any terms, are a contradiction and quarantine the closure.
- **Dependencies block.** A selected COMMIT whose named prepare is not
  selected, a selected phase whose parent phase is not in the survey or whose
  claim is not selected, a non-rejected result without its selected decision,
  and a phase grant above the base that the cut does not resolve are
  `unknown-dependency`: the transaction waits; no other outcome is chosen. A
  selected phase after a NO_EFFECT parent, a second selected claim, another
  digest for the claimed identity, a COMMIT that does not name one prepare
  per participant, and a result that reverses the selected decision are
  contradictions.
- **Base.** Phases at or below the predecessor manifest's last serial count as
  selected; the caller supplies them from the checkpoint's `Decisions`.
- **D1 discovery.** `transition.Discover` returns the transitive closure of
  the seed volumes over verified dependency facts (manifest, join,
  transaction, home, pin). An unknown fact that reaches the closure, or that
  names no volume, and an empty seed are `WAITING(discovery)` with no
  members; an unknown fact confined to other volumes does not hold.
  `TransactionDependencies` reads the facts of transaction payloads: the
  coordinator and participants of `TxnBind` and `TxnBegin`, the members of
  `TxnAffinity`, and the foreign homes of a `TxnPrepared` reference ledger and
  of `TxnHome`. The controller's membership comparison (D1 and D5) is
  unchanged. The discoverer that reads these facts from disks is W1.

The successor's decision in a new term and the resumed phases are
[W7's resume](../Transactions/03-sn20-schemas-sn23-phases.md#restart-resume-and-takeover-w7-addendum),
which no controller calls yet. Not implemented: `RECOVERY_SELECT` as a durable
record of the verdict (the simulator binds the verdict into the `L2` COMPLETE
evidence instead) and anchor retirement.
The simulator scenario is
[Transaction closure takeover](../Simulation.md#transaction-closure-takeover-sn24).

## Activation, partner changes and rejoin

For all-origin operation, the pair choice, partner loss, replacement
membership and returning-owner rules in this section are superseded by
[Promotion, partner replacement and returning owner](03-fr3-promotion-and-admission.md#promotion-partner-replacement-and-returning-owner-fr3).
The text below is the historical v1 form.

Before ServingReady can become true, verify all of these against one immutable
activation vector:

- Current etcd allocation/activation authorization agrees with the predecessor
  lineage, complete affinity closure, new incarnations and durable promises.
- Every old serving generation/cache path has verified positive fence coverage
  and continuing restart inhibition. No old execution domain can resume I/O.
- Complete selected histories, protected outcomes and transitive dependencies
  exist durably on both prospective nodes; every unresolved slot affecting the
  visible cut has been resolved, and offline catch-up obligations remain pinned.
- Both nodes verify exact baseline/cut and compatible authority; the new partner
  is READY for the full recoverable prefix in its current incarnation. Async
  receive/apply progress alone grants no synchronous role.
- The owner has applied the selected committed closure cut, restored exact object
  and namespace identities/results and completed admitted view/cache barriers.
  Both prospective replicas install the CONFIGURATION transition for every
  closure member and one closure visibility generation before any member opens;
  the offline third replica must install it during gated rejoin. Mount identity and fresh publication are
  verified; no raw backing directory or partially installed checkpoint is served.

Promotion may select the former synchronous partner or the former asynchronous
replica. In the latter case, the destination remains fully gated while fetching
the accepted tail, dependencies and old/new history from the surviving partner.
Destination role, smallest UUID or an etcd response cannot waive that backlog.
With B and C surviving A, either B/C or C/B is a prospective owner/partner pair;
both must meet the same durable takeover cut before activation. New writes then
resume the normal owner-durable/partner-memory contract. Returning A retains its
offline obligation; it is not removed to make GC easier.

If the sync partner fails while the owner lives, stop new protected completions.
Recover its acceptance evidence and catch the third node up through a fenced
configuration transition; do not change a connection's role in place. The initial
policy closes/revokes the old serving generation even when retaining the same
owner, so the native policy may restart that owner's whole guest. This is an
explicit availability/collateral cost, not permission to silently reuse a cached
view across a configuration change. Independent closures may continue subject
to the whole-VM fence impact and shared resource limits.

Initial automatic transitions keep the admitted three-member set fixed.
Admitting a fourth cluster node gives it no volume authority. Copying a replica
there is recovery-only. A future membership replacement must use a separately
specified and modelled overlapping/joint transition with old and new group
majorities, complete retained history and the closure vector preserved. Until
that protocol is available, fourth-node admission/promotion races reject volume
membership changes; two arbitrary reachable nodes never form an authorized pair.
This deliberate boundary does not block changing the synchronous role among the
existing admitted three. The all-origin replacement of this rule, including
what "old and new group majorities" means there, is
[Joint node and replica-set admission](03-fr3-promotion-and-admission.md#joint-node-and-replica-set-admission-nr3).

A former owner always boots RECOVERING, with new daemon/VM launch identity,
workloads inhibited and no automatic failback. Compare its full old history to
the selected lineage. Preserve divergent suffixes and uncertain operations in
read-only quarantine with their original frame identities and diagnostics; do
not concatenate them into the new owner stream or replay path effects blindly.
Copy to a separate gated recovery destination or install a verified paired
checkpoint/suffix. Only after complete catch-up, current promises/configuration
and handshake reconciliation may it become a passive eligible replica. A later
planned failback is another full fenced transfer, not an automatic preference.

## All-node reboot and exceptional recovery

Cold boot starts with clients/publication disabled. Load local storage/key and
admitted identity policy, replay control/promises/journal evidence and reconcile
etcd authority plus broker revocations before requesting any serving role. Roots
for coordination, broker guards and guest boot do not require a workload volume.
The first two nodes online are not automatically authoritative. Reconstruct all
configuration predecessors, paired checkpoints, owner/reporter acceptance graphs,
immutable claims, partial closure joins and required home/prepare histories.
Await a delayed old owner if its durable prefix is required to recover an
acknowledged operation whose partner memory vanished. If its disk survives,
temporary unavailability is preferable to selecting an older async copy.

Use the same fenced selection/activation procedure, treating all old launches
and serving generations as needing reconciled exclusion evidence. Reported
shutdown or reboot alone is not proof of all peer execution domains being dead.
If complete durable histories survive, reconcile their semantic evidence and
resume automatically; absence of volatile acceptance after reboot does not prove
an unrecorded old outcome absent. Never choose by the maximum epoch/sequence,
snapshot timestamp, number of matching replicas or restart order.

The accepted durability gap remains: loss of owner storage plus loss of the
partner's retained memory before persistence may remove acknowledged operations
or entire transaction dependencies. A durable promise does not restore those
bytes. Missing or ambiguous evidence leaves the closure unavailable, with copies
and pins preserved. Report usable sources/checkpoints, unknown client outcomes,
missing histories, candidate/protected outcomes and fence status. Offer concrete
choices: wait/recover the missing source; restore a compatible external baseline;
or explicitly accept a stated loss cut. Do not silently merge branches, fabricate
payloads, mark uncertain operations aborted or choose stale async state.

For all-origin normal3, the [RC04 addendum](04-rc14-rc15-rc04-accept-loss.md#full-cluster-restart-evidence-report-and-accept-loss-rc04-gr3)
supersedes the record and command names in this paragraph (kind 19
`NormalLossRecovery`, `hfsctl recovery accept-loss`).
Authorized loss/rollback creates LOSS_RECOVERY in a new generation with a
consistent complete closure cut, excluded ranges/unknown request outcomes,
preserved old copies and positive exclusion of all former serving domains.
Normal rejoin cannot import excluded suffixes. Emergency local-only activation,
admission and exit remain separate explicitly authorized workflows; no shortage
of replicas or shutdown deadline automatically enters emergency mode.

Restoring etcd from an old snapshot or losing its quorum permanently is not a
normal allocation retry. Stop publication, reconcile its lineage with storage
promises and all durable fences, and use a controlled operator-authorized new
recovery generation before reuse. Do not use a newly reset etcd revision to
override a higher storage promise or reopen an inhibited VM. Concurrently restored
stale metadata/guard stores require manual reconstruction, never automatic trust.

## Model and validation obligations

The `gq3` takeover model (composing with `fq3` normal commitment) must name the
**approved native-vm-stop-v1** assumption:
an authorized external broker controls every launch of each enrolled native
cache domain; a successful verified stop leaves no old execution and a durable
guard bars its return. The broker is outside the target VM fault domain but may
fail with f3. Unavailable management, hung ACPI stop, unknown host identity or lost
guard state has no successful Fence action. No clock or pause bound permits
promotion instead. Abstracting Fence as always successful would not model this
policy. Implementation must prove correspondence of its observations/guards to
the abstraction; model success cannot establish that correspondence.

Check these safety invariants with bounded streams before implementation:

1. One activated authority/history per closure; no two unfenced execution/cache
   domains observe conflicting post-transfer state. Every successful successor
   read/write requires the full activation vector, never just etcd allocation.
2. Promised epochs/terms never regress across crash, reconnect, failed recovery or
   local snapshot restore; promise-versus-accept ordering retains every acceptance
   that preceded the fence and rejects every stale proposal afterward.
3. A protected ordinary/transaction outcome is never replaced. Highest-accepted
   term recovery and fenced absence preserve all constraints and complete
   dependencies; restarted volatile-tail loss never proves absence.
4. No acknowledged operation is lost when its promised surviving data/evidence
   is available. The accepted multi-failure durability gap yields unavailable or
   explicitly authorized new-generation loss, never fictitious recovery.
5. Closure discovery includes partial joins, immutable anchors, bound coordinators
   and foreign homes. No subset serves, changes partner or advances visibility
   while a dependent member is unreconciled. A retry cannot acquire a second
   digest, identity or effect after source removal or closure merge.
6. R/D/K/P and promises remain distinct, same-history, contiguous facts. Chosen
   cuts cannot skip unresolved earlier slots; journal numeric maxima cannot select
   across streams. Full graphs and payload bases survive selection and GC.
7. Recovered pair durability precedes activation; normal writes afterward still
   need owner durability and current partner retention. Async role, stale receipt
   or old incarnation never substitutes for that partner.
8. A FENCE is scoped to exact launches/views/serving generations and remains
   enforced across controller/broker/host restarts. Wrong-target, replayed proof,
   stale guard or partial coverage cannot open a gate. A returning old launch
   remains barred; a new replica launch starts RECOVERING without failback.
9. Crash after any durable step, lost replies and competing attempts resume one
   reconciled lineage without erasing decisions, promises, fences, retention
   obligations or stable terminal results. No failed cleanup restores authority.
10. Served state is selected/applied and cache fresh; pending install, alias drain,
    mount replacement or checkpoint publication cannot expose a partial closure
    or a raw/empty-directory fallback.

Liveness is conditional on stable coordination quorum, complete recoverable
history, authorized reachable broker with a stoppable target, intact launch
guards, a usable prospective pair, finite backlog/admission and fair workers.
Under those assumptions takeover/catch-up should progress without journal edits
or repeated manual approval. Remove any assumption and safety must remain while
the volume waits; a deadline does not supply authority or data.

| Planned scenario | Required evidence; no runtime pass claimed |
|---|---|
| R01–R03 | Owner loss after partner memory acceptance, accept-before-local-sync, lost replies and partner reincarnation preserve/recover full tails; missing memory never counts as no old acceptance. |
| R04–R06 | Async promotion waits for authoritative backlog and durable new pair; old/new epoch async obligations persist; three volumes in different roles recover separately except declared closure/whole-VM impact. |
| R07–R09 | Divergent former owner quarantines with no failback; multi-failure loss waits for explicit decision; all-reboot permutations and delayed owner use semantic lineage rather than maxima. |
| R10 | Crash each controller/replica/broker around every intent, sync, stop, attestation, pair barrier and activation edge; resume idempotently with no double publication. |
| F01–F02 | Partition old owner while native clients/cache hits remain live; pause daemon/VM and replay old messages. Successor never opens before positive VM exclusion. Graceful-stop timeout/paused guest can deliberately yield unavailable; no force-kill or invented expiry success. Include old descriptors and mmap observations. |
| F03–F04 | Separate etcd-only, replication-only and management-path partitions; quorum/leader restoration revalidates authority. Record local gate detection and actual fence completion separately; no claim of cache expiry at the etcd TTL. |
| F05 | Race proposals, sync replacement, placement and fourth-node admission; serialize closure attempts and reject unsupported membership replacement. Add joint-transition success cases only after that protocol is specified/modelled. The protocol is now specified ([nr3 section](03-fr3-promotion-and-admission.md#joint-node-and-replica-set-admission-nr3)); the all-origin sim is [F05](../Simulation.md#placement-scenarios-m01-and-f05-em18), its model EM19. |
| Fence negatives | Wrong UUID/config/disk/launch, PID reuse, stale/replayed artifact, broker restart, host reboot, missing guard, concurrent start and incomplete view coverage all block activation; no operation outside the approved allowlist. |

Native FUSE evidence cannot certify Rocky/9p, independent physical-host loss or
power control. Such unsupported profiles must remain explicitly not run/blocked.
This specification was drafted against the local contracts. Subsequent bounded
model evidence is recorded above; no daemon, fence, kernel/cache, VM or runtime
fault test was executed to produce this specification. Every future
runtime exercise remains subject to [the per-run approval boundary](../../Test-automation.md).
