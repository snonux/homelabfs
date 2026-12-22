# Durable controlled view controller, part 2 of 5: Recall scope, observation leases and view advance

> **What:** part 2 of 5 of [Durable controlled view controller](../README.md),
> lines 95-395 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for which operation recalls which domain, and the
> releases, grants, CALLs and OPENs that need no recall. **Sections:** recall
> scope (784); unstopped observer fence (w35); scoped expected-target recalls
> (e84, wf4); recall-free observation release (je4); guest-requested view
> advance (xf4); own observation leases (vj4); read-only OPEN (z94). This
> summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
Recall scope (`recall_scope.go`, task 784 after zq3-r8 R8-1). Authority
reductions (PROCESS_EXIT, DESCRIPTION_CLOSE, FORGET, DESCRIPTION_RELEASE)
conflict with no lease and only with their own domain's open reservations, so
a peer's lease never makes them start a recall; the lock-only PROCESS_EXIT and
DESCRIPTION_CLOSE keep the cut and the recall barrier never holds them, while
FORGET/DESCRIPTION_RELEASE may append lifetime state and wait while a recall
installs a cut. A clean READ release of a domain without EXCLUSIVE_DIRTY leases
or open reservations starts a recall of that domain only
(`recallState.Domain`; a guest observation lease's release starts none since
je4, see below): other domains get no event, keep their leases and
fences, and their cut-preserving reads (every read but LOOKUP, which may
journal a HandlePin), READ acquisitions/renewals and lock-only reductions proceed.
Anything that may change the cut, LOOKUP included, waits for any recall.
Dirty, exclusive and conflict recalls stay all-domain with the global
barrier. The guest takes observation leases with expected_target = its
installed view, so a cut move admitted under peer leases (FORGET, a final
DESCRIPTION_RELEASE, a pinning LOOKUP) makes the peer's next observation hit
the expected-target mismatch; since e84 and wf4 that recall is scoped to the
observing domain while no peer lease could show stale state (see "Scoped
expected-target recalls" below) and all-domain otherwise. `Domain` is `omitempty`, so
all-domain recalls keep their exact schema-2 bytes; downgrading while a
scoped recall is in flight is unsupported.

Unstopped observer fence (`unstopped_fence.go`, task w35, zq3-r38 R38-3). A
participant that owes its STOPPED and whose view worker has been silent
for `StalledParticipantBound` is fenced in RECALL when every active lease
it holds is an observation lease (Targeted DOMAIN READ) and it has no open
reservation; those leases are revoked in the same write (`Fenced` row,
phase RECALL, `Revoked`). Every later request of it is refused, so a guest
that was only paused cannot read from its old cut. Any other lease kind
keeps the recall waiting for the certified STOPPED.

Scoped expected-target recalls (`mismatch_scope.go`, `observed_cuts.go`,
task e84 after zq3-r14..r17). An observation acquire whose expected_target
is not the current cut starts the recall that installs the current cut in
the requesting domain, then answers BLOCKED for the old view.

*What an all-domain mismatch recall protected.* The requester needs a fresh
view of the current cut, which any recall covering its domain gives it.
A peer needs the recall only if its view could show something the current
cut no longer holds. A peer without an active lease cannot serve from its
view at all: every VFS read first takes its own observation lease on its
installed view and so hits its own mismatch (and mappings fault under PAGE
leases; see the je4 section). A peer with an active Targeted observation
lease (every holder acquired it with expected_target equal to its target)
has that target installed (an advance holder, task xf4, may not have adopted
it yet, but its view is cacheless and serves nothing under the unadopted
lease, a guest obligation of xf4 step B, so it shows nothing a reinstall
could change); if that cut shows the same client-observable
state as the current cut, reinstalling the current cut changes nothing it
can see. An untargeted (discovery or renewed) lease says nothing about the
installed view: in the `hfs_mmap_bootstrap` loop the view can be older than
the lease target, so such an active peer lease keeps the all-domain recall.

*Pin-only moves versus observable changes (e84 background).* Under e84 the
scope classified the expected cut against the current one; since wf4 it no
longer does (see "Idle peers" below), and the classification and digests
described here are used only to compare active peer leases' cuts with the
current cut. HandlePin/HandleRelease records
(a pinning LOOKUP or OPEN of a non-root object, a FORGET or final
DESCRIPTION_RELEASE that reclaims nothing) change only the catalog's
position, pins and duplicate-operation receipts; storage validation lets them
touch no object or entry. Every mutation (data, attributes, namespace) and
every Reclaim changes an object, an entry, a retired allocation or a payload.
In the controlled service a final DESCRIPTION_RELEASE or FORGET of an
open-unlinked file journals only HandleRelease: the Reclaim comes from the
fsservice reaper, which runs only with a ReclamationPolicy (the controlled
service has none), so the unlinked object stays, unchanged and unreachable
by name, and the move is pin-only. A Reclaim, once journaled, removes the
object and retires its allocation, an observable change
(`TestObservableCatalogOnRealStore`, `TestOpenUnlinkedFinalReleaseMismatch`).
`fsservice.ControlledViewSource.ObservableDigest` hashes exactly the
observable part (journal incarnation, epoch and serving generation, the
catalog without position/pins/receipts, every payload byte), so equal
digests mean equal observable state. The controller compares endpoint cuts,
not journal records, which is at least as strict: a change that was later
undone shows nothing, and any surviving change fails the comparison.

*Idle peers (task wf4, zq3-r18 H1).* Until wf4 the scope also required the
expected cut to be observably equal to the current one (a pin-only move), so
every mismatch after a mutation recalled all domains. That condition
concerns only the requester's view, which the recall replaces either way.
A peer lease on a pre-mutation cut is caught by the peer-lease comparison.
A peer with no active lease and no open reservation is in the state the
mutating CALL already left it in: a CALL conflicts only with active leases,
so it recalled nothing there, and je4's recall-free release produces such
idle stale views routinely. The guest serves nothing from that view without
a lease (no PTE without a PAGE lease, dentries revalidate through an
observation, attributes never become timeless permission); the peer's pins
are lifetime references, not cache authority. Its own next observation
mismatches and recalls it. In zq3-r18 T1 m1 was idle, and three of the four
EXPECTED_TARGET recalls were all-domain (7.5-9.7 s each).

*Scoped when.* The recall covers only the requesting domain when the request
is READ, the domain holds no EXCLUSIVE_DIRTY lease and no open reservation
(nothing to freeze or drain, exactly like a scoped release recall), no
domain holds an open reservation, and every active peer lease is Targeted
with a cut of the current digest (or no peer holds one). The scoped recall's
barrier rules are those of task 784: every cut-changing op of every domain
waits for it, so it installs one stable cut. Everything else (EXCLUSIVE_DIRTY
request, dirty requester, an open reservation anywhere, an untargeted active
peer lease or one on an observably different or unknown cut) keeps the
all-domain recall. A peer lease that survives a scoped mismatch recall
still sits on its pre-move cut, so its later release keeps the scoped
release recall of the moved cut (je4's current-cut condition).

*Remembered digests.* The controller keeps, in memory only, the observable
digest of the last `observedCutLimit` (64) cuts it retained, keyed by the
full cut identity (including the SHA-256 of the complete State), so a target
finds exactly the digest of its own bytes. Under e84 this let the expected
cut be classified after pruning had dropped it (the guest retires answered
tickets promptly, compaction drops released leases, pruning then drops the
cuts only they pinned). Since wf4 only active peer leases are compared, and
leases pin their cuts, so the cache only saves recomputing digests; an
unknown peer digest still keeps the all-domain recall. Eviction drops cuts
of another journal incarnation first, then the lowest position. It is not
part of the protected ledger: no ledger byte, digest or reply changes, and a
reopened controller starts empty. The replay
`TestZQ3PinningObservationsScopeMismatchRecalls` (pinning LOOKUPs, GETATTRs
and FORGETs on two mounts, retiring tickets after each observation) goes
from 9 recalls (6 all-domain + 3 scoped) before e84 to 12 recalls, all
scoped, with it: more recalls in total, because a peer's view is no longer
refreshed by another domain's recall, but no global barrier and fewer
domain stops (12 instead of 15).

Recall-free observation release (`observation_release.go`, task je4 after
zq3-r14..r17). Every guest VFS read takes a DOMAIN READ observation lease with
expected_target = its installed view and releases it when the request ends.
Before je4 the last holder's release started a scoped recall (four ACKs,
each after a fresh guest observation, 4-7 s in the lab), so guest.py's
credentials admission spent 10-12 s per mount root and raced those recalls
(R17-1).

*Why a release recalled.* RELEASED asserts that the lease owns no PTE,
mapping or dirty byte, and the runtime Facts certified that only through the
domain fence: a recall completed after the grant, so the observer measured
STOPPED/REOPENED. That protects (1) the guest's cached view not outliving its
lease, since a peer's later write no longer recalls the domain once the lease
is inactive; (2) dirty bytes draining under their original authority; (3) the
lease's pin on its cut, which keeps peers' cuts and source capacity
consistent. A release never moves the cut and only unpins one, so (3) never
needed the recall, and (2) is vacuous for a READ lease without an open
reservation.

*Why (1) holds without a recall for an observation lease.* A DOMAIN lease
authorizes no PTE (mappings fault under PAGE leases); the observation
installs attributes only while in flight under its stamped MM token;
`hfs_mmap_end` removes the observation and marks its lease revoked under
`view->lock` before queueing the release; dentries revalidate through RPC;
`hfs_mmap_pressure` never selects an observation lease (p84); and
`hfs_lease_release_locked` blocks the session on a RELEASED lease that is
still published and not revoked. The host already relies on this for every
non-last holder of a DOMAIN lease (q84). Once the lease is inactive, a peer
write that moves the cut is caught by the next observation's expected-target
mismatch (scoped to that domain unless a peer then holds a lease on an
observably older cut or an open reservation, e84/wf4), exactly as after the
scoped recall.

*Conditions.* The release is RELEASED at once, without a recall and without
moving the fence, only when: the lease is active, DOMAIN, READ and this is
its last holder; every holder acquired with expected_target equal to the
granted target, or by advance (task xf4, below) (`leaseState.Targeted`, omitempty; target:null discovery and
renewals never qualify, because the `hfs_mmap_bootstrap` loop needs the
recall to install the current cut when `hfs_view_bind_initial` refuses); no
renewed sibling of the lineage is active; the domain holds no EXCLUSIVE_DIRTY
lease and no open reservation; no recall runs (it is PENDING until then); and
the current cut equals the lease target (if a peer FORGET, final
DESCRIPTION_RELEASE or pinning LOOKUP moved it, the scoped recall is kept, as
it installs the moved cut now instead of the next observation's mismatch
recall, which is usually scoped too since e84/wf4); and the domain holds
fewer than `lineageBudget`
(Identities/(2*domains), 16 at the zq3 spec) lease lineages at its current
fence. A lineage includes the credentials (process UUID) and target, so
nearly every guest process opens one, and its revision high-water may be
recycled only after the domain fence moved past it (else a lease ID could be
reused); without recalls they would pile up past the Identities bound on
`Revisions` that reopen enforces. At the budget the release keeps its scoped
recall, so a domain pays one recall per about 16 processes instead of one
per observation. A recall-free release also needs `Revisions` as a whole below
half of Identities, and grantLease BLOCKs a new lineage once `Revisions`
holds Identities (the hard reopen bound; before je4 it was not enforced at
grant). A capture failure falls back to the recall path. The lease is
deactivated first and Facts.CheckPhysical still
certifies the release: the runtime Facts accept a Targeted DOMAIN READ lease
without a fence advance, with the same lineage and reservation checks
(`controlledruntime/facts.go` `checkRelease`); a refusal restores the lease.
PAGE and OBJECT leases, discovery leases and moved-cut observation leases
keep their recall. The replay
`TestZQ3CredentialsAdmissionReleasesWithoutRecall` counts 8 recalls for the
credentials admission before je4 and 0 after it.

*Guest follow-up.* The host trusts the guest's revoke-before-release for
DOMAIN leases rather than measuring it. A release that carries the
revocation, or an observer-measured observation count, would let Facts check
it instead. No guest change is needed for the host change to be safe.

Guest-requested view advance (`advance.go`, task xf4 step A after zq3-r18
R18-1 and zq3-r19 R19-1; design `docs/design/xf4-view-advance.md`). Every
observation after the guest's own mutation or pinning LOOKUP/OPEN expects a
cut that is no longer current, so each one cost an expected-target recall
(5-7 s scoped) and a BLOCKED retry; T1 spent most of its time in them. For a
guest view without target-bound cache (no mmap pages or mappings, PAGE
grants, dirty pages or reservations) that recall's whole guest-side effect
is "target := current cut, revision++".

*Protocol.* VIEW_ACQUIRE may carry `"advance": true` (sorted after
`access`): "my view at the expected target is cacheless; if it is stale,
grant on the current cut and I adopt it". Absent, the bytes are exactly the
old ones; `false` and every use outside a READ DOMAIN acquisition with a
CONTROLLED_LOCAL expected target are refused by the bridge schema
(`guestbridge/view_advance.go`). The bridge accepts a GRANTED lease on a
different target only for an advance request and only when
`guestbridge.AdvanceCompatible` holds. A new daemon serves old and new
kernels; a new kernel needs this daemon.

*Grant.* In acquire, before `expectedMismatch`, a stale observation is
granted an ordinary lease on the cut acquire just captured when: (1) it
requested advance, READ, DOMAIN, and its ticket has not started its mismatch
recall (after that recall it stays BLOCKED as before); (2) no recall runs
(else PENDING, and the readmitted QUERY may then be granted by advance);
(3) expected and current cut share enrollment, profile, context, journal
incarnation, epoch and visibility generation, and the expected position is
not ahead (at an equal position, the same journal hash); (4)
`mismatchRecallScope` returns the requester, i.e. wf4 would have answered
with a DOMAIN recall of the requester alone (clean requester, no open
reservation anywhere, every peer idle or Targeted on an observably current
cut); (5) the requester holds no active PAGE or OBJECT lease; (6) the grant
fits every bound (Sources, lease table, control and identity credits,
Revisions; checked without side effects), since a BLOCKED answer would
repeat on every retry where the recall's STOP and fence move relieve the
pressure. Anything else takes the unchanged recall path. The grant is the one a matching expected
target would get (`grantLease`): Targeted, at the domain's current fence, no
fence moves, and the peers see exactly what the scoped recall would have
left them. The guest adopts the target only when its installed target still
equals the expected one at the captured revision, so nothing stale is served
and no rollback is possible.

*Advance leases.* `leaseState.Advance` (omitempty, so ledgers without such a
lease keep their schema-2 bytes; downgrading after advances is unsupported)
records that every holder requested advance; `shareLease` ANDs it like
Targeted. The last holder's release of an Advance lease is recall-free even
when the cut moved (`observation_release.go`): the current-cut condition was
never a safety condition (a DOMAIN lease authorizes no PTE on any cut), it
only avoided pushing the cost to the next observation, which for an
advancing guest is an advance grant instead of a recall. Without it every
pinning LOOKUP observation would still end in a RELEASE recall. The lineage
budget and every other je4 condition still apply, and the runtime Facts
certify the release as for any Targeted DOMAIN READ lease.

*Counter and replay.* OBSERVE reports `controller.recalls.advances`, the
advance grants since the controller opened (memory only, beside the recall
history). The replay `TestZQ3AdvanceRemovesExpectedTargetRecalls` (T1
credentials case body, both mounts, dentry eviction FORGETs and pinning
LOOKUPs, the creating CALLs meeting a still-queued observation release)
counts 7 CALL_CONFLICT + 28 EXPECTED_TARGET + 9 RELEASE recalls without
advance and 7 CALL_CONFLICT recalls with 37 advances with it, under the pre-vj4
conflict rule (the selfConflicts ablation; vj4 removes the CALL_CONFLICT
recalls, see "Own observation leases").

Own observation leases (`self_conflict.go`, task vj4, xf4 follow-up F; design
`docs/design/vj4-self-conflict.md`). A mutating CALL no longer conflicts with
the requesting Context's own observation leases: active Targeted DOMAIN READ
leases whose Scope is exactly the CALL's Context. In zq3 T1 such a CALL met the
mount's own observation lease whose VIEW_RELEASE was still queued behind the
guest's cleanup worker, and the all-domain CALL_CONFLICT recall waited for it
(r20 MKDIR 26.6 s, SETATTR 11.6 s; r19 CREATE 14.7 s). A DOMAIN lease authorizes
no PTE and the guest already revoked it, so the recall only waited for a
release the guest had committed to. Every peer lease, the requester's own PAGE,
OBJECT, EXCLUSIVE_DIRTY and untargeted leases, every open reservation, a running
recall and native commands conflict exactly as before. The skipped lease stays
active: it keeps pinning its cut and makes peer mutations recall the
requester; its release is recall-free for an Advance lease and otherwise the
scoped RELEASE recall of the requester. The requester's later observations
expect its pre-mutation view and are granted only on the current cut (advance
or the expected-target recall). OBSERVE reports `controller.recalls.self_admissions`
(omitted while 0), the CALLs admitted only because of this rule since the
controller opened (memory only). `Controller.selfConflicts` is a test-only
ablation restoring the pre-vj4 rule. The T1 replay with advance
(`TestZQ3SelfConflictRemovesCallConflictRecalls`) goes from 7 CALL_CONFLICT
(all-domain) recalls to 0, with 7 self admissions and 2 scoped lineage-budget
RELEASE recalls, which the CALL_CONFLICT recalls' fence moves used to pre-empt;
with a peer observation in flight across each creating CALL
(`TestZQ3SelfConflictKeepsPeerConflicts`) both rules start the same 7
all-domain recalls.

Read-only OPEN (`read_open.go`, task z94 after zq3-r11 R11-1/zq3-r14 R14-1).
An OPEN with access READ and no create/exclusive/truncate/append flag conflicts
like a read: only with EXCLUSIVE_DIRTY leases and open reservations, never with
a READ lease (the caller's own observation lease included). fsservice plans no
mutation for it and has no access-time update, so its only effects are a
HandlePin and an open handle, lifetime state no lease observes. Because the pin
may move the cut, it is not cut-preserving: every recall still holds it, and it
is charged source capacity as a non-read. Native OPENs are unchanged. The
guest observes with expected_target = its installed view, so a root pin would
still have recalled every domain through the expected-target mismatch; the
volume root, which is never reaped and cannot be unlinked, therefore keeps a
pinless lifetime in fsservice (`pinlessLifetime`): a root OPEN/close cycle
journals nothing and keeps the cut. Non-root pins still move it; since e84
the resulting mismatch recalls only the observing domain while peer leases
are observably current or absent.

