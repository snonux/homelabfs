# Normal replication, commitment and visibility, part 1 of 5: Roles, sessions, grants, commit and the R01 schemas

> **What:** part 1 of 5 of
> [Normal replication, commitment and visibility](../Replication-protocol.md),
> lines 25-447 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for roles and installed authority, sessions and
> reconnect, identities and coverage, serial grants, the commit and
> publication handshake and the R01 message schema addendum. **Sections:**
> Roles and installed authority; Session establishment and reconnect;
> Identities, journals and complete coverage; Serial grants and conflict
> resolution; Commit and publication handshake. This summary is not normative;
> the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Roles and installed authority

For a dependency closure, A is the preferred owner and sole sequencer, B is its
configured distinct owner-origin memory partner, and R is the configured replica
placement. S is the **complete admitted normal-node set** in the installed
cluster authority. Every node O in S may originate a request for every volume,
including O outside R. There is no owner-only or single-writable-client admission
rule. Filesystem credentials, current authority and capacity still apply.

An origin accepts the frontend request, owns its immutable request/payload and
durably commits its own origin journal. A orders/validates that request and holds
the complete committed logical view in RAM. Coordinating with A does not replace
O's durable commit with an owner-local durable commit. For O != A, the required
hosts are O durable + A retained RAM; B is **not** an extra synchronous dependency.
For O = A, they are A durable + B retained RAM. Self-counting is forbidden.
Assigned replicas receive persistent asynchronous delivery obligations in either
case; an outside origin does not silently become a replica or preferred owner.

Installed authority identifies cluster and recovery generation, immutable registry
revision and S, closure/affinity manifest and per-member configurations/epochs,
sequencer node/incarnation, B node/incarnation and the positive-fence lineage.
Membership/closure changes are gated control-plane transitions. S cannot shrink
or forget an old origin's history because a node is offline. Admission of a new
node extends S through that transition before it originates; it needs no volume
replica placement. No etcd read/transaction occurs on normal I/O. Existing etcd
allocation only authorizes starting a transition, never serving or grants.

All participants check this authority at grant, local durable choice, acceptance,
selection and completion. Higher epochs on sockets are not authority. A known
loss of authority, revoked session or lost retention continuity closes the
appropriate gates. No timeout establishes fencing; there is no automatic local-
only fallback. [Emergency](../Emergency.md) is a separately authorized exception.

## Session establishment and reconnect

Authenticate observed transport identity and exact cluster/registry revision,
then bind both live daemon incarnations, session/connection IDs, closure authority,
source streams, permitted message roles and negotiated successor format. A new
connection never imports readiness from its predecessor. Exchange exact selected
cut/source manifests, origin durable fragments, unresolved grants and the memory
recipient's retained acceptance ledger; missing dependencies/credits gate READY.
Historical frames keep original creator identities while the authenticated
forwarder is separately authorized. Unsupported versions or conflicting bytes
stop before append, acceptance or serving.

An origin-only restart under a continuously valid A can be readmitted after
positive exclusion of its old lifetime/cache rights, full reconciliation of its
issued grants/choices/source obligations with A's complete ledger, and explicit
installation of its new expected incarnation. It cannot clear an uncertain slot
or substitute a shorter disk. This need not move preferred ownership. Changing
A's incarnation, installing a replacement B incarnation, or a new closure
authority uses the complete transition requirements below. B can remain unavailable
under its old binding while eligible remote O+A operations continue; they cannot
use it for new owner-origin completions. Pure reconnect still proves exact
retained continuity.

## Identities, journals and complete coverage

Keep these identities distinct:

