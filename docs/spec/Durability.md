# Durability and read freshness

> **What:** The durability and read-freshness contract (safety spec):
> acknowledgement boundary, completion, mmap and reads, and how the journal
> prefix is verified (per-commit read-back, complete verification, background
> check). **When:** Before any change that affects when a write is
> acknowledged, what a read may return, or journal verification.
> **Sections:** Confirmed decisions; Positions and acknowledgement boundary;
> Successful operation completion; mmap and guest buffering; Read freshness
> and authority; Journal prefix verification; Interrupted segment rotation
> (a kill in a rotation reopens as a torn tail); Unfinished reservation
> files (a kill inside reserve reopens; task f65); Known limits of storage step
> S4a (a full volume always reopens; reads end with `NO_SPACE` once the
> journal's service share is used); Known limits of storage step S4b (the
> catalog index is still a derived cache; an index mismatch blocks the pass
> after a confirmed second recount, refuses the open, or closes the store
> and blocks the service on its next operation); Reuse of the store across
> a restart (storage step S5 part 1, off by default: what a reuse trusts,
> how each part is checked, and the fall back to a rebuild from genesis);
> Journal trim (storage step S6, off by default: when a segment may be
> unlinked, how a trimmed journal reopens, what the redo merges);
> Performance consequence and validation. This summary is not normative;
> the text below decides.

