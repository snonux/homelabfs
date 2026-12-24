# Storage core: one design for file size, files, catalog copies and journal trim, part 3 of 5: Recovery, trim and a crash at each step

> **What:** part 3 of 5 of
> [Storage core: one design for file size, files, catalog copies and journal trim](../Storage-core.md),
> lines 630-926 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for recovery (5.4), trim (5.5), the outcome of a crash
> at each step (5.6) and what the simulator cannot check (5.7). **Sections:**
> 5.4 Recovery (D12); 5.5 Trim (D4); 5.6 A crash at each step, torn writes, a
> lost fsync, a stale checkpoint; 5.7 What the simulator cannot check, and how
> it is covered. This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
### 5.4 Recovery (**D12**)

Recovery redoes the whole suffix as **one interval** and commits **once**, at
the end. Until that commit the index is unchanged and nothing is deleted, so a
second crash during recovery meets the same state as the first, plus harmless
extra files. `P` is the epoch of the record the index opens at.

| Step | Action | Refuses when |
|---|---|---|
| R1 | Open the index. bbolt takes the valid meta page with the highest transaction number. Check marker, volume, root, record CRC. | marker or identity differ; no valid meta |
| R2 | Open the journal as an anchored suffix (`PreviousSeal`). The first segment's OPEN frame names the SEAL before it. That SEAL must be `floor` or `next_floor` of the record (`next_floor` covers a trim whose own commit was lost, 5.6). Older segments are leftovers of a trim: skip them. Run the full `f55` verification from the anchor. | the first kept segment follows neither SEAL; any gap; a torn tail without repair authority (as today) |
| R3 | Find frame `through` in the journal and compare its reference. Recompute the chain digest from the anchor's stored digest up to `through` and compare. | frame missing or different, or digest differs: the store is ahead of or foreign to the journal |
| R4 | Authorize the selection (base at the anchor plus the effects since), as today. | authorizer refuses |
| R5 | Frames between the anchor and `through` are checked as bytes only (R2, R3). They are not applied and their references are not resolved: the checkpoint record covers them. Measure the suffix after `through`, in bytes and in frames. | the suffix is larger than five hard-limit intervals (160 MiB **or 40,960 frames**): the refusal names the size and the bound, says that more than one index commit must have been lost, and preserves every file |
| R6 | Pre-image logs. Choose the attempt number `a`: one more than the highest in any file name under `preimage/`. Create the new, empty files `<P+1>-<a>.log` and `<P+2>-<a>.log` with exclusive create and sync the directory (I3a). Read every existing log and build a table from content hash to the record's position (file and offset, about 48 bytes per record; the 4 KiB of content stay on disk). Reading a log stops at its first bad record. **No existing log is appended to, truncated or deleted.** | a log header of another volume |
| R7 | Redo every selected effect after `through` through the normal apply path (W6, W7) into one layer, as interval `P+1`. No cut, no commit, no unlink of any file (I7). The cut triggers do not apply. R5 has bounded the suffix; the merged layer has a bound of its own, five hard-limit layers (163,840 keys or 80 MiB), and redo stops with R5's refusal and message if it passes it. The flusher runs, and its limits apply. For a block that an operation changes in part: (a) a hole is zeros, without reading the disk; (b) a block written earlier in this redo is read back and checked against the layer; (c) else, if the block on disk hashes to the checksum redo holds for it, use it, and first, unless the table already has a record with that hash, append it to this attempt's log of interval `P+1` and `fdatasync`; (d) else take the record with that hash from the table. A reference of a redone effect to a frame at or below the floor is refused. | (d) finds no record; reference below the floor |
| R8 | Commit: C1-C7 for the redo interval, in line. The record gets epoch `P+1` and `through` = the journal end. **C8 and C9 are skipped for this commit** (I7): no log, no `del` file and no segment goes. After an unclean stop, that is unless the opened record has `clean` set **and** the suffix was empty: the index part of the background pass (set digests, derived buckets, totals; no payload) before serving (**D11**); its duration is logged and exported. | any mismatch |
| R9 | Serve, with interval `P+2` and this attempt's log for it. Start the background pass. Commit `P+2` runs C8 and C9 as usual and so also finishes what an earlier C8 or C9 left behind. | |

A refusal blocks the volume and preserves every file. Nothing is repaired by
guessing.

