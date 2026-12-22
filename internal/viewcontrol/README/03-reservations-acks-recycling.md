# Durable controlled view controller, part 3 of 5: Reservations, polls and ACKs, bounds and recycling

> **What:** part 3 of 5 of [Durable controlled view controller](../README.md),
> lines 396-633 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the dirty reservation and drain path, the answers
> to VIEW_POLL and VIEW_ACK, resource bounds, and how tickets and families are
> retired. **Sections:** dirty reservations, freeze and drain; STOPPED and
> unadopted exclusion; VIEW_POLL and VIEW_ACK answers; signed bounds; identity
> recycling (q64, f84); legacy and live family modes (uv4, vv4). This summary
> is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
DIRTY_RESERVE first protects RESERVING with complete original provenance and
controller credit, then durably earmarks its future ordinary number plus actual
provider claim/result/source credit, and only then protects GRANTED. Earmarks are
typed records without OriginalHash, distinct from immutable ordinary Claims.
Freeze protects FROZEN_PENDING and exact original call/data/credentials/recall
before idempotent `BindFrozen`; FROZEN is returned only after both ledgers are
durable. Every DRAIN_WRITE must equal those bytes. Bound dirty claims cannot be
cancelled as ordinary gaps. The sealed positional-drain planner preserves mmap
page offsets through O_APPEND descriptions; ordinary WRITE still appends.

STOPPED requires an exact complete adopted/frozen manifest and mandatory
physical/source facts. Issued but unreceived/unadopted reservations may be omitted
only after the separate mandatory `CheckUnadopted` verifies a typed universal
old-epoch exclusion statement. Omission or a hash/list alone establishes nothing.
The statement binds the signed admitted running-kernel/source contract, exact
observed STOP event and authenticated ACK bytes, domain/session/that domain's old host fence,
complete host ledger and every exact omitted reservation. Runtime verification
must obtain actual ACK provenance via the native/guest supervised endpoint and
live installation/boot/session evidence for that running component. The admitted
kernel contract must make old-revision adoption impossible: capture local revision
before RPC, require LIVE plus unchanged revision/target atomically at reservation
adoption and final writable PTE, close admission before freezing the complete
adopted registry, and increment revision before every reopen. A source hash,
signature, newly chosen UUID or caller-supplied receipt is insufficient.

`guestbridge.VerifiedRequest(ctx)` exposes only observations minted privately by
real Execute after native authentication and exact scope/version checks: detached
native headers/groups/controller/scope/protocol and canonical command/payload
hashes. Facts can bind the ACK to the actual observed command without retaining
another1MiB copy. This proves request provenance only; the actual running-kernel
contract and live barrier/source completeness must still be independently checked.
Facts must consume already available evidence and return blocked when missing,
without waiting for recall or reentering service execution.

Omitted frozen/bound calls are always refused. For positively excluded unfrozen
reservations the controller protects CANCELLING with the exact proposed CANCELLED
TicketResponse, then closes the independent typed ordinary-number gap using that
response's actual id, and only then publishes Current=CANCELLED/accepts STOPPED.
If RESERVING crashed before any earmark, closure atomically protects that exact
next ordinary High number as a typed closed gap. No ordinary Claim, Result or
placeholder OriginalHash is invented. Existing ordinary RETIRE.result_hashes uses
the actual protected CANCELLED ticket response id, which the guest obtains via
original VIEW_QUERY/CANCEL. Initial GRANTED replies stay immutable and can never
reactivate a closed reservation. Partial closure is recoverable under its original
binding; false omission and lost closure replies preserve obligations.
 Drains execute while stopped, with their reserved provider credit.
Protected terminal results permit INSTALL_DRAIN before DRAINED. Exact intermediate
install acknowledgements, all original drain results, DRAINED, final install and
REOPENED close the recall. No query, timeout, cell release, disconnect or new UUID
retires rights. Disconnect invalidates learned acknowledgements; recovery needs
full live continuity/exclusion and fresh exact acknowledgements.

