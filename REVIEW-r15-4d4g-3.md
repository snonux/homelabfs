# Review of r15 slice 4d-4g, parts 2h to 2j

> **Summary (not normative; the text below decides).** Continued from
> [REVIEW-r15-4d4g-2.md](REVIEW-r15-4d4g-2.md). Read it for the verdict on slices 3b and 3c.
> Sections: 2h (bb51bb23, slice 3b and K2: PASS with Z1, K3), 2i (2e942160, slice 3c, the
> pin: PASS with P4, P5), 2j (649a1120: PASS with N1, W1, T2).
> **Open at the end of 2j:** P4 (nothing ends a pin on a B that is not A; settled as
> text, a condition of the key), N1 (a launch with an empty copy pins nothing later),
> W1 (`PartnerWait` and the looks), all before a daemon sets runs; T2 (text). P5 is
> cured (2j). Z1, K3 and P3 are met (2i).

# Part 2h: slice 3b, what a successor shows over own writes; K2 (bb51bb23)

Subject: `r15-one-order-4d4g3b`, 2101cdd7..bb51bb23 (slice 3b cb54e2e5; K2 77507ac2; X2c's
text c39a1dae; Y1 and Y2 bb51bb23). Tests: branch `r15-review-4d4g3b-tests` (24da83a2, from
bb51bb23), file `internal/normalnode/review_4d4g3b_test.go`. No product code changed. Host:
`vm`.

## Verdict

**PASS with conditions.** In no history that I made was an answered own write lost or
shown twice, and none that was refused or never granted was shown. **K2, Y1 and Y2 are
cured; X2c is met by the text.**

| | What | Due |
|---|---|---|
| Z1 | The refusal of an own write behind an open transaction is still shown by no test, and neither is the order of `Recovered.Effects` in a test of its own package: no test in `internal/origintxn` names `OwnWrites` or `Effects`. I could not make the history (below). A test in `internal/origintxn` over evidence built by hand is the place: an own slot behind the claim of an open transaction, and own slots before, between and behind results under two authorities. | Before a daemon sets `OwnWrites`; at the latest with slice 3c |
| K3 | The sweep that the stop of a right starts drops its error (`_ = c.checkHolder(...)`, "its error is the next look's too"). At an A without the client path there is no next look, so there nobody hears it. Log it, or keep it for `RestartWait`. | Before a daemon makes a write of A's own |

P3 stays open with its due time.

## (1) The place of an own write among the transactions

Read: `place` is (number of predecessors folded so far, serial); a transaction stands at
its result's slot, an own write at its own; the sort is stable and both lists come in
order. An own slot between a claim and its result does not exist while a run holds the
Machine, and an own slot that is open holds it against a claim, so one place per effect
is enough. `Effects` is the only reader for the images; `Visible` has no other caller in
product code.

Attacked over A's real end (`TestLook3bOwnWritesBetweenTransactions`): rename, own write,
rename, own write, A's power cut at each of 110 syncs from the first own write on, alone
and with B. Each successor begins, gives the answered renames their answers again, does
the rest of the script behind the own writes, shows each answered own write and none that
was denied, withdrawn or without a grant.

## (2) `replayOwn`, a retry, and a cut in the middle

- A cut in the middle of the redo (`TestLook3bASecondTakeoverInTheMiddleOfTheStart`): two
  answered own writes around a rename, then the successor's own power goes at each of the
  30 syncs of its start, alone and with B. The next successor shows both, and the script
  goes on behind them. The images are built in RAM from the first baseline each time, so
  there is no half redo on a disk to meet; a redo done twice would not fit and would
  refuse the install, which never happened.
- A retry (`TestLook3bARetryOfAWriteThatWasNeverAnswered`): at each of 10 syncs of one own
  write, with A and B dark. Where the successor shows the write, the same request under
  the same operation gets no second grant, whether its client had an answer or not.
  Behind 4 of the 10 cuts the successor shows a write whose client had no answer: each had
  a grant and a durable COMMIT, which part 9, item 2 counts. That client's retry hears a
  repeat and not the first reply; the text says so as the default taken.
