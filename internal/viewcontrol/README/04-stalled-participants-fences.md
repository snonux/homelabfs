# Durable controlled view controller, part 4 of 5: Stalled recall participants and fenced sessions

> **What:** part 4 of 5 of [Durable controlled view controller](../README.md),
> lines 634-840 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for fencing a guest session that stopped answering a
> recall, and for retiring its rows on the operator's signature. **Sections:**
> stalled recall participants (0a4): when, who, effect, runtime Facts, early
> DRAINED, permanence; retiring a fenced session (fh4); downgrade; limits.
> This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
Stalled recall participants (`participant_fence.go`, task 0a4 after zq3-r11
R11-2). A recall waits for the exact ACKs of every participant and had no
deadline: a guest session whose view worker stopped (it got STALE and
stopped for good, or `hfs_mmap_fail` blocked the view without telling the
host, while the session may still send cleanup traffic; or the guest hung)
held the recall, and with it every other domain's cut-changing admission,
forever.

*When a participant is fenced.* All of these must hold (`fenceable`,
`silentFor`):

- the recall is past RECALL: every participant's STOPPED was accepted, which
  the physical Facts certified (the fixed observer measured the guest
  stopped), quiesceParticipants deactivated every participant lease, the
  session's STOPPED manifest is protected and its STOPPED of this recall is
  in the protected AckArchive (`ArchivedStopped`). A participant missing its
  STOPPED is never fenced: nothing shows that it stopped using its leases;
- the session holds no active lease of any kind, in particular no PAGE lease
  that could authorize a PTE;
- every open reservation of the session is FROZEN in this recall with its
  drain result protected (`CheckFrozenResult`): it has no undrained entry, so
  no dirty byte or frozen call is abandoned. A participant with an undrained
  entry is never fenced (by construction it cannot owe an ACK then: DRAIN
  waits for every drain, so this is defence in depth);
- it owes an ACK of the current phase (`phaseACKs`, the allAcked conditions)
  that is neither learned in the recall nor archived as accepted. A restart
  discards learned ACKs and patch 0004 does not resend an accepted ACK, so an
  archived ACK counts as delivered; otherwise a restart made every live guest
  look stalled (0a4 review round 1);
- its **view worker** sent nothing, no VIEW_POLL (a VIEW_WAIT leg) and no
  VIEW_ACK, for `StalledParticipantBound` (60 s, twice the guest's 30 s
  transport window), counted from the later of its last such request and
  the controller's first sight of the phase. `pulse` counts each such
  request at Exchange's entry, before the controller TryLock and under its
  own small mutex, so a poll that meets contention (WouldBlock) still
  counts; the time is taken under the controller mutex when the count is
  absorbed (`absorbPulse`: in the request's own Exchange once it holds the
  mutex, or for a contended one at the next fence check), which can only
  make a session look more recently alive. A live view worker reposts VIEW_WAIT every 10 ms after EMPTY
  (`hfs_mmap_poll`) and resends a BLOCKED ACK every 10 ms, so it is never
  fenced, however slow its install or delayed its event delivery. Tickets,
  CALLs, QUERY continuations, releases and retirements do not count: a guest
  whose view worker died still sends that cleanup traffic (patch 0003
  `hfs_session_poll_halt`), which would postpone its fence forever (0a4
  review round 2). The clocks are memory only and restart on reopen,
  Disconnect and Recover, so a restart can delay a fence but never hasten
  one.

*Who triggers it.* Every VIEW_POLL and every VIEW_ACK runs the check, never
fencing its own caller (its request is a sign of life); each live domain
polls, so the peers unwedge the recall. After a fence the ACK lets the
recall advance before it is checked. `fenceGuard` refuses a fence that would
leave the recall without participants unless every participant is silent
for the bound and none is the caller.

*What the fence does.* One protected write records `Fenced[session]` (recall,
phase, last sequence, its unchanged domain fence), moves the ledger to
`LedgerSchemaFenced` (5; 3 before task c45), removes the session's event, learned ACKs and
manifest from the recall and, when no participant is left, ends the recall
(no fence advances), so no ledger holds a recall without participants and a
crash leaves either nothing or the whole fence. The other participants then
install and REOPEN as usual, and finishRecall closes the fenced session's
drained reservations with the rest.

