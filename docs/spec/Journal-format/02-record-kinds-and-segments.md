# Journal records and segments, part 2 of 3: Record kinds, segments and recovery

> **What:** part 2 of 3 of
> [Journal records and segments](../Journal-format.md), lines 396-623 of the
> old single file, moved unchanged except rebased links (task v55); task gc5
> added the writer's undo to the last section. **When:**
> for the record kinds, two-phase decisions, acceptance evidence, checkpoints,
> segment rotation and torn-tail recovery. **Sections:** Record kinds:
> ordinary state, identity and anchors; Affinity and two-phase decisions;
> Acceptance, fencing and recovery evidence; Checkpoints, coverage and
> retirement; Segment representation and rotation; Torn tails, corruption and
> recovery. This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Record kinds: ordinary state, identity and anchors

Payload fields in each row are concatenated in the printed order. Field types
already defined apply with their bounds. There are no unspecified trailing bytes.

| Kind | Name | Payload |
|---:|---|---|
| 1 | VOLUME_INIT | `root:ObjectID, initial:Metadata, root_parent:ParentState, root_ledger:LedgerEdit, authority:Authority, authorization:Artifact`. Root belongs to header volume, is a directory with self-parent; exact shared allocation and initialization, never format-on-open. |
| 2 | MUTATION | `mutation:Mutation`. Candidate redo only; receipt/durability alone does not authorize apply. |
| 3 | COMMIT | `mutation:FrameRef, authority:Authority, dependencies:Vector`. Exact normal commit candidate for the referenced MUTATION (kind 2); acceptance evidence is in later ACCEPT/recovery/result records to avoid a hash-reference cycle. Apply requires verified commit/protection under the future normal commit model; multi-group work uses DECISION. |
| 4 | BARRIER | `scope:u8 (1 file,2 directory,3 volume,4 closure), object:optional<ObjectID>, data_only:u8, covered:Vector, decisions:array<DecisionRef>, visibility:Visibility`. File/directory require object; other scopes forbid it. Covers captured prior admission order; not later concurrent requests or an application transaction. |
| 5 | HANDLE_PIN | `pin:uuid, object:ObjectID, serving_generation:uuid, incarnation:uuid, reasons:u8`. Bits 0 open,1 mapping,2 kernel lookup; nonzero, remaining zero. Home-owned conservative lifetime pin precedes exposing a handle/node. |
| 6 | HANDLE_RELEASE | `pin:uuid, object:ObjectID, serving_generation:uuid, incarnation:uuid, reason:u8 (1 all obligations drained,2 fenced incarnation), fence:optional<FrameRef>`. Reason 2 requires verified FENCE; reason 1 requires service-observed zero open/mapping/lookup obligations. Uncertainty retains pin. |
| 7 | RECLAIM | `object:ObjectID, expected_object_revision:u64, expected_ledger_revision:u64, retention:FrameRef, pins_released:array<FrameRef>`. Home-owned permanent allocation tombstone; only after zero references and all recovery/snapshot/handle pins released. `pins_released` is a gapless tail of the object's selected releases, not always all of them ([task ac5](../Durability/02-journal-verification-and-limits.md#reclaim-of-an-object-with-many-released-pins-task-ac5-2026-12-23)). Physical deletion is bounded resumable GC after this protected authorization. |
| 8 | PIN | `pin:uuid, action:u8 (1 acquire,2 release), purpose:u8 (1 snapshot,2 transfer,3 replica baseline,4 recovery,5 transaction,6 session), objects:array<ObjectID>, history:Vector, artifacts:array<Artifact>, predecessor:optional<FrameRef>`. Release matches acquisition contents and references it; no expiry. Lists sorted, bound recovery/data dependencies. |
| 9 | ORDINARY_RESULT | `mutation:FrameRef, commit:optional<FrameRef>, outcome:u8 (1 committed,2 aborted), code:u16, object:optional<ObjectID>, accepted_bytes:u32, resolution:optional<FrameRef>, dependencies:array<FrameRef>, evidence:Evidence`. Stable header operation UUID returns the same internal result. Commit requires COMMIT and complete acceptance graph; abort requires protected safe resolution, never a timeout. accepted_bytes is nonzero only for WRITE and equals its exact data length. Codes use TerminalResult codes. |
| 16 | SESSION | `principal:Principal, anchor:uuid, nonce:uuid, floor:u64 (=0), state:u8 (=1 live)`. At anchor; registration protects identity and lifetime pin before any claim. |
| 17 | REQUEST_CLAIM | `document:RequestDocument, digest:bytes[32]`. At immutable anchor; exact bytes/digest verified and claim/floor consulted before paths. |
| 18 | REQUEST_BIND | `claim:FrameRef, binding:Binding, authorizations:array<Authorization>`. At anchor; immutable binding after compatible affinity join, before BEGIN. |
| 19 | REQUEST_RESULT | `request:RequestID, digest:bytes[32], claim:FrameRef, binding:optional<FrameRef>, result:TerminalResult, dependencies:array<FrameRef>, evidence:Evidence`. Terminal rejection has no binding unless compatible placement preparation created one without admission; committed/aborted require bound decision/visibility dependencies. Protect before terminal reply. |
| 20 | SESSION_RETIRE | `principal:Principal, anchor:uuid, nonce:uuid, previous_floor:u64, new_floor:u64, terminal_results:array<FrameRef>, replacement:optional<Artifact>`. Strict increase, no unresolved claim at/below new floor; only terminal IDs/unused lower numbers covered. Replacements must preserve complete anchor state; all retries below floor are RETIRED_ID. |
| 21 | SESSION_CLOSE | `principal:Principal, anchor:uuid, nonce:uuid, floor:u64, retirement:optional<FrameRef>`. Every claim is terminal AND every claimed receipt is retired by the protected floor; retirement is absent only for a zero-floor session with no claims. Durable permanent tombstone rejects registration and every future number, releases only the live-session pin. |
| 22 | ANCHOR_RETIRE | `anchor:uuid, closed_sessions:array<FrameRef>, permanent_rejection:Artifact, authority:Authority`. Verified permanent retired-anchor UUID rejection mapping retained in registry/control; never reroute IDs to another volume. Does not erase unresolved state or allow UUID reuse. |