**No budget refuses an open** (acceptance 12). Admission keeps this true: a
growing command is refused while everything a restart needs still fits. The
retained journal stays within `Limits.Bytes`, `MaxBytes`, `MaxFrames` and
`Limits.Segments`, because no command is admitted that would pass one of
them, and growing commands stop a reserve below each, in bytes, frames and
segments (5.3). Recovery writes only pre-images, the redo commit and payload
that the journal already holds, and may use both reserves. `G` covers that
for a clean stop and for a kill: the cut rule leaves at most two intervals
after the durable index, which is what `G` is sized for. It does **not**
cover every lost commit: after a lost index commit the redo has three to five
intervals, and on a data dataset that is completely full its commit can fail
with NO_SPACE. Recovery then refuses, fail closed, with every file preserved,
and opens once space is given. That is the lost-fsync case, outside
acceptance 12. The limits on
objects, names and bytes are checked against plans of new commands only,
never against the state found at open. Until S5 the store is rebuilt at every
start: from S4 on that rebuild writes no image per commit, so the progress
budget no longer fills.

Why one interval and one commit, and not checkpoints during redo (observer's
decision: the variant with fewer states): the suffix is bounded, so memory
needs no intermediate commit, and with no intermediate commit there is no
state "half recovered" to argue about. Bound: an interval is within its hard limit of 32 MiB of journal and
16 MiB of layer. After an ordinary crash the suffix is at most three
intervals: 96 MiB of journal, 48 MiB of layer. After a **lost redo commit**
it is that suffix plus the two intervals served since: at most five intervals,
**160 MiB of journal and 80 MiB of layer**, plus one dirty set entry per block
written (at most 40,960, under 4 MiB) and the log table of R6 (under 4 MiB).
A larger suffix needs two lost commits, which the design does not cover
(5.6); R5 refuses it, fail closed, before any redo.

Redo needs a log of its own. W3 and W4 run in parallel, so after a crash a
frame can be durable while its pre-image is not. Then W6 never started, the
block on disk is intact, and redo is the first to change it in part. Rule (c)
of R7 writes and syncs that pre-image first. It goes into a **new file per
recovery attempt**, never into an old one: an old log may end in a torn
record, and bytes appended after it would not be found.

**No recovery generation is stored anywhere.** Unique file names per attempt
are enough, for two reasons. A record is found by its content hash, whatever
file it is in; a stale or foreign record with the wrong content has the wrong
hash and is never used. And the delete rule reads only the interval number in
the file name and the committed epoch: after commit `K`, every log file of an
interval at or below `K-1` goes. Every log redo can need belongs to interval
`P+1` or later (5.6). The redo commit `P+1` deletes nothing at all. Commit
`P+2`, the commit **following** the first commit at the journal's end, is the
first to delete anything. That is D4's margin: if commit `P+1` is lost, the
index opens at `P` again and every log, `del` file and segment is still there.

### 5.5 Trim (**D4**)

The floor trails. Record `K` names `next_floor`: the last SEAL at or below
`T(K-1)`. Checkpoint `K+1` may raise the floor to exactly that SEAL, or leave
it. With Trim off it carries both marks unchanged. It raises it only if every pin allows it: an unresolved PREPARED, and later
the replica floor of `105`/`8r3`. A pin whose position is unknown blocks.
Single-node input today: the PREPARED frames found in the retained journal.

| Step | Action |
|---|---|
| T1 | C3 chooses the floor; C4 commits it with record `K+1`, together with the new `next_floor`. |
| T2 | After that commit: unlink closed segments whose last frame is at or below the floor, oldest first, with a directory sync after each (the order of `checkpoint.go:273`). |

So after T2 of commit `K+1` the journal holds the frames after the last SEAL at
or below `T(K-1)`: intervals `K` and `K+1`, the running interval, and less
than one segment below. The **peak** is later than commit `K+1`'s C7 and
before its T2. The next cut needs only C1-C7, so while C8 and C9 of commit
`K+1` still run, the worker may cut `K+2` and fill `K+3`. The journal then
holds intervals `K-1`, `K`, `K+1`, `K+2` and the running `K+3`: **five
intervals plus less than one segment**. Two names are used from here on:

- **keeping-up peak**: 5 x 16 + 8 = **88 MiB**, when cuts happen at their
  triggers;
