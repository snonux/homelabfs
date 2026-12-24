# Review of mb5-authorizer: the look before each stop

Reviewed: `mb5-authorizer` at `f49a17fa` (the cures of C1 to C4) and, with one look,
`mb5-fd-freebsd` at `a9028d98`. Tests: `mb5-review-authorizer-tests` (`b5beb9a4`), on top of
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
| `python3 tools/quickset.py` on `b5beb9a4` | PASS, 252 s, lint included |

Two tests hold today's gaps (`TestKnownGap…`, D1 and D2). They fail when a gap is closed; then turn them
round.

Not run: the full suite, anything on f3 or on FreeBSD, the author's own runs.

---

# Second part: the recorded stop

Reviewed: `mb5-recorded-stop` at `6366861c`: the text "Recorded stop" in `docs/spec/Fence-store.md`,
`Broker.RecordedStop` and `VerifyRecordedStop`; compared with the takeover specs of `ad5-t2-specs` at
`cb4a0a56`. Tests: `mb5-review-recorded-stop-tests` on top of `6366861c`. Report only.

**Verdict: PASS with conditions.** I found no answer that is false about L. It can merge, because nothing
calls it. E1 to E4 before a node relies on an answer. The cures of D1 and D2 were not pushed when
I wrote this.

## The questions in short

| Question | Answer |
|---|---|
| Can the answer be true for L and still mislead? | Yes: about views (E3), about which launch L is (E4), and about the guard's continuity (E2) |
| Another view of the same guest | It ended too, but no answer says so, and nothing refuses a node that assumes it (E3) |
| A view moved after the stop, D2's case | The answer repeats the views of the first request for good. The broker looks at no inventory here (E3) |
| A daemon's launch taken for a guest's | Refused if the incarnations differ, which is right. The text does not say that L is a guest's launch (E4) |
| Store and copy put back together | The floor notices it only until the new history is longer than the lost one (E2) |
| No answer ever again after one settled incident | **Not bearable as it is (E1):** the harmless incident that the runbook repairs ends all answers, also about later stops |
| Does the text agree with the takeover specs? | In the aim yes. Seven differences, listed below |

## Conditions, before a node uses it

### E1. One settled incident ends all answers of a guest, and the rule counts the wrong thing

1. The broker is killed between the tombstone and its copy: an ordinary kill, and nothing relied on
   the write. The runbook lets a person finish exactly this one.
2. The same request comes before the repair, as after any restart: `ErrIncident`, and an incident in the audit.
3. The write is finished, the request comes again and COMPLETES. The first proof verifies.
4. No recorded stop is given for this launch or for any later one of this guest. The audit only grows, so there
   is no way out but a new store, key and guests.

`TestKnownGapOneSettledIncidentEndsAllAnswers` shows it for this launch and three later ones. If nobody
asks between 1 and 3, all answers come. The price: a second attempt that needs the record is
`WAITING(close:<node>)` for good, and accept-loss cannot approve a missing exclusion away.

The rule is also too weak: an incident that only `RecordedStop` or `CheckLaunch` met is written nowhere, and after
the tombstone is put back the answers go on
(`TestKnownGapAnIncidentThatNoRequestMetIsForgotten`).

**Fix:** let only an incident count that was recorded **after** the COMPLETED of L's stop. The supervisor saw
that stop end under records that agreed again. For an incident after it the refusal is right
unless it was the interrupted write (`ErrInterrupted`), which the audit could name. A damaged store is no case
for this rule: the runbook gives up such a store as a whole. And say in the text that only a request
records an incident.

### E2. The floor misses a store that was put back, once the new history is longer

The text says that the floor notices store and copy put back together. `follows` accepts **any**
higher revision:

1. L stopped (revision 1), launch M granted (2), M stopped (3). The node accepts "M ended for good", floor 3.
2. Store and copy are put back to revision 2. M is permitted again.
3. Two more grants: revision 4. The node accepts the next answer about L.

`TestKnownGapTheFloorMissesALongerHistory`: L's answer is still true, but M, which this node holds for ended
for good, may run. Before step 3 the floor refuses, as the author's test shows.

**Fix:** at least the text: the floor sees a put-back guard only while its revision is not higher.
Better, let the answer carry a digest over the revocations in their order and their number; the node then sees that one
is missing. The way of T2 (the present tombstone without its grant is the attested one) sees it too, but refuses
after each further stop.

### E3. The views are the first request's, and nobody compares them

`VerifyRecordedStop` returns the first request, "whose views ended with the launch". Two holes:

- **A wrong or corrected view.** The views rest on what a person said before the first stop. If
  the inventory was corrected since, the answer still repeats the wrong view
  (`TestKnownGapARecordedStopRepeatsAWrongView`, with the real inventory). D2 makes one proof wrong; this
  makes it wrong for every later attempt. The cure of D2 does not help when the correction comes after the proof.
- **A view that the proof does not name.** For a first proof `covers` refuses it. Here the node has no place to say which
  views it means. "With all that ran in it" invites it to assume the rest, and `Exclude` in
  `fullrestart` already does: it marks the cache domains of this route as covered without looking at a view.

**Fix:** give `VerifyRecordedStop` the views that the node wants to close, and refuse any that the first request
does not name. In the text: the views are the first inventory's word and the broker has not checked them
again; the attempt compares them with its own inventory; and a view that is registered again after the stop,
elsewhere or in a later launch of this guest, has not ended.

### E4. The text does not say whose launch L is

L is a **guest launch** here (node, incarnation and launch UUID, drawn by the guard). The route
`guard-recorded-stop` excludes a predecessor launch, which is a **daemon launch** (node and the incarnation that
`cluster.Start` draws). They are equal only if a person typed it so. The broker refuses a daemon's incarnation, so
nothing false comes out. But a node that got its yes for the guest launch must not take it for a
daemon launch without the join record of T2, which does not exist. Add it to "may not conclude".

The section "Collateral inventory" on this branch still says that a daemon that started again has a new
incarnation and is noticed. T2 has corrected that: it is not noticed.

## Differences from the takeover specs (`cb4a0a56`)

The T2 texts are part 8, "The guard after a recovery launch" (**G**) and "A proof belongs to one
attempt" (**P**). The first three are shown by `TestAnswersThatTheTakeoverSpecsRefuse`.

| # | T2 | Recorded stop | Which should hold |
|---|---|---|---|
| 1 | G: a higher revision only if nothing but recovery launches was added; one more revocation is no continuity | A later stop of another launch changes nothing about L | Recorded stop: L is still revoked, and the broker says so itself. G needs its rule, because there the node reads the tombstone alone. G should name the recorded stop as the way after a second stop |
| 2 | P: the operation **that revoked L** is COMPLETED, and one that ended UNKNOWN gives no record | Some COMPLETED operation on L; the revoking one may have ended UNKNOWN | Recorded stop: the end was seen. Reword P |
| 3 | G: an attested tombstone that held a grant is no continuity | Accepted. It arises when a recovery launch is granted while L's stop is UNKNOWN | True about L. But a later launch was then granted **before** L's end was seen, which the route in part 4 excludes by its words. Decide it in one place |
| 4 | P: verified for the new **promise** | Bound to run, attempt and nonce; no promise in it | Either is enough if an attempt has one promise. T2 must say that the attempt's UUID stands for it, or the question carries the promise's digest |
| 5 | P: a new attempt takes over nothing that the old one **proved**, no attestation | The node needs the first attestation, checks it and takes its views | The texts contradict each other. The recorded stop needs the old proof as a part; T2 has to allow exactly that, without the views (E3) |
| 6 | Join record between guest launch and daemon launch | Not mentioned | T2 (E4) |
| 7 | G: store and copy readable and equal | The text says "the records agree". The code compares the copy only if the broker was built with one (`WithCopy`) | T2: name the copy in the text, and let the broker process refuse to run without it |

They agree on this: the first check stays strict; a guest already stopped is not stopped again; a stop that ended
UNKNOWN, or that nobody watched, gives nothing; and no step without the broker's answer. Part 9 of T2
says that a recorded attestation "still verifies" after a recovery launch, while this branch says that
`Current` stays strict. Both are meant, for different checks; one sentence should say so.

## Remarks, no condition