FRAME op UUIDs do not give arbitrary application retries exactly-once semantics.
Internal dedup keeps identity, command bytes/result and complete history until a
verified replacement exists. Anchored application sessions have no wall-clock
expiry. Floor/tombstone lookup takes precedence over resolution, including after
checkpoint, session closure or namespace retirement. Retiring a request never
releases home, catch-up or snapshot pins implicitly.

## Affinity and two-phase decisions

| Kind | Name | Payload |
|---:|---|---|
| 32 | AFFINITY | `closure:uuid, manifest_version:u64, members:array<uuid>, authorities:array<Authority>, predecessors:array<AffinityRef>`. Sorted complete member vector and predecessor manifests; hash exact payload. Every member stores identical payload, though headers differ. Gates remain closed until all copies protected. Initial affinity only grows. |
| 33 | BEGIN | `binding:Binding, bind:FrameRef, document:RequestDocument, authorizations:array<Authorization>, term:u64`. At immutable bound coordinator; class/digest match exact original claim. No path re-resolution after binding. |
| 34 | TX_ANCHOR | `request:RequestID, digest:bytes[32], binding:Binding, begin:FrameRef, coordinator_term:u64`. At every participant including anchor and homes; discover partial BEGIN fan-out on restart. |
| 35 | PREPARED | `request:RequestID, digest:bytes[32], begin:FrameRef, binding:Binding, term:u64, operation:Mutation, redo_sha256:bytes[32], retained:array<FrameRef>, artifacts:array<Artifact>`. Participant-local exact redo, affected ID/revision/authorization/lifetime state, complete payload/prior-write/staging dependencies. Mutation kind only LINK or RENAME for the application API; ordinary foreign-home operations may use any supported mutation. All local subsets share the exact global Intent retained in the immutable Binding. Source/destination arguments never vary across participants; only their local Redo/authorization/dependencies differ. |
| 36 | DECISION | `id:DecisionID, digest:bytes[32], begin:FrameRef, outcome:u8 (1 commit,2 abort), prepares:array<PrepareRef>, result:TerminalResult, authority:Authority, recovery:optional<FrameRef>`. One writer/outcome per coordinator term. COMMIT requires every bound participant's protected prepare and dependencies. ABORT may have partial prepares; its safe resolution still needs fencing/acceptance evidence. The embedded result has decision absent (avoids self-reference); final committed/aborted result adds the resulting DecisionRef. Visibility/committed vector are absent here until COMPLETE; other result fields are fixed. |
| 37 | INSTALL | `request:RequestID, digest:bytes[32], binding:Binding, decision:DecisionRef, outcome:u8 (1 commit,2 abort), prepare:optional<PrepareRef>, redo:optional<Redo>, applied:Position, acceptance:array<FrameRef>, dependencies:array<FrameRef>, evidence:Evidence`. Carries/retains complete recoverable decision acceptance and prepare graph. COMMIT requires exact local prepare/redo and applied dependency position; ABORT has no redo and cannot invent a different outcome. Protection and apply are distinct; field applied states completed local redo only. |
| 38 | COMPLETE | `request:RequestID, digest:bytes[32], decision:DecisionRef, installs:array<FrameRef>, installed:Vector, result:TerminalResult, visibility:Visibility, cache_barriers:array<FrameRef>`. At coordinator, exact bound participant install vector; after all local apply, alias invalidation/drain and shared barrier. Result decision/positions/visibility match; cache_barriers references verified VIEW_BARRIER records. Protect, then publish the one closure visibility generation; REQUEST_RESULT at anchor precedes reply. |