> **2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md). Where this
> document speaks of a guest 9p mount or cache, the
> [cache domain rule](../NFS-guest-path.md#cache-domain-rule) applies instead.


Status: all-origin contract revised by `cz3`, 2026-10-31. Distributed runtime
and platform validation remain pending. The [bounded model](../../spec/tla/AllOrigin-results.md)
and [normal 3.0 representation](Normal-format.md) retain their stated scopes;
neither implements these syscall promises.
Scope is disposable lab/canary volumes. The local loopback and fixed-owner v1
results do not establish this behavior.

## Confirmed decisions

1. **Ordinary writes:** Paul selected option A, retaining the architecture's full
   acknowledgement rule for each mutation delivered to the daemon. Option B
   would permit local durable acknowledgements and defer required partner
   receipt to fsync. B changes the agreed normal-mode guarantee and would
   require corresponding architecture, replication, and recovery revisions.
2. **Stronger fsync:** Paul selected an initial scope of one durable local journal
   plus the synchronous partner's retained memory, like ordinary mutations.
   Alternatively add an explicit two-durable-copy mode, requiring durable
   ordered recovery evidence on the partner before a successful sync reply.
   The latter needs protocol, recovery, capability and failure-test work.

The [normal replication protocol](Replication-protocol.md) specifies exact serial
grants, origin-local durable choice, distinct-node memory acceptance, selected
results, committed RAM reads and all-origin recovery coverage. The option A
acknowledgement decision below applies to every admitted origin, including one
outside replica placement. Option B and two-durable-copy sync remain out of scope.

## Local payload integrity (store 3.0, task g55)

Step S3 of the [storage core design](../design/Storage-core.md) adds end-to-end
block checksums to the local store (store marker 3.0,
[layout](Backing-store.md)). What it changes for durability: **nothing.** A
command is still acknowledged after the same journal fsync; the store is still
rebuilt from the journal at every start; `data/index.db` is a derived cache
that is never fsynced and never read across a start. What it adds is
detection: every read verifies the blocks it returns and refuses a mismatch
with `IO` and no bytes, and a background pass (`Store.RunPass`) rereads
committed blocks and blocks the store after a confirmed mismatch. Since S4a
(`m55`, A6) the service starts that pass itself, always on: the first pass
one period after the start, then one per period (`pass_period_ms`, default
24 hours). A confirmed mismatch stops serving with `IO` and the reason
`payload-check-failed` (or `index-check-failed`); only a new service serves
again. A damaged, truncated, stale or missing `index.db` leads to
a rebuild or a clear refusal, never to wrong data being served.

## Positions and acknowledgement boundary

Distinguish per-origin received/durable source positions from global selected
and visible cuts, backing installation and durable checkpoints. Bind each to its
full history, origin/incarnation and exact selected dependency graph. The complete
ordered durable prefix may span several origins' pinned journals; neither a
single source maximum nor the owner's disk describes it.

Under A, successful mutation completion requires:

- valid installed all-origin authority, exact sequencer grant and filesystem
  authorization at the ordered committed cut;
- the origin's complete operation fragment, exact COMMIT, claim and selected
  result durably synced in its own contiguous journal, with older dependencies
  pinned to explicitly verified durable sources;
- the preferred owner's complete ordered retained RAM view and exact commit/result
  acceptance for a remote-origin write; for an owner-origin write, a distinct
  configured partner supplies the second retained copy; and
- the protocol's irreversible selected outcome and completed all-client visibility
  barrier before a successful response. Plain payload receipt is insufficient.

Local sync and partner transmission run in parallel. Receipt is necessary but
does not itself define commitment. A read following successful completion must
observe the committed result through the barrier below. Deferred application is
permitted only behind that barrier. Async delivery remains mandatory and
retryable, outside this reply path. No automatic local-only downgrade is allowed
when the partner disappears; explicit emergency mode is a separate contract.

Durability means recovery from the journal, not necessarily immediate syncing
of the backing data file. Journal retention/checkpointing must preserve every
acknowledged effect until a durable recoverable checkpoint covers it. This
requires functioning storage sync semantics; `sync=disabled` is incompatible.

One durable origin copy plus retained memory does not survive loss of that
origin's storage and the required second host's volatile tail, unless another
complete durable copy exists. Receipts prove retention when emitted, not perfect
knowledge that RAM still exists at reply: delayed pre-crash receipts and later
unobserved RAM loss are included in this accepted failure window. There is no
finite loss-window claim. An error, timeout or interrupted wait after admission does not prove the
operation was rolled back; retries need the commit protocol's identity and
reconciliation rules. Reads must never expose staged uncommitted backing state.

## Successful operation completion

This table applies at the native FUSE/daemon request boundary. A syscall may
produce several requests; short writes promise only the returned byte range.
Linux guest buffering is addressed separately below.

| Operation | Successful-return promise |
|---|---|
| Ordinary write without synchronous flags | Accepted byte range and metadata needed to recover it meet the full boundary above; backing-file apply can lag. |
| Write on O_SYNC open | Same boundary, with a barrier covering prior ordered writes on the file and all metadata needed for full file integrity; no second durable replica implied. |
| Write on O_DSYNC open | Same boundary for data and retrieval-critical metadata, including size/allocation changes. May conservatively perform the full O_SYNC barrier. |
| fsync(file) | All writes ordered before the barrier on this file, plus file metadata, meet the boundary and can be recovered. It does not imply parent-directory name durability or a transaction across files/volumes. |
| fdatasync(file) | As fsync for data and metadata necessary to retrieve it. A platform without a distinct primitive may use fsync. |
| fsync(directory) | Prior namespace changes ordered before this directory's barrier, and their required dependencies, meet the boundary. A filesystem that cannot supply this must reject the capability rather than report false success. |
| close / FUSE flush / release | No additional sync promise. Previously acknowledged mutations keep their guarantees; propagate available delayed errors through appropriate callbacks. Do not rely on release alone to report a late error to an application. |
| rename | Atomic committed namespace change, including replaced name and both parent dependencies, meets the boundary before reply. Ordinary POSIX cross-mount/cross-volume rename fails explicitly (EXDEV); the separate application transaction API is specified below. |
| unlink / rmdir / create / link | Committed namespace change meets the boundary before reply. Open-unlinked handles retain object identity/lifetime until release; replay must preserve the chosen semantics. |
| truncate / chmod / chown / timestamps and other supported metadata mutations | Their committed effects and dependencies meet the same boundary; no separate weaker metadata path. |

A conservative initial implementation can use a per-volume sync barrier rather
than minimize per-file dependencies. It must define concurrent admission order:
the barrier includes requests ordered before it, not unsynchronized future writes.
Sync success need not wait for every backing-file apply if replay is sufficient;
subsequent reads and metadata queries use the required committed logical view.
Ordinary namespace replies are deliberately stronger than local-filesystem
conventions that require a later directory fsync.

The explicit [cross-volume transaction API](Transactions.md) preserves separate
FUSE mounts while adding atomic rename/link across volume groups. Success requires
every participant's complete redo/dependencies, the coordinator decision/result
and participant installation evidence to meet the same local-durable plus partner
retained-memory boundary, followed by one shared visibility barrier. It does not
require a second durable copy. Foreign object homes create placement, recovery,
barrier and retention dependencies; ordinary operations touching such dependencies
must honor them too. A file/directory fsync is not an implicit application
transaction or a cross-volume snapshot. Missing evidence after the accepted
origin-storage/required-memory loss window gates the whole affected closure rather
than exposing a partial transaction. The transaction spec defines retries,
uncertain results, decision retention and the prerequisite model/platform checks;
no implementation or runtime evidence is implied.

## mmap and guest buffering

A writable mmap store dirties a page; it is not a daemon request and has no
per-store persistence or partner-receipt promise. MS_ASYNC schedules work without
a durability promise. Successful MS_SYNC must deliver the requested dirty range
and wait for a covering durability barrier, or the platform/profile must be
rejected. A later fsync must also cover the file's preceding dirty mapped data
under the verified platform contract. Concurrent unsynchronized stores require
application synchronization to establish which bytes the barrier covers.
munmap and process exit are not substitute sync operations. Syncing file data
alone does not establish durability of a newly created parent name.

Start native FUSE with writeback cache disabled and explicit zero entry,
attribute and negative-entry timeouts. Use buffered reads (`direct_io` off) only
with verified data invalidation/update behavior for local mutations and recovery;
zero metadata timeouts do not disable the page cache. Never set keep-cache across
recovery generations. Gate publication until the adapter can enforce freshness
for cached reads and mmap. If that is unavailable, a restricted direct-I/O profile
may be offered only with mmap explicitly rejected; it is not a replacement for
the required mmap-compatible canary profile. Adapter/library selection and actual
kernel tests determine supported flags, not this document.

Rocky's 9p `cache=mmap` adds guest writeback even when host FUSE writeback is
disabled. An ordinary guest write can return before reaching HomelabFS: proposed
A cannot be claimed at every guest write syscall on that evidence alone. The
deployment gate must trace ordinary writes, synchronous opens, msync, fsync,
fdatasync and directory fsync across the actual guest, bhyve and host stack.
Admit a buffered guest profile only with an explicitly documented guest-visible
sync boundary; if per-write A is required at that syscall boundary, failure to
propagate it blocks that profile. No-cache 9p disabling mmap does not solve the
full compatibility requirement. Historical SQLite/mmap success establishes
neither power-loss persistence nor cross-client coherence.

## Read freshness and authority

Any admitted node may accept observations for any volume. Initially nonowners
route them to the preferred owner's committed logical view. Capture the visible
cut under the closure gate; read the complete RAM overlay plus verified baseline
at that cut, including namespace, metadata, permissions, aliases and lifetimes.
Owner-local persistence and backing apply may lag. A read after successful write
completion must include that result. No staged candidate or partial backing redo
is observable, including through access checks and subsequent mutation planning.

Authority is rechecked before access/completion. All independent frontend/cache
reader domains participate in positive view barriers before successful mutation
completion, including cached pages, descriptors and mmap. Dirty data drain must
complete before a conflicting grant is frozen, without a drain/grant deadlock.
An unsupported barrier blocks that publication profile; TTL zero, daemon gating
or application advisory locks cannot replace it. The exact native/9p coherence
implementation remains pending and no single-writable-client restriction is
substituted for the required all-origin behavior.

On restart/transfer, reconstruct the full selected source/dependency graph and
fence old origin/sequencer/read-cache domains before readmission. The protocol's
complete sealed-origin survey or equivalent proven durable coverage is required;
two placement replicas, a new UUID or an etcd allocation cannot establish it.
Cooperative handoff may retain committed RAM ahead of new-owner backing apply;
crash recovery first establishes durable complete recovery coverage. Missing
history/continuity gates the closure rather than selects a stale local disk.

## Journal prefix verification (task f55, 2026-12-17)

Paul's rule "writes should not be slower the more data is stored" made the
per-commit reread of the whole local journal untenable (2.1 MB reread and about
312 ms per commit after 1000 commits). The observer decided, on 2026-12-17,
under Paul's standing rule, to keep a verified journal tail instead.

**Per commit.** The service appends, fsyncs, then reads back from the segment
file only the frames appended since the verified tail. Those frames pass the same
decode, sequence, segment digest, OPEN/SEAL, filename and stream checks as a
complete read. They must continue the tail and the applied history, with the
history digest's chain carried forward from its last value `D(n)`. The commit's own
durability proof is unchanged: its bytes are synced and read back from the
file before it is applied or acknowledged. As before f55, the read-back goes
through the operating system's cache (page cache or ARC); it proves the frames
are in the file, not that the media returns them. No on-disk format changed. The digest is
the chain `D(n) = SHA-256(D(n-1) ‖ len ‖ bytes ‖ selected-flag)` per frame in
source order ([Apply engine](Apply-engine.md); task k55 A1), so carrying its
last value forward equals recomputing it (property tests
`TestAppendHistoryEqualsReadHistory`, `TestChainDigestFromAnchor`).

**Complete verification** (a fresh reader through `Recover` plus `apply.Advance`,
which compares every frame with the applied history) still runs, and any
mismatch fails closed:

- at every open or restart, before the first serve;
- after any append, sync, read-back or apply error: the service blocks and the
  tail is invalidated, so only a complete verification serves again; a
  read-back error or an unexpected tail on an otherwise healthy commit falls
  back to the complete verification at once;
- whenever the tail segment's file identity or size is not what the tail
  expects, also right after a rotation (the open segment's SEAL rename keeps
  its identity; a replaced file does not), where the shape of the closed
  prefix is checked as well;
- when the writer or the authority differs from the one the tail was verified
  for (takeover);
- before a checkpoint relies on the prefix (the restart capture,
  `SuspendControlled`); the service has no trim.

**Background check.** A background goroutine rereads every verified segment in
pieces (64 KiB by default), compares it with the SHA-256 pinned when it was
verified, and fails closed (`journal-prefix-check-failed`) on any difference,
short file or missing file. It spreads one pass evenly over `PrefixCheck.Pass`
(default 5 minutes), also on an idle volume, and starts the next pass when the
period ends. It holds no lock that a commit needs, except that it decides a
missing file under sourceCut's read lock, after any commit in flight (a SEAL
rename), for the time of one cursor read. The
default is about 3.6 MB/s at the 1 GiB journal ceiling. Any read or open error,
including a transient one, fails closed (the service stops; a restart verifies
completely).

