# Emergency activation, admission and exit, part 3 of 3: Exit, retention, gates and validation

> **What:** part 3 of 3 of
> [Emergency activation, admission and exit](../Emergency.md), lines 612-919
> of the old single file, moved unchanged except rebased links (task v55).
> **When:** for the final barrier and explicit exit, retention and
> stop-writes, format and implementation gates, and planned validation.
> **Sections:** Final barrier, coordination and explicit exit; Retention,
> archive and stop-writes policy; Format and implementation gates; Planned
> validation and interruption outcomes. This summary is not normative; the
> text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Final barrier, coordination and explicit exit

Exit is another manual plan-bound transition; no peer arrival, healthy etcd or
expired emergency timer performs it. Require every cluster volume intended to
return to service in the exit manifest, including full dependencies. Volumes not
ready stay explicitly unavailable under durable configuration/publication gates;
exit cannot quietly restore their old normal authority. Every reopened closure
must have the same ready owner/partner pair throughout its members.

1. Persist exit intent, complete closure reservation and deny-default policy.
   Close new mutation/transaction admissions on the survivor for all reopening
   closures; bound and resolve accepted work without inventing aborts. Reconcile
   partial joins and freezes against the immutable predecessor vector. Preserve
   old serving/cache domains and positively exclude them wherever the planned
   configuration/view transition requires, even if retaining this owner.
2. Capture a finite final cut vector F covering all normal selected history and
   all committed emergency operations, session results, prepares/decisions,
   home/ledger state, handles, affinity, control/fence and offline obligations.
   Resolve every slot affecting F; unavailable decisions keep exit blocked.
   Keep client publication gated while replay/cache transition is incomplete.
3. Require both designated owner and named peer in their actual prospective
   incarnations to **durably hold** F's complete recovery graph and payload bases.
   Sync all-origin source/closed-frontier/emergency evidence and decision
   replacements; verify both durable receipts and complete contiguous coverage,
   not received/applied maxima or RAM ACKs. Install/apply F and shared closure visibility behind gates
   on both. A restart invalidates fresh readiness, not earlier durable decisions.
4. Reconcile/rebuild dedicated coordination from independent local roots. Bind
   its new logical lineage to this generation, exact predecessors, promises,
   guards and approved exit plan. Reconcile or supersede stale allocations with
   fresh configurations/epochs/terms; a reset etcd revision is not a higher
   authority. Never merge old etcd members/quorum into the new lineage. Use only
   controlled bootstrap/recovery procedures; coordination quorum and storage
   pair are independent prerequisites.
5. Durably install successor normal authorities for every reopening member on
   both nodes, with real distinct owner/partner, exact incarnations, retained
   emergency predecessor evidence, F and new coordination authorization. Bind
   one exit/closure visibility vector and positive old-path fence evidence.
   Reject early normal acceptance before that vector is complete. Keep all
   excluded members barred and their async/offline coverage obligations pinned.
6. At both nodes persist `NORMAL_REQUIRED` for the successor vector: every new
   protected operation/completion requires its actual origin's durable fragment
   and the designated distinct memory recipient under the ordinary Durability
   contract (A for remote origin, B for A-origin), plus the shared view barrier.
   Finish and verify cache/mount publication barriers and matching activation
   authorization.
   Persist the matching independent `EXIT_COMMITTED` record and admission policy
   **before** releasing any workload gates. Only now assert ServingReady. The
   stronger two-durable-copy F barrier does not change ordinary fsync afterward.

The successor normal authorities retain the emergency recovery generation and
link its exact history; exit is not a return to the pre-emergency generation.
Coordination reconstruction uses that already explicitly authorized new recovery
lineage. A further loss selection or designation change requires its own new
generation/approval; it cannot be hidden inside an exit or bootstrap retry.

There is no local-only completion after a node has installed `NORMAL_REQUIRED`.
An interruption from exit intent through gate release resumes the same attempt
and keeps gates closed until the complete vector is revalidated. Do not erase
intent, roll back modes independently or automatically resume emergency writes
because coordination/pair readiness failed. Abandoning/superseding exit needs a
new reviewed administrative transition that reconciles all partial authorities,
pins and fences. Late messages cannot revive either predecessor serving mode.

