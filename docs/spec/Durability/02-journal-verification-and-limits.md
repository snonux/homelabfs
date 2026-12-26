# Durability and read freshness, part 2 of 3: Journal verification, rotation, reservations, S4 limits

> **What:** part 2 of 3 of [Durability and read freshness](../Durability.md),
> lines 217-465 of the old single file, moved unchanged except rebased links
> (task v55), plus the vb5 section. **When:** for journal prefix verification,
> interrupted rotation, unfinished reservation files, when a reservation file
> may be removed, and the known limits of S4a and S4b.
> **Sections:** Journal prefix verification (task f55, 2026-12-17), with the readings of
> a start (task 6m5);
> Interrupted segment rotation (task b65, 2026-12-18); Unfinished reservation
> files (task f65, 2026-12-18); Removal of reservation files (task vb5,
> 2026-12-22: only in the disposable validation profile, once the create is
> synced and applied or was refused before its first frame); Known limits of storage step S4a (task m55,
> 2026-12-17); Known limits of storage step S4b (task m55, 2026-12-18);
> Reclaim of an object with many released pins (task ac5, 2026-12-23: a
> RECLAIM cites the newest releases that fit, and what the list proves). This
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
  `SuspendControlled`, which refuses with `Storage.Trim` on). A trim relies on
  the checkpoint that names its floor, not on this verification.

**Background check.** A background goroutine rereads every verified segment in
pieces (64 KiB by default), compares it with the SHA-256 pinned when it was
verified, and fails closed (`journal-prefix-check-failed`) on any difference,
short file or missing file. It spreads one pass evenly over `PrefixCheck.Pass`
(default 5 minutes), also on an idle volume, and starts the next pass when the
period ends. It holds no lock that a commit needs, except that it decides a
missing file under sourceCut's read lock, after any commit or trim in flight,
for the time of one cursor read. A missing file is a failure if the cursor still
names that very file, and only then: a SEAL may have renamed the segment since the
check looked, and with `Storage.Trim` on a trim may have unlinked it, also one after
the other. The check then goes on with the new name, or is done with a trimmed
segment. A pass goes by the segments' first sequences, not by their place in the
cursor, so a trim during a pass leaves out no segment that stays. The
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
ceiling. One thing comes on top: the segment that is open when the pass starts
grows until the pass comes to it. Its new pieces are read in the time that is
left, and those that do not fit add one `BusyInterval` each: at most 1.6 s for a
segment of 1 MiB, 26 s for one of 16 MiB. Damage to old bytes is found within
two such passes, on an idle or a busy volume. It cannot be turned off.

Before each piece the check divides the time left by the pieces left, which it
counts again before each segment. So the first piece is read one interval after
the start, not right after the verification at open, and the last one at the end of
the period. A pass that is late, after a load or because the process did not run,
does not read what it owes in one burst beside a client's commits: two reads of a
pass are at least `min(BusyInterval, Pass / pieces)` apart, also on an idle volume
(100 ms by default up to about 190 MiB of journal). The delay goes evenly into
the time left. Only what does not fit there makes the pass end later: a process that
stood still for a time adds at most that time to the bound above.
Every wait also ends a little late, by the machine's timer, and the next one counts
from there. Where `Pass / pieces` is at or below `BusyInterval` no slack takes that up,
so it adds one such delay for each piece: with 1 ms, 303 s instead of 300 s for an idle
journal of 190 MiB.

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
memory (every frame's bytes, `apply.Result`), the restart time (it
reads the whole journal some times, see below). Since S4a (`m55`) no commit writes a catalog image to
progress any more; only a controlled suspend publishes one (see
[Performance](../../Performance.md)).

### Readings of a start (task 6m5, 2026-12-26)

A start reads the whole journal from the disk this often, and each reading verifies
every frame, segment and SEAL:

1. **Before anything is made**, with `remove_old_workspaces` or when less than 4 GiB is
   free: once for both, what an old workspace is still worth and the space the start may
   take. Nothing is removed before this reading has ended without an error.
2. **After J0**, the sync of the journal: once, for the choice of the selection and for the
   replay of the same frames, which stay in memory from the check to the use. Nothing is
   written to a workspace before this reading has ended without an error.
3. **The writer**: once, for the place where it goes on.
4. **The last complete verification before the first serve**: once. It compares every frame
   with the applied history and pins the hash of each segment for the background check.

