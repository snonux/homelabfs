# Review of wc5: the mark for a stage whose end has begun

**What it is:** the independent exclusivity review of `origin/wc5-ending-stage-mark`
(`30c2f331`, diff from `1f48bcd`), and a look at the fixes for R1 and R3 of `fc5`
(`765c3aa`..`1f48bcd`). Report only; no code was changed.
**When to read it:** before wc5 is merged, or before the looks at the claim are changed.
**Sections:** result, blocking, non-blocking, the three limits, needless operator,
`TestBrokenOffEndKeepsIO`, R1 and R3 of fc5, what held, not checked, round 2 (the fixes for
N1 and N2 at `d58fa304`).

"Tried" means that a test of mine ran it. "Read" means that I only read the code. r0 is this
host, r1 the other worker, `s` the stage of r0.

## Result

wc5 closes R2 for every look that the running daemon makes itself while it goes on with an
end, except in the cases the specification names and N3. No stage with the mark ever freed
its claim without the longer statement. No end needed an operator without another holder.
There are two gaps in when the daemon looks (N1, N2). Both are small and have a short fix.
The list of limits is true but not complete (N3, N4).

## Blocking

None.

## Non-blocking

### N1. Before the first pass, `ClaimStatus` sees r1 and forgets it

`internal/csihost/backend.go`, `Claim`: `if !adopted { return nil // settle looks }`.

The daemon has just started and its first pass has not succeeded yet. A `ClaimStatus` reads
r1's claim, and answers its caller "r1". Nothing is marked, because "settle looks". If the
claim names `s` again when settle looks, r1 is forgotten.

- Tried, stage `closing`: the end finishes, the claim is freed and r0 can stage beside r1's
  stage. The specification lists "a `ClaimStatus` (`closing`)" as a look that marks. Before
  the first pass that is not true.
- Tried, **complete stage: it is served** beside r1's stage, after this same daemon has
  reported r1 as the holder. This part is older than wc5 (`1f48bcd` has the same line).

Why it does not block: no program calls `ClaimStatus` today, only the host API offers it (I
searched the tree). The time is short: the first pass comes at once and is repeated every
second, but it lasts longer while the old export cannot be closed. The claim store must also
be exchanged twice in that time. **Fix it before anything starts to call `ClaimStatus`.**

Fix, tried: `return b.readopt(ctx)` in place of `return nil`. It does what settle does first,
and leaves the stage not adopted. Both cases then get the mark, and all tests of `csirecord`
and `csihost` pass.

### N2. A `releasing` stage: two looks could judge the claim, and do not

`backend.go`, `Claim` (`cur.State != csirecord.Releasing`), and `csirecord/store.go`,
`Readopt` (reads the claim for `Staged` and `Closing` only).

The reason given is that the claim can rightly be r1's by then. That is true only if its
`Highest` is `s` or more. With a `Highest` **below** `s`, or if the end is `rebooted` and the
claim does not list `s` as unproven, it cannot be the result of this host's release. The
release itself already uses this rule. `ClaimStatus` and the first pass after a start do not.

- Tried: r1 holds with `Highest` below `s`, a `ClaimStatus` answers "r1", the old claim comes
  back: the claim is freed beside r1's stage.

Fix, tried: `Readopt` applies the rule of `release` to `Releasing` too, and returns only an
answer that calls for the mark (an older or unreachable claim changes nothing, as today);
`Claim` drops the exception. All tests pass, `TestReleasedClaimIsNoLoss` too. 40,000 orders with
an ordinary second worker gave no mark.

### N3. An abandoned stage is a fourth limit, and the reason given for it is wrong

`docs/spec/CSI-records.md`: "An abandoned stage never gets the mark; it was never complete."
The comment at `WasComplete` (`csirecord/refuse.go`) says the claim "named the stage once"
only for the others.

The claim can name an abandoned stage: its write reached the store, and only the answer was
lost. Tried: such a stage is ending, a `ClaimStatus` sees r1, the old claim comes back, and
the end frees it beside r1's stage.

I do not propose to mark it. Here r1's claim is usually an ordinary lost race, also with a
`Highest` below `s`, and a mark would call an operator without need. The stage was never
served, so its guest has no old pages. Fix the text: say that the claim may have named it,
that this host cannot tell a lost race from a lost claim, and that it is a limit like the
others.

### N4. Small points

