# Review of q15, second part (placement exchange and proposal)

DRAFT, in progress. Head `a381ceb3` against `2881f27c`.

## Checks

Running.

## BLOCKING

Two candidates, being proven with tests:

- the 5 s send timeout of a summary closes the Live socket, and with it the
  session, of a peer that is only slow (`placement_exchange.go:146`,
  `transport/conn.go:166`);
- one slow answer of a sequencer that refuses summaries sets `accepted` for
  good, so its session is lost every minute (`placement_exchange.go:278`).

## NON-BLOCKING

Pending.

## What holds

Pending.

## Verdict

Pending.
