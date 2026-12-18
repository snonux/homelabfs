# All-origin normal format 3.0

> **What:** the all-origin normal format 3.0 and its kind registry: canonical
> field encoding, envelope and creator identity, order and protection, sources
> and recovery, control bodies, async delivery, and the RC05, RC02, EM20, SN14
> and SN20 kind addenda. **When:** before touching internal/journal/record's
> normal3 codecs, a kind number or its golden bytes; load only the part that
> holds the kind. **Parts:** 3, in the table below; every old section link
> lands in the section map at the end. This summary is not normative; the text
> below decides.

<!-- kept text below, unchanged (task v55) -->

Status: representation foundation (`ez3`), 2026-10-31. This is **not** a
distributed filesystem, serving grant, upgrade controller, or implementation of
the [normal protocol](Replication-protocol.md). Normal publication remains
closed. Current transport sessions, local fixture configuration, backing apply,
and admin server remain at their existing versions and behavior.

Version 3.0 has its own magic and namespace. Journal/protocol/control/recovery
2.0 and `HFS2OBJ` remain reserved for the exact
[emergency format](Emergency-format.md). Nothing here reinterprets its records,
goldens, protection tags or loss namespaces. A normal3 reader rejects v1/E2
bytes; the existing v1 reader rejects normal3 bytes. No silent legacy lift,
mixed-version negotiation, in-place rewrite or downgrade exists. `rr3` owns
whole-unit upgrade activation and `rw3` owns emergency composition.
That composition is emergency format 2.1 ([EM01 addendum](Emergency-format.md#normal3-composition-emergency-format-21-em01-addendum)).

<!-- end of kept text -->

## Parts

Split on 2026-12-17 (task v55) from this file at commit `3f20c935`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/spec/Normal-format.md` proves it. Line
numbers cited elsewhere refer to the old single file: find them in the last
column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Encoding, envelope, kind registry, sources and seams](Normal-format/01-encoding-envelope-sources.md) | Canonical field encoding; Envelope and creator identity; Order, origin durability and protection; Sources, recovery and local storage seam; Transport and observation seams | 18-408 |
| [2. Control bodies, vector, R12, RC05 and kinds 17-18](Normal-format/02-control-async-release-transition.md) | Control bodies (R01 addendum); Independent literal vector; Async delivery: replica copies and receiver checkpoints (R12); Release, anchor, policy and staging (RC05 addendum); Transition kinds 17 and 18 (RC02 addendum) | 409-777 |
| [3. Placement kinds 28-29 and 20-23; transaction kinds 40-54](Normal-format/03-placement-and-transaction-kinds.md) | Placement transition kinds 28 and 29 (EM20 addendum); Placement kinds 20-23 (SN14 addendum); Transaction kinds 40 to 54 (SN20 addendum) | 778-1217 |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="canonical-field-encoding"></a>[Canonical field encoding](Normal-format/01-encoding-envelope-sources.md#canonical-field-encoding)
- <a id="envelope-and-creator-identity"></a>[Envelope and creator identity](Normal-format/01-encoding-envelope-sources.md#envelope-and-creator-identity)
  - <a id="kind-registry-x01-addendum"></a>[Kind registry (X01 addendum)](Normal-format/01-encoding-envelope-sources.md#kind-registry-x01-addendum)
- <a id="order-origin-durability-and-protection"></a>[Order, origin durability and protection](Normal-format/01-encoding-envelope-sources.md#order-origin-durability-and-protection)
- <a id="sources-recovery-and-local-storage-seam"></a>[Sources, recovery and local storage seam](Normal-format/01-encoding-envelope-sources.md#sources-recovery-and-local-storage-seam)
  - <a id="gap-no-cut-bounded-graph-verification-task-qy4-r04"></a>[Gap: no cut-bounded graph verification (task qy4, R04)](Normal-format/01-encoding-envelope-sources.md#gap-no-cut-bounded-graph-verification-task-qy4-r04)
  - <a id="loss-recovery-record-rc04-addendum"></a>[Loss recovery record (RC04 addendum)](Normal-format/01-encoding-envelope-sources.md#loss-recovery-record-rc04-addendum)
- <a id="transport-and-observation-seams"></a>[Transport and observation seams](Normal-format/01-encoding-envelope-sources.md#transport-and-observation-seams)
- <a id="control-bodies-r01-addendum"></a>[Control bodies (R01 addendum)](Normal-format/02-control-async-release-transition.md#control-bodies-r01-addendum)
- <a id="independent-literal-vector"></a>[Independent literal vector](Normal-format/02-control-async-release-transition.md#independent-literal-vector)
- <a id="async-delivery-replica-copies-and-receiver-checkpoints-r12"></a>[Async delivery: replica copies and receiver checkpoints (R12)](Normal-format/02-control-async-release-transition.md#async-delivery-replica-copies-and-receiver-checkpoints-r12)
- <a id="release-anchor-policy-and-staging-rc05-addendum"></a>[Release, anchor, policy and staging (RC05 addendum)](Normal-format/02-control-async-release-transition.md#release-anchor-policy-and-staging-rc05-addendum)
- <a id="transition-kinds-17-and-18-rc02-addendum"></a>[Transition kinds 17 and 18 (RC02 addendum)](Normal-format/02-control-async-release-transition.md#transition-kinds-17-and-18-rc02-addendum)
- <a id="placement-transition-kinds-28-and-29-em20-addendum"></a>[Placement transition kinds 28 and 29 (EM20 addendum)](Normal-format/03-placement-and-transaction-kinds.md#placement-transition-kinds-28-and-29-em20-addendum)
- <a id="placement-kinds-20-23-sn14-addendum"></a>[Placement kinds 20-23 (SN14 addendum)](Normal-format/03-placement-and-transaction-kinds.md#placement-kinds-20-23-sn14-addendum)
- <a id="transaction-kinds-40-to-54-sn20-addendum"></a>[Transaction kinds 40 to 54 (SN20 addendum)](Normal-format/03-placement-and-transaction-kinds.md#transaction-kinds-40-to-54-sn20-addendum)
  - <a id="phase-grants"></a>[Phase grants](Normal-format/03-placement-and-transaction-kinds.md#phase-grants)
  - <a id="helper-types"></a>[Helper types](Normal-format/03-placement-and-transaction-kinds.md#helper-types)
  - <a id="kinds"></a>[Kinds](Normal-format/03-placement-and-transaction-kinds.md#kinds)
  - <a id="sn21-implementation-notes"></a>[SN21 implementation notes](Normal-format/03-placement-and-transaction-kinds.md#sn21-implementation-notes)
