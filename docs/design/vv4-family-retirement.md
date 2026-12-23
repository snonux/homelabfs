# vv4: the host retires the view families of exited processes (design)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


Status: **design, revised after review rounds 1 and 2; steps S1 to S5
merged; S6 repository part done; candidate and lab run pending.**
Implementation follows the steps of section 6, each as its own task: S1
ox4, S2 px4, S3 qx4, S4 rx4 and S5 sx4 (spec and docs text, which added
this status and the "As built" section) are merged. S6 tx4: Paul chose
`LiveFamilies` 92 on 2026-12-11 (Q1), and the zq3 spec now sets it at the
unchanged `LedgerBytes`, with the bootstrap fixture regenerated; a
candidate built from that `main` (rebuilt guest kernel and host) and its
lab run are pending. Live mode has never run in the lab; the r31 candidate
(built from `bf7cfd2`) stays legacy mode. Where the merged code differs from the body below,
the code is the truth; the differences are listed under "As built". The
body is the reviewed design and is not rewritten. Operator sizing and
failure handling:
[`internal/runtimeprep/README.md`](../../internal/runtimeprep/README.md#view-families-legacy-and-live-mode-tasks-uv4-vv4).

## As built (S1 to S4, recorded in S5)

Each point names where the merged code differs from the design text below,
with the code that shows it.

- **S1 was delivered as the scenario `process-families`, not in
  `families`** (5.2, 5.3). ox4 added `ox4_test.inc` (verbs
  `PROCESS_START`, `PROCESS_EXIT`, `PROCESS_STATE`), the host rig's
  `sourceRig.admitProcesses` and the Go model's `runLeaseProcesses`; the
  record ids come from `consumer.c`'s shim of `uuid_gen`
  (`primitive_process_uuid`). ct4's `families` scenario is unchanged and
  stays guest-local. See the ox4 section of
  `tools/integration/linux9p/README.md`.
- **The exit read takes the caller's cached version.**
  `Provider.ExitedProcesses(ctx, scope, known uint64)` returns a nil set
  without decoding when the stored version equals a non-zero `known`
  (3.3 has no `known` argument). The controller's cache (`exitedSet`,
  `exitCache`) decodes version 0 (no snapshot) every time.
- **No run-time refusal in `New` of live mode without an exit read.**
  `Config.Providers` holds `*controlledvalidation.Provider`, so the
  requirement is the compile-time assertion
  `var _ ExitReader = (*controlledvalidation.Provider)(nil)`
  (`family_retirement.go`). A session without a provider gets Permission
  from the exit read (`readExits`) at its first new family.
- **`SealRowBytes`: measured 1245 bytes, not 1168** (3.6). The round-1
  figure left out the row's key in the seal snapshot. The constant stays
  1280 (`family_bound.go`, `TestFamilyRowBytesCoverTheEncodedRow`), so the
  margin is 35 bytes per seal row, not 112: with the 94 of
  `FamilyRowBytes` (1536 − 1442), 129 bytes per row, about 12 KB per domain
  at 93 rows, not 19 KB. The 3.6 table and its 92/93 edge are unchanged
  (`TestValidBoundsLiveFamiliesTerm`).
- **N3 was a real defect, fixed in the provider** (3.3, Q2). Before vv4,
  `protectSnapshot` skipped an older snapshot and lost its `Exited`
  marker on the recovery path; `TestExitMarkerCommittedOnRecoveryPath`
  pins the fix. `mergeExited` (`controlledvalidation/ledger.go`) merges
  more than 3.3 says: the older snapshot's markers and the credential rows
  of processes the newer one has not marked exited, under a new version,
  charged to the stored snapshot's owner entry and bounded by its
  `RetainedCredit` (`mergedOwnerFits`). If that does not fit, a fallback
  merges the markers plus only the newly exited processes' credential rows
  (their claims must still retire; `TestMergeFallbackKeepsClaimsRetirable`).
  If that does not fit either, it answers NoSpace and writes nothing: the
  resumed exit stays PENDING, every CALL of the session answers
  WouldBlock, nothing frees the credit, and the session has to be ended
  (`TestExitMarkerOverCreditFailsClosed`). An owner entry that does not
  hold the stored bytes is Stale (`TestMergeNeedsTheOwner`).
- **The gate's exception conditions are a second layer** (3.2). Through
  `ExchangeView` the schema decode already binds a quoted lease's
  credential hash and a quoted reservation's credentials to the request,
  so a foreign row is refused before the gate
  (`TestDroppedGateForeignRowsAllocateNothing`); the conditions are kept so
  the gate is sound on its own (`TestDroppedFamilyGateConditions`). The
  outcome is the same as the design's.
- **The controller's gate covers only families without a row** (3.2 says
  the controller refuses the acquisition lane of an exited process "too").
  For a family the sweep kept (the `LastRetire` one) the controller admits
  by today's rules and relies on the bridge, which refuses an exited
  process's VIEW_ACQUIRE, VIEW_RENEW and DIRTY_RESERVE
  (`droppedFamilyGate` comment).
- **Reopen checks** (3.6): `validLiveLedger` requires a Scope on every row,
  fenced sessions included; only the `Process` checks exempt fenced
  sessions. A fenced session's reduced rows keep their Scope, so this
  refuses nothing the design accepts.
- **Sweep save failpoint**: `family-sweep-saved`, after the save
  (`liveNewFamily`, `TestSweepSaveFailpoint`).
- **Guest (S4)**: the exit work's release point is now its own function,
  `hfs_process_exit_answered`; both release points call
  `hfs_process_places_return`; the place is recorded in
  `hfs_view_family_link`; the check is `nr_view_families >=
  hfs_view_families_bound(session)` (3.7 has `==`). `hfs_go_bounds`
  accepts `LiveFamilies` only as the last of nine keys (zx4), which is
  where Go writes it; 3.8 does not fix a position.
- **Tests of 5.1 and 5.3 not built as named.** There is no
  `TestRetireReplySignedWhileSweeping`: the signing retry is tested at the
  controller (`TestSweepKeepsReceiptAcrossSigningRetry` holds `c.mu` to
  force WouldBlock), not through the real `controlledruntime` `viewFloor`.
  There is no `TestLateViewOpsBeforeSweep` and no
  `TestLastRetireReplayAfterSweep`; I did not establish whether other tests
  cover the same sequences. The 5.3 case "3 × `LiveFamilies` sets with real
  exchanges in the guest harness" does not exist: the end-to-end
  `live-families` case stops at `LiveFamilies / 2` processes (written
  before S3); that is task 5y4. More processes than the bound run only in
  Go (`TestManyExitedLeaseProcessesBeyondLiveBound`, 20 at L = 8, rows
  read at the end).
