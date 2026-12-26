# Journal records and segments, part 1 of 3: Bytes, frames, shared schemas and redo

> **What:** part 1 of 3 of
> [Journal records and segments](../Journal-format.md), lines 35-395 of the
> old single file, moved unchanged except rebased links (task v55). **When:**
> for byte conventions, the frame header and checksum, shared schemas and
> exact redo and mutations. **Sections:** Byte conventions and limits; Frame
> header and checksum; Shared schemas; Exact redo and mutations. This summary
> is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Byte conventions and limits

All integers, including lengths and stored checksums, are big endian. `u8`,
`u16`, `u32`, `u64` are unsigned fixed-width integers; `i64` is two's complement.
There are no native structs, pointers, varints, alignment bytes or implicit
terminators. `uuid` is 16 bytes in displayed UUID byte order, never a string or
host-endian GUID. Required identities are nonzero. Recovery generation and
configuration IDs are UUIDs; epochs, terms, revisions and sequence numbers are
u64 and never wrap. Sequence zero denotes an empty prefix only, never a frame.

The following notation is normative: `A || B` concatenates encodings in the
listed order; `bytes[N]` is exactly N raw bytes; `blob` is `u32 length || bytes`;
`array<T>` is `u32 count || T...`; `optional<T>` is `u8 present` followed by T
only when present is 1. Booleans/presence accept only 0 or 1. Every schema lists
fields in wire order. Every byte must be consumed; trailing fields, padding,
unknown enum values, duplicate keys and reserved nonzero bits are errors.
No optional field can be inferred from a zero UUID. Hashes are 32 raw SHA-256
bytes of the exact stored bytes specified, never of a decoded/re-encoded value.
SHA-256 uses its standard byte result; all-zero hashes are not sentinels.

Version 1.0 has these hard bounds; admission profiles may lower them:

| Value | Inclusive limit |
|---|---|
| Complete frame | 8,388,608 bytes (8 MiB), including header/checksum |
| Generic blob; evidence bundle's total embedded frame bytes | 4,194,304 bytes |
| Write data per mutation | 1,048,576 bytes; nonempty |
| Name component | 1..255 bytes, excluding NUL, slash, `.` and `..` |
| Symlink text | 1..4096 bytes, excluding NUL; not normalized or followed by replay |
| Path | 1..256 components, at most 16,384 component bytes |
| Principal subject | 1..1024 bytes |
| Supplementary groups | 1024 distinct u32 values |
| Closure/participant/authority/dependency vector | 64 groups |
| Entry/object/parent/ledger edits per redo | 256 of each |
| Added/removed references per ledger edit | 256 of each |
| Any array without a smaller type-specific limit | 4096 elements |
| Reference count and regular-file nlink | 4096 per object in this initial profile |
| Evidence frames, pin/reference/replacement lists | 4096 per list |
| External artifact | 1,073,741,824 bytes; additional admitted capacity limits apply |
| Regular-file size, offsets and offset+data length | 0..2^63-1 |
| Segment | 268,435,456 bytes including OPEN, SEAL and checksums |

Do checked arithmetic before allocation or offset advancement. Check total
remaining bytes, minimum element sizes and each per-type bound before allocating
an array; a permitted count alone is not an allocation budget. Bound cumulative
nested bytes and counts by the complete enclosing frame too. No compression,
fragmentation, external write-data references or indefinite-length objects exist
in 1.0. Split a large ordinary write into separately acknowledged returned ranges;
an atomic namespace operation that cannot fit is rejected before admission.
Never truncate an admitted redo/evidence set to fit. Full catalogs are external
checkpoint artifacts, rather than one unbounded journal record.

Names, symlink text, principal subjects and paths preserve exact bytes, case and
Unicode spelling. No normalization occurs. Structured IDs and arrays are binary;
the base64 conventions for JSON backing manifests do not apply to these frames.
Arrays that represent sets are strictly sorted by the complete encoded key,
with no duplicates; ordinary positional arrays explicitly say otherwise. Numeric
sorting is equivalent to byte sorting for these big-endian unsigned keys.

## Frame header and checksum

Disk and replication transfer use the identical frame bytes. Transport sessions
must independently authenticate/authorize peers and bind configuration and
incarnation; a checksum is not authentication. A transfer receiver enforces the
same limits before buffering. Network receipt never repairs or reorders a disk
stream implicitly.