- **A new enrolment ends all answers too.** Another allowlist, such as for one changed guest configuration, refuses
  every earlier stop. That is the safe side, but a closure that waits for such an answer then waits for good.
  The runbook should say: no new allowlist while an attempt is open.
- "Accepts it once" and "keeps the nonce on disk" are the caller's duty; the function cannot see it. The slice that asks has to
  test both.
- What I tried in reading and found sound: the answer is signed under a context of its own, no attestation verifier takes it, and
  the question is repeated whole. An open operation of a later launch only delays the answer.

## Checks of the second part

| Check | Result |
|---|---|
| My 5 tests, with `-race`, twice | pass |
| `python3 tools/quickset.py` on `6903b4f7` | PASS, 268 s, lint included |

Four tests hold gaps (`TestKnownGap…`: two for E1, one each for E2 and E3). `TestAnswersThatTheTakeoverSpecsRefuse`
holds differences and no gap.

Not run: the full suite, anything on f3 or on FreeBSD, the author's own runs.

---

# Third part: the cures of D1 and D2, and the whole branch

Reviewed: `mb5-recorded-stop` at `f8b768ec` against `64e60e20`: a refused stop revokes nothing, a look before
the proof, `EndExpired`. Tests: `mb5-review-recorded-stop-tests`, with `f8b768ec` merged in. Report only.

**Verdict: PASS for the merge of the whole branch.** D1, D2 and D3 are closed. No daemon and no command calls the new
code. Conditions **before the broker process runs** (mb5 step 8): F1 and F2. E1 to E4 of the second
part are not cured, and stay conditions before a node uses a recorded stop.

## The questions in short

| Question | Answer |
|---|---|
| A guest left running **and** counted as stopped | Not found. A state with guard revision 0 holds no attempt, no proof and no recorded stop, and every stop follows the tombstone |
| Stopped **and** unable to start | Not found. A guest that was sent a stop is revoked, and a recovery launch can be granted as soon as the operation ended. That grant has its own price (F1) |
| Does an older store open? | Yes; the author's three stores of `f49a17fa` show it. The other way round no, see the remarks |
| A kill between the last look and the signature | The restart looks again. Only bytes that are stored already are completed without a look |
| A look that refuses for ever after a real stop: who ends that | The **operation** ends at once, UNKNOWN, and does not block the guest. The **missing proof** is ended only by a person: a right document and a new request, before any recovery launch (F1) |

`TestNoKillAndRefusalMixUpAStop` goes through 2592 combinations: a kill at each write, a second kill in the repeat or in
`EndExpired`, and a refusal at one look or at every look from there on. Afterwards nobody comes but `EndExpired`. In each
one a guest that is counted as stopped is down and revoked, a guest that was sent a stop is
revoked, nothing stays open, and the guest has a way to start. The test fails with a mutant that forgets the
tombstone at the end, and with one that does not write it.

## Conditions, before the broker process runs

### F1. After a refused proof, a recovery launch loses the proof for good

1. The guest went down by the stop. The look before the proof refuses, for example because the document is
   being corrected. UNKNOWN, no proof.
2. Somebody wants the guest back. `AuthorizeRecoveryLaunch` asks only for a tombstone and no open operation,
   and grants without a word.
3. The guest runs in the new launch. The inventory names that one, so each request about the old launch is
   refused ("was looked at in another launch"). The helper also reports a replacement. A recorded stop
   needs a COMPLETED stop, so there is none either.

`TestKnownGapARecoveryLaunchLosesTheProofForGood`. A takeover that needs this proof then waits for good. That is safe,
but nobody ends it. Before this change such a stop had ended COMPLETED, so the new look makes the case more frequent.
The text says that the chance "ends with the next start of f3"; it ends with the next launch of this
guest as well.

**Fix:** correct that sentence, and give the runbook a step: after an UNKNOWN whose reason is "the guest ended, but the
look before the proof refused", first the right document and a new request, then the recovery launch.
Better, the broker refuses the grant while the last operation on the revoked launch ended with this reason and none
COMPLETED, unless the authorization says that the proof is given up.

### F2. An operation that started in the future never ends

`over` compares with the stored start only upwards. If f3's clock was ahead when the request came, the broker was killed,
and the clock was put right, the operation is not over until the wrong time is reached. Meanwhile
every launch of the guest is refused, `EndExpired` reports nothing, and the same request sent again would observe
until then. `TestKnownGapAStartInTheFutureNeverEnds`: 30 days later still open.

The gap is older than this change, but the text now promises that the broker ends every operation by itself.

**Fix:** an operation whose start is later than now is over. That can only end it too early, as UNKNOWN,
and sends nothing.

## Remarks, no condition

- **A recorded exit waits 120 s for nothing.** `EndExpired` leaves an OBSERVED operation alone until its time is over. Its proof
  could be signed at once after a restart; later the authorization may have run out, and the look then refuses a
  proof that was right. Complete OBSERVED before looking at the time.
- **The one state that waits for a plan** (OBSERVED, plan removed) could end too: without stored bytes, UNKNOWN loses only the proof.
  After a new allowlist the old plan does not help, since `bind` refuses the digest. Then nothing ends it.
- **A look without an end** still holds the broker's lock (D4), in `EndExpired` for all three guests. Whoever calls it gives
  the context a deadline; with that, the others are ended.
- **An older `hfs-fence` beside the new broker** calls a state with revision 0 `ErrCorrupt` (by reading). It then refuses the
  launches of all three guests, and the runbook would call that a damaged store, for which "there is no
  repair". Add to the runbook: replace all installed copies in one step, and rule out an old
  build before the store is given up.
- The bytes stored just before a kill are handed out after the restart even if the document was corrected in
  between. The same can happen a moment after a normal answer, so it is no new hole. The text says so.
- The new list of duties in `docs/design/Takeover-in-the-daemon.md` is right and useful. Duty 4 has the limit of
  E2: the floor does not see a store that was put back once its new history is longer. The views (E3) and whose
  launch it is (E4) are missing there.

## Checks of the third part

| Check | Result |
|---|---|
| My new tests and those of the second part, with `-race` | pass; the gaps E1 to E3 are still there |
| Merge with `main` | `main` is contained in `f8b768ec`; no conflict |
| `python3 tools/quickset.py` on `f9d03220` | PASS, 281 s, lint included. It notes four tests that are gone since `main`: my gap tests of C1 to C4, turned round by their cures. The merge has to say so |

Not run: the full suite, anything on f3 or on FreeBSD, the author's own runs.

---

# Fourth part: the recorded stop, second version

Reviewed: `mb5-recorded-stop-2` at `cbc2a34f` against `f8b768ec`: the cures of E1 to E4 and the decisions on the seven
differences; compared with the takeover specs of `ad5-t2-specs` at `3a6113ec`. Tests:
`mb5-review-recorded-stop-2-tests`, with my tests of the third part merged in. Report only.

**Verdict: PASS with conditions.** It can merge: nothing calls it, and no answer that I got is false about L
itself. H1 to H4 come before a node relies on an answer, F1 and F2 before the broker process runs.

| Earlier finding | State |
|---|---|
| E1 | cured for an incident before L's end. An incident that the runbook settles **after** it still ends all answers: H1 |
| E2 | **cured.** The chain holds; what a node may keep as its floor needs one sentence: H3 |
| E3 | cured where the inventory names the right launch: H4 |
| E4 | cured |
| F1, F2 | open, and both fit into this branch (below) |

## What the author asked for first

**The digest chained over the audit records holds.** `TestOnlyAnUnrecordedRevocationEscapesTheFloor`: the broker is
killed at any write of a later stop and at any write of its end, a node asks, store and copy are put back to each earlier
moment and grow past the floor. In 38 answers no stop with a proof was lost unnoticed. Exactly one thing
escapes: the revocation of a launch whose stop ended UNKNOWN, if two kills lost **both** of its audit
records (GUARDED and UNKNOWN). No answer had said anything about that launch. So the text's "the store still held
everything that the node had accepted before" is right for answers and proofs, not for the guard named in them.
Say so, or write the missing audit record before the next answer.

**The comparison of the views** has one hole when the inventory names another launch: H4.

## Conditions, before a node relies on an answer