DECISION's provisional result uses the same TerminalResult byte schema with the
explicit exceptions in that row; it is not a terminal API receipt. For abort,
COMPLETE records released gates/staging with an abort result and unchanged
visibility; committed COMPLETE advances visibility once. A failure after protected
COMMIT leaves COMMIT irreversible, possibly gated, pending or indeterminate.
A duplicate INSTALL/COMPLETE must agree exactly with the same decision/revisions;
replay from the checkpoint cannot create another reference, allocation or count.
Participant timeout, missing COMPLETE or coordinator death is never ABORT proof.
The anchor may be the only group touched by a rejected preflight result; that
result consumes its claimed ID without namespace effects.

## Acceptance, fencing and recovery evidence

These fields represent evidence the protocol must verify; mere presence of the
record does not make its statements true. In particular this format cannot select
the physical guest/host fence or substitute for the pending commit model.

`Alias = view:uuid || object:optional<ObjectID> || parent:optional<ObjectID> ||
name:blob || invalidate:u8`. Bits 0 entry, 1 negative entry, 2 attributes, 3 data;
nonzero, others zero. Entry/negative flags require parent/name; attribute/data
flags require object. Name is empty only when no entry/negative flag is set.
Aliases sort by `(view,parent,name,object)` with no duplicates and are bounded by
4096 entries; admission must budget the alias set, never silently omit one.

`Tail = received:Position || durable:Position || accepted:Position || applied:Position
|| incarnation:uuid || continuous:u8 || missing:array<FrameRef>`.
Positions belong to the same reported stream and are contiguous prefixes; each
is tracked separately (applied cannot exceed committed/decided coverage).
Continuous means the reporting incarnation still owns its complete prior accepted
tail, or has verified durable coverage; restart from a durable prefix alone MUST
report false/unknown continuity. Missing references identify known missing data,
never establish absence of an unobserved old candidate.