| Offset | Bytes | Field |
|---:|---:|---|
| 0 | 8 | Magic `48 46 53 4a 52 45 43 00` (`HFSJREC` then NUL) |
| 8 | 2 | Major = 1 |
| 10 | 2 | Minor = 0 |
| 12 | 2 | Header length = 144 |
| 14 | 2 | Record kind from the tables below |
| 16 | 4 | Flags = 0 |
| 20 | 4 | Total frame length = 148 + payload length |
| 24 | 4 | Payload length |
| 28 | 4 | Reserved = 0 |
| 32 | 16 | Volume UUID (the group owning this stream) |
| 48 | 16 | Recovery-generation UUID |
| 64 | 16 | Configuration UUID |
| 80 | 8 | Ownership epoch |
| 88 | 8 | Sequence, starting at 1 for each generation/configuration/epoch stream |
| 96 | 16 | Operation UUID: stable internal retry identity, chosen once by owner |
| 112 | 16 | Sender daemon incarnation UUID |
| 128 | 8 | Owner-selected observation timestamp, signed Unix seconds |
| 136 | 4 | Observation timestamp nanoseconds, 0..999,999,999 |
| 140 | 4 | Reserved = 0 |
| 144 | payload length | Typed payload |
| 144 + payload length | 4 | CRC32C of bytes `[0, 144 + payload length)` |

CRC32C is Castagnoli, reflected polynomial `0x82f63b78`, initial register
`0xffffffff`, reflected byte input, final XOR `0xffffffff`. Its check value for
ASCII `123456789` is `0xe3069283`. The stored result is a big-endian u32.
Length, magic, identity, kind and all payload bytes are covered; the checksum
field itself is excluded. SHA-256 references include the complete frame,
including this checksum. Validate the fixed prefix/lengths before allocating or
using identities, then checksum, schema, and stream/protocol invariants.

The timestamp is diagnostic, chosen once and retained on retransmission. It is
neither apply time, ordering, lease expiry nor recovery authority. Metadata times
are exact separate after-images below. Operation UUID identifies an internal
command across retries; per-record position and exact frame bytes identify a
record. Several records for one command can share its operation UUID. Anchored
application identity is carried explicitly in transaction payloads, not compressed
into this UUID. Duplicate position requires identical complete bytes. Reuse of
an operation identity with inconsistent command contents is a protocol error.

Unknown major/minor/header length/kind/mandatory feature is an unsupported format:
stop before replay/serving and preserve bytes. There are no skippable unknown
records or extension tags in 1.0. Never rewrite, downgrade, format-on-open or
scan past such a record. A future upgrader must be explicit, gated, retain the
old recovery unit and account for every replica/snapshot reader. Identical
on-wire framing does not make an unknown version negotiable as 1.0.

## Shared schemas

The capitalized types below are reusable exact encodings, not Go serialization.
`Position = volume:uuid || generation:uuid || configuration:uuid || epoch:u64 ||
sequence:u64`. A zero sequence is permitted only for a prefix position with a
known history. `FrameRef = stream_kind:u8 || reporter:optional<uuid> ||
reporter_incarnation:optional<uuid> || position:Position || frame_sha256:bytes[32]`
refers to a nonzero sequence. Stream kind 1 (owner) requires both optionals absent;
kind 2 (reporter evidence) requires both present. References to mutation,
claim/bind/begin, prepare/decision/install/complete, fence, checkpoint and retention
records require kind 1; ACCEPT/PROMISE/TAIL_REPORT require kind 2. Every other
reference list permits the required kind of its referenced record. Sort FrameRef
sets by `(stream kind, reporter, incarnation, Position)` ignoring the hash for
key equality; unequal hashes at one key are corruption. `Vector = array<Position>` sorted by volume UUID, one entry
per group. A vector never collapses separate epochs or configurations into a
single maximum number. Older-history dependencies require separate FrameRefs.

`ObjectID = home:uuid || allocation:uuid`. It is never recycled. Parent directories,
source/replacement objects, payload targets and ledger edits use this ID, never
native inodes or resolved paths. All descendants of a moved directory retain
homes. The frame's volume must own every edit in its local Redo; references to
objects in other homes are allowed and require the dependency closure.

