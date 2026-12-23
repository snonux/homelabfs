# Storage core: one design for file size, files, catalog copies and journal trim, part 4 of 5: Integrity, trimmed receipts (D3), findings, acceptance

> **What:** part 4 of 5 of
> [Storage core: one design for file size, files, catalog copies and journal trim](../Storage-core.md),
> lines 927-1219 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for what is verified when (6), why a trimmed receipt
> is not needed (6.1), how each finding is resolved (7) and the acceptance
> list (8). **Sections:** 6. Integrity: what is verified when; 7. How each
> finding is resolved; 8. Acceptance. This summary is not normative; the text
> below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## 6. Integrity: what is verified when

| Check | Today | New |
|---|---|---|
| Journal frame CRC and hash | whole journal on every commit | new frames on every commit; whole retained journal at open and after errors; closed segments by the background recheck (`f55`); anything still uncovered at C2 |
| Payload content | never on read; rebuilt from the journal at every start | every block on every read; every written block after its flush (F3); every block by the background pass |
| Catalog invariants | whole catalog on every apply | the touched objects and names on every apply; whole catalog by the background pass and at open of a restored store |
| Catalog bytes | SHA-256 of a full image per commit, compared only on the 9p restart path | CRC per record on every read; four local set digests updated at every commit, recomputed by the background pass; derived buckets cross-checked against their primary records |
| Store and journal belong together | implied by rebuild | frame reference and chain digest in the checkpoint record (R3) |
| Budgets | summed over everything on every command | running totals; recomputed by the background pass (**D6**) |

**The background pass** never runs on the worker, and the worker never takes
its mutex. It has an index part and a payload part.

Index part:

- it walks the buckets in key order in **slices** of at most 256 records.
  One slice is: take the pass mutex, begin a read transaction, read the
  records after the pass position, add them to the running values, move the
  position, end the transaction, release the mutex. A slice reads index
  records only, never payload;
- the committer holds the same mutex from before C4's commit until it has
  applied the commit's changes to the running values, for every changed key at
  or below the pass position. So a slice sees either the index before a commit
  or the index after it with the running values already adjusted, never a mix.
  The committer waits for at most one slice;
- at the end of a pass, under the mutex, each running value must equal the set
  digest in the newest record, and the recounted totals must equal its totals;
- there are four set digests: catalog (`obj`, `ent`, `tomb`, `ret`), payload
  (`sum`), ledgers (`pin`, `op`, `del`) and derived (`opid`, `pinobj`). Every
  bucket but `meta` is in one. For the derived buckets the slice also looks up,
  in the same transaction, the `op` or `pin` record each entry points to, and
  the totals in the record give the counts both sides must have (receipts for
  `opid`, active pins for `pinobj`).

Payload part, per `sum` group, outside any transaction:

- if the group is in the table of open groups (5.2), skip it: it has changes
  that are not yet in the index, F3 covers its written blocks, and the next
  pass returns to it. Only the group is skipped, so the untouched blocks of a
  file that is written all the time (a log) are still verified. A metric
  gives the longest time any group has gone unverified;
- else read the group's checksums from the index in a short read transaction
  of its own, and end it;
- read the blocks from the payload file;
- look again: if the group is now in the table, or the object is gone, or the
  `sum` record in the index differs from the one read before, skip the group.
  A write or truncate cannot slip through: the group enters the table before
  the first change of the payload and leaves it only after a commit, which
  changes the `sum` record;
- only a block of a group that was closed before and after the read, with
  the same `sum` record, can be a mismatch.

The pass never reads the worker's layers. It checks committed state only.

A mismatch blocks the volume **only after a second read confirms it**: a
record or a block is read again under the mutex, with the same before-and-after
check; a running value that differs from its set digest
is confirmed by walking that set a second time.

Both parts pause under load like the `f55` recheck and also run on idle
volumes. Pass time grows with the index, which includes removed names and
retired allocations (section 11). Target: one pass in 24 hours (**D7**). A
pass that takes longer raises an **alert**: a status reason on the volume and
a metric with an alert rule, because nothing else caps the growth of the index
but disk space. It delays no command.

Weaker than today, with reason and compensating check:

