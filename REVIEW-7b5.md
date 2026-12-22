# Review 7b5, round 1: isolated fence exercise on f3

**DRAFT, not a verdict.** Reviewed: `532c1daa` on `claude/fence-exercise-f3-o42box`
(the task named `532c1daf`, which does not exist). No lab host was contacted.

## Checks

Running; results follow.

## BLOCKING

Under reproduction over fakes, not yet confirmed:

- two drivers at once (`window` ignores SIGHUP, `finish` has no lock);
- Rocky's restart conditions are not read again right before Rocky is stopped;
- ssh calls without a time limit in `finish`, where Ctrl-C is ignored;
- one failed ssh call in `finish` leaves Rocky down.

## NON-BLOCKING

To follow.

## What holds

To follow.

## Verdict

Open.
