# Durability review: ib5 slice 2 and qb5

Reviewed: `origin/ib5-slice2`, head d5b273ab. Report only; no code was changed.

**Draft: the review is still running. B1 blocks as things stand.**

## B1 (blocking): streams that fill before their first checkpoint stop for good

The first checkpoint of a foreign stream counts as new work, and room is held
back only for foreign streams that already have one. If two own streams are full
and neither has a checkpoint of the other, each trim waits for a checkpoint that
the other stream refuses. Nothing can break the circle.

This needs no restart and no change of the lease holder's checkpoint, so it lies
inside the assumptions of "Why no set of full streams blocks itself". I ran it on
the branch's own model (`fullModel`: real receivers, pins and trims). The only
change is that the streams fill before the first round. Every test of the branch
runs a round first.

| Case | 5, 8 and 16 instances |
|---|---|
| one node fills first | frees itself |
| two nodes fill first | both stay full, 0 trims in 30 rounds with everybody back |
| three nodes fill first | all three stay full, 0 trims |
| two nodes cut off from each other since their streams began, both in contact with the third (5 instances only) | both stay full, 0 trims |
| zero checkpoints exchanged before filling (5 instances only) | all are freed |

A restart of all nodes does not help. Two more instances do. `Reserve` shows
`Full` with `Checkpoints: 0` and `NoCheckpoints: false`, so it does not name the
cause. The document does not mention the case.

Possible fix: hold the room from the start for every other origin of the volume
that is in S, not only for those with a retained checkpoint. Add a test that
fills the streams before the first round.

## N1: repeated restarts of full nodes stop them for good

The argument assumes at most one restart of a full node between two trims. One
node is away, so nobody can trim. The other two are full and restart k times
each. Then the third comes back.

| Restarts of each | After 60 rounds with everybody back |
|---|---|
| 0 to 8, and 10 | all three have room again |
| 12 | both nodes stay full, also after 200 more rounds without a trim |

The cause: every restart writes one checkpoint per foreign stream again, and
`ReserveRelease` starts the count of used room at zero in every lifetime. No
frame is lost. Two more instances and a restart freed both nodes.

The document says that this "is not proven" and that such a node "spends its room
on re-assertions". It does not say that the streams then stay full for good, or
what the way out is.
