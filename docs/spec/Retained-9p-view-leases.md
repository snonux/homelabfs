# Retained-9p bridge 1.1 view leases and controlled local cuts

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


This is the negotiated representation and dispatch foundation for `j04`, not a
host token engine, Linux MM implementation, public serving grant, or lab
activation. `k04` must implement the durable controlled controller and prove its
actual sources; `vz3` owns physical Linux cache/PTE barriers. All admitted origins
remain eligible to read and write. A conflicting lease serializes cache access,
not write origin placement. Normal success still requires original O-local durable
journal/result plus M's complete RAM receipt (M=A for O!=A, M=B for O=A), without
owner-disk wait. Controlled local validation grants no normal replication proof.

## Exact negotiation and immutable transport binding

The exact1.1 9p Tversion/mount token is `9P2000.L.hfs1.1`; minor0 retains
`9P2000.L.hfs1`. Each connection copies its enrolled immutable minor on open,
then negotiates only that exact token without the endpoint lock. Mixed endpoint
sessions cannot negotiate each other's version. The indivisible bridge tuple is `{body_schema:2,bridge_major:1,bridge_minor:1,
features:2047,msize:65536,normal_major:3,normal_minor:0}`. Bits 0..7 retain
bridge1.0 features255; bit8=VIEW_LEASE, bit9=DIRTY_RESERVATION,
bit10=CONTROLLED_TARGET. Partial combinations, future bits, alternate versions,
missing fields and automatic downgrade are refused. The 88-byte HFS9BR1 frame
uses major1/minor1 at offsets8/10; all other framing/canonical/body bounds remain.
Every command has exactly `{cell,context,op,payload,protocol,reclaim}` and every
response exactly `{cell,context,op,payload,protocol}`; `protocol` is the exact
complete tuple. HELLO payload and ACCEPTED selection echo that same tuple.

Closed1.0 remains exact schema1/features255, minor0 and its old envelope. Its
reader rejects1.1 frames/bodies; new readers dispatch only under the explicitly
enrolled version, never infer support from a frame or HELLO proposal. The Go
Config.Protocol (all enrolled scopes) or mutually exclusive SessionProtocols
map (explicit1.1 sessions, unlisted enrolled sessions1.0), and lib9p `hfs9p_add_session_protocol(...,1)` are privileged
component enrollment seams, not default or runtime enablement. Existing APIs
select1.0. Enrollment cannot be changed by repeating HELLO. Every retained cell
and immutable reply binds frame minor, full body protocol, complete Context and
session. lib9p H9LEDG2 stores the installed minor and HELLO per session together
with existing exact byte/mapping/high-water/receipt ledgers; it is used whenever
any1.1 session exists, and old readers reject its magic. Pure1.0 ledgers retain
H9LEDG1. The [C9 same-owner barriered component path](../../internal/controlledruntime/restart.md)
can reopen host semantic owners after full reconciliation; RESUME remains
BLOCKED, and a new Go Service cannot independently reset an issued endpoint. The mandatory
controller enrollment provider must verify prior complete ledgers or positive
exclusion before accepting any replacement. Tuple/hash equality alone does not
establish that continuity.

## Closed wire types

Types use the canonical sorted ASCII JSON, UUID/hash/Cap/Credentials rules of
[bridge1.0](Retained-9p-protocol.md). Every object has exactly the listed keys;
null and omitted fields are distinct. Types in `internal/guestbridge/view_protocol.go`
and validators in `view_schema.go` are the executable closed schema.

`Ticket={anchor:uuid,nonce:uuid,number:n64,credentials:Credentials}`. Its protected
key includes **complete original Context and full canonical Credentials**, with
process, credential revision, namespace/map and all groups, plus anchor/nonce/
number. It is neither secret authority nor an ordinary Claim. Every QUERY,
CANCEL, RELEASE, RENEW and retirement attests and authorizes that original
principal; guessing another process's anchor/nonce cannot disclose or mutate
its state. Changing credentials requires a new full-Credentials grant/ticket for a new
authorization; renewal never
replaces original page provenance. Every ticket number is permanently allocated,
monotone and nonreused within its key family. The provider binds the original
operation and all canonical argument bytes before effects. Exact retries return
the original protected response; changed operation/intent is a conflict, even
if its hash/ID is internally consistent. QUERY and CANCEL address that binding;
they are not new admissions with the old number.

`Access` is exactly one of:

| kind | Remaining exact fields |
| --- | --- |
| DOMAIN | none |
| OBJECT | object:ROOT-or-PATH Cap |
| PAGE | description:DESCRIPTION Cap, offset:size, length:4096 |

PAGE offsets are 4096-aligned and <=S64MAX-4096 **before addition**. The profile
supports exactly kernel PAGE_SIZE4096; other page sizes must refuse enrollment.
This is a selected profile bound, not a statement about every Linux kernel.
DOMAIN covers pathname traversal, negative dentries, directory entries,
symlinks and ancestor search/capability dependencies. OBJECT covers metadata,
EOF and permission observations. PAGE covers the physical object and page range
resolved from the description, independent of path, aliases, description token,
process or origin. Metadata/EOF/truncate/permissions/OPEN-grant and namespace
transitions recall all affected page/object/domain observations, including
negative entry and ancestor dependencies. A read-only OPEN (access READ, no
create/exclusive/truncate/append) is not such a transition: it changes no
data, metadata or atime, only lifetime state (a handle pin and an open handle),
so it conflicts like a read, with EXCLUSIVE_DIRTY leases and open
reservations only, never with a READ lease of any domain including the
caller's own; because a pin may move the cut, every recall still holds it
(task z94). Conflict identity cannot be merely a
description or origin. Concurrent READ leases may share a cut. EXCLUSIVE_DIRTY
conflicts with every overlapping page read/dirty lease across every domain and
origin. DOMAIN observations may conservatively conflict with all mutations of
the domain. A controlled controller exempts one case (task vj4): a CALL does
not conflict with the requesting Context's own active Targeted DOMAIN READ
observation leases, which authorize no PTE. An ended observation's lease was
revoked by the guest before its release was queued. An own observation
still in flight is exempt on purpose: it is concurrent with the mutation, so
either order is linearizable, and an attribute install it makes after the
mutation's own reply is refused by the guest's per-object revision check
(hfs_attr_install installs only when attr.revision >= the inode's iversion).
An observation is not a multi-object snapshot: each object's attributes
are ordered by that object's revision alone. The Context's own PAGE,
OBJECT, EXCLUSIVE_DIRTY and untargeted leases, every peer lease and every
open reservation still conflict (docs/design/vj4-self-conflict.md). These
rules close stale metadata/EOF bypasses without restricting publication to
a preferred writer. Authority reductions (PROCESS_EXIT,
DESCRIPTION_CLOSE, FORGET, DESCRIPTION_RELEASE) are not mutations of any
observation and conflict with no
lease, so a peer's lease never makes them start a recall; only an open dirty
reservation of their own domain still conflicts, so its bytes drain under the
original process and description first. They only shrink existing
authority, and a reclaimed unlinked object has no remaining reference through
which any lease or mapping could observe it. PROCESS_EXIT and
DESCRIPTION_CLOSE are lock-only: they keep the source cut (they only release
the owner's fcntl locks and close no description) and the recall barrier never
holds them; FORGET and DESCRIPTION_RELEASE may append lifetime state, so they
wait while a recall installs a cut.

`Target` is exactly one of:

* `{kind:NORMAL_PUBLIC,publication:Publication}` uses the existing genuine normal
  authority/selection/source proof, without any loosening of Publication rules.
* `{kind:CONTROLLED_LOCAL,cut:LocalCut}` where LocalCut is exactly
  `{enrollment_hash:hash,profile_hash:hash,context_hash:hash,
  journal_incarnation:uuid,journal_epoch:n64,journal_position:u64,journal_hash:hash,state_hash:hash,
  visibility_generation:uuid}`.

context_hash is SHA-256 of complete canonical Context, journal_incarnation must
match its actual origin_journal. journal_epoch/position/hash name the exact actual
local journal durable position and its complete original frame hash (position0
requires the verified actual enrolled baseline, not invented empty evidence).
state_hash names exact sealed service state bytes at that serialized cut;
visibility_generation is the actual local serving generation. enrollment_hash
binds the installed signed disposable enrollment, profile_hash its exact policy
and source identity. Context volume/generation/configuration plus journal_epoch
and journal_position identify the full actual local stream position. These are structural identities only. The mandatory
CheckEnrollment/CheckTarget provider must obtain and verify actual journal,
sealed service/store cut and signed enrollment through the local service seam.
Caller assertions, normal3-shaped local refs, baseline serial0 and hash-only
records cannot supply proof. Controlled Result.Publication remains null. No
v1/normal3.0 journal kind or closed fsapi enum is extended. Only VIEW_ACQUIRE may carry target:null for verified bootstrap/current-cut
discovery. The issuer must return an actual nonnull verified Lease.target; a
fresh null-target ticket cannot bypass conflict recall or all-domain/source
closure. A supplied nonnull acquire target is an **expected** cut: the issuer selects/verifies the actual current
cut, grants only if equal, otherwise returns BLOCKED or a fresh caller retry. The controlled expected
cut is structurally/scope validated before dispatch, but is not source authority
and need not remain in the issuer archive. It reaches the issuer even when stale
or pruned so the issuer can drive a bounded stopped install. Every actual returned
Lease.target still requires mandatory full-source CheckTarget verification; an
arbitrary expected hash can never issue a lease.

`Lease={id:hash,scope:Context,domain:DOMAIN Cap,access:Access,
credential_hash:hash,mode:READ|EXCLUSIVE_DIRTY,target:Target,fence:n64,
revision:n64}`. id hashes the canonical object with id removed. credential_hash
hashes original full Credentials. READ accepts any Access; EXCLUSIVE_DIRTY
requires PAGE with write right2. PAGE READ requires read right1. Live issuance
and Unix rights/ancestor authorization must be verified before grant, separately
from syntactic capability validation. A pending response is never a lease.
Fence identifies the domain's monotone physical cache lifetime. Like the guest
kernel, which keeps one fence per mount, the controller keeps one per domain:
it starts at 1 and advances only when a recall that included that domain
completes with its REOPENED acknowledgement. Another domain's recall never
changes it, so a domain's first lease carries fence 1 however many recalls
other domains completed before it (zq3-r6 R6-1). Revision
advances exactly once per successful renewal, without wrap, with scope/domain/
access/credentials/mode/target/fence unchanged. Exact replay returns the same
revision bytes. A new revision has a new content id, while provider lineage
retains all old reservations and versions. No timer expires physical rights.

`ClaimNumber={realm:uuid,subject:bytes(1024),anchor:uuid,nonce:uuid,number:n64}`
permanently earmarks a future ordinary request number before dirtying. It has no
OriginalHash. The existing controlledvalidation Allocate/Claims.Reserve API
requires a complete immutable Claim and **cannot** perform this earmarking.
k04 needs a separate protected number/resource API. It must retain earmarked,
unsent and rejected gaps; no placeholder hash, counter reuse or mutation of an
ordinary bound Claim is allowed.

`Reservation={id:hash,scope:Context,lease_id:hash,description:DESCRIPTION Cap,
credentials:Credentials,offset:size,length:4096,claim_number:ClaimNumber,
provenance:uuid,drain_credit:hash}`. id hashes the canonical object minus id.
The complete original origin Context/credentials/description/rights and exact
page range are immutable. provenance is permanently nonreused; drain_credit
identifies already reserved capacities, not caller-created permission. The
provider pins descriptions even after close/process exit for the original
verified dirty obligation. It preowns freeze request/reply, frozen bytes,
manifest entry, final immutable claim/result/source and DRAIN_WRITE transport
and execution resources **before** writable PTE. This schema issues no such
resources without that provider.

Legally inherited DESCRIPTION/mapping authority remains valid until its ordinary
revocation or generation/session closure: dup, fork, descriptor transfer,
CLONE_VM and later credential changes do not retroactively replace an existing
protected grant. Delayed mapped bytes drain under the exact original authorized
Description, Credentials, Reservation and ClaimNumber. They never acquire a
writeback worker's credential or an unrelated description's rights. New path
authorization and new lease RPCs use their newly captured full Credentials;
current path denial cannot be bypassed with an old PATH grant. Physical recall
still revokes every alias of the original mapping, including inherited and
open-unlinked mappings. This follows Retained-9p-protocol.md's DESCRIPTION
contract and native Linux mapping authorization through the inherited file's
f_mode; it does not require identifying the CPU thread performing each store.

A preowned VIEW_RELEASE of an ACTIVE lease may initiate a recall and return
protected PENDING even for a clean READ lease or an active renewed sibling of
that lineage. Clean pressure and read-before-write upgrades must not need a
fresh acquisition ticket to start physical progress. A clean READ release whose
domain holds no EXCLUSIVE_DIRTY lease and no open reservation recalls **only
that domain** (task 784, zq3-r8 R8-1): it has no dirty bytes to freeze or drain,
so it stops, reinstalls the current cut and reopens that one domain, and only
that domain's fence advances. Its inventory/closure hashes bind just that
domain. Its admission barrier is per domain: other domains keep their leases,
their cut-preserving reads (ROOT, GETATTR, READ, READLINK, READDIR, STATFS),
READ acquisitions/renewals and lock-only reductions proceed, and they receive no
event. Every operation that may change the cut (LOOKUP, which journals a
handle pin for an object without a lifetime; any non-read CALL, including
FORGET and DESCRIPTION_RELEASE; native commands; DIRTY_RESERVE and
EXCLUSIVE_DIRTY acquisition) still waits for any recall, so the scoped install
sequence sees one stable cut; the guest refuses a REOPEN whose target is not
its INSTALL_FINAL cut. Every other recall (dirty or exclusive release,
conflicting admission or acquisition, an expected-target mismatch not scoped
below) remains the all-domain recall with the global barrier. The guest takes
each observation lease with expected_target = its installed view, so a cut
move admitted under peer leases (FORGET, a final DESCRIPTION_RELEASE, a
pinning LOOKUP or read-only OPEN of a non-root object) makes the peer's next
observation acquire hit the expected-target mismatch. That recall is scoped
to the requesting domain (task e84, `internal/viewcontrol/mismatch_scope.go`)
when the move is pin-only and no peer needs it. The requester always needs a
recall covering its domain to install the current cut. A peer without an
active lease needs nothing: it cannot serve from its view before its own
observation acquire, which hits its own mismatch. A peer with an active
lease needs nothing when that lease's cut shows the same client-observable
state as the current cut. Observable state is the catalog without applied
position, handle pins and duplicate-operation receipts, plus every payload
byte, in the same journal incarnation, epoch and serving generation;
HandlePin/HandleRelease records change only pins, position and receipts,
while every mutation and Reclaim changes observable state. So the recall is
scoped exactly when the request is READ, the requesting domain holds no
EXCLUSIVE_DIRTY lease and no open reservation, the expected cut and every
active peer lease's cut have the current cut's observable digest, every
active peer lease was acquired with expected_target equal to its target (an
untargeted discovery lease's target need not be the peer's installed view),
and the
expected cut's digest is known: from the retained source or from the
issuer's bounded in-memory record of recently retained cuts' digests, keyed
by full cut identity including the state hash. An unknown expected cut (e.g.
after an issuer reopen), an EXCLUSIVE_DIRTY request, a dirty requester or any
observable change keeps the all-domain recall. The scoped recall follows the
scoped release recall's barrier rules above. The volume root is exempt: it is never reaped and
cannot be unlinked, so its lifetime journals no handle pin or release, and the
root OPEN/close every guest process performs keeps the cut (task z94). Downgrading to a
controller without scoped recalls while a scoped recall is in flight is
unsupported. The last holder's release of a guest observation lease starts
no recall at all (task je4, `internal/viewcontrol/observation_release.go`):
a DOMAIN READ lease every holder of which acquired it with expected_target
equal to the granted target, with no active renewed sibling, in a domain with
no EXCLUSIVE_DIRTY lease and no open reservation, released while no recall
runs, while the current cut still equals its target and while the domain
holds fewer than Identities/(2*domains) lease lineages at its fence (their
revision high-water is recycled only after a recall), is RELEASED at once
and leaves the fence and the view unchanged. A DOMAIN lease authorizes no
PTE and the guest revokes the observation's lease before it sends the release
(patch 0004 `hfs_mmap_end`), so the physical verification needs no fence
advance for it; its lineage and reservation checks still apply. Discovery
(target:null) and renewed leases, PAGE and OBJECT leases, and an observation
lease whose cut moved keep the recall. Otherwise RELEASED
requires the actual STOPPED/install/DRAINED/final-install/reopen/source closure
and mandatory exact physical verification; a LIVE readable PTE is not a closed
lease. That verification covers the released lease's own lineage and
reservations, not the whole domain (task g84): a newer lease of the same domain
granted after the recall's REOPEN holds its own authority and needs its own
recall, so it never holds the older release (the guest serializes a mount's
releases on one cleanup worker, and waiting for it would deadlock). An active
lease is shared by every acquisition of its lineage; each such acquisition is a
holder with its own reserved release credit (a shared grant needs the same
capacity as a new lease), because the guest acquires and releases a separate
guest lease object per observation (task q84). For a DOMAIN lease, a release
while another holder remains answers RELEASED at once, starts no recall and
certifies nothing physical: the lease stays active for the remaining holders.
Only the last holder's release recalls (unless it is an observation lease,
above) and needs the verification above, so
one ending observation never moves the view under a same-lineage observation
still in flight. A shared PAGE or OBJECT lease keeps the recall and
verification for every holder: the guest keeps a published cache object
unrevoked until STOP and blocks the session on a RELEASED object it still
publishes. The guest's mount-time discovery release relies on its DOMAIN
lease being unshared and untargeted, so that its release starts a recall. Exact initial PENDING replay remains immutable; QUERY reports the
current protected terminal outcome.

Guest-requested view advance (task xf4, `internal/viewcontrol/advance.go`,
design `docs/design/xf4-view-advance.md`). A VIEW_ACQUIRE may carry the
optional field `advance:true`, only with mode READ, DOMAIN access and a
nonnull CONTROLLED_LOCAL expected target; `advance:false` and any other use
are invalid, so every request keeps one encoding, and a request without the
field is byte-identical to the earlier form. It asserts that the guest's view
at the expected target holds no target-bound cache (no mmap pages or
mappings, PAGE grants, dirty pages or reservations) and that the guest adopts
the current cut if the expectation is stale. The issuer then grants, instead
of the expected-target recall, an ordinary lease on the current cut when no
recall runs, the ticket has not started its mismatch recall, the expected and
current cuts share enrollment, profile, context, journal incarnation, epoch
and visibility generation with the expected position not ahead (equal
positions need equal journal hashes), the mismatch recall would be scoped to
the requester alone (above), and the requester holds no active PAGE or
OBJECT lease; otherwise the recall path is unchanged. The bridge accepts a
GRANTED lease target different from the expected one only for such a request
and only under that same cut condition; the returned target still needs the
full CheckTarget verification. No fence moves and no peer is affected. The
guest adopts the target only while its installed target equals the expected
one at the captured revision and otherwise returns the lease unadopted. A
lease every holder of which requested advance is released without a recall
also when the cut moved past its target (the DOMAIN-lease argument above
never depended on the cut), subject to the same lineage, reservation and
holder conditions. Replays, retransmits and QUERY return the protected
GRANTED bytes. Downgrading the issuer after advance grants is unsupported.

## Operation union and protected result union

Existing1.0 operations persist. VIEW_ACK and VIEW_POLL/event bodies retain their
exact fields/phases, except nonnull targets use tagged Target in1.1. Frozen
Manifest and DirtyEntry retain their original construction. No untagged normal
Publication is accepted as a1.1 install target.

| New operation | Exact payload fields |
| --- | --- |
| VIEW_ACQUIRE | request:Ticket, domain:DOMAIN Cap, access:Access, mode:READ\|EXCLUSIVE_DIRTY, target:Target|null, optional advance:true |
| VIEW_RELEASE, VIEW_RENEW | request:Ticket, lease:Lease |
| VIEW_QUERY, VIEW_CANCEL | request:Ticket |
| DIRTY_RESERVE | request:Ticket, lease:Lease, description:DESCRIPTION Cap, offset:size, length:4096, claim_number:ClaimNumber |
| DIRTY_FREEZE | request:Ticket, reservation:Reservation, recall:uuid, data:bytes(4096), claim:Claim |
| VIEW_RETIRE | anchor:uuid, nonce:uuid, credentials:Credentials, through:n64, result_hashes:[hash] |

Each new admission uses a fresh ticket; query/cancel use the target ticket.
RENEW/RELEASE authenticate the same original credential hash as the lease.
DIRTY_RESERVE additionally requires EXCLUSIVE_DIRTY PAGE, exact description,
range and original credentials. Exclusive lease alone is insufficient for a
writable PTE; a protected GRANTED Reservation is required. Unknown reserve or
acquire outcome holds the request pending without physical authority, and
must be queried/cancelled under the original key before retiring its number.
Cancellation yields CANCELLED only after verified absence or physical lease
release/fence plus source closure, never timeout or disconnect. A lost grant
reply remains a live controller obligation and cannot be erased or reassigned
without resolving possible guest receipt/physical access.

DIRTY_FREEZE consumes existing reservation credit, not fresh ordinary admission.
It binds nonempty exact frozen data <=4096, the matching reserved ClaimNumber,
original credentials and recall, once. Compute DirtyEntry with
`description,offset,length=len(data),payload_hash=SHA256(data),reservation=id`;
its id hashes those fields with id/claim removed. Compute DRAIN_WRITE intent
with that id, reservation id, description, offset, data and recall; only now
set Claim.original_hash=SHA256(canonical Intent). Freeze stores the complete
immutable call/bytes before its FROZEN reply, including original Credentials.
The ordinary DRAIN_WRITE call must exactly equal this frozen record. The
provider's ValidateDrain must reject any changed byte/claim/credential/recall.
This order has neither self-hash cycle nor mutation of unknown future bytes.
Overlap between different description aliases cannot merge away provenance.

Ticket responses have exactly `{id:hash,status,request:Ticket,operation,
request_hash:hash,lease:Lease|null,reservation:Reservation|null,entry:DirtyEntry|null}`;
id hashes all other fields. operation is the original admission operation;
request_hash hashes canonical `{op:originalOp,payload:originalPayload}`.
QUERY/CANCEL preserve this original lineage. Direct admissions check the exact
operation/hash locally; the mandatory CheckResponse provider verifies actual
protected original admission bytes and current outcome for every reply, including
QUERY/CANCEL and retirement, except the rights-free RETIRED_ID of a recycled
number, which binds only the presented bytes and proves nothing about an
earlier admission. An original admission retry of an unretired
number always replays its byte-identical initial reply, including PENDING; once
the number is retired it gets RETIRED_ID instead (see identity recycling
below). QUERY may return a separately
protected current/terminal observation. Cancellation keeps the original admission
hash, protects one deterministic cancellation outcome and replays that exact
outcome on retry. Retirement uses the protected **terminal outcome id**, never
the initial PENDING reply id. QUERY validates GRANTED/FROZEN using the stored
original operation, not QUERY as an invented original admission.
Status-specific closed union:

| status | Authority fields and operations |
| --- | --- |
| PENDING, INDETERMINATE, BLOCKED, RETIRED_ID | all three null; no cache/PTE rights. RETIRED_ID answers an admission op (ACQUIRE/RENEW/RELEASE/RESERVE/FREEZE) under a retired number, bound to that request's own operation and hash; QUERY/CANCEL of a retired number are refused (Stale), except from a tombstone kept by a pre-q64 ledger |
| GRANTED | exactly lease for ACQUIRE/RENEW, or reservation for DIRTY_RESERVE; QUERY returns that protected kind |
| RELEASED, CANCELLED | all three null, matching RELEASE/CANCEL or QUERY |
| FROZEN | entry only, exact frozen DIRTY_FREEZE binding; QUERY may replay it |

A GRANTED READ never carries a Reservation. RENEW returns exact prior identity
fields with revision+1. QUERY is authorized against the original complete
binding; changing credentials or session cannot adopt old tickets. VIEW_RETIRE
returns `{status:RETIRED|BLOCKED,floor:u64,proof_hash:hash|null}`, proof only for
RETIRED. result_hashes lists exact protected final reply ids for every number
from previous floor+1 through through, ascending, <=1024. The provider must also
close every allocated gap, lost acquisition result, lease, dirty reservation,
frozen claim, source pin and recall obligation before a permanent protected
floor/tombstone advances. Replies/cell release/close/disconnect/TTL do not retire
anything. Finite number/identity/source exhaustion blocks new admissions.

**Identity recycling (q64, f84).** The protected floor, not a per-ticket
tombstone, is what keeps a retired number retired: while a family's row
exists its High/Floor counters only grow and numbers are never reused, so
the controller deletes retired ticket rows at VIEW_RETIRE and returns their
identity charge (`Bounds.Identities` bounds the tickets alive at once).

*Legacy mode* (the signed enrollment has no `Bounds.LiveFamilies`): family
rows are permanent, and a session may create at most 4096 families over its
lifetime. The guest enforces this (HFS_VIEW_FAMILIES_MAX) and, since uv4,
so does the controller (`viewcontrol.MaxSessionFamilies`): the first ticket
of a further family is refused NoSpace (`ErrFamilyBound`) before anything is
protected, and the session's existing families and every other session are
unaffected. In both modes this refusal is final for its bridge cell (task
6y4): the bridge does not retry it as it retries a transient NoSpace, the
cell is blocked (class `NO_SPACE`), the exporter answers its FETCH with an
ERROR, and the guest fails the exchange with `-EPROTO` at once and blocks
its session. Only a guest that ignores its own bound reaches the host's.

*Live mode* (task vv4, signed `Bounds.LiveFamilies` L within [2, 4095];
[design](../design/vv4-family-retirement.md)): a family row and a lease row
name their guest process, and the ledger remembers per session the family of
its latest VIEW_RETIRE that protected a RETIRED floor (`LastRetire`). When a
new family would exceed L + 1 rows, the controller first drops, each with
its latest receipt, the rows of the session whose process the bridge has
marked exited (the `Exited` markers of the provider's protected bridge
snapshot), whose floor is at their last number, and whose process has no
ticket, lease or reservation row left, except the remembered family (rule
N); the drop is saved at once, and only then is the admission refused
NoSpace if still at L + 1 rows. The remembered family keeps its receipt
while the bridge still checks and signs that reply. A dropped family's
numbers stay unusable without the row: the bridge refuses an exited
process's VIEW_ACQUIRE, VIEW_RENEW and DIRTY_RESERVE, and the controller
refuses Stale, before allocating anything, any other request of an exited
process on a family without a row, unless it is a VIEW_RELEASE of that
process's existing lease row or a DIRTY_FREEZE of its existing reservation
row (neither exists once the rows were dropped; the exceptions serve a
process that exited while holding a lease, whose first VIEW_RELEASE creates
its control family). A VIEW_RETIRE of a family without a row of an exited
process is Stale (legacy mode: BLOCKED); only a guest that lost that reply
sends it. If the exit read fails, the admission returns that error
(Unavailable, Permission or Stale), not NoSpace, and changes nothing. The
guest counts places, at most L, not families ever created, and gives a
process's places back only when it holds both the process's PROCESS_EXIT
answer and the RETIRED answer of every family of it, so after a sweep the
host's rows never exceed the places the guest holds plus one. Live mode
adds `domains × (L + 1) × (1536 + 1280)` bytes to the `LedgerBytes` floor;
sizing, failures and recovery:
[internal/runtimeprep/README.md](../../internal/runtimeprep/README.md#view-families-legacy-and-live-mode-tasks-uv4-vv4).
An old host cannot verify the operator signature of an enrollment that
carries the field, and an old guest refuses it `-EPROTO`. Live mode has never
run in the lab.

A retired number is
never admitted as a new ticket. An admission op under it (exact retransmit or
not) gets RETIRED_ID computed from its own operation and request bytes, which
for an exact retransmit equals the tombstone's former answer. This is a
behaviour change for a *changed* admission under a retired number: before q64
the tombstone answered RETIRED_ID with the original operation/hash, which the
bridge's response validation refused as Stale; now it gets RETIRED_ID of its
own bytes. That is harmless: RETIRED_ID carries no rights, the guest accepts a
ticket reply only if operation and request_hash match its own ticket
(hfs_ticket_reply), and its exchange loop treats RETIRED_ID as -EAGAIN. QUERY
and CANCEL carry no original operation or hash, so they are refused (Stale).
The guest's view code sends neither a retired admission nor a QUERY/CANCEL of
a retired number, because it retires only tickets it no longer uses and frees
them on RETIRED; only test harnesses (terminal-kernel80) replay retired
admissions on purpose. Only a family's latest VIEW_RETIRE receipt is replayed; an
older range is refused, since the guest builds each retirement from the
previous RETIRED floor. Lease lineage revision high-waters are dropped once no
lease of the lineage remains and the domain's fence passed it. Per session,
only the ACKs of the last recall the session acknowledged stay archived for
replay (ACCEPTED); an older recall's ACK is STALE, since the guest sends an
ACK only after the previous one was ACCEPTED. Recall/provenance UUIDs nothing
references are dropped. Details and the legacy-ledger rules:
`internal/viewcontrol/recycling.go`.

**Source-cut floor (i64).** `Bounds.Sources` counts the retained source cuts.
There is one per distinct journal position and state that a capture
remembered: the baseline, admissions, acquisitions, recall events and
Recover. A cut is needed only while a lease in the ledger or a current recall
event targets it. So VIEW_RETIRE's compaction drops unpinned cuts, and so
does every admission outside a recall (CALL, native command, DIRTY_RESERVE):
it keeps only pinned cuts plus the cut it admits, and persists the pruned set
in the same ledger write as its own change. Lease-free I/O therefore holds
one cut however many mutations it makes. Leases pin their cuts until a
VIEW_RETIRE compacts them.

A non-read admission needs `len(Sources) + extra + 2` within the bound:
`extra` is 1 for a new cut and 0 when its capture deduplicates, plus a
two-cut reserve. DIRTY_RESERVE also charges each unfrozen reservation, and
DRAIN_WRITE charges 0. Enrollment requires
`Sources >= MinSources(domains) = 2*domains + 4`. That is the peak of the
following sequence, counted without pruning; pruning only lowers it. The
sequence starts at READY, before any VIEW_RETIRE:

1. Each domain admits one non-read op.
2. Each domain takes one write lease with one dirty reservation.
3. A recall drains every reservation.
4. The op that started the recall is admitted after REOPEN.

The peak is 1 baseline, plus 2 cuts per domain, plus 1 for the op's own
cut, plus the 2-cut reserve. For the two-domain lab the floor is 8.
viewcontrol, the controlled runtime, the guest-artifact signer and the
run-prep generator all refuse a lower value at enrollment. The guest's
`hfs_go_bounds` is to mirror the same floor (a separate kernel-patch task).
zq3-r7's `Sources: 2` passed validation and then refused every non-read op
with NoSpace. Each refused claim stayed RESERVED/UNPREPARED, and the guest
blocked the session after its 30 s QUERY deadline. Such a below-floor refusal
is now a definite, terminal NoSpace (see the resume rules below).

The floor is not a workload budget. Sources above it pay for cuts pinned by
leases that are not yet retired, and for the drains inside one recall.

## Physical ordering, recovery and bounded progress

Acquisition, renew and reserve must not wait for recall completion while holding
a guest physical inflight cookie, global RPC worker, vnode lock, drain credit or
a service serialization lock. The Go transport reserves 64 ordinary/16 control
cells and a separate bounded acquisition queue/worker, in addition to existing
ordinary, control, release and drain workers. VIEW_ACQUIRE/DIRTY_RESERVE route as
ordinary; freeze, poll, ack, query and release use control credits. VIEW_ACK
executes on its own bounded control-credit worker, because its preparation may
wait for a guest observation that must not delay other control cells; nothing
orders an ACK's execution against another control cell's. Provider admission
must reserve separate bounded ticket/lease/frozen-manifest/source arenas and
return PENDING/BLOCKED rather than accumulating waiters. For1.1 incomplete assemblies, at most12 ordinary candidates per session leave
four of the16 per-session assembly slots for control; the endpoint also retains
its16 global control credits independently of64 ordinary credits. A caller must
receive and RELEASE_CELL/reclaim its PENDING transport reply promptly while the
provider retains separately budgeted ticket state. DIRTY_FREEZE must use
preowned control capacity; never spend the last drain reserve waiting on recall.
One envelope still has the existing1MiB/32768-node/24-depth limits; the controller
must cap reservations and complete frozen manifests before PTEs, including all
maximum credential/capability/claim bytes. The Go queues alone do not prove that
controller budget.

An accepted transport cell whose service dispatch returns temporary WouldBlock
or NoSpace retains its exact native identity, command and body in the existing
worker's bounded pending ring. A timed FIFO retry gets priority when due,
except directly after a retry: then a queued cell, if any, runs first, so
retries and fresh cells alternate. A retry that outlasts the 10 ms tick
therefore cannot starve the lane's queue (h84: a permanently WouldBlock control
cell had kept other mounts' VIEW_WAIT/VIEW_QUERY unanswered). A retry
allocates no new cell, claim, counter or capability credit. Independent control,
drain and replacement workers remain available. Only the first published
response becomes immutable; logical filesystem error results are not retried.
Close stops local retry work without claiming endpoint or physical retirement.

In the private controlled provider, ordinary QUERY and repeated CALL may resume
the sealed original binding only while its durable preparation stage is exactly
UNPREPARED and no protected plan, outcome or bridge snapshot exists. Reserve
records UNPREPARED; execution records PREPARING before invoking preparation.
Both admission and the subsequent execution-lock stage check precede the
callback. A missing/ambiguous historical stage or a failure between preparation
and plan protection stays closed across reopen. Existing protected plans use
original-outcome recovery, never fresh preparation. This marker alone proves
no cancellation or no-effect closure and changes no claim identity, wire
status, pending snapshot version or historical credentials.

A repeated CALL is itself the authenticated request its Admit checks. A QUERY
resume is not: the outer request is the QUERY, so `Facts.Authorize` accepts the
inner CALL only with the provider's QUERY continuation
(`controlledvalidation/query_continuation.go`). The provider mints it after the
locked exact-entry check, for one execute invocation, only when the outer
request is a verified terminal-protocol QUERY of the claim's own scope whose
payload is exactly `{claim}` and the entry is the exact original binding,
RESERVED/UNPREPARED. Facts still checks the outer request's protocol, scope,
native process and controller. Task 614 limited the token to
DESCRIPTION_RELEASE and FORGET, which its dirty-session closure needed; every
other claim whose first Admit failed uncertainly (WouldBlock behind a recall)
then got PERMISSION on every QUERY until the guest blocked the session (zq3-r9
R9-1, probably zq3-r8 R8-1 too). Task o84 allows every opcode:

- the resume executes only the bytes the original CALL already authenticated,
  which a repeated identical CALL may already resume for every opcode;
- another session cannot name the claim: claims resolve per scope, the scopes
  must match, reconciled bindings never resume and the payload hash binds the
  full claim;
- an exited issuer, or a same-revision credential byte mismatch, does not
  replay blindly: the bridge's preparer re-runs the credential, exit and Unix
  checks against the current state and protects a TERMINAL failure (STALE)
  instead. An older byte-identical credential revision is accepted, as for a
  repeated CALL (credentials are sampled at syscall entry). Only the cleanup
  opcodes (FORGET, DESCRIPTION_RELEASE) and DRAIN_WRITE tolerate an exited
  issuer, as on first dispatch (and, for the cleanup opcodes, at ALLOCATE);
- Admit runs again in full (seal, readiness, recall barrier, drain validation,
  source floor). A DRAIN_WRITE matched to its recall's frozen reservation
  cannot go stale, because `drained()` holds that recall until the drain is
  TERMINAL; an unmatched one is refused with Unavailable/Permission, which are
  not definite refusals, so it stays INDETERMINATE.
- A DRAIN_WRITE has no ALLOCATE original: its number was spent by the dirty
  earmark and BindFrozen bound its exact call after the controller's
  `CheckFrozenBinding`. Its original is that bound call: the token is minted
  only while the earmark is open in the claim's scope with exactly the
  entry's call bound and the entry is that exact binding, RESERVED,
  UNPREPARED and not a gap (`boundDrainUnprepared`, task ou4). Until ou4 the
  mint required an ALLOCATE original, so a DRAIN_WRITE was admitted only on
  its first CALL. The guest sends that CALL as soon as its own STOPPED is
  ACCEPTED, so in an all-domain recall it usually arrives before the peer's
  STOPPED and gets WouldBlock; every QUERY resume was then refused PERMISSION
  and the recall stayed in DRAIN until the guest's window ended (zq3-r29
  R29-4: msync ETIMEDOUT, recall d94fd472 open in DRAIN with both STOPPED
  ACKs).

Each parked claim re-runs Admit, including the controller's `TryLock`, on
every guest QUERY (about 100 Hz per claim while a recall holds it); the next
lab run should watch that contention.

A definite admission refusal (j64) is the one way such a never-prepared claim
becomes terminal without preparation. viewcontrol returns
`controlledvalidation.AdmissionRefusal` only when a non-drain non-read
admission's minimum charge (`1 + 2` reserved cuts) exceeds `Bounds.Sources`.
In that case no ledger state can admit the binding. Admit runs before
PREPARING, so nothing was planned or dispatched. The provider then re-checks
the exact RESERVED/UNPREPARED entry under the execution lock. In one write it
records stage ADMISSION_REFUSED, a command-less failed plan, its outcome, the
bridge's proposed Result and snapshot, and TERMINAL. A crash leaves either the
untouched entry, whose resume refuses again, or the complete terminal record.
Every other Admit error leaves the claim RESERVED for QUERY to resume.
CheckSourceFloor makes the definite case unreachable for a valid enrollment;
it keeps a bypassed bound from wedging the session as zq3-r7 did.

The guest receives an actual GRANTED lease, then joins physical access only
after rechecking exact target visibility_generation/fence/revision locally. The guest local cache revision
increments on every verified stopped install, even if visibility_generation
stays unchanged; that local stamp is separate from the host lease fence/revision.
Fetched data, attributes and PTEs require that same stamp recheck immediately
before installation. An outstanding RPC is outside physical inflight: its own
request may cause a recall. Recall closes new access and acquisition of its
participating domains (all domains, or the one domain of a scoped READ recall) first,
joins existing physical accesses, revokes all writable aliases/PTEs and proves
TLB/MMU/pin/busy-page quiescence, then freezes exact bytes/provenance and emits
STOPPED. Intermediate protected local or normal cuts install while stopped;
drain completion does not wait for DRAINED. All exact original frozen entries
resolve and all intermediate installs complete before DRAINED; only then final
selection/install/reopen completes. Metadata conflicts follow the same closure.

Every event/ack binds complete domain, session, sequence, recall, authority,
inventory, closure, frozen manifest and exact tagged target. Duplicate sequence
must replay byte-identical data; stale/reordered/conflicting phase, changed
manifest/target or scope cannot advance state. Disconnect keeps pending tickets,
physical rights, dirty bytes, claims, pins and stopped domains; it invalidates
learned session acknowledgements. Reconnect requires actual reconstructed full
ledgers and original source closure or positive exclusion, then fresh exact
acks. Restart/new UUID/hash-only manifest is not continuity or exclusion. A
continuously surviving stopped domain may reack only under verified continuity.
This wire contract supplies no runtime/source restoration authority; the narrow
[C9 coordinator](../../internal/controlledruntime/restart.md) requires actual current-source recapture; missing evidence
keeps BLOCKED. No installation, mounts, SSH, VM or production action is authorized.


## Local evidence and remaining boundary

`python3 tools/spec/check_retained9p.py` checks both the unchanged1.0 corpus and
literal1.1 command/frame/digest/reply/freeze vectors from
[views.json](retained9p-fixtures/views.json). Its bounded ticket histories are a
design oracle only, including conflicting intent/principal, stable PENDING versus
terminal lineage, retained unknown gaps and resource partition. Go tests consume
those same literal bytes through actual host canonical/frame/closed-union code,
with malformed version/features/scope/rights/epoch/credentials/range/freeze,
untagged/null-target and response-lineage negatives, and mandatory-provider
refusal. The C suite exercises actual parser/routing, mixed session snapshots,
wrong Tversion, persisted minor flips with recomputed checksum, and actual local
fsync/reopen/lock/failure/downgrade refusal. None proves a durable lease engine,
actual signed enrollment, normal source receipts, physical MM or runtime cache
barriers. Source-byte receipts and command logs are retained in the isolated
j04 evidence directory; root runs complete merged gates separately.

## Controlled controller refinement (k04)

The explicit local controller additionally enrolls distinct acquisition and
preowned-control Ticket anchor/nonce families per full original Credentials.
ACQUIRE/RESERVE/RENEW use acquisition identities, FREEZE/RELEASE use controls;
QUERY/CANCEL keep original identities and RETIRE closes each exact family.
Transport class and identity family are separate. Refused/unknown ordinary
numbers remain retained for exact retry/closure and cannot strand preowned
control counters by sharing their family.

STOPPED's complete adopted manifest and authenticated kernel ACK universally
exclude future adoption of all old local revisions. Host-issued but unadopted
RESERVED/RESERVING entries can close only through mandatory typed physical Facts
binding that exact running-kernel/source contract and ACK provenance, exact STOP
event/domain/session/that domain's old fence, full issued ledger and exact omitted IDs. The
admitted running kernel captures revision before dispatch, requires LIVE and the
same revision/target at adoption and final writable PTE, closes before taking its
complete adopted snapshot, and increments revision before reopening. Missing
actual provenance/installation/barrier evidence blocks; omission, UUID or digest
alone proves nothing. FROZEN_PENDING/FROZEN/bound calls may never be omitted.

For positively excluded unbound reservations the host protects CANCELLING and
an exact proposed CANCELLED ticket reply, protects its ClaimNumber as a typed
no-effect gap in the ordinary provider (including an exact next-High allocation
if no earmark survived), and then publishes that reply/accepts STOPPED. Its exact
protected CANCELLED response id is the ordinary RETIRE.result_hashes gap id;
VIEW_QUERY/CANCEL of the original DIRTY_RESERVE retrieves it. This creates no
ordinary Claim, Result or OriginalHash. The immutable initial admission reply is
preserved. Partial two-ledger closure replays the same original id after reopen.

The host verified-command context accessor exposes detached native/controller/
scope/protocol/header and canonical command/payload hashes minted only after
actual Execute authentication/scope/version checks. It permits runtime Facts to
bind the actual ACK provenance without widening1.1. This observation alone is
neither kernel execution nor source/barrier proof. Native/platform verifiers
must use actual live supervised endpoint and admitted running component evidence;
local test shims and source equality do not grant runtime acceptance.