### H1. A settled incident after L's end still ends its answers for good

1. L's stop is COMPLETED, and the answers come.
2. A recovery launch is granted. The broker is killed between the tombstone and its copy.
3. The operator grants again, as after any kill. The broker refuses, and now **records** the incident. Before this change
   only a stop request did.
4. The write is finished by the runbook, and the grant works. L never gets an answer again.

`TestKnownGapAnInterruptedGrantEndsTheAnswers`. By the new table nobody can end that by a proof: "the owner
gives the volume up, and the lab starts with a new store, key and guests". That is far too dear for one kill in a
window that the spec itself expects, and the moment is the usual one: a grant follows a stop.

**Fix:** the interrupted write is no incident of this kind. `InspectCopy` tells it apart already (`ErrInterrupted`: the copy
is exactly one revision behind, its predecessor, and no record relies on it). Let `met` and `refused` ask it and record it as
refused, not as an incident.

### H2. A later launch that ran before L's end was seen is forgotten once it is stopped

1. L's stop ends UNKNOWN. M is granted and runs.
2. M is stopped, COMPLETED. Its revocation takes the grant out of the tombstone.
3. A new request about L COMPLETES. The tombstone holds no grant, so the broker answers about L.

`TestKnownGapAStoppedGrantIsForgotten`. The text says "no later launch was allowed before", and part 4 wants the end seen
"before any later launch of that guest was granted". Neither holds here. That L ended is still true, as far as the
supervisor's word goes, so this breaks the decided rule and closes nothing false.

**Fix:** ask the audit, not the tombstone: no `EventRecoveryLaunch` of this VM between the first revocation of L and the
COMPLETED on it. A grant without its audit record allows nothing, so none is missed.

### H3. A floor with the guard of a proof and the history of an older answer misses a lost proof

Duty 4 lets the node keep "the highest guard, with the history", and "of an attestation the guard alone". A node that
accepted an answer and later a first proof can read this as the highest of each. With a history in the floor the
broker does not look for the proof:

1. Answer at revision 2 with its history. M's first proof at revision 3 replaces only the guard.
2. Store and copy are put back to revision 2 and grow to 4. The answer about L comes, and M may start again.

`TestKnownGapAMixedFloorMissesALostProof`. With the guard alone the broker sees it.

**Fix:** in duty 4 and at `codec.Floor`: a floor is **one** accepted thing as a whole. After a first proof it is that guard
with an empty history. Better, two functions that make a floor from a proof and from an answer, and no
other way.

### H4. The inventory may name a launch that never was

If the inventory names L, the views must be the same. If it names **any** other launch, only the views of L that it lists
are refused. The broker does not ask whether that launch was ever granted:

1. The document of L places a view elsewhere, or leaves it out. With L's name in it, there is no answer.
2. With one wrong digit in the incarnation it is "a later launch" that says nothing about the view. The answer comes, and
   the node's own check passes too.

`TestKnownGapAnInventedLaunchHidesAView`.

**Fix:** the broker knows better. A guest with a tombstone can only have been looked at in a revoked launch or in one whose grant
is in the audit. Refuse any other name.

A limit remains that belongs in the text: a document that still describes L, although a later launch has run since, is
believed (`TestAnOldInventoryIsBelieved`). The operator has to look anew after each grant.

## F1 and F2: do they fit into this branch?

**Yes, both.**

- **F2** is one condition in `over`. I tried it: of all tests below `internal/fencebroker` only my gap test fails, as it
  should. Leave a margin, so that a small correction of the clock ends no running stop: over is also a start that lies
  more than `TotalBudget` ahead. `stop` should ask `over` too.
- **F1** is half there: the runbook now forbids the grant while the stop before is UNKNOWN. Two things are missing. In "Looks
  and ends" the chance still "ends with the next start of f3"; it ends with the next recovery launch as well. And the broker
  should refuse that grant unless the caller says that the proof is given up. Nothing outside tests calls
  `AuthorizeRecoveryLaunch`, so a further argument costs nothing now. With that, H2 can arise only by such a decision.

## The four proposed sentences

I have them as the assignment gives them; I found no wording on the branch. **All four are right, and `3a6113ec` says
the substance of each already.** Better adjust its text than add sentences.

| Sentence | Verdict |
|---|---|
| Guard continuity also holds after a second stop | Right. In part 8: "Recovery launches and further revocations of the guest do not matter to it" |
| An operation on exactly this launch is COMPLETED, even if an earlier one ended UNKNOWN | Right, with one addition: and no later launch was granted before that end was seen, by the audit (H2) |
| The question carries the digest of the new promise | Right: of the **stored bytes** of the promise. The broker only repeats it, so the node compares the whole question |
| `Current` stays strict | Right, for the first check. Every later one, also after a restart of the controller, is a recorded stop |

## What still differs from `3a6113ec`

| # | T2 | This branch | Which should hold |
|---|---|---|---|
| 1 | The later check has "the recorded attestation as first proof"; a new attempt gets that attestation from the broker and has to name its digest | No proof in the question; the answer names it | Branch. It is simpler, and nothing of the old attempt is taken over |
| 2 | **Any** incident of the guest in the audit is no continuity | Only one after L's end | Branch, with H1 |
| 3 | The floor is the highest guard | Guard and history | Branch. The guard alone was E2 |
| 4 | A signed answer below the floor is "evidence that no longer verifies" | The broker then signs nothing, so the node sees only a refusal, which is a wait | Branch. T2 should say that a refusal for the floor needs a person too |
| 5 | After an incident: `COLD` | Not even that, because `host-boot-succession` wants a continuous guard | Branch: part 4 says so itself |
| 6 | Nothing about views | Three lists compared | Branch; T2 needs a reference |
| 7 | "Without the promise in the answer" (a note on the code) | It has it | Update the note |

## Remarks, no condition

- `met` compares only with the last audit record of the VM. Two callers that meet differently worded incidents in turn write one
  record each time, and `EndExpired` comes every 10 s.
- A damaged record of one guest is recorded as an incident of each guest that is asked about.
- The payload changed under the same version 1.0. That is right only because no answer was ever given outside tests.

## Checks of the fourth part

| Check | Result |
|---|---|
| My 6 new tests and those of the earlier parts, with `-race` | pass; the gaps H1 to H4, F1 and F2 are there |
| All tests below `internal/fencebroker` with the cure of F2 (without its margin) | only the gap test of F2 fails |
| `python3 tools/quickset.py` on `add8d032` | PASS, 325 s, lint included. Its four notes about removed tests are those of the third part |

Not run: the full suite, anything on f3 or on FreeBSD.

# Fifth part: the last look before the merge

Under review: `mb5-recorded-stop-2` at `d67adef4` and its further commit `be656e3e`. Tests: branch
`mb5-review-last-look-tests` at `d2cb6259`, file `internal/fencebroker/last_look_attack_test.go`. J1, J2a, J2b and the further commit are in
`REVIEW-mb5-before-run.md`, second part. No product code was changed.

**Verdict: PASS for the merge.** H1 to H4 are cured. Two conditions come due later:

| | Condition | Due |
|---|---|---|
| K1 | A refusal says whether the guest is down and the operation open; the comment of `Submit` too | before the broker process answers a caller (step 8) |
| K2 | `Current` refuses what part 8 says the first check refuses | before a node relies on a first proof |

## H1 to H4

| | Result | How I know |
|---|---|---|
| H1 | cured | Without the cure two tests fail. A copy that was put back is still an incident |
| H2 | cured | The attested revision must be that of L's revocation. That is better than my proposal: it needs no audit record, so no kill can lose it |
| H3 | cured | Only an answer or a proof as a whole makes a floor; the fields are private |
| H4 | cured | An inventory that names a launch nobody granted is refused. The limit of an old inventory is in the text |

I took each cure out again, one at a time (overlay, not in any branch). Each time at least one of the tests that were turned round fails.

**`eventOf`.** An interrupted write is the store exactly one revision ahead, with the earlier revocations kept and no
record relying on it. I removed the ordinal, a state, a request, an audit record and the proof beside such a write
(`TestNoDamageHidesBehindAnInterruptedWrite`): nothing is permitted, and no recorded stop is given after the
write was finished by hand. One narrow rest, no condition: `InspectCopy` does not read the ordinal. A lost
ordinal that is met while a write is interrupted is recorded as a refusal, and as an incident only when it is met
again after that.

