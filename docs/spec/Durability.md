# Durability and read freshness

> **What:** the durability and read-freshness contract (safety spec):
> acknowledgement boundary, completion, mmap and reads, journal prefix
> verification, the known limits of storage steps S4a and S4b, reuse (S5) and
> journal trim (S6, S6b). **When:** before any change that affects when a
> write is acknowledged, what a read may return, journal verification, reuse
> or trim, when a read journals a pin, or what a full disk refuses; load only the part you need.
> **Parts:** 5, in the table below;
> every old section link lands in the section map at the end. This summary is
> not normative; the text below decides.

<!-- kept text below, unchanged (task v55) -->

> **What:** The durability and read-freshness contract (safety spec):
> acknowledgement boundary, completion, mmap and reads, and how the journal
> prefix is verified (per-commit read-back, complete verification, background
> check). **When:** Before any change that affects when a write is
> acknowledged, what a read may return, or journal verification.
> **Sections:** Confirmed decisions; Positions and acknowledgement boundary;
> Successful operation completion; mmap and guest buffering; Read freshness
> and authority; Journal prefix verification; Interrupted segment rotation
> (a kill in a rotation reopens as a torn tail); Unfinished reservation
> files (a kill inside reserve reopens; task f65); Removal of reservation
> files (when nothing needs one any more; task vb5); Known limits of storage step
> S4a (a full volume always reopens; it stays readable, see
> part 4); Known limits of storage step S4b (the
> catalog index is still a derived cache; an index mismatch blocks the pass
> after a confirmed second recount, refuses the open, or closes the store
> and blocks the service on its next operation); Reuse of the store across
> a restart (storage step S5 part 1, off by default: what a reuse trusts,
> how each part is checked, and the fall back to a rebuild from genesis);
> Journal trim (storage step S6, off by default: when a segment may be
> unlinked, how a trimmed journal reopens, what the redo refuses);
> Performance consequence and validation. This summary is not normative;
> the text below decides.

