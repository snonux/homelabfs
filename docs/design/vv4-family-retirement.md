# vv4: the host retires the view families of exited processes (design)

Status: **design only, for Paul's approval.** Nothing here is implemented.
No product code, test, patch or spec text changes with this document.

**Verdict on option A.** Option A of the rv4 analysis is sound, with two
changes to the shape rv4 sketched:

- **The host learns of the exit by reading, not by being told.** The
  controller reads the provider's protected bridge snapshot, whose `Exited`
  markers are written before the PROCESS_EXIT reply and never removed. A
  push from `guestbridge/result.go` would need a write to two stores that
  cannot commit together. A read needs none (3.3).
- **The host drops rows lazily, when a session needs room.** The drop runs
  inside `admitNew` when a new family would exceed the bound, not at
  PROCESS_EXIT and not at VIEW_RETIRE. This makes the guest's rule simple
  (3.7) and keeps the drop away from the VIEW_RETIRE whose receipt is still
  being delivered (3.5).

A third change is forced by compatibility: live counting must be negotiated.
An old host never drops, so a new guest that counted live families would be
refused by it. The negotiation is a new, optional signed bound,
`Bounds.LiveFamilies` (3.8).

**Where the facts come from.** Every claim about existing behaviour names a
file and function. "Read, not run" means I read the code and did not execute
it. Where I am unsure, I say so. Line numbers are those of `origin/main` at
`fdef4d3`.

---

## 1. Problem and numbers

**What the host keeps per family.**

- One `family` row in the controller ledger (`viewcontrol/controller.go`,
  `type family`, line 233): `High` (last admitted number), `Floor` (last
  retired number), `Scope` (the owning session's full context) and
  `Receipt` (the key of its latest VIEW_RETIRE receipt).
- One `Retirements` row: that latest receipt (`retirement.go`,
  `protectRetirement`, line 210). Older receipts are deleted.
- The row key is a digest of scope, full credentials, anchor and nonce
  (`tickets.go`, `ticketKeys`, line 913). The credentials include
  `Process`, the guest's random process id (`guestbridge/types.go`,
  `Credentials`). The row itself does not name the process.
- Size: 1393 bytes for row plus receipt with the largest counters, measured
  by `TestFamilyRowBytesCoverTheEncodedRow`; planned at `FamilyRowBytes` =
  1536 (`family_bound.go`).

**Why it grows for good today.** No code path deletes a family row.
`compact` recycles tickets, leases, lineages, sources and UUIDs, not
families (`recycling.go`, `compact`, line 73; file comment "Ticket families
themselves are kept"). A fenced retirement reduces rows but keeps them
(`fenced_retirement.go`, `retireSessionFamilies`, line 235).

**Who bounds it today.**

- Guest: `HFS_VIEW_FAMILIES_MAX` = 4096 families ever created per session
  (patch 0004, `hfs_lease.h`, around line 2487; the check in
  `hfs_view_ticket_prepare`, around line 3310). `nr_view_families` only
  grows; ct4's reap releases the family's memory and slot credit but not
  its place (`hfs_view_families_collect`, comment "nr_view_families stays").
- Host: `MaxSessionFamilies` = 4096 rows per session (`family_bound.go`;
  checked in `admitNew`, `tickets.go` line 216). Rows are never deleted, so
  it is a lifetime bound too.
- Ledger size: `save` refuses and poisons the controller above
  `Bounds.LedgerBytes` (`controller.go`, `save`, line 641). The
  `validBounds` floor has no family term (`controller.go` line 673), so
  families live in the slack. The zq3 example spec has 524,288 bytes of
  slack, 376 rows at 1393 bytes, 188 per session
  (`internal/runtimeprep/README.md`, "Open decision").

**The consequence.** A process that takes a lease creates two families, one
per lane (acquisition and control; ct4 table in
`tools/integration/linux9p/README.md`). So the 2049th lease-taking process
of a session is refused `-ENOSPC` for good, however many have exited. A
build or cron host reaches that.

**What vv4 changes.** Per session, the host keeps rows only for families
whose process has not exited or still has view state. The guest counts
places it holds, and gives a place back once the host can drop the row.
Both bound the same live count, `Bounds.LiveFamilies`.

---

## 2. Invariants that must keep holding

Each invariant names the code or spec that relies on it today, and the
section of this design that keeps it.

**I1. A retired number is never admitted again.**
- Today: a number at or below `Floor` gets a rights-free `RETIRED_ID`
  (`tickets.go`, `ExchangeView` line 85, `retiredAnswer`;
  `recycling.go`, `retiredReply`). A new number must be `High + 1`
  (`admitNew`). The family row is what remembers both
  (`Retained-9p-view-leases.md`, "Identity recycling").
- Risk: once a row is gone, the family reads as `High 0, Floor 0`, and
  number 1 would be admitted as new (rv4, point 2).
- Kept by: the dropped-family gate (3.2). After a drop, no request of that
  family can create a row, a ticket or a charge.

**I2. The terminal seal.**
- Today: `terminalSnapshot` lists the scope's families and wants
  `Floor == High` (`terminal.go`, line 125); `VerifyTerminalSeal` recomputes
  it and compares bytes. A row deleted after the seal would break the
  comparison.
- Kept by: the drop runs only inside `admitNew`, which `ExchangeView`
  refuses for a sealed session before it gets there (`tickets.go` line 58).
  Rows dropped before a seal are simply absent from its snapshot.

**I3. Fenced-session retirement.**
- Today: `RetireFenced` reduces each family of the fenced session to
  `{High, Floor = High, Scope}` (`retireSessionFamilies`), and
  `RetiredScopeClean` checks exactly that (`fenced_retirement_check.go`,
  line 87).
- Kept by: a fenced session never reaches `admitNew` (`ExchangeView`
  line 61, `ErrSessionFenced`), so it is never swept. fh4 code is unchanged.
  `RetiredScopeClean` iterates the rows present, so it accepts the extra
  `Process` field (3.1) and rows that are absent.

**I4. Replay of a protected last VIEW_RETIRE reply.**
- Today: `retire` returns the stored receipt for an exact replay
  (`retirement.go`, `retire`, line 98). Only the latest receipt is kept.
- Changes: a dropped family's receipt goes with its row. A replay after the
  drop is refused `Stale`. Section 3.5 argues that only a guest that already
  lost the reply can send it, that such a guest has already blocked its
  session, and that the drop happens only after the guest has shown it holds
  the reply.

**I5. Identity charges.**
- Today: `Identities` counts ticket rows (`controller.go`, `ledger`
  comment). Families carry no identity charge. `admitNew` charges one
  identity per new ticket and keeps it even when the admission fails
  (`tickets.go` line 239, "Preserve the allocated ticket").
- Kept by: the drop touches no ticket row (a process is eligible only when
  it has none), so `Identities` does not change. The gate refuses a dropped
  family's number 1 before `admitNew` allocates, so no charge is taken.

**I6. The guest never has more live families than the host admits.**
- Today: guest cap 4096 ever created equals host cap 4096 rows ever
  created (`family_bound.go`, `MaxSessionFamilies` comment). A host refusal
  of a view exchange blocks the guest session: `hfs_control_request` takes
  its fault path for every failed exchange that is not an ALLOCATE (tv4
  section of `tools/integration/linux9p/README.md`, read, not run).
- Kept by: section 3.7 proves that the host's rows of a session never
  exceed the places the guest holds, so a conforming guest never meets the
  host bound.

**I7. Credential rows of an exited process stay while it has view state
(tv4).**
- Today: `viewBusy` keeps them while `ViewProcesses` lists the process
  (`controlledvalidation/process_credentials.go`, line 106;
  `viewcontrol/view_processes.go`).
- Kept by: a process is eligible for the family drop only when it has no
  ticket, lease or reservation at all. That is stricter than "not listed",
  so the drop never comes before a view operation the guest can still send
  (3.4).

---

## 3. The design

### 3.0 Two modes, chosen by the signed enrollment

- **Legacy mode**: the enrollment has no `LiveFamilies` bound (3.8). The
  host behaves exactly as today: no `Process` fields written, no gate, no
  sweep, `MaxSessionFamilies` = 4096 rows. Ledger bytes stay byte-identical
  to today's, so every replay test and digest keeps its value.
- **Live mode**: `Bounds.LiveFamilies` > 0. Everything in 3.1 to 3.7
  applies.

A ledger is bound to its enrollment hash (`controller.go`, `loadLedger`,
line 815). So a live-mode ledger is always written by new code from its
first byte, and a ledger written by old code is always legacy. No ledger
ever needs migrating between modes.

### 3.1 Ledger fields

**`family.Process`**, added to `type family` (`controller.go` line 233):

```go
type family struct {
	High, Floor uint64
	Scope       *guestbridge.Context `json:",omitempty"`
	Receipt     string               `json:",omitempty"`
	// Process is the guest process id (Credentials.Process) of the
	// family's credentials (task vv4). Written only in live mode.
	Process string `json:",omitempty"`
}
```

- Type: string, the 36-character UUID text from
  `guestbridge.Credentials.Process`. Encoding: JSON, `omitempty`.
- Written: by `admitNew` when it creates the row, in live mode only.
- Old rows (no field) decode as `Process == ""`. In legacy mode that is
  every row, and nothing reads the field. In live mode `validateLedger`
  refuses a row without it (3.6), which can only be corruption, since live
  mode ledgers are written by new code only.
- Size: about 49 more bytes per row. 1393 + 49 = 1442 < 1536, so
  `FamilyRowBytes` stays. The extended row-size test must measure it.

**`leaseState.Process`**, added to `type leaseState` (`controller.go`
line 280), not to the wire `guestbridge.ViewLease`:

```go
	// Process is the guest process of the lease's credentials (vv4).
	// Written only in live mode.
	Process string `json:",omitempty"`
```

- Written by `grantLease` (new lineage) from `r.Request.Credentials.Process`
  and copied by `renewLease` into the new revision's `leaseState`. A
  shared lease keeps its row; sharers have the same credentials, because
  `sameLineage` compares `CredentialHash` (`tickets.go`, `grantLease` and
  `sameLineage`).
- Why it is needed: a lease row names only `CredentialHash`. Without
  `Process`, the sweep cannot tell which process a lingering lease row
  belongs to (3.3, condition L).
- Reservations need nothing new: `DirtyReservation.Credentials.Process` is
  already there (`tickets.go`, `reserve`).

**No durable tombstone.** The controller keeps no per-family and no
per-process marker. The per-process marker that makes I1 hold is the
bridge's `Exited[process]`, which already exists, is protected in the
provider's bridge snapshot, and is never removed (`credential_recycle.go`
file comment: "the exited marker is never removed";
`guestbridge/result.go`, `finishLifetime`, line 476). 3.2 argues why that is
enough.

