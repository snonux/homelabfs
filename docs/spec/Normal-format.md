# All-origin normal format 3.0

Status: representation foundation (`ez3`), 2026-10-31. This is **not** a
distributed filesystem, serving grant, upgrade controller, or implementation of
the [normal protocol](Replication-protocol.md). Normal publication remains
closed. Current transport sessions, local fixture configuration, backing apply,
and admin server remain at their existing versions and behavior.

Version 3.0 has its own magic and namespace. Journal/protocol/control/recovery
2.0 and `HFS2OBJ` remain reserved for the exact
[emergency format](Emergency-format.md). Nothing here reinterprets its records,
goldens, protection tags or loss namespaces. A normal3 reader rejects v1/E2
bytes; the existing v1 reader rejects normal3 bytes. No silent legacy lift,
mixed-version negotiation, in-place rewrite or downgrade exists. `rr3` owns
whole-unit upgrade activation and `rw3` owns emergency composition.
That composition is emergency format 2.1 ([EM01 addendum](Emergency-format.md#normal3-composition-emergency-format-21-em01-addendum)).

## Canonical field encoding

`internal/journal/record/normal_types.go` is the ordered field schema: declaration
order is byte order, including grouped fields from left to right. The following
rules fully define its byte encoding; no Go layout, reflection metadata, JSON or
host byte order occurs in journal bytes.

- Unsigned integers use their declared fixed width, big endian. Signed seconds
  use signed 64-bit two's complement. `Time` is seconds:i64 then nanos:u32,
  nanos below 1,000,000,000. UUIDs are nonzero raw 16 bytes. Hashes are raw 32
  bytes; an all-zero hash is a value, never an absence marker.
- Structs concatenate fields. Pointers use present:u8 (exactly 0 or 1), then the
  value when present. Booleans use u8 exactly 0 or 1.
- Arrays have count:u32 then elements; byte/string fields have length:u32 then
  exact bytes. Hard maxima and sorted-set rules are the `wire` annotations in
  that schema. Before allocation the existing bounded canonical codec checks
  enclosing bytes and a 64 MiB cumulative allocation budget. Complete frame
  bytes are limited to 8,388,608; payload/blob limits still apply independently.
- Sorted sets reject equal keys, even with equal contents. UUID sets sort raw
  UUID bytes. `NormalRef` keys are complete `OriginStream` then local sequence;
  the hash, creator and kind are values at that key, never extra duplicate keys.
  Volume/cut sets key by volume; coverage keys by stream then holder launch;
  graph nodes key by frame ref; result observations key by grant ref; frontiers
  key by stream; close/equivalent reports key by origin/missing launch.
- `RequestDocument`, `Intent`, `Mutation`, credentials, metadata, redo and
  operation arguments reuse their exact existing canonical field schemas and
  validation. A new normal grant requires the old `Mutation.Dependencies`
  scalar vector to be empty; its full normal refs carry dependencies instead.
  No v1 `Commit`, `Accept` or `Authority` rule is relaxed. The immutable internal
  document's intent must equal the grant mutation's intent, selected per-home
  metadata must equal redo, and numeric credentials must match authorizations.

This first grant schema deliberately admits only internal ordinary single-home
documents. Public transaction documents and foreign-home object inputs return
`Unsupported`; clearing the legacy scalar vector does not make transaction
evidence normal3-safe. No new2PC union or implicit legacy/E2 source lift exists.
All such operations remain unavailable through this foundation.
The typed transaction kinds of the
[SN20 addendum](#transaction-kinds-40-to-54-sn20-addendum) are a separate graph
and do not relax this grant rule.

## Envelope and creator identity

Every normal record has a 24-byte envelope, body and CRC32C:u32 over envelope
and body (Castagnoli, same checksum convention as v1):

| Offset | Bytes | Value |
| --- | ---: | --- |
| 0 | 8 | `HFSNREC` followed by NUL |
| 8 | 2 | Major 3 |
| 10 | 2 | Minor 0 |
| 12 | 2 | Closed record kind |
| 14 | 2 | Reserved zero |
| 16 | 4 | Complete length, including checksum |
| 20 | 4 | Body length; complete length = body length + 28 |
| 24 | body length | Creator prefix then typed payload |
| end-4 | 4 | CRC32C |

The exact 172-byte creator prefix is `OriginStream || sequence:u64 ||
operation:uuid || Creator:Launch || observed:Time`.
`OriginStream = cluster || volume || generation || configuration || epoch:u64 ||
origin || journal-incarnation`, all other fields UUIDs. `Launch = node ||
daemon-incarnation`. Sequence is positive, contiguous and nonwrapping; structural
frames consume it. The creator's node equals the stream origin. Journal lifetime
and daemon lifetime are distinct. Reopening a source preserves every old creator
byte; writing under a later daemon lifetime requires external reconciliation and
does not change old refs.

`NormalRef = OriginStream || sequence:u64 || Creator:Launch || kind:u16 ||
sha256:bytes[32]`. The hash covers the complete original frame, including CRC.
A historical transfer never replaces Creator with the forwarding daemon.

The closed record kinds are:

| Tag | Payload |
| ---: | --- |
| 1 | `OriginOpen` |
| 2 | `OriginSeal` |
| 3 | `NormalGrant` |
| 4 | `OriginChoice` |
| 5 | `MemoryAcceptance` |
| 6 | `SlotSelection` |
| 7 | `NormalResult` |
| 8 | `NormalBarrier` |
| 9 | `NormalFrontier` |
| 10 | `NormalRecovery` |
| 11 | `OriginFragment` |
| 12 | `OriginCloseReport` |
| 13 | `TransitionPromise` |

Unknown magic/version/kind, reserved fields, impossible lengths, invalid
identities, malformed sets and complete CRC failures stop decoding. A short
bounded frame is `Torn`, an observation requiring storage context; it is never
permission to truncate or infer absence.

Installed `NormalAuthority` has a separate object envelope with magic `HFSNOBJ`
plus NUL, version3.0 and object kind1, the same length/CRC layout, and its exact
canonical authority payload. The authority hash in a slot is SHA-256 of that
payload (excluding this object envelope). This definition avoids envelope and
certificate hash cycles.

### Kind registry (X01 addendum)

Status: reservation only, task X01, 2026-12-13. *Decided 2026-12-13 under the
owner's delegation; the owner may override.* The table above lists the 3.0
kinds; later addenda added more. This registry is the single list of every
`HFSNREC` record kind, used or reserved, so that parallel tasks allocate
without colliding:

| Tags | Status | Owner | Minor | Section |
| ---: | --- | --- | ---: | --- |
| 1–13 | in use | `ez3` (3.0 core) | 0 | table above |
| 14–15 | in use | R17 (`LifetimeReport`, `LifetimeSeal`) | 1 | `record/normal_lifetime*.go` |
| 16 | hole | RC01 reserved it; RC01 adds no promise kind | — | never reallocated |
| 17–18 | in use | RC02/RC12 (`ForwardedReport`, `TransitionManifest`) | 1 | [Transition kinds](#transition-kinds-17-and-18-rc02-addendum) |
| 19 | in use | RC04/RC17 (`LossRecovery`) | 2 | [Loss recovery](#loss-recovery-record-rc04-addendum) |
| 20–23 | reserved; 20–21 specified | `lz3` preferred-owner placement (SN14) | next free | [Placement kinds](#placement-kinds-20-23-sn14-addendum) |
| 24–26 | specified; payload codec in `internal/snapshot` (SN09), not yet in the HFSNREC union | `or3` snapshot barrier and restore (SN08 spec, SN09 codec) | next free, taken when the union registers them | [Backup policy](Backup-policy.md#normal3-records-kinds-2426) |
| 27 | reserved | `or3` snapshot barrier and restore | next free | — |
| 28–29 | reserved | `nr3` joint placement transition (EM20) | next free | — |

| 24–27 | reserved | `or3` snapshot barrier and restore (SN08) | next free | — |
| 28–29 | in use | `nr3` joint placement transition (EM20: `PlacementTransition`, `PlacementReadiness`) | 3 | [Placement transition kinds](#placement-transition-kinds-28-and-29-em20-addendum) |
| 30–31 | unassigned | — | — | — |
| 32–33 | in use | RC05/RC18 (`SourceRelease`, `ReplicaPolicy`) | 2 | [Release, anchor, policy](#release-anchor-policy-and-staging-rc05-addendum) |
| 34–39 | unassigned | — | — | — |
| 40–53 | in use | `8w3` cross-volume transactions (SN20; codec SN21) | 3 | [Transaction kinds](#transaction-kinds-40-to-54-sn20-addendum) |
| 54 | reserved | `8w3` anchor retirement (SN20), no layout yet | — | [Transaction kinds](#transaction-kinds-40-to-54-sn20-addendum) |
| 55 | reserved | `8w3` cross-volume transactions, spare | — | — |
| 56–65535 | unassigned | — | — | — |

Rules:

- An owner allocates only inside its own range. A task that needs more
  numbers extends this table in its own change with an unassigned range; it
  never takes a neighbour's range or a hole.
- A reserved or unassigned tag fails validation as an unknown kind until its
  owner defines it, as the RC04 numbering rule requires. `NormalRef.Kind`
  (today `enum=1:33`) widens when a kind above 33 lands; the codec's kind
  iteration keeps skipping holes.
- The minor is not fixed here: each owner takes the next free minor when its
  codec lands, and kinds landing in one release may share it.
- Emergency 2.0 keeps its own `HFS2OBJ` numbering and needs no range here.
  `HFSNCTL` control kinds (1–10 in use, 20–22 assigned by SN14 with 23 kept for
  `lz3`, 32–33 assigned) and `HFSNOBJ` object kinds
  (1–2 in use) are separate number spaces and are not reserved by this table.
- The legacy v1 transaction records of `internal/transactions` live in the
  v1.0 envelope; the 8w3 range here is a separate normal3 allocation.

**Retention categories on the wire.** `retention.Category` is a local
enumeration whose numbers differ from the E4 tags of
[Checkpoints](Checkpoints.md#e4-all-origin-retention-grant-categories) and
`CategoryFloor`. The explicit map is `internal/retention/category_map.go`:
each E4 tag 1–11 decodes to exactly one category and encodes back; the local
`Transfer` folds one way into `CATCHUP` and `PITR` into `BACKUP` (both named
in those floor sources); `Inventory` and `Window` qualify the stream and have
no tag; unknown tags and categories are refused. Code never casts one
numbering to the other.

## Order, origin durability and protection

Authority records complete admitted S separately from per-volume placement R,
immutable registry/recovery/closure identities, per-volume history, sequencer A,
owner-origin partner B and positive-fence lineage hashes. Every replica is
admitted; A and B are distinct admitted replicas. Any admitted O can use any
member volume, including O outside R. Static registry `CheckOrigin` checks this
eligibility without creating a serving grant or altering `CheckAssignment`.

An ordered slot is `authority-payload-hash || sequencer:Launch || serial:u64`.
It is not a journal offset. A `SelectedRef` binds that slot to its exact selection
certificate. Serial1 has no predecessor and an explicit baseline hash; a later
grant names the exact immediately preceding selected certificate under the same
authority and sequencer lifetime. A grant contains the full installed authority,
origin stream/launch, immutable document/credentials/redo, operation UUID,
selected commit output and explicit no-effect output, dependencies and prior
per-volume cuts. The creator of a grant is A, in A's origin stream for the same
volume history. M=A for O!=A, and M=B for O=A. Self counting and substituting B
for A on a remote-origin request are rejected.

O's `OriginFragment` stores the **complete original grant frame bytes**, including
payload, request and creator A. Its outer frame is O's own durable source frame.
Only a grant may be enclosed; nested fragments are rejected before recursive
decode. This composes the already canonical operation representation with
distributed origin fragments and a separate total order; it does not mandate
copying all historical payloads to every new origin.

`OriginChoice.Choice` is COMMIT=1 or DECLINE=2. Only COMMIT has its exact prepared
acceptance ref. The choice names its grant, slot and complete local fragment
refs. Missing choice, source, response or result never means DECLINE.
Acceptance phases are PREPARED=1, CHOICE=2, RESULT=3 and bind grant/slot/O/M and
target ref. Prepared acceptance asserts no durable choice; later phases bind
the exact durable O prefix through their target. This is assertion encoding,
not proof that bytes were synced or RAM still exists after an unknown crash.

Selection outcomes are COMMIT=1 and NO_EFFECT=2. The graph verifier requires the
matching original COMMIT/DECLINE choice, exact phase2 retention evidence and
predecessor. Selection lists affected volume IDs; the resulting cuts are the
new certificate ref, avoiding a self-hashing certificate. Result binds that
exact selection to O's stable output; commit and no-effect results must match
their distinct values fixed in the grant. Result observations distinguish
PENDING=1, INDETERMINATE=2 and TERMINAL=3; only terminal has a result ref. A
missing result beside an intact COMMIT remains unknown, never no effects.

## Sources, recovery and local storage seam

`SourceCoverage` binds actual durable-prefix stream/holder identities and exact
last-frame ref, separately from memory acceptance. `NormalFrontier` separates
received/durable source offsets, selected/visible/backing-installed/checkpoint
cuts, durable sources and retained acceptances. Unknown cuts are explicit
absences. Numeric origin maxima never stand in for global selected history.

Recovery objects retain complete authority S, issued-grant frontier, exact
selected certificate, source coverage, dependency DAG, unresolved grants,
result observations, origin close reports and named verified equivalents.
Close-report states distinguish UNKNOWN=1, SEALED_EMPTY=2 and COMPLETE=3, with
issuer launch, transition/predecessor promise, complete issued frontier,
unresolved slots, received/durable/selected/retained state, continuity/lost RAM,
and source/pin obligations. Equivalent evidence identifies the missing exact
report/lifetime, positive exclusion, complete issued frontier and replacement
sources/obligations. These are evidence fields, not installed recovery decisions.

`VerifyNormalGraph` requires actual creator bytes at every listed graph ref,
rejects absent/cyclic graph edges and omitted typed dependencies, and checks
grant/choice/recipient/selection/result identity relationships. Passing it proves
only bounded byte-graph consistency. It does not establish sync, retention,
complete admitted-node reports, transition-promise monotonicity against external
history, positive exclusion, publication, checkpoint coverage or safe GC.
Recovery/source-pin/checkpoint integration remains gated downstream.

**Promise graph rules (RC01, not yet implemented).** It does not yet check
any promise relation inside the graph either. RC07 adds the rules G-P1 to G-P5
of the [RC01 addendum](Takeover.md#graph-rule-for-promise-monotonicity-p4):
one transition per `NormalRecovery` with one promise per listed predecessor
authority (all sharing transition and counters), every predecessor closed,
successor epochs equal to the common promise epoch and above each
predecessor's, one recovery generation per graph, strict order between
promises of one counter lineage (shared volume or recovery chain), and
chained recoveries rising. These cover only promises inside the supplied
graph. Monotonicity against external history
stays with the participant's control-root store of promise and etcd-derived
counter floors (P1–P3), which is not a normal record: RC01 adds no record
kind for promises.
Decided 2026-12-12 under the owner's delegation; the owner may override.

The exact successor2PC phase/grant/source schemas follow the `hz3` transaction
contract in `8w3` transaction API/shared-home/closure integration, including its
transaction-specific checkpoint/GC extensions. Their byte layouts are the
[SN20 addendum](#transaction-kinds-40-to-54-sn20-addendum). General retention/checkpoint/
resync and source-release lifecycle belong to `8r3`; snapshot/barrier/restore
belongs to `or3`, and canary backup to `nv3`. `rw3` must retain exact emergency
protection/loss namespaces when composing sources, and `rr3` must define explicit
legacy-reader/whole-unit upgrade and source import gates. These tasks may require
additional versioned records rather than casting an existing ref or silently
extending one of the closed3.0 kinds. `4r3` supplies ordinary protocol dispatch,
sync/retention assertions and publication integration; none is active here.

The bounded `segment.OriginSource` seam uses exclusive immutable files at
`origin-v3/<cluster>/<volume>/<generation>/<configuration>/e<epoch20>/
<origin>/<journal-incarnation>/s<sequence20>.hfsn`. It starts at 1 (or at its
[anchor](#release-anchor-policy-and-staging-rc05-addendum) once a prefix was
released, RC05; implemented by RC18), checks exact
contiguity and creator bytes, syncs each file and its parent before successful
append, and on restart verifies the entire bounded prefix and resyncs seals
and the open instance (details below). Identical
delivery is idempotent; changed bytes at one key fail. Frames are grouped into
instances. Per-instance limits default and cap at 4096 frames/64 MiB. The
single-instance opener never rolls over. The rolling opener seals a full
nonempty instance before the next frame rolls into a new instance, up to a
default and hard maximum of 1024 instances. A seal is a storage-level manifest
`x<index20>.seal` in the same directory, not a normal record, and it takes no
source sequence. Its exact 80 big-endian bytes are `HFSNSEAL`, version:u32=1,
reserved:u32=0, then index, first, last and bytes as u64, then the SHA-256 of
the instance's concatenated exact frame bytes. The seal file and
its parent are synced before the rolled frame is written. On restart, every
frame of every instance is re-read and its identity re-checked. Every seal is
recomputed from the frame bytes and must match exactly. Seals must be
contiguous from index 0 and frames from sequence 1, and any other filename
fails closed. RC05 replaces this with the anchored-suffix rule: without an
anchor file the rule is unchanged; with one, contiguity starts at the anchor's
instance and sequence (implemented by RC18, task oz4). Sealed-instance frames are not resynced, because their seal
was written only after they were synced; seals and open-instance frames are
resynced. A forward cursor streams the exact original frames across instances
within the verified prefix. It starts at sequence 1 (the anchor's first sequence once anchored) or resumes
after an exact `NormalRef` (stream, sequence and hash), and returns end-of-stream when it has
caught up. It never advances any delivery, durability or retention frontier.
Private synced parents and exclusive external access are preconditions. A
failed or partial frame or seal write is preserved, poisons that writer, and
blocks reopen. No automatic repair, deletion, retention, GC (owned by `8r3`)
or production path is implemented. Existing v1 segment files and readers
remain untouched.

### Gap: no cut-bounded graph verification (task qy4, R04)

Normal3 has no way to verify one slot's graph against an already verified
selected cut. `VerifyNormalGraph` requires every `SelectedRef` in any frame
to resolve to a `SlotSelection` inside the graph, and each selection to bring
its grant, choice and acceptance, so after serial 1 the graph closes over the
whole selection chain. Its cost grows with history, every frame must stay
retained, and the 4096-node recovery bound is reached after a few hundred
slots. The pre-zq3 evidence verifier (`internal/replication/verify`) therefore
runs `VerifyNormalGraph` only for serial 1. For later slots it checks the
one-slot sub-graph itself, resolves one hop of grant and acceptance
dependencies, requires grant dependencies to be pinned by the stage, and
trusts the predecessor cut supplied by the logical view. That trust is a
caller invariant, not a format proof. A format-level answer (for example a
trusted-boundary form of `VerifyNormalGraph`, or a checkpoint record that
recovery can verify) is open for the recovery and wiring tasks (R10, R19).

### Loss recovery record (RC04 addendum)

Status: specification, task `gz4` (RC04), 2026-12-12. **Implemented** by RC17
(`yz4`, `record/normal_loss*.go`): kind 19 in minor 2, with
`VerifyNormalLoss` and `VerifyLossLineage` for the graph rules
([RC17 decisions](Takeover.md#rc17-implementation-decisions)).
*Decided 2026-12-12 under the owner's delegation; the owner may override.*
Semantics, command and step list are in
[Takeover](Takeover.md#full-cluster-restart-evidence-report-and-accept-loss-rc04-gr3).
The v1 `LossRecovery` stays a v1 record; a normal3 reader keeps rejecting it.
This adds a normal `HFSNREC` kind for RC17 (`normal_loss*.go`). Kind 19 is the
number the recovery split reserved (16–18 for RC01/RC02; RC05's kinds were
first planned as 20–22 and landed as 32/33 with RC18).
It is a new minor (provisionally 3.2, shared with whatever kinds land in the
same release); `NormalRef.Kind` widens to cover it. If 16–18 are still
undefined when RC17 lands, they stay holes rather than the number changing:
`NormalRef.Kind` covers 19 (RC18 already made it `enum=1:33`), the kind
table and the codec's kind iteration skip reserved numbers, and a reserved kind fails
validation as unknown until the task that owns it defines it. Existing 3.0/3.1 bytes and
goldens do not change, and a 3.1-only reader rejects it.

Helper types (declaration order is byte order):

- `NormalNamespace = Registry:uuid || Generation:uuid || Serial:u64 min=1`.
  Equality is over all three fields; `Generation` is the loss's fresh
  recovery generation, so a reissued serial never repeats a namespace.
- `NormalRequestID = Tag:u8 enum=1:2 || body`; tag 1 body is the existing
  `RequestID`; tag 2 body is `Cluster:uuid || Namespace:NormalNamespace ||
  ID:RequestID`. Grants keep the 3.0 `RequestDocument` until the serving-path
  request-document version (W2) adopts this type.
- `LossSuffix = Stream:OriginStream || After:u64`. Every frame of `Stream`
  with sequence above `After` is excluded from the new lineage.
- `PreservedCopy = Holder:Launch || Stream:OriginStream || Through:u64 ||
  Last:*NormalRef || Manifest:Hash`. `Manifest` is the SHA-256 of the
  preserved tree's file-hash manifest.

| Kind | Fields (declaration order is byte order) | Validation (`validateNormal`) |
| ---: | --- | --- |
| 19 `NormalLossRecovery` | `Transition, Closure, NewGeneration uuid`; `Predecessors []Hash` (authority hashes; min 1, max 4096, sort); `Cuts []NormalCut` (min 1, max 64, sort); `Baselines []Hash` (closure checkpoint digests; max 64, sort); `Excluded []LossSuffix` (max 4096, sort); `Uncertain []NormalRef` (known uncertain grants, not exhaustive; max 4096, sort); `UnknownOutcomes u8 enum=1:1`; `Namespace NormalNamespace` (the newly allocated identity namespace); `Preserved []PreservedCopy` (min 1, max 4096, sort); `Exclusions []Hash` (exclusion attestations; min 1, max 4096, sort); `Evidence, Plan, Approval, Reservation Hash` | Record `Stream.Generation == NewGeneration`; the record directly follows the stream's first `OriginOpen` (kind 1, `NormalOpen`); `Namespace.Generation == NewGeneration`; `Cuts` volumes unique; every `Excluded`, `Uncertain` and `Preserved` stream has `Generation != NewGeneration`; `Uncertain` refs are grant kind; `Last` present iff `Through > 0`, then naming `Stream` at `Through`. |

Graph rules (`VerifyNormalGraph`), with the new and every predecessor
`NormalAuthority` as **explicit inputs** (the same pattern as `LifetimeSeal`):
the creator equals the new authority's `Sequencer`; its `RecoveryGeneration ==
NewGeneration`, every one of its `NormalVolume.Generation` values equals
`NewGeneration` (so the per-volume stream generation and the closure's
recovery generation agree), and `Closure == Closure`; every `Predecessors` hash matches an
input whose `RecoveryGeneration != NewGeneration`; every cut's
`Selected.Slot.Authority` is in `Predecessors`. In any graph of the new
lineage, a frame inside an `Excluded` suffix is refused, which is how normal
rejoin and catch-up cannot import it. Encoding never proves the approval,
exclusion or preservation; those are verified by the RC17 machine.

## Transport and observation seams

`HFSNCAP` plus NUL, then journal/protocol/control/recovery:u16 each exactly 3,
then features:u64 forms the exact 24-byte normal capability descriptor. Two
`features` values exist: 1 (normal records only, the representation descriptor
of the ez3 helpers) and 3 (normal records plus normal control, required by a
runtime Endpoint; [control bodies](#control-bodies-r01-addendum)). Any missing
or unknown version, and any other `features` value, fails. This is an
indivisible upgrade binding; only a runtime normal Endpoint (`transport.Config.Normal`,
off by default, task 135) advertises and negotiates it, with features 3
([Transport](Transport.md#runtime-normal-sessions-task-135)). The transport codec helpers accept 1 or 3 for the `HFSNREC`
typed-frame seam below; tag 22 and the runtime HELLO require 3
([Transport](Transport.md#normal-control-carriage-r01-addendum)).

The opt-in normal transport representation uses the existing144-byte envelope
field layout with protocol3.0 and exact normal creator bytes as its body.
DATA uses live/bulk classes; ACCEPTED/PROGRESS/STATUS_REPLY use control. These
four are the only tags that carry `HFSNREC` bodies. The same 3.0 envelope also
carries tag 22 CONTROL with `HFSNCTL` bodies and the runtime HELLO/HELLO_OK
([Transport](Transport.md#normal-control-carriage-r01-addendum)); every other
tag is rejected. Its source/source-incarnation remain
the authenticated forwarder identities; original creator refs stay in the body.
Actual socket authentication, current-incarnation/authority checks, ordered
protocol dispatch and full graph retention remain mandatory runtime gates.

The separate representation-only admin observation has the exact canonical
JSON fields `version:3`, `normal_publication:false`, `frontier:<base64 complete
normal frontier record>` in that order. It has the existing16KiB admin bound and
rejects duplicates, aliases, nulls, unknown keys, trailing values and alternate
noncanonical spellings. It is not emitted by the current admin1.0 server.

## Control bodies (R01 addendum)

Status: specified by task `ny4`/R01 on 2026-12-12. Representation codec
implemented by task `oy4`/R02 (`EncodeControl`/`DecodeControl` in
`internal/journal/record`); no runtime sends or acts on these bodies.
Decided 2026-12-12 under the owner's delegation; the owner may override. The
reasons and the phase mapping are in
[Replication protocol](Replication-protocol.md#message-schema-addendum-r01-gaps-g-01-and-g-13).
This section adds a separate namespace. It changes no `HFSNREC` kind, no
`HFSNOBJ` object, no golden and no v1/E2 byte.

A control body uses the `HFSNREC` envelope layout (24-byte envelope, body,
CRC32C) with magic `HFSNCTL` plus NUL, major 3, minor 0, and a closed control
kind. It has **no creator prefix**: it occupies no stream position, is never
appended to an `OriginSource`, is never named by a `NormalRef`, and never
satisfies a selection, recovery, retention or GC condition. The field encoding
rules above apply unchanged. A normal3 record reader rejects `HFSNCTL` bytes,
and the reverse holds too.

Transport tag 22 CONTROL carries these bodies only when the negotiated
capability has feature bit 1 (see [Transport](Transport.md#normal-control-carriage-r01-addendum)).
The four-tag typed-frame seam above is unchanged for `HFSNREC` bodies.

Every body starts with `ControlHeader = Authority:Hash || Closure:uuid ||
Sender:Launch || Receiver:Launch || Session:uuid`. Authority is
`NormalAuthorityHash` of the installed authority, and Closure equals its closure.
Sender, Receiver and Session must equal the authenticated transport source,
destination and session; any mismatch fails before dispatch.

| Kind | Body after `ControlHeader` (declaration order is byte order) |
| ---: | --- |
| 1 `SessionManifest` | `Capability bytes[24]` (exact negotiated `HFSNCAP`); `Roles u8` (bitset ORIGIN=1, SEQUENCER=2, MEMORY=4, FORWARDER=8, READER=16; nonzero, other bits zero); `Selected, Visible *SelectedRef`; `Sources []SourceCoverage` (max 4096, sort); `Unresolved []NormalRef` (grants without a selected result); `Retained []NormalRef` (acceptances held for the peer); `Missing []NormalRef` (all max 4096, sort); `CreditMessages u32 max=1024`; `CreditBytes u64 max=67108864`; `CreditOperations u32 max=1024` |
| 2 `SessionReady` | `Local Hash` (SHA-256 of the sender's complete manifest frame); `Peer Hash` (SHA-256 of the exact peer manifest frame it verified). Valid only when the sender's own `Missing` was empty and the peer offered at least 1 message, 1 operation and 8,388,608 bytes |
| 3 `Request` | `Operation uuid`; `Origin OriginStream` (O's stream for the target history); `Document RequestDocument`; `Credentials Credentials`. Only document classes that a grant admits are accepted (internal ordinary single-home today); others get `UNSUPPORTED`. `Internal.Intent.SelectedMetadata` must be empty: A selects it. The grant's `Document` must equal the request in every other field, and O checks this before staging |
| 4 `RequestReply` | `Operation uuid`; `State u8 enum=1:7` (QUEUED=1, DENIED=2, BOUND=3, ID_CONFLICT=4, RETIRED_ID=5, BUSY=6, UNSUPPORTED=7); `Code u16 max=15` (nonzero only for DENIED); `Grant *NormalRef` and `Observation *ResultObservation` (both present exactly for BOUND); `Result *GrantResult` (only for BOUND with a terminal, published result) |
| 5 `Cancel` | `Operation uuid` |
| 6 `CancelReply` | `Operation uuid`; `State u8 enum=1:3` (WITHDRAWN=1, GRANTED=2, UNKNOWN=3); `Grant *NormalRef` (present exactly for GRANTED) |
| 7 `Durable` | `Stream OriginStream`; `Through u64 min=1`; `Last NormalRef` (exact ref at `Through`). Sent only after the sync completes; nondecreasing per stream and session |
| 8 `Published` | `Grant NormalRef`; `Selected SelectedRef`; `Result NormalRef` (the result that M retained at RESULT_ACCEPT); `Visible SelectedRef` (no older than `Selected`); `Generation u64 min=1` |
| 9 `ReadRequest` | `Read uuid` (fresh per observation, not a correlation ID); `Volume, View uuid`; `Credentials Credentials`; `Kind u16 enum=1:6` (LOOKUP, GETATTR, READDIR, READ, ACCESS, READLINK); `Object ObjectID`; `Name *string` (`name` rule, LOOKUP only); `Offset u64`; `Length u32 max=1048576`; `Cookie u64`; `Mask u8 max=7`; `AtLeast *SelectedRef` |
| 10 `ReadReply` | `Read uuid`; `Cut SelectedRef`; `Generation u64 min=1`; `Code u16 max=15`; `Object *ObjectID`; `Attr *Metadata`; `Entries []ReadEntry` (max 1024, sorted by `Cookie`; `ReadEntry = Name string name, Object ObjectID, EntryRevision u64 min=1, Cookie u64`); `Data bytes max=1048576`; `EOF bool` |
| 11 `FormationVote` | `Formation uuid` (valid); `Manifest Hash` (SHA-256 of the formation manifest's JSON, nonzero); `Phase u8 min=1 max=2` (PREPARED=1: a member other than A to A; COMMITTED=2: A to a member). Added by task z45 (W1); its origin is the header's `Sender`, which the transport binds to the authenticated session; it names no member ([Replication protocol](Replication-protocol.md#authenticated-formation-w1-z45)) |

The per-kind field rules:

- A field that a kind does not use must be zero or absent.
- `Durable` is O's assertion and binds `MemoryAcceptance.DurableThrough`. Like
  an acceptance, it is not proof that the sync happened or that bytes still
  exist after an unknown crash.
- `NormalFrontier` progress reports stay observations; they never stand in for
  `Durable`.

**Encoding details fixed by R02** (narrowest canonical choice where the table
left one open; decided 2026-12-12 under the owner's delegation, the owner may
override). The header is 128 bytes and the kind tags are 1–10 in table order (z45 added
tag 11 `FormationVote` after them; tags 1–10 and their bytes are unchanged).

- `ControlHeader`: `Sender.Node` differs from `Receiver.Node`.
- `SessionManifest`: `Capability` is exactly the runtime descriptor (`features`
  = 3), never the representation descriptor. `Visible` is no newer than
  `Selected` (the `NormalFrontier` cut rule). `Unresolved` holds only grant refs
  and `Retained` only acceptance refs. Ref sets sort by (stream, sequence).
- `SessionReady`: `Local` differs from `Peer`. `CheckSessionReady(ready, local,
  peer)` checks the "valid only when" rule against the exact manifest frames:
  both hashes, the same authority, closure and session in opposite directions,
  the sender's empty `Missing` and the peer's minimum credit offer.
- `Request`: `Origin.Origin` equals `Sender.Node`. The document is walked with
  every field rule and the argument-only intent rules (the creation home of
  CREATE, MKDIR and SYMLINK). `Internal.Intent.SelectedMetadata` must be empty,
  so the rules that check a selected afterimage do not apply. A class 1 document still
  encodes, so that A can answer `UNSUPPORTED`.
- `RequestReply`: `Code` is nonzero exactly for DENIED. `Grant` and
  `Observation` are present exactly for BOUND, `Grant` is a grant ref and
  `Observation.Grant` equals it. `Result` requires a terminal (state 3)
  observation.
- `CancelReply`: `Grant` is a grant ref.
- `Durable`: `Last.Stream` equals `Stream`, `Last.Sequence` equals `Through`,
  `Last.Creator.Node` equals `Stream.Origin` (as for every `NormalRef`), and
  `Stream.Origin` equals `Sender.Node`.
- `Published`: `Grant` is a grant ref and `Result` a result ref. `Visible` is
  the same authority and sequencer as `Selected` at an equal or later serial.
  `Selected.Slot.Sequencer` and `Grant.Creator` equal `Sender`,
  `Selected.Slot.Authority` equals the header `Authority`, and
  `Result.Stream.Origin` equals `Receiver.Node`.
- `ReadRequest` uses per kind: LOOKUP `Name`; READDIR `Cookie`; READ `Offset`
  and a nonzero `Length`; ACCESS `Mask`; GETATTR and READLINK none. Every other
  of these fields is zero or absent.
- `ReadReply`: a nonzero `Code` leaves `Object`, `Attr`, `Entries`, `Data` and
  `EOF` empty. `Entries` cookies strictly increase. The reply carries no read
  kind, so `CheckReadReply(request, reply)` checks the rest against the exact
  request: the same `Read`, opposite headers, `Cut` no older than `AtLeast`, and
  on success LOOKUP `Object`+`Attr`; GETATTR `Attr`; READDIR `Entries`/`EOF`
  with every cookie after the request cookie; READ `Data` no longer than
  `Length` and `EOF`; ACCESS nothing; READLINK nonempty `Data`.

These checks are representation only. They prove no installed authority, no
authenticated session, no READY state and no sync.

`internal/journal/record/testdata/normal3_control_durable.hex` is an
independent 446-byte `Durable` literal built with Python `struct.pack` and a
bitwise CRC32C, without the Go codec. SHA-256 is
`38340798280955b502a04ac1306f52dddcba3c03ebb24819cfaded118bafc672`. It uses
the `normal3_open` stream, authority bytes `a1`, closure 11, sender (5,8),
receiver (9,10), session 12, `Through` 3 and a kind 4 `Last` with hash bytes
`f1`:

```python
import struct
u = lambda n: bytes([n]) * 16
stream = u(1)+u(2)+u(3)+u(4)+struct.pack('>Q',7)+u(5)+u(6)
header = bytes([0xa1])*32 + u(11) + u(5)+u(8) + u(9)+u(10) + u(12)
last = stream+struct.pack('>Q',3)+u(5)+u(8)+struct.pack('>H',4)+bytes([0xf1])*32
body = header+stream+struct.pack('>Q',3)+last
frame = struct.pack('>8sHHHHII',b'HFSNCTL\0',3,0,7,0,28+len(body),len(body))+body
# then the same bitwise CRC32C loop as the normal3_open generator
```

**Grant durability (G-13).** As decided in the protocol addendum, A builds and
installs the grant frame in RAM before sending it, and appends it to its own
source asynchronously. O's synced `OriginFragment` is the first durable copy. A's
source tail is never an issued-grant frontier.

## Independent literal vector

`internal/journal/record/testdata/normal3_open.hex` is a225-byte literal produced
independently with Python `struct.pack` and a bitwise CRC32C, without calling the
Go codec. SHA-256 is
`fda4d0f976044fa244467057cd6f40b1cb2bdf4607ebb8a7c77374a46b01777d`.
It uses UUID byte repetitions1..9: cluster1, volume2, generation3,
configuration4, origin5, journal6, operation7, creator incarnation8 and segment9;
epoch7, sequence1, observed time(-1,123456789), absent predecessor and maximum1024.
Its generator is the following pure byte construction:

```python
import struct
u = lambda n: bytes([n]) * 16
stream = u(1)+u(2)+u(3)+u(4)+struct.pack('>Q',7)+u(5)+u(6)
creator = stream+struct.pack('>Q',1)+u(7)+u(5)+u(8)+struct.pack('>qI',-1,123456789)
body = creator+u(9)+b'\0'+struct.pack('>Q',1024)
frame = struct.pack('>8sHHHHII',b'HFSNREC\0',3,0,1,0,28+len(body),len(body))+body
crc = 0xffffffff
for byte in frame:
    crc ^= byte
    for bit in range(8):
        crc = (crc >> 1) ^ (0x82f63b78 if crc & 1 else 0)
frame += struct.pack('>I',crc ^ 0xffffffff)
print(frame.hex())
```

## Async delivery: replica copies and receiver checkpoints (R12)

Status: spec addendum, task `yy4` (R12), 2026-12-12; not implemented. The
choices and their alternatives are in the
[protocol addendum](Replication-protocol.md#async-delivery-obligations-r12-addendum)
(D3, D4, D7), each **decided 2026-12-12 under the owner's delegation; the owner may
override.** No record kind, field or golden byte changes here.

**Replica copies.** A receiver r stores byte-exact copies of foreign origin
streams of volume v under a separate root in its journal dataset:
`replica-v3/<cluster>/<volume>/<generation>/<configuration>/e<epoch20>/
<origin>/<journal-incarnation>/s<sequence20>.hfsn`. The path suffix is the
original stream identity; `<origin>` is the creator, never r. Each copy follows
the `segment.OriginSource` file rules above: exclusive immutable frame files,
contiguity from sequence 1 or from the copy's anchor (RC05), the creator check (creator node equals the stream
origin), frame file and parent directory synced before ingest succeeds,
identical re-delivery a no-op, changed bytes at one key a failure that
preserves both byte sets, and a partial ingest that blocks that copy only.
Repairing a blocked copy belongs to R17/R18, not to automatic deletion. A copy
is never opened as r's own origin writer, r never writes a frame it created
under `replica-v3/`, and no file moves between the two trees. Copies are meant
to use whatever rollover R13 defines for origin sources; this sentence must be
cross-checked when R13 merges. Until then a copy at
the cap stops ingest for that stream (reported as lag) and never skips a frame.
A verified copy is source coverage held by r: `SourceCoverage` with `Holder` set
to r's launch.

**Receiver durable checkpoint.** The checkpoint for foreign stream s at r is a
top-level `NormalFrontier` (kind 9) frame in r's own origin stream for v. r opens
that stream with `OriginOpen` before its first checkpoint, even if it never
originates. The frame must satisfy:

- `Stream` is s. `Durable` is t, the length of r's verified contiguous copy of s.
  `Received >= Durable` is a RAM observation only and asserts nothing durable.
- `Sources` is exactly one `SourceCoverage{Stream: s, Holder: <this frame's
  creator launch>, Through: t, Last: <ref of s's frame t>, Dependencies: empty}`
  when t >= 1, and empty when t = 0 (r holds nothing yet, which still lets r ask
  for sequence 1). The copy is a plain prefix, so the coverage names no
  dependencies; dependency closure is checked when r installs, not here.
- `Selected` is the highest selected slot r could install from its verified
  copies; `Installed` and `Checkpoint` are r's backing-installed and backing-
  durable cuts; `Visible` is absent because a replica publishes nothing; an
  absent cut is unknown. `Acceptances` is empty: a checkpoint asserts no memory
  retention.
- The codec's `cutBefore` requires `Installed` and `Selected` (and `Checkpoint`
  and `Installed`) to share authority hash and sequencer, with the earlier serial
  not above the later one. When they differ, for example after a sequencer or
  authority change while r's install still lags in the old history, `Selected`
  wins: r writes `Installed` and `Checkpoint` absent until they reach the new
  history, and reports them in the lag vector instead. When `Selected` is absent,
  `Installed` and `Checkpoint` are absent too.
- It is written only after s's frames through t and their parent directory are
  synced, and it is synced itself before its bytes are sent as PROGRESS.
- Under one holder launch, successive checkpoints for s never decrease `Durable`.
  Lost copy bytes end that launch's assertions for s; coverage resumes only
  under a new launch after re-verification.

Every top-level `NormalFrontier` (kind 9) frame in an origin stream is a
checkpoint (the single definition, D7). Every one, the valid `Durable=0` form
included, counts for the owed-tail and budget rules. One that breaks the rules
above is still counted but is invalid: r must not write it and R15 rejects it as
coverage evidence. A `NormalFrontier` inside an
`OriginCloseReport`, or in the admin observation, stays an observation. The
existing codec checks (`source.Stream == Stream`, `Durable <= Received`,
`Through == Last.Sequence`) already hold for this use. `VerifyNormalGraph` does
not check checkpoints: R15 adds the semantic check (s belongs to v's history
under the installed authority, the holder is the creator, `Last` equals the
bytes in r's copy, and `Durable` is monotone per launch). Checkpoint frames are
frames of r's stream but are never owed on their own: only the prefix through the
stream's last frame of another kind is owed, so a checkpoint is delivered only
when a later owed frame follows it (D7). Checkpoints never count as operation
fragments. r writes a checkpoint only when its copy of s has advanced over a
frame that is not a checkpoint, plus one `Durable=0` checkpoint and one re-
assertion per launch. A pending checkpoint is written by the end of the next
interval unless blocked. In each instance of r's own stream, checkpoints use at
most X = 512 frames and Y = 8 MiB, one eighth of the 4096-frame / 64 MiB cap. A
checkpoint over that budget is refused (lag cause CHECKPOINT_BLOCKED) until a
new own-stream instance exists (R13 rollover); `8r3` release reclaims only
closed segments and does not lower an open instance's checkpoint count. So in every instance
frames other than checkpoints can always use at least 3584 frames and 56 MiB,
and are refused only at the hard cap.

## Release, anchor, policy and staging (RC05 addendum)

Status: spec addendum, task `hz4` (RC05), 2026-12-12. Kinds 32/33 and the
anchor file are implemented by RC18 (task `oz4`, `record/normal_retention*.go`,
`segment/origin_source_anchor.go`); the closure checkpoint object is
implemented by RC22. RC21 implements the staging bodies as Go values
(`receiver.StageRequest`/`StageChunk`); their `HFSNCTL` codec is not
implemented. The
reasons and the protocol are in
[Checkpoints](Checkpoints.md#release-anchored-suffix-resync-and-closure-layout-rc05-addendum)
(E1–E6). Each choice is **decided 2026-12-12 under the owner's delegation; the
owner may override.** Existing 3.0/3.1 kinds, bytes and goldens are unchanged.

**Numbering.** The two record kinds below are added as `HFSNREC` kinds in the
next free minor when RC18 lands (minor 2 unless another task claimed it).
RC18 took minor 2 and kept tags 32 and 33; another kind landing in the same
release (for example RC04's kind 19) may share minor 2. `NormalRef.Kind` is
`enum=1:33` and validation rejects the undefined holes 16..31 as unknown
kinds, as the RC04 numbering rule requires. Tags
32 and 33, control kinds 32 and 33, and object kind 2 are provisional and chosen
clear of the tags that parallel RC tasks assign from 16 up; if one is taken
first, RC18/RC22 take the next free number. `NormalRef.Kind` widens to cover the
new record kinds. A reader that predates the minor rejects the frames, as the
strict version rules require.

`CategoryFloor = Category:u16 enum=1:11 || State:u8 enum=1:3 || Floor:u64`, with
State NONE=1, FLOOR=2, UNKNOWN=3 and Floor nonzero exactly for FLOOR. Category
tags are the E4 table. `StreamStart = Stream:OriginStream || Start:u64 min=1`.

| Kind | Fields (declaration order is byte order) | Validation |
| ---: | --- | --- |
| 32 `SourceRelease` | `Authority Hash`; `Stream OriginStream` (released stream: the creator's own or a copy it holds); `Through u64 min=1`; `Last NormalRef` (exact ref at `Through`); `Index u64` (instance whose seal ends at `Through`); `Seal Hash` (SHA-256 of that 80-byte seal file); `Checkpoint Hash` (closure checkpoint digest); `Lease uuid`; `Floors []CategoryFloor` (exactly 11, sort by category) | `Stream.Volume` equals the record stream's volume; `Last.Stream == Stream`, `Last.Sequence == Through`; every Floor is NONE or FLOOR with `Floor > Through`, none UNKNOWN; if `Stream` is the record's own stream, record sequence `> Through` |
| 33 `ReplicaPolicy` | `Authority Hash`; `Volume uuid`; `Replica uuid` (node); `Serial u64 min=1`; `Previous *NormalRef`; `Policy u8 enum=1:2` (INCREMENTAL=1, BASELINE_REQUIRED=2); `Reason u8 enum=1:5` (OPERATOR=1, CAPACITY_POLICY=2, ADDED_REPLICA=3, RESYNC_COMPLETE=4, REASSERT=5); `Approval Hash`; `Checkpoint *Hash`; `Suffix []StreamStart` (max 4096, sort by stream) | Record stream origin is the authority's sequencer and its volume equals `Volume`; `Previous` absent iff `Serial == 1` and then `Reason != REASSERT`; REASSERT keeps `Serial` and every policy field of `Previous`, otherwise `Serial` is the previous serial + 1 (checked by RC18's chain verifier, not the codec); `Checkpoint` present and `Suffix` nonempty exactly for BASELINE_REQUIRED; `Previous` is a policy ref |

RC18 clarifications (decided 2026-12-12 under the owner's delegation; the owner
may override): `Previous` is absent exactly when `Serial == 1` and `Reason !=
REASSERT`, so a REASSERT of a serial-1 policy keeps serial 1 and names its
predecessor. REASSERT's "every policy field" is `Policy`, `Approval`,
`Checkpoint` and `Suffix`. The codec sees only the authority hash, so "record
stream origin is the authority's sequencer" is checked by the chain verifier
(`record.VerifyReplicaPolicyChain`), which takes the complete chain oldest
first and a map from authority hash to sequencer launch, and requires each
frame's creator to be the sequencer of the authority it names. In
`VerifyNormalGraph` `SourceRelease.Last` stays an ordinary typed dependency
(fail closed: a graph holding a release must carry the released frame); RC20/RC22
may relax this for released frames.

**Anchor file.** `a<index20>.anchor` in an `origin-v3/` or `replica-v3/` stream
directory, exactly 346 bytes, big endian: `HFSNANCH`, version:u32=1,
reserved:u32=0, index:u64 (first retained instance), first:u64 (first retained
sequence, at least 2), previous-seal:bytes[32], last-hash:bytes[32] (SHA-256 of
the frame at first-1), basis-kind:u8 (RELEASE=1, RESYNC=2), reserved:bytes[7]
zero, basis:bytes[178] (the encoded `NormalRef` of the `SourceRelease` for
RELEASE or of the `ReplicaPolicy` for RESYNC), checkpoint:bytes[32] (closure
checkpoint digest), then SHA-256 of the preceding 314 bytes. For RESYNC,
previous-seal is unused and must be zero; the discriminant, not the value, marks
the absence. The file and its directory are synced before the first unlink
(RELEASE) or before the first suffix frame is ingested (RESYNC). Anchors are
written exclusively and never replaced; a later anchor has a higher index and a
higher first sequence. The opener rules (segments between anchors, RELEASE and
RESYNC boundaries) are in
[Checkpoints E2](Checkpoints.md#e2-source-release-record-and-stream-anchor).
Before a RESYNC anchor, the copy's open nonempty last instance is sealed with the
ordinary 80-byte seal even though it is not full; this install-time seal is the
only seal of a short instance and is checked like any other.

**Closure checkpoint object.** `HFSNOBJ` version 3.0, object kind 2, same
length/CRC envelope as the authority object. The payload is the E6 field list in
order, with `VolumeCut`, `SourceCut`, `SlotMapping`, `ArtifactRef`, `ArchiveRef`
and `RetentionPin` encoded as their listed fields; `Name` is 1–64 bytes of
`[a-z0-9-]`; `ChunkSize` is 4,194,304; `ChunkRoot` is SHA-256 of the
concatenated chunk SHA-256 values. Digest D is SHA-256 of the payload. Implemented by RC22
(`internal/journal/record/normal_closure*.go`); its set rules are in
[Checkpoints E6](Checkpoints.md#e6-closure-checkpoint-field-layout).

**Staging control bodies** (`HFSNCTL`, after `ControlHeader`):

| Kind | Body | Rules |
| ---: | --- | --- |
| 32 `StageRequest` | `Checkpoint Hash`; `Part u8 enum=1:3` (MANIFEST=1, TABLE=2, CHUNK=3); `Artifact string` (empty for MANIFEST); `Index u64`; `Count u32 min=1 max=16` | Receiver must hold a durable BASELINE_REQUIRED policy naming `Checkpoint` |
| 33 `StageChunk` | `Checkpoint Hash`; `Part u8 enum=1:3`; `Artifact string`; `Index u64`; `Length u64` (whole part length); `Code u16 enum=0:2` (OK=0, NOT_HELD=1, BUSY=2); `Data bytes max=4194304` | `Data` empty unless OK. MANIFEST and TABLE parts are cut into 4 MiB pieces like artifacts; the assembled manifest must hash to D and the table to `ChunkRoot`; a CHUNK must hash to its table entry. Replies are idempotent and carry no holder state |

## Transition kinds 17 and 18 (RC02 addendum)

Status: specification, task `ez4` (RC02), 2026-12-12. Codec implemented by
task `rz4` (RC12) in `internal/journal/record/normal_transition*.go` with
hand-assembled golden vectors (`normal3_forwarded_report.hex`,
`normal3_transition_manifest.hex`); see the
[RC12 decisions](Takeover.md#rc12-materialize-and-install-decisions). Decided 2026-12-12 under
the owner's delegation; the owner may override. Use is defined by the
[crash-transition controller](Takeover.md#crash-transition-controller-addendum-rc02).

Both kinds are normal 3.1 `HFSNREC` kinds (minor 1), like kinds 14 and 15:
existing 3.0 kinds, bytes and goldens are unchanged and a 3.0-only reader
rejects them. Kind 16 is reserved for RC01. If a kind number is taken first
when the codec lands, RC12 takes the next free numbers and updates this
section. `NormalRef.Kind` widens to cover them.

**Size bound of kind 17.** The outer frame is at most 8,388,608 bytes. Its
fixed overhead is the 24-byte envelope, the 4-byte CRC, the 172-byte creator
prefix, `Transition` (16), `Original` (178: stream 104, sequence 8, creator 32,
kind 2, hash 32) and the 4-byte length of `Frame`, 398 bytes in all, so
`Frame` is at most 8,388,210 bytes. A kind-17 frame carries no promise for
this reason; the controller checks the enclosed report's own promise against
the attempt (step `S1`). A report frame larger than 8,388,210 bytes cannot be
forwarded: step `S2` holds `NEEDS_OPERATOR(report-too-large:<launch>)` and
the report stays only at its reporter. Writers of kinds 12 and 15 should keep
reports below this bound; RC04/RC12 may split oversized reports later.

| Kind | Fields (declaration order is byte order) | Validation (`validateNormal`) |
| ---: | --- | --- |
| 17 `ForwardedReport` | `Transition uuid`; `Original NormalRef`; `Frame bytes max=8388210` (the exact complete original frame, including its envelope and CRC) | `Original.Kind` is 12 (`OriginCloseReport`) or 15 (`LifetimeSeal`); the enclosed envelope kind is checked against it before recursive decode, so a nested 17 is rejected; `Frame` decodes and validates fully under its own rules; its creator prefix equals `Original` in stream, sequence and creator, its envelope kind equals `Original.Kind`, and `SHA-256(Frame) == Original.SHA256`. The outer creator may be any admitted node (the normal rule creator node == stream origin applies to the outer frame only). |
| 18 `TransitionManifest` | `Transition uuid`; `Trigger u8 enum=1:3` (SEQUENCER=1, PARTNER=2, COLD=3); `Predecessors []Hash min=1 max=32 sort`; `Successor Hash`; `Promise TransitionPromise`; `Reservation Hash` (SHA-256 of the exact etcd attempt value); `ReservationRevision u64 min=1`; `Sequencer, Partner Launch`; `Recoveries []NormalRef min=2 max=2 sort`; `Reports []NormalRef max=4096 sort`; `Fences []Hash max=4096 sort`; `Frontend uuid` | `Sequencer.Node != Partner.Node`; creator is `Sequencer` or `Partner`; `Successor` is not in `Predecessors`; `Promise.Transition == Transition`; each `Recoveries` ref has kind 10, one in a stream of `Sequencer` with that creator and one in a stream of `Partner` with that creator; `Reports` refs have kind 12, 15 or 17. |

Graph rules (`VerifyNormalGraph`). RC12 implements the kind-18 rules in a
separate entry point, `VerifyTransitionManifest`, which checks epochs only
because `NormalAuthority` carries no term; see the
[RC12 decisions](Takeover.md#rc12-materialize-and-install-decisions):

- **`ForwardedReport`:** the enclosed frame stands for its `Original` ref, so a
  graph that names `Original` resolves it through the forwarded bytes. The
  enclosed creator is kept; the forwarder never becomes the report's creator.
- **`TransitionManifest`:** the verifier gets the successor `NormalAuthority`
  object (kind 1) as an **explicit input**, as for `LifetimeSeal`; a missing
  input or a hash different from `Successor` fails as missing evidence. Its
  sequencer and partner equal `Sequencer` and `Partner`, and every member's
  epoch and term exceed those of every predecessor authority (also explicit
  inputs); how they relate to `Promise` is RC01's rule. Both `Recoveries` refs resolve to
  actual bytes and their typed `NormalRecovery` payloads are byte-equal, with
  `Authority` equal to the successor and `Predecessors` hashing to
  `Predecessors`. Every `Reports` ref resolves, and every report embedded in
  the recovery's `Reports` equals the payload of one listed report (direct or
  forwarded). The two manifest
  frames at A and B carry byte-equal payloads.

Passing these rules proves byte-graph consistency only, as for every other
kind: not sync, not retention, not positive exclusion and not serving rights.

## Placement transition kinds 28 and 29 (EM20 addendum)

Status: implemented as codecs and graph rules, task `q05` (EM20 of the
emergency/membership split, nr3 strand), 2026-12-13, pre-zq3. Code:
`internal/journal/record/normal_placement*.go`; goldens
`testdata/normal3_placement_transition.hex` (1466 bytes) and
`normal3_placement_readiness.hex` (868 bytes), each hand-assembled field by
field in the test and pinned by SHA-256. The EM21 controller
(`internal/recovery/placement`) writes and verifies them in tests and in the
M01/F05 sims; no daemon path does. The protocol is
[Joint node and replica-set admission](Takeover.md#joint-node-and-replica-set-admission-nr3).
Every decision below is **decided 2026-12-13 under the owner's delegation;
the owner may override.**

- **A new kind, not a kind-18 profile.** Kind 18's `Trigger` is the closed
  enum 1..3 and its `Recoveries` need two `NormalRecovery` copies, which a
  placement move never builds (nothing closes and no slot is reselected). A
  placement manifest is kind 28; kind 18 still refuses trigger 4.
- **Minor 3.** Kinds 28/29 take envelope minor 3 (the next free one); a 3.0,
  3.1 or 3.2 reader rejects them as `Unsupported`. Kinds that land in the same
  release may share minor 3 (X01 rule).
- **Kind 29 is D's readiness record.** It is appended in D's own origin stream
  (D is already in S for a move), never by A or B, so readiness is D's
  current-incarnation statement, not a relay.

Helper type: `PlacementMoveSpec = Volume:uuid || Leaving:uuid` (V and X).

| Kind | Fields, in order | Context-free rules |
| ---: | --- | --- |
| 28 `PlacementTransition` | `Transition uuid`; `Profile u8 enum=1:3` (MOVE=1, ADMIT=2, REINSTALL=3); `Predecessor, Successor Hash` (authority hashes); `Reservation Hash`; `ReservationRevision u64 min=1`; `Sequencer, Partner Launch` (A and B, unchanged); `Target *Launch` (D); `Move *PlacementMoveSpec`; `Supersedes []uuid max=32 sort`; `Boundary []NormalCut min=1 max=32 sort` (b, one cut per closure member; RC10 caps a closure at 32 members); `IssuedThrough u64 min=1` (A's quiesced frontier at `I6`); `Promises []NormalRef min=2 max=3 sort`; `Readiness *NormalRef`; `Frontend uuid` | Creator is `Sequencer` or `Partner`; `Sequencer.Node != Partner.Node`; `Successor != Predecessor`. MOVE: `Target`, `Move` and `Readiness` present, `Supersedes` empty. ADMIT: only `Target`, `Supersedes` empty. REINSTALL: none of the three, `Supersedes` nonempty. `Target.Node` is neither A's nor B's node; `Move.Leaving` is none of A, B and D, and `Move.Volume` has a `Boundary` cut. Every boundary cut has `Slot.Authority == Predecessor`, `Slot.Sequencer == Sequencer` and `Slot.Serial <= IssuedThrough`. `Promises` are kind 13, exactly one each by A, B and (when present) `Target`. `Readiness` is kind 29 created by `Target`. |
| 29 `PlacementReadiness` | `Transition, Volume uuid`; `Predecessor Hash`; `Checkpoint Hash` (digest of the verified `HFSNOBJ` kind-2 closure checkpoint at c0); `Base, Through NormalCut` (c0 and b of `Volume`); `Replay Hash` (digest of the replay verified against the selected cut hashes); `Reserve u64 min=1` (capacity reserve bytes) | Both cuts are of `Volume`, under `Predecessor` and one sequencer, and `Base.Serial <= Through.Serial`. |

Graph rules (`VerifyPlacementTransition`, a separate entry point like
`VerifyTransitionManifest`; inputs are both kind-28 copies, the predecessor
and successor `NormalAuthority`, and the creator bytes of every promise and
readiness ref; a missing input fails like a missing edge):

- The copies at A and B have distinct creators and byte-equal payloads.
- Both authorities hash to `Predecessor` and `Successor`. They share cluster,
  registry, recovery generation and closure; the successor's registry
  revision is not lower; both name A as `Sequencer` and B as `OwnerPartner`.
  They hold the same member volumes with equal generations, every successor
  epoch exceeds the predecessor's, and `Boundary` has exactly one cut per
  member.
- **S and R by profile.** MOVE: S' = S, D is in S, X is in R(V), D is not,
  R'(V) = R(V) − X + D, and every other member's R is unchanged (so
  |R'(V)| = |R(V)|). ADMIT: D is not in S, S' = S ∪ {D}, every R unchanged.
  REINSTALL: S and every R unchanged. Every replica is in S, the
  existing authority rule, so an R member outside S fails before hashing.
- Every promise resolves to a `TransitionPromise` of this `Transition` over
  `Predecessor` whose `Epoch` equals every successor volume's epoch (RC01
  G-P3).
- A MOVE's readiness resolves to a kind-29 record of this `Transition`, `V`
  and `Predecessor` whose `Through` is exactly V's boundary cut.

Passing proves byte-graph consistency of the joint conjunction only: not
sync, not D's live readiness, not activation (`I4` is the commit point) and
not serving rights. A and B appending kind 28 is step `I2` of the placement
and admit profiles, in place of kind 18.

## Placement kinds 20-23 (SN14 addendum)

Status: specification, task SN14 (615), 2026-12-13. **Not implemented**: no
codec, golden or verifier exists; SN15 and SN16 add them. *Decided 2026-12-13
under the owner's delegation; the owner may override.* Semantics, numbers and
the control-root files are in
[Preferred owner](Preferred-owner.md#placement-wire-numbers-and-d9d10-sn14-addendum).
Existing kinds, bytes and goldens are unchanged.

**Numbering.** Record kinds 20 and 21 are `HFSNREC` kinds inside X01's
`lz3` range, in the next free minor when their codec lands; 22 and 23 stay
reserved for `lz3` and fail as unknown kinds until defined. `NormalRef.Kind`
(`enum=1:33`) already covers them. The three placement control bodies take
`HFSNCTL` kinds 20–22, the same numbers in the separate control space (X01
reserved none there); `HFSNCTL` 23 is kept free for `lz3`.

**Record stream.** A' and B' write kinds 20 and 21 in their own origin stream
of the closure's first member volume (lowest volume UUID), under the successor
authority's history for that volume. The usual creator rule (creator node ==
stream origin) holds.

Helper types (declaration order is byte order):

- `PlacementClaim = Operation:uuid || Origin:Launch || Grant:NormalRef ||
  Choice:*NormalRef`. `Grant` is kind 3; `Choice`, when present, is kind 4
  and is a durable choice the close survey found. Absence means unknown, never
  DECLINE. Sorted by `Operation`.
- `PlacementObligation = Acceptance:NormalRef || From:Launch || To:Launch`.
  `Acceptance` is kind 5; `From` is its current holder and `To` its new
  holder. Sorted by `Acceptance`.
- `PlacementBucket = ID:u64 min=1 || Flags:u8 max=127 || Identities:u32 ||
  Volumes:[]VolumeCount min=1 max=64 sort || Digest:Hash`, with
  `VolumeCount = Volume:uuid || Requests:u32` sorted by volume. Flags bits:
  SATURATED=1, MISSING_IDENTITY=2, DEDUP_BUDGET=4, CREDIT=8, LATE_BINDING=16,
  CLOCK=32, RESTART=64; zero means complete. `Digest` is the SHA-256 of the
  concatenated `domain:uuid || serial:u64` of the identities charged in that
  bucket for that closure, sorted by (domain, serial); an empty set hashes the
  empty string.

| Kind | Fields (declaration order is byte order) | Validation (`validateNormal`) |
| ---: | --- | --- |
| 20 `PlacementManifest` | `Attempt uuid`; `Predecessor, Successor Hash` (authority hashes); `Promise TransitionPromise`; `Reservation Hash`; `ReservationRevision u64 min=1`; `Source, Sequencer, Partner Launch` (old A, A', B'); `Projection Hash` (digest of the transfer image, an `HFSNOBJ` kind-2 object); `Cut SelectedRef` (K); `IssuedThrough u64 min=1`; `Claims []PlacementClaim max=4096 sort`; `Holders []SourceCoverage max=4096 sort`; `Obligations []PlacementObligation max=4096 sort`; `Reports []NormalRef min=3 max=4096 sort`; `Frontend uuid` | `Source.Node != Sequencer.Node`; `Sequencer.Node != Partner.Node`; creator is `Sequencer` or `Partner`; `Successor != Predecessor`; `Promise.Transition == Attempt` and `Promise.PredecessorAuthority == Predecessor`; `Cut.Slot.Authority == Predecessor` and `Cut.Slot.Sequencer == Source`; `Cut.Slot.Serial <= IssuedThrough` and `len(Claims) == IssuedThrough - Cut.Slot.Serial`; claim grants are kind 3 and choices kind 4; every `Holders` entry has empty `Dependencies`; obligation acceptances are kind 5, `From != To`, and `To` is `Sequencer` or `Partner`; `Reports` refs have kind 12, 15 or 17. |
| 21 `PlacementAcceptance` | `Attempt uuid`; `Manifest Hash` (SHA-256 of the kind-20 payload); `Role u8 enum=1:2` (SEQUENCER=1, PARTNER=2); `Projection Hash`; `Accepted []NormalRef max=4096 sort` | `Accepted` refs have kind 5. |

**Size bound of kind 20.** With every vector at its maximum (claim 405 bytes,
holder 326, obligation 242, report and promise exclusion 178 each) the frame is
about 5.45 MB, inside the 8,388,608-byte frame bound, so no split is needed. A
close whose in-flight frontier, holders, obligations or reports exceed 4096 has
no manifest: the attempt holds `NEEDS_OPERATOR(manifest-bound:<field>)` and,
being after close, falls through to the crash-recovery gates.

Graph rules (`VerifyPlacementManifest`, a separate entry point like
`VerifyTransitionManifest`), with the predecessor and successor
`NormalAuthority` objects and the transfer image object as **explicit inputs**;
a missing input or a hash mismatch fails as missing evidence:

- The image digest equals `Projection`; its `Authority` is `Predecessor`, its
  `Cut` is `Cut`, its `IssuedThrough` is `IssuedThrough`, and its `Decisions`
  is empty. The claim grants are exactly the image's `Unresolved` set, and
  each claim's `Operation` and `Origin` equal the grant bytes' `Operation` and
  `OriginLaunch`. The image passes the RC22 E6 verifier.
- The predecessor's `Sequencer` is `Source`. The successor has the same
  cluster, closure and `Admitted` S, the same member volumes with the same
  `Replicas` R, `Sequencer` and `OwnerPartner` equal to `Sequencer` and
  `Partner`, both nodes in every member's R, and every member epoch above the
  predecessor's.
- Every `Reports` and `Holders.Last` ref and every `Promise.Exclusions` ref
  resolves to actual bytes. The A' and B' frames carry byte-equal payloads.
- A kind-21 frame follows its creator's kind-20 frame in the same stream with
  `Manifest` equal to that payload's hash; `Role` SEQUENCER requires the
  creator to be the manifest's `Sequencer`, PARTNER its `Partner`;
  `Projection` equals the manifest's; and `Accepted` equals exactly the
  manifest obligations whose `To` is the creator.

Passing these rules proves byte-graph consistency only: not that the
projection is correct, that the transfer was received or retained, or that the
close was positive.

**Placement control bodies** (`HFSNCTL`, after `ControlHeader`; `Authority`
is the installed authority hash):

| Kind | Body (declaration order is byte order) | Rules |
| ---: | --- | --- |
| 20 `PlacementSummary` | `Serial u64 min=1`; `Previous *Hash`; `Continuity u8 enum=1:3` (COMPLETE=1, CONTINUED=2, INCOMPLETE=3); `Predecessor *Launch`; `Started u64 min=1`; `First u64 min=1`; `Last u64`; `Sent Time`; `Domains []uuid max=16 sort`; `Buckets []PlacementBucket min=5 max=5 sort` | `Last == First + 4`; bucket IDs are exactly `First..Last`; each bucket's volumes are the authority's member volumes (zeros included); in a bucket with `Flags == 0`, every `Requests <= Identities <= sum of Requests` (a flagged bucket may break it and stays well formed); `Predecessor` present exactly for CONTINUED, and then `Previous` is present and `Predecessor.Node == Sender.Node` with a different incarnation; `Previous` absent exactly when `Serial == 1` and not CONTINUED, and otherwise (a gap detector, not an acceptance gate; see the chain-gap rule in Preferred owner) the SHA-256 of the previous summary frame (complete `HFSNCTL` bytes) of this launch, or for CONTINUED of the predecessor launch, for this closure; COMPLETE and CONTINUED need all flags zero and `First >= Started`; INCOMPLETE needs a nonzero flag or `First < Started`. Sent to the collector; the collector's own summary is built in process with `Receiver == Sender` and `Session == Sender.Incarnation`, an exception to the `Sender.Node != Receiver.Node` rule allowed only for kind 20 and never sent on a transport |
| 21 `TransferRequest` | `Attempt uuid`; `Part u8 enum=1:4` (MANIFEST=1, IMAGE=2, TABLE=3, CHUNK=4); `Artifact string`; `Index u64`; `Count u32 min=1 max=16` | Receiver is old A, and the sender is the `Target` or `TargetPartner` launch of old A's durable `PlacementHeader` for `Attempt` (the etcd attempt value names no target); old A answers only between its phase-3 INTENT and the attempt's end; `Artifact` is empty for MANIFEST and IMAGE, and otherwise an artifact name of the image (E6 rule: 1–64 bytes of `[a-z0-9-]`) |
| 22 `TransferChunk` | `Attempt uuid`; `Part u8 enum=1:4`; `Artifact string`; `Index u64`; `Length u64` (whole part length); `Code u16 enum=0:3` (OK=0, NOT_HELD=1, BUSY=2, CLOSED=3); `Data bytes max=4194304` | `Data` empty unless OK; CLOSED means phase 3 is not active at old A (the attempt is FINISHED or SUPERSEDED, or not yet in phase 3). Every part is cut into 4 MiB pieces. The assembled MANIFEST is a canonical kind-20 payload (no envelope or creator prefix) with the same `Attempt`; the assembled IMAGE is the complete object (envelope through CRC) whose payload hashes to its `Projection` (E6's digest D), a TABLE to the artifact's `ChunkRoot`, and a CHUNK to its table entry. Replies are idempotent |

These checks are representation only. They prove no authenticated count, no
complete round, no receipt and no retention.

## Transaction kinds 40 to 54 (SN20 addendum)

Status: specification, task SN20 (`c15`), 2026-12-13. Codec and
`VerifyTxnGraph` implemented by SN21 (`d15`, 2026-12-13; see
[SN21 implementation notes](#sn21-implementation-notes)); nothing is wired, and
the fail-closed boundary below is unchanged. SN22 adds the public
claims; SN23 the phase machine. Each choice in this section is *decided
2026-12-13 under the owner's delegation; the owner may override.* The
semantics, the phase rules and the mapping to the TLA model are in
[Transactions](Transactions.md#byte-schemas-and-phase-rules-sn20-addendum).
Existing kinds 1–33, their bytes and their goldens do not change.

**Numbering and versions.** Kinds 40–53 are allocated in the `8w3` range of
the [kind registry](#kind-registry-x01-addendum). Kind 54 is reserved for
anchor retirement and has no layout, so it fails as an unknown kind (see
[anchor retirement](Transactions.md#anchor-retirement-gap-14)). Kind 55 stays a
spare. The kinds use minor 3 (`HFSNREC` 3.3), the next free minor when SN21
landed; a reader of an older minor rejects them. EM20's placement kinds 28/29
also use minor 3: kinds of one release may share a minor, so the two agree. `NormalRef.Kind` widens from
`enum=1:33` to `enum=1:53`, and the undefined numbers in between (34–39) stay
unknown kinds.

**Fail-closed boundary kept.** The `NormalGrant` rule that refuses public
transaction documents and foreign-home objects (`Document.Class != 2`,
`record/normal_validate.go:141`) stays in force, and the
`ClosureCheckpoint.Decisions` refusal stayed until SN24 (below). A transaction
never rides in a `NormalGrant`. `VerifyNormalGraph` returns `Unsupported` for any input graph
that holds a frame of kind 40–53 (a kind 54 ref already fails as unknown).
Only the separate entry point `VerifyTxnGraph` (SN21) accepts these kinds.
SN24 (2026-12-13) lifted the `Decisions` refusal for typed input only: the
codec admits `Decisions` entries and slot grants of kinds 40–53, and the
closure verifier accepts them only with the typed graph
([Checkpoints](Checkpoints.md), "Transaction refs (SN24)"). The `NormalGrant`
refusal is unchanged.

### Phase grants

Each of the kinds 40–53 is a **phase grant**: one semantic record ordered in
one slot of the closure's single sequencer order. A creates it, as it creates
a `NormalGrant`. O holds it durably by enclosing its exact frame bytes in its
own `OriginFragment` (kind 11). The existing kinds 4–7 and 11 then protect it
without change in byte layout:

- `OriginFragment.GrantBytes` may enclose a kind 3 or a kind 40–53 frame.
  Nested fragments stay rejected before recursive decode.
- `OriginChoice.Grant`, `MemoryAcceptance.Grant`, `SlotSelection.Grant`,
  `NormalResult.Grant`, `ResultObservation.Grant` and the `Unresolved` sets of
  recovery, close reports and session manifests may name a kind 3 or a kind
  40–53 frame.

This is an explicit versioned widening, like the 3.1 precedent in which a 3.0
frame may name kinds 14/15/17/18. As in that precedent, the naming frame keeps
the minor of its own kind; the version gate is the widened `NormalRef.Kind`
range (`enum=1:53`), so an older reader rejects any frame that names a kind
40–53 grant. (*Decided 2026-12-13 by SN21 under the owner's delegation; the
owner may override.* The SN20 text said the naming frame is "written in the
transaction minor"; one minor per kind keeps `normalMinor` a function of the
kind alone and gives the same rejection.) `VerifyNormalGraph` keeps requiring
kind 3 at those places.

Every phase grant starts with the header `TxnSlot`, then its body:

`TxnSlot = Authority:NormalAuthority || Slot:OrderedSlot ||
Predecessor:*SelectedRef || Baseline:Hash || Origin:OriginStream ||
OriginLaunch:Launch || Recipient:Launch || Result:GrantResult ||
NoEffectResult:GrantResult || Dependencies:[]NormalRef (max 4096, sort) ||
Cuts:[]NormalCut (max 64, sort)`

These fields keep the `NormalGrant` rules of the same name:

- `Slot.Authority` is the authority payload hash and `Slot.Sequencer` is the
  authority's sequencer launch.
- The creator equals `Slot.Sequencer`, and the record stream is A's stream for
  a member volume of `Authority`.
- `Predecessor` is absent exactly at serial 1, which then names `Baseline`.
  Phase grants and ordinary grants share one serial chain per authority and
  sequencer lifetime. This is the single closure reservation.
- `Origin` is O's stream for the record stream's volume history. `Recipient`
  is M: the authority's partner B when `Origin.Origin` is the sequencer node,
  and the sequencer launch otherwise.
- `Result` is `{0, 0, [], []}`. `NoEffectResult` has a nonzero `Code` and is
  otherwise empty. The API outcome of a transaction lives in the body, never in
  `GrantResult`.

The creator prefix's `Operation` is the transaction's operation UUID, fixed by
its `TxnClaim` and identical in every phase grant of that transaction. Kinds
40, 41, 45, 46 and 47 are not part of one transaction, and each of those frames
uses a fresh operation UUID.

### Helper types

Declaration order is byte order.

- `TxnID = Request:RequestID || Digest:Hash`. `RequestID` is the existing
  anchored schema (principal, anchor, nonce, number). `Digest` is the
  `fsapi.OriginalRequest` digest of the claimed canonical request.
- `TxnPrepareRef = Volume:uuid || Prepared:NormalRef || Selected:SelectedRef ||
  RedoSHA256:Hash`. Sets sort by `Volume`.
- `TxnInstallRef = Volume:uuid || Install:NormalRef || Selected:SelectedRef`.
  Sets sort by `Volume`.
- `TxnDomain = Domain:uuid || Kind:u8 enum=1:3 || Evidence:Hash`, with READER=1,
  CACHE=2 and VIEW=3. `Evidence` is the SHA-256 of that domain's positive
  barrier acknowledgement. Sets sort by `Domain`.
- `HomeEdit = Object:ObjectID || Action:u8 enum=1:2 || Volume:uuid ||
  Parent:ObjectID || Name:string name || EntryRevision:u64 min=1`, with ADD=1
  and REMOVE=2. Sets sort by (`Object`, `Volume`, `Parent`, `Name`).
- `TxnOutcome = Outcome:u8 enum=1:3 || Code:u16 max=17 || Source:*ObjectID ||
  Replacement:*ObjectID || Committed:[]NormalCut (max 64, sort) ||
  Generation:u64`, with REJECTED=1, COMMITTED=2 and ABORTED=3.
  - REJECTED: `Code` nonzero; `Source`, `Replacement` absent; `Committed`
    empty; `Generation` 0.
  - COMMITTED: `Code` 0; `Source` present; `Committed` nonempty;
    `Generation >= 1`.
  - ABORTED: `Code` nonzero; `Source`, `Replacement` absent; `Committed` empty;
    `Generation >= 1`.
  - `Generation` names the visibility generation that publishes the outcome.
    COMMITTED advances it by one; ABORTED names the unchanged current one.
  - PENDING and INDETERMINATE are observations and never encoded here.
- **Code space.** Every transaction `Code` (in `TxnOutcome` and
  `TxnDecision`) is an `fsapi.TransactionCode`
  (`internal/fsapi/transaction_result.go:81-119`), so the bound is `max=17`,
  not the `max=15` of `GrantResult.Code`. REJECTED uses 1–14 (preflight
  codes). ABORTED and a `TXN_ABORT` decision use 1–14 or 17
  (`AbortRequested`, the code of the Cancel path). 15 (`IDConflict`) and 16
  (`UnknownID`) are replies to a lookup and never protected outcomes, so they
  are refused here.

`Principal`, `OriginalRequest`, `Intent`, `Redo`, `Authorization` and
`Credentials` reuse their existing canonical field schemas, as the grant
already does. The v1 `FrameRef`, `Vector`, `AffinityRef`, `Binding`,
`DecisionRef` and `Authority` types are **not** reused: every reference here
is a `NormalRef`, `SelectedRef` or `NormalCut`.

### Kinds

The body follows `TxnSlot`. "Stream volume" is the record stream's volume.

| Kind | Body (declaration order is byte order) | Validation (`validateNormal`) |
| ---: | --- | --- |
| 40 `TxnSession` | `Principal Principal`; `Anchor, Nonce uuid`; `State u8 enum=1:2` (OPEN=1, CLOSED=2); `Floor u64`; `Previous *NormalRef`; `Credentials Credentials` | Stream volume == `Anchor`. OPEN ⇔ `Previous` absent, and then `Floor` is 0. CLOSED: `Previous` has kind 40 or 41. |
| 41 `TxnFloor` | `Session NormalRef`; `Previous NormalRef`; `PreviousFloor, NewFloor u64`; `Terminal []NormalRef` (max 1024, sort) | `Session` has kind 40; `Previous` kind 40 or 41; `Terminal` refs kind 44; `NewFloor > PreviousFloor`; `NewFloor - PreviousFloor <= 1024`. |
| 42 `TxnClaim` | `ID TxnID`; `Session NormalRef`; `Original OriginalRequest`; `Credentials Credentials` | Stream volume == `ID.Request` anchor; `Original.ID == ID.Request`; `ID.Digest` equals the digest of `Original`; `Session` has kind 40. |
| 43 `TxnBind` | `ID TxnID`; `Claim NormalRef`; `Affinity NormalRef`; `Coordinator uuid`; `Participants []uuid` (min 1, max 64, sort); `Intent Intent`; `Authorizations []Authorization` (max 4096, sort); `Credentials Credentials` | Stream volume == anchor; `Claim` kind 42; `Affinity` kind 45; `Coordinator` and the anchor are in `Participants`; `Intent.Kind` is `Rename` or `Link`. |
| 44 `TxnResult` | `ID TxnID`; `Claim NormalRef`; `Bind *NormalRef`; `Complete *NormalRef`; `Outcome TxnOutcome` | Stream volume == anchor; `Claim` kind 42; REJECTED ⇔ `Bind` and `Complete` both absent; otherwise `Bind` has kind 43 and `Complete` kind 53. |
| 45 `TxnAffinity` | `Closure uuid`; `ManifestVersion u64 min=1`; `Members []uuid` (min 1, max 64, sort); `Cuts []NormalCut` (min 1, max 64, sort); `Sources []SourceCoverage` (max 4096, sort); `Predecessors []Hash` (max 64, sort); `Previous *NormalRef` | `Closure == Authority.Closure`; `Members` equals the volume set of `Authority.Volumes`; `Cuts` volumes equal `Members`; stream volume in `Members`; `Previous` absent ⇔ `ManifestVersion == 1`, else kind 45. |
| 46 `TxnHome` | `Install NormalRef`; `Edits []HomeEdit` (min 1, max 256, sort) | `Install` kind 51 in a stream of the same volume; every `Edits[i].Object.Home` == stream volume and every `Edits[i].Volume` != stream volume. |
| 47 `TxnLifetime` | `Object ObjectID`; `State u8 enum=1:3` (LINKED=1, PINNED=2, RECLAIMABLE=3); `Nlink u64 max=4096`; `Pins []uuid` (max 4096, sort); `Holds []Hash` (max 4096, sort); `Cause NormalRef`; `Previous *NormalRef` | `Object.Home` == stream volume; LINKED ⇔ `Nlink >= 1`; PINNED: `Nlink` 0 and `Pins` or `Holds` nonempty; RECLAIMABLE: `Nlink` 0, `Pins` and `Holds` empty; `Cause` kind 46, 47 or 51; `Previous` kind 47. |
| 48 `TxnBegin` | `ID TxnID`; `Bind NormalRef`; `Role u8 enum=1:2` (COORDINATOR=1, PARTICIPANT=2); `Coordinator uuid`; `Term u64 min=1`; `Participants []uuid` (min 1, max 64, sort); `Affinity NormalRef`; `Begin *NormalRef`; `Authorizations []Authorization` (max 4096, sort) | `Bind` kind 43; `Affinity` kind 45; stream volume and `Coordinator` in `Participants`; COORDINATOR ⇔ stream volume == `Coordinator` ⇔ `Begin` absent; otherwise `Begin` kind 48. |
| 49 `TxnPrepared` | `ID TxnID`; `Begin NormalRef`; `Coordinator uuid`; `Term u64 min=1`; `Redo Redo`; `RedoSHA256 Hash`; `Authorizations []Authorization` (max 4096, sort); `Staging []NormalRef` (max 4096, sort) | `Begin` kind 48 in a stream of the same volume; `RedoSHA256` is the SHA-256 of the canonical `Redo` bytes; every `ObjectEdit.Object`, `LedgerEdit.Object`, `EntryEdit.Parent` and `ParentEdit.Directory` has `Home` == stream volume (entry targets may be foreign); `Staging` refs kind 3 or 11. |
| 50 `TxnDecision` | `ID TxnID`; `Begin NormalRef`; `Term u64 min=1`; `Outcome u8 enum=1:2` (COMMIT=1, ABORT=2); `Code u16 max=17`; `Prepares []TxnPrepareRef` (max 64, sort); `Adopted *NormalRef` | `Begin` kind 48 in a stream of the same volume; `Code` 0 ⇔ COMMIT; an ABORT `Code` is 1–14 or 17; COMMIT ⇒ `Prepares` nonempty; `Prepares[i].Prepared` kind 49; `Adopted` kind 50. |
| 51 `TxnInstall` | `ID TxnID`; `Decision NormalRef`; `DecisionSelected SelectedRef`; `DecisionResult NormalRef`; `Outcome u8 enum=1:2`; `Prepared *NormalRef` | `Decision` kind 50; `DecisionResult` kind 7; COMMIT ⇒ `Prepared` present; `Prepared` kind 49 in a stream of the same volume. |
| 52 `TxnViewBarrier` | `ID TxnID`; `Decision NormalRef`; `Installs []TxnInstallRef` (min 1, max 64, sort); `Cuts []NormalCut` (min 1, max 64, sort); `Domains []TxnDomain` (min 1, max 4096, sort); `Generation u64 min=1` | `Decision` kind 50 in a stream of the same volume; `Installs[i].Install` kind 51. |
| 53 `TxnComplete` | `ID TxnID`; `Decision NormalRef`; `Barrier NormalRef`; `Outcome TxnOutcome` | `Decision` kind 50 and `Barrier` kind 52, both in streams of the same volume; `Outcome.Outcome` is not REJECTED. |

Validation of a single frame cannot see the rest of the graph. These rules
need the graph and belong to `VerifyTxnGraph` (SN21):

- **G-T1 slots.** Every phase grant satisfies the `TxnSlot` rules against its
  explicit `NormalAuthority`. Predecessor links form one chain with the
  ordinary grants of the same authority and sequencer lifetime.
- **G-T2 refs.** Every typed ref resolves to actual creator bytes of the stated
  kind. The graph is acyclic.
- **G-T3 one claim.** There is at most one `TxnClaim` per `RequestID` in an
  anchor history. A second claim with a different `Digest` is `ID_CONFLICT`;
  a second claim with the same `Digest` is an invalid duplicate.
- **G-T4 identity.** `ID` is byte-equal in every kind 43, 44 and 48–53 frame of
  one transaction, and equal to its claim's.
- **G-T5 phase order.** "Protected" means the complete exchange of
  [the phase rule](Transactions.md#byte-schemas-and-phase-rules-sn20-addendum)
  is in the graph. Each record requires its predecessor phase to be protected:
  - `TxnBind` requires its claim.
  - The coordinator `TxnBegin` requires the bind; a participant `TxnBegin`
    requires the coordinator `TxnBegin`.
  - `TxnPrepared` requires its volume's `TxnBegin`.
  - A COMMIT `TxnDecision` requires one protected `TxnPrepared` per
    participant: `Prepares` volumes equal the bind's `Participants`, and each
    `Selected` is that prepare's own selection.
  - No `TxnPrepared` follows a protected `TxnDecision` of the same
    transaction (the model's `~Has("T","decision")` guard on `p1`/`p2`).
  - `TxnInstall` requires the decision, with `DecisionSelected` and
    `DecisionResult` naming the decision's own selection and result. Its
    `Outcome` equals the decision's `Outcome`. For COMMIT, `Prepared` is the
    `Prepares` entry of the decision for the install's stream volume. For
    ABORT, `Prepared` is either absent or the decision's `Prepares` entry for
    that volume. A participant never chooses its own outcome.
  - `TxnViewBarrier` requires every participant's install, and every
    `Installs[i]` names that install and its own selection. `Decision` is the
    decision those installs name, and `Cuts` covers every closure member.
  - `TxnComplete` requires the barrier. Its `Decision` equals the barrier's.
    `Outcome.Outcome` is COMMITTED ⇔ the decision is `TXN_COMMIT` and ABORTED
    ⇔ `TXN_ABORT`; `Outcome.Code` equals the decision's `Code`;
    `Outcome.Generation` equals the barrier's `Generation`; for COMMITTED,
    `Outcome.Committed` equals the barrier's `Cuts`.
  - A non-REJECTED `TxnResult` requires `TxnComplete`, and its `Outcome` is
    byte-equal to the `TxnComplete` outcome.
- **G-T6 coordinator.** `Coordinator` is the lowest UUID in the bind affinity's
  `Members`, and `Participants` is a subset of `Members`. `TxnBegin` copies
  `Coordinator`, `Participants` and `Affinity` from the bind. A participant
  `TxnBegin` names the coordinator `TxnBegin` with the same `Term`.
- **G-T7 one decision per term.** The decision-slot identity is (`Coordinator`,
  `ID.Request`, `Term`). There is at most one `TxnDecision` per identity. A
  decision under a later term after a COMMIT names it in `Adopted`, and repeats
  its `Outcome` and `Prepares`. Conflicting decisions are quarantined.
- **G-T8 session chain.** `TxnFloor` and CLOSED `TxnSession` frames chain from
  the OPEN `TxnSession` through `Previous`:
  - `PreviousFloor` equals the floor of `Previous`.
  - `Terminal` holds exactly one `TxnResult` for every claimed number in
    (`PreviousFloor`, `NewFloor`]. Unclaimed numbers in that range become
    permanently unusable.
  - A CLOSED session repeats the latest floor.
  - A `TxnClaim` number is above the latest floor it depends on, and no claim
    follows a CLOSED session.
- **G-T9 affinity.** All member copies of one `ManifestVersion` have byte-equal
  bodies after `TxnSlot`. `Previous` is the same closure's version minus one.
- **G-T10 home and lifetime.** `TxnHome.Edits` equals the foreign entries
  (whose `Volume` differs from the home) of the `Redo.Ledgers` in the
  `TxnPrepared` that `Install` names. `TxnLifetime.Previous` names the same
  `Object`.
- **G-T11 one protected record per role.** `VerifyNormalGraph`'s rule of one
  grant per operation (`record/normal_graph.go:185-188`) applies to kind 3
  only, because every phase grant of a transaction shares its operation UUID.
  `VerifyTxnGraph` instead allows at most one phase grant with a COMMIT
  selection per key (`ID`, kind, stream volume, term). The term is the
  record's own `Term` for kinds 48–50, the `Term` of the named decision for
  kinds 51–53, and 0 for kinds 42–44. (The stream volume already fixes a
  `TxnBegin`'s `Role`.) A phase grant whose slot was selected NO_EFFECT does not count, so a
  reissue after NO_EFFECT is allowed. Kinds 40, 41, 45, 46 and 47 key by
  their own operation UUID, as kind 3 does.

Passing these rules proves byte-graph consistency only, as for every other
kind. It does not prove sync, retention, authentication, positive exclusion or
serving rights.

### SN21 implementation notes

Task SN21 (`d15`), 2026-12-13. The codec is `internal/journal/record/normal_txn*.go`:
`EncodeNormal`/`DecodeNormal` carry kinds 40–53 in minor 3, and
`VerifyTxnGraph(recovery NormalRecovery, frames)` takes the same input as
`VerifyNormalGraph`. `VerifyNormalGraph` returns `Unsupported` as soon as the
recovery graph names any kind 40–53. A ref of kind 54 never gets that far: it
fails earlier as an unknown `NormalRef` kind (`enum=1:53`). The `NormalGrant` refusal of transaction
documents and the `ClosureCheckpoint.Decisions` refusal were unchanged by SN21 (SN24 later lifted the latter for typed refs). Golden
vectors are `testdata/normal3_txn_{claim,decision,complete}.hex`, pinned by
SHA-256.

The following readings are *decided 2026-12-13 under the owner's delegation;
the owner may override*:

1. **Protected.** A phase grant is protected when the graph holds its COMMIT
   `SlotSelection`, its `NormalResult` and a RESULT_ACCEPT that targets that
   result. The unchanged kind 4–7 and 11 links then force the COMMIT choice,
   the enclosing fragment, PREPARED_ACCEPT and CHOICE_ACCEPT.
2. **Acyclic.** The declared recovery dependencies must be acyclic (the
   existing `NormalRecovery` rule), and a typed ref into the record's own
   stream must name a lower sequence.
3. **NO_EFFECT and G-T3/G-T7.** A claim or decision whose slot was selected
   NO_EFFECT does not count toward one claim per `RequestID` or one decision
   per (`Coordinator`, `ID.Request`, `Term`). Two decisions with the same
   identity but different `Outcome` conflict even if one is NO_EFFECT.
4. **Order.** "No `TxnPrepared` follows a protected `TxnDecision`" and "a
   claim above the latest floor, and not after CLOSED" compare slot serials in
   one closure chain (same `Slot.Authority` and `Slot.Sequencer`).
5. **Positional sets.** `Prepares` and `Installs` are sorted by `Volume` and
   must equal `Participants` position by position; barrier `Cuts` must equal
   the affinity `Members`.
6. **Home edits.** The foreign entries of G-T10 are the `Add` (ADD) and
   `Remove` (REMOVE) references of each `Redo.Ledgers` entry whose
   `Parent.Home` differs from the home; `HomeEdit.Volume` is that
   `Parent.Home`.
7. **Adoption (G-T7).** A decision of a later term must adopt an earlier one
   only when a COMMIT of a lower term is protected. With no protected COMMIT a
   later term may decide afresh; an `Adopted` ref, when present, must still
   match the adopted decision's `ID`, `Outcome` and `Prepares`.

Each G-T rule and each table check has a graph negative in
`normal_txn_rules_test.go` that asserts the rule's own error, so deleting a
rule fails a test. Clauses were checked by hand mutants in review rounds 1
and 2: every clause mutant found there now fails its own case, except the
`Adopted` ID clause of G-T7, which only a graph with two transactions can
reach and which no test pins yet.

Not checked yet (gaps for SN22/SN23/SN24): that `TxnAffinity.Previous` names a
protected copy; that an ABORT `TxnInstall` comes from a participant volume;
that a phase grant and a kind 3 grant never share an operation UUID or a
`RequestID` (SN22/SN23); gap-free serial chains beyond the typed
`Predecessor` and one grant per slot (as for kind 3); that a CLOSED session's
claims are all terminal and retired beyond the repeated floor; that `Terminal`
results are protected; the semantics of `TxnAffinity.Sources` and
`Predecessors`; credential agreement between `Authorizations` and
`Credentials`; and that A verified the RESULT_ACCEPT, which no frame records.
