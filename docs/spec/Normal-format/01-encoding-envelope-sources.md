# All-origin normal format 3.0, part 1 of 3: Encoding, envelope, kind registry, sources and seams

> **What:** part 1 of 3 of
> [All-origin normal format 3.0](../Normal-format.md), lines 18-408 of the old
> single file, moved unchanged except rebased links (task v55). **When:** for
> canonical field encoding, the envelope and creator identity, the kind
> registry (X01), order and protection, sources and the loss recovery record,
> and the transport and observation seams. **Sections:** Canonical field
> encoding; Envelope and creator identity; Order, origin durability and
> protection; Sources, recovery and local storage seam; Transport and
> observation seams. This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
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
[SN20 addendum](03-placement-and-transaction-kinds.md#transaction-kinds-40-to-54-sn20-addendum) are a separate graph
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
| 14–15 | in use | R17 (`LifetimeReport`, `LifetimeSeal`) | 1; a report [with a floor](../Takeover/20-return-above-a-floor.md) 6 | `record/normal_lifetime*.go` |
| 16 | hole | RC01 reserved it; RC01 adds no promise kind | — | never reallocated |
| 17–18 | in use | RC02/RC12 (`ForwardedReport`, `TransitionManifest`) | 1 | [Transition kinds](02-control-async-release-transition.md#transition-kinds-17-and-18-rc02-addendum) |
| 19 | in use | RC04/RC17 (`LossRecovery`) | 2 | [Loss recovery](#loss-recovery-record-rc04-addendum) |
| 20–23 | reserved; 20–21 specified | `lz3` preferred-owner placement (SN14) | next free | [Placement kinds](03-placement-and-transaction-kinds.md#placement-kinds-20-23-sn14-addendum) |
| 24–26 | in use | `or3` snapshot barrier and restore (`SnapshotBarrier`, `SnapshotHoldAck`, `BackupRelease`; SN08 spec, registered by `bb5`) | 4 | [Backup policy](../Backup-policy.md#normal3-records-kinds-2426) |
| 27 | reserved | `or3` snapshot barrier and restore | next free | — |
| 28–29 | in use | `nr3` joint placement transition (EM20: `PlacementTransition`, `PlacementReadiness`) | 3 | [Placement transition kinds](03-placement-and-transaction-kinds.md#placement-transition-kinds-28-and-29-em20-addendum) |
| 30–31 | unassigned | — | — | — |
| 32–33 | in use | RC05/RC18 (`SourceRelease`, `ReplicaPolicy`) | 2 | [Release, anchor, policy](02-control-async-release-transition.md#release-anchor-policy-and-staging-rc05-addendum) |
| 34 | in use | `r15` (`PartnerKept`: what a partner had in memory, before its report for a takeover) | 8 | [Transactions, part 16](../Transactions/16-the-takeover-of-a-daemon.md) |
| 35 | in use | `r15` (`SequencerJournals`: a partner has every frame of the journals of a sequencer whose launch is over) | 9 | [Transactions, part 19](../Transactions/19-the-disk-of-the-lost-node.md) |
| 36–39 | unassigned | — | — | — |
| 40–53 | in use | `8w3` cross-volume transactions (SN20; codec SN21) | 3 | [Transaction kinds](03-placement-and-transaction-kinds.md#transaction-kinds-40-to-54-sn20-addendum) |
| 54 | reserved | `8w3` anchor retirement (SN20), no layout yet | — | [Transaction kinds](03-placement-and-transaction-kinds.md#transaction-kinds-40-to-54-sn20-addendum) |
| 55 | reserved | `8w3` cross-volume transactions, spare | — | — |
| 56–65535 | unassigned | — | — | — |

Rules:

- An owner allocates only inside its own range. A task that needs more
  numbers extends this table in its own change with an unassigned range; it
  never takes a neighbour's range or a hole.
- A reserved or unassigned tag fails validation as an unknown kind until its
  owner defines it, as the RC04 numbering rule requires. `NormalRef.Kind`
  (`enum=1:53` since SN21) widens when a kind above 33 lands; the codec's kind
  iteration keeps skipping holes.
- The minor is not fixed here: each owner takes the next free minor when its
  codec lands, and kinds landing in one release may share it.
- Emergency 2.0 keeps its own `HFS2OBJ` numbering and needs no range here.
  `HFSNCTL` control kinds (1–17 in use, of them 12 `SnapshotAsk` and 13
  `SnapshotAnswer` by bb5, 14 `EarlierDataChecked` and 15–17 client barriers
  by 9d5; 20 `PlacementSummary` and 23
  `PlacementAck` in use (W6, q15); 21–22 assigned by SN14; 32–33 assigned; 40–46
  the transaction request bodies in use (r15)) and
  `HFSNOBJ` object kinds
  (1–2 in use) are separate number spaces and are not reserved by this table.
- The legacy v1 transaction records of `internal/transactions` live in the
  v1.0 envelope; the 8w3 range here is a separate normal3 allocation.

**Retention categories on the wire.** `retention.Category` is a local
enumeration whose numbers differ from the E4 tags of
[Checkpoints](../Checkpoints.md#e4-all-origin-retention-grant-categories) and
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
of the [RC01 addendum](../Takeover.md#graph-rule-for-promise-monotonicity-p4):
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
[SN20 addendum](03-placement-and-transaction-kinds.md#transaction-kinds-40-to-54-sn20-addendum). General retention/checkpoint/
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
[anchor](02-control-async-release-transition.md#release-anchor-policy-and-staging-rc05-addendum) once a prefix was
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
([RC17 decisions](../Takeover.md#rc17-implementation-decisions)).
*Decided 2026-12-12 under the owner's delegation; the owner may override.*
Semantics, command and step list are in
[Takeover](../Takeover.md#full-cluster-restart-evidence-report-and-accept-loss-rc04-gr3).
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
runtime Endpoint; [control bodies](02-control-async-release-transition.md#control-bodies-r01-addendum)). The codec
also knows 7, 15 and 18 ([Transport](../Transport.md)), which no key offers. Any missing
or unknown version, and any other `features` value, fails. This is an
indivisible upgrade binding; only a runtime normal Endpoint (`transport.Config.Normal`,
off by default, task 135) advertises and negotiates it, with features 3
([Transport](../Transport.md#runtime-normal-sessions-task-135)). The transport codec helpers accept 1 or 3 for the `HFSNREC`
typed-frame seam below; tag 22 and the runtime HELLO require 3
([Transport](../Transport.md#normal-control-carriage-r01-addendum)).

The opt-in normal transport representation uses the existing144-byte envelope
field layout with protocol3.0 and exact normal creator bytes as its body.
DATA uses live/bulk classes; ACCEPTED/PROGRESS/STATUS_REPLY use control. These
four are the only tags that carry `HFSNREC` bodies. The same 3.0 envelope also
carries tag 22 CONTROL with `HFSNCTL` bodies and the runtime HELLO/HELLO_OK
([Transport](../Transport.md#normal-control-carriage-r01-addendum)); every other
tag is rejected. Its source/source-incarnation remain
the authenticated forwarder identities; original creator refs stay in the body.
Actual socket authentication, current-incarnation/authority checks, ordered
protocol dispatch and full graph retention remain mandatory runtime gates.

The separate representation-only admin observation has the exact canonical
JSON fields `version:3`, `normal_publication:false`, `frontier:<base64 complete
normal frontier record>` in that order. It has the existing16KiB admin bound and
rejects duplicates, aliases, nulls, unknown keys, trailing values and alternate
noncanonical spellings. It is not emitted by the current admin1.0 server.