| | Weaker point | Reason | Compensating check |
|---|---|---|---|
| V1 | A restart trusts the checkpointed store. It no longer rebuilds everything from the journal. | Restart time and journal size must be bounded. | Block checksums on every read, F3, the background pass, set digests, R3. Until trim is switched on, a failed check can still fall back to a rebuild from genesis. |
| V2 | The whole catalog is no longer validated on every apply. | It costs a pass over everything per command. | The local check is complete by induction: a valid catalog plus an operation whose touched objects and names are valid gives a valid catalog. The full check stays, in the background pass. |
| V3 | After a trim the node has one copy of old data, not two (store and journal). | That is what trimming means. | The floor trails by one committed checkpoint, which survives one lost index commit (5.6). F3 does not make a checkpoint safe to trim at; only the margin does. ZFS redundancy; later the replica condition. |
| V4 | A duplicate of an operation whose receipt was trimmed is not recognised by its receipt (**D3**). | The receipt table must be bounded. | Section 6.1: every kind is refused by a precondition that does not need the receipt, or has no effect. |
| V5 | The local set digest is weaker than a SHA-256 over a canonical image. | It must be updated in constant time. | It is local accident detection only. Authenticated fields use a canonical SHA-256 (4.3). |
| V6 | Journal prefix not reread on every commit. | `f55`; documented there. | `f55` background recheck; C2. |

Not weaker: **durability**. A command is acknowledged after the same journal
fsync and the same `Protect` as today (`service.go:415`-`:437`). The fsyncs
removed from the command path (payload, identity files, directories, images)
protected state that the retained journal can redo; they now happen in the
flusher, before the checkpoint that lets the journal be trimmed.

Stronger than today: reads are verified end to end; a misdirected write of our
own is detected.

### 6.1 D3: why a trimmed receipt is not needed (single node)

Today `storage.Apply` checks identity in two places: the receipt of the same
slot for an exact retry (`catalog.go:30`-`:37`, `:70`-`:75`), and a scan of all
receipts for "operation identity reused" (`:76`-`:80`). D3 keeps `op` and
`opid` only for slots above the floor.