`Time = seconds:i64 || nanoseconds:u32`, nanoseconds below 1,000,000,000.
`Principal = realm:uuid || subject:blob`. Realm identifies the authentication
namespace; subject is its immutable canonical principal identifier. The trusted
authenticator defines it before request admission. Numeric execution credentials
are separate: `Credentials = uid:u32 || gid:u32 || groups:array<u32>` (sorted).
A changed credential set never changes a previously claimed request identity.

`RequestID = principal:Principal || anchor:uuid || session_nonce:uuid || number:u64`.
Numbers start at 1; the session key omits number. `Endpoint = namespace_volume:uuid
|| view:uuid || components:array<blob>`, with the path bounds above and ordered
components. View policy determines authorized traversal; it is not a host path.
`OriginalRequest = api_version:u16 (=1) || id:RequestID || operation:u8 (1 rename,
2 link) || source:Endpoint || destination:Endpoint || replacement:u8 (1 replace,
2 no_replace for rename; 2 for link) || expected_source:optional<ObjectID> ||
expected_source_parent_revision:optional<u64> || expected_source_name_revision:
optional<u64> || expected_destination_parent_revision:optional<u64> ||
expected_destination_name_revision:optional<u64>`.
Version 2 (r15) ends with `|| expected_source_parent:optional<ObjectID> ||
expected_destination_parent:optional<ObjectID>`. It exists in control kind 40 and
`TxnClaim` only; a RequestDocument holds version 1.
Present parent revisions must be nonzero. Present name revisions may be zero
(the virgin absent EntryState); presence 1 plus zero is distinct from absence 0.
Canonical request bytes are this exact encoding. Digest = SHA-256 of those bytes.
Deadlines, routing hints, newly resolved IDs/revisions and execution credentials
are excluded. Retry compares exact OriginalRequest bytes as well as digest,
before any path resolution. The anchored principal in those bytes must match
the authenticated request identity.

Ordinary operations touching foreign homes use this same protected anchor and
two-phase machinery internally, without extending the public Rename/Link API.
`Intent = mutation_kind:u16 || arguments:<mutation kind schema below> ||
selected_metadata:array<ObjectEdit>` includes every globally selected metadata
after-image, sorted by ObjectID (at most 256), including expected old revision.
It excludes namespace/ledger/parent Redo, authorization and dependencies; it does
not exclude the requested values or metadata needed to reconstruct the command. `InternalRequest = internal_version:u16 (=1)
|| id:RequestID || namespace_volume:uuid || view:uuid || intent:Intent`.
It preserves the service's already resolved stable intent for an ordinary native
request, including requested creation mode/umask, explicitly selected SETATTR
values, chosen append offset/accepted bytes and all resulting metadata. Select
automatic times, ownership inheritance, parent metadata and special-bit effects
once before protecting an internal claim (or an application REQUEST_BIND).
No such value may be invented or resampled while preparing/recovering that claim.
Different requested values remain different internal canonical bytes even when
umask or an induced metadata rule happens to produce the same final mode. The service uses a
protected internal session and stable request number at an immutable anchor;
this grants no exactly-once promise to a new application syscall after restart.
`RequestDocument = class:u8 || original:<class schema>`: class 1 OriginalRequest,
class 2 InternalRequest. Application digest remains SHA-256 of OriginalRequest
alone (the public canonical byte form); internal digest is SHA-256 of the exact
ASCII bytes `HOMELABFS-INTERNAL` then NUL then InternalRequest bytes. The stored
class is immutable and part of claim equality. Internal duplicates compare exact
canonical internal bytes. The same retention, claim-before-effects and anchor
recovery requirements apply. A Binding's class/digest is checked against its
claim; an internal request can never be routed to the public Execute decoder.

`Authority = volume:uuid || generation:uuid || configuration:uuid || epoch:u64 ||
owner:uuid || partner:uuid || members:array<uuid> || coordinator_term:u64 ||
owner_incarnation:uuid || partner_incarnation:uuid`.
Members are sorted admitted storage-node UUIDs, initially exactly three; owner
and partner are different members. Emergency mode is not encoded by a missing
partner. It requires a separately authorized configuration/protocol version.
An authority vector is `array<Authority>` sorted by volume, at most 64. All
members of a transaction closure have compatible membership/owner/partner.
Epochs/configurations may differ across groups. A frame's sender incarnation
must be the authorized sender for its role; a receipt reporter is not the owner.

