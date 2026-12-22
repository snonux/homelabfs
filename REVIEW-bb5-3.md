# Review round 3 for bb5 (early draft)

> **What:** independent durability review of `a56ba296` on `bb5-fix`.
> **When:** before merging bb5. Drop this file at merge.

Draft. The rest of the review still runs.

- B3: my probe passes, all 6 pairs open a service, twice round.
- B4: the next install knows the uncertain request and ends it `ABORTED`. The
  second request is refused with `set-reused`.
- N1: with B's book hung, B becomes READY in 26 ms.

No verdict yet.