- **hard-limit peak**: 5 x 32 + 8 = **168 MiB**, when every interval reaches
  its hard limit. It is below the soft limit of 192 MiB.

Both hold unless a pin holds more. After a **lost redo commit** the journal
can reach 328 MiB until the next two commits: intervals `P-1` and `P` below
`through` (64 MiB), the redo suffix (160 MiB), three served intervals (96 MiB)
and a segment. The third interval comes from the same overlap as the normal
peak: the redo commit `P+1` skips C8 and C9, and after C7 of commit `P+2` the
worker cuts `P+3` and fills `P+4` while that commit's C8, C9 and T2 still run.
The journal falls to 296 MiB before T2 of `P+3` and to 264 MiB after the T2
that trims `P-1` and `P` (round-5 review, N1). That is above the soft limit, so
writes are slowed, and below the 448 MiB hard limit. This assumes one committer
that finishes a whole checkpoint (C1-C9, T1-T2) before the next starts
(section 5.3).

What a retained frame may refer to (code S6 changes: `prior()`,
`operation.go:110`; the "sequence equals index plus one" check,
`replay.go:250`; the frame index, `journal_index.go:162`; `discover`,
`service.go:290`; all index history from the anchor, not from sequence 1):

- every COMMIT names the position before it as a dependency
  (`service.go:398`). For a frame at or below `through` that is not
  interpreted (R5). For a redone frame the dependency is at or above
  `through`, which the record or the retained journal contains;
- `prior()` looks up the MUTATION of a COMMIT or the PREPARED of an INSTALL. A
  redone effect lies after `through`; its MUTATION is the frame before it. A
  PREPARED older than the floor cannot exist, because it pins the floor.

### 5.6 A crash at each step, torn writes, a lost fsync, a stale checkpoint

"Lose", "keep" and "tear" are the three fates of unsynced data in
`vfs.Simulator`. A name is durable only after its directory was synced
(`simulator.go:114`).

**Redo lemma.** Let `o1..on` be the operations after the cut of the committed
checkpoint, each "set these bytes to this data" or "set the size to this
number". Let the disk hold, for every block and for the file size, the state
after any `oi` (a different `i` per block is allowed, and a torn block). Then
applying `o1..on` in order gives the state after `on`:

- size: after the first truncate in the list both runs have the same size; with
  no truncate the size is the maximum of the old size and all write ends in
  both runs;
- a byte written by some operation gets the data of the last such operation in
  both runs;
- a byte no operation writes is either dropped or zero-filled by the same
  truncate in both runs, or it keeps its value at the cut. Whether it still has
  that value is exactly what I2, I3 and the checksum decide: for a block no
  operation touches, the checksum must match; for a block touched in part, the
  old content comes from a matching disk block or a matching pre-image.

| Crash | What recovery finds | Why it is correct |
|---|---|---|
| in W2, W3 | Maybe a torn frame at the tail; maybe an unused pre-image. | Tail handling is today's. A pre-image is matched by content hash only, so an unused one is harmless. The command was not acknowledged. |
| after W4, before W6 | Frame durable, store untouched. If W3 was not yet durable, the pre-image is missing, but then the block is intact on disk. | R7 applies it and, for a partial change, writes the pre-image itself first (rule (c)). |
| in W6 | Blocks of this command lost, kept or torn. | A fully covered block is overwritten from the journal. A partly covered block either still hashes to the checksum at the cut (lost), or is a hole (old content is zeros by definition), or was written earlier in redo (then it is exactly what redo wrote), or has a pre-image: I3 put it in the log, W4's rule made the log durable before the write, and I3a made the log's name durable before the interval began. |
| any time between cut `K` and commit `K` | Index at `K-1`. Payload anywhere between `T(K-1)` and the crash. `PRE(K)` and `PRE(K+1)` present. | Redo from `T(K-1)` over intervals `K` and `K+1`. A block first touched in interval `K` has its content at `T(K-1)` in `PRE(K)`. A block first touched in interval `K+1` has its content at `T(K)` in `PRE(K+1)`; when redo reaches that operation it holds the checksum at `T(K)`, which is what the pre-image hashes to. |
| in F1, F2 | Some files synced, some not. | No index record depends on it yet (I2). |
| in C4, pages written, meta not | bbolt's meta still names `K-1`. The new pages sit in space that was free in `K-1`. | Copy-on-write: no page of `K-1` was overwritten. As the row above. |
| in C4, meta torn | The torn meta fails its checksum; the other meta names `K-1`. | Same. |
| after C4 | Index at `K`. Every block written in interval `K` was synced after its last write of that interval (I2). A block written again in interval `K+1` may be newer or torn. | Redo starts at `T(K)`. For a block changed in part after `T(K)`, `PRE(K+1)` holds its content at `T(K)` (I3). |
| in C7 | The log of interval `K+2` missing or unnamed. | No cut `K+1` happened without it (I3a), so no pre-image was written to it. R6 creates this attempt's own logs. |
| in C8 | Some `del` files unlinked, records still listed; `PRE(K-1)` present or gone. | A later C8 repeats it; unlinking twice is harmless. Every file unlinked was reclaimed by commit `K-1` or earlier, so neither `IDX(K)` nor `IDX(K-1)` has the object live. `PRE(K-1)` is needed by no checkpoint that can still be opened. |
| before the commit that raises the floor | Old floor; all segments present. | Nothing was unlinked (I4). |
| in T2 | New floor committed; some old segments still present. | R2 skips segments wholly below the anchor; the C9 of a later commit removes them. Unlinking oldest first leaves no hole above the floor. |

