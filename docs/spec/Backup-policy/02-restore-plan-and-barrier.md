# Disposable canary backup and restore policy, part 2 of 3: Restore plan and the SN08 barrier protocol

> **What:** part 2 of 3 of
> [Disposable canary backup and restore policy](../Backup-policy.md), lines
> 323-734 of the old single file, moved unchanged except rebased links (task
> v55). **When:** for the isolated restore plan and oracle, and the SN08
> barrier: allowlist, admin operations, records kinds 24-26, the inventory
> manifest and the bounded defaults. **Sections:** Non-executable isolated
> restore plan and oracle; Barrier, hold and release protocol (SN08 addendum).
> This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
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
[Acceptance profiles](../Acceptance-profiles.md#lag-reconnect-and-recovery-proposal)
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
([SN09 implementation decisions](03-stale-clients-restore-sn09-sn10.md#sn09-implementation-decisions)); SN10 (task 315) adds the
restore validator, the RC17 rollback entry point and the S01 sim
([SN10 implementation decisions](03-stale-clients-restore-sn09-sn10.md#sn10-implementation-decisions)); SN11 (task 415) adds the S02 sim. Nothing here runs in the lab,
creates a snapshot or hold, or grants execution authority. Every decision in
this section is *decided 2026-12-13 under the owner's delegation; the owner
may override*, unless it is listed under
[owner decisions](#bounded-defaults-and-owner-decisions).

### Recursive parent rule

This resolves a contradiction between
[Journal storage](../../Journal-storage.md#snapshots-of-separate-datasets), which
describes a recursive snapshot of one workload parent, and step 3 of the
procedure above and [Snapshots and restore](../../Snapshots-and-restore.md#complete-all-origin-recovery-sets),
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
[recovery evidence](../Takeover.md#full-cluster-restart-evidence-report-and-accept-loss-rc04-gr3)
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

The `hfsctl snapshot` client (ab5: `homelabfs snapshot`, which also takes
`--config` and, for `barrier`, `--expected-authority-sha256`) sends these
operations to the local admin socket of the closure's current sequencer A.
`hfsctl backup release` does not exist yet. A Recovery principal reaches the operation
through [the recovery administrator's entrance](../../Security.md#the-recovery-administrators-entrance)
with `homelabfs recovery --request FILE`, and without that key not at all.
`homelabfs snapshot` fails when the reply names another set, and
`release --abort` fails when the set is not `ABORTED`. Another node
refuses with `not-sequencer`. The four `snapshot-*` operations are served only with an
opt-in server hook, which only `replication-serve` sets, and only with
`all_origin_snapshot_holder` (9b5). `backup-release` (ab5) has its own hook,
set with the same key, and needs the Recovery level of
`all_origin_admin_policy`. Without its hook admin1.0 denies and audits an
operation like any unknown one
([Administration](../Administration.md#snapshot-barrier-operations-sn08-reserved)).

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
completed sets are already pinned (`retention-limit`, which names them and
[what each needs](#pins-block-new-barriers)); when a deadline is above its
cap (`deadline-cap`); or when A's own stream has no room for the
[records of the whole set](../Checkpoints-W3-cleanup.md#room-for-a-snapshot-set)
(`no-room`).

**Lost replies.** A repeat with the same `set` and the same request digest
returns the current state of that barrier and starts nothing. The same `set`
with a different digest is refused with `set-reused`, even after the first
barrier ended.

**Phases.** Only the record phases are durable. `GATED` and `HELD` live in
RAM, because a restart never resumes a gate.

| Step | Phase | Action | Durable |
| --- | --- | --- | --- |
| `B0` | `REQUESTED` | Validate. Write kind 24 phase `REQUESTED` on A's stream, synchronous with B, before any effect. | yes |
| `B1` | `GATED` | Stop new mutation and transaction admission for every origin of the closure, as the `I6` quiesce does (no merged code implements `I6`; the gate of `normalnode/snapshot_gate.go` closes the closure instead, 9b5). Drain admitted work to published or rejected. Make sure client and guest caches cannot bypass the gate. Bound: `gate_ms`. | no |
| `B2` | `CUT` | Capture a durable closure checkpoint (`checkpoint/closure.Capture`). Record the checkpoint digest, the per-member cut vector (generation, configuration, epoch, position) and the `SNAPSHOT` floor of every stream in kind 24 phase `CUT`. Bound: `cut_ms`. | yes |
| `B3` | `PINNED` | Install the `SNAPSHOT` category pins (E4 tag 7) at those floors. The `CUT` record is their source; a later A derives them by the [pin rule](#pins-of-a-set). | from `B2` |
| `B4` | `HELD` | The gate holds. Status lists the allowlist entries still waiting. External tooling snapshots and holds each entry and sends hold-acks. Bound: `hold_ms` from entering `B4`. | no |
| `B5` | `RELEASED` | When every entry has a verified hold-ack, [decide](#deciding-the-end) kind 24 phase `RELEASED` with outcome `CAPTURED` and the hold-ack refs with B, write it, then reopen admission. Release is automatic, so the pause never waits for a client. | yes |

**Abort.** Any of these [decides](#deciding-the-end) kind 24 phase `ABORTED`
with a reason and the last phase reached, writes it, then reopens admission: a deadline expiry (`gate-timeout`,
`cut-timeout`, `hold-timeout`); `snapshot-barrier-release --abort`
(`operator`); a promotion, transition, loss, membership change or emergency
action on the closure (`transition`); a refused or contradictory component
(`ack-refused`); or a restart (`restart`). While A cannot write
the decided record, for example on a full disk, admission stays closed past
every deadline. While only B's answer is missing, admission reopens. An abort reopens the **gate**. It
never releases the **pins**. The set is then `INCOMPLETE`: it stays pinned and
charged until a `DISCARD` release, and every later hold-ack for it is refused
with `barrier-aborted`.

<a id="deciding-the-end"></a>
**Deciding the end (bb5).** A alone cannot know whether a promotion replaced
it. Before it writes or reports `RELEASED` or `ABORTED`, B and then A make the
exact payload durable as the set's decision. B does so only while the asking
authority is installed on B and no promise has closed it. Without B's answer A
writes neither end and asks again for the same one. The steps, the reason why
two sequencers cannot end a set differently, and what happens while B is away
are in [How a set ends](04-how-a-set-ends.md#how-a-set-ends).

**Deadlines and restart.** Deadlines run on A's monotonic clock from the
moment the phase starts. A restart cannot measure elapsed time, so a barrier
never survives a restart as a gate. Before it grants anything, the next A of
the closure (the same node restarted, or a successor) looks for a kind 24 set
with no terminal record. It first applies the [pin rule](#pins-of-a-set) to
every set, then ends this one. If the pair knows a decision for it, the next
A decides and writes exactly that end. Otherwise it decides `ABORTED` with reason
`restart`, or `transition` if its own process already ran the closure's
barriers under an earlier install, with `Previous` naming the set's last
record, which may sit in an earlier sequencer's stream. The scan
covers every earlier sequencer stream of the closure's lineage back to the
oldest set that still holds pins, as the `ReplicaPolicy` re-assertion of
[Checkpoints E3](../Checkpoints.md#e3-replica-policy-record-persisted-across-promotions)
does. The pins do not depend on the abort, so that order is safe. A set that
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

**Status.** `snapshot-barrier-status` returns `set`, `allowlist_sha256` (of the request, 9b5), `phase`, `step`,
`outcome` (`null`, `CAPTURED` or `INCOMPLETE`), `abort_reason`,
`checkpoint_sha256`, `waiting` (allowlist entries without an ack),
`deadline_remaining_ms` (`null` outside a bounded phase), `pinned` (bool) and
`release_pending` (bool: a release was asked for or is decided, and is not
through; `false` does not exclude one that only an absent node knows).
These are observations: status opens no gate and releases no pin. An ended
set does not mean that admission is open again: its terminal record is
published first, and A then opens the gate, with retries.

### External hold-acknowledgement record (kind 25)

External tooling ([the hold tool](05-hold-tool.md), 9b5) sends `homelabfs.snapshot-hold-ack/1` for each allowlist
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
[kind registry](../Normal-format.md#kind-registry-x01-addendum). Kind 27 stays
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
[manifest completeness](01-policy.md#manifest-completeness-and-trust), plus these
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
[retention union](../../Journal-storage.md#when-segments-may-be-deleted)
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
  an approval token. External holds stay with their owner. Since `nv3` it is also
  the release of a set that is sealed and kept outside of the volume, as only it
  makes room ([why](07-recovery-bundle.md#let-the-daemon-forget-a-set)).
- **RETIRE** drops the `BACKUP` pins of an advertised set. It needs an
  approval token and is refused while a restore, catch-up or transfer pin
  names the set. After retirement, the set is no longer recoverable through
  HomelabFS.

<a id="pins-block-new-barriers"></a>**Two pinned sets block every new
barrier.** A REPLACE keeps its set pinned, so only a DISCARD or a RETIRE makes
room. Today's daemon refuses every RETIRE. So after two REPLACEs no barrier of
the closure can start until a survey is wired, and nothing undoes a REPLACE.
Until then, do not REPLACE a second set unless no further barrier is needed.

The approval token is canonical JSON `homelabfs.backup-release-approval/1`:
`action` (exactly `backup-release`), `mode`, `closure`, `set`,
`request_sha256`, the kernel-observed approver peer (UID, GID, PID) and a
fresh nonce. `--confirm` must equal `backup-release <mode> <set-uuid>
<first 16 hex of request_sha256>`. As for
[accept-loss](../Takeover.md#accept-loss-command), `--yes`, `--approved-run` and
other approvals never substitute, and the token grants nothing alone. Daemon
GC never infers a release from age, count or schedule.

**The operation (ab5).** Off by default. *Decided 2026-12-22 under the owner's
standing rule (fail closed, smallest scope); the owner may override.*

- **Request.** Canonical JSON `homelabfs.backup-release-request/1`: `closure`,
  `set`, `mode`, `expected_authority_sha256`, `set_sha256` (REPLACE and
  RETIRE), `inventory` with `sequence` and `sha256` (REPLACE) and `outcome`
  (DISCARD: `CAPTURED` or `INCOMPLETE`, which must be the set's); a field of
  another mode is `null`. The manifest, the seal and the whole inventory chain
  travel with a REPLACE; a frame above 512 KiB gets 10 s instead of 2 s.
- **Approval.** One call: the server compares `confirm` with the text above and
  only then writes the token, from the peer it observed and a fresh nonce. The
  record holds the token's SHA-256; the reply returns the token, and the
  `requested` audit event holds all it is made of. REPLACE takes neither.
- **Order.** Every check; then B holds every record; then B and A
  [decide](04-how-a-set-ends.md#how-a-release-takes-effect) the exact payload,
  durably, for the epoch; then A writes kind 26; then B holds that too; only
  then the pins change, in one step, and the release is reported. A refusal
  before the ask to B has no effect. After it the set keeps its pins and the
  call answers `release-pending` until that order is through: the same request
  resumes the same payload, and no other release of the set is taken.
- **Next sequencer.** It completes the known decision of the highest epoch
  before it serves. A decision that does not fit the set refuses the open.
- **Repeats.** A request for what a record already did returns that record's
  result, on any later sequencer. A record holds no request digest, so its
  content is compared: mode, set and, by mode, set digest and inventory
  record, or outcome. Other content is `release-conflict`.
- **RETIRE** needs a survey of the restore, catch-up and transfer pins. Without
  one it is refused (`set-referenced`), as in today's daemon. Where there is a
  survey, a DISCARD needs it too. The next sequencer
  [surveys both again](04-how-a-set-ends.md#surveyed-again) before it completes
  a decided one.
- **Refusals.** `unknown-set`, `not-terminal`, `not-pinned`, `mode-refused`,
  `set-refused`, `approval-refused`, `set-referenced`, `release-conflict`,
  `release-pending`, `partner-unavailable`, and `authority-changed`,
  `barrier-busy`, `malformed-document`, `not-sequencer` and `step-running` as
  for the barrier.
- **Not checked.** The inventory is not signed, and a chain cut short at its
  end is still a chain. A DISCARD or RETIRE does not look whether another
  backup exists: that is what the approver confirms.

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