- The position: under a successor an own write's redo is projected over the rebuilt image,
  and the next recovery applies it at "the next slot" again. My third test and the
  author's two-authority test do that and the redo fits. I did not hold the successor's
  images bit by bit against A's last view.

## (3) The rule that is gone

`RecoverTransactions` has one caller, `recoverRuns`, and `origintxn.Recover` one, in
`RecoverTransactions`. Every history that 3a refused with `OwnWritesRead` now goes into
`Effects`: a COMMIT is applied, a DECLINE is nothing. The refusals before it (`granted`,
`covered`, `ErrOwnUndecided`, the contradiction) are unchanged and still come first, by
their names; my 3a tests pass with the changed helpers. With the switch off nothing is
read differently: `Effects` is then `Visible` in its old order, since results stand in
the order of their slots.

## (4) An own write behind an open transaction

Not made, in three ways:

- By nodes (`TestLook3bAnOwnWriteBehindATransactionThatIsOpen`): A's power goes at each of
  91 syncs of a rename, alone and with B; the successor begins, and an own write is asked
  for before anybody asks for the rename again; then the power goes once more. The next
  recovery went on 182 times of 182 and was never refused: the successor has ended the
  open transaction before it takes a write.
- By reading: under one authority the Machine's slot keeps an own grant and a claim apart.
- By changed evidence (`...ByChangedEvidence`): with the rename's last result taken out
  of every journal, copy and ledger, the recovery is refused, but by an older rule
  ("recovery evidence is missing: grant 96 is on the sealed disk of the sequencer and not
  in the ledger"). So a hole is not read as clean; the new rule itself is not reached.

Hence Z1. The rule is the safe side, and I found no way past it.

## (5) Y1, Y2 and the changed helpers

- Y1: met. `run_own_evidence_test.go` calls `origintxn.Recover` directly over a real own
  write's frames with one changed: a DECLINE in A's journal against B's COMMIT and a
  result of another authority are both `ErrContradiction`; own writes under two
  authorities are read in order, twice the same, and the next successor shows both. "A
  certificate of another authority" is tested as a result that names another authority's
  slot; a forged certificate of B is still mine from 2g (`...BsSealChanged`).
- Y2: met by `TestTheRecoveryReadsTwoOwnWritesAtEachPowerCut`, read, not run.
- `lookOwn` now returns the history's own writes, "began" is "none was read", and a
  refusal comes back by its own error: that is what my tests ask, except that they no
  longer show that no successor begins over an own write, which is the rule that went.
  `lookSay` prints the redo by value, so two recoveries are compared with it. Both right.

## K2 and X2c

- `TestLook4d4g3K1TheSweepNeedsTheClientPath` now logs "K2 is cured".
- `TestLook3bK2TheStopsWithoutALook`: at an A with runs and without the client path, and
  with no look by the test, the sequencer's right alone, the origin's alone, both in each
  order and at once, at each of 8 cuts of an own write. No client waits on, none is told
  a result that the view does not keep, and A names an own slot exactly when one is open.
  "At once" 200 times with `-race`, four loops side by side: PASS.
- Read: `sweep` is set where `closureRuns` is made, the only place; `watchRights` returns
  early without rights, so nothing runs with the default configuration. The sweep is the
  watcher's own goroutine and takes the stream lock behind `gate.Close()`. It uses
  `time.Now` and an hour: on a closure whose `sequence` still goes it is one ordinary
  look, and with a client whose clock is not `time.Now` (tests) `hold.since` then mixes
  two clocks. No effect found.
- X2c: the text now says whose `Limits`: the node that is B, as it started. Met.

## Not checked

- The author's runs; whole packages and the quick set (not asked for this look).
- The successor's images bit by bit against A's view; more than one volume in
  `replayOwn`; `fsapi.NoSpace` at the last sequence; `Recovered.Volatile` with own writes.

## Runs

My seven tests once without `-race`: pass (the five first in 95 s). golangci-lint 2.16.0,
strict, on `internal/normalnode`: 0 issues. `gofmt`, `go vet`: clean.

# Part 2i: slice 3c, B's pin with its two ends and its bound (2e942160)

Subject: `r15-one-order-4d4g3c` at 2e942160, the commits since bb51bb23 without the merges
of main: 9af168bd (a released own write is read from B's disk), fdf0c2bc (the pin in the
trim), 97d7487e (K3), 25cdf098 (Z1), 52315ca0 (part 8, item 6), 4ccd07bc
(`receiver.Config.Pinned`), 2e942160 (the ends and the bound). Tests: branch
`r15-review-4d4g3c-tests` (652d491e, from 2e942160), file
`internal/normalnode/review_4d4g3c_test.go`. No product code changed. Host: `vm`.

## Verdict

**PASS with conditions.** The pin never lets go too early in what I made, and it changes
no order. But on a B that is not A it has no end at all, so with runs its bound is a
wall that every such B reaches. **Z1, K3 and P3 are met.**

**With the default configuration nothing changes.** Every new path asks `runs` first,
which no daemon sets: `partnerPins` and `pinsCopy` return before they read a disk,
`r.pinned` is only written by `notePin` behind `pinsCopy`, so `pinFull` and
`releaseOwn` see nil, and `sweepWait` needs `c.runs`. The cost without runs is one
mutex per copy and step in `lookPin`, and a nil check in the receiver.

| | What | Due |
|---|---|---|
| P4 | Nothing ends a pin on a B that is not A. Both ends are read from the checkpoint of the closure on B's own disk, and only the sequencer writes one, on its own disk (`checkpointer.beside` is idle unless `a.Sequencer == local`; `TestClientCheckpointPublishes`: "B and C never touch theirs"). So the first end never comes, and the second only on a node that is A under the successor. With runs, B's pin grows from its first release to `PartnerPin`, then B takes no frame of A's stream and releases nothing, for good, until a takeover makes B the sequencer. The tests of the ends inject the cut (`runsConfig.cuts`); none has a checkpoint that a node wrote. Either something brings A's checkpoint to B's disk, or the text says that the pin under an authority ends with that authority only and what the operator does at PIN_FULL. | Before a daemon sets runs |
| P5 | Another launch of B's node that takes the old authority again pins nothing of A's stream: `partnerPins` compares the launch with `a.OwnerPartner`, and the install of the old authority there succeeds. Part 9, item 4 says that a launch that does not know what was released keeps the whole copy. Today that copy decides nothing without B's RAM, so I found no loss; text and code differ. I did not check whether that launch runs a trim. | Before a daemon sets runs |

## Were the conditions of 2h met

- **Z1: met.** `own_order_test.go` in `internal/origintxn` builds by hand what the
  recovery holds and asks `Effects` and `close`: the order over two authorities with
  own slots before, between and behind results, and the refusal by its exact words,
  also for a DECLINE and for an own slot under a later authority. It does not test that
  the reading sets the places; my node tests of 2h do that.
- **K3: met.** The sweep's error is kept and `RestartWait` tells it behind the named
  waits. Note: only a good sweep clears it, and a sweep runs only at a stop of a right;
  a good look by the clock does not. And it says "the stopped A" also when the sweep ran
  for another right and failed as an ordinary look. Both are a wrong name at most.
- **P3: met** by the built rule, with P4 and P5.
- **Item 6 of part 8:** the text now says what the code does since K2: behind a stop of
  the sequencer alone the origin's choice goes out only if B's acceptance is quicker
  than the sweep. My tests of the stops in each order and at once (2f, 2h) pass on
  2e942160; in both cases no client waits and none is told what the view does not keep.

## Can a pin go too early

- **A partner that is lost and comes back** (`TestLook3cTheLaunchesOfBAndThePin`, real
  disks): B under the write's authority pins from the grant. A B that lives on keeps
  that pin until the successor is installed, and then keeps the whole copy of the old
  stream, as C does. A B that came back as another launch has no authority and pins
  nothing; under the successor it keeps the whole copy. Between the two it can take
  the old authority, and then pins nothing: P5.
- **A new authority in between:** every node with runs keeps the whole copy of an
  earlier stream until its own disk has a checkpoint with frames under the installed
  authority. Only the new A ever has one. A stale checkpoint of an earlier authority
  on that disk has no stream under the installed one, so it frees nothing.
- **A crash between the two ends:** the ends are read, never written, and the receipts
  with their spans are RAM. A crash of B is the other launch above.
- **The latch:** a copy that was empty when a launch without roles first looked is free
  at once; nothing of it was released. Roles that come later in the same launch
  released nothing before. A released slot's span is dropped only with its receipt.
- **Late answers:** `pinFull` and `notePin` share two atomics; a frame refused between
  two looks makes the next look full, never the reverse.

## Can a pin stay for ever

Yes: P4. `TestLook3cAFullPinEndsWithNothingThatBDoes`, real disks and a real catch-up: B's
disk has no cut, the pin says "it covers frame 0", and after 5 new frames of A and 50
steps B's copy of A still stands at frame 134 at PIN_FULL while C's is at 142.

## What PIN_FULL does to a writer, and to the others

- The others are not held up: at B's full pin C takes A's frames and B takes C's (same
  test). The pin is asked for A's stream alone.
