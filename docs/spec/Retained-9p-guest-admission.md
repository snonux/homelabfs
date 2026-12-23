# Controlled guest admission artifacts

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


Task `s04` fixes this local provisioning contract. It changes no network wire,
normal publication or distributed authority. Implementation and deployment
status must be reported separately; this contract is not runtime readiness.

The controlled provider is explicitly selected, default off, built into the
complete custom kernel with built-in 9p and virtio-9p, SYSFS and SYSCTL. Its
operator Ed25519 public key is pinned in the admitted kernel configuration.
An empty or invalid key refuses admission. GCC-specific wrapper compilation,
including `-fwhole-program`, is part of the pinned build inputs; other toolchains
are not implicitly supported.

## Provisioning

The root initial-user-namespace administrator writes one complete bounded
artifact to `provision_v1`. Fragmented assembly, replacement and reset are not
supported. The canonical JSON wrapper has exactly:

```
{payload,operator_signature,group_signatures}
```

Its canonical payload has exactly:

```
{version:"homelabfs-guest-provision/1",boot_id,provider_nonce,groups,budget}
```

`boot_id` is the actual kernel random/boot_id, obtained from its shared kernel
getter. `provider_nonce` is generated once by this boot-owned provider and
cannot be restored or replaced. All UUIDs are nonzero lowercase standard UUIDs.
There are one through64 ordered groups. Each group has exactly:

```
{enrollment_bytes,enrollment_operator_signature,
 enrollment_domain_signatures,local_mounts}
```

`enrollment_bytes` is lowercase hexadecimal of the **original complete** Go
`json.Marshal(viewcontrol.Enrollment)` bytes. Preserve their actual struct field
order and every original domain, including remote guests. Do not substitute a
canonical reserialization. A private bounded enrollment parser accepts the exact
known Go representation, refuses duplicate/unknown fields and alternative field
order, and does not weaken the canonical network parser. Existing embedded
`[]byte` public keys retain canonical standard base64 JSON encoding and decode
to exactly32 bytes. Original signatures are exactly64 bytes encoded in lowercase
hexadecimal. The original operator signature and ordered array of `{host,guest}`
domain signatures verify the exact original enrollment bytes against the pinned
operator key and each corresponding original domain's host and guest keys.

The admitted local `Profile.Name` is1..255 printable ASCII bytes excluding
`<`, `>` and `&`. Quote/backslash retain their exact Go JSON escaping. Unicode,
control and HTML-containing profile names refuse this local implementation;
the canonical network tokenizer remains unchanged.

The outer operator signature verifies the complete canonical **payload** bytes.
`group_signatures` aligns one-for-one with groups. Every entry is an array of
`{host,guest}` signatures aligned exactly with **all** original group Domains,
including remote domains. Each signs that same complete canonical payload.
Missing, extra or reordered signatures refuse installation.

`local_mounts` contains exactly the original domain indices whose signed
`Scope.guest_boot` matches this actual boot, in strictly increasing index order.
Each group contributes at least one local domain. Every local row must share
this kernel's signed VM identity; remote domains are preserved and verified but
are never mounted or physically attested by this kernel. A mount row has exactly:

```
{domain_index,session,device_tag,device_name,user_namespace,idmap_hash,
 realm,subject,anchor,nonce,view_control_nonce}
```

The session equals its indexed complete scope. Device names/tags are1..255
ASCII bytes without slash, with no truncation. Subject is lowercase hexadecimal
encoding1..1024 bytes. Namespace UUID is a signed protocol identity; the kernel
independently captures and checks actual `init_user_ns`, its uid/gid map, mount
superblock and live client/virtio device. Other namespaces/maps refuse.

Group enrollment IDs are unique. Local sessions, device names and device tags
are globally unique, with no ambiguous reuse. Total local rows cannot exceed64.
Ordinary principal family fields remain separate from the exact signed
acquisition/control anchor+nonce lanes in `TicketFamilies`. Distinctness concerns
the full lane identities; anchors need not individually differ. The signed
`view_control_nonce` must equal its exact control lane nonce. Internal1.4 fields
retain both view anchors and the acquisition nonce rather than relabeling the
ordinary family. Closed older protocol bytes and behavior remain unchanged.