> **2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md). Where this
> document speaks of a guest 9p mount or cache, the
> [cache domain rule](../NFS-guest-path.md#cache-domain-rule) applies instead.


Status: all-origin contract revised by `cz3`, 2026-10-31. Distributed runtime
and platform validation remain pending. The [bounded model](../../spec/tla/AllOrigin-results.md)
and [normal 3.0 representation](Normal-format.md) retain their stated scopes;
neither implements these syscall promises.
Scope is disposable lab/canary volumes. The local loopback and fixed-owner v1
results do not establish this behavior.

<!-- end of kept text -->

## Parts

Split on 2026-12-17 (task v55) from this file at commit `8414ce29`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/spec/Durability.md` proves it. Line
numbers cited elsewhere refer to the old single file: find them in the last
column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Decisions, acknowledgement, completion and reads](Durability/01-acknowledgement-and-reads.md) | Confirmed decisions; Local payload integrity (store 3.0, task g55); Positions and acknowledgement boundary; Successful operation completion; mmap and guest buffering; Read freshness and authority | 37-216 |
| [2. Journal verification, rotation, reservations, S4 limits](Durability/02-journal-verification-and-limits.md) | Journal prefix verification (task f55, 2026-12-17); Interrupted segment rotation (task b65, 2026-12-18); Unfinished reservation files (task f65, 2026-12-18); Removal of reservation files (task vb5, 2026-12-22; new, not in the old file); Known limits of storage step S4a (task m55, 2026-12-17); Known limits of storage step S4b (task m55, 2026-12-18) | 217-465 |
| [3. Reuse, journal trim and performance](Durability/03-reuse-trim-performance.md) | Reuse of the store across a restart (storage step S5, task k55, 2026-12-18); Journal trim (storage step S6, task k55 part 2, 2026-12-18); Performance consequence and validation | 466-594 |
| [4. Reads of a full history](Durability/04-reads-of-a-full-history.md) | The fault; Who needs the pin; Three ways; Decision; What is built; Step B: NFS reads without a pin (3d5, off by default); Tests; With ub5 and ac5; Not done (tasks xc5, 3d5) | new |
| [5. A full dataset](Durability/05-full-dataset.md) | The rule; The reserve; The start; Snapshots; What is decided otherwise than in 5.3; Tests; Not done (task el5) | new |
| [6. Old workspaces](Durability/06-old-workspaces.md) | What a volume opens from; The marker; The rule; After a kill, a panic or a hang; When, and how; Tests; Not done (task fl5; behind a key that is off) | new |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="confirmed-decisions"></a>[Confirmed decisions](Durability/01-acknowledgement-and-reads.md#confirmed-decisions)
- <a id="local-payload-integrity-store-30-task-g55"></a>[Local payload integrity (store 3.0, task g55)](Durability/01-acknowledgement-and-reads.md#local-payload-integrity-store-30-task-g55)
- <a id="positions-and-acknowledgement-boundary"></a>[Positions and acknowledgement boundary](Durability/01-acknowledgement-and-reads.md#positions-and-acknowledgement-boundary)
- <a id="successful-operation-completion"></a>[Successful operation completion](Durability/01-acknowledgement-and-reads.md#successful-operation-completion)
- <a id="mmap-and-guest-buffering"></a>[mmap and guest buffering](Durability/01-acknowledgement-and-reads.md#mmap-and-guest-buffering)
- <a id="read-freshness-and-authority"></a>[Read freshness and authority](Durability/01-acknowledgement-and-reads.md#read-freshness-and-authority)
- <a id="journal-prefix-verification-task-f55-2026-12-17"></a>[Journal prefix verification (task f55, 2026-12-17)](Durability/02-journal-verification-and-limits.md#journal-prefix-verification-task-f55-2026-12-17)
- <a id="interrupted-segment-rotation-task-b65-2026-12-18"></a>[Interrupted segment rotation (task b65, 2026-12-18)](Durability/02-journal-verification-and-limits.md#interrupted-segment-rotation-task-b65-2026-12-18)
- <a id="unfinished-reservation-files-task-f65-2026-12-18"></a>[Unfinished reservation files (task f65, 2026-12-18)](Durability/02-journal-verification-and-limits.md#unfinished-reservation-files-task-f65-2026-12-18)
- <a id="removal-of-reservation-files-task-vb5-2026-12-22"></a>[Removal of reservation files (task vb5, 2026-12-22)](Durability/02-journal-verification-and-limits.md#removal-of-reservation-files-task-vb5-2026-12-22)
- <a id="known-limits-of-storage-step-s4a-task-m55-2026-12-17"></a>[Known limits of storage step S4a (task m55, 2026-12-17)](Durability/02-journal-verification-and-limits.md#known-limits-of-storage-step-s4a-task-m55-2026-12-17)
- <a id="known-limits-of-storage-step-s4b-task-m55-2026-12-18"></a>[Known limits of storage step S4b (task m55, 2026-12-18)](Durability/02-journal-verification-and-limits.md#known-limits-of-storage-step-s4b-task-m55-2026-12-18)
- <a id="reuse-of-the-store-across-a-restart-storage-step-s5-task-k55-2026-12-18"></a>[Reuse of the store across a restart (storage step S5, task k55, 2026-12-18)](Durability/03-reuse-trim-performance.md#reuse-of-the-store-across-a-restart-storage-step-s5-task-k55-2026-12-18)
- <a id="journal-trim-storage-step-s6-task-k55-part-2-2026-12-18"></a>[Journal trim (storage step S6, task k55 part 2, 2026-12-18)](Durability/03-reuse-trim-performance.md#journal-trim-storage-step-s6-task-k55-part-2-2026-12-18)
- <a id="performance-consequence-and-validation"></a>[Performance consequence and validation](Durability/03-reuse-trim-performance.md#performance-consequence-and-validation)