Truncate, create and reclaim under redo:

- Truncate sets a fixed size. Redo repeats it in order. A block cut in the
  middle is a partial change (I3). A block dropped entirely needs no old
  content.
- Create is repeated. The object is not in the index, so whatever its
  directory holds came from the lost intervals and may be torn. Redo empties
  the payload and completes an identity file that is a beginning of what it
  writes (`ensureObject`, `finishIdentity`; task 4d5); any other identity
  file is damage and refuses the reuse. Later writes are redone. An
  object in the index is never created again, because allocations are never
  reused (`ret`).
- Reclaim only records `del` (I5), so a payload file that redo may still need
  is never missing, also not after a lost commit (below).

**Torn write.** Journal: CRC32C and the frame hash, as today. Payload block:
row "in W6". Index: bbolt never overwrites a page of the committed state; a
torn meta page falls back to the other one. Pre-image: CRC and content hash; a
bad record is as if absent. Checkpoint record: inside the bbolt commit, plus
its CRC.

**Lost fsync** (the device or host broke its promise; we detect, we do not
repair, with one exception):

- journal, frames at or below `through` while the index survived: R3 refuses;
- journal tail only, index older than the lost frames: acknowledged writes are
  lost without a trace, exactly as today;
- journal tail lost, but payload blocks of the lost frames reached the disk
  (journal dataset rolled back to a point after `through`): R3 passes. The
  blocks are ahead of the index. They are caught by the verify on the next
  read, by the old-content verify of the next partial write (W6), and by the
  background pass;
- payload at F1: the block does not hash to its checksum; the next read or the
  background pass refuses;
- pre-image: R7 finds a changed block without a pre-image and refuses;
- **index commit `K` lost: recoverable.** bbolt opens at `K-1`. Checked against
  everything that ran after commit `K`:
  - trim T2 unlinked segments up to the floor of `K`, which is `next_floor` of
    record `K-1`: R2 accepts that anchor, and every frame after `T(K-1)` is
    above it;
  - C8 unlinked only files that `del` listed at epoch `K-1` or lower: in
    `IDX(K-1)` those objects are already reclaimed, so redo from `T(K-1)` never
    writes to them;
  - C8 deleted `PRE(K-1)` and kept the logs of interval `K` and later: redo
    from `T(K-1)` needs only those (see "A crash during recovery");
  - between two commits bbolt writes nothing, so the pages of `K-1` are intact.

  **A loss of more than one commit is not covered.** It may end in a refusal
  at R2 or R7, but that is not shown. Example: commit `K` is lost and commit
  `K+1` reaches the disk. The tree of `K+1` may then point at pages that hold
  older, valid-looking records, and bbolt opens it. R1 checks only the
  checkpoint record. Such a state is detected by the set digests: by the index
  pass that runs before serving after every unclean stop (**D11**), and
  otherwise by the background pass.

