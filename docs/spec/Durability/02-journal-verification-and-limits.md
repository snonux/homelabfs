# Durability and read freshness, part 2 of 3: Journal verification, rotation, reservations, S4 limits

> **What:** part 2 of 3 of [Durability and read freshness](../Durability.md),
> lines 217-465 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for journal prefix verification, interrupted rotation,
> unfinished reservation files and the known limits of S4a and S4b.
> **Sections:** Journal prefix verification (task f55, 2026-12-17);
> Interrupted segment rotation (task b65, 2026-12-18); Unfinished reservation
> files (task f65, 2026-12-18); Known limits of storage step S4a (task m55,
> 2026-12-17); Known limits of storage step S4b (task m55, 2026-12-18). This
> summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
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
source order ([Apply engine](../Apply-engine.md); task k55 A1), so carrying its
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
[Performance](../../Performance.md)).

## Interrupted segment rotation (task b65, 2026-12-18)

A volume that confirmed saves always reopens (observer, 2026-12-18). A kill
inside a segment rotation is tail handling (S4 plan 4.1), not corruption:
the writer syncs the SEAL before it creates the next segment, so every
acknowledged frame is in the sealed segments. Found by the crash harness
(a65 findings F1 and F2, [Storage-crash-harness](../../design/Storage-crash-harness.md)).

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

[Storage step S4a](../../design/Storage-core-S4-plan.md) moves the per-commit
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
- **Journal reserves** (plan decision P16, changed by task 2c5). Each tier of
  commands stops at its own share of the journal frame, byte, segment and
  operation limits:

  | Tier | Commands | Stops at | Segments |
  |---|---|---|---|
  | growing | adds a name, object or byte; every write | 7/8 | n - max(3, n/8) |
  | freeing | setattr, truncate to the same size | 15/16 | n - 2 |
  | pin | first lookup or open of an object | 31/32 | n - 1 |
  | removing | unlink, rmdir, truncate to smaller | the limit | n |
  | service | releases, reclaims | the limit | n |

  Every tier stays at least one rotation (a SEAL and an OPEN) below the
  frame and byte limits. Every tier but the last also counts what the
  service still **owes**: the release of each active pin, and the reclaim of
  each object this serving generation left without a name. So a clean stop's
  releases never use the removing share, and a full volume still reopens
  with the same settings.
- **Full history with Trim off.** The history limits never shrink, so a
  remove makes no room in them. Removes work until the last share is used,
  also after a restart, and then get `NO_SPACE` for good. How many that is
  for the NFS volume: [guest path](../../NFS-guest-path.md). Reads stop
  earlier, at the pin tier: every serving generation journals a pin and a
  release for each file it reads. The NFS front end then answers a LOOKUP
  without a journaled reference, so a client can still look up what it
  removes. The front end does the same when the `NO_SPACE` comes from a full
  request queue, `Limits.Lookups` or `Limits.Pins`; such a handle answers
  `STALE` once its object has no name.
- **An object with too many released pins stays an orphan.** A reclaim cites
  every released pin of its object in one frame, which holds at most 4096
  citations and must fit a segment. Beyond that the unlink, rmdir or rename
  still succeeds and owes nothing; the object keeps its space and counts as
  an orphan in the service status. With Trim on a later start reclaims it,
  once a trim has dropped enough of the citations; with Trim off it stays.
  **A volume with such an orphan does not start with a binary from before task
  2c5:** its start sweep tries the reclaim, fails and refuses the open.
- **Not counted as owed:** active pins of an earlier serving generation (after
  a crash). Only a fenced reclaim ends them, and the local policy never
  fences.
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

