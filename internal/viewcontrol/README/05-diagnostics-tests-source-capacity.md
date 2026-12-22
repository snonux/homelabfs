# Durable controlled view controller, part 5 of 5: Recall diagnostics, tests and source capacity

> **What:** part 5 of 5 of [Durable controlled view controller](../README.md),
> lines 841-955 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the recall and BLOCKED evidence in OBSERVE, the
> limits of the tests, source credit, release closure and shared lease
> holders. **Sections:** recall history (ce4); BLOCKED reasons (2h4); what the
> tests use and do not prove; Source capacity and pressure refinement, with
> shared lease holders (q84). This summary is not normative; the text below
> decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
Recall history (`recall_history.go`, task ce4). Because that pruning drops
everything about finished recalls, zq3-r14..r16 could not reconstruct recall
latency. The controller therefore keeps a diagnostic ring of its last
`RecallHistoryLimit` (64) recalls in memory, outside the protected ledger: it
changes no ledger byte, digest, reply or recall decision, and no pruning,
compaction or recycling can drop it; a reopened controller starts empty. Each
record names the trigger (kind, opcode, requesting domain), the scope (`ALL`
or `DOMAIN`) and participants, the start (wall-clock UTC) and, as monotonic
microsecond offsets, every protected phase start with the time its event
issue took, every accepted ACK (domain, phase, sequence, how many BLOCKED
replies and how long the same bytes waited for their physical observation,
and the accepting validation time) and the end. A record keeps at most
`RecallAckLimit` (32) ACK rows of about 130 bytes, so the ring is at most
about 320 KiB plus participant lists (about 160 KiB with three domains).
`Controller.History` copies the ring under the controller mutex and, outside
it, keeps the newest records whose complete encoding fits
`RecallEvidenceBytes` (32 KiB), which the controlled runtime's OBSERVE reports
as `controller.recalls`, together with `advances`, the count of advance
grants (task xf4, see above). That bounds only the history's share of a reply; an
overflow from other sections still takes the documented fallbacks (oversized
OBSERVE refused, RESTART `EFFECT_UNREPORTABLE`).

BLOCKED reasons (`blocked_reasons.go`, task 2h4). A BLOCKED reply does not say
why, and zq3-r19 (R19-1) could not tell an expected-target BLOCKED from a
capacity one without decoding `viewcontrol-v1.db`. The same history therefore
records each BLOCKED decision of `expectedMismatch` (reason
`EXPECTED_MISMATCH`: the stale expectation's retry after its recall) and of
`grantLease`/`shareLease` and acquire's `remember` (reason `CAPACITY`, with
`bound` one of `SOURCES`, `CONTROL`, `IDENTITY`, `LEASES`, `REVISIONS`,
`LINEAGES`; `grantBound` names the first failing bound in `grantFits`' check
order). OBSERVE carries it as `controller.recalls.blocked`:
`expected_mismatch` and `capacity` counters since the controller opened,
`omitted`, and `recent`, the newest `BlockedHistoryLimit` (16) decisions
oldest first, each with `ticket` (the ledger's ticket key, family digest `/`
number), `domain`, `opcode`, `reason`, `bound` (omitempty) and `at_utc`. It is
omitempty, so a history without any BLOCKED encodes exactly as before 2h4, and
consumers that predate it ignore it. Like the rest of the history it is memory
only (no ledger schema change, no reply or decision change; a replayed saved
BLOCKED is not a new decision) and is part of the `RecallEvidenceBytes`
wrapper: about 4 KiB at most, trimmed oldest first before it could crowd out
the bound. Other BLOCKED replies (renewal, reservation, retirement, ACK
waits) are not recorded.

