# Review r15: the request wire (`r15-wire`)

**`17feb177` (change `2e0269cb`): PASS.** No condition for the merge: nothing
offers the feature, and I found no way around it.

**But do not call the format finished.** Until a key offers feature bit 2, kinds
40 to 46 cost nothing to change. After that each change means another feature bit
and another switch of the whole cluster. The list "Before a key offers the bit"
is the price of that, and its first item is a design decision.

Tests: branch `r15-review-wire-tests`, on `17feb177`. It merges with main
(`a6a8add7`) without a conflict.

## The five questions

**1. A session or an effect without the feature: no way found.**

- Random orders of negotiation (3 or 7), manifests, READY, reconnect, a new
  authority and the switch, on A, B and C, against a model. After each step
  every kind was tried on every session, with every peer, in both directions.
  It passes only on a session that itself bound descriptor 7, is READY and has
  the roles.
- Forged past the sender's checks, on a session of today: all seven kinds, on
  A-C and A-B both ways. No answer, nothing reaches `Observe`, the session ends.
- An ask that overtakes READY waits. It is answered only after READY; without the
  feature it ends the session.
- After a reconnect an envelope of the old session is refused on both sides, and
  an ask with the old header does not leave.
- A node that switches while it runs keeps its old sessions without the kinds.

**2. Decoding: sound.**

- I changed, removed and inserted single bytes in a body of each kind. Each result
  is refused or is exactly the encoding of what it decodes to.
- Lying counts in a body of 48 KiB take little room. The size check
  before the first field has a test that fails without it.
- 400 random requests, up to the limits and with raw name bytes, reach A with
  the same bytes and digest. 20,000 random outcomes: the wire takes exactly those
  the API calls valid.
- A manifest that names another descriptor is refused.

**3. Does the request carry enough? For one of two designs only.** The text does
not say which one is meant.

- **A is the origin for O's request** (as the service does today): yes. A decides
  alone, and N1 to N5 and `Retain` are matters of A and its caller. O gives its
  request and credentials and learns the outcome.
- **O is a real origin, with its own journal:** no. Missing are:
  - *The operation.* An origin declines each grant whose operation it does not own
    (`origintxn/origin.go:100`). `TransactionExecute` and `TransactionSession`
    carry none, so O would decline all of them. The first session also needs one
    operation for each member.
  - *The phases* between A, B and O.
  - *A's part as a holder* (N3), because A then holds O's frames.
- **In both designs** these have no kind yet, and the Authorizer has no rule for
  them: the phase records between A and B, the barrier question to a cache on
  another node and its answer, and the holder's sealed copy with its count and
  digest. If bit 2 is offered before they exist, they need a bit of their own.

**4. A refusal, a cut session, an old lifetime: nothing says "no effect" today,
because nothing at O reads them.** The text on refusals is right. If A cannot
send its refusal, the session ends and O hears nothing. The future reader at O
has four traps, W1 to W4 below.

**5. Mixed pairs: safe, but the way is not written down.** Over real sockets I
took all eight ways to switch some of the three nodes. A pair gets a session
exactly if both sides agree, whoever dials. So a half-switched cluster looks like
a partition or a dead node; it never has a wrong session. Transport.md has one
sentence ("all nodes then change together"). Missing: the order, what the operator
sees, and the way back.

## Non-blocking

- **W1. The digest is not compared.** `CheckTransactionAnswer` accepts a COMMITTED
  answer with the digest of other bytes under the same ID. The service of today
  answers `ID_CONFLICT` there, so this needs a faulty A, or an O that asks by
  `TransactionStatus`. O would then report another request's COMMIT as its own.
  For an Execute: a claimed answer has the digest of the request, and
  `ID_CONFLICT` has another one. For Cancel and Status say that O compares.
- **W2. `UNKNOWN_ID` as the answer to an Execute passes too.** It says "proven
  absent" of a request that is right there. Refuse it for kind 40.
- **W3. `UNKNOWN_ID` is true only for that moment.** It is "no effect" only if no
  Execute of that ID can still be under way, from this node or another one. A must
  also hand asks to its service in the order of arrival. Write both down.
- **W4. `ErrNotSent` is not "no effect" for a repeated ID.** This copy did not
  leave; an earlier one may have.
- **W5. An unasked answer reaches `Observe`.** That is fine, but O must keep its
  asks and check each answer against one.
- **W6. The refusal's reason is closed** (`enum=1:1`). A second one, such as "busy"
  or "still recovering", does not decode at today's reader and ends the session,
  replication included. The outcome states cover most cases. Cheap cure now: accept
  any reason but 0, and read an unknown one as "not looked at". Decide the same
  for `Code max=17`.
- **W7. An ask over the session's message limit** does not leave and the session
  stays, but the error is not `ErrNotSent`. O would ask for its status for ever.
  Daemons use 1 MiB, so it cannot happen with the settings of today.
- **W8. The expected parents are revisions without an identity.** A caller that
  works with handles, as NFS does, names a directory and has to turn it into a
  path. If another directory of the same revision stands there by then, the
  request passes and the file lands in the wrong one. Fine for callers that mean
  paths. For handles, `OriginalRequest` needs the expected parent objects, and
  that is a new version of the request. By reading only
  (`fsservice/transaction_planner.go`, `staleExpectation`).
- **W9. A does not know who asks.** Every admitted node may cancel, retire or close
  the session of any principal; O is trusted for that. The API also allows an
  administrator to ask, and the wire cannot say so. Accept it in the text.

## Before a key offers the bit

1. Decide: is A or O the origin of O's request? Write it in Transactions, part 3.
   If O: add the operation to kinds 40 and 43.
2. Have the kinds for the phases, the barrier and the holder's copy ready under
   the same bit, or say that they get their own.
3. Say in the spec that kinds 40 to 46 may change until the bit is offered.
4. Decide W6, W8 and W9. They are format questions.
5. Cure W1 and W2, and write one rule for O: only an answer that passes the check
   and is `REJECTED` or `ABORTED` means "no effect", with the limit of W3.
   Everything else is unknown: a refusal, a cut session, a send error, silence.
6. Write the switch down. My proposal: every node runs a version that knows the
   bit; stop all nodes; set the key on all; start all; check that every pair has a
   session. An operator sees no reason at the node that dials, only a refused
   connection, so the text must name that sign. Way back: the same with the key
   removed, and open transactions then stay unanswered until it is set again.
7. The open points of the last round still hold: N2 to N5, and the list in
   `REVIEW-r15-resume-3.md` on branch `r15-review-3`.

## Checks

| Check | Result |
| --- | --- |
| My attacks (15 tests) | pass; three of them document W1, W2, W5, W6 and W7 and must change with the cure |
| 26 mutants of the new gates and checks | 25 killed; the survivor lets a node offer features 1, which the greeting's reader refuses anyway |
| `tools/quickset.py`, my tests against `17feb177` | PASS (171 s, lint included) |
| The author's runs, race and full suites | not run, by the rule |

## Verdict

PASS.
