# Review of ad5, slice T10: C3, the stop of the old owner by the broker's proof

Independent safety review of 2026-12-30: commits 5ef031843 to bb1074702, and how they merged with `askBegun` and version 1.1 (branch `ad5-r1` at
7519c10d6). Report only: no product code or spec text changed. My tests are `review_ad5_t10_test.go` in `internal/recovery/exclusion` and
`internal/recovery/takeover`. One with *Shows* in its name passes while the finding is there.

**Verdict: PASS with conditions.** I found no way to a wrong yes from a broker that is silent, slow, put back or mixes up its answers, and no way to a stop of
B or C. Two things are taken on trust: the join records (finding 4) and the broker's key. Before the merge: the sentence of finding 9. Before a daemon makes an
`Excluder`: 1 to 8 and 10. As it stands, a takeover works only for a cluster in which no daemon and no guest was ever started again without the broker.

## Findings

| # | Severity | Finding | Due |
| --- | --- | --- | --- |
| 1 | **Medium** | After a stop that ended `UNKNOWN`, an attempt can stop A and then refuse the proof for as long as it lives | before a daemon has an `Excluder`; the cure is small, so better with the merge |
| 2 | **High once wired** | A view that A opens after the request was stored blocks every takeover for good | before a view is in a join record |
| 3 | **High once wired** | A crash or a plain restart of B or C blocks every later takeover, and no tool ends that | before a real use |
| 4 | **High once wired** | The join records decide everything, may not be on A alone, and a stale one gives a wrong yes | the slice of the join record |
| 5 | Medium | A guest of A that starts again between the proof and `C4` leaves the attempt waiting for good, without saying so | before a daemon has an `Excluder` |
| 6 | Medium | A lost floor can never be settled while A is gone, nor after a new key | before a real use |
| 7 | Low | An open request beside a proof of the same stop forbids the next request, with an error that has no name | with 1 |
| 8 | Low | A launch without a serving generation can never be stopped | with the join record |
| 9 | Low, text | *At both nodes of the pair*: one floor that was put back is enough | **before the merge** |
| 10 | Low | An approval can be used in two attempts | with the first `Orders` and `Authorizer` |

### 1. The proof is refused after UNKNOWN

`submit` wants the attestation above the floor, or equal to it. A floor from a recorded stop has a history, an attestation has none, so at **the same revision** the attestation counts as lower.
That comes about without any fault of the broker: A had an earlier launch with a recorded stop; the stop of the present one ended `UNKNOWN`, which revoked it; a new
attempt asks for the earlier launch and gets a floor of that revision; the new stop does not raise it, as the launch is revoked already. A is down, and the attempt says *revision 3 was accepted before* for
ever (`TestReviewShowsAProofRefusedAfterUnknown`). In my random runs 45 of 150 ended so. A new command helps each time, as it asks for the recorded stop.
A second way: an earlier launch that becomes known while a request is open (`TestReviewShowsAnAttestationBelowAnAnswerOfItsRevision`).

**Cure:** if the attestation is not above the floor, ask for the recorded stop, as for `ErrGuard`. The question carries the floor, so nothing is given up.

### 2. A view after the request

