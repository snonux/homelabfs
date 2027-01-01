# Ownership, fencing and takeover, part 7 of 10: RC09/RC12 decisions; RC01 promise persistence (P1)

> **What:** part 7 of 10 of [Ownership, fencing and takeover](../Takeover.md),
> lines 2765-3198 of the old single file, moved with rebased links
> (task v55) and corrected since; by `ad5` T2 on 2026-12-24: what the
> promise lists in `Exclusions` (P1e), evidence at `S3` and `I5`, 32-byte nonce.
> **When:** for the RC09 controller skeleton, RC12 materialize and
> install, and where a participant persists its promise (RC01 P1).
> **Sections:** RC09 controller skeleton decisions; RC12 materialize and
> install decisions; Where a participant persists its promise (P1); Stored
> answers and record codecs (T5). This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
### RC09 controller skeleton decisions

Status: task `mz4` (RC09), 2026-12-12. `internal/recovery/transition`
implements the controller record codec (pinned by hand-assembled golden
vectors), the `attempts/` and `volumes/` logs on `vfs`, and a controller that
runs the step list above against six phase-action interfaces (Discoverer,
Closer, Surveyor, Selector, Materializer, Installer). No participant, etcd,
broker or serving path is wired; `Status` is not emitted (W1). RC09 found
these gaps in the addendum and decided them; each is **decided 2026-12-12
under the owner's delegation; the owner may override.**

- **Completion of a per-participant step.** No instance-less record marks it:
  it is complete when every instance the action names at that moment has a
  COMPLETE. A step whose action names no instance is vacuously complete and
  writes nothing; after a restart the action is asked again.
