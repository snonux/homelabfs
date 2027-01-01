# All-origin normal format 3.0, part 2 of 3: Control bodies, vector, R12, RC05 and kinds 17-18

> **What:** part 2 of 3 of
> [All-origin normal format 3.0](../Normal-format.md), lines 409-777 of the
> old single file, moved unchanged except rebased links (task v55). **When:**
> for the R01 control bodies, the independent literal vector, async delivery
> (R12), release, anchor, policy and staging (RC05) and transition kinds 17
> and 18 (RC02); and for the transaction request wire (r15, added later).
> **Sections:** Control bodies (R01 addendum); Transaction request bodies (r15); The
> one order of A and B (r15); Independent
> literal vector; Async delivery: replica copies and receiver checkpoints
> (R12); Release, anchor, policy and staging (RC05 addendum); Transition kinds
> 17 and 18 (RC02 addendum). This summary is not normative; the text below
> decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Control bodies (R01 addendum)

Status: specified by task `ny4`/R01 on 2026-12-12. Representation codec
implemented by task `oy4`/R02 (`EncodeControl`/`DecodeControl` in
`internal/journal/record`); no runtime sends or acts on these bodies.
Decided 2026-12-12 under the owner's delegation; the owner may override. The
reasons and the phase mapping are in
[Replication protocol](../Replication-protocol.md#message-schema-addendum-r01-gaps-g-01-and-g-13).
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
capability has feature bit 1 (see [Transport](../Transport.md#normal-control-carriage-r01-addendum)).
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
| 11 `FormationVote` | `Formation uuid` (valid); `Manifest Hash` (SHA-256 of the formation manifest's JSON, nonzero); `Phase u8 min=1 max=2` (PREPARED=1: a member other than A to A; COMMITTED=2: A to a member). Added by task z45 (W1); its origin is the header's `Sender`, which the transport binds to the authenticated session; it names no member ([Replication protocol](../Replication-protocol.md#authenticated-formation-w1-z45)) |
| 12 `SnapshotAsk` | `Nonce uuid` (valid); `Op u8 enum=1:4` (FETCH=1, STORE=2, DECIDE=3, DECIDE_RELEASE=4); `Index u64` (FETCH: item number; STORE: how many items B must hold); `Item u8 max=3` (RECORD=1: an exact kind 24–26 frame, DECISION=2: `Epoch u64 min=1; Authority Hash; End SnapshotBarrier` with a terminal phase, RELEASE_DECISION=3: `Epoch u64 min=1; Authority Hash; Release BackupRelease`; STORE only); `Body bytes max=983040` (STORE; DECIDE: a DECISION; DECIDE_RELEASE: a RELEASE_DECISION). A to B, tasks bb5 and ab5 ([Backup policy](../Backup-policy.md#records-in-as-stream-and-on-b-bb5)) |
| 13 `SnapshotAnswer` | `Nonce uuid` (the ask's); `State u8 enum=1:4` (OK=1, END=2: no such item, BUSY=3: not done, for any reason, LOST=4: B's book lacks records that B's streams let go; only a STORE was done, and B confirms nothing); `Count u64` (items B holds or was told of); `Item u8 max=3` and `Body bytes max=983040` (the fetched item). B to A |
| 14 `EarlierDataChecked` | `Rule u8 min=1 max=7`. A node to A, after its READY: before it installed the header's authority it read its own journal root, and found nothing of the authority's volumes that is of another authority. Rule 1 is the scan of task 9d5, slice 6a ([design](../../design/Core-client-io.md#never-an-empty-volume-over-earlier-data-6a-built)). Rule 2 (9b5) is the same scan by a node with `all_origin_snapshot_checkpoints`, rule 3 with that key and `all_origin_client_io`, or with `all_origin_snapshot_holder` and `all_origin_checkpoints`. 4 is added if the node's `cluster.json` says that its journals may hold phase slots; only an A with runs asks for it ([D1](../Transactions/06-one-order-joining.md)). A node that did not look sends nothing; it, and one whose rule is not A's own, A counts as not checked |
| 15 `BarrierRequest` | `Operation uuid`, `Origin OriginStream`, `Scope u8 enum=1:4` (file, data, directory or volume). O to A |
| 16 `BarrierCut` | `Operation uuid`, `Body NormalBarrier` (kind 8 payload). A to O |
| 17 `BarrierDone` | `Operation uuid`, `Barrier *NormalRef`, `Code u16 max=20` (fsapi result). A to O |

The per-kind field rules:

- A field that a kind does not use must be zero or absent.
- `Durable` is O's assertion and binds `MemoryAcceptance.DurableThrough`. Like
  an acceptance, it is not proof that the sync happened or that bytes still
  exist after an unknown crash.
- `NormalFrontier` progress reports stay observations; they never stand in for
  `Durable`.
- Client barriers (9d5) require both peers to enable them, a READY session,
  a remote O with ORIGIN and A with both SEQUENCER and MEMORY. The three
  controls use Live. Older builds refuse these controls. The request names
  the sender's stream in the installed authority.
- Each scope covers all volumes at one selected cut of the installed
  sequencer. Kind 16 carries that authority, O's stream and A as recipient.
  Its result fields are zero or empty. The certificate and sources name
  installed histories. Each source names its last frame's creator as holder.
  The same rules apply to the live kind 8 DATA that O sends A, where
  the body must also name the frame's exact stream. O sends the matching
  `Durable` on Control. The historical kind 8 encoding is unchanged.
- Success names O's kind 8 frame, except that an empty cut succeeds with
  no frame. A refusal has a nonzero code and no frame. O checks the
  operation and the ref against its own pending barrier.

**Encoding details fixed by R02** (narrowest canonical choice where the table
left one open; decided 2026-12-12 under the owner's delegation, the owner may
override). The header is 128 bytes and the kind tags are 1–10 in table order (z45 added
tag 11 `FormationVote` after them, bb5 tags 12 and 13, 9d5 tags 14–17; tags 1–10 and their bytes are unchanged).

- `ControlHeader`: `Sender.Node` differs from `Receiver.Node`.
- `SessionManifest`: `Capability` is exactly a runtime descriptor (`features`
  = 3, or 7 since r15), never the representation descriptor; the receiver refuses
  one that is not the session's. `Visible` is no newer than
  `Selected` (the `NormalFrontier` cut rule). `Unresolved` holds only grant refs
  and `Retained` only acceptance refs. Ref sets sort by (stream, sequence).
  `Sources` was always empty before 2026-12-31. Now it names the first frame of the
  sender's own journal (`Through` 1), if this launch wrote it. Older nodes ignore it.
  A node that names its own takes a `NormalFrontier` as PROGRESS that is older than one it has,
  and the `NormalBarrier` of a barrier whose session ended, on a later one before its `Cancel`.
  Since 2027-01-01 the writer's own `SourceRelease` and `OriginOpen` go as PROGRESS too. They confirm nothing; the peer only keeps them to fill
  its copy. A build before that ends the session over one, so one launch gets the same one in at most five sessions.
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
  on success LOOKUP returns `Object` and `Attr`, GETATTR returns `Attr`,
  READ returns at most `Length` bytes of `Data` and `EOF`, ACCESS returns
  nothing and READLINK returns nonempty `Data`.
- Ordinary READDIR returns `Entries` and `EOF` with every cookie after the
  request cookie. Setting bit 63 of the READDIR cookie explicitly requests
  a page with directory `Attr`. The low 63 bits count names already passed
  in raw name order, starting at zero. Each entry increments the cookie by
  one, preserving bit 63. Only the last page may be empty. `Data` carries
  the serving generation (16 UUID bytes) followed by one byte per entry in
  order (regular 1, directory 2, symlink 3). The layout of tags 9 and 10
  stays unchanged. Earlier servers refuse nonzero cookies with `Unsupported`.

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

## Transaction request bodies (r15)

Status: codec, session gate and A's refusal implemented by task r15,
2026-12-24; **no key offers the kinds and no transaction service answers
them**. The decisions behind them, and what is still missing, are in
[Transactions, part 4](../Transactions/04-request-wire-decisions.md). Each choice is *decided 2026-12-24 under the owner's delegation; the
owner may override.* They carry `fsapi.TransactionService` between the node O
that took a request and the sequencer A. A `Request` with a transaction
document stays `UNSUPPORTED`. The kinds are numbered in the control space only;
the record kinds of the same numbers are unrelated.

| Kind | Body after `ControlHeader` |
| ---: | --- |
| 40 `TransactionExecute` | `Ask uuid`; `Operation uuid` (O's, for every phase grant); `Original OriginalRequest` (the exact canonical public request, version 1 or 2); `Credentials Credentials`. O to A, as 41 to 43 |
| 41 `TransactionCancel` | `Ask uuid`; `ID RequestID`; `Credentials Credentials` |
| 42 `TransactionStatus` | `Ask uuid`; `ID RequestID`; `Credentials Credentials`. Never executes anything |
| 43 `TransactionSession` | `Ask uuid`; `Op u8 enum=1:2` (REGISTER=1, RETIRE=2); `Operations []uuid` (O's; min 1, max 65, all different, in order, not sorted); `Session SessionID`; `Through u64`; `Close bool`; `Credentials Credentials`. REGISTER: `Through` 0, `Close` false, at least 2 operations. RETIRE: `Through` nonzero or `Close`, and one operation for each of the two that is set |
| 44 `TransactionAnswer` | `Ask uuid`; `ID RequestID`; `Claimed bool`; `Digest Hash`; `State u8 enum=1:6`; `Code u8 max=17`; `Stage u8 max=5`; `Uncertainty u8 max=3`; `Receipt *TransactionReceipt`; `Abort *TransactionDecision`. Answers 40 to 42; A to O, as 45 and 46 |
| 45 `TransactionSessionAnswer` | `Ask uuid`; `Session SessionID`; `State u8 enum=1:5`; `RetiredThrough u64`; `Code u8 max=17`; `Uncertainty u8 max=3`. Answers 43 |
| 46 `TransactionRefusal` | `Ask uuid`; `Kind u16 enum=40:43` (the kind of the ask); `Reason u8 min=1` (NO_SERVICE=1; a reader takes one it does not know as the same) |

`TransactionDecision = Coordinator, Generation, Configuration uuid || Epoch,
Term u64 || Record Position || Digest Hash`; the decision's request is the
answer's `ID` and is not repeated. `TransactionReceipt = Object ObjectID ||
Replaced *ObjectID || Decision TransactionDecision || Positions Vector ||
Closure uuid || Manifest, Generation u64`. State, code, stage and uncertainty
have the numbers of `fsapi`, whose `Validate` rules a whole answer; a body that
breaks them does not decode.

- **Feature.** The kinds need `HFSNCAP` feature bit 2, so `features` = 7
  ([Transport](../Transport.md#normal-control-carriage-r01-addendum)).
  On any other session neither side sends one, and one that arrives ends the
  session, as an unknown kind does with every earlier version.
- **Limits.** The body after the header is at most 49,152 bytes, checked before
  any field is read. The largest valid request has 40,251. Within it the limits of
  the field types hold (subject 1024 bytes; 256 components and 16,384 bytes per
  path; 1024 groups; 64 positions), and a count is checked against the bytes
  that are left before room for it is made.
- **Ask.** `Ask` is fresh for each message and only pairs it with its answer. The
  request's identity is its `RequestID`; repeating a request is a new `Ask` with
  the same ID. `CheckTransactionAnswer(ask, answer)` checks the same `Ask` on the
  same session in the other direction, the kind that answers it, and the same
  transaction or session ID. To an Execute an answer must also fit the request's
  bytes: a claim has their digest, `ID_CONFLICT` another one, and `UNKNOWN_ID` is
  no answer. A Cancel or Status has no request, so O compares the digest itself.
- **Refusal.** `NO_SERVICE`, or a reason the reader does not know, says that this lifetime of A did not look at the
  ask. It is no `Rejected` outcome, which would prove that nothing happened: an
  earlier lifetime of A may have decided that very transaction. O must treat the
  outcome as unknown. The refusal keeps the session.
- **Trust.** A takes principal and credentials from O, as in `Request`. The
  bodies prove no authentication of the application.

The test `TestTransactionControlLiteral` writes one `TransactionStatus` frame
down without the codec: 253 bytes, SHA-256
`0e9308ea315eff055680ebe37f533235c23fc633bcd790eaffff65fe9ff97f04`.


## The one order of A and B (r15)

Status: codec, session gate, Authorizer and the carrier's hook implemented by r15 slice 4d-2,
2026-12-24; **no key offers them**. What they are for is in
[Transactions, part 6](../Transactions/06-one-order-joining.md). *Decided 2026-12-24 under the
owner's delegation; the owner may override.* All speak of the authority in the control
header. Only the installed A and B exchange 47 and 48. Kinds 58 and 59 came on 2026-12-30, before any
key offers the feature ([Transactions, part 12](../Transactions/12-a-checkpoint-while-a-runs.md), item 15).

| Kind | Body after `ControlHeader` |
| ---: | --- |
| 47 `OrderKnown` | `Order uuid`; `Last *SelectedRef`; `Lost bool`. B to A. `Last` names a slot of the header's authority and receiver, and is absent if `Lost` |
| 48 `OrderCertificates` | `Certificates []bytes` (min 1, max 256): exact `SlotSelection` records of the header's authority and sender, each one naming the one before it as its predecessor. A to B |
| 58 `OrderStart` | `Serial u64` (min 1); `Base *hash`; `Digest hash`; `Agreed *hash`. A to another node: it made the start of a recovery at that slot. `Base` is the start that it was made from; absent: the first baseline. `Agreed` is the last start that every node keeps, absent for none; the receiver notes it first |
| 59 `OrderStartProven` | `Serial u64` (min 1); `Digest hash`: what the sender found for that slot. If it is A's digest, the sender keeps the start durably; `Below u64`: at B, its memory roles hold no slot before this one any more, else 0. Where new objects have the ID of their operation (the manifest with both keys), from each node, and it also says that its origin awaits no answer for a slot before it ([part 23](../Transactions/23-no-end-of-the-ledger.md)); `Agreed *hash`: that of the question; the sender noted this one, or a later one, as agreed. To A |

- **Feature.** They need `HFSNCAP` feature bit 3, so `features` = 15. On any other session
  neither side sends one, and one that arrives ends the session.
- **Limits.** The body after the header is at most 1,044,480 bytes (1 MiB less 4 KiB for the
  envelopes, for a daemon's connection takes no message above 1 MiB), checked before any
  field is read. A row that needs more goes out as several bodies.
- **Vectors.** `TestOrderControlVectors` builds the frames of a word, an answer, a lost word
  two certificates, two starts and a proof without the codec, and pins their SHA-256.

## The messages to a takeover participant (T6)

Kinds 49 `StepAsk`, 50 `StepAnswer` and 51 `StepRefusal` are specified in
[Takeover, part 12](../Takeover/12-participant-messages.md#the-three-messages), with their limits (`normal_step_control.go`).
A daemon with the key answers them, and nothing sends them yet. 52 and 53 are a question for the facts of a node and its answer (part 18 of Takeover); 54 and 55 are reserved. They pass only on a session with `features` = 18.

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
[protocol addendum](../Replication-protocol.md#async-delivery-obligations-r12-addendum)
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
closed segments and does not lower an open instance's checkpoint count. On an
own stream that is trimmed, a checkpoint may be written again or over the budget
([rules](../Checkpoints-W3-cleanup.md#room-for-receiver-checkpoints)), and with
`all_origin_retention` all instances share a loan of 1/32 of the stream (D7). Apart
from that, in every instance frames other than checkpoints can always use at least 3584 frames and 56 MiB,
and are refused only at the hard cap.

## Release, anchor, policy and staging (RC05 addendum)

Status: spec addendum, task `hz4` (RC05), 2026-12-12. Kinds 32/33 and the
anchor file are implemented by RC18 (task `oz4`, `record/normal_retention*.go`,
`segment/origin_source_anchor.go`); the closure checkpoint object is
implemented by RC22. RC21 implements the staging bodies as Go values
(`receiver.StageRequest`/`StageChunk`); task 4m5 implements their `HFSNCTL`
codec (`record.StageRequest`/`StageChunk`, kinds 32 and 33) on bulk. The
reasons and the protocol are in
[Checkpoints](../Checkpoints.md#release-anchored-suffix-resync-and-closure-layout-rc05-addendum)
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
[Checkpoints E2](../Checkpoints.md#e2-source-release-record-and-stream-anchor).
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
[Checkpoints E6](../Checkpoints.md#e6-closure-checkpoint-field-layout).
A mixed-chain checkpoint of r15 slice 5c is the same kind at version 3.5: the
3.0 payload, then the mixed chain (history digest, sessions, answers,
identities, open transactions). A 3.0 reader refuses 3.5 as a version.

**Staging control bodies** (`HFSNCTL`, after `ControlHeader`):

| Kind | Body | Rules |
| ---: | --- | --- |
| 32 `StageRequest` | `Checkpoint Hash`; `Part u8 enum=1:3` (MANIFEST=1, TABLE=2, CHUNK=3); `Artifact string` (empty for MANIFEST); `Index u64` (first chunk); `Count u32 min=1 max=16` (chunks) | Receiver must hold a durable BASELINE_REQUIRED policy naming `Checkpoint` |
| 33 `StageChunk` | `Checkpoint Hash`; `Part u8 enum=1:3`; `Artifact string`; `Index u64`; `Offset u32` (of `Data` in chunk `Index`); `Length u64` (whole part length); `Code u16 enum=0:2` (OK=0, NOT_HELD=1, BUSY=2); `Data bytes max=4194304` | `Data` is empty and `Offset` 0 unless OK; `Offset` plus the size of `Data` is at most 4 MiB, and `Data` is not empty when `Offset` is not 0. MANIFEST and TABLE parts are cut into 4 MiB chunks like artifacts; the assembled manifest must hash to D and the table to `ChunkRoot`; a CHUNK must hash to its table entry. Replies are idempotent and carry no holder state |

`Index` and `Count` name chunks of 4 MiB, the last of a part shorter. A chunk
travels as one or more `StageChunk` bodies, its **pieces**: the holder makes each
as large as the connection's negotiated message limit takes beside the envelope,
the header and the other fields, and at most the whole chunk. A reply has the
chunks in the order of `Index` and the pieces of each in the order of `Offset`,
without a gap or an overlap. A chunk that is not OK is one body, and so is the
chunk of an empty part.

The fetcher takes only pieces with the correlation of its running request. It
refuses the whole reply at the first piece that does not continue where the last
one ended, that changes `Length`, that has data behind `Length` or none before
it, or whose `Code` is not OK in the middle of a chunk. So it holds at most
`Count` chunks, and memory for one only once the chunk before it is whole. A
fetcher has one request at a time on a connection: a new one makes the holder
drop the one before, also in the middle of its reply. The same request with the
same correlation is no new one: the fetcher repeats it while it waits, so that
the holder's side of the connection is not silent, and the holder ignores it.

`BUSY` says that the holder is still at work on the request, or that another
one has its disk. It begins no read later than half of the connection's idle
limit (30 s in the daemon) after the request, and then answers so. The fetcher
asks again, and the holder goes on where it was. The fetcher gives up when no
new piece came for the idle limit, when one reply took four idle limits for each
chunk asked for, or when the holder still says `BUSY` after 34 minutes: twice
the time to read the largest artifact, 1 GiB, at 1 MiB/s. At a `BUSY` it also
gives up when another authority was installed or the session replaced since it began. The connection stays
open; what still comes for that request is dropped.

## Transition kinds 17 and 18 (RC02 addendum)

Status: specification, task `ez4` (RC02), 2026-12-12. Codec implemented by
task `rz4` (RC12) in `internal/journal/record/normal_transition*.go` with
hand-assembled golden vectors (`normal3_forwarded_report.hex`,
`normal3_transition_manifest.hex`); see the
[RC12 decisions](../Takeover.md#rc12-materialize-and-install-decisions). Decided 2026-12-12 under
the owner's delegation; the owner may override. Use is defined by the
[crash-transition controller](../Takeover.md#crash-transition-controller-addendum-rc02).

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
[RC12 decisions](../Takeover.md#rc12-materialize-and-install-decisions):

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

