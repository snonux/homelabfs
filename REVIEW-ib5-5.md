# Review of ib5 slice 2, round 5

Head: `39e65f34` (own commit; the merge `3b23772a` was not reviewed).
Report only, no code changed. Written early, more is added below.

**Verdict so far: open.** B1 and B2 are fixed in my own tables. A peer that
restarts alone, also in a crash loop, never blocks a full stream.

## First findings

- **Too many earlier journals is not always named.** Three nodes, one of them
  restarts again and again, all are there, four rounds after each restart. New
  work at another node then stops for good. With 16x5 and 48x5 (frames x
  instances) `NoCheckpoints` and `TooManyJournals` say so. With 33x2, 17x3,
  128x3 and 16x16 they stay false.
- **A fresh own journal may not take its first frame** when there are more
  copies than the limits have room for. That node then writes no checkpoint.
- **Loops of all three nodes:** a restart of one does not free them, two do.

## Still running

Mutants, the pre-install frames, the older tests, the full test and race runs.
