# PASS with conditions: safety specs, `ad5-t2-specs` cb4a0a56

> **What:** independent review of the text that settles the nine contradictions which the design of the
> takeover found (T2), and a comparison with `mb5-recorded-stop` a57fe7b8. **When:** before the merge of either
> branch, and before a slice relies on one of the rules. **Sections:** Verdict; Findings; The nine points;
> The five attacks; Do both texts say the same; Sentences to change; Not checked; What ran.

## Verdict

**PASS with conditions.** No rule creates a second authority. One rule is still too weak to prove "no effect"
(F1), and two make a takeover wait for good in ordinary cases (F3, F4). `ad5` and `mb5` describe two different proofs for
the same moment (F2). No daemon runs any of this, so nothing is at risk today.

Conditions for the merge, all text:

1. F1: a seal must also hold the *same* frame, and a cut or doubted own journal proves nothing.
2. F2: one later check, the broker's signed answer. The two branches also conflict in `Fence-store.md`.
3. F3 and F4: say what these rules cost, and take the guest that is to be stopped out of the choice of the pair.
4. F5: the old wording that still stands elsewhere.

F6 to F10 cost nobody data. They should go into the same change.

"Test" below means that a throwaway test against the real package showed it; "read" means text or code was read only.

## Findings

### Safety

**F1. A seal can end high enough and still miss the write (test).** The new rule compares only *where* O's stream
ends. An own stream goes on after a lost end, with other frames at the same numbers:

1. O syncs COMMIT at position 12 and the client has its answer. Another node knows of 12.
2. O's disk is set back to 10, or a person sets a cut end aside (`SetOwnCutEndAside`; its comment says that another
   node "can have the frame, or can have been told of it"). O goes on and writes other frames up to 14.
3. O seals at 14. That is "at or above" 12, so the rule is satisfied. `selection.Select`, given the other node's source up to 12
   with another hash than O's, answered `NO_EFFECT` and was `Ready`.

Most of these statements carry the hash as well: `SourceCoverage.Last`, the target of an acceptance, a copy's own
bytes. So it can be noticed. Two more gaps in the same paragraph:

- It lists only what **another** node holds. O's own marks count too: a cut end that was set aside, a stream that did
  not open, a book or copy in state LOST or in doubt. A seal over such a stream is no proof of absence.
- "One is unknown or lost" has no limit. After the loss of A its RAM is always lost. Read strictly, no takeover could ever
  give `NO_EFFECT`. It has to mean statements that were on a disk.

It also contradicts [G-04](docs/spec/Takeover/02-r17-streams-reconciliation.md) and `docs/Recovery.md`: bytes that were asserted durable
and are missing are `QUARANTINED` there; here the closure "waits". Both are closed, but one text must win.

### Two texts for one thing

**F2. The later check of the guard cannot be made where it is needed, and `mb5` built another one (test and read).**
Rule 3 of guard continuity is sound where it can be run: whoever has today's whole tombstone and the broker's
records can rebuild the attested one, and nothing but recovery launches passes. But:

- The controller is a daemon in a guest. It has neither the store nor its copy, and no signed message brings it the
  tombstone. The attestation holds only a digest. So at `I5` the checker **cannot** know that nothing else was added.
- `mb5` signs exactly this answer, but over the present revision and digest, not the bytes. Point 3 cannot be checked with it.
- They decide differently. T2 refuses after one more revocation, as when A's recovery launch hangs and is itself stopped. The recorded
  evidence then "no longer verifies", which is `QUARANTINED`. `mb5` still answers, and rightly: L stays revoked, and a tombstone only grows.
- **`UNKNOWN`, then `COMPLETED`.** The broker does not write the tombstone again for the second request, so it goes on naming the first. T2
  asks that "the operation that revoked it is COMPLETED": never true here, so that attempt waits for good. `mb5` handles it and has a test.
- **A grant after `UNKNOWN`.** `AuthorizeRecoveryLaunch` allows it. A later `COMPLETED` stop of L then attests a tombstone that holds a
  grant, and by T2 there is no continuity from its first moment on.