Bytes that stay in memory are not checked again; what is read from the disk again is. A
stream that needs a repair or the publication of a SEAL is read more often: the complete
verification decides that before a second reading uses the stream. A reused store that is
refused costs one more reading, after a J0 of the whole journal. `TestStartReadings` counts
the readings and the hashes, and `TestDamagedJournals` and `TestOneReadingRefusesWhatTwoDid`
hold the refusals to those of the eleven readings that a start took before.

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

## Removal of reservation files (task vb5, 2026-12-22)

A reservation file keeps the identity of a create (its allocation UUID, with
the create's operation ID) from being drawn again before something durable
names it. Nothing removed a complete one, and `Limits.Reservations` (4096)
counted them, so a volume accepted about 4,096 creates in its life, with
Trim on or off, however many files were deleted again. Since vb5 a file is
removed as soon as nothing can need it. This holds in the **disposable
validation profile only**, where the local journal is the one copy.

**Who names an identity, and until when.**

| Named by | From | Until |
|---|---|---|
| the reservation file | `reserve`: file and directory synced, before the first frame | its removal |
| the journal (MUTATION, PREPARED, VOLUME_INIT) | the journal sync that a create's reply waits for | the segment is trimmed; never with Trim off |
| the catalog (live object, then retired descriptor) | the apply after that sync | never dropped (Storage-core.md 11) |

A segment is trimmed only below the floor of a committed, reread record that
covers it, so the catalog holds a create durably before the journal lets it
go. From the journal sync on, the file is therefore redundant. `reserve`
draws an identity only if no file, no retained frame (`s.allocations`) and
no catalog record (`Store.Allocated`, live or retired) names it.

**The rule.**

- *After a create.* When its MUTATION and COMMIT are synced and applied, the
  file is unlinked. When it is refused before its first frame (a full
  volume), the file is unlinked too: no frame and no reply ever carried that
  identity. Any other failure blocks the service and leaves the file. The
  unlink is one call without a sync of its own; the next `reserve` syncs the
  directory. A failed unlink is logged, does not change the create's
  outcome, and the file counts against the limit until the next start.
- *At a start.* After the writer synced the journal that `discover` read,
  and with the catalog open, before the first command, every complete file
  is removed in one pass: at most `Limits.Reservations` unlinks and one
  directory sync. Files of a volume written before vb5 go the same way. A
  failed unlink or directory sync (`EIO`, a full pool) does **not** refuse
  the start: a leftover file harms nothing. It is logged and counted
  (`Status.KeptReservations`, `kept_reservations` in the admin status; above 0
  suspect that directory's disk), counts against the limit, and its identity
  and operation stay taken until a later start removes it. Without the
  directory sync no unlink of that start is proven, so a failed sync keeps
  them all, and a later sync by `reserve` does not prove the failed one. If
  that fills the limit, creates get `NO_SPACE` until a start succeeds in
  removing them; everything else serves. A restart without a power cut
  forgets a failed directory sync: it finds the names gone and counts 0, and
  if a later power cut brings the files back, the next start removes them as
  ordinary leftovers. (An unfinished file, f65 above,
  still refuses the start when its removal fails.)
- *The limit* counts files on disk (and files a failed sync leaves in doubt),
  not creates of the volume's life. A start accepts one file more: a cut in
  `reserve` can keep the new file and lose the unsynced unlink before it.

**Every crash point.** "Back" means that the crash undid an unsynced unlink.

| Crash | File | Journal | Why the next start may remove the file |
|---|---|---|---|
| inside `reserve` | absent, torn or whole | nothing | no frame: the identity was never used (torn: f65 above) |
| after `reserve`'s directory sync, before the first append | whole | nothing | as above |
| MUTATION or COMMIT appended, not synced | whole | lost, or kept by the page cache | lost: never used. Kept: `discover` read it and `NewWriter` synced it before the removal |
| MUTATION kept without its COMMIT | whole | names the identity | never applied, but the retained frame keeps the identity taken; once trimmed, nothing can name it |
| journal synced, not applied | whole | names it | the replay or redo reads the journal, never the file |
| applied, before the unlink | whole | names it | as above |
| after the unlink, not synced | gone or back | names it | a file that is back is complete, so it is an ordinary leftover |
| in a start's removal, before its directory sync | any subset | synced before | the next start does the same with what is left |
| while serving after a start whose unlink or directory sync failed | any subset | synced before | as above; until then every such identity stays taken |
| after that directory sync | gone | names it | nothing left to do |

**The cases the task asked about.**

- *A repeated create.* No caller can repeat an operation ID or an identity:
  the service draws both. A client's retry is a new create, answered by the
  name (`Exists`). A second MUTATION for an identity could only come from a
  bug; the store refuses it against the live object or the retired
  descriptor (Storage-core.md 6.1), as before. The file never took part.
- *Redo after a crash (S5, S6b).* The redo reads the synced suffix and the
  kept index. It names only identities in retained frames, and those are in
  `s.allocations` whether their file exists or not.
- *Trim off.* The whole journal stays, so it names every identity for ever,
  also when the index is rebuilt from genesis or discarded.
- *Trim on.* Below the floor only the catalog names an identity. A start
  without a usable index fails closed there (no genesis), so no start
  serves with a catalog that lacks one. In memory an applied identity is
  dropped with its file, so the set does not grow with the creates.
- *Checkpoints.* A committed record is what the previous two cases rest on.
  Checkpoint capture and the controlled paths make no reservation files.
- *A replica.* With a Protocol a partner may hold, and an outside selection
  may name, a frame the local journal lost or never selected
  (`TestUnselectedAllocationReservationsSurviveNewWorkspace`). There **every
  file stays and the limit still ends the volume**. Removing them needs the
  replicated proof of `105`/`8r3`.

**Downgrade.** No format changed: a binary from before vb5 opens the volume,
in both directions, and leaves files again, which the next vb5 start removes.
Two things to know first:

- *It may refuse creates at once.* It counts the root, every creation in the
  retained journal and every file against `Limits.Reservations`
  (4,096). With 4,095 or more creations in the retained journal (all of them
  with Trim off) the volume opens, reads, writes and deletes, but each create,
  mkdir and symlink gets `NO_SPACE`. No data is lost; the way out is the newer binary.
- *With Trim on it no longer knows a trimmed identity.* It draws against
  files and retained frames only, not against the catalog, and vb5 removed
  the files. Only the 122 random bits of a UUID then keep a new identity
  apart from a trimmed one; if one did repeat, the store would refuse the
  create (Storage-core.md 6.1) and the service would block. Trim is off by
  default and on only in tests.

Read from the code, not run with an old binary.

**What is weaker.** The files no longer stand as second evidence against a
journal root that was rolled back or lost behind the service's back while
the reservation root was not. An identity handed out after that point can
then only be kept apart by the 122 random bits of its UUID. Such a journal
was and is outside this contract.

**With q65 (operation IDs under Trim, [part 3](03-reuse-trim-performance.md#operation-ids-under-trim-task-q65-2026-12-22)).**
Both use the one map `s.reserved`, by operation. `reservedID` fills it at the
scan and in `reserve`; `forgetIDs` spares an operation while the map holds it;
the removal takes it out. The ID then leaves `s.ids` with the last retained
frame that carries it, or at the removal when no frame does, so the live set
still equals the one a restart builds.

Points: `storage.reservation-before-remove`, `-after-remove` (each unlink)
and `-dir-synced` (after the directory sync, in `reserve` and at a start).
Tests: `internal/fsservice/reservation_release_test.go` (each point live and
on a disk that fails from each step of a start on, with a simulator crash
that drops unsynced names; the journal crash points; unlink only after the journal
sync; work per create and start; refused creates; failed unlink; kept and
trimmed identities; a Protocol keeps the files), `reservation_lifetime_test.go`
(creates past the limit, Trim on and off, over restarts) and the harness's
SIGKILL cases, which also require that no reopen leaves a file.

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

  A reservation file is no journal history, so no tier counts it: a create
  gives it back when it ends, refused or not ([above](#removal-of-reservation-files-task-vb5-2026-12-22)),
  and a refusal gives its operation ID back too. A full volume can so refuse
  any number of creates. Only files that could not be removed count, against
  `Limits.Reservations`; then creates stop and every remove still passes.
- **Full history with Trim off.** The history limits never shrink, so a
  remove makes no room in them. Removes work until the last share is used,
  also after a restart, and then get `NO_SPACE` for good. How many that is
  for the NFS volume: [guest path](../../NFS-guest-path.md). Every
  serving generation journals a pin and a release for each file it reads,
  up to the pin tier. From there on an open for reading goes without a pin
  ([task xc5](04-reads-of-a-full-history.md)), and the NFS front end answers a
  LOOKUP without a journaled reference, so a client can still look up what it
  reads or removes. The front end does the same when the `NO_SPACE` comes from a full
  request queue, `Limits.Lookups` or `Limits.Pins`; such a handle answers
  `STALE` once its object has no name.
- **An object with more released pins than a frame cites** is reclaimed with
  a shortened list since task ac5
  ([below](#reclaim-of-an-object-with-many-released-pins-task-ac5-2026-12-23)).
  Before, it stayed an orphan and kept its space. **A volume that still holds
  such an orphan does not start with a binary from before task 2c5:** its
  start sweep tries the reclaim, fails and refuses the open.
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
    call with `Unavailable`. The service blocks at once with `store-stopped`,
    just before that, also if the commit failed in the background while no
    client asked for anything (task `mc5`; before, it went on saying that it
    serves until the next operation reached the store). The same holds for a
    commit whose data sync or index write fails. An operation that runs at
    that moment can be refused although it is durable, as at any other block.

  A restart rebuilds the index in every case.
- **The payload digest is not in the record at S4**: the block checksums
  are written outside the interval layer; the payload part of the pass
  checks them against the payload instead.
- **Hard limit.** While a cut is uncommitted and the next layer reaches
  twice its trigger, the worker waits for the commit (latency, never a
  refusal).

## Reclaim of an object with many released pins (task ac5, 2026-12-23)

A RECLAIM frame cites releases of its object's pins (`pins_released`). An
array holds at most 4096 entries and a frame must fit a segment. An object
opened more often than that (an NFS client needs about 4,100 opens of one
file) could never be reclaimed with Trim off: its space was lost.

**What the list proves.** Each entry names one protected HANDLE_RELEASE by
position and digest. It does not prove that all pins are released, and no
reader may take it for that:

- The proof is elsewhere. Each release is a protected frame of its own, and
  the store refuses a RECLAIM (`BUSY`) while the catalog holds an active pin,
  a link or a reference of the object, when it is served and at every replay.
- With Trim on the list was never complete: a trim drops the citations at and
  below the floor together with the frames they name.

| Reader | What it does with the list |
|---|---|
| service, before the frame | the reclamation policy gets **all** retained releases and all pins (`RetirementRequest`), not the shortened list |
| replay, recovery, redo | `apply` takes object and revisions; the list is not read |
| codec, normal and emergency | order, at most 4096 entries, owner-stream references |
| replication | copies and protects the frame's bytes; the list is not read |
| audit | none exists; tests compare the list with a journal scan |

**The choices.**

| Choice | What is lost |
|---|---|
| **newest that fit (chosen)** | the frame alone no longer names the older releases; they stay in the journal, before the frame |
| several RECLAIM frames | the first one retires the object, so replay refuses the second; a new "part" kind would be a format change |
| count and digest of all releases | nothing, but it is a new field: old binaries refuse the journal |
| merge old releases first | a new kind of record, and history is rewritten for a list nobody reads |

**The rule.** If all retained releases fit, the frame cites all of them,
byte for byte as before. Else it cites the newest that fit: at most 4096, and
no more than a segment holds. When the history is nearly full it cites the
newest one alone (below). The list is therefore always a gapless tail: no
selected release of the object lies between the oldest cited one and the
RECLAIM without being cited. An auditor can check that, and finds the older
ones by scanning back. A trim that ends between the making of the list and the
frame may have dropped the oldest cited ones; no reader follows them. The
format is unchanged and older binaries replay the frame.

- **Never owed.** A shortened RECLAIM can be 400 KB. The unlink, rmdir or
  rename that orphans the object does not depend on its room (task 2c5), so
  it is not charged with it. The reclaim follows only if it fits beside all
  that the service owes; else the object stays an orphan, as before, and the
  next start or explicit sweep tries again. Such orphans are what
  `homelabfs_unreclaimable_orphans` counts.
- **Room for removes.** With Trim off the last eighth of the history is for
  freeing commands, and a list of 4096 can take the room of hundreds of
  removes. So the long list is admitted only as a growing command. Where that
  is refused the frame cites the newest release alone, a few hundred bytes,
  and is admitted as a remove. This also holds for the start sweep
  (`TestShortReclaimLeavesRoomForRemoves`). A list that fits whole is charged
  to the unlink and may use the last share, as before ac5: it is never
  shortened, so 4,000 releases still take the room of about 217 removes, and
  a start with little room can leave such an orphan.
- **Old volumes.** A journal that already holds such an orphan needs nothing:
  the start sweep reclaims it, if a reclamation policy is set and the history
  has room.
- **Switch.** None of its own. Without a reclamation policy (the default of
  `fsservice.Config`) nothing is reclaimed, as before.
