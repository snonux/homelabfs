# Durability review: ib5 slice 2 and qb5

Reviewed: `origin/ib5-slice2`, head d5b273ab (own commits 0636f7f2, 7a6956bb,
fa012c70, 04a6f41d, 6ddf7cb0, d5b273ab). Report only; no code was changed.

**Verdict: BLOCKED**, by B1 alone. I found no way to lose, reorder or hide an
acknowledged frame, and none to free something that a replica still needs.

## B1 (blocking): streams that fill before their first checkpoint stop for good

The first checkpoint of a foreign stream counts as new work, and room is held
back only for foreign streams that already have one (`checkpointRoom`,
`takesCheckpoint` in `origin_source_ckroom.go`). If two own streams are full and
neither has a checkpoint of the other, each trim waits for a checkpoint that the
other stream refuses. Nothing can break the circle.

This needs no restart and no change of the lease holder's checkpoint, so it lies
inside the assumptions of "Why no set of full streams blocks itself". I ran it on
the branch's own model (`fullModel`: real receivers, pins and trims). The only
change is that the streams fill before the first round. Every full-stream test of
the branch runs a round first.

| Case | 5, 8 and 16 instances |
|---|---|
| one node fills first | frees itself |
| two nodes fill first | both stay full, 0 trims in 30 rounds with everybody back |
| three nodes fill first | all three stay full, 0 trims |
| two nodes cut off from each other since their streams began, both in contact with the third (5 instances only) | both stay full, 0 trims |
| zero checkpoints exchanged before filling (5 instances only) | all are freed |

A restart of all nodes does not help. Two more instances do. `Reserve` shows
`Full`, `Checkpoints: 0` and `NoCheckpoints: false` when no peer is known yet, so
it does not name the cause. The document does not mention the case.

**Fix I tried:** hold the room from the start for every other origin of the
volume that is in S, and let its first checkpoint use it. In a trial overlay with
two peers fixed in the code, every case above was freed and the branch's
`TestFullStream*` still passed. The real fix has to get the peers from the
caller. Please add a test that fills the streams before the first round.

## Not blocking

**N1. Repeated restarts of full nodes stop them for good, and the document does
not say so.** This is the stated assumption, broken. One node is away, so nobody
can trim. The other two are full and restart k times each. Then the third comes
back.

| Restarts of each | After 60 rounds with everybody back |
|---|---|
| 0 to 8, and 10 | all three have room again |
| 12 | both nodes stay full, also after 200 more rounds without a trim |

- The result is the same with 5 and with 16 instances: more instances do not
  raise the number of restarts that a full node survives.
- With all three present and full, 8 restarts of each before any round were
  harmless and 12 were not.
- The cause: every restart writes one checkpoint per foreign stream again, and
  `ReserveRelease` starts the count of used room at zero in every lifetime.
- Two more instances and a restart freed both nodes.
- Breaking the rest of the assumption did no harm: 36 random walks (144 drains)
  with unlimited restarts, a holder's checkpoint that changes at any time, or
  both, always got room back.

The text says "Beyond that it is not proven" and that such a node "spends its
room on re-assertions". It should say that the streams then stay full for good,
how an operator sees it, and that a higher instance bound is the way out.

**N2. The start accepts small limits with which a stream is never trimmed.** If
the held-back room fills whole instances exactly, the open instance ends full,
nothing is sealed, and new work is refused. With three nodes and real receivers:

| Frames x instances | One busy node | `Reserve` |
|---|---|---|
| 8 x 3, 24 x 2 | full for good, 0 trims | `TooSmall`, not `NoCheckpoints` |
| 7 x 3 | full for good, 0 trims | `NoCheckpoints` |
| 9 x 3, 12 x 3, 25 x 2, 8 x 4, 24 x 3 | trimmed on and on | |

The comment at `checkpointRoom` promises that new work can seal an instance
first. `holdsCheckpoints` should count one more frame. The document should say
that `NoCheckpoints` can mean "never trimmed", not only "none is held back". The
default limits (4096 frames) are far away from this.

## The questions

- **Resync cleanup: safe.** A stage goes only when its serial is lower than the
  installed one and the root pointer is synced. It holds the same lock as
  staging and install. The branch's tests fail or crash it at every step, and
  cover equal serials and a pointer that is visible but not durable.
- **Anchor compaction: safe.** It runs only below a RELEASE anchor with no lower
  run and no remnant. Unsynced unlinks still count against the bound. `Reopen`
  may reset that count, because opening always syncs the stream directory.
- **Quiet origin: safe.** The new checkpoint makes the same or a higher claim
  about frames already synced, and it is synced before the pin moves.
- **Departed origin: safe.** It is written again only after the whole copy was
  verified in this lifetime. A shorter, damaged or missing copy keeps the old
  checkpoint and the pin, and `Status` reports it.
- **Room rule: does not hold its promise** in B1, N1 and N2. Everything else I
  tried held.

## My model, extended

It now has checkpoints of two foreign streams that pin the own stream, the
recipient role (M = B), and a bound of 3 anchors with compaction. In 2100
streams, every frame that finishes an open slot was taken, every checkpoint
within the promised room was taken, no pinned checkpoint was freed, and new work
was accepted again after each drain. Only the first acceptance of a recipient can
be refused, as documented. The exact limits of N2 are left out of this run.
Without compaction the same model stops at the anchor bound, so it does see it.

## Round 2 findings

| Finding | State |
|---|---|
| N1 torn stream reported as full | closed: `Admits` returns the gate or source error first, and `Machine` stops with it |
| N2 barrier sent without room | closed: refused before A hears of it |
| N4 limits that can never be trimmed | closed for the release room (one frame, below 2 KiB); N2 above is the same problem for the checkpoint room |
| N6 surviving mutants | closed: 3 killed by running them; the stale `Reserve` in the observation by reading its new test |
| N3, N5 | still open, and stated in "Not done" 6 and 7 |

## Mutants

35 ran, by overlay. 34 were killed (one of them, "a new launch is not awaited",
only by `TestFullStreamModel`). One survives and is harmless: a gated departed
copy in the write list, because `Flush` checks `gated` again itself.

## Default path

Unchanged. Without `ReserveRelease` nothing is written again, no room is held
back and the budget is as before. The documented exceptions apply at the hard
bound: the barrier's question for room, and the torn source's own error.

## Checks

- Builds for Linux and FreeBSD, gofmt, the four documentation checks: clean.
- `go vet`: clean for the changed packages.
- `golangci-lint`: 0 issues for segment, origin, sequencer and receiver. For
  retention and normalnode I linted without tests, because my probe files were
  there; the only report was a helper used by tests only, not from this slice.
- `-race`: segment, retention, normalnode, origin, sequencer, receiver, delivery
  passed.
- Plain tests: all of `internal/replication` and `internal/recovery` passed.

## Not checked

- The slow importers outside those trees (controlledruntime, fsservice,
  viewcontrol, storagecrash, sim) were not run in this round.
- No lab run. More than three nodes were not modelled.
- `RetireResync` has no caller yet, so its use after a start is not tested in
  the daemon.

BLOCKED