### 3.2 What stops number 1 of a dropped family

**The question.** After the rows of process P are dropped, `admitNew` sees
`High == 0` for each of P's family keys. What stops number 1 of one of them?

**Options weighed.**

1. *Rely on the guest's random process id.* ct4 shows a conforming guest
   never uses a released family's credentials again
   (`hfs_view_families_reap` comment, patch 0004 around line 3120). But a
   malicious or broken guest can replay. A replayed VIEW_RELEASE number 1
   would get a ticket row and a permanent identity charge, because
   `admitNew` saves the allocation even when `changeLease` then refuses
   (`tickets.go` line 239; rv4, point 2). `Identities` is shared by all
   domains. **Not enough on its own.**
2. *A per-process "retired" marker in the controller ledger.* It is
   lifetime growth again (about 50 bytes per process), and it duplicates
   the bridge's `Exited` marker. **Not needed.**
3. *The credential gate plus a controller-side check.* **Chosen.**

**The mechanism.** P's rows are dropped only when P has exited (bridge
marker) and P has no lease row and no reservation row (3.3). From then on:

- **Acquisition lane** (VIEW_ACQUIRE, VIEW_RENEW, DIRTY_RESERVE): the bridge
  refuses an exited process `Stale` before the controller sees it
  (`guestbridge/view_response.go`, `exchangeView` line 39, which passes
  `allowExited = false` for these; `service.go`, `admitCredentials`,
  lines 402 and 407). In live mode the controller refuses it too
  (defence in depth, below).
- **Control lane, VIEW_RELEASE**: needs a lease row
  (`tickets.go`, `changeLease`). No lease row of P exists, and none can be
  created: a lease is minted only by VIEW_ACQUIRE or VIEW_RENEW, which are
  refused for P.
- **Control lane, DIRTY_FREEZE**: needs a reservation row (`freeze`). No
  reservation of P exists, and none can be created: DIRTY_RESERVE is
  refused for P.
- **VIEW_QUERY, VIEW_CANCEL**: need an existing ticket row
  (`ExchangeView` line 101, `Permission` when absent). Unchanged.
- **VIEW_RETIRE**: a family with no row is always BLOCKED today
  (`retirementBlocked`: `Through > High`). In live mode it becomes `Stale`
  for an exited process (below).
- **Numbers above 1**: `admitNew` refuses any number other than `High + 1`
  with `Stale` (line 218). Unchanged.

But the control-lane cases above would still allocate before refusing
(I5). So the gate must run **before** `admitNew` allocates.

**The dropped-family gate** (live mode only). In `admitNew`, right after the
`High + 1` check and before the bound check, when the family has no row
(`!known`):

```
if P := r.Request.Credentials.Process; exited(P):
    switch op:
    case VIEW_RELEASE:
        admit only if Leases[r.Lease.ID] exists, equal(row.Lease, r.Lease),
        row.Lease.Scope == scope and
        row.Lease.CredentialHash == digest(r.Request.Credentials)
    case DIRTY_FREEZE:
        admit only if Reservations[r.Reservation.ID] exists,
        equal(row.Reservation, r.Reservation), row.Reservation.Scope == scope
        and equal(row.Reservation.Credentials, r.Request.Credentials)
    default:
        refuse
    on refuse: return fsapi.Stale, change nothing, save nothing
```