- **Store and copy set back together.** T2 says "By (3) no revocation was lost". That is wrong: after a set-back from revision 4 to 2, the
  check passes, and a revocation of a later launch is gone. It does not revive L. `mb5` notices it by the node's floor; T2 has none.
- `mb5` refuses after any incident in the audit, and with an open operation. T2 asks for neither.

`mb5`'s rule is the better one and safe: it proves what the step needs, that L ended and cannot come back. Take it for both cases.

### Safe, but a takeover never ends

**F3. The pair can contain the guest that must be stopped (read).** Rule 2 now allows A's returning launch as B' if it
"lives at `D1`". Suppose C is away and only A's daemon restarted. The new daemon launch lives at `D1`, in the same guest as the old
one. `C3` must stop that guest, and with it B'. "Another launch of either node ends the attempt"; the next attempt finds the same.
If A's guest hangs, there is no B' and `D1` waits, so nobody ever asks for the stop. Two survivors are therefore helped only after `COLD`,
or after an earlier attempt has stopped the guest. That is acceptable for a first version, but the text must say it and exclude the candidate.

**F4. One restart of B or C now stops the takeover for good (read).** Three rules meet:

- With A lost in a cluster of three, the controller's own daemon is always in the pair, because the pair is B and C. The pair is fixed from `D1`,
  no longer from `M1`. So each restart of the controller ends the attempt. "Every repeat, also after a restart" and guard continuity at a
  "restart of the controller" are then never used there.
- The next attempt needs a new close of *every* old launch, since a proof belongs to one attempt.
- The launch that just died answered the old attempt. T2 says itself that it gives no recorded stop. `lifetime-exclusion` needs A, which is
  gone. What is left is to stop B's own guest, which is F3 again, or `COLD`.

Before T2 the old `CLOSED(P)` was carried forward. Refusing that is safe. It is also stricter than safety needs: whoever answered
`CLOSED(P_X)` synced the promise first and refuses the old authority for good, and a launch that has ended does not come back. **Proposal, for an own
decision:** a recorded `CLOSED(P_X)` closes that very launch for a later attempt as well, if the predecessor authority is the same
and `P_Y` is above `P_X`. It gives no frontier and no report. Until then the text must name the price.

### Old wording that still stands

**F5.** The nine rules are the same in the places they name, and in all summary blocks. These contradict them or miss the pointer:

| Point | Place | What it still says |
|---|---|---|
| attempt's proofs | [part 10](docs/spec/Takeover/10-v1-controller-and-validation.md), "Durable controller state" | a successor "carries forward all promises, selected candidates, **fences**, pins" |
| attempt's proofs | part 5, table of v1 rules, marked **Normative** | "a successor carries everything forward" |
| attempt's proofs | [Coordination](docs/spec/Coordination.md), Supersession; the branch edits this file | "Y carries forward the promises and **evidence** of every attempt it supersedes" |
| second INTENT | part 5, Controller record layout | "Retries reuse the existing intent"; "A step writes at most its INTENT, one HOLD …" |
| short seal | part 1 (table of boundary classes), part 2 (`staged` row), part 3 (`INSTALLING`), part 6 (`I7`), [Recovery](docs/Recovery.md), [Replication protocol part 3](docs/spec/Replication-protocol/03-claims-recovery-async-obligations.md), [Emergency part 1](docs/spec/Emergency/01-scope-interface-control.md) | "sealed closed absence gives NO_EFFECT", without the condition |
| `Exclusions` | part 3, EM21 "Promise" | right, but does not point to P1e |

### Smaller

**F6. "The attempt sends nothing" is not true (read).** P1e refuses a promise if no volume has a selected slot. The promise is built at `C1`, but `D2`
has reserved and `D3` has gated B and C by then. A new volume without a write would be closed for good. The check belongs to `D1`.

