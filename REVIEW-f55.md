# Review round 1 for task f55

Branch `claude/commit-cost-journal-history-r16bgk` at 9f69cc8. Three commits
on merge base d55b108: 7506083 (red test), f9379d5 (fix), 9f69cc8 (pacing).
Host: `vm` (cloud). There is no `ask` CLI and no crap-check script here, so
step 1 (`ask info`) and step 6 (CRAP) were not run. Neither counts as a
blocker. Focus: durability (items a to f of the round-1 card).

```text
Review round 1 for task f55
Checks run:
  go build ./... ok; go vet apply, fsservice, segment: clean; gofmt -l internal: clean
  go test -count=1 ./internal/apply ./internal/fsservice ./internal/journal/segment: ok (as root)
  go test -race -count=1 -timeout 60m (same packages): ok (112 s / 100 s / 72 s)
  No test deleted or modified (git diff --diff-filter=DM on *_test.go: empty)
  Trial merge with origin/main 524eb58: conflicts in README.md and docs/Performance.md;
    go test ./... on it: fsservice FAILS (TestWriteWorkBoundedByHistory,
    TestWriteWorkCountersAllCounted), 77 other packages ok; see "Merged run"
  Mutants (15 run, 11 killed): see the table below
  Starvation probe (scratch test, not committed): 4 concurrent writers, Pass 200 ms:
    0 background passes in 4 s (about 20 when idle); 3 passes in the 600 ms after the load stopped
  ask info: not available (cloud); crap-check: not available (cloud)
BLOCKING:
  1. internal/fsservice/commit_tail.go:282 (prefixPass yield loop): under a
     steady concurrent load the background check never runs. The loop sleeps
     while busy > 0 or the queue is non-empty, with no upper bound. With four
     writers the probe got 0 passes in 20 periods. During that time, damage
     to old journal bytes is never found, and commits keep acknowledging on
     top of it until the next restart, takeover or checkpoint. The decided
     design asks for a full pass in a stated time under load too. Neither
     Durability.md nor the code gives one: "within two passes plus the time
     spent running commands" has no bound when commands never stop. Fix: a
     minimum share of work, for example at least one piece per N commits or
     per T when overdue, or reading one piece outside the commit lock even
     while busy once a pass is late. Then state the full-pass time under
     load, and add a test that keeps the queue non-empty and still sees a
     pass (and a damaged segment found).
     How to see it: the starvation probe above. It is any loop of four
     goroutines doing Dispatch + Wait while counting tail.passes.
  2. Merge with main (i55 already merged, 95ae975): two i55 tests fail on
     the merge, and README.md and docs/Performance.md conflict.
     (i) TestWriteWorkBoundedByHistory: "history is now within its bound:
     remove its knownFailures mark (f55)" (write_scaling_test.go:219 on
     main).
     (ii) TestWriteWorkCountersAllCounted: "counter reread-records / reread-
     bytes did not move". i55 counts rereads in segment Recover and Reader
     (workstats.RecordRead) and hashing in readHistory (workstats.Hashed).
     f55's new commit path, Cursor.scanFrame and appendHistory, has neither
     hook, so the counters show reread=0. A lost hook is exactly what that
     test guards against: it makes a dimension look bounded without
     measuring it.
     Fix at merge: add workstats.RecordRead(len(data)) after consume in
     Cursor.scanFrame, and workstats.Hashed(len(e.Bytes)) per frame in
     appendHistory. Remove `"history": "f55"`. Resolve the doc conflicts,
     including i55's Performance.md table and the knownFailures comment
     ("needs f55 as well").
     Verified on a trial merge: with these hooks and the mark removed,
     history reads reread=2 records / 4.9 KiB at both 10 and 100 commits.
     TestWriteWorkBoundedByHistory, TestWriteWorkCountersAllCounted and
     TestCommitRereadBoundedByHistory pass, and the other three bounds stay
     known-skip.
     How to see it: git merge origin/main; go test -run TestWriteWork
     ./internal/fsservice.
NON-BLOCKING:
  - Mutant M9 survived every test (segment and fsservice): `prefixShape`
    returning true. The post-rotation metadata check (names and sizes of the
    verified segments) is untested. Add a case that rotates, then truncates
    or removes an old sealed segment before the next commit, and requires
    ErrTailChanged and a complete verification.
  - The post-rotation path (cursor_tail.go:75-86) does not compare the file
    identity of the renamed tail. Durability.md lists "whenever the tail
    segment's file identity or size is not what the tail expects" without
    that exception. In practice the effect is the documented weaker case (old
    bytes are left to the background check), but the sentence should say
    "except right after a rotation", or the check should compare the
    identity (a rename keeps the inode).
  - Mutant M4 survived: `t.failure.Load() == nil` in tailBound is redundant
    (stopReason makes check() refuse first, and prefixFailed invalidates the
    cursor). Harmless belt and braces; a direct test would pin it.
  - rebuildTail after advanceComplete rereads the journal independently of
    the Advance that compared it with the applied history (two full reads,
    and a small TOCTOU window). If bytes changed in between, the cursor pins
    the changed bytes, so the background check compares against them, not
    against the applied history. Only a restart would find it. Building the
    cursor from the same read, or comparing the pinned frames with
    r.history, would close it.
  - Restart now reads the journal twice (Replay, then the cursor's Refresh).
    Restart cost is not the commit path, but it is worth a line in
    Performance.md next to "restart time grows".
  - apply.AdvanceAppended (54 lines) and appendHistory (57 lines) are over
    the 50-line limit.
  - Commit message f9379d5 quotes the red bound as 65536; the test now uses
    16 KiB (tighter, fine). The red-first message itself is accurate.
Verdict: BLOCKED
```

