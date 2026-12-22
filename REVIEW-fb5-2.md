# Review fb5-2: checkpoint producer, slices 1 to 3

EARLY DRAFT. The verdict is open. Reviewed: own commits a33263d4, 441c515d,
8543630a, 255d0990 of `origin/claude/fb5-checkpoint-producer`. Not repeated
here: the findings of REVIEW-fb5.md (lease slice) and REVIEW-9b5.md.

## Checks

- `go build ./...` on linux: passed.
- `-race` of the changed packages and importers: running.
- freebsd build, vet, lint, docs checks, own fault tests, mutants: to do.

## BLOCKING

None confirmed yet. Candidates from reading, NOT yet shown by a test:

- More than 4096 slots since the last checkpoint: `closure.Capture` refuses,
  and every later pass covers more slots, so it may refuse for good.

## NON-BLOCKING

To be filled in after the tests.

## What holds

To be filled in after the tests.

## Verdict

Open.