## K1. The error does not say that the guest is down

This comes with the cure of J1. A normal request can now stop the guest and return an error.

1. `Submit` revokes the launch, stops the guest and records its exit.
2. The look before the proof refuses. `Submit` returns `ErrCollateral` and an empty `Result`.
3. The same request, refused before anything was done, returns **the same words** and the same empty `Result`.
   The comment of `Submit` promises only this case: "A refused request returns an error and leaves only an audit record."
4. A caller that believes it corrects the authorization, which makes a new request. That one gets `ErrConflict` until the
   old operation has ended.

`TestKnownGapTheErrorDoesNotSayThatTheGuestIsDown`.

- **Can a caller take it for done? No.** There is an error, no outcome and no attestation.
- **Can it loop? Not for good.** Each repeat is one look and one audit record. No
  further stop is sent, and the first repeat after the 120 s ends it (`TestACallerThatRepeatsComesToAnEnd`).
- It can be taken for "nothing happened". Nothing unsafe follows, only a person who is misled. Today nothing outside tests calls `Submit`.

**Fix:** an error of its own around the refusal, such as "the guest has ended, its proof is refused: send the same request
again", and the same for a refusal after the tombstone. Correct the comment.

## K2. The first check takes what part 8 refuses

Part 8, `t2-guard-continuity`: "An attested tombstone that itself held a recovery grant is refused." No code does that.

1. L's stop ends UNKNOWN. A person gives the proof up. M is granted.
2. A new request about L ends COMPLETED. Its tombstone holds M's grant.
3. The verifier with `Broker.Current` accepts this proof (`TestKnownGapTheFirstCheckTakesATombstoneWithAGrant`). It also does if M
   ran and was stopped before (`TestKnownGapTheFirstCheckTakesAnEndSeenAfterALaterLaunch`).
4. The later check, the recorded stop, refuses the same launch for good. So an attempt goes on with a close that it
   cannot confirm at its end.

The node cannot see this: the proof holds only a digest of the tombstone. The sentence is on `main` already, so the merge makes nothing
worse. **Fix:** `Current` asks what `completedStop` asks: no grant, and the revision at which the launch was revoked. Until then the *Code* note of
part 8 should say that it is missing.

## The seven tests that were turned round

The quick set names seven tests that are on `main` and gone here: `TestAnswersThatTheTakeoverSpecsRefuse`, now
`TestAnswersAsTheTakeoverSpecsDecide`, and six gap tests. I looked at the first one now. The six belong to findings whose cures I checked
in the third part and in `REVIEW-mb5-before-run.md`. The six gap tests of H1 to H4, J1 and J2b never reached `main`; they were turned round too, and I read each.
**None was weakened.** Each still makes the same situation and now asks for the opposite result. In `TestAnswersAsTheTakeoverSpecsDecide`, two cases stay accepted and the
third, a tombstone with a grant, is refused; that is what part 8 says. Some other tests now send a refused request twice, before and
after the 120 s, and still end with the same outcome.

## Part 8 against the code

The rest agrees: no proof in the question, the floor as one thing, incidents only after the end, no answer below the floor, and
who ends each wait. The seven differences of the fourth part are settled. Two remarks, no condition:

- Part 8 does not say that an interrupted write is no incident; `Fence-store.md` does.
- Its table "who ends it" has no row for a new allowlist; that of `Fence-store.md` has one.

## Checks of the fifth part

| Check | Result |
|---|---|
| My 8 new tests, with `-race` | pass; the three gap tests of K1 and K2 show their gaps |
| Each cure taken out, 7 variants | each fails at least one test |
| `python3 tools/quickset.py` on `d2cb6259`, which holds `be656e3e` | PASS, 249 s. Its seven notes are the seven tests above; the merge has to say so |
| Trial merge with `main` at `2b64b688` | no conflict |

Not run: the full suite, the author's own runs, anything on f3 or on FreeBSD.

# Sixth part: K1, K2 and the text of step 8

Under review: `mb5-k1k2` at `6e1a5033`. Tests: branch `mb5-review-k1k2-tests` at `4e4bcd44`, files
`internal/fencebroker/first_check_attack_test.go` and `internal/emergency/launchverify/first_check_attack_test.go`. No product code was changed.

**Verdict: PASS with conditions.** It may be merged. K1 is cured. K2 is cured in `Current`, but not in the second place that makes a first check.

| | Condition | Due |
|---|---|---|
| L1 | `launchverify` applies the rule of K2 too | before the daemon gets a broker store (W9), so before any launch evidence is accepted |
| L2 | A wrong request does not end an honest proof for good | before a node relies on a first proof |
| L3 | A later launch counts also if L was never revoked before | the same; one rule cures L2 and L3 |
| L4 | Five corrections in the text of step 8 | before its first slice is built |

## K1: cured

Each refusal inside an accepted operation has `ErrOpen`, and `ErrStopped` comes only after the end of the guest. The claim
"no stop was sent" for `ErrOpen` alone holds: `signal` returns a refusal only while no attempt is counted.

## L1. The launch verifier does not ask `Current`

The change in `verify.go` only follows the interface and is harmless. But the package comments there say it: it calls only `Check` and does
"guard continuity itself". It compares the guard with `ReadGuard` and asks for neither a grant nor the revision.

1. A tombstone exists. A later launch M is granted.
2. L is stopped, COMPLETED. The tombstone still holds M's grant.
3. `Broker.Current` refuses this proof. `VerifyLaunchEvidence` accepts it (`TestKnownGapLaunchEvidenceTakesAnEndSeenAfterAGrant`).

This weighs more than it looks: outside tests, `launchverify` is the only code that makes a `codec.Verifier` at all. Nothing uses it in a real
run yet, because the daemon passes no store. **Fix:** a function over a `Reader` in `fencebroker`, used by `Current` and by `one`.

## L2. An honest proof can be refused for good

**Your three cases:**

| Case | Result |
|---|---|
| an UNKNOWN and a second request | taken. Also with a kill at each write of both requests, 120 pairs (`TestNoKillCostsAnHonestProof`) |
| an interrupted grant | refused for good, though it allowed nothing. It needs a proof given up before it, and the text says it. No condition |
| **a revocation without a launch** | **refused for good, though nothing was ever granted** |

The third case has two ways, both in `TestKnownGapAWrongRequestEndsTheProofForGood`. Each needs a person who writes a wrong identity into the request
and into the inventory. That is one mistake if one was copied from the other.

- **One identity wrong.** A request has L's incarnation but a wrong launch UUID, and ends UNKNOWN. The right request then finds L revoked by its
  incarnation, so it writes no revocation of its own. It ends COMPLETED, and `Current` says "not revoked". On `main` this proof is accepted, so this is new.
- **Both wrong, after an UNKNOWN of L.** The wrong request adds a revision. The right one is then COMPLETED at another revision than L's. This is new in `Current` as well.

Another request about L is refused, because its stop is COMPLETED. So the takeover waits for good. It is safe. If the wrong
request comes first and shares no identity, nothing is lost.

## L3. A first revocation that comes late hides the later launch

1. L runs. A wrong request creates the tombstone. Its proof is given up, M is granted, runs, and is stopped.
2. Only now somebody asks for L. L gets its first revocation at this revision, and COMPLETED at the same one.
3. `Current` accepts it (`TestKnownGapALateFirstRevocationHidesTheLaterLaunch`), although M ran before L's end was seen. That is what
   was decided against.

The host's helper stands before this: it supervises enrolled launches only. The broker itself does not see it.

**One fix for L2 and L3: count grants, not revisions.** Each revision is a grant or a revocation, so the grants up to the attested revision are that
revision less the revocations up to it. This number must be the number of L's own grant, or 0 if L was never granted. A
launch without a grant can only be older than the first tombstone. I tried this in `seenInTime` as an overlay: of all tests in `fencebroker`, `collateral` and
`filestore` only my two gap tests fail, as they should. `RecordedStop` also asks for the exact revocation at its beginning; that
has to go with it, or the first way of L2 stays there.

## L4. Step 8, the text

