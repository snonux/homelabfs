# REVIEW m65, round 5: the fixes of B3, N1 and N2

- Reviewed: only the diff 5b210cd8..ae7eeb5c of
  `origin/claude/m65-s6b-harness-gaps-lcgy7t`:
  - d2c7a5fb (N2);
  - ae7eeb5c (B3, N1).
- Round 4 is REVIEW-m65-4.md on this branch (`m65-review-4`), now with its
  final runs.
- Report only. `uname -n`: `vm`. No lab hosts were used.

## B3: do Me, Mf and Mj fail now? Yes

I applied each mutant to `blocks.go` at ae7eeb5c and ran the whole
`internal/storage` package:

| mutant | result | fails |
|---|---|---|
| Me (the reset before a Write past the end notes no cut) | killed | `TestRedoRefusesMismatchAboveAGrowthsCut`: Write past the end, Write in a new block (damaged=true) |
| Mf (a Truncate notes `size`, not `min(size, S_i)`) | killed | `TestRedoRefusesMismatchAboveAGrowthsCut`: Truncate up (damaged=true) |
| Mj (`bound` stays at the old file length) | killed | `TestRedoTruncateUpOverTheKilledRunsState`: the two new "applied whole" rows |

Two points about the new tests:
- Each damaged row has an undamaged twin that must open. So the T4 rows
  cannot pass by refusing everything, and a refusal leaves no acceptance
  record.
- Plan part 2 now names both growth branches in row T4, and adds Me, Mf and
  Mj to the mutants that must die.

B3 is resolved.

## N2: does the scan start at the first dropped group, missing none? Yes

- `groupsFrom` now scans prefix `id.Allocation` from `sumKey(id, first)`
  and returns every key it visits.
- The group is a big-endian suffix, so key order is group order, and the
  scan includes its start key.
- `TestGroupsFromStartsAtTheFirstGroup`, with 40 groups and first = 0, 1,
  38 and 40, checks:
  - the count, all − first;
  - that the first group returned is `first`;
  - that the visited index records equal the groups returned.
- Two scan mutants die:
  - starting at `first+1` (one group missed) fails that test and three
    `TestRedoTruncateUpOverTheKilledRunsState` rows;
  - starting at nil with no filter (groups below the cut dropped) fails
    that test and five other tests.

N2 is resolved.

## N1: is the free-committer family counted with a real minimum? Yes

- `TestCrashSeedsFreeCommitter` runs 60 seeds by default. Each is a redo2
  or redo3 case with a free committer: `Free` turns off lockstep and hold
  in `entryCase`.
  - The interval is drawn from 2 to 16 KiB and set for every start of the
    volume, so it does not trip the redo bound, as my own generator first
    did.
  - The script is the wide one: writes up to 9,000 bytes past the end,
    truncates up to 12,000 bytes past the size.
  - The entry is a random apply, or a torn `payload-written`.
  - There are ten redo points, at a random hit.
- Failures other than `errEntry` fail the test.
- At least `seeds/4` seeds must reach their point.
- At ae7eeb5c on tmpfs: **35 of 60 reached, 0 had no fitting entry**,
  against the minimum of 15.
- Nit: with `HFS_CRASH_SEEDS` below 4 the minimum is 0. That is only
  relevant to someone who chooses so few seeds.
- The harness doc now says what lockstep gives up. It also says the family
  is a soak (1 refusal in 600 seeds with the fix reverted), and that the
  named cases stay the proof. That is accurate.

N1 is resolved.

## Random model on the new head

`TestZZRedoModel` (scratch, round 4) on ae7eeb5c: **20,000 of 20,000
seeds pass** (412 s). The seeds cover random Truncates up and down and
Writes inside, at the end and past the end; a killed run with a torn op;
power cuts with any length and garbage at or above the lowest length the
history allows; and a killed pass 1.

## Earlier long runs: finished, none dropped

- Round 4 at 8d873a8e, storagecrash on tmpfs:
  - plain 1: FAIL by the pre-existing harness hang N5 (round 4);
  - plain 2 and 3: ok;
  - `-race`: ok (667 s).
- Before that: the `-race` units (storage, apply, index, journal,
  failpoint, fsservice), both builds, vet and the doc checks: ok.
- Round 5, at ae7eeb5c: storagecrash on tmpfs, plain, once: **ok** (200 s;
  TestCrashCoverage seeds 163 of 200; TestCrashSeedsReuse 8 of 8).
- My scratch runs (generators, mutants) are done. Nothing is left running.

## BLOCKING

None.

## NON-BLOCKING

- N5 from round 4 (the hard-limit SlowCommit hang, a race in `arm()` that
  predates m65) is still open. It is not part of this diff.
- The N1 nit above.

## Verdict

**PASS**