Scope: **the single node only** (observer's decision). There, operation IDs are
made by the service (`newUUID`, `reservation.go:99`; for example
`mutation.go:36`, `execute.go:283`, `:339`),
and a duplicate can only come from a bug or from a journal that repeats an
effect. `105`/`8r3` must argue it again for replicas.

A duplicate is an effect frame, in the retained journal, of an operation whose
first effect was trimmed. It is applied without a receipt. This is what refuses
it, per kind. Revisions only grow, removed names keep their revision (`tomb`),
released pins stay (`pin`), retired allocations stay (`ret`):

| Kind | Refused by | Where today |
|---|---|---|
| Create, Mkdir, Symlink | the object exists with revision >= 1 while the edit expects 0; or the allocation is retired | `catalog.go:275`, `:271` |
| Write, Truncate, Setattr | the one object edit expects the old revision; the first apply raised it | `catalog.go:275` |
| Link, Unlink, Rmdir, Rename | each name edit expects the exact old name state and revision; the parent's object edit expects its old revision | `catalog.go:302`, `:275` |
| foreign-home fragment of Link, Unlink, Rename (object edits, no names) | object revision | `catalog.go:275` |
| Rename without name edits (same-object no-op, or a foreign-home fragment) | with object edits: object revision, as above. With none: not refused, and applying it again changes nothing in the catalog | `catalog.go:458`-`:463`, `:275` |
| HandlePin | the pin exists | `catalog.go:323` |
| HandleRelease | the pin is no longer active | `operation.go:84`, `catalog.go:326` |
| Reclaim | the object no longer exists; expected revisions | `catalog.go:335`-`:341` |

A refusal blocks the service and changes nothing: `Apply` validates on a copy
and touches payload only afterwards (`catalog.go:84`-`:106`); the new apply
path keeps that order.

What D3 gives up: a **different** operation that reuses an old, trimmed ID is no
longer refused for the reuse alone. Its effect is still checked like any other.
The only place an ID is stored is `Descriptor.Creation`; two objects could then
name the same creating operation. On the single node this needs a collision of
two random UUIDs. It is listed as a known limit (section 11). If the replica
argument cannot be made, the fallback is to keep `opid` for ever (24 bytes per
operation, the same growth class as `ret`) and bound only `op`.

Required tests (observer's condition): after a trim, a duplicate of a trimmed
**write, create, rename and unlink** is refused and neither catalog nor payload
changes; the same for mkdir, symlink, truncate, setattr, link, rmdir, pin,
release and reclaim; the no-op rename leaves the catalog unchanged.

## 7. How each finding is resolved

| Finding | Cause today | After |
|---|---|---|
| (a) history | `Recover` and `Advance` over all frames | `f55` tail; in-memory history and selection carry only the window since the anchor (`k55`) |
| (b) file size | full-file hash, three times | one SHA-256 over each written 4 KiB block; one 2 KiB group record |
| (c) files | 6 fsyncs per object per export; plan and budget over all objects; full image per commit | keyed reads; totals; no image; no fsync on the command path except the journal |
| (d) stored data | every file hashed three times | untouched files are not read |
| NO_SPACE at file 378 | images never deleted | no images per commit |
| restart, journal size, memory | replay from genesis; all frames kept | redo of at most three intervals; journal at most 168 MiB with the defaults (328 MiB after a lost redo commit, unless a pin holds it); after an unclean stop the restart also checks the index (D11) |

`ReadDir` and the emptiness check become a seek in `ent`. Removed names live in
`tomb`, so a directory with many removed names stays cheap. A truncate costs in
proportion to the checksum groups it drops, 64 blocks per record.

## 8. Acceptance

1. `TestWriteWorkBoundedByHistory`, `...ByFileSize`, `...ByFiles` and
   `...ByStoredData` run **without skip** and the `knownFailures` map is empty.
   They count all work, background included, averaged per unit.
2. **Bound for one write's wait** (observer's requirement). New tests
   `TestWriteWaitBoundedBy{History,FileSize,Files,StoredData}` count the work
   done **on the worker** between admission and reply (bytes written, read and
   hashed, fsyncs, index records visited) and take the **maximum over single
   commands**, not the average. Each run spans at least three cuts, three
   commits, one segment rotation and one trim, so the commands that coincide
   with a cut, a commit, a rotation and a trim are in the sample. The maximum
   at the large point may be at most twice the small point plus a constant.
   The bound, with the flusher and committer keeping up:

   | A command waits for | At most |
   |---|---|
   | its own journal append and fsync | its frames, 1 fsync |
   | a pre-image fsync | 1, only for a partial block change |
   | its own payload and layer work | its blocks, O(log n) index reads |
   | a segment rotation | 4 fsyncs, under 1 KiB, once per 8 MiB of journal (D7) |
   | a cut | no I/O |
   | a remap of the index after it grew (reads only) | one `mmap` call, plus the read transactions then open: its own and one pass slice of at most 256 index records |
   | the pass mutex | never; the worker does not take it |
   | payload sync, index commit, journal verification, read-back, trim | **nothing** |

3. **Slow-down, not growth.** A test stops the flusher and the committer by a
   hook and keeps writing. It checks that the delay per command rises
   gradually from the soft limit, never exceeds 20 ms below the hard limit,
   that unsynced files, unsynced bytes, layers and retained journal never
   exceed their hard limits, and that writes resume when the hook is released.
   At a hard limit a command waits for at most the rest of steps C1-C7 of one
   checkpoint; C8 (unlinks) and C9 (trim) are not on the path to the next cut.
   That work is: at most 1024 file syncs and 32 MiB of payload, the pages of
   at most 32,768 layer keys, `d / 64` records for each truncate in the
   interval, at most 4096 `sum` groups of reclaimed objects, 8 bytes per free
   index page, and one log creation with a directory sync. So it depends on
   the limits, on what was truncated in that interval and on the free pages of
   the index, and on nothing else of the volume. The same test runs at the
   small and the large point of all four dimensions, and once with an interval
   of 4096 truncates of large files, to show that layer memory stays within
   its limit.
4. A test bounds one checkpoint's background work. It counts everything,
   **the freelist included**, at the two points of each dimension and on a
   **fragmented index**: a volume after a mass delete of most of its files.
   The work must stay within c x (dirty blocks x log n) + 8 bytes x (free
   pages) + a constant. The free pages are exported as a metric and read by
   the test.

   **A full volume can be freed (test 4a, without snapshots).** A test fills the data dataset and the
   journal until growing commands get NO_SPACE, then checks that unlink,
   rmdir, truncate to smaller, release and reclaim all succeed, that space
   returns after two commits, and that a growing command succeeds again. A
   second case uses up the reserve and checks the clear NO_SPACE reason.
5. Bounds per command, amortised over everything. `n` is the number of index
   records (it includes removed names and retired allocations, section 11),
   `w` the bytes written, `d` the blocks dropped:

   | Dimension | Bound for a write |
   |---|---|
   | history | O(1) |
   | file size | O(w / 4096 + log n) |
   | number of files | O(log n), no fsync but the journal's |
   | stored data | O(log n) |

   Lookup, getattr, create, unlink, rename, setattr: O(log n). Readdir:
   O(log n + page). Truncate: O(log n + d / 64). Checkpoint: O(dirty blocks x
   log n + d / 64 + f), in the background, `f` being the free index pages
   (8 bytes each). Restart: at most three intervals of redo (five after a lost redo commit), one commit and
   the freelist load; after an unclean stop also one pass over the index
   records (D11), which grows with `n`. Journal on disk: at most 168 MiB with the defaults (88 MiB while
   background work keeps up; 328 MiB after a lost redo commit, until the
   next two commits),
   unless a pin holds it.
6. The existing crash and recovery suites pass: `internal/apply`,
   `internal/storage`, `internal/fsservice`, `internal/journal/segment`, ported
   to the hooks of section 5. Every step of W, F, C, T and R has a crash test
   under lose, keep and tear, a lost index commit and a stale index. Named
   cases from the review: crash after the first pre-image of an interval with
   the log's data kept and an unsynced name impossible by construction (the
   test asserts no cut happens before the next log's directory sync); lost
   commit `K` after C7 unlinked files, with a redo that would have written to
   a reclaimed object; a block written in interval `K`, flushed, and partly
   rewritten in interval `K+1` before commit `K`.
   Recovery cases from review round 2, each on a store whose two original
   intervals were at **twice the trigger**, with blocks **torn in the last
   original interval** whose partial change lies late in the suffix: recovery
   configured with **small cut triggers** (the test asserts that redo makes no
   cut, no commit before the end and no deletion); a **crash at every step of
   R1-R8** and at every redo write, then recovery again, also three times in
   a row; a frame durable without its pre-image (crash between W4 and W3);
   an original log with a torn tail; a lost commit `P+1`, alone and after
   some served commands; a check that no file is deleted before commit `P+2`.
   Background pass: a commit between two slices, a write between the two
   looks of the payload part, and a reclaim during the read must not raise a
   mismatch; a real corruption must, after its second read.
   From review round 3: a pre-image that redo does not write because a record
   with the same content, of **another block in a log of interval `P`**,
   already exists, then a second crash; a suffix above five hard-limit
   intervals is refused with its reason and nothing is changed; a lost redo
   commit followed by two served hard-limit intervals recovers within 160 MiB
   and 80 MiB.
6a. **Race tests for the sequence lock** (`-race`, in S3 for the pass and in
   S5 for F3): a hot block rewritten in a loop while the pass and F3 read it,
   with a hook that holds the worker **between its `pwrite` and its note**;
   a block that F3 is about to read back is cut by a **truncate**; a file
   written in every interval still has its old groups verified by the pass.
   No mismatch may be raised. In S3 "open" has the meaning given in 5.2.
6b. **Truncate at the hard limit.** A test brings the store to a hard limit,
   truncates to zero the largest file the volume's byte budget allows, and
   measures how long the next write waits. Run for the budgets meant for a
   canary. **If the wait is over 1 s, the step files a task that blocks `yr3`
   and `pv3`**: spread the truncate over commits as reclaim is (a durable
   range record and an epoch per `sum` value, as review round 3 describes).
6c. **D11 and the NFS path.** `o55` measures the index check on a volume of
   canary size and confirms two things: a client mounted with `955`'s mount
   profile sees its pending writes complete, without error, after an unclean
   stop whose check lasts that long; and `755`'s rule holds for the whole
   check: the volume is "not serving", requests get `NFS3ERR_JUKEBOX`, and no
   reply is sent before R9.
   A small-volume case: a 64 MiB budget starts, reports its interval and
   reserves, and passes the write-wait and freeing tests with them.
7. Refusal tests: store ahead of journal, foreign journal, trimmed gap, changed
   block without pre-image, bad record CRC, marker 1.0, the duplicates of 6.1.
8. The chain digest property test of 4.1.
9. The controlled-restart tests named in 4.2 pass unchanged at every step.
10. No format golden changes except the compat inventory matrix.
11. Before a canary, and before the reuse and trim switches are turned on:
    `o55`.
12. **A volume that acknowledged writes always opens again with the same
    settings** (observer's rule). Running out of any budget may refuse new
    growth; it never refuses a restart. Background: `e55` found that today a
    volume answers NO_SPACE after about 500 small writes and then cannot be
    reopened ("replay into workspace: NO_SPACE"), because the progress images
    fill their budget. `e55` adds a red Go test for that case, a known
    failure until S4.
    Test, **for each budget** (journal bytes, journal **frames**, journal
    **segments**, index, payload bytes, objects and names; the frame case with
    small metadata commands under a pin that blocks the trim, and at S4 and
    S5 against the whole-history limits), **after S4 and again after S6**, with and without the reuse and
    trim switches: fill until growing commands are refused; stop, once cleanly
    and once by a kill; reopen with the same settings; every acknowledged
    byte and name is readable; unlink, truncate to smaller and reclaim work;
    after them a growing command succeeds again.