And in `retire`, before anything else, in live mode: if the family key has
no row and `exited(r.Credentials.Process)`, return `fsapi.Stale`.

- `exited(P)` is read through the interface of 3.3.
- **Why the VIEW_RELEASE exception is needed.** A process may exit while it
  holds a lease. Its first VIEW_RELEASE creates its control family on the
  host after the exit (the guest's cleanup worker sends it; tv4 section).
  That release finds its lease row and is admitted, as today. A dropped
  process has no lease row, so the exception never applies to it.
- **What "harmless" means.** A replayed or malicious request on a dropped
  family is refused `Stale` with no family row, no ticket row, no identity
  charge, no receipt and no ledger write. The guest sees an exporter ERROR,
  which it maps to `-EPROTO` and treats as an uncertain result that blocks
  the session (tv4 section, read, not run). Only a guest that misbehaved or
  lost a reply gets there.
- **Why `Stale`.** It is the bridge's code for the same refusal
  (`admitCredentials`), and the code rt4 chose for an exited issuer.
- **A guest that reuses a family key.** The key contains the credentials,
  and so the process id. Reusing it means using an exited process's
  credentials. The bridge refuses every new credential revision of an
  exited process (`admitCredentials` line 407) and the acquisition lane for
  existing ones; the gate refuses the control lane. A guest that reuses the
  id of a live process just shares that process's families, which is
  today's behaviour.

### 3.3 The retire trigger on the host

**How the controller learns of the exit: a read, not a call.**

New method on `*controlledvalidation.Provider`, file
`internal/controlledvalidation/process_credentials.go`:

```go
// ExitedProcesses returns the processes of scope whose PROCESS_EXIT the
// bridge applied: the Exited markers of the protected bridge snapshot
// (task vv4). It reads the committed snapshot in a bbolt read transaction
// and takes no provider lock, so the view controller may call it while it
// holds its own mutex. No snapshot yet means no exited process.
func (p *Provider) ExitedProcesses(ctx context.Context, scope guestbridge.Context) (map[string]bool, error)
```

- Arguments: the domain's scope. Result: set of process ids.
- Errors: `fsapi.Unavailable` when the provider is closed; `fsapi.Permission`
  when scope is not the provider's (as `Provider.Check` does); a decode error
  as `fsapi.Stale`. It does not call `Facts.Check` (it reads only protected
  bytes; the controller has already checked facts in `ExchangeView`).
- Implementation: `p.db.View`, read `bucket("bridge")[scope.Session]`
  (the bytes `Restore` returns, `state.go` line 56), decode only
  `struct{ Exited map[string]uint64 }`.
- Idempotent and side-effect free.
- The controller reaches it as `c.config.Providers[scope.Session]`, which it
  already calls under `c.mu` (`EarmarkNumber`, `BindFrozen`,
  `CheckFrozenResult` in `tickets.go`).

**Why the marker is visible early enough.** In the private controlled
profile the bridge builds the result in a staged copy of the session,
including `finishLifetime`'s `Exited[process] = ...`
(`validation_state.go`, `prepareValidationResult`, line 173;
`result.go` line 167). The provider's `Finalize` protects result and
snapshot in one bbolt write before the reply is released (`state.go`,
`Finalize`; `ValidationState` comment: "persisted atomically before
reply"). So **when the guest holds a PROCESS_EXIT answer, the marker is
committed**. This is the property 3.7 rests on. I read it; I did not run
it. Step S3 adds a test for it, and if any profile with a view controller
answers PROCESS_EXIT before `Finalize`, live mode must be refused there.

**Why not a push from `guestbridge/result.go`.** The bridge sets the marker
in the staged result, before the provider's write. A call into the
controller there would commit the drop in the controller's ledger before
(or without) the marker commit in the provider's. A crash in between would
leave rows dropped for a process that, by the source of truth, has not
exited. Repairing that needs a reconciliation on reopen. The read has no
such window: the drop is a pure function of the controller's ledger and a
marker that only ever gets added.

**Crash between the two stores.** There is no write to two stores. The
provider's snapshot is the source of truth for "exited". The controller's
ledger is the source of truth for "dropped". Each is written in its own
single bbolt transaction. A crash before the controller's save keeps the
rows; the next sweep drops them again.

**Lock order and deadlock.** The controller holds `c.mu` and opens a read
transaction on the provider's bbolt file. Nothing waits on `c.mu` while
holding that file's write transaction: admissions take `c.mu` with
`TryLock` (`Controller` comment, `controller.go` line 128), and the
provider's RETIRE transaction calls `ViewProcesses`, which takes no lock
(`view_processes.go`). A bbolt read transaction can wait only for a remap,
which waits only for readers. So no cycle. (Read, not run; step S3 adds a
test that calls it from inside a provider update on another goroutine.)

**When rows are dropped: the sweep.**

New function `(c *Controller) sweepExitedFamilies(ctx, scope) (int, error)`
in a new file `internal/viewcontrol/family_retirement.go`.

- **Where**: only in `admitNew`, in live mode, when the family is new
  (`!known`) and the session holds `LiveFamilies` rows or more. Nowhere
  else.
- **Lock**: `c.mu`, already held by `ExchangeView`.
- **Transaction**: if the sweep dropped anything, `admitNew` calls
  `c.save()` at once, before `ticketCapacity`. So the drop is protected on
  its own, even if the admission is then refused. A failed save poisons
  the controller, as every save does.
- **Scope**: only the requesting session's rows. Other sessions are never
  touched.
- **Preconditions of the call** (all already enforced by `ExchangeView`
  before `admitNew`): not sealed, not fenced, not closed, not poisoned, not
  in `Recovery`.

**The eligibility rule.** A process P of session S is eligible when all of
these hold, and then **all** its rows go together:

- **E. Exited.** `P` is in `ExitedProcesses(S)`.
- **F. Floors.** Every row with `Scope.Session == S` and `Process == P` has
  `Floor == High`.
- **T. No ticket.** No ticket row has `Scope.Session == S` and
  `Request.Credentials.Process == P`. (In live mode a retired ticket row is
  recycled in the same write that retires it, `recycleRetiredTickets`; the
  sealed-session exception cannot apply, by I2.)
- **L. No lease.** No lease row has `Lease.Scope.Session == S` and
  `Process == P`, active or not.
- **R. No reservation.** No reservation row has `Reservation.Scope.Session
  == S` and `Reservation.Credentials.Process == P`, in any status.

Dropping means: for each such row, `delete(Retirements, row.Receipt)` if set,
then `delete(Families, key)`. Nothing else changes: no ticket, lease,
reservation, identity, UUID or source.

**What the sweep deliberately does not look at.**

- **A running recall.** The guest cannot see host recalls, so a rule that
  waited for one would let the guest believe a drop that did not happen
  (3.7). Family rows of an eligible process are named by no recall state:
  by T, L and R it has no ticket, lease or reservation for a recall to
  reference. `compact` is not called by the sweep, so the unanalysed
  "compaction mid-recall" (`retirementBlocked` comment) does not arise.
- **Families of a process with no `Process` field.** Cannot occur in live
  mode (3.6).

**Why F, T, L and R hold for every process whose place the guest gave
back.** See 3.7. In short: the guest gives the places back only when all of
P's families are retired (each RETIRED reply protected before delivery) and
its PROCESS_EXIT is answered. Then:

- F holds: each of P's families on the host got `Floor == High` from the
  protected VIEW_RETIRE whose RETIRED the guest saw.
- T holds: that same write recycled the tickets.
- L and R hold: the last of P's VIEW_RETIREs ran `compact`, whose
  `dropUnreferencedLeases` drops inactive leases and closed reservations
  that no unretired ticket names (`retirement.go`, line 296). Only P's own
  tickets name P's leases and reservations: `changeLease` checks the
  credential hash; `reserve` uses the lease issuer's credentials in a
  conforming guest; a shared lease has one credential hash. An active lease
  implies an unretired GRANTED ticket (`ViewProcesses` comment, relied on
  by tv4), and an open reservation blocks every VIEW_RETIRE of its
  credentials (`retirementBlocked`). So none survive.

A non-conforming guest can break L or R (for example a DIRTY_RESERVE with
Q's credentials on P's lease keeps P's lease row referenced). Then P is
never eligible. That hurts only that guest's own session, which may then
meet the bound.

### 3.4 Order with tv4's rule and rt4's prune

Three things go, each by its own rule:

| What | Goes when | Code |
|---|---|---|
| P's view state on the host (tickets, leases, reservations) | its last VIEW_RETIRE's `compact` | `protectRetirement` |
| P's credential rows in the bridge snapshot | the first claim RETIRE after P is no longer listed by `ViewProcesses` | `pruneSnapshot`, `viewBusy` |
| P's family rows and their receipts | the first sweep after P is eligible | `sweepExitedFamilies` (new) |

- `ViewProcesses` lists P while it has a ticket above its family's floor or
  a reservation that is not CLOSED (`view_processes.go`). Eligibility needs
  no ticket, no lease and no reservation at all. So **eligible implies not
  listed**, never the other way round.
- The rows and the credentials can go in either order. Neither reads the
  other.
- **No window refuses a legitimate late operation.** Every view operation
  the guest can still send for P needs state that blocks eligibility:
  - VIEW_RELEASE needs a lease row (blocks L);
  - DIRTY_FREEZE needs an open reservation (blocks R);
  - VIEW_QUERY and VIEW_CANCEL need a ticket row (blocks T);
  - VIEW_RETIRE of numbers above the floor needs those tickets (blocks T);
  - a guest-preowned release ticket that the host has not seen yet belongs
    to a lease that is still on the host (blocks L).
  The same state keeps P listed, so its credential rows stay too (tv4).
- Before the sweep runs, a late operation finds the rows and works as
  today. After it, by the list above, no legitimate operation remains.

### 3.5 The last VIEW_RETIRE receipt

**When it is deleted.** With its row, in the sweep. Never by VIEW_RETIRE
itself.

**When the guest can still send that exact request again** (read from patch
0004, not run):

- A VIEW_RETIRE goes out from `hfs_view_retire_family`, inside a round that
  holds `session->retirement`. `hfs_view_retire_send` waits for the answer,
  and the round sends one at a time (`hfs_view_retire_mode`, around line
  4841).
- A RETIRED or BLOCKED answer is consumed; the cut is freed
  (`hfs_view_retire_family`, around line 4813). Only an exchange that
  failed keeps the cut for a re-send. A failed control exchange blocks the
  session (tv4 section). So **only a blocked session re-sends a last
  VIEW_RETIRE**.
- On the host, a worker retry of the same cell reuses its retained base and
  does not run the operation again (`guestbridge/transport_ledger.md`,
  "Signing can answer a transient WouldBlock").
- After a host restart, guest RESUME stays blocked
  (`transport_ledger.md`, first paragraph).

**Why the drop comes after delivery for a conforming guest.** The sweep runs
only when the session is at its bound. By 3.7 the guest reaches the bound
only with places that are its own; a family's place is given back only after
its last RETIRED arrived. The rows the sweep finds eligible may include a
family whose RETIRED is still in flight (another process, concurrent). For
that family the receipt can be lost only if its reply is then also lost.

**What a replay after the drop gets.** `Stale`, from the gate in `retire`
(3.2). The guest maps it to `-EPROTO` and keeps the session blocked; its
family keeps its slot until teardown. Nothing on the host changes.

**Accepted cost.** A blocked session whose reply was lost at the same time
as a concurrent sweep ran keeps one family's memory until teardown. The
host stays correct. C9's reconciliation of a cell that was executing a
VIEW_RETIRE when the host stopped is not analysed here (open question Q3).

### 3.6 Host bound

**The bound becomes a bound on rows present.**

- In live mode, `familyRoom(session)` compares the rows with
  `Scope.Session == session` against `Bounds.LiveFamilies`. In legacy
  mode it keeps `MaxSessionFamilies`.
- `admitNew` order in live mode:
  1. `High + 1` check (unchanged);
  2. the dropped-family gate for a new family (3.2);
  3. for a new family at the bound: sweep, save if it dropped anything,
     then refuse `ErrFamilyBound` if still at the bound;
  4. `ticketCapacity` and the rest (unchanged), with `f.Process` set on a
     new row.
  Steps 2 and 3 share one `ExitedProcesses` read.
- If `ExitedProcesses` fails, `admitNew` returns that error (an
  availability failure), not `ErrFamilyBound`, and changes nothing.

**`validateLedger` in live mode** gains three checks, each refused `Stale`:
every family row has a non-empty `Process` and a `Scope`; every lease row
has a non-empty `Process`; per session, rows ≤ `LiveFamilies`. Legacy mode
keeps today's rule (no family count check on reopen, `validateLedger`
comment).

**The `LedgerBytes` floor.** In live mode `validBounds` adds:

```
domains × LiveFamilies × FamilyRowBytes
```

The bound now caps rows present, so this term reserves everything the
families can ever use. This closes open task 1x4's question for live mode.
Legacy mode keeps today's floor; 1x4 stays open there.

**Arithmetic for zq3** (two domains, slack 524,288 bytes above today's
floor, from `internal/runtimeprep/README.md`):

| `LiveFamilies` | term (2 × L × 1536) | fits in 524,288? | concurrent lease-taking processes per session |
|---|---|---|---|
| 128 | 393,216 | yes, 131,072 spare | 64 |
| 170 | 522,240 | yes, 2,048 spare | 85 |
| 256 | 786,432 | no, 262,144 short | 128 |
| 4096 | 12,582,912 | no | 2048 |

**Proposal: `LiveFamilies = 128` for zq3.** It fits the existing
`LedgerBytes` (188 MiB) without touching `WorkBytes`, `HostBytes` or any
other budget. zq3-r28's ledger held 70 family rows over a whole run (same
README), so 128 live per session is above what the lab has used. 256 would
need `LedgerBytes` raised by 262,144 bytes, which at 5 host bytes per
ledger byte costs 1.25 MiB of the 38.8 MiB spare; that is a budget change
for Paul (Q1).

Changing the zq3 spec still changes its enrollment, so the bootstrap
fixture (`tools/lab/retained9p/testdata/bootstrap/`) must be regenerated.

### 3.7 Guest

**The count.** In live mode `session->nr_view_families` means *places
held*: incremented when a family is created (as today, in
`hfs_view_ticket_prepare`), decremented when a place is given back. The
check becomes `nr_view_families == session->enrollment.live_families`
→ `-ENOSPC`, nothing charged. In legacy mode nothing changes.

**Where places are recorded.** Add `u32 family_places` to `struct
hfs_process` (patch 0003, around line 315). In `hfs_view_ticket_prepare`,
when a new family is linked (under `session->lock`), take `processes_lock`,
find the record whose `id` equals `cred->process`, and increment its
`family_places`. If no record exists (the fixtures' credentials, ct4 "A
first rule was wrong"), the place is never given back. That is
conservative.

**When a place is given back: when the process record is released.**
Exactly at the two points where ct4 releases a record, both under
`session->lock`:

- `hfs_process_exit_work` (patch 0003, around line 909), branch
  `!named`: PROCESS_EXIT answered and no family names the process.
- `hfs_view_family_record_take` (patch 0004, around line 3040), called by
  the reap with the last family that names an `answered` record.

At both, in live mode: `session->nr_view_families -= process->family_places`.

**Why that is the right point.** The record is released only when (a) the
guest has P's PROCESS_EXIT answer and (b) every family naming P has been
reaped. A family is reaped only when its floor is at its last number
(`hfs_view_families_collect`), which the guest sets only from a RETIRED
answer. So the guest holds both answers. On the host:

- the `Exited[P]` marker was committed before the PROCESS_EXIT answer
  (3.3), so E holds;
- each of P's families got `Floor == High` in the protected write whose
  RETIRED the guest holds, so F holds; that write recycled the tickets, so
  T holds; the last one ran `compact`, so L and R hold (3.3).

So **every family whose place the guest gave back is eligible at any later
host operation.** The guest never needs a further message, and does not
need to know whether the host has swept yet.

**Why the host never refuses a conforming guest at its bound.**

- Let N be a new family. The guest counts N before it sends N's first
  ticket. So when the host admits N's first ticket, the guest holds
  G ≤ `LiveFamilies` places, N's included.
- Host rows of the session are created only by admitted tickets of guest
  families. After the sweep, every row whose place the guest gave back is
  gone (it was eligible). So the rows left belong to families whose places
  the guest still holds, excluding N, which has no row yet: rows ≤ G − 1 <
  `LiveFamilies`.
- The same holds for several new families in flight: each is counted on
  the guest before it is sent.

**Host refuses although the guest believes it has room.** Impossible for a
conforming guest, by the proof above. It needs a host-side condition the
guest cannot see; the eligibility rule uses none (no recall, no budget). If
it happens anyway (a guest bug), the guest gets an exchange error and blocks
the session, which is today's behaviour for any host refusal of a view
exchange.

**Families that never reach the host.** A family whose tickets were never
admitted has no row. Its place comes back with its record like any other.

**Long-lived processes.** A live process keeps its places, as ct4 keeps its
families. A process that changes credentials adds two places per revision
until it exits (ct4, "A process that changes credentials").

**`view->retiring` sizing** (patch 0004, around line 902) stays
`HFS_VIEW_FAMILIES_MAX`: in live mode the family list is at most the places
held, which is at most `LiveFamilies` ≤ 4096.

### 3.8 Feature negotiation

**The four combinations.**

| Guest | Host enrollment | Result |
|---|---|---|
| old | no `LiveFamilies` | today's behaviour |
| old | with `LiveFamilies` | the old guest's `hfs_go_bounds` accepts exactly eight Bounds fields (patch 0005, around line 4284) and refuses the enrollment `-EPROTO`: the mount fails cleanly |
| new | no `LiveFamilies` | the new guest sees no field and stays in legacy mode (counts families ever created, cap 4096); the host never drops |
| new | with `LiveFamilies` | live mode on both sides |

The dangerous mismatch, a new guest counting live against a host that never
frees, cannot happen: the guest counts live only when the signed enrollment
it verified says so, and the host drops only under the same enrollment.

**Where the bit lives: `Bounds.LiveFamilies`.**

```go
type Bounds struct {
	WorkBytes                                                  int64
	Tickets, ControlTickets, Reservations, Identities, Sources int
	SourceBytes                                                int64
	LedgerBytes                                                int
	// LiveFamilies bounds the view ticket families a session holds at
	// once, and turns on host-side family retirement (task vv4). 0 keeps
	// the lifetime bound MaxSessionFamilies. omitempty keeps every
	// enrollment without it byte-identical.
	LiveFamilies int `json:",omitempty"`
}
```

- `validBounds`: `LiveFamilies == 0` or `2 ≤ LiveFamilies ≤ 4096`, plus
  the floor term of 3.6.
- Guest `hfs_go_bounds`: accept the eight fields, or the eight plus
  `LiveFamilies`; apply the same range and term; store it as
  `enrollment.live_families` and copy it into each mount's enrollment where
  0005 copies the protocol features (around line 3302).
- **Why not a protocol `features` bit.** Feature values are exact tuples
  (`ViewProtocol()`, `TerminalProtocol()`; `IsMappedProtocol` compares
  whole tuples), checked in HELLO and the binding. A new bit changes the
  negotiated tuple for every session. The enrollment field changes only
  enrollments that opt in, and `omitempty` keeps the enrollment hash, the
  profile hash and every existing ledger valid.
- `family_bound.go` says a ninth field "would change every signed
  enrollment". With `omitempty` it changes only enrollments that set it.
  That comment must be updated.

### 3.9 Spec changes

**`docs/spec/Retained-9p-guest-admission.md`, lines 406 to 409.**

Old:
> Permanent family floors and number counters remain monotonic.
> A session creates at most 4096 families over its lifetime; the guest refuses
> a further one (`-ENOSPC`) and the host enforces the same bound itself
> (NoSpace, [identity recycling](Retained-9p-view-leases.md)).

New:
> Family floors and number counters remain monotonic for as long as the
> family's row exists. Without a signed `LiveFamilies` bound a session
> creates at most 4096 families over its lifetime; the guest refuses a
> further one (`-ENOSPC`) and the host enforces the same bound itself
> (NoSpace). With `LiveFamilies` the bound counts the places a session holds:
> the guest gives a process's places back when it releases the process's
> record (PROCESS_EXIT answered and every family of the process retired and
> released), and the host drops the rows of an exited process without view
> state when a session needs room. See
> [identity recycling](Retained-9p-view-leases.md).

**`docs/spec/Retained-9p-protocol.md`, lines 815 to 816.**

Old:
> keeping each of its ticket families only as its counters with the floor
> raised to the highest number it used (these rows still count toward the
> session's host bound of 4096 families).

New:
> keeping each of its ticket families only as its counters with the floor
> raised to the highest number it used (these rows still count toward the
> session's family bound; a fenced session never admits again, so they are
> never retired).

**`docs/spec/Retained-9p-protocol.md`, line 631** ("A protected permanent
floor/tombstone and exact terminal results are required, never a TTL"):
**unchanged.** It is about claim RETIRE (claims), not view families.

**`docs/spec/Retained-9p-view-leases.md`, lines 396 to 405** (start of
"Identity recycling").

Old:
> The protected floor, not a per-ticket
> tombstone, is what keeps a retired number retired: each family's High/Floor
> counters are permanent and numbers are never reused, so the controller
> deletes retired ticket rows at VIEW_RETIRE and returns their identity charge
> (`Bounds.Identities` bounds the tickets alive at once). Because the family
> rows are permanent, a session may create at most 4096 families over its
> lifetime. The guest enforces this (HFS_VIEW_FAMILIES_MAX) and, since uv4,
> so does the controller (`viewcontrol.MaxSessionFamilies`): the first ticket
> of a further family is refused NoSpace before anything is protected, and
> the session's existing families and every other session are unaffected.

New:
> The protected floor, not a per-ticket tombstone, is what keeps a retired
> number retired: while a family's row exists its High/Floor counters only
> grow and numbers are never reused, so the controller deletes retired
> ticket rows at VIEW_RETIRE and returns their identity charge
> (`Bounds.Identities` bounds the tickets alive at once).
>
> Without a signed `Bounds.LiveFamilies` family rows are permanent, and a
> session may create at most 4096 families over its lifetime. The guest
> enforces this (HFS_VIEW_FAMILIES_MAX) and so does the controller
> (`viewcontrol.MaxSessionFamilies`): the first ticket of a further family is
> refused NoSpace before anything is protected, and the session's existing
> families and every other session are unaffected.
>
> With `LiveFamilies` (task vv4) a family row names its process. When a new
> family would exceed `LiveFamilies` rows, the controller first drops, with
> their latest receipts, all rows of every process of the session that the
> bridge has marked exited and that has no ticket, lease or reservation left,
> and only then refuses NoSpace. A dropped family's numbers stay unusable
> without the row: the bridge refuses an exited process's VIEW_ACQUIRE,
> VIEW_RENEW and DIRTY_RESERVE, and the controller refuses Stale, before
> allocating anything, any other request on a family without a row of an
> exited process unless it is a VIEW_RELEASE of an existing lease or a
> DIRTY_FREEZE of an existing reservation of the same credentials (neither
> exists once the rows were dropped). A replay of a dropped family's last
> VIEW_RETIRE is refused Stale; only a guest that lost that reply sends it.
> The guest counts places, not families ever created, and gives a process's
> places back only when it holds both the process's PROCESS_EXIT answer and
> the RETIRED answer of every family of it, so the host's rows never exceed
> the places the guest holds.

Also update, in the same step (not spec files, but they state the old rule):
`internal/viewcontrol/README.md` lines 509 to 510;
`internal/viewcontrol/family_bound.go` and `recycling.go` file comments;
`internal/runtimeprep/README.md` "Open decision" (live mode closes it).

---

## 4. Failure analysis

**Host crash points.**

| Crash after | On reopen | Why safe |
|---|---|---|
| provider commits PROCESS_EXIT (marker), before reply | marker present, rows present | the next sweep drops them; no other store involved |
| sweep in memory, before `save` | rows present | the sweep is a pure function of protected state; it drops them again |
| sweep `save`, before the ticket's own admission | rows dropped, no new ticket | a retry of the same admission finds room and admits as new |
| VIEW_RETIRE's protected write, before its reply is committed in the transport | receipt present unless a sweep ran in between | see 3.5; a sweep needs a new-family admission at the bound in that window |

**Lost replies.**

- Lost PROCESS_EXIT reply: the guest's exit work fails, blocks the session
  and keeps the record (`hfs_process_exit_work`). Places are not given back.
  The host may drop rows; the guest stays conservative.
- Lost last VIEW_RETIRE reply: 3.5.
- Lost reply of a new family's first ticket: the guest's place stays held
  until the record goes; the host row exists or not; both are within the
  bound.

**A guest that lies about exit.** PROCESS_EXIT must come from the exiting
process's own credentials with a newer sequence (`dispatch.go`,
`processExitFresh`, line 148). A guest can still send it early for a live
process. Then the bridge refuses that process's acquisitions, new revisions
and admission ops from then on (`admitCredentials`). The host may drop its
rows once it has no view state. Its later requests are refused, never
granted. The harm stays inside the lying guest's session.

**A guest that reuses a family key.** 3.2, last bullet.

**A guest that claims a place back early** (a buggy guest). The host
refuses its admission at the bound with `ErrFamilyBound`; the guest blocks
the session. The ledger stays within `LiveFamilies` rows, and the
`LedgerBytes` term covers that, so other sessions are unaffected.

**Seal during retirement.** `SealTerminal` and the sweep both run under
`c.mu`, so they are ordered. A sweep before the seal removes rows from the
snapshot it is about to take; after the seal, `ExchangeView` refuses the
session (`tickets.go` line 58), so no sweep runs. `VerifyTerminalSeal`
compares the same rows.

**Fence during retirement.** The fence is set under `c.mu`; afterwards the
session is refused before `admitNew`. `RetireFenced` is unchanged. Its
`retireSessionFamilies` rewrites rows as `{High, Floor, Scope}` without
`Process`; that is fine, since a fenced session never sweeps, and
`validateLedger`'s live-mode `Process` check must therefore exempt rows of
a session in `Fenced` with a `Retired` tombstone.

**Reopen of a ledger written by old code.** Its enrollment has no
`LiveFamilies` (the old code cannot write one), so it is legacy. Nothing
reads or writes the new fields. It may hold more than 4096 rows per session;
it opens as today.

**Reopen of a ledger written by new code.** Legacy enrollment: byte-identical
to old code's ledger. Live enrollment: `validateLedger` checks `Process`
on rows and leases and the per-session count (3.6).

A binary without vv4 cannot serve a live enrollment. Its `Bounds` has no
`LiveFamilies`, so decoding the enrollment drops the field, and `New`
verifies the operator signature over `json.Marshal` of what it decoded
(`controller.go` line 328 and line 338). Those bytes lack the field, so the
signature fails and `New` returns `Permission` before it opens the ledger.
(Read, not run.) **Downgrading a live-mode ledger is therefore refused, not
silently served**; step S2 adds a test that pins it.

**Provider unavailable during the sweep.** `admitNew` returns the error.
The guest's exchange fails and blocks the session. Same class as any
provider failure.

---

## 5. Test plan

### 5.1 Red-first Go tests

`internal/viewcontrol` (new file `family_retirement_test.go`, using the
controller test rig with a fake `ExitedProcesses` source where needed):

- `TestLiveFamiliesDropExitedProcesses` (red before S3): `LiveFamilies` = 4.
  Ten processes in turn acquire, release, retire both families and are
  marked exited. All ten are admitted. Rows present never exceed 4. Each
  dropped row's receipt is gone. `Identities` is unchanged by every sweep.
- `TestLiveFamiliesRefuseLiveProcesses`: four live processes with idle
  families; a fifth new family is `ErrFamilyBound`, and the saved ledger
  bytes are unchanged.
- `TestDroppedFamilyRequestsRefused`: after a drop, VIEW_ACQUIRE 1,
  VIEW_RELEASE 1 (the old lease id), DIRTY_FREEZE 1 and VIEW_RETIRE through
  1 are `Stale`; VIEW_QUERY and VIEW_CANCEL are `Permission`; no family,
  ticket or receipt row appears; `Identities` and the saved bytes are
  unchanged.
- `TestExitedHolderFirstReleaseAdmitted`: a process exits while holding a
  lease; its first VIEW_RELEASE (a new control family) is RELEASED; the
  process is dropped only after both families retired.
- `TestSweepWaitsForEveryFamily`: acquisition family at `Floor == High`,
  release ticket unretired: nothing of the process is dropped; after the
  release retires, both go.
- `TestSweepKeepsLeaseAndReservation`: a lease row (inactive, referenced) or
  a reservation row of the process blocks the drop.
- `TestSweepRunsDuringRecall`: a recall in progress does not stop the sweep.
- `TestSweepNeedsExit`: `Floor == High`, no state, not exited: kept.
- `TestSweepProviderError`: the exit read fails; `ExchangeView` returns that
  error, not `ErrFamilyBound`; nothing changes.
- `TestSweepSaveFailpoint`: crash after the sweep's save and before the
  admission; reopen has the rows dropped and no ticket; the retry admits.
- `TestLegacyEnrollmentByteIdentical`: an enrollment without `LiveFamilies`
  runs a fixed scenario and produces exactly the ledger bytes of `main`
  (record the digest before S2).
- `TestLiveLedgerReopenChecks`: live ledger with a row without `Process`,
  a lease without `Process`, or more rows than `LiveFamilies`: `Stale`. A
  legacy ledger with 4097 rows in a session still opens.
- `TestValidBoundsLiveFamiliesTerm`: the zq3 bounds pass with 128 and 170
  and fail with 171 and 256 at today's `LedgerBytes`.
- `TestFamilyRowBytesCoverTheEncodedRow`: extend with `Process`.
- `TestNoSweepAfterSeal` and `TestNoSweepFencedSession`: seal and fence
  each prevent the drop; `VerifyTerminalSeal` and `RetiredScopeClean` stay
  true.
- `TestLiveDowngradeRefused`: the signed live enrollment, decoded into a
  `Bounds` without `LiveFamilies` (simulating an old binary), fails the
  operator signature check in `New`.

`internal/controlledvalidation`:

- `TestExitedProcessesReadsCommittedSnapshot`: empty without a snapshot;
  contains the process after a PROCESS_EXIT `Finalize`; `Unavailable` when
  closed; callable from another goroutine while a provider update is open.

`internal/controlledruntime` (assembled runtime, real bridge, provider and
controller; extends the rig of `TestExitedLeaseHolderViewOpsAfterCredentialPrune`):

- `TestManyExitedLeaseProcessesBeyondLiveBound` (red before S3):
  `LiveFamilies` = 8; twenty processes in turn take a lease, release it,
  retire both families, send PROCESS_EXIT and a claim RETIRE. All succeed;
  at most 8 rows; credential rows pruned as tv4 says. Mutant "sweep never
  runs": the fifth process fails.
- `TestExitMarkerCommittedBeforeReply`: the provider snapshot holds the
  marker before the PROCESS_EXIT reply is visible on the transport (3.3).
- `TestLateViewOpsBeforeSweep`: tv4's order with a sweep forced in between:
  the late VIEW_RELEASE and VIEW_RETIREs are still answered.
- `TestLastRetireReplayAfterSweep`: documents `Stale` for 3.5.

**Mutants** (each must be killed): the sweep ignores E, F, T, L or R (one
mutant each); the gate is skipped; the gate admits a VIEW_RELEASE without a
lease row; the sweep runs in legacy mode; the sweep saves nothing; the sweep
drops a row but keeps its receipt (`validRecycling` refuses on reopen).

### 5.2 What the rig lacks, and the smallest extension

**Lacks** (ct4 and rv4 sections): the `controlled_received` rig's host
admits only the credentials it was started with, so the `families` scenario
(`ct4_test.inc`, `FAMILY_SETS`) creates its sets' families without sending
their VIEW_ACQUIREs or their PROCESS_EXITs.

**What exists already:** the Go side of the rig accepts additional
credential sets (`newSourceRigDomainsBootstrap(..., additional...)` and
`credentialCaptures`, used by `TestControlledReceivedActualMixedIssuerFloors`
in `host_test.go.txt`; `controlledruntime/producer_test.go` line 208), and
passes them to the consumer as `capture_tuples`.

**Smallest extension (step S1):**

- Go: a rig option that admits K extra credential sets with known process
  ids (K = the number of sets the scenario runs).
- Consumer: `FAMILY_SETS` takes its sets' process ids from that list
  instead of generating them. The worker must check how `consumer.c`
  assigns `hfs_process.id`; if it comes from `uuid_gen`, shim that call to
  return the next id from the list. I have not checked this.
- Consumer: for each set, send one real VIEW_ACQUIRE and its VIEW_RELEASE,
  run a retirement round, then let the exit work send the real
  PROCESS_EXIT (the hook's mark already queues it).

### 5.3 Guest harness tests

- `capture` (ASan): live mode gives places back in both record-release
  paths; not before the PROCESS_EXIT answer; not while a family of the
  process remains; never for a family whose process has no record; legacy
  mode never gives a place back (the ct4 mutant "a released family returns
  its place" must still be killed in legacy mode); at the live bound a new
  set is `-ENOSPC` with nothing charged.
- `controlled_received --scenario families` in live mode with the S1
  extension: 3 × `LiveFamilies` sets run with real exchanges; host rows ≤
  `LiveFamilies` throughout (read from the controller); no `-ENOSPC`, no
  blocked session. Red before the guest step: legacy counting stops at the
  bound.
- `test_build.py` / policy tests: `hfs_go_bounds` accepts eight fields and
  eight plus `LiveFamilies`; refuses out-of-range values and a `LedgerBytes`
  below the new term.

### 5.4 Only a lab run can show

- Real processes, a real exit hook and real timing, for example a parallel
  build in the zq3 workloads: peak places held per session, rows present,
  and no `-ENOSPC` beyond the bound.
- Whether 128 live families per session are enough for the lab's
  workloads (Q1).
- The ledger size and save time with the sweep under load.

---

## 6. Implementation steps

Each step is mergeable and reviewable on its own. Nothing changes for any
existing enrollment until step S6.

| Step | What | Files |
|---|---|---|
| S1 | Rig extension: extra credential sets for `controlled_received`; real VIEW_ACQUIRE and PROCESS_EXIT in `families`; the controlledruntime helper for K processes | `tools/integration/linux9p/tests/controlled_received/host_test.go.txt`, `consumer.c`, `ct4_test.inc`, `run.py`; `internal/controlledruntime/*_test.go` |
| S2 | `Bounds.LiveFamilies` (omitempty), `validBounds` range and term, `family.Process` and `leaseState.Process` written in live mode, `validateLedger` live checks, byte-identity and downgrade tests. In live mode the bound already counts rows present, but nothing drops yet | `internal/viewcontrol/controller.go`, `tickets.go` (`admitNew`, `grantLease`, `renewLease`), `family_bound.go`, new tests |
| S3 | `Provider.ExitedProcesses`; the gate in `admitNew` and `retire`; `sweepExitedFamilies`; all red-first host tests of 5.1 | `internal/controlledvalidation/process_credentials.go`; `internal/viewcontrol/family_retirement.go` (new), `tickets.go`, `retirement.go`, `family_bound.go`, `recycling.go` comments; `internal/controlledruntime` tests |
| S4 | Guest: parse `LiveFamilies`; `family_places` on the record; give places back at record release; live check in `hfs_view_ticket_prepare`; harness tests of 5.3 | patches `0005` (`hfs_go_bounds`, mount enrollment copy), `0003` (`struct hfs_process`, `hfs_process_exit_work`), `0004` (`hfs_lease.h` comment, `hfs_view_ticket_prepare`, `hfs_view_family_record_take`); `tests/capture`, `tests/controlled_received` |
| S5 | Spec and docs text of 3.9 | the three spec files; `internal/viewcontrol/README.md`; `tools/integration/linux9p/README.md` (new vv4 section); `README.md` status |
| S6 | Enable in the lab: zq3 spec `LiveFamilies = 128`, regenerated bootstrap fixture, runtimeprep README; then a lab run | `internal/runtimeprep/spec.go` and README; `tools/lab/retained9p/testdata/bootstrap/` |

S4 needs a guest kernel rebuild. S6 must come after S3 and S4 are both in
the candidate, because an old guest refuses an enrollment with the field.

---

## 7. Open questions

**Q1. The zq3 live bound.** 128 fits today's `LedgerBytes`; 256 needs
262,144 more bytes (1.25 MiB of host budget). *Default: 128; measure peak
places in the next lab run; raise only if a workload meets it.*

**Q2. Is the exit marker committed before the reply in every profile that
has a view controller?** I read it for the private validation profile
(3.3). *Default: S3's `TestExitMarkerCommittedBeforeReply`; `viewcontrol.New`
refuses live mode if the provider does not implement the read.*

**Q3. C9 reconciliation of a VIEW_RETIRE cell that was executing at a host
stop, when a sweep then dropped its family.** Not analysed. Guest RESUME is
blocked after a restart today, so no live guest sees it. *Default: accept;
record it in the C9 notes; revisit when guest RESUME is designed.*

**Q4. The next lifetime bound.** The bridge keeps every `Exited` marker for
the session (`credential_recycle.go`), about 64 bytes each, inside the
8 MiB `bridgeSessionLimit` shared by all sessions
(`guestbridge/restore_state.go`, `exitReserve`). This now bounds a
session's lifetime processes (all of them, not only lease-taking ones). Not
measured; it is of the order of 10^5. *Default: a separate task; not
needed for vv4.*

**Q5. A pre-existing allocation leak, not checked.** For a family that
already has a row, `admitNew` saves a new ticket and its identity charge
even when `changeLease` then refuses (for example a VIEW_RELEASE naming no
lease). Such a ticket has no terminal reply and cannot be retired. I did
not check whether `Facts.Authorize` or the bridge stops such a request
earlier. vv4's gate covers only families without a row. *Default: a
separate task to check and, if real, move the lease and reservation
pre-checks of 3.2 in front of every allocation.*

**Q6. Should a fenced retirement in live mode delete the families
outright?** *Default: no; fh4's reduced rows stay, covered by the
`LedgerBytes` term (one session's worth per domain).*

**Q7. Cost of the exit read.** It decodes the session's bridge snapshot
(up to a few MiB) once per new family. *Default: decode into a struct with
only `Exited`; measure in S3; cache per controller lock hold if it shows
up.*

---

## Appendix: the two ct4 leftovers

**1. Deterministic terminal capture from an exiting process.**

Today a terminal capture (unmount) is exempt from `hfs_capture_owned`'s
exiting-group refusal. If the process's record was already released it gets
a new record; if not, the kept record answers `-ESTALE` (ct4, "One
difference"; patch 0003 around line 1263). The outcome depends on whether
the exit work ran first.

*Recommendation:* make a terminal capture from an exiting thread group
always take the new-record path, ignoring any existing record for that
task, and mark that record so the reap never names it. The bridge already
reserves one credential slot for the terminal observer
(`admitCredentials`, the `credentialLimit--` branch), so the new identity is
funded. Test in `capture`: an exiting group with and without a kept record
gives the same result. Mutant: restore the record lookup. In live mode such
a record has no families, so it affects no place count. I have not checked
that no other path depends on the `-ESTALE`; the worker must.

**2. The exit work's credit return after dropping `session->lock`, against
a concurrent terminal inventory.**

`hfs_process_exit_work` unlinks the record under `session->lock` and
`processes_lock` and returns its credits in `hfs_process_free` after both
are dropped (patch 0003 around line 950); `hfs_view_families_reap` does the
same for families. A terminal inventory that runs between the unlink and
the return may see a credit with no owner. I did not trace whether the
strict Received inventory (`hfs_session_destroy` and patch 0005's
provider inventory) counts such a credit and answers `-EBUSY`; that is the
open part.

*Recommendation:* add a `credits_returning` counter, incremented under
`session->lock` at the unlink and decremented after the credit is returned.
The terminal inventory treats a non-zero counter as transient: it waits for
it (the returns never block on the network) or answers `-EAGAIN` so its
caller retries, never `-EBUSY`. Test in `capture` with an injected delay
between unlink and return. vv4's place return is a counter change under
`session->lock` and adds no new window.
