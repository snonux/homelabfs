# Review of task 0c5 (a blocked stop keeps the S6b guard), round 1

Durability review, report only. Commit a52ee290 on
`origin/0c5-guard-on-blocked-close`, base main 47494423 (m65 merged).

**Verdict: PASS.** No blocking finding; every run below is green.

## Summary

The fix is sound. `Service.Close` now names a journal end only when (a)
nothing blocked the service (`endedBlocked`, set by the worker before
`done` closes, and `stopReason`) and (b) `segment.Writer.End` vouches for
the end (no failure, nothing unsynced, not closed) and that end is the last
selected frame. Otherwise it passes 0 and the final commit keeps the guard,
so the next start takes the crash path (J0, redo of every complete COMMIT).
I found no order in which the guard goes while the file holds more or less
than the record names. The tests catch the pre-fix rule and every mutant
that changes behaviour; the survivors are equivalent today or defence in
depth (N1, N2).

## BLOCKING

None.

## NON-BLOCKING

- **N1 (tests): `segment.Writer.End` has no unit test of its own.** Mutants
  G (drop `w.err == nil`), H (drop `len(w.pending) == 0`) and I (drop
  `!w.closed`) leave every test green (fsservice, `TestStopSeedsBlocked`,
  `internal/journal/segment`). At the service level they are masked today:
  every `w.fail` path reaches `s.block` (`journalProtected`,
  `controlled_view.go:49`) and every command flushes or blocks, so `endedBlocked`
  already covers the same states; I is equivalent (a second Close finds the
  store closed and commits nothing). But `End` is new API with a stated
  contract ("ok is false after a failed write, sync or rotation, with frames
  no sync covers yet, and once closed"), and nothing pins it. A small table
  test in `segment` (fail each failpoint, group mode with an unflushed
  receipt, after Close) would make the second half of the condition stand on
  its own, as the commit claims. The two Flush callers that do not block on
  error (`controlled_source_proof.go:64`, `controlled_restart.go:47`) can
  only fail with pending empty (usable/ctx), so they set no new `w.err`; if
  that ever changes, `End` is the only guard and it is untested.
- **N2 (tests): mutant B (drop `s.stopReason.Load() != nil`) survives.** With
  `endedBlocked` alone, every test passes: `stopReason` is set before Close in
  all four subtests of `TestBlockedCloseWithoutSuffixKeepsGuard`, so
  `State()` is already Blocked when the worker ends. The check matters only
  in the window after `<-s.done` while `stopPrefixCheck`/`stopPass` finish. A
  failure there is an index or prefix check, not a journal write, and the
  writer half still vouches for the file, so dropping the guard there would
  not bring U1 back. Harmless, but untested; a comment or a test with a pass
  failing inside `stopPass` would close it.
- **N3 (nit): mutant J (ignore a `writer.Close` error) survives.** No test fails
  the descriptor close. With `End` ok, every frame was already synced, so the
  error cannot hide bytes; keeping the guard is merely conservative.
- **N4 (pre-existing, platform): a sync error reported once and then success
  across a restart.** Inside one process the writer's error is sticky (`fail`
  never clears `w.err`), so no false success. Across a restart on the same
  boot, J0 (`syncSuffix`) relies on fsync. On Linux page-cache filesystems an
  fsync error can leave a page clean but not on disk; a later fsync on a new
  descriptor may then return 0 ("fsyncgate"). The start would read the failed
  frame from the cache, apply it, append after it, and a later eviction or power
  cut leaves a hole before acknowledged frames: interior corruption and a
  refused volume. This is the same with Trim off (and was, before 0c5, a U1
  refusal at once with Trim on), so 0c5 neither adds nor removes it. On the
  target (ZFS), a write error suspends the pool rather than dropping dirty
  data, so the exposure is low. `docs/spec/Local-io.md` ("Assumed storage
  contract") says what a successful fsync means, but not what the system does
  after a failed one; worth one sentence there, in a new task.
- **N5 (pre-existing): lint.** The current golangci-lint (built with go1.26)
  reports two staticcheck findings, both in files 0c5 does not touch:
  `internal/fsservice/reopen_budget_test.go:488` S1040 and
  `internal/storage/apply_local_test.go:559` QF1001 (the latter is my earlier N3).

## (1) Other orders: can the guard go while the file holds more or less?

`guardRecord` drops the guard only when `closeEnd != 0` and the final
record's `Through == closeEnd`. I checked each order you named against
that.

| Order | What happens | Guard |
| --- | --- | --- |
| Cancel during Close | Close takes no context; the worker uses `context.Background()`; requests cannot cancel the writer. Admission is closed and the queue drained before `cleanEnd`. | as for a normal stop |
| Second Close (serial or concurrent) | Both wait on `done`; `sourceCut` serialises the rest. The second sees `End` not ok (closed): 0; `Store.Close` finds `ready` false and commits nothing. Tested (`stop` closes twice). | unchanged by the second |
| Close during a rotation | A rotation runs inside `Append` on the worker; Close waits for the worker first. A failed seal, publish or create calls `fail` (`err` set) and blocks. If the SEAL or the next OPEN is the last frame, `End` is not the last selected frame. Tested: `before-create`, `after-create`, `before-rename`, `after-rename`, `before-directory-sync#2`, and the seeded family. | kept |
| Trim | `closeTrim` sets `ready` false and calls `StopTrim` before `cleanEnd`; a trim removes closed segments at or below the floor only, never the open one, and does not move `w.next`. A failed trim only counts a failure (extra files below the floor, which R2 skips). | unaffected |
| Rewrite, export, controlled checkpoint | The controlled paths refuse while Trim is on (K9, `refuseTrimmed`); controlled work runs on the worker, so it ends before `done`. | unaffected |
| Store checkpoint (committer) | The final record is written by `flushLayer(…, true)` in one bbolt Update with the guard keys. | atomic with the record |
| Error in the guard write or its sync | The drop is in the same transaction as the record. A failed Update rolls back; a failed meta write or meta sync leaves either the old meta (old record + guard) or the new one (record at `end`, no guard). Both are consistent pairs. `Close` returns the error. | all or nothing |
| Store not serving (`cat.err`) | No final commit: the last record and its guard stay; the suffix holds acknowledged frames and is redone. | kept |
| Failure at stage `advanced` | The store applied the failed command; `selection` did not move. Blocked: 0. The record may name the failed COMMIT; the start shows it (test expects "yes"). | kept |
| `ErrLimit` on the COMMIT after a written MUTATION | No `fail`, but `journalProtected` blocks; `End` is the MUTATION, not selected. | kept |
| A sync error then success | The writer error is sticky. Across a restart see N4. | kept |
| Healthy start on a journal that ends unselected | `End` is the SEAL or MUTATION. Tested by `TestCloseWithUnselectedTailKeepsGuard` (two restarts keep it, a write then a clean stop drops it). | kept until a stop can vouch |

"Less than reported": `End` is ok only with nothing pending, so every frame
up to `w.next - 1` was covered by a successful file sync, and every segment
name by `create`'s directory sync or `seal`'s publish. I found no path in
which the file holds less than `End` after an ok answer, apart from N4.

Races: `endedBlocked` is written by the worker before `close(s.done)` and read
after `<-s.done` (happens-before); `selection` likewise; `End` takes the
writer lock.

## (2) The crash path after a blocked stop

Kept states after a blocked stop: no new frame; a MUTATION alone; MUTATION
and COMMIT, synced or not; the SEAL as the end, under the open or the closed
name; an empty next segment; the next OPEN as the end; a store already past
`selection` (stage `advanced`). In each the final record names at most
the last frame the store applied, and every acknowledged command is at or
below `selection`, which was synced before its answer. So the record covers
every acknowledged write; the suffix after it holds only frames the caller
got an error for (and structural frames). The guard is on with the record's
epoch (`putGuard` in the same Update), so `checkGuard` takes row 1 and the
start redoes the suffix. `TestBlockedCloseKeepsGuard` (15 faults × 5 warm
counts), `TestStopSeedsBlocked` and the race and crash runs below confirm it.

**The failed frame.** It may be there, whole, or absent. It is never half
applied (a COMMIT selects the whole MUTATION). Once a start has read it, J0 has synced it
and every later start reads the same suffix (Lemma 0). So "absent at one
start, present at a later one" cannot happen, apart from N4. It can appear
**after** the error was answered, at the next start: the bytes were in the
file, the sync failed or was never reached, and J0 makes them durable. The spec says so:
`docs/spec/Filesystem-service.md` line 104, "Errors and abandoned waits
never promise rollback", and the disposable profile selects any complete
local COMMIT on restart (line 71-73). The new text in
`03-reuse-trim-performance.md` ("A command answered as failed may then be
there, whole, or be absent") cites it. Correct. One note: a client that
retries a non-idempotent command after such an error may see it applied twice
unless the operation ID dedups it. That is the existing contract of an
error, not new in 0c5.

## (3) Trim off

- **Reuse off (the default):** `job.guard = s.config.Reuse && …`
  (`committer.go:278`), so no guard key is ever read or written and
  `closeEnd` is unused (it only gates the `StorageCloseCommitted` failpoint
  in `Store.Close`). Exactly unchanged.
- **Reuse on, Trim off:** the only difference is one index key. After a
  blocked stop, or a stop on an unselected tail, the final commit now
  **keeps** `s6b-epoch` in Meta (`guardRecord` line 91), where before it
  deleted it. With no floor, `checkGuard` ignores that key (it refuses only
  `s6b-open`), and a later floored commit puts both keys. The state equals the
  one every unfloored commit and every crash already leaves. Observable
  behaviour is unchanged; the record, the clean flag and the start path are
  the same.

## (4) Half a frame at the end (for a new task, not blocking 0c5)

Confirmed: a partial final frame in the last open segment makes
`segment.Recover` return `*TornTail`, and `fsservice` rejects a `Repair`
callback (`service.go:715`), so every start refuses, with Trim on or off
(`TestBlockedCloseTornFrame`). The message is `incomplete journal tail
<file> at <boundary> of <size>`.

**Which single real faults lead there:**

| Fault | Leads to a torn tail? |
| --- | --- |
| ENOSPC in the middle of a write | Yes when the write is split. ZFS `zfs_write` assigns one transaction per record-sized chunk, and a quota or full pool can fail a later chunk; the call then returns a short count. Go's `WriteAt` returns n < len with the error, and the writer maps that to `ErrShortWrite`. Large frames (a big Write) and any frame that crosses a recordsize boundary are split. A full pool is the most likely real cause, and freeing space does not help: the volume stays refused. |
| EIO in the middle of a write | Rare on ZFS (writes go to the ARC; with `failmode=wait` the pool suspends and the call blocks). With `failmode=continue` the same split as ENOSPC is possible. |
| kill -9 | Linux page-cache filesystems check for a fatal signal between pages (`generic_perform_write`), so a write longer than a page can stop short and the partial bytes stay in the cache and reach the disk. I did not verify whether ZFS's write loop (FreeBSD or Linux) checks for signals; `docs/design/Emergency-EW1b-plan.md:434` states "SIGKILL keeps the page cache, so a torn or short write never appears", which holds only for a write that completed. |
| Power cut on ZFS, recordsize smaller than the frame | Yes. Each chunk is its own transaction, and a txg can close between two chunks of one `write`. A power cut then keeps the first part only. The same holds for any frame that crosses a record boundary, so "recordsize smaller than the frame" is sufficient, not necessary. The simulator's `Tear` mode models exactly this (`Local-io.md`). |

**Is it specified?** Yes, as fail closed: `Journal-format/02` ("Torn
tails"): preserve, and truncate only after authority proves nothing
protected or accepted is discarded, keeping the original as evidence.
`Filesystem-service.md` line 56 says the service never repairs a torn tail,
and the S6b text now repeats it.

**Is the operator told?** Only by the error text, which names the file and
boundary. No runbook (Lab-operations, NFS-guest-path, Administration) says
what to do; I found none that mentions it.

**Would it be safe to drop such a tail?** In the local (disposable) profile,
yes, under conditions a new task can check mechanically:

1. The partial frame is the last bytes of the last open segment (already
   required for `TornTail`).
2. No answer can depend on it. The writer answers only after a successful
   sync that covers a completely written frame, and it stops at the first
   failed write. A synced frame cannot be torn by a power cut (fsync contract).
   So a torn frame was never covered, and nothing after it was written by that
   writer. The exception is N4 (a lying fsync), which breaks every rule here
   anyway.
3. The kept index record's `Through` is below the boundary (the store applies
   only synced, selected frames), and no redo bucket names an end beyond it.
4. In a replicated profile, no retained acceptance or durable-prefix
   assertion reaches the torn sequence. This is the G-04 classification that
   `segment.ClassifyTornTail` already implements for origin streams.

Then: move the bytes from the boundary to the end into a quarantine or evidence file, sync it,
truncate, sync the segment and the directory. The existing `Repair` hook
and `truncateTail` do the second half. Without this, one ENOSPC on a full
pool turns into a permanent outage of the volume with every acknowledged
write intact. I suggest a new task with an operator message that names the
condition and a tested repair for the disposable profile.

## Mutants of the fix

Each run: `go test ./internal/fsservice/`, `TestStopSeedsBlocked`
(60 seeds) and `go test ./internal/journal/segment/`, on a copy of
a52ee290, the file restored after each.

| Mutant | Change | Result |
| --- | --- | --- |
| A | drop `s.endedBlocked ||` | killed: `TestBlockedCloseWithoutSuffixKeepsGuard/state` |
| B | drop `s.stopReason.Load() != nil ||` | **survives** (N2) |
| C | drop the whole blocked half | killed: `…WithoutSuffix…` external, pass, prefix-check, state |
| D | drop the whole writer half | killed: `TestCloseWithUnselectedTailKeepsGuard` mutation, seal |
| E | ignore `ok` | survives; masked by the blocked half (every way to `ok` false blocks) |
| F | ignore `last != selected` | killed: `TestCloseWithUnselectedTailKeepsGuard` |
| G | `End` without `w.err == nil` | **survives** (N1) |
| H | `End` without `len(w.pending) == 0` | **survives** (N1) |
| I | `End` without `!w.closed` | survives; equivalent (second Close commits nothing) |
| J | ignore a `writer.Close` error | survives (N3) |
| K | `endedBlocked = false` | killed: `…WithoutSuffix…/state` |
| L | the pre-fix rule (always name the last selected frame) | killed: `TestBlockedCloseKeepsGuard` (7 faults) and `TestStopSeedsBlocked` |

So each half of the condition removed alone fails a test (C, D), as the
commit says, and so does the old rule. The sub-conditions of `End` and the
`stopReason` term are not pinned (N1, N2).

## Docs

The new text (U9 rows, the blocked-stop rule, the downgrade note, the
operator rule on `IntervalBytes`, the harness entry) matches the code. The
`IntervalBytes` rule is tested by `TestLowerIntervalAfterCrashRefuses`. The
docs checks pass: README size, doc size, index, links with `--live`.

## Runs (a52ee290, TMPDIR on tmpfs)

| Run | Result |
| --- | --- |
| `go build ./...` linux, freebsd | ok |
| `go vet ./...` | ok |
| golangci-lint (go1.26 build), fsservice, journal, storage | 2 pre-existing findings (N5) |
| docs: readme, size, index, links `--live` | ok |
| `-race` storage, apply, index, journal, failpoint, fsservice | ok (842 s) |
| storagecrash plain, `-timeout 60m` | ok (235 s); `TestStopSeedsBlocked`: 60 of 60 seeds blocked on a floored record, the failed command applied in 6 |
| storagecrash `-race` | ok (760 s), no race reported; the same 60 of 60, applied in 6 |

Mutants ran in parallel with the race units, at extra load; nothing hung.
The commit's gap ("the full storagecrash suite and the -race runs were still
to run") is closed by these runs.

## Verdict

No BLOCKING finding. N1-N3 are test gaps of defence-in-depth terms; N4,
N5 and section (4) predate 0c5 and belong in new tasks.

**PASS**