| Identity | Meaning |
|---|---|
| Origin stream | `(cluster, volume, generation, configuration, epoch, origin node, origin journal incarnation)` plus contiguous local sequence; structural frames consume local positions. |
| Operation | Stable origin operation UUID and exact internal claim/intent; explicit application requests keep their immutable principal/anchor/session/request-number identity. |
| Ordered slot | `(closure authority, sequencer incarnation, serial)` with exact predecessor selected-slot certificate and affected per-volume cuts. Serial numbers do not wrap or imply origin-journal offsets. |
| Grant | Exact slot, operation/anchored claim, origin identity, canonical intent, credential snapshot, validated redo/result, predecessor, dependency graph and designated memory recipient. |
| Reference | Complete original stream identity, local position and exact frame hash. Historical forwarding preserves creator bytes; transport correlation is not an operation ID. |

One origin journal may contain fragments for several selected slots; different
origins may both use local sequence 1. Neither local sequence nor highest numeric
slot alone proves committed history. A selected-history manifest maps every slot
to its exact origin fragments, decisions/results and transitive dependencies.
The source vector records actual durable coverage by stream and node, separately
from RAM retention. It includes claims, anchors, authority/grants, payload redo,
object homes, allocation/tombstone/handle ledgers and transaction graphs.

O must durably hold its **complete new operation fragment**: exact grant,
immutable redo and payload bytes, credential/claim binding, durable choice,
acceptance evidence available at that phase and stable result. Its own stream
prefix through that fragment must be durably contiguous. It need not copy the
entire volume's older payloads or become a full replica before writing. Earlier
selected dependencies must instead have explicit pinned durable source coverage
in the manifest. Thus the complete durable history may be distributed across
several origins; no one origin's disk is assumed to contain it all.

Before any new grant, A must possess a verified baseline plus the complete
ordered committed logical suffix and all still-required candidate/dependency
bytes in owned RAM or verified readable durable storage. The designated memory
recipient must retain the granted candidate's complete replay graph and required
selected prefix/baseline coverage before acceptance. Hashes, remote fetch promises
or an incomplete dependency list are not retained data. Origin sync plus RAM
receipt never authorizes deleting any earlier durable source.

Track separate per-stream received R and durable D, exact candidate acceptances,
selected contiguous slot cut K, visible cut V, backing-installed P and backing-
durable/checkpoint coverage. `V <= K`; P is selected-only and cannot jump a hole.
D is not K, a local source position is not K, and RAM projection is not a durable
checkpoint. Report full identities/source vectors rather than scalar maxima.

## Serial grants and conflict resolution

Start with **one outstanding mutating grant per dependency closure**, including
ordinary operations and the closure's transaction coordinator. This deliberately
trades throughput and head-of-line availability for a small, explicit protocol.
Requests from different origins queue fairly with bounded credits; independent
closures may progress concurrently. No range grants or speculative concurrent
redo are part of this contract. Read-only observations of the old visible cut
may continue until their publication gates close.

Before granting, A resolves the original immutable claim at its anchor, then
resolves paths/object homes against one committed logical cut. It validates the
original numeric UID/GID/supplementary groups, mode/umask, traversal and required
permissions there. For an ordinary operation it selects exact revisions, stable object allocations,
append offset, timestamps, short-write byte range and terminal result once;
transaction phases fix their exact prepare/decision/result under this same gate.
Origin-selected allocations use never-reused identities and the closure's
retained allocation ledger. A validates exact redo against the original intent;
O independently checks the grant's authority, own request and payload bytes.
Neither a frontend path resolution nor an origin's stale backing tree authorizes
redo. Replay never re-resolves names, rechecks permissions against a different
cut, resamples time or allocates again.

A installs the exact grant reservation in its owned ledger before sending it.
No successor grant is issued until that slot is selected COMMIT or explicitly
resolved NO_EFFECT, its required result is protected and its publication gates
complete. Consequently two appends get distinct successive offsets; two creates
of one name resolve against the first result; chmod before write changes the
write's authorization; overlapping writes/truncate/rename follow one order.
A denied unclaimed request has no grant/effects. Once a claim is reserved its
rejection/result must use the same protected identity machinery.

