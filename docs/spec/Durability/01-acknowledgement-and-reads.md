# Durability and read freshness, part 1 of 3: Decisions, acknowledgement, completion and reads

> **What:** part 1 of 3 of [Durability and read freshness](../Durability.md),
> lines 37-216 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the confirmed decisions, local payload integrity,
> positions and the acknowledgement boundary, completion, mmap and read
> freshness. **Sections:** Confirmed decisions; Local payload integrity (store
> 3.0, task g55); Positions and acknowledgement boundary; Successful operation
> completion; mmap and guest buffering; Read freshness and authority. This
> summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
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

The [normal replication protocol](../Replication-protocol.md) specifies exact serial
grants, origin-local durable choice, distinct-node memory acceptance, selected
results, committed RAM reads and all-origin recovery coverage. The option A
acknowledgement decision below applies to every admitted origin, including one
outside replica placement. Option B and two-durable-copy sync remain out of scope.

## Local payload integrity (store 3.0, task g55)

Step S3 of the [storage core design](../../design/Storage-core.md) adds end-to-end
block checksums to the local store (store marker 3.0,
[layout](../Backing-store.md)). What it changes for durability: **nothing.** A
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
| unlink / rmdir / create / link | Committed namespace change meets the boundary before reply. Open-unlinked handles retain object identity/lifetime until release; replay must preserve the chosen semantics. This does not hold on the all-origin client path with `all_origin_nameless_end`: there the object ends in the slot of its last name, in a replay too ([tg5](../../design/Core-client-receipts.md#the-space-of-an-object-without-a-name-tg5)). |
| truncate / chmod / chown / timestamps and other supported metadata mutations | Their committed effects and dependencies meet the same boundary; no separate weaker metadata path. |

A conservative initial implementation can use a per-volume sync barrier rather
than minimize per-file dependencies. It must define concurrent admission order:
the barrier includes requests ordered before it, not unsynchronized future writes.
Sync success need not wait for every backing-file apply if replay is sufficient;
subsequent reads and metadata queries use the required committed logical view.
Ordinary namespace replies are deliberately stronger than local-filesystem
conventions that require a later directory fsync.

The explicit [cross-volume transaction API](../Transactions.md) preserves separate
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