**F7. Nobody can see that stored bytes were damaged (read).** "Missing or damaged after the INTENT" needs a digest in the INTENT.
The record can hold it (`Evidence`), but no text asks for it. Without it, exchanged bytes are sent as they are.

**F8. The recorded stop needs the first proof (read).** `mb5`'s question carries the SHA-256 of the first attestation. If the first controller's disk
is gone, the new attempt does not know it. The broker's store has it; the text should say that the new attempt gets it from there.

**F9. Code that follows the old rule and is not named.** Comments only: `fencebroker/guard.go` (`AuthorizeRecoveryLaunch`, `Current`),
`codec/verifier.go` (`GuardState`: "still current"), `transition/action.go` ("never a new one"), `transition/materialize.go` (pair "chosen at M1", twice),
`placement/actions_nodes.go` ("excluding everything past the boundary"), `selection/doc.go`. The code that T2 does name is named rightly; I
found no wrong statement about it.

**F10. Part 9 grows over the limit.** It has 596 lines on `ad5` and 605 with `mb5` merged; the limit is 600. The second branch to merge will fail the document check.

## The nine points

| # | Rule | Safe | Same everywhere | Code named rightly |
|---|---|---|---|---|
| 1 | Guard after a recovery launch | yes for L; its sentence about lost revocations is wrong (F2) | parts 6, 8, 9 yes; not with `mb5` | yes, comments missing (F9) |
| 2 | What `Exclusions` lists | yes | yes; time of the check wrong (F6) | yes |
| 3 | One close per old launch | yes. An answer counts only for that very launch | yes | yes |
| 4 | Headers of Takeover and Coordination | not a rule | yes | yes |
| 5 | Pair at `D1` | yes | yes | yes; waits for good in F3 and F4 |
| 6 | A proof belongs to one attempt | yes, stricter than needed (F4) | **no** (F5) | yes |
| 7 | The first failed read closes the gate | yes | yes; found no text with a delay | yes. A closed gate stays closed until a controller for normal operation exists; the text says so |
| 8 | Join record | yes. Without one, or with two that differ, it waits | **no**: `mb5` keeps the sentence that T2 corrected in Fence store | yes |
| 9 | Bytes first, 32-byte nonce, a new nonce after `UNKNOWN` | yes | **no** (F5); digest missing (F7) | yes |
| + | A seal that ends early | **not enough** (F1) | **no** (F5) | yes |

The question of the design's point 4 (when A never comes back) was left as it is: it waits. That is the safe reading.

## The five attacks

**(a) A higher revision.** Test with the real broker: one and two grants pass, a revocation does not. In the store the rule is exact. The gaps are who can run
it, the two `UNKNOWN` cases, and a set-back above the attested revision (F2). A set-back *below* it is refused: lower revision. A store and copy from
before the stop would permit L again. Fence store names that limit, and the floor of `mb5` catches it.

**(b) The pair with C away.** No second authority: the pair owns nothing before `I4`. But it never ends (F3).

**(c) Keep the effects, not the proofs.** Safe. The higher promise of the new attempt binds each living node, and the tombstone keeps the old guest down. The price is F4.

**(d) `UNKNOWN` and a new nonce.** Safe. The broker refuses a second request while one is open, and `UNKNOWN` is final. So two stops never run at once, and a
late success of the first cannot turn up. A forged or mistaken `UNKNOWN` costs a refused request. The old record rule forbids the second INTENT (F5).

**(e) S1 and LOST.** The books of snapshots hold no client writes, so a lost one says nothing about a COMMIT and must not block `NO_EFFECT`. What
carries over is the lesson: a book that was healed looks whole. So O's own mark must survive the repair and be part of the seal (F1).

## Do both texts say the same

