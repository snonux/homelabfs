# Review of mb5-before-run

Reviewed: `mb5-before-run` at `21210945` against `main` at `33f50a05`: the cures of F1 and F2 and of the remark about
`EndExpired` (third part of `REVIEW-mb5-authorizer.md`). Tests: `mb5-review-before-run-tests` on top of
`21210945`. Report only, no product code changed.

**Verdict: PASS with conditions.** F1 and F2 are closed. It can merge: nothing outside tests calls the broker.

| Condition | Due |
|---|---|
| J1: one early refusal loses a recorded exit for good | before the broker process runs (mb5 step 8) |
| J2a: the runbook's "Way back" leads to a store that is called corrupt | before a broker of this build writes to the store on f3 |
| J2b: an unknown record needs a word of its own | before the broker process runs |

## What the author asked for first

### givenUp: the order of the audit records after kills

**Sound.** A proof is given up only with no open operation, so no late record of the old request can follow it, and
any record of a new request about the launch takes it back.

`TestAskingAgainUnderKills` asks again after a proof was given up and kills the broker up to three times, at any write.
In 315 runs the old word counts no more, but for 2: there each of three kills took exactly one audit record of the new
request (accepted, guarded, unknown), and none is left. The recovery launch is then granted although somebody asked again. That
is rare, and a person had given that proof up by name. No condition. If you want it whole: count a stored operation on
the launch that has no audit record as asked again.

A new request that is **refused at once** takes nothing back (`TestARefusedRequestTakesNothingBack`), since only stored
operations count. The text says "until somebody asks for the proof again"; write "until a new request about it
is accepted".

### wentBack: is a tiny step back a danger?

**The author's choice is acceptable, without a margin.** I asked for one for the sake of small corrections; the cost of
having none is small and on the safe side:

- An ordinary NTP correction does not step. As far as I know, `ntpd` slews an offset below 128 ms, and a slewed clock
  does not run backwards. It steps for more, which is mostly after a start of f3. I did not look at f3.
- `TestTheSmallestStepBackCostsOneRequest`: a step of one nanosecond at any observation ends the operation UNKNOWN. The launch
  stays revoked, and the refused recovery launch keeps the proof. One new request brings it, and is not touched by
  the old jump. The cost is a new authorization.
- A margin would have to say how much of the 120 s an unknown jump may add. None is the clearer rule.

Two proposals, no condition. The reason in the result should say that the clock went back; "no positive completion
within the 120 s budget" sends the operator to look at the guest. And the broker process should start only after the clock was
set at boot. Within one process Go's monotonic clock would measure the budget exactly, whatever the wall clock
does, but that is a larger change and not needed.

### Event 10 and an older hfs-fence

**To refuse is right, the word is wrong.** An old build cannot know whether an unknown record forbids a launch, so it
must not go on. But it says `ErrCorrupt`, the word for a damaged store, for which the runbook has "no repair".
See J2.

## Conditions

### J1. One early refusal loses a recorded exit for good

`EndExpired` now signs a recorded exit at once, as I had proposed. I had not thought of the refusal, which is final:

1. The guest's exit is recorded (OBSERVED), the proof not yet. The broker is killed, or f3 goes down.
2. f3 starts again. The supervisor's memory of the exit is gone; the record in the store is all there is.
3. The broker process calls `EndExpired` at its start. The inventory is not readable yet, or the Authorizer says no for
   a moment. The operation ends UNKNOWN, seconds after its start.
4. The inventory is there a moment later. Each new request ends UNKNOWN, because nobody can observe the exit again.

`TestKnownGapOneEarlyRefusalLosesARecordedExit`. Before this change `EndExpired` left the operation open for its 120 s,
and there was time to put things right. Safe, but the takeover then waits for this close for good.

**Fix:** sign at once if the look says yes. If it refuses before the 120 s are over, return the error and leave the
operation open; after them it ends, as now.

### J2. A newer record is called damage

