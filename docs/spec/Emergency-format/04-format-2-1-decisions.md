# Emergency-capable format 2.0, part 4 of 6: Format 2.1: normal3 composition, D1-D11

> **What:** part 4 of 6 of
> [Emergency-capable format 2.0](../Emergency-format.md), lines 1338-1867 of
> the old single file, moved unchanged except rebased links (task v55).
> **When:** for the EM01 addendum: version 2.1 and its decisions D1 to D11.
> **Sections:** D1. Version 2.1, normal3 only; D2. RecordRef encoding 3 names
> a normal3 frame; D3. AuthorityRef tag 3 is a normal3 closure authority; D4.
> Histories, cuts and exclusions over normal3; D5. Journal 2.1: emergency
> frames only; normal history is normal3; D6. Emergency streams are the
> designated node's own streams (G3); and 5 more. This summary is not
> normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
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
[Normal format 3.0](../Normal-format.md) has its own namespace and leaves this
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

