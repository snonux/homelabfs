# Journal records and segments

> **What:** the version 1.0 journal record and segment format (v1 fixed-owner
> history): bytes, frames, schemas, record kinds, segments, recovery and byte
> vectors. **When:** before touching internal/journal/record or segment or
> their golden bytes; the all-origin successor is Normal-format.md. **Parts:**
> 3, in the table below; every old section link lands in the section map at
> the end. This summary is not normative; the text below decides.

<!-- kept text below, unchanged (task v55) -->

> **Version scope, `cz3` (2026-10-31):** the exact bytes, role rules and literal
> vectors below remain v1 fixed-owner history, implemented by the bounded local
> codec/segments. They are not the all-origin representation. The successor
> [normal protocol](Replication-protocol.md#identities-journals-and-complete-coverage)
> requires distinct origin stream identities, global slots/grants, durable source
> vectors and selected/result evidence; `ez3` must version them explicitly before
> writes/replay/transfer. Do not reuse reporter streams for origin redo, renumber
> original bytes or regenerate old goldens. Unknown readers fail closed.

`ez3` now supplies the separate [normal 3.0 representation](Normal-format.md)
and bounded origin-source storage seam. It preserves the exact v1 contract
below and reserved emergency 2.0 schemas. Encoding/source sync is not normal
distributed commitment, recovery completeness or publication authority.

Status: version 1.0 design contract for task `cq3`, 2026-10-28. Bounded local
record/segment and checkpoint implementations now exist; no normal distributed
commit implementation is supplied by this document. The loopback PoC implements
none of it.
Scope is disposable lab/canary volumes. This specifies representation; it does
not establish that a received record is committed, a fence effective, or a
checkpoint eligible for deletion.

Read [Backing store](Backing-store.md), [Transactions](Transactions.md),
[Durability](Durability.md), [Replication](../Replication.md),
[Journal storage](../Journal-storage.md) and [Recovery](../Recovery.md) together.
Their authority, protection, visibility and retention requirements apply to every
record below. Normal success still requires one durable local complete prefix
and the common partner's retained memory, with the required decision/visibility
conditions; no second durable replica or automatic local-only fallback is added.
The ordinary commit/decision-slot model and concrete platform fence remain gates
before implementation can advertise these capabilities.

<!-- end of kept text -->

## Parts

Split on 2026-12-17 (task v55) from this file at commit `ef4ac25b`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/spec/Journal-format.md` proves it. Line
numbers cited elsewhere refer to the old single file: find them in the last
column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Bytes, frames, shared schemas and redo](Journal-format/01-bytes-frames-schemas.md) | Byte conventions and limits; Frame header and checksum; Shared schemas; Exact redo and mutations | 35-395 |
| [2. Record kinds, segments and recovery](Journal-format/02-record-kinds-and-segments.md) | Record kinds: ordinary state, identity and anchors; Affinity and two-phase decisions; Acceptance, fencing and recovery evidence; Checkpoints, coverage and retirement; Segment representation and rotation; Torn tails, corruption and recovery | 396-623 |
| [3. Reproducible byte vectors and verification](Journal-format/03-byte-vectors.md) | Reproducible byte vectors and verification | 624-927 |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="byte-conventions-and-limits"></a>[Byte conventions and limits](Journal-format/01-bytes-frames-schemas.md#byte-conventions-and-limits)
- <a id="frame-header-and-checksum"></a>[Frame header and checksum](Journal-format/01-bytes-frames-schemas.md#frame-header-and-checksum)
- <a id="shared-schemas"></a>[Shared schemas](Journal-format/01-bytes-frames-schemas.md#shared-schemas)
- <a id="exact-redo-and-mutations"></a>[Exact redo and mutations](Journal-format/01-bytes-frames-schemas.md#exact-redo-and-mutations)
- <a id="record-kinds-ordinary-state-identity-and-anchors"></a>[Record kinds: ordinary state, identity and anchors](Journal-format/02-record-kinds-and-segments.md#record-kinds-ordinary-state-identity-and-anchors)
- <a id="affinity-and-two-phase-decisions"></a>[Affinity and two-phase decisions](Journal-format/02-record-kinds-and-segments.md#affinity-and-two-phase-decisions)
- <a id="acceptance-fencing-and-recovery-evidence"></a>[Acceptance, fencing and recovery evidence](Journal-format/02-record-kinds-and-segments.md#acceptance-fencing-and-recovery-evidence)
- <a id="checkpoints-coverage-and-retirement"></a>[Checkpoints, coverage and retirement](Journal-format/02-record-kinds-and-segments.md#checkpoints-coverage-and-retirement)
- <a id="segment-representation-and-rotation"></a>[Segment representation and rotation](Journal-format/02-record-kinds-and-segments.md#segment-representation-and-rotation)
- <a id="torn-tails-corruption-and-recovery"></a>[Torn tails, corruption and recovery](Journal-format/02-record-kinds-and-segments.md#torn-tails-corruption-and-recovery)
- <a id="reproducible-byte-vectors-and-verification"></a>[Reproducible byte vectors and verification](Journal-format/03-byte-vectors.md#reproducible-byte-vectors-and-verification)