`AffinityRef = closure:uuid || manifest_version:u64 || manifest_sha256:bytes[32]`.
The hash is of the canonical AFFINITY payload. `Visibility = affinity:AffinityRef
|| generation:u64`. Versions/visibility generations start at 1 and do not wrap.
`Authorization = object:ObjectID || object_revision:u64 || view:uuid ||
policy_revision:u64 || credentials:Credentials` records the fresh permission
inputs used at admission; lists are sorted by `(object, view)`.

`Artifact = kind:u16 || artifact_id:uuid || length:u64 || sha256:bytes[32]`.
Kinds are 1 catalog, 2 data manifest, 3 paired snapshot manifest, 4 checkpoint
replacement manifest, 5 external fence attestation, 6 authority authorization, 7 cache-barrier attestation.
They identify immutable private files fetched by validated identity and hash,
never an arbitrary pathname/URL. Their own versioned schemas must validate;
a hash is not evidence of semantics. Catalog/data/backup file codecs remain
follow-on work under Backing-store; unknown codecs or missing referenced files
block serving/retention. This does not define an opaque transaction blob: all
transaction redo, requests, results and decision acceptance are typed here.

`Evidence = frames:array<blob>` contains complete frames, sorted by the full
stream key just defined, one per key; max 4096 frames and 4 MiB total
frame bytes. Embedded frames validate independently and MUST NOT contain another
Evidence field, even an empty one, or structural OPEN/SEAL records. Evidence
kind is derived from its known record kind; reporter identity is read from its
required payload fields and must match header incarnation and its FrameRef.
Consequently bundles cannot recurse. A record
that requires evidence carries direct known frames plus FrameRefs to any other
transitively required evidence already protected in retained history/checkpoints.
Before protection/replay, resolve the entire referenced graph with a bounded
visited-position set and verify hashes, history and contents. Missing/cyclic,
conflicting or over-budget dependencies block progress; no hash-only ACK.
The producer must reject oversized admission rather than omit required evidence.
Replicas may obtain the graph through bounded catch-up before acknowledging.
An Evidence bundle conveys records, not their commitment automatically.

`DecisionID = coordinator:uuid || coordinator_generation:uuid ||
coordinator_configuration:uuid || coordinator_epoch:u64 || request:RequestID ||
term:u64`. `DecisionRef = id:DecisionID || decision:FrameRef`.
`PrepareRef = participant:uuid || prepare:FrameRef || redo_sha256:bytes[32]`;
prepare vectors sort by participant and cover exactly the bound participant set.
`Binding = request:RequestID || request_digest:bytes[32] || affinity:AffinityRef ||
coordinator:uuid || intent:Intent || participants:array<uuid> || authorities:array<Authority> ||
dependencies:Vector`. Participants are sorted and include anchor, endpoint volumes
and every touched home/closure member; coordinator is the lowest participant UUID
at initial binding and stays immutable across later joins/recovery terms. Intent
is the resolved stable operation selected once before protecting REQUEST_BIND;
it is separate from the original request digest. This preserves exact selected
objects/names/offsets even if a crash occurs after binding but before BEGIN.

`TerminalResult = status:u8 (1 committed, 2 aborted, 3 rejected) || code:u16 ||
source:optional<ObjectID> || replacement:optional<ObjectID> ||
decision:optional<DecisionRef> || committed:Vector || visibility:optional<Visibility>
|| conflicts:array<uuid>` (sorted). Code 0 = success; 1 invalid input,
2 unsupported version, 3 unsupported type/capability, 4 missing object,
5 destination exists, 6 nonempty directory, 7 permission denied, 8 read-only,
9 stale expected revision, 10 cycle/root move, 11 placement conflict,
12 unavailable authority, 13 resource limit, 14 I/O failure, 15 cancelled.
Committed requires code 0, source, decision, full committed vector and visibility;
aborted requires nonzero code and abort decision; rejected has no decision,
visibility or committed vector and proves no admission. Conflict UUIDs occur only
for placement conflict. Replacement is present only for an actual removed object.
The API's pending/indeterminate/retired responses are not terminal decision values.

