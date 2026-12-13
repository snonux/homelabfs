# Emergency activation, admission and exit

Status: design contract for `kr3`, 2026-10-28. This protocol, its administrative
interface and its emergency journal encoding are **unimplemented**. It applies
only to disposable lab/canary volumes and synthetic data. It establishes no
runtime evidence, production authority or permission to execute an emergency.

Paul delegated routine design choices, including operator UX. The concrete UX
below uses that delegation. The acceptable initial fence is the already approved
[native-vm-stop-v1](Takeover.md#approved-isolated-fence-policy-native-vm-stop-v1),
without expanding its action set. Each actual activation, loss selection,
infrastructure installation and disruptive VM window retains its explicit approval
requirement. Approval of this design is not approval of those actions.

Read [Takeover](Takeover.md), [Power lifecycle](Power-lifecycle.md),
[Durability](Durability.md), [Transactions](Transactions.md),
[Journal format](Journal-format.md), [Backing store](Backing-store.md) and
[Security](../Security.md) together. Normal recovery uses Takeover; losing a
partner, etcd quorum or a shutdown deadline never enters this protocol.

## All-origin normal-history composition (`gz3`)

The [all-origin takeover contract](Takeover.md#all-origin-recovery-unit-and-evidence)
governs recovery of **pre-emergency normal history**. Its origin durability and
source inventory replace every fixed-owner normal-prefix assumption. Inventory
all prior admitted S and used A/B ledgers independently of placement R; an outside
origin W may hold the only durable COMMIT/result while A's newer committed view
exists only in RAM. Emergency designation, physical exclusion and a local selected
maximum do not supply those bytes, close an issued grant or prove absence.

A non-loss activation requires the complete sealed-origin survey or positive
exclusion plus exact verified durable equivalents, including the complete issued-
grant frontier and all choices/results/dependencies. Resolve ordinary grants by
exact durable DECLINE or proven closed absence for NO_EFFECT; adopt/reprotect an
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
[Test automation](../Test-automation.md); do not use preview to trigger SSH,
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

## Activation sequence and fencing evidence

| Phase | Preconditions, effects and completion |
|---|---|
| `PLANNED` | Validate current plan/approval, independent control/key roots, supported future format and exact scope. Gate all cluster workload publication and normal acceptance at cooperating nodes. Preserve accepted/uncertain work; unreachable nodes are still potentially serving. |
| `EXCLUDING` | Durably register transition intent and deny-default admission externally and locally. Revoke old sessions at reachable members. Obtain positive exclusion and durable restart inhibition for every barred node and every prior conflicting serving domain, including survivor old views. Preserve unique volatile collateral tails before any voluntary stop. |
| `SELECTING` | Recover/discover full closures and semantic old histories using actual evidence. A missing dependency/absence proof leaves that closure unavailable. Obtain separate explicit loss authority if needed; preserve original copies and select a consistent clean replacement recovery unit. |
| `LOCAL_DURABLE` | Sync complete selected closure baselines, suffixes, requests/results, decisions/prepares, homes/ledgers, affinity, pins and fence/control evidence on the designated node. Persist new generation/authority and exact available/unavailable scope. No partner or majority is asserted. |
| `ACTIVATING` | Replay behind gates, finish all installs and shared visibility/cache barriers, verify mount/view identities and the full activation vector. Publish emergency activation in durable control and each included closure before any ServingReady assertion. Partial installation remains gated. |
| `EMERGENCY_ACTIVE` | Only designated/current incarnation and explicitly ready closures serve local-durable operations. All other nodes and unrecovered closures remain barred. Monitor guard continuity, authority, retention and local sync failures. |

The initial acceptable external proof is exactly Takeover's approved
`native-vm-stop-v1`: enrolled `hfs-test0`–`hfs-test2` only, exact host/VM/dataset/
config/launch/incarnation/view bindings, independent host management and restricted
broker principal, durable launch inhibition before stop, bounded graceful ACPI
stop (120 seconds total, 10-second RPC bound, at most three transport attempts
inside that window), positively supervised exact-launch exit/no execution domain,
and verified signed canonical attestation plus continuing guard coverage. Bind
the proof to this emergency transition, predecessor/successor scope and approved
plan; an artifact from an unrelated attempt cannot be relabelled. Reattestation
may reuse an already revoked launch only after verifying current inhibition and
exact new vector coverage. Excluded stale etcd/client launches stay inhibited.

Network silence, isolation of replication alone, guest SSH, a stop-command return,
clock expiry, an etcd majority or a survivor declaration cannot substitute for
that proof. Losing management, a hung/paused guest or an unknown guard blocks
activation, with inhibition/evidence preserved. No automatic force-kill, reset,
physical-host action, Rocky/host-FUSE/9p or production action is included. A
different fence profile would need concrete reviewed options and Paul's separate
critical decision; it is not selected here. Native tests must not run alongside
the 12 GiB Rocky VM. No infrastructure inspection was performed for this design.

Inventory every role/workload in a stopped VM, including unrelated closures and
isolated etcd. Whole-VM fencing is not per-volume revocation. If any required
domain is outside enrollment or any only surviving tail would be destroyed,
refuse the plan. Existing helpers do not yet establish these broker proofs.

**EM12 activation controller (`internal/emergency/activation`; decided
2026-12-13 under the owner's delegation; the owner may override).**

- Each phase above is one registry phase: `PLANNED` is the INTENT record
  (plan and approval checked, intent durable, mirror pending) and the others
  carry their own names. Each move is one registry CAS against the exact
  current record, so the registry is the attempt's durable step record. The
  step store keeps only what a step produced before its CAS (the verified
  LaunchEvidence objects, then each closure's Selection and `E_IMPORT`
  bodies). A stored output is never replaced, so a resumed attempt publishes
  byte-identical objects.
- `apply` checks that the approval names the plan's exact digest, action,
  transition, registry, cluster and policy, that the action is ACTIVATE, that
  `not_before <= now < not_after`, and that the plan's expected control is
  the current ENROLLED or EXIT_COMMITTED record. The signature and audit
  continuity are checked by the registry's approval verifier at the CAS. Loss
  activation (action 2) is refused by this controller; it needs its own
  loss-identity allocation. An identical retry finds its attempt and resumes
  it. A different plan while an attempt is open is refused.
- Exclusion evidence is collected only after the EXCLUDING record is durable
  (intent plus the coordination mirror, G5). The controller needs exactly one
  LaunchEvidence per proposed launch, bound to the plan bytes
  (`CheckLaunchEvidence`), to this registry and to the broker guard revision
  and digest that the CAS binds, and accepted by the verifier. Without an
  injected verifier the refusing production default applies (D11). The
  record entering SELECTING cites the evidence; that citation is the
  completion of EXCLUDING. Each step reads the broker guard once, checks
  the evidence against that value, reads it again before the CAS, and binds
  that same value in the CAS; if the guard moved inside the step, the step
  fails with `ErrExclusion` and writes no registry record, so no record is
  ever published under a guard other than the one its evidence is bound to.
  Attempt-local outputs of that step may already exist (stored launch
  evidence, step output and local sync, the installed mirror, or the
  activator call); they carry no authority, and the next step checks them
  against the current guard again (corrected in EM12 review round 2). Coverage
  continues after EXCLUDING: in SELECTING, LOCAL_DURABLE and ACTIVATING every
  step first requires each cited LaunchEvidence to be bound to the current
  guard. After any guard change the attempt waits; only a superseding plan
  with fresh evidence moves it. The old launches to exclude include the
  survivor's own previous launch (its old view).
- SELECTING runs `recovery/selection` over each scope closure's full
  all-origin survey. The plan's old launches join the survey's positively
  excluded lifetimes, because the cited evidence covers them. Every surveyed
  origin and grant origin must be a plan origin (D6), otherwise the survey is
  refused. Any blocked closure keeps the whole attempt at SELECTING with a
  `recovery/evidence` report, because the scope names exactly the closures to
  recover; recovering a narrower scope needs a superseding plan.
- A selected cut becomes one Selection (kind 3). Its histories are the plan's
  `Predecessors3` for the closure's volumes, its dependencies are the grant
  of every cut slot, its normal proofs are the imported choices and its
  fences are the cited LaunchEvidence. It also yields one `E_IMPORT` per slot
  with an exact durable choice, in slot order: the original is the choice
  (COMMIT adopted, DECLINE gives NO_EFFECT) and the dependencies are the grant
  and the origin's fragments. A closed-absence slot has no import. The
  designated node syncs these before the LOCAL_DURABLE record cites the
  Selections. ACTIVATING replays behind gates, and the EMERGENCY_ACTIVE record
  sets the designated node's new launch as `current`.
- Resume takes the plan and approval from the registry record, never from
  the caller, and every step waits once the approval window has closed (a
  finished attempt stays finished). A refused step writes nothing.
- Gap left to EW1: encoding the `E_IMPORT` bodies as journal 2.1 frames
  (header, sequence, tag-2 authority) and creating the per-closure
  EmergencyAuthority (kind 1) objects belong to the serving-path journal
  writer. The controller hands typed bodies to its local-durable interface.

## Local-only commit and visibility

Emergency serving changes the protection predicate deliberately: the designated
node must durably sync the complete ordered operation, commit/decision and all
transitive recovery dependencies locally before protected completion. No partner
receipt or second durable copy is promised. Local sync failure/ENOSPC gates
admission/completion and preserves uncertain operations; it cannot return success
from buffered receipt or backing-file apply. Loss of this node/storage can lose
every emergency change absent from verified external recovery sets, with no
finite loss-window or redundancy guarantee.

Preserve the normal exact-ID redo, contiguous distinct histories, request-claim
before resolution, immutable binding/coordinator and terminal result rules.
Emergency transactions still use prepare, one irreversible decision, all installs
and one closure visibility barrier; local durability of **every** participant and
decision dependency replaces the normal partner protection predicate. Local
durability of one participant cannot expose a partial transaction. No old
normal-mode outcome can be resolved by retroactively applying this new predicate.

Reads/stat/permission checks wait for selected committed/applied dependencies.
Sync barriers capture prior admission order and cover homes/decisions as Durability
requires; close is not fsync, guest-buffered stores are not daemon writes, and
fsync does not create an application transaction. Cache/mmap/alias and mount
publication requirements remain. A committed operation stays gated if visibility
cannot be completed. Emergency mode does not grant unsupported platform features.

**Local-only journal and survivor restart (EM14; decided 2026-12-13 under the
owner's delegation; the owner may override).** Implemented by
`internal/emergency/local` as a pre-zq3 simulation component.

- *Predicate.* A protected completion exists only after, in this order: the
  operation's frames and every object and retained normal frame they name are
  written and file- and directory-synced by the current launch; one E_PROTECT
  is built whose prefix is the head of every affected stream; the graph of the
  synced bytes alone plus that proof verifies (`VerifyEmergencyGraph`, so
  written-but-unsynced bytes count as missing); the proof is written and
  synced with its directory; and the protected witness is republished. A
  refusal before the proof is written writes nothing and does not gate.
- *Proof chain and witness.* The E_PROTECT `predecessor` field names the
  journal's previous proof, so all proofs of one designated journal form one
  chain across its volumes. The witness (proof count and chain head, with
  generation and designated node) lives on the independent control storage,
  not on the journal's storage. It is a local record, not a wire or replicated
  format, and it carries no right of the launch that wrote it.
- *Failure.* Any failed write, sync, rename or witness publication, ENOSPC
  included, gates the journal for the rest of the launch: admission, sync and
  completion return the gate error, no success is returned, and the bytes
  already written stay on disk. Only a restart clears the gate.
- *Restart.* The new launch needs the boot gate's `RECOVERING_EMERGENCY` for
  exactly the Control's current launch, the witness of the same generation and
  designated node, and every Selection (kind 3) the Control cites byte-exact
  on disk: that is the selected manifest. It then replays each stream from its
  first sequence along the proof chain. There is no applied-tree input. Fewer
  replayable proofs than the witness count, another proof at the witnessed
  head, a missing manifest or witness, an import of an uncited Selection, two
  frames at one position or a forked chain refuse and change nothing. A proof
  that is durable beyond the witness (a crash between proof sync and witness
  publication) is replayed and the witness is raised.
- *No inherited receipts.* The new launch re-syncs every file it accepts and
  the directories before it reports an outcome, appends only frames of its own
  incarnation, and treats every intact frame that no replayable proof covers
  as an uncertain operation: it is moved to `quarantine/` with torn files,
  reported, and never replayed, completed or deleted here. The new launch
  continues each stream after the last covered sequence. Resolving the
  quarantined request identities (retry, abort or loss choice) belongs to the
  request layer and is not decided here.
- *Activation.* The first launch's journal starts only on an empty journal
  disk with no witness. A journal disk that already holds a file while the
  witness is gone refuses: that is the authority-reconstruction incident
  above, never a fresh start over the old journal.
- *Not covered.* Segment files, structural frames 67/68 and rotation; one
  journal is bounded by the graph caps until checkpoints trim it. Exclusion of
  the survivor's own previous descriptors and mappings stays with the fence
  evidence of the fresh launch: this package does not fence a journal handle
  of an old launch that still runs, which could keep writing and republish
  the witness.
- *Reasons and alternatives.* The witness is on control storage because a
  frontier kept on the journal's own storage is rolled back together with a
  restored or truncated journal and so cannot show a shorter stream; a
  frontier in the Control record was rejected because it would need a registry
  CAS per operation. One chain across volumes (instead of one per stream)
  keeps the witness to one count and one head and orders cross-volume
  dependencies; the cost is that the journal's volumes cannot protect
  independently. The gate holds until restart (instead of retrying the failed
  sync) because after a failed sync the kernel may have dropped the dirty
  pages, so a later successful sync proves nothing about the earlier bytes;
  only a replay from disk does.

## Recovery-only admission of one named peer

Automatic join, failback, owner election, normal replica handshake and unsolicited
snapshot/journal requests are denied throughout emergency and pending exit. Close
old established sessions; checking only new connections is insufficient. Normal
registry/WireGuard membership, old UUID/epoch or a peer claiming a higher value
does not bypass the emergency override.

Manual `admit` durably grants a single named existing member recovery-only access
to explicitly enumerated complete closures under this generation. Bind cluster,
node and transport identity, new launch/incarnation, grant UUID/revision, permitted
source/destination and history, limits and plan. A fresh restricted launch must
boot with workload/etcd-old-cluster startup inhibited. Its old-launch revocation
remains permanent. A stale live-memory restore is never that launch. An arbitrary
fourth node is not enrolled or authorized by this workflow. Adding normal origin
membership requires its separate control-plane transition; adding a disruptive
fence target requires a separate user policy decision. Recovery-only admission
never supplies either authorization.

The receiver may authenticate, report/preserve old evidence and receive verified
checkpoints/journals into private gated staging. It may not originate mutations,
serve workload reads, advertise readiness, vote normal authority, ACK normal
client work or activate old etcd membership. A recovery grant is not a normal
synchronous role. Reconnect/restart must revalidate exact grant/current incarnation
and fence state; a changed incarnation needs reconciled grant authorization,
never a handshake edit. Revocation persists first, closes sessions and preserves
transfer pins until ownership/coverage is reconciled; a timeout never releases
them automatically.

Compare semantic histories and quarantine divergent old suffixes before installing
new state. Old normal or excluded emergency suffixes cannot flow back into the
survivor as fresh commits. Fetch a complete paired clean baseline and ordered
suffix when replay lacks a required graph or payload; verify hashes, identities,
lineage, object homes, anchors/floors, promises, decisions and closure manifests.
No skipped gap, zero payload or timestamp-based merge. Keep source and destination
transfer pins until verified durable replacement. Interrupted copy stays private
and resumes from verified durable coverage, never a guessed received maximum.
The survivor can continue emergency writes while bounded streaming catches up;
no receiver progress alone authorizes exit.

**EM15 recovery-only admission and revocation (`internal/emergency/admit`;
decided 2026-12-13 under the owner's delegation; the owner may override).**

- **Grant from the plan.** An admit plan (action 3) names the peer's new
  launch in `Peer` and keeps the emergency's generation, designated node and
  scope. Every Grant field comes from the plan and the current Control, so a
  repeated request publishes identical bytes: launch = `Peer`; scope = the
  plan scope (the unavailable list is carried for the budget check and gives
  no transfer right); source = the designated node; budget = the plan budget;
  transfer pins = the sorted set of every `Suffix` ref of the plan's
  predecessor histories; session revision = 1 + the highest session revision
  of any cited grant or revocation; grant and staging UUIDs = the first 16
  bytes of `SHA-256(label || 0x00 || plan object SHA-256)` with the labels
  `homelabfs.emergency.grant/1` and `homelabfs.emergency.staging/1`.
- **Peer rules.** The peer is an enrolled member other than the designated
  node. A launch that shares its incarnation or launch UUID with one of the
  plan's old launches, an earlier recovery-only grant or a revocation's
  excluded launch is refused, so a revoked launch is never granted again. A
  second peer is refused while one grant is unrevoked.
- **Admit steps.** Hold the transfer pins; publish the grant by registry CAS;
  list the grantee in the coordination mirror; install the session policy
  (EM13 `Install`). **Revoke steps.** A revoke plan (action 4) names the
  granted launch in `Peer`. Publish the Revocation by registry CAS first; then
  install the session policy, which closes the peer's sessions; then remove
  the peer from the mirror. Each step is idempotent. A crash or a lost reply
  is resumed by repeating the same request: the current record's plan ref
  shows that the publish happened, and the remaining steps run again. The
  approval window is checked only before the publish. A repeated revoke with
  another reason or evidence ref is refused.
- **Transfer pins.** Revocation, a closed session and elapsed time never
  release pins. They are released only by an explicit reconciliation that
  names the current Control and lists every held pin as covered by a verified
  durable replacement. The package reads the clock only for the approval
  window; a budget deadline acts only through a revocation.
- **Reconnect and restart.** The survivor rechecks on every reconnect that
  the grant is cited, unrevoked, recovery-only, of this registry and
  generation, sourced from the designated node, and granted to exactly the
  presenting node, incarnation and launch. A survivor restart holds the
  current grant's pins again and reinstalls the session policy from the
  durable record. The peer opens its session only when the EM13 boot decision
  for its launch is `BARRED` (this is the fence check: enrolled member, intact
  control lineage, guard present and not rolled back) and the same grant
  check passes for its own launch. Peer session state is RAM only. A changed
  incarnation fails both checks and needs a revoke and a new admit.
- **What the peer may do.** Receive and report only. Serving reads,
  originating, ACKing normal work, voting, advertising readiness and joining
  old etcd are refused by the peer object, and the EM13 authorizer refuses
  their frame kinds on the wire, including `Data` from the peer to the
  survivor.
- **Old suffixes first.** Nothing is staged before every old local stream is
  classified with the RC15 classifier (`recovery/rejoin.Classify`) against the
  selected history. A `CONFLICT` quarantines the session: nothing is moved or
  staged, and the peer may still report evidence. Otherwise each divergent
  suffix is preserved unchanged (`segment.QuarantineOriginSuffix`) before
  staging. The RC15 `Rejoin` state machine is not used, because it needs a
  normal3 successor authority that names roles; an emergency has none.
- **Private staging.** The paired baseline is the normal3 closure checkpoint
  (`BaselineRef` tag 3) and is staged by the RC21 receiver through the new
  `receiver.StageResync`, which stops at `STAGED` and never creates the
  install root, a copy anchor or the root pointer. A staging backend that
  reports a later phase is an error. Suffix frames go to
  `recovery-gated-v2/<cluster>/<staging>/suffix/<index>.frame`, written by
  temporary file, sync, rename and directory sync. A frame is accepted only
  at the index equal to the current coverage and only if its SHA-256 is the
  pinned one. Coverage is recomputed from the verified files at every open; a
  present file that fails its pin blocks the stage and is kept.
- **Not in EM15.** Installing staged state, verifying the staged suffix as a
  recovery graph (lineage, object homes, promises, decisions), the final
  barrier and exit are EM16. The LaunchEvidence a revocation cites is checked
  for kind only. Durable pin storage, the survivor-side sender and the wire
  codec of the transfer are not implemented; the sims call the objects
  directly. In the baseline sim the survivor is the sequencer of the normal3
  authority whose checkpoint is staged, and its `BASELINE_REQUIRED` policy is
  harness glue as in D04.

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
[2.5 GiB aggregate or 75% of a base allowance](../Canary-volumes.md#storage-quota-translation-and-readiness),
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
rules are the [EM17 decisions](Emergency-format.md#em17-emergency-retention-decisions).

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
[Emergency-capable format 2.0](Emergency-format.md). Task `rr3`
supplies version/compatibility foundations; `rw3` implements the emergency codecs
and reader/upgrade gates before `lr3` activation can be implemented. Existing
`mr3` covers named admission, exit and archive/stop-writes behavior, and `sr3`
retains the separately approved infrastructure evidence gate.
Composition with normal 3.0 is format 2.1 ([EM01 addendum](Emergency-format.md#normal3-composition-emergency-format-21-em01-addendum)).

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
[bounded Emergency model](../../spec/tla/README.md#emergency-activation-and-exit-nx3)
checks singleton intent, exact lineage, exclusion, protected identity/outcome
preservation and explicit exit within its documented finite bounds. It does not
establish loss selection, arbitrary dependency discovery/retention, broker or
codec implementation, or daemon/kernel/VM behavior. Its local TLC checks confer
no infrastructure authority. Every future critical infrastructure exercise or
disruptive window needs its own approval.