| | `ad5-t2-specs` | `mb5-recorded-stop` | Take |
|---|---|---|---|
| Which case | same attempt: rebuild the tombstone; later attempt: recorded stop | recorded stop for both | `mb5` |
| Who checks | "the broker's store and its copy are readable": left open | broker checks and signs, node verifies | `mb5` |
| One more revocation | no continuity | still answers | `mb5` |
| Operation named by the tombstone | must be COMPLETED | any; one COMPLETED operation on L is needed | `mb5` |
| Attested tombstone held a grant | refused | accepted | `mb5` |
| Set back | not mentioned | floor at the node | `mb5` |
| Incident in the audit, open operation | not mentioned | refuses | `mb5` |
| "later launches of the guest had a recovery grant" | required | not looked at; cannot be otherwise while the guard is the only way to start | either; say why |
| Bound to | "verified for the new promise" | attempt and nonce, no promise | both: the controller's close record names the promise, and the answer names the attempt |
| What L is | a guest launch, needs the join record | "L ended for good, with all that ran in it" | `ad5`; `mb5` should point to the join record |

`git merge-tree` reports one conflict, in `docs/spec/Fence-store.md`, in the list "Refused". There `mb5` still says: "A daemon that started again has
a new incarnation, so what was found before no longer counts". That is the sentence T2 found to be wrong. Keep T2's sentence and `mb5`'s other lines.

## Sentences to change

Links are written out as "text (link `target`)", relative to the file that is to be changed.

