# Ownership, fencing and takeover, part 8 of 10: RC01 P4-P7, decision summary, RC07 and RC08 notes

> **What:** part 8 of 10 of [Ownership, fencing and takeover](../Takeover.md),
> lines 3199-3571 of the old single file, moved with rebased links
> (task v55) and corrected since; by `ad5` T2 on 2026-12-24: what counts as
> detection (P7), and the section on proofs and requests: one close per old launch,
> guard continuity by the broker's recorded stop, a proof belongs to one attempt,
> who ends a wait (no timer), guest launch and daemon launch,
> bytes first and one nonce per operation; by T13: the etcd gate and `etcd-accept`.
> **When:** for promise monotonicity, session rights, the
> per-domain close handshake, detected versus fence-completed records, which proof
> or request a step may use, and RC07/RC08. **Sections:** Graph rule for promise
> monotonicity (P4); A new incarnation cannot revive old session rights (P5);
> Per-domain close handshake (P6); Detected versus fence-completed records (P7);
> Proofs and requests in the steps (T2); RC01 decision summary; RC07 implementation
> notes; and 1 more. This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
### Graph rule for promise monotonicity (P4)

`VerifyNormalGraph` currently checks no promise relation
([Normal format](../Normal-format.md#sources-recovery-and-local-storage-seam)).
RC07 adds these rules over every `TransitionPromise` value embedded anywhere
in the graph (in `NormalRecovery` reports and equivalents, and in any later
kind that embeds one):

- **G-P1 One transition, one promise per predecessor.** Inside one
  `NormalRecovery`, every `Reports[i].Promise` and `Equivalents[j].Promise`
  shares one `Transition`, `Epoch`, `Term` and `RegistryRevision` (P1b).
  Promises with the same `PredecessorAuthority` are byte-identical. Every
  entry of `Predecessors` is named by at least one report or equivalent
  promise, so no predecessor is left unclosed.
- **G-P2 Predecessor binding.** Each promise's `PredecessorAuthority` equals
  `NormalAuthorityHash` of one entry of the record's `Predecessors`, and its
  `RegistryRevision` is at most `Authority.RegistryRevision`. Every
  predecessor has the same `Cluster` and `RecoveryGeneration` as `Authority`.
- **G-P3 Common counters.** For every volume of `Authority.Volumes` that is
  also in a predecessor's `Volumes`, the successor's `NormalVolume.Epoch`
  equals the promise `Epoch` (P1a) and is strictly greater than that
  predecessor's `NormalVolume.Epoch`.
- **G-P4 Pairwise order within one counter lineage.** A normal graph never
  spans two recovery generations: an embedded promise whose predecessor
  authority is in the graph with another `RecoveryGeneration` fails. Counters
  are per-volume lineages (P1a makes them common only inside one
  transition), so order is required only between **related** promises:
  - For **any** two embedded promises: the same `Transition` and the same
    `PredecessorAuthority` require identical bytes; the same `Transition`
    requires the same `Epoch`, `Term` and `RegistryRevision`.
  - Two promises with different `Transition` are **related** when their
    predecessor authorities (resolved in the graph) directly share a volume
    UUID, or when the recovery of one is an **ancestor** of the recovery of
    the other through G-P5 links: R1 is an ancestor of R2 when R1's
    `Authority` is among R2's `Predecessors`, or among the `Predecessors` of
    an ancestor of R2. Relatedness is not transitive beyond that: two
    recoveries that are only both ancestors of one join (siblings) stay
    unrelated.
  - Related promises must have both `Epoch` and `Term` strictly ordered in the
    same direction: equal counters or a crossing pair (one higher epoch, the
    other higher term) fail.
  - Unrelated promises are left unordered. Two independent closures may each
    hold a promise at the same counters with different `Transition`, or at
    crossing counters, exactly as their separate volume floors in the store
    (P2) allow.

  Decided 2026-12-12 under the owner's delegation (review round 2); the owner
  may override.
- **G-P5 Chained recoveries.** If recovery R2 lists, in `Predecessors`, the
  `Authority` of a recovery R1 that is also in the graph, R2's promises are
  strictly greater than R1's under the P2 order.

Failure is a graph-verification error, like an absent edge. These rules prove
only consistency **inside the supplied graph**. Monotonicity against promises
outside the graph remains the participant store's job (P2, P3), and passing
the rules proves no sync, exclusion or activation.

### A new incarnation cannot revive old session rights (P5)

Session rights are grants, choices, memory acceptances, receipts, M and B
roles, frontend view domains and owner-read service. Each is bound to the
exact `(node, incarnation, installed authority hash)` it was issued under.

- A new incarnation starts with **no** rights. It gains them only when an
  installed authority names that exact incarnation (`INSTALLING` here, or the
  `7r3` install for a restart under continuous A). Until then it is
  recovery-only, as the R17 handshake already requires.
- Incarnation UUIDs are unordered. "Older" is defined by installation, not by
  comparing UUIDs: a peer accepts normal traffic only from the incarnation
  that its installed authority names for that node. Every other incarnation
  of the node is recovery-only or refused, including one that comes back with
  a restored control root and an old incarnation UUID. `cluster.Start` writes
  a fresh incarnation on every lifetime, so a correct node never reuses one.
- Promise floors are per node and persist across incarnations. A promise
  accepted by incarnation I1 binds I2.
- A grant issued to I1 can never be COMMITted by I2. I2 may DECLINE it only
  through the R17 seal route.
- Transport reconnect of the **same** incarnation keeps its rights only if
  that incarnation is still the one installed and its RAM was continuous. A
  paused process that resumes after a transfer (F02) still holds the same
  incarnation, but its authority hash is no longer installed anywhere that
  holds the higher promise. Its grants, choices and receipts are refused, and
  its own local frontend is closed only by positive exclusion (P6). No elapsed
  time, TTL or reconnect revives it.
- An old descriptor, handle or cached mapping opened under I1 or under a
  superseded authority fails explicitly after the transfer (stale handle or
  I/O error). It never returns data from another authority's view.

### Per-domain close handshake (P6)

The inventory is taken in `DISCOVERED`, **per predecessor authority**: for
each predecessor `Auth_k` of the transition, its S, its used A/B incarnations
and every enrolled reader/cache domain still carrying obligations under it.
A larger inventory found later restarts discovery. A domain of `Auth_k` is
closed with that predecessor's promise `P_k` (P1b); a node that serves under
two predecessors (it is in both S sets) closes each of its domains with the
matching `P_k`. `CLOSING` is complete only when every domain of every
predecessor has one **close record** bound to its `P_k`, and all `P_k` share
one `Transition`. Below, `P` stands for the `P_k` of the domain's
predecessor.

| Domain | Positive cooperative close | Close by exclusion |
| --- | --- | --- |
| **Sequencer grant gate** (old A) | A persists `P` (P1), stops new grants, reservations and publication under the predecessor, serializes after every grant already handed to its async append, flushes those frames, and replies `CLOSED(P)` with its issued frontier. | A physical fence attestation covering A's execution domain. It closes the gate but supplies no frontier: the survey then needs A's report from a recovery-only reporter on its intact disk, or complete sealed reports of all S ([replacement rule](01-recovery-unit-and-restart.md#all-origin-transition-state-machine)). |
| **Origin choice right** (each O in every old S) | O persists `P`, waits for any in-flight local append or sync to finish (its outcome goes in the report), then refuses every later COMMIT under the predecessor. It may still write a DECLINE for a pending grant, which the report includes. It replies `CLOSED(P)`. | Fence attestation of O's execution domain, plus the replacement rule for its report. |
| **Partner memory right** (used B incarnations) | B persists `P`, stops emitting acceptances under the predecessor, serializes after pending emissions and replies `CLOSED(P)` with its retained acceptances. | Fence attestation of B's domain. B's lost RAM is then reported as lost RAM, never as absent. |
| **Reader/cache view domain** (each FUSE mount, the NFS front end by the [cache domain rule](../../NFS-guest-path.md#cache-domain-rule), or a frozen retained-9p session) | The frontend barrier contract: new I/O gated, dirty mappings flushed into ordered origin requests or reported, descriptors and mappings revoked, caches invalidated, all bound to `P`, then `CLOSED(P)`. A disconnected client is still a domain to close. NFS: `CLOSED` = `Revoke` returns nil = `Quiesced()` ([NFS4](../../NFS4-result.md)); `ErrNotClosed` is not a close. | Fence attestation whose coverage encloses the domain (for example the native VM stop for a mount and its clients inside one guest). |

Rules common to all rows:

- **Positive only.** A close counts only on `CLOSED(P)` received from the
  domain, or a verified fence attestation covering it. Timeouts, dead sockets,
  silence, TTL expiry, lease loss and "detected" records (P7) are never a
  close.
- **Persist before acknowledge.** A participant replies `CLOSED(P)` only after
  `P` is synced for every volume of its predecessor (P1). The P2 table
  decides the other answers: `SUPERSEDED(Ef, Tf)` when the floor's effective
  counters are higher, or `REFUSED(registry-revision)` when `P`'s revision is too
  low, so the attempt must rediscover; `CONFLICT` for a different promise with the
  same counters, so the attempt goes to `QUARANTINED`; `UNKNOWN_PREDECESSOR` when
  the predecessor authority cannot be resolved.
- **Idempotent retry.** A lost reply is retried with the same `P` and gets the
  same answer.
- **Fence is an input, not data.** A fence attestation is verified as in the
  native policy (signature, guard continuity, coverage of the exact launch and
  views). It closes domains; it never supplies journal data, a report or a
  frontier. Only `native-vm-stop-v1` targets are approved; any other domain
  needs a cooperative close or a separately approved fence policy.
- **Gate.** The successor's serving gate opens only when every inventory
  domain of every predecessor has a close record for its `P_k`, all `P_k`
  share one `Transition`, and `INSTALLING` completed for the same manifest. Nothing else reopens it: not etcd quorum returning, not a
  newer allocation, not elapsed time.

The close messages are conceptual inputs. RC08 models them as typed Go inputs
to the close/serving gate machine. The wire encoding of `D3`, `D4`, `C1` and `C2` is in
[part 12](12-participant-messages.md) (2026-12-25; before, it was left to RC02).

### Detected versus fence-completed records (P7)

F04 asks to record detection and positive cache-fence completion separately.
They are two distinct durable records and are never merged:

| Record | Written by and when | Effect | Not |
| --- | --- | --- | --- |
| `AUTHORITY_UNCERTAIN_DETECTED` | Each node, in its control root, when it detects loss or uncertainty of coordination authority (watch failure, quorum loss, failed registration read; the first one counts, [below](#t2-detection)). Fields: closure, installed authority hash, node launch, cause, a monotonic local ordinal and a diagnostic time. | The node gates new admissions and completions for that closure at once, keeps accepted work and writes `FENCE_REQUESTED` (below). | Not a close, not exclusion, not fence evidence. A paused process or an isolated cache can bypass the local gate. |
| `FENCE_REQUESTED` | Each node, in its control root, right after its detection record, and sent to the controller when reachable. Fields: closure, installed authority hash, node launch, the detection ordinal. | A request intent only. The controller can turn it into a broker request only under an **allocated attempt**, because a `native-vm-stop-v1` request binds a recovery UUID, the predecessor and successor vectors and controller authorization. Without quorum no attempt can be allocated, so no broker request can start from it. | Not a broker request, not a fence. |
| `FENCE_COMPLETED` | The controller, in its durable record, after it verified a fence attestation (or a cooperative `CLOSED(P)`) for one domain. Fields: domain, `P`, method (`COOPERATIVE` or `FENCED`), attestation or reply reference, and a controller ordinal. | It contributes one close record (P6). | Never written because of a detection record, elapsed time or etcd recovery. |

<a id="t2-detection"></a>
**What counts as detection (T2).** Decided 2026-12-24 under the owner's delegation; the owner may override. For a closure, each of these alone is the detection, and the gate closes at it: the **first** read of its registration that fails or times out; the first failure of its watch, whatever the reason; the first sign that quorum is lost. No second try, count or delay comes before the gate. The time limit of a read is a fixed part of that read, stated by the code, and no grace after it. A later good read opens nothing: only the three conditions below do.

*Before:* the table said "at once" and [part 9](09-v1-authority-and-fence.md#explicit-serving-authority-no-clock-lease-assumption) "immediately ... once detected", and no text said whether one failed read is a detection.

*Code (T13):* with `all_origin_etcd_gate`, off by default, `internal/recovery/etcdgate` looks once a second at the grant, the activation, the reservation and the node's withdrawal, in one read of at most 5 s at one member. Without the key a daemon gates nothing here, so **no daemon may reserve an attempt outside a test unless every node has the key:** `takeover-start` is refused (`NO_ETCD_GATE`) if B or C says that it has none.
- **Closed**, the node takes no call and, as A, no new request, no sync and no read, also none that it had begun: it asks the gate once more behind each. What was taken goes on, M's acceptances too; its result waits for the gate. A read then ends `Unavailable` after its time; a mutation waits, and ends in doubt when the daemon stops or the gate is closed for good.
- **Only this look closes the gate.** A read that fails at another client of the daemon (that of the floor, `all_origin_etcd_watch`) does not. If etcd is away, the own look begins within a second and fails within its own time.
- **Who records the withdrawal** (decided 2026-12-29, may be overridden): the node itself, in [`withdrawals/`](../Coordination.md#withdrawals), with the controller's certificate, which it opens for that one call. The acknowledgement is a later look that finds it. The gate opens for the first time only once etcd names the authority and lets that certificate write, so a missing right shows before the first outage.
- **Closed for good under this authority:** another attempt has reserved the volume, or a grant is above it. **So with the key `D2` ends the service, not first `D3`.** No end of it: the reservation of the very attempt that made the installed authority, by its epoch, generation and configuration. A successor that is stored at `I3` and not active before `I4` waits. `T12` has to bring it into the roles only after a read that shows `I4`.
- **The records** are in `gate-v1/<cluster>/` of the control root, the last 96. After a write that failed the gate stays closed, reads the log again and writes the detection then, also that of an attempt. A damaged file of an earlier launch is renamed to `damaged-<name>` at the start, with a warning: it decides nothing any more, and may be moved away.

**The way back after a restored etcd** (`etcd-accept`, 2026-12-30, may be overridden). If the revisions of etcd went back, or its cluster ID is another one, it is an old copy or another etcd, and what it forgot is not known. The gate stays closed, by RAM alone, and a restart is no way out: a node that was started again does not serve under its authority. `homelabfs etcd-accept --volume --etcd --revision`, on each such node, has a person say that this etcd is the right one. It is of the Control level, audited, and **opens nothing**: the gate forgets what it saw and decides by the three conditions.
- **It is refused** unless all of this holds. The gate waits for just this, and has not ended. At an open gate nothing is looked at for the command: what such a look finds would be a detection, and only a round closes the gate and writes it down. The etcd that answers has the named ID and at least that revision, and so has each configured endpoint that answers. Grant, activation and reservation are there at the very revisions that this node saw last. No attempt runs here. **Each node of the authority, A too, says** that it runs under it, has the gate, saw this same etcd last, keeps no higher epoch or term, answered no attempt that etcd lacks, and has no emergency and no answers that it cannot read. A node that is away is a refusal: a takeover that this etcd forgot can show there alone. One that looks for somebody else, as for the same command at another node, is `WAITING(other-look)`: give the commands one after the other.
- **It does not say whether a gate of another node has ended.** If the gate of B alone saw a reservation that the copy forgot, and no node was asked for that attempt, C accepts and serves while B stays `SUPERSEDED` until its launch ends. That harms nothing, as the attempt ends with `etcd-restored`; `etcd_gate.state` of B shows it.
- **So the copy has to be newer than the last activation.** With an older one there is no way back yet: bring a newer copy.
- **What a wrong use costs.** If the etcd before still runs, or comes back, a takeover can end there while this one names the old authority: two sides acknowledge writes, and one loses its own. A copy keeps its ID, so nobody can tell the two apart by it, and a member that is silent now or that no endpoint names is not seen. The command says so first: every member of the etcd before has to be stopped for good.
- **What the copy forgot stays forgotten:** withdrawals are written anew; an attempt that was answered blocks (`NEEDS_OPERATOR(etcd-restored)`).

Lab and simulator reports print the two with their own ordinals and times. They never derive one from the other. Reestablishing etcd quorum erases neither. After quorum returns, a gated closure reopens under its **unchanged** authority only when all of these hold:

1. the G-06 three-part check passes again with the same authority and continuous A;
2. the floor is unchanged, and a fresh `GetGrant` of every member volume returns exactly the volume's effective floor counters `(Ef, Tf)`, with `Ef` equal to the installed authority's `NormalVolume.Epoch`. A grant above that means an attempt was allocated meanwhile, and so does a reservation of another attempt than the activation's, as `D2` writes no grant: at a grant the node writes a counter floor (P1c), the old authority is closed, and the closure continues only through the full transition;
3. the node writes `FENCE_REQUEST_WITHDRAWN` (closure, authority hash, launch, and the ordinal of the `FENCE_REQUESTED` it withdraws) to its control root and the controller records the withdrawal before the gate reopens. By (2) no attempt was allocated, so no broker request exists that could still act; a withdrawal whose controller acknowledgement is lost is retried, and the gate stays closed until it is recorded.

A fence request that did reach the broker belongs to an allocated attempt. Its outcome (completed, failed or unknown) is reconciled by querying the same durable broker operation, as the native policy requires; a completed stop revokes that launch permanently, so such a closure never reopens under the unchanged authority. No hard cached-read expiry is promised while management is unavailable.

### Proofs and requests in the steps (T2)

Specification, task `ad5` (T2), 2026-12-24, for the
[step list](06-rc02-steps-and-partner-trigger.md#transition-step-list-r10). The rules
below settle places where two texts contradicted each other. Each is **decided
2026-12-24 under the owner's delegation; the owner may override.** *Before* names
what the texts said, *Code* which code still follows that. Only text changed. Where
the code is behind, the attempt refuses or waits, and no daemon runs the controller
yet.

<a id="t2-close-per-launch"></a>
**One close per old launch (`C4`, `S3`, `I5`).** For `SEQUENCER` and `COLD`; a
`PARTNER` attempt keeps its [own inventory](06-rc02-steps-and-partner-trigger.md#amendment-of-rc01-p6-for-partner).
Under one attempt an old launch is closed in exactly one of two ways:

- **by its own answers:** that very launch answered `CLOSED(P)` for every right
  and domain that the inventory lists for it, and the answers are in the
  controller's log (`C2`, and `C3` for its domains); or
- **by exclusion:** a verified attestation that covers the launch and all of its
  domains.

`C4` and `S3` check this for each old launch. One attestation for one launch says
nothing about another. A launch closed by its answers needs no attestation; if one
of its answers is missing, it needs the exclusion. The answer of a later launch of
the same node never closes the earlier one, even if the promise is on that node's
disk. `I5` checks again what closed the launch: the recorded answers, or the
attestation by the next rule.

*Before:* `S3` wanted attestations "for every old launch", and
[part 1](01-recovery-unit-and-restart.md#all-origin-transition-state-machine)
exclusion of "every old access/choice domain", which a node that lives on and
answered does not have. `C4` took "a `C2` or `C3` completion".

*Code:* `transition.Steps` wants one class-3 or class-4 item at `S3` and at `I5`,
whatever closed the launches, and does not itself look at each launch. An attempt
in which every launch answered cannot complete `S3`.

<a id="t2-guard-continuity"></a>
**The guard after a recovery launch (`C3`, `I5`, restart of the controller).** The
**first** check of an attestation wants the guard exactly as attested: same guard
UUID, revision and bytes. A proof whose end was seen after a later launch was granted is
refused, also if that launch was stopped again before; a mere revocation refuses none. The COMPLETE is synced before anybody authorizes a recovery launch of that
guest.

A **later** check does not compare the tombstone. It asks the broker for a **recorded
stop** ([Fence store](../Fence-store.md#recorded-stop)) of the same launch. The question has
no proof in it; the answer names the first one. It carries the node's floor: the guard, and
of an answer also the audit history, of the last thing that this node accepted for the guest. The
answer says that the launch ended and that its revocation still stands. Recovery launches and
further revocations **after that end was seen** do not matter to it. A controller cannot read the
broker's store, so no other form of this check exists. It binds the SHA-256 of the
attempt's stored promise **and** run, attempt and a fresh nonce; one that names
another of any of these is no answer. The broker gives it only while its store and copy
are readable and equal and their records agree
([record checks](../Fence-store.md#record-checks)), and the views to close are those of the
stop and of the [present inventory](../Fence-store.md#recorded-stop).

Anything else is no continuity: records that do not hold the floor, a missing guard, or an
incident of that guest in the broker's audit **after** the launch's end. The broker then signs
nothing. A refusal or silence is no proof either way: the step waits, and a refusal for the floor or
an incident needs a person. An answer that is signed and still below the floor is
[evidence that no longer verifies](07-rc09-rc12-rc01-promise-store.md#rc09-controller-skeleton-decisions).

*Before:* `I5` wanted a "current attestation re-check", and
[part 9](09-v1-authority-and-fence.md#broker-state-machine-sn19) said that after
a recovery launch the earlier attestation stops verifying. But `S1` needs the
report of A's recovery launch, so no attempt with such a report could reach `V1`.

*Code:* `Broker.Current` takes only the attested revision and bytes, without a grant
and with none counted for another launch since this one's own, for the first check and for each later one. Until the
later check exists, such an attempt stops there. `Broker.RecordedStop` is the broker's
half, with the promise in question and answer; nothing asks for it yet.

<a id="t2-proof-per-attempt"></a>
**A proof belongs to one attempt.** An attempt that supersedes another keeps what
the other one **did**: gates, flushed frames, promise floors, tombstones and the
launch inhibition. It takes over nothing that the other one **proved**: no
`CLOSED(P)`, no close record, no fence attestation. It asks again, with its own
promise:

- a living launch answers `CLOSED(P)` for the new promise;
- a guest that the broker already stopped is not stopped again. Its close is
  [`guard-recorded-stop`](04-rc14-rc15-rc04-accept-loss.md#exclusion-after-a-cold-reboot):
  the recorded stop of the rule above, asked anew for the new promise. The tombstone
  revokes this launch, and **an** operation on exactly it is COMPLETED. The tombstone may
  name an earlier request that ended UNKNOWN, also one with a wrong identity, but no later launch was granted before
  the end was seen. The new attempt neither gets nor needs the first attestation;
- a launch whose every operation ended UNKNOWN, a crash that the broker did not watch,
  and a launch that answered the old attempt and then died give no such record. For the
  last one this is dear: with A lost, a restart of B's or C's daemon during the takeover
  leaves only a stop of that guest, or `COLD`.

Until the broker hands that record out, the attempt is `WAITING(close:<node>)`.

<a id="t2-who-ends"></a>
**Who ends such a wait.** No timer does, and nothing becomes a close, a pair or
NO_EFFECT because time passed. The status names the reason and the node.

| Waiting for | Who ends it |
| --- | --- |
| a partner, `D1`: C is away and A's guest is still to be stopped | C's daemon, by living again; a person sees to it. If C stays away: a person, by a `COLD` attempt after all nodes were restarted |
| the close of a launch that died after its answer | a person who authorizes the broker's stop of that guest. It is then out of the pair until it lives as a recovery launch; without another partner only `COLD` is left |
| a stop that ended UNKNOWN | a person who authorizes another one. No force stop; a guest that hangs is ended by a reboot of f3, then `COLD` |
| an own stream with a mark of loss, or a statement that cannot be read | a person who brings back the bytes or the disk; else the separate [accept-loss command](04-rc14-rc15-rc04-accept-loss.md#accept-loss-command) |
| a cut that a mark on any admitted disk stops, also if every grant has its choice | a named person who clears that mark, on record. A repair alone does not |
| a grant without a choice while a node is lost behind an accepted equivalent, other than [a lost A](19-the-successor.md#without-the-disk-of-a) | a named person: by bringing back that node's disk, else by the accept-loss command. Never time |
| `open-after-C3:<node>`, and `new-command:<node>` of `C3`: this attempt asks no broker about that launch any more | a person: see to the launch, then `takeover-start` with `--supersede`. `needs` says so |
| a later launch that was granted before the end was seen | a person, by `COLD`: no recorded stop comes any more |
| a broker with an incident after the end, a missing guard, or records without the floor | nobody by a proof: `COLD` by `host-boot-succession` wants a continuous guard too. The owner gives the volume up ([who ends it](../Fence-store.md#recorded-stop)) |

`COLD` too needs one of the
[routes](04-rc14-rc15-rc04-accept-loss.md#exclusion-after-a-cold-reboot) for each old
launch; the launch guard records the host boot for them. That a recorded `CLOSED(P)` might
count for a later attempt is a proposal of the review, not decided: it does not.

*Before:* [part 5](05-rc04-generations-rc02-entry.md#entry-into-the-transition)
let the new attempt carry forward any effect of the old one as evidence, a close
included. The [verifier](09-v1-authority-and-fence.md#pinned-fence-artefact-formats-sn18)
is pinned to one run, recovery and plan, and [P6](#per-domain-close-handshake-p6)
binds each close record to the attempt's own promise.

*Code:* the verifier refuses another attempt's attestation. Only the simulator
makes a `guard-recorded-stop`.

<a id="t2-launch-join"></a>
**Whose incarnation the stop names.** Two identities are called a launch. The guard
names a **guest launch**: node, incarnation and launch UUID (`NodeLaunch`). An
authority and the close inventory name a **daemon launch**: node and the incarnation
that `cluster.Start` makes fresh at each start of the daemon. One guest launch can
hold several daemon launches, one after the other. An attestation for a guest
launch closes a daemon launch only through a **join record** that

1. names both in full, for the same node;
2. has the guest launch from the guard, handed in with that very launch, and never
   from a file on the guest's disks, where an earlier launch or a restored disk
   could have left it;
3. is durable outside that guest, where the controller can read it, before the
   daemon launch gets any right under an installed authority;
4. names the attested guest launch exactly.

The stop then closes every daemon launch that is joined to it. A daemon launch
without a join record, or with two that differ, is not covered:
`WAITING(close:<node>)`. An incarnation that a person typed to make both sides equal
is no join record.

*Before:* the [verifier](09-v1-authority-and-fence.md#pinned-fence-artefact-formats-sn18)
wanted the attested launch to be "the domain's exact launch".
[Fence store](../Fence-store.md#limits) said that the UUIDs of a launch are only
printed and that nothing tells the daemon.

*Code:* `covers` in `fencebroker/codec` compares the two incarnations;
`fencebroker/launchguard` draws one, `cluster.Start` the other. So a real stop
closes no daemon launch, unless a person typed the daemon's incarnation. [`C3`](11-broker-process.md#c3-at-the-node) goes by this rule.
The nodes [write and read the record](11-broker-process.md#the-join-record-at-the-nodes) (off); how the host hands its launch into the guest is open.

<a id="t2-bytes-first"></a>
**Bytes first, and one nonce is one operation (`C1`, `I8`, `C3`).**

- The exact bytes of each promise and of each broker request are synced in the
  controller's control root before the INTENT that sends them. The INTENT carries
  their SHA-256. Every repeat, also
  after a restart, sends these bytes and never builds them again. Bytes that are
  missing or do not have that digest are `QUARANTINED`. Built again, a promise can
  differ at equal counters, and the participants then answer `CONFLICT` for good.
- A broker request has a nonce of **32 bytes**, as the request format has it, and
  the log's locator for a fence attestation is that whole nonce.
- One nonce is one operation. Asked again, it only tells the state of that
  operation, and `UNKNOWN` stays `UNKNOWN`.
- `C3` asks first whether a stop is needed, so its first INTENT may name no bytes. Each
  request then gets **another INTENT** before it is sent. A second one comes only after the broker
  itself answered `UNKNOWN`, never after a lost reply or a timeout, with a new nonce, a new
  authorization and new stored bytes. This is a new stop with its own limits. For broker requests the nonce is thus
  part of the idempotency key.
- An attestation counts only for a request whose bytes this attempt stored.

*Before:* the [evidence table](05-rc04-generations-rc02-entry.md#controller-record-layout)
and [part 7](07-rc09-rc12-rc01-promise-store.md#rc09-controller-skeleton-decisions)
had a nonce of 16 bytes, the
[request](09-v1-authority-and-fence.md#pinned-fence-artefact-formats-sn18) one of
32. The [step list](06-rc02-steps-and-partner-trigger.md#transition-step-list-r10)
said that a retry is never a new request, while
[part 9](09-v1-authority-and-fence.md#broker-state-machine-sn19) lets a fresh
request follow `UNKNOWN`. No text said when the bytes of a promise are fixed.

*Code:* `C1` and `C2` do it by this rule since [T19](18-building-the-controller.md#t19-the-close-c1-c2-and-c4),
`C3` since [T10](11-broker-process.md#c3-at-the-node), and the log takes a nonce of 32 bytes only. `I8` does not:
the slice that sends it adds it. No log with a nonce of 16 bytes exists outside tests, so the record version stays 1.0.

### RC01 decision summary

| ID | Decision |
| --- | --- |
| P1 | Promise floor lives in the control root (`promise-v1/…/<volume>/`): promise files `p<epoch20>-<term20>.hfsp` (`HFSNPRM`) and etcd-derived counter files `c<epoch20>-<term20>.hfsc` (`HFSNPRC`). One transition uses common counters across all members (RC10/RC02 obligation) and issues one promise per predecessor authority. Floor synced before the report embedding it. Stream copies inside close reports are evidence only. No kind 16. `Exclusions` lists the last selected certificates and proves no close (P1e, T2). |
| P2 | Order within one `(Cluster, RecoveryGeneration)`, resolved from the retained predecessor authority: both counters strictly rise; equal counters with different promise bytes conflict; equal counters against a counter floor need a fresh `GetGrant` match; exhaustion needs an operator and a new generation. |
| P3 | Startup floor from control root, own-stream report promises and a linearizable `GetGrant` per volume; a stream above the control root quarantines; a higher grant writes a counter floor; etcd unreachable waits. Checkpoints never touch the store; floor evidence in checkpoints is RC05's. |
| P4 | `VerifyNormalGraph` rules G-P1 to G-P5, one promise per predecessor, one generation per graph; in-graph consistency only. |
| P5 | Rights bind to node, incarnation and installed authority; a new incarnation starts with none; a resumed old one regains none. |
| P6 | Four domain kinds per predecessor, each closed by `CLOSED(P_k)` after a synced floor or by a covering fence attestation; the gate needs all of them, all `P_k` of one transition. |
| P7 | `AUTHORITY_UNCERTAIN_DETECTED`, `FENCE_REQUESTED`, `FENCE_REQUEST_WITHDRAWN` and `FENCE_COMPLETED` are separate records; the first failed or timed-out read, watch failure or quorum loss closes the gate (T2); quorum return reopens nothing by itself; reopening under the unchanged authority needs G-06, equal grant counters and a recorded withdrawal. |

No model or runtime check was run for this addendum. The AllOrigin model has
no returning owner after activation and no coordination loss; RC06 owns the
returning-owner extension.

### RC07 implementation notes

Task `lz4` (RC07), 2026-12-12. `internal/recovery/promise` implements the
store (P1, P1c), the order (P2) and the startup floor (P3) on `vfs`;
`authz.SetPromiseFloor` refuses an authority the floor closes (P5). Go and
`vfs.Simulator` crash tests only; nothing is wired into a daemon. The
following gaps in P1–P3 were **decided 2026-12-12 under the owner's
delegation; the owner may override**:

- **Write path.** An entry is written to `<name>.tmp`, synced, renamed to
  its final name, and the directory is synced; each directory level is
  created and its parent synced first. A crash therefore leaves no entry or
  the complete one. A leftover `<valid entry name>.tmp` regular file is an
  unacknowledged write: load ignores it and a later write of the same name
  truncates it. It never quarantines. Any other stray entry, including a
  `.tmp` name that does not parse or is not a regular file, quarantines. A
  torn final-name file can then arise only from damage, so the quarantine
  rule stays as written. The rename is exclusive: an existing final name
  refuses the write and fails the store. No lower file is deleted (the
  optional deletion in P1 is not used).
- **No lock across coordination reads (review round 1).** `Promise` and
  `Startup` decide and write under one per-store serialization, but release
  it for every `GetGrant`. After the read they decide again against the
  current floor, so a floor raised or quarantined meanwhile wins (the
  promise gets `SUPERSEDED`, the startup `QUARANTINED`). `Closed` and
  `Floor` take no lock at all: they read an immutable snapshot that is
  published only after each entry and its directory are synced. So the
  authorizer's per-frame check is never delayed by a write, a sync or an
  unreachable etcd.
- **All or nothing across volumes.** Every volume of the predecessor is
  decided first. If any volume refuses, nothing is written, and the answer is
  the strongest refusal: `CONFLICT`, then `NEEDS_OPERATOR`, then
  `SUPERSEDED`, then `REFUSED(registry-revision)`. Volumes that already hold the identical bytes are skipped.
  The answer is `ACCEPTED` if anything was written, and `DUPLICATE` if not.
- **Duplicate only at the top.** "Byte-identical to the highest promise
  file" counts as a duplicate only while that file is also at the effective
  counters. Below a later counter floor, the retry gets `SUPERSEDED(Ef, Tf)`,
  so an allocation made in the meantime is never answered with a stale
  acknowledgement.
- **The predecessor must be below the promise.** A promise whose `Epoch` is
  not strictly above every predecessor `NormalVolume.Epoch` is malformed and
  is refused (G-P3 on the participant side). So a promise accepted under
  predecessor `H` always closes `H` by the epoch rule.
- **Closed authority.** An authority is closed for a node when any of its
  volumes has `NormalVolume.Epoch < Ef`, or the volume's floor is incomplete
  or quarantined, or the authority is of another cluster or generation. The
  authorizer then grants no role to any launch: `Install`,
  `ExpectIncarnation`, `Negotiate`, `Declare`, `Advertise` and every `Check`
  refuse. A floor raised after READY closes live sessions at the next frame.
- **Stream evidence at equal counters.** A stream promise at the effective
  counters must be byte-identical to the top promise file. Different bytes,
  or a counter file at the top, quarantine like a stream above the root.
- **Grant reads.** In P3, `ErrNotFound` from `GetGrant` (no allocation ever)
  completes the floor unchanged. **Owner flag (review round 1):** when the
  floor is already non-empty, P1a implies etcd lost an allocation (an
  S02-like etcd restore), and quarantining would be the more conservative
  rule; it is not adopted here. etcd out of reach, or no reader, is
  `WAITING(coordination)`; any other error is [an error](07-rc09-rc12-rc01-promise-store.md#stored-answers-and-record-codecs-t5). A grant naming another cluster, volume or
  generation quarantines. In the counter-floor row of P2, a missing grant
  for any volume refuses with `SUPERSEDED`.
- **Not in RC07.** No kind-16 codec (P1 rejects a stream site). The
  `VerifyNormalGraph` rules G-P1 to G-P5 (P4) are **not implemented** here:
  they change the record graph verifier, outside this task's files. They need
  a follow-up task (proposed `RC07b`). Predecessor resolution from retained
  `HFSNOBJ` bytes and `UNKNOWN_PREDECESSOR` belong to the caller, which
  passes the resolved authority to `Store.Promise`.

### RC08 implementation notes

Task `qz4` (RC08), 2026-12-12. `internal/recovery/fence` implements P6 and
P7 as a machine that nothing calls yet: `Participant` (one domain's close),
`Closer` (the controller's per-attempt inventory) and `ServingGate`. The
F01, F02 and F04 scenarios run in `internal/replication/simtest`
(`fence.go`, `trace_fence_test.go`) over the eight R09 seeds. The following
gaps in P6 and P7 were **decided 2026-12-12 under the owner's delegation;
the owner may override**:

- **Close order at a participant.** The participant stops admitting
  appends, syncs and receipts under the predecessor **before** it persists
  the promise, then persists it through the RC07 store, then waits for every
  operation it had already admitted, then flushes (sequencer), and only then
  answers `CLOSED(P)`. Stopping early only narrows the window; persist before
  acknowledge holds as written. A refused promise (`SUPERSEDED`, `CONFLICT`, `REFUSED(registry-revision)`)
  leaves the domain stopped: a higher floor closes the predecessor anyway, and after a refused revision, where the floor
  may still allow it, the domain waits for the next transition. A store failure, `WAITING(coordination)` or `NEEDS_OPERATOR` gives
  no reply at all, so the controller sees silence (`UNKNOWN`). A request whose
  predecessor is not the domain's answers `UNKNOWN_PREDECESSOR` and stops
  nothing.
- **Domain states.** `OPEN` (not asked), `CLOSING` (asked), `CLOSED`
  (positive evidence recorded) and `UNKNOWN` (silence, timeout, dead socket,
  TTL, a stop whose result is unknown). `UNKNOWN` is never a close and later
  positive evidence still closes the domain. A close counts only after the
  controller's `FENCE_COMPLETED` record is durable; a record write failure
  fails the whole attempt's close set.
- **Reply binding.** A `CLOSED(P)` counts only for the exact inventory key
  (kind, node **and** incarnation, view, predecessor) and only with `P_k`'s
  exact canonical bytes. A reply of another incarnation of the same node is
  no evidence.
- **Attestation coverage.** An attestation covers exactly one launch and the
  views it lists; it never covers another incarnation of the node. An
  attestation the verifier rejects closes nothing.
- **Mounted cache domains (G-08 still open).** An inventory view domain
  carries a `Mounted` flag. A mounted domain closes only by a covering
  attestation: its participant persists the promise and stops admissions but
  answers `REFUSED` (without a reason; another answer than the one for a revision), and the controller refuses a cooperative close of it.
  `fence.CheckPublication` refuses publication into a mounted domain. Empty
  (unmounted) view domains close cooperatively. In the simulator A's view is
  mounted (its client holds cached owner reads) and the views of B to E are
  empty.
- **Records.** The P7 records and `FENCE_COMPLETED` are typed Go values
  behind the `RecordLog` and `CompletionLog` interfaces, durable before they
  take effect. Their bytes are in [part 7](07-rc09-rc12-rc01-promise-store.md#stored-answers-and-record-codecs-t5)
  (T5); the logs that hold them belong to the daemon wiring.
- **Superseded first (P7 (2)).** A grant above the floor supersedes the
  closure even when the G-06 check cannot pass (A unreachable): the gate goes
  to `SUPERSEDED` and never reopens under the unchanged authority, and the
  node writes its counter floor by repeating the RC07 startup grant read.
- **Genesis counters (P7 (2)).** When no allocation was ever recorded
  (`GetGrant` returns not-found) and the floor is empty, condition (2) holds,
  matching the RC07 startup rule that completes such a floor unchanged. A
  not-found grant over a non-empty floor keeps the gate closed (an allocation
  lost from etcd).
- **Reopen needs the exact acknowledgement.** The gate reopens only on the
  controller's acknowledgement of the ordinal of the withdrawal it wrote; a
  lost acknowledgement is retried and the gate stays closed meanwhile.
- **Successor activation.** The successor gate opens only on a complete
  close set of its transition and an `Installed` value naming the same
  transition and manifest.
- **Gate state comes from the durable log (review round 1).** A gate built
  over an existing log replays its own records (same closure, authority and
  launch) before it admits anything. An `AUTHORITY_UNCERTAIN_DETECTED` whose
  `FENCE_REQUESTED` was never written gives `GATED`, and the request is
  written then; an unwithdrawn request gives `GATED`; a written
  `FENCE_REQUEST_WITHDRAWN` gives `WITHDRAWING`. The controller's
  acknowledgement is not in the node log, so after a rebuild the controller
  retries it, and only that acknowledgement reopens the gate. A failed gate
  can therefore be rebuilt safely; a rebuild never reopens an unresolved
  request. A successor gate rebuilt over such a log activates into `GATED`.
- **Unchanged floor (P7 (2)).** The gate does not keep the floor it saw at
  detection. Instead it requires the floor's effective epoch to equal the
  installed authority's epoch and the fresh grant to equal the floor. A floor
  raised meanwhile is above the installed epoch and keeps the gate closed, so
  that covers the case in practice.

Simulator scope and gaps (not decisions, open work):

- `LEADER_LOST` is a retryable fault on the harness's grant reader, not a
  state of `coord.Memory`, whose files belong to other tasks; watches stay
  open through it, as an etcd client's do across a leader change. A later
  coordination task should add the state to `coord.Memory` so that F04
  matches its wording.
  `QUORUM_LOST` is `coord.Memory.SetQuorum(false)`.
- The fence broker and its stop are simulated: the stop crashes the machine
  and its control-root disk and issues an attestation that the harness
  verifier accepts. Nothing here is `native-vm-stop-v1`.
- Survey, selection, materialization and install are not run. The successor
  A' = B serves a copy of A's intact committed view after its gate activates
  and applies its own writes to that copy. Other origins do not write through
  the successor.
- The "gate check" that refuses a close record without a synced floor
  (ack-without-persist), flags a predecessor still accepted at a live node
  (join-half-closed, rollback-floor), a reopen without an acknowledged
  withdrawal (reopen-on-quorum, withdraw-skipped) and an accepted message
  from a stopped launch (revive-incarnation) is a harness assertion that
  reads every node's store directly. The controller cannot read remote disks;
  in a real run the participant's own persist-before-acknowledge rule is the
  only guard against ack-without-persist.
- F01-J allocates both volumes with two per-volume `Allocate` calls that land
  on the same counters, not with the RC10 closure reservation, and the
  G-P1–G-P5 graph rules are not checked (RC07b).
- `ServingGate.Complete` is exercised by unit tests and by gate-routed
  harness calls; the R09 origin and sequencer reply paths do not consult it.
- In F02, A's grant g to D is issued alone and held (A grants one slot of
  the file at a time, so C's later request waits behind it). The replay
  delivers g twice and D's floor-armed authorizer refuses both; D never
  reaches a COMMIT for g, because it never accepts the grant.
- The rule "restored quorum does not reopen the gate", cited by the planning
  report as `Takeover.md:944-953`, now lives in P7 (the line numbers moved).
  The F04 negatives reopen-on-quorum and withdraw-skipped are flagged by the
  gate check, not refuted by the oracle: nothing is transferred there, so no
  stale read is visible to it.

