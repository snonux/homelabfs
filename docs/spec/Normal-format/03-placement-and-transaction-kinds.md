# All-origin normal format 3.0, part 3 of 3: Placement kinds 28-29 and 20-23; transaction kinds 40-54

> **What:** part 3 of 3 of
> [All-origin normal format 3.0](../Normal-format.md), lines 778-1217 of the
> old single file, moved unchanged except rebased links (task v55). **When:**
> for placement transition kinds 28 and 29 (EM20), placement kinds 20 to 23
> (SN14) and transaction kinds 40 to 54 (SN20, SN21). **Sections:** Placement
> transition kinds 28 and 29 (EM20 addendum); Placement kinds 20-23 (SN14
> addendum); Transaction kinds 40 to 54 (SN20 addendum). This summary is not
> normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Placement transition kinds 28 and 29 (EM20 addendum)

Status: implemented as codecs and graph rules, task `q05` (EM20 of the
emergency/membership split, nr3 strand), 2026-12-13, pre-zq3. Code:
`internal/journal/record/normal_placement*.go`; goldens
`testdata/normal3_placement_transition.hex` (1466 bytes) and
`normal3_placement_readiness.hex` (868 bytes), each hand-assembled field by
field in the test and pinned by SHA-256. The EM21 controller
(`internal/recovery/placement`) writes and verifies them in tests and in the
M01/F05 sims; no daemon path does. The protocol is
[Joint node and replica-set admission](../Takeover.md#joint-node-and-replica-set-admission-nr3).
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
[Preferred owner](../Preferred-owner.md#placement-wire-numbers-and-d9d10-sn14-addendum).
Existing kinds, bytes and goldens are unchanged. Since then the control bodies
20 (codec in `internal/placement/count`) and 23 (codec in
`internal/journal/record`) are implemented and in use, off by default
([W6 wiring](../Preferred-owner-W6-wiring.md)).

**Numbering.** Record kinds 20 and 21 are `HFSNREC` kinds inside X01's
`lz3` range, in the next free minor when their codec lands; 22 and 23 stay
reserved for `lz3` and fail as unknown kinds until defined. `NormalRef.Kind`
(`enum=1:33`) already covers them. SN14's three placement control bodies take
`HFSNCTL` kinds 20–22, the same numbers in the separate control space (X01
reserved none there); `HFSNCTL` 23 is `PlacementAck` (task q15, 2026-12-22).
`HFSNCTL` 12 and 13 are the snapshot barrier's `SnapshotAsk` and
`SnapshotAnswer` (task bb5); they carry record kinds 24–26 in their bodies and
take no further control kind.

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
| 23 `PlacementAck` | `Summary Hash` | Added by task q15 (W6). From the collector to the sender of a `PlacementSummary`: the SHA-256 of the complete `HFSNCTL` frame it took from the session. It says that this launch of the collector exchanges summaries, not that the summary counted |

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
[Transactions](../Transactions.md#byte-schemas-and-phase-rules-sn20-addendum).
Existing kinds 1–33, their bytes and their goldens do not change.

**Numbering and versions.** Kinds 40–53 are allocated in the `8w3` range of
the [kind registry](01-encoding-envelope-sources.md#kind-registry-x01-addendum). Kind 54 is reserved for
anchor retirement and has no layout, so it fails as an unknown kind (see
[anchor retirement](../Transactions.md#anchor-retirement-gap-14)). Kind 55 stays a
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
([Checkpoints](../Checkpoints.md), "Transaction refs (SN24)"). The `NormalGrant`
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
  [the phase rule](../Transactions.md#byte-schemas-and-phase-rules-sn20-addendum)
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
`VerifyNormalGraph`. (`VerifyJournalTxnGraph`, r15, 2026-12-27, is the same check
over the frames that journals can hold: a kind 5 acceptance by B of A's own work, which
is only in B's RAM, may be absent if A's choice, certificate or later grant proves it.)
`VerifyNormalGraph` returns `Unsupported` as soon as the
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