- **Limit 1 is for `unmounted` only.** With a `rebooted` end any claim of r1, whatever its
  `Highest`, gives the mark: this host's release would have left `s` in the unproven list and
  kept r1 out. The text says "once a stage is `releasing`", which is wider than the code.
- **Limit 1 also holds during the release.** Tried: the release sees r1 with a high number and
  takes that as finished, the daemon is killed before the record is removed, the old claim
  comes back: the next daemon frees it. Without the kill the restored claim stays, and blocks
  a new `Stage` until somebody looks. One sentence would cover it.
- **An end that cannot close the export does not look.** Tried: five passes of an adopted
  `closing` stage whose revocation fails read r1's claim 0 times. The specification's list of
  looks says so correctly. A look before each repeated revocation would make this window
  smaller; it is optional.
- **One rule without a test.** `doubt` keeps IO for an ending stage while the revocation waits
  (`if cur.State == csirecord.Staged` around the gate). Without it such a stage answers
  JUKEBOX for that moment, and no test notices. The harm is small: that guest has unmounted
  or is gone.

## The three limits

| Limit | True? | Complete? |
|---|---|---|
| 1. `releasing`, r1 with `Highest` of `s` or more | Yes, tried | For `unmounted` only; a kill during the release belongs to it (N4) |
| 2. What nobody looks at nobody sees | Yes, tried | "Between two looks" hides N1 and N2: there somebody looks, and it does not count |
| 3. The mark cannot be written, and the daemon restarts | Yes, tried | Yes. Within the lifetime the end stays stopped |
| Missing: the abandoned stage | | N3 |

**Is the window between two looks as small as it can be?** No. N1 and N2 can be closed
without a new cost. After that, limits 1 and 3 and the abandoned stage are left, and I see no
way to close those with what the claim records today. Limit 2 can only be made shorter.

**The random orders.** 60,000 orders of 14 events out of 21: ends cut off before the close,
before the release and in its answer; kills at any write, with and without a power cut; guest
reboots; r1's claim with a low and a high number; the old claim restored; an older free claim;
an unreachable store; the operator's short statement. After each event the test asks whether a
claim that names `s` was freed after r1's claim was in use.

| Why the claim was freed | Orders | With the fixes for N1 and N2 |
|---|---|---|
| Nobody had looked at r1's claim (limit 2) | 1224 | 1215 |
| The mark could not be written, then a restart (limit 3) | 30 | about the same |
| `releasing`, only a high number seen (limit 1) | 16 | about the same |
| A look before the first pass (N1) | 18 | 0 |
| `releasing`, a low number seen (N2) | 7 | 0 |
| Abandoned, or never complete (N3) | 4 | 4 |
| The stage had the mark | **0** | **0** |

Full record files are not in these orders. I ran the tests for them apart (R1 below). An end
empties the list of publications before the release, so a full file hardly matters after that
(read).

## Does an end need an operator without need?

I found no such case.

- 40,000 orders of 14 events without another worker (planned restart, power cut, kill, driver
  retry, lost answers, unreachable claim store, older claim, rebooted guest): **0 marks**, and
  every end finished by itself once the own claim store answered.
- 40,000 orders with an ordinary r1 on one claim store that is never replaced: r1 staged
  67,051 times, **0 marks**, and never two complete stages at the same time.
- An unreachable store says nothing about the claim. An older free claim only waits, and the
  driver keeps its authority for the retry (`TestOlderClaimKeepsTheAuthority`).
- What does need the operator now, and did not before: an end that saw r1 with a low number,
  or any other holder after a guest reboot. That is the purpose of the change. While r1 holds
  the claim the first, shorter statement is enough.

## The changed assertion in `TestBrokenOffEndKeepsIO`

**Right.** Before, `ClaimIO` had to be silent about an ending stage. Now such a stage still
needs the operator, and if its mark is not written a new daemon forgets it and frees the
claim. The supervisor learns that only from `ClaimIO`, and warns before SIGHUP. The rest of the
test is as before: the stage answers IO with a missing claim, after a restart and with the
store down. If I undo the change in `ClaimIO`, this test and `TestCrashWhileMarkingAnEnd`
fail. The warning's text has the new case ("or frees the claim if the stage was ending").

## R1 and R3 of fc5

**R1 is fixed.** `Unstage` writes a mark that did not fit before it does anything else, and
does nothing if it still does not fit. Without that rule `TestUnstageWritesTheMark` and
`TestFullRecordFile` fail.

**R3: "no other host has a stage now" is enough,** with the rule that the specification adds.

