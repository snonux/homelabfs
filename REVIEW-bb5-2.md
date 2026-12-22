# Review round 2 for bb5 (early draft)

> **What:** independent durability review of the fixes `b1c6cea` and
> `766686e` on `bb5-fix`. **When:** before merging bb5. Drop at merge.

Draft: two blocking findings are reproduced; the rest of the review still runs.

- **B3.** A set requested twice, whose second A dies right after `CUT`, is ended
  by the pair without that A along the first request. When the node returns, no
  pair opens a service again.
- **B4.** An uncertain `REQUESTED` write that is durable stays unknown to the
  next install in the same process. The same set can be requested again and is
  reported `RELEASED`. After the next restart no pair opens a service again.

Verdict so far: BLOCKED.