| Kind | Name | Payload |
|---:|---|---|
| 48 | PROMISE | `recovery_id:uuid, authority:Authority, promised_epoch:u64, promised_term:u64, reporter:uuid, reporter_incarnation:uuid, tails:array<Tail>, prior_acceptances:array<FrameRef>, authorization:Artifact`. Promise persisted before reply; preserve accepted records and memory tail first. Scoped to every authority vector member by separate protected records. Higher promise cannot erase old accepted evidence. |
| 49 | ACCEPT | `slot_kind:u8 (1 ordinary commit,2 transaction decision), candidate:FrameRef, request:optional<RequestID>, term:u64, authority:Authority, reporter:uuid, reporter_incarnation:uuid, retained:Vector, dependencies:array<FrameRef>, durable:Vector`. Reporter-owned retention assertion for exact candidate/full prefix/dependencies; ordinary request absent, transaction present. Memory acceptance is not a durable-tail claim; durable vector may lag retained. |
| 50 | TAIL_REPORT | `recovery_id:uuid, reporter:uuid, reporter_incarnation:uuid, promises:array<FrameRef>, tails:array<Tail>, candidates:array<FrameRef>, dependencies:array<FrameRef>`. Authenticated bounded recovery report; gather actual tails, not just position summaries. |
| 51 | RECOVERY_SELECT | `recovery_id:uuid, slot_kind:u8 (1 ordinary,2 transaction), operation:uuid, binding:optional<Binding>, new_authorities:array<Authority>, promises:array<FrameRef>, reports:array<FrameRef>, selected:optional<FrameRef>, absence_abort:u8, dependencies:array<FrameRef>, fence:array<FrameRef>, evidence:Evidence`. Transaction requires binding and selected DECISION; ordinary forbids binding and selected value is COMMIT. Operation matches candidate's stable header operation identity. Required intersecting storage-majority evidence for every member. Adopt highest accepted term consistent with any protected decision, retaining all prepares; absent dependencies block recovery. Absence abort requires no constraining candidate and common partner continuous accepted tail or equivalent complete durable history. Exactly one of selected or absence_abort=1. Re-protect selected/new abort in the new pair before install/apply. |
| 52 | FENCE | `recovery_id:uuid, authorities:array<Authority>, old_owner:uuid, old_incarnation:uuid, serving_generations:array<uuid>, views:array<uuid>, mechanism:uuid, attestation:Artifact, completed_at:Time, dependencies:array<FrameRef>`. Positive completion evidence covering old serving rights, guest/client cached paths, descriptors/mappings and named views. Mechanism/attestation must have a separately supported authorized verifier; an unknown mechanism, lease timeout, API pod deletion or assertion without verification cannot open gates. Fences are never undone by a volume rollback. |
| 53 | CONFIGURATION | `recovery_id:uuid, predecessors:array<Authority>, successors:array<Authority>, closure:AffinityRef, recovered:Vector, promises:array<FrameRef>, fences:array<FrameRef>, partner_ready:array<FrameRef>, authorization:Artifact`. Fenced configuration transition preserving whole closure history and offline async obligations. Not a per-operation coordination lookup. |
| 54 | LOSS_RECOVERY | `recovery_id:uuid, previous:array<Authority>, selected:Vector, new_generation:uuid, unavailable_requests:array<RequestID>, unavailable_ranges:array<Position>, baselines:array<Artifact>, fences:array<FrameRef>, authorization:Artifact`. Explicit authorized loss selection into a new history; preserve old copies and unknown client outcomes, never automatically fill missing payloads or expose a partial transaction. Ranges are selected cut positions; all excluded suffixes remain uncertain, not an exhaustive claim of known lost requests. |

