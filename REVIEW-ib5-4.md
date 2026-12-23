# Review of ib5 slice 2, round 4

Head: `d169a9f2` (own commit; `5585c895` merges main and was not reviewed).
Report only, no code changed. Written early, more is added below.

**Verdict so far: open.** B1 and N2 of round 3 are fixed in my own tables.

## B1 repeated: streams full before they hold a checkpoint of each other

3 nodes, 16 frames per instance, 30 rounds without new work.

| instances | full first | round 3 | now | trims now |
| --- | --- | --- | --- | --- |
| 5, 8, 16 | 1 node | freed | freed | 1 0 0 |
| 5, 8, 16 | 2 nodes | **stuck, 0 trims** | freed | 1 1 0 |
| 5, 8, 16 | 3 nodes | **stuck, 0 trims** | freed | 1 1 1 |
| 5 | two nodes cut off from each other | **stuck** | freed | 1 1 0 |
| 5 | zero checkpoints first, then full | freed | freed | 1 1 1 |

## N1 repeated: restarts of two full nodes while the third is away

| restarts each | 5 instances | 16 instances |
| --- | --- | --- |
| 0 to 8, 10 | freed | freed |
| 12 | nodes 2 and 3 stuck for good, `Spent` and `Full` on both | the same |
| then two more instances | freed | freed |

All three full before any round: 1 to 8 restarts are fine, 12 and 16 are not.
Random walks with restarts, holder changes and both: 0 of 144 drains stuck.
The limit is as in round 3, and is now visible and documented.

## N2 repeated: smallest limits

| frames x instances | round 3 | now |
| --- | --- | --- |
| 7x3, 8x3, 24x2 | stuck | start refused, `ErrLimit` |
| 9x3, 12x3, 25x2, 8x4, 24x3 | trimmed on | trimmed on, 8 trims, 1 or 3 busy nodes |

## Still running

Peer changes, no authority, returning nodes, the older tests, the carried
count, mutants, the full test and race runs.
