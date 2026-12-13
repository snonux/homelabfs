# Checkpoints, bootstrap and all-origin reclamation

Status: all-origin contract `gz3`, 2026-10-31; distributed publication, bootstrap
and reclamation are **unimplemented**. The existing v1 local implementation is
separately scoped below. It cannot grant all-origin deletion or normal serving.

## Ordered closure checkpoint

A checkpoint binds one complete dependency closure and installed authority lineage
to an immutable selected slot cut K and exact per-volume selected cuts. Gate the
capture against grants, selection/publication, apply, source mutation, membership,
closure joins and concurrent checkpoint/trim. The gate may permit later ingestion
only into a separately pinned suffix with an explicit nonoverlap proof. Finish
or retain every unresolved issued grant/result explicitly; no selected prefix
implies a closed issued frontier. A clean whole-closure backup/drain additionally
closes that frontier through the all-origin sealed survey or verified equivalents.
A sealed old authority cannot resume choices merely because capture ended; reopen
only through the appropriate installed successor authority and view barriers.

The manifest ([field layout](#e6-closure-checkpoint-field-layout)) records
authenticated baseline/catalog/payload digests, all original
origin stream identities/contiguous source cuts and slot-to-fragment predecessor
mapping, every exact decision/result/claim, dependency edges, complete authority/
promise/issued-frontier evidence and protected source/retention obligations. A
source cut is not a selected cut: one stream may contain unselected/staged and
structural bytes. K may select W1's first fragment, W2's first and W1's second,
including W2 outside placement. A checkpoint at W1's latest local position without
W2's required graph is incomplete. See the
[worked coverage checks](Takeover.md#worked-source-coverage-checks).

Durably capture the complete logical state at K, including namespace, bytes and
holes, metadata/revisions, foreign homes/open-unlinked objects, handles/pins,
allocation/reuse tombstones, claims/anchors/session floors and retired-ID rejection
state, transaction prepares/decisions/INSTALL/COMPLETE and barrier dependencies.
Replay uses the original validated redo/results; it cannot re-resolve paths or
recompute authorization. If a semantic record is still needed to validate a later
suffix or identity, keep its exact bytes in the baseline/archive or a pinned
verified durable dependency. Compacting the payload state is not permission to
erase permanent identity/decision evidence. Semantic compaction needs a separate
specified and proved replacement, including never-reused allocations.

Owner A's committed RAM overlay is capture input, never a durable checkpoint.
Either materialize and verify that complete overlay graph durably in the baseline
or retain exact durable source coverage at every contributing origin. A physical
snapshot of A's old applied tree and journal alone cannot cover its newer RAM K.
The designated distinct memory copy, received maximum, backing-installed maximum,
empty delivery queue or client reply supplies no durable replacement coverage.

## Publication, restart and bootstrap

Prepare immutable baseline/source/selection/dependency artifacts in a private
destination; verify bytes and complete graph, sync files and directories, then
publish an authenticated immutable manifest and atomic root pointer with ordered
syncs. Record the exact required per-stream suffix start and predecessor seals.
A crash must leave either the previous complete baseline+suffix or the new one;
old/orphan artifacts remain until verified retirement. A manifest hash alone does
not prove data durability, authority, source coverage or external pin release.

Before serving after restart, hold recovery/source/visibility gates across pointer
validation, baseline authorization, archive/source verification, suffix open and
full replay. Replay exact selected effects in slot order and reconcile unresolved
grants/results/authority before activation. Check all referenced payload bases,
foreign dependencies and permanent rejection/claim ledgers. Verify every surviving
source byte against its archived counterpart, chain/seal and immutable creator
identity. A missing suffix, interior hole, changed history or unknown authority
blocks bootstrap; never choose the largest applied/checkpoint position.

A node rejoining with no genesis may bootstrap only from this fully verified
closure baseline plus its exact complete suffix, behind workload gates in new
private roots. It is not normal ServingReady until [Takeover](Takeover.md)'s
current authority/incarnation, source and frontend predicates hold. Crash
activation needs the full durable graph at prospective A and distinct B;
cooperative handoff may retain verified origin sources and transfer RAM ahead of
new-owner disk. Neither path accepts an old APPLIED pointer as an independent
baseline. The current genesis-only service has no such bootstrap integration.

## Retention and source release

Compute retention from the complete source/dependency graph and its holders,
independently of local backing apply. A source may be released only when verified
durable replacements preserve every covered selected and unresolved obligation,
all identity/result/dependency evidence, and complete issued-frontier information
needed for later origin retirement/recovery. Persist the exact coverage and
protected release at required participants before unlinking. An outside origin
remains an obligated source until this step; shrinking S or changing authority
cannot erase it.

Acquire a fresh lease excluding membership/closure, checkpoint/backup, transfer,
emergency/promotion, source-release and pin changes through final unlink and
directory sync. Check every category, including offline assigned replicas and
advertised point-in-time recovery/backup sets. Unknown categories/coverage block
reclaim. An offline replica either retains incremental source coverage, or has an
explicit durable policy transition to a pinned verified baseline plus suffix.
That transition preserves resulting state, not literal intermediate replay; do
not silently change its recovery promise. Capacity pressure throttles/stops
admission rather than drops needed origins, claims or pins.

Only delete whole closed source segments whose exact bytes are covered. Persist
reclaim intent and sync each ordered unlink before the next; every restart must
reauthenticate baseline, sources and fresh dependency gates. A stale reclaim file
is evidence, never reusable permission. External ZFS snapshots/clones/holds and
backup archives have independent owners: daemon GC cannot prune them, infer their
capture/release from timestamps or assume unlinked blocks are freed. The
[backup capture contract](../Snapshots-and-restore.md#complete-all-origin-recovery-sets)
requires explicit holds and verified complete recovery sets before releasing
capture pins. No distributed GC, semantic-history compaction or power-loss proof
is supplied by the local implementation or seeded AllOrigin graphs.

## Release, anchored suffix, resync and closure layout (RC05 addendum)

Status: spec addendum, task `hz4` (RC05 of the recovery split, 8r3 strand),
2026-12-12. Implemented: the codecs and anchored opener (RC18, task `oz4`),
the retention calculator (RC19, `internal/retention`), the closure checkpoint
codec and verifier (RC22, E6, `internal/checkpoint/closure`), delivery base
awareness and the v3 trim executor (RC20, task `sz4`; "RC20 implementation
decisions" below), and the resync transition and staging on the receiver side
(RC21, task `tz4`, `internal/replication/receiver` `resync.go`/`stage.go`; see
"RC21 implementation decisions" under E5). Daemon GC and resync are post-zq3
(W3); `fsservice` keeps its genesis-only no-trim rule. Every decision below is
**decided 2026-12-12 under the owner's delegation; the owner may override.**
Exact byte layouts are in
[Normal format](Normal-format.md#release-anchor-policy-and-staging-rc05-addendum);
delivery effects (D8, D9) are in the
[R12 addendum](Replication-protocol.md#async-delivery-obligations-r12-addendum).

### E1. Release is a union, not a minimum over replicas

For a stream s at a holder H (the creator for its own `origin-v3/` stream, or a
replica for its `replica-v3/` copy), each retention category c below yields a
**floor** F_c(s): the lowest sequence c still needs from H, `NONE` when c needs
nothing, or `UNKNOWN`. The retained set is the union of every category's needs,
so H may release frames 1..N of s only when every floor is known and N < F_c for
every c. Replica coverage is one category among eleven: replicas being caught
up never releases an outside origin, a pinned result or an issued-frontier
obligation, and a replica far behind blocks release only through its own floor
(until its explicit policy transition, E3). Options were (a) the minimum over
assigned replicas' checkpoints, as "slowest assigned replica" read, and (b) the
union over categories. (a) can unlink the only durable copy of an outside
origin's COMMIT once three replica disks have checkpoints; **chosen: (b).**

Release is further bounded by:

- a published closure checkpoint (E6) whose `Sources` entry for s has
  `Through >= N` and whose baseline archives frames 1..N byte-exactly (the
  archive keeps every prefix frame, as in v1: release moves bytes, it does not
  compact semantics; any long-outage space claim stays bounded by this);
- whole sealed instances: N is the `last` of a verified `x<index20>.seal`; open
  instances and every later frame remain;
- a durable `SourceRelease` frame (E2) in H's own stream naming exactly N, the
  checkpoint and every floor, written before any unlink.

### E2. Source release record and stream anchor

**Release.** H writes a `SourceRelease` frame (new kind, layout in Normal format)
in its own origin stream for the volume. It names the released stream, N, the
exact ref and seal hash at N, the closure checkpoint digest, the lease digest
and the eleven category floors, none `UNKNOWN`. For H's own stream the release
frame is a later frame of s itself, so it survives in the retained suffix. The
frame is an ordinary owed frame (not a receiver checkpoint) and is delivered by
D1 like any other. Required participants before unlink: the frame is durable at
H; and every replica whose policy (E3) is `INCREMENTAL` has discharged H's stream
through the release frame. An offline `INCREMENTAL` replica therefore blocks
deletion, which is the first half of the 8r3 Verify item.

**Anchor.** Options were (a) a new record in the stream, (b) a storage-level
manifest file beside the seals, (c) rewriting the first retained instance. (a)
cannot be read before the stream is verified and cannot sit at sequence 1 of a
trimmed stream. (c) breaks immutability. **Chosen: (b).** Before the first
unlink, H writes and syncs `a<index20>.anchor` (layout in Normal format) in the
stream directory, then syncs the directory. It records the first retained
instance index and sequence, the SHA-256 of the last released instance's seal
file, the hash of the frame at N and its **basis**: the `SourceRelease` ref
(release) or the closure checkpoint digest plus policy ref (resync install,
E5). Anchors are immutable, never unlinked by trim, and strictly increase in
index; the highest valid anchor is authoritative. A release whose whole range
lies below an existing anchor writes no new anchor (see "Reclaiming below a
RESYNC anchor").

**Anchored suffix.** This replaces "contiguous from sequence 1" everywhere a v3
stream or copy is opened. With no anchor file a stream is contiguous from
sequence 1 and instance 0, exactly as today. Otherwise the anchors, in index
order k_1 < … < k_m, split the instance indexes into segments: segment 0 is
[0, k_1), segment i is [k_i, k_{i+1}), and the top segment [k_m, …) begins at the
authoritative anchor with first sequence f_m. The opener requires:

1. **Top segment.** Instances k_m.. contiguous with frames f_m.., every frame and
   seal re-verified as before; the last instance may be open.
2. **Lower segments.** In each lower segment the present instances form one run
   that ends at the segment's last index and may miss only instances at the
   segment's start (ordered unlink removes ascending); the run may be empty.
   Every present instance is sealed and matches its seal, and frames are
   contiguous within the run, starting at 1 in segment 0 or at f_i in segment i.
3. **Boundary at a RELEASE anchor** k_{i+1}: if instance k_{i+1}-1 is present, its
   seal hashes to the anchor's previous-seal value and its last frame is
   f_{i+1}-1, and the frame at f_{i+1}-1 hashes to the anchor's last-hash.
4. **Boundary at a RESYNC anchor** k_{i+1}: the lower run, if nonempty, ends
   strictly below f_{i+1}-1 (no contiguity to f_{i+1} is required; the gap is
   covered by the anchor's closure checkpoint) and its last instance is sealed.

Any other gap, a present but unsealed instance outside the top segment, a
second anchor that does not increase in index and first sequence, any anchor
without a verifiable basis, or an unknown file name fails closed, as an
unanchored gap still does. A cursor starts at f_m (or resumes after an exact
ref at or above f_m); lower runs are never streamed as part of the suffix. A `SourceRelease` basis in
the same stream must be present in the retained suffix; a foreign basis (copy
release, resync) is checked by the caller against the basis stream or manifest.

**RC18 implementation decisions** (`segment.OpenRollingOriginSource`,
`segment/origin_source_anchor.go`; each decided 2026-12-12 under the owner's
delegation; the owner may override):

- RESYNC boundary (rule 4): the lower run must end at or below f-1, so it never
  overlaps the suffix. Reading "strictly below f-1" literally would refuse a
  copy that happened to hold exactly 1..f-1, which is contiguous and harmless.
- A same-stream `SourceRelease` basis is checked whenever its frame is retained
  (suffix or a lower run). The authoritative anchor's basis must be retained; a
  lower anchor's basis may be absent only if it lies below the authoritative
  anchor's first sequence (a later release removed it).
- **Per-instance unlink order** (closes review oz4 round 1, item 1). An
  instance takes several unlinks, so the trim order fixes them: for each
  released instance, ascending by index, (1) unlink every frame of the
  instance (in any order; before the directory sync any subset may have
  reached disk), (2) sync the directory, (3) unlink the instance's seal,
  (4) sync the directory; only then start the next instance. The crash
  points are: P0 anchor durable, nothing unlinked; P1 the lowest present
  instance of all lower runs (across anchors) has its seal and a nonempty proper subset of its
  frames (in any positions) gone; P2 its seal present and every frame gone;
  P3 the instance gone entirely, which is P0 for the next instance. The
  opener accepts all of them: the **lowest** present instance of all lower
  runs (across anchors) may be a *remnant*, a present seal whose frames are partly or wholly
  missing. A remnant's digest cannot be checked, so its present frames are
  identity-checked one by one, the RELEASE boundary rules (seal hash, seal
  end at f-1, and the hash of the frame at f-1 when that frame is present)
  still apply to it, and it is not reported as a retained instance. Any
  other missing frame (a second partial instance, a frame missing above a
  present seal that is not the lowest, or frames present after their seal
  was unlinked) still fails closed. Because instances are reclaimed ascending
  across anchors, once an earlier lower run still holds an instance, every
  later run must be present and complete from its first instance; a later
  run that misses instances at its start while an earlier one is not empty
  fails closed (review oz4 round 3). The same order applies to reclaiming
  below a RESYNC anchor. Retrying RC20 finishes a remnant by continuing the
  same order; the reclaim intent stays evidence only.
- Lower runs are retained bytes but not suffix: `Read`, `Cursor` and `Append`
  refuse them; they are listed read-only (`LowerInstances`) for RC20/RC21.
- Seal and anchor indexes are absolute instance indexes and may exceed 1024;
  the 1024 bound applies to retained instances (lower runs plus suffix). Anchors
  are never unlinked, so a stream with more than 4096 anchor files fails closed
  (`ErrLimit`) until a later task defines anchor compaction.
- A RELEASE anchor has index at least 1; a RESYNC anchor may have index 0 (an
  empty old copy).
- LOCAL_VERIFY (`InspectOriginSource`) is read-only: it syncs no frame, seal
  or anchor file. On an anchored stream whose verified suffix is empty it
  fails closed (`ErrAnchoredInspection`): the ref at f-1 is gone,
  so there is no `Last` to report.
- `VerifyOriginAnchorBasis` is the caller's check for a foreign basis: RELEASE
  needs the `SourceRelease` fields to equal the anchor (stream, `Through = f-1`,
  `Index = k-1`, seal hash, last hash, checkpoint); RESYNC needs a
  `BASELINE_REQUIRED` policy naming the anchor's checkpoint and
  `StreamStart{s, f}`.

**Trim order (RC20).** Fresh lease (E4) → durable release frame → discharge
check → `reclaim-<uuid>` intent naming the anchor and the instance list → anchor
file and directory sync → unlink frames and seal of the lowest released
instance, directory sync, then the next instance, ascending (exact per-instance
order under "RC18 implementation decisions" above) → drop the lease. If
the discharge check fails (an `INCREMENTAL` replica has not yet discharged the
release frame), the trim **aborts and drops the lease at once**, so an offline
replica never keeps membership, recovery or checkpoint transitions excluded. A
retry acquires a fresh lease; when that grant still admits the same `Through`
under the same checkpoint it reuses the newest durable `SourceRelease` for that
(stream, `Through`, checkpoint) instead of writing a new frame, so retries
converge on one release frame that replicas can discharge. A crash at any point
leaves either no anchor (nothing unlinked) or an anchor plus a run of released
instances missing only from its start, which the opener accepts. A stale
reclaim intent is evidence, never permission.

**Reclaiming below a RESYNC anchor.** After a resync install (E5) the instances
below the RESYNC anchor are r's old copy, sealed at install. r may release them
with an ordinary `SourceRelease` (N = the last frame of that run, a seal end) and
the same trim order without the anchor step: the RESYNC anchor already lets the
opener accept any run missing from its start (rule 2). The E1 bounds still apply;
the anchor's closure checkpoint covers the run because its `Through` for s is at
least f-1.

**RC20 implementation decisions** (task `sz4`; `internal/retention/trim.go`,
`trim_files.go` and `internal/replication/delivery/base.go`). Each is
**decided 2026-12-12 under the owner's delegation; the owner may override.**

- *Grant.* `retention.Grant` binds the lease UUID, the authority hash and the
  closure checkpoint digest, and per stream the checkpoint's `Sources[s].Through`
  and the eleven E4 floors. A missing or duplicate stream entry, a floor count
  other than eleven, an `UNKNOWN` or malformed floor, or a zero lease or digest
  refuses the trim before anything is written. N is the highest seal end of a
  retained sealed instance (lower runs and sealed suffix instances) at or below
  `Sources[s].Through`, below every FLOOR and within an optional caller cap; an
  open instance is never trimmed. Floors come from the caller (the RC19
  calculator, later the daemon); Trim does not derive them.
- *Release reuse.* A retry reuses the newest `SourceRelease` in H's retained
  suffix whose stream, `Through`, checkpoint, `Index`, `Seal` and last-frame hash
  all equal the instance ending at N (or, once that instance is partly gone,
  the anchor starting at N+1). Any other release frame is ignored, never
  reused. When the anchor exists, the frame at N is gone and no matching
  release exists under the grant's checkpoint, the trim is refused (a new
  release would need the frame's full ref).
- *Discharge.* Trim takes a `Discharger`; `retention.Undischarged` reads a
  `delivery` lag vector: a replica discharges the release when its entry for
  H's stream has `Through` at or past the release frame and is not CONFLICT or
  LOST; a missing entry blocks. Which replicas are `INCREMENTAL` is the
  caller's input (the E3 chain; RC21).
- *Reclaim intent.* `reclaim-<lease uuid>` lives in a caller-owned private
  intent directory outside every stream directory (the anchored opener refuses
  unknown names in a stream directory). Layout: `HFSNRCLM`, u32 version 1, u32
  instance count, lease uuid, `NormalRef` of the frame at N, `NormalRef` of the
  release frame, an anchor flag byte and 7 zero bytes, the 346-byte anchor (zero
  when none is written), per instance u64 index, first and last, and a trailing
  SHA-256 of all preceding bytes. It is created exclusively and synced with its
  directory; an existing name means the lease is not fresh and refuses the trim.
  Trim never reads an intent back and never unlinks one (retiring old intents
  belongs to daemon GC, W3).
- *Remnant and stale view.* Before planning, Trim checks the Target's verified
  view against its directory: every reported instance must be whole and the
  anchor files must match, else `ErrStale` (reopen after every trim or crash).
  The one remnant the opener allows (a present seal below the lowest retained
  instance) is finished first, from its seal's range.
- *Anchor writes.* The anchor is written as a new file, file sync, then
  directory sync, like seals. A filesystem that keeps an unsynced new name while
  losing its bytes leaves an unreadable anchor that fails closed, exactly as an
  unreadable seal does today (crash tests cover data loss Lose, Keep and Tear
  with namespace Lose, and Keep/Keep).
- *Delivery base.* `delivery.Input.Bases` carries each holder's retained base
  (its authoritative anchor's `First` and `LastHash`). A stream's base is the
  highest `First` among them: gaps below it are released, not holes. A
  checkpoint at `First-1` is checked against `LastHash`; one further below (or a
  zero `LastHash`, as RESYNC) is kept unverified, so it reads BEHIND or
  UNAVAILABLE, never CONFLICT, and only lowers that replica's floor. Two bases
  at the same `First` with different hashes leave the checkpoint at `First-1`
  unverified. The owed set is unchanged, and the owed tail is at least
  `First-1` (review sz4 round 1): if every retained frame above the base is a
  receiver checkpoint, no replica reads CURRENT without a checkpoint that
  reaches `First-1`, and that one is hash-checked. Every defined record kind
  (`record.KnownNormalKind`, so `SourceRelease` and `ReplicaPolicy` included)
  is owed like any other non-checkpoint frame (Derive used to reject kinds
  above 13).
- *Survey and sender.* `delivery.Input.Survey` is the D9 holder survey; nil
  derives no UNAVAILABLE. `delivery.Holder` has no `Last`: the D9 rule needs
  only `Anchor`, `Through` and `Reachable`, and the survey never discharges,
  so a holder's last ref would be carried without being checked. The sender scans a held source from its anchor, passes
  its base to Derive, passes no survey (it sees only its own holdings) and
  reports an obligation whose next frame lies below its base as `Released`
  without sending; a trim of a held source needs the source reopened and a new
  sender. A copy trim (Target other than Own) uses the same order; its foreign
  basis is the caller's to check (`VerifyOriginAnchorBasis`).

### E3. Replica policy record, persisted across promotions

The checkpoint-resynchronization transition of
[Journal storage](../Journal-storage.md#long-outages-and-bounded-storage) is a
`ReplicaPolicy` frame (new kind) in the sequencer A's stream, one chain per
(volume, replica node). Policies are `INCREMENTAL` (default; the replica's
REPLICA floor is its current-lifetime checkpoint `Through+1` per stream, or 1
with no checkpoint) and `BASELINE_REQUIRED` (the floor is the frozen per-stream
suffix start listed in the frame, which equals the pinned closure checkpoint's
`Sources[s].Through+1`). Each frame names its predecessor frame, a policy
serial, the reason (`OPERATOR`, `CAPACITY_POLICY`, `ADDED_REPLICA`,
`RESYNC_COMPLETE`, `REASSERT`) and an approval digest. Every reason except
`REASSERT` raises the serial by one; `REASSERT` (promotion, below) keeps the
serial and every policy field of its predecessor. `BASELINE_REQUIRED`
needs an operator approval or a configured capacity policy whose digest is in
the installed policy snapshot; there is none by default, so retention pressure
throttles admission rather than drops history.

**Added replica.** The membership transition that adds r to R(v) runs under
the MEMBERSHIP exclusion of the lease (E4), so no release can interleave. In it A
checks, for every stream s of v, whether s's creator has a durable
`SourceRelease` for its own stream (its anchor is above 1). A decides from its
own verified copies: a creator unlinks only after every `INCREMENTAL` replica,
A included, has discharged its release frame, so any release that unlinked
anything is in A's copy. If A is itself not `INCREMENTAL` or lacks a current
checkpoint for some s, A takes the `ADDED_REPLICA` path below. If none has, r enters
`INCREMENTAL` with no policy frame and is owed every stream from sequence 1; its
REPLICA floor of 1 then blocks every later release until r catches up. If any
has, the same transition writes `BASELINE_REQUIRED` with reason `ADDED_REPLICA`
naming the newest published closure checkpoint (no extra approval: adding the
replica is the approved act), and r is not counted in R(v) for delivery or
install until that frame is durable. r then enters through E5. This keeps D9's
RELEASED invariant: an `INCREMENTAL` replica never needs a frame its creator has
released.

Safety does not depend on finding the newest frame: under `BASELINE_REQUIRED`
the floor is the frozen suffix start, and after `RESYNC_COMPLETE` the floor is
the replica's checkpoint, which is never lower. So a lost newer frame only
retains more. A policy frame may justify release only when it is durable at A and
at least one other holder's checkpoint covers it.

**Promotion.** Options were (a) a separate durable control file per node, (b)
frames in A's stream carried through the transition. (a) is unauthenticated and
is not in the recovery survey. **Chosen: (b).** The latest policy ref per
(volume, replica) is part of the closure checkpoint (`Policies`) and of the
recovery survey (A's stream is surveyed like every other). Before a new A
releases anything or accepts a new policy request, it re-asserts every latest
policy in its own stream, naming the old frame as predecessor and keeping the
serial. Until that re-assertion is durable, the REPLICA category is `UNKNOWN`
for that volume. Emergency mode keeps its own retention rules; this record does
not reinterpret the emergency (v1/E2) namespaces.

### E4. All-origin retention grant categories

The v3 grant replaces the v1 four flags (`ReplicasKnown`, `PinsKnown`,
`HoldsKnown`, `RecoveryPointsKnown`) for all-origin use; v1 `Grant` and its
single-source scope are unchanged. A grant binds one closure checkpoint digest,
one fresh lease UUID and, per stream, one floor for each category:

| Tag | Category | Floor source |
| ---: | --- | --- |
| 1 | `ORIGIN` | Issued-frontier and source obligations: every unresolved grant, choice or fragment not covered by the checkpoint baseline, and any outside origin still listed in the obligation inventory |
| 2 | `REPLICA` | Every replica in R(v) and every removed replica not yet protected-released, per its policy (E3); a missing checkpoint is 1 |
| 3 | `CATCHUP` | Active delivery sessions, staging (E5), cooperative transfer |
| 4 | `HOME` | Foreign homes, open-unlinked objects, handles and pins not materialized in the baseline |
| 5 | `TRANSACTION` | Prepares, decisions, INSTALL/COMPLETE and barrier dependencies (`8w3`; derived by SN24, below) |
| 6 | `RESULT` | Pending or indeterminate result observations, claims, session floors, retired-ID evidence not in the baseline |
| 7 | `SNAPSHOT` | Snapshot capture or install and external hold handshakes |
| 8 | `BACKUP` | Advertised point-in-time recovery and backup sets |
| 9 | `RECOVERY` | Recovery holds, promotion, emergency admission, transitions and loss handling in progress |
| 10 | `CHECKPOINT` | A checkpoint capture, publication or verification in progress |
| 11 | `MEMBERSHIP` | Membership and closure joins or splits in progress |

A grant is valid only with exactly one entry per category per stream. `UNKNOWN`
in any entry, a missing implementation, an unknown tag or a binding to another
checkpoint blocks every deletion. The lease excludes the transitions listed in
"Retention and source release" through the final unlink directory sync. The
floors written into the `SourceRelease` frame are the grant's floors for s.

**Transaction pins (SN24, decided 2026-12-13 under the owner's delegation;
the owner may override).** `retention.TransactionPins` derives the pins of
tags 4 to 6 from verified transaction frames (normal3 kinds 40–53); each pin
keeps a stream from the first frame of its group, on the stream of the phase
grant and on the origin stream that holds its fragment, choice and result:

- a transaction is released only when its `TxnResult` exists and the
  published baseline materializes every one of its frames. Until then its
  claim, bind and result pin as `RESULT`, and its begins, prepares, decisions,
  installs, view barriers and completes as `TRANSACTION`. An open transaction
  is never released by a baseline: the checkpoint's `Decisions` name its
  frames;
- a prepare whose reference ledger names a parent outside the object's home
  also pins as `HOME`; `TxnHome` and `TxnLifetime` records pin as `HOME` and
  `TxnSession` and `TxnFloor` records as `RESULT`, each until the baseline
  covers it;
- a NO_EFFECT phase pins nothing; an unresolved one pins; a frame without a
  known position gives a pin without a position, which blocks the stream;
- `TxnAffinity` is a `MEMBERSHIP` obligation and gives no pin here.

`Pin.Wire` writes a pin as a manifest `RetentionPin` through the X01 tag
mapping. The calculator's survey rule is unchanged: a category nobody
surveyed still blocks.

### E5. Resync transition and chunked, resumable staging

A replica r moves `BEHIND` → `RESYNC_REQUIRED` (a durable `BASELINE_REQUIRED`
policy names r and manifest digest D) → `STAGING` → `STAGED` → `INSTALLING` →
`REPLAYING` → `CURRENT`, after which A writes `INCREMENTAL` with reason
`RESYNC_COMPLETE`. r's state is never kept in RAM only: each step is derived on
restart from the files below. Nothing in the stage is readable by any reader,
service or serving path before `INSTALLING` completes, and r reports a
`RESYNC` lag state, never `CURRENT`, until replay reaches the owed tail.

**Stage root.** `replica-gated-v3/<cluster>/<volume>/<generation>/<D-hex>/`,
private, mode 0700. This replaces R15's single-blob `StageGatedBase`. Files:

1. `INTENT`: written exclusively and synced first. It binds D, the policy ref
   and r's launch. A stage whose policy is superseded is abandoned (left intact)
   and retired only after a newer stage reaches `INSTALLING`.
2. `manifest`: the exact closure checkpoint object, fetched from any holder and
   verified against D before anything else (RC22 verifier).
3. Per artifact named in the manifest: `<name>.chunks` (the chunk hash table,
   verified against the artifact's `ChunkRoot`) and `<name>/<index20>.chunk`.
   Chunk i covers bytes `[i*C, min((i+1)*C, Length))`, C = the artifact's
   `ChunkSize` (4 MiB; at most 8 MiB minus header so one chunk fits one Bulk
   frame).
4. A chunk is written to `tmp-<uuid>`, synced, verified against its table hash,
   linked to its final name without replacing, and the directory synced. A
   final name therefore exists only with verified, synced bytes. Leftover
   `tmp-*` files count against the staging reserve and are removed only when the
   stage is retired.
5. `STAGED`: written after every chunk is present, each artifact is reassembled
   and its whole SHA-256 checked, and the RC22 verifier accepts the complete
   graph. It binds D and the artifact hashes.

**Resume.** On restart r re-reads `INTENT`, re-verifies the manifest and every
present final chunk against its hash, and requests only the missing indexes, in
any order, from any holder of D. A present final chunk that fails verification
is disk corruption: the stage is `STAGING_BLOCKED`, preserved, and needs the
operator; it is never overwritten.

**Holder side.** The pinned artifacts of D are covered by the CATCHUP and
CHECKPOINT floors of every holder that advertises D; the suffix from each
`Sources[s].Through+1` is covered by r's REPLICA floor (E3). Chunk transfer uses
the `StageRequest` / `StageChunk` control bodies (Normal format); a chunk reply
is idempotent and stateless.

**Install.** In `INSTALLING`, r (1) copies the verified baseline into fresh empty
private gated roots, as `apply.Resume` does, (2) for each stream s in the
manifest, with t = the copy's **last retained sequence** (the last frame of the
top segment; f_m-1 when the copy has an anchor and an empty top segment; 0 when
it has neither frames nor anchors), and only when t < `Through`:

   - if the highest anchor of the copy already has basis (D, this policy ref),
     step (2) is already done for s and is skipped (crash retry);
   - otherwise, if the top segment's last instance j is open and nonempty, r
     writes its seal `x<j>.seal` over frames already there and syncs the
     directory (a seal of a short instance uses the same 80-byte layout);
   - then r writes a RESYNC anchor with index k = 1 + max(highest present
     instance index, highest anchor index), or 0 when the copy has neither,
     first sequence `Through+1` and basis (D, policy ref), and syncs the
     directory.

   Because t >= f_m-1 for any existing anchor and `Through` > t, the new anchor
   increases in both index and first sequence, so a second resync of the same
   copy (a superseding policy after an earlier install, even before any frame
   was ingested above the earlier anchor, or after its run was reclaimed) never
   collides with or undercuts an existing anchor. The earlier top segment
   becomes a lower segment: a sealed run ending at t < f-1, or empty (opener
   rules 2 and 4). Old frames may later be reclaimed ("Reclaiming below a
   RESYNC anchor").

(3) r atomically publishes the new root pointer with ordered syncs. A crash
before (3) leaves the old state and the complete stage; a retry of (2) finds a
present seal (nothing to seal) or the anchor with this basis (skip), so it
writes neither a second seal nor a second anchor. Then `REPLAYING` ingests from each anchor
through the ordinary receiver (D5) and installs slots after K.

**RC21 implementation decisions** (task `tz4`, 2026-12-12; receiver
`AdvanceResync`/`ResyncPhase`, `segment.(*OriginSource).InstallResync`;
each **decided 2026-12-12 under the owner's delegation; the owner may
override**):

- **Publication.** Every stage file (`INTENT`, `manifest`, `<name>.chunks`,
  chunks, `STAGED`) and every install-root artifact is written to `tmp-<random>`
  in its own directory, synced, verified, renamed only when the final name is
  absent, and the directory synced. So `INTENT` is never torn either. A
  present final file that no longer verifies is `STAGING_BLOCKED`. "Only when
  absent" is a Stat followed by a rename, which would replace; it holds
  because each stage (and each copy, for the install-time seal and anchor) has
  a single writer. A backend with a no-replace link may use it instead.
- **Layouts** (big endian, each ending in SHA-256 of all bytes before it).
  `INTENT`: `HFSNSTGI`, version 1, reserved 0, D, r's launch (node,
  incarnation), u32 length, the exact policy frame. `STAGED`: `HFSNSTGD`,
  version 1, artifact count, D, then per artifact u8 name length, name and
  SHA-256. Root pointer `replica-gated-v3/<cluster>/<volume>/<generation>/ROOT`:
  `HFSNROOT`, version 1, reserved 0, D, the encoded basis policy ref. The
  install root is `root-<D-hex>/<name>` beside the stages. The pointer is
  published by a synced tmp file renamed over the old pointer and a directory
  sync; it is the only file that is replaced.
- **Basis.** The policy frame bound in `INTENT` is the basis of every RESYNC
  anchor of the stage. A later policy that names the same D with the same
  suffix (a `REASSERT` after promotion) continues the stage under that basis,
  so a retry never writes a second anchor. `INTENT` is written before the
  manifest can be checked against the policy suffix; a policy whose suffix does
  not match the manifest is refused and that stage directory stays refused
  (fail closed).
- **Checks.** The policy must be `BASELINE_REQUIRED` for r and v, carry the
  installed authority hash, and be created by the installed sequencer launch in
  its own stream of v. The manifest must pass the RC22 verifier against r's
  installed authority, and the policy suffix must be exactly
  `Sources[s].Through+1` for every foreign stream of v in it.
- **Install-time seal and anchor** are written to the stage directory as
  synced tmp files and renamed into the copy without replacing; the copy
  directory and the stage directory are both synced, because a rename across
  directories is durable only with both barriers. A copy is never left with a
  torn seal or anchor.
- **Opener exemption** (amends the RC18 cross-anchor ascending rule): a lower
  segment that spans exactly one index directly below a RESYNC anchor may be
  empty while an earlier run is present. A superseding install before any
  frame above the earlier anchor writes exactly that layout (step 10). Wider
  gaps, and empty segments below a RELEASE anchor, still fail closed. The
  opener cannot tell this layout from a single instance k that really held
  frames above the earlier anchor, was sealed at the later install and was
  then reclaimed out of order (the case the oz4 round-3 rule fails closed
  on). This is accepted: those frames are covered by the later anchor's
  checkpoint. A marker in the newer anchor saying the previous top segment
  was empty would remove the ambiguity; it would change the RC18 anchor
  layout and is left to a later task.
- **Receiver base** (amended in review round 1). The install of a copy's
  authoritative RESYNC anchor counts as published only when the root pointer
  exists and its manifest's cut for the stream reaches the anchor's base
  `First-1`. This is the precise form of "the anchor names a checkpoint other
  than the pointer's". An anchor of an older installed checkpoint is still
  covered, because checkpoints only advance; a stream that did not move
  between D2 and D3 keeps its D2 anchor under a D3 pointer.
  - **Unpublished** (a crash between install steps (2) and (3)): the copy is
    gated. It reports its pre-install Through (the end of its lower runs, or
    of the anchored base below the anchor) and keeps its pre-install
    checkpoint. `Ingest` refuses every frame (`ErrRejected` with
    `ErrResyncPending`), and no checkpoint is written, not even `Durable=0`.
    So nothing above an unpromoted install is covered or appended.
  - **Published:** the copy starts at `First-1`. When the pointer's cut is
    exactly the base, the exact ref at `First-1` comes from its manifest. A
    receiver checkpoint at or below the base is replaced by a fresh one at the
    base naming that ref, and is not LOST. If the pointer's cut lies above the
    base, the base ref is unknown and no checkpoint is written until a suffix
    frame arrives.
  - RELEASE-anchored copies keep the R15 rules; their base awareness is RC20.
- **Phase derivation.** `STAGED` versus `INSTALLING` is decided by whether the
  install root exists. `REPLAYING` versus `CURRENT` is decided by the root
  pointer plus the copies against the owed tails, which the caller supplies.
  The receiver does not add a RESYNC lag state to `delivery`; any phase other
  than `CURRENT` reads as `RESYNC`.
- **Control bodies.** `StageRequest`/`StageChunk` are Go values
  (`receiver.StageSource`, `receiver.StageHolder`). Their `HFSNCTL` codec
  comes with the transport. r asks for one piece per request.
- **Not implemented.** The receiver does not retire superseded stages or
  leftover `tmp-*` files: they stay intact, which "retired only after" allows.
  A manifest cannot name policies yet, because the RC22 verifier refuses any
  `Policies` entry.

### E6. Closure checkpoint field layout

The ordered closure checkpoint is an `HFSNOBJ` object of new kind 2
(`ClosureCheckpoint`; layout in Normal format). Its digest D is SHA-256 of the
exact object payload, like the authority hash. Fields, in byte order:

| Field | Meaning |
| --- | --- |
| `Checkpoint uuid` | Fresh, never reused |
| `Cluster, Closure uuid` | Must equal the authority's |
| `Authority Hash` | Installed authority at capture |
| `Promise *NormalRef` | Latest `TransitionPromise` of that authority lineage |
| `Predecessor *Hash` | Previous published checkpoint digest of this closure |
| `Cut SelectedRef` | K |
| `Volumes []VolumeCut` | `Volume uuid, Generation uuid, Cut SelectedRef`, one per member volume, sort by volume |
| `Sources []SourceCut` | `Stream OriginStream, Anchor u64 min=1, Through u64, Last *NormalRef` (`Anchor`: first sequence this checkpoint and its predecessor chain archive, 1 from genesis; `Last` absent iff `Through` is 0), every stream of every member volume created by any node in S or still in the obligation inventory, including outside-R origins; sort by stream |
| `Slots []SlotMapping` | Per selected slot after the predecessor's K: `Serial u64, Selection, Grant, Fragment, Choice NormalRef, Result *NormalRef`; sort by serial |
| `IssuedThrough u64` | Highest issued grant serial |
| `Unresolved []NormalRef` | Issued grants without a selected result |
| `Results []ResultObservation` | Observation per unresolved grant |
| `Graph []RecoveryNode` | Dependency edges of every unresolved and archived-needed frame |
| `Decisions []NormalRef` | Transaction refs (SN24): exactly the phase grants (kinds 40–53), COMMIT-selected at or below K in K's lineage, of every transaction whose `TxnResult` is not selected at or below K |
| `Baseline ArtifactRef` | `Name string, Length u64, SHA256 Hash, ChunkSize u32, ChunkRoot Hash` |
| `Catalog, Payload, Ledgers Hash` | Digests inside the baseline: catalog, payload set, claim/ID/home/handle ledgers |
| `Archive []ArchiveRef` | `Stream OriginStream, FirstIndex, LastIndex u64, First, Last u64, Artifact ArtifactRef`: one per (stream, contiguous instance range) the archive holds, `First..Last` the frame sequences, ranges of one stream disjoint and ascending; sort by (stream, `FirstIndex`) |
| `Pins []RetentionPin` | `Category u16 enum=1:11, Stream OriginStream, From u64, Holder *Launch, Reference Hash`; protected obligations kept outside the baseline |
| `Policies []NormalRef` | Latest `ReplicaPolicy` per (volume, replica) |
| `Evidence bytes max=65536` | External authority evidence |

All vectors are max 4096; a capture covering more new slots must checkpoint more
often (RC22 may revisit). Semantic rules for RC22: every `Slots` ref and every
`Unresolved`/`Graph` ref lies in a listed stream at or below its `Through`;
`Anchor <= Through+1`; K equals the newest `Volumes` cut's slot; `Unresolved`
equals the grants issued through `IssuedThrough` without a selected result; and
a `SourceCut` is not a selected cut. A manifest that omits an outside-R origin
whose fragment K selects (the W2 case above) is refused.

**Transaction refs (SN24, task `g15`, 2026-12-13; decided under the owner's
delegation, the owner may override).** A manifest names transaction frames
(kinds 40–53) only through the typed graph:

- *Codec.* `Decisions` entries must be phase-grant refs (kinds 40–53), and a
  slot's `Grant` may be a kind 3 grant or a phase grant. Every other kind is
  refused on encode and decode. The codec proves nothing about them.
- *Verifier.* `closure.Inputs.Transactions` carries the typed graph of the
  committed view (a `NormalRecovery` and its frames). Without it, any ref of
  kinds 40–54 in `Slots`, `Unresolved`, `Graph` or `Decisions` is refused
  (rule `decisions`). With it, the graph must be of the manifest's authority
  and pass `record.VerifyTxnGraph`, every such ref must be one of its frames,
  `Decisions` must equal the set in the table above (`closure.Decisions`),
  and every decision must lie inside a listed source cut.
- *Terminal transactions.* A transaction whose `TxnResult` is selected at or
  below K is not listed: the baseline `Ledgers` carry it.
- *Capture gate.* `Unresolved` still admits kind 3 grants only, so a
  checkpoint is captured between phase slots, never while a phase grant is
  outstanding. `Capture` and `VerifyFrames` still handle kind 3 chains only;
  a transaction chain's manifest is built by its caller.
- The cooperative transfer import still refuses a manifest with `Decisions`
  (Preferred-owner.md).

**RC22 implementation and decisions (task `pz4`, 2026-12-12).** The codec is
`record.EncodeClosureCheckpoint`/`DecodeClosureCheckpoint`
(`internal/journal/record/normal_closure*.go`, golden vector
`testdata/normal3_closure_checkpoint.hex`); the verifier and a capture from a
simulated committed view are `internal/checkpoint/closure`. Object kind 2 was
still free and is kept. Each rule below that the table left open is
**decided 2026-12-12 under the owner's delegation; the owner may override.**

- *Sets.* `Volumes` (1–64) sort by volume, `Sources` (min 1) by stream, `Slots`
  by serial, `Archive` by (stream, `FirstIndex`) with ranges of one stream
  disjoint and ascending in both index and sequence, `Pins` by their complete
  encoding; equal keys are refused. `IssuedThrough` is at least 1. The 4096
  vector bound stays.
- *Inputs.* The verifier takes the installed authority, the obligation
  inventory (every stream that must be listed, outside-R origins included), the
  predecessor manifest and the latest `TransitionPromise` ref of the authority
  lineage as explicit inputs; it derives none of them. A named predecessor that
  is not supplied, or whose digest or closure differs, is refused.
- *Promise.* `Promise` must equal the supplied ref, and both are absent for a
  genesis lineage. Per RC01 P1 and P3 the field is evidence only: a checkpoint
  never reads, raises or replaces a participant's control-root promise floor,
  and the caller obtains the expected ref from the retained transition
  evidence, not from the checkpoint.
- *Volumes and K.* Exactly one cut per authority member volume, in authority
  order, with the member's generation; every cut has K's authority hash and
  sequencer and lies at or below K.
- *Coverage.* A frame is covered when its stream is listed and its sequence is
  in `[Anchor, Through]`; a frame below `Anchor` is in no archive of the chain
  and is not covered. Every `Slots` ref, every `Unresolved` grant and every
  `Graph` frame and dependency must be covered. An `Archive` range lies inside
  its stream's `[Anchor, Through]`; streams still retained need no archive. A
  pin names a listed stream.
- *Slots.* Serials run without gaps from 1 (no predecessor) or the
  predecessor's K+1 to K, and the last one is K's certificate. A slot's
  selection and grant share one stream and are both written by K's sequencer
  launch; its choice, fragment and result share one stream (the origin's).
  The mechanism: a selection's predecessor must have the same authority and
  sequencer and the previous serial (`validPredecessor`), and the record codec
  binds a selection's creator to its slot's sequencer, so every slot of a chain
  ending at K is K's sequencer's. For the same reason a chain never crosses a
  transition: when the predecessor's K has another authority or sequencer, the
  new lineage's `Slots` restart at serial 1 (the old lineage's tail is in the
  baseline the transition materialized). `Slots` is empty only when K is the
  predecessor's K.
- *Issued frontier.* K is the newest selected slot when the capture gate
  closes, so `Unresolved` holds exactly `IssuedThrough - K.Serial` grants, all
  issued by K's sequencer and none a slot grant. `Results` holds one PENDING or
  INDETERMINATE observation per unresolved grant (TERMINAL needs a selected
  result, which the gate excludes), and every unresolved grant has a `Graph`
  node. Reason: the alternative, K below the newest selection, would make
  `Unresolved` a mix of truly open grants and selected-but-uncaptured ones,
  which no count or byte check can tell apart; gating selection makes the
  frontier exact and checkable. Open-only results follow, because a result
  that is TERMINAL is by definition bound to a selection after K.
- *Policies.* A `Policies` ref must be a `ReplicaPolicy` (kind 33). No
  `NormalRef` can name kind 33 until RC18 defines it, so a non-empty `Policies`
  is refused today.
- *Bytes.* A separate byte check binds each slot: the selection is at slot
  (K's authority, K's sequencer, serial), names its grant and choice and
  chains to the previous slot's selection (so no forked selection with the
  right serial passes), the grant is for the same slot, the choice lists the
  fragment, the fragment encloses exactly the grant bytes and the result names
  grant and selection. Each unresolved grant is a grant of K's lineage at a
  distinct serial in (K, `IssuedThrough`], so with the count rule its serials
  are exactly K+1..`IssuedThrough`.
- *Capture.* Capture reads only durable stream prefixes (A's synced ledger,
  never its RAM overlay) and fails when K's chain is not in them. It produces
  no baseline or archive and is not wired into any service.

### D04 and D05 simulation step lists

**D04: receiver behind retention, repeated interrupted snapshot install (RC21).**
Five sim nodes, seeded bus, crashable disks; volume v with R = {A, B, r}, an
outside origin W, oracle = `sim.CheckConcurrentHistory`.

1. Run a workload through W and A until v's streams roll at least three
   instances each; publish closure checkpoint D1 at K1.
2. Partition r. Continue the workload two more instances. Publish D2 at K2.
3. Check: every (r, s) lag entry reads BEHIND (A, B and W are up, so D9 finds
   a holder for each need); no holder can release past r's floor (r is
   `INCREMENTAL`); a trim attempt at A, B and W aborts with blocker `REPLICA`
   and drops its lease (a concurrent membership change is not excluded).
4. OFFLINE case: hold Bulk DATA of W's stream from W to A and B for a few
   frames, so only W holds W's frames n..m; reconnect r with n beyond r's copy,
   then partition W. Check (r, W's stream) reads UNAVAILABLE cause OFFLINE,
   other streams stay BEHIND or catch up, and a trim at A and B still aborts
   with `REPLICA`. Heal W and the held DATA; partition r again.
5. Operator approves `BASELINE_REQUIRED` for r naming D2. Trim at A, W and B to
   the last sealed instance at or below each stream's D2 cut; check the
   anchors, the opener after each trim crash, and that r's lag reads RESYNC.
6. Reconnect r. For every staging boundary (after `INTENT`, after `manifest`,
   after each chunk's tmp write, link and directory sync, after `STAGED`, after
   each old-copy seal, after each RESYNC anchor and before and after the root
   pointer): crash r with data
   Lose/Keep/Tear, restart, and resume. Repeat with a holder crash mid-chunk and
   a corrupted final chunk (expects `STAGING_BLOCKED`, preserved).
7. Check after each restart: no partial stage visible to reads; no chunk
   re-fetched that was final and valid; lag never `CURRENT` before replay;
   every copy of r reopens (old run sealed below its RESYNC anchor, rule 4).
8. Finish `REPLAYING`; check r's installed state equals the oracle at the
   newest K, every copy opens anchored, and A writes `RESYNC_COMPLETE`. Then r
   releases its old runs below the RESYNC anchors, crashing at each unlink; each
   copy still reopens and no new anchor is written.
9. Promote a new A mid-step 6 (second seed): the new A re-asserts the policy
   (`REASSERT`, same serial) before any release; staging continues against D2.
10. Superseded stage after install (second seed): after step 6's install at
    D2 has published its root pointer and before r ingests any frame above its
    RESYNC anchors, partition r,
    publish D3 and approve a new `BASELINE_REQUIRED` naming D3. Install at D3,
    crashing after each seal and each anchor: check every new anchor has index
    1 + max(instance, anchor index) and a higher first sequence, retries write
    no duplicate anchor, every copy reopens with the empty segment between the
    D2 and D3 anchors, and replay completes. Third seed: supersede the same way
    after step 8, once r has reclaimed the old runs below the D2 anchors.
11. Add a fourth replica q after step 5: check the membership transition
    writes `BASELINE_REQUIRED` reason `ADDED_REPLICA` and q enters by staging,
    never as `INCREMENTAL`; in a second seed add q before any release and check
    it enters `INCREMENTAL` and blocks the next trim until it catches up.

**RC21 coverage of D04** (decided 2026-12-12 under the owner's delegation;
the owner may override). `simtest/trace_resync_test.go` runs steps 1, 2 and
6-8 with r = B on its own crashable disk. Step 6 crashes r once at every
durable staging and install boundary under Lose, Keep and Tear, with a holder
crash mid-chunk and a corrupted final chunk. Step 7's checks run after each
restart. They include the review round 1 assertions: before the pointer
names D, no copy reports more than its pre-install Through or checkpoint, and
the first frame above D's cut is never appended. Step 8 checks that each
behind copy's checkpoint is re-asserted at D's cut with the manifest's exact
Last, then covers replay to `CURRENT`. Step 9 is covered on the receiver
side only: a `REASSERT` frame continues the stage. Step 10 is covered for its
first seed, including the exact anchor index 1 + max(instance, anchor index). The world's history passes `sim.CheckConcurrentHistory`. Because
no baseline producer exists, the baseline is synthetic, so "installed state
equals the oracle at K" is checked as copies equal to every origin's frames
through the tail. Steps 3-5, the old-run release in step 8, a real promotion
in step 9, the third seed of step 10 and step 11 need the trim executor,
delivery base awareness or A's membership transition (RC20, W3).

**D05: slow async disk, full queue, exhausted reserve (RC19).**

1. Same topology; give r a disk whose syncs take 50x the others.
2. Run an open-loop workload until r's `CatchUp` credits are exhausted; check
   new grants for the closure are throttled, admitted ones complete, nothing
   is dropped, and every node's queued RAM stays under its configured bound.
3. Shrink the journal reserve below the next instance; check admission pauses
   before any checkpoint or recovery-metadata write fails, and the report shows
   the oldest retained position and age, bytes behind per (r, s), reclaimable
   bytes and blocker `REPLICA`.
4. Check no release happens while r is `INCREMENTAL`, and the oracle passes.
5. Restore r's disk speed; check lag drains to `CURRENT`, a release then
   succeeds and admission resumes. Long-outage space claims stay bounded by the
   archive rule in E1.

## Scoped v1 local implementation and evidence

The remaining sections describe exactly the existing bounded single-source v1
checkpoint package. Their codec and tests preserve their original scope and bytes;
none implements the all-origin manifest, authenticated source-release or bootstrap
contract above.

`internal/checkpoint` implements bounded local checkpoint publication and source
segment reclamation for explicitly admitted disposable single-node callers.
It requires trusted external authority and retention implementations. It adds no
normal replication verifier, ACCEPT record, emergency authority, automatic
single-node write policy or daemon/lab deployment.

The existing `fsservice.New` path still requires genesis. **Never trim its source
stream.** A future service integration must hold the read/apply/ownership gates,
seal and refresh its selected source horizon, call `Result.Capture`, publish the
checkpoint, and use `checkpoint.Recover`, `segment.OpenCheckpointSuffix` and
`apply.Resume` on every later recovery. Its allocation/collision checks must
include archived frames and permanent external reservations, including
unselected creation attempts, and its structural UUID allocator must exclude
archived segment identities. No service permission or retention grant is inferred.

## Consistent immutable cut

A successful apply `Result.Capture` requires its independently selected `Through`
to end on a verified segment SEAL. The caller excludes source mutation, reads,
apply and administrative changes during capture; the authority retains all
commit/closure/serving gates. The selected effects remain the exact complete
protected effect list, beginning with VOLUME_INIT. Through can include trailing
structural and unselected frames; the last applied source effect and the
contiguous backing slot remain separate positions.

`storage.Capture` exports/synchronizes the complete catalog, then makes independent
byte copies of every live regular payload, including unlinked pinned objects and
logical holes. These bytes do not share mutable files or native hard links with
the working store. The image retains raw names/text, exact metadata, namespace
revisions/tombstones, parent/reference ledgers, active/released pins, retired
allocation descriptors and operation receipts. Hash/size verification rejects a
catalog whose bytes do not match its independent payload copy.

The baseline also preserves **every original source frame from genesis through
the seal**, selected or unselected. The segment validator checks exact sequence,
OPEN/SEAL linkage, unique segment IDs, predecessor references, counts and original
byte hashes. This preserves allocation attempts, requests and session claims,
prepares/decisions, operation identity/deduplication, configuration/authority,
uncertainty-resolution and lifetime evidence. Prefix frames are permanent
checkpoint contents and remain available for later dependency resolution. External
referenced artifacts and cross-home closure remain the trusted authority's
responsibility; their mere hashes do not establish recoverability.

This is intentionally bounded segment reclamation, **not semantic-history
compaction**. Archived source bytes are duplicated and retained permanently;
checkpointing can increase total space. All admitted histories and their
permanent evidence still count against apply's default 4096-frame/64 MiB source
limits. Defaults additionally bound payload copies to 64 MiB and the complete
encoded artifact to 192 MiB (hard maximum 1 GiB). Before initial encoding, Publish
also bounds each nested vector count, frame/source bytes, payload bytes, catalog,
proof and aggregate raw input; its exact encoded-size check additionally accounts
for JSON/base64 overhead. Catalog/proof/progress limits
also apply. Callers must admit aggregate storage for every retained baseline,
orphan, reservation, failed workspace and temporary copy. Snapshot copies use
logical bytes, so sparse holes count in the budget. No unlimited-write or net
space-recovery claim is made.

## Authority and publication

The checkpoint root is separate, private, caller-owned and administratively
immutable. The caller admits ancestor/descendant/mount safety and excludes all
other writers. `Authority.Enter` authenticates the exact manifest and opaque
checkpoint evidence and holds ownership, source, selection, membership and
checkpoint gates. It returns a nonnil release. `AuthorizeBaseline` independently
binds the exact baseline SHA-256 to the source digest and selection, and must
establish that these payload/catalog bytes are the corresponding installed state.
On restart it must authenticate the accepted baseline digest; a syntactically
valid local manifest, checksum or APPLIED pointer is insufficient. There is no
production implementation or permissive fallback. Tests use explicit fixture
baseline digests and disposable authority/protection data.

Version 1 artifacts use deterministic canonical Go JSON. Source/catalog/payload
bytes and proof bytes are base64; UUIDs/hashes in checkpoint structures are fixed
byte arrays. The catalog itself uses the backing store's strict versioned codec,
including base64 raw names. Decoding requires exact canonical re-encoding,
rejecting alternate, missing/duplicate/unknown fields and trailing data.

Publication writes these exclusively with mode 0600:

1. `baseline-<uuid>.hfb`: version, complete stream identity, canonical catalog,
   independent payload byte vectors, all exact prefix frames, selection/proof,
   backing slot and applied source reference; file sync then root sync.
2. `manifest-<uuid>.json`: version, fresh checkpoint UUID, volume, generation,
   sealed Through, exact baseline byte length/hash, required suffix sequence
   (Through + 1), external checkpoint evidence; file sync then root sync.
3. `CURRENT.tmp-<uuid>`: version, checkpoint UUID, exact manifest length/hash;
   file sync and root sync, atomic rename over `CURRENT`, then root sync.

A checkpoint UUID is never reused, including after an interrupted attempt.
Older immutable artifacts and all orphans remain. New publication cannot regress
or replace a differing source/selection prefix or change stream identity.
History-generation transitions require a future explicit recovery protocol.
`CURRENT` here belongs to the separate checkpoint root, not backing storage's
local CURRENT or journal CHECKPOINT_ACCEPT. Storage StageCheckpoint and
PublishCheckpoint remain local barrier primitives with mutable-payload catalogs;
they are never used to authorize this reclamation protocol.

## Dependencies, boundary and crash recovery

`Trim` loads CURRENT, enters authority gates, rechecks the exact current pointer,
verifies its complete manifest/baseline and revalidates all surviving source bytes.
It then obtains a fresh `RetentionDependency` lease. A grant must bind the exact
manifest digest and Through, contain nonempty bounded proof and explicitly
establish complete knowledge of assigned replicas, transfer/promotion/emergency/
checkpoint pins, recovery holds and advertised point-in-time recovery plans.
Any unknown category, missing implementation or conflicting binding blocks all
deletions. Replica coverage must be durable; partner memory ACK never suffices.
The dependency implementation must hold its gates through the final unlink sync.
Future multi-node policies remain external; this package supplies no fake
empty-membership or implicit no-holds implementation.

After these checks Trim re-syncs CURRENT and its root, writes/syncs
`reclaim-<uuid>.json` containing the exact manifest and root-syncs it, then removes
only verified closed source segments covered through that seal. It unlinks in
ascending sequence order and directory-syncs **each unlink before starting the
next**. A stale reclaim file is evidence only; every retry/restart reacquires
fresh authority and dependency gates. No timestamp or largest-record heuristic
is used. Open segments and every later frame remain.

`VerifyCheckpointSource` handles obsolete segments that survived a crash. It
locates the earliest remaining segment, derives its predecessor only from the
fully verified immutable prefix, verifies the complete surviving OPEN/SEAL chain,
compares every surviving archived frame byte-for-byte, rejects a suffix OPEN
that reuses any archived segment identity (even after its source file is gone),
and rejects an interior
gap, missing required suffix, changed prefix or torn/corrupt source. Ordered
per-unlink sync permits only a missing leading portion of the archived prefix.
It performs no repair/truncation. The caller must retain its outer recovery,
source-retention and visibility gates across `checkpoint.Recover`, opening the
suffix and the complete `apply.Resume` operation. Recover releases its internal
Authority.Enter lease on return; that lease alone cannot protect the later
recovery sequence. No source append/trim, baseline change or serving may occur
in that interval. `OpenCheckpointSuffix` yields only frames after
the final archived seal, even when obsolete source files remain.

`apply.Resume` validates/authenticates the baseline, reads and authorizes the
complete archive-plus-suffix selection, checks identity, history and backing-slot
correspondence, and then copies the immutable baseline into fresh empty private
data/journal roots. Progress also requires a fresh root with exact mode 0700 and administrative owner
validation before any destination write, preserving all
old attempts. No old APPLIED or dirty working tree becomes a baseline. It applies
only new selected effects, resolving earlier MUTATION/PREPARED dependencies and
exact operation retries from the permanent archive. Resume's Result.Advance takes
a freshly verified checkpoint suffix reader; it combines that suffix with the
retained archive internally. Result.Capture can establish the next sealed cut.

## Local validation

OS temporary-root tests also interrupt every checkpoint/trim hook and recover
using fresh destinations; these establish syscall error outcomes rather than
power-loss behavior. OS temporary-root and VFS tests verify real independent payload restoration and
namespace/metadata outcomes, shrink/extend, old IDs after name reuse, exact retry
slot mapping, PREPARED-before-baseline/INSTALL-after-baseline, live pin release,
reclaim, released pin tombstones and retired allocation persistence across a
second baseline. Corruption and authority failures are rejected before writing
fresh destinations; unknown dependency categories and corrupted CURRENT,
manifest, baseline or source block reclamation.

The simulator crashes at all checkpoint publication, reclaim-boundary and ordered
unlink/barrier hook occurrences under data Lose/Keep/Tear and namespace Lose/Keep.
Additional injected artifact write and file-sync errors cover partial baseline,
manifest and pointer creation. Recovery proves either complete genesis remains
before publication, or authenticated immutable baseline plus required suffix
produces expected bytes, namespace and revisions, including after a second crash
and trim retry. These are local model/syscall tests. Native FUSE, FreeBSD/ZFS power
loss, replica failover and lab VM tests retain their separate gates; none ran here.
