# Cross-volume transactions, part 2 of 3: Transitions, recovery, durability and failures

> **What:** part 2 of 3 of [Cross-volume transactions](../Transactions.md),
> lines 371-625 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for state transitions and visibility, decision
> recovery and fencing, durability and snapshots, and failure cases.
> **Sections:** State transitions and visibility; Decision recovery and
> fencing; Durability, retention and snapshots; Failure cases and verification
> obligations. This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## State transitions and visibility

The chosen construction is blocking two-phase commit with a replicated decision
slot, not a claim that independent ZFS renames form a transaction.

0. **CLAIMED:** route to the immutable session anchor, consult floor/dedup state,
   and protect the original request claim before resolving paths. Resume an existing
   claim/binding or return its result/conflict; preflight failures protect rejection.
1. **ADMITTED:** resolve endpoints and anchor-inclusive closure; establish authority
   and gates; protect REQUEST_BIND, BEGIN and participant anchors before new effects.
   No tentative namespace or metadata is visible.
2. **PREPARING:** create private redo/staging and protect PREPARED in every
   participant. Required prior writes, object payload and namespace dependencies
   must be protected too. A source with only undelivered guest dirty pages has
   only the guest profile's existing guarantee, never a fabricated stronger one.
   Failure can propose ABORT; participants cannot abort themselves on a timeout.
3. **DECIDING:** only after every bound prepare is protected, propose COMMIT in the
   coordinator slot and protect it. Otherwise propose/protect ABORT. Never propose
   both values in one coordinator term. Cancellation before a COMMIT proposal may
   select ABORT; after that point cancellation waits for recovery/outcome.
4. **DECIDED:** a protected decision is authoritative. COMMIT cannot become ABORT
   because installation, invalidation or reply delivery fails. Install/protect
   the decision evidence in every participant. For COMMIT, apply all namespace,
   parent, object and lifetime changes idempotently behind the gates. For ABORT,
   discard private staging only when recovery no longer needs it.
5. **PUBLISHING:** after all committed participant changes are installed in A's
   complete logical RAM projection (backing apply may lag),
   invalidate affected entry/negative/attribute/data aliases as required, drain
   old in-flight namespace observations and finish the cache/view barrier. Protect
   VIEW_BARRIER and COMPLETE, and atomically advance A's closure visibility generation,
   then reopen observation gates. Keep the mutating reservation until the
   anchor result is protected. That advance is the successful operation's visibility
   point. On ABORT reopen observations without namespace changes after protected
   cleanup, keeping the same reservation until its anchor result is protected.
6. **COMPLETE:** protect REQUEST_RESULT at the immutable session anchor, then reply
   with the durable result and positions. The anchor is a participant: O syncs
   its exact result and M retains it;
   A attests the published cut/result before O may reply. This is the closure's
   O+M protection rule, not a requirement that A sync every remote result. Loss
   of the reply is resolved there
   using the same identity; it does not repeat the operation. ABORTED/rejected
   terminal replies likewise require an anchor result record.

A publishes one logical state across all admitted mounts and API origins. No observer
may see only one participant installed in the same visibility generation. Reads,
lookups, access checks, readdir and ordinary mutations wait behind the affected
gates and their freshness dependencies. Two separate POSIX observations can
straddle the visibility point and legitimately see different generations; the
API does not promise a cross-volume snapshot to unsynchronized readers. Reads
on existing descriptors retain their object semantics through namespace changes.

Kernel/guest cache hits bypass daemon gates. Before enabling a profile, prove
that its invalidation/drain mechanism prevents new namespace/metadata observations
from using stale entries after publication, and that alias data coherence holds.
Where necessary, quiesce/revoke all affected views and remount/restart clients
before reopening the closure; an API response may wait for that barrier. If this
cannot be established, leave the operation committed but gated and report
`PENDING`/`INDETERMINATE`, never successful partial visibility. Unavailable
capabilities known before admission are rejected without namespace effects.

## Decision recovery and fencing

