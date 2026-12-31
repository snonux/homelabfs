# Ownership, fencing and takeover, part 9 of 10: v1 appendix: authority, serving and native fence policy

> **What:** part 9 of 10 of [Ownership, fencing and takeover](../Takeover.md),
> lines 3572-4001 of the old single file, moved with rebased links
> (task v55) and corrected since; by `ad5` T2 on 2026-12-24: the verifier
> joins guest launch and daemon launch, and after a recovery launch
> the broker's recorded stop is asked for; both rules are in part 8.
> **When:** for the fixed-owner v1 appendix: authority scope,
> explicit serving authority and the native-vm-stop-v1 fence policy (SN18,
> SN19, the SSH executor and enrolment of s15, and the remaining slices
> of 8b5; its store is in [Fence broker store](../Fence-store.md)). **Sections:** Appendix: scoped fixed-owner v1 design and evidence;
> Authority and transition scope; Explicit serving authority; no clock lease
> assumption; Approved isolated fence policy: native-vm-stop-v1. This summary
> is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Appendix: scoped fixed-owner v1 design and evidence

The remainder records the `eq3`/`gq3`/transaction-composition design in its original fixed-owner
representation. Its normal role, majority and one-stream clauses are historical scope, not exceptions to the
all-origin contract above. The narrow native fence policy is retained as an applicable policy constraint; its
controller remains unimplemented, and its broker exists only in parts
([status](#ssh-executor-and-enrolment-s15)). Record names and v1 model results below must not be advertised as
all-origin report/selection implementations or proofs. Exception: the controller rules that
[RC02](05-rc04-generations-rc02-entry.md#which-v1-controller-rules-stay-normative) lists as normative.

Status: design contract for `eq3`, 2026-10-28. Paul approved the narrow graceful native VM-only
`native-vm-stop-v1` fence policy below. Policy approval does not authorize installation, a VM lifecycle window
or a disruptive test run. The controller is unimplemented. The fence broker's machine, codecs, SSH executor
and file store exist as code that nothing runs; no attestation was ever made on a host. The bounded `gq3`
model below complements `fq3` normal commitment; wider unmodeled protocol obligations and `lv3`
implementation/validation remain gates. This document establishes no working automatic failover or production
fence authority. Scope is disposable lab/canary volumes with synthetic data.

The [bounded takeover model](../../../spec/tla/README.md#bounded-ownership-transfer-model)
now checks ordinary single-volume transfer, positive native fencing, durable
promises, recovery and conditional progress. Its documented bounds and omitted
multi-volume, competing-allocation, term-conflict and physical-fence obligations
remain explicit; passing it does not complete every obligation below.

The separate [takeover/transaction composition model](../../../spec/tla/README.md#bounded-takeover-during-transaction-recovery)
adds one already discovered two-volume closure, immutable transaction evidence,
two competing proposals from one predecessor, and successor recovery/activation
in the same graph. Its fixed closure, one-transfer and fault-input bounds do not
discharge transitive discovery, later reallocation or controller implementation.

[Replication protocol](../Replication-protocol.md) defines normal acceptance and
commitment; [Transactions](../Transactions.md) defines immutable request anchors,
affinity and closure visibility; [Journal format](../Journal-format.md) defines
the PROMISE, TAIL_REPORT, RECOVERY_SELECT, FENCE and CONFIGURATION records used
here. [Recovery](../../Recovery.md) supplies the seven-step operating contract.
These contracts compose: a quorum, an etcd grant or a FENCE record alone cannot
establish serving readiness.

## Authority and transition scope

The unit of recovery is a complete dependency closure. A single independent
volume is a closure of one. Discover the transitive union of AFFINITY manifests,
partial joins and predecessor manifests, outstanding transactions, immutable
session/request anchors, bound coordinators, foreign object homes, live handles,
checkpoint dependencies and recovery pins. An empty namespace or a completed
transaction does not remove a home or anchor dependency. Initial affinity only
grows; there is no implicit closure split or unilateral partner/owner change.
Gate every discovered member before any member may resume. Missing discovery
evidence is uncertainty, not proof that a volume is independent.

Use the exact journal Authority vector: volume UUID, recovery-generation UUID,
configuration UUID, ownership epoch, owner/partner UUIDs and incarnations,
admitted replica membership and coordinator term. Normally membership has three
nodes; the two ready nodes may operate while the third is offline, retaining its
obligation. It does not become an unnamed two-member group. The entire closure
has common membership, owner and synchronous partner, with distinct per-volume
epochs/configurations/histories. Independent closures need not share a controller
gate or replication ordering.

An epoch and coordinator term are monotonically increasing u64 values within
their authorized generation/lineage; neither wraps. A new transition allocates
fresh configuration and recovery-attempt UUIDs and epochs/terms greater than
every validated promise in that lineage. A higher number from a peer is never
self-authorizing. A normal transfer preserves the recovery generation and links
the predecessor configurations and selected old histories. Intentional loss,
rollback or coordination disaster recovery uses an explicitly authorized new
generation; UUIDs are not numerically ordered. Do not compare bare sequence
numbers across streams or discard immutable creator incarnations when copying
historical bytes.

### Allocation is separate from activation

Use etcd only for infrequent, serialized ownership/configuration allocation,
current attempt registration and activation authorization. One compare-and-swap
transition reserves the affected closure and its predecessor vector. Concurrent
closure joins or proposals with overlapping member sets must serialize using
their registered predecessor manifests; retry from discovery if the set grows.
No controller may acquire a subset and activate it while another reserves the
rest. The exact etcd key codec is the
[closure reservation](../Coordination.md#closure-reservation-rc02-addendum) (RC02);
it supports this atomic predecessor check and durable attempt identity.

An etcd grant authorizes **starting takeover**, never file I/O. Replica promises,
history selection, positive old-path fencing, durable recovery and verified
activation provide the additional authority. Persist the allocation evidence as
the authorization Artifact referenced by PROMISE/CONFIGURATION. Replicas verify
the allocation, admitted identities, predecessor and closure vector themselves;
an unauthenticated higher epoch is rejected. An etcd lease expiring or a key
disappearing does not erase the attempt, promises, decisions or old cached rights.
Successor attempts must reconcile the prior attempt before proceeding.

Controller/daemon incarnation changes invalidate live sessions and fresh receipts.
They do not erase earlier accepted values or certify a lost memory tail absent.
Rebinding an owner or partner incarnation requires reconciliation and an installed
authorized configuration, never just reconnecting a socket. No per-operation
etcd call is added: admission/acceptance/completion use locally installed authority
and promises as the normal protocol requires.

If fencing stops a prospective replica itself (for example retaining the owner
while replacing its failed partner), launch it recovery-only before finalizing
the successor vector. If its new incarnation differs from an already allocated
or promised vector, preserve that abandoned vector and resume ACQUIRING with
fresh authorization/configuration and higher epochs/terms for the actual new
incarnations. Reconcile and repeat the promise barrier; never edit an allocated
Authority in place or let a handshake rewrite it. Existing old-launch revocation
remains valid, but the broker must reattest coverage against the actual successor
vector and continued old-launch inhibition. A recovery-only launch creates no
serving generation to revoke and cannot start old clients. This can repeat
safely after a further restart without inventing a fresh receipt from an old one.

## Explicit serving authority; no clock lease assumption

The initial approved policy uses positive explicit fencing. There is **no
clock-based expiry that permits a successor to serve**. Failure detectors,
etcd TTLs, PING/PONG, client deadlines and VM pause duration are hints to begin
recovery, not cache revocation evidence. Safety does not assume bounded clock
skew, bounded daemon pauses or timely cooperative shutdown. Timestamps in fence
records are diagnostic; a delayed completion cannot become valid merely by age.

A serving generation names the exact installed closure authority, owner
incarnation, visibility generation and complete admitted view/cache domain set.
Only that owner serves workload reads and writes. Before transfer, establish a
durable revocation/inhibition record for every old serving generation, and obtain
positive proof that all its access paths stopped. Pending reads, open descriptors,
kernel caches, mapped pages and dirty mappings belong to the fence domain;
blocking new FUSE RPCs alone cannot close it. New workload publication also
requires the ordinary platform cache freshness/VIEW_BARRIER contract. Takeover
fencing is not a replacement for normal-operation alias coherence.

On loss or uncertainty of coordination authority, the daemon immediately gates
new admissions and completions once detected ([the first failed read](08-rc01-close-and-notes.md#t2-detection)), preserves accepted work, and
requests the external fence. Stop voluntary serving rather than continue through
an etcd outage. A paused daemon or an isolated cache may bypass that local gate;
the broker must revoke that execution domain before conflicting publication.
No claim is made that cached access ends at etcd TTL expiry. If a profile requires
a hard cached-read shutdown deadline during total management loss, this policy
does not satisfy it and the profile stays unsupported. No successor activates
while such access is unconfirmed. Reestablishing etcd quorum does not itself
reopen a previously gated volume: reconcile authority, tails and fence state.

The normal protocol still checks authority at admission and completion. Old
requests accepted before a promise remain recovery obligations; requests arriving
after the promise are rejected. An old owner can neither complete a new protected
write through a promised quorum nor regain its stopped cache domain on resume.
The new owner does not publish changes until every old path is fenced. This
separates storage acceptance exclusion from cache/read execution exclusion.

## Approved isolated fence policy: native-vm-stop-v1

**Approved policy:** permit the future broker to perform a bounded graceful
stop of the specifically enrolled disposable native FreeBSD VM containing the
old serving domain, and inhibit its restart. No automatic force-kill, VM reset,
physical-host shutdown, power-plug operation or production guest action is
included. If a paused/hung guest does not stop, takeover remains unavailable.
This trades recovery availability for a narrow, reviewable disruption boundary.

This policy is limited to the [native lab](../../Lab-operations.md). Native FUSE
and all test clients run inside the same FreeBSD guest, so stopping that whole
guest removes its running client/kernel caches without claiming a cache API can
invalidate a paused mapping. f3's host FUSE/Rocky/9p probe is a different path and
is excluded. The policy does not protect an external client that retains its own
cached view; enrolling such a client requires an additional positively fenced
domain before that profile can serve.

| Property | Required policy |
|---|---|
| Allowed targets | Only enrolled `hfs-test0`, `hfs-test1`, `hfs-test2` in f3's `hfslab` datastore, rooted at `zroot/bhyve/homelabfs-lab`. Names/addresses from the historical inventory are discovery hints, never sufficient authorization. The run manifest enumerates the exact eligible subset. |
| Exact identity | Pin physical management-host identity/SSH host key and host boot identity, VM UUID, vm-bhyve datastore, canonical root-owned config path/hash, dataset GUIDs and disk identities, guest node/cluster UUIDs, current VM launch identity and each old daemon incarnation/serving-generation/view set. A process identity includes its start identity, not a reusable PID. Guest IP/MAC or a matching display name alone is insufficient. Missing UUID/GUID/launch bindings block enrollment; they are not invented from the historical TSV. |
| Management path | An external approved runner reaches a restricted broker on f3 through the existing host management network/SSH, outside the private `hfslab` guest bridge. It must work with target guest networking, guest SSH, guest daemon and test etcd unavailable. No guest-to-host management relay or dependency on a HomelabFS mount is allowed. A physical f3 failure also loses this broker: it blocks promotion rather than implies power-off. This is independent of the guest fault domain, not independent physical-host power control. |
| Credentials | A distinct run-scoped management SSH principal/key can call only the broker's fixed protocol via a forced command, with no shell, forwarding, arbitrary command, path or VM selection. Broker privilege is limited by its root-owned exact allowlist. Replication/etcd/guest credentials and Paul's general administrator key do not confer this authority. The private runner key and broker attestation key stay outside guests and HomelabFS; replicas receive only the approved verifier/public identity. Installation and credential issuance need a separate approved plan. |
| Request | Bind run/approved-plan digest, policy version and enrolled-target digest, recovery UUID, predecessor/successor authority vectors, old launch/incarnation/serving generations/views, unique request nonce and controller authorization. The broker verifies every field before taking a durable action. Conflicting target/attempt requests fail; identical requests query/resume one durable operation. |
| Restart inhibition | Before signaling stop, sync a revocation tombstone and target launch inhibition on host-local storage outside VM disks, plus an external evidence copy. The broker/launcher must prevent stale launches, resumes, restores and autostarts, including after host reboot or broker restart, until an explicit recovery-only launch is authorized. All launch paths for the enrolled targets must enforce this guard; a convention to avoid `vm start` is insufficient. **One exception, by decision (mb5):** root on f3 who types a `bhyve` command, makes a permit file or edits a guest's configuration can still start it; only the runbook forbids that, so a proof holds only as far as nobody does it ([what is not closed](../Fence-store.md#closing-the-open-paths)). If that cannot be installed/proven without changing unrelated automation, the policy is unavailable. |
| Stop action | Send the existing graceful ACPI VM stop only to the verified launch identity. Serialize with launch/configuration changes. Wait at most 120 seconds; each management RPC is bounded to 10 seconds, with at most three transport attempts inside the same overall action window. Timeout is failure, never implicit escalation. A paused VM may fail this action. Existing lifecycle helpers do not yet implement the guard, identity proof or broker. |
| Positive completion | Under the same launcher/inhibition lock, the broker's launch supervisor must observe completion of the exact enrolled bhyve process (a verified process exit event/reaped supervised launch), then verify no vCPU/execution context for that VM remains and no replacement launch exists. The durable guard must prohibit restart. Enrollment cannot infer a past process exit merely because it is missing from a later process list; lost supervisor continuity needs fresh authoritative exclusion proof. A `vm stop` return code, guest silence, failed ping, closed SSH, lack of heartbeats or `vm list` text alone is insufficient. Inability to obtain authoritative host execution-state evidence leaves UNKNOWN. |
| Attestation | Broker signs a versioned canonical artifact with its dedicated Ed25519 attestation key. The artifact contains request/plan/target digests, authority/view/serving-generation coverage, observed launch exit/no-domain facts, durable inhibition identity/revision, host/broker boot identity, monotonic action ordinal, request nonce and diagnostic times. The verifier/public key is pinned to this policy and run. Store exact signed bytes as the FENCE attestation Artifact; signature verification, current guard continuity and coverage are required before recording it as satisfied. Wrong identity, stale/replayed proof, unknown verifier or incomplete coverage blocks promotion. |
| Failure and timeout | Preserve evidence/tails and the inhibition even when stop fails or the reply is lost. Retry/query the same operation; never unlock on timeout, declare death from silence, fall back to host power or activate the new owner. If a host reboot breaks observation continuity, recheck the persisted guard and current execution state before renewing proof. Missing guard state is a manual incident. |
| Rejoin | Stop proof revokes an old launch permanently. A separately authorized, fresh launch may boot RECOVERING with a new incarnation and current authority, no old workload startup/publication. It is not a resumption of the old VM memory image. Catch up behind gates before any eligible replica role; former ownership never causes automatic failback. An old live-memory snapshot/restore remains barred. |
| Collateral impact | Stopping a VM interrupts **every** synthetic workload, mount and daemon in it, and its storage/etcd replica roles for other volumes. The approved plan must enumerate them and the quorum consequences. Include any dependent closure or refuse the action; do not label this per-volume cache revocation. Preserve unrelated accepted tails before voluntary shutdown where accessible; do not stop a target that holds the only surviving required volatile history unless it has been safely persisted/transferred. f3, its storage, Rocky, `freebsd`, production consumers and production power/NFS/CARP/monitor automation are outside the action set. |

The mechanism registry entry is named `native-vm-stop-v1`. `lv3` must assign and
pin its nonzero mechanism UUID, exact artifact codec/verifier version and
allowlist digest before any enrollment; arbitrary strings or an unknown UUID
must fail closed. The journal FENCE schema already carries this binding through
`mechanism` and `attestation`; no journal byte-format change is implied here.
The completed-at field never replaces current proof of restart inhibition.
The UUID, codec and verifier versions and the allowlist format are pinned in
[Pinned fence artefact formats](#pinned-fence-artefact-formats-sn18).

Enrollment preflight must inspect actual state, not trust
[f3-manifest.tsv](../../lab/f3-manifest.tsv), whose preparation status is historical.
It must discover the exact identities above, establish host-key pins separately
from guest pins in [f3-known_hosts](../../lab/f3-known_hosts), verify that every
client/cache domain is enclosed and every launch route guarded, and demonstrate
management access under the approved guest partition. No such infrastructure
inspection or demonstration was performed for this specification.

The three native guests consume 6 GiB together; their lifecycle remains separate
from the approximately 12 GiB Rocky guest on the approximately 16 GiB f3 host.
They must never run together. Existing clean-stop lifecycle rules still apply.
Lab replication receivers on f2 are not fence targets or bootable replacements;
read [Lab replication](../../Lab-replication.md) before any separately authorized
recovery. A replicated old guard/VM snapshot cannot restore authority.

### Pinned fence artefact formats (SN18)

Decided 2026-12-13 under the owner's delegation; the owner may override. This
pins the `lv3` prerequisites above. It grants no installation, credential,
enrollment or VM action. `internal/fencebroker/codec` implements the codecs and
the verifier; the broker machine is SN19 and the executor
[s15](#ssh-executor-and-enrolment-s15).

**Mechanism.** `native-vm-stop-v1` has mechanism UUID
`31562d83-ba9a-477d-9c71-404bc8fa4b76`. The journal FENCE `mechanism` field
must carry exactly this UUID; any other UUID, including zero, fails closed. The
policy digest bound by requests, Plan `policy_sha256` and LaunchEvidence
`policy_sha256` is SHA-256 of the exact bytes
`blob("native-vm-stop-v1") || mechanism:uuid || total_ms:u32 (=120000) ||
rpc_ms:u32 (=10000) || attempts:u8 (=3)`, so a changed bound is a changed
policy. Byte conventions (big endian, `blob`, `array<T>`, strict set order,
exact consumption, nonzero required UUIDs) are those of
[Journal format](../Journal-format.md#byte-conventions-and-limits); CRC32C is its
Castagnoli function.

**Envelope.** Every fence artefact uses one envelope:

```text
FenceArtifact = magic:bytes[8] (=ASCII HFSFNC1 then NUL) || major:u16 ||
                minor:u16 || kind:u8 || form:u8 || reserved:u16 (=0) ||
                mechanism:uuid || payload_length:u32 || payload || crc32c:u32
```

The CRC covers the 36-byte prefix and the payload. Total length is at most
1,048,576 bytes. The accepted `(kind, major, minor, form)` tuples are exactly:
request `(1,1,0,1)` and `(1,2,0,2)`, attestation body `(2,1,0,1)` and
`(2,2,0,2)`, allowlist `(3,1,0,0)`, [recorded stop](../Fence-store.md#recorded-stop)
`(4,1,0,0)`. Any other tuple, magic, reserved value or
mechanism fails closed. Form 1 is the flat normal authority form
(LaunchEvidence coverage_form=1, request 1.0, verifier_version=1); form 2 is the
emergency form of [Emergency format](../Emergency-format.md) (coverage_form=2,
request 2.0, verifier_version=2). The verifier version equals the major version.

**Request.** The payload is
`run:uuid || policy_sha256:bytes[32] || allowlist_sha256:bytes[32] ||
recovery:uuid || target:Target || binding:<form> ||
serving_generations:array<uuid> || views:array<uuid> || nonce:bytes[32] ||
authorization:Artifact`, with `Target = vm:uuid || launch:NodeLaunch`.

- Form 1 binding: `plan_sha256:bytes[32] || predecessors:array<Authority> ||
  successors:array<Authority>`. Both vectors hold 1..64 entries sorted uniquely
  by volume and name the same volume set.
- Form 2 binding: `plan:ObjectRef (kind 2) ||
  fence_predecessors:array<PredecessorAuthority> ||
  successor_refs:array<ProspectiveRef> || descriptors:array<blob>`. Each list
  holds 1..64 entries; `descriptors` is positional, one per successor ref, and
  `SHA-256(descriptors[i])` must equal `successor_refs[i].descriptor_sha256`.
  A descriptor's first byte is its SuccessorDescriptor tag; tag 1 must decode as
  exactly one Authority, tag 2 is at most 65,536 bytes and is compared byte for
  byte with the descriptor resolved from the Plan by the emergency codec.
  In a form-2 request `run` is the Plan's `run` and `recovery` is the Plan's
  `transition`, the emergency's per-attempt identifier, as the attempt UUID is
  in form 1 (delegated default of task e65, 2026-12-19, accepted in review;
  the owner may override).

`Authority`, `Artifact` and `NodeLaunch` are the Journal format and Emergency
format schemas; `ObjectRef`, `PredecessorAuthority` and `ProspectiveRef` are
the Emergency format schemas. Serving generations hold 1..4096 and views
0..4096 entries, each sorted and nonzero. The nonce is not all zero. The
authorization Artifact has kind 6.

**Attestation.** The body payload is
`request:blob || observation:Observation || guard:GuardBinding ||
host_boot:uuid || broker_boot:uuid || ordinal:u64 || requested:Time ||
stopped:Time || observed:Time` with
`Observation = exit:u8 (=1 supervised launch reaped) || no_domain:u8 (=1) ||
no_replacement:u8 (=1)` and
`GuardBinding = guard:uuid || revision:u64 || guard_sha256:bytes[32]`.
The embedded request is the exact request artefact. Its version and form equal
the body's, so a form-2 request cannot appear in a form-1 attestation. Revision
and ordinal are at least 1. The broker never signs a body without positive
completion: anything short of it is UNKNOWN and produces no attestation. Times
are diagnostic only.

The signed artefact is
`SignedAttestation = body:FenceArtifact (kind 2) || key_id:bytes[32] ||
signature:bytes[64]`. The key id is SHA-256 of the 32-byte Ed25519 public key.
The signature is Ed25519 over the ASCII bytes
`HFS native-vm-stop-v1 attestation` followed by NUL, then the exact body bytes.
The FENCE record's attestation Artifact (kind 5) hashes the complete signed bytes.

**Allowlist.** The allowlist is the root-owned broker file `allowlist.bin`, a
kind-3 artefact with payload
`host_key_sha256:bytes[32] || datastore:blob (="hfslab") ||
root:blob (="zroot/bhyve/homelabfs-lab") || attestation_key:bytes[32] ||
targets:array<EnrolledTarget>`, where
`EnrolledTarget = name:blob || vm:uuid || node:uuid || cluster:uuid ||
config_path:blob || config_sha256:bytes[32] || datasets:array<u64> ||
disks:array<bytes[32]>`. It holds 1..3 targets sorted uniquely by name, and each
name is `hfs-test0`, `hfs-test1` or `hfs-test2`. VM and node UUIDs are unique,
every target has the same cluster, and the config path is absolute, at most 1,024
bytes, without NUL or empty, `.` or `..` components. Datasets hold 1..64 nonzero
sorted GUIDs and disks hold 1..16 sorted identity hashes. The allowlist digest is
SHA-256 of the exact file bytes; it pins the attestation public key with the
targets.

**Verifier.** The form-1 or form-2 verifier is pinned to one run, recovery,
plan, form and allowlist digest. It checks, in this order: the stored bytes hash
to the FENCE attestation reference; the envelope (mechanism UUID, version, form,
CRC); the key id against the allowlist key; the Ed25519 signature; the payload;
the embedded request's run, recovery, plan, policy and allowlist digests; that
the target VM and node are enrolled; that the domain's daemon launch is [joined](08-rc01-close-and-notes.md#t2-launch-join)
to exactly the attested guest launch (the code compares the incarnations instead) and the signed views enclose every claimed view; and current guard
continuity through the broker's guard state. Any failure refuses the
attestation, and with it the close.

**Broker durable store.** The store lives on f3 host-local storage outside VM
disks, HomelabFS mounts and the guest bridge, under `/var/db/homelabfs-fence`,
root-owned with mode 0700:

| Path | Content |
|---|---|
| `allowlist.bin` | the allowlist, read-only, digest pinned by the plan |
| `key/attest.ed25519` | attestation private key, mode 0400; never copied to guests or replicas |
| `ops/<request sha256 hex>/request.bin` | exact accepted request; an identical request resumes, a different request for the same target with an open operation is refused |
| `ops/<request sha256 hex>/state` | operation step and attempt count |
| `guard/<vm hex>` | restart-inhibition tombstone (VM UUID as 32 lowercase hex digits); its SHA-256 and revision are the attested GuardBinding |
| `attest/<sha256 hex>.bin` | exact signed attestations |
| `ordinal` | monotonic action ordinal |

Every write goes to a temporary file, which is fsynced and renamed, and then
the directory is fsynced. The tombstone is durable before any stop is signalled.
A missing guard file is a manual incident, never a fresh start. SN19 defines the
state and tombstone record bytes.

### Broker state machine (SN19)

Decided 2026-12-13 under the owner's delegation; the owner may override.
`internal/fencebroker` implements this machine over an `Executor` interface
(graceful stop, supervisor observation) and a `Store` interface. The SSH
executor and enrolment preflight are [s15](#ssh-executor-and-enrolment-s15);
the file store is [8b5](#file-store-8b5). It grants no lab action.

**Admission.** Before any durable action the broker refuses: any profile other
than native direct-FUSE (shared canary, Rocky/9p probe and guest-plus-host are
refused at construction); a policy digest other than `PolicyDigest`; an
allowlist digest other than its `allowlist.bin`; a VM that is not enrolled or a
node that is not the VM's; a run, recovery, form or plan digest that is not one
configured approved plan; a VM outside that plan's eligible subset; collateral
that is not enumerated (every role the injected inventory reports on the VM,
every predecessor volume and every covered view must be in the plan's list for
that VM, and an inventory error refuses); a refused controller authorization; a
nonce used by another stored request; any request for a VM with an open
operation; and a new request for a launch a COMPLETED operation revoked. A
refusal writes only an audit record, and none when the same request about a launch that is over by a
later start comes again. A request without a state record counts as
open. An identical request (same bytes) resumes its operation.

**Looks and ends.** Collateral and authorization are asked again before the tombstone,
before each signal and before the proof is signed. When a refusal ends an operation, and who
ends one that nobody asks for any more:
[Looks and ends](../Fence-store.md#looks-and-ends).

**Steps.** ACCEPTED (request stored; the state record carries the start time),
GUARDED (tombstone durable), STOPPING (attempt counted and stored before each
stop is sent), OBSERVED (positive completion seen; ordinal allocated and stored
first), COMPLETED (signed attestation stored) and UNKNOWN. Every step is
written before its effect is relied on, so a restart resumes the same operation.
The 120 s total runs from the stored start time and a restart never renews it.
Each RPC whose reply arrives after `min(now + 10 s, total deadline)` on the
broker clock is a lost reply. At most three stops are sent; after a restart the
broker observes first and signals again only while attempts remain. Only an
observation of the exact launch, on the pinned host boot, with supervisor
continuity, process reaped, no domain and no replacement is positive; anything
else ends UNKNOWN at the deadline with no attestation and any tombstone kept.
An UNKNOWN operation is terminal: resubmitting it answers UNKNOWN, and a fresh
request (new nonce) for the same launch starts a new bounded action under the
same tombstone. That new request needs a new controller authorization and counts
as a new action with its own 120 s window and three attempts; the policy's "at
most three transport attempts inside the same overall action window" therefore
bounds one request, not the target. The owner may instead require UNKNOWN to
block the launch until manual review. Ed25519 is deterministic, so re-signing at OBSERVED after a
restart produces the same bytes. An operation has at most one attestation, unless
the store was put back behind it ([limit](../Fence-store.md#external-tombstone-copy)):
nobody may use the ordinal for order or against replay.
An ordinal allocated at OBSERVED whose state write was lost to a crash is
skipped on resume, so ordinals are strictly increasing but may have gaps.
Executor calls must return by their deadline: the broker discards late replies
but cannot interrupt a call while it holds the inhibition lock.

**Record frame.** Every broker record is
`magic:bytes[8] || version:u16 (=1) || payload_length:u32 || payload ||
crc32c:u32`, CRC over all bytes before it, at most 1 MiB, with the byte
conventions above. Magics are ASCII then NUL: `HFSFOP1` state, `HFSFGD1`
tombstone, `HFSFAU1` audit, `HFSFOR1` ordinal.

- State (`ops/<hex>/state`): `request_sha256:bytes[32] || step:u8 (1..6) ||
  attempts:u8 (0..3) || started:Time || guard_revision:u64 || ordinal:u64 ||
  host_boot:uuid || broker_boot:uuid || stopped:Time || observed:Time ||
  attestation_sha256:bytes[32] || reason:blob (<=256)`. Steps 1..6 are
  ACCEPTED, GUARDED, STOPPING, OBSERVED, COMPLETED, UNKNOWN. Fields not yet
  reached are zero; the attestation hash is nonzero only at COMPLETED and the
  reason only at UNKNOWN, where revision 0 (no attempt) means: no launch revoked.
- Tombstone (`guard/<vm hex>`): `guard:uuid || vm:uuid || revision:u64 (>=1) ||
  revoked:array<Revocation> (1..1024) || recovery_present:u8 (0|1) ||
  [launch:NodeLaunch || authorization:Artifact (kind 6)]` with
  `Revocation = launch:NodeLaunch || request_sha256:bytes[32]`. The guard UUID
  is the first 16 bytes of SHA-256 of `HFS native-vm-stop-v1 guard` then NUL
  then the VM UUID. No two revocations share an incarnation or launch UUID, and
  the recovery launch reuses neither. The attested `GuardBinding` is the guard
  UUID, revision and SHA-256 of these exact bytes.
- Audit (`audit/<sequence, 20 decimal digits>.bin`, append-only):
  `sequence:u64 (>=1) || event:u8 (1..10) || request_sha256:bytes[32] ||
  vm:uuid || attempts:u8 || time:Time || detail:blob (<=256)`. Events are
  accepted, refused, guarded, stop signalled, stop failed, completed, unknown,
  incident, recovery launch and proof given up. The detail of each stop signalled names the
  [documents that allowed it](../Fence-store.md#collateral-inventory).
- Ordinal (`ordinal`): `ordinal:u64 (>=1)`.

**Rejoin inhibition.** Every launch path calls the launcher guard under the broker lock. A VM with a tombstone
may start only its recorded recovery launch. A recovery launch is authorized separately, only with no open
operation and only for a fresh incarnation and launch UUID; while the last revoked launch has no COMPLETED
stop, only after a named person [gave its proof up](../Fence-store.md#looks-and-ends). It increments the revision, so an attestation
bound to the earlier revision is not accepted for the first time any more; the run records its close before
any rejoin. For a recorded one the broker is asked for a recorded stop ([guard
continuity](08-rc01-close-and-notes.md#t2-guard-continuity)); no code asks yet. A missing or corrupt tombstone
for a VM with a guarded operation is a manual incident: admission and the guard step refuse with an incident
audit record instead of writing a fresh tombstone. The policy's external evidence copy of the tombstone is
specified in [Fence broker store](../Fence-store.md#external-tombstone-copy).

### SSH executor and enrolment (s15)

Decided 2026-12-22 under the owner's delegation; the owner may override. `internal/fencebroker/sshexec`
implements the `Executor`, the enrolment preflight and the isolated exercise (`cmd/hfs-fence`,
[runbook](../../lab/Fence-exercise.md)). It has been tested against fakes only, the daemon does not import it,
and it grants no lab action.

**Path.** The client sends one line to a root-owned helper on f3 behind an SSH forced command, with f3's
pinned host key and no ssh configuration, agent, forwarding or multiplexing. The helper knows `inspect`,
`arm`, `stop` and `observe`, only for `hfs-test0..2` in datastore `hfslab`. It cannot start, reset or power
off a VM. A reply counts only if ssh exits 0 in time and the reply carries this call's token, the pinned
helper digest and the closing line. Everything else is no answer, which is never evidence about the VM.

**Local call (mb5, 2026-12-24; code and fakes only, no command uses it).** The broker
process on f3 calls the same helper there without ssh: `NewLocal`, for root only. The
command line is again the one argument, so the helper checks it, takes its `lock` and
refuses as over SSH; client, reply format and pinned digest are the same. Decided:

- The digest of the installed file is compared **before** the call as well: another
  file is never run. The host key check of ssh becomes a comparison of f3's own
  `/etc/ssh/ssh_host_ed25519_key.pub` with the enrolled key. This finds a mix-up of
  hosts, no attacker: a copy of the file or the disk passes. The boot id must still match.
- At the deadline the caller goes on without an answer, but the helper is **not
  killed**. Killing `lockf` would free the lock while its `arm` or `stop` goes on. A
  lost ssh session does not end the helper either. A signal to the broker's terminal
  does not reach it.
- As sshd does, the call passes on **no descriptor** above 2 that the broker got from
  its parent: the supervisor would keep it, and a lock on it, as long as the guest runs.
  If they cannot be marked close-on-exec, nothing is called.
- The broker's own command line must not name a guest: the helper counts it, and no
  exit is proven then.
- Preflight and exercise stay on SSH, from another host: only that shows the pinned key.

**Launch identity.** Name, VM UUID, config digest, host boot (`kern.boot_id`,
never a clock), bhyve pid and process start, the run's launch UUID and the
enrolled launch guard. The helper checks all of them against the live host,
under `lockf`, before each `vm stop`. `/zroot`, `/zroot/bhyve`, the datastore
and the guest's directory must be real directories owned by root, like the
configuration file: their owner could replace what is below. Each counted attempt runs at most one
`vm stop`; vm-bhyve 1.7.5 sends SIGTERM twice within it, one second apart.

Limits of that check, until a launch guard exists:

- `vm stop` looks the process up again by name. A guest that restarts between
  the check and the signal can get the signal in its new launch. The target is
  still only that lab guest, and the new launch is never reported as stopped.
- `lockf` serialises the helper's own calls only, not `vm` commands of others.
- `vm stop` succeeds even when it finds no process, so an accepted stop does
  not show that a signal was sent. Only the observation counts.

**Supervision.** `arm` starts a detached `pwait -v` on the enrolled bhyve
process while it runs and checks the identity again once the waiter sleeps in
`kqread`. Only that waiter's exit event is an exit. A process that is merely
missing, a lost supervisor or a rebooted host stays unproven for good, and an
exit status other than 1 (guest power-off) is refused: 0 is a reboot, which
vm-bhyve restarts. No domain means no process and no `/dev/vmm` context of
that name; no replacement means no process and `Stopped` in `vm list`. Any
process that has the name as a whole word counts, whatever its title looks like
(`bhyve: NAME (bhyve)`, `N: NAME (N)`), except the helper's own. A failing
`ps`, `vm list` or `ls` is no answer.

**Rocky.** Enrolment, `arm` and `stop` refuse while a process, a vmm context
or `vm list` shows `rocky` as anything but stopped, and while any `hfs-zq3-*`
process or context exists: a direct launch holds Rocky's disk although
`vm list` says `Stopped`.

**Enrolment.** The preflight is read-only. It refuses unless each guest runs
with 2G in `hfslab` without autostart, Rocky is stopped, every identity is
present, and the operator supplied node, cluster, incarnation and launch UUIDs
and stated that all clients run inside the guests. A disk identity is SHA-256
of `HFS native-vm-stop-v1 disk`, NUL, the guest dataset GUID in decimal, NUL,
the file name, NUL and the inode number in decimal. The preflight can write
the matching `allowlist.bin`. The policy also asks the preflight to
demonstrate management access while the guests are partitioned. It does not do
that yet; the path uses only f3's own SSH, but this stays open.

**Launch guard, off.** It [exists](../Fence-store.md#launch-guard), but no
launch path uses it and some cannot yet. The helper therefore reports `launch_guard=none` and the
`Executor` refuses such an enrolment. An enrolment that claims a guard is
refused by the host on every call, unless the guard is the host's own. So by the restart-inhibition row above
the policy stays unavailable. The exercise may run without the guard; its
result always says `fence_proof: false`. What remains open is listed in
[Remaining slices](#remaining-slices-of-8b5).

### File store (8b5)

The file store, the checks between its records, the external tombstone copy, the
reader for other processes and the installation check are in
[Fence broker store](../Fence-store.md). No command opens the store for writing
and the daemon does not import it.

### Remaining slices of 8b5

Nothing here can yield a fence proof before slice 5 is complete, because
`sshexec.New` refuses without a launch guard. Installation check, incident
procedure, external copy and reader (lb5) exist as code and documents only.

1. **Store on FreeBSD:** `flock`, directory `fsync` and the kill tests on ZFS,
   and `store-check` against real datasets. No VM is started or stopped.
2. **Installation on f3** by the [runbook](../../lab/Fence-store.md), if f3 has a
   second pool. `/var/db` may belong to a boot environment (f3 not checked).
3. **Way back after a damaged store.** Until then the enrolled guests stay
   unavailable for this policy.
4. **Local helper call.** The broker runs beside its store on f3, where an `ssh`
   child's command line would name the guest and be counted as the guest.
   [Code](#ssh-executor-and-enrolment-s15), used by no command.
5. **Launch guard** on every launch path.
   - **5a, code, off:** [Launch guard](../Fence-store.md#launch-guard), with the
     order exclusion, read, `PermitLaunch`, launch, release when visible, and the
     list of launch paths.
   - **5b, closing the open paths** of that list: reboot from inside, `vm start`
     by hand, start of f3. [Code](../Fence-store.md#closing-the-open-paths), off: a
     permit file of the guard, and two lines in each guest's configuration, which a
     person [sets on f3](../../lab/Fence-store.md#close-the-guests-configurations).
   - **5c, on:** the switch of the scripts and the helper's `GUARD`, in one commit.
     Prepared on the branch `mb5-5c-on`; merged only in the
     [window](../../lab/Fence-store.md#one-window-for-all-of-it).
6. **Collateral** inventory ([code](../Fence-store.md#collateral-inventory), used by
   nothing), then the controller **Authorizer**, which is open.
7. **Takeover side:** how it gets the result of `filestore.Read` from f3.
8. **Broker process,** off by default, one operation per run, then the lab
   evidence: the exercise and management access under a guest partition.

**Order of mb5** (plan of 2026-12-24). Each step is one branch with an
independent fencing review before the next:

| Step | Slice | Why here |
|---|---|---|
| 1 | 5a | stands alone; needs only the store of lb5. **Built, merged off;** review 1 passed, its N1 to N3 closed with 5b |
| 2 | 4 | the broker's `Executor` on f3; 5a already calls `inspect` locally. **Built, merged, used by nothing** |
| 3 | 6 | collateral first: the Authorizer signs what the inventory shows |
| 4 | 7 | needs only the reader; fixes what the broker process must hand out |
| 5 | 8, the process | joins 4, 6 and 7; without 5c it can only refuse |
| next | 5b, the code | before 5c in any case. **Built;** review 2 passed, its N1 to N5 closed |
| 6 | 1, 2 with the step of 5b on f3, 5c, evidence of 8 | need f3, in this order; 3 before any real fence |

### Profiles and reserved decisions

| Profile/choice | Decision and limitation |
|---|---|
| Native direct-FUSE test clients entirely inside an enrolled guest | Paul approved the graceful whole-VM policy above; the implementation is partial and `lv3` evidence remains pending. Hung/paused guests can prevent progress. All F01/F02 safety assertions still require blocked promotion in that case; successful failover is not promised. |
| Native hard-stop alternative | A separate proposal could allow terminating only a verified disposable bhyve launch after the graceful deadline, positively proving execution stopped and retaining the guard. This could cover paused-VM progress, but adds abrupt power-loss/data-recovery risk and requires a revised policy and explicit approval. It is not enabled by this document or ordinary run flags. |
| Shared f3s canary or existing Rocky/9p probe | Bounded non-disruptive smoke only. No grant to stop Rocky, r0–r2, production guests, physical hosts or shared power. Automatic takeover/cache-fence capability stays unpublished. Guest-only fencing is insufficient when a stale host daemon/local client remains able to serve. |
| Isolated guest-plus-host/9p deployment | Future supported profile must enroll every host and guest execution/cache domain with independently reachable control and positive exclusion proof. No actual physical power/console route is selected or presumed from IQ. It remains blocked until a separate isolated target inventory, concrete mechanism, approval and evidence exist. |

Paul approved the narrow graceful native policy on 2026-10-28. The abrupt disposable-VM alternative remains
outside that approval. A task-completion annotation, blanket routine approval or `--approved-run` flag does
not authorize an actual disruptive operation. Installation and each disruptive VM window still require the
approvals in [Test automation](../../Test-automation.md).