- A's delivery does not converge while B's copy stands, so A's journal keeps what B owes.
- A writer of A's own (`TestLook3cAWriterAtAFullPin`): 40 writes one behind the other are
  all answered and shown; B's release says PIN_FULL each time and its ordinary role
  holds all 40 in RAM. With room the release goes on and the next write is answered.
  Read, not shown: when the role's room is used up B refuses the next acceptance, A's
  own slot stays open and holds the Machine, so then every writer behind it waits.
  With P4 that is where each B with runs ends.

## Is the order of one takeover still one order

Yes. The pin acts in the trim and before a new frame of the copy: the frame is
`Blocked` and stays owed, behind the checks for a repeat, a hole and a conflict, and
the copy is not capped. Nothing is dropped or reordered. A copy of B that is shorter
than A's journal is an old case, and 9af168bd takes from B's disk only the fragment
that a choice in B's seal names by its hash and that grant's results.

## Not checked

- The author's runs (200 repeats, the packages that use the changed ones, normalnode
  whole). The commits that came with main. The bound with real bytes up to 64 MiB and
  the role's room. Whether another launch of B trims under the old authority (P5).
  `run_recovery_partner_disk.go` beyond reading. shellcheck: no script changed by me.

## Runs

My three tests once without `-race`, with my tests of the stops of 2f and 2h: pass.
golangci-lint 2.15.0, strict, on `internal/normalnode`: 0 issues. `gofmt`, `go vet`: clean.
None starts a goroutine of its own; the trim world waits with its own `until`.

