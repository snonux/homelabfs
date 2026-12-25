# Cross-volume transactions, part 4: decisions on the request wire

> **What:** five decisions behind control kinds 40 to 46 (task r15). **When:** before
> a slice sends or serves them. **Sections:** one per decision. The bytes are in
> [Normal-format](../Normal-format/02-control-async-release-transition.md#transaction-request-bodies-r15).

*Decided 2026-12-24 under the owner's delegation; the owner may override.* Nothing
offers feature bit 2, so kinds 40 to 46 may still change. From the first key that
offers it, a change needs another bit and another switch of all nodes.

## 1. O is the origin, and the ask carries its operations

The node that takes a request is the durable origin of all its phase grants, as
[part 1](01-placement-api-identity-ordering.md#application-interface) and the
[phase rule](03-sn20-schemas-sn23-phases.md#the-phase-rule) demand and
`origintxn.Request` has it. An origin declines a grant of an operation it does not
own (`origintxn/origin.go`), so the ask names them:

- `TransactionExecute` has one `Operation`, for every phase of the request.
- `TransactionSession` has `Operations`. REGISTER: the session's, then one for each
  volume of the authority in its order, for the affinity (unused if that stands).
  RETIRE: one for the floor if `Through` is set, then one for the tombstone if `Close` is.
- Cancel and Status have none: they start no record.
- O owns an operation before the ask leaves and for the rest of its launch, and
  repeats an ask with the same ones. The origin is the header's `Sender`, never a field.
  For a known ID A goes on with the first origin and operation.

**The other choice**, A as origin of O's request, needs no operation, no phase traffic
between A and O and one journal less at recovery. It costs the rule of part 1: O would
answer COMMITTED with nothing on its own disk, the only durable copy would be A's, and
each request would need B. The model and the phase rule would need a new proof.

## 2. An unknown refusal is an unknown outcome

A reader takes every `Reason` but 0. One it does not know means the same as
`NO_SERVICE`: the ask was not looked at, the outcome is unknown, the session goes on.
Reason: ending the session would stop replication because of one ask. `Code` stays
closed at 17: a code comes with an outcome that O reports as proven.

**The rule for O.** "No effect" is only an answer that passes `CheckTransactionAnswer`
and is REJECTED or ABORTED. All else is unknown: a refusal, a cut session, a send error,
silence. `ErrNotSent` speaks of this copy only. `ID_CONFLICT` speaks of O's bytes, not of the
ID. `UNKNOWN_ID` holds for the moment of the answer: it is "no effect" only if no Execute
of that ID can still be under way. A hands asks to its service in the order of arrival.

## 3. An expected parent can carry its identity

Yes, as request version 2: `OriginalRequest` gets an optional object for each parent.
Reason: a caller with handles, such as NFS, means a directory and has to send a path.
Another directory with the same revision can stand there by then, and the file lands in
it. The object has to be in the request, not beside it: the claim, a retry and a
recovery know the request's bytes only. Version 1 keeps its bytes and digests. Version 2
is legal in kind 40 and in `TxnClaim` only; v1 records, kind 3 grants and E2 refuse it.

## 4. What is still missing between nodes

| Missing | Carried by | Slice |
| --- | --- | --- |
| Phase grants (records 40 to 53) from A to O and to M | live DATA, as a kind 3 grant; the Authorizer's rule came with 4d-2, under feature bit 3. Choice, fragment, acceptances, selection and result had theirs | 4d-2 |
| The barrier's question to a cache domain on another node (`TxnID`, domain, changed objects and names) and its evidence | two new control kinds | 7 |
| The holder's sealed copy: the question, the frames, then their count and digest | frames as historical DATA, two new control kinds | 9: a restart of A asks for it; 10 uses it for a takeover |

None of them changes 40 to 46 now: each names a transaction or an authority of its own and
answers none of these asks. All belong to feature bit 2: no key offers it before they
exist. A transaction service that accepts an origin other than A is part of slice 9.

## 5. The switch of all nodes to features 7

1. Bring every node to a version that knows all of bit 2. Nothing changes yet.
2. Stop all nodes. Set the key on all. Start all.
3. Check that every pair has a session before the first request.

Reason: 7 and 3 are never lowered to each other, so no order keeps every pair connected.

- **Half done** looks like a partition: a pair that differs has no session, in either dial
  direction, and never a wrong one. If A differs from B, A admits nothing that needs B. The
  dialer sees only a refused connection. The slice with the key must log both feature values.
- **Way back** before the first session record: the same steps with the key removed. After it, a
  daemon without the key must keep the closure gated, because floors, tombstones and open
  claims must go on refusing or answering their IDs. The way on is to set the key again.