**Can the command that only shows change anything? No, as it is written:** no lock, no key, no `New`. But the text does not say how it reads, and a builder who asks a
`Broker` "what a run would do" writes an incident. Five corrections:

1. **It would hang instead of showing.** Without `-apply` it does steps 1 to 3, and step 3 waits without limit if a recorded exit is open. No
   Authorizer exists, so it waits for good in just the case in which a person wants to look. `-apply` has the same order: it waits in step 3 before it can
   refuse. *Say:* the showing command never waits and never refuses for the clock; it prints what a run would wait for. With `-apply` a
   recorded exit is refused before step 3.
2. **The recorded exit has to be looked for again under the lock,** before `New`. "The store checks once more" does not say so. One that came in between would start its 120 s
   with an Authorizer that can only refuse, and the proof would be lost.
3. **A lost plan blocks more than it has to.** Step 2 refuses if the plan of any open operation is missing. `EndExpired` needs a plan only for
   a recorded exit. So an operation without an exit would never end, and its guest never start, although the broker can end it
   (`TestWhatALostPlanCosts`). *Say:* only plans of recorded exits are required. `New` wants at least one plan, so that needs an answer too.
4. **A contradiction never closes.** "It ends when no operation is open" would hold the store for good beside records that contradict each
   other (`TestAContradictionStaysOpenForGood`), and then no guest starts, not only that one. *Say:* it ends when nothing is open that it can end, as the first slice does.
5. **Name the way of reading:** `filestore.Read` and `CheckRecords`, never a `Broker`. Damage that is seen without the lock counts only if it is still there
   with the broker stopped, as `Fence-store.md` says of every reader.

**Is a refusal at a recorded exit a dead end?**

- *In the first slice, yes, on purpose.* The exit stays, its guest is blocked, and expired operations of the other guests are not ended either. Nothing is
  lost, and without `Submit` no exit can arise. So the Authorizer and the flag that ends such an exit have to come before `Submit`. The text has this order; it should say that it is a must.
- *Afterwards, no,* because of that flag. One hole: if the **plan** of the exit is lost, step 2 refuses before the flag counts, and
  `EndExpired` cannot end it either, at any time. Either the flag covers this, or the text says that the guest stays blocked until the plan is back.

**The three decisions** (no start at boot, no limit on the wait, no way around an unsynchronized clock) are safe: each only keeps a guest from starting. Their price is that a guest with an open
operation stays down while f3 has no time source.

Remark, no condition: the test "not one byte or time of the store changes" should leave out the access time. Reading can change it.

## Checks of the sixth part

| Check | Result |
|---|---|
| My 6 new tests, with `-race` | pass; the three gap tests show L1, L2 and L3 |
| `python3 tools/quickset.py` on `4e4bcd44`, which holds `6e1a5033` | PASS, 202 s, lint included |
| Trial merge with `main` at `471c1164` | no conflict |

Not run: the full suite, the author's own runs, anything on f3 or on FreeBSD.

# Seventh part: L1 to L4

Under review: `mb5-l1l4` at `7ea0f14c`. Tests: branch `mb5-review-l1l4-tests` at `3e1898b4`, file `internal/fencebroker/grants_attack_test.go`. No
product code was changed.

**Verdict: PASS with conditions.** It may be merged. L1, L2 and L3 are cured, and so are the five points of L4. No proof passed that the rule
forbids. Two ways remain in which an honest proof is refused for good, and the text of step 8 has four small gaps.

| | Condition | Due |
|---|---|---|
| M1 | The same launch, granted again after a kill, does not lose its proof; or the runbook forbids the repeat | before a command authorizes recovery launches |
| M2 | The same for a launch that is granted again after another one | the same |
| M3 | `Fence-store.md` says what the count cannot see | before a node relies on a first proof |
| M4 | The four gaps in the text of step 8 | points 1 to 3 before the first slice is built, point 4 before step 3 is built with a wait |

## The count: can it come out too low?

**Not by a cut, a repeat or damage alone.** The number of all grants does not come from the audit. It comes from the tombstone, whose exact bytes the proof
names. The audit gives only L's own grants, and a missing one makes the rule stricter, not weaker.

`TestNoHistoryOfGrantsLetsALateEndPass` drives a broker through random stops, wrong requests, grants and kills, and keeps a list of its own of what was
granted. I ran 1500 histories once; 300 stay in the test.

| | 1500 histories |
|---|---|
| proofs that passed | 2228, none of them after a grant to another launch |
| proofs refused | 841, of them 106 only because of a grant that a kill had interrupted |
| refused proofs that pass after the last 1 to 11 audit records are cut off | none |

**One limit, no condition.** M is granted, M2, and M again. If the record of M's first grant is lost while it is the newest one, the rest looks like an honest M2, M, and M's
proof passes (`TestALostNewestRecordIsNotCounted`). A kill alone does no harm here: without its record that grant permitted nothing. It takes a store that was put back by one
record. The spec already says that a lost newest record cannot be noticed.

## The wider `RecordedStop`

**A shared identity speaks for nobody else.** The answer still needs a COMPLETED operation on exactly the launch in question, and that launch's own count. I tried a
revocation with L's incarnation and M's launch UUID. It is COMPLETED itself, and gives no answer about L or M (`TestAHalfRevocationSpeaksForNobody`).

## `FirstCheck` against `Current`

**The same answer in every state I made:** both are one function now. I compared the words for six launches in each history, and with each record missing or torn
(`TestTheTwoFirstChecksAgreeBesideDamage`). The only difference is wanted: `Current` also records an incident. A torn proof is not noticed by either; whoever verifies reads the proof itself.
`FirstCheck` sees a store that was put back only if its reader compares the copy, so `launchverify` must get a `filestore.Read` result. The comment says so.

## M1. A killed repeat ends an honest proof

1. M is granted and confirmed. Somebody grants M again, for example because the answer was lost.
2. A kill falls between the tombstone and its audit record. A third try succeeds. M runs and is stopped, COMPLETED.
3. The audit holds M's grants 1 and 3. Grant 2 counts as another launch's. M's proof is refused for good, though nothing but M was ever granted
   (`TestKnownGapAKilledRepeatEndsAnHonestProof`).

The rule before this branch accepted it. If the **first** grant is the one that was killed, nothing is lost.

## M2. M, M2, M

**The refusal is right.** M may have run before M2, and nobody can tell which end was seen. But the broker grants M the second time without a word, and from then on no proof about
M is accepted (`TestKnownGapAGrantThatEndsItsOwnProof`). A person finds out only when a takeover waits.

**Fix for both.** The smallest is one sentence in the runbook: *a launch is granted once; after an error or after another launch draw new
identities.* Better is that `AuthorizeRecoveryLaunch` refuses a launch with a recorded grant. I tried a change like that as an overlay. It closes both gaps, but at
least nine existing tests repeat a grant on purpose and would have to change. So I would take the sentence now, and the refusal together with the command.

## M3. What the count cannot see

It counts what was granted, not what ran. Two cases, both safe only by something else:

- **A guest started by hand,** past the launch guard. L's stop ended UNKNOWN, a launch that nobody granted ran and was stopped, and then L's late end passes
  (`TestALaunchByHandIsNotCounted`). The rule before refused it, because the revision had moved. The runbook forbids such a start, and
  5c closes it.
- **Two launches from before the first tombstone.** Nothing orders them. The text says that a launch without a grant "is older than the first tombstone", which is right, but
  not that two such launches may be asked about in the wrong order. The host's helper stands before this.

*Say in `Fence-store.md`:* the count holds only while every start goes through the launch guard.

## M4. Step 8

**Step 4 of the start order is right:** lock, step 2 again, the look for a recorded exit, and only then `New`. Opening the store already syncs it, which changes no record. The order in the first
slice, a refusal before step 3 and again under the lock, is right too.

**Can the first slice, which only shows, be built from the text? Yes, after three additions:**

1. **The plans file has no format.** Nothing in the code reads one, and no text describes it. Either define it now, or let the showing command work without `-plans` and
   print which run each recorded exit needs. I would do the second.