| 55 | VIEW_BARRIER | `affinity:AffinityRef, old_visibility:Visibility, new_visibility:Visibility, serving_generation:uuid, incarnation:uuid, aliases:array<Alias>, drained:u8 (=1), mechanism:uuid, attestation:Artifact, dependencies:array<FrameRef>`. Positive verified invalidation/update and in-flight-observation drain for every affected alias under the admitted platform profile. New visibility names the same affinity and advances generation by one. This may use supported cache invalidation or a separately authorized view quiesce/revoke/remount mechanism; it does not itself choose one or claim success from zero TTL. Missing verification keeps committed work gated. |

Normal transaction publication uses VIEW_BARRIER; it need not assert the old
owner was fenced. Takeover also requires FENCE covering old cached/client paths.
Attestation codecs and verifiers are profile-specific implementation gates;
unknown mechanisms/artifacts never establish either barrier. Decoding these
records is not a kernel-cache or physical-fence validation result.

Arrays of FrameRefs sort by their complete stream key. Acceptance evidence retains source
node/incarnation, slot, term, exact value and complete dependency coverage.
Conflicting values in one term or incompatible higher-term evidence quarantine
the history; timestamps and largest sequence numbers cannot settle them.
An ACCEPT frame can itself be journaled durably later; partner memory acceptance
may be transmitted as its exact frame before durability. The reporter stream is
still volume-bound, monotonic and reconciled; a reporter cannot append concurrently
to the owner's stream with its own sequence numbers. Evidence frames from a
reporter use a separately owned evidence stream (segment distinction below).
A bundle or fetched graph resolves ACCEPT/PROMISE/TAIL_REPORT references without
fabricating an empty tail for an offline/restarted member.

## Checkpoints, coverage and retirement

`Coverage = replica:uuid || incarnation:uuid || durable:Vector ||
baseline:optional<Artifact> || suffix_start:Vector || dependencies:array<FrameRef>`.
Durable prefix or verified baseline plus every subsequent required record must
cover each obligation. Memory-only receipt is insufficient. All snapshot,
transfer, transaction, session, home-reference and recovery pins are retained
until verified replacement; missing coverage is unknown, never caught up.

| Kind | Name | Payload |
|---:|---|---|
| 64 | CHECKPOINT_ACCEPT | `checkpoint:uuid, root:ObjectID, data_manifest:Artifact, catalog:Artifact, predecessor:optional<uuid>, committed:Vector, applied:Vector, visibility:Visibility, closure_checkpoint:uuid, closure_members:array<uuid>, dependencies:array<FrameRef>, replacements:array<FrameRef>, pins:array<FrameRef>, required_suffix:Vector`. Durable paired data/journal acceptance, same closure checkpoint/vector on all members. Replacement frames preserve complete decision/request/affinity/fence semantics, not just hashes. Full catalog carries exact object/entry/parent/ledger/tombstone/anchor state. |
| 65 | RETENTION | `retention_id:uuid, predecessor:optional<FrameRef>, checkpoint_accepts:array<FrameRef>, published_manifests:array<Artifact>, closure_checkpoint:uuid, reclaim_through:Vector, coverage:array<Coverage>, pins:array<FrameRef>, replacements:array<FrameRef>, authorities:array<Authority>`. Protected, durable boundary only after every member's accepted CURRENT pair is published/revalidated, complete durable replica coverage and pin registry checked under transition/GC serialization. |
| 66 | REPLICA_PROGRESS | `replica:uuid, incarnation:uuid, received:Vector, durable:Vector, decided:Vector, applied:Vector, baseline:optional<Artifact>, required_suffix:Vector, transfer_pins:array<FrameRef>`. Durable tracking of async/offline catch-up obligations; a received or applied position alone cannot advance retention. |

