# Second durability review of gb5

**PASS for merging `gb5-retention-wiring` at `cef220f8`.** The key is off by
default, no daemon has a lease holder, and so nothing is deleted.

**A lease holder stays BLOCKED**: the open points of
[the first review](https://github.com/snonux/homelabfs/blob/gb5-review-1/REVIEW-gb5.md)
remain, and there is one new point, 16 (F7 below).

> **What:** report-only review of `305a36e9..cef220f8`, then of the lease-holder
> design. **When:** before merging gb5, before fixing F7, before building hb5.
> **Sections:** answers, F7, what was run, limits of this review; part 2 is the
> design.

2026-12-23. No lab run and no real disk: simulated disks, in-memory and loopback
networks. candidate-3 was not looked at. No product code is changed here.

## Part 1: the branch

| Question | Answer |
|---|---|
| F1, F2, F3 closed? | Yes. |
| The author's two bugs (trims that stop after a restart) gone? | Yes, in every restart order tried. |
| A third of that kind? | No further stall of the trims. But one restart bug that can lose a confirmed copy: **F7**. |
| Can a trim remove a frame still needed? | Not seen with F7 fixed. With F7, yes, once a lease holder exists. |
| Seven high rules undone | All seven tests fail, as they should. |
| Default without the key | Same files and sizes, log lines, dialed peers and admin replies as main. |
| Merge with ab5 and ib5 | Correct. |

### F7 (new, point 16): a copy's directory may not be durable

`mkdirAll` in `internal/replication/receiver/paths.go` syncs the parent only when
its own `Mkdir` created the directory. If the directory is already there, it skips
the sync.

1. B makes the directory of its copy of C's stream and dies before the sync of the
   parent. A kill is enough; the disk keeps running.
2. B's next lifetime finds the directory, skips the sync, writes and syncs C's
   frames, and confirms them to C.
3. The power fails. The directory's name was never durable, so the whole copy is
   gone, although B confirmed it.

A directed test shows it: B confirmed 5 frames and holds 0 afterwards. With an
unconditional sync the same test passes. The random test hit it too, at several
seeds.

- **Today:** nothing is trimmed, so the creator still has every frame, and the F1
  alarm reports the loss. That is why it does not block the merge.
- **With a lease holder:** the creator may have trimmed those frames because of
  B's confirmation. Then a confirmed copy is really lost.
- **On ZFS** a later fsync may well make the name durable too. I did not test that,
  and the code elsewhere does not rely on it: `makeOriginDirectory`, `makeSpool`
  and `makeReclaimDirectory` sync always.
- The function is older than gb5, but gb5's key is the first to run it in a daemon.

**Fix:** remove the `if err == nil` around the `SyncDir`, and add a test that dies
between the two steps, restarts, confirms, and then loses power. I recommend it as
the next commit after the merge. `mkdirPrivate` in
`internal/journal/segment/origin_source_torn.go` has the same pattern for evidence
directories (from reading, not tested).

### 1. F1 to F3, and restarts

- **Restarts:** three daemons over loopback, three restarts each, with each node as
  the writer, session timeouts of 20 s and 1.5 s, quiet lifetimes in between, and
  the lease holder only from the second lifetime on. Copies were trimmed at both
  other nodes every time, and no copy was reported lost.
- **One node without the key**, each in turn: nothing is trimmed beside it, sessions
  stay up, and trims go on once it has the key.
- **A full copy** whose bulk connection is lost once, twice, on both sides, or right
  after the trim: it goes on. So does one whose node restarts while it is full, with
  and without a power cut.
- **The first bulk connection is lost** before the service sees it: the node still
  gets the others' checkpoints.
- **"One by one" has a limit that is older than gb5.** A restart of A or B needs a
  new authority, and a running daemon installs only once. So the daemon tests
  restart all nodes. Real one-by-one restarts were only tried in the node model.

### 2. Random orders, kills and power cuts

24 seeds, with about 10 to 25 restarts and 2400 to 3700 unlinked frames each in the
runs that logged them. Each mixes writes, trims of all nodes at once, snapshot pins,
lost connections, new installs, kills at a random disk step and power cuts. Before
each unlink the test checks that the frame is archived, not pinned, and that every
other replica has it or already trimmed it. After each restart it checks that no
confirmed frame is missing. At the end everything must converge and every node must
trim again.

- With F7 fixed: **no check failed in any run.** 22 of 24 seeds ran to the end.
- The other two (10 and 21) were stopped by my harness: it waits for a session with
  a node that it had already killed. They count as not finished.
- Without that fix, seeds 6, 15 and 19 hit F7 in earlier runs of the same test.
- Kills in the middle of an own frame are left out: that is the known point 12.

### 3. The seven high rules

Each was undone alone, and its test failed for the right reason:

| Undone | Test |
|---|---|
| checkpoint under the own lock | `TestCheckpointHoldsOwnLock` |
| trim of a copy under the own lock | `TestCopyTrimHoldsOwnLock` |
| end of a round waits for trims | `TestRoundEndWaitsForTrims` |
| reserve before the first trim | `TestReserveBeforeTrims` |
| retention needs the promise floor | `TestCatchUpRetentionNeedsPromiseFloor` |
| nothing without permission | `TestCatchUpNeedsPermission` |
| failed reopen keeps the spool | `TestFailedReopenKeepsSpool` |

### 4. Default without the key

The same probe ran on main (`707aadfe`) and on the branch: three daemons with the
admin socket, started, READY, asked and stopped. File names, modes and sizes, log
lines, dialed peers and the replies to `status`, `readiness` and `replication-lag`
are the same. Only the audit logs of two nodes swapped 2 bytes, so not a pattern of
the branch. Random identities, times and ports were masked, so equal file contents
are not shown by this; the frame writers of the default path are unchanged by
reading. The probe did no guest writes.

Two differences by reading, neither on disk: the restart driver's errors for a
foreign name now begin with `normalnode:` instead of `restart driver:`, and an
install calls a list of hooks that is empty without the key.

### 5. The merge

- **Both keys** (`all_origin_snapshot_signer`, `all_origin_retention`) are in the
  struct, the field list, `hasW1Key` and the checks.
- **Peers at every install:** undone, `TestCatchUpPeersFollowAuthority` fails.
- **`departedBehind` in the sorted list:** undone, three tests in `keep_test.go` fail.
- **`CompactAnchors` under the own lock:** undone, `TestAnchorsCompactedUnderOwnLock`
  fails. For a copy it also runs inside `TrimCopy`, so the receiver is excluded.

### What was run

- `go vet` for `internal` and `cmd`: clean.
- Full tests of `normalnode`, `replication`, `retention`, `journal/segment`, `admin`,
  `daemoncli` and `snapshot`: pass.
- The retention tests of `normalnode` with the race detector: pass.
- Not run: the lab, a real disk, the rest of the repository's tests.