2. **It cannot look at the inventory.** Step 3 is to be "looked at once", but the command line names no inventory, and no Authorizer exists. *Say:* it prints "not looked at" for both.
3. **If the store and its copy differ, it has nothing to list.** `filestore.Read` then returns an error and no records. That is
   the interrupted write, the very case in which a person looks. *Say:* it then prints the incident and points to `store-check`. Say also what the exit status is: 0 only if nothing is
   open and nothing is wrong.

For `-apply` and later:

4. **Step 1 is not repeated under the lock.** Step 3 may wait for hours. If the clock loses its source or is set back meanwhile, `New` starts with a clock that step 1
   would refuse, and one refusal ends the recorded exit. *Say:* step 4 repeats steps 1 **and** 2.

## Checks of the seventh part

| Check | Result |
|---|---|
| My 7 new tests, with `-race` | pass; two gap tests show M1 and M2, two others the limits |
| `python3 tools/quickset.py` on `3e1898b4`, which holds `7ea0f14c` | PASS, 200 s, lint included |
| Trial merge with `main` at `471c1164` | no conflict |

The quick set notes one renamed test, and the merge has to say so: `TestRecordedStopNeedsItsOwnRevocation` is now `TestARecordedStopTakesASharedRevocation`.
Its expectation was turned round on purpose: L2 was decided so. It still refuses before a stop of exactly that launch.

What the rule before this branch did in M1 and M3 is read from the code, not run. Not run either: the full suite, the author's own runs, anything on f3 or on FreeBSD.

# Eighth part: `mb5-step8-show` at `b31ae22b` (M1 to M4, `hfs-fence broker-show`)

**Verdict: PASS with conditions.** M1 to M4 are cured. The command changes nothing. Four of its statements are
wrong in rare states (N1 to N4). None of them is dangerous today, because nothing acts on the output yet.
My tests are on `mb5-review-step8-show-tests` (`ed406db3`). No product code was changed.

## Conditions

| | What | Due |
|---|---|---|
| N1 | Beside a working broker a right clock can be called BEHIND, with status 3 | before the first run beside a broker |
| N2 | A proof that is already stored is called missing | before `broker-end -apply` takes over this rule |
| N3 | Another allowlist than that of the open exit is not named | with N2 |
| N4 | The records of a guest that is not enrolled are not checked, though its operation is shown | with N2 |

**N1.** `brokerShow` takes the time and then reads the store. A read takes two passes, 10 ms apart, or more. Steps:
the command takes the time; the broker writes a record; the read finds it. The record is newer than the time.
Shown: `it is BEHIND the newest record`, `a run would refuse to start`, status 3, although nothing is open and the clock is right.
The author's test beside a working broker cannot see it: its clock stands still, and it accepts status 3.
Cure: take the time after the read. Test: `TestKnownGapAWorkingBrokerPutsTheClockBehind`.

**N2.** Steps: the broker is killed after it stored the proof and before it stored COMPLETED. The command says
that the proof is missing, that an Authorizer and the inventory are needed, and that a run would lose the proof.
`EndExpired` completes it without a look, also when the inventory refuses; the plan is enough.
The refusal to start is on the safe side. But the operator would wait for documents that nobody needs, and `broker-end`
would refuse the one exit that it could end. Cure: say *the proof is stored, only the last step is missing; it needs the
plan of run ...*. Decide for `broker-end` whether it may complete this one. Test: `TestKnownGapAStoredProofIsCalledMissing`.

**N3.** Steps: an exit is open, and both allowlists are replaced by another one. `EndExpired` answers `ErrTarget` for good.
The command names the plan, the Authorizer and the inventory, and not the reason. The runbook forbids such a
replacement (a new allowlist needs a new store), so only a mistake leads there. Cure: compare the allowlist of the request with
that of the store, and say it. Test: `TestKnownGapAnotherAllowlistIsNotNamed`.

**N4.** `CheckRecords` is asked only for the guests of the allowlist. Steps: an operation is open for a guest that the
allowlist does not name any more, and its tombstone is lost. The command says `ends it UNKNOWN at once`, status 3. With the
guest enrolled the same store gives status 4 and `no run can end it`. Cure: check also each guest that has an open
operation. Test: `TestKnownGapAGuestThatIsNotEnrolledIsNotChecked`.

## What was attacked

**Does it change anything?** No.

- By the source, every open on its way is read-only. It takes no lock, creates nothing and never names the key file.
- My tests: another user, a missing store, a missing copy and an empty directory give status 1, print nothing and create nothing.
- Only access times can change. On ZFS with `atime=on` that is a write to the dataset, though not to a record.

**Can a broker that is only working show status 4 or 5?** 5 yes, 4 not found.

- 5 needs a broker that sits between the two writes of a tombstone while the last two reads are made
  (`TestASlowCopyLooksLikeAnIncident`). The earlier tries only have to fail for any reason, so on a busy store the gap can be
  much shorter than all 20 tries.
- The output and the runbook both say that it counts only with the broker stopped. That is enough. No condition.
- For 4, records would have to contradict each other between two writes. The author's kills at each write show that they do not.

**What it says against `EndExpired`:** the same, apart from N1 to N4. An operation that is not over, one that is over, and one without
a stored state were compared by the author at each write; I read that test and did not repeat it.

**The refusal of a second grant.** An honest new launch cannot be refused for good.

- Two new identities are always granted, after a kill at either write and after any refusal; the launch may start, and
  its proof is good (`TestNewIdentitiesAreAlwaysGranted`).
- One shared identity is refused also after a kill. The message names the way out.

**The interrupted grant that another one replaced.** Its identities leave no trace, so they can be granted once more. That is
harmless: the proof about that launch is good, and so is the one about the launch between, if that one is stopped first
(`TestAReplacedInterruptedGrantCostsNoProof`).

**`grantAgain`.** It is a second copy of the checks in `AuthorizeRecoveryLaunch`, so the tests that use it no longer guard the real
function. I removed five checks from the real one, one at a time: revoked identity, missing proof, open operation, standing grant, incident record.
Each time a test failed. So nothing is lost today. The helper is in a test file, so no program contains it.

**M1 to M4.** M1 and M2: a repeat is refused, and my two gap tests are turned round correctly. M3: the text says that only starts through the
guard are counted. M4: no plans file is needed, *not looked at* is printed, the statuses are defined, and step 4 repeats steps 1 and 2.
No older test was weakened: those that repeat grants on purpose now use the helper.

## What the first look at f3's real store needs

By the runbook there is no store on f3 yet (*not run*). So the first look comes after steps 2 and 7 of its window, not before. I did not look at f3.

1. **A review** of the exact commit, with N1 cured if a broker runs by then. Today none does, so N1 does not block this look.
2. **A run sheet**, reviewed too, with:
   - the commit and the SHA-256 of the FreeBSD build. It runs from a root-only folder **outside the store**, as `store-check` does in step 2.
     The installed program is not replaced;
   - the exact call: `hfs-fence broker-show -store /var/db/homelabfs-fence -copy /var/db/homelabfs-fence-copy`, as root, nothing else;
   - `store-check` before and after; each line must be `ok`, and both outputs must be equal;
   - before and after: a list of names, sizes, modes, change times and SHA-256 of `allowlist.bin`, `ordinal`, `ops`, `guard`, `attest` and
     `audit` in both places. **Never the attestation key**: name these paths, no wildcard over the store;
   - the `atime` property of both datasets, noted and not changed;
   - no guest start and no other fence command during the look;
   - the output and the exit status kept in the run's evidence folder.
3. **Expected** in a fresh store: three guests `ok`, `open  nothing`, no newest record, status 0.
4. **Stop** at any other status, at any difference in the lists, and at any line that the sheet does not expect. Then preserve and change nothing:
   no repair, no second try with other flags.
5. **What it does not show:** whether the kernel calls the clock synchronized (the command says so itself), and anything about a run, a stop or a
   working broker.

## Checks

- My eight tests pass, once also with `-race`. `go vet` for FreeBSD passes for the changed packages.
- `python3 tools/quickset.py` on `ed406db3`, which holds `b31ae22b`: PASS, 256 s. Two notes: the renamed test of the seventh part, and
  `brokershow` has no test in its own package. Its tests are in `internal/fencebroker` and `sshexec`, so a later change to it alone may not
  run them; name them by hand then.
