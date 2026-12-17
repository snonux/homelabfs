# Emergency-capable format 2.0, part 2 of 6: Control, loss identity and checkpoint objects

> **What:** part 2 of 6 of
> [Emergency-capable format 2.0](../Emergency-format.md), lines 326-808 of the
> old single file, moved unchanged except rebased links (task v55). **When:**
> for the singleton control, plan, approval and admission objects, loss
> identities and routing, and the checkpoint to migration objects.
> **Sections:** Singleton control, plans, approvals and admission; Loss
> identities, registration and routing before paths; Checkpoint, coverage,
> archive, final exit and migration objects. This summary is not normative;
> the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Singleton control, plans, approvals and admission

The initial control authority is one enrolled host-local registry outside VM
and per-volume rollback. It serializes every operation and guarded launch for
one cluster. A second registry copy/runner, restored snapshot, guest local file
or etcd revision cannot allocate a parallel designation. Enrollment pins registry
UUID, host identity, verifier key and storage identity; replacement after lost
continuity is unsupported by this format and requires an independently reviewed
reconstruction. No missing-file initialization is allowed on boot.

The following shared exact types apply to standalone objects:

```text
History = volume:uuid || predecessors:array<Position> || selected:Position ||
          suffix:array<RecordRef> || baseline:optional<ObjectRef>
ClosureKey = closure:uuid || version:u64 || volumes:array<uuid>
NodeLaunch = node:uuid || incarnation:uuid || launch:uuid
Budget = total_bytes:u64 || per_volume:array<VolumeBudget> ||
         reserve_bytes:u64 || queue_bytes:u64 || graph_bytes:u64 ||
         archive_bytes:u64 || staging_bytes:u64 || deadline:Time
VolumeBudget = volume:uuid || ceiling:u64 || stop_at:u64 || reserve:u64
Scope = closures:array<ClosureKey> || unavailable:array<uuid>
Coordination = lineage:uuid || predecessors:array<uuid> ||
               configuration_sha256:bytes[32] || promises:array<RecordRef>
ProspectiveRef = index:u16 || descriptor_sha256:bytes[32]
EmergencySuccessor = volume:uuid || cluster:uuid || run:uuid || generation:uuid ||
                     transition:uuid || designated:uuid || incarnation:uuid ||
                     launch:uuid || closure:ClosureKey || histories:Vector ||
                     members:array<uuid> || predecessors:array<PredecessorAuthority>
SuccessorDescriptor = tag:u8 || body:<tag schema>
  tag=1: NormalAuthorityV1
  tag=2: EmergencySuccessor
ViewDomain = launch:NodeLaunch || serving_generations:array<uuid> || views:array<uuid>
File = role:u8 || home:uuid || id:uuid || length:u64 || sha256:bytes[32]
  role: 1 catalog,2 payload base,3 exact frame segment,4 semantic replacement,
        5 snapshot manifest,6 encrypted recovery key envelope
```

SuccessorDescriptor sets sort by their explicit volume and are unique per
volume. ProspectiveRef.index is the zero-based index into the exact Plan's
successors array; descriptor_sha256 is SHA-256 of that exact canonical tagged
SuccessorDescriptor. ProspectiveRef sets sort by index, without duplicates.
EmergencySuccessor contains only proposed values and **earlier** predecessor
refs: no current EmergencyAuthority hash, Plan/control hash, launch attestation,
future FENCE or successor self-reference. It is not serving authority. Its
predecessors equal the corresponding closure subset of Plan.fence_predecessors.
A later EmergencyAuthority must exactly match each selected descriptor's cluster,
run/generation/transition/designated/incarnation, launch UUID, closure/histories,
members and predecessors. A changed actual launch/incarnation requires a new
reviewed Plan/descriptor and appropriate approval; preserve prior guards.
ViewDomain entries sort by launch node; they cover every old launch and its
complete workload/cache domain. Plan old_launches is the exact native graceful-
stop target vector under the pinned enrollment digest; missing domain/target
identity blocks the plan. Histories sort by volume; predecessor positions sort by complete Position,
retaining distinct histories. Suffix is ordered per full stream key and then
sequence, without gaps within each selected suffix. Every external baseline
ObjectRef has kind 10/11/12 (checkpoint/archive/snapshot), recursively validated.
Files sort by `(role,home,id)`; catalog home is its volume and id the
checkpoint UUID, payload home is its ObjectID home and id its allocation UUID,
segment home is its volume and id its segment UUID. Shared manifest/key-envelope
files use cluster UUID as home and their immutable artifact UUID as id.
 their lookup is private content-addressed storage.
A key envelope alone is not a key-availability proof. Budget arrays cover every
scope volume; stop_at+reserve <= ceiling, all charges/reserves fit total_bytes,
counts/bytes never overflow and zero never means unlimited. Deadline is an
execution bound, not authority expiry that fences cached access. The canary
thresholds and protected reserves in Emergency remain additional admission caps.

