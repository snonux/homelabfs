# Periodic preferred ownership and cooperative handoff

> **2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md). Where this
> document speaks of a guest 9p mount or cache, the
> [cache domain rule](../NFS-guest-path.md#cache-domain-rule) applies instead.


Status: `kz3` specification, 2026-10-31. **Not wired:** counters, policy,
export/import and the handoff controller exist as Go and sim code only (SN15,
SN16 and SN17 addenda). The separate
[bounded model](../../spec/tla/PreferredOwner-results.md) has its own finite
scope. The [9p credential/trust design](../lab/Retained-9p-authorization.md) was
selected separately on 2026-10-31. This specification provides no kernel cache
mechanism, installation/publication authority or change to the narrow
[approved native fence policy](Takeover.md#approved-isolated-fence-policy-native-vm-stop-v1).
The numbers, the wire encodings and the names D9/D10 are pinned in the
[SN14 addendum](#placement-wire-numbers-and-d9d10-sn14-addendum) (spec only,
2026-12-13).

The preferred owner A orders and projects the complete committed state in RAM.
Every admitted normal origin O can read/write every volume subject to installed
authority, permissions and readiness. For remote O, M=A supplies the memory copy;
for O=A, M is a distinct configured B. The durable fragment remains at O.
Preference changes locality, never the right to originate operations.

## Original request measurement

At the first authenticated frontend admission, assign an immutable measurement
identity `(frontend domain incarnation, request serial)` and record its original
FreeBSD daemon host. The frontend must authenticate this provenance; a forwarded
message cannot invent or replace it. Count once after validating the admitted
normal domain and volume/view binding, before ordering or permission evaluation.
Completed, queued and permission-denied valid requests all represent demand.
Malformed, unauthenticated, unadmitted or wrong-volume requests do not count.
An interrupted admitted request still counts once. Counter saturation, missing
identity or exhausted deduplication budget marks that summary incomplete; it does
not silently bias a balancing decision.

Count read, lookup, getattr, readdir, access, mutation, explicit transaction and
sync/barrier requests equally, one unit per original daemon-visible request.
Do not count replication, memory receipts, journal/apply/catch-up work, control
traffic, view-recall/drain commands, or synthetic internal requests as demand.
A drain carrying a genuinely new original frontend request counts that request
once; reinjection/forwarding of an existing identity does not count again.
Forwarding to A, retrying a transport message and retrying the same anchored
operation ID contribute no extra units, even through another origin. Such a retry
retains the original measurement binding and durable O; if the original binding
cannot be established, report incomplete statistics rather than guessing a new
original request. A genuinely new application operation ID is a new request,
including a new read invocation of the same path. Guest/kernel cache hits and
CPU mmap stores invisible to the daemon are unobservable and contribute no
count; these statistics are not a syscall or byte-rate meter.

Keep counters for `(volume UUID, original host, time bucket)` locally. For a
multi-volume request, charge one unit to each explicitly bound participant volume
(including its immutable anchor/home dependencies), and store the request's
participant vector. Repeated visits to a volume charge it once. At closure
aggregation, count the union of measurement identities across member volumes,
once per original request and host, rather than summing duplicate transaction
charges. A request touching two unrelated closures before admission records no
new joined closure until the normal affinity protocol binds it. A late binding
updates the exact affected bucket/vector or makes that window incomplete.

Use a rolling five-minute window with one-minute aligned buckets. Deduplicate
identities across forwarding, retries and all buckets for at least the active
window plus the 90-second reporting deadline; durable anchored-request bindings
retain their original charge time, so arbitrarily late retries cannot become new
measurements after dedup GC. Domain incarnation/serials cannot be reused. Closed
bucket digests, completeness flags and participant identity sets (or an exact
bounded union representation) accompany counts; a probabilistic cardinality
estimate does not decide ownership. Bound these structures with explicit credits;
budget overflow suppresses balancing, without weakening normal I/O correctness.

Publish authenticated summaries every minute, off the I/O path. Bind each to
cluster/registry generation, reporter incarnation, monotonically increasing
report serial, exact bucket start/end, volume/closure-manifest version,
completeness and origin identities. Reject old-incarnation, changed-manifest,
non-increasing/replayed, future or malformed summaries. A restarted reporter
must establish a complete window again or supply verified continuous counters;
an empty reset is not low demand. The collector uses its monotonic round/deadline
and validated aligned bucket IDs, not a reporter's unauthenticated wall clock.
Clock misalignment beyond the admitted bucket tolerance makes the round incomplete.
No per-request etcd transaction, remote metric query or distributed counter is
required. Metrics and their deduplication are advisory and separate from the
permanent correctness claims/results/source inventory.

## Decision rule and limits

These are initial policy defaults, not measured performance recommendations:

| Parameter | Selected value |
| --- | --- |
| Request window / evaluation interval | 5 minutes / 1 minute |
| Collection deadline | 90 seconds after the aligned window end |
| Minimum complete closure sample | 128 original requests |
| Advantage over current owner | at least 32 requests **and** at least 25% of its count |
| Confirmation | same eligible winner in 3 successive complete evaluation rounds |
| Minimum owner tenure | 15 minutes since activation |
| Cooldown | 10 minutes after any completed or abandoned transfer attempt |

An evaluation consumes one frozen round, once. Every host in the closure's
installed admitted set S must have a complete current-window summary, or an
explicit verified complete empty summary. A recent but differently ended window
cannot be mixed with it. Reports arriving after the deadline, an omitted outside
origin or a missing participant bucket make that round ineligible. Delayed/replayed
old reports never extend freshness or confirmation. A failed/incomplete round,
tie, insufficient samples, changed winner, eligibility change or insufficient
advantage resets confirmation. Collection is asynchronous: overlapped rounds keep
their own ends/serials; wall clock corrections cannot manufacture tenure/cooldown.
All intervals use nondecreasing controller time with restart-safe persisted
activation/attempt times or a full conservative wait after lost time continuity.

Aggregate the unique counts over the whole grow-only transaction/home/handle
closure. Select the host with the most requests **among eligible installed
placement hosts**, subject to the above conditions. If the maximum is tied, keep the current owner and reset confirmation,
including a tie between two nonowners. The closure's common A/B and compatible R must remain valid for
all members. An eligible target is in every member's installed R, is admitted
normal, has verified source/baseline readiness and required platform barriers,
compatible incarnations/configuration, and can reserve the complete projection,
accepted records, sources/claims/results/handles/pins, queues and transition
reserve. Verify a distinct compatible B in R and reserve its owner-origin
retention capacity. Refuse a transfer on partial closure discovery, incompatible
placement, pending reconfiguration, missing reserve or unknown continuity.

An outside-R host W may be the hottest requester and remains write eligible;
this never promotes it into R. Report that preference is placement-constrained
and expose W's demand. A separate replica-set admission/reconfiguration (`nr3`)
is needed before W can be an owner candidate. No implicit data rebalance, replica
movement, membership change or exclusion of a normal origin is part of this rule.
Tenure/cooldown delay preference only; actual owner failure uses recovery gates.
Safety/authority changes invalidate any metric proposal and require reevaluation.

## One resumable cooperative transition per closure

Persist one attempt identity, predecessor/closure manifest, exact target A'/B',
metrics round, reserved capacity, higher allocated authority and phase. etcd
serializes this intent/allocation and retries; HomelabFS supplies the positive
close, evidence and view gates. A CAS, lease expiry or new epoch is never a
sequencer/data/cache fence. Reports and acknowledgements bind the exact attempt,
predecessor, complete closure, incarnations, terms and source/cut manifest;
replayed acknowledgements from a previous attempt cannot advance it.

1. **Reserve and gate.** Revalidate policy and capacity against installed R/S and
   closure affinity. Close new conflicting frontend admission/dirtying, retaining
   independent drain capacity. Recall writable/read tokens, drain original dirty
   requests through the old sequencer, and obtain the positive stopped-domain
   barriers in [View barriers](View-barriers.md). Drain requests cannot wait behind
   a frozen grant whose caller owns resources needed by those drains. An already
   issued request may finish its exact old-authority durable choice before its
   origin seals. Stop future grants and publication at a named frontier. A gate
   timeout merely reports unavailable/pending; it cannot cancel an issued choice.
2. **Close and survey.** Obtain all-S sealed close reports and every used A/B
   ledger, serialized after each last old choice/sync/receipt. Persist their
   nondecreasing promises and exact frontier/choice/source manifests. Include
   outside origins with no known operation; silence/placement majorities prove
   neither absence nor completeness. Verified equivalent complete durable coverage
   plus positive exclusion may replace a report exactly as in [Takeover](Takeover.md).
   Record old read/choice/sequencer exclusion and continuously retain old A RAM
   until the successor acknowledges owned transfer. Cooperative close invalidates
   old authority rights, without removing any host from successor S.
3. **Reconcile and transfer.** Preserve the entire contiguous committed logical
   projection: data/extents/holes/sizes, namespace/permissions/metadata, aliases,
   foreign homes and open-unlinked objects. Transfer the complete issued-slot
   frontier, immutable requests/claims/floors/results, unknown choices/results,
   source graph and exact original durable locations, transaction prepare/decision/
   install/COMPLETE state, predecessor dependencies, handles/generations and all
   source/backup/snapshot/offline pins. Resolve a durable unknown COMMIT using its
   immutable grant/evidence, never new pathname lookup; retain the original O and
   stable result. A closed unanswered grant needs proven absence, not timeout,
   before NO_EFFECT. No new slot can leap an unresolved old slot. Exact durable
   origin sources may remain at those origins under verified retention promises;
   transfer does not require new A' disk/apply. A'/B' explicitly accept every
   retained-memory obligation that changes holder, with protection of transfer
   evidence and releases; a sender buffer or mere receipt is not owned retention.
4. **Install.** A' verifies the exact full manifest/projection, source accessibility
   and pins, closed frontier, transferred claims/handles/results, all old-domain
   exclusion and matching higher authority. Install the same closure-wide A'/B',
   S/R, per-volume terms/source cuts and fresh frontend generation at all required
   participants. Still-admitted origins receive successor authority and reconcile
   their old immutable claims before new admission. A' can be read ready with its
   own backing at genesis; it cannot serve a speculative or incomplete overlay.
5. **Reopen.** Obtain positive successor view-generation acknowledgements before
   reopening. Route all admitted observations to A'; execute remote operations
   with O durable+A' RAM and owner-origin operations with A' durable+distinct B'
   RAM. Old A is now an ordinary read/write origin, as are outside-R origins.
   Same-ID retry attaches to its transferred claim/result. Source obligations
   remain until protected equivalent durable coverage and explicit release.
   Release old A's transferred RAM only after exact owned acceptance; retaining
   it longer is safe. Record activation and cooldown times.

Quiescing does not require every original caller to receive a reply. A detached
wait or durable-but-unselected COMMIT is carried and conservatively completed
under the exact successor manifest; unresolved choices remain gated. The finite
model explores an interrupted issued request, its durable unknown choice, then
successor result selection before new grants. Transaction graphs use their own
prepare/decision rules; handoff never converts an unknown COMMIT into ABORT or
moves one volume away from its home/anchor closure.

Before close, a canceled attempt may resume the unchanged predecessor only after
all gates and authority are positively reconciled. After any durable close or
allocated successor promise, never roll back rights in place. Resume that same
attempt or allocate a strictly later reconciled transition. A failed/missing
transfer, lost holder continuity or unknown source blocks reopening; persistent
intent alone cannot reconstruct RAM. Preserve all failed evidence/resources and
fall through to the complete durable A'/B' crash-recovery materialization gates
when cooperation/retention continuity is lost. Preference policy cannot authorize
loss recovery, VM stops, force operations or a weaker normal acknowledgement.

## Verification boundary

[PreferredOwner.tla](../../spec/tla/PreferredOwner.tla) separates exact bounded
measurement examples, report/policy decisions and a real operation-to-handoff-
to-operation execution. Frozen source/result/barrier facts are component interfaces
from AllOrigin, ViewBarrier and OriginTransactions, not another kernel, source
codec or full normal-handshake proof. The result document gives executable
profiles, mutations, reachability witnesses, receipts and all finite limits.
The downstream controller (`lz3`) must implement these states and preserve the
normal protocol's result/claim/source/handle boundaries; this prose/model does
not provide runtime integration or any normal publication authority.

## Placement wire, numbers and D9/D10 (SN14 addendum)

Status: specification, task SN14 (615), 2026-12-13. **Unimplemented**: no
counter, policy, attempt store or transfer code exists. Every choice in this
section is *decided 2026-12-13 under the owner's delegation; the owner may
override.* Byte layouts of the record and control kinds are in
[Normal format](Normal-format.md#placement-kinds-20-23-sn14-addendum); the
control-root files are defined here, like the
[transition controller record](Takeover.md#controller-record-layout).

### D9 and D10

The 2026-10-30 task reconciliation
([review](../reviews/20261030-task-reconciliation.md), rows `nr3`, `qr3`,
`sr3`) used two names that no specification defined. They are now:

- **D9, the periodic preferred-owner placement policy.** The sections
  [Original request measurement](#original-request-measurement) and
  [Decision rule and limits](#decision-rule-and-limits), the numbers and
  summary rules below, and nothing else. D9 only proposes a move. It never
  changes R or S, never admits an outside-R host into R (that is `nr3`), never
  moves replicas or data, and never acts on owner failure (that is recovery).
- **D10, preferred-owner handoff acceptance.** The proof that a D9 proposal
  completes the [five-phase transition](#one-resumable-cooperative-transition-per-closure)
  safely. At protocol level D10 is the owned acceptance (record kind 21,
  below) of A' and B', without which old A keeps its RAM and the attempt does
  not reopen. As a gate, D10 passes only when a test shows, on one closure:
  a request-driven demand shift moves A to the hottest eligible R host after
  exactly three confirming rounds; an in-flight issued request and a durable
  unknown COMMIT are carried and resolved by A' with their original O and
  result; a same-ID retry after reopen attaches to its transferred claim; old
  A releases transferred RAM only after kind-21 acceptance; a tie, an
  incomplete round and an outside-R winner each leave A unchanged (the last
  one reported); and an interrupted attempt resumes or falls through to the
  crash-recovery gates, never rolls back after close. The pre-zq3 part of the
  gate is the sim (SN17); the native part belongs to `sr3`. D10 needs only the
  thin counters below, not the `qr3` monitoring stack.

These names are local to placement. They are unrelated to D9 in
[Replication protocol](Replication-protocol.md) (the holder survey) and to
D9/D10 in `docs/design/et4-cleanup-reserves.md`; write "placement D9/D10"
where the context is ambiguous.

### Numbers

| Quantity | Value |
| --- | --- |
| Bucket ID | `floor(UTC Unix seconds / 60)` of the reporter's wall clock at the first authenticated admission; at least 1; immutable for that identity |
| Window | Five buckets `First..Last`, `Last = First + 4`; start `First*60` s, end `(Last+1)*60` s |
| Dedup horizon | An identity stays in the dedup table until its bucket is more than 7 buckets older than the current bucket (at least 420 s, which covers the 300 s window plus the 90 s deadline). A durable anchored binding keeps its charge bucket for ever, so a later retry is never a new measurement |
| Identity credit | 262,144 tracked identities per reporter launch, over all closures |
| Counter-cell credit | 16,384 `(closure, bucket, volume)` cells per reporter launch. This is the binding cap: 256 closures, 7 live buckets and 64 volumes are separate per-item maxima whose product (114,688) is never reserved |
| Participant vector | At most 64 volumes (the authority member bound); a visit repeated to one volume charges it once |
| Counter width | u32 per cell; reaching `2^32 - 1` saturates and flags the bucket |
| Domains | At most 16 frontend domain incarnations per summary |
| Bucket clock tolerance | 5 s (below) |
| Collector state | Per closure and host: the last accepted `(launch, serial, summary hash)`; per closure: the last three complete rounds |

Running out of a credit never refuses or delays a request. The request is
served and its bucket gets the matching flag, so every window containing it is
incomplete and D9 does not decide on it. A late binding (a transaction or
affinity binding that names a request already charged) updates the exact
bucket while no summary containing that bucket was published; afterwards every
later summary whose window contains that bucket flags it `LATE_BINDING`.

**Host-scoped counting.** A host counts only identities whose frontend domain
incarnation is one of its own frontend domains. An identity of another host's
domain that reaches it (a retry or forward through another origin) is never
counted there. This makes the per-host union exact without shipping identity
sets between hosts: two hosts' identities are disjoint by construction, and
the closure total of a host is the sum, over the window's buckets, of that
bucket's distinct identities (an identity is charged in its one charge bucket).
The summary therefore carries counts plus a digest of each bucket's sorted
identity set (an exact, auditable value; never a probabilistic estimate).

**Bucket clock tolerance.** The collector opens round `r` for window end `L`
when its own wall clock first reads `(L+1)*60`, and sets the deadline 90 s
later on its monotonic clock; later wall-clock corrections move neither. A
summary is accepted into round `r` only if its `Last == L`, it arrives before
the deadline, and the reporter's `Sent` time is within 5 s of the collector's
wall clock at receipt. Because a reporter's clock may run ahead, a summary
with `Last == L + 1` that arrives while round `L + 1` is not yet open but at
most 5 s before the collector's clock reaches `(L+2)*60` is held and joins
round `L + 1` when it opens. Any other summary with `Last` above the newest
open round is *future* and is rejected. A `Sent` outside the 5 s tolerance does not reject the summary as
malformed: it makes round `r` incomplete (cause `CLOCK`). The reporter's wall
clock is used only for this misalignment check and for bucket assignment, never
for freshness, tenure or cooldown.

### Verified continuous counters

A reporter's counters are tied to its daemon launch. When the launch changes,
its next summary for a closure is one of:

- **COMPLETE.** Every bucket of the window is at or after `Started`, the first
  bucket this launch counted from its start (the first whole bucket after it
  opened admission). Until then its summaries are INCOMPLETE with the
  `RESTART` flag on the earlier buckets. An empty reset never reads as low
  demand.
- **CONTINUED**, only with verified continuous counters. They are verified
  exactly when all of these hold:
  1. The predecessor launch stopped gracefully: it closed frontend admission,
     then wrote a counter checkpoint (below) and synced it and its directory.
  2. The successor reads and verifies that checkpoint (CRC, chain, cluster,
     its own node, the closure's unchanged authority hash) **before** it opens
     frontend admission, and loads its dedup table and live buckets as its
     own.
  3. The checkpoint's newest bucket is no older than the successor's current
     window start, so no bucket of the window is missing.
  4. The successor's first summary names the predecessor launch, its
     `Previous` is the SHA-256 of the predecessor's last published summary
     body (the one in the checkpoint), and its serial continues above it;
     `Started` is inherited.
  5. If the collector holds a stored entry for that host, it is exactly the
     one named by `Previous`. With no stored entry (a new or restarted
     collector), or a different one, the summary is accepted as a new chain
     base under the gap rule below, and its round is incomplete for that host.

  Requests that arrived during the stop were not admitted and are not demand.
  A crash (no checkpoint), a checkpoint failing any check, a gap longer
  than the window, or a dedup table too large for the 32 MiB file (the
  predecessor then writes no checkpoint at all) makes the successor fall back
  to COMPLETE-after-`Started`.

Counter checkpoint file, in the private control root:
`<control_dir>/placement-v1/<cluster>/counters/<node>/<incarnation>.hfsnpcc`,
written once with exclusive create, mode 0600, synced with its parent, never
rewritten. The successor deletes it once its current window holds no bucket
taken from it (five buckets after it was loaded), or at once when it fell
back. Envelope: the
[transition record envelope](Takeover.md#controller-record-layout) with magic
`HFSNPCC\0`, major 1, minor 0, total length at most 32 MiB; the 8,388,608-byte
bound of journal frames does not apply to this file, while the 64 MiB
allocation budget of the canonical codec does. Body, under the
[normal canonical field rules](Normal-format.md#canonical-field-encoding):

`CounterCheckpoint = Cluster uuid || Reporter Launch || Domains []uuid max=16
sort || Closures []ClosureCounters max=256 sort || Identities
[]CountedIdentity max=262144 sort`, with `ClosureCounters = Closure uuid ||
Authority Hash || Serial u64 min=1 || Last Hash || Started u64 min=1 || Buckets
[]PlacementBucket max=7 sort` (`Last` is the SHA-256 of the last published
summary body; `PlacementBucket` is the Normal-format type) and
`CountedIdentity = Domain uuid || Serial u64 min=1 || Closure uuid || Bucket
u64 min=1 || Volumes []uuid min=1 max=64 sort` (the participant vector, so the
successor can rebuild each bucket's digest and apply a late binding), sorted
by `(Domain, Serial)`. Every identity's domain is in `Domains` and its closure
in `Closures`. A summary body, here and below, means the complete `HFSNCTL`
frame bytes, envelope through CRC.

### Summary, collector and round

Each host in the closure's installed S sends one `PlacementSummary` (control
kind 20) per closure per minute, off the I/O path, to the **collector**: the
current sequencer A's daemon. A's summary for itself is taken in process. The
summary binds the installed authority hash (which binds cluster, registry
revision, closure manifest version and digest, S and R), the reporter launch
(the authenticated session source), its serial, the exact window, the
completeness flags and the frontend domain incarnations whose identities it
counted. The collector rejects a summary whose sender is not the host's current
launch, whose authority is not the installed one, whose serial is not above the
stored serial (for a CONTINUED summary, the stored serial of the predecessor
launch it names; a new launch otherwise starts at 1), or that is future or
malformed. A rejected or missing summary makes the round incomplete; it never
counts as zero.

**Chain gaps** (decided 2026-12-13 under the owner's delegation; the owner may
override). `Previous` detects a gap; it does not gate acceptance. If the
collector has no stored entry for the host (a fresh collector after a handoff
or a collector restart: collector state is not transferred or persisted), or
its stored hash differs from `Previous` (a summary was dropped, held or
rejected), it accepts an otherwise valid summary as the **new chain base**,
stores it, and counts that round as incomplete for that host (cause
chain-gap). The next summary chains normally, so one loss or one collector
change costs one round, and D9 resumes. Replay stays impossible because the
serial must still rise and the launch must be current. Options considered:
(1) reject until the reporter restarts — rejected, one dropped summary would
stop D9 for that host for good; (2) let the reporter restart its chain
(`Previous` absent) at each new collector session — rejected, it needs a
collector-change signal to every reporter and the same incomplete round
anyway; (3) **chosen**: collector-local rebase with one incomplete round.
Confirmation still needs three complete rounds after a rebase, which the
10-minute cooldown after a handoff already exceeds. Authentication is the transport session:
a stored summary is evidence that the collector received it, not a signature a
third node can check.

A round is complete only with exactly one accepted COMPLETE or CONTINUED
summary, all flags zero, from every host in S. The per-host closure count is
the sum of the five buckets' `Identities`. The decision then applies
[the rule above](#decision-rule-and-limits) unchanged. A round is consumed
once; its canonical record is `PlacementRound` (below), which the collector
persists only when it confirms an attempt.

### Control-root attempt record

The cooperative transition's intent lives in the old sequencer's control root
(the collector also runs the handoff controller), in the same file discipline
as the [transition controller record](Takeover.md#controller-record-layout):
`<control_dir>/placement-v1/<cluster>/attempts/<attempt>/r<ordinal20>.hfsnpla`,
exclusive create, mode 0600, single link, private parents, file and directory
synced before the step continues, contiguous ordinals from 1, no rewrite or
deletion, at most 4096 records (cap: `NEEDS_OPERATOR(step-log-full)`), and
holds deduplicated per (`Hold`, `Reason`) per phase exactly as there. The
envelope is that record's with magic `HFSNPLA\0`, major 1, minor 0, at most
1 MiB. Body:

`PlacementRecord = Cluster uuid || Closure uuid || Attempt uuid || Ordinal u64
min=1 || Previous *Hash || Controller Launch || Type u8 enum=1:8 || Phase u8
max=5 || Hold u8 max=3 || Reason string max=128 || Header *PlacementHeader ||
Evidence []Hash max=8192 sort`.

- `Ordinal`, `Previous`, `Hold` and `Reason` follow the transition record
  rules (`Previous` absent exactly at ordinal 1; HOLD has `Hold` 1–3 and a
  printable-ASCII reason; every other type has `Hold` 0 and no reason).
- `Type`: ATTEMPT=1, INTENT=2, COMPLETE=3, HOLD=4, RESUME=5, CANCELED=6,
  SUPERSEDED=7, FINISHED=8. Ordinal 1 is the only ATTEMPT and the only record
  with `Header`. `Phase` is 0 for ATTEMPT, CANCELED, SUPERSEDED and FINISHED,
  and 1–5 (reserve and gate, close and survey, reconcile and transfer,
  install, reopen) otherwise. A phase writes at most its INTENT, one HOLD per
  distinct (`Hold`, `Reason`), one RESUME and its COMPLETE; phases complete in
  order.
- CANCELED is allowed only before phase 2's INTENT (before any durable close),
  after the gates and authority were positively reconciled; it resumes the
  unchanged predecessor. After phase 2's INTENT the only endings are FINISHED
  (after phase 5's COMPLETE) and SUPERSEDED (a strictly later reconciled
  transition, including the crash-recovery fall-through). CANCELED, FINISHED
  and SUPERSEDED all start the 10-minute cooldown at the controller time they
  record (an abandoned attempt is still an attempt).
- `Evidence` lists the SHA-256 of the exact bytes the record relies on. The
  ATTEMPT record's `Evidence` is empty: its header's rounds already name every
  consumed summary body, which is kept like other evidence. For phase 1 the gate barrier
  acknowledgements; for phase 2 the close reports and ledgers; for phase 3
  the proposed kind-20 payload and the transfer image digest; for phase 4 the
  kind-20 and kind-21 frames at A' and B' and the successor authority object;
  for phase 5 the view-generation acknowledgements. Each named body is kept
  as `attempts/<attempt>/evidence/<hex>.bin`, written and synced before the
  record that names it. For SUPERSEDED, `Evidence` holds exactly one hash:
  the SHA-256 of the superseding attempt's ordinal-1 record (in a placement
  or a transition attempt log).

`PlacementHeader = Rounds []PlacementRound min=3 max=3 sort || Predecessor
Hash || Members []uuid min=1 max=32 sort || Source, Partner, Target,
TargetPartner Launch || Reservation Hash || ReservationRevision u64 min=1 ||
Epoch, Term u64 min=1 || ReserveBytes, ReserveRecords, PartnerBytes u64`.

- `Predecessor` is the installed authority hash; `Members` the closure's
  volumes (32 is the closure reservation bound of
  [Coordination](Coordination.md); a closure of 33–64 volumes, which an
  authority and a summary can describe, cannot start a placement attempt).
  The 8192-item `Evidence` bound covers phase 2's largest case (one close
  report per host of S, at most 4096, plus the used ledgers). `Source`/`Partner` are the installed A/B,
  `Target`/`TargetPartner` the exact A'/B'. `Target.Node` is the rounds'
  winner and differs from `Source.Node`; `Target.Node != TargetPartner.Node`.
- `Reservation` is the SHA-256 of the exact etcd attempt value and
  `ReservationRevision` its revision; `Epoch`/`Term` are the allocated common
  counters (the higher authority). `ReserveBytes`/`ReserveRecords` are the
  capacity reserved at A' and `PartnerBytes` B's owner-origin retention
  reserve.

`PlacementRound = Round u64 min=1 || Last u64 min=5 || Summaries []Hash min=3
max=4096 sort || Counts []HostCount min=3 max=4096 sort || Winner uuid`, with
`HostCount = Node uuid || Requests u64` sorted by node. `Summaries` holds the
SHA-256 of each consumed summary body, one per host in S; `Counts` has one
entry per host in S. The three rounds have consecutive `Round` values and
consecutive `Last` values, the same `Winner`, and each satisfies the decision
rule for it. The record proves what the collector decided, not that the
summaries were true.

### Transfer messages

Phase 3 moves the frozen state with three pieces, all bound to the attempt:

- **Transfer image (projection, results, pins, in-flight slots).** An
  `HFSNOBJ` kind-2 object in the exact
  [E6 layout](Checkpoints.md#e6-closure-checkpoint-field-layout), captured by
  old A at the close cut K from its committed projection, with its baseline
  artifact chunks. E6 already carries the complete logical state at K
  (`Baseline`, `Catalog`, `Payload`, `Ledgers` with claims, IDs, homes and
  handles), the stable results of selected slots (`Slots[].Result`), the
  in-flight frontier (`IssuedThrough`, `Unresolved`, `Results` with PENDING or
  INDETERMINATE), the dependency `Graph`, source cuts and `Pins` (E4
  categories, including SNAPSHOT, BACKUP and offline REPLICA/CATCHUP pins).
  Its capture is a distinct path from E6's durable *Capture* (which reads
  only synced prefixes): it materializes A's committed RAM overlay at K. For
  that reason it is **never published**: it is
  never a closure checkpoint predecessor, a `SourceRelease` or `ReplicaPolicy`
  basis, or retention evidence. Its `Predecessor` is the closure's latest
  published checkpoint, and its `Promise` is the latest `TransitionPromise`
  ref of the predecessor authority's lineage (the RC22 input), never this
  attempt's promise, which kind 20 carries in `Promise`. `Decisions` must be empty: a closure with transaction
  state is refused until `8w3` defines its transfer.
- **Placement manifest (claims, unknown choices, holders, obligations).**
  Record kind 20, the exact items E6 does not carry: one claim per unresolved
  grant (operation, original O launch, grant, known durable choice), the exact
  durable source holders, and every retained-memory obligation that changes
  holder. Old A proposes the payload; A' and B' each verify it and append it
  as their own frame (byte-equal payloads), as kind 18 is written at A and B.
- **Exact frames.** Grants, choices, acceptances and source frames named by
  the image or manifest are fetched byte-exact from their holders by the
  ordinary delivery path; transfer chunks never carry or re-create them.

Control kinds 21 `TransferRequest` and 22 `TransferChunk` move the proposed
manifest, the image object, its chunk table and its chunks in 4 MiB pieces,
like E5 staging. Old A serves them only to the `Target` and `TargetPartner`
launches of its durable ATTEMPT header, and only between its phase-3 INTENT
and the attempt's end. (The etcd attempt value names no target today; until
SN17 adds `Target`/`TargetPartner` to it, A' and B' cannot check the attempt
independently, and this control-root check at old A is the only
authorization.) Once A' and B' have
verified everything they own, each appends kind 21 `PlacementAcceptance`
listing exactly the obligations it now holds; that is the owned acceptance
of phase 3/5. Old A releases a transferred obligation only after the kind-21
frame naming it is durable at its new holder: old A fetches that kind-21
frame's exact bytes, verifies it against the manifest, and requires its ref's
sequence to be at or below the holder's `Durable` `Through` for that stream.
It may keep the obligation longer.

### Verification boundary of this addendum

Encoding never proves that a count is true, that a stop was graceful, that a
round was complete, or that a transfer was received: those are SN15 (counters,
summaries, policy), SN16 (export/import and protected transfer) and SN17
(controller and sim) obligations. **TLA delta: none.** The numbers, byte
layouts, host-scoped counting, clock tolerance and counter continuity refine
inputs the model already treats abstractly or leaves outside its scope
([results](../../spec/tla/PreferredOwner-results.md): authentication,
restart-safe serials, bounded identity storage and late binding at :18-21;
clock skew, report bytes, reporter restarts and metric storage at :32-34). Late
transaction binding and closure joins or splits during an attempt stay
unmodelled (:20, :67).

Open for the owner or later tasks:

- The etcd attempt value has no placement trigger and no target A'/B' yet;
  SN17 must add both to [Coordination](Coordination.md) (this task does not
  touch it) or justify reusing the RC02 reserve unchanged.
- Control kinds 20–22 reuse SN14's record numbers in the separate `HFSNCTL`
  space, which X01 did not reserve; X01's owner may want a control-kind
  registry.
- The 5 s tolerance and the credits are initial defaults, not measured.

### Sequencer view export and import (SN16 addendum)

Status: Go only, task SN16 (815), 2026-12-13, pre-zq3. This supersedes the
SN14 note that no transfer code exists, for the pieces below only; counters,
policy, attempt store, controller and the kind-20/21 codecs are still absent.
Each choice here is *decided 2026-12-13 under the owner's delegation; the
owner may override.*

- `sequencer.Machine.ExportTransfer` returns old A's RAM view at K: the
  visible cut, `IssuedThrough`, the claim table (one `PlacementClaim`-shaped
  entry per issued grant above K, `Choice` set only after A selected it), a
  result table and the durable origin coverage behind K (the manifest's
  `Holders`). It freezes nothing: it refuses `BUSY` while a request or
  barrier is queued or not yet issued, so the SN17 close must stop admission
  first. A closure with no selected slot has no K and is refused
  (`UNSUPPORTED`): kind 20 requires `Cut`.
- **Result table.** It holds only a slot at K whose stable result old A has
  but whose PUBLISHED it has not delivered; older results travel in the
  image's `Slots[].Result`. A' cannot detect an omitted result-table entry
  from the image (every selected slot has a result there), so its
  completeness rests on old A's export, like the manifest's other
  old-A-proposed fields.
- `ImportTransfer` at A' applies the kind-20 frontier rules and the
  `VerifyPlacementManifest` image rules (projection digest, an injected and
  required E6 verifier,
  `Cut`, `IssuedThrough`, no `Decisions`, claims equal to `Unresolved`), the
  successor rules, and reads every claimed grant, known choice and
  result-table frame from A''s retained bytes. A missing frame is refused
  `UNAVAILABLE`, never read as absence. A' must be fresh. Resolving a
  transferred claim under the successor authority, and refusing a fresh
  `Submit` of a transferred operation ID, belong to SN17.
- `memory.PlacementVerifier` is the protected-transfer verifier of
  `Recipient.Transfer`. It releases old A's obligation only when each of M's
  acceptances for the grant is a manifest obligation from M to the target,
  and the evidence is the target's exact kind-21 frame: created by the
  target in its manifest role, bound to the attempt and manifest, listing
  exactly the obligations owed to it, and at or below the target's `Durable`
  frontier. Without a kind-21 codec, an injected `AcceptanceSource` decodes
  the frame and reports that frontier; the verifier checks the frame hash
  against the evidence bytes.

### Handoff controller and sim (SN17 addendum)

Status: Go and sim only, task SN17 (915), 2026-12-13, pre-zq3. This
supersedes the SN14 and SN16 notes that no attempt store or controller
exists, for the pieces below only; the kind-20/21 codecs, the transfer
chunks and all runtime wiring are still absent. Each choice here is
*decided 2026-12-13 under the owner's delegation; the owner may override.*

- `internal/placement/handoff` is the five-phase controller in the
  `recovery/transition` pattern: the `HFSNPLA` attempt log above (record,
  header and round codec, exclusive-create files, hash chain, fail-closed
  load), an INTENT synced before each phase's effect, the identical
  `(attempt, phase)` request on every resend, COMPLETE only from stored and
  verified evidence, and re-verification of every completed phase after a
  restart (a body that is missing or no longer verifies is QUARANTINED in
  memory; no HOLD is written for a completed phase). The log rules of
  "Control-root attempt record" are enforced at load and before each append.
  The body carries `Closure` after `Cluster` exactly as specified: a log is
  created for one `(attempt, closure)` and every record carries both; load
  takes the expected closure and fails closed on any record naming another
  cluster, closure or attempt (review round 1 of 915).
- **Some holds are re-derived, not replayed.** As in `recovery/transition`,
  the QUARANTINED state of a completed phase whose evidence no longer
  verifies, and the NEEDS_OPERATOR(step-log-full) state of a full log, live
  in memory only; after a restart the controller reaches them again from the
  evidence or the record count. HOLD records an action caused (any `Hold`,
  including `crash-recovery:<cause>`) are on disk and replayed.
  There are 20 controller failpoints (`<phase>.{before-intent,
  after-intent,after-effect,after-complete}`).
- **Evidence.** A phase action returns the exact bodies; the controller
  writes each as `evidence/<hex>.bin` (synced) before the COMPLETE that names
  it, and passes the distinct bodies to `Verify` in SHA-256 order both on
  the first verification and on every re-verification.
- **Reservation (the SN14 open question).** The handoff reuses the RC02/RC10
  closure reservation unchanged, with trigger `SEQUENCER`
  (`handoff.ReserveTrigger`): reserve serializes the whole closure against
  its exact predecessor grant revisions and allocates the higher epoch and
  term; activate writes the successor grant (owner A') and the
  activations. `ReserveClosure` and `ActivateClosure` read before writing
  and resolve a lost reply by reading again. The reservation is taken before
  the ATTEMPT record, whose header binds the SHA-256 of the exact etcd value
  (its JSON encoding) and its revision; a crash between the two leaves only a
  reservation, nothing was gated, and the next attempt names it in
  `Supersedes`. Adding a placement trigger and `Target`/`TargetPartner` to
  the etcd value is left to a task that owns `internal/coord`; until then the
  old-A control-root check stays the only transfer authorization.
- **Close.** Phase 2 uses the RC08 close machine with `handoff.NoFence`, a
  verifier that refuses every attestation: only cooperative CLOSED(P)
  replies close the old domains, so a handoff stops no VM and revokes no
  healthy origin. `CooperativeClose` refuses an incomplete or fenced set. A
  mounted view domain cannot close cooperatively before G-08, so a closure
  with a mounted cache cannot hand off yet.
- **Lost transfer.** An action answers `Lost` (a failed or missing transfer,
  lost holder continuity, an unknown source) from phase 2 on. The controller
  writes one HOLD with `Hold` WAITING and reason `crash-recovery:<cause>`,
  never retries the phase, never runs a later phase, refuses CANCELED, and
  `ReopenAllowed` answers `ErrFallThrough`. Only `Supersede` with the
  crash-recovery transition's ordinal-1 record hash ends it. `Lost` in
  phase 1 is an action defect: nothing was closed, so the attempt cancels.
- **Cooldown.** The record body has no time field. The controller time of
  the CANCELED, SUPERSEDED or FINISHED record is kept by the caller as the
  policy's `AttemptEnded`; persisting it restart-safely is part of wiring.
- **Sim** (`internal/replication/simtest/trace_handoff_test.go`): A -> C
  with W = D (outside R) writing in every phase. The SN15 policy proposes C
  over three rounds and reports W as placement-constrained; the real coord
  reservation and activation, the real close machine and old A's real
  `ExportTransfer` (which refuses BUSY until admission is gated) run under
  the controller. W's durable but unselected COMMIT is carried as the single
  claim and resolved by A' with its original O and result before the gated
  calls; old A then writes as an ordinary origin, and a same-ID retry attaches
  to the transferred result. `CheckConcurrentHistory` passes on 8 seeds
  without a crash, at every controller failpoint × 8 seeds (one restart,
  one reservation, one activation, one reopening, no broker stop, an
  unchanged registry), and for an interrupted transfer that loses old A's
  RAM (never reopens, across a restart). The oracle refutes the
  stale-frontier and interrupted-reopen histories (PreferredOwner
  `NegativeFrontier` and `NegativeContinuity`). Glue: the gate is harness
  admission, A''s import and the kind-21 acceptances are recorded digests,
  and A' serves through the harness view, as in the fence sims.