- Trial merge with `main` at `e9be9f0e`: no conflict.
- Not run: the full suite, anything on FreeBSD or f3, the built command.

# Ninth part: `mb5-step8-show` at `2968d6f9` (N1 to N4, and two decisions for `broker-end`)

**Verdict: PASS with conditions.** N1 to N4 are cured, and my four gap tests are turned round correctly. Both decisions are right.
`broker-show` can merge. My tests are on `mb5-review-n1n4-tests` (`d6901ff6`). No product code was changed.

| | What | Due |
|---|---|---|
| O1 | `Broker.sign` completes an exit with a damaged proof file | before `broker-end` or anything else calls `EndExpired` on a real store |
| O2 | The text says that the old allowlist also helps against another **policy**. Only the old build does | with `broker-end` |

## O1: what `sign` accepts as stored

`sign` asks only whether a file with the name of the proof is there. It does not look at the bytes. `proofStored` does: it checks the name against
the digest, the signature and the whole body. So the two differ in one case.

Steps: an exit is recorded and its proof is stored; the file is damaged; `EndExpired` runs.

- The operation becomes COMPLETED with the damaged bytes.
- From then on `Submit` answers `ErrCorrupt`, so the takeover never gets its proof.
- `CheckRecords` still says that all is well.
- Just before, the broker had the right bytes in its hand, because signing gives the same bytes again.

The write path cannot leave such a file: it writes and syncs a temporary file and then renames it. It takes a damaged disk or a hand in the store. The error is
older than this branch. `broker-end` as it is written refuses, because `proofStored` says no. But the text says that *any other proof does not count*, and for
`sign` that is not true. Cure: `sign` compares the stored bytes with those it has just signed, and answers `ErrCorrupt` if they differ.
Test: `TestKnownGapADamagedProofIsCompleted`.

**In every other case tried they agree** (`TestProofStoredIsWhatSignAccepts`, `TestAProofSpeaksForOneExit`):

- nine proofs with a good signature that differ in one thing each: ordinal, boot of the broker or host, revision or bytes of the tombstone, one of the three times, the request.
  None counts, and none is completed without a look;
- two guests with one proof each: neither proof speaks for the other guest, and a file beside them that is no proof changes nothing.

## Decision 1: `broker-end` completes an exit whose proof is stored. Right.

- The proof is stored only after a look said yes, and nothing can take it back. Another look could not undo it, only keep the guest blocked.
- It sends nothing to the helper: with an inventory that is gone the operation completes.
- The check is repeated under the lock, so a proof that disappears in between leads to a refusal and not to a look.
- If a second exit without a proof is open, the command refuses, and the first one waits too. Nothing is lost by that.

## Decision 2: it refuses if any open operation was accepted under another allowlist or policy. Right.

- It costs something: without the refusal an operation **without** a recorded exit would end UNKNOWN under any allowlist, and now it stays open.
- That is still the better side. UNKNOWN is final and the refusal is not. With the old allowlist back, everything ends as it should
  (`TestAnotherAllowlistEndsWhatTheOldOneCouldFinish`).
- It also keeps a run from writing into a store whose allowlist was replaced, which the runbook forbids.
- One dead end exists: two open operations under two different allowlists. No single allowlist would let a run start. The planned process cannot get there,
  because it takes no new request while any operation is open. Keep that rule when `Submit` is built.

**O2.** The policy is part of the build, not of the store. The text of step 2 says that only the old allowlist helps and that the operator puts it back; the command says
*before the old policy is back*. Nobody can put a policy back. Say in both places: end it with the build that accepted it. The runbook explains only
*ANOTHER allowlist*; it needs a line for *ANOTHER policy* too. If both differ, the command names only the allowlist; name both.

## Checks

- My five tests pass with `-race`.
- `python3 tools/quickset.py` on `d6901ff6`, which holds `2968d6f9` and `main` at `b968371b`: PASS, 264 s.
  It notes two renamed tests, and the merge has to say why: `TestKnownGapAKilledRepeatEndsAnHonestProof` is now `TestARepeatedGrantIsRefused`, and
  `TestKnownGapAGrantThatEndsItsOwnProof` is now `TestAGrantAfterAnotherLaunchIsRefused`. Both gaps are closed (M1, M2).
- Not tried: a form-2 request. By the code both sides build the body with the same function, and an error there could only say *missing* of a proof that is stored.
- Not run: the full suite, the built command, anything on FreeBSD or f3.

# Tenth part: `mb5-broker-end` at `41e93b85` (the first command that writes)

**Verdict: PASS with conditions.** It can merge: it is off without `-apply`, and nothing in it can reach a guest. It must not run on f3 before P1 and P2
are done. O1 and O2 are cured. My tests are on `mb5-review-broker-end-tests` (`89191476`). No product code was changed.

| | What | Due |
|---|---|---|
| P1 | FreeBSD's kernel goes on calling a clock synchronized after its source is gone | before the first run with `-apply` on f3 |
| P2 | After a clock set back in the wrong moment an operation ends at once, and the run does not say so | before the first run with `-apply` on f3 |
| P3 | A clock that was ahead once blocks every end of every guest until that time comes; the flag for it is not built | before `Submit` |
| P4 | One guest's obstacle keeps the operations of all guests open | before `Submit` |
| P5 | One damaged proof of an old, completed operation refuses the launches of all three guests | before the first proof on a real store |

## P1: the kernel's word on FreeBSD

Read in the source of FreeBSD (`sys/kern/kern_ntptime.c`, `sys/sys/timex.h`, `releng/15.0`; the first also on `main`) and of its `ntpd`. Not run.

**The call is right.** `modes` is the first field and only a mode other than zero changes anything. The result is `TIME_ERROR` if the status has
`STA_UNSYNC` or `STA_CLOCKERR`. The buffer is larger than the struct. After a boot the status is `STA_UNSYNC`, so it refuses.

**The word is not enough.** The kernel never sets `STA_UNSYNC` by itself. Each second it only adds 500 µs to `maxerror`, and nothing looks at that. Linux
sets `STA_UNSYNC` when `maxerror` passes 16 s; FreeBSD does not. Steps: `ntpd` synchronizes, then it is killed or loses its servers; days later
the command still reads `TIME_OK`. The text of step 4 wants to notice exactly this (*the clock may have lost its source*).

Cure: also read `maxerror`, the fourth 8-byte word on amd64, and refuse from a limit on. With 16 s, as on Linux, that is about 9 hours after the last update.
A smaller limit is better if the lab's `ntpd` allows it; the VM shows which values are normal.

**What to look at in the VM.** Print the returned state, `status` and `maxerror` each time:

1. after a boot without `ntpd`: must be 5;
2. `ntpd` started, before it has synchronized, and after: 5, then 0. Note how long it takes and how high `maxerror` goes between two updates;
3. **the servers blocked by the firewall, `ntpd` still running:** does it ever become 5? I expect 0 and a growing `maxerror`;
4. **`ntpd` stopped with `service ntpd stop`, and killed with `kill -9`:** the same question;
5. `date` set back an hour by hand, with and without `ntpd`: I expect that the state does not change. The command then has only its own checks;
6. the same with the time program that f3 really uses, if it is not `ntpd`, and with `ntpd`'s kernel discipline disabled: then it must be 5 for good, and the command could never run;
7. as a user that is not root: the same answer, because nothing is set;
8. `ntptime`, FreeBSD's own tool, must show the same state and the same `maxerror` as the command. That shows that the word is read from the right place.

## P2: the moment between a look and `EndExpired`

| The clock in that moment | What happens |
|---|---|
| back, below the start of an operation without an exit | it ends UNKNOWN at once, long before its 120 s |
| back, but not below its start | nothing ends; the look afterwards refuses |
| any step, and the proof is stored | it is completed, and the proof is good |

The first row is no danger: this command could end such an operation only UNKNOWN anyway, and a new request can still prove the end of the guest.
But UNKNOWN is final, and the run reports it wrongly. It prints only the refusal of the look afterwards, and nothing of the operation. The spec says that a run
*stops at the first refusal; what is open then stays open*. That is wrong here.