| Object kind | Name | Payload in exact field order |
|---:|---|---|
| 2 | Plan | `cluster:uuid, run:uuid, transition:uuid, action:u8, expected_control:ObjectRef(4), generation:uuid, designated:uuid, scope:Scope, predecessors:array<History>, members:array<uuid>, old_launches:array<NodeLaunch>, old_domains:array<ViewDomain>, policy_sha256:bytes[32], enrollment_sha256:bytes[32], verifier_sha256:bytes[32], proposed_launches:array<NodeLaunch>, fence_predecessors:array<PredecessorAuthority>, successors:array<SuccessorDescriptor>, selected:array<Position>, loss:u8, excluded:array<Position>, unknown_outcomes:u8, peer:optional<NodeLaunch>, coordination:Coordination, budget:Budget, preservation:array<File>, required_features:u64 (=1)` |
| 3 | Selection | `plan:ObjectRef(2), control:ObjectRef(4), closure:ClosureKey, histories:array<History>, normal_proofs:array<RecordRef>, affinity:array<RecordRef>, prepares:array<RecordRef>, anchors:array<RecordRef>, homes:array<uuid>, fences:array<ObjectRef(8)>, loss:optional<ObjectRef(7)>, dependencies:array<RecordRef>` |
| 4 | Control | `registry:uuid, cluster:uuid, run:uuid, revision:u64, previous:optional<ObjectRef(4)>, transition:uuid, generation:uuid, designated:uuid, current:optional<NodeLaunch>, phase:u8, plan:optional<ObjectRef(2)>, approval:optional<ObjectRef(5)>, namespace_serial:u64, namespace_bars:array<Namespace>, deny_v1:u8, grants:array<ObjectRef(6)>, revocations:array<ObjectRef(9)>, scope:Scope, evidence:array<ObjectRef>, coordination:Coordination, normal_required:array<RecordRef>, exit:optional<ObjectRef(17)>, budget:Budget` |
| 5 | Approval | `registry:uuid, cluster:uuid, transition:uuid, plan:ObjectRef(2), action:u8, approver:Principal, admin_host:uuid, admin_boot:uuid, uid:u32, connection:uuid, policy_sha256:bytes[32], nonce:uuid, not_before:Time, not_after:Time, audit_ordinal:u64, key_id:uuid, signature:bytes[64]` |
| 6 | Grant | `registry:uuid, cluster:uuid, generation:uuid, grant:uuid, predecessor:ObjectRef(4), plan:ObjectRef(2), approval:ObjectRef(5), role:u8, launch:NodeLaunch, scope:Scope, source:uuid, capabilities:u64, session_revision:u64, staging:uuid, transfer_pins:array<RecordRef>, budget:Budget` |
| 7 | LossIdentity | `registry:uuid, cluster:uuid, transition:uuid, previous:ObjectRef(4), plan:ObjectRef(2), approval:ObjectRef(5), namespace:Namespace, reject_v1:u8 (=1), excluded_namespaces:array<Namespace>, baseline:array<ObjectRef>, excluded:array<Position>, unknown_outcomes:u8 (=1), preserved:array<File>` |
| 8 | LaunchEvidence | `registry:uuid, cluster:uuid, transition:uuid, plan:ObjectRef(2), policy_sha256:bytes[32], node:NodeLaunch, old_launches:array<NodeLaunch>, serving_generations:array<uuid>, views:array<uuid>, guard_revision:u64, guard_sha256:bytes[32], fence:array<RecordRef>, mechanism:uuid, request_major:u16, request_minor:u16, coverage_form:u8, successor_refs:array<ProspectiveRef>, verifier_version:u16, attestation:ArtifactV1` |
| 9 | Revocation | `registry:uuid, cluster:uuid, generation:uuid, grant:ObjectRef(6), predecessor:ObjectRef(4), plan:ObjectRef(2), approval:ObjectRef(5), session_revision:u64, reason:u8, excluded_launch:NodeLaunch, evidence:ObjectRef(8)` |

Action is 1 activate, 2 activate-with-loss, 3 admit, 4 revoke, 5 exit, 6 resume,
7 supersede-gated-attempt. Plan loss=1 iff action=2; all others require loss=0
and no excluded cut. Restart/resume cannot hide a loss/designation change.
`unknown_outcomes` is 0/1; loss=1 requires 1 even if the known-ID list is empty.
`Scope` includes complete closure keys plus volumes deliberately unavailable;
sets are disjoint. Discovery uncertainty gates all possibly dependent members.
Plan files enumerate preserved original branches including contaminated payloads;
they are never silently rewritten. Future exact fence/launch execution is only
`native-vm-stop-v1` as specified in Takeover, with its exact enrolled targets,
positive exclusion verifier and bounds. Kind 8 requires that policy's pinned
strict artifact codec/verifier from `lv3`, current guard continuity and full
coverage. An unimplemented/unknown verifier blocks use. A raw Artifact hash,
PID absence, signature alone or diagnostic timestamp is insufficient. These
schemas add no force/host-power/Rocky/production action or stop permission.

