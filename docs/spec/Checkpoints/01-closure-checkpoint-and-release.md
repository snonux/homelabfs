# Checkpoints, bootstrap and all-origin reclamation, part 1 of 3: Closure checkpoint, publication, retention, RC05 E1-E2

> **What:** part 1 of 3 of
> [Checkpoints, bootstrap and all-origin reclamation](../Checkpoints.md),
> lines 7-354 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the ordered closure checkpoint, publication and
> bootstrap, retention and source release, and RC05 E1-E2 (release union,
> source release record and stream anchor). **Sections:** Ordered closure
> checkpoint; Publication, restart and bootstrap; Retention and source
> release; Release, anchored suffix, resync and closure layout (RC05
> addendum). This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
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

The manifest ([field layout](02-rc05-policy-grants-resync-layout.md#e6-closure-checkpoint-field-layout)) records
authenticated baseline/catalog/payload digests, all original
origin stream identities/contiguous source cuts and slot-to-fragment predecessor
mapping, every exact decision/result/claim, dependency edges, complete authority/
promise/issued-frontier evidence and protected source/retention obligations. A
source cut is not a selected cut: one stream may contain unselected/staged and
structural bytes. K may select W1's first fragment, W2's first and W1's second,
including W2 outside placement. A checkpoint at W1's latest local position without
W2's required graph is incomplete. See the
[worked coverage checks](../Takeover.md#worked-source-coverage-checks).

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
private roots. It is not normal ServingReady until [Takeover](../Takeover.md)'s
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
[backup capture contract](../../Snapshots-and-restore.md#complete-all-origin-recovery-sets)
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
[Normal format](../Normal-format.md#release-anchor-policy-and-staging-rc05-addendum);
delivery effects (D8, D9) are in the
[R12 addendum](../Replication-protocol.md#async-delivery-obligations-r12-addendum).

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
E5). Anchors are immutable, unlinked only by compaction (below), and strictly
increase in index; the highest valid anchor is authoritative. A release whose whole range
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
  the 1024 bound applies to retained instances (lower runs plus suffix). A
  stream with more than 4096 anchor files fails closed (`ErrLimit`).
- **Anchor compaction** (task ib5). When nothing else is left below an
  authoritative RELEASE anchor, the lower anchors may be unlinked, in any
  order, followed by one directory sync
  ([rules](../Checkpoints-W3-cleanup.md#anchor-compaction)).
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
  the anchor starting at N+1). While the newest release is undischarged no
  other is appended (task ib5). If it is discharged, names the same checkpoint
  and ends at a whole retained instance below N and above every anchor, the trim
  uses it and releases that shorter prefix; the next one goes on to N (task hc5:
  where N moves on in every pass, a stream was never trimmed). Any other release
  frame is ignored, never reused. When the anchor exists, the frame at N is gone and no matching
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
  Trim never reads an intent back, and unlinks one only when it could not write
  it whole; retiring old ones is daemon GC
  ([W3 cleanup](../Checkpoints-W3-cleanup.md)).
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

