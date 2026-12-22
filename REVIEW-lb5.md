# Fencing review of kb5 and lb5, round 1

Report only. **First version: checks are still running, see the end.**
Reviewed: `1d9ae868` (kb5) and `301109ef` (lb5) against main `fc30ad6e`. I wrote
none of it. No lab host was contacted and nothing ran on FreeBSD.

## Checks

| Check | Result |
|---|---|
| `go test -count=1 -race`: `fencebroker/...`, `launchverify`, `hostreg` | ok |
| My enumeration of grants, stops, kills and resumed stops, 24,318 states | no launch without a newest confirmed grant; nothing refused for good |
| My enumeration of interrupted tombstone writes, 168 kills | **60 are reported as damage (B1)** |
| The opposite: 657 older copies after an answered call | none is called "interrupted" |

## BLOCKING

- **B1 (lb5), `internal/fencebroker/copy.go:199`, `reliedOn`: an undamaged copy
  is reported as damaged for good.** While a confirmed grant stands, any
  tombstone write killed between store and copy is reported as "the copy is
  older" instead of "interrupted".

  Steps: complete a stop; authorize launch A (answered); then either authorize A
  again, or request a stop of another launch; kill the broker after the store
  write and before the copy write; run `store-check`.

  Seen: `VM ...: the copy is older (revision 2) than the store (3)`. The runbook
  then allows nothing ("copy is damaged"), there is no way back yet, and the
  three guests stay unavailable. Expected: `interrupted`, finished by hand.

  It fails closed; no launch is freed. But the spec says `InspectCopy` recognises
  "exactly this trace", and the runbook itself tells the operator to authorize
  the same launch again.

## Verdict

**BLOCKED** on B1 (preliminary).
