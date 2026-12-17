# Emergency-capable format 2.0, part 6 of 6: EM03 to EM17 implementation decisions

> **What:** part 6 of 6 of
> [Emergency-capable format 2.0](../Emergency-format.md), lines 2115-2541 of
> the old single file, moved unchanged except rebased links (task v55).
> **When:** for the EM03, EM04, EM06, EM05, EM11 and EM17 decision records.
> **Sections:** EM03 tagged-reference and identity decisions; EM04
> control-object decisions; EM06 checkpoint, coverage, archive, exit and
> migration decisions; EM05 journal 2.0 frame and graph decisions; EM11
> registry decisions; EM17 emergency retention decisions. This summary is not
> normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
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
policy](../Emergency.md#retention-archive-and-stop-writes-policy) over the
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
