# Probes of the ib5 slice 2 reviews (rounds 3 to 5)

**Not for merge.** For task hc5. The branch is `39e65f34` plus these files, and
the probes compile against that commit. The results are in `REVIEW-ib5-5.md` on
branch `ib5-review-5`.

Most probes **log** what they find and pass whatever the result. So run them with
`-v` and read the lines with `stuck [...]`: the numbers are the nodes that still
refuse new work. An empty list is good. To make one a regression test, turn that
line into a failure.

They use the fixture of `internal/normalnode/retention_full_test.go`
(`fullModel`), so a change there can break them.

## How to run

One finding:

    go test ./internal/normalnode -run TestR5Ordinary -v -count=1 -timeout 280s

The author's tests without the probes:

    go test ./internal/normalnode -skip "TestR3|TestR4|TestR5" -count=1

## Which one shows what

In `internal/normalnode`:

| Test | File | Shows |
| --- | --- | --- |
| `TestR5Ordinary` | `zz_r5b_test.go` | N9: one peer restarts until new work stops; the flags, the pins per instance, and two kinds of restart after it. About 1 minute |
| `TestR5Scaling` | `zz_r5c_test.go` | N9, cause 2: two standing nodes block each other below the capacity. **Too slow as a whole** (over 10 minutes): run one case, such as `-run "TestR5Scaling/8x16,work1$"` |
| `TestR5FreshJournalTooManyCopies` | `zz_r5d_test.go` | N10: no first frame in a new journal, and what it does to a busy node |
| `TestR5LoopOfAllWayOut` | `zz_r5b_test.go` | N11: how many of three looping nodes must restart |
| `TestR5CrashLoop`, `TestR5WayOutNewJournal` | `zz_r5_test.go` | the unseen journals of one, two and three nodes |
| `TestR5RestartsInOneEpoch`, `TestR5Capacity` | `zz_r5_test.go` | when new work stops, and the capacity that the code allows |
| `TestR5Random` | `zz_r5_test.go` | random walks with new journals near the limits. Over 2 minutes |
| `TestR4EarlierJournals`, `TestR4FreshOwnStream`, `TestR4JournalsWhileRunning` | `zz_r4_test.go`, `zz_r4c_test.go`, `zz_r4b_test.go` | B2 |
| `TestR4Join`, `TestR4Leave`, `TestR4RandomPeers` | `zz_r4b_test.go` | changes of S with five nodes |
| `TestR4NodeSmallLimits`, `TestR4PromiseBeforeInstall` | `zz_r4d_test.go` | N8, N7 |
| `TestR3b...` | `zz_r3b_test.go` | B1 |
| `TestR3cExactRoom` | `zz_r3c_test.go` | the smallest limits (N2) |
| `TestR3Restarts...`, `TestR3Random` | `zz_r3_test.go` | N1, restarts of full nodes |

In other packages:

| Test | File | Shows |
| --- | --- | --- |
| `TestR5PreInstallKeepsOwed`, `TestR5PreInstallCount` | `internal/journal/segment/zz_r5_test.go` | N7; the first one fails if owed room is taken |
| `TestR3...` | `internal/retention/zz_r3_test.go` | the slot model with checkpoints and changing peers; it fails on an error. About 3 minutes with the package |

## The trial fix for N9, cause 1

It is not on this branch. It counts the streams that only have spare room
(`foreignStream.spare`) and adds that number to the rooms in `closed` and in
`Reserve` (`NoCheckpoints`), and to `Earlier`. New work then stopped at the
capacity, and by name, with 33x2, 17x3 and 128x3. Cause 2 has no trial fix.
