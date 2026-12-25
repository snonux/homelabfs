# Review of r15 slice 4d-6, part 4: C1, V1 and the whole look by default (D1, first half)

Part 4 beside [REVIEW-r15-4d5.md](REVIEW-r15-4d5.md) (part 3). Subject:
`r15-one-order-4d6`, 3b947a87..7d9ed378 (325c2515 C1 and V1; 7d9ed378 the look). Tests:
branch `r15-review-4d6-tests` (46e4640d), files `internal/normalnode/review_4d6_test.go`
and `internal/recovery/transition/review_4d6_test.go`. No product code changed. Host: `vm`.

## Verdict

**PASS with conditions.** C1, V1 and D2 are cured. The whole look refuses no chain that
a daemon of main or of an older release can have written, in no cut that I could make.
But as a default it is dear and cannot be stopped where it is called, for a danger that
no daemon can meet today. The smallest safe form is below.

| | What | Due |
|---|---|---|
| K1 | Every start of a healthy node now reads every frame of its journal root, twice (`installAtStart`: `refuseEarlierData`, then `Replication.Install` looks again), where one frame was opened before. A pass is not kept. With the takeover wiring a node that is held by something else (the startup floor, a gate, a promise) reads the whole root again at every try of `InstallAuthority`, which the dial loop calls each second. | Before the merge |
| S1 | A stop does not end the look. `InstallAuthority` and `Replication.Install` look with `context.Background()`, the first under `installMu`. Without the takeover wiring `EndInstalls` waits until the look is over; with it, it gives up after one ask (`ErrOwnWork`) and the process is ended as it is. Only the first look of a start has the start's context. | Before the merge |
| U1 | What the look cannot read it does not know, and it does not say so: with every frame of a phase slot cut to half, or one directory unreadable, a disk with phase slots passes as long as one frame names the authority. | With the key (4d-6, second half) |

**The smallest safe form.** No build without the key can write a phase slot (below), so
today the whole look can only cost. Either the switch of 4d-5 again, off, set by the key
on every node without runs (D1's first half is then due with the key, as it was); or, if
the default stays: one whole look per process and authority, its pass kept as a finding
is kept (the node itself writes no phase slot), and a context that a stop ends.

## Is a healthy chain refused?

- **Who writes a phase slot.** Phase grants (kinds 40 to 53) are made by `origintxn`
  alone, which a daemon reaches only through `fsservice.NewTransactionService` in
  `run_service.go`, behind `RoleConfig.runs`; only tests set it. The control kinds 50
  and 51 are another table of kinds. So no daemon of main or before can have written
  one, and `ErrPhaseSlots` cannot meet a real disk today. Read, not run.
- **Cuts** (`TestLook4d6AHealthyChainWithEveryCut`): the disks of A and of C after an
  ordinary write; each frame cut to half, to one byte, to nothing, removed; every prefix
  trimmed. 40 disks: none is refused by the node's look alone; the one refusal is the
  old look's too. Half a frame is damage, and damage beside a frame of the authority is
  no refusal, as before.
- **A segment removed while it reads** (`...ASegmentRemovedWhileTheLookReads`): each
  frame in turn gone between the listing and the open: the chain passes.
- **Another authority's chain** was read whole and refused before; nothing changes
  there, so no takeover ends differently. With the client path and without runs a
  successor over a node's own data was refused already (6a).

## What it costs

- `TestLook4d6TheLookReadsEveryFrameEachTime`: of 5 frames the old look opened 1, the
  node's look 5, the next look 5 again. One open, one read and one decode per frame;
  one frame in memory at a time.
- I did not time it (no test of mine depends on speed). By the shape: a root of 10 GiB
  is 10 GiB read per look, and each frame is a file of its own, so small frames make
  millions of opens. The start is unready for that long, twice.
- Locks and bounds: the look runs before `Replication.mu` and outside `earlierMu`. It
  runs inside the change of the authority lease (`install`), so no pass runs meanwhile;
  before a first install none does. It runs under `installMu`, which only
  `InstallAuthority` takes. I found no lease or promise that it can outlast at a start;
  a transition's install passes the step's context, and there the disk of another
  authority was read whole before.
- A stop (`TestLook4d6AStopInTheMiddleOfTheLook`): a context that ends between two
  frames ends the look at once, with that error and no finding, and the next look
  passes. The look can be stopped; its callers do not ask it to: S1.

## C1, V1, D2

- `TestLook4d6ThePairInEveryOrder`: six orders of three candidates with each of the
  eight sets that have the property. Two or more: both of the pair have it. One: it is
  B, and A is the first of the others. None: nobody. Every chosen pair verifies.
- `TestLook4d6ARecordedPairReadAgain`: A or B another launch, not ready, without a
  disk; B without the property: no pair. A node that does not answer: an error. A that
  lost the property still verifies, as the text says. Without the option the choice asks
  two candidates with a third one down, and the verification none.

## What changes by default

The node's look alone: K1 and S1, for every node with the client path and without runs.
The offline installer's look is the old one. Nothing else.

## Not checked

The author's runs; whole packages; time on a real disk; whether a node without runs
refuses a phase fragment that a partner with runs sends it after the install (the look
sees only the moment of the install); what ends a start that takes minutes.

## Runs

My seven tests once without `-race`: pass; none has a goroutine. golangci-lint 2.15.0,
strict, on both packages: 0 issues. `gofmt`, `go vet`: clean.