- **The host's refusal at its bound is final for its cell (task 6y4).**
  3.7 and section 4 say the guest gets an exchange error and blocks. Until
  6y4 it did not: `ErrFamilyBound` was a plain NoSpace, which the bridge's
  lane worker (retry ring in `guestbridge/worker.go`, `retryableExecuteError` in `guestbridge/endpoint.go`) retries
  every 10 ms, so the guest got no reply, waited out its 30 s deadline
  (`-ETIMEDOUT`, which also sets `transport_failed`, so even its exempt
  VIEW_RETIREs then stopped with `-EHOSTDOWN`), and the host kept retrying
  the cell, which a later exit and sweep could still have admitted (found
  by 5y4's `live-bound` scenario). Now `ErrFamilyBound` is wrapped
  `guestbridge.Final` (`family_bound.go`): the cell is blocked with class
  `NO_SPACE` at once and the guest fails the exchange `-EPROTO` and blocks,
  as written. Every other NoSpace of the controller stays transient
  (`TestCapacityNoSpaceStaysTransient`).
- **3.9's comment updates in Go** (`family_bound.go`, `recycling.go`) were
  made in S2 and S3, so S5 changes no Go file. The S5 text describes both
  modes in the three spec files, `internal/viewcontrol/README.md`,
  `internal/runtimeprep/README.md` (sizing and failures, once) and a new
  section of `tools/integration/linux9p/README.md`.

**Revision 3.** Review round 2 (same file, section "Round 2") found the
design sound with wording changes only. Revision 3 applies them, with no
design change:

- **R2-N1:** P-G (3.5) now states its timeout exception. After the 30 s
  QUERY deadline the holder stops waiting, but it blocks the session before
  it releases `session->retirement`. A later `Stale` changes nothing for
  that guest. The S4 comment and the 5.3 harness check allow this case.
- **R2-N2:** 3.5 and section 4 say that a fence between a RETIRED protect
  and its check is today's behaviour, not a vv4 case.
- **R2-U1:** "one host session is served by exactly one guest
  `hfs_session`, so there is one `session->retirement` mutex" is stated
  as assumption A-S (3.5), which S4 must verify.

**Revision 2.** Review round 1
(`origin/vv4-design-review-1:REVIEW-vv4-design.md`) found revision 1
(`0aff3d8`) unsound because of B1, and sound with changes once B1 is fixed.
Revision 2 makes these changes:

- **B1, the sweep raced the bridge's re-check of a RETIRED reply.**
  `ExchangeView` returns and drops `c.mu`. Then the bridge calls
  `CheckResponse`, and the mapped producer calls it again when it signs
  (`controlledruntime/producer.go`, `viewFloor`). A sweep in between
  dropped the family and its receipt, so the check answered `Stale` and a
  conforming guest's session was blocked. Fix (3.5): per session, the
  ledger remembers the family of the latest protected VIEW_RETIRE, and the
  sweep never drops it. "All of P's rows go together" is gone. The host
  bound becomes `LiveFamilies + 1` rows while the guest counts to
  `LiveFamilies`. The 3.7 proof is redone with that. The guest-side
  precondition is stated as something S3 and S4 must verify, and the
  red-first test is added (5.1).
- **B2, the `LedgerBytes` term left out the terminal seal snapshot.** The
  term is now `domains × (L + 1) × (FamilyRowBytes + SealRowBytes)`, with
  `SealRowBytes` planned at 1280. The zq3 table and proposal are redone:
  L ≤ 92 fits today's slack, and I now propose **92**. The cost of 128 is
  given. The same hole in legacy mode is noted as a separate matter (3.6).
- **The four false claims** are corrected: I4 and 3.5 (B1); 3.6 "reserves
  everything" (B2); the 5.1 mutant that `validRecycling` was said to kill
  (N1, now a live-mode check); 3.3 named `Finalize` where the normal path is
  `applyAndRecord` (N8).
- **N1–N10** applied: orphan-receipt check in live mode (N1); fenced
  sessions exempt from the live-mode row checks in 3.6 (N2); the recovery
  path of the exit marker becomes an explicit pre-S6 test obligation (N3);
  the exited set is cached per session, keyed by the bucket's snapshot
  version (N4); missing files added to S2 and S6 (N5); 3.3 says condition L
  is needed for I1 (N6); the transport retry rule is stated correctly (N7);
  `applyAndRecord` named (N8); 3.2 says who can reach the new `Stale` (N9);
  line numbers corrected (N10).

**Verdict on option A.** Option A of the rv4 analysis is sound, with these
changes to the shape rv4 sketched:

- **The host learns of the exit by reading, not by being told.** The
  controller reads the provider's protected bridge snapshot, whose `Exited`
  markers are written before the PROCESS_EXIT reply and never removed. A
  push from `guestbridge/result.go` would need a write to two stores that
  cannot commit together. A read needs none (3.3).
- **The host drops rows lazily, when a session needs room.** The drop runs
  inside `admitNew` when a new family would exceed the bound, not at
  PROCESS_EXIT and not at VIEW_RETIRE (3.3).
- **The family of the session's latest protected VIEW_RETIRE is never
  dropped**, so a reply that the bridge is still checking or signing keeps
  its receipt (3.5). This costs one row per session above the guest's count.
- **Live counting is negotiated** by a new, optional signed bound,
  `Bounds.LiveFamilies`. An old host never drops, so a new guest that
  counted live families would be refused by it (3.8).

**Where the facts come from.** Every claim about existing behaviour names a
file and function. "Read, not run" means I read the code and did not execute
it. Where I am unsure, I say so. Line numbers are those of `origin/main` at
`fdef4d3`. The row sizes 1393, 1119 and 1168 bytes were measured by the
round-1 reviewer in scratch tests.

---

## 1. Problem and numbers

**What the host keeps per family.**

- One `family` row in the controller ledger (`viewcontrol/controller.go`,
  `type family`, line 233): `High` (last admitted number), `Floor` (last
  retired number), `Scope` (the owning session's full context) and
  `Receipt` (the key of its latest VIEW_RETIRE receipt).
- One `Retirements` row: that latest receipt (`retirement.go`,
  `protectRetirement`, line 210). Older receipts are deleted.
- After a terminal seal, one more copy of the row inside the seal snapshot
  in `ledger.Terminal` (`terminal.go`, `SealTerminal` and
  `terminalSnapshot`). The sealed session's real rows stay in `Families`.
- The row key is a digest of scope, full credentials, anchor and nonce
  (`tickets.go`, `ticketKeys`, line 913). The credentials include
  `Process`, the guest's random process id (`guestbridge/types.go`,
  `Credentials`). The row itself does not name the process.
- Sizes: 1393 bytes for row plus receipt with the largest counters
  (`TestFamilyRowBytesCoverTheEncodedRow`), planned at `FamilyRowBytes` =
  1536 (`family_bound.go`). A row in a seal snapshot: 1119 bytes, 1168 with
  the `Process` field of 3.1 (round-1 review, scratch test).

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
  checked in `admitNew`, `tickets.go` line 221). Rows are never deleted, so
  it is a lifetime bound too.
- Ledger size: `save` refuses and poisons the controller above
  `Bounds.LedgerBytes` (`controller.go`, `save`, line 641). The
  `validBounds` floor has no family term (`controller.go` line 673), so
  families live in the slack. The zq3 example spec has 524,288 bytes of
  slack, 376 rows at 1393 bytes, 188 per session
  (`internal/runtimeprep/README.md`, "Decided (legacy mode)").

**The consequence.** A process that takes a lease creates two families, one
per lane (acquisition and control; ct4 table in
`tools/integration/linux9p/README.md`). So the 2049th lease-taking process
of a session is refused `-ENOSPC` for good, however many have exited. A
build or cron host reaches that.

**What vv4 changes.** Per session, the host keeps rows only for families
whose process has not exited or still has view state, plus the family of the
session's latest VIEW_RETIRE. The guest counts places it holds, and gives a
place back once the host can drop the row. The guest's bound is
`Bounds.LiveFamilies`; the host's is `LiveFamilies + 1`.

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
- Kept by: the dropped-family gate (3.2) together with eligibility
  condition L (3.3). After a drop, no request of that family can create a
  row, a ticket or a charge.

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
  line 61, `ErrSessionFenced`), so it is never swept. fh4 code is
  unchanged. `RetiredScopeClean` iterates the rows present, so it accepts
  rows with or without the `Process` field (3.1). The live-mode ledger
  checks exempt every fenced session (3.6).

**I4. Replay and re-check of a protected last VIEW_RETIRE reply.**
- Today: `retire` returns the stored receipt for an exact replay
  (`retirement.go`, `retire`, line 98). Only the latest receipt is kept.
  After `ExchangeView` returns, the bridge checks the reply against the
  ledger again: `guestbridge/view_response.go`, `exchangeView`, calls
  `CheckResponse`, which compares it with `retirementReply`, and the mapped
  producer calls `CheckResponse` once more when it signs
  (`controlledruntime/producer.go`, `viewFloor`). Each is a new `c.mu`
  acquisition.
- Risk: a sweep between `ExchangeView` and either check drops the receipt,
  `retirementReply` then answers BLOCKED floor 0, and the check returns
  `Stale` (round-1 review, B1, reproduced in a scratch test).
- Kept by: the sweep never drops the family named by the session's latest
  protected VIEW_RETIRE (3.5). Its receipt therefore stays until the
  session's next protected VIEW_RETIRE, which a conforming guest sends only
  after it received this reply, i.e. after both checks passed. A replay
  after the receipt did go is refused `Stale`; 3.5 shows that only a guest
  that lost the reply sends one.