| Where | Now | Must say |
|---|---|---|
| part 1, `t2-short-seal` | "proves closed absence only if it ends at or above every durable statement about O's stream that another node holds: receiver checkpoints, copies, `DurableThrough` in choices and results, the slots that A released." | "proves closed absence only if (1) it ends at or above every statement about O's stream that is on another node's disk: receiver checkpoints, copies, `DurableThrough` in choices and results, the slots that A released; (2) where such a statement names a frame by its hash, O's stream has exactly that frame at that number, because a stream that lost its end goes on with other frames at the same numbers; and (3) O's own disk has no mark that this stream lost or may have lost something: an end set aside, a copy or book that is LOST or in doubt. The report carries that mark." |
| same | "If it ends below one of them, or one is unknown or lost, nothing becomes NO_EFFECT by it and the closure waits." | "If it ends below one of them, or has another frame there, asserted bytes are missing: `QUARANTINED`, as in G-04 (link `02-r17-streams-reconciliation.md`). If a statement that was on a disk cannot be read, or (3) fails, the closure waits. RAM that was lost with its node is no such statement. In neither case does anything become NO_EFFECT by this seal." |
| same, *Code* | "`selection.Select` does not compare them" | add: ", neither their ends nor their hashes" |
| part 8, `t2-guard-continuity`, from "A **later** check" to "was a recovery launch." | the three points and "By (3) no revocation was lost or added, …" | "A **later** check does not compare the tombstone. It asks the broker for a recorded stop (link `../Fence-store.md#recorded-stop`) of the same launch with the recorded attestation as first proof, and verifies the answer against the node's floor. It says that the launch ended and that its revocation still stands. Recovery launches and further revocations of the guest do not matter to it. A controller cannot read the broker's store, so no other form of this check exists." |
| same | "Anything else is no continuity: a lower revision, one more revocation, a missing guard, or an attested tombstone that itself held a grant." | "Anything else is no continuity: a guard below the floor or beside it at the same revision, a missing guard, or an incident of that guest in the broker's audit." |
| same, *Code* | "Until the later check exists, such an attempt stops there." | add: "`mb5` has the broker's half; nothing asks for it yet." |
| part 8, `t2-proof-per-attempt` | "the tombstone revokes exactly this launch, the operation that revoked it is COMPLETED, and later launches of the guest had a recovery grant" | "the tombstone revokes exactly this launch, and **an** operation on it is COMPLETED. The tombstone may name an earlier request for it that ended UNKNOWN. The new attempt gets the first attestation, whose digest it has to name, from the broker's store" |
| same | "an operation that ended UNKNOWN, a crash that the broker did not watch, and a launch that answered the old attempt and then died give no such record." | "a launch whose every operation ended UNKNOWN, a crash that the broker did not watch, and a launch that answered the old attempt and then died give no such record. For the last one this is dear: with A lost, a restart of B's or C's daemon during the takeover leaves only a stop of that guest, or `COLD`." |
| same | "in a format that a reviewed change defines ([slice 7])" | "(Recorded stop (link `../Fence-store.md#recorded-stop`))" |
| part 3, new bullets | "Another launch of either node ends the attempt; a new attempt chooses anew." | add: "With A lost in a cluster of three, the controller's own daemon is in the pair. So its restart ends the attempt from `D1` on." |
| same | "A launch that does not exist yet cannot be in a pair. … rule 2 helps two survivors only if the returning launch already lives at `D1`." | add: "Nor can a launch in a guest that `C3` still has to stop: the stop would end it. So a daemon of A that restarted in its old guest is no B'. With C away, rule 2 helps only after `COLD`, or after an earlier attempt has stopped A's guest; else `D1` waits until C is back." |
| part 3, rule 2 | "recovery-only launch that lives at `D1` may become" | "recovery-only launch that lives at `D1`, in a guest that no step of this attempt stops, may become" |
| part 7, P1e | "If no volume has one, no promise is built and the attempt sends nothing." | "If no volume has one, no promise can be built. So `D1` checks this and refuses with `NEEDS_OPERATOR(no-selected-slot)`, before anything is reserved or gated." |
| part 8, `t2-bytes-first`, first bullet | "are synced in the controller's control root before the INTENT that sends them." | add: "The INTENT carries their SHA-256." and later "Bytes that are missing or do not have that digest are `QUARANTINED`." |
| part 5, v1 table | "a successor carries everything forward" | "a successor carries forward what was done, not what was proved (rule (link `08-rc01-close-and-notes.md#t2-proof-per-attempt`))" |
| part 5, record layout | "Retries reuse the existing intent and add no record." | add: "Only `C3` may write a further INTENT, after the broker's `UNKNOWN` (rule (link `08-rc01-close-and-notes.md#t2-bytes-first`))." |
| same | "A step writes at most its INTENT, one HOLD …" | "A step writes at most its INTENT (`C3`: one per broker request), one HOLD …" |
| part 10 | "it carries forward all promises, selected candidates, fences, pins and configuration predecessors." | "it carries forward all promises, selected candidates, pins, configuration predecessors and the inhibition of stopped launches; the proof of a stop is asked for again (rule (link `08-rc01-close-and-notes.md#t2-proof-per-attempt`))." |
| Coordination, Supersession | "Y carries forward the promises and evidence of every attempt it supersedes." | "Y carries forward the promises and frames of every attempt it supersedes, but none of its closes or attestations (rule (link `Takeover/08-rc01-close-and-notes.md#t2-proof-per-attempt`))." |
| the seven places of F5 on closed absence | "sealed closed absence" | add once in each: "(only if the seal does not end too early (link `…#t2-short-seal`))" |
| `mb5`, Fence store, "Refused" | "A daemon that started again has a new incarnation, so what was found before no longer counts;" | T2's sentence |
| `mb5`, Fence store, "A node may conclude" | "L ended for good, with all that ran in it, and the first proof's views with it;" | add: "a daemon launch only if a join record (link `Takeover/08-rc01-close-and-notes.md#t2-launch-join`) names L;" |

## Not checked

- Whether the exact wording fits the size limits after the changes; part 9 has no room left (F10).
- The lab, FreeBSD, and `mb5`'s code beyond the recorded stop; that was read, not reviewed line by line.
- `NEEDS_OPERATOR(no-selected-slot)` is my name; I did not check it against a list of reasons.
- F3 and F4 were read, not simulated. The simulation starts its controller again without a new incarnation in the pair as far as I read, so it would not show F4.

## What ran

- Two throwaway tests at cb4a0a56, not kept: guard continuity by T2's three points over the real broker, and `selection.Select` with a stream that went on after a lost end.
- `git merge-tree`: clean with `main` 0cd7dd01; one conflict with `mb5-recorded-stop`.
- Not run: the quick set and all other suites. This branch adds one text file.