VIEW_POLL is nonblocking and always answers `{status:EMPTY|EVENT}`. A domain joins
the recall inventory only through its first VIEW_ACQUIRE, but the guest kernel
starts polling as soon as its view control exists. A poll from such a not yet
registered domain whose DOMAIN capability names the session's own scope gets
the canonical `{"event":null,"status":"EMPTY"}` and changes no ledger state, so
`inventory_hash` still covers exactly the acquired domains. The backend reposts
the poll and the next one after a later ACQUIRE/RELEASE delivers the RECALL.
A registered domain presenting a different capability is still refused. Before
zq3-r4 this poll was refused with PERMISSION, the endpoint left the cell
silently `blocked`, and the guest's first release could never be recalled.

A poll for a recovering, poisoned or closed controller has no spec reply and
returns an error, which the endpoint answers with an explicit transport error.
Event issuance commits domain sequences and events only after all of them were
built, and the recall phase advances only after that, so a failed progress step
leaves the in-memory ledger equal to the protected one. A poll whose progress
meets contention (NoSpace from a full service queue in `fsservice.Controlled`,
WouldBlock, Busy) therefore still answers EMPTY/EVENT from the current state
and the next poll retries. Any other progress failure, or any failure that
poisoned the controller, is an error (`guestbridge.Final`, never retried).

VIEW_ACK always answers `{status:ACCEPTED|STALE|BLOCKED}` or, where the spec has
no reply, an error:

- STALE: the ACK does not match the current recall, session, sequence, phase,
  hashes, manifest or target, or the session is sealed.
- BLOCKED: only classes that clear with the identical ACK: WouldBlock, Busy and
  `ErrNotObserved` (Facts report that the fixed observer has not measured the
  phase or exclusion yet, distinct from a real Permission refusal).
- Error: recovery (the disconnect discarded learned ACKs and guest RESUME stays
  blocked), closed/poisoned controllers, real Permission refusals, Unavailable,
  IO, NoSpace bounds, undecodable payloads, unknown phases and failed protected
  writes.

The guest kernel resends BLOCKED every 10 ms without a limit of its own, so one
exact ACK may stay BLOCKED for at most `BlockedACKBound` (30 s, the guest's
transport deadline); afterwards it gets an error reply. The bound is per
session, in memory only, and restarts on different ACK bytes or any other
reply. An early DRAINED counts from a still-BLOCKED peer's wait or from a
fenceable peer's fence point, if later (see "Stalled recall
participants" below). An ACCEPTED ACK is protected first; a later progress failure does not
change that reply.

Signed finite bounds cover retained ticket identities, separate live/control
tickets, reservation/freeze/manifests, complete source archives and peak source/
ledger serialization memory. Source slots for outstanding drains and final
installs are reserved before granting a dirty reservation. Resource refusal is
explicit. Source snapshots are not freed on reply, disconnect or mere reopen.
Fence, lease revision and per-family ticket number exhaustion remain permanent
and block new admissions. A runtime workload must enroll sufficient bounds and
retire completed pressure windows; this component does not install or
calibrate a runtime profile.