**I5. Identity charges.**
- Today: `Identities` counts ticket rows (`controller.go`, `ledger`
  comment). Families carry no identity charge. `admitNew` charges one
  identity per new ticket and keeps it even when the admission fails
  (`tickets.go` line 239, "Preserve the allocated ticket").
- Kept by: the drop touches no ticket row (a family is eligible only when
  its process has none), so `Identities` does not change. The gate refuses
  a dropped family's number 1 before `admitNew` allocates, so no charge is
  taken.

**I6. The guest never has more live families than the host admits.**
- Today: guest cap 4096 ever created equals host cap 4096 rows ever
  created (`family_bound.go`, `MaxSessionFamilies` comment). A host refusal
  of a view exchange blocks the guest session. (I read that the guest's
  `hfs_control_request` takes its fault path for every failed exchange that
  is not an ALLOCATE in the tv4 section of
  `tools/integration/linux9p/README.md`; I did not confirm it in the patch.)
- Kept by: section 3.7 proves that after a sweep the host's rows of a
  session never exceed the places the guest holds plus one, and the host
  bound is `LiveFamilies + 1`, so a conforming guest never meets it.

**I7. Credential rows of an exited process stay while it has view state
(tv4).**
- Today: `viewBusy` keeps them while `ViewProcesses` lists the process
  (`controlledvalidation/process_credentials.go`, line 106;
  `viewcontrol/view_processes.go`).
- Kept by: a family is eligible for the drop only when its process has no
  ticket, lease or reservation at all. That is stricter than "not listed",
  so the drop never comes before a view operation the guest can still send
  (3.4).

---

## 3. The design

### 3.0 Two modes, chosen by the signed enrollment

- **Legacy mode**: the enrollment has no `LiveFamilies` bound (3.8). The
  host behaves exactly as today: no new fields written, no gate, no sweep,
  `MaxSessionFamilies` = 4096 rows. Ledger bytes stay byte-identical to
  today's, so every replay test and digest keeps its value.
- **Live mode**: `Bounds.LiveFamilies` > 0. Everything in 3.1 to 3.7
  applies.

A ledger is bound to its enrollment hash (`controller.go`, `loadLedger`,
near line 815). So a live-mode ledger is always written by new code from its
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
  refuses such a row outside a fenced session (3.6), which can only be
  corruption, since live-mode ledgers are written by new code only.
- Size: 49 more bytes per row (measured). 1393 + 49 = 1442 < 1536, so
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
  belongs to, and condition L (3.3), which I1 needs, cannot be checked.
- Size: about 49 bytes per lease, inside the 32 KiB per-identity term of
  the `LedgerBytes` floor (round-1 review).
- Reservations need nothing new: `DirtyReservation.Credentials.Process` is
  already there (`tickets.go`, `reserve`).

**`ledger.LastRetire`**, new (B1):

```go
	// LastRetire names, per session, the family key of the session's latest
	// VIEW_RETIRE that protected a RETIRED floor (task vv4). The sweep never
	// drops that family, so its receipt outlives the bridge's re-checks of
	// the reply. Written only in live mode.
	LastRetire map[string]string `json:",omitempty"`
```

- Written by `protectRetirement`, in the same protected write as the new
  floor and receipt: `LastRetire[scope.Session] = fk`. A BLOCKED answer is
  not saved today and does not change it.
- At most one entry per enrolled domain; about 150 bytes each. Covered by
  the spare inside `FamilyRowBytes` (1536 − 1442 = 94 bytes per planned
  row, times `L + 1` rows per domain).

**No durable tombstone.** The controller keeps no per-family and no
per-process marker. The per-process marker that makes I1 hold is the
bridge's `Exited[process]`, which already exists, is protected in the
provider's bridge snapshot, and is never removed (`credential_recycle.go`
file comment: "the exited marker is never removed";
`guestbridge/result.go`, `finishLifetime`, which starts at line 454 and sets
the marker at line 478). 3.2 argues why that is enough.

### 3.2 What stops number 1 of a dropped family

**The question.** After the rows of process P are dropped, `admitNew` sees
`High == 0` for each dropped family key. What stops number 1 of one of them?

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

**The mechanism.** A family of P is dropped only when P has exited (bridge
marker) and P has no ticket, lease row or reservation row (3.3). From then
on:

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
  (`ExchangeView`, `Permission` when absent). Unchanged.
- **VIEW_RETIRE**: a family with no row is always BLOCKED today
  (`retirementBlocked`: `Through > High`). In live mode it becomes `Stale`
  for an exited process (below).
- **Numbers above 1**: `admitNew` refuses any number other than `High + 1`
  with `Stale`. Unchanged.

The control-lane cases would still allocate before refusing (I5). So the
gate must run **before** `admitNew` allocates.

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
  family's process has no lease row (condition L), so the exception never
  applies to it.
- **The gate is per process, not per family.** The sweep may drop some of
  P's families and keep one (3.5). The kept family has a row and is served
  as today; the dropped ones meet the gate. Neither needs the other.
- **What "harmless" means.** A replayed or malicious request on a dropped
  family is refused `Stale` with no family row, no ticket row, no identity
  charge, no receipt and no ledger write. The guest sees an exporter ERROR,
  which it maps to `-EPROTO` and treats as an uncertain result that blocks
  the session (tv4 section, read, not run).
