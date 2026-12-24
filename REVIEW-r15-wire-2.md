# Review: r15-wire-2 (`bf978f17`)

Subject: five decisions on the request wire (text `5d8e1720`) and their code
(`5dc6ed9c`). Tests: branch `r15-review-wire-2-tests`, on top of `bf978f17`.

**Verdict: PASS.** Nothing blocks the merge. Six points have to be settled before a
key offers feature bit 2; they are listed at the end.

## The decisions

### 1. O is the origin: consistent

- **origintxn and the phase rule.** The engine already takes origin and operation
  from the caller. I sent kinds 40 and 43 through the real codec into the engine with
  another node as origin: session, affinity, a version 2 request, floor and tombstone.
  Every grant named O and one of the operations it had sent. Kinds 40 and 43 carry
  enough. "For a known ID A goes on with the first origin and operation" is what
  `Execute` does.
- **Recovery and takeover.** A successor issues unfinished records again with itself as
  origin and the old operations, so it needs nothing from O. I let O die in every
  state, with and without its disk: a new authority finished every request, kept
  each answer already given, and kept each durable decision while O's disk was there.
- **The cost that the text leaves out (N1).** While A lives, nobody finishes the
  transaction of a dead O, and nothing in the closure passes it. See below.

### 2. Unknown refusal: right

Unknown means unknown, and the session stays. The rule for O is safe. See N6 for one
more answer that holds only for the moment.

### 3. Parent identity as request version 2: right

The object belongs in the request, because claim, retry and recovery know only its bytes.

### 4. Missing messages: none forces a change of 40 to 46

Phase grants, the barrier's question and the sealed copy each name their own
transaction or authority. The remark "only the Authorizer's rule is missing" is true of
the bytes, not of the work (N5).

### 5. A half-switched cluster: no acknowledged write is lost or doubted

By reading, on top of the session tests of the last round: features 3 and 7 never form a
session, so a half-switched cluster is a partition. A write is acknowledged only after
its origin's sync and the acceptance of the memory holder; a missing pair stops new
acknowledgements and takes back none. One step needs a sentence (N4).

## The code

| Question | Result |
| --- | --- |
| Version 1 bytes and digests | unchanged: 400 random requests of both versions equal a second encoder written from the spec |
| One value, one encoding | holds for each version: every single-byte change that still decodes is written back as the same bytes; no cut and no extra byte decodes |
| Who refuses version 2 | v1 records, kind 3 grants, E2 class 1 with a parent object, E2 class 3 |
| A version 2 claim at software that does not know it | refused closed, never taken for a torn end. I gave a real one to the decoder of today's `main`: "unknown enum". **Not by name** (N3) |
| Emergency path | an E2 document and a request of version 2 never read as each other, although both start with the number 2 |
| Operations of kind 43 | 4000 random bodies against a second copy of the rule: equal, and the order is kept |
| Answers to an Execute | up to 60000 random answers, the valid ones checked against both versions: exactly those pass that can be about these bytes |
| Cancel and Status | the check lets any digest pass. That is right, because the ask has no bytes to compare, and the text says that O compares |

**Version 2 with takeover, failed sync and lost messages.** It does not have to wait for
slice 9 and is no condition for the merge. I ran the transaction tests of `fsservice`
once with every request turned into version 2 (test overlay, not committed): all 66
passed. A committed test keeps the core of it: a failure at each sync with a takeover by
B, and each message lost once, with the parents named. Slice 9 still has to test
version 2 over the real wire with an origin other than A.

## BLOCKING

None.

## NON-BLOCKING

- **N1. A dead origin holds the whole closure.** Steps: C executes, A orders a phase
  grant, C dies, A lives. A repeat through B or A only attaches to C's request, and all
  later requests wait behind it until a new authority is installed. No data is at risk.
  Decision 1 names the price of the other choice but not this one. Write it down and
  say who starts the new authority when only O is gone (slice 9 or 10).
  Test: `TestAttackTheOriginDiesAndASurvives`.
- **N2. One origin that declines ends A for everyone.** If O does not own the operation
  it named, it declines each grant; after a fixed number A's engine latches an error and
  the closure stops. Today O is A itself. With remote origins, one faulty node is enough.
  Slice 9 must choose: fail only that request, or treat O as failed.
  Test: `TestAttackADecliningOriginStopsTheClosure`.
- **N3. An unknown request version is called corrupt.** The refusal is closed, but an
  operator who runs older software on this journal reads CORRUPT, not "unsupported
  version", and may start a repair. `main` as it is cannot be cured any more. The next
  version can: return `Unsupported` with the version's number, so that a version 3 is
  named. Test: `TestAttackClaimOfAnUnknownRequestVersion`.
- **N4. Step 2 of the switch, "stop all nodes".** The memory holder's copy is RAM. After
  a stop of all, a write that was just acknowledged is on its origin's disk only. It is
  not lost, but it waits for that disk. Add: stop cleanly, after the replicas have caught
  up. Do the same for the way back.
- **N5. More than one rule is missing for phase grants.** Origin and memory holder of the
  normal path (`replication/origin/handlers.go`, `replication/memory/prepare.go`) decode
  kind 3 grants only. Slice 9 needs its own handling at O and M as well.
- **N6. "No effect" without a claim holds for the moment, like `UNKNOWN_ID`.** Such a
  rejection has no digest, for example RESOURCE_LIMIT. If an earlier copy of the same
  Execute is still under way, on another session too, it can still commit. "In the order of
  arrival" must therefore hold across the sessions of one O. Extend the sentence.
- **N7. Who may ask (W9 of the last round) has no answer.** Kinds 41 and 42 carry an ID and
  credentials, and the API also allows an administrator. One sentence is enough: O checks the
  asker, A trusts O. If A is to check, the format changes, so decide before the key.
- **N8. A version 2 without a parent is legal** and means the same as version 1 with
  other bytes. A repeat in the other version gets `ID_CONFLICT`, which is safe. Tell
  callers to use version 2 only with a parent, or refuse it. The E2 encoder writes such a
  request as class 1 and drops its version; no code path does that today.
  Test: `TestAttackTheTwoVersions2KeepApart`.
- **N9. Only A can compare the number of operations in REGISTER with its volumes.** The
  text does not say what A answers if they differ. It must check before it opens the
  session: `OpenSession` queues at once, and `PublishAffinity` refuses only afterwards.

## Before a key offers the bit

1. N1 and N2: what happens to the closure when an origin dies or declines.
2. N7: who checks the asker. This is the only point left that could change 40 to 46.
3. N3: name an unknown request version.
4. N4 and N6: one sentence each. N9: the answer of A.
5. N5: O and M take phase grants, tested over the real wire with version 2.
6. The points still open from `REVIEW-r15-wire.md`.

## Checks

| Check | Result |
| --- | --- |
| My attacks (10 tests, 4 files) | pass; three document N2, N3 and N8 and must change with the cure |
| 17 mutants of the new code | all killed. Two outlived my filter and fell to the author's tests in the full package; a repeated operation in kind 43 fell only to my test |
| `tools/quickset.py`, my tests against `bf978f17` | PASS (195 s, lint included) |
| Merge with `main` (`4374b7b9`) | no conflict |
| The author's changes to my older tests | read; nothing weakened |
| Race and full suites, lab | not run, by the rule |

One of my tests hung at first. The fault was in the test: it repeated the request before
the message was lost. The existing loss test waits for the loss, and mine does now.