A ready A/B pair permits activation only after complete all-origin recovery
coverage; its size does not prove that coverage. Replica placement stays explicit
and separate from the admitted normal origin set S. All remaining barred peers
require later manual recovery-only admission, full catch-up and explicit role
authorization. Completed exit does not make a formerly barred
member eligible for automatic normal rejoin. Persist those exclusions in normal
admission authority until individually cleared. Subsequently an unbarred known
normal member can use ordinary automatic recovery (M02), without automatic
former-owner failback. Extra membership replacement still needs its own protocol.

Stale etcd launched from old disk/snapshot is barred by launch guards, transport/
credential restrictions and lineage validation; quarantine it rather than trust
an old quorum, watch event or lease. All nodes check local emergency/exclusion
state before consulting normal coordination. Old etcd data is evidence to
reconcile, not authority to remove the bar. If a new coordination lineage cannot
be established safely, exit remains blocked while the current safe mode/gates
persist; etcd recovery alone cannot restore missing storage evidence.

**EM16 exit controller (`internal/emergency/exit`; decided 2026-12-13 under the
owner's delegation; the owner may override).** A pre-zq3 simulation
component; nothing wires it into serving, the daemon or the lab.

- *Phases.* Steps 1-6 run on the registry phases EXIT_INTENT, PAIR_DURABLE,
  NORMAL_REQUIRED and EXIT_COMMITTED, one exact-predecessor CAS each. Start
  checks the action-5 plan and approval (digest, transition, registry,
  window) against the current EMERGENCY_ACTIVE record and CASes EXIT_INTENT.
  The EXIT_INTENT step holds the reservation and deny-default policy, freezes
  admissions, captures F as one kind-10 checkpoint per closure, collects both
  receipts and CASes PAIR_DURABLE citing the checkpoints and the FinalCut. The
  PAIR_DURABLE step rebuilds coordination, derives the successors, installs
  them at A and then B, and CASes NORMAL_REQUIRED citing ExitPrepare with the
  MODE_INSTALL vector. The NORMAL_REQUIRED step activates every closure in the
  new lineage and CASes EXIT_COMMITTED with ExitCommitted. Only then does each
  node durably record EXIT_COMMITTED. The activation is read again, and only
  after that are the gates released (ServingReady). Every step output is
  stored once before its CAS, so a resumed attempt publishes the same bytes.
  Resume takes the plan and approval from the registry and does not recheck
  the approval window: an interrupted exit resumes the same attempt
  (l.668-672), unlike EM12, whose activation waits once the window closes.
- *Pair.* The exit Plan has two proposed launches: A, the designated node's
  current launch, and B, the Plan's `peer`, which must hold an unrevoked
  recovery-only grant. The Plan has no successor descriptors (this changes
  D7): the rebuilt lineage's revision and fresh configurations exist only
  after step 4, so an approved Plan cannot name the authority hash.
  `ExitPrepare.successors` binds the exact authorities. The case B =
  designated node is not built.
- *Fence evidence (review round 1).* An exit publishes no new form-2
  LaunchEvidence, and its Plan has no descriptors for the form-2 request
  binding (Emergency-format l.445-449) to compare. The old paths are fenced
  as follows. The emergency's own form-2 LaunchEvidence, already in the
  verified record graph, is carried as `FinalCut.fences` and folded into each
  successor's `FenceLineage`. The predecessor normal3 authorities can no
  longer commit: coordination is rebuilt as a new lineage that refuses their
  lineage and its predecessors, and each successor's promise excludes their
  selection certificates. The emergency writers are exactly A and B, frozen
  at step 1. Every other member of S is barred before NORMAL_REQUIRED.
  Format consequences: the kind-8 row of the 2.1 D-table, the D3 descriptor
  paragraph and the D7 intro say that no tag-3 descriptor occurs. The tag-3
  descriptor encoding and its vectors stay defined but unused.
  *Rejected:* (1) a second exit Plan and approval after step 4, carrying
  tag-3 descriptors and a new form-2 LaunchEvidence. A resumed exit would
  then wait on a fresh approval after A may already hold NORMAL_REQUIRED,
  against l.668-672, and the descriptors would bind the same hashes
  ExitPrepare already binds. (2) Pre-reserving the rebuilt revision and
  configurations before approval so that the Plan can name the authorities.
  Step 4 runs after F, so a pre-reserved lineage would be bound before the
  barrier it must follow.
- *Receipts.* A PairReceipt counts only for exactly the planned launch (node,
  incarnation and launch UUID) and the stored checkpoint. Its durable vector
  must cover every cut position. Install receipts must also name the whole
  MODE_INSTALL vector. B's vector must equal A's: B copies A's frames byte for
  byte. Receipts are matched to checkpoints by checkpoint ref, never by
  position, because a node answers in ref-set order. Once a node holds
  NORMAL_REQUIRED it refuses a new hold, and it refuses an install of another
  exit before persisting anything.
- *Successor (D7).* Registry and RegistryRevision come from the rebuilt
  lineage. ManifestVersion and ManifestSHA256 come from the B checkpoint's
  visibility affinity. Each volume's epoch is the reserved one, above the
  highest epoch of F's emergency stream and of the predecessor normal3 source
  streams. FenceLineage holds the tag-3 fence predecessor hashes plus the E2
  identity of each `FinalCut.fences` object, because the predecessor
  authority's own lineage bytes are not available. Installation goes through
  `recovery/transition.InstallLocal`. Its TransitionPromise names the exit
  transition, the tag-3 fence predecessor, the rebuilt revision, the
  successor epoch and term, and, as exclusions, the predecessor normal3
  selection certificates. The E2 fences are bound by FenceLineage, because
  normal3 refs never name E2 objects.
- *Coordination.* `MemLineage` is the rebuilt lineage on the coord memory
  backend. It is a new store that refuses to reuse the plan's lineage or its
  predecessors. It installs a normal policy whose volume histories carry the
  emergency generation and the epoch floors, reserves each closure (RC10,
  trigger COLD) and activates it with A and B before EXIT_COMMITTED.
- *Nodes.* A node persists `ExitPrepare.barred` (it only grows) before it
  persists NORMAL_REQUIRED. After that, `Protect` refuses local-only
  completion for good, across restarts. A node opens its gate only while it
  durably holds NORMAL_REQUIRED and an EXIT_COMMITTED that carries its own
  vector and receipt. The gate oracle of sim E03 checks that no ServingReady
  comes before the registry's EXIT_COMMITTED and both nodes' records.
  `Admit` and `Rejoin` check the exclusion set before anything else, so a
  barred node is refused in every role whatever its authority, epoch or
  lineage.
- *M02.* D7 bars every member of S outside the pair. The unbarred known
  member that rejoins is therefore a pair node coming back in a new launch
  with its older pre-emergency launch as `Old`, run through the RC15 rejoin
  machine (never A). The barred member is refused before the machine
  starts.
- *Not in EM16:* volumes left unavailable at exit (the exit scope must equal
  the emergency scope); publications, cache barriers and normal protection
  evidence in ExitCommitted (empty until EW1); the real MODE_INSTALL frame
  bytes (the sim identity is a digest of exit and position, EW1 journal
  writer); GATED and abandoning or superseding an exit; a 2.0 exit;
  clearing a barred node (O5, membership tasks); durable node and step stores
  (memory only in sims).

## Retention, archive and stop-writes policy

Retain the complete emergency graph for every offline/barred assigned replica.
The obligation persists across generation and configuration changes; do not drop
membership to free space. It includes payload bases, redo/decision/request/session
evidence, permanent floors/tombstones/rejection mappings, affinity/homes, promises,
fences, pins and control lineage. Checkpointing one participant or a receiver's
memory ACK cannot release it. GC/retention and closure transitions serialize.

Select **stop writes by default**. A concrete run declares per-volume and aggregate
allocated-byte ceilings, protected completion/recovery reserves, memory queues,
retained archive/snapshot/staging charges and maximum mutation/backlog bytes.
Admission forecasts the entire closure's worst-case redo, result, checkpoint and
decision completion before accepting work; reserve emergency control/exit space
separately from workload credits. Reuse the admitted canary capacity profile,
never assume emergency mode adds capacity. Its initial thresholds are
[2.5 GiB aggregate or 75% of a base allowance](../../Canary-volumes.md#storage-quota-translation-and-readiness),
whichever is reached first, with a 3 GiB hard planned-use ceiling and 1 GiB
protected headroom inside the 4 GiB per-node reservation. Individual child caps,
all other resource equations and bounded fixture limits remain binding. These
are design candidates requiring actual admission, not measured available space.

Before a threshold/reserve violation, stop new mutations and return explicit
capacity/backpressure errors before admission. Finish or reconcile accepted work
within reserved resources, preserving committed outcomes; never abort COMMIT to
free space. Reads may continue only with valid authority/freshness and adequate
resources. Threshold uncertainty, sync failure or underestimated completion cost
gates the affected closure and reports required bytes. Snapshot holds, failed
resources, encrypted export staging and outer lab-replication growth remain
charged; do not prune others' snapshots or change snapshot ownership.

Archiving is optional only under an explicitly configured, bounded recovery
profile. Before deleting a local segment, durably publish and verify a complete
immutable archive recovery set: exact typed frames or a compatible paired closure
checkpoint plus every needed suffix, payload base, dependency and rejection
mapping, hashes/lengths, lineage, holds, destination identity, available independent
keys and durable retrieval/coverage manifest. Verify retrieval/integrity within
the declared budget and pin that source for each offline obligation before
retention advancement. A copy command, timestamp, catalog alone, best-effort
upload or snapshot of only one home is insufficient. External tooling owns
snapshot/backup scheduling; archival cannot imply an unimplemented uploader.

Replacing literal replay with a checkpoint/baseline changes the peer's recovery
method and must be declared in the plan. If literal history is promised, retain
its exact records in the archive. No admitted archive destination/capacity or
failed verification means keep the local history and stop writes. Copies on
the survivor's same disk can relieve a layout quota only if separately budgeted;
they add no disk-loss protection. Even an independent archive protects only its
verified cut; later emergency writes still have one-copy exposure. Disk loss
without a complete external recovery set leaves the closure unavailable and
requires a new explicit recovery/loss plan, never fictitious redundancy.
The decided admission, reserve, obligation, archive-verification and trim-gate
rules are the [EM17 decisions](../Emergency-format.md#em17-emergency-retention-decisions).

## Format and implementation gates

**Version 1.0 cannot implement this design.** Its `Authority` requires a distinct
partner, `Binding`/configuration vectors contain normal Authority, and normal
COMMIT/DECISION/RESULT, RECOVERY_SELECT, retention and checkpoint validation depend
on normal partner ACCEPT/majority evidence. A missing partner, self-partner,
fabricated ACCEPT, opaque authorization blob or relaxed v1 validation is invalid.
This specification changes no shared codec, record kind, storage format or model.

Require a separately specified mandatory format/protocol upgrade before any
emergency activation. The follow-on schema task must define a typed
`EmergencyAuthority` (cluster/generation/transition, designated node/incarnation,
closure/history vector and authorization lineage), a tagged normal/emergency
authority reference, and typed activation, local commit/decision proof,
admission/revocation, checkpoint/retention and final-exit evidence. Emergency
protection must have its own locally durable dependency predicate; v1 normal
ACCEPT keeps its current meaning. All authority-bearing bindings, anchors,
results, recovery selections, manifests, segment readers and receivers must
validate the tag and exact predecessor graph. Existing frames retain original
bytes/creator identities; copying never rewrites an old normal proof as emergency.

Use a new mandatory journal/protocol version with explicit migration markers and
feature negotiation; assign its exact byte schema and version in that task,
with strict bounded parsing and positive/negative vectors. No skippable extension
or silent downgrade is allowed. Upgrade an entire dependency/recovery unit behind
closed gates, retain an independently recoverable old unit, and confirm every
future serving/receiving replica, checkpoint/archive/snapshot reader and recovery
tool understands the new version. Exit does not downgrade history to v1: the
new normal stream still references emergency evidence that only upgraded readers
can interpret. An old barred peer must upgrade before recovery-only admission.

Keep responsibilities separate: the admin/runner records approved intent; the
independent control registry enforces generations/admission; the broker proves
execution exclusion; replication/recovery verifies selection/commitment; storage
persists exact bytes; adapters enforce view/cache gates. No layer may mint another
layer's proof from a successful RPC or status bit. Implementation tasks must cover
the versioned schema/upgrade, emergency controller/admin API, broker integration,
retention/archive verification and approved scenario evidence before publication.

Task `qw3` specifies those exact schemas and loss-identity rules in
[Emergency-capable format 2.0](../Emergency-format.md). Task `rr3`
supplies version/compatibility foundations; `rw3` implements the emergency codecs
and reader/upgrade gates before `lr3` activation can be implemented. Existing
`mr3` covers named admission, exit and archive/stop-writes behavior, and `sr3`
retains the separately approved infrastructure evidence gate.
Composition with normal 3.0 is format 2.1 ([EM01 addendum](../Emergency-format.md#normal3-composition-emergency-format-21-em01-addendum)).

## Planned validation and interruption outcomes

| Scenario | Required safety evidence; no runtime pass claimed |
|---|---|
| E01: activation without positive exclusion | Refuse despite quorum loss, valid admin identity, old etcd majority or higher claimed epoch. Wrong/partial/replayed proof, hung stop, unavailable management or missing guard cannot activate. |
| E02: survivor restart; old peers boot | Persisted generation/designated node/deny policy wins before networking. Replay exact durable emergency outcomes; new incarnation/cache proof is required. Barred old launches/etcd cannot resume, and no old peer autojoins. |
| E03: named admission and every exit edge | Peer remains recovery-only through partial baseline/suffix, grant restart, lost replies and final-barrier crash. Both durable B graphs precede successor installation; NORMAL_REQUIRED on both and complete exit publication precede workload release. No fallback local-only completion. |
| E04: capacity or survivor disk loss | Reject/backpressure before reserves; preserve accepted outcomes/pins. Verify any archive completely before trim. Disk loss recovers only verified external cuts or stays unavailable for explicit loss choice. |
| M02 / SEC05 | A known unbarred normal peer can recover automatically after normal reconciliation. An emergency-barred peer with valid transport/old configuration cannot; recovery-only grant never permits serving or ordinary ACKs. |
| Multi-group dependency and loss | Partial joins, moved directories, foreign homes, immutable anchors, protected COMMIT with incomplete INSTALL and unknown requests all gate the complete closure. No half-transaction, duplicate retry or home reclamation. Explicit loss preserves old outcomes as evidence and excludes their IDs from reexecution. |
| Stale lineage and upgrade | Old etcd snapshots/quorums, restored control, stale broker evidence, unsupported emergency version and v1-only receivers fail closed without rewriting/deleting bytes or lowering promises. |
| Interrupted transitions | Crash before/after every intent, sync, pointer publication, fence, grant/revoke, barrier receipt, normal-mode install and gate release reconciles the same transition. Partial publication cannot serve; failed resources and all required histories remain available for inspection. |

Collect approved-plan/authorization digests, real identities and resource bounds,
control revisions/lineage, exact fence/guard artifacts, selected closure graph and
known/uncertain outcomes, durable emergency proofs, grants and denied attempts,
final pair receipts, coordination/successor vectors, mode/admission/ServingReady
changes, retention/archive coverage and remaining resources. Compare with an
independent acknowledged-work/request oracle, including uncertain replies,
object-home integrity and shared visibility. Native cases use guest-local FUSE
only; Rocky/9p and physical-host power remain separately unsupported profiles.

The existing normal-commit TLA+ model does not prove this protocol. The separate
[bounded Emergency model](../../../spec/tla/README.md#emergency-activation-and-exit-nx3)
checks singleton intent, exact lineage, exclusion, protected identity/outcome
preservation and explicit exit within its documented finite bounds. It does not
establish loss selection, arbitrary dependency discovery/retention, broker or
codec implementation, or daemon/kernel/VM behavior. Its local TLC checks confer
no infrastructure authority. Every future critical infrastructure exercise or
disruptive window needs its own approval.
