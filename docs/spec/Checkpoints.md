# Checkpoints, bootstrap and all-origin reclamation

> **What:** checkpoints, bootstrap and all-origin reclamation: the ordered
> closure checkpoint, publication, retention, the RC05 addendum (release,
> anchors, resync, layout) and what is left of the scoped v1 local
> implementation. **When:** before touching the packages below
> internal/checkpoint, internal/retention, resync or source release; load only
> the part you need. **Parts:** 3, in the table below;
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
publication, bootstrap and resync remain unimplemented.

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