- A stage that r1 has **ended** cannot be harmed. Stage `s` is never served again, so its old
  pages reach nobody, and the next stage has a new mount. Tried: r1 stages and ends, the
  operator frees the claim, the next stage here gets a higher number and is alone.
- If r1 stages **after** the operator looked, in the store that is in use, its claim stays and
  a `Stage` here is refused (tried).
- Both hosts with a refused stage, and an older free claim: the short statement is refused
  (tried).
- A host whose guest rebooted or stopped with a stage has no proven end. The specification
  counts it as "having one". **That rule is only there.** The command
  (`internal/daemoncli/nfscsirefused.go:51`) says "look at every other host first, because if
  one has a stage, two will write", but not this. An operator who sees a dead guest on r1 could
  honestly write "now". I recommend adding to that text: "a host whose guest rebooted or stopped
  with a stage counts as having one". Not blocking.
- A stage of r1 that is still `closing` or `releasing` is also one that exists. The
  specification says "a stage that still exists", which covers it (read).

## What held

- Undone rules: 14 of 15 are noticed by a test; the other one is in N4.
- `csirecord`, `csihost`, `csihostapi` and `admin` pass with the race detector; the daemon's
  tests for the driver, the warnings and the operator's command pass.
- `go vet` for FreeBSD is clean for `csirecord`, `csihost`, `daemoncli` and `admin`. The
  documentation checks for size and links pass.
- **With the new `main` (`89e0a14`, which has fc5):** its merge base with wc5 is `1f48bcd`, and
  the merge has no conflict. On the merged state the tests of `csirecord`, `csihost`,
  `csihostapi`, `csidriver`, `admin` and `daemoncli` pass, and `go vet` is clean on Linux.

## Not checked

- No lab host, no real guest, no real ZFS, and no FreeBSD run (only `go vet`).
- The orders use the simulated disk and claim store, one event at a time. Calls that really
  run at once were covered only by the existing tests.
- The tests of all other packages on the merged state.

Round 1: PASS

## Round 2: the fixes for N1 and N2 (`432106b0`, head `d58fa304`)

Only these hunks, without the merge of `main`. **No finding that blocks.**

**Both gaps are closed.** `ClaimStatus` now judges the claim through `Records.Look`, before
the first pass too, and `Readopt` uses the rule of the release for a `releasing` stage. The
same 60,000 orders with the same seeds:

| Why a claim that names `s` was freed | Round 1 | Now |
|---|---|---|
| A look before the first pass (N1) | 18 | **0** |
| `releasing`, a low number seen (N2) | 7 | **0** |
| `releasing`, only a high number seen (named limit) | 16 | 21 |
| Mark not written, then a restart (named limit) | 30 | 24 |
| Abandoned or never complete (named limit) | 4 | 4 |
| Nobody had looked (named limit) | 1224 | 1213 |
| The stage had the mark | 0 | **0** |

The small changes in the named limits come from orders that now take another course.

**A remembered other worker does not go away wrongly.** All tried:

- In the 60,000 orders, 77,728 events hit a stage with the mark. The mark never left a stage
  that goes on, also not over restarts and power cuts, and such a stage was never served.
- `ClaimStatus` reported r1 7,363 times for a stage that was complete. Each time this host
  remembered it, or the claim could follow an ordinary release.
- `ClaimStatus` and the first pass really at once, 4,000 times: r1 was reported 3,466 times
  and always remembered; 534 times the answer was `busy` and named nobody. The race detector
  finds nothing.
- A kill at each of 15 writes while the look marks: always remembered in that lifetime. In 12
  cases the mark was not on the disk yet. That is the named limit of a mark that cannot be
  written, so the comment at `Claim` ("what cannot be remembered is not reported") holds for
  this daemon's life only. A wording point.
- An export that cannot be closed, before the first pass and later: the look marks all the same.

**An ordinary end still finishes by itself.**

- 40,000 orders without a second worker: all finished, 0 marks.
- 40,000 orders with an ordinary r1 (67,051 stages of its own): all finished, 0 marks, and
  never two complete stages at the same time.

The four limits in the specification are now true and complete as far as I can tell, and the
command says what counts as having a stage. The tests of `csirecord`, `csihost`, `csihostapi`,
`csidriver`, `admin` and `daemoncli` pass at `d58fa304`; `go vet` for FreeBSD is clean for
`csirecord`, `csihost` and `daemoncli`. Not checked: a lab host, a real guest.

PASS