*Afterwards.* The fenced session gets `ErrSessionFenced` (fsapi.Unavailable)
for every request: CheckRequest refuses it lock-free (native commands are
exempt; they belong to no guest domain) and every locked path (ExchangeView,
Exchange, acknowledge, admissionBarrier, CheckTarget, SealTerminal,
Disconnect) checks the ledger again, so a request that passed the gate just
before the fence is refused too. The endpoint answers the cell with a
transport error and never retries it; the shared transport stays up.
events() and fenceExhausted skip the session for good. Its domain fence never
advances: its guest never acknowledged REOPEN, so its old leases are never
certified released (the runtime Facts need the fence advance) and it cannot
resume on its stale view. A reopened controller reloads the fences
(`validFenced`).

*Runtime Facts.* `controlledruntime/facts.go` verifies every fence instead of
trusting the row (`validFenced`): a registered domain, its archived STOPPED of
the recall the row names, its fence still the recorded one and no event of
the current recall. Only then does `recallParticipantsComplete` leave it out,
so a bad row cannot make the Facts certify a recall that silently excludes a
live domain. The Facts accept `LedgerSchemaFenced` only with a fence and
`LedgerSchema` only without one (`ValidLedgerSchema`). A retired fence (task fh4) is accepted
without its archived STOPPED only if the Facts themselves verify the
operator's signature over its exact row and this enrollment, with the
operator public key the enrollment was signed with (`NewFacts` takes it;
`validRetired`), and the ledger holds nothing of its scope but minimal
family rows (`viewcontrol.RetiredScopeClean`, the same check the controller
applies to the same bytes). Every physical check of a fenced session,
retired or not, is refused with `ErrSessionFenced` (`refuseFenced`). Neither
rule trusts the controller: a tombstone the operator did not sign, or one
that hides rows, makes the whole ledger Invalid.

*Early DRAINED.* A live participant's DRAINED, sent right after its own
INSTALLED_DRAIN, waits BLOCKED for a peer's INSTALLED_DRAIN. Its bound now
runs from the later of a peer's BLOCKED wait and a fenceable peer's fence
point (its last view-worker request plus the bound), capped at
`StalledParticipantBound` past the DRAINED's own first BLOCKED, so it
outlives the fence of a silent peer (the first ACK after the fence point
fences the peer and the same DRAINED is ACCEPTED) and waits for a peer that
polls without installing for at most 90 s in all before the bound's error.

*A fence is permanent.* There is no unfence path: the fenced enrolled
session is refused for good, across restarts, and cannot be sealed. To bring
that guest back the operator must enroll a new session for it (a new signed
enrollment with a fresh session scope, i.e. a new controller assembly and a
new ledger for the lab profile): the domain inventory is part of the signed
enrollment and the ledger is pinned to its hash, so a re-enrolled guest can
never meet the old ledger.

*Retiring a fenced session* (`fenced_retirement.go`, task fh4). Until
then the fenced session's tickets, families, lineage revisions (its fence
never moves past them), lease and reservation rows and AckArchive rows
stayed charged against the bounds the surviving domains share for the rest
of the enrollment. `RetireFenced` releases them on the operator's signed
word:

- *Authorisation.* The operator signs a `FencedRetirement` (version, this
  controller's EnrollmentHash and the session's exact fence row: recall,
  phase, sequence, fence) with the same Ed25519 key that signs the
  Enrollment (`Config.Operator`); `FencedRetirementStatement` returns the
  statement to sign and `SignFencedRetirement` signs it. An operator command
  was chosen over automatic retirement on re-enrollment because a
  re-enrollment never reaches this ledger (see above), so there is no
  in-ledger event to retire on; only the operator who signed the enrollment
  may give the survivors that capacity back.
- *Preconditions*, under the controller mutex, else `WouldBlock`: no recall
  runs at all (no in-flight recall participation, and the same coarse clause
  VIEW_RETIRE keeps, since dropping lease and lineage rows mid-recall was
  never analysed), the session holds no active lease, and every reservation
  of it is CLOSED (its drain result protected; a fence leaves only drained
  FROZEN reservations, which finishRecall closes). A forged, foreign-
  enrollment or unfenced statement is refused `Permission`; a correctly
  signed statement that does not match the fence row `Stale` (the signature
  is checked first).