**a. The way back.** The runbook's "Way back" puts the old `hfs-fence` back and promises that `store-check` shows "every line
`ok`". Once the newer broker has written one *proof given up*, or one UNKNOWN with guard revision 0 for a build from before
that rule, the old program refuses all three guests instead. **Fix:** say there that the way back is closed after the first such
record, and that the newer program then goes back in; `store-check` of the newest build is the only judge.

**b. The word.** An old broker does more than refuse. `Submit` meets `ErrCorrupt` and writes an **incident** of the asked guest into the audit,
which stays, and which ends the recorded stops of launches that ended before.
`TestKnownGapANewerRecordIsCalledDamage` shows both with an event 11, which is to this build what 10 is to
the one on `main`. Builds that exist cannot be changed, so this is for the next new record. **Fix:** a record whose frame
and checksum are right but whose event is above the known ones gets an error of its own, "written by a newer build".
It refuses just as much, but is neither damage nor an incident and writes nothing.

## Remarks, no condition

- `observed` forgets the clock's highest value **before** the state is stored. If that write fails and the process lives on,
  a jump back is forgotten with it. `unknown` has the right order.
- A grant that was given before somebody asks for the proof again stays valid. The new launch may then start while the
  proof is still missing. The text could say it.
- H2 of the fourth part is not touched here: after a proof was given up, a stopped later launch still hides that it ran before
  L's end was seen. It belongs to `mb5-recorded-stop-2`, which has merged this branch already.

## Checks

| Check | Result |
|---|---|
| My 5 tests, with `-race` | pass |
| `python3 tools/quickset.py` on `05e55d7e` | PASS, 267 s, lint included. It notes two tests that are gone since `main`: my gap tests of F1 and F2, turned round by their cures. The merge has to say so |

Not run: the full suite, the author's own runs, anything on f3 or on FreeBSD.

# Second part: the cures, and the longer time of a recorded exit

Under review: `mb5-recorded-stop-2` at `d67adef4` and its further commit `be656e3e`. Tests: branch
`mb5-review-last-look-tests` at `d2cb6259`. H1 to H4 and the takeover specs are in `REVIEW-mb5-authorizer.md`, fifth part, with the
two conditions that remain, K1 and K2.

**Verdict: PASS.** J1, J2a and J2b are cured, and the further commit does what was decided. No new condition here.

| | Result | How I know |
|---|---|---|
| J1 | cured | An early refusal leaves the exit open; the first refusal after the time ends it. Without the cure the turned test fails |
| J2a | cured | The runbook says when the way back closes, and that the new programs then go in again |
| J2b | cured | A newer record has its own error, and nothing is written beside it. Without either half the turned test fails. A damaged one is still damage |

J2a has the limit that I named: builds that exist already still call the newer record corrupt.

## `be656e3e`: 120 s from the later of two starts

| Attack | Result |
|---|---|
| f3 was away for long, and the same **request** comes instead of `EndExpired` | the exit stays open for 120 s from the start of the broker |
| The broker starts again and again, 20 times, each time within its 120 s | the exit stays open, the guest blocked, and no stop is sent. The first broker that lives for 120 s ends it |
| The broker has run for an hour when the request comes | the operation has its own 120 s and no more |
| The clock goes back by a nanosecond after a refusal | it ends at once, although the broker is young |
| No exit was recorded | the bound from the stored start holds (the author's test, read, and run once with mine) |

**One limit, which the text has:** if the clock of f3 is behind when the broker process starts, one refusal is final and the proof
is lost (`TestAClockThatIsBehindMakesOneRefusalFinal`). The spec says that the process may start only when the clock is set. **Step 8 has
to enforce that**, because nothing in this code can see it.

**Remark, no condition:** the runbook gives a person 120 s to put an inventory or an authorization right. That is short. It could say that a new
start of the broker process, before they are over, gives another 120 s.

Checks: the quick set on `d2cb6259` passes in 249 s, lint included. Not run: the full suite, anything on f3 or on FreeBSD.