- **Who reaches the new `Stale` (N9).** The retire gate turns today's
  BLOCKED into `Stale` for any family of an exited process that has no
  row. With 3.5's rule a conforming guest never sends such a VIEW_RETIRE:
  the only VIEW_RETIRE it can still owe is a re-send after a failed
  exchange, i.e. from a session that is already blocked, or a misbehaving
  guest's.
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
// holds its own mutex. No snapshot yet means no exited process. version is
// the snapshot version stored beside it, for the caller's cache.
func (p *Provider) ExitedProcesses(ctx context.Context, scope guestbridge.Context) (exited map[string]bool, version uint64, err error)
```

- Arguments: the domain's scope. Result: set of process ids and the
  `<session>/version` value that `protectSnapshot` writes with the
  snapshot (`controlledvalidation/ledger.go`, `protectSnapshot`, line 198).
- Errors: `fsapi.Unavailable` when the provider is closed; `fsapi.Permission`
  when scope is not the provider's (as `Provider.Check` does); a decode error
  as `fsapi.Stale`. It does not call `Facts.Check` (it reads only protected
  bytes; the controller has already checked facts in `ExchangeView`).
- Implementation: `p.db.View`, read the version, and decode only
  `struct{ Exited map[string]uint64 }` from `bucket("bridge")[scope.Session]`
  (the bytes `Restore` returns, `state.go` line 56) when the caller's
  cached version differs.
- Idempotent and side-effect free.
- The controller reaches it as `c.config.Providers[scope.Session]`, which it
  already calls under `c.mu` (`EarmarkNumber`, `BindFrozen`,
  `CheckFrozenResult` in `tickets.go`).

**Cache (N4).** The gate needs `exited(P)` for the first ticket of every new
family, not only at the bound. Decoding the snapshot under `c.mu` each time
would make every other lane get WouldBlock meanwhile. So the controller
keeps, in memory only, per session, the last exited set and the snapshot
version it was decoded at. Each use reads the version (one key) and decodes
again only when it changed. The cache is never part of the ledger. The
marker set only grows, so a stale cache can only miss a new exit: then the
gate admits by today's rules and the sweep drops less. Both are safe, and
the version read makes the cache exact anyway.

**Why the marker is visible early enough (corrected, N8).** On the normal
path a PROCESS_EXIT reaches TERMINAL only through
`controlledvalidation/execution.go`, `applyAndRecord` (line 337). It writes
`Status = TERMINAL` and the bridge snapshot, which holds `Exited[P]` from
`finishLifetime` (applied in the staged result,
`guestbridge/validation_state.go`, `prepareValidationResult`, line 173), in
one bbolt transaction. `guestbridge/service.go`, `executeCall`, holds
`resultMu` across preparation and protection, and claim RETIRE takes
`resultMu` too. `Finalize` (`state.go`) is the router/recovery path, not
the normal one. The guest releases a record only after its QUERY sees
TERMINAL with code OK, and `finishLifetime` runs only for an OK result
(`encodeOK`). So **on the normal path, when the guest holds a PROCESS_EXIT
answer, the marker is committed.** 3.7 rests on this. (Read, not run;
confirmed by the round-1 reviewer by reading.)

**The recovery path is unsettled (N3) and is a test obligation before S6.**
`protectSnapshot` does not write a snapshot whose `SnapshotVersion` is older
than the stored one. A PROCESS_EXIT left PENDING by an uncertain error, then
a claim RETIRE whose `pruneRetiredSnapshot` writes a newer version, then a
QUERY that resumes the exit through `Finalize`, might end TERMINAL OK with
no marker in the bucket. If so, the guest gives P's places back and the
host never sweeps P: a refusal of a conforming guest at the bound (and the
bridge forgetting the exit, which is pre-existing). **S3 must add
`TestExitMarkerCommittedOnRecoveryPath` for exactly this sequence, and S6
must not start until it passes or the path is fixed.** If the marker can be
lost, the fix belongs in the provider (merge `Exited` into the newer
snapshot), not in vv4.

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
which waits only for readers. So no cycle. (Read, not run, confirmed by the
reviewer by reading; step S3 adds a test that calls it from inside a
provider update on another goroutine.)

**When rows are dropped: the sweep.**

New function `(c *Controller) sweepExitedFamilies(ctx, scope) (int, error)`
in a new file `internal/viewcontrol/family_retirement.go`.

- **Where**: only in `admitNew`, in live mode, when the family is new
  (`!known`) and the session holds `LiveFamilies + 1` rows or more. Nowhere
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

**The eligibility rule, per family.** A family row K of session S, with
`K.Process == P`, is dropped when all of these hold:

- **E. Exited.** `P` is in the exited set of S.
- **F. Floor.** `K.Floor == K.High`.
- **T. No ticket of P.** No ticket row has `Scope.Session == S` and
  `Request.Credentials.Process == P`. (In live mode a retired ticket row is
  recycled in the same write that retires it, `recycleRetiredTickets`; the
  sealed-session exception cannot apply, by I2.)
- **L. No lease of P.** No lease row has `Lease.Scope.Session == S` and
  `Process == P`, active or not.
- **R. No reservation of P.** No reservation row has
  `Reservation.Scope.Session == S` and `Reservation.Credentials.Process ==
  P`, in any status.
- **N. Not the latest retirement.** `K`'s key is not
  `LastRetire[S]` (3.5).

Dropping means: `delete(Retirements, K.Receipt)` if set, then
`delete(Families, key)`. Nothing else changes: no ticket, lease,
reservation, identity, UUID or source.

E, T, L and R are about the process; F and N are about the family. The
revision-1 rule "all of P's rows go together" is dropped: I1 does not need
it, because the gate works per process (3.2), and keeping one of P's
families while dropping the others is safe.

**Condition L is needed for I1, not only for bookkeeping (N6).** Without L,
a lease row of P left behind (for example one kept referenced by another
process's reservation, which only a non-conforming guest creates) would let
the gate's VIEW_RELEASE exception admit number 1 of P's dropped control
family: a retired number admitted again. A later cleanup must not
"simplify" L away; the mutant list in 5.1 pins it.

**What the sweep deliberately does not look at.**

- **A running recall.** The guest cannot see host recalls, so a rule that
  waited for one would let the guest believe a drop that did not happen
  (3.7). Family rows of an eligible process are named by no recall state:
  by T, L and R it has no ticket, lease or reservation for a recall to
  reference. `compact` is not called by the sweep, so the unanalysed
  "compaction mid-recall" (`retirementBlocked` comment) does not arise.
- **Families of a process with no `Process` field.** Cannot occur in live
  mode outside a fenced session (3.6), and fenced sessions never sweep.

**Why E, F, T, L and R hold for every family whose place the guest gave
back.** See 3.7. In short: the guest gives P's places back only when all of
P's families are retired (each RETIRED reply protected before delivery) and
its PROCESS_EXIT is answered. Then:

- E holds: 3.3, normal path (and the N3 obligation).
- F holds: each of P's families on the host got `Floor == High` from the
  protected VIEW_RETIRE whose RETIRED the guest saw.
- T holds: that same write recycled the tickets.
- L and R hold: the last of P's VIEW_RETIREs ran `compact`, whose
  `dropUnreferencedLeases` drops inactive leases and closed reservations
  that no unretired ticket names (`retirement.go`, line 296). Only P's own
  tickets name P's leases and reservations: `changeLease` checks the
  credential hash; `reserve` uses the lease issuer's credentials in a
  conforming guest (`hfs_dirty_reserve` uses `entry->lease->issuer`); a
  shared lease has one credential hash. An active lease implies an
  unretired GRANTED ticket (`ViewProcesses` comment, relied on by tv4), and
  an open reservation blocks every VIEW_RETIRE of its credentials
  (`retirementBlocked`). So none survive.
- N may fail for exactly one family per session. That is what the `+ 1`
  in the host bound pays for.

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
| P's family rows and their receipts | the first sweep after each is eligible | `sweepExitedFamilies` (new) |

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
    to a lease that is still on the host (blocks L);
  - the reply of P's latest VIEW_RETIRE that the bridge is still checking
    or signing keeps its family by N (3.5), as long as it is the session's
    latest protected VIEW_RETIRE, which it is until the guest has received
    it (3.5).
  The same state keeps P listed, so its credential rows stay too (tv4).
- Before the sweep runs, a late operation finds the rows and works as
  today. After it, by the list above, no legitimate operation remains.

### 3.5 The last VIEW_RETIRE receipt

**What the bridge does after the controller answers (corrected, B1, N7).**
`ExchangeView` returns and `c.mu` is released. Then:

1. `guestbridge/view_response.go`, `exchangeView`, calls
   `ViewProtocol.CheckResponse`, which takes `c.mu` again with `TryLock`
   and compares the reply with `retirementReply`. That reads
   `Retirements[retirementKey]`, and without it computes BLOCKED at the
   family's current floor.
2. In the mapped profile the transport signs the response;
   `controlledruntime/producer.go`, `viewFloor`, calls `CheckResponse` a
   third time. Signing can answer WouldBlock, "for example the view
   controller's TryLock while another lane holds it"
   (`guestbridge/transport_ledger.md`). The retry **reuses the retained
   response base, but runs the check of it again** against the ledger as it
   is then.

VIEW_RETIRE runs on the control lane; VIEW_ACQUIRE and DIRTY_RESERVE on the
acquisition lane (`guestbridge/endpoint.go`, `commandQueue`), each lane
with its own worker (`startWorkers`). Only `c.mu` orders them. So an
admission on the acquisition lane can sweep between steps, and a lock
collision there is the documented common case.

**Rule N.** The sweep never drops the family `LastRetire[S]`: the family of
the session's latest VIEW_RETIRE that protected a RETIRED floor.
`protectRetirement` sets it in the same write as the floor and receipt.

**Why one family per session is enough.** This needs a guest-side
precondition:

> **P-G. Every VIEW_RETIRE of a session is sent by a holder of
> `session->retirement`, one at a time. The holder waits for its answer,
> or blocks the session before it releases the mutex.**

**The timeout exception (R2-N1).** `hfs_control` gives up after the 30 s
QUERY deadline with `-ETIMEDOUT` (patch 0003, around line 2979). The host
cell may still be in the control lane's retry ring then. The guest blocks
the session ("QUERY timeout") and returns, and the round releases
`session->retirement`. VIEW_RETIRE is still allowed after a block
(`hfs_after_block_operation`, patch 0002 line 2411). So a later round can
send another VIEW_RETIRE while the first one is still unchecked on the
host. Then the first one's check or signing retry may answer `Stale`, as
in "A guest that breaks P-G" (section 4). That changes nothing for the
guest: its session was blocked before the mutex was released. The host
ledger stays correct. This is the only way a conforming guest sends a
VIEW_RETIRE before it has the previous answer.

> **A-S. One host session (`scope.Session`) is served by exactly one guest
> `hfs_session`, so there is exactly one `session->retirement` mutex per
> host session.**

P-G is about one mutex. If two guest `hfs_session`s could share one host
session, they would hold two mutexes and P-G would not order their
VIEW_RETIREs. The patches key the session by `enrollment.session`, and
neither I nor the round-2 reviewer saw any sharing, but it is not proved
(R2-U1). **A-S is an assumption that S4 must verify by reading** (and
state in the same comment as P-G).

What I read in patch 0004 supports P-G, but it is not proved:
`hfs_view_retire_send` is called only from `hfs_view_retire_family`
(around line 4803), inside `hfs_view_retire_mode`, which holds
`session->retirement` (around line 4854); `hfs_control` waits for the
answer, up to the deadline above; the comment at the 1611 hunk lists the
holders ("Every holder (hfs_view_retire_mode, hfs_retire,
hfs_session_destroy)"). The round-2 reviewer confirmed by reading that the
only `hfs_control` call with `"VIEW_RETIRE"` is in `hfs_view_retire_send`.
**S3 must verify by reading that no other path sends VIEW_RETIRE, and S4
must keep P-G true and assert it, with its timeout exception, in a comment
beside `hfs_view_retire_send`: "the holder waits for its answer, or blocks
the session before it releases the mutex".**

Given P-G: the guest receives a VIEW_RETIRE reply only after the bridge's
check and signing finished (both run before the transport exposes the
response). It sends the session's next VIEW_RETIRE only after that. Only a
protected RETIRED moves `LastRetire[S]`. So while the bridge is still
checking or signing the reply of family K's VIEW_RETIRE, K is
`LastRetire[S]` and the sweep keeps it and its receipt. When a later
VIEW_RETIRE moves `LastRetire[S]` away from K, the guest has K's reply.

- A later VIEW_RETIRE answered BLOCKED does not move it. That keeps K
  longer, which is conservative.
- A later VIEW_RETIRE of the same family K keeps K.
- **A fence between K's protect and K's check is not a vv4 case
  (R2-N2).** `retireSessionFamilies` deletes every receipt of the fenced
  session (`fenced_retirement.go`, line 241), so K's check answers
  `Stale` whatever vv4 does. That is today's behaviour, and the fenced
  session is finished anyway. No sweep runs on a fenced session.

**When a receipt is deleted.** With its row, in a sweep, and only once its
family is no longer `LastRetire[S]`.

**What a replay after that gets.** `Stale`, from the gate in `retire`
(3.2). A conforming guest re-sends a VIEW_RETIRE only after the exchange
failed: a RETIRED or BLOCKED answer is consumed and its cut freed
(`hfs_view_retire_family`, around line 4813), and a failed control exchange
blocks the session (tv4 section). So only a guest whose session is already
blocked reaches this. After a host restart, guest RESUME stays blocked
(`transport_ledger.md`, first paragraph). The guest keeps that family's
memory until teardown; the host stays correct.

**Accepted cost.** One family row per session above the guest's count, and
its seal copy (3.6). C9's reconciliation of a cell that was executing a
VIEW_RETIRE when the host stopped is not analysed here (Q3); rule N narrows
it to a cell whose family is no longer the session's latest.

**Rejected alternative.** `CheckResponse` could rebuild the RETIRED reply
from the request, since `proof_hash` is deterministic. Then it would vouch
for bytes it no longer holds as protected. Not chosen.

### 3.6 Host bound

**The bound becomes a bound on rows present.**

- In live mode, `familyRoom(session)` compares the rows with
  `Scope.Session == session` against `Bounds.LiveFamilies + 1`. In legacy
  mode it keeps `MaxSessionFamilies`.
- `admitNew` order in live mode:
  1. `High + 1` check (unchanged);
  2. the dropped-family gate for a new family (3.2);
  3. for a new family at `LiveFamilies + 1` rows: sweep, save if it dropped
     anything, then refuse `ErrFamilyBound` if still at the bound;
  4. `ticketCapacity` and the rest (unchanged), with `f.Process` set on a
     new row.
  Steps 2 and 3 share one exited-set lookup (cached, 3.3).
- If the exited-set read fails, `admitNew` returns that error (an
  availability failure), not `ErrFamilyBound`, and changes nothing.

**`validateLedger` in live mode** gains these checks, each refused `Stale`.
Every session in `Fenced` is exempt from the first two, because
`retireSessionFamilies` rewrites its rows as `{High, Floor, Scope}` without
`Process` and drops its leases (N2):

- every family row has a non-empty `Process` and a `Scope`;
- every lease row has a non-empty `Process`;
- per session, rows ≤ `LiveFamilies + 1`;
- every `Retirements` key is the `Receipt` of some family row (N1; a live
  ledger has no pre-q64 orphans, so this is exact, and it kills the mutant
  "drop the row, keep the receipt", which `validRecycling` does not:
  `validRecycling` checks only that each row's receipt exists);
- every `LastRetire` value is the key of a family row of that session.

Legacy mode keeps today's rule (no family count check on reopen,
`validateLedger` comment).

**The `LedgerBytes` floor (corrected, B2).** A sealed session never sweeps,
and `SealTerminal` copies every family row of the scope into
`ledger.Terminal` while the real rows stay. So a session's families can use
their rows plus one seal copy each. In live mode `validBounds` adds:

```
domains × (LiveFamilies + 1) × (FamilyRowBytes + SealRowBytes)
```

with `FamilyRowBytes` = 1536 (measured 1442 with `Process`) and a new
constant `SealRowBytes` = 1280 (measured 1168 with `Process`, round-1
review), checked by an extended row-size test. Fenced reduced rows have no
receipt and are smaller than a row, so they are covered. This term covers
everything family rows can use in live mode. Legacy mode keeps today's
floor: task 1x4 decided (2026-12-12) to add no legacy term and change no
budget, since live mode is the fix and the zq3 spec runs it
(`LiveFamilies` 92). A legacy enrollment keeps the risk that a low-slack
ledger overflows `LedgerBytes`
([decision](../../internal/runtimeprep/README.md#decided-legacy-mode-no-family-term-in-the-ledgerbytes-floor-tasks-uv4-1x4)).

**The same hole in legacy mode is a separate matter.** Today a seal also
copies up to 4096 rows per session into `Terminal` with no reserve. That is
not vv4's to fix. Task 1x4 left it as it is: it is part of the accepted
legacy-mode risk, and live mode reserves the seal copies.

**Arithmetic for zq3** (two domains, slack 524,288 bytes above today's
floor, from `internal/runtimeprep/README.md`; 1536 + 1280 = 2816 bytes per
row):

| `LiveFamilies` L | rows per domain L + 1 | term 2 × (L + 1) × 2816 | fits in 524,288? | lease-taking processes per session |
|---|---|---|---|---|
| 64 | 65 | 366,080 | yes, 158,208 spare | 32 |
| 92 | 93 | 523,776 | yes, 512 spare | 46 |
| 93 | 94 | 529,408 | no | 46 |
| 128 | 129 | 726,528 | no, 202,240 short | 64 |

The margin for L = 92 is small in the table, but the planned sizes already
carry their own: 94 bytes per row in `FamilyRowBytes` and 112 per row in
`SealRowBytes`, about 19 KB per domain at 93 rows.

**Proposal: `LiveFamilies = 92` for zq3.** It fits today's `LedgerBytes`
(188 MiB) without touching `WorkBytes`, `HostBytes` or any other budget.
The one lab count is 70 family rows, both sessions together, in a ledger
copy saved about 45 s after zq3-r28's R28-1 T6 block (task 8r4's analysis
in tools/integration/linux9p/README.md, "What held the slots"). That is one
moment of a run that stopped there, not a whole-run peak; 92 live per
session is above it. *(Corrected by task 1x4: this used to say "over a
whole run", which no record shows.)*

**What 128 would cost.** `LedgerBytes` up by at least 202,240 bytes; in
practice by 256 KiB, to 188.25 MiB. At 5 host bytes per ledger byte that is
1.25 MiB of the 38.8 MiB spare in `HostBytes`. The `WorkBytes` rule
(3 × `LedgerBytes` + …) then needs 728.75 MiB, still under the 736 MiB set.
It is a budget change for Paul (Q1).

Changing the zq3 spec changes its enrollment either way, so the bootstrap
fixture (`tools/lab/retained9p/testdata/bootstrap/`) must be regenerated.

### 3.7 Guest

**The count.** In live mode `session->nr_view_families` means *places
held*: incremented when a family is created (as today, in
`hfs_view_ticket_prepare`), decremented when a place is given back. The
check becomes `nr_view_families == session->enrollment.live_families`
→ `-ENOSPC`, nothing charged. In legacy mode nothing changes. The guest
counts to `LiveFamilies`, not `LiveFamilies + 1`.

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

**What the host can drop once a place is back.** The record is released
only when (a) the guest has P's PROCESS_EXIT answer and (b) every family
naming P has been reaped. A family is reaped only when its floor is at its
last number (`hfs_view_families_collect`), which the guest sets only from a
RETIRED answer. So the guest holds both answers. On the host:

- E holds (3.3, normal path; N3 obligation for recovery);
- each of P's families got `Floor == High` in the protected write whose
  RETIRED the guest holds, so F holds; that write recycled the tickets, so
  T holds; the last one ran `compact`, so L and R hold (3.3).

So **every family whose place the guest gave back is eligible at any later
host operation, except possibly the one family `LastRetire[S]`** (rule N).
The guest needs no further message, and does not need to know whether the
host has swept yet.

**Why the host never refuses a conforming guest at its bound (redone with
rule N).**

- Let N be a new family. The guest counts N before it sends N's first
  ticket. So when the host admits N's first ticket, the guest holds
  G ≤ L places, N's included (L = `LiveFamilies`).
- Host rows of the session are created only by admitted tickets of guest
  families. A sweep drops every row whose place the guest gave back,
  except at most one: `LastRetire[S]`. The rows left are therefore:
  rows of families whose places the guest still holds, other than N (which
  has no row yet), at most G − 1; plus at most one more.
- So after the sweep, rows ≤ (G − 1) + 1 ≤ L < L + 1, and `admitNew` finds
  room.
- The same holds for several new families in flight: each is counted on
  the guest before it is sent.
- Without the sweep running (the session is below the bound) the check
  passes trivially.

**Host refuses although the guest believes it has room.** Impossible for a
conforming guest, by the proof above, given P-G and A-S (3.5) and the N3
obligation (3.3). The eligibility rule uses no host-side condition the
guest cannot see (no recall, no budget). If it happens anyway (a guest bug),
the guest gets an exchange error and blocks the session, which is today's
behaviour for any host refusal of a view exchange.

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
	// LiveFamilies bounds the view ticket families a session's guest holds
	// at once (the host keeps at most LiveFamilies + 1 rows), and turns on
	// host-side family retirement (task vv4). 0 keeps the lifetime bound
	// MaxSessionFamilies. omitempty keeps every enrollment without it
	// byte-identical.
	LiveFamilies int `json:",omitempty"`
}
```