The external checkpoint codecs must preserve exact SESSION/CLAIM/BIND/RESULT,
floor/closed-session and retired-anchor rejection state, prepare/decision/install
records, authority/incarnation/fence history, affinity manifests, foreign ledger
and data dependencies. Until those strict codecs exist, keep the journal evidence;
CHECKPOINT_ACCEPT alone is not semantic compaction. `replacements` points to typed
retained records (or exact typed records retained by the verified replacement
manifest), so recovery resolves their full closure before pruning. A missing
manifest schema or unresolved reference blocks cleanup rather than weakening it.

Use Backing-store's payload and directory sync, immutable catalog/manifest,
journal acceptance then CURRENT publication protocol. A checksummed candidate
is not durable publication. An orphan acceptance is retained; partial closure
publication stays gated and preserves the complete predecessor. Physical segment
unlink occurs only for closed segments wholly covered by RETENTION, followed by
parent sync. Crash-safe extra copies are acceptable. Control/fence reconciliation
stays outside per-volume rollback. No wall-clock age, snapshot name, applied-file
size or highest frame number establishes checkpoint pairing or deletion safety.

## Segment representation and rotation

Each node has one owner journal stream per `(volume,generation,configuration,epoch)`.
It also has separately owned reporter evidence streams for persistent acceptance/
promise/tail records. Segment files use validated canonical lowercase UUIDs with
hyphens, and zero-padded 20-digit decimal u64 epochs/sequences:

```text
segments/<volume>/<generation>/<configuration>/e<epoch>/owner/
  <first>-open.hfj
  <first>-<last>.hfj
segments/<volume>/<generation>/<configuration>/e<epoch>/evidence/<reporter>/<incarnation>/
  <first>-open.hfj
  <first>-<last>.hfj
```

An evidence stream has its own sequence space, never mixed with owner positions.
FrameRef's stream kind/reporter/incarnation identifies it unambiguously; reporter
sequence 1 never aliases owner sequence 1. PROMISE/ACCEPT/TAIL_REPORT are the only
nonstructural records allowed in reporter streams. Their header incarnation must
match path and reporter fields. FENCE/CONFIGURATION recovery records have authorized
replicated owner-stream copies; their outside-volume control evidence is not
rolled back or made authoritative by those copies. Evidence references to prior
owner streams retain their complete distinct histories.

| Kind | Name | Payload |
|---:|---|---|
| 67 | SEGMENT_OPEN | `segment:uuid, stream_kind:u8 (1 owner,2 evidence), reporter:optional<uuid>, reporter_incarnation:optional<uuid>, first:u64, previous_seal:optional<FrameRef>, maximum_bytes:u64`. Header sequence = first. Evidence requires reporter/incarnation; owner forbids both. Maximum is profile-selected, at most 268435456 and at least this OPEN plus SEAL; first segment starts at 1, later starts previous seal sequence+1. |
| 68 | SEGMENT_SEAL | `segment:uuid, first:u64, last_before_seal:u64, frame_count:u64, byte_count:u64, content_sha256:bytes[32]`. Hash/count cover every complete frame from OPEN through the frame immediately preceding SEAL, including their CRCs; byte_count excludes SEAL. Seal header sequence = last_before_seal+1; count includes OPEN; closed filename last includes SEAL. |

There is no segment superblock, inter-record padding or footer beyond SEAL.
OPEN is the first frame, SEAL the last. Both consume stream sequence positions;
commit/applied vectors can cross structural frames without a filesystem effect.
Header identities, filename/directory, OPEN and seal all agree. The linked prior
seal and contiguous sequence verify segment boundaries; no overlap, gap,
duplicate filenames, unordered range or changed bytes is ignored. Sequence/config/
epoch rollover requires an authorized transition, not a new filename guessing
that an old tail was committed. Pin still-required prior histories explicitly.