Tests use actual temporary OS files, journals, service/planner, controlled claim
providers and bridge dispatch. Physical/native/enrollment verifiers are explicit
primitive-boundary shims requiring exact declared observations; they prove no
installed platform behavior. Tests also explicitly call the trusted
`Provider.Allocate` before ordinary CALL. Automatic ordinary-number allocation,
endpoint restoration and daemon/guest enrollment wiring remain concrete runtime
driver work for the later artifact/base gates. Frozen ordinary numbers are
allocated by the real EarmarkNumber/BindFrozen path here. No normal owner-disk wait
or origin-placement rule is introduced: future normal integration still requires
original-origin durability plus distinct owner/partner RAM, without owner-disk
wait.

## Source capacity and pressure refinement

Source snapshot slots and source byte credit are separate. Before DIRTY_RESERVE
can authorize a PTE, metadata-only projection accounts complete sparse growth to
every outstanding page's maximum end, the aggregate across physical objects,
per-write receipts and conservative scalar/catalog widths. Multiple pages in the
same object charge its maximum extent rather than independent payload copies.
Actual controlled plans preflight their complete mutation/pin effects before
plan/effect protection; native journal effects perform the same worker preflight,
including a creation/truncate-open's following pin. The sizing path projects
catalog metadata only and never allocates the future hole/payload. No accepted
drain may make its final source cut unrepresentable or strand INSTALL_DRAIN.

An issued lease's funded VIEW_RELEASE starts recall when needed (scoped to the
releasing domain for a clean READ lease, see above) and returns
protected PENDING. Thus a guest can initiate pressure progress through its
independent control family even while an unknown/refused acquisition-family
number bars a pressure READ. RELEASED still requires actual old-epoch quiescence,
drain/install/reopen and exact source closure; PENDING replay cannot release it.
That closure is per lease (task g84): the controlled runtime's Facts certify a
release once the lease's lineage is inactive, holds no open reservation and a
recall of its domain completed after the grant (lease fence below the domain
fence). Newer leases of the same domain, granted after that REOPEN, keep their
own authority and do not hold the older release; the guest serializes a mount's
releases on one cleanup worker, so waiting for them deadlocked until the guest's
30 s exchange timeout failed the mount. Retirement still waits for every lease
and reservation of the domain.

Shared lease holders (`lease_holders.go`, task q84). grantLease hands the
active lease of a lineage to every acquisition of that lineage, and the guest
acquires a separate guest lease object per observation, each released on its
own preowned control ticket. The lease state counts the extra holders
(`Sharers`, omitted when zero so unshared ledger entries keep their bytes);
each holder reserves one release credit. For a DOMAIN (observation) lease a
release while another holder remains answers RELEASED without a recall and
leaves the lease active; only the last holder's release recalls and is
certified per lease as above (an observation lease's last holder needs no
recall since je4, see above). Before q84 the first release recalled the
domain under the other observation still in flight (guest ESTALE, refused
admission, as zq3-r9 R9-1). A shared PAGE or OBJECT (cache) lease keeps the
recall path for every holder, because the guest blocks its session on a
RELEASED cache object it still publishes; there a non-last holder's certified
RELEASED only returns its reference and credit.

A DIRTY_RESERVE that was never granted and has protected BLOCKED history cannot
be retired while its promised ordinary number remains unbound. CANCEL stages the
exact original binding and proposed CANCELLED reply, closes the next typed number
gap with that reply id, and only then publishes/permits retirement. This uses
verified never-granted history and source checks, not absence inferred from an
unrecorded request. Unknown/unadmitted requests still retry their original bytes
and number first. The all-guest pressure regression exercises that complete
sequence without a native observer or third ticket family.

For controlled runtime release completion, an authenticated VIEW_QUERY can resume
only its exact protected PENDING VIEW_RELEASE. The locked controller privately
binds the actual outer observation, full scope/ticket/issuer and original payload
to its concrete Controller/Facts/Service assembly for that synchronous callback.
The borrow expires on return. Facts still rechecks current native identity and
all source/physical obligations; no public context constructor or generic
operation authorization bypass is supplied.