An ordinary grant has no time expiry that frees its slot. O may durably choose
exactly one of COMMIT or DECLINE for that grant. Transaction outcome choices
remain the explicit two-phase COMMIT/ABORT rules below. DECLINE records an irrevocable no-COMMIT
promise, including when revocation arrives before a delayed grant. A may resolve
NO_EFFECT only from that exact durable DECLINE and retained matching evidence.
For NO_EFFECT, M retains the exact durable DECLINE, A selects an explicit
no-effect certificate/result, O syncs it, M retains it and A acknowledges its
publication before reply/next grant. The same claim/result/authority checks
apply; the logical view is unchanged but the resolved slot advances order.
A deadline, disconnect, missing record, cancelled wait or absent result does not
close a slot. An unreachable origin can block this closure until reconciliation;
normal operation never skips its hole. Process restart cannot erase the choice.

## Commit and publication handshake

The ordinary-operation exchange below uses authenticated current-incarnation
sessions and exact graph hashes. Local fragment sync and candidate transfer can overlap;
selection cannot precede the indicated durable and retention gates.

1. **GRANTED / STAGED.** O durably records the grant, claim binding and complete
   immutable redo. Initial append/sync and transfer of those exact bytes to the
   memory recipient M (`A` for remote origin, `B` for owner-origin) may overlap.
   M verifies authority,
   predecessor/slot reservation, intent/redo and full dependencies, reserves
   retention credits and copies/owns all bytes. It returns PREPARED_ACCEPT for
   this one candidate and grant. Staging and this receipt expose no effects.
   For O=A, B additionally verifies A's grant against the installed sequencer.
2. **ORIGIN_COMMIT.** After matching PREPARED_ACCEPT, O appends and syncs an
   irrevocable COMMIT containing that exact grant/redo and acceptance identity.
   COMMIT excludes DECLINE for this slot. Sync error/timeout is uncertain, even
   if no receipt reached the caller. O sends the complete commit fragment and
   authenticated durable-coverage assertion; a socket send is not that assertion.
3. **SELECTED.** M validates and retains COMMIT plus its durable-origin assertion
   and returns COMMIT_ACCEPT. For remote O, A can then select the slot. For O=A,
   A must receive B's exact COMMIT_ACCEPT before selecting. The chosen predicate
   is `valid grant + O durable COMMIT/fragment + M retained COMMIT_ACCEPT` with
   O and M distinct. A installs an immutable selected-slot certificate linking
   this evidence and its predecessor. No receipt of redo alone satisfies it.
   COMMIT is never changed to ABORT after selection. Selection is separate from
   visibility; no workload read sees an unselected candidate.
4. **RESULT_PROTECTED.** A sends the selected certificate and previously fixed
   result to O. O appends/syncs the certificate/result, retaining the original
   COMMIT and claim association, then transfers that result fragment to M.
   M owns/retains it and acknowledges RESULT_ACCEPT. A obtains that evidence
   (directly when M=A, from B when O=A). Missing result does not disprove COMMIT;
   reconstruct it from the immutable grant/selected evidence under recovery.
5. **VISIBLE.** A advances K through the slot, publishes its complete committed
   logical state as one generation, and completes the read/cache barriers below.
   Namespace/metadata/permissions and data change together. Backing persistence
   and apply on A may lag. A sends PUBLISHED with the exact cut/generation and
   result identity only after all publication conditions hold.
6. **REPLIED.** O verifies PUBLISHED, its durable result, matching retained result
   evidence and unchanged installed authority/session eligibility, then replies
   with that stable result. Lost reply changes nothing. A opens the next grant
   only after publication; a failed result/cache gate retains the chosen slot
   and gates progress, never converts it to no effects.

These are extra control phases, not a single-round-trip latency promise. M's
acceptance ledger is initially RAM and persists asynchronously. Retention ends
only at verified equivalent durable coverage or a protected explicit transfer;
client reply, disconnect, timeout and sender-buffer reuse cannot release it.
A/M voluntarily draining must persist or hand off every such obligation first.

