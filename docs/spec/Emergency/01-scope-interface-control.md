# Emergency activation, admission and exit, part 1 of 3: Composition, scope, operator interface and control

> **What:** part 1 of 3 of
> [Emergency activation, admission and exit](../Emergency.md), lines 21-306 of
> the old single file, moved unchanged except rebased links (task v55).
> **When:** for the all-origin composition, scope and irreversible outcomes,
> the operator interface and the durable control record. **Sections:**
> All-origin normal-history composition (gz3); Scope, authority and
> irreversible outcomes; Concrete operator interface; Independent durable
> control and restart. This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## All-origin normal-history composition (`gz3`)

The [all-origin takeover contract](../Takeover.md#all-origin-recovery-unit-and-evidence)
governs recovery of **pre-emergency normal history**. Its origin durability and
source inventory replace every fixed-owner normal-prefix assumption. Inventory
all prior admitted S and used A/B ledgers independently of placement R; an outside
origin W may hold the only durable COMMIT/result while A's newer committed view
exists only in RAM. Emergency designation, physical exclusion and a local selected
maximum do not supply those bytes, close an issued grant or prove absence.

A non-loss activation requires the complete sealed-origin survey or positive
exclusion plus exact verified durable equivalents, including the complete issued-
grant frontier and all choices/results/dependencies. Resolve ordinary grants by
exact durable DECLINE or proven closed absence
([only if the seal does not end too early](../Takeover/01-recovery-unit-and-restart.md#t2-short-seal))
for NO_EFFECT; adopt/reprotect an
exact durable COMMIT even if selection/result was unknown. Preserve transaction
COMMIT and bound prepare/home/claim ledgers. Missing unique source/frontier gates
the closure until recovery or separate explicit whole-closure loss selection.
Actual loss of W's unique disk and A's volatile tail is the accepted normal
multi-loss gap, not emergency proof of ABORT. Keep unknown results/old anchored
IDs protected and report their uncertainty in the loss plan.

On activation durably materialize the full selected graph, source/dependency
manifest, claims/results, permanent identity/rejection state and all offline/
backup/snapshot pins on the sole survivor before local-only serving. Retain source
obligations until verified durable replacements and protected release. Emergency
writes have their own local-durable protection and cannot retroactively validate
an old normal COMMIT lacking evidence. Survivor restart uses that exact manifest
plus suffix and independent deny-default control; it cannot bootstrap from an old
applied tree or a shorter stream. Recovery-only peer admission transfers the
complete graph and pins, never just the survivor's most recent owner-local stream.

Exit must retain the full closed normal-origin inventory and issued-frontier
evidence, resolve emergency work, then durably materialize the whole final graph
on prospective A and distinct B before installing successor normal authority.
The restored normal admitted set S, exclusions and per-volume R are explicit;
recovery-only or barred peers do not silently gain origin/reader eligibility.
Every still-admitted origin remains eligible to write every volume. After exit,
remote W+A uses W durable plus A retained RAM; owner-origin A uses A durable plus
B RAM. The stronger two-disk exit cut does not add a third synchronous host to
remote operations or change ordinary fsync. An unavailable B only blocks owner-
origin completion while unchanged-authority remote operations meet all gates.

The existing synced local daemon uses independent local `Gen0` authority. It is
neither normal ServingGrant/replication acceptance nor an implemented emergency
controller. Its local publication and checkpoint fixtures cannot authorize normal
activation, emergency designation, source trimming or cache/fence claims. The
emergency-capable representation is separately versioned from normal 3.0; no
missing/self partner, normal flag or codec upgrade creates emergency authority.
No approved fence action set is expanded: only enrolled hfs-test0–2 graceful stop
within 120 seconds with positive stop proof and restart inhibition is approved.
New origin/cache targets need a separate user policy decision or verified
cooperative closure. Rocky/9p, f3 host, force/reset and production remain excluded.

## Scope, authority and irreversible outcomes

Emergency mode is one cluster-wide administrative state with one designated
serving node. Every other node is barred from workload reads/writes, ownership,
automatic rejoin and normal replication sessions. The survivor may publish only
explicitly recovered closures. Other closures stay unavailable; declaring a
cluster emergency does not certify all its data recovered. There is no claim
that Kubernetes control-plane quorum survives a one-node emergency.

The recovery unit is Takeover's complete dependency closure: growing affinity
and partial joins, predecessor manifests, outstanding prepares/decisions,
immutable session/request anchors and bound coordinators, foreign object homes,
moved directory descendants, lifetime ledgers, handles, checkpoints and recovery
pins. An empty source root or terminal transaction does not release a home or
anchor. If discovery is incomplete, gate every possibly dependent member and
report uncertainty; do not recover a convenient subset. Independent fully
discovered closures can remain unavailable without blocking a recovered closure.

Allocate a fresh random emergency recovery-generation UUID and transition UUID,
linked to the exact prior generation/configuration/history vectors. UUIDs do not
order competing generations. A larger epoch, newer timestamp, administrator's
local record or restored etcd revision never establishes exclusion. Generation
selection is serialized by the authenticated administrative workflow and exact
external fence/launch guards. Concurrent incompatible plans must conflict and
remain gated, rather than each declare itself the survivor.

For the initial single-host native profile, the independent host-side control
registry used with the guarded launcher must CAS one cluster-wide emergency
intent against its exact predecessor, binding the generation, designated node
and approved-plan digest before any fresh launch or serving authorization. All
enrolled launch paths consult that same durable registry; grants distinguish
the sole designated serving launch from recovery-only launches. A second runner
or survivor-local file cannot allocate another designation. Registering a new
intent cannot release old guards. This is a required broker/control extension,
not a claim existing lab scripts supply it, and adds no stop/power action to the
approved fence policy. Loss of this registry's continuity blocks activation;
replicating or restoring an old copy does not create a second authority.

**Registry and coordination policy (G5, EM11; decided 2026-12-13 under the
owner's delegation; the owner may override).** The host registry is the only
emergency authority. The etcd emergency `Policy` (Coordination format 1: mode,
generation, serving node, recovery peers) is a mirror that the apply workflow
writes by compare-and-swap only after the registry's INTENT CAS and before
EXCLUDING (Emergency-format D9 source 1); the registry refuses INTENT ->
EXCLUDING until a linearizable read shows an emergency-mode policy, and for a
2.1 plan observed linearizably only at a modification revision above the
observed one (so a superseded attempt's mirror does not count). When the two
disagree,
denial wins and only the registry grants: registry emergency with etcd normal
keeps every emergency restriction (a node consults its local emergency state
first); etcd emergency with the registry ENROLLED or EXIT_COMMITTED grants no
emergency serving or recovery right, and normal allocation stays blocked until
an operator restores the normal policy by its own CAS. The mode rule for the
D9 actions not fixed there: admit, revoke and exit need the emergency mirror
when the read is linearizable (a local read proves neither mode); resume and
supersede accept either mode. Every action refuses while `loss_hold` names a
scope closure or the closure of an unavailable volume. Implemented by
`internal/emergency/registry` (Emergency-format "EM11 registry decisions").

Preserve protected ordinary COMMITs, transaction decisions, exact redo,
claim/binding/result identities and retirement/rejection state wherever their
evidence survives. A decision already COMMIT cannot become ABORT because the
partner is absent, INSTALL failed or a client timed out. A prepared transaction
without sufficient decision evidence waits; a lone survivor cannot invent
complete old-origin survey/frontier evidence or prove absence from its missing
local record. Reuse Takeover's
semantic selection rules wherever their real evidence is available. Without
that evidence, wait/recover another source or present a separate explicit loss
plan; the emergency flag alone supplies neither bytes nor absence proof.

A loss plan names a consistent whole-closure baseline/cut, excluded old suffixes,
known missing dependencies and uncertain client outcomes. Preserve the old
recovery unit and quarantine branches. Select all effects of a transaction or
none in the new loss lineage; never expose a dangling home or half a decision.
This can deliberately omit an old committed outcome, but cannot rewrite its old
decision as ABORT or certify it never occurred. Old anchored IDs from excluded
or uncertain history remain rejected/indeterminate through durable generation
rejection mappings, never executable as fresh requests after an earlier baseline
is restored. A missing request list is not proof the list is exhaustive. Loss
approval must cover that uncertainty and the whole dependency closure.

When old history is missing, absence of a claim cannot authorize registration
of an unknown caller-provided session nonce. The current `RequestID` contains no
recovery generation: a new generation flag, a list of discovered old IDs or
randomness alone cannot prove that new registration excludes all old IDs. Loss
activation must preserve complete permanent rejection authority, or establish
a genuinely fresh session/anchor/principal identity namespace that cannot alias
any old `RequestID`; old IDs remain rejected/indeterminate. The follow-on schema
task must specify and verify that versioned mechanism, including registration
and routing before pathname resolution. If neither exclusion proof is available,
loss activation remains unsupported and gated. This adds no restriction to
non-loss activation with complete verified identity history.

If excluded redo might already have modified payloads, install the selected
paired baseline plus complete selected suffix into a new private destination.
An older catalog on top of contaminated live payloads is not rollback. Missing
clean bases, homes, anchors or permanent rejection evidence blocks activation.

## Concrete operator interface

Specify a future `hfsctl emergency` client over the restricted local Unix-domain
administrative socket described by Security. Commands below are interface
contracts, **not installed commands**. Read-only status/preview requires status
privilege; effects require a separate recovery-administrator privilege with OS
peer credentials. A transport or replica credential cannot invoke them. Remote
use goes through authenticated administration, not an unrestricted replica API.

| Command contract | Result and limits |
|---|---|
| `status` | Mode, generation/designated node, phase/revision, exact closure/volume gates, missing evidence, fence/guard coverage, admitted recovery peer, retained bytes/budget and last durable progress. No file contents, keys or credentials. |
| `preview activate --survivor NODE --scope MANIFEST --out PLAN` | Inspect available local evidence without executing fences, opening serving gates or installing policy. Produce immutable canonical plan bytes, digest and a human-readable comparison. Missing remote evidence is reported, not obtained through an unapproved lab operation. |
| `preview admit --peer NODE --closures MANIFEST --out PLAN` | Bind one named existing member's identity/new incarnation, recovery-only scopes, staging, source generation, catch-up pins, launch constraints and budget. No normal role is granted. |
| `preview exit --peer NODE --out PLAN` | Enumerate every closure to reopen, recovered pair, final barrier procedure, coordination lineage, offline obligations, authority/cache transitions, prerequisites and exact effects. |
| `apply --plan PLAN --approval APPROVAL` | Verify the exact digest and authorized action/scope, CAS the expected durable predecessor revision, persist intent, then execute only that plan. Identical retries query/resume its transition UUID. A changed target, cut, loss policy, incarnation, fence domain or budget requires a replacement plan and appropriate approval. |
| `status --transition UUID` / `resume --transition UUID` | Reconcile the same durable attempt and evidence. Resume cannot enlarge its authority; expiry of execution authorization or a new disruptive window leaves it waiting for approval. |

Plans include cluster/run identity, expected control revision and full predecessor
lineage, proposed generation/designated node, sorted closures and dependency graph,
selected histories/baselines, unavailable volumes/outcomes, all old serving/cache
domains, enrollment/policy/verifier digests, exact fence/launch operations,
coordination handling, format capability, bounded resources/deadlines,
preservation and restoration inventory. The preview distinguishes normal
origin-durable/distinct-node-memory guarantees from emergency local-only guarantees.

The operator explicitly approves actual activation and any known/uncertain loss;
a normal-mode approval or generic `--yes`/`--approved-run` cannot stand in for
either. Named admission and exit are manual administrative actions, not automatic
health transitions. Approval binds the reviewed plan; it is not a claim that a
client-side file is a cryptographic credential. The future authorization codec
must bind authenticated approver identity, action, plan digest and permitted
execution window, audit it independently, and reject replay/conflicts. No new
signing service or broad fence authority is presumed by this UX.

Local document/format review, unit tests and simulator checks require no emergency
approval ceremony under the routine-work delegation. Infrastructure installation
and each critical runtime exercise follow
[Test automation](../../Test-automation.md); do not use preview to trigger SSH,
mounts, discovery workloads or disruptive infrastructure checks without their
own applicable authorization.

## Independent durable control and restart

Store emergency control on independent local node/cluster storage, outside every
per-volume rollback and outside HomelabFS workload paths. Use the approved run's
control binding in the native lab; verify its actual dataset/mount identity before
access, never fall back to an OS directory if missing. Keep the plan, approvals
and exact control/fence evidence externally as well. Broker launch guards remain
on host-local storage outside VM disks, with the external copy Takeover requires.
Boot disks, local keys, admin endpoint and control must work without workload
publication or etcd quorum. The periodic f2 lab receiver is not live authority,
a launchable replacement or a self-contained application recovery checkpoint.

The future strict versioned control record must retain at least:

| Field group | Required semantic content |
|---|---|
| Identity/lineage | Cluster/run UUIDs, record version, transition UUID, previous record digest/revision, emergency generation, predecessor normal/emergency and coordination lineage, designated node UUID, authorized current incarnation and launch binding. |
| Policy | Cluster-wide deny-default emergency override, complete barred member list, allowed recovered closures/views, named recovery-only grants/revocations, normal-member obligations, format requirements and approved-plan/authorization references. |
| Recovery | Complete closure/predecessor manifests, selected cut/history and baseline references, unavailable/excluded ranges and request uncertainty, loss authorization/rejection mapping, applied/visibility state, durable source/payload/decision/anchor graph and pins. |
| Execution | Phase, per-step intent/completion, wait reason, exact fence/guard/artifact bindings, current capability/session revisions, coordination reconstruction, final pair barrier and exit readiness/publication vector. |
| Retention | Per-volume and aggregate budgets, reserved completion/recovery space, durable coverage/archive manifests, snapshot/transfer/offline pins and last verified progress. |

Publish immutable records with exclusive creation, file sync, atomic pointer
replacement and parent-directory sync; retain the predecessor and referenced
artifacts. Serialize transitions and GC. An ambiguous sync result keeps gates
closed and the candidate/predecessor preserved. Partial closure fan-out cannot
open one member; the complete published vector and independent control decide
readiness. A phase label alone is never proof of a protocol predicate.

Every start first loads identity, highest promises, emergency restrictions and
current guarded-launch evidence **before** network acceptance or mount/workload
publication. The designated node starts `RECOVERING_EMERGENCY`, replays the
complete selected durable suffix and reconciles its current incarnation. Other
members start barred even with old normal registry entries or valid transport
keys. Unknown/corrupt/missing control or conflicting lineage fails closed; no
“normal by default” interpretation or formatting of a replacement control file.

**Boot gate and emergency authorizer (EM13; decided 2026-12-13 under the
owner's delegation; the owner may override).** Implemented by
`internal/emergency/gate`. The boot decision reads the enrolled identity and
member list, the node's durable witness (registry, highest control revision
and ref, highest guard revision), the exact CURRENT Control bytes and the
broker guard state, and decides without I/O: an inactive Control (ENROLLED,
EXIT_COMMITTED) boots normal; while active, the designated node boots
`RECOVERING_EMERGENCY` only as exactly `Control.Current` (no current launch,
another launch or another incarnation refuses) and every other member boots
barred. A load error, decode failure, a Control below the witnessed revision,
another record at the witnessed revision, another registry, or a guard below
the witnessed guard revision refuses; the caller persists the returned witness
before acting. The emergency `transport.Authorizer` delegates to the normal
authorizer only while the Control is inactive and the etcd mirror is absent or
a valid normal policy; an inactive Control with an emergency mirror, or any
policy that fails to verify, denies every stream frame. While active it admits
only HFST 1.0 `Data`/`ArtifactChunk` from the designated current launch to a
grantee and `Need`/`Fetch`/`Progress` back, with the frame binding equal to the
grant UUID, on the session between exactly those two launches. A grant counts
only when it is cited, unrevoked, recovery-only, of this registry/generation,
sourced from the designated node, and the mirror (emergency, same generation
and serving node) passes `CheckRecovery` for every scope volume; a grant from
any other source is not admitted until a later task defines it. `Accepted`,
`Receipt`, stream open/resume and normal control are never recovery kinds.
Install closes established sessions by pinning incarnations, never by a
plain endpoint revocation (which only a newer registry lifts, so a later grant
could never connect): every peer without a right is pinned to a reserved
barred incarnation that no launch presents, so its handshakes fail; the paired
peer is pinned to its granted or designated incarnation, which lifts its bar
when an admit follows an emergency install without grants; an unchanged
pairing keeps its sessions and every frame is rechecked; leaving emergency
bars every peer and the exit workflow pins their reconciled incarnations. Pins
survive an endpoint registry install, but a failed pin falls back to a
revocation that the registry install clears, so the node repeats Install after
every registry install. An install older than the installed Control is refused
and changes nothing. The Authorizer has no clock: a grant's budget deadline
takes effect only when the registry's revocation reaches Install.

A survivor restart preserves emergency generation, local-only durability mode,
barred peers and pending transitions; it never exits or loses offline obligations.
Its new incarnation cannot inherit old receipts or cached execution rights.
Verify continued exclusion of every old serving domain, including the survivor's
own previous descriptors/mappings, before publishing a new serving generation.
For the initial native policy this can require positively stopping the old
survivor VM launch and a separately authorized fresh recovery-only boot. Sync or
transfer every accessible unique volatile tail before a voluntary stop. A daemon
restart, guest reboot report or apparent empty process list is insufficient proof.
If that disruptive window is not approved, remain gated; do not silently request
a new stop. A crash-completed old stop can be reverified under the same operation
and guard, but cannot be invented after supervisor continuity is lost.

Restoring an older control snapshot cannot lower promises or remove an external
bar. Reconcile against the current external plan, generation and guard registry.
Loss/rollback of all independent witnesses is an authority-reconstruction incident
requiring a fresh reviewed plan, not automatic emergency restart.

