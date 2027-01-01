# Normal replication, commitment and visibility, part 3 of 5: Claims, outside origins, retention and R12

> **What:** part 3 of 5 of
> [Normal replication, commitment and visibility](../Replication-protocol.md),
> lines 902-1338 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for claims and unknown results, outside origins and
> authority transitions, retention and model obligations, and the R12 async
> delivery obligations. **Sections:** Claims, unknown results and transaction
> composition; Outside origins, recovery and authority transitions; Retention,
> resources and model obligations. This summary is not normative; the text
> below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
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
   quarantine. Proven closed absence of a COMMIT
   ([only if the seal does not end too early](../Takeover/01-recovery-unit-and-restart.md#t2-short-seal))
   may resolve NO_EFFECT only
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
[Takeover](../Takeover.md) is retained scoped v1 machinery, not a sufficient survey.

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
may override.** It follows [Architecture](../../Architecture.md) ("asynchronous
means outside the client acknowledgement path, not best-effort delivery"),
[Cluster and ownership](../../Cluster-and-ownership.md), the
[multi-writer review](../../reviews/20261030-multiwriter-review.md) and the 5r3 row
of the [task reconciliation](../../reviews/20261030-task-reconciliation.md).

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
([Transport](../Transport.md#bounds-revocation-and-protocol-integration)).
Forwarding never moves the obligation and never permits the origin to release
anything. **A frame is
deliverable only after it is durable at its creator** (or comes from a verified
durable copy that was): a RAM frame's stream position could still be lost and
later reused under reconciliation, so sending it would plant bytes the origin
cannot stand behind. The delivery obligation is derived (R14) from durable
streams, receiver checkpoints and R(v); it is not a field of fsservice's
`Protocol` and not a send queue. That is how the `Protocol`'s "async delivery
obligations" duty ([Filesystem service](../Filesystem-service.md)) is met: no
per-request hook is added and client completion never waits on delivery.

**A may be its own forwarder** (since 2026-12-30). If its copy of s stays behind
what s's creator has called durable, A may take the frames between from its RAM
into that copy. The creator's word is DURABLE or, for frame 1 alone, its session
manifest, which names that frame only after its sync. The rule above holds: each of them is durable at its
creator. All of these must hold: A has every frame of the gap, as exact bytes from
the creator; the last one is the very frame that the creator named; and no place
has two different frames. Else nothing is written. The frames then go through D5
like any others, so a creator that comes back with other bytes gets a conflict.
Checkpoints of the creator and the releases of its trims count as frames of the gap; A has their bytes from
PROGRESS. The opening that a takeover or a receiver writes as frame 1 is in no
message: A builds it, and takes it only if its hash is the one in the creator's
session manifest. A barrier whose session ended leaves its synced frame in s; the
creator sends it again before the CANCEL, and A keeps it without completing the
barrier. Since 2027-01-01 an opening that a receiver writes goes as PROGRESS too, as its session may be older than it.

This rests on one condition: **a creator never reuses a position whose frame it
has sent**, also not after a failed write. For only the last frame is held
against the creator's word. A frame in the middle that the creator sent and then
replaced would be written, and would show only later, as a conflict, once the
creator sends its own frame for that place. How it is built:
[A copy that stays behind](../../design/Core-client-release.md#a-copy-that-stays-behind).

**D3. How a replica stores foreign streams (G-03).** Options: (a) in the
replica's own `origin-v3/` tree; (b) in a separate copy tree with the same path
suffix and the same per-frame rules; (c) apply-only, keeping no frames. (a)
lets a writer open someone else's stream as its own. (c) loses the replica as a
recovery source: the bounded model counts a replica's durable copy as source
coverage (`AsyncPersist`, `HasSource`, `EquivalentSource` in
[AllOrigin.tla](../../../spec/tla/AllOrigin.tla)). **Chosen: (b)**, specified in
[Normal format](../Normal-format.md#async-delivery-replica-copies-and-receiver-checkpoints-r12).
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
[Normal format](../Normal-format.md#async-delivery-replica-copies-and-receiver-checkpoints-r12).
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
release and fresh coverage of [Checkpoints](../Checkpoints.md) (`8r3`). Transport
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
transition of [Journal storage](../../Journal-storage.md#long-outages-and-bounded-storage)
and [Checkpoints](../Checkpoints.md) (`8r3`) may install a pinned verified closure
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
admission pool ([Admission](../Admission.md)) with fair per-stream dispatch;
exhausting it throttles new grants for that closure and never drops an
obligation. A change of R is a gated membership transition: a removed replica
keeps its copies until protected release; an added one is owed every prefix from
sequence 1 only while no creator of a stream of v has released its own stream;
otherwise the same membership transition puts it under `BASELINE_REQUIRED` with
reason `ADDED_REPLICA` and it enters by staging
([Checkpoints E3](../Checkpoints.md#e3-replica-policy-record-persisted-across-promotions), D8).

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
shape rules in [Normal format](../Normal-format.md#async-delivery-replica-copies-and-receiver-checkpoints-r12)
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
  One more exception holds only on an own stream that is trimmed (tasks ib5,
  qb5): r writes the same claim again when its frame would hold back the trim
  ([rules](../Checkpoints-W3-cleanup.md#room-for-receiver-checkpoints)).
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
  lower the open instance's checkpoint count. On an own stream that is trimmed,
  a checkpoint that a trim waits for is written over the budget (same rules).
  **Loan (task sc5; only with `all_origin_retention`).** Only r's own writes fill
  an instance, so with X alone a node that writes little stops confirming for good,
  though its stream is almost free. So checkpoints may also go over X and Y as long
  as what **all retained instances** hold above their X and Y, the new one
  included, is at most 1/32 of the stream's frames and bytes. They may then fill
  instances themselves. The loan is counted from the retained frames: opening the
  journal again does not renew it, a trim of an instance gives its part back. When
  it is used up, X and Y hold as before. The property below is then one of the
  stream, not of each instance: at least 27/32 of its frames and bytes stay for
  other frames, apart from checkpoints that a trim waits for. A trim takes sealed
  instances only, so the loan needs at least 56 instances to come back in every
  case; the default is 1024. `Derive` knows X and Y only. In the daemon it gets no
  more than a few checkpoint frames of r, so it does not count them; whether r is
  blocked is in r's own `checkpoints_blocked`.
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
[Checkpoints E1–E5](../Checkpoints.md#release-anchored-suffix-resync-and-closure-layout-rc05-addendum).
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
  ([Checkpoints E2](../Checkpoints.md#e2-source-release-record-and-stream-anchor)). It reports lag state RESYNC (staging or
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
[Checkpoints E3](../Checkpoints.md#e3-replica-policy-record-persisted-across-promotions)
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

Model check: [AllOrigin.tla](../../../spec/tla/AllOrigin.tla) abstracts delivery as
`AsyncPersist(i,"C")`. Among other guards (it is enabled only for node C, only
while a transition or loss is in progress and before activation), it requires
that some durable holder has the complete fragment (`HasSource(i,3)`). That
necessary condition is D2's durable-only rule, and C's copy then
counts toward `AllSources` and `EquivalentSource`, which is D3. The model has no
per-stream prefixes, holes, duplicates, checkpoints or lag, so D4-D7 are not
model-checked; R14-R16 tests carry them. None of the traces below changes:
replica copies add coverage and never decide a slot.