**Receipt timing is not perfect crash knowledge.** An authenticated acceptance
proves owned retention when emitted in the named incarnation. A delayed receipt
can arrive after an unobserved crash destroyed RAM, even over an apparently live
session. Check known discontinuities and reject receipts once a restart/revocation
is known, but do not assume instantaneous detection or prove current physical RAM
existence from an ACK. An old PUBLISHED reply may likewise arrive after A crashes;
it certifies the earlier publication, not a new serving lifetime. A restarted
node stays gated until recovery. If O's durable source is then also lost before
a durable replacement exists, this is the explicitly accepted durability gap,
including the delayed-receipt schedule; no finite RPO or loss-free proof follows.

### Message schema addendum (R01, gaps G-01 and G-13)

Status: spec addendum, task `ny4`/R01, 2026-12-12. The codec and carriage
representation exist since task `oy4`/R02 (2026-12-12). The off-by-default
wiring now carries them ([Daemon wiring (R11)](02-reads-and-daemon-wiring.md#daemon-wiring-r11-first-slice):
role state x25, carrier y25, live sockets task 135), and the off-by-default
`replication-serve` command constructs it ([Daemon serve path
(R11)](02-reads-and-daemon-wiring.md#daemon-serve-path-r11), task 435). Byte schemas are in
[Normal-format control bodies](../Normal-format.md#control-bodies-r01-addendum);
carriage and classes are in [Transport](../Transport.md#normal-control-carriage-r01-addendum).
v1, E2 and normal3 record goldens and the 13 closed `HFSNREC` 3.0 kinds stay
unchanged.

**Decision 1: messages that are not journal records become transport-only control
bodies.** Decided 2026-12-12 under the owner's delegation; the owner may override.
The options were:

- *New closed kinds (normal 3.1).* One codec, and the creator prefix and
  `NormalRef` hashing come free. But every `HFSNREC` record carries an origin
  stream position, and that position must be contiguous and is consumed by
  storage. A read request, a READY or a PUBLISHED that takes a journal position
  either forces a sync on the read path or leaves a hole in the stream. A minor
  bump also makes every 3.0 reader reject the new bytes, and it widens the
  `NormalRef.Kind` enum that existing refs already encode.
- *Transport-only control bodies (chosen).* A separate `HFSNCTL` 3.0 envelope
  with its own closed kind set, following the `HFSNOBJ` authority precedent. It
  has no creator prefix and no stream position, and it is never stored as
  journal history or named by a `NormalRef`. It is carried on the normal
  transport under one new tag that a capability feature bit gates.
- *Overload existing transport tags* (READY, STATUS, ACCEPT_REQUEST). Rejected:
  their 1.0 bodies and roles would get a second meaning, and the typed-frame
  seam would lose its one body kind per tag.

The rule that splits the two is evidence. Anything recovery, retention or
selection must later verify by exact bytes stays an existing `HFSNREC` kind:
grants, choices, fragments, acceptances, selections and results. Anything that
is only a request, a reply or a session fact becomes a control body. A control
body is never evidence for selection, recovery or retention release, and losing
one changes no durable state. This follows the multiwriter review: keep the
literal goldens and strict unsupported-version behaviour, and do not cast an
existing ref or silently extend a closed 3.0 kind (`Normal-format.md`, sources
section).

**Decision 2 (G-13): A creates and installs the grant before sending it, and
makes it durable asynchronously.** Decided 2026-12-12 under the owner's
delegation; the owner may override.

**Overridden 2026-12-26 (owner, by the standing rule to take the safest
default): option (a) stands.** A grant and its certificate are durable in A's
stream before they are sent, as `sequencer.StreamAllocator` does it. The
reason is H1 of the review of
[Transactions, part 10](../Transactions/10-one-order-mixed-chain.md): a
successor decides a slot whose origin's disk is gone by A's certificate, which
is sound only if A's journal has every grant and certificate that led to an
answer. What follows about (b) is kept as the record of the earlier decision
and is not the rule. The options were:

- *(a) A appends and syncs the grant frame in its own stream before sending it.*
  A's disk then holds a durable issued-grant frontier. But this adds an A fsync
  to every remote write and makes A's disk a synchronous dependency of remote
  writes. The contract says the required hosts for O != A are "O durable + A
  retained RAM", and that A serves before its own disk persistence
  (Architecture; multiwriter review).
- *(b) Chosen.* A assigns the next position in its own origin stream for the
  volume history and builds the exact `NormalGrant` frame, which fixes the bytes
  and the `NormalRef` hash. It installs that frame in its owned RAM ledger
  ("A installs the exact grant reservation in its owned ledger before sending
  it", [Serial grants](#serial-grants-and-conflict-resolution)), then sends it. The frame goes on a FIFO append queue to A's
  `OriginSource`. Its sync is **not** a precondition for sending, staging,
  selecting, publishing or replying.
- *(c) RAM-only grant with no stream position.* Rejected: the grant's creator
  is A in A's origin stream (`Normal-format.md`, order section), and every
  `NormalRef` needs a stream position and a hash of frame bytes.

Under (b) the grant becomes durable at these points:

1. **First durable copy.** O's `OriginFragment` holds the complete original
   grant bytes and is synced at GRANTED/STAGED. That fragment is the grant's
   critical-path durable copy. M retains the bytes in RAM.
2. **A's stream.** A's grant frame is durable once A's prefix sync covers it.
   It must be durable before:
   - any later A frame is synced (this is the existing contiguous-prefix rule,
     so an owner-origin COMMIT on A also syncs every earlier grant);
   - A seals a close report or voluntarily drains or hands off (a sealed ledger
     must cover A's whole issued frontier);
   - A releases a retention obligation whose only durable coverage was the
     grant frame itself.
3. **Append failure.** A failed grant append poisons A's writer and gates new
   grants for the closure. Grants already sent stay valid and keep their slots.

A lost, unsynced grant frame means only this:

- A's durable stream tail is never an issued-grant frontier and never proves a
  grant absent. The frontier comes from A's ledger while A's lifetime is
  continuously retained, or else from the complete survey of S or its verified
  equivalents (recovery section, step 2).
- The grant's exact bytes stay recoverable from any O fragment or M copy as
  historical creator bytes. R13 and R19 decide where recovery keeps them. No
  later lifetime may write different bytes at a lost position. G-04 (R17/R18)
  decides whether the old A journal incarnation is continued or closed.
- A grant whose bytes reached no durable fragment and no retained copy can
  carry no durable choice, because a choice names a staged fragment. It still
  resolves NO_EFFECT only through the complete survey, never because the bytes
  are missing.

This matches the dz3 model: `Grant(i)` writes no A disk state, `Stage(i)` writes
O's disk first, and activation needs `CompleteSurvey`. Inside it, `Covered(n)`
lets a missing report be covered by `frontier` plus exclusion and equivalent
sources; `frontier` is not an alternative to the survey.

**Handshake phases mapped to named messages.** "DATA" and "ACCEPTED" mean the
existing normal typed-frame seam with an `HFSNREC` body. Names in capitals
without a record name are the new control bodies. M = A when O != A, and M = B
when O = A.

| Phase (above) | Message, sender → receiver | Body | dz3 action |
|---|---|---|---|
| Submission | REQUEST O → A; A answers REQUEST_REPLY when it does not grant at once. QUEUED may later be followed by grant DATA; BUSY, DENIED, BOUND, ID_CONFLICT, RETIRED_ID and UNSUPPORTED are final for that submission | control | precondition of `Grant` |
| Grant | DATA A → O: A's `NormalGrant` frame. For O = A, DATA A → B with the same frame | kind 3 | `Grant` |
| 1 GRANTED/STAGED | O syncs its `OriginFragment`. DATA O → M: fragment frame (and for O = A, the grant bytes and dependencies). DURABLE O → M once synced | kind 11, control | `Stage` |
| 1 PREPARED_ACCEPT | ACCEPTED M → O: `MemoryAcceptance` phase PREPARED | kind 5 | `Retain(i,1)`, `Emit`, `Deliver` |
| 2 ORIGIN_COMMIT | DATA O → M: `OriginChoice` COMMIT frame. DURABLE O → M through that frame (the authenticated durable-coverage assertion) | kind 4, control | `Commit` |
| 3 COMMIT_ACCEPT | ACCEPTED M → O: phase CHOICE (for O = A, B → A) | kind 5 | `Retain(i,2)`, `Deliver` |
| 3 SELECTED | A installs `SlotSelection` in its stream. DATA A → O: the certificate frame | kind 6 | `Select` |
| 4 RESULT_PROTECTED | O syncs `NormalResult`. DATA O → M: result frame. DURABLE O → M | kind 7, control | `Result` |
| 4 RESULT_ACCEPT | ACCEPTED M → O: phase RESULT (for O = A, B → A) | kind 5 | `Retain(i,3)`, `Deliver` |
| 5 VISIBLE | PUBLISHED A → O, after every publication condition holds | control | `ViewBarrier`, `Publish` |
| 6 REPLIED | No peer message. O's frontend reply after it has verified PUBLISHED, its durable result and the RESULT_ACCEPT evidence | n/a | `Reply` |

The NO_EFFECT path uses the same rows with an `OriginChoice` DECLINE in row
ORIGIN_COMMIT, a `SlotSelection` NO_EFFECT, and the grant's no-effect result.

**Cancellation** ("Cancellation can request the mutually exclusive durable
DECLINE only before O has chosen COMMIT",
[Claims](03-claims-recovery-async-obligations.md#claims-unknown-results-and-transaction-composition)). CANCEL O → A withdraws a request. Only the
original origin sends it: a retry or interrupt through another origin only
detaches waiting ("interruption/cancel/client death detaches response waiting
only", same section). A answers CANCEL_REPLY with one state:

- WITHDRAWN: the request was queued but never granted. A removes it; no
  reservation or claim was ever installed. This is scoped to that queued
  submission and needs no permanent per-operation tombstone at A: an
  unreserved claim gets no RETIRED_ID floor. O records the operation as
  cancelled in its own state, never resubmits it, and DECLINEs any grant that
  still arrives for it. (Decided 2026-12-12 under the owner's delegation; the
  owner may override.)
- GRANTED: a grant ref follows.
- UNKNOWN: A holds neither a queued request nor a grant for that operation.

REQUEST, CANCEL, their replies and grant DATA share one ordered live connection
per direction. So a grant that A sent before CANCEL_REPLY GRANTED arrives
first. Closing a session withdraws its queued ungranted requests
(`sequencer.Machine.Withdraw`, task 9d5).

The DECLINE itself is not a new message. On GRANTED, or when a grant arrives
for a cancelled request, O stages the grant (if it has not already) and syncs
an `OriginChoice` DECLINE that names its fragment, unless it has already chosen
COMMIT. It then sends it as ORIGIN_COMMIT-row DATA plus DURABLE. M retains it
with ACCEPTED phase CHOICE, and A resolves NO_EFFECT. A cancel that finds a
durable COMMIT changes nothing; the client is detached and the slot completes
normally.

**Read routing** ("Initially nonowners route the observation to A's committed
logical view", [Committed reads](02-reads-and-daemon-wiring.md#committed-reads-caches-and-barriers)). READ_REQUEST N → A and READ_REPLY A → N, on the
live class, for LOOKUP, GETATTR, READDIR, READ, ACCESS and READLINK. A captures V
under the closure gate when the request arrives and answers from its committed
logical view at a cut at least as new as that capture. A read that follows a
completed write passes the PUBLISHED cut as `AtLeast`. A first checks
`AtLeast` against the certificates it published itself under its installed
authority and sequencer launch: an `AtLeast` naming another authority or an
earlier A launch, a serial A never published, or a certificate that conflicts
with the one A published at that serial, is an invalid request, refused with
no reply and no gate. If A's V is older than a verified `AtLeast`, A refuses that request with
an error and no reply data and gates that reader session only: a later read on
it is refused while V is older than the highest `AtLeast` that gated it, and
the gate lifts once V reaches it. Other sessions are unaffected. A never
answers older. (Owner decision of 2026-12-15, the default under Paul's
standing rule.) READ_REPLY
names the exact selected cut and view generation it observed. The view barrier
interface (qz3, R20) and generation-bound handles add fields in a later version;
this message carries no cache rights.

**Session READY** ("missing dependencies/credits gate READY",
[Session establishment](#session-establishment-and-reconnect)). After transport authentication and capability
negotiation, each side sends SESSION_MANIFEST on control. It binds:

- both launches and the session;
- the closure authority hash;
- the exact negotiated `HFSNCAP` descriptor;
- the permitted roles (ORIGIN, SEQUENCER, MEMORY, FORWARDER, READER);
- source coverage and the selected and visible cuts;
- unresolved grants and retained acceptances;
- missing dependencies and offered credits.

The peer answers a non-empty missing list by forwarding the exact original
frames as historical DATA. Each side then sends a fresh manifest. Credits gate
READY too: a side withholds READY while the peer's offer is below one complete
grant cycle, that is at least one message, one operation and 8,388,608 bytes
(one maximum normal frame). Above that minimum, credits only throttle traffic
(BUSY). Decided 2026-12-12 under the owner's delegation, following the quoted
sentence; the owner may override. When a side has verified the peer's
manifest, has nothing missing and holds a sufficient offer, it sends READY with
the SHA-256 of both manifests. The session is READY for the declared roles only
after both matching READYs arrive on the current control session. A new
session, a restart, a revocation or a changed manifest clears READY. Readiness is
never imported from a predecessor session.

**PUBLISHED and its certificate.** PUBLISHED travels on control and the
`SlotSelection` DATA travels on live, so a PUBLISHED could arrive first (for
example a duplicate, or one replayed after a reconnect). Causally A sends it
only after RESULT_ACCEPT, which needs O's result frame. O still treats a
PUBLISHED as pending until it holds the certificate, has synced its
`NormalResult` and holds the RESULT_ACCEPT evidence, and it defers REPLIED until
then. A PUBLISHED that never matches is discarded and changes nothing.

**Not a control body: A's per-lifetime origin seal (R17 restart addendum).** The
seal of an old origin lifetime is durable evidence that a later survey reads by
exact bytes. By Decision 1 it cannot be a control body. The existing
`OriginCloseReport` kind does not carry it either: the codec requires
`Reporter.Node == Origin.Node`, and a SEALED_EMPTY report has no obligations.
The [restart addendum](../Takeover.md#all-origin-restart-and-readiness-addendum-r17)
therefore defines two new versioned record kinds, `LifetimeReport` and
`LifetimeSeal`; their codec is a follow-up to the R02 control-body codec.

See [remote Sync](02-reads-and-daemon-wiring.md#remote-sync-9d5) for the optional BARRIER path.
**Out of scope here:** transaction
phases (`8w3`), public-document grants (G-09, R05/R06; deferred, see
[All-origin adapter](02-reads-and-daemon-wiring.md#all-origin-adapter-r10-part-2)), and where O durably
keeps A's selection certificate bytes rather than only its ref (G-03, R13).

