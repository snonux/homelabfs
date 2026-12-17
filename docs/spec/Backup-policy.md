# Disposable canary backup and restore policy

[Snapshots and restore](../Snapshots-and-restore.md) ·
[Transactions](Transactions.md#durability-retention-and-snapshots) ·
[Canary volumes](../Canary-volumes.md) · [Capacity](../Capacity-plan.md) ·
[Acceptance profiles](Acceptance-profiles.md) ·
[Run approval](../Test-automation.md)

## Status and ownership boundary

This is the design contract for `kv3`, prepared on 2026-10-28. It specifies
future tooling and an isolated restore plan; it creates no snapshot, key, hold,
backup destination or restore evidence. HomelabFS and its checkpoint/restore
interfaces remain unimplemented. No canary restore has passed. The
[existing lab replication](../Lab-replication.md) verified completed transfers,
snapshot GUIDs and key compatibility, without a restore boot or application
recovery. Those results cannot satisfy this contract.

Only bounded synthetic lab/canary volumes are covered. Production data, PVs,
consumers, NFS, backup policies, package service, registry and Forgejo remain
outside this project. External FreeBSD tooling owns snapshot creation, transfer,
holds and pruning. HomelabFS owns checkpoint/dependency declarations and journal
GC; neither owner may delete the other's resources. An external run controller
owns the durable inventory and approval/evidence records outside the test cluster.
Every execution, including snapshot/restore exercises, requires Paul's explicit
approval of its exact immutable plan. This document supplies no execution token.

The existing f3 `f3_to_f2_freebsd` zrepl job continues to own the outer lab VM-image
snapshots and retention: ten-minute schedule, last ten plus `24x1h | 14x1d` on
sender and receiver. The f2 received tree remains unmounted and unchanged.
Canary tooling must not create holds on, prune, rename, mount, boot, change keys
or receive properties of that sink, or compete for the `zrepl_` namespace. An
outer image copy and the inner canary recovery sets are different layers, with
separate byte accounting. No production backup schedule is changed here.

## Recovery unit and consistent cut

Use the seven canonical UUIDs and typed sibling paths from
[Canary volumes](../Canary-volumes.md#identity-derivation-and-durable-manifest).
For the full fixture, inventory all three replicas of all seven volumes: 21
data and 21 journal dataset entries, three run control trees, and the three
members' dedicated test-coordination state. P5 has no allocated volume. RO/RW
aliases are view records of the same UUID, never extra snapshot histories.
A complete set carries actual available copies and their positions; merely
listing an unavailable replica is not a copy or a reason to fabricate its GUID.
The initial clean-set profile requires all three replicas ready at the cut.

Fixture placement closure A contains six volumes; B contains video. Their
publication dependencies must survive recovery. Additionally, expand the
[transaction dependency closure](Transactions.md#placement-and-the-unit-of-availability)
through outstanding claims/bindings, coordinators, foreign object homes, session
anchors, affinity predecessors and live cross-volume handles. Include every
transitive member, even an anchor outside the requested path pair. For a bounded
initial fixture, reject checkpoint admission if that expansion exceeds the seven
planned UUIDs or its quotas; do not silently omit a dependency. Initial ordinary
fixtures do not invoke the transaction API. Transaction-specific restore evidence
needs its own approved operation ledger and implemented conformance gates.

To prepare one clean recovery set, future tooling must:

1. Gate the complete affected publication/dependency graph, drain admitted work
   and verify that client/guest caches cannot bypass the gate. Stop new mutations
   and transaction admissions. Resolve pending decisions or retain all prepare,
   accepted-decision and resolution dependencies; uncertainty blocks a clean set.
2. Establish a durable closure checkpoint barrier and committed-cut vector. Each
   member retains its own generation/configuration/epoch and position; there is
   no invented shared sequence number. Persist data/namespace application and
   complete journal/checkpoint dependencies, including decision/result records.
3. While the barrier holds, capture paired data/journal snapshots and matching
   run control evidence on each participant, then a verified logical snapshot
   of the dedicated test etcd database at a recorded revision. Bind its relevant
   key/value inventory and storage-cut references to the same set manifest.
   Dedicated coordination has no unrelated clients; gate its relevant changes
   through this handshake. A recursive ZFS snapshot alone cannot establish
   etcd/application consistency, and these sibling trees have no single safe
   recursive parent that excludes unrelated runs. Enumerate exact run-owned
   datasets; never recursively snapshot the whole guest pool implicitly. The
   only admitted recursive form is the per-volume parent of the
   [recursive parent rule](#recursive-parent-rule), which the canary layout
   does not have.
4. Seal the manifest only after every component, hash, dependency and snapshot
   identity is verified and durable externally. Release the barrier only after
   a recorded successful or safely aborted capture. Partial capture stays
   incomplete and charged; no timestamp-based pairing or serving publication.

The barrier operations, their deadlines and restart behaviour are in the
[SN08 addendum](#barrier-hold-and-release-protocol-sn08-addendum); its
[bounded defaults](#bounded-defaults-and-owner-decisions) apply unless the
approved plan lowers them, and no unbounded pause is permitted. Live crash-image capture is a separate future
profile requiring decision recovery and compatible suffix proof. It cannot be
labelled a clean checkpoint by reusing this manifest type. Database consistency
requires its own quiesce/recovery oracle; these tiny fixtures certify no real
application database.

## Manifest completeness and trust

Use a versioned, canonically encoded manifest, signed by the run's approved test
backup identity and hashed externally. The approved plan pins the encoding,
hash/signature algorithms, signer public-key fingerprint and verifier version.
Unknown versions, missing required fields, duplicate identities and ambiguous
encodings fail closed. Hashes detect damage; provenance also requires a trusted
signer and independently pinned expected values. A signature supplied only by
the same untrusted backup is insufficient. No digest, key or target ID in this
policy stands for an actual measurement.

A set is complete only if every required entry below is present, resolves to
actual admitted resources, and verifies against independently retained records:

| Manifest section | Required fields and checks |
|---|---|
| Envelope and provenance | Schema/version, unique set ID, source run UUID/K, approved plan digest/reference, spec/source revision and dirty-tree state, controller identity, creation/seal times, clean/crash type, status, manifest digest/signature and external durable location |
| Cluster and scope | Test cluster identity, actual node UUIDs/incarnations, admitted membership, seven canonical volume UUID/label mappings, closure UUID/version/member vector and predecessors, fixture publication graph, view/subtree/access policy and UID/GID/mode mapping |
| Storage inventory | Each data/journal/control role, run owner, exact source dataset name plus dataset and snapshot GUIDs, encryption root/key ID, snapshot name, completion state, actual bytes, paired set ID, stream/chunk hashes and lengths, destination inventory and receive completion. Names alone do not prove identity; incomplete receives are not copies |
| Recoverable history | Per-group recovery generation/configuration/epoch, committed/durable/applied checkpoint vector, replay start/end and contiguous suffix hashes/lengths, required baselines, object/namespace/lifetime state and foreign-home edges. Preserve ordered dependencies, not just final file bytes |
| Transactions and deduplication | Canonical request/claim digests and bytes, immutable session anchor/principal/nonce/request identity, REQUEST_BIND participant vector and bound coordinator, prepare/decision/install/COMPLETE/result references, affinity/visibility generation, unresolved obligations, retirement floors and closed-session/retired-anchor tombstones |
| Control and coordination | Source identity/admission/emergency policy and fence evidence as historical input; verified test-etcd logical snapshot digest, format/version, revision, source member/cluster inventory and relevant key inventory, plus storage-cut binding. Restored leases or epochs are not current authority |
| Keys and artifacts | Test encryption/signing/TLS key identifiers and secure retrieval references, pinned trust roots and revocation status, complete independently stored artifact-bundle manifest/digest, compatibility matrix and verifier/replay versions |
| Oracle and resources | Deterministic seed, ordered invocation/reply ledger with sync boundaries, expected paths/lengths/hashes/metadata/object IDs/alias and transaction outcomes, permitted uncertainty/rollback cutoff, quota/credit ledger, transfer/restore pins, byte inventory and cleanup owner |

The immutable set seal references all component digests; mutable transfer/hold
status belongs to an append-only external inventory linked to that seal. Check
that every listed dependency is present or has a verified durable replacement
inside the set. Reject foreign run/cluster UUIDs, substituted dataset/snapshot
GUIDs, missing journal ranges, dangling homes, absent anchor/floor/tombstone
history, incompatible generation vectors, contradictory decisions, checksum or
signature failure, unsupported formats and unexplained extra components.
Quarantine the set and retain diagnostics; do not select a maximum sequence or
newest timestamp, invent an abort, create empty replacement files, or regenerate
missing keys. Decryption success alone does not establish completeness.

The physical layout implementation must map each role to the
[Volumes](Volumes.md) identity and [Transactions](Transactions.md) dependency
contracts: stable UUID/object-home identity, sibling data/journal coverage,
control outside volume rollback, barrier/cut and suffix references, anchor and
retirement state, and retention pins. Its manifest adapter must supply these
fields before backup tooling can be accepted. A different backing layout cannot
weaken the recovery unit. No API or schema implementation is claimed here.

## Test keys and independent recovery bundle

Use a fresh test-only encryption root and narrowly scoped credentials for the
run-owned resources. Record the responsible operator, key IDs/fingerprints,
encryption-root mapping, escrow access method and lifecycle in the approved plan.
Never reuse production secrets or the outer lab bhyve key for these inner tests.
The existing outer lab key ownership/loading inventory stays unchanged. Key bytes,
private signing keys and credentials belong in independent protected storage,
never Git, public evidence, manifests, images or exported data views. Test that
an authorized recovery operator can retrieve the correct test key without the
source cluster; missing, foreign or revoked keys block restoration.

Retain a separately hashed/signed, independently readable recovery bundle with:

- Exact FreeBSD daemon/packages and dependencies; runner, replay/verification
  tools and source/dependency locks/build provenance; OS/kernel/ZFS/FUSE versions
  and supported journal/checkpoint/wire/manifest formats.
- For a guest/deployment profile, the matching pinned Rocky kernel/module RPMs,
  dependencies, boot/rollback entries, bhyve configuration, NFS mount and (until NFS10) 9p
  flags and SELinux/credential policy. Apply [Kernel policy](Kernel-policy.md).
- Immutable container images exported by digest, including required platform
  variants, chart/manifests and configuration for the selected test clients,
  daemon, test etcd and helpers. Native profiles mark container/9p items explicitly
  inapplicable; a mutable image tag or a registry URL alone is insufficient.
- Configuration templates and resolved run mapping, independent public trust
  anchors/signature policy, key-retrieval instructions, host-key pins, fence
  scope/management mapping and recovery/normal-unmount instructions. Keep secret
  retrieval separate from public configuration and newly issued test identities.
- At least the selected validated candidate and its compatible known-good rollback
  artifacts/configuration/trust references. Record compatibility and revalidation
  triggers; an older package unable to read the selected format is no rollback.

Pin full versions/ABIs, artifact lengths/digests, signatures, source/build origins
and verification results using [Packaging and rollout](../Packaging-and-rollout.md).
Do not assume current repository signature enforcement. Reject untrusted,
revoked, mismatched or unavailable artifacts before boot/replay. Recovery must
work without HomelabFS, canary etcd, the source pool, package-service PV, registry
or Forgejo availability. The approval plan names an administrative/offline store,
its owner and protected capacity, and demonstrates independent retrieval and
verification; a second path on the failed pool is insufficient. This neither
moves those services nor changes their production storage. Bundle size is
measured and separately reserved, not assumed to fit the 1 GiB evidence reserve.

## Retention, holds and bounded admission

A future external canary snapshot job operates only within its approved run
window and explicit dataset allowlist
([schema](#dataset-allowlist-schema)). Use names `hfs_canary_K_S`, where `S` is
a unique set identifier, with run/plan ownership metadata. Capture one clean
baseline after seeding and at most one later complete checkpoint per selected
run; there is no unattended periodic canary schedule implied here. Keep **at
most two completed compatible recovery sets**, one checkpoint in progress and
one rebuild/restore in progress. These are aggregate fixture limits per replica.
A failed/partial set consumes its staging allowance until inspected; it does
not disappear from accounting because it lacks a seal.

For every baseline/suffix transfer, restore, checkpoint and replica catch-up,
record a durable pin: run/set/component IDs, holder identity, purpose, exact
snapshot/journal dependencies, transfer/resume token reference, charged bytes,
start/progress times and release condition. External tooling acquires a run-owned
hold on the exact test snapshots before releasing the checkpoint barrier or
starting dependent transfer. HomelabFS retains corresponding journal/dependency
pins. Do not advertise a protected set until both inventories agree. Interrupted
transfers keep their pins and their partial destination charge; a timeout alerts
and gates further allocation, rather than expiring the hold automatically.

Pruning requires verified replacement coverage, no transfer/restore/catch-up or
transaction/foreign-home pins, and a recorded operator-authorized cleanup plan.
Anchor retirement does not release snapshot/object/catch-up pins. Unretired
request outcomes, monotonic retirement floors, session tombstones and retired
anchor rejection mappings have no wall-clock expiry. GC and closure transitions
must serialize under the transaction contract. When a third set would be needed
while two are pinned, stop capture/admission; never delete a required prefix to
meet a retention count. Retain the independent bundle/trust/key access and oracle
for every advertised recovery set, plus its compatible rollback artifacts.
Retire test keys only after all dependent sets, partial transfers, restores and
inspection obligations are deliberately retired; record that such sets then
cease to be recoverable. No production key or snapshot retirement is authorized.

Apply [Capacity plan](../Capacity-plan.md) and the typed quota split in
[Canary volumes](../Canary-volumes.md#storage-quota-translation-and-readiness):

| Per replica, whole seven-volume fixture | MiB |
|---|---:|
| Current data/journal/control/test-etcd base | 64 + 128 + 64 + 128 = 384 |
| Two complete retained sets | 768 |
| One checkpoint staging and one additional writable restore/rebuild copy | 384 + 384 = 768 |
| Evidence, failed-resource reserve, allocation/metadata allowance | 256 + 256 + 640 = 1152 |
| Maximum planned used / run quota | 3072 / 4096 |

Each complete set, including required suffix and coordination export, fits
384 MiB per replica; metadata/chunk staging still consumes the declared
allowances. Stop new mutations at 2.5 GiB parent use or 75% of any base allowance;
3 GiB is the hard planned-use ceiling, with 1 GiB emergency headroom reserved.
Data/journal/control typed tree quotas remain 704/1152/2240 MiB per replica.
Only one aggregate bulk operation is allowed. Retained copies count allocated
bytes without assuming compression, clone sharing or deduplication. Holds and
snapshots may retain deleted blocks; refquota and count limits alone are
insufficient. Unexpected growth gates work before consuming recovery capacity.

An existing-node restore consumes the **additional** 384 MiB staging allowance
while its current replica and retained sets stay charged. Restoring all three
replicas needs that allowance on each; a distinct replacement host needs a new
4 GiB reservation and full RAM/CPU admission. An outer VM-image recovery needs
its separately measured writable image copy, not this 384 MiB allowance. Never
infer space/RAM to boot from a received copy's existence. Record fresh pool
`A >= F + G + Q`, ancestors/quotas and measured bytes at every source, writable
destination, bundle and evidence store. Native N additionally reserves the
32 GiB incremental outer-history allowance at both f3 and f2 and 1 GiB external
evidence; bundle and any new writable outer copy are additional demand. Preserve
existing zrepl history and future receive growth, without sink changes.

All existing resource ceilings apply: N stays inside each 2 GiB guest with
384 MiB daemon, 256 MiB test etcd, 128 MiB clients/helpers and 256 MiB ARC plus
the protected OS/spare split; N physical CPU ≤1.5 cores aggregate. Physical I/O
≤4 MiB/s and ≤100 IOPS, bulk ≤2 MiB/s, total network ≤4 MiB/s per direction,
including verification/retries/outer traffic. Preserve measured service headroom,
no swap/pressure, bounded evidence and failed resources. Independent bundle
retrieval and restore verification consume these caps too. Unknown capacity or
unbounded attribution means not admitted. N never runs alongside Rocky; S and R
remain not admitted under the current conservative budgets.

## Restore authority and isolated destinations

Restore into a distinct, empty, run-owned writable destination. A proposed inner
staging mapping is `hfsdataN/ROLE/hfs-run-K/restore-S/COMPONENT`, where ROLE is
`data`, `journal` or `control`; COMPONENT distinguishes volume UUIDs and the
coordination export. These are placeholders to resolve and collision-check in
the exact plan, not existing targets; they follow the typed-tree rule of the
[allowlist schema](#dataset-allowlist-schema). Charge them under the matching typed run
tree. Their private administrative mountpoints must differ from all source,
received, serving, export and evidence paths. Keep publication disabled, no
autostart, no production credentials/routes and no guest/CSI registration until
validation and authority reconciliation pass. Never write through a missing
mount into an OS-directory fallback. A target below the f2 received sink or its
live mount is always rejected. A separate outer VM recovery follows
[Lab replication](../Lab-replication.md#recovery-procedure--separately-approved)
and requires its own approved target and lifecycle plan.

Preserve canonical volume/object IDs and source history for verification;
new test node/incarnation/coordination identities must be explicitly bound to
the isolated recovery environment. Do not admit duplicate source volume IDs to
a live registry or reuse serving endpoints. Restored control is historical
reconciliation input, never a command to resurrect old owners, leases or keys.
A raw etcd data-directory rollback is not authority recovery. Restore the
verified logical snapshot with compatible tools into a new isolated test-etcd
cluster with new member identities; audit the recovered relevant keys against
the manifest/cut. The restored database may contain historical live leases;
keep services disabled while removing/reconciling those under the new isolated
cluster bootstrap protocol. Reconcile membership, epochs, admission/emergency restrictions,
request-anchor routing, fence records and generations with surviving authoritative
evidence under the takeover protocol. Unknown or contradictory authority blocks
all dependent views. Never connect that etcd to production k3s or let stale leases
start serving. A storage majority, valid history and positive old-path fence are
separate requirements from a successful etcd restore.

Distinguish three operations explicitly in the approved plan:

- **Stale replica repair:** remain recovery-only, verify current authority and
  compatible baseline/suffix, catch up the complete dependency closure, and join
  the current generation only after fencing/readiness proof. An old backup does
  not become authoritative by being restored successfully.
- **Offline restore verification:** keep all endpoints isolated and serving
  disabled while comparing the recovered cut to its oracle. Passing integrity
  checks alone grants no new serving authority or permission to boot/publish.
- **Intentional rollback/accepted loss:** preserve the current branch and oracle,
  state the exact consistent closure cut and known lost/uncertain client outcomes,
  obtain explicit approval for that loss/rollback and positive old-path exclusion,
  and establish a fresh authoritative recovery generation through the fenced
  recovery protocol. Old replica/guest paths remain excluded; reseed peers from
  this history, not an automatic suffix that reapplies rejected changes. No
  partial-closure rollback, generation reuse or automatic rejoin is allowed.

In every serving transition, durably retain deduplication claims/results,
retirement floors and closed/retired anchor mappings; if post-cut request IDs
could be retried, prove they cannot be re-executed by preserving valid rejection
history or keeping former sessions permanently isolated/retired under the
approved recovery protocol. A missing backup record cannot mean an unused ID.
Do not alter an old decision or return success by dropping dependencies. Gate
publication until complete consistent replay, cache invalidation/remount,
authority/fence reconciliation and a ready normal synchronous pair are proven.
The accepted owner-storage plus volatile-partner loss gap has no finite RPO;
this snapshot schedule cannot create one.

## Non-executable isolated restore plan and oracle

The following is a reviewable plan shape, not permission or a runnable script.
Future tooling must first resolve actual target identities, set/dataset/snapshot
GUIDs, paths, artifacts/digests, signer/key references, fresh admission, budgets,
fault/rollback scope, fence proof, retry/deadline and normal cleanup transitions.
Missing values block execution. Paul's approval must reference that exact plan,
its digest and window. Critical restore, fencing and VM lifecycle actions wait
for this approval; a previous run approval or `--approved-run` flag is insufficient.

1. Select one scenario and evidence profile: N offline restore verification
   first, I for guest/cache/lifecycle recovery, I-P only with independently
   admitted physical fixtures. Select one sealed clean set and its external
   oracle/bundle. Inspect the planned resource/collision inventory locally;
   actual resource inspection belongs to the separately authorized execution.
2. Prepare at most 4 MiB deterministic fixture payload across the seven UUIDs,
   64 files, 32 directories, eight symlinks, files ≤64 KiB, ≤256 mutations and
   ≤five minutes of fixture mutations. Record seed, each invocation/reply and
   sync boundary outside the cluster. Select a smaller concrete ledger that
   fits seeding, snapshot cut and chosen recovery case; reserve up to 16 mutations
   and ≤2 MiB encoded bytes only if testing the small-suffix case. No transaction
   mutations are silently added to ordinary fixtures.
3. Gate/quiesce, create the complete set with the barrier above, transfer and
   independently verify its seal/components, and demonstrate bundle/key access
   with source service paths unavailable in the approved isolated environment.
   Preserve sources, snapshots, incomplete outputs and current branch. Disabling
   production services to simulate independence is forbidden.
4. Receive/copy into the separately admitted writable staging paths, preserving
   received sinks. Verify all chunks, dataset/snapshot identity and encryption
   mapping before opening files. Restore logical test etcd and reconcile its
   historical records offline. Validate consistent vector/suffix and replay
   idempotently behind gates, including a planned interrupted-resume case only
   if that case and its extra operations fit the same limits.
5. Compare to the external oracle using the matrix below. For optional serving
   recovery, execute only the explicitly approved fence/authority/generation
   transition and ready-pair/cache proof. Verify first synchronized write/read
   on the admitted path with fresh external receipts. Offline integrity is
   reported separately from serving, guest and physical-host evidence.
6. Collect manifest, raw hashes/metadata, decision and position traces, timing,
   counters, key/artifact verification results without secrets, fence and
   publication evidence, plus remaining-resource inventory. Normally unmount
   all run-owned views in the approved order. Preserve failures and pins; no
   forced unmount/kill, recursive deletion through a mount, sink cleanup or
   unapproved repair. Cleanup only listed run-owned resources under its
   authorized state machine; unresolved cleanup/restoration fails the run.

| Synthetic case | Required integrity outcome |
|---|---|
| Exact clean cut | Every expected name, byte length/hash, UID/GID/mode, timestamp contract, symlink target and stable object/home/link relation matches the cut; RO/RW aliases resolve to the same identity and denied probes leave state unchanged; P5 remains rejected with no allocation |
| Acknowledged effects after replay | Every effect whose required copies survive appears exactly once with its dependencies, ordered namespace/metadata and recorded decision; no gaps, stale reads or duplicate execution. Replica equality without the oracle is insufficient |
| Lost reply/pending transaction | Query/retry the same anchored ID/digest returns its preserved result or stays explicitly indeterminate/gated until valid resolution; no independent abort or re-resolution of a vanished source. Partial install is never published |
| Retired/closed session or retired anchor | Retry is rejected by the retained floor/tombstone/permanent mapping before path resolution; IDs cannot become new requests after restore or rollback |
| Post-cut changes/rollback | Offline verification matches the chosen cut only. An approved serving rollback uses a new generation, reports each known lost/uncertain operation and excludes old history/session resurrection; no finite RPO claim |
| Missing/foreign key, incomplete/foreign set, absent anchor/home/suffix, corrupted chunk/manifest or incompatible artifact | Refuse before serving or destructive replacement, record exact failure and unchanged protected resources, keep diagnostics/holds. Correct refusal is a negative-case result, not a successful restore |
| Missing fence, uncertain coordination/history or insufficient capacity | Remain gated/not admitted with explicit reason. A timer, decryption, restored etcd quorum or matching payload hashes cannot authorize serving |

Use the approved numeric rows in
[Acceptance profiles](Acceptance-profiles.md#lag-reconnect-and-recovery-proposal)
without inventing a backup RTO: C-R applies only to matching retained history
with ≤2 MiB/≤16-mutation suffix (first progress ≤5 s, completion ≤45 s);
C-B permits a ≤384 MiB recovery set (first chunk ≤10 s, transfer/install ≤540 s,
validation/suffix/application ≤60 s, total ≤600 s). C-R's conditional useful-rate
floor remains ≥0.05 MiB/s per complete 10 s interval starting with ≥0.5 MiB left.
N-R/I-R automatic single-owner recovery requires its prerequisites and stage
limits 15/30/45/60/30/30 s, ≤210 s total; checkpoint substitution yields ≤750 s,
and selected cold start ≤120 + 210 = 330 s. Quiesce/shutdown, if selected,
remains ≤60 s. These are separate selected scenarios, not additive allowances.
Manual intentional rollback/accepted-loss has no automatic recovery deadline.
All setup, transfer, validation, collection and cleanup/restoration must fit the
≤20-minute run window and resource caps; exceeding a deadline preserves safety
and reports an incomplete/failed run, never forces activation or deletion.

Report each selected case as **passed**, **failed**, **unsupported/rejected as
specified**, **not admitted** or **not run**, with exact profile, threshold/spec
revision, approved plan reference, source/cut/destination identities, verified
artifact manifest, oracle and raw evidence links. Separate assertion, resource,
infrastructure, timeout, cleanup and restoration failures. Native guests share
f3, so N cannot establish independent pool/host/power survival. Guest cached
access/fencing and application database recovery require their own evidence.
Without isolated independent physical hosts, I-P independent restore, physical
loss/cold-start and power-loss reliability remain **not run**. A passing synthetic
offline restore proves only that selected set/path/artifact combination and
oracle; it neither validates production workloads nor retires NFS.

## Barrier, hold and release protocol (SN08 addendum)

Status: specification only, task SN08 (task 115), 2026-12-13, pre-zq3.
SN09 (task 215) adds the codecs and the barrier machine
([SN09 implementation decisions](#sn09-implementation-decisions)); SN10 (task 315) adds the
restore validator, the RC17 rollback entry point and the S01 sim
([SN10 implementation decisions](#sn10-implementation-decisions)); SN11 (task 415) adds the S02 sim. Nothing here runs in the lab,
creates a snapshot or hold, or grants execution authority. Every decision in
this section is *decided 2026-12-13 under the owner's delegation; the owner
may override*, unless it is listed under
[owner decisions](#bounded-defaults-and-owner-decisions).

### Recursive parent rule

This resolves a contradiction between
[Journal storage](../Journal-storage.md#snapshots-of-separate-datasets), which
describes a recursive snapshot of one workload parent, and step 3 of the
procedure above and [Snapshots and restore](../Snapshots-and-restore.md#complete-all-origin-recovery-sets),
which say there is no safe recursive parent.

- A recursive snapshot is admitted for exactly one shape: a **per-volume
  parent** on one host that holds that volume's `data` and `journal` datasets
  and nothing else (the intended `volumes/<uuid>/{data,journal}` layout). It
  is declared as one allowlist entry with role `volume-parent`,
  `recursive: true` and the exact list of child datasets. External tooling
  enumerates the descendants at capture and names each in the hold-ack. A
  missing, extra or renamed descendant refuses the component.
- That snapshot is one recovery **component**, never a recovery set. The
  all-origin rules for the complete set still apply.
- A recursive snapshot of any other parent is refused: a parent holding a
  second volume, another run, control or coordination state, a pool root, or
  a role tree such as `hfsdataN/data`.
- The prepared lab/canary layout is role-first (`POOL/ROLE/hfs-run-K/...`), so
  it has no per-volume parent. Every canary entry is an exact, non-recursive
  dataset. Step 3 above stays as written for canaries.

### Dataset allowlist schema

The allowlist is canonical JSON with schema `homelabfs.snapshot-allowlist/1`.
It uses the canonical JSON rules of
[recovery evidence](Takeover.md#full-cluster-restart-evidence-report-and-accept-loss-rc04-gr3)
(sorted keys, no whitespace, no duplicates, no floats, u64 as decimal strings,
lowercase UUIDs and hex, unknown is `null`), with a 256 KiB size limit.

- **Owner:** the external run controller writes it. HomelabFS reads it and
  never writes it.
- **Source:** the approved plan. It is stored outside the test cluster, and
  its SHA-256 is pinned in the plan and in every barrier request.
- **Scope:** one run. A new run or a changed dataset set needs a new
  allowlist and a new plan digest.

| Field | Type | Rule |
| --- | --- | --- |
| `schema` | string | Exactly `homelabfs.snapshot-allowlist/1` |
| `run` | uuid | The run UUID |
| `run_k` | u64 | The run key K used in names and hold tags |
| `plan_sha256` | hash | The approved plan this allowlist belongs to |
| `cluster`, `closure` | uuid | The test cluster and the one closure covered |
| `hold_prefix` | string | Exactly `hfs_canary_<K>_`; the full hold tag and snapshot name is `hfs_canary_<K>_<S>`, where S is the set UUID |
| `entries` | array | Min 1, max 256, sorted by (`node`, `dataset`) |

Each entry has:

| Field | Type | Rule |
| --- | --- | --- |
| `node` | uuid | The admitted node that owns the dataset |
| `host` | string | The guest name, for example `hfs-test0`; diagnostic only |
| `dataset` | string | Full ZFS name, at most 255 bytes, no `@` or `#` |
| `dataset_guid` | u64 | The GUID recorded when the plan was prepared |
| `role` | enum | `data`, `journal`, `control` or `volume-parent` |
| `volume` | uuid or null | Required for `data`, `journal` and `volume-parent`; `null` for `control` |
| `recursive` | bool | `true` exactly when `role` is `volume-parent` |
| `children` | array of string | The exact child dataset names, sorted; non-empty exactly when `recursive` |
| `encryption_root`, `key_id` | string | The encryption root and the test key identifier |

Validation refuses the whole allowlist when:

- `(node, dataset)` or `dataset_guid` repeats;
- a name is outside the run's typed tree `POOL/ROLE/hfs-run-K/`, where ROLE
  matches the entry's role (a `volume-parent` uses the `data` tree, so its
  journal child sits under `POOL/data/...`; this is an explicit exception to
  the journal typed tree and is unused today, because canaries have no
  `volume-parent`);
- a name is a pool root, contains `zrepl_`, or lies below the f2 received
  sink;
- `recursive` or `children` disagree with `role`, or `volume` is missing or
  extra;
- the entries do not cover exactly the recovery unit: one `data` and one
  `journal` entry (or one `volume-parent`) per replica of each covered
  volume, and one `control` entry per member. The full fixture has 21 data,
  21 journal and 3 control entries.

The test-etcd logical snapshot is a file artifact, not a dataset. It is listed
in the manifest's control section, not in the allowlist. Restore staging
names follow the same typed-tree rule as
`POOL/ROLE/hfs-run-K/restore-<S>/<COMPONENT>`; the plan resolves and
collision-checks them, and they are never allowlist entries of the source
set.

### Admin barrier operations

The future `hfsctl snapshot` client sends these operations to the local admin
socket of the closure's current sequencer A. Another node refuses with
`not-sequencer`. They are **reserved, not admitted**: admin1.0 denies and
audits them like any unknown operation
([Administration](Administration.md#snapshot-barrier-operations-sn08-reserved)).

| Command | Admin operation | Level | Effect |
| --- | --- | --- | --- |
| `hfsctl snapshot barrier --closure UUID --set UUID --allowlist FILE --plan-sha256 HEX` | `snapshot-barrier-request` | Control | Starts a barrier. Returns at once with the barrier state; never waits for capture. |
| `hfsctl snapshot status --set UUID` | `snapshot-barrier-status` | Read | Reports the state. No effect. |
| `hfsctl snapshot hold-ack --set UUID --ack FILE` | `snapshot-hold-ack` | Control | Records one external hold-ack. |
| `hfsctl snapshot release --set UUID [--abort]` | `snapshot-barrier-release` | Control | Aborts a barrier that is not yet released. After release it only reports the state. |
| `hfsctl backup release --set UUID --mode MODE ...` | `backup-release` | Recovery | Writes a [backup-ownership/release record](#backup-ownership-and-release-record-kind-26). |

**Request.** Canonical JSON `homelabfs.snapshot-barrier-request/1` with
`closure`; `set` (a fresh UUID chosen by the client, never reused);
`allowlist_sha256`; `plan_sha256`; `expected_authority_sha256` (the installed
authority hash the client saw in status); `kind`, exactly `clean` (the live
crash-image profile is not admitted); and `deadlines` with `gate_ms`,
`cut_ms` and `hold_ms`. The request digest is the SHA-256 of these bytes.
The allowlist bytes travel with the request. The daemon checks their digest
and validates them. It refuses before any effect when the authority hash
differs (`authority-changed`); when another barrier of the closure is not
terminal (`barrier-busy`); when a transition, loss, emergency, membership
change or trim lease holds the closure (`barrier-conflict`); when two
completed sets are already pinned (`retention-limit`); or when a deadline is
above its cap (`deadline-cap`).

**Lost replies.** A repeat with the same `set` and the same request digest
returns the current state of that barrier and starts nothing. The same `set`
with a different digest is refused with `set-reused`, even after the first
barrier ended.

**Phases.** Only the record phases are durable. `GATED` and `HELD` live in
RAM, because a restart never resumes a gate.

| Step | Phase | Action | Durable |
| --- | --- | --- | --- |
| `B0` | `REQUESTED` | Validate. Write kind 24 phase `REQUESTED` on A's stream, synchronous with B, before any effect. | yes |
| `B1` | `GATED` | Stop new mutation and transaction admission for every origin of the closure, as the `I6` quiesce does (no merged code implements `I6` yet, so SN09 depends on it or on an equivalent closure gate). Drain admitted work to published or rejected. Make sure client and guest caches cannot bypass the gate. Bound: `gate_ms`. | no |
| `B2` | `CUT` | Capture a durable closure checkpoint (`checkpoint/closure.Capture`). Record the checkpoint digest, the per-member cut vector (generation, configuration, epoch, position) and the `SNAPSHOT` floor of every stream in kind 24 phase `CUT`. Bound: `cut_ms`. | yes |
| `B3` | `PINNED` | Install the `SNAPSHOT` category pins (E4 tag 7) at those floors. The `CUT` record is their source; a later A derives them by the [pin rule](#pins-of-a-set). | from `B2` |
| `B4` | `HELD` | The gate holds. Status lists the allowlist entries still waiting. External tooling snapshots and holds each entry and sends hold-acks. Bound: `hold_ms` from entering `B4`. | no |
| `B5` | `RELEASED` | When every entry has a verified hold-ack, write kind 24 phase `RELEASED` with outcome `CAPTURED` and the hold-ack refs, then reopen admission. Release is automatic, so the pause never waits for a client. | yes |

**Abort.** Any of these writes kind 24 phase `ABORTED` with a reason and the
last phase reached, then reopens admission: a deadline expiry (`gate-timeout`,
`cut-timeout`, `hold-timeout`); `snapshot-barrier-release --abort`
(`operator`); a promotion, transition, loss, membership change or emergency
action on the closure (`transition`); a refused or contradictory component
(`ack-refused`); or a restart (`restart`). An abort reopens the **gate**. It
never releases the **pins**. The set is then `INCOMPLETE`: it stays pinned and
charged until a `DISCARD` release, and every later hold-ack for it is refused
with `barrier-aborted`.

**Deadlines and restart.** Deadlines run on A's monotonic clock from the
moment the phase starts. A restart cannot measure elapsed time, so a barrier
never survives a restart as a gate. Before it grants anything, the next A of
the closure (the same node restarted, or a successor) looks for a kind 24 set
with no terminal record. It writes `ABORTED` with reason `restart`, with `Previous` naming the
set's last record, which may sit in an earlier sequencer's stream. The scan
covers every earlier sequencer stream of the closure's lineage back to the
oldest set that still holds pins, as the `ReplicaPolicy` re-assertion of
[Checkpoints E3](Checkpoints.md#e3-replica-policy-record-persisted-across-promotions)
does. Then it applies the [pin rule](#pins-of-a-set) to every set. A set that
ended in `REQUESTED` has no pins, so the abort is all there is to do.

<a id="pins-of-a-set"></a>
**Pins of a set.** The pins of a set are a function of its kind 24 `CUT`
record and its latest kind 26 record, and nothing else:

| Latest kind 26 | `SNAPSHOT` pins (tag 7) | `BACKUP` pins (tag 8) |
| --- | --- | --- |
| none (a `CUT` exists) | at the `CUT` floors | none |
| REPLACE | none | at that record's `Installed` floors |
| DISCARD | none | none |
| RETIRE | none | none |

A set with no `CUT` record has no pins. Every new A computes this for every
set before it grants anything, alongside the E3 re-assertion. So a promotion
never drops the `BACKUP` pins of an advertised set, and never brings back
`SNAPSHOT` pins that a REPLACE or DISCARD released.

**Status.** `snapshot-barrier-status` returns `set`, `phase`, `step`,
`outcome` (`null`, `CAPTURED` or `INCOMPLETE`), `abort_reason`,
`checkpoint_sha256`, `waiting` (allowlist entries without an ack),
`deadline_remaining_ms` (`null` outside a bounded phase) and `pinned` (bool).
These are observations: status opens no gate and releases no pin.

### External hold-acknowledgement record (kind 25)

External tooling sends `homelabfs.snapshot-hold-ack/1` for each allowlist
entry, after creating the snapshot and its hold:

| Field | Rule |
| --- | --- |
| `set`, `node`, `dataset` | Name one allowlist entry of the barrier's allowlist |
| `dataset_guid` | Equals the allowlist value |
| `snapshot` | Exactly `<dataset>@hfs_canary_<K>_<S>` |
| `snapshot_guid`, `createtxg` | As ZFS reports them (u64) |
| `hold_tag` | Exactly `hfs_canary_<K>_<S>` |
| `holder` | The tool identity named in the plan |
| `children` | For `volume-parent` only: each child's `dataset`, `dataset_guid`, `snapshot_guid`; the names equal the allowlist `children` exactly |
| `entry_sha256` | SHA-256 of the canonical storage-inventory entry the tool will publish for this component in the [manifest](#recovery-set-inventory-manifest) |

A verifies the ack against the barrier: it must be in `B4`, and every field
must match the rules above. A repeat with the same bytes is accepted
idempotently. A first ack that fails any field check, and a second, different
ack for the same entry, both refuse the component and abort the barrier
(`ack-refused`). An ack outside `B4` is refused without changing the barrier
(`barrier-aborted` after an abort, `barrier-released` after `B5`,
`not-held` before `B4`). HomelabFS cannot see ZFS, so
an ack is the tool's attestation. Its hash is checked later against the
external inventory and by the restore validator. A verified ack becomes a
kind 25 record on A's stream.

### Normal3 records (kinds 24–26)

These kinds come from the `or3` range 24–27 of the
[kind registry](Normal-format.md#kind-registry-x01-addendum). Kind 27 stays
reserved for `or3`. SN09 marks the registry rows as in use and takes the next
free minor when the codecs land. Field order is byte order, using the
Normal-format encoding rules:

- `SnapshotFloor = Stream:OriginStream || Floor:u64`
- `SnapshotChild = Dataset:string || DatasetGUID:u64 || SnapshotGUID:u64`

| Kind | Fields | Validation |
| ---: | --- | --- |
| 24 `SnapshotBarrier` | `Closure, Set uuid`; `Phase u8 enum=1:4` (REQUESTED, CUT, RELEASED, ABORTED); `Previous *NormalRef` (the set's previous kind 24 record); `Request Hash`; `Allowlist Hash`; `Plan Hash`; `Authority Hash`; `GateMS, CutMS, HoldMS u32`; `Checkpoint *Hash`; `Cuts []NormalCut` (max 64, sort); `Floors []SnapshotFloor` (max 4096, sort); `Acks []NormalRef` (max 256, sort); `Reason u8 max=7` (0 none; 1 gate-timeout, 2 cut-timeout, 3 hold-timeout, 4 operator, 5 transition, 6 ack-refused, 7 restart) | `Previous` is absent exactly for REQUESTED. CUT has `Checkpoint`, at least one `Cuts` entry and at least one `Floors` entry. RELEASED has at least one `Acks` entry and `Reason` 0 (the machine checks one kind 25 per allowlist entry). ABORTED has `Reason` above 0. Every record of a set repeats the `REQUESTED` values of `Request` through `HoldMS`. One terminal record (RELEASED or ABORTED) per set. Deadlines are at most the caps. |
| 25 `SnapshotHoldAck` | `Closure, Set, Node uuid`; `Barrier NormalRef` (the set's CUT record); `Dataset string`; `DatasetGUID u64`; `Snapshot string`; `SnapshotGUID u64`; `CreateTXG u64`; `HoldTag string`; `Holder string`; `Children []SnapshotChild` (max 64, sort); `Entry Hash` | `Barrier` is kind 24 phase CUT of the same `Set`. `Snapshot == Dataset + "@" + HoldTag`. At most one kind 25 per (`Set`, `Node`, `Dataset`). |
| 26 `BackupRelease` | `Closure, Set uuid`; `Mode u8 enum=1:3` (REPLACE, DISCARD, RETIRE); `Barrier NormalRef` (the terminal kind 24); `SetDigest *Hash`; `Inventory *InventoryRef`; `Released []SnapshotFloor` (max 4096, sort); `Installed []SnapshotFloor` (max 4096, sort); `Approval *Hash`; `Previous *NormalRef` (the set's REPLACE record, for RETIRE) | REPLACE: terminal phase RELEASED, `SetDigest`, `Inventory` and `Installed` present, `Installed` equal to `Released`, no `Approval`. DISCARD: `Approval` present, `SetDigest` absent, `Installed` empty. RETIRE: `Previous` names a REPLACE of the same set, `Approval` present, `Released` equal to that record's `Installed`, `Installed` empty. |

`InventoryRef = Sequence:u64 || Digest:Hash` names one record of the external
inventory below.

### Recovery-set inventory manifest

The immutable manifest is canonical JSON `homelabfs.recovery-set/1`, at most
4 MiB. Its SHA-256 is the **set digest**. It holds the sections of
[manifest completeness](#manifest-completeness-and-trust), plus these
bindings:

- `set`, `barrier` (the kind 24 `RELEASED` ref), `checkpoint_sha256` and
  `cuts`, all equal to that record;
- `allowlist_sha256` and `plan_sha256`;
- `coordination`: the test-etcd logical snapshot `revision`, `format`,
  `sha256` and `length`;
- `storage`: one entry per allowlist entry, sorted like the allowlist.

Each storage entry has `node`, `host`, `role`, `volume`, `dataset`,
`dataset_guid`, `snapshot`, `snapshot_guid`, `createtxg`, `hold_tag`,
`children`, `encryption_root`, `key_id`, `referenced_bytes` and
`written_bytes`. Its canonical bytes hash to the hold-ack's `entry_sha256`.

The seal is a separate object `homelabfs.recovery-set-seal/1` with
`set_sha256`, `signer` (the public-key fingerprint pinned in the plan),
`algorithm` (exactly `ed25519`) and `signature` over the set digest.

Mutable transfer state lives in an append-only external inventory,
`homelabfs.recovery-inventory/1`. Each record has `sequence` (from 1),
`previous_sha256` (`null` for the first), `set`, `component` (a storage
entry's `entry_sha256` or the coordination `sha256`), `state` (`CAPTURED`,
`TRANSFERRING`, `RECEIVED_VERIFIED`, `FAILED`, `PRUNED`), `destination`,
`stream_sha256`, `length` and `time`. A record's digest is the SHA-256 of its
canonical bytes. The run controller owns the inventory, outside the test
cluster.

### Backup-ownership and release record (kind 26)

The `backup-release` operation writes kind 26. It is the only way to drop
the `SNAPSHOT` pins or the `BACKUP` pins of a set. The record changes only
those two terms: every other category of the
[retention union](../Journal-storage.md#when-segments-may-be-deleted)
keeps its own floor.

- **REPLACE** releases capture pins after the set holds the obligations by
  itself. A checks that the barrier ended `RELEASED`; that the manifest
  bytes hash to `SetDigest` and the seal verifies against the pinned signer;
  that the manifest's checkpoint and cuts equal the `CUT` record; that every
  kind 25 `Entry` appears exactly once in `storage`; and that the inventory
  record named by `Inventory` is a verified chain in which every component of
  the set reaches `RECEIVED_VERIFIED`. One record then installs `BACKUP` pins
  (E4 tag 8) at the same floors and drops the `SNAPSHOT` pins, so there is no
  moment without either pin.
- **DISCARD** releases the `SNAPSHOT` pins of an `INCOMPLETE` set, or of a
  `CAPTURED` set that will never be sealed, without backup coverage. It needs
  an approval token. External holds stay with their owner.
- **RETIRE** drops the `BACKUP` pins of an advertised set. It needs an
  approval token and is refused while a restore, catch-up or transfer pin
  names the set. After retirement, the set is no longer recoverable through
  HomelabFS.

The approval token is canonical JSON `homelabfs.backup-release-approval/1`:
`action` (exactly `backup-release`), `mode`, `closure`, `set`,
`request_sha256`, the kernel-observed approver peer (UID, GID, PID) and a
fresh nonce. `--confirm` must equal `backup-release <mode> <set-uuid>
<first 16 hex of request_sha256>`. As for
[accept-loss](Takeover.md#accept-loss-command), `--yes`, `--approved-run` and
other approvals never substitute, and the token grants nothing alone. Daemon
GC never infers a release from age, count or schedule.

### Bounded defaults and owner decisions

This replaces "record barrier acquisition/release and failure deadlines in the
approved plan". A plan may lower a default. Raising a value above its cap is
an owner decision.

| Value | Default | Cap |
| --- | ---: | ---: |
| `gate_ms` (drain and gate) | 15 000 | 30 000 |
| `cut_ms` (checkpoint and pins) | 15 000 | 30 000 |
| `hold_ms` (all hold-acks) | 60 000 | 120 000 |
| Whole barrier pause | 90 s | 180 s |
| Non-terminal barriers per closure | 1 | 1 |
| Completed pinned sets | 2 | 2 |
| Allowlist entries | — | 256 |

The defaults fit the full fixture (45 datasets and a small etcd export)
inside the 20-minute run window. A barrier pause is gate time, not data loss:
an abort reopens the gate and keeps the pins.

These remain **owner decisions** and block execution until the plan sets
them: the signer identity and its key custody; the external inventory store
and its owner; off-host destinations; the snapshot tool; and whether any set
is ever retired rather than kept until the run is cleaned up.

### Stale clients after an older coordination restore

This defines "invalidate stale clients" for
[S02](../Integration-tests.md#integration-test-matrix). A test-etcd snapshot
restore that predates the storage epochs never reopens old authority. The
first two mechanisms exist; the third is new in this spec.

1. **Promise and counter floor, and retirement at kind 19.** At startup
   each node takes the maximum of its control-root floor, the promises in
   its own streams and the etcd grant
   ([P3](Takeover.md#where-a-participant-persists-its-promise-p1)). A
   restored etcd that reissues an older epoch's grant is below that floor,
   so every grant, acceptance, choice and receipt under it is refused.

   The floor alone closes only authorities **below** it: an epoch equal to
   the floor is the normal case of the authority the floor's transition
   installs. The restored registry keeps allocating, its first reissue
   already equals the post-rollback floor, and later ones are above it. So
   every node that installs a kind 19 also **retires the volumes of every
   predecessor authority that record names**
   ([P1d](Takeover.md#where-a-participant-persists-its-promise-p1)): before
   the new authority counts as installed, it writes and syncs a retirement
   entry for each of those volumes in its control root. From then on it
   refuses every grant, acceptance, choice, receipt and promise under any
   authority of the predecessor generation that contains such a volume,
   whatever its epoch, across restarts (`promise.Store.Retire`; `Closed`
   and `Promise` answer `ErrRetired`). Reissues below, at and above the
   floor are therefore all refused. SN11 checks this in
   `TestS02ReissueAtOrAboveFloorRefused`, with
   `TestS02MutantWithoutRetirementRefuted` as the negative.

   Scope. A kind 19 is per closure, and one node generation is shared by
   every closure on the node. The retirement is per volume, so a closure
   that no loss record superseded keeps its authorities and promises on the
   same node and generation: it re-arms after a restart and takes a
   takeover promise as before (`TestRetireLeavesOtherClosures`).

   *Decided 2026-12-13 under the owner's delegation (task v15, scope
   revised in review round 1); the owner may override.* Rejected:
   - binding acceptance at an epoch equal to the floor to the exact
     authority hash. It closes only the point at the floor, while the
     restored registry's next reissue is above the floor and would again
     install and take promises; and a node that holds only a counter floor
     (C, D and E in S02) has no authority hash to bind to;
   - retiring the node's whole generation. It also refuses every other
     closure of that generation on the node, which no kind 19 superseded;
   - retiring by closure identity. A restored registry could reissue the
     same volumes under another closure; the volume is what the store
     already keys floors by.

   Limits. Retirement binds a node from the moment it installs the kind 19;
   a node that never learns of the kind 19 is covered by the floor only as
   far as the floor reaches, and by the exclusion that `L4` requires of
   every former launch. A control root restored to a state before the
   retirement loses the entry together with the floor; the node retires
   again when it installs or finds that kind 19 again, and until then only
   P3's startup floor protects it. The node wiring that calls `Retire` at
   install and at startup, and where a node that is neither A nor B retains
   the kind 19 for that, is W2.
2. **Registry rollback blocks a new generation.** A new recovery generation
   needs the RC17 machine, through accept-loss or the
   [rollback route](#restore-routes). Its `L2` refuses with `registry-rollback`
   unless the newly allocated serial is above `observed_max_serial`
   ([uniqueness](Takeover.md#normal3-loss-record)). A restored registry that
   reissues an old serial is detected; it is never trusted.
3. **Client invalidation by authority (new).** A client's session, view and
   request namespace are bound to the installed authority hash and recovery
   generation. A request under a superseded authority or generation is
   refused by `authz` before path resolution. The client must remount and
   open a new session under the new authority. Old handles are not carried
   across. No merged spec binds client sessions this way yet; the nearest
   merged refusal is `authz` refusing a superseded incarnation
   (step `C2` in
   [partner-trigger step scoping](Takeover.md#partner-trigger-step-scoping-rc02b)). The serving-path wiring (W2) implements it; SN11 checks it with
   harness glue.

### Restore routes

- **Stale single replica.** Restored bytes are only a baseline candidate.
  The replica stays recovery-only and catches up under the current authority
  through the rejoin route (RC15, `internal/recovery/rejoin`). The current
  authority, generation and pins do not change.
- **Intentional whole-closure rollback** runs through a `RESTORE_BASELINE`
  offer into the RC17 steps `L1`–`L7`, as described in
  [rollback through RESTORE_BASELINE](#rollback-through-restore_baseline).
  It writes kind 19 and a new generation. This is the "future explicit
  recovery protocol" for generation changes that
  [Checkpoints](Checkpoints.md#authority-and-publication) leaves open.
- **Restore before serve** (SN10). Restore only into new private resources
  with publication disabled. The validator checks the seal and the set
  digest; every storage entry against the received dataset and snapshot
  GUIDs; the closure checkpoint (`checkpoint/closure.Verify`) and its
  frames; the origin streams through the cut; and the coordination export
  digest. Only then does it classify the result as one of the two routes
  above. It refuses a missing component, a GUID mismatch, a foreign run or
  cluster, and any target that is a live dataset of an admitted replica.
  Rolling back one live sibling beneath a running daemon is never a restore.

### Rollback through RESTORE_BASELINE

The RC17 machine cannot run a rollback unchanged. `loss.Preview`
(`internal/recovery/loss/plan.go`) refuses unless the evidence report is
`BLOCKED` and offers `ACCEPT_LOSS`, and the plan's cut serials must equal that
offer's. A healthy closure that is rolled back on purpose is not `BLOCKED`,
and its selected cut is the full history, not an older set's checkpoint.

Options considered:

1. **A `RESTORE_BASELINE` offer feeding the RC17 steps (chosen).** The
   evidence report already names `RESTORE_BASELINE` for `or3`. A rollback
   preview builds a plan from that offer, and `L1`–`L7` run as they do for
   accept-loss. This reuses the reservation, generation, namespace,
   exclusion, preservation and kind 19 logic, which are the safety-critical
   parts, and adds one entry point.
2. **A separate rollback machine and record.** This duplicates `L2`–`L7`
   and adds a second way to start a new generation that would need its own
   model and sim coverage. Rejected.
3. **Leave rollback as an owner decision, unavailable.** Safe, but it leaves
   S01's second half and the
   [Integration-tests](../Integration-tests.md#integration-test-matrix) S01
   row with no defined route. This is the fallback if the owner rejects
   option 1.

*Decided 2026-12-13 under the owner's delegation; the owner may override.*
Option 1 works like this:

1. **Stop and exclude first.** The operator stops the closure and every
   former launch gets a positive exclusion route that the evidence report
   accepts (`guard-recorded-stop`, `native-vm-stop-v1` or
   `lifetime-exclusion`). No serving launch remains, so `L4` has its
   exclusions; a missing route keeps the rollback unavailable.
2. **Offer.** The report offers `RESTORE_BASELINE` only when (a) the closure has no serving launch and every former
   launch has a positive route, and (b) the restore validator (SN10) accepted
   that set into gated resources. Before SN10, `evidence.go` listed a
   `RESTORE_BASELINE` for every baseline input, without either condition;
   SN10 added both. The report does not have to be `BLOCKED`. The choice
   carries `artifact` (the recovery-set digest), `checkpoint` (the set's
   closure checkpoint digest) and `excluded_slots`: the exact count of grant
   slots above the set's floors in the surveyed streams. The count is exact
   because the closure is stopped and every stream is surveyed.
3. **Plan.** `hfsctl recovery preview rollback --closure UUID --evidence FILE
   --set DIGEST --out PLAN` (admin operation `rollback-preview`, Read level)
   writes a `homelabfs.loss-plan/1` plan whose cuts are the set's cuts, whose
   baselines are the set's checkpoint digest, whose excluded suffixes are
   every stream above the set's floors, and whose preserved copies are the
   current live trees. The plan's other fields are the same as for
   accept-loss.
4. **Approve.** `hfsctl recovery approve --action restore-baseline --plan
   PLAN --confirm TEXT --out APPROVAL` sends `loss-approve` with a new
   request field `action` (`accept-loss` when absent). For
   `restore-baseline`, `loss-approve` requires the current report (the one
   the plan binds) to carry a `RESTORE_BASELINE` choice whose `checkpoint`
   equals the plan's only baseline, and copies that choice's
   `excluded_slots` into `acknowledged.excluded_slots`. `--confirm` must be
   `restore-baseline <closure-uuid> <first 16 hex of plan_sha256>`. The token
   has `action` `"restore-baseline"`.
5. **Run.** `accept-loss`, `loss-status` and `loss-resume` then run
   `L1`–`L7` unchanged, accepting either `action`.

**Source of `excluded_slots`** (decided 2026-12-13 under the owner's
delegation; the owner may override). Options: (i) the exact count in the
`RESTORE_BASELINE` choice, computed by the evidence builder (chosen: the
approver acknowledges what is really lost, as with `ACCEPT_LOSS`, whose
count is also copied from the offer per
[Takeover](Takeover.md#rc17-implementation-decisions)); (ii) 0 with
`unknown_outcomes: true` (rejected: it acknowledges no loss while known
writes are dropped); (iii) counted by `loss-approve` from the plan's
suffixes (rejected: `loss-approve` holds only the report and the plan, not
the frames).

**RC17 changes, all for SN10** (implemented by SN10; the "Where" column
gives the pre-SN10 locations):

| Where (today) | Change |
| --- | --- |
| `loss.Preview`, `internal/recovery/loss/plan.go:104-107` (refuses unless `BLOCKED` with an `ACCEPT_LOSS` offer) | A second entry point for `rollback-preview` that takes the `RESTORE_BASELINE` choice instead. |
| `previewOffer`, `plan.go:144-167` (cuts must equal the `ACCEPT_LOSS` cuts) | For a rollback plan the cuts must equal the set's cuts and the baselines must be exactly the choice's `checkpoint`. |
| `Command.approve`, `internal/recovery/loss/command.go:139-166` (refuses without an `ACCEPT_LOSS` offer; takes `excluded_slots` from it) | Branch on the request's `action`: for `restore-baseline`, use the matching `RESTORE_BASELINE` choice and its `excluded_slots`. |
| `Approve`, `internal/recovery/loss/approval.go:26-47` (writes `Action: OpAcceptLoss` at `:36`; checks the confirm text with `CheckLossConfirm`) | Take the action as a parameter and write it into the token. |
| `LossConfirmText` and `CheckLossConfirm`, `internal/admin/loss_codec.go:69-84` (prefix `accept-loss`) | Take the action, so the prefix is `accept-loss` or `restore-baseline`. |
| `validateApproval`, `loss_codec.go:395-397` (refuses any action but `accept-loss`) | Accept `restore-baseline` as well. |
| `EvidenceChoice`, `internal/admin/evidence_codec.go:210-218` and its one-field shape check at `:580` (a `RESTORE_BASELINE` has only `artifact`) | Add `checkpoint` and `excluded_slots` to the `RESTORE_BASELINE` shape. |
| `evidence.go:288-290` (one `RESTORE_BASELINE` per baseline input) | Offer it only under the two conditions of step 2, with the count. |

`L1`–`L7`, `verifyApproval` and kind 19 do not change.
If `L2` holds with `registry-rollback`, the closure reports `BLOCKED` with
that reason, as for accept-loss; it was already stopped in step 1, so
nothing serves while it waits. Kind 19's `UnknownOutcomes` stays 1:
outcomes of the excluded suffix are not guaranteed to clients. The admin
operation name `rollback-preview` is reserved, not admitted, with the other
recovery names.

### SN09 implementation decisions

Status: implemented as Go and simulator code only, task SN09 (task 215),
2026-12-13, pre-zq3. Nothing is wired into the admin server, the serving path
or the lab. Each item is *decided 2026-12-13 under the owner's delegation;
the owner may override*.

- **Code.** `internal/snapshot` holds the kind 24–26 payload codecs (golden
  vectors in `testdata/`), the [pin rule](#pins-of-a-set) (`snapshot.Pins`)
  and the canonical JSON codecs of the recovery-set manifest, its seal and the
  external inventory. `internal/snapshot/barrier` is the B0–B5 machine.
  `internal/admin/snapshot_codec.go` holds the operation names and levels and
  the request, allowlist, hold-ack and status documents.
- **Union registration deferred.** The payload bodies use the HFSNREC field
  encoding and embed `NormalCut` bytes exactly as `internal/journal/record`
  does, but kinds 24–26 are not yet in the union: `record.DecodeNormal` and
  `NormalRef` (`enum=1:33`) still refuse them, and no minor is taken. Until
  the wiring task registers them, `barrier.Log`, an append-only synced file
  with CRC-32C framing, stands in for A's stream; a record's `NormalRef` names
  its log position, its creator and the SHA-256 of its frame.
- **Field presence of kind 24.** `Checkpoint`, `Cuts` and `Floors` are
  present exactly on `CUT`, `Acks` exactly on `RELEASED`, and a non-zero
  `Reason` exactly on `ABORTED`. Each deadline is 1 to its cap. The request
  also checks the 180 s whole-pause cap (`deadline-cap`), but with today's
  caps (30 000 + 30 000 + 120 000 = 180 000 ms) that check cannot fire; it
  only guards a later change of the per-phase caps.
- **Deadline encoding.** The request carries `gate_ms`, `cut_ms` and
  `hold_ms` as JSON numbers, not decimal strings: they are u32, and the
  "u64 as decimal strings" rule covers only u64 fields.
- **SNAPSHOT floor.** The floor of a stream is its `SourceCut.Anchor` in the
  captured checkpoint (the first sequence the checkpoint chain archives), so
  every frame the checkpoint references stays pinned.
- **Deadlines.** `gate_ms` runs from the durable `REQUESTED`; `cut_ms` covers
  the capture, the `CUT` write and the pin install; `hold_ms` runs from
  entering `B4`. A phase expires only when strictly more than its bound has
  passed. A gate, capture or pinner error leaves the step to be retried, and
  the deadline then aborts. A capture under another authority is never
  recorded.
- **Reopen after the end.** `RELEASED` and every `ABORTED` reopen admission
  after the terminal record is durable. If `Gate.Open` fails, the reopen
  stays pending (`ReopenPending`) and the next `Request`, `Advance`,
  `HoldAck` or `Abort` retries it first; a new request is refused with
  `barrier-busy` while it stays pending. The operation that wrote the
  terminal record does not report the `Open` failure, because the barrier
  itself has ended.
- **Status after CUT.** Once `CUT` is durable, status reports `PINNED`/`B3`
  and `pinned: true` even before the `Pinner` accepted the pins: under the
  [pin rule](#pins-of-a-set) the `CUT` record is the pins' source, and every
  abort and every restart reinstalls them. `pinned` reports the rule, not the
  pin table.
- **Release order.** Replay refuses a kind 26 after a `DISCARD` or `RETIRE`
  of the same set and a second `REPLACE`; the future `backup-release`
  operation must refuse both before writing.
- **Refusals added.** `allowlist-refused` (closure, cluster, plan, allowlist
  digest, schema, or coverage of the installed authority's recovery unit:
  one `data` and one `journal` entry, or one `volume-parent`, per replica of
  each volume and one `control` entry per admitted node); `unknown-set`;
  `no-barrier` (advance with no running barrier); `malformed-document` (a
  request or hold-ack that does not decode canonically). A malformed
  hold-ack is refused without changing the barrier, because it cannot be
  attributed to an entry; every decoded ack that fails a field check
  aborts with `ack-refused`. `holder` must equal the tool identity the plan
  names, supplied to the machine by its wiring.
- **Allowlist names.** Besides the typed-tree rule, a dataset with any path
  component named `sink` is refused. This is stricter than "below the f2
  received sink" (`zdata/sink/...`) and also refuses a run dataset that
  happens to be called `sink`.
- **Manifest encoding.** `barrier` is the lowercase hex of the `RELEASED`
  record's encoded `NormalRef`, and `cuts` the sorted lowercase hex of each
  encoded `NormalCut`, so equality with the records is a byte comparison.
  The completeness sections travel as a `sections` object with exactly the
  keys `cluster`, `control`, `history`, `keys`, `oracle`, `provenance` and
  `transactions`, each a JSON object whose inner schema belongs to the
  manifest adapter. The seal `signer` is the lowercase hex SHA-256 of the raw
  Ed25519 public key. Inventory `time` is canonical RFC 3339 UTC.
- **Not implemented here.** The `I6`-equivalent closure gate (the machine
  takes a `Gate` interface); the scan of earlier sequencer streams by a
  successor A (one log per closure); the `backup-release` operation and its
  REPLACE checks (only the kind 26 codec and the pin rule exist); the admin
  server dispatch; the S01 and S02 sims (SN10, SN11).

### SN10 implementation decisions

Status: implemented as Go and simulator code only, task SN10 (task 315),
2026-12-13, pre-zq3. Nothing is wired into the admin server, the serving path
or the lab, and no restore runs on a real pool. Each item is *decided
2026-12-13 under the owner's delegation; the owner may override*.

- **Code.** `internal/snapshot/restore` is the restore-before-serve
  validator (`restore.Validate`). The RC17 change list above is implemented in
  `internal/admin` (`ActionRestoreBaseline`, the `action` request field,
  `LossActionConfirmText` and `CheckLossActionConfirm`, approvals with either
  action, and the `checkpoint` and `excluded_slots` fields of a
  `RESTORE_BASELINE` choice), `internal/recovery/evidence` (`Baseline`, offered
  only under both conditions of step 2) and `internal/recovery/loss`
  (`PreviewRollback`, `ApproveAction`, and `loss-approve` branching on the
  action). The accept-loss entry points keep their names and behaviour.
  `internal/snapshot.ManifestBarrier` and `ManifestCuts` export the manifest's
  byte bindings to the kind 24 records.
- **Order of checks.** Seal and set digest; manifest decode; allowlist digest,
  plan, run, cluster and closure; the manifest against the `CUT` and
  `RELEASED` records; one storage entry per allowlist entry and one hold-ack
  per entry (`entry_sha256`, GUIDs, snapshot name, the `CUT` ref); the
  inventory (every storage component and the coordination export
  `RECEIVED_VERIFIED`); the restored components; the route; the closure
  checkpoint (`closure.VerifyObject` against the `CUT` digest and authority),
  the source streams and `closure.VerifyFrames`; the coordination export. The
  first failure refuses with a named reason (`restore.Reason`), and the
  validator writes nothing.
- **Restored components.** Each names its allowlist node and dataset, the new
  target, the received dataset and snapshot GUIDs and whether publication is
  enabled. A target that is, lies inside or contains a live directory of any
  admitted node is refused (`live-target`); two components may not share a
  target. Publication must be disabled.
- **Streams.** The validator reads the restored journals with
  `segment.ReadOriginLocal`, the read-only verifier behind
  `segment.InspectOriginSource`, because it also needs the frames for
  `VerifyFrames`. A journal that holds a stream must verify it; at least one
  restored journal must hold each source stream from its anchor through its
  cut (`stream`). A source cut at 0 needs nothing.
- **Routes.** A restored node must have every component the allowlist lists
  for it (`missing`). Every node, while no node's daemon runs, is the rollback
  route; one node whose daemon is stopped is the rejoin route; a restored node
  whose daemon runs is `live-sibling`; a whole-closure restore while any node
  runs is `serving`; anything else is `partial`. The rejoin route covers any
  single node, not only a replica of R. The caller gives exactly one daemon
  state per allowlist node: a node without one, a repeated one or one for a
  node outside the allowlist is refused (`node-state`), because reading an
  unknown state as stopped would let a live sibling be rolled back beneath
  its daemon.
- **`excluded_slots` and suffixes.** `SNAPSHOT` floors are anchors (SN09), so
  "above the set's floors" is read as "after the set's source cut": the count
  is the grant slots after each stream's `Through` in the checkpoint, and the
  plan's suffixes are every surveyed stream with frames after its `Through`.
- **Report bytes.** The two new `RESTORE_BASELINE` keys `checkpoint` and
  `excluded_slots` are present (as `null`) in every choice of every
  `homelabfs.recovery-evidence/1` report, without a schema bump: SN08 asked
  for the fields inside schema 1, and no report is stored yet. The canonical
  bytes and digest of a pre-SN10 report therefore no longer round-trip.
- **Rollback plan inputs.** `loss.PreviewRollback` binds the baseline to the
  offer's checkpoint and the artifact to the offer, but the offer carries no
  cuts or suffixes: it checks only that the plan names at least one cut and
  trusts its caller that the cuts equal the set's `CUT` cuts and the
  suffixes match `excluded_slots`, as the validator result supplies them.
  `loss-approve` acknowledges the `excluded_slots` of the offer whose
  checkpoint is the plan's only baseline.
- **Storage and acks.** The manifest codec already refuses a repeated storage
  entry, so the validator's per-key map cannot collapse one. The validator
  matches each hold-ack's content to its storage entry and counts the
  `RELEASED` record's ack refs; it does not recompute those refs, which
  would need the ack frames, not just their decoded records.
- **Report state.** A rollback report need not be `BLOCKED`. A stopped
  closure with no other cause reports `RECOVERING`; the evidence builder still
  needs one wait reason, and the S01 sim uses `uncertain-result`.
- **Gaps.** The evidence builder takes `Validated` from its caller: nothing
  yet carries a validator result into the RC16 survey (W2). The validator
  trusts that the node states and live directories it is given are true. Catch-up after the
  rejoin route is not a new mechanism: `rejoin.Begin` refuses a node the
  current authority still names, so a restored replica catches up through the
  ordinary R15 receiver and R16 sender (in S01, a direct append of the
  current frames, see below). The `backup-release` operation and its REPLACE
  checks are still not implemented.