## Focus answers

**(a) Triggers.**
- *Tail replaced by a file of the same size.* Identity is `(dev, ino)` only
  (`vfs.Identity`; no mtime). A replacement by rename gets a new inode. The
  writer holds the old inode open, so ZFS cannot reuse its object number
  while the tail is live. Extend refuses it and the complete verification
  fails closed (tested, mutant M1 killed at fsservice level; M1b survives
  in the segment package tests only).
- *Same inode rewritten in place, same size.* Not seen by Extend: no mtime,
  and the read-back starts at the verified offset. Bytes before the offset
  are left to the background pass, which hashes `[0, Size)` of the unsealed
  segment too. Durability.md states this ("Damage to the tail segment's
  verified bytes is found the same way"). Bytes after the offset are the
  frames being read back, so they are checked. The exception is the
  post-rotation path (see NON-BLOCKING).
- *Page cache against disk.* The read-back is a normal `ReadAt`, so it reads
  the page cache or ZFS ARC: what a restart without a reboot reads, not what
  a cold restart reads from media. This is unchanged from before f55 (the
  old path also read through the cache). O_DIRECT would force a media read
  per commit, which is a device round trip on every commit. On ZFS, direct
  I/O semantics vary by version and platform, and ARC may still serve.
  `posix_fadvise(DONTNEED)` does not evict ARC. ZFS block checksums already
  catch media corruption on the next real read (restart, background pass
  after eviction). It does not matter for this task. It deserves one
  sentence in Durability.md, because "read back from disk" there means
  "from the file", not "from media".
- *Writer change, authority change, checkpoint, error paths.* Writer and
  authority: tested, mutants M2 and M3 killed. Checkpoint: the restart
  capture compares a full recomputation with the carried sum
  (`restart.go:43`); tested (damage plus SuspendControlled refuses). Append
  and sync error: tested, M5 killed. Read-back error: falls back to the
  complete verification, tested. Unexpected size: tested, M12 killed.
  Background failure stops serving: M10 killed; missing file M13 killed.

**(b) History digest.** The selected-prefix digests (`h.prefixes[n]`) are
written to disk: `publish(... h.prefixes[n] ...)` in `applyNew` goes to the
progress root. `h.sum` goes to the Authorizer. Both must equal the full
recomputation. The property test (200 random splits) compares the sum,
every prefix, the selected indices and the byte count, and mutant M11
(dropping the flag byte) is killed. `SuspendRestart` also compares a full
recomputation with the carried sum. They are identical, so this is not
blocking. No new on-disk field depends on the carried state.

**(c) Fail closed.** Every Extend or AdvanceAppended mismatch either
invalidates and falls back to the complete verification, or blocks. Neither
path serves. A background failure sets `stopReason`, so `State`, `Status`
and `check()` refuse at once. Dispatch returns Unavailable (tested). A
command already past `check()` sees `failure` in tailBound, so it takes the
complete verification and cannot acknowledge over damage that the
verification finds. Latency is detection time (item d) plus nothing.

**(d) Background pass.** The default is 5 minutes, and it cannot be turned
off (`normalize` rejects a negative value, zero means the default). It runs
when idle: tested, two passes seen. It pauses under load: tested, M7
killed. **It can be starved forever by a steady concurrent load**:
BLOCKING 1. A single synchronous client still leaves gaps (probe: 12 of
about 20 passes in 4 s, 1158 commits).

**(e) Durability.md.** The weaker point is stated truthfully for idle and
bursty load. It is incomplete in three places: (1) no bound under sustained
load (BLOCKING 1); (2) the identity trigger does not apply right after a
rotation; (3) "read back from disk" is through the cache. A transient I/O
error in the background check also stops the service. That is fail closed
and acceptable, but worth stating.

**(f) Numbers.** TestCommitRereadBoundedByHistory runs by default (2.4 s
here) and requires zero complete verifications on the commit path. Bytes
reread per commit here: 1466 / 1466 / 1466 at 10 / 160 / 1000, against the
recorded 26,054 / 347,302 / 2,141,794 before. These match Performance.md.
What still grows: the catalog image. i55's counter on the merge shows
`encoded` 41.9 -> 65.8 KiB and `written` 14.2 -> 26.2 KiB from 10 to 100
commits, which is S4/m55 and is confirmed. It stays within i55's factor
for now. TestWriteWorkBoundedByHistory can and must be unskipped, together
with the two counter hooks (BLOCKING 2). It then passes with reread=2
records / 4.9 KiB at both points.

## Mutants

| # | Mutation | Result |
| --- | --- | --- |
| M1 | Extend: drop identity check | killed (TestCommitTailIdentityAndSizeChecked) |
| M1b | same, segment package tests only | survived (covered at fsservice level) |
| M2 | tailBound: drop writer check | killed |
| M3 | tailBound: drop authority check | killed |
| M4 | tailBound: drop failure flag | survived (redundant with stopReason) |
| M5 | block(): no Invalidate | killed |
| M6 | CheckVerified: skip hash compare | killed (DamageFound corrupted/replaced) |
| M7 | prefixPass: no yield | killed (PrefixCheckIdleAndUnderLoad) |
| M8 | AdvanceAppended: no early-effect refusal | killed |
| M9 | prefixShape always true | survived (segment and fsservice) |
| M10 | prefixFailed: no stopReason | killed |
| M11 | appendHistory: no flag byte | killed (property test) |
| M12 | Extend: no shrink check | killed |
| M13 | checkSegment: missing file returns nil | killed |

Not run: CRAP (no script in the cloud). golangci-lint was not run.

## Merged run

Trial merge `origin/main` + branch, with the doc conflicts taken from main
and the code unchanged, `go test -count=1 ./...`: 77 packages ok, and
`internal/fsservice` FAILS with TestWriteWorkBoundedByHistory and
TestWriteWorkCountersAllCounted (BLOCKING 2). Nothing else failed, and the
known flake x55 did not show.