While the worker runs a command or commands are queued, the check yields, but
it still reads one piece per `PrefixCheck.BusyInterval` (default 100 ms): the
guaranteed share. A load that never pauses therefore cannot starve it. A full
pass takes at most `max(Pass, pieces × BusyInterval) + BusyInterval`, where
`pieces` is counted per verified segment when the pass starts (each
segment's size divided by the piece size, rounded up). By default this is
5 minutes up to about 190 MiB of journal, and about 27 minutes at the 1 GiB
ceiling. Damage to old bytes is found within two such passes, on
an idle or a busy volume. It cannot be turned off.

The share's cost under steady load is a fixed rate, not a fraction of
history: at most one 64 KiB read and SHA-256 per 100 ms (640 KiB/s), on the
background goroutine, holding no commit lock. Hashing one 64 KiB piece takes
about 55 µs on the test VM (1.2 GB/s), so the check uses below 0.1 % of one
core. Per commit it adds 640 KiB divided by the commit rate (about 2 KiB per
commit at 300 commits per second), however long the journal is. Test
`TestPrefixCheckUnderSteadyLoad` keeps sixteen writers committing
(about 500 commits per second, with the history limits raised so they never
block the service) and requires the load to still be running when a pass
ends or the damage is found. With a 20 ms share and 16 KiB pieces a pass of
33 to 39 pieces (counted at its start) took 0.66 to 0.78 s, within its bound
`max(Pass, pieces × BusyInterval) + BusyInterval`, and read about 1.6 to
1.7 KiB per commit. A corrupted old segment was found in about 0.1 s,
within the bound of two passes. With the share removed, no second pass
completed in 30 s and the corruption was not found within the 3.2 s bound.

**What is weaker.** Damage to old journal bytes while the process runs (bit rot,
a truncation, a replaced or reordered segment) is no longer found by the next
commit. It is found by the background check, or by the next complete
verification, whichever comes first. Until then, commits continue to append and
acknowledge on top of the damaged prefix. Restart, takeover and checkpoints
still verify everything first, so damaged history is never served after a
restart or captured into a checkpoint. Damage to the tail segment's verified
bytes is found the same way, because the read-back starts at the verified
offset. When a complete verification rebuilds the tail, it pins only bytes
it has compared with the applied history: a segment read back must hold
exactly the frames already applied, or the service blocks.

What still grows with history and has no trim: the verified history kept in
memory (every frame's bytes, `apply.Result`), the restart time (complete
verification and replay read the journal twice: once in replay and once to
rebuild the tail). Since S4a (`m55`) no commit writes a catalog image to
progress any more; only a controlled suspend publishes one (see
[Performance](../Performance.md)).

## Interrupted segment rotation (task b65, 2026-12-18)

A volume that confirmed saves always reopens (observer, 2026-12-18). A kill
inside a segment rotation is tail handling (S4 plan 4.1), not corruption:
the writer syncs the SEAL before it creates the next segment, so every
acknowledged frame is in the sealed segments. Found by the crash harness
(a65 findings F1 and F2, [Storage-crash-harness](../design/Storage-crash-harness.md)).

- **The stream ends in its SEAL** (killed before the SEAL's rename, or
  before the next segment's file). Recovery finishes the rename as before.
  Opening a writer adds no frame: the next OPEN is written by the first
  append, with the record it makes room for. The history replayed at open
  is therefore the whole stream when the verified tail is pinned (F1: the
  writer used to append the OPEN between replay and the tail check, which
  refused it as a changed prefix once). The prefix check is unchanged.
- **The newest segment holds no record** (killed after creating the next
  file, before its OPEN was complete). When it follows a verified SEAL and
  is empty, or holds only an incomplete first frame whose header is this
  stream's OPEN at the next sequence, recovery removes it and syncs the
  directory; the stream then ends in its SEAL as above (F2). No record is
  removed, so no repair authority is needed.
- **Still refused, and left on disk:** any complete frame in that file that
  is not a valid OPEN (a record in the "empty" tail), an incomplete first
  frame of another kind, stream or sequence, an empty or OPEN-less file
  that is the first segment (no SEAL before it: interrupted creation of the
  volume's journal), and any damage to the sealed segments before it (a
  corrupt SEAL fails their scan first). A complete OPEN followed by a torn
  frame is an ordinary torn tail and still needs `RecoveryOptions.Repair`.

Tests: `internal/journal/segment/rotation_cut_test.go` (both stream kinds,
every cut of the OPEN, a removal that must survive a crash losing unsynced
names, the mutants above) and `rotation_guard_test.go` (a corrupt complete
OPEN with records behind it, a torn first frame differing only in kind,
stream or sequence, an empty segment after a `PreviousSeal` anchor: all
refused and kept), and the harness cases `segment.before-rename`,
`before-create`, `after-create`, `before-remove`, `after-remove`, which
reopen, write again, reopen a second time and read every acknowledged byte
back.

## Unfinished reservation files (task f65, 2026-12-18)

A kill inside `fsservice.reserve` (O_EXCL create, write the 104-byte
record, fsync, directory sync) can leave its `allocation-*.hfr` empty,
short, or zero at its tail. The create that asked for it never reached the
journal: a create cites its allocation only after reserve returned. Such a
file used to refuse every reopen as `INVALID` (d65 finding F3, seed
`layer-dropped#3/live/seed236`). A volume that confirmed saves always
reopens, so the start now treats exactly that shape as an abandoned write:

- **Unfinished** means: the file name is `allocation-<uuid>.hfr` for a
  non-zero UUID on this volume, it passes the ordinary mode, owner, link
  and device checks, it is at most 104 bytes, it is not a complete record,
  and every byte before its zero (or missing) tail is what reserve writes
  for that allocation: the magic, this volume, the allocation of the name,
  the 16 zero bytes and, once present, the leading bytes of the SHA-256 of
  the first 72 bytes. The operation bytes are not known and only need to
  be non-zero once the checksum is present.
- **Not cited.** After the journal scan (`discover`), no record may cite
  the allocation (VOLUME_INIT's root, or a MUTATION or PREPARED creating
  it). A cited unfinished file refuses the start (`INVALID`) and stays.
- **Removal** is staged like a segment rotation's (b65): the crash harness
  points `storage.reservation-before-remove` and `after-remove` around each
  unlink, then one sync of the reservation directory, before replay. An
  error at a point refuses the start; the next start finds the same shape
  again. The allocation is not kept: nothing ever used it.
- **Still refused, and left on disk:** a complete 104-byte file with a
  wrong byte (magic, volume, allocation, checksum), a short or zero-tailed
  file with any wrong byte before its tail, a file over 104 bytes, a
  misnamed file, and a complete record with a wrong field or a duplicate
  (`STALE`, as before).

Tests: `internal/fsservice/torn_reservation_test.go` (every torn shape
reopens and its removal survives a simulator crash that drops unsynced
names; the refused shapes; a cited torn file; both removal stages), the
harness's `TestTornReservationReopens` and `TestTornReservationSeed` (d65's
seed, repeated). Mutants killed: accept any bad file, skip the citation
check, drop the directory sync.

## Known limits of storage step S4a (task m55, 2026-12-17)

[Storage step S4a](../design/Storage-core-S4-plan.md) moves the per-commit
whole-catalog work out of the write path. It changes no acknowledgement
boundary: a command is still acknowledged after the same journal fsync, and
every start still rebuilds the store from the journal. What it leaves, and
what it makes weaker:

- **Pins grow until S6.** `Limits.Pins` bounds only the active pins of the
  current serving generation, checked before the pin frame is journaled, so
  a client call gets `NO_SPACE` and no journaled frame is ever refused.
  Released pins, and pins of earlier generations (no close evidence; only a
  fenced reclaim ends them), stay recorded and are not limited (plan
  decisions P3, P15).
- **Journal reserves.** Growing client commands stop at 7/8 of the journal
  frame, byte and operation limits (segments: less max(2, n/8)); freeing
  client commands at 15/16 (segments: less 1); frames the service writes
  itself (pins, releases, reclaims) at the limit less one segment start
  (plan decision P16). A full volume therefore still reopens with the same
  settings. Deletes continue until the freeing share is used. Reads
  continue until the service share is used: every serving generation
  journals a pin and a release for each file it reads, and nothing trims
  the journal before S6, so after enough reopens a lookup or open gets
  `NO_SPACE`.
- **Weaker point: no per-commit look at identity files.** Before S4a each
  commit's `Store.Export` synced and so touched every object's identity and
  payload file under the data root. Nothing reads those files before a
  restart, and a restart rebuilds them from the journal; outside changes to
  payload bytes are found by verify-on-read and the background pass (plan
  decision P12).
- **Count rules are admission only.** The object, name, pin and operation
  counts are checked when a command is admitted, not when an effect is
  applied, replayed or loaded from an image, so a reopen never fails on a
  count limit that admission enforced (plan decision P3).
- **Crash-pinned orphans on NFS (task 265).** The NFS front end keeps a
  journaled lookup pin on up to `References` (1024) recently used files for
  up to `IdleRelease` (300 s). After a kill or power loss those pins stay
  active, and the local reclamation policy never fences, so such a file
  deleted later keeps its budget until a fenced reclaim (S6). Before 265
  the window was one call. No pinned data is ever freed (fail closed). The
  start sweep reclaims only orphans without an active pin; a sweep error
  that blocked the volume fails the open.

## Known limits of storage step S4b (task m55, 2026-12-18)

S4b moves the catalog into `data/index.db` (HFSIDX 2.0, Backing-store
"Since storage step S4b"). It changes no acknowledgement boundary either:

- **The index is still a derived cache.** It is written without fsync,
  removed unread and rebuilt from the journal at every start. Its
  checkpoint record (epoch, totals, set digests, `clean`, last pass) is
  written, reread and checked, but no start trusts it before S5.
- **An index mismatch never serves a wrong catalog.** Each trigger has its
  own outcome:
  - *Background pass:* a recount that differs from the checkpoint record
    blocks the store only when a second recount of the same epoch differs
    too (a commit in between means try again, then skip; consecutive skips
    raise the pass's overdue alert). The service then stops with
    `index-check-failed`.
  - *`VerifyIndex` at open:* the first mismatch refuses the open with `IO`;
    the service never starts serving.
  - *A failed index read, or a record that reads back different after a
    commit (C5):* the store closes its read gate and answers every later
    call with `Unavailable`; the service blocks on its next operation that
    reaches the store, read or write, with `operation-failed-preserve-state`
    (until then its status still says serving).

  A restart rebuilds the index in every case.
- **The payload digest is not in the record at S4**: the block checksums
  are written outside the interval layer; the payload part of the pass
  checks them against the payload instead.
- **Hard limit.** While a cut is uncommitted and the next layer reaches
  twice its trigger, the worker waits for the commit (latency, never a
  refusal).

## Reuse of the store across a restart (storage step S5, task k55, 2026-12-18)

Switch `storage.Config.Reuse`, **off by default** and not switched on
outside tests before `o55` (S7, power cut on FreeBSD/ZFS;
[S5 plan](../design/Storage-core-S5-plan.md) 8). With it off every start
rebuilds from genesis as in S4b; nothing below applies. It changes no
acknowledgement boundary and deletes no journal data (trim is S6).

With it on:

- **Writing.** The index syncs every commit. Before a commit the committer
  fsyncs every payload file written or truncated in the interval (C1, I2);
  a failed fsync writes no record and blocks the store. Each record names
  its journal mark: the last selected frame its catalog holds, the chain
  digest at it (D5) and the slot count (C2 checks it never goes back).
- **What a restart trusts, and how it checks it** (plan 6.2):

  | Trusted | Checked before serving |
  |---|---|
  | `index.db` and its checkpoint record | R1: format markers; `index.db` present and private; opened as an existing HFSIDX 2.0 file with no write; record CRC, version, a journal mark. D11 at every reuse: every catalog record recounted, derived records checked, totals and set digests equal to the record's. The service's own index verification at open runs as well. |
  | the record's journal mark | R3: a selected frame of this journal, same reference, same chain digest, slot count equal to the record's receipts. |
  | the journal | R2: complete verification from genesis (the floor is always none at S5). |
  | payload blocks | Not at open. Verified on every read, including every block redo reads (with Trim on, the one exception is the torn block of "Journal trim" below). |

- **Redo.** The selected effects after the mark are redone through the
  normal apply path in one layer, without a cut, and committed once at the
  journal's end (R7, R8). The suffix is bounded: at most 40,960 frames and
  ten intervals of bytes (R5). Without pre-image logs (not built in part 1),
  redo can meet a block that a lost interval changed in part. That block
  fails its checksum, and the reuse is refused. With Trim off, redo never
  merges unverified bytes; with Trim on it merges only a torn block, under
  the exact rule in "Journal trim" below.
- **Fall back.** Any refusal (a missing, stale, foreign or corrupt
  checkpoint, a mark not in this journal, a suffix over the bound, a redo
  failure) is `storage.ErrReuseRefused`. The store is closed without a commit.
  For R1-R5 refusals `index.db` stays byte for byte as it was. The service
  then rebuilds from genesis in a fresh workspace (`FreshWorkspace`). The
  refused workspace is preserved, never deleted, and no longer named by
  nfsdev's `workspaces/REUSE` pointer. Without a fresh workspace the start
  fails closed. A refusal never yields a shorter history: the result is the
  full replay or nothing. `Service.Reuse()` reports the outcome and reason.
- **Generation.** A reused workspace serves with a new generation (the
  caller's `Workspace.ID`), so handles from an earlier start stay stale.

## Journal trim (storage step S6, task k55 part 2, 2026-12-18)

Switch `storage.Config.Trim`, **off by default**; it requires `Reuse` (K2)
and is turned on only in tests and through `nfsdev.OpenTrimming` (no daemon
key). With it off nothing below applies. With it on
([S5 plan](../design/Storage-core-S5-plan.md) 4 and 6.1):

- **Floor.** Each record names a `floor` and a `next_floor`, both SEALs.
  `next_floor` of record K+1 is the last SEAL at or below record K's mark;
  record K+1's floor is record K's `next_floor` if every holder allows it,
  so the floor trails the committed records by one (D4). The redo commit
  raises nothing.
- **When a segment is unlinked (T2).** Only after a commit whose record was
  reread (C5) and whose layer was dropped, never for the redo commit, and
  only closed segments ending at or below that record's floor, oldest
  first, each followed by a directory sync, and only if the segment after
  the floor starts with an OPEN naming the floor (`segment.TrimClosed`;
  the only other unlink is recovery's abandoned rotation file). A failed
  trim leaves the files for the next one.
- **What a trimmed start trusts.** The journal starts after the kept
  record's floor, or after its `next_floor` when the commit that raised
  the floor was lost (R2). Leftovers of a cut-short trim at or below that
  anchor are skipped. A journal that starts anywhere else is a stale index:
  the start fails closed, with no rebuild (genesis is gone), and journal
  and workspace stay as they are. The history, selection, operation IDs
  and receipts (D3) are kept only for the retained window; a reference
  below the floor is refused. An operation journaled again with the same
  ID after its first apply left the window is no longer caught by a
  receipt; the store refuses it by the kind's precondition (design
  Storage-core.md 6.1), tested for create, unlink, rename, write,
  truncate, setattr, link and reclaim (`TestDuplicateAfterTheWindowIsRefused`).
- **Redo over a payload ahead of the record.** The killed run can have
  applied operations the record does not cover. With Reuse on, the redo
  verifies each block it reads against the sums with the file's own length,
  and a Reclaim whose payload is already gone succeeds. A Write or Truncate
  whose payload is missing recreates it empty only when the object has no
  sum record (the trace of a Reclaim the killed run applied: it drops every
  sum before it unlinks); a missing payload whose object still has sums is
  a loss and is refused, with Trim on or off
  (`TestRedoRefusesARemovedPayloadWithSums`). With Trim on only, a block
  whose bytes are ahead of its sum (a kill between the payload write and
  the sum update) is merged and counted instead of refused (shown in
  `fsservice.ReuseStatus.RedoUnverified`, logged in the start line
  `redo_unverified=N`, and added to the expvar counter
  `homelabfs_storage_redo_unverified_blocks_total`; zero after a clean stop), because the redo rewrites it from the journal, and only when
  every byte the record gives that block lies inside L0 (the payload's
  length when the redo first opened it, lowered by the redo's Truncates,
  at most the current length): the block starts before L0 and the
  catalog's size, capped at the block's end, does not pass it. A torn
  pwrite never shortens the file the killed run left, so zeros past L0
  are a loss and are refused, also after a redo write extended the file
  again (`TestRedoRefusesALossAnEarlierRedoHides`). With Reuse alone a
  mismatch is refused and the service rebuilds, as above. Review k55s6
  round 1 (BLOCKING 1) found the looser first rule; its probe is
  `TestRedoRefusesALostPayload`.
- **Refused while Trim is on (K9).** The controlled cut, its journal info
  and the controlled suspend, and `Store.Export` once receipts were trimmed
  (image 1.0 needs every receipt).
- **Defaults.** 8 MiB segments and a 512 MiB journal window when unset.

## Performance consequence and validation

With A, an unbatched sequential daemon write waits at least
`max(local journal sync, partner receipt) + commit/visibility work`. B would remove
the partner wait from ordinary replies but still pay local sync; fsync would wait
for the partner backlog. B trades lower possible ordinary-write latency for a
weaker failover guarantee. Group commit and bounded pipelining can amortize sync
cost under either option without acknowledging past a missing required prefix.

The historical [PoC benchmark](../PoC-fuse-and-benchmarks.md) measured host
FUSE/ZFS at 1278.9 random 4 KiB write+fsync IOPS (about 0.782 ms per serial loop),
and 9p/FUSE/ZFS at 867.8 IOPS (about 1.152 ms). Median run fsync p95 values were
0.750 and 0.954 ms respectively, excluding the write syscall. Sequential buffered
writes were 303.3 and 241.7 MiB/s. These are transport-only observations with no
journal or replication. They cannot quantify A versus B latency without partner
and journal measurements; illustrative extra per-write waiting of 1 ms on a
1.152 ms serial loop would reduce throughput to about 465 IOPS. This is arithmetic,
not a prediction or measured network cost.

Future approved tests must exercise positive and rejected operations, short
writes, concurrent barriers, denied access, delayed apply, interrupted accepted
writes, partner loss, daemon restart, journal replay and crash windows. Verify
read-after-write and rename atomicity, permission freshness, writable mmap sync,
directory persistence and cached old-generation fencing on each supported native
adapter and separately on the full 9p path. Include an external oracle of replies
and recovery, and loss of both volatile copies where applicable. No tests were
run to establish these promises while drafting this spec.

References: [Replication](../Replication.md), [filesystem semantics](../Filesystem-semantics.md),
[platform contract](../Platform-interfaces.md), [performance](../Performance.md),
[deployment gates](../Deployment-tests.md), [test approval](../Test-automation.md).
