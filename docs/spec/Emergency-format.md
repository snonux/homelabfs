# Emergency-capable format 2.0

Status: mandatory future representation contract for `qw3`, 2026-10-28.
Unimplemented. [Emergency](Emergency.md) supplies the operational predicates;
this document fixes their representation and compatibility boundary. It grants
no activation, loss selection, installation, SSH, mount, VM or disruptive test
authority. Only disposable lab/canary recovery units and synthetic data are in
scope. `rr3` implements version foundations; `rw3` implements these codecs and
reader gates before `lr3` can implement activation. The shared `fsapi` v1 API,
normal codec, backing-store implementation and models are unchanged here. Composition with normal 3.0 is format 2.1 ([EM01 addendum](#normal3-composition-emergency-format-21-em01-addendum)).

## Versions, primitives and bounded objects

Select journal **2.0**, replication protocol **2.0**, emergency object **2.0**,
control **2.0**, and recovery manifest **2.0** as one mandatory capability,
`emergency-2` (numeric feature 1). Public and internal request canonical forms
also gain version 2. Existing v1.0 frames, all nine Journal-format goldens and
immutable creator identities remain byte-for-byte unchanged. A v2 reader has
separate strict v1 and v2 decoders; it never supplies v2 defaults to a v1 decoder.

All [Journal-format](Journal-format.md#byte-conventions-and-limits) integer,
UUID, boolean, array, optional, checked-arithmetic, exact consumption, SHA-256,
CRC32C, ordering and byte-preservation conventions apply. Its limits apply
unless reduced below. A required UUID is nonzero; a hash is not a sentinel.
Every binary schema below lists fields in byte order. There are no implicit
fields, extension maps, opaque authorization bytes or skippable tags. Only the
explicit inherited store markers/catalogs below use their versioned JSON schema.
Unknown versions, kinds, tags, features and nonzero reserved fields fail closed.

A standalone object is `Object = magic:bytes[8] (=ASCII HFS2OBJ then NUL) ||
major:u16 (=2) || minor:u16 (=0) || kind:u16 || reserved:u16 (=0) ||
payload_length:u32 || payload:<kind schema> || crc32c:u32`.
The 20-byte prefix and payload are covered by CRC32C; total length is
`24 + payload_length`, at most 4,194,304 bytes. `ObjectRef = kind:u16 ||
length:u32 || sha256:bytes[32]` identifies those complete immutable bytes.
Length is 24..4,194,304. Its kind must match the referenced object. Files are
private immutable content-addressed artifacts; no reference is a path or URL.
Resolve and validate their full typed contents before using them as evidence.

Set arrays sort by their complete encoded semantic key, ignoring hashes for key
equality where the key already identifies one immutable record/object. Unequal
bytes at one key are corruption. Unless specified otherwise, ObjectRef sets
sort by `(kind,sha256)`; RecordRef sets use the stream key below; volume/member/
closure vectors sort by UUID; grants sort by grant UUID. All sets are unique.
Caps: 64 volumes per closure, 64 closures and 4096 nodes/edges/objects per graph,
4096 refs per list, 64 namespaces, 3 admitted storage members (fixed native
profile), 4096 session entries per bounded checkpoint shard, and at most 64
checkpoint shards per closure. A complete resolved evidence graph is at most
64 MiB of frame/object bytes, 4096 vertices, and depth 128. Payload bytes counted
in an external baseline/archive are separately bounded by the admitted Plan
budget, with at most 4096 files each at most 1 GiB. Exceeding a bound requires
rejecting admission or a new reviewed format, never evidence omission. Limits
are checked before allocation and cumulatively; unknown graph size blocks use.

## Tagged references and authority

Use these types throughout v2; their tag bytes are part of equality and hashes:

```text
RecordRef = encoding:u8 || protection:u8 || frame:FrameRefV1
  encoding: 1 exact v1.0 frame, 2 exact v2.0 frame
  protection: 1 NORMAL, 2 EMERGENCY
  encoding=1 requires protection=1
AuthorityRef = tag:u8 || body:<tag schema>
  tag=1: NormalAuthorityV1
  tag=2: volume:uuid || ObjectRef(kind=1 EmergencyAuthority)
Namespace = registry:uuid || serial:u64
RequestID2 = tag:u8 || body:<tag schema>
  tag=1: RequestIDV1
  tag=2: cluster:uuid || namespace:Namespace || id:RequestIDV1
```

`FrameRefV1`, `NormalAuthorityV1` and `RequestIDV1` are the exact shared schemas
from [Journal-format](Journal-format.md#shared-schemas), without modification.
Normal owner and partner remain distinct admitted members, with their real
incarnations; a normal authority never means one available node. Namespace serial
starts at 1 and never wraps. `RecordRef` retains the complete original stream
identity, reporter/creator incarnation, position and complete-frame hash. Sort
its key by `(encoding,stream_kind,reporter,reporter_incarnation,Position)`; a
changed protection tag at one key is corruption, not a second record. Validate
protection against the decoded target's envelope and authorized history.
Imported v1 normal frames retain `(encoding=1, protection=1)`; imported
normal v2 frames retain `(encoding=2, protection=1)`, including a later
emergency after normal v2 exit. Old emergency frames retain `(2,2)` across
normal exit and later emergencies; importing never retags them NORMAL. Both
authority tags select one explicit volume (the first field of normal authority
or the emergency tag body); authority vectors sort uniquely by that volume.
The selected emergency volume must occur in the referenced closure/history
vector; frame envelope authority volume must equal its header volume.

Standalone kind 1, `EmergencyAuthority`, has payload:

```text
cluster:uuid || run:uuid || generation:uuid || transition:uuid ||
designated:uuid || incarnation:uuid || launch:ObjectRef(8) ||
closure:ClosureKey || histories:Vector || members:array<uuid> ||
predecessors:array<PredecessorAuthority> || control:ObjectRef(4) || plan:ObjectRef(2) ||
prospective:array<ProspectiveRef>
```

`PredecessorAuthority = volume:uuid || authority:AuthorityRef`; predecessor
entries sort by volume, exactly one per volume. ClosureKey is defined below;
its version and member vector avoid a hash cycle with the later AFFINITY
record that references this authority. Its histories contain exactly the closure's volumes and new emergency histories;
epochs are nonzero and ordered within each linked lineage, not across UUIDs.
Members remain the original three; designated is one of them. Predecessors resolve to each volume's exact old authority
entry; their complete immutable histories are retained. Every closure authority
in one serving vector has the same cluster, generation, transition, designated,
incarnation, host control intent and plan. No partner field exists. `control`
is the earlier singleton INTENT, not an ACTIVE record that depends on this
object. `prospective` selects exactly the earlier Plan successor descriptors for this
closure, as defined below; all descriptor fields must match this object.
`launch` binds the actual new incarnation; restart creates a new authority
and higher control revision after reconciliation, never edits this object.

An AuthorityRef is not independently executable: verify current independent
control, whole-closure selection/publication and guard coverage. A generation,
local signature, timestamp, largest epoch or restored control pointer alone
cannot allocate designation or establish history protection.

## Journal 2.0: complete derivation and local proofs

The 144-byte v1 header, lengths, CRC, sequence rules, segment OPEN/SEAL ordering,
rotation and torn/interior-corruption rules stay exact, except major=2, minor=0.
The header's configuration identifies the installed v2 history, and its sender
incarnation remains the immutable creator. All nonstructural frames in one owner stream have the same mode, determined
by the installed history/configuration; mode change creates a fresh authorized
configuration and stream. New segment paths include `/v2/`
between `segments/` and the volume UUID, preventing append to an old stream.
A segment contains one version only; old segments remain at their old paths.

Every nonstructural v2 payload is `mode:u8 || authority:AuthorityRef ||
body:<record schema below>`. Mode 1 requires a normal authority; mode 2 requires
EmergencyAuthority. The authority must cover the header volume/history and
sender role. Structural kinds 67/68 have no prefix; OPEN/SEAL bodies use the
v1 schemas with RecordRef in place of FrameRef. Their previous-seal reference
must select the same version and stream mode; a new version starts a new stream
with no previous seal and an explicit migration root. Structural frames never
establish commitment.

The following **recursive type transformation T** defines each inherited v2
body completely: take the exact v1 body/field order and enum/semantic rules;
replace every `Authority` by `AuthorityRef`, `FrameRef` by `RecordRef`, and
`RequestID` by `RequestID2`, and `RequestDocument` by `RequestDocument2`
everywhere (including BEGIN), including occurrences inside Binding, DecisionID,
DecisionRef, PrepareRef, TerminalResult, Tail, Coverage, Visibility dependencies,
optionals and arrays. Other leaf encodings, Intent/Mutation/Redo, positions and
field ordering remain exact. T(Artifact) retains its exact v1 fields and kinds
1..7 and adds kind 8 (Object kind14 Retention), 9 (Object kind10 Checkpoint),
10 (Object kind11 Archive), 11 (Object kind20 Migration), 12 (Object kind17
ExitCommitted). The Artifact UUID
must equal the typed object's retention/checkpoint/archive/migration/exit UUID; its
length/hash cover that exact complete Object. Every newly required authority
or retention Artifact validates this typed schema, never an opaque blob. `Evidence.frames` still contains bounded exact
complete frames, now individually version-discriminated; no embedded record
that has an Evidence field may itself appear there. Old v1 frames nested in
Evidence are decoded as v1 without T. A v2 reference to one is tagged 1/NORMAL.
T never transforms existing bytes, binding, coordinator, ID or outcome. For a
v2 AFFINITY, AffinityRef.manifest_sha256 hashes its exact T(body), excluding
the per-volume mode/authority envelope, so every member records the same
manifest hash. V1 AffinityRef hashes stay unchanged; resolve the referenced
manifest version/history explicitly, never infer its encoding from the hash.

Inherited kind set is exactly `1..9,16..22,32..38,48..55,64..68` where only the
listed kinds in Journal-format exist (10..15,23..31,39..47,56..63 are invalid).
For kind65 replace checkpoint_accepts by `array<CheckpointAcceptance>` defined
below; this is an explicit exception to T. For kind 17 use the RequestDocument2 definition below rather than recursively
changing bytes within an original v1 document. Kind 16/20/21 prepend
`identity:RequestID2` to T(body), with number=1 as the session-key exemplar;
principal/anchor/nonce in body must equal its inner V1 identity. This avoids
untyped namespace-less registration/floor/close records. Kind 22 retains its
retired anchor semantics and additionally bars every typed namespace using it.
Kind 54 is not executable loss authority in v2: import old evidence only;
new loss selection uses the objects below. Kinds 3 COMMIT, 36 DECISION and
48..51 PROMISE/ACCEPT/TAIL_REPORT/RECOVERY_SELECT require mode NORMAL and keep
the full normal protection/majority predicate. In particular ACCEPT for an
EMERGENCY candidate or reporter=owner is invalid. Normal T(body) authorities
must all be NORMAL except CONFIGURATION predecessors at the explicit exit; old emergency dependencies may be referenced, not promoted
to a normal ACCEPT. Normal v2 cannot weaken any v1 commitment rule. An exit CONFIGURATION
(kind53) may have EMERGENCY predecessors only when its authorization is Artifact
kind12, validating the exact ExitCommitted and successor vector; emergency
predecessors never replace normal owner/partner or majority requirements. Other
normal authorization Artifacts retain the separately strict `rr3` allocation
codec/verifier gate; an opaque kind6 artifact cannot authorize emergency entry,
exit, loss, designation or grant.

The following new kinds have mode EMERGENCY only, except kind 133 as stated:

| Kind | Name | Body in exact field order |
|---:|---|---|
| 128 | E_COMMIT | `mutation:RecordRef, dependencies:Vector, selected:ObjectRef(3)` |
| 129 | E_DECISION | `id:T(DecisionID), digest:bytes[32], begin:RecordRef, outcome:u8, prepares:array<T(PrepareRef)>, result:T(TerminalResult), selected:ObjectRef(3)` |
| 130 | E_PROTECT | `target:RecordRef, prefix:Vector, dependencies:array<RecordRef>, objects:array<ObjectRef>, predecessor:optional<RecordRef>` |
| 131 | E_IMPORT | `original:RecordRef, selection:ObjectRef(3), dependencies:array<RecordRef>` |
| 132 | E_CHECKPOINT | `checkpoint:ObjectRef(10), dependencies:array<RecordRef>, predecessor:optional<RecordRef>` |
| 133 | MODE_INSTALL | `mode:u8 (=1 NORMAL_REQUIRED), exit:ObjectRef(16), authority_vector:array<AuthorityRef>, dependencies:array<RecordRef>` |

128 requires an exact mode-E kind-2 MUTATION in the same history/operation and
verified kind-3 Selection; it is a new emergency candidate only, never an old
normal COMMIT. 129 uses DECISION's exact provisional-result exceptions and
outcome enums; its request/binding/coordinator/term/prepares are immutable, every
participant prepare is complete and protected before proposing COMMIT, and it
cannot change an old or new chosen outcome. An old bound normal request stays
bound to its old DecisionID and outcome: recover it through its real normal
selection evidence, or leave it indeterminate/excluded by explicit loss. Never
mint E_DECISION for the old slot or claim that the old candidate became chosen
by survivor sync. 131 retains an independently verified old normal protected
outcome/selection and its graph; it supplies local durable recovery coverage,
not the missing old ACCEPT or absence proof. Missing old normal proof blocks
non-loss import. Original bytes and bound coordinators/results never change.

All mode-E inherited state records (including SESSION/CLAIM/BIND, PREPARED,
INSTALL, COMPLETE, ordinary/anchor results, barriers, pins and retention) require
a subsequent E_PROTECT. Kind 9 commit points to E_COMMIT for a new emergency operation, with its
E_PROTECT in dependencies. For a recovered normal operation it points to the
original NORMAL COMMIT; resolution points to E_IMPORT and dependencies retain
that import/proof graph, as specified below. Kind 19 terminal result requires its exact protected claim/binding,
chosen decision, all protected installs, COMPLETE and verified shared visibility;
rejection still requires protected anchor claim/result. INSTALL's acceptance
list contains matching E_PROTECT/E_IMPORT proofs, never fake ACCEPT. COMPLETE
retains every bound participant, exact decision and cache barrier. The anchor's
terminal result is protected before reply. Safe ABORT of an emergency request
is available only under the same sole writer/term and proven no prior competing
chosen COMMIT; uncertain old normal slots do not gain that absence proof.

E_PROTECT is an assertion checked against **actual durable local publication**,
not an ACK that can establish its own truth. Its target must be an earlier
mode-E owner frame other than E_PROTECT, E_IMPORT or structural frames. The
complete target bytes, contiguous prefixes, all transitive record/object/payload
bases and predecessor proof must be synced with their names/directories on the
designated node in the named incarnation before E_PROTECT is appended/synced.
The proof itself and its segment/directory are synced before protected progress,
apply authorization or response. E_IMPORT likewise requires actual local sync
of original plus graph and its own record; it cannot protect another import.
A remote transfer of a proof is insufficient until the receiver independently
verifies and syncs the graph. `prefix` has one position per affected volume;
older streams are retained explicitly in dependencies, never collapsed by max.

Resolve dependencies before constructing a proof. Logical progress is:
`selection/control/authority -> SESSION/CLAIM -> BIND/BEGIN -> PREPARED ->
E_DECISION -> INSTALL -> COMPLETE -> REQUEST_RESULT`, with E_PROTECT after
each corresponding target and before its consumers. Ordinary progress is
`MUTATION -> E_COMMIT -> ORDINARY_RESULT`, with the same intervening proofs.
E_PROTECT never references a consumer, itself, or another proof of itself.
Candidates do not reference their later proofs. INSTALL cannot be a dependency
of DECISION; the provisional result has no self DecisionRef/visibility. Node-
local E_PROTECTs can refer to other participants' earlier protected prepares
because all are on the same designated node. Traversal rejects every cycle,
missing vertex/hash, depth/byte excess and same-key conflict, including cycles
through objects or checkpoint replacements. Explicit prefix coverage is expanded
to exact retained frame vertices for validation. No phase label or hash-only
receipt bypasses this graph or actual sync.

## Exact comparison of retained normal bindings and results

There are two distinct uses of v2 fields. A newly admitted emergency request
has a tag-2 RequestID2, RequestDocument2 class 1/2, and a new immutable binding
whose authorities are all EMERGENCY in the installed common designated vector.
Recovery of an **already chosen normal** request retains its old normal binding,
coordinator, slot and result. Its v2 recovery envelope uses current emergency
authority to authorize local installation, never to choose the old candidate.
The binding inside that envelope remains NORMAL. No new REQUEST_BIND, BEGIN,
PREPARED or E_DECISION may be minted for that old slot in emergency mode.

Define the exact lossless **LegacyLift** from a strictly decoded v1 value to a
v2 comparison view: replace RequestIDV1 by `u8(1) || original RequestIDV1`,
NormalAuthorityV1 by `u8(1) || original NormalAuthorityV1`, FrameRefV1 by
`u8(1) || u8(1) || original FrameRefV1`, and RequestDocumentV1 by
`u8(3) || blob<exact original RequestDocumentV1>`. Recursively apply those four
rules to Binding, DecisionID, DecisionRef, PrepareRef and TerminalResult in
original field order; every other scalar, Intent/Redo byte, count, optional
presence, digest and array order is copied unchanged. LegacyUnlift is defined
only when each replacement has those exact tags, each inner source validates
as v1 and the full comparison value consumes exactly. It removes only those
specified wrapper bytes; then strict v1 decode must succeed. Anything else is
not legacy and fails this comparison. Thus
`LegacyUnlift(LegacyLift(original)) == original` byte-for-byte. Lift is a view
in the new record, never an edit/re-hash of a retained original record.

For original v1 normal evidence, compare a recovery INSTALL.binding exactly to
LegacyLift of the source REQUEST_BIND.binding; compare its PrepareRef and
DecisionID exactly to their lifted originals. Its decision frame is the original
NORMAL kind36 DECISION ref `(1,1)`, not the E_IMPORT or a new E_DECISION. The
optional prepare is the lifted original kind35 PREPARED ref, and Redo is exactly
the original local Redo bytes. For original **v2** normal evidence, use its
already typed Binding/DecisionID/PrepareRef/Redo bytes verbatim, with its original
NORMAL `(2,1)` refs; do not add another wrapper or run LegacyLift over it. These
rules distinguish source encoding by RecordRef.encoding, never by a heuristic
on payload bytes. A v2 normal binding that itself uses a legacy tag-1 ID keeps
that already stored representation and original canonical-document source.

Recovered INSTALL (kind37) and newly necessary COMPLETE (kind38), REQUEST_RESULT
(kind19) or ORDINARY_RESULT (kind9) are mode-E records in current emergency
streams, followed by E_PROTECT. Their causal fields keep original claim (kind17),
bind (kind18), prepare (kind35) and decision (kind36) refs with their original
NORMAL encoding/protection tags; new install/complete refs are `(2,2)`.
INSTALL.acceptance must include an earlier E_IMPORT root for the exact normal
COMMIT/DECISION, or a normal RECOVERY_SELECT resolving that same candidate, and
its full actual normal selection/acceptance dependencies. REQUEST_RESULT.binding
is the original bind frame, never a replacement binding. A recovered ordinary
result's mutation/commit point to original normal kind2/kind3 respectively;
its resolution is the earlier E_IMPORT. E_IMPORT may also preserve an original
normal kind9/19/38 completed result with its complete chosen-outcome graph;
its identity and result are checked by the same source-version rule. A lone
prepare, claim, candidate sync or higher emergency authority is insufficient
for every one of these paths. Missing true normal proof remains indeterminate.

If the original terminal result/COMPLETE exists, preserve that exact result and
all its immutable committed positions and visibility; a v2 field is its exact
LegacyLift (v1 source) or original typed bytes (v2 source). Prefer E_IMPORT of
the retained completed record; no duplicate completion may select newer positions
or visibility for that ID. Recover missing original dependencies from exact
retained replacements, else stay gated. If complete verified normal history
proves the chosen decision had no constraining COMPLETE/terminal result, recovery
may create its **first** completion: status/code/source/replacement/conflicts
must equal the source decision's lifted/original provisional result, decision
is that source DecisionRef, and committed/visibility fields are populated exactly
from the new complete install vector/shared barrier under the kind38 rules.
They become immutable when first protected. Uncertain missing old completion
history cannot establish that absence or permit another result. ABORT keeps
its original outcome and unchanged-visibility rule. Copies of old results are
historical facts; current serving/publication requires its separate current
activation/barrier graph. Neither new envelope authority nor LegacyLift changes
the original digest, canonical command, chosen value or protection predicate.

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
envelope of [Takeover](Takeover.md#pinned-fence-artefact-formats-sn18) with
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

## Reader, transport, boot and whole-unit migration gates

Protocol 2.0 begins with `Hello = ASCII HFSWIRE2 || major:u16 (=2) || minor:u16
(=0) || features:u64 (=1) || cluster:uuid || run:uuid || node:NodeLaunch ||
control:ObjectRef(4) || grant:optional<ObjectRef(6)> || mode:u8 ||
maximum_message:u32` (1..8,388,608). Negotiate exact version/feature intersection
under existing authenticated transport, then authorize current control/grant,
lineage and mode. A v1 peer cannot receive/protect a v2 recovery unit even if
some copied frames are v1. Recovery-only sessions cannot become normal sessions
in place. All messages are `length:u32 || kind:u16 || reserved:u16 (=0) ||
body`, length counts kind/reserved/body and is capped by Hello and 8 MiB;
kind 1 transfers `blob<complete frame>`, 2 transfers `blob<complete Object>`,
3 requests `array<RecordRef> || array<ObjectRef>`, 4 reports
`received:Vector || durable:Vector || protected:Vector || applied:Vector ||
missing:array<RecordRef> || missing_objects:array<ObjectRef>`, and 5 returns
`code:u16 || request:optional<RequestID2> || result:optional<T(TerminalResult)>
|| historical:u8 || excluded:u8 || control:ObjectRef(4)`.
Status code 0 terminal (result required), 1 pending, 2 indeterminate,
3 retired ID, 4 ID conflict, 5 unsupported version, 6 unsupported identity
namespace, 7 unavailable authority, 8 resource limit; other codes invalid.
Nonterminal codes omit result. Historical/excluded are explicit booleans;
excluded implies historical; an old surviving result stays the original value.
Transport transfer/report is not a workload Execute API or proof of protection.
No compression/fragmentation/default mode/fallback decoder is defined. A larger
artifact uses bounded private-file transfer under its typed manifest and admitted
budget; it never becomes a journal ACK without independent full validation.

Every cold start loads enrolled identity/private roots, independent current
control/guard/audit frontier, highest promises/mode, namespace bars, storage
markers, migration vector and complete selected dependency graph **before**
network acceptance, client APIs or mount publication. Only status/diagnostics
under the admin socket may precede readiness; no workload access does. Missing/
unknown/corrupt/outdated control, contradictory higher witness, old schema,
partial migration or rollback of NORMAL_REQUIRED blocks serving/acceptance.
Non-designated/barred nodes remain barred despite old transport keys, etcd grants
or copied normal configurations. RecoveryReady is explicitly role-limited;
ServingReady requires full mode-specific graph, actual current launch, publication
and cache predicates. New incarnation reconciles the full lineage and fresh
launch grants; it cannot inherit volatile proof or cached view rights.

Migration is an explicit whole-recovery-unit operation behind closed gates:

1. Discover/freeze the full dependency closure and transitive predecessor,
   anchor/coordinator/home/handle/pin graph, including partial joins. Inventory
   every serving/receiving, archive/snapshot/restore, admin/client bridge and
   boot/control reader. Reject uncertainty; do not upgrade a convenient subset.
2. Install/verify `emergency-2` support on every reader that can touch the new
   unit. Offline readers stay durably barred and cannot admit/rejoin until this
   check passes. Actual installation and any disruptive window require their
   concrete approvals. Reader codec capability alone supplies no runtime fence.
3. Preserve the old available recovery unit and all original bytes/pins in a
   separate private destination/archive with verified independent retrieval.
   If history was already missing, document the missing old history in the
   separately approved loss plan; preservation cannot claim to repair it.
   Create the v2 unit in a **new private destination**, with exact original v1
   histories imported as immutable NORMAL refs and verified selection/loss
   objects. No in-place normal-frame rewrite or creator-incarnation edit.
4. Data/journal `format.json` retain the exact v1 ordered field schema from
   Backing-store (`magic,major,minor,role,volume_uuid,root_object_id`) with
   major=2/minor=0. Encode compact UTF-8 JSON in that order with no insignificant
   whitespace and exactly one final LF; root_object_id uses ordered home_uuid,
   allocation_uuid. UUID strings are canonical lowercase. Catalog schema and
   deterministic ordering are unchanged from Storage-implementation except
   major=2/minor=0; semantic state is the typed kind10/18 graph, never opaque
   dependencies. A v1 store reader rejects major 2 before interpreting payloads.
5. New checkpoint `manifest.hfs` is the exact kind10 Object; old manifest.json
   is absent. New CURRENT is `ASCII HFS2PTR then NUL || target:ObjectRef(19) ||
   crc32c:u32`, CRC over the prefix and ref (50 bytes total). The target is the
   later verified publication record; its acceptance links the earlier kind10
   manifest. To avoid a publication cycle, kind19 asserts the prepared exact
   CURRENT target/pair; actual pointer/parent durability is checked separately
   before it counts as published. No manifest includes its CURRENT or kind19.
   The control pointer uses the same 50-byte form with target kind4. Snapshot/
   archive tools require the same kind20 migration/reader requirements rather
   than decoding an old JSON manifest by guessing.
6. Persist kind20 Migration and exact new marker/checkpoint/control publication
   vector in independent control evidence (kind20 now permitted there). Every
   volume's data/journal marker agrees, all semantic suffixes/pins and predecessor
   evidence validate, every necessary reader is upgraded or barred. Revalidate
   the whole vector and mode-specific activation before any gate opens. Crash
   or partial pointer fan-out preserves both units and remains gated.

There is no downgrade after v2 writes or emergency selection: even normal exit
references emergency history and namespace bars. v1-only daemon/receiver,
manifest/archive/snapshot reader, control boot or recovery tool must report
UNSUPPORTED_VERSION without rewriting, formatting, skipping or deleting state.
Mixed v1/v2 rolling installation is allowed while operating an untouched v1
unit with emergency capability unpublished; a v2 unit never becomes executable
until the whole affected unit satisfies migration gates. Old peers may be copied
to isolated quarantine by an upgraded tool, but receive no serving or ACK role.

## Golden vectors and negative conformance

The following self-contained Python generator has no file/network I/O and uses
only fixed synthetic bytes. It is a representation check, not a codec/runtime/
lab test. Its printed bytes and SHA-256 values are normative vectors; it also
pins malformed/unknown/mixed tags and the namespace registration boundary.
The larger authority/control graph above must be validated separately by `rw3`;
these isolated fixtures deliberately contain unresolved synthetic references
and cannot authorize protection or serving by themselves. The abort candidate
is an alternative fixture, not a continuation of the commit/protect fixture.

```python
import hashlib
import struct


def u16(n):
    return struct.pack('>H', n)


def u32(n):
    return struct.pack('>I', n)


def u64(n):
    return struct.pack('>Q', n)


def uid(n):
    return bytes([n]) * 16


def array(items):
    return u32(len(items)) + b''.join(items)


def crc32c(data):
    crc = 0xffffffff
    for byte in data:
        crc ^= byte
        for _ in range(8):
            crc = (crc >> 1) ^ (0x82f63b78 if crc & 1 else 0)
    return crc ^ 0xffffffff


def obj(kind, payload):
    prefix = b'HFS2OBJ\0' + u16(2) + u16(0) + u16(kind) + u16(0) + u32(len(payload))
    body = prefix + payload
    return body + u32(crc32c(body))


def ref(kind, value):
    return u16(kind) + u32(len(value)) + hashlib.sha256(value).digest()


# Complete original normal authority, volume 11/gen22/config33, epoch7.
# owner44/inc77, real partner55/inc88, members44/55/66, coordinator term9.
normal = (uid(0x11) + uid(0x22) + uid(0x33) + u64(7) + uid(0x44)
          + uid(0x55) + array([uid(0x44), uid(0x55), uid(0x66)])
          + u64(9) + uid(0x77) + uid(0x88))
normal_authority = b'\x01' + normal
# Synthetic typed ObjectRefs do not assert the referenced object exists.
launch = u16(8) + u32(24) + bytes([0xa8]) * 32
control = u16(4) + u32(24) + bytes([0xa4]) * 32
plan = u16(2) + u32(24) + bytes([0xa2]) * 32
position = uid(0x11) + uid(0x22) + uid(0x33) + u64(7) + u64(1)
closure = uid(0x99) + u64(1) + array([uid(0x11)])
e_position = uid(0x11) + uid(0x23) + uid(0x34) + u64(8) + u64(1)
descriptor = (b'\x02' + uid(0x11) + uid(1) + uid(2) + uid(0x23) + uid(3)
              + uid(0x44) + uid(0x77) + uid(0x78) + closure + array([e_position])
              + array([uid(0x44), uid(0x55), uid(0x66)])
              + array([uid(0x11) + normal_authority]))
prospective_ref = u16(0) + hashlib.sha256(descriptor).digest()
authority_payload = (uid(1) + uid(2) + uid(0x23) + uid(3) + uid(0x44)
                     + uid(0x77) + launch + closure + array([e_position])
                     + array([uid(0x44), uid(0x55), uid(0x66)])
                     + array([uid(0x11) + normal_authority]) + control + plan
                     + array([prospective_ref]))
emergency_object = obj(1, authority_payload)
emergency_authority = b'\x02' + uid(0x11) + ref(1, emergency_object)
# Complete owner FrameRefV1, unchanged old bytes; hash is fixture value aa*32.
frame_ref = b'\x01\x00\x00' + position + bytes([0xaa]) * 32
normal_ref = b'\x01\x01' + frame_ref
normal_v2_ref = b'\x02\x01' + frame_ref
emergency_ref = b'\x02\x02\x01\x00\x00' + e_position + bytes([0xaa]) * 32
principal = uid(1) + u32(1) + b'u'
legacy_id = principal + uid(0x11) + uid(0x33) + u64(1)
old_id = b'\x01' + legacy_id
new_id = b'\x02' + uid(1) + uid(0x70) + u64(2) + legacy_id
later_id = b'\x02' + uid(1) + uid(0x70) + u64(3) + legacy_id
assert len(normal) == 180 and len(frame_ref) == 99
assert old_id != new_id and new_id != later_id
assert normal_ref != emergency_ref


def validate_ref(value):
    if len(value) != 101:
        return 'INVALID_LENGTH'
    if value[0] not in (1, 2) or value[1] not in (1, 2):
        return 'UNSUPPORTED_TAG'
    if value[:2] == b'\x01\x02':
        return 'MODE_CONFUSION'
    return 'DECODED_REQUIRES_GRAPH'


assert validate_ref(normal_ref) == 'DECODED_REQUIRES_GRAPH'
assert validate_ref(normal_v2_ref) == 'DECODED_REQUIRES_GRAPH'
assert validate_ref(emergency_ref) == 'DECODED_REQUIRES_GRAPH'
assert validate_ref(b'\x01\x02' + frame_ref) == 'MODE_CONFUSION'
assert validate_ref(b'\x03\x01' + frame_ref) == 'UNSUPPORTED_TAG'
assert validate_ref(normal_ref + b'\0') == 'INVALID_LENGTH'
# Control lost prior unknown-ID history; all legacy IDs are still nonexecutable.
# No pathname is accepted by this pre-routing registration predicate.

def may_register(tag, registry, serial, frontier, bars, continuity, history):
    return (tag == 2 and registry == uid(0x70) and continuity and history
            and serial == frontier and serial not in bars)


assert not may_register(1, uid(0x70), 0, 3, {1, 2}, True, True)
assert not may_register(2, uid(0x70), 2, 3, {1, 2}, True, True)
assert not may_register(2, uid(0x71), 3, 3, {1, 2}, True, True)
assert not may_register(2, uid(0x70), 3, 3, {1, 2}, False, True)
assert not may_register(2, uid(0x70), 3, 3, {1, 2}, True, False)
assert may_register(2, uid(0x70), 3, 3, {1, 2}, True, True)
assert crc32c(b'123456789') == 0xe3069283


def frame(kind, sequence, body):
    payload = b'\x02' + emergency_authority + body
    header = struct.pack('>8sHHHHIIII16s16s16sQQ16s16sqII',
                         b'HFSJREC\0', 2, 0, 144, kind, 0, 148 + len(payload),
                         len(payload), 0, uid(0x11), uid(0x23), uid(0x34),
                         8, sequence, uid(3), uid(0x77), -1, 123456789, 0)
    return header + payload + u32(crc32c(header + payload))


selection_ref = u16(3) + u32(24) + bytes([0xa3]) * 32
commit = frame(128, 3, emergency_ref + array([e_position]) + selection_ref)
commit_position = e_position[:-8] + u64(3)
commit_ref = (b'\x02\x02\x01\x00\x00' + commit_position
              + hashlib.sha256(commit).digest())
protect = frame(130, 4, commit_ref + array([commit_position])
                + array([emergency_ref])
                + array([ref(1, emergency_object), plan, selection_ref, control])
                + b'\x00')
# Alternative isolated abort candidate with provisional result, not a terminal
# reply or proof of absence of an old normal COMMIT.
decision_id = uid(0x11) + uid(0x23) + uid(0x34) + u64(8) + new_id + u64(9)
provisional_abort = b'\x02' + u16(15) + b'\x00' * 3 + array([]) + b'\x00' + array([])
decision = frame(129, 5, decision_id + bytes([0xbb]) * 32 + emergency_ref
                 + b'\x02' + array([]) + provisional_abort + selection_ref)
# Legacy comparison views: only specified wrapper bytes are added/removed.
object_id = uid(0x11) + bytes.fromhex('77777777777747778777777777777777')
parent_id = uid(0x11) + bytes.fromhex('aaaaaaaaaaaa4aaa8aaaaaaaaaaaaaaa')
intent = u16(4) + object_id + parent_id + u32(1) + b'd' + array([])
legacy_internal = u16(1) + legacy_id + uid(0x11) + uid(0x55) + intent
legacy_digest = hashlib.sha256(b'HOMELABFS-INTERNAL\0' + legacy_internal).digest()
inner_document = b'\x02' + legacy_internal
class3_document = b'\x03' + u32(len(inner_document)) + inner_document
assert class3_document[0] == 3
assert struct.unpack('>I', class3_document[1:5])[0] == len(class3_document[5:])
assert class3_document[5] == 2 and class3_document[6:8] == u16(1)
assert hashlib.sha256(b'HOMELABFS-INTERNAL\0' + class3_document[6:]).digest() == legacy_digest
assert hashlib.sha256(class3_document).digest() != legacy_digest
assert hashlib.sha256(b'HOMELABFS-INTERNAL-2\0' + class3_document[6:]).digest() != legacy_digest
legacy_affinity = uid(0x99) + u64(1) + bytes([0xcc]) * 32
middle = legacy_digest + legacy_affinity + uid(0x11) + intent + array([uid(0x11)])
legacy_binding = legacy_id + middle + array([normal]) + array([position])
lifted_binding = old_id + middle + array([normal_authority]) + array([position])
authority_offset = len(old_id) + len(middle)
assert lifted_binding[0] == 1
assert lifted_binding[authority_offset:authority_offset + 5] == u32(1) + b'\x01'
unlifted_binding = (lifted_binding[1:authority_offset] + u32(1)
                    + lifted_binding[authority_offset + 5:])
assert unlifted_binding == legacy_binding
legacy_decision_prefix = uid(0x11) + uid(0x22) + uid(0x33) + u64(7)
legacy_decision_ref = legacy_decision_prefix + legacy_id + u64(9) + frame_ref
lifted_decision_ref = legacy_decision_prefix + old_id + u64(9) + normal_ref
assert lifted_decision_ref[56] == 1
ref_offset = 56 + len(old_id) + 8
assert lifted_decision_ref[ref_offset:ref_offset + 2] == b'\x01\x01'
assert (lifted_decision_ref[:56] + lifted_decision_ref[57:ref_offset]
        + lifted_decision_ref[ref_offset + 2:]) == legacy_decision_ref
result_prefix = b'\x01' + u16(0) + b'\x01' + object_id + b'\x00\x01'
result_suffix = array([position]) + b'\x01' + legacy_affinity + u64(1) + array([])
legacy_result = result_prefix + legacy_decision_ref + result_suffix
lifted_result = result_prefix + lifted_decision_ref + result_suffix
assert legacy_result[:len(result_prefix)] == lifted_result[:len(result_prefix)]
assert legacy_result[-len(result_suffix):] == lifted_result[-len(result_suffix):]
# Includes implicit native request/signature coverage, not just stored refs.
# These edge fixtures test construction order; they are not full wire objects.
dag_order = [
    ('old_authority', []), ('old_fence', ['old_authority']), ('old_control', []),
    ('descriptor', ['old_authority']),
    ('plan', ['old_control', 'descriptor', 'old_fence']), ('approval', ['plan']),
    ('intent', ['old_control', 'plan', 'approval']),
    ('native_request', ['intent', 'plan', 'descriptor', 'approval']),
    ('attestation', ['native_request', 'plan', 'descriptor', 'old_fence']),
    ('launch_evidence', ['attestation', 'plan', 'descriptor', 'old_fence']),
    ('authority', ['launch_evidence', 'intent', 'plan', 'old_authority', 'descriptor']),
    ('new_e_fence', ['authority', 'launch_evidence']),
    ('selection', ['plan', 'intent', 'launch_evidence', 'new_e_fence']),
    ('local_durable', ['intent', 'authority', 'selection']),
    ('activating', ['local_durable', 'authority', 'selection']),
    ('active', ['activating', 'authority', 'selection'])]


def construct_graph(order):
    hashes = {}
    for name, deps in order:
        if name in hashes or any(dep not in hashes for dep in deps):
            return None  # includes missing, self, forward and cyclic references
        payload = descriptor if name == 'descriptor' else name.encode('ascii')
        hashes[name] = hashlib.sha256(payload + b''.join(hashes[d] for d in deps)).digest()
    return hashes


assert construct_graph(dag_order) is not None
assert prospective_ref[2:] == hashlib.sha256(descriptor).digest()
bad_forward = [(n, d + ['new_e_fence'] if n == 'launch_evidence' else d)
               for n, d in dag_order]
bad_cycle = [(n, d + ['authority'] if n == 'attestation' else d)
             for n, d in dag_order]
assert construct_graph(bad_forward) is None
assert construct_graph(bad_cycle) is None
assert construct_graph([('self', ['self'])]) is None
assert construct_graph([('missing', ['absent'])]) is None
# Isolated canonical checkpoint-acceptance sum fixtures; referenced objects
# remain synthetic. Metadata below stands for independently resolved facts.
checkpoint_ref = u16(10) + u32(24) + bytes([0xca]) * 32
checkpoint_id = uid(0xc1)
checkpoint = frame(132, 6, checkpoint_ref + array([commit_ref]) + b'\x00')
checkpoint_position = e_position[:-8] + u64(6)
e_checkpoint_ref = (b'\x02\x02\x01\x00\x00' + checkpoint_position
                    + hashlib.sha256(checkpoint).digest())
checkpoint_protect = frame(130, 7, e_checkpoint_ref + array([checkpoint_position])
                           + array([commit_ref]) + array([checkpoint_ref]) + b'\x00')
proof_position = e_position[:-8] + u64(7)
checkpoint_proof_ref = (b'\x02\x02\x01\x00\x00' + proof_position
                        + hashlib.sha256(checkpoint_protect).digest())
acceptance_common = uid(0x11) + checkpoint_id + checkpoint_ref
normal_checkpoint_acceptance = b'\x01' + acceptance_common + normal_v2_ref
emergency_checkpoint_acceptance = (b'\x02' + acceptance_common + e_checkpoint_ref
                                  + checkpoint_proof_ref)
identity = (uid(0x11), checkpoint_id, checkpoint_ref, closure, e_position, e_position)
metadata = {
    normal_v2_ref: (64, 2, 1, identity, True),
    e_checkpoint_ref: (132, 2, 2, identity, True),
    checkpoint_proof_ref: (130, 2, 2, e_checkpoint_ref, True)}


def acceptance_ok(value, meta, expected):
    tag = value[0] if value else 0
    if tag not in (1, 2) or len(value) != (172 if tag == 1 else 273):
        return False
    if value[1:71] != expected[0] + expected[1] + expected[2]:
        return False
    source = meta.get(value[71:172])
    if source is None or source != ((64, 2, 1, expected, True) if tag == 1
                                    else (132, 2, 2, expected, True)):
        return False
    return tag == 1 or meta.get(value[172:]) == (130, 2, 2, value[71:172], True)


assert acceptance_ok(normal_checkpoint_acceptance, metadata, identity)
assert acceptance_ok(emergency_checkpoint_acceptance, metadata, identity)
assert not acceptance_ok(b'\x01' + emergency_checkpoint_acceptance[1:172], metadata, identity)
assert not acceptance_ok(emergency_checkpoint_acceptance[:-101], metadata, identity)
wrong_mode = dict(metadata)
wrong_mode[e_checkpoint_ref] = (132, 2, 1, identity, True)
assert not acceptance_ok(emergency_checkpoint_acceptance, wrong_mode, identity)
wrong_target = dict(metadata)
wrong_target[checkpoint_proof_ref] = (130, 2, 2, normal_v2_ref, True)
assert not acceptance_ok(emergency_checkpoint_acceptance, wrong_target, identity)
wrong_cut = identity[:-1] + (position,)
assert not acceptance_ok(emergency_checkpoint_acceptance, metadata, wrong_cut)
wrong_kind = dict(metadata)
wrong_kind[normal_v2_ref] = (49, 2, 1, identity, True)
assert not acceptance_ok(normal_checkpoint_acceptance, wrong_kind, identity)
wrong_e_kind = dict(metadata)
wrong_e_kind[e_checkpoint_ref] = (64, 2, 2, identity, True)
assert not acceptance_ok(emergency_checkpoint_acceptance, wrong_e_kind, identity)
wrong_n_mode = dict(metadata)
wrong_n_mode[normal_v2_ref] = (64, 2, 2, identity, True)
assert not acceptance_ok(normal_checkpoint_acceptance, wrong_n_mode, identity)
# Historic E coverage remains tag 2 after exit; current normal retention still
# needs its normal pair and complete durable obligations/publication.


def can_retain(mode, acceptance, pair, obligations, published):
    return (mode in (1, 2) and acceptance_ok(acceptance, metadata, identity)
            and (mode == 2 or pair) and obligations and published)


assert can_retain(1, emergency_checkpoint_acceptance, True, True, True)
assert can_retain(2, emergency_checkpoint_acceptance, False, True, True)
assert not can_retain(1, emergency_checkpoint_acceptance, False, True, True)
assert not can_retain(1, emergency_checkpoint_acceptance, True, False, True)
assert not can_retain(1, emergency_checkpoint_acceptance, True, True, False)
for name, value in [('normal_authority', normal_authority),
                    ('emergency_object', emergency_object),
                    ('emergency_authority', emergency_authority),
                    ('normal_ref', normal_ref), ('normal_v2_ref', normal_v2_ref),
                    ('emergency_ref', emergency_ref),
                    ('old_id', old_id), ('new_id', new_id), ('later_id', later_id),
                    ('e_commit', commit), ('e_protect', protect),
                    ('e_abort_candidate', decision), ('class3_document', class3_document),
                    ('legacy_binding', legacy_binding), ('lifted_binding', lifted_binding),
                    ('legacy_decision_ref', legacy_decision_ref),
                    ('lifted_decision_ref', lifted_decision_ref),
                    ('legacy_result', legacy_result), ('lifted_result', lifted_result),
                    ('successor_descriptor', descriptor), ('prospective_ref', prospective_ref),
                    ('e_checkpoint', checkpoint), ('e_checkpoint_protect', checkpoint_protect),
                    ('normal_checkpoint_acceptance', normal_checkpoint_acceptance),
                    ('emergency_checkpoint_acceptance', emergency_checkpoint_acceptance)]:
    print(name, len(value), value.hex(), hashlib.sha256(value).hexdigest())
```

Legacy vectors additionally pin exact wrapper reversibility and unchanged
original result positions/visibility. The class-3 fixture checks its semantic
digest using the original internal domain; the table lists SHA-256 of its exact
wrapper bytes, which is deliberately **not** that semantic request digest.

The construction check includes every native request/attestation coverage edge
between pre-Plan history, Plan/Approval/INTENT, launch evidence, authority, new
FENCE, Selection and activation. It hashes nodes in construction order and
rejects the former downstream-authority cycle and a new-FENCE forward dependency.
Those edge fixtures are not complete native wire artifacts/signatures. Separate
checkpoint fragments check the closed sum, exact target/mode/kind/identity/cut,
missing protection and preservation of historical E coverage in normal mode;
actual sync/normal protection and complete replica coverage remain runtime gates.

The independently pinned output lengths/digests below supplement the exact byte
recipe; changing a schema requires changing its version rather than regenerating
accepted old bytes.

| Vector | Bytes | SHA-256 of exact bytes |
|---|---:|---|
| `normal_authority` | 181 | `cb1292eca51ee82e3f5caccdb2b188d56f7c78dcb0d03c9ba170b74cf641c5b8` |
| `emergency_object` | 637 | `d3e0c5b50af57b0713658c1bd2a1aaee8ac432c54c17c00398318aac4fb1b672` |
| `emergency_authority` | 55 | `dfe495631759228330ebd2439b03cfc2c45fc13ba33988fd52a70621560376fe` |
| `normal_ref` | 101 | `9f59fb90ca9e1f100615f9f4dc1f35641c6da8cd4cd88ca704ee2c1abd37f5d4` |
| `normal_v2_ref` | 101 | `913316a8bcdd1071b5a05da120b95cc893c26a3ab6bf44c0fa1393ee28c7a1e1` |
| `emergency_ref` | 101 | `da6f1851596e045afd3314ca2169fed291e02839e4d028f6af43b69db265e394` |
| `old_id` | 62 | `c62ce780e0499fa5d56bbe50703a191b830bfa59120edecebb198966e49dedbc` |
| `new_id` | 102 | `d3713103c4ed5841a2ddeaab15613d8cdcea5473349bc4e035425bf9af36832a` |
| `later_id` | 102 | `1e364413c376b631f60e890e5087d645d0a4707af7415f373d180ae49d615d91` |
| `e_commit` | 411 | `7af638a5a3a07616f7f9c49f9a05f5338a14b6b687a1ffe01b227e5e679a85d0` |
| `e_protect` | 635 | `adf7b57f8d28e0a3a8c946cbddaaec8dbde2c7695f4dfbb56bf228ccf48d25e8` |
| `e_abort_candidate` | 561 | `150ed05ef7350225854c89fe44f1dac7bf0fafbb5f2992dd8c5aabdb0167180d` |
| `class3_document` | 176 | `68cf3aeff77031cd74ebd376534ae9da94239e06548fbe78ad7ed49ecb408ec4` |
| `legacy_binding` | 512 | `0a34c2e480ffad1aee6d2170b21c4ea14fb8ec120885bc006d8b99af9ec048b9` |
| `lifted_binding` | 514 | `6b439a026577ec2da31e1e13a1fb211cb37430de5e7ea4d21c348174f11504f1` |
| `legacy_decision_ref` | 224 | `974d8fe9f5865e68d52278fe97497b2636c860cd888d238a779b115a4a935ef5` |
| `lifted_decision_ref` | 227 | `79fab74d6d1402cf40bdd3c1d12d7272705a4279db5d33a05254b6e065e1161c` |
| `legacy_result` | 399 | `173a160b153ae50492cfdf557166fedb521269d02772046b27a8b49dbee76284` |
| `lifted_result` | 402 | `44ee4d37cdc35d25d5d830d1e22400a8d05ef3e72ee372115719b110074e2637` |
| `successor_descriptor` | 494 | `757776e2bf8d7746520808a8687caba07f38cad6ec70c7bc1bab3cbfb754489f` |
| `prospective_ref` | 34 | `99d2b812e2eb2d636ac72592a48dcb8e734e9b63da400736f5d560784315007f` |
| `e_checkpoint` | 348 | `faf84ec24759a67715d269f867751b5191ec2fd339b66fad7cd11013ef6eeb66` |
| `e_checkpoint_protect` | 521 | `56e9bcedb0b83f86b886351d913fc148f81fda4af3319af41c7ce7ba0c521966` |
| `normal_checkpoint_acceptance` | 172 | `cda5985996d79a0091fc85522a35ae8eea98cff9379b04a553fa3a3ddf28a865` |
| `emergency_checkpoint_acceptance` | 273 | `e648bb4cfe7ed3bfda9f10fb08cac5cd05cd3cd2761fdaa5484eaa8e62579675` |

Required additional parser/graph/compatibility cases for `rw3`:

| Invalid input/window | Required outcome |
|---|---|
| Object length 23 or >4 MiB; frame >8 MiB; list cap+1; nested graph >64 MiB/depth128; integer overflow | Reject before allocation; preserve input. |
| Valid CRC but unknown 2.1, object/record kind, tag, feature bit, nonzero reserved or trailing byte | Unsupported/corrupt, no fallback decoder or skipping. |
| ARef NORMAL with self/missing partner; mode NORMAL containing E_COMMIT; mode E containing ACCEPT/RECOVERY_SELECT | Reject; no fabricated normal evidence. |
| v1 RecordRef marked E; changed mode at same stream key; hash/creator/header/ref disagreement | Reject mode confusion/corruption, retain exact old bytes. |
| Native form-2 successor hashes downstream EmergencyAuthority, LaunchEvidence.fence names a new successor FENCE, descriptor/Plan/actual-authority mismatch or unknown coverage codec | Reject forward/cyclic evidence or unsupported form before launch/activation; retain guards and old proofs. |
| E_PROTECT before target/dependency/own sync; missing payload, prepare, home, anchor or graph cycle | No protection/ACK/apply/serving; uncertain writes stay retained. |
| Old normal candidate lacks true acceptance/selection; survivor syncs it or creates E_IMPORT | Indeterminate or explicit excluded loss lineage; never chosen by emergency predicate. |
| LegacyLift with nonlegacy request/authority/ref tags, double lift of normal v2 evidence, class-3 wrapper or v2 domain hashed as old request digest | Reject comparison/digest; exact source bytes and source-version dispatch remain authoritative. |
| Existing normal/emergency ID changes binding/coordinator/redo/digest/outcome across entry/exit | Reject ID conflict/protocol corruption; preserve immutable old result. |
| Missing old request list; reused caller nonce; old tag1 unknown registration after loss; old tag2 serial/future registry | No path resolution/claim/execution; exact historical result or excluded indeterminate only. |
| Singleton CAS races, registry snapshot rollback, frontier missing, namespace serial exhaustion | One exact successor or gated; no fresh designation/namespace. |
| Expired/wrong-action/replayed approval, valid transport principal, status-only admin, arbitrary Artifact | No action; signed typed approval/audit privilege and exact scope required. |
| Replayed old grant/new incarnation, recovery-only normal ACK, stale revoked session/third node automatic rejoin | Deny before data acceptance/publication; bars survive exit/restart. |
| Checkpoint acceptance wrong kind/mode/checkpoint/closure/vector, absent/mismatched E_PROTECT, tag2 proof relabelled NORMAL or historical E source used to bypass current normal pair | Reject publication/retention; preserve each source's actual proof and enforce complete pair/GC coverage. |
| Orphan checkpoint acceptance, partial CURRENT/migration, archive missing key/retrieval/hold, one participant trim | Preserve predecessor/local history, block retention; stop writes before reserves. |
| One final receipt, receipt for wrong B/incarnation, partial MODE_INSTALL/EXIT_COMMITTED | Keep gates closed; no fallback to E protection after NORMAL_REQUIRED. |
| Exit receipt whose durable vector stops short of F, receipt or FinalCut naming another kind-10 checkpoint, capture whose checkpoint is not at its cut (EM16) | Exit stays gated; the receipt is refused before it is stored. Receipts are matched to checkpoints by checkpoint ref, and each checkpoint needs its own receipt. |
| v1-only reader/receiver/manifest/archive/snapshot/control/bootstrap/client against v2 unit | Explicit unsupported version; no serving, normal ACK, downgrade, repair or format-on-open. |

The local generator checks bytes and specified predicate fragments only. It does
not establish broker/launcher continuity, real sync, request service integration,
cache fencing, pair durability or any Emergency scenario. No runtime, infrastructure
or model evidence is claimed by that generator. The separate
[bounded Emergency model](../../spec/tla/README.md#emergency-activation-and-exit-nx3)
checks abstract singleton/frontier and exit predicates; it does not verify this
byte schema or a broker implementation. Existing `native-vm-stop-v1` limits and
per-action/per-window approval requirements remain unchanged.

## EM02 primitive decisions

Decided 2026-12-13 under the owner's delegation; the owner may override.
Implemented in `internal/journal/emergency`. Each decision lists the options
considered and the reason for the choice.

1. **ClosureKey size.** A ClosureKey has 1..64 volumes. The 64 cap is the
   closure cap above; an empty closure selects nothing and is rejected.
2. **One version per closure in a Scope.** Options: (a) each closure UUID
   at most once; (b) several versions of one closure in one Scope. Chosen
   (a). A Plan acts on one membership snapshot per closure; two versions in
   one Scope leave open which membership governs admission and budget, and
   a version change is a new Plan. A volume also belongs to at most one
   closure of a Scope, and a Scope has at most 64 closures.
3. **Budget entries for unavailable volumes.** Options: (a) entries only
   for closure volumes; (b) exactly one entry for every scope volume,
   closure and unavailable alike, with a zero ceiling for an unavailable
   volume; (c) entries for unavailable volumes with any ceiling. Chosen
   (b). It follows "Budget arrays cover every scope volume" (l.388)
   literally, since Scope includes `unavailable`. A deliberately unavailable
   volume admits no writes, and "zero never means unlimited" makes the zero
   ceiling an explicit refusal rather than a missing entry. (c) would let a
   Plan budget writes to a volume it marks unavailable.
4. **What must fit total_bytes.** "All charges/reserves fit total_bytes"
   means the checked sum of every per-volume `ceiling` plus the global
   `reserve_bytes`, `queue_bytes`, `graph_bytes`, `archive_bytes` and
   `staging_bytes` is at most `total_bytes`. Each per-volume `reserve` is
   already inside its ceiling and is not added again. per_volume is
   nonempty, and `graph_bytes` is at most the 64 MiB graph cap.
5. **Volume charges.** A charge that would pass `stop_at` stops writes; a
   zero ceiling admits no bytes. The charge helper assumes a validated
   entry.
6. **ObjectRef sets.** An entry with the same `(kind,sha256)` key but a
   different length is corruption, following "unequal bytes at one key are
   corruption" (l.41-42).
7. **Approval (kind 5).** `not_before` is strictly before `not_after` (an
   empty window approves nothing) and `audit_ordinal` starts at 1, like
   the RegistryFrontier ordinal (l.653-654). The codec checks shape only;
   signature, key, approver privilege and clock checks belong to the
   approval consumer.

## Normal3 composition: emergency format 2.1 (EM01 addendum)

Status: specification, task 705/EM01 (`rw3`), 2026-12-13. Unimplemented; it
grants no activation, exit, loss, fence, lab or serving authority. Every
decision below is **decided 2026-12-13 under the owner's delegation; the owner
may override.** Each decision ends with the options considered, the
rejected ones and the reason for the chosen one. The 2.0 text above, its
generator, its 25 golden vectors and its negative table are unchanged. New
vectors are in a separate generator at the end of this section.

Everything above composes emergency mode with **v1** normal history: the
`RecordRef` encodings are only 1 and 2 (l.60–63), `AuthorityRef` tag 1 is
`NormalAuthorityV1` (l.64–66), `History` uses v1 `Position` (l.339–340),
journal 2.0 inherits v1 bodies through T (l.141–185), and `MODE_INSTALL`
and `ExitPrepare` install a v1 normal authority vector (l.196, l.646).
[Normal format 3.0](Normal-format.md) has its own namespace and leaves this
composition to `rw3`. This section fixes it. It settles gaps G1–G4 and
confirms G12 of the emergency/membership plan; the decision numbers are
cited by later tasks.

| Gap | Decisions |
|---|---|
| G1: E2 is defined over v1 normal | D1 version, D2 `RecordRef`, D3 `AuthorityRef`, D4 histories, D5 journal |
| G2: normal history after exit | D5 journal, D7 exit target, D8 checkpoints |
| G3: one owner stream vs all-origin streams | D6 streams and sources |
| G4: emergency-side `loss_hold` check | D9 plan observation |
| G12: no `lv3` verifier | D11 test-double verifier |
| (follows from D5–D7) | D10 request identity |

### D1. Version 2.1, normal3 only

A recovery unit whose normal history is normal3 uses emergency format
**2.1**: objects use `HFS2OBJ` major 2 minor 1, journal frames major 2 minor 1,
and protocol Hello major 2 minor 1. The capability gains feature bit 1
(`normal3-composition`, value 2). Every 2.1 field that is fixed to 1 in 2.0
(`Plan.required_features`, `Migration.required_features`, `Reader.features`,
`Hello.features`) is fixed to 3 in 2.1, and `Migration.target_minor` is 1. A
2.0 reader rejects 2.1 bytes, as the negative row "unknown 2.1" above already
requires. A 2.1 reader decodes 2.0 and 2.1 with separate strict decoders and
never gives one the other's defaults.

2.1 is **normal3 only**. Inside a 2.1 object or frame, `RecordRef` encoding 1,
`AuthorityRef` tag 1, `SuccessorDescriptor` tag 1, `CheckpointAcceptance`
tag 1, payload mode 1, Artifact kind 12 and kind 54 are invalid. A unit is
either 2.0 (v1 normal history) or 2.1 (normal3 history). Converting a 2.0 unit
or v1 history into a 2.1 unit is an `rr3` whole-unit import with its own
versioned record; 2.1 never lifts v1 or 2.0-normal bytes implicitly. Unless a
decision below says otherwise, every 2.0 rule applies to 2.1 unchanged.

Options considered:

1. Add the normal3 forms to 2.0 as new tags. Rejected: 2.0 bytes that are
   already specified (History, Plan, `MODE_INSTALL`) would change meaning, and
   the 2.0 negative table requires unknown tags and an unknown 2.1 to fail
   rather than be read by context.
2. A new emergency major 3. Rejected: major 3 is normal3's namespace, and 2.0
   plus `HFS2OBJ` are reserved for emergency (Normal-format l.9–15); a new
   major would also restate every unchanged 2.0 schema.
3. Keep the v1 forms valid inside 2.1 next to the normal3 forms. Rejected: one
   unit would then hold two normal histories that no reader composes, and the
   v1 majority rules contradict the all-origin contract.
4. **Chosen:** minor 2.1 plus a feature bit, normal3 only, with v1 import left
   to `rr3`. It reuses every unchanged 2.0 schema and keeps 2.0 bytes exact.

### D2. `RecordRef` encoding 3 names a normal3 frame

```text
RecordRef (2.1) = encoding:u8 || protection:u8 || body:<encoding schema>
  encoding=2: FrameRefV1 of an exact E2 frame; protection must be 2 EMERGENCY
  encoding=3: NormalRef of an exact normal3 HFSNREC frame; protection must be 1 NORMAL
NormalObjectRef = kind:u16 || length:u32 || sha256:bytes[32]
```

`NormalRef` is the exact 178-byte normal3 schema (stream, sequence, creator,
kind, hash of the complete original frame); it is decoded and validated with
the normal3 codec of the unit's pinned normal minor. The 2.1 `RecordRef` is 101
bytes for encoding 2 and 180 bytes for encoding 3. Sets sort by encoding, then
by the 2.0 key for encoding 2 and by `(OriginStream, sequence)` for encoding 3;
the hash, creator and kind are values at that key, so unequal values at one key
are corruption. Encoding 3 with protection 2 is mode confusion. Encoding 2 with
protection 1 is invalid in 2.1, because 2.1 has no v2 normal frames (D5).

`NormalObjectRef` names an exact complete `HFSNOBJ` object: `kind` is its object
kind (1 authority, 2 closure checkpoint), `length` its complete length
(payload + 28) and `sha256` the SHA-256 of its **payload**, which is the normal3
identity convention (Normal-format l.110–114 for authorities, l.692–697 for
closure checkpoints). Resolve and validate the full object before use.

Options considered:

1. Write the normal3 identity into `FrameRefV1` positions. Rejected: the
   normal3 key (cluster, origin, journal incarnation, creator launch, kind) does
   not fit, and dropping fields loses identity.
2. Name normal3 frames by hash only. Rejected: hash-only proofs are forbidden
   (l.251–252); the stream key is needed for sorting, suffix order and
   conflict detection.
3. **Chosen:** encoding 3 carrying the exact `NormalRef`, so the ref is the
   one normal3 itself uses and decodes with the normal3 codec.

### D3. `AuthorityRef` tag 3 is a normal3 closure authority

```text
AuthorityRef (2.1) = tag:u8 || body
  tag=2: volume:uuid || ObjectRef(kind=1 EmergencyAuthority)      (unchanged)
  tag=3: volume:uuid || authority:NormalObjectRef(kind=1)
SuccessorDescriptor (2.1) = tag:u8 || body
  tag=2: EmergencySuccessor                                         (unchanged)
  tag=3: volume:uuid || authority:NormalObjectRef(kind=1)
```

Tag 3's hash equals `NormalAuthorityHash` of the referenced authority. `volume`
must be one of that authority's `Volumes`. All volumes of one normal3 closure
reference the same authority object; authority vectors still sort uniquely by
volume. The normal owner/partner pair is the authority's `Sequencer` and
`OwnerPartner`, distinct admitted nodes, as normal3 requires; tag 3 never
means one available node. `PredecessorAuthority`, `EmergencySuccessor.predecessors`,
`Plan.fence_predecessors`, `Checkpoint.authorities`, `FinalCut.authorities`,
`ExitPrepare.successors` and `MODE_INSTALL.authority_vector` use this 2.1 type.
A tag-3 `SuccessorDescriptor` was to be the form-2 fence encoding of a normal3
exit successor, replacing the tag-1 flat normal descriptor of l.434–437; its
hash covers the authority hash. The encoding and its vectors stay defined, but
since EM16 (D7) no 2.1 Plan carries one: an exit Plan has no successor
descriptors and its successors are bound by `ExitPrepare.successors` instead.
In 2.1, `LaunchEvidence.coverage_form` must be 2: form 1 is the v1 flat normal
fence and has no normal3 meaning. Normal3 fence formats belong to the
fence-broker tasks (SN18/SN19).

**Closure boundaries.** For a tag-3 predecessor, `ClosureKey.closure` equals
`NormalAuthority.Closure`, `ClosureKey.version` equals its `ManifestVersion`,
and `ClosureKey.volumes` equals the set of its `Volumes`. A 2.1 emergency never
splits or merges a normal3 closure. `EmergencyAuthority.members` equals the
placement set R (`NormalVolume.Replicas`), which must be the same three nodes
for every closure volume in the fixed native profile; otherwise activation is
unsupported. The designated node is in R.

Options considered:

1. Embed the complete `NormalAuthority` payload in the tag, as tag 1 embeds
   `NormalAuthorityV1`. Rejected: the payload can reach several MiB (S and R up
   to 4096) and would repeat once per volume.
2. Reference the authority by the hash of the complete `HFSNOBJ` bytes.
   Rejected: it would differ from `NormalAuthorityHash`, which slots, control
   headers and recovery records use.
3. **Chosen:** `NormalObjectRef` with the payload hash, plus kind and length
   so bounds are checked before the object is resolved, as for `ObjectRef`.

### D4. Histories, cuts and exclusions over normal3

```text
Cut = tag:u8 || body
  tag=2: Position                       (an E2 emergency stream position)
  tag=3: SelectedRef                    (normal3 selected certificate)
SourceCut = stream:OriginStream || anchor:u64 || through:u64 || last:optional<NormalRef>
BaselineRef = tag:u8 || body
  tag=2: ObjectRef(kind 10, 11 or 12)
  tag=3: NormalObjectRef(kind=2 ClosureCheckpoint)
History3 = volume:uuid || predecessors:array<Cut> || selected:Cut ||
           sources:array<SourceCut> || suffix:array<RecordRef> ||
           baseline:optional<BaselineRef>
Exclusion = tag:u8 || body
  tag=2: Position                       (every frame of that E2 stream after it)
  tag=3: stream:OriginStream || after:u64   (normal3 LossSuffix)
```

`SelectedRef` is the exact normal3 schema (Normal-format, ordered slot) and
`SourceCut` the exact one of Checkpoints E6.
A tag-3 cut belongs to `History3.volume` and its slot authority is a tag-3
authority of that volume's lineage. A tag-2 cut names an E2 stream of that
volume. When `selected` is tag 3, `sources` is **all-origin**: exactly one
`SourceCut` for every origin stream of the volume created by any node of the
authority's admitted set S or still in the obligation inventory, including
origins outside R, sorted by stream, with `last` present iff `through > 0`. When
`selected` is tag 2, `sources` is empty. `suffix` lists, in key order, the
exact frames above the selected cut that the history still needs: encoding-2
emergency frames and encoding-3 normal3 frames (for example an outside origin's
durable COMMIT choice whose slot is not yet selected). `predecessors` sort by
tag and then bytes, without duplicates. A tag-3 baseline is a normal3 closure
checkpoint verified by the RC22 rules under its own authority; the history then
covers that checkpoint plus each `SourceCut` after it.

In every 2.1 object, `History3` replaces `History` (`Plan.predecessors`,
`Selection.histories`, `Obligation.histories`, `Archive.source_histories`),
`Plan.selected` is `array<Cut>`, and `Plan.excluded` and
`LossIdentity.excluded` are `array<Exclusion>` (one per stream, sorted by tag
and stream). Every other `Position` or `Vector` field of 2.1 (for example
`EmergencyAuthority.histories`, `E_COMMIT.dependencies`, `E_PROTECT.prefix`,
`Checkpoint.committed/applied`, `FinalCut.cut`, `PairReceipt.durable`,
`Coverage2.through`, `Retention.reclaim_through`, `Publication.applied` and
protocol message 4) names **emergency** streams only. Normal3 state is never
written as a `Position`; a v1-style vector would collapse per-origin streams
and the ordered slot into one number, which normal3 forbids.

Options considered:

1. Keep `History` over `Position` and write normal3 state as positions.
   Rejected: it collapses per-origin streams and the ordered slot into one
   number per volume.
2. A separate history type per object field. Rejected: the same information
   in more types, with more chances to diverge.
3. **Chosen:** one tagged `Cut` and one all-origin `History3`, with tags 2 and
   3 matching the `RecordRef` encodings.

### D5. Journal 2.1: emergency frames only; normal history is normal3

Journal 2.0 mode 1 (v1-shaped normal frames inside v2) **does not survive** in
2.1. Every nonstructural 2.1 frame has payload mode 2 and a tag-2 authority.
Normal history before, between and after emergencies is normal3 `HFSNREC` in
`OriginSource` streams, never an E2 frame. Consequently the inherited kinds
that 2.0 restricts to mode NORMAL (3 COMMIT, 36 DECISION, 48–51
PROMISE/ACCEPT/TAIL_REPORT/RECOVERY_SELECT, kind 64 CHECKPOINT_ACCEPT, kind 53
as an exit configuration) and kind 54 are invalid in 2.1. The 2.0 "full normal
protection/majority predicate" (l.174–185) has no 2.1 use: normal3 protection
is the all-origin predicate of D7. All other inherited kinds keep their 2.0
mode-E rules, with T now replacing `FrameRef` by the 2.1 `RecordRef`.

`E_IMPORT` (kind 131) with an encoding-3 `original` imports a normal3 outcome.
`original` is a kind 4 `OriginChoice` (COMMIT or DECLINE), a kind 6
`SlotSelection` or a kind 7 `NormalResult`. `dependencies` contain the origin's
`OriginFragment` (kind 11, the exact grant bytes), the choice, and for kinds 6
and 7 the complete selection graph that `VerifyNormalGraph` (or its cut-bounded
successor) accepts. A durable COMMIT choice is adopted even when selection or
result is unknown (Emergency, gz3); a durable DECLINE resolves NO_EFFECT; a
missing choice is unknown, never DECLINE. Imports of one sequencer lifetime are
appended in slot-serial order, and a slot whose predecessor is neither the
selected cut nor an earlier import blocks the closure. The recovered
`ORDINARY_RESULT` (kind 9) names the `OriginFragment` as `mutation` and the COMMIT
choice as `commit` (absent for NO_EFFECT, with outcome 2), with the `E_IMPORT`
as resolution; its value is the grant's fixed `Result` or `NoEffectResult`,
compared byte for byte. LegacyLift never applies to normal3 bytes: dispatch is
by `RecordRef.encoding`, and normal3 values are already typed. Normal3 has no
transaction kinds yet (`8w3`), so a 2.1 import of a normal3 2PC frame needs a
later version.

Options considered:

1. Keep mode 1 with v1-shaped normal bodies inside E2 frames. Rejected: its
   majority predicate contradicts the all-origin contract, and a unit would
   carry two normal formats.
2. Keep mode 1 but wrap normal3 bodies in E2 frames. Rejected: normal3 frames
   have their own envelope, creator prefix and `OriginSource` storage; a
   wrapper would give one frame two identities (creator vs wrapper) and
   amount to a cast, which Normal-format forbids.
3. **Chosen:** drop mode 1. Normal history is normal3 `HFSNREC` only, and the
   emergency side references it by encoding 3.

### D6. Emergency streams are the designated node's own streams (G3)

The 2.0 statement "all nonstructural frames in one owner stream" (l.126) stays
true in 2.1 and means: every mode-E frame of a volume is created by the
designated node in that volume's E2 stream (header volume, emergency history
generation/configuration/epoch, sender = designated, sender incarnation =
its launch). It is an E2 stream at the 2.0 `/v2/` path. It is not an
`OriginStream`, is never appended to an `origin-v3/` or `replica-v3/` tree, and
no normal3 record names it. A recovery-only peer stores a byte-exact copy.

Pre-emergency normal3 history keeps its per-origin form. The survivor retains
exact verified copies (its own `origin-v3/` streams and `replica-v3/` copies of
every other origin, including an outside origin W) and references them only by
encoding-3 `RecordRef`s and `History3.sources`. Creators stay the original
origins; nothing is copied into the emergency stream or recreated under the
survivor's identity. From INTENT until EXIT_COMMITTED no node appends any normal3
frame (including `SourceRelease`, `ReplicaPolicy` and checkpoints) to any
stream of a scope volume.

All-origin exclusion: a 2.1 Plan adds `origins`, the union of S over the
predecessor authorities. Every origin other than the designated node must be
covered by `old_launches` with an enrolled native-vm-stop target. An origin that
the approved fence policy cannot stop (an outside-R W that is not one of the
enrolled guests) makes the Plan invalid until a separate policy decision
(Emergency, gz3).

Options considered:

1. Copy outside-origin frames into the emergency stream under the survivor's
   identity. Rejected: it replaces the creator, which normal3 forbids for any
   transfer, and loses W's original proof.
2. Make the emergency stream a normal3 `OriginStream` of the designated node.
   Rejected: E2 frames have a different header and kind set, so one
   `OriginSource` would hold two formats.
3. Allow an outside origin that the approved fence cannot stop, on an operator
   statement. Rejected: Emergency (gz3) requires a separate policy decision for
   new fence targets.
4. **Chosen:** the emergency stream stays the designated node's own E2 stream;
   normal3 sources are referenced by encoding-3 refs and `E_IMPORT`; every
   origin must be fenceable.

### D7. Exit installs normal3 successor authorities (G2)

The exit target is one normal3 `NormalAuthority` per reopening closure,
referenced by tag 3 in `ExitPrepare.successors` and
`MODE_INSTALL.authority_vector`. The exit Plan carries no successor
descriptors, and an exit publishes no form-2 LaunchEvidence (decided
2026-12-13 under the owner's delegation; the owner may override; Emergency.md
"EM16 exit controller", *Fence evidence*). It satisfies:

- `Cluster` unchanged; `Registry` and `RegistryRevision` are those of the
  rebuilt coordination lineage bound by `ExitPrepare.coordination`.
- `RecoveryGeneration` is the emergency generation (Emergency, exit), and
  `Closure` is the emergency `ClosureKey.closure`.
- `Volumes` is exactly the closure's volumes; each has `Generation` equal to the
  emergency generation, a fresh never-used `Configuration`, an `Epoch` above
  every earlier normal3 and emergency epoch of that volume, and `Replicas`
  equal to the members R.
- `Admitted` is the predecessor S (`Plan.origins`), **including** barred nodes:
  S and R record membership and placement obligations, and normal3 requires at
  least three of each. Eligibility is withheld by the exclusion set below.
- `Sequencer` A and `OwnerPartner` B are the launches (`node`, `incarnation`;
  the `NodeLaunch.launch` UUID is dropped) of the two `PairReceipt` nodes,
  distinct members of R. A (`Sequencer`) is the designated node's current
  launch and B (`OwnerPartner`) the Plan's `peer` (EM16, decided 2026-12-13
  under the owner's delegation; the owner may override; this replaces "fixed
  by the exit Plan's tag-3 descriptor", since the Plan carries none).
- `FenceLineage` is the predecessor lineage plus the SHA-256 of every
  `FinalCut.fences` LaunchEvidence object.
- `ManifestVersion` and `ManifestSHA256` follow the unchanged normal3 closure
  rules.

**Exclusion set.** ExitPrepare 2.1 adds `barred:array<uuid>` after
`unavailable`; it is exactly S minus A's and B's nodes. Before persisting
NORMAL_REQUIRED, A and B each store `barred` in their normal3 control-root store
(the store that keeps promise and counter floors, Normal-format l.237–250; not a
normal record). The normal3 Authorizer refuses every launch of a barred node,
in every role (origin, sequencer, memory, forwarder, reader), before any session
data. Restart, etcd state, a larger epoch or transport credentials never shrink
the set. Clearing a node needs a later explicit normal transition owned by the
membership tasks; it is not defined here.

**`MODE_INSTALL` in 2.1** (kind 133, field order unchanged) is the last
nonstructural frame of each reopening volume's emergency stream. Its payload
mode is 2 with that stream's tag-2 authority (2.0 required mode 1, which no
longer exists). `body.mode` stays 1 NORMAL_REQUIRED, `exit` names the
ExitPrepare, and `authority_vector` equals `ExitPrepare.successors` for the
volume's closure. Only `SEGMENT_SEAL` may follow it. The peer holds it through
its byte-exact stream copy, and the two `PairReceipt`s verify it at both nodes,
as in 2.0; no ACCEPT is invented.

**After exit**, protection is the ordinary normal3 all-origin predicate, not a
placement majority (Cluster-and-ownership): a remote origin O is protected by
its durable `OriginChoice` plus the retained `MemoryAcceptance` at M = A; an
A-origin request by A durable plus M = B. Selection is by A. Both `PairReceipt`s
name the **same** kind-10 checkpoint object at B; the successor lineage's first
grant (serial 1) has `Baseline` equal to `ObjectRef(10).sha256` of that
object, the SHA-256 of its complete `HFS2OBJ` bytes (E2 identity, not the
normal3 payload-hash convention). Each successor
origin starts a fresh journal incarnation with `OriginOpen`. Normal3 frames
never name E2 frames; the link back is the baseline hash, the closure
checkpoint evidence of D8 and the independent control's EXIT_COMMITTED.

Options considered:

1. Remove barred nodes from S (and R) in the successor authority. Rejected:
   normal3 requires at least three members in S and in R, and the pair alone is
   two; removing them from R would also drop their retention obligations
   (Emergency, retention).
2. Add the bar to the `NormalAuthority` object. Rejected for now: it changes
   the normal3 schema, which needs a normal minor and reader upgrade outside
   `rw3`. Emergency.md l.419–420 asks to persist exclusions "in normal
   admission authority"; for normal3 that is the control-root set, which the
   Authorizer reads together with the installed authority. Moving the set into
   the authority object later stays possible (O5).
3. Keep `MODE_INSTALL` in mode 1, or write the install as a new normal3 record.
   Rejected: mode 1 no longer exists (D5); a new normal3 kind belongs to the
   X01 kind ranges and its owner tasks, and normal3 frames cannot name E2
   frames.
4. **Chosen:** barred nodes stay in S and R, `ExitPrepare.barred` plus the
   control-root exclusion set withhold eligibility, and `MODE_INSTALL` is the
   last emergency frame.

### D8. E `Checkpoint` (kind 10) and the normal3 closure checkpoint

The two objects are distinct and never cast into each other; each reader
rejects the other's envelope (`HFS2OBJ` vs `HFSNOBJ`).

1. **Entry.** A normal3 closure checkpoint (`HFSNOBJ` kind 2, Normal-format
   l.692) may be a `History3` baseline (`BaselineRef` tag 3) for predecessor
   history whose prefix was released (RC05 anchors).
2. **During emergency** only kind 10 is written. A 2.1 kind 10 has tag-2
   authorities only; `required_suffix` and `pins` may hold encoding-3 refs to
   retained normal3 frames that are not yet imported.
3. **Exit.** The B checkpoint is a kind 10 with a tag-2 acceptance. The first
   normal3 closure checkpoint of the successor lineage has `Predecessor`
   absent and `Evidence` equal to exactly 76 bytes: `ObjectRef(10)` of the B
   checkpoint then `ObjectRef(17)` of ExitCommitted. Its `Sources` and
   obligation inventory cover only the successor lineage's streams. The
   retained E streams and pre-emergency normal3 streams stay under the
   emergency obligations (kind 14 / `Obligation`) until O1 defines their
   release; the normal3 checkpoint never claims them.
4. `CheckpointAcceptance` keeps tag 2 only in 2.1. No normal3 acceptance tag is
   added: normal3 never accepts a kind 10.
5. **Reclamation after exit is not defined.** Before exit the designated node
   may reclaim E segments under the kind-14 tag-2 rules. After exit, no mode-E
   record can be written and no normal3 record releases E streams or
   pre-emergency normal3 streams under an emergency baseline. Both stay retained
   and charged to the budget until a later versioned retention composition
   (`8r3`/`rr3`) defines their release (open question O1).

Options considered:

1. Merge kind 10 and the normal3 closure checkpoint into one object. Rejected:
   their authorities, cuts (emergency positions vs selected slots) and
   acceptance rules differ.
2. Add a normal3 acceptance tag for kind 10. Rejected: no normal3 record
   accepts an E2 object, so it would need a new normal3 kind.
3. For point 5, define the post-exit release record now. Rejected: it needs a
   normal3 kind in `8r3`'s retention lifecycle, outside this task. Allowing
   kind-14 release after exit was also rejected: no mode-E frame can be
   written after NORMAL_REQUIRED.
4. **Chosen:** two distinct objects linked by the baseline hash and the
   closure checkpoint `Evidence`; post-exit reclamation stays open. Keeping the
   bytes costs only space, which the stop-writes budget already enforces.

### D9. The Plan binds the observed coordination policy and `loss_hold` (G4)

This is the emergency-side check that Takeover leaves open (l.1517–1524). Plan
2.1 has this exact field order (2.0 fields with the D4 types, plus `origins`
and `observed`):

```text
Plan (2.1) = cluster:uuid, run:uuid, transition:uuid, action:u8,
  expected_control:ObjectRef(4), generation:uuid, designated:uuid, scope:Scope,
  predecessors:array<History3>, members:array<uuid>, origins:array<uuid>,
  old_launches:array<NodeLaunch>, old_domains:array<ViewDomain>,
  policy_sha256:bytes[32], enrollment_sha256:bytes[32], verifier_sha256:bytes[32],
  proposed_launches:array<NodeLaunch>, fence_predecessors:array<PredecessorAuthority>,
  successors:array<SuccessorDescriptor>, selected:array<Cut>, loss:u8,
  excluded:array<Exclusion>, unknown_outcomes:u8, peer:optional<NodeLaunch>,
  coordination:Coordination, observed:PolicyObservation, budget:Budget,
  preservation:array<File>, required_features:u64 (=3)
PolicyObservation = registry_revision:u64 || modification_revision:u64 ||
  policy_sha256:bytes[32] || source:u8 || mode:u8 || loss_holds:array<LossHold>
LossHold = closure:uuid || transition:uuid
```

`origins` sorts by UUID, has at most 4096 entries and contains `members`.
`observed` records one read of the coordination `Policy`: its registry
revision, etcd modification revision, the SHA-256 of the exact stored canonical
value, `source` (1 linearizable quorum read, 2 serializable read of the
survivor's own etcd member when quorum is unavailable; other values invalid),
`mode` (1 normal, 2 emergency) and every `loss_hold{closure, transition}` it
contains, sorted by `(closure, transition)` and unique. The existing
`policy_sha256` field keeps its 2.0 meaning. Coordination unreadable by either
source means no Plan can be built.

- **Preview.** A Plan is invalid when a `LossHold.closure` is a scope closure
  or the closure of a scope `unavailable` volume (an unknown closure counts as
  held). Actions 1 and 2 also require `mode` 1. For the other actions the mode
  rule belongs to G5 (task EM11).
- **Apply, source 1.** Immediately before the INTENT CAS, the singleton reads
  the policy again and refuses the CAS unless `modification_revision` and
  `policy_sha256` are unchanged. After INTENT and before EXCLUDING it installs
  the emergency coordination policy by compare-and-swap against exactly
  `modification_revision`; a failed CAS leaves the attempt GATED with no fence
  started. Because `L2` bumps the policy revision and requires a normal policy,
  either `L2` happened first and the emergency side refuses, or the emergency
  policy is installed first and `L2` refuses. No step overlaps.
- **Apply, source 2.** No compare-and-swap is possible. The Plan is admissible
  only when the storage survey behind `Selection` found no `NormalLossRecovery`
  (kind 19), and no transition evidence of a generation outside
  `Plan.predecessors`, in any member history, and the Approval explicitly
  accepts the residual window. That window is the one Takeover already accepts:
  an `L2` committed by a quorum the local member had not yet applied, whose loss
  then stops at its next step boundary on seeing the emergency intent.

Options considered:

1. Bind the observation in the Approval only. Rejected: the operator reviews
   the immutable Plan digest; a fact outside the Plan is not part of it.
2. Bind it in the INTENT control record. Rejected: control is written after
   approval, but the refusal must happen at preview.
3. Refuse every Plan when etcd has no quorum. Rejected: emergency is meant for
   a survivor that may have lost quorum; it would make emergency impossible
   exactly when it is needed.
4. Accept a local read without conditions. Rejected: a silent overlap with a
   loss step.
5. Build a Plan with an "unknown" observation when etcd is unreadable.
   Rejected: no hold can then be checked.
6. **Chosen:** a Plan field; source 1 with re-read and compare-and-swap;
   source 2 only with a clean storage survey and explicit approval; no Plan
   when coordination is unreadable. Consequence: a survivor whose own etcd
   member data is lost or corrupt cannot enter emergency under 2.1 (O7).

### D10. Request identity in 2.1

`RequestID2` adds `tag=3: cluster:uuid || NormalNamespace || id:RequestIDV1`,
the exact body of a normal3 tag-2 `NormalRequestID` (Takeover, generation-scoped
request identity). Tag 1 stays the untyped `RequestIDV1` that normal3 3.0 grants
carry. Tags 1, 2 and 3 are pairwise disjoint even with equal inner bytes. After
an emergency loss, `deny_v1=1` bars tags 1 **and** 3, and the namespace bars
cover every earlier emergency serial, as in 2.0. A non-loss activation keeps the
normal3 closure's namespace set and `tag1_allowed` for existing claims; new
emergency work uses tag 2.

At exit, the successor normal3 identity state is: after an emergency loss,
`tag1_allowed=false` and the set `{NormalNamespace(registry, generation,
serial)}`, built from the current emergency `Namespace` (registry, serial) and
the emergency generation; without a loss, the predecessor set plus that
embedded namespace and the predecessor `tag1_allowed`. The registries differ,
so the embedding never collides with a normal3 loss namespace, and its
generation is the successor's recovery generation, as normal3 validation
requires. Normal3 grants carry `NormalRequestID` only with the serving-path
request-document version (W2), so until W2 an exit whose emergency history
contains tag-2 requests stays gated.

Options considered:

1. Bar every normal3 namespace at exit and make clients re-register. Rejected:
   it breaks retries and status of emergency-era IDs.
2. Allocate a fresh normal3 namespace at exit. Rejected: normal3 allocates
   namespaces only at an accept-loss `L2` through coordination.
3. **Chosen:** embed the current emergency namespace as a normal3 namespace;
   the registries differ, so it cannot collide.

### D11. LaunchEvidence verifier in simulations (G12)

Confirmed: simulations and unit tests may inject a test-double LaunchEvidence
verifier through an interface. The production default verifier refuses every
`verifier_version` (unknown, therefore blocked, l.414–416) until the `lv3`
strict codec and verifier exist. The test double lives only in test code and
cannot be selected by configuration or flag. This matches RC08 for fence
evidence.

Options considered:

1. Let simulations wait for `lv3`. Rejected: it blocks the emergency sims
   (EM12) on an unscheduled artifact codec.
2. A production verifier stub enabled by configuration. Rejected: a flag could
   enable it in production.
3. **Chosen:** an interface with a refusing production default and a
   test-only double.

### Transport and objects in 2.1

Hello 2.1 has major 2, minor 1 and features 3; message kinds are unchanged.
Message 1 may carry a complete `HFSNREC` normal3 frame and message 2 a complete
`HFSNOBJ` object (authority or closure checkpoint), dispatched by exact magic,
so a recovery-only peer can receive the retained normal3 sources and
authorities. This is not a fallback decoder; an unknown magic is rejected.
Because `ObjectRef` and `NormalObjectRef` kind numbers overlap, 2.1 appends one
field to two messages: message 3 is `array<RecordRef> || array<ObjectRef> ||
array<NormalObjectRef>` and message 4 ends with `missing_normal_objects:
array<NormalObjectRef>`. Normal3 frames are requested and reported as
encoding-3 `RecordRef`s. How
one Endpoint chooses among the 1.0 greeting, the normal3 HELLO and `HFSWIRE2`
is G7 (task EM07).

Summary of the 2.1 object changes (field order is unchanged except where noted):

| Object kind | 2.1 change |
|---|---|
| 1 EmergencyAuthority | predecessors tag 2/3; D3 closure and members rules |
| 2 Plan | full field list in D9 (`origins`, `observed`, D4 types, features 3) |
| 3 Selection | `histories` are `History3`; `normal_proofs` use encoding 3; `affinity` and `prepares` empty (no normal3 transactions); `anchors` encoding 2 only |
| 4 Control | `normal_required` names 2.1 MODE_INSTALL frames; `deny_v1` per D10 |
| 7 LossIdentity | `excluded` is `array<Exclusion>`; `deny_v1` per D10 |
| 8 LaunchEvidence | `coverage_form` 2 only; descriptors are those of emergency successors (tag 2); an exit publishes none (D7, EM16), so tag-3 descriptors never occur |
| 10 Checkpoint | tag-2 authorities only; D8 |
| 11 Archive, 14 Retention (Obligation) | `History3` |
| 15 FinalCut | tag-2 authorities; `cut` names emergency streams |
| 16 ExitPrepare | tag-3 `successors`; `barred:array<uuid>` inserted after `unavailable` |
| 17 ExitCommitted | `normal_protection` uses encoding 3 |
| 19 Publication | acceptance tag 2 only |
| 20 Migration, Reader | minor 1, features 3 |
| 5, 6, 9, 12, 13, 18, 21 | minor 1 only |

### 2.1 golden vectors and negative cases

This second generator is independent of the first and pins only the new 2.1
forms. Its normal3 bytes were cross-checked against the Go normal3 codec
(`DecodeNormalAuthority`/`EncodeNormalAuthority`, `NormalAuthorityHash`, and the
`NormalRef` and `SelectedRef` field encoding). The isolated fixtures contain
synthetic hashes and prove no graph, sync or authority.

```python
import hashlib
import struct


def u16(n):
    return struct.pack('>H', n)


def u32(n):
    return struct.pack('>I', n)


def u64(n):
    return struct.pack('>Q', n)


def uid(n):
    return bytes([n]) * 16


def array(items):
    return u32(len(items)) + b''.join(items)


def crc32c(data):
    crc = 0xffffffff
    for byte in data:
        crc ^= byte
        for _ in range(8):
            crc = (crc >> 1) ^ (0x82f63b78 if crc & 1 else 0)
    return crc ^ 0xffffffff


def nobj(kind, payload):
    head = (b'HFSNOBJ\0' + u16(3) + u16(0) + u16(kind) + u16(0)
            + u32(28 + len(payload)) + u32(len(payload)))
    return head + payload + u32(crc32c(head + payload))


def nref(kind, payload):
    # NormalObjectRef: kind, complete object length, SHA-256 of the payload.
    return u16(kind) + u32(28 + len(payload)) + hashlib.sha256(payload).digest()


# Exit successor authority: cluster1, registry0a rev5, emergency generation23,
# closure99, members/R and S 44/55/66, volume11 gen23 config35 epoch9,
# sequencer A=(44,79), partner B=(55,89), one fence-lineage hash fd*32.
volume = uid(0x11) + uid(0x23) + uid(0x35) + u64(9) + array([uid(0x44), uid(0x55), uid(0x66)])
authority = (uid(1) + uid(0x0a) + u64(5) + uid(0x23) + uid(0x99) + u64(1)
             + bytes([0xcc]) * 32 + array([uid(0x44), uid(0x55), uid(0x66)])
             + array([volume]) + uid(0x44) + uid(0x79) + uid(0x55) + uid(0x89)
             + array([bytes([0xfd]) * 32]))
authority_object = nobj(1, authority)
authority_hash = hashlib.sha256(authority).digest()
authority_ref = b'\x03' + uid(0x11) + nref(1, authority)
successor3 = authority_ref  # SuccessorDescriptor tag 3 has the same body
prospective3 = u16(0) + hashlib.sha256(successor3).digest()
# Pre-emergency normal3 COMMIT choice (kind 4) of origin 66 in its own stream.
stream = uid(1) + uid(0x11) + uid(0x22) + uid(0x33) + u64(7) + uid(0x66) + uid(0x67)
normal_ref = stream + u64(4) + uid(0x66) + uid(0x68) + u16(4) + bytes([0xab]) * 32
record_ref3 = b'\x03\x01' + normal_ref
emergency_ref = (b'\x02\x02\x01\x00\x00' + uid(0x11) + uid(0x23) + uid(0x34)
                 + u64(8) + u64(1) + bytes([0xaa]) * 32)
legacy_ref = b'\x01\x01\x01\x00\x00' + uid(0x11) + uid(0x22) + uid(0x33) + u64(7) + u64(1) + bytes([0xaa]) * 32
assert len(normal_ref) == 178 and len(record_ref3) == 180 and len(authority_ref) == 55
# Selected cut of the predecessor normal3 history (slot serial 3).
certificate = stream[:-32] + uid(0x44) + uid(0x45) + u64(9) + uid(0x44) + uid(0x46) + u16(6) + bytes([0xac]) * 32
slot = bytes([0xa1]) * 32 + uid(0x44) + uid(0x46) + u64(3)
cut3 = b'\x03' + slot + certificate
cut2 = b'\x02' + uid(0x11) + uid(0x23) + uid(0x34) + u64(8) + u64(1)
source_cut = stream + u64(1) + u64(4) + b'\x01' + normal_ref
history3 = (uid(0x11) + array([]) + cut3 + array([source_cut]) + array([record_ref3])
            + b'\x00')
loss_hold = uid(0x98) + uid(0x97)
observation = u64(5) + u64(41) + bytes([0xbe]) * 32 + b'\x01' + b'\x01' + array([loss_hold])
principal = uid(1) + u32(1) + b'u'
legacy_id = principal + uid(0x11) + uid(0x33) + u64(1)
request_id3 = b'\x03' + uid(1) + uid(0x0a) + uid(0x24) + u64(1) + legacy_id


def validate_ref21(value):
    if not value or value[0] not in (2, 3) or len(value) < 2 or value[1] not in (1, 2):
        return 'UNSUPPORTED_TAG'
    if value[0] == 3 and value[1] != 1:
        return 'MODE_CONFUSION'
    if value[0] == 2 and value[1] != 2:
        return 'NO_V2_NORMAL'
    if len(value) != (101 if value[0] == 2 else 180):
        return 'INVALID_LENGTH'
    return 'DECODED_REQUIRES_GRAPH'


assert validate_ref21(record_ref3) == 'DECODED_REQUIRES_GRAPH'
assert validate_ref21(emergency_ref) == 'DECODED_REQUIRES_GRAPH'
assert validate_ref21(legacy_ref) == 'UNSUPPORTED_TAG'
assert validate_ref21(b'\x03\x02' + normal_ref) == 'MODE_CONFUSION'
assert validate_ref21(b'\x02\x01' + emergency_ref[2:]) == 'NO_V2_NORMAL'
assert validate_ref21(record_ref3 + b'\0') == 'INVALID_LENGTH'
assert validate_ref21(b'\x04\x01' + normal_ref) == 'UNSUPPORTED_TAG'


def plan_admissible(source, mode, holds, scope, unavailable, closure_of,
                    acknowledged, survey_clean):
    # D9 preview for actions 1 and 2. source 1 linearizable read, 2 local
    # serializable read, 3 unavailable; mode 1 normal, 2 emergency policy.
    if source not in (1, 2) or mode != 1:
        return False
    if any(volume not in closure_of for volume in unavailable):
        return False  # an unknown closure counts as held
    covered = set(scope) | {closure_of[volume] for volume in unavailable}
    if any(closure in covered for closure, _ in holds):
        return False
    return source == 1 or (acknowledged and survey_clean)


member = {uid(0x99)}
other_hold = [(uid(0x98), uid(0x97))]
known = {uid(0x12): uid(0x98)}
assert plan_admissible(1, 1, other_hold, member, [], {}, False, False)
assert not plan_admissible(1, 1, [(uid(0x99), uid(0x97))], member, [], {}, False, False)
assert not plan_admissible(1, 2, [], member, [], {}, False, False)
assert not plan_admissible(1, 1, other_hold, member, [uid(0x12)], known, False, False)
assert not plan_admissible(1, 1, [], member, [uid(0x13)], known, False, False)
assert plan_admissible(1, 1, [], member, [uid(0x12)], known, False, False)
assert not plan_admissible(2, 1, [], member, [], {}, False, True)
assert not plan_admissible(2, 1, [], member, [], {}, True, False)
assert plan_admissible(2, 1, [], member, [], {}, True, True)
assert not plan_admissible(3, 1, [], member, [], {}, True, True)
for name, value in [('normal3_authority_object', authority_object),
                    ('normal3_authority_ref', authority_ref),
                    ('normal3_prospective_ref', prospective3),
                    ('normal3_record_ref', record_ref3),
                    ('normal3_cut', cut3), ('emergency_cut', cut2),
                    ('history3', history3), ('policy_observation', observation),
                    ('request_id_tag3', request_id3)]:
    print(name, len(value), value.hex(), hashlib.sha256(value).hexdigest())
print('authority_hash', authority_hash.hex())
```

`plan_admissible` is the D9 preview predicate for actions 1 and 2 only: it
refuses an emergency-mode policy, a hold on a scope closure or on the closure
of an `unavailable` volume, and an `unavailable` volume whose closure is
unknown. The mode rule for the other actions is G5 (EM11). `normal3_authority_ref` and the tag-3 descriptor have equal bytes by
definition; `normal3_prospective_ref` hashes that descriptor.

| Vector | Bytes | SHA-256 of exact bytes |
|---|---:|---|
| `normal3_authority_object` | 404 | `d525ee6ece0dc5f18eddb994733559bdcbb752134dadad17cfd0b445005aaf20` |
| `normal3_authority_ref` | 55 | `84ea94d9ed117d397cb8a304e47c7ef4ec1bb67290035538e10bf502f3700b5c` |
| `normal3_prospective_ref` | 34 | `b10593a33e52b5ca654d2e1803bb745e8a6def5eb2391993b917d4a5140da029` |
| `normal3_record_ref` | 180 | `96a76cf3803654559721a48541cd9db05d25454977a0a6cea6c0697f8c0e040e` |
| `normal3_cut` | 251 | `a08ce2f1745a07f313933416e7b3b8836166250b2752b0aa9385e610872d889d` |
| `emergency_cut` | 65 | `361e48b1a41ca2a4f44fc72be62ffbcab3e67cdc7a353bf55b682d499619e041` |
| `history3` | 759 | `1284e69a7db94b77857e895253cee5a18905962859e167fa8f203bc923fed523` |
| `policy_observation` | 86 | `d90d88f771d018e0399f671170ceb95c4b0232094fe7e809d1f8b88f5f44a4fd` |
| `request_id_tag3` | 118 | `bdc122a1ed2d95f3c335d61e3ecb2f126e586beb58fe653c8c2e89a8dfa6e652` |

The authority hash (`NormalAuthorityHash`) of the fixture is
`a9679eb3009a636456c10903aee5c1e90e69e98eae041c5f9b93bf1d0e8d19e5`.

Additional 2.1 negative cases for the codec tasks:

| Invalid input | Required outcome |
|---|---|
| 2.1 bytes with `RecordRef` encoding 1, encoding 2 + NORMAL, encoding 3 + EMERGENCY, `AuthorityRef`/descriptor/acceptance tag 1, payload mode 1, kind 3/36/48–51/54/64, or Artifact kind 12 | Reject; no v1 or v2-normal fallback |
| 2.1 field fixed to 3 (features) holding 1, or 2.0 bytes holding 3 | Unsupported version/feature |
| Tag-3 authority whose volume is not in its `Volumes`, hash not over the payload, wrong object kind, or one closure's volumes naming different authority objects | Reject before use |
| Emergency closure key differing from the tag-3 authority's closure, manifest version or volume set; members differing from R or not three | Activation unsupported |
| `History3` with a tag-3 cut but a missing origin stream (an outside-R origin omitted), an unsorted or duplicate `SourceCut`, `last` presence not matching `through`, or `sources` beside a tag-2 cut | Reject; closure stays gated |
| Normal3 state written as a `Position`/`Vector`, or an E2 stream named by an encoding-3 ref | Reject mode confusion |
| `E_IMPORT` of a normal3 slot out of serial order, a missing `OriginFragment`, a choice treated as DECLINE when absent, or a LegacyLift over normal3 bytes | Reject; outcome stays unknown |
| A normal3 append to a scope volume between INTENT and EXIT_COMMITTED | Reject; no protection or serving |
| Plan whose `origins` omits an S member, or holds an origin outside the enrolled fence targets | Plan invalid |
| Plan whose `observed` holds a hold on a scope closure, an unknown source or mode, a changed revision or digest at INTENT, or source 2 without the clean survey and explicit approval | No INTENT CAS; GATED |
| Successor authority with a recovery generation other than the emergency generation, A = B, a pair node outside R, a volume epoch not above every predecessor, or a barred node missing from `ExitPrepare.barred` | Exit stays gated |
| A barred node's launch in any normal3 role after exit, or a set shrunk by restart/etcd/epoch | Deny before session data |
| `MODE_INSTALL` with payload mode 1, or any mode-E frame after it in that stream | Reject; no fallback to E protection |
| The two exit `PairReceipt`s naming different kind-10 checkpoints; a successor serial-1 baseline or first closure checkpoint `Evidence` that does not match | Exit stays gated |
| `RequestID2` tag 3 after an emergency loss, or the embedded exit namespace colliding with a normal3 loss namespace | Barred identity, refused before path resolution |
| Production LaunchEvidence verification with any `verifier_version` while `lv3` is absent | Refuse |

### Open questions (not decided here)

- **O1.** Releasing E segments and pre-emergency normal3 sources after exit
  (D8 point 5) needs a versioned retention composition (`8r3`/`rr3`).
- **O2.** Converting a 2.0 unit or v1 history into 2.1 is `rr3`'s whole-unit
  import (D1).
- **O3.** Until W2, exit with tag-2 emergency requests stays gated (D10).
- **O4.** (Decided by EM11 below and in Emergency.md "Registry and
  coordination policy".) Which emergency authority wins when the host registry and the etcd
  emergency policy disagree, and the D9 mode rule for actions 3–7, are G5
  (task EM11). D9 source 1 already makes the etcd emergency-policy CAS a gate
  between INTENT and EXCLUDING; EM11 must keep that ordering or revisit D9.
- **O5.** Clearing a barred node after exit (D7) belongs to the membership
  tasks (EM18–EM21).
- **O6.** Importing normal3 transaction frames needs a later version once
  `8w3` defines them (D5).
- **O7.** A survivor whose own etcd member data is lost or corrupt cannot build
  a Plan (D9), so it cannot enter emergency under 2.1. A storage-side hold
  marker written by the loss machine would lift this; that is an owner choice.
- **Follow-up.** Takeover.md l.1517–1524 still calls the emergency-side
  `loss_hold` check open. It needs a one-line cross-reference to D9; that file
  is outside this task.

## EM03 tagged-reference and identity decisions

Implemented in `internal/journal/emergency` (`refs.go`, `authority.go`,
`identity.go`). Every decision below is **decided 2026-12-13 under the owner's
delegation; the owner may override.**

1. **Minor-scoped tags.** Every tagged codec takes the minor of its enclosing
   object or frame. 2.0 accepts `RecordRef` encodings 1/2, `AuthorityRef` and
   `SuccessorDescriptor` tags 1/2 and `RequestID2` tags 1/2. 2.1 accepts
   `RecordRef` encodings 2 (EMERGENCY only) and 3, tags 2/3, and `RequestID2`
   tags 1/2/3 (D10 keeps tag 1 as the untyped normal3 3.0 identity). The tags
   are checked before the body is decoded. Option rejected: one reader for
   both minors, which would read a tag by context.
2. **Predecessor volume.** `PredecessorAuthority.volume` must equal the
   volume its `AuthorityRef` selects. Two volumes in one entry would leave the
   vector's sort key ambiguous.
3. **One prospective ref per closure volume.** `EmergencyAuthority.prospective`
   has exactly one entry per closure volume, sorted by index, and each selected
   descriptor is tag 2 for that volume, in closure order. Descriptors are per
   volume (l.364), so fewer refs would leave a volume without a reviewed
   successor and more would select one twice.
4. **Complete bars.** Registration and routing treat the identity control as
   complete only if its bars are exactly `(registry, 1) … (registry,
   serial−1)`. Only a loss allocates after serial 1 and each loss bars every
   earlier serial (l.531–541), so a missing bar is a lost frontier and returns
   INDETERMINATE, never a live namespace.
5. **Registration tags.** `may_register` accepts only tag 2 (the fixture
   refuses tag 1 even without a loss; new work needs a version-2 registration).
   Tag 3 registers only through normal3 and is refused here.
6. **Disjoint routing.** Before any lookup or path, a tag-2 identity is decided
   by the emergency control alone: the current serial is admitted, an earlier
   serial is excluded, another registry or a future serial is
   `UNSUPPORTED_ID_NAMESPACE`. Tags 1 and 3 are excluded when `deny_v1=1` (D10)
   and otherwise decided by the closure's normal3 namespace set alone, through
   an interface that `recovery/loss.NamespaceSet` satisfies with an adapter. A
   missing set is INDETERMINATE. Neither side reads the other's namespace, so
   equal registry UUIDs or serials never cross.
7. **Gap.** The 2.1 object envelope (minor 1) is not in the envelope codec yet,
   so `EncodeEmergencyAuthorityObject` is 2.0 only; the 2.1 payload codec exists.

## EM04 control-object decisions

Implemented in `internal/journal/emergency` (`control_*.go`, `pointer.go`):
object kinds 2–4 and 6–9 and 21 (l.394–403, l.664) in 2.0 and 2.1, the D4
`Cut`/`History3`/`Exclusion` types, the D9 `PolicyObservation`, and the
50-byte `HFS2PTR` pointer (l.875–881). Fixtures and their independent
generator are in `testdata/control/`. Every decision below is **decided
2026-12-13 under the owner's delegation; the owner may override.**

1. **Envelope minor.** Control codecs take the minor of the enclosing
   object. A 2.1 object is the same `HFS2OBJ` envelope with minor 1 (D1),
   written and read by control-object wrappers; minor 0 delegates to the
   EM02 envelope codec unchanged. `RefOf` and `ObjectRef.Matches` still read
   2.0 envelopes only (EM03 gap 7 stays open for them).
2. **Plan histories.** `predecessors` has exactly one history per scope
   closure volume, sorted by volume. A missing volume would leave a closure
   member without a reviewed selection. History positions and suffix frames
   belong to the history's volume; the suffix is in `RecordRef` key order
   with no sequence gap inside one stream.
3. **Plan cuts.** `selected` is a sorted set of cuts of scope closure
   volumes. The 2.0 `excluded` uses the 2.1 rule (one position per stream,
   sorted), since two exclusion points in one stream are ambiguous.
4. **Launches.** `old_domains` has one entry per `old_launches` entry, with
   the same launch, in the same order ("cover every old launch", l.376–378).
   `proposed_launches` name members only. `peer` is a member other than the
   designated node.
5. **Successors.** Each fence predecessor selects its own scope closure
   volume, sorted uniquely. A tag-2 successor names the Plan's cluster, run,
   transition, generation and designated node, the Plan's members, exactly
   one scope `ClosureKey`, a proposed launch of the designated node, and as
   predecessors exactly its closure subset of `fence_predecessors` (l.371).
   So a descriptor that names any other authority, such as a later
   EmergencyAuthority, is invalid.
6. **History3.** A tag-3 cut belongs to the history's volume through its
   certificate's stream; the certificate is a selection record (normal3
   kind 6). `SourceCut` uses the normal3 rule: anchor ≥ 1 and ≤ through+1,
   `last` present iff through > 0, and `last` ends the same stream at
   through. Completeness of the all-origin sources against S is a graph
   check, not a codec check.
7. **D9 split.** `Plan.Validate` refuses a `loss_hold` on a scope closure
   for every action and a mode other than 1 for actions 1 and 2.
   `PreviewObservation` adds what needs outside facts: the closure of each
   unavailable volume (unknown counts as held) and, for source 2, the
   approval's acknowledgement and the clean storage survey. It reproduces
   every `plan_admissible` assert of the 2.1 generator.
8. **Control.** Revision 1, phase ENROLLED and an absent `previous` occur
   together. ENROLLED has no plan, approval, launch, exit or namespace
   (serial 0, deny_v1 0). `exit` is required at EXIT_COMMITTED and allowed
   otherwise only at GATED. `current` is a launch of the designated node.
   Bars are exactly `(registry, 1) … (registry, serial−1)`, serial > 1
   requires deny_v1 = 1, and deny_v1 = 1 requires an allocated serial.
9. **Grant and Revocation.** Session revisions start at 1; a revocation's
   revision is at least 2, above the first grant's. A role-1 grant has bit 2
   and may also carry bits 0 and 1.
10. **LossIdentity.** `excluded_namespaces` is exactly the complete bar set
    below its serial; `baseline` refs have kind 10, 11 or 12.
11. **LaunchEvidence.** The attestation is an Artifact of kind 5 (external
    fence attestation). Form 1 exists only in 2.0, with request 1.0, no
    successor refs and a nonzero verifier version; form 2 has request 2.0,
    verifier version 2 and at least one successor ref; guard revision ≥ 1.
    The mechanism UUID and the attestation are checked by the verifier, not
    by the codec. `CheckLaunchEvidence` binds the evidence to the exact Plan
    object bytes (ref, cluster, transition, policy, old launches, a proposed
    launch, successor indexes and descriptor hashes) and then calls the
    `LaunchEvidenceVerifier`; nil selects the production default, which
    refuses every `verifier_version` (D11).
12. **RegistryFrontier.** Ordinal 1 exactly when `previous` is absent;
    control revision and guard revision ≥ 1; bars as in decision 8.
    `CheckFrontierControl` compares a frontier with the control it
    publishes.
13. **Pointer targets.** A pointer names kind 19 (checkpoint CURRENT), 4
    (host control) or 21 (external frontier, l.671); the reader states the
    kind it expects.
14. **Not here.** Cross-object rules (Control action and scope against its
    Plan, the CAS chain, a Grant against current control, Selection against
    the graph) belong to the registry and graph tasks (EM05, EM11).

## EM06 checkpoint, coverage, archive, exit and migration decisions

Implemented in `internal/journal/emergency` (`checkpoint*.go`, `exit.go`,
`migration.go`, `format_marker.go`): the shared `CheckpointAcceptance`,
`PairReceipt`, `Coverage2` and `Obligation` encodings, object kinds 10–20 in
2.0 and 2.1 (the D-table changes: `History3`, tag-2 checkpoint and final-cut
authorities, tag-3 exit successors, `ExitPrepare.barred`, encoding-3 normal
protection, 2.1 MODE_INSTALL in mode 2, minor-1 migration with features 3)
and the major-2 data/journal `format.json` marker. Fixtures and their
independent generator are in `testdata/checkpoint/`. Every decision below is
**decided 2026-12-13 under the owner's delegation; the owner may override.**

1. **Minors.** Every object of kinds 10–20 exists in 2.0 and 2.1 with the
   EM04 minor-scoped envelope wrappers. A 2.0 checkpoint or final cut takes
   any 2.0 authority tag; 2.1 takes tag 2 only (D8, D-table).
2. **Pair receipts.** "Exactly one owner/one peer receipt, sorted by node"
   means: receipts of exactly two distinct nodes, sorted uniquely by
   `(node, checkpoint sha256)`, and every checkpoint named by one node is
   named by the other. One closure is therefore exactly two receipts naming
   the same kind-10 object (D7); a FinalCut names exactly one checkpoint per
   closure. Options rejected: exactly two receipts per object (forbids a
   multi-closure exit, since kind 10 has one closure); receipts with no node
   rule (allows a third node). Which receipt is the owner is fixed by the
   exit Plan and checked by the graph.
3. **Acceptance tags.** The codec already requires the ref tags of the sum:
   tag 1 accepts with an exact v2 NORMAL frame `(2,1)` (never a v1 `(1,1)`
   frame, which never accepts a kind-10 object), tag 2 with `(2,2)` frames.
   Kinds, the E_PROTECT target, identity and verification need the resolved
   frames: `CheckAcceptance` takes a resolver and reproduces every
   `acceptance_ok` assert of the 2.0 generator; `CheckRetentionGate`
   reproduces every `can_retain` assert (historic E coverage keeps tag 2 but
   normal-mode retention still needs the current pair).
4. **Literal coverage.** `literal=1` requires exact original frames, so every
   coverage entry is method 2 (archive). Method 1 (a kind-10 checkpoint) and
   method 3 (a snapshot, which always binds a kind-10 checkpoint) are
   checkpoint-based and rejected. `CheckLiteralSource` adds the resolved-object
   rule: the archive has no checkpoint, no replacement and at least one exact
   frame segment. Option rejected: accepting a snapshot because its journal
   dataset holds exact segments; the snapshot's consistency point is still the
   semantic checkpoint.
5. **Coverage2.** Method 1/2/3 requires source kind 10/11/12; any other
   method (including a replica memory receipt) is invalid. Coverage entries
   of an Obligation name its own replica, their `through` volumes are history
   volumes, and they sort uniquely by `(method, source kind, source sha256)`.
   Incarnation absence (barred/offline replica) is a graph fact. Empty
   coverage is allowed: missing coverage preserves local history and stops
   writes. Obligation sets sort uniquely by replica.
6. **Checkpoint.** One authority, one committed and one applied position and
   one catalog per closure volume; a catalog's home is its volume and its id
   the checkpoint UUID; roots and payload bases are homed in closure volumes;
   the visibility names the closure; namespaces sort uniquely with nonzero
   serials.
7. **Archive.** Without a checkpoint the archive holds at least one exact
   frame segment and no semantic replacement; holds are nonempty; exact
   frames have role 3 and payloads role 2.
8. **Snapshot.** At least one dataset; holds are nonempty and every dataset
   hold is listed in `holds`.
9. **Retrieval.** At least one file, a hold, and `retrieved_bytes` equal to
   the checked sum of the file lengths, so the counted bytes are the bytes
   revalidated before retention.
10. **Replacement.** One source ref per record, index-aligned and in
    RecordRef set order; each record carries the frame magic of its encoding
    (`HFSJREC` for encodings 1/2, `HFSNREC` for 3), hashes to its ref's
    SHA-256 and belongs to a closure volume. This makes "source refs map one
    to one to those exact bytes" a local check.
11. **Marker minor.** The major-2 `format.json` minor is the unit's
    emergency minor: 0 for a 2.0 unit, 1 for a 2.1 unit (as
    `Migration.target_minor`, D1). Option rejected: minor 0 for both, which
    would let a 2.0-only store reader open a 2.1 unit. The decoder accepts
    only the exact canonical bytes (decode, re-encode, compare), so field
    order, duplicates, unknown fields, whitespace, UUID spelling and the
    single final LF are all enforced. `CheckMarkerPair` requires the two
    roles to agree on minor, volume and root.
12. **Retention.** Locally: at least one primary acceptance (manifest equal
    to `Retention.checkpoint`) and at most one per volume.
    `CheckRetentionCheckpoint` adds the resolved-checkpoint rule: exactly one
    primary entry per closure volume, each naming the checkpoint UUID.
13. **Publication.** `checkpoint`, `manifest` and the acceptance manifest
    name the same kind-10 object (`manifest.hfs` is that object), the
    acceptance and `applied` name the volume, the volume is in the closure,
    the visibility names the closure, and the two private roots and dataset
    GUIDs are nonzero and distinct. `CheckPublicationCheckpoint` compares
    applied and visibility with the resolved checkpoint.
14. **ExitPrepare.** 2.0 successors are tag 1, 2.1 successors tag 3, sorted
    uniquely by volume and disjoint from `unavailable`; visibilities sort
    uniquely by closure; 2.0 has no barred set. That `barred` equals S minus
    the pair and that one closure's volumes name one authority object need
    the resolved authority (graph).
15. **ExitCommitted and FinalCut.** NORMAL_REQUIRED is nonempty, one
    owner-stream E2 frame per volume, `(2,1)` in 2.0 and `(2,2)` in 2.1 (D7);
    normal protection is NORMAL, encoding 3 in 2.1. A FinalCut's closures obey
    the Scope rules and its cut and authorities have one entry per closure
    volume.
16. **Migration.** `complete=1`, target major 2 with the object's minor, the
    fixed features of the minor (1 or 3), at least one preserved predecessor
    file, a nonempty scope, and readers sorted uniquely by `(component,
    identity)`, each of the object's minor and features.
    `CheckMigrationReaders` refuses an inventoried actor that is not attested.
17. **Not here.** Cross-object and graph rules (sync and durability, pair
    identity against the exit Plan, all-origin completeness, the journal
    RETENTION byte equality, kind-14/kind-19 chains) belong to the graph and
    exit tasks.

## EM05 journal 2.0 frame and graph decisions

Implemented in `internal/journal/emergency` (`frame*.go`, `kinds_*.go`,
`graph.go`). Every decision below is **decided 2026-12-13 under the owner's
delegation; the owner may override.**

1. **Kind 54 is not a v2 frame.** It stays a v1-only record and is rejected
   in a v2 header in both minors. This narrows the inherited set `48..55`
   listed for 2.0: kind 54 enters a 2.0 graph only as old v1 evidence, which
   reads "import old evidence only" literally. Option rejected: a v2 kind 54
   under T, which would let a new emergency stream mint a record whose v1
   meaning is anchor retirement, outside any emergency rule.
2. **Class-3 documents.** `RequestDocument2` class 3 (embedded v1 document)
   is accepted only in 2.0 and only in kind 17. Class 3 exists to carry a v1
   request forward unchanged; every other kind can name a class-1/2 document.
   Option rejected: class 3 wherever a document appears, which would give two
   encodings for one new request and two digests for the same intent.
3. **Reporter roles.** The reporter kinds 48–50 are accepted only in payload
   mode NORMAL. An emergency stream has one designated writer (D6) and no
   recovery reporters. Option rejected: mode-E reporters, which no rule of
   l.121–253 gives a meaning.
4. **CheckpointAcceptance order.** Kind 65 `checkpoint_accepts` is sorted by
   (volume, checkpoint) with no duplicates, like every other set, so one value
   has one encoding. Option rejected: sender order, which makes the frame hash
   depend on iteration order. The type itself is EM06's
   (`checkpoint_types.go`), which EM05 reuses; only kind 65's set order is
   EM05's (`checkFrameAcceptanceSet`). EM06's retention acceptance set has its
   own key, (volume, checkpoint, manifest), because it is a different set.
5. **Evidence.** 2.0 Evidence holds v1 frames (decoded by the v1 decoder,
   never given v2 defaults) or v2 frames of the same minor; 2.1 Evidence holds
   only 2.1 emergency frames (D5 leaves no v1 history in 2.1). Nested
   structural or evidence-bearing frames are rejected so evidence depth stays
   one. Option rejected: arbitrary nesting, which the graph caps would have to
   bound recursively.
6. **Lifted refs.** `DecisionRef`/`PrepareRef` lifted to `RecordRef` encoding
   3 are rejected: a normal3 frame is never a 2.0 transaction decision, and
   2.1 has no inherited transaction kinds to name it.
7. **SegmentOpen refs.** A 2.0 OPEN frame has no `RecordRef` of its own: its
   protection depends on the stream's mode, which the OPEN itself does not
   carry. 2.1 OPEN refs are EMERGENCY (2.1 streams are mode E only).
8. **Graph closure and caps.** `VerifyEmergencyGraph` requires every
   `RecordRef` and `ObjectRef` a frame names to resolve inside the input; a
   dangling ref is `ErrMissingDependency`, a same-stream forward or self ref
   `ErrGraphCycle`. The l.45 cap "4096 nodes/edges/objects" is applied as
   4096 vertices (frames plus objects) and 4096 edges (every `RecordRef` and
   `ObjectRef` named, counted while indexing), with 64 MiB of bytes before
   decoding and depth 128 after. Option rejected: relying on the byte cap
   alone to bound edges, which allows far more than 4096 references.
9. **E_COMMIT target.** The MUTATION an E_COMMIT names is in the same stream
   and carries the same header operation (l.198 "same history/operation").
10. **ACCEPT candidate in the graph.** No separate graph rule: the candidate
    is an edge, and resolving a NORMAL ref to an EMERGENCY target is already
    `ErrModeConfusion`.
11. **Gaps, to be tracked as follow-up tasks (EM06 or a successor):** the 2.1
    object envelope is not in the envelope codec (the graph reads a 2.1 object
    by patching the envelope minor); Artifact UUID versus typed-object
    matching; E_PROTECT sync rules; ORDINARY_RESULT commit/resolution graph
    rules; v1 per-type semantics are only partly ported to T.

## EM11 registry decisions

Implemented in `internal/emergency/registry` (registry state machine, memory
and `vfs` stores, frontier, coordination check, `recovery/loss.Emergency`
observer). Every decision below is **decided 2026-12-13 under the owner's
delegation; the owner may override.**

1. **Publish order.** Referenced objects, then the Control record (each an
   exclusive create, file sync and parent sync), then the signed
   RegistryFrontier object, the audit FRONTIER pointer and the host CURRENT
   pointer (temporary file, sync, rename, parent sync). Frontier ordinal
   equals control revision.
2. **Continuity.** Open verifies the frontier signature with the enrolled
   key, its registry/cluster/run/key, the control it publishes and one step
   of the frontier chain (previous ordinal, the control's predecessor, guard
   revision not lower). CURRENT equal to the frontier's control is current;
   CURRENT equal to that control's `previous` (or absent at ordinal 1) is the
   identical pending publish, completed only by an explicit Reconcile. Any
   other state, including a missing witness, a restored older CURRENT or
   audit, another key or registry UUID, is lost continuity and blocks that
   Registry for good. Open never writes; only Enroll creates a registry.
3. **Edges.** Same transition: one forward step INTENT..EMERGENCY_ACTIVE or
   EXIT_INTENT..EXIT_COMMITTED, or GATED (keeping every `normal_required`),
   with plan, approval, generation, designated node, scope and namespace
   unchanged. New transition: actions 1/2 from ENROLLED or EXIT_COMMITTED and
   7 from GATED to INTENT with a fresh generation; 3/4 keep EMERGENCY_ACTIVE;
   5 goes to EXIT_INTENT; 3-5 keep generation and designated node. Action 6
   has no edge of its own: resume continues its transition. The Plan must
   name the exact predecessor, the record's transition, generation, designated
   node and scope; the Approval must name the registry, cluster, transition,
   Plan and action, and pass the broker verifier (nil refuses, like D11).
4. **Namespace.** The first activation allocates serial 1; each loss
   (action 2) allocates the next serial, sets `deny_v1` and cites exactly one
   LossIdentity bound to the predecessor, Plan, Approval and new serial; all
   other edges keep serial and `deny_v1`. Serial never decreases, `deny_v1`
   never clears, serial 65 is exhaustion.
5. **Grants.** Grants and revocations are append-only across every edge,
   including exit. A new object binds the predecessor, Plan, Approval and
   generation; a role-1 grant names the current designated launch; a
   revocation names a granted launch at a higher session revision, once.
   At most one unrevoked grant per role. Admit appends exactly one role-2
   grant, revoke exactly one revocation, no other action a role-2 grant.
6. **`loss_hold` and mode.** Preview and every new-transition CAS read the
   coordination policy through `PolicyReader` (adapter over `coord.Reader`
   plus a `HoldReader`, since coord stores no `loss_hold` until W2; no hold
   source fails closed) and apply `PreviewObservation` plus the G5 mode rule.
   A 2.1 Plan observed linearizably applies only while the modification
   revision and digest are unchanged. INTENT -> EXCLUDING needs a read with
   no scope hold and, when linearizable, emergency mode; a 2.1 Plan observed
   linearizably also needs a modification revision above the observed one
   (the mirror CAS of this generation, not a superseded attempt's).
7. **Loss observer.** `recovery/loss.Emergency` reports the control
   revision and `Member` in every phase but ENROLLED and EXIT_COMMITTED, for
   every closure (the etcd emergency policy is cluster-wide). A pending or
   blocked registry is unreadable, so the loss step waits.
8. **Gaps.** The coord adapter hashes the policy's JSON form, not stored
   canonical bytes (W2). Approval signature, nonce and audit checks belong to
   the broker verifier (EM24). Loss of both witnesses together is not
   detectable locally (an authority-reconstruction incident, Emergency.md
   l.266-267). `CoordPolicy` produces only source-1 reads: without etcd
   quorum every plan refuses (ErrCoordination), so D9 source 2 (a
   serializable read of the survivor's own member) is reachable only through
   another `PolicyReader`. No `HoldReader` adapter over coord or
   `recovery/loss.MemRegistry` exists yet. The RC17 loss machine's sims still
   run on `MemEmergency`; `LossObserver` is tested directly.

## EM17 emergency retention decisions

Implemented in `internal/emergency/retain` (`admit.go`, `obligation.go`,
`archive.go`, `trim.go`, `diskloss.go`; sim E04 in `e04_sim_test.go`). It
implements the [Emergency.md retention, archive and stop-writes
policy](Emergency.md#retention-archive-and-stop-writes-policy) over the
EM02 `Budget`, the EM06 Archive (kind 11), Retrieval (kind 13) and
`Obligation`, and `internal/retention`'s v3 trim executor, which it uses
unchanged through its `Leaser` interface. Every decision below is
**decided 2026-12-13 under the owner's delegation; the owner may override.**

1. **Admission bound.** A mutation is admitted only when, on every closure
   volume, `used + held + charge <= stop_at`, where `charge` is the
   volume's worst-case completion forecast (redo + result + checkpoint +
   decision) plus, on the written volume, the mutation bytes. Reaching
   `stop_at` exactly is admitted; one byte more is refused with a
   `CapacityError` that wraps `ErrStopWrites` and reports the volume, the
   required total and `stop_at`. Admitted bytes are held until completion.
   Option rejected: charging only the written volume, which lets a
   decision or checkpoint on another closure volume overrun its reserve.
2. **Forecast completeness.** The request carries exactly one charge per
   closure volume. A missing, duplicate, foreign or overflowing charge is an
   underestimated completion cost: it refuses and gates the closure.
3. **Reserves.** The volume reserve above `stop_at` is used only by
   completion of accepted work and by recovery work, up to
   `stop_at + reserve`. `Budget.reserve_bytes` is the separate emergency
   control/exit reserve; workload admission never draws on it.
4. **No abort.** A ticket leaves only by completion. Completion may
   overrun its forecast into the reserve; any overrun gates the closure and
   reports the bytes. An overrun past `stop_at + reserve` is refused with
   `ErrReserveExhausted`, gates the closure and leaves the ticket
   outstanding, so an accepted COMMIT is never aborted to free space.
5. **Gates.** Threshold uncertainty, sync failure and underestimated cost
   gate the closure: new admission is refused with `ErrGated`, accepted
   work still completes, and only an explicit ungate after reconciliation
   reopens admission. Reads are outside the ledger.
6. **Retained charges.** Snapshot holds, failed resources, encrypted export
   staging and outer replication growth are recorded as facts, never
   refused or pruned; past `stop_at` they stop admission, past
   `stop_at + reserve` they also gate the closure. Bytes come back only
   from a verified trim.
7. **Obligations.** Every assigned replica keeps one Obligation whose
   histories name every closure volume ("all assigned members remain in
   Obligation"). Across generation and configuration changes a successor
   obligation set keeps every replica and history volume of its
   predecessor; a replica that is no longer assigned keeps its obligation.
   Only an archive-gated trim releases local history; a checkpoint of one
   participant or a memory receipt has no release path here.
8. **Archive verification.** A recovery set verifies only when: an
   archive profile is explicitly configured; the destination is
   independent, or on the same disk and separately budgeted (then it never
   counts for disk loss); Archive and Retrieval are of the plan, the
   admitted destination and binding, and the Archive's `verified` names the
   exact Retrieval bytes; `retrieved_bytes` and `retained_bytes` fit
   `Budget.archive_bytes`; every exact frame and payload file, hold and key
   of the Archive is in the Retrieval; every hold is active and every key
   available now; every retrieved file rereads to its exact length and
   SHA-256; the archive covers every closure volume; every offline or
   barred obligation is pinned by replica, its histories' volumes and
   2.1 source streams are archived, and the archive's anchor on each such
   stream is at most the replica's recorded `through + 1`; a `literal=1`
   obligation is covered only by an archive without checkpoint or
   replacement; and every required dependency is in the Archive. Any
   failure is `ErrArchive`.
9. **Trim gate.** A trim runs only after verification; it is capped at
   the verified 2.1 source cut of the target stream (a 2.0 archive has no
   per-stream cut and backs no v3 trim); every offline or barred replica
   must be pinned. The executor's lease is wrapped so the same archive is
   verified again once the lease is held, which serializes the check with
   closure transitions; a failure there drops the lease before the
   executor surveys or unlinks anything. No hook was added to
   `internal/retention`.
10. **Disk loss.** After survivor disk loss, only verified independent
    recovery sets of the closure that cover every closure volume are
    offered, and restoring one still needs an explicit recovery or loss
    plan (writes after its cut had one copy). Without one the closure stays
    unavailable.
11. **Gaps.** Byte forecasts come from the caller; no sizing model of redo,
    result, checkpoint or decision bytes exists yet. The kind-14 Retention
    object, the protected journal RETENTION frame and the emergency
    controller that would call the ledger are not wired (EW1). Retrieval of
    a real destination, and its independence, are the caller's adapter.
