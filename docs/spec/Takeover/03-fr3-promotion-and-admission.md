# Ownership, fencing and takeover, part 3 of 10: fr3: promotion, partner replacement and admission

> **What:** part 3 of 10 of [Ownership, fencing and takeover](../Takeover.md),
> lines 914-1453 of the old single file, moved with rebased links
> (task v55) and corrected since; by `ad5` T2 on 2026-12-24: the pair is
> chosen and recorded at `D1`, `M1` only confirms it; no launch in a guest that is
> to be stopped is in it.
> **When:** for the prospective pair, losing B, replacement
> membership, joint node and replica-set admission (nr3, EM21) and returning
> owners. **Sections:** Vocabulary; Choosing the prospective pair (A', B');
> Losing B while A stays continuous; Replacement B membership; Joint node and
> replica-set admission (nr3); Returning former A or B; and 2 more. This
> summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Promotion, partner replacement and returning owner (fr3)

Status: specification addendum, task `fz4` (RC03 of the recovery split),
2026-12-12. **Unimplemented.** Every decision below was **decided 2026-12-12
under the owner's delegation; the owner may override.** It restates the `fr3`
part of the v1 appendix ([Activation, partner changes and rejoin](10-v1-controller-and-validation.md#activation-partner-changes-and-rejoin))
in all-origin terms and **supersedes that appendix section for all-origin
operation**. It changes no codec byte and no serving-path code. The sim work
is RC14 (pair choice, promotions, B replacement) and RC15 (returning owner);
the model work is RC06. No model or runtime check was run for this addendum.

### Vocabulary

| v1 term | All-origin term |
| --- | --- |
| Primary, owner | A, the sequencer and preferred owner of the closure |
| Synchronous partner | B, A's distinct memory partner **for owner-origin operations only** |
| Asynchronous replica | A member of the installed placement R other than A and B (C in a three-node lab) |
| Writer, client node | Origin W: any member of the admitted origin set S, possibly outside R |
| Partner memory, volatile tail | The retained RAM of the memory recipient M: M = B when the origin is A, M = A when the origin is W ≠ A ([Replication protocol](../Replication-protocol.md)) |

"The partner's volatile tail" only exists for owner-origin work. For a remote
W the RAM copy is A's own view, which is lost with A; the surviving source of
W's operation is **W's durable origin stream**, collected through W's sealed
report. A recovery never treats B as holding W's operations.

### Choosing the prospective pair (A', B')

The controller chooses the prospective pair once per attempt, at `D1`
(`DISCOVERED`), and records both exact launches in its log with the COMPLETE of
`D1`, so before `D2` reserves anything. A changed
pair needs a successor attempt with fresh allocation and higher epochs/terms;
the allocated vector is never edited in place (see
[Allocation is separate from activation](09-v1-authority-and-fence.md#allocation-is-separate-from-activation)).

*Decided 2026-12-24 under the owner's delegation (task `ad5`, T2); the owner may
override:*

- The successor authorities in a broker request (`C3`) name this pair. Right
  before the INTENT of that request both launches must still be the living ones.
- `M1` confirms the pair: the same two launches, still eligible. It does not rank
  again. Another launch of either node ends the attempt; a new attempt chooses
  anew. With A lost in a cluster of three, the controller's own daemon is in the
  pair. So its restart ends the attempt from `D1` on. A node that is the same launch but not ready is waited for.
- What a candidate says at `D1` about its durable coverage is not verified yet, and
  after a cold start no survey has run. This may cost a needless transfer, never
  history (rule 5): `M1` to `M4` verify.
- A launch that does not exist yet cannot be in a pair, nor can a launch in a guest
  that `C3` still has to stop: the stop would end it. So a daemon of A that restarted
  in its old guest is no B'. With C away, rule 2 helps only after `COLD`, or after an
  earlier attempt has stopped A's guest; else `D1` is `WAITING(partner-unavailable)`
  until C is back ([who ends that](08-rc01-close-and-notes.md#t2-who-ends)).

*Before:* this section chose "at `DISCOVERED`" and recorded the pair "in the
allocation". [Part 6](06-rc02-steps-and-partner-trigger.md#closure-wide-coordination-key-codec) and
[Coordination](../Coordination.md#closure-reservation-rc02-addendum) said that A'
is not known until `M1`, which comes after the request of `C3` that has to name it.

*Code:* `transition.Materialize` chooses at `M1` among the candidates that its caller
gives it. `transition.Steps` takes only class 2 at `D1`, so the log has no place for
the pair there, and the etcd attempt record has no field for it.

1. **Eligible set.** A node is eligible for A' or B' only if it is in the
   installed R of **every** closure member, is an admitted normal member of S,
   is Alive and RecoveryReady in a launch the controller has verified, holds a
   compatible configuration/incarnation lineage and can reserve the transition
   reserve plus the complete projection, sources, claims, results and pins. A
   node outside R (including the hottest outside writer W) is never eligible;
   moving it into R is a separate placement transition (`nr3`).
2. **The replaced node.** The node whose loss caused the transition is not
   eligible as A' in that transition. A former A that returns in a new
   recovery-only launch that lives at `D1`, in a guest that no step of this attempt
   stops, may become **B' only**, and only after its
   classification below is complete and it meets the same `MATERIALIZING`
   predicate as any B'. This keeps a two-survivor closure recoverable without
   giving the old owner back its role.
3. **A' ranking.** An explicit preference recorded in the allocation request
   (for example R04's "lagging replica as A") wins among eligible nodes. No
   admin command or allocation field carries it yet: the field is reserved
   for the controller and closure-reservation work (RC10, RC14) and is
   test-only until an admin command is specified.
   An unknown or ineligible preferred node is refused, never substituted. Otherwise prefer the former B when it is eligible and
   its RAM continuity is intact, because it already holds the owner-origin
   tail. Otherwise prefer the eligible node with the longest verified durable
   coverage of the predecessor's selected cut, compared per volume on selected
   serials only, never on local stream positions. Ties go to the smallest node
   UUID.
4. **B' ranking.** Choose the distinct eligible node with the same order,
   excluding A'. If none exists, the closure waits in
   `WAITING(partner-unavailable)`. There is no automatic single-node mode; only
   explicit [emergency mode](../../Emergency-mode.md) can run without B.
5. **Ranking is an efficiency rule, never a history rule.** History is chosen
   only by the slot rules of the [state machine](01-recovery-unit-and-restart.md#all-origin-transition-state-machine).
   A' and B' both stay gated until `MATERIALIZING` holds for the complete
   selected graph; neither the ranking, a larger sequence, a smaller UUID nor
   an etcd answer waives a fetch backlog.

### Losing B while A stays continuous

**Decision: new owner-origin work is gated, and so is every slot after an
owner-origin slot that B had not retained.** This replaces the v1 rule (stop
all protected completions and possibly restart the owner's guest). Slots are
strictly serialized: every grant names its exact predecessor selected-slot
certificate ([Replication protocol](../Replication-protocol.md)), A grants the
next slot only after the current one is selected and published, and a
NO_EFFECT needs M's retained durable DECLINE "before reply/next grant". A
cannot count itself as M, and it publishes an owner-origin slot only after B
retains its RESULT. So the gate scope depends on the **head slot**, the granted
but not yet published slot at the moment A detects B's loss. The head slot is
**unretained** when the B acceptance A needs for its next step (CHOICE to
select, RESULT to publish) is missing:

| Head slot at B loss | Mechanism | Gate scope until B' is installed |
| --- | --- | --- |
| None, or a W slot (W ≠ A) | Nothing to resolve: M for that slot is A. | Owner-origin only. W+A slots keep being granted, selected and published under the unchanged installed authority. |
| Owner-origin, A has **no** durable choice | A, as origin, serializes with its own append pipeline and durably appends an `OriginChoice` DECLINE for the grant. That irrevocably rules out COMMIT. The slot is **unretained**: no second host holds the DECLINE, so A cannot select NO_EFFECT yet. | Every later slot of every origin. A grants nothing until B' retains the DECLINE. |
| Owner-origin, A has a durable COMMIT that B did not accept (no CHOICE acceptance) | The COMMIT cannot be declined. The slot is unretained. | Every later slot of every origin, until B' retains the COMMIT. Its client reply and same-ID retries wait. |
| Owner-origin, selected after B's CHOICE acceptance, but B's RESULT acceptance missing | Publication needs B's retained RESULT (`ResultEvidence` in the [AllOrigin model](../../../spec/tla/AllOrigin.tla)), so the slot stays selected but unpublished. Its result is unretained. | Every later slot of every origin, until B' retains the result. |
| Owner-origin, B's RESULT acceptance arrived before loss | The slot is retained; A publishes it normally. | Owner-origin only, from the next slot on. |

Further rules:

- A immediately stops issuing new owner-origin grants. A's own frontend
  requests get `REQUEST_REPLY` QUEUED or BUSY; none is declined by timeout.
- While no head slot is unretained, W+A slots continue: their required
  hosts are W durable plus A RAM. Reads at A continue in all cases. A's serving
  generation, view and cache domains are **not** closed, and A's guest is not
  restarted.
- An unretained head slot is resolved only by the partner replacement profile
  below (`SELECTING` to `INSTALLING`). If no B' is eligible, the closure waits
  in `WAITING(partner-unavailable)`: owner-origin only with no unretained head,
  **all** grants with one.
- A refuses every later receipt from the old B incarnation (authz plus the
  stored promise). The old B's partner rights are thereby revoked by A alone,
  so no physical fence of the old B is needed for the partner role. The old B
  node's **origin** role is separate: a crash is that origin's restart
  (`7r3`); a partition is the ordinary origin-partition path, so its
  outstanding grant is resolved before `INSTALLING` (see that row), and afterwards any frame or receipt it sends under the
  predecessor authority is refused by authority mismatch.

**Built is another way** (2026-12-31, off by default): the steps of a takeover with A as the next sequencer, with a pause ([part 23](23-a-new-partner.md)). The profile below stays the plan for a later version.

**Partner replacement profile.** Installing B' changes the authority's B
binding, so it is a closure transition with the seven phases, specialized
because A is continuous:

| Phase | Partner replacement profile |
| --- | --- |
| `DISCOVERED` | Reserve the closure and record B'. W+A grants are not gated beyond the head-slot rule above. |
| `CLOSING` | A durably revokes the old B incarnation: the transition promise is persisted before the revocation counts, and A's authz refuses the old incarnation from then on. This revocation **is** the positive exclusion of the old B's partner role. No guest stop. |
| `SURVEYING` | The missing-report rule needs both positive exclusion and durable equivalent evidence. Exclusion: the `CLOSING` revocation. Equivalent: A's continuously retained, now durably sealed owner-origin ledger, because B only ever accepts records A sent and A's owner-origin choices are on A's disk. If A's continuity is lost at any point, abandon the profile and use the crash path. |
| `SELECTING` | All slots before the head are already selected and published by A. An unretained head slot is resolved from A's continuous ledger and its exact durable choice: a DECLINE gives NO_EFFECT, a COMMIT gives that COMMIT with its fixed result; a head already selected keeps its selection and only its result is carried. The resolution is recorded as a recovery selection that links the old grant, fragment, choice and result. No other slot changes. |
| `MATERIALIZING` | B' durably holds the selected cut up to a recorded boundary slot, plus the unretained head slot's grant, fragment, choice, result and recovery selection, verified by its current-incarnation durable receipt (R15 receiver, R16 sender). This durable copy is the retention the head slot was missing. |
| `INSTALLING` | A stops issuing grants of all origins. If the head slot is a W slot, A waits until W durably chooses and A publishes it, or until W's sealed close report (or a verified equivalent after W's positive exclusion) resolves it by the ordinary slot rules: a durable DECLINE gives NO_EFFECT, a durable COMMIT is adopted, sealed closed absence gives NO_EFFECT ([only if the seal does not end too early](01-recovery-unit-and-restart.md#t2-short-seal)). Closing or fencing W alone does not resolve the slot, and a timeout never frees it, so a partitioned W makes this step wait in `WAITING(origin-close)`. A then installs the new authority with B' and the recorded selection of an unretained head, publishes that slot, sends its reply, and resumes. With no outstanding W slot this pause lasts only for the install itself. |
| `SERVING` | Owner-origin grants resume with A durable plus B' RAM. |

### Replacement B membership

**Decision: B' comes from the installed placement R of every closure member.**
In the lab that is the fixed three `hfs-test0`–`hfs-test2`, so B' is one of the
fixed members. A newly admitted node extends S and may originate writes, but it
is not in R and cannot become B' (or A') until a separate placement transition
(`nr3`) puts it in R for every closure member. The fourth-node rules of the
v1 appendix stay in force: no implicit membership change, and two arbitrary
reachable nodes never form an authorized pair. That placement transition is
specified in [Joint node and replica-set admission](#joint-node-and-replica-set-admission-nr3).

### Joint node and replica-set admission (nr3)

**Read [part 17](17-moving-a-replica.md) with it (2026-12-27):** it decides what `I6` stops, where the point
of no return is, who runs an attempt and what a restart of A means.

Status: spec section, task `o05` (EM18 of the emergency/membership split, nr3
strand), 2026-12-13, pre-zq3. **Implemented as an unwired controller and
simulator traces only** (EM21, `internal/recovery/placement`; see
[EM21 implementation decisions](#em21-implementation-decisions)); nothing in
the serving path or the daemon starts a placement attempt, and no lab run
exists. The model is EM19, the
record and policy format EM20, the controller and the sims
[M01 and F05](../Simulation.md#placement-scenarios-m01-and-f05-em18) EM21. Every
decision below is **decided 2026-12-13 under the owner's delegation; the owner
may override.**

The section covers two separate operator actions: admitting a node D into S,
and moving one replica of one volume V from a current R member X to D. Neither
changes the replication factor, the etcd voter set or the preferred owner, and
neither is ever started automatically. A fourth storage node adds no etcd
voter ([Cluster and ownership](../../Cluster-and-ownership.md#cluster-size-and-replica-placement)).
Nothing rebalances replica sets on admission, on demand or on a timer;
preferred-owner demand ([Preferred owner](../Preferred-owner.md), the "An
outside-R host W" paragraph) never starts a move, and a move never chooses an owner.

**Step 1: admission into S, with no serving rights.** D is first registered
`pending` (registry identity, exact replication addresses, pinned incarnation;
[Transport](../Transport.md)). Pending D holds nothing: no origin, no replica, no
read and no recovery-source role. Admission then extends S to S ∪ {D} for each
closure, as a closure transition with A and B continuous (the **admit
profile**, below). Once installed, D is an ordinary admitted origin: it may
originate writes under the normal rules, and its reads route to A's committed
view. D is not in R, so it is not a replica, not eligible as A' or B', not a
recovery source for any volume, and its empty disk is never counted as
recovered history. Admission never shrinks S; removing a node from S is
retirement, out of scope here.

**Registry state of D during an admit (EM20, review round 1).** The
operator flips D from `pending` to `admitted` in the registry in the same
policy revision that authorizes the ADMIT attempt (policy format 2
`Placement`); the attempt's plan is refused while D is still `pending`. A
registry-admitted D outside S is transport-eligible only: it may exchange the
attempt's `I8` and `I3` messages, and holds no origin, replica, read or
recovery-source right, because those come only from S and R of the activated
authority. If the attempt ends before `I4`, the registry flip is not rolled
back: D stays registry-admitted and outside S, with no rights, until a later
ADMIT attempt installs it or the operator sets it back to `pending` or to
`removed` in a new policy revision. *Decided 2026-12-13 under the owner's
delegation; the owner may override.*

**Step 2: placement move, one volume per transition.** An explicit operator
plan names the closure, V, X and D, and binds the observed installed authority
hash and registry revision. It is refused unless all of these hold:

- D is in the installed S of every closure member and Alive in a verified
  launch; X is in R(V); D is not in R(V).
- X is neither A nor B of the closure. Moving A or B out first needs a
  [kz3 handoff](../Preferred-owner.md) or the
  [partner replacement profile](#losing-b-while-a-stays-continuous), each its
  own transition. So A and B stay in R of every member, and the closure keeps
  a valid common pair throughout.
- |R'(V)| = |R(V)|: a move replaces, it never adds a replica.
- No other controller attempt is live for the closure.

**G10 resolved (the task text's G3: one volume versus every closure
member).** Options considered:

1. **One transition moves V's replica for every closure member at once.**
   Rejected: one pause and one pinned catch-up image would cover every
   member, one failed member aborts all of them, and nr3 asks for one replica
   of one volume.
2. **Reserve only V.** Rejected: a volume that ever had a closure reservation
   changes only through closure transitions, closures never split implicitly
   ([Coordination](../Coordination.md#closure-reservation-rc02-addendum)), and
   a V-only attempt would race with a promotion of the same closure on a
   different key set.
3. **Chosen: reserve the whole closure, change one volume's R.** The move
   takes the RC10 closure reservation for every member, so it serializes with
   promotion, admission and handoff on one key set. Only R(V) changes, so D
   becomes a replica of V and nothing else.

The eligibility rule of
[Choosing the prospective pair](#choosing-the-prospective-pair-a-b) is
unchanged: D becomes eligible as A' or B' only once it is in R of every
closure member, which takes one move per member, each its own transition. The
in-between states (D in R(V1) but not in R(V2)) are safe because A and B stay
in every R. A closure that grows during the attempt invalidates the
reservation (`D5`) and the attempt ends.

**G9 resolved (the task text's G2: what "old and new group majorities"
means).** The v1 appendix asked for a joint transition "with old and new group
majorities". Options considered:

1. **A majority of R' (two of three) durably holds each slot.** Rejected:
   all-origin protection is not a placement count
   ([All-origin recovery unit and evidence](01-recovery-unit-and-restart.md#all-origin-recovery-unit-and-evidence)).
   A remote slot is protected by W durable plus A RAM; two replicas can both
   lack W's only durable fragment, which is the counterexample of the dz3 model's `AllOriginNegativeMajority`
   configuration ([results](../../../spec/tla/AllOrigin-results.md)).
2. **A majority of S'.** Rejected for the same reason, and an empty D would
   count toward it.
3. **Every member of old R and new R durably holds the whole cut.** Rejected:
   it would require an offline or lagging replica X to catch up before it may
   leave, and it still says nothing about outside-origin sources.
4. **Chosen: a conjunction of all required holders of both
   configurations** at the install boundary b (the last published slot when A
   quiesces). No majority of R or S is ever counted.

The conjunction:

1. **Old configuration.** Every slot through b is protected under the old
   authority exactly as before: remote W durable plus A RAM, owner-origin A
   durable plus B RAM. X keeps every replica obligation (delivery cursor,
   offline-replica and retention pins) until the new authority is activated.
2. **New configuration.** D holds a verified current-incarnation durable
   receipt for the catch-up image through b (readiness, below). D's receipt
   adds a holder; it never replaces an origin's durable source or B's RAM.
3. **S and the grant frontier.** S' ⊇ S. The issued-grant frontier is the old
   authority's and is closed by A's quiesce: no grant is issued under the new
   authority until every old slot through b is published or resolved by the
   ordinary slot rules. A placement move never closes an origin, so it never
   needs sealed origin reports.
4. **Outside-origin obligations.** Every origin stream that the selected cut
   references stays bound with its source coverage, pins and unresolved
   results in the new manifest, including streams of origins outside R and of
   X as an origin. X leaves R(V), not S, so its origin rights and its unique
   durable fragments are untouched. This keeps the obligations of
   [Cluster and ownership](../../Cluster-and-ownership.md#cluster-size-and-replica-placement).

**G11 resolved (authoritative surface for R).** Options considered:

1. **Static config.** Rejected: it is node-local and loaded at start, so the
   nodes of one closure cannot switch it at one point, and a stale file would
   name a stale R.
2. **Coordination policy.** Rejected: etcd is a pointer, never authority
   ([Owner and authority discovery](01-recovery-unit-and-restart.md#owner-and-authority-discovery-g-06)),
   and a stale read must never install R.
3. **Chosen: the installed normal3 authority** (`NormalVolume.Replicas`). The
   etcd activation only selects *which* authority is activated (`I4`); the
   coordination allocation (policy format 2 and the placement record, EM20)
   authorizes the attempt and never installs R. Static config v2 lists registry
   admission (identity, addresses, `pending`/`admitted`/`removed`), never R.
   Static config v1 and policy format 1 cannot express a fourth replica: a
   node loaded from them refuses admit and placement plans.

**Catch-up image.** D receives (a) a verified [ordered closure
checkpoint](../Checkpoints.md#ordered-closure-checkpoint) (HFSNOBJ kind 2) at a
selected cut c0, carrying V's projection and the closure dependency evidence V
references (transaction decisions, claims, foreign homes, unresolved results,
pins, and every origin stream outside R with a covering cut, rule E6), and (b)
the selected suffix of V through b, via the R16 sender into the R15 receiver's
private staging (RC21). The checkpoint and its suffix base are pinned at their
source for the attempt, so retention cannot trim past c0 (RC20). Readiness is:
D's durable receipt, from its current incarnation, covering the checkpoint and
the suffix through b; replay verification against the selected cut hashes; and
the capacity reserve. A new D incarnation voids readiness until re-verified.

**Commit point.** Options considered:

1. **A's local persist of the new authority.** Rejected: activation is the
   controller's etcd transaction `I4`
   ([step list](06-rc02-steps-and-partner-trigger.md#transition-step-list-r10),
   [Coordination](../Coordination.md#closure-reservation-rc02-addendum)), and
   the crash controller's `D2` and the RC10 supersession rule read etcd's
   activation. A second, local commit point would let A and etcd disagree.
2. **Completion of `I3` at every member of S'.** Rejected for the same reason:
   installed is not activated, and `I3` has no single atomic point.
3. **Chosen: the `I4` activation transaction.** Its unknown outcome is
   reconciled by a linearizable read of `activations/<volume>`, as for every
   trigger. An authority installed by `I3` but not activated grants no right:
   the installed authority is only the one etcd's activation names
   ([G-06](01-recovery-unit-and-restart.md#owner-and-authority-discovery-g-06)).

**Step order.** The placement and admit profiles use the existing step IDs
of the [step list](06-rc02-steps-and-partner-trigger.md#transition-step-list-r10); their step sets and codes go
with the new `Trigger` values (below).

| Step | Placement profile (admit profile where it differs) |
| --- | --- |
| `D1`, `D2`, `D5` | Check the plan preconditions, reserve the closure with the new trigger, recheck. No gate (`D3`) and no RAM flush (`D4`): grants continue. |
| (none of `C1`–`C4`, `S1`–`S5`, `L1`, `L2`, `M1`–`M4`) | Nothing closes, no origin report is needed, no slot is reselected and A and B stay. If A's or B's continuity is lost, the attempt ends and the crash path runs. |
| catch-up (new step, EM20/EM21) | Record c0, pin the checkpoint, catch D up to c0 and follow the suffix. Admit profile: nothing. |
| `I6` | A quiesces grants of all origins and reports its issued frontier and head slot. **Point of no return** (below). D has already followed the suffix close to A's head, so the quiesce covers only the last slots. |
| `I7` | An unpublished outside-origin head slot is resolved exactly as in the partner replacement `INSTALLING` row; b is fixed once every old slot is published. |
| readiness (new step) | D's receipt through b. Admit profile: nothing. |
| `I8` | Instances A, B and D: persist the attempt's `TransitionPromise` (RC01). |
| `I1` | Build the successor authority: R'(V) = R(V) − X + D, or S' = S ∪ {D}, with the epochs and terms reserved in `D2`. |
| `I2` | A and B append the transition manifest (kind 18), binding b. |
| `I3` | As in the `PARTNER` scope: A, B and D are required in both profiles; every other reachable node of S' installs as written, and an unreachable one installs through its own restart and discovery path (G-06) when it returns. Requiring every node of S' would let one offline origin hold A quiesced indefinitely, for no safety gain: A refuses every predecessor acceptance once it holds the promise. |
| `I4` | **Commit point:** the etcd activation transaction for every member, `Sequencer` = A unchanged. |
| `I5` | No new frontend domain: re-verify only. |
| `V1` | A opens grants for the new manifest and delivers later slots to D as a replica. |

**Point of no return at `I6`.** Options considered:

1. **(b) A placement-scoped quiesce that the attempt's terminal record lifts.**
   Rejected: it amends the rule that no step after `D3` reopens a gate except
   `V1` of the installing attempt ("Losing after the reservation" in
   [Entry into the transition](05-rc04-generations-rc02-entry.md#entry-into-the-transition)), and a
   superseding attempt that adopts the gate would race with that reopen.
2. **The first `I8` persist** (round 1). Rejected: between `I6` and `I8` the
   attempt would have to reopen A's gate, which the same rule forbids.
3. **Chosen: `I6`.** From `I6` on, the attempt rolls forward or is superseded,
   and grants reopen only at a `V1`. An operator who wants to stop the move
   after `I6` starts the superseding re-install attempt of the crash table.
   The cost is a longer quiesce if D fails after `I6`; catching D up close to
   A's head before `I6` keeps the normal window short.

**Fence of X.** After `I4`, X's replica-role frames and receipts are refused
by authority mismatch and the role check of the new authority, which is the
fence. X keeps its incarnation, because it is still an origin. No VM stop is
needed: X is neither A nor B and its replica copy never serves a read. X
releases V's replica bytes only by protected release (`8r3`), never before
`I4`.

**Crash points of the move and their safe outcome.** Before `I4` commits, the
activated configuration is the old one; after it, the new one. There is never
a moment with two activated configurations, because the activation is one
etcd transaction whose epoch exceeds the old. A controller crash at any step
resumes by the failpoint table of the [step list](06-rc02-steps-and-partner-trigger.md#transition-step-list-r10):
query actual state, never assume rollback.

| Crash point | Safe outcome |
| --- | --- |
| Before `D2` commits | Nothing happened. |
| After `D2`, before `I6` (catch-up, readiness): the attempt is ended | The attempt ends with a terminal controller record. Its reservation stays until a later attempt supersedes it by the RC10 rule; the activated authority never changed, so serving continues. The pin is released. Old configuration. |
| During catch-up: D crashes | D's staging is private; resume from its durable receipt or restart catch-up in D's new incarnation. Old configuration; D has no role. |
| During catch-up: sender or source crashes | Resume from the pinned checkpoint; a lost pin source means restart from a new c0. Old configuration. |
| During catch-up: A or B crashes | The attempt ends and the crash path supersedes it: its predecessor is the activated old authority, so R(V) still holds X, D is not eligible and D's staging is never a recovery source. |
| After `I6`, before `I4` commits (A, B or D crashes; `I8` or `I3` done at some nodes) | Point of no return: the attempt only rolls forward to `I4` or is superseded, and A's `quiesce` gate stays closed until `V1` of whichever attempt installs a manifest. A stays quiesced meanwhile, an availability cost, not a safety one. If D is lost for good, the operator starts a superseding **re-install** attempt (trigger `PLACEMENT`, R and S unchanged, higher epochs from its own reservation) whose `V1` reopens grants under the old placement. The re-install names the stuck placement attempt in `Supersedes`; that makes it the one exception to the live-attempt refusal below and to the superseders listed in "Losing after the reservation", and only for an attempt past its `I6` (decided 2026-12-13 under the owner's delegation, review round 3; the owner may override). It has no D: its `I8` and `I3` cover A and B only. A superseding attempt reads the old activation, so its predecessor is the old authority and A'/B' come from the old R; an authority installed by `I3` but never activated holds no right. The issued-grant frontier is unchanged by the quiesce. |
| `I4` outcome unknown | A linearizable read of `activations/<volume>` decides: naming this attempt means new configuration, otherwise old. |
| After `I4`, before `V1` (A not yet told) | New configuration. `V1` is resent; if A crashed, crash recovery reads the new activation as predecessor: D is in R'(V) with a durable copy through b, X is still in S with its bytes pinned. |
| After `I4`, before X's release | New configuration. X's pins hold its copy until protected release. |

The same table holds for the admit profile with no catch-up or readiness step:
before `I4` D is registry-admitted but outside S and holds no right beyond
transport eligibility for the attempt's own `I8` and `I3` exchanges and a
promise floor; after it D is in S. (Amended by EM20, review round 1: D must
be registry-admitted before `D2` because it takes part in `I8` over
transport, and a pending node's frames are refused. Decided 2026-12-13 under
the owner's delegation; the owner may override.)

**F05 races.** At most one live controller attempt per closure. A crash path
(`SEQUENCER`, `COLD`) or a `PARTNER` attempt takes priority over a placement or
admit attempt: before `I6` the placement attempt ends; from `I6` on the other
attempt supersedes it. Either way the other attempt reserves the closure in its
own `D2`, so its epochs and terms, and so its promises, exceed the placement
attempt's (`E = 1 +` the largest epoch over every superseded reservation,
[Coordination](../Coordination.md#closure-reservation-rc02-addendum) "Reserved
history"); it adopts A's `quiesce` gate, and only its own `V1` reopens grants
("Losing after the reservation" in [Entry into the transition](05-rc04-generations-rc02-entry.md#entry-into-the-transition)). Preconditions are
then rechecked against the newly activated authority. A plan naming D before
D is in S, naming X equal to A or B, naming a volume whose R changed, or
arriving while another attempt is live is refused, never merged into one
transition (except the re-install that supersedes a placement attempt stuck
after `I6`, see the crash table). A kz3 handoff to D is refused until D is in R of every member.

**Trigger values.** The RC10 attempt record's `Trigger` (today 1 sequencer,
2 partner, 3 cold) gains two values, `PLACEMENT` and `ADMIT`, in EM20, together
with their step sets and the codes of the catch-up and readiness steps. Both
take the closure reservation, as every trigger does: `PARTNER` runs `D2` "As
written" in [RC02b](06-rc02-steps-and-partner-trigger.md#partner-trigger-step-scoping-rc02b); the refusal of
`Trigger` 2 in Coordination's RC10 decisions records the code state before
RC02b. The `I6`, `I7` and `I8` rows of the step list say "`PARTNER` only"
today; EM20 widens them to `PLACEMENT` and `ADMIT` (for `I8`, instances A, B
and D), so the profile does not contradict the rule that a step outside its
trigger's set fails closed.

**EM20 assignment** (task `q05`, 2026-12-13; decided under the owner's
delegation, the owner may override). `PLACEMENT` = 4 and `ADMIT` = 5
(`coord.TriggerPlacement`, `coord.TriggerAdmit`); the reservation code
refused both until EM21 and accepts them since. The catch-up step is `P1`,
code 107, `placement.catchup`, and the readiness step `P2`, code 108,
`placement.readiness` (the free codes after `I10`; codes need not follow
table order, as for `I6`–`I10`). Step sets, in table order: `PLACEMENT` move
runs `D1`, `D2`, `D5`, `P1`, `I6`, `I7`, `P2`, `I8`, `I1`, `I2`, `I3`, `I4`,
`I5`, `V1`; `ADMIT` and a `PLACEMENT` re-install run the same without `P1`
and `P2`. `I2` appends the placement manifest kind 28 instead of kind 18, and
`P2` completes on D's kind-29 readiness record
([Normal format](../Normal-format.md#placement-transition-kinds-28-and-29-em20-addendum)).
The authorizing coordination allocation is policy format 2's `Placement`
([Coordination](../Coordination.md#policy-format-2-em20-addendum)).

Not covered here: changing the replication factor, removing a node from S,
moving A or B directly, and emergency-mode moves (refused while an emergency
policy or `loss_hold` names a member).

#### EM21 implementation decisions

Status: implemented, task `r05` (EM21), 2026-12-13, pre-zq3:
`internal/recovery/placement` (plan check, successor, controller actions,
participant side, catch-up helpers), the `PLACEMENT` and `ADMIT` step sets in
`internal/recovery/transition`, and the reservation accepting triggers 4 and
5. Unwired: no daemon, `fsservice` or `normalnode` code calls it, and policy
format 2 is still not read from coordination. Every decision below is
**decided 2026-12-13 under the owner's delegation; the owner may override.**

- **Reuse.** An attempt runs on the RC09 controller and step store with the
  step set of its trigger; `placement.Actions` supplies `DISCOVERED`,
  `INSTALLING` and `SERVING`, and the phases the profile never runs refuse.
  `I3` verifies the kind-28 graph and then calls `transition.InstallLocal`.
- **Plan refusal.** `placement.Check` refuses before anything is written:
  wrong closure, stale authority hash or registry revision, an emergency
  policy, another live attempt, X = A or B, X not in R(V), D in R(V), D
  registry-pending, D outside S (move) or inside S (admit), D or the pair
  unreachable. A re-install is admitted only against exactly one live
  `PLACEMENT` or `ADMIT` attempt past the INTENT of its `I6` (review round 1: an `ADMIT`
  attempt stuck there holds A's gate closed the same way, so the re-install
  covers both; S stays unchanged and the admission is started again). An
  attempt of any other trigger is never superseded by a re-install. `D1` and
  `D5` repeat the check; a plan that no longer passes (for example a moved
  registry revision) ends the attempt as superseded, and no later step
  reserves, quiesces, installs or activates.
- **Reservation.** `D2` supersedes a reserving attempt only if the plan names
  it, it activated the authority that the plan names, or the controller's own
  store shows it ended; otherwise the attempt ends at `D2`. Any later step ends the
  attempt as soon as the reservation names another attempt, including after
  `I4`: a completed `I4` whose activation a superseding attempt has replaced
  stays valid evidence, and the next step ends the attempt.
- **Before `I6`.** `P1` and a look right before the INTENT of `I6` end the
  attempt when A or B is not reachable in its installed launch, so the crash
  path or `PARTNER` goes first. From that INTENT on the attempt only rolls
  forward or is superseded
  ([part 17](17-moving-a-replica.md#the-point-of-no-return), 2026-12-27).
- **Staging view.** The R15 receiver opens only at a member of R(V). D
  therefore opens its catch-up receiver under `placement.StagingView`: the
  predecessor with D added to R(V). The view is private to D, never installed
  in an authorizer, never activated, and hashes differently from the
  predecessor, so D's staged bytes grant nothing and D is no recovery source
  before `I4`. Open point: the receiver verifies the pinned checkpoint and
  its `BASELINE_REQUIRED` policy against its own configured authority, so
  under a staging view both must be issued for that view; a receiver mode
  that stages outside R(V) while verifying against the predecessor is not
  implemented (the receiver is outside EM21's files).
- **Readiness.** `P1` completes on D's receipt (pinned checkpoint installed,
  copies flushed). `P2` is answered by D's current incarnation from durable
  state, so a D restart before `P2` is re-verified by `P2` itself.
  `placement.Ready` (review round 1) compares, for every stream cut it is
  given, D's durable head with the cut: the copy is `OK`, ends exactly at
  `Through`, and the last frame's reference, read from D's own latest durable
  checkpoint frame (`placement.ReceiverCopy.Head`), equals the cut's `Last`.
  A cut without `Last`, a copy that ends before or past the cut, or a
  checkpoint behind the copy is not ready. `Replay` is the SHA-256 of those
  compared cuts. Limits, stated plainly: frames below the head are not read
  again at `P2` (the receiver verified each at ingest; it exposes no reader
  for a copy), and the per-stream cuts are not part of the controller's `P2`
  request, which carries the slot boundary only. Whoever wires D must derive
  them from the holders' streams at the boundary; the controller checks the
  record's attempt, volume, predecessor, boundary cut and reserve, and does
  not recompute `Replay`. After `P2`
  a new D incarnation voids the readiness: `I8`, `I2`, `I3` and `I4` hold in
  `WAITING(readiness-voided)`, and the way out is a re-install (then a fresh
  move).
- **Promise.** The placement promise carries the reserved epoch and term and,
  as `Exclusions`, the selected certificates of the boundary cut (nothing is
  excluded: no node is closed; [P1e](07-rc09-rc12-rc01-promise-store.md#t2-exclusions)). `I8` and `I3` are required at A, B and D
  (A and B for a re-install); `I3` is also offered, best effort, to every
  other reachable node of S'.
- **Manifest.** `Frontend` is `transition.FrontendFor(attempt)`; `Reservation`
  is the SHA-256 of the canonical attempt record. Kind 28 names no origin
  stream: C's stream stays bound through the pinned closure checkpoint that
  D's readiness record names.
- **Gate.** `placement.Gate` is A's quiesce gate: `I6` closes it for an
  attempt at its reserved epoch, a higher epoch adopts it, and only the
  holder's `V1` reopens it. It is in memory only and
  [need not be more](17-moving-a-replica.md#a-restart-of-a).
- **Fence of X.** X is no `I8` instance and holds no promise of the attempt.
  After `I4` it is fenced by what the others refuse: A, B and D cannot
  install the predecessor again (promise floor), and a receiver under the
  successor refuses X's predecessor stream by authority mismatch.

### Returning former A or B

A former A or B always boots `RECOVERING` in a new launch, with workloads and
publication inhibited. Its old launch stays revoked. Before it holds any role,
each frame of its old local streams is classified against the **installed
successor manifest**:

| Class | Condition | Treatment |
| --- | --- | --- |
| `REQUIRED_SOURCE` | The successor manifest references the frame as a durable source (for example an adopted durable COMMIT), or a retained obligation still needs it (offline replica, checkpoint, transaction, result or snapshot pin). | Keep it in place and pinned. The stream continues under the new launch ([G-04 route](02-r17-streams-reconciliation.md#old-journal-stream-continuation-and-torn-tails-g-04-stream-route)). Release only through the protected release rules (8r3). |
| `COVERED` | Byte-identical to a selected fragment that a verified durable source elsewhere already holds. | Keep it; it may serve as a further source. Release only through protected release. |
| `DIVERGENT_SUFFIX` | No durable choice that the successor adopted: candidate, PREPARED or staged frames whose grants the successor resolved NO_EFFECT by durable DECLINE or sealed closed absence; a torn final frame n **only if it passes the [G-04 test](02-r17-streams-reconciliation.md#old-journal-stream-continuation-and-torn-tails-g-04-stream-route)**, run against the sealed survey's acceptance evidence: every retained durable-prefix assertion for that stream (CHOICE and RESULT `DurableThrough`, `Durable.Through`, `NormalFrontier.Durable`, `NormalRecovery` sources, barrier or frontier `SourceCoverage.Through`) is below n; and the node's own derived state past the selected cut (applied tree, published view). | Preserve read-only with original identities in an evidence tree (the RC15 generalization of `torn-evidence`), never replay it, never concatenate it into the successor stream. |
| `CONFLICT` | Durable COMMIT, DECLINE, grant or same-key bytes that contradict the successor manifest, for example a durable COMMIT where the successor proved closed absence; or a missing or partial frame n where any retained durable-prefix assertion for that stream is n or more (bytes asserted durable are missing: corruption, not a torn write, per G-04); or a missing or bad frame before a later frame. | The existing contradictory-evidence rule applies: preserve both copies and quarantine the affected closure. The selected history is never rewritten automatically. |

After classification, the node catches up from current authority (R15
receiver, R16 sender, or a pinned checkpoint plus suffix) and installs the
current configuration in its new incarnation. Only then is it a passive
eligible replica, or B' under the pair rules above.

### No automatic failback

A returning former A never reclaims A by itself. It can become A again only
through [`kz3` demand handoff](../Preferred-owner.md): it must be an eligible
placement host, win the demand evaluation, and wait out the minimum tenure of
the current A and the cooldown after the last transfer attempt. That is a full
cooperative transition, not a resumption. A takeover attempt that names the
former A as A' only because it was the former owner is refused.

### Restated scenarios

| ID | Restated fault | Required result | Model evidence |
| --- | --- | --- | --- |
| R01 | Kill A after its durable owner-origin append and B's RAM acceptance, before B persists. Variant: kill A while remote W's durable fragment is held only in A's RAM view. | Owner-origin: A's intact disk (read by a recovery-only reporter after exclusion) and B's sealed RAM tail are both sources; the tail is persisted durably on A'/B' during `MATERIALIZING`. Remote W: the source is W's disk via W's sealed report, never B's partner RAM. W may be B's node itself (in the existing seeds op 1's origin is B, `AllOrigin.tla:17`); then B's node supplies W's durable stream, not a partner tail. Acknowledged operations survive. | W variant: existing `AllOriginRecovery*` seeds (`OwnerOrigin = FALSE`, `LossNode = "A"`, `Transition = "crash"`). Owner-origin variant: new RC06 cfg `AllOriginRecoveryOwnerOrigin`. |
| R04 | Choose lagging C as A' (by allocation preference). | All workload I/O on C stays gated until the complete selected graph is fetched from the survey sources and durable on C and a distinct B', and C has applied it. | Existing seeds model the pair {B, C} unordered (`AllOrigin.tla:572`); new RC06 cfg `AllOriginPairChoice` plus negative `AllOriginNegativeLaggingServe`. |
| R06 | Fail one VM while three closures have different A. | Per closure: lost A takes the crash path; lost B takes the partner replacement profile: owner-origin is gated, and if the head slot was an owner-origin slot B had not retained, every later slot of that closure is gated until B' retains it ([head-slot rule](#losing-b-while-a-stays-continuous)); lost C only keeps its delivery obligations. No unrelated stall beyond declared whole-VM collateral. | Composition of the per-role cfgs: `AllOriginRecovery*`; for lost B, existing `AllOriginOwner` and `AllOriginWitnessLate` (`OwnerOrigin = TRUE`, `LossNode = "B"`, `Transition = "none"`) as partial evidence plus new RC06 `AllOriginPartnerReplace` with an unretained head slot; existing `AllOriginRestart` for a replica-only restart. No multi-closure cfg. |
| R07 | Return the former A with a divergent uncommitted suffix after activation. | `RECOVERING`, per-frame classification above, divergent suffix preserved, catch-up from current authority, no failback except `kz3`. | New RC06 cfg `AllOriginReturn` plus negative `AllOriginNegativeFailback`. |

