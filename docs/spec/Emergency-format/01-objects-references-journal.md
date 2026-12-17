# Emergency-capable format 2.0, part 1 of 6: Primitives, references, journal 2.0 and bindings

> **What:** part 1 of 6 of
> [Emergency-capable format 2.0](../Emergency-format.md), lines 12-325 of the
> old single file, moved unchanged except rebased links (task v55). **When:**
> for primitives, tagged references, authority, journal 2.0 derivation and the
> exact comparison of retained bindings. **Sections:** Versions, primitives
> and bounded objects; Tagged references and authority; Journal 2.0: complete
> derivation and local proofs; Exact comparison of retained normal bindings
> and results. This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Versions, primitives and bounded objects

Select journal **2.0**, replication protocol **2.0**, emergency object **2.0**,
control **2.0**, and recovery manifest **2.0** as one mandatory capability,
`emergency-2` (numeric feature 1). Public and internal request canonical forms
also gain version 2. Existing v1.0 frames, all nine Journal-format goldens and
immutable creator identities remain byte-for-byte unchanged. A v2 reader has
separate strict v1 and v2 decoders; it never supplies v2 defaults to a v1 decoder.

All [Journal-format](../Journal-format.md#byte-conventions-and-limits) integer,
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
from [Journal-format](../Journal-format.md#shared-schemas), without modification.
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