- `validBounds`: `LiveFamilies == 0` or `2 ≤ LiveFamilies ≤ 4095`, plus
  the floor term of 3.6 (4095 so that `L + 1` stays within the guest's
  compile-time 4096).
- `internal/controlledruntime/guest_artifacts.go`, `guestViewBounds`,
  mirrors `validBounds` and needs the same range and term (N5).
- Guest `hfs_go_bounds`: accept the eight fields, or the eight plus
  `LiveFamilies`; apply the same range and term; store it as
  `enrollment.live_families` and copy it into each mount's enrollment where
  0005 copies the protocol features (around line 3302).
- The strict Go decoders need no change: `runtimeprep/files.go` and
  `retained9plab/operator.go` `exactSchema` refuse unknown keys, not
  missing ones, so new code reads legacy enrollments unchanged, and old
  binaries refuse a live enrollment there with "unknown field" (round-1
  review, N5).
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
> (NoSpace, [identity recycling](../spec/Retained-9p-view-leases.md)).

New:
> Family floors and number counters remain monotonic for as long as the
> family's row exists. Without a signed `LiveFamilies` bound a session
> creates at most 4096 families over its lifetime; the guest refuses a
> further one (`-ENOSPC`) and the host enforces the same bound itself
> (NoSpace). With `LiveFamilies` the guest counts the places a session
> holds, at most `LiveFamilies`: it gives a process's places back when it
> releases the process's record (PROCESS_EXIT answered and every family of
> the process retired and released). The host keeps at most
> `LiveFamilies + 1` rows and drops the rows of an exited process without
> view state when a session needs room, except the family of the session's
> latest protected VIEW_RETIRE. Every VIEW_RETIRE of a session is sent by
> the holder of its retirement lock, one at a time, after the previous one
> was answered. See [identity recycling](../spec/Retained-9p-view-leases.md).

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
> With `LiveFamilies` (task vv4) a family row names its process, and the
> ledger remembers per session the family of its latest VIEW_RETIRE that
> protected a RETIRED floor. When a new family would exceed
> `LiveFamilies + 1` rows, the controller first drops, with their latest
> receipts, the rows of every process of the session that the bridge has
> marked exited and that has no ticket, lease or reservation left, except
> that remembered family, and only then refuses NoSpace. The remembered
> family keeps its receipt while the bridge still checks and signs that
> reply. A dropped family's numbers stay unusable without the row: the
> bridge refuses an exited process's VIEW_ACQUIRE, VIEW_RENEW and
> DIRTY_RESERVE, and the controller refuses Stale, before allocating
> anything, any other request on a family without a row of an exited process
> unless it is a VIEW_RELEASE of an existing lease or a DIRTY_FREEZE of an
> existing reservation of the same credentials (neither exists once the rows
> were dropped). A replay of a dropped family's last VIEW_RETIRE is refused
> Stale; only a guest that lost that reply sends it. The guest counts places,
> at most `LiveFamilies`, not families ever created, and gives a process's
> places back only when it holds both the process's PROCESS_EXIT answer and
> the RETIRED answer of every family of it, so after a drop the host's rows
> never exceed the places the guest holds plus one.