Budget has exactly `{ordinary_bytes,control_bytes,reservations,cookies,received}`.
Each byte capacity is1..1GiB and their checked sum is at most1GiB. Reservation
slots are1..8192; cookie and received-owner slots are each1..4096. Reservation
and received-owner slots must also cover the mount slot floor (below). No zero,
overflow, duplicate fields or defaults are accepted. Charge actual bookkeeping
or explicitly bounded fixed storage. Ordinary resources never borrow control.
These caps establish finite component ownership, not C7 funded-progress or full
4MiB canary acceptance.

Both the complete provision and the worst-case complete observer serialization
must fit128KiB. Before installing any state, preflight all domains with full
non-LIVE phase/hash fields and maximum-width counters. Refuse overflow rather
than admit an inventory that cannot later publish STOP evidence. Count maxima
do not promise that every maximum-size enrollment fits. Verify all signatures,
shape, capacities and index mappings before installation. Once installed, local
identities remain present despite subsequent failures or uncertainty.

## Retained allocation accounting

Before publishing the registry, C6 computes an immutable `control_base_bytes`.
It includes each retained registry/mount/enrollment structure and one complete
`hfs_session` per local mount, each owned JSON
structure, raw bytes including its terminator and compacted token array, all
four128KiB snapshot packages, one128KiB+1 artifact input buffer, accepted-open
bookkeeping and a permanent8MiB accepted-operation staging reserve. If that base
exhausts the signed control budget, installation refuses transactionally. Every
later control reservation includes the base when checking its limit; unreserve
cannot return base ownership. Ordinary allocations cannot borrow it.

The staging calculation conservatively permits two overlapping parser packages,
each containing a JSON structure,128KiB+1 raw bytes and two initial/compacted token
arenas of `(128KiB/2+1)*sizeof(hfs_token)`, plus three128KiB work buffers and128
extra canonical-profile bytes. It is under5MiB of requested allocation bytes on
the pinned target; an actual compile-time assertion requires it to fit the8MiB
reserve. Retained group/registry allocations are counted separately. The accepted
open allowance is8192bytes per observer/artifact open; a compile-time assertion
covers the actual kernfs-open and seq-file structures. A separate4096byte fixed
allowance covers provider/observer globals and their small boot bookkeeping.
These are requested-allocation accounting bounds and conservative reserves,
not measurements or guarantees of kernel RSS, allocator slab residency or
physically prefunded progress. C7 and deployment sizing remain separate work.

Provision and bind share one accepted administrative open slot. Their existing
kernfs `prealloc=true` buffer and `prealloc_mutex` serialize same-fd input copying
and the callback; `of->mutex` alone starts too late to bound concurrent copies.
The underlying Linux6.1 kernfs allocates generic open/prealloc/seq-file objects
before `ops.open`. Rejected/in-flight pre-admission VFS/kernfs syscall allocations
and allocator rounding are outside the signed retained/live-provider budget.
This contract does not claim a global bound on privileged root syscalls.

The unchanged reviewed214 example artifact signs only1MiB of control budget and
therefore refuses this implementation's staging base. Tests preserve its bytes
and hash as an insufficient-budget negative and derive a separately signed16MiB
positive, preserving every original enrollment byte and original signature.
That positive also raises its 32 reservations/received to 2048/512, above the
mount slot floor of its four mounts (since et4 that floor is 1024/200; the
earlier 1024/256 would have sat exactly on it, D15).

### Mount slot floor (`w54`)