The cause is wider than the clock. `round` returns at the first error, before it prints what ended. So the same happens if one operation ends and another fails.
Cure: print what ended in every case, also beside an error, and say in the spec and in the runbook that the call itself may end an operation if the clock goes back in it. Closing
the moment itself is not needed. Test: `TestKnownGapAClockSetBackAfterTheLookEndsAnOperation`.

## P3: a clock that is ahead

Steps: an operation has no stored start; the clock is a year ahead for the moment of the call. The broker stores a start of next year. From then on
each run refuses, for all guests, because the clock is *behind the newest record*. The spec names the missing flag and calls this the safe side. It is safe,
but there is no way out except waiting. It costs nothing while no request can be accepted. Test: `TestKnownGapAClockAheadBlocksUntilItIsReached`.

## P4: can *refuses at the first* keep a guest down that another order would free?

**Yes.** Guest 0 has an operation whose time is over; guest 1 has a recorded exit without a stored proof. `broker-end` refuses for both, and guest 0 cannot
start until somebody has built the Authorizer. One call of `EndExpired` ends guest 0's operation and keeps the exit of guest 1, and its proof can still be made afterwards.
The same holds for a lost plan, for another allowlist and for contradicting records of guest 1.

For this slice the refusal is right. Without `Submit` no such exit can arise, and a long run would lose the exit: it calls `EndExpired` every 10 s, and after 120 s the exit
ends UNKNOWN. So do not only change the order. The real cure is that the broker ends the operations it is told to, by guest, and does not touch the others.
Then the obstacle of one guest is named and stays, as the text wants it for the whole process (*ends when nothing is open that it can end*).
Test: `TestKnownGapOneExitKeepsAnotherGuestDown`.

## P5: must a damaged proof block all three guests?

**No, not always.** `readSigned` needs the bytes to find an operation whose state is behind its proof. That question exists only for a file that no COMPLETED operation names.

- **A COMPLETED operation names the file:** then its guest is known, and its state cannot be behind. No launch of any guest depends on these bytes: the revocation is in the tombstone.
  Only whoever wants that proof must be refused.
- **No operation names it:** it may belong to any guest. There refusing all three is right.

Before this change a damaged old proof stopped no launch. Now it stops all of them, also of a guest that was never fenced. If no snapshot has the good file, the runbook says *store is damaged*, and that means three new
guests. So a harmless fault costs the whole lab. Not recording it is right. Test: `TestKnownGapAnOldDamagedProofStopsEveryGuest`.

## The other questions

- **An executor, a `Submit` or a grant:** no path. The command calls only `New` and `EndExpired`. From each state that a kill leaves it wrote only operation states and audit records: never a request, a tombstone, a
  proof or an ordinal (`TestARunWritesOnlyStatesAndAudits`).
- **Killed at each write:** also with two guests at once, one with a stored proof and one still waiting. `broker-show` reads the store each time and says that a run would start; the next run ends the rest, and the proof is good
  (`TestTwoGuestsAndAKillAtEachWrite`).
- **Two runs, and a run beside a working broker:** the second gets no lock, changes nothing and does not read the key. While nothing is open a run does not ask for the lock at all (`TestARunBesideAWorkingBroker`).
- **An exit that comes between step 2 and the lock:** the look is repeated under the lock, before the key and before the broker is made. I read the code and the author's test and found no gap; after that nobody else can write.

Small: the text of the first slice still says that the format of the plans file is open. It is defined a few lines below.

## Checks

- My nine tests pass with `-race`; `go vet` for FreeBSD passes. Trial merge with `main` at `b968371b`: no conflict.
- `python3 tools/quickset.py` on `89191476`, which holds `41e93b85`: PASS, 245 s. A first run
  failed on a style remark about one of my own tests. The two renamed tests that it notes are those of the ninth part (M1, M2).
- Not run: the full suite, the built command, anything on FreeBSD or f3.

# Eleventh part: `mb5-broker-end` at `9f6f4b76` (guest by guest)

**Verdict: PASS with conditions.** P1, P2, P4 and P5 are cured, and the three gap tests are turned round correctly. P3 stays as it was, due before `Submit`. It can
merge. My tests are on `mb5-review-guest-by-guest-tests` (`e395278e`). No product code was changed.

| | What | Due |
|---|---|---|
| Q1 | A second open operation of the same guest leads the run to the recorded exit that it wanted to leave alone | before `Submit` |
| Q2 | A damaged proof that COMPLETED operations of two guests name refuses only one of them | before the first proof on a real store |
| Q3 | A healthy `ntpd` can go over the limit of 1 s for a while | measure before the first run with `-apply` on f3 |

## Q1: can a path still reach the exit of a guest that the run leaves alone?

**With one open operation for each guest: no.** One guest waited, another had a recorded exit without a proof, and the clock jumped an hour or a day, back or forward, in the
first call or after a wait. Not a byte of the exit's operation changed, and its proof could still be made each time (`TestNoClockReachesTheExitOfAnotherGuest`).

**With two for the same guest: yes.** The look decides by operation, but `EndExpiredOf` goes by guest. Steps: a guest has a recorded exit without a proof and a second open operation. The look
leaves the first and takes the second; the call then reaches both.

- With a good clock the broker asks for the inventory, and the run stops. The exit stays.
- If the clock goes back in that moment, below the start of the exit, the exit ends UNKNOWN and **its proof is lost**.

No broker writes such a pair: it refuses a request while one of that guest is open. But no check of the records refuses the pair either, and `broker-show` says that a run would *end 1 of 2*. Cure, either is enough: leave a guest alone
as soon as one of its operations has an obstacle, or give `EndExpiredOf` the operation instead of the guest. Test: `TestKnownGapASecondOperationReachesTheExit`.

## One guest fails while another still waits: good

I let each write of a run fail once, with the store going on afterwards. The guest of that write is named, the other one keeps its whole 120 s and is ended, each end is printed exactly once, and the next run ends
the rest. The stored proof stays good (`TestOneFailedWriteWhileAnotherGuestWaits`).

## Q2: the damaged proof

- **No operation names it:** all three guests are refused, the run ends nothing and writes nothing, and with the bytes back everything ends. That is right (`TestADamagedProofNobodyNamesStopsTheRun`).
- **Two operations name it:** `checkDamaged` stops at the first one. Steps: the COMPLETED states of two guests name the same file, and it is damaged. One guest is refused, by the order of the digests, and the other
  two may start. No broker writes this, because each proof holds its own request. So one of the states is wrong, and nobody knows which: the file may be about a guest whose state is behind. Cure: if operations of more than one
  guest name it, refuse for all, as if none did. Test: `TestKnownGapTwoOperationsClaimOneDamagedProof`.

## Q3: `maxerror` on FreeBSD

**Field and unit are right,** by the source (`releng/15.0`; for the unit also `main`). In `struct timex` it is the third `long` after `modes`, so it is at byte 24 where a `long` has 64 bits. The unit is always µs: the kernel
copies `time_maxerror` as it is, while `offset`, `precision` and `jitter` change with `STA_NANO`. It grows by `MAXFREQ / 1000`, which is 500 µs each second. The buffer is larger than the struct, and other machines refuse.

**The limit is tight.** `ntpd` sets `maxerror` only when it uses a new sample for the clock, and it does not use each one: a sample that is no better than an older one is skipped
(`clock_filter` in `ntp_proto.c`). It may poll as rarely as every 1024 s, and in that time `maxerror` grows by 0.51 s. So two polls without a new sample, together with the 131 ms of f3, are more than 1 s, with nothing wrong.
That is safe: the run refuses, or stops in the middle, and what is open stays open. But the operator is told that the source is gone, and the guest stays down until a later run. One value from f3 does not show how high it goes.

Do before the first run: read `ntptime` on f3 every few minutes for a day, which changes nothing, and look at the highest value. Then keep 1 s, or take a limit above it. 16 s, as Linux has, is the upper end.

## Checks

- My six tests pass with `-race`. Trial merge with `main` at `3325fdff`: no conflict.
- `python3 tools/quickset.py` on `e395278e`, which holds `9f6f4b76`: not finished when this was pushed.
- Not run: the full suite, the built command, anything on FreeBSD or f3. The author's test against `ntptime` runs only on FreeBSD, and by the commit message it has not run yet: run it in the VM together with Q3.
