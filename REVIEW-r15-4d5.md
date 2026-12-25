# Review of r15 slice 4d-5, part 3: the choice of B, the refusal of phase slots, authority-replace

Beside [REVIEW-r15-4d4g-3.md](REVIEW-r15-4d4g-3.md), whose summary lists what is open of
4d-4g. Subject: `r15-one-order-4d5`, 29a892bf..59429581 (714c4098 the choice of B;
70c25e71 the refusal; 59429581 the operator's command). Tests: branch
`r15-review-4d5-tests` (802639f2), files `internal/normalnode/review_4d5_test.go` and
`internal/recovery/transition/review_4d5_test.go`. No product code changed. Host: `vm`.
Part 4, slice 4d-6 (C1, V1, D2 cured; D1's first half): [REVIEW-r15-4d6.md](REVIEW-r15-4d6.md).

## Verdict

**PASS with conditions.** Nothing here can lose or reorder a write: the three steps are a
choice that nothing runs, a look that only refuses, and a command that is switched off
and changes one file. Each has gaps that matter the day its switch goes on.

| | What | Due |
|---|---|---|
| D2 | **A change by default.** `choosePair` no longer ends at the second eligible launch: it asks every candidate, also without `OneOrder`. A third candidate that does not answer now fails the choice (`Status` error) where before the first two were chosen. Nothing in a daemon calls `NewMaterialize`, so no daemon meets it. | Before the merge: ask on only with the option |
| C1 | A pair that cannot order. A is the first eligible launch whatever it says. With a first launch without the property and two with it, the pair is A without, B with, where the two others could order; under such an A runs stay off, and over a chain with phase slots an A without the key must refuse that chain (step 2). | Before a daemon sets `MaterializeConfig.OneOrder` (4d-6) |
| V1 | With the option a recorded pair verifies although B is no longer ready, and although another launch answers for A's node. Only B's launch and property are read again. | As C1 |
| D1 | By default a disk with phase slots is taken in silence whenever it has a frame of the authority that is asked for: A's disk under the old authority and under the successor, and B's disk with a copy of A's journal under the old one. `phaseLook` cures it only in a build that has it and sets it; a build before the key cannot have it. So the key needs `phaseLook` on in every build that can meet such a disk, and something that a build before it already refuses. | With the key (4d-6); the text names the first half |
| R1 | The file's rule takes more than "the same closure with another B": a replica less in the volume, another generation or configuration of the volume, a fence less or another lineage, another recovery generation, another A on a third node, A and B changing places, an epoch far ahead. | Before `authorityReplaceOn` is set outside tests |
| R2 | A power cut between the two renames leaves the old file and the kept copy. The file loads as the old authority, which is right; the same command again says "... is there already (<nil>)" and does nothing until the operator removes the copy by hand, which nothing tells them. A copy with the same bytes could be taken. | As R1 |
| R3 | Two operators at once: the command has no lock, and it does not look whether a daemon runs. In 5 of 50 rounds both were told that their successor is installed; the file held one. The second replaced a file that was no longer the one whose hash it named. The install at the next start still decides from the disks. | As R1 |

## The choice of B

- Chosen right in what the author's tests ask; mine add C1 and V1
  (`TestLook4d5APairWhoseADoesNotBuildTheOneOrder`,
  `TestLook4d5ARecordedPairAndTheLaunchesThatAnswer`). A B whose node does not answer,
  whose launch is another one, or that lost the property does not verify.
- Without the option the verification asks no node (`...WithoutTheOptionNothingIsAsked`),
  as before. The choice does not: D2 (`...TheDefaultChoiceAndACandidateThatIsDown`).
- `BuildsOneOrder` is true exactly with `RoleConfig.runs`, which no daemon sets, and
  nothing carries it to a transition.

## The refusal of phase slots

`TestLook4d5ThePhaseLookInEachOrder`, real disks after one transaction, A's journal copied
to B's disk, then a takeover and more work. With the whole look every disk with a phase
slot is refused by name: a journal and a copy, under the old authority and under the
successor. It also refuses the successor for the old chain's slots that still lie on
the disk; the look cannot tell a base from an old journal, which is the safe side.
Without it: D1. Over another authority's chain alone the default refuses as before and
now names the slots; that refusal is then also `fsapi.Unsupported`.

Read: a frame of the own chain that does not decode is no phase slot to the look. The
whole look reads every frame at each install; it is off.

## authority-replace

- Refused, as asked: another cluster or registry, an earlier or the same epoch, a node
  less admitted, a volume more, another manifest version than the next, an earlier
  registry revision, the B of before (`TestLook4d5ASuccessorThatNamesLess`). Taken: R1.
- Torn by a power cut: the file is replaced by one rename of a synced file, so it is the
  old or the new one whole, never a part. Both renames are in one directory that is
  synced once at the end; a file system that kept the second and lost the first would
  leave the successor without the kept copy. I could not cut the power on real files;
  `TestLook4d5AReplacementThatWasCut` makes the state between the renames: R2.
- Two operators: `TestLook4d5TwoOperatorsAtOnce`, 50 rounds, 200 times with `-race` in
  four loops side by side: PASS. Always: the file loads and is one of the two
  successors, the kept copy is the old authority. R3.
- The command is refused while `authorityReplaceOn` is false, before it reads an argument.

## What changes by default

- D2, in a library that no daemon calls.
- A refusal over another authority's chain that holds phase slots says so and is
  `Unsupported` too. No daemon can write such a slot.
- `authority-replace` is a new word of the command line that answers "switched off".
- Nothing else: `phaseLook`, `OneOrder` and `authorityReplaceOn` are off, and
  `checkEarlierData` is the old look.

## Not checked

The author's runs; whole packages; `internal/daemoncli` beyond reading; the summary of
part 6. shellcheck: no script changed.

## Runs

My nine tests once without `-race`: pass. golangci-lint 2.15.0, strict, on
`internal/normalnode` and `internal/recovery/transition`: 0 issues. `gofmt`, `go vet`:
clean. The only goroutines are the two operators; its assertions hold in every order.