zq3-r3 provisioned 32 reservations. bind_super's first progress lane needs 17
slots in one partition (a completion parent plus 16 children) and refused with
ENOSPC before ROOT. After installing the groups, provisioning therefore also
refuses, with ENOSPC, any budget whose `floor(reservations/2)` or
`floor(received/2)` cannot hold the credits that stay charged while every local
mount is bound, bootstrapped and serving one first operation. Per mount this is
95 (features32767) or 78 (16383) control and 128 ordinary credits, and 15 or 14
control and 25 ordinary Received slots. The ordinary floor (et4) is the earlier
75 credits and 12 Received slots, plus the per-mount cleanup overflow pool
(counted as a full 18-credit, 3-Received owner; the pool is its 17-credit
package) and five 7-credit, 2-Received cleanup units: PROCESS_EXIT for the
mount process and for the first operation's process, and a worst-case first
CREATE's token and two description units. The same mount's claim window then
holds 7 of its 48 slots (ROOT, the first operation and the five units). Two
32767 mounts need reservations ≥512 and received ≥100; `runtimeprep` also
requires 171 MiB of ordinary bytes per mount. The derivation is in
`hfs_controlled_internal.h` and the
[guest integration README](../../tools/integration/linux9p/README.md#failed-bind_super-close-and-slot-floor-w54).
Bytes are not part of this floor; they remain checked at reserve time.

## One-time controller binding

One group is bound by a separate root-only complete write of this canonical
wrapper:

```
{payload,operator_signature,domain_signatures}
```

Payload has exactly:

```
{version:"homelabfs-guest-bind/1",boot_id,provider_nonce,
 provision_hash,group_id,controller}
```

`provision_hash` hashes the installed complete canonical provision payload.
`group_id` is the existing enrollment.ID. Domain signatures cover every original
domain of that group, in its original order, using the same hex encodings and
exact cardinality rules. Operator and domain keys sign the canonical bind payload.
Endpoint, serving-generation and key tuples remain immutable from provision.
Bind a group successfully exactly once. Replays, replacement and controllers
reused across distinct groups initially refuse.

## Bootstrap and retained ownership

1. Install complete signed local inventories with no source or workload rights.
2. C5 observes that inventory and the host constructs the actual controller.
3. Install the corresponding signed group binding.
4. Enroll an exact device tag once, then create the actual 9p client.
5. Bind the real in-use virtio channel/client/device and copied bounded name/tag.
6. Permit only fixed typed HELLO before superblock binding. HELLO grants no
   source, capability, map or ordinary-allocation authority. Its payload is
   the exact tuple for the enrolled features (16383 or 32767), so the guest
   builds it only after step 4 succeeds, and the ACCEPTED selection must echo
   that same enrolled tuple.
7. `hfs_fill_super` captures the actual superblock pointer, `s_dev` and namespace
   before credential capture, ALLOCATE and ROOT. Ordinary, capability and source
   use requires the full signed group, controller, client/device and sb binding.
   If creating the progress lanes fails, the sb binding is undone and no lane
   exists. kill_sb still runs; its terminal close preparation then refuses
   with ESTALE and the session stays retained, blocked and claimed (`w54`).

The transport getter checks live channel membership and the actual in-use
client/trans/vdev relationship under its existing lock. It retains a device
reference and copies names/tags while protected; no channel-owned string escapes.
A device reference pins identity, not continued transport liveness. Admission and
received verification recheck that actual lifetime. Caller JSON, booleans, parsed
receipts, hashes and diagnostic transported flags cannot establish it.

Prepared/unbound sessions refuse source access. Failed or uncertain ownership
retains consumed identities and resources. Source-byte verification remains the
real host C5 journal/catalog/payload verifier. The kernel additionally requires
private actual received provenance, exact original request/response/target and
physical-state validation. It cannot infer those duties from signature success.
The read-only SOURCE verifier additionally checks the exact privately selected
lease/reservation/entry span and strict capture revision/phase at consumption.
Initial leases consume it before physical binding; copied historical bytes do
not remain fresh grants after a phase change. FROZEN adoption retains the actual
received entry after exact expected-byte comparison, and rechecks the quiescent
physical capture under the view lock. No parsed expected entry creates authority.
Existing `json->owner` continues to own request lifetime, independently of private
received provenance and exact descendant spans.

The observer freezes one complete immutable snapshot per open across chunked
reads/seeks, with four128KiB slots and exact EOF. It preserves all original local
stopped/uncertain domains and the exact C5 phases/event/ACK-payload hashes. Publish
a phase only after actual STOP/adoption/PTE/source duties and before its ACK.
There is no boot-local reset/unload/reconstruction interface. C7 separates definite local owner disposal from uncertain retention and verifies
protected ordinary/view floors as described below. Positive whole-session
handoff remains unsupported until task614 implements the
[separately negotiated terminal contract](Retained-9p-session-retirement.md).

## C7 aggregate ownership and closing

The signed totals remain unchanged. Ordinary and control byte pools never borrow
from each other. Each receives `floor(reservations/2)` reservation slots and
`floor(received/2)` private received-owner slots; an odd final slot is unused.
The provider accounts all local mounts together and retains per-session credit,
received-owner and admissibility-cookie counts. Cookies also obey their existing
independent signed aggregate limit. These live counters do not recycle permanent
host capability, source or ticket identities and tombstones.

Before exposing an original controlled1.4 request or ticket, admission reserves
its completion bytes and finite reservation/Received slots in that actual owner's
semantic class. Exact existing claim/credentials/intent or complete ticket and
saved operation/query bytes select this private package. Native reserved tags,
cells and channels retain their original scheduling rules: ordinary QUERY,
VIEW_QUERY/RENEW/CANCEL data and descendants remain ordinary resource owners;
earmarked drain and genuine control families remain funded controls. A caller
reserved flag cannot select the resource class. The independent cleanup identity
gate allows exact existing owners to consume preowned ordinary capacity while
closing or globally saturated, without reopening ordinary Source/target ingress.
Since `et4` that preowned capacity is concrete for the four cleanup opcodes: the
unit their object prepaid at grant time (below), so a saturated lane, a blocked
or delayed RETIRE and a full claim window refuse new grants, never a cleanup.

`hfs_completion.inc` computes simultaneous-phase bounds from actual response,
token, candidate and private Received/copy sizes. Ordinary phases cover retained
ALLOCATE/QUERY, required snapshot/caller copies and uncertain carriers; GAP adds
retained complete GAP/QUERY and its two scratch buffers (a cleanup's scratch is
sized to the cleanup payload cap, below). View phases cover initial,
current and query owners plus required copies. Admission precharges16 reservation
slots and3 Received slots for each request/ticket package. Controlled originals
use4MiB request and1MiB ticket buffer allowances in addition to the computed
completion package; older profiles retain their16/4MiB allowances. Signed budgets
are unchanged: insufficient complete capacity refuses before original exposure.

Cleanup profile (`et4`, [design](../design/et4-cleanup-reserves.md)). The four
cleanup opcodes (DESCRIPTION_CLOSE, DESCRIPTION_RELEASE, FORGET, PROCESS_EXIT)
use a smaller profile, prepaid or not: a128KiB request allowance (payload cap
32KiB, command cap payload + context +1024) and a package with its own limit of
5 slots, 2 of them Received, and a reply cap of context + claim cap +4096 bytes
(12KiB). Every package now carries a slot limit: it reserves exactly that many
slot credits and admits no child beyond them, and a definite close walks only
its own positions. The object that needs the cleanup prepays it when it is
granted: before a LOOKUP, CREATE, MKDIR or SYMLINK is numbered for its PATH
token (one unit), before an OPEN or CREATE for its DESCRIPTION (two: the first
close and the release) and at a process's first capture (one: its
PROCESS_EXIT). A unit is a request allowance plus a cleanup package (7 slots,
2 Received, 3MiB) and one slot of the session's claim window; a full lane or
window refuses the grant with ENOSPC before anything is sent. The cleanup then
takes its object's unit as its whole request charge, so a full lane cannot
refuse it. Only a description's first close is prepaid (no callback sees `dup`
or `fork`); a later close charges the cleanup profile fresh and only that
`close(2)` can fail. A cleanup ALLOCATE's never-read receipt is freed once
validated. Rules G1 to G11 of the design hold: prepay, one owner, dedicated,
no fresh charge at cleanup time, the unit covers the normal path, no
recursion, returned exactly once, overflow only beyond the normal path,
conserved lane, one claim per object and the conserved claim window.