**A crash during recovery** (any step of R1-R8, any number of times). Until
commit `P+1` of R8 the index stays at `P`, and I7 holds: every log, `del` file
and segment that was there at the first open is still there. Recovery only
adds: payload writes of suffix operations, and records in this attempt's own
log files. The next attempt therefore starts from the same index, the same
journal and a superset of the logs, and the payload is again "after some
operation of the suffix, or torn" for every block. The redo lemma applies as
before, if the old content of every partly changed block can still be found:

- let `B` be a block and `o` the first suffix operation that touches it. If
  `o` covers `B` completely, or `B` is a hole at `T(P)`, no old content is
  needed, and every later operation finds what redo itself wrote;
- otherwise `o` changes `B` in part and needs `c0`, the content at `T(P)`.
  Either some log holds a record of `c0`, or none does. If none does, no run
  has started a write to `B`: the original run syncs the pre-image before W6
  (I3), and every recovery attempt syncs it before its write (R7 (c)). So `B`
  on disk is still `c0` and matches its checksum;
- every such record lies in a log that existed at open or that a recovery
  attempt wrote. It need not be a log of interval `P+1` or later: R7 (c)
  skips the append when any log already has a record with that hash, and that
  record may belong to another block in a log of interval `P`. Lookup ignores
  allocation and block number. I7 keeps every one of these logs until commit
  `P+2`, and after that commit `c0` is never needed again.

After commit `P+1`: if it is lost, the index opens at `P` again and the
argument above holds unchanged, because that commit deleted nothing. The
operations served after it are then simply part of the suffix, and their
pre-images are in this attempt's log of interval `P+2`. If it holds, the next
open is an ordinary one at `P+1`.

**Stale checkpoint** (rollback or restore of the data dataset to a
crash-consistent snapshot): the index names an old floor. If the journal was
trimmed past its `next_floor`, R2 refuses. If not, redo brings the store
forward: the snapshot's payload and pre-images are as old as its index, which
is the "lose" case of the table.

**Our own misdirected write**: the hit block no longer matches its checksum;
F3, the next read or the background pass refuses.

### 5.7 What the simulator cannot check, and how it is covered

bbolt cannot run on `vfs.Simulator`. Three measures:

1. The `index` interface gets a second, in-memory implementation whose commit
   is atomic and which can be told to lose the last commit or to return to any
   earlier one. The simulator suites run the real journal, payload, pre-image,
   flusher and committer code against it and crash at every step of 5.2, 5.3
   and 5.5 under lose, keep and tear.
2. Kill tests on the OS backend with real bbolt: `SIGKILL` at every hook, then
   reopen and compare with an independent model.
3. A power-cut test in the FreeBSD lab on ZFS (`o55`): hard stop of a guest
   during writes, flushes, commits and trims, many rounds.

What measures 1 and 2 leave **unproven**:

- our use of the bbolt API: one write transaction per checkpoint, short read
  transactions, rollback of a failed commit, the map freelist and its size after a mass
  delete;
- the lock between readers and a growing file. In bbolt 1.4 every read
  transaction holds `mmaplock` shared, and a commit that must grow the file
  remaps under the exclusive lock. A long read transaction would hold up the
  commit, and Go's `RWMutex` then also holds up every new reader, the worker
  included; it also pins every page freed meanwhile. The design therefore has
  no long read transaction anywhere: commands and pass slices read at most a
  few hundred index records per transaction, payload is read outside any
  transaction (section 6), and no capture is built (4.3). It sets `InitialMmapSize` with head-room
  (twice the file size, at least 1 GiB of address space), and keeps the commit
  off the worker, so a remap delays the committer and, for the length of one
  `mmap` call plus the end of the read transactions then open (the worker's
  own and at most one pass slice), the worker's reads;
- `SIGBUS`: bbolt reads through `mmap`, so an I/O error on a read kills the
  daemon. That is a fail-closed stop followed by a normal recovery;
- the real order in which the bbolt file, payload and journal reach the disk
  under power loss. `SIGKILL` keeps the page cache and cannot drop unsynced
  data.

Only `o55` checks these. Therefore **S5 (reuse) and S6 (trim) each ship behind
a switch that is off by default** (`docs/Direction.md`, item 4) and stay off
until `o55` has passed. With reuse off, every start rebuilds from genesis as
today. On ZFS a mapped file is cached twice; the index is small, so this is
accepted.