The request names the views of the moment in which it is stored. It is sent later as it is, also if the join records name one more by then, and A lives and can open one until it is down. If the broker's inventory, which a person wrote,
does not have the view either, A is stopped. `C4` rightly does not close the view. Every later attempt asks with all views, the broker wants exactly those of the request, and it refuses. There is never another request for a launch that
ended (`TestReviewShowsAViewAfterTheRequestBlocksForGood`, three more attempts). The way out in [Fence store](../spec/Fence-store.md#recorded-stop), *an attempt whose inventory names the views of the stop*, does not exist: the node takes its views from the join
records. The view that nobody told of, which the author lists, ends the same way, for the opposite reason.

**Cure, both parts.** The rule of the recorded stop: a view that the join record puts into this guest launch ended with it, if the present inventory has it in no other guest; so more views in the question than in the request are no
refusal, and neither are fewer. That is a change of the spec with a review. And at the node: a stored request that does not name all that the guest has now is not sent for the first time, but withdrawn by a record.

### 3. B or C was started again

Three cases, all by reading and by the author's own tests:

- **The daemon of B or C is started again in its guest,** as for each new version or after a crash. Its old launch had rights, and it ran in the guest of the pair. The attempt waits until that guest is stopped by the broker.
- **The guest of B or C lost its power** before anybody had its end recorded. Once it runs again, nothing can ever prove the end.
- **The same for A:** two launches without a record, and no stop is ordered.

The first has a way out on paper only: with A gone B and C are always the pair, `C3` never stops one of the pair, and no command outside an attempt submits a stop. The other two have none but a restart of the host, whose
route only the simulator has. Waiting is right; but these are the commonest events of a cluster, and each one ends takeovers for that authority.

**Cure:** (a) the launch guard writes down each launch, and at the next one that it saw the guest gone, under the exclusion that it holds anyway; the broker signs that as a recorded end. (b) The host's restart by
`host-boot-succession`. (c) A reviewed command that stops and records the guest of B or C before it is started again, outside an attempt; or a rule by which a later daemon in the same guest, which holds the lock of the data directory,
shows that the earlier one is over. That one is [decision 9](../design/Takeover-in-the-daemon.md#open-decisions), today *no*, and mounts speak against it.

### 4. The join records

- **A stale one is a wrong yes.** A daemon of A in guest launch 2 whose record names launch 1 is closed by the recorded stop of launch 1 while it runs (`TestReviewShowsAStaleJoinRecordIsBelieved`). [Part 8](../spec/Takeover/08-rc01-close-and-notes.md#t2-launch-join)
  forbids a record from the guest's disk for this reason; this is the one place where all of `C3` hangs on it. The signed answer already names the launch that the guest was looked at in. **Cure at the node, cheap:** if the answer has another launch
  of this guest than the one asked for, and no join record names that launch, wait with `discovery`.
- **They may not be on A alone.** Part 11 has *the join records of all nodes*, and `Config.Runs` says that one that cannot be read is an error. A is gone when they are needed. So each record has to be at a place that outlives the node, before the launch gets a
  right: etcd, or both other nodes. The text has to say so, or the slice builds something that never works.
- **A launch from before the first record** holds the authority for good. So the keys may only stand on a cluster that was formed with records.
- **A creator in a journal** is looked for at the own node alone. That is fine as a second look, not as the only one.

### 5. A starts again after its proof

`C4` finds the new launch and does not complete: right. But the engine is past `C3` and never goes back, so nobody asks for it. The attempt waits with `close:<A>`, the same name as for a broker that is away
(`TestReviewAStartsAgainBeforeC4`). A new command helps. **Cure:** `C4` ends the attempt, or waits with a name of its own, when an open launch has neither a proof nor a step that will ask for one.

### 6. A floor that nobody can settle

`Settle` wants the floors of **both** other nodes. For B or C one of them is A, which is gone. So a new disk or one damaged file at B or C, together with the loss of A, waits for good. After a new key of the broker every floor at every node
counts as lost, and `Settle` refuses over it (`TestReviewShowsANewKeyLosesEveryFloor`); the same step makes each stop under the old allowlist worthless, and a change of a guest's configuration is a new allowlist. No command calls `Settle` at all.

I do not think that a floor taken from one node can give a wrong yes: the end of a launch stays true, and its identity is never drawn again. The floor finds a store that was put back, which is a sign of trouble and no false proof. **Cure:** a command with which a person
settles from one node and names the other as gone, on the record; and an order for a new key: no authority with a stopped launch, then new floors. Zero stays a statement of its own: `Settle` takes *nothing* for *a person says so*, and a caller that lost an error says it too.

### 7 to 10

- **7.** The guest was stopped, the reply was lost, a recovery launch came. The recorded stop proves the first launch; its request stays open, and the log refuses one for the second launch with `ErrInvalid`. The attempt repeats that without a named wait and asks for an approval each time
  (`TestReviewShowsAnOpenRequestBesideAProof`). Cure: a request whose launch is proven is not open.
- **8.** The format wants at least one serving generation (`TestReviewShowsNoGenerationNoStop`). An A that never served, and a C, may have none. The join record has to say what stands there.
- **9.** Part 11 says that a floor directory put back is unseen *at both nodes of the pair*. If B and C have the floor, C is put back, and the next pair is A and C, that one node is enough (`TestReviewShowsOneFloorPutBackIsEnough`). Text: *at every node of the next pair that had it*.
- **10.** `C3` compares approvals within one attempt, and the broker compares none (by reading). The log has the requests of earlier attempts. Harm: a stop of A that nobody approved this time. The `Authorizer` has to bind an approval to attempt and nonce, or remember it.

## Cures (author, 2026-12-30)

One line per finding. The tests of 1, 5 and 7 were turned round and lost the word *Shows*. The rest waits for its due date, now also in part 11.

- **1**, `340199cae`: an attestation that does not raise the floor is followed by the question for the recorded stop, with the same floor. `TestReviewAProofIsTakenAfterUnknown`, `TestReviewAnAttestationBelowAnAnswerOfItsRevision`; in `TestReviewStorm` one command is enough for all 60 seeds.
- **5**, `340199cae`: `C4` waits with `open-after-C3:<node>` and names the launch. It does not end the attempt, as a record that is put right can still complete it. `TestReviewAStartsAgainBeforeC4`.
- **7**, `340199cae`: a request whose launch is proven is not open. `TestReviewAnOpenRequestBesideAProofForbidsNothing`, `TestAProvenLaunchHasNoOpenRequest`.
- **9**, `340199cae`: text in part 11; `TestReviewShowsOneFloorPutBackIsEnough` stays, as the limit does.

## What blocks for good: each case of the author

| Case | My judgement |
| --- | --- |
| a guest that ended unseen; a daemon started again in the pair's guest | must be cured before a real use (3) |
| a view that no record names | must be cured (2) |
| a mounted view, or any view, at a B or C that lives | must be cured before clients use B or C: today one view there is enough to stop every takeover (`TestReviewShowsAViewAtBHoldsEveryTakeover`) |
| a lost floor | must be cured (6) |
| no join record, or two that differ | right; but see 4 for launches from before |
| the broker is away | right. If broker and A are on one host, as on f3, the loss of that host is no takeover at all. That is a limit to be told to the user, not a fault of T10 |
| a request that is refused for good; 1,024 questions | fine: a new command |
| 4,096 floors for one guest | fine: one or two for each attempt |

## What I attacked and what held

- **Random runs,** 150 seeds with 60 steps each: replies lost, never sent, flipped, false *not stopped*, 423 times the signed answer to something else, power cuts at the disk of B, restarts of the process, new attempts, stops that hang, A's daemon and guest started again. After each step nothing
  that `C4` would close belonged to a guest that runs. No nonce came twice, B and C were never stopped. With the comparison of the question or of the join record taken out, the same runs find closes of a living A, so they can see one. With only the comparison of the request's bytes taken out they see none: run, plan and launch are checked beside it. The
  commit has 60 seeds.
- **Another attempt, launch, VM, volume, generation, broker:** the whole request or question is compared byte for byte with the stored one. A form 2, or a proof of the other kind, passes neither way.
- **Unknown, then a proof:** the first request stays closed; only the broker's word ends it. A false `UNKNOWN` costs an approval, no safety.
- **The wrong guest:** a request needs a guest that is enrolled for the node of the launch, and no launch of a pair node or of its VM may be stopped, whatever the records say. It rests on the allowlist alone.
- **The order on the disk:** request, INTENT, send; proof, floors, evidence. A proof whose floors are not written does not let `C3` through. Between `C3` and `V1` only T12's question sees a change.
- **The merge:** the kinds 12 to 14 are in version 1.1 with *told* and *begun*. `main` has none of them, so no build knows half of 1.1. Nonces of ended attempts stay refused after a restart.
- **Floors put back at both nodes, with the store:** not seen, as the text says; no false proof, for the reason in 6.

## What ran, what did not

My tests, plain and with `-race` (60 seeds); `go vet` for Linux and FreeBSD; the linter. Not run: the author's tests, whole packages, a real broker process, guest or ZFS. Not judged: the broker's own state machine, T12's question before `V1`, the message that will carry the floors.