The native fence's ordinary **flat normal authority** request/attestation form
is unchanged: LaunchEvidence coverage_form=1, request_major/minor=1/0 and empty
successor_refs select that existing strict codec. It cannot encode an emergency
successor. For pre-authority emergency exclusion select coverage_form=2,
request_major/minor=2/0 and verifier_version=2, with successor_refs selecting the exact reviewed Plan
successors and its fence_predecessors. The pinned strict native request and
signed attestation codec version 2.0 must bind that Plan ObjectRef, these exact
prospective indexes/hashes (including the complete descriptor/predecessor bytes
resolved from that Plan), and all existing target/old-domain/guard/nonce facts.
Unknown/unimplemented form/version/verifier blocks use. This is an encoding
adaptation to `native-vm-stop-v1`, not a new fence mechanism or action: exact
allowlist/targets, graceful ACPI-only operation, 120-second total/10-second RPC/
three-attempt bounds, supervised exit/no-domain proof and continuing guard
requirements stay unchanged. No automatic force/host/Rocky/production operation
is added. Codec installation and actual disruptive windows remain separately
approved. A normal successor during emergency exit uses a tag-1 flat normal
SuccessorDescriptor inside form 2, retaining its real distinct owner/partner;
this does not alter form 1 or require an EmergencyAuthority hash in a descriptor.

