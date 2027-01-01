# Coordination allocation and admission storage

> **What:** The coordination service on etcd or memory: capabilities, policy,
> allocation, closure reservation and reads. The daemon only reads grants with it, off
> by default. **When:** Before changing
> internal/coordination or its etcd use. **Sections:** Principal capabilities
> and namespace; Policy and manual emergency admission; Allocation and
> uncertain outcomes; Closure reservation (RC02 addendum); The first authority;
> Withdrawals; Rollback; Publication claims (qa5); Reads, notifications and simulation; Validation
> scope and dependencies. This
> summary is not normative; the text below decides.

All-origin boundary (`cz3`): the API below remains the implemented v1
infrequent allocation service. It does not allocate per-operation grants. The
[normal protocol](Replication-protocol.md) installs an immutable all-admitted
origin set and closure authority, then A grants serial operations locally.
Remote O+A needs no B/etcd operation on the commit path. Authority transitions
must preserve the complete old origin/grant frontier and source obligations,
including origins outside replica placement, with sealed reports or equivalent
verified durable coverage and positive origin/read-cache fencing. The v1 policy
and per-volume Allocate API alone cannot activate that authority; successor
schemas and closure-aware transition integration remain unimplemented.

Task `cr3` implements `internal/coord`, an infrequent control-plane client with
an etcd v3 backend and an in-memory simulator. One use in the daemon exists, off by
default: with
[`all_origin_etcd_endpoints`](Replication-protocol-W1-config.md) a node **reads** the
grants once at its start, for its promise floor (until 2026-12-24 this text said that no
backend is connected to a node's start). Filesystem operations and automatic takeover use
neither backend, and no daemon allocates, reserves or activates. An operator's command writes
[the first authority](#the-first-authority) of a volume. Normal I/O
must use locally installed validated authority without an etcd query per operation.

An allocation authorizes **starting takeover only**. It provides no serving
lease, cache exclusion, durable storage promise, selected history, replica
readiness, acceptance permission, workload publication or VM action. Every gate
in [Takeover](Takeover.md) remains independently required. In particular, a larger
allocated epoch never proves that an old owner has stopped or that its acknowledged
history was recovered. There is no lease expiry/clock-based fencing shortcut.

## Principal capabilities and namespace

Each client binds one cluster UUID and one of three capabilities. Deployment must
provision separate certificate identities and matching etcd RBAC roles; selecting
a capability in Go does not grant server permissions. `Permissions` returns the
minimum ranges for external provisioning; the client cannot manage users or roles.

The root is `/homelabfs/v1/clusters/<canonical-cluster-uuid>/`:

| Suffix | Meaning | Daemon | Controller | Operator |
|---|---|---|---|---|
| `policy` | Complete versioned policy document | read/watch | read/watch | read/write/watch |
| `grants/<volume-uuid>` | Latest attempted normal ownership allocation | read | read/write | read |
| `configurations/<configuration-uuid>` | Immutable allocation/reservation history | none | read/write | none |

`policy` is an exact key, without a prefix wildcard. Directory ranges include the
trailing slash and use etcd's lexicographic prefix successor as the exclusive end;
foreign clusters and sibling names are outside the grants. The controller needs
read/write on reservation keys because its transaction compares absence before
writing. RBAC cannot prevent a trusted controller from bypassing this API or
semantically invalidating a grant; controller credentials must remain private.
There is no key-delete or history-cleanup API. A [rollback](#rollback) has keys of its own, which only the operator's role has. Restoring old etcd snapshots,
namespace reuse and manual edits require the controlled recovery procedure from
Takeover; a fresh/reduced etcd revision is never authority over storage promises.

`NewEtcd` requires explicit HTTPS endpoints, explicit trust-root, client-certificate
and private-key files, a certificate CN for the etcd user, TLS 1.3 or later, and
positive dial/request timeouts. It uses standard certificate/server-name checks.
There is no plaintext, insecure-verification, password or system-root fallback.
Files/ancestors and credentials require administrative protection. Endpoints are
not automatically discovered. Deployment owns server/peer TLS, enabled etcd auth,
certificate expiry/rotation, network restrictions and independent bootstrapping.
The constructor creates the connection pool; a subsequent operation establishes
whether the endpoint and credentials are usable.

## Policy and manual emergency admission

`Policy` format 1 embeds a complete validated `cluster.Config`, reusing its
explicit admission/address/fixed-three-member placement rules. `PutPolicy` is an
operator-only compare-and-swap: revision zero creates only, later writes require
the exact previous etcd modification revision and a strictly increasing registry
revision. The cluster UUID must match the client's namespace. Values are bounded
to 1 MiB and use the package's canonical versioned JSON; malformed, unknown,
duplicate, aliased or noncanonical stored fields fail closed.

Normal policy contains no emergency permissions. Emergency policy requires a
nonzero emergency generation, an explicitly admitted serving-node identity and
an optional bounded list of manually installed recovery-only node/volume grants.
Unknown, removed, duplicate or unspecified recovery grants are denied. No node
can automatically join through WireGuard membership, a larger epoch or a return
from partition. `CheckRecovery` authorizes only the named recovery-transfer scope;
it never makes that peer a normal replica or primary. All normal allocation is
blocked while emergency policy is installed, including allocation to the named
serving node.

Storing a normal or emergency policy **does not activate that mode**, revoke
existing sessions, authorize data loss, prove exclusion of stale clients, restore
normal replication or satisfy the emergency entry/exit barriers. The caller must
perform those separate [Emergency](Emergency.md) and Takeover workflows before
installing any serving configuration. This package supplies no automatic rejoin,
mode transition engine or local policy hot-reload path.

### Policy format 2 (EM20 addendum)

Status: implemented as types, validation and canonical JSON, task `q05`
(EM20), 2026-12-13, pre-zq3 (`internal/coord/policy_v2.go`,
`internal/cluster/config_v2.go`). Nothing stores or reads format 2 through
`PutPolicy`, `GetPolicy` or watches yet (EM21 added the controller and made
the reservation accept triggers 4 and 5, but did not wire format 2). Every decision
below is **decided 2026-12-13 under the owner's delegation; the owner may
override.**

- **Static config format 2** (`format_version` 2) lists registry admission
  only: cluster, registry revision and nodes with exact addresses and
  `pending`/`admitted`/`removed`. It has no `volumes` key and never names R
  ([G11](Takeover.md#joint-node-and-replica-set-admission-nr3)). A registry
  built from it (`NewV2`) admits only admitted nodes to `CheckPeer` and
  refuses every `CheckAssignment` and `CheckOrigin`. `AdmitV2` flips one
  pending node to admitted at the next registry revision; an unknown,
  admitted or removed node is refused (re-admitting a removed identity is out
  of scope). The registry flip is transport eligibility only (see "Registry
  state of D during an admit" in Takeover.md; the flip survives an attempt
  that ends before `I4`, decided under the delegation); membership in
  S comes from the ADMIT attempt's activated authority.
- **`PolicyV2`** (`Format` 2) holds a format-2 registry, the format-1 mode and
  emergency fields, and per volume its history, its `Closure` and a
  `Replicas` mirror of R: 3 to 4096 admitted nodes in ascending byte order,
  no roles. The mirror is for plan checks only and never installs R.
- **`Placement`** (optional, normal mode only) authorizes one attempt:
  `Attempt`, `Trigger` 4 (`PLACEMENT`) or 5 (`ADMIT`), `Closure`, `Volume`,
  `Leaving`, `Target`, the observed installed `Authority` hash (lowercase
  hex) and `RegistryRevision`, which must equal the policy's registry
  revision. A move names V, X and D: V a member of the closure, X in R(V), D
  admitted and outside R(V). An admit names only D: admitted (the pending
  flip lands in the same policy revision) and in no member's R. A re-install
  is trigger 4 with no V, X or D and at least one `Supersedes`. `Supersedes`
  is ascending and unique, 0 to 32 entries, as in the attempt record. A plan in
  emergency mode is refused. The checks that need the installed authority (D
  in S, X neither A nor B, one live attempt) stay with the controller and the
  kind-28 graph rules.
- **Format separation.** Format 1 is unchanged byte for byte (its canonical
  bytes are pinned by a test). The format-1 reader refuses format-2 bytes and
  `DecodePolicyV2` refuses format 1, so no node reinterprets the other. A node
  that loaded static config v1 or policy format 1 cannot express a fourth
  replica and refuses admit and placement plans.

## Allocation and uncertain outcomes

A controller supplies an admitted assigned candidate, fresh daemon incarnation,
volume UUID, exact policy modification revision and exact latest grant revision
(zero only for a volume without any allocation). The policy's configured history
is a floor; a previous allocation's epoch and coordinator term are also floors.
The successor increments both, retains the recovery generation, and obtains a
fresh random version-4 configuration UUID. A generated UUID matching any currently
installed volume configuration is rejected before the transaction. Counter exhaustion fails closed.
A change of recovery generation across existing allocation history is refused;
controlled new-generation recovery belongs to its separate protocol.

One etcd transaction compares the policy revision, per-volume grant revision and
configuration-reservation absence, then writes the new grant and immutable
reservation together. Competing requests using the same predecessor yield at
most one winner. Both keys record the exact cluster/volume/candidate/incarnation,
history and policy revision. Every successful allocation, including one whose
reply is lost, leaves its UUID reservation and full attempt history intact.
Policy changes cannot reset allocated counters. Reservations are never deleted.
`Allocate` is per volume. A crash transition uses the
[closure reservation](#closure-reservation-rc02-addendum) instead, which applies
the same per-volume history rules to every member in one transaction and
writes the grants only at activation.

An RPC failure or deadline may follow a committed transaction. Do not treat it
as proof of rejection or blindly increment/retry with an invented predecessor.
Read the grant using quorum-backed linearizable `GetGrant` and reconcile the
attempt. Reusing the old exact predecessor cannot create a second grant. There
is no automatic retry of failed transactions inside this package. An existing
allocation does not imply continuing authority during coordination failure.

## Closure reservation (RC02 addendum)

Status: specification, task `ez4` (RC02), 2026-12-12, revised after review
round 1. Implemented by task `nz4` (RC10) in `internal/coord/closure.go`
(`Reserve`, `Activate`, `GetAttempt`, `GetReservation`, `GetActivation`) for
both the etcd and memory backends; the shared contract test covers both, see
[RC10 implementation decisions](#rc10-implementation-decisions). Every decision
here is decided 2026-12-12 under the owner's delegation; the owner may
override. It closes `Takeover.md` "Allocation is separate from activation",
which left the closure-wide key codec open. The
[transition controller](Takeover.md#crash-transition-controller-addendum-rc02)
uses it in steps `D2` (reserve) and `I4` (activate). Existing keys keep their
meaning; the only change to the per-volume `Allocate` is the extra compare
below.

New keys under the same root:

| Suffix | Meaning | Daemon | Controller | Operator |
|---|---|---|---|---|
| `transitions/<attempt-uuid>` | Immutable attempt record, created once | read | read/write | read |
| `reservations/<volume-uuid>` | The attempt that currently reserves the volume, with its reserved history | read | read/write | read |
| `activations/<volume-uuid>` | The activated closure authority for the volume (G-06 pointer (b)) | read | read/write | read |
| `withdrawals/<volume-uuid>/<node-uuid>` | The last [withdrawn fence request](#withdrawals) of a node | read | read/write | read |

Values use the package's canonical versioned JSON (format 1, exact
re-encoding, unknown or duplicate fields refused). Size bounds keep every
transaction under etcd's default 1.5 MiB request limit: an attempt value is at
most 128 KiB, a reservation or activation value of a takeover at most 8 KiB, so a 32-member
reserve sends at most 128 KiB + 32 × 2 × 8 KiB = 640 KiB and an activation at
most 32 × 2 × 8 KiB = 512 KiB (grant values are already far smaller).

- **Attempt** (`transitions/`): `Format`, `Cluster`, `Attempt`, `Controller`
  (node and incarnation), `Trigger` (1 sequencer, 2 partner, 3 cold; 4 placement and 5 admit
  assigned by EM20 and accepted by the reservation code since EM21; 6 a [rollback](#rollback), never from `Reserve`;
  7 a [new partner beside an owner that stays](Takeover/23-a-new-partner.md), reserved like 1),
  `Members` (volume UUIDs, ascending, 1 to 32), `Predecessors` (lowercase hex
  `NormalAuthorityHash` of each predecessor authority, ascending),
  `Supersedes` (attempt UUIDs, ascending, 0 to 32), `PolicyRevision`, and
  `Reserved`: per member, ascending by volume, the expected predecessor grant
  revision and the reserved successor `History` (generation, configuration,
  epoch, coordinator term).
- **Reservation** (`reservations/` and the member's `configurations/<uuid>`,
  same bytes): `Format`, `Cluster`, `Volume`, `Attempt`, `Members` (copy of
  the attempt's set), `History` (that member's reserved history).
- **Activation** (`activations/`): `Format`, `Cluster`, `Volume`, `Attempt`,
  `Authority` (hex hash of the successor `NormalAuthority`), `Manifest` (hex
  SHA-256 of the transition manifest payload), `Sequencer` and `Partner` (node
  and incarnation), `Lineage` (predecessor authority hashes, ascending).

**Reserved history.** Per member, the recovery generation is kept and a fresh
random configuration UUID is chosen that collides neither with an installed one
nor with another member's. The counters are the **common counters** of
[Takeover P1a](Takeover.md#where-a-participant-persists-its-promise-p1) (RC01):
one pair for the whole attempt, `E = 1 +` the largest epoch and `T = 1 +` the
largest coordinator term over every member's policy floor, current grant, and
the reserved history of every attempt named in `Supersedes` that reserved that
member. Every member's reserved history, and so its activated grant, records
exactly `(E, T)`. Counter exhaustion fails closed. (Review round 1 of `nz4`
corrected an earlier per-member wording here that contradicted P1a; P1a
governs.)

**No grant at reserve.** `Allocate` binds an owner, which must be an admitted
member of the volume's placement, and a fresh incarnation. The prospective A
is [intended since `D1`](Takeover/03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b)
and confirmed at `M1`, but owns nothing before activation, so reserve writes **no** `grants/<volume>`: the
allocation that authorizes the recovery is the attempt record plus its
reservations (`Controller` names who runs it; that is not an owner). The
grant is written at activation, naming the activated sequencer.

**Reserve** is one transaction. It compares the policy modification revision;
for every member, the exact `grants/<volume>` revision (zero only without
history), the exact `reservations/<volume>` revision (zero if absent) and the
absence of the member's new `configurations/<uuid>`; and the absence of
`transitions/<attempt>`. On success it writes, per member,
`configurations/<uuid>` and `reservations/<volume>`; and once, the attempt
record. A closure has at most 32 members, so a transaction stays within
etcd's default 128 operations per branch (3 × 32 + 2 compares, 2 × 32 + 1
writes); a larger closure is `NEEDS_OPERATOR(closure-too-large)`.

**Allocate while reserved.** The per-volume `Allocate` additionally compares
`reservations/<volume>` and `activations/<volume>` absent. A volume that has ever had a closure
reservation, or a registered [first authority](#the-first-authority), can therefore only change through closure transitions, and no
per-volume allocation can interleave an epoch between reserve and activation.

**Supersession.** Before building the transaction, the client reads, for every
member with an existing reservation, the immutable `transitions/<X>` of the
reserving attempt X. The new attempt Y may proceed only if, for each such X:
X is in Y's `Supersedes`, and X's `Members` are all in Y's `Members`. Every
attempt in `Supersedes` must reserve at least one of Y's members at the
compared revision (no stale names). Otherwise the client returns a typed
"rediscover" error and writes nothing. Because the transaction compares each
`reservations/<volume>` revision that was read, the check is against current
state. **RC10 enforces this in the coord client's reserve call**, not in
controller code, so no caller can skip it.

A merge of several reserved closures X1 … Xk is thus one legal reserve: Y's
members include all of theirs and Y lists every Xi. A racing subset and
superset leave exactly one winner: both compare the same revision of a shared
volume, one commits, and the loser either supersedes the winner by the rule
above (the superset) or rediscovers (the subset). The rule is the same after X
activated: a later transition reserves at least the whole activated closure,
because closures never split implicitly. Y carries forward the promises and
frames of every attempt it supersedes, but none of its closes or attestations
([rule](Takeover/08-rc01-close-and-notes.md#t2-proof-per-attempt)).

**Activate** is one transaction. It compares, for every member, that
`reservations/<volume>` still has the revision this attempt wrote, that
`grants/<volume>` still has the revision recorded in the attempt's `Reserved`,
and that `activations/<volume>` has the revision the controller read (zero if
absent). It writes, per member, the successor grant (`Owner` and
`Incarnation` = the manifest's `Sequencer`, `History` = the reserved history,
`PolicyRevision` = the attempt's; the sequencer must pass the `Allocate`
candidate check against that policy) and `activations/<volume>`. A superseded
attempt can never activate. 3 × 32 compares, plus the policy compare of the
RC10 decision below, and 2 × 32 writes fit the operation limit.

An unknown outcome is reconciled by linearizable reads, as for `Allocate`:
`transitions/<attempt>` exists exactly when reserve committed, and every
`activations/<volume>` names the attempt exactly when activate committed. No
retry invents a predecessor revision, and nothing is deleted. A reservation or
activation key authorizes starting or continuing the transition only; every
gate in Takeover still applies. A daemon reads `activations/<volume>` once in
`STARTING` as a hint, never per operation; the
[etcd watch](Replication-protocol-W1-config.md#etcd-watch-ad5-t1) reads it for its report only.

### RC10 implementation decisions

Each point below is decided 2026-12-12 under the owner's delegation; the owner
may override. They fill gaps in the addendum above without changing a key or
value layout.

- **Who supplies which revision.** `ReserveRequest.Members` carries, per
  member, the predecessor `grants/<volume>` revision the controller discovered
  (zero only without history). The client itself reads every
  `reservations/<volume>` and compares the revisions it read. `ActivateRequest`
  carries, per member, the `activations/<volume>` revision the controller read.
- **Activation compares the policy.** "The sequencer must pass the `Allocate`
  candidate check against that policy" is enforced by requiring the current
  policy revision to equal the attempt's `PolicyRevision` and by adding that
  policy compare to the activation transaction (3 × 32 + 1 compares, still
  within the operation limit). A policy change after reserve therefore fails
  activation with a conflict, and the controller supersedes with a new attempt.
- **Lineage is not caller input.** `Activation.Lineage` is copied from the
  attempt's `Predecessors`.
- **Partner check.** `Partner` must be a valid launch on a different node from
  `Sequencer` (as kind 18 requires); only the sequencer takes the candidate
  check, as the addendum says.
- **PARTNER reserves.** `Reserve` accepts `Trigger` 2 like 1 and 3: a
  `PARTNER` attempt runs `D2` as written (Takeover.md RC02b). The earlier
  denial, which matched the withdrawn `WAITING(partner-steps)` hold, was
  removed by SN04 (2026-12-13, decided under the owner's delegation; the
  owner may override).
- **Superseded reservation consistency.** Before superseding X, the client
  checks that X's `reservations/<volume>` value matches X's attempt record
  (same `Members`, same reserved history for that volume); a mismatch fails
  closed as an error, not as "rediscover".
- **Distinct configurations.** The fresh configuration UUIDs of one attempt are
  pairwise distinct as well as distinct from every installed configuration.
- **Typed errors.** `ErrRediscover` (nothing written) and `ErrClosureTooLarge`
  (`NEEDS_OPERATOR(closure-too-large)`); a lost reply stays an unknown outcome
  reconciled with `GetAttempt` and `GetActivation`. A retried `Reserve` whose
  attempt already reserves a member returns a conflict, never "rediscover",
  so a controller cannot misread its own committed reserve as not committed.
- **RBAC.** `Permissions` grants every role read access to the
  `transitions/`, `reservations/`, `activations/` and `withdrawals/` prefixes and only the
  controller write access, as in the key table. Because `Allocate` now
  compares `reservations/<volume>`, a principal provisioned from the older
  `Permissions` (without these read ranges) is refused `Allocate` until it is
  re-provisioned; `internal/labrunner` provisions from `Permissions` and needs
  no change.
- **Model.** `spec/tla/Coordination.tla` still models only the per-volume
  grant CAS; the closure race is covered by the contract test, not a model.

## The first authority

Status: implemented by slice T17 of `ad5` (`RegisterFirst` in `internal/coord/first.go`), used by one operator's
command, [`authority-register`](Static-cluster.md#the-first-authority-in-etcd). No daemon calls it.

No attempt makes the first authority of a volume, so neither `Allocate` nor `Activate` can write it. Without it
`Reserve` knows neither the authority's epoch nor a predecessor's grant. `RegisterFirst` only creates:

1. It reads the volume's grant, activation and reservation at one revision. Exactly this authority there, both
   keys from one write: done, nothing is written. Anything else there: `ErrOtherAuthority`, nothing is written.
2. The policy is created if there is none. A stored one has to be normal and to have the same registry
   revision and nodes, and this volume with the same history and members; it may hold more volumes. Else
   `ErrOtherPolicy`. No stored policy is changed.
3. One transaction compares the policy revision and the absence of the grant, activation, reservation and
   configuration keys, and writes the grant, the activation and `configurations/<uuid>`.
4. It reads again as in 1. An error then leaves the outcome open, and the same call may be made again.

A crash between 2 and 3 leaves a policy without an authority. That gives nobody a right, and the same call goes
on from there. **The policy takes one file of a volume, for good:** another build of the same formation has another
configuration and is refused, and so is a volume that the policy does not hold. No command changes a policy today.

The history is the file's own: epoch 1, its configuration and its recovery generation, with coordinator term 1.
`Lineage` is the authority's `FenceLineage`. There was no attempt and is no manifest, so `Attempt` (a version 8
UUID) and `Manifest` are made of the authority's hash: the same file gives the same bytes. `transitions/` has no
such attempt. The call uses a client with each capability, for step 2 the operator's and for the rest the
controller's; one etcd user may have both roles. A daemon's certificate has neither.

**An etcd that was set up anew does not know that the volume has gone on.** It would take the first authority
again. The command refuses this where the node's disk shows a promise that closes the authority, a stored successor or another
installed authority; a node that missed the takeover shows none of them, and there the promises of the others refuse the old authority. It is no repair for an etcd that lost its data.

## Withdrawals

Status: implemented by slice T13 of `ad5` (`internal/coord/withdrawal.go`), used only with `all_origin_etcd_gate`
([P7](Takeover/08-rc01-close-and-notes.md#t2-detection)).

`GateLook` reads the volume's grant, activation and reservation and one node's withdrawal in one transaction, at one
revision that it returns. `RecordWithdrawal` needs the controller's capability. It writes `withdrawals/<volume>/<node>`:
the launch, the authority's hash and the ordinals of the `FENCE_REQUESTED` and of its withdrawal in that node's log.

- Its transaction compares the revisions of all four keys with the look. An attempt that was reserved since is a
  conflict, and nothing is written.
- The same withdrawal again writes nothing. After a lost answer the node looks again.
- The value is overwritten by the node's next one and never deleted. It opens the gate of that one request of that one
  launch. It proves nothing to another node, and no takeover reads it.

**An etcd whose roles are older** than this key refuses the controller there. `CheckController` then says so, also to
`takeover-start`: provision again from `Permissions`.

## Rollback

Status: implemented by slice R4 of `or3` (`internal/coord/rollback.go`). `rollback-plan` asks `CheckRollback`, which writes nothing, and `rollback-run` makes both transactions. It is the etcd side of `L2` and `L7` of a
[rollback to a snapshot set](../design/Rollback-in-the-daemon.md#l1-to-l7), for a closure of one volume. *Decided under the owner's
delegation, the safest default each time; the owner may override.*

| Key | Meaning | Written by |
|---|---|---|
| `policy`, field `LossHold` | closure, transition and members of the one rollback that is between `L2` and `L7`; absent else, and then the bytes are those of before | `L2`, `L7` |
| `losses/<transition>` | plan hash, ended generations, serial, both launches, revisions that the plan saw | `L2`, create-only |
| `losses/<transition>/committed` | the bytes of the activation of `L7` | `L7`, create-only |
| `generations/<generation>` | the recovery generation is used, for good | `L2`: the new one create-only, each ended one if it has no key |
| `loss-serial` | the last identity-namespace serial of the cluster | `L2` |

Values are canonical JSON of format 1, at most 8 KiB; the attempt, the activation and `committed` name every ended authority and take up to 128 KiB, so `L7` sends at most the
policy (1 MiB) and 256 KiB. **Only the operator's role reads and writes the last four.** Both transactions also write
the controller's keys, so their certificate is of a user with both roles, as for `authority-register`. A node's certificates have no right there.

- **`BeginRollback` (`L2`)** compares the policy, the grant, the activation and the reservation with the revisions of the plan, and that all
  it creates is absent. It writes the hold, the loss, the reservation, `transitions/<transition>` (trigger 6, and as its controller no launch
  that ever runs, so no node takes a step for it), the configuration, the serial and the generations. It refuses a generation that etcd or the plan knows (`ErrGenerationUsed`), an
  epoch not above all of etcd, an active authority that the plan does not end, and another registry revision than the policy's. It also refuses more than 1,599 predecessors, as the lineage
  of `L7` has one entry more and at most 1,600 (a takeover's has 32; a build from before 2027-01-02 reads no more than that of either), and more than 48 ended generations or 32 superseded names, which keeps both transactions within etcd's 128 operations.
- **It takes a reservation** only of the attempt that made the active authority, of the rollback whose hold it supersedes, or of a takeover of this one volume that `Supersedes` names; any other is `ErrRediscover`.
  Of a named takeover it compares `transitions/<attempt>` and the reservation, and its history counts as known. If that takeover still runs, its `Activate` fails behind `L2` by the hold, the policy's revision and the reservation;
  if it activated first, `L2` is an `ErrConflict`.
- **Superseding.** `Supersedes` has to name the hold. The hold and the two records of each named rollback are compared as they are, also as absent. The earlier one then gets `ErrRollbackSuperseded` for ever, and its generation stays used.
- **`CommitRollback` (`L7`)** compares the policy, the records and the reservation at the revision of `L2`, and the grant and the activation as `L2` saw them. It
  writes the grant, the activation (`Manifest` is the plan hash, `Lineage` the new authority's), `committed`, and the policy with the new history and without the hold. The registry revision stays.
- **Uncertain answers.** Both look again, and the same call can be made again at any time: it finds its own records, `L7` also behind a later takeover.
  `ErrUnavailable` leaves the outcome open. `GetRollback` says `HELD`, `COMMITTED` or `SUPERSEDED`; `ErrNotFound` is an `L2` that was not made, or an etcd from before it.

**Under a hold** nobody else changes the volume, whatever revision he read:

| Call | |
|---|---|
| `Reserve`, `Activate`, `Allocate` | `ErrLossHold` for a member of the hold; it is an `ErrConflict` too, so a takeover has lost the race. Other closures go on |
| `PutPolicy` | `ErrLossHold` for every volume of the cluster, not only the members, and for an emergency too: the policy is one value, and `L7` needs it as it is. It never brings or takes a hold itself |
| `RegisterFirst` | `ErrOtherAuthority` by the reservation; `ErrLossHold` where it would take the stored policy |
| `RecordWithdrawal` | `ErrConflict`, as beside every reservation that the activation does not name |
| a build from before | refuses the policy as not canonical, so it reserves, activates and allocates nothing |

The only way on from a hold without its `L7` is another rollback that supersedes it. **At any time** `PutPolicy` refuses another recovery generation for a volume that the stored policy has
(`ErrOtherGeneration`): only `L7` changes it, so a policy file from before the rollback is not taken.

The [etcd gate](#withdrawals) of a daemon that serves ends by the reservation, as for a takeover. No key is ever deleted.

## Publication claims (qa5)

Status: implemented by task `qa5` in `internal/csirecord`
(`claim.go`, `etcd.go`), 2026-12-22, for etcd and memory. Only a daemon with `nfs_csi` uses it.
Decided under Paul's standing rule. [CSI](CSI.md#rwo-exclusivity-and-the-old-guest)
says when a claim may move; this section fixes the key and its bytes.

| Suffix | Meaning | Publisher | Daemon, Controller, Operator |
|---|---|---|---|
| `claims/<volume-uuid>` | Exclusive holder or shared readers | read/write | none |

**Publisher** is a separate etcd identity for the host publication API, with this
one range (`ClaimPermissions`). The three capabilities above and `Permissions`
are unchanged. RBAC cannot limit a host to its own claims, because the key is per
volume: every publisher identity is trusted to use this code.

The value is canonical JSON, format 1 by default, at most 64 KiB, exact re-encoding, with
hyphenated lowercase UUID strings. Fields in order:

| Field | Meaning |
|---|---|
| `Format`, `Cluster`, `Volume` | 1, and the identity of the key |
| `Highest` | Largest stage generation the claim ever named, or that was abandoned before the claim named it; never decreases |
| `Worker`, `Store` | The holder and the ID of its record file; empty and zero when free |
| `Stage`, `View`, `Boot` | The holder's current stage; zero and empty if it has none |
| `Unproven` | Ascending list of `Stage`, `View`, `Boot`: stages whose guest ended without proof, at most 128 |

Format 2 is reserved for [shared readers](CSI-views.md#read-only-views).
It uses the same fields with `Format` 2 and empty exclusive holder fields,
including an empty `Unproven` list. When occupied it appends `Readers` in
ascending stage order, up to eight entries. Each contains `Worker`, `Store`,
`Stage`, `View`, `Boot`, `Unproven` (boolean), in order. Workers and stores
are each unique. Stage numbers are positive and at most `Highest`.

- **Compare-and-set.** Every write compares the exact modification revision.
  Resolve a lost reply by reading the claim. Each worker changes only its own
  slot and may advance the common generation floor.
- **Free** means a stored value with no exclusive holder or reader entries.
  A slot held without proof of unmount still blocks admission.
- **No expiry.** There is no lease, timestamp or takeover call. An unreachable
  holder keeps its slot.
- **A missing key is not a free claim.** Staging refuses it. `ProvisionClaim`
  creates the free value once, as an [admin step](CSI-records.md#provisioning-a-claim-yb5)
  for each canary volume.
- **Never deleted.** Restoring an old etcd snapshot or recreating the namespace
  can bring back an old holder. That needs the controlled recovery procedure, as
  for every key here, with all publications stopped.
- **No serving authority.** A claim excludes other workers' RW stages. It says
  nothing about ownership, takeover or the right to serve.
- **Through the host API** (`ra5`, [CSI](CSI-host-api.md)). A worker's node
  service never reaches etcd. For a view in its allowlist it can read `Worker`,
  `Stage` and the number of `Unproven` entries of
  `/homelabfs/v1/clusters/<cluster-uuid>/claims/<volume-uuid>`, and change the key
  only by staging or unstaging at its own host. No operation provisions,
  moves or clears a claim.

## Reads, notifications and simulation

Reads use etcd's default linearizable range API; there is no serializable stale
read mode. `GetPolicy` returns both `Revision` (the exact key modification revision for CAS)
and `WatchRevision` (the linearizable response revision for watch resumption).
They differ when other coordination keys changed. `WatchPolicy` replays policy
changes strictly after **WatchRevision** and delivers complete validated
replacement candidates. This closes the snapshot/watch race. etcd watches are
notifications, not linearizable reads or proof of quorum/serving rights. The
watch uses require-leader and an independent linearizable policy health read at
each request-timeout interval. A failed probe cancels the library watch and emits
a terminal error even if the library is retrying connection establishment or
reconnection. With scheduler/consumer progress, detection takes one poll interval
plus at most one request deadline; it is not immediate or a clock-based serving
lease. Slow/abandoned consumers must cancel their streams.

Compaction, deletion, corrupt policy or a terminal connection failure ends the
stream with an error. Obtain a fresh linearizable snapshot and explicitly start
a new watch; no gap is silently skipped or policy installed automatically.
Consumers must cancel abandoned watches and independently close any serving
rights when their authority cannot be established. No watch opens such rights.

`Memory` uses the same client/validation/CAS code. Independent connections can be
partitioned; global quorum loss rejects reads and transactions before commit and
terminates existing watches. Recovery enables new requests, without restoring
old watches. `LoseNextCommitReply` instead commits the next successful transaction
and returns unavailable, modelling an unknown outcome. Explicit compaction tests
gap handling. The simulator retains histories until compacted; slow consumers
receive a terminal unavailable error instead of silently losing policy changes.
It does not model disk persistence, Raft elections or actual network timing.

## Validation scope and dependencies

Both backends run the same contract suite: policy creation/CAS, role denial,
monotonic epoch/term and unique configuration allocation, competing requests,
emergency restrictions, replay without a snapshot/watch gap, compaction, malformed
policy and cancellation. Simulation adds isolated partition, quorum-loss and
committed-lost-reply checks. Linux-only test code starts a disposable embedded
etcd with real TLS and enabled RBAC, exercises the contract, and directly checks
server-side write denial, cross-cluster/sibling denial, invalid trust and expired
client credentials. A bounded real-server-stop regression checks that watch
reconnection cannot hide unavailability indefinitely. Embedded etcd is a **test-only import**, not a production
server or an upstream FreeBSD support claim. Production `coord` builds separately
for Linux and FreeBSD. These are local tests, not native lab, VM, fence, canary or
deployment evidence.

The bounded `ox3` [coordination model](../../spec/tla/README.md#coordination-allocation-model)
checks allocation/policy CAS, immutable reservations, supersession, uncertain
outcomes, controller restart and the offline restore boundary. Its monotonicity
and uniqueness checks apply within an uninterrupted etcd namespace lineage;
a snapshot restore can roll back that coordination history. The modeled
operator stops controllers and abandons pending requests before restore. Durable
storage promises and existing cache rights survive independently, so a reused
or reduced etcd revision/epoch grants no authority over them. This is a bounded
contract model, not an implemented restoration or takeover workflow.

The module pins etcd client/API/server packages to **v3.6.16**. The module proxy
reports Go 1.26.0 compatibility, matching this project. The current patch was
verified against the [official 3.6 changelog](https://github.com/etcd-io/etcd/blob/main/CHANGELOG/CHANGELOG-3.6.md).
Design references are the [etcd API guarantees](https://etcd.io/docs/v3.6/learning/api_guarantees/),
[transactions and watches](https://etcd.io/docs/v3.6/learning/api/),
[TLS security](https://etcd.io/docs/v3.6/op-guide/security/) and
[RBAC documentation](https://etcd.io/docs/v3.6/op-guide/authentication/rbac/).