Also update, in the same step (not spec files, but they state the old rule):
`internal/viewcontrol/README.md` lines 509 to 510;
`internal/viewcontrol/family_bound.go` and `recycling.go` file comments;
`internal/runtimeprep/README.md` "Decided (legacy mode)" (live mode closes it; task 1x4 decided no legacy term).

---

## 4. Failure analysis

**Host crash points.**

| Crash after | On reopen | Why safe |
|---|---|---|
| provider commits PROCESS_EXIT (marker), before reply | marker present, rows present | the next sweep drops them; no other store involved |
| sweep in memory, before `save` | rows present | the sweep is a pure function of protected state; it drops them again |
| sweep `save`, before the ticket's own admission | rows dropped, no new ticket | a retry of the same admission finds room and admits as new |
| VIEW_RETIRE's protected write (floor, receipt, `LastRetire`), before its reply is committed in the transport | receipt present: its family is `LastRetire` and no sweep drops it | C9's handling of the executing cell is Q3 |

**Lost replies.**

- Lost PROCESS_EXIT reply: the guest's exit work fails, blocks the session
  and keeps the record (`hfs_process_exit_work`). Places are not given back.
  The host may drop rows; the guest stays conservative.
- Lost last VIEW_RETIRE reply: the session is blocked by the failed
  exchange; a later re-send gets the receipt while the family is still
  `LastRetire`, else `Stale` (3.5).
- Lost reply of a new family's first ticket: the guest's place stays held
  until the record goes; the host row exists or not; both are within the
  bound.

**A reply re-checked while a sweep runs (B1).** `CheckResponse` in the
bridge and in `viewFloor`, before or after a WouldBlock retry, always finds
the receipt of the session's latest protected VIEW_RETIRE, because rule N
keeps it (3.5). Test in 5.1.

**A guest that lies about exit.** PROCESS_EXIT must come from the exiting
process's own credentials with a newer sequence (`dispatch.go`,
`processExitFresh`, line 148). A guest can still send it early for a live
process. Then the bridge refuses that process's acquisitions, new revisions
and admission ops from then on (`admitCredentials`). The host may drop its
rows once it has no view state. Its later requests are refused, never
granted. The harm stays inside the lying guest's session.

**A guest that reuses a family key.** 3.2, last bullet.