# Part 2j: P5, P4 as text, the full pin's end and A's wait for its partner (649a1120)

Subject: `r15-one-order-4d4g3c-p4`, 652d491e..649a1120 (fbcd0434 P5; bbeb670d P4 as text
and the full pin's end; 649a1120 `PartnerWait`). Tests: branch
`r15-review-4d4g3c-p4-tests` (22a48dfb), file
`internal/normalnode/review_4d4g3c_p4_test.go`. No product code changed. Host: `vm`.

## Verdict

**PASS with conditions.** **P5 is cured.** **P4 is settled as text**, and I take it so:
the text says who writes a checkpoint, that nothing carries it to B, where the pin then
ends, and it makes the transfer a condition of the key (part 6, item 8, 4d-6) and of
`RoleConfig.runs`. P4 stays open under that name until the transfer exists.

**By default one thing runs that did not:** `checkHolder` now notes at each look since
when the open slot is seen (`noteSeen`: one atomic store), on every node with the client
path, also without runs. Nothing reads it without runs: `PartnerWait` returns nil first,
and no daemon calls it. No byte, order or answer changes.

| | What | Due |
|---|---|---|
| N1 | A launch of B's node that finds its copy of A's stream empty at its first look (a lost disk) notes the end 0 and from then on pins nothing of what it copies, under the old authority and under the successor. The rule's reason, "what a launch before released is below it", does not hold for a disk that is filled again. That launch runs no trim today. | With the task that lets such a launch take a round; before a daemon sets runs |
| W1 | `PartnerWait` speaks only from looks at the holder. An A without the client path has none but the sweep at a stop, so there it names nothing however long the writer hangs (N2). At a stopped A no look goes through, so it keeps saying that a B with room ends the wait, beside `RestartWait`, which says that only a restart does (N3). It compares with the constant `slotHolderWait`, not with `ClientOptions.HolderWait`, and nothing in a daemon shows it. | With the key that sets runs, when the status goes to the admin socket |
| T2 | Part 9, item 4 says that behind A's release "B's copy is then the only journal" with the frames. C copies A's stream too and has them until its own trim, which no pin holds. "May be the only one" is right. | With the next change of that text |

## P5, with each other launch of B's node

`TestLook3cP5TheOtherLaunchesOfBsNode`, real disks: an own write is answered and released,
A and B lose their power. The new launch of B's node without an authority pins nothing;
under the old authority it has no roles of B, looks at the pin (`pinsCopy`) and keeps
the whole copy up to the end of its first look, also when the copy grows or is asked
with a shorter end; under the successor it keeps the whole copy of the old stream. C
pins nothing of A's stream. `TestLook3cTheLaunchesOfBAndThePin` of 2i no longer logs
its finding. With a copy that was empty at the first look: N1.

Read: the new `|| local != a.OwnerPartner` keeps a launch that the authority does not
name away from the receipts even if it had roles, which `joinOrder` does not give it.

## Is the text of P4 right, and can B drop its copy another way

- Right: only the sequencer writes the closure's checkpoint, on its own disk; a release
  of A names a digest and carries no bytes; `receiver.AdvanceResync` has no caller that
  drives it. `TestOnlyACheckpointOnBsOwnDiskEndsBsPin` read, not run. Too strong: T2.
- Every trim of a copy that unlinks frames goes through `gcTrim.runCopy`, which asks
  `partnerPins` before it decides; that holds for a departed and an earlier copy too.
  Before the pin runs only `cleanup`: intents, spooled files and superseded anchors, no
  frame. The notes of a loss that came with main write files and unlink none; a
  conflict moves the other frame to quarantine. So with runs nothing on this branch
  lets B drop pinned frames. Without runs, as every daemon is, B trims its copy by A's
  checkpoint as before, and there are no own writes.

## A wait that is named although nobody waits, or not named although a writer hangs

`TestLook3cP4TheWaitForThePartnerAndTheLooks`, with a clock of the test: no name without
a look (N2); none at the first look, none one nanosecond before the holder's wait, the
name with B's node at it, and no `RestartWait`. With the messages back the write is
answered; the name stays until the next look and is gone with it, as the text says.
`TestLook3cP4TheWaitForThePartnerAtAStoppedA`: N3.

Read: the name needs the last look's own slot of this launch and the same serial in
`seen`, so a run's slot or another origin's is never named, and a new authority drops it.
The sentence "A's origin has sent what it has" is said whenever the origin is not
blocked; the status cannot know that B has the frames.

## Not checked

The author's long runs. `TestAtAFullPinTheRoleFillsAndEveryWriterBehindWaits` and
`TestOnlyACheckpointOnBsOwnDiskEndsBsPin` beyond reading. The summary of part 6.

## Runs

My three tests and those of 2i once without `-race`: pass. golangci-lint 2.15.0, strict,
on `internal/normalnode`: 0 issues. `gofmt`, `go vet`: clean. No goroutine and no sleep
of their own; the clock is the test's.
