# Normal replication, commitment and visibility

> **2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md). Where this
> document speaks of a guest 9p mount or cache, the
> [cache domain rule](../NFS-guest-path.md#cache-domain-rule) applies instead.


Status: coordinated all-origin design contract, task `cz3`, 2026-10-31.
**Distributed runtime remains unimplemented.** The [bounded all-origin model](../../spec/tla/AllOrigin-results.md)
checks its stated finite cases; it does not establish runtime or platform correctness. Existing
v1 fixed-owner models, codecs and golden bytes keep their original scope; they
do not implement or prove this contract. Disposable lab/canary volumes only.

[Durability](Durability.md) owns syscall promises; [Transactions](Transactions.md)
owns anchored identities, two-phase decisions and affinity. This document owns
normal ordering, origin durability, memory protection and publication. The
ordinary [normal 3.0 representation](Normal-format.md) provides separate codec
and source-storage foundations, without serving or publication authority. Its
wire/storage schemas are not defined by the semantic message names below,
except where the [R01 addendum](#message-schema-addendum-r01-gaps-g-01-and-g-13)
names them.
Do not encode them by weakening the v1 owner/reporter role rules in
[Journal format](Journal-format.md) or [Transport](Transport.md).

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
only fallback. [Emergency](Emergency.md) is a separately authorized exception.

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
wiring now carries them ([Daemon wiring (R11)](#daemon-wiring-r11-first-slice):
role state x25, carrier y25, live sockets task 135), and the off-by-default
`replication-serve` command constructs it ([Daemon serve path
(R11)](#daemon-serve-path-r11), task 435). Byte schemas are in
[Normal-format control bodies](Normal-format.md#control-bodies-r01-addendum);
carriage and classes are in [Transport](Transport.md#normal-control-carriage-r01-addendum).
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
delegation; the owner may override. The options were:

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
[Claims](#claims-unknown-results-and-transaction-composition)). CANCEL O → A withdraws a request. Only the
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
first. Closing a session withdraws its queued ungranted requests.

The DECLINE itself is not a new message. On GRANTED, or when a grant arrives
for a cancelled request, O stages the grant (if it has not already) and syncs
an `OriginChoice` DECLINE that names its fragment, unless it has already chosen
COMMIT. It then sends it as ORIGIN_COMMIT-row DATA plus DURABLE. M retains it
with ACCEPTED phase CHOICE, and A resolves NO_EFFECT. A cancel that finds a
durable COMMIT changes nothing; the client is detached and the slot completes
normally.

**Read routing** ("Initially nonowners route the observation to A's committed
logical view", [Committed reads](#committed-reads-caches-and-barriers)). READ_REQUEST N → A and READ_REPLY A → N, on the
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
The [restart addendum](Takeover.md#all-origin-restart-and-readiness-addendum-r17)
therefore defines two new versioned record kinds, `LifetimeReport` and
`LifetimeSeal`; their codec is a follow-up to the R02 control-body codec.

**Out of scope here:** the BARRIER submission and result schema, transaction
phases (`8w3`), public-document grants (G-09, R05/R06; deferred, see
[All-origin adapter](#all-origin-adapter-r10-part-2)), and where O durably
keeps A's selection certificate bytes rather than only its ref (G-03, R13).

## Committed reads, caches and barriers

Every admitted node can accept reads of every volume. Initially nonowners route
the observation to A's committed logical view; they may not answer from their
own stale applied tree. This read routing does not route remote writes into
owner-local durable commitment. A's RAM view covers bytes/extents, overlapping
writes, truncation/zero-fill/holes, sizes, object and entry revisions, directory
entries, links/aliases, symlinks, permissions, timestamps and open-unlinked/home
lifetimes. It combines a verified durable baseline and ordered committed overlay;
this is not a bytes-only cache. Planning and access checks use the same view.

A captures V under the closure gate for each read/lookup/getattr/readdir/access.
The answer is an atomic observation of a committed cut at least as new as that
capture, never staged or partially applied backing data. A read invoked after a
completed write must include it. Reads concurrent with publication may linearize
before or after it. Generation-bound handles and foreign aliases carry home and
closure dependencies. No raw backing-file passthrough bypasses this rule.

The protocol requires a positive frontend view barrier for **all admitted reader
and writer domains**, including independent FUSE clients and every cached alias,
9p mount, descriptor and mmap domain. Before exposing a new cut or returning
success, close conflicting old-generation observations, drain in-flight reads,
invalidate/update their data and metadata, and obtain positive acknowledgements
before reopening them on the new generation. Entry TTL zero and daemon gating
alone do not intercept cache hits. Dirty mapped/writeback data must be drained
through ordered origin requests before a conflicting grant is frozen; the
frontend must stop new conflicting dirtying while that gate is held. The grant
wait must not hold a lock needed by such drain requests. Failure to drain or
positively exclude a domain gates the affected closure; a timeout cannot stand
in for an acknowledgement. A disconnected client is still a domain to fence.

This is a required interface, **not an implemented cache algorithm or evidence
that native FUSE/9p can supply it**. `fz3` and the platform gates must choose and
validate concrete mechanisms, including mmap, before normal publication. A
platform lacking them remains unsupported, rather than gaining stale reads or
a blanket single-client substitute. Same-guest advisory locks remain application
coordination only. Crash takeover additionally requires positive old-domain
fencing; an etcd lease/UUID/TTL provides neither barrier.

File, directory and conservative volume BARRIER requests enter the same sequencer
queue as grants and capture an exact selected cut/source graph across **all
origins**, not merely the caller's local stream. A barrier waits for preceding
slots/results/publication and protects its own origin-local fragment plus the
designated distinct memory copy. A barrier is protected nonmutating evidence,
not a second mutation/recursive COMMIT: A holds the queue cut while O syncs its
exact BARRIER/cut/result and M retains them, then returns that attested result
before the next grant. It covers foreign-home and transaction decision requirements
transitively. Later unsynchronized writes are excluded. O_SYNC,
O_DSYNC, fsync/fdatasync and directory fsync use [Durability](Durability.md); no
second durable copy or implicit cross-file transaction is added. Requests not
yet submitted by a buffered guest require the verified frontend drain contract.

### All-origin adapter (R10 part 2)

`internal/replication/allorigin` is the first fsservice all-origin adapter. It
is off by default (its `Config.Enabled` is false and no command links it). It
routes admitted internal (class 2) requests to the origin state machine and a
non-owner's LOOKUP, GETATTR, READDIR (first page), READ (by object, no handle)
and READLINK to A's READ_REQUEST server, passing the newest cut it has seen as
`AtLeast` and refusing a reply that does not answer the request. Three open
owner items were settled on 2026-12-15 under Paul's standing rule ("always
assume the default": the safest default, smallest scope, feature deferred):

- **G-07 (non-owner role): decided, thin role.** The non-owner verifies and
  journals A's grant through the origin state machine and is not a full
  fsservice Service; it never applies application state itself.
- **G-08 (mounted domains): first adapter, empty domains only.** A
  configuration naming any mounted cache domain is refused `Unsupported`. The
  view barrier that lets a mounted domain close or receive publication is
  still open.
- **G-09 (grant representation for application writes): deferred.** The
  adapter refuses every application write and every public (class 1) request
  document `Unsupported`. Defining how an application write becomes a granted
  request document is the next step before the adapter can serve writes.

Everything else fails closed: unknown operations and document classes, a read
on A itself (A reads locally), another mount, a handle, a required source cut,
READDIR continuation, and a directory larger than A's first page or the
caller's limit.

### Daemon wiring (R11, first slice)

`internal/normalnode` carries the replication wiring behind
`ReplicationConfig`, whose zero value is off: `Start` then builds no
replication service. The daemon sets it only from the off-by-default
`all_origin` and `all_origin_authority` configuration keys
(`internal/daemoncli`), and the disposable validation daemon (`serve`,
`mount` and the controlled runtime) refuses to serve with `all_origin` set, because it has no normal node start (registry,
transport, role state) and so can never reach READY. Decisions taken on
2026-12-15 as the default under Paul's standing rule ("always assume the
default": fail closed, smallest scope, feature deferred):

- **G-06 (authority installation): local installer file only.** A node learns
  its installed `NormalAuthority` only from a private (0600), canonical local
  file written by an explicit installer, checked like the cluster
  configuration: opened without following a symlink or blocking, a regular
  file of mode exactly 0600, owned by the daemon UID and singly linked. It
  never discovers one from peers, etcd or an allocation. An absent file is no authority: the node stays
  unready, negotiates nothing and serves nothing. A present file that is not
  private, not canonical or for another cluster fails startup closed. The
  installer (task y25) is `homelabfs authority-install`
  (`normalnode.InstallAuthorityFile`, [Configuration](Configuration.md)):
  first install only, offline, private file linked into place without
  replacing anything and read back through the loader. Replacing an
  installed authority (the R17/R19 transition rules) is not implemented
  and is refused.
- **Session READY.** Each session is negotiated under the installed authority,
  then exchanges `SessionManifest` frames once and `SessionReady` frames that
  name both exact manifests (`record.CheckSessionReady`). A side whose manifest
  lists a missing dependency cannot send READY; a manifest is never replaced,
  so the side reconnects under a new session once the dependency arrived. A
  new session of a peer drops the old one and never imports its READY. A node
  without attached role state (no coverage provider) never becomes READY.
- **Node READY (smallest scope).** A node is READY only with an installed
  authority that admits its launch and a READY session with its dependency: A
  for every node other than A, and B (the owner-origin memory partner) for A.
  Reads are served only when the node is READY and the request arrives on a
  READY session from that session's bound peer, under the same authority and
  closure. Closing a session calls every registered close hook
  (`Replication.OnSessionClose`), and A's read server's
  `sequencer.ReadServer.DropSession`, which drops that session's read gates.
- **A's read server (task v25).** With a read source attached
  (`ReplicationConfig.Reads`, `Replication.AttachReads`; nil by default), A
  builds a new `sequencer.ReadServer` on every install whose sequencer is its
  own launch, bound to that authority, and drops the previous one; any other
  node builds none. The source supplies the committed view, observer,
  namespace view and published history for that exact authority. The
  server is built before the authorizer sees the new authority. A source
  that fails, or an authority the authorizer refuses, fails the install
  closed: every session is dropped and no authority is left installed,
  neither in `Replication` nor in the authorizer
  (`authz.Authorizer.Uninstall`, which also clears installed incarnation
  expectations), so nothing negotiates, is READY or is served until the
  next successful install. A source attached after an install
  (`AttachReads`) that fails fails closed the same way; it stays attached,
  so the next install builds from it again.
  `Replication.Reads` serves only through the READY gate and only through
  the server of the installed authority; before it exists, on a node other
  than A, and after close, a read is refused unanswered. Owner default
  (standing rule): one source per lifetime, and no read server outlives the
  authority it was built for.
- **A's shared stream.** Every Machine call runs under the stream lock that
  the origin's `Place` also takes (`normalnode.SerialStream`); the Machine's
  ledger refuses an install whose context lacks the current call's token
  (outside Sequence, a finished call, or an unrelated caller). The token
  check and the install are one step under the ledger's install lock, and
  Sequence clears its token under that lock before releasing the stream, so
  an install carrying the token cannot run after its call has ended. Each PUBLISHED is recorded in
  A's published history before it is sent (`normalnode.PublishedLog`).
- **G-13 stays at option (a)** in the wiring: the allocator syncs each grant
  before it is sent. Moving the sync to the FIFO append queue of decision (b)
  is deferred; (a) is the fail-closed choice. Task y25 re-took this decision
  on 2026-12-15 under Paul's standing rule (defer the feature): option (b)
  removes A's grant sync from the send path, so it needs the FIFO append
  queue with its poisoning rule (decision 2, point 3), the
  sync-before-seal/drain/release rules (point 2) and crash tests for an
  unsynced grant frame; until those exist, (a) keeps every sent grant
  durable on A.

- **Role state in a running node (task x25).** With `ReplicationConfig.Roles`
  set (nil by default, and refused unless `Enabled` is set, so it never
  reaches zq3's single-node path; `normalnode.TestDefaultStartBuildsNoRoleState`),
  A builds on an install of a new authority, bound to it and before the
  authorizer sees it: the committed view over a verified baseline captured
  from A's real local store (`normalnode.StoreBaseline`,
  `storage.Store.Capture`; the baseline hash is a domain-separated SHA-256
  over the canonical image and payloads), its planner, the evidence
  verifier, A's shared stream on its real segment journal
  (`normalnode.SegmentJournals`) behind `SerialStream`, the PUBLISHED-first
  history (`PublishedLog`), the sequencer Machine, A's memory recipient for
  remote origins and the read server, which serves from that same committed
  view. A re-install of the identical authority keeps A's closure (its
  Machine, view and published history, which readers' cuts still name); an
  install of another authority, a failed install and `Close` release it:
  its journal source is fenced and its view is closed, returning its
  reservation to the shared `Budget`. A view still retaining published
  claims cannot close before retirement (RC/W). Task y25 (x25 review): such
  a released closure is held, fenced and unreachable with its reservation
  still counted, and retried on every later reset instead of being dropped;
  while one is held, A builds no new closure, so an install of another
  authority fails closed with `BUSY` and installs nothing, and
  `Replication.Close` reports `BUSY` (the node then keeps its lifetime
  pinned for inspection). Every node
  builds its origin on its first READY session with its memory recipient M (A for O != A; B for O = A, on A's shared stream).
  Inbound REQUEST, DATA and DURABLE/PUBLISHED reach the Machine, the
  recipient and the origin only through the READY gate
  (`Replication.Request`, `Data`, `Control`); every Machine and recipient
  call runs inside one `SerialStream.Sequence` call. Session manifests come
  from role state, not from test coverage: A names its newest published cut
  as selected and visible, and each origin lists its staged grants that are
  not yet selected as unresolved. A three-node sim (8 seeds, rotated roles)
  runs an admitted C's create through the real Machine, recipient and
  origin to publication and serves C's READY read from A's committed view at
  that cut. Defaults recorded 2026-12-15 under Paul's standing rule: no
  default trust delegate (a nil `Trust` fails A's install closed); a nil
  `Carrier` refuses every send (the socket carrier is G-01, task y25); one
  closure volume per authority; `Budget` and `Limits` have no default and
  a config without them is refused (the logical view's default limits do
  not fit a small admission budget); one origin per install, revoked (gated,
  durable state kept) when its session closes or an install releases it,
  its journal source fenced, and rebuilt on the next READY session with M;
  `StoreBaseline` holds `Exclusive`, the store's writer lock, across
  `Capture` and refuses to capture without one (task y25, x25 review
  exclusion rule): a daemon path that sets `Roles` must pass the lock every
  local writer of that store holds; the
  baseline hash input (domain tag and length-prefixed fields) is pinned by
  `normalnode.TestBaselineHashIsDomainSeparated`; A's closure starts from its committed baseline with no
  trusted selected cut (restoring an existing normal3 history is RC21/W1
  work); retained acceptances and missing dependencies are not yet reported
  in manifests (reconciliation is RC/W work), so nothing is claimed that is
  not held; mapping a request document to a command stays G-09, so
  `Replication.Request` takes the planning input from its caller. The
  daemon links `origin` through `normalnode`; `daemoncli` set no `Roles`
  until the serve path of task 435 (below).

- **Session carrier (G-01, task y25).** `normalnode.SessionCarrier` carries
  session manifests, READY and every role message (REQUEST, grant,
  fragment, acceptance, choice, DURABLE, result, selection, PUBLISHED,
  replies and reads). Each travels as one exact normal 3.0 transport
  envelope (`transport.EncodeNormalFrame`, runtime capability features 3,
  binding the closure ID, class fixed by kind) on a `Link` of the
  authenticated session it belongs to, and the lifetime's normal-role
  Authorizer checks it in both directions (`Outgoing` before the send,
  `Incoming` before dispatch), as the socket Endpoint checks every stream
  frame. `Open` binds the session, builds the local manifest, registers the
  link and sends the manifest (the manifest exists before the link is
  registered, task 135); the peer's manifest triggers READY unless a
  dependency is missing. Delivery is
  asynchronous (x25 review): `Deliver` only decodes, matches the transport
  identity and connection to the registered session and queues; one worker
  dispatches outside every Replication, role-state, stream and origin lock,
  and sends take only the carrier's own lock. Defaults recorded 2026-12-15
  under Paul's standing rule: the `Link` is supplied by the caller (since
  task 135, `SocketLink` over a live normal socket session, below); an inbound message
  the Authorizer or Replication refuses closes its session (the peer
  reconnects under a new one), except a READ_REQUEST the read server
  refuses, which stays unanswered and keeps the session; a REQUEST is
  refused without a `Planner` (G-09); a message to the local launch is
  refused (an O = A loopback is no transport session); RequestReply and
  ReadReply go to `Observe` (nil drops them); CANCEL and barriers close the
  session (not routed); the inbox holds 1024 messages, and a full inbox
  refuses the envelope (`BUSY`) and closes its session. A three-node test
  (4 seeds) carries every message of C's create to publication and C's read
  through the carrier. `daemoncli` constructed no carrier until task 435.

- **The carrier over the live socket (task 135).** A `transport.Endpoint`
  with `Config.Normal` set (off by default; Transport.md, "Runtime normal
  sessions") negotiates HFSNCAP features 3 in its control greeting, binds the
  session with the normal-role Authorizer during the handshake and carries
  only 3.0 envelopes afterwards. `normalnode.SocketLink` is the carrier's
  `Link` over one such session (its control and live connections; bulk is
  not carried) and `SessionCarrier.OpenSocket` opens it: `Open` with the
  negotiated descriptor, then one reader per connection that hands each
  envelope, unchanged, to `Deliver` (the hold-until-Open contract: what
  arrives earlier waits in the transport, within its handoff timeout). A
  connection that ends, or an envelope `Deliver` refuses, closes the session
  and its sockets; a session Replication closes closes its sockets (the
  carrier's close hook); the carrier's `Close` stops its readers, which
  close their sessions. A real-socket test (three nodes, two seeds) brings
  A-B and A-C to READY over loopback sockets and carries C's READ_REQUEST
  to A over the live connection. Defaults recorded 2026-12-15 under Paul's
  standing rule: live and bulk keep the 1.0 handshake (the codec carries the
  runtime greeting on control only); the authz `Negotiate` accepts a repeat
  by the same launch of an undeclared session (the handshake binds, then
  `Replication.Open` binds again) and refuses every other rebinding; no
  PING on a normal session, so an idle session expires at the transport's
  read timeout and the peer reconnects under a new session; `daemoncli`
  constructed no Endpoint, roles or carrier until task 435. The authority installer
  now also requires `--cluster UUID` naming the authority's cluster
  (Configuration.md).

### Daemon serve path (R11)

Task 435, off by default. `homelabfs replication-serve --config FILE`
([Configuration](Configuration.md)) is the only daemon path that constructs
the normal node start, and only with `all_origin`, `all_origin_cluster` and
`all_origin_port` set; without them it refuses before starting a lifetime,
and `serve`, `mount` and the controlled runtime still refuse `all_origin`.
It builds, in order: the static cluster registry (format 1 file); a fresh
node lifetime (`normalnode.Start`); the `Replication` with `Roles` and its
`SessionCarrier` (`ReplicationConfig.Carrier`: Start builds the carrier and
makes it the role state's carrier, closed before the Replication); and a
`Normal` transport Endpoint whose Authorizer Start supplies from the
lifetime (a `Normal` Endpoint is refused without the wiring or with a
caller's Authorizer). An accept loop pairs each accepted control
connection with the live connection of its session and calls `OpenSocket`;
a dial loop, once per tick, installs the authority file if none is
installed yet (`Node.InstallAuthority`), dials every dependency the node has
no session with and calls `OpenSocket`, and logs READY changes. An
in-process test brings three daemons to READY over loopback sockets, each
building its origin (A's on its shared stream). It mounts nothing and
publishes nothing: nothing is served to a workload. Defaults recorded
2026-12-15 under Paul's standing rule (fail closed, smallest scope):

- **Committed state: an empty baseline.** daemoncli has no normal volume
  store, so A's closure starts from an empty root of the authority's one
  volume, formatted in RAM on each install (`normalnode.EmptyBaseline`,
  the optional `AuthorityCommitted` interface). The disposable local volume
  is never opened, read or exported. Restoring real state is RC21/W1 work.
- **Trust: baseline only.** The trust delegate accepts only the `Baseline`
  phase (of that self-formatted empty baseline) and refuses every other
  phase, so reads, handles, candidates, selection, publication, backing,
  retirement and recovery all fail closed until a real delegate exists.
  Pinned per phase, and in process: a read built on a serve-path A under
  C's READY session (not carried from C over the socket) is refused by the
  delegate at `ReadObservation` (review round 1).
  No `Planner` is set either, so every REQUEST is refused (G-09).
- **Resources: fixed.** Origin journals on disk under
  `control_dir/normal-journal` (a fresh journal ID and permission-view ID
  per lifetime, so each lifetime writes a new stream and earlier ones are
  kept), a 128 MiB recovery admission pool (64 MiB per volume), the role
  tests' view limits, transport timeout 30 s, dial tick 1 s, at most 16
  connections and 16 pending accepted half-sessions. A failed dial of a
  peer is retried after tick*2^(n-1) for n consecutive failures, capped at
  30 s, and a successful dial resets it (review round 1). Each paired
  accepted session is opened in a goroutine of its own, so a peer whose
  Open stalls holds no other accept.
- **Who dials.** Each node dials its dependency: A for a node other than A,
  B for A; of the mutual pair A-B only the smaller node ID dials, since a
  second session of a peer replaces the first (`Replication.DialPeers`).
  Only the first registry replication address is used, at the configured
  port.
- **Authority pickup.** The authority names A's and B's launches, and
  every start mints a fresh incarnation, so the authority must be installed
  for the running lifetimes: a running daemon without one reads the file at
  its next dial tick. An installed authority is never replaced (R17/R19);
  after a restart A's or B's old launch no longer matches, the node is not
  admitted and stays unready (fail closed) until a new authority is
  installed into a fresh configuration.
- **First-seen incarnation on A (C's admission).** No reconciliation exists
  to install C's expected incarnation, so A, and only A, installs the first
  incarnation of an admitted node other than A and B that negotiates under
  the installed authority. A's own launch is bound into that authority, so
  A has served every lifetime of that node that could hold a grant of this
  closure. An expectation is never replaced: a later incarnation of C is
  refused until reconciliation (RC work) installs it. B pins nothing.
- **Idle sessions reconnect.** There is still no PING on 3.0: an idle
  session expires at the transport timeout, and the next dial tick redials
  it under a new session, which never imports READY; the node is unready
  in between. A keepalive is not implemented.

Not in this slice: a real committed store and trust delegate (the serve
path runs on an empty baseline and refuses every phase but `Baseline`), a
keepalive for idle normal sessions (reconnect only), reconciliation of
incarnations and of the peer's unresolved grants and retained acceptances,
CANCEL and BARRIER routing in the node, an O = A loopback, replacing an
installed authority (R17/R19), G-13 option (b), the G-09 request mapping,
and the adapter's fidelity gaps (handle reads, READDIR
`DirectoryRevision` and directory `Attr`), which are carried: the wiring
does not route a mounted frontend through the adapter yet.

### 4r3 acceptance through the node wiring (R20)

Task 6z4, 2026-12-17, sim only, off by default (Direction item 3 lets it
start before zq3). `TestR20AcceptanceThroughRealWiring`
(`internal/normalnode/r20_acceptance_sim_test.go`, 6 seeds, rotated roles)
runs three nodes on the R11 wiring with SessionCarriers: every message is an
exact normal 3.0 envelope checked by the Authorizer on both sides; A's real
Machine plans on `fsservice.LogicalPlanner` over its committed logical view
(baseline captured from a real local store) and journals on a simulated
disk; B and C run real origins on their own simulated disks. B and C are
concurrent origins of the same volume and the same directory. Their writes
enter through `allorigin.Adapter.Submit` and every read through
`allorigin.Adapter.Dispatch` to A's read server under the READY gate. Each
client call and each read is recorded and checked by
`sim.CheckConcurrentHistory`; each read is a probe naming the exact cut A's
reply named, which must equal the certificate A published at that serial.
Families: concurrent creates of distinct names; an exclusive create race on
one name (one commits, the other is DENIED `exists` without a slot); a
chmod and a truncate from different origins on each other's files; a
delayed owner disk; reads throughout. A negative check rewrites one read
that saw a created file to name the cut before it (a read of the candidate)
and requires the oracle to fail.

Decisions recorded under Paul's standing rule (safest default, smallest
scope):

- **No application writes are needed (G-07, G-08, G-09 unchanged).** The
  acceptance submits admitted internal (class 2) request documents through
  the adapter, with the planning input supplied by the test (the G-09 glue
  the carrier tests use: O's claim is bound to the granted intent when A's
  grant reaches O, and O's own REQUEST for it is dropped). `Dispatch` still
  refuses every application write; the non-owner role stays thin; no
  mounted domain is configured. No extension was made.
- **Delayed owner disk.** A's backing store is held under its writer
  exclusion for the whole run and never changes (its capture hash is equal
  before and after), while committed reads succeed from A's RAM view: A
  serves before its own disk persistence. A's journal is then blocked:
  because the wiring keeps G-13 option (a), A syncs each grant before
  sending it, so a blocked A journal holds remote writes. The test pins
  that no grant leaves A, that reads keep answering the previous published
  cut without the staged candidate, and that both writes publish once the
  journal is only delayed. Remote writes independent of A's disk need
  option (b), still deferred.
- **Reads before A's first publication are unavailable.** A's read server
  refuses a read while its view is at the baseline
  (`sequencer.ErrNoPublishedCut`: a READ_REPLY must name a selected
  certificate), so the history records such reads as unavailable and the
  test publishes one create before the delayed-disk phase. Kept fail
  closed (finding R20-3); naming the baseline in a reply needs a wire
  change.
- **Location.** The plan named `internal/replication/simtest`; the test is
  in `internal/normalnode`, because the node wiring and its sim helpers
  (unexported) live there and simtest composes the role machines without
  the node.

Findings fixed in the node wiring (off by default, `normalnode.publishingView`,
which the Machine uses as its view):

- **R20-1:** the committed view refuses publication (`BUSY`) while a read
  observation is open. With reads concurrent to a publication the Machine
  failed the slot, the carrier refused the inbound message and closed the
  origin's session. Publish now waits for open reads to drain (they never
  take A's stream lock), polling every 50 µs for at most 5 s; anything
  else, or the deadline, fails as before.
- **R20-2:** the read server answers from the view's visible cut, which
  became visible before the Machine recorded it in A's published history
  (`PublishedLog`, written when PUBLISHED is sent). An adapter that learnt
  the new cut from a READ_REPLY named it as `AtLeast` on its next read and
  was refused `INVALID` ("never published"). The cut is now recorded before
  the view makes it visible; a publication that fails removes a record it
  added. A manifest may then name a cut the view is still waiting to make
  visible; a reader naming it is only held behind (`ErrReadBehind`).

Limits of these fixes (6z4 review, 2026-12-17):

- The acceptance test does not reliably catch a regression of R20-2 (one
  faithful revert was detected in 1 of 180 runs).
  `TestPublishWaitsForReadsAndRecordsFirst` is the deterministic guard.
- If a publication fails after R20-2's early record, the record is removed,
  and a peer that already named the cut from a manifest is refused
  `INVALID` (not `ErrReadBehind`) until the slot is retried and recorded
  again. This fails closed.
- On the real carrier `SessionCarrier.read` serves READ_REQUEST inline on
  the single worker that also runs Publish, so carried reads cannot trigger
  R20-1; only in-process readers (as in the test) can.
- `logicalview.Store` has no writer preference: a steady read load can hold
  publication until the 5 s deadline, and it then fails closed.

Not covered: owner-origin writes (no O = A loopback), DECLINE and holes,
lost receipts and replies, barriers, crashes and restarts, B's late receipt,
and writes or reads of file data through handles (the adapter's fidelity
gaps). Native `br3` stays downstream; no lab run.

Race record (Test-automation.md, task 445): commit `ed214e4e2092f1fb99cdbfa24e609b4d16caab59`,
`go test -race -timeout 55m` over `./cmd/hfs-controlled-runtime
./cmd/hfs-retained9p-operator ./cmd/hfs-runtime-prep ./cmd/homelabfs
./internal/controlledruntime ./internal/daemoncli ./internal/normalnode
./internal/retained9plab ./internal/runtimeprep` (normalnode and its
importers; the sequencer change is a comment only), 4 CPUs, GOMAXPROCS
unset, `-p` default, under a 6 GiB memory cgroup (peak 2.85 GB, no limit
hit): pass, wall 1201 s (controlledruntime 1151.8 s, normalnode 13.8 s),
2026-12-17 04:25-04:45 UTC, cloud container.

## Claims, unknown results and transaction composition

Protocol retries retain exact operation, grant, source bytes and anchored claim.
The first lookup is always the immutable anchor/session/floor/claim, before path
resolution or coordinator choice. Changed canonical intent is ID_CONFLICT;
retired IDs return RETIRED_ID using protected permanent floor/tombstone evidence.
Retry via another origin first resolves the existing binding: it neither moves
the original durable-origin role nor makes a second grant for the same request.
After admission, interruption/cancel/client death detaches response waiting only.
Report PENDING/INDETERMINATE until the original slot resolves. A fresh syscall ID
may have additional effects; arbitrary application retry is not exactly-once.

The state machine owns admitted immutable work beyond request-context lifetime.
An ordinary COMMIT proposal with lost response is never retried as a fresh append
or aborted on a timer. If exact status cannot be recovered, preserve it and gate.
Cancellation can request the mutually exclusive durable DECLINE only before O
has chosen COMMIT. Terminal status uses the selected result even if no client
reply was delivered. Explicit session retirement cannot pass pending claims.

Transactions retain immutable anchors/REQUEST_BIND, participant homes, protected
PREPARED records, one coordinator decision, all-prepare-before-COMMIT, INSTALL,
VIEW_BARRIER/COMPLETE, exact-ID recovery and grow-only closure affinity. Their
common A/B/R placement remains an ordering/availability constraint, not an origin
restriction. The admitted transaction origin O durably holds the complete new
multi-volume operation graph (claims/bindings/prepares/decision/results); each
participant record names its exact origin fragment and selected per-volume cut.
Protection of every semantic record uses O+M above, with no recursive COMMIT
wrapper. A's closure gate serializes the entire transaction against ordinary
operations from other origins. COMMIT selection still requires every bound
prepare; ABORT uses the existing explicit transaction decision and protection
rules, never a timeout. No participant publishes until protected installation
and the shared closure visibility barrier complete. Ordinary cross-mount
rename/link remain EXDEV. Detailed successor transaction schema/runtime work
remains downstream; the old owner-stream ledger cannot be wired in unchanged.

## Outside origins, recovery and authority transitions

This two-host boundary **does not have the old fixed three-replica majority
intersection proof**. O outside R may hold the only durable new fragment; two
ready placement replicas may have neither it nor its unresolved grant. S and its
lineage are therefore an obligatory recovery-source inventory, not telemetry.

Before changing sequencer incarnation, epoch, membership, closure authority or
owner-origin partner, recovery must:

1. Gate the whole affected closure. Preserve live RAM tails before voluntarily
   stopping any host. Obtain serialized control-plane transition allocation;
   positively close/fence every old sequencer, every node in old S that could
   hold a grant, every used owner-origin memory partner and every reader/cache
   domain. Persist nondecreasing transition promises before acknowledging close.
   A physical fence may establish exclusion; it does not supply a journal report.
2. Obtain a complete authenticated **sealed close report from every node in old
   S**, plus all sequencer/partner ledgers used in the authority lineage. The
   report follows local serialization with pending appends/syncs, gives the exact
   durable stream tails and retained accepted/selected tails, grants/DECLINEs/
   COMMITs/results, continuity/lost-RAM statements, source/pin obligations and
   authority promises. It promises no more old-authority choices or serving.
   A node without an operation supplies a durable empty/closed report, not an
   inference from silence. Preserve reports and their bytes durably at the
   recovery participants. A missing node's report can be replaced only by equivalent verified complete
   durable coverage plus positive exclusion: exact decisions/results/dependencies
   for all its grants and proof of the complete issued-grant frontier (for example
   A's continuously retained, now sealed grant ledger, or an already durable
   closure manifest). A checkpoint maximum or known selected prefix alone cannot
   exclude an additional issued grant. An unresolved grant with a potentially
   unique durable choice cannot be replaced by silence. Thus a permanently dead
   origin is replaceable when all obligations and the frontier are independently
   proven; fencing alone supplies no missing data or absence evidence.
3. Union exact grant and slot/predecessor evidence, origin choices and source
   fragments across those reports. Resolve every slot and all transitive homes,
   anchors and dependencies before new admission. Preserve any selected COMMIT.
   A durable COMMIT whose selection is unknown is conservatively adopted with
   complete dependencies and reprotected; it may have committed without a reply.
   Conflicting same-key bytes, incompatible grants or COMMIT versus DECLINE
   quarantine. Proven closed absence of a COMMIT may resolve NO_EFFECT only
   after the complete survey or its verified equivalents, never from a placement
   majority or missing result.
4. Materialize the complete recovered cut, exact results/claims, source manifest
   and all required dependencies durably on the prospective A and its distinct
   B before activation. Restore the logical view and cache/handle generation,
   retain offline replica/backup obligations, install the new authority/source
   set and only then reopen grants/observations. Old origin fragments remain
   pinned until verified durable replacements and protected release exist.

No endpoint is readmitted with only a shorter durable tail and fresh UUID. A
restart of O/A/M loses old session readiness; reconstruct all its bound grants
and selected dependencies before it participates again. New incarnations do not
prove an old acceptance never existed. Pure transport reconnect without restart
can resume only after exact ledger/retention reconciliation; no peer may discard
accepted state on socket loss. Known loss of the required retention gates fresh
completion until the same evidence is reprotected under reconciled authority.

This deliberately conservative survey can block on an offline admitted node,
even an outside origin with no known selected write, when its complete grant
frontier/obligations have no verified surviving equivalent. It is the availability cost
of avoiding an additional mandatory third participant on the normal remote path.
No finite recovery-time guarantee or automatic majority promotion is claimed.
Missing storage/continuity may require explicit authorized loss recovery with a
new generation and preserved copies; it is not a proven ABORT. A later optimized
source-registration/removal or takeover protocol needs its own specification and
proof. Task `gz3` supplies detailed crash-recovery integration; old
[Takeover](Takeover.md) is retained scoped v1 machinery, not a sufficient survey.

Cooperative demand-based preferred-owner handoff is distinct from crash takeover
and replica redistribution. Periodic policy uses bounded fresh original-request
counts, hysteresis and tenure/cooldown. A cooperative handoff gates/drains grants,
transfers the full committed RAM projection, source/pin/dependency manifests,
claims, handles and unresolved results, closes old authority with positive domain
acknowledgements, then activates the new sequencer. It need not stop a VM when
cooperation proves closure. This cooperative transition uses the same complete
closed-origin/source coverage requirement, with live positive close acknowledgements rather than
mandatory VM stops. Already verified durable origin coverage can remain
at the origins; it need not be copied to the new owner's disk. Read readiness
may therefore precede new-owner persistence/apply. Crash recovery instead uses
the durable A/B materialization gate above. Every still-admitted origin retains
write eligibility in the new authority. Detailed handoff policy/state machine
is `kz3`; do not reuse a crash-fence operation as the
routine demand-balancing mechanism or move one member of an affinity closure.

## Retention, resources and model obligations

Async delivery to every assigned replica derives from durable origin fragments
and selected-source manifests, not a disposable send queue. Report per-source
received/durable/selected/installed coverage and explicit holes. Reconnect sends
exact original frames; unknown suffix/base installs a pinned verified checkpoint
into a private gated destination. No timestamp, RAM ACK, apply maximum or empty
send queue authorizes GC. Checkpoints bind a global cut, all origin source cuts
and exact dependency graph. External snapshots/holds and backup source pins
remain authoritative. Missing coverage preserves data and throttles admission.

### Async delivery obligations (R12 addendum)

Status: spec addendum, task `yy4` (R12 of the 4r3/5r3/7r3 split), 2026-12-12.
Nothing here is implemented. Obligation derivation is R14, the receiver and its
checkpoint validation R15, the sender R16, daemon wiring and admin lag R21.
Source release and GC stay with `8r3`; restart and readiness with R17. Each
decision below is **Decided 2026-12-12 under the owner's delegation; the owner
may override.** It follows [Architecture](../Architecture.md) ("asynchronous
means outside the client acknowledgement path, not best-effort delivery"),
[Cluster and ownership](../Cluster-and-ownership.md), the
[multi-writer review](../reviews/20261030-multiwriter-review.md) and the 5r3 row
of the [task reconciliation](../reviews/20261030-task-reconciliation.md).

**D1. What is owed (G-02).** Options: (a) only frames referenced by the selected-
source manifest through K; (b) the complete durable prefix of every origin
stream of the volume. (a) needs the sender to know K and the dependency graph
before it may send, and leaves unresolved grants and DECLINEs on one disk. (b)
costs a few more control frames. **Chosen: (b).** For volume v under the
installed authority, every r in placement R(v) is owed the contiguous durable
prefix of every origin stream of v created by any node in S: outside origins,
A's stream (grants, selections), B's and M's streams (acceptances) and every
other replica's stream, through that stream's **owed tail**: its last durable
frame that is not a receiver checkpoint (D7). Trailing checkpoint frames are
never owed. The selected-source manifest, carried by those same
delivered frames, decides only what r may *install*: P stays selected-only and
contiguous, and r installs a slot only when its complete graph (grant, choice,
acceptances, selection, result, dependencies) is present in r's verified
copies. r never installs from A's RAM. Unresolved or NO_EFFECT fragments are
delivered like any others and never count as selected.

**D2. Who owns and sends (G-02).** Options: (a) each origin sends its own
stream; (b) A forwards every fragment as historical forwarder; (c) the obligation
belongs to the stream, its origin is the default sender, and any verified
durable holder may forward. (b) concentrates load on A, and before A persists
it would forward from RAM or force A to hold durable copies of every origin's
fragments, which is a new synchronous duty the protocol rejects. (a) stalls
catch-up whenever an outside origin is offline although a replica already holds
its bytes. **Chosen: (c).** The node that created a stream owns that stream's
obligation to every r in R(v) and is its default sender: O for its fragments, A
for its grants and selections, M for its acceptances. Any node holding a
verified durable byte-exact copy (normally another replica) may serve it as an
authenticated historical forwarder under the existing rule that the forwarder
identity is separate from the creator bytes
([Transport](Transport.md#bounds-revocation-and-protocol-integration)).
Forwarding never moves the obligation and never permits the origin to release
anything. **A frame is
deliverable only after it is durable at its creator** (or comes from a verified
durable copy that was): a RAM frame's stream position could still be lost and
later reused under reconciliation, so sending it would plant bytes the origin
cannot stand behind. The delivery obligation is derived (R14) from durable
streams, receiver checkpoints and R(v); it is not a field of fsservice's
`Protocol` and not a send queue. That is how the `Protocol`'s "async delivery
obligations" duty ([Filesystem service](Filesystem-service.md)) is met: no
per-request hook is added and client completion never waits on delivery.

**D3. How a replica stores foreign streams (G-03).** Options: (a) in the
replica's own `origin-v3/` tree; (b) in a separate copy tree with the same path
suffix and the same per-frame rules; (c) apply-only, keeping no frames. (a)
lets a writer open someone else's stream as its own. (c) loses the replica as a
recovery source: the bounded model counts a replica's durable copy as source
coverage (`AsyncPersist`, `HasSource`, `EquivalentSource` in
[AllOrigin.tla](../../spec/tla/AllOrigin.tla)). **Chosen: (b)**, specified in
[Normal format](Normal-format.md#async-delivery-replica-copies-and-receiver-checkpoints-r12).
Copies keep every original byte, so creator node still equals stream origin
and refs verify unchanged; the holder is recorded only in `SourceCoverage`.

**D4. Receiver durable checkpoint.** Options: (a) a defined use of the existing
`NormalFrontier` (kind 9); (b) a new versioned record kind; (c) an unframed
local metadata file. (c) is unauthenticated and cannot be shown to a sender or
a recovery survey. (b) gives an atomic multi-stream vector, but obligations and
lag are per stream, so atomicity buys nothing, and it would add a version and a
kind tag while R01 is assigning tags. `NormalFrontier` already pairs one stream
with `SourceCoverage` ("an actual durable prefix on one named storage node").
**Chosen: (a).** The checkpoint for stream s at receiver r is a durable
`NormalFrontier` frame in r's own origin stream for v, with the exact rules in
[Normal format](Normal-format.md#async-delivery-replica-copies-and-receiver-checkpoints-r12).
No new kind and no codec change; R15 adds the semantic check. Checkpoints are
kept out of the owed set and are written only on real progress (D7), so they
cannot feed back into new obligations.

**Discharge.** The obligation for (s, r) is discharged through sequence n
only by r's checkpoint for s, under r's current lifetime, whose `Last` ref
equals the creator's frame at n, once that checkpoint frame is itself durable
and its exact bytes have reached the obligation owner in PROGRESS (directly or
relayed by a forwarder). Because trailing checkpoints are not owed (D7), they
are never read back from r's delivered stream for this purpose. The obligation
is fully discharged when n reaches s's owed tail; checkpoint frames after the
owed tail are ignored in that comparison. Discharge ends the sending duty and
zeros that lag entry. It is **not** source release: GC still needs the protected
release and fresh coverage of [Checkpoints](Checkpoints.md) (`8r3`). Transport
delivery, a RAM receipt, `Received`, backing apply, a file timestamp or an empty
send queue never discharge. A checkpoint's `Through` is a lower bound on what r
holds, never evidence that a later frame does not exist: two replica disks still
cannot declare an outside origin's slot absent (trace 4 below).

**D5. Gaps and duplicates.** DATA on the Bulk class carries one exact original
frame. The receiver, after transport and protocol authorization (r in R(v),
forwarder in S, stream in v's history under the installed authority, historical
forwarding distinguished from a fresh proposal), applies:

| Arriving frame at (s, n), copy holds 1..t | Action |
|---|---|
| n <= t, identical bytes | No-op; reply PROGRESS with the current checkpoint. |
| n <= t, different bytes | **Conflict.** Stop ingest for s, preserve both byte sets, report CONFLICT, gate the closure for the recovery quarantine rule (step 3 above). Never overwrite. |
| n = t+1, valid frame | Append and sync the frame file and its directory (the existing per-frame rule). Write a checkpoint later under the D7 write rule. |
| n > t+1 | **Hole.** Do not store it in the copy; a bounded RAM buffer may hold it but never counts. Report HOLE at t+1 and reply PROGRESS with the current checkpoint. |
| s unknown to v, r not in R(v), or bad creator/CRC | Reject before append; no state change. |

A "need" is a PROGRESS carrying r's latest durable checkpoint frame (a
checkpoint with `Durable=0` and no sources when r holds nothing): the sender
resumes at `Through+1`. No new message kind is needed. Reconnect and restart
re-derive the resume point from the durable copy and checkpoint; nothing depends
on remembered queue state. After a crash between a frame sync and its
checkpoint, the verified copy wins and a new checkpoint is written. A checkpoint
claiming more than the verified copy holds (lost disk, rollback) is a loss of
coverage: r stops asserting it, reports LOST, and the obligation reopens for that
range. A restarted receiver is a new holder lifetime: its earlier checkpoints
remain historical evidence, and its coverage counts again only after it re-
verifies its copies and writes a checkpoint under its new launch (when it may
write its stream again is R17's restart rule).
If a needed prefix is no longer available from any durable holder, ordinary
delivery does not jump. Only the explicit checkpoint-resynchronization policy
transition of [Journal storage](../Journal-storage.md#long-outages-and-bounded-storage)
and [Checkpoints](Checkpoints.md) (`8r3`) may install a pinned verified closure
checkpoint into a private gated destination (receiver side in R15). Release is defined by RC05 (D8 below): a prefix is
released only after every `INCREMENTAL` replica has it, so ordinary delivery
resumes from each holder's anchored suffix; otherwise the entry is UNAVAILABLE
(D9) while no reachable verified holder has the frames.

**D6. Lag as source vectors.** Report per (r, s), never a scalar maximum:
the owner's owed-tail ref (D7); r's checkpoint `Through`/`Last` and holder launch;
r's RAM `Received`; first hole; frames and bytes behind; state UNKNOWN (no
checkpoint under the current lifetimes, which is never caught up), BEHIND,
CURRENT (checkpoint `Through` at or past the owed tail, with matching `Last`),
HOLE, CONFLICT, LOST, UNAVAILABLE (causes OFFLINE and RELEASED, D9) or RESYNC
(the replica is under `BASELINE_REQUIRED`, staging or replaying, D8), plus the
cause CHECKPOINT_BLOCKED when D7 refused a checkpoint. Per r, also report the selected
view: K, the highest selected slot r could install from its verified copies,
its installed P and its backing-durable cut. CURRENT for every stream is the
only zero lag. Undelivered bytes per closure are charged to the `CatchUp`
admission pool ([Admission](Admission.md)) with fair per-stream dispatch;
exhausting it throttles new grants for that closure and never drops an
obligation. A change of R is a gated membership transition: a removed replica
keeps its copies until protected release; an added one is owed every prefix from
sequence 1 only while no creator of a stream of v has released its own stream;
otherwise the same membership transition puts it under `BASELINE_REQUIRED` with
reason `ADDED_REPLICA` and it enters by staging
([Checkpoints E3](Checkpoints.md#e3-replica-policy-record-persisted-across-promotions), D8).

**D7. Quiescence and the receiver's own stream.** Without a rule, checkpoints
never settle: r1's checkpoint grows r1's stream, which r2 and r3 are then owed;
their checkpoints grow their streams, which r1 is owed, and so on, so an idle
volume never reaches all-CURRENT and every stream eventually fills. Options:
(a) keep checkpoints out of the owed set and write them only on real progress;
(b) define CURRENT modulo trailing checkpoint frames but keep them owed; (c) keep
checkpoints outside origin streams. (b) still delivers and checkpoints every
checkpoint frame, so the streams keep growing. (c) needs a new store or record
location and loses D4's reuse. **Chosen: (a)**; decided 2026-12-12 under the
owner's delegation (review round 1); the owner may override.

**Checkpoint definition (used in all three files).** Every top-level
`NormalFrontier` (kind 9) frame in an origin stream is a receiver checkpoint,
and no other use writes one there. A kind-9 frame that breaks the checkpoint
shape rules in [Normal format](Normal-format.md#async-delivery-replica-copies-and-receiver-checkpoints-r12)
is still a checkpoint for the owed-tail and budget rules, but it is invalid: r
must not write it and R15 rejects it as coverage evidence. The `Durable=0` form
with empty `Sources` is a valid checkpoint (it lets a fresh replica ask for
sequence 1) and counts for the owed-tail and budget rules like any other.

- **Owed tail.** The owed tail of s is the sequence of its last durable frame of
  any other kind (0 when there is none). r is owed s's prefix 1..owed tail.
  Checkpoint frames *inside* that prefix are delivered, because copies are
  contiguous. Checkpoint frames after the owed tail are not owed; a sender may
  send them but nothing waits for them. Discharge, CURRENT and the frames and
  bytes behind are computed against the owed tail.
- **Write rule.** r writes a new checkpoint for s only when its verified copy has
  advanced past the last checkpoint's `Through` over at least one frame that is
  not a checkpoint. The exceptions are one `Durable=0` checkpoint per (s, launch)
  so r can ask for sequence 1, and one re-assertion per new launch after re-
  verification. Ingesting only checkpoint frames never triggers a checkpoint.
  r may batch: at most one checkpoint per s per interval that R15 configures.
- **Liveness of deferred checkpoints.** A checkpoint is pending for s once r's
  verified copy has advanced past the last checkpoint's `Through` over a frame
  that is not a checkpoint (or a `Durable=0` or per-launch checkpoint is due). A
  pending checkpoint is written by the end of the next interval, unless it is
  CHECKPOINT_BLOCKED. A blocked one stays pending and is written as soon as the
  next own-stream instance gives a fresh budget. Batching may coalesce several advances into one
  checkpoint but may not drop one.
- **Amplification.** In steady state each frame that is not a checkpoint can
  cause up to |R|-1 checkpoints per interval (one at each other replica), and
  each of those becomes owed to |R|-1 peers once its own stream next writes such
  a frame. This is bounded, coalesced by batching and settles as above; R15
  picks the interval with it in mind.
- **Why it settles.** With no new client work, each stream holds a fixed finite
  set of non-checkpoint frames. Every checkpoint needs a copy to advance over
  one of them, so only finitely many checkpoints are written, and none of them
  creates an obligation. All obligations then discharge and writing stops.
  r's own `OriginOpen` is owed and causes one checkpoint at each other replica,
  which is itself a checkpoint and stops there.
- **Checkpoint budget per own-stream instance.** Checkpoints and origin work
  share one own-stream instance, so checkpoints get their own ceiling (option
  (b) of review round 2, decided 2026-12-12 under the owner's delegation; the
  owner may override). In each instance of r's own stream, checkpoint frames
  number at most **X = 512 frames** and total at most **Y = 8 MiB**, one eighth
  of the 4096-frame / 64 MiB instance cap. If an own stream is opened with a
  smaller configured limit, X and Y are one eighth of that limit (rounded down,
  at least one frame). A checkpoint that would exceed X or Y
  is refused and writes nothing. Ingest into the `replica-v3/` copies continues,
  the sending duty stays, and lag stays at the last durable checkpoint with cause
  CHECKPOINT_BLOCKED, charged to `CatchUp` like any other lag. The block lasts
  until a new own-stream instance exists (R13 rollover); each new instance gets
  a fresh budget. An `8r3` release reclaims only closed segments, so it cannot
  lower the open instance's checkpoint count.
  **Property.** In every own-stream instance, frames other than checkpoints
  (`OriginOpen`/`OriginSeal`, fragments, choices, results, barriers, A's grants
  and selections, M's acceptances) can always use at least cap - X = 3584
  frames and cap - Y = 56 MiB, and such a frame is refused only at the
  instance's hard cap. The budget is a ceiling for checkpoints, not a
  reservation taken from origin work.
  **Why one eighth.** A checkpoint is roughly 1.7 KiB (a 172-byte creator prefix,
  four selected cuts and one `SourceCoverage`), so 512 of them use under 1 MiB
  and the frame ceiling binds; Y is a loose backstop. With three or four nodes a
  receiver writes about three checkpoints per interval of steady progress, so
  512 frames last roughly 170 busy intervals before blocking. R13 rollover
  (merged) then opens a new instance with a fresh budget, while origin work
  keeps seven eighths of every instance. One quarter would take too much from origin work;
  one sixteenth would block after roughly 85 intervals.

**D8. Release and anchored suffix (RC05 addendum, 2026-12-12).** Decided
2026-12-12 under the owner's delegation; the owner may override. Full rules are
[Checkpoints E1–E5](Checkpoints.md#release-anchored-suffix-resync-and-closure-layout-rc05-addendum).
A holder releases a prefix of a stream only by a durable `SourceRelease` frame
in its own stream, after a fresh all-category lease (union of floors, never a
minimum over replica checkpoints), and only after every replica whose policy is
`INCREMENTAL` has discharged the holder's stream through that release frame. The
release frame is owed like any other non-checkpoint frame. Delivery effects:

- The owed set is unchanged (D1). The sender (R16) scans from the holder's
  anchor, not from sequence 1; frames below it are served by another holder or
  by staging.
- A trimmed prefix is never reported as HOLE or CONFLICT (R20): `Derive` takes
  each holder's anchor as a retained base. A replica checkpoint at or above an
  anchor's `first-1` is unaffected by the trim.
- A replica under `BASELINE_REQUIRED` is owed each stream only from its policy's
  suffix start. At install r seals its old copy's open instance and writes a
  RESYNC anchor; the old frames stay a sealed lower run that the anchored opener
  accepts and that r's own later `SourceRelease` may reclaim without a new anchor
  ([Checkpoints E2](Checkpoints.md#e2-source-release-record-and-stream-anchor)). It reports lag state RESYNC (staging or
  replaying) until every stream is CURRENT, then A records `RESYNC_COMPLETE`.

**D9. Holder survey for UNAVAILABLE (RC05 addendum, 2026-12-12).** Decided
2026-12-12 under the owner's delegation; the owner may override. `Derive` gets a
survey input: per stream s, one `Holder{Launch, Anchor, Through, Last,
Reachable}` per node other than r with a verifiable durable prefix of s: the
creator from its own verified source (`Durable` messages or local open), and
each replica from its current-lifetime checkpoint. `Anchor` comes from the holder's newest
verified `SourceRelease` (or RESYNC anchor) for s, else 1. `Reachable` is true
only when the holder is the deriving node or has a READY session with the
deriving node observed within the current interval; a stale observation is
unreachable. Reachability is the holder's, never r's: a partitioned receiver
whose holders are up reads BEHIND (its stale checkpoint shows the lag), not
UNAVAILABLE. A holder can serve n when
`Anchor <= n <= Through` and it is reachable.

For an entry (r, s) that would be BEHIND or HOLE at need n = t+1: UNAVAILABLE
when no holder can serve n, with cause OFFLINE when some unreachable holder has
`Anchor <= n <= Through`, or RELEASED when the creator is surveyed and it and every other surveyed holder
have `Anchor > n` (any other case is OFFLINE).
UNKNOWN, CURRENT, CONFLICT and LOST are not changed by the survey. RELEASED
while r is `INCREMENTAL` is impossible by D8 and the added-replica rule of
[Checkpoints E3](Checkpoints.md#e3-replica-policy-record-persisted-across-promotions)
(a creator releases only through every `INCREMENTAL` replica's checkpoint, and a
replica added after a creator's release enters under `BASELINE_REQUIRED`); seeing it is an invariant failure
that gates the closure. The survey is an observation: it never discharges,
releases, decides a slot or chooses a recovery source, and holders not reported
count as absent, so it can only make lag look worse.

Coverage of the 5r3 clauses:

| 5r3 clause (source) | Mechanism |
|---|---|
| Mandatory, persistent, retryable delivery including metadata (5r3; Architecture) | D1 owed set derived from durable streams (D2), every frame kind included |
| Offline replicas keep catch-up obligations (Architecture) | D2 derivation has no expiry; D6 throttling |
| Outside origin does not silently become a replica (`:33-34`) | D2: the origin owns and sends its stream; R(v) comes only from authority |
| Track every durable origin source (5r3) | D1 inventory of all streams of S for v; D6 per-stream vector |
| Track selected global history (5r3) | D1 install rule; D6 selected view (K, installable, P) |
| Disconnect backlog (5r3) | D5 resume at `Through+1`; D6 frames/bytes behind |
| Checkpoints (5r3); per-source received/durable/selected/installed coverage and holes (`:397-398`) | D4 receiver checkpoint; D5 HOLE; D6 |
| RAM receipt never authorizes trimming (5r3; `:400-401`; Journal storage) | Discharge rule; discharge is not release |
| Reconnect sends exact original frames (`:398-399`) | D2 durable-only, byte-exact forwarding; D5 |
| Unknown suffix/base: pinned verified checkpoint, private gated destination (`:399-400`) | D5 reference to the checkpoint-resynchronization transition (`8r3`, R15) |
| Missing progress record is unknown (Journal storage) | D6 UNKNOWN state |
| Duplicate or conflicting bytes (`:61`, `:348`) | D5 table |
| Missing coverage throttles admission; slow replica backpressures (`:403`; the resource paragraph that follows this addendum) | D6 `CatchUp` charge |
| Delivery settles on an idle volume; checkpoints use at most X = 512 frames / Y = 8 MiB of each own-stream instance, so origin frames always keep cap - X / cap - Y and are refused only at the hard cap | D7 owed tail, write rule, liveness, checkpoint budget |
| Replica copy usable as recovery source (dz3 `AsyncPersist`) | D3 copies plus `SourceCoverage` |

Model check: [AllOrigin.tla](../../spec/tla/AllOrigin.tla) abstracts delivery as
`AsyncPersist(i,"C")`. Among other guards (it is enabled only for node C, only
while a transition or loss is in progress and before activation), it requires
that some durable holder has the complete fragment (`HasSource(i,3)`). That
necessary condition is D2's durable-only rule, and C's copy then
counts toward `AllSources` and `EquivalentSource`, which is D3. The model has no
per-stream prefixes, holes, duplicates, checkpoints or lag, so D4-D7 are not
model-checked; R14-R16 tests carry them. None of the traces below changes:
replica copies add coverage and never decide a slot.

### Async delivery wiring (R21)

Status: task `7z4`, 2026-12-17, off by default. Paul allowed R21 to start
before zq3 completes ([Direction](../Direction.md) item 3) on three
conditions: everything new is off, the single-node path zq3 tests does not
change, and no lab use. Decisions below are the defaults under Paul's standing
rule (fail closed, smallest scope, feature deferred).

- **Daemon side.** `normalnode.ReplicationConfig.Delivery`
  (`DeliveryOptions`, nil by default) starts the R16 sender
  (`delivery.Sender`) for one volume when `Start` runs, bound to this
  lifetime's launch. It needs `Enabled`; set without it, or with an invalid
  sender configuration, `Start` fails closed and releases the lifetime. The
  loop runs one `Pass` every `Interval` (default 1 s), each under its own
  `PassTimeout` deadline (default the interval), as R16's note asks: a hung
  peer delays only its pass, and `Close` cancels the pass in flight, waits
  for the loop and ends every session. Both hold only for a `Dial` and `Peer`
  that honor their context; R16 also requires them to have their own I/O
  timeouts, because `Close` waits for the pass with no further bound.
  Forward-progress floor (review round 2 default: documented, not
  enforced, since the cost depends on the peers): `PassTimeout` must exceed
  the time to open the sessions plus send one `Batch`; below it every pass
  is cut or ends with replicas disconnected and delivery never advances,
  which shows as BEHIND and never converged. A pass is cut only when it
  failed after its own deadline expired (the pass context's error, not the
  error's text): a held source whose own I/O returns a wrapped
  `DeadlineExceeded` before that is a local failure and stops the loop. A
  pass cut by its deadline is retried on the next tick, never counts as
  converged and is counted (`CutPasses`, `LastPassCut`; its lag entries are
  then those of an earlier pass). Only a local journal read failure, which
  R16 returns, stops the loop; it is not restarted (fail closed), the
  observation reports it as `Stopped` and no longer reads as converged. A
  pass ended by `Close` is neither cut nor a stop.
- **Unready nodes.** The loop starts before the installed authority is
  loaded and runs whether or not the node is READY or has an authority. It
  sends only durable frames of held streams; authority is enforced by the
  normal-role transport authorizer of the sessions `Dial` opens and by each
  R15 receiver (which refuses a forwarder, origin or receiver outside the
  installed authority). Gating the loop on READY is deferred. Obligations are never
  stored by the loop: each pass recomputes them from the held journals and
  the replicas' durable checkpoints.
- **Inputs are supplied by the caller.** `Replicas` (the current lifetimes of
  R(v) other than this node; the sender never delivers to itself), `Held`
  (the durable streams this node sends), `Dial` (one authenticated session
  per replica lifetime) and `Credits` (the `CatchUp` pool). No transport
  `Dialer` over the normal 3.0 socket exists yet, and the R15 receiver is not
  started by the node: its ingest belongs to whoever terminates replica
  sessions. `daemoncli` (including `replication-serve`) sets no `Delivery`,
  so no daemon command runs the loop yet; that is R22/W1 work.
- **Lag observation.** `Node.DeliveryObservation` returns a copy of the last
  finished pass (D6 vector per (replica lifetime, held stream), passes,
  disconnected lifetimes, throttled and released counts, converged, stopped).
  It never waits for peer I/O. `Node.AdminReplicationLag` is the admin hook:
  given to `admin.Config.ReplicationLag` (nil by default) it serves the
  Read-level `replication-lag` operation ([Administration](Administration.md#replication-lag-r21)).
  Converged (every entry CURRENT, nothing owed) is the only zero lag.
  CURRENT and converged are durable checkpoint facts, not liveness: the
  sender keeps an open session and asks no PROGRESS for a pair that was
  CURRENT at the present owed tail, so a replica that goes away after
  reaching CURRENT keeps reading CURRENT until something new is owed to it.
  `Disconnected` lists only the sessions that failed or could not be opened
  in the last uncut pass.
- **admin1.0 framing, not the normal3 observation.** The plan named the
  normal3 admin observation (`version:3`, one frontier record,
  [Normal format](Normal-format.md#transport-and-observation-seams)). That
  object carries one complete `NormalFrontier` and no per-(replica, stream)
  vector, and the admin1.0 socket accepts no version-3 request. Default
  (smallest scope): the D6 vector is served as a new admin1.0 Read operation
  with its own JSON object; the normal3 observation stays representation
  only. One reply holds roughly 35-40 (replica, stream) entries before the
  16 KiB admin frame refuses it; paging is deferred until held streams grow
  past that.

Verification (in-process, not on the lab): a node whose replica is offline
while its origin appends reports that replica disconnected and the lag
nonzero; after the replica rejoins, the running loop catches it up and the
lag read through a real admin socket is CURRENT with zero frames and bytes
behind for every pair. Further tests pin the default (no loop, no
observation, lag unavailable) and the start refusals. A held-journal read
that fails with a non-context error stops the loop (passes stop, `Stopped`
set, not converged in the observation and the admin reply). A read blocked
until the pass deadline cuts passes that are retried (not stopped, not
converged, counted) and converge once it unblocks; with `PassTimeout` zero
the cut comes after about one interval. A source error wrapping
`DeadlineExceeded` before the deadline stops the loop. `Close` during a
blocked pass (signalled from inside the read) records no stop. A dial that hangs until its context ends is ended by
the pass deadline as a disconnected replica (the pass itself finishes, so
this is not the cut-pass path) and does not block `Close`. The loop runs
without an installed authority, observations are copies, and every state
and cause has its admin name (an unnamed state reads UNKNOWN).

Race record of the first submission (task 445 rule; superseded by review
round 1's record below): commit `fc068b71a433b6ddd9ca6d542ac1c97399fdcf27`,
`GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race -count=1 -p 2 -timeout 55m` over
29 packages (`internal/admin`, `internal/normalnode` and every package that
imports either, including through tests: `cmd/{hfs-controlled-runtime,hfs-lab,
hfs-retained9p-operator,hfs-runtime-prep,hfs-smoke-driver,homelabfs}`,
`internal/admin/emergencyadmin`, `checkpoint/closure`, `controlledruntime`,
`daemoncli`, `emergency/{activation,admit,exit,gate,local,registry}`,
`journal/emergency`, `labrunner`, `metrics`, `recovery/{evidence,fullrestart,loss}`,
`replication/simtest`, `retained9plab`, `runtimeprep`,
`snapshot/{barrier,restore}`), 2026-12-17 04:13:59-04:41:11Z, wall 27 min 12 s,
cloud container (4 CPUs): **all pass** (slowest: `replication/simtest` 1501 s,
`controlledruntime` 875 s).

Race record of review round 1 (task 445 rule): commit
`9a4f6155137d3d9397615fda781ea9e95b98f51a`, the same command and the same 29
packages, 2026-12-17 05:06:10-05:33:15Z, wall 27 min 5 s, cloud container
(4 CPUs): **all pass** (`replication/simtest` 1522 s, `controlledruntime`
891 s, `normalnode` 4.3 s, `admin` 3.2 s).

Race record of review round 2 (task 445 rule): commit
`81b1d37766518540a69db730100e53752af4fd01`, the same command and the same 29
packages, 2026-12-17 06:06:25-06:33:37Z, wall 27 min 12 s, cloud container
(4 CPUs): **all pass** (`replication/simtest` 1559 s, `controlledruntime`
942 s, `normalnode` 5.8 s, `admin` 3.2 s). Before it,
`GOMEMLIMIT=3GiB go test -race -count=30 -run 'TestDelivery|TestAdminLag'
./internal/normalnode/` passed 30/30 (also 30/30 with `GOMAXPROCS=1`).

### Readiness gating (R22)

Status: task `8z4`, 2026-12-17, off by default. Paul allowed R22 to start
before zq3 completes ([Direction](../Direction.md) item 3) on the terms of
R20 and R21: everything new is off, the single-node path zq3 tests does not
change, and no lab use. Decisions below are the defaults under Paul's
standing rule (fail closed, smallest scope, feature deferred).

- **Gate.** `normalnode.ReplicationConfig.Readiness` (`ReadinessOptions`,
  nil by default, needs `Enabled`) attaches a `ReadinessGate` to the
  lifetime's `Replication`. It holds one `recovery.Status` per closure
  ([Takeover R17](Takeover.md#restart-phases-and-readiness-mapping-g-05)),
  reported by the restart driver (`ReadinessGate.Report`, or `RunRecovery`,
  which steps a `recovery.Machine` and reports every status before the next
  step). With a gate, `Replication.Ready` also requires the installed
  closure to be ServingReady (`ErrNotServingReady`, which wraps
  `ErrNotReady`), so every inbound admission (REQUEST, DATA, DURABLE,
  PUBLISHED), A's gated reads and the new `LocalGate` refuse anything else.
- **Fail closed.** A closure with no reported status is not ServingReady:
  a node that starts with the gate serves nothing until its driver reports
  SERVING (W1 wires the driver). A status outside the defined phases and
  holds is refused and forgets the closure's earlier status, so it reads
  unknown, never stale. `recovery.Status.Readiness` now maps such a status
  (phase 0 or beyond SERVING, hold beyond QUARANTINED) to neither
  RecoveryReady nor ServingReady, `RECOVERING` / `unknown-status`; before
  R22 an undefined hold with phase SERVING read ServingReady (red first in
  `TestReadinessUnknownStatusFailsClosed`). A node with no closure at all
  summarizes `RECOVERING`, never `SERVING`.
- **Local frontend.** `LocalGate` admits this node's own work: the local
  origin's `Submit` and `HandleGrant` and the outgoing reads to A, each only
  while `Ready` holds at the call. It implements `allorigin.Origin` and
  `allorigin.Reads`, so the all-origin adapter takes it in place of the raw
  origin and read path. Admission is checked once per call, as `GatedReads`
  does; work admitted before the gate closes is not recalled (no drain).
- **A does not wait for B.** With a gate, A's READY dependency set is empty:
  remote O+A completions need no B ([Session establishment](#session-establishment-and-reconnect):
  "B can remain unavailable under its old binding"; Cluster-and-ownership.md).
  `Replication.OwnerOriginReady` is the separate owner-origin gate (serving
  admitted and a READY session with B). Owner-origin writes are not wired
  (R20: no O = A loopback), so it is observed only. Without a gate, A still
  needs B exactly as before (`TestWithoutReadinessGateANeedsB`). The origin
  is still built on the first READY session with its memory recipient M (A,
  or B for O = A); R22 split that from the dependency set.
- **fsservice unchanged.** The plan named `internal/fsservice/status.go`.
  fsservice is the single-node service zq3 tests, and the all-origin path
  does not run a `Service` (G-07: the non-owner role is thin), so the gate
  sits in `normalnode` (`Replication.Ready`, `LocalGate`) instead. Default:
  no fsservice change.
- **Per closure, not per volume.** The plan says "per volume"; readiness is
  kept per closure, as R17 defines it (Alive per process, the other two per
  closure). A volume belongs to exactly one closure, so a volume's value is
  its closure's row ([Takeover R17](Takeover.md#restart-phases-and-readiness-mapping-g-05)).
- **An authority change forgets the status (review round 1, B1).** Any
  `Install` other than the identical authority (a new A or B incarnation, a
  new recovery generation, anything else in it), the first install included,
  forgets the gate's status of the previously installed closure and of the
  new one before the authority changes. The closure then reads unknown and
  admits nothing, even with sessions READY under the new authority, until
  the driver reports again (Takeover.md, R17: all closure gates close when
  the A incarnation change becomes known; resume only through `er3`).
  Default taken: forgetting on change rather than keying statuses by
  authority hash, because it needs no hash in `Report` and fails closed for
  every change. Re-installing the identical authority keeps the status.
  Limit: a report still in flight from a driver of the old authority can
  land after the forget, so the driver must stop before an install (W1).
  **Closed by W1 (`zz4`):** statuses are now keyed to the authority hash and
  `Replication.ReportReadiness` refuses any other hash under Install's lock
  ([W1 wiring](#w1-wiring-first-slice)).
  Before the fix, the reviewer's scenario (A restarts, a new authority
  naming it is installed, C opens a READY session with the new A) left C
  SERVING and admitted with no new report; red first in
  `TestNewAuthorityForgetsServingStatus` ("C's closure kept
  {... Phase:SERVING ...} under the new authority").
- **Admin observation.** `admin.Config.Readiness` (nil by default; then
  `readiness` is an unrecognized operation, denied and audited as before)
  serves `Node.AdminReadiness` as a Read-level `readiness` operation, in the
  style of R21's lag reply ([Administration](Administration.md#readiness-r22)).
- **Replica restart.** CATCHING_UP never gates serving. `Node.SetDeliveryReplicas`
  installs a restarted replica's new lifetime on the R21 loop (it fails when
  delivery is off); W1 calls it from the installed authority.
- **Not done (W1 and later).** No daemon command sets `Readiness`, runs a
  restart driver or gives the admin hook. `LocalGate` is not on a mounted
  frontend. When A's incarnation changes, a remote node's own status stays
  SERVING only until the new authority is installed there: while it runs
  under the old authority its session with A is gone and it admits nothing
  (`serving_admitted` false), and the install forgets the status (above).
  Nothing yet tells a node's driver that A changed before that install.
- **First start (default taken under Paul's standing rule, observer,
  2026-12-17).** First-start readiness is undefined with the gate on, and
  it fails closed: a closure with no reported status stays RECOVERING and
  serves nothing. W1 (`zz4`) settles it first: the spec's initial formation
  if one exists, otherwise an explicit, recorded one-time initialisation
  with every configured member present and proven empty, never inferred
  from missing or unreadable state. **W1 (review round 1):** no spec defines
  initial formation; the recorded initialisation is implemented, but
  without authenticated attestations and receipts it never reports
  SERVING, so a gated first start stays fail closed
  ([First-start formation](#first-start-formation-w1)).

7r3 acceptance in sim (`TestR22ReadinessAcceptance`, 6 seeds, roles rotated
over the machines; `internal/normalnode`): three nodes on the R11 role
wiring (A's real Machine, committed view, memory recipient and read server;
real origins on B and C) with a gate on each and each frontend behind its
`LocalGate`. At every reported phase the test probes `Ready`, the local
`Submit`, `HandleGrant` and reads, and on A a peer's read:

- fresh start: with sessions READY, nothing is admitted on any node before
  its closure is SERVING; then B and C write and read;
- O restart (C, origin-only, a new incarnation continuing its journal):
  A refuses the successor's session before INSTALLING, where it is
  installed (as R19 does); nothing is admitted on C before SERVING while a
  concurrent reader keeps trying (0 early admissions); B writes and reads
  at every phase; afterwards C's old lifetime is not permitted at A and C
  writes and reads again;
- B restart: B ends in `WAITING(partner-transition)` (ScopeOf), A refuses
  its successor (fr3 is not implemented), A stays Ready, `OwnerOriginReady`
  refuses, and C's remote O+A write and read complete; A's admin row is
  `SERVING`, `serving_admitted` true, `owner_origin_ready` false;
- A restart: the new A ends in `WAITING(sequencer-transition)`, C cannot
  negotiate with it, and no node admits a read or a write;
- new authority (standing in for `er3`'s install, which is not
  implemented): a new authority naming the new A and B is installed on
  every node; no status survives, so with every session READY under it
  nothing is admitted until each node reports SERVING again, and then B
  and C write and read through the new A (whose committed view starts at
  an empty baseline, so only new names are read).

`TestR22ReplicaRestartCatchesUpWithoutGatingServing` restarts a replica on
its crashed disk as a new incarnation: it is ServingReady (admin reason
`catch-up`) while the R21 loop still owes it frames; after
`SetDeliveryReplicas` the loop catches it up and admin lag returns to zero
for the new lifetime. The R19 restart machine itself is covered by
`internal/recovery` (`TestRestartBetweenEveryPhase`); the acceptance drives
the R17 phase order through `RunRecovery` with nothing in flight at the
restart. Mutants killed: no ServingReady check, `LocalGate` reads unchecked
(also by the concurrent reader alone, whose reads go to a counter behind
its own `LocalGate`), A keeping B as a dependency, `OwnerOriginReady`
without B; after review round 1 also no forget on an authority change
(the B1 test, the acceptance's new-authority step and
`TestReinstallKeepsStatusOnlyForIdenticalAuthority`) and a forget on an
identical re-install; after review round 2 also M4, no forget of the
previously installed closure (`TestNewClosureForgetsPreviousClosureStatus`:
an install with a different closure leaves the old closure unknown and
neither `Statuses()` nor the admin reply lists it or anything as SERVING;
with M4 applied it fails with "role 0 kept the previous closure's status
{... Phase:SERVING ...}").

The race record below is of the first submission (superseded by review
round 1's record after it).

Race record (task 445 rule): commit
`3c2d14f5573eac4d4e13b4d3d7f778dbe6df9f80`,
`GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race -count=1 -p 2 -timeout 55m` over
32 packages (`internal/admin`, `internal/normalnode`, `internal/recovery`
and every package that imports any of them, including through tests:
`cmd/{hfs-controlled-runtime,hfs-lab,hfs-retained9p-operator,hfs-runtime-prep,hfs-smoke-driver,homelabfs}`,
`internal/admin/emergencyadmin`, `checkpoint/closure`, `controlledruntime`,
`daemoncli`, `emergency/{activation,admit,exit,gate,local,registry}`,
`journal/emergency`, `labrunner`, `metrics`,
`recovery/{evidence,fullrestart,loss,rejoin,selection}`,
`replication/simtest`, `retained9plab`, `runtimeprep`,
`snapshot/{barrier,restore}`), 2026-12-17 06:54:16-07:25:59Z, wall 31 min
43 s, cloud container (4 CPUs): **all pass** (`replication/simtest` 1745 s,
`controlledruntime` 1002 s, `normalnode` 18.8 s, `admin` 3.2 s, `recovery`
2.4 s). Lint: `go vet ./...` and staticcheck 2026.1 on the changed packages
clean; golangci-lint not run (the installed binary is built with go1.25 and
refuses this go1.26 module).

Race record of review round 1 (task 445 rule): commit
`f66401071a587f5b0d21619213903169b7fd8020`, the same command and the same 32
packages, 2026-12-17 07:51:11-08:22:19Z, wall 31 min 8 s, cloud container
(4 CPUs): **all pass** (`replication/simtest` 1764 s, `controlledruntime`
1033 s, `normalnode` 19.8 s, `admin` 3.2 s, `recovery` 2.5 s). Staticcheck
2026.1 on the changed packages clean.

Race record of review round 2 (test-only change, as the review asked):
commit `7ef6a1f5affcf428a0b4d56c318da88e4155c93b`,
`GOMEMLIMIT=3GiB go test -race -count=1 -timeout 30m ./internal/normalnode/
./internal/admin/`, 2026-12-17 08:32:36-08:32:56Z, cloud container `vm`
(4 CPUs): **all pass** (`normalnode` 18.0 s, `admin` 3.2 s).

### W1 wiring (first slice)

Status: task `zz4`, 2026-12-17, off by default. Paul allowed W1 to start
before zq3 completes ([Direction](../Direction.md) item 3) on the R20-R22
terms: everything new is off by default, no lab use, T5/d45 keep priority,
and the pinned zq3 and d45 candidates do not pick it up. Because W1 reaches
the node and admin code, it carries an explicit default-path proof (below)
for its own reviewer. Decisions are the defaults under Paul's standing rule
(fail closed, smallest scope, feature deferred). Untouched by this slice:
`internal/fsservice`, `internal/daemoncli`, `cmd/`, `internal/viewcontrol`,
`internal/controlledruntime`, `internal/guestbridge` and
`internal/replication` (the plan needs none of the guarded three).
`internal/recovery` changes in comments only (`transition/doc.go`,
`transition/status.go`).

#### First-start formation (W1)

No spec defines the initial formation of a volume, so the narrowest rule
was taken (`internal/normalnode/formation.go`): a closure may reach
SERVING on its first start only through an explicit, recorded one-time
initialisation with every configured member present and proven empty.
It needs readiness gating; without it every step refuses with
readiness-off and writes nothing.

**Superseded by z45 ([Authenticated formation](#authenticated-formation-w1-z45)):
a fully authenticated formation now reports SERVING; everything else stays
fail closed.** The zz4 text follows as history. zz4's slice recorded the
initialisation but never reported SERVING; a gated first start stayed fail
closed (RECOVERING, `unknown-status`). Review
round 1 (B1) showed why: attestations and receipts carry no proof of
origin. A receipt is computable from the manifest, and an attestation names
only public values, so a member that lost its disk could fabricate its
peers' attestations and receipts and re-form alone. When a commit still
reported SERVING, that member reached ServingReady, and a re-formed
sequencer was fully `Ready`: a lost disk looked like a new volume. The
orchestrator's default (b) applies. The codebase has no node signing key,
and collecting each peer's prepared record over an authenticated session
would need a new control message (codec work, excluded by Direction item 1).
So no unauthenticated path to SERVING is shipped. Treating the operator as
the trust boundary is not accepted.

- **Members** are the installed authority's `Admitted` set; A's and B's
  members must be the authority's launches.
- **Proven empty** (`FormationAttest`, writes nothing): the control root
  has no `formation-v1` entry at all (a leftover temporary file refuses
  too) and `incarnations/` lists exactly the current incarnation, so this
  lifetime is the node's first. Missing or unreadable evidence refuses;
  only this positive proof admits. This is local evidence only: a wiped
  disk passes it, which is why it can never be enough on its own.
- **Steps, carried by the operator** (zz4; z45 adds the authenticated votes
  below). `NewFormationManifest` takes one
  attestation per member under a fresh formation UUID. `FormationPrepare`
  re-proves emptiness, records `formation-v1/<cluster>/prepared.json` once
  (exclusive link of a synced 0600 file, directory synced) and returns a
  receipt (formation, launch, manifest SHA-256). `FormationCommit` checks
  this lifetime's prepared manifest and exactly one receipt of it per member
  by its manifest launch. **It records nothing** (review round 2, B1: no
  unmarked `committed.json` that a later slice could take as proof) and
  reports no readiness. No protocol message is added.
- **Scheme.** zz4 wrote `prepared.json` as `{"scheme":"unauthenticated-v1",
  "manifest":...}`; z45 writes `"authenticated-v1"`. Every reader must check
  the scheme:
  `FormationCommit` refuses a record of any other scheme or with unknown
  fields.
- **Records of the scheme `unauthenticated-v1` prove nothing.** They are
  never evidence of formation for readiness, for a restart, or for a later
  authenticated formation. A later formation uses a new scheme and treats
  these records only as "not empty" (fail closed): a node holding one
  cannot attest or prepare again.
- **What the local record holds.** A member's `prepared.json` refuses a
  second attestation and preparation on that member, and a restart is never
  a first start (the manifest names the launches at formation). It proves
  nothing about the other members: receipts are unauthenticated. A
  repeated commit only re-checks.
- **Not done.** (The authenticated formation is done by z45; the recovery
  of a half-formed group by 055, [below](#half-formed-group-recovery-w1-055).)
  No daemon command or admin control exposes the steps. Still fail closed: a
  member that restarts after A committed but before its own commit (A
  recorded `committed.json`, so the recovery refuses; no restart driver
  runs in the daemon).

Tests (`internal/normalnode/formation_test.go` and
`formation_forged_test.go`, three real nodes on their own control
directories):
- the review's two probes, `TestFormationForgedReceiptsLostMember` and
  `TestFormationForgedReceiptsLostSequencer`. Red first: both failed with
  the lost member ServingReady after a forged commit returned nil. zz4 had
  them assert that the forged commit was accepted (the receipts being
  unauthenticated); z45 turned them into refusals (red first: both failed
  with "forged commit not refused: <nil>");
- `TestFormationFreshStartRecordsButStaysClosed` (the only record is
  `prepared.json`, of scheme `authenticated-v1` since z45, and no member
  serves before its commit);
- `TestFormationRestartAfterFormationStaysClosed` (the review round 2
  restart probe: a formed member restarted on its own disk stays closed)
  and `TestFormationPreparedSchemeChecked` (a record of another or an empty
  scheme, without the scheme key or with an unknown field refuses the
  commit);
- `TestFormationCommitNeedsThePreparedManifest` (review round 3, N2: a
  complete commit of a manifest this node never prepared, same members,
  another formation UUID, is refused);
- `TestFormationLostMemberDoesNotReachServing`;
- `TestFormationPartlyInitialisedGroupDoesNotReachServing`;
- `TestFormationSecondInitialisationRefused`;
- `TestFormationOffWithoutReadiness` and `TestFormationManifestChecks`;
- one test per review mutant: `TestFormationEarlierLifetimeIsNotEmpty`
  (M3), `TestFormationPrepareNeedsThisLifetime` (M4) and
  `TestFormationCommitNeedsExactReceipts` (M8).

Mutants killed: `complete()` always admitting; `empty()` always admitting;
M3, M4 and M8; and a commit that reports SERVING again (the two probes, the
fresh-start test and the second-initialisation test). Round 2: MC2 retargeted
at the only remaining record (`Start` reports SERVING when `prepared.json`
exists) is killed by the restart test; `prepared()` without its scheme check
by `TestFormationPreparedSchemeChecked`; a prepare that writes no scheme by
seven formation tests. M5 no longer applies: there is no commit record.
Round 3: MunknownField (no `DisallowUnknownFields`) and MnoDecodeCheck (the
decode error ignored) are killed by the unknown-field case of
`TestFormationPreparedSchemeChecked`, and MnoManifestCmp (no comparison
with the prepared manifest) by `TestFormationCommitNeedsThePreparedManifest`.

#### Authenticated formation (W1, z45)

Task z45 (2026-12-17, observer decision under Paul's standing rule: may
start before zq3 on zz4's terms, off by default, no lab use; this one
control message was an explicit exception to the 2026-12-14 Direction
item 1, and the current Direction item 5 names it as its exception). A fully
authenticated formation now reports SERVING; everything else is refused
and reports nothing.

**Proof of origin: the authenticated session, not a key.** The codebase has
no node identity key, signing helper or key store; `cluster` node identity is
admission metadata (Configuration.md). A key a member generates for itself
proves nothing, since a member that lost its disk generates one for its
forged peers too, and binding keys to members would need new key
distribution. The one existing anchor is the transport session: the
registry's pinned addresses, the 3.0 handshake and the Authorizer's
installed expectations (A and B from the authority, A's first-seen pin of
other members) bind each session to one peer launch, and the codec and
Authorizer bind every control header's `Sender`, `Receiver` and `Session` to
that session. So the committing node collects each peer's preparation over
those sessions, as votes, instead of operator-carried data.

**Message.** Control kind 11 `FormationVote{Formation uuid, Manifest Hash,
Phase u8}` (the `HFSNCTL` 3.0 namespace after tags 1-10, which are
unchanged; `Formation` a valid UUID, `Manifest` the nonzero SHA-256 of the
manifest's JSON, `Phase` 1 or 2), Control class ([Normal format](Normal-format.md#control-bodies-r01-addendum)
kind table, [Transport](Transport.md) class table and Authorizer rules). PREPARED (1) goes from a member other than A to A; COMMITTED
(2) goes from A to a member. The Authorizer admits it without READY and
without declared roles, but only in those directions and on the sending
launch's negotiated session under the installed authority. A vote names no member: its origin is the
session's authenticated peer launch. A received vote is kept on its session
(the latest one) and ends with it.

**Steps.** As zz4 (attest, manifest, prepare), plus:

1. `FormationPrepare` records `prepared.json` with scheme
   `authenticated-v1`.
2. `FormationAnnounce` on every member other than A sends A a PREPARED vote
   of the manifest this lifetime prepared (formation UUID and manifest
   SHA-256) over its session with A's installed launch.
3. `FormationCommit` on A checks, as before, its own record (this scheme,
   exactly this manifest, naming this lifetime) and one operator receipt per
   member, and then a PREPARED vote of this manifest from every other
   member's exact manifest launch on a bound session. Only then does it
   report SERVING (`recovery.Serving`, under the installed authority's hash,
   through `ReportReadiness`), and it sends each other member a COMMITTED
   vote. On another member, `FormationCommit` checks its own record, the
   receipts and A's COMMITTED vote of this manifest, then reports SERVING.
   A repeated commit re-checks and re-sends.

**Fail closed.** Every refusal reports nothing and leaves the status as it
was:
- a missing peer or a partly initialised group: no complete vote set;
- a lost-disk member: the others are not empty and do not prepare again; A
  pinned its first incarnation, so its new lifetime cannot even negotiate;
- a second initialisation: preparation is refused on every formed member,
  so no vote of it can exist;
- replay: a vote counts only for the manifest whose formation UUID and hash
  it names (the manifest names every member's launch), only on the session
  it arrived on (a header naming another session is refused) and only while
  that session lives;
- mismatched authority or wrong identity: a header that is not exactly the
  session's reversed header (another sender launch or incarnation, another
  authority) is refused on arrival, and a carrier never sends a header that
  is not its session's;
- identity change: a restart ends the member's sessions, so its votes are
  gone, and its new lifetime is neither named by the manifest nor admitted
  where the authority names its old launch;
- the old scheme: a `prepared.json` of `unauthenticated-v1` (or any other
  scheme) refuses announce and commit. It is never upgraded or trusted and
  counts only as "not empty".

**What still is not durable.** SERVING lives in the lifetime's readiness gate
only; no commit record is written (since 055 `committed.json` is written
before SERVING, only to refuse a recovery, never as evidence of formation;
[below](#half-formed-group-recovery-w1-055)). A restart is never a first start and stays
RECOVERING until a restart driver exists (unchanged from zz4). A COMMITTED
vote lost with a closed session is re-sent by a repeated commit on A.

**Default path.** Every step still needs readiness gating, and only
readiness gating (`AttachReadiness`) lets the Authorizer pass votes
(`AdmitFormationVotes`, review item 8). Without it the Authorizer denies
every vote in both directions: a node never sends one, and one that arrives
on an R11 session is denied and the session closes. Replication refuses a
vote handed to it directly (`errReadinessOff`) as a second guard. The end
state matches main, where kind 11 did not decode (refused, session closed),
but the path does not: the frame now decodes and passes the codec and is
denied by the Authorizer, so the refusal is recorded with another error
text (review item 6). Nothing else changes: no state, file or goroutine is added, and
`TestW1DefaultPathUnchanged`, `TestDefaultAdminOperationSetUnchanged` and
the other default tests pass unchanged. The zq3 path (replication off) never
reaches the code.

Race run (task 445 rule): `GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race
-count=1 -timeout 60m` over the four changed packages and every package
that imports them (70 packages), on `fcccfd3` (main merged at 4f33e5d2),
2026-12-17 12:38:13-13:13:39Z: 63 passed, 6 have no tests, and
`internal/fsservice` failed once in
`TestPrivateControlNamespaceReservationAndExistingConflict` (BUSY from
`Store.Capture` at `private_namespace_test.go:56`). That code is untouched by
z45: the test captures the store while the service may still use it, and
`Capture` requires the caller to exclude all store use. It passed 10 of 10
alone under `-race`, and the whole package passed under `-race` (114.8 s) on
`adb4a42`, which adds only Markdown (it merges main at f34042bf, whose
changed files no Go file names). It is a pre-existing, load-dependent flake, recorded and
not fixed here.

**Review round (non-blocking items, both reviews PASS).** A reports SERVING
before it sends COMMITTED; a failed send now returns `ErrCommittedNotSent`,
not a refusal, and a repeated commit on A re-sends
(`TestFormationAuthenticatedCommittedNotSent`). Votes are read only under the
installed authority hash, pinned by
`TestFormationAuthenticatedVotesOnlyUnderInstalledHash` (the reviewers'
surviving mutant M8). The Authorizer admits votes only after
`AdmitFormationVotes` (`TestFormationVoteDeniedByDefault`), and its comment
now says that PREPARED is admitted from any admitted launch other than A
(membership is the formation code's check).
`TestFormationVoteControlClass` (`internal/transport`) pins the Control
class in the transport codec (the reviewers' surviving M5 there).
`TestFormationVoteControlKind` is split into the layout test and
`TestFormationVoteControlKindRefusals`.

Review-round race run: the same command over 72 packages (the changed
packages and their importers), on `9cbc108` (main merged at 4e81a38),
2026-12-17 14:31:41-15:12:33Z: 63 passed, 8 have no tests, and
`internal/normalnode` failed in one test,
`TestR22ReplicaRestartCatchesUpWithoutGatingServing`. That failure is a data race
in test-only fixture code that z45 does not touch: the test writes
`f.replicas` (`r22_replica_sim_test.go:34`) while the delivery goroutine
reads it in `deliveryFixture.dial` (`delivery_test.go:236`) with no lock.
It fails 2 of 20 runs under `-race` both on this branch and on unmodified
origin/main 83a79eb. The rest of `internal/normalnode` passed under `-race`
with that one test skipped. It is recorded here, not fixed, because the fix
is outside the review items.
`TestFormationAuthenticatedVoteNeedsReadiness` now expects the Authorizer's
refusal on send and on arrival.

Tests (red first: the two forged probes failed with "forged commit not
refused: <nil>"):
- `TestFormationForgedReceiptsLostMember` and `...LostSequencer` now see the
  forgery refused;
- `TestFormationAuthenticatedFreshGroupServes` (three real nodes on normal
  socket sessions A-B and C-A reach SERVING; the admin projection reads
  SERVING);
- `TestFormationAuthenticatedPartlyInitialisedNeverServes`,
  `...SecondInitialisationNeverServes`, `...ReplayRefused`,
  `...WrongIdentityRefused`, `...IdentityChangeRefused`,
  `...LostMemberCannotVote`, `...CommitOnlyFromSequencer` and
  `...VoteNeedsReadiness`; `TestFormationPreparedSchemeChecked` gained the
  old scheme and the announce refusal;
- `TestFormationVoteControlKind` (`internal/journal/record`: the byte layout
  built independently, phase and zero-field refusals) and
  `TestFormationVoteRules` (`internal/replication/authz`: directions,
  header, session and class).

Changed zz4 tests (none deleted): the formation group now runs normal
endpoints and carriers with sessions A-B and C-A; `form()` announces and
commits A first; `TestFormationFreshStartRecordsButStaysClosed` stops before
the commit (it formed completely and expected no SERVING);
`TestFormationSecondInitialisationRefused` expects the first formation still
serving after the refused second one; `TestFormationPreparedSchemeChecked`
forms the group first and expects `authenticated-v1`.

Mutants, each killed: the vote check always admitting; A skipping one
member; the vote compare ignoring the formation UUID, the hash or the phase;
a member taking COMMITTED from any peer; SERVING reported before the checks;
the arrival header check dropped, or only its sender part dropped; the
scheme check dropped; an announce without a prepared record; votes kept
without gating; the old scheme written; the Authorizer admitting any
direction; the codec admitting any phase or a zero formation or hash; the
vote left out of the transport codec's or the carrier's Control class. One
mutant is equivalent and was dropped: also keying votes by node alone (the
Authorizer admits only the exact expected launch on a session).

#### Half-formed group recovery (W1, 055)

Task 055 (the y45 split's Y2, 2026-12-17; defaults taken under Paul's
standing rule, recorded here). A member that restarts between attesting
and committing leaves the group closed for good: the manifest names its old
launch, so its new lifetime cannot prepare, announce or commit, A's commit
lacks its vote, and no member can attest again (each holds `prepared.json`
or an earlier lifetime). No spec defines a recovery, so the narrowest rule
is taken: an explicit, recorded operator procedure with every member
present, fail closed, never inferred from missing or unreadable state
(`internal/normalnode/formation_recovery.go`). Like formation it needs
readiness gating, and no daemon command or admin control exposes it.

**Format change (said first).** The procedure needs proof that a member
never served by the stuck formation, and z45 wrote nothing at commit. So:
- `prepared.json` is now written with scheme `authenticated-v2`, which is
  `authenticated-v1` plus one guarantee: the member records
  `formation-v1/<cluster>/committed.json` (`{scheme, formation, manifest,
  member}`, written once like `prepared.json`) **before** it reports
  SERVING. A v2 record set without `committed.json` is therefore positive
  proof that no lifetime of this member served by it. `committed.json` is
  never evidence of formation (zz4 review round 2, B1, still holds): it only
  refuses a recovery. A repeated commit finds the identical record and goes
  on; any other record refuses.
- `authenticated-v1` records (z45) give no such proof: like
  `unauthenticated-v1` they refuse announce, commit and recovery and count
  only as "not empty". z45 never ran outside tests (off by default, no lab
  use), so no such record is known to exist.
- The manifest and the attestation gain `supersedes` (`{formation,
  manifest}`), omitted when absent, so a first-start manifest encodes and
  hashes exactly as in z45. No protocol message, codec, golden or storage
  core format changes.

**The procedure.** The operator names the stuck formation explicitly by its
UUID and manifest hash (`FormationRef`); nothing is inferred.
1. `FormationAbandon(ref)` on every member. The live formation directory
   must hold exactly `prepared.json` of that manifest (scheme v2, this
   cluster and closure, naming this node by any launch) and no
   `committed.json` or other entry. It records `abandoned.json` (`{scheme,
   formation, manifest, by}`, `by` the abandoning launch) and then renames
   the directory, intact, to `formation-v1/<cluster>.abandoned-<formation>`
   (records preserved for inspection; the one move the daemon makes). From
   then on that formation can never be announced or committed on this member.
   A repeat re-checks; a repeat after a crash between the record and the
   rename completes the rename.
2. `FormationRecoveryAttest(ref)` on every member proves it recovered from
   exactly `ref` and returns an attestation with `supersedes`. It writes
   nothing.
3. The z45 steps over those attestations: `NewFormationManifest` refuses
   mixed first-start and recovery attestations (or different recoveries);
   `FormationPrepare` of a manifest with `supersedes` re-proves the
   recovery instead of emptiness, and records `prepared.json` in a new live
   directory; announce and commit are unchanged. A member restarted during
   the recovery formation is recovered the same way (the next recovery
   supersedes the recovery formation).

**"Recovered from ref" is positive evidence only.** No live formation
directory; every entry of `formation-v1` is an abandoned formation directory
holding exactly `prepared.json` and `abandoned.json` of one v2 formation of
this cluster and closure naming this node (so no `committed.json`); the one
for `ref` matches `ref` and its members are exactly the installed Admitted
set; and every lifetime in `incarnations/` is accounted for: this node's
launch in an abandoned manifest (gated, and served by it only after a
`committed.json`, which is absent), the launch that abandoned it (gated and
named by no manifest it could commit), or the current lifetime (gated, with
no prepared record). An unaccounted lifetime may have run ungated and
served, so it refuses.

**Fail closed.**
- Anyone committed: A commits first and records `committed.json` before
  SERVING, so A's abandon is refused and A keeps serving; B and C may
  abandon (they never served) but cannot re-form without A.
- A lost disk: no abandoned record, so no recovery attestation and no
  recovery preparation; its first-start attestation cannot be mixed in.
- A member restarted twice before its abandon (an unaccounted lifetime)
  refuses. Recovering it would need a gated-lifetime record; deferred.
- A or B restarted: the installed authority names the old launch, so a new
  authority naming the new launch must be installed first. Replacing an
  installed authority is an authority transition (R17/R19), not
  implemented; until then such a group stays closed outside tests (the
  test installs the new authority directly). A restarted C needs the
  existing reconciled-peer expectations on A (`ExpectIncarnation` on A's
  Authorizer and transport).
- Who the members are is local evidence plus the z45 votes: as in z45, a
  member's own records are not authenticated, the votes are.

**Default path.** Every step needs readiness gating (`errReadinessOff`
otherwise, nothing written); `committed.json` is written only by a commit,
which needs gating too. No goroutine, listener, file, control-directory
entry, admin operation or status field is added on the default path:
`TestW1DefaultPathUnchanged`, `TestDefaultAdminOperationSetUnchanged` and
the other default tests pass unchanged, and
`TestFormationRecoveryOffWithoutReadiness` pins the refusals.

Tests (`formation_recovery_test.go`, three real nodes on normal socket
sessions; red first: the file did not compile against main, "undefined:
FormationRef", "n.FormationAbandon undefined", "m.Supersedes undefined"):
- `TestFormationRecoveryHalfFormedGroupServes` (C restarts after preparing
  and announcing; the group is shown closed, then recovered to SERVING; the
  abandoned records are preserved, the old formation's commit is refused
  and no second recovery attests over the live formation);
- `TestFormationRecoverySequencerRestarted` (A restarts; new authority);
- `TestFormationRecoveryRefusedAfterACommitted` (A committed; and a fully
  formed group);
- `TestFormationRecoveryNeedsTheExplicitFormation`,
  `TestFormationAbandonedFormationNeverCommits`,
  `TestFormationRecoveryLostDiskMemberRefused`,
  `TestFormationRecoveryUnaccountedLifetimeRefused`,
  `TestFormationAbandonCompletesAfterACrash`,
  `TestFormationAbandonNeedsTheV2Record`,
  `TestFormationCommitRecordsCommitted` and
  `TestFormationRecoveryOffWithoutReadiness`.

Changed z45 tests (none deleted): the scheme is `authenticated-v2`
(`TestFormationFreshStartRecordsButStaysClosed`,
`TestFormationPreparedSchemeChecked`, which now also refuses
`authenticated-v1`); `TestFormationSecondInitialisationRefused` expects
`committed.json` beside `prepared.json`.

Mutants, each killed: no `committed.json` at commit (four tests); the
lifetime accounting dropped (`...UnaccountedLifetimeRefused`); the manifest
hash ignored (`...NeedsTheExplicitFormation`); unknown `formation-v1`
entries skipped (`...HalfFormedGroupServes`); mixed attestations admitted
(`...LostDiskMemberRefused`).

Race run (once, on `b132e26`): `GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race
-count=1 -timeout 60m` over the changed package (`internal/normalnode`) and
every package whose tests depend on it (9 packages), 2026-12-17
15:46:49-16:06:07Z: 5 passed, 4 have no tests. The known flake
`TestR22ReplicaRestartCatchesUpWithoutGatingServing` (x55) did not fire in
this run. Non-root (uid 30033): `internal/normalnode` and
`internal/daemoncli` passed. Full suite (`go test ./...`) and `go vet ./...`
passed; `golangci-lint` (latest, built with go1.26; the installed one is
built with go1.25 and refuses this module) reports 0 issues in
`internal/normalnode`.

#### R22's stale-status window (closed)

`ReadinessGate` entries now carry the authority hash they were reported
under, and `ServingReady(closure, hash)` admits only under the installed
hash. `Replication.ReportReadiness(hash, status)` records a status only for
the installed closure and hash and runs under the lock `Install` holds, so
a report from the old authority's driver either lands before the install
(which forgets it) or is refused with `ErrStaleAuthority`. `RunRecovery`
takes the reporter and the hash, so an old driver stops at its next step.
Red first: `TestLateOldAuthorityReportCannotRestoreServing` failed on main
with "a late report of the old authority restored SERVING: Ready() =
<nil>"; `TestReportReadinessRefusesAndStopsOldDriver` covers no gate, no
authority, another closure, and an install in the middle of a run.

#### Promise floor and transition status

- **Promise store** (`ReplicationConfig.Promises`, nil by default, needs
  `Enabled`): Start opens the RC07 store in the control root and binds it
  as the Authorizer's promise floor before any install. Every install
  (Start and `InstallAuthority`) first completes each volume's startup
  floor from the configured `GrantReader`; until every volume is
  `StartupReady` nothing is installed (Start stays unready,
  `InstallAuthority` returns `ErrPromiseStartup`), and the Authorizer
  refuses any authority the floor closes. A nil `GrantReader` is
  unreachable coordination. `Node.Promises` exposes the store for
  transition participants. The node's own stream evidence is passed as
  none (no verified close report carries a promise on the serve path yet).
- **Transition status** (RC09): `Node.AttachTransition` (needs readiness
  gating) adds a running attempt; `Node.AdminTransitions` is the
  `admin.Config.Transition` hook, nil by default, which serves the opt-in
  `transition` operation ([Administration](Administration.md#transition-w1)).
  Observation only: an attempt's SERVING opens no gate.

#### Default-path proof

With every W1 option off there is no new state, file, goroutine or admin
behaviour, and the single-node path zq3 tests is not changed:

- `TestW1DefaultPathUnchanged` (`internal/normalnode`), three cases:
  - replication off (the zq3 path);
  - the R11 wiring with every W1 option nil;
  - the R11 serve wiring as `replication-serve` starts it: roles, a
    `Carrier` and a `Normal` endpoint, every W1 option nil (review round 1).

  In every case:
  - the goroutine count returns to its starting value after Close: one
    more while started for the first two cases, two more for the serve
    wiring;
  - the control directory is exactly `cluster.json`, `incarnations`,
    `incarnations/<incarnation>.json` and `node.json`;
  - no readiness, formation, promise or transition state is built.

  The same test body measures identically on main's current head
  `2571da5` (2 → 3 → 2, 2 → 3 → 2 and 2 → 4 → 2 goroutines, the same
  listing) and before that on the merge base `9b43644`.
- `TestDefaultAdminOperationSetUnchanged` (`internal/admin`): with no hook,
  `status` is the only Read-level operation and `test-fault` the only
  control; `replication-lag`, `readiness`, `transition`, `formation` and
  unknown names are denied and audited. The real `status` reply read from
  the socket has no `transitions`, `readiness` or `replication_lag`. Review
  round 1 found that the earlier check encoded a hand-built reply and missed
  mutant A4 (`transitions` added to every status reply); A4 is now killed.
- `TestFormationOffWithoutReadiness` and `TestNoPromiseFloorByDefault`: the
  formation steps and the promise store write nothing without their
  options.
- The single-node daemon (`serve`, `mount`) never calls `normalnode.Start`,
  and no file under `internal/fsservice`, `internal/daemoncli` or `cmd/`
  changed.

#### Not done (remaining W1 work)

- **Daemon configuration.** No `daemoncli` key sets `Readiness`,
  `Promises` or the admin hooks: `replication-serve` runs no admin socket
  and has no coordination client, so there is nothing yet to read the
  observations or supply grants. Next slice: opt-in keys plus an admin
  socket on the serve path.
- **Transition controller driving readiness.** The controller is observed
  only. Its install (`transition.InstallLocal`) is not routed through
  `Replication.Install`, and no real participants (closers, surveyors,
  materializers, etcd reservation, fence broker) exist in the daemon, so a
  finished attempt reports no readiness (fail closed).
- **Restart driver in the daemon.** `RunRecovery` is still driven only by
  tests; no daemon path runs a `recovery.Machine`.
- **R07/RC15 deferrals** stay deferred, with the reasons recorded at
  [Simulation R07](Simulation.md#returning-former-owner-scenario-r07-rc15)
  and [Takeover RC15](Takeover.md#rc15-returning-owner-implementation-decisions):
  catch-up from the successor authority needs successor writes after
  activation (the serve path refuses every REQUEST, G-09) and a routed
  transition install; the launch-exact "held by its own old launch" check
  needs `internal/recovery/rejoin` wired into a running node, and on the
  serve path an installed authority is never replaced.
- **Authenticated formation** (the first-start path to SERVING), its
  transport, and recovery of a half-formed group (above).
- **The gate's exported `Report`** (review round 1, N2): any in-process
  caller holding the installed hash can set a status without forming, and a
  direct `Report` under an old hash can overwrite the current entry (fail
  closed, liveness only). No daemon path reaches it; narrow it in the next
  slice.

Race record of the first submission (superseded by review round 1's
record below; task 445 rule): commit
`528d67517dc7af986ddca025bfabdd9753762dab` (the last code commit; later
commits change only Markdown and Go comments),
`GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race -count=1 -p 2 -timeout 55m` over
29 packages (`internal/admin`, `internal/normalnode` and every package that
imports either, including through tests:
`cmd/{hfs-controlled-runtime,hfs-lab,hfs-retained9p-operator,hfs-runtime-prep,hfs-smoke-driver,homelabfs}`,
`internal/admin/emergencyadmin`, `checkpoint/closure`, `controlledruntime`,
`daemoncli`, `emergency/{activation,admit,exit,gate,local,registry}`,
`journal/emergency`, `labrunner`, `metrics`,
`recovery/{evidence,fullrestart,loss}`, `replication/simtest`,
`retained9plab`, `runtimeprep`, `snapshot/{barrier,restore}`),
2026-12-17 08:50:56-09:23:34Z, wall 32 min 38 s, cloud container `vm`
(4 CPUs): **all pass** (`replication/simtest` 1778 s, `controlledruntime`
1027 s, `normalnode` 24.4 s, `daemoncli` 11.6 s, `admin` 3.2 s). Lint:
staticcheck 2026.1 on `normalnode`, `admin` and `recovery/transition`
clean; golangci-lint not run (the installed binary is built with go1.25 and
refuses this go1.26 module).

Race record of review round 1 (task 445 rule): commit
`d68f34a2` (the last code commit), the same command and the same 29
packages, 2026-12-17 09:48:33-10:19:48Z, wall 31 min 15 s, cloud container
`vm` (4 CPUs): **all pass** (`replication/simtest` 1752 s,
`controlledruntime` 986 s, `normalnode` 18.4 s, `daemoncli` 8.4 s, `admin`
3.2 s). Staticcheck 2026.1 on `normalnode` and `admin` clean.

Race record of review round 2 (task 445 rule): commit
`cf3123a9` (the last code commit), the same command and the same 29
packages, 2026-12-17 10:53:24-11:25:50Z, wall 32 min 26 s, cloud container
`vm` (4 CPUs): **all pass** (`replication/simtest` 1842 s,
`controlledruntime` 1071 s, `normalnode` 20.7 s, `daemoncli` 11.6 s,
`admin` 3.2 s). Staticcheck 2026.1 on `normalnode` and `admin` clean.

Race record of review round 3 (tests only, `internal/normalnode` the only
changed package, as the orchestrator asked): commit `664c6fe3` (after
merging `origin/main`), `GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race -count=1
-timeout 55m ./internal/normalnode`, 2026-12-17 11:42:37-11:42:59Z, cloud
container `vm`: **pass** (18.7 s). 664c6fe3 had deleted
`TestFormationLostMemberDoesNotReachServing` and
`TestFormationPartlyInitialisedGroupDoesNotReachServing` by mistake;
`d19ee8af` restores both verbatim from `cf3123a9`. Race record of that
commit: the same command, 2026-12-17 11:48:52-11:49:14Z, cloud container
`vm`: **pass** (18.7 s).

Reserve bounded credits before grants for origin staging/sync/result fragments,
A's complete logical overlay, M's accepted graph, retries, reader domains and
recovery/control reserve. Fairly queue origins/volumes, bound client waits and
background workers, and persist admitted obligations beyond client cancellation.
Use persistent control/live-data/bulk classes with one framing writer per socket;
all classes authenticate authority and bound messages/bytes/connections. Slow
origin, partner or offline replica eventually backpressures its affected closure.

Concrete conflicting and uncertain histories for the successor model:

| Trace (all slots share one closure authority) | Required outcome |
|---|---|
| File initially `abcd`. O1 wins slot 1: overwrite offset 1 with `XY`; O2 wins slot 2: truncate to 2, then slot 3 extends to 4. | Reads after slot 1 see `aXYd`; after slot 3 see `aX` plus two zero bytes, including on A before disk apply. A staged slot 2 cannot affect a slot-1 read. |
| Empty file. O1 and O2 concurrently append `aa` and `bb`; A grants O2 first. | O2 gets offset 0, O1 gets offset 2, final bytes `bbaa`; retrying O2's same claim cannot append again. |
| A grants O1's chmod removing U's write permission; U's O2 write was already queued. | A publishes chmod first, then authorizes the O2 request against that new cut and denies it. O2's earlier cached mode cannot supply authority. |
| Outside origin O3 durably COMMITs slot 4; A selects/publishes it only in RAM; reply is lost; then A crashes. | O3's COMMIT/result and all earlier origin dependencies preserve the selected history. R's two surviving replica disks alone cannot declare slot 4 absent. Missing O3 with no equivalent complete coverage gates recovery; same-ID retry remains unknown until resolved. |
| O1 receives slot 5 then pauses before any durable choice; O2 requests slot 6. | O2 waits. Timeout cannot free slot 5. O1's exact durable DECLINE permits protected NO_EFFECT; its delayed original grant cannot later COMMIT. |
| O=A syncs COMMIT; B emits COMMIT_ACCEPT then crashes; its old receipt arrives before A learns that fact. A can finish before that notification. | Receipt certifies B's earlier retention. Losing A's unique disk too may lose the result under the accepted durability gap. A new B incarnation cannot use its empty tail to prove ABORT or regain readiness. |

Task `dz3` must check at least these concrete traces, with delayed messages and
unobserved RAM loss, independent backing apply and an external reply/read oracle:

- O1/O2 overlap writes to one offset; append/append; create/create; rename/unlink;
  truncate then extension; chmod then an otherwise permitted write. One grant
  order determines redo, permissions, offsets and observations.
- O1 gets a grant then pauses. O2 cannot leap the hole. A deadline cannot create
  NO_EFFECT; a durable DECLINE can. A delayed grant after DECLINE cannot commit.
- O1 outside R syncs COMMIT; A selects in RAM while its disk/apply is blocked.
  A read and O2's next planning cut include the result. Staged O2 is invisible.
- Lost PREPARED_ACCEPT/COMMIT_ACCEPT/SELECTED/PUBLISHED/result reply; duplicate
  exact request through O2; A or O restart between phases. Preserve original
  choice and result; conflicting canonical intent and reused grant are rejected.
- Owner-origin rejects self memory; B's pre-crash acceptance arrives late after
  unobserved RAM loss. Model the accepted durability loss case without perfect
  detection. Known restart cannot restore old readiness or prove tail absence.
- A crashes after interleaved O1/O2 durable fragments. Survey all S, including
  outside R; a missing report without equivalent complete coverage, or a missing
  dependency, prevents activation. Two placement replicas and a new etcd epoch cannot invent the missing source.
- A transaction/foreign home and a concurrent remote chmod/write/barrier share
  the closure order and one view barrier. Missing prepare/result/source pins
  cannot yield partial namespace/data visibility or permit retention.
- Two independent reader/cache domains, delayed invalidation and writable mmap;
  no post-success stale result, speculative read or cache bypass. A failed
  positive fence/barrier blocks publication/activation rather than weakens it.

Conditional progress assumes stable installed authority, available O/A (and B
for owner-origin), fair finite load/delivery/workers, sufficient capacity and
working frontend barriers. Failed origins or unknown close reports can block;
client wait deadlines do not weaken safety. Passing old v1 profiles or this
prose review proves none of the new distributed/runtime/kernel obligations.
No test or lab execution is authorized here; each run retains
[Test automation](../Test-automation.md) approval requirements.
