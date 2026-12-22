# Checkpoints, bootstrap and all-origin reclamation, part 3 of 3: D04/D05 step lists and the scoped v1 implementation

> **What:** part 3 of 3 of
> [Checkpoints, bootstrap and all-origin reclamation](../Checkpoints.md),
> lines 746-1001 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the D04 and D05 simulation step lists and the v1
> local checkpoint implementation (cut, authority, crash recovery, tests).
> **Sections:** Scoped v1 local implementation and evidence; Consistent
> immutable cut; Authority and publication; Dependencies, boundary and crash
> recovery; Local validation. This summary is not normative; the text below
> decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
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
include archived frames and external reservations (permanent where a partner
may hold a lost frame; task vb5), including unselected creation attempts, and its structural UUID allocator must exclude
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
