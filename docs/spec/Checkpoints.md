# Checkpoints, bootstrap and all-origin reclamation

> **What:** checkpoints, bootstrap and all-origin reclamation: the ordered
> closure checkpoint, publication, retention, the RC05 addendum (release,
> anchors, resync, layout) and what is left of the scoped v1 local
> implementation. **When:** before touching the packages below
> internal/checkpoint, internal/retention, resync or source release; load only
> the part you need. **Here:** how an operator asks a replica to resync. **Parts:** 3, in the table below;
> every old section link lands in the section map at the end. This summary is
> not normative; the text below decides.

<!-- kept text below (task v55; the v1 sentence rewritten by p55) -->

Status: all-origin contract `gz3`, 2026-10-31; distributed publication, bootstrap
and reclamation are **unimplemented**. The v1 local implementation was removed
by task p55; the storage core replaced it on one node, see part 3. Neither can
grant all-origin deletion or normal serving.

<!-- end of kept text -->

Implemented since, off by default: the daemon's retention GC loop for its own
origin stream, [W3 daemon retention GC](Checkpoints-W3-daemon-retention.md)
and its [bounds and cleanup](Checkpoints-W3-cleanup.md)
(task 105). A trim now publishes its files by rename, which replaces the RC20
decision "Anchor writes"; the RC21 install-time seal and anchor use the same
spool, not the stage directory, and every open syncs it. The local publication of closure
checkpoints with their artifacts is [W3 checkpoint
producer](Checkpoints-W3-producer.md) (task fb5). Delivery and copies in
`replication-serve` are [W3 daemon wiring](Checkpoints-W3-daemon-wiring.md)
(task gb5). Distributed
publication and bootstrap remain unimplemented. A resync runs only when an operator asks for it:

## Ask a replica to resync

Task hb5, off by default. For a replica that is far behind: it takes A's newest checkpoint instead
of every frame that it lacks. **Nothing starts this by itself.** A replica that is only a little
behind catches up alone and needs no request.

```
homelabfs replica-resync --config FILE --volume UUID --replica NODE
```

Run it **at A**, the node that orders the writes, with A's configuration. `NODE` is the node UUID
of the replica. A must have published a checkpoint (`all_origin_checkpoints`).

**What happens.** A checks its newest checkpoint and writes a durable order into its own journal. The
command returns then. The replica reads the order in its copy of A's journal, fetches the checkpoint
and installs it. It gives up its older frames for it. When the replica has confirmed the checkpoint,
A ends the order with a second record, and new frames reach the replica as before. A failure on
the way is in the replica's log as `replica resync`. The replica needs room on its disk for the checkpoint.

