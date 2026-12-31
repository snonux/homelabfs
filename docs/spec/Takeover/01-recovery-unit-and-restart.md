# Ownership, fencing and takeover, part 1 of 10: Recovery unit, state machine, R17 restart and exclusion

> **What:** part 1 of 10 of [Ownership, fencing and takeover](../Takeover.md),
> lines 12-484 of the old single file, moved with rebased links
> (task v55) and corrected since; by `ad5` T2 on 2026-12-24: at `SURVEYING` a launch is
> closed by its own answer or by exclusion, and a seal that ends too early,
> has another frame, or comes from a disk with a mark of loss proves no NO_EFFECT.
> **When:** for the all-origin recovery unit and evidence, the
> transition state machine, loss and composition boundaries, and R17 restart
> phases, owner discovery and positive exclusion. **Sections:** All-origin
> recovery unit and evidence; All-origin transition state machine; Worked
> source-coverage checks; Loss, restart and composition boundaries; All-origin
> restart and readiness addendum (R17). This summary is not normative; the
> text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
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
[RC02 addendum](05-rc04-generations-rc02-entry.md#crash-transition-controller-addendum-rc02) fixes the controller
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
| `SURVEYING` | Collect authenticated sealed close reports from every node in each old S and every used sequencer/partner ledger. Durably preserve reports and referenced bytes at recovery participants. Obtain the positive close of every old access/choice domain: [its own answer or positive exclusion](08-rc01-close-and-notes.md#t2-close-per-launch); a physical fence supplies exclusion, never missing journal data. |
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
- <a id="t2-short-seal"></a>**A seal can end too early** (T2, decided 2026-12-24 under
  the owner's delegation; the owner may override). A disk that was set back, or lost its
  synced end, seals less than it once held, in good faith, or goes on with other frames
  at the same numbers. So the sealed report of O proves closed absence only if
  1. it ends at or above every statement about O's stream that is on another node's
     disk: receiver checkpoints, copies, `DurableThrough` in choices and results, the
     slots that A released;
  2. where such a statement names a frame by its hash, O's stream has exactly that frame
     at that number. The number alone proves nothing; and
  3. O's own disk has no mark that this stream lost or may have lost something: an end
     set aside, a stream that did not open, a copy or book that is LOST or in doubt. The
     report carries that mark, and a repair does not take it away. A torn tail that was
     released under a durable seal which names it is no such mark
     ([part 2](02-r17-streams-reconciliation.md#stage-then-decline)). Neither is one
     that the report names and that no statement on either disk denies
     ([part 13](13-building-the-messages.md#an-end-that-was-never-written)).

  If the seal ends below such a statement or has another frame there, asserted bytes are
  missing: `QUARANTINED`, as in
  [G-04](02-r17-streams-reconciliation.md#old-journal-stream-continuation-and-torn-tails-g-04-stream-route).
  If a statement that was on a disk cannot be read, or (3) fails, the closure waits; RAM
  that was lost with its node is no such statement.
  [Who ends that](08-rc01-close-and-notes.md#t2-who-ends). In neither case does anything
  become NO_EFFECT by this seal. If every such trace is gone too, nobody can notice.
  Decided 2026-12-24 after the review of the code: **a mark on any admitted disk** stops
  the whole cut, also one that rests on no absence, until a named person clears it. And
  if a node is lost behind an accepted equivalent, a grant without a choice waits: that
  disk may have held the only statement against the seal. Only a named person ends that
  wait, never time. *One exception, 2026-12-30:* if only the old sequencer is lost and
  [the rule for that](19-the-successor.md#without-the-disk-of-a) holds, the whole disk of
  O is enough.
  *Before:* the seal alone was enough. *Code:* `selection.Select` holds each seal against
  the sealed disk of every admitted node, and without all of them (but that of a lost A) no choice counts as
  absent; `recovery/survey` makes both from the bytes of the journals. No daemon calls it.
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
[guest trust design](../../lab/Retained-9p-authorization.md), selected on 2026-10-31,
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

The [AllOrigin model](../../../spec/tla/README.md#successor-all-origin-commitment-model-dz3)
and [recorded results](../../../spec/tla/AllOrigin-results.md) check separate bounded
normal/fault pipelines and six explicitly seeded B-then-X recovery component
graphs. Incoming implementation states must map to these classes without dropping
bytes or obligations:

| Incoming boundary class | Recovery treatment / seeded class |
| --- | --- |
| Grant/candidate/PREPARED_ACCEPT, no durable choice, including lost/delayed receipt | Keep reservation and uncertainty; sealed closed absence ([only if the seal does not end too early](#t2-short-seal)) or durable DECLINE needed. `staged` represents grant-only absence, not every partial append. |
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
override.** It follows [Architecture](../../Architecture.md),
[Cluster and ownership](../../Cluster-and-ownership.md), the
[multi-writer review](../../reviews/20261030-multiwriter-review.md) and the
[task reconciliation](../../reviews/20261030-task-reconciliation.md). It changes
no v1/E2 golden, no existing normal 3.0 byte and no serving-path code.

It does **need codec additions that do not exist yet**: two new record kinds
and one narrow graph-rule change, specified exactly in
[Codec dependency for R02](02-r17-streams-reconciliation.md#codec-dependency-for-r02). The existing 3.0 kinds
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
| B (owner-origin partner) | `WAITING(partner-transition)`. The node stays RECOVERING. Owner-origin completions are gated. Remote O+A operations may continue under the unchanged binding ([Recovery](../../Recovery.md#failure-policy)). A replacement B incarnation is installed only by `fr3`. |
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
[v1 appendix](10-v1-controller-and-validation.md#durable-controller-state-and-resumable-steps); which of its rules
are normative for all-origin is fixed in
[RC02](05-rc04-generations-rc02-entry.md#which-v1-controller-rules-stay-normative)). **Alive**: the event loop can report health; waiting is not a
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
| `STARTING` | `cluster.Load` registry, then `cluster.Start` takes the exclusive lifetime lock and persists a fresh incarnation ([Static cluster](../Static-cluster.md#exclusive-durable-local-lifetime)). The private control root is verified. The two **peer hints** are verified and loaded: the control-root installed-authority candidate (a) and the etcd pointer (b) (see G-06 and fact 4). Nothing from the old lifetime's journal is read yet, and the new incarnation takes no protocol role. |
| `EXCLUDING` | Positive exclusion of the old lifetime's write, choice and cache rights, including revocation through the recovery-only handshake. It waits only for the peers that the hints name as possible A for a closure ([below](#positive-exclusion-excluding)). |
| `LOCAL_VERIFY` | Every local origin stream is verified read-only, and torn tails are classified (G-04). Received replica copies are verified in the layout R13 chooses. The local installed-authority candidate is loaded. Completion sets RecoveryReady. |
| `DISCOVERING` | The current authority and sequencer are verified from the discovery source (G-06), over the sessions opened in `EXCLUDING`. Each closure is classified by the scope table. If the verified A has not confirmed revocation (because the hints did not name it), that closure goes back to `WAITING(exclusion)` for that one peer; after that A confirms, the closure discards its earlier `LOCAL_VERIFY` result and repeats `LOCAL_VERIFY` (with its torn classification) before `RECONCILING`. |
| `RECONCILING` | A verifies the successor's `LifetimeReport` for each old stream against A's ledger. A appends its `LifetimeSeal` (G-10). Every incoming boundary class is then resolved or gated as listed below. |
| `INSTALLING` | The seal is durable at A and A has sent it to the successor. A accepts the successor incarnation's protocol messages and rejects the old one's. The successor appends its reports to the continued streams and registers its fresh frontend/cache domain generation with A's barrier set. |
| `SERVING` | The node is an eligible origin. Its reads route to A's committed view. `CATCHING_UP` runs in the background for R placement, without gating origin serving. |

Readiness by phase. The all-origin transition phases are the ones in the
[transition table](#all-origin-transition-state-machine). The admin `state`
values are the ones in [Administration](../Administration.md):

| Phase | Alive | RecoveryReady | ServingReady | Admin `state` / `wait_reason` |
| --- | --- | --- | --- | --- |
| `STARTING`, `EXCLUDING`, `LOCAL_VERIFY` | yes | no | no | `RECOVERING` / phase name |
| `DISCOVERING` … `INSTALLING`; transition `DISCOVERED` … `INSTALLING` | yes | yes | no | `RECOVERING` / phase name |
| `SERVING` (restart or transition), with or without `CATCHING_UP` | yes | yes | yes, for that closure only | `SERVING` / empty, or catch-up lag |
| `WAITING(reason)` in any phase | yes | unchanged from the phase that entered it | no | `RECOVERING` / the reason |
| `NEEDS_OPERATOR(reason)` | yes | yes, unless the reason is local storage | no | `BLOCKED` / the reason |
| `QUARANTINED` | yes | no if local evidence is quarantined; yes if only remote evidence is | no | `BLOCKED` / `quarantined:<object>` |

**Combining closures into one admin value.** Admin `state` is reported per
volume ([Administration](../Administration.md)), and a volume belongs to exactly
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
option ([Readiness gating (R22)](../Replication-protocol.md#readiness-gating-r22));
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
  root, outside payload directories. A successor that `I3` stored lies
  [beside it](06-rc02-steps-and-partner-trigger.md#the-successor-authority-on-a-nodes-disk-t18)
  and counts only if (b) names it.
- (b) The current activation-authorization registration in etcd, as allocated
  in [Allocation is separate from activation](09-v1-authority-and-fence.md#allocation-is-separate-from-activation).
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
[Cluster and ownership](../../Cluster-and-ownership.md#coordination-without-per-operation-etcd-access):
stop when authority cannot be established, and allow no transfers without
quorum. If A is unreachable or not continuous, the closure takes the A row of
the scope table. R11/R19 implement the installer. This section fixes only the
source and the checks.

### Positive exclusion (`EXCLUDING`)

The old lifetime's rights end only with all four of these facts:

1. **Lifetime lock.** The successor holds the `cluster.Start` lock. The lock is
   free only when no live `Lifetime` holds it: the old process exited, or it
   called `Lifetime.Close`. By the [Static cluster](../Static-cluster.md#exclusive-durable-local-lifetime)
   contract, `Close` comes only after every service and socket of that identity
   has stopped and drained. The lock alone does not prove the old process is
   gone; facts 2 and 4 cover what it does not.
2. **Local cache domains.** Either a changed guest boot identity, or a local
   mount-table proof that every FUSE mount of the old session is unmounted
   normally (wait while it is busy; never force).
3. **Non-local client domains** (NFS guests by the
   [cache domain rule](../../NFS-guest-path.md#cache-domain-rule); retained 9p, frozen): positive exclusion
   through the frontend barrier contract, or the
   [native fence policy](09-v1-authority-and-fence.md#approved-isolated-fence-policy-native-vm-stop-v1).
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
   the confirmation is the session reaching recovery-only state. The
   [takeover session](12-participant-messages.md#the-takeover-session) is another
   one and confirms no revocation. In a takeover the old authority itself is closed
   instead: [how the four facts hold there](21-a-node-that-comes-back.md#a-daemon-that-was-started-again-in-its-guest),
   for B and C only.

   **A rollback** ([design](../../design/Rollback-in-the-daemon.md#what-keeps-the-old-history-out)) shows the four facts so:
   (1) `rollback-shut` holds the lock of the old directory, and no later start gets past its mark; (2, 3) no handle of
   before opens anything at the new volume; (4) all three old directories are shut, so no sequencer is left to
   revoke at. A launch that no statement names has no proof, but for one on
   [a disk that is lost](../../design/Rollback-in-the-daemon.md#a-disk-that-is-lost): a takeover since has ended it, or
   behind `L2` a person says that this one disk is gone.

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

