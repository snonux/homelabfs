# Ownership, fencing and takeover, part 6 of 10: RC02: R10 step list, partner trigger and codecs

> **What:** part 6 of 10 of [Ownership, fencing and takeover](../Takeover.md),
> lines 2418-2764 of the old single file, moved with rebased links
> (task v55) and corrected since; by `ad5` T2 on 2026-12-24: rows `D1`, `C3`,
> `C4`, `S3`, `M1` and `I5`, and what the promise lists; the rules are in part 8,
> "Proofs and requests in the steps".
> **When:** for the R10 transition step list, partner-trigger
> scoping (RC02b, SN04), the coordination key codec, forwarded report and
> admin status. **Sections:** Transition step list (R10); The successor
> authority on a node's disk (T18); Partner-trigger step
> scoping (RC02b); Closure-wide coordination key codec; Forwarded report and
> transition manifest; Admin status fields; Open after RC02. This summary is
> not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
### Transition step list (R10)

Each row is one step type. The code is `phase × 16 + n` (u16), the phase
numbers are `DISCOVERED`=1 … `SERVING`=7. Each trigger runs its own step set in
table order: `SEQUENCER` and `COLD` every row except `I6`–`I10`, `P1` and `P2`,
`PARTNER` the set of [RC02b](#partner-trigger-step-scoping-rc02b), and
`PLACEMENT` and `ADMIT` the sets of
[joint admission](03-fr3-promotion-and-admission.md#joint-node-and-replica-set-admission-nr3) (EM20). The rows `I6`–`I10` sit
before `I1` in the table but keep codes 102–106, so the codes of `I1`–`I5` do
not change. A step outside its trigger's set is never run and writes no
record; a record with such a step code fails closed. Steps
marked **P** are per-participant: they run once per instance (`Instance` =
node UUID, as defined in the record layout) and complete when every required
instance completed. Unmarked steps have no participant side: they read, decide
or talk only to etcd or the broker. An INTENT record is
synced before the side effect; a COMPLETE record is written only from the
listed evidence. The idempotency key of every side effect is (attempt, code,
instance): a retry sends the same stored bytes, never a new request. Only `C3` may
follow a broker's `UNKNOWN` with a new request ([rule](08-rc01-close-and-notes.md#t2-bytes-first)).

| ID | Code | Step | P | Side effect after INTENT | COMPLETE evidence |
| --- | ---: | --- | :-: | --- | --- |
| `D1` | 17 | `discover.closure` | | None (reads only): transitive closure from manifests, joins, transactions, homes, pins and folded 7r3 evidence; then the [pair](03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b), from a read-only status query of each candidate. | Closure members and predecessor authorities (2), and the pair's two launches (6); any unknown dependency is `WAITING(discovery)`, and no selected slot at all is `NEEDS_OPERATOR(no-selected-slot)` ([P1e](07-rc09-rc12-rc01-promise-store.md#t2-exclusions)). |
| `D2` | 18 | `discover.reserve` | | Closure reservation transaction in etcd. | Linearizable read of `transitions/<attempt>` and every `reservations/<volume>` naming this attempt (5). A failed compare is a lost race: the attempt has sent nothing to participants and ends, or supersedes by the coord rule. |
| `D3` | 19 | `discover.gate` | P | Every reachable node of the closure: close the closure's gates at the trigger's scope (closure-scoped, monotonic): for `SEQUENCER` and `COLD` all new grants and publication, marking all destinations non-serving; **the old A then answers no reads either**, which closes no view domain (cached reads go on, a reply may be on its way), so `C3` stays the only proof ([part 14](14-the-rights-of-a-serving-node.md#reads-after-a-stop)); for `PARTNER`, where reads and publication go on, only A, at the head-slot scope ([RC02b](#partner-trigger-step-scoping-rc02b)). | Acknowledgements of the reachable nodes (6). An unreachable node is closed in `CLOSING`, not here. |
| `D4` | 20 | `discover.preserve-ram` | P | Each live holder of owned RAM (A, B, M ledgers): flush its pending grant and acceptance frames durably. | Refs of the flushed frames (1), or the holder's explicit statement (6) that nothing was pending or that RAM is lost ([T5](07-rc09-rc12-rc01-promise-store.md#stored-answers-and-record-codecs-t5)). Never a voluntary stop before this. |
| `D5` | 21 | `discover.recheck` | | None: discovery again under the reservation and the gates. | Same members as `D1`. A larger closure writes SUPERSEDED and starts a new attempt that supersedes this one. |
| `C1` | 33 | `close.promise` | P | Send the attempt's `TransitionPromise`; the participant persists it before it acknowledges (RC01). | Acknowledgement binding the exact promise (6). A participant with a higher promise ends this attempt (SUPERSEDED). |
| `C2` | 34 | `close.rights` | P | Each node in each old S: positively close sequencer, origin-choice and used partner rights, serialized after pending appends and syncs. | Close acknowledgement (6) carrying the ref of one old-authority frame of the participant (1), named as its [last frame](12-participant-messages.md#what-a-node-says-of-its-frames). It proves that this frame is there: no frontier and no upper bound, for no journal. *There is none* proves no absence and completes nothing by itself. What the node has comes from `S1`. |
| `C3` | 35 | `close.domains` | P | Each node hosting old domains: frontend barrier close, or a `native-vm-stop-v1` broker request whose bytes, nonce and [pair](03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b) included, are [stored before the INTENT](08-rc01-close-and-notes.md#t2-bytes-first). | Barrier acknowledgement (6) or verified fence attestation (4), which closes a daemon launch only [through its join record](08-rc01-close-and-notes.md#t2-launch-join). Unknown or failed is `WAITING(close:<node>)`. |
| `C4` | 36 | `close.verify` | | None. | Every old sequencer, origin, partner and domain right in the closure inventory has a `C2` or `C3` completion, by the rule [one close per old launch](08-rc01-close-and-notes.md#t2-close-per-launch). |
| `S1` | 49 | `survey.request` | P | Each node in each old S and each used A/B ledger: return its sealed close report. | The report frame (1): `OriginCloseReport` or `LifetimeSeal`, verified; an `OriginCloseReport` must carry this attempt's promise. |
| `S2` | 50 | `survey.preserve` | P | Each reachable member of R: append each received report as a forwarded report (kind 17) and keep the bytes it references. `M2`/`M3` add any report the pair does not hold yet. | Durable refs of the forwarded frames (1). A report too large to forward is `NEEDS_OPERATOR(report-too-large:<launch>)`. |
| `S3` | 51 | `survey.exclusion` | | None beyond `C3`: collect the positive close of every old access and choice domain. | For every old launch [one of the two](08-rc01-close-and-notes.md#t2-close-per-launch): its own recorded `CLOSED(P)` answers (6), or an exclusion or fence attestation (3, 4). A fence never stands in for a report. |
| `S4` | 52 | `survey.equivalents` | | None: build a `ReportEquivalent` for each missing report under the rules above. | Verified equivalents (1); otherwise `WAITING(report:<launch>)`. |
| `S5` | 53 | `survey.close` | | None. | Every predecessor S member and used ledger has a report or equivalent. |
| `L1` | 65 | `select.frontier` | | [Both nodes of the pair](19-the-successor.md#the-choice-at-both-nodes) in one round with `L2`: verify the complete issued-grant frontier. | Frontier digest; unknown frontier is `NEEDS_OPERATOR(frontier)`, as only a new survey can have more. |
| `L2` | 66 | `select.resolve` | | None: resolve every slot (RC11). | Digest of the ordered cut with source coverage; a contradiction is `QUARANTINED`. |
| `M1` | 81 | `materialize.pair` | | None: confirm the pair recorded at `D1`, [never choose another](03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b); a read-only status query of each. | Both actual incarnations, the same as at `D1`, RecoveryReady (6). |
| `M2` | 82 | `materialize.write-a` | P | Prospective A (one instance): with every frame there since `S2`, write [the `NormalRecovery`](19-the-successor.md#the-choice-at-both-nodes) (kind 10), durably. | A's durable receipt of the exact refs from its actual incarnation (1, 6); never an applied maximum. |
| `M3` | 83 | `materialize.write-b` | P | Prospective B (one instance): the same. | B's durable receipt (1, 6). |
| `M4` | 84 | `materialize.verify` | P | A and B: verify replayability and build the logical view behind gates. | Matching view digests from A and B (6). |
| `I6` | 102 | `install.quiesce` | P | `PARTNER`, `PLACEMENT` and `ADMIT` only, instance A: stop grants of all origins ([RC02b](#partner-trigger-step-scoping-rc02b)). | A's acknowledgement with its issued frontier and head slot (6). |
| `I7` | 103 | `install.origin-close` | P | `PARTNER`, `PLACEMENT` and `ADMIT` only, instance W of an unpublished W head slot (none otherwise): the close request of RC02b, sent only after A reports no live session to W's launch. | A's publication of the head slot (1, 6), or W's sealed report carrying this attempt's promise (1); otherwise `WAITING(origin-close)`. |
| `I8` | 104 | `install.promise` | P | `PARTNER` (instances A and B'), `PLACEMENT` and `ADMIT` (instances A, B and D; a re-install A and B) only: send the attempt's `TransitionPromise`; persisted before the acknowledgement (RC01). | Acknowledgement binding the exact promise (6), as `C1`. |
| `I9` | 105 | `install.seal` | P | `PARTNER` only, instance A: append A's sealed `OriginCloseReport` for its owner-origin lifetime. | The verified report frame (1) carrying this attempt's promise. |
| `I10` | 106 | `install.recovery` | P | `PARTNER` only, instances A and B': append forwarded reports (kind 17) and the `NormalRecovery` (kind 10) of RC02b. | Durable refs at A and B' (1). |
| `P1` | 107 | `placement.catchup` | P | `PLACEMENT` move only, instance D: record c0, pin the checkpoint at its source, catch D up to c0 and follow V's suffix ([joint admission](03-fr3-promotion-and-admission.md#joint-node-and-replica-set-admission-nr3)). | D's durable receipt for the checkpoint and the suffix so far, from its current incarnation (1, 6). |
| `P2` | 108 | `placement.readiness` | P | `PLACEMENT` move only, instance D: append the kind-29 readiness record through b. | The verified kind-29 ref (1) whose `Through` is V's cut at b. |
| `I1` | 97 | `install.authority` | | None: build the successor `NormalAuthority` with the epochs and terms reserved in `D2`, which exceed every validated promise. | The authority object (2). |
| `I2` | 98 | `install.manifest` | P | A and B: append the transition manifest (kind 18). | Durable manifest refs at A and B (1). |
| `I3` | 99 | `install.participants` | P | A and B, [not the node of the lost A](19-the-successor.md#the-authority-its-manifest-and-the-activation): store the authority object [beside the old one](#the-successor-authority-on-a-nodes-disk-t18), under the promise. It is installed only once `I4` was read. | Installation acknowledgement (6). |
| `I4` | 100 | `install.activate` | | Activation transaction in etcd: successor grants and `activations/<volume>` for every member. | Linearizable read (5). |
| `I5` | 101 | `install.barriers` | P | Each node hosting a new frontend domain: re-verify old-domain exclusion and guard continuity, then register the fresh frontend generation and cache barriers. | Re-check of [what closed each old launch](08-rc01-close-and-notes.md#t2-close-per-launch): its attestation (3, 4) with the broker's [recorded stop, asked anew](08-rc01-close-and-notes.md#t2-guard-continuity), or its recorded answers (6); and barrier acknowledgements (6). |
| `V1` | 113 | `serve.open` | P | A and B: open observations and grants for the manifest. | A reports `SERVING` for the exact manifest ref (6). Then FINISHED. |

**Failpoints (for RC13).** Every step has exactly four controller failpoints,
named `<ID>.before-intent`, `<ID>.after-intent`, `<ID>.after-effect` and
`<ID>.after-complete`. Steps without a side effect use the same names; their
`after-effect` point lies after the evaluation. Each per-participant step adds
two participant failpoints on the participant's side,
`<ID>.participant-after-persist` (persisted, not yet acknowledged) and
`<ID>.participant-after-ack`. A restart at each point does this:

| Point | Resume |
| --- | --- |
| `before-intent` | Nothing was sent; run the step from the start with fresh reads. Bytes [already stored](08-rc01-close-and-notes.md#t2-bytes-first) for it are used, not built again. |
| `after-intent`, `after-effect` | The outcome is uncertain. Query actual state (etcd linearizable read, participant query by the idempotency key, broker query by nonce) and complete from that evidence or resend the identical request. Never assume rollback. |
| `after-complete` | Re-verify the evidence, then go to the next step. |
| participant points | The participant answers the resent request from its persisted state; a second persist of the same request is a no-op. |

RC13 asserts at every point: no double activation, no second etcd allocation
for the attempt, no repeated completed side effect, no lost history, and a
bounded number of restarts. Failpoints are enumerated per trigger, over the
steps that trigger runs. `SEQUENCER` and `COLD` run 26 steps (all rows except
`I6`–`I10`), giving 104 controller failpoints. Their 14 per-participant steps
(`D3`, `D4`, `C1`, `C2`, `C3`, `S1`, `S2`, `M2`, `M3`, `M4`, `I2`, `I3`,
`I5`, `V1`) add two participant failpoints per instance; in particular
`M2.participant-after-persist` is "A durably holds the graph and crashed
before its receipt". Their other 12 steps (`D1`, `D2`, `D5`, `C4`, `S3`,
`S4`, `S5`, `L1`, `L2`, `M1`, `I1`, `I4`) have none. `PARTNER` runs 23 steps
(92 controller failpoints); its per-participant and participant-free steps
are listed in [RC02b](#partner-trigger-step-scoping-rc02b).

**Holds.** Any step can enter a hold without losing progress. WAITING retries
with bounded backoff; NEEDS_OPERATOR and QUARANTINED stop until an explicit
action. A hold never skips a step and no wait deadline completes one.

### The successor authority on a node's disk (T18)

**Built as a library** on 2026-12-27 (`ad5` T18; `SuccessorFiles` in
`internal/normalnode`). `I3` stores by it (T12, 2026-12-30); no start chooses by it yet.

**Storing.** `I3` answers only after the successor is on the node's disk. It gets a file of
its own beside the installed authority file, `<file>.successor-<SHA-256 of the
authority, hex>`; the installed file is not written, renamed, linked or removed. The
bytes are synced under a temporary name, renamed, then file and directory are synced.
The same authority again is answered after the same syncs, for the process that
wrote it may have ended before its own. After a failed sync of the directory, or of a file that has
its name, this process stores and chooses nothing more. A new file whose bytes fail to sync never gets a name; the next try writes another.
A name that leaves no room for the successors' (75 bytes more) is refused before anything is asked.

- **One file per authority, up to 16.** An attempt that ends between `I3` and `I4` leaves a
  successor that nobody activates; the next attempt stores its own beside it. One name for
  all would have to replace bytes that etcd may be about to name. None is removed to
  make room: at the [bound](21-a-node-that-comes-back.md#what-a-takeover-leaves-behind) `I3` is refused by name.
- **Refused before `I4` is what a start could not choose:** another cluster, registry, closure,
  recovery generation or set of volumes (or a volume of another generation), an older registry
  revision or manifest version, a [fence](../Transactions/03-sn20-schemas-sn23-phases.md) of the predecessor that is missing, an epoch that is not higher for every volume, a node that is not admitted, or
  predecessors of which this disk has none. A predecessor is the installed authority or a
  stored successor, which must be followed too. *Open:* no spec says whether a takeover raises the
  manifest version, so an equal one is accepted.
- **Beside them** lies `<file>.activation`, [what this node saw activated](19-the-successor.md#the-kept-activation). A start whose etcd has neither that nor one behind it chooses nothing (`ErrActivationLost`). `authority-replace` refuses while that file or a successor of the installed authority is there.
- **Leftovers.** At most one temporary file is left by a write that was cut; the next one removes it.

**Choosing at a start** depends on the installed file, the stored ones and etcd's activation, read
for every volume of the installed authority:

| Etcd's activation | The start |
| --- | --- |
| names the installed authority | keeps it; after `C1` the promise floor refuses it, and the node waits |
| names a stored successor | takes that one, after the checks above, with the activation's lineage as predecessors |
| names a stored one that does not follow, or that descends from none that this disk has | no authority: refused (`ErrNotSuccessor`), the `QUARANTINED` of [G-06](01-recovery-unit-and-restart.md#owner-and-authority-discovery-g-06) |
| names one that is not on this disk | no authority: waits (`ErrSuccessorAbsent`) |
| none for any volume | no authority: waits (`ErrNoActivation`) |
| cannot be read: unreachable, denied, invalid | no authority: waits (`ErrActivationUnread`) |
| differs between the volumes, or some have none | no authority: not used, but **looked at again** (`ErrActivationMixed`): `I4` may lie between two of the reads |
| names other launches than its authority as sequencer or partner | no authority: refused (`ErrActivationRoles`) |

**The old authority is never the answer to a question that etcd did not answer.** The choice gives no
right: floor, grant and all other checks of an install still follow.

**A damaged file** (torn, not canonical, a link, another mode, or not the authority of its name) is
refused by name (`ErrSuccessorFile`) and kept. Only the file that etcd names is read, and those that its
lineage names. So a damaged leftover of another attempt holds nothing: etcd's hash
leads to exact bytes, and what lies beside them says nothing about them. A damaged
*predecessor* does hold the node, since the descent (G-06) cannot be shown without it.

**The way out of a damaged file,** for an operator, whether etcd names it or its successor's lineage does.
Repeating `I3` does not help, as nothing is replaced.

1. Move the file out of the directory and keep it. Remove no other: without the predecessor of the active authority the node waits too.
2. Store the same bytes again under the same name, from another node that has the file of that name: regular, mode 0600, of the
   daemon's user. The hash in the name proves them, so it does not matter who brought them.
3. Start the node. It checks the file like any other, syncs it and chooses again.

**Open:** who removes stored successors, and who puts the chosen one in the place of the installed
file. Until then the installed file stays the first authority, and each start chooses again. What must be built
before a start calls this: [the conditions of T9 and T12](../../design/Takeover-in-the-daemon.md#conditions-of-t9-and-t12-from-t18).

### Partner-trigger step scoping (RC02b)

Status: specification, task RC02b of the recovery split, 2026-12-12.
**Implemented in the controller** by SN04 (2026-12-13, pre-zq3): the
`PARTNER` step set, `I6`–`I10` and their failpoints in
`internal/recovery/transition`, simulated in R10 with glue participants (see
[SN04 implementation decisions](#sn04-implementation-decisions)). No real
participant implements the `PARTNER` scopes; a daemon replaces B by [another way](23-a-new-partner.md) (trigger 7, the steps of `SEQUENCER`). Every decision in this subsection is **decided 2026-12-12
under the owner's delegation; the owner may override.** It scopes the
[step list](#transition-step-list-r10) for a `PARTNER` attempt so that the
attempt follows RC03's
[partner replacement profile](03-fr3-promotion-and-admission.md#losing-b-while-a-stays-continuous). It changes
no codec byte and no `SEQUENCER`/`COLD` row. RC09 implements it with the
controller, RC13 adds its failpoints, and RC14 simulates it.

**The ordering problem.** RC01 makes a persisted promise refuse every later
acceptance under the predecessor authority at that node
([P2](07-rc09-rc12-rc01-promise-store.md#where-a-participant-persists-its-promise-p1)), and it makes the floor
come before any close report, equivalent or recovery record that embeds the
promise (write order, P1). If A persisted the promise at `CLOSING`, as the
profile's `CLOSING` row says, A would at once refuse the W+A acceptances that
the profile keeps running until `INSTALLING`. The same holds for any W node
that received the promise. Options considered:

1. Persist the promise at `CLOSING` and let it refuse only owner-origin work.
   Rejected: it needs a scoped promise, which the 3.0 `TransitionPromise`
   cannot express, and it changes RC01's P2 rule.
2. Gate all origins from `CLOSING` on. Rejected: it turns every B loss into a
   closure-wide stall for the length of the bulk copy to B', which the profile
   rules out.
3. **Chosen:** before A quiesces, the `PARTNER` attempt persists no promise
   and appends no frame that embeds one. `CLOSING` revokes the old B
   incarnation through A's authz alone. The promise, A's sealed owner-origin
   report, the equivalent for the old B ledger and both `NormalRecovery`
   records are written only after `I6` (A stops grants of all origins) and
   `I7` (the head slot is resolved), when refusing every predecessor
   acceptance is exactly what is wanted. This amends the timing in the
   profile's `CLOSING` row ("the transition promise is persisted before the
   revocation counts") and in its `SURVEYING` row ("now durably sealed") for
   the controller. The profile's text is read with this amendment; the
   exclusion and equivalent it names are unchanged. RC01's P6 inventory,
   positive-close and gate rules are amended for `PARTNER` in
   [Amendment of RC01 P6 for PARTNER](#amendment-of-rc01-p6-for-partner)
   below.

**Step set.** A `PARTNER` attempt runs these 23 steps in table order. The
rows `C1`, `C3`, `S1`, `S2`, `S4`, `S5`, `L1` and `I5` are not run: their
work is done by `I6`–`I10` or is not needed because A is continuous.

| ID | `PARTNER` scope (replaces the row's side effect and evidence where it differs) |
| --- | --- |
| `D1` | As written (reads only; nothing is sent to A before the reservation). |
| `D2` | As written. The reservation writes no grant, so A's grant and every W node's floor are unchanged and W+A service continues. |
| `D3` | One instance, A: A confirms its partner gate, keyed by (closure members, `partner`) and monotonic: owner-origin grants stopped, plus grants of all origins when the head slot is unretained. No other node is contacted, no destination is marked non-serving, publication continues. Evidence: A's acknowledgement (6) naming its launch, which must be the predecessor's `Sequencer`, its intact continuity, the scope, and the head-slot class of the [head-slot table](03-fr3-promotion-and-admission.md#losing-b-while-a-stays-continuous). A changed launch or lost continuity ends the attempt for a `SEQUENCER` attempt. |
| `D4` | One instance, A: flush A's pending owner-origin frames (the head slot's DECLINE or COMMIT, the B acceptances A retains). RAM of W slots is not flushed: A stays continuous, and those slots keep running under the ordinary slot rules. Evidence: refs (1). |
| `D5` | As written, plus a status query of A (same launch, continuity intact). |
| `C2` | One instance, A: A revokes the old B incarnation's partner memory right for the closure. It records the known discontinuity of the old B launch, as the [recovery-only handshake](01-recovery-unit-and-restart.md#positive-exclusion-excluding) does, persists it in its participant answer state for the key (attempt, `C2`, A) before it acknowledges, and its authz refuses every later **partner-role** message from that launch: `MemoryAcceptance` frames and CHOICE or RESULT acceptance receipts for owner-origin slots. Origin-role traffic of the same launch (its requests, choices and fragments as an origin W) keeps the ordinary origin path until install, after which RC03's authority mismatch refuses it. No promise is persisted, and no other right is closed. The revocation is bound to the attempt's promise later, at `I8` (see the [P6 amendment](#amendment-of-rc01-p6-for-partner)). Evidence: A's acknowledgement naming the revoked launch and A's owner-origin issued frontier (6). |
| `C4` | Checks the part of the [amended P6 inventory](#amendment-of-rc01-p6-for-partner) that can close before quiescing: the old B incarnation's partner right, by `C2`. The other entries (A's sequencer grant gate, every origin choice right, every view domain) get their close or carry records at `I8`, and the serving gate checks them before `V1`. Complete when `C2` completed. |
| `S3` | Exclusion of the old B partner role is the `C2` acknowledgement (6). No fence is requested, and the old B node's guest is not stopped. The old B node's origin role is not surveyed here: a crash is its `7r3` restart, a partition is the ordinary origin path whose outstanding grant `I7` resolves, and its choice right closes by issuer exhaustion at `I8` ([P6 amendment](#amendment-of-rc01-p6-for-partner)). |
| `L2` | Resolve only an unretained owner-origin head slot, from A's durable choice: a DECLINE gives NO_EFFECT, a COMMIT gives that COMMIT with its fixed result, a head already selected keeps its selection and carries its result. Every other slot is already selected and published by A and is not touched. A W head slot is resolved in `I7`. Evidence: digest of the head resolution (the grant, fragment, choice and result refs), or of the empty resolution. |
| `M1` | A' is A (not ranked; the same launch as `D1`). B' is the launch recorded at `D1`, chosen there by the [B' ranking](03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b), excluding A and the replaced old B launch; with none eligible `D1` is `WAITING(partner-unavailable)`. The **boundary slot** is the last slot A has selected and published in its `M1` status reply; with an unretained head it is the slot just before the head. A retained owner-origin head (B's RESULT acceptance arrived) is published normally first, so the boundary is never below it; until then `M1` waits. The same reply carries the SHA-256 view digest of A's committed view at the boundary, which A computes when it answers (its view is exactly at the boundary then) and keeps in its participant answer state for the key (attempt, `M1`, A). No record kind carries a view digest; RC09 defines the digest function, the same one `M4` uses for `SEQUENCER`. Evidence: both incarnations, the boundary and A's digest (6). |
| `M2` | A (one instance): make the selected cut up to the boundary, and the head slot's grant, fragment, choice and result, durable locally. **No `NormalRecovery` yet** (it embeds the equivalent and so the promise). A keeps serving W+A slots meanwhile. Evidence: A's durable receipt of the exact refs (1, 6). |
| `M3` | B' (one instance): the same frames, through the R15 receiver and R16 sender. This durable copy is the retention the head slot was missing. No `NormalRecovery` yet. Evidence: B''s durable receipt (1, 6). |
| `M4` | B' only rebuilds: it verifies replayability up to the boundary and reports the view digest at the boundary. A, which is continuous, does not rebuild; its digest is the one from its `M1` reply. Evidence: B''s digest (6) equal to A's `M1` digest. |
| `I6` | A (one instance): stop grants of all origins under the predecessor, keyed by (closure members, `quiesce`), monotonic above the `D3` gate. Selection and publication of already granted slots continue, so an outstanding W head slot can still finish. A's own frontend requests get `QUEUED` or `BUSY`. Evidence: A's acknowledgement with its **issued frontier** (the last granted slot) and the head slot, if granted but not published (6). The issued frontier is the frontier `L1` would verify; A is continuous, so A's ledger proves it. |
| `I7` | Instance W only if the head slot at `I6` is an unpublished W slot; otherwise no instance and the step completes at once. First route: A reports the head selected and published (W chose durably and A published it), or W's restart under `7r3` resolved it through A. Second route, used only after A reports no live session to W's launch: send W the attempt's promise and ask for its sealed `OriginCloseReport`; W persists the promise first (RC01), serializes after its in-flight append, and reports; the slot then follows the ordinary slot rules (durable DECLINE gives NO_EFFECT, durable COMMIT is adopted, sealed closed absence gives NO_EFFECT, [only if the seal does not end too early](01-recovery-unit-and-restart.md#t2-short-seal)). A report from a recovery-only reporter on W's intact disk after W's own positive exclusion counts the same. Both routes may race; the first verified one wins and the other is answered from it. Closing or fencing W alone never resolves the slot, no fence is requested, and no timeout frees it: a partitioned W leaves the step in `WAITING(origin-close)`, with all grants of the closure stopped. With no instance, the step writes one INTENT and one COMPLETE without `Instance`, the only per-participant step allowed to; its COMPLETE evidence is then the `I6` acknowledgement (6), whose head slot is absent or owner-origin. |
| `I8` | Instances A and B': send the attempt's `TransitionPromise` (the `C1` exchange, with this step's key); each persists it before it acknowledges (RC01 P1, P2). A then replies `CLOSED(P)` carrying the close and carry records of the [P6 amendment](#amendment-of-rc01-p6-for-partner): the issued frontier from `I6` with every slot up to it published (an unretained head excepted), the old B launch revoked at `C2`, and its carry statement for the view domains. From here A refuses every grant, acceptance and choice under the predecessor. `Exclusions` lists what [P1e](07-rc09-rc12-rc01-promise-store.md#t2-exclusions) says, as at `C1`. Evidence: acknowledgements binding the exact promise (6), A's naming the records above. |
| `I9` | A (one instance), after the floor of `I8`: append A's sealed `OriginCloseReport` for its owner-origin lifetime under the predecessor (`Continuity` true), then one `NormalFrontier` (kind 9) per member volume whose `Selected` is the last published slot at `I7`'s end. Evidence: the verified frames (1). |
| `I10` | Instances A and B': append, as forwarded reports (kind 17), A's report and any W report from `I7` that the node does not hold in its own stream; then append the `NormalRecovery` (kind 10). Its `Equivalents` hold exactly one `ReportEquivalent` for the old B launch, covering both roles of that launch: its partner ledger and its origin lifetime as a W. `Missing` is the old B launch. `Report` is that launch's own sealed report when `I7` obtained one (it then covers the origin lifetime and is checked as a report); otherwise it is absent. No second entry is written for the same launch. `FrontierProof` is A's `I9` report and frontier frames. `Promise` is `P`. `IssuedThrough` is A's issued frontier from `I6`, so it is at or above every grant the old B launch received. `Sources` is the `SourceCoverage` of the durable prefixes holding that launch's chosen slots and the owner-origin records B held only in RAM: A's own origin stream up to its `I9` report, the copies at A and B' from `M2`/`M3` (the boundary covers every slot the old B launch published, because a lost B publishes nothing new after its loss), and, for a head slot of that launch published through `I7`'s first route, the launch's own stream. Positive exclusion is the `C2` revocation bound to `P` by A's `I8` `CLOSED(P)`. Its `Selected` is the last slot published at `I7`'s end; its `Graph` covers up to the boundary plus the head slot with its recovery selection; the W slots published after the boundary are covered by `Sources` naming the W origin streams that hold them durably (W durable is their durable copy under the W+A rule), and B' fetches them as catch-up after `SERVING`. There are no owner-origin slots after the boundary: owner-origin grants stopped at the entry hold, and `M1` put the boundary at or above any retained owner-origin head. Evidence: durable refs at A and B' (1). |
| `I1` | As written; the successor binds the same A launch and B'. |
| `I2` | As written, at A and B'. The manifest's `Trigger` is `PARTNER` (2), `Fences` is empty, and `Frontend` is A's existing frontend generation. |
| `I3` | A and B' are required. Every other reachable node in the new S is installed as written (it persists the matching promise and the authority). An unreachable node other than A and B' does not block the step: it installs the successor through its own restart and discovery path (G-06) when it returns. It cannot act under the predecessor meanwhile, because A refuses every predecessor acceptance after `I8` and no outstanding grant exists after `I7`. |
| `I4` | As written; each successor grant names A's unchanged launch. |
| `V1` | A and B', only after the serving gate of the [P6 amendment](#amendment-of-rc01-p6-for-partner) holds for the manifest: A opens grants of all origins, publishes an unretained head slot with its recorded selection and sends its reply, then serves owner-origin work with A durable plus B' RAM. The view domains were carried, not closed, so no `I5` barrier is needed. |

#### Amendment of RC01 P6 for PARTNER

**Decided 2026-12-12 under the owner's delegation; the owner may override.**
This amends RC01's [per-domain close handshake (P6)](08-rc01-close-and-notes.md#per-domain-close-handshake-p6)
for a `PARTNER` attempt only. The P6 text itself is unchanged and stays in
force for `SEQUENCER` and `COLD`. P6 decides three things: the inventory, what
counts as a positive close, and when the successor serving gate opens. A
`PARTNER` attempt keeps the same A launch, the same published history and the
same frontend generation. So P6 as written would close domains the successor
keeps serving from unchanged state, and its gate could never open. The
amendment keeps P6's two safety rules for every entry: the close is positive,
and it is bound to `P` and persisted before it is acknowledged. It adds one
outcome besides "closed": **carried**.

**Inventory.** It is taken per predecessor at `D1`, as P6 says, with the same
entries: A's sequencer grant gate, the origin choice right of every O in S
(A's own origin role and the old B node's origin role included), the old B
incarnation's partner memory right, and every enrolled reader/cache view
domain. A larger inventory found later restarts discovery, as in P6. Each
entry gets exactly one of these records:

| Entry | Record | Mechanism | Bound to `P` by |
| --- | --- | --- | --- |
| A's sequencer grant gate | Close | P6's cooperative close, split in time: `I6` stops grants and serializes after every grant handed to A's append pipeline; `I7` drains the head slot; at `I8` A persists `P` and only then replies `CLOSED(P)` with the issued frontier. | A's `I8` `CLOSED(P)`. |
| Old B partner memory right | Close by revocation at the only consumer | The old B launch's partner right has no effect except through A: B is M only for owner-origin slots, A is their only origin and their only sequencer, and an acceptance counts only when A takes it (RC03, "revoked by A alone"). `C2` persists A's refusal of that launch's partner-role traffic. B's own `CLOSED(P)` or a fence is therefore not needed; B's lost RAM is covered by A's continuous owner-origin ledger in the `I10` equivalent, never treated as absence. | A's `I8` `CLOSED(P)` names the revoked launch, after `P` is persisted; the `I10` equivalent for that launch embeds `P`. |
| Origin choice right of each O in S | Close by issuer exhaustion | A choice right can be exercised only on an outstanding grant, and A is the only issuer. After `I6` A issues nothing more, after `I7` every slot up to the issued frontier is selected and published (except an unretained owner-origin head, whose origin is A and whose selection `L2` fixed from A's durable choice; it is published at `V1`), and after `I8` A refuses every grant, acceptance and choice under the predecessor. A later choice under the predecessor therefore names a slot that is already selected, which the slot rules ignore (or, if it contradicts the selection, quarantine as P6's contradiction rule says). This is a positive statement by the issuer, persisted with `P`; it is not silence or a timeout. A node reached by `I3` also persists `P` itself (P6's cooperative close), and a W closed through `I7`'s second route has its own `CLOSED(P)`. | A's `I8` `CLOSED(P)` (issued frontier, all published). |
| Each reader/cache view domain (at A or any other node) | Carry | P6 closes a view so that no old view serves after the successor changes the history or its sequencer. Here neither changes: the successor's selected cut (`I10` `Selected`) extends A's published history at `I7` without rewriting any slot, the only slot whose selection is new (an unretained head) was never published or visible, and the manifest's `Frontend` keeps A's generation. A view of a prefix of the successor history stays correct. Its pending writes are origin requests, which `I6` holds as `QUEUED` or `BUSY` and the successor grants. A view at a node that cannot reach A keeps reading its prefix, and its writes are refused after install by authority mismatch (RC03). | A's `I8` `CLOSED(P)` carries the statement "published history through the issued frontier is a prefix of the successor cut; frontend generation unchanged"; the gate checks it against `I10` and `I2`. |

**Positive close.** P6's "positive only" rule holds: every record above is a
persisted acknowledgement bound to `P` (A's `CLOSED(P)`, a W's `CLOSED(P)`, or
an `I3` acknowledgement), never silence, a dead socket or a deadline. "Close by
revocation" and "close by issuer exhaustion" are new forms of positive close,
allowed only for `PARTNER` and only while the same A launch stays continuous;
a lost continuity abandons the attempt for `SEQUENCER`, which uses P6 as
written. "Persist before acknowledge" holds: A sends `CLOSED(P)` only after
`P` is synced for every volume (RC01 P1).

**Serving gate.** For `PARTNER`, the successor's serving gate opens (`V1`)
only when every inventory entry has its close or carry record bound to `P`,
all `P_k` share one `Transition`, A's carry statement matches the installed
manifest (`Frontend` unchanged, `I10` `Selected` at or above A's published
slot at `I7`), and `INSTALLING` completed for the same manifest. As in P6,
nothing else opens it.

**Per-participant steps and failpoints.** The 14 per-participant steps of
`PARTNER` are `D3`, `D4`, `C2`, `M2`, `M3`, `M4`, `I6`, `I7`, `I8`, `I9`,
`I10`, `I2`, `I3` and `V1`; they add the two participant failpoints per
instance. The other 9 (`D1`, `D2`, `D5`, `C4`, `S3`, `L2`, `M1`, `I1`, `I4`)
have none. Each of `I6`–`I10` has the four controller failpoints like any
step. In particular `I6.participant-after-persist` is "A stopped all grants
and crashed before the acknowledgement": A lost continuity, so a `SEQUENCER`
attempt supersedes, and its `D3` gate is monotonic above A's `quiesce` gate.

**Supersession.** A superseding attempt adopts every `PARTNER` effect as
written under "Losing after the reservation": A's `partner` and `quiesce`
gates, the `C2` revocation and any `I8` promises stay, and only `V1` of the
installing attempt reopens grants. A superseding `PARTNER` attempt after `I6`
therefore runs with all grants of the closure already stopped. A `SEQUENCER`
attempt reserves above every superseded reservation, so its promises exceed
any `I8` promise.

**Walk-through 1: B crashes, A continuous, no unretained head slot** (the
review round-3 scenario). The head slot at B's loss is none, a W slot, or an
owner-origin slot whose RESULT acceptance B had already sent. A enters
`WAITING(partner-transition)` with owner-origin grants stopped; W+A slots keep
running. `D1` finds the closure; `D2` reserves without a grant; `D3`
confirms A's owner-origin gate, A's continuity and the head class "none or
retained"; `D4` flushes
A's owner-origin frames; `D5` rechecks. `C2` makes A refuse the crashed B's
launch; `C4` and `S3` complete from that acknowledgement; `L2` resolves
nothing. `M1` confirms A and B' (C in the lab) with boundary k; `M2`, `M3` and
`M4` make the cut up to k durable on A and C while W+A slots k+1 … keep being
published. `I6` stops all grants with issued frontier f. `I7` has no instance,
or waits for an outstanding W slot f to be chosen and published. `I8` raises
A's and C's floors, and A's `CLOSED(P)` closes its grant gate, binds B's
revocation to `P`, closes every choice right by issuer exhaustion and carries
the views; `I9` seals A's owner-origin report; `I10` writes the
equivalent for B's ledger and both recoveries, with slots k+1 … f covered by
their W sources. `I1`–`I4` install and activate; the crashed B node does not
block `I3`. `V1` reopens all grants. All grants stop only from `I6` to `V1`,
no guest is stopped and no view is invalidated; A's grant gate and the choice rights close only at `I8`, when nothing is outstanding.

**Walk-through 2: unretained head slot.** B is lost while the head slot h is
owner-origin and unretained: A has no durable choice (A appends a DECLINE), or
A's COMMIT has no B CHOICE acceptance, or h is selected but B's RESULT
acceptance is missing. A stops grants of all origins at entry. `D3` reports
the head class and the all-origin scope; `D4` flushes h's choice. `C2`, `C4`
and `S3` as in walk-through 1. `L2` resolves h from A's durable choice
(NO_EFFECT, the COMMIT with its fixed result, or the kept selection with its
result). `M1` sets the boundary to h − 1, since nothing was published after
it; `M2` and `M3` make the cut up to h − 1 and h's grant, fragment, choice and
result durable on A and B'. `I6` is a no-op above the existing gate (issued
frontier h); `I7` has no instance because h is owner-origin. `I8`–`I10`
persist the promises, seal A's report and write both recoveries with h's
recovery selection. After `I1`–`I4`, `V1` publishes h with that selection,
sends its reply (and the replies of same-ID retries), and resumes. If no B' is
eligible, `M1` waits in `WAITING(partner-unavailable)` with all grants stopped,
as the head-slot rule says.

No model or runtime check was run for this subsection.

#### SN04 implementation decisions

Status: task SN04 of the layer-3 split, 2026-12-13, pre-zq3. Each item is
**decided 2026-12-13 under the owner's delegation; the owner may override.**

- **Step sets.** `transition.StepsFor(trigger)` returns the 26
  `SEQUENCER`/`COLD` rows (`Steps`) or the 23 `PARTNER` rows
  (`PartnerSteps`, `I6`–`I10` before `I1`). `StepByCode` knows all 31 rows.
  `Store.Load` fails closed (`ErrCorrupt`) on a record whose step is outside
  the header's trigger set.
- **Evidence classes.** `PARTNER` `C2` and `S3` complete from A's
  acknowledgement (6) alone. `I6` and `I8` need an acknowledgement (6), `I9`
  and `I10` a frame (1). `I7` needs a frame or an acknowledgement (1 or 6):
  the head's publication, W's sealed report, or, without an instance, the
  `I6` acknowledgement.
- **I7 form.** `I7` has at most one instance; more is an action defect. With
  no instance its INTENT, COMPLETE and HOLD records carry no `Instance`, which
  the codec allows for code 103 only. The action must derive the instance
  from the recorded `I6` evidence; if the answer changes after an `I7` INTENT
  of the other form, the step holds `NEEDS_OPERATOR(origin-close-instance)`,
  and a log holding `I7` INTENT or COMPLETE records of both forms fails
  closed on load.
- **RC12 actions.** `Materialize` and `Install` implement the
  `SEQUENCER`/`COLD` scopes only and refuse every `PARTNER` request with
  `ErrPlan`, since RC02b's `M1` (A' = A), `M4` (B' only) and `I6`–`I10`
  differ. `PARTNER` participant actions for real nodes are left to W1.
- **Coordination.** `Reserve` accepts trigger 2 (`D2` as written), and an
  attempt record with trigger 2 decodes; `Activate` is unchanged.

### Closure-wide coordination key codec

The exact keys, values and transactions are in
[Coordination](../Coordination.md#closure-reservation-rc02-addendum). Summary:
reserve (`D2`) is one transaction that compares the policy revision and, for
every member volume, the grant revision, the reservation revision and
configuration absence, plus the absence of `transitions/<attempt>`. It writes
each member's reserved successor history (fresh configuration UUID, both
counters incremented) into `configurations/<uuid>` and `reservations/<volume>`,
and the immutable attempt record. It writes **no grant**: the
[pair](03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b)
is intended since `D1`, confirmed at `M1`, and owns nothing before `I4`. Activation (`I4`) is one transaction that compares the
attempt's reservations and the unchanged grant revisions, then writes each
member's successor grant (owner = the manifest's `Sequencer`, history = the
reserved one) and `activations/<volume>`. The
G-06 pointer (b) is `activations/<volume>`. A reservation still authorizes
starting the transition only.

### Forwarded report and transition manifest

`OriginCloseReport` requires `Reporter.Node == Origin.Node`, and a frame's
creator node equals its stream origin, so a recovery participant cannot store
another node's report in its own stream. Kind 17 `ForwardedReport` encloses the
exact original report frame, as `OriginFragment` encloses a grant, and keeps the
original creator bytes. Kind 18 `TransitionManifest` is the authenticated
recovery manifest of the [evidence table](01-recovery-unit-and-restart.md#all-origin-recovery-unit-and-evidence):
it binds the successor authority, the promise, the reservation, both
`NormalRecovery` copies, the reports and the exclusions. Exact fields and
validation are in [Normal format](../Normal-format.md#transition-kinds-17-and-18-rc02-addendum).

Options considered for the forwarded report: (1) copy the reporter's stream
into `replica-v3/`. Rejected: a copy must be contiguous from sequence 1, and a
report deep in a stream would drag the whole prefix. (2) Relax
`Reporter.Node == Origin.Node`. Rejected: it changes a 3.0 rule and loses who
created the bytes. (3) **Chosen:** an enclosing kind.

### Admin status fields

The transition exposes `wait_reason`, `source_replica`, `bytes_remaining` and
`operator_needed`, defined in
[Administration](../Administration.md#transition-status-fields-rc02). Admin 1.0
emits none of them today; W1 wires RC09's `Status`.

### Open after RC02

Not decided here: promise persistence and the per-domain close handshake
(RC01; what `TransitionPromise.Exclusions` lists at `C1`, before any close, was open
until 2026-12-24 and is [P1e](07-rc09-rc12-rc01-promise-store.md#t2-exclusions)); the pair rule and returning owner (RC03), loss and evidence reports
(RC04), retention and closure checkpoints (RC05), and G-08 (mounted cache
domains). The `PARTNER` scoping is decided in
[RC02b](#partner-trigger-step-scoping-rc02b). No model or runtime check was run
for this addendum.