## Exact redo and mutations

`Metadata = revision:u64 || type:u8 (1 regular, 2 directory, 3 symlink) || uid:u32
|| gid:u32 || mode:u16 || size:u64 || nlink:u64 || atime:Time || mtime:Time ||
ctime:Time || symlink_text:blob`. Mode has only 07777 bits. Regular sizes obey
the offset bound; directory size is 0 in this format; symlink size equals its
text length. Text is empty except for symlinks. Revisions start at 1. The service
chooses all automatic times, umask/inheritance and special-bit effects once;
followers apply exact values. Initial atime is noatime except explicit SETATTR.
Object type and symlink text cannot change after allocation.

`EntryState = revision:u64 || target:optional<ObjectID>`; absent virgin entries
have revision 0, and removed names retain a nonzero absent revision.
`EntryEdit = parent:ObjectID || name:blob || before:EntryState || after:EntryState`.
Parent is a directory. After revision = before revision + 1; edits sort by
(parent,name). `ObjectEdit = object:ObjectID || expected_revision:u64 ||
after:Metadata` sorted by ObjectID. Expected 0 means new allocation, after 1;
otherwise after revision is expected+1. A no-op has no edit, never a revision bump.
The complete expected catalog at the selected checkpoint plus ordered redo must
match; a conflicting revision is corruption, not a reason to re-resolve a path.

`Reference = parent:ObjectID || name:blob || entry_revision:u64`, sorted by
(parent,name); revision identifies the exact reference removed/added.
`LedgerEdit = object:ObjectID || expected_revision:u64 || resulting_revision:u64
|| expected_nlink:u64 || resulting_nlink:u64 || remove:array<Reference> ||
add:array<Reference>` sorted by object. Ledger revision advances by 1; 0 creates
it. Check exact removed members, absence of added keys, resulting reference set
and exact resulting nlink, never replay `nlink++`. For regular files the reference
set cardinality is nlink; for directories/symlinks it is their namespace reference
set and directory link accounting is separately reflected in Metadata/ParentEdit.
`ParentState = revision:u64 || parent:ObjectID || parent_entry_revision:u64`;
`ParentEdit = directory:ObjectID || before:optional<ParentState> ||
after:ParentState` sorted by directory. Root parent points to itself with entry
revision 0. New relation revision is 1; existing advances by 1. Directories have
exactly one parent and no namespace hard links. Complete closure ancestry checks
precede preparation; redo preserves their selected result.

`Redo = objects:array<ObjectEdit> || entries:array<EntryEdit> ||
ledgers:array<LedgerEdit> || parents:array<ParentEdit>`. Every changed object's
metadata, including parent mtime/ctime/nlink, appears as its complete after-image.
A ledger's count agrees with its metadata when that count changes. Every entry
addition/removal has a matching home-ledger delta, including foreign references;
these may occur in a different participant's Redo under the same decision.
Directory moves include old/new parent accounting and the moved directory's
ParentEdit. Resulting object/ledger/link states are checked across all participants
before visibility. Admission treats all affected homes as dependencies even for
an ordinary request issued through one mount. Objects are not physically deleted
by logical unlink/replacement. Redo SHA-256 covers the exact encoded Redo.

`Mutation = intent:Intent || redo:Redo ||
authorizations:array<Authorization> || dependencies:Vector`.
All argument ObjectIDs are resolved once under admission locks. The redundant
operation intent and exact redo MUST agree. Its local Redo.objects is exactly
the Intent.selected_metadata subset whose ObjectID home equals header volume;
no omitted, extra or altered after-image is allowed. The full global selection
is retained in each immutable Binding/Intent, even on an anchor-only participant.
Creation has the selected new object revision 1, exact initial owner/mode/times
and required empty size/link/type state. Its times are what the origin selected: its clock, or for an
exclusive CREATE the atime and mtime of the request (an NFSv3 verifier); a reader takes them as they are. SETATTR carries every masked requested
value below; its metadata must agree with those inputs and the recorded shared
Unix policy, including induced ctime/special-bit changes. Unmasked fields remain
at their expected old values except those explicit induced effects. It is an
error to accept a WRITE
whose target after-image differs from its byte range/size semantics, for example.
The owning group stores only its local Redo. An operation requiring another home
uses the transaction records below instead of independent MUTATION commits.

