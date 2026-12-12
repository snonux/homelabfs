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

The exact successor2PC phase/grant/source schemas follow the `hz3` transaction
contract in `8w3` transaction API/shared-home/closure integration, including its
transaction-specific checkpoint/GC extensions. General retention/checkpoint/
resync and source-release lifecycle belong to `8r3`; snapshot/barrier/restore
belongs to `or3`, and canary backup to `nv3`. `rw3` must retain exact emergency
protection/loss namespaces when composing sources, and `rr3` must define explicit
legacy-reader/whole-unit upgrade and source import gates. These tasks may require
additional versioned records rather than casting an existing ref or silently
extending one of the closed3.0 kinds. `4r3` supplies ordinary protocol dispatch,
sync/retention assertions and publication integration; none is active here.

The bounded `segment.OriginSource` seam uses exclusive immutable files at
`origin-v3/<cluster>/<volume>/<generation>/<configuration>/e<epoch20>/
<origin>/<journal-incarnation>/s<sequence20>.hfsn`. It starts at 1, checks exact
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
fails closed. Sealed-instance frames are not resynced, because their seal
was written only after they were synced; seals and open-instance frames are
resynced. A forward cursor streams the exact original frames across instances
within the verified prefix. It starts at sequence 1 or resumes after an exact
`NormalRef` (stream, sequence and hash), and returns end-of-stream when it has
caught up. It never advances any delivery, durability or retention frontier.
Private synced parents and exclusive external access are preconditions. A
failed or partial frame or seal write is preserved, poisons that writer, and
blocks reopen. No automatic repair, deletion, retention, GC (owned by `8r3`)
or production path is implemented. Existing v1 segment files and readers
remain untouched.

## Transport and observation seams

`HFSNCAP` plus NUL, then journal/protocol/control/recovery:u16 each exactly3,
then features:u64 exactly1 forms the exact24-byte normal capability descriptor.
Any missing/unknown version or feature fails. This is an indivisible future
upgrade binding; no current Endpoint advertises, negotiates or installs it.
The R01 addendum keeps `features` = 1 for these representation helpers and
requires `features` = 3 for a runtime Endpoint
([control bodies](#control-bodies-r01-addendum)).

The opt-in normal transport representation uses the existing144-byte envelope
field layout with protocol3.0 and exact normal creator bytes as its body.
DATA uses live/bulk classes; ACCEPTED/PROGRESS/STATUS_REPLY use control. Other
tags are rejected by this typed-frame seam. Its source/source-incarnation remain
the authenticated forwarder identities; original creator refs stay in the body.
Actual socket authentication, current-incarnation/authority checks, ordered
protocol dispatch and full graph retention remain mandatory runtime gates.

The separate representation-only admin observation has the exact canonical
JSON fields `version:3`, `normal_publication:false`, `frontier:<base64 complete
normal frontier record>` in that order. It has the existing16KiB admin bound and
rejects duplicates, aliases, nulls, unknown keys, trailing values and alternate
noncanonical spellings. It is not emitted by the current admin1.0 server.

## Control bodies (R01 addendum)

Status: specified by task `ny4`/R01 on 2026-12-12; not implemented (R02).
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

The per-kind field rules:

- A field that a kind does not use must be zero or absent.
- `Durable` is O's assertion and binds `MemoryAcceptance.DurableThrough`. Like
  an acceptance, it is not proof that the sync happened or that bytes still
  exist after an unknown crash.
- `NormalFrontier` progress reports stay observations; they never stand in for
  `Durable`.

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
