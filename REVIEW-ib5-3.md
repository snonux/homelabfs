# Durability review: ib5 slice 2 and qb5

Reviewed: `origin/ib5-slice2`, head d5b273ab. Report only; no code was changed.

**Draft: the review is still running. No verdict yet.**

## First finding: repeated restarts of full nodes stop them for good

The no-deadlock argument assumes at most one restart of a full node between two
trims. I broke that with the branch's own three-node model (real receivers, pins
and trims). One node is away, so nobody can trim. The other two are full, and
each restarts k times. Then the third node comes back.

| Restarts of each | After 60 rounds with everybody back |
|---|---|
| 0 to 8, and 10 | all three have room again |
| 12 | both nodes stay full, also after 200 more rounds without a trim |

The cause: every restart writes one checkpoint per foreign stream again, and
`ReserveRelease` starts the count of used checkpoint room at zero in every
lifetime. So the room of 16 release frames is used up too, except the last place.
Then each full node waits for a checkpoint that the other can no longer write.

No frame is lost. Two more instances and a restart freed both nodes in the model.

The document says that this case "is not proven" and that such a node "spends its
room on re-assertions". It does not say that the streams then stay full for good,
or what the way out is.