Each mount also preowns an ordinary cleanup overflow pool, one ordinary
package created at superblock binding and closed at session free. A cleanup
package whose own slot, Received slot or bytes run out (gap resolution, a
second uncertain exchange, a Received copy) borrows that one child from the
pool; the borrowed credit returns to the pool. The pool is never a request and
holds no claim-window slot.

Each actual session separately preowns an event lane and retirement lane at
superblock binding, before any non-HELLO ingress. The event lane reserves6 Received
slots for `pending[3]`, `last_event`, reposted WAIT and ACK; its byte bound includes
both in-flight carriers and required retained parses/workspaces. Two independent
Received slots and a separate byte/slot package cover ordinary/view retirement
cuts, uncertain carriers and floor scratch. Retained floor attempts cannot consume
ACK capacity. The production event worker reposts WAIT before ACK and frees its
previous event only after processing/ACK; these lifetimes determine the bound.
The installer's existing re-signed16MiB positive fixture proves only installation
and immutable metadata admission. Actual SB/operation admission additionally
requires these computed packages; that fixture is not a full runtime capacity
claim and no signed fixture budget is raised to pass C7. Its w54 slot raise
only satisfies the provisioning slot floor.

Carrier credit covers command/raw/parsed response/token/frame packages before
allocation. Received bytes and a Received slot are also admitted before response
data is created; the command bound uses checked `payload + context +1024` grammar
arithmetic rather than the larger command arena. Successful private construction
shrinks only definitely unused suballocation to actual parse ownership. Complete
EVENT and FLOOR retained-envelope bounds (64/32KiB) follow the existing16KiB
unsigned-receipt verifier limit,8KiB domain/target bounds,4KiB context and fixed
closed-envelope fields; carrier/raw wire profiles retain their existing limits.
Closed ALLOCATE/CALL/GAP and earmarked empty-data DRAIN replies carry no full
credentials/groups or Source receipt and fit context+claim+1024, including the
complete mapped/native envelope. Other QUERY/view data retain their full profile,
except (`et4`) the four cleanup opcodes' QUERY replies: their result is closed
(attributes and capacity null, count 0, data empty, no capabilities or entries;
the guest refuses any other shape) and the whole reply is at most context +
claim cap + 4096 bytes. A cleanup's GAP scratch is two cleanup payload caps
(64KiB) instead of two full bodies.