**A guest that claims a place back early** (a buggy guest). The host
refuses its admission at the bound with `ErrFamilyBound`, final for its
cell (6y4, see "As built"); the guest reads `-EPROTO` at once and blocks
the session. The ledger stays within `LiveFamilies + 1` rows per session,
and the `LedgerBytes` term covers that, so other sessions are unaffected.

**A guest that breaks P-G** (two VIEW_RETIREs in flight). Only the later
one's family is kept by rule N; the earlier one's re-check may fail `Stale`
and block that guest's session. The host ledger stays correct. A
conforming guest reaches this only through P-G's timeout exception (3.5),
when its session is already blocked. `Stale` makes the cell `blocked`; it
does not fail the transport (`endpoint.go`, `recordExecuteFailure`).

**Seal during retirement.** `SealTerminal` and the sweep both run under
`c.mu`, so they are ordered. A sweep before the seal removes rows from the
snapshot it is about to take; after the seal, `ExchangeView` refuses the
session (`tickets.go` line 58), so no sweep runs. `VerifyTerminalSeal`
compares the same rows. The seal copy is reserved by the B2 term.

**Fence during retirement.** The fence is set under `c.mu`; afterwards the
session is refused before `admitNew`. `RetireFenced` is unchanged. Its
`retireSessionFamilies` rewrites rows as `{High, Floor, Scope}` without
`Process`; that is fine, since a fenced session never sweeps, and the
live-mode ledger checks exempt fenced sessions (3.6). Its `LastRetire`
entry, if any, still names a present row: the rewrite keeps the keys
(`fenced_retirement.go`, line 244). The rewrite deletes the session's
receipts, so a check still pending for a RETIRED reply answers `Stale`.
That is today's behaviour, not a vv4 case (3.5, R2-N2).

**Reopen of a ledger written by old code.** Its enrollment has no
`LiveFamilies` (the old code cannot write one), so it is legacy. Nothing
reads or writes the new fields. It may hold more than 4096 rows per session;
it opens as today.

**Reopen of a ledger written by new code.** Legacy enrollment: byte-identical
to old code's ledger. Live enrollment: `validateLedger` runs the checks of
3.6.

A binary without vv4 cannot serve a live enrollment. Its `Bounds` has no
`LiveFamilies`, so decoding the enrollment drops the field, and `New`
verifies the operator signature over `json.Marshal` of what it decoded
(`controller.go` line 328 and line 338). Those bytes lack the field, so the
signature fails and `New` returns `Permission` before it opens the ledger.
The strict decoders refuse it even earlier with "unknown field" (3.8).
(Read, not run.) **Downgrading a live-mode ledger is therefore refused, not
silently served**; step S2 adds a test that pins it.

**Provider unavailable during the sweep or gate.** `admitNew` returns the
error. The guest's exchange fails and blocks the session. Same class as any
provider failure.

---

## 5. Test plan

### 5.1 Red-first Go tests

`internal/viewcontrol` (new file `family_retirement_test.go`, using the
controller test rig with a fake exited-set source where needed):