Identity recycling (`recycling.go`, tasks q64 and f84). A verified VIEW_RETIRE
floor recycles the retired tickets: their rows are deleted and their
`Identities` charge returns, so `Bounds.Identities` bounds the tickets alive
at once, not every ticket a controller ever admits (before, a guest read's
DOMAIN READ lease cost two never-returned identities, about 32 reads per
controller lifetime at the zq3 spec). Replays stay safe because each ticket
family's High/Floor counters are permanent: a recycled number is at or below
the floor, so it is never admitted again. An admission op under it (exact
retransmit or not) answers a rights-free RETIRED_ID bound to its own
operation and request bytes, which for an exact retransmit is byte-identical
to the old tombstone's answer, and CheckResponse vouches only for that reply;
QUERY and CANCEL, which carry no original operation or hash, are refused as
Stale. The guest's view code never sends one: it retires only tickets it no
longer uses and frees them once RETIRED arrives (the terminal-kernel80
harness replays retired admissions on purpose). The same
compaction drops unreferenced closed leases/reservations/snapshots, a lease
lineage's revision high-water once no lease of it remains and its domain's
fence moved past it (no grant can mint it again, so no lease id can be
reused), and every recall/provenance UUID nothing references. Only each
family's latest VIEW_RETIRE receipt is kept; an older range is refused as
Stale, because the guest builds the next retirement only from the previous
RETIRED floor; receipts written before q64 name no family and are never
pruned. The ACK archive keeps, per session, only the ACKs of the last
recall it acknowledged: the guest's view control worker sends the next ACK
only after the previous one was ACCEPTED, so an ACK of a later recall proves
an earlier one will never be resent, and such a replay is answered STALE
(its recall is gone and the session's event sequence only grows). Thus the
ACK archive no longer caps lifetime recalls. A sealed session's ticket rows
are left untouched for its terminal seal (its closed leases and reservations
can still be dropped by compaction, as before q64). The ledger only gains omitempty fields
(`family.Scope`, `family.Receipt`, `LineageFences`): a schema-2 ledger written
before q64 opens unchanged, its tombstones still answer RETIRED_ID until the
next VIEW_RETIRE recycles them, and lineages without a recorded fence keep
their revision. Downgrading after recycling is unsupported. Ticket families
themselves stay in legacy mode, and live mode drops only exited processes'
families (below). Both modes are chosen by the signed enrollment;
sizing, failures and recovery for operators are in
[`internal/runtimeprep/README.md`](../../runtimeprep/README.md#view-families-legacy-and-live-mode-tasks-uv4-vv4).

Legacy mode (no `Bounds.LiveFamilies`; every lab enrollment so far, and the
zq3 spec before task tx4). Family rows
are kept for good (per full credentials). Their number is bounded per session
by the guest's HFS_VIEW_FAMILIES_MAX and, since task uv4, by the controller
itself (`MaxSessionFamilies`, 4096, `family_bound.go`): a lifetime bound,
since rows are never deleted, so a session's 2049th lease-taking process is
refused. The first ticket of a further family is refused with
`ErrFamilyBound` (NoSpace) before anything changes, and nothing else is
affected. Unlike the controller's other NoSpace refusals, which the
bridge's lane worker retries every 10 ms, `ErrFamilyBound` is wrapped
`guestbridge.Final` (task 6y4): its cell is blocked with class `NO_SPACE` at
once and the guest reads `-EPROTO` and blocks its session (design 3.7), in
both modes. Retried, the guest got no reply until its 30 s deadline, which
it takes for a lost host (`transport_failed` halts even its exempt
VIEW_RETIREs), and the host kept the cell and could admit it later. A
reopened ledger above the bound is not refused, it only gets no
further family for that session. One retired family costs 1393 ledger bytes
(row and receipt), 5.7 MB per session at the bound. The `LedgerBytes` floor
has no term for them, by decision (task 1x4, 2026-12-12; see
`family_bound.go` and `internal/runtimeprep/README.md`): no budget change,
live mode is the fix and the zq3 spec runs it, and a legacy enrollment
keeps the risk that a low-slack ledger overflows `LedgerBytes` before a
session reaches the bound. Pinned since 1x4: the family bound refuses a
VIEW_RELEASE before `ticketCapacity` binds its release credit
(`TestFamilyBoundBeforeTicketCapacity`), and a legacy ledger above the
bound passes a real reopen (`TestFamilyBoundOverfullLedgerReopens`), while
a live one above L + 1 rows is refused Stale
(`TestLiveLedgerOverBoundRefusedOnReopen`). Legacy mode never
reads exits, writes none of the live fields and stays byte-identical
(`TestLegacyEnrollmentByteIdentical`, `TestLegacyModeNeverReadsExits`).

Live mode (task vv4, steps S2 and S3 of
[`docs/design/vv4-family-retirement.md`](../../../docs/design/vv4-family-retirement.md);
the zq3 spec sets `LiveFamilies` 92 since S6's repository part, task tx4,
so the zq3 rigs here (`newZQ3Rig`) enroll live mode; never run in the lab).

- *The bound.* An optional signed `Bounds.LiveFamilies` L (omitempty: every
  enrollment without it keeps its bytes, hashes and ledger) must be 0 or
  within [2, `MaxLiveFamilies`] = [2, 4095] (`ValidLiveFamilies`), and the
  `LedgerBytes` floor gains `domains × (L + 1) × (FamilyRowBytes +
  SealRowBytes)` (1536 + 1280 bytes: a row with its receipt, and its copy in
  a terminal seal snapshot; `LiveFamiliesLedgerBytes`). `New` refuses
  bounds outside either with Permission, as for every other bound.
  `familyRoom` counts rows present against L + 1: the guest counts places to
  L, and the + 1 pays for rule N below.
- *Ledger fields.* `family.Process` (written by `admitNew` on a new row),
  `leaseState.Process` (written by `grantLease`, copied by `renewLease`) and
  `ledger.LastRetire`, per session the family of its latest VIEW_RETIRE that
  protected a RETIRED floor (written by `protectRetirement` in the same
  write as the floor and receipt; a BLOCKED answer does not move it).
- *Reopen checks* (`validLiveLedger`, each refused Stale): every family row
  has a Scope and, outside a fenced session, a `Process`; every lease row
  outside a fenced session has a `Process`; no session has more than L + 1
  rows; every `Retirements` key is some row's `Receipt`; every `LastRetire`
  value names a row of that session.
- *The exit read* happens for every new family in live mode
  (`liveNewFamily`: the gate needs it below the bound too) and for every
  VIEW_RETIRE of a family without a row (`retireDroppedGate`), not only at
  the bound.
- *The sweep* (`family_retirement.go`, `sweepExitedFamilies`). Only in
  `admitNew`, only for a new family of a session already at L + 1 rows, it
  takes the session's exited processes from the provider's protected bridge
  snapshot (`Provider.ExitedProcesses`, cached per session by snapshot
  version) and drops, with its receipt, every row of the session whose
  process exited (E), whose `Floor == High` (F), whose process has no
  ticket (T), lease (L, active or not) or reservation (R, any status) row
  of the session, and which is not the session's `LastRetire` family
  (rule N). The drop is saved at once (failpoint `family-sweep-saved`),
  even if the admission is then refused `ErrFamilyBound`. A sealed or fenced
  session never gets there (`ExchangeView` refuses it first).
- *The dropped-family gate* (`droppedFamilyGate`, before anything is
  allocated): a first ticket of an exited process on a family without a row
  is refused `Stale`, except a VIEW_RELEASE of that process's existing lease
  row and a DIRTY_FREEZE of its existing reservation row (they serve a
  process that exited while holding a lease). A VIEW_RETIRE of a family
  without a row is `Stale` for an exited process (`retireGate`; legacy mode
  answers BLOCKED). The gate covers only families without a row: for a kept
  family (the `LastRetire` one) the controller relies on the bridge, which
  refuses an exited process's VIEW_ACQUIRE, VIEW_RENEW and DIRTY_RESERVE.
- *Errors.* An exit read failure (Unavailable when the provider is closed,
  Permission without a provider for the session, Stale for undecodable
  bytes) is returned as it is: an availability error, never
  `ErrFamilyBound`, and nothing changes.
- *Downgrade.* A binary without vv4 cannot serve a live enrollment: it drops
  the field when it decodes, so the operator signature fails (Permission),
  or its strict decoder refuses the unknown field (`TestLiveDowngradeRefused`
  simulates the re-encoding).
- *End to end* with the real host and more processes than the bound: the
  guest harness scenario `live-bound` (task 5y4; with 6y4 its host refusal
  is the prompt `-EPROTO` above).
- *Not covered by a test:* the B1 signing retry
  through the real `controlledruntime` `viewFloor` (the unit tests hold the
  controller's mutex instead).