The decision slot requires explicit recovery rules; neither a local candidate
record nor the largest sequence number alone establishes a chosen decision.
Participants cannot choose independent outcomes during recovery. Use the
[all-origin transition](../Takeover.md#all-origin-transition-state-machine) for the
entire closure, including partial affinity joins, original anchor bindings,
foreign homes and live handles:

1. Gate/discover every dependency and serialize the transition against exact
   predecessors. Positively close the old sequencer, **all admitted origins S**,
   every used memory ledger, and reader/writer/cache domains. Persist higher
   promises and preserve still-owned tails before voluntary stop. A fence closes
   rights; it does not produce missing data or a sealed journal report.
2. Collect durable sealed close reports after each source's last possible append,
   sync or choice. Include every S member, even outside R or with no known write,
   and used A/B ledgers. A report can be replaced only by positive exclusion plus
   verified complete durable choice/result/dependency coverage and independent
   proof of the **complete issued-grant frontier**. Two placement disks, a fresh
   epoch, missing reply or selected maximum are insufficient.
3. Recover exact immutable claim/binding, bound coordinator, transaction term and
   semantic decision graph. Preserve any selected COMMIT and conservatively
   adopt a complete durable COMMIT whose selection/result is unknown. All bound
   prepares and exact original redo/result remain mandatory. Conflicting choices
   or bytes quarantine; missing evidence gates rather than permits ABORT.
   A transaction timeout/Cancel is never an ordinary durable DECLINE. Any
   absence-based ABORT needs complete closed-origin/decision evidence excluding
   every old possible COMMIT, not a restarted empty partner or fixed-R majority.
4. Durably materialize the full selected graph, results, homes, source manifests
   and frontier at prospective A and distinct B for **crash recovery**; verify
   both actual-incarnation receipts. Rebuild the entire committed logical view,
   reconcile INSTALL/VIEW_BARRIER/COMPLETE, positively exclude old domains,
   install successor authority and fresh frontend generations, then reopen all
   members together. Preserve offline replica, snapshot and source obligations.

Cooperative preferred-owner handoff uses complete closed-source/frontier evidence,
positive cooperative domain closure and transfer of the full committed RAM
projection, pending/terminal results, claims, homes/handles and pins. Already
verified origin durability may remain at its sources; the new A may serve before
its local persistence/apply. Failed continuity falls back to the stronger crash
A/B durability gate. A closure is the transfer unit; moving one member out of its
affinity or changing one partner unilaterally is forbidden. Demand policy remains
separate work. No guest trust/fence policy is selected by this transaction API.

The old fixed-owner Transactions/TakeoverTransactions models and local ledger
remain evidence only for their original owner-stream assumptions. The new
[composition results](../../../spec/tla/OriginTransactions-results.md) explicitly
bound the two-volume origin-conflict and phase cases they explore; they are not
an implementation/refinement proof or arbitrary distributed recovery proof.

A prepared participant without complete coordinator evidence waits and requests
recovery. It cannot infer abort from an etcd lease expiry, timeout, coordinator
death or absence of COMPLETE. If the coordinator/home group is unavailable, the
dependent closure remains unavailable. A recoverable single-host failure should
resolve automatically with valid fencing and preserved tails; missing/ambiguous
evidence instead requires waiting for a source or explicit loss recovery. Split
sequencer authority is a placement error. Authorized nonowner observations route
to the one A view; they never read a stale passive tree.

## Durability, retention and snapshots

Successful completion requires every participant's complete new redo/dependency
graph, authoritative decision and exact anchor result durable at O and retained
at distinct M, plus A's complete committed logical view and the shared positive
visibility barrier. Older durable source coverage remains pinned. This is **one
durable origin copy plus distinct retained memory**, with no finite RPO or second
durable normal-copy promise. Error/timeout can precede a committed result.

Loss of O's unique storage plus A RAM for remote work (or B RAM for owner work)
can destroy a decision, dependencies or result. Recover available evidence and
stop the full closure if incomplete. Never expose a destination alone, invent
ABORT, or synthesize an empty home. Explicit loss recovery selects a mutually
consistent whole-closure history in a new generation with separate authorization
and permanent exclusion of old uncertain IDs. A delayed pre-crash receipt does
not strengthen this guarantee.

Journal/checkpoint manifests must retain transaction identity/digest, terminal
outcome, prepare/decision/install dependencies, foreign-home reference ledger,
affinity and incarnation/fence evidence. Checkpointing one participant's applied
state is insufficient to delete its transaction evidence. Compact decisions only
after a verified closure replacement preserves the same decision, exact
origin/source graph, claims/results and complete issued frontier, and every
assigned replica has durable coverage or a pinned compatible baseline/suffix.
Protect exact source releases before removing any origin fragment; neither A
backing apply nor its RAM acceptance supplies a durable replacement. Resolve
pending transactions or retain their complete prepare
and decision-resolution dependencies. Serialize GC with closure transitions.

Deduplication has no wall-clock expiry. Clients explicitly retire a session prefix
only after persisting its terminal receipts. At the immutable session anchor,
protect a monotonic retirement floor covering only terminal request numbers, and
retain it and the session tombstone in checkpoints. Every routed retry consults
that floor first and returns RETIRED_ID without resolving paths or executing again.
An unresolved claim/binding blocks retirement past its number; unclaimed lower
numbers covered by a floor are permanently unusable too. Unretired outcomes remain
queryable; if retention cannot be afforded, reject new admission or apply
backpressure rather than forgetting IDs silently. Retiring
IDs does not release object, catch-up or snapshot pins.

`CloseSession` is an authenticated, idempotent anchor operation after all claims
are terminal and their receipts retired. Protect a closed-session tombstone that
rejects every future request number and registration retry. Keep that tombstone
or a verified permanent rejection mapping when retiring the anchor; requests to
a retired anchor UUID can never be rerouted to another volume or treated as new.
This closes the session's lifetime pin without discarding deduplication authority.
Anchor retirement itself stays unimplemented and fails closed in the first
all-origin engine; see [anchor retirement](03-sn20-schemas-sn23-phases.md#anchor-retirement-gap-14).

External tooling still owns ZFS snapshot scheduling/retention. A useful transaction
recovery set includes every closure member's paired data/journal datasets, the
decision/affinity manifests, every contributing durable origin source or verified
replacement (including origins outside R), and control/fence reconciliation evidence.
Use a closure checkpoint barrier and manifest with a consistent committed cut and
dependency vector; do not combine independent per-volume snapshots by timestamp.
Live snapshots are crash images and require the same decision resolution as crash
recovery. Restoring just one member is allowed only while gated and with verified
replay/dependencies restoring a consistent closure cut before serving. A standalone
destination snapshot containing foreign references is not a self-contained backup.
Snapshot holds and restore/catch-up pins prevent pruning evidence or home payloads.
Restores use new writable destinations; never modify a received lab backup sink.

## Failure cases and verification obligations

| Fault/interleaving | Required outcome |
|---|---|
| Same anchored ID arrives through two origins with different endpoint intents | Both route to the immutable anchor; one protected digest claim wins, the other receives ID_CONFLICT; incompatible placement cannot cause independent admission. |
| Retry after source removal, closure merge, coordinator change or lost result reply | Consult anchor claim/binding/result before paths; recover the original bound coordinator/outcome and never allocate a second operation. |
| Anchor restarts, claim/binding reply is lost, or session floor is checkpointed | Reconcile protected anchor history; uncertain absence blocks new admission; a retired ID cannot recreate a session/request. |
| Split owners or incompatible partner/membership before admission | Placement rejection; no namespace/object effects. |
| Crash during affinity join or BEGIN fan-out | Discover partial manifests/anchors; keep all discovered members gated; reconcile the join before admission. |
| Only one participant prepared, coordinator/client times out | No visible effects; protected ABORT after safe decision resolution, or wait with locks/evidence retained. |
| Origin COMMIT candidate syncs but M acceptance/result/reply is lost | Resolve the decision slot under fencing; never assume either success or rollback from the timeout. |
| M accepts COMMIT then A fails before INSTALL | Preserve its tail, recover complete prepares, adopt COMMIT and install all members before serving. |
| Participant installed, crash before another applies | Replay the same decision behind gates; no workload sees a half-installed namespace. |
| All apply succeeds, invalidation fails or COMPLETE reply is lost | COMMIT stays irreversible; gate until visibility is safe; same-ID retry returns its actual outcome. |
| Delayed old COMMIT/ABORT after higher promises | Reject stale authority; a returning owner follows recovered history and cannot reopen old mounts. |
| Required M RAM is lost and O unique disk is missing | Indeterminate accepted-loss window; no absence-based abort or stale async promotion. |
| Directory moves race to create a cycle; replacement races with create/chmod | Closure serialization and revision/permission checks choose one valid result; no cycle, wrong-object unlink or stale authorization. |
| Link then write via other mount; unlink/replace with open/mapped handles | One home object, coherent supported aliases, correct link count and retained handles; no payload duplication or premature reclaim. |
| Source root becomes empty after moving its only subtree | Original home and closure remain required; retirement is blocked while references exist. |
| GC/checkpoint/snapshot/prune races with prepare or owner transfer | Required evidence and payloads remain pinned, or a verified complete replacement exists. |
| Disk/quota exhaustion after decision | Preserve decision, backpressure and recover; no abort of COMMIT to regain space. |

The bounded model/simulator must check these invariants under message loss,
duplication, reorder, process restart, volatile-tail loss, partial persistence,
partial apply and fenced ownership/configuration changes:

1. One protected digest claim and outcome per anchored identity across disjoint
   closures, owners and coordinator terms; retries consult the immutable anchor
   before paths, never allocate a second effect, and retired IDs never execute again.
2. Semantic COMMIT implies complete bound protected prepares/dependencies and
   origin durable choice plus distinct M acceptance; successful reply
   implies protected decision, all installs and one published visibility generation.
3. No serving generation exposes a partial transaction or a missing home; abort
   leaves the prior namespace/object state intact.
4. No stale epoch/incarnation can admit, publish or acknowledge work after its
   fence, including cached old-owner access under the platform's fence assumption.
5. Every live reference/handle has one authoritative object home; data, link
   counts, directory ancestry, permissions and replay target the correct IDs.
6. GC/retirement/snapshot operations preserve every unresolved decision and
   advertised recovery point, or stop safely before deleting dependencies.
7. Progress occurs when authority, complete history, a ready pair, capacity and
   functioning cache barriers remain available; otherwise waiting is explicit
   and bounded client waits return uncertainty without weakening safety.

Use an external oracle of request IDs/digests, replies, namespace generations,
object hashes, home/reference counts and fault schedule. Compare recovered state
to the transaction outcomes, not just equality between replicas. Include model
counterexamples for deliberately removed prepare, fence, retention and visibility
checks. Local models/unit checks are separate from future approved native kernel
and guest-path runs; no infrastructure test was run to establish this design.

The successor normal3 foundation currently rejects transaction documents and
foreign-home redo. Keep that fail-closed boundary until downstream `8w3` adds
versioned typed claim/bind/session/floor, affinity/home/lifetime, prepare/decision/
install/barrier/complete/result schemas with exact origin references; validates
the entire acyclic graph and canonical original request/result; and integrates
authentication, one A reservation, O sync/M retention, committed views and closure
recovery. Do not feed these records through v1's common-owner ledger unchanged.
SN20 supplies the schemas (normal3 kinds 40–53) and SN21 the codec and the
separate typed graph check `VerifyTxnGraph`; integration remains SN22–SN24
work, and the boundary stays closed until then.
No runtime serving, working distributed filesystem, guest API or 9p trust decision
is supplied here.

Before affected implementation, follow-on work must cover: the common
decision-slot/normal-commit model and simulator; backing object/namespace and
journal/checkpoint schemas; closure recovery/reconfiguration and retirement;
API authentication/idempotency and shared-service integration; native FUSE cache,
locking and mmap alias conformance; and separately the guest API bridge/9p cache
fence. Missing runtime evidence blocks capability publication, not specification
of the required semantics. See [Volumes](../Volumes.md), [Durability](../Durability.md),
[replication](../../Replication.md), [journal storage](../../Journal-storage.md),
[recovery](../../Recovery.md) and [platform interfaces](../../Platform-interfaces.md).