- `TestSweepKeepsReceiptBetweenExchangeAndCheck` (B1; red against
  revision 1's rule, i.e. with rule N disabled): the guest's sequence of the
  round-1 review with L = 4. P.ctl's VIEW_RETIRE is protected by
  `ExchangeView`; before `CheckResponse` runs, a second goroutine admits a
  new family at the bound, which sweeps. Then `CheckResponse` on the
  RETIRED reply returned earlier must vouch for it, and a re-run of the same
  VIEW_RETIRE must return the same receipt. A's rows and P.acq are dropped;
  P.ctl is kept.
- `TestSweepKeepsReceiptAcrossSigningRetry` (B1): the same, with the sweep
  run while `CheckResponse` is held off by a `c.mu` collision (the
  producer's WouldBlock), and `CheckResponse` run again afterwards, as the
  signing retry does. It must vouch for RETIRED. The `controlledruntime`
  variant below drives the real `viewFloor`.
- `TestLastRetireMovesOnlyOnRetired`: a later BLOCKED VIEW_RETIRE leaves
  `LastRetire` unchanged; a later RETIRED of another family moves it, and
  the next sweep then drops the earlier family.
- `TestLiveFamiliesDropExitedProcesses` (red before S3): L = 4. Ten
  processes in turn acquire, release, retire both families and are marked
  exited. All ten are admitted. Rows present never exceed 5. Each dropped
  row's receipt is gone. `Identities` is unchanged by every sweep.
- `TestLiveFamiliesRefuseLiveProcesses`: five live processes' rows; a new
  family is `ErrFamilyBound`, and the saved ledger bytes are unchanged.
- `TestDroppedFamilyRequestsRefused`: after a drop, VIEW_ACQUIRE 1,
  VIEW_RELEASE 1 (the old lease id), DIRTY_FREEZE 1 and VIEW_RETIRE through
  1 are `Stale`; VIEW_QUERY and VIEW_CANCEL are `Permission`; no family,
  ticket or receipt row appears; `Identities` and the saved bytes are
  unchanged.
- `TestExitedHolderFirstReleaseAdmitted`: a process exits while holding a
  lease; its first VIEW_RELEASE (a new control family) is RELEASED; its
  families are dropped only after both retired, and not the one that is
  `LastRetire`.
- `TestSweepPerFamily`: P's acquisition family is dropped while its control
  family is kept as `LastRetire`; requests on the dropped family meet the
  gate, requests on the kept one are served as today.
- `TestSweepKeepsLeaseAndReservation`: a lease row (inactive, referenced) or
  a reservation row of the process blocks the drop of all its families.
- `TestSweepRunsDuringRecall`: a recall in progress does not stop the sweep.
- `TestSweepNeedsExit`: `Floor == High`, no state, not exited: kept.
- `TestSweepProviderError`: the exit read fails; `ExchangeView` returns that
  error, not `ErrFamilyBound`; nothing changes.
- `TestExitedSetCacheFollowsVersion`: the gate decodes the snapshot once per
  snapshot version; a new PROCESS_EXIT (new version) is seen at once.
- `TestSweepSaveFailpoint`: crash after the sweep's save and before the
  admission; reopen has the rows dropped and no ticket; the retry admits.
- `TestLegacyEnrollmentByteIdentical`: an enrollment without `LiveFamilies`
  runs a fixed scenario and produces exactly the ledger bytes of `main`
  (record the digest before S2).
- `TestLiveLedgerReopenChecks`: live ledger with a row without `Process`, a
  lease without `Process`, more than L + 1 rows, an orphan `Retirements`
  key, or a `LastRetire` naming no row: `Stale`. The same rows in a fenced
  session: accepted. A legacy ledger with 4097 rows in a session still
  opens.
- `TestValidBoundsLiveFamiliesTerm`: the zq3 bounds pass with 64 and 92
  and fail with 93 and 128 at today's `LedgerBytes`; 128 passes with
  `LedgerBytes` raised by 256 KiB.
- `TestFamilyRowBytesCoverTheEncodedRow`: extend with `Process`, and add
  the seal-snapshot row measured against `SealRowBytes`.
- `TestNoSweepAfterSeal` and `TestNoSweepFencedSession`: seal and fence
  each prevent the drop; `VerifyTerminalSeal` and `RetiredScopeClean` stay
  true.
- `TestLiveDowngradeRefused`: the signed live enrollment, decoded into a
  `Bounds` without `LiveFamilies` (simulating an old binary), fails the
  operator signature check in `New`.

`internal/controlledvalidation`:

- `TestExitedProcessesReadsCommittedSnapshot`: empty without a snapshot;
  contains the process after a PROCESS_EXIT on the normal path
  (`applyAndRecord`); returns the stored snapshot version; `Unavailable`
  when closed; callable from another goroutine while a provider update is
  open.
- `TestExitMarkerCommittedOnRecoveryPath` (N3, **must pass before S6**):
  PROCESS_EXIT left PENDING by an uncertain error, then a claim RETIRE that
  writes a newer snapshot version, then the QUERY that resumes the exit
  through `Finalize`. If the exit ends TERMINAL OK, the bucket must hold its
  marker.

`internal/controlledruntime` (assembled runtime, real bridge, provider and
controller; extends the rig of `TestExitedLeaseHolderViewOpsAfterCredentialPrune`):

- `TestManyExitedLeaseProcessesBeyondLiveBound` (red before S3): L = 8;
  twenty processes in turn take a lease, release it, retire both families,
  send PROCESS_EXIT and a claim RETIRE. All succeed; at most 9 rows;
  credential rows pruned as tv4 says. Mutant "sweep never runs": the fifth
  process fails.
- `TestRetireReplySignedWhileSweeping` (B1, mapped profile): a VIEW_RETIRE
  whose signing in `viewFloor` hits WouldBlock while an acquisition-lane
  admission sweeps; the retried signing succeeds and the guest-side read of
  the cell returns RETIRED.
- `TestExitMarkerCommittedBeforeReply`: the provider snapshot holds the
  marker before the PROCESS_EXIT reply is visible on the transport (3.3).
- `TestLateViewOpsBeforeSweep`: tv4's order with a sweep forced in between:
  the late VIEW_RELEASE and VIEW_RETIREs are still answered.
- `TestLastRetireReplayAfterSweep`: once its family is no longer
  `LastRetire` and was swept, a replay of the VIEW_RETIRE is `Stale` (3.5).

**Mutants** (each must be killed): the sweep ignores E, F, T, L, R or N
(one mutant each; the L mutant must be killed by a test that admits number
1 of a dropped control family, not only by a row count); the gate is
skipped; the gate admits a VIEW_RELEASE without a lease row; the sweep runs
in legacy mode; the sweep saves nothing; `protectRetirement` does not set
`LastRetire`; the sweep drops a row but keeps its receipt (killed by the N1
check in `validateLedger` and asserted in `TestLiveFamiliesDropExitedProcesses`);
the host bound is `LiveFamilies` instead of `LiveFamilies + 1` (killed by
`TestSweepKeepsReceiptBetweenExchangeAndCheck` at the bound).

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
  return the next id from the list. Not checked (neither by me nor by the
  round-1 reviewer).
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
- `capture` or a code-reading check for P-G: no path calls `hfs_control`
  with `"VIEW_RETIRE"` except `hfs_view_retire_send`, and every caller of
  that holds `session->retirement`; a holder that releases the mutex
  without an answer has blocked the session first (the timeout exception,
  3.5), which the check must allow (a lockdep-style assertion in the
  harness build).
- `controlled_received --scenario families` in live mode with the S1
  extension: 3 × `LiveFamilies` sets run with real exchanges; host rows ≤
  `LiveFamilies + 1` throughout (read from the controller); no `-ENOSPC`,
  no blocked session. Red before the guest step: legacy counting stops at
  the bound.
- `test_build.py` / policy tests: `hfs_go_bounds` accepts eight fields and
  eight plus `LiveFamilies`; refuses out-of-range values and a `LedgerBytes`
  below the new term.

### 5.4 Only a lab run can show

- Real processes, a real exit hook and real timing, for example a parallel
  build in the zq3 workloads: peak places held per session, rows present,
  and no `-ENOSPC` beyond the bound.
- Whether 92 live families per session are enough for the lab's
  workloads (Q1).
- The ledger size and save time with the sweep under load, and how often
  the exited-set cache misses.

---

## 6. Implementation steps

Each step is mergeable and reviewable on its own. Nothing changes for any
existing enrollment until step S6.

| Step | What | Files |
|---|---|---|
| S1 | Rig extension: extra credential sets for `controlled_received`; real VIEW_ACQUIRE and PROCESS_EXIT in `families`; the controlledruntime helper for K processes | `tools/integration/linux9p/tests/controlled_received/host_test.go.txt`, `consumer.c`, `ct4_test.inc`, `run.py`; `internal/controlledruntime/*_test.go` |
| S2 | Record the legacy byte-identity digest first. Then `Bounds.LiveFamilies` (omitempty), `validBounds` range and term with `SealRowBytes`, `family.Process`, `leaseState.Process` and `LastRetire` written in live mode, `validateLedger` live checks, byte-identity, row-size and downgrade tests. In live mode the bound already counts rows present, but nothing drops yet | `internal/viewcontrol/controller.go`, `tickets.go` (`admitNew`, `grantLease`, `renewLease`), `retirement.go` (`protectRetirement`), `family_bound.go`; `internal/controlledruntime/guest_artifacts.go` (`guestViewBounds`); new tests |
| S3 | `Provider.ExitedProcesses` and the per-session cache; the gate in `admitNew` and `retire`; `sweepExitedFamilies` with rule N; verify P-G by reading the series; all red-first host tests of 5.1, including the N3 recovery-path test | `internal/controlledvalidation/process_credentials.go`; `internal/viewcontrol/family_retirement.go` (new), `tickets.go`, `retirement.go`, `family_bound.go`, `recycling.go` comments; `internal/controlledruntime` tests |
| S4 | Guest: parse `LiveFamilies`; `family_places` on the record; give places back at record release; live check in `hfs_view_ticket_prepare`; P-G comment (with its timeout exception) and harness assertion; verify assumption A-S (one guest `hfs_session` per host session); harness tests of 5.3 | patches `0005` (`hfs_go_bounds`, mount enrollment copy), `0003` (`struct hfs_process`, `hfs_process_exit_work`), `0004` (`hfs_lease.h` comment, `hfs_view_ticket_prepare`, `hfs_view_family_record_take`, `hfs_view_retire_send`); `tests/capture`, `tests/controlled_received` |
| S5 | Spec and docs text of 3.9 | the three spec files; `internal/viewcontrol/README.md`; `tools/integration/linux9p/README.md` (new vv4 section); `README.md` status |
| S6 | Enable in the lab, only after `TestExitMarkerCommittedOnRecoveryPath` passes and Q1 is decided: zq3 spec `LiveFamilies = 92` (or 128 with `LedgerBytes` raised), regenerated bootstrap fixture, runtimeprep README; then a lab run | `internal/runtimeprep/spec.go`, `internal/runtimeprep/testdata/zq3-spec.json` (where `LedgerBytes` lives), `internal/runtimeprep/README.md`; `tools/lab/retained9p/testdata/bootstrap/` |

S4 needs a guest kernel rebuild. S6 must come after S3 and S4 are both in
the candidate, because an old guest refuses an enrollment with the field.

---

## 7. Open questions

**Q1. The zq3 live bound.** 92 fits today's `LedgerBytes` with the seal
term and the `+ 1` row; 128 needs `LedgerBytes` raised by 256 KiB (1.25 MiB
of host budget). *Default: 92; measure peak places in the next lab run;
raise only if a workload meets it. Decide before S6.*

**Q2. Is the exit marker committed before the reply on every path?** True
on the normal path (`applyAndRecord`, 3.3). The recovery path through
`Finalize` is unsettled (N3). *Default: `TestExitMarkerCommittedOnRecoveryPath`
in S3, passing before S6; if it fails, fix the provider's snapshot merge.*

**Q3. C9 reconciliation of a VIEW_RETIRE cell that was executing at a host
stop.** Rule N keeps the receipt of the session's latest one; an older one
can only be outstanding after a guest exchange failed. Not analysed
further. Guest RESUME is blocked after a restart today, so no live guest
sees it. *Default: accept; record it in the C9 notes; revisit when guest
RESUME is designed.*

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
lease). Such a ticket has no terminal reply and cannot be retired. In live
mode it also keeps its process from ever being eligible (condition T).
Only a misbehaving guest is affected. I did not check whether
`Facts.Authorize` or the bridge stops such a request earlier. vv4's gate
covers only families without a row. *Default: a separate task to check
and, if real, move the lease and reservation pre-checks of 3.2 in front of
every allocation.*

**Q6. Should a fenced retirement in live mode delete the families
outright?** *Default: no; fh4's reduced rows stay, covered by the
`LedgerBytes` term.*

**Q7. Cost of the exit read.** Settled by the version-keyed cache (3.3,
N4). *Default: as designed; measure the miss rate in the lab.*

**Q8. The seal reserve in legacy mode.** Today's legacy floor reserves
neither the rows nor their seal copies. *Default was: leave to task 1x4.*
*Decided by 1x4 (2026-12-12):* no legacy reserve; legacy mode keeps the
overflow risk, live mode reserves both.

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