| Kind | Arguments in wire order; required semantics |
|---:|---|
| 1 CREATE | `parent:ObjectID, name:blob, object:ObjectID, exclusive:u8, requested_mode:u16, umask:u16`. Regular file, absent target, new parent-home allocation, empty payload/size, new entry/ledger and metadata. Exclusive is 0/1; even nonexclusive CREATE never overwrites an existing object's identity: opening an existing object is not a new CREATE. |
| 2 MKDIR | `parent:ObjectID, name:blob, object:ObjectID, requested_mode:u16, umask:u16`. Absent target, new directory/empty entries, initial parent relation and exact parent accounting. |
| 3 SYMLINK | `parent:ObjectID, name:blob, object:ObjectID, text:blob`. Absent target, exact text in new symlink metadata, no native host symlink. |
| 4 LINK | `source:ObjectID, target_parent:ObjectID, target_name:blob`. Regular source only, absent destination, same home/identity; add exact reference/count and parent metadata. |
| 5 UNLINK | `parent:ObjectID, name:blob, removed:ObjectID`. Nondirectory recorded occupant; remove exact entry/reference, preserve payload/pins. |
| 6 RMDIR | `parent:ObjectID, name:blob, removed:ObjectID`. Nonroot empty directory; exact entry/reference/parent accounting, lifetime remains pinned as needed. |
| 7 RENAME | `source_parent:ObjectID, source_name:blob, source:ObjectID, destination_parent:ObjectID, destination_name:blob, policy:u8 (1 replace/2 no_replace), replaced:optional<ObjectID>, noop:u8`. Record both old states, removed replacement and exact link/parent/ancestry changes. A regular same-object replacement or identical name is explicit no-op with empty Redo and empty selected_metadata; no guessed new occupant. Validate type compatibility, empty directory replacement, root/cycle prohibitions. |
| 8 WRITE | `object:ObjectID, offset:u64, data:blob`. Regular file, exact nonempty accepted range; resulting size = max(old size, offset+length), exact metadata including set-ID effects. Append is resolved to this offset at admission, never append during replay. |
| 9 TRUNCATE | `object:ObjectID, size:u64`. Regular file, exact result; extension yields zero bytes, shrink does not change identity or double-decrement anything. Record exact metadata. |
| 10 SETATTR | `object:ObjectID, mask:u16`. Bits 0 mode, 1 uid, 2 gid, 3 atime, 4 mtime; nonzero, other bits zero. After mask, encode exactly the fields whose bits are set, in ascending bit order: `mode:u16`, `uid:u32`, `gid:u32`, `atime:TimeSelection`, `mtime:TimeSelection`. Unset fields occupy no bytes. Requested values and complete selected resulting Metadata are both bound in Intent; the latter includes all induced ctime/special-bit changes. Size changes use TRUNCATE. No host-credential substitution. |

Creation requested_mode permits only 07777 bits; umask permits only 0777.
Compute the selected mode/UID/GID under the shared creation/inheritance rules
from those exact inputs and captured credentials/policy, before immutable claim
or binding. Record it in selected_metadata, never recompute it under replay
credentials. SYMLINK has no syscall-supplied mode; its fixed 0777 mode, exact
text and initial metadata are still selected and bound before preparation.
`TimeSelection = source:u8 || value:Time`: source 1 explicit timestamp, 2 now.
For now, value is the one exact owner-selected time chosen before claim/binding;
replay never samples a clock. An omitted timestamp uses an unset mask bit and
has no value. SETATTR mode/UID/GID and both timestamp source/value choices are
therefore distinguishable in canonical bytes independently of their after-images.

Fallocate, hole punching, zero-range allocation, device/FIFO/socket creation,
xattrs and ACLs are unsupported in 1.0 and fail before admission with an explicit
capability error. There is no fallocate record that a reader may guess is WRITE
or truncate. Adding one requires a new understood version and exact allocation,
zero-read, size, replay and capability semantics. Reads, locks, close/flush and
noatime reads are not mutations; pin/release and explicit sync barriers have
records below. No local metadata path has a weaker acknowledgement rule.