**A replica with a bad disk.** A checkpoint that went bad on the replica is written again from what
the replica still has of it, or replaced by the next one that you order. Until then the replica
confirms nothing that rests on it. A damaged copy of another node's journal is replaced
too, but only after a restart: the replica looks for that damage only when it starts. On the
[lab mount](../design/Lab-mount.md#a-volume-that-goes-on) B and C cannot restart, so a resync there cures only a lag. The
damaged files stay on the disk, in `replica-gated-v3/.../damaged-*` and `replica-v3/divergent-evidence/`, and
the disk keeps the note of a loss (`replica-lost-v3`). If the damaged copy is that of A's journal, the
replica does not see the order. If the replica cannot repair the checkpoint, A may refuse a new
order with "needs no resync": what the replica confirmed before, in the same run, still counts. Restart
the replica, then ask again. [E5](Checkpoints/02-rc05-policy-grants-resync-layout.md) has the rules.

**The answer** is one JSON object:

| Field | Meaning |
|---|---|
| `replica` | the node that was named |
| `checkpoint` | the digest of the checkpoint that it shall fetch |
| `policy_serial` | the number of this order among the orders and ends for this replica |
| `policy_sequence` | the frame of A's journal that holds it |
| `already` | `true`: the same order was there before, and A wrote nothing |

With an error it prints nothing and nothing was ordered, unless the text says `outcome unknown`. Then the order may be there. Asking again is safe.

**The key.** `all_origin_replica_resync` (bool) needs `all_origin_retirement` and `all_origin_admin`.
Set it on every node or on none: a node without it does not follow an order. It excludes:

- `all_origin_readiness`, and with it a restart pass, `all_origin_transition` and `all_origin_takeover`:
  they judge the frames on a replica's disk, and nobody has shown that they judge one right that gave frames up;
- `all_origin_emergency` and `all_origin_accept_loss`, for the same reason;
- `all_origin_snapshot_holder`, whose snapshots can need the older frames;
- `all_origin_nameless_end`: its checkpoints have another format, and no test has sent one to a replica;
- `all_origin_nfs_lab_restart`: there node C keeps no copies and B none of C's, so a resync has no use yet;
- `all_origin_nfs_lab` without `_mount`, and `trim`, which do not go with checkpoints or with `all_origin` anyway.

It goes with the lab mount, also the larger one, [on a volume that goes on](../design/Lab-mount.md#a-volume-that-goes-on).

**On the wire**, to the [replication-serve socket](Administration.md#replication-serve-socket-155), in one line each:

```
{"version":1,"operation":"replica-resync","volume":"UUID","replica":"UUID"}
{"version":1,"replica_resync":{"replica":"UUID","checkpoint":"HEX","policy_serial":N,"policy_sequence":N,"already":false}}
```

- The request has exactly these four fields. Without the key it is refused as on a daemon that does not know it: `invalid request`.
- It is a Control operation, for the daemon's UID and, with an admin policy, for its `control` list. The volume must be the one of this daemon.
- The audit log has the request before A writes anything, and then its end: `applied`, `unchanged`,
  `rejected` or `uncertain`. Each names the replica, and the order if there is one. A refused request is there as `denied`.
  An older build does not start with an audit log that has such a record: move the log away first.
- One at a time. A second request gets `busy: ...` at once. The stop of the daemon ends it.
- **The limit is 2 minutes, and A reads the whole checkpoint first.** So a checkpoint that A's disk does not
  give within that time cannot be ordered: 1 GiB needs about 9 MiB/s. The answer is then a refusal
  (`rejected`) and nothing was written; to ask again helps only if the disk was busy.

## Parts

Split on 2026-12-17 (task v55) from this file at commit `ef4ac25b`. At the split
the parts held the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/spec/Checkpoints.md` proves it. Line
numbers cited elsewhere refer to the old single file: find them in the last
column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Closure checkpoint, publication, retention, RC05 E1-E2](Checkpoints/01-closure-checkpoint-and-release.md) | Ordered closure checkpoint; Publication, restart and bootstrap; Retention and source release; Release, anchored suffix, resync and closure layout (RC05 addendum) | 7-354 |
| [2. RC05 E3-E6: replica policy, grants, resync, layout](Checkpoints/02-rc05-policy-grants-resync-layout.md) | E3. Replica policy record, persisted across promotions; E4. All-origin retention grant categories; E5. Resync transition and chunked, resumable staging; E6. Closure checkpoint field layout | 355-745 |
| [3. D04/D05 step lists and the scoped v1 implementation](Checkpoints/03-step-lists-and-v1-local.md) | Scoped v1 local implementation and evidence; Consistent immutable cut; Authority and publication; Dependencies, boundary and crash recovery; Local validation | 746-1001 |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="ordered-closure-checkpoint"></a>[Ordered closure checkpoint](Checkpoints/01-closure-checkpoint-and-release.md#ordered-closure-checkpoint)
- <a id="publication-restart-and-bootstrap"></a>[Publication, restart and bootstrap](Checkpoints/01-closure-checkpoint-and-release.md#publication-restart-and-bootstrap)
- <a id="retention-and-source-release"></a>[Retention and source release](Checkpoints/01-closure-checkpoint-and-release.md#retention-and-source-release)
- <a id="release-anchored-suffix-resync-and-closure-layout-rc05-addendum"></a>[Release, anchored suffix, resync and closure layout (RC05 addendum)](Checkpoints/01-closure-checkpoint-and-release.md#release-anchored-suffix-resync-and-closure-layout-rc05-addendum)
  - <a id="e1-release-is-a-union-not-a-minimum-over-replicas"></a>[E1. Release is a union, not a minimum over replicas](Checkpoints/01-closure-checkpoint-and-release.md#e1-release-is-a-union-not-a-minimum-over-replicas)
  - <a id="e2-source-release-record-and-stream-anchor"></a>[E2. Source release record and stream anchor](Checkpoints/01-closure-checkpoint-and-release.md#e2-source-release-record-and-stream-anchor)
  - <a id="e3-replica-policy-record-persisted-across-promotions"></a>[E3. Replica policy record, persisted across promotions](Checkpoints/02-rc05-policy-grants-resync-layout.md#e3-replica-policy-record-persisted-across-promotions)
  - <a id="e4-all-origin-retention-grant-categories"></a>[E4. All-origin retention grant categories](Checkpoints/02-rc05-policy-grants-resync-layout.md#e4-all-origin-retention-grant-categories)
  - <a id="e5-resync-transition-and-chunked-resumable-staging"></a>[E5. Resync transition and chunked, resumable staging](Checkpoints/02-rc05-policy-grants-resync-layout.md#e5-resync-transition-and-chunked-resumable-staging)
  - <a id="e6-closure-checkpoint-field-layout"></a>[E6. Closure checkpoint field layout](Checkpoints/02-rc05-policy-grants-resync-layout.md#e6-closure-checkpoint-field-layout)
  - <a id="d04-and-d05-simulation-step-lists"></a>[D04 and D05 simulation step lists](Checkpoints/03-step-lists-and-v1-local.md#d04-and-d05-simulation-step-lists)
- <a id="scoped-v1-local-implementation-and-evidence"></a>[Scoped v1 local implementation and evidence](Checkpoints/03-step-lists-and-v1-local.md#scoped-v1-local-implementation-and-evidence)
- <a id="consistent-immutable-cut"></a>[Consistent immutable cut](Checkpoints/03-step-lists-and-v1-local.md#consistent-immutable-cut)
- <a id="authority-and-publication"></a>[Authority and publication](Checkpoints/03-step-lists-and-v1-local.md#authority-and-publication)
- <a id="dependencies-boundary-and-crash-recovery"></a>[Dependencies, boundary and crash recovery](Checkpoints/03-step-lists-and-v1-local.md#dependencies-boundary-and-crash-recovery)
- <a id="local-validation"></a>[Local validation](Checkpoints/03-step-lists-and-v1-local.md#local-validation)