Before append, reserve room for the complete candidate frame and seal (including
its fixed 80-byte payload, 228-byte total frame). If it will not fit, seal first.
Optional age rotation happens only between complete frames. Write/sync SEAL,
rename `first-open.hfj` to `first-last.hfj`, sync segment directory, then create
next OPEN with exclusive creation, write/sync it and sync its parent before using
it. A crash after seal sync but before rename leaves a verifiable sealed open-name
file that recovery can finish renaming without overwriting another file. A crash
before new OPEN leaves the old sealed stream usable, not a missing mutation.
Never append to a sealed file. Failed resources stay available for inspection;
a new history/configuration never overwrites old segment paths.

A receiver accepts duplicate delivery only at the same complete stream key with
identical bytes/hash. Missing sequence n blocks n+1's contiguous received/retained
ACK, even if n+1 is buffered within capacity. Same operation UUID at a different
position is reconciled by command identity, not applied as another allocation or
append; inconsistent redo/result is quarantined. Headers alone never authorize
a delayed old incarnation or fence violation.

## Torn tails, corruption and recovery

Start with a verified checkpoint/baseline and authorized history; verify every
required segment and ordered suffix behind closed serving gates. Do not select
a history by filename, timestamp, highest sequence, or valid CRC alone.

- An unsealed last open segment ending with fewer than 144 header bytes, or a
  structurally valid bounded header whose complete claimed frame is not present,
  has an incomplete tail at the last verified boundary. Preserve its bytes and
  reconcile owner/partner accepted tails. Ignore/truncate it only after authority
  proves no protected/accepted required record is being discarded, with the
  original retained as evidence. An incomplete final frame is never an absence
  proof. A file shorter than its OPEN is an interrupted creation, not an empty
  initialized volume.
- **The writer's own undo (task gc5) is not such a repair.** When a frame
  write (a record, SEAL or OPEN) returns an error or a short count, the
  writer that made it truncates the open file to where that write began and
  reports the error, which stays sticky. The cut is synced before the report,
  or, if the truncate returned an error, in the background once one succeeds
  ([full dataset](../Durability/03-reuse-trim-performance.md#the-undo-on-a-full-zfs-dataset)).
  It needs no authority: that end is the end of the last complete frame it wrote, or the
  end it verified and synced when it opened the file, and all bytes after it
  come from the one write that failed. No receipt, sync or reader has seen
  them. Complete frames before it stay, also a MUTATION whose COMMIT failed
  (it is not selected) and frames still waiting for a sync. An OPEN cut to an
  empty file is the abandoned rotation that recovery removes; the very first
  OPEN of a stream has no SEAL before it and stays refused (creation did not
  finish: the init command reports the error, writes no `volume.json`, and
  keeps what it made; create the volume in a new directory). If the truncate
  fails, or is not yet durable at a power cut, the rule above applies to what
  is left. The file's size decides whether it failed: a full ZFS dataset cuts
  and still returns `EDQUOT`.
- A fully present frame with invalid CRC, impossible length, invalid schema,
  unknown format or mismatched identity is corruption/unsupported data, even at
  EOF. Do not call it a torn write and erase it. A verified peer may rebuild a
  quarantined replica into a new private destination after history reconciliation.
- Any missing/truncated/bad frame before a later frame, in a closed segment, or
  before a required checkpoint/dependency boundary is interior corruption/gap.
  Stop; never search for the next magic, skip padding, drop a conflicting frame,
  infer ABORT or synthesize zeros. Bytes after SEAL are corruption.
- A valid complete tail frame without commit/decision evidence remains a candidate;
  it cannot become visible merely because sync or receipt succeeded. Preserve
  uncertain proposals until the fenced decision-resolution rule resolves them.
  Partner restart with an incomplete volatile tail blocks absence-based abort.
- Load metadata at C and replay the complete selected committed suffix in order.
  Partial in-place payload apply is reconstructed using its exact-ID redo and
  clean baseline. Selecting a cut excluding potentially applied bytes needs a
  verified uncontaminated baseline in a new destination. A missing home/payload,
  ledger, anchor, prepare or fence dependency gates the entire affected closure.

