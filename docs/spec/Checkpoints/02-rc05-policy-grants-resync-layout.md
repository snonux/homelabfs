# Checkpoints, bootstrap and all-origin reclamation, part 2 of 3: RC05 E3-E6: replica policy, grants, resync, layout

> **What:** part 2 of 3 of
> [Checkpoints, bootstrap and all-origin reclamation](../Checkpoints.md),
> lines 355-745 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the replica policy record, retention grant
> categories, resync staging and the closure checkpoint field layout.
> **Sections:** E3. Replica policy record, persisted across promotions; E4.
> All-origin retention grant categories; E5. Resync transition and chunked,
> resumable staging; E6. Closure checkpoint field layout. This summary is not
> normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
### E3. Replica policy record, persisted across promotions

The checkpoint-resynchronization transition of
[Journal storage](../../Journal-storage.md#long-outages-and-bounded-storage) is a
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

**Approval of a request** (task hb5). Both approvals that `RoleConfig.Resync` writes are
SHA-256 over these parts in this order, and nothing between them:

| Part | `BASELINE_REQUIRED`, `OPERATOR` | `INCREMENTAL`, `RESYNC_COMPLETE` |
| --- | --- | --- |
| text, with a zero byte behind it | `HOMELABFS-RESYNC-OPERATOR-1` | `HOMELABFS-RESYNC-COMPLETE-1` |
| three IDs, 16 bytes each | cluster, volume, replica | the same |
| hash, 32 bytes | the installed authority | the same |
| hash, 32 bytes | D | the SHA-256 of the policy frame that is complete |
| serial, 8 bytes, big endian | that of this policy | the same |

Every reader computes it again. It refuses the newest
policy of a replica, and says so, if the approval differs, the authority or the creator is not
the installed one, the pair of policy and reason is another one, or a policy of the chain that
it can see does not name the one before it with the next serial. `REASSERT` is refused too, as
nobody writes it. Then r installs nothing and A writes nothing behind it. The digest binds the
policy to what it says; it is no signature. A's stream vouches for who wrote it.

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
   `ChunkSize` (4 MiB). It travels in pieces that fit the connection's
   message limit (Normal format, "Staging control bodies").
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

A holder reads what a request asks for and not the whole checkpoint
(`receiver.StageFiles`): the manifest must hash to D, the chunk table to
`ChunkRoot`, and each chunk to its table entry every time it is read. A file that
is damaged or gone is `NOT_HELD` for what depends on it, and is reported. The
table is in no file, so an artifact of more than one chunk is read once more to
make it. A request begins no read after 5 s in the daemon; then the answer is
`BUSY`. The holder keeps the manifest and the tables of the last two checkpoints
asked for, and drops them after 5 minutes without a request, or 50 if a table is
not finished, unless it is that of a baseline that names claim artifacts. A checkpoint takes over what was read of the artifacts that the
kept ones name too. One request at a time reads the disk.

D must be the checkpoint that `CURRENT` or the root pointer names when its
transfer begins; later the pointer may move on. With a resync on request
(`RoleConfig.Resync`) A also serves each D that the newest policy of a replica
of the installed authority asks for, if that policy is a valid
`BASELINE_REQUIRED`, and the manifest of that D's predecessor, wherever `CURRENT`
is. That ends with the policy that completes or supersedes it. A keeps these in
memory beside the last two, at most one for each other replica, so replicas that
fetch different ones do not displace each other. A notes them when it reads its
journal for its own work. A request of a peer never reads the journal, and opens
one manifest for each of them at most. Until A has read the journal under this
install, or while it appends a policy, a D that it does not know is `BUSY` and not
`NOT_HELD`.

Nothing deletes a published checkpoint from the closure store today. **Whoever
adds that must keep the manifest and the artifacts of every D that an
outstanding policy names, and the manifest of its predecessor**, until a later
policy completes or supersedes it. A file that is gone is `NOT_HELD`, and that
request can then only be superseded.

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
  (`receiver.StageSource`, `receiver.StageHolder`). Task 4m5 implements their
  `HFSNCTL` codec and sends them on bulk. r asks for one piece per request.
- **Retirement** (task ib5): `Receiver.RetireResync`, behind an install on request and once
  after a start. The newer stage must be installed, not just `INSTALLING`:
  [what is removed](../Checkpoints-W3-cleanup.md#superseded-resync-stages).
- **Policy driver, on request** (task hb5; `RoleConfig.Resync`, off by default; not together
  with the next one). Nothing begins without an operator.
  - *Request* (`CatchUp.RequestResync`, only at A). A names the checkpoint D that `CURRENT`
    names, if it is of the installed authority and reads whole. If the newest policy of r
    already asks for D, that is the answer and nothing is written. If `CURRENT` moves while A
    reads D, A begins again with the new one, five times at most. A request for another D that
    is not complete is superseded: a file of that D may be damaged or gone, so to wait for it
    could last for ever. If the present launch of r confirmed every foreign stream of D up to its
    cut, the request is refused; if A knows less than that, it is taken. A frame that r
    confirmed and that A has with other bytes refuses it.
  - *Append.* A writes under the lock of its own stream, and asks there once more whether the
    install of the authority still stands and is open. A disk without room refuses.
  - *Install.* r works beside its steps. After a failure it waits a minute, but
    2 seconds if it had no connection to A or lost it. While A answers `BUSY` it asks on. First it finishes an
    install that ended between its first changed copy and the root pointer
    (`Receiver.FinishResync`): the gated copies take no frame, so no later policy may leave
    them. It takes the stage that the newest anchor names, under the policy of its `INTENT`,
    whatever A's newest policy is, checks all its bytes again and fetches nothing. `STAGED`
    stands for the RC22 check, so the predecessor is not needed again. If that fails, a newer
    checkpoint can still be installed over it. Then r follows its newest policy. While the install
    changes the copies and reads D back, r writes no receiver checkpoint. A flush pass skips that time, since
    it would hold r's own stream, and so every write of a client at r (`Receiver.lockInstall`).
  - *Another authority* stops an install before its first changed copy, also without a
    promise (`receiver.Config.MayInstall`). From the first changed copy to the root pointer
    nothing stops it, which is short; it then counts as done before the new authority. The last
    checkpoints of the round are still written.
  - *A damaged installed checkpoint* (`receiver/mend.go`, only with `RoleConfig.Resync`; any other
    receiver refuses to open). The root pointer, the manifest or an installed file of D does not
    read, twice. r notes the trace of a loss and goes on without D.
    **What a receiver checkpoint may still claim:** nothing for a copy with a RESYNC anchor. All
    below that anchor was only in D, and `Durable` names a whole prefix, so it cannot leave that part
    out. r writes no checkpoint for such a copy and shows none, neither in PROGRESS nor in a
    reply. A new launch of r thus has no word about it that a trim anywhere could rest on. The
    same copy is refused to readers, trims, releases, inspection and restore. Copies without
    such an anchor go on as before. The copy still takes frames, since A's stream may name the D
    that ends this. What r confirmed before it saw the damage cannot be taken back: within a
    launch `Durable` never goes down. That is as with any file that goes bad after it was
    confirmed. r looks at each start and while a request is open.
    It ends in one of two ways. (1) A later D is installed; of the damaged one only the pointer
    is read. (2) Without that r writes each bad file again from the chunks of the stage,
    checked, through a synced tmp file and a rename (`MendInstalled`); a bad root pointer is
    published again from the newest stage that the anchors of the copies name; an older one may be
    retired. If the pointer reads again meanwhile, r goes by it: what it does not cover is held
    until its install ends. Then all is read whole, and the
    checkpoints that waited are written. The damaged bytes stay as `damaged-*` beside the stages. A bad
    chunk or manifest is not mended, and only a later D helps. A may refuse to order one until r
    restarts, since the word that this launch of r gave before still stands.
  - *A damaged copy* (`receiver/badcopy.go`) does not stop an install that covers its stream. The
    install moves the directory of the copy to `replica-v3/divergent-evidence/`, changed in
    nothing, and begins an empty copy with a RESYNC anchor at `Through+1`. It does so only if
    the files do not read twice for a reason of the disk, no cut last write explains it, every own
    journal of r is read, the note of the loss is durable, and r confirmed no other frame at
    `Through` than D names. Frames above `Through` that r confirmed are lost with the copy: it is LOST,
    and nobody may rest on it, until its origin has sent them again. If the origin has let
    them go, it stays so. In every other case the install fails before it changes a copy.
  - *Way back.* A writes `INCREMENTAL` once the present launch of r confirmed every stream of the
    policy's suffix up to `Start-1`, and A's own stream up to the policy. **This is what complete
    means here.** `CURRENT` also wants every owed tail reached, and A cannot tell that of a
    moment, since the tails grow with each write. What comes behind the policy is under the
    ordinary lag rules. The proof is r's receiver checkpoints, whose bytes PROGRESS brings from
    r's own stream; a trim rests on the same. After a restart A reads the request in its
    journal and gets the checkpoints with the next session. If this fails for one replica, A
    tries that one again after a minute; the others go on.
  - *Limits.* A damaged copy of A's own stream hides the policy, so r cannot follow one. r must be able to take A's stream up to the policy. If frames of A below D's cut
    are gone from A's journal and r never had them, r does not see the policy. If the root
    pointer names D already, a request for D installs nothing, also if a copy lost frames
    since. The first policy frame pins A's own journal from there on (RC22 cannot name a policy
    yet), so with retention that journal grows until the next authority. The installed files
    are read whole at each start and while a request is open, not in between. A copy that
    begins at the anchor cannot show the frame that D covers, so `CopyExtent`, `takeover-plan` and
    `replica-inspect` say that they do not know.
- **Policy driver, by capacity** (`normalnode.driveReplicaResync`, once a second, off by default).
  Before A writes the first policy that names D it reads D whole from its store. If
  that or the writing fails, A tries again after a minute, and reads D again first. While every
  replica has its policy for D, a step reads only `CURRENT` and the manifest. Both
  sides remember in RAM where their scan of A's journal ended, with the latest
  policy of each replica; another source, a trim or an error starts it anew. A
  policy below the base of the journal or copy counts as none.
  r first ends an install whose root pointer is there. A copy of A's journal that r has and
  cannot read is an error, not a missing policy. r changes no copy once a promise closed the
  authority. r reads the installed D whole before the first frame goes for it (the end of
  B's pin), and in a step again only after an install, in a new round, after an error,
  or 10 minutes after the last time (`receiver.InstalledRecheck`). Damage found then is
  reported, and D frees nothing more until it reads whole again.
- **Not implemented.** A manifest cannot name policies yet, because the RC22 verifier refuses any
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
  and pass `record.VerifyJournalTxnGraph` (`VerifyTxnGraph`, but B's RAM-only
  acceptances of A's own work may be absent where A's frames prove them; r15,
  2026-12-27), every such ref must be one of its frames,
  `Decisions` must equal the set in the table above (`closure.Decisions`),
  and every decision must lie inside a listed source cut.
- *Terminal transactions.* A transaction whose `TxnResult` is selected at or
  below K is not listed: the baseline `Ledgers` carry it.
- *Capture gate.* `Unresolved` still admits kind 3 grants only, so a
  checkpoint is captured between phase slots, never while a phase grant is
  outstanding. Ordinary `Capture` refuses phase grants. Since r15 slice 5c,
  `CaptureMixed` maps a mixed chain with phase grants for HFSNOBJ 3.5.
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

