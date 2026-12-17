# Ownership, fencing and takeover

Status: all-origin recovery contract, `gz3`, 2026-10-31. **Unimplemented.**
This section and the linked [normal protocol](Replication-protocol.md) govern
normal recovery. The v1 appendix below preserves its original assumptions,
representation and bounded evidence; its storage-majority/single-owner-stream
rules are not an activation path for all-origin normal operation. The approved
[native fence policy](#approved-isolated-fence-policy-native-vm-stop-v1) remains
exactly as scoped there. This contract grants no installation, test, VM window,
production migration or loss-selection permission.

## All-origin recovery unit and evidence

Use one serialized, durable, resumable transition per complete dependency closure.
Discover the transitive union of affinity/partial joins and predecessor manifests,
transaction prepares/decisions/installations, immutable claims and anchors,
foreign homes, allocation/tombstone/handle ledgers, checkpoints, snapshots and
recovery/transfer pins. Gate every possibly dependent member until discovery is
complete. No completed transaction or empty namespace silently splits a closure.
Independent closures may progress separately only when their dependencies permit.

Let S be the complete admitted origin set in each predecessor authority, R the
per-volume replica placement, A the sequencer and B its distinct owner-origin
memory partner. Inventory the full authority lineage, including every prior S,
sequencer/partner incarnation and reader/cache domain still carrying obligations.
A remote origin W may be outside R and hold the **only durable new fragment**
while A has the selected committed state only in RAM. W does not become a replica.
Owner-origin operations instead use A durable plus B RAM. Neither two placement
replicas nor a current etcd majority establishes coverage of this history.

The recovery manifest is an authenticated semantic object, not merely a list of
largest offsets. Its verifier must establish these facts from actual exact bytes:

| Evidence | Required binding |
| --- | --- |
| Authority and transition | Cluster/recovery generation, registry revision and complete S, every member's configuration/epoch/R, closure manifest, A/B incarnations, authorized predecessor allocation, attempt ID and nondecreasing promise lineage. |
| Ordered history | Baseline and every contiguous selected slot, sequencer incarnation/serial, exact predecessor certificate, per-volume selected cuts and slot-to-origin-fragment mapping. Local positions and selected serials are different domains. |
| Choices and results | Every issued grant/reservation and immutable request/credentials/redo/result, exact COMMIT or DECLINE, phase-specific acceptances, selected certificate, terminal or explicit unresolved result and stable original operation/anchor/session identity. |
| Durable sources | Full original stream identity and local position/hash, holder identity, verified contiguous durable source coverage and exact replacement graph; RAM retention is separately identified. Hash references require accessible verified bytes. |
| Closure dependencies | All transitive payload bases, prepare/decision/INSTALL/COMPLETE and barrier evidence, homes/handles, claims/floors/rejection state, allocations/tombstones and source/snapshot/backup/offline pins. |
| Closed universe | Sealed reports or verified equivalents for all predecessor S and used A/B ledgers, complete issued-grant frontier, positive origin/sequencer/reader/cache exclusion, continuity/lost-RAM statements and protected releases. |

A journal's durable prefix proves only its own contiguous source bytes. It does
not say which other origin filled the preceding slot, that a grant never existed,
or that the caller saw its result. A selected-cut maximum does not close the
issued-grant frontier. Keep unresolved grants/choices/results explicitly;
missing result, timeout, client cancellation and a restarted empty RAM ledger are
not NO_EFFECT or ABORT evidence. Contradictory same-key bytes, grants or choices
quarantine the whole affected closure and preserve both versions.

## All-origin transition state machine

All records below are conceptual successor evidence; the
[RC02 addendum](#crash-transition-controller-addendum-rc02) fixes the controller
record, the step list and two codecs (forwarded report, transition manifest).
A valid codec alone does not
provide authentication, storage sync, source completeness or serving authority.
No old v1 TAIL_REPORT/RECOVERY_SELECT may be treated as if it already carries this
manifest. Persist step intent and verified completion so retries resume the same
attempt. A successor attempt reconciles every predecessor promise/partial action;
it never erases them or edits an allocated authority in place.

| Phase | Required action and completion predicate |
| --- | --- |
| `DISCOVERED` | Gate new sequencer grants/publication and reserve the entire discovered closure through serialized control-plane predecessor checks. Preserve owned RAM before any voluntary process/VM stop. A discovered larger closure invalidates a subset reservation and requires rediscovery. Allocation authorizes recovery only. |
| `CLOSING` | Positively close all old sequencer, origin-choice and used partner rights plus every reader/writer/cache domain. Serialize each close with pending local appends/syncs and receipts. Persist nondecreasing transition promises before acknowledging close. Close includes dirty mappings, cached aliases, descriptors and in-flight observations; daemon gating alone is insufficient. |
| `SURVEYING` | Collect authenticated sealed close reports from every node in each old S and every used sequencer/partner ledger. Durably preserve reports and referenced bytes at recovery participants. Obtain positive exclusion of every old access/choice domain; a physical fence supplies exclusion, never missing journal data. |
| `SELECTING` | Verify the complete issued-grant frontier and union all exact grants, predecessors, durable choices, acceptances and dependencies. Resolve every slot by the rules below. Establish one contiguous ordered cut, all claims/results and complete transitive source coverage. Unknown frontier/source/dependency blocks selection/activation. |
| `MATERIALIZING` | For crash recovery, materialize the complete selected graph, payload bases, closed-frontier evidence, claims/results and retention obligations durably on prospective A and distinct B. Verify both actual-incarnation durable receipts and replayability; do not rely on their received/applied maxima. Apply or build a verified complete logical view behind gates. |
| `INSTALLING` | Install the exact successor authority/source/closure manifest, higher authorized epochs/terms and actual incarnations at all required participants. Persist activation authorization and matching promises. Verify positive old-domain exclusion and fresh frontend generation/cache barriers. A shorter disk plus new UUID is never eligibility. |
| `SERVING` | Open observations and grants only after all predicates hold for the same manifest. Route admitted nonowner reads to A's committed view; all still-admitted origins remain write eligible. Retain all offline replica and backup obligations. Returning old owners never auto-failback. |

A close is a distributed protocol, not an instantaneous global flag. Until an
origin has positively closed or learned its revocation, an already issued grant
may still acquire its old durable choice, and an old reply/receipt can arrive.
A's gate stops future grants/publication once acknowledged, but cannot retract
an emitted receipt or prove a remote participant has stopped. The survey must
serialize after each participant's last possible old-authority choice and retain
such completions. Epoch/term exhaustion fails closed; neither counter wraps.
A new authorized proposal must exceed every validated promise in its lineage.

A sealed report binds its issuer and reporting incarnation, exact predecessor
and transition promise, durable stream tails, issued/reserved grants, COMMITs/
DECLINEs/results, retained candidate/selected/result bytes, source/pin obligations,
and continuity or explicit lost-RAM status. It promises no further old-authority
choices or serving. A node with no grants gives an explicit durable empty/closed
report. A fresh recovery-only reporter may inspect an intact disk after positive
exclusion; it cannot recover a lost RAM grant ledger by assertion or gain normal
serving rights. Preserve creator identities when forwarding old bytes.

A missing report is replaceable only by **both** positive exclusion and verified
complete durable equivalent evidence: exact choices/results/dependencies for all
that node's grants, and independent proof of the complete issued-grant frontier
covering it. Examples are A's continuously retained and now durably sealed grant
ledger plus durable fragment replacements, or an already complete durable closure
manifest. The missing node's inaccessible unreported disk, an archive hash alone,
a known selected prefix or a placement majority cannot be its equivalent. This
allows a permanently lost origin to retire when all its obligations are proven
covered; it does not require waiting for a redundant dead node forever. Missing
frontier/unique source without such coverage remains unavailable.

Resolve grants in predecessor order, before admitting a successor grant:

- Preserve any valid selected COMMIT. Adopt and reprotect an exact durable origin
  COMMIT even if selection/publication/reply is unknown; recover its fixed result
  from immutable grant/evidence, never rerun a path operation or permission check.
- An exact durable DECLINE irrevocably rules out COMMIT for that ordinary grant.
  Protect its NO_EFFECT selection/result and claim before advancing the slot.
- An unchosen grant can become NO_EFFECT only after complete sealed survey or
  verified equivalents proves closed absence of any durable COMMIT. Pre-close
  absence and silence do not suffice. Incompatible COMMIT/DECLINE evidence blocks.
- Transactions use their protected prepare/decision rules: all bound prepares
  precede COMMIT; an existing COMMIT never becomes ABORT. Unknown decisions gate
  the whole closure. Ordinary DECLINE is not a transaction timeout-abort rule.
- Preserve unresolved results/anchored identity through recovery. Same-ID retries
  attach to the existing result or remain PENDING/INDETERMINATE; they cannot
  allocate a fresh append, home, object or decision. Retirement cannot pass them.

Crash activation deliberately requires a complete durable graph at the new A/B
pair, even though normal remote completion needs only W durable + A RAM. The
extra recovery persistence does not strengthen ordinary writes/fsync to two disks.
Cooperative handoff is distinct: gate/drain and positively close all origins and
cache domains, transfer the complete committed RAM projection and exact sealed
source/claim/result/pin ledgers, and retain verified origin durability at existing
sources. New A may serve before its local disk/apply catches up when every live
transfer and source/barrier predicate is satisfied. Lost transfer continuity
falls back to crash recovery gates. Routine handoff is not a VM-stop policy;
detailed demand policy and continued successor operation remain `kz3` work.

The only approved physical cache exclusion is the unchanged enrolled native
`hfs-test0`–`hfs-test2` graceful ACPI policy below: 120 seconds maximum, positive
exact-launch execution-stop proof and durable restart inhibition. A hung/paused
guest that does not stop blocks activation. No force/reset, f3 host, Rocky/9p,
production or new guest target is authorized. An all-origin S/domain outside that
policy needs separately decided enrollment/fence policy or proven cooperative
closure; this specification does not silently expand the allowlist. The separate
[guest trust design](../lab/Retained-9p-authorization.md), selected on 2026-10-31,
does not expand this fence policy or establish runtime compatibility.

## Worked source-coverage checks

These are specification consistency checks of concrete schedules, not executed
model/runtime evidence. Local positions below stand for the end of complete
verified fragments and include their structural frames; they are not slot numbers.

| Schedule | Required source/selection outcome |
| --- | --- |
| K1 is O1's overwrite (`abcd` to `aXYd`) ending at O1:10; K2 is outside O2's truncate-to-2 ending at O2:12; K3 is O1's extend-to-4 ending at O1:20. A publishes K3 with backing cut zero. | K3 maps in order to O1:10, O2:12, O1:20 and includes both origin dependencies/results. Reads return `aX` plus two NUL bytes. O1:20 alone cannot recover K3, even though it is the largest local position. A checkpoint needs the full graph or verified durable replacement of it. |
| A loses RAM after K3; O1/O2 disks and all closed reports/frontier survive. | Recover the exact three-slot chain and fixed results, then durably materialize on prospective A/B and publish a fresh view. No owner's old apply maximum determines the recovered cut. |
| O2 is permanently dead; a verified archive has its exact fragment/result/dependencies, A's continuously retained sealed ledger proves all issued grants, and O2 is positively excluded. | Those exact equivalents can replace O2's report/source. After durable A/B recovery and protected source release, O2 need not return. An archive with only its payload or a known selected maximum is insufficient. |
| O2's grant for K4 exists, its report is missing, and the only surviving manifest ends at selected K3. All physical domains are fenced. | K4 may have a unique durable choice. Complete issued-frontier/choice coverage is missing, so activation stays blocked. Exclusion cannot prove NO_EFFECT. |
| K4 has only candidate/PREPARED_ACCEPT; O2 later reports a sealed durable DECLINE, or a complete serialized survey proves no choice. | Select and protect the exact NO_EFFECT/result before K5. A delayed original grant cannot later COMMIT after the sealed promise. A PREPARED_ACCEPT or an incomplete disk scan alone cannot resolve it. |
| K4's exact durable COMMIT survives, but its selected certificate/result receipt was lost. | Adopt/reprotect the immutable COMMIT and fixed grant result with all dependencies. Same-ID retry returns that eventual result, never a second append or a timeout ABORT. |
| A RAM and outside O2's unique disk are actually lost before any verified replacement; B/C have only K1. | The chosen K2/K3 graph is unavailable. Positive fencing, two placement disks and a new epoch cannot reconstruct O2:12. Preserve the loss evidence and use only separately authorized whole-closure loss recovery. |
| Cooperative handoff moves A's K3 projection to C while O1/O2 keep verified durable fragments; C backing remains zero. | Serving can precede C disk/apply only after complete positive closes, source/pin transfer and fresh barriers. Stopping all holders next requires a durable drain, not reliance on C RAM. |
| Backup captures A data/journal at backing zero and omits outside O2; offline replica C has only K1. | Neither backup completeness nor GC is established. Hold O2 and all dependency/result pins until a complete captured set or durable checkpoint+suffix replaces them and C's explicit replay/baseline obligation is preserved. |

## Loss, restart and composition boundaries

With W outside R and A holding its committed suffix in RAM, loss of A RAM and
W's unique disk before a verified durable replacement leaves a chosen/replied
history with no surviving source. Delayed pre-crash receipts can contribute to
this accepted window; receipt time is not perfect crash knowledge. Once the loss
is known, stop the affected closure and report missing/uncertain outcomes. Positive
fencing and intact B/C placement disks cannot repair it. Wait for surviving data
or use a separately authorized, preserved whole-closure loss/rollback generation
with permanent rejection of old uncertain identities. Never label this ABORT,
clean catch-up or a loss-free two-of-three recovery. No finite RPO is claimed.

An origin-only restart under continuous A authority requires positive exclusion
of its old lifetime/cache rights, complete reconciliation with A's retained grant
ledger and surviving origin disk, and explicit new-incarnation installation.
It need not change preferred owner. Changing A or bound B uses the full closure
transition. Pure transport reconnect requires exact retained continuity and no
new lifetime; socket loss releases no acceptance or source pin. The
[restart addendum](#all-origin-restart-and-readiness-addendum-r17) defines the
mechanisms for this restart and its readiness phases.

The [AllOrigin model](../../spec/tla/README.md#successor-all-origin-commitment-model-dz3)
and [recorded results](../../spec/tla/AllOrigin-results.md) check separate bounded
normal/fault pipelines and six explicitly seeded B-then-X recovery component
graphs. Incoming implementation states must map to these classes without dropping
bytes or obligations:

| Incoming boundary class | Recovery treatment / seeded class |
| --- | --- |
| Grant/candidate/PREPARED_ACCEPT, no durable choice, including lost/delayed receipt | Keep reservation and uncertainty; sealed closed absence or durable DECLINE needed. `staged` represents grant-only absence, not every partial append. |
| Durable DECLINE, NO_EFFECT/result incomplete | Irrevocable no-COMMIT; complete and protect exact no-effect result. `decline`. |
| Durable COMMIT, COMMIT_ACCEPT or selection/result unknown | Adopt/reprotect COMMIT and immutable result/dependencies. `pending`. |
| Selected and result protected, publication barrier incomplete | Retain COMMIT/result; finish fresh publication after exclusion. `result`. |
| Published with lost/unobserved reply | Recover the same visible result; reply loss does not change history. `published`. |
| External reply completed | Preserve its outcome whenever required sources survive; explicitly report accepted loss otherwise. `replied`. |

The mapping must additionally preserve stream append/sync uncertainty, exact
issued frontier, all origin orders, owner-origin A/B acceptance, interleaved
barriers, multi-volume transaction phases and transitive dependencies, lost RAM,
late messages, partial reports/replacements, checkpoint/trim and repeat transitions.
The seeded component graphs do **not** compose the arbitrary incoming pipeline
into recovery. Their six finite explorations and v1 Takeover checks are not that
proof. Runtime refinement, authenticated reports, crash-safe manifests, complete
codec/stream validation, source equivalence, checkpoint/GC, frontend cache/dirty
mapping barriers and guarded native broker implementation remain acceptance gates.
No new model or runtime test was run to establish this document.

## All-origin restart and readiness addendum (R17)

Status: specification addendum, task `3z4` (R17 of the replication split),
2026-12-12, revised after review rounds 1 and 2. **Unimplemented.** It closes planning
gaps G-04, G-05, G-06, G-10 and G-12 for restart task `7r3`. Each decision
below was **Decided 2026-12-12 under the owner's delegation; the owner may
override.** It follows [Architecture](../Architecture.md),
[Cluster and ownership](../Cluster-and-ownership.md), the
[multi-writer review](../reviews/20261030-multiwriter-review.md) and the
[task reconciliation](../reviews/20261030-task-reconciliation.md). It changes
no v1/E2 golden, no existing normal 3.0 byte and no serving-path code.

It does **need codec additions that do not exist yet**: two new record kinds
and one narrow graph-rule change, specified exactly in
[Codec dependency for R02](#codec-dependency-for-r02). The existing 3.0 kinds
cannot carry them: `OriginCloseReport` requires `Reporter.Node == Origin.Node`
and its `Promise` is a transition promise. This section claims no encoding
that the current codec rejects. The R01 addendum (`ny4`) adds `HFSNCTL` control
bodies, which have no stream position, so they cannot hold durable evidence.

### Restart scope for 7r3 (G-12)

A daemon restart is classified **per closure**. One process can be A for one
closure and a plain origin for another, so each closure takes its own path:

| Restarting node's role in the closure | Path |
| --- | --- |
| Neither A nor B; it may be an origin (any admitted node is), a member of R, or both | `7r3` origin-only or replica-only restart, defined below, if A is continuous. |
| A (sequencer) | `WAITING(sequencer-transition)`. All closure gates close when the A incarnation change becomes known. Resume only through the full crash transition above (`er3`). |
| B (owner-origin partner) | `WAITING(partner-transition)`. The node stays RECOVERING. Owner-origin completions are gated. Remote O+A operations may continue under the unchanged binding ([Recovery](../Recovery.md#failure-policy)). A replacement B incarnation is installed only by `fr3`. |
| Whole cluster, or A and the origin together | `gr3`, or `er3`, through the full transition. |

"Continuous A" means: the same A incarnation named in the installed authority,
with an unbroken RAM grant ledger since it issued every grant to the restarting
node's old lifetime, and an unchanged B binding. If A's continuity is lost
during a `7r3` attempt, the attempt stops. Its evidence is kept and folded into
`er3`; a `7r3` attempt never finishes under a changed A.

Options considered: (1) `7r3` also covers A and B restarts. That duplicates
`er3`/`fr3`, and `Replication-protocol.md:63-72` forbids it: changing A's
incarnation or installing a new B needs the complete transition. (2) `7r3`
covers only origin-only restarts. That leaves replica restart catch-up without
an owner. (3) **Chosen:** origin-only and replica-only restarts under a
continuous A; A and B restarts go to WAITING until `er3`/`fr3` exist. This
follows `Takeover.md:167-172`. Dependencies: the reconciliation table lists
`gz3`+`fz3` for `7r3`. The tracker's `5r3` edge is **kept**, because a
replica-only restart catches up through persistent async delivery. The
origin-only half does not need `5r3`. `7r3` also needs the normal-path roles
from `4r3`, and the R02 codec additions below.

### Restart phases and readiness mapping (G-05)

Three conditions stay independent (definitions in the
[v1 appendix](#durable-controller-state-and-resumable-steps); which of its rules
are normative for all-origin is fixed in
[RC02](#which-v1-controller-rules-stay-normative)). **Alive**: the event loop can report health; waiting is not a
liveness failure. **RecoveryReady**: authenticated identity, verified local
storage, bounded capacity and gated staging; no workload access. **ServingReady**:
every activation or readmission predicate holds for the exact current closure
authority and incarnation. CSI and workload publication use only this one.
Alive is per process; the other two are per closure.

A `7r3` restart goes through these node-local phases, in this order. Each one
persists its intent before side effects and records completion only from
verified evidence, as the v1 step rule says. **Positive exclusion comes before
any inspection of the old lifetime's disk that feeds reconciliation, and before
authority discovery** (`Takeover.md:83-85`; in dz3, `FenceOrigin` precedes
`RestartOrigin`). Only a `LOCAL_VERIFY` that completes after all four exclusion
facts hold at the verified A may feed a `LifetimeReport`.

| Restart phase | Completion predicate (mechanism) |
| --- | --- |
| `STARTING` | `cluster.Load` registry, then `cluster.Start` takes the exclusive lifetime lock and persists a fresh incarnation ([Static cluster](Static-cluster.md#exclusive-durable-local-lifetime)). The private control root is verified. The two **peer hints** are verified and loaded: the control-root installed-authority candidate (a) and the etcd pointer (b) (see G-06 and fact 4). Nothing from the old lifetime's journal is read yet, and the new incarnation takes no protocol role. |
| `EXCLUDING` | Positive exclusion of the old lifetime's write, choice and cache rights, including revocation through the recovery-only handshake. It waits only for the peers that the hints name as possible A for a closure ([below](#positive-exclusion-excluding)). |
| `LOCAL_VERIFY` | Every local origin stream is verified read-only, and torn tails are classified (G-04). Received replica copies are verified in the layout R13 chooses. The local installed-authority candidate is loaded. Completion sets RecoveryReady. |
| `DISCOVERING` | The current authority and sequencer are verified from the discovery source (G-06), over the sessions opened in `EXCLUDING`. Each closure is classified by the scope table. If the verified A has not confirmed revocation (because the hints did not name it), that closure goes back to `WAITING(exclusion)` for that one peer; after that A confirms, the closure discards its earlier `LOCAL_VERIFY` result and repeats `LOCAL_VERIFY` (with its torn classification) before `RECONCILING`. |
| `RECONCILING` | A verifies the successor's `LifetimeReport` for each old stream against A's ledger. A appends its `LifetimeSeal` (G-10). Every incoming boundary class is then resolved or gated as listed below. |
| `INSTALLING` | The seal is durable at A and A has sent it to the successor. A accepts the successor incarnation's protocol messages and rejects the old one's. The successor appends its reports to the continued streams and registers its fresh frontend/cache domain generation with A's barrier set. |
| `SERVING` | The node is an eligible origin. Its reads route to A's committed view. `CATCHING_UP` runs in the background for R placement, without gating origin serving. |

Readiness by phase. The all-origin transition phases are the ones in the
[transition table](#all-origin-transition-state-machine). The admin `state`
values are the ones in [Administration](Administration.md):

| Phase | Alive | RecoveryReady | ServingReady | Admin `state` / `wait_reason` |
| --- | --- | --- | --- | --- |
| `STARTING`, `EXCLUDING`, `LOCAL_VERIFY` | yes | no | no | `RECOVERING` / phase name |
| `DISCOVERING` … `INSTALLING`; transition `DISCOVERED` … `INSTALLING` | yes | yes | no | `RECOVERING` / phase name |
| `SERVING` (restart or transition), with or without `CATCHING_UP` | yes | yes | yes, for that closure only | `SERVING` / empty, or catch-up lag |
| `WAITING(reason)` in any phase | yes | unchanged from the phase that entered it | no | `RECOVERING` / the reason |
| `NEEDS_OPERATOR(reason)` | yes | yes, unless the reason is local storage | no | `BLOCKED` / the reason |
| `QUARANTINED` | yes | no if local evidence is quarantined; yes if only remote evidence is | no | `BLOCKED` / `quarantined:<object>` |

**Combining closures into one admin value.** Admin `state` is reported per
volume ([Administration](Administration.md)), and a volume belongs to exactly
one dependency closure, so the volume's value is its closure's row. A node-wide
summary, if one is ever shown, is `BLOCKED` if any closure is `BLOCKED`, else
`RECOVERING` if any closure is `RECOVERING`, else `SERVING`. Its `wait_reason`
names the first non-serving closure by UUID order.

The v1 state names map onto the all-origin phases like this: `RECOVERING` →
`STARTING`/`EXCLUDING`/`LOCAL_VERIFY`, `ACQUIRING` → `DISCOVERED`,
`PROMISING`+`FENCING` → `CLOSING`, no v1 state → `SURVEYING`, `SELECTING` →
`SELECTING`, `PERSISTING`+`APPLYING` → `MATERIALIZING`, `ACTIVATING` →
`INSTALLING`, `SERVING` → `SERVING`, and `CATCHING_UP` stays a background
activity after `SERVING`. A v1 name must not stand for an all-origin phase that
has extra predicates (in particular `SURVEYING`). The admin server keeps its
current `RECOVERING`/`SERVING`/`BLOCKED` vocabulary. `normal_publication` stays
`false` until a later task wires these conditions into the serving path.
R22 (task `8z4`) gates the node's serving on them behind an off-by-default
option ([Readiness gating (R22)](Replication-protocol.md#readiness-gating-r22));
`normal_publication` is still `false`.

Options considered: (1) keep the v1 list as authoritative. Rejected: it has no
survey phase and it encodes storage-majority promises. (2) A new readiness
vocabulary in admin. Rejected: it churns the admin 1.0 surface for no safety
gain. (3) **Chosen:** keep the three conditions, map every all-origin and
restart phase onto them, and map them onto the existing admin states, as above.

### Owner and authority discovery (G-06)

Options considered:

1. **etcd only.** It can be read at startup without touching normal I/O. But an
   allocation is not authority (`Replication-protocol.md:36-43`), so etcd alone
   cannot be enough.
2. **Peers only.** Ask any admitted peer. Rejected: two peers cannot prove the
   current authority, and a stale peer could hand out an older one.
3. **Local copy only.** Rejected: a restored or old control root would revive
   an old authority (see the promise rollback rule below).
4. **Chosen: a three-part check, run once at startup, never per I/O.**

The chosen check:

- (a) The node's own durable installed-authority candidate: the exact
  `NormalAuthority` bytes and activation evidence. They are kept in the control
  root, outside payload directories.
- (b) The current activation-authorization registration in etcd, as allocated
  in [Allocation is separate from activation](#allocation-is-separate-from-activation).
  It is read once, in `STARTING`, to learn the current closure-authority hash
  and lineage, together with the sequencer and partner nodes of the activated
  vector. It is a pointer, not authority. If etcd is unreachable in
  `STARTING`, the hint from (b) is missing; `DISCOVERING` then reads it again
  and waits for it.
- (c) The sequencer A named by that authority, over the session opened in
  `EXCLUDING`. A returns the exact `NormalAuthority` bytes, whose
  `NormalAuthorityHash` must equal (b), and states that its incarnation is
  continuous.

The installed authority is the exact `NormalAuthority` that satisfies (b) and
(c) and is consistent with the loaded registry revision and S. The owner is its
`Sequencer` launch. When (a) differs from it, the verified current authority
replaces the local candidate only if it descends from the candidate's lineage.
Otherwise the closure goes to `QUARANTINED`. If etcd is unreachable, the result
is `WAITING(coordination)`. This follows
[Cluster and ownership](../Cluster-and-ownership.md#coordination-without-per-operation-etcd-access):
stop when authority cannot be established, and allow no transfers without
quorum. If A is unreachable or not continuous, the closure takes the A row of
the scope table. R11/R19 implement the installer. This section fixes only the
source and the checks.

### Positive exclusion (`EXCLUDING`)

The old lifetime's rights end only with all four of these facts:

1. **Lifetime lock.** The successor holds the `cluster.Start` lock. The lock is
   free only when no live `Lifetime` holds it: the old process exited, or it
   called `Lifetime.Close`. By the [Static cluster](Static-cluster.md#exclusive-durable-local-lifetime)
   contract, `Close` comes only after every service and socket of that identity
   has stopped and drained. The lock alone does not prove the old process is
   gone; facts 2 and 4 cover what it does not.
2. **Local cache domains.** Either a changed guest boot identity, or a local
   mount-table proof that every FUSE mount of the old session is unmounted
   normally (wait while it is busy; never force).
3. **Non-local client domains** (NFS guests by the
   [cache domain rule](../NFS-guest-path.md#cache-domain-rule); retained 9p, frozen): positive exclusion
   through the frontend barrier contract, or the
   [native fence policy](#approved-isolated-fence-policy-native-vm-stop-v1).
4. **Revocation at the sequencer.** This needs a channel before discovery,
   defined here as the **recovery-only handshake**. Only A needs to revoke: for
   an origin O that is not A, M = A, so A is the only peer that acts on O's
   messages and holds acceptances for O's grants. B is never M for O's grants.
   For a replica-only restart, the other stream creators (delivery senders under
   R12) need no revocation: the successor still opens sessions to every
   reachable peer, a session shows the new incarnation before any receipt, and
   a restarted receiver's coverage counts again only under its new launch
   (R12 D2), so no sender can act on the old lifetime's checkpoints as current.
   The handshake:
   - The successor opens an authenticated transport session to every reachable
     admitted node in S, using the registry addresses. The existing session
     establishment binds the live daemon incarnation of each endpoint
     (`Replication-protocol.md:53-56`).
   - A peer that sees a newer incarnation of node O, before it answers anything
     else on that session, records the known discontinuity for every older O
     incarnation in each closure it sequences or serves as M. Late
     old-incarnation messages and receipts are refused from then on
     (`Replication-protocol.md:212-216`). It treats the new session as
     recovery-only (RecoveryReady traffic, no grants and no acceptances) until
     `INSTALLING`, and confirms the revocation on that session.

   This uses no new message: the incarnation is already in the handshake, and
   the confirmation is the session reaching recovery-only state.

   **Whom `EXCLUDING` waits for.** The successor knows A only after discovery,
   so before full exclusion it narrows the peer set from **hints that do not
   come from the old journal**. Both are verified in `STARTING`:
   - (a) the control-root installed-authority candidate, which names A and B
     per closure;
   - (b) the etcd pointer, which names the activated vector's sequencer and
     partner.

   For each closure, the wait set is every node that (a) or (b) names as A; if
   they disagree, both. A node with neither hint (no candidate, and etcd
   unreachable) cannot yet tell which closures it belongs to, because it reads
   no old journal before exclusion; its wait set is all of S. The hints only narrow whom to wait for; they are never authority.
   A peer that no hint names as A or M for a closure does not block that
   closure, even when it is unreachable. Example: while B is down, a restart of
   remote origin O still gets through `EXCLUDING`, because B is never M for
   O's grants. Safety does not depend on the hints: `DISCOVERING` verifies the
   real A, and if that A has not confirmed revocation, the closure goes back to
   `WAITING(exclusion)` for that peer. Once that A confirms, the closure
   discards the `LOCAL_VERIFY` result it took before full exclusion and repeats
   `LOCAL_VERIFY`, so no disk read made before all four facts held feeds
   `RECONCILING` or a `LifetimeReport`. A peer in the wait
   set that cannot be reached gives `WAITING(exclusion)` for that closure only.

The successor keeps an **exclusion attestation** in its control root. It holds
the facts above, the new incarnation, the boot identity and the per-peer
revocation confirmations. Its SHA-256 goes into the `LifetimeReport` and the
`LifetimeSeal` (field `Exclusion`). The attestation codec is R18 work; it is
not a normal record and no `NormalRef` names it. If any fact cannot be proven,
the result is `WAITING(exclusion)`. A deadline, a dead socket or an unanswered
ping is not exclusion.

#### Exclusion attestation encoding

R18 (`4z4`) implements the attestation as `segment.ExclusionAttestation`
(`internal/journal/segment/origin_source_exclusion.go`). The hand-assembled
golden vector in `origin_source_exclusion_test.go` pins it. All integers are
big-endian; a UUID is 16 bytes; a `Launch` is node UUID then incarnation UUID
(32 bytes).

| Offset | Size | Field | Rule |
| ---: | ---: | --- | --- |
| 0 | 8 | magic | `HFSNEXA\0` |
| 8 | 2 | major | 1 |
| 10 | 2 | minor | 0 |
| 12 | 4 | reserved | 0 |
| 16 | 4 | total length | 24 + body + 4 |
| 20 | 4 | body length | 100 + 32 × count |
| 24 | 16 | `Cluster` | nonzero |
| 40 | 32 | `Old` launch | nonzero node and incarnation |
| 72 | 32 | `Successor` launch | same node as `Old`, different incarnation |
| 104 | 16 | `Boot` identity | nonzero; the successor's guest boot identity |
| 120 | 1 | fact 2, local cache | 1 = boot identity changed, 2 = every old FUSE mount unmounted normally |
| 121 | 1 | fact 3, non-local clients | 1 = none enrolled, 2 = frontend barrier, 3 = native fence |
| 122 | 2 | count | 1 to 1024 |
| 124 | 32 × count | revocations (fact 4) | each a peer `Launch` that confirmed on a recovery-only session; nonzero, node differs from `Old.Node`, strictly ascending by node then incarnation |
| end − 4 | 4 | CRC32C | Castagnoli, over every preceding byte |

Decoding accepts only exact, canonical bytes: trailing bytes, a wrong length
or count, an unknown version, nonzero reserved bits and a bad CRC are all
rejected. `Exclusion` is the SHA-256 of these exact bytes. Fact 1 (the
`cluster.Start` lock) has no field: only the successor `Lifetime` that holds
the lock writes the attestation.

Two encoding choices were decided under the owner's delegation (R18 review 1):

- **`ClientsNone` is a fact-3 proof.** Fact 3 is about non-local client
  domains (retained 9p, other guests). When the registry enrolls none for this
  node, the fact holds vacuously, and value 1 records that. It is not a
  shortcut. If a non-local domain is enrolled, only the frontend barrier (2)
  or the native fence (3) satisfies fact 3.
- **No encoding for an empty wait set.** An attestation needs at least one
  revocation. Every restart that this addendum covers (an origin-only or
  replica-only restart under a continuous A) has A in its wait set, and fact 4
  needs A's confirmation. A restart of A itself needs the complete transition
  (`er3`/`fr3`), which this attestation does not cover. A node whose wait set
  is empty therefore cannot write an attestation; it stays `WAITING(exclusion)`.

### Old journal stream continuation and torn tails (G-04, stream route)

**Route (redone after review).** After positive exclusion and A's seal, the
successor **continues the old journal stream** for every volume. The
`OriginStream` identity (including its journal incarnation) stays the same;
only the frame creator `Launch` changes to the successor's daemon incarnation.
This is the route that [Normal format](Normal-format.md) already describes
("writing under a later daemon lifetime requires external reconciliation and
does not change old refs", `Normal-format.md:76-77`), and the `OriginStream`
doc comment states it too (`normal_types.go:10-11`). The external
reconciliation is `RECONCILING` plus the `LifetimeSeal`. Continuing the stream
keeps the existing graph rules for results (`normal_graph.go:165`) and fragments
(stream equals the grant's origin stream) valid. The new incarnation is carried
at the session level and by the frame creator, not by a new stream.

Old frames are never rewritten. The first frame the successor appends to each
continued stream is its `LifetimeReport` for that stream.

Options considered for a crash during an append (`segment.OriginSource` writes
one exclusive file per frame and syncs the file and its directory before
`Append` returns, so the last file can be complete but unacknowledged, or
partial):

1. **Fail closed forever (status quo).** Safe, but every crash during an append
   would need an operator. That contradicts automatic recovery of ordinary
   failures ([Recovery](../Recovery.md)).
2. **The origin truncates or repairs on reopen by itself** (like the v1
   `Repair` callback). Rejected. It contradicts `Normal-format.md:202-205` and
   `Filesystem-service.md:44-46`, and the origin alone cannot know whether its
   bytes were asserted durable to M.
3. **A fresh journal incarnation per lifetime** (round-1 choice). Rejected: a
   successor DECLINE or result in a new stream breaks `normal_graph.go:105` and
   `:165`.
4. **Chosen: an evidence-preserving tail release that A authorizes.** It is the
   all-origin form of the v1 rule ([Journal format](Journal-format.md#torn-tails-corruption-and-recovery)):
   ignore an incomplete tail only after authority proves that no protected or
   accepted record is discarded, keeping the original as evidence.

The rules:

- A **complete, decodable, creator-matching** final frame counts as present. Its
  file and directory are resynced, and the stream continues after it. A COMMIT
  in it is a durable COMMIT that may have been synced, and is adopted (boundary
  class `pending`).
- A **partial** final frame (sequence n) is not a durable choice. `LOCAL_VERIFY`
  records it as torn-tail evidence (stream, n, length, SHA-256) in the
  successor's report, and leaves it in place. A classifies it against its
  continuous ledger:
  - The test is on **what O asserted durable, not on which frame an acceptance
    targets.** An acceptance may target an earlier frame and still carry
    `DurableThrough >= n` (`normal_validate.go:37,40` require only
    `DurableThrough >= Target.Sequence`). So A checks **every retained
    acceptance for that stream, in every phase that carries `DurableThrough`**:
    CHOICE (2) and RESULT (3). PREPARED (1) always carries 0. The same test
    applies to any other durable-prefix assertion A holds from O for that
    stream: the R01 `Durable.Through` control body
    ([Replication protocol](Replication-protocol.md), R01 message-schema
    addendum), `NormalFrontier.Durable`, the `Sources` of a `NormalRecovery`,
    and the `SourceCoverage.Through` of a retained barrier or frontier. The list
    is not exhaustive: any durable-prefix assertion counts.
  - If every such value is below n, nothing at or past n was ever asserted
    durable. A lists the evidence in the `LifetimeSeal`'s `Torn` field. Only
    after the seal is durable does the successor **release** the tail
    ([path and order below](#torn-evidence-release)). The stream then continues
    at sequence n.
  - If any value is n or more, bytes that were asserted durable are missing.
    That is corruption, not a torn write. The closure goes to `QUARANTINED`,
    M's retained bytes are preserved as evidence, and only `er3` or explicit
    loss recovery may proceed.
- A missing or bad frame **before** a later frame is corruption, as in
  [Journal format](Journal-format.md#torn-tails-corruption-and-recovery).
- When A is not continuous (`er3`/`gr3`), the same classification uses the
  sealed survey's acceptance evidence in place of A's ledger.

#### Torn-evidence release

The released evidence lives **outside the stream directory**, so
`OpenOriginSource` stays truly unchanged. Its `discover` (with the R13 rolling
source, together with the frame-size check in `readFile`) rejects any entry in
`OriginDirectory(stream)` that is not a mode-0600, single-link frame or seal
file, so a subdirectory or foreign name there would break every later reopen. The
evidence path is a sibling tree under the same `origin-v3` root:

```text
origin-v3/torn-evidence/<cluster>/<volume>/<generation>/<configuration>/e<epoch20>/<origin>/<journal-incarnation>/s<sequence20>.<sha256-hex>.partial
```

It mirrors `OriginDirectory(stream)` after the `torn-evidence` component.
`torn-evidence` cannot collide with a cluster UUID, and no code scans the
`origin-v3` root. The tree is on the same filesystem as the stream, so the
rename is atomic.

Permissions: every evidence directory is mode 0700, owned by the daemon UID,
with no symlink component (the same private-parent rule as the stream
directories). The evidence file keeps the frame file's own inode: mode 0600,
link count 1, bytes unchanged.

Order (R18 implements it; any failure stops and keeps state for retry):

1. Verify the partial file's length and SHA-256 against the sealed `Torn`
   entry. On a mismatch, refuse and go to `QUARANTINED`.
2. Create each missing evidence directory with mode 0700, fsyncing its parent
   after each creation.
3. fsync the partial file, so its bytes are durable as they are.
4. If the target name already exists: if its bytes match the sealed hash and
   the stream file is gone, the release is already done (continue at step 6).
   Otherwise refuse and go to `QUARANTINED`. The target name includes the
   hash, so a match proves identity.
5. `rename` the stream file to the target name.
6. fsync the evidence directory, then fsync the stream directory.
7. `OpenOriginSource` the stream. It now sees a contiguous prefix through n-1
   and resyncs it.

After a crash, the file is in exactly one of the two places, because the rename
is atomic. Retry repeats from step 1 for whichever copy exists, and steps 6 and
7 are idempotent. The bytes are never modified or deleted.

R18 adds the read-only inspection (verified prefix plus torn evidence) and this
sealed release operation. Neither is an automatic repair: each release needs a
matching durable `LifetimeSeal`. `origin_source_test.go:97` stays valid, and
`fsservice` v1 behaviour is untouched.

### Ledger persistence for reconciliation (G-10)

**A's grant ledger.** Options considered:

1. RAM only. Enough while A is continuous, but nothing durable is left for a
   later survey.
2. Durable before every send. That is G-13; R01 decided A appends grant frames
   asynchronously and O's synced fragment is the first durable copy.
3. **Chosen:** keep the RAM ledger, plus one **durable per-lifetime seal**
   written at reconciliation: the new kind `LifetimeSeal`
   ([R02 dependency](#codec-dependency-for-r02)).

Before A installs the successor of node O for a closure, A appends and syncs
one `LifetimeSeal` to its own origin stream for the closure member with the
lowest volume UUID. Every ref in it must resolve to durable bytes, so A first
flushes its pending asynchronous grant and acceptance frames for O's old
lifetime. The seal is the "continuously retained and now durably sealed grant
ledger" that `Takeover.md:88-93` accepts as frontier evidence. It is not a
transition promise and carries none: a restart under continuous A allocates no
epoch or term, so the rule that a new proposal exceeds every validated promise
is untouched.

**M's acceptance ledger.** Options considered:

1. RAM only.
2. Synchronous persistence before emitting. Rejected: it adds a disk wait to
   every normal acceptance, against "initially RAM"
   (`Replication-protocol.md:206-210`).
3. A separate side store or format. Rejected: new format and storage, for no
   gain.
4. **Chosen:** M persists each acceptance it emitted **asynchronously, as the
   exact existing `MemoryAcceptance` frame (creator M), in M's own origin
   stream** for that volume, under `origin-v3/.../<M node>/<M journal
   incarnation>/`. The creator equals the stream origin (G-03). The existing
   3.0 codec accepts this; nothing new is needed.

A durable acceptance records that it was emitted. It is evidence for seals and
surveys. It never proves current retention, never satisfies a protocol phase
and never releases retention. B does the same, for use as evidence by
`er3`/`fr3`. The 4096-frame source cap applies, and rotation is R13/R15 work.

### Codec dependency for R02

**This is a dependency for R02 (the implementation of the R01 format
additions), not something the existing codec carries.** R17 asks R02 (or the
task the orchestrator assigns it to) to add the following as **normal 3.1
`HFSNREC` record kinds** (minor 1). Existing 3.0 kinds, bytes and goldens stay
unchanged. A 3.0-only reader rejects a minor-1 frame, as the strict
version rules already require, and upgrade order is `rr3` work. Kind numbers 14
and 15 are provisional. If R12 or R13 claims them first, R02 assigns the next
free numbers. `NormalRef.Kind` widens from `enum=1:13` to cover them.

`TornTail = Stream:OriginStream || Sequence:u64 min=1 || Length:u64 ||
SHA256:Hash`.

| Kind | Fields (declaration order is byte order) | Validation (`validateNormal`) |
| ---: | --- | --- |
| 14 `LifetimeReport` | `Authority Hash`; `Old, Successor Launch`; `Attempt uuid`; `VerifiedThrough u64` (last verified frame of this stream; 0 if none); `Last *NormalRef` (exact ref at `VerifiedThrough`); `Torn *TornTail`; `Fragments, Choices, Results []NormalRef` (frames of the `Old` launch in this stream; a grant appears here as its `OriginFragment`, since `NormalGrant` frames live in A's stream; max 4096, sort); `Exclusion Hash` | Creator == `Successor`; `Successor.Node == Old.Node == Stream.Origin`; `Successor != Old`; record `Sequence == VerifiedThrough+1`; `Last` present iff `VerifiedThrough > 0`, with `Last.Stream == Stream` and `Last.Sequence == VerifiedThrough`; if `Torn` is present, `Torn.Stream == Stream` and `Torn.Sequence == VerifiedThrough+1`; ref kinds are fragment / choice / result, each with `Stream == ` this stream and creator `Old`. |
| 15 `LifetimeSeal` | `Authority Hash`; `Old, Successor Launch`; `Attempt uuid`; `State u8 enum=1:2` (EMPTY=1, COMPLETE=2); `IssuedThrough u64`; `Grants, Unresolved []NormalRef` (grant refs; max 4096, sort); `Retained []NormalRef` (acceptances A emitted to `Old`; max 4096, sort); `Reports []NormalRef` (one `LifetimeReport` per continued stream; max 4096, sort); `Torn []TornTail` (max 4096, sort); `Exclusion Hash` | `Successor.Node == Old.Node != ` creator node; `Successor != Old`; `Unresolved ⊆ Grants`; EMPTY means `Grants`, `Unresolved` and `Retained` are empty (`Reports` and `Torn` may be non-empty); every `Torn` entry equals the `Torn` of one listed report; ref kinds as named. |

Graph rules (`VerifyNormalGraph`):

- **`LifetimeSeal`:** its creator equals the `Sequencer` of the `NormalAuthority`
  whose hash is `Authority`. The verifier gets those authority bytes as an
  **explicit input**, not from the graph: the exact `HFSNOBJ` authority object
  (object kind 1) of the installed authority. The node holds it in its control
  root, verified in `DISCOVERING` (G-06). This matters for an EMPTY seal, whose
  graph may hold no record that embeds the authority. If the input is missing
  or its hash differs, verification fails as missing evidence. Every listed ref resolves to actual bytes. Every
  listed report has the same `Old`, `Successor`, `Attempt`, `Authority` and
  `Exclusion`.
- **Narrow change to the `OriginChoice` rule at `normal_graph.go:105`.** Today
  it requires `r.Creator == g.OriginLaunch`. Also accept `r.Creator !=
  g.OriginLaunch` when **all** of these hold:
  - `p.Choice == DECLINE` (which already implies `p.Prepared == nil`,
    `normal_validate.go:27`);
  - the graph contains a `LifetimeSeal` S with `S.Old == g.OriginLaunch`,
    `S.Successor == r.Creator`, `S.Authority == NormalAuthorityHash(g.Authority)`,
    and `p.Grant ∈ S.Unresolved`;
  - S lists a `LifetimeReport` in stream `r.Stream` whose sequence is below the
    choice's sequence.

  `r.Stream == g.Origin` and the fragment rule stay as they are. A successor
  COMMIT of an old-lifetime grant stays rejected.
- **No change** for `NormalResult` (`:165` checks only the stream, which is
  continued) or `MemoryAcceptance`: a result written by the successor in the
  continued stream already passes.

**Owners.** The codec, validation and graph work is R02's (`ny4`'s
implementation task), or the task the orchestrator assigns. The sealed tail
release, the read-only inspection, the exclusion attestation and the restart
runtime are R18's. R02b (`9z4`) implemented kinds 14 and 15, so `7r3` can
encode the `staged` and torn-tail classes; the `WAITING(codec-3.1)` hold no
longer applies.

### Origin-only and replica-only reconciliation

These phase rules cover the restart of node O under a continuous A.

**Report and seal (`RECONCILING`).** For each continued stream, the successor
acts as a recovery-only reporter on its intact disk (`Takeover.md:83-85`). It
builds the exact `LifetimeReport` frame for the next sequence of that stream,
which is n when a tail will be released. It sends the bytes to A as a normal3
record over the recovery-only session, without appending them yet. A checks
every report against its ledger. Any difference between grants, choices or
bytes sends the closure to `QUARANTINED`, with both versions kept. A then
appends the `LifetimeSeal`, which names the reports by their exact refs. In
`INSTALLING` the successor releases sealed tails and appends the identical
report bytes. Appending the same bytes again is a no-op, so a retry after a
crash is safe. Between the seal and that append, the seal's report refs have
no bytes yet. Graph verification then reports them missing, as it does for any
absent ref, and the reports count as not yet durable. If the successor crashes
in that window, the next lifetime starts again at `STARTING`. A writes new
seals with a new `Attempt`: one per earlier launch that still has unresolved
grants or frames in the stream, each naming the new `Successor`, each with its
own report. The old seal stays as evidence. A seal whose report refs never
come to exist is void: the DECLINE rule needs a listed report that is actually
present. While O is unreconciled, A issues no grant to O. The closure's
single outstanding grant still blocks other origins while an O grant is
unresolved, as normal operation does (`Replication-protocol.md:159-160`).

**Worked example: re-seal after a successor crash.** Node O, one stream S.

1. `launch0` holds grant g1, staged as an `OriginFragment` at S:5, with no
   choice. Its last frame is S:6 (complete). `launch0` crashes.
2. `launch1` restarts. It builds report R1 at S:7 (`Old=launch0`,
   `Successor=launch1`, `VerifiedThrough=6`, `Fragments=[S:5]`). A writes seal
   Σ1 (`Old=launch0`, `Successor=launch1`, COMPLETE, `Unresolved=[g1]`,
   `Reports=[R1]`). `launch1` appends R1 at S:7, then crashes before it
   appends the DECLINE.
3. `launch2` restarts and verifies S through S:7. Two earlier launches now need
   seals, so `launch2` builds two reports, each at the next sequence:
   - R2a at S:8: `Old=launch1`, `VerifiedThrough=7`, `Fragments=[]`. It covers
     R1, the only frame `launch1` wrote.
   - R2b at S:9: `Old=launch0`, `VerifiedThrough=8`, `Fragments=[S:5]`.

   If S had ended in a torn file, only the first report (R2a, at the torn
   sequence) would carry `Torn`.
4. A writes Σ2a (`Old=launch1`, `Successor=launch2`, EMPTY, because `launch1`
   had no grants; `Reports=[R2a]`) and Σ2b (`Old=launch0`, `Successor=launch2`,
   COMPLETE, `Unresolved=[g1]`, `Reports=[R2b]`), both with the new `Attempt`.
   Σ1 stays as evidence.
5. `launch2` appends R2a and R2b, then the DECLINE for g1 at S:10. The graph
   rule accepts it through Σ2b: `Old == g1.OriginLaunch == launch0`, creator
   `launch2 == Successor`, g1 is in `Unresolved`, and R2b (S:9) is below S:10.

Variant: if `launch1` had crashed **before** appending R1, S ends at S:6.
`launch1` wrote no frames and held no grants, so only `launch0` needs a seal.
R2 goes at S:7 with creator `launch2`, and Σ1 is void because R1 never exists.
A still records `launch1` as revoked.

**Incoming boundary classes** ([table above](#loss-restart-and-composition-boundaries))
under an origin-only restart:

| Class (seed) | Origin-only restart treatment |
| --- | --- |
| Grant, candidate or PREPARED_ACCEPT; no durable choice (`staged`) | If the grant is durably staged in the old stream: after `INSTALLING`, the successor appends a DECLINE for it in the continued stream (allowed only by the R02 graph rule above), and A resolves NO_EFFECT by the ordinary rule. The successor never COMMITs an old-lifetime grant, and acceptances sent to the old incarnation are void. If the grant is **not** durably staged at O, the result is `WAITING(origin-grant-not-durable)`. The dz3 model blocks there too, see the model check below. |
| Partial final frame (torn tail) | Classified by G-04. If no retained acceptance (or other durable-prefix assertion) for the stream has `DurableThrough >= n`, the tail is released under the seal to the `torn-evidence` tree, and the grant is then treated as `staged`. Otherwise `QUARANTINED`. |
| Durable DECLINE; NO_EFFECT/result incomplete (`decline`) | A completes the NO_EFFECT selection. The successor appends the result to the continued stream, and M retains it. |
| Durable COMMIT; COMMIT_ACCEPT, selection or result unknown (`pending`) | The successor resends the exact commit fragment from its verified disk. M accepts again over the successor's session. No `MemoryAcceptance` field names the origin incarnation, so the new incarnation is bound at the session level, not in the acceptance bytes. A selects, if it has not yet. RESULT_PROTECTED continues with the result appended to the continued stream. No re-execution. |
| Selected and result protected; publication barrier incomplete (`result`) | A finishes publication. The old frontend domains count as excluded through `EXCLUDING`; their acknowledgement is never assumed. |
| Published with lost or unobserved reply (`published`) | Nothing changes at A. The result stays the stable answer for the claim, and the old frames stay pinned. |
| External reply completed (`replied`) | Preserved. The old frames stay pinned until a verified replacement and protected release exist. |

A's committed view does not change during any of this. A restarted non-owner
never serves its local applied tree; its reads route to A. Unknown results are
rebuilt from the immutable grant and selected evidence, never by re-execution.
Old frames stay pinned as sources (`pin`) until `8r3` replaces them.

**Replica-only restart.** This is an R member whose old lifetime had no
unresolved grants: the seal is EMPTY, or COMPLETE with an empty `Unresolved`.
It goes through the same phases and then `CATCHING_UP`. Catch-up replays exact
source frames, or installs a pinned verified checkpoint plus suffix, into gated
private roots, by `5r3` delivery and the receiver checkpoint record of R12. A
trimmed-history start without that checkpoint path is
`WAITING(checkpoint-bootstrap)`. Current genesis-only replay is not
checkpoint-aware startup.

### 7r3 clause-to-mechanism check

| 7r3 clause (reconciliation table) | Mechanism |
| --- | --- |
| Restart under installed multi-origin authority | Scope table plus authority discovery (G-06). |
| Reconcile origin journals | `EXCLUDING` before any read, `LOCAL_VERIFY` read-only verification, `LifetimeReport` against A's ledger, `LifetimeSeal` (G-10), sealed tail release and continuation of the old stream (G-04). |
| Unknown slots | The boundary-class table: DECLINE by the successor under the R02 rule, adopted COMMIT, or WAITING/QUARANTINED. |
| Unknown results | Rebuilt from the immutable grant and selected evidence, and reprotected through RESULT_PROTECTED in the continued stream. |
| Committed logical cut | A's continuous view is unchanged. Non-owner reads route to A. Replica backing catches up through `CATCHING_UP`. |
| Preserve incarnation fencing | Fresh lifetime, revocation in the recovery-only handshake, `EXCLUDING`, the seal's `Successor` binding and the explicit `INSTALLING`. |
| Checkpoint-aware trimmed startup | `CATCHING_UP` through a pinned checkpoint plus suffix. Otherwise `WAITING(checkpoint-bootstrap)`. |

### RC17 implementation decisions

Status: implemented by task `yz4` (RC17), 2026-12-12, pre-zq3, in
`internal/recovery/loss` (plan, approval, `L0`–`L7` machine, step store,
namespace set and rejection mapping, `Command` with the audit outcomes),
`internal/journal/record/normal_loss*.go` (kind 19 codec and graph rules) and
`internal/admin/loss_codec.go` (operation names, request type, canonical plan
and approval documents, `LossEvent` audit record). `fullrestart.Coordinator`
gains `OfferLoss`, which puts RC17's computed offer into the report. Sim R08
is defined in [Simulation](Simulation.md#accept-loss-scenario-r08-rc17).
Nothing is wired into the admin server, the daemon or the serving path (W1,
W2), and loss activation stays gated until grants carry typed request
identities (W2). Each decision below is **decided 2026-12-12 under the owner's
delegation; the owner may override**.

- **Numbering.** Kind 19 shares HFSNREC minor 2 with the RC05 kinds 32/33;
  `NormalRef.Kind` stays `enum=1:33` and 16 and 20..31 stay holes. A
  `LossSuffix` set sorts and is unique by stream (one suffix per stream); a
  `PreservedCopy` set by (holder, stream). `NormalRequestID` is a Go value
  (`loss.RequestID`) only: its wire codec belongs to the W2 request-document
  version.
- **Graph rules.** `record.VerifyNormalLoss(open, frame, successor,
  predecessors)` takes the stream's first `OriginOpen` frame as well, so
  "directly after the first open" is checked on bytes (same stream, same
  creator, sequence 1 then 2). `record.VerifyLossLineage` refuses any ref
  inside an excluded suffix.
- **Registry.** `internal/coord` has neither `loss_hold` nor the namespace
  serial counter. `L2` runs against the `loss.Registry` interface, implemented
  in the simulator by `MemRegistry`; adding both to coord is W2. `Reserve` is
  idempotent by transition. The emergency registry is the `loss.Emergency`
  interface (`MemEmergency` in the simulator).
- **Plan and approval wire.** The plan keys are `evidence_sha256`, `cluster`,
  `closure`, `transition`, `expected_registry_revision`,
  `expected_policy_revision`, `emergency` (`revision`, `intents`, `active`;
  both arrays must be empty), `predecessors`, `cuts` (`volume`, `authority`,
  `sequencer`, `serial`, `certificate`), `baselines`, `suffixes`,
  `uncertain`, `preserve` (`holder`, `stream`, `through`, `last`), `former`
  (`launch`, `route`, `attestation`; never route `none`), `prospective`
  (`a`, `b` on distinct nodes) and `observed_max_serial`, encoded like the
  evidence report. The approval's `approver.pid` is `null` when unknown and
  `acknowledged.excluded_slots` is copied from the report's offer.
- **Audit record.** `LossEvent` is a separate record type (the admin event
  fields plus `closure`, `plan_sha256`, `approval_sha256`, `transition`,
  `step`). `AuditLog` still validates only admin1.0 `Event` lines, so W2 must
  extend it before writing loss events to that file. An unknown operation's
  single `denied` event uses the admin1.0 `Event` spelling. A refusal before
  `L1` completes has `step` `null`; a hold names the step it stopped before or
  in.
- **Step boundaries.** `L2` completes once the reservation passes the
  rollback check; the spec's "last, re-read the emergency registry" is the
  recheck before `L3`, at the same boundary. An unreadable emergency registry
  is a machine hold (`emergency-unreadable`, a wait), not a new report wait
  reason; how holds are reported beyond `loss-status` is W2. Holds write no
  completion. A `registry-rollback`, `exclusion-unproven` or
  `emergency-unreadable` hold is retried: a resume reruns the held step under
  the same plan digest. A stored attempt bound to another plan refuses.
- **Emergency-active is terminal.** (Review round 1.) An `emergency-active`
  hold appends a durable hold entry (`Entry.Hold`, no completion) to the step
  store. From then on `New` refuses the transition and `Run` refuses on the
  same machine, also after the emergency workflow ends: the old plan's
  predecessors and cut are stale once successor authorities carry the
  emergency generation. Only a superseding plan and approval under a new
  transition continue the closure, as "Emergency recheck" requires. The
  reservation and `loss_hold` stay; releasing or superseding them is W2.
- **Approval on every run.** (Review round 1.) `L1` verifies the token against
  the exact plan bytes, the current evidence digest, the registry and policy
  revisions and the emergency state, and persists the token's digest. Every
  later run (`loss-resume`, or `accept-loss` over a stored attempt) requires
  the presented token's digest to equal that stored digest; anything else,
  including a fresh approval of the same plan, is rejected with no effect.
  The evidence digest and the registry and policy revisions are checked at
  `L1` only, because `L2` itself moves them; the emergency state is rechecked
  before each of `L3`–`L7`.
- **`L4` inventory.** For each predecessor, every former launch's
  origin-choice domain, the old A's sequencer gate and the old B's partner
  memory, closed by the RC08 `Closer` with the re-verified exclusion
  attestations. The promises come from the `Lineage` input (the RC09
  controller's derivation: one per predecessor, one transition, the
  reservation revision), persisted through the RC07 store interface at A and
  B.
- **Kind-19 frames.** New A's stream is the `Lineage` input; the open's and
  record's operation and segment UUIDs are derived from the transition and
  `Observed` is zero, so a resumed attempt writes byte-identical frames.
- **R08 wait reason.** Old A's report is `MISSING` and no equivalent exists
  because no source holds K3. Under the RC16 priority the report's
  `wait_reason` is therefore `missing-report`; the `missing-source` of R08
  step 5 names why no equivalent is possible. R08 asserts `missing-report`.
  Nobody holds K3's grant, so the offer's `excluded_slots` is 0 and K3 is
  reported through the excluded suffix and `unknown_outcomes`.

### Consistency with the dz3 model

[AllOrigin.tla](../../spec/tla/AllOrigin.tla) profile `AllOriginRestart`
(remote origin X, `Transition="none"`) maps onto this addendum like this:

- `STARTING` is local and below the model: the new incarnation takes no
  protocol role until exclusion completes.
- `FenceOrigin` → `EXCLUDING`. It precedes the next step, as in the model.
- `RestartOrigin` (needs `OldActive /\ OwnerRunning`, which is continuous A, an
  intact disk, and `originFenced`) → `LOCAL_VERIFY`+`DISCOVERING`.
- `ReconcileOrigin` → `RECONCILING`+`INSTALLING`. It needs every grant to X to
  have `disk>0`; that is why a grant that is not durably staged leads to
  WAITING. It resets X's `learned` (old-incarnation acceptances are void) and
  sets `pin` (old sources stay pinned).
- `Grant` refuses `known` origins, which matches "no grant to an unreconciled O".
- The successor's DECLINE is the model's post-reconcile `Decline`. The model
  does not tell launches apart; the R02 graph rule is what lets the successor
  launch make that choice in the bytes.
- Re-accepting a durable COMMIT is `Emit`/`Deliver` with the new `stamp`.

The successor never COMMITs an old grant, although the model allows it. That
only removes behaviours, so safety is kept. Torn tails and their release,
exclusion facts, authority discovery and the stage-then-DECLINE route for a
grant that was never staged are **outside** the model. Runtime acceptance of
that route needs a model extension; until it exists, the route stays WAITING.
No model or runtime check was run for this addendum.

## Promotion, partner replacement and returning owner (fr3)

Status: specification addendum, task `fz4` (RC03 of the recovery split),
2026-12-12. **Unimplemented.** Every decision below was **decided 2026-12-12
under the owner's delegation; the owner may override.** It restates the `fr3`
part of the v1 appendix ([Activation, partner changes and rejoin](#activation-partner-changes-and-rejoin))
in all-origin terms and **supersedes that appendix section for all-origin
operation**. It changes no codec byte and no serving-path code. The sim work
is RC14 (pair choice, promotions, B replacement) and RC15 (returning owner);
the model work is RC06. No model or runtime check was run for this addendum.

### Vocabulary

| v1 term | All-origin term |
| --- | --- |
| Primary, owner | A, the sequencer and preferred owner of the closure |
| Synchronous partner | B, A's distinct memory partner **for owner-origin operations only** |
| Asynchronous replica | A member of the installed placement R other than A and B (C in a three-node lab) |
| Writer, client node | Origin W: any member of the admitted origin set S, possibly outside R |
| Partner memory, volatile tail | The retained RAM of the memory recipient M: M = B when the origin is A, M = A when the origin is W ≠ A ([Replication protocol](Replication-protocol.md)) |

"The partner's volatile tail" only exists for owner-origin work. For a remote
W the RAM copy is A's own view, which is lost with A; the surviving source of
W's operation is **W's durable origin stream**, collected through W's sealed
report. A recovery never treats B as holding W's operations.

### Choosing the prospective pair (A', B')

The controller chooses the prospective pair once per attempt, at `DISCOVERED`,
and records it in the allocation as the attempt's intended roles. A changed
pair needs a successor attempt with fresh allocation and higher epochs/terms;
the allocated vector is never edited in place (see
[Allocation is separate from activation](#allocation-is-separate-from-activation)).

1. **Eligible set.** A node is eligible for A' or B' only if it is in the
   installed R of **every** closure member, is an admitted normal member of S,
   is Alive and RecoveryReady in a launch the controller has verified, holds a
   compatible configuration/incarnation lineage and can reserve the transition
   reserve plus the complete projection, sources, claims, results and pins. A
   node outside R (including the hottest outside writer W) is never eligible;
   moving it into R is a separate placement transition (`nr3`).
2. **The replaced node.** The node whose loss caused the transition is not
   eligible as A' in that transition. A former A that returns in a new
   recovery-only launch may become **B' only**, and only after its
   classification below is complete and it meets the same `MATERIALIZING`
   predicate as any B'. This keeps a two-survivor closure recoverable without
   giving the old owner back its role.
3. **A' ranking.** An explicit preference recorded in the allocation request
   (for example R04's "lagging replica as A") wins among eligible nodes. No
   admin command or allocation field carries it yet: the field is reserved
   for the controller and closure-reservation work (RC10, RC14) and is
   test-only until an admin command is specified.
   An unknown or ineligible preferred node is refused, never substituted. Otherwise prefer the former B when it is eligible and
   its RAM continuity is intact, because it already holds the owner-origin
   tail. Otherwise prefer the eligible node with the longest verified durable
   coverage of the predecessor's selected cut, compared per volume on selected
   serials only, never on local stream positions. Ties go to the smallest node
   UUID.
4. **B' ranking.** Choose the distinct eligible node with the same order,
   excluding A'. If none exists, the closure waits in
   `WAITING(partner-unavailable)`. There is no automatic single-node mode; only
   explicit [emergency mode](../Emergency-mode.md) can run without B.
5. **Ranking is an efficiency rule, never a history rule.** History is chosen
   only by the slot rules of the [state machine](#all-origin-transition-state-machine).
   A' and B' both stay gated until `MATERIALIZING` holds for the complete
   selected graph; neither the ranking, a larger sequence, a smaller UUID nor
   an etcd answer waives a fetch backlog.

### Losing B while A stays continuous

**Decision: new owner-origin work is gated, and so is every slot after an
owner-origin slot that B had not retained.** This replaces the v1 rule (stop
all protected completions and possibly restart the owner's guest). Slots are
strictly serialized: every grant names its exact predecessor selected-slot
certificate ([Replication protocol](Replication-protocol.md)), A grants the
next slot only after the current one is selected and published, and a
NO_EFFECT needs M's retained durable DECLINE "before reply/next grant". A
cannot count itself as M, and it publishes an owner-origin slot only after B
retains its RESULT. So the gate scope depends on the **head slot**, the granted
but not yet published slot at the moment A detects B's loss. The head slot is
**unretained** when the B acceptance A needs for its next step (CHOICE to
select, RESULT to publish) is missing:

| Head slot at B loss | Mechanism | Gate scope until B' is installed |
| --- | --- | --- |
| None, or a W slot (W ≠ A) | Nothing to resolve: M for that slot is A. | Owner-origin only. W+A slots keep being granted, selected and published under the unchanged installed authority. |
| Owner-origin, A has **no** durable choice | A, as origin, serializes with its own append pipeline and durably appends an `OriginChoice` DECLINE for the grant. That irrevocably rules out COMMIT. The slot is **unretained**: no second host holds the DECLINE, so A cannot select NO_EFFECT yet. | Every later slot of every origin. A grants nothing until B' retains the DECLINE. |
| Owner-origin, A has a durable COMMIT that B did not accept (no CHOICE acceptance) | The COMMIT cannot be declined. The slot is unretained. | Every later slot of every origin, until B' retains the COMMIT. Its client reply and same-ID retries wait. |
| Owner-origin, selected after B's CHOICE acceptance, but B's RESULT acceptance missing | Publication needs B's retained RESULT (`ResultEvidence` in the [AllOrigin model](../../spec/tla/AllOrigin.tla)), so the slot stays selected but unpublished. Its result is unretained. | Every later slot of every origin, until B' retains the result. |
| Owner-origin, B's RESULT acceptance arrived before loss | The slot is retained; A publishes it normally. | Owner-origin only, from the next slot on. |

Further rules:

- A immediately stops issuing new owner-origin grants. A's own frontend
  requests get `REQUEST_REPLY` QUEUED or BUSY; none is declined by timeout.
- While no head slot is unretained, W+A slots continue: their required
  hosts are W durable plus A RAM. Reads at A continue in all cases. A's serving
  generation, view and cache domains are **not** closed, and A's guest is not
  restarted.
- An unretained head slot is resolved only by the partner replacement profile
  below (`SELECTING` to `INSTALLING`). If no B' is eligible, the closure waits
  in `WAITING(partner-unavailable)`: owner-origin only with no unretained head,
  **all** grants with one.
- A refuses every later receipt from the old B incarnation (authz plus the
  stored promise). The old B's partner rights are thereby revoked by A alone,
  so no physical fence of the old B is needed for the partner role. The old B
  node's **origin** role is separate: a crash is that origin's restart
  (`7r3`); a partition is the ordinary origin-partition path, so its
  outstanding grant is resolved before `INSTALLING` (see that row), and afterwards any frame or receipt it sends under the
  predecessor authority is refused by authority mismatch.

**Partner replacement profile.** Installing B' changes the authority's B
binding, so it is a closure transition with the seven phases, specialized
because A is continuous:

| Phase | Partner replacement profile |
| --- | --- |
| `DISCOVERED` | Reserve the closure and record B'. W+A grants are not gated beyond the head-slot rule above. |
| `CLOSING` | A durably revokes the old B incarnation: the transition promise is persisted before the revocation counts, and A's authz refuses the old incarnation from then on. This revocation **is** the positive exclusion of the old B's partner role. No guest stop. |
| `SURVEYING` | The missing-report rule needs both positive exclusion and durable equivalent evidence. Exclusion: the `CLOSING` revocation. Equivalent: A's continuously retained, now durably sealed owner-origin ledger, because B only ever accepts records A sent and A's owner-origin choices are on A's disk. If A's continuity is lost at any point, abandon the profile and use the crash path. |
| `SELECTING` | All slots before the head are already selected and published by A. An unretained head slot is resolved from A's continuous ledger and its exact durable choice: a DECLINE gives NO_EFFECT, a COMMIT gives that COMMIT with its fixed result; a head already selected keeps its selection and only its result is carried. The resolution is recorded as a recovery selection that links the old grant, fragment, choice and result. No other slot changes. |
| `MATERIALIZING` | B' durably holds the selected cut up to a recorded boundary slot, plus the unretained head slot's grant, fragment, choice, result and recovery selection, verified by its current-incarnation durable receipt (R15 receiver, R16 sender). This durable copy is the retention the head slot was missing. |
| `INSTALLING` | A stops issuing grants of all origins. If the head slot is a W slot, A waits until W durably chooses and A publishes it, or until W's sealed close report (or a verified equivalent after W's positive exclusion) resolves it by the ordinary slot rules: a durable DECLINE gives NO_EFFECT, a durable COMMIT is adopted, sealed closed absence gives NO_EFFECT. Closing or fencing W alone does not resolve the slot, and a timeout never frees it, so a partitioned W makes this step wait in `WAITING(origin-close)`. A then installs the new authority with B' and the recorded selection of an unretained head, publishes that slot, sends its reply, and resumes. With no outstanding W slot this pause lasts only for the install itself. |
| `SERVING` | Owner-origin grants resume with A durable plus B' RAM. |

### Replacement B membership

**Decision: B' comes from the installed placement R of every closure member.**
In the lab that is the fixed three `hfs-test0`–`hfs-test2`, so B' is one of the
fixed members. A newly admitted node extends S and may originate writes, but it
is not in R and cannot become B' (or A') until a separate placement transition
(`nr3`) puts it in R for every closure member. The fourth-node rules of the
v1 appendix stay in force: no implicit membership change, and two arbitrary
reachable nodes never form an authorized pair. That placement transition is
specified in [Joint node and replica-set admission](#joint-node-and-replica-set-admission-nr3).

### Joint node and replica-set admission (nr3)

Status: spec section, task `o05` (EM18 of the emergency/membership split, nr3
strand), 2026-12-13, pre-zq3. **Implemented as an unwired controller and
simulator traces only** (EM21, `internal/recovery/placement`; see
[EM21 implementation decisions](#em21-implementation-decisions)); nothing in
the serving path or the daemon starts a placement attempt, and no lab run
exists. The model is EM19, the
record and policy format EM20, the controller and the sims
[M01 and F05](Simulation.md#placement-scenarios-m01-and-f05-em18) EM21. Every
decision below is **decided 2026-12-13 under the owner's delegation; the owner
may override.**

The section covers two separate operator actions: admitting a node D into S,
and moving one replica of one volume V from a current R member X to D. Neither
changes the replication factor, the etcd voter set or the preferred owner, and
neither is ever started automatically. A fourth storage node adds no etcd
voter ([Cluster and ownership](../Cluster-and-ownership.md#cluster-size-and-replica-placement)).
Nothing rebalances replica sets on admission, on demand or on a timer;
preferred-owner demand ([Preferred owner](Preferred-owner.md), the "An
outside-R host W" paragraph) never starts a move, and a move never chooses an owner.

**Step 1: admission into S, with no serving rights.** D is first registered
`pending` (registry identity, exact replication addresses, pinned incarnation;
[Transport](Transport.md)). Pending D holds nothing: no origin, no replica, no
read and no recovery-source role. Admission then extends S to S ∪ {D} for each
closure, as a closure transition with A and B continuous (the **admit
profile**, below). Once installed, D is an ordinary admitted origin: it may
originate writes under the normal rules, and its reads route to A's committed
view. D is not in R, so it is not a replica, not eligible as A' or B', not a
recovery source for any volume, and its empty disk is never counted as
recovered history. Admission never shrinks S; removing a node from S is
retirement, out of scope here.

**Registry state of D during an admit (EM20, review round 1).** The
operator flips D from `pending` to `admitted` in the registry in the same
policy revision that authorizes the ADMIT attempt (policy format 2
`Placement`); the attempt's plan is refused while D is still `pending`. A
registry-admitted D outside S is transport-eligible only: it may exchange the
attempt's `I8` and `I3` messages, and holds no origin, replica, read or
recovery-source right, because those come only from S and R of the activated
authority. If the attempt ends before `I4`, the registry flip is not rolled
back: D stays registry-admitted and outside S, with no rights, until a later
ADMIT attempt installs it or the operator sets it back to `pending` or to
`removed` in a new policy revision. *Decided 2026-12-13 under the owner's
delegation; the owner may override.*

**Step 2: placement move, one volume per transition.** An explicit operator
plan names the closure, V, X and D, and binds the observed installed authority
hash and registry revision. It is refused unless all of these hold:

- D is in the installed S of every closure member and Alive in a verified
  launch; X is in R(V); D is not in R(V).
- X is neither A nor B of the closure. Moving A or B out first needs a
  [kz3 handoff](Preferred-owner.md) or the
  [partner replacement profile](#losing-b-while-a-stays-continuous), each its
  own transition. So A and B stay in R of every member, and the closure keeps
  a valid common pair throughout.
- |R'(V)| = |R(V)|: a move replaces, it never adds a replica.
- No other controller attempt is live for the closure.

**G10 resolved (the task text's G3: one volume versus every closure
member).** Options considered:

1. **One transition moves V's replica for every closure member at once.**
   Rejected: one pause and one pinned catch-up image would cover every
   member, one failed member aborts all of them, and nr3 asks for one replica
   of one volume.
2. **Reserve only V.** Rejected: a volume that ever had a closure reservation
   changes only through closure transitions, closures never split implicitly
   ([Coordination](Coordination.md#closure-reservation-rc02-addendum)), and
   a V-only attempt would race with a promotion of the same closure on a
   different key set.
3. **Chosen: reserve the whole closure, change one volume's R.** The move
   takes the RC10 closure reservation for every member, so it serializes with
   promotion, admission and handoff on one key set. Only R(V) changes, so D
   becomes a replica of V and nothing else.

The eligibility rule of
[Choosing the prospective pair](#choosing-the-prospective-pair-a-b) is
unchanged: D becomes eligible as A' or B' only once it is in R of every
closure member, which takes one move per member, each its own transition. The
in-between states (D in R(V1) but not in R(V2)) are safe because A and B stay
in every R. A closure that grows during the attempt invalidates the
reservation (`D5`) and the attempt ends.

**G9 resolved (the task text's G2: what "old and new group majorities"
means).** The v1 appendix asked for a joint transition "with old and new group
majorities". Options considered:

1. **A majority of R' (two of three) durably holds each slot.** Rejected:
   all-origin protection is not a placement count
   ([All-origin recovery unit and evidence](#all-origin-recovery-unit-and-evidence)).
   A remote slot is protected by W durable plus A RAM; two replicas can both
   lack W's only durable fragment, which is the counterexample of the dz3 model's `AllOriginNegativeMajority`
   configuration ([results](../../spec/tla/AllOrigin-results.md)).
2. **A majority of S'.** Rejected for the same reason, and an empty D would
   count toward it.
3. **Every member of old R and new R durably holds the whole cut.** Rejected:
   it would require an offline or lagging replica X to catch up before it may
   leave, and it still says nothing about outside-origin sources.
4. **Chosen: a conjunction of all required holders of both
   configurations** at the install boundary b (the last published slot when A
   quiesces). No majority of R or S is ever counted.

The conjunction:

1. **Old configuration.** Every slot through b is protected under the old
   authority exactly as before: remote W durable plus A RAM, owner-origin A
   durable plus B RAM. X keeps every replica obligation (delivery cursor,
   offline-replica and retention pins) until the new authority is activated.
2. **New configuration.** D holds a verified current-incarnation durable
   receipt for the catch-up image through b (readiness, below). D's receipt
   adds a holder; it never replaces an origin's durable source or B's RAM.
3. **S and the grant frontier.** S' ⊇ S. The issued-grant frontier is the old
   authority's and is closed by A's quiesce: no grant is issued under the new
   authority until every old slot through b is published or resolved by the
   ordinary slot rules. A placement move never closes an origin, so it never
   needs sealed origin reports.
4. **Outside-origin obligations.** Every origin stream that the selected cut
   references stays bound with its source coverage, pins and unresolved
   results in the new manifest, including streams of origins outside R and of
   X as an origin. X leaves R(V), not S, so its origin rights and its unique
   durable fragments are untouched. This keeps the obligations of
   [Cluster and ownership](../Cluster-and-ownership.md#cluster-size-and-replica-placement).

**G11 resolved (authoritative surface for R).** Options considered:

1. **Static config.** Rejected: it is node-local and loaded at start, so the
   nodes of one closure cannot switch it at one point, and a stale file would
   name a stale R.
2. **Coordination policy.** Rejected: etcd is a pointer, never authority
   ([Owner and authority discovery](#owner-and-authority-discovery-g-06)),
   and a stale read must never install R.
3. **Chosen: the installed normal3 authority** (`NormalVolume.Replicas`). The
   etcd activation only selects *which* authority is activated (`I4`); the
   coordination allocation (policy format 2 and the placement record, EM20)
   authorizes the attempt and never installs R. Static config v2 lists registry
   admission (identity, addresses, `pending`/`admitted`/`removed`), never R.
   Static config v1 and policy format 1 cannot express a fourth replica: a
   node loaded from them refuses admit and placement plans.

**Catch-up image.** D receives (a) a verified [ordered closure
checkpoint](Checkpoints.md#ordered-closure-checkpoint) (HFSNOBJ kind 2) at a
selected cut c0, carrying V's projection and the closure dependency evidence V
references (transaction decisions, claims, foreign homes, unresolved results,
pins, and every origin stream outside R with a covering cut, rule E6), and (b)
the selected suffix of V through b, via the R16 sender into the R15 receiver's
private staging (RC21). The checkpoint and its suffix base are pinned at their
source for the attempt, so retention cannot trim past c0 (RC20). Readiness is:
D's durable receipt, from its current incarnation, covering the checkpoint and
the suffix through b; replay verification against the selected cut hashes; and
the capacity reserve. A new D incarnation voids readiness until re-verified.

**Commit point.** Options considered:

1. **A's local persist of the new authority.** Rejected: activation is the
   controller's etcd transaction `I4`
   ([step list](#transition-step-list-r10),
   [Coordination](Coordination.md#closure-reservation-rc02-addendum)), and
   the crash controller's `D2` and the RC10 supersession rule read etcd's
   activation. A second, local commit point would let A and etcd disagree.
2. **Completion of `I3` at every member of S'.** Rejected for the same reason:
   installed is not activated, and `I3` has no single atomic point.
3. **Chosen: the `I4` activation transaction.** Its unknown outcome is
   reconciled by a linearizable read of `activations/<volume>`, as for every
   trigger. An authority installed by `I3` but not activated grants no right:
   the installed authority is only the one etcd's activation names
   ([G-06](#owner-and-authority-discovery-g-06)).

**Step order.** The placement and admit profiles use the existing step IDs
of the [step list](#transition-step-list-r10); their step sets and codes go
with the new `Trigger` values (below).

| Step | Placement profile (admit profile where it differs) |
| --- | --- |
| `D1`, `D2`, `D5` | Check the plan preconditions, reserve the closure with the new trigger, recheck. No gate (`D3`) and no RAM flush (`D4`): grants continue. |
| (none of `C1`–`C4`, `S1`–`S5`, `L1`, `L2`, `M1`–`M4`) | Nothing closes, no origin report is needed, no slot is reselected and A and B stay. If A's or B's continuity is lost, the attempt ends and the crash path runs. |
| catch-up (new step, EM20/EM21) | Record c0, pin the checkpoint, catch D up to c0 and follow the suffix. Admit profile: nothing. |
| `I6` | A quiesces grants of all origins and reports its issued frontier and head slot. **Point of no return** (below). D has already followed the suffix close to A's head, so the quiesce covers only the last slots. |
| `I7` | An unpublished outside-origin head slot is resolved exactly as in the partner replacement `INSTALLING` row; b is fixed once every old slot is published. |
| readiness (new step) | D's receipt through b. Admit profile: nothing. |
| `I8` | Instances A, B and D: persist the attempt's `TransitionPromise` (RC01). |
| `I1` | Build the successor authority: R'(V) = R(V) − X + D, or S' = S ∪ {D}, with the epochs and terms reserved in `D2`. |
| `I2` | A and B append the transition manifest (kind 18), binding b. |
| `I3` | As in the `PARTNER` scope: A, B and D are required in both profiles; every other reachable node of S' installs as written, and an unreachable one installs through its own restart and discovery path (G-06) when it returns. Requiring every node of S' would let one offline origin hold A quiesced indefinitely, for no safety gain: A refuses every predecessor acceptance once it holds the promise. |
| `I4` | **Commit point:** the etcd activation transaction for every member, `Sequencer` = A unchanged. |
| `I5` | No new frontend domain: re-verify only. |
| `V1` | A opens grants for the new manifest and delivers later slots to D as a replica. |

**Point of no return at `I6`.** Options considered:

1. **(b) A placement-scoped quiesce that the attempt's terminal record lifts.**
   Rejected: it amends the rule that no step after `D3` reopens a gate except
   `V1` of the installing attempt ("Losing after the reservation" in
   [Entry into the transition](#entry-into-the-transition)), and a
   superseding attempt that adopts the gate would race with that reopen.
2. **The first `I8` persist** (round 1). Rejected: between `I6` and `I8` the
   attempt would have to reopen A's gate, which the same rule forbids.
3. **Chosen: `I6`.** From `I6` on, the attempt rolls forward or is superseded,
   and grants reopen only at a `V1`. An operator who wants to stop the move
   after `I6` starts the superseding re-install attempt of the crash table.
   The cost is a longer quiesce if D fails after `I6`; catching D up close to
   A's head before `I6` keeps the normal window short.

**Fence of X.** After `I4`, X's replica-role frames and receipts are refused
by authority mismatch and the role check of the new authority, which is the
fence. X keeps its incarnation, because it is still an origin. No VM stop is
needed: X is neither A nor B and its replica copy never serves a read. X
releases V's replica bytes only by protected release (`8r3`), never before
`I4`.

**Crash points of the move and their safe outcome.** Before `I4` commits, the
activated configuration is the old one; after it, the new one. There is never
a moment with two activated configurations, because the activation is one
etcd transaction whose epoch exceeds the old. A controller crash at any step
resumes by the failpoint table of the [step list](#transition-step-list-r10):
query actual state, never assume rollback.

| Crash point | Safe outcome |
| --- | --- |
| Before `D2` commits | Nothing happened. |
| After `D2`, before `I6` (catch-up, readiness): the attempt is ended | The attempt ends with a terminal controller record. Its reservation stays until a later attempt supersedes it by the RC10 rule; the activated authority never changed, so serving continues. The pin is released. Old configuration. |
| During catch-up: D crashes | D's staging is private; resume from its durable receipt or restart catch-up in D's new incarnation. Old configuration; D has no role. |
| During catch-up: sender or source crashes | Resume from the pinned checkpoint; a lost pin source means restart from a new c0. Old configuration. |
| During catch-up: A or B crashes | The attempt ends and the crash path supersedes it: its predecessor is the activated old authority, so R(V) still holds X, D is not eligible and D's staging is never a recovery source. |
| After `I6`, before `I4` commits (A, B or D crashes; `I8` or `I3` done at some nodes) | Point of no return: the attempt only rolls forward to `I4` or is superseded, and A's `quiesce` gate stays closed until `V1` of whichever attempt installs a manifest. A stays quiesced meanwhile, an availability cost, not a safety one. If D is lost for good, the operator starts a superseding **re-install** attempt (trigger `PLACEMENT`, R and S unchanged, higher epochs from its own reservation) whose `V1` reopens grants under the old placement. The re-install names the stuck placement attempt in `Supersedes`; that makes it the one exception to the live-attempt refusal below and to the superseders listed in "Losing after the reservation", and only for an attempt past its `I6` (decided 2026-12-13 under the owner's delegation, review round 3; the owner may override). It has no D: its `I8` and `I3` cover A and B only. A superseding attempt reads the old activation, so its predecessor is the old authority and A'/B' come from the old R; an authority installed by `I3` but never activated holds no right. The issued-grant frontier is unchanged by the quiesce. |
| `I4` outcome unknown | A linearizable read of `activations/<volume>` decides: naming this attempt means new configuration, otherwise old. |
| After `I4`, before `V1` (A not yet told) | New configuration. `V1` is resent; if A crashed, crash recovery reads the new activation as predecessor: D is in R'(V) with a durable copy through b, X is still in S with its bytes pinned. |
| After `I4`, before X's release | New configuration. X's pins hold its copy until protected release. |

The same table holds for the admit profile with no catch-up or readiness step:
before `I4` D is registry-admitted but outside S and holds no right beyond
transport eligibility for the attempt's own `I8` and `I3` exchanges and a
promise floor; after it D is in S. (Amended by EM20, review round 1: D must
be registry-admitted before `D2` because it takes part in `I8` over
transport, and a pending node's frames are refused. Decided 2026-12-13 under
the owner's delegation; the owner may override.)

**F05 races.** At most one live controller attempt per closure. A crash path
(`SEQUENCER`, `COLD`) or a `PARTNER` attempt takes priority over a placement or
admit attempt: before `I6` the placement attempt ends; from `I6` on the other
attempt supersedes it. Either way the other attempt reserves the closure in its
own `D2`, so its epochs and terms, and so its promises, exceed the placement
attempt's (`E = 1 +` the largest epoch over every superseded reservation,
[Coordination](Coordination.md#closure-reservation-rc02-addendum) "Reserved
history"); it adopts A's `quiesce` gate, and only its own `V1` reopens grants
("Losing after the reservation" in [Entry into the transition](#entry-into-the-transition)). Preconditions are
then rechecked against the newly activated authority. A plan naming D before
D is in S, naming X equal to A or B, naming a volume whose R changed, or
arriving while another attempt is live is refused, never merged into one
transition (except the re-install that supersedes a placement attempt stuck
after `I6`, see the crash table). A kz3 handoff to D is refused until D is in R of every member.

**Trigger values.** The RC10 attempt record's `Trigger` (today 1 sequencer,
2 partner, 3 cold) gains two values, `PLACEMENT` and `ADMIT`, in EM20, together
with their step sets and the codes of the catch-up and readiness steps. Both
take the closure reservation, as every trigger does: `PARTNER` runs `D2` "As
written" in [RC02b](#partner-trigger-step-scoping-rc02b); the refusal of
`Trigger` 2 in Coordination's RC10 decisions records the code state before
RC02b. The `I6`, `I7` and `I8` rows of the step list say "`PARTNER` only"
today; EM20 widens them to `PLACEMENT` and `ADMIT` (for `I8`, instances A, B
and D), so the profile does not contradict the rule that a step outside its
trigger's set fails closed.

**EM20 assignment** (task `q05`, 2026-12-13; decided under the owner's
delegation, the owner may override). `PLACEMENT` = 4 and `ADMIT` = 5
(`coord.TriggerPlacement`, `coord.TriggerAdmit`); the reservation code
refused both until EM21 and accepts them since. The catch-up step is `P1`,
code 107, `placement.catchup`, and the readiness step `P2`, code 108,
`placement.readiness` (the free codes after `I10`; codes need not follow
table order, as for `I6`–`I10`). Step sets, in table order: `PLACEMENT` move
runs `D1`, `D2`, `D5`, `P1`, `I6`, `I7`, `P2`, `I8`, `I1`, `I2`, `I3`, `I4`,
`I5`, `V1`; `ADMIT` and a `PLACEMENT` re-install run the same without `P1`
and `P2`. `I2` appends the placement manifest kind 28 instead of kind 18, and
`P2` completes on D's kind-29 readiness record
([Normal format](Normal-format.md#placement-transition-kinds-28-and-29-em20-addendum)).
The authorizing coordination allocation is policy format 2's `Placement`
([Coordination](Coordination.md#policy-format-2-em20-addendum)).

Not covered here: changing the replication factor, removing a node from S,
moving A or B directly, and emergency-mode moves (refused while an emergency
policy or `loss_hold` names a member).

#### EM21 implementation decisions

Status: implemented, task `r05` (EM21), 2026-12-13, pre-zq3:
`internal/recovery/placement` (plan check, successor, controller actions,
participant side, catch-up helpers), the `PLACEMENT` and `ADMIT` step sets in
`internal/recovery/transition`, and the reservation accepting triggers 4 and
5. Unwired: no daemon, `fsservice` or `normalnode` code calls it, and policy
format 2 is still not read from coordination. Every decision below is
**decided 2026-12-13 under the owner's delegation; the owner may override.**

- **Reuse.** An attempt runs on the RC09 controller and step store with the
  step set of its trigger; `placement.Actions` supplies `DISCOVERED`,
  `INSTALLING` and `SERVING`, and the phases the profile never runs refuse.
  `I3` verifies the kind-28 graph and then calls `transition.InstallLocal`.
- **Plan refusal.** `placement.Check` refuses before anything is written:
  wrong closure, stale authority hash or registry revision, an emergency
  policy, another live attempt, X = A or B, X not in R(V), D in R(V), D
  registry-pending, D outside S (move) or inside S (admit), D or the pair
  unreachable. A re-install is admitted only against exactly one live
  `PLACEMENT` or `ADMIT` attempt past its `I6` (review round 1: an `ADMIT`
  attempt stuck there holds A's gate closed the same way, so the re-install
  covers both; S stays unchanged and the admission is started again). An
  attempt of any other trigger is never superseded by a re-install. `D1` and
  `D5` repeat the check; a plan that no longer passes (for example a moved
  registry revision) ends the attempt as superseded, and no later step
  reserves, quiesces, installs or activates.
- **Reservation.** `D2` supersedes a reserving attempt only if the plan names
  it, its activation is the current one, or the controller's own store shows
  it ended; otherwise the attempt ends at `D2`. Any later step ends the
  attempt as soon as the reservation names another attempt, including after
  `I4`: a completed `I4` whose activation a superseding attempt has replaced
  stays valid evidence, and the next step ends the attempt.
- **Before `I6`.** `P1` and `I6` end the attempt when A or B is not
  reachable in its installed launch, so the crash path or `PARTNER` goes
  first. From A's `I6` answer on the attempt only rolls forward or is
  superseded.
- **Staging view.** The R15 receiver opens only at a member of R(V). D
  therefore opens its catch-up receiver under `placement.StagingView`: the
  predecessor with D added to R(V). The view is private to D, never installed
  in an authorizer, never activated, and hashes differently from the
  predecessor, so D's staged bytes grant nothing and D is no recovery source
  before `I4`. Open point: the receiver verifies the pinned checkpoint and
  its `BASELINE_REQUIRED` policy against its own configured authority, so
  under a staging view both must be issued for that view; a receiver mode
  that stages outside R(V) while verifying against the predecessor is not
  implemented (the receiver is outside EM21's files).
- **Readiness.** `P1` completes on D's receipt (pinned checkpoint installed,
  copies flushed). `P2` is answered by D's current incarnation from durable
  state, so a D restart before `P2` is re-verified by `P2` itself.
  `placement.Ready` (review round 1) compares, for every stream cut it is
  given, D's durable head with the cut: the copy is `OK`, ends exactly at
  `Through`, and the last frame's reference, read from D's own latest durable
  checkpoint frame (`placement.ReceiverCopy.Head`), equals the cut's `Last`.
  A cut without `Last`, a copy that ends before or past the cut, or a
  checkpoint behind the copy is not ready. `Replay` is the SHA-256 of those
  compared cuts. Limits, stated plainly: frames below the head are not read
  again at `P2` (the receiver verified each at ingest; it exposes no reader
  for a copy), and the per-stream cuts are not part of the controller's `P2`
  request, which carries the slot boundary only. Whoever wires D must derive
  them from the holders' streams at the boundary; the controller checks the
  record's attempt, volume, predecessor, boundary cut and reserve, and does
  not recompute `Replay`. After `P2`
  a new D incarnation voids the readiness: `I8`, `I2`, `I3` and `I4` hold in
  `WAITING(readiness-voided)`, and the way out is a re-install (then a fresh
  move).
- **Promise.** The placement promise carries the reserved epoch and term and,
  as `Exclusions`, the selected certificates of the boundary cut (nothing is
  excluded: no node is closed). `I8` and `I3` are required at A, B and D
  (A and B for a re-install); `I3` is also offered, best effort, to every
  other reachable node of S'.
- **Manifest.** `Frontend` is `transition.FrontendFor(attempt)`; `Reservation`
  is the SHA-256 of the canonical attempt record. Kind 28 names no origin
  stream: C's stream stays bound through the pinned closure checkpoint that
  D's readiness record names.
- **Gate.** `placement.Gate` is A's quiesce gate: `I6` closes it for an
  attempt at its reserved epoch, a higher epoch adopts it, and only the
  holder's `V1` reopens it. It is in memory only; a wiring must persist it
  across a restart of A.
- **Fence of X.** X is no `I8` instance and holds no promise of the attempt.
  After `I4` it is fenced by what the others refuse: A, B and D cannot
  install the predecessor again (promise floor), and a receiver under the
  successor refuses X's predecessor stream by authority mismatch.

### Returning former A or B

A former A or B always boots `RECOVERING` in a new launch, with workloads and
publication inhibited. Its old launch stays revoked. Before it holds any role,
each frame of its old local streams is classified against the **installed
successor manifest**:

| Class | Condition | Treatment |
| --- | --- | --- |
| `REQUIRED_SOURCE` | The successor manifest references the frame as a durable source (for example an adopted durable COMMIT), or a retained obligation still needs it (offline replica, checkpoint, transaction, result or snapshot pin). | Keep it in place and pinned. The stream continues under the new launch ([G-04 route](#old-journal-stream-continuation-and-torn-tails-g-04-stream-route)). Release only through the protected release rules (8r3). |
| `COVERED` | Byte-identical to a selected fragment that a verified durable source elsewhere already holds. | Keep it; it may serve as a further source. Release only through protected release. |
| `DIVERGENT_SUFFIX` | No durable choice that the successor adopted: candidate, PREPARED or staged frames whose grants the successor resolved NO_EFFECT by durable DECLINE or sealed closed absence; a torn final frame n **only if it passes the [G-04 test](#old-journal-stream-continuation-and-torn-tails-g-04-stream-route)**, run against the sealed survey's acceptance evidence: every retained durable-prefix assertion for that stream (CHOICE and RESULT `DurableThrough`, `Durable.Through`, `NormalFrontier.Durable`, `NormalRecovery` sources, barrier or frontier `SourceCoverage.Through`) is below n; and the node's own derived state past the selected cut (applied tree, published view). | Preserve read-only with original identities in an evidence tree (the RC15 generalization of `torn-evidence`), never replay it, never concatenate it into the successor stream. |
| `CONFLICT` | Durable COMMIT, DECLINE, grant or same-key bytes that contradict the successor manifest, for example a durable COMMIT where the successor proved closed absence; or a missing or partial frame n where any retained durable-prefix assertion for that stream is n or more (bytes asserted durable are missing: corruption, not a torn write, per G-04); or a missing or bad frame before a later frame. | The existing contradictory-evidence rule applies: preserve both copies and quarantine the affected closure. The selected history is never rewritten automatically. |

After classification, the node catches up from current authority (R15
receiver, R16 sender, or a pinned checkpoint plus suffix) and installs the
current configuration in its new incarnation. Only then is it a passive
eligible replica, or B' under the pair rules above.

### No automatic failback

A returning former A never reclaims A by itself. It can become A again only
through [`kz3` demand handoff](Preferred-owner.md): it must be an eligible
placement host, win the demand evaluation, and wait out the minimum tenure of
the current A and the cooldown after the last transfer attempt. That is a full
cooperative transition, not a resumption. A takeover attempt that names the
former A as A' only because it was the former owner is refused.

### Restated scenarios

| ID | Restated fault | Required result | Model evidence |
| --- | --- | --- | --- |
| R01 | Kill A after its durable owner-origin append and B's RAM acceptance, before B persists. Variant: kill A while remote W's durable fragment is held only in A's RAM view. | Owner-origin: A's intact disk (read by a recovery-only reporter after exclusion) and B's sealed RAM tail are both sources; the tail is persisted durably on A'/B' during `MATERIALIZING`. Remote W: the source is W's disk via W's sealed report, never B's partner RAM. W may be B's node itself (in the existing seeds op 1's origin is B, `AllOrigin.tla:17`); then B's node supplies W's durable stream, not a partner tail. Acknowledged operations survive. | W variant: existing `AllOriginRecovery*` seeds (`OwnerOrigin = FALSE`, `LossNode = "A"`, `Transition = "crash"`). Owner-origin variant: new RC06 cfg `AllOriginRecoveryOwnerOrigin`. |
| R04 | Choose lagging C as A' (by allocation preference). | All workload I/O on C stays gated until the complete selected graph is fetched from the survey sources and durable on C and a distinct B', and C has applied it. | Existing seeds model the pair {B, C} unordered (`AllOrigin.tla:572`); new RC06 cfg `AllOriginPairChoice` plus negative `AllOriginNegativeLaggingServe`. |
| R06 | Fail one VM while three closures have different A. | Per closure: lost A takes the crash path; lost B takes the partner replacement profile: owner-origin is gated, and if the head slot was an owner-origin slot B had not retained, every later slot of that closure is gated until B' retains it ([head-slot rule](#losing-b-while-a-stays-continuous)); lost C only keeps its delivery obligations. No unrelated stall beyond declared whole-VM collateral. | Composition of the per-role cfgs: `AllOriginRecovery*`; for lost B, existing `AllOriginOwner` and `AllOriginWitnessLate` (`OwnerOrigin = TRUE`, `LossNode = "B"`, `Transition = "none"`) as partial evidence plus new RC06 `AllOriginPartnerReplace` with an unretained head slot; existing `AllOriginRestart` for a replica-only restart. No multi-closure cfg. |
| R07 | Return the former A with a divergent uncommitted suffix after activation. | `RECOVERING`, per-frame classification above, divergent suffix preserved, catch-up from current authority, no failback except `kz3`. | New RC06 cfg `AllOriginReturn` plus negative `AllOriginNegativeFailback`. |

### RC14 promotion decisions

Status: task `vz4` (RC14 of the recovery split), 2026-12-12, pre-zq3.
`internal/recovery/promotion` implements the pair choice (`Choose`), the R01
owner-origin tail plan (`PlanTail`, `TailPersisted`), the R04 fetch plan and
serving gate (`PlanFetch`, `Serve`) and the B-loss gate and R06 mapping
(`ClassifyHead`, `PartnerGate`, `Assess`) as pure functions; the sims are in
[Simulation](Simulation.md#promotion-scenarios-r01-r04-r06-rc14). Nothing is
wired to the controller's participants or the serving path (W1). Each item
below is **decided 2026-12-12 under the owner's delegation; the owner may
override.**

- **Coverage across volumes.** "Longest verified durable coverage, compared
  per volume" is compared lexicographically over the closure's member volumes
  in ascending volume UUID order (selected serials per volume), never summed.
  Dominance alone is not a total order, and a sum would trade one volume's
  backlog for another's.
- **Answers.** Two status answers for one node (different launches) make the
  node ineligible for this attempt. A down node gives no answer.
- **Returning nodes.** A candidate marked returning (a former A or B in a
  recovery-only launch) is eligible only once its per-frame classification
  is complete (RC15). The replaced node and the predecessor's A are B' only.
  `FormerA` is an input: whether a `COLD` attempt passes it is RC16's
  decision; with it set the former A is B' only.
- **Preference.** A preferred A' that is unknown, outside some member's R,
  the replaced node, the former A or otherwise ineligible holds
  `NEEDS_OPERATOR(preference-refused)` and is never substituted. An eligible
  preferred A' without a distinct B' is `WAITING(partner-unavailable)`.
- **M1 ranking.** `Pair.Candidates` is exactly `[A', B']`, so RC12's `M1`
  cannot fall through to a third node; a node that turns ineligible at `M1`
  leaves `M1` in `WAITING(pair-unavailable)` and the next attempt chooses
  again.
- **PARTNER.** A' is the continuous A in the launch named by the predecessor;
  only B' is ranked, excluding A's node and every revoked old-B launch (a new,
  classified launch of the old B's node is eligible). If A does not answer in
  that launch, `Choose` holds `NEEDS_OPERATOR(sequencer-discontinuous)` and
  never picks another A'; the caller abandons the profile for the crash path,
  as the `SURVEYING` row requires.
- **Owner-origin tail (R01).** B's sealed RAM tail is the A-stream frames
  B's acceptances name (target and dependencies) plus B's own acceptance
  frames, which exist only in B's RAM. The plan is the union of A's intact
  disk and that tail; identical copies are one frame. A tail frame of
  another creator (a remote W's operation), an acceptance B did not create,
  or a non-A frame on A's disk is `QUARANTINED(tail-foreign)`; differing
  bytes at one position are `QUARANTINED(tail-conflict)`. An unsealed or
  discontinuous tail is not a source and causes no hold: the disk frames are
  planned and missing RAM is never evidence of absence. `MATERIALIZING`
  persists the tail when the read-back durable receipts of exactly A' and B'
  each list every planned frame (`TailPersisted`).
- **Fetch plan (R04).** A target holds only `delivery.Derive`'s verified
  discharged prefix of each stream (`CURRENT`, `BEHIND`, `HOLE`); `UNKNOWN`,
  `LOST` and `UNAVAILABLE` hold nothing, and `CONFLICT` is
  `QUARANTINED(fetch-conflict)`. It fetches the rest, through the graph's
  last frame of that stream, from one survey source that preserved it: the
  creator when it did, else the smallest other holder node, never itself.
  No such source is `WAITING(fetch-source)`. Its own streams are not
  fetched.
- **Serving gate (R04).** Workload I/O on A' opens only when, in this order,
  the pair is distinct, the graph is not empty, A''s receipt (its exact
  launch) lists the whole graph, B' is RecoveryReady, B''s receipt lists the
  whole graph, and A''s own local apply position reaches the cut's last
  serial. The receipt's `Applied` field stays non-evidence; the apply
  position is A''s own state, which gates only A' itself.
- **Head slot.** A durable DECLINE that B did not accept is unretained like
  no choice at all (A appends it, then waits for B' to retain it). A DECLINE
  that B accepted is retained: A selects `NO_EFFECT` with M's retained
  DECLINE.
- **Partner gate.** The gate never times out. `Install` refuses the revoked
  launch and a zero launch, refuses a B' that does not retain an unretained
  head, is a no-op for the same B' again, and refuses a different second B'
  (a later loss of B' is a new `LoseB`). Only the installed B''s partner
  receipts count; the old launch's never do.
- **R06 mapping.** Each closure maps the lost node from its own roles only:
  A gives the `SEQUENCER` crash path, B the `PARTNER` profile, another member
  of R kept delivery obligations and no transition, a node outside R nothing
  (its origin role restarts under `7r3`).

### RC15 returning-owner implementation decisions

Status: task `wz4` (RC15), 2026-12-12, pre-zq3. `internal/recovery/rejoin`
implements the returning former A or B (`Begin`, `Classify`, `Preserve`,
`CatchUp`, `HistoryBinding`, `Eligible`, `AdmitPair`, `CheckPair`);
`segment.ReadOriginLocal` and `segment.QuarantineOriginSuffix`
(`origin_source_quarantine.go`) generalize the torn-evidence release; the sim
is R07 in [Simulation](Simulation.md#returning-former-owner-scenario-r07-rc15).
Nothing is wired into the daemon or serving. Each item below is **decided
2026-12-12 under the owner's delegation; the owner may override.**

- **Entry.** A rejoin needs a new launch of the same node and an installed
  successor authority that names neither the old nor the new launch as A or
  B. A node the current authority still names is a `7r3` restart, not a
  rejoin.
- **Precedence per frame.** A contradiction is `CONFLICT` first. Then a frame
  the manifest references (an adopted choice included) or a retained
  obligation pins, or one inside a manifest source prefix held by the
  returning node's own old launch, is `REQUIRED_SOURCE`. Then a frame
  byte-identical to a verified durable copy elsewhere is `COVERED`. Otherwise
  the frame's grant decides. "Held by its own old launch" is implemented as
  a source whose holder is the stream's origin node (any launch of it): the
  classified streams are the returning node's own origin streams, so the two
  agree; a launch-exact check waits for wiring (W1; still deferred after
  W1's first slice, `zz4`: `internal/recovery/rejoin` has no caller in a
  running node, and on the serve path an installed authority is never
  replaced, so no returning node reaches classification). `COVERED` takes the
  caller's verified held copies as given: the caller must list only copies of
  selected fragments (a held frame of an unselected grant would otherwise be
  kept as `COVERED` instead of `DIVERGENT_SUFFIX`).
- **Evidence of an adopted DECLINE is kept.** Frames bound to a grant whose
  slot the cut resolved by an adopted durable choice, COMMIT **or DECLINE**
  (the grant itself, PREPARED/CHOICE/RESULT acceptances, the fixed NO_EFFECT
  result, a matching selection), are consistent evidence of the adopted
  history and stay `REQUIRED_SOURCE`. Only a slot resolved NO_EFFECT by sealed
  closed absence (no durable choice: boundary class `staged`), or a grant the
  successor never selected, makes its bound frames `DIVERGENT_SUFFIX`. This
  narrows the table's "by durable DECLINE" case to frames outside the adopted
  DECLINE's evidence chain.
- **Grants past the cut.** A grant frame for a serial the cut does not
  contain (A durably appended it but the survey never saw it issued) is
  `DIVERGENT_SUFFIX`; another grant at a selected serial is `CONFLICT`. A
  durable COMMIT whose grant the cut did not adopt is `CONFLICT`.
- **Unbound frames** (open, frontier, barrier, recovery, close, lifetime
  frames) stay `REQUIRED_SOURCE` before the first divergent frame and join the
  suffix after it.
- **The divergent frames must be a suffix.** `discover` requires a contiguous
  stream, so a divergent frame followed by a kept frame cannot leave without
  a hole; it becomes `CONFLICT` and the closure quarantines.
- **Evidence tree and order.** Divergent frames move unchanged to
  `origin-v3/divergent-evidence/<mirror of OriginDirectory>/s<sequence20>.<sha256-hex>.frame`
  (a torn final frame: `.partial`), a sibling of `torn-evidence` with the same
  private-directory rules. The request must name the exact refs of the whole
  verified suffix (and the exact torn evidence); a frame inside a sealed
  instance or below the retained first frame is refused. Files move highest
  sequence first, each rename followed by an fsync of the evidence directory
  and then the stream directory, so a crash at any point leaves a contiguous
  prefix; a retry verifies whichever copy exists and completes. The stream
  then reopens and continues at the first divergent sequence under the new
  launch (its first frames in the sim are the R15 receiver's checkpoints).
- **Catch-up binding.** The predecessor history (the selected cut's origin
  streams and the node's own continued old stream) keeps its stream
  identities, which name the predecessor epoch and configuration; per the
  G-04 route only the frame creator launch changes. It is caught up under the
  predecessor authority, and that binding comes from current authority:
  `HistoryBinding` accepts it only if it hashes to a predecessor the installed
  successor manifest names, names the old launch in its former role, and
  binds each successor volume's history (same volume and generation) at a
  lower epoch. The R15 receiver refuses a stream of another epoch or
  configuration, so it cannot import that history under the successor
  binding as written. **Limitation:** catch-up of successor-configuration
  streams and of writes after activation, and installing the successor
  configuration in the new incarnation, are not implemented or exercised (in
  the sim the successor writes nothing after activation). The follow-up is
  W1 (post-zq3 wiring), which owns the successor's post-activation streams;
  until then the returning node reaches `REPLICA` only for the predecessor
  history. W1's first slice (`zz4`, 2026-12-17) keeps this deferred: no
  successor writes after activation on the serve path (every REQUEST is
  refused, G-09) and the transition install is not routed through
  `Replication.Install` yet ([Replication-protocol.md "W1 wiring"](Replication-protocol.md#w1-wiring-first-slice)).
- **Derived state past the selected cut** (applied tree, published view),
  which the `DIVERGENT_SUFFIX` row also names, is not handled by
  `internal/recovery/rejoin`: the package classifies journal streams only.
  Discarding or preserving the derived state belongs to W1 (serving-path
  wiring); until then a returning node never serves, so none of it is visible.
- **State is RAM only.** Every disk step is idempotent, so a crash restarts
  the rejoin in another launch. A plan with a `CONFLICT` moves nothing.
- **No failback.** `Eligible(RoleSequencer)`, `AdmitPair` naming the
  returning node as A' and `CheckPair` with a replaced former owner as A' all
  return `ErrNoFailback`; B' (and passive replica) needs a completed catch-up.
  `kz3` is not implemented, so no path in this package grants A.

## Full-cluster restart, evidence report and accept-loss (RC04, gr3)

Status: specification addendum, task `gz4` (RC04 of the recovery split),
2026-12-12. **Partly implemented:** the full-restart survey, exclusion
routes and evidence report by RC16 (`xz4`, see
[RC16 implementation decisions](#rc16-implementation-decisions)); accept-loss
by RC17 (`yz4`, see [RC17 implementation decisions](#rc17-implementation-decisions)),
in simulation only. It closes planning gaps 13–17 for `gr3` and
gives RC16 (full restart, sim R09) and RC17 (accept-loss, sim R08) their
contracts. Every decision below is marked **Decided 2026-12-12 under the
owner's delegation; the owner may override.** It changes no v1/E2 golden, no
normal 3.0 or 3.1 byte, no serving-path code and no admin1.0 behavior. The one
new record kind is specified in
[Normal-format](Normal-format.md#loss-recovery-record-rc04-addendum). It does
not widen the [native fence policy](#approved-isolated-fence-policy-native-vm-stop-v1)
or grant any lab, VM or loss-selection permission.

### Full-cluster restart (gr3)

*Decided 2026-12-12 under the owner's delegation; the owner may override.*

A cold boot of every node is the all-origin transition above, entered with
every closure's predecessor launches unknown. There is no separate restart
algorithm.

1. Every node boots `RECOVERING` with workload gates closed. It loads its
   identity, keys, promise store (RC01/RC07), control root and journals before
   it accepts any recovery traffic. A node never asserts `ServingReady` from
   its own disk.
2. Per closure, the cluster runs `DISCOVERED` → `CLOSING` → `SURVEYING` against
   **every** predecessor authority it can reach, including authorities older
   than the last one a node remembers. The survey waits for a sealed report or
   a verified equivalent from every member of every predecessor S, including
   origins outside R ([Recovery](../Recovery.md#failure-policy)).
3. Each predecessor launch needs positive exclusion by one of the
   [cold-reboot routes](#exclusion-after-a-cold-reboot) below. A launch that
   has none counts as unexcluded and blocks the closure.
4. When the survey is complete and every launch is excluded, selection runs
   through the ordinary rules (RC11). The transition then finishes
   `MATERIALIZING` → `INSTALLING` → `SERVING` automatically. Complete history
   needs no operator approval.
5. When any of the predecessor reports, equivalents, exclusions or required
   bytes is missing, the closure stays `BLOCKED` with the
   [evidence report](#manual-recovery-evidence-report) below. It leaves
   `BLOCKED` only by gaining evidence (the closure resumes at step 2), by an
   external baseline restore through `or3`, or by an approved
   [accept-loss](#accept-loss-command).

**Order independence.** The selected cut is a pure function of the final
verified evidence set. Node arrival order, the first two nodes up, the largest
epoch or sequence and report arrival time never select. Selection cannot start
before the survey is complete, so a report that arrives late cannot change a
selected cut. A node that returns after its report was replaced by a verified
equivalent is a returning former member (RC03/RC15), not a survey input.

Options considered: (1) a fast path that serves from the first two nodes with
matching tails. Rejected: the [all-node reboot](#all-node-reboot-and-exceptional-recovery)
rules forbid it, and an outside-R
origin can hold the only durable fragment. (2) Let operators mark a node
"rebooted" as exclusion. Rejected: a reported reboot is not proof. (3)
**Chosen:** the ordinary transition, with explicit cold-reboot exclusion routes
and a blocked state that carries an evidence report.

### Exclusion after a cold reboot

*Decided 2026-12-12 under the owner's delegation; the owner may override.*

A node's own claim ("I rebooted", "I shut down cleanly", an audit line or a
new incarnation UUID) is never exclusion of its earlier launch. Exactly these
routes exclude a predecessor launch L after a cold reboot:

| Route | Evidence | Scope |
| --- | --- | --- |
| `host-boot-succession` | The fence broker's durable launch guard records the host boot ID with every guarded VM launch. L's VM launch carries a host boot ID that differs from the current host boot ID, the guard registry is continuous (never restored from a copy) and the guarded launcher is the only launch path. A host reboot ends every guest of the earlier host boot. | Enrolled `hfs-test0`–`hfs-test2` only, the existing allowlist. |
| `guard-recorded-stop` | The same guard records that L's exact VM launch ended, observed by the broker's own supervisor, before any later launch of that guest was granted. | Same allowlist. |
| `native-vm-stop-v1` | The approved [fence](#approved-isolated-fence-policy-native-vm-stop-v1) stops a launch that is still running. | Same allowlist. |
| `lifetime-exclusion` | The four facts of [Positive exclusion](#positive-exclusion-excluding), when the guest kept running and only the daemon restarted. A changed guest boot identity satisfies fact 2 only together with facts 1, 3 and 4. | Any admitted node whose non-local client domains are covered (fact 3). |

The broker's guard registry is a durable root on f3. Its loss, a restore from
an older copy, the f2 replication sink, an unknown host boot ID or a guest
outside the allowlist gives no route. The launch then stays unexcluded and the
closure stays `BLOCKED` with `exclusion-unproven`. Accept-loss cannot approve
that away: a loss generation still needs positive exclusion of every former
serving domain ([all-node reboot](#all-node-reboot-and-exceptional-recovery)).
Recording the host boot ID in the guard is broker work for `lv3`. It adds no
stop, power or reset action.

**Simulation broker.** RC16 and RC17 run against a sim-only broker in
`simtest` that enrolls **every** sim node, including an outside-R origin W.
It implements `host-boot-succession` and `guard-recorded-stop` over a sim host
boot ID and a sim launch guard. That enrollment exists only inside the
simulator: it does not widen the lab allowlist. A lab run (W4) with a node
outside `hfs-test0`–`hfs-test2` stays `BLOCKED` with `exclusion-unproven`
unless the owner enrolls that node by a separate decision.

**Owner attention.** `host-boot-succession` and `guard-recorded-stop` are new
exclusion **evidence** routes. [Recovery](../Recovery.md#bootstrap-checkpoints-and-safe-publication)
says additional fence targets or mechanisms need a separate user decision.
These add no target and no stop action, only new evidence recorded by the
existing broker. They are decided here under delegation, and the owner may
override them independently of the rest of this addendum.

### Manual recovery evidence report

*Decided 2026-12-12 under the owner's delegation; the owner may override.*

The report is an **observation**, not authority. Building, reading or
approving it changes nothing. Its digest is what an accept-loss plan binds.
It covers every field `Recovery.md` (Evidence) and the v1 all-node reboot
section list.

**Encoding.** Canonical JSON, schema `homelabfs.recovery-evidence/1`: UTF-8,
object keys sorted bytewise, no insignificant whitespace, no duplicate keys,
no floats. Unsigned 64-bit values are decimal strings. UUIDs are lowercase
hyphenated. Hashes are lowercase hex. A `NormalRef` is an object with `stream`
(all `OriginStream` fields), `sequence`, `creator` (`node`, `incarnation`),
`kind` and `sha256`. An unknown value is JSON `null`, never zero or empty.
Arrays are sorted by the key named below. Maximum size is 4 MiB. Its SHA-256
over the exact canonical bytes is the report digest. The Go type and codec
belong to RC16 (`internal/admin/evidence_codec.go`); how it is served belongs
to W2.

| Field | Content |
| --- | --- |
| `schema` | `"homelabfs.recovery-evidence/1"`. |
| `cluster`, `closure` | UUIDs. |
| `observer` | Launch that built the report. |
| `observed_at` | RFC 3339 UTC. Diagnostic only; never ordering or freshness. |
| `state`, `wait_reason` | `RECOVERING` or `BLOCKED`; one of `missing-report`, `missing-source`, `exclusion-unproven`, `uncertain-result`, `contradiction`, `missing-dependency`, `emergency-active`, `registry-rollback`. |
| `authorities` | Every predecessor authority: hash, `recovery_generation`, `registry_revision`, `admitted` S, volumes with `epoch` and `replicas` R, `sequencer`, `owner_partner`. Sorted by hash. |
| `promise` | Highest known transition promise (registry revision, epoch, term, transition), or `null`. |
| `issued` | Per sequencer launch, `issued_through` and whether its grant ledger is continuous; `null` when unknown. |
| `selected` | Per volume, the known selected cut (`serial`, certificate ref) and visible/installed/checkpoint cuts, each `null` when unknown. |
| `origins` | One entry per member of every predecessor S: `launch`, `in_replicas`, `report` (`COMPLETE`, `SEALED_EMPTY`, `EQUIVALENT`, `MISSING`, `UNKNOWN`), the report or equivalent ref, `lost_ram`. Sorted by launch. |
| `sources` | Per origin stream and holder: durable `through`, last ref, verified flag. Sorted by stream, then holder. |
| `exclusions` | Per predecessor launch: `route` (one of the four above or `none`), attestation hash or `null`, `cache_domains_covered`. Sorted by launch. |
| `slots` | Every missing or uncertain slot: ordered slot, grant ref or `null`, `class` (one of the six boundary classes or `unknown`), known choice, result state (`PENDING`, `INDETERMINATE`, `TERMINAL`), request identity when known. Sorted by serial. |
| `unknown_outcomes` | `true` whenever any slot or frontier is unknown. Request lists are never claimed exhaustive. |
| `contradictions` | Pairs of conflicting refs, preserved. |
| `dependencies` | Missing transaction, home, anchor, payload-base or result refs. |
| `pins` | Retained snapshots, checkpoints, backup, offline-replica and transfer pins (RC05 categories). |
| `usable` | Verified checkpoints and complete sources that a recovery could start from. |
| `choices` | Ordered list of offered actions: `WAIT` (names the missing evidence), `RECOVER_SOURCE` (names a launch or holder), `RESTORE_BASELINE` (names an artifact, `or3`), `ACCEPT_LOSS` (per volume cut, the excluded stream suffixes, count of known excluded slots, `unknown_outcomes`). `ACCEPT_LOSS` appears only when every precondition of accept-loss except approval holds. |

### Accept-loss command

*Decided 2026-12-12 under the owner's delegation; the owner may override.*
This amends [Administration](Administration.md#explicit-test-fault): the
test-fault surface still exposes no loss hook. Accept-loss is a separate,
recovery-level operation with its own plan and approval.

**Command names.** The future `hfsctl recovery` client (alongside
`hfsctl emergency`) talks to the local admin socket. None of these is installed
yet.

| Command | Admin operation | Level | Effect |
| --- | --- | --- | --- |
| `hfsctl recovery evidence --closure UUID --out FILE` | `recovery-evidence` | Read | Writes the current canonical report. No effect. |
| `hfsctl recovery preview accept-loss --closure UUID --evidence FILE --cut MANIFEST --out PLAN` | `loss-preview` | Read | Writes immutable canonical plan bytes and their digest. No effect. |
| `hfsctl recovery approve --plan PLAN --confirm TEXT --out APPROVAL` | `loss-approve` | Recovery | Writes an approval token after checking the confirmation text. No effect on history. |
| `hfsctl recovery accept-loss --plan PLAN --approval APPROVAL` | `accept-loss` | Recovery | The destructive step: runs the plan. |
| `hfsctl recovery status --transition UUID`, `resume --transition UUID` | `loss-status`, `loss-resume` | Read, Recovery | Report or resume the same attempt. Resume never enlarges it. |

**Plan.** Canonical JSON `homelabfs.loss-plan/1` with the evidence digest,
cluster, closure, a fresh transition UUID, the expected coordination registry
revision of the closure reservation and the expected policy revision, the
observed emergency-registry state
(must show no emergency intent or active generation for any member), the
predecessor authority hashes, the per-volume loss cut, the baselines (RC05
closure checkpoint digests), the excluded stream suffixes, the known
uncertain grants, every holder and stream to preserve, every former launch
with its exclusion route, the prospective A and B launches, and
`observed_max_serial`: the largest identity-namespace serial found in the
surveyed storage evidence (promise stores, transition manifests, kind-19
records), `0` if none. The namespace itself is allocated at `L2`.

**Approval token.** Canonical JSON `homelabfs.loss-approval/1`: `action`
(exactly `"accept-loss"`), `plan_sha256`, `closure`, `transition`,
`expected_registry_revision`, `evidence_sha256`, `acknowledged`
(`excluded_slots` count, `unknown_outcomes: true`, `excluded_suffixes` count),
the kernel-observed approver peer (UID, GID, PID), and a fresh nonce. The
approval digest is the SHA-256 of these bytes. `--confirm` must equal
`accept-loss <closure-uuid> <first 16 hex of plan_sha256>`. A generic `--yes`,
`--approved-run`, an emergency approval or a normal-mode approval never
substitutes. An approval binds one plan. Any change of cut, holders,
exclusions, prospective pair or registry revision needs a new plan and a new
approval. The admin socket authenticates peers by kernel credentials only; the
token is not a credential and grants nothing alone.

**Audit.** These operations use the existing admin audit outcomes
([Administration](Administration.md#bounded-protocol-and-audit),
`internal/admin/server.go`): `denied`, `requested`, `applied`, `rejected`.
There is no `uncertain` event.

- A Control- or Recovery-level request the server does not admit (unknown
  operation, wrong UID, a policy that refuses the level, wrong expected
  target) writes one `denied` event and has no effect. Today every operation
  named here takes that path, because admin1.0 maps unknown operations to the
  Recovery level and admits none.
- An admitted `loss-approve`, `accept-loss` or `loss-resume` first writes
  `requested`. Failed intent logging denies the effect. Then it verifies the
  plan, approval, evidence digest, registry revision and emergency state. A
  failed check writes `rejected` and has no effect. Otherwise it runs, and
  writes `applied` with the step reached, or `rejected` with the step at which
  it stopped (for example `L4` waiting on exclusion).
- If the completion event cannot be written, the reply is an explicit
  uncertainty error, as for test faults. Only `loss-status` and the durable
  step store say what happened.
- Each event adds `plan_sha256`, `approval_sha256`, `transition` and `step`
  (null when not reached). Read-level `recovery-evidence`, `loss-preview` and
  `loss-status` are never audited, admitted or refused, like `status` today;
  a refused Read request only returns `permission denied`.

The audit is diagnostic. The authoritative record is the durable controller
step store (RC02), the coordination reservation and the
[loss record](#normal3-loss-record).

**Sequence (RC17).** Each step persists intent before acting and verified
completion after it. A crash at any point resumes the same transition.

| Step | Action and completion predicate |
| --- | --- |
| `L0 PLANNED` | Preview only. No durable change. |
| `L1 APPROVED` | Verify the token against the exact plan bytes, the current evidence digest and the expected registry revision; persist intent. A mismatch refuses with no change. |
| `L2 RESERVED` | One coordination transaction (RC10) compares the policy revision and requires a normal policy (no emergency policy installed, [Coordination](Coordination.md)); puts a `loss_hold{closure, transition}` into that policy, which bumps its revision; reserves the closure and registers the transition; allocates a fresh random recovery-generation UUID linked to the predecessors; and allocates the next identity-namespace serial. The controller then refuses to continue, with `registry-rollback`, unless the serial is above `observed_max_serial`; the reservation stays and the closure stays `BLOCKED`. Last, it re-reads the emergency registry (see below). From here the old generation can never be reopened. |
| `L3 PRESERVED` | Emergency recheck, then preserve every listed holder's old streams, replica copies and control roots: rename into a `loss-preserved/<transition>/` tree on the same pool, sync, and record a manifest of exact file hashes. Re-verify the hashes. Nothing is deleted or rewritten. |
| `L4 FENCED` | Re-verify positive exclusion of every former launch and serving generation in the plan. Persist the new promise (RC07) at the prospective A and B before any acknowledgement. Missing exclusion stops here, waiting. |
| `L5 MATERIALIZED` | Install the baseline plus the selected cut into fresh private roots on prospective A and B; verify both durable receipts. |
| `L6 RECORDED` | New A writes the kind-19 loss record as the record directly after the first `OriginOpen` (kind 1, `NormalOpen`) of its new-generation stream; B holds a verified durable copy. |
| `L7 INSTALLED` | Retire the predecessor authorities' volumes in every installing node's promise store ([P1d](#where-a-participant-persists-its-promise-p1)), then install the new authority (new generation), the identity namespace set and the rejection mapping; verify cache barriers; remove `loss_hold` from the policy by CAS; then `SERVING`. |

**Emergency recheck.** After the `L2` transaction commits, and again before
each of `L3`–`L7`, the controller reads the emergency registry. If it cannot
be read, the step waits. If it shows an emergency intent, activation or exit
for any closure member, the step does not start: the closure is held at that
step with `emergency-active`, the reservation and `loss_hold` stay, and only a
superseding plan and approval (after the emergency workflow ends) continue it.

Abandoning before `L2` leaves no effect. After `L2` the attempt can only
finish, or be superseded by a new plan and approval with a fresh transition
in the same new lineage. It never returns to the old generation.

### Normal recovery generation and the emergency generation

*Decided 2026-12-12 under the owner's delegation; the owner may override.*

- A normal transition without loss (`er3`, `fr3`, `gr3` with complete history,
  preferred-owner handoff) keeps the recovery generation and links
  predecessor configurations.
- A normal-mode loss allocates a **new** random recovery-generation UUID through
  the coordination registry CAS at `L2`, linked to the exact predecessor
  generations. It does not use the emergency host-side control registry and
  does not change the emergency mode.
- Emergency activation allocates its own emergency generation through the
  emergency registry ([Emergency](Emergency.md)). Emergency exit keeps the
  emergency generation in the successor normal authorities. A later normal loss
  then allocates a further generation linked to it.
- The two flows share one shape (preview, immutable plan digest, separate
  approval, CAS against an expected predecessor, persisted intent, resume by
  transition UUID), but their approvals are not interchangeable. An
  emergency loss plan stays inside the emergency workflow.
- **Exclusion between the two flows.** The coordination registry and the
  emergency host-side registry have no joint CAS, so RC04 uses three checks:
  1. `L2`'s transaction requires a normal policy and puts `loss_hold` into it.
     Coordination already blocks normal allocation while an emergency policy
     is installed. Because `L2` bumps the policy revision, any emergency
     policy install prepared against the earlier revision fails its CAS.
  2. The emergency recheck after `L2` and before every later step stops the
     loss at the next step boundary when an emergency intent appears.
  3. Plan and approval bind the observed emergency state, and `L1` refuses
     when it changed.

  The matching check on the emergency side is **open** and owned by
  `qw3`/`rw3`: emergency preview and apply must refuse while a `loss_hold`
  names a member closure. Until then, an emergency intent registered in the
  host-side registry after `L2` is caught only at the loss's next step
  boundary, so a loss step already running (at most one) can overlap an
  emergency intent. Activation of either flow still needs its own separate
  approval. `rw3` owns any later composition that imports one lineage's
  sources into the other.
  Update (EM11, 2026-12-13): the emergency-side check is specified by
  Emergency-format D9 and "EM11 registry decisions" and implemented in
  `internal/emergency/registry` (preview and every new-transition CAS refuse
  on a scope `loss_hold`); it is no longer open in the simulation layer.

### Generation-scoped request identity

*Decided 2026-12-12 under the owner's delegation; the owner may override.*
This answers `Emergency.md` (Loss identities) and task `qw3` for normal3.

Normal3 uses a **typed identity namespace**, the same idea as the emergency
`RequestID2`, in its own normal3 types:

- `NormalNamespace = Registry:uuid || Generation:uuid || Serial:u64 min=1`,
  where `Registry` is the coordination registry UUID and `Generation` is the
  fresh random recovery generation allocated by the same loss.
- `NormalRequestID = Tag:u8 enum=1:2`, then for tag 1 the existing untyped
  `RequestID`, for tag 2 `Cluster:uuid || Namespace:NormalNamespace ||
  ID:RequestID`.

**Uniqueness does not rest on etcd.** An etcd snapshot restore can roll back
the coordination counter ([Coordination](Coordination.md)), so a serial alone
could be issued twice. Two mechanisms close that:

1. A namespace is compared as the whole triple. Its `Generation` is a fresh
   random UUID, the same one installed as the new recovery generation, so a
   restored registry that reissues serial n still yields a different
   namespace. Validation rejects a namespace whose `Generation` is not a
   recovery generation of that closure's lineage.
2. `L2` refuses (`registry-rollback`) unless the allocated serial exceeds
   `observed_max_serial`, the largest serial in the surveyed storage
   evidence. A rollback is therefore detected and blocks, rather than being
   relied on.

The serial is a cluster-wide counter in the coordination registry. It starts
at 0 (nothing allocated), grows only at `L2`, never wraps, and its exhaustion
blocks accept-loss. It orders namespaces for diagnosis only; acceptance never
compares serials.

**Identity namespace set.** Each closure holds a set of accepted namespaces
and a `tag1_allowed` flag in its storage-side durable state: the kind-19
record, every later transition manifest (RC02) and the promise store (RC07).
It survives checkpoints, snapshots and archives. An etcd restore cannot
change it, because storage promises outrank a restored registry. Initially
the set is empty and `tag1_allowed` is true. A loss replaces the set with
exactly the namespace it allocated and sets `tag1_allowed` false.

A request routed to a closure member is refused **before** session lookup or
path resolution, with a barred-identity status that is never recorded as a
grant, when it has tag 1 and `tag1_allowed` is false, or tag 2 with a
namespace (or cluster) that is not exactly in the set. Session registration
under a barred namespace is refused; absence of a claim never registers it.

When closures merge, the set is the union and `tag1_allowed` is the logical
AND. That is safe: each member only ever accepted IDs from its own set, so
no ID in the union occurs in the other member's lost history. It is
intentional that the merge bars tag-1 requests on a member that never had a
loss when the other member had one, because that member's lost history holds
tag-1 IDs that route to the merged closure. Those clients must re-register
under a namespace in the merged set. The set is capped at 64; a merge that
would exceed it is refused and the closures stay separate.

Emergency and normal namespaces are disjoint because their registries
differ. Nothing here reinterprets the emergency tag-2 namespace.

Until normal3 grants carry `NormalRequestID` (a request-document version that
belongs to the serving path, W2), loss **activation** stays unsupported and
gated, as `Emergency.md` requires. RC17 implements the namespace set, the
rejection mapping and the loss record in simulation only.

### Loss namespace in normal3

*Decided 2026-12-12 under the owner's delegation; the owner may override.*

The `gr3` row of the [task reconciliation](../reviews/20261030-task-reconciliation.md)
says missing evidence "enters explicit loss namespace/unavailable state". In
normal3 that means: missing evidence leaves the closure `BLOCKED`
(unavailable) with an evidence report. Only an approved accept-loss creates a
new recovery generation and a new identity namespace. It does **not** mean the
emergency format's loss namespaces or protection tags, which normal3 still
does not reinterpret ([Normal-format](Normal-format.md)).

### Normal3 loss record

*Decided 2026-12-12 under the owner's delegation; the owner may override.*

The v1 `LossRecovery` (`payload.go:283`) is unreadable by a normal3 reader.
Normal3 gets its own kind 19 `NormalLossRecovery`, specified exactly in
[Normal-format](Normal-format.md#loss-recovery-record-rc04-addendum). It binds
the predecessor authorities, new generation, loss cut, baselines, excluded
suffixes, known uncertain grants, `unknown_outcomes`, the new identity namespace, preserved
copies, exclusion attestations and the evidence, plan, approval and
reservation digests. It never marks an excluded COMMIT as ABORT. Normal rejoin
and catch-up refuse any frame from an excluded suffix into the new lineage.

### R08 and R09 simulation step lists

These are the definitions RC16 and RC17 implement on the `simtest` world with
the RC13 transition harness. They are step lists, not executed evidence.

**R09: all nodes reboot, varied order, delayed original owner (RC16).**

1. World: N0–N2 with R = {N0, N1, N2} and one outside origin W (S = {N0, N1,
   N2, W}). Two closures, A = N0 for one and A = N1 for the other. The
   [sim broker](#exclusion-after-a-cold-reboot) enrolls all four nodes and
   keeps a durable launch guard with host boot IDs.
2. Run a seeded workload with interleaved origins. W holds the only durable
   fragment of at least one committed slot. Leave at least one slot in each of
   the six boundary classes.
3. Crash all four nodes at once: RAM lost, disks intact, host boot ID changed.
4. For every permutation of the four restart orders (24), and for a variant
   where the original A restarts last after a bounded delay, restart the
   nodes.
5. While any report or exclusion is missing, assert: closure `RECOVERING` or
   `BLOCKED` with the right `wait_reason`; no grant, publication or
   `ServingReady`; the first two nodes up never serve; the node with the
   largest sequence is not chosen for that reason.
6. Once all reports and the sim broker's `host-boot-succession` exclusions
   of all four old launches are present, assert
   automatic recovery without approval, and that the selected-cut digest is
   identical across all permutations. `sim.CheckConcurrentHistory` passes and
   every acknowledged operation is preserved.
7. Variant: the guard registry is restored from an older copy. Assert
   `BLOCKED` with `exclusion-unproven`, even though every report is present.
8. Variant: W never returns within the bound. Assert `BLOCKED`
   (`missing-report`) and a report whose canonical bytes decode under
   `homelabfs.recovery-evidence/1` with W `MISSING` and `unknown_outcomes`
   true.

**R08: owner disk plus partner RAM lost before persistence (RC17).**

1. World: N0–N2, one closure, A = N0, B = N1, C = N2 an async replica. The
   sim broker enrolls N0–N2.
2. Commit K1 and K2 through C's durable delivery. Commit owner-origin K3
   (A durable, B RAM). Reply to K3's client.
3. Destroy A's disk and crash B before it persists K3, as a sim host
   restart: all three old launches end and the sim host boot ID changes.
4. Restart all three (A with an empty disk, as a new launch). Old N0, N1 and
   N2 launches are excluded by `host-boot-succession`, so exclusion is not
   what blocks.
5. Assert: old A's report `MISSING`, no equivalent possible, the closure
   `BLOCKED` with `missing-source`; C is not promoted and K3 is neither aborted
   nor dropped silently; the report offers `WAIT` and `ACCEPT_LOSS` with cut K2.
6. Run for a bounded virtual time. Assert it stays `BLOCKED`: no automatic
   route exists.
7. Negatives, each with no state change. From a Read-level peer or with an
   unknown operation: one `denied` audit event. From an admitted
   Recovery-level peer, `requested` then `rejected`: apply without an
   approval; with an approval for another plan digest; with wrong `--confirm`
   text; with a generic `--approved-run`; with a stale registry revision; with
   an emergency intent registered before `L1`.
   Holds after `L2`, each with `requested` then `rejected` naming the step,
   the reservation and `loss_hold` kept, and no preservation, fence, record or
   install: an emergency intent registered after `L2` (held before `L3` with
   `emergency-active`); a sim etcd rollback that reissues a serial not above
   `observed_max_serial` (held at `L2` with `registry-rollback`).
8. Approve the K2 plan. For each step `L1`–`L7`, run a seed that crashes the
   controller after that step's intent and another after its completion.
   Assert each resumes the same transition and never double-allocates a
   generation or serial.
9. Assert: preserved copies are byte-identical to their pre-loss hashes; the
   new generation differs from the old; kind 19 is durable on new A and B;
   K3's old request ID (tag 1) is refused with barred identity before path
   resolution; a tag-2 ID under the new namespace runs as a new request, and
   one with the same serial but another generation is refused; the
   history oracle shows K1, K2 in the new generation and K3 reported excluded,
   never aborted.
10. Variant: the old A disk reappears after `L7`. Assert it is quarantined as
    a returning former member and none of its excluded suffix is imported.

### RC16 implementation decisions

Status: implemented by task `xz4` (RC16), 2026-12-12, pre-zq3, in
`internal/recovery/fullrestart` (survey coordinator and `Exclude`),
`internal/recovery/evidence` (report builder) and
`internal/admin/evidence_codec.go` (Go type and canonical codec only; no admin
server operation emits the report, serving it is W2). Sim R09 is defined in
[Simulation](Simulation.md#full-cluster-restart-scenario-r09-rc16). Nothing is
wired into the daemon or the serving path (W1). Each decision below is
**decided 2026-12-12 under the owner's delegation; the owner may override**.

- **RECOVERING versus BLOCKED.** The coordinator is clockless. A closure with
  missing reports, exclusions or bytes is `RECOVERING` until the caller's
  survey bound elapses (`Expire`), then `BLOCKED`. A contradiction blocks at
  once. Gaining evidence after the bound resumes the survey (step 5); the
  same final evidence selects the same cut.
- **No serving operation.** A booted node is `RECOVERING`; the coordinator has
  no grant, publication or `ServingReady` call. `SELECTED` hands the cut to
  `MATERIALIZING` (RC09/RC12); only the transition's install opens service.
- **Membership.** Each predecessor lists every launch of its S members; every
  admitted node needs at least one launch and every launch must be in S. A
  cold boot must be a new launch: a predecessor launch cannot boot again into
  the survey.
- **Order independence in code.** Contributions are keyed by the
  contributing launch. A later contribution from the same launch replaces
  the earlier one, and a node that boots again under a newer launch drops
  its earlier launch's contribution (only the current launch's disk counts).
  They are merged in launch order before RC11 `Select`. The frontier given
  to `Select` is the highest proven one handed in. A survey with any missing
  report or exclusion never calls `Select`.
- **Several predecessor authorities.** The survey runs against every
  predecessor authority of the closure (step 2). A contribution names the
  sequencer launch whose durable ledger proved its frontier (`Ledger`). The
  report lists each authority once per hash, each volume once in `selected`
  and each sequencer launch once in `issued`. A sequencer launch's
  `issued_through` and `continuous` come only from a frontier its own ledger
  proved; every other sequencer launch stays `null`.
- **Wait reasons.** RC11 blocks map as `unknown-frontier` and
  `missing-report` → `missing-report`, `unknown-source` → `missing-source`,
  `unknown-dependency` → `missing-dependency`, `unknown-choice` →
  `uncertain-result`, `contradiction` → `contradiction`. The report names the
  most significant one, in this order: `contradiction`, `registry-rollback`,
  `emergency-active`, `exclusion-unproven`, `missing-report`,
  `missing-source`, `missing-dependency`, `uncertain-result`. What waiting
  for reports cannot fix comes first. RC17 owns `emergency-active` and
  `registry-rollback`.
- **Exclusion routes.** `host-boot-succession` needs an enrolled guest, a
  continuous registry, the guarded launcher as the only path, and the
  launch's and the current host boot IDs both known and different.
  `guard-recorded-stop` needs the same registry facts and the supervisor's
  observed end of that exact launch. Their attestation is SHA-256 over the
  route, the launch and the boot IDs (`homelabfs/rc16-guard/...`), and they
  cover the guest's cache domains. `native-vm-stop-v1` needs an enrolled
  guest. `lifetime-exclusion` needs `cache_domains_covered`. A proof with
  route `none` (a reported reboot) is ignored.
- **Report contents.** `wait_reason` is always set (the report exists only
  while the closure is not selected). `lost_ram` is `true` for every
  excluded predecessor launch and `null` otherwise. `issued_through` and
  `continuous` are known only from the sequencer's own proven ledger
  frontier, in a complete survey. `promise`, the `selected` cuts, request
  identities and `origins[].ref` are `null`: they are not survey inputs yet
  (RC11's report and equivalent types carry no frame ref). A zero ref is
  encoded as `null`, never as a ref. `slots` lists each serial an RC11 block
  names, with its grant when known, class `unknown` and result
  `INDETERMINATE`. `contradictions` stays empty for RC11 contradictions,
  whose blocks carry no ref pair (a gap for RC17/W2).
- **Derived fields.** `unknown_outcomes` is true whenever the frontier, a
  report, an issued cut or any listed slot is unknown; the codec rejects a
  report that lists a slot or a `MISSING`/`UNKNOWN` origin with it false.
  `choices` are `WAIT` (items `report:<node>/<incarnation>` and
  `exclusion:<node>/<incarnation>`, sorted), one `RECOVER_SOURCE` per missing
  or unknown report, one `RESTORE_BASELINE` per baseline the SN10 restore
  validator accepted into gated resources (`Validated`), offered only when
  there is at least one exclusion, every exclusion has a positive route and
  every listed origin launch is excluded (so no serving launch remains;
  [SN10 implementation decisions](Backup-policy.md#sn10-implementation-decisions)),
  then `ACCEPT_LOSS` only when the report is `BLOCKED`, has no
  `contradiction` or `exclusion-unproven`, and every member launch has a
  positive route. RC16 never supplies an accept-loss offer; RC17 computes it.
- **Codec shape.** Choice entries always carry all six keys `missing`,
  `launch`, `artifact`, `checkpoint`, `excluded_slots` and `accept_loss`;
  exactly the fields the action names are set (`RESTORE_BASELINE` sets the
  three keys `artifact`, `checkpoint` and `excluded_slots` together, every
  other action one key) and the rest are `[]` or `null`. SN10 added
  `checkpoint` and `excluded_slots` without a schema bump, so the canonical
  bytes and digest of a pre-SN10 report no longer round-trip. Arrays are sorted by the keys of the
  field table, with u64 values compared numerically, UUID and hex spellings
  bytewise, a stream by its fields in `OriginStream` order and a ref by
  stream, sequence, creator, kind and hash. Pins are sorted by category, then
  `id`, and usable entries by kind, ref, then holder. Pin categories are the RC05
  `PinCategories` names plus `checkpoint` and `offline-replica`; usable kinds
  are `checkpoint` and `source`. No HTML escaping. `kind` is a JSON integer:
  it is 16 bits, not a u64.

### Consistency with the dz3 model

[AllOrigin.tla](../../spec/tla/AllOrigin.tla) maps onto this addendum as
follows. The survey predicate is `CompleteSurvey`: every node is `Covered`,
either in `reports` or excluded with a closed `frontier` and an
`EquivalentSource` for each of its chosen grants. That is the
report-or-verified-equivalent rule of step 2. `FenceOrigin` and the
`excluded` set stand for the exclusion routes; the model does not tell the
routes apart. `Report`/`RecoverReporter` are the sealed report and the
recovery-only reporter. `Activate` needs `CompleteSurvey` and
`ClosedChoices`, which is step 4's automatic route.
`AllOriginBlockedRecovery` is the blocked case of step 5. The model has no
all-node reboot, no restart-order nondeterminism, no loss generation and no
identity namespace. RC06 adds them; until then, order independence and the
`L0`–`L7` sequence rest on this text only.

No model or runtime check was run for this addendum.
## Crash-transition controller addendum (RC02)

Status: specification addendum, task `ez4` (RC02 of the recovery split),
2026-12-12, revised after review round 1; the `PARTNER` scoping was added by
task RC02b (see [Partner-trigger step scoping](#partner-trigger-step-scoping-rc02b)). **Unimplemented.** It fixes, for `er3`, the durable controller
record, the step list that R10 enumerates, the closure-wide coordination key
codec, two new normal record kinds and the admin status fields. Every decision
below is **decided 2026-12-12 under the owner's delegation; the owner may
override.** It changes no existing normal 3.0/3.1 byte, no golden, no coord
key that exists today and no serving-path code. RC09 implements the controller,
RC10 the coordination reservation, RC12 the two codecs and RC13 the R10 crash
harness.

### Which v1 controller rules stay normative

The restart addendum calls the [v1 controller section](#durable-controller-state-and-resumable-steps)
normative for all-origin, while the appendix header calls the appendix
historical. Decision: the v1 section is normative **only** for the rules
listed here; everything else in it is historical.

| v1 rule (`Durable controller state and resumable steps`) | All-origin status |
| --- | --- |
| Alive / RecoveryReady / ServingReady | Normative, mapped by the [readiness table](#restart-phases-and-readiness-mapping-g-05). |
| Field list of the controller record | Normative as a list of facts. Their location is fixed by the [field map](#controller-record-field-map) below. |
| Resumable state outside payload; no dependence on a HomelabFS mount; replicated journal evidence beats a local progress file | Normative. |
| State list RECOVERING … SERVING | Historical. The phases are the seven [transition phases](#all-origin-transition-state-machine); the v1 names map onto them as in the readiness section. |
| WAITING(reason), NEEDS_OPERATOR(reason), QUARANTINED; WAITING retries automatically; no deadline turns missing data into success | Normative. |
| Step rule: intent before side effect, same recovery identity on retry, completion only from verified evidence, a lost reply is uncertainty, no compensation by an old promise, a successor carries everything forward, epochs never reused | Normative. The [step list](#transition-step-list-r10) is its exact all-origin form. |
| Bounded transport attempts, queues and backoff; the exposed status list | Normative. The admin fields are in [Administration](Administration.md#transition-status-fields-rc02). |

| v1 step row (`Recovery.md` steps) | All-origin status |
| --- | --- |
| 1. Stop admissions; obtain authority | Normative as `DISCOVERED`, except "register by predecessor CAS": it is the [closure reservation](Coordination.md#closure-reservation-rc02-addendum), not the per-volume `Allocate`. |
| 2. Persist promises and preserve tails | **Historical**: the old-configuration storage majority and PROMISE/TAIL_REPORT. Kept: a promise is persisted before the reply, and partial completion is not activation. Replaced by `CLOSING` plus `SURVEYING`; where a participant persists the promise is RC01's decision. |
| 3. Revoke old read/cache paths | Normative as the domain closes of `CLOSING` and the exclusion step of `SURVEYING`. |
| 4. Select authoritative history | **Historical**: RECOVERY_SELECT and the "intersecting fenced majority". Kept: holes, lost continuity or incompatible histories stop selection, and no newest timestamp or largest position decides. Replaced by `SELECTING` and the [slot rules](#all-origin-transition-state-machine). |
| 5. Persist recovered pair | Normative as `MATERIALIZING`: both prospective A and distinct B hold the complete selected graph durably, verified by actual-incarnation receipts. |
| 6. Apply and activate | Normative as `INSTALLING`, except the v1 CONFIGURATION record: it is the [transition manifest](Normal-format.md#transition-kinds-17-and-18-rc02-addendum) (kind 18) plus the successor `NormalAuthority` object. |
| 7. Catch up remainder | Normative as background `CATCHING_UP` after `SERVING`. Release of replaced pins belongs to `8r3`/RC05. |

The v1 promise rules (`Promise and history-selection rules`) are outside this
decision; RC01 fixes their all-origin form.

Options considered: (1) the whole v1 section is normative. Rejected: rows 2
and 4 encode storage-majority evidence that all-origin forbids. (2) The whole
section is historical. Rejected: the step rule and holds are the only written
crash rule and R19 already relies on them. (3) **Chosen:** a row-by-row split.

### Entry into the transition

The controller is a role of a node daemon, not a separate process. It starts
for a closure when a node holds that closure in `WAITING(sequencer-transition)`
or `WAITING(partner-transition)` ([Recovery](../Recovery.md#failure-policy)),
or on a cold all-node start that cannot prove a continuous A (`gr3`).

- **Who.** Any admitted node in the closure's current S may try. The closure
  reservation (step `D2`) serializes them: exactly one attempt holds the
  reservation, and the others stay in their WAITING hold and watch the
  `reservations/<volume>` keys.
- **Nothing reaches a participant before the reservation.** `D1` only reads.
  The first step that sends anything to a participant is `D3`, after `D2`
  committed, so an attempt that loses the reserve race has sent nothing and
  simply ends (SUPERSEDED in its own log). The gate that must hold before the
  reservation is not a controller action, and its scope depends on the entry
  hold, as in the [restart scope](#restart-scope-for-7r3-g-12):
  - `WAITING(sequencer-transition)` and a cold start (`COLD`): **all** closure
    gates (grants, publication, completions) are closed locally by each node
    when it enters the hold; on a cold start nothing is open yet. `D3` extends
    that full gate to every reachable participant under the reservation.
  - `WAITING(partner-transition)`: only owner-origin completions are gated,
    plus every later slot when the head slot is unretained, by the
    [head-slot rule](#losing-b-while-a-stays-continuous). A keeps granting,
    selecting and publishing W+A slots, before the reservation and through
    the `PARTNER` attempt's steps up to `M4`. A stops grants of all origins
    only at step `I6` (`install.quiesce`), the profile's `INSTALLING`. This is safe
    because A is continuous: W+A slots need only W durable plus A RAM, and a
    loss of A's continuity abandons the profile for the crash path
    (`SEQUENCER`), which closes all gates.
- **Losing after the reservation.** An attempt X can still be superseded after
  `D3` (by a larger closure, by a successor controller after X's node
  failed, or, for a `PLACEMENT`/`ADMIT` attempt past its `I6`, by the
  operator's re-install attempt of the placement crash table). Its effects are safe to leave and are adopted, never undone:
  - `D3` gates and `D4` flush requests are **closure-scoped and monotonic** at
    the participant: the participant keys a gate by (closure members, reason)
    and a flush by its own ledger position, not by the attempt. Closing an
    already closed gate or flushing an already flushed ledger is a no-op that
    returns the same acknowledgement. No step after `D3` ever reopens a gate
    except `V1` of the attempt that installs the manifest.
  - The superseding attempt Y runs its own `D3` and `D4` under its own
    idempotency keys. A participant answers them from the state X left, so Y
    adopts X's gates and flushed frames through ordinary evidence.
  - Any later X effect (promise, close, forwarded report, materialized frame)
    is evidence Y carries forward, as the step rule requires. X's promise is
    below Y's (Y's reservation allocated higher epochs and terms), so a
    participant that has Y's promise refuses every later X request.
- **Trigger.** The attempt header records `SEQUENCER` (1), `PARTNER` (2) or
  `COLD` (3). `SEQUENCER` and `COLD` run the step list below as written.
  `PARTNER` runs the scoped step set of
  [Partner-trigger step scoping](#partner-trigger-step-scoping-rc02b) (RC02b),
  which follows RC03's [partner replacement profile](#losing-b-while-a-stays-continuous):
  A keeps its sequencer rights and domains, only A's owner-origin ledger is
  sealed, and no guest is stopped. If A loses continuity at any point, the
  `PARTNER` attempt is abandoned (SUPERSEDED) for a `SEQUENCER` attempt that
  supersedes it and uses the full step list. (The earlier fail-closed
  `WAITING(partner-steps)` hold is withdrawn.)
- **Folding a 7r3 attempt.** A restart machine that went to WAITING keeps its
  exclusion attestation and scans as evidence. The controller lists them as
  inputs of `D1` and `S3`; they are re-verified, never trusted as current
  ([restart scope](#restart-scope-for-7r3-g-12), "continuous A").
- **A returning old A** that finds a newer activation pointer is not an entry:
  it rejoins as a replica (`fr3`/RC15) and never resumes as A.

### Controller record layout

The record lives in the controller node's private control root, outside every
payload, journal and replica directory, in its own tree:

```text
<control_dir>/transition-v1/<cluster>/attempts/<attempt>/r<ordinal20>.hfsntrx
<control_dir>/transition-v1/<cluster>/volumes/<volume>/r<ordinal20>.hfsntrx
```

`<attempt>` is the attempt UUID (the recovery UUID of the v1 list). The
`attempts/` log is the step record of one attempt. The `volumes/` log is the
per-volume entry the v1 section asks for: each record names the attempt that
currently owns the volume on this node. Both logs follow the `OriginSource`
file rules: exclusive create, mode 0600, single link, private 0700 parents
with no symlink, the file and its directory synced before the step continues,
contiguous ordinals from 1, no rewrite, no deletion. Any other name, a hole or
a bad record fails closed and preserves the files. A log holds at most 4096
records; reaching the cap is `NEEDS_OPERATOR(step-log-full)`. Retries reuse
the existing intent and add no record. Holds are deduplicated per step: a
HOLD is written only if no HOLD with the same (`Hold`, `Reason`) was written
for this step (and instance) in this attempt, whatever happened in between.
RESUME is written at most once per step, immediately before its COMPLETE, and
only if the step wrote a HOLD. A reason that alternates or a participant that
flaps (`report:<L1>`, `report:<L2>`, `report:<L1>`, …) therefore adds nothing
after the first occurrence of each pair. A step writes at most its INTENT, one
HOLD per distinct (`Hold`, `Reason`), one RESUME and its COMPLETE. The distinct
reasons a step can produce are bounded by its inputs (the closure's
participants, domains and launches), and the 4096-record cap stays as the
backstop. The log does not say which hold is current: after a restart the
controller re-runs the step's check and derives the current hold (and the admin
`wait_reason`) from that, never from the last HOLD record.

Each file holds one record. All integers are big-endian; a UUID is 16 bytes;
a `Launch` is node then incarnation (32 bytes); a `Hash` is 32 bytes.

| Offset | Size | Field | Rule |
| ---: | ---: | --- | --- |
| 0 | 8 | magic | `HFSNTRX\0` |
| 8 | 2 | major | 1 |
| 10 | 2 | minor | 0 |
| 12 | 4 | reserved | 0 |
| 16 | 4 | total length | 24 + body + 4; at most 1 MiB |
| 20 | 4 | body length | |
| 24 | body | body | below |
| end − 4 | 4 | CRC32C | Castagnoli, over every preceding byte |

The body uses the [normal canonical field rules](Normal-format.md#canonical-field-encoding)
(declaration order is byte order, pointers are present:u8 then value, arrays
are count:u32 then elements, strings are length:u32 then bytes):

`TransitionRecord = Cluster uuid || Attempt uuid || Ordinal u64 min=1 ||
Previous *Hash || Controller Launch || Type u8 enum=1:7 || Step u16 ||
Instance *uuid || Hold u8 max=3 || Reason string max=128 || Header
*AttemptHeader || Evidence []Evidence max=4096 sort`.

- `Ordinal` equals the file ordinal. `Previous` is absent exactly at ordinal
  1; otherwise it is present and is the SHA-256 of the exact bytes of record
  `Ordinal-1` in the same log. (A pointer, because an all-zero hash is a
  value, never an absence marker.)
- `Type`: ATTEMPT=1, INTENT=2, COMPLETE=3, HOLD=4, RESUME=5, SUPERSEDED=6,
  FINISHED=7. In an `attempts/` log, ordinal 1 is the only ATTEMPT and the only
  record with `Header`. A `volumes/` log holds only INTENT records with
  `Step == 0` (this attempt now owns the volume) and SUPERSEDED records.
- `Step` is 0 for ATTEMPT, SUPERSEDED, FINISHED and for every record of a
  `volumes/` log (whose INTENT records also use 0). Every other record in an
  `attempts/` log carries a step code from the
  [step list](#transition-step-list-r10); any other value is rejected.
- `Instance` is present exactly for the per-participant steps, and is the
  node UUID of that participant (exception: an `I7` with no instance,
  [RC02b](#partner-trigger-step-scoping-rc02b)). For `C3` it is the node that hosts the
  domains being closed (its frontend barrier set and, under
  `native-vm-stop-v1`, its enrolled guest); one instance closes all of that
  node's domains. For `M2`/`M3` it is the prospective A or B node.
- `Hold`: 0 none, 1 WAITING, 2 NEEDS_OPERATOR, 3 QUARANTINED. A HOLD record
  must have `Hold` 1 to 3 and a nonempty `Reason` of printable ASCII (the
  admin `wait_reason` text, for example `report:<launch>`); every other type
  must have `Hold` 0 and an empty `Reason`. Anything else is rejected. RESUME
  clears the hold.
- `AttemptHeader = Trigger u8 enum=1:3 || Members []uuid min=1 max=32 sort ||
  Predecessors []Hash min=1 max=32 sort || Supersedes []uuid max=32 sort`.
  `Members` are the discovered volumes, `Predecessors` the
  `NormalAuthorityHash` of each predecessor authority, `Supersedes` every
  earlier attempt whose reservation this one replaces (one per merged closure;
  the [supersession rule](Coordination.md#closure-reservation-rc02-addendum)
  is checked against this set).
- `Evidence = Class u8 enum=1:6 || Digest Hash || Locator bytes max=1024`,
  sorted by class then digest:

| Class | Digest | Locator |
| ---: | --- | --- |
| 1 normal frame | the ref's SHA-256 | the canonical `NormalRef` bytes |
| 2 authority object | `NormalAuthorityHash` | empty |
| 3 exclusion attestation (`HFSNEXA`) | SHA-256 of the exact bytes | empty |
| 4 fence attestation (`native-vm-stop-v1`) | SHA-256 of the signed bytes | the 16-byte broker request nonce |
| 5 etcd value | SHA-256 of the exact value bytes | key bytes, then revision u64 |
| 6 participant acknowledgement | SHA-256 of the exact control body | the acknowledging `Launch` |

The record holds **digests and locators, never facts**. After a restart the
controller re-reads every referenced byte string from journals, participants,
etcd or the broker and re-verifies it; a digest whose bytes cannot be found is
missing evidence, never completion. The log is a resume aid and a diagnostic.
A superseding attempt on another node does not need it: it rebuilds from etcd
(`transitions/<attempt>`), participants' promises and journal evidence.
RC09 pins the codec with a hand-assembled golden vector.

#### Controller record field map

| v1 field ([v1 controller section](#durable-controller-state-and-resumable-steps)) | Where it lives |
| --- | --- |
| Recovery UUID | `Attempt`; etcd `transitions/<attempt>`. |
| Predecessor vectors, closure/predecessor manifests | `AttemptHeader.Members`/`Predecessors`; the authority objects as class-2 evidence of `D1`. |
| Allocation identity | etcd attempt record with its reserved per-member histories, class-5 evidence of `D2`; the successor grants, class-5 evidence of `I4`. |
| Intended roles | Class-6 evidence of `M1`; final in the transition manifest fields `Sequencer` and `Partner`. |
| Highest promises | Participants' durable promises (RC01); acknowledgements as class-6 evidence of `C1`. |
| Source/checkpoint and selected-cut vectors, acceptances/dependencies | Journal frames: the `NormalRecovery` of `M2`/`M3` (class 1). |
| Fence references | Class-3 and class-4 evidence of `C3` and `S3`. |
| Pins/retention obligations | Inside `NormalRecovery`/`OriginCloseReport`; never only local. |
| Durable transfer/apply progress | Class-1/6 evidence of `M2`–`M4`. |
| Visibility generation, activation authorization | Transition manifest `Frontend`; etcd `activations/<volume>` as class-5 evidence of `I4`. |
| State/step completion and wait reason | INTENT/COMPLETE/HOLD records. |

### Transition step list (R10)

Each row is one step type. The code is `phase × 16 + n` (u16), the phase
numbers are `DISCOVERED`=1 … `SERVING`=7. Each trigger runs its own step set in
table order: `SEQUENCER` and `COLD` every row except `I6`–`I10`, `P1` and `P2`,
`PARTNER` the set of [RC02b](#partner-trigger-step-scoping-rc02b), and
`PLACEMENT` and `ADMIT` the sets of
[joint admission](#joint-node-and-replica-set-admission-nr3) (EM20). The rows `I6`–`I10` sit
before `I1` in the table but keep codes 102–106, so the codes of `I1`–`I5` do
not change. A step outside its trigger's set is never run and writes no
record; a record with such a step code fails closed. Steps
marked **P** are per-participant: they run once per instance (`Instance` =
node UUID, as defined in the record layout) and complete when every required
instance completed. Unmarked steps have no participant side: they read, decide
or talk only to etcd or the broker. An INTENT record is
synced before the side effect; a COMPLETE record is written only from the
listed evidence. The idempotency key of every side effect is (attempt, code,
instance): a retry sends the same request, never a new one.

| ID | Code | Step | P | Side effect after INTENT | COMPLETE evidence |
| --- | ---: | --- | :-: | --- | --- |
| `D1` | 17 | `discover.closure` | | None (reads only): transitive closure from manifests, joins, transactions, homes, pins and folded 7r3 evidence. | Closure members and predecessor authorities (2); any unknown dependency is `WAITING(discovery)`. |
| `D2` | 18 | `discover.reserve` | | Closure reservation transaction in etcd. | Linearizable read of `transitions/<attempt>` and every `reservations/<volume>` naming this attempt (5). A failed compare is a lost race: the attempt has sent nothing to participants and ends, or supersedes by the coord rule. |
| `D3` | 19 | `discover.gate` | P | Every reachable node of the closure: close the closure's gates at the trigger's scope (closure-scoped, monotonic): for `SEQUENCER` and `COLD` all new grants and publication, marking all destinations non-serving; for `PARTNER` only A, at the head-slot scope ([RC02b](#partner-trigger-step-scoping-rc02b)). | Acknowledgements of the reachable nodes (6). An unreachable node is closed in `CLOSING`, not here. |
| `D4` | 20 | `discover.preserve-ram` | P | Each live holder of owned RAM (A, B, M ledgers): flush its pending grant and acceptance frames durably. | Refs of the flushed frames (1), or the holder's explicit lost-RAM statement. Never a voluntary stop before this. |
| `D5` | 21 | `discover.recheck` | | None: discovery again under the reservation and the gates. | Same members as `D1`. A larger closure writes SUPERSEDED and starts a new attempt that supersedes this one. |
| `C1` | 33 | `close.promise` | P | Send the attempt's `TransitionPromise`; the participant persists it before it acknowledges (RC01). | Acknowledgement binding the exact promise (6). A participant with a higher promise ends this attempt (SUPERSEDED). |
| `C2` | 34 | `close.rights` | P | Each node in each old S: positively close sequencer, origin-choice and used partner rights, serialized after pending appends and syncs. | Close acknowledgement (6) carrying the participant's last old-authority frame ref (1). |
| `C3` | 35 | `close.domains` | P | Each node hosting old domains: frontend barrier close, or a `native-vm-stop-v1` broker request with a nonce fixed in the INTENT. | Barrier acknowledgement (6) or verified fence attestation (4). Unknown or failed is `WAITING(close:<node>)`. |
| `C4` | 36 | `close.verify` | | None. | Every old sequencer, origin, partner and domain right in the closure inventory has a `C2` or `C3` completion. |
| `S1` | 49 | `survey.request` | P | Each node in each old S and each used A/B ledger: return its sealed close report. | The report frame (1): `OriginCloseReport` or `LifetimeSeal`, verified; an `OriginCloseReport` must carry this attempt's promise. |
| `S2` | 50 | `survey.preserve` | P | Each reachable member of R: append each received report as a forwarded report (kind 17) and keep the bytes it references. `M2`/`M3` add any report the pair does not hold yet. | Durable refs of the forwarded frames (1). A report too large to forward is `NEEDS_OPERATOR(report-too-large:<launch>)`. |
| `S3` | 51 | `survey.exclusion` | | None beyond `C3`: collect positive exclusion of every old access and choice domain. | Exclusion or fence attestations (3, 4) for every old launch. A fence never stands in for a report. |
| `S4` | 52 | `survey.equivalents` | | None: build a `ReportEquivalent` for each missing report under the rules above. | Verified equivalents (1); otherwise `WAITING(report:<launch>)`. |
| `S5` | 53 | `survey.close` | | None. | Every predecessor S member and used ledger has a report or equivalent. |
| `L1` | 65 | `select.frontier` | | None: verify the complete issued-grant frontier. | Frontier digest; unknown frontier is `WAITING(frontier)`. |
| `L2` | 66 | `select.resolve` | | None: resolve every slot (RC11). | Digest of the ordered cut with source coverage; a contradiction is `QUARANTINED`. |
| `M1` | 81 | `materialize.pair` | | None: choose prospective A and distinct B (RC03); a read-only status query of each. | Both actual incarnations, RecoveryReady (6). |
| `M2` | 82 | `materialize.write-a` | P | Prospective A (one instance): write the complete selected graph, payload bases, closed-frontier evidence, claims/results and retention obligations, then the `NormalRecovery` (kind 10), durably. | A's durable receipt of the exact refs from its actual incarnation (1, 6); never an applied maximum. |
| `M3` | 83 | `materialize.write-b` | P | Prospective B (one instance): the same. | B's durable receipt (1, 6). |
| `M4` | 84 | `materialize.verify` | P | A and B: verify replayability and build the logical view behind gates. | Matching view digests from A and B (6). |
| `I6` | 102 | `install.quiesce` | P | `PARTNER`, `PLACEMENT` and `ADMIT` only, instance A: stop grants of all origins ([RC02b](#partner-trigger-step-scoping-rc02b)). | A's acknowledgement with its issued frontier and head slot (6). |
| `I7` | 103 | `install.origin-close` | P | `PARTNER`, `PLACEMENT` and `ADMIT` only, instance W of an unpublished W head slot (none otherwise): the close request of RC02b, sent only after A reports no live session to W's launch. | A's publication of the head slot (1, 6), or W's sealed report carrying this attempt's promise (1); otherwise `WAITING(origin-close)`. |
| `I8` | 104 | `install.promise` | P | `PARTNER` (instances A and B'), `PLACEMENT` and `ADMIT` (instances A, B and D; a re-install A and B) only: send the attempt's `TransitionPromise`; persisted before the acknowledgement (RC01). | Acknowledgement binding the exact promise (6), as `C1`. |
| `I9` | 105 | `install.seal` | P | `PARTNER` only, instance A: append A's sealed `OriginCloseReport` for its owner-origin lifetime. | The verified report frame (1) carrying this attempt's promise. |
| `I10` | 106 | `install.recovery` | P | `PARTNER` only, instances A and B': append forwarded reports (kind 17) and the `NormalRecovery` (kind 10) of RC02b. | Durable refs at A and B' (1). |
| `P1` | 107 | `placement.catchup` | P | `PLACEMENT` move only, instance D: record c0, pin the checkpoint at its source, catch D up to c0 and follow V's suffix ([joint admission](#joint-node-and-replica-set-admission-nr3)). | D's durable receipt for the checkpoint and the suffix so far, from its current incarnation (1, 6). |
| `P2` | 108 | `placement.readiness` | P | `PLACEMENT` move only, instance D: append the kind-29 readiness record through b. | The verified kind-29 ref (1) whose `Through` is V's cut at b. |
| `I1` | 97 | `install.authority` | | None: build the successor `NormalAuthority` with the epochs and terms reserved in `D2`, which exceed every validated promise. | The authority object (2). |
| `I2` | 98 | `install.manifest` | P | A and B: append the transition manifest (kind 18). | Durable manifest refs at A and B (1). |
| `I3` | 99 | `install.participants` | P | Each node in the new S: install the authority object, matching promise and expected incarnations (`authz.ExpectIncarnation`). | Installation acknowledgement (6). |
| `I4` | 100 | `install.activate` | | Activation transaction in etcd: successor grants and `activations/<volume>` for every member. | Linearizable read (5). |
| `I5` | 101 | `install.barriers` | P | Each node hosting a new frontend domain: re-verify old-domain exclusion and guard continuity, then register the fresh frontend generation and cache barriers. | Current attestation re-check (3, 4) and barrier acknowledgements (6). |
| `V1` | 113 | `serve.open` | P | A and B: open observations and grants for the manifest. | A reports `SERVING` for the exact manifest ref (6). Then FINISHED. |

**Failpoints (for RC13).** Every step has exactly four controller failpoints,
named `<ID>.before-intent`, `<ID>.after-intent`, `<ID>.after-effect` and
`<ID>.after-complete`. Steps without a side effect use the same names; their
`after-effect` point lies after the evaluation. Each per-participant step adds
two participant failpoints on the participant's side,
`<ID>.participant-after-persist` (persisted, not yet acknowledged) and
`<ID>.participant-after-ack`. A restart at each point does this:

| Point | Resume |
| --- | --- |
| `before-intent` | Nothing happened; run the step from the start with fresh reads. |
| `after-intent`, `after-effect` | The outcome is uncertain. Query actual state (etcd linearizable read, participant query by the idempotency key, broker query by nonce) and complete from that evidence or resend the identical request. Never assume rollback. |
| `after-complete` | Re-verify the evidence, then go to the next step. |
| participant points | The participant answers the resent request from its persisted state; a second persist of the same request is a no-op. |

RC13 asserts at every point: no double activation, no second etcd allocation
for the attempt, no repeated completed side effect, no lost history, and a
bounded number of restarts. Failpoints are enumerated per trigger, over the
steps that trigger runs. `SEQUENCER` and `COLD` run 26 steps (all rows except
`I6`–`I10`), giving 104 controller failpoints. Their 14 per-participant steps
(`D3`, `D4`, `C1`, `C2`, `C3`, `S1`, `S2`, `M2`, `M3`, `M4`, `I2`, `I3`,
`I5`, `V1`) add two participant failpoints per instance; in particular
`M2.participant-after-persist` is "A durably holds the graph and crashed
before its receipt". Their other 12 steps (`D1`, `D2`, `D5`, `C4`, `S3`,
`S4`, `S5`, `L1`, `L2`, `M1`, `I1`, `I4`) have none. `PARTNER` runs 23 steps
(92 controller failpoints); its per-participant and participant-free steps
are listed in [RC02b](#partner-trigger-step-scoping-rc02b).

**Holds.** Any step can enter a hold without losing progress. WAITING retries
with bounded backoff; NEEDS_OPERATOR and QUARANTINED stop until an explicit
action. A hold never skips a step and no wait deadline completes one.

### Partner-trigger step scoping (RC02b)

Status: specification, task RC02b of the recovery split, 2026-12-12.
**Implemented in the controller** by SN04 (2026-12-13, pre-zq3): the
`PARTNER` step set, `I6`–`I10` and their failpoints in
`internal/recovery/transition`, simulated in R10 with glue participants (see
[SN04 implementation decisions](#sn04-implementation-decisions)). No real
participant implements the `PARTNER` scopes yet. Every decision in this subsection is **decided 2026-12-12
under the owner's delegation; the owner may override.** It scopes the
[step list](#transition-step-list-r10) for a `PARTNER` attempt so that the
attempt follows RC03's
[partner replacement profile](#losing-b-while-a-stays-continuous). It changes
no codec byte and no `SEQUENCER`/`COLD` row. RC09 implements it with the
controller, RC13 adds its failpoints, and RC14 simulates it.

**The ordering problem.** RC01 makes a persisted promise refuse every later
acceptance under the predecessor authority at that node
([P2](#where-a-participant-persists-its-promise-p1)), and it makes the floor
come before any close report, equivalent or recovery record that embeds the
promise (write order, P1). If A persisted the promise at `CLOSING`, as the
profile's `CLOSING` row says, A would at once refuse the W+A acceptances that
the profile keeps running until `INSTALLING`. The same holds for any W node
that received the promise. Options considered:

1. Persist the promise at `CLOSING` and let it refuse only owner-origin work.
   Rejected: it needs a scoped promise, which the 3.0 `TransitionPromise`
   cannot express, and it changes RC01's P2 rule.
2. Gate all origins from `CLOSING` on. Rejected: it turns every B loss into a
   closure-wide stall for the length of the bulk copy to B', which the profile
   rules out.
3. **Chosen:** before A quiesces, the `PARTNER` attempt persists no promise
   and appends no frame that embeds one. `CLOSING` revokes the old B
   incarnation through A's authz alone. The promise, A's sealed owner-origin
   report, the equivalent for the old B ledger and both `NormalRecovery`
   records are written only after `I6` (A stops grants of all origins) and
   `I7` (the head slot is resolved), when refusing every predecessor
   acceptance is exactly what is wanted. This amends the timing in the
   profile's `CLOSING` row ("the transition promise is persisted before the
   revocation counts") and in its `SURVEYING` row ("now durably sealed") for
   the controller. The profile's text is read with this amendment; the
   exclusion and equivalent it names are unchanged. RC01's P6 inventory,
   positive-close and gate rules are amended for `PARTNER` in
   [Amendment of RC01 P6 for PARTNER](#amendment-of-rc01-p6-for-partner)
   below.

**Step set.** A `PARTNER` attempt runs these 23 steps in table order. The
rows `C1`, `C3`, `S1`, `S2`, `S4`, `S5`, `L1` and `I5` are not run: their
work is done by `I6`–`I10` or is not needed because A is continuous.

| ID | `PARTNER` scope (replaces the row's side effect and evidence where it differs) |
| --- | --- |
| `D1` | As written (reads only; nothing is sent to A before the reservation). |
| `D2` | As written. The reservation writes no grant, so A's grant and every W node's floor are unchanged and W+A service continues. |
| `D3` | One instance, A: A confirms its partner gate, keyed by (closure members, `partner`) and monotonic: owner-origin grants stopped, plus grants of all origins when the head slot is unretained. No other node is contacted, no destination is marked non-serving, publication continues. Evidence: A's acknowledgement (6) naming its launch, which must be the predecessor's `Sequencer`, its intact continuity, the scope, and the head-slot class of the [head-slot table](#losing-b-while-a-stays-continuous). A changed launch or lost continuity ends the attempt for a `SEQUENCER` attempt. |
| `D4` | One instance, A: flush A's pending owner-origin frames (the head slot's DECLINE or COMMIT, the B acceptances A retains). RAM of W slots is not flushed: A stays continuous, and those slots keep running under the ordinary slot rules. Evidence: refs (1). |
| `D5` | As written, plus a status query of A (same launch, continuity intact). |
| `C2` | One instance, A: A revokes the old B incarnation's partner memory right for the closure. It records the known discontinuity of the old B launch, as the [recovery-only handshake](#positive-exclusion-excluding) does, persists it in its participant answer state for the key (attempt, `C2`, A) before it acknowledges, and its authz refuses every later **partner-role** message from that launch: `MemoryAcceptance` frames and CHOICE or RESULT acceptance receipts for owner-origin slots. Origin-role traffic of the same launch (its requests, choices and fragments as an origin W) keeps the ordinary origin path until install, after which RC03's authority mismatch refuses it. No promise is persisted, and no other right is closed. The revocation is bound to the attempt's promise later, at `I8` (see the [P6 amendment](#amendment-of-rc01-p6-for-partner)). Evidence: A's acknowledgement naming the revoked launch and A's owner-origin issued frontier (6). |
| `C4` | Checks the part of the [amended P6 inventory](#amendment-of-rc01-p6-for-partner) that can close before quiescing: the old B incarnation's partner right, by `C2`. The other entries (A's sequencer grant gate, every origin choice right, every view domain) get their close or carry records at `I8`, and the serving gate checks them before `V1`. Complete when `C2` completed. |
| `S3` | Exclusion of the old B partner role is the `C2` acknowledgement (6). No fence is requested, and the old B node's guest is not stopped. The old B node's origin role is not surveyed here: a crash is its `7r3` restart, a partition is the ordinary origin path whose outstanding grant `I7` resolves, and its choice right closes by issuer exhaustion at `I8` ([P6 amendment](#amendment-of-rc01-p6-for-partner)). |
| `L2` | Resolve only an unretained owner-origin head slot, from A's durable choice: a DECLINE gives NO_EFFECT, a COMMIT gives that COMMIT with its fixed result, a head already selected keeps its selection and carries its result. Every other slot is already selected and published by A and is not touched. A W head slot is resolved in `I7`. Evidence: digest of the head resolution (the grant, fragment, choice and result refs), or of the empty resolution. |
| `M1` | A' is A (not ranked; the same launch as `D1`). B' is chosen by the [B' ranking](#choosing-the-prospective-pair-a-b), excluding A and the replaced old B launch; none eligible is `WAITING(partner-unavailable)`. The **boundary slot** is the last slot A has selected and published in its `M1` status reply; with an unretained head it is the slot just before the head. A retained owner-origin head (B's RESULT acceptance arrived) is published normally first, so the boundary is never below it; until then `M1` waits. The same reply carries the SHA-256 view digest of A's committed view at the boundary, which A computes when it answers (its view is exactly at the boundary then) and keeps in its participant answer state for the key (attempt, `M1`, A). No record kind carries a view digest; RC09 defines the digest function, the same one `M4` uses for `SEQUENCER`. Evidence: both incarnations, the boundary and A's digest (6). |
| `M2` | A (one instance): make the selected cut up to the boundary, and the head slot's grant, fragment, choice and result, durable locally. **No `NormalRecovery` yet** (it embeds the equivalent and so the promise). A keeps serving W+A slots meanwhile. Evidence: A's durable receipt of the exact refs (1, 6). |
| `M3` | B' (one instance): the same frames, through the R15 receiver and R16 sender. This durable copy is the retention the head slot was missing. No `NormalRecovery` yet. Evidence: B''s durable receipt (1, 6). |
| `M4` | B' only rebuilds: it verifies replayability up to the boundary and reports the view digest at the boundary. A, which is continuous, does not rebuild; its digest is the one from its `M1` reply. Evidence: B''s digest (6) equal to A's `M1` digest. |
| `I6` | A (one instance): stop grants of all origins under the predecessor, keyed by (closure members, `quiesce`), monotonic above the `D3` gate. Selection and publication of already granted slots continue, so an outstanding W head slot can still finish. A's own frontend requests get `QUEUED` or `BUSY`. Evidence: A's acknowledgement with its **issued frontier** (the last granted slot) and the head slot, if granted but not published (6). The issued frontier is the frontier `L1` would verify; A is continuous, so A's ledger proves it. |
| `I7` | Instance W only if the head slot at `I6` is an unpublished W slot; otherwise no instance and the step completes at once. First route: A reports the head selected and published (W chose durably and A published it), or W's restart under `7r3` resolved it through A. Second route, used only after A reports no live session to W's launch: send W the attempt's promise and ask for its sealed `OriginCloseReport`; W persists the promise first (RC01), serializes after its in-flight append, and reports; the slot then follows the ordinary slot rules (durable DECLINE gives NO_EFFECT, durable COMMIT is adopted, sealed closed absence gives NO_EFFECT). A report from a recovery-only reporter on W's intact disk after W's own positive exclusion counts the same. Both routes may race; the first verified one wins and the other is answered from it. Closing or fencing W alone never resolves the slot, no fence is requested, and no timeout frees it: a partitioned W leaves the step in `WAITING(origin-close)`, with all grants of the closure stopped. With no instance, the step writes one INTENT and one COMPLETE without `Instance`, the only per-participant step allowed to; its COMPLETE evidence is then the `I6` acknowledgement (6), whose head slot is absent or owner-origin. |
| `I8` | Instances A and B': send the attempt's `TransitionPromise` (the `C1` exchange, with this step's key); each persists it before it acknowledges (RC01 P1, P2). A then replies `CLOSED(P)` carrying the close and carry records of the [P6 amendment](#amendment-of-rc01-p6-for-partner): the issued frontier from `I6` with every slot up to it published (an unretained head excepted), the old B launch revoked at `C2`, and its carry statement for the view domains. From here A refuses every grant, acceptance and choice under the predecessor. What `Exclusions` (`min=1`) lists stays the open `C1` question under [Open after RC02](#open-after-rc02): `Exclusions` holds frame refs, and the `C2` revocation is a control acknowledgement, not a frame, so `PARTNER` cannot settle it alone. Evidence: acknowledgements binding the exact promise (6), A's naming the records above. |
| `I9` | A (one instance), after the floor of `I8`: append A's sealed `OriginCloseReport` for its owner-origin lifetime under the predecessor (`Continuity` true), then one `NormalFrontier` (kind 9) per member volume whose `Selected` is the last published slot at `I7`'s end. Evidence: the verified frames (1). |
| `I10` | Instances A and B': append, as forwarded reports (kind 17), A's report and any W report from `I7` that the node does not hold in its own stream; then append the `NormalRecovery` (kind 10). Its `Equivalents` hold exactly one `ReportEquivalent` for the old B launch, covering both roles of that launch: its partner ledger and its origin lifetime as a W. `Missing` is the old B launch. `Report` is that launch's own sealed report when `I7` obtained one (it then covers the origin lifetime and is checked as a report); otherwise it is absent. No second entry is written for the same launch. `FrontierProof` is A's `I9` report and frontier frames. `Promise` is `P`. `IssuedThrough` is A's issued frontier from `I6`, so it is at or above every grant the old B launch received. `Sources` is the `SourceCoverage` of the durable prefixes holding that launch's chosen slots and the owner-origin records B held only in RAM: A's own origin stream up to its `I9` report, the copies at A and B' from `M2`/`M3` (the boundary covers every slot the old B launch published, because a lost B publishes nothing new after its loss), and, for a head slot of that launch published through `I7`'s first route, the launch's own stream. Positive exclusion is the `C2` revocation bound to `P` by A's `I8` `CLOSED(P)`. Its `Selected` is the last slot published at `I7`'s end; its `Graph` covers up to the boundary plus the head slot with its recovery selection; the W slots published after the boundary are covered by `Sources` naming the W origin streams that hold them durably (W durable is their durable copy under the W+A rule), and B' fetches them as catch-up after `SERVING`. There are no owner-origin slots after the boundary: owner-origin grants stopped at the entry hold, and `M1` put the boundary at or above any retained owner-origin head. Evidence: durable refs at A and B' (1). |
| `I1` | As written; the successor binds the same A launch and B'. |
| `I2` | As written, at A and B'. The manifest's `Trigger` is `PARTNER` (2), `Fences` is empty, and `Frontend` is A's existing frontend generation. |
| `I3` | A and B' are required. Every other reachable node in the new S is installed as written (it persists the matching promise and the authority). An unreachable node other than A and B' does not block the step: it installs the successor through its own restart and discovery path (G-06) when it returns. It cannot act under the predecessor meanwhile, because A refuses every predecessor acceptance after `I8` and no outstanding grant exists after `I7`. |
| `I4` | As written; each successor grant names A's unchanged launch. |
| `V1` | A and B', only after the serving gate of the [P6 amendment](#amendment-of-rc01-p6-for-partner) holds for the manifest: A opens grants of all origins, publishes an unretained head slot with its recorded selection and sends its reply, then serves owner-origin work with A durable plus B' RAM. The view domains were carried, not closed, so no `I5` barrier is needed. |

#### Amendment of RC01 P6 for PARTNER

**Decided 2026-12-12 under the owner's delegation; the owner may override.**
This amends RC01's [per-domain close handshake (P6)](#per-domain-close-handshake-p6)
for a `PARTNER` attempt only. The P6 text itself is unchanged and stays in
force for `SEQUENCER` and `COLD`. P6 decides three things: the inventory, what
counts as a positive close, and when the successor serving gate opens. A
`PARTNER` attempt keeps the same A launch, the same published history and the
same frontend generation. So P6 as written would close domains the successor
keeps serving from unchanged state, and its gate could never open. The
amendment keeps P6's two safety rules for every entry: the close is positive,
and it is bound to `P` and persisted before it is acknowledged. It adds one
outcome besides "closed": **carried**.

**Inventory.** It is taken per predecessor at `D1`, as P6 says, with the same
entries: A's sequencer grant gate, the origin choice right of every O in S
(A's own origin role and the old B node's origin role included), the old B
incarnation's partner memory right, and every enrolled reader/cache view
domain. A larger inventory found later restarts discovery, as in P6. Each
entry gets exactly one of these records:

| Entry | Record | Mechanism | Bound to `P` by |
| --- | --- | --- | --- |
| A's sequencer grant gate | Close | P6's cooperative close, split in time: `I6` stops grants and serializes after every grant handed to A's append pipeline; `I7` drains the head slot; at `I8` A persists `P` and only then replies `CLOSED(P)` with the issued frontier. | A's `I8` `CLOSED(P)`. |
| Old B partner memory right | Close by revocation at the only consumer | The old B launch's partner right has no effect except through A: B is M only for owner-origin slots, A is their only origin and their only sequencer, and an acceptance counts only when A takes it (RC03, "revoked by A alone"). `C2` persists A's refusal of that launch's partner-role traffic. B's own `CLOSED(P)` or a fence is therefore not needed; B's lost RAM is covered by A's continuous owner-origin ledger in the `I10` equivalent, never treated as absence. | A's `I8` `CLOSED(P)` names the revoked launch, after `P` is persisted; the `I10` equivalent for that launch embeds `P`. |
| Origin choice right of each O in S | Close by issuer exhaustion | A choice right can be exercised only on an outstanding grant, and A is the only issuer. After `I6` A issues nothing more, after `I7` every slot up to the issued frontier is selected and published (except an unretained owner-origin head, whose origin is A and whose selection `L2` fixed from A's durable choice; it is published at `V1`), and after `I8` A refuses every grant, acceptance and choice under the predecessor. A later choice under the predecessor therefore names a slot that is already selected, which the slot rules ignore (or, if it contradicts the selection, quarantine as P6's contradiction rule says). This is a positive statement by the issuer, persisted with `P`; it is not silence or a timeout. A node reached by `I3` also persists `P` itself (P6's cooperative close), and a W closed through `I7`'s second route has its own `CLOSED(P)`. | A's `I8` `CLOSED(P)` (issued frontier, all published). |
| Each reader/cache view domain (at A or any other node) | Carry | P6 closes a view so that no old view serves after the successor changes the history or its sequencer. Here neither changes: the successor's selected cut (`I10` `Selected`) extends A's published history at `I7` without rewriting any slot, the only slot whose selection is new (an unretained head) was never published or visible, and the manifest's `Frontend` keeps A's generation. A view of a prefix of the successor history stays correct. Its pending writes are origin requests, which `I6` holds as `QUEUED` or `BUSY` and the successor grants. A view at a node that cannot reach A keeps reading its prefix, and its writes are refused after install by authority mismatch (RC03). | A's `I8` `CLOSED(P)` carries the statement "published history through the issued frontier is a prefix of the successor cut; frontend generation unchanged"; the gate checks it against `I10` and `I2`. |

**Positive close.** P6's "positive only" rule holds: every record above is a
persisted acknowledgement bound to `P` (A's `CLOSED(P)`, a W's `CLOSED(P)`, or
an `I3` acknowledgement), never silence, a dead socket or a deadline. "Close by
revocation" and "close by issuer exhaustion" are new forms of positive close,
allowed only for `PARTNER` and only while the same A launch stays continuous;
a lost continuity abandons the attempt for `SEQUENCER`, which uses P6 as
written. "Persist before acknowledge" holds: A sends `CLOSED(P)` only after
`P` is synced for every volume (RC01 P1).

**Serving gate.** For `PARTNER`, the successor's serving gate opens (`V1`)
only when every inventory entry has its close or carry record bound to `P`,
all `P_k` share one `Transition`, A's carry statement matches the installed
manifest (`Frontend` unchanged, `I10` `Selected` at or above A's published
slot at `I7`), and `INSTALLING` completed for the same manifest. As in P6,
nothing else opens it.

**Per-participant steps and failpoints.** The 14 per-participant steps of
`PARTNER` are `D3`, `D4`, `C2`, `M2`, `M3`, `M4`, `I6`, `I7`, `I8`, `I9`,
`I10`, `I2`, `I3` and `V1`; they add the two participant failpoints per
instance. The other 9 (`D1`, `D2`, `D5`, `C4`, `S3`, `L2`, `M1`, `I1`, `I4`)
have none. Each of `I6`–`I10` has the four controller failpoints like any
step. In particular `I6.participant-after-persist` is "A stopped all grants
and crashed before the acknowledgement": A lost continuity, so a `SEQUENCER`
attempt supersedes, and its `D3` gate is monotonic above A's `quiesce` gate.

**Supersession.** A superseding attempt adopts every `PARTNER` effect as
written under "Losing after the reservation": A's `partner` and `quiesce`
gates, the `C2` revocation and any `I8` promises stay, and only `V1` of the
installing attempt reopens grants. A superseding `PARTNER` attempt after `I6`
therefore runs with all grants of the closure already stopped. A `SEQUENCER`
attempt reserves above every superseded reservation, so its promises exceed
any `I8` promise.

**Walk-through 1: B crashes, A continuous, no unretained head slot** (the
review round-3 scenario). The head slot at B's loss is none, a W slot, or an
owner-origin slot whose RESULT acceptance B had already sent. A enters
`WAITING(partner-transition)` with owner-origin grants stopped; W+A slots keep
running. `D1` finds the closure; `D2` reserves without a grant; `D3`
confirms A's owner-origin gate, A's continuity and the head class "none or
retained"; `D4` flushes
A's owner-origin frames; `D5` rechecks. `C2` makes A refuse the crashed B's
launch; `C4` and `S3` complete from that acknowledgement; `L2` resolves
nothing. `M1` picks A and B' (C in the lab) with boundary k; `M2`, `M3` and
`M4` make the cut up to k durable on A and C while W+A slots k+1 … keep being
published. `I6` stops all grants with issued frontier f. `I7` has no instance,
or waits for an outstanding W slot f to be chosen and published. `I8` raises
A's and C's floors, and A's `CLOSED(P)` closes its grant gate, binds B's
revocation to `P`, closes every choice right by issuer exhaustion and carries
the views; `I9` seals A's owner-origin report; `I10` writes the
equivalent for B's ledger and both recoveries, with slots k+1 … f covered by
their W sources. `I1`–`I4` install and activate; the crashed B node does not
block `I3`. `V1` reopens all grants. All grants stop only from `I6` to `V1`,
no guest is stopped and no view is invalidated; A's grant gate and the choice rights close only at `I8`, when nothing is outstanding.

**Walk-through 2: unretained head slot.** B is lost while the head slot h is
owner-origin and unretained: A has no durable choice (A appends a DECLINE), or
A's COMMIT has no B CHOICE acceptance, or h is selected but B's RESULT
acceptance is missing. A stops grants of all origins at entry. `D3` reports
the head class and the all-origin scope; `D4` flushes h's choice. `C2`, `C4`
and `S3` as in walk-through 1. `L2` resolves h from A's durable choice
(NO_EFFECT, the COMMIT with its fixed result, or the kept selection with its
result). `M1` sets the boundary to h − 1, since nothing was published after
it; `M2` and `M3` make the cut up to h − 1 and h's grant, fragment, choice and
result durable on A and B'. `I6` is a no-op above the existing gate (issued
frontier h); `I7` has no instance because h is owner-origin. `I8`–`I10`
persist the promises, seal A's report and write both recoveries with h's
recovery selection. After `I1`–`I4`, `V1` publishes h with that selection,
sends its reply (and the replies of same-ID retries), and resumes. If no B' is
eligible, `M1` waits in `WAITING(partner-unavailable)` with all grants stopped,
as the head-slot rule says.

No model or runtime check was run for this subsection.

#### SN04 implementation decisions

Status: task SN04 of the layer-3 split, 2026-12-13, pre-zq3. Each item is
**decided 2026-12-13 under the owner's delegation; the owner may override.**

- **Step sets.** `transition.StepsFor(trigger)` returns the 26
  `SEQUENCER`/`COLD` rows (`Steps`) or the 23 `PARTNER` rows
  (`PartnerSteps`, `I6`–`I10` before `I1`). `StepByCode` knows all 31 rows.
  `Store.Load` fails closed (`ErrCorrupt`) on a record whose step is outside
  the header's trigger set.
- **Evidence classes.** `PARTNER` `C2` and `S3` complete from A's
  acknowledgement (6) alone. `I6` and `I8` need an acknowledgement (6), `I9`
  and `I10` a frame (1). `I7` needs a frame or an acknowledgement (1 or 6):
  the head's publication, W's sealed report, or, without an instance, the
  `I6` acknowledgement.
- **I7 form.** `I7` has at most one instance; more is an action defect. With
  no instance its INTENT, COMPLETE and HOLD records carry no `Instance`, which
  the codec allows for code 103 only. The action must derive the instance
  from the recorded `I6` evidence; if the answer changes after an `I7` INTENT
  of the other form, the step holds `NEEDS_OPERATOR(origin-close-instance)`,
  and a log holding `I7` INTENT or COMPLETE records of both forms fails
  closed on load.
- **RC12 actions.** `Materialize` and `Install` implement the
  `SEQUENCER`/`COLD` scopes only and refuse every `PARTNER` request with
  `ErrPlan`, since RC02b's `M1` (A' = A), `M4` (B' only) and `I6`–`I10`
  differ. `PARTNER` participant actions for real nodes are left to W1.
- **Coordination.** `Reserve` accepts trigger 2 (`D2` as written), and an
  attempt record with trigger 2 decodes; `Activate` is unchanged.

### Closure-wide coordination key codec

The exact keys, values and transactions are in
[Coordination](Coordination.md#closure-reservation-rc02-addendum). Summary:
reserve (`D2`) is one transaction that compares the policy revision and, for
every member volume, the grant revision, the reservation revision and
configuration absence, plus the absence of `transitions/<attempt>`. It writes
each member's reserved successor history (fresh configuration UUID, both
counters incremented) into `configurations/<uuid>` and `reservations/<volume>`,
and the immutable attempt record. It writes **no grant**: the prospective A is
not known until `M1`. Activation (`I4`) is one transaction that compares the
attempt's reservations and the unchanged grant revisions, then writes each
member's successor grant (owner = the manifest's `Sequencer`, history = the
reserved one) and `activations/<volume>`. The
G-06 pointer (b) is `activations/<volume>`. A reservation still authorizes
starting the transition only.

### Forwarded report and transition manifest

`OriginCloseReport` requires `Reporter.Node == Origin.Node`, and a frame's
creator node equals its stream origin, so a recovery participant cannot store
another node's report in its own stream. Kind 17 `ForwardedReport` encloses the
exact original report frame, as `OriginFragment` encloses a grant, and keeps the
original creator bytes. Kind 18 `TransitionManifest` is the authenticated
recovery manifest of the [evidence table](#all-origin-recovery-unit-and-evidence):
it binds the successor authority, the promise, the reservation, both
`NormalRecovery` copies, the reports and the exclusions. Exact fields and
validation are in [Normal format](Normal-format.md#transition-kinds-17-and-18-rc02-addendum).

Options considered for the forwarded report: (1) copy the reporter's stream
into `replica-v3/`. Rejected: a copy must be contiguous from sequence 1, and a
report deep in a stream would drag the whole prefix. (2) Relax
`Reporter.Node == Origin.Node`. Rejected: it changes a 3.0 rule and loses who
created the bytes. (3) **Chosen:** an enclosing kind.

### Admin status fields

The transition exposes `wait_reason`, `source_replica`, `bytes_remaining` and
`operator_needed`, defined in
[Administration](Administration.md#transition-status-fields-rc02). Admin 1.0
emits none of them today; W1 wires RC09's `Status`.

### Open after RC02

Not decided here: promise persistence and the per-domain close handshake
(RC01), including the promise content at `C1`: `TransitionPromise.Exclusions`
is `min=1` in the 3.0 codec, but `C1` sends the promise before any `C2`/`C3`
close or exclusion exists, so RC01 must define what it lists at that point
(for example the predecessor attempts' exclusions, or a revised promise after
`C4`); the pair rule and returning owner (RC03), loss and evidence reports
(RC04), retention and closure checkpoints (RC05), and G-08 (mounted cache
domains). The `PARTNER` scoping is decided in
[RC02b](#partner-trigger-step-scoping-rc02b). No model or runtime check was run
for this addendum.

### RC09 controller skeleton decisions

Status: task `mz4` (RC09), 2026-12-12. `internal/recovery/transition`
implements the controller record codec (pinned by hand-assembled golden
vectors), the `attempts/` and `volumes/` logs on `vfs`, and a controller that
runs the step list above against six phase-action interfaces (Discoverer,
Closer, Surveyor, Selector, Materializer, Installer). No participant, etcd,
broker or serving path is wired; `Status` is not emitted (W1). RC09 found
these gaps in the addendum and decided them; each is **decided 2026-12-12
under the owner's delegation; the owner may override.**

- **Completion of a per-participant step.** No instance-less record marks it:
  it is complete when every instance the action names at that moment has a
  COMPLETE. A step whose action names no instance is vacuously complete and
  writes nothing; after a restart the action is asked again.
- **Decision steps with no listed evidence class.** `C4`, `S4`, `S5`, `L1` and
  `L2` may complete with empty evidence (for example `S4` when no report is
  missing), but only after the action's `Verify` accepts it. Every other
  step's row is read as evidence groups: every item must be of a class the row
  names, and every group needs at least one item. Classes joined by "or" form
  one group; a row that needs several kinds of evidence has one group per
  kind. So `C2` needs an acknowledgement (6) and the old-authority frame ref
  (1); `M2` and `M3` need a frame ref (1) and the receipt acknowledgement (6);
  `I5` needs an attestation (3 or 4) and a barrier acknowledgement (6). `C3`
  (6 or 4), `D4` (1 or 6, the lost-RAM statement) and `S3` (3 or 4) are single
  groups of alternatives; `D5` needs class 2. Each item's locator must also
  have the shape of the evidence table: class 1 nonempty, classes 2 and 3
  empty, class 4 exactly 16 bytes, class 5 at least one key byte plus the
  8-byte revision, class 6 exactly 32 bytes.
- **Evidence check before COMPLETE.** The controller rejects evidence outside
  the step's classes as an action defect (not a hold, not retried) and calls
  `Verify` before writing COMPLETE. Fresh evidence that does not verify is
  `WAITING(evidence:<ID>)`. Recorded evidence that no longer verifies after a
  restart is `QUARANTINED(evidence:<ID>)`, because the step cannot be redone.
- **Re-verification on resume.** A restarted controller re-verifies every
  COMPLETE of the log, in log order, before it runs any step.
- **Volume ownership.** `Create` writes the ATTEMPT record, then one volume
  INTENT (`Attempt` = this attempt) per member. A member whose current owner is
  live is refused unless the header lists the owner in `Supersedes`; then a
  SUPERSEDED record naming the old attempt precedes the new INTENT. The owner
  is the attempt of the last volume INTENT, unless that attempt's own log ends
  in FINISHED or SUPERSEDED. A loaded attempt that finds a SUPERSEDED naming
  it in a member's volume log writes SUPERSEDED in its own log and never acts.
  `Load` completes a claim interrupted by a crash.
- **D1 membership.** `D1`, like `D5`, compares the discovered members with the
  header written at ordinal 1; any difference supersedes the attempt (the
  caller starts a new attempt with the discovered closure). The
  comparison runs only on a completing answer: a held `D1` or `D5` (for
  example `WAITING(discovery)`) carries no members and stays held; duplicate
  members in an answer are ignored.
- **PARTNER hold record.** Withdrawn by SN04 (2026-12-13): a `PARTNER`
  attempt runs the RC02b steps and writes no `WAITING(partner-steps)` HOLD.
- **Log full.** The hold `NEEDS_OPERATOR(step-log-full)` is in memory only,
  since its HOLD record would exceed the cap.
- **Torn tail.** A crash inside a record write (file and directory entry
  synced, body not) leaves a torn last record, and the log then fails closed
  as the layout requires. RC09's crash test crashes only between records, so
  RC13 must exercise this path.
- **In-memory supersession.** Supersession by another attempt on the same
  node is noticed at `Load`; a still-running attempt learns it from a
  participant's refusal of its lower promise.
- **Status.** A finished attempt reports `state` `SERVING` with phase
  `SERVING` and step `V1`; a superseded attempt reports `transition` `null`
  and `wait_reason` `superseded`.

### RC12 materialize and install decisions

Status: task `rz4` (RC12), 2026-12-12, pre-zq3. `internal/recovery/transition`
implements the `MATERIALIZING` and `INSTALLING` actions (`Materialize` for
`M1`–`M4`, `Install` for `I1`–`I5` and `V1`, `InstallLocal` for the `I3`
participant side) against participant interfaces; `internal/journal/record`
implements kinds 17 and 18; `sequencer.SeedReplacedA` is the replaced-A seed.
Nothing is wired to a real participant, etcd or broker. The `PARTNER`
steps `I6`–`I10` were added to the controller later by SN04; these RC12
actions refuse `PARTNER` requests. Each item below is **decided 2026-12-12
under the owner's delegation; the owner may override.**

- **Kind 16 hole.** `NormalRef.Kind` widens to 1–18; 16 (reserved by RC01)
  stays undefined: no payload decodes as 16 and a ref naming it is refused.
- **Graph rules as a separate entry point.** `VerifyTransitionManifest` takes
  the two manifest frames, the successor and every predecessor authority and
  the named frames as explicit inputs; `ResolveForwarded` lets a kind-17
  frame stand for its `Original`. `VerifyNormalGraph` is unchanged.
  `NormalAuthority` carries no term, so the manifest graph rule checks
  epochs only (each common volume's successor epoch exceeds the
  predecessor's and equals `Promise.Epoch`, RC01 G-P3); term order stays the
  promise store's rule (P2).
- **Actions read earlier evidence from the log.** The pair, the recovery
  refs, the successor hash and the reservation are read from the attempt
  log's COMPLETE evidence, so a restart rebuilds identical requests. `M1`
  records the pair as two class-6 items, one per member: the locator is the
  member's actual launch, the digest binds the role and both launches.
- **`M1` eligibility.** A candidate (RC03 ranking, best first) is eligible
  when its actual incarnation answers, it is RecoveryReady and it reports
  every durable prefix the closure recorded for that node at least as long.
  The recorded floor is keyed by node: a different disk identity never
  resets it, so a shorter disk with a new UUID is never eligible; a new disk
  identity with the recorded prefix intact stays eligible (`M2`/`M3` write
  the complete graph anyway). The first two eligible candidates on distinct
  nodes are A and B; otherwise `WAITING(pair-unavailable)`. A recorded pair
  on one node is `QUARANTINED(pair-not-distinct)` at `M2`/`M3`.
- **Durable receipt.** `M2`/`M3` complete only from a receipt of the exact
  incarnation chosen at `M1` that lists every graph ref and the node's own
  kind-10 frame as durable (read back). Received or applied maxima are never
  consulted: a receipt without the refs is `WAITING(receipt:<ID>)`.
  Verification re-reads the receipt by key; a missing receipt never verifies.
- **`M4` digests.** The second member to complete must report the digest
  the first recorded; otherwise `QUARANTINED(view-mismatch)`.
- **`I1`.** The successor input (built by the caller from the `D2`
  reservation with `M1`'s pair) must name `M1`'s A and B, keep the cluster
  and recovery generation, list exactly the header's predecessors, have a
  promise closing one of them, and pass the epoch rule above; otherwise
  `NEEDS_OPERATOR(successor-authority)`.
- **`I2` manifest content.** `Transition` is the promise's transition;
  `Reservation` and `ReservationRevision` are the digest and locator
  revision of the `D2` class-5 item whose key ends in
  `transitions/<attempt>`; `Recoveries` are the `M2`/`M3` frame refs;
  `Frontend` is derived from the attempt (`FrontendFor`), so every retry
  names the same generation.
- **`I3`.** `InstallLocal` refuses an installation that does not name the
  node's exact launch (a restarted node is a new incarnation), then installs
  the authority (the RC07 floor refuses one the node's durable promise
  closes, which is how "matching promise" is checked), then calls
  `authz.ExpectIncarnation` for every other expected launch outside A and B.
  At a replaced A (no predecessor names its launch as sequencer) it calls
  `sequencer.SeedReplacedA` with the recovery's sources (only origin-held
  prefixes count; the longest per stream; a fresh Machine only, except that
  an identical re-seed while the Machine holds nothing else is a no-op, so
  an `I3` retry after a lost answer completes; review round 1) and
  re-seeds `verify.Trust` only with a cut of the successor authority. A
  fresh successor's grants start at serial 1 without predecessor, so its
  verifier starts with no trusted cut, and a predecessor's cut is refused.
- **`I4`/`I5`/`V1`.** The activation read must name `M1`'s A as owner. `I5`
  holds `QUARANTINED(frontend-not-fresh)` if the derived generation equals a
  predecessor's, and completes from a class-3 attestation plus an
  acknowledgement binding the generation and launch. `V1` completes from an
  acknowledgement binding the member's own `I2` manifest ref. An answer
  from another incarnation is `WAITING(answer:<ID>)`; a new-S node without
  an expected incarnation is `WAITING(incarnation:<node>)`.

Open after RC12: wiring to real participants and the coord client (W1),
`PARTNER` participant actions for real nodes (SN04 added `I6`–`I10` to the
controller only), splitting oversized reports, and `S2` writers of kind 17.

## Promise persistence and positive domain close addendum (RC01)

Status: specification addendum, task `dz4` (RC01 of the recovery split, dr3
scope), 2026-12-12, revised after review round 1 (common transition counters
P1a, one promise per predecessor P1b, etcd counter floors P1c, predecessor
resolution, floor-before-report order, fence request withdrawal in P7).
**Partly implemented:** P1, P1c, P1d (task v15), P2, P3 and the P5 authorizer gate by RC07
(`internal/recovery/promise`, `authz.SetPromiseFloor`; see
[RC07 implementation notes](#rc07-implementation-notes)); P6 and P7 by
RC08 as a not-wired machine with simulator scenarios only
(`internal/recovery/fence`; see
[RC08 implementation notes](#rc08-implementation-notes)); P4 is
unimplemented. Every decision below, including those revisions, was
**decided 2026-12-12 under the owner's delegation; the owner may override.** It follows
[Architecture](../Architecture.md),
[Cluster and ownership](../Cluster-and-ownership.md#coordination-without-per-operation-etcd-access),
the [multi-writer review](../reviews/20261030-multiwriter-review.md) and the
[task reconciliation](../reviews/20261030-task-reconciliation.md) row `dr3`
("durable promises and positive fencing covering all admitted
origin/reader/cache domains; etcd grant or timeout alone never stops stale
local/cached I/O"). It changes no existing record kind, byte, golden or
serving-path code. The v1 rules it replaces for all-origin use are
[Promise and history-selection rules](#promise-and-history-selection-rules)
(first two paragraphs) and the gating paragraph of
[Explicit serving authority](#explicit-serving-authority-no-clock-lease-assumption);
both stay as historical v1 text. The simulator definitions of F01, F02 and
F04 are in [Simulation](Simulation.md#takeover-fault-scenarios-f01-f02-f04-rc01).
The implementation owners are RC07 (promise store and stale-incarnation
rejection) and RC08 (close/serving gate machine and the three sim scenarios).

### Where a participant persists its promise (P1)

The `CLOSING` row says "persist nondecreasing transition promises before
acknowledging close" but names no site; the only exact rules are v1's.

Options considered:

1. **Own origin stream** as a new normal kind 16. Rejected. A promise covers
   a closure, while a stream is per volume and per epoch directory, so the
   promise would land in a stream of the authority it closes. Stream frames
   are contiguous from 1, capped at 4096 per instance and cannot be released
   until `8r3`; a node that holds no stream for some member would need one
   just to promise. Replicating the frame gives no rollback protection either:
   a restored pool rolls the stream back together with everything else.
2. **Both, with the stream as the authoritative copy.** Rejected for the same
   reasons.
3. **Chosen: the node's control root is the acceptance site; the stream holds
   evidence copies only.** The control root already holds the
   installed-authority candidate (G-06) and the exclusion attestation, outside
   payload directories, and the v1 rule "load the highest durable promise
   before network acceptance" needs a local site read before any session
   opens. The participant's sealed `OriginCloseReport` (and a
   `ReportEquivalent` written for it) already embeds the exact
   `TransitionPromise`; that copy is survey evidence, never the floor source.
   RC07 therefore adds **no** kind-16 record.

**Store layout.** One directory per volume and recovery lineage:
`promise-v1/<cluster>/<recovery-generation>/<volume>/` in the control root.
Each accepted promise is one exclusive, never-rewritten file
`p<epoch20>-<term20>.hfsp`. Its bytes are a store-level envelope, not a
normal record, in the style of `HFSNSEAL` and `HFSNEXA`:

| Offset | Size | Field | Rule |
| ---: | ---: | --- | --- |
| 0 | 8 | magic | `HFSNPRM\0` |
| 8 | 2 | major | 1 |
| 10 | 2 | minor | 0 |
| 12 | 4 | reserved | 0 |
| 16 | 4 | total length | 24 + body + 4 |
| 20 | 4 | body length | 48 + promise length |
| 24 | 16 | `Cluster` | nonzero; equals the directory |
| 40 | 16 | `RecoveryGeneration` | nonzero; equals the directory |
| 56 | 16 | `Volume` | nonzero; equals the directory |
| 72 | n | promise | the exact canonical normal3 field encoding of `TransitionPromise` (same rules as a record body, no record envelope) |
| end − 4 | 4 | CRC32C | Castagnoli, over every preceding byte |

`Epoch` and `Term` in the file name must equal the decoded promise. Decoding
accepts only exact canonical bytes. The file and its parent directory are
synced before the participant acknowledges anything that depends on the
promise. A partial or undecodable file, or a name that does not match its
bytes, puts that volume in `QUARANTINED`; it is preserved and never repaired
automatically. RC07 may delete a strictly lower file of the same kind only
after the higher file and its parent are synced. The volume's floor is defined
in P1c below.

**Transition counters (P1a).** A promise's `Epoch` and `Term` must be
comparable with the per-volume etcd grants (`coord.Grant.History.Epoch` and
`CoordinatorTerm`), because P3 learns floors from those grants. Today the
allocator raises each volume by one from that volume's own floor, so the
counters of the volumes of one closure can differ. A single promise counter
pair can then not be checked against each volume. RC01 therefore fixes:

- One transition allocates **common counters** for every volume of every
  predecessor authority it closes: `E = 1 + max(History.Epoch)` and
  `T = 1 + max(History.CoordinatorTerm)` over all those volumes' current
  grants (and their policy floors). Every member's new grant records exactly
  `(E, T)`, and every promise of the transition carries `Epoch = E` and
  `Term = T`. Each successor `NormalVolume.Epoch` equals `E`.
- Because every member is raised to the closure maximum, a later transition
  over any subset or superset again exceeds every floor it meets.
- **Obligation on RC10 (closure-wide reservation, spec gap 4) and the RC02
  key codec:** the closure allocation must take this common floor as an input
  and write all member grants in one etcd transaction. Until then, a
  multi-volume transition cannot be allocated; single-volume transitions
  already satisfy the rule with today's `Allocate`. Task `nz4` (RC10)
  meets this obligation: `coord.Reserve` gives every member the common
  `(E, T)`, and `coord.Activate` writes all member grants in one transaction.

**One promise per predecessor (P1b).** A transition may close several
predecessor authorities at once (a closure join; `NormalRecovery.Predecessors`
is a list). It then issues **one `TransitionPromise` per predecessor
authority**. All of them share `Transition`, `Epoch`, `Term` and
`RegistryRevision`; they differ in `PredecessorAuthority` and `Exclusions`.
A volume belongs to exactly one predecessor authority, so every volume gets
exactly one promise from the transition, and no two promises of one
transition ever meet at the same volume floor.

**Volume scope.** A participant applies a promise to every volume of its
predecessor authority and writes one file per volume. It acknowledges only
after all of these files are synced. A crash between files leaves some
volumes raised and others not; that is safe, because raising is monotonic,
and a retry writes identical bytes (idempotent).

**Resolving the predecessor.** A `TransitionPromise` names neither a cluster
nor a generation. The participant resolves `PredecessorAuthority` to a
`NormalAuthority` it retains (its installed authority or a retained
predecessor, as exact `HFSNOBJ` bytes in the control root) and takes
`Cluster`, `RecoveryGeneration` and `Volumes` from it. If the hash is unknown
locally, the participant refuses with `UNKNOWN_PREDECESSOR`, unless the close
request carries the exact `HFSNOBJ` authority object. It accepts that object
only if its payload hashes to `PredecessorAuthority`, its `Cluster` and
`RecoveryGeneration` equal the node's own, and the node is in its `Admitted`;
it then retains the object and proceeds. Supplying an authority can only
raise floors, never lower them.

**Counter floors from etcd (P1c).** etcd grants carry counters, not promise
bytes, so the store holds a second entry kind. A counter floor is the file
`c<epoch20>-<term20>.hfsc` in the same volume directory, written exclusively
and synced like a promise file:

| Offset | Size | Field | Rule |
| ---: | ---: | --- | --- |
| 0 | 8 | magic | `HFSNPRC\0` |
| 8 | 2 | major | 1 |
| 10 | 2 | minor | 0 |
| 12 | 4 | reserved | 0 |
| 16 | 4 | total length | 24 + 112 + 4 |
| 20 | 4 | body length | 112 |
| 24 | 16 | `Cluster` | nonzero; equals the directory |
| 40 | 16 | `RecoveryGeneration` | nonzero; equals the directory and `History.Generation` |
| 56 | 16 | `Volume` | nonzero; equals the directory and `Grant.Volume` |
| 72 | 16 | `Configuration` | `History.Configuration` of the grant |
| 88 | 8 | `Epoch` | `History.Epoch`, at least 1 |
| 96 | 8 | `Term` | `History.CoordinatorTerm`, at least 1 |
| 104 | 8 | `GrantRevision` | etcd revision of the grant (`Allocation.Revision`), at least 1 |
| 112 | 8 | `PolicyRevision` | `Grant.PolicyRevision` |
| 120 | 16 | reserved | 0 |
| end − 4 | 4 | CRC32C | Castagnoli, over every preceding byte |

The same canonical-decode, naming and quarantine rules as for promise files
apply. The volume's **floor** is the pair (highest promise file, highest
counter file). Its **effective counters** are the larger `(Epoch, Term)` of
the two; because both counters rise together in every allocation, the two
pairs are never crossed in a valid store, and a crossed pair quarantines the
volume.

**Retirement at kind 19 (P1d).** *Decided 2026-12-13 under the owner's
delegation (task v15, scope revised in review round 1); the owner may
override.* A floor closes only authorities below it, so it cannot close a
superseded authority whose restored registry reissues grants at or above the
floor
([S02](Backup-policy.md#stale-clients-after-an-older-coordination-restore)).
A node that installs a kind 19 therefore retires what that record
supersedes on this node: **the volumes of each predecessor authority the
record names**, in the node's generation.

Scope. A kind 19 is per closure, while one node generation is shared by
every closure the node serves. The retirement is therefore per volume, not
per generation: a volume belongs to exactly one predecessor authority
(P1b), so another closure's volumes, authorities and promises on the same
node and generation are untouched. An authority of the node's generation
that contains at least one retired volume is refused as a whole, so a
restored registry cannot reopen a retired volume by reissuing it under
another closure or next to other volumes.

The retirement is one exclusive, never-rewritten file `retired.hfsr` in the
volume directory, next to that volume's promise and counter files, written
and synced like a promise file:

| Offset | Size | Field | Rule |
| ---: | ---: | --- | --- |
| 0 | 8 | magic | `HFSNPRR\0` |
| 8 | 2 | major | 1 |
| 10 | 2 | minor | 0 |
| 12 | 4 | reserved | 0 |
| 16 | 4 | total length | 24 + 96 + 4 |
| 20 | 4 | body length | 96 |
| 24 | 16 | `Cluster` | nonzero; equals the directory |
| 40 | 16 | `RecoveryGeneration` | nonzero; the superseded authority's generation; equals the directory |
| 56 | 16 | `Volume` | nonzero; equals the directory |
| 72 | 16 | `Successor` | nonzero; the kind 19's `NewGeneration`; differs from `RecoveryGeneration` |
| 88 | 32 | `Loss` | SHA-256 of the exact kind-19 frame; nonzero |
| end − 4 | 4 | CRC32C | Castagnoli, over every preceding byte |

The node accepts a retirement only from a frame that decodes as a kind 19 of
its cluster, starts another generation and names, among its `Predecessors`,
an authority of the node's own generation that the node resolved as for a
promise; it is called once per such predecessor. The graph and approval
checks of the kind 19 stay with the installer. Order: every volume's file
and directory are synced **before** the successor authority counts as
installed; a node that finds the kind 19 again after a crash repeats the
call, and volumes that already hold the same frame are skipped. From the
durable entry on, the node refuses every grant, acceptance, choice, receipt
and promise under any authority of its generation over that volume,
whatever its epoch, and needs neither a complete startup floor nor a grant
read to do so. The volume's floor stays as it is. A retirement entry that
does not decode, or does not match its directory, quarantines the volume
like any other damaged entry, which refuses at least as much.

A different kind 19 for an already retired volume is refused, nothing is
written for any volume of that predecessor, and the first entry stays. A
correct run never asks for this: `L2` reserves the closure exclusively for
one transition, `L6` writes that transition's frame once (a re-run reads it
back), and from `L2` on the old generation can never be reopened, so no
second loss transition can name the same predecessor. If it happens anyway,
two loss records claim the same predecessor; that `L7` stops, the volume
stays retired (safe), and the operator must resolve the two records before
anything is installed. No automatic route replaces a retirement.

**Order (P2).** Promises are comparable only within one
`(Cluster, RecoveryGeneration)` lineage, resolved as above. For a candidate
`N` against the floor of one volume, with effective counters `(Ef, Tf)`:

| Relation | Outcome |
| --- | --- |
| `N` is byte-identical to the highest promise file | Duplicate: succeed without a new file. |
| `N.Epoch > Ef` **and** `N.Term > Tf`, and `N.RegistryRevision` is at least the promise file's | Accept: write and sync, then acknowledge. |
| `(N.Epoch, N.Term) = (Ef, Tf)`, the highest entry is a promise file, bytes differ | Conflict: refuse and report both promises; the attempt goes to `QUARANTINED`. |
| `(N.Epoch, N.Term) = (Ef, Tf)`, the highest entry is a counter file | This is the attempt that etcd allocated while the node had not yet promised (or lost the promise to a restore). Each volume is checked against **its own** grant and floor entry: for every volume `v` of `N`'s predecessor authority, a fresh linearizable `GetGrant(v)` must return exactly `(N.Epoch, N.Term)` (the common counters of P1a), and, where `v`'s highest entry is a counter file, that grant's `Configuration` must equal **that** file's `Configuration`. Every allocation reserves a fresh configuration per volume, so configurations are never compared across volumes. If every volume passes, write the promise file for every volume. etcd serializes allocation, so only one attempt can hold those counters for those configurations. If any volume fails, refuse with `SUPERSEDED` and write nothing. Decided 2026-12-12 under the owner's delegation (review round 2); the owner may override. |
| Anything else (lower, crossing such as higher epoch with lower or equal term, or a lower registry revision) | Refuse with `SUPERSEDED(Ef, Tf)`; the proposer's attempt must rediscover. |
| `Ef` or `Tf` is `2^64 − 1` | No further promise is possible in this lineage: `NEEDS_OPERATOR`, recovery only through an authorized new generation. Counters never wrap. |
| `N` resolves to a different recovery generation | Not comparable: refuse. A new generation enters only through the separately authorized loss/emergency route, never as an ordinary promise. |
| A volume of `N`'s predecessor authority is retired (P1d) | Refuse, whatever the counters; nothing is written for any volume. |

Both counters must rise strictly, matching "epochs/terms greater than every
validated promise in that lineage" in the v1 text. Acceptance and promise
persistence share one serialized state machine per node, as in v1: an
acceptance that wins the race is in the report; a promise that wins refuses
every later acceptance under the predecessor authority. A counter floor has
the same refusing effect: the node refuses every grant, acceptance, choice
and receipt under any authority whose `NormalVolume.Epoch` for that volume is
below `Ef`.

**Write order.** The floor file and its parent are synced **before** a close
report or equivalent that embeds the promise is appended to the node's
stream. So a crash between the two leaves the root ahead of the stream, never
behind it, and the stream-above-root check in P3 fires only on real damage.

**Load before accept, and no rollback (P3).** At startup, before the
recovery-only handshake or any session is admitted, the node loads every
floor and computes the startup floor per volume from:

1. its control-root floor (promise and counter files);
2. the `Promise` of every close report and equivalent in its own verified
   origin streams (the evidence copies);
3. the latest grant of that volume in etcd, read with linearizable
   `GetGrant` once in `STARTING` (next to the G-06 (b) read). The grant is
   never below the activated authority, because activation follows
   allocation, so the activation registration adds nothing above it.

If (2) exceeds (1), the control root was damaged or rolled back on its own
(the write order rules out a crash). The volume goes to `QUARANTINED`,
because the same root holds the installed authority. If the counters of (3)
exceed the effective counters of (1), the disk was restored to an older state
or the node missed a transition while offline. The node writes a **counter
floor** (P1c) from that grant, treats every older authority as closed and
continues only as a recovery-only participant. It never invents promise
bytes. etcd is outside the storage rollback domain (an etcd snapshot restore
is S02 and needs a new generation). If etcd is unreachable, the startup floor
cannot be completed and the result is `WAITING(coordination)`. No
old-authority grant, acceptance, choice or receipt is accepted while the
floor is incomplete. So restoring an older local disk never establishes a
lower promise, as the v1 rule requires.

**Checkpoints.** The v1 text has checkpoints and replacement catalogs retain
promised floors. Here the control-root store is outside every checkpoint,
trim and replacement domain: no checkpoint install, trim or restore reads,
lowers or replaces it. Whether the all-origin closure checkpoint manifest
also embeds floors as evidence is left to RC05 (closure checkpoint layout).

### Graph rule for promise monotonicity (P4)

`VerifyNormalGraph` currently checks no promise relation
([Normal format](Normal-format.md#sources-recovery-and-local-storage-seam)).
RC07 adds these rules over every `TransitionPromise` value embedded anywhere
in the graph (in `NormalRecovery` reports and equivalents, and in any later
kind that embeds one):

- **G-P1 One transition, one promise per predecessor.** Inside one
  `NormalRecovery`, every `Reports[i].Promise` and `Equivalents[j].Promise`
  shares one `Transition`, `Epoch`, `Term` and `RegistryRevision` (P1b).
  Promises with the same `PredecessorAuthority` are byte-identical. Every
  entry of `Predecessors` is named by at least one report or equivalent
  promise, so no predecessor is left unclosed.
- **G-P2 Predecessor binding.** Each promise's `PredecessorAuthority` equals
  `NormalAuthorityHash` of one entry of the record's `Predecessors`, and its
  `RegistryRevision` is at most `Authority.RegistryRevision`. Every
  predecessor has the same `Cluster` and `RecoveryGeneration` as `Authority`.
- **G-P3 Common counters.** For every volume of `Authority.Volumes` that is
  also in a predecessor's `Volumes`, the successor's `NormalVolume.Epoch`
  equals the promise `Epoch` (P1a) and is strictly greater than that
  predecessor's `NormalVolume.Epoch`.
- **G-P4 Pairwise order within one counter lineage.** A normal graph never
  spans two recovery generations: an embedded promise whose predecessor
  authority is in the graph with another `RecoveryGeneration` fails. Counters
  are per-volume lineages (P1a makes them common only inside one
  transition), so order is required only between **related** promises:
  - For **any** two embedded promises: the same `Transition` and the same
    `PredecessorAuthority` require identical bytes; the same `Transition`
    requires the same `Epoch`, `Term` and `RegistryRevision`.
  - Two promises with different `Transition` are **related** when their
    predecessor authorities (resolved in the graph) directly share a volume
    UUID, or when the recovery of one is an **ancestor** of the recovery of
    the other through G-P5 links: R1 is an ancestor of R2 when R1's
    `Authority` is among R2's `Predecessors`, or among the `Predecessors` of
    an ancestor of R2. Relatedness is not transitive beyond that: two
    recoveries that are only both ancestors of one join (siblings) stay
    unrelated.
  - Related promises must have both `Epoch` and `Term` strictly ordered in the
    same direction: equal counters or a crossing pair (one higher epoch, the
    other higher term) fail.
  - Unrelated promises are left unordered. Two independent closures may each
    hold a promise at the same counters with different `Transition`, or at
    crossing counters, exactly as their separate volume floors in the store
    (P2) allow.

  Decided 2026-12-12 under the owner's delegation (review round 2); the owner
  may override.
- **G-P5 Chained recoveries.** If recovery R2 lists, in `Predecessors`, the
  `Authority` of a recovery R1 that is also in the graph, R2's promises are
  strictly greater than R1's under the P2 order.

Failure is a graph-verification error, like an absent edge. These rules prove
only consistency **inside the supplied graph**. Monotonicity against promises
outside the graph remains the participant store's job (P2, P3), and passing
the rules proves no sync, exclusion or activation.

### A new incarnation cannot revive old session rights (P5)

Session rights are grants, choices, memory acceptances, receipts, M and B
roles, frontend view domains and owner-read service. Each is bound to the
exact `(node, incarnation, installed authority hash)` it was issued under.

- A new incarnation starts with **no** rights. It gains them only when an
  installed authority names that exact incarnation (`INSTALLING` here, or the
  `7r3` install for a restart under continuous A). Until then it is
  recovery-only, as the R17 handshake already requires.
- Incarnation UUIDs are unordered. "Older" is defined by installation, not by
  comparing UUIDs: a peer accepts normal traffic only from the incarnation
  that its installed authority names for that node. Every other incarnation
  of the node is recovery-only or refused, including one that comes back with
  a restored control root and an old incarnation UUID. `cluster.Start` writes
  a fresh incarnation on every lifetime, so a correct node never reuses one.
- Promise floors are per node and persist across incarnations. A promise
  accepted by incarnation I1 binds I2.
- A grant issued to I1 can never be COMMITted by I2. I2 may DECLINE it only
  through the R17 seal route.
- Transport reconnect of the **same** incarnation keeps its rights only if
  that incarnation is still the one installed and its RAM was continuous. A
  paused process that resumes after a transfer (F02) still holds the same
  incarnation, but its authority hash is no longer installed anywhere that
  holds the higher promise. Its grants, choices and receipts are refused, and
  its own local frontend is closed only by positive exclusion (P6). No elapsed
  time, TTL or reconnect revives it.
- An old descriptor, handle or cached mapping opened under I1 or under a
  superseded authority fails explicitly after the transfer (stale handle or
  I/O error). It never returns data from another authority's view.

### Per-domain close handshake (P6)

The inventory is taken in `DISCOVERED`, **per predecessor authority**: for
each predecessor `Auth_k` of the transition, its S, its used A/B incarnations
and every enrolled reader/cache domain still carrying obligations under it.
A larger inventory found later restarts discovery. A domain of `Auth_k` is
closed with that predecessor's promise `P_k` (P1b); a node that serves under
two predecessors (it is in both S sets) closes each of its domains with the
matching `P_k`. `CLOSING` is complete only when every domain of every
predecessor has one **close record** bound to its `P_k`, and all `P_k` share
one `Transition`. Below, `P` stands for the `P_k` of the domain's
predecessor.

| Domain | Positive cooperative close | Close by exclusion |
| --- | --- | --- |
| **Sequencer grant gate** (old A) | A persists `P` (P1), stops new grants, reservations and publication under the predecessor, serializes after every grant already handed to its async append, flushes those frames, and replies `CLOSED(P)` with its issued frontier. | A physical fence attestation covering A's execution domain. It closes the gate but supplies no frontier: the survey then needs A's report from a recovery-only reporter on its intact disk, or complete sealed reports of all S ([replacement rule](#all-origin-transition-state-machine)). |
| **Origin choice right** (each O in every old S) | O persists `P`, waits for any in-flight local append or sync to finish (its outcome goes in the report), then refuses every later COMMIT under the predecessor. It may still write a DECLINE for a pending grant, which the report includes. It replies `CLOSED(P)`. | Fence attestation of O's execution domain, plus the replacement rule for its report. |
| **Partner memory right** (used B incarnations) | B persists `P`, stops emitting acceptances under the predecessor, serializes after pending emissions and replies `CLOSED(P)` with its retained acceptances. | Fence attestation of B's domain. B's lost RAM is then reported as lost RAM, never as absent. |
| **Reader/cache view domain** (each FUSE mount, the NFS front end by the [cache domain rule](../NFS-guest-path.md#cache-domain-rule), or a frozen retained-9p session) | The frontend barrier contract: new I/O gated, dirty mappings flushed into ordered origin requests or reported, descriptors and mappings revoked, caches invalidated, all bound to `P`, then `CLOSED(P)`. A disconnected client is still a domain to close. For the NFS front end, `CLOSED` is `Authority.Revoke` returning nil, the same single condition as `Quiesced()`: no call admitted, none left in the service, and every bound connection closed by its owner ([NFS4 result](../NFS4-result.md)); `ErrNotClosed` is not a close. | Fence attestation whose coverage encloses the domain (for example the native VM stop for a mount and its clients inside one guest). |

Rules common to all rows:

- **Positive only.** A close counts only on `CLOSED(P)` received from the
  domain, or a verified fence attestation covering it. Timeouts, dead sockets,
  silence, TTL expiry, lease loss and "detected" records (P7) are never a
  close.
- **Persist before acknowledge.** A participant replies `CLOSED(P)` only after
  `P` is synced for every volume of its predecessor (P1). The P2 table
  decides the other answers: `SUPERSEDED(Ef, Tf)` when the floor's effective
  counters are higher, so the attempt must rediscover; `CONFLICT` for a
  different promise with the same counters, so the attempt goes to
  `QUARANTINED`; `UNKNOWN_PREDECESSOR` when the predecessor authority cannot
  be resolved.
- **Idempotent retry.** A lost reply is retried with the same `P` and gets the
  same answer.
- **Fence is an input, not data.** A fence attestation is verified as in the
  native policy (signature, guard continuity, coverage of the exact launch and
  views). It closes domains; it never supplies journal data, a report or a
  frontier. Only `native-vm-stop-v1` targets are approved; any other domain
  needs a cooperative close or a separately approved fence policy.
- **Gate.** The successor's serving gate opens only when every inventory
  domain of every predecessor has a close record for its `P_k`, all `P_k`
  share one `Transition`, and `INSTALLING` completed for the same manifest. Nothing else reopens it: not etcd quorum returning, not a
  newer allocation, not elapsed time.

The close messages are conceptual inputs. RC08 models them as typed Go inputs
to the close/serving gate machine. A wire encoding, if one is needed, is
transition-manifest work (RC02), not part of this addendum.

### Detected versus fence-completed records (P7)

F04 asks to record detection and positive cache-fence completion separately.
They are two distinct durable records and are never merged:

| Record | Written by and when | Effect | Not |
| --- | --- | --- | --- |
| `AUTHORITY_UNCERTAIN_DETECTED` | Each node, in its control root, when it detects loss or uncertainty of coordination authority (watch failure, quorum loss, failed registration read). Fields: closure, installed authority hash, node launch, cause, a monotonic local ordinal and a diagnostic time. | The node gates new admissions and completions for that closure at once, keeps accepted work and writes `FENCE_REQUESTED` (below). | Not a close, not exclusion, not fence evidence. A paused process or an isolated cache can bypass the local gate. |
| `FENCE_REQUESTED` | Each node, in its control root, right after its detection record, and sent to the controller when reachable. Fields: closure, installed authority hash, node launch, the detection ordinal. | A request intent only. The controller can turn it into a broker request only under an **allocated attempt**, because a `native-vm-stop-v1` request binds a recovery UUID, the predecessor and successor vectors and controller authorization. Without quorum no attempt can be allocated, so no broker request can start from it. | Not a broker request, not a fence. |
| `FENCE_COMPLETED` | The controller, in its durable record, after it verified a fence attestation (or a cooperative `CLOSED(P)`) for one domain. Fields: domain, `P`, method (`COOPERATIVE` or `FENCED`), attestation or reply reference, and a controller ordinal. | It contributes one close record (P6). | Never written because of a detection record, elapsed time or etcd recovery. |

Lab and simulator reports print the two with their own ordinals and times.
They never derive one from the other. Reestablishing etcd quorum erases
neither. After quorum returns, a gated closure reopens under its **unchanged**
authority only when all of these hold:

1. the G-06 three-part check passes again with the same authority and
   continuous A;
2. the floor is unchanged, and a fresh `GetGrant` of every member volume
   returns exactly the volume's effective floor counters `(Ef, Tf)`, with
   `Ef` equal to the installed authority's `NormalVolume.Epoch`. A grant above
   that means an attempt was allocated meanwhile: the
   node writes a counter floor (P1c), the old authority is closed, and the
   closure continues only through the full transition;
3. the node writes `FENCE_REQUEST_WITHDRAWN` (closure, authority hash, launch,
   and the ordinal of the `FENCE_REQUESTED` it withdraws) to its control root
   and the controller records the withdrawal before the gate reopens. By (2)
   no attempt was allocated, so no broker request exists that could still
   act; a withdrawal whose controller acknowledgement is lost is retried, and
   the gate stays closed until it is recorded.

A fence request that did reach the broker belongs to an allocated attempt.
Its outcome (completed, failed or unknown) is reconciled by querying the same
durable broker operation, as the native policy requires; a completed stop
revokes that launch permanently, so such a closure never reopens under the
unchanged authority. No hard cached-read expiry is promised while management
is unavailable.

### RC01 decision summary

| ID | Decision |
| --- | --- |
| P1 | Promise floor lives in the control root (`promise-v1/…/<volume>/`): promise files `p<epoch20>-<term20>.hfsp` (`HFSNPRM`) and etcd-derived counter files `c<epoch20>-<term20>.hfsc` (`HFSNPRC`). One transition uses common counters across all members (RC10/RC02 obligation) and issues one promise per predecessor authority. Floor synced before the report embedding it. Stream copies inside close reports are evidence only. No kind 16. |
| P2 | Order within one `(Cluster, RecoveryGeneration)`, resolved from the retained predecessor authority: both counters strictly rise; equal counters with different promise bytes conflict; equal counters against a counter floor need a fresh `GetGrant` match; exhaustion needs an operator and a new generation. |
| P3 | Startup floor from control root, own-stream report promises and a linearizable `GetGrant` per volume; a stream above the control root quarantines; a higher grant writes a counter floor; etcd unreachable waits. Checkpoints never touch the store; floor evidence in checkpoints is RC05's. |
| P4 | `VerifyNormalGraph` rules G-P1 to G-P5, one promise per predecessor, one generation per graph; in-graph consistency only. |
| P5 | Rights bind to node, incarnation and installed authority; a new incarnation starts with none; a resumed old one regains none. |
| P6 | Four domain kinds per predecessor, each closed by `CLOSED(P_k)` after a synced floor or by a covering fence attestation; the gate needs all of them, all `P_k` of one transition. |
| P7 | `AUTHORITY_UNCERTAIN_DETECTED`, `FENCE_REQUESTED`, `FENCE_REQUEST_WITHDRAWN` and `FENCE_COMPLETED` are separate records; quorum return reopens nothing by itself; reopening under the unchanged authority needs G-06, equal grant counters and a recorded withdrawal. |

No model or runtime check was run for this addendum. The AllOrigin model has
no returning owner after activation and no coordination loss; RC06 owns the
returning-owner extension.

### RC07 implementation notes

Task `lz4` (RC07), 2026-12-12. `internal/recovery/promise` implements the
store (P1, P1c), the order (P2) and the startup floor (P3) on `vfs`;
`authz.SetPromiseFloor` refuses an authority the floor closes (P5). Go and
`vfs.Simulator` crash tests only; nothing is wired into a daemon. The
following gaps in P1–P3 were **decided 2026-12-12 under the owner's
delegation; the owner may override**:

- **Write path.** An entry is written to `<name>.tmp`, synced, renamed to
  its final name, and the directory is synced; each directory level is
  created and its parent synced first. A crash therefore leaves no entry or
  the complete one. A leftover `<valid entry name>.tmp` regular file is an
  unacknowledged write: load ignores it and a later write of the same name
  truncates it. It never quarantines. Any other stray entry, including a
  `.tmp` name that does not parse or is not a regular file, quarantines. A
  torn final-name file can then arise only from damage, so the quarantine
  rule stays as written. The rename is exclusive: an existing final name
  refuses the write and fails the store. No lower file is deleted (the
  optional deletion in P1 is not used).
- **No lock across coordination reads (review round 1).** `Promise` and
  `Startup` decide and write under one per-store serialization, but release
  it for every `GetGrant`. After the read they decide again against the
  current floor, so a floor raised or quarantined meanwhile wins (the
  promise gets `SUPERSEDED`, the startup `QUARANTINED`). `Closed` and
  `Floor` take no lock at all: they read an immutable snapshot that is
  published only after each entry and its directory are synced. So the
  authorizer's per-frame check is never delayed by a write, a sync or an
  unreachable etcd.
- **All or nothing across volumes.** Every volume of the predecessor is
  decided first. If any volume refuses, nothing is written, and the answer is
  the strongest refusal: `CONFLICT`, then `NEEDS_OPERATOR`, then
  `SUPERSEDED`. Volumes that already hold the identical bytes are skipped.
  The answer is `ACCEPTED` if anything was written, and `DUPLICATE` if not.
- **Duplicate only at the top.** "Byte-identical to the highest promise
  file" counts as a duplicate only while that file is also at the effective
  counters. Below a later counter floor, the retry gets `SUPERSEDED(Ef, Tf)`,
  so an allocation made in the meantime is never answered with a stale
  acknowledgement.
- **The predecessor must be below the promise.** A promise whose `Epoch` is
  not strictly above every predecessor `NormalVolume.Epoch` is malformed and
  is refused (G-P3 on the participant side). So a promise accepted under
  predecessor `H` always closes `H` by the epoch rule.
- **Closed authority.** An authority is closed for a node when any of its
  volumes has `NormalVolume.Epoch < Ef`, or the volume's floor is incomplete
  or quarantined, or the authority is of another cluster or generation. The
  authorizer then grants no role to any launch: `Install`,
  `ExpectIncarnation`, `Negotiate`, `Declare`, `Advertise` and every `Check`
  refuse. A floor raised after READY closes live sessions at the next frame.
- **Stream evidence at equal counters.** A stream promise at the effective
  counters must be byte-identical to the top promise file. Different bytes,
  or a counter file at the top, quarantine like a stream above the root.
- **Grant reads.** In P3, `ErrNotFound` from `GetGrant` (no allocation ever)
  completes the floor unchanged. **Owner flag (review round 1):** when the
  floor is already non-empty, P1a implies etcd lost an allocation (an
  S02-like etcd restore), and quarantining would be the more conservative
  rule; it is not adopted here. Any other error, or no reader, is
  `WAITING(coordination)`. A grant naming another cluster, volume or
  generation quarantines. In the counter-floor row of P2, a missing grant
  for any volume refuses with `SUPERSEDED`.
- **Not in RC07.** No kind-16 codec (P1 rejects a stream site). The
  `VerifyNormalGraph` rules G-P1 to G-P5 (P4) are **not implemented** here:
  they change the record graph verifier, outside this task's files. They need
  a follow-up task (proposed `RC07b`). Predecessor resolution from retained
  `HFSNOBJ` bytes and `UNKNOWN_PREDECESSOR` belong to the caller, which
  passes the resolved authority to `Store.Promise`.

### RC08 implementation notes

Task `qz4` (RC08), 2026-12-12. `internal/recovery/fence` implements P6 and
P7 as a machine that nothing calls yet: `Participant` (one domain's close),
`Closer` (the controller's per-attempt inventory) and `ServingGate`. The
F01, F02 and F04 scenarios run in `internal/replication/simtest`
(`fence.go`, `trace_fence_test.go`) over the eight R09 seeds. The following
gaps in P6 and P7 were **decided 2026-12-12 under the owner's delegation;
the owner may override**:

- **Close order at a participant.** The participant stops admitting
  appends, syncs and receipts under the predecessor **before** it persists
  the promise, then persists it through the RC07 store, then waits for every
  operation it had already admitted, then flushes (sequencer), and only then
  answers `CLOSED(P)`. Stopping early only narrows the window; persist before
  acknowledge holds as written. A refused promise (`SUPERSEDED`, `CONFLICT`)
  leaves the domain stopped, because a higher floor closes the predecessor
  anyway. A store failure, `WAITING(coordination)` or `NEEDS_OPERATOR` gives
  no reply at all, so the controller sees silence (`UNKNOWN`). A request whose
  predecessor is not the domain's answers `UNKNOWN_PREDECESSOR` and stops
  nothing.
- **Domain states.** `OPEN` (not asked), `CLOSING` (asked), `CLOSED`
  (positive evidence recorded) and `UNKNOWN` (silence, timeout, dead socket,
  TTL, a stop whose result is unknown). `UNKNOWN` is never a close and later
  positive evidence still closes the domain. A close counts only after the
  controller's `FENCE_COMPLETED` record is durable; a record write failure
  fails the whole attempt's close set.
- **Reply binding.** A `CLOSED(P)` counts only for the exact inventory key
  (kind, node **and** incarnation, view, predecessor) and only with `P_k`'s
  exact canonical bytes. A reply of another incarnation of the same node is
  no evidence.
- **Attestation coverage.** An attestation covers exactly one launch and the
  views it lists; it never covers another incarnation of the node. An
  attestation the verifier rejects closes nothing.
- **Mounted cache domains (G-08 still open).** An inventory view domain
  carries a `Mounted` flag. A mounted domain closes only by a covering
  attestation: its participant persists the promise and stops admissions but
  answers `REFUSED`, and the controller refuses a cooperative close of it.
  `fence.CheckPublication` refuses publication into a mounted domain. Empty
  (unmounted) view domains close cooperatively. In the simulator A's view is
  mounted (its client holds cached owner reads) and the views of B to E are
  empty.
- **Records.** The P7 records and `FENCE_COMPLETED` are typed Go values
  behind the `RecordLog` and `CompletionLog` interfaces, durable before they
  take effect. Their control-root and controller-record encodings are not
  defined here; that belongs to the daemon wiring (post-zq3).
- **Superseded first (P7 (2)).** A grant above the floor supersedes the
  closure even when the G-06 check cannot pass (A unreachable): the gate goes
  to `SUPERSEDED` and never reopens under the unchanged authority, and the
  node writes its counter floor by repeating the RC07 startup grant read.
- **Genesis counters (P7 (2)).** When no allocation was ever recorded
  (`GetGrant` returns not-found) and the floor is empty, condition (2) holds,
  matching the RC07 startup rule that completes such a floor unchanged. A
  not-found grant over a non-empty floor keeps the gate closed (an allocation
  lost from etcd).
- **Reopen needs the exact acknowledgement.** The gate reopens only on the
  controller's acknowledgement of the ordinal of the withdrawal it wrote; a
  lost acknowledgement is retried and the gate stays closed meanwhile.
- **Successor activation.** The successor gate opens only on a complete
  close set of its transition and an `Installed` value naming the same
  transition and manifest.
- **Gate state comes from the durable log (review round 1).** A gate built
  over an existing log replays its own records (same closure, authority and
  launch) before it admits anything. An `AUTHORITY_UNCERTAIN_DETECTED` whose
  `FENCE_REQUESTED` was never written gives `GATED`, and the request is
  written then; an unwithdrawn request gives `GATED`; a written
  `FENCE_REQUEST_WITHDRAWN` gives `WITHDRAWING`. The controller's
  acknowledgement is not in the node log, so after a rebuild the controller
  retries it, and only that acknowledgement reopens the gate. A failed gate
  can therefore be rebuilt safely; a rebuild never reopens an unresolved
  request. A successor gate rebuilt over such a log activates into `GATED`.
- **Unchanged floor (P7 (2)).** The gate does not keep the floor it saw at
  detection. Instead it requires the floor's effective epoch to equal the
  installed authority's epoch and the fresh grant to equal the floor. A floor
  raised meanwhile is above the installed epoch and keeps the gate closed, so
  that covers the case in practice.

Simulator scope and gaps (not decisions, open work):

- `LEADER_LOST` is a retryable fault on the harness's grant reader, not a
  state of `coord.Memory`, whose files belong to other tasks; watches stay
  open through it, as an etcd client's do across a leader change. A later
  coordination task should add the state to `coord.Memory` so that F04
  matches its wording.
  `QUORUM_LOST` is `coord.Memory.SetQuorum(false)`.
- The fence broker and its stop are simulated: the stop crashes the machine
  and its control-root disk and issues an attestation that the harness
  verifier accepts. Nothing here is `native-vm-stop-v1`.
- Survey, selection, materialization and install are not run. The successor
  A' = B serves a copy of A's intact committed view after its gate activates
  and applies its own writes to that copy. Other origins do not write through
  the successor.
- The "gate check" that refuses a close record without a synced floor
  (ack-without-persist), flags a predecessor still accepted at a live node
  (join-half-closed, rollback-floor), a reopen without an acknowledged
  withdrawal (reopen-on-quorum, withdraw-skipped) and an accepted message
  from a stopped launch (revive-incarnation) is a harness assertion that
  reads every node's store directly. The controller cannot read remote disks;
  in a real run the participant's own persist-before-acknowledge rule is the
  only guard against ack-without-persist.
- F01-J allocates both volumes with two per-volume `Allocate` calls that land
  on the same counters, not with the RC10 closure reservation, and the
  G-P1–G-P5 graph rules are not checked (RC07b).
- `ServingGate.Complete` is exercised by unit tests and by gate-routed
  harness calls; the R09 origin and sequencer reply paths do not consult it.
- In F02, A's grant g to D is issued alone and held (A grants one slot of
  the file at a time, so C's later request waits behind it). The replay
  delivers g twice and D's floor-armed authorizer refuses both; D never
  reaches a COMMIT for g, because it never accepts the grant.
- The rule "restored quorum does not reopen the gate", cited by the planning
  report as `Takeover.md:944-953`, now lives in P7 (the line numbers moved).
  The F04 negatives reopen-on-quorum and withdraw-skipped are flagged by the
  gate check, not refuted by the oracle: nothing is transferred there, so no
  stale read is visible to it.

## Appendix: scoped fixed-owner v1 design and evidence

The remainder records the `eq3`/`gq3`/transaction-composition design in its original
fixed-owner representation. Its normal role, majority and one-stream clauses are
historical scope, not exceptions to the all-origin contract above. The narrow
native fence policy is retained as an applicable policy constraint; its controller
and broker remain unimplemented. Record names and v1 model results below must not
be advertised as all-origin report/selection implementations or proofs.
Exception: the controller rules that
[RC02](#which-v1-controller-rules-stay-normative) lists as normative.

Status: design contract for `eq3`, 2026-10-28. Paul approved the narrow graceful
native VM-only `native-vm-stop-v1` fence policy below. Policy approval does not
authorize installation, a VM lifecycle window or a disruptive test run.
The controller, fence broker and its attestations are unimplemented. The bounded
`gq3` model below complements `fq3` normal commitment; wider unmodeled protocol
obligations and `lv3` implementation/validation remain gates. This
document establishes no working automatic failover or production fence authority.
Scope is disposable lab/canary volumes with synthetic data.

The [bounded takeover model](../../spec/tla/README.md#bounded-ownership-transfer-model)
now checks ordinary single-volume transfer, positive native fencing, durable
promises, recovery and conditional progress. Its documented bounds and omitted
multi-volume, competing-allocation, term-conflict and physical-fence obligations
remain explicit; passing it does not complete every obligation below.

The separate [takeover/transaction composition model](../../spec/tla/README.md#bounded-takeover-during-transaction-recovery)
adds one already discovered two-volume closure, immutable transaction evidence,
two competing proposals from one predecessor, and successor recovery/activation
in the same graph. Its fixed closure, one-transfer and fault-input bounds do not
discharge transitive discovery, later reallocation or controller implementation.

[Replication protocol](Replication-protocol.md) defines normal acceptance and
commitment; [Transactions](Transactions.md) defines immutable request anchors,
affinity and closure visibility; [Journal format](Journal-format.md) defines
the PROMISE, TAIL_REPORT, RECOVERY_SELECT, FENCE and CONFIGURATION records used
here. [Recovery](../Recovery.md) supplies the seven-step operating contract.
These contracts compose: a quorum, an etcd grant or a FENCE record alone cannot
establish serving readiness.

## Authority and transition scope

The unit of recovery is a complete dependency closure. A single independent
volume is a closure of one. Discover the transitive union of AFFINITY manifests,
partial joins and predecessor manifests, outstanding transactions, immutable
session/request anchors, bound coordinators, foreign object homes, live handles,
checkpoint dependencies and recovery pins. An empty namespace or a completed
transaction does not remove a home or anchor dependency. Initial affinity only
grows; there is no implicit closure split or unilateral partner/owner change.
Gate every discovered member before any member may resume. Missing discovery
evidence is uncertainty, not proof that a volume is independent.

Use the exact journal Authority vector: volume UUID, recovery-generation UUID,
configuration UUID, ownership epoch, owner/partner UUIDs and incarnations,
admitted replica membership and coordinator term. Normally membership has three
nodes; the two ready nodes may operate while the third is offline, retaining its
obligation. It does not become an unnamed two-member group. The entire closure
has common membership, owner and synchronous partner, with distinct per-volume
epochs/configurations/histories. Independent closures need not share a controller
gate or replication ordering.

An epoch and coordinator term are monotonically increasing u64 values within
their authorized generation/lineage; neither wraps. A new transition allocates
fresh configuration and recovery-attempt UUIDs and epochs/terms greater than
every validated promise in that lineage. A higher number from a peer is never
self-authorizing. A normal transfer preserves the recovery generation and links
the predecessor configurations and selected old histories. Intentional loss,
rollback or coordination disaster recovery uses an explicitly authorized new
generation; UUIDs are not numerically ordered. Do not compare bare sequence
numbers across streams or discard immutable creator incarnations when copying
historical bytes.

### Allocation is separate from activation

Use etcd only for infrequent, serialized ownership/configuration allocation,
current attempt registration and activation authorization. One compare-and-swap
transition reserves the affected closure and its predecessor vector. Concurrent
closure joins or proposals with overlapping member sets must serialize using
their registered predecessor manifests; retry from discovery if the set grows.
No controller may acquire a subset and activate it while another reserves the
rest. The exact etcd key codec is the
[closure reservation](Coordination.md#closure-reservation-rc02-addendum) (RC02);
it supports this atomic predecessor check and durable attempt identity.

An etcd grant authorizes **starting takeover**, never file I/O. Replica promises,
history selection, positive old-path fencing, durable recovery and verified
activation provide the additional authority. Persist the allocation evidence as
the authorization Artifact referenced by PROMISE/CONFIGURATION. Replicas verify
the allocation, admitted identities, predecessor and closure vector themselves;
an unauthenticated higher epoch is rejected. An etcd lease expiring or a key
disappearing does not erase the attempt, promises, decisions or old cached rights.
Successor attempts must reconcile the prior attempt before proceeding.

Controller/daemon incarnation changes invalidate live sessions and fresh receipts.
They do not erase earlier accepted values or certify a lost memory tail absent.
Rebinding an owner or partner incarnation requires reconciliation and an installed
authorized configuration, never just reconnecting a socket. No per-operation
etcd call is added: admission/acceptance/completion use locally installed authority
and promises as the normal protocol requires.

If fencing stops a prospective replica itself (for example retaining the owner
while replacing its failed partner), launch it recovery-only before finalizing
the successor vector. If its new incarnation differs from an already allocated
or promised vector, preserve that abandoned vector and resume ACQUIRING with
fresh authorization/configuration and higher epochs/terms for the actual new
incarnations. Reconcile and repeat the promise barrier; never edit an allocated
Authority in place or let a handshake rewrite it. Existing old-launch revocation
remains valid, but the broker must reattest coverage against the actual successor
vector and continued old-launch inhibition. A recovery-only launch creates no
serving generation to revoke and cannot start old clients. This can repeat
safely after a further restart without inventing a fresh receipt from an old one.

## Explicit serving authority; no clock lease assumption

The initial approved policy uses positive explicit fencing. There is **no
clock-based expiry that permits a successor to serve**. Failure detectors,
etcd TTLs, PING/PONG, client deadlines and VM pause duration are hints to begin
recovery, not cache revocation evidence. Safety does not assume bounded clock
skew, bounded daemon pauses or timely cooperative shutdown. Timestamps in fence
records are diagnostic; a delayed completion cannot become valid merely by age.

A serving generation names the exact installed closure authority, owner
incarnation, visibility generation and complete admitted view/cache domain set.
Only that owner serves workload reads and writes. Before transfer, establish a
durable revocation/inhibition record for every old serving generation, and obtain
positive proof that all its access paths stopped. Pending reads, open descriptors,
kernel caches, mapped pages and dirty mappings belong to the fence domain;
blocking new FUSE RPCs alone cannot close it. New workload publication also
requires the ordinary platform cache freshness/VIEW_BARRIER contract. Takeover
fencing is not a replacement for normal-operation alias coherence.

On loss or uncertainty of coordination authority, the daemon immediately gates
new admissions and completions once detected, preserves accepted work, and
requests the external fence. Stop voluntary serving rather than continue through
an etcd outage. A paused daemon or an isolated cache may bypass that local gate;
the broker must revoke that execution domain before conflicting publication.
No claim is made that cached access ends at etcd TTL expiry. If a profile requires
a hard cached-read shutdown deadline during total management loss, this policy
does not satisfy it and the profile stays unsupported. No successor activates
while such access is unconfirmed. Reestablishing etcd quorum does not itself
reopen a previously gated volume: reconcile authority, tails and fence state.

The normal protocol still checks authority at admission and completion. Old
requests accepted before a promise remain recovery obligations; requests arriving
after the promise are rejected. An old owner can neither complete a new protected
write through a promised quorum nor regain its stopped cache domain on resume.
The new owner does not publish changes until every old path is fenced. This
separates storage acceptance exclusion from cache/read execution exclusion.

## Approved isolated fence policy: native-vm-stop-v1

**Approved policy:** permit the future broker to perform a bounded graceful
stop of the specifically enrolled disposable native FreeBSD VM containing the
old serving domain, and inhibit its restart. No automatic force-kill, VM reset,
physical-host shutdown, power-plug operation or production guest action is
included. If a paused/hung guest does not stop, takeover remains unavailable.
This trades recovery availability for a narrow, reviewable disruption boundary.

This policy is limited to the [native lab](../Lab-operations.md). Native FUSE
and all test clients run inside the same FreeBSD guest, so stopping that whole
guest removes its running client/kernel caches without claiming a cache API can
invalidate a paused mapping. f3's host FUSE/Rocky/9p probe is a different path and
is excluded. The policy does not protect an external client that retains its own
cached view; enrolling such a client requires an additional positively fenced
domain before that profile can serve.

| Property | Required policy |
|---|---|
| Allowed targets | Only enrolled `hfs-test0`, `hfs-test1`, `hfs-test2` in f3's `hfslab` datastore, rooted at `zroot/bhyve/homelabfs-lab`. Names/addresses from the historical inventory are discovery hints, never sufficient authorization. The run manifest enumerates the exact eligible subset. |
| Exact identity | Pin physical management-host identity/SSH host key and host boot identity, VM UUID, vm-bhyve datastore, canonical root-owned config path/hash, dataset GUIDs and disk identities, guest node/cluster UUIDs, current VM launch identity and each old daemon incarnation/serving-generation/view set. A process identity includes its start identity, not a reusable PID. Guest IP/MAC or a matching display name alone is insufficient. Missing UUID/GUID/launch bindings block enrollment; they are not invented from the historical TSV. |
| Management path | An external approved runner reaches a restricted broker on f3 through the existing host management network/SSH, outside the private `hfslab` guest bridge. It must work with target guest networking, guest SSH, guest daemon and test etcd unavailable. No guest-to-host management relay or dependency on a HomelabFS mount is allowed. A physical f3 failure also loses this broker: it blocks promotion rather than implies power-off. This is independent of the guest fault domain, not independent physical-host power control. |
| Credentials | A distinct run-scoped management SSH principal/key can call only the broker's fixed protocol via a forced command, with no shell, forwarding, arbitrary command, path or VM selection. Broker privilege is limited by its root-owned exact allowlist. Replication/etcd/guest credentials and Paul's general administrator key do not confer this authority. The private runner key and broker attestation key stay outside guests and HomelabFS; replicas receive only the approved verifier/public identity. Installation and credential issuance need a separate approved plan. |
| Request | Bind run/approved-plan digest, policy version and enrolled-target digest, recovery UUID, predecessor/successor authority vectors, old launch/incarnation/serving generations/views, unique request nonce and controller authorization. The broker verifies every field before taking a durable action. Conflicting target/attempt requests fail; identical requests query/resume one durable operation. |
| Restart inhibition | Before signaling stop, sync a revocation tombstone and target launch inhibition on host-local storage outside VM disks, plus an external evidence copy. The broker/launcher must prevent stale launches, resumes, restores and autostarts, including after host reboot or broker restart, until an explicit recovery-only launch is authorized. All launch paths for the enrolled targets must enforce this guard; a convention to avoid `vm start` is insufficient. If that cannot be installed/proven without changing unrelated automation, the policy is unavailable. |
| Stop action | Send the existing graceful ACPI VM stop only to the verified launch identity. Serialize with launch/configuration changes. Wait at most 120 seconds; each management RPC is bounded to 10 seconds, with at most three transport attempts inside the same overall action window. Timeout is failure, never implicit escalation. A paused VM may fail this action. Existing lifecycle helpers do not yet implement the guard, identity proof or broker. |
| Positive completion | Under the same launcher/inhibition lock, the broker's launch supervisor must observe completion of the exact enrolled bhyve process (a verified process exit event/reaped supervised launch), then verify no vCPU/execution context for that VM remains and no replacement launch exists. The durable guard must prohibit restart. Enrollment cannot infer a past process exit merely because it is missing from a later process list; lost supervisor continuity needs fresh authoritative exclusion proof. A `vm stop` return code, guest silence, failed ping, closed SSH, lack of heartbeats or `vm list` text alone is insufficient. Inability to obtain authoritative host execution-state evidence leaves UNKNOWN. |
| Attestation | Broker signs a versioned canonical artifact with its dedicated Ed25519 attestation key. The artifact contains request/plan/target digests, authority/view/serving-generation coverage, observed launch exit/no-domain facts, durable inhibition identity/revision, host/broker boot identity, monotonic action ordinal, request nonce and diagnostic times. The verifier/public key is pinned to this policy and run. Store exact signed bytes as the FENCE attestation Artifact; signature verification, current guard continuity and coverage are required before recording it as satisfied. Wrong identity, stale/replayed proof, unknown verifier or incomplete coverage blocks promotion. |
| Failure and timeout | Preserve evidence/tails and the inhibition even when stop fails or the reply is lost. Retry/query the same operation; never unlock on timeout, declare death from silence, fall back to host power or activate the new owner. If a host reboot breaks observation continuity, recheck the persisted guard and current execution state before renewing proof. Missing guard state is a manual incident. |
| Rejoin | Stop proof revokes an old launch permanently. A separately authorized, fresh launch may boot RECOVERING with a new incarnation and current authority, no old workload startup/publication. It is not a resumption of the old VM memory image. Catch up behind gates before any eligible replica role; former ownership never causes automatic failback. An old live-memory snapshot/restore remains barred. |
| Collateral impact | Stopping a VM interrupts **every** synthetic workload, mount and daemon in it, and its storage/etcd replica roles for other volumes. The approved plan must enumerate them and the quorum consequences. Include any dependent closure or refuse the action; do not label this per-volume cache revocation. Preserve unrelated accepted tails before voluntary shutdown where accessible; do not stop a target that holds the only surviving required volatile history unless it has been safely persisted/transferred. f3, its storage, Rocky, `freebsd`, production consumers and production power/NFS/CARP/monitor automation are outside the action set. |

The mechanism registry entry is named `native-vm-stop-v1`. `lv3` must assign and
pin its nonzero mechanism UUID, exact artifact codec/verifier version and
allowlist digest before any enrollment; arbitrary strings or an unknown UUID
must fail closed. The journal FENCE schema already carries this binding through
`mechanism` and `attestation`; no journal byte-format change is implied here.
The completed-at field never replaces current proof of restart inhibition.
The UUID, codec and verifier versions and the allowlist format are pinned in
[Pinned fence artefact formats](#pinned-fence-artefact-formats-sn18).

Enrollment preflight must inspect actual state, not trust
[f3-manifest.tsv](../lab/f3-manifest.tsv), whose preparation status is historical.
It must discover the exact identities above, establish host-key pins separately
from guest pins in [f3-known_hosts](../lab/f3-known_hosts), verify that every
client/cache domain is enclosed and every launch route guarded, and demonstrate
management access under the approved guest partition. No such infrastructure
inspection or demonstration was performed for this specification.

The three native guests consume 6 GiB together; their lifecycle remains separate
from the approximately 12 GiB Rocky guest on the approximately 16 GiB f3 host.
They must never run together. Existing clean-stop lifecycle rules still apply.
Lab replication receivers on f2 are not fence targets or bootable replacements;
read [Lab replication](../Lab-replication.md) before any separately authorized
recovery. A replicated old guard/VM snapshot cannot restore authority.

### Pinned fence artefact formats (SN18)

Decided 2026-12-13 under the owner's delegation; the owner may override. This
pins the `lv3` prerequisites above. It grants no installation, credential,
enrollment or VM action. `internal/fencebroker/codec` implements the codecs and
the verifier; the broker machine and executor are separate work (SN19, W9).

**Mechanism.** `native-vm-stop-v1` has mechanism UUID
`31562d83-ba9a-477d-9c71-404bc8fa4b76`. The journal FENCE `mechanism` field
must carry exactly this UUID; any other UUID, including zero, fails closed. The
policy digest bound by requests, Plan `policy_sha256` and LaunchEvidence
`policy_sha256` is SHA-256 of the exact bytes
`blob("native-vm-stop-v1") || mechanism:uuid || total_ms:u32 (=120000) ||
rpc_ms:u32 (=10000) || attempts:u8 (=3)`, so a changed bound is a changed
policy. Byte conventions (big endian, `blob`, `array<T>`, strict set order,
exact consumption, nonzero required UUIDs) are those of
[Journal format](Journal-format.md#byte-conventions-and-limits); CRC32C is its
Castagnoli function.

**Envelope.** Every fence artefact uses one envelope:

```text
FenceArtifact = magic:bytes[8] (=ASCII HFSFNC1 then NUL) || major:u16 ||
                minor:u16 || kind:u8 || form:u8 || reserved:u16 (=0) ||
                mechanism:uuid || payload_length:u32 || payload || crc32c:u32
```

The CRC covers the 36-byte prefix and the payload. Total length is at most
1,048,576 bytes. The accepted `(kind, major, minor, form)` tuples are exactly:
request `(1,1,0,1)` and `(1,2,0,2)`, attestation body `(2,1,0,1)` and
`(2,2,0,2)`, allowlist `(3,1,0,0)`. Any other tuple, magic, reserved value or
mechanism fails closed. Form 1 is the flat normal authority form
(LaunchEvidence coverage_form=1, request 1.0, verifier_version=1); form 2 is the
emergency form of [Emergency format](Emergency-format.md) (coverage_form=2,
request 2.0, verifier_version=2). The verifier version equals the major version.

**Request.** The payload is
`run:uuid || policy_sha256:bytes[32] || allowlist_sha256:bytes[32] ||
recovery:uuid || target:Target || binding:<form> ||
serving_generations:array<uuid> || views:array<uuid> || nonce:bytes[32] ||
authorization:Artifact`, with `Target = vm:uuid || launch:NodeLaunch`.

- Form 1 binding: `plan_sha256:bytes[32] || predecessors:array<Authority> ||
  successors:array<Authority>`. Both vectors hold 1..64 entries sorted uniquely
  by volume and name the same volume set.
- Form 2 binding: `plan:ObjectRef (kind 2) ||
  fence_predecessors:array<PredecessorAuthority> ||
  successor_refs:array<ProspectiveRef> || descriptors:array<blob>`. Each list
  holds 1..64 entries; `descriptors` is positional, one per successor ref, and
  `SHA-256(descriptors[i])` must equal `successor_refs[i].descriptor_sha256`.
  A descriptor's first byte is its SuccessorDescriptor tag; tag 1 must decode as
  exactly one Authority, tag 2 is at most 65,536 bytes and is compared byte for
  byte with the descriptor resolved from the Plan by the emergency codec.

`Authority`, `Artifact` and `NodeLaunch` are the Journal format and Emergency
format schemas; `ObjectRef`, `PredecessorAuthority` and `ProspectiveRef` are
the Emergency format schemas. Serving generations hold 1..4096 and views
0..4096 entries, each sorted and nonzero. The nonce is not all zero. The
authorization Artifact has kind 6.

**Attestation.** The body payload is
`request:blob || observation:Observation || guard:GuardBinding ||
host_boot:uuid || broker_boot:uuid || ordinal:u64 || requested:Time ||
stopped:Time || observed:Time` with
`Observation = exit:u8 (=1 supervised launch reaped) || no_domain:u8 (=1) ||
no_replacement:u8 (=1)` and
`GuardBinding = guard:uuid || revision:u64 || guard_sha256:bytes[32]`.
The embedded request is the exact request artefact. Its version and form equal
the body's, so a form-2 request cannot appear in a form-1 attestation. Revision
and ordinal are at least 1. The broker never signs a body without positive
completion: anything short of it is UNKNOWN and produces no attestation. Times
are diagnostic only.

The signed artefact is
`SignedAttestation = body:FenceArtifact (kind 2) || key_id:bytes[32] ||
signature:bytes[64]`. The key id is SHA-256 of the 32-byte Ed25519 public key.
The signature is Ed25519 over the ASCII bytes
`HFS native-vm-stop-v1 attestation` followed by NUL, then the exact body bytes.
The FENCE record's attestation Artifact (kind 5) hashes the complete signed bytes.

**Allowlist.** The allowlist is the root-owned broker file `allowlist.bin`, a
kind-3 artefact with payload
`host_key_sha256:bytes[32] || datastore:blob (="hfslab") ||
root:blob (="zroot/bhyve/homelabfs-lab") || attestation_key:bytes[32] ||
targets:array<EnrolledTarget>`, where
`EnrolledTarget = name:blob || vm:uuid || node:uuid || cluster:uuid ||
config_path:blob || config_sha256:bytes[32] || datasets:array<u64> ||
disks:array<bytes[32]>`. It holds 1..3 targets sorted uniquely by name, and each
name is `hfs-test0`, `hfs-test1` or `hfs-test2`. VM and node UUIDs are unique,
every target has the same cluster, and the config path is absolute, at most 1,024
bytes, without NUL or empty, `.` or `..` components. Datasets hold 1..64 nonzero
sorted GUIDs and disks hold 1..16 sorted identity hashes. The allowlist digest is
SHA-256 of the exact file bytes; it pins the attestation public key with the
targets.

**Verifier.** The form-1 or form-2 verifier is pinned to one run, recovery,
plan, form and allowlist digest. It checks, in this order: the stored bytes hash
to the FENCE attestation reference; the envelope (mechanism UUID, version, form,
CRC); the key id against the allowlist key; the Ed25519 signature; the payload;
the embedded request's run, recovery, plan, policy and allowlist digests; that
the target VM and node are enrolled; that the attested launch is the domain's
exact launch and the signed views enclose every claimed view; and current guard
continuity through the broker's guard state. Any failure refuses the
attestation, and with it the close.

**Broker durable store.** The store lives on f3 host-local storage outside VM
disks, HomelabFS mounts and the guest bridge, under `/var/db/homelabfs-fence`,
root-owned with mode 0700:

| Path | Content |
|---|---|
| `allowlist.bin` | the allowlist, read-only, digest pinned by the plan |
| `key/attest.ed25519` | attestation private key, mode 0400; never copied to guests or replicas |
| `ops/<request sha256 hex>/request.bin` | exact accepted request; an identical request resumes, a different request for the same target with an open operation is refused |
| `ops/<request sha256 hex>/state` | operation step and attempt count |
| `guard/<vm hex>` | restart-inhibition tombstone (VM UUID as 32 lowercase hex digits); its SHA-256 and revision are the attested GuardBinding |
| `attest/<sha256 hex>.bin` | exact signed attestations |
| `ordinal` | monotonic action ordinal |

Every write goes to a temporary file, which is fsynced and renamed, and then
the directory is fsynced. The tombstone is durable before any stop is signalled.
A missing guard file is a manual incident, never a fresh start. SN19 defines the
state and tombstone record bytes.

### Broker state machine (SN19)

Decided 2026-12-13 under the owner's delegation; the owner may override.
`internal/fencebroker` implements this machine over an `Executor` interface
(graceful stop, supervisor observation) and a `Store` interface; the SSH
executor, file store and enrolment preflight are W9. It grants no lab action.

**Admission.** Before any durable action the broker refuses: any profile other
than native direct-FUSE (shared canary, Rocky/9p probe and guest-plus-host are
refused at construction); a policy digest other than `PolicyDigest`; an
allowlist digest other than its `allowlist.bin`; a VM that is not enrolled or a
node that is not the VM's; a run, recovery, form or plan digest that is not one
configured approved plan; a VM outside that plan's eligible subset; collateral
that is not enumerated (every role the injected inventory reports on the VM,
every predecessor volume and every covered view must be in the plan's list for
that VM, and an inventory error refuses); a refused controller authorization; a
nonce used by another stored request; any request for a VM with an open
operation; and a new request for a launch a COMPLETED operation revoked. A
refusal writes only an audit record. A request without a state record counts as
open. An identical request (same bytes) resumes its operation.

**Steps.** ACCEPTED (request stored; the state record carries the start time),
GUARDED (tombstone durable), STOPPING (attempt counted and stored before each
stop is sent), OBSERVED (positive completion seen; ordinal allocated and stored
first), COMPLETED (signed attestation stored) and UNKNOWN. Every step is
written before its effect is relied on, so a restart resumes the same operation.
The 120 s total runs from the stored start time and a restart never renews it.
Each RPC whose reply arrives after `min(now + 10 s, total deadline)` on the
broker clock is a lost reply. At most three stops are sent; after a restart the
broker observes first and signals again only while attempts remain. Only an
observation of the exact launch, on the pinned host boot, with supervisor
continuity, process reaped, no domain and no replacement is positive; anything
else ends UNKNOWN at the deadline with no attestation and the tombstone kept.
An UNKNOWN operation is terminal: resubmitting it answers UNKNOWN, and a fresh
request (new nonce) for the same launch starts a new bounded action under the
same tombstone. That new request needs a new controller authorization and counts
as a new action with its own 120 s window and three attempts; the policy's "at
most three transport attempts inside the same overall action window" therefore
bounds one request, not the target. The owner may instead require UNKNOWN to
block the launch until manual review. Ed25519 is deterministic, so re-signing at OBSERVED after a
restart produces the same bytes; at most one attestation exists per operation.
An ordinal allocated at OBSERVED whose state write was lost to a crash is
skipped on resume, so ordinals are strictly increasing but may have gaps.
Executor calls must return by their deadline: the broker discards late replies
but cannot interrupt a call while it holds the inhibition lock.

**Record frame.** Every broker record is
`magic:bytes[8] || version:u16 (=1) || payload_length:u32 || payload ||
crc32c:u32`, CRC over all bytes before it, at most 1 MiB, with the byte
conventions above. Magics are ASCII then NUL: `HFSFOP1` state, `HFSFGD1`
tombstone, `HFSFAU1` audit, `HFSFOR1` ordinal.

- State (`ops/<hex>/state`): `request_sha256:bytes[32] || step:u8 (1..6) ||
  attempts:u8 (0..3) || started:Time || guard_revision:u64 || ordinal:u64 ||
  host_boot:uuid || broker_boot:uuid || stopped:Time || observed:Time ||
  attestation_sha256:bytes[32] || reason:blob (<=256)`. Steps 1..6 are
  ACCEPTED, GUARDED, STOPPING, OBSERVED, COMPLETED, UNKNOWN. Fields not yet
  reached are zero; the attestation hash is nonzero only at COMPLETED and the
  reason only at UNKNOWN.
- Tombstone (`guard/<vm hex>`): `guard:uuid || vm:uuid || revision:u64 (>=1) ||
  revoked:array<Revocation> (1..1024) || recovery_present:u8 (0|1) ||
  [launch:NodeLaunch || authorization:Artifact (kind 6)]` with
  `Revocation = launch:NodeLaunch || request_sha256:bytes[32]`. The guard UUID
  is the first 16 bytes of SHA-256 of `HFS native-vm-stop-v1 guard` then NUL
  then the VM UUID. No two revocations share an incarnation or launch UUID, and
  the recovery launch reuses neither. The attested `GuardBinding` is the guard
  UUID, revision and SHA-256 of these exact bytes.
- Audit (`audit/<sequence, 20 decimal digits>.bin`, append-only):
  `sequence:u64 (>=1) || event:u8 (1..9) || request_sha256:bytes[32] ||
  vm:uuid || attempts:u8 || time:Time || detail:blob (<=256)`. Events are
  accepted, refused, guarded, stop signalled, stop failed, completed, unknown,
  incident and recovery launch.
- Ordinal (`ordinal`): `ordinal:u64 (>=1)`.

**Rejoin inhibition.** Every launch path calls the launcher guard under the
broker lock. A VM with a tombstone may start only its recorded recovery launch.
A recovery launch is authorized separately, only with no open operation and only
for a fresh incarnation and launch UUID. It increments the revision, so
attestations bound to the earlier revision stop verifying; the run records its
close before any rejoin. A missing or corrupt tombstone for a VM with a guarded
operation is a manual incident: admission and the guard step refuse with an
incident audit record instead of writing a fresh tombstone. The policy's
external evidence copy of the tombstone is W9 work; this machine keeps only the
host-local store copy.

### Profiles and reserved decisions

| Profile/choice | Decision and limitation |
|---|---|
| Native direct-FUSE test clients entirely inside an enrolled guest | Paul approved the graceful whole-VM policy above; implementation and `lv3` evidence remain pending. Hung/paused guests can prevent progress. All F01/F02 safety assertions still require blocked promotion in that case; successful failover is not promised. |
| Native hard-stop alternative | A separate proposal could allow terminating only a verified disposable bhyve launch after the graceful deadline, positively proving execution stopped and retaining the guard. This could cover paused-VM progress, but adds abrupt power-loss/data-recovery risk and requires a revised policy and explicit approval. It is not enabled by this document or ordinary run flags. |
| Shared f3s canary or existing Rocky/9p probe | Bounded non-disruptive smoke only. No grant to stop Rocky, r0–r2, production guests, physical hosts or shared power. Automatic takeover/cache-fence capability stays unpublished. Guest-only fencing is insufficient when a stale host daemon/local client remains able to serve. |
| Isolated guest-plus-host/9p deployment | Future supported profile must enroll every host and guest execution/cache domain with independently reachable control and positive exclusion proof. No actual physical power/console route is selected or presumed from IQ. It remains blocked until a separate isolated target inventory, concrete mechanism, approval and evidence exist. |

Paul approved the narrow graceful native policy on 2026-10-28. The abrupt
disposable-VM alternative remains outside that approval. A task-completion
annotation, blanket routine approval or `--approved-run` flag does not authorize
an actual disruptive operation. Installation and each disruptive VM window
still require the approvals in
[Test automation](../Test-automation.md).

## Durable controller state and resumable steps

Expose three independent readiness conditions. Their mapping to the all-origin
phases is in the [R17 addendum](#restart-phases-and-readiness-mapping-g-05):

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
selected candidates, fences, pins and configuration predecessors. Epochs cannot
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

Not implemented: writing the successor's term-2 `TxnDecision` and the resumed
phases (`origintxn` cannot resume a chain; W7), `RECOVERY_SELECT` as a durable
record of the verdict (the simulator binds the verdict into the `L2` COMPLETE
evidence instead), session floors and closed sessions, and anchor retirement.
The simulator scenario is
[Transaction closure takeover](Simulation.md#transaction-closure-takeover-sn24).

## Activation, partner changes and rejoin

For all-origin operation, the pair choice, partner loss, replacement
membership and returning-owner rules in this section are superseded by
[Promotion, partner replacement and returning owner](#promotion-partner-replacement-and-returning-owner-fr3).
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
[Joint node and replica-set admission](#joint-node-and-replica-set-admission-nr3).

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

For all-origin normal3, the [RC04 addendum](#full-cluster-restart-evidence-report-and-accept-loss-rc04-gr3)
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
| F05 | Race proposals, sync replacement, placement and fourth-node admission; serialize closure attempts and reject unsupported membership replacement. Add joint-transition success cases only after that protocol is specified/modelled. The protocol is now specified ([nr3 section](#joint-node-and-replica-set-admission-nr3)); the all-origin sim is [F05](Simulation.md#placement-scenarios-m01-and-f05-em18), its model EM19. |
| Fence negatives | Wrong UUID/config/disk/launch, PID reuse, stale/replayed artifact, broker restart, host reboot, missing guard, concurrent start and incomplete view coverage all block activation; no operation outside the approved allowlist. |

Native FUSE evidence cannot certify Rocky/9p, independent physical-host loss or
power control. Such unsupported profiles must remain explicitly not run/blocked.
This specification was drafted against the local contracts. Subsequent bounded
model evidence is recorded above; no daemon, fence, kernel/cache, VM or runtime
fault test was executed to produce this specification. Every future
runtime exercise remains subject to [the per-run approval boundary](../Test-automation.md).
