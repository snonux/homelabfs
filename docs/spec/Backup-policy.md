# Disposable canary backup and restore policy

> **What:** the disposable canary backup and restore policy: recovery unit,
> manifests, keys, retention, restore authority and the SN08 barrier, hold and
> release protocol with its SN09/SN10 implementation decisions. **When:**
> before touching internal/snapshot, a backup or restore step or the snapshot
> barrier; load only the part you need. **Parts:** 7, in the table below;
> every old section link lands in the section map at the end. This summary is
> not normative; the text below decides.

<!-- kept text below, unchanged (task v55) -->

[Snapshots and restore](../Snapshots-and-restore.md) ·
[Transactions](Transactions.md#durability-retention-and-snapshots) ·
[Canary volumes](../Canary-volumes.md) · [Capacity](../Capacity-plan.md) ·
[Acceptance profiles](Acceptance-profiles.md) ·
[Run approval](../Test-automation.md)

<!-- end of kept text -->

## Parts

Split on 2026-12-17 (task v55) from this file at commit `ef4ac25b`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/spec/Backup-policy.md` proves it. Line
numbers cited elsewhere refer to the old single file: find them in the last
column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Recovery unit, manifests, keys, retention and restore authority](Backup-policy/01-policy.md) | Status and ownership boundary; Recovery unit and consistent cut; Manifest completeness and trust; Test keys and independent recovery bundle; Retention, holds and bounded admission; Restore authority and isolated destinations | 9-322 |
| [2. Restore plan and the SN08 barrier protocol](Backup-policy/02-restore-plan-and-barrier.md) | Non-executable isolated restore plan and oracle; Barrier, hold and release protocol (SN08 addendum) | 323-734 |
| [3. Stale clients, restore routes, SN09 and SN10](Backup-policy/03-stale-clients-restore-sn09-sn10.md) | Stale clients after an older coordination restore; Restore routes; Rollback through RESTORE_BASELINE; SN09 implementation decisions; SN10 implementation decisions | 735-1088 |
| [04-how-a-set-ends.md](Backup-policy/04-how-a-set-ends.md) | How a set ends (bb5) | new, not from the old file |
| [05-hold-tool.md](Backup-policy/05-hold-tool.md) | The hold tool (9b5) | new, not from the old file |
| [06-pack-and-seal.md](Backup-policy/06-pack-and-seal.md) | Pack and seal a set (or3) | new, not from the old file |
| [07-recovery-bundle.md](Backup-policy/07-recovery-bundle.md) | The recovery bundle, the files without a volume, and how the daemon forgets a kept set (nv3) | new, not from the old file |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="status-and-ownership-boundary"></a>[Status and ownership boundary](Backup-policy/01-policy.md#status-and-ownership-boundary)
- <a id="recovery-unit-and-consistent-cut"></a>[Recovery unit and consistent cut](Backup-policy/01-policy.md#recovery-unit-and-consistent-cut)
- <a id="manifest-completeness-and-trust"></a>[Manifest completeness and trust](Backup-policy/01-policy.md#manifest-completeness-and-trust)
- <a id="test-keys-and-independent-recovery-bundle"></a>[Test keys and independent recovery bundle](Backup-policy/01-policy.md#test-keys-and-independent-recovery-bundle)
- <a id="retention-holds-and-bounded-admission"></a>[Retention, holds and bounded admission](Backup-policy/01-policy.md#retention-holds-and-bounded-admission)
- <a id="restore-authority-and-isolated-destinations"></a>[Restore authority and isolated destinations](Backup-policy/01-policy.md#restore-authority-and-isolated-destinations)
- <a id="non-executable-isolated-restore-plan-and-oracle"></a>[Non-executable isolated restore plan and oracle](Backup-policy/02-restore-plan-and-barrier.md#non-executable-isolated-restore-plan-and-oracle)
- <a id="barrier-hold-and-release-protocol-sn08-addendum"></a>[Barrier, hold and release protocol (SN08 addendum)](Backup-policy/02-restore-plan-and-barrier.md#barrier-hold-and-release-protocol-sn08-addendum)
  - <a id="recursive-parent-rule"></a>[Recursive parent rule](Backup-policy/02-restore-plan-and-barrier.md#recursive-parent-rule)
  - <a id="dataset-allowlist-schema"></a>[Dataset allowlist schema](Backup-policy/02-restore-plan-and-barrier.md#dataset-allowlist-schema)
  - <a id="admin-barrier-operations"></a>[Admin barrier operations](Backup-policy/02-restore-plan-and-barrier.md#admin-barrier-operations)
  - <a id="external-hold-acknowledgement-record-kind-25"></a>[External hold-acknowledgement record (kind 25)](Backup-policy/02-restore-plan-and-barrier.md#external-hold-acknowledgement-record-kind-25)
  - <a id="normal3-records-kinds-2426"></a>[Normal3 records (kinds 24–26)](Backup-policy/02-restore-plan-and-barrier.md#normal3-records-kinds-2426)
  - <a id="recovery-set-inventory-manifest"></a>[Recovery-set inventory manifest](Backup-policy/02-restore-plan-and-barrier.md#recovery-set-inventory-manifest)
  - <a id="backup-ownership-and-release-record-kind-26"></a>[Backup-ownership and release record (kind 26)](Backup-policy/02-restore-plan-and-barrier.md#backup-ownership-and-release-record-kind-26)
  - <a id="bounded-defaults-and-owner-decisions"></a>[Bounded defaults and owner decisions](Backup-policy/02-restore-plan-and-barrier.md#bounded-defaults-and-owner-decisions)
  - <a id="stale-clients-after-an-older-coordination-restore"></a>[Stale clients after an older coordination restore](Backup-policy/03-stale-clients-restore-sn09-sn10.md#stale-clients-after-an-older-coordination-restore)
  - <a id="restore-routes"></a>[Restore routes](Backup-policy/03-stale-clients-restore-sn09-sn10.md#restore-routes)
  - <a id="rollback-through-restore_baseline"></a>[Rollback through RESTORE_BASELINE](Backup-policy/03-stale-clients-restore-sn09-sn10.md#rollback-through-restore_baseline)
  - <a id="sn09-implementation-decisions"></a>[SN09 implementation decisions](Backup-policy/03-stale-clients-restore-sn09-sn10.md#sn09-implementation-decisions)
  - <a id="daemon-wiring-decisions-9b5"></a>[Daemon wiring decisions (9b5)](Backup-policy/03-stale-clients-restore-sn09-sn10.md#daemon-wiring-decisions-9b5)
  - <a id="records-in-as-stream-and-on-b-bb5"></a>[Records in A's stream and on B (bb5)](Backup-policy/03-stale-clients-restore-sn09-sn10.md#records-in-as-stream-and-on-b-bb5)
  - <a id="how-a-set-ends"></a>[How a set ends (bb5)](Backup-policy/04-how-a-set-ends.md#how-a-set-ends)
  - <a id="sn10-implementation-decisions"></a>[SN10 implementation decisions](Backup-policy/03-stale-clients-restore-sn09-sn10.md#sn10-implementation-decisions)
- <a id="pins-of-a-set"></a>[explicit anchor `pins-of-a-set`](Backup-policy/02-restore-plan-and-barrier.md#pins-of-a-set)