A definite parent reap may return unused completion capacity, while descendants
keep their actual package and slot charges through independent references. That
capacity is the unused bytes and (`8r4`) every reservation and Received slot that
no live child uses: a closed package keeps its parent slot and one slot per
child, with Received slots only for Received children unless the plain slots run
out. Each slot returns exactly once; a closed package admits no new child. An
uncertain candidate preserves the complete package conservatively. Mandatory
completion draws existing ownership; optional extra copies may ordinary-refuse.
No failure resets counters. Saved ALLOCATE candidates also retain their immutable
response profile so exact same-cell retry cannot outgrow its original funding.

RELEASE_CELL checks its128-byte closed canonical ACK without allocation, reserves
carrier ownership, then parses/frees the ACK before command allocation. HELLO has
no private Received association: its actual carrier candidate stays attached to
the returned JSON until all arenas, associations and the JSON allocation are
freed. The saved generic owner callback runs after that destruction; existing
result-user release is correspondingly delayed safely. Signatures/public flags
alone still grant no private Received authority.

Ordinary retirement payload/comparison and view comparison scratch draw the
session retirement lane; GAP comparison/nested payload scratch draw its actual
ordinary request package. Immutable ordinary/per-family retirement attempts retain
their original full issuer, first/through cut, exact payload and any complete reply
until consumption or authenticated BLOCKED. Later requests/tickets never replace
an unresolved cut. An already authenticated ordinary floor is revalidated against
the exact still-owned attempt before reaping after a late borrower releases it.

HELLO uses an explicitly typed control reservation before an sb
exists; this grants no source or workload rights. Signed budgets are not
increased to make a package fit. Allocation errors preserve uncertainty; these
are requested-allocation bounds, not an allocator-residency or OOM guarantee.

STOP closes ordinary admission before examining any owner. The controlled1.4
physical entry gate also checks blocked/closing state. A bare local fence is
never physical STOP: existing authenticated recall helpers still join entrants,
revoke aliases, reject pins and capture the complete frozen manifest. Pending or
busy cleanup retains the session/device/module and all held resources. The
original observer rows and phase evidence remain present.