Form-2 bytes (decided 2026-12-13 under the owner's delegation; the owner may
override): the request and attestation codec 2.0 is the `FenceArtifact`
envelope of [Takeover](../Takeover.md#pinned-fence-artefact-formats-sn18) with
major 2, minor 0, form 2 and mechanism `31562d83-ba9a-477d-9c71-404bc8fa4b76`.
Its request binding is `plan:ObjectRef(2) ||
fence_predecessors:array<PredecessorAuthority> ||
successor_refs:array<ProspectiveRef> || descriptors:array<blob>`, where each
descriptor is the exact canonical SuccessorDescriptor that its ProspectiveRef
hashes. The signed attestation embeds that exact request. The consumer of a
LaunchEvidence compares the descriptors byte for byte with those resolved from
the Plan. The form-1 codec rejects a form-2 artefact, and the form-2 codec
rejects a form-1 artefact.

LaunchEvidence.fence is supplemental retained history only: each ref must name
kind52 FENCE already in the exact verified pre-Plan predecessor graph, with its
original NORMAL/EMERGENCY tag and source encoding. It must not depend, directly
or transitively, on this Plan's proposed successor authority/LaunchEvidence or
any later mode-E FENCE; empty is permitted. These earlier facts never substitute
for the new form-2 attestation's exact prospective coverage and continuing guard
verification. New mode-E FENCE copies may be written **after** EmergencyAuthority
exists, referencing that earlier LaunchEvidence; they are consumers, never
inputs to it. Construction order is therefore:
`old evidence/control -> Plan(descriptors) -> Approval -> INTENT -> native
request/attestation -> LaunchEvidence -> EmergencyAuthority -> new mode-E FENCE
-> Selection -> ACTIVE`. Descriptor hash validation is over its bytes, never
over the later authority/attestation. Resolve all implicit attestation coverage
edges too; a forward edge or cycle blocks construction even with a valid CRC
or signature. No fence proof needs to hash its own downstream authority.

Control phase is 0 ENROLLED, 1 INTENT, 2 EXCLUDING, 3 SELECTING, 4 LOCAL_DURABLE,
5 ACTIVATING, 6 EMERGENCY_ACTIVE, 7 EXIT_INTENT, 8 PAIR_DURABLE,
9 NORMAL_REQUIRED, 10 EXIT_COMMITTED, 11 GATED. Revision starts at 1 and increases
by exactly 1 with an exact previous ObjectRef CAS. ENROLLED has no previous,
plan, approval, launch or exit; generation is the enrolled normal generation,
designated is the enrolled administrative target, scope is complete admitted
inventory and all serving rights still require normal authority. No later record
may look like ENROLLED. Non-genesis records require plan/approval; action/scope
must match. Evidence kinds permitted here are 1,3,7,8,10..16,18..20 only. No control
record references an authority/selection that in turn points to that same record:
INTENT references only earlier control and pre-existing plan/approval; guards
are bound by later evidence;
authority/selection link INTENT; ACTIVE links their later evidence. EXIT_COMMITTED
references an earlier kind-17 exit object, never a self-dependent object. Phase
advancement alone cannot open gates: validate all Emergency predicates and the
complete scope vector. GATED preserves the attempt, bars, grants, obligations
and highest mode; it cannot lower NORMAL_REQUIRED or reset namespace serial.

CAS and namespace allocation run under the same host lock as all guarded launch
paths. Compare registry/cluster/run, complete previous digest/revision, generation,
transition and approved plan; sync immutable record and all referenced evidence,
sync an exclusive temporary CURRENT, atomically replace CURRENT and sync parent
before acknowledging. Retain predecessors and external evidence copy. An
ambiguous result is reconciled against the exact candidate, never retried as a
new transition. Conflicting concurrent plans lose CAS and remain gated. Control
continuity is checked against enrolled host binding and the typed external
RegistryFrontier below before any start; an old locally valid snapshot cannot lower it.
Loss of that frontier/registry continuity blocks all fresh authority, including
new namespace allocation. f2 received replicas are evidence only.

Approval is produced by the **trusted independent host broker administrative
socket**, restricted to the pre-enrolled recovery-admin OS UIDs. Its separate
status privilege cannot approve; a replica or restricted runner credential
cannot approve. The broker obtains OS peer credentials itself and maps them to
the pinned Principal/policy, verifies the exact displayed Plan and action/window,
records unique nonce and monotonic audit ordinal, syncs the external audit, and
signs with the already pinned broker Ed25519 key. Signing input is ASCII
`HFS-APPROVAL-2` then NUL then Object's 20-byte prefix and Approval payload
through key_id (signature excluded); CRC includes signature. Verify signature,
principal/policy privilege, exact plan/action/transition, unused-or-identical
nonce and execution window against independently maintained audit authority.
The signed receipt is the broker's authenticated authorization record, not a
client claim that possession of a plan file grants privilege. Clock uncertainty
prevents a new effect; completed operations remain queryable. Identical retries
resume the same durable operation and cannot expand or renew its window. An
expired disruptive window requires fresh concrete approval without releasing
guards. Broker/admin installation remains a future approved action.

Grant roles are 1 designated-serving and 2 recovery-only. Capabilities are bits
0 recovery receive, 1 recovery report, 2 workload serve; other bits invalid.
Role 2 requires exactly bits 0/1 and never workload/ordinary ACCEPT or normal
replication eligibility. Role 1 requires bit 2 and the singleton's exact current
designated launch plus fully activated closure authority before serving. Only
one role-1 launch may be current across the entire cluster. One role-2 peer at
a time is allowed initially; a different peer or restart requires explicit fresh
grant/CAS, incarnation/staging and catch-up reconciliation. Revocation reasons
1 administrator,2 restart,3 superseded; revision increases, old sessions revoke
before new sessions authorize data. Uncertain termination keeps the old launch
barred and gates any conflicting publication. Disconnect/time expiry alone does
not create a fence. Revocations/tombstones never expire or disappear at exit.

## Loss identities, registration and routing before paths

Choose a **typed new identity namespace**, rather than claiming to enumerate
unknown old IDs. On each loss activation the singleton atomically increments its
permanent namespace_serial and publishes LossIdentity with
`Namespace(registry UUID, new serial)`. It permanently sets deny_v1=1 and bars
**all** earlier namespace serials, whether their requests are known or unknown.
Bars are encoded as the complete previously allocated Namespace set (cap 64;
exhaustion blocks another loss). The serial frontier and all bars survive exit,
checkpoint, snapshot, archive, closed session and anchor retirement. A later
loss never reuses a serial. Registry continuity loss, missing frontier/bar or
serial exhaustion makes loss activation unsupported. A new random registry
UUID cannot bypass that condition. ENROLLED has namespace_serial=0 and no allocated namespaces. The initial
upgrade allocates serial 1 through an ENROLLED -> INTENT CAS; a non-loss upgrade
requires complete old identity authority, while an approved initial loss may
bar all tag-1 IDs without enumerating them. Each later loss allocates the next
serial. Historical v1 IDs have no namespace and are permanently
excluded as a whole after any loss, not just a discovered list.

RequestID2 tag 2 is disjoint from tag 1 by definition of typed identity, even
when Principal, anchor, nonce and number are byte-identical. The namespace is
server-issued from current independent control, never a client-selected UUID
or implicit generation field. Authentication binds the same Principal; a new
namespace grants no new Unix privilege. RegisterSession2 accepts version=2,
namespace, anchor and caller nonce, validates namespace/bar and authoritative
anchor routing before lookup or effects, and protects the tag-2 SESSION. The
response includes the full typed session identity. Repeating a nonce within
that namespace returns the same session or its permanent closed tombstone.
The absence of a claim never creates registration in an excluded namespace.
Clients must explicitly persist/use new typed IDs; retrying an uncertain old
operation under a new ID is a new request whose semantic duplication cannot be
prevented by exactly-once machinery. Status reports that distinction; it never
converts an old retry to a new namespace automatically.

`OriginalRequest2 = api_version:u16 (=2) || id:RequestID2 ||` the exact v1
OriginalRequest fields **after** its id. `InternalRequest2 =
internal_version:u16 (=2) || id:RequestID2 || namespace_volume:uuid || view:uuid
|| intent:Intent`. `RequestDocument2 = class:u8 || original:<class schema>`;
class 1 is OriginalRequest2, class 2 InternalRequest2, class 3 is an exact
`blob<RequestDocumentV1>` imported solely for immutable old claim recovery.
Class 3 cannot authorize a new claim. Its digest dispatches on the **inner**
strict v1 document class: inner class 1 uses SHA-256 of exact OriginalRequestV1
alone; inner class 2 uses SHA-256 of ASCII `HOMELABFS-INTERNAL` then NUL then
exact InternalRequestV1. The outer class-3 byte, blob length and inner document
class byte are not hashed. Compare inner class and exact original canonical
bytes as well as digest; no class-3 wrapper or v2 domain prefix changes it.
For class 1/2 v2 documents, original digest is SHA-256 of exact
OriginalRequest2; internal digest is SHA-256 of ASCII `HOMELABFS-INTERNAL-2`
then NUL then InternalRequest2. The tag and namespace participate in equality
and canonical bytes, not credentials, deadline or routing hint. RequestID2 tag 1
is permitted in v2 recovery/status bindings to preserved old IDs; new v2 Execute
requires tag 2. No v1 bytes are re-encoded as version 2 to change an old digest.

A v2 session-registration wire body is `namespace:Namespace || principal:Principal
|| anchor:uuid || nonce:uuid`; principal must equal authenticated caller. Request,
GetStatus, Cancel, Retire and Close bodies always contain the full RequestID2
(number=1 for session-key operations). Frames/messages carrying class-3 claims
or tag-1 IDs are explicit recovery/status traffic, never new registration. The
future typed fsapi extension is required in `rw3`/integration before activation;
existing v1 Go structs cannot carry tag-2 IDs and must fail capability checks,
not squeeze them into nonce/principal or silently accept loss.

Dispatch order is mandatory: decode version/type/bounds; authenticate principal;
load current control/namespace bars; route the immutable anchor within the
selected lineage; consult rejection/floor/claim/binding/result; compare exact
original canonical bytes; only then consider a new claim and resolve paths.
Barred nodes return unavailability and cannot mint claims or authoritative hints.
Missing route/history/control returns INDETERMINATE; never try a source path,
current lowest coordinator or another anchor. Preserved old claims/results and
DecisionIDs retain their original coordinator/authority/outcome through both
entry and exit; exclusion affects executability, not historical truth.

| Request class/state | Required behavior before any pathname resolution |
|---|---|
| v1 client on complete-history, non-loss v2 unit | Existing claimed retries/status use strict v1 ingress and original tag-1 identity, returning or completing only their already bound original outcome under real normal recovery evidence; an unbound old claim stays gated or reaches a proven original preflight rejection without effects. New v1 registration/unclaimed Execute returns UNSUPPORTED_ID_NAMESPACE; new work requires explicit version-2 registration. No old ID is translated. |
| v1 registration/Execute after loss, including unknown nonce | `UNSUPPORTED_ID_NAMESPACE` for registration/new Execute; an existing exact claimed retry is status-only. Never register or execute it, even with no local match. |
| v1 GetStatus/Cancel/Retire/Close after loss | Route as tag 1; RETIRED_ID only where proved, otherwise INDETERMINATE(EXCLUDED_HISTORY) to the v1 client. To inspect a retained original outcome use explicit v2 status with tag1 and historical/excluded flags. Cancel cannot create an abort; retirement cannot manufacture missing completeness. |
| tag-2 namespace current, existing claim | Compare exact document/class/digest; return original pending/result or ID_CONFLICT; never rebind after merge/mode change. |
| tag-2 namespace current, no claim and complete live anchor/session | Protect claim before paths, then follow normal/emergency mode predicate. GetStatus alone never executes. |
| tag-2 namespace barred or less than durable frontier | Exact preserved result or RETIRED_ID where proved, otherwise INDETERMINATE(EXCLUDED_HISTORY); new registration/Execute rejects ID namespace. All numbers permanently nonexecutable. |
| Unknown registry/future serial, malformed tag or missing frontier/history | Reject unsupported namespace or report INDETERMINATE authority; never allocate a namespace on demand or interpret unknown bytes as v1. |
| New v2 client against v1 server | Negotiation fails UNSUPPORTED_VERSION; client retains typed ID and cannot retry as v1 or a new namespace. |

`UNSUPPORTED_ID_NAMESPACE` is a transport/pre-admission capability error, not a
new v1 TerminalResult numeric code or a claim that an old outcome never occurred.
An explicit v2 status query for an excluded retry with retained result returns
that original result as historical status (explicit generation/mode and excluded flag), never a new terminal
REJECTED/ABORTED value for the old identity. Result status fields on the wire
are defined below. Floors/closed-session/retired-anchor mappings remain mandatory
for live namespaces too; namespace bars do not replace normal dedup retention.

## Checkpoint, coverage, archive, final exit and migration objects

Shared encodings:

```text
CheckpointAcceptance = tag:u8 || volume:uuid || checkpoint:uuid ||
                       manifest:ObjectRef(10) || body:<tag schema>
  tag=1 NORMAL: acceptance:RecordRef
  tag=2 EMERGENCY: acceptance:RecordRef || protection:RecordRef
PairReceipt = node:NodeLaunch || durable:Vector ||
              records:array<RecordRef> || objects:array<ObjectRef> ||
              files:array<File> || checkpoint:ObjectRef(10)
Coverage2 = replica:uuid || incarnation:optional<uuid> || method:u8 ||
            through:Vector || source:ObjectRef || suffix:array<RecordRef> ||
            pins:array<RecordRef>
Obligation = replica:uuid || histories:array<History> ||
             literal:u8 || coverage:array<Coverage2> || pins:array<RecordRef>
```

PairReceipt has exactly one owner/one peer receipt, sorted by node; it asserts
actual complete durable storage, verified again at use against exact prospective
incarnations and publication state. It is not a signature that replaces sync.
Coverage methods 1 local complete checkpoint+suffix (source kind10), 2 archive
(source kind11), 3 snapshot baseline+suffix (source kind12). Every history is
covered, hashes/files retrieved and verified, sources durably pinned for the
named obligation; optional incarnation is absent only for a barred/offline
replica. Replica memory receipt is not a Coverage2 method. All assigned members
remain in Obligation, even when only one serves. `literal=1` requires exact
original frames; zero allows the explicitly plan-approved semantic checkpoint
replacement. Missing coverage preserves local history and stops writes.

| Kind | Name | Payload in exact field order |
|---:|---|---|
| 10 | Checkpoint | `checkpoint:uuid, cluster:uuid, generation:uuid, closure:ClosureKey, authorities:array<AuthorityRef>, roots:array<ObjectID>, committed:Vector, applied:Vector, visibility:Visibility, predecessor:optional<ObjectRef(10)>, catalogs:array<File>, payloads:array<File>, semantics:array<RecordRef>, replacements:array<ObjectRef(18)>, pins:array<RecordRef>, required_suffix:array<RecordRef>, control:ObjectRef(4), namespaces:array<Namespace>, deny_v1:u8` |
| 11 | Archive | `archive:uuid, plan:ObjectRef(2), checkpoint:optional<ObjectRef(10)>, exact_frames:array<File>, payloads:array<File>, dependencies:array<RecordRef>, replacements:array<ObjectRef(18)>, source_histories:array<History>, destination:uuid, destination_binding:bytes[32], holds:array<uuid>, key_ids:array<uuid>, verified:ObjectRef(13), obligations:array<uuid>, retained_bytes:u64` |
| 12 | Snapshot | `snapshot:uuid, plan:ObjectRef(2), checkpoint:ObjectRef(10), datasets:array<SnapshotDataset>, control:ObjectRef(4), coordination:Coordination, dependencies:array<RecordRef>, holds:array<uuid>` |
| 13 | Retrieval | `verification:uuid, plan:ObjectRef(2), destination:uuid, destination_binding:bytes[32], files:array<File>, holds:array<uuid>, key_ids:array<uuid>, retrieved_bytes:u64, verifier:NodeLaunch, completed:Time` |
| 14 | Retention | `retention:uuid, predecessor:optional<ObjectRef(14)>, plan:ObjectRef(2), checkpoint:ObjectRef(10), acceptances:array<CheckpointAcceptance>, published:array<ObjectRef(19)>, reclaim_through:Vector, obligations:array<Obligation>, snapshot_pins:array<RecordRef>, transfer_pins:array<RecordRef>, control:ObjectRef(4), replacements:array<ObjectRef(18)>, budget:Budget` |
| 15 | FinalCut | `exit:uuid, plan:ObjectRef(2), control:ObjectRef(4), cut:Vector, closures:array<ClosureKey>, authorities:array<AuthorityRef>, receipts:array<PairReceipt>, obligations:array<Obligation>, fences:array<ObjectRef(8)>, coordination:Coordination` |
| 16 | ExitPrepare | `exit:uuid, plan:ObjectRef(2), final:ObjectRef(15), successors:array<AuthorityRef>, coordination:Coordination, visibility:array<Visibility>, unavailable:array<uuid>, grants:array<ObjectRef(6)>, revocations:array<ObjectRef(9)>` |
| 17 | ExitCommitted | `exit:uuid, prepared:ObjectRef(16), normal_required:array<RecordRef>, receipts:array<PairReceipt>, normal_protection:array<RecordRef>, publications:array<ObjectRef(19)>, barriers:array<RecordRef>, predecessor_control:ObjectRef(4)` |
| 18 | Replacement | `replacement:uuid, closure:ClosureKey, records:array<blob>, source:array<RecordRef>, dependencies:array<RecordRef>, namespaces:array<Namespace>, deny_v1:u8` |
| 19 | Publication | `publication:uuid, cluster:uuid, closure:ClosureKey, volume:uuid, checkpoint:ObjectRef(10), acceptance:CheckpointAcceptance, data_root:uuid, journal_root:uuid, data_guid:u64, journal_guid:u64, manifest:ObjectRef(10), applied:Position, visibility:Visibility` |
| 20 | Migration | `migration:uuid, cluster:uuid, run:uuid, predecessor:array<File>, scope:Scope, target_major:u16 (=2), target_minor:u16 (=0), required_features:u64 (=1), readers:array<Reader>, control:ObjectRef(4), checkpoint:ObjectRef(10), old_pins:array<RecordRef>, complete:u8 (=1)` |
| 21 | RegistryFrontier | `registry:uuid, cluster:uuid, run:uuid, ordinal:u64, previous:optional<ObjectRef(21)>, control:ObjectRef(4), revision:u64, namespace_serial:u64, namespace_bars:array<Namespace>, deny_v1:u8, guard_revision:u64, guard_sha256:bytes[32], host_boot:uuid, key_id:uuid, signature:bytes[64]` |

RegistryFrontier is the exact independent external audit checkpoint. Ordinal
starts at 1 and increases by one under the singleton lock; control revision,
namespace frontier/bars and guard digest equal the newly published exact control
state. Sign using the pinned broker Ed25519 key over ASCII `HFS-FRONTIER-2`
then NUL then its Object prefix and payload through key_id. Sync the new object
and external pointer (the 50-byte pointer form below, target kind21), then the
host control pointer, before new launch/serving effects. Both predecessor copies
remain until reconciliation. A crash/mismatching pointer keeps effects gated;
reconcile only the identical pending CAS, never choose a lower ordinal/revision.
The external audit storage binding/key is pinned at enrollment and independently
accessible without guest workloads. It serializes one enrolled registry, not
multiple active replicas. Missing/unreachable audit, forked signed frontier,
restored host copy behind the audit or loss of both continuity witnesses blocks
new authority; a freshly generated registry/key cannot reset the serial frontier.
This is required future broker behavior, not an existing lab facility.

`SnapshotDataset = volume:uuid || role:u8 (1 data,2 journal,3 control,
4 dedicated coordination) || dataset_guid:u64 || snapshot_guid:u64 || hold:uuid`;
sort by `(volume,role,dataset_guid)`. GUIDs/holds are nonzero. Actual complete
run-owned datasets must match the admitted mapping; timestamps/common snapshot
names are insufficient. `Reader = component:u8 || identity:uuid ||
incarnation:uuid || major:u16 (=2) || minor:u16 (=0) || features:u64 (=1) ||
implementation_sha256:bytes[32]`; components are 1 daemon/segment reader,
2 receiver/transport,3 store/catalog/manifest,4 archive/retrieval,5 snapshot/
restore,6 control/broker/launcher,7 admin/recovery tool,8 FUSE/publication adapter,
9 dedicated coordination bootstrap,10 fsapi client bridge. Reader sets sort by
(component,identity) and enumerate every future actor in the recovery unit,
including offline peers that remain barred until their upgraded identity is
attested. A capability claim is validated against the installed enrolled binary/
configuration; a self-reported version string does not upgrade a reader.

Checkpoint catalogs/payloads exactly cover each closure volume/root, and include
unlinked pinned objects and clean base hashes, never the current dirty files
under an older catalog. Retained typed frames/replacements preserve full session,
claim/canonical bytes, immutable binding/coordinator, old/new decisions/results,
affinity/predecessors, home ledgers, handles, promises, fences and permanent
rejection state. Replacement records contain exact original complete frames in
stream-key order (same 4 MiB embedded-frame limit); they have no recursively
embedded Evidence fields. Source refs map one-to-one to those exact bytes.
Replacement objects cannot contain themselves, refer to future replacements or
replace a semantic graph with hashes. Shard above bounded size; missing shards
block checkpoint use. The existing catalog metadata/redo semantics stay exact.

CheckpointAcceptance is a **closed** sum, not an arbitrary RecordRef. Tag 1
requires an actual NORMAL `(2,1)` kind64 CHECKPOINT_ACCEPT with its full normal
protection graph/current real owner-partner predicate; its data_manifest must
be Artifact kind9 for exactly manifest, checkpoint and closure_checkpoint UUIDs
must equal the common checkpoint UUID, and header volume/root/catalog, committed/
applied/visibility/closure-members/required-suffix must match that volume and
the complete kind10 object. Tag 2 requires `(2,2)` kind132 E_CHECKPOINT whose
checkpoint is exactly manifest, plus `(2,2)` kind130 E_PROTECT whose target is
exactly that acceptance and whose verified durable prefix/objects/dependencies
cover its entire checkpoint graph. Both frames' header volume/history and
emergency authority must match each other and that checkpoint's volume entry.
No tag permits kind49 ACCEPT, a missing E_PROTECT, mode-E kind64, NORMAL
kind132, a mismatched target/checkpoint/closure/vector, or a hash-only proof.

The common volume belongs to manifest.closure; common checkpoint equals its
checkpoint UUID. Publication.acceptance must match Publication.volume,
checkpoint/manifest, applied position and visibility exactly. The primary
Retention.acceptances contain exactly one matching entry per volume of its
checkpoint's full closure, and journal RETENTION.checkpoint_accepts must equal
that exact typed array byte-for-byte. Additional historical acceptance entries
are allowed only for checkpoints explicitly used by retained Obligation sources;
sort all entries uniquely by `(volume,checkpoint,manifest.sha256)`. Their actual
mode/protection and source history stay unchanged. Every primary Publication
must cite its same acceptance entry; all CURRENT pairs and complete closure
vectors must be durably published/revalidated before retention can advance.

Historical v1 NORMAL kind64 frames stay exact `(1,1)` retained source evidence;
they never claim to accept a later kind10 v2 object. To publish that state as a
v2 checkpoint, verify its old manifest/catalog/suffix under the strict old codec,
construct kind10 and obtain a new matching real NORMAL kind64 or EMERGENCY
kind132+E_PROTECT. Preserve the old proof in the dependency graph. Similarly,
normal v2 retention after exit may depend on historical **EMERGENCY** acceptance
entries or Coverage2 bases: keep tag2/protection `(2,2)`, full original durable
graph and every intervening normal suffix. That coverage is a recovery source,
not permission for new normal operations/checkpoints to use E protection. The
current normal RETENTION itself still requires the real current normal pair;
all assigned replicas' durable coverage/pinned bases, offline obligations,
closure publication and GC/pin conditions remain mandatory. No pair/GC predicate
is weakened or old E evidence relabelled as a normal ACCEPT.

E_CHECKPOINT is synced/protected after kind10 bytes and all payload/directory
barriers; mode-E inherited CHECKPOINT_ACCEPT is forbidden (use E_CHECKPOINT).
V2 normal CHECKPOINT_ACCEPT uses T(body), with data_manifest an Artifact kind9
that binds kind10 and catalog the exact Artifact kind1 for its volume.
Write each immutable manifest/catalog, sync its name, then journal acceptance,
then each CURRENT and parent, then revalidate the entire publication vector.
Publication data_root/journal_root are the enrolled private-root binding UUIDs,
verified with their actual dataset GUIDs and selected manifest mapping, never
inferred from a path. Kind19 is the durable evidence of that actual pointer pair, not permission from
an orphan candidate. No participant alone releases old pins. Inherited v2
RETENTION body must reference kind14 through its published-manifest Artifact
(kind=8, length/hash of exact kind14 object), and keeps all other original fields and
normal/E protection; this is a typed required object, never an opaque bypass.
Reclamation requires both the full protected journal RETENTION and kind14,
serialized with transitions, checkpoint, restore and GC. Extra crash copies are
safe; missing covered histories are not. Preserve all offline obligations,
permanent identity bars and external holds across entry/exit. ENOSPC/reserve or
unknown charge gates admission before accepted completion budget is consumed.

Archive kind11 requires either exact complete history+payloads or kind10 plus
all required suffix/dependencies, as declared by Plan and each Obligation.
Kind13 intentionally references the files/destination, **not** kind11's hash,
so retrieval evidence can precede Archive without a cycle. Revalidate the same
retrieved bytes/hashes, destination/key availability and continuing holds before
retention. A same-disk archive adds no disk-loss redundancy. Unknown codec,
missing key/hold/coverage, failed retrieval or absent archive admission means
keep local data and stop writes. No uploader or snapshot owner is implied.

FinalCut B is finite after closure admission freeze and resolution of all
selected slots. Both actual prospective nodes durably hold/apply its complete
graph, clean bases, emergency/normal streams and semantic state. Pair receipts
reference earlier checkpoints at B; those checkpoints do not reference FinalCut.
ExitPrepare successors are normal, distinct real owner/partner within the
original three members, preserve emergency generation and reference its retained
evidence. Coordination lineage is explicitly rebuilt/reconciled, not the old
etcd revision/quorum; all stale launches stay barred. Kind133 MODE_INSTALL is
mode NORMAL only and must be installed and durably synced at both nodes for every
reopening volume, even when one node was previously designated. After its first
durable install there is **no** fallback local-only completion on that node.

ExitCommitted requires the complete pair's MODE_INSTALL vector (one owner
record per volume, copied byte-identically and verified durable at both nodes
by its two new PairReceipts rather than duplicate RecordRefs), retained true
normal protection evidence for any selected normal candidates, verified view/
cache barriers and publications, all linked to the same ExitPrepare/B.
The exit plan permits the named recovery-only peer to copy/sync these transition
records and report PairReceipts, but grants no ordinary candidate ACCEPT or
workload role before EXIT_COMMITTED. MODE_INSTALL is a transition, not an
ordinary COMMIT/DECISION candidate; no synthetic ACCEPT is invented for it.
The two durable receipts and independent exit CAS establish its installation.
Both nodes persist NORMAL_REQUIRED and their full successor vector; independent
control then CAS-publishes EXIT_COMMITTED referencing this already durable
object and preserving bars. Workload gates open only after all those predicates
and matching current coordination activation are revalidated. Partial exit
stays gated and resumes the same attempt; it cannot resume emergency because
a pair/etcd failed. Excluded volumes remain explicitly unavailable, third-node
automatic rejoin stays barred, and completion thereafter uses ordinary owner-
durable/partner-retained-memory protection. B's two-durable-copy requirement
is an exit barrier, not a changed normal fsync promise or downgrade to v1.