- **Decision steps with no listed evidence class.** `C4`, `S4`, `S5`, `L1` and
  `L2` may complete with empty evidence (for example `S4` when no report is
  missing), but only after the action's `Verify` accepts it. Every other
  step's row is read as evidence groups: every item must be of a class the row
  names, and every group needs at least one item. Classes joined by "or" form
  one group; a row that needs several kinds of evidence has one group per
  kind. So `C2` needs an acknowledgement (6) and the old-authority frame ref
  (1); `M2` and `M3` need a frame ref (1) and the receipt acknowledgement (6);
  `I5` needs a barrier acknowledgement (6) and, for each old launch, an
  attestation (3 or 4) or its recorded answers (6). `C3`
  (6 or 4), `D4` (1 or 6, the statement that nothing was pending or that RAM is lost) and, for each old launch, `S3`
  (3, 4 or 6) are single groups of alternatives
  ([T2](08-rc01-close-and-notes.md#t2-close-per-launch); the code still
  wants a 3 or 4 at `S3` and `I5`); `D5` needs class 2. Each item's locator must also
  have the shape of the evidence table: class 1 nonempty, classes 2 and 3
  empty, class 4 exactly 32 bytes ([T2](08-rc01-close-and-notes.md#t2-bytes-first);
  the code still wants 16), class 5 at least one key byte plus the
  8-byte revision, class 6 exactly 32 bytes.
- **Evidence check before COMPLETE.** The controller rejects evidence outside
  the step's classes as an action defect (not a hold, not retried) and calls
  `Verify` before writing COMPLETE. Fresh evidence that does not verify is
  `WAITING(evidence:<ID>)`. Recorded evidence that no longer verifies after a
  restart is `QUARANTINED(evidence:<ID>)`, because the step cannot be redone.
- **Re-verification on resume.** A restarted controller re-verifies every
  COMPLETE of the log, in log order, before it runs any step.
- **Volume ownership.** `Create` writes the ATTEMPT record, then one volume
  INTENT (`Attempt` = this attempt) per member. A member whose current owner is
  live is refused unless the header lists the owner in `Supersedes`; then a
  SUPERSEDED record naming the old attempt precedes the new INTENT. The owner
  is the attempt of the last volume INTENT, unless that attempt's own log ends
  in FINISHED or SUPERSEDED. A loaded attempt that finds a SUPERSEDED naming
  it in a member's volume log writes SUPERSEDED in its own log and never acts.
  `Load` completes a claim interrupted by a crash.
- **D1 membership.** `D1`, like `D5`, compares the discovered members with the
  header written at ordinal 1; any difference supersedes the attempt (the
  caller starts a new attempt with the discovered closure). The
  comparison runs only on a completing answer: a held `D1` or `D5` (for
  example `WAITING(discovery)`) carries no members and stays held; duplicate
  members in an answer are ignored.
- **PARTNER hold record.** Withdrawn by SN04 (2026-12-13): a `PARTNER`
  attempt runs the RC02b steps and writes no `WAITING(partner-steps)` HOLD.
- **Log full.** The hold `NEEDS_OPERATOR(step-log-full)` is in memory only,
  since its HOLD record would exceed the cap.
- **Torn tail.** A record gets its name only after its bytes are synced (T9), so a
  crash leaves no torn one. A torn record is damage: the log fails closed as the
  layout requires.
- **In-memory supersession.** Supersession by another attempt on the same
  node is noticed at `Load`; a still-running attempt learns it from a
  participant's refusal of its lower promise.
- **Status.** A finished attempt reports `state` `SERVING` with phase
  `SERVING` and step `V1`; a superseded attempt reports `transition` `null`
  and `wait_reason` `superseded`.

### RC12 materialize and install decisions

Status: task `rz4` (RC12), 2026-12-12, pre-zq3. `internal/recovery/transition`
implements the `MATERIALIZING` and `INSTALLING` actions (`Materialize` for
`M1`–`M4`, `Install` for `I1`–`I5` and `V1`, `InstallLocal` for the `I3`
participant side) against participant interfaces; `internal/journal/record`
implements kinds 17 and 18; `sequencer.SeedReplacedA` is the replaced-A seed.
Nothing is wired to a real participant, etcd or broker. The `PARTNER`
steps `I6`–`I10` were added to the controller later by SN04; these RC12
actions refuse `PARTNER` requests. Each item below is **decided 2026-12-12
under the owner's delegation; the owner may override.**

- **Kind 16 hole.** `NormalRef.Kind` widens to 1–18; 16 (reserved by RC01)
  stays undefined: no payload decodes as 16 and a ref naming it is refused.
- **Graph rules as a separate entry point.** `VerifyTransitionManifest` takes
  the two manifest frames, the successor and every predecessor authority and
  the named frames as explicit inputs; `ResolveForwarded` lets a kind-17
  frame stand for its `Original`. `VerifyNormalGraph` is unchanged.
  `NormalAuthority` carries no term, so the manifest graph rule checks
  epochs only (each common volume's successor epoch exceeds the
  predecessor's and equals `Promise.Epoch`, RC01 G-P3); term order stays the
  promise store's rule (P2).
- **Actions read earlier evidence from the log.** The pair, the recovery
  refs, the successor hash and the reservation are read from the attempt
  log's COMPLETE evidence, so a restart rebuilds identical requests. `M1`
  records the pair as two class-6 items, one per member: the locator is the
  member's actual launch, the digest binds the role and both launches.
- **`M1` eligibility.** (Since T2 the pair is chosen at `D1` and `M1` only confirms
  it, [part 3](03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b); this code still
  chooses here.) A candidate (RC03 ranking, best first) is eligible
  when its actual incarnation answers, it is RecoveryReady and it reports
  every durable prefix the closure recorded for that node at least as long.
  The recorded floor is keyed by node: a different disk identity never
  resets it, so a shorter disk with a new UUID is never eligible; a new disk
  identity with the recorded prefix intact stays eligible (`M2`/`M3` write
  the complete graph anyway). The first two eligible candidates on distinct
  nodes are A and B; otherwise `WAITING(pair-unavailable)`. A recorded pair
  on one node is `QUARANTINED(pair-not-distinct)` at `M2`/`M3`.
- **Durable receipt.** `M2`/`M3` complete only from a receipt of the exact
  incarnation chosen at `M1` that lists every graph ref and the node's own
  kind-10 frame as durable (read back). Received or applied maxima are never
  consulted: a receipt without the refs is `WAITING(receipt:<ID>)`.
  Verification re-reads the receipt by key; a missing receipt never verifies.
- **`M4` digests.** The second member to complete must report the digest
  the first recorded; otherwise `QUARANTINED(view-mismatch)`.
- **`I1`.** The successor input (built by the caller from the `D2`
  reservation with `M1`'s pair) must name `M1`'s A and B, keep the cluster,
  recovery generation and every fence of its predecessors, list exactly the header's predecessors, have a
  promise closing one of them, and pass the epoch rule above; otherwise
  `NEEDS_OPERATOR(successor-authority)`.
- **`I2` manifest content.** `Transition` is the promise's transition;
  `Reservation` and `ReservationRevision` are the digest and locator
  revision of the `D2` class-5 item whose key ends in
  `transitions/<attempt>`; `Recoveries` are the `M2`/`M3` frame refs;
  `Frontend` is derived from the attempt (`FrontendFor`), so every retry
  names the same generation.
- **`I3`.** `InstallLocal` refuses an installation that does not name the
  node's exact launch (a restarted node is a new incarnation), then installs
  the authority (the RC07 floor refuses one the node's durable promise
  closes, which is how "matching promise" is checked), then calls
  `authz.ExpectIncarnation` for every other expected launch outside A and B.
  At a replaced A (no predecessor names its launch as sequencer) it calls
  `sequencer.SeedReplacedA` with the recovery's sources (only origin-held
  prefixes count; the longest per stream; a fresh Machine only, except that
  an identical re-seed while the Machine holds nothing else is a no-op, so
  an `I3` retry after a lost answer completes; review round 1) and
  re-seeds `verify.Trust` only with a cut of the successor authority. A
  fresh successor's grants start at serial 1 without predecessor, so its
  verifier starts with no trusted cut, and a predecessor's cut is refused.
- **`I4`/`I5`/`V1`.** The activation read must name `M1`'s A as owner. `I5`
  holds `QUARANTINED(frontend-not-fresh)` if the derived generation equals a
  predecessor's, and completes from a class-3 attestation plus an
  acknowledgement binding the generation and launch. `V1` completes from an
  acknowledgement binding the member's own `I2` manifest ref. An answer
  from another incarnation is `WAITING(answer:<ID>)`; a new-S node without
  an expected incarnation is `WAITING(incarnation:<node>)`.

Open after RC12: wiring to real participants and the coord client (W1),
`PARTNER` participant actions for real nodes (SN04 added `I6`–`I10` to the
controller only), splitting oversized reports, and `S2` writers of kind 17.

## Promise persistence and positive domain close addendum (RC01)

Status: specification addendum, task `dz4` (RC01 of the recovery split, dr3
scope), 2026-12-12, revised after review round 1 (common transition counters
P1a, one promise per predecessor P1b, etcd counter floors P1c, predecessor
resolution, floor-before-report order, fence request withdrawal in P7).
**Partly implemented:** P1, P1c, P1d (task v15), P2, P3 and the P5 authorizer gate by RC07
(`internal/recovery/promise`, `authz.SetPromiseFloor`; see
[RC07 implementation notes](08-rc01-close-and-notes.md#rc07-implementation-notes)); P6 and P7 by
RC08 as a not-wired machine with simulator scenarios only
(`internal/recovery/fence`; see
[RC08 implementation notes](08-rc01-close-and-notes.md#rc08-implementation-notes)); P4 is
unimplemented. Every decision below, including those revisions, was
**decided 2026-12-12 under the owner's delegation; the owner may override.** It follows
[Architecture](../../Architecture.md),
[Cluster and ownership](../../Cluster-and-ownership.md#coordination-without-per-operation-etcd-access),
the [multi-writer review](../../reviews/20261030-multiwriter-review.md) and the
[task reconciliation](../../reviews/20261030-task-reconciliation.md) row `dr3`
("durable promises and positive fencing covering all admitted
origin/reader/cache domains; etcd grant or timeout alone never stops stale
local/cached I/O"). It changes no existing record kind, byte, golden or
serving-path code. The v1 rules it replaces for all-origin use are
[Promise and history-selection rules](10-v1-controller-and-validation.md#promise-and-history-selection-rules)
(first two paragraphs) and the gating paragraph of
[Explicit serving authority](09-v1-authority-and-fence.md#explicit-serving-authority-no-clock-lease-assumption);
both stay as historical v1 text. The simulator definitions of F01, F02 and
F04 are in [Simulation](../Simulation.md#takeover-fault-scenarios-f01-f02-f04-rc01).
The implementation owners are RC07 (promise store and stale-incarnation
rejection) and RC08 (close/serving gate machine and the three sim scenarios).

### Where a participant persists its promise (P1)

The `CLOSING` row says "persist nondecreasing transition promises before
acknowledging close" but names no site; the only exact rules are v1's.

Options considered:

1. **Own origin stream** as a new normal kind 16. Rejected. A promise covers
   a closure, while a stream is per volume and per epoch directory, so the
   promise would land in a stream of the authority it closes. Stream frames
   are contiguous from 1, capped at 4096 per instance and cannot be released
   until `8r3`; a node that holds no stream for some member would need one
   just to promise. Replicating the frame gives no rollback protection either:
   a restored pool rolls the stream back together with everything else.
2. **Both, with the stream as the authoritative copy.** Rejected for the same
   reasons.
3. **Chosen: the node's control root is the acceptance site; the stream holds
   evidence copies only.** The control root already holds the
   installed-authority candidate (G-06) and the exclusion attestation, outside
   payload directories, and the v1 rule "load the highest durable promise
   before network acceptance" needs a local site read before any session
   opens. The participant's sealed `OriginCloseReport` (and a
   `ReportEquivalent` written for it) already embeds the exact
   `TransitionPromise`; that copy is survey evidence, never the floor source.
   RC07 therefore adds **no** kind-16 record.

**Store layout.** One directory per volume and recovery lineage:
`promise-v1/<cluster>/<recovery-generation>/<volume>/` in the control root.
Each accepted promise is one exclusive, never-rewritten file
`p<epoch20>-<term20>.hfsp`. Its bytes are a store-level envelope, not a
normal record, in the style of `HFSNSEAL` and `HFSNEXA`:

| Offset | Size | Field | Rule |
| ---: | ---: | --- | --- |
| 0 | 8 | magic | `HFSNPRM\0` |
| 8 | 2 | major | 1 |
| 10 | 2 | minor | 0 |
| 12 | 4 | reserved | 0 |
| 16 | 4 | total length | 24 + body + 4 |
| 20 | 4 | body length | 48 + promise length |
| 24 | 16 | `Cluster` | nonzero; equals the directory |
| 40 | 16 | `RecoveryGeneration` | nonzero; equals the directory |
| 56 | 16 | `Volume` | nonzero; equals the directory |
| 72 | n | promise | the exact canonical normal3 field encoding of `TransitionPromise` (same rules as a record body, no record envelope) |
| end − 4 | 4 | CRC32C | Castagnoli, over every preceding byte |

`Epoch` and `Term` in the file name must equal the decoded promise. Decoding
accepts only exact canonical bytes. The file and its parent directory are
synced before the participant acknowledges anything that depends on the
promise. A partial or undecodable file, or a name that does not match its
bytes, puts that volume in `QUARANTINED`; it is preserved and never repaired
automatically. RC07 may delete a strictly lower file of the same kind only
after the higher file and its parent are synced. The volume's floor is defined
in P1c below.

**Transition counters (P1a).** A promise's `Epoch` and `Term` must be
comparable with the per-volume etcd grants (`coord.Grant.History.Epoch` and
`CoordinatorTerm`), because P3 learns floors from those grants. Today the
allocator raises each volume by one from that volume's own floor, so the
counters of the volumes of one closure can differ. A single promise counter
pair can then not be checked against each volume. RC01 therefore fixes:

- One transition allocates **common counters** for every volume of every
  predecessor authority it closes: `E = 1 + max(History.Epoch)` and
  `T = 1 + max(History.CoordinatorTerm)` over all those volumes' current
  grants (and their policy floors). Every member's new grant records exactly
  `(E, T)`, and every promise of the transition carries `Epoch = E` and
  `Term = T`. Each successor `NormalVolume.Epoch` equals `E`.
- Because every member is raised to the closure maximum, a later transition
  over any subset or superset again exceeds every floor it meets.
- **Obligation on RC10 (closure-wide reservation, spec gap 4) and the RC02
  key codec:** the closure allocation must take this common floor as an input
  and write all member grants in one etcd transaction. Until then, a
  multi-volume transition cannot be allocated; single-volume transitions
  already satisfy the rule with today's `Allocate`. Task `nz4` (RC10)
  meets this obligation: `coord.Reserve` gives every member the common
  `(E, T)`, and `coord.Activate` writes all member grants in one transaction.

**One promise per predecessor (P1b).** A transition may close several
predecessor authorities at once (a closure join; `NormalRecovery.Predecessors`
is a list). It then issues **one `TransitionPromise` per predecessor
authority**. All of them share `Transition`, `Epoch`, `Term` and
`RegistryRevision`; they differ in `PredecessorAuthority` and `Exclusions`.
A volume belongs to exactly one predecessor authority, so every volume gets
exactly one promise from the transition, and no two promises of one
transition ever meet at the same volume floor.

<a id="t2-exclusions"></a>
**What `Exclusions` lists (P1e).** *Decided 2026-12-24 under the owner's
delegation (task `ad5`, T2); the owner may override.* The promise is sent before
anything is closed, so it can list no proof of a close, and it lists none. For each
member volume of the predecessor, `Exclusions` holds the ref of the selection
certificate of the last selected slot of which the sender durably holds a verified
copy; the set is without repeats and in canonical order. This holds for `C1`, `I8` and
[joint admission](03-fr3-promotion-and-admission.md#em21-implementation-decisions),
where the last selected slot is the boundary. A volume without such a slot adds
nothing. If no volume has one, no promise can be built. So `D1` checks
this and refuses with `NEEDS_OPERATOR(no-selected-slot)` ([but under a successor](21-a-node-that-comes-back.md#before-the-commit)), before anything is reserved
or gated: a volume that was never written has no takeover, and a person decides.

Nobody may read the field as the proof of a stop or a close, or as the end of the
selected cut: only the survey finds that. The sender's certificate can be older than
another node's. A survey takes no end of a journal from it, [also not from the first
frame](24-a-new-disk.md#a-disk-that-is-lost-within-a-takeover) that stands there under a successor if the sender has no certificate. So the bytes are built once and stored before they are sent
([bytes first](08-rc01-close-and-notes.md#t2-bytes-first)).

*Before:* the 3.0 codec demanded at least one entry; RC02
([part 6](06-rc02-steps-and-partner-trigger.md#open-after-rc02)) left its meaning at
`C1` to RC01, and RC01 did not give one.

*Code:* `placement.Actions` builds it this way, and for `C1` the takeover controller, which also checks it at `D1`
([T19](18-building-the-controller.md#t19-the-close-c1-c2-and-c4)); no daemon runs that. The simulator lists an invented close ref. No store or verifier
of a promise looks at what the field names.

**Volume scope.** A participant applies a promise to every volume of its
predecessor authority and writes one file per volume. It acknowledges only
after all of these files are synced. A crash between files leaves some
volumes raised and others not; that is safe, because raising is monotonic,
and a retry writes identical bytes (idempotent).

**Resolving the predecessor.** A `TransitionPromise` names neither a cluster
nor a generation. The participant resolves `PredecessorAuthority` to a
`NormalAuthority` it retains (its installed authority or a retained
predecessor, as exact `HFSNOBJ` bytes in the control root) and takes
`Cluster`, `RecoveryGeneration` and `Volumes` from it. If the hash is unknown
locally, the participant refuses with `UNKNOWN_PREDECESSOR`, unless the close
request carries the exact `HFSNOBJ` authority object. It accepts that object
only if its payload hashes to `PredecessorAuthority`, its `Cluster` and
`RecoveryGeneration` equal the node's own, and the node is in its `Admitted`;
it then retains the object and proceeds. Supplying an authority can only
raise floors, never lower them.

**Counter floors from etcd (P1c).** etcd grants carry counters, not promise
bytes, so the store holds a second entry kind. A counter floor is the file
`c<epoch20>-<term20>.hfsc` in the same volume directory, written exclusively
and synced like a promise file:

| Offset | Size | Field | Rule |
| ---: | ---: | --- | --- |
| 0 | 8 | magic | `HFSNPRC\0` |
| 8 | 2 | major | 1 |
| 10 | 2 | minor | 0 |
| 12 | 4 | reserved | 0 |
| 16 | 4 | total length | 24 + 112 + 4 |
| 20 | 4 | body length | 112 |
| 24 | 16 | `Cluster` | nonzero; equals the directory |
| 40 | 16 | `RecoveryGeneration` | nonzero; equals the directory and `History.Generation` |
| 56 | 16 | `Volume` | nonzero; equals the directory and `Grant.Volume` |
| 72 | 16 | `Configuration` | `History.Configuration` of the grant |
| 88 | 8 | `Epoch` | `History.Epoch`, at least 1 |
| 96 | 8 | `Term` | `History.CoordinatorTerm`, at least 1 |
| 104 | 8 | `GrantRevision` | etcd revision of the grant (`Allocation.Revision`), at least 1 |
| 112 | 8 | `PolicyRevision` | `Grant.PolicyRevision` |
| 120 | 16 | reserved | 0 |
| end − 4 | 4 | CRC32C | Castagnoli, over every preceding byte |

The same canonical-decode, naming and quarantine rules as for promise files
apply. The volume's **floor** is the pair (highest promise file, highest
counter file). Its **effective counters** are the larger `(Epoch, Term)` of
the two; because both counters rise together in every allocation, the two
pairs are never crossed in a valid store, and a crossed pair quarantines the
volume.

**Retirement at kind 19 (P1d).** *Decided 2026-12-13 under the owner's
delegation (task v15, scope revised in review round 1); the owner may
override.* A floor closes only authorities below it, so it cannot close a
superseded authority whose restored registry reissues grants at or above the
floor
([S02](../Backup-policy.md#stale-clients-after-an-older-coordination-restore)).
A node that installs a kind 19 therefore retires what that record
supersedes on this node: **the volumes of each predecessor authority the
record names**, in the node's generation.

Scope. A kind 19 is per closure, while one node generation is shared by
every closure the node serves. The retirement is therefore per volume, not
per generation: a volume belongs to exactly one predecessor authority
(P1b), so another closure's volumes, authorities and promises on the same
node and generation are untouched. An authority of the node's generation
that contains at least one retired volume is refused as a whole, so a
restored registry cannot reopen a retired volume by reissuing it under
another closure or next to other volumes.

The retirement is one exclusive, never-rewritten file `retired.hfsr` in the
volume directory, next to that volume's promise and counter files, written
and synced like a promise file:

| Offset | Size | Field | Rule |
| ---: | ---: | --- | --- |
| 0 | 8 | magic | `HFSNPRR\0` |
| 8 | 2 | major | 1 |
| 10 | 2 | minor | 0 |
| 12 | 4 | reserved | 0 |
| 16 | 4 | total length | 24 + 96 + 4 |
| 20 | 4 | body length | 96 |
| 24 | 16 | `Cluster` | nonzero; equals the directory |
| 40 | 16 | `RecoveryGeneration` | nonzero; the superseded authority's generation; equals the directory |
| 56 | 16 | `Volume` | nonzero; equals the directory |
| 72 | 16 | `Successor` | nonzero; the kind 19's `NewGeneration`; differs from `RecoveryGeneration` |
| 88 | 32 | `Loss` | SHA-256 of the exact kind-19 frame; nonzero |
| end − 4 | 4 | CRC32C | Castagnoli, over every preceding byte |

The node accepts a retirement only from a frame that decodes as a kind 19 of
its cluster, starts another generation and names, among its `Predecessors`,
an authority of the node's own generation that the node resolved as for a
promise; it is called once per such predecessor. The graph and approval
checks of the kind 19 stay with the installer. Order: every volume's file
and directory are synced **before** the successor authority counts as
installed; a node that finds the kind 19 again after a crash repeats the
call, and volumes that already hold the same frame are skipped. From the
durable entry on, the node refuses every grant, acceptance, choice, receipt
and promise under any authority of its generation over that volume,
whatever its epoch, and needs neither a complete startup floor nor a grant
read to do so. The volume's floor stays as it is. A retirement entry that
does not decode, or does not match its directory, quarantines the volume
like any other damaged entry, which refuses at least as much.

A different kind 19 for an already retired volume is refused, nothing is
written for any volume of that predecessor, and the first entry stays. A
correct run never asks for this: `L2` reserves the closure exclusively for
one transition, `L6` writes that transition's frame once (a re-run reads it
back), and from `L2` on the old generation can never be reopened, so no
second loss transition can name the same predecessor. If it happens anyway,
two loss records claim the same predecessor; that `L7` stops, the volume
stays retired (safe), and the operator must resolve the two records before
anything is installed. No automatic route replaces a retirement. In a rollback,
one by a superseded transition is a receipt for the one that supersedes it.

**Order (P2).** Promises are comparable only within one
`(Cluster, RecoveryGeneration)` lineage, resolved as above. For a candidate
`N` against the floor of one volume, with effective counters `(Ef, Tf)`:

| Relation | Outcome |
| --- | --- |
| `N` is byte-identical to the highest promise file | Duplicate: succeed without a new file. |
| `N.Epoch > Ef` **and** `N.Term > Tf`, and `N.RegistryRevision` is at least the promise file's | Accept: write and sync, then acknowledge. |
| `(N.Epoch, N.Term) = (Ef, Tf)`, the highest entry is a promise file, bytes differ | Conflict: refuse and report both promises; the attempt goes to `QUARANTINED`. |
| `(N.Epoch, N.Term) = (Ef, Tf)`, the highest entry is a counter file, and `N.RegistryRevision` is at least the promise file's, if there is one | This is the attempt whose **grant** is in etcd while the node had not yet promised (or lost the promise to a restore). A grant is written by the older `Allocate`, or by `Activate` at `I4`; a closure reservation (`D2`, `Reserve`) writes none, so an attempt that only reserved never meets this row through its own reservation. Each volume is checked against **its own** grant and floor entry: for every volume `v` of `N`'s predecessor authority, a fresh linearizable `GetGrant(v)` must return exactly `(N.Epoch, N.Term)` (the common counters of P1a), and, where `v`'s highest entry is a counter file, that grant's `Configuration` must equal **that** file's `Configuration`. Every allocation reserves a fresh configuration per volume, so configurations are never compared across volumes. If every volume passes, write the promise file for every volume. etcd serializes allocation, so only one attempt can hold those counters for those configurations. If any volume fails, refuse with `SUPERSEDED` and the counters of the counter file, which are those of `N`, and write nothing. Decided 2026-12-12 under the owner's delegation (review round 2); the owner may override. |
| The counters are those of the row above, or both higher, but `N.RegistryRevision` is below the promise file's | Refuse for good with `REFUSED(registry-revision)` and the floor: the floor does not supersede `N`, but no repeat of `N` is ever accepted, also not after a restart that wrote a grant with `N`'s own counters as a counter floor (before 2026-12-25 this said `N`'s own reservation, which is no grant and becomes no floor). No grant is read for it. A new attempt with the current revision is needed. |
| Anything else (lower, or crossing such as higher epoch with lower or equal term) | Refuse with `SUPERSEDED(Ef, Tf)`; the proposer's attempt must rediscover. |
| `Ef` or `Tf` is `2^64 − 1` | No further promise is possible in this lineage: `NEEDS_OPERATOR`, recovery only through an authorized new generation. Counters never wrap. |
| `N` resolves to a different recovery generation | Not comparable: refuse. A new generation enters only through the separately authorized loss/emergency route, never as an ordinary promise. |
| A volume of `N`'s predecessor authority is retired (P1d) | Refuse, whatever the counters; nothing is written for any volume. |

If several volumes refuse, the answer is the strongest one, whatever their order: conflict, `NEEDS_OPERATOR`, superseded, registry revision.

Both counters must rise strictly, matching "epochs/terms greater than every
validated promise in that lineage" in the v1 text. Acceptance and promise
persistence share one serialized state machine per node, as in v1: an
acceptance that wins the race is in the report; a promise that wins refuses
every later acceptance under the predecessor authority. A counter floor has
the same refusing effect: the node refuses every grant, acceptance, choice
and receipt under any authority whose `NormalVolume.Epoch` for that volume is
below `Ef`.

**Write order.** The floor file and its parent are synced **before** a close
report or equivalent that embeds the promise is appended to the node's
stream. So a crash between the two leaves the root ahead of the stream, never
behind it, and the stream-above-root check in P3 fires only on real damage.

**A name counts only when it is durable** (2026-12-24, task `ad5`). A process that ends
between the rename of an entry and the sync of its directory leaves a name that the next
process can read and a power cut can still take away. So opening the store syncs each
directory before it reads the names in it, and a sync that fails refuses the whole store.
Before this, a repeat could be answered `DUPLICATE` for a promise that the disk then lost.
The controller's log keeps the same rule: its last record and its directory are synced
before anything is read from it. So do the installed authority, a replica's root pointer
and install root, and a tree that `L3` preserved.

**Load before accept, and no rollback (P3).** At startup, before the
recovery-only handshake or any session is admitted, the node loads every
floor and computes the startup floor per volume from:

1. its control-root floor (promise and counter files);
2. the `Promise` of every close report and equivalent in its own verified
   origin streams (the evidence copies);
3. the latest grant of that volume in etcd, read with linearizable
   `GetGrant` once in `STARTING` (next to the G-06 (b) read). The grant is
   never below the activated authority, because activation follows
   allocation, so the activation registration adds nothing above it.

If (2) exceeds (1), the control root was damaged or rolled back on its own
(the write order rules out a crash). The volume goes to `QUARANTINED`,
because the same root holds the installed authority. If the counters of (3)
exceed the effective counters of (1), the disk was restored to an older state
or the node missed a transition while offline. The node writes a **counter
floor** (P1c) from that grant, treats every older authority as closed and
continues only as a recovery-only participant. It never invents promise
bytes. etcd is outside the storage rollback domain (an etcd snapshot restore
is S02 and needs a new generation). If etcd is unreachable, the startup floor
cannot be completed and the result is `WAITING(coordination)`. A read that etcd denies, a refused
certificate and a damaged grant complete it neither, but have a name of their own. An own stream that
does not read holds it only if etcd has [an attempt that can have had a promise](13-building-the-messages.md#the-steps-of-t6). No
old-authority grant, acceptance, choice or receipt is accepted while the
floor is incomplete. So restoring an older local disk never establishes a
lower promise, as the v1 rule requires.

**Checkpoints.** The v1 text has checkpoints and replacement catalogs retain
promised floors. Here the control-root store is outside every checkpoint,
trim and replacement domain: no checkpoint install, trim or restore reads,
lowers or replaces it. Whether the all-origin closure checkpoint manifest
also embeds floors as evidence is left to RC05 (closure checkpoint layout).

### Stored answers and record codecs (T5)

*Decided 2026-12-24 under the owner's delegation (task `ad5`, T5); the owner may override.* **Built as a library** in
`internal/recovery/participant`: formats, store and the four steps. A daemon with `all_origin_takeover` hands them the asks of its [takeover sessions](13-building-the-messages.md#what-6j-does-with-the-sessions); off by default.

**One key, one answer.** A node keeps its answer to `D3`, `D4`, `C1` and `C2` under the key (attempt, step, node) and syncs it **before** it
gives it. A repeat of the identical request gets the same bytes, also after a restart. Another request under an answered key is refused. The
answer names the request by its SHA-256, and the request includes the launch it is meant for, the trigger, and each predecessor with the
exact bytes of its promise.

**Who made it.** The answer names the launch that made it. A later launch of the node may hand on what is stored; those bytes still speak
for the earlier launch only. It makes no answer in the earlier launch's name. So a `CLOSED(P)` that was not stored leaves that launch to
[exclusion](08-rc01-close-and-notes.md#t2-close-per-launch).

**Who gives it.** The message around the stored bytes names the launch that gives them. If that is not the launch that was asked, then at
`D3` and `D4` it is **no** answer: gate and RAM were those of a launch that is over, and before `C1` nothing binds the later one. At `C1`
and `C2` it counts, as the promise binds the node; it closes the rights of the earlier launch only. A stored `C1` or `C2` that says done
counts **only while exactly that promise is on disk**, for every volume of the predecessor. If it is not, the node gives neither that answer
nor another one for the attempt.

**The steps** (`Node`). All of this is for the controller of the attempt only ([who may ask](12-participant-messages.md#who-may-ask)). A request is refused before any effect if it is for another launch without a stored answer, names an unknown
predecessor, names two predecessors over one volume, or brings another promise than the attempt's other step had. So is one for an attempt that is blocked or lost a promise, and
one whose answer could be larger than a record (1,040,384 bytes, so that [each can be sent](12-participant-messages.md#sizes)): otherwise the effect would be there and could never be told. `C1` counts what `C2`
adds, `D4` the most frames that the ledger can ever have pending. Then the rights under **all** named predecessors stop, for good and also
after a restart once an answer is stored. `D3` does no more. `D4` waits for admitted work, syncs the pending frames and names them, or says
explicitly that nothing was pending; a repeat after an error names them again. A launch that is not the authority's A or B, on the node that
was, says that the RAM is lost. `C1` syncs the promise. `C2` closes each right of the launch and names one frame of the node, the last
of [one journal](12-participant-messages.md#what-a-node-says-of-its-frames), or says explicitly that there is none. The frame is no frontier and no upper bound, *there is none* proves no absence,
and what the node has comes from `S1`, for every journal. *There is none* is no evidence of class 1, which the row of `C2` wants beside the acknowledgement, so today
`C2` does not complete with it. A promise that is refused as superseded or as a conflict is an answer too, and is stored.

**No answer has a name.** At `C1` and `C2` alike. The node says it; it is not silence, closes nothing and is not stored, and what was
stopped stays stopped. [Part 12](12-participant-messages.md#refusals) has the message for it; nothing sends it yet.

- *Not yet* (`ErrNotYet`): etcd cannot be reached, or the startup floor is not complete. The same request may be sent again.
- *Never* (`ErrNever`, with a reason): no launch of this node ever accepts this request. Registry revision, retired volume, invalid promise,
  two predecessors over one volume, or size: only a new attempt may do better, and the guest of a healthy node is not to be stopped for it. Exhausted counters: only a new generation. A conflict whose two promises do
  not fit into one answer: the attempt goes to `QUARANTINED`, as after a conflict.
- Any other error says neither, and a person looks: damage, a failed write, `ErrGrantDenied` (etcd denies the read; a refused certificate should be here too, but `GetGrant` does not tell it, so today it is a *not yet*), `ErrGrantUnreadable` (the grant is
  damaged). The last two also when the startup floor is incomplete for that reason.

**Store.** `participant-v1/<cluster>/<attempt>/s<step5>.hfsntpa` in the control root, written like a promise file (temporary file, sync,
rename, sync of the directory), never rewritten or removed, at most 4,096. One store at a time holds the lock of `participant-v1`; a second
one is refused. When it is opened, the control root, each directory and each file are synced before a name or a byte is trusted; a sync that
fails refuses the store. Otherwise an answer whose writer ended before its sync, or a copy that was put back without one, could be given,
lost by a power cut and made again with other bytes. A leftover `<valid name>.tmp` was never given and is ignored. Without room on the disk
no answer is given, and the same request may be tried again. After an error from the rename on, only opening the store again may tell.

**Damage.** A file with the name of an answer that is torn, damaged, unreadable, of a newer format, or of another cluster, node, attempt or
step blocks **its attempt** on this node, all steps, for as long as it is so. Every other attempt goes on. The node cannot know which
predecessors that answer named. If it was a `C1` or `C2` that said done, P is on the disk and closes the predecessor: no right under it is
given again, whatever can be read. If it was a `D3` or `D4`, there may be no promise, and the gates of the later launch are open again, as
they are when the node ended before it answered at all. What protects then is **not** the missing `CLOSED(P)`, as the controller can close
the earlier launch by exclusion. It is two other rules:

1. **A restarted node serves nothing until a transition,** so the later launch does not use its rights.
2. **The rights of a later launch count too.** One that shows up before `C4` is complete enlarges the
   [inventory](08-rc01-close-and-notes.md#per-domain-close-handshake-p6): each of its rights is closed as well, or it is given none. A close set that has only the earlier launch is not complete.

This library holds neither: it gives a later launch its choice right. The check is the controller's, at `C4` ([T19](18-building-the-controller.md#t19-the-close-c1-c2-and-c4)). To close every
authority of the node instead would let one bad sector of an old attempt stop the node for good. An unknown name, or another cluster's
directory, refuses the **whole store**. All files stay as they are. An undamaged record of a newer version or step has an error of its own,
`newer format`: every version keeps magic, version and the CRC32C at the end, so damage does not look like it.

**A newer build.** Whoever writes answers to another directory names it `participant-v<number>` in the same control root, and creates and
syncs it before the first answer in it. It holds the lock of `participant-v1` as well, and leaves that directory. A build that finds such a
directory of a version it does not know refuses the whole store with the error `newer format`, because keys may have been answered there. A
copy that a person put by must not have such a name.

**What a person may do.** The node reports the blocked attempts with file and cause.

- *Damage:* start a new attempt that supersedes the blocked one. It has another UUID, so the file does not concern
  it. Leave the file; it may be copied out for inspection.
- *Newer format*, of a file or a directory: start the newer build again. Nothing is broken. **A newer build that was
  started once bars the way back**, also if it never answered: its directory is enough. So decide on the upgrade before its first start, node by node.
- *Unknown name:* find out who made it. Only what is certainly no answer may be moved out.
- **Never** remove, edit, move or replace an answer, and never put back or remove `participant-v1` alone, without the
  `promise-v1` of the same moment beside it: the node would answer a key a second time. The very same file from a copy replaces nothing, and
  for one that cannot be read there is [one exception](15-the-status-of-a-takeover.md#an-answer-that-cannot-be-read), with a proof.

**An older copy that is put back.** It is durable before it is used. But it, or an empty directory, lacks answers that were given, and the
store cannot notice. The node, always as a new launch, may then make another answer to such a key. This stays harmless only while two rules
hold: a launch answers only requests to itself, which the asker checks, and the controller keeps the first answer in its own log and never
replaces it. If only the promises are older, a stored `CLOSED(P)` without P is not given (above). If both are older, the [startup
floor](#where-a-participant-persists-its-promise-p1) from etcd's grant and the node's own stream is what still closes the old authority.

**Bytes.** Each record has the frame of a promise file: magic, version 1.0, reserved, total and body length, body, CRC32C. Integers are
big-endian, `bytes` and lists have a `u32` length or count, `Launch` is node and incarnation, a ref is a canonical `NormalRef`. Only the
bytes that the encoder writes are accepted.

| Magic | Body |
| --- | --- |
| `HFSNTPA\0` answer | `Cluster`, `Attempt`, step `u16`, node, `Launch`, request SHA-256, list of results (1 to 32, rising by predecessor) |
| its result | predecessor hash, promise `bytes`, outcome `u8` (1 done, 2 superseded, 3 conflict), epoch, term, existing promise `bytes`, RAM `u8` (1 flushed, 2 nothing was pending, 3 lost), list of refs, list of (right `u8`, frontier `u64`), last-frame state `u8` (1 there is one, 2 none), list of at most one ref: the last frame of one journal, no frontier |
| `HFSNFRQ\0` P7 record | kind `u8` (1 detected, 2 requested, 3 withdrawn), ordinal, closure, authority hash, `Launch`, cause `bytes` (UTF-8, at most 1,024), ordinal referred to, time `i64` |
| `HFSNFCL\0` `FENCE_COMPLETED` | domain (kind `u8`, `Launch`, view, predecessor hash), promise `bytes`, method `u8` (1 cooperative, 2 fenced), attestation hash, frontier, ordinal |

A field that does not belong to the step or the outcome is zero or empty. `D4` always has a RAM state and a done `C2` always a last-frame
state: zero there is refused, and so is a list that does not fit the state. Flushed has at least one ref, nothing pending has none. The refs
of `D4` rise strictly by stream and sequence. A conflict carries another canonical promise at the same epoch and term; a superseded one a
floor that is not below the promise in both. A promise is there exactly at `C1` and `C2`. Refs are frames of the node's own stream. Rights
are those of `C2`; a view is not among them, as it closes at `C3`. `PARTNER` gives these steps another scope and is refused.