Closing permits only existing typed control progress under the still-live
original group/device/endpoint identity. A control CALL must exactly match the
original claim, complete credentials and immutable DRAIN_WRITE intent of a
held, bound, preowned dirty request. READDIR_CLEANUP must exactly match the
preowned cleanup buffer of its still-borrowed terminal READDIR parent. These
comparisons borrow immutable buffers under the session lock before carrier
allocation; no RPC or parser allocation runs under that lock. Generic CALL,
new acquisition and new ordinary cookies remain closed. No native transport
class is relabeled. Only the exact locally disposed credit may be returned by
unreserve; retained dirty/request/unknown owners are never blanket-freed.

Ordinary retirement consumes a contiguous same-issuer prefix from the existing
shared principal floor, preserving every full original credential tuple. Held
results, users, unadopted results and unresolved numbers stop that prefix.
Never-prepared gaps retain the actual full GAP_RESOLVE envelope and the exact
QUERY DECLINED envelope with `result:null`; their protected `proof_hash` is
coverage, without an invented `Result.id`. Only an actual authenticated mapped1.4
QUERY with exact scope, claim payload, enrolled protocol and native endpoint can
expose DECLINED from the protected original no-effect entry. Direct lookups,
CANCEL and older protocols keep their conservative INDETERMINATE projection;
prepared/effected entries cannot use that path. Private transport association binds
those original replies but cannot itself destroy a claim. Destruction requires
a real signed FLOOR in the complete privately received mapped response, matched
to the actual original retirement payload and still-owned local prefix.

VIEW_RETIRE uses the distinct1.4
[VIEW_FLOOR receipt](Retained-9p-mapping.md#view-retirement-receipt) and passes the
borrowed complete response through the provider callback before releasing any
ticket. Its original family/credentials, through, hashes and protected proof
must match. Family floors and number counters remain monotonic for as long
as the family's row exists. The signed enrollment selects one of two modes
(task vv4; "Identity recycling" in
[view leases](Retained-9p-view-leases.md#operation-union-and-protected-result-union);
operator sizing and failures in
[runtimeprep](../../internal/runtimeprep/README.md#view-families-legacy-and-live-mode-tasks-uv4-vv4)):

- **Legacy mode** (no `Bounds.LiveFamilies`): rows are kept for good, and a
  session creates at most 4096 families over its lifetime. The guest refuses
  a further one (`-ENOSPC`, nothing charged) and the host enforces the same
  bound itself (NoSpace, final for its cell: the guest gets `-EPROTO` at
  once and blocks the session, task 6y4; the same in live mode). A
  lease-taking process creates two families, so a
  session's 2049th such process is refused, however many have exited.
- **Live mode** (signed `Bounds.LiveFamilies` L, 2 to 4095): the guest
  counts the places a session holds, at most L, and refuses a further family
  `-ENOSPC` with nothing charged. It gives a process's places back only when
  it releases the process's record: PROCESS_EXIT answered and every family of
  the process retired (RETIRED answered) and released. The host keeps at most
  L + 1 rows per session and, when a new family would exceed that, drops the
  rows of processes the bridge marked exited that have no ticket, lease or
  reservation left, except the family of the session's latest protected
  VIEW_RETIRE. Every VIEW_RETIRE of a session is sent by the holder of its
  retirement lock, one at a time, and the holder waits for its answer or
  blocks the session before it releases the lock (precondition P-G of the
  vv4 design). Live mode has never run in the lab.

`retire_session` inspects actual local owners and refuses while requests,
unknown candidates, cells, credits, cookies or physical/source owners remain.
Even a provably never-issued case cannot invent a protected terminal handoff.
Task614 must provide the explicit terminal proof; RELEASE_CELL remains a cell
replacement operation and supplies none. C7 component evidence and the later
unchanged4MiB/native guest/platform acceptance remain separate.

## Cryptographic boundary

The owned wrapper uses unchanged pinned Monocypher4.0.3 SHA512 Ed25519 verification.
It requires canonical prime-subgroup A and R and rejects identity A. Identity R
requires the real signature equation to verify. This deliberately refuses mixed
order inputs accepted by more permissive verifiers. It exposes no signing or
encryption API. Generic local-artifact messages are bounded to128KiB; V2 receipt
unsigned messages retain their separate16KiB bound. Cryptographic primitive and
compile-only evidence creates no provider, source or physical authority.