- *What is released*, in one protected write with the tombstone: every
  ticket row of the session and its Identities charge, the latest
  retirement receipt of every family it owns, its lease and reservation
  rows, the revision high-water of every lineage of those leases or recorded
  for it in LineageFences, every AckArchive row of its scope and then every
  UUID nothing names any more. Kept: its Domains entry (bounded by the
  enrollment's domain count, and the scope the tombstone is checked
  against), its Fences entry, the Fenced row and each of its families
  reduced to `{High, Floor = High, Scope}`. Families are not a shared bound;
  keeping their counters means ticket monotonicity does not rest on the
  tombstone alone: every number the session ever used is at or below the
  raised floor and gets only a rights-free RETIRED_ID, and a new one would
  have to be High+1.
- *The session stays refused.* The Fenced row stays, now with a `Retired`
  tombstone carrying the operator signature, so the ingress gate, every
  locked path, events() and sealable keep refusing it exactly as before. A
  reopened controller verifies the signature against its operator key and
  enrollment (`validRetiredFences`) and requires that no released row of
  the scope is back (`validFenced`, `holdsSessionRows`, i.e.
  `RetiredScopeClean`); an unretired fence still needs its archived STOPPED.
  The statement builder, signature check and leftover check live in
  `fenced_retirement_check.go` and are shared with the runtime Facts.
- *Durability.* A crash before the write leaves the plain fence and the same
  signed command retires again; a crash after it leaves the tombstone and
  the command is an idempotent replay (nil). Failpoints `fenced-retire` and
  `fenced-retired-protected` mark both points.
- *Not covered here.*
  - Provider-side obligations. The per-session provider's own database
    (controlledvalidation) is not a shared bound and is untouched, so a
    retirement drops the controller's side of obligations that provider may
    still hold: a BLOCKED DIRTY_RESERVE ticket's protected `DeclinedGap`
    whose provider `CloseEarmark` never finished, and any other open
    earmark of the session. They stay in the provider's database, charged
    only against that provider's own limits, and are never resumed: the
    session is never admitted again.
  - Retirement receipts written before q64 name no family (the family's
    `Receipt` is empty), so they cannot be attributed to the session and
    stay in `Retirements`.
  - Lineage revisions written before q64 whose leases are already gone
    cannot be attributed and stay.
  - The command is a host API only: wiring it to the controlled runtime's
    HSC1 control socket and an operator signing CLI (alongside
    `hfs-retained9p-operator`) is a follow-up.

OBSERVE's ledger evidence counts retired fences in `RetiredFenced` (included
in `Fenced`).

*Downgrade.* `Fenced` is omitempty and a ledger without a fence keeps its
schema-2 bytes. The first fence moves the ledger to schema 3, which a binary
before 0a4 (it accepts only schema 2) refuses on reopen instead of serving
the fenced session again. A retirement keeps the Fenced row as its
tombstone, so the ledger stays at schema 3 for good and never silently
returns to schema 2. No new schema number is needed: a 0a4 binary refuses a
retired ledger anyway (its validFenced needs the archived STOPPED the
retirement dropped), and any binary that accepted it would still find the
session in Fenced and refuse it.

*Limits.* Live peers' claims and view exchanges parked behind a stalled
recall still exceed the guest's 30 s window before the 60 s fence; the bound
is a liveness choice, the safety argument above does not depend on its
value. After a restart a guest that does not resend its accepted ACKs keeps
the recall waiting (as before 0a4), but it is never fenced while it talks.
OBSERVE shows fences in the recall history (`fenced` rows) and the ledger
evidence (`Fenced`).

*Guest follow-up (not needed for safety).* The guest could tell the host at
once that its view control failed (an explicit abandon from
`hfs_mmap_fail`), and could resend its current-phase ACK after RESUME so a
restarted recall completes. Both only shorten waits; the host never fences
on a guest's word without the conditions above.

