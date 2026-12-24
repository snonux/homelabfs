# Review of mb5-authorizer: the look before each stop

Reviewed: `mb5-authorizer` at `f49a17fa` (the cures of C1 to C4) and, with one look,
`mb5-fd-freebsd` at `a9028d98`. Tests: `mb5-review-authorizer-tests` (`41a6ebb6`), on top of
`f49a17fa`. Report only, no code changed.

| Slice | Verdict |
|---|---|
| `mb5-authorizer` | **PASS with conditions.** C1 to C4 are met. It can merge, because no process uses the broker. D1 and D2 before the broker process |
| `mb5-fd-freebsd` | **PASS.** No check is weaker |

## The questions in short

| Question | Answer |
|---|---|
| Can a stop go out after a look refused? | No. 64 patterns of yes and no, with a kill after every 1, 2, 3, 5 or 8 writes: never without a yes directly before it, and never more than three |
| Refusal or crash between two stops | No further stop in that process. After a restart the broker looks again, and a yes allows the next one. The spec says so |
| Between the look and the signal | Two writes (state, audit) and the call lie between. What changes there is not seen; no look can close that. A crash there counts the attempt and sends nothing |
| The guest ends by itself in between | With a counted attempt: COMPLETED, and the exit is true. Without one: UNKNOWN, no proof |
| Can it be COMPLETED, or give a proof, although a look refused? | **Yes (D2).** For the exit that is right. For a view that the look has just placed elsewhere it is not |
| Can a refused request block a guest for good? | Not for good, but too much: it revokes the launch of a guest that nobody was allowed to stop (D1), and it blocks until the same request comes again (D3) |
| A wrong word in `loaded_cluster_sha256` | At worst an unplanned interruption, no false proof. A wrong `mounts` is worse; see below |

## Conditions, before the broker process uses it

### D1. A request that was refused each time still revokes the launch

The look stands before the tombstone, but `allowed` leaves it out once the 120 s are over, and
`guard` then writes the tombstone, only so that `stop` can end the operation UNKNOWN.

1. The broker accepts a request and is killed before the tombstone.
2. The inventory changes. The same request comes again, once or often: refused, nothing written.
3. After 120 s it comes once more: tombstone, then UNKNOWN. No stop was sent.

The guest runs on, but its launch is revoked. When it goes down next, it cannot start without a
recovery grant, which no command gives yet. Without this request any launch would have been
permitted. `TestKnownGapARefusedRequestRevokesTheLaunch` shows it for a kill after each of
the first three writes. The author's test looks at the tombstone only before the 120 s end.

**Fix:** at ACCEPTED and after the budget go to UNKNOWN directly, without `guard`. The record
format has to allow UNKNOWN with revision 0 and no attempt: `opState.valid` refuses that today.

### D2. The proof is signed for a view that a look has placed elsewhere

`covers` refuses a request for a view that is not in this guest, because "its proof would close a
view that lives elsewhere and goes on". After a first signal such a refusal prevents only the next
stop. Nothing looks before `sign`.

1. The inventory names view V in `hfs-test0` by mistake; it is in `hfs-test1`. The first stop goes out
   and its reply is lost.
2. Somebody corrects the inventory. The next look refuses: "view V is not in this guest".
3. `hfs-test0` goes down. The broker signs a proof that names V, and the takeover's own verifier
   accepts it. V's clients go on in `hfs-test1`.

`TestKnownGapAProofForAViewThatALookPlacedElsewhere` shows it with the real inventory source and the real
verifier, also for a stop that works at once, where there is no second look at all. The broker
has the contradiction in its own audit and signs all the same. This is the one way here
to two writers; the rest only interrupts.

**Fix:** look once more before the observation becomes a proof, and end UNKNOWN if that look refuses. The guest is
down then and its launch revoked, so nothing is lost but the proof; a new request
under the corrected inventory can ask for it. I did not check whether the helper answers
for a guest that is already down.

## Remarks, no condition

- **D3. An open operation needs somebody.** A refused operation stays open until the same bytes come again
  under the same plan, also years after its 120 s. Until then no launch of the guest and no other
  request is possible (`TestARefusedOperationBlocksUntilTheSameRequestComes`). The runbook says so
  ("Plans while an operation is open"), and it always ends. Refusals make it likelier: whoever is refused
  goes away. Best let the broker process end operations by itself whose time is over; it has the bytes.
- **D4. The look has no time limit of its own.** It gets the caller's context and not the deadline. An
  Authorizer that hangs holds the broker's lock, and with it `CheckLaunch`. Nothing is stopped by that.
  Give the look the rest of the budget when a real Authorizer comes.

## A wrong word in the inventory, at worst

| Statement | If it is wrong and nobody notices |
|---|---|
| `loaded_cluster_sha256` | A daemon still serves a volume that was taken out of the file. The stop interrupts it, though the plan does not name it, and it may have been the only copy of unsynced history. **No takeover gets a false proof:** a request for a volume outside the cluster file is refused |
| `own_volumes`, `etcd_members`, `workloads`, `complete` | The same: something unplanned stops, at worst the etcd majority |
| `mounts` | **The worst.** A view that lives elsewhere counts as closed (D2 without the correction). The broker cannot notice it |

`loaded_cluster_sha256` must always equal `cluster_sha256`, so whoever copies the line above is never
contradicted. Two values that the person reads off would be harder to get wrong: the start of the
oldest daemon and the last change of the file. The broker could compare them.

`stated_by` and the digests in the audit of each stop make a wrong word traceable, as C2 asked. The evidence
fits: 183 bytes for the longest name, 72 left for the authorization.

## C1 to C4

- **C1** met: a resumed request is looked at before the tombstone and before each stop.
- **C2** met: each "stop signalled" names inventory, cluster file, person and authorization. A yes
  without evidence is a refusal.
- **C3** met: every enrolled guest once, complete, no identity twice. A UUID in capitals is no
  way around it: `ParseUUID` takes only the usual spelling.
- **C4** met as far as a statement can.

The author has turned my three known-gap tests round already. They ask the opposite of before, not less;
the control and the test of the wrong guest are unchanged in what they ask.

## `mb5-fd-freebsd`

- **The simulated host.** On Linux each stub runs what it ran before. The FreeBSD branches use the real `lockf`,
  `sha256` and `ps`, so they check more there. `processes()` could hide a leftover if `ps` showed no
  environment, but `TestCleanupWaitsForTheSupervisor` fails then: it must find the supervisor first.
- **The replacement that stopped early** (my F3). I killed the new script before each of its four `mv`: the
  installed programs stay, every file arrives whole, and the block is gone after a second run. After a
  break in the middle that run needs **another** evidence folder, because the first one says "is there:
  stop". One sentence in the runbook would help.

## Checks

| Check | Result |
|---|---|
| My 5 tests in `fencebroker` and 1 in `collateral`, with `-race` | pass |
| Mutation: a signal that ignores the refusal | my tests fail, as they should |
| The new runbook script, killed at each `mv` | as above |
| `python3 tools/quickset.py` on `41a6ebb6` | running when this was pushed |

Two tests hold today's gaps (`TestKnownGap…`, D1 and D2). They fail when a gap is closed; then turn them
round.

Not run: the full suite, anything on f3 or on FreeBSD, the author's own runs.
